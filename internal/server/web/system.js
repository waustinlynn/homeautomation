(function () {
  "use strict";

  var state = {
    status: null,
    authPending: false,
    authURL: "",
    disconnecting: false,
    connect: null,
    connectBusy: false
  };

  var toastTimer = null;
  var connectToastTimer = null;
  var connectPollTimer = null;

  var els = {
    statusDot: document.getElementById("status-dot"),
    statusText: document.getElementById("status-text"),
    spotifyStatusPill: document.getElementById("system-spotify-status-pill"),
    spotifyToast: document.getElementById("system-spotify-toast"),
    spotifyContent: document.getElementById("system-spotify-content"),
    connectStatusPill: document.getElementById("system-connect-status-pill"),
    connectToast: document.getElementById("system-connect-toast"),
    connectContent: document.getElementById("system-connect-content")
  };

  function showToast(msg, kind) {
    if (!els.spotifyToast) return;
    if (toastTimer) {
      clearTimeout(toastTimer);
      toastTimer = null;
    }
    els.spotifyToast.textContent = msg;
    els.spotifyToast.className = "toast " + (kind === "err" ? "err" : "ok");
    toastTimer = setTimeout(function () {
      els.spotifyToast.className = "toast hidden";
    }, 5000);
  }

  function showConnectToast(msg, kind) {
    if (!els.connectToast) return;
    if (connectToastTimer) {
      clearTimeout(connectToastTimer);
      connectToastTimer = null;
    }
    els.connectToast.textContent = msg;
    els.connectToast.className = "toast " + (kind === "err" ? "err" : "ok");
    connectToastTimer = setTimeout(function () {
      els.connectToast.className = "toast hidden";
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

  function isLoopbackHost() {
    var h = (window.location.hostname || "").toLowerCase();
    return h === "127.0.0.1" || h === "::1" || h === "[::1]";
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

  function loadSpotifyStatus() {
    return apiJSON("/api/spotify/status", "GET")
      .then(function (data) {
        state.status = data;
        if (data && data.connected && data.library_enabled && data.history_enabled) {
          state.authPending = false;
          state.authURL = "";
        }
        render();
      })
      .catch(function (err) {
        state.status = {
          configured: false,
          connected: false,
          message: err.message
        };
        render();
      });
  }

  function startSpotifyConnect(btn, openWindow) {
    if (btn) btn.disabled = true;
    apiJSON("/api/spotify/auth-url", "GET")
      .then(function (data) {
        state.authPending = true;
        state.authURL = data.auth_url;
        render();
        if (openWindow) {
          var opened = window.open(data.auth_url, "_blank", "noopener");
          if (!opened && isLoopbackHost()) {
            window.location.href = data.auth_url;
            return;
          }
          showToast("Authorize Spotify in the opened tab (or copy the link below for incognito).", "ok");
        } else {
          copyTextToClipboard(data.auth_url).then(function (copied) {
            if (copied) {
              showToast("Login link copied to clipboard. Paste it into an incognito window.", "ok");
            } else {
              showToast("Login link generated below\u2014copy it into an incognito window.", "ok");
            }
          });
        }
      })
      .catch(function (err) {
        showToast("Could not start Spotify login: " + err.message, "err");
      })
      .finally(function () {
        if (btn) btn.disabled = false;
      });
  }

  function completeSpotifyAuthFromURL(rawURL, btn) {
    var trimmed = (rawURL || "").trim();
    if (!trimmed) {
      showToast("Paste the redirected callback URL first.", "err");
      return;
    }
    if (btn) btn.disabled = true;
    apiJSON("/api/spotify/complete", "POST", { callback_url: trimmed })
      .then(function (status) {
        state.status = status;
        state.authPending = false;
        state.authURL = "";
        showToast("Connected Spotify" + (status.user_name ? " as " + status.user_name : "") + ".", "ok");
        if (status.message) {
          showToast(status.message, "err");
        }
        render();
      })
      .catch(function (err) {
        showToast("Could not complete Spotify connection: " + err.message, "err");
      })
      .finally(function () {
        if (btn) btn.disabled = false;
      });
  }

  function unlinkSpotify() {
    state.disconnecting = true;
    render();
    apiJSON("/api/spotify/disconnect", "POST", {})
      .then(function (status) {
        state.status = status;
        state.authPending = false;
        state.authURL = "";
        showToast("Unlinked Spotify.", "ok");
      })
      .catch(function (err) {
        showToast("Unlink failed: " + err.message, "err");
      })
      .finally(function () {
        state.disconnecting = false;
        render();
      });
  }

  function appendAuthPanels(parent) {
    if (state.authURL) {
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
      authInput.value = state.authURL;
      authInput.setAttribute("aria-label", "Spotify authorization URL");
      authInput.addEventListener("click", function () {
        authInput.select();
      });

      var copyBtn = document.createElement("button");
      copyBtn.type = "button";
      copyBtn.className = "btn-sm";
      copyBtn.textContent = "Copy";
      copyBtn.addEventListener("click", function () {
        copyTextToClipboard(state.authURL, authInput).then(function (copied) {
          showToast(copied ? "Authorization URL copied." : "URL selected\u2014press Ctrl+C / Cmd+C to copy.", "ok");
        });
      });

      var openBtn = document.createElement("button");
      openBtn.type = "button";
      openBtn.className = "btn-sm";
      openBtn.textContent = "Open";
      openBtn.addEventListener("click", function () {
        window.open(state.authURL, "_blank", "noopener");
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

      parent.appendChild(authLinkBox);
    }

    if (state.authPending || state.authURL || !isLoopbackHost()) {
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
      parent.appendChild(manual);
    }
  }

  function addMetaItem(dl, label, value, isCode) {
    var wrap = document.createElement("div");
    var dt = document.createElement("dt");
    dt.textContent = label;
    var dd = document.createElement("dd");
    if (isCode) {
      var code = document.createElement("code");
      code.textContent = value;
      dd.appendChild(code);
    } else {
      dd.textContent = value;
    }
    wrap.appendChild(dt);
    wrap.appendChild(dd);
    dl.appendChild(wrap);
  }

  function render() {
    var container = els.spotifyContent;
    if (!container) return;
    container.textContent = "";

    var st = state.status;
    if (!st) {
      els.spotifyStatusPill.textContent = "Checking\u2026";
      els.spotifyStatusPill.className = "pill muted";
      var loadingBox = document.createElement("div");
      loadingBox.className = "empty-state";
      var lp = document.createElement("p");
      lp.textContent = "Loading Spotify account status\u2026";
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

      var box = document.createElement("div");
      box.className = "empty-state";

      var intro = document.createElement("p");
      intro.textContent = "Connect your Spotify Premium account to browse playlists, manage your library, and search music for your Sonos groups.";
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

      appendAuthPanels(box);
      container.appendChild(box);
      return;
    }

    // Connected view
    els.spotifyStatusPill.textContent = st.user_name ? ("Connected \u00b7 " + st.user_name) : "Connected";
    els.spotifyStatusPill.className = "pill spotify";

    var dl = document.createElement("dl");
    dl.className = "account-meta";
    addMetaItem(dl, "Account", st.user_name || "Connected Spotify user", false);
    addMetaItem(dl, "Auth Mode", st.auth_mode === "secret" ? "Client Secret" : "PKCE", false);
    addMetaItem(dl, "Token Storage", st.token_persisted ? "Persisted to disk" : "In memory only", false);
    addMetaItem(dl, "Library Access", st.library_enabled ? "Enabled" : "Reconnect required", false);
    addMetaItem(dl, "Recents & Top Tracks", st.history_enabled ? "Enabled" : "Reconnect required", false);
    if (st.redirect_uri) {
      addMetaItem(dl, "Redirect URI", st.redirect_uri, true);
    }
    container.appendChild(dl);

    if (!st.library_enabled || !st.history_enabled) {
      var notice = document.createElement("div");
      notice.className = "account-notice";
      notice.textContent = "Your current Spotify login is missing permissions for newer features. Reconnect Spotify below to enable Liked Songs, Saved Albums, Recently Played, and Top Tracks.";
      container.appendChild(notice);
    }

    var actions = document.createElement("div");
    actions.className = "account-actions";

    var reconnectBtn = document.createElement("button");
    reconnectBtn.type = "button";
    reconnectBtn.className = "btn-primary";
    reconnectBtn.textContent = "Reconnect Spotify";
    reconnectBtn.addEventListener("click", function () {
      startSpotifyConnect(reconnectBtn, true);
    });

    var copyReconnectBtn = document.createElement("button");
    copyReconnectBtn.type = "button";
    copyReconnectBtn.textContent = "Copy Reconnect Link";
    copyReconnectBtn.addEventListener("click", function () {
      startSpotifyConnect(copyReconnectBtn, false);
    });

    var unlinkBtn = document.createElement("button");
    unlinkBtn.type = "button";
    unlinkBtn.className = "btn-danger";
    unlinkBtn.textContent = state.disconnecting ? "Unlinking\u2026" : "Unlink Spotify";
    unlinkBtn.disabled = state.disconnecting;
    unlinkBtn.addEventListener("click", function () {
      unlinkSpotify();
    });

    actions.appendChild(reconnectBtn);
    actions.appendChild(copyReconnectBtn);
    actions.appendChild(unlinkBtn);
    container.appendChild(actions);

    if (state.authPending || state.authURL) {
      appendAuthPanels(container);
    }
  }

  refreshHealth();
  loadSpotifyStatus();
  loadConnectStatus();

  function stopConnectPolling() {
    if (connectPollTimer) {
      clearInterval(connectPollTimer);
      connectPollTimer = null;
    }
  }

  function ensureConnectPolling() {
    if (connectPollTimer) return;
    connectPollTimer = setInterval(function () {
      if (document.hidden) return;
      loadConnectStatus();
    }, 2500);
  }

  function loadConnectStatus() {
    return apiJSON("/api/spotify/connect/status", "GET")
      .then(function (data) {
        state.connect = data;
        if (data && data.enabled && data.pairing && !data.authenticated) {
          ensureConnectPolling();
        } else {
          stopConnectPolling();
        }
        renderConnect();
      })
      .catch(function (err) {
        stopConnectPolling();
        state.connect = {
          enabled: false,
          message: err.message
        };
        renderConnect();
      });
  }

  function startConnectPairing() {
    state.connectBusy = true;
    renderConnect();
    apiJSON("/api/spotify/connect/pair", "POST", {})
      .then(function (auth) {
        if (!state.connect) state.connect = { enabled: true };
        state.connect.pairing = auth;
        ensureConnectPolling();
        showConnectToast("Pairing code ready. Open the link below in incognito and approve access.", "ok");
      })
      .catch(function (err) {
        showConnectToast("Could not start Connect pairing: " + err.message, "err");
      })
      .finally(function () {
        state.connectBusy = false;
        loadConnectStatus();
      });
  }

  function cancelConnectPairing() {
    state.connectBusy = true;
    renderConnect();
    apiJSON("/api/spotify/connect/cancel-pair", "POST", {})
      .then(function (st) {
        stopConnectPolling();
        state.connect = st;
        showConnectToast("Cancelled pairing.", "ok");
      })
      .catch(function (err) {
        showConnectToast("Could not cancel pairing: " + err.message, "err");
      })
      .finally(function () {
        state.connectBusy = false;
        renderConnect();
      });
  }

  function disconnectConnect() {
    state.connectBusy = true;
    renderConnect();
    apiJSON("/api/spotify/connect/disconnect", "POST", {})
      .then(function (st) {
        stopConnectPolling();
        state.connect = st;
        showConnectToast("Unpaired Spotify Connect player.", "ok");
      })
      .catch(function (err) {
        showConnectToast("Could not unpair Connect player: " + err.message, "err");
      })
      .finally(function () {
        state.connectBusy = false;
        renderConnect();
      });
  }

  function renderConnect() {
    var container = els.connectContent;
    if (!container || !els.connectStatusPill) return;
    container.textContent = "";

    var st = state.connect;
    if (!st) {
      els.connectStatusPill.textContent = "Checking\u2026";
      els.connectStatusPill.className = "pill muted";
      var lpBox = document.createElement("div");
      lpBox.className = "empty-state";
      var lp = document.createElement("p");
      lp.textContent = "Loading Spotify Connect player status\u2026";
      lpBox.appendChild(lp);
      container.appendChild(lpBox);
      return;
    }

    if (!st.enabled) {
      els.connectStatusPill.textContent = "Unavailable";
      els.connectStatusPill.className = "pill muted";
      var unBox = document.createElement("div");
      unBox.className = "empty-state";
      var up = document.createElement("p");
      up.textContent = st.message || "Spotify Connect requires go-librespot and lame in the container runtime.";
      unBox.appendChild(up);
      container.appendChild(unBox);
      return;
    }

    if (!st.authenticated) {
      var isPairing = !!(st.pairing && st.pairing.code);
      els.connectStatusPill.textContent = isPairing ? "Pairing\u2026" : "Not Paired";
      els.connectStatusPill.className = "pill paused";

      var dl = document.createElement("dl");
      dl.className = "account-meta";
      addMetaItem(dl, "Device Name", st.device_name || "Home Automation", false);
      addMetaItem(dl, "Daemon", st.running ? "Running" : "Starting\u2026", false);
      addMetaItem(dl, "Autoplay", "Enabled", false);
      container.appendChild(dl);

      if (isPairing) {
        var pairBox = document.createElement("div");
        pairBox.className = "spotify-manual-auth";

        var codeWrap = document.createElement("div");
        codeWrap.className = "pairing-code-box";
        var codeLabel = document.createElement("span");
        codeLabel.className = "pairing-code-label";
        codeLabel.textContent = "Pairing Code";
        var codeVal = document.createElement("code");
        codeVal.className = "pairing-code-value";
        codeVal.textContent = st.pairing.code;
        codeWrap.appendChild(codeLabel);
        codeWrap.appendChild(codeVal);
        pairBox.appendChild(codeWrap);

        var urlLbl = document.createElement("label");
        urlLbl.textContent = "Open this URL (use an incognito window for your shared family account) and approve pairing:";
        pairBox.appendChild(urlLbl);

        var urlRow = document.createElement("div");
        urlRow.className = "spotify-manual-row";

        var urlInput = document.createElement("input");
        urlInput.type = "url";
        urlInput.readOnly = true;
        urlInput.value = st.pairing.url;
        urlInput.setAttribute("aria-label", "Spotify Connect pairing URL");
        urlInput.addEventListener("click", function () {
          urlInput.select();
        });

        var copyBtn = document.createElement("button");
        copyBtn.type = "button";
        copyBtn.className = "btn-sm";
        copyBtn.textContent = "Copy";
        copyBtn.addEventListener("click", function () {
          copyTextToClipboard(st.pairing.url, urlInput).then(function (copied) {
            showConnectToast(copied ? "Pairing URL copied." : "URL selected\u2014press Ctrl+C / Cmd+C to copy.", "ok");
          });
        });

        var openBtn = document.createElement("button");
        openBtn.type = "button";
        openBtn.className = "btn-sm btn-primary";
        openBtn.textContent = "Open";
        openBtn.addEventListener("click", function () {
          window.open(st.pairing.url, "_blank", "noopener");
        });

        urlRow.appendChild(urlInput);
        urlRow.appendChild(copyBtn);
        urlRow.appendChild(openBtn);
        pairBox.appendChild(urlRow);

        var pairActions = document.createElement("div");
        pairActions.className = "btn-group";
        var cancelBtn = document.createElement("button");
        cancelBtn.type = "button";
        cancelBtn.className = "btn-sm";
        cancelBtn.textContent = "Cancel Pairing";
        cancelBtn.disabled = state.connectBusy;
        cancelBtn.addEventListener("click", function () {
          cancelConnectPairing();
        });
        pairActions.appendChild(cancelBtn);
        pairBox.appendChild(pairActions);
        container.appendChild(pairBox);
      } else {
        var box = document.createElement("div");
        box.className = "empty-state";

        var p1 = document.createElement("p");
        p1.textContent = "Pair the built-in Spotify Connect player once with your shared family account to enable Spotify Autoplay, live queue management, and track scrubbing.";
        box.appendChild(p1);

        var p2 = document.createElement("p");
        p2.textContent = "You can pair with a code below, or open the official Spotify app on the shared account and select \"" + (st.device_name || "Home Automation") + "\" under Connect devices.";
        box.appendChild(p2);

        var pairBtn = document.createElement("button");
        pairBtn.type = "button";
        pairBtn.className = "btn-primary";
        pairBtn.textContent = state.connectBusy ? "Starting Pairing\u2026" : "Pair with Code (spotify.com/pair)";
        pairBtn.disabled = state.connectBusy;
        pairBtn.addEventListener("click", function () {
          startConnectPairing();
        });
        box.appendChild(pairBtn);
        container.appendChild(box);
      }
      return;
    }

    // Paired & Ready
    els.connectStatusPill.textContent = st.username ? ("Ready \u00b7 " + st.username) : "Ready";
    els.connectStatusPill.className = "pill spotify";

    var meta = document.createElement("dl");
    meta.className = "account-meta";
    addMetaItem(meta, "Account", st.username || "Paired Spotify user", false);
    addMetaItem(meta, "Device Name", st.device_name || "Home Automation", false);
    addMetaItem(meta, "Autoplay", "Enabled", false);
    addMetaItem(meta, "Active Sonos Streams", String(st.stream_listeners || 0), false);
    if (st.track && st.track.name) {
      var artists = Array.isArray(st.track.artist_names) ? st.track.artist_names.join(", ") : "";
      addMetaItem(meta, "Loaded Track", artists ? (st.track.name + " \u2014 " + artists) : st.track.name, false);
    }
    container.appendChild(meta);

    var actions = document.createElement("div");
    actions.className = "account-actions";

    var unpairBtn = document.createElement("button");
    unpairBtn.type = "button";
    unpairBtn.className = "btn-danger";
    unpairBtn.textContent = state.connectBusy ? "Unpairing\u2026" : "Unpair Connect Player";
    unpairBtn.disabled = state.connectBusy;
    unpairBtn.addEventListener("click", function () {
      disconnectConnect();
    });
    actions.appendChild(unpairBtn);
    container.appendChild(actions);
  }
})();
