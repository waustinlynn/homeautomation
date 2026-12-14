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
