package io.botguard.sdk;

/**
 * Thrown for deterministic caller or configuration errors: local input validation failures
 * ({@code code = "INVALID_REQUEST"}, {@code httpStatus = 0}) and non-retryable 3xx/4xx responses
 * (excluding {@code 429}).
 *
 * <p>Retrying the same request cannot succeed; log an operational alert and fix caller code or
 * credentials rather than telling the end user their captcha failed.
 */
public final class BotGuardCallerException extends BotGuardException {

    private static final long serialVersionUID = 1L;

    public BotGuardCallerException(String code, int httpStatus, String requestId, String message) {
        super(code, httpStatus, requestId, message);
    }

    public BotGuardCallerException(
            String code, int httpStatus, String requestId, String message, Throwable cause) {
        super(code, httpStatus, requestId, message, cause);
    }
}
