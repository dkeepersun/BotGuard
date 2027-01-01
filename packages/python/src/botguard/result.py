from __future__ import annotations

import dataclasses
import json
import secrets
import sys
from typing import Any, ClassVar, Sequence

from .exceptions import CallerError
from .signer import INTENT_HASH_PATTERN, hash_intent

_SLOTS = {"slots": True} if sys.version_info >= (3, 10) else {}

REASON_TOKEN_INVALID = "TOKEN_INVALID"
REASON_TOKEN_EXPIRED = "TOKEN_EXPIRED"
REASON_TOKEN_CONSUMED = "TOKEN_CONSUMED"
REASON_APP_MISMATCH = "APP_MISMATCH"
REASON_ACTION_MISMATCH = "ACTION_MISMATCH"
REASON_ORIGIN_NOT_ALLOWED = "ORIGIN_NOT_ALLOWED"
REASON_INTENT_MISMATCH = "INTENT_MISMATCH"

STEP_UP_FALLBACK = "STEP_UP_FALLBACK"
STEP_UP_DEGRADED = "STEP_UP_DEGRADED"
STEP_UP_HIGH_RISK = "STEP_UP_HIGH_RISK"

REASON_IP_CHANGED = "IP_CHANGED"
REASON_EXACT_IP_CHANGED = "EXACT_IP_CHANGED"
REASON_VERIFY_IP_CHANGED = "VERIFY_IP_CHANGED"

KIND_FALLBACK = "fallback"
RISK_HIGH = "high"
RISK_CAPACITY_DEGRADED = "CAPACITY_DEGRADED"


def new_request_id() -> str:
    """Generates a cryptographically random UUID v4 suitable for request_id."""
    b = bytearray(secrets.token_bytes(16))
    b[6] = (b[6] & 0x0F) | 0x40
    b[8] = (b[8] & 0x3F) | 0x80
    h = b.hex()
    return f"{h[0:8]}-{h[8:12]}-{h[12:16]}-{h[16:20]}-{h[20:32]}"


def is_step_up(reason: str | None) -> bool:
    """Reports whether reason is one of the step-up reason codes."""
    return reason in (STEP_UP_FALLBACK, STEP_UP_DEGRADED, STEP_UP_HIGH_RISK)


@dataclasses.dataclass(frozen=True, **_SLOTS)
class VerifyRequest:
    """Parameters for a single /v1/verify request."""

    app_key: str
    token: str
    action: str
    request_id: str
    client_ip: str | None = None
    intent: str | None = None
    intent_hash: str | None = None

    @staticmethod
    def new_request_id() -> str:
        return new_request_id()

    def resolve_intent_hash(self) -> str | None:
        has_intent = self.intent is not None and self.intent != ""
        has_hash = self.intent_hash is not None and self.intent_hash != ""
        if has_intent and has_hash:
            raise CallerError(
                "BotGuard 请求未发送，intent 与 intent_hash 不能同时传入",
                status=0,
                code="INVALID_REQUEST",
            )
        if has_intent:
            return hash_intent(self.intent)  # type: ignore[arg-type]
        if has_hash:
            if not isinstance(self.intent_hash, str) or INTENT_HASH_PATTERN.fullmatch(self.intent_hash) is None:
                raise CallerError(
                    "BotGuard 请求未发送，intent_hash 格式错误：应为 64 位小写十六进制 SHA-256",
                    status=0,
                    code="INVALID_REQUEST",
                )
            return self.intent_hash
        return None

    def to_json_bytes(self, resolved_intent_hash: str | None = None) -> bytes:
        payload: dict[str, str] = {
            "app_key": self.app_key,
            "token": self.token,
            "action": self.action,
            "request_id": self.request_id,
        }
        if self.client_ip is not None and self.client_ip != "":
            payload["client_ip"] = self.client_ip
        digest = resolved_intent_hash if resolved_intent_hash is not None else self.resolve_intent_hash()
        if digest is not None and digest != "":
            payload["intent_hash"] = digest
        return json.dumps(payload, separators=(",", ":"), ensure_ascii=False).encode("utf-8")


@dataclasses.dataclass(frozen=True, **_SLOTS)
class VerifyResult:
    """Immutable Passed or Rejected verification outcome."""

    TOKEN_INVALID: ClassVar[str] = REASON_TOKEN_INVALID
    TOKEN_EXPIRED: ClassVar[str] = REASON_TOKEN_EXPIRED
    TOKEN_CONSUMED: ClassVar[str] = REASON_TOKEN_CONSUMED
    APP_MISMATCH: ClassVar[str] = REASON_APP_MISMATCH
    ACTION_MISMATCH: ClassVar[str] = REASON_ACTION_MISMATCH
    ORIGIN_NOT_ALLOWED: ClassVar[str] = REASON_ORIGIN_NOT_ALLOWED
    INTENT_MISMATCH: ClassVar[str] = REASON_INTENT_MISMATCH

    STEP_UP_FALLBACK: ClassVar[str] = STEP_UP_FALLBACK
    STEP_UP_DEGRADED: ClassVar[str] = STEP_UP_DEGRADED
    STEP_UP_HIGH_RISK: ClassVar[str] = STEP_UP_HIGH_RISK

    IP_CHANGED: ClassVar[str] = REASON_IP_CHANGED
    EXACT_IP_CHANGED: ClassVar[str] = REASON_EXACT_IP_CHANGED
    VERIFY_IP_CHANGED: ClassVar[str] = REASON_VERIFY_IP_CHANGED

    passed: bool
    reason: str | None = None
    app_key: str | None = None
    action: str | None = None
    verified_at: int | None = None
    request_id: str = ""
    challenge_kind: str | None = None
    risk_level: str | None = None
    risk_reasons: tuple[str, ...] = ()
    origin: str | None = None

    def __post_init__(self) -> None:
        if not isinstance(self.risk_reasons, tuple):
            object.__setattr__(
                self,
                "risk_reasons",
                tuple(r for r in self.risk_reasons if isinstance(r, str)),
            )

    @property
    def rejected(self) -> bool:
        return not self.passed

    @classmethod
    def of_pass(
        cls,
        app_key: str,
        action: str,
        verified_at: int,
        request_id: str,
        *,
        challenge_kind: str | None = None,
        risk_level: str | None = None,
        risk_reasons: Sequence[str] = (),
        origin: str | None = None,
    ) -> VerifyResult:
        return cls(
            passed=True,
            reason=None,
            app_key=app_key,
            action=action,
            verified_at=verified_at,
            request_id=request_id,
            challenge_kind=challenge_kind,
            risk_level=risk_level,
            risk_reasons=tuple(r for r in risk_reasons if isinstance(r, str)),
            origin=origin,
        )

    @classmethod
    def of_reject(
        cls,
        reason: str,
        request_id: str = "",
        *,
        app_key: str | None = None,
        action: str | None = None,
        verified_at: int | None = None,
        challenge_kind: str | None = None,
        risk_level: str | None = None,
        risk_reasons: Sequence[str] = (),
        origin: str | None = None,
    ) -> VerifyResult:
        return cls(
            passed=False,
            reason=reason,
            app_key=app_key,
            action=action,
            verified_at=verified_at,
            request_id=request_id,
            challenge_kind=challenge_kind,
            risk_level=risk_level,
            risk_reasons=tuple(r for r in risk_reasons if isinstance(r, str)),
            origin=origin,
        )

    def step_up(self) -> str | None:
        """Returns STEP_UP_FALLBACK, STEP_UP_DEGRADED, or STEP_UP_HIGH_RISK when
        a passed token requires a second check, or None when none applies."""
        if not self.passed:
            return None
        if self.challenge_kind == KIND_FALLBACK:
            return STEP_UP_FALLBACK
        if RISK_CAPACITY_DEGRADED in self.risk_reasons:
            return STEP_UP_DEGRADED
        if self.risk_level == RISK_HIGH:
            return STEP_UP_HIGH_RISK
        return None

    def ip_changed(self) -> bool:
        """Reports whether a passed token switched network prefixes or exact IP
        buckets between issue, solve, and verify (IP_CHANGED, EXACT_IP_CHANGED,
        or VERIFY_IP_CHANGED)."""
        return self.passed and (
            REASON_VERIFY_IP_CHANGED in self.risk_reasons
            or REASON_IP_CHANGED in self.risk_reasons
            or REASON_EXACT_IP_CHANGED in self.risk_reasons
        )

    def to_dict(self) -> dict[str, Any]:
        return {
            "passed": self.passed,
            "reason": self.reason,
            "app_key": self.app_key,
            "action": self.action,
            "verified_at": self.verified_at,
            "request_id": self.request_id,
            "challenge_kind": self.challenge_kind,
            "risk_level": self.risk_level,
            "risk_reasons": list(self.risk_reasons),
            "origin": self.origin,
        }
