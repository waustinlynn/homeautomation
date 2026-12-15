package sonos

import (
	"context"
	"encoding/xml"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

func TestParseSpotifyURI(t *testing.T) {
	cases := []struct {
		raw      string
		wantKind string
		wantID   string
		wantErr  bool
	}{
		{"spotify:playlist:37i9dQZF1DXcBWIGoYBM5M", "playlist", "37i9dQZF1DXcBWIGoYBM5M", false},
		{"spotify:album:4aawyAB9vmqN3uQ7FjRGTy", "album", "4aawyAB9vmqN3uQ7FjRGTy", false},
		{"spotify:track:11dFghVXANMlKmJXsNCbNl", "track", "11dFghVXANMlKmJXsNCbNl", false},
		{"spotify:user:alice:playlist:abc123XYZ", "playlist", "abc123XYZ", false},
		{"https://open.spotify.com/playlist/37i9dQZF1DXcBWIGoYBM5M?si=deadbeef", "playlist", "37i9dQZF1DXcBWIGoYBM5M", false},
		{"https://open.spotify.com/intl-en/track/11dFghVXANMlKmJXsNCbNl/", "track", "11dFghVXANMlKmJXsNCbNl", false},
		{"https://open.spotify.com/album/4aawyAB9vmqN3uQ7FjRGTy", "album", "4aawyAB9vmqN3uQ7FjRGTy", false},
		{"", "", "", true},
		{"spotify:artist:12345", "", "", true},
		{"https://open.spotify.com/episode/12345", "", "", true},
		{"https://example.com/playlist/12345", "", "", true},
		{"spotify:track:bad-id!", "", "", true},
	}

	for _, tc := range cases {
		ref, err := ParseSpotifyURI(tc.raw)
		if tc.wantErr {
			if err == nil || !errors.Is(err, ErrInvalidArgument) {
				t.Errorf("ParseSpotifyURI(%q) expected ErrInvalidArgument, got ref=%+v err=%v", tc.raw, ref, err)
			}
			continue
		}
		if err != nil {
			t.Errorf("ParseSpotifyURI(%q) unexpected error: %v", tc.raw, err)
			continue
		}
		if ref.Kind != tc.wantKind || ref.ID != tc.wantID {
			t.Errorf("ParseSpotifyURI(%q) = %+v, want kind=%q id=%q", tc.raw, ref, tc.wantKind, tc.wantID)
		}
	}
}

func TestBuildSonosSpotifyMedia(t *testing.T) {
	acct := spotifyAccount{SID: 9, SN: 7, Desc: spotifyServiceDesc(9)}
	if acct.Desc != "SA_RINCON2311_X_#Svc2311-0-Token" {
		t.Fatalf("unexpected desc for sid=9: %q", acct.Desc)
	}
	if desc12 := spotifyServiceDesc(12); desc12 != "SA_RINCON3079_X_#Svc3079-0-Token" {
		t.Fatalf("unexpected desc for sid=12: %q", desc12)
	}

	uri, meta := buildSonosSpotifyMedia(SpotifyRef{Kind: "playlist", ID: "PL123"}, "Rock & Roll", acct)
	if uri != "x-rincon-cpcontainer:1006206cspotify%3aplaylist%3aPL123?sid=9&flags=8300&sn=7" {
		t.Fatalf("unexpected playlist uri: %q", uri)
	}
	if !strings.Contains(meta, "<dc:title>Rock &amp; Roll</dc:title>") ||
		!strings.Contains(meta, "<upnp:class>object.container.playlistContainer</upnp:class>") ||
		!strings.Contains(meta, "SA_RINCON2311_X_#Svc2311-0-Token") {
		t.Fatalf("unexpected playlist metadata: %s", meta)
	}

	uri, meta = buildSonosSpotifyMedia(SpotifyRef{Kind: "album", ID: "AL456"}, "Album Title", acct)
	if uri != "x-rincon-cpcontainer:1004206cspotify%3aalbum%3aAL456?sid=9&flags=8300&sn=7" {
		t.Fatalf("unexpected album uri: %q", uri)
	}
	if !strings.Contains(meta, "<upnp:class>object.container.album.musicAlbum</upnp:class>") {
		t.Fatalf("unexpected album metadata: %s", meta)
	}

	uri, meta = buildSonosSpotifyMedia(SpotifyRef{Kind: "track", ID: "TR789"}, "", acct)
	if uri != "x-sonos-spotify:spotify%3atrack%3aTR789?sid=9&flags=8224&sn=7" {
		t.Fatalf("unexpected track uri: %q", uri)
	}
	if !strings.Contains(meta, "<dc:title>Spotify track</dc:title>") ||
		!strings.Contains(meta, "<upnp:class>object.item.audioItem.musicTrack</upnp:class>") {
		t.Fatalf("unexpected track metadata: %s", meta)
	}
}

func TestManagerPlaySpotifyPlayAndQueue(t *testing.T) {
	lan := newFakeSonosLAN(t)
	mgr := NewManager(Config{
		DiscoverFunc: func(context.Context) ([]string, error) { return lan.addrs(), nil },
		Logger:       slog.New(slog.NewTextHandler(io.Discard, nil)),
	})

	ctx := context.Background()
	// Kitchen is a follower in Living Room's group; PlaySpotify should route to Living Room coordinator.
	if err := mgr.PlaySpotify(ctx, "RINCON_KITCHEN01400", "spotify:playlist:abc123", "Morning Mix", false, false); err != nil {
		t.Fatalf("PlaySpotify play failed: %v", err)
	}

	lan.mu.Lock()
	livingActions := slices.Clone(lan.speakers["RINCON_LIVING01400"].actions)
	kitchenActions := slices.Clone(lan.speakers["RINCON_KITCHEN01400"].actions)
	lan.mu.Unlock()

	if len(kitchenActions) != 0 {
		t.Fatalf("expected follower kitchen to receive no playback actions, got %v", kitchenActions)
	}
	if len(livingActions) != 4 ||
		livingActions[0] != "RemoveAllTracksFromQueue" ||
		!strings.HasPrefix(livingActions[1], "AddURIToQueue:x-rincon-cpcontainer:1006206cspotify%3aplaylist%3aabc123?sid=9&flags=8300&sn=0") ||
		livingActions[2] != "SetAVTransportURI:x-rincon-queue:RINCON_LIVING01400#0" ||
		livingActions[3] != "Play" {
		t.Fatalf("unexpected play sequence on coordinator: %v", livingActions)
	}

	// Queue-only should only call AddURIToQueue without clearing queue or restarting transport.
	if err := mgr.PlaySpotify(ctx, "RINCON_OFFICE01400", "https://open.spotify.com/track/XYZ987?si=1", "Track One", true, false); err != nil {
		t.Fatalf("PlaySpotify queue failed: %v", err)
	}

	lan.mu.Lock()
	officeActions := slices.Clone(lan.speakers["RINCON_OFFICE01400"].actions)
	lan.mu.Unlock()
	if len(officeActions) != 1 ||
		officeActions[0] != "AddURIToQueue:x-sonos-spotify:spotify%3atrack%3aXYZ987?sid=9&flags=8224&sn=0" {
		t.Fatalf("unexpected queue-only actions: %v", officeActions)
	}
}

func TestManagerPlaySpotifyAutoDetectAndFallback(t *testing.T) {
	t.Run("detects sid and sn from favorites", func(t *testing.T) {
		lan := newFakeSonosLAN(t)
		lan.favItems = append(lan.favItems, fakeBrowseItem{
			id:    "FV:2/9",
			title: "Saved Spotify",
			uri:   "x-rincon-cpcontainer:1006206cspotify%3aplaylist%3aFAV1?sid=12&flags=8300&sn=5",
			resMD: `<DIDL-Lite><item id="1"><desc id="cdudn">SA_RINCON3079_X_#Svc3079-0-Token</desc></item></DIDL-Lite>`,
		})
		mgr := NewManager(Config{
			DiscoverFunc: func(context.Context) ([]string, error) { return lan.addrs(), nil },
			Logger:       slog.New(slog.NewTextHandler(io.Discard, nil)),
		})
		if err := mgr.PlaySpotify(context.Background(), "RINCON_OFFICE01400", "spotify:album:ALB1", "Test Album", true, false); err != nil {
			t.Fatalf("PlaySpotify failed: %v", err)
		}
		lan.mu.Lock()
		actions := slices.Clone(lan.speakers["RINCON_OFFICE01400"].actions)
		lan.mu.Unlock()
		if len(actions) != 1 || !strings.Contains(actions[0], "sid=12&flags=8300&sn=5") {
			t.Fatalf("expected detected sid=12&sn=5, got %v", actions)
		}
	})

	t.Run("falls back from sid 9 to sid 12 on SOAP fault and caches", func(t *testing.T) {
		var addCalls []string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			body, _ := io.ReadAll(r.Body)
			action := r.Header.Get("SOAPAction")
			switch {
			case strings.Contains(action, "#GetZoneGroupState"):
				zgs := `<ZoneGroupState><ZoneGroups><ZoneGroup Coordinator="RINCON_1" ID="G1"><ZoneGroupMember UUID="RINCON_1" Location="http://` + r.Host + `/xml/device_description.xml" ZoneName="Studio"/></ZoneGroup></ZoneGroups></ZoneGroupState>`
				writeSOAPResp(w, "urn:schemas-upnp-org:service:ZoneGroupTopology:1", "GetZoneGroupState", "<ZoneGroupState>"+xmlEscape(zgs)+"</ZoneGroupState>")
			case strings.Contains(action, "#Browse"):
				writeSOAPResp(w, "urn:schemas-upnp-org:service:ContentDirectory:1", "Browse", "<Result></Result><NumberReturned>0</NumberReturned><TotalMatches>0</TotalMatches>")
			case strings.Contains(action, "#AddURIToQueue"):
				var env struct {
					Body struct {
						Req struct {
							URI string `xml:"EnqueuedURI"`
						} `xml:"AddURIToQueue"`
					} `xml:"Body"`
				}
				_ = xml.Unmarshal(body, &env)
				addCalls = append(addCalls, env.Body.Req.URI)
				if strings.Contains(env.Body.Req.URI, "sid=9") {
					w.WriteHeader(http.StatusInternalServerError)
					_, _ = io.WriteString(w, `<s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/"><s:Body><s:Fault><faultstring>UPnPError</faultstring><detail><UPnPError><errorCode>800</errorCode></UPnPError></detail></s:Fault></s:Body></s:Envelope>`)
					return
				}
				writeSOAPResp(w, "urn:schemas-upnp-org:service:AVTransport:1", "AddURIToQueue", "")
			default:
				writeSOAPResp(w, "urn:schemas-upnp-org:service:AVTransport:1", "OK", "")
			}
		}))
		defer srv.Close()

		addr := strings.TrimPrefix(srv.URL, "http://")
		mgr := NewManager(Config{
			SeedIPs: []string{addr},
			Logger:  slog.New(slog.NewTextHandler(io.Discard, nil)),
		})

		ctx := context.Background()
		if err := mgr.PlaySpotify(ctx, "RINCON_1", "spotify:track:T1", "Track 1", true, false); err != nil {
			t.Fatalf("first PlaySpotify failed: %v", err)
		}
		if err := mgr.PlaySpotify(ctx, "RINCON_1", "spotify:track:T2", "Track 2", true, false); err != nil {
			t.Fatalf("second PlaySpotify failed: %v", err)
		}

		// Expect 3 calls: sid=9 (failed), sid=12 (succeeded + cached), then sid=12 directly on 2nd call.
		if len(addCalls) != 3 ||
			!strings.Contains(addCalls[0], "sid=9") ||
			!strings.Contains(addCalls[1], "sid=12") ||
			!strings.Contains(addCalls[2], "sid=12") {
			t.Fatalf("expected sid=9 fail -> sid=12 succeed -> cached sid=12, got %v", addCalls)
		}
	})
}
