package io.botguard.sdk;

/**
 * Contract rejection and risk reason codes returned by {@code POST /v1/verify}.
 *
 * <p>The gateway may introduce additional rejection reason codes in future versions; unknown
 * rejection reasons are still surfaced as {@link VerifyResult#isPassed()} {@code == false}.
 */
public final class Reasons {

    public static final String TOKEN_INVALID = "TOKEN_INVALID";
    public static final String TOKEN_EXPIRED = "TOKEN_EXPIRED";
    public static final String TOKEN_CONSUMED = "TOKEN_CONSUMED";
    public static final String APP_MISMATCH = "APP_MISMATCH";
    public static final String ACTION_MISMATCH = "ACTION_MISMATCH";
    public static final String ORIGIN_NOT_ALLOWED = "ORIGIN_NOT_ALLOWED";
    public static final String INTENT_MISMATCH = "INTENT_MISMATCH";

    public static final String IP_CHANGED = "IP_CHANGED";
    public static final String EXACT_IP_CHANGED = "EXACT_IP_CHANGED";
    public static final String VERIFY_IP_CHANGED = "VERIFY_IP_CHANGED";
    public static final String CAPACITY_DEGRADED = "CAPACITY_DEGRADED";

    public static final String STEP_UP_FALLBACK = StepUpReasons.STEP_UP_FALLBACK;
    public static final String STEP_UP_DEGRADED = StepUpReasons.STEP_UP_DEGRADED;
    public static final String STEP_UP_HIGH_RISK = StepUpReasons.STEP_UP_HIGH_RISK;

    private Reasons() {
    }
}
