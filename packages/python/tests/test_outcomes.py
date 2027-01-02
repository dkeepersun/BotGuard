from __future__ import annotations

import http.server
import json
import pathlib
import threading
import unittest
from typing import Any

from botguard import (
    CallerError,
    Client,
    ProtocolError,
    Signer,
    UnknownResultError,
    VerifyRequest,
    VerifyResult,
)

SECRET_ID = "key_fixture_1"
SECRET_KEY = "s3cret-fixture-key-for-outcomes-test"


class VerifyOutcomeFixturesTests(unittest.TestCase):
    def test_verify_outcomes_v1_fixtures(self) -> None:
        fixture_path = (
            pathlib.Path(__file__).resolve().parents[3]
            / "api"
            / "fixtures"
            / "verify-outcomes-v1.json"
        )
        suite = json.loads(fixture_path.read_text(encoding="utf-8"))
        self.assertEqual(suite["version"], "v1")
        self.assertGreaterEqual(len(suite["cases"]), 36)

        state: dict[str, Any] = {
            "status": 200,
            "headers": {},
            "body": b"{}",
            "calls": 0,
            "redirect_followed": False,
        }
        lock = threading.Lock()

        class Handler(http.server.BaseHTTPRequestHandler):
            def log_message(self, fmt: str, *args: Any) -> None:
                return

            def do_GET(self) -> None:  # noqa: N802
                if self.path == "/redirect-trap":
                    with lock:
                        state["redirect_followed"] = True
                self.send_response(200)
                self.end_headers()
                self.wfile.write(b'{"trap":true}')

            def do_POST(self) -> None:  # noqa: N802
                if self.path == "/redirect-trap":
                    with lock:
                        state["redirect_followed"] = True
                    self.send_response(200)
                    self.end_headers()
                    self.wfile.write(b'{"trap":true}')
                    return

                length = int(self.headers.get("Content-Length", "0"))
                raw = self.rfile.read(length)
                secret_id = self.headers.get("X-BG-Secret-Id", "")
                ts = int(self.headers.get("X-BG-Timestamp", "0"))
                nonce = self.headers.get("X-BG-Nonce", "")
                sig = self.headers.get("X-BG-Signature", "")
                canonical = Signer.canonical("POST", "/v1/verify", ts, nonce, raw)
                signed = (
                    self.path == "/v1/verify"
                    and secret_id == SECRET_ID
                    and Signer.verify(SECRET_KEY, canonical, sig)
                )

                with lock:
                    state["calls"] += 1
                    status = int(state["status"])
                    hdrs = dict(state["headers"])
                    body = bytes(state["body"])

                if not signed:
                    self.send_response(401)
                    self.send_header("Content-Type", "application/json")
                    self.end_headers()
                    self.wfile.write(b'{"code":"UNAUTHORIZED","message":"bad test signature"}')
                    return

                self.send_response(status)
                for k, v in hdrs.items():
                    self.send_header(k, v)
                self.send_header("Content-Length", str(len(body)))
                self.end_headers()
                self.wfile.write(body)

        server = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        thread = threading.Thread(target=server.serve_forever, daemon=True)
        thread.start()
        self.addCleanup(server.server_close)
        self.addCleanup(server.shutdown)

        host, port = server.server_address[:2]
        endpoint = f"http://{host}:{port}"

        verify_req = VerifyRequest(
            app_key=suite["request"]["app_key"],
            action=suite["request"]["action"],
            token=suite["request"]["token"],
            request_id=suite["request"]["request_id"],
        )

        for tc in suite["cases"]:
            with self.subTest(case=tc["name"]):
                exp = tc["expect"]
                with lock:
                    state["status"] = tc["response"]["status"]
                    state["headers"] = tc["response"].get("headers", {})
                    state["body"] = tc["response"].get("body", "").encode("utf-8")
                    state["calls"] = 0
                    state["redirect_followed"] = False

                non_retryable = exp["outcome"] == "caller_error" or (
                    exp["outcome"] == "unknown"
                    and (exp["protocol"] is True or exp["status"] == 429)
                )
                client = Client(
                    endpoint,
                    SECRET_ID,
                    SECRET_KEY,
                    app_key=verify_req.app_key,
                    retries=2 if non_retryable else 0,
                )

                if exp["outcome"] == "passed":
                    res = client.verify(verify_req)
                    self.assertIsInstance(res, VerifyResult)
                    self.assertTrue(res.passed)
                    self.assertFalse(res.rejected)
                    self.assertIsNone(res.reason)
                    self.assertEqual(res.app_key, verify_req.app_key)
                    self.assertEqual(res.action, verify_req.action)
                    self.assertEqual(res.request_id, verify_req.request_id)
                    self.assertEqual(res.verified_at, exp["verified_at"])
                    self.assertEqual(res.challenge_kind, exp["challenge_kind"])
                    self.assertEqual(res.risk_level, exp["risk_level"])
                    self.assertEqual(list(res.risk_reasons), exp["risk_reasons"])
                    self.assertEqual(res.origin, exp["origin"])
                    self.assertEqual(res.step_up(), exp["step_up"])
                    self.assertIs(res.ip_changed(), exp["ip_changed"])

                elif exp["outcome"] == "rejected":
                    res = client.verify(verify_req)
                    self.assertIsInstance(res, VerifyResult)
                    self.assertFalse(res.passed)
                    self.assertTrue(res.rejected)
                    self.assertEqual(res.reason, exp["reason"])
                    self.assertEqual(res.request_id, verify_req.request_id)
                    self.assertIsNone(res.step_up())
                    self.assertFalse(res.ip_changed())

                elif exp["outcome"] == "caller_error":
                    with self.assertRaises(CallerError) as ctx:
                        client.verify(verify_req)
                    err = ctx.exception
                    self.assertNotIsInstance(err, UnknownResultError)
                    self.assertEqual(err.status, exp["status"])
                    self.assertEqual(err.code, exp["code"])
                    self.assertEqual(err.request_id, verify_req.request_id)

                elif exp["outcome"] == "unknown":
                    with self.assertRaises(UnknownResultError) as ctx:
                        client.verify(verify_req)
                    err = ctx.exception
                    self.assertEqual(isinstance(err, ProtocolError), exp["protocol"])
                    self.assertIs(err.protocol, exp["protocol"])
                    self.assertEqual(err.status, exp["status"])
                    self.assertEqual(err.code, exp["code"])
                    self.assertEqual(err.retry_after, exp["retry_after_seconds"])
                    self.assertEqual(err.request_id, verify_req.request_id)

                else:
                    self.fail(f"unexpected fixture outcome: {exp['outcome']}")

                with lock:
                    self.assertEqual(state["calls"], 1)
                    self.assertFalse(state["redirect_followed"])


if __name__ == "__main__":
    unittest.main()
