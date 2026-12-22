package sonos

import (
	"bytes"
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
)

const (
	pathZoneGroupTopology = "/ZoneGroupTopology/Control"
	urnZoneGroupTopology  = "urn:schemas-upnp-org:service:ZoneGroupTopology:1"

	pathContentDirectory = "/MediaServer/ContentDirectory/Control"
	urnContentDirectory  = "urn:schemas-upnp-org:service:ContentDirectory:1"

	pathAVTransport = "/MediaRenderer/AVTransport/Control"
	urnAVTransport  = "urn:schemas-upnp-org:service:AVTransport:1"

	pathRenderingControl = "/MediaRenderer/RenderingControl/Control"
	urnRenderingControl  = "urn:schemas-upnp-org:service:RenderingControl:1"
)

func xmlEscape(s string) string {
	var buf bytes.Buffer
	_ = xml.EscapeText(&buf, []byte(s))
	return buf.String()
}

func soapCall(ctx context.Context, client *http.Client, addr, path, serviceURN, action, innerBodyXML string) ([]byte, error) {
	envelope := fmt.Sprintf(
		`<?xml version="1.0" encoding="utf-8"?>`+
			`<s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/" s:encodingStyle="http://schemas.xmlsoap.org/soap/encoding/">`+
			`<s:Body><u:%s xmlns:u="%s">%s</u:%s></s:Body></s:Envelope>`,
		action, serviceURN, innerBodyXML, action,
	)

	endpoint := "http://" + addr + path
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(envelope))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", `text/xml; charset="utf-8"`)
	req.Header.Set("SOAPAction", fmt.Sprintf(`"%s#%s"`, serviceURN, action))

	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, err
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, parseSOAPFault(resp.StatusCode, body)
	}
	return body, nil
}

func parseSOAPFault(status int, body []byte) error {
	soapErr := &SOAPError{HTTPStatus: status}
	dec := xml.NewDecoder(bytes.NewReader(body))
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
		case "faultcode":
			var val string
			if dec.DecodeElement(&val, &se) == nil {
				soapErr.FaultCode = strings.TrimSpace(val)
			}
		case "faultstring":
			var val string
			if dec.DecodeElement(&val, &se) == nil {
				soapErr.FaultString = strings.TrimSpace(val)
			}
		case "errorCode":
			var val string
			if dec.DecodeElement(&val, &se) == nil {
				soapErr.UPnPErrorCode = strings.TrimSpace(val)
			}
		}
	}
	return soapErr
}

func getZoneGroupState(ctx context.Context, client *http.Client, addr string) (string, error) {
	body, err := soapCall(ctx, client, addr, pathZoneGroupTopology, urnZoneGroupTopology, "GetZoneGroupState", "")
	if err != nil {
		return "", err
	}
	var env struct {
		Body struct {
			Resp struct {
				ZoneGroupState string `xml:"ZoneGroupState"`
			} `xml:"GetZoneGroupStateResponse"`
		} `xml:"Body"`
	}
	if err := xml.Unmarshal(body, &env); err != nil {
		return "", fmt.Errorf("decode GetZoneGroupState response: %w", err)
	}
	return env.Body.Resp.ZoneGroupState, nil
}

func browseContentDirectory(ctx context.Context, client *http.Client, addr, objectID string, startIndex, count int) (string, int, int, error) {
	args := fmt.Sprintf(
		`<ObjectID>%s</ObjectID>`+
			`<BrowseFlag>BrowseDirectChildren</BrowseFlag>`+
			`<Filter>*</Filter>`+
			`<StartingIndex>%d</StartingIndex>`+
			`<RequestedCount>%d</RequestedCount>`+
			`<SortCriteria></SortCriteria>`,
		xmlEscape(objectID), startIndex, count,
	)
	body, err := soapCall(ctx, client, addr, pathContentDirectory, urnContentDirectory, "Browse", args)
	if err != nil {
		return "", 0, 0, err
	}
	var env struct {
		Body struct {
			Resp struct {
				Result         string `xml:"Result"`
				NumberReturned int    `xml:"NumberReturned"`
				TotalMatches   int    `xml:"TotalMatches"`
			} `xml:"BrowseResponse"`
		} `xml:"Body"`
	}
	if err := xml.Unmarshal(body, &env); err != nil {
		return "", 0, 0, fmt.Errorf("decode Browse response: %w", err)
	}
	return env.Body.Resp.Result, env.Body.Resp.NumberReturned, env.Body.Resp.TotalMatches, nil
}

func setAVTransportURI(ctx context.Context, client *http.Client, addr, uri, metadata string) error {
	args := fmt.Sprintf(
		`<InstanceID>0</InstanceID><CurrentURI>%s</CurrentURI><CurrentURIMetaData>%s</CurrentURIMetaData>`,
		xmlEscape(uri), xmlEscape(metadata),
	)
	_, err := soapCall(ctx, client, addr, pathAVTransport, urnAVTransport, "SetAVTransportURI", args)
	return err
}

func playAVTransport(ctx context.Context, client *http.Client, addr string) error {
	_, err := soapCall(ctx, client, addr, pathAVTransport, urnAVTransport, "Play", `<InstanceID>0</InstanceID><Speed>1</Speed>`)
	return err
}

func pauseAVTransport(ctx context.Context, client *http.Client, addr string) error {
	_, err := soapCall(ctx, client, addr, pathAVTransport, urnAVTransport, "Pause", `<InstanceID>0</InstanceID>`)
	return err
}

func stopAVTransport(ctx context.Context, client *http.Client, addr string) error {
	_, err := soapCall(ctx, client, addr, pathAVTransport, urnAVTransport, "Stop", `<InstanceID>0</InstanceID>`)
	return err
}

func nextAVTransport(ctx context.Context, client *http.Client, addr string) error {
	_, err := soapCall(ctx, client, addr, pathAVTransport, urnAVTransport, "Next", `<InstanceID>0</InstanceID>`)
	return err
}

func previousAVTransport(ctx context.Context, client *http.Client, addr string) error {
	_, err := soapCall(ctx, client, addr, pathAVTransport, urnAVTransport, "Previous", `<InstanceID>0</InstanceID>`)
	return err
}

func becomeCoordinatorOfStandaloneGroup(ctx context.Context, client *http.Client, addr string) error {
	_, err := soapCall(ctx, client, addr, pathAVTransport, urnAVTransport, "BecomeCoordinatorOfStandaloneGroup", `<InstanceID>0</InstanceID>`)
	return err
}

func removeAllTracksFromQueue(ctx context.Context, client *http.Client, addr string) error {
	_, err := soapCall(ctx, client, addr, pathAVTransport, urnAVTransport, "RemoveAllTracksFromQueue", `<InstanceID>0</InstanceID>`)
	return err
}

func removeTrackFromQueue(ctx context.Context, client *http.Client, addr, objectID string) error {
	args := fmt.Sprintf(`<InstanceID>0</InstanceID><ObjectID>%s</ObjectID><UpdateID>0</UpdateID>`, xmlEscape(objectID))
	_, err := soapCall(ctx, client, addr, pathAVTransport, urnAVTransport, "RemoveTrackFromQueue", args)
	return err
}

func removeTrackRangeFromQueue(ctx context.Context, client *http.Client, addr string, startingIndex, numTracks int) error {
	if numTracks <= 0 {
		return nil
	}
	if startingIndex < 1 {
		return fmt.Errorf("%w: startingIndex must be >= 1", ErrInvalidArgument)
	}
	args := fmt.Sprintf(
		`<InstanceID>0</InstanceID><UpdateID>0</UpdateID><StartingIndex>%d</StartingIndex><NumberOfTracks>%d</NumberOfTracks>`,
		startingIndex, numTracks,
	)
	_, err := soapCall(ctx, client, addr, pathAVTransport, urnAVTransport, "RemoveTrackRangeFromQueue", args)
	return err
}

func addURIToQueue(ctx context.Context, client *http.Client, addr, uri, metadata string) (int, error) {
	args := fmt.Sprintf(
		`<InstanceID>0</InstanceID>`+
			`<EnqueuedURI>%s</EnqueuedURI>`+
			`<EnqueuedURIMetaData>%s</EnqueuedURIMetaData>`+
			`<DesiredFirstTrackNumberEnqueued>0</DesiredFirstTrackNumberEnqueued>`+
			`<EnqueueAsNext>0</EnqueueAsNext>`,
		xmlEscape(uri), xmlEscape(metadata),
	)
	body, err := soapCall(ctx, client, addr, pathAVTransport, urnAVTransport, "AddURIToQueue", args)
	if err != nil {
		return 0, err
	}
	var env struct {
		Body struct {
			Resp struct {
				NumTracksAdded int `xml:"NumTracksAdded"`
				NewQueueLength int `xml:"NewQueueLength"`
			} `xml:"AddURIToQueueResponse"`
		} `xml:"Body"`
	}
	if xml.Unmarshal(body, &env) != nil {
		return 0, nil
	}
	if env.Body.Resp.NumTracksAdded > 0 {
		return env.Body.Resp.NumTracksAdded, nil
	}
	return env.Body.Resp.NewQueueLength, nil
}

func getTransportSettings(ctx context.Context, client *http.Client, addr string) (string, error) {
	body, err := soapCall(ctx, client, addr, pathAVTransport, urnAVTransport, "GetTransportSettings", `<InstanceID>0</InstanceID>`)
	if err != nil {
		return "", err
	}
	var env struct {
		Body struct {
			Resp struct {
				PlayMode string `xml:"PlayMode"`
			} `xml:"GetTransportSettingsResponse"`
		} `xml:"Body"`
	}
	if err := xml.Unmarshal(body, &env); err != nil {
		return "", fmt.Errorf("decode GetTransportSettings response: %w", err)
	}
	return strings.TrimSpace(env.Body.Resp.PlayMode), nil
}

func setPlayMode(ctx context.Context, client *http.Client, addr, playMode string) error {
	args := fmt.Sprintf(`<InstanceID>0</InstanceID><NewPlayMode>%s</NewPlayMode>`, xmlEscape(playMode))
	_, err := soapCall(ctx, client, addr, pathAVTransport, urnAVTransport, "SetPlayMode", args)
	return err
}

func seekTrack(ctx context.Context, client *http.Client, addr string, trackNum int) error {
	args := fmt.Sprintf(`<InstanceID>0</InstanceID><Unit>TRACK_NR</Unit><Target>%d</Target>`, trackNum)
	_, err := soapCall(ctx, client, addr, pathAVTransport, urnAVTransport, "Seek", args)
	return err
}

func seekTime(ctx context.Context, client *http.Client, addr, relTime string) error {
	args := fmt.Sprintf(`<InstanceID>0</InstanceID><Unit>REL_TIME</Unit><Target>%s</Target>`, xmlEscape(relTime))
	_, err := soapCall(ctx, client, addr, pathAVTransport, urnAVTransport, "Seek", args)
	return err
}

func getTransportInfo(ctx context.Context, client *http.Client, addr string) (string, error) {
	body, err := soapCall(ctx, client, addr, pathAVTransport, urnAVTransport, "GetTransportInfo", `<InstanceID>0</InstanceID>`)
	if err != nil {
		return "", err
	}
	var env struct {
		Body struct {
			Resp struct {
				CurrentTransportState string `xml:"CurrentTransportState"`
			} `xml:"GetTransportInfoResponse"`
		} `xml:"Body"`
	}
	if err := xml.Unmarshal(body, &env); err != nil {
		return "", fmt.Errorf("decode GetTransportInfo response: %w", err)
	}
	return env.Body.Resp.CurrentTransportState, nil
}

func getMediaInfo(ctx context.Context, client *http.Client, addr string) (string, string, error) {
	body, err := soapCall(ctx, client, addr, pathAVTransport, urnAVTransport, "GetMediaInfo", `<InstanceID>0</InstanceID>`)
	if err != nil {
		return "", "", err
	}
	var env struct {
		Body struct {
			Resp struct {
				CurrentURI         string `xml:"CurrentURI"`
				CurrentURIMetaData string `xml:"CurrentURIMetaData"`
			} `xml:"GetMediaInfoResponse"`
		} `xml:"Body"`
	}
	if err := xml.Unmarshal(body, &env); err != nil {
		return "", "", fmt.Errorf("decode GetMediaInfo response: %w", err)
	}
	return env.Body.Resp.CurrentURI, env.Body.Resp.CurrentURIMetaData, nil
}

type positionInfo struct {
	Track         int
	TrackDuration string
	TrackMetaData string
	TrackURI      string
	RelTime       string
}

func getPositionInfo(ctx context.Context, client *http.Client, addr string) (positionInfo, error) {
	body, err := soapCall(ctx, client, addr, pathAVTransport, urnAVTransport, "GetPositionInfo", `<InstanceID>0</InstanceID>`)
	if err != nil {
		return positionInfo{}, err
	}
	var env struct {
		Body struct {
			Resp struct {
				Track         int    `xml:"Track"`
				TrackDuration string `xml:"TrackDuration"`
				TrackMetaData string `xml:"TrackMetaData"`
				TrackURI      string `xml:"TrackURI"`
				RelTime       string `xml:"RelTime"`
			} `xml:"GetPositionInfoResponse"`
		} `xml:"Body"`
	}
	if err := xml.Unmarshal(body, &env); err != nil {
		return positionInfo{}, fmt.Errorf("decode GetPositionInfo response: %w", err)
	}
	return positionInfo{
		Track:         env.Body.Resp.Track,
		TrackDuration: strings.TrimSpace(env.Body.Resp.TrackDuration),
		TrackMetaData: env.Body.Resp.TrackMetaData,
		TrackURI:      strings.TrimSpace(env.Body.Resp.TrackURI),
		RelTime:       strings.TrimSpace(env.Body.Resp.RelTime),
	}, nil
}

func getVolume(ctx context.Context, client *http.Client, addr string) (int, error) {
	body, err := soapCall(ctx, client, addr, pathRenderingControl, urnRenderingControl, "GetVolume", `<InstanceID>0</InstanceID><Channel>Master</Channel>`)
	if err != nil {
		return -1, err
	}
	var env struct {
		Body struct {
			Resp struct {
				CurrentVolume string `xml:"CurrentVolume"`
			} `xml:"GetVolumeResponse"`
		} `xml:"Body"`
	}
	if err := xml.Unmarshal(body, &env); err != nil {
		return -1, fmt.Errorf("decode GetVolume response: %w", err)
	}
	vol, err := strconv.Atoi(strings.TrimSpace(env.Body.Resp.CurrentVolume))
	if err != nil {
		return -1, err
	}
	return vol, nil
}

func setVolume(ctx context.Context, client *http.Client, addr string, volume int) error {
	args := fmt.Sprintf(`<InstanceID>0</InstanceID><Channel>Master</Channel><DesiredVolume>%d</DesiredVolume>`, volume)
	_, err := soapCall(ctx, client, addr, pathRenderingControl, urnRenderingControl, "SetVolume", args)
	return err
}
