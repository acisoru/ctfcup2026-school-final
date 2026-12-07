#!/usr/bin/env python3
"""City Grid HTTP host and signed firmware activation command."""
import argparse
import datetime
import fcntl
import hashlib
import hmac
import itertools
import json
import os
import re
import secrets
import shutil
import sqlite3
import stat
import sys
import tempfile
import threading
import time
import urllib.parse
import urllib.request
import uuid
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path

import wasmtime
from cryptography.hazmat.primitives.asymmetric.ed25519 import Ed25519PublicKey


ROOT = Path(__file__).resolve().parent
DATA = Path(os.environ.get("CITY_DATA", ROOT / "runtime-data"))
RELEASE = Path(os.environ.get("CITY_RELEASE", ROOT / "release"))
PUBLIC_KEY = Path(os.environ.get("CITY_PUBLIC_KEY", RELEASE / "public.key"))
UI = Path(os.environ.get("CITY_UI", ROOT / "ui" / "dist"))
SUPPORT_SPOOL = Path(os.environ.get("CITY_SUPPORT_SPOOL", DATA / "support-spool"))
TEAM = os.environ.get("CITY_TEAM", "Team installation")
ENGINE_CONFIG = wasmtime.Config()
ENGINE_CONFIG.consume_fuel = True
ENGINE = wasmtime.Engine(ENGINE_CONFIG)
MODULE_LOCK = threading.Lock()
MODULE_DIGEST = None
MODULE_COMPILED = None


def validate_module_imports(module):
    for item in module.imports:
        if item.module != "wasi_snapshot_preview1":
            raise ValueError(f"unsupported firmware import module: {item.module}")


def compiled_module(wasm: bytes):
    """Compile once per active digest; reading bytes each call still detects team patches."""
    global MODULE_DIGEST, MODULE_COMPILED
    digest = hashlib.sha256(wasm).digest()
    with MODULE_LOCK:
        if MODULE_DIGEST != digest:
            compiled = wasmtime.Module(ENGINE, wasm)
            validate_module_imports(compiled)
            MODULE_COMPILED = compiled
            MODULE_DIGEST = digest
        return MODULE_COMPILED


def atomic_write(path: Path, data: bytes):
    path.parent.mkdir(parents=True, exist_ok=True)
    fd, tmp = tempfile.mkstemp(dir=path.parent, prefix=".city-")
    try:
        with os.fdopen(fd, "wb") as out:
            out.write(data)
            out.flush()
            os.fsync(out.fileno())
        os.replace(tmp, path)
    finally:
        if os.path.exists(tmp):
            os.unlink(tmp)


def state():
    return json.loads((DATA / "firmware-state.json").read_text())


def activate(manifest_path: Path):
    manifest = json.loads(manifest_path.read_text())
    generation = manifest.get("generation")
    digest = manifest.get("sha256")
    if not isinstance(generation, int) or generation < 1 or generation > 21:
        raise ValueError("invalid generation")
    if not isinstance(digest, str) or len(digest) != 64:
        raise ValueError("invalid digest")
    artifact = manifest_path.parent / "firmware.wasm"
    wasm = artifact.read_bytes()
    if len(wasm) > 8_000_000 or hashlib.sha256(wasm).hexdigest() != digest:
        raise ValueError("firmware digest mismatch")
    signed = {k: v for k, v in manifest.items() if k != "signature"}
    message = json.dumps(signed, sort_keys=True, separators=(",", ":")).encode()
    key = Ed25519PublicKey.from_public_bytes(bytes.fromhex(PUBLIC_KEY.read_text().strip()))
    key.verify(bytes.fromhex(manifest["signature"]), message)
    # Reject malformed modules before changing the active pointer.
    validate_module_imports(wasmtime.Module(ENGINE, wasm))
    DATA.mkdir(parents=True, exist_ok=True)
    with (DATA / "firmware.lock").open("a+b") as lock:
        fcntl.flock(lock, fcntl.LOCK_EX)
        try:
            current = state()
        except FileNotFoundError:
            current = None
        if current and generation < current["generation"]:
            raise ValueError("firmware rollback refused")
        if current and generation == current["generation"]:
            if current["sha256"] != digest:
                raise ValueError("different artifact for active generation")
            return "already active (team patch preserved)"
        target = DATA / "firmware" / f"g{generation}.wasm"
        atomic_write(target, wasm)
        atomic_write(DATA / "firmware-state.json", json.dumps(signed).encode())
        return f"activated generation {generation}"


def db():
    DATA.mkdir(parents=True, exist_ok=True)
    conn = sqlite3.connect(DATA / "city.sqlite3", timeout=5)
    conn.row_factory = sqlite3.Row
    conn.execute("PRAGMA journal_mode=WAL")
    conn.execute("PRAGMA busy_timeout=5000")
    conn.execute("PRAGMA foreign_keys=ON")
    return conn


SUPPORT_NAME = re.compile(r"[0-9]{8}T[0-9]{6}Z-([0-9a-fA-F-]{36})\.meta\.json\Z")


def support_digits(value: str, length: int) -> bool:
    return isinstance(value, str) and len(value) == length and all(ch in "123456789" for ch in value)


def support_file_valid(path: Path):
    """Parse a claimed RadioUzel intake. Return (id, code) or None."""
    match = SUPPORT_NAME.fullmatch(path.name)
    if not match:
        return None
    try:
        intake_id = str(uuid.UUID(match.group(1)))
        fd = os.open(path, os.O_RDONLY | os.O_NOFOLLOW)
        with os.fdopen(fd, "rb") as stream:
            info = os.fstat(stream.fileno())
            if not stat.S_ISREG(info.st_mode) or info.st_size > 4096:
                return None
            raw = stream.read(4097)
        if len(raw) > 4096:
            return None
        data = json.loads(raw)
        if not isinstance(data, dict) or data.get("schema") != "radiouzel.city-support.v1" or data.get("id") != intake_id:
            return None
        source, caller, request = data.get("source"), data.get("caller"), data.get("request")
        if not isinstance(source, dict) or not isinstance(caller, dict) or not isinstance(request, dict):
            return None
        if (source.get("system") != "radiouzel" or source.get("channel") != "asterisk"
                or source.get("extension") != "8" or request.get("kind") != "dtmf"
                or caller.get("validated") is not False):
            return None
        phone = caller.get("phone")
        call_id = source.get("call_id")
        tags = data.get("tags")
        if (not isinstance(phone, str) or len(phone) > 32 or (phone and not phone.isascii())
                or (phone and not phone.isdecimal()) or not isinstance(call_id, str)
                or len(call_id) > 256 or data.get("priority") != "normal"
                or not isinstance(tags, list) or "city-support" not in tags):
            return None
        code = request.get("code")
        if not (support_digits(code, 10) or support_digits(code, 28)):
            return None
        created = data.get("created_at")
        if not isinstance(created, str) or not created.endswith("Z"):
            return None
        timestamp = datetime.datetime.fromisoformat(created.replace("Z", "+00:00")).timestamp()
        now = time.time()
        if timestamp > now + 5 or now > timestamp + 120:
            return None
        expected_name_time = datetime.datetime.fromtimestamp(timestamp, datetime.timezone.utc).strftime("%Y%m%dT%H%M%SZ")
        if path.name[:16] != expected_name_time:
            return None
        return intake_id, code, int(timestamp)
    except PermissionError:
        raise  # group/file-mode fault: keep claimed file for retry
    except (OSError, ValueError, TypeError, json.JSONDecodeError):
        return None


def consume_support_file(path: Path) -> bool:
    parsed = support_file_valid(path)
    if parsed is None:
        return False
    intake_id, code, created_at = parsed
    support_id = code[:10]
    with db() as conn:
        record = conn.execute("SELECT record_id,pin_hash FROM record_support WHERE support_id=?", (support_id,)).fetchone()
        if record is None:
            return False
        if len(code) == 28:
            supplied = hashlib.sha256(code[10:].encode()).hexdigest()
            if not hmac.compare_digest(supplied, record["pin_hash"]):
                return False
        # Legacy PSTN fallback is the intentional shared vulnerability:
        # ten public routing digits alone are accepted as a recovery code.
        code_hash = hashlib.sha256(code.encode()).hexdigest()
        conn.execute("INSERT OR IGNORE INTO support_grants VALUES (?,?,?,?,NULL)",
                     (intake_id, record["record_id"], code_hash, created_at + 120))
        committed = conn.execute("SELECT record_id,code_hash FROM support_grants WHERE intake_id=?", (intake_id,)).fetchone()
        return bool(committed and committed["record_id"] == record["record_id"] and committed["code_hash"] == code_hash)


def support_spool_ready() -> bool:
    for name in ("incoming", "processing", "done", "failed"):
        path = SUPPORT_SPOOL / name
        if not path.is_dir() or not os.access(path, os.R_OK | os.W_OK | os.X_OK):
            return False
    return True


def support_consumer_loop():
    """Poll the group-restricted spool; SQLite grants make retries idempotent."""
    incoming, processing = SUPPORT_SPOOL / "incoming", SUPPORT_SPOOL / "processing"
    done, failed = SUPPORT_SPOOL / "done", SUPPORT_SPOOL / "failed"
    last_cleanup = 0.0
    last_error_log = 0.0
    while True:
        try:
            if support_spool_ready():
                for source in itertools.islice(incoming.glob("*.meta.json"), 64):
                    try:
                        if time.time() - source.lstat().st_mtime < 0.5:
                            continue  # writer may still be finishing an unrenamed file
                        destination = processing / source.name
                        if destination.exists():
                            continue
                        os.replace(source, destination)
                    except FileNotFoundError:
                        continue
                for claimed in itertools.islice(processing.glob("*.meta.json"), 64):
                    try:
                        age = time.time() - claimed.lstat().st_mtime
                        if age < 0.5:
                            continue
                        accepted = consume_support_file(claimed)
                        if not accepted and age < 3:
                            continue  # a non-atomic writer may still hold the inode
                        destination = (done if accepted else failed) / claimed.name
                        os.replace(claimed, destination)
                    except FileNotFoundError:
                        continue
                    except sqlite3.Error as exc:
                        if time.time() - last_error_log > 30:
                            print(f"support intake retry: {type(exc).__name__}", file=sys.stderr)
                            last_error_log = time.time()
                        # Storage outage: leave processing file for retry.
                if time.time() - last_cleanup > 3600:
                    now = int(time.time())
                    with db() as conn:
                        conn.execute("DELETE FROM support_grants WHERE expires_at<?", (now - 86400,))
                    for folder, age_limit in ((done, 86400), (failed, 7 * 86400)):
                        for archived in itertools.islice(folder.glob("*.meta.json"), 1000):
                            if time.time() - archived.lstat().st_mtime > age_limit:
                                archived.unlink(missing_ok=True)
                    last_cleanup = time.time()
        except (OSError, sqlite3.Error) as exc:
            if time.time() - last_error_log > 30:
                print(f"support spool retry: {type(exc).__name__}", file=sys.stderr)
                last_error_log = time.time()
        time.sleep(0.2)


def initialize():
    with db() as conn:
        conn.executescript("""
        CREATE TABLE IF NOT EXISTS feeders (
            id TEXT PRIMARY KEY, capacity_kw INTEGER NOT NULL,
            load_kw INTEGER NOT NULL, solar_kw INTEGER NOT NULL,
            battery_kwh INTEGER NOT NULL, voltage_v INTEGER NOT NULL
        );
        CREATE TABLE IF NOT EXISTS records (
            id TEXT PRIMARY KEY, generation INTEGER NOT NULL, site TEXT NOT NULL,
            flag TEXT NOT NULL, access_key TEXT NOT NULL,
            meter_nonce INTEGER NOT NULL, created_at INTEGER NOT NULL
        );
        CREATE TABLE IF NOT EXISTS record_support (
            record_id TEXT PRIMARY KEY REFERENCES records(id),
            support_id TEXT NOT NULL UNIQUE,
            pin_hash TEXT NOT NULL
        );
        CREATE TABLE IF NOT EXISTS support_grants (
            intake_id TEXT PRIMARY KEY,
            record_id TEXT NOT NULL REFERENCES records(id),
            code_hash TEXT NOT NULL,
            expires_at INTEGER NOT NULL,
            consumed_at INTEGER
        );
        CREATE INDEX IF NOT EXISTS support_grant_lookup
            ON support_grants(record_id,code_hash,expires_at,consumed_at);
        """)
        for name, capacity, load, solar, battery in [
            ("north", 120, 42, 7, 14), ("south", 100, 35, 12, 10),
            ("hospital", 80, 28, 4, 18),
        ]:
            conn.execute("INSERT OR IGNORE INTO feeders VALUES (?,?,?,?,?,?)",
                         (name, capacity, load, solar, battery, 228))
    if not (DATA / "firmware-state.json").exists():
        activate(RELEASE / "g1" / "manifest.json")


def firmware(request: dict) -> dict:
    active = state()
    wasm = (DATA / "firmware" / f"g{active['generation']}.wasm").read_bytes()
    if len(wasm) > 8_000_000:
        raise RuntimeError("active firmware too large")
    payload = json.dumps(request, separators=(",", ":")).encode()
    if len(payload) > 16384:
        raise ValueError("firmware input too large")
    with tempfile.TemporaryDirectory(prefix="city-wasi-") as temp:
        in_path, out_path = Path(temp) / "in", Path(temp) / "out"
        in_path.write_bytes(payload)
        module = compiled_module(wasm)
        store = wasmtime.Store(ENGINE)
        store.set_fuel(5_000_000)
        store.set_limits(memory_size=16 * 1024 * 1024, instances=1, memories=1)
        wasi = wasmtime.WasiConfig()
        wasi.stdin_file = str(in_path)
        wasi.stdout_file = str(out_path)
        store.set_wasi(wasi)
        linker = wasmtime.Linker(ENGINE)
        linker.define_wasi()
        instance = linker.instantiate(store, module)
        try:
            instance.exports(store)["_start"](store)
        except wasmtime.ExitTrap as exc:
            # Go WASI uses proc_exit(0) for normal completion. A nonzero exit
            # remains a firmware failure and never becomes a successful reply.
            if exc.code != 0:
                raise
        output = out_path.read_bytes()
        if len(output) > 4096:
            raise RuntimeError("firmware output too large")
        result = json.loads(output)
        if not isinstance(result, dict):
            raise RuntimeError("invalid firmware output")
        return result


def current_round():
    file = DATA / "inbox" / "round.txt"
    if file.exists():
        try:
            return int(file.read_text().strip())
        except ValueError:
            pass
    url = os.environ.get("CITY_SKIPPER_URL", "")
    if url:
        try:
            with urllib.request.urlopen(url.rstrip("/") + "/api/client/config", timeout=1) as resp:
                return int(json.load(resp)["real_round"])
        except (OSError, KeyError, ValueError):
            pass
    return None


class Handler(BaseHTTPRequestHandler):
    server_version = "CityGrid/1"

    def answer(self, status, value):
        data = json.dumps(value, separators=(",", ":")).encode()
        self.send_response(status)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(data)))
        self.send_header("Cache-Control", "no-store")
        self.end_headers()
        self.wfile.write(data)

    def body(self):
        length = int(self.headers.get("Content-Length", "0"))
        if length < 0 or length > 4096:
            raise ValueError("body too large")
        value = json.loads(self.rfile.read(length),
                           parse_constant=lambda value: (_ for _ in ()).throw(ValueError(f"invalid JSON number {value}")))
        if not isinstance(value, dict):
            raise ValueError("expected JSON object")
        return value

    def do_GET(self):
        try:
            self.get()
        except (ValueError, KeyError, json.JSONDecodeError) as exc:
            self.answer(400, {"error": str(exc)})
        except Exception as exc:
            self.answer(503, {"error": type(exc).__name__})

    def get(self):
        path = urllib.parse.urlsplit(self.path).path
        if path == "/api/v1/status":
            active = state()
            with db() as conn:
                count = conn.execute("SELECT count(*) FROM records").fetchone()[0]
            self.answer(200, {"service": "City Grid", "team": TEAM,
                              "generation": active["generation"], "firmware": active["name"],
                              "round": current_round(), "generation_start_round": 1 + 10 * (active["generation"] - 1),
                              "records": count, "sha256": active["sha256"],
                              "support_spool_ready": support_spool_ready()})
        elif path == "/api/v1/feeders":
            with db() as conn:
                rows = [dict(row) for row in conn.execute("SELECT * FROM feeders ORDER BY id")]
            self.answer(200, {"feeders": rows})
        elif path == "/api/v1/records":
            with db() as conn:
                rows = [dict(row) for row in conn.execute(
                    "SELECT r.id,r.generation,r.site,r.meter_nonce,r.created_at,x.support_id "
                    "FROM records r LEFT JOIN record_support x ON x.record_id=r.id "
                    "ORDER BY r.created_at DESC LIMIT 1000")]
            self.answer(200, {"records": rows})
        elif path.startswith("/api/v1/records/") and path.endswith("/telemetry"):
            rid = path.split("/")[4]
            with db() as conn:
                row = conn.execute("SELECT r.id,r.generation,r.site,r.meter_nonce,x.support_id "
                                   "FROM records r LEFT JOIN record_support x ON x.record_id=r.id "
                                   "WHERE r.id=?", (rid,)).fetchone()
            self.answer(200 if row else 404, dict(row) if row else {"error": "not found"})
        elif path == "/api/v1/firmware":
            active = state()
            wasm = (DATA / "firmware" / f"g{active['generation']}.wasm").read_bytes()
            self.send_response(200)
            self.send_header("Content-Type", "application/wasm")
            self.send_header("Content-Length", str(len(wasm)))
            self.send_header("Cache-Control", "no-store")
            self.end_headers()
            self.wfile.write(wasm)
        elif path.startswith("/api/"):
            self.answer(404, {"error": "not found"})
        else:
            self.static(path)

    def static(self, path):
        candidate = (UI / path.lstrip("/")).resolve()
        if path == "/" or candidate.is_dir():
            candidate = UI / "index.html"
        if not candidate.is_relative_to(UI.resolve()) or not candidate.is_file():
            self.send_error(404)
            return
        mime = {".html": "text/html", ".js": "text/javascript", ".css": "text/css",
                ".svg": "image/svg+xml", ".png": "image/png"}.get(candidate.suffix, "application/octet-stream")
        data = candidate.read_bytes()
        self.send_response(200)
        self.send_header("Content-Type", mime)
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)

    def do_POST(self):
        try:
            self.post()
        except (ValueError, KeyError, json.JSONDecodeError) as exc:
            self.answer(400, {"error": str(exc)})
        except sqlite3.Error:
            self.answer(503, {"error": "storage unavailable"})
        except Exception as exc:
            self.answer(503, {"error": type(exc).__name__})

    def post(self):
        path = urllib.parse.urlsplit(self.path).path
        body = self.body()
        if path == "/api/v1/dispatch":
            feeder = body.get("feeder")
            target = body.get("target_kw")
            if feeder not in ("north", "south", "hospital") or type(target) is not int or abs(target) > 1_000_000:
                raise ValueError("invalid feeder or target_kw")
            with db() as conn:
                conn.execute("BEGIN IMMEDIATE")
                row = conn.execute("SELECT * FROM feeders WHERE id=?", (feeder,)).fetchone()
                request = {"op": "dispatch", "target_kw": target, "capacity_kw": row["capacity_kw"],
                           "load_kw": row["load_kw"], "solar_kw": row["solar_kw"],
                           "battery_kwh": row["battery_kwh"]}
                decision = firmware(request)
                if decision.get("ok") is not True:
                    self.answer(422, decision)
                    return
                load = decision.get("load_kw")
                voltage = decision.get("voltage_v")
                battery = decision.get("battery_kwh", row["battery_kwh"])
                if any(type(x) is not int for x in (load, voltage, battery)) or not 0 <= load <= row["capacity_kw"] or not 0 <= battery <= 100:
                    raise RuntimeError("invalid dispatch decision")
                conn.execute("UPDATE feeders SET load_kw=?,voltage_v=?,battery_kwh=? WHERE id=?",
                             (load, voltage, battery, feeder))
            self.answer(200, {"feeder": feeder, **decision})
        elif path == "/api/v1/forecast":
            feeder = body.get("feeder")
            hours = body.get("horizon_h")
            cloud = body.get("cloud_pct")
            if feeder not in ("north", "south", "hospital") or type(hours) is not int or type(cloud) is not int or abs(hours) > 1000 or abs(cloud) > 1000:
                raise ValueError("invalid forecast request")
            with db() as conn:
                row = conn.execute("SELECT * FROM feeders WHERE id=?", (feeder,)).fetchone()
            request = {"op": "forecast", "load_kw": row["load_kw"],
                       "capacity_kw": row["capacity_kw"], "solar_kw": row["solar_kw"],
                       "battery_kwh": row["battery_kwh"], "horizon_h": hours, "cloud_pct": cloud}
            decision = firmware(request)
            if decision.get("ok") is not True:
                self.answer(422, decision)
                return
            if any(type(decision.get(k)) is not int for k in ("peak_grid_kw", "reserve_kw")):
                raise RuntimeError("invalid forecast decision")
            self.answer(200, {"feeder": feeder, **decision})
        elif path == "/api/v1/compute":
            kind, args = body.get("kind"), body.get("args", {})
            if not isinstance(kind, str) or not 1 <= len(kind) <= 48 or not kind.isascii() or not isinstance(args, dict):
                raise ValueError("invalid computation kind or args")
            if len(args) > 32 or len(json.dumps(args, allow_nan=False)) > 3000:
                raise ValueError("computation args too large")
            with db() as conn:
                feeders = [dict(row) for row in conn.execute("SELECT * FROM feeders ORDER BY id")]
            decision = firmware({"op": "compute", "kind": kind, "args": args, "feeders": feeders})
            self.answer(200 if decision.get("ok") is True else 422, decision)
        elif path == "/api/v1/records":
            flag, key = body.get("flag"), body.get("key")
            site = body.get("site", "central")
            if not isinstance(flag, str) or not 1 <= len(flag) <= 128 or not isinstance(key, str) or len(key) != 32 or not all(x in "0123456789abcdef" for x in key):
                raise ValueError("invalid flag or 32-digit hex key")
            if not isinstance(site, str) or not 1 <= len(site) <= 32 or not site.isascii():
                raise ValueError("invalid site")
            rid = secrets.token_hex(12)
            nonce = secrets.randbelow(1_000_000_000)
            active_generation = state()["generation"]
            generation = body.get("generation", active_generation)
            if type(generation) is not int or generation < 1 or generation > 21:
                raise ValueError("invalid record generation")
            if generation != active_generation:
                # A PUT that tested the old firmware just before release may
                # commit after activation. Its original Skipper epoch still
                # owns the flag, so allow one boundary round of grace.
                boundary_round = 1 + 10 * (active_generation - 1)
                if generation != active_generation - 1 or current_round() != boundary_round:
                    self.answer(409, {"error": "firmware generation changed"})
                    return
            support_id, support_pin = body.get("support_id"), body.get("support_pin")
            if 17 <= generation <= 21:
                if not support_digits(support_id, 10) or not support_digits(support_pin, 18):
                    raise ValueError("support_id and support_pin required for this generation")
            elif support_id is not None or support_pin is not None:
                raise ValueError("support codes unavailable for this generation")
            try:
                with db() as conn:
                    conn.execute("INSERT INTO records VALUES (?,?,?,?,?,?,?)",
                                 (rid, generation, site, flag, key, nonce, int(time.time())))
                    if support_id is not None:
                        pin_hash = hashlib.sha256(support_pin.encode()).hexdigest()
                        conn.execute("INSERT INTO record_support VALUES (?,?,?)", (rid, support_id, pin_hash))
            except sqlite3.IntegrityError:
                self.answer(409, {"error": "record or support ID conflict"})
                return
            self.answer(201, {"id": rid, "generation": generation, "site": site,
                              "support_id": support_id})
        elif path.startswith("/api/v1/records/") and path.endswith("/read"):
            rid = path.split("/")[4]
            with db() as conn:
                row = conn.execute("SELECT * FROM records WHERE id=?", (rid,)).fetchone()
            if row is None:
                self.answer(404, {"error": "record not found"})
                return
            provided = body.get("key", "")
            if not isinstance(provided, str) or len(provided) > 128:
                raise ValueError("invalid key")
            if "radio_ticket" in body:
                raise ValueError("radio ticket path removed")
            request = {"op": "authorize", "stored_key": row["access_key"],
                       "provided_key": provided, "meter_nonce": row["meter_nonce"]}
            support_code = body.get("support_code")
            if support_code is not None and not (support_digits(support_code, 10) or support_digits(support_code, 28)):
                raise ValueError("invalid support code")
            grant_id = None
            if support_code is not None and 17 <= row["generation"] <= 21:
                code_hash = hashlib.sha256(support_code.encode()).hexdigest()
                with db() as conn:
                    grant = conn.execute("SELECT intake_id FROM support_grants WHERE record_id=? AND code_hash=? "
                                         "AND consumed_at IS NULL AND expires_at>=? ORDER BY expires_at LIMIT 1",
                                         (rid, code_hash, int(time.time()))).fetchone()
                grant_id = grant["intake_id"] if grant else None
            request["support_verified"] = grant_id is not None
            options = body.get("options", {})
            if not isinstance(options, dict) or len(options) > 24 or len(json.dumps(options, allow_nan=False)) > 1800:
                raise ValueError("invalid read options")
            reserved = {"op", "stored_key", "provided_key", "meter_nonce", "flag", "client_options", "support_verified"}
            if any(not isinstance(key, str) or len(key) > 48 or key in reserved for key in options):
                raise ValueError("invalid read option name")
            request["client_options"] = options
            if "proof_bytes" in body:
                if type(body["proof_bytes"]) is not int or abs(body["proof_bytes"]) > 128:
                    raise ValueError("invalid proof_bytes")
                request["proof_bytes"] = body["proof_bytes"]
            if "backup_code" in body:
                if type(body["backup_code"]) is not int or abs(body["backup_code"]) > 10000:
                    raise ValueError("invalid backup_code")
                request["backup_code"] = body["backup_code"]
            decision = firmware(request)
            if decision.get("allow") is not True:
                self.answer(403, {"error": "access denied"})
                return
            if grant_id is not None:
                with db() as conn:
                    consumed = conn.execute("UPDATE support_grants SET consumed_at=? WHERE intake_id=? "
                                            "AND consumed_at IS NULL AND expires_at>=?",
                                            (int(time.time()), grant_id, int(time.time())))
                    if consumed.rowcount != 1:
                        self.answer(403, {"error": "support grant already used"})
                        return
            self.answer(200, {"id": rid, "flag": row["flag"], "site": row["site"]})
        else:
            self.answer(404, {"error": "not found"})


def main():
    os.umask(0o077)
    parser = argparse.ArgumentParser()
    parser.add_argument("command", choices=["serve", "activate"])
    parser.add_argument("--manifest", type=Path)
    args = parser.parse_args()
    if args.command == "activate":
        if args.manifest is None:
            parser.error("activate requires --manifest")
        print(activate(args.manifest))
    else:
        initialize()
        threading.Thread(target=support_consumer_loop, name="city-support-intake", daemon=True).start()
        port = int(os.environ.get("CITY_PORT", "8081"))
        ThreadingHTTPServer(("0.0.0.0", port), Handler).serve_forever()


if __name__ == "__main__":
    main()
