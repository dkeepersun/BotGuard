package io.botguard.sdk;

import io.botguard.sdk.internal.Json;
import java.util.LinkedHashMap;
import java.util.Map;
import java.util.Objects;

/**
 * Policy decision produced by {@link BotGuardGuard}.
 */
public final class GuardDecision {

    public static final String CODE_OK = "OK";
    public static final String CODE_REJECTED = "BOTGUARD_REJECTED";
    public static final String CODE_STEP_UP = "BOTGUARD_STEP_UP";
    public static final String CODE_MISCONFIGURED = "BOTGUARD_MISCONFIGURED";
    public static final String CODE_UNAVAILABLE = "BOTGUARD_UNAVAILABLE";

    private final boolean allowed;
    private final int status;
    private final String code;
    private final String reason;
    private final String message;
    private final String stepUp;
    private final VerifyResult verifyResult;
    private final Long retryAfterSeconds;
    private final BotGuardException exception;

    private GuardDecision(
            boolean allowed,
            int status,
            String code,
            String reason,
            String message,
            String stepUp,
            VerifyResult verifyResult,
            Long retryAfterSeconds,
            BotGuardException exception) {
        this.allowed = allowed;
        this.status = status;
        this.code = Objects.requireNonNull(code, "code");
        this.reason = reason;
        this.message = message;
        this.stepUp = stepUp;
        this.verifyResult = verifyResult;
        this.retryAfterSeconds = retryAfterSeconds;
        this.exception = exception;
    }

    static GuardDecision allowed(VerifyResult result) {
        return new GuardDecision(
                true,
                200,
                CODE_OK,
                null,
                null,
                result.stepUp(),
                result,
                null,
                null);
    }

    static GuardDecision rejected(VerifyResult rejectedResult) {
        String reason = rejectedResult.reason();
        if (StepUpReasons.isStepUp(reason)) {
            return new GuardDecision(
                    false,
                    403,
                    CODE_STEP_UP,
                    reason,
                    "需要进一步验证",
                    reason,
                    rejectedResult,
                    null,
                    null);
        }
        return new GuardDecision(
                false,
                403,
                CODE_REJECTED,
                reason,
                "人机验证未通过，请重新验证",
                null,
                rejectedResult,
                null,
                null);
    }

    static GuardDecision unavailable(BotGuardUnavailableException err) {
        Long after = (err.retryAfterSeconds() != null && err.retryAfterSeconds().longValue() > 0L)
                ? err.retryAfterSeconds()
                : null;
        return new GuardDecision(
                false,
                503,
                CODE_UNAVAILABLE,
                null,
                "人机验证服务暂时不可用，请稍后再试",
                null,
                null,
                after,
                err);
    }

    static GuardDecision misconfigured(BotGuardCallerException err) {
        return new GuardDecision(
                false,
                500,
                CODE_MISCONFIGURED,
                null,
                "人机验证配置错误",
                null,
                null,
                null,
                err);
    }

    /**
     * Returns {@code true} only when the token passed gateway verification AND satisfied all
     * configured {@link BotGuardGuard} policies.
     */
    public boolean isAllowed() {
        return allowed;
    }

    /**
     * Recommended HTTP status code ({@code 200} when allowed, {@code 403} on token/policy/step-up
     * rejection, {@code 500} on caller misconfiguration, {@code 503} when gateway is unavailable).
     */
    public int status() {
        return status;
    }

    /**
     * Application-facing response code ({@code "OK"}, {@code "BOTGUARD_REJECTED"},
     * {@code "BOTGUARD_STEP_UP"}, {@code "BOTGUARD_MISCONFIGURED"}, or
     * {@code "BOTGUARD_UNAVAILABLE"}).
     */
    public String code() {
        return code;
    }

    /**
     * Underlying rejection or step-up reason when {@code status == 403}, or {@code null} otherwise.
     */
    public String reason() {
        return reason;
    }

    /**
     * Default user-safe message for non-200 responses, or {@code null} when allowed.
     */
    public String message() {
        return message;
    }

    /**
     * Step-up code ({@code "STEP_UP_FALLBACK"}, {@code "STEP_UP_DEGRADED"},
     * {@code "STEP_UP_HIGH_RISK"}) when a step-up condition triggered (or was explicitly permitted),
     * or {@code null} otherwise.
     */
    public String stepUp() {
        return stepUp;
    }

    /**
     * Underlying {@link VerifyResult} for {@code 200} and {@code 403} decisions, or {@code null}
     * when verification threw {@link BotGuardException} ({@code 500}/{@code 503}).
     */
    public VerifyResult verifyResult() {
        return verifyResult;
    }

    /**
     * Recommended {@code Retry-After} header value in seconds for {@code 503} decisions, or
     * {@code null} when absent.
     */
    public Long retryAfterSeconds() {
        return retryAfterSeconds;
    }

    /**
     * Underlying SDK exception for {@code 500}/{@code 503} decisions, or {@code null} otherwise.
     */
    public BotGuardException exception() {
        return exception;
    }

    /**
     * Serializes the standard error JSON body ({@code {"code":...,"reason":...,"message":...}}) for
     * non-allowed responses, matching the Go, Node.js, and Python guards.
     */
    public String toJsonBody() {
        Map<String, Object> body = new LinkedHashMap<>(3);
        body.put("code", code);
        if (reason != null) {
            body.put("reason", reason);
        }
        if (message != null) {
            body.put("message", message);
        }
        return Json.stringify(body);
    }

    @Override
    public String toString() {
        return "GuardDecision{"
                + "allowed=" + allowed
                + ", status=" + status
                + ", code=" + code
                + ", reason=" + reason
                + ", stepUp=" + stepUp
                + '}';
    }
}
