from __future__ import annotations


class BotGuardError(Exception):
    """Base class of all BotGuard SDK exceptions; none means verification passed."""

    def __init__(
        self,
        message: str,
        *,
        status: int = 0,
        code: str | None = None,
        request_id: str | None = None,
        cause: BaseException | None = None,
    ) -> None:
        super().__init__(message)
        self.message = message
        self.status = int(status)
        self.code = code if code else None
        self.request_id = request_id if request_id else None
        self.cause = cause
        if cause is not None:
            self.__cause__ = cause

    @property
    def http_status(self) -> int:
        return self.status

    @property
    def error_code(self) -> str | None:
        return self.code


class CallerError(BotGuardError):
    """Caller or configuration error (local INVALID_REQUEST, or HTTP 3xx/4xx except 429).

    Retrying the same request cannot succeed; alert operators rather than
    prompting the user to re-verify.
    """


class UnknownResultError(BotGuardError):
    """Unknown verification outcome (429, 5xx, network failure, timeout, or protocol violation).

    The gateway may already have consumed the token, so do not execute business
    side effects; retry with the exact same request_id if appropriate.
    """

    def __init__(
        self,
        message: str,
        *,
        status: int = 0,
        code: str | None = None,
        request_id: str | None = None,
        retry_after: int | None = None,
        protocol: bool = False,
        cause: BaseException | None = None,
    ) -> None:
        super().__init__(
            message,
            status=status,
            code=code,
            request_id=request_id,
            cause=cause,
        )
        self.retry_after = retry_after
        self.protocol = bool(protocol)


class ProtocolError(UnknownResultError):
    """Response broke the v1 contract (non-JSON, oversized >64 KiB, mismatched app/action, etc.).

    Treated as UnknownResultError with protocol=True and never retried automatically.
    """

    def __init__(
        self,
        message: str,
        *,
        status: int = 0,
        code: str | None = None,
        request_id: str | None = None,
        cause: BaseException | None = None,
    ) -> None:
        super().__init__(
            message,
            status=status,
            code=code,
            request_id=request_id,
            retry_after=None,
            protocol=True,
            cause=cause,
        )
