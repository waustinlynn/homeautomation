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

# Determine non-root host user to run the PipeWire/Bluetooth bridge.
BRIDGE_USER="${BT_BRIDGE_USER:-}"
if [[ -z "${BRIDGE_USER}" && -n "${SUDO_USER:-}" && "${SUDO_USER}" != "root" ]] && id "${SUDO_USER}" >/dev/null 2>&1; then
  BRIDGE_USER="${SUDO_USER}"
fi
if [[ -z "${BRIDGE_USER}" ]]; then
  BRIDGE_USER="$(awk -F: '$3 >= 1000 && $3 < 65534 && $1 != "nobody" { print $1; exit }' /etc/passwd || true)"
fi
if [[ -z "${BRIDGE_USER}" ]]; then
  BRIDGE_USER="homeautomation"
  if ! id "${BRIDGE_USER}" >/dev/null 2>&1; then
    useradd --system --create-home --shell /usr/sbin/nologin "${BRIDGE_USER}"
  fi
fi
BRIDGE_UID="$(id -u "${BRIDGE_USER}")"
echo "Configuring Bluetooth/PipeWire bridge for user ${BRIDGE_USER} (uid=${BRIDGE_UID})..."

# Install Debian Trixie Bluetooth + PipeWire + Python D-Bus packages if any are missing.
REQUIRED_PKGS=(
  bluez
  pipewire
  pipewire-pulse
  wireplumber
  libspa-0.2-bluetooth
  pulseaudio-utils
  python3
  python3-dbus
  python3-gi
  rfkill
)
MISSING_PKGS=()
for pkg in "${REQUIRED_PKGS[@]}"; do
  if ! dpkg -s "${pkg}" >/dev/null 2>&1; then
    MISSING_PKGS+=("${pkg}")
  fi
done
if [[ ${#MISSING_PKGS[@]} -gt 0 ]]; then
  echo "Installing Bluetooth & PipeWire packages: ${MISSING_PKGS[*]}"
  DEBIAN_FRONTEND=noninteractive apt-get update
  DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends "${MISSING_PKGS[@]}"
fi

usermod -aG bluetooth,audio "${BRIDGE_USER}" || true
rfkill unblock bluetooth || true
systemctl enable --now bluetooth.service || true

# Ensure user systemd + PipeWire session stays alive headless.
if command -v loginctl >/dev/null 2>&1; then
  loginctl enable-linger "${BRIDGE_USER}" || true
fi
systemctl start "user@${BRIDGE_UID}.service" || true
if command -v systemctl >/dev/null 2>&1 && [[ -d "/run/user/${BRIDGE_UID}" ]]; then
  su -s /bin/sh "${BRIDGE_USER}" -c \
    "XDG_RUNTIME_DIR=/run/user/${BRIDGE_UID} DBUS_SESSION_BUS_ADDRESS=unix:path=/run/user/${BRIDGE_UID}/bus systemctl --user enable --now pipewire.service pipewire-pulse.service wireplumber.service" \
    || echo "Warning: could not auto-start user PipeWire services (they may start on login/reboot)."
fi

mkdir -p "${APP_DIR}" "${APP_DIR}/data" "${APP_DIR}/run"
chmod 0700 "${APP_DIR}/data"
chown "${BRIDGE_USER}:root" "${APP_DIR}/run"
chmod 0750 "${APP_DIR}/run"

install -m 0644 "${SCRIPT_DIR}/docker-compose.yml" "${APP_DIR}/docker-compose.yml"
install -m 0755 "${SCRIPT_DIR}/bt-bridge/bt-bridge.py" "${APP_DIR}/bt-bridge.py"

install -m 0644 "${SCRIPT_DIR}/dbus/homeautomation-bt.conf" /etc/dbus-1/system.d/homeautomation-bt.conf
systemctl reload dbus || true

sed -e "s/@BT_BRIDGE_USER@/${BRIDGE_USER}/g" -e "s/@BT_BRIDGE_UID@/${BRIDGE_UID}/g" \
  "${SCRIPT_DIR}/systemd/homeautomation-bt-bridge.service" > /etc/systemd/system/homeautomation-bt-bridge.service
chmod 0644 /etc/systemd/system/homeautomation-bt-bridge.service

install -m 0644 "${SCRIPT_DIR}/systemd/homeautomation-update.service" /etc/systemd/system/homeautomation-update.service
install -m 0644 "${SCRIPT_DIR}/systemd/homeautomation-update.timer" /etc/systemd/system/homeautomation-update.timer

systemctl daemon-reload
systemctl enable --now homeautomation-bt-bridge.service
systemctl restart homeautomation-bt-bridge.service || true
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
