package io.botguard.sdk;

/**
 * Thrown when verification outcome is unknown because the gateway returned {@code 429}, {@code 5xx},
 * a malformed/out-of-contract response, or a network/timeout failure occurred after exhausting
 * configured retries.
 *
 * <p>Because the gateway may already have consumed the token, callers must never let the protected
 * business side effect proceed; either retry later with the exact same {@code request_id} or ask
 * the user to try again later.
 */
public final class BotGuardUnavailableException extends BotGuardException {

    private static final long serialVersionUID = 1L;

    private final Long retryAfterSeconds;
    private final boolean protocol;

    public BotGuardUnavailableException(
            String code,
            int httpStatus,
            Long retryAfterSeconds,
            String requestId,
            String message) {
        this(code, httpStatus, retryAfterSeconds, requestId, false, message, null);
    }

    public BotGuardUnavailableException(
            String code,
            int httpStatus,
            Long retryAfterSeconds,
            String requestId,
            boolean protocol,
            String message,
            Throwable cause) {
        super(code, httpStatus, requestId, message, cause);
        this.retryAfterSeconds = retryAfterSeconds;
        this.protocol = protocol;
    }

    /**
     * Parsed {@code Retry-After} delay in seconds (from delay-seconds or HTTP-date), or {@code null}
     * when the response carried no valid {@code Retry-After} header.
     */
    public Long retryAfterSeconds() {
        return retryAfterSeconds;
    }

    /**
     * Returns {@code true} when the gateway response violated the wire contract (for example
     * malformed {@code 200} JSON, missing {@code success}, oversized payload, or mismatched
     * {@code app_key}/{@code action}). Protocol errors are never automatically retried.
     */
    public boolean isProtocol() {
        return protocol;
    }
}
