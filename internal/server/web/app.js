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
    loadingStations: false
  };

  var volumeTimers = {};
  var toastTimer = null;

  var els = {
    statusDot: document.getElementById("status-dot"),
    statusText: document.getElementById("status-text"),
    sonosSummary: document.getElementById("sonos-summary"),
    sonosToast: document.getElementById("sonos-toast"),
    groupsList: document.getElementById("groups-list"),
    btnRefreshState: document.getElementById("btn-refresh-state"),
    btnRescanLan: document.getElementById("btn-rescan-lan"),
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

  function applyStatePayload(data) {
    state.speakers = Array.isArray(data.speakers) ? data.speakers : [];
    state.groups = Array.isArray(data.groups) ? data.groups : [];
    state.speakersMessage = data.message || "";
    syncSelectedTarget();
    renderSpeakersAndGroups();
    renderTargetSelect();
    renderStations();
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

  function renderTargetSelect() {
    populateTargetDropdown(els.targetSelect);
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
        saveStoredSpeakerId(state.selectedSpeakerId);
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
    saveStoredSpeakerId(state.selectedSpeakerId);
    renderSpeakersAndGroups();
    renderTargetSelect();
    renderStations();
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
  refreshHealth();
  loadState(false);
  loadStations(false);

  setInterval(function () {
    if (document.hidden || state.editingGroupCoordId || state.loadingState) {
      return;
    }
    loadState(false);
  }, 15000);
})();
