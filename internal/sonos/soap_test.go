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
