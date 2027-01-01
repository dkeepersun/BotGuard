from __future__ import annotations

import dataclasses
import datetime
import email.utils
import http.client
import ipaddress
import json
import math
import re
import sys
import time
import urllib.error
import urllib.request
from typing import Any, Callable, Mapping, Protocol

from .exceptions import CallerError, ProtocolError, UnknownResultError
from .result import VerifyRequest, VerifyResult, new_request_id
from .signer import INTENT_HASH_PATTERN, MAX_INTENT_SUBJECT_BYTES, Signer, hash_intent

_SLOTS = {"slots": True} if sys.version_info >= (3, 10) else {}

DEFAULT_TIMEOUT = 3.0
MIN_TIMEOUT = 0.05
MAX_RESPONSE_BYTES = 64 * 1024
DEFAULT_INTENT_TTL_SECONDS = 300
MIN_INTENT_TTL_SECONDS = 1
MAX_INTENT_TTL_SECONDS = 86400

APP_KEY_PATTERN = re.compile(r"^[A-Za-z0-9_-]{8,64}$")
SECRET_ID_PATTERN = re.compile(r"^[A-Za-z0-9_-]{8,64}$")
ACTION_PATTERN = re.compile(r"^[a-z0-9_]{1,32}$")
REQUEST_ID_PATTERN = re.compile(r"^[A-Za-z0-9_-]{1,64}$")
TOKEN_PATTERN = re.compile(r"^[A-Za-z0-9._-]{1,256}$")
_DIGITS_PATTERN = re.compile(r"^\d+$")


def _clamp_timeout(timeout: float | int | None) -> float:
    if timeout is None or isinstance(timeout, bool) or not isinstance(timeout, (int, float)):
        return DEFAULT_TIMEOUT
    val = float(timeout)
    if not math.isfinite(val) or val <= 0.0:
        return DEFAULT_TIMEOUT
    return MIN_TIMEOUT if val < MIN_TIMEOUT else val


def is_valid_client_ip(value: Any) -> bool:
    """Validates a bare IPv4/IPv6 literal (no port, brackets, CIDR, zone %, or spaces, <= 64 chars)."""
    if not isinstance(value, str) or len(value) == 0 or len(value) > 64:
        return False
    if value.strip() != value or "%" in value:
        return False
    try:
        ipaddress.ip_address(value)
        return True
    except ValueError:
        return False


def parse_retry_after(header: str | None, now_ts: float) -> int | None:
    """Parses Retry-After as delay-seconds or HTTP-date (RFC 9110 §10.2.3).

    Returns None when absent or unparseable, 0 for an HTTP-date in the past.
    """
    if not isinstance(header, str):
        return None
    cleaned = " ".join(header.strip().split())
    if not cleaned:
        return None
    if _DIGITS_PATTERN.fullmatch(cleaned) is not None:
        return int(cleaned)
    try:
        dt = email.utils.parsedate_to_datetime(cleaned)
    except (TypeError, ValueError, IndexError):
        return None
    if dt is None:
        return None
    if dt.tzinfo is None:
        dt = dt.replace(tzinfo=datetime.timezone.utc)
    delta = dt.timestamp() - now_ts
    return max(0, int(delta))


@dataclasses.dataclass(frozen=True, **_SLOTS)
class TransportResponse:
    """Raw HTTP response returned by a Transport."""

    status: int
    headers: Mapping[str, str]
    body: bytes
    truncated: bool = False


class TransportProtocol(Protocol):
    def post(self, url: str, headers: Mapping[str, str], body: bytes) -> TransportResponse: ...


TransportCallable = Callable[[str, Mapping[str, str], bytes], TransportResponse]


class _NoRedirectHandler(urllib.request.HTTPRedirectHandler):
    """Refuses to follow any 3xx HTTP redirect, surfacing the 3xx response directly."""

    def redirect_request(
        self,
        req: urllib.request.Request,
        fp: Any,
        code: int,
        msg: str,
        headers: http.client.HTTPMessage,
        newurl: str,
    ) -> urllib.request.Request | None:
        return None

    def http_error_301(
        self,
        req: urllib.request.Request,
        fp: Any,
        code: int,
        msg: str,
        headers: http.client.HTTPMessage,
    ) -> Any:
        raise urllib.error.HTTPError(req.full_url, code, msg, headers, fp)

    http_error_302 = http_error_301
    http_error_303 = http_error_301
    http_error_307 = http_error_301
    http_error_308 = http_error_301


class UrllibTransport:
    """Zero-dependency HTTP transport using urllib.request without redirect following."""

    def __init__(self, timeout: float = DEFAULT_TIMEOUT) -> None:
        self.timeout = _clamp_timeout(timeout)
        self._opener = urllib.request.build_opener(_NoRedirectHandler())

    def post(self, url: str, headers: Mapping[str, str], body: bytes) -> TransportResponse:
        req = urllib.request.Request(
            url,
            data=body,
            headers=dict(headers),
            method="POST",
        )
        try:
            with self._opener.open(req, timeout=self.timeout) as resp:
                raw = resp.read(MAX_RESPONSE_BYTES + 1)
                status = int(resp.status)
                hdrs = {k.lower(): v for k, v in resp.headers.items()}
        except urllib.error.HTTPError as err:
            try:
                raw = err.read(MAX_RESPONSE_BYTES + 1) if err.fp is not None else b""
                status = int(err.code)
                hdrs = {k.lower(): v for k, v in err.headers.items()} if err.headers is not None else {}
            finally:
                err.close()
        if len(raw) > MAX_RESPONSE_BYTES:
            return TransportResponse(status=status, headers=hdrs, body=b"", truncated=True)
        return TransportResponse(status=status, headers=hdrs, body=raw, truncated=False)


class Client:
    """Server-side BotGuard verification client (/v1/verify)."""

    hash_intent = staticmethod(hash_intent)

    def __init__(
        self,
        endpoint: str,
        secret_id: str,
        secret_key: str,
        *,
        app_key: str | None = None,
        timeout: float = DEFAULT_TIMEOUT,
        retries: int = 0,
        transport: TransportProtocol | TransportCallable | None = None,
        now: Callable[[], float] | None = None,
    ) -> None:
        if not isinstance(secret_id, str) or not secret_id or not isinstance(secret_key, str) or not secret_key:
            raise ValueError("botguard: secret_id 和 secret_key 不能为空")
        if not isinstance(endpoint, str) or (
            not endpoint.startswith("https://") and not endpoint.startswith("http://")
        ):
            raise ValueError(f"botguard: endpoint 必须以 http:// 或 https:// 开头：{endpoint!r}")

        self.url = endpoint.rstrip("/") + Signer.VERIFY_PATH
        self.secret_id = secret_id
        self._secret_key = secret_key.encode("utf-8")
        self.app_key = app_key if isinstance(app_key, str) and app_key != "" else None
        self.timeout = _clamp_timeout(timeout)
        self.retries = max(0, int(retries))
        self._transport: TransportProtocol | TransportCallable = (
            transport if transport is not None else UrllibTransport(self.timeout)
        )
        self._now: Callable[[], float] = now if now is not None else time.time

    def __repr__(self) -> str:
        return (
            f"Client(url={self.url!r}, secret_id={self.secret_id!r}, "
            f"secret_key='[REDACTED]', app_key={self.app_key!r})"
        )

    def __str__(self) -> str:
        return self.__repr__()

    def sign_intent(
        self,
        action: str,
        subject: str,
        *,
        ttl_seconds: int = DEFAULT_INTENT_TTL_SECONDS,
        now: int | None = None,
    ) -> str:
        """Pre-signs an offline bgi1 business intent ticket for action and subject
        using the client's configured app_key, secret_id, and secret_key."""
        resolved_now: Any = int(self._now()) if now is None else now
        bad: str | None = None
        if not isinstance(self.app_key, str) or APP_KEY_PATTERN.fullmatch(self.app_key) is None:
            bad = "app_key 格式错误：应通过构造参数配置 [A-Za-z0-9_-]，8–64 个字符"
        elif SECRET_ID_PATTERN.fullmatch(self.secret_id) is None:
            bad = "secret_id 格式错误：应为 [A-Za-z0-9_-]，8–64 个字符"
        elif len(self._secret_key) == 0:
            bad = "secret_key 不能为空"
        elif not isinstance(action, str) or ACTION_PATTERN.fullmatch(action) is None:
            bad = "action 格式错误：应为 [a-z0-9_]，1–32 个字符，并由后端写死"
        elif (
            isinstance(ttl_seconds, bool)
            or not isinstance(ttl_seconds, int)
            or ttl_seconds < MIN_INTENT_TTL_SECONDS
            or ttl_seconds > MAX_INTENT_TTL_SECONDS
        ):
            bad = "ttl_seconds 超出范围：应为 1–86400 的整数秒"
        elif isinstance(resolved_now, bool) or not isinstance(resolved_now, int) or resolved_now <= 0:
            bad = "now 时间戳无效"

        if bad is not None:
            raise CallerError(
                f"BotGuard 签发意图凭证失败，{bad}",
                status=0,
                code="INVALID_REQUEST",
            )

        intent_hash = hash_intent(subject)
        exp_str = str(resolved_now + ttl_seconds)
        canonical = Signer.intent_canonical(self.app_key, action, exp_str, intent_hash)  # type: ignore[arg-type]
        mac = Signer.sign(self._secret_key, canonical)
        return f"{Signer.INTENT_PREFIX}.{self.secret_id}.{exp_str}.{intent_hash}.{mac}"

    def verify_token(
        self,
        token: Any,
        action: str,
        *,
        request_id: str | None = None,
        client_ip: str | None = None,
        intent: str | None = None,
        intent_hash: str | None = None,
    ) -> VerifyResult:
        """One-line helper using the default app_key given at Client construction."""
        if not self.app_key:
            raise CallerError(
                "verify_token 需要在构造 Client 时传入 app_key 参数",
                status=0,
                code="NOT_CONFIGURED",
            )
        return self.verify(
            VerifyRequest(
                app_key=self.app_key,
                token=token if isinstance(token, str) else "",
                action=action,
                request_id=request_id if request_id is not None else new_request_id(),
                client_ip=client_ip,
                intent=intent,
                intent_hash=intent_hash,
            )
        )

    def verify(
        self,
        request: VerifyRequest | Mapping[str, Any],
        *,
        intent: str | None = None,
        intent_hash: str | None = None,
    ) -> VerifyResult:
        """Verifies a single token against /v1/verify."""
        if isinstance(request, Mapping):
            req = VerifyRequest(
                app_key=request.get("app_key", ""),
                token=request.get("token", ""),
                action=request.get("action", ""),
                request_id=request.get("request_id", ""),
                client_ip=request.get("client_ip"),
                intent=request.get("intent"),
                intent_hash=request.get("intent_hash"),
            )
        elif isinstance(request, VerifyRequest):
            req = request
        else:
            raise CallerError(
                "BotGuard 请求未发送，request 必须为 VerifyRequest 或 dict",
                status=0,
                code="INVALID_REQUEST",
            )

        if intent is not None or intent_hash is not None:
            valid_rid = (
                req.request_id
                if isinstance(req.request_id, str) and REQUEST_ID_PATTERN.fullmatch(req.request_id) is not None
                else None
            )
            if (
                intent is not None
                and intent != ""
                and req.intent is not None
                and req.intent != ""
                and intent != req.intent
            ) or (
                intent_hash is not None
                and intent_hash != ""
                and req.intent_hash is not None
                and req.intent_hash != ""
                and intent_hash != req.intent_hash
            ):
                raise CallerError(
                    "BotGuard 请求未发送，request 与关键字参数的 intent/intent_hash 冲突",
                    status=0,
                    code="INVALID_REQUEST",
                    request_id=valid_rid,
                )
            req = dataclasses.replace(
                req,
                intent=intent if intent is not None and intent != "" else req.intent,
                intent_hash=intent_hash if intent_hash is not None and intent_hash != "" else req.intent_hash,
            )

        resolved_intent_hash = self._check_caller_fields(req)

        if not isinstance(req.token, str) or TOKEN_PATTERN.fullmatch(req.token) is None:
            return VerifyResult.of_reject(VerifyResult.TOKEN_INVALID, req.request_id)

        body = req.to_json_bytes(resolved_intent_hash)
        attempt = 0
        while True:
            try:
                return self._attempt(req, body)
            except UnknownResultError as err:
                retryable = (
                    not err.protocol
                    and not isinstance(err, ProtocolError)
                    and err.status != 429
                )
                if not retryable or attempt >= self.retries:
                    raise
                attempt += 1

    def _check_caller_fields(self, req: VerifyRequest) -> str | None:
        has_intent = req.intent is not None and req.intent != ""
        has_intent_hash = req.intent_hash is not None and req.intent_hash != ""
        resolved_intent_hash: str | None = None
        bad: str | None = None

        if not isinstance(req.app_key, str) or APP_KEY_PATTERN.fullmatch(req.app_key) is None:
            bad = "app_key 格式错误：应为 [A-Za-z0-9_-]，8–64 个字符"
        elif not isinstance(req.action, str) or ACTION_PATTERN.fullmatch(req.action) is None:
            bad = "action 格式错误：应为 [a-z0-9_]，1–32 个字符，并由后端写死"
        elif not isinstance(req.request_id, str) or REQUEST_ID_PATTERN.fullmatch(req.request_id) is None:
            bad = "request_id 格式错误：应为 [A-Za-z0-9_-]，1–64 个字符"
        elif req.client_ip is not None and req.client_ip != "" and not is_valid_client_ip(req.client_ip):
            bad = "client_ip 格式错误：应为合法的 IPv4 或 IPv6 地址（不含端口）"
        elif has_intent and has_intent_hash:
            bad = "intent 与 intent_hash 不能同时传入"
        elif has_intent:
            if not isinstance(req.intent, str):
                bad = "intent 格式错误：应为 1–512 字节的合法 UTF-8 字符串"
            else:
                try:
                    raw = req.intent.encode("utf-8")
                except UnicodeEncodeError:
                    raw = b""
                if len(raw) < 1 or len(raw) > MAX_INTENT_SUBJECT_BYTES:
                    bad = "intent 格式错误：应为 1–512 字节的合法 UTF-8 字符串"
                else:
                    resolved_intent_hash = hash_intent(req.intent)
        elif has_intent_hash:
            if not isinstance(req.intent_hash, str) or INTENT_HASH_PATTERN.fullmatch(req.intent_hash) is None:
                bad = "intent_hash 格式错误：应为 64 位小写十六进制 SHA-256"
            else:
                resolved_intent_hash = req.intent_hash

        if bad is not None:
            valid_rid = (
                req.request_id
                if isinstance(req.request_id, str) and REQUEST_ID_PATTERN.fullmatch(req.request_id) is not None
                else None
            )
            raise CallerError(
                f"BotGuard 请求未发送，{bad}",
                status=0,
                code="INVALID_REQUEST",
                request_id=valid_rid,
            )
        return resolved_intent_hash

    def _send(self, headers: Mapping[str, str], body: bytes) -> TransportResponse:
        if callable(self._transport):
            return self._transport(self.url, headers, body)
        return self._transport.post(self.url, headers, body)

    def _attempt(self, req: VerifyRequest, body: bytes) -> VerifyResult:
        now_ts = self._now()
        headers = {
            "Content-Type": "application/json",
            **Signer.headers(
                self.secret_id,
                self._secret_key,
                body,
                timestamp=int(now_ts),
                nonce=Signer.new_nonce(),
            ),
        }
        try:
            resp = self._send(headers, body)
        except BotGuardPassthroughError:  # pragma: no cover - reserved internal hook
            raise
        except Exception as err:
            if isinstance(err, (CallerError, UnknownResultError)):
                raise
            raise UnknownResultError(
                f"BotGuard 网络错误：{err}",
                status=0,
                request_id=req.request_id,
                cause=err,
            ) from err

        status = int(resp.status)
        if resp.truncated or len(resp.body) > MAX_RESPONSE_BYTES:
            raise ProtocolError(
                f"BotGuard 响应体超过大小上限（HTTP {status}）",
                status=status,
                request_id=req.request_id,
            )

        parsed: dict[str, Any] | None = None
        try:
            loaded = json.loads(resp.body.decode("utf-8"))
            if isinstance(loaded, dict):
                parsed = loaded
        except (UnicodeDecodeError, json.JSONDecodeError):
            parsed = None

        raw_code = parsed.get("code") if parsed is not None else None
        code = raw_code if isinstance(raw_code, str) and raw_code != "" else None
        raw_msg = parsed.get("message") if parsed is not None else None
        message = raw_msg if isinstance(raw_msg, str) else f"HTTP {status}"

        if status == 200:
            return self._parse_ok(req, parsed)
        if status == 429 or (500 <= status <= 599):
            retry_header: str | None = None
            for k, v in resp.headers.items():
                if k.lower() == "retry-after":
                    retry_header = v
                    break
            retry_after = parse_retry_after(retry_header, self._now())
            raise UnknownResultError(
                message,
                status=status,
                code=code,
                request_id=req.request_id,
                retry_after=retry_after,
            )
        if 300 <= status <= 499:
            err_msg = (
                f"BotGuard 返回 HTTP {status}，请检查 endpoint 与网关配置"
                if code is None
                else message
            )
            raise CallerError(
                err_msg,
                status=status,
                code=code,
                request_id=req.request_id,
            )
        raise ProtocolError(
            f"BotGuard 返回了契约之外的 HTTP {status}",
            status=status,
            code=code,
            request_id=req.request_id,
        )

    def _parse_ok(self, req: VerifyRequest, env: dict[str, Any] | None) -> VerifyResult:
        data = env.get("data") if env is not None and env.get("code") == "OK" else None
        if not isinstance(data, dict) or not isinstance(data.get("success"), bool):
            raise ProtocolError(
                "BotGuard 响应格式不符合契约",
                status=200,
                request_id=req.request_id,
            )

        if data["success"] is False:
            reason = data.get("reason")
            if not isinstance(reason, str) or reason == "":
                raise ProtocolError(
                    "BotGuard 拒绝结果缺少 reason",
                    status=200,
                    request_id=req.request_id,
                )
            return VerifyResult.of_reject(reason, req.request_id)

        verified_at = data.get("verified_at")
        if (
            data.get("app_key") != req.app_key
            or data.get("action") != req.action
            or not isinstance(verified_at, int)
            or isinstance(verified_at, bool)
        ):
            raise ProtocolError(
                "BotGuard 通过结果与请求的 app_key/action 不符",
                status=200,
                request_id=req.request_id,
            )

        raw_reasons = data.get("risk_reasons")
        reasons = (
            [r for r in raw_reasons if isinstance(r, str)]
            if isinstance(raw_reasons, list)
            else []
        )
        challenge_kind = data.get("challenge_kind")
        risk_level = data.get("risk_level")
        origin = data.get("origin")
        return VerifyResult.of_pass(
            app_key=req.app_key,
            action=req.action,
            verified_at=verified_at,
            request_id=req.request_id,
            challenge_kind=challenge_kind if isinstance(challenge_kind, str) else None,
            risk_level=risk_level if isinstance(risk_level, str) else None,
            risk_reasons=reasons,
            origin=origin if isinstance(origin, str) else None,
        )


class BotGuardPassthroughError(Exception):
    pass
