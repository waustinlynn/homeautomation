# AGENTS.md

Guidance for coding agents and contributors working in `/home/waust/repos/homeautomation`.

## 1. Project Overview & Hard Constraints

- **Target & Purpose:** Lightweight Go `1.25` home-automation web server running on a Raspberry Pi 5 (ARM64) on the home LAN, providing local Sonos speaker/group/station control and Spotify browsing/search/playback onto Sonos speakers.
- **CI/CD & Distribution:** Pushing to `main` runs `go vet` + `go test -race` and publishes multi-arch (`linux/arm64`, `linux/amd64`) Docker images to `ghcr.io/waustinlynn/homeautomation:latest`.
- **Zero External Go Dependencies:** `go.mod` must remain pure Go `1.25` stdlib unless explicitly agreed otherwise. `Dockerfile` copies only `go.mod` (no `go.sum`) and builds a static binary (`CGO_ENABLED=0`).
- **Hardened Container Runtime:**
  - Base image: `ghcr.io/devgianlu/go-librespot:v0.10.8` (Alpine-based multi-arch image bundling `/usr/bin/go-librespot` plus `lame` and `ca-certificates`).
  - `deploy/docker-compose.yml` enforces `read_only: true`, `network_mode: host`, `cap_drop: ALL`, `cap_add: NET_BIND_SERVICE` (for port `80`), and `no-new-privileges:true`.
  - Any writable runtime state (such as `SPOTIFY_TOKEN_FILE=/data/spotify-token.json` and Spotify Connect state/FIFO under `/data/librespot`) **must** live under `/data`, mounted from `./data:/data` (`/opt/homeautomation/data`).
- **Vanilla Embedded Frontend:** `internal/server/web/*` is embedded via `//go:embed web/*` in `internal/server/server.go` (no Node/bundler build step). Always render dynamic strings (speaker names, station titles, Spotify tracks/playlists, error messages) with `textContent` / DOM APIs—never `innerHTML`—to prevent XSS from UPnP or API metadata.

## 2. Repository Layout

- `cmd/server/main.go` — Entrypoint, env parsing, `sonos.NewManager` + `spotify.NewClient` + `connect.NewManager` wiring, graceful `SIGINT`/`SIGTERM` shutdown.
- `internal/connect/` — Zero-dep supervisor for `go-librespot` + `lame` MP3 stream hub (`stream.go`, `client.go`, `manager.go`, `types.go`).
- `internal/server/` — HTTP mux, `SonosService`, `SpotifyService`, and `ConnectService` interfaces, JSON/status error mapping (`sonos.go`, `spotify.go`, `connect.go`, `server.go`), and embedded UI (`web/index.html`, `web/system.html`, `web/style.css`, `web/app.js`, `web/system.js`).
- `internal/sonos/` — Zero-dep local Sonos client: SSDP multicast discovery (`ssdp.go`), UPnP/SOAP transport (`soap.go`), DIDL-Lite XML parsing (`didl.go`), speaker/group/station manager (`manager.go`), and Sonos Spotify UPnP playback (`spotify.go`).
- `internal/spotify/` — Zero-dep Spotify OAuth (Authorization Code + PKCE fallback) and Web API client (`client.go`, `types.go`).
- `deploy/` — `docker-compose.yml`, `install-pi.sh`, and `systemd/homeautomation-update.{service,timer}` (60s auto-updater).
- `.github/workflows/ci-publish.yml` — Test + multi-arch GHCR publish workflow.

## 3. HTTP Routes

- **Core & UI:**
  - `GET /{$}` — Rendered `index.html` dashboard
  - `GET /system` — Rendered `system.html` Spotify & Connect settings page
  - `GET /static/style.css`, `GET /static/app.js`, `GET /static/system.js` — Embedded static assets (`Cache-Control: no-cache`)
  - `GET /healthz` — JSON health/version/uptime
  - `GET /stream/spotify.mp3`, `HEAD /stream/spotify.mp3` — Live 320kbps CBR MP3 audio stream for Sonos playback
- **Sonos (`/api/sonos/*`):**
  - `GET /api/sonos/state`
  - `GET /api/sonos/stations`
  - `POST /api/sonos/play-station`
  - `POST /api/sonos/playback`
  - `POST /api/sonos/play-mode`
  - `POST /api/sonos/volume`
  - `POST /api/sonos/groups/join`
  - `POST /api/sonos/groups/ungroup`
  - `POST /api/sonos/groups/set`
- **Spotify & Connect (`/api/spotify/*`):**
  - `GET /api/spotify/status`
  - `GET /api/spotify/auth-url`
  - `GET /api/spotify/callback` (302 redirects to `/?spotify=connected` or `/?spotify_error=...`)
  - `POST /api/spotify/complete`
  - `POST /api/spotify/disconnect`
  - `GET /api/spotify/playlists`
  - `GET /api/spotify/search`
  - `POST /api/spotify/play`
  - `POST /api/spotify/play-liked`
  - `GET /api/spotify/connect/status`
  - `GET /api/spotify/connect/queue`
  - `POST /api/spotify/connect/pair`
  - `POST /api/spotify/connect/cancel-pair`
  - `POST /api/spotify/connect/disconnect`
  - `POST /api/spotify/connect/control`
  - `POST /api/spotify/connect/seek`
  - `POST /api/spotify/connect/mode`
  - `POST /api/spotify/connect/transfer`

## 4. Build, Test & Local Development Commands

```bash
# Run vet + race-enabled tests
make test                  # go vet ./... && go test -race -v ./...

# Syntax-check embedded browser JS
node --check internal/server/web/app.js

# Verify static ARM64 binary build (remove bin/ afterward if verifying before commit)
make build-arm64

# Run locally (auto-loads .env if present, defaults to PORT=8081)
make run

# Run locally in Docker with bundled go-librespot + lame (Spotify Connect & Autoplay)
make run-connect
```

**Local `.env` Gotcha:** `make run` auto-loads `.env` (if present) and defaults to `PORT=8081`, while `cmd/server/main.go` itself does not auto-load `.env`. Keep `.env` in plain `KEY=VALUE` format (no `export` prefix and no unnecessary quotes) so both Docker Compose `env_file` and `make run` parse it cleanly.

## 5. Environment Variables

| Variable | Default | Purpose |
| --- | --- | --- |
| `HOST` | `0.0.0.0` | HTTP bind address |
| `PORT` | `8080` (`80` in Pi compose) | HTTP listen port |
| `SONOS_SPEAKER_IPS` | _(empty)_ | Optional comma-separated seed IPs when SSDP UDP multicast is blocked |
| `SONOS_SPOTIFY_SID` | `0` (auto) | Pin Sonos Spotify service ID (skips `FV:2` auto-detection / `9`→`12` fallback) |
| `SONOS_SPOTIFY_SN` | `0` (auto) | Pin Sonos Spotify account serial number (`X_#Svc...-0-Token` when `0`) |
| `SPOTIFY_CLIENT_ID` | _(empty)_ | Spotify Developer App client ID (required to enable Spotify card) |
| `SPOTIFY_CLIENT_SECRET` | _(empty)_ | Optional client secret; if set uses Basic Auth Code flow, if empty uses PKCE |
| `SPOTIFY_REDIRECT_URI` | `http://127.0.0.1:<PORT>/api/spotify/callback` | OAuth callback URL (override on Pi when `PORT=80`) |
| `SPOTIFY_REFRESH_TOKEN` | _(empty)_ | Optional pre-seeded refresh token fallback when no token file exists |
| `SPOTIFY_TOKEN_FILE` | `.spotify-token.json` (`/data/spotify-token.json` in Pi compose) | Persistent OAuth token storage path (`0600`) |
| `SPOTIFY_CONNECT_ENABLED` | _(auto)_ | Enable/disable built-in `go-librespot` + MP3 stream bridge (`auto` enables when `go-librespot` and `lame` are in `PATH`) |
| `SPOTIFY_CONNECT_DEVICE_NAME` | `Home Automation` | Device name advertised via Spotify Connect / Zeroconf |
| `SPOTIFY_CONNECT_DATA_DIR` | `<token_dir>/librespot` (`.librespot` locally) | Writable directory for `go-librespot` `config.yml`, `credentials.json`, `state.json`, and `audio.fifo` |
| `SPOTIFY_CONNECT_API_PORT` | `3678` | Local loopback port for `go-librespot` REST API |
| `SPOTIFY_STREAM_URL` | _(auto)_ | Optional explicit HTTP URL override for Sonos stream playback (`/stream/spotify.mp3`) |

## 6. Operational & Integration Gotchas

### Raspberry Pi & Docker Deployment
- **Auto-updater only pulls images:** `homeautomation-update.timer` (`deploy/systemd/homeautomation-update.service`) runs `docker compose pull` + `up -d` in `/opt/homeautomation`. It does **not** update `/opt/homeautomation/docker-compose.yml` or systemd unit files. Whenever anything in `deploy/` changes, re-deploy `deploy/` and re-run `sudo bash ~/homeautomation-deploy/install-pi.sh` (which preserves `/opt/homeautomation/.env`).
- **Avoid nested `~/homeautomation-deploy/deploy/`:** Remove `~/homeautomation-deploy` on the Pi before running `scp -r deploy <user>@<host>:~/homeautomation-deploy`.
- **`docker restart` does not reload `.env`:** Container environment variables are baked at creation time. Always run `sudo docker compose -f /opt/homeautomation/docker-compose.yml up -d --force-recreate` (or `up -d`) after editing `.env`.
- **Pi `SPOTIFY_REDIRECT_URI` override:** Because Pi Compose sets `PORT=80`, `main.go` defaults `SPOTIFY_REDIRECT_URI` to `http://127.0.0.1:80/api/spotify/callback`, which Spotify's Dashboard often rejects or strips. Explicitly set `SPOTIFY_REDIRECT_URI=http://127.0.0.1:8080/api/spotify/callback` in `/opt/homeautomation/.env` and finish auth via the copy/paste callback flow.
- **File permissions & Docker build context:** Keep `/opt/homeautomation/.env` at `0600` and `/opt/homeautomation/data` at `0700`. Note `.dockerignore` excludes `*.md`, `deploy/`, `.github/`, `Makefile`, and `bin/`.

### Spotify OAuth & Web API (2025/2026 Rules)
- **Strict Redirect URI rules:** Spotify rejects `localhost`, plain `http://` LAN IPs / `.local` mDNS hostnames, and often `:80` / portless loopback URIs. Always use explicit loopback IP + non-80 port (`http://127.0.0.1:8080/api/spotify/callback`).
- **Do not combine PKCE with `Authorization: Basic`:** Spotify's `/api/token` rejects requests that include both Basic Auth and `code_verifier`. Use `Authorization: Basic` when `ClientSecret != ""`, and S256 PKCE when `ClientSecret == ""`.
- **Incognito / shared-account login UX:** Keep the authorization URL copyable (readonly input + Copy button, no forced automatic popup away from the dashboard) so users can sign in inside an incognito browser under a shared Spotify account and paste the final `http://127.0.0.1:...` redirect URL into **Complete Login**.
- **2026 Dev Mode API quirks:**
  - App owners must have Spotify Premium.
  - `/v1/search` is strictly capped at `limit=10` (values above `10` return HTTP `400`).
  - `/v1/me/playlists` and `/v1/search` JSON arrays can contain literal `null` entries—decode as pointer slices and guard against `nil`.
  - Playlist track counts may appear under `items.total` instead of `tracks.total`; support both.
- **Token lifecycle & safety:** Serialize token refreshes with `refreshMu`, persist rotated `refresh_token` values atomically (`0600`), clear invalid tokens on `invalid_grant`, treat read-only filesystem token write failures as non-fatal (`TokenPersisted: false`), and never log tokens, client secrets, or OAuth codes.

### Sonos Local UPnP / SOAP
- **Coordinator routing:** `PlayStation`, `PlaySpotify`, and `ControlPlayback` must target the group's **coordinator** speaker; `SetVolume` targets the individual speaker directly.
- **Spotify account link required:** Local UPnP Spotify playback (`PlaySpotify`) requires Spotify to be linked inside the official Sonos app so speakers can resolve `x-sonos-spotify` / `x-rincon-cpcontainer` URIs.
- **Service descriptor formula:** `serviceType = sid*256 + 7` (`sid=9` → `2311`, `sid=12` → `3079`), formatted as `SA_RINCON{serviceType}_X_#Svc{serviceType}-0-Token` (or `..._{sn}-0-Token` when `sn` is known). `Manager` auto-detects `sid`/`sn` from `FV:2` Sonos Favorites when present, otherwise probes `sid=9` → `sid=12` on `*SOAPError` and caches the working account.
- **XML double-escaping trap:** `addURIToQueue` / SOAP envelope marshaling already XML-escapes `EnqueuedURI` and `EnqueuedURIMetaData`. Do **not** pre-escape `&` inside the Sonos URI string itself—only XML-escape text nodes inside the DIDL-Lite XML payload.
- **Container vs. track URI formats:** Playlists (`1006206c`) and albums (`1004206c`) use `x-rincon-cpcontainer:...` with `flags=8300`; tracks (`00032020`) use `x-sonos-spotify:...` with `flags=8224`.
- **Multicast blocking:** SSDP (`239.255.255.250:1900`) requires `network_mode: host` on Linux/Pi and same-L2 multicast reachability; use `SONOS_SPEAKER_IPS` when multicast is filtered.

### HTTP Server & Testing
- **Request timeouts:** `server.NewServer` configures `ReadHeaderTimeout: 5s`, `ReadTimeout: 10s`, `WriteTimeout: 15s`, `IdleTimeout: 60s`. Keep outbound Sonos SOAP and Spotify HTTP calls bounded within those deadlines.
- **Static route registration:** Adding files under `internal/server/web/` requires registering a `GET /static/...` handler in `internal/server/server.go`.
- **Offline tests only:** All Go tests must remain completely offline using `httptest.Server` mocks (no real LAN SSDP/UPnP or live Spotify network calls).
