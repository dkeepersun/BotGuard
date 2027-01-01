from __future__ import annotations

import base64
import hashlib
import hmac
import re
import secrets
import time

from .exceptions import CallerError

MAX_INTENT_SUBJECT_BYTES = 512
INTENT_HASH_PATTERN = re.compile(r"^[0-9a-f]{64}$")
_HEX64_RE = INTENT_HASH_PATTERN


def hash_intent(subject: str) -> str:
    """Computes the 64-character lowercase hex SHA-256 digest of subject's exact
    UTF-8 bytes (without trimming whitespace).

    Empty strings, non-strings, lone UTF-16 surrogates, or strings exceeding 512
    UTF-8 bytes raise CallerError with code='INVALID_REQUEST'.
    """
    if not isinstance(subject, str) or len(subject) == 0:
        raise CallerError(
            "BotGuard intent subject 格式错误：应为 1–512 字节的合法 UTF-8 字符串",
            status=0,
            code="INVALID_REQUEST",
        )
    try:
        raw = subject.encode("utf-8")
    except UnicodeEncodeError as exc:
        raise CallerError(
            "BotGuard intent subject 格式错误：应为 1–512 字节的合法 UTF-8 字符串",
            status=0,
            code="INVALID_REQUEST",
            cause=exc,
        ) from exc
    if len(raw) < 1 or len(raw) > MAX_INTENT_SUBJECT_BYTES:
        raise CallerError(
            "BotGuard intent subject 格式错误：应为 1–512 字节的合法 UTF-8 字符串",
            status=0,
            code="INVALID_REQUEST",
        )
    return hashlib.sha256(raw).hexdigest()


class Signer:
    """BG1-HMAC-SHA256 request signing over exact UTF-8 request body bytes.

    Matches internal/service/signature and api/fixtures/hmac-signature-v1.json.
    """

    SCHEME = "BG1-HMAC-SHA256"
    VERIFY_PATH = "/v1/verify"
    INTENT_SCHEME = "BG1-INTENT-HMAC-SHA256"
    INTENT_PREFIX = "bgi1"

    HEADER_SECRET_ID = "X-BG-Secret-Id"
    HEADER_TIMESTAMP = "X-BG-Timestamp"
    HEADER_NONCE = "X-BG-Nonce"
    HEADER_SIGNATURE = "X-BG-Signature"

    hash_intent = staticmethod(hash_intent)

    @staticmethod
    def canonical(
        method: str,
        path: str,
        timestamp: int,
        nonce: str,
        body: bytes | str,
    ) -> str:
        raw = body.encode("utf-8") if isinstance(body, str) else bytes(body)
        digest = hashlib.sha256(raw).hexdigest()
        return f"{Signer.SCHEME}\n{method}\n{path}\n{timestamp}\n{nonce}\n{digest}"

    @staticmethod
    def intent_canonical(
        app_key: str,
        action: str,
        exp: int | str,
        intent_hash: str,
    ) -> str:
        return f"{Signer.INTENT_SCHEME}\n{app_key}\n{action}\n{exp}\n{intent_hash}"

    @staticmethod
    def sign(secret_key: str | bytes, canonical: str) -> str:
        key_bytes = (
            secret_key.encode("utf-8")
            if isinstance(secret_key, str)
            else bytes(secret_key)
        )
        return hmac.new(key_bytes, canonical.encode("utf-8"), hashlib.sha256).hexdigest()

    @staticmethod
    def verify(secret_key: str | bytes, canonical: str, signature: str) -> bool:
        if not isinstance(signature, str) or _HEX64_RE.fullmatch(signature) is None:
            return False
        expected = Signer.sign(secret_key, canonical)
        return hmac.compare_digest(expected, signature)

    @staticmethod
    def new_nonce() -> str:
        return base64.urlsafe_b64encode(secrets.token_bytes(24)).rstrip(b"=").decode("ascii")

    @staticmethod
    def headers(
        secret_id: str,
        secret_key: str | bytes,
        body: bytes | str,
        *,
        timestamp: int | None = None,
        nonce: str | None = None,
    ) -> dict[str, str]:
        ts = int(time.time()) if timestamp is None else int(timestamp)
        n = Signer.new_nonce() if nonce is None else nonce
        canonical = Signer.canonical("POST", Signer.VERIFY_PATH, ts, n, body)
        return {
            Signer.HEADER_SECRET_ID: secret_id,
            Signer.HEADER_TIMESTAMP: str(ts),
            Signer.HEADER_NONCE: n,
            Signer.HEADER_SIGNATURE: Signer.sign(secret_key, canonical),
        }
