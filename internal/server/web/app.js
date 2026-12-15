(function () {
  "use strict";

  var SELECTED_SPEAKER_KEY = "ha_selected_speaker_id";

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

  var state = {
    speakers: [],
    groups: [],
    stations: [],
    selectedSpeakerId: loadStoredSpeakerId(),
    editingGroupCoordId: "",
    sourceFilter: "all",
    searchQuery: "",
    speakersMessage: "",
    stationsMessage: "",
    loadingState: false,
    loadingStations: false,
    spotify: {
      status: null,
      tab: "home",
      recent: [],
      recentLoaded: false,
      loadingRecent: false,
      recentError: "",
      recentNeedsReauth: false,
      topRange: "short_term",
      topByRange: {},
      topLoadedByRange: {},
      loadingTop: false,
      topError: "",
      topNeedsReauth: false,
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
    }
  };

  var volumeTimers = {};
  var toastTimer = null;
  var spotifyToastTimer = null;

  var els = {
    statusDot: document.getElementById("status-dot"),
    statusText: document.getElementById("status-text"),
    sonosSummary: document.getElementById("sonos-summary"),
    sonosToast: document.getElementById("sonos-toast"),
    groupsList: document.getElementById("groups-list"),
    btnRefreshState: document.getElementById("btn-refresh-state"),
    btnRescanLan: document.getElementById("btn-rescan-lan"),
    spotifyTargetSelect: document.getElementById("spotify-target-select"),
    spotifyStatusPill: document.getElementById("spotify-status-pill"),
    spotifyToast: document.getElementById("spotify-toast"),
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

  function apiJSON(url, method, payload) {
    var opts = {
      method: method || "GET",
      cache: "no-store",
      headers: {}
    };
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
      state.selectedSpeakerId = state.groups[0].coordinator_id;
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

  function applyStatePayload(data) {
    state.speakers = Array.isArray(data.speakers) ? data.speakers : [];
    state.groups = Array.isArray(data.groups) ? data.groups : [];
    state.speakersMessage = data.message || "";
    syncSelectedTarget();
    renderSpeakersAndGroups();
    renderTargetSelects();
    renderStations();
    updateSpotifySpeakerAvailability();
  }

  function loadState(forceDiscover) {
    state.loadingState = true;
    els.btnRefreshState.disabled = true;
    els.btnRescanLan.disabled = true;
    var url = forceDiscover ? "/api/sonos/state?refresh=1" : "/api/sonos/state";
    return apiJSON(url, "GET")
      .then(function (data) {
        applyStatePayload(data);
        if (forceDiscover && state.speakers.length > 0) {
          showToast("Found " + state.speakers.length + " Sonos speaker(s).", "ok");
        }
      })
      .catch(function (err) {
        showToast("Could not load Sonos speakers: " + err.message, "err");
      })
      .finally(function () {
        state.loadingState = false;
        els.btnRefreshState.disabled = false;
        els.btnRescanLan.disabled = false;
      });
  }

  function loadStations(forceRefresh) {
    state.loadingStations = true;
    els.btnRefreshStations.disabled = true;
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
        els.btnRefreshStations.disabled = false;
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
    return "Repeat";
  }

  function triggerSetPlayMode(speakerId, playMode) {
    return apiJSON("/api/sonos/play-mode", "POST", {
      speaker_id: speakerId,
      play_mode: playMode
    }).then(function () {
      return loadState(false);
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
        loadState(false);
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
    if (volumeTimers[speakerId]) {
      clearTimeout(volumeTimers[speakerId]);
    }
    volumeTimers[speakerId] = setTimeout(function () {
      apiJSON("/api/sonos/volume", "POST", {
        speaker_id: speakerId,
        volume: vol
      }).catch(function (err) {
        showToast("Volume update failed: " + err.message, "err");
      });
    }, 200);
  }

  function triggerPlayStation(station, btn) {
    var targetId = state.selectedSpeakerId;
    if (!targetId) {
      showToast("Select a speaker or group first.", "err");
      return;
    }
    var origText = btn.textContent;
    btn.disabled = true;
    btn.textContent = "Starting\u2026";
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
      btn.disabled = false;
      btn.textContent = origText;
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
    saveStoredSpeakerId(state.selectedSpeakerId);
    renderSpeakersAndGroups();
    renderTargetSelects();
    renderStations();
    updateSpotifySpeakerAvailability();
  }

  function renderSpeakersAndGroups() {
    var spCount = state.speakers.length;
    var gpCount = state.groups.length;
    els.sonosSummary.textContent = spCount + " speaker" + (spCount === 1 ? "" : "s") +
      " \u00b7 " + gpCount + " group" + (gpCount === 1 ? "" : "s");

    var container = els.groupsList;
    container.textContent = "";

    if (gpCount === 0) {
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

    state.groups.forEach(function (group) {
      var isSelected = group.coordinator_id === state.selectedSpeakerId;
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

      [
        ["previous", "Prev", "Previous track"],
        ["play", "Play", "Play"],
        ["pause", "Pause", "Pause"],
        ["next", "Next", "Next track"],
        ["stop", "Stop", "Stop"]
      ].forEach(function (triple) {
        var btn = document.createElement("button");
        btn.type = "button";
        btn.className = "btn-sm";
        btn.textContent = triple[1];
        btn.title = triple[2];
        btn.setAttribute("aria-label", triple[2]);
        btn.addEventListener("click", function (e) {
          e.stopPropagation();
          triggerPlayback(group.coordinator_id, triple[0]);
        });
        actions.appendChild(btn);
      });

      var pmState = parsePlayMode(group.play_mode);
      var shuffleBtn = document.createElement("button");
      shuffleBtn.type = "button";
      shuffleBtn.className = "btn-sm" + (pmState.shuffle ? " btn-toggle-active" : "");
      shuffleBtn.textContent = "Shuffle";
      shuffleBtn.setAttribute("aria-pressed", pmState.shuffle ? "true" : "false");
      shuffleBtn.title = pmState.shuffle ? "Turn shuffle off" : "Turn shuffle on";
      shuffleBtn.addEventListener("click", function (e) {
        e.stopPropagation();
        var nextMode = buildPlayMode(!pmState.shuffle, pmState.repeat);
        triggerSetPlayMode(group.coordinator_id, nextMode);
      });
      actions.appendChild(shuffleBtn);

      var repeatActive = pmState.repeat !== "off";
      var repeatBtn = document.createElement("button");
      repeatBtn.type = "button";
      repeatBtn.className = "btn-sm" + (repeatActive ? " btn-toggle-active" : "");
      repeatBtn.textContent = repeatButtonLabel(pmState.repeat);
      repeatBtn.setAttribute("aria-pressed", repeatActive ? "true" : "false");
      repeatBtn.title = "Cycle repeat mode (Off / All / 1)";
      repeatBtn.addEventListener("click", function (e) {
        e.stopPropagation();
        var nextMode = buildPlayMode(pmState.shuffle, nextRepeatMode(pmState.repeat));
        triggerSetPlayMode(group.coordinator_id, nextMode);
      });
      actions.appendChild(repeatBtn);

      if (state.speakers.length > 1) {
        var isEditing = state.editingGroupCoordId === group.coordinator_id;
        var grpBtn = document.createElement("button");
        grpBtn.type = "button";
        grpBtn.className = "btn-sm" + (isEditing ? " btn-primary" : "");
        grpBtn.textContent = isEditing ? "Close Group" : "Group\u2026";
        grpBtn.addEventListener("click", function (e) {
          e.stopPropagation();
          state.editingGroupCoordId = isEditing ? "" : group.coordinator_id;
          renderSpeakersAndGroups();
        });
        actions.appendChild(grpBtn);
      }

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
      var ungroupBtn = document.createElement("button");
      ungroupBtn.type = "button";
      ungroupBtn.className = "btn-sm";
      ungroupBtn.textContent = "Ungroup";
      ungroupBtn.addEventListener("click", function () {
        ungroupBtn.disabled = true;
        triggerUngroup(member.id, member.name);
      });
      left.appendChild(ungroupBtn);
    }

    row.appendChild(left);

    var volWrap = document.createElement("div");
    volWrap.className = "volume-wrap";

    var slider = document.createElement("input");
    slider.type = "range";
    slider.min = "0";
    slider.max = "100";
    slider.setAttribute("aria-label", member.name + " volume");
    var initialVol = member.volume >= 0 ? member.volume : 25;
    slider.value = String(initialVol);

    var readout = document.createElement("span");
    readout.className = "volume-val";
    readout.textContent = member.volume >= 0 ? member.volume + "%" : "--";

    slider.addEventListener("input", function () {
      var v = parseInt(slider.value, 10);
      readout.textContent = v + "%";
      scheduleVolume(member.id, v);
    });

    volWrap.appendChild(slider);
    volWrap.appendChild(readout);
    row.appendChild(volWrap);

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

      var playBtn = document.createElement("button");
      playBtn.type = "button";
      playBtn.className = "btn-primary";
      playBtn.textContent = "Play";
      playBtn.disabled = !state.selectedSpeakerId;
      playBtn.addEventListener("click", function () {
        triggerPlayStation(st, playBtn);
      });
      row.appendChild(playBtn);

      container.appendChild(row);
    });
  }

  // Spotify integration
  function loadSpotifyStatus() {
    return apiJSON("/api/spotify/status", "GET")
      .then(function (data) {
        state.spotify.status = data;
        if (data && data.connected) {
          renderSpotify();
          if (state.spotify.tab === "home") {
            if (!state.spotify.recentLoaded && !state.spotify.recentNeedsReauth) {
              loadSpotifyRecent(false);
            }
            if (!state.spotify.topLoadedByRange[state.spotify.topRange] && !state.spotify.topNeedsReauth) {
              loadSpotifyTopTracks(state.spotify.topRange, false);
            }
          }
        } else {
          renderSpotify();
        }
      })
      .catch(function (err) {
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
    state.spotify.loadingRecent = true;
    state.spotify.recentError = "";
    state.spotify.recentNeedsReauth = false;
    renderSpotify();
    var url = forceRefresh ? "/api/spotify/recent?refresh=1" : "/api/spotify/recent";
    return apiJSON(url, "GET")
      .then(function (data) {
        state.spotify.recent = Array.isArray(data.items) ? data.items : [];
        state.spotify.recentLoaded = true;
        checkSpotifyLibraryContains(state.spotify.recent);
        if (forceRefresh) {
          showSpotifyToast("Loaded " + state.spotify.recent.length + " recently played track(s).", "ok");
        }
      })
      .catch(function (err) {
        if (err.status === 403) {
          state.spotify.recentNeedsReauth = true;
          state.spotify.recentError = "Spotify permission missing for Recently Played.";
        } else {
          state.spotify.recentError = err.message;
          showSpotifyToast("Could not load recently played: " + err.message, "err");
        }
        if (/not connected/i.test(err.message)) {
          loadSpotifyStatus();
        }
      })
      .finally(function () {
        state.spotify.loadingRecent = false;
        renderSpotify();
      });
  }

  function loadSpotifyTopTracks(timeRange, forceRefresh) {
    if (state.spotify.loadingTop) return Promise.resolve();
    var range = timeRange || state.spotify.topRange || "short_term";
    state.spotify.topRange = range;
    state.spotify.loadingTop = true;
    state.spotify.topError = "";
    state.spotify.topNeedsReauth = false;
    renderSpotify();
    var url = "/api/spotify/top-tracks?time_range=" + encodeURIComponent(range) + (forceRefresh ? "&refresh=1" : "");
    return apiJSON(url, "GET")
      .then(function (data) {
        var items = Array.isArray(data.items) ? data.items : [];
        state.spotify.topByRange[range] = items;
        state.spotify.topLoadedByRange[range] = true;
        checkSpotifyLibraryContains(items);
        if (forceRefresh) {
          showSpotifyToast("Loaded " + items.length + " top track(s).", "ok");
        }
      })
      .catch(function (err) {
        if (err.status === 403) {
          state.spotify.topNeedsReauth = true;
          state.spotify.topError = "Spotify permission missing for Top Tracks.";
        } else {
          state.spotify.topError = err.message;
          showSpotifyToast("Could not load top tracks: " + err.message, "err");
        }
        if (/not connected/i.test(err.message)) {
          loadSpotifyStatus();
        }
      })
      .finally(function () {
        state.spotify.loadingTop = false;
        renderSpotify();
      });
  }

  function loadSpotifyPlaylists(forceRefresh) {
    if (state.spotify.loadingPlaylists) return Promise.resolve();
    state.spotify.loadingPlaylists = true;
    renderSpotify();
    var url = forceRefresh ? "/api/spotify/playlists?refresh=1" : "/api/spotify/playlists";
    return apiJSON(url, "GET")
      .then(function (data) {
        state.spotify.playlists = Array.isArray(data.items) ? data.items : [];
        state.spotify.playlistsLoaded = true;
        if (forceRefresh) {
          showSpotifyToast("Loaded " + state.spotify.playlists.length + " Spotify playlist(s).", "ok");
        }
      })
      .catch(function (err) {
        showSpotifyToast("Could not load Spotify playlists: " + err.message, "err");
        if (/not connected/i.test(err.message)) {
          loadSpotifyStatus();
        }
      })
      .finally(function () {
        state.spotify.loadingPlaylists = false;
        renderSpotify();
      });
  }

  function loadSpotifyTracks(forceRefresh) {
    if (state.spotify.loadingTracks) return Promise.resolve();
    state.spotify.loadingTracks = true;
    state.spotify.tracksError = "";
    state.spotify.tracksNeedsReauth = false;
    renderSpotify();
    var url = forceRefresh ? "/api/spotify/tracks?refresh=1" : "/api/spotify/tracks";
    return apiJSON(url, "GET")
      .then(function (data) {
        state.spotify.tracks = Array.isArray(data.items) ? data.items : [];
        state.spotify.tracksLoaded = true;
        if (forceRefresh) {
          showSpotifyToast("Loaded " + state.spotify.tracks.length + " liked song(s).", "ok");
        }
      })
      .catch(function (err) {
        if (err.status === 403) {
          state.spotify.tracksNeedsReauth = true;
          state.spotify.tracksError = "Spotify permission missing for Liked Songs.";
        } else {
          state.spotify.tracksError = err.message;
          showSpotifyToast("Could not load liked songs: " + err.message, "err");
        }
        if (/not connected/i.test(err.message)) {
          loadSpotifyStatus();
        }
      })
      .finally(function () {
        state.spotify.loadingTracks = false;
        renderSpotify();
      });
  }

  function loadSpotifyAlbums(forceRefresh) {
    if (state.spotify.loadingAlbums) return Promise.resolve();
    state.spotify.loadingAlbums = true;
    state.spotify.albumsError = "";
    state.spotify.albumsNeedsReauth = false;
    renderSpotify();
    var url = forceRefresh ? "/api/spotify/albums?refresh=1" : "/api/spotify/albums";
    return apiJSON(url, "GET")
      .then(function (data) {
        state.spotify.albums = Array.isArray(data.items) ? data.items : [];
        state.spotify.albumsLoaded = true;
        if (forceRefresh) {
          showSpotifyToast("Loaded " + state.spotify.albums.length + " saved album(s).", "ok");
        }
      })
      .catch(function (err) {
        if (err.status === 403) {
          state.spotify.albumsNeedsReauth = true;
          state.spotify.albumsError = "Spotify permission missing for Saved Albums.";
        } else {
          state.spotify.albumsError = err.message;
          showSpotifyToast("Could not load saved albums: " + err.message, "err");
        }
        if (/not connected/i.test(err.message)) {
          loadSpotifyStatus();
        }
      })
      .finally(function () {
        state.spotify.loadingAlbums = false;
        renderSpotify();
      });
  }

  function openDetail(item) {
    if (!item || (item.type !== "playlist" && item.type !== "album") || !item.id) {
      return;
    }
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

    apiJSON(url, "GET")
      .then(function (data) {
        if (!state.spotify.detail || state.spotify.detail.item.uri !== item.uri) return;
        var tracks = Array.isArray(data.items) ? data.items : [];
        state.spotify.detail.tracks = tracks;
        state.spotify.detail.loading = false;
        var toCheck = [item].concat(tracks.slice(0, 39));
        checkSpotifyLibraryContains(toCheck);
        renderSpotify();
      })
      .catch(function (err) {
        if (!state.spotify.detail || state.spotify.detail.item.uri !== item.uri) return;
        state.spotify.detail.loading = false;
        if (err.status === 403) {
          state.spotify.detail.needsReauth = true;
          state.spotify.detail.error = "Spotify did not allow reading tracks for this " + item.type + ".";
        } else {
          state.spotify.detail.error = err.message;
        }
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
    apiJSON("/api/spotify/library/contains?uris=" + encodeURIComponent(uris.join(",")), "GET")
      .then(function (data) {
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
    if (btn) btn.disabled = true;
    return apiJSON("/api/spotify/library", "PUT", { uris: uris })
      .then(function (data) {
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
        return true;
      })
      .catch(function (err) {
        if (err.status === 403) {
          showSpotifyToast("Spotify library access requires reconnecting on the System page.", "err");
        } else {
          showSpotifyToast("Could not save to library: " + err.message, "err");
        }
        return false;
      })
      .finally(function () {
        if (btn) btn.disabled = false;
      });
  }

  function removeSpotifyFromLibrary(uris, btn, label) {
    if (btn) btn.disabled = true;
    return apiJSON("/api/spotify/library", "DELETE", { uris: uris })
      .then(function (data) {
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
        return true;
      })
      .catch(function (err) {
        if (err.status === 403) {
          showSpotifyToast("Spotify library access requires reconnecting on the System page.", "err");
        } else {
          showSpotifyToast("Could not remove from library: " + err.message, "err");
        }
        return false;
      })
      .finally(function () {
        if (btn) btn.disabled = false;
      });
  }

  function runSpotifySearch(query, type) {
    var q = (query || "").trim();
    if (!q) {
      showSpotifyToast("Enter a search term first.", "err");
      return;
    }
    state.spotify.searchQuery = q;
    state.spotify.searchType = type || "all";
    state.spotify.searching = true;
    state.spotify.searchPerformed = true;
    renderSpotify();
    var url = "/api/spotify/search?q=" + encodeURIComponent(q) + "&type=" + encodeURIComponent(state.spotify.searchType);
    apiJSON(url, "GET")
      .then(function (data) {
        state.spotify.searchResults = Array.isArray(data.items) ? data.items : [];
        checkSpotifyLibraryContains(state.spotify.searchResults);
      })
      .catch(function (err) {
        showSpotifyToast("Spotify search failed: " + err.message, "err");
      })
      .finally(function () {
        state.spotify.searching = false;
        renderSpotify();
      });
  }

  function triggerPlaySpotify(item, mode, btn) {
    var targetId = state.selectedSpeakerId;
    if (!targetId) {
      showSpotifyToast("Select a Sonos speaker or group first.", "err");
      return;
    }
    var origText = btn.textContent;
    btn.disabled = true;
    btn.textContent = mode === "queue" ? "Adding\u2026" : "Starting\u2026";
    apiJSON("/api/spotify/play", "POST", {
      speaker_id: targetId,
      uri: item.uri,
      title: item.name,
      mode: mode
    }).then(function () {
      var targetName = getGroupNameByCoordId(targetId);
      if (mode === "queue") {
        showSpotifyToast("Queued \"" + item.name + "\" on " + targetName + ".", "ok");
      } else if (mode === "shuffle") {
        showSpotifyToast("Shuffling \"" + item.name + "\" on " + targetName + ".", "ok");
        setTimeout(function () {
          loadState(false);
        }, 650);
      } else {
        showSpotifyToast("Playing \"" + item.name + "\" on " + targetName + ".", "ok");
        setTimeout(function () {
          loadState(false);
        }, 650);
      }
    }).catch(function (err) {
      showSpotifyToast("Sonos Spotify playback failed: " + err.message, "err");
    }).finally(function () {
      btn.disabled = !state.selectedSpeakerId;
      btn.textContent = origText;
    });
  }

  function triggerPlayLikedSongs(mode, btn) {
    var targetId = state.selectedSpeakerId;
    if (!targetId) {
      showSpotifyToast("Select a Sonos speaker or group first.", "err");
      return;
    }
    var origText = btn.textContent;
    state.spotify.playingLiked = true;
    btn.disabled = true;
    btn.textContent = "Starting\u2026";
    apiJSON("/api/spotify/play-liked", "POST", {
      speaker_id: targetId,
      mode: mode,
      shuffle: mode === "shuffle"
    }).then(function (data) {
      var targetName = getGroupNameByCoordId(targetId);
      var count = (data && data.count) || 0;
      var verb = mode === "shuffle" ? "Shuffling " : "Playing ";
      showSpotifyToast(verb + count + " liked song(s) on " + targetName + ".", "ok");
      setTimeout(function () {
        loadState(false);
      }, 650);
    }).catch(function (err) {
      showSpotifyToast("Could not play liked songs: " + err.message, "err");
    }).finally(function () {
      state.spotify.playingLiked = false;
      btn.textContent = origText;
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
    var row = document.createElement("div");
    row.className = "station-row";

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

    if (mode === "library") {
      var removeBtn = document.createElement("button");
      removeBtn.type = "button";
      removeBtn.className = "btn-sm";
      removeBtn.textContent = "Remove";
      removeBtn.addEventListener("click", function () {
        removeSpotifyFromLibrary([item.uri], removeBtn, item.name ? "\"" + item.name + "\"" : "item");
      });
      actions.appendChild(removeBtn);
    } else if (mode === "search" || mode === "home" || mode === "track") {
      var isSaved = !!state.spotify.savedMap[item.uri];
      var libBtn = document.createElement("button");
      libBtn.type = "button";
      libBtn.className = "btn-sm" + (isSaved ? " btn-saved" : "");
      libBtn.textContent = isSaved ? "In Library" : "+ Library";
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

    var queueBtn = document.createElement("button");
    queueBtn.type = "button";
    queueBtn.className = "btn-sm";
    queueBtn.textContent = "Queue";
    queueBtn.setAttribute("data-spotify-play-btn", "1");
    queueBtn.disabled = !state.selectedSpeakerId;
    queueBtn.addEventListener("click", function () {
      triggerPlaySpotify(item, "queue", queueBtn);
    });
    actions.appendChild(queueBtn);

    if (item.type === "playlist" || item.type === "album") {
      var shuffleBtn = document.createElement("button");
      shuffleBtn.type = "button";
      shuffleBtn.className = "btn-sm";
      shuffleBtn.textContent = "Shuffle";
      shuffleBtn.setAttribute("data-spotify-play-btn", "1");
      shuffleBtn.disabled = !state.selectedSpeakerId;
      shuffleBtn.addEventListener("click", function () {
        triggerPlaySpotify(item, "shuffle", shuffleBtn);
      });
      actions.appendChild(shuffleBtn);
    }

    var playBtn = document.createElement("button");
    playBtn.type = "button";
    playBtn.className = "btn-primary";
    playBtn.textContent = "Play";
    playBtn.setAttribute("data-spotify-play-btn", "1");
    playBtn.disabled = !state.selectedSpeakerId;
    playBtn.addEventListener("click", function () {
      triggerPlaySpotify(item, "play", playBtn);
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
      intro.textContent = "Spotify is not connected yet. Connect your Spotify Premium account on the System page to browse playlists, recents, top tracks, and play music on Sonos.";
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
    tabs.className = "stations-controls";

    [
      ["home", "Home"],
      ["playlists", "Playlists"],
      ["tracks", "Liked Songs"],
      ["albums", "Saved Albums"],
      ["search", "Search"]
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
          if (!state.spotify.topLoadedByRange[state.spotify.topRange] && !state.spotify.topNeedsReauth) {
            loadSpotifyTopTracks(state.spotify.topRange, false);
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
    rightCtrl.className = "stations-controls";

    var listContainer = document.createElement("div");
    listContainer.className = "stations-list";

    var isLibraryTab = !state.spotify.detail && (state.spotify.tab === "playlists" || state.spotify.tab === "tracks" || state.spotify.tab === "albums");
    if (isLibraryTab) {
      if (state.spotify.tab === "tracks") {
        var shuffleLikedBtn = document.createElement("button");
        shuffleLikedBtn.type = "button";
        shuffleLikedBtn.className = "btn-primary";
        shuffleLikedBtn.textContent = "Shuffle All";
        shuffleLikedBtn.setAttribute("data-spotify-liked-btn", "1");
        shuffleLikedBtn.disabled = !state.selectedSpeakerId || state.spotify.playingLiked || state.spotify.tracks.length === 0;
        shuffleLikedBtn.addEventListener("click", function () {
          triggerPlayLikedSongs("shuffle", shuffleLikedBtn);
        });

        var playLikedBtn = document.createElement("button");
        playLikedBtn.type = "button";
        playLikedBtn.textContent = "Play All";
        playLikedBtn.setAttribute("data-spotify-liked-btn", "1");
        playLikedBtn.disabled = !state.selectedSpeakerId || state.spotify.playingLiked || state.spotify.tracks.length === 0;
        playLikedBtn.addEventListener("click", function () {
          triggerPlayLikedSongs("play", playLikedBtn);
        });

        rightCtrl.appendChild(shuffleLikedBtn);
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

      var refreshBtn = document.createElement("button");
      refreshBtn.type = "button";
      refreshBtn.textContent = "Refresh";
      refreshBtn.disabled = state.spotify.loadingPlaylists || state.spotify.loadingTracks || state.spotify.loadingAlbums;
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

    if (state.spotify.tab === "search") {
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

      var searchBtn = document.createElement("button");
      searchBtn.type = "submit";
      searchBtn.className = "btn-primary";
      searchBtn.textContent = state.spotify.searching ? "Searching\u2026" : "Search";
      searchBtn.disabled = state.spotify.searching;

      searchForm.addEventListener("submit", function (e) {
        e.preventDefault();
        runSpotifySearch(searchInput.value, state.spotify.searchType);
      });

      searchForm.appendChild(searchInput);
      searchForm.appendChild(searchBtn);
      container.appendChild(searchForm);

      var typeBar = document.createElement("div");
      typeBar.className = "stations-controls";
      typeBar.style.marginBottom = "0.75rem";
      [["all", "All"], ["playlist", "Playlists"], ["album", "Albums"], ["track", "Tracks"]].forEach(function (pair) {
        var tb = document.createElement("button");
        tb.type = "button";
        tb.className = "btn-pill" + (state.spotify.searchType === pair[0] ? " active" : "");
        tb.textContent = pair[1];
        tb.addEventListener("click", function () {
          state.spotify.searchType = pair[0];
          if (state.spotify.searchQuery.trim()) {
            runSpotifySearch(state.spotify.searchQuery, pair[0]);
          } else {
            renderSpotify();
          }
        });
        typeBar.appendChild(tb);
      });
      container.appendChild(typeBar);

      renderSpotifySearchBody(listContainer);
    } else {
      renderSpotifyActiveTabBody(listContainer);
    }

    container.appendChild(listContainer);
  }

  function renderSpotifyHomeTab(container) {
    // Recently Played Section
    var recentSection = document.createElement("div");
    recentSection.className = "spotify-home-section";

    var recentHead = document.createElement("div");
    recentHead.className = "spotify-section-head";
    var recentTitle = document.createElement("h3");
    recentTitle.textContent = "Recently Played";
    recentHead.appendChild(recentTitle);

    var recentRefresh = document.createElement("button");
    recentRefresh.type = "button";
    recentRefresh.className = "btn-sm";
    recentRefresh.textContent = "Refresh";
    recentRefresh.disabled = state.spotify.loadingRecent;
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
      rlp.textContent = "Loading recently played tracks\u2026";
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
      remp.textContent = "No recently played tracks returned by Spotify yet.";
      rem.appendChild(remp);
      recentList.appendChild(rem);
    } else {
      state.spotify.recent.forEach(function (item) {
        recentList.appendChild(renderSpotifyItemRow(item, { mode: "home" }));
      });
    }
    recentSection.appendChild(recentList);
    container.appendChild(recentSection);

    // Top Tracks Section
    var topSection = document.createElement("div");
    topSection.className = "spotify-home-section";

    var topHead = document.createElement("div");
    topHead.className = "spotify-section-head";
    var topTitle = document.createElement("h3");
    topTitle.textContent = "Top Tracks";
    topHead.appendChild(topTitle);

    var topCtrl = document.createElement("div");
    topCtrl.className = "stations-controls";

    [
      ["short_term", "4 Weeks"],
      ["medium_term", "6 Months"],
      ["long_term", "All Time"]
    ].forEach(function (pair) {
      var rb = document.createElement("button");
      rb.type = "button";
      rb.className = "btn-pill" + (state.spotify.topRange === pair[0] ? " active" : "");
      rb.textContent = pair[1];
      rb.addEventListener("click", function () {
        state.spotify.topRange = pair[0];
        if (!state.spotify.topLoadedByRange[pair[0]] && !state.spotify.topNeedsReauth) {
          loadSpotifyTopTracks(pair[0], false);
        } else {
          renderSpotify();
        }
      });
      topCtrl.appendChild(rb);
    });

    var topRefresh = document.createElement("button");
    topRefresh.type = "button";
    topRefresh.className = "btn-sm";
    topRefresh.textContent = "Refresh";
    topRefresh.disabled = state.spotify.loadingTop;
    topRefresh.addEventListener("click", function () {
      loadSpotifyTopTracks(state.spotify.topRange, true);
    });
    topCtrl.appendChild(topRefresh);
    topHead.appendChild(topCtrl);
    topSection.appendChild(topHead);

    var curTop = state.spotify.topByRange[state.spotify.topRange] || [];
    var topList = document.createElement("div");
    topList.className = "stations-list";
    if (state.spotify.loadingTop && curTop.length === 0) {
      var tl = document.createElement("div");
      tl.className = "empty-state";
      var tlp = document.createElement("p");
      tlp.textContent = "Loading your top tracks\u2026";
      tl.appendChild(tlp);
      topList.appendChild(tl);
    } else if (state.spotify.topNeedsReauth) {
      topList.appendChild(renderReconnectBox("Reconnect your Spotify account on the System page to grant permission for Top Tracks."));
    } else if (state.spotify.topError && curTop.length === 0) {
      var te = document.createElement("div");
      te.className = "empty-state";
      var tep = document.createElement("p");
      tep.textContent = state.spotify.topError;
      te.appendChild(tep);
      topList.appendChild(te);
    } else if (curTop.length === 0) {
      var tem = document.createElement("div");
      tem.className = "empty-state";
      var temp = document.createElement("p");
      temp.textContent = "No top tracks found for this time range.";
      tem.appendChild(temp);
      topList.appendChild(tem);
    } else {
      curTop.forEach(function (item, idx) {
        topList.appendChild(renderSpotifyItemRow(item, { mode: "home", index: idx + 1 }));
      });
    }
    topSection.appendChild(topList);
    container.appendChild(topSection);
  }

  function renderDetailView(container) {
    var detail = state.spotify.detail;
    var item = detail.item;

    var navBar = document.createElement("div");
    navBar.className = "detail-nav";

    var backBtn = document.createElement("button");
    backBtn.type = "button";
    backBtn.className = "btn-sm";
    backBtn.textContent = "\u2190 Back";
    backBtn.addEventListener("click", function () {
      state.spotify.detail = null;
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

    var playBtn = document.createElement("button");
    playBtn.type = "button";
    playBtn.className = "btn-primary";
    playBtn.textContent = "Play";
    playBtn.setAttribute("data-spotify-play-btn", "1");
    playBtn.disabled = !state.selectedSpeakerId;
    playBtn.addEventListener("click", function () {
      triggerPlaySpotify(item, "play", playBtn);
    });

    var shuffleBtn = document.createElement("button");
    shuffleBtn.type = "button";
    shuffleBtn.textContent = "Shuffle";
    shuffleBtn.setAttribute("data-spotify-play-btn", "1");
    shuffleBtn.disabled = !state.selectedSpeakerId;
    shuffleBtn.addEventListener("click", function () {
      triggerPlaySpotify(item, "shuffle", shuffleBtn);
    });

    var queueBtn = document.createElement("button");
    queueBtn.type = "button";
    queueBtn.textContent = "Queue";
    queueBtn.setAttribute("data-spotify-play-btn", "1");
    queueBtn.disabled = !state.selectedSpeakerId;
    queueBtn.addEventListener("click", function () {
      triggerPlaySpotify(item, "queue", queueBtn);
    });

    var isSaved = !!state.spotify.savedMap[item.uri];
    var libBtn = document.createElement("button");
    libBtn.type = "button";
    libBtn.className = isSaved ? "btn-saved" : "";
    libBtn.textContent = isSaved ? "In Library" : "+ Library";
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
    actions.appendChild(libBtn);
    meta.appendChild(actions);
    header.appendChild(meta);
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
      listContainer.appendChild(renderSpotifyItemRow(entry.item, { mode: "track", index: entry.num }));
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
  els.btnRefreshState.addEventListener("click", function () {
    loadState(false);
  });

  els.btnRescanLan.addEventListener("click", function () {
    loadState(true).then(function () {
      if (state.speakers.length > 0 && state.stations.length === 0) {
        loadStations(true);
      }
    });
  });

  els.btnRefreshStations.addEventListener("click", function () {
    loadStations(true);
  });

  els.targetSelect.addEventListener("change", function () {
    selectTargetSpeaker(els.targetSelect.value);
  });

  if (els.spotifyTargetSelect) {
    els.spotifyTargetSelect.addEventListener("change", function () {
      selectTargetSpeaker(els.spotifyTargetSelect.value);
    });
  }

  els.stationFilter.addEventListener("input", function () {
    state.searchQuery = els.stationFilter.value;
    renderStations();
  });

  els.sourceButtons.forEach(function (btn) {
    btn.addEventListener("click", function () {
      state.sourceFilter = btn.getAttribute("data-source-filter") || "all";
      els.sourceButtons.forEach(function (other) {
        other.classList.toggle("active", other === btn);
      });
      renderStations();
    });
  });

  // Initial load & gentle background refresh
  handleSpotifyQueryNotifications();
  refreshHealth();
  loadState(false);
  loadStations(false);
  loadSpotifyStatus();

  setInterval(function () {
    if (document.hidden || state.editingGroupCoordId || state.loadingState) {
      return;
    }
    loadState(false);
  }, 15000);
})();
