package sonos

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"net/url"
	"sort"
	"strconv"
	"strings"
)

type xmlZoneGroups struct {
	Groups []xmlZoneGroup `xml:"ZoneGroup"`
}

type xmlZoneGroup struct {
	Coordinator string               `xml:"Coordinator,attr"`
	ID          string               `xml:"ID,attr"`
	Members     []xmlZoneGroupMember `xml:"ZoneGroupMember"`
}

type xmlZoneGroupMember struct {
	UUID         string `xml:"UUID,attr"`
	Location     string `xml:"Location,attr"`
	ZoneName     string `xml:"ZoneName,attr"`
	Invisible    string `xml:"Invisible,attr"`
	IsZoneBridge string `xml:"IsZoneBridge,attr"`
}

func parseZoneGroupState(rawXML string) ([]Speaker, []Group, error) {
	trimmed := strings.TrimSpace(rawXML)
	if trimmed == "" {
		return nil, nil, fmt.Errorf("empty zone group state")
	}

	var groupsPayload xmlZoneGroups
	if strings.Contains(trimmed, "<ZoneGroupState") {
		var wrapper struct {
			ZoneGroups xmlZoneGroups `xml:"ZoneGroups"`
		}
		if err := xml.Unmarshal([]byte(trimmed), &wrapper); err != nil {
			return nil, nil, fmt.Errorf("parse ZoneGroupState wrapper: %w", err)
		}
		groupsPayload = wrapper.ZoneGroups
	} else {
		if err := xml.Unmarshal([]byte(trimmed), &groupsPayload); err != nil {
			return nil, nil, fmt.Errorf("parse ZoneGroups: %w", err)
		}
	}

	var (
		speakers []Speaker
		groups   []Group
	)

	for _, zg := range groupsPayload.Groups {
		var visible []Speaker
		for _, m := range zg.Members {
			if m.Invisible == "1" || m.IsZoneBridge == "1" || strings.TrimSpace(m.Location) == "" {
				continue
			}
			u, err := url.Parse(strings.TrimSpace(m.Location))
			if err != nil || u.Hostname() == "" {
				continue
			}
			port := 1400
			if p := u.Port(); p != "" {
				if parsed, err := strconv.Atoi(p); err == nil && parsed > 0 {
					port = parsed
				}
			}
			visible = append(visible, Speaker{
				ID:            strings.TrimSpace(m.UUID),
				Name:          strings.TrimSpace(m.ZoneName),
				IP:            u.Hostname(),
				Port:          port,
				GroupID:       strings.TrimSpace(zg.ID),
				CoordinatorID: strings.TrimSpace(zg.Coordinator),
				IsCoordinator: strings.TrimSpace(m.UUID) == strings.TrimSpace(zg.Coordinator),
				Volume:        -1,
			})
		}

		if len(visible) == 0 {
			continue
		}

		// Order members with coordinator first, then remaining members alphabetically.
		sort.Slice(visible, func(i, j int) bool {
			if visible[i].IsCoordinator != visible[j].IsCoordinator {
				return visible[i].IsCoordinator
			}
			return strings.ToLower(visible[i].Name) < strings.ToLower(visible[j].Name)
		})

		coordName := visible[0].Name
		for _, sp := range visible {
			if sp.ID == zg.Coordinator {
				coordName = sp.Name
				break
			}
		}

		memberIDs := make([]string, 0, len(visible))
		for _, sp := range visible {
			memberIDs = append(memberIDs, sp.ID)
			speakers = append(speakers, sp)
		}

		groups = append(groups, Group{
			ID:              strings.TrimSpace(zg.ID),
			CoordinatorID:   strings.TrimSpace(zg.Coordinator),
			CoordinatorName: coordName,
			MemberIDs:       memberIDs,
			Members:         visible,
		})
	}

	sort.Slice(speakers, func(i, j int) bool {
		return strings.ToLower(speakers[i].Name) < strings.ToLower(speakers[j].Name)
	})
	sort.Slice(groups, func(i, j int) bool {
		return strings.ToLower(groups[i].CoordinatorName) < strings.ToLower(groups[j].CoordinatorName)
	})

	return speakers, groups, nil
}

type didlEntry struct {
	ID          string
	Title       string
	Creator     string
	Album       string
	Class       string
	AlbumArtURI string
	Description string
	Type        string
	URI         string
	Duration    string
	ResMD       string
}

func parseDIDLStations(resultXML, source, speakerBaseURL string) ([]Station, error) {
	entries, err := parseDIDLEntries(resultXML)
	if err != nil {
		return nil, err
	}

	baseURL := strings.TrimRight(speakerBaseURL, "/")
	stations := make([]Station, 0, len(entries))
	for _, entry := range entries {
		uri := strings.TrimSpace(entry.URI)
		if uri == "" {
			continue
		}
		art := strings.TrimSpace(entry.AlbumArtURI)
		if strings.HasPrefix(art, "/") && baseURL != "" {
			art = baseURL + art
		}

		title := strings.TrimSpace(entry.Title)
		if title == "" {
			title = uri
		}

		meta := strings.TrimSpace(entry.ResMD)
		if meta == "" {
			meta = synthesizeRadioMetaData(entry.ID, title, entry.Class, uri)
		}

		id := strings.TrimSpace(entry.ID)
		if id == "" {
			id = source + ":" + uri
		}

		stations = append(stations, Station{
			ID:          id,
			Title:       title,
			Source:      source,
			Description: strings.TrimSpace(entry.Description),
			Type:        strings.TrimSpace(entry.Type),
			URI:         uri,
			MetaData:    meta,
			AlbumArtURI: art,
		})
	}
	return stations, nil
}

func synthesizeRadioMetaData(id, title, class, uri string) string {
	if strings.TrimSpace(class) == "" {
		class = "object.item.audioItem.audioBroadcast"
	}
	if strings.TrimSpace(id) == "" {
		id = "R:0/0/0"
	}
	return fmt.Sprintf(
		`<DIDL-Lite xmlns:dc="http://purl.org/dc/elements/1.1/" `+
			`xmlns:upnp="urn:schemas-upnp-org:metadata-1-0/upnp/" `+
			`xmlns:r="urn:schemas-rinconnetworks-com:metadata-1-0/" `+
			`xmlns="urn:schemas-upnp-org:metadata-1-0/DIDL-Lite/">`+
			`<item id="%s" parentID="R:0/0" restricted="true">`+
			`<dc:title>%s</dc:title>`+
			`<upnp:class>%s</upnp:class>`+
			`<desc id="cdudn" nameSpace="urn:schemas-rinconnetworks-com:metadata-1-0/">SA_RINCON65031_</desc>`+
			`<res protocolInfo="sonos.com-http:*:*:*">%s</res>`+
			`</item></DIDL-Lite>`,
		xmlEscape(id), xmlEscape(title), xmlEscape(class), xmlEscape(uri),
	)
}

func parseDIDLEntries(resultXML string) ([]didlEntry, error) {
	trimmed := strings.TrimSpace(resultXML)
	if trimmed == "" {
		return nil, nil
	}

	dec := xml.NewDecoder(strings.NewReader(trimmed))
	var entries []didlEntry
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("parse DIDL-Lite: %w", err)
		}
		se, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}
		if se.Name.Local != "item" && se.Name.Local != "container" {
			continue
		}

		entry, err := decodeDIDLNode(dec, se)
		if err != nil {
			return nil, err
		}
		entries = append(entries, entry)
	}
	return entries, nil
}

func decodeDIDLNode(dec *xml.Decoder, start xml.StartElement) (didlEntry, error) {
	var entry didlEntry
	for _, attr := range start.Attr {
		if attr.Name.Local == "id" {
			entry.ID = attr.Value
			break
		}
	}

	for {
		tok, err := dec.Token()
		if err != nil {
			return entry, fmt.Errorf("decode DIDL %s: %w", start.Name.Local, err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if t.Name.Local == "res" && entry.Duration == "" {
				for _, attr := range t.Attr {
					if attr.Name.Local == "duration" {
						entry.Duration = attr.Value
						break
					}
				}
			}
			var val string
			if err := dec.DecodeElement(&val, &t); err != nil {
				return entry, err
			}
			switch t.Name.Local {
			case "title":
				if entry.Title == "" {
					entry.Title = val
				}
			case "creator":
				if entry.Creator == "" {
					entry.Creator = val
				}
			case "album":
				if entry.Album == "" {
					entry.Album = val
				}
			case "class":
				if entry.Class == "" {
					entry.Class = val
				}
			case "albumArtURI":
				if entry.AlbumArtURI == "" {
					entry.AlbumArtURI = val
				}
			case "description":
				if entry.Description == "" {
					entry.Description = val
				}
			case "type":
				if entry.Type == "" {
					entry.Type = val
				}
			case "res":
				if entry.URI == "" {
					entry.URI = val
				}
			case "resMD":
				if entry.ResMD == "" {
					entry.ResMD = val
				}
			}
		case xml.EndElement:
			if t.Name.Local == start.Name.Local {
				return entry, nil
			}
		}
	}
}

// parseNowPlaying extracts a clean display string from Sonos media and track DIDL-Lite metadata.
func parseNowPlaying(mediaMetaData, trackMetaData string) string {
	mediaTitle, mediaStream := extractTitleAndStream(mediaMetaData)
	trackTitle, trackStream := extractTitleAndStream(trackMetaData)

	primary := cleanDisplayText(mediaTitle)
	secondary := cleanDisplayText(trackStream)
	if secondary == "" {
		secondary = cleanDisplayText(mediaStream)
	}
	if secondary == "" {
		secondary = cleanDisplayText(trackTitle)
	}
	if primary == "" {
		primary = cleanDisplayText(trackTitle)
		if strings.EqualFold(primary, secondary) {
			secondary = ""
		}
	}

	switch {
	case primary != "" && secondary != "" && !strings.EqualFold(primary, secondary):
		return primary + " — " + secondary
	case primary != "":
		return primary
	case secondary != "":
		return secondary
	default:
		return ""
	}
}

func extractTitleAndStream(metaXML string) (string, string) {
	trimmed := strings.TrimSpace(metaXML)
	if trimmed == "" || strings.EqualFold(trimmed, "NOT_IMPLEMENTED") {
		return "", ""
	}
	dec := xml.NewDecoder(bytes.NewReader([]byte(trimmed)))
	var title, streamContent string
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		se, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}
		switch se.Name.Local {
		case "title":
			var val string
			if dec.DecodeElement(&val, &se) == nil && title == "" {
				title = strings.TrimSpace(val)
			}
		case "streamContent":
			var val string
			if dec.DecodeElement(&val, &se) == nil && streamContent == "" {
				streamContent = strings.TrimSpace(val)
			}
		}
	}
	return title, streamContent
}

func cleanDisplayText(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	lower := strings.ToLower(s)
	if strings.Contains(lower, "://") || strings.HasPrefix(lower, "x-sonos") || strings.HasPrefix(lower, "x-rincon") {
		return ""
	}
	return s
}

func isContainerStation(st Station) bool {
	uri := strings.ToLower(strings.TrimSpace(st.URI))
	if strings.HasPrefix(uri, "x-rincon-cpcontainer:") || strings.HasPrefix(uri, "x-rincon-playlist:") {
		return true
	}
	if strings.EqualFold(strings.TrimSpace(st.Type), "container") {
		for _, directPrefix := range []string{
			"x-sonosapi-stream:",
			"x-sonosapi-radio:",
			"x-sonosapi-hls:",
			"x-rincon-mp3radio:",
			"hls-radio:",
			"aac:",
			"http://",
			"https://",
		} {
			if strings.HasPrefix(uri, directPrefix) {
				return false
			}
		}
		return true
	}
	return false
}

func resolveAlbumArtURI(raw, speakerBaseURL string) string {
	art := strings.TrimSpace(raw)
	if strings.HasPrefix(art, "/") {
		baseURL := strings.TrimRight(speakerBaseURL, "/")
		if baseURL != "" {
			return baseURL + art
		}
	}
	return art
}

func parseSonosDurationMs(raw string) int64 {
	s := strings.TrimSpace(raw)
	if s == "" || strings.EqualFold(s, "NOT_IMPLEMENTED") {
		return 0
	}
	if dot := strings.IndexByte(s, '.'); dot >= 0 {
		s = s[:dot]
	}
	parts := strings.Split(s, ":")
	var h, m, sec int64
	var err error
	switch len(parts) {
	case 3:
		h, err = strconv.ParseInt(parts[0], 10, 64)
		if err != nil || h < 0 {
			return 0
		}
		m, err = strconv.ParseInt(parts[1], 10, 64)
		if err != nil || m < 0 {
			return 0
		}
		sec, err = strconv.ParseInt(parts[2], 10, 64)
		if err != nil || sec < 0 {
			return 0
		}
	case 2:
		m, err = strconv.ParseInt(parts[0], 10, 64)
		if err != nil || m < 0 {
			return 0
		}
		sec, err = strconv.ParseInt(parts[1], 10, 64)
		if err != nil || sec < 0 {
			return 0
		}
	default:
		return 0
	}
	totalMs := (h*3600 + m*60 + sec) * 1000
	if totalMs <= 0 {
		return 0
	}
	return totalMs
}

func formatSonosDuration(ms int64) string {
	if ms < 0 {
		ms = 0
	}
	totalSec := ms / 1000
	h := totalSec / 3600
	m := (totalSec % 3600) / 60
	s := totalSec % 60
	return fmt.Sprintf("%d:%02d:%02d", h, m, s)
}

func extractSpotifyTrackURI(sonosURI string) string {
	s := strings.TrimSpace(sonosURI)
	if s == "" {
		return ""
	}
	if q := strings.IndexByte(s, '?'); q >= 0 {
		s = s[:q]
	}
	lower := strings.ToLower(s)
	if strings.HasPrefix(lower, "x-sonos-spotify:") {
		s = s[len("x-sonos-spotify:"):]
	}
	if unescaped, err := url.QueryUnescape(s); err == nil {
		s = unescaped
	}
	ref, err := ParseSpotifyURI(s)
	if err != nil || ref.Kind != "track" {
		return ""
	}
	return "spotify:track:" + ref.ID
}

func parseCurrentTrack(pos positionInfo, currentURI, speakerBaseURL string) *CurrentTrack {
	ct := &CurrentTrack{
		TrackURI:   strings.TrimSpace(pos.TrackURI),
		SpotifyURI: extractSpotifyTrackURI(pos.TrackURI),
		PositionMs: parseSonosDurationMs(pos.RelTime),
		DurationMs: parseSonosDurationMs(pos.TrackDuration),
	}
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(currentURI)), "x-rincon-queue:") && pos.Track > 0 {
		ct.QueueIndex = pos.Track
	}

	meta := strings.TrimSpace(pos.TrackMetaData)
	if meta != "" && !strings.EqualFold(meta, "NOT_IMPLEMENTED") {
		if entries, err := parseDIDLEntries(meta); err == nil && len(entries) > 0 {
			e := entries[0]
			ct.Title = cleanDisplayText(e.Title)
			ct.Artist = strings.TrimSpace(e.Creator)
			ct.Album = strings.TrimSpace(e.Album)
			ct.AlbumArtURI = resolveAlbumArtURI(e.AlbumArtURI, speakerBaseURL)
			if ct.TrackURI == "" {
				ct.TrackURI = strings.TrimSpace(e.URI)
				if ct.SpotifyURI == "" {
					ct.SpotifyURI = extractSpotifyTrackURI(ct.TrackURI)
				}
			}
			if ct.DurationMs == 0 {
				ct.DurationMs = parseSonosDurationMs(e.Duration)
			}
		}
	}

	if ct.Title == "" && ct.Artist == "" && ct.TrackURI == "" && ct.DurationMs == 0 {
		return nil
	}
	return ct
}

func parseDIDLQueueItems(resultXML, speakerBaseURL string, startPos int) ([]QueueItem, error) {
	entries, err := parseDIDLEntries(resultXML)
	if err != nil {
		return nil, err
	}
	if startPos <= 0 {
		startPos = 1
	}
	items := make([]QueueItem, 0, len(entries))
	for i, e := range entries {
		pos := startPos + i
		objID := strings.TrimSpace(e.ID)
		if strings.HasPrefix(objID, "Q:0/") {
			if n, convErr := strconv.Atoi(strings.TrimPrefix(objID, "Q:0/")); convErr == nil && n > 0 {
				pos = n
			}
		}
		if objID == "" {
			objID = fmt.Sprintf("Q:0/%d", pos)
		}
		uri := strings.TrimSpace(e.URI)
		title := strings.TrimSpace(e.Title)
		if title == "" {
			title = uri
		}
		items = append(items, QueueItem{
			Position:    pos,
			ObjectID:    objID,
			Title:       title,
			Artist:      strings.TrimSpace(e.Creator),
			Album:       strings.TrimSpace(e.Album),
			AlbumArtURI: resolveAlbumArtURI(e.AlbumArtURI, speakerBaseURL),
			URI:         uri,
			SpotifyURI:  extractSpotifyTrackURI(uri),
			DurationMs:  parseSonosDurationMs(e.Duration),
		})
	}
	return items, nil
}
