package io.botguard.sdk;

/**
 * Step-up verification codes derived from a passed {@link VerifyResult}.
 */
public final class StepUpReasons {

    public static final String STEP_UP_FALLBACK = "STEP_UP_FALLBACK";
    public static final String STEP_UP_DEGRADED = "STEP_UP_DEGRADED";
    public static final String STEP_UP_HIGH_RISK = "STEP_UP_HIGH_RISK";

    private StepUpReasons() {
    }

    /**
     * Returns {@code true} if {@code reason} is one of the three contract step-up codes.
     */
    public static boolean isStepUp(String reason) {
        return STEP_UP_FALLBACK.equals(reason)
                || STEP_UP_DEGRADED.equals(reason)
                || STEP_UP_HIGH_RISK.equals(reason);
    }
}
