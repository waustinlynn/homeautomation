package connect

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	defaultDeviceName = "Home Automation"
	defaultAPIPort    = 3678
	authModeZeroconf  = "zeroconf"
	authModeDevice    = "device_auth"
)

// Manager supervises go-librespot and StreamHub and exposes Spotify Connect playback controls.
type Manager struct {
	cfg        Config
	logger     *slog.Logger
	client     *Client
	hub        *StreamHub
	external   bool
	enabled    bool
	disableMsg string

	mu              sync.Mutex
	started         bool
	closed          bool
	authMode        string
	targetSpeakerID string
	pairingCache    *DeviceAuth
	parentCtx       context.Context
	supervisorCancel context.CancelFunc
	procCancel      context.CancelFunc
	procRunning     bool
	procGen         uint64
	wg              sync.WaitGroup
}

// NewManager creates a Spotify Connect Manager.
// When Config.APIURL is empty, it verifies go-librespot and lame binaries unless explicitly disabled.
func NewManager(cfg Config) *Manager {
	if strings.TrimSpace(cfg.BinaryPath) == "" {
		cfg.BinaryPath = "go-librespot"
	}
	if strings.TrimSpace(cfg.EncoderPath) == "" {
		cfg.EncoderPath = "lame"
	}
	if strings.TrimSpace(cfg.DataDir) == "" {
		cfg.DataDir = ".librespot"
	}
	if strings.TrimSpace(cfg.DeviceName) == "" {
		cfg.DeviceName = defaultDeviceName
	}
	if cfg.APIPort <= 0 {
		cfg.APIPort = defaultAPIPort
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}

	apiURL := strings.TrimSpace(cfg.APIURL)
	external := apiURL != ""
	if apiURL == "" {
		apiURL = "http://" + net.JoinHostPort("127.0.0.1", strconv.Itoa(cfg.APIPort))
	}

	enabled := true
	var disableMsg string
	if cfg.Enabled != nil {
		enabled = *cfg.Enabled
		if !enabled {
			disableMsg = "Spotify Connect disabled by SPOTIFY_CONNECT_ENABLED."
		}
	} else if !external {
		if _, err := exec.LookPath(cfg.BinaryPath); err != nil {
			enabled = false
			disableMsg = fmt.Sprintf("Spotify Connect binary %q not found in PATH.", cfg.BinaryPath)
		} else if _, err := exec.LookPath(cfg.EncoderPath); err != nil {
			enabled = false
			disableMsg = fmt.Sprintf("Audio encoder binary %q not found in PATH.", cfg.EncoderPath)
		}
	}

	var hub *StreamHub
	if enabled && !external {
		fifoPath := filepath.Join(cfg.DataDir, "audio.fifo")
		hub = NewStreamHub(fifoPath, cfg.EncoderPath, cfg.Logger)
	}

	return &Manager{
		cfg:        cfg,
		logger:     cfg.Logger,
		client:     NewClient(apiURL, cfg.HTTPClient),
		hub:        hub,
		external:   external,
		enabled:    enabled,
		disableMsg: disableMsg,
		authMode:   authModeZeroconf,
	}
}

// Start launches the StreamHub and supervised go-librespot daemon if enabled.
func (m *Manager) Start(ctx context.Context) error {
	if !m.enabled || m.external {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}

	m.mu.Lock()
	if m.started || m.closed {
		m.mu.Unlock()
		return nil
	}
	supCtx, supCancel := context.WithCancel(ctx)
	m.parentCtx = ctx
	m.supervisorCancel = supCancel
	m.started = true
	m.mu.Unlock()

	if err := os.MkdirAll(m.cfg.DataDir, 0o700); err != nil {
		return fmt.Errorf("create connect data dir: %w", err)
	}
	if err := m.hub.Start(supCtx); err != nil {
		return err
	}
	if err := m.writeConfig(m.authMode); err != nil {
		_ = m.hub.Close()
		return err
	}

	m.startDaemonLocked(supCtx)
	return nil
}

// Close stops the supervised go-librespot daemon and StreamHub.
func (m *Manager) Close() error {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil
	}
	m.closed = true
	supCancel := m.supervisorCancel
	procCancel := m.procCancel
	m.mu.Unlock()

	if procCancel != nil {
		procCancel()
	}
	if supCancel != nil {
		supCancel()
	}
	m.wg.Wait()

	if m.hub != nil {
		return m.hub.Close()
	}
	return nil
}

// Status queries go-librespot and returns the combined Spotify Connect status.
func (m *Manager) Status(ctx context.Context) Status {
	m.mu.Lock()
	authMode := m.authMode
	targetID := m.targetSpeakerID
	running := m.external || m.procRunning
	pairingCache := m.pairingCache
	m.mu.Unlock()

	st := Status{
		Enabled:         m.enabled,
		Running:         running,
		AuthMode:        authMode,
		DeviceName:      m.cfg.DeviceName,
		TargetSpeakerID: targetID,
	}
	if m.hub != nil {
		st.StreamListeners = m.hub.ActiveListeners()
	}
	if !m.enabled {
		st.Message = m.disableMsg
		return st
	}

	ready, rootErr := m.client.GetRoot(ctx)
	if rootErr != nil {
		st.Running = false
		if !m.external {
			st.Message = "Spotify Connect player is starting…"
		} else {
			st.Message = rootErr.Error()
		}
		return st
	}
	st.Running = true
	st.PlaybackReady = ready

	apiSt, err := m.client.GetStatus(ctx)
	if err == nil && apiSt != nil {
		st.Authenticated = true
		st.Username = apiSt.Username
		st.Stopped = apiSt.Stopped
		st.Paused = apiSt.Paused
		st.Buffering = apiSt.Buffering
		st.RepeatContext = apiSt.RepeatContext
		st.RepeatTrack = apiSt.RepeatTrack
		st.ShuffleContext = apiSt.ShuffleContext
		st.ContextURI = apiSt.ContextURI
		st.ContextName = apiSt.ContextName
		st.Track = apiSt.Track.toTrack()
		st.NextTrack = apiSt.NextTrack.toTrack()
		if strings.TrimSpace(apiSt.DeviceName) != "" {
			st.DeviceName = apiSt.DeviceName
		}

		// Once device_auth succeeds and credentials.json is saved, clear cached pairing prompt.
		m.mu.Lock()
		if m.authMode == authModeDevice {
			m.authMode = authModeZeroconf
			m.pairingCache = nil
		}
		m.mu.Unlock()
		return st
	}

	if !errors.Is(err, ErrNotAuthenticated) && err != nil {
		st.Message = err.Error()
	}

	if authMode == authModeDevice {
		if authCode, codeErr := m.client.GetAuthCode(ctx); codeErr == nil && authCode != nil {
			st.Pairing = authCode
			m.mu.Lock()
			m.pairingCache = authCode
			m.mu.Unlock()
		} else if pairingCache != nil {
			st.Pairing = pairingCache
		}
	}
	return st
}

// IsReady returns true when Spotify Connect is enabled, running, and bootstrapped for playback.
func (m *Manager) IsReady(ctx context.Context) bool {
	if !m.enabled {
		return false
	}
	ready, err := m.client.GetRoot(ctx)
	return err == nil && ready
}

// StartPairing switches go-librespot to device_auth mode and waits for the pairing code/URL.
func (m *Manager) StartPairing(ctx context.Context) (DeviceAuth, error) {
	if !m.enabled {
		return DeviceAuth{}, ErrUnavailable
	}
	if m.external {
		auth, err := m.client.GetAuthCode(ctx)
		if err != nil {
			return DeviceAuth{}, err
		}
		if auth == nil {
			return DeviceAuth{}, fmt.Errorf("%w: no active pairing flow", ErrUnavailable)
		}
		return *auth, nil
	}

	_ = os.Remove(filepath.Join(m.cfg.DataDir, "credentials.json"))
	if err := m.restartWithAuthMode(authModeDevice); err != nil {
		return DeviceAuth{}, err
	}

	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		if ctx.Err() != nil {
			return DeviceAuth{}, ctx.Err()
		}
		if auth, err := m.client.GetAuthCode(ctx); err == nil && auth != nil {
			m.mu.Lock()
			m.pairingCache = auth
			m.mu.Unlock()
			return *auth, nil
		}
		if !sleepContext(ctx, 250*time.Millisecond) {
			return DeviceAuth{}, ctx.Err()
		}
	}
	return DeviceAuth{}, fmt.Errorf("%w: timed out waiting for Spotify pairing code", ErrUnavailable)
}

// CancelPairing aborts device_auth pairing and returns go-librespot to Zeroconf mode.
func (m *Manager) CancelPairing(ctx context.Context) (Status, error) {
	if !m.enabled {
		return m.Status(ctx), ErrUnavailable
	}
	if !m.external {
		if err := m.restartWithAuthMode(authModeZeroconf); err != nil {
			return Status{}, err
		}
		_ = sleepContext(ctx, 300*time.Millisecond)
	}
	return m.Status(ctx), nil
}

// Disconnect removes persisted go-librespot credentials and resets to an unpaired Zeroconf session.
func (m *Manager) Disconnect(ctx context.Context) (Status, error) {
	if !m.enabled {
		return m.Status(ctx), ErrUnavailable
	}
	m.SetTargetSpeakerID("")
	if !m.external {
		_ = os.Remove(filepath.Join(m.cfg.DataDir, "credentials.json"))
		if err := m.restartWithAuthMode(authModeZeroconf); err != nil {
			return Status{}, err
		}
		_ = sleepContext(ctx, 300*time.Millisecond)
	}
	return m.Status(ctx), nil
}

// Play starts playing a Spotify URI (and optional track skip_to_uri within a context),
// setting shuffle before starting playback so shuffled contexts start on a random track.
func (m *Manager) Play(ctx context.Context, uri, skipToURI string, shuffle bool) error {
	if !m.enabled {
		return ErrUnavailable
	}
	if m.hub != nil {
		m.hub.FlushPCM()
	}
	if err := m.client.SetShuffle(ctx, shuffle); err != nil {
		return err
	}
	return m.client.Play(ctx, uri, skipToURI, 0, false)
}

// AddToQueue appends a track URI to the Spotify Connect queue.
func (m *Manager) AddToQueue(ctx context.Context, uri string) error {
	if !m.enabled {
		return ErrUnavailable
	}
	return m.client.AddToQueue(ctx, uri)
}

// Pause pauses Spotify Connect playback.
func (m *Manager) Pause(ctx context.Context) error {
	if !m.enabled {
		return ErrUnavailable
	}
	return m.client.Pause(ctx)
}

// Resume resumes Spotify Connect playback.
func (m *Manager) Resume(ctx context.Context) error {
	if !m.enabled {
		return ErrUnavailable
	}
	return m.client.Resume(ctx)
}

// PlayPause toggles Spotify Connect playback.
func (m *Manager) PlayPause(ctx context.Context) error {
	if !m.enabled {
		return ErrUnavailable
	}
	return m.client.PlayPause(ctx)
}

// Next skips to the next track in the Spotify Connect queue.
func (m *Manager) Next(ctx context.Context) error {
	if !m.enabled {
		return ErrUnavailable
	}
	if m.hub != nil {
		m.hub.FlushPCM()
	}
	return m.client.Next(ctx, "")
}

// Prev skips to the previous track or restarts the current track.
func (m *Manager) Prev(ctx context.Context) error {
	if !m.enabled {
		return ErrUnavailable
	}
	if m.hub != nil {
		m.hub.FlushPCM()
	}
	return m.client.Prev(ctx, true)
}

// Seek seeks the active track to positionMs milliseconds.
func (m *Manager) Seek(ctx context.Context, positionMs int64) error {
	if !m.enabled {
		return ErrUnavailable
	}
	if m.hub != nil {
		m.hub.FlushPCM()
	}
	return m.client.Seek(ctx, positionMs)
}

// SetShuffle sets context shuffle.
func (m *Manager) SetShuffle(ctx context.Context, enabled bool) error {
	if !m.enabled {
		return ErrUnavailable
	}
	return m.client.SetShuffle(ctx, enabled)
}

// SetRepeatContext sets context repeat.
func (m *Manager) SetRepeatContext(ctx context.Context, enabled bool) error {
	if !m.enabled {
		return ErrUnavailable
	}
	return m.client.SetRepeatContext(ctx, enabled)
}

// SetRepeatTrack sets single-track repeat.
func (m *Manager) SetRepeatTrack(ctx context.Context, enabled bool) error {
	if !m.enabled {
		return ErrUnavailable
	}
	return m.client.SetRepeatTrack(ctx, enabled)
}

// Queue returns the current Spotify Connect play order (including autoplay tracks).
func (m *Manager) Queue(ctx context.Context) (Queue, error) {
	if !m.enabled {
		return Queue{}, ErrUnavailable
	}
	return m.client.GetQueue(ctx)
}

// TargetSpeakerID returns the coordinator speaker ID currently tuned to the Connect stream.
func (m *Manager) TargetSpeakerID() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.targetSpeakerID
}

// SetTargetSpeakerID updates the coordinator speaker ID currently tuned to the Connect stream.
func (m *Manager) SetTargetSpeakerID(id string) {
	m.mu.Lock()
	m.targetSpeakerID = strings.TrimSpace(id)
	m.mu.Unlock()
}

// StreamURLOverride returns any explicitly configured public stream URL override.
func (m *Manager) StreamURLOverride() string {
	return strings.TrimSpace(m.cfg.StreamURL)
}

// ServeStream writes the live 320kbps MP3 audio stream to an HTTP response.
func (m *Manager) ServeStream(w http.ResponseWriter, r *http.Request) {
	if m.hub == nil {
		http.Error(w, "spotify stream is unavailable", http.StatusServiceUnavailable)
		return
	}
	m.hub.ServeStream(w, r)
}

func (m *Manager) restartWithAuthMode(mode string) error {
	m.mu.Lock()
	m.authMode = mode
	m.pairingCache = nil
	oldCancel := m.procCancel
	supCtx := m.parentCtx
	if err := m.writeConfig(mode); err != nil {
		m.mu.Unlock()
		return err
	}
	m.mu.Unlock()

	if oldCancel != nil {
		oldCancel()
	}
	if supCtx != nil && supCtx.Err() == nil {
		m.startDaemonLocked(supCtx)
	}
	return nil
}

func (m *Manager) startDaemonLocked(supCtx context.Context) {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	m.procGen++
	gen := m.procGen
	procCtx, procCancel := context.WithCancel(supCtx)
	m.procCancel = procCancel
	m.mu.Unlock()

	m.wg.Add(1)
	go m.superviseDaemon(supCtx, procCtx, gen)
}

func (m *Manager) superviseDaemon(supCtx, procCtx context.Context, gen uint64) {
	defer m.wg.Done()

	backoff := 500 * time.Millisecond
	for {
		if procCtx.Err() != nil || supCtx.Err() != nil {
			return
		}
		m.mu.Lock()
		isCurrent := m.procGen == gen && !m.closed
		m.mu.Unlock()
		if !isCurrent {
			return
		}

		cmd := exec.Command(m.cfg.BinaryPath, "--config_dir", m.cfg.DataDir)
		cmd.Env = append(os.Environ(),
			"HOME="+m.cfg.DataDir,
			"XDG_CONFIG_HOME="+m.cfg.DataDir,
			"XDG_CACHE_HOME="+m.cfg.DataDir,
		)
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr

		if err := cmd.Start(); err != nil {
			m.logger.Error("failed starting go-librespot", "error", err)
			if !sleepContext(procCtx, backoff) {
				return
			}
			backoff = min(backoff*2, 10*time.Second)
			continue
		}

		m.mu.Lock()
		if m.procGen == gen {
			m.procRunning = true
		}
		m.mu.Unlock()

		waitCh := make(chan error, 1)
		go func() {
			waitCh <- cmd.Wait()
		}()

		var waitErr error
		select {
		case waitErr = <-waitCh:
		case <-procCtx.Done():
			if cmd.Process != nil {
				_ = cmd.Process.Signal(syscall.SIGTERM)
			}
			select {
			case waitErr = <-waitCh:
			case <-time.After(3 * time.Second):
				if cmd.Process != nil {
					_ = cmd.Process.Kill()
				}
				waitErr = <-waitCh
			}
		}

		m.mu.Lock()
		if m.procGen == gen {
			m.procRunning = false
		}
		wasSuperseded := m.procGen != gen || m.closed
		inDeviceAuth := m.authMode == authModeDevice
		m.mu.Unlock()

		if wasSuperseded || procCtx.Err() != nil || supCtx.Err() != nil {
			return
		}

		if waitErr != nil {
			m.logger.Warn("go-librespot exited unexpectedly", "error", waitErr)
		}

		// If device_auth exited without saving credentials (for example pairing code expired),
		// revert to zeroconf so we don't spin generating unattended pairing codes.
		if inDeviceAuth {
			if _, statErr := os.Stat(filepath.Join(m.cfg.DataDir, "credentials.json")); errors.Is(statErr, os.ErrNotExist) {
				m.mu.Lock()
				m.authMode = authModeZeroconf
				m.pairingCache = nil
				_ = m.writeConfig(authModeZeroconf)
				m.mu.Unlock()
			}
		}

		if !sleepContext(procCtx, backoff) {
			return
		}
		backoff = min(backoff*2, 10*time.Second)
	}
}

func (m *Manager) writeConfig(mode string) error {
	if err := os.MkdirAll(m.cfg.DataDir, 0o700); err != nil {
		return fmt.Errorf("create connect config dir: %w", err)
	}
	fifoPath := filepath.Join(m.cfg.DataDir, "audio.fifo")
	content := buildConfigYAML(m.cfg.DeviceName, m.cfg.APIPort, fifoPath, mode)
	cfgPath := filepath.Join(m.cfg.DataDir, "config.yml")
	if err := os.WriteFile(cfgPath, []byte(content), 0o600); err != nil {
		return fmt.Errorf("write go-librespot config: %w", err)
	}
	return nil
}

func buildConfigYAML(deviceName string, apiPort int, fifoPath, authMode string) string {
	var b strings.Builder
	b.WriteString("log_level: \"info\"\n")
	b.WriteString("device_name: " + yamlQuote(deviceName) + "\n")
	b.WriteString("device_type: \"speaker\"\n")
	b.WriteString("bitrate: 320\n")
	b.WriteString("audio_backend: \"pipe\"\n")
	b.WriteString("audio_output_pipe: " + yamlQuote(fifoPath) + "\n")
	b.WriteString("audio_output_pipe_format: \"s16le\"\n")
	b.WriteString("audio_output_pipe_wait_for_reader: false\n")
	b.WriteString("external_volume: true\n")
	b.WriteString("initial_volume: 100\n")
	b.WriteString("ignore_last_volume: true\n")
	b.WriteString("disable_autoplay: false\n")
	b.WriteString("metadata:\n")
	b.WriteString("  enabled: true\n")
	b.WriteString("  context_sweep: false\n")
	b.WriteString("server:\n")
	b.WriteString("  enabled: true\n")
	b.WriteString("  address: \"127.0.0.1\"\n")
	b.WriteString(fmt.Sprintf("  port: %d\n", apiPort))
	b.WriteString("  image_size: \"default\"\n")

	if authMode == authModeDevice {
		b.WriteString("zeroconf_enabled: false\n")
		b.WriteString("credentials:\n")
		b.WriteString("  type: \"device_auth\"\n")
	} else {
		b.WriteString("zeroconf_enabled: true\n")
		b.WriteString("zeroconf_backend: \"builtin\"\n")
		b.WriteString("credentials:\n")
		b.WriteString("  type: \"zeroconf\"\n")
		b.WriteString("  zeroconf:\n")
		b.WriteString("    persist_credentials: true\n")
	}
	return b.String()
}

func yamlQuote(s string) string {
	return strconv.Quote(s)
}
