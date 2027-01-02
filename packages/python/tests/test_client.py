from __future__ import annotations

import email.utils
import http.server
import json
import pathlib
import threading
import time
import unittest
from typing import Any, Callable

from botguard import (
    MIN_TIMEOUT,
    REASON_EXACT_IP_CHANGED,
    REASON_INTENT_MISMATCH,
    REASON_IP_CHANGED,
    REASON_ORIGIN_NOT_ALLOWED,
    REASON_TOKEN_EXPIRED,
    REASON_TOKEN_INVALID,
    REASON_VERIFY_IP_CHANGED,
    STEP_UP_DEGRADED,
    STEP_UP_FALLBACK,
    STEP_UP_HIGH_RISK,
    TOKEN_HEADER,
    CallerError,
    Client,
    Guard,
    ProtocolError,
    Signer,
    TransportResponse,
    UnknownResultError,
    VerifyRequest,
    VerifyResult,
    error_response,
    hash_intent,
    new_request_id,
    reject_response,
)

TEST_SECRET_ID = "key_test_1"
TEST_SECRET_KEY = "s3cret-key-super-confidential"
TEST_APP = "app_test_1"


def pass_envelope(body: dict[str, Any], **extra: Any) -> bytes:
    data: dict[str, Any] = {
        "success": True,
        "app_key": body["app_key"],
        "action": body["action"],
        "verified_at": 1790000030,
        "challenge_kind": "slider",
        "risk_level": "medium",
        "risk_reasons": ["NO_SIGNALS", 3],
        "origin": "https://m.shop.example",
    }
    data.update(extra)
    return json.dumps({"code": "OK", "data": data, "request_id": "gw-req"}).encode("utf-8")


class _MockGateway:
    """Real ThreadingHTTPServer validating BG1-HMAC-SHA256 signatures."""

    def __init__(
        self,
        reply: Callable[[int, dict[str, Any]], tuple[int, dict[str, str], bytes]],
        delay_seconds: float = 0.0,
    ) -> None:
        self.reply = reply
        self.delay_seconds = delay_seconds
        self.calls: list[dict[str, Any]] = []
        self.redirect_followed = False
        self._lock = threading.Lock()

        outer = self

        class Handler(http.server.BaseHTTPRequestHandler):
            def log_message(self, fmt: str, *args: Any) -> None:
                return

            def do_GET(self) -> None:  # noqa: N802
                if self.path == "/redirect-trap":
                    outer.redirect_followed = True
                self.send_response(200)
                self.end_headers()
                self.wfile.write(b'{"trap":true}')

            def do_POST(self) -> None:  # noqa: N802
                if self.path == "/redirect-trap":
                    outer.redirect_followed = True
                    self.send_response(200)
                    self.end_headers()
                    self.wfile.write(b'{"trap":true}')
                    return

                if outer.delay_seconds > 0:
                    time.sleep(outer.delay_seconds)

                length = int(self.headers.get("Content-Length", "0"))
                raw = self.rfile.read(length)
                secret_id = self.headers.get("X-BG-Secret-Id", "")
                ts_raw = self.headers.get("X-BG-Timestamp", "")
                nonce = self.headers.get("X-BG-Nonce", "")
                sig = self.headers.get("X-BG-Signature", "")

                try:
                    ts = int(ts_raw)
                    ts_ok = True
                except ValueError:
                    ts = 0
                    ts_ok = False

                canonical = Signer.canonical("POST", "/v1/verify", ts, nonce, raw)
                signed = (
                    self.path == "/v1/verify"
                    and secret_id == TEST_SECRET_ID
                    and ts_ok
                    and 16 <= len(nonce) <= 64
                    and Signer.verify(TEST_SECRET_KEY, canonical, sig)
                )

                with outer._lock:
                    outer.calls.append(
                        {
                            "body": raw.decode("utf-8", errors="replace"),
                            "nonce": nonce,
                            "timestamp": ts_raw,
                            "signed": signed,
                        }
                    )
                    attempt = len(outer.calls)

                if not signed:
                    out = b'{"code":"UNAUTHORIZED","message":"bad signature"}'
                    self.send_response(401)
                    self.send_header("Content-Type", "application/json")
                    self.send_header("Content-Length", str(len(out)))
                    self.end_headers()
                    self.wfile.write(out)
                    return

                parsed = json.loads(raw.decode("utf-8")) if raw else {}
                status, headers, payload = outer.reply(attempt, parsed)
                self.send_response(status)
                for k, v in headers.items():
                    self.send_header(k, v)
                if "Content-Type" not in headers:
                    self.send_header("Content-Type", "application/json")
                self.send_header("Content-Length", str(len(payload)))
                self.end_headers()
                try:
                    self.wfile.write(payload)
                except BrokenPipeError:
                    pass

        self.server = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        host, port = self.server.server_address
        self.url = f"http://{host}:{port}"
        self._thread = threading.Thread(
            target=self.server.serve_forever, kwargs={"poll_interval": 0.01}, daemon=True
        )
        self._thread.start()

    def close(self) -> None:
        self.server.shutdown()
        self.server.server_close()
        self._thread.join(timeout=2.0)


class BotGuardClientTests(unittest.TestCase):
    def start_gateway(
        self,
        reply: Callable[[int, dict[str, Any]], tuple[int, dict[str, str], bytes]],
        delay_seconds: float = 0.0,
    ) -> _MockGateway:
        gw = _MockGateway(reply, delay_seconds=delay_seconds)
        self.addCleanup(gw.close)
        return gw

    def test_signer_matches_shared_fixtures(self) -> None:
        fixture_path = (
            pathlib.Path(__file__).resolve().parents[3]
            / "api"
            / "fixtures"
            / "hmac-signature-v1.json"
        )
        fixtures = json.loads(fixture_path.read_text(encoding="utf-8"))
        self.assertGreaterEqual(len(fixtures), 2)

        for fx in fixtures:
            got_canonical = Signer.canonical(
                fx["method"], fx["path"], fx["timestamp"], fx["nonce"], fx["body"]
            )
            self.assertEqual(got_canonical, fx["canonical"], fx["name"])

            got_sig = Signer.sign(fx["secret_key"], got_canonical)
            self.assertEqual(got_sig, fx["signature"], fx["name"])

            self.assertTrue(Signer.verify(fx["secret_key"], got_canonical, fx["signature"]))
            self.assertFalse(
                Signer.verify(fx["secret_key"], got_canonical, fx["signature"].upper())
            )
            self.assertFalse(Signer.verify(fx["secret_key"], got_canonical, "0" * 64))
            self.assertFalse(Signer.verify("wrong-key", got_canonical, fx["signature"]))

        nonce = Signer.new_nonce()
        self.assertRegex(nonce, r"^[A-Za-z0-9_-]{32}$")

    def test_passed_older_gateway_and_rejected(self) -> None:
        gw = self.start_gateway(lambda _n, b: (200, {}, pass_envelope(b)))
        client = Client(gw.url + "/", TEST_SECRET_ID, TEST_SECRET_KEY, app_key=TEST_APP)

        res = client.verify(
            VerifyRequest(
                app_key=TEST_APP,
                token="bgt1.app.x",
                action="login",
                request_id="r-1",
            )
        )
        self.assertTrue(res.passed)
        self.assertFalse(res.rejected)
        self.assertIsNone(res.reason)
        self.assertEqual(res.app_key, TEST_APP)
        self.assertEqual(res.action, "login")
        self.assertEqual(res.request_id, "r-1")
        self.assertEqual(res.verified_at, 1790000030)
        self.assertEqual(res.challenge_kind, "slider")
        self.assertEqual(res.risk_level, "medium")
        self.assertEqual(res.risk_reasons, ("NO_SIGNALS",))
        self.assertEqual(res.origin, "https://m.shop.example")
        self.assertIsNone(res.step_up())
        self.assertFalse(res.ip_changed())
        self.assertEqual(res.to_dict()["risk_reasons"], ["NO_SIGNALS"])
        self.assertEqual(len(gw.calls), 1)
        self.assertTrue(gw.calls[0]["signed"])
        self.assertEqual(
            gw.calls[0]["body"],
            '{"app_key":"app_test_1","token":"bgt1.app.x","action":"login","request_id":"r-1"}',
        )

        # Older gateway without optional risk fields
        old_gw = self.start_gateway(
            lambda _n, b: (
                200,
                {},
                json.dumps(
                    {
                        "code": "OK",
                        "data": {
                            "success": True,
                            "app_key": b["app_key"],
                            "action": "login",
                            "verified_at": 1,
                        },
                    }
                ).encode("utf-8"),
            )
        )
        old_res = Client(old_gw.url, TEST_SECRET_ID, TEST_SECRET_KEY).verify(
            {"app_key": TEST_APP, "token": "tok", "action": "login", "request_id": "r-2"}
        )
        self.assertTrue(old_res.passed)
        self.assertIsNone(old_res.challenge_kind)
        self.assertIsNone(old_res.risk_level)
        self.assertEqual(old_res.risk_reasons, ())
        self.assertIsNone(old_res.origin)

        # Rejected reasons (known + future unknown)
        for reason in (REASON_TOKEN_EXPIRED, "FUTURE_NEW_REASON"):
            rej_gw = self.start_gateway(
                lambda _n, _b, r=reason: (
                    200,
                    {},
                    json.dumps({"code": "OK", "data": {"success": False, "reason": r}}).encode(
                        "utf-8"
                    ),
                )
            )
            rej_res = Client(rej_gw.url, TEST_SECRET_ID, TEST_SECRET_KEY, app_key=TEST_APP).verify_token(
                "tok", "login"
            )
            self.assertFalse(rej_res.passed)
            self.assertTrue(rej_res.rejected)
            self.assertEqual(rej_res.reason, reason)

    def test_local_validation_and_client_ip(self) -> None:
        gw = self.start_gateway(lambda _n, _b: (200, {}, b"{}"))
        client = Client(gw.url, TEST_SECRET_ID, TEST_SECRET_KEY, app_key=TEST_APP)

        for bad_tok in ("", None, 123, "has space", "中文", "a" * 257):
            res = client.verify_token(bad_tok, "login", request_id="r-tok")
            self.assertFalse(res.passed)
            self.assertTrue(res.rejected)
            self.assertEqual(res.reason, REASON_TOKEN_INVALID)

        bad_reqs = [
            (VerifyRequest("short", "tok", "login", "r-1"), "r-1"),
            (VerifyRequest(TEST_APP, "tok", "Login", "r-1"), "r-1"),
            (VerifyRequest(TEST_APP, "tok", "login", "bad id"), None),
        ]
        for req, want_rid in bad_reqs:
            with self.assertRaises(CallerError) as ctx:
                client.verify(req)
            self.assertEqual(ctx.exception.status, 0)
            self.assertEqual(ctx.exception.code, "INVALID_REQUEST")
            self.assertEqual(ctx.exception.request_id, want_rid)

        for bad_ip in (
            "not-an-ip",
            "203.0.113.5:8080",
            "[2001:db8::1]",
            "[2001:db8::1]:443",
            "203.0.113.0/24",
            " 203.0.113.5",
            "203.0.113.5 ",
            "fe80::1%en0",
            "1" * 65,
        ):
            with self.assertRaises(CallerError) as ctx:
                client.verify(
                    VerifyRequest(TEST_APP, "bad token too", "login", "r-1", client_ip=bad_ip)
                )
            self.assertEqual(ctx.exception.status, 0)
            self.assertEqual(ctx.exception.code, "INVALID_REQUEST")
            self.assertEqual(ctx.exception.request_id, "r-1")

        self.assertEqual(len(gw.calls), 0)

        # Valid IPv4 / IPv6 and complete omission when None or ""
        for valid_ip in ("203.0.113.5", "2001:db8::1", "::ffff:203.0.113.5"):
            seen: dict[str, Any] = {}
            ip_gw = self.start_gateway(
                lambda _n, b, s=seen: (
                    s.update(b) or 200,
                    {},
                    pass_envelope(b, risk_level="low", risk_reasons=["VERIFY_IP_CHANGED"]),
                )
            )
            ip_res = Client(
                ip_gw.url, TEST_SECRET_ID, TEST_SECRET_KEY, app_key=TEST_APP
            ).verify_token("tok", "login", client_ip=valid_ip)
            self.assertTrue(ip_res.passed)
            self.assertEqual(seen.get("client_ip"), valid_ip)
            self.assertTrue(ip_res.ip_changed())
            self.assertIsNone(ip_res.step_up())

        omit_gw = self.start_gateway(lambda _n, b: (200, {}, pass_envelope(b)))
        omit_client = Client(omit_gw.url, TEST_SECRET_ID, TEST_SECRET_KEY, app_key=TEST_APP)
        for empty_ip in (None, ""):
            omit_client.verify_token("tok", "login", client_ip=empty_ip)
        for call in omit_gw.calls:
            self.assertNotIn("client_ip", call["body"])

    def test_redirects_never_followed_and_4xx_caller_errors(self) -> None:
        for status in (301, 302, 303, 307, 308):
            gw = self.start_gateway(
                lambda _n, _b, s=status: (s, {"Location": "/redirect-trap"}, b"")
            )
            client = Client(
                gw.url, TEST_SECRET_ID, TEST_SECRET_KEY, app_key=TEST_APP, retries=3
            )
            with self.assertRaises(CallerError) as ctx:
                client.verify_token("tok", "login")
            self.assertEqual(ctx.exception.status, status)
            self.assertFalse(gw.redirect_followed)
            self.assertEqual(len(gw.calls), 1)

        for status, payload, want_code in (
            (400, b'{"code":"INVALID_REQUEST","message":"bad"}', "INVALID_REQUEST"),
            (401, b'{"code":"UNAUTHORIZED","message":"bad sig"}', "UNAUTHORIZED"),
            (403, b'{"code":"APP_FORBIDDEN","message":"disabled"}', "APP_FORBIDDEN"),
            (409, b'{"code":"IDEMPOTENCY_CONFLICT","message":"dup"}', "IDEMPOTENCY_CONFLICT"),
            (404, b"<html>not found</html>", None),
        ):
            gw = self.start_gateway(lambda _n, _b, s=status, p=payload: (s, {}, p))
            client = Client(
                gw.url, TEST_SECRET_ID, TEST_SECRET_KEY, app_key=TEST_APP, retries=3
            )
            with self.assertRaises(CallerError) as ctx:
                client.verify_token("tok", "login")
            self.assertEqual(ctx.exception.status, status)
            self.assertEqual(ctx.exception.code, want_code)
            self.assertEqual(len(gw.calls), 1)

    def test_retries_retry_after_and_429(self) -> None:
        gw = self.start_gateway(
            lambda n, b: (
                (503, {}, b'{"code":"UNAVAILABLE","message":"down"}')
                if n < 3
                else (200, {}, pass_envelope(b))
            )
        )
        client = Client(
            gw.url, TEST_SECRET_ID, TEST_SECRET_KEY, app_key=TEST_APP, retries=2
        )
        res = client.verify(VerifyRequest(TEST_APP, "tok", "login", "r-stable"))
        self.assertTrue(res.passed)
        self.assertEqual(len(gw.calls), 3)
        self.assertNotEqual(gw.calls[0]["nonce"], gw.calls[1]["nonce"])
        self.assertNotEqual(gw.calls[1]["nonce"], gw.calls[2]["nonce"])
        self.assertEqual(gw.calls[0]["body"], gw.calls[2]["body"])

        # 503 with Retry-After seconds
        gw503 = self.start_gateway(
            lambda _n, _b: (503, {"Retry-After": "7"}, b'{"code":"UNAVAILABLE"}')
        )
        with self.assertRaises(UnknownResultError) as ctx503:
            Client(gw503.url, TEST_SECRET_ID, TEST_SECRET_KEY, app_key=TEST_APP).verify_token(
                "tok", "login"
            )
        self.assertEqual(ctx503.exception.status, 503)
        self.assertEqual(ctx503.exception.retry_after, 7)
        self.assertFalse(ctx503.exception.protocol)

        # 429 with HTTP-date Retry-After is never retried
        fixed_now = 1790000000.0
        http_date = email.utils.formatdate(fixed_now + 60.0, usegmt=True)
        gw429 = self.start_gateway(
            lambda _n, _b: (429, {"Retry-After": http_date}, b'{"code":"RATE_LIMITED"}')
        )
        client429 = Client(
            gw429.url,
            TEST_SECRET_ID,
            TEST_SECRET_KEY,
            app_key=TEST_APP,
            retries=3,
            now=lambda: fixed_now,
        )
        with self.assertRaises(UnknownResultError) as ctx429:
            client429.verify_token("tok", "login")
        self.assertEqual(ctx429.exception.status, 429)
        self.assertEqual(ctx429.exception.retry_after, 60)
        self.assertEqual(len(gw429.calls), 1)

    def test_protocol_errors_and_oversized_body(self) -> None:
        cases: list[tuple[str, Callable[[dict[str, Any]], tuple[int, bytes]]]] = [
            ("not json", lambda _b: (200, b"ok")),
            ("missing success", lambda _b: (200, b'{"code":"OK","data":{}}')),
            ("missing reason", lambda _b: (200, b'{"code":"OK","data":{"success":false}}')),
            ("wrong code", lambda _b: (200, b'{"code":"ERR","data":{"success":true}}')),
            ("other action", lambda b: (200, pass_envelope(b, action="signup"))),
            ("other app_key", lambda b: (200, pass_envelope(b, app_key="app_other_9"))),
            ("float verified_at", lambda b: (200, pass_envelope(b, verified_at=1.5))),
            ("bool verified_at", lambda b: (200, pass_envelope(b, verified_at=True))),
            ("string success", lambda _b: (200, b'{"code":"OK","data":{"success":"true"}}')),
            ("oversized >64 KiB", lambda _b: (200, b'{"x":"' + (b"a" * (70 * 1024)) + b'"}')),
            ("unexpected 204", lambda _b: (204, b"")),
        ]
        for name, fn in cases:
            gw = self.start_gateway(lambda _n, b, f=fn: (f(b)[0], {}, f(b)[1]))
            client = Client(
                gw.url, TEST_SECRET_ID, TEST_SECRET_KEY, app_key=TEST_APP, retries=3
            )
            with self.assertRaises(ProtocolError, msg=name) as ctx:
                client.verify_token("tok", "login")
            self.assertTrue(ctx.exception.protocol)
            self.assertIsInstance(ctx.exception, UnknownResultError)
            self.assertEqual(len(gw.calls), 1, name)

    def test_timeout_mock_transport_and_secret_redaction(self) -> None:
        slow_gw = self.start_gateway(lambda _n, _b: (200, {}, b"{}"), delay_seconds=0.35)
        fast_client = Client(
            slow_gw.url, TEST_SECRET_ID, TEST_SECRET_KEY, app_key=TEST_APP, timeout=0.001
        )
        self.assertEqual(fast_client.timeout, MIN_TIMEOUT)
        started = time.monotonic()
        with self.assertRaises(UnknownResultError) as ctx:
            fast_client.verify_token("tok", "login")
        self.assertLess(time.monotonic() - started, 1.5)
        self.assertEqual(ctx.exception.status, 0)
        self.assertFalse(ctx.exception.protocol)

        # Redaction check
        for text in (repr(fast_client), str(fast_client)):
            self.assertNotIn(TEST_SECRET_KEY, text)
            self.assertIn("[REDACTED]", text)

        # Custom transport callable support
        custom_client = Client(
            "https://captcha.example.com",
            TEST_SECRET_ID,
            TEST_SECRET_KEY,
            app_key=TEST_APP,
            transport=lambda _u, _h, _b: TransportResponse(
                status=200,
                headers={},
                body=b'{"code":"OK","data":{"success":false,"reason":"TOKEN_CONSUMED"}}',
            ),
        )
        custom_res = custom_client.verify_token("tok", "login")
        self.assertFalse(custom_res.passed)
        self.assertEqual(custom_res.reason, "TOKEN_CONSUMED")

        # Constructor & unconfigured app_key checks
        with self.assertRaises(ValueError):
            Client("https://x.example", "", "k")
        with self.assertRaises(ValueError):
            Client("x.example", "id", "k")
        with self.assertRaises(CallerError) as no_app_ctx:
            Client("https://x.example", "id", "k").verify_token("tok", "login")
        self.assertEqual(no_app_ctx.exception.code, "NOT_CONFIGURED")
        self.assertRegex(new_request_id(), r"^[0-9a-f-]{36}$")

    def test_guard_policies_and_framework_agnostic_request_check(self) -> None:
        # Step-up policies
        for extra, want_reason, kwargs in (
            (
                {"challenge_kind": "fallback", "risk_level": "high", "risk_reasons": ["CAPACITY_DEGRADED"]},
                STEP_UP_FALLBACK,
                {"allow_fallback": True, "allow_degraded": True, "allow_high_risk": True},
            ),
            (
                {"challenge_kind": "invisible", "risk_level": "low", "risk_reasons": ["CAPACITY_DEGRADED"]},
                STEP_UP_DEGRADED,
                {"allow_degraded": True},
            ),
            (
                {"challenge_kind": "spatial", "risk_level": "high", "risk_reasons": ["WEBDRIVER"]},
                STEP_UP_HIGH_RISK,
                {"allow_high_risk": True},
            ),
        ):
            gw = self.start_gateway(lambda _n, b, e=extra: (200, {}, pass_envelope(b, **e)))
            client = Client(gw.url, TEST_SECRET_ID, TEST_SECRET_KEY, app_key=TEST_APP)

            strict = Guard(client, "login")
            held = strict.check("tok")
            self.assertFalse(held.passed)
            self.assertEqual(held.reason, want_reason)
            self.assertEqual(held.challenge_kind, extra["challenge_kind"])
            status, payload = reject_response(held)
            self.assertEqual(status, 403)
            self.assertEqual(payload["code"], "BOTGUARD_STEP_UP")

            relaxed = Guard(client, "login", **kwargs)
            self.assertTrue(relaxed.check("tok").passed)

        # allowed_origins matching and startup validation
        origin_cases = {
            "https://shop.example.com": True,
            "https://a.example.org": True,
            "https://a.b.example.org": True,
            "https://example.org": False,
            "https://evil-example.org": False,
            "https://a.example.org.evil.cn": False,
            "http://a.example.org": False,
            "https://a.example.org:8443": False,
            "": False,
        }
        for origin, want in origin_cases.items():
            gw = self.start_gateway(
                lambda _n, b, o=origin: (
                    200,
                    {},
                    pass_envelope(b, risk_level="low", origin=o if o else None),
                )
            )
            client = Client(gw.url, TEST_SECRET_ID, TEST_SECRET_KEY, app_key=TEST_APP)
            guard = Guard(
                client,
                "login",
                allowed_origins=["https://shop.example.com", " HTTPS://*.Example.org/ "],
            )
            res = guard.check("tok")
            self.assertEqual(res.passed, want, origin)
            if not want:
                self.assertEqual(res.reason, REASON_ORIGIN_NOT_ALLOWED)

        dummy_client = Client("https://x.example", "id", "k", app_key=TEST_APP)
        for bad_origin in (
            "shop.example.com",
            "https://",
            "https://a.com/path",
            "https://*.*.a.com",
            "*",
            "ftp://a.com",
        ):
            with self.assertRaises(ValueError):
                Guard(dummy_client, "login", allowed_origins=[bad_origin])

        # client_ip normalization, send_client_ip=False, reject_ip_change, and framework request extraction
        seen_bodies: list[dict[str, Any]] = []
        req_gw = self.start_gateway(
            lambda _n, b: (seen_bodies.append(b) or 200, {}, pass_envelope(b))
        )
        req_client = Client(req_gw.url, TEST_SECRET_ID, TEST_SECRET_KEY, app_key=TEST_APP)
        req_guard = Guard(req_client, "login")

        # Form dict, header dict, and Flask/Django-like object; query args ignored
        self.assertTrue(
            req_guard.check_request(
                form={"botguard_token": "tok"}, client_ip="[2001:db8::7]:8443"
            ).passed
        )
        self.assertEqual(seen_bodies[-1].get("client_ip"), "2001:db8::7")

        self.assertTrue(
            req_guard.check_request(
                headers={TOKEN_HEADER.lower(): "tok"}, client_ip="bad, header"
            ).passed
        )
        self.assertNotIn("client_ip", seen_bodies[-1])

        no_ip_guard = Guard(req_client, "login", send_client_ip=False)
        self.assertTrue(no_ip_guard.check("tok", client_ip="203.0.113.9").passed)
        self.assertNotIn("client_ip", seen_bodies[-1])

        class FakeDjangoReq:
            POST = {"botguard_token": "tok"}
            GET = {"botguard_token": "wrong"}
            META = {"REMOTE_ADDR": "203.0.113.9:1234"}

        django_guard = Guard(
            req_client,
            "login",
            client_ip_from=lambda r: r.META.get("REMOTE_ADDR"),
        )
        self.assertTrue(django_guard.check_request(FakeDjangoReq()).passed)
        self.assertEqual(seen_bodies[-1].get("client_ip"), "203.0.113.9")

        # Query-only dict must not extract token
        query_only = req_guard.check_request({"query": {"botguard_token": "tok"}})
        self.assertFalse(query_only.passed)
        self.assertEqual(query_only.reason, REASON_TOKEN_INVALID)

        # reject_ip_change
        self.assertEqual(REASON_EXACT_IP_CHANGED, "EXACT_IP_CHANGED")
        self.assertEqual(VerifyResult.EXACT_IP_CHANGED, "EXACT_IP_CHANGED")
        for ip_reason in (REASON_IP_CHANGED, REASON_EXACT_IP_CHANGED, REASON_VERIFY_IP_CHANGED):
            ip_gw = self.start_gateway(
                lambda _n, b, r=ip_reason: (200, {}, pass_envelope(b, risk_reasons=[r]))
            )
            ip_client = Client(ip_gw.url, TEST_SECRET_ID, TEST_SECRET_KEY, app_key=TEST_APP)
            self.assertTrue(Guard(ip_client, "login").check("tok").passed)
            held_ip = Guard(ip_client, "login", reject_ip_change=True).check("tok")
            self.assertFalse(held_ip.passed)
            self.assertEqual(held_ip.reason, REASON_VERIFY_IP_CHANGED)
            self.assertEqual(held_ip.risk_reasons, (ip_reason,))

        # error_response helper
        st, body, after = error_response(
            UnknownResultError("down", status=503, retry_after=12)
        )
        self.assertEqual((st, body["code"], after), (503, "BOTGUARD_UNAVAILABLE", 12))
        st2, body2, after2 = error_response(CallerError("bad", status=401))
        self.assertEqual((st2, body2["code"], after2), (500, "BOTGUARD_MISCONFIGURED", None))

    def test_intent_ticket_fixtures_and_sign_intent_edge_cases(self) -> None:
        self.assertEqual(REASON_INTENT_MISMATCH, "INTENT_MISMATCH")
        self.assertEqual(VerifyResult.INTENT_MISMATCH, "INTENT_MISMATCH")

        fixture_path = (
            pathlib.Path(__file__).resolve().parents[3]
            / "api"
            / "fixtures"
            / "intent-ticket-v1.json"
        )
        suite = json.loads(fixture_path.read_text(encoding="utf-8"))
        self.assertEqual(suite["version"], "v1")
        self.assertEqual(suite["scheme"], Signer.INTENT_SCHEME)
        self.assertEqual(suite["prefix"], Signer.INTENT_PREFIX)
        self.assertGreaterEqual(len(suite["cases"]), 15)

        for tc in suite["cases"]:
            with self.subTest(case=tc["name"]):
                client = Client(
                    "https://botguard.example.com",
                    tc["secret_id"],
                    tc["secret_key"],
                    app_key=tc["app_key"],
                    now=lambda n=tc["now"]: float(n),
                )
                if tc["valid"]:
                    got_hash = hash_intent(tc["subject"])
                    self.assertEqual(got_hash, tc["intent_hash"])
                    self.assertEqual(Client.hash_intent(tc["subject"]), tc["intent_hash"])

                    got_canon = Signer.intent_canonical(
                        tc["app_key"], tc["action"], tc["exp"], got_hash
                    )
                    self.assertEqual(got_canon, tc["canonical"])
                    self.assertEqual(Signer.sign(tc["secret_key"], got_canon), tc["mac"])

                    got_ticket = client.sign_intent(
                        tc["action"],
                        tc["subject"],
                        ttl_seconds=tc["ttl_seconds"],
                        now=tc["now"],
                    )
                    self.assertEqual(got_ticket, tc["ticket"])

                    # Also verify default clock delegation
                    self.assertEqual(
                        client.sign_intent(
                            tc["action"], tc["subject"], ttl_seconds=tc["ttl_seconds"]
                        ),
                        tc["ticket"],
                    )
                else:
                    with self.assertRaises(CallerError) as ctx:
                        client.sign_intent(
                            tc["action"],
                            tc["subject"],
                            ttl_seconds=tc["ttl_seconds"],
                            now=tc["now"],
                        )
                    self.assertEqual(ctx.exception.status, 0)
                    self.assertEqual(ctx.exception.code, tc["error_code"])

        # Default ttl_seconds=300, bool rejection, lone surrogate rejection, missing app_key, short secret_id
        c = Client(
            "https://botguard.example.com",
            TEST_SECRET_ID,
            TEST_SECRET_KEY,
            app_key=TEST_APP,
        )
        default_ticket = c.sign_intent("login", "user:alice@example.com", now=1790000000)
        self.assertTrue(default_ticket.startswith(f"bgi1.{TEST_SECRET_ID}.1790000300."))

        for bad_subject in ("", None, 123, "\ud800", "a" * 513, "意" * 171):
            with self.assertRaises(CallerError) as ctx:
                hash_intent(bad_subject)  # type: ignore[arg-type]
            self.assertEqual(ctx.exception.code, "INVALID_REQUEST")

        for bad_ttl in (True, False, 0, -1, 86401, 1.5, "300"):
            with self.assertRaises(CallerError) as ctx:
                c.sign_intent("login", "alice", ttl_seconds=bad_ttl, now=1790000000)  # type: ignore[arg-type]
            self.assertEqual(ctx.exception.code, "INVALID_REQUEST")

        with self.assertRaises(CallerError):
            Client("https://botguard.example.com", TEST_SECRET_ID, TEST_SECRET_KEY).sign_intent(
                "login", "alice"
            )
        with self.assertRaises(CallerError):
            Client(
                "https://botguard.example.com", "short", TEST_SECRET_KEY, app_key=TEST_APP
            ).sign_intent("login", "alice")

    def test_verify_intent_serialization_omission_validation_and_guard(self) -> None:
        subject = "订单:2026-手机-13800138000"
        want_hash = hash_intent(subject)

        # 1. Raw intent hashed locally, raw PII omitted, body HMAC-signed
        gw = self.start_gateway(lambda _n, b: (200, {}, pass_envelope(b)))
        client = Client(gw.url, TEST_SECRET_ID, TEST_SECRET_KEY, app_key=TEST_APP)

        res1 = client.verify_token("tok", "login", intent=subject)
        self.assertTrue(res1.passed)
        self.assertTrue(gw.calls[0]["signed"])
        self.assertNotIn("13800138000", gw.calls[0]["body"])
        self.assertEqual(json.loads(gw.calls[0]["body"]).get("intent_hash"), want_hash)
        self.assertNotIn("intent", json.loads(gw.calls[0]["body"]))

        # 2. Pre-hashed intent_hash via both VerifyRequest and verify(..., intent_hash=...)
        res2 = client.verify(
            VerifyRequest(TEST_APP, "tok", "login", "r-hash-1"),
            intent_hash=want_hash,
        )
        self.assertTrue(res2.passed)
        self.assertTrue(gw.calls[1]["signed"])
        self.assertEqual(json.loads(gw.calls[1]["body"]).get("intent_hash"), want_hash)

        # 3. Unset intent / intent_hash (None or "") MUST completely omit intent_hash
        for empty_val in (None, ""):
            client.verify_token("tok", "login", intent=empty_val, intent_hash=empty_val)
        for call in gw.calls[2:]:
            self.assertNotIn("intent_hash", call["body"])
            self.assertNotIn("intent", call["body"])

        # 4. Local CallerError(INVALID_REQUEST) validation before any network call
        unused_gw = self.start_gateway(lambda _n, _b: (200, {}, b"{}"))
        strict_client = Client(
            unused_gw.url, TEST_SECRET_ID, TEST_SECRET_KEY, app_key=TEST_APP
        )
        bad_kwargs: list[dict[str, Any]] = [
            {"intent": "alice", "intent_hash": want_hash},
            {"intent": "a" * 513},
            {"intent": "意" * 171},
            {"intent": "\ud800"},
            {"intent": 123},
            {"intent_hash": want_hash.upper()},
            {"intent_hash": "abc123"},
            {"intent_hash": f" {want_hash}"},
            {"intent_hash": "g" * 64},
            {"intent_hash": 123},
        ]
        for kw in bad_kwargs:
            with self.assertRaises(CallerError) as ctx:
                strict_client.verify(
                    VerifyRequest(TEST_APP, "bad token too", "login", "r-1"),
                    **kw,
                )
            self.assertEqual(ctx.exception.status, 0)
            self.assertEqual(ctx.exception.code, "INVALID_REQUEST")
            self.assertEqual(ctx.exception.request_id, "r-1")
        self.assertEqual(len(unused_gw.calls), 0)

        # 5. Guard resolve_intent callable
        guard_gw = self.start_gateway(
            lambda _n, b: (
                (200, {}, pass_envelope(b))
                if b.get("intent_hash") == hash_intent("user:alice@example.com")
                else (
                    200,
                    {},
                    b'{"code":"OK","data":{"success":false,"reason":"INTENT_MISMATCH"}}',
                )
            )
        )
        guard_client = Client(
            guard_gw.url, TEST_SECRET_ID, TEST_SECRET_KEY, app_key=TEST_APP
        )
        intent_guard = Guard(
            guard_client,
            "login",
            resolve_intent=lambda r: (
                f"user:{r['form']['email']}"
                if isinstance(r, dict) and r.get("form", {}).get("email")
                else None
            ),
        )
        pass_res = intent_guard.check_request(
            {"form": {"email": "alice@example.com", "botguard_token": "tok"}}
        )
        self.assertTrue(pass_res.passed)

        fail_res = intent_guard.check_request(
            {"form": {"email": "bob@example.com", "botguard_token": "tok"}}
        )
        self.assertFalse(fail_res.passed)
        self.assertEqual(fail_res.reason, REASON_INTENT_MISMATCH)
        st_rej, body_rej = reject_response(fail_res)
        self.assertEqual(st_rej, 403)
        self.assertEqual(body_rej["code"], "BOTGUARD_REJECTED")
        self.assertEqual(body_rej["reason"], REASON_INTENT_MISMATCH)


if __name__ == "__main__":
    unittest.main()
