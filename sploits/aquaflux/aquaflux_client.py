"""Small ordinary-player client for the public Aquaflux enrollment/API.

Only public report references are accepted as attack data. Each invocation
creates its own unrelated player identity; victim credentials are never used.
"""
from __future__ import annotations

import json
import os
import secrets
import ssl
import tempfile
import time
from contextlib import contextmanager
from datetime import datetime, timezone
from pathlib import Path
from typing import Any, Iterator

import requests
import urllib3
from cryptography import x509
from cryptography.hazmat.primitives import hashes, serialization
from cryptography.hazmat.primitives.asymmetric import ec

GROUP = "water.aquaflux.ctf"
ENROLLMENT_NAMESPACE = "aquaflux-enrollment"
API = f"/apis/{GROUP}/v1"


class AquafluxError(RuntimeError):
    """A safe, user-facing proof failure."""


@contextmanager
def player_credentials(certificate: str, key: str) -> Iterator[tuple[str, str]]:
    cert_file = key_file = None
    try:
        cert_file = tempfile.NamedTemporaryFile(mode="w", suffix=".crt", delete=False)
        key_file = tempfile.NamedTemporaryFile(mode="w", suffix=".key", delete=False)
        try:
            os.chmod(cert_file.name, 0o600)
            os.chmod(key_file.name, 0o600)
            cert_file.write(certificate)
            key_file.write(key)
        finally:
            cert_file.close()
            key_file.close()
        yield cert_file.name, key_file.name
    finally:
        for item in (cert_file, key_file):
            if item is not None:
                try:
                    os.unlink(item.name)
                except FileNotFoundError:
                    pass


class Client:
    def __init__(self, origin: str, verify: str | bool,
                 credentials: dict[str, str] | None = None):
        self.origin = origin
        self.session = requests.Session()
        self.session.verify = verify
        self.session.headers.update({"Accept": "application/json"})
        self.session.trust_env = False
        self.session.max_redirects = 0
        self.credentials = credentials
        self._credential_files = None

    def __enter__(self) -> "Client":
        if self.credentials is not None:
            cert = self.credentials.get("certificate", "")
            key = self.credentials.get("privateKey", "")
            self._credential_files = player_credentials(cert, key)
            self.session.cert = self._credential_files.__enter__()
        return self

    def __exit__(self, *_: Any) -> None:
        self.session.close()
        if self._credential_files is not None:
            self._credential_files.__exit__(None, None, None)

    def request(self, method: str, path: str, body: Any = None,
                content_type: str = "application/json") -> requests.Response:
        if not path.startswith("/") or path.startswith("//") or "#" in path:
            raise AquafluxError("invalid API request path")
        data = None if body is None else json.dumps(body, separators=(",", ":"))
        headers = {"Content-Type": content_type} if data is not None else {}
        try:
            response = self.session.request(
                method, self.origin + path, data=data, headers=headers,
                timeout=(5, 10), allow_redirects=False,
            )
            # Bound memory use and avoid retaining arbitrary server diagnostics.
            if response.content and len(response.content) > 4 << 20:
                raise AquafluxError("API response exceeds 4 MiB")
            return response
        except requests.RequestException as exc:
            raise AquafluxError(f"{method} {path}: {type(exc).__name__}") from None

    def get(self, path: str) -> requests.Response:
        return self.request("GET", path)

    def post(self, path: str, body: Any) -> requests.Response:
        return self.request("POST", path, body)

    def patch(self, path: str, body: Any,
              content_type: str = "application/merge-patch+json") -> requests.Response:
        return self.request("PATCH", path, body, content_type)

    def delete(self, path: str) -> requests.Response:
        return self.request("DELETE", path,
                            {"apiVersion": "v1", "kind": "DeleteOptions"})

    @staticmethod
    def json(response: requests.Response) -> dict[str, Any]:
        try:
            value = response.json()
        except (requests.JSONDecodeError, ValueError):
            raise AquafluxError("API returned malformed JSON") from None
        if not isinstance(value, dict):
            raise AquafluxError("API returned a non-object JSON value")
        return value

    @staticmethod
    def require(response: requests.Response, operation: str,
                codes: tuple[int, ...] = (200,)) -> dict[str, Any]:
        if response.status_code not in codes:
            raise AquafluxError(f"{operation}: HTTP {response.status_code}")
        return Client.json(response)

    def poll(self, path: str, operation: str, ready,
             timeout: float = 60, interval: float = 0.25) -> dict[str, Any]:
        deadline = time.monotonic() + timeout
        last_status = 0
        while True:
            response = self.get(path)
            last_status = response.status_code
            if response.status_code == 200:
                obj = self.json(response)
                result = ready(obj)
                if result is not None:
                    return result
            if time.monotonic() >= deadline:
                raise AquafluxError(f"{operation}: HTTP {last_status} persisted")
            time.sleep(interval)


def arguments(variant: str, argv: list[str]) -> tuple[str, dict[str, str], str | bool]:
    if len(argv) not in (2, 3):
        raise AquafluxError(f"usage: {variant}/sploit.py HOST PUBLIC_ATTACK_DATA [CA_FILE]")
    host = argv[0] if "://" in argv[0] else "https://" + argv[0]
    try:
        from urllib.parse import urlsplit
        parsed = urlsplit(host)
        if parsed.scheme != "https" or not parsed.hostname or parsed.username:
            raise ValueError
        origin = f"https://{parsed.netloc}".rstrip("/")
        if ":" not in parsed.netloc.rsplit("]", 1)[-1]:
            origin = f"https://{parsed.netloc}:6443"
        attack = json.loads(argv[1])
        if not isinstance(attack, dict) or not all(
                isinstance(attack.get(key), str) and attack[key]
                for key in ("namespace", "name")):
            raise ValueError
    except (ValueError, TypeError, json.JSONDecodeError):
        raise AquafluxError(
            "HOST must be an HTTPS origin and ATTACK_DATA must be public "
            'JSON with "namespace" and "name"') from None

    insecure = os.environ.get("AQUAFLUX_INSECURE") == "1"
    ca_file = argv[2] if len(argv) == 3 else os.environ.get("AQUAFLUX_CA", "")
    if not ca_file and not insecure:
        default = Path(__file__).resolve().parent / "ca.crt"
        ca_file = str(default)
    verify: str | bool = False if insecure else ca_file
    if not insecure and not Path(ca_file).is_file():
        raise AquafluxError(
            "service CA not found; pass CA_FILE, set AQUAFLUX_CA, or use "
            "AQUAFLUX_INSECURE=1 for local testing only")
    if insecure:
        urllib3.disable_warnings(urllib3.exceptions.InsecureRequestWarning)
    return origin, {"namespace": attack["namespace"], "name": attack["name"]}, verify


def enroll(origin: str, verify: str | bool) -> dict[str, str]:
    key = ec.generate_private_key(ec.SECP256R1())
    csr = (x509.CertificateSigningRequestBuilder()
           .subject_name(x509.Name([]))
           .sign(key, hashes.SHA256()))
    csr_pem = csr.public_bytes(serialization.Encoding.PEM).decode()
    key_pem = key.private_bytes(
        serialization.Encoding.PEM,
        serialization.PrivateFormat.PKCS8,
        serialization.NoEncryption(),
    ).decode()
    name = "registration-" + secrets.token_hex(16)
    path = f"{API}/namespaces/{ENROLLMENT_NAMESPACE}/registrations"
    request = {
        "apiVersion": f"{GROUP}/v1", "kind": "Registration",
        "metadata": {"name": name, "namespace": ENROLLMENT_NAMESPACE},
        "spec": {"csr": csr_pem},
    }
    with Client(origin, verify) as anonymous:
        anonymous.require(anonymous.post(path, request), "registration create", (200, 201))

        def ready(reg: dict[str, Any]) -> dict[str, str] | None:
            status = reg.get("status") or {}
            conditions = status.get("conditions") or []
            for condition in conditions:
                if condition.get("type") == "Ready" and condition.get("status") == "True":
                    username = status.get("operatorRef", "")
                    namespace = status.get("namespace", "")
                    certificate = status.get("certificate", "")
                    if not username.startswith("operator-") or not namespace or not certificate:
                        raise AquafluxError("invalid enrolled identity")
                    return {
                        "username": username, "namespace": namespace,
                        "certificate": certificate, "privateKey": key_pem,
                    }
            return None

        return anonymous.poll(path + "/" + name, "attacker enrollment", ready)


def connected(origin: str, verify: str | bool) -> tuple[dict[str, str], Client]:
    attacker = enroll(origin, verify)
    client = Client(origin, verify, attacker)
    client.__enter__()
    return attacker, client


def close(client: Client) -> None:
    client.__exit__(None, None, None)


def now() -> str:
    return datetime.now(timezone.utc).isoformat().replace("+00:00", "Z")


def object_meta(kind: str, namespace: str, name: str) -> dict[str, Any]:
    return {"apiVersion": f"{GROUP}/v1", "kind": kind,
            "metadata": {"name": name, "namespace": namespace}}


def report_path(namespace: str, name: str, version: str = "v1") -> str:
    return f"/apis/{GROUP}/{version}/namespaces/{namespace}/labreports/{name}"


def run(variant: str, exploit) -> None:
    try:
        origin, reference, verify = arguments(variant, os.sys.argv[1:])
        attacker, client = connected(origin, verify)
        try:
            exploit(client, attacker, reference)
        finally:
            close(client)
    except (AquafluxError, KeyError, TypeError, ValueError) as exc:
        print(f"{variant}: {exc}", file=os.sys.stderr)
        raise SystemExit(1)
