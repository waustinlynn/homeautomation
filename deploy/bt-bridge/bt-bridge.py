#!/usr/bin/env python3
"""Host Bluetooth (BlueZ) and PipeWire audio bridge over a Unix domain socket."""

from __future__ import annotations

import http.server
import json
import logging
import os
import re
import signal
import socketserver
import subprocess
import sys
import threading
import time
from typing import Any

MAC_RE = re.compile(r"^[0-9A-Fa-f]{2}(:[0-9A-Fa-f]{2}){5}$")
AUDIO_UUID_PREFIXES = (
    "00001108-",  # Headset
    "0000110a-",  # Audio Source
    "0000110b-",  # Audio Sink (A2DP)
    "0000110c-",  # A/V Remote Control Target
    "0000110d-",  # Advanced Audio Distribution
    "0000110e-",  # A/V Remote Control
    "0000111e-",  # Handsfree
)
AUDIO_ICONS = {
    "audio-card",
    "audio-headphones",
    "audio-headset",
    "audio-speakers",
    "multimedia-player",
}


class BridgeError(Exception):
    """Base error mapped to an HTTP status and JSON error payload."""

    def __init__(self, message: str, status_code: int = 500, code: str = "bridge_error") -> None:
        super().__init__(message)
        self.message = message
        self.status_code = status_code
        self.code = code


class BridgeInputError(BridgeError):
    def __init__(self, message: str, code: str = "invalid_argument") -> None:
        super().__init__(message, status_code=400, code=code)


class BridgeNotFoundError(BridgeError):
    def __init__(self, message: str, code: str = "device_not_found") -> None:
        super().__init__(message, status_code=404, code=code)


class BridgeUnavailableError(BridgeError):
    def __init__(self, message: str, code: str = "unavailable") -> None:
        super().__init__(message, status_code=503, code=code)


def normalize_mac(raw: Any) -> str:
    """Validate and canonicalize a 6-byte colon-separated Bluetooth MAC address."""
    if not isinstance(raw, str):
        raise BridgeInputError("Bluetooth MAC address must be a string")
    trimmed = raw.strip()
    if not MAC_RE.match(trimmed):
        raise BridgeInputError(f"invalid Bluetooth MAC address: {raw!r}")
    return trimmed.upper()


def is_audio_device(uuids: list[str] | None, icon: str | None, bt_class: int | None) -> bool:
    """Determine whether a BlueZ device advertises audio sink/headset capabilities."""
    if icon and icon.strip().lower() in AUDIO_ICONS:
        return True
    if uuids:
        for uuid in uuids:
            u = str(uuid).strip().lower()
            if u.startswith(AUDIO_UUID_PREFIXES):
                return True
    if isinstance(bt_class, int) and bt_class > 0:
        # Bluetooth Class of Device major device class bits [12:8]; 0x04 = Audio/Video.
        if ((bt_class >> 8) & 0x1F) == 0x04:
            return True
    return False


def parse_pactl_sinks(raw_json: str) -> list[dict[str, Any]]:
    """Parse JSON output from `pactl --format=json list sinks`."""
    if not raw_json or not raw_json.strip():
        return []
    try:
        data = json.loads(raw_json)
    except json.JSONDecodeError:
        return []
    if not isinstance(data, list):
        return []
    return [item for item in data if isinstance(item, dict)]


def match_sink_for_mac(sinks: list[dict[str, Any]], mac: str) -> dict[str, Any] | None:
    """Find the PipeWire/PulseAudio sink corresponding to a Bluetooth MAC address."""
    target = mac.strip().upper()
    underscore = target.replace(":", "_")
    for sink in sinks:
        props = sink.get("properties")
        if not isinstance(props, dict):
            props = {}
        for key in ("api.bluez5.address", "device.string"):
            val = props.get(key)
            if isinstance(val, str) and val.strip().upper() == target:
                return sink
        name = str(sink.get("name") or "")
        upper_name = name.upper()
        if f"BLUEZ_OUTPUT.{underscore}" in upper_name or f"BLUEZ_SINK.{underscore}" in upper_name:
            return sink
    return None


def extract_sink_volume(sink: dict[str, Any]) -> tuple[int | None, bool]:
    """Extract average percentage volume (0..100) and mute flag from a pactl sink dict."""
    muted = bool(sink.get("mute", False))
    vol_map = sink.get("volume")
    if not isinstance(vol_map, dict) or not vol_map:
        return None, muted

    percentages: list[int] = []
    for ch_info in vol_map.values():
        if not isinstance(ch_info, dict):
            continue
        raw_pct = str(ch_info.get("value_percent") or "").strip().rstrip("%").strip()
        if not raw_pct:
            continue
        try:
            pct = int(round(float(raw_pct)))
            percentages.append(max(0, min(100, pct)))
        except ValueError:
            continue

    if not percentages:
        return None, muted
    avg = int(round(sum(percentages) / len(percentages)))
    return max(0, min(100, avg)), muted


def validate_scan_request(payload: dict[str, Any]) -> tuple[str, str, int]:
    """Validate `/v1/scan` JSON payload and return (action, adapter_id, duration_sec)."""
    action = str(payload.get("action") or "").strip().lower()
    if action not in ("start", "stop"):
        raise BridgeInputError("action must be 'start' or 'stop'")
    adapter_id = str(payload.get("adapter_id") or "").strip()
    raw_duration = payload.get("duration_seconds", 15)
    try:
        duration = int(raw_duration)
    except (TypeError, ValueError) as exc:
        raise BridgeInputError("duration_seconds must be an integer") from exc
    if action == "start":
        if duration <= 0:
            duration = 15
        elif duration > 60:
            duration = 60
    else:
        duration = 0
    return action, adapter_id, duration


def validate_volume_request(payload: dict[str, Any]) -> tuple[str, int | None, bool | None]:
    """Validate `/v1/devices/volume` JSON payload and return (mac, volume, muted)."""
    mac = normalize_mac(payload.get("address"))
    volume = payload.get("volume")
    muted = payload.get("muted")
    if volume is None and muted is None:
        raise BridgeInputError("volume or muted is required")
    parsed_vol: int | None = None
    if volume is not None:
        if isinstance(volume, bool):
            raise BridgeInputError("volume must be an integer between 0 and 100")
        try:
            parsed_vol = int(volume)
        except (TypeError, ValueError) as exc:
            raise BridgeInputError("volume must be an integer between 0 and 100") from exc
        if parsed_vol < 0 or parsed_vol > 100:
            raise BridgeInputError("volume must be between 0 and 100")
    parsed_muted: bool | None = None
    if muted is not None:
        if not isinstance(muted, bool):
            raise BridgeInputError("muted must be a boolean")
        parsed_muted = muted
    return mac, parsed_vol, parsed_muted


class PactlAudioBackend:
    """Queries and controls Bluetooth audio sinks via `pactl` (PipeWire/PulseAudio)."""

    def __init__(self, logger: logging.Logger) -> None:
        self._logger = logger

    def detect_backend(self) -> str:
        try:
            proc = subprocess.run(
                ["pactl", "info"],
                capture_output=True,
                text=True,
                timeout=3,
                check=False,
            )
            if proc.returncode != 0:
                return ""
            for line in proc.stdout.splitlines():
                if line.lower().startswith("server name:"):
                    if "pipewire" in line.lower():
                        return "pipewire"
                    return "pulseaudio"
            return "pulseaudio"
        except (OSError, subprocess.SubprocessError):
            return ""

    def list_sinks(self) -> list[dict[str, Any]]:
        try:
            proc = subprocess.run(
                ["pactl", "--format=json", "list", "sinks"],
                capture_output=True,
                text=True,
                timeout=3,
                check=False,
            )
            if proc.returncode != 0:
                return []
            return parse_pactl_sinks(proc.stdout)
        except (OSError, subprocess.SubprocessError) as exc:
            self._logger.debug("pactl list sinks failed: %s", exc)
            return []

    def set_sink_volume(self, sink_name: str, volume: int | None, muted: bool | None) -> None:
        if volume is not None:
            proc = subprocess.run(
                ["pactl", "set-sink-volume", sink_name, f"{volume}%"],
                capture_output=True,
                text=True,
                timeout=3,
                check=False,
            )
            if proc.returncode != 0:
                err = proc.stderr.strip() or "pactl set-sink-volume failed"
                raise BridgeError(err, status_code=502, code="audio_error")
        if muted is not None:
            proc = subprocess.run(
                ["pactl", "set-sink-mute", sink_name, "1" if muted else "0"],
                capture_output=True,
                text=True,
                timeout=3,
                check=False,
            )
            if proc.returncode != 0:
                err = proc.stderr.strip() or "pactl set-sink-mute failed"
                raise BridgeError(err, status_code=502, code="audio_error")


class BlueZBackend:
    """BlueZ D-Bus backend with an isolated GLib mainloop thread for Agent1 callbacks."""

    AGENT_PATH = "/org/homeautomation/bt/agent"

    def __init__(self, logger: logging.Logger) -> None:
        import dbus
        import dbus.mainloop.glib
        import dbus.service
        from gi.repository import GLib

        self._dbus = dbus
        self._dbus_service = dbus.service
        self._glib = GLib
        self._logger = logger
        self._audio = PactlAudioBackend(logger)
        self._bus_lock = threading.Lock()
        self._scan_timers: dict[str, threading.Timer] = {}
        self._timer_lock = threading.Lock()

        dbus.mainloop.glib.threads_init()
        self._agent_loop_ready = threading.Event()
        self._agent_error: Exception | None = None
        self._agent_loop: Any = None
        self._agent_bus: Any = None
        self._agent_obj: Any = None

        self._agent_thread = threading.Thread(
            target=self._run_agent_loop,
            name="bt-agent-mainloop",
            daemon=True,
        )
        self._agent_thread.start()
        if not self._agent_loop_ready.wait(timeout=5):
            raise BridgeUnavailableError("timed out initializing BlueZ agent loop")
        if self._agent_error is not None:
            raise BridgeUnavailableError(f"failed to initialize BlueZ agent: {self._agent_error}")

        try:
            self._ctrl_bus = dbus.SystemBus(private=True)
        except Exception as exc:
            raise BridgeUnavailableError(f"failed to connect to system D-Bus: {exc}") from exc

    def _run_agent_loop(self) -> None:
        dbus = self._dbus
        dbus_service = self._dbus_service
        GLib = self._glib

        class AutoAcceptAgent(dbus_service.Object):
            def __init__(self, bus: Any, path: str, log: logging.Logger) -> None:
                super().__init__(bus, path)
                self._log = log

            @dbus_service.method("org.bluez.Agent1", in_signature="", out_signature="")
            def Release(self) -> None:
                self._log.info("BlueZ agent released")

            @dbus_service.method("org.bluez.Agent1", in_signature="os", out_signature="")
            def AuthorizeService(self, device: str, uuid: str) -> None:
                self._log.info("Authorizing service %s for %s", uuid, device)

            @dbus_service.method("org.bluez.Agent1", in_signature="o", out_signature="s")
            def RequestPinCode(self, device: str) -> str:
                self._log.info("Returning default PIN for %s", device)
                return "0000"

            @dbus_service.method("org.bluez.Agent1", in_signature="os", out_signature="")
            def DisplayPinCode(self, device: str, pincode: str) -> None:
                self._log.info("DisplayPinCode for %s: %s", device, pincode)

            @dbus_service.method("org.bluez.Agent1", in_signature="o", out_signature="u")
            def RequestPasskey(self, device: str) -> Any:
                self._log.info("Returning passkey 0 for %s", device)
                return dbus.UInt32(0)

            @dbus_service.method("org.bluez.Agent1", in_signature="ouq", out_signature="")
            def DisplayPasskey(self, device: str, passkey: int, entered: int) -> None:
                pass

            @dbus_service.method("org.bluez.Agent1", in_signature="ou", out_signature="")
            def RequestConfirmation(self, device: str, passkey: int) -> None:
                self._log.info("Auto-confirming pairing for %s (passkey=%s)", device, passkey)

            @dbus_service.method("org.bluez.Agent1", in_signature="o", out_signature="")
            def RequestAuthorization(self, device: str) -> None:
                self._log.info("Auto-authorizing pairing for %s", device)

            @dbus_service.method("org.bluez.Agent1", in_signature="", out_signature="")
            def Cancel(self) -> None:
                self._log.info("BlueZ agent request cancelled")

        try:
            import dbus.mainloop.glib

            main_loop_ctx = dbus.mainloop.glib.DBusGMainLoop()
            bus = dbus.SystemBus(private=True, mainloop=main_loop_ctx)
            agent = AutoAcceptAgent(bus, self.AGENT_PATH, self._logger)
            mgr = dbus.Interface(
                bus.get_object("org.bluez", "/org/bluez"),
                "org.bluez.AgentManager1",
            )
            mgr.RegisterAgent(self.AGENT_PATH, "NoInputNoOutput")
            try:
                mgr.RequestDefaultAgent(self.AGENT_PATH)
            except dbus.DBusException as exc:
                self._logger.warning("RequestDefaultAgent warning: %s", exc)
            self._agent_bus = bus
            self._agent_obj = agent
            self._agent_loop = GLib.MainLoop()
        except Exception as exc:
            self._agent_error = exc
            self._agent_loop_ready.set()
            return

        self._agent_loop_ready.set()
        self._agent_loop.run()

    def shutdown(self) -> None:
        with self._timer_lock:
            timers = list(self._scan_timers.values())
            self._scan_timers.clear()
        for t in timers:
            t.cancel()

        # Best-effort stop discovery on any discovering adapters.
        try:
            state = self.get_state()
            for ad in state.get("adapters", []):
                if ad.get("discovering"):
                    try:
                        self.scan({"action": "stop", "adapter_id": ad["id"]})
                    except Exception:
                        pass
        except Exception:
            pass

        if self._agent_bus is not None:
            try:
                mgr = self._dbus.Interface(
                    self._agent_bus.get_object("org.bluez", "/org/bluez"),
                    "org.bluez.AgentManager1",
                )
                mgr.UnregisterAgent(self.AGENT_PATH)
            except Exception:
                pass
            try:
                self._agent_bus.close()
            except Exception:
                pass

        if self._agent_loop is not None:
            try:
                self._glib.idle_add(self._agent_loop.quit)
            except Exception:
                pass

        with self._bus_lock:
            try:
                self._ctrl_bus.close()
            except Exception:
                pass

    def _get_managed_objects(self, bus: Any | None = None) -> dict[str, Any]:
        target_bus = bus or self._ctrl_bus
        try:
            if bus is None:
                with self._bus_lock:
                    om = self._dbus.Interface(
                        target_bus.get_object("org.bluez", "/"),
                        "org.freedesktop.DBus.ObjectManager",
                    )
                    return dict(om.GetManagedObjects())
            om = self._dbus.Interface(
                target_bus.get_object("org.bluez", "/"),
                "org.freedesktop.DBus.ObjectManager",
            )
            return dict(om.GetManagedObjects())
        except self._dbus.DBusException as exc:
            raise BridgeUnavailableError(f"BlueZ is unavailable: {exc}") from exc

    @staticmethod
    def _adapter_id_from_path(path: str) -> str:
        return str(path).rstrip("/").rsplit("/", 1)[-1]

    def _resolve_adapter(self, objects: dict[str, Any], adapter_id: str) -> tuple[str, dict[str, Any]]:
        adapters: list[tuple[str, dict[str, Any]]] = []
        for path, ifaces in objects.items():
            props = ifaces.get("org.bluez.Adapter1")
            if props is not None:
                adapters.append((str(path), dict(props)))
        adapters.sort(key=lambda item: item[0])
        if not adapters:
            raise BridgeNotFoundError("no Bluetooth adapter found", code="adapter_not_found")
        want = adapter_id.strip()
        if not want:
            return adapters[0]
        for path, props in adapters:
            if self._adapter_id_from_path(path) == want or str(props.get("Address", "")).upper() == want.upper():
                return path, props
        raise BridgeNotFoundError(f"Bluetooth adapter {want!r} not found", code="adapter_not_found")

    def _resolve_device(
        self,
        objects: dict[str, Any],
        mac: str,
        adapter_id: str = "",
    ) -> tuple[str, dict[str, Any], str]:
        want_adapter = adapter_id.strip()
        matches: list[tuple[str, dict[str, Any], str]] = []
        for path, ifaces in objects.items():
            dev_props = ifaces.get("org.bluez.Device1")
            if dev_props is None:
                continue
            addr = str(dev_props.get("Address", "")).upper()
            if addr != mac:
                continue
            ad_path = str(dev_props.get("Adapter", ""))
            ad_id = self._adapter_id_from_path(ad_path) if ad_path else ""
            if want_adapter and ad_id != want_adapter:
                continue
            matches.append((str(path), dict(dev_props), ad_path))
        if not matches:
            raise BridgeNotFoundError(f"Bluetooth device {mac} not found", code="device_not_found")
        # Prefer connected, then paired, then first match.
        matches.sort(
            key=lambda item: (
                0 if bool(item[1].get("Connected")) else (1 if bool(item[1].get("Paired")) else 2),
                item[0],
            )
        )
        return matches[0]

    def _translate_dbus_error(self, action: str, exc: Exception) -> BridgeError:
        if isinstance(exc, BridgeError):
            return exc
        name = ""
        if hasattr(exc, "get_dbus_name"):
            name = str(exc.get_dbus_name() or "")
        msg = str(exc)
        if "org.bluez.Error.DoesNotExist" in name:
            return BridgeNotFoundError(f"{action}: device does not exist")
        if "org.bluez.Error.NotReady" in name:
            return BridgeInputError(f"{action}: Bluetooth adapter is powered off")
        if "org.bluez.Error.AuthenticationFailed" in name or "org.bluez.Error.AuthenticationRejected" in name:
            return BridgeError(f"{action}: pairing authentication failed", status_code=502, code="auth_failed")
        if "org.bluez.Error.ConnectionAttemptFailed" in name or "org.bluez.Error.Failed" in name:
            return BridgeError(f"{action}: {msg}", status_code=502, code="bluez_failed")
        if "org.freedesktop.DBus.Error.ServiceUnknown" in name or "org.freedesktop.DBus.Error.NoReply" in name:
            return BridgeUnavailableError(f"{action}: {msg}")
        return BridgeError(f"{action}: {msg}", status_code=502, code="bluez_error")

    def get_state(self) -> dict[str, Any]:
        objects = self._get_managed_objects()
        sinks = self._audio.list_sinks()
        audio_backend = self._audio.detect_backend()

        adapters: list[dict[str, Any]] = []
        adapter_id_by_path: dict[str, str] = {}
        for path, ifaces in sorted(objects.items()):
            ad_props = ifaces.get("org.bluez.Adapter1")
            if ad_props is None:
                continue
            ad_id = self._adapter_id_from_path(str(path))
            adapter_id_by_path[str(path)] = ad_id
            adapters.append(
                {
                    "id": ad_id,
                    "address": str(ad_props.get("Address", "")).upper(),
                    "name": str(ad_props.get("Name", "") or ad_id),
                    "alias": str(ad_props.get("Alias", "") or ad_props.get("Name", "") or ad_id),
                    "powered": bool(ad_props.get("Powered", False)),
                    "discovering": bool(ad_props.get("Discovering", False)),
                }
            )

        devices: list[dict[str, Any]] = []
        for path, ifaces in sorted(objects.items()):
            dev_props = ifaces.get("org.bluez.Device1")
            if dev_props is None:
                continue
            mac = str(dev_props.get("Address", "")).upper()
            if not mac:
                continue
            ad_path = str(dev_props.get("Adapter", ""))
            ad_id = adapter_id_by_path.get(ad_path, self._adapter_id_from_path(ad_path) if ad_path else "")
            uuids = [str(u) for u in dev_props.get("UUIDs", [])]
            icon = str(dev_props.get("Icon", ""))
            bt_class = int(dev_props["Class"]) if "Class" in dev_props else None
            connected = bool(dev_props.get("Connected", False))
            paired = bool(dev_props.get("Paired", False))
            trusted = bool(dev_props.get("Trusted", False))

            dev_entry: dict[str, Any] = {
                "address": mac,
                "name": str(dev_props.get("Name", "")),
                "alias": str(dev_props.get("Alias", "") or dev_props.get("Name", "") or mac),
                "adapter_id": ad_id,
                "icon": icon,
                "is_audio": is_audio_device(uuids, icon, bt_class),
                "paired": paired,
                "trusted": trusted,
                "connected": connected,
                "muted": False,
            }
            if "RSSI" in dev_props:
                dev_entry["rssi"] = int(dev_props["RSSI"])
            bat_props = ifaces.get("org.bluez.Battery1")
            if bat_props is not None and "Percentage" in bat_props:
                dev_entry["battery_percent"] = int(bat_props["Percentage"])

            if connected:
                sink = match_sink_for_mac(sinks, mac)
                if sink is not None:
                    dev_entry["sink_name"] = str(sink.get("name") or "")
                    vol, muted = extract_sink_volume(sink)
                    if vol is not None:
                        dev_entry["volume"] = vol
                    dev_entry["muted"] = muted

            devices.append(dev_entry)

        return {
            "available": True,
            "audio_backend": audio_backend,
            "adapters": adapters,
            "devices": devices,
        }

    def _cancel_scan_timer(self, adapter_id: str) -> None:
        with self._timer_lock:
            t = self._scan_timers.pop(adapter_id, None)
        if t is not None:
            t.cancel()

    def _auto_stop_discovery(self, adapter_id: str) -> None:
        self._logger.info("Auto-stopping Bluetooth discovery on %s", adapter_id)
        try:
            self.scan({"action": "stop", "adapter_id": adapter_id})
        except Exception as exc:
            self._logger.debug("Auto-stop discovery error on %s: %s", adapter_id, exc)

    def scan(self, payload: dict[str, Any]) -> dict[str, Any]:
        action, adapter_id, duration = validate_scan_request(payload)
        objects = self._get_managed_objects()
        ad_path, ad_props = self._resolve_adapter(objects, adapter_id)
        resolved_id = self._adapter_id_from_path(ad_path)

        if action == "start" and not bool(ad_props.get("Powered", False)):
            raise BridgeInputError(f"Bluetooth adapter {resolved_id} is powered off")

        with self._bus_lock:
            adapter = self._dbus.Interface(
                self._ctrl_bus.get_object("org.bluez", ad_path),
                "org.bluez.Adapter1",
            )
            try:
                if action == "start":
                    if not bool(ad_props.get("Discovering", False)):
                        adapter.StartDiscovery()
                else:
                    if bool(ad_props.get("Discovering", False)):
                        adapter.StopDiscovery()
            except self._dbus.DBusException as exc:
                name = str(exc.get_dbus_name() or "")
                if action == "start" and "InProgress" in name:
                    pass
                elif action == "stop" and ("Failed" in name or "NotReady" in name):
                    pass
                else:
                    raise self._translate_dbus_error(f"scan {action}", exc) from exc

        self._cancel_scan_timer(resolved_id)
        if action == "start":
            timer = threading.Timer(duration, self._auto_stop_discovery, args=[resolved_id])
            timer.daemon = True
            with self._timer_lock:
                self._scan_timers[resolved_id] = timer
            timer.start()

        return self.get_state()

    def set_adapter_power(self, payload: dict[str, Any]) -> dict[str, Any]:
        if "powered" not in payload or not isinstance(payload.get("powered"), bool):
            raise BridgeInputError("powered boolean is required")
        powered = bool(payload["powered"])
        adapter_id = str(payload.get("adapter_id") or "").strip()

        objects = self._get_managed_objects()
        ad_path, _ = self._resolve_adapter(objects, adapter_id)
        resolved_id = self._adapter_id_from_path(ad_path)
        if not powered:
            self._cancel_scan_timer(resolved_id)

        with self._bus_lock:
            props_iface = self._dbus.Interface(
                self._ctrl_bus.get_object("org.bluez", ad_path),
                "org.freedesktop.DBus.Properties",
            )
            try:
                props_iface.Set("org.bluez.Adapter1", "Powered", self._dbus.Boolean(powered))
            except self._dbus.DBusException as exc:
                raise self._translate_dbus_error("set adapter power", exc) from exc

        return self.get_state()

    def _wait_for_audio_sink(self, mac: str, timeout_sec: float = 2.5) -> None:
        deadline = time.monotonic() + timeout_sec
        while time.monotonic() < deadline:
            if match_sink_for_mac(self._audio.list_sinks(), mac) is not None:
                return
            time.sleep(0.25)

    def pair_device(self, payload: dict[str, Any]) -> dict[str, Any]:
        mac = normalize_mac(payload.get("address"))
        adapter_id = str(payload.get("adapter_id") or "").strip()
        connect = payload.get("connect", True)
        if not isinstance(connect, bool):
            raise BridgeInputError("connect must be a boolean")

        # Use a dedicated private bus for long-running Pair/Connect so GetState is never blocked.
        op_bus = self._dbus.SystemBus(private=True)
        try:
            objects = self._get_managed_objects(op_bus)
            dev_path, dev_props, _ = self._resolve_device(objects, mac, adapter_id)
            dev_iface = self._dbus.Interface(op_bus.get_object("org.bluez", dev_path), "org.bluez.Device1")
            props_iface = self._dbus.Interface(
                op_bus.get_object("org.bluez", dev_path),
                "org.freedesktop.DBus.Properties",
            )

            try:
                props_iface.Set("org.bluez.Device1", "Trusted", self._dbus.Boolean(True))
            except self._dbus.DBusException as exc:
                self._logger.warning("Setting Trusted=True before pair failed for %s: %s", mac, exc)

            if not bool(dev_props.get("Paired", False)):
                try:
                    dev_iface.Pair(timeout=20)
                except self._dbus.DBusException as exc:
                    if "org.bluez.Error.AlreadyExists" not in str(exc.get_dbus_name() or ""):
                        raise self._translate_dbus_error("pair", exc) from exc

            try:
                props_iface.Set("org.bluez.Device1", "Trusted", self._dbus.Boolean(True))
            except self._dbus.DBusException:
                pass

            if connect and not bool(dev_props.get("Connected", False)):
                try:
                    dev_iface.Connect(timeout=20)
                except self._dbus.DBusException as exc:
                    if "org.bluez.Error.AlreadyConnected" not in str(exc.get_dbus_name() or ""):
                        raise self._translate_dbus_error("connect after pair", exc) from exc
                self._wait_for_audio_sink(mac)
        finally:
            try:
                op_bus.close()
            except Exception:
                pass

        return self.get_state()

    def connect_device(self, payload: dict[str, Any]) -> dict[str, Any]:
        mac = normalize_mac(payload.get("address"))
        adapter_id = str(payload.get("adapter_id") or "").strip()

        op_bus = self._dbus.SystemBus(private=True)
        try:
            objects = self._get_managed_objects(op_bus)
            dev_path, dev_props, _ = self._resolve_device(objects, mac, adapter_id)
            if not bool(dev_props.get("Connected", False)):
                dev_iface = self._dbus.Interface(op_bus.get_object("org.bluez", dev_path), "org.bluez.Device1")
                try:
                    dev_iface.Connect(timeout=20)
                except self._dbus.DBusException as exc:
                    if "org.bluez.Error.AlreadyConnected" not in str(exc.get_dbus_name() or ""):
                        raise self._translate_dbus_error("connect", exc) from exc
                self._wait_for_audio_sink(mac)
        finally:
            try:
                op_bus.close()
            except Exception:
                pass

        return self.get_state()

    def disconnect_device(self, payload: dict[str, Any]) -> dict[str, Any]:
        mac = normalize_mac(payload.get("address"))
        adapter_id = str(payload.get("adapter_id") or "").strip()

        objects = self._get_managed_objects()
        dev_path, dev_props, _ = self._resolve_device(objects, mac, adapter_id)
        if bool(dev_props.get("Connected", False)):
            with self._bus_lock:
                dev_iface = self._dbus.Interface(
                    self._ctrl_bus.get_object("org.bluez", dev_path),
                    "org.bluez.Device1",
                )
                try:
                    dev_iface.Disconnect()
                except self._dbus.DBusException as exc:
                    if "org.bluez.Error.NotConnected" not in str(exc.get_dbus_name() or ""):
                        raise self._translate_dbus_error("disconnect", exc) from exc

        return self.get_state()

    def remove_device(self, payload: dict[str, Any]) -> dict[str, Any]:
        mac = normalize_mac(payload.get("address"))
        adapter_id = str(payload.get("adapter_id") or "").strip()

        objects = self._get_managed_objects()
        dev_path, _, ad_path = self._resolve_device(objects, mac, adapter_id)
        if not ad_path:
            ad_path = dev_path.rsplit("/", 1)[0]

        with self._bus_lock:
            ad_iface = self._dbus.Interface(
                self._ctrl_bus.get_object("org.bluez", ad_path),
                "org.bluez.Adapter1",
            )
            try:
                ad_iface.RemoveDevice(dev_path)
            except self._dbus.DBusException as exc:
                raise self._translate_dbus_error("remove device", exc) from exc

        return self.get_state()

    def set_volume(self, payload: dict[str, Any]) -> dict[str, Any]:
        mac, volume, muted = validate_volume_request(payload)
        sink = match_sink_for_mac(self._audio.list_sinks(), mac)
        if sink is None or not sink.get("name"):
            raise BridgeNotFoundError(
                f"no active audio sink found for {mac}; ensure the speaker is connected",
                code="device_not_found",
            )
        self._audio.set_sink_volume(str(sink["name"]), volume, muted)
        return self.get_state()


class ThreadingUnixHTTPServer(socketserver.ThreadingMixIn, socketserver.UnixStreamServer):
    daemon_threads = True


def make_request_handler(backend: Any, logger: logging.Logger) -> type[http.server.BaseHTTPRequestHandler]:
    """Build an HTTP request handler bound to the provided Bluetooth backend."""

    class BridgeHandler(http.server.BaseHTTPRequestHandler):
        def address_string(self) -> str:
            return "unix"

        def log_message(self, format: str, *args: Any) -> None:
            logger.debug("http: " + format, *args)

        def _send_json(self, status_code: int, payload: Any) -> None:
            body = json.dumps(payload).encode("utf-8")
            self.send_response(status_code)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            self.wfile.write(body)

        def _read_json(self) -> dict[str, Any]:
            try:
                length = int(self.headers.get("Content-Length", "0"))
            except ValueError as exc:
                raise BridgeInputError("invalid Content-Length") from exc
            if length <= 0:
                return {}
            if length > 1024 * 1024:
                raise BridgeInputError("request body too large")
            raw = self.rfile.read(length)
            try:
                data = json.loads(raw.decode("utf-8"))
            except (UnicodeDecodeError, json.JSONDecodeError) as exc:
                raise BridgeInputError("invalid JSON request body") from exc
            if not isinstance(data, dict):
                raise BridgeInputError("JSON body must be an object")
            return data

        def _handle_error(self, exc: Exception) -> None:
            if isinstance(exc, BridgeError):
                self._send_json(exc.status_code, {"error": exc.message, "code": exc.code})
                return
            logger.exception("Unhandled bridge error")
            self._send_json(500, {"error": str(exc), "code": "internal_error"})

        def do_GET(self) -> None:
            path = self.path.split("?", 1)[0]
            try:
                if path == "/healthz":
                    self._send_json(200, {"status": "ok"})
                elif path == "/v1/state":
                    self._send_json(200, backend.get_state())
                else:
                    self._send_json(404, {"error": "not found", "code": "not_found"})
            except Exception as exc:
                self._handle_error(exc)

        def do_POST(self) -> None:
            path = self.path.split("?", 1)[0]
            routes = {
                "/v1/scan": backend.scan,
                "/v1/adapter/power": backend.set_adapter_power,
                "/v1/devices/pair": backend.pair_device,
                "/v1/devices/connect": backend.connect_device,
                "/v1/devices/disconnect": backend.disconnect_device,
                "/v1/devices/remove": backend.remove_device,
                "/v1/devices/volume": backend.set_volume,
            }
            fn = routes.get(path)
            if fn is None:
                self._send_json(404, {"error": "not found", "code": "not_found"})
                return
            try:
                payload = self._read_json()
                self._send_json(200, fn(payload))
            except Exception as exc:
                self._handle_error(exc)

    return BridgeHandler


def serve_unix_socket(socket_path: str, backend: Any, logger: logging.Logger) -> ThreadingUnixHTTPServer:
    """Create and bind the Unix-socket HTTP server."""
    parent = os.path.dirname(os.path.abspath(socket_path))
    if parent:
        os.makedirs(parent, exist_ok=True)
    if os.path.exists(socket_path):
        os.unlink(socket_path)
    server = ThreadingUnixHTTPServer(socket_path, make_request_handler(backend, logger))
    os.chmod(socket_path, 0o666)
    return server


def main() -> int:
    logging.basicConfig(
        level=os.environ.get("BT_BRIDGE_LOG_LEVEL", "INFO").upper(),
        format="%(asctime)s %(levelname)s %(message)s",
    )
    logger = logging.getLogger("bt-bridge")
    socket_path = os.environ.get("BT_BRIDGE_SOCKET", "/opt/homeautomation/run/bt-bridge.sock").strip()

    try:
        backend = BlueZBackend(logger)
    except Exception as exc:
        logger.error("Failed to initialize Bluetooth backend: %s", exc)
        return 1

    server = serve_unix_socket(socket_path, backend, logger)
    logger.info("Bluetooth bridge listening on %s", socket_path)

    stop_event = threading.Event()

    def _request_shutdown(signum: int, _frame: Any) -> None:
        logger.info("Received signal %s, shutting down", signum)
        stop_event.set()
        threading.Thread(target=server.shutdown, daemon=True).start()

    signal.signal(signal.SIGTERM, _request_shutdown)
    signal.signal(signal.SIGINT, _request_shutdown)

    try:
        server.serve_forever()
    finally:
        server.server_close()
        backend.shutdown()
        try:
            if os.path.exists(socket_path):
                os.unlink(socket_path)
        except OSError:
            pass
    return 0


if __name__ == "__main__":
    sys.exit(main())
