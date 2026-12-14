#!/usr/bin/env bash
set -euo pipefail

if [[ "${EUID}" -ne 0 ]]; then
  echo "Please run as root (e.g., sudo bash $0)" >&2
  exit 1
fi

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
APP_DIR="/opt/homeautomation"

if ! command -v docker >/dev/null 2>&1; then
  echo "Docker not found; installing Docker Engine..."
  curl -fsSL https://get.docker.com | sh
  systemctl enable --now docker
fi

if [[ -n "${SUDO_USER:-}" ]] && id "${SUDO_USER}" >/dev/null 2>&1; then
  usermod -aG docker "${SUDO_USER}" || true
fi

mkdir -p "${APP_DIR}" "${APP_DIR}/data"
chmod 0700 "${APP_DIR}/data"
install -m 0644 "${SCRIPT_DIR}/docker-compose.yml" "${APP_DIR}/docker-compose.yml"

install -m 0644 "${SCRIPT_DIR}/systemd/homeautomation-update.service" /etc/systemd/system/homeautomation-update.service
install -m 0644 "${SCRIPT_DIR}/systemd/homeautomation-update.timer" /etc/systemd/system/homeautomation-update.timer

systemctl daemon-reload
systemctl enable --now homeautomation-update.timer

echo "Pulling latest image and starting homeautomation..."
if docker compose -f "${APP_DIR}/docker-compose.yml" pull; then
  docker compose -f "${APP_DIR}/docker-compose.yml" up -d
  echo "Done. Visit http://$(hostname).local on your home network."
else
  echo "Warning: Could not pull ghcr.io/waustinlynn/homeautomation:latest yet."
  echo "Ensure GitHub Actions has pushed the image and the GHCR package visibility is Public."
  echo "The systemd timer will keep checking every 60 seconds automatically."
fi
