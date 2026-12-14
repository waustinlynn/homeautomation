package sonos

import (
	"bufio"
	"context"
	"errors"
	"net"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	ssdpAddr = "239.255.255.250:1900"
	ssdpST   = "urn:schemas-upnp-org:device:ZonePlayer:1"
)

// Discover broadcasts SSDP M-SEARCH probes across active IPv4 multicast interfaces
// and returns deduplicated host:port endpoints for responding Sonos speakers.
func Discover(ctx context.Context, timeout time.Duration) ([]string, error) {
	if timeout <= 0 {
		timeout = 2 * time.Second
	}

	localIPs := activeIPv4Addrs()
	if len(localIPs) == 0 {
		localIPs = []net.IP{net.IPv4zero}
	}

	var (
		mu        sync.Mutex
		endpoints = make(map[string]struct{})
		wg        sync.WaitGroup
		firstErr  error
	)

	for _, ip := range localIPs {
		wg.Add(1)
		go func(localIP net.IP) {
			defer wg.Done()
			found, err := discoverOnIP(ctx, localIP, timeout)
			mu.Lock()
			defer mu.Unlock()
			if err != nil && firstErr == nil {
				firstErr = err
			}
			for _, ep := range found {
				endpoints[ep] = struct{}{}
			}
		}(ip)
	}

	wg.Wait()

	result := make([]string, 0, len(endpoints))
	for ep := range endpoints {
		result = append(result, ep)
	}
	slices.Sort(result)

	if len(result) == 0 && firstErr != nil {
		return nil, firstErr
	}
	return result, nil
}

func activeIPv4Addrs() []net.IP {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	var ips []net.IP
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		if iface.Flags&net.FlagMulticast == 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			ipNet, ok := a.(*net.IPNet)
			if !ok || ipNet.IP == nil {
				continue
			}
			v4 := ipNet.IP.To4()
			if v4 == nil || v4.IsLoopback() {
				continue
			}
			ips = append(ips, v4)
		}
	}
	return ips
}

func discoverOnIP(ctx context.Context, localIP net.IP, timeout time.Duration) ([]string, error) {
	laddr := &net.UDPAddr{IP: localIP, Port: 0}
	conn, err := net.ListenUDP("udp4", laddr)
	if err != nil {
		return nil, err
	}
	defer conn.Close()

	dst, err := net.ResolveUDPAddr("udp4", ssdpAddr)
	if err != nil {
		return nil, err
	}

	msg := strings.Join([]string{
		"M-SEARCH * HTTP/1.1",
		"HOST: " + ssdpAddr,
		`MAN: "ssdp:discover"`,
		"MX: 2",
		"ST: " + ssdpST,
		"",
		"",
	}, "\r\n")

	if _, err := conn.WriteToUDP([]byte(msg), dst); err != nil {
		return nil, err
	}

	// Send a second probe after 150ms for UDP/Wi-Fi reliability unless context ends.
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(150 * time.Millisecond):
		_, _ = conn.WriteToUDP([]byte(msg), dst)
	}

	deadline := time.Now().Add(timeout)
	if ctxDeadline, ok := ctx.Deadline(); ok && ctxDeadline.Before(deadline) {
		deadline = ctxDeadline
	}
	if err := conn.SetReadDeadline(deadline); err != nil {
		return nil, err
	}

	stopDone := make(chan struct{})
	defer close(stopDone)
	go func() {
		select {
		case <-ctx.Done():
			_ = conn.SetReadDeadline(time.Now())
		case <-stopDone:
		}
	}()

	var found []string
	seen := make(map[string]struct{})
	buf := make([]byte, 4096)
	for {
		n, _, err := conn.ReadFromUDP(buf)
		if err != nil {
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() {
				break
			}
			if ctx.Err() != nil {
				break
			}
			break
		}
		if ep, ok := parseSSDPResponse(string(buf[:n])); ok {
			if _, exists := seen[ep]; !exists {
				seen[ep] = struct{}{}
				found = append(found, ep)
			}
		}
	}
	return found, nil
}

func parseSSDPResponse(raw string) (string, bool) {
	lower := strings.ToLower(raw)
	if !strings.Contains(lower, "sonos") && !strings.Contains(lower, "zoneplayer") {
		return "", false
	}
	scanner := bufio.NewScanner(strings.NewReader(raw))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		idx := strings.IndexByte(line, ':')
		if idx <= 0 {
			continue
		}
		key := strings.TrimSpace(line[:idx])
		if strings.EqualFold(key, "LOCATION") {
			val := strings.TrimSpace(line[idx+1:])
			return normalizeEndpoint(val)
		}
	}
	return "", false
}

// normalizeEndpoint converts a URL, host:port, or bare IP into "host:port" (defaulting port to 1400).
func normalizeEndpoint(raw string) (string, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", false
	}

	if strings.Contains(s, "://") {
		u, err := url.Parse(s)
		if err != nil || u.Hostname() == "" {
			return "", false
		}
		port := u.Port()
		if port == "" {
			port = "1400"
		}
		return net.JoinHostPort(u.Hostname(), port), true
	}

	if host, port, err := net.SplitHostPort(s); err == nil {
		if host == "" {
			return "", false
		}
		if port == "" {
			port = "1400"
		}
		if _, err := strconv.Atoi(port); err != nil {
			return "", false
		}
		return net.JoinHostPort(host, port), true
	}

	// Bare hostname or IPv4/IPv6 literal.
	if ip := net.ParseIP(strings.Trim(s, "[]")); ip != nil {
		return net.JoinHostPort(ip.String(), "1400"), true
	}
	if strings.ContainsAny(s, " /?#") {
		return "", false
	}
	return net.JoinHostPort(s, "1400"), true
}
