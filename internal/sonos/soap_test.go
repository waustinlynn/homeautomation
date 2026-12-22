package sonos

import (
	"context"
	"encoding/xml"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSOAPCallAndXMLEscaping(t *testing.T) {
	var gotAction, gotContentType, gotBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAction = r.Header.Get("SOAPAction")
		gotContentType = r.Header.Get("Content-Type")
		b, _ := io.ReadAll(r.Body)
		gotBody = string(b)
		w.Header().Set("Content-Type", "text/xml; charset=utf-8")
		_, _ = io.WriteString(w, `<?xml version="1.0"?><s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/"><s:Body><u:SetAVTransportURIResponse xmlns:u="urn:schemas-upnp-org:service:AVTransport:1"/></s:Body></s:Envelope>`)
	}))
	defer srv.Close()

	addr := strings.TrimPrefix(srv.URL, "http://")
	uri := "x-sonosapi-stream:s32830?sid=254&flags=8224"
	meta := `<DIDL-Lite><item><dc:title>Rock & Roll</dc:title></item></DIDL-Lite>`

	if err := setAVTransportURI(context.Background(), srv.Client(), addr, uri, meta); err != nil {
		t.Fatalf("setAVTransportURI failed: %v", err)
	}

	if gotAction != `"urn:schemas-upnp-org:service:AVTransport:1#SetAVTransportURI"` {
		t.Errorf("unexpected SOAPAction header: %q", gotAction)
	}
	if !strings.Contains(gotContentType, "text/xml") {
		t.Errorf("unexpected Content-Type: %q", gotContentType)
	}

	// Ensure XML parser decodes the envelope back into exact uri & meta strings.
	var env struct {
		Body struct {
			Action struct {
				URI  string `xml:"CurrentURI"`
				Meta string `xml:"CurrentURIMetaData"`
			} `xml:"SetAVTransportURI"`
		} `xml:"Body"`
	}
	if err := xml.Unmarshal([]byte(gotBody), &env); err != nil {
		t.Fatalf("request body is not valid XML: %v\nbody: %s", err, gotBody)
	}
	if env.Body.Action.URI != uri {
		t.Errorf("roundtrip URI mismatch: got %q, want %q", env.Body.Action.URI, uri)
	}
	if env.Body.Action.Meta != meta {
		t.Errorf("roundtrip Meta mismatch: got %q, want %q", env.Body.Action.Meta, meta)
	}
}

func TestSOAPFaultParsing(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = io.WriteString(w, `<?xml version="1.0"?>
<s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/">
  <s:Body>
    <s:Fault>
      <faultcode>s:Client</faultcode>
      <faultstring>UPnPError</faultstring>
      <detail>
        <UPnPError xmlns="urn:schemas-upnp-org:control-1-0">
          <errorCode>714</errorCode>
        </UPnPError>
      </detail>
    </s:Fault>
  </s:Body>
</s:Envelope>`)
	}))
	defer srv.Close()

	addr := strings.TrimPrefix(srv.URL, "http://")
	err := setAVTransportURI(context.Background(), srv.Client(), addr, "x-rincon-cpcontainer:123", "<DIDL-Lite/>")
	if err == nil {
		t.Fatal("expected SOAP error, got nil")
	}

	var soapErr *SOAPError
	if !errors.As(err, &soapErr) {
		t.Fatalf("expected *SOAPError, got %T (%v)", err, err)
	}
	if soapErr.HTTPStatus != 500 || soapErr.UPnPErrorCode != "714" || soapErr.FaultString != "UPnPError" {
		t.Errorf("unexpected SOAPError fields: %+v", soapErr)
	}
}

func TestPlayModeAndSeekSOAP(t *testing.T) {
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		action := r.Header.Get("SOAPAction")
		w.Header().Set("Content-Type", "text/xml; charset=utf-8")
		switch {
		case strings.Contains(action, "#GetTransportSettings"):
			seen = append(seen, "GetTransportSettings")
			_, _ = io.WriteString(w, `<?xml version="1.0"?><s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/"><s:Body><u:GetTransportSettingsResponse xmlns:u="urn:schemas-upnp-org:service:AVTransport:1"><PlayMode>SHUFFLE</PlayMode></u:GetTransportSettingsResponse></s:Body></s:Envelope>`)
		case strings.Contains(action, "#SetPlayMode"):
			seen = append(seen, "SetPlayMode:"+string(body))
			_, _ = io.WriteString(w, `<?xml version="1.0"?><s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/"><s:Body><u:SetPlayModeResponse xmlns:u="urn:schemas-upnp-org:service:AVTransport:1"/></s:Body></s:Envelope>`)
		case strings.Contains(action, "#Seek"):
			seen = append(seen, "Seek:"+string(body))
			_, _ = io.WriteString(w, `<?xml version="1.0"?><s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/"><s:Body><u:SeekResponse xmlns:u="urn:schemas-upnp-org:service:AVTransport:1"/></s:Body></s:Envelope>`)
		case strings.Contains(action, "#AddURIToQueue"):
			seen = append(seen, "AddURIToQueue")
			_, _ = io.WriteString(w, `<?xml version="1.0"?><s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/"><s:Body><u:AddURIToQueueResponse xmlns:u="urn:schemas-upnp-org:service:AVTransport:1"><NumTracksAdded>7</NumTracksAdded><NewQueueLength>7</NewQueueLength></u:AddURIToQueueResponse></s:Body></s:Envelope>`)
		case strings.Contains(action, "#RemoveTrackRangeFromQueue"):
			seen = append(seen, "RemoveTrackRangeFromQueue:"+string(body))
			_, _ = io.WriteString(w, `<?xml version="1.0"?><s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/"><s:Body><u:RemoveTrackRangeFromQueueResponse xmlns:u="urn:schemas-upnp-org:service:AVTransport:1"><NewUpdateID>4</NewUpdateID></u:RemoveTrackRangeFromQueueResponse></s:Body></s:Envelope>`)
		default:
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer srv.Close()

	addr := strings.TrimPrefix(srv.URL, "http://")
	ctx := context.Background()

	mode, err := getTransportSettings(ctx, srv.Client(), addr)
	if err != nil || mode != "SHUFFLE" {
		t.Fatalf("getTransportSettings got mode=%q err=%v", mode, err)
	}
	if err := setPlayMode(ctx, srv.Client(), addr, "SHUFFLE_NOREPEAT"); err != nil {
		t.Fatalf("setPlayMode failed: %v", err)
	}
	if err := seekTrack(ctx, srv.Client(), addr, 4); err != nil {
		t.Fatalf("seekTrack failed: %v", err)
	}
	added, err := addURIToQueue(ctx, srv.Client(), addr, "x-rincon-cpcontainer:1", "<DIDL-Lite/>")
	if err != nil || added != 7 {
		t.Fatalf("addURIToQueue got added=%d err=%v", added, err)
	}
	if err := removeTrackRangeFromQueue(ctx, srv.Client(), addr, 3, 2); err != nil {
		t.Fatalf("removeTrackRangeFromQueue failed: %v", err)
	}
	if err := removeTrackRangeFromQueue(ctx, srv.Client(), addr, 1, 0); err != nil {
		t.Fatalf("removeTrackRangeFromQueue zero-count failed: %v", err)
	}
	if len(seen) != 5 || !strings.Contains(seen[1], "<NewPlayMode>SHUFFLE_NOREPEAT</NewPlayMode>") ||
		!strings.Contains(seen[2], "<Unit>TRACK_NR</Unit><Target>4</Target>") ||
		!strings.Contains(seen[4], "<InstanceID>0</InstanceID><UpdateID>0</UpdateID><StartingIndex>3</StartingIndex><NumberOfTracks>2</NumberOfTracks>") {
		t.Fatalf("unexpected SOAP payloads: %v", seen)
	}
}
