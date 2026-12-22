# Home Automation

Lightweight Go web server for a Raspberry Pi 5 (4 GB, ARM64) on your home LAN, with embedded HTML, zero external Go dependencies for v1, automatic multi-arch builds to GitHub Container Registry (GHCR), and automatic zero-idle-RAM updates on the Pi via Docker Compose + a `systemd` timer.

## Stack

- **Backend & Web Server:** Go (`net/http`, `embed.FS`, `html/template`, `log/slog`) compiled to a static `linux/arm64` binary in a `distroless/static-debian12` image (~10 MB).
- **CI/CD:** GitHub Actions (`.github/workflows/ci-publish.yml`) runs `go vet` + `go test -race` and pushes `ghcr.io/waustinlynn/homeautomation:latest` on every push to `main`.
- **Raspberry Pi Auto-Deploy:** Docker Compose (`network_mode: host`, `PORT=80`) + a `systemd` timer (`homeautomation-update.timer`) that checks GHCR every 60 seconds and applies updates cleanly.

## Local Development

Run locally on port `8081` (loads `.env` automatically if present):

```bash
make run
# Visit http://localhost:8081 and http://localhost:8081/healthz
```

Run checks and tests:

```bash
make test
```

## GitHub Setup (First Push)

Make sure the public repository `https://github.com/waustinlynn/homeautomation` exists on GitHub, then initialize and push from this directory:

```bash
git init -b main
git add .
git commit -m "Initial homeautomation v1 scaffold"
git remote add origin https://github.com/waustinlynn/homeautomation.git
git push -u origin main
```

> **Important (GHCR Package Visibility):**
> After the first `CI and Publish` GitHub Actions workflow completes, check your GitHub profile under **Packages → `homeautomation` → Package settings** and ensure its visibility is set to **Public**. Once public, the Raspberry Pi can pull images without any credentials or tokens.

## One-Time Raspberry Pi 5 Setup

Copy the `deploy/` directory from your dev machine to the Pi over SSH and run `install-pi.sh`:

```bash
scp -r deploy <pi-user>@<pi-hostname>.local:~/homeautomation-deploy
ssh <pi-user>@<pi-hostname>.local 'sudo bash ~/homeautomation-deploy/install-pi.sh'
```

The installer:
1. Installs Docker Engine + Docker Compose plugin if not already present.
2. Installs Bluetooth & PipeWire host packages (`bluez`, `pipewire`, `pipewire-pulse`, `wireplumber`, `libspa-0.2-bluetooth`, `pulseaudio-utils`, `python3-dbus`, `python3-gi`, `rfkill`), enables user lingering + PipeWire, and configures `homeautomation-bt-bridge.service` over `/opt/homeautomation/run/bt-bridge.sock`.
3. Places `docker-compose.yml` in `/opt/homeautomation/`.
4. Installs and starts `homeautomation-update.timer` (pulls GHCR every 60s and prunes old images).
5. Pulls `ghcr.io/waustinlynn/homeautomation:latest` and starts the container on port `80`.

*(Note: Because `homeautomation-update.timer` only pulls updated container images, re-copy `deploy/` and re-run `sudo bash ~/homeautomation-deploy/install-pi.sh` whenever `deploy/` changes such as the Bluetooth bridge setup. It preserves `/opt/homeautomation/.env`.)*

*(If your Pi has `ufw` enabled, allow port 80 on your local subnet: `sudo ufw allow from 192.168.0.0/16 to any port 80 proto tcp`.)*

## Configuration & Secrets (Raspberry Pi)

Store API credentials and other environment variables in a root-only `.env` file on the Pi at `/opt/homeautomation/.env`. Compose loads it automatically if present (`required: false`), keeps it out of GitHub (`.env` is in `.gitignore`), and preserves it across image updates and `install-pi.sh` re-runs.

```bash
sudo install -m 600 /dev/null /opt/homeautomation/.env
sudo nano /opt/homeautomation/.env
```

Use plain `KEY=VALUE` lines (no `export` keyword, and avoid quotes unless a value contains spaces or special characters):

```env
SPOTIFY_CLIENT_ID=...
# Optional (recommended for Authorization Code flow; leave unset for PKCE):
SPOTIFY_CLIENT_SECRET=...
# Optional (defaults to http://127.0.0.1:<PORT>/api/spotify/callback):
# SPOTIFY_REDIRECT_URI=http://127.0.0.1:80/api/spotify/callback
# Optional comma-separated Sonos speaker IPs if UDP multicast discovery is blocked:
# SONOS_SPEAKER_IPS=192.168.1.50
```

Apply changes immediately (or wait up to 60 seconds for `homeautomation-update.timer`):

```bash
sudo docker compose -f /opt/homeautomation/docker-compose.yml up -d
```

## Sonos Control

The server discovers Sonos speakers directly on your LAN via SSDP multicast (`network_mode: host` on the Pi) and `ZoneGroupTopology` on port `1400`—no cloud API or extra dependencies required:

- **Stations:** Populated from your **Sonos Favorites** (`FV:2`) and **My Radio Stations** (`R:0/0`) saved in the Sonos app.
- **Speaker & Group Control:** Select any speaker or group as the playback target, trigger stations, control play/pause/stop and per-speaker volume, and group or ungroup rooms.
- **Multicast Fallback:** If UDP multicast (`239.255.255.250:1900`) is blocked across subnets/VLANs, set `SONOS_SPEAKER_IPS=192.168.1.50` (one or more comma-separated speaker IPs) in `/opt/homeautomation/.env` or your local environment.

## Bluetooth Speakers

Manage Bluetooth speakers directly from the **Bluetooth Speakers** card on the dashboard:

- **Scan, Pair & Connect:** Scan for nearby devices (filtered to audio devices by default), pair with auto-accept BlueZ agent (`Trusted=true`), connect/disconnect, and forget paired devices.
- **Volume & Mute:** Adjust per-speaker PipeWire audio volume (`0–100%`) and mute state for connected Bluetooth speakers.
- **Multi-Adapter Ready:** Automatically exposes an adapter selector if you attach a second USB Bluetooth dongle alongside the Pi 5's built-in radio.
- **Host Bridge Socket:** The hardened container talks to the host `homeautomation-bt-bridge.service` over `BT_BRIDGE_SOCKET` (`/run/homeautomation/bt-bridge.sock` in Compose). For local non-Docker testing, you can run `python3 deploy/bt-bridge/bt-bridge.py` and set `BT_BRIDGE_SOCKET` in `.env`.

## Spotify Integration

Browse your **My Playlists** and search Spotify playlists, albums, and tracks (`limit=10` per search), then **Play** or **Queue** them directly on any Sonos speaker or group via local UPnP:

1. **Spotify App Setup:** In the [Spotify Developer Dashboard](https://developer.spotify.com/dashboard), create an app using a **Spotify Premium** account (required by Spotify Web API rules) and add the exact loopback Redirect URI matching your server port:
   - Raspberry Pi (`PORT=80`): `http://127.0.0.1:80/api/spotify/callback`
   - Local dev (`PORT=8080`): `http://127.0.0.1:8080/api/spotify/callback`
   *(Note: Spotify rejects `localhost` and plain `http://` LAN IPs—always use `127.0.0.1` with an explicit port.)*
2. **Server Env Vars:** Set `SPOTIFY_CLIENT_ID` (and optionally `SPOTIFY_CLIENT_SECRET` for standard Auth Code flow; if omitted, PKCE is used automatically) in `/opt/homeautomation/.env` or your shell environment.
3. **Connecting from Another Device on Your LAN:** Click **Connect Spotify** in the UI. When accessing the dashboard from `http://raspberrypi.local` or a LAN IP, approve access in the Spotify tab, then copy the final redirected `http://127.0.0.1:...` URL from your browser's address bar and paste it into **Complete Login**. The server persists the refresh token to `/opt/homeautomation/data/spotify-token.json` (`0600`) across container restarts (or you can pre-seed `SPOTIFY_REFRESH_TOKEN` in `.env`).
4. **Multiple Household Accounts:** You can connect multiple Spotify Premium accounts (allowlisted under the same Spotify Developer App) from **System** using **Add / Reconnect Account** (or **Copy Login Link** for another user's browser/incognito window), set a server default account, or unlink individual accounts. When more than one account is connected, an **Account** selector appears in the Spotify card header so each browser/device can independently choose its active account (persisted in `localStorage`).
5. **Sonos Playback Requirement:** Link your Spotify account inside the official Sonos mobile/desktop app so speakers can resolve `x-sonos-spotify` / `x-rincon-cpcontainer` URIs. The server auto-detects Sonos's Spotify service ID (`sid`) and account serial (`sn`) from Sonos Favorites when available (falling back to `sid=9` / `sid=12`), or you can pin them with `SONOS_SPOTIFY_SID` and `SONOS_SPOTIFY_SN`.

## Accessing on Your Home Network

From any device on your home Wi-Fi/LAN, open:

- `http://<pi-hostname>.local` (e.g., `http://raspberrypi.local`)
- or `http://<pi-lan-ip>`

Health endpoint: `http://<pi-hostname>.local/healthz`

## Operations & Troubleshooting

Run these on the Raspberry Pi over SSH:

```bash
# View live application logs
docker logs -f homeautomation

# Check host Bluetooth/PipeWire bridge service & logs
systemctl status homeautomation-bt-bridge.service --no-pager
journalctl -u homeautomation-bt-bridge.service -n 30 --no-pager

# Check auto-update timer schedule
systemctl list-timers homeautomation-update.timer

# View auto-update run history
journalctl -u homeautomation-update.service -n 20 --no-pager

# Manually trigger an immediate update check
sudo systemctl start homeautomation-update.service
```
