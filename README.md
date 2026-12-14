# Home Automation

Lightweight Go web server for a Raspberry Pi 5 (4 GB, ARM64) on your home LAN, with embedded HTML, zero external Go dependencies for v1, automatic multi-arch builds to GitHub Container Registry (GHCR), and automatic zero-idle-RAM updates on the Pi via Docker Compose + a `systemd` timer.

## Stack

- **Backend & Web Server:** Go (`net/http`, `embed.FS`, `html/template`, `log/slog`) compiled to a static `linux/arm64` binary in a `distroless/static-debian12` image (~10 MB).
- **CI/CD:** GitHub Actions (`.github/workflows/ci-publish.yml`) runs `go vet` + `go test -race` and pushes `ghcr.io/waustinlynn/homeautomation:latest` on every push to `main`.
- **Raspberry Pi Auto-Deploy:** Docker Compose (`network_mode: host`, `PORT=80`) + a `systemd` timer (`homeautomation-update.timer`) that checks GHCR every 60 seconds and applies updates cleanly.

## Local Development

Run locally on port `8080`:

```bash
make run
# Visit http://localhost:8080 and http://localhost:8080/healthz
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
2. Places `docker-compose.yml` in `/opt/homeautomation/`.
3. Installs and starts `homeautomation-update.timer` (pulls GHCR every 60s and prunes old images).
4. Pulls `ghcr.io/waustinlynn/homeautomation:latest` and starts the container on port `80`.

*(If your Pi has `ufw` enabled, allow port 80 on your local subnet: `sudo ufw allow from 192.168.0.0/16 to any port 80 proto tcp`.)*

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

# Check auto-update timer schedule
systemctl list-timers homeautomation-update.timer

# View auto-update run history
journalctl -u homeautomation-update.service -n 20 --no-pager

# Manually trigger an immediate update check
sudo systemctl start homeautomation-update.service
```
