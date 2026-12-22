(function () {
  "use strict";

  var state = {
    status: null,
    authPending: false,
    authURL: "",
    disconnectingId: "",
    settingDefaultId: ""
  };

  var toastTimer = null;

  var els = {
    statusDot: document.getElementById("status-dot"),
    statusText: document.getElementById("status-text"),
    spotifyStatusPill: document.getElementById("system-spotify-status-pill"),
    spotifyToast: document.getElementById("system-spotify-toast"),
    spotifyContent: document.getElementById("system-spotify-content")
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

  function loadSpotifyStatus(clearAuthIfGrew) {
    var prevCount = (state.status && Array.isArray(state.status.accounts)) ? state.status.accounts.length : 0;
    return apiJSON("/api/spotify/status", "GET")
      .then(function (data) {
        state.status = data;
        var nextCount = (data && Array.isArray(data.accounts)) ? data.accounts.length : 0;
        if (clearAuthIfGrew && data && data.connected && (prevCount === 0 || nextCount > prevCount)) {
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

  function unlinkSpotifyAccount(accountId, label) {
    state.disconnectingId = accountId;
    render();
    apiJSON("/api/spotify/disconnect", "POST", { account_id: accountId })
      .then(function (status) {
        state.status = status;
        if (!status || !status.connected) {
          state.authPending = false;
          state.authURL = "";
        }
        showToast("Unlinked " + (label || accountId || "Spotify account") + ".", "ok");
      })
      .catch(function (err) {
        showToast("Unlink failed: " + err.message, "err");
      })
      .finally(function () {
        state.disconnectingId = "";
        render();
      });
  }

  function setDefaultSpotifyAccount(accountId, label) {
    state.settingDefaultId = accountId;
    render();
    apiJSON("/api/spotify/default-account", "POST", { account_id: accountId })
      .then(function (status) {
        state.status = status;
        showToast("Set " + (label || accountId) + " as default account.", "ok");
      })
      .catch(function (err) {
        showToast("Could not set default account: " + err.message, "err");
      })
      .finally(function () {
        state.settingDefaultId = "";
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
        loadSpotifyStatus(true);
      });
      refreshAuthRow.appendChild(refreshStatusBtn);
      if (state.status && state.status.connected) {
        var cancelAuthBtn = document.createElement("button");
        cancelAuthBtn.type = "button";
        cancelAuthBtn.className = "btn-sm";
        cancelAuthBtn.textContent = "Cancel";
        cancelAuthBtn.addEventListener("click", function () {
          state.authPending = false;
          state.authURL = "";
          render();
        });
        refreshAuthRow.appendChild(cancelAuthBtn);
      }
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
    var accounts = Array.isArray(st.accounts) && st.accounts.length > 0
      ? st.accounts
      : [{
        id: st.active_account_id || "default",
        user_name: st.user_name || "",
        default: true,
        token_persisted: !!st.token_persisted,
        library_enabled: !!st.library_enabled,
        history_enabled: !!st.history_enabled
      }];

    if (accounts.length > 1) {
      els.spotifyStatusPill.textContent = accounts.length + " Accounts Connected";
    } else {
      var singleName = accounts[0].user_name || accounts[0].id;
      els.spotifyStatusPill.textContent = singleName ? ("Connected \u00b7 " + singleName) : "Connected";
    }
    els.spotifyStatusPill.className = "pill spotify";

    var dl = document.createElement("dl");
    dl.className = "account-meta";
    addMetaItem(dl, "Auth Mode", st.auth_mode === "secret" ? "Client Secret" : "PKCE", false);
    if (st.redirect_uri) {
      addMetaItem(dl, "Redirect URI", st.redirect_uri, true);
    }
    container.appendChild(dl);

    var anyMissingScopes = false;
    var list = document.createElement("div");
    list.className = "spotify-accounts-list";

    accounts.forEach(function (acct) {
      var label = acct.user_name || acct.id || "Spotify user";
      var row = document.createElement("div");
      row.className = "spotify-account-row";

      var info = document.createElement("div");
      info.className = "spotify-account-info";

      var nameEl = document.createElement("div");
      nameEl.className = "spotify-account-name";
      nameEl.textContent = label;
      info.appendChild(nameEl);

      if (acct.user_name && acct.id && acct.user_name !== acct.id) {
        var idEl = document.createElement("div");
        idEl.className = "spotify-account-id";
        idEl.textContent = acct.id;
        info.appendChild(idEl);
      }

      var badges = document.createElement("div");
      badges.className = "spotify-account-badges";

      if (acct.default) {
        var defPill = document.createElement("span");
        defPill.className = "pill spotify";
        defPill.textContent = "Default";
        badges.appendChild(defPill);
      }

      if (!acct.token_persisted) {
        var memPill = document.createElement("span");
        memPill.className = "pill paused";
        memPill.textContent = "In Memory Only";
        badges.appendChild(memPill);
      }

      if (!acct.library_enabled || !acct.history_enabled) {
        anyMissingScopes = true;
        var reauthPill = document.createElement("span");
        reauthPill.className = "pill paused";
        reauthPill.textContent = "Reconnect Needed";
        badges.appendChild(reauthPill);
      } else {
        var readyPill = document.createElement("span");
        readyPill.className = "pill muted";
        readyPill.textContent = "Ready";
        badges.appendChild(readyPill);
      }

      info.appendChild(badges);
      row.appendChild(info);

      var rowActions = document.createElement("div");
      rowActions.className = "spotify-account-actions";

      if (!acct.default) {
        var isSetting = state.settingDefaultId === acct.id;
        var setDefBtn = document.createElement("button");
        setDefBtn.type = "button";
        setDefBtn.className = "btn-sm";
        setDefBtn.textContent = isSetting ? "Setting\u2026" : "Set Default";
        setDefBtn.disabled = !!state.settingDefaultId || !!state.disconnectingId;
        setDefBtn.addEventListener("click", function () {
          setDefaultSpotifyAccount(acct.id, label);
        });
        rowActions.appendChild(setDefBtn);
      }

      var isUnlinking = state.disconnectingId === acct.id;
      var unlinkBtn = document.createElement("button");
      unlinkBtn.type = "button";
      unlinkBtn.className = "btn-sm btn-danger";
      unlinkBtn.textContent = isUnlinking ? "Unlinking\u2026" : "Unlink";
      unlinkBtn.disabled = !!state.disconnectingId || !!state.settingDefaultId;
      unlinkBtn.addEventListener("click", function () {
        unlinkSpotifyAccount(acct.id, label);
      });
      rowActions.appendChild(unlinkBtn);

      row.appendChild(rowActions);
      list.appendChild(row);
    });
    container.appendChild(list);

    if (anyMissingScopes) {
      var notice = document.createElement("div");
      notice.className = "account-notice";
      notice.textContent = "One or more Spotify accounts are missing permissions for newer features. Re-authorize that account below to enable Liked Songs, Saved Albums, and Recently Played.";
      container.appendChild(notice);
    }

    var actions = document.createElement("div");
    actions.className = "account-actions";

    var addBtn = document.createElement("button");
    addBtn.type = "button";
    addBtn.className = "btn-primary";
    addBtn.textContent = "Add / Reconnect Account";
    addBtn.addEventListener("click", function () {
      startSpotifyConnect(addBtn, true);
    });

    var copyLinkBtn = document.createElement("button");
    copyLinkBtn.type = "button";
    copyLinkBtn.textContent = "Copy Login Link";
    copyLinkBtn.addEventListener("click", function () {
      startSpotifyConnect(copyLinkBtn, false);
    });

    actions.appendChild(addBtn);
    actions.appendChild(copyLinkBtn);
    container.appendChild(actions);

    if (state.authPending || state.authURL) {
      appendAuthPanels(container);
    }
  }

  refreshHealth();
  loadSpotifyStatus();
})();
