from __future__ import annotations

import base64
import hashlib
import hmac
import re
import secrets
import time

_HEX64_RE = re.compile(r"^[0-9a-f]{64}$")


class Signer:
    """BG1-HMAC-SHA256 request signing over exact UTF-8 request body bytes.

    Matches internal/service/signature and api/fixtures/hmac-signature-v1.json.
    """

    SCHEME = "BG1-HMAC-SHA256"
    VERIFY_PATH = "/v1/verify"

    HEADER_SECRET_ID = "X-BG-Secret-Id"
    HEADER_TIMESTAMP = "X-BG-Timestamp"
    HEADER_NONCE = "X-BG-Nonce"
    HEADER_SIGNATURE = "X-BG-Signature"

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
