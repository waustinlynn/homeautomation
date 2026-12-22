package sonos

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
)

type fakeSpeakerState struct {
	id         string
	name       string
	addr       string
	coordID    string
	groupID    string
	volume     int
	playState    string
	playMode     string
	currentURI   string
	currentMD    string
	posTrack     int
	posDuration  string
	posRelTime   string
	posTrackURI  string
	posTrackMeta string
	queue        []string
	queueItems   []fakeBrowseItem
	actions      []string
}

type fakeSonosLAN struct {
	mu       sync.Mutex
	speakers map[string]*fakeSpeakerState
	servers  []*httptest.Server

	failRadioBrowse bool
	favItems        []fakeBrowseItem
	radioItems      []fakeBrowseItem
}

type fakeBrowseItem struct {
	id       string
	title    string
	creator  string
	album    string
	duration string
	uri      string
	typ      string
	resMD    string
	art      string
}

func newFakeSonosLAN(t *testing.T) *fakeSonosLAN {
	t.Helper()
	lan := &fakeSonosLAN{
		speakers: make(map[string]*fakeSpeakerState),
		favItems: []fakeBrowseItem{
			{
				id:    "FV:2/1",
				title: "KEXP 90.3 FM",
				uri:   "x-sonosapi-stream:s32830?sid=254&flags=8224",
				typ:   "instantPlay",
				resMD: `<DIDL-Lite><item id="R:0/0/1"><dc:title>KEXP 90.3 FM</dc:title></item></DIDL-Lite>`,
				art:   "/getaa?u=kexp",
			},
			{
				id:    "FV:2/2",
				title: "Chill Playlist",
				uri:   "x-rincon-cpcontainer:1006206cplaylist",
				typ:   "container",
				resMD: `<DIDL-Lite><container id="1006206cplaylist"><dc:title>Chill Playlist</dc:title></container></DIDL-Lite>`,
			},
		},
		radioItems: []fakeBrowseItem{
			{
				id:    "R:0/0/1",
				title: "KEXP Duplicate",
				uri:   "x-sonosapi-stream:s32830?sid=254&flags=8224",
			},
			{
				id:    "R:0/0/2",
				title: "BBC Radio 6",
				uri:   "x-sonosapi-stream:s44491?sid=254&flags=8224",
			},
		},
	}

	specs := []struct {
		id      string
		name    string
		coordID string
		groupID string
		volume  int
		state   string
	}{
		{"RINCON_LIVING01400", "Living Room", "RINCON_LIVING01400", "RINCON_LIVING01400:1", 30, "PLAYING"},
		{"RINCON_KITCHEN01400", "Kitchen", "RINCON_LIVING01400", "RINCON_LIVING01400:1", 20, "PLAYING"},
		{"RINCON_OFFICE01400", "Office", "RINCON_OFFICE01400", "RINCON_OFFICE01400:2", 45, "STOPPED"},
	}

	for _, sp := range specs {
		id := sp.id
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			lan.handleSOAP(id, w, r)
		}))
		t.Cleanup(srv.Close)
		lan.servers = append(lan.servers, srv)
		addr := strings.TrimPrefix(srv.URL, "http://")
		lan.speakers[id] = &fakeSpeakerState{
			id:        sp.id,
			name:      sp.name,
			addr:      addr,
			coordID:   sp.coordID,
			groupID:   sp.groupID,
			volume:    sp.volume,
			playState: sp.state,
			playMode:  "NORMAL",
		}
	}

	return lan
}

func (lan *fakeSonosLAN) addrs() []string {
	lan.mu.Lock()
	defer lan.mu.Unlock()
	var out []string
	for _, s := range lan.speakers {
		out = append(out, s.addr)
	}
	slices.Sort(out)
	return out
}

func (lan *fakeSonosLAN) handleSOAP(speakerID string, w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	soapAction := r.Header.Get("SOAPAction")

	lan.mu.Lock()
	defer lan.mu.Unlock()
	sp := lan.speakers[speakerID]

	switch {
	case strings.Contains(soapAction, "#GetZoneGroupState"):
		zgs := lan.buildZoneGroupStateXML()
		writeSOAPResp(w, "urn:schemas-upnp-org:service:ZoneGroupTopology:1", "GetZoneGroupState",
			"<ZoneGroupState>"+xmlEscape(zgs)+"</ZoneGroupState>")

	case strings.Contains(soapAction, "#Browse"):
		var env struct {
			Body struct {
				Browse struct {
					ObjectID string `xml:"ObjectID"`
				} `xml:"Browse"`
			} `xml:"Body"`
		}
		_ = xml.Unmarshal(body, &env)
		if env.Body.Browse.ObjectID == "R:0/0" && lan.failRadioBrowse {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = io.WriteString(w, `<s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/"><s:Body><s:Fault><faultstring>UPnPError</faultstring><detail><UPnPError><errorCode>701</errorCode></UPnPError></detail></s:Fault></s:Body></s:Envelope>`)
			return
		}
		var items []fakeBrowseItem
		total := 0
		switch env.Body.Browse.ObjectID {
		case "FV:2":
			items = lan.favItems
			total = len(items)
		case "R:0/0":
			items = lan.radioItems
			total = len(items)
		case "Q:0":
			items = sp.queueItems
			total = len(items)
		}
		didl := buildDIDLResult(items)
		writeSOAPResp(w, "urn:schemas-upnp-org:service:ContentDirectory:1", "Browse",
			fmt.Sprintf("<Result>%s</Result><NumberReturned>%d</NumberReturned><TotalMatches>%d</TotalMatches>",
				xmlEscape(didl), len(items), total))

	case strings.Contains(soapAction, "#SetAVTransportURI"):
		var env struct {
			Body struct {
				Req struct {
					URI  string `xml:"CurrentURI"`
					Meta string `xml:"CurrentURIMetaData"`
				} `xml:"SetAVTransportURI"`
			} `xml:"Body"`
		}
		_ = xml.Unmarshal(body, &env)
		sp.actions = append(sp.actions, "SetAVTransportURI:"+env.Body.Req.URI)
		sp.currentURI = env.Body.Req.URI
		sp.currentMD = env.Body.Req.Meta
		if strings.HasPrefix(env.Body.Req.URI, "x-rincon:") {
			targetCoord := strings.TrimPrefix(env.Body.Req.URI, "x-rincon:")
			sp.coordID = targetCoord
			if coord, ok := lan.speakers[targetCoord]; ok {
				sp.groupID = coord.groupID
			}
		}
		writeSOAPResp(w, "urn:schemas-upnp-org:service:AVTransport:1", "SetAVTransportURI", "")

	case strings.Contains(soapAction, "#RemoveAllTracksFromQueue"):
		sp.actions = append(sp.actions, "RemoveAllTracksFromQueue")
		sp.queue = nil
		sp.queueItems = nil
		if strings.HasPrefix(sp.currentURI, "x-rincon-queue:") {
			sp.playState = "STOPPED"
			sp.posTrack = 0
		}
		writeSOAPResp(w, "urn:schemas-upnp-org:service:AVTransport:1", "RemoveAllTracksFromQueue", "")

	case strings.Contains(soapAction, "#RemoveTrackRangeFromQueue"):
		var env struct {
			Body struct {
				Req struct {
					StartingIndex  int `xml:"StartingIndex"`
					NumberOfTracks int `xml:"NumberOfTracks"`
				} `xml:"RemoveTrackRangeFromQueue"`
			} `xml:"Body"`
		}
		_ = xml.Unmarshal(body, &env)
		start := env.Body.Req.StartingIndex
		count := env.Body.Req.NumberOfTracks
		sp.actions = append(sp.actions, fmt.Sprintf("RemoveTrackRangeFromQueue:%d:%d", start, count))
		if start >= 1 && count > 0 && start <= len(sp.queueItems) {
			end := min(start-1+count, len(sp.queueItems))
			kept := append(slices.Clone(sp.queueItems[:start-1]), sp.queueItems[end:]...)
			for i := range kept {
				kept[i].id = fmt.Sprintf("Q:0/%d", i+1)
			}
			sp.queueItems = kept
			if sp.posTrack >= start && sp.posTrack <= end {
				sp.playState = "STOPPED"
				sp.posTrack = 0
			} else if sp.posTrack > end {
				sp.posTrack -= end - (start - 1)
			}
		}
		writeSOAPResp(w, "urn:schemas-upnp-org:service:AVTransport:1", "RemoveTrackRangeFromQueue", "<NewUpdateID>1</NewUpdateID>")

	case strings.Contains(soapAction, "#RemoveTrackFromQueue"):
		var env struct {
			Body struct {
				Req struct {
					ObjectID string `xml:"ObjectID"`
				} `xml:"RemoveTrackFromQueue"`
			} `xml:"Body"`
		}
		_ = xml.Unmarshal(body, &env)
		sp.actions = append(sp.actions, "RemoveTrackFromQueue:"+env.Body.Req.ObjectID)
		kept := make([]fakeBrowseItem, 0, len(sp.queueItems))
		removedIdx := -1
		for idx, it := range sp.queueItems {
			if it.id == env.Body.Req.ObjectID {
				removedIdx = idx + 1
				continue
			}
			kept = append(kept, it)
		}
		for i := range kept {
			kept[i].id = fmt.Sprintf("Q:0/%d", i+1)
		}
		sp.queueItems = kept
		if removedIdx > 0 && removedIdx < sp.posTrack {
			sp.posTrack--
		}
		writeSOAPResp(w, "urn:schemas-upnp-org:service:AVTransport:1", "RemoveTrackFromQueue", "")

	case strings.Contains(soapAction, "#AddURIToQueue"):
		var env struct {
			Body struct {
				Req struct {
					URI  string `xml:"EnqueuedURI"`
					Meta string `xml:"EnqueuedURIMetaData"`
				} `xml:"AddURIToQueue"`
			} `xml:"Body"`
		}
		_ = xml.Unmarshal(body, &env)
		sp.actions = append(sp.actions, "AddURIToQueue:"+env.Body.Req.URI)
		sp.queue = append(sp.queue, env.Body.Req.URI)
		sp.queueItems = append(sp.queueItems, fakeBrowseItem{
			id:    fmt.Sprintf("Q:0/%d", len(sp.queueItems)+1),
			title: env.Body.Req.URI,
			uri:   env.Body.Req.URI,
		})
		added := 1
		if strings.HasPrefix(env.Body.Req.URI, "x-rincon-cpcontainer:") {
			added = 5
		}
		writeSOAPResp(w, "urn:schemas-upnp-org:service:AVTransport:1", "AddURIToQueue",
			fmt.Sprintf("<FirstTrackNumberEnqueued>1</FirstTrackNumberEnqueued><NumTracksAdded>%d</NumTracksAdded><NewQueueLength>%d</NewQueueLength>",
				added, len(sp.queue)+added-1))

	case strings.Contains(soapAction, "#GetTransportSettings"):
		mode := sp.playMode
		if mode == "" {
			mode = "NORMAL"
		}
		writeSOAPResp(w, "urn:schemas-upnp-org:service:AVTransport:1", "GetTransportSettings",
			"<PlayMode>"+xmlEscape(mode)+"</PlayMode><RecQualityMode>NOT_IMPLEMENTED</RecQualityMode>")

	case strings.Contains(soapAction, "#SetPlayMode"):
		var env struct {
			Body struct {
				Req struct {
					Mode string `xml:"NewPlayMode"`
				} `xml:"SetPlayMode"`
			} `xml:"Body"`
		}
		_ = xml.Unmarshal(body, &env)
		sp.playMode = env.Body.Req.Mode
		sp.actions = append(sp.actions, "SetPlayMode:"+env.Body.Req.Mode)
		writeSOAPResp(w, "urn:schemas-upnp-org:service:AVTransport:1", "SetPlayMode", "")

	case strings.Contains(soapAction, "#Seek"):
		var env struct {
			Body struct {
				Req struct {
					Unit   string `xml:"Unit"`
					Target string `xml:"Target"`
				} `xml:"Seek"`
			} `xml:"Body"`
		}
		_ = xml.Unmarshal(body, &env)
		sp.actions = append(sp.actions, "Seek:"+env.Body.Req.Unit+":"+env.Body.Req.Target)
		if env.Body.Req.Unit == "TRACK_NR" {
			if trk, convErr := strconv.Atoi(strings.TrimSpace(env.Body.Req.Target)); convErr == nil {
				sp.posTrack = trk
				if trk >= 1 && trk <= len(sp.queueItems) {
					sp.posTrackURI = sp.queueItems[trk-1].uri
				}
			}
		}
		writeSOAPResp(w, "urn:schemas-upnp-org:service:AVTransport:1", "Seek", "")

	case strings.Contains(soapAction, "#Play"):
		sp.actions = append(sp.actions, "Play")
		sp.playState = "PLAYING"
		if sp.posTrack == 0 && len(sp.queueItems) > 0 && strings.HasPrefix(sp.currentURI, "x-rincon-queue:") {
			sp.posTrack = 1
			sp.posTrackURI = sp.queueItems[0].uri
		}
		writeSOAPResp(w, "urn:schemas-upnp-org:service:AVTransport:1", "Play", "")

	case strings.Contains(soapAction, "#Pause"):
		sp.actions = append(sp.actions, "Pause")
		sp.playState = "PAUSED_PLAYBACK"
		writeSOAPResp(w, "urn:schemas-upnp-org:service:AVTransport:1", "Pause", "")

	case strings.Contains(soapAction, "#Stop"):
		sp.actions = append(sp.actions, "Stop")
		sp.playState = "STOPPED"
		writeSOAPResp(w, "urn:schemas-upnp-org:service:AVTransport:1", "Stop", "")

	case strings.Contains(soapAction, "#Next"):
		sp.actions = append(sp.actions, "Next")
		writeSOAPResp(w, "urn:schemas-upnp-org:service:AVTransport:1", "Next", "")

	case strings.Contains(soapAction, "#Previous"):
		sp.actions = append(sp.actions, "Previous")
		writeSOAPResp(w, "urn:schemas-upnp-org:service:AVTransport:1", "Previous", "")

	case strings.Contains(soapAction, "#BecomeCoordinatorOfStandaloneGroup"):
		sp.actions = append(sp.actions, "BecomeCoordinatorOfStandaloneGroup")
		sp.coordID = sp.id
		sp.groupID = sp.id + ":standalone"
		writeSOAPResp(w, "urn:schemas-upnp-org:service:AVTransport:1", "BecomeCoordinatorOfStandaloneGroup", "")

	case strings.Contains(soapAction, "#GetTransportInfo"):
		writeSOAPResp(w, "urn:schemas-upnp-org:service:AVTransport:1", "GetTransportInfo",
			"<CurrentTransportState>"+sp.playState+"</CurrentTransportState>")

	case strings.Contains(soapAction, "#GetMediaInfo"):
		writeSOAPResp(w, "urn:schemas-upnp-org:service:AVTransport:1", "GetMediaInfo",
			"<CurrentURI>"+xmlEscape(sp.currentURI)+"</CurrentURI><CurrentURIMetaData>"+xmlEscape(sp.currentMD)+"</CurrentURIMetaData>")

	case strings.Contains(soapAction, "#GetPositionInfo"):
		writeSOAPResp(w, "urn:schemas-upnp-org:service:AVTransport:1", "GetPositionInfo",
			fmt.Sprintf("<Track>%d</Track><TrackDuration>%s</TrackDuration><TrackMetaData>%s</TrackMetaData><TrackURI>%s</TrackURI><RelTime>%s</RelTime>",
				sp.posTrack, xmlEscape(sp.posDuration), xmlEscape(sp.posTrackMeta), xmlEscape(sp.posTrackURI), xmlEscape(sp.posRelTime)))

	case strings.Contains(soapAction, "#GetVolume"):
		writeSOAPResp(w, "urn:schemas-upnp-org:service:RenderingControl:1", "GetVolume",
			fmt.Sprintf("<CurrentVolume>%d</CurrentVolume>", sp.volume))

	case strings.Contains(soapAction, "#SetVolume"):
		var env struct {
			Body struct {
				Req struct {
					Vol int `xml:"DesiredVolume"`
				} `xml:"SetVolume"`
			} `xml:"Body"`
		}
		_ = xml.Unmarshal(body, &env)
		sp.volume = env.Body.Req.Vol
		sp.actions = append(sp.actions, fmt.Sprintf("SetVolume:%d", env.Body.Req.Vol))
		writeSOAPResp(w, "urn:schemas-upnp-org:service:RenderingControl:1", "SetVolume", "")

	default:
		w.WriteHeader(http.StatusBadRequest)
	}
}

func (lan *fakeSonosLAN) buildZoneGroupStateXML() string {
	byGroup := make(map[string][]*fakeSpeakerState)
	for _, sp := range lan.speakers {
		byGroup[sp.coordID] = append(byGroup[sp.coordID], sp)
	}
	var b strings.Builder
	b.WriteString(`<ZoneGroupState><ZoneGroups>`)
	for coordID, members := range byGroup {
		gid := members[0].groupID
		fmt.Fprintf(&b, `<ZoneGroup Coordinator="%s" ID="%s">`, coordID, gid)
		for _, m := range members {
			fmt.Fprintf(&b, `<ZoneGroupMember UUID="%s" Location="http://%s/xml/device_description.xml" ZoneName="%s"/>`,
				m.id, m.addr, xmlEscape(m.name))
		}
		b.WriteString(`</ZoneGroup>`)
	}
	b.WriteString(`</ZoneGroups></ZoneGroupState>`)
	return b.String()
}

func buildDIDLResult(items []fakeBrowseItem) string {
	var b strings.Builder
	b.WriteString(`<DIDL-Lite xmlns:dc="http://purl.org/dc/elements/1.1/" xmlns:upnp="urn:schemas-upnp-org:metadata-1-0/upnp/" xmlns:r="urn:schemas-rinconnetworks-com:metadata-1-0/" xmlns="urn:schemas-upnp-org:metadata-1-0/DIDL-Lite/">`)
	for _, it := range items {
		fmt.Fprintf(&b, `<item id="%s" restricted="true"><dc:title>%s</dc:title>`, xmlEscape(it.id), xmlEscape(it.title))
		if it.creator != "" {
			fmt.Fprintf(&b, `<dc:creator>%s</dc:creator>`, xmlEscape(it.creator))
		}
		if it.album != "" {
			fmt.Fprintf(&b, `<upnp:album>%s</upnp:album>`, xmlEscape(it.album))
		}
		if it.art != "" {
			fmt.Fprintf(&b, `<upnp:albumArtURI>%s</upnp:albumArtURI>`, xmlEscape(it.art))
		}
		if it.typ != "" {
			fmt.Fprintf(&b, `<r:type>%s</r:type>`, xmlEscape(it.typ))
		}
		if it.duration != "" {
			fmt.Fprintf(&b, `<res duration="%s">%s</res>`, xmlEscape(it.duration), xmlEscape(it.uri))
		} else {
			fmt.Fprintf(&b, `<res>%s</res>`, xmlEscape(it.uri))
		}
		if it.resMD != "" {
			fmt.Fprintf(&b, `<r:resMD>%s</r:resMD>`, xmlEscape(it.resMD))
		}
		b.WriteString(`</item>`)
	}
	b.WriteString(`</DIDL-Lite>`)
	return b.String()
}

func writeSOAPResp(w http.ResponseWriter, urn, action, inner string) {
	w.Header().Set("Content-Type", "text/xml; charset=utf-8")
	_, _ = fmt.Fprintf(w, `<?xml version="1.0"?><s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/"><s:Body><u:%sResponse xmlns:u="%s">%s</u:%sResponse></s:Body></s:Envelope>`,
		action, urn, inner, action)
}

func newTestManager(lan *fakeSonosLAN) *Manager {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	return NewManager(Config{
		DiscoverFunc: func(ctx context.Context) ([]string, error) {
			return lan.addrs(), nil
		},
		SettleDelay:        -1,
		QueueDebounceDelay: -1,
		QueuePollInterval:  -1,
		Logger:             logger,
	})
}

func TestManager_StateStationsAndPlayback(t *testing.T) {
	lan := newFakeSonosLAN(t)
	mgr := newTestManager(lan)
	ctx := context.Background()

	state, err := mgr.GetState(ctx, false)
	if err != nil {
		t.Fatalf("GetState failed: %v", err)
	}
	if len(state.Speakers) != 3 || len(state.Groups) != 2 {
		t.Fatalf("expected 3 speakers and 2 groups, got %d speakers and %d groups", len(state.Speakers), len(state.Groups))
	}

	stations, err := mgr.ListStations(ctx, false)
	if err != nil {
		t.Fatalf("ListStations failed: %v", err)
	}
	// 2 favorites + 2 radios with 1 duplicate URI => 3 stations.
	if len(stations) != 3 {
		t.Fatalf("expected 3 deduplicated stations, got %d: %+v", len(stations), stations)
	}

	// Play direct stream by passing a grouped slave speaker ID (Kitchen); must route to coordinator (Living Room).
	if err := mgr.PlayStation(ctx, "RINCON_KITCHEN01400", "FV:2/1"); err != nil {
		t.Fatalf("PlayStation stream failed: %v", err)
	}
	lan.mu.Lock()
	livingActions := slices.Clone(lan.speakers["RINCON_LIVING01400"].actions)
	kitchenActions := slices.Clone(lan.speakers["RINCON_KITCHEN01400"].actions)
	lan.mu.Unlock()

	if len(kitchenActions) != 0 {
		t.Errorf("expected no AVTransport commands on slave Kitchen, got %v", kitchenActions)
	}
	if !slices.Contains(livingActions, "SetAVTransportURI:x-sonosapi-stream:s32830?sid=254&flags=8224") || !slices.Contains(livingActions, "Play") {
		t.Errorf("expected SetAVTransportURI + Play on coordinator Living Room, got %v", livingActions)
	}

	// Play container station on Office; must use queue flow.
	if err := mgr.PlayStation(ctx, "RINCON_OFFICE01400", "FV:2/2"); err != nil {
		t.Fatalf("PlayStation container failed: %v", err)
	}
	lan.mu.Lock()
	officeActions := slices.Clone(lan.speakers["RINCON_OFFICE01400"].actions)
	lan.mu.Unlock()
	wantOrder := []string{
		"RemoveAllTracksFromQueue",
		"AddURIToQueue:x-rincon-cpcontainer:1006206cplaylist",
		"SetAVTransportURI:x-rincon-queue:RINCON_OFFICE01400#0",
		"Play",
	}
	if !slices.Equal(officeActions, wantOrder) {
		t.Errorf("unexpected container queue actions: got %v, want %v", officeActions, wantOrder)
	}
}

func TestManager_PartialBrowseFailureAndVolumeControl(t *testing.T) {
	lan := newFakeSonosLAN(t)
	lan.failRadioBrowse = true
	mgr := newTestManager(lan)
	ctx := context.Background()

	stations, err := mgr.ListStations(ctx, true)
	if err != nil {
		t.Fatalf("expected partial success when R:0/0 fails, got %v", err)
	}
	if len(stations) != 2 {
		t.Fatalf("expected 2 favorite stations, got %d", len(stations))
	}

	if err := mgr.SetVolume(ctx, "RINCON_KITCHEN01400", 55); err != nil {
		t.Fatalf("SetVolume failed: %v", err)
	}
	if err := mgr.SetVolume(ctx, "RINCON_KITCHEN01400", 150); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("expected ErrInvalidArgument for volume 150, got %v", err)
	}
	if err := mgr.ControlPlayback(ctx, "RINCON_KITCHEN01400", "pause"); err != nil {
		t.Fatalf("ControlPlayback pause failed: %v", err)
	}
	if err := mgr.ControlPlayback(ctx, "RINCON_KITCHEN01400", "next"); err != nil {
		t.Fatalf("ControlPlayback next failed: %v", err)
	}
	if err := mgr.ControlPlayback(ctx, "RINCON_KITCHEN01400", "previous"); err != nil {
		t.Fatalf("ControlPlayback previous failed: %v", err)
	}
	if err := mgr.ControlPlayback(ctx, "RINCON_KITCHEN01400", "prev"); err != nil {
		t.Fatalf("ControlPlayback prev failed: %v", err)
	}
	if err := mgr.ControlPlayback(ctx, "RINCON_KITCHEN01400", "bogus"); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("expected ErrInvalidArgument for bogus action, got %v", err)
	}

	lan.mu.Lock()
	livingActions := slices.Clone(lan.speakers["RINCON_LIVING01400"].actions)
	kitchenActions := slices.Clone(lan.speakers["RINCON_KITCHEN01400"].actions)
	lan.mu.Unlock()
	if !slices.Equal(livingActions, []string{"Pause", "Next", "Previous", "Previous"}) {
		t.Errorf("expected Pause/Next/Previous/Previous routed to coordinator Living Room, got %v", livingActions)
	}
	if !slices.Equal(kitchenActions, []string{"SetVolume:55"}) {
		t.Errorf("expected only SetVolume on slave Kitchen, got %v", kitchenActions)
	}
}

func TestManager_GroupingOperations(t *testing.T) {
	lan := newFakeSonosLAN(t)
	mgr := newTestManager(lan)
	ctx := context.Background()

	// Ungroup Kitchen from Living Room.
	st, err := mgr.Ungroup(ctx, "RINCON_KITCHEN01400")
	if err != nil {
		t.Fatalf("Ungroup failed: %v", err)
	}
	if len(st.Groups) != 3 {
		t.Fatalf("expected 3 standalone groups after Ungroup, got %d", len(st.Groups))
	}

	// Join Office to Kitchen.
	st, err = mgr.JoinGroup(ctx, "RINCON_OFFICE01400", "RINCON_KITCHEN01400")
	if err != nil {
		t.Fatalf("JoinGroup failed: %v", err)
	}
	if len(st.Groups) != 2 {
		t.Fatalf("expected 2 groups after JoinGroup, got %d", len(st.Groups))
	}

	// SetGroup with Office (currently a non-coordinator!) leading Living Room + Office.
	st, err = mgr.SetGroup(ctx, "RINCON_OFFICE01400", []string{"RINCON_LIVING01400"})
	if err != nil {
		t.Fatalf("SetGroup failed: %v", err)
	}
	if len(st.Groups) != 2 {
		t.Fatalf("expected 2 groups after SetGroup, got %d", len(st.Groups))
	}
	var foundOfficeGroup bool
	for _, g := range st.Groups {
		if g.CoordinatorID == "RINCON_OFFICE01400" {
			foundOfficeGroup = true
			if len(g.MemberIDs) != 2 || !slices.Contains(g.MemberIDs, "RINCON_LIVING01400") {
				t.Errorf("expected Office + Living Room in group, got %v", g.MemberIDs)
			}
		}
	}
	if !foundOfficeGroup {
		t.Error("expected Office to become group coordinator")
	}
}

func TestManager_NoSpeakers(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	mgr := NewManager(Config{
		DiscoverFunc: func(ctx context.Context) ([]string, error) {
			return nil, nil
		},
		Logger: logger,
	})

	_, err := mgr.GetState(context.Background(), false)
	if !errors.Is(err, ErrNoSpeakersFound) {
		t.Fatalf("expected ErrNoSpeakersFound, got %v", err)
	}
}

func TestManager_PlayModeAndShuffle(t *testing.T) {
	lan := newFakeSonosLAN(t)
	lan.mu.Lock()
	lan.speakers["RINCON_LIVING01400"].playMode = "REPEAT_ALL"
	lan.mu.Unlock()
	mgr := newTestManager(lan)
	ctx := context.Background()

	// GetState reports PlayMode on speakers and groups.
	state, err := mgr.GetState(ctx, false)
	if err != nil {
		t.Fatalf("GetState failed: %v", err)
	}
	var livingMode, kitchenMode, officeMode string
	for _, g := range state.Groups {
		if g.CoordinatorID == "RINCON_LIVING01400" {
			livingMode = g.PlayMode
			for _, m := range g.Members {
				if m.ID == "RINCON_KITCHEN01400" {
					kitchenMode = m.PlayMode
				}
			}
		} else if g.CoordinatorID == "RINCON_OFFICE01400" {
			officeMode = g.PlayMode
		}
	}
	if livingMode != "REPEAT_ALL" || kitchenMode != "REPEAT_ALL" || officeMode != "NORMAL" {
		t.Fatalf("unexpected play modes: living=%q kitchen=%q office=%q", livingMode, kitchenMode, officeMode)
	}

	// SetPlayMode routes to coordinator and rejects invalid modes.
	if err := mgr.SetPlayMode(ctx, "RINCON_KITCHEN01400", "shuffle"); err != nil {
		t.Fatalf("SetPlayMode failed: %v", err)
	}
	if err := mgr.SetPlayMode(ctx, "RINCON_KITCHEN01400", "BOGUS"); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("expected ErrInvalidArgument for bogus play_mode, got %v", err)
	}
	lan.mu.Lock()
	livingActions := slices.Clone(lan.speakers["RINCON_LIVING01400"].actions)
	kitchenActions := slices.Clone(lan.speakers["RINCON_KITCHEN01400"].actions)
	lan.speakers["RINCON_LIVING01400"].actions = nil
	lan.speakers["RINCON_LIVING01400"].playMode = "REPEAT_ALL"
	lan.mu.Unlock()
	if len(kitchenActions) != 0 || !slices.Equal(livingActions, []string{"SetPlayMode:SHUFFLE"}) {
		t.Fatalf("expected SetPlayMode:SHUFFLE on coordinator only, living=%v kitchen=%v", livingActions, kitchenActions)
	}

	// PlaySpotify with shuffle=true preserves REPEAT_ALL -> SHUFFLE and seeks when NumTracksAdded > 1.
	if err := mgr.PlaySpotify(ctx, "RINCON_KITCHEN01400", "spotify:playlist:PLSHUF", "Shuffled Mix", false, true); err != nil {
		t.Fatalf("PlaySpotify shuffle failed: %v", err)
	}
	lan.mu.Lock()
	livingActions = slices.Clone(lan.speakers["RINCON_LIVING01400"].actions)
	lan.mu.Unlock()
	var sawSetPlayMode, sawSeek, sawPlay bool
	for _, act := range livingActions {
		if act == "SetPlayMode:SHUFFLE" {
			sawSetPlayMode = true
		}
		if strings.HasPrefix(act, "Seek:TRACK_NR:") {
			sawSeek = true
		}
		if act == "Play" {
			sawPlay = true
		}
	}
	if !sawSetPlayMode || !sawSeek || !sawPlay {
		t.Fatalf("expected SetPlayMode:SHUFFLE, Seek:TRACK_NR, and Play, got %v", livingActions)
	}

	// PlaySpotify with shuffle=false clears sticky SHUFFLE_NOREPEAT on native Sonos path.
	lan.mu.Lock()
	lan.speakers["RINCON_LIVING01400"].actions = nil
	lan.speakers["RINCON_LIVING01400"].playMode = "SHUFFLE_NOREPEAT"
	lan.mu.Unlock()
	if err := mgr.PlaySpotify(ctx, "RINCON_KITCHEN01400", "spotify:playlist:PLNORM", "Normal Mix", false, false); err != nil {
		t.Fatalf("PlaySpotify unshuffle failed: %v", err)
	}
	lan.mu.Lock()
	livingActions = slices.Clone(lan.speakers["RINCON_LIVING01400"].actions)
	lan.mu.Unlock()
	if !slices.Contains(livingActions, "SetPlayMode:NORMAL") {
		t.Fatalf("expected PlaySpotify(shuffle=false) to clear sticky SHUFFLE_NOREPEAT, got %v", livingActions)
	}

	// PlaySpotifyTracks validates URIs up front without clearing the queue on error.
	if _, err := mgr.PlaySpotifyTracks(ctx, "RINCON_OFFICE01400", nil, false, true); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("expected ErrInvalidArgument for empty tracks, got %v", err)
	}
	if _, err := mgr.PlaySpotifyTracks(ctx, "RINCON_OFFICE01400", []SpotifyTrack{{URI: "spotify:playlist:NOTATRACK", Title: "Bad"}}, false, true); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("expected ErrInvalidArgument for non-track URI, got %v", err)
	}
	lan.mu.Lock()
	officeBefore := slices.Clone(lan.speakers["RINCON_OFFICE01400"].actions)
	lan.mu.Unlock()
	if len(officeBefore) != 0 {
		t.Fatalf("expected no actions on Office after invalid PlaySpotifyTracks, got %v", officeBefore)
	}

	// PlaySpotifyTracks routes through Go-owned queue (keeps Sonos PlayMode at NORMAL and enqueues sliding window).
	tracks := []SpotifyTrack{
		{URI: "spotify:track:TR1", Title: "Song 1"},
		{URI: "spotify:track:TR2", Title: "Song 2"},
		{URI: "spotify:track:TR3", Title: "Song 3"},
	}
	added, err := mgr.PlaySpotifyTracks(ctx, "RINCON_OFFICE01400", tracks, false, true)
	if err != nil || added != 3 {
		t.Fatalf("PlaySpotifyTracks failed: added=%d err=%v", added, err)
	}
	lan.mu.Lock()
	officeModeAfter := lan.speakers["RINCON_OFFICE01400"].playMode
	officeQueueLen := len(lan.speakers["RINCON_OFFICE01400"].queueItems)
	lan.mu.Unlock()
	if officeModeAfter != "NORMAL" || officeQueueLen != 3 {
		t.Fatalf("expected Sonos PlayMode=NORMAL and 3 tracks enqueued, got mode=%q len=%d", officeModeAfter, officeQueueLen)
	}
	q, err := mgr.GetQueue(ctx, "RINCON_OFFICE01400")
	if err != nil || !q.Managed || !q.Shuffle || q.Total != 3 {
		t.Fatalf("expected managed shuffled Go queue with 3 tracks, got %+v err=%v", q, err)
	}
}

func TestManager_CurrentTrackSeekAndQueueOperations(t *testing.T) {
	lan := newFakeSonosLAN(t)
	lan.mu.Lock()
	living := lan.speakers["RINCON_LIVING01400"]
	living.currentURI = "x-rincon-queue:RINCON_LIVING01400#0"
	living.posTrack = 2
	living.posDuration = "0:03:45"
	living.posRelTime = "0:01:15"
	living.posTrackURI = "x-sonos-spotify:spotify%3atrack%3aTR2?sid=12&flags=8232&sn=2"
	living.posTrackMeta = `<DIDL-Lite xmlns:dc="http://purl.org/dc/elements/1.1/" xmlns:upnp="urn:schemas-upnp-org:metadata-1-0/upnp/" xmlns="urn:schemas-upnp-org:metadata-1-0/DIDL-Lite/">` +
		`<item id="-1"><dc:title>Track Two</dc:title><dc:creator>Artist B</dc:creator><upnp:album>Album B</upnp:album><upnp:albumArtURI>/getaa?u=tr2</upnp:albumArtURI></item></DIDL-Lite>`
	living.queueItems = []fakeBrowseItem{
		{
			id:       "Q:0/1",
			title:    "Track One",
			creator:  "Artist A",
			album:    "Album A",
			duration: "0:03:00",
			uri:      "x-sonos-spotify:spotify%3atrack%3aTR1?sid=12&flags=8232&sn=2",
		},
		{
			id:       "Q:0/2",
			title:    "Track Two",
			creator:  "Artist B",
			album:    "Album B",
			duration: "0:03:45",
			uri:      "x-sonos-spotify:spotify%3atrack%3aTR2?sid=12&flags=8232&sn=2",
		},
	}
	lan.mu.Unlock()

	mgr := newTestManager(lan)
	ctx := context.Background()

	// GetState populates Group.CurrentTrack with resolved album art and timing.
	st, err := mgr.GetState(ctx, false)
	if err != nil {
		t.Fatalf("GetState failed: %v", err)
	}
	var livingGroup Group
	for _, g := range st.Groups {
		if g.CoordinatorID == "RINCON_LIVING01400" {
			livingGroup = g
		}
	}
	if livingGroup.CurrentTrack == nil || livingGroup.CurrentTrack.Title != "Track Two" ||
		livingGroup.CurrentTrack.SpotifyURI != "spotify:track:TR2" ||
		livingGroup.CurrentTrack.QueueIndex != 2 ||
		livingGroup.CurrentTrack.PositionMs != 75000 || livingGroup.CurrentTrack.DurationMs != 225000 {
		t.Fatalf("unexpected Group.CurrentTrack: %+v", livingGroup.CurrentTrack)
	}

	// Seek routes to coordinator via REL_TIME and rejects negative positions.
	if err := mgr.Seek(ctx, "RINCON_KITCHEN01400", -1); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("expected ErrInvalidArgument for negative seek, got %v", err)
	}
	if err := mgr.Seek(ctx, "RINCON_KITCHEN01400", 95000); err != nil {
		t.Fatalf("Seek failed: %v", err)
	}

	// GetQueue routes to coordinator and returns current_position and items.
	q, err := mgr.GetQueue(ctx, "RINCON_KITCHEN01400")
	if err != nil {
		t.Fatalf("GetQueue failed: %v", err)
	}
	if q.CoordinatorID != "RINCON_LIVING01400" || q.CurrentPosition != 2 || q.Total != 2 || len(q.Items) != 2 {
		t.Fatalf("unexpected queue response: %+v", q)
	}

	// PlayQueueTrack validates position >= 1 and runs SetAVTransportURI + Seek TRACK_NR + Play.
	if err := mgr.PlayQueueTrack(ctx, "RINCON_KITCHEN01400", 0); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("expected ErrInvalidArgument for position 0, got %v", err)
	}
	if err := mgr.PlayQueueTrack(ctx, "RINCON_KITCHEN01400", 1); err != nil {
		t.Fatalf("PlayQueueTrack failed: %v", err)
	}

	// RemoveQueueTrack removes Q:0/1.
	if err := mgr.RemoveQueueTrack(ctx, "RINCON_KITCHEN01400", 1); err != nil {
		t.Fatalf("RemoveQueueTrack failed: %v", err)
	}

	// Seed 3 tracks with track 2 playing; ClearQueue removes tracks 3 and 1 while preserving track 2.
	lan.mu.Lock()
	living.queueItems = []fakeBrowseItem{
		{id: "Q:0/1", title: "Track One", uri: "x-sonos-spotify:spotify%3atrack%3aTR1?sid=12&flags=8232&sn=2"},
		{id: "Q:0/2", title: "Track Two", uri: "x-sonos-spotify:spotify%3atrack%3aTR2?sid=12&flags=8232&sn=2"},
		{id: "Q:0/3", title: "Track Three", uri: "x-sonos-spotify:spotify%3atrack%3aTR3?sid=12&flags=8232&sn=2"},
	}
	living.posTrack = 2
	living.playState = "PLAYING"
	lan.mu.Unlock()

	if err := mgr.ClearQueue(ctx, "RINCON_KITCHEN01400"); err != nil {
		t.Fatalf("ClearQueue while playing failed: %v", err)
	}
	lan.mu.Lock()
	keptItems := slices.Clone(living.queueItems)
	playStateAfterClear := living.playState
	posTrackAfterClear := living.posTrack
	lan.mu.Unlock()
	if playStateAfterClear != "PLAYING" || posTrackAfterClear != 1 || len(keptItems) != 1 || keptItems[0].title != "Track Two" {
		t.Fatalf("expected only Track Two playing at pos 1 after ClearQueue, got state=%q pos=%d items=%+v",
			playStateAfterClear, posTrackAfterClear, keptItems)
	}

	// ClearQueue removes all tracks once stopped.
	if err := mgr.ControlPlayback(ctx, "RINCON_KITCHEN01400", "stop"); err != nil {
		t.Fatalf("ControlPlayback stop failed: %v", err)
	}
	if err := mgr.ClearQueue(ctx, "RINCON_KITCHEN01400"); err != nil {
		t.Fatalf("ClearQueue while stopped failed: %v", err)
	}

	lan.mu.Lock()
	livingActions := slices.Clone(lan.speakers["RINCON_LIVING01400"].actions)
	kitchenActions := slices.Clone(lan.speakers["RINCON_KITCHEN01400"].actions)
	lan.mu.Unlock()
	if len(kitchenActions) != 0 {
		t.Fatalf("expected all commands routed to coordinator, got kitchen=%v", kitchenActions)
	}
	wantActions := []string{
		"Seek:REL_TIME:0:01:35",
		"SetAVTransportURI:x-rincon-queue:RINCON_LIVING01400#0",
		"Seek:TRACK_NR:1",
		"Play",
		"RemoveTrackFromQueue:Q:0/1",
		"RemoveTrackRangeFromQueue:3:1",
		"RemoveTrackRangeFromQueue:1:1",
		"Stop",
		"RemoveAllTracksFromQueue",
	}
	if !slices.Equal(livingActions, wantActions) {
		t.Fatalf("unexpected coordinator actions:\ngot:  %v\nwant: %v", livingActions, wantActions)
	}

	// PlaySpotifyTracks supports large batches (over the old 50-track limit).
	batch := make([]SpotifyTrack, 55)
	for i := range batch {
		batch[i] = SpotifyTrack{URI: fmt.Sprintf("spotify:track:T%02d", i), Title: fmt.Sprintf("Song %d", i)}
	}
	count, err := mgr.PlaySpotifyTracks(ctx, "RINCON_OFFICE01400", batch, true, false)
	if err != nil || count != 55 {
		t.Fatalf("expected 55 tracks enqueued, got count=%d err=%v", count, err)
	}
}

func TestManager_ManagedQueueLifecycle(t *testing.T) {
	lan := newFakeSonosLAN(t)
	mgr := newTestManager(lan)
	defer mgr.Close()
	ctx := context.Background()

	// Play 8 tracks (album 1): only sliding window (5 tracks: 1 current + 4 lookahead) hits Sonos Q:0, PlayMode stays NORMAL.
	album1 := make([]SpotifyTrack, 8)
	for i := range album1 {
		album1[i] = SpotifyTrack{
			URI:        fmt.Sprintf("spotify:track:A%d", i+1),
			Title:      fmt.Sprintf("Album 1 Track %d", i+1),
			Artist:     "Artist 1",
			Album:      "Album 1",
			DurationMs: 180000,
		}
	}
	added, err := mgr.PlaySpotifyTracks(ctx, "RINCON_KITCHEN01400", album1, false, false)
	if err != nil || added != 8 {
		t.Fatalf("PlaySpotifyTracks album1 failed: added=%d err=%v", added, err)
	}

	lan.mu.Lock()
	living := lan.speakers["RINCON_LIVING01400"]
	if len(living.queueItems) != 5 {
		t.Fatalf("expected 5 tracks in Sonos Q:0 sliding window, got %d", len(living.queueItems))
	}
	if living.playMode != "NORMAL" {
		t.Fatalf("expected Sonos playMode NORMAL, got %q", living.playMode)
	}
	// Simulate speaker currently playing track 1.
	living.posTrack = 1
	living.posTrackURI = living.queueItems[0].uri
	lan.mu.Unlock()

	// Queue album 2 in order -> exact sequential order in Go queue.
	album2 := []SpotifyTrack{
		{URI: "spotify:track:B1", Title: "Album 2 Track 1", Artist: "Artist 2"},
		{URI: "spotify:track:B2", Title: "Album 2 Track 2", Artist: "Artist 2"},
	}
	if _, err := mgr.PlaySpotifyTracks(ctx, "RINCON_KITCHEN01400", album2, true, false); err != nil {
		t.Fatalf("PlaySpotifyTracks queue album2 failed: %v", err)
	}
	q, err := mgr.GetQueue(ctx, "RINCON_KITCHEN01400")
	if err != nil {
		t.Fatalf("GetQueue failed: %v", err)
	}
	if !q.Managed || q.Total != 10 || q.Items[0].SpotifyURI != "spotify:track:A1" || q.Items[8].SpotifyURI != "spotify:track:B1" || q.Items[9].SpotifyURI != "spotify:track:B2" {
		t.Fatalf("unexpected managed queue after appending album2: %+v", q)
	}

	// Simulate Sonos advancing to track 2 (A2) and poll via GetState -> A1 pops to History.
	lan.mu.Lock()
	living.posTrack = 2
	living.posTrackURI = living.queueItems[1].uri
	lan.mu.Unlock()

	st, err := mgr.GetState(ctx, false)
	if err != nil {
		t.Fatalf("GetState failed: %v", err)
	}
	var livingGrp Group
	for _, g := range st.Groups {
		if g.CoordinatorID == "RINCON_LIVING01400" {
			livingGrp = g
		}
	}
	if !livingGrp.QueueManaged || livingGrp.CurrentTrack == nil || livingGrp.CurrentTrack.SpotifyURI != "spotify:track:A2" {
		t.Fatalf("expected CurrentTrack A2 after advance, got %+v", livingGrp)
	}

	q, err = mgr.GetQueue(ctx, "RINCON_LIVING01400")
	if err != nil {
		t.Fatalf("GetQueue after advance failed: %v", err)
	}
	if q.Total != 9 || q.CurrentPosition != 1 || q.Items[0].SpotifyURI != "spotify:track:A2" || len(q.History) != 1 || q.History[0].SpotifyURI != "spotify:track:A1" {
		t.Fatalf("expected A1 popped to History and A2 at pos 1, got %+v", q)
	}

	// SetPlayMode SHUFFLE_NOREPEAT shuffles Go queue while keeping Sonos playMode at NORMAL.
	if err := mgr.SetPlayMode(ctx, "RINCON_LIVING01400", "SHUFFLE_NOREPEAT"); err != nil {
		t.Fatalf("SetPlayMode failed: %v", err)
	}
	lan.mu.Lock()
	sonosMode := lan.speakers["RINCON_LIVING01400"].playMode
	lan.mu.Unlock()
	if sonosMode != "NORMAL" {
		t.Fatalf("expected Sonos playMode to remain NORMAL when Go owns shuffle, got %q", sonosMode)
	}
	st, _ = mgr.GetState(ctx, false)
	for _, g := range st.Groups {
		if g.CoordinatorID == "RINCON_LIVING01400" && g.PlayMode != "SHUFFLE_NOREPEAT" {
			t.Fatalf("expected Group.PlayMode SHUFFLE_NOREPEAT from Go queue, got %q", g.PlayMode)
		}
	}

	// Turn shuffle off -> restores unshuffled order; test Play Next, Move, Remove, Next, Previous, Clear.
	if err := mgr.SetPlayMode(ctx, "RINCON_LIVING01400", "NORMAL"); err != nil {
		t.Fatalf("SetPlayMode NORMAL failed: %v", err)
	}
	if _, err := mgr.EnqueueSpotifyTracksNext(ctx, "RINCON_LIVING01400", []SpotifyTrack{{URI: "spotify:track:NEXT", Title: "Play Next"}}); err != nil {
		t.Fatalf("EnqueueSpotifyTracksNext failed: %v", err)
	}
	q, _ = mgr.GetQueue(ctx, "RINCON_LIVING01400")
	if q.Items[1].SpotifyURI != "spotify:track:NEXT" {
		t.Fatalf("expected NEXT at pos 2, got %+v", q.Items[1])
	}
	if err := mgr.MoveQueueTrack(ctx, "RINCON_LIVING01400", 2, 3); err != nil {
		t.Fatalf("MoveQueueTrack failed: %v", err)
	}
	q, _ = mgr.GetQueue(ctx, "RINCON_LIVING01400")
	if q.Items[2].SpotifyURI != "spotify:track:NEXT" {
		t.Fatalf("expected NEXT moved to pos 3, got %+v", q.Items[:4])
	}
	if err := mgr.RemoveQueueTrack(ctx, "RINCON_LIVING01400", 3); err != nil {
		t.Fatalf("RemoveQueueTrack failed: %v", err)
	}
	if err := mgr.ControlPlayback(ctx, "RINCON_LIVING01400", "next"); err != nil {
		t.Fatalf("ControlPlayback next failed: %v", err)
	}
	q, _ = mgr.GetQueue(ctx, "RINCON_LIVING01400")
	if q.Items[0].SpotifyURI != "spotify:track:A3" || len(q.History) != 2 {
		t.Fatalf("expected A3 current after next, got %+v", q)
	}
	if err := mgr.ControlPlayback(ctx, "RINCON_LIVING01400", "previous"); err != nil {
		t.Fatalf("ControlPlayback previous failed: %v", err)
	}
	q, _ = mgr.GetQueue(ctx, "RINCON_LIVING01400")
	if q.Items[0].SpotifyURI != "spotify:track:A2" {
		t.Fatalf("expected A2 restored on previous, got %+v", q.Items[0])
	}
	// ClearQueue while A2 is playing keeps A2 playing and removes everything else.
	if err := mgr.ClearQueue(ctx, "RINCON_LIVING01400"); err != nil {
		t.Fatalf("ClearQueue while playing failed: %v", err)
	}
	q, _ = mgr.GetQueue(ctx, "RINCON_LIVING01400")
	lan.mu.Lock()
	playState := living.playState
	sonosQueueLen := len(living.queueItems)
	lan.mu.Unlock()
	if !q.Managed || q.Total != 1 || len(q.Items) != 1 || q.Items[0].SpotifyURI != "spotify:track:A2" || len(q.History) != 0 || playState != "PLAYING" || sonosQueueLen != 1 {
		t.Fatalf("expected A2 kept playing after ClearQueue, got q=%+v state=%q sonosLen=%d", q, playState, sonosQueueLen)
	}

	// Stopping playback then clearing empties and unmanages the queue.
	if err := mgr.ControlPlayback(ctx, "RINCON_LIVING01400", "stop"); err != nil {
		t.Fatalf("ControlPlayback stop failed: %v", err)
	}
	if err := mgr.ClearQueue(ctx, "RINCON_LIVING01400"); err != nil {
		t.Fatalf("ClearQueue while stopped failed: %v", err)
	}
	q, _ = mgr.GetQueue(ctx, "RINCON_LIVING01400")
	if q.Managed || q.Total != 0 {
		t.Fatalf("expected unmanaged empty queue after ClearQueue while stopped, got %+v", q)
	}
}
