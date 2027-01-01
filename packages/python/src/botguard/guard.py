from __future__ import annotations

import ipaddress
import urllib.parse
from typing import Any, Callable, Iterable, Mapping

from .client import ACTION_PATTERN, APP_KEY_PATTERN, Client, is_valid_client_ip
from .exceptions import UnknownResultError
from .result import (
    REASON_ORIGIN_NOT_ALLOWED,
    REASON_VERIFY_IP_CHANGED,
    STEP_UP_DEGRADED,
    STEP_UP_FALLBACK,
    STEP_UP_HIGH_RISK,
    VerifyRequest,
    VerifyResult,
    is_step_up,
    new_request_id,
)

DEFAULT_TOKEN_FIELD = "botguard_token"
TOKEN_HEADER = "X-BotGuard-Token"


def valid_origin_pattern(pattern: str) -> bool:
    """Validates a normalized (lowercase, no trailing slash) origin allowlist entry."""
    if not isinstance(pattern, str) or not pattern:
        return False
    star_count = pattern.count("*")
    if star_count > 1 or (star_count == 1 and "://*." not in pattern):
        return False
    candidate = pattern.replace("://*.", "://x.", 1)
    parsed = urllib.parse.urlsplit(candidate)
    if parsed.scheme not in ("https", "http"):
        return False
    if not parsed.netloc or parsed.hostname is None:
        return False
    if parsed.path != "" or parsed.query != "" or parsed.fragment != "":
        return False
    if parsed.username is not None or parsed.password is not None or "@" in parsed.netloc:
        return False
    try:
        _ = parsed.port
    except ValueError:
        return False
    return True


def origin_allowed(patterns: Iterable[str], origin: str | None) -> bool:
    """Matches a gateway-reported page origin against normalized origin patterns."""
    if not isinstance(origin, str) or not origin:
        return False
    target = origin.lower()
    for p in patterns:
        idx = p.find("://*.")
        if idx == -1:
            if p == target:
                return True
            continue
        prefix = p[: idx + 3]  # "https://"
        suffix = p[idx + 4 :]  # ".example.com[:port]"
        if (
            len(target) > len(prefix) + len(suffix)
            and target.startswith(prefix)
            and target.endswith(suffix)
        ):
            return True
    return False


def normalize_client_ip(raw: Any) -> str:
    """Normalizes a request-derived address (host:port, [ipv6]:port, [ipv6], %zone)
    into a bare IP literal, or '' when empty/unparseable so malformed headers
    never trigger a CallerError."""
    if not isinstance(raw, str):
        return ""
    host = raw.strip()
    if not host or "," in host:
        return ""
    if host.startswith("["):
        close_idx = host.find("]")
        if close_idx == -1:
            return ""
        rest = host[close_idx + 1 :]
        if rest != "" and not (rest.startswith(":") and rest[1:].isdigit() and 1 <= len(rest[1:]) <= 5):
            return ""
        host = host[1:close_idx]
    else:
        first_colon = host.find(":")
        last_colon = host.rfind(":")
        if first_colon > 0 and first_colon == last_colon and host[first_colon + 1 :].isdigit():
            host = host[:first_colon]
    zone_idx = host.find("%")
    if zone_idx != -1:
        host = host[:zone_idx]
    try:
        addr = ipaddress.ip_address(host)
    except ValueError:
        return ""
    out = str(addr)
    return out if is_valid_client_ip(out) else ""


def reject_response(result: VerifyResult) -> tuple[int, dict[str, Any]]:
    """Default HTTP status and JSON payload for a rejected VerifyResult."""
    if is_step_up(result.reason):
        return 403, {
            "code": "BOTGUARD_STEP_UP",
            "reason": result.reason,
            "message": "需要进一步验证",
        }
    return 403, {
        "code": "BOTGUARD_REJECTED",
        "reason": result.reason,
        "message": "人机验证未通过，请重新验证",
    }


def error_response(err: BaseException) -> tuple[int, dict[str, str], int | None]:
    """Default HTTP status, JSON payload, and Retry-After seconds for an SDK exception."""
    if isinstance(err, UnknownResultError):
        after = err.retry_after if err.retry_after and err.retry_after > 0 else None
        return (
            503,
            {
                "code": "BOTGUARD_UNAVAILABLE",
                "message": "人机验证服务暂时不可用，请稍后再试",
            },
            after,
        )
    return (
        500,
        {
            "code": "BOTGUARD_MISCONFIGURED",
            "message": "人机验证配置错误",
        },
        None,
    )


def _lookup_header(headers: Mapping[str, Any] | None, name: str) -> str:
    if not headers:
        return ""
    target = name.lower()
    django_meta_key = "HTTP_" + name.upper().replace("-", "_")
    for k, v in headers.items():
        if not isinstance(k, str):
            continue
        if k.lower() == target or k == django_meta_key:
            if isinstance(v, str):
                return v
    return ""


def _extract_token_from_request(
    request: Any,
    field: str,
    *,
    form: Mapping[str, Any] | None = None,
    headers: Mapping[str, Any] | None = None,
    json_body: Mapping[str, Any] | None = None,
) -> str:
    # 1. Explicit keyword mappings
    for source in (form, json_body):
        if isinstance(source, Mapping):
            val = source.get(field)
            if isinstance(val, str) and val != "":
                return val
    if isinstance(headers, Mapping):
        hdr = _lookup_header(headers, TOKEN_HEADER)
        if hdr != "":
            return hdr

    if request is None:
        return ""

    # 2. Dict-like request representation (never reads "query" or "args" or "GET")
    if isinstance(request, Mapping):
        for section in ("form", "json", "body", "POST"):
            sub = request.get(section)
            if isinstance(sub, Mapping):
                val = sub.get(field)
                if isinstance(val, str) and val != "":
                    return val
        sub_headers = request.get("headers") or request.get("META")
        if isinstance(sub_headers, Mapping):
            return _lookup_header(sub_headers, TOKEN_HEADER)
        return ""

    # 3. Framework request objects (Flask/Werkzeug request.form, Django request.POST)
    for attr in ("form", "POST"):
        sub = getattr(request, attr, None)
        if isinstance(sub, Mapping) or hasattr(sub, "get"):
            val = sub.get(field)
            if isinstance(val, str) and val != "":
                return val

    req_headers = getattr(request, "headers", None)
    if isinstance(req_headers, Mapping) or hasattr(req_headers, "items"):
        hdr = _lookup_header(req_headers, TOKEN_HEADER)
        if hdr != "":
            return hdr
    elif hasattr(req_headers, "get"):
        val = req_headers.get(TOKEN_HEADER) or req_headers.get(TOKEN_HEADER.lower())
        if isinstance(val, str) and val != "":
            return val

    req_meta = getattr(request, "META", None)
    if isinstance(req_meta, Mapping):
        return _lookup_header(req_meta, TOKEN_HEADER)

    return ""


class Guard:
    """Reusable framework-agnostic verifier enforcing action, origin allowlist,
    step-up rules, and network-change policy."""

    def __init__(
        self,
        client: Client,
        action: str,
        *,
        app_key: str | None = None,
        token_field: str = DEFAULT_TOKEN_FIELD,
        token_from: Callable[[Any], Any] | None = None,
        client_ip_from: Callable[[Any], str | None] | None = None,
        request_id_from: Callable[[Any], str] | None = None,
        resolve_intent: Callable[[Any], str | None] | None = None,
        allow_fallback: bool = False,
        allow_degraded: bool = False,
        allow_high_risk: bool = False,
        reject_ip_change: bool = False,
        allowed_origins: Iterable[str] | None = None,
        send_client_ip: bool = True,
    ) -> None:
        if not isinstance(client, Client):
            raise TypeError("botguard: Guard 需要有效的 Client 实例")
        resolved_app = app_key if app_key is not None else client.app_key
        if not isinstance(resolved_app, str) or APP_KEY_PATTERN.fullmatch(resolved_app) is None:
            raise ValueError("botguard: Guard 需要合法的 app_key（Client app_key 或 Guard app_key）")
        if not isinstance(action, str) or ACTION_PATTERN.fullmatch(action) is None:
            raise ValueError("botguard: action 格式错误：应为 [a-z0-9_]，1–32 个字符")

        normalized_origins: list[str] = []
        if allowed_origins is not None:
            for raw in allowed_origins:
                cleaned = str(raw).strip().lower().rstrip("/")
                if not valid_origin_pattern(cleaned):
                    raise ValueError(
                        f"botguard: allowed_origins 来源格式错误：{raw!r}（应为 https://host[:port] 或 https://*.host[:port]）"
                    )
                normalized_origins.append(cleaned)

        if resolve_intent is not None and not callable(resolve_intent):
            raise TypeError("botguard: resolve_intent 必须为可调用对象")

        self.client = client
        self.app_key = resolved_app
        self.action = action
        self.token_field = token_field if token_field else DEFAULT_TOKEN_FIELD
        self._token_from = token_from
        self._client_ip_from = client_ip_from
        self._request_id_from = request_id_from
        self._resolve_intent = resolve_intent
        self._origins = tuple(normalized_origins)
        self.reject_ip_change = bool(reject_ip_change)
        self.send_client_ip = bool(send_client_ip)

        accept: set[str] = set()
        if allow_fallback:
            accept.add(STEP_UP_FALLBACK)
        if allow_degraded:
            accept.add(STEP_UP_DEGRADED)
        if allow_high_risk:
            accept.add(STEP_UP_HIGH_RISK)
        self._accept = frozenset(accept)

    def check(
        self,
        token: Any = None,
        *,
        client_ip: str | None = None,
        request_id: str | None = None,
        intent: str | None = None,
        intent_hash: str | None = None,
    ) -> VerifyResult:
        """Verifies a raw token value and applies Guard's origin, IP-change, and step-up policy."""
        clean_ip: str | None = None
        if self.send_client_ip and client_ip is not None:
            normalized = normalize_client_ip(client_ip)
            clean_ip = normalized if normalized != "" else None

        res = self.client.verify(
            VerifyRequest(
                app_key=self.app_key,
                token=token if isinstance(token, str) else "",
                action=self.action,
                request_id=request_id if request_id is not None else new_request_id(),
                client_ip=clean_ip,
                intent=intent,
                intent_hash=intent_hash,
            )
        )
        return self._apply_policy(res)

    def check_request(
        self,
        request: Any = None,
        *,
        form: Mapping[str, Any] | None = None,
        headers: Mapping[str, Any] | None = None,
        json_body: Mapping[str, Any] | None = None,
        client_ip: str | None = None,
        request_id: str | None = None,
        intent: str | None = None,
        intent_hash: str | None = None,
    ) -> VerifyResult:
        """Framework-agnostic request verification (Flask, Django, FastAPI/Starlette, WSGI/ASGI)."""
        if self._token_from is not None:
            raw_token = self._token_from(request)
        else:
            raw_token = _extract_token_from_request(
                request,
                self.token_field,
                form=form,
                headers=headers,
                json_body=json_body,
            )

        resolved_ip = client_ip
        if resolved_ip is None and self._client_ip_from is not None:
            resolved_ip = self._client_ip_from(request)

        resolved_rid = request_id
        if resolved_rid is None:
            resolved_rid = (
                self._request_id_from(request)
                if self._request_id_from is not None
                else new_request_id()
            )

        resolved_intent = intent
        if resolved_intent is None and intent_hash is None and self._resolve_intent is not None:
            resolved_intent = self._resolve_intent(request)

        return self.check(
            raw_token,
            client_ip=resolved_ip,
            request_id=resolved_rid,
            intent=resolved_intent,
            intent_hash=intent_hash,
        )

    def _apply_policy(self, res: VerifyResult) -> VerifyResult:
        if res.passed and self._origins and not origin_allowed(self._origins, res.origin):
            return self._hold(res, REASON_ORIGIN_NOT_ALLOWED)
        if res.passed and self.reject_ip_change and res.ip_changed():
            return self._hold(res, REASON_VERIFY_IP_CHANGED)
        why = res.step_up()
        if why is not None and why not in self._accept:
            return self._hold(res, why)
        return res

    @staticmethod
    def _hold(res: VerifyResult, reason: str) -> VerifyResult:
        return VerifyResult.of_reject(
            reason,
            res.request_id,
            app_key=res.app_key,
            action=res.action,
            verified_at=res.verified_at,
            challenge_kind=res.challenge_kind,
            risk_level=res.risk_level,
            risk_reasons=res.risk_reasons,
            origin=res.origin,
        )
