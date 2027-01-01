package io.botguard.sdk;

/**
 * Base runtime exception for all BotGuard SDK errors (caller misconfiguration and gateway
 * unavailability).
 *
 * <p>Token rejections from end users are never thrown as exceptions; they return a
 * {@link VerifyResult} with {@link VerifyResult#isPassed()} {@code == false}.
 */
public class BotGuardException extends RuntimeException {

    private static final long serialVersionUID = 1L;

    private final String code;
    private final int httpStatus;
    private final String requestId;

    public BotGuardException(String code, int httpStatus, String requestId, String message) {
        this(code, httpStatus, requestId, message, null);
    }

    public BotGuardException(
            String code, int httpStatus, String requestId, String message, Throwable cause) {
        super(message, cause);
        this.code = (code == null || code.isEmpty()) ? null : code;
        this.httpStatus = httpStatus;
        this.requestId = (requestId == null || requestId.isEmpty()) ? null : requestId;
    }

    /**
     * Contract error code (for example {@code "INVALID_REQUEST"}, {@code "UNAUTHORIZED"},
     * {@code "RATE_LIMITED"}, {@code "UNAVAILABLE"}), or {@code null} when the HTTP response did
     * not carry one.
     */
    public final String code() {
        return code;
    }

    /**
     * HTTP response status code, or {@code 0} when no HTTP response was received (local validation
     * failure or network/timeout error).
     */
    public final int httpStatus() {
        return httpStatus;
    }

    /**
     * Caller {@code request_id} associated with the verification attempt, or {@code null} if unset
     * or malformed.
     */
    public final String requestId() {
        return requestId;
    }
}
