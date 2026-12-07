#!/usr/bin/env python3
"""ForcAD checker for Aether, structured like the omctf checkers."""

import json
import os
import pathlib
import random
import secrets
import ssl
import string
import sys
import time

import checklib

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
from aether_rpc import (
    Client,
    ProtocolError,
    RpcError,
    TransportError,
    wait_for,
)

DIAGNOSTIC_BEAM = pathlib.Path(__file__).with_name("diagnostic.beam")
CATEGORIES = {"poor": (1, 50), "degraded": (51, 100), "good": (101, 1000)}
REQUIRED_OPERATIONS = ("subscriber.me", "handover", "dispatch", "diagnostics")
OPTIONAL_OPERATIONS = ("network.status", "diagnostics.extra")


def random_string(minimum, maximum):
    alphabet = string.ascii_letters + string.digits
    return "".join(
        secrets.choice(alphabet)
        for _ in range(minimum + secrets.randbelow(maximum - minimum + 1))
    )


def traffic_plan():
    rng = random.SystemRandom()
    operations = list(REQUIRED_OPERATIONS)
    operations.extend(op for op in OPTIONAL_OPERATIONS if rng.random() < 0.55)
    tail = operations[1:]
    rng.shuffle(tail)
    categories = list(CATEGORIES)
    rng.shuffle(categories)
    return {
        "operations": [operations[0]] + tail,
        "categories": categories,
        "samples": {
            category: rng.randint(*CATEGORIES[category]) for category in categories
        },
        "delays": [rng.random() / 4 for _ in range(len(operations) - 1)],
        "sender_cell": rng.randrange(3),
        "recipient_cell": rng.randrange(3),
        "handover_cell": rng.randrange(3),
        "message_size": rng.randint(12, 96),
    }


class Checker(checklib.BaseChecker):
    vulns = 1
    timeout = 60
    uses_attack_data = True

    def __init__(self, host):
        super().__init__(host)
        self.port = int(os.environ.get("AETHER_PORT", "6769"))

    def action(self, action, *args, **kwargs):
        try:
            super().action(action, *args, **kwargs)
        except self.get_check_finished_exception():
            raise
        except ProtocolError as exc:
            self.cquit(checklib.Status.MUMBLE, "Invalid RPC response", str(exc))
        except (TransportError, TimeoutError, OSError, ssl.SSLError) as exc:
            self.cquit(checklib.Status.DOWN, "Connection error", type(exc).__name__)
        except RpcError as exc:
            self.cquit(checklib.Status.MUMBLE, "Invalid RPC response", exc.code)
        except (KeyError, TypeError, AttributeError, ValueError) as exc:
            self.cquit(
                checklib.Status.MUMBLE, "Invalid service response", type(exc).__name__
            )

    def client(self):
        return Client(self.host, self.port)

    def new_account(self, client: Client, cell_id):
        login = checklib.rnd_username()
        password = checklib.rnd_password()
        subscriber_id = client.account_create(login, password, cell_id)
        token = client.login(login, password)

        return login, password, subscriber_id, token

    def cells(self, client):
        status = client.network_status()
        cells = status.get("cells")
        self.assert_(
            isinstance(cells, list) and len(cells) >= 3,
            "network.status must contain at least three cells",
        )

        for cell in cells:
            self.assert_(cell.get("available") is True, "A cell is unavailable")
            self.assert_in(cell.get("version"), (1, 2), "Invalid cell version")

        maintenance = status.get("maintenance")
        self.assert_(
            maintenance is None
            or (isinstance(maintenance, dict) and "stage" in maintenance),
            "Invalid maintenance status",
        )

        return [cell["id"] for cell in cells]

    def expect_error(self, code, function, description):
        try:
            function()
        except RpcError as exc:
            self.assert_eq(exc.code, code, f"{description}: unexpected RPC error")
            return
        self.assert_(False, f"{description}: expected {code}")

    def wait_delivered(self, client, token, dispatch_id, expected=None):
        last = {}

        def poll():
            nonlocal last
            last = client.dispatch_read(token, dispatch_id)
            return last.get("status") == "delivered"

        self.assert_(
            wait_for(poll, 10), "Dispatch was not delivered", checklib.Status.DOWN
        )
        if expected is not None:
            self.assert_eq(
                last.get("body"),
                expected,
                "Dispatch body mismatch",
                checklib.Status.CORRUPT,
            )
        return last

    def check_identity(self, client, token, subscriber_id, cell_id):
        identity = client.subscriber_me(token)
        self.assert_eq(
            identity.get("subscriber_id"), subscriber_id, "subscriber.me ID mismatch"
        )
        self.assert_eq(identity.get("cell_id"), cell_id, "subscriber.me cell mismatch")

    def check_handover(
        self, client, token, foreign_token, cells, target, subscriber_id=None
    ):
        if subscriber_id is not None:
            current = client.subscriber_me(token).get("cell_id")
            if target == current:
                target = random.choice([cell for cell in cells if cell != current])

        key = "k" + secrets.token_hex(6)
        accepted = client.handover_start(token, target, key)
        handover_id = accepted.get("handover_id")
        self.assert_eq(accepted.get("status"), "accepted", "Handover was not accepted")
        self.assert_(str(handover_id).startswith("ho_"), "Invalid handover ID")

        def committed():
            result = client.handover_status(token, handover_id)
            return result if result.get("status") == "committed" else None

        result = wait_for(committed, 15)
        self.assert_(bool(result), "Handover was not committed", checklib.Status.DOWN)

        replayed = client.handover_start(token, target, key)
        self.assert_eq(
            replayed.get("handover_id"), handover_id, "Handover replay changed its ID"
        )

        other_target = next(cell for cell in cells if cell != target)
        self.expect_error(
            "conflict",
            lambda: client.handover_start(token, other_target, key),
            "Handover key reused for another target",
        )
        self.assert_eq(
            result.get("cell_id"), target, "Handover committed to wrong cell"
        )
        self.assert_eq(
            client.subscriber_me(token).get("cell_id"),
            target,
            "Subscriber cell was not updated",
        )
        self.expect_error(
            "not_found",
            lambda: client.handover_status(foreign_token, handover_id),
            "Foreign handover status",
        )
        self.expect_error(
            "conflict",
            lambda: client.handover_start(token, target, "k" + secrets.token_hex(6)),
            "Handover to current cell",
        )
        self.expect_error(
            "not_found",
            lambda: client.handover_start(
                token, "cell_nope_" + secrets.token_hex(3), "k" + secrets.token_hex(6)
            ),
            "Handover to unknown cell",
        )

        return handover_id, key

    def check_dispatch(self, client, sender_token, recipient_token, recipient_id, size):
        body = random_string(size, size)
        accepted = client.dispatch_send(sender_token, recipient_id, body)
        dispatch_id = accepted.get("dispatch_id")
        self.assert_eq(accepted.get("status"), "accepted", "Dispatch was not accepted")
        self.assert_(str(dispatch_id).isdigit(), "Invalid dispatch ID")
        self.wait_delivered(client, recipient_token, dispatch_id, body)
        self.expect_error(
            "not_found",
            lambda: client.dispatch_read(sender_token, dispatch_id),
            "Foreign dispatch read",
        )
        self.expect_error(
            "not_found",
            lambda: client.dispatch_read(
                recipient_token, str(secrets.randbelow(10**9) + 10**9)
            ),
            "Unknown dispatch read",
        )

    def check_diagnostics(self, client, token, categories, samples):
        beam = DIAGNOSTIC_BEAM.read_bytes()

        for category in categories:
            result = client.diagnostic_run(token, beam, samples[category])
            self.assert_eq(
                result.get("category"),
                category,
                f"Diagnostic category mismatch for {samples[category]}",
            )

        self.expect_error(
            "invalid_module",
            lambda: client.diagnostic_run(token, b"notabeam", 1),
            "Invalid diagnostic module",
        )

    def check(self):
        plan = traffic_plan()

        with self.client() as client:
            cells = self.cells(client)

            _, _, sender_id, sender_token = self.new_account(
                client, cells[plan["sender_cell"]]
            )

            _, _, recipient_id, recipient_token = self.new_account(
                client, cells[plan["recipient_cell"]]
            )

            for index, operation in enumerate(plan["operations"]):
                if index:
                    time.sleep(plan["delays"][index - 1])

                if operation == "subscriber.me":
                    self.check_identity(
                        client, sender_token, sender_id, cells[plan["sender_cell"]]
                    )

                elif operation == "handover":
                    self.check_handover(
                        client,
                        sender_token,
                        recipient_token,
                        cells,
                        cells[plan["handover_cell"]],
                        sender_id,
                    )

                elif operation == "dispatch":
                    self.check_dispatch(
                        client,
                        sender_token,
                        recipient_token,
                        recipient_id,
                        plan["message_size"],
                    )

                elif operation == "diagnostics":
                    self.check_diagnostics(
                        client, recipient_token, plan["categories"], plan["samples"]
                    )

                elif operation == "network.status":
                    self.cells(client)

                elif operation == "diagnostics.extra":
                    category = random.choice(list(CATEGORIES))
                    sample = random.randint(*CATEGORIES[category])
                    self.check_diagnostics(
                        client, recipient_token, [category], {category: sample}
                    )

        self.cquit(checklib.Status.OK)

    def put(self, flag_id, flag, vuln):
        with self.client() as client:
            cells = self.cells(client)

            _, _, _, sender_token = self.new_account(
                client, cells[random.randrange(len(cells))]
            )
            login, password, recipient_id, recipient_token = self.new_account(
                client, cells[random.randrange(len(cells))]
            )

            accepted = client.dispatch_send(sender_token, recipient_id, flag)
            dispatch_id = accepted.get("dispatch_id")

            self.assert_(str(dispatch_id).isdigit(), "Invalid dispatch ID")
            self.wait_delivered(client, recipient_token, dispatch_id, flag)

        private = {"dispatch_id": dispatch_id, "login": login, "password": password}
        public = {"dispatch_id": dispatch_id, "recipient_id": recipient_id}

        self.cquit(
            checklib.Status.OK,
            json.dumps(public, separators=(",", ":")),
            json.dumps(private, separators=(",", ":")),
        )

    def get(self, flag_id, flag, _):
        try:
            private = json.loads(flag_id)
            dispatch_id = private["dispatch_id"]
            login, password = private["login"], private["password"]
        except (ValueError, TypeError, KeyError):
            self.cquit(checklib.Status.CORRUPT, "Invalid private flag ID")

        with self.client() as client:
            try:
                token = client.login(login, password)
            except RpcError as exc:
                self.cquit(
                    checklib.Status.CORRUPT, "Stored credentials rejected", exc.code
                )

            deadline = time.monotonic() + 10
            last = {}

            def poll():
                nonlocal last
                try:
                    last = client.dispatch_read(token, dispatch_id, deadline=deadline)
                    return last if last.get("status") == "delivered" else False
                except RpcError as exc:
                    if exc.code == "unavailable":
                        return False
                    raise

            try:
                result = wait_for(poll, 10)
                self.assert_(
                    bool(result), "Flag temporarily unavailable", checklib.Status.DOWN
                )
                repeated = client.dispatch_read(token, dispatch_id)
            except RpcError as exc:
                self.cquit(checklib.Status.CORRUPT, "Stored flag unavailable", exc.code)

            self.assert_eq(
                result.get("body"),
                flag,
                "Flag mismatch",
                checklib.Status.CORRUPT,
            )

            self.assert_eq(
                repeated.get("body"),
                flag,
                "Repeated flag read mismatch",
                checklib.Status.CORRUPT,
            )

        self.cquit(checklib.Status.OK)


def main():
    host = sys.argv[2]
    checker = Checker(host)

    try:
        action = sys.argv[1]
        arguments = sys.argv[3:]

        checker.action(action, *arguments)
    except checker.get_check_finished_exception():
        checklib.cquit(checklib.Status(checker.status), checker.public, checker.private)


if __name__ == "__main__":
    main()
