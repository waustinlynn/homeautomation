(function () {
  "use strict";

  var state = {
    available: false,
    audioBackend: "",
    adapters: [],
    devices: [],
    message: "",
    selectedAdapterId: "",
    audioOnlyNearby: true,
    loading: false,
    scanBusy: false,
    powerBusy: false,
    busyAddress: "",
    busyAction: ""
  };

  var toastTimer = null;
  var pollTimer = null;
  var volumeTimers = {};
  var pendingVolumes = {};
  var localVolumes = {};
  var volumeSeq = {};
  var volumeUpdatedAt = {};

  function hasPendingVolume() {
    return Object.keys(pendingVolumes).length > 0;
  }

  function setLocalDeviceVolume(address, vol) {
    state.devices.forEach(function (dev) {
      if (dev.address === address) {
        dev.volume = vol;
      }
    });
  }

  var els = {
    statusPill: document.getElementById("bt-status-pill"),
    adapterSelect: document.getElementById("bt-adapter-select"),
    scanBtn: document.getElementById("btn-bt-scan"),
    refreshBtn: document.getElementById("btn-bt-refresh"),
    toast: document.getElementById("bt-toast"),
    content: document.getElementById("bt-content")
  };

  if (!els.content) {
    return;
  }

  function showToast(msg, kind) {
    if (!els.toast) return;
    if (toastTimer) {
      clearTimeout(toastTimer);
      toastTimer = null;
    }
    els.toast.textContent = msg;
    els.toast.className = "toast " + (kind === "err" ? "err" : "ok");
    toastTimer = setTimeout(function () {
      els.toast.className = "toast hidden";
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

  function deviceDisplayName(dev) {
    return (dev && (dev.alias || dev.name || dev.address)) || "Unknown device";
  }

  function sortDevices(devices) {
    return devices.slice().sort(function (a, b) {
      var rankA = a.connected ? 0 : (a.paired ? 1 : 2);
      var rankB = b.connected ? 0 : (b.paired ? 1 : 2);
      if (rankA !== rankB) return rankA - rankB;
      var nameA = deviceDisplayName(a).toLowerCase();
      var nameB = deviceDisplayName(b).toLowerCase();
      if (nameA !== nameB) return nameA < nameB ? -1 : 1;
      return (a.address || "").localeCompare(b.address || "");
    });
  }

  function getSelectedAdapter() {
    if (!state.adapters || state.adapters.length === 0) return null;
    for (var i = 0; i < state.adapters.length; i += 1) {
      if (state.adapters[i].id === state.selectedAdapterId) {
        return state.adapters[i];
      }
    }
    return state.adapters[0];
  }

  function anyAdapterDiscovering() {
    if (!state.adapters) return false;
    for (var i = 0; i < state.adapters.length; i += 1) {
      if (state.adapters[i].discovering) return true;
    }
    return false;
  }

  function applyState(data, fetchStartedAt) {
    state.available = Boolean(data && data.available);
    state.audioBackend = (data && data.audio_backend) || "";
    state.adapters = (data && Array.isArray(data.adapters)) ? data.adapters : [];
    state.devices = (data && Array.isArray(data.devices)) ? data.devices : [];
    state.devices.forEach(function (dev) {
      var addr = dev.address;
      if (!addr) return;
      if (pendingVolumes[addr] !== undefined) {
        dev.volume = pendingVolumes[addr];
      } else if (fetchStartedAt && volumeUpdatedAt[addr] && fetchStartedAt < volumeUpdatedAt[addr] && localVolumes[addr] !== undefined) {
        dev.volume = localVolumes[addr];
      } else if (typeof dev.volume === "number") {
        localVolumes[addr] = dev.volume;
      }
    });
    state.message = (data && data.message) || "";

    if (state.adapters.length > 0) {
      var found = false;
      for (var i = 0; i < state.adapters.length; i += 1) {
        if (state.adapters[i].id === state.selectedAdapterId) {
          found = true;
          break;
        }
      }
      if (!found) {
        state.selectedAdapterId = state.adapters[0].id;
      }
    } else {
      state.selectedAdapterId = "";
    }

    schedulePoll();
    render();
  }

  function schedulePoll() {
    if (pollTimer) {
      clearTimeout(pollTimer);
      pollTimer = null;
    }
    var delayMs = anyAdapterDiscovering() ? 2000 : 10000;
    pollTimer = setTimeout(function () {
      if (document.hidden || state.loading || state.scanBusy || state.powerBusy || state.busyAddress || hasPendingVolume()) {
        schedulePoll();
        return;
      }
      loadState(true);
    }, delayMs);
  }

  function loadState(silent) {
    if (state.loading) return Promise.resolve();
    state.loading = true;
    if (!silent && els.refreshBtn) {
      els.refreshBtn.classList.add("is-spinning");
      els.refreshBtn.disabled = true;
    }
    var fetchStartedAt = Date.now();
    return apiJSON("/api/bluetooth/state", "GET")
      .then(function (data) {
        applyState(data, fetchStartedAt);
      })
      .catch(function (err) {
        if (!silent) {
          showToast("Bluetooth refresh failed: " + err.message, "err");
        }
        state.available = false;
        state.adapters = [];
        state.devices = [];
        state.message = err.message || "Bluetooth bridge is unreachable.";
        schedulePoll();
        render();
      })
      .finally(function () {
        state.loading = false;
        if (els.refreshBtn) {
          els.refreshBtn.classList.remove("is-spinning");
          els.refreshBtn.disabled = false;
        }
      });
  }

  function toggleScan() {
    if (!state.available || state.scanBusy) return;
    var adapter = getSelectedAdapter();
    if (!adapter) return;
    var action = adapter.discovering ? "stop" : "start";
    state.scanBusy = true;
    renderHeaderControls();

    apiJSON("/api/bluetooth/scan", "POST", {
      action: action,
      adapter_id: adapter.id,
      duration_seconds: 15
    })
      .then(function (data) {
        applyState(data);
        showToast(action === "start" ? "Scanning for nearby Bluetooth devices…" : "Bluetooth scan stopped.", "ok");
      })
      .catch(function (err) {
        showToast("Scan failed: " + err.message, "err");
      })
      .finally(function () {
        state.scanBusy = false;
        renderHeaderControls();
      });
  }

  function setAdapterPower(powered) {
    var adapter = getSelectedAdapter();
    if (!adapter || state.powerBusy) return;
    state.powerBusy = true;
    render();

    apiJSON("/api/bluetooth/adapter/power", "POST", {
      adapter_id: adapter.id,
      powered: powered
    })
      .then(function (data) {
        applyState(data);
        showToast(powered ? "Bluetooth adapter turned on." : "Bluetooth adapter turned off.", "ok");
      })
      .catch(function (err) {
        showToast("Adapter power update failed: " + err.message, "err");
      })
      .finally(function () {
        state.powerBusy = false;
        render();
      });
  }

  function runDeviceAction(address, adapterID, actionName, endpoint, payload, successMsg) {
    if (state.busyAddress) return;
    state.busyAddress = address;
    state.busyAction = actionName;
    render();

    var body = payload || { address: address, adapter_id: adapterID || "" };
    apiJSON(endpoint, "POST", body)
      .then(function (data) {
        state.busyAddress = "";
        state.busyAction = "";
        applyState(data);
        showToast(successMsg, "ok");
      })
      .catch(function (err) {
        state.busyAddress = "";
        state.busyAction = "";
        render();
        showToast(err.message, "err");
      });
  }

  function sendVolumeUpdate(address, volume, muted, seq) {
    var body = { address: address };
    if (volume !== null && volume !== undefined) {
      body.volume = volume;
    }
    if (muted !== null && muted !== undefined) {
      body.muted = muted;
    }
    var reqStartedAt = Date.now();
    apiJSON("/api/bluetooth/volume", "POST", body)
      .then(function (data) {
        if (seq !== undefined && volumeSeq[address] === seq) {
          delete pendingVolumes[address];
          volumeUpdatedAt[address] = Date.now();
        }
        if (!hasPendingVolume()) {
          applyState(data, reqStartedAt);
        }
      })
      .catch(function (err) {
        if (seq !== undefined && volumeSeq[address] === seq) {
          delete pendingVolumes[address];
          delete localVolumes[address];
          delete volumeUpdatedAt[address];
        }
        showToast("Volume update failed: " + err.message, "err");
        if (seq !== undefined) {
          loadState(true);
        }
      });
  }

  function scheduleVolumeUpdate(address, volume) {
    volume = Math.max(0, Math.min(100, Math.round(volume)));
    var seq = (volumeSeq[address] || 0) + 1;
    volumeSeq[address] = seq;
    pendingVolumes[address] = volume;
    localVolumes[address] = volume;
    volumeUpdatedAt[address] = Date.now();
    setLocalDeviceVolume(address, volume);

    if (volumeTimers[address]) {
      clearTimeout(volumeTimers[address]);
    }
    volumeTimers[address] = setTimeout(function () {
      delete volumeTimers[address];
      sendVolumeUpdate(address, volume, null, seq);
    }, 180);
  }

  function renderHeaderControls() {
    var adapters = state.adapters || [];
    var devices = state.devices || [];
    var selected = getSelectedAdapter();
    var connectedCount = 0;
    for (var i = 0; i < devices.length; i += 1) {
      if (devices[i].connected) connectedCount += 1;
    }

    if (els.statusPill) {
      if (!state.available) {
        els.statusPill.textContent = "Unavailable";
        els.statusPill.className = "pill muted";
      } else if (anyAdapterDiscovering()) {
        els.statusPill.textContent = "Scanning…";
        els.statusPill.className = "pill";
      } else if (selected && !selected.powered) {
        els.statusPill.textContent = "Powered off";
        els.statusPill.className = "pill paused";
      } else if (connectedCount > 0) {
        els.statusPill.textContent = connectedCount + " connected";
        els.statusPill.className = "pill playing";
      } else {
        els.statusPill.textContent = "Ready";
        els.statusPill.className = "pill muted";
      }
    }

    if (els.adapterSelect) {
      if (state.available && adapters.length > 1) {
        els.adapterSelect.classList.remove("hidden");
        els.adapterSelect.textContent = "";
        adapters.forEach(function (ad) {
          var opt = document.createElement("option");
          opt.value = ad.id;
          opt.textContent = ad.alias || ad.name || ad.id;
          if (ad.id === state.selectedAdapterId) {
            opt.selected = true;
          }
          els.adapterSelect.appendChild(opt);
        });
      } else {
        els.adapterSelect.classList.add("hidden");
      }
    }

    if (els.scanBtn) {
      var canScan = state.available && selected && selected.powered && !state.scanBusy && !state.powerBusy;
      els.scanBtn.disabled = !canScan;
      if (state.scanBusy) {
        els.scanBtn.textContent = (selected && selected.discovering) ? "Stopping…" : "Starting…";
      } else if (selected && selected.discovering) {
        els.scanBtn.textContent = "Stop Scan";
        els.scanBtn.classList.add("btn-primary");
      } else {
        els.scanBtn.textContent = "Scan";
        els.scanBtn.classList.remove("btn-primary");
      }
    }
  }

  function appendBadge(container, text, extraClass) {
    var pill = document.createElement("span");
    pill.className = "pill " + (extraClass || "muted");
    pill.textContent = text;
    container.appendChild(pill);
  }

  function busyButtonText(action, fallback) {
    switch (action) {
      case "pair":
        return "Pairing…";
      case "connect":
        return "Connecting…";
      case "disconnect":
        return "Disconnecting…";
      case "remove":
        return "Removing…";
      default:
        return fallback;
    }
  }

  function buildDeviceRow(dev, multiAdapter) {
    var row = document.createElement("div");
    row.className = "bt-device-row" + (dev.connected ? " is-connected" : "");

    var top = document.createElement("div");
    top.className = "bt-device-top";

    var main = document.createElement("div");
    main.className = "bt-device-main";

    var titleLine = document.createElement("div");
    titleLine.className = "bt-device-title-line";

    var nameEl = document.createElement("span");
    nameEl.className = "bt-device-name";
    nameEl.textContent = deviceDisplayName(dev);
    titleLine.appendChild(nameEl);

    if (dev.connected) {
      appendBadge(titleLine, "Connected", "playing");
    } else if (dev.paired) {
      appendBadge(titleLine, "Paired", "muted");
    }
    if (dev.battery_percent !== undefined && dev.battery_percent !== null) {
      appendBadge(titleLine, "Battery " + dev.battery_percent + "%", "muted");
    }
    if (multiAdapter && dev.adapter_id) {
      appendBadge(titleLine, dev.adapter_id, "muted");
    }
    main.appendChild(titleLine);

    var meta = document.createElement("div");
    meta.className = "bt-device-meta";
    var metaParts = [dev.address];
    if (dev.is_audio) {
      metaParts.push("Audio");
    }
    if (!dev.paired && dev.rssi !== undefined && dev.rssi !== null) {
      metaParts.push("Signal " + dev.rssi + " dBm");
    }
    meta.textContent = metaParts.join(" · ");
    main.appendChild(meta);

    top.appendChild(main);

    var actions = document.createElement("div");
    actions.className = "bt-device-actions";

    var isBusy = state.busyAddress === dev.address;
    var anyBusy = Boolean(state.busyAddress);

    if (dev.connected) {
      var disconnectBtn = document.createElement("button");
      disconnectBtn.type = "button";
      disconnectBtn.className = "btn-sm";
      disconnectBtn.disabled = anyBusy;
      disconnectBtn.textContent = isBusy && state.busyAction === "disconnect"
        ? busyButtonText("disconnect", "Disconnect")
        : "Disconnect";
      disconnectBtn.addEventListener("click", function () {
        runDeviceAction(
          dev.address,
          dev.adapter_id,
          "disconnect",
          "/api/bluetooth/disconnect",
          null,
          "Disconnected " + deviceDisplayName(dev) + "."
        );
      });
      actions.appendChild(disconnectBtn);

      var forgetConnectedBtn = document.createElement("button");
      forgetConnectedBtn.type = "button";
      forgetConnectedBtn.className = "btn-sm btn-danger";
      forgetConnectedBtn.disabled = anyBusy;
      forgetConnectedBtn.textContent = isBusy && state.busyAction === "remove"
        ? busyButtonText("remove", "Forget")
        : "Forget";
      forgetConnectedBtn.addEventListener("click", function () {
        runDeviceAction(
          dev.address,
          dev.adapter_id,
          "remove",
          "/api/bluetooth/remove",
          null,
          "Forgot " + deviceDisplayName(dev) + "."
        );
      });
      actions.appendChild(forgetConnectedBtn);
    } else if (dev.paired) {
      var connectBtn = document.createElement("button");
      connectBtn.type = "button";
      connectBtn.className = "btn-sm btn-primary";
      connectBtn.disabled = anyBusy;
      connectBtn.textContent = isBusy && state.busyAction === "connect"
        ? busyButtonText("connect", "Connect")
        : "Connect";
      connectBtn.addEventListener("click", function () {
        runDeviceAction(
          dev.address,
          dev.adapter_id,
          "connect",
          "/api/bluetooth/connect",
          null,
          "Connected " + deviceDisplayName(dev) + "."
        );
      });
      actions.appendChild(connectBtn);

      var forgetBtn = document.createElement("button");
      forgetBtn.type = "button";
      forgetBtn.className = "btn-sm btn-danger";
      forgetBtn.disabled = anyBusy;
      forgetBtn.textContent = isBusy && state.busyAction === "remove"
        ? busyButtonText("remove", "Forget")
        : "Forget";
      forgetBtn.addEventListener("click", function () {
        runDeviceAction(
          dev.address,
          dev.adapter_id,
          "remove",
          "/api/bluetooth/remove",
          null,
          "Forgot " + deviceDisplayName(dev) + "."
        );
      });
      actions.appendChild(forgetBtn);
    } else {
      var pairBtn = document.createElement("button");
      pairBtn.type = "button";
      pairBtn.className = "btn-sm btn-primary";
      pairBtn.disabled = anyBusy;
      pairBtn.textContent = isBusy && state.busyAction === "pair"
        ? busyButtonText("pair", "Pair & Connect")
        : "Pair & Connect";
      pairBtn.addEventListener("click", function () {
        runDeviceAction(
          dev.address,
          dev.adapter_id || state.selectedAdapterId,
          "pair",
          "/api/bluetooth/pair",
          {
            address: dev.address,
            adapter_id: dev.adapter_id || state.selectedAdapterId,
            connect: true
          },
          "Paired and connected " + deviceDisplayName(dev) + "."
        );
      });
      actions.appendChild(pairBtn);
    }

    top.appendChild(actions);
    row.appendChild(top);

    if (dev.connected && (dev.sink_name || (dev.volume !== undefined && dev.volume !== null))) {
      var volRow = document.createElement("div");
      volRow.className = "bt-volume-row";

      var volWrap = document.createElement("div");
      volWrap.className = "volume-wrap bt-volume-wrap";

      var volLbl = document.createElement("span");
      volLbl.className = "bt-volume-label";
      volLbl.textContent = "Volume";

      var devName = deviceDisplayName(dev);
      var hasVol = typeof dev.volume === "number";
      var curVol = hasVol ? Math.max(0, Math.min(100, Math.round(dev.volume))) : 0;

      var decBtn = document.createElement("button");
      decBtn.type = "button";
      decBtn.className = "volume-btn";
      decBtn.textContent = "\u2212";
      decBtn.setAttribute("aria-label", "Decrease " + devName + " volume");
      decBtn.title = "Decrease volume";
      decBtn.disabled = !hasVol || curVol <= 0;

      var bar = document.createElement("div");
      bar.className = "volume-bar";
      bar.setAttribute("role", "progressbar");
      bar.setAttribute("aria-valuemin", "0");
      bar.setAttribute("aria-valuemax", "100");
      bar.setAttribute("aria-label", "Volume for " + devName);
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
      incBtn.setAttribute("aria-label", "Increase " + devName + " volume");
      incBtn.title = "Increase volume";
      incBtn.disabled = !hasVol || curVol >= 100;

      var valLabel = document.createElement("span");
      valLabel.className = "volume-val";
      valLabel.textContent = hasVol ? (curVol + "%") : "--";

      function stepVolume(delta) {
        if (!hasVol) return;
        var nextVol = Math.max(0, Math.min(100, curVol + delta));
        if (nextVol === curVol) return;
        curVol = nextVol;
        fill.style.width = curVol + "%";
        bar.setAttribute("aria-valuenow", String(curVol));
        valLabel.textContent = curVol + "%";
        decBtn.disabled = curVol <= 0;
        incBtn.disabled = curVol >= 100;
        scheduleVolumeUpdate(dev.address, curVol);
      }

      decBtn.addEventListener("click", function () {
        stepVolume(-1);
      });
      incBtn.addEventListener("click", function () {
        stepVolume(1);
      });

      volWrap.appendChild(volLbl);
      volWrap.appendChild(decBtn);
      volWrap.appendChild(bar);
      volWrap.appendChild(incBtn);
      volWrap.appendChild(valLabel);

      var muteBtn = document.createElement("button");
      muteBtn.type = "button";
      muteBtn.className = "btn-sm" + (dev.muted ? " btn-toggle-active" : "");
      muteBtn.textContent = dev.muted ? "Unmute" : "Mute";
      muteBtn.addEventListener("click", function () {
        sendVolumeUpdate(dev.address, null, !dev.muted);
      });

      volRow.appendChild(volWrap);
      volRow.appendChild(muteBtn);
      row.appendChild(volRow);
    }

    return row;
  }

  function render() {
    renderHeaderControls();

    var container = els.content;
    container.textContent = "";

    if (!state.available) {
      var empty = document.createElement("div");
      empty.className = "empty-state";
      var p = document.createElement("p");
      p.textContent = state.message || "Bluetooth bridge is not connected.";
      empty.appendChild(p);
      container.appendChild(empty);
      return;
    }

    var selectedAdapter = getSelectedAdapter();
    if (!selectedAdapter) {
      var noAdapter = document.createElement("div");
      noAdapter.className = "empty-state";
      var noAdapterP = document.createElement("p");
      noAdapterP.textContent = "No Bluetooth adapter found on this host.";
      noAdapter.appendChild(noAdapterP);
      container.appendChild(noAdapter);
      return;
    }

    if (!selectedAdapter.powered) {
      var offBox = document.createElement("div");
      offBox.className = "empty-state bt-power-box";
      var offMsg = document.createElement("p");
      offMsg.textContent = "Bluetooth adapter (" + (selectedAdapter.alias || selectedAdapter.id) + ") is powered off.";
      offBox.appendChild(offMsg);

      var powerOnBtn = document.createElement("button");
      powerOnBtn.type = "button";
      powerOnBtn.className = "btn-primary";
      powerOnBtn.disabled = state.powerBusy;
      powerOnBtn.textContent = state.powerBusy ? "Turning On…" : "Turn Bluetooth On";
      powerOnBtn.addEventListener("click", function () {
        setAdapterPower(true);
      });
      offBox.appendChild(powerOnBtn);
      container.appendChild(offBox);
      return;
    }

    var sorted = sortDevices(state.devices);
    var knownDevices = [];
    var nearbyDevices = [];
    for (var i = 0; i < sorted.length; i += 1) {
      if (sorted[i].paired || sorted[i].connected) {
        knownDevices.push(sorted[i]);
      } else {
        nearbyDevices.push(sorted[i]);
      }
    }

    var multiAdapter = state.adapters.length > 1;

    var knownSection = document.createElement("div");
    knownSection.className = "bt-section";

    var knownHead = document.createElement("div");
    knownHead.className = "bt-section-head";
    var knownTitle = document.createElement("h3");
    knownTitle.textContent = "Paired & Connected";
    knownHead.appendChild(knownTitle);
    if (state.audioBackend) {
      appendBadge(knownHead, state.audioBackend, "muted");
    }
    knownSection.appendChild(knownHead);

    if (knownDevices.length === 0) {
      var noneKnown = document.createElement("div");
      noneKnown.className = "bt-empty-inline";
      noneKnown.textContent = "No paired Bluetooth speakers yet. Put a speaker in pairing mode and click Scan.";
      knownSection.appendChild(noneKnown);
    } else {
      var knownList = document.createElement("div");
      knownList.className = "bt-device-list";
      knownDevices.forEach(function (dev) {
        knownList.appendChild(buildDeviceRow(dev, multiAdapter));
      });
      knownSection.appendChild(knownList);
    }
    container.appendChild(knownSection);

    if (selectedAdapter.discovering || nearbyDevices.length > 0) {
      var nearbySection = document.createElement("div");
      nearbySection.className = "bt-section";

      var nearbyHead = document.createElement("div");
      nearbyHead.className = "bt-section-head";

      var nearbyTitle = document.createElement("h3");
      nearbyTitle.textContent = "Nearby Devices";
      nearbyHead.appendChild(nearbyTitle);

      var filterLabel = document.createElement("label");
      filterLabel.className = "bt-filter-toggle";
      var filterCheck = document.createElement("input");
      filterCheck.type = "checkbox";
      filterCheck.checked = state.audioOnlyNearby;
      filterCheck.addEventListener("change", function () {
        state.audioOnlyNearby = filterCheck.checked;
        render();
      });
      var filterText = document.createElement("span");
      filterText.textContent = "Audio devices only";
      filterLabel.appendChild(filterCheck);
      filterLabel.appendChild(filterText);
      nearbyHead.appendChild(filterLabel);

      nearbySection.appendChild(nearbyHead);

      var filteredNearby = nearbyDevices.filter(function (dev) {
        return !state.audioOnlyNearby || dev.is_audio;
      });

      if (filteredNearby.length === 0) {
        var noneNearby = document.createElement("div");
        noneNearby.className = "bt-empty-inline";
        if (selectedAdapter.discovering) {
          noneNearby.textContent = state.audioOnlyNearby
            ? "Scanning for nearby Bluetooth audio devices…"
            : "Scanning for nearby Bluetooth devices…";
        } else {
          noneNearby.textContent = "No nearby audio devices found. Uncheck \"Audio devices only\" to show all discovered devices.";
        }
        nearbySection.appendChild(noneNearby);
      } else {
        var nearbyList = document.createElement("div");
        nearbyList.className = "bt-device-list";
        filteredNearby.forEach(function (dev) {
          nearbyList.appendChild(buildDeviceRow(dev, multiAdapter));
        });
        nearbySection.appendChild(nearbyList);
      }

      container.appendChild(nearbySection);
    }
  }

  if (els.adapterSelect) {
    els.adapterSelect.addEventListener("change", function () {
      state.selectedAdapterId = els.adapterSelect.value;
      render();
    });
  }

  if (els.scanBtn) {
    els.scanBtn.addEventListener("click", toggleScan);
  }

  if (els.refreshBtn) {
    els.refreshBtn.addEventListener("click", function () {
      loadState(false);
    });
  }

  document.addEventListener("visibilitychange", function () {
    if (!document.hidden && !state.loading && !state.busyAddress && !hasPendingVolume()) {
      loadState(true);
    }
  });

  loadState(false);
})();
