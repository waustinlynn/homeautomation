(function () {
  "use strict";

  var SELECTED_SPEAKER_KEY = "ha_selected_speaker_id";
  var SELECTED_SPOTIFY_ACCOUNT_KEY = "ha.spotify.accountId";

  function loadStoredSpeakerId() {
    try {
      return window.localStorage.getItem(SELECTED_SPEAKER_KEY) || "";
    } catch (_e) {
      return "";
    }
  }

  function saveStoredSpeakerId(id) {
    try {
      if (id) {
        window.localStorage.setItem(SELECTED_SPEAKER_KEY, id);
      } else {
        window.localStorage.removeItem(SELECTED_SPEAKER_KEY);
      }
    } catch (_e) {
      // Ignore storage errors (e.g. private browsing).
    }
  }

  function loadStoredSpotifyAccountId() {
    try {
      return window.localStorage.getItem(SELECTED_SPOTIFY_ACCOUNT_KEY) || "";
    } catch (_e) {
      return "";
    }
  }

  function saveStoredSpotifyAccountId(id) {
    try {
      if (id) {
        window.localStorage.setItem(SELECTED_SPOTIFY_ACCOUNT_KEY, id);
      } else {
        window.localStorage.removeItem(SELECTED_SPOTIFY_ACCOUNT_KEY);
      }
    } catch (_e) {
      // Ignore storage errors (e.g. private browsing).
    }
  }

  var state = {
    speakers: [],
    groups: [],
    stations: [],
    selectedSpeakerId: loadStoredSpeakerId(),
    editingGroupCoordId: "",
    expandedGroupIds: {},
    wasPlaying: false,
    sourceFilter: "all",
    searchQuery: "",
    speakersMessage: "",
    stationsMessage: "",
    loadingState: false,
    loadingStations: false,
    spotify: {
      status: null,
      selectedAccountId: loadStoredSpotifyAccountId(),
      accounts: [],
      accountEpoch: 0,
      tab: "home",
      recent: [],
      recentLoaded: false,
      loadingRecent: false,
      recentError: "",
      recentNeedsReauth: false,
      playlists: [],
      playlistsLoaded: false,
      playlistFilter: "",
      tracks: [],
      tracksLoaded: false,
      loadingTracks: false,
      tracksError: "",
      tracksNeedsReauth: false,
      playingLiked: false,
      albums: [],
      albumsLoaded: false,
      loadingAlbums: false,
      albumsError: "",
      albumsNeedsReauth: false,
      libraryFilter: "",
      searchQuery: "",
      searchType: "all",
      searchResults: [],
      searchPerformed: false,
      savedMap: {},
      showAddLink: false,
      addLinkInput: "",
      addingLink: false,
      loadingPlaylists: false,
      searching: false,
      detail: null
    },
    lastStateSyncAt: 0,
    lastTrackSpotifyURI: "",
    seeking: false,
    seekPreviewMs: 0,
    queue: null,
    queueSpeakerId: "",
    queueOpen: false,
    queueHistoryOpen: false,
    lastQueueTrackURI: "",
    loadingQueue: false
  };

  var volumeTimers = {};
  var pendingVolumes = {};
  var localVolumes = {};
  var volumeSeq = {};
  var volumeUpdatedAt = {};

  function hasPendingVolume() {
    return Object.keys(pendingVolumes).length > 0;
  }

  function setLocalSpeakerVolume(speakerId, vol) {
    state.speakers.forEach(function (sp) {
      if (sp.id === speakerId) {
        sp.volume = vol;
      }
    });
    state.groups.forEach(function (g) {
      (g.members || []).forEach(function (m) {
        if (m.id === speakerId) {
          m.volume = vol;
        }
      });
    });
  }

  var npProgressRefs = null;
  var npRefs = null;
  var toastTimer = null;

  function resetNowPlayingRefs() {
    npProgressRefs = null;
    npRefs = null;
  }
  var spotifyToastTimer = null;

  var SVG_NS = "http://www.w3.org/2000/svg";
  var ICONS = {
    play: [
      ["polygon", { points: "7,4 20,12 7,20", fill: "currentColor", stroke: "currentColor", "stroke-width": "1.5", "stroke-linejoin": "round" }]
    ],
    pause: [
      ["rect", { x: "6", y: "4", width: "4", height: "16", rx: "1", fill: "currentColor", stroke: "none" }],
      ["rect", { x: "14", y: "4", width: "4", height: "16", rx: "1", fill: "currentColor", stroke: "none" }]
    ],
    stop: [
      ["rect", { x: "6", y: "6", width: "12", height: "12", rx: "1.5", fill: "currentColor", stroke: "none" }]
    ],
    previous: [
      ["rect", { x: "5", y: "5", width: "2.5", height: "14", rx: "0.8", fill: "currentColor", stroke: "none" }],
      ["polygon", { points: "19,5 9.5,12 19,19", fill: "currentColor", stroke: "currentColor", "stroke-width": "1.5", "stroke-linejoin": "round" }]
    ],
    next: [
      ["polygon", { points: "5,5 14.5,12 5,19", fill: "currentColor", stroke: "currentColor", "stroke-width": "1.5", "stroke-linejoin": "round" }],
      ["rect", { x: "16.5", y: "5", width: "2.5", height: "14", rx: "0.8", fill: "currentColor", stroke: "none" }]
    ],
    shuffle: [
      ["path", { d: "M16 3h5v5" }],
      ["path", { d: "M4 20L21 3" }],
      ["path", { d: "M21 16v5h-5" }],
      ["path", { d: "M15 15l6 6" }],
      ["path", { d: "M4 4l5 5" }]
    ],
    repeat: [
      ["path", { d: "M17 2l4 4-4 4" }],
      ["path", { d: "M3 11v-1a4 4 0 0 1 4-4h14" }],
      ["path", { d: "M7 22l-4-4 4-4" }],
      ["path", { d: "M21 13v1a4 4 0 0 1-4 4H3" }]
    ],
    "repeat-one": [
      ["path", { d: "M17 2l4 4-4 4" }],
      ["path", { d: "M3 11v-1a4 4 0 0 1 4-4h14" }],
      ["path", { d: "M7 22l-4-4 4-4" }],
      ["path", { d: "M21 13v1a4 4 0 0 1-4 4H3" }],
      ["path", { d: "M10.8 10.5l1.2-1v5" }]
    ],
    queue: [
      ["path", { d: "M3 6h14" }],
      ["path", { d: "M3 12h10" }],
      ["path", { d: "M3 18h10" }],
      ["path", { d: "M15 15h6" }],
      ["path", { d: "M18 12v6" }]
    ],
    "library-add": [
      ["circle", { cx: "12", cy: "12", r: "9" }],
      ["path", { d: "M12 8v8" }],
      ["path", { d: "M8 12h8" }]
    ],
    "library-saved": [
      ["circle", { cx: "12", cy: "12", r: "9" }],
      ["path", { d: "M8.5 12.5l2.5 2.5 4.5-5" }]
    ],
    trash: [
      ["path", { d: "M3 6h18" }],
      ["path", { d: "M8 6V4a1 1 0 0 1 1-1h6a1 1 0 0 1 1 1v2" }],
      ["path", { d: "M19 6l-1 14a2 2 0 0 1-2 2H8a2 2 0 0 1-2-2L5 6" }],
      ["path", { d: "M10 11v6" }],
      ["path", { d: "M14 11v6" }]
    ],
    refresh: [
      ["path", { d: "M21 12a9 9 0 1 1-3-6.7L21 8" }],
      ["path", { d: "M21 3v5h-5" }]
    ],
    group: [
      ["path", { d: "M14 5V4a1 1 0 0 0-1-1H5a1 1 0 0 0-1 1v12a1 1 0 0 0 1 1h2" }],
      ["rect", { x: "10", y: "7", width: "10", height: "14", rx: "1.5" }],
      ["circle", { cx: "15", cy: "10.7", r: "0.9", fill: "currentColor", stroke: "none" }],
      ["circle", { cx: "15", cy: "16", r: "2.2" }]
    ],
    ungroup: [
      ["path", { d: "M18.84 12.25l1.72-1.71a5 5 0 0 0-7.07-7.07l-1.72 1.71" }],
      ["path", { d: "M5.17 11.75l-1.71 1.71a5 5 0 0 0 7.07 7.07l1.71-1.71" }],
      ["path", { d: "M8 2v3" }],
      ["path", { d: "M2 8h3" }],
      ["path", { d: "M16 19v3" }],
      ["path", { d: "M19 16h3" }]
    ],
    search: [
      ["circle", { cx: "11", cy: "11", r: "7" }],
      ["path", { d: "M20 20l-3.5-3.5" }]
    ],
    "arrow-left": [
      ["path", { d: "M19 12H5" }],
      ["path", { d: "M12 19l-7-7 7-7" }]
    ],
    "queue-list": [
      ["path", { d: "M8 6h13" }],
      ["path", { d: "M8 12h13" }],
      ["path", { d: "M8 18h13" }],
      ["path", { d: "M3 6h.01" }],
      ["path", { d: "M3 12h.01" }],
      ["path", { d: "M3 18h.01" }]
    ],
    "queue-shuffle": [
      ["path", { d: "M3 6h14" }],
      ["path", { d: "M3 12h10" }],
      ["path", { d: "M3 18h7" }],
      ["path", { d: "M15 14l6 6" }],
      ["path", { d: "M18 14h3v3" }],
      ["path", { d: "M15 20l6-6" }]
    ],
    spinner: [
      ["path", { d: "M21 12a9 9 0 1 1-6.22-8.56" }]
    ],
    "chevron-down": [
      ["path", { d: "M6 9l6 6 6-6" }]
    ],
    "chevron-up": [
      ["path", { d: "M18 15l-6-6-6 6" }]
    ]
  };

  function createIcon(name, extraClass) {
    var svg = document.createElementNS(SVG_NS, "svg");
    svg.setAttribute("class", "icon" + (extraClass ? " " + extraClass : ""));
    svg.setAttribute("viewBox", "0 0 24 24");
    svg.setAttribute("fill", "none");
    svg.setAttribute("stroke", "currentColor");
    svg.setAttribute("stroke-width", "2");
    svg.setAttribute("stroke-linecap", "round");
    svg.setAttribute("stroke-linejoin", "round");
    svg.setAttribute("aria-hidden", "true");
    var spec = ICONS[name] || [];
    for (var i = 0; i < spec.length; i++) {
      var entry = spec[i];
      var el = document.createElementNS(SVG_NS, entry[0]);
      var attrs = entry[1];
      var keys = Object.keys(attrs);
      for (var j = 0; j < keys.length; j++) {
        el.setAttribute(keys[j], attrs[keys[j]]);
      }
      svg.appendChild(el);
    }
    return svg;
  }

  function setButtonIcon(btn, iconName, extraClass) {
    btn.textContent = "";
    btn.dataset.icon = iconName;
    btn.appendChild(createIcon(iconName, extraClass));
  }

  function createIconButton(opts) {
    var btn = document.createElement("button");
    btn.type = opts.type || "button";
    btn.className = "btn-icon" + (opts.className ? " " + opts.className : "");
    btn.setAttribute("aria-label", opts.label);
    btn.title = opts.title || opts.label;
    if (opts.pressed !== undefined) {
      btn.setAttribute("aria-pressed", opts.pressed ? "true" : "false");
    }
    if (opts.expanded !== undefined) {
      btn.setAttribute("aria-expanded", opts.expanded ? "true" : "false");
    }
    if (opts.disabled) {
      btn.disabled = true;
    }
    setButtonIcon(btn, opts.icon, opts.iconClass);
    return btn;
  }

  function setButtonBusy(btn, busy) {
    if (!btn) return;
    if (!btn.dataset.icon && !btn.dataset.origIcon) {
      btn.disabled = !!busy;
      return;
    }
    if (busy) {
      if (!btn.dataset.origIcon) {
        btn.dataset.origIcon = btn.dataset.icon;
      }
      btn.disabled = true;
      btn.classList.add("is-busy");
      btn.textContent = "";
      btn.appendChild(createIcon("spinner", "icon-spin"));
    } else {
      btn.classList.remove("is-busy");
      var origIcon = btn.dataset.origIcon || btn.dataset.icon;
      delete btn.dataset.origIcon;
      if (origIcon) {
        setButtonIcon(btn, origIcon);
      }
      btn.disabled = false;
    }
  }

  var els = {
    statusDot: document.getElementById("status-dot"),
    statusText: document.getElementById("status-text"),
    sonosSummary: document.getElementById("sonos-summary"),
    sonosToast: document.getElementById("sonos-toast"),
    groupsList: document.getElementById("groups-list"),
    btnRefreshState: document.getElementById("btn-refresh-state"),
    btnRescanLan: document.getElementById("btn-rescan-lan"),
    spotifyAccountBar: document.getElementById("spotify-account-bar"),
    spotifyAccountSelect: document.getElementById("spotify-account-select"),
    spotifyTargetSelect: document.getElementById("spotify-target-select"),
    spotifyStatusPill: document.getElementById("spotify-status-pill"),
    spotifyToast: document.getElementById("spotify-toast"),
    sonosNowPlaying: document.getElementById("sonos-now-playing"),
    spotifyContent: document.getElementById("spotify-content"),
    targetSelect: document.getElementById("target-select"),
    stationFilter: document.getElementById("station-filter"),
    btnRefreshStations: document.getElementById("btn-refresh-stations"),
    stationsList: document.getElementById("stations-list"),
    sourceButtons: Array.prototype.slice.call(document.querySelectorAll("[data-source-filter]"))
  };

  function showToast(msg, kind) {
    if (!els.sonosToast) return;
    if (toastTimer) {
      clearTimeout(toastTimer);
      toastTimer = null;
    }
    els.sonosToast.textContent = msg;
    els.sonosToast.className = "toast " + (kind === "err" ? "err" : "ok");
    toastTimer = setTimeout(function () {
      els.sonosToast.className = "toast hidden";
    }, 4500);
  }

  function showSpotifyToast(msg, kind) {
    if (!els.spotifyToast) return;
    if (spotifyToastTimer) {
      clearTimeout(spotifyToastTimer);
      spotifyToastTimer = null;
    }
    els.spotifyToast.textContent = msg;
    els.spotifyToast.className = "toast " + (kind === "err" ? "err" : "ok");
    spotifyToastTimer = setTimeout(function () {
      els.spotifyToast.className = "toast hidden";
    }, 5000);
  }

  function apiJSON(url, method, payload, extraHeaders) {
    var opts = {
      method: method || "GET",
      cache: "no-store",
      headers: {}
    };
    if (extraHeaders) {
      Object.keys(extraHeaders).forEach(function (k) {
        if (extraHeaders[k] !== undefined && extraHeaders[k] !== "") {
          opts.headers[k] = extraHeaders[k];
        }
      });
    }
    if (payload !== undefined) {
      opts.headers["Content-Type"] = "application/json";
      opts.body = JSON.stringify(payload);
    }
    return fetch(url, opts).then(function (res) {
      return res.json().catch(function () {
        return {};
      }).then(function (data) {
        if (!res.ok) {
          var err = new Error((data && data.error) || ("HTTP " + res.status));
          err.status = res.status;
          throw err;
        }
        return data;
      });
    });
  }

  function spotifyAPI(url, method, payload) {
    var headers = {};
    if (state.spotify.selectedAccountId) {
      headers["X-Spotify-Account"] = state.spotify.selectedAccountId;
    }
    return apiJSON(url, method, payload, headers);
  }

  function refreshHealth() {
    fetch("/healthz", { cache: "no-store" })
      .then(function (res) {
        if (!res.ok) throw new Error("HTTP " + res.status);
        return res.json();
      })
      .then(function (data) {
        if (data && data.status === "ok") {
          els.statusDot.classList.remove("degraded");
          els.statusText.textContent = "Online \u00b7 " + Math.floor(data.uptime_seconds) + "s uptime";
        }
      })
      .catch(function () {
        els.statusDot.classList.add("degraded");
        els.statusText.textContent = "Health check failed";
      });
  }

  function syncSelectedTarget() {
    if (state.groups.length === 0) {
      state.selectedSpeakerId = "";
      return;
    }
    var valid = state.groups.some(function (g) {
      return g.coordinator_id === state.selectedSpeakerId;
    });
    if (!valid) {
      state.selectedSpeakerId = (findPlayingGroup() || state.groups[0]).coordinator_id;
    }
    saveStoredSpeakerId(state.selectedSpeakerId);
  }

  function formatGroupLabel(group) {
    if (!group.members || group.members.length === 0) {
      return group.coordinator_name || "Unnamed Speaker";
    }
    return group.members.map(function (m) {
      return m.name;
    }).join(" + ");
  }

  function formatPlaybackLabel(pb) {
    switch ((pb || "").toUpperCase()) {
      case "PLAYING":
        return { text: "Playing", cls: "playing" };
      case "PAUSED_PLAYBACK":
        return { text: "Paused", cls: "paused" };
      case "TRANSITIONING":
        return { text: "Loading", cls: "paused" };
      case "STOPPED":
        return { text: "Stopped", cls: "muted" };
      default:
        return { text: "Ready", cls: "muted" };
    }
  }

  function updateSpotifySpeakerAvailability() {
    if (!els.spotifyContent) return;
    var hasTarget = !!state.selectedSpeakerId;
    var playBtns = els.spotifyContent.querySelectorAll("[data-spotify-play-btn]");
    Array.prototype.forEach.call(playBtns, function (btn) {
      btn.disabled = !hasTarget;
    });
    var likedBtns = els.spotifyContent.querySelectorAll("[data-spotify-liked-btn]");
    var disableLiked = !hasTarget || state.spotify.playingLiked || state.spotify.tracks.length === 0;
    Array.prototype.forEach.call(likedBtns, function (btn) {
      btn.disabled = disableLiked;
    });
  }

  function getSelectedGroup() {
    if (!state.selectedSpeakerId) return null;
    for (var i = 0; i < state.groups.length; i++) {
      if (state.groups[i].coordinator_id === state.selectedSpeakerId) {
        return state.groups[i];
      }
    }
    return null;
  }

  function isGroupPlaying(group) {
    if (!group) return false;
    var pb = (group.playback_state || "").toUpperCase();
    return pb === "PLAYING" || pb === "TRANSITIONING";
  }

  function isGroupActivePlayback(group) {
    if (!group) return false;
    var pb = (group.playback_state || "").toUpperCase();
    return pb === "PLAYING" || pb === "TRANSITIONING" || pb === "PAUSED_PLAYBACK";
  }

  function hasPlayingGroup() {
    return state.groups.some(isGroupPlaying);
  }

  function findPlayingGroup() {
    for (var i = 0; i < state.groups.length; i++) {
      if (isGroupPlaying(state.groups[i])) {
        return state.groups[i];
      }
    }
    return null;
  }

  function getNowPlayingGroup() {
    var sel = getSelectedGroup();
    if (sel && (state.queueOpen || (isGroupActivePlayback(sel) && (sel.current_track || sel.now_playing)))) {
      return sel;
    }
    var playing = findPlayingGroup();
    if (playing && (playing.current_track || playing.now_playing)) {
      return playing;
    }
    if (sel && isGroupPlaying(sel)) {
      return sel;
    }
    if (playing) {
      return playing;
    }
    return null;
  }

  function reconcileSpeakerVolume(sp, fetchStartedAt) {
    if (!sp || !sp.id) return;
    var id = sp.id;
    if (pendingVolumes[id] !== undefined) {
      sp.volume = pendingVolumes[id];
    } else if (fetchStartedAt && volumeUpdatedAt[id] && fetchStartedAt < volumeUpdatedAt[id] && localVolumes[id] !== undefined) {
      sp.volume = localVolumes[id];
    } else if (typeof sp.volume === "number" && sp.volume >= 0) {
      localVolumes[id] = sp.volume;
    }
  }

  function applyStatePayload(data, fetchStartedAt) {
    state.speakers = Array.isArray(data.speakers) ? data.speakers : [];
    state.groups = Array.isArray(data.groups) ? data.groups : [];
    state.speakers.forEach(function (sp) {
      reconcileSpeakerVolume(sp, fetchStartedAt);
    });
    state.groups.forEach(function (g) {
      (g.members || []).forEach(function (m) {
        reconcileSpeakerVolume(m, fetchStartedAt);
      });
    });
    state.speakersMessage = data.message || "";
    state.lastStateSyncAt = Date.now();
    syncSelectedTarget();

    var isPlayingNow = hasPlayingGroup();
    if (!isPlayingNow || !state.wasPlaying) {
      state.expandedGroupIds = {};
    } else {
      var validGroupIds = {};
      state.groups.forEach(function (g) {
        validGroupIds[g.coordinator_id] = true;
      });
      Object.keys(state.expandedGroupIds).forEach(function (id) {
        if (!validGroupIds[id]) {
          delete state.expandedGroupIds[id];
        }
      });
    }
    state.wasPlaying = isPlayingNow;

    var activeGroup = getNowPlayingGroup();
    var curSpotifyURI = (activeGroup && activeGroup.current_track && activeGroup.current_track.spotify_uri) || "";
    if (curSpotifyURI && curSpotifyURI !== state.lastTrackSpotifyURI) {
      state.lastTrackSpotifyURI = curSpotifyURI;
      if (state.spotify.status && state.spotify.status.connected && state.spotify.savedMap[curSpotifyURI] === undefined) {
        checkSpotifyLibraryContains([{ uri: curSpotifyURI }]);
      }
    } else if (!curSpotifyURI) {
      state.lastTrackSpotifyURI = "";
    }

    var curTrackURI = (activeGroup && activeGroup.current_track && (activeGroup.current_track.spotify_uri || activeGroup.current_track.track_uri)) || "";
    if (state.queueOpen && activeGroup) {
      var curIdx = (activeGroup.current_track && activeGroup.current_track.queue_index) || 0;
      var qIdx = (state.queue && state.queue.current_position) || 0;
      var qVer = (state.queue && state.queue.version) || 0;
      var gVer = activeGroup.queue_version || 0;
      if (state.queueSpeakerId !== activeGroup.coordinator_id || curIdx !== qIdx || gVer !== qVer || curTrackURI !== state.lastQueueTrackURI) {
        loadSonosQueue(activeGroup.coordinator_id);
      }
    }
    state.lastQueueTrackURI = curTrackURI;

    renderSpeakersAndGroups();
    renderTargetSelects();
    renderStations();
    updateSpotifySpeakerAvailability();
    renderNowPlaying();
  }

  function loadState(forceDiscover) {
    state.loadingState = true;
    if (els.btnRefreshState) {
      els.btnRefreshState.disabled = true;
      els.btnRefreshState.classList.add("is-spinning");
    }
    if (els.btnRescanLan) {
      els.btnRescanLan.disabled = true;
    }
    var url = forceDiscover ? "/api/sonos/state?refresh=1" : "/api/sonos/state";
    var fetchStartedAt = Date.now();
    return apiJSON(url, "GET")
      .then(function (data) {
        applyStatePayload(data, fetchStartedAt);
        if (forceDiscover && state.speakers.length > 0) {
          showToast("Found " + state.speakers.length + " Sonos speaker(s).", "ok");
        }
      })
      .catch(function (err) {
        showToast("Could not load Sonos speakers: " + err.message, "err");
      })
      .finally(function () {
        state.loadingState = false;
        if (els.btnRefreshState) {
          els.btnRefreshState.disabled = false;
          els.btnRefreshState.classList.remove("is-spinning");
        }
        if (els.btnRescanLan) {
          els.btnRescanLan.disabled = false;
        }
      });
  }

  function loadStations(forceRefresh) {
    if (!els.stationsList) return Promise.resolve();
    state.loadingStations = true;
    if (els.btnRefreshStations) {
      els.btnRefreshStations.disabled = true;
      els.btnRefreshStations.classList.add("is-spinning");
    }
    var url = forceRefresh ? "/api/sonos/stations?refresh=1" : "/api/sonos/stations";
    return apiJSON(url, "GET")
      .then(function (data) {
        state.stations = Array.isArray(data.stations) ? data.stations : [];
        state.stationsMessage = data.message || "";
        renderStations();
        if (forceRefresh) {
          showToast("Loaded " + state.stations.length + " station(s).", "ok");
        }
      })
      .catch(function (err) {
        showToast("Could not load stations: " + err.message, "err");
      })
      .finally(function () {
        state.loadingStations = false;
        if (els.btnRefreshStations) {
          els.btnRefreshStations.disabled = false;
          els.btnRefreshStations.classList.remove("is-spinning");
        }
      });
  }

  function parsePlayMode(pm) {
    switch ((pm || "NORMAL").toUpperCase()) {
      case "REPEAT_ALL":
        return { shuffle: false, repeat: "all" };
      case "REPEAT_ONE":
        return { shuffle: false, repeat: "one" };
      case "SHUFFLE_NOREPEAT":
        return { shuffle: true, repeat: "off" };
      case "SHUFFLE":
        return { shuffle: true, repeat: "all" };
      case "SHUFFLE_REPEAT_ONE":
        return { shuffle: true, repeat: "one" };
      default:
        return { shuffle: false, repeat: "off" };
    }
  }

  function buildPlayMode(shuffle, repeat) {
    if (shuffle) {
      if (repeat === "all") return "SHUFFLE";
      if (repeat === "one") return "SHUFFLE_REPEAT_ONE";
      return "SHUFFLE_NOREPEAT";
    }
    if (repeat === "all") return "REPEAT_ALL";
    if (repeat === "one") return "REPEAT_ONE";
    return "NORMAL";
  }

  function nextRepeatMode(cur) {
    if (cur === "off") return "all";
    if (cur === "all") return "one";
    return "off";
  }

  function repeatButtonLabel(repeat) {
    if (repeat === "all") return "Repeat All";
    if (repeat === "one") return "Repeat 1";
    return "Repeat Off";
  }

  function repeatButtonTooltip(repeat) {
    return repeatButtonLabel(repeat) + " (click to cycle Off / All / 1)";
  }

  function triggerSetPlayMode(speakerId, playMode) {
    return apiJSON("/api/sonos/play-mode", "POST", {
      speaker_id: speakerId,
      play_mode: playMode
    }).then(function () {
      return loadState(false).then(function () {
        if (state.queueOpen) {
          return loadSonosQueue(speakerId);
        }
      });
    }).catch(function (err) {
      showToast("Play mode update failed: " + err.message, "err");
    });
  }

  function triggerPlayback(speakerId, action) {
    return apiJSON("/api/sonos/playback", "POST", {
      speaker_id: speakerId,
      action: action
    }).then(function () {
      var delay = (action === "next" || action === "previous") ? 500 : 350;
      setTimeout(function () {
        loadState(false).then(function () {
          if (state.queueOpen && (action === "next" || action === "previous" || action === "play")) {
            loadSonosQueue(speakerId);
          }
        });
      }, delay);
    }).catch(function (err) {
      showToast("Playback command failed: " + err.message, "err");
    });
  }

  function triggerUngroup(speakerId, speakerName) {
    return apiJSON("/api/sonos/groups/ungroup", "POST", {
      speaker_id: speakerId
    }).then(function (data) {
      applyStatePayload(data);
      showToast("Ungrouped " + speakerName + ".", "ok");
    }).catch(function (err) {
      showToast("Could not ungroup " + speakerName + ": " + err.message, "err");
    });
  }

  function triggerSetGroup(coordinatorId, memberIds) {
    return apiJSON("/api/sonos/groups/set", "POST", {
      coordinator_id: coordinatorId,
      member_ids: memberIds
    }).then(function (data) {
      state.editingGroupCoordId = "";
      applyStatePayload(data);
      showToast("Updated speaker group.", "ok");
    }).catch(function (err) {
      showToast("Could not update group: " + err.message, "err");
    });
  }

  function scheduleVolume(speakerId, vol) {
    vol = Math.max(0, Math.min(100, Math.round(vol)));
    var seq = (volumeSeq[speakerId] || 0) + 1;
    volumeSeq[speakerId] = seq;
    pendingVolumes[speakerId] = vol;
    localVolumes[speakerId] = vol;
    volumeUpdatedAt[speakerId] = Date.now();
    setLocalSpeakerVolume(speakerId, vol);

    if (volumeTimers[speakerId]) {
      clearTimeout(volumeTimers[speakerId]);
    }
    volumeTimers[speakerId] = setTimeout(function () {
      delete volumeTimers[speakerId];
      apiJSON("/api/sonos/volume", "POST", {
        speaker_id: speakerId,
        volume: vol
      }).then(function () {
        if (volumeSeq[speakerId] === seq) {
          delete pendingVolumes[speakerId];
          volumeUpdatedAt[speakerId] = Date.now();
        }
      }).catch(function (err) {
        if (volumeSeq[speakerId] === seq) {
          delete pendingVolumes[speakerId];
          delete localVolumes[speakerId];
          delete volumeUpdatedAt[speakerId];
        }
        showToast("Volume update failed: " + err.message, "err");
        loadState(false);
      });
    }, 180);
  }

  function triggerPlayStation(station, btn) {
    var targetId = state.selectedSpeakerId;
    if (!targetId) {
      showToast("Select a speaker or group first.", "err");
      return;
    }
    setButtonBusy(btn, true);
    apiJSON("/api/sonos/play-station", "POST", {
      speaker_id: targetId,
      station_id: station.id
    }).then(function () {
      var targetName = getGroupNameByCoordId(targetId);
      showToast("Playing \"" + station.title + "\" on " + targetName + ".", "ok");
      setTimeout(function () {
        loadState(false);
      }, 600);
    }).catch(function (err) {
      showToast("Could not play \"" + station.title + "\": " + err.message, "err");
    }).finally(function () {
      setButtonBusy(btn, false);
      btn.disabled = !state.selectedSpeakerId;
    });
  }

  function getGroupNameByCoordId(coordId) {
    for (var i = 0; i < state.groups.length; i++) {
      if (state.groups[i].coordinator_id === coordId) {
        return formatGroupLabel(state.groups[i]);
      }
    }
    return "speaker";
  }

  function populateTargetDropdown(select) {
    if (!select) return;
    select.textContent = "";
    if (state.groups.length === 0) {
      var opt = document.createElement("option");
      opt.value = "";
      opt.textContent = "No speakers available";
      select.appendChild(opt);
      select.disabled = true;
      return;
    }
    select.disabled = false;
    state.groups.forEach(function (g) {
      var opt = document.createElement("option");
      opt.value = g.coordinator_id;
      opt.textContent = formatGroupLabel(g);
      if (g.coordinator_id === state.selectedSpeakerId) {
        opt.selected = true;
      }
      select.appendChild(opt);
    });
  }

  function renderTargetSelects() {
    populateTargetDropdown(els.targetSelect);
    populateTargetDropdown(els.spotifyTargetSelect);
  }

  function selectTargetSpeaker(coordId) {
    state.selectedSpeakerId = coordId;
    state.seeking = false;
    saveStoredSpeakerId(state.selectedSpeakerId);
    renderSpeakersAndGroups();
    renderTargetSelects();
    renderStations();
    updateSpotifySpeakerAvailability();
    if (state.queueOpen && state.queueSpeakerId !== coordId) {
      loadSonosQueue();
    } else {
      renderNowPlaying();
    }
  }

  function renderSpeakersAndGroups() {
    var spCount = state.speakers.length;
    var gpCount = state.groups.length;
    if (els.sonosSummary) {
      els.sonosSummary.textContent = spCount + " speaker" + (spCount === 1 ? "" : "s") +
        " \u00b7 " + gpCount + " group" + (gpCount === 1 ? "" : "s");
    }

    var container = els.groupsList;
    if (!container) return;
    container.textContent = "";

    if (gpCount === 0) {
      container.classList.remove("is-collapsed-mode");
      var empty = document.createElement("div");
      empty.className = "empty-state";

      var msg = document.createElement("p");
      msg.textContent = state.speakersMessage || "No Sonos speakers discovered on the local network yet.";
      empty.appendChild(msg);

      var hint = document.createElement("p");
      hint.appendChild(document.createTextNode("Make sure speakers are powered on, or set "));
      var code = document.createElement("code");
      code.textContent = "SONOS_SPEAKER_IPS";
      hint.appendChild(code);
      hint.appendChild(document.createTextNode(" in "));
      var envCode = document.createElement("code");
      envCode.textContent = "/opt/homeautomation/.env";
      hint.appendChild(envCode);
      hint.appendChild(document.createTextNode(" if multicast is blocked."));
      empty.appendChild(hint);

      var rescanBtn = document.createElement("button");
      rescanBtn.type = "button";
      rescanBtn.className = "btn-primary";
      rescanBtn.textContent = "Rescan LAN";
      rescanBtn.addEventListener("click", function () {
        loadState(true).then(function () {
          loadStations(true);
        });
      });
      empty.appendChild(rescanBtn);

      container.appendChild(empty);
      return;
    }

    var collapsible = hasPlayingGroup();
    container.classList.toggle("is-collapsed-mode", collapsible);
    var npGroup = getNowPlayingGroup();

    state.groups.forEach(function (group) {
      var isSelected = group.coordinator_id === state.selectedSpeakerId;
      var isExpanded = !collapsible || !!state.expandedGroupIds[group.coordinator_id] || state.editingGroupCoordId === group.coordinator_id;
      if (!isExpanded) {
        container.appendChild(buildCollapsedGroupCard(group, isSelected));
        return;
      }

      var card = document.createElement("div");
      card.className = "group-card" + (isSelected ? " selected" : "");

      // Header row
      var head = document.createElement("div");
      head.className = "group-head";

      var selectArea = document.createElement("div");
      selectArea.className = "group-select-area";
      selectArea.title = "Select this group as the playback target";
      selectArea.addEventListener("click", function () {
        selectTargetSpeaker(group.coordinator_id);
      });

      var titleLine = document.createElement("div");
      titleLine.className = "group-title-line";

      var titleEl = document.createElement("span");
      titleEl.className = "group-title";
      titleEl.textContent = formatGroupLabel(group);
      titleLine.appendChild(titleEl);

      if (isSelected) {
        var targetBadge = document.createElement("span");
        targetBadge.className = "pill";
        targetBadge.textContent = "Target";
        titleLine.appendChild(targetBadge);
      }

      var pbInfo = formatPlaybackLabel(group.playback_state);
      var pbBadge = document.createElement("span");
      pbBadge.className = "pill " + pbInfo.cls;
      pbBadge.textContent = pbInfo.text;
      titleLine.appendChild(pbBadge);

      selectArea.appendChild(titleLine);

      if (group.now_playing) {
        var np = document.createElement("div");
        np.className = "now-playing";
        np.textContent = group.now_playing;
        selectArea.appendChild(np);
      }

      head.appendChild(selectArea);

      // Transport + Group buttons
      var actions = document.createElement("div");
      actions.className = "group-actions";

      var transport = document.createElement("div");
      transport.className = "group-transport";

      var pbUpper = (group.playback_state || "").toUpperCase();
      [
        ["previous", "Previous track"],
        ["play", "Play"],
        ["pause", "Pause"],
        ["next", "Next track"],
        ["stop", "Stop"]
      ].forEach(function (pair) {
        var action = pair[0];
        var label = pair[1];
        var isCurrent = (action === "play" && pbUpper === "PLAYING") ||
          (action === "pause" && pbUpper === "PAUSED_PLAYBACK");
        var btn = createIconButton({
          icon: action,
          className: "btn-sm" + (isCurrent ? " btn-toggle-active" : ""),
          label: label,
          title: label
        });
        btn.addEventListener("click", function (e) {
          e.stopPropagation();
          triggerPlayback(group.coordinator_id, action);
        });
        transport.appendChild(btn);
      });
      actions.appendChild(transport);

      var modeActions = document.createElement("div");
      modeActions.className = "group-mode-actions";

      var pmState = parsePlayMode(group.play_mode);
      var shuffleBtn = createIconButton({
        icon: "shuffle",
        className: "btn-sm" + (pmState.shuffle ? " btn-toggle-active" : ""),
        label: pmState.shuffle ? "Shuffle on" : "Shuffle off",
        title: pmState.shuffle ? "Turn shuffle off" : "Turn shuffle on",
        pressed: pmState.shuffle
      });
      shuffleBtn.addEventListener("click", function (e) {
        e.stopPropagation();
        var nextMode = buildPlayMode(!pmState.shuffle, pmState.repeat);
        triggerSetPlayMode(group.coordinator_id, nextMode);
      });
      modeActions.appendChild(shuffleBtn);

      var repeatActive = pmState.repeat !== "off";
      var repeatBtn = createIconButton({
        icon: pmState.repeat === "one" ? "repeat-one" : "repeat",
        className: "btn-sm" + (repeatActive ? " btn-toggle-active" : ""),
        label: repeatButtonLabel(pmState.repeat),
        title: repeatButtonTooltip(pmState.repeat),
        pressed: repeatActive
      });
      repeatBtn.addEventListener("click", function (e) {
        e.stopPropagation();
        var nextMode = buildPlayMode(pmState.shuffle, nextRepeatMode(pmState.repeat));
        triggerSetPlayMode(group.coordinator_id, nextMode);
      });
      modeActions.appendChild(repeatBtn);

      if (state.speakers.length > 1) {
        var isEditing = state.editingGroupCoordId === group.coordinator_id;
        var grpBtn = createIconButton({
          icon: "group",
          className: "btn-sm" + (isEditing ? " btn-primary" : ""),
          label: isEditing ? "Close speaker group editor" : "Edit speaker group",
          title: isEditing ? "Close group editor" : "Group speakers",
          expanded: isEditing
        });
        grpBtn.addEventListener("click", function (e) {
          e.stopPropagation();
          state.editingGroupCoordId = isEditing ? "" : group.coordinator_id;
          renderSpeakersAndGroups();
        });
        modeActions.appendChild(grpBtn);
      }

      var isQueueOpenHere = state.queueOpen && !!npGroup && npGroup.coordinator_id === group.coordinator_id;
      var qBtn = createIconButton({
        icon: "queue-list",
        className: "btn-sm" + (isQueueOpenHere ? " btn-toggle-active" : ""),
        label: isQueueOpenHere ? "Hide queue for " + formatGroupLabel(group) : "View queue for " + formatGroupLabel(group),
        title: isQueueOpenHere ? "Hide queue" : "View queue",
        expanded: isQueueOpenHere
      });
      qBtn.addEventListener("click", function (e) {
        e.stopPropagation();
        if (isQueueOpenHere) {
          state.queueOpen = false;
          renderSpeakersAndGroups();
          renderNowPlaying();
          return;
        }
        state.queueOpen = true;
        selectTargetSpeaker(group.coordinator_id);
        loadSonosQueue();
        if (els.sonosNowPlaying && els.sonosNowPlaying.scrollIntoView) {
          els.sonosNowPlaying.scrollIntoView({ behavior: "smooth", block: "nearest" });
        }
      });
      modeActions.appendChild(qBtn);

      if (collapsible) {
        var collapseBtn = createIconButton({
          icon: "chevron-up",
          className: "btn-sm",
          label: "Collapse speaker options for " + formatGroupLabel(group),
          title: "Collapse speaker options",
          expanded: true
        });
        collapseBtn.addEventListener("click", function (e) {
          e.stopPropagation();
          delete state.expandedGroupIds[group.coordinator_id];
          if (state.editingGroupCoordId === group.coordinator_id) {
            state.editingGroupCoordId = "";
          }
          renderSpeakersAndGroups();
        });
        modeActions.appendChild(collapseBtn);
      }

      actions.appendChild(modeActions);

      head.appendChild(actions);
      card.appendChild(head);

      // Inline Group Editor
      if (state.editingGroupCoordId === group.coordinator_id) {
        card.appendChild(buildGroupEditor(group));
      }

      // Member rows
      var membersList = document.createElement("div");
      membersList.className = "members-list";
      (group.members || []).forEach(function (member) {
        membersList.appendChild(buildMemberRow(member, (group.members || []).length));
      });
      card.appendChild(membersList);

      container.appendChild(card);
    });
  }

  function buildGroupEditor(group) {
    var editor = document.createElement("div");
    editor.className = "group-editor";

    var label = document.createElement("div");
    label.className = "group-editor-title";
    label.textContent = "Choose speakers to group with " + group.coordinator_name + ":";
    editor.appendChild(label);

    var checklist = document.createElement("div");
    checklist.className = "group-checklist";

    var currentMembers = {};
    (group.member_ids || []).forEach(function (id) {
      currentMembers[id] = true;
    });

    var checkboxes = [];
    state.speakers.forEach(function (sp) {
      var item = document.createElement("label");
      item.className = "check-item";

      var cb = document.createElement("input");
      cb.type = "checkbox";
      cb.value = sp.id;
      cb.checked = !!currentMembers[sp.id];
      if (sp.id === group.coordinator_id) {
        cb.checked = true;
        cb.disabled = true;
      }
      checkboxes.push(cb);

      var nameSpan = document.createElement("span");
      nameSpan.textContent = sp.name + (sp.id === group.coordinator_id ? " (Leader)" : "");

      item.appendChild(cb);
      item.appendChild(nameSpan);
      checklist.appendChild(item);
    });
    editor.appendChild(checklist);

    var footer = document.createElement("div");
    footer.className = "group-editor-footer";

    var quickBtns = document.createElement("div");
    quickBtns.className = "btn-group";

    var allBtn = document.createElement("button");
    allBtn.type = "button";
    allBtn.className = "btn-sm";
    allBtn.textContent = "All Speakers";
    allBtn.addEventListener("click", function () {
      checkboxes.forEach(function (cb) {
        cb.checked = true;
      });
    });

    var onlyBtn = document.createElement("button");
    onlyBtn.type = "button";
    onlyBtn.className = "btn-sm";
    onlyBtn.textContent = "Only " + group.coordinator_name;
    onlyBtn.addEventListener("click", function () {
      checkboxes.forEach(function (cb) {
        cb.checked = cb.value === group.coordinator_id;
      });
    });

    quickBtns.appendChild(allBtn);
    quickBtns.appendChild(onlyBtn);
    footer.appendChild(quickBtns);

    var saveBtns = document.createElement("div");
    saveBtns.className = "btn-group";

    var cancelBtn = document.createElement("button");
    cancelBtn.type = "button";
    cancelBtn.className = "btn-sm";
    cancelBtn.textContent = "Cancel";
    cancelBtn.addEventListener("click", function () {
      state.editingGroupCoordId = "";
      renderSpeakersAndGroups();
    });

    var applyBtn = document.createElement("button");
    applyBtn.type = "button";
    applyBtn.className = "btn-sm btn-primary";
    applyBtn.textContent = "Apply";
    applyBtn.addEventListener("click", function () {
      var selectedIds = checkboxes
        .filter(function (cb) { return cb.checked; })
        .map(function (cb) { return cb.value; });
      applyBtn.disabled = true;
      triggerSetGroup(group.coordinator_id, selectedIds).finally(function () {
        applyBtn.disabled = false;
      });
    });

    saveBtns.appendChild(cancelBtn);
    saveBtns.appendChild(applyBtn);
    footer.appendChild(saveBtns);
    editor.appendChild(footer);

    return editor;
  }

  function buildVolumeControl(member) {
    var volWrap = document.createElement("div");
    volWrap.className = "volume-wrap";

    var hasVol = typeof member.volume === "number" && member.volume >= 0;
    var curVol = hasVol ? Math.max(0, Math.min(100, Math.round(member.volume))) : 0;

    var decBtn = document.createElement("button");
    decBtn.type = "button";
    decBtn.className = "volume-btn";
    decBtn.textContent = "\u2212";
    decBtn.setAttribute("aria-label", "Decrease " + member.name + " volume");
    decBtn.title = "Decrease volume";
    decBtn.disabled = !hasVol || curVol <= 0;

    var bar = document.createElement("div");
    bar.className = "volume-bar";
    bar.setAttribute("role", "progressbar");
    bar.setAttribute("aria-valuemin", "0");
    bar.setAttribute("aria-valuemax", "100");
    bar.setAttribute("aria-label", member.name + " volume");
    if (hasVol) {
      bar.setAttribute("aria-valuenow", String(curVol));
    }

    var fill = document.createElement("div");
    fill.className = "volume-bar-fill";
    fill.style.width = (hasVol ? curVol : 0) + "%";
    bar.appendChild(fill);

    var incBtn = document.createElement("button");
    incBtn.type = "button";
    incBtn.className = "volume-btn";
    incBtn.textContent = "+";
    incBtn.setAttribute("aria-label", "Increase " + member.name + " volume");
    incBtn.title = "Increase volume";
    incBtn.disabled = !hasVol || curVol >= 100;

    var readout = document.createElement("span");
    readout.className = "volume-val";
    readout.textContent = hasVol ? (curVol + "%") : "--";

    function stepVolume(delta) {
      if (!hasVol) return;
      var nextVol = Math.max(0, Math.min(100, curVol + delta));
      if (nextVol === curVol) return;
      curVol = nextVol;
      fill.style.width = curVol + "%";
      bar.setAttribute("aria-valuenow", String(curVol));
      readout.textContent = curVol + "%";
      decBtn.disabled = curVol <= 0;
      incBtn.disabled = curVol >= 100;
      scheduleVolume(member.id, curVol);
    }

    decBtn.addEventListener("click", function (e) {
      e.stopPropagation();
      stepVolume(-1);
    });
    incBtn.addEventListener("click", function (e) {
      e.stopPropagation();
      stepVolume(1);
    });

    volWrap.appendChild(decBtn);
    volWrap.appendChild(bar);
    volWrap.appendChild(incBtn);
    volWrap.appendChild(readout);
    return volWrap;
  }

  function buildCollapsedGroupCard(group, isSelected) {
    var card = document.createElement("div");
    card.className = "group-card is-collapsed" + (isSelected ? " selected" : "");
    card.addEventListener("click", function (e) {
      if (e.target && e.target.closest && e.target.closest(".volume-wrap")) {
        return;
      }
      state.expandedGroupIds[group.coordinator_id] = true;
      renderSpeakersAndGroups();
    });

    var membersWrap = document.createElement("div");
    membersWrap.className = "collapsed-members";

    var members = group.members || [];
    if (members.length === 0) {
      var fallbackName = group.coordinator_name || "Unnamed Speaker";
      var fallbackRow = document.createElement("div");
      fallbackRow.className = "collapsed-member-row";

      var fallbackBtn = document.createElement("button");
      fallbackBtn.type = "button";
      fallbackBtn.className = "collapsed-speaker-toggle";
      fallbackBtn.setAttribute("aria-expanded", "false");
      fallbackBtn.setAttribute("aria-label", "Expand speaker options for " + fallbackName);
      fallbackBtn.title = "Expand speaker options";
      fallbackBtn.appendChild(createIcon("chevron-down", "collapsed-chevron"));

      var fallbackSpan = document.createElement("span");
      fallbackSpan.className = "collapsed-speaker-name";
      fallbackSpan.textContent = fallbackName;
      fallbackBtn.appendChild(fallbackSpan);

      fallbackBtn.addEventListener("click", function (e) {
        e.stopPropagation();
        state.expandedGroupIds[group.coordinator_id] = true;
        renderSpeakersAndGroups();
      });

      fallbackRow.appendChild(fallbackBtn);
      membersWrap.appendChild(fallbackRow);
    } else {
      members.forEach(function (member, idx) {
        var row = document.createElement("div");
        row.className = "collapsed-member-row";

        var toggleBtn = document.createElement("button");
        toggleBtn.type = "button";
        toggleBtn.className = "collapsed-speaker-toggle";
        toggleBtn.setAttribute("aria-expanded", "false");
        toggleBtn.setAttribute("aria-label", "Expand speaker options for " + member.name);
        toggleBtn.title = "Expand speaker options";

        if (idx === 0) {
          toggleBtn.appendChild(createIcon("chevron-down", "collapsed-chevron"));
        } else {
          var spacer = document.createElement("span");
          spacer.className = "collapsed-chevron-spacer";
          spacer.setAttribute("aria-hidden", "true");
          toggleBtn.appendChild(spacer);
        }

        var nameSpan = document.createElement("span");
        nameSpan.className = "collapsed-speaker-name";
        nameSpan.textContent = member.name;
        toggleBtn.appendChild(nameSpan);

        toggleBtn.addEventListener("click", function (e) {
          e.stopPropagation();
          state.expandedGroupIds[group.coordinator_id] = true;
          renderSpeakersAndGroups();
        });

        row.appendChild(toggleBtn);
        row.appendChild(buildVolumeControl(member));
        membersWrap.appendChild(row);
      });
    }

    card.appendChild(membersWrap);
    return card;
  }

  function buildMemberRow(member, groupSize) {
    var row = document.createElement("div");
    row.className = "member-row";

    var left = document.createElement("div");
    left.className = "member-name-wrap";

    var nameEl = document.createElement("span");
    nameEl.textContent = member.name;
    left.appendChild(nameEl);

    if (member.is_coordinator && groupSize > 1) {
      var leader = document.createElement("span");
      leader.className = "pill muted";
      leader.textContent = "Leader";
      left.appendChild(leader);
    } else if (!member.is_coordinator) {
      var ungroupBtn = createIconButton({
        icon: "ungroup",
        className: "btn-sm",
        label: "Ungroup " + member.name,
        title: "Ungroup " + member.name
      });
      ungroupBtn.addEventListener("click", function () {
        setButtonBusy(ungroupBtn, true);
        triggerUngroup(member.id, member.name).finally(function () {
          setButtonBusy(ungroupBtn, false);
        });
      });
      left.appendChild(ungroupBtn);
    }

    row.appendChild(left);
    row.appendChild(buildVolumeControl(member));

    return row;
  }

  function createFallbackNoteIcon() {
    var ns = "http://www.w3.org/2000/svg";
    var svg = document.createElementNS(ns, "svg");
    svg.setAttribute("width", "20");
    svg.setAttribute("height", "20");
    svg.setAttribute("viewBox", "0 0 24 24");
    svg.setAttribute("fill", "none");
    svg.setAttribute("stroke", "currentColor");
    svg.setAttribute("stroke-width", "2");
    svg.setAttribute("stroke-linecap", "round");
    svg.setAttribute("stroke-linejoin", "round");

    var path = document.createElementNS(ns, "path");
    path.setAttribute("d", "M9 18V5l12-2v13");
    svg.appendChild(path);

    var c1 = document.createElementNS(ns, "circle");
    c1.setAttribute("cx", "6");
    c1.setAttribute("cy", "18");
    c1.setAttribute("r", "3");
    svg.appendChild(c1);

    var c2 = document.createElementNS(ns, "circle");
    c2.setAttribute("cx", "18");
    c2.setAttribute("cy", "16");
    c2.setAttribute("r", "3");
    svg.appendChild(c2);

    return svg;
  }

  function createArtElement(imageURL, className) {
    var art = document.createElement("div");
    art.className = className || "station-art";
    if (imageURL) {
      var img = document.createElement("img");
      img.src = imageURL;
      img.alt = "";
      img.loading = "lazy";
      img.addEventListener("error", function () {
        art.textContent = "";
        art.appendChild(createFallbackNoteIcon());
      });
      art.appendChild(img);
    } else {
      art.appendChild(createFallbackNoteIcon());
    }
    return art;
  }

  function renderStations() {
    var container = els.stationsList;
    if (!container) return;
    container.textContent = "";

    var query = state.searchQuery.trim().toLowerCase();
    var filtered = state.stations.filter(function (st) {
      if (state.sourceFilter !== "all" && st.source !== state.sourceFilter) {
        return false;
      }
      if (query) {
        var hay = (st.title + " " + (st.description || "")).toLowerCase();
        return hay.indexOf(query) !== -1;
      }
      return true;
    });

    if (filtered.length === 0) {
      var empty = document.createElement("div");
      empty.className = "empty-state";
      var p = document.createElement("p");
      if (state.stations.length === 0) {
        p.textContent = state.stationsMessage ||
          "No stations found yet. Stations are loaded from Sonos Favorites and My Radio Stations in the Sonos app.";
      } else {
        p.textContent = "No stations match the current filter.";
      }
      empty.appendChild(p);
      container.appendChild(empty);
      return;
    }

    filtered.forEach(function (st) {
      var row = document.createElement("div");
      row.className = "station-row";

      var main = document.createElement("div");
      main.className = "station-main";
      main.appendChild(createArtElement(st.album_art_uri, "station-art"));

      var meta = document.createElement("div");
      meta.className = "station-meta";

      var title = document.createElement("div");
      title.className = "station-title";
      title.textContent = st.title;
      meta.appendChild(title);

      var sub = document.createElement("div");
      sub.className = "station-sub";

      var sourcePill = document.createElement("span");
      sourcePill.className = "pill muted";
      sourcePill.textContent = st.source === "favorite" ? "Favorite" : "Radio";
      sub.appendChild(sourcePill);

      if (st.description) {
        var desc = document.createElement("span");
        desc.className = "station-desc";
        desc.textContent = st.description;
        sub.appendChild(desc);
      }

      meta.appendChild(sub);
      main.appendChild(meta);
      row.appendChild(main);

      var playBtn = createIconButton({
        icon: "play",
        className: "btn-primary",
        label: "Play " + st.title,
        title: "Play",
        disabled: !state.selectedSpeakerId
      });
      playBtn.addEventListener("click", function () {
        triggerPlayStation(st, playBtn);
      });
      row.appendChild(playBtn);

      container.appendChild(row);
    });
  }

  // Spotify integration
  function handleSpotifyAccountError(err) {
    if (!err) return;
    if (err.status === 404 || /not connected|account not found/i.test(err.message || "")) {
      state.spotify.selectedAccountId = "";
      saveStoredSpotifyAccountId("");
      loadSpotifyStatus();
    }
  }

  function renderSpotifyAccountSelector() {
    var bar = els.spotifyAccountBar;
    var sel = els.spotifyAccountSelect;
    if (!bar || !sel) return;
    var accounts = Array.isArray(state.spotify.accounts) ? state.spotify.accounts : [];
    if (accounts.length <= 1) {
      bar.classList.add("hidden");
      sel.textContent = "";
      return;
    }
    bar.classList.remove("hidden");
    sel.textContent = "";
    accounts.forEach(function (acct) {
      var opt = document.createElement("option");
      opt.value = acct.id;
      opt.textContent = (acct.user_name || acct.id) + (acct.default ? " (Default)" : "");
      sel.appendChild(opt);
    });
    if (state.spotify.selectedAccountId) {
      sel.value = state.spotify.selectedAccountId;
    }
  }

  function resetSpotifyAccountCaches() {
    state.spotify.recent = [];
    state.spotify.recentLoaded = false;
    state.spotify.loadingRecent = false;
    state.spotify.recentError = "";
    state.spotify.recentNeedsReauth = false;
    state.spotify.playlists = [];
    state.spotify.playlistsLoaded = false;
    state.spotify.loadingPlaylists = false;
    state.spotify.tracks = [];
    state.spotify.tracksLoaded = false;
    state.spotify.loadingTracks = false;
    state.spotify.tracksError = "";
    state.spotify.tracksNeedsReauth = false;
    state.spotify.albums = [];
    state.spotify.albumsLoaded = false;
    state.spotify.loadingAlbums = false;
    state.spotify.albumsError = "";
    state.spotify.albumsNeedsReauth = false;
    state.spotify.savedMap = {};
    state.spotify.detail = null;
  }

  function selectSpotifyAccount(accountId) {
    var nextId = (accountId || "").trim();
    if (nextId === state.spotify.selectedAccountId) {
      return;
    }
    state.spotify.selectedAccountId = nextId;
    saveStoredSpotifyAccountId(nextId);
    state.spotify.accountEpoch += 1;
    resetSpotifyAccountCaches();
    renderSpotifyAccountSelector();
    renderSpotify();
    renderNowPlaying();
    loadSpotifyStatus();
    if (state.spotify.tab === "home" && state.spotify.searchResults.length > 0) {
      checkSpotifyLibraryContains(state.spotify.searchResults);
    }
  }

  function loadSpotifyStatus() {
    var epoch = state.spotify.accountEpoch;
    return spotifyAPI("/api/spotify/status", "GET")
      .then(function (data) {
        if (epoch !== state.spotify.accountEpoch) return;
        state.spotify.status = data;
        state.spotify.accounts = (data && Array.isArray(data.accounts)) ? data.accounts : [];
        if (data && data.connected && data.active_account_id) {
          state.spotify.selectedAccountId = data.active_account_id;
          saveStoredSpotifyAccountId(data.active_account_id);
        } else if (!data || !data.connected) {
          state.spotify.selectedAccountId = "";
          saveStoredSpotifyAccountId("");
        }
        renderSpotifyAccountSelector();
        if (data && data.connected) {
          renderSpotify();
          if (els.spotifyContent) {
            if (state.spotify.tab === "home") {
              if (!state.spotify.recentLoaded && !state.spotify.recentNeedsReauth) {
                loadSpotifyRecent(false);
              }
            } else if (state.spotify.tab === "playlists" && !state.spotify.playlistsLoaded) {
              loadSpotifyPlaylists(false);
            } else if (state.spotify.tab === "tracks" && !state.spotify.tracksLoaded && !state.spotify.tracksNeedsReauth) {
              loadSpotifyTracks(false);
            } else if (state.spotify.tab === "albums" && !state.spotify.albumsLoaded && !state.spotify.albumsNeedsReauth) {
              loadSpotifyAlbums(false);
            }
          }
          var activeGroup = getNowPlayingGroup();
          var curSpotifyURI = (activeGroup && activeGroup.current_track && activeGroup.current_track.spotify_uri) || "";
          if (curSpotifyURI && state.spotify.savedMap[curSpotifyURI] === undefined) {
            checkSpotifyLibraryContains([{ uri: curSpotifyURI }]);
          }
        } else {
          renderSpotify();
        }
        renderNowPlaying();
      })
      .catch(function (err) {
        if (epoch !== state.spotify.accountEpoch) return;
        state.spotify.accounts = [];
        renderSpotifyAccountSelector();
        state.spotify.status = {
          configured: false,
          connected: false,
          message: err.message
        };
        renderSpotify();
      });
  }

  function loadSpotifyRecent(forceRefresh) {
    if (state.spotify.loadingRecent) return Promise.resolve();
    var epoch = state.spotify.accountEpoch;
    state.spotify.loadingRecent = true;
    state.spotify.recentError = "";
    state.spotify.recentNeedsReauth = false;
    renderSpotify();
    var url = forceRefresh ? "/api/spotify/recent?refresh=1" : "/api/spotify/recent";
    return spotifyAPI(url, "GET")
      .then(function (data) {
        if (epoch !== state.spotify.accountEpoch) return;
        state.spotify.recent = Array.isArray(data.items) ? data.items : [];
        state.spotify.recentLoaded = true;
        checkSpotifyLibraryContains(state.spotify.recent);
        if (forceRefresh) {
          var recentCount = state.spotify.recent.length;
          showSpotifyToast(
            "Loaded " + recentCount + " recently played " + (recentCount === 1 ? "playlist/album." : "playlists & albums."),
            "ok"
          );
        }
      })
      .catch(function (err) {
        if (epoch !== state.spotify.accountEpoch) return;
        if (err.status === 403) {
          state.spotify.recentNeedsReauth = true;
          state.spotify.recentError = "Spotify permission missing for Recently Played.";
        } else {
          state.spotify.recentError = err.message;
          showSpotifyToast("Could not load recently played: " + err.message, "err");
        }
        handleSpotifyAccountError(err);
      })
      .finally(function () {
        if (epoch !== state.spotify.accountEpoch) return;
        state.spotify.loadingRecent = false;
        renderSpotify();
      });
  }

  function loadSpotifyPlaylists(forceRefresh) {
    if (state.spotify.loadingPlaylists) return Promise.resolve();
    var epoch = state.spotify.accountEpoch;
    state.spotify.loadingPlaylists = true;
    renderSpotify();
    var url = forceRefresh ? "/api/spotify/playlists?refresh=1" : "/api/spotify/playlists";
    return spotifyAPI(url, "GET")
      .then(function (data) {
        if (epoch !== state.spotify.accountEpoch) return;
        state.spotify.playlists = Array.isArray(data.items) ? data.items : [];
        state.spotify.playlistsLoaded = true;
        if (forceRefresh) {
          showSpotifyToast("Loaded " + state.spotify.playlists.length + " Spotify playlist(s).", "ok");
        }
      })
      .catch(function (err) {
        if (epoch !== state.spotify.accountEpoch) return;
        showSpotifyToast("Could not load Spotify playlists: " + err.message, "err");
        handleSpotifyAccountError(err);
      })
      .finally(function () {
        if (epoch !== state.spotify.accountEpoch) return;
        state.spotify.loadingPlaylists = false;
        renderSpotify();
      });
  }

  function loadSpotifyTracks(forceRefresh) {
    if (state.spotify.loadingTracks) return Promise.resolve();
    var epoch = state.spotify.accountEpoch;
    state.spotify.loadingTracks = true;
    state.spotify.tracksError = "";
    state.spotify.tracksNeedsReauth = false;
    renderSpotify();
    var url = forceRefresh ? "/api/spotify/tracks?refresh=1" : "/api/spotify/tracks";
    return spotifyAPI(url, "GET")
      .then(function (data) {
        if (epoch !== state.spotify.accountEpoch) return;
        state.spotify.tracks = Array.isArray(data.items) ? data.items : [];
        state.spotify.tracksLoaded = true;
        if (forceRefresh) {
          showSpotifyToast("Loaded " + state.spotify.tracks.length + " liked song(s).", "ok");
        }
      })
      .catch(function (err) {
        if (epoch !== state.spotify.accountEpoch) return;
        if (err.status === 403) {
          state.spotify.tracksNeedsReauth = true;
          state.spotify.tracksError = "Spotify permission missing for Liked Songs.";
        } else {
          state.spotify.tracksError = err.message;
          showSpotifyToast("Could not load liked songs: " + err.message, "err");
        }
        handleSpotifyAccountError(err);
      })
      .finally(function () {
        if (epoch !== state.spotify.accountEpoch) return;
        state.spotify.loadingTracks = false;
        renderSpotify();
      });
  }

  function loadSpotifyAlbums(forceRefresh) {
    if (state.spotify.loadingAlbums) return Promise.resolve();
    var epoch = state.spotify.accountEpoch;
    state.spotify.loadingAlbums = true;
    state.spotify.albumsError = "";
    state.spotify.albumsNeedsReauth = false;
    renderSpotify();
    var url = forceRefresh ? "/api/spotify/albums?refresh=1" : "/api/spotify/albums";
    return spotifyAPI(url, "GET")
      .then(function (data) {
        if (epoch !== state.spotify.accountEpoch) return;
        state.spotify.albums = Array.isArray(data.items) ? data.items : [];
        state.spotify.albumsLoaded = true;
        if (forceRefresh) {
          showSpotifyToast("Loaded " + state.spotify.albums.length + " saved album(s).", "ok");
        }
      })
      .catch(function (err) {
        if (epoch !== state.spotify.accountEpoch) return;
        if (err.status === 403) {
          state.spotify.albumsNeedsReauth = true;
          state.spotify.albumsError = "Spotify permission missing for Saved Albums.";
        } else {
          state.spotify.albumsError = err.message;
          showSpotifyToast("Could not load saved albums: " + err.message, "err");
        }
        handleSpotifyAccountError(err);
      })
      .finally(function () {
        if (epoch !== state.spotify.accountEpoch) return;
        state.spotify.loadingAlbums = false;
        renderSpotify();
      });
  }

  function openDetail(item) {
    if (!item || (item.type !== "playlist" && item.type !== "album") || !item.id) {
      return;
    }
    var epoch = state.spotify.accountEpoch;
    state.spotify.detail = {
      item: item,
      tracks: [],
      loading: true,
      error: "",
      needsReauth: false,
      filter: ""
    };
    renderSpotify();

    var url = item.type === "playlist"
      ? "/api/spotify/playlists/" + encodeURIComponent(item.id) + "/tracks"
      : "/api/spotify/albums/" + encodeURIComponent(item.id) + "/tracks";

    spotifyAPI(url, "GET")
      .then(function (data) {
        if (epoch !== state.spotify.accountEpoch) return;
        if (!state.spotify.detail || state.spotify.detail.item.uri !== item.uri) return;
        var tracks = Array.isArray(data.items) ? data.items : [];
        state.spotify.detail.tracks = tracks;
        state.spotify.detail.loading = false;
        var toCheck = [item].concat(tracks.slice(0, 39));
        checkSpotifyLibraryContains(toCheck);
        renderSpotify();
      })
      .catch(function (err) {
        if (epoch !== state.spotify.accountEpoch) return;
        if (!state.spotify.detail || state.spotify.detail.item.uri !== item.uri) return;
        state.spotify.detail.loading = false;
        if (err.status === 403) {
          state.spotify.detail.needsReauth = true;
          state.spotify.detail.error = "Spotify did not allow reading tracks for this " + item.type + ".";
        } else {
          state.spotify.detail.error = err.message;
        }
        handleSpotifyAccountError(err);
        renderSpotify();
      });
  }

  function markLibraryCachesStale() {
    state.spotify.playlistsLoaded = false;
    state.spotify.tracksLoaded = false;
    state.spotify.albumsLoaded = false;
  }

  function reloadActiveLibraryTab() {
    if (state.spotify.tab === "playlists") {
      return loadSpotifyPlaylists(true);
    }
    if (state.spotify.tab === "tracks") {
      return loadSpotifyTracks(true);
    }
    if (state.spotify.tab === "albums") {
      return loadSpotifyAlbums(true);
    }
    return Promise.resolve();
  }

  function checkSpotifyLibraryContains(items) {
    var uris = (items || [])
      .map(function (it) { return it && it.uri; })
      .filter(function (u) { return !!u; })
      .slice(0, 40);
    if (uris.length === 0) return;
    var epoch = state.spotify.accountEpoch;
    spotifyAPI("/api/spotify/library/contains?uris=" + encodeURIComponent(uris.join(",")), "GET")
      .then(function (data) {
        if (epoch !== state.spotify.accountEpoch) return;
        var saved = (data && data.saved) || {};
        Object.keys(saved).forEach(function (k) {
          state.spotify.savedMap[k] = !!saved[k];
        });
        renderSpotify();
      })
      .catch(function () {
        // Ignore best-effort contains failures.
      });
  }

  function saveSpotifyToLibrary(uris, btn, label) {
    var epoch = state.spotify.accountEpoch;
    if (btn) setButtonBusy(btn, true);
    return spotifyAPI("/api/spotify/library", "PUT", { uris: uris })
      .then(function (data) {
        if (epoch !== state.spotify.accountEpoch) return false;
        var savedURIs = Array.isArray(data.uris) ? data.uris : uris;
        savedURIs.forEach(function (u) {
          state.spotify.savedMap[u] = true;
        });
        markLibraryCachesStale();
        showSpotifyToast("Saved " + (label || "item") + " to your Spotify library.", "ok");
        if (!state.spotify.detail && (state.spotify.tab === "playlists" || state.spotify.tab === "tracks" || state.spotify.tab === "albums")) {
          reloadActiveLibraryTab();
        } else {
          renderSpotify();
        }
        renderNowPlaying();
        return true;
      })
      .catch(function (err) {
        if (epoch !== state.spotify.accountEpoch) return false;
        if (err.status === 403) {
          showSpotifyToast("Spotify library access requires reconnecting on the System page.", "err");
        } else {
          showSpotifyToast("Could not save to library: " + err.message, "err");
        }
        handleSpotifyAccountError(err);
        return false;
      })
      .finally(function () {
        if (btn) setButtonBusy(btn, false);
      });
  }

  function removeSpotifyFromLibrary(uris, btn, label) {
    var epoch = state.spotify.accountEpoch;
    if (btn) setButtonBusy(btn, true);
    return spotifyAPI("/api/spotify/library", "DELETE", { uris: uris })
      .then(function (data) {
        if (epoch !== state.spotify.accountEpoch) return false;
        var removedURIs = Array.isArray(data.uris) ? data.uris : uris;
        var removedLookup = {};
        removedURIs.forEach(function (u) {
          state.spotify.savedMap[u] = false;
          removedLookup[u] = true;
        });
        state.spotify.playlists = state.spotify.playlists.filter(function (it) { return !removedLookup[it.uri]; });
        state.spotify.tracks = state.spotify.tracks.filter(function (it) { return !removedLookup[it.uri]; });
        state.spotify.albums = state.spotify.albums.filter(function (it) { return !removedLookup[it.uri]; });
        markLibraryCachesStale();
        showSpotifyToast("Removed " + (label || "item") + " from your Spotify library.", "ok");
        renderSpotify();
        renderNowPlaying();
        return true;
      })
      .catch(function (err) {
        if (epoch !== state.spotify.accountEpoch) return false;
        if (err.status === 403) {
          showSpotifyToast("Spotify library access requires reconnecting on the System page.", "err");
        } else {
          showSpotifyToast("Could not remove from library: " + err.message, "err");
        }
        handleSpotifyAccountError(err);
        return false;
      })
      .finally(function () {
        if (btn) setButtonBusy(btn, false);
      });
  }

  function runSpotifySearch(query, type) {
    var q = (query || "").trim();
    if (!q) {
      showSpotifyToast("Enter a search term first.", "err");
      return;
    }
    var epoch = state.spotify.accountEpoch;
    state.spotify.searchQuery = q;
    state.spotify.searchType = type || "all";
    state.spotify.searching = true;
    state.spotify.searchPerformed = true;
    renderSpotify();
    var url = "/api/spotify/search?q=" + encodeURIComponent(q) + "&type=" + encodeURIComponent(state.spotify.searchType);
    spotifyAPI(url, "GET")
      .then(function (data) {
        if (epoch !== state.spotify.accountEpoch) return;
        state.spotify.searchResults = Array.isArray(data.items) ? data.items : [];
        checkSpotifyLibraryContains(state.spotify.searchResults);
      })
      .catch(function (err) {
        if (epoch !== state.spotify.accountEpoch) return;
        showSpotifyToast("Spotify search failed: " + err.message, "err");
        handleSpotifyAccountError(err);
      })
      .finally(function () {
        if (epoch !== state.spotify.accountEpoch) return;
        state.spotify.searching = false;
        renderSpotify();
      });
  }

  function recordLocalRecentInState(item) {
    if (!item || (item.type !== "playlist" && item.type !== "album") || !item.uri || !item.name) {
      return;
    }
    var copy = {
      id: item.id || "",
      type: item.type,
      uri: item.uri,
      name: item.name,
      subtitle: item.subtitle || "",
      image_url: item.image_url || "",
      track_count: item.track_count || 0,
      played_at: new Date().toISOString()
    };
    var next = [copy];
    var existing = Array.isArray(state.spotify.recent) ? state.spotify.recent : [];
    for (var i = 0; i < existing.length && next.length < 20; i++) {
      if (existing[i] && existing[i].uri !== copy.uri) {
        next.push(existing[i]);
      }
    }
    state.spotify.recent = next;
  }

  function triggerPlaySpotify(item, mode, btn, contextURI) {
    var targetId = state.selectedSpeakerId;
    if (!targetId) {
      showSpotifyToast("Select a Sonos speaker or group first.", "err");
      return;
    }
    var epoch = state.spotify.accountEpoch;
    setButtonBusy(btn, true);
    spotifyAPI("/api/spotify/play", "POST", {
      account_id: state.spotify.selectedAccountId,
      speaker_id: targetId,
      uri: item.uri,
      context_uri: contextURI || "",
      title: item.name,
      subtitle: item.subtitle || "",
      image_url: item.image_url || "",
      track_count: item.track_count || 0,
      duration_ms: item.duration_ms || 0,
      mode: mode
    }).then(function (data) {
      var targetName = getGroupNameByCoordId(targetId);
      if (mode === "queue" || mode === "queue-shuffle") {
        var count = (data && data.count) || 0;
        if (mode === "queue-shuffle") {
          showSpotifyToast(
            count > 0
              ? ("Added " + count + " shuffled track" + (count === 1 ? "" : "s") + " from \"" + item.name + "\" to queue on " + targetName + ".")
              : ("Shuffled \"" + item.name + "\" into queue on " + targetName + "."),
            "ok"
          );
        } else {
          showSpotifyToast("Queued \"" + item.name + "\" on " + targetName + ".", "ok");
        }
        setTimeout(function () {
          if (state.queueOpen) {
            loadSonosQueue();
          }
        }, 350);
      } else {
        if (epoch === state.spotify.accountEpoch && (item.type === "playlist" || item.type === "album")) {
          recordLocalRecentInState(item);
          state.spotify.recentLoaded = false;
          if (state.spotify.tab === "home" && !state.spotify.detail) {
            renderSpotify();
            loadSpotifyRecent(false);
          }
        }
        if (mode === "shuffle") {
          showSpotifyToast("Shuffling \"" + item.name + "\" on " + targetName + ".", "ok");
        } else {
          showSpotifyToast("Playing \"" + item.name + "\" on " + targetName + ".", "ok");
        }
        setTimeout(function () {
          loadState(false);
          if (state.queueOpen) {
            loadSonosQueue();
          }
        }, 650);
      }
    }).catch(function (err) {
      showSpotifyToast("Sonos Spotify playback failed: " + err.message, "err");
      handleSpotifyAccountError(err);
    }).finally(function () {
      setButtonBusy(btn, false);
      btn.disabled = !state.selectedSpeakerId;
    });
  }

  function triggerPlayLikedSongs(mode, btn) {
    var targetId = state.selectedSpeakerId;
    if (!targetId) {
      showSpotifyToast("Select a Sonos speaker or group first.", "err");
      return;
    }
    var epoch = state.spotify.accountEpoch;
    state.spotify.playingLiked = true;
    setButtonBusy(btn, true);
    spotifyAPI("/api/spotify/play-liked", "POST", {
      account_id: state.spotify.selectedAccountId,
      speaker_id: targetId,
      mode: mode,
      shuffle: mode === "shuffle" || mode === "queue-shuffle"
    }).then(function (data) {
      var targetName = getGroupNameByCoordId(targetId);
      var count = (data && data.count) || 0;
      if (mode === "queue-shuffle") {
        showSpotifyToast("Added " + (count > 0 ? (count + " shuffled ") : "") + "liked song(s) to queue on " + targetName + ".", "ok");
      } else if (mode === "queue") {
        showSpotifyToast("Queued " + (count > 0 ? (count + " ") : "") + "liked song(s) on " + targetName + ".", "ok");
      } else {
        var verb = mode === "shuffle" ? "Shuffling " : "Playing ";
        showSpotifyToast(verb + (count > 0 ? (count + " ") : "") + "liked song(s) on " + targetName + ".", "ok");
      }
      setTimeout(function () {
        loadState(false);
        if (state.queueOpen) {
          loadSonosQueue();
        }
      }, 650);
    }).catch(function (err) {
      showSpotifyToast("Could not play liked songs: " + err.message, "err");
      handleSpotifyAccountError(err);
    }).finally(function () {
      if (epoch === state.spotify.accountEpoch) {
        state.spotify.playingLiked = false;
      }
      setButtonBusy(btn, false);
      updateSpotifySpeakerAvailability();
    });
  }

  function spotifyTypeLabel(t) {
    switch (t) {
      case "playlist": return "Playlist";
      case "album": return "Album";
      case "track": return "Track";
      default: return "Spotify";
    }
  }

  function formatDuration(ms) {
    if (!ms || ms <= 0) return "";
    var totalSec = Math.floor(ms / 1000);
    var mins = Math.floor(totalSec / 60);
    var secs = totalSec % 60;
    return mins + ":" + (secs < 10 ? "0" : "") + secs;
  }

  function renderSpotifyItemRow(item, opts) {
    var mode = (opts && opts.mode) || "library";
    var indexNum = opts && opts.index;
    var contextURI = (opts && opts.contextURI) || "";
    var row = document.createElement("div");
    row.className = "station-row spotify-row";

    var main = document.createElement("div");
    var isContainer = (item.type === "playlist" || item.type === "album") && !!item.id && mode !== "detail-header";
    main.className = "station-main" + (isContainer ? " clickable" : "");

    if (isContainer) {
      main.setAttribute("role", "button");
      main.setAttribute("tabindex", "0");
      main.title = "View tracks in " + (item.name || item.type);
      main.addEventListener("click", function () {
        openDetail(item);
      });
      main.addEventListener("keydown", function (e) {
        if (e.key === "Enter" || e.key === " ") {
          e.preventDefault();
          openDetail(item);
        }
      });
    }

    if (typeof indexNum === "number") {
      var idxEl = document.createElement("span");
      idxEl.className = "track-index";
      idxEl.textContent = String(indexNum);
      main.appendChild(idxEl);
    }

    main.appendChild(createArtElement(item.image_url, "station-art"));

    var meta = document.createElement("div");
    meta.className = "station-meta";

    var title = document.createElement("div");
    title.className = "station-title";
    title.textContent = item.name || item.uri;
    meta.appendChild(title);

    var sub = document.createElement("div");
    sub.className = "station-sub";

    var typePill = document.createElement("span");
    typePill.className = "pill spotify";
    typePill.textContent = spotifyTypeLabel(item.type);
    sub.appendChild(typePill);

    if (item.subtitle) {
      var desc = document.createElement("span");
      desc.className = "station-desc";
      desc.textContent = item.subtitle;
      sub.appendChild(desc);
    }

    if (isContainer) {
      var viewHint = document.createElement("span");
      viewHint.className = "view-cue";
      viewHint.textContent = "Tracks \u203a";
      sub.appendChild(viewHint);
    }

    meta.appendChild(sub);
    main.appendChild(meta);
    row.appendChild(main);

    var actions = document.createElement("div");
    actions.className = "spotify-item-actions";

    if (item.duration_ms > 0) {
      var dur = document.createElement("span");
      dur.className = "track-duration";
      dur.textContent = formatDuration(item.duration_ms);
      actions.appendChild(dur);
    }

    var itemName = item.name || "item";

    if (mode === "library") {
      var removeBtn = createIconButton({
        icon: "trash",
        className: "btn-sm btn-icon-danger",
        label: "Remove " + itemName + " from library",
        title: "Remove from library"
      });
      removeBtn.addEventListener("click", function () {
        removeSpotifyFromLibrary([item.uri], removeBtn, item.name ? "\"" + item.name + "\"" : "item");
      });
      actions.appendChild(removeBtn);
    } else if (mode === "search" || mode === "home" || mode === "track") {
      var isSaved = !!state.spotify.savedMap[item.uri];
      var libBtn = createIconButton({
        icon: isSaved ? "library-saved" : "library-add",
        className: "btn-sm" + (isSaved ? " btn-saved" : ""),
        label: (isSaved ? "Remove " : "Save ") + itemName + (isSaved ? " from library" : " to library"),
        title: isSaved ? "In library (click to remove)" : "Add to library",
        pressed: isSaved
      });
      libBtn.addEventListener("click", function () {
        var label = item.name ? "\"" + item.name + "\"" : "item";
        if (state.spotify.savedMap[item.uri]) {
          removeSpotifyFromLibrary([item.uri], libBtn, label);
        } else {
          saveSpotifyToLibrary([item.uri], libBtn, label);
        }
      });
      actions.appendChild(libBtn);
    }

    var queueBtn = createIconButton({
      icon: "queue",
      className: "btn-sm",
      label: "Add " + itemName + " to queue",
      title: "Add to queue",
      disabled: !state.selectedSpeakerId
    });
    queueBtn.setAttribute("data-spotify-play-btn", "1");
    queueBtn.addEventListener("click", function () {
      triggerPlaySpotify(item, "queue", queueBtn, "");
    });
    actions.appendChild(queueBtn);

    if (item.type === "playlist" || item.type === "album") {
      var queueShuffleBtn = createIconButton({
        icon: "queue-shuffle",
        className: "btn-sm",
        label: "Shuffle " + itemName + " into queue",
        title: "Shuffle into queue",
        disabled: !state.selectedSpeakerId
      });
      queueShuffleBtn.setAttribute("data-spotify-play-btn", "1");
      queueShuffleBtn.addEventListener("click", function () {
        triggerPlaySpotify(item, "queue-shuffle", queueShuffleBtn, "");
      });
      actions.appendChild(queueShuffleBtn);

      var shuffleBtn = createIconButton({
        icon: "shuffle",
        className: "btn-sm",
        label: "Shuffle " + itemName,
        title: "Shuffle",
        disabled: !state.selectedSpeakerId
      });
      shuffleBtn.setAttribute("data-spotify-play-btn", "1");
      shuffleBtn.addEventListener("click", function () {
        triggerPlaySpotify(item, "shuffle", shuffleBtn, "");
      });
      actions.appendChild(shuffleBtn);
    }

    var playBtn = createIconButton({
      icon: "play",
      className: "btn-primary",
      label: "Play " + itemName,
      title: "Play",
      disabled: !state.selectedSpeakerId
    });
    playBtn.setAttribute("data-spotify-play-btn", "1");
    playBtn.addEventListener("click", function () {
      triggerPlaySpotify(item, "play", playBtn, contextURI);
    });
    actions.appendChild(playBtn);

    row.appendChild(actions);
    return row;
  }

  function renderReconnectBox(message) {
    var box = document.createElement("div");
    box.className = "empty-state";
    var p = document.createElement("p");
    p.textContent = message;
    box.appendChild(p);
    var link = document.createElement("a");
    link.href = "/system";
    link.className = "btn btn-primary";
    link.textContent = "Reconnect in System";
    box.appendChild(link);
    return box;
  }

  function renderSpotify() {
    var container = els.spotifyContent;
    if (!container) return;
    container.textContent = "";

    var st = state.spotify.status;
    if (!st) {
      els.spotifyStatusPill.textContent = "Checking\u2026";
      els.spotifyStatusPill.className = "pill muted";
      var loadingBox = document.createElement("div");
      loadingBox.className = "empty-state";
      var lp = document.createElement("p");
      lp.textContent = "Loading Spotify status\u2026";
      loadingBox.appendChild(lp);
      container.appendChild(loadingBox);
      return;
    }

    if (!st.configured) {
      els.spotifyStatusPill.textContent = "Not Configured";
      els.spotifyStatusPill.className = "pill muted";

      var unconf = document.createElement("div");
      unconf.className = "empty-state";

      var p1 = document.createElement("p");
      p1.appendChild(document.createTextNode("Set "));
      var c1 = document.createElement("code");
      c1.textContent = "SPOTIFY_CLIENT_ID";
      p1.appendChild(c1);
      p1.appendChild(document.createTextNode(" (and optional "));
      var c2 = document.createElement("code");
      c2.textContent = "SPOTIFY_CLIENT_SECRET";
      p1.appendChild(c2);
      p1.appendChild(document.createTextNode(") in your environment or "));
      var c3 = document.createElement("code");
      c3.textContent = "/opt/homeautomation/.env";
      p1.appendChild(c3);
      p1.appendChild(document.createTextNode("."));
      unconf.appendChild(p1);

      var acctLink = document.createElement("a");
      acctLink.href = "/system";
      acctLink.className = "btn";
      acctLink.textContent = "Open System Settings";
      unconf.appendChild(acctLink);

      container.appendChild(unconf);
      return;
    }

    if (!st.connected) {
      els.spotifyStatusPill.textContent = "Disconnected";
      els.spotifyStatusPill.className = "pill paused";

      var box = document.createElement("div");
      box.className = "empty-state";

      var intro = document.createElement("p");
      intro.textContent = "Spotify is not connected yet. Connect your Spotify Premium account on the System page to search music, browse playlists and recently played, and play on Sonos.";
      box.appendChild(intro);

      var connectLink = document.createElement("a");
      connectLink.href = "/system";
      connectLink.className = "btn btn-primary";
      connectLink.textContent = "Connect Spotify in System";
      box.appendChild(connectLink);

      container.appendChild(box);
      return;
    }

    // Connected view
    els.spotifyStatusPill.textContent = st.user_name ? ("Connected \u00b7 " + st.user_name) : "Connected";
    els.spotifyStatusPill.className = "pill spotify";

    var toolbar = document.createElement("div");
    toolbar.className = "stations-toolbar";

    var tabs = document.createElement("div");
    tabs.className = "stations-controls spotify-tabs";

    [
      ["home", "Home"],
      ["playlists", "Playlists"],
      ["tracks", "Liked Songs"],
      ["albums", "Saved Albums"]
    ].forEach(function (pair) {
      var tabBtn = document.createElement("button");
      tabBtn.type = "button";
      tabBtn.className = "btn-pill" + (!state.spotify.detail && state.spotify.tab === pair[0] ? " active" : "");
      tabBtn.textContent = pair[1];
      tabBtn.addEventListener("click", function () {
        state.spotify.detail = null;
        state.spotify.tab = pair[0];
        if (pair[0] === "home") {
          if (!state.spotify.recentLoaded && !state.spotify.recentNeedsReauth) {
            loadSpotifyRecent(false);
          }
          renderSpotify();
        } else if (pair[0] === "playlists" && !state.spotify.playlistsLoaded) {
          loadSpotifyPlaylists(false);
        } else if (pair[0] === "tracks" && !state.spotify.tracksLoaded && !state.spotify.tracksNeedsReauth) {
          loadSpotifyTracks(false);
        } else if (pair[0] === "albums" && !state.spotify.albumsLoaded && !state.spotify.albumsNeedsReauth) {
          loadSpotifyAlbums(false);
        } else {
          renderSpotify();
        }
      });
      tabs.appendChild(tabBtn);
    });
    toolbar.appendChild(tabs);

    var rightCtrl = document.createElement("div");
    rightCtrl.className = "stations-controls spotify-toolbar-actions";

    var listContainer = document.createElement("div");
    listContainer.className = "stations-list";

    var isLibraryTab = !state.spotify.detail && (state.spotify.tab === "playlists" || state.spotify.tab === "tracks" || state.spotify.tab === "albums");
    if (isLibraryTab) {
      if (state.spotify.tab === "tracks") {
        var likedDisabled = !state.selectedSpeakerId || state.spotify.playingLiked || state.spotify.tracks.length === 0;
        var shuffleLikedBtn = createIconButton({
          icon: "shuffle",
          className: "btn-primary",
          label: "Shuffle all liked songs",
          title: "Shuffle all liked songs",
          disabled: likedDisabled
        });
        shuffleLikedBtn.setAttribute("data-spotify-liked-btn", "1");
        shuffleLikedBtn.addEventListener("click", function () {
          triggerPlayLikedSongs("shuffle", shuffleLikedBtn);
        });

        var queueShuffleLikedBtn = createIconButton({
          icon: "queue-shuffle",
          label: "Shuffle liked songs into queue",
          title: "Shuffle liked songs into queue",
          disabled: likedDisabled
        });
        queueShuffleLikedBtn.setAttribute("data-spotify-liked-btn", "1");
        queueShuffleLikedBtn.addEventListener("click", function () {
          triggerPlayLikedSongs("queue-shuffle", queueShuffleLikedBtn);
        });

        var playLikedBtn = createIconButton({
          icon: "play",
          label: "Play all liked songs",
          title: "Play all liked songs",
          disabled: likedDisabled
        });
        playLikedBtn.setAttribute("data-spotify-liked-btn", "1");
        playLikedBtn.addEventListener("click", function () {
          triggerPlayLikedSongs("play", playLikedBtn);
        });

        rightCtrl.appendChild(shuffleLikedBtn);
        rightCtrl.appendChild(queueShuffleLikedBtn);
        rightCtrl.appendChild(playLikedBtn);
      }

      var filterInput = document.createElement("input");
      filterInput.type = "search";
      filterInput.placeholder = state.spotify.tab === "playlists"
        ? "Filter playlists\u2026"
        : (state.spotify.tab === "tracks" ? "Filter liked songs\u2026" : "Filter saved albums\u2026");
      filterInput.setAttribute("aria-label", "Filter Spotify library");
      filterInput.value = state.spotify.tab === "playlists" ? state.spotify.playlistFilter : state.spotify.libraryFilter;
      filterInput.addEventListener("input", function () {
        if (state.spotify.tab === "playlists") {
          state.spotify.playlistFilter = filterInput.value;
        } else {
          state.spotify.libraryFilter = filterInput.value;
        }
        renderSpotifyActiveTabBody(listContainer);
      });

      var isLibLoading = state.spotify.loadingPlaylists || state.spotify.loadingTracks || state.spotify.loadingAlbums;
      var refreshBtn = createIconButton({
        icon: "refresh",
        className: isLibLoading ? "is-spinning" : "",
        label: "Refresh Spotify library",
        title: "Refresh",
        disabled: isLibLoading
      });
      refreshBtn.addEventListener("click", function () {
        reloadActiveLibraryTab();
      });

      rightCtrl.appendChild(filterInput);
      rightCtrl.appendChild(refreshBtn);
    }

    var addToggleBtn = document.createElement("button");
    addToggleBtn.type = "button";
    addToggleBtn.className = state.spotify.showAddLink ? "btn-primary" : "";
    addToggleBtn.textContent = state.spotify.showAddLink ? "Close Add Link" : "+ Add Link";
    addToggleBtn.addEventListener("click", function () {
      state.spotify.showAddLink = !state.spotify.showAddLink;
      renderSpotify();
    });
    rightCtrl.appendChild(addToggleBtn);
    toolbar.appendChild(rightCtrl);

    container.appendChild(toolbar);

    if (state.spotify.showAddLink) {
      var addForm = document.createElement("form");
      addForm.className = "spotify-add-bar";

      var addInput = document.createElement("input");
      addInput.type = "text";
      addInput.placeholder = "Paste Spotify URL or URI (track, album, playlist, artist\u2026)";
      addInput.setAttribute("aria-label", "Spotify URL or URI to add to library");
      addInput.value = state.spotify.addLinkInput;
      addInput.addEventListener("input", function () {
        state.spotify.addLinkInput = addInput.value;
      });

      var addSubmit = document.createElement("button");
      addSubmit.type = "submit";
      addSubmit.className = "btn-primary";
      addSubmit.textContent = state.spotify.addingLink ? "Saving\u2026" : "Add to Library";
      addSubmit.disabled = state.spotify.addingLink;

      addForm.addEventListener("submit", function (e) {
        e.preventDefault();
        var raw = (addInput.value || "").trim();
        if (!raw) {
          showSpotifyToast("Paste a Spotify URL or URI first.", "err");
          return;
        }
        state.spotify.addingLink = true;
        addSubmit.disabled = true;
        saveSpotifyToLibrary([raw], addSubmit, "link").then(function (ok) {
          if (ok) {
            state.spotify.addLinkInput = "";
            state.spotify.showAddLink = false;
          }
        }).finally(function () {
          state.spotify.addingLink = false;
          renderSpotify();
        });
      });

      addForm.appendChild(addInput);
      addForm.appendChild(addSubmit);
      container.appendChild(addForm);
    }

    if (state.spotify.detail) {
      renderDetailView(container);
      return;
    }

    if (state.spotify.tab === "home") {
      renderSpotifyHomeTab(container);
      return;
    }

    renderSpotifyActiveTabBody(listContainer);
    container.appendChild(listContainer);
  }

  function renderSpotifyHomeTab(container) {
    // Search Section (top)
    var searchSection = document.createElement("div");
    searchSection.className = "spotify-home-section";

    var searchHead = document.createElement("div");
    searchHead.className = "spotify-section-head";
    var searchTitle = document.createElement("h3");
    searchTitle.textContent = "Search";
    searchHead.appendChild(searchTitle);

    if (state.spotify.searchPerformed || state.spotify.searchQuery.trim()) {
      var clearBtn = document.createElement("button");
      clearBtn.type = "button";
      clearBtn.className = "btn-sm";
      clearBtn.textContent = "Clear";
      clearBtn.addEventListener("click", function () {
        state.spotify.searchQuery = "";
        state.spotify.searchResults = [];
        state.spotify.searchPerformed = false;
        renderSpotify();
      });
      searchHead.appendChild(clearBtn);
    }
    searchSection.appendChild(searchHead);

    var searchForm = document.createElement("form");
    searchForm.className = "spotify-search-form";

    var searchInput = document.createElement("input");
    searchInput.type = "search";
    searchInput.placeholder = "Search playlists, albums, or tracks\u2026";
    searchInput.setAttribute("aria-label", "Search Spotify");
    searchInput.value = state.spotify.searchQuery;
    searchInput.addEventListener("input", function () {
      state.spotify.searchQuery = searchInput.value;
    });
    searchInput.addEventListener("search", function () {
      if (!searchInput.value.trim() && state.spotify.searchPerformed) {
        state.spotify.searchQuery = "";
        state.spotify.searchResults = [];
        state.spotify.searchPerformed = false;
        renderSpotify();
      }
    });

    var searchBtn = createIconButton({
      type: "submit",
      icon: state.spotify.searching ? "spinner" : "search",
      iconClass: state.spotify.searching ? "icon-spin" : "",
      className: "btn-primary",
      label: state.spotify.searching ? "Searching Spotify" : "Search Spotify",
      title: "Search",
      disabled: state.spotify.searching
    });

    searchForm.addEventListener("submit", function (e) {
      e.preventDefault();
      runSpotifySearch(searchInput.value, state.spotify.searchType);
    });

    searchForm.appendChild(searchInput);
    searchForm.appendChild(searchBtn);
    searchSection.appendChild(searchForm);

    var typeBar = document.createElement("div");
    typeBar.className = "stations-controls spotify-tabs spotify-search-types";
    [["all", "All"], ["playlist", "Playlists"], ["album", "Albums"], ["track", "Tracks"]].forEach(function (pair) {
      var tb = document.createElement("button");
      tb.type = "button";
      tb.className = "btn-pill" + (state.spotify.searchType === pair[0] ? " active" : "");
      tb.textContent = pair[1];
      tb.addEventListener("click", function () {
        state.spotify.searchType = pair[0];
        if (state.spotify.searchQuery.trim() && state.spotify.searchPerformed) {
          runSpotifySearch(state.spotify.searchQuery, pair[0]);
        } else {
          renderSpotify();
        }
      });
      typeBar.appendChild(tb);
    });
    searchSection.appendChild(typeBar);

    if (state.spotify.searching || state.spotify.searchPerformed) {
      var searchResultsList = document.createElement("div");
      searchResultsList.className = "stations-list";
      renderSpotifySearchBody(searchResultsList);
      searchSection.appendChild(searchResultsList);
    }

    container.appendChild(searchSection);

    // Recently Played Section
    var recentSection = document.createElement("div");
    recentSection.className = "spotify-home-section";

    var recentHead = document.createElement("div");
    recentHead.className = "spotify-section-head";
    var recentTitle = document.createElement("h3");
    recentTitle.textContent = "Recently Played";
    recentHead.appendChild(recentTitle);

    var recentRefresh = createIconButton({
      icon: "refresh",
      className: "btn-sm" + (state.spotify.loadingRecent ? " is-spinning" : ""),
      label: "Refresh recently played",
      title: "Refresh",
      disabled: state.spotify.loadingRecent
    });
    recentRefresh.addEventListener("click", function () {
      loadSpotifyRecent(true);
    });
    recentHead.appendChild(recentRefresh);
    recentSection.appendChild(recentHead);

    var recentList = document.createElement("div");
    recentList.className = "stations-list";
    if (state.spotify.loadingRecent && state.spotify.recent.length === 0) {
      var rl = document.createElement("div");
      rl.className = "empty-state";
      var rlp = document.createElement("p");
      rlp.textContent = "Loading recently played playlists & albums\u2026";
      rl.appendChild(rlp);
      recentList.appendChild(rl);
    } else if (state.spotify.recentNeedsReauth) {
      recentList.appendChild(renderReconnectBox("Reconnect your Spotify account on the System page to grant permission for Recently Played."));
    } else if (state.spotify.recentError && state.spotify.recent.length === 0) {
      var re = document.createElement("div");
      re.className = "empty-state";
      var rep = document.createElement("p");
      rep.textContent = state.spotify.recentError;
      re.appendChild(rep);
      recentList.appendChild(re);
    } else if (state.spotify.recent.length === 0) {
      var rem = document.createElement("div");
      rem.className = "empty-state";
      var remp = document.createElement("p");
      remp.textContent = "No recently played playlists or albums found yet.";
      rem.appendChild(remp);
      recentList.appendChild(rem);
    } else {
      state.spotify.recent.forEach(function (item) {
        recentList.appendChild(renderSpotifyItemRow(item, { mode: "home" }));
      });
    }
    recentSection.appendChild(recentList);
    container.appendChild(recentSection);
  }

  function renderDetailView(container) {
    var detail = state.spotify.detail;
    var item = detail.item;

    var navBar = document.createElement("div");
    navBar.className = "detail-nav";

    var backBtn = document.createElement("button");
    backBtn.type = "button";
    backBtn.className = "btn-sm btn-with-icon";
    backBtn.appendChild(createIcon("arrow-left"));
    backBtn.appendChild(document.createTextNode("Back"));
    backBtn.addEventListener("click", function () {
      state.spotify.detail = null;
      if (state.spotify.tab === "home" && !state.spotify.recentLoaded && !state.spotify.recentNeedsReauth) {
        loadSpotifyRecent(false);
      }
      renderSpotify();
    });
    navBar.appendChild(backBtn);
    container.appendChild(navBar);

    var header = document.createElement("div");
    header.className = "detail-header";
    header.appendChild(createArtElement(item.image_url, "detail-art"));

    var meta = document.createElement("div");
    meta.className = "detail-meta";

    var pillRow = document.createElement("div");
    pillRow.className = "station-sub";
    var pill = document.createElement("span");
    pill.className = "pill spotify";
    pill.textContent = spotifyTypeLabel(item.type);
    pillRow.appendChild(pill);
    meta.appendChild(pillRow);

    var title = document.createElement("h3");
    title.className = "detail-title";
    title.textContent = item.name || item.uri;
    meta.appendChild(title);

    if (item.subtitle) {
      var sub = document.createElement("div");
      sub.className = "detail-subtitle";
      sub.textContent = item.subtitle;
      meta.appendChild(sub);
    }

    var actions = document.createElement("div");
    actions.className = "spotify-item-actions";

    var itemLabel = item.name || item.type;

    var playBtn = createIconButton({
      icon: "play",
      className: "btn-primary",
      label: "Play " + itemLabel,
      title: "Play",
      disabled: !state.selectedSpeakerId
    });
    playBtn.setAttribute("data-spotify-play-btn", "1");
    playBtn.addEventListener("click", function () {
      triggerPlaySpotify(item, "play", playBtn);
    });

    var shuffleBtn = createIconButton({
      icon: "shuffle",
      label: "Shuffle " + itemLabel,
      title: "Shuffle",
      disabled: !state.selectedSpeakerId
    });
    shuffleBtn.setAttribute("data-spotify-play-btn", "1");
    shuffleBtn.addEventListener("click", function () {
      triggerPlaySpotify(item, "shuffle", shuffleBtn);
    });

    var queueBtn = createIconButton({
      icon: "queue",
      label: "Add " + itemLabel + " to queue",
      title: "Add to queue",
      disabled: !state.selectedSpeakerId
    });
    queueBtn.setAttribute("data-spotify-play-btn", "1");
    queueBtn.addEventListener("click", function () {
      triggerPlaySpotify(item, "queue", queueBtn);
    });

    var queueShuffleBtn = createIconButton({
      icon: "queue-shuffle",
      label: "Shuffle " + itemLabel + " into queue",
      title: "Shuffle into queue",
      disabled: !state.selectedSpeakerId
    });
    queueShuffleBtn.setAttribute("data-spotify-play-btn", "1");
    queueShuffleBtn.addEventListener("click", function () {
      triggerPlaySpotify(item, "queue-shuffle", queueShuffleBtn);
    });

    var isSaved = !!state.spotify.savedMap[item.uri];
    var libBtn = createIconButton({
      icon: isSaved ? "library-saved" : "library-add",
      className: isSaved ? "btn-saved" : "",
      label: (isSaved ? "Remove " : "Save ") + itemLabel + (isSaved ? " from library" : " to library"),
      title: isSaved ? "In library (click to remove)" : "Add to library",
      pressed: isSaved
    });
    libBtn.addEventListener("click", function () {
      var label = item.name ? "\"" + item.name + "\"" : item.type;
      if (state.spotify.savedMap[item.uri]) {
        removeSpotifyFromLibrary([item.uri], libBtn, label);
      } else {
        saveSpotifyToLibrary([item.uri], libBtn, label);
      }
    });

    actions.appendChild(playBtn);
    actions.appendChild(shuffleBtn);
    actions.appendChild(queueBtn);
    actions.appendChild(queueShuffleBtn);
    actions.appendChild(libBtn);
    header.appendChild(meta);
    header.appendChild(actions);
    container.appendChild(header);

    var trackListContainer = document.createElement("div");
    trackListContainer.className = "stations-list";

    if (!detail.loading && !detail.error && detail.tracks.length > 0) {
      var filterRow = document.createElement("div");
      filterRow.className = "stations-toolbar";

      var countLabel = document.createElement("span");
      countLabel.className = "detail-subtitle";
      countLabel.textContent = detail.tracks.length + " track" + (detail.tracks.length === 1 ? "" : "s") + " loaded";
      filterRow.appendChild(countLabel);

      var filterInput = document.createElement("input");
      filterInput.type = "search";
      filterInput.placeholder = "Filter tracks\u2026";
      filterInput.setAttribute("aria-label", "Filter tracks in " + (item.name || item.type));
      filterInput.value = detail.filter || "";
      filterInput.addEventListener("input", function () {
        detail.filter = filterInput.value;
        renderDetailTrackList(trackListContainer, detail);
      });
      filterRow.appendChild(filterInput);
      container.appendChild(filterRow);
    }

    renderDetailTrackList(trackListContainer, detail);
    container.appendChild(trackListContainer);
  }

  function renderDetailTrackList(listContainer, detail) {
    listContainer.textContent = "";
    if (detail.loading) {
      var loading = document.createElement("div");
      loading.className = "empty-state";
      var lp = document.createElement("p");
      lp.textContent = "Loading tracks\u2026";
      loading.appendChild(lp);
      listContainer.appendChild(loading);
      return;
    }

    if (detail.error) {
      var errBox = document.createElement("div");
      errBox.className = "empty-state";
      var ep = document.createElement("p");
      ep.textContent = detail.error + " You can still Play, Shuffle, or Queue this " + detail.item.type + " above.";
      errBox.appendChild(ep);
      listContainer.appendChild(errBox);
      return;
    }

    if (detail.tracks.length === 0) {
      var empty = document.createElement("div");
      empty.className = "empty-state";
      var emp = document.createElement("p");
      emp.textContent = "No playable Spotify tracks found in this " + detail.item.type + ".";
      empty.appendChild(emp);
      listContainer.appendChild(empty);
      return;
    }

    var q = (detail.filter || "").trim().toLowerCase();
    var filtered = [];
    detail.tracks.forEach(function (tr, idx) {
      if (!q) {
        filtered.push({ item: tr, num: idx + 1 });
        return;
      }
      var hay = ((tr.name || "") + " " + (tr.subtitle || "")).toLowerCase();
      if (hay.indexOf(q) !== -1) {
        filtered.push({ item: tr, num: idx + 1 });
      }
    });

    if (filtered.length === 0) {
      var noMatch = document.createElement("div");
      noMatch.className = "empty-state";
      var nmp = document.createElement("p");
      nmp.textContent = "No tracks match the filter.";
      noMatch.appendChild(nmp);
      listContainer.appendChild(noMatch);
      return;
    }

    filtered.forEach(function (entry) {
      listContainer.appendChild(renderSpotifyItemRow(entry.item, {
        mode: "track",
        index: entry.num,
        contextURI: detail.item.uri
      }));
    });
  }

  function renderSpotifyActiveTabBody(listContainer) {
    if (state.spotify.tab === "playlists") {
      renderSpotifyLibraryList(listContainer, {
        items: state.spotify.playlists,
        loading: state.spotify.loadingPlaylists,
        filter: state.spotify.playlistFilter,
        needsReauth: false,
        error: "",
        loadingText: "Loading your Spotify playlists\u2026",
        emptyText: "No Spotify playlists found on this account.",
        emptyFilterText: "No playlists match the filter."
      });
      return;
    }
    if (state.spotify.tab === "tracks") {
      renderSpotifyLibraryList(listContainer, {
        items: state.spotify.tracks,
        loading: state.spotify.loadingTracks,
        filter: state.spotify.libraryFilter,
        needsReauth: state.spotify.tracksNeedsReauth,
        error: state.spotify.tracksError,
        loadingText: "Loading your liked songs\u2026",
        emptyText: "No liked songs found in your Spotify library.",
        emptyFilterText: "No liked songs match the filter."
      });
      return;
    }
    if (state.spotify.tab === "albums") {
      renderSpotifyLibraryList(listContainer, {
        items: state.spotify.albums,
        loading: state.spotify.loadingAlbums,
        filter: state.spotify.libraryFilter,
        needsReauth: state.spotify.albumsNeedsReauth,
        error: state.spotify.albumsError,
        loadingText: "Loading your saved albums\u2026",
        emptyText: "No saved albums found in your Spotify library.",
        emptyFilterText: "No saved albums match the filter."
      });
    }
  }

  function renderSpotifyLibraryList(listContainer, cfg) {
    listContainer.textContent = "";
    if (cfg.loading && cfg.items.length === 0) {
      var loading = document.createElement("div");
      loading.className = "empty-state";
      var lp = document.createElement("p");
      lp.textContent = cfg.loadingText;
      loading.appendChild(lp);
      listContainer.appendChild(loading);
      return;
    }

    if (cfg.needsReauth) {
      listContainer.appendChild(renderReconnectBox("Your Spotify login needs library permissions. Reconnect on the System page to view and manage this section."));
      return;
    }

    if (cfg.error && cfg.items.length === 0) {
      var errBox = document.createElement("div");
      errBox.className = "empty-state";
      var errP = document.createElement("p");
      errP.textContent = cfg.error;
      errBox.appendChild(errP);
      listContainer.appendChild(errBox);
      return;
    }

    var q = (cfg.filter || "").trim().toLowerCase();
    var filtered = cfg.items.filter(function (it) {
      if (!q) return true;
      var hay = ((it.name || "") + " " + (it.subtitle || "")).toLowerCase();
      return hay.indexOf(q) !== -1;
    });

    if (filtered.length === 0) {
      var empty = document.createElement("div");
      empty.className = "empty-state";
      var ep = document.createElement("p");
      ep.textContent = cfg.items.length === 0 ? cfg.emptyText : cfg.emptyFilterText;
      empty.appendChild(ep);
      listContainer.appendChild(empty);
      return;
    }

    filtered.forEach(function (item) {
      listContainer.appendChild(renderSpotifyItemRow(item, { mode: "library" }));
    });
  }

  function renderSpotifySearchBody(listContainer) {
    listContainer.textContent = "";
    if (state.spotify.searching) {
      var loading = document.createElement("div");
      loading.className = "empty-state";
      var lp = document.createElement("p");
      lp.textContent = "Searching Spotify\u2026";
      loading.appendChild(lp);
      listContainer.appendChild(loading);
      return;
    }
    if (!state.spotify.searchPerformed) {
      var prompt = document.createElement("div");
      prompt.className = "empty-state";
      var pp = document.createElement("p");
      pp.textContent = "Search Spotify for playlists, albums, or tracks to play, queue, or save to your library.";
      prompt.appendChild(pp);
      listContainer.appendChild(prompt);
      return;
    }
    if (state.spotify.searchResults.length === 0) {
      var empty = document.createElement("div");
      empty.className = "empty-state";
      var ep = document.createElement("p");
      ep.textContent = "No Spotify results matched your search.";
      empty.appendChild(ep);
      listContainer.appendChild(empty);
      return;
    }
    state.spotify.searchResults.forEach(function (item) {
      listContainer.appendChild(renderSpotifyItemRow(item, { mode: "search" }));
    });
  }

  function handleSpotifyQueryNotifications() {
    var params = new URLSearchParams(window.location.search);
    var changed = false;
    var acctParam = (params.get("spotify_account") || "").trim();
    if (acctParam) {
      state.spotify.selectedAccountId = acctParam;
      saveStoredSpotifyAccountId(acctParam);
      params.delete("spotify_account");
      changed = true;
    }
    if (params.get("spotify") === "connected") {
      showSpotifyToast("Spotify account connected.", "ok");
      params.delete("spotify");
      changed = true;
    }
    var errMsg = params.get("spotify_error");
    if (errMsg) {
      showSpotifyToast("Spotify connection failed: " + errMsg, "err");
      params.delete("spotify_error");
      changed = true;
    }
    if (changed && window.history && window.history.replaceState) {
      var qs = params.toString();
      var nextURL = window.location.pathname + (qs ? "?" + qs : "") + window.location.hash;
      window.history.replaceState(null, "", nextURL);
    }
  }

  // Event bindings
  if (els.btnRefreshState) {
    els.btnRefreshState.addEventListener("click", function () {
      loadState(false);
    });
  }

  if (els.btnRescanLan) {
    els.btnRescanLan.addEventListener("click", function () {
      loadState(true).then(function () {
        if (state.speakers.length > 0 && state.stations.length === 0) {
          loadStations(true);
        }
      });
    });
  }

  if (els.btnRefreshStations) {
    els.btnRefreshStations.addEventListener("click", function () {
      loadStations(true);
    });
  }

  if (els.targetSelect) {
    els.targetSelect.addEventListener("change", function () {
      selectTargetSpeaker(els.targetSelect.value);
    });
  }

  if (els.spotifyTargetSelect) {
    els.spotifyTargetSelect.addEventListener("change", function () {
      selectTargetSpeaker(els.spotifyTargetSelect.value);
    });
  }

  if (els.spotifyAccountSelect) {
    els.spotifyAccountSelect.addEventListener("change", function () {
      selectSpotifyAccount(els.spotifyAccountSelect.value);
    });
  }

  if (els.stationFilter) {
    els.stationFilter.addEventListener("input", function () {
      state.searchQuery = els.stationFilter.value;
      renderStations();
    });
  }

  els.sourceButtons.forEach(function (btn) {
    btn.addEventListener("click", function () {
      state.sourceFilter = btn.getAttribute("data-source-filter") || "all";
      els.sourceButtons.forEach(function (other) {
        other.classList.toggle("active", other === btn);
      });
      renderStations();
    });
  });

  // Native Sonos Now Playing & Queue
  function loadSonosQueue(speakerId) {
    var targetId = speakerId || state.selectedSpeakerId;
    if (!targetId || state.loadingQueue) return Promise.resolve();
    state.loadingQueue = true;
    renderNowPlaying();
    return apiJSON("/api/sonos/queue?speaker_id=" + encodeURIComponent(targetId), "GET")
      .then(function (data) {
        state.queue = data;
        state.queueSpeakerId = targetId;
      })
      .catch(function (err) {
        showToast("Could not load Sonos queue: " + err.message, "err");
      })
      .finally(function () {
        state.loadingQueue = false;
        renderNowPlaying();
      });
  }

  function triggerSonosSeek(speakerId, positionMs) {
    return apiJSON("/api/sonos/seek", "POST", {
      speaker_id: speakerId,
      position_ms: Math.max(0, Math.round(positionMs))
    }).then(function () {
      setTimeout(function () {
        loadState(false);
      }, 300);
    }).catch(function (err) {
      showToast("Seek failed: " + err.message, "err");
      loadState(false);
    });
  }

  function triggerSonosQueuePlay(speakerId, position) {
    return apiJSON("/api/sonos/queue/play", "POST", {
      speaker_id: speakerId,
      position: position
    }).then(function () {
      setTimeout(function () {
        loadState(false);
        loadSonosQueue(speakerId);
      }, 350);
    }).catch(function (err) {
      showToast("Could not play queued track: " + err.message, "err");
    });
  }

  function triggerSonosQueueRemove(speakerId, position, btn) {
    if (btn) setButtonBusy(btn, true);
    return apiJSON("/api/sonos/queue/remove", "POST", {
      speaker_id: speakerId,
      position: position
    }).then(function () {
      return loadSonosQueue(speakerId).then(function () {
        return loadState(false);
      });
    }).catch(function (err) {
      showToast("Could not remove track from queue: " + err.message, "err");
    }).finally(function () {
      if (btn) setButtonBusy(btn, false);
    });
  }

  function triggerSonosQueueMove(speakerId, fromPos, toPos, btn) {
    if (btn) setButtonBusy(btn, true);
    return apiJSON("/api/sonos/queue/move", "POST", {
      speaker_id: speakerId,
      from_position: fromPos,
      to_position: toPos
    }).then(function () {
      return loadSonosQueue(speakerId).then(function () {
        return loadState(false);
      });
    }).catch(function (err) {
      showToast("Could not reorder queue track: " + err.message, "err");
    }).finally(function () {
      if (btn) setButtonBusy(btn, false);
    });
  }

  function triggerSonosQueueClear(speakerId, btn) {
    if (btn) btn.disabled = true;
    return apiJSON("/api/sonos/queue/clear", "POST", {
      speaker_id: speakerId
    }).then(function () {
      showToast("Cleared Sonos queue.", "ok");
      return loadSonosQueue(speakerId).then(function () {
        return loadState(false);
      });
    }).catch(function (err) {
      showToast("Could not clear queue: " + err.message, "err");
    }).finally(function () {
      if (btn) btn.disabled = false;
    });
  }

  function getSonosDisplayPositionMs(group) {
    var ct = group && group.current_track;
    if (!ct) return 0;
    if (state.seeking) return state.seekPreviewMs;
    var pos = ct.position_ms || 0;
    var dur = ct.duration_ms || 0;
    if ((group.playback_state || "").toUpperCase() === "PLAYING" && state.lastStateSyncAt > 0) {
      pos += Math.max(0, Date.now() - state.lastStateSyncAt);
    }
    if (dur > 0 && pos > dur) pos = dur;
    if (pos < 0) pos = 0;
    return pos;
  }

  function tickNowPlayingProgress() {
    if (!npProgressRefs || state.seeking) return;
    var group = getNowPlayingGroup();
    if (!group || !group.current_track || (group.playback_state || "").toUpperCase() !== "PLAYING") {
      return;
    }
    var posMs = getSonosDisplayPositionMs(group);
    npProgressRefs.slider.value = String(posMs);
    npProgressRefs.elapsed.textContent = formatDuration(posMs) || "0:00";
  }

  function buildQueueBodySignature(coordId, queueData, loadingQueue, historyOpen) {
    if (!queueData) {
      return coordId + "|null|" + (loadingQueue ? "1" : "0");
    }
    var qItems = Array.isArray(queueData.items) ? queueData.items : [];
    var qHistory = Array.isArray(queueData.history) ? queueData.history : [];
    var parts = [
      coordId,
      queueData.managed ? "1" : "0",
      String(queueData.current_position || 0),
      String(queueData.version || 0),
      String(qItems.length),
      String(qHistory.length),
      historyOpen ? "1" : "0"
    ];
    for (var i = 0; i < qItems.length; i++) {
      var item = qItems[i];
      parts.push([
        String(item.position || 0),
        item.title || "",
        item.artist || "",
        item.uri || "",
        String(item.duration_ms || 0)
      ].join(":"));
    }
    if (historyOpen) {
      for (var j = 0; j < qHistory.length; j++) {
        var hItem = qHistory[j];
        parts.push([
          hItem.title || "",
          hItem.artist || "",
          hItem.spotify_uri || hItem.uri || "",
          String(hItem.duration_ms || 0)
        ].join(":"));
      }
    }
    return parts.join("|");
  }

  function renderNowPlaying() {
    var container = els.sonosNowPlaying;
    if (!container) return;
    if (state.seeking) return;

    var group = getNowPlayingGroup();
    var ct = group && group.current_track;
    if (!group) {
      resetNowPlayingRefs();
      container.textContent = "";
      container.className = "hidden";
      return;
    }

    container.className = "now-playing-bar";

    if (!npRefs || !npRefs.mainEl || npRefs.mainEl.parentNode !== container) {
      container.textContent = "";
      var mainEl = document.createElement("div");
      mainEl.className = "np-main";
      container.appendChild(mainEl);
      npRefs = {
        mainEl: mainEl,
        queuePanelEl: null,
        queueHeaderEl: null,
        queueScrollEl: null,
        queueHeaderSig: "",
        queueBodySig: "",
        queueScrollSpeakerId: ""
      };
    }

    npProgressRefs = null;
    var mainFrag = document.createDocumentFragment();

    // Top row: artwork + track metadata + speaker/status badges
    var header = document.createElement("div");
    header.className = "np-header";
    header.appendChild(createArtElement(ct && ct.album_art_uri ? ct.album_art_uri : "", "np-art"));

    var meta = document.createElement("div");
    meta.className = "np-meta";

    var titleRow = document.createElement("div");
    titleRow.className = "np-title-row";

    var titleEl = document.createElement("div");
    titleEl.className = "np-title";
    titleEl.textContent = (ct && ct.title) || group.now_playing || (isGroupPlaying(group) ? "Loading\u2026" : "Sonos Queue");
    titleRow.appendChild(titleEl);
    meta.appendChild(titleRow);

    var subParts = [];
    if (ct && ct.artist) subParts.push(ct.artist);
    if (ct && ct.album) subParts.push(ct.album);
    if (subParts.length > 0) {
      var subEl = document.createElement("div");
      subEl.className = "np-subtitle";
      subEl.textContent = subParts.join(" \u00b7 ");
      meta.appendChild(subEl);
    }

    var badgesRow = document.createElement("div");
    badgesRow.className = "np-badges";

    var groupPill = document.createElement("span");
    groupPill.className = "pill muted";
    groupPill.textContent = formatGroupLabel(group);
    badgesRow.appendChild(groupPill);

    var pbInfo = formatPlaybackLabel(group.playback_state);
    var pbBadge = document.createElement("span");
    pbBadge.className = "pill " + pbInfo.cls;
    pbBadge.textContent = pbInfo.text;
    badgesRow.appendChild(pbBadge);

    meta.appendChild(badgesRow);
    header.appendChild(meta);
    mainFrag.appendChild(header);

    // Progress + Seek slider when duration is known
    var durMs = (ct && ct.duration_ms > 0) ? ct.duration_ms : 0;
    if (durMs > 0) {
      var posMs = getSonosDisplayPositionMs(group);

      var progressRow = document.createElement("div");
      progressRow.className = "np-progress-row";

      var elapsedEl = document.createElement("span");
      elapsedEl.className = "np-time";
      elapsedEl.textContent = formatDuration(posMs) || "0:00";

      var slider = document.createElement("input");
      slider.type = "range";
      slider.className = "np-seek-slider";
      slider.min = "0";
      slider.max = String(durMs);
      slider.value = String(posMs);
      slider.setAttribute("aria-label", "Seek track position");

      slider.addEventListener("input", function () {
        state.seeking = true;
        state.seekPreviewMs = Number(slider.value) || 0;
        elapsedEl.textContent = formatDuration(state.seekPreviewMs) || "0:00";
      });
      slider.addEventListener("change", function () {
        var targetMs = Number(slider.value) || 0;
        state.seeking = false;
        triggerSonosSeek(group.coordinator_id, targetMs);
      });

      var totalEl = document.createElement("span");
      totalEl.className = "np-time";
      totalEl.textContent = formatDuration(durMs) || "0:00";

      progressRow.appendChild(elapsedEl);
      progressRow.appendChild(slider);
      progressRow.appendChild(totalEl);
      mainFrag.appendChild(progressRow);
      npProgressRefs = { slider: slider, elapsed: elapsedEl };
    }

    // Controls row
    var controlsRow = document.createElement("div");
    controlsRow.className = "np-controls";

    var mainControls = document.createElement("div");
    mainControls.className = "np-transport";

    var pmState = parsePlayMode(group.play_mode);
    var shuffleBtn = createIconButton({
      icon: "shuffle",
      className: "btn-sm" + (pmState.shuffle ? " btn-toggle-active" : ""),
      label: pmState.shuffle ? "Shuffle on" : "Shuffle off",
      title: pmState.shuffle ? "Turn shuffle off" : "Turn shuffle on",
      pressed: pmState.shuffle
    });
    shuffleBtn.addEventListener("click", function () {
      triggerSetPlayMode(group.coordinator_id, buildPlayMode(!pmState.shuffle, pmState.repeat));
    });

    var prevBtn = createIconButton({
      icon: "previous",
      className: "btn-sm",
      label: "Previous track",
      title: "Previous"
    });
    prevBtn.addEventListener("click", function () {
      triggerPlayback(group.coordinator_id, "previous");
    });

    var isPlaying = (group.playback_state || "").toUpperCase() === "PLAYING";
    var playPauseBtn = createIconButton({
      icon: isPlaying ? "pause" : "play",
      className: "btn-primary",
      label: isPlaying ? "Pause" : "Play",
      title: isPlaying ? "Pause" : "Play"
    });
    playPauseBtn.addEventListener("click", function () {
      triggerPlayback(group.coordinator_id, isPlaying ? "pause" : "play");
    });

    var nextBtn = createIconButton({
      icon: "next",
      className: "btn-sm",
      label: "Next track",
      title: "Next"
    });
    nextBtn.addEventListener("click", function () {
      triggerPlayback(group.coordinator_id, "next");
    });

    var repeatActive = pmState.repeat !== "off";
    var repeatBtn = createIconButton({
      icon: pmState.repeat === "one" ? "repeat-one" : "repeat",
      className: "btn-sm" + (repeatActive ? " btn-toggle-active" : ""),
      label: repeatButtonLabel(pmState.repeat),
      title: repeatButtonTooltip(pmState.repeat),
      pressed: repeatActive
    });
    repeatBtn.addEventListener("click", function () {
      triggerSetPlayMode(group.coordinator_id, buildPlayMode(pmState.shuffle, nextRepeatMode(pmState.repeat)));
    });

    mainControls.appendChild(shuffleBtn);
    mainControls.appendChild(prevBtn);
    mainControls.appendChild(playPauseBtn);
    mainControls.appendChild(nextBtn);
    mainControls.appendChild(repeatBtn);
    controlsRow.appendChild(mainControls);

    var sideControls = document.createElement("div");
    sideControls.className = "np-side-controls";

    var spotifyURI = ct && ct.spotify_uri;
    if (state.spotify.status && state.spotify.status.connected && spotifyURI) {
      var isSaved = !!state.spotify.savedMap[spotifyURI];
      var likeBtn = createIconButton({
        icon: isSaved ? "library-saved" : "library-add",
        className: "btn-sm" + (isSaved ? " btn-saved" : ""),
        label: isSaved ? "Remove current track from Liked Songs" : "Save current track to Liked Songs",
        title: isSaved ? "Saved in Liked Songs (click to remove)" : "Save to Liked Songs",
        pressed: isSaved
      });
      likeBtn.addEventListener("click", function () {
        var lbl = (ct && ct.title) ? "\"" + ct.title + "\"" : "track";
        if (state.spotify.savedMap[spotifyURI]) {
          removeSpotifyFromLibrary([spotifyURI], likeBtn, lbl);
        } else {
          saveSpotifyToLibrary([spotifyURI], likeBtn, lbl);
        }
      });
      sideControls.appendChild(likeBtn);
    }

    var queueData = (state.queue && state.queueSpeakerId === group.coordinator_id) ? state.queue : null;
    var queueBtn = document.createElement("button");
    queueBtn.type = "button";
    queueBtn.className = "btn-sm btn-with-icon" + (state.queueOpen ? " btn-toggle-active" : "");
    queueBtn.setAttribute("aria-expanded", state.queueOpen ? "true" : "false");
    queueBtn.appendChild(createIcon("queue-list"));
    var queueLabel = (queueData && queueData.total > 0) ? ("Queue (" + queueData.total + ")") : "Queue";
    queueBtn.appendChild(document.createTextNode(queueLabel));
    queueBtn.addEventListener("click", function () {
      state.queueOpen = !state.queueOpen;
      renderSpeakersAndGroups();
      if (state.queueOpen) {
        loadSonosQueue(group.coordinator_id);
      } else {
        renderNowPlaying();
      }
    });
    sideControls.appendChild(queueBtn);
    controlsRow.appendChild(sideControls);
    mainFrag.appendChild(controlsRow);

    npRefs.mainEl.textContent = "";
    npRefs.mainEl.appendChild(mainFrag);

    if (!state.queueOpen) {
      if (npRefs.queuePanelEl && npRefs.queuePanelEl.parentNode === container) {
        container.removeChild(npRefs.queuePanelEl);
      }
      npRefs.queuePanelEl = null;
      npRefs.queueHeaderEl = null;
      npRefs.queueScrollEl = null;
      npRefs.queueHeaderSig = "";
      npRefs.queueBodySig = "";
      npRefs.queueScrollSpeakerId = "";
      return;
    }

    if (!npRefs.queuePanelEl || npRefs.queuePanelEl.parentNode !== container) {
      var queuePanel = document.createElement("div");
      queuePanel.className = "np-queue-panel";

      var qHead = document.createElement("div");
      qHead.className = "np-queue-header";

      var qScroll = document.createElement("div");
      qScroll.className = "np-queue-scroll";

      queuePanel.appendChild(qHead);
      queuePanel.appendChild(qScroll);
      container.appendChild(queuePanel);

      npRefs.queuePanelEl = queuePanel;
      npRefs.queueHeaderEl = qHead;
      npRefs.queueScrollEl = qScroll;
      npRefs.queueHeaderSig = "";
      npRefs.queueBodySig = "";
      npRefs.queueScrollSpeakerId = "";
    }

    if (npRefs.queueScrollSpeakerId !== group.coordinator_id) {
      npRefs.queueScrollSpeakerId = group.coordinator_id;
      npRefs.queueScrollEl.scrollTop = 0;
    }

    var qItems = (queueData && Array.isArray(queueData.items)) ? queueData.items : [];
    var qHistory = (queueData && Array.isArray(queueData.history)) ? queueData.history : [];
    var isManagedQueue = !!(queueData && queueData.managed);
    var qTotal = (queueData && queueData.total) || qItems.length;
    var isQueueEmpty = qItems.length === 0 && qHistory.length === 0;
    var pbUpper = (group.playback_state || "").toUpperCase();
    var isActivePlayback = pbUpper === "PLAYING" || pbUpper === "PAUSED_PLAYBACK" || pbUpper === "TRANSITIONING";
    var curPos = (queueData && queueData.current_position) || 0;
    var hasOnlyCurrentTrack = isActivePlayback && curPos > 0 && qTotal <= 1 && qHistory.length === 0;
    var canClearQueue = !isQueueEmpty && !hasOnlyCurrentTrack;

    var headerSig = [
      group.coordinator_id,
      isManagedQueue ? "1" : "0",
      String(qTotal),
      String(qHistory.length),
      state.queueHistoryOpen ? "1" : "0",
      state.loadingQueue ? "1" : "0",
      isQueueEmpty ? "1" : "0",
      canClearQueue ? "1" : "0"
    ].join("|");

    if (headerSig !== npRefs.queueHeaderSig) {
      var headFrag = document.createDocumentFragment();

      var qTitle = document.createElement("span");
      qTitle.className = "np-queue-header-title";
      qTitle.textContent = (isManagedQueue ? "Up Next \u00b7 " : "Queue \u00b7 ") + qTotal + " track" + (qTotal === 1 ? "" : "s");
      headFrag.appendChild(qTitle);

      var qActions = document.createElement("div");
      qActions.className = "np-queue-header-actions";

      if (qHistory.length > 0) {
        var qHistBtn = document.createElement("button");
        qHistBtn.type = "button";
        qHistBtn.className = "btn-sm" + (state.queueHistoryOpen ? " btn-toggle-active" : "");
        qHistBtn.setAttribute("aria-expanded", state.queueHistoryOpen ? "true" : "false");
        qHistBtn.textContent = "Played (" + qHistory.length + ")";
        qHistBtn.addEventListener("click", function () {
          state.queueHistoryOpen = !state.queueHistoryOpen;
          renderNowPlaying();
        });
        qActions.appendChild(qHistBtn);
      }

      var qRefreshBtn = createIconButton({
        icon: "refresh",
        className: "btn-sm" + (state.loadingQueue ? " is-spinning" : ""),
        label: "Refresh Sonos queue",
        title: "Refresh queue",
        disabled: state.loadingQueue
      });
      qRefreshBtn.addEventListener("click", function () {
        loadSonosQueue(group.coordinator_id);
      });

      var qClearBtn = document.createElement("button");
      qClearBtn.type = "button";
      qClearBtn.className = "btn-sm btn-danger";
      qClearBtn.textContent = "Clear Queue";
      qClearBtn.disabled = !canClearQueue || state.loadingQueue;
      qClearBtn.addEventListener("click", function () {
        triggerSonosQueueClear(group.coordinator_id, qClearBtn);
      });

      qActions.appendChild(qRefreshBtn);
      qActions.appendChild(qClearBtn);
      headFrag.appendChild(qActions);

      npRefs.queueHeaderEl.textContent = "";
      npRefs.queueHeaderEl.appendChild(headFrag);
      npRefs.queueHeaderSig = headerSig;
    }

    var bodySig = buildQueueBodySignature(group.coordinator_id, queueData, state.loadingQueue, state.queueHistoryOpen);
    if (bodySig !== npRefs.queueBodySig) {
      var prevScrollTop = npRefs.queueScrollEl.scrollTop;
      var bodyFrag = document.createDocumentFragment();

      if (state.loadingQueue && !queueData) {
        var qpLoad = document.createElement("div");
        qpLoad.className = "np-queue-empty";
        qpLoad.textContent = "Loading Sonos queue\u2026";
        bodyFrag.appendChild(qpLoad);
      } else if (isQueueEmpty) {
        var qpEmpty = document.createElement("div");
        qpEmpty.className = "np-queue-empty";
        qpEmpty.textContent = "Sonos queue is empty. Queue a playlist, album, or track below.";
        bodyFrag.appendChild(qpEmpty);
      } else {
        if (qItems.length > 0) {
          var listWrap = document.createElement("div");
          listWrap.className = "np-queue-group";
          var firstUpcomingIdx = curPos > 0 ? 1 : 0;
          var lastUpcomingIdx = qItems.length - 1;

          qItems.forEach(function (qItem, idx) {
            var isCur = curPos > 0 && qItem.position === curPos;
            var row = document.createElement("div");
            row.className = "np-queue-row" + (isCur ? " is-current" : "");

            var posEl = document.createElement("span");
            posEl.className = "np-queue-pos";
            posEl.textContent = String(qItem.position);
            row.appendChild(posEl);

            var info = document.createElement("div");
            info.className = "np-queue-info";

            var nameEl = document.createElement("div");
            nameEl.className = "np-queue-title";
            nameEl.textContent = qItem.title || qItem.uri;
            info.appendChild(nameEl);

            var subEl = document.createElement("div");
            subEl.className = "np-queue-sub";
            if (qItem.artist) {
              var artSpan = document.createElement("span");
              artSpan.textContent = qItem.artist;
              subEl.appendChild(artSpan);
            }
            if (isCur) {
              var nowPill = document.createElement("span");
              nowPill.className = "pill playing";
              nowPill.textContent = "Now";
              subEl.appendChild(nowPill);
            }
            if (subEl.childNodes.length > 0) {
              info.appendChild(subEl);
            }
            row.appendChild(info);

            if (qItem.duration_ms > 0) {
              var dur = document.createElement("span");
              dur.className = "track-duration";
              dur.textContent = formatDuration(qItem.duration_ms);
              row.appendChild(dur);
            }

            var rowActions = document.createElement("div");
            rowActions.className = "np-queue-actions";

            if (isManagedQueue && !isCur) {
              var moveUpBtn = createIconButton({
                icon: "chevron-up",
                className: "btn-sm",
                label: "Move " + (qItem.title || "track") + " up",
                title: "Move up",
                disabled: idx <= firstUpcomingIdx
              });
              moveUpBtn.addEventListener("click", function () {
                triggerSonosQueueMove(group.coordinator_id, qItem.position, qItem.position - 1, moveUpBtn);
              });

              var moveDownBtn = createIconButton({
                icon: "chevron-down",
                className: "btn-sm",
                label: "Move " + (qItem.title || "track") + " down",
                title: "Move down",
                disabled: idx >= lastUpcomingIdx
              });
              moveDownBtn.addEventListener("click", function () {
                triggerSonosQueueMove(group.coordinator_id, qItem.position, qItem.position + 1, moveDownBtn);
              });

              rowActions.appendChild(moveUpBtn);
              rowActions.appendChild(moveDownBtn);
            }

            var playItemBtn = createIconButton({
              icon: "play",
              className: "btn-sm",
              label: "Play " + (qItem.title || "track"),
              title: "Play from here"
            });
            playItemBtn.addEventListener("click", function () {
              triggerSonosQueuePlay(group.coordinator_id, qItem.position);
            });

            var delItemBtn = createIconButton({
              icon: "trash",
              className: "btn-sm btn-icon-danger",
              label: "Remove " + (qItem.title || "track") + " from queue",
              title: "Remove from queue"
            });
            delItemBtn.addEventListener("click", function () {
              triggerSonosQueueRemove(group.coordinator_id, qItem.position, delItemBtn);
            });

            rowActions.appendChild(playItemBtn);
            rowActions.appendChild(delItemBtn);
            row.appendChild(rowActions);
            listWrap.appendChild(row);
          });
          bodyFrag.appendChild(listWrap);
        } else {
          var qpUpNextEmpty = document.createElement("div");
          qpUpNextEmpty.className = "np-queue-empty";
          qpUpNextEmpty.textContent = "Up Next is empty.";
          bodyFrag.appendChild(qpUpNextEmpty);
        }

        if (state.queueHistoryOpen && qHistory.length > 0) {
          var histWrap = document.createElement("div");
          histWrap.className = "np-queue-history-section";

          var histLabel = document.createElement("div");
          histLabel.className = "np-queue-section-label";
          histLabel.textContent = "Played";
          histWrap.appendChild(histLabel);

          qHistory.forEach(function (hItem) {
            var hRow = document.createElement("div");
            hRow.className = "np-queue-row is-history";

            var hInfo = document.createElement("div");
            hInfo.className = "np-queue-info";

            var hTitle = document.createElement("div");
            hTitle.className = "np-queue-title";
            hTitle.textContent = hItem.title || hItem.uri;
            hInfo.appendChild(hTitle);

            if (hItem.artist) {
              var hSub = document.createElement("div");
              hSub.className = "np-queue-sub";
              var hArt = document.createElement("span");
              hArt.textContent = hItem.artist;
              hSub.appendChild(hArt);
              hInfo.appendChild(hSub);
            }
            hRow.appendChild(hInfo);

            if (hItem.duration_ms > 0) {
              var hDur = document.createElement("span");
              hDur.className = "track-duration";
              hDur.textContent = formatDuration(hItem.duration_ms);
              hRow.appendChild(hDur);
            }

            var hURI = hItem.spotify_uri || hItem.uri;
            if (hURI) {
              var replayBtn = createIconButton({
                icon: "play",
                className: "btn-sm",
                label: "Play " + (hItem.title || "track"),
                title: "Play"
              });
              replayBtn.addEventListener("click", function () {
                triggerPlaySpotify({
                  uri: hURI,
                  name: hItem.title || "Track",
                  subtitle: hItem.artist || "",
                  image_url: hItem.album_art_uri || "",
                  duration_ms: hItem.duration_ms || 0
                }, "play", replayBtn, "");
              });
              var hActions = document.createElement("div");
              hActions.className = "np-queue-actions";
              hActions.appendChild(replayBtn);
              hRow.appendChild(hActions);
            }
            histWrap.appendChild(hRow);
          });

          bodyFrag.appendChild(histWrap);
        }
      }

      npRefs.queueScrollEl.textContent = "";
      npRefs.queueScrollEl.appendChild(bodyFrag);
      npRefs.queueBodySig = bodySig;
      npRefs.queueScrollEl.scrollTop = prevScrollTop;
    }
  }

  // Initial load & gentle background refresh
  handleSpotifyQueryNotifications();
  refreshHealth();
  loadState(false);
  if (els.stationsList) {
    loadStations(false);
  }
  loadSpotifyStatus();

  setInterval(function () {
    tickNowPlayingProgress();
  }, 1000);

  setInterval(function () {
    if (document.hidden || state.editingGroupCoordId || state.loadingState || state.seeking || hasPendingVolume()) {
      return;
    }
    loadState(false);
  }, 5000);
})();
