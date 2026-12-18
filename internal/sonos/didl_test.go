package sonos

import (
	"strings"
	"testing"
)

func TestParseZoneGroupState_MultiGroupAndFiltering(t *testing.T) {
	raw := `<ZoneGroupState><ZoneGroups>` +
		`<ZoneGroup Coordinator="RINCON_LIVING01400" ID="RINCON_LIVING01400:1">` +
		`<ZoneGroupMember UUID="RINCON_KITCHEN01400" Location="http://192.168.1.20:1400/xml/device_description.xml" ZoneName="Kitchen"/>` +
		`<ZoneGroupMember UUID="RINCON_LIVING01400" Location="http://192.168.1.10:1400/xml/device_description.xml" ZoneName="Living Room"/>` +
		`<ZoneGroupMember UUID="RINCON_SUB01400" Location="http://192.168.1.11:1400/xml/device_description.xml" ZoneName="Living Room" Invisible="1"/>` +
		`<ZoneGroupMember UUID="RINCON_SURR01400" Location="http://192.168.1.12:1400/xml/device_description.xml" ZoneName="Living Room" Invisible="1"/>` +
		`</ZoneGroup>` +
		`<ZoneGroup Coordinator="RINCON_BRIDGE01400" ID="RINCON_BRIDGE01400:2">` +
		`<ZoneGroupMember UUID="RINCON_BRIDGE01400" Location="http://192.168.1.30:1400/xml/device_description.xml" ZoneName="Bridge" IsZoneBridge="1"/>` +
		`</ZoneGroup>` +
		`<ZoneGroup Coordinator="RINCON_OFFICE01400" ID="RINCON_OFFICE01400:3">` +
		`<ZoneGroupMember UUID="RINCON_OFFICE01400" Location="http://192.168.1.40/xml/device_description.xml" ZoneName="Office"/>` +
		`</ZoneGroup>` +
		`</ZoneGroups></ZoneGroupState>`

	speakers, groups, err := parseZoneGroupState(raw)
	if err != nil {
		t.Fatalf("parseZoneGroupState failed: %v", err)
	}

	if len(speakers) != 3 {
		t.Fatalf("expected 3 visible speakers, got %d: %+v", len(speakers), speakers)
	}
	if len(groups) != 2 {
		t.Fatalf("expected 2 non-empty groups, got %d: %+v", len(groups), groups)
	}

	// Groups sorted by CoordinatorName: Living Room before Office.
	if groups[0].CoordinatorName != "Living Room" {
		t.Errorf("expected first group coordinator Living Room, got %q", groups[0].CoordinatorName)
	}
	if len(groups[0].Members) != 2 {
		t.Fatalf("expected 2 members in Living Room group, got %d", len(groups[0].Members))
	}
	// Coordinator must come first in group members.
	if groups[0].Members[0].ID != "RINCON_LIVING01400" || !groups[0].Members[0].IsCoordinator {
		t.Errorf("expected coordinator first in group members, got %+v", groups[0].Members[0])
	}
	if groups[0].Members[1].ID != "RINCON_KITCHEN01400" || groups[0].Members[1].IsCoordinator {
		t.Errorf("expected Kitchen second as non-coordinator, got %+v", groups[0].Members[1])
	}

	// Office had no explicit port in Location URL; should default to 1400.
	if groups[1].Members[0].IP != "192.168.1.40" || groups[1].Members[0].Port != 1400 {
		t.Errorf("expected Office 192.168.1.40:1400, got %s:%d", groups[1].Members[0].IP, groups[1].Members[0].Port)
	}
}

func TestParseZoneGroupState_DirectZoneGroupsWrapper(t *testing.T) {
	raw := `<ZoneGroups>` +
		`<ZoneGroup Coordinator="RINCON_DEN01400" ID="RINCON_DEN01400:9">` +
		`<ZoneGroupMember UUID="RINCON_DEN01400" Location="http://10.0.0.5:1400/xml/device_description.xml" ZoneName="Den"/>` +
		`</ZoneGroup></ZoneGroups>`

	speakers, groups, err := parseZoneGroupState(raw)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(speakers) != 1 || len(groups) != 1 {
		t.Fatalf("expected 1 speaker and 1 group, got %d speakers, %d groups", len(speakers), len(groups))
	}
	if speakers[0].Name != "Den" || speakers[0].IP != "10.0.0.5" {
		t.Errorf("unexpected speaker parsed: %+v", speakers[0])
	}
}

func TestParseDIDLStations(t *testing.T) {
	// Escaped r:resMD inside FV:2 DIDL-Lite result.
	favDIDL := `<DIDL-Lite xmlns:dc="http://purl.org/dc/elements/1.1/" xmlns:upnp="urn:schemas-upnp-org:metadata-1-0/upnp/" xmlns:r="urn:schemas-rinconnetworks-com:metadata-1-0/" xmlns="urn:schemas-upnp-org:metadata-1-0/DIDL-Lite/">` +
		`<item id="FV:2/1" parentID="FV:2" restricted="true">` +
		`<dc:title>KEXP 90.3 FM</dc:title>` +
		`<upnp:class>object.item.audioItem.audioBroadcast</upnp:class>` +
		`<upnp:albumArtURI>/getaa?u=x-sonosapi-stream:s32830</upnp:albumArtURI>` +
		`<r:description>TuneIn</r:description>` +
		`<r:type>instantPlay</r:type>` +
		`<res protocolInfo="sonos.com-http:*:*:*">x-sonosapi-stream:s32830?sid=254&amp;flags=8224</res>` +
		`<r:resMD>&lt;DIDL-Lite&gt;&lt;item id=&quot;R:0/0/1&quot;&gt;&lt;dc:title&gt;KEXP 90.3 FM&lt;/dc:title&gt;&lt;/item&gt;&lt;/DIDL-Lite&gt;</r:resMD>` +
		`</item>` +
		`</DIDL-Lite>`

	stations, err := parseDIDLStations(favDIDL, "favorite", "http://192.168.1.10:1400")
	if err != nil {
		t.Fatalf("parseDIDLStations favorite failed: %v", err)
	}
	if len(stations) != 1 {
		t.Fatalf("expected 1 station, got %d", len(stations))
	}
	st := stations[0]
	if st.ID != "FV:2/1" || st.Title != "KEXP 90.3 FM" || st.Source != "favorite" {
		t.Errorf("unexpected station fields: %+v", st)
	}
	if st.AlbumArtURI != "http://192.168.1.10:1400/getaa?u=x-sonosapi-stream:s32830" {
		t.Errorf("unexpected resolved albumArtURI: %q", st.AlbumArtURI)
	}
	if st.URI != "x-sonosapi-stream:s32830?sid=254&flags=8224" {
		t.Errorf("unexpected URI: %q", st.URI)
	}
	if !strings.Contains(st.MetaData, `<DIDL-Lite><item id="R:0/0/1"><dc:title>KEXP 90.3 FM</dc:title></item></DIDL-Lite>`) {
		t.Errorf("expected unescaped r:resMD metadata, got %q", st.MetaData)
	}

	// R:0/0 station without r:resMD should synthesize valid escaped DIDL-Lite.
	radioDIDL := `<DIDL-Lite xmlns:dc="http://purl.org/dc/elements/1.1/" xmlns:upnp="urn:schemas-upnp-org:metadata-1-0/upnp/" xmlns="urn:schemas-upnp-org:metadata-1-0/DIDL-Lite/">` +
		`<item id="R:0/0/2" parentID="R:0/0" restricted="true">` +
		`<dc:title>Jazz &amp; Blues</dc:title>` +
		`<upnp:class>object.item.audioItem.audioBroadcast</upnp:class>` +
		`<res protocolInfo="x-rincon-mp3radio:*:*:*">x-rincon-mp3radio://stream.example.org/jazz?a=1&amp;b=2</res>` +
		`</item></DIDL-Lite>`

	radios, err := parseDIDLStations(radioDIDL, "radio", "http://192.168.1.10:1400")
	if err != nil {
		t.Fatalf("parseDIDLStations radio failed: %v", err)
	}
	if len(radios) != 1 {
		t.Fatalf("expected 1 radio station, got %d", len(radios))
	}
	if !strings.Contains(radios[0].MetaData, "Jazz &amp; Blues") {
		t.Errorf("expected XML-escaped title in synthesized metadata, got %q", radios[0].MetaData)
	}
	if !strings.Contains(radios[0].MetaData, "a=1&amp;b=2") {
		t.Errorf("expected XML-escaped URI in synthesized metadata, got %q", radios[0].MetaData)
	}
	if !strings.Contains(radios[0].MetaData, "SA_RINCON65031_") {
		t.Errorf("expected TuneIn desc in synthesized metadata, got %q", radios[0].MetaData)
	}
}

func TestParseNowPlayingAndContainerDetection(t *testing.T) {
	media := `<DIDL-Lite xmlns:dc="http://purl.org/dc/elements/1.1/"><item><dc:title>KEXP 90.3</dc:title></item></DIDL-Lite>`
	track := `<DIDL-Lite xmlns:r="urn:schemas-rinconnetworks-com:metadata-1-0/"><item><r:streamContent>The Morning Show</r:streamContent></item></DIDL-Lite>`
	if got := parseNowPlaying(media, track); got != "KEXP 90.3 — The Morning Show" {
		t.Errorf("unexpected now playing: %q", got)
	}

	rawURI := `<DIDL-Lite xmlns:dc="http://purl.org/dc/elements/1.1/"><item><dc:title>x-sonosapi-stream:s1234</dc:title></item></DIDL-Lite>`
	if got := parseNowPlaying(rawURI, ""); got != "" {
		t.Errorf("expected raw URI title to be ignored, got %q", got)
	}

	if !isContainerStation(Station{Type: "container", URI: "x-rincon-cpcontainer:1006206cplaylist"}) {
		t.Error("expected x-rincon-cpcontainer to be treated as container")
	}
	if isContainerStation(Station{Type: "container", URI: "x-sonosapi-stream:s1234?sid=254"}) {
		t.Error("expected direct x-sonosapi-stream not to be treated as queue container")
	}
	if isContainerStation(Station{Type: "instantPlay", URI: "x-sonosapi-radio:sonos123"}) {
		t.Error("expected instantPlay radio stream not to be treated as container")
	}
}

func TestDurationHelpersAndSpotifyTrackExtraction(t *testing.T) {
	durCases := []struct {
		in   string
		want int64
	}{
		{"", 0},
		{"NOT_IMPLEMENTED", 0},
		{"0:00:00", 0},
		{"0:03:20", 200000},
		{"1:05:09.500", 3909000},
		{"04:37", 277000},
		{"bad", 0},
	}
	for _, tc := range durCases {
		if got := parseSonosDurationMs(tc.in); got != tc.want {
			t.Errorf("parseSonosDurationMs(%q) = %d, want %d", tc.in, got, tc.want)
		}
	}

	fmtCases := []struct {
		in   int64
		want string
	}{
		{-500, "0:00:00"},
		{0, "0:00:00"},
		{200500, "0:03:20"},
		{3909000, "1:05:09"},
	}
	for _, tc := range fmtCases {
		if got := formatSonosDuration(tc.in); got != tc.want {
			t.Errorf("formatSonosDuration(%d) = %q, want %q", tc.in, got, tc.want)
		}
	}

	uriCases := []struct {
		in   string
		want string
	}{
		{"x-sonos-spotify:spotify%3atrack%3a0la64DF1pXfSU0Ff6EH8Cr?sid=12&flags=8232&sn=2", "spotify:track:0la64DF1pXfSU0Ff6EH8Cr"},
		{"spotify:track:ABC123", "spotify:track:ABC123"},
		{"x-rincon-cpcontainer:1006206cspotify%3aplaylist%3aPL1?sid=12", ""},
		{"x-sonosapi-stream:s32830?sid=254", ""},
	}
	for _, tc := range uriCases {
		if got := extractSpotifyTrackURI(tc.in); got != tc.want {
			t.Errorf("extractSpotifyTrackURI(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestParseCurrentTrackAndQueueItems(t *testing.T) {
	pos := positionInfo{
		Track:         36,
		TrackDuration: "0:04:37",
		RelTime:       "0:03:20",
		TrackURI:      "x-sonos-spotify:spotify%3atrack%3a0la64DF1pXfSU0Ff6EH8Cr?sid=12&flags=8232&sn=2",
		TrackMetaData: `<DIDL-Lite xmlns:dc="http://purl.org/dc/elements/1.1/" xmlns:upnp="urn:schemas-upnp-org:metadata-1-0/upnp/" xmlns="urn:schemas-upnp-org:metadata-1-0/DIDL-Lite/">` +
			`<item id="-1" parentID="-1" restricted="true">` +
			`<res duration="0:04:37">x-sonos-spotify:spotify%3atrack%3a0la64DF1pXfSU0Ff6EH8Cr?sid=12&amp;flags=8232&amp;sn=2</res>` +
			`<upnp:albumArtURI>/getaa?s=1&amp;u=abc</upnp:albumArtURI>` +
			`<dc:title>All I Want</dc:title>` +
			`<dc:creator>Kenny Chesney</dc:creator>` +
			`<upnp:album>Summer Hits</upnp:album>` +
			`</item></DIDL-Lite>`,
	}

	ct := parseCurrentTrack(pos, "x-rincon-queue:RINCON_1#0", "http://192.168.1.10:1400")
	if ct == nil {
		t.Fatal("expected CurrentTrack, got nil")
	}
	if ct.Title != "All I Want" || ct.Artist != "Kenny Chesney" || ct.Album != "Summer Hits" {
		t.Errorf("unexpected metadata: %+v", ct)
	}
	if ct.AlbumArtURI != "http://192.168.1.10:1400/getaa?s=1&u=abc" {
		t.Errorf("unexpected AlbumArtURI: %q", ct.AlbumArtURI)
	}
	if ct.SpotifyURI != "spotify:track:0la64DF1pXfSU0Ff6EH8Cr" || ct.QueueIndex != 36 {
		t.Errorf("unexpected spotify/queue fields: %+v", ct)
	}
	if ct.PositionMs != 200000 || ct.DurationMs != 277000 {
		t.Errorf("unexpected timing fields: pos=%d dur=%d", ct.PositionMs, ct.DurationMs)
	}

	// Non-queue playback should omit QueueIndex.
	ctRadio := parseCurrentTrack(pos, "x-sonosapi-stream:s32830", "http://192.168.1.10:1400")
	if ctRadio == nil || ctRadio.QueueIndex != 0 {
		t.Errorf("expected QueueIndex 0 for non-queue playback, got %+v", ctRadio)
	}

	// Empty position info returns nil.
	if empty := parseCurrentTrack(positionInfo{TrackMetaData: "NOT_IMPLEMENTED"}, "", "http://192.168.1.10:1400"); empty != nil {
		t.Errorf("expected nil CurrentTrack for empty info, got %+v", empty)
	}

	queueXML := `<DIDL-Lite xmlns:dc="http://purl.org/dc/elements/1.1/" xmlns:upnp="urn:schemas-upnp-org:metadata-1-0/upnp/" xmlns="urn:schemas-upnp-org:metadata-1-0/DIDL-Lite/">` +
		`<item id="Q:0/1" parentID="Q:0" restricted="true">` +
		`<res duration="0:02:51">x-sonos-spotify:spotify%3atrack%3a4TZBmJUj68ydmSXdrTQ7ZE?sid=12&amp;flags=8232&amp;sn=2</res>` +
		`<upnp:albumArtURI>/getaa?u=1</upnp:albumArtURI>` +
		`<dc:title>Winter Wonderland</dc:title>` +
		`<dc:creator>John Michael Montgomery</dc:creator>` +
		`<upnp:album>Mr. Snowman</upnp:album>` +
		`</item>` +
		`<item id="Q:0/2" parentID="Q:0" restricted="true">` +
		`<res duration="0:02:03">x-sonos-spotify:spotify%3atrack%3a5uPPCnnlCVwg0pDlPvUVfg?sid=12&amp;flags=8232&amp;sn=2</res>` +
		`<dc:title>Jingle Bell Rock</dc:title>` +
		`<dc:creator>Blake Shelton</dc:creator>` +
		`</item></DIDL-Lite>`

	qItems, err := parseDIDLQueueItems(queueXML, "http://192.168.1.10:1400", 1)
	if err != nil {
		t.Fatalf("parseDIDLQueueItems failed: %v", err)
	}
	if len(qItems) != 2 {
		t.Fatalf("expected 2 queue items, got %d", len(qItems))
	}
	if qItems[0].Position != 1 || qItems[0].ObjectID != "Q:0/1" || qItems[0].Title != "Winter Wonderland" ||
		qItems[0].Artist != "John Michael Montgomery" || qItems[0].Album != "Mr. Snowman" ||
		qItems[0].SpotifyURI != "spotify:track:4TZBmJUj68ydmSXdrTQ7ZE" || qItems[0].DurationMs != 171000 ||
		qItems[0].AlbumArtURI != "http://192.168.1.10:1400/getaa?u=1" {
		t.Errorf("unexpected first queue item: %+v", qItems[0])
	}
	if qItems[1].Position != 2 || qItems[1].DurationMs != 123000 {
		t.Errorf("unexpected second queue item: %+v", qItems[1])
	}
}
