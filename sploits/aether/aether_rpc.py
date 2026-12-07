import base64
import json
import os
import secrets
import socket
import ssl
import struct
import time

DEFAULT_PORT = 6769
MAX_FRAME = 10 * 1024 * 1024


class TransportError(Exception):
    """Connection/TLS failure."""


class ProtocolError(TransportError):
    """A peer violated the length-prefixed JSON RPC protocol."""


class RpcError(Exception):
    def __init__(self, code):
        super().__init__(code)
        self.code = code


def make_context(ca_file=None):
    ca_file = os.path.join(os.path.dirname(os.path.abspath(__file__)), "ca.crt")
    ctx = ssl.create_default_context(ssl.Purpose.SERVER_AUTH, cafile=ca_file)
    ctx.check_hostname = True
    ctx.verify_mode = ssl.CERT_REQUIRED
    return ctx


def _recv_exact(sock, n, deadline=None, timeout=None):
    buf = bytearray()
    while len(buf) < n:
        if deadline is not None:
            remaining = deadline - time.monotonic()
            if remaining <= 0:
                raise TimeoutError("RPC deadline exceeded")
            sock.settimeout(remaining if timeout is None else min(timeout, remaining))
        chunk = sock.recv(n - len(buf))
        if not chunk:
            raise TransportError("connection closed")
        buf += chunk
    return bytes(buf)


class Client:
    def __init__(self, host, port=None, timeout=10, ca_file=None, server_name=None):
        self.host = host
        self.port = int(port or os.environ.get("AETHER_PORT") or DEFAULT_PORT)
        self.timeout = timeout
        self.ca_file = ca_file
        self.server_name = server_name or os.environ.get(
            "AETHER_SERVER_NAME", "localhost"
        )
        self.sock = None

    def __enter__(self):
        self.connect()
        return self

    def __exit__(self, *a):
        self.close()

    def connect(self):
        try:
            ctx = make_context(self.ca_file)
            raw = socket.create_connection((self.host, self.port), timeout=self.timeout)
            raw.settimeout(self.timeout)
            self.sock = ctx.wrap_socket(raw, server_hostname=self.server_name)
        except (OSError, ssl.SSLError) as e:
            raise TransportError(str(e)) from e

    def close(self):
        if self.sock:
            try:
                self.sock.close()
            except OSError:
                pass
            self.sock = None

    def call(self, op, args=None, deadline=None):
        req_id = secrets.token_hex(8)
        payload = json.dumps({"req_id": req_id, "op": op, "args": args or {}}).encode()
        try:
            if deadline is not None:
                remaining = deadline - time.monotonic()
                if remaining <= 0:
                    raise TimeoutError("RPC deadline exceeded")
                self.sock.settimeout(min(self.timeout, remaining))
            self.sock.sendall(struct.pack(">I", len(payload)) + payload)
            self.sock.settimeout(self.timeout)
            (n,) = struct.unpack(
                ">I", _recv_exact(self.sock, 4, deadline=deadline, timeout=self.timeout)
            )
            if n > MAX_FRAME:
                raise ProtocolError("frame too large")
            data = _recv_exact(self.sock, n, deadline=deadline, timeout=self.timeout)
            self.sock.settimeout(self.timeout)
        except (OSError, ssl.SSLError, TimeoutError) as e:
            raise TransportError(str(e)) from e
        try:
            resp = json.loads(data)
        except ValueError as e:
            raise ProtocolError("bad json") from e
        if not isinstance(resp, dict) or resp.get("req_id") != req_id:
            raise ProtocolError("req_id mismatch")
        if resp.get("result") == "error":
            raise RpcError(str(resp.get("error")))
        if resp.get("result") != "ok":
            raise ProtocolError("bad result")
        return resp

    def account_create(self, login, password, cell_id):
        return self.call(
            "account.create", {"login": login, "password": password, "cell_id": cell_id}
        )["subscriber_id"]

    def login(self, login, password):
        return self.call("session.create", {"login": login, "password": password})[
            "token"
        ]

    def network_status(self):
        return self.call("network.status")

    def subscriber_me(self, token):
        return self.call("subscriber.me", {"token": token})

    def handover_start(self, token, target, key):
        return self.call(
            "handover.start",
            {"token": token, "target_cell_id": target, "idempotency_key": key},
        )

    def handover_status(self, token, hid):
        return self.call("handover.status", {"token": token, "handover_id": hid})

    def dispatch_send(self, token, recipient_id, body):
        return self.call(
            "dispatch.send",
            {"token": token, "recipient_id": recipient_id, "body": body},
        )

    def dispatch_read(self, token, dispatch_id, deadline=None):
        return self.call(
            "dispatch.read",
            {"token": token, "dispatch_id": dispatch_id},
            deadline=deadline,
        )

    def diagnostic_run(self, token, beam_bytes, sample):
        return self.call(
            "diagnostic.run",
            {
                "token": token,
                "beam": base64.b64encode(beam_bytes).decode(),
                "sample": sample,
            },
        )


def wait_for(fn, budget_s, interval=0.2):
    deadline = time.monotonic() + budget_s
    while True:
        if time.monotonic() >= deadline:
            return False

        v = fn()

        if v:
            return v

        remaining = deadline - time.monotonic()
        if remaining <= 0:
            return v

        time.sleep(min(interval, remaining))
