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
	Class       string
	AlbumArtURI string
	Description string
	Type        string
	URI         string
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
			var val string
			if err := dec.DecodeElement(&val, &t); err != nil {
				return entry, err
			}
			switch t.Name.Local {
			case "title":
				if entry.Title == "" {
					entry.Title = val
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
