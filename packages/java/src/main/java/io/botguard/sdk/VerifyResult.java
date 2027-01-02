package io.botguard.sdk;

import java.util.List;
import java.util.Objects;

/**
 * Immutable verification outcome ({@code Passed} or {@code Rejected}) from {@code POST /v1/verify}.
 */
public final class VerifyResult {

    private static final String KIND_FALLBACK = "fallback";
    private static final String RISK_HIGH = "high";

    private final boolean passed;
    private final String reason;
    private final String appKey;
    private final String action;
    private final long verifiedAt;
    private final String challengeKind;
    private final String riskLevel;
    private final List<String> riskReasons;
    private final String origin;
    private final String requestId;

    private VerifyResult(
            boolean passed,
            String reason,
            String appKey,
            String action,
            long verifiedAt,
            String challengeKind,
            String riskLevel,
            List<String> riskReasons,
            String origin,
            String requestId) {
        this.passed = passed;
        this.reason = reason;
        this.appKey = appKey;
        this.action = action;
        this.verifiedAt = verifiedAt;
        this.challengeKind = challengeKind;
        this.riskLevel = riskLevel;
        this.riskReasons = riskReasons == null ? List.of() : List.copyOf(riskReasons);
        this.origin = origin;
        this.requestId = requestId;
    }

    /**
     * Creates a rejected {@link VerifyResult} with {@code reason} and no {@code requestId}.
     */
    public static VerifyResult rejected(String reason) {
        return rejected(reason, null);
    }

    /**
     * Creates a rejected {@link VerifyResult} with {@code reason} and {@code requestId}.
     */
    public static VerifyResult rejected(String reason, String requestId) {
        if (reason == null || reason.isEmpty()) {
            throw new IllegalArgumentException("reason must not be null or empty");
        }
        return new VerifyResult(false, reason, null, null, 0L, null, null, List.of(), null, requestId);
    }

    /**
     * Creates a passed {@link VerifyResult}.
     */
    public static VerifyResult passed(
            String appKey,
            String action,
            long verifiedAt,
            String challengeKind,
            String riskLevel,
            List<String> riskReasons,
            String origin,
            String requestId) {
        return new VerifyResult(
                true,
                null,
                appKey,
                action,
                verifiedAt,
                challengeKind,
                riskLevel,
                riskReasons,
                origin,
                requestId);
    }

    /**
     * Returns a copy of this result marked rejected with {@code holdReason}, preserving gateway
     * risk metadata for policy inspection and logging.
     */
    public VerifyResult withRejection(String holdReason) {
        if (holdReason == null || holdReason.isEmpty()) {
            throw new IllegalArgumentException("holdReason must not be null or empty");
        }
        return new VerifyResult(
                false,
                holdReason,
                this.appKey,
                this.action,
                this.verifiedAt,
                this.challengeKind,
                this.riskLevel,
                this.riskReasons,
                this.origin,
                this.requestId);
    }

    public boolean isPassed() {
        return passed;
    }

    public boolean isRejected() {
        return !passed;
    }

    public String reason() {
        return reason;
    }

    public String appKey() {
        return appKey;
    }

    public String action() {
        return action;
    }

    public long verifiedAt() {
        return verifiedAt;
    }

    public String challengeKind() {
        return challengeKind;
    }

    public String riskLevel() {
        return riskLevel;
    }

    public List<String> riskReasons() {
        return riskReasons;
    }

    public String origin() {
        return origin;
    }

    public String requestId() {
        return requestId;
    }

    /**
     * Evaluates whether a passed token requires secondary step-up verification in contract
     * precedence order: {@link StepUpReasons#STEP_UP_FALLBACK},
     * {@link StepUpReasons#STEP_UP_DEGRADED}, {@link StepUpReasons#STEP_UP_HIGH_RISK}, or
     * {@code null} otherwise.
     */
    public String stepUp() {
        if (!passed) {
            return null;
        }
        if (KIND_FALLBACK.equals(challengeKind)) {
            return StepUpReasons.STEP_UP_FALLBACK;
        }
        if (riskReasons.contains(Reasons.CAPACITY_DEGRADED)) {
            return StepUpReasons.STEP_UP_DEGRADED;
        }
        if (RISK_HIGH.equals(riskLevel)) {
            return StepUpReasons.STEP_UP_HIGH_RISK;
        }
        return null;
    }

    /**
     * Returns {@code true} when passed and the visitor switched network prefixes or exact IP
     * buckets between challenge issue, solve, and server verify ({@code IP_CHANGED},
     * {@code EXACT_IP_CHANGED}, or {@code VERIFY_IP_CHANGED}).
     */
    public boolean isIpChanged() {
        return passed
                && (riskReasons.contains(Reasons.VERIFY_IP_CHANGED)
                        || riskReasons.contains(Reasons.IP_CHANGED)
                        || riskReasons.contains(Reasons.EXACT_IP_CHANGED));
    }

    @Override
    public boolean equals(Object o) {
        if (this == o) {
            return true;
        }
        if (!(o instanceof VerifyResult that)) {
            return false;
        }
        return passed == that.passed
                && verifiedAt == that.verifiedAt
                && Objects.equals(reason, that.reason)
                && Objects.equals(appKey, that.appKey)
                && Objects.equals(action, that.action)
                && Objects.equals(challengeKind, that.challengeKind)
                && Objects.equals(riskLevel, that.riskLevel)
                && Objects.equals(riskReasons, that.riskReasons)
                && Objects.equals(origin, that.origin)
                && Objects.equals(requestId, that.requestId);
    }

    @Override
    public int hashCode() {
        return Objects.hash(
                passed,
                reason,
                appKey,
                action,
                verifiedAt,
                challengeKind,
                riskLevel,
                riskReasons,
                origin,
                requestId);
    }

    @Override
    public String toString() {
        return "VerifyResult{"
                + "passed=" + passed
                + ", reason=" + reason
                + ", appKey=" + appKey
                + ", action=" + action
                + ", verifiedAt=" + verifiedAt
                + ", challengeKind=" + challengeKind
                + ", riskLevel=" + riskLevel
                + ", riskReasons=" + riskReasons
                + ", origin=" + origin
                + ", requestId=" + requestId
                + '}';
    }
}
