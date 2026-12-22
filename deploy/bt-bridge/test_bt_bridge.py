import importlib.util
import json
import logging
import os
import socket
import sys
import tempfile
import threading
import unittest
import urllib.error
import urllib.request

MODULE_PATH = os.path.join(os.path.dirname(__file__), "bt-bridge.py")
SPEC = importlib.util.spec_from_file_location("bt_bridge", MODULE_PATH)
bt_bridge = importlib.util.module_from_spec(SPEC)
assert SPEC is not None and SPEC.loader is not None
sys.modules["bt_bridge"] = bt_bridge
SPEC.loader.exec_module(bt_bridge)


class FakeBackend:
    def __init__(self) -> None:
        self.calls: list[tuple[str, dict]] = []
        self.state = {
            "available": True,
            "audio_backend": "pipewire",
            "adapters": [
                {
                    "id": "hci0",
                    "address": "11:22:33:44:55:66",
                    "name": "pi5",
                    "alias": "pi5",
                    "powered": True,
                    "discovering": False,
                }
            ],
            "devices": [
                {
                    "address": "AA:BB:CC:DD:EE:FF",
                    "name": "JBL Flip 6",
                    "alias": "JBL Flip 6",
                    "adapter_id": "hci0",
                    "icon": "audio-speakers",
                    "is_audio": True,
                    "paired": True,
                    "trusted": True,
                    "connected": True,
                    "sink_name": "bluez_output.AA_BB_CC_DD_EE_FF.1",
                    "volume": 65,
                    "muted": False,
                }
            ],
        }

    def get_state(self) -> dict:
        self.calls.append(("get_state", {}))
        return self.state

    def scan(self, payload: dict) -> dict:
        bt_bridge.validate_scan_request(payload)
        self.calls.append(("scan", payload))
        return self.state

    def set_adapter_power(self, payload: dict) -> dict:
        if "powered" not in payload or not isinstance(payload["powered"], bool):
            raise bt_bridge.BridgeInputError("powered required")
        self.calls.append(("power", payload))
        return self.state

    def pair_device(self, payload: dict) -> dict:
        bt_bridge.normalize_mac(payload.get("address"))
        self.calls.append(("pair", payload))
        return self.state

    def connect_device(self, payload: dict) -> dict:
        bt_bridge.normalize_mac(payload.get("address"))
        self.calls.append(("connect", payload))
        return self.state

    def disconnect_device(self, payload: dict) -> dict:
        bt_bridge.normalize_mac(payload.get("address"))
        self.calls.append(("disconnect", payload))
        return self.state

    def remove_device(self, payload: dict) -> dict:
        bt_bridge.normalize_mac(payload.get("address"))
        self.calls.append(("remove", payload))
        return self.state

    def set_volume(self, payload: dict) -> dict:
        bt_bridge.validate_volume_request(payload)
        self.calls.append(("volume", payload))
        return self.state


def request_unix(sock_path: str, method: str, path: str, body: dict | None = None) -> tuple[int, dict]:
    raw_body = json.dumps(body).encode("utf-8") if body is not None else b""
    conn = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
    conn.connect(sock_path)
    try:
        headers = [
            f"{method} {path} HTTP/1.1",
            "Host: localhost",
            "Connection: close",
        ]
        if body is not None:
            headers.append("Content-Type: application/json")
            headers.append(f"Content-Length: {len(raw_body)}")
        req = ("\r\n".join(headers) + "\r\n\r\n").encode("utf-8") + raw_body
        conn.sendall(req)

        chunks = []
        while True:
            data = conn.recv(4096)
            if not data:
                break
            chunks.append(data)
    finally:
        conn.close()

    raw_resp = b"".join(chunks).decode("utf-8")
    head, resp_body = raw_resp.split("\r\n\r\n", 1)
    status_line = head.splitlines()[0]
    status_code = int(status_line.split()[1])
    return status_code, json.loads(resp_body)


class BridgeHelpersTests(unittest.TestCase):
    def test_normalize_mac(self) -> None:
        self.assertEqual(bt_bridge.normalize_mac(" aa:bb:cc:11:22:ff "), "AA:BB:CC:11:22:FF")
        for bad in ("", "AA:BB:CC", "AA-BB-CC-11-22-33", "GG:00:11:22:33:44", 123):
            with self.assertRaises(bt_bridge.BridgeInputError):
                bt_bridge.normalize_mac(bad)

    def test_is_audio_device(self) -> None:
        self.assertTrue(bt_bridge.is_audio_device(["0000110b-0000-1000-8000-00805f9b34fb"], "", None))
        self.assertTrue(bt_bridge.is_audio_device([], "audio-speakers", None))
        self.assertTrue(bt_bridge.is_audio_device([], "", 0x240404))
        self.assertFalse(bt_bridge.is_audio_device(["00001124-0000-1000-8000-00805f9b34fb"], "input-keyboard", 0x002540))

    def test_pactl_sink_matching_and_volume(self) -> None:
        sample = json.dumps([
            {
                "name": "alsa_output.platform-bcm2835.stereo-fallback",
                "mute": False,
                "volume": {"front-left": {"value_percent": "100%"}},
                "properties": {"device.string": "0"},
            },
            {
                "name": "bluez_output.AA_BB_CC_DD_EE_FF.1",
                "mute": True,
                "volume": {
                    "front-left": {"value_percent": "64%"},
                    "front-right": {"value_percent": "66%"},
                },
                "properties": {"api.bluez5.address": "aa:bb:cc:dd:ee:ff"},
            },
        ])
        sinks = bt_bridge.parse_pactl_sinks(sample)
        self.assertEqual(len(sinks), 2)
        matched = bt_bridge.match_sink_for_mac(sinks, "AA:BB:CC:DD:EE:FF")
        self.assertIsNotNone(matched)
        assert matched is not None
        vol, muted = bt_bridge.extract_sink_volume(matched)
        self.assertEqual(vol, 65)
        self.assertTrue(muted)
        self.assertIsNone(bt_bridge.match_sink_for_mac(sinks, "11:22:33:44:55:66"))

    def test_validate_requests(self) -> None:
        self.assertEqual(bt_bridge.validate_scan_request({"action": "start", "duration_seconds": 120}), ("start", "", 60))
        self.assertEqual(bt_bridge.validate_scan_request({"action": "stop", "adapter_id": "hci1"}), ("stop", "hci1", 0))
        with self.assertRaises(bt_bridge.BridgeInputError):
            bt_bridge.validate_scan_request({"action": "invalid"})

        self.assertEqual(
            bt_bridge.validate_volume_request({"address": "aa:bb:cc:dd:ee:ff", "volume": 50, "muted": False}),
            ("AA:BB:CC:DD:EE:FF", 50, False),
        )
        with self.assertRaises(bt_bridge.BridgeInputError):
            bt_bridge.validate_volume_request({"address": "AA:BB:CC:DD:EE:FF", "volume": 105})
        with self.assertRaises(bt_bridge.BridgeInputError):
            bt_bridge.validate_volume_request({"address": "AA:BB:CC:DD:EE:FF"})


class BridgeUnixSocketTests(unittest.TestCase):
    def test_http_routes_over_unix_socket(self) -> None:
        backend = FakeBackend()
        logger = logging.getLogger("bt-bridge-test")
        with tempfile.TemporaryDirectory() as tmpdir:
            sock_path = os.path.join(tmpdir, "bt.sock")
            srv = bt_bridge.serve_unix_socket(sock_path, backend, logger)
            thread = threading.Thread(target=srv.serve_forever, daemon=True)
            thread.start()
            try:
                code, body = request_unix(sock_path, "GET", "/healthz")
                self.assertEqual(code, 200)
                self.assertEqual(body["status"], "ok")

                code, body = request_unix(sock_path, "GET", "/v1/state")
                self.assertEqual(code, 200)
                self.assertTrue(body["available"])

                code, body = request_unix(sock_path, "POST", "/v1/scan", {"action": "start", "duration_seconds": 15})
                self.assertEqual(code, 200)

                code, body = request_unix(sock_path, "POST", "/v1/devices/pair", {"address": "bad"})
                self.assertEqual(code, 400)
                self.assertEqual(body["code"], "invalid_argument")

                code, body = request_unix(sock_path, "POST", "/v1/devices/volume", {"address": "AA:BB:CC:DD:EE:FF", "volume": 40})
                self.assertEqual(code, 200)

                code, body = request_unix(sock_path, "GET", "/unknown")
                self.assertEqual(code, 404)
            finally:
                srv.shutdown()
                srv.server_close()


if __name__ == "__main__":
    unittest.main()
