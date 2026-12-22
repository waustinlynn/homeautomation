package sonos

import (
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

// SpotifyRef identifies a playable Spotify playlist, album, or track.
type SpotifyRef struct {
	Kind string
	ID   string
}

type spotifyAccount struct {
	SID  int
	SN   int
	Desc string
}

var (
	spotifyIDRegexp = regexp.MustCompile(`^[A-Za-z0-9]+$`)
	descTagRegexp   = regexp.MustCompile(`<desc[^>]*>([^<]+)</desc>`)
)

// ParseSpotifyURI parses spotify:* URIs and https://open.spotify.com/* URLs
// into a normalized playlist, album, or track reference.
func ParseSpotifyURI(raw string) (SpotifyRef, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return SpotifyRef{}, fmt.Errorf("%w: spotify uri is required", ErrInvalidArgument)
	}

	if strings.HasPrefix(strings.ToLower(trimmed), "spotify:") {
		parts := strings.Split(trimmed, ":")
		// Standard: spotify:<kind>:<id>
		if len(parts) == 3 {
			return validateSpotifyRef(parts[1], parts[2])
		}
		// Legacy: spotify:user:<user>:playlist:<id>
		if len(parts) == 5 && strings.EqualFold(parts[1], "user") && strings.EqualFold(parts[3], "playlist") {
			return validateSpotifyRef("playlist", parts[4])
		}
		return SpotifyRef{}, fmt.Errorf("%w: unsupported spotify uri format", ErrInvalidArgument)
	}

	u, err := url.Parse(trimmed)
	if err != nil || !strings.EqualFold(u.Host, "open.spotify.com") || (u.Scheme != "https" && u.Scheme != "http") {
		return SpotifyRef{}, fmt.Errorf("%w: unsupported spotify uri format", ErrInvalidArgument)
	}

	path := strings.Trim(u.Path, "/")
	if path == "" {
		return SpotifyRef{}, fmt.Errorf("%w: missing spotify resource path", ErrInvalidArgument)
	}
	segments := strings.Split(path, "/")
	if len(segments) > 0 && strings.HasPrefix(strings.ToLower(segments[0]), "intl-") {
		segments = segments[1:]
	}
	// Legacy URLs: /user/<user>/playlist/<id>
	if len(segments) >= 4 && strings.EqualFold(segments[0], "user") && strings.EqualFold(segments[2], "playlist") {
		return validateSpotifyRef("playlist", segments[3])
	}
	if len(segments) < 2 {
		return SpotifyRef{}, fmt.Errorf("%w: missing spotify resource id", ErrInvalidArgument)
	}
	return validateSpotifyRef(segments[0], segments[1])
}

func validateSpotifyRef(kind, id string) (SpotifyRef, error) {
	k := strings.ToLower(strings.TrimSpace(kind))
	cleanID := strings.TrimSpace(id)
	switch k {
	case "playlist", "album", "track":
	default:
		return SpotifyRef{}, fmt.Errorf("%w: unsupported spotify resource type %q", ErrInvalidArgument, kind)
	}
	if !spotifyIDRegexp.MatchString(cleanID) {
		return SpotifyRef{}, fmt.Errorf("%w: invalid spotify resource id", ErrInvalidArgument)
	}
	return SpotifyRef{Kind: k, ID: cleanID}, nil
}

func spotifyServiceDesc(sid int) string {
	serviceType := sid*256 + 7
	return fmt.Sprintf("SA_RINCON%d_X_#Svc%d-0-Token", serviceType, serviceType)
}

func buildSonosSpotifyMedia(ref SpotifyRef, title string, acct spotifyAccount) (uri, metadata string) {
	return buildSonosSpotifyTrackMedia(ref, SpotifyTrack{Title: title}, acct)
}

func buildSonosSpotifyTrackMedia(ref SpotifyRef, tr SpotifyTrack, acct spotifyAccount) (uri, metadata string) {
	cleanTitle := strings.TrimSpace(tr.Title)
	if cleanTitle == "" {
		cleanTitle = "Spotify " + ref.Kind
	}
	desc := strings.TrimSpace(acct.Desc)
	if desc == "" {
		desc = spotifyServiceDesc(acct.SID)
	}

	encoded := fmt.Sprintf("spotify%%3a%s%%3a%s", ref.Kind, ref.ID)
	var itemID, upnpClass string
	switch ref.Kind {
	case "playlist":
		itemID = "1006206c" + encoded
		uri = fmt.Sprintf("x-rincon-cpcontainer:%s?sid=%d&flags=8300&sn=%d", itemID, acct.SID, acct.SN)
		upnpClass = "object.container.playlistContainer"
	case "album":
		itemID = "1004206c" + encoded
		uri = fmt.Sprintf("x-rincon-cpcontainer:%s?sid=%d&flags=8300&sn=%d", itemID, acct.SID, acct.SN)
		upnpClass = "object.container.album.musicAlbum"
	case "track":
		itemID = "00032020" + encoded
		uri = fmt.Sprintf("x-sonos-spotify:%s?sid=%d&flags=8224&sn=%d", encoded, acct.SID, acct.SN)
		upnpClass = "object.item.audioItem.musicTrack"
	}

	var extra strings.Builder
	if artist := strings.TrimSpace(tr.Artist); artist != "" {
		extra.WriteString("<dc:creator>")
		extra.WriteString(xmlEscape(artist))
		extra.WriteString("</dc:creator>")
	}
	if album := strings.TrimSpace(tr.Album); album != "" {
		extra.WriteString("<upnp:album>")
		extra.WriteString(xmlEscape(album))
		extra.WriteString("</upnp:album>")
	}

	metadata = fmt.Sprintf(
		`<DIDL-Lite xmlns:dc="http://purl.org/dc/elements/1.1/" `+
			`xmlns:upnp="urn:schemas-upnp-org:metadata-1-0/upnp/" `+
			`xmlns:r="urn:schemas-rinconnetworks-com:metadata-1-0/" `+
			`xmlns="urn:schemas-upnp-org:metadata-1-0/DIDL-Lite/">`+
			`<item id="%s" restricted="true">`+
			`<dc:title>%s</dc:title>`+
			`%s`+
			`<upnp:class>%s</upnp:class>`+
			`<desc id="cdudn" nameSpace="urn:schemas-rinconnetworks-com:metadata-1-0/">%s</desc>`+
			`</item></DIDL-Lite>`,
		xmlEscape(itemID), xmlEscape(cleanTitle), extra.String(), upnpClass, xmlEscape(desc),
	)
	return uri, metadata
}

func detectSpotifyAccountFromStations(stations []Station) (spotifyAccount, bool) {
	for _, st := range stations {
		if !strings.Contains(strings.ToLower(st.URI), "spotify") {
			continue
		}
		sid, sn, ok := parseSIDSNSFromURI(st.URI)
		if !ok || sid <= 0 {
			continue
		}
		desc := spotifyServiceDesc(sid)
		if m := descTagRegexp.FindStringSubmatch(st.MetaData); len(m) == 2 {
			if candidate := strings.TrimSpace(m[1]); strings.HasPrefix(candidate, "SA_RINCON") {
				desc = candidate
			}
		}
		return spotifyAccount{SID: sid, SN: sn, Desc: desc}, true
	}
	return spotifyAccount{}, false
}

func parseSIDSNSFromURI(rawURI string) (sid, sn int, ok bool) {
	idx := strings.IndexByte(rawURI, '?')
	if idx < 0 || idx+1 >= len(rawURI) {
		return 0, 0, false
	}
	q, err := url.ParseQuery(rawURI[idx+1:])
	if err != nil {
		return 0, 0, false
	}
	sidVal := strings.TrimSpace(q.Get("sid"))
	if sidVal == "" {
		return 0, 0, false
	}
	parsedSID, err := strconv.Atoi(sidVal)
	if err != nil || parsedSID <= 0 {
		return 0, 0, false
	}
	parsedSN := 0
	if snVal := strings.TrimSpace(q.Get("sn")); snVal != "" {
		if v, err := strconv.Atoi(snVal); err == nil && v >= 0 {
			parsedSN = v
		}
	}
	return parsedSID, parsedSN, true
}
