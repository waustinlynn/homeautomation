(function () {
  "use strict";

  var state = {
    speakers: [],
    groups: [],
    stations: [],
    selectedSpeakerId: "",
    editingGroupCoordId: "",
    sourceFilter: "all",
    searchQuery: "",
    speakersMessage: "",
    stationsMessage: "",
    loadingState: false,
    loadingStations: false,
    spotify: {
      status: null,
      tab: "playlists",
      playlists: [],
      playlistFilter: "",
      searchQuery: "",
      searchType: "all",
      searchResults: [],
      searchPerformed: false,
      loadingPlaylists: false,
      searching: false,
      authPending: false,
      authURL: ""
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
    targetSelect: document.getElementById("target-select"),
    spotifyStatusPill: document.getElementById("spotify-status-pill"),
    spotifyTargetSelect: document.getElementById("spotify-target-select"),
    btnSpotifyDisconnect: document.getElementById("btn-spotify-disconnect"),
    spotifyToast: document.getElementById("spotify-toast"),
    spotifyContent: document.getElementById("spotify-content"),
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
          throw new Error((data && data.error) || ("HTTP " + res.status));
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

  function applyStatePayload(data) {
    state.speakers = Array.isArray(data.speakers) ? data.speakers : [];
    state.groups = Array.isArray(data.groups) ? data.groups : [];
    state.speakersMessage = data.message || "";
    syncSelectedTarget();
    renderSpeakersAndGroups();
    renderTargetSelect();
    renderStations();
    renderSpotify();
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

  function triggerPlayback(speakerId, action) {
    return apiJSON("/api/sonos/playback", "POST", {
      speaker_id: speakerId,
      action: action
    }).then(function () {
      setTimeout(function () {
        loadState(false);
      }, 350);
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

  function renderTargetSelect() {
    populateTargetDropdown(els.targetSelect);
    populateTargetDropdown(els.spotifyTargetSelect);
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
        state.selectedSpeakerId = group.coordinator_id;
        renderSpeakersAndGroups();
        renderTargetSelect();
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

      [["play", "Play"], ["pause", "Pause"], ["stop", "Stop"]].forEach(function (pair) {
        var btn = document.createElement("button");
        btn.type = "button";
        btn.className = "btn-sm";
        btn.textContent = pair[1];
        btn.addEventListener("click", function (e) {
          e.stopPropagation();
          triggerPlayback(group.coordinator_id, pair[0]);
        });
        actions.appendChild(btn);
      });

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

      var art = document.createElement("div");
      art.className = "station-art";
      if (st.album_art_uri) {
        var img = document.createElement("img");
        img.src = st.album_art_uri;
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
      main.appendChild(art);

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

  function isLoopbackHost() {
    var h = (window.location.hostname || "").toLowerCase();
    return h === "127.0.0.1" || h === "::1" || h === "[::1]";
  }

  function loadSpotifyStatus() {
    return apiJSON("/api/spotify/status", "GET")
      .then(function (data) {
        state.spotify.status = data;
        if (data && data.connected) {
          state.spotify.authPending = false;
          state.spotify.authURL = "";
          renderSpotify();
          if (state.spotify.playlists.length === 0) {
            loadSpotifyPlaylists(false);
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

  function loadSpotifyPlaylists(forceRefresh) {
    if (state.spotify.loadingPlaylists) return Promise.resolve();
    state.spotify.loadingPlaylists = true;
    renderSpotify();
    var url = forceRefresh ? "/api/spotify/playlists?refresh=1" : "/api/spotify/playlists";
    return apiJSON(url, "GET")
      .then(function (data) {
        state.spotify.playlists = Array.isArray(data.items) ? data.items : [];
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
      })
      .catch(function (err) {
        showSpotifyToast("Spotify search failed: " + err.message, "err");
      })
      .finally(function () {
        state.spotify.searching = false;
        renderSpotify();
      });
  }

  function copyTextToClipboard(text, inputEl) {
    if (navigator.clipboard && navigator.clipboard.writeText) {
      return navigator.clipboard.writeText(text).then(function () {
        return true;
      }).catch(function () {
        if (inputEl) {
          inputEl.focus();
          inputEl.select();
        }
        return false;
      });
    }
    if (inputEl) {
      inputEl.focus();
      inputEl.select();
    }
    return Promise.resolve(false);
  }

  function startSpotifyConnect(btn, openWindow) {
    if (btn) btn.disabled = true;
    apiJSON("/api/spotify/auth-url", "GET")
      .then(function (data) {
        state.spotify.authPending = true;
        state.spotify.authURL = data.auth_url;
        renderSpotify();
        if (openWindow) {
          var opened = window.open(data.auth_url, "_blank", "noopener");
          if (!opened && isLoopbackHost()) {
            window.location.href = data.auth_url;
            return;
          }
          showSpotifyToast("Authorize Spotify in the opened tab (or copy the link below for incognito).", "ok");
        } else {
          copyTextToClipboard(data.auth_url).then(function (copied) {
            if (copied) {
              showSpotifyToast("Login link copied to clipboard. Paste it into an incognito window.", "ok");
            } else {
              showSpotifyToast("Login link generated below\u2014copy it into an incognito window.", "ok");
            }
          });
        }
      })
      .catch(function (err) {
        showSpotifyToast("Could not start Spotify login: " + err.message, "err");
      })
      .finally(function () {
        if (btn) btn.disabled = false;
      });
  }

  function completeSpotifyAuthFromURL(rawURL, btn) {
    var trimmed = (rawURL || "").trim();
    if (!trimmed) {
      showSpotifyToast("Paste the redirected callback URL first.", "err");
      return;
    }
    if (btn) btn.disabled = true;
    apiJSON("/api/spotify/complete", "POST", { callback_url: trimmed })
      .then(function (status) {
        state.spotify.status = status;
        state.spotify.authPending = false;
        state.spotify.authURL = "";
        showSpotifyToast("Connected Spotify" + (status.user_name ? " as " + status.user_name : "") + ".", "ok");
        if (status.message) {
          showSpotifyToast(status.message, "err");
        }
        renderSpotify();
        loadSpotifyPlaylists(true);
      })
      .catch(function (err) {
        showSpotifyToast("Could not complete Spotify connection: " + err.message, "err");
      })
      .finally(function () {
        if (btn) btn.disabled = false;
      });
  }

  function disconnectSpotify() {
    els.btnSpotifyDisconnect.disabled = true;
    apiJSON("/api/spotify/disconnect", "POST", {})
      .then(function (status) {
        state.spotify.status = status;
        state.spotify.playlists = [];
        state.spotify.searchResults = [];
        state.spotify.searchPerformed = false;
        state.spotify.authPending = false;
        state.spotify.authURL = "";
        showSpotifyToast("Disconnected Spotify.", "ok");
        renderSpotify();
      })
      .catch(function (err) {
        showSpotifyToast("Disconnect failed: " + err.message, "err");
      })
      .finally(function () {
        els.btnSpotifyDisconnect.disabled = false;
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
      } else {
        showSpotifyToast("Playing \"" + item.name + "\" on " + targetName + ".", "ok");
        setTimeout(function () {
          loadState(false);
        }, 650);
      }
    }).catch(function (err) {
      showSpotifyToast("Sonos Spotify playback failed: " + err.message, "err");
    }).finally(function () {
      btn.disabled = false;
      btn.textContent = origText;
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

  function renderSpotifyItemRow(item) {
    var row = document.createElement("div");
    row.className = "station-row";

    var main = document.createElement("div");
    main.className = "station-main";

    var art = document.createElement("div");
    art.className = "station-art";
    if (item.image_url) {
      var img = document.createElement("img");
      img.src = item.image_url;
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
    main.appendChild(art);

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

    meta.appendChild(sub);
    main.appendChild(meta);
    row.appendChild(main);

    var actions = document.createElement("div");
    actions.className = "spotify-item-actions";

    var queueBtn = document.createElement("button");
    queueBtn.type = "button";
    queueBtn.className = "btn-sm";
    queueBtn.textContent = "Queue";
    queueBtn.disabled = !state.selectedSpeakerId;
    queueBtn.addEventListener("click", function () {
      triggerPlaySpotify(item, "queue", queueBtn);
    });

    var playBtn = document.createElement("button");
    playBtn.type = "button";
    playBtn.className = "btn-primary";
    playBtn.textContent = "Play";
    playBtn.disabled = !state.selectedSpeakerId;
    playBtn.addEventListener("click", function () {
      triggerPlaySpotify(item, "play", playBtn);
    });

    actions.appendChild(queueBtn);
    actions.appendChild(playBtn);
    row.appendChild(actions);
    return row;
  }

  function renderSpotify() {
    var container = els.spotifyContent;
    if (!container) return;
    container.textContent = "";

    var st = state.spotify.status;
    if (!st) {
      els.spotifyStatusPill.textContent = "Checking\u2026";
      els.spotifyStatusPill.className = "pill muted";
      els.btnSpotifyDisconnect.classList.add("hidden");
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
      els.btnSpotifyDisconnect.classList.add("hidden");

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

      if (st.redirect_uri) {
        var p2 = document.createElement("p");
        p2.appendChild(document.createTextNode("Register this Redirect URI in your Spotify Developer Dashboard: "));
        var rc = document.createElement("code");
        rc.textContent = st.redirect_uri;
        p2.appendChild(rc);
        unconf.appendChild(p2);
      }

      container.appendChild(unconf);
      return;
    }

    if (!st.connected) {
      els.spotifyStatusPill.textContent = "Disconnected";
      els.spotifyStatusPill.className = "pill paused";
      els.btnSpotifyDisconnect.classList.add("hidden");

      var box = document.createElement("div");
      box.className = "empty-state";

      var intro = document.createElement("p");
      intro.textContent = "Connect your Spotify Premium account to browse playlists and search music for your Sonos groups.";
      box.appendChild(intro);

      if (st.redirect_uri) {
        var redir = document.createElement("p");
        redir.appendChild(document.createTextNode("Dashboard Redirect URI: "));
        var rCode = document.createElement("code");
        rCode.textContent = st.redirect_uri;
        redir.appendChild(rCode);
        box.appendChild(redir);
      }

      var authActions = document.createElement("div");
      authActions.className = "btn-group";

      var connectBtn = document.createElement("button");
      connectBtn.type = "button";
      connectBtn.className = "btn-primary";
      connectBtn.textContent = "Connect Spotify";
      connectBtn.addEventListener("click", function () {
        startSpotifyConnect(connectBtn, true);
      });

      var copyLinkBtn = document.createElement("button");
      copyLinkBtn.type = "button";
      copyLinkBtn.textContent = "Get / Copy Login Link";
      copyLinkBtn.addEventListener("click", function () {
        startSpotifyConnect(copyLinkBtn, false);
      });

      authActions.appendChild(connectBtn);
      authActions.appendChild(copyLinkBtn);
      box.appendChild(authActions);

      if (state.spotify.authURL) {
        var authLinkBox = document.createElement("div");
        authLinkBox.className = "spotify-manual-auth";

        var authLbl = document.createElement("label");
        authLbl.textContent = "Authorization URL (paste into an incognito window or another browser):";
        authLinkBox.appendChild(authLbl);

        var authRow = document.createElement("div");
        authRow.className = "spotify-manual-row";

        var authInput = document.createElement("input");
        authInput.type = "url";
        authInput.readOnly = true;
        authInput.value = state.spotify.authURL;
        authInput.setAttribute("aria-label", "Spotify authorization URL");
        authInput.addEventListener("click", function () {
          authInput.select();
        });

        var copyBtn = document.createElement("button");
        copyBtn.type = "button";
        copyBtn.className = "btn-sm";
        copyBtn.textContent = "Copy";
        copyBtn.addEventListener("click", function () {
          copyTextToClipboard(state.spotify.authURL, authInput).then(function (copied) {
            showSpotifyToast(copied ? "Authorization URL copied." : "URL selected\u2014press Ctrl+C / Cmd+C to copy.", "ok");
          });
        });

        var openBtn = document.createElement("button");
        openBtn.type = "button";
        openBtn.className = "btn-sm";
        openBtn.textContent = "Open";
        openBtn.addEventListener("click", function () {
          window.open(state.spotify.authURL, "_blank", "noopener");
        });

        authRow.appendChild(authInput);
        authRow.appendChild(copyBtn);
        authRow.appendChild(openBtn);
        authLinkBox.appendChild(authRow);

        var refreshAuthRow = document.createElement("div");
        refreshAuthRow.className = "btn-group";
        var refreshStatusBtn = document.createElement("button");
        refreshStatusBtn.type = "button";
        refreshStatusBtn.className = "btn-sm";
        refreshStatusBtn.textContent = "I\u2019ve Authorized \u2014 Refresh Status";
        refreshStatusBtn.addEventListener("click", function () {
          loadSpotifyStatus();
        });
        refreshAuthRow.appendChild(refreshStatusBtn);
        authLinkBox.appendChild(refreshAuthRow);

        box.appendChild(authLinkBox);
      }

      if (state.spotify.authPending || state.spotify.authURL || !isLoopbackHost()) {
        var manual = document.createElement("div");
        manual.className = "spotify-manual-auth";

        var lbl = document.createElement("label");
        lbl.textContent = "If the redirect couldn\u2019t reach this server directly, copy the final redirected http://127.0.0.1:\u2026 URL from the browser address bar and paste it here:";
        manual.appendChild(lbl);

        var row = document.createElement("div");
        row.className = "spotify-manual-row";

        var urlInput = document.createElement("input");
        urlInput.type = "url";
        urlInput.placeholder = "http://127.0.0.1:8080/api/spotify/callback?code=...&state=...";
        urlInput.setAttribute("aria-label", "Redirected Spotify callback URL");

        var completeBtn = document.createElement("button");
        completeBtn.type = "button";
        completeBtn.className = "btn-primary";
        completeBtn.textContent = "Complete Login";
        completeBtn.addEventListener("click", function () {
          completeSpotifyAuthFromURL(urlInput.value, completeBtn);
        });

        row.appendChild(urlInput);
        row.appendChild(completeBtn);
        manual.appendChild(row);
        box.appendChild(manual);
      }

      container.appendChild(box);
      return;
    }

    // Connected view
    els.spotifyStatusPill.textContent = st.user_name ? ("Connected \u00b7 " + st.user_name) : "Connected";
    els.spotifyStatusPill.className = "pill spotify";
    els.btnSpotifyDisconnect.classList.remove("hidden");

    var toolbar = document.createElement("div");
    toolbar.className = "stations-toolbar";

    var tabs = document.createElement("div");
    tabs.className = "stations-controls";

    [["playlists", "My Playlists"], ["search", "Search"]].forEach(function (pair) {
      var tabBtn = document.createElement("button");
      tabBtn.type = "button";
      tabBtn.className = "btn-pill" + (state.spotify.tab === pair[0] ? " active" : "");
      tabBtn.textContent = pair[1];
      tabBtn.addEventListener("click", function () {
        state.spotify.tab = pair[0];
        renderSpotify();
      });
      tabs.appendChild(tabBtn);
    });
    toolbar.appendChild(tabs);

    if (state.spotify.tab === "playlists") {
      var rightCtrl = document.createElement("div");
      rightCtrl.className = "stations-controls";

      var filterInput = document.createElement("input");
      filterInput.type = "search";
      filterInput.placeholder = "Filter playlists\u2026";
      filterInput.setAttribute("aria-label", "Filter Spotify playlists");
      filterInput.value = state.spotify.playlistFilter;
      filterInput.addEventListener("input", function () {
        state.spotify.playlistFilter = filterInput.value;
        renderSpotifyPlaylistsBody(listContainer);
      });

      var refreshBtn = document.createElement("button");
      refreshBtn.type = "button";
      refreshBtn.textContent = "Refresh";
      refreshBtn.disabled = state.spotify.loadingPlaylists;
      refreshBtn.addEventListener("click", function () {
        loadSpotifyPlaylists(true);
      });

      rightCtrl.appendChild(filterInput);
      rightCtrl.appendChild(refreshBtn);
      toolbar.appendChild(rightCtrl);
    }

    container.appendChild(toolbar);

    var listContainer = document.createElement("div");
    listContainer.className = "stations-list";

    if (state.spotify.tab === "playlists") {
      renderSpotifyPlaylistsBody(listContainer);
    } else {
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
    }

    container.appendChild(listContainer);
  }

  function renderSpotifyPlaylistsBody(listContainer) {
    listContainer.textContent = "";
    if (state.spotify.loadingPlaylists && state.spotify.playlists.length === 0) {
      var loading = document.createElement("div");
      loading.className = "empty-state";
      var lp = document.createElement("p");
      lp.textContent = "Loading your Spotify playlists\u2026";
      loading.appendChild(lp);
      listContainer.appendChild(loading);
      return;
    }

    var q = state.spotify.playlistFilter.trim().toLowerCase();
    var filtered = state.spotify.playlists.filter(function (it) {
      if (!q) return true;
      var hay = ((it.name || "") + " " + (it.subtitle || "")).toLowerCase();
      return hay.indexOf(q) !== -1;
    });

    if (filtered.length === 0) {
      var empty = document.createElement("div");
      empty.className = "empty-state";
      var ep = document.createElement("p");
      ep.textContent = state.spotify.playlists.length === 0
        ? "No Spotify playlists found on this account."
        : "No playlists match the filter.";
      empty.appendChild(ep);
      listContainer.appendChild(empty);
      return;
    }

    filtered.forEach(function (item) {
      listContainer.appendChild(renderSpotifyItemRow(item));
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
      pp.textContent = "Search Spotify for playlists, albums, or tracks to play or queue on Sonos.";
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
      listContainer.appendChild(renderSpotifyItemRow(item));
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
    state.selectedSpeakerId = els.targetSelect.value;
    renderSpeakersAndGroups();
    renderTargetSelect();
    renderStations();
    renderSpotify();
  });

  els.spotifyTargetSelect.addEventListener("change", function () {
    state.selectedSpeakerId = els.spotifyTargetSelect.value;
    renderSpeakersAndGroups();
    renderTargetSelect();
    renderStations();
    renderSpotify();
  });

  els.btnSpotifyDisconnect.addEventListener("click", function () {
    disconnectSpotify();
  });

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
