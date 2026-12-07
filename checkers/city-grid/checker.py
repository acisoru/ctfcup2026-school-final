#!/usr/bin/env python3
"""Skipper PFR checker: one task, all firmware epochs."""
import json
import os
from pathlib import Path
import secrets
import sys
import time
import urllib.error
import urllib.request

from sip_support import SupportCallError, send_support_code

OK, CORRUPT, MUMBLE, DOWN, CHECK_FAILED = 101, 102, 103, 104, 110
PROBES = json.loads(Path(os.environ.get("CITY_CHECKER_PROBES_FILE",
                                     Path(__file__).parent / "probes.json")).read_text())


class Failure(Exception):
    def __init__(self, code, message):
        self.code, self.message = code, message


def api(host, method, path, body=None, missing=MUMBLE, timeout=5, pending_status=None):
    port = os.environ.get("CITY_CHECKER_PORT", "8081")
    data = None if body is None else json.dumps(body).encode()
    req = urllib.request.Request(f"http://{host}:{port}{path}", data=data, method=method,
                                 headers={"Content-Type": "application/json"})
    try:
        with urllib.request.urlopen(req, timeout=timeout) as response:
            value = json.load(response)
        if not isinstance(value, dict):
            raise ValueError("expected object")
        return value
    except urllib.error.HTTPError as exc:
        if exc.code == pending_status:
            return None
        raise Failure(DOWN if exc.code >= 500 else missing, f"HTTP {exc.code} at {path}")
    except (urllib.error.URLError, TimeoutError, ConnectionError) as exc:
        raise Failure(DOWN, f"connection failed at {path}: {type(exc).__name__}")
    except (ValueError, json.JSONDecodeError):
        raise Failure(MUMBLE, f"invalid JSON at {path}")


def support_digits(count):
    return "".join(secrets.choice("123456789") for _ in range(count))


def support_call(host, code, bad=MUMBLE):
    try:
        port = int(os.environ.get("CITY_SUPPORT_SIP_PORT",
                                  os.environ.get("CITY_RADIO_SIP_PORT", "5060")))
        send_support_code(host, code, port=port)
    except ValueError as exc:
        raise Failure(CHECK_FAILED, "invalid support SIP configuration") from exc
    except SupportCallError as exc:
        message = str(exc)
        verdict = DOWN if any(word in message for word in ("timed out", "cannot route", "cannot send", "response failed")) else bad
        raise Failure(verdict, f"RadioUzel support call failed: {message}") from exc
    except OSError as exc:
        raise Failure(DOWN, f"RadioUzel support transport failed: {type(exc).__name__}") from exc


def support_read(host, rid, flag, code, bad=MUMBLE):
    deadline = time.monotonic() + 10
    while True:
        result = api(host, "POST", f"/api/v1/records/{rid}/read",
                     {"key": "", "support_code": code}, missing=bad,
                     pending_status=403)
        if result is not None:
            if result.get("flag") != flag:
                raise Failure(CORRUPT, "support recovery returned the wrong flag")
            return
        if time.monotonic() >= deadline:
            raise Failure(bad, "RadioUzel support request was not processed")
        time.sleep(0.15)


def ensure_support_spool(host):
    status = api(host, "GET", "/api/v1/status")
    if status.get("support_spool_ready") is not True:
        raise Failure(DOWN, "City Grid support spool is unavailable")


def generation(round_id):
    return 1 + (round_id - 1) // 10


def active(host, expected=None):
    deadline = time.monotonic() + 12
    while True:
        status = api(host, "GET", "/api/v1/status")
        got = status.get("generation")
        if type(got) is not int or got < 1 or got > 21:
            raise Failure(MUMBLE, "invalid firmware generation")
        if expected is None or got == expected:
            return got
        if got > expected:
            raise Failure(MUMBLE, "firmware is ahead of Skipper round")
        if time.monotonic() >= deadline:
            raise Failure(MUMBLE, f"generation {expected} not released")
        time.sleep(0.25)


def operations(host, gen):
    if 17 <= gen <= 21:
        ensure_support_spool(host)
    probe = PROBES.get(str(gen))
    if not isinstance(probe, dict):
        raise Failure(CHECK_FAILED, f"checker lacks generation {gen} probe")
    feeders = api(host, "GET", "/api/v1/feeders").get("feeders")
    if not isinstance(feeders, list) or not any(x.get("id") == "hospital" for x in feeders if isinstance(x, dict)):
        raise Failure(MUMBLE, "hospital feeder missing")
    result = api(host, "POST", "/api/v1/dispatch", {"feeder": "hospital", "target_kw": 30})
    expected_mode = probe.get("dispatch_mode")
    if result.get("ok") is not True or result.get("load_kw") != 30 or result.get("mode") != expected_mode:
        raise Failure(MUMBLE, "dispatch decision invalid")
    if type(result.get("voltage_v")) is not int or not 200 <= result["voltage_v"] <= 230:
        raise Failure(MUMBLE, "feeder voltage invalid")
    if gen == 2 and (type(result.get("grid_kw")) is not int or result["grid_kw"] > 30):
        raise Failure(MUMBLE, "battery balancing invalid")
    prediction = api(host, "POST", "/api/v1/forecast",
                     {"feeder": "hospital", "horizon_h": 3, "cloud_pct": 40})
    forecast_mode = probe.get("forecast_mode")
    if prediction.get("ok") is not True or prediction.get("mode") != forecast_mode:
        raise Failure(MUMBLE, "forecast decision invalid")
    if type(prediction.get("peak_grid_kw")) is not int or not 0 <= prediction["peak_grid_kw"] <= 80:
        raise Failure(MUMBLE, "forecast peak invalid")
    if "compute_kind" in probe:
        calculation = api(host, "POST", "/api/v1/compute",
                          {"kind": probe["compute_kind"], "args": probe.get("compute_args", {})})
        if calculation.get("ok") is not True:
            raise Failure(MUMBLE, "advanced grid computation failed")
        expected = probe.get("compute_expect", {})
        if not isinstance(expected, dict) or len(expected) < 2:
            raise Failure(CHECK_FAILED, "invalid checker computation probe")
        for field, value in expected.items():
            if calculation.get(field) != value or type(calculation.get(field)) is not type(value):
                raise Failure(MUMBLE, f"advanced grid computation differs: {field}")
    extras = probe.get("extra_compute", [])
    if not isinstance(extras, list) or len(extras) > 6:
        raise Failure(CHECK_FAILED, "invalid extra computation probes")
    for extra in extras:
        if not isinstance(extra, dict) or not isinstance(extra.get("kind"), str) or not isinstance(extra.get("mode"), str):
            raise Failure(CHECK_FAILED, "invalid extra computation probe")
        result = api(host, "POST", "/api/v1/compute", {"kind": extra["kind"], "args": extra.get("args", {})})
        if result.get("ok") is not True or result.get("mode") != extra["mode"]:
            raise Failure(MUMBLE, f"extra grid computation failed: {extra['kind']}")
        for field in extra.get("required_objects", []):
            if not isinstance(result.get(field), dict) or not result[field]:
                raise Failure(MUMBLE, f"extra grid computation missing {field}")


def main(argv):
    if len(argv) == 1 and argv[0] == "info":
        print(json.dumps({"vulns": 1, "timeout": 55, "attack_data": True, "puts": 1, "gets": 1}))
        return OK
    if len(argv) < 2 or argv[0] not in ("check", "put", "get"):
        raise Failure(CHECK_FAILED, "invalid checker arguments")
    action, host = argv[:2]
    if action == "check" and len(argv) == 2:
        operations(host, active(host))
        print("OK")
        return OK
    if len(argv) != 5 or argv[4] != "1":
        raise Failure(CHECK_FAILED, "invalid checker arguments")
    _, _, flag_id, flag, _ = argv
    if action == "put":
        round_id = int(os.environ.get("SKIPPER_ROUND_ID", "0"))
        if round_id < 1:
            raise Failure(CHECK_FAILED, "missing SKIPPER_ROUND_ID")
        gen = active(host, generation(round_id))
        key = secrets.token_hex(16)
        record = {"flag": flag, "key": key, "site": f"district-{round_id % 10}",
                  "generation": gen}
        support_id = support_pin = None
        if 17 <= gen <= 21:
            ensure_support_spool(host)
            support_id, support_pin = support_digits(10), support_digits(18)
            record.update(support_id=support_id, support_pin=support_pin)
        result = api(host, "POST", "/api/v1/records", record)
        rid = result.get("id")
        if not isinstance(rid, str) or len(rid) != 24 or result.get("generation") != gen:
            raise Failure(MUMBLE, "record creation invalid")
        private_context = f"{rid}:{key}"
        if 17 <= gen <= 21:
            if result.get("support_id") != support_id:
                raise Failure(MUMBLE, "City Grid support record invalid")
            code = support_id + support_pin
            support_call(host, code)
            support_read(host, rid, flag, code)
            private_context = f"{rid}:{key}:{support_id}:{support_pin}"
        print(rid)
        print(private_context, file=sys.stderr)
        return OK
    if action == "get":
        parts = flag_id.split(":")
        if len(parts) not in (2, 4):
            raise Failure(CHECK_FAILED, "invalid saved private context")
        rid, key = parts[:2]
        active(host)
        value = api(host, "POST", f"/api/v1/records/{rid}/read", {"key": key}, missing=CORRUPT)
        if value.get("flag") != flag:
            raise Failure(CORRUPT, "stored flag differs")
        if len(parts) == 4:
            ensure_support_spool(host)
            support_id, support_pin = parts[2:]
            if len(support_id) != 10 or len(support_pin) != 18:
                raise Failure(CHECK_FAILED, "invalid support private context")
            code = support_id + support_pin
            support_call(host, code, bad=CORRUPT)
            support_read(host, rid, flag, code, bad=CORRUPT)
        print("OK")
        return OK
    raise Failure(CHECK_FAILED, "invalid checker arguments")


if __name__ == "__main__":
    try:
        sys.exit(main(sys.argv[1:]))
    except Failure as exc:
        print(exc.message)
        print(exc.message, file=sys.stderr)
        sys.exit(exc.code)
    except Exception as exc:
        print("checker failure")
        print(f"{type(exc).__name__}: {exc}", file=sys.stderr)
        sys.exit(CHECK_FAILED)
