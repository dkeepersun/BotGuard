package io.botguard.sdk;

import io.botguard.sdk.internal.IpValidator;
import io.botguard.sdk.internal.OriginMatcher;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.Collection;
import java.util.HashSet;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.Set;
import java.util.function.Function;
import java.util.function.Supplier;

/**
 * Framework-agnostic verification policy evaluator enforcing fixed action, origin allowlist,
 * step-up rules, network-change rejection, and optional business intent resolution.
 *
 * <p>Thread-safe and dependency-free; designed to plug directly into Spring Boot
 * {@code OncePerRequestFilter}, Jakarta Servlet {@code Filter}, or plain Java HTTP handlers.
 */
public final class BotGuardGuard {

    public static final String DEFAULT_TOKEN_FIELD = "botguard_token";
    public static final String TOKEN_HEADER = "X-BotGuard-Token";

    private final BotGuardClient client;
    private final String appKey;
    private final String action;
    private final String tokenField;
    private final List<String> allowedOrigins;
    private final Set<String> acceptedStepUps;
    private final boolean rejectIpChange;
    private final Supplier<String> intentResolver;

    private BotGuardGuard(Builder builder) {
        this.client = builder.client;
        this.appKey = builder.appKey;
        this.action = builder.action;
        this.tokenField = (builder.tokenField == null || builder.tokenField.isEmpty())
                ? DEFAULT_TOKEN_FIELD
                : builder.tokenField;
        this.allowedOrigins = List.copyOf(builder.allowedOrigins);
        Set<String> accept = new HashSet<>(4);
        if (builder.allowFallback) {
            accept.add(StepUpReasons.STEP_UP_FALLBACK);
        }
        if (builder.allowDegraded) {
            accept.add(StepUpReasons.STEP_UP_DEGRADED);
        }
        if (builder.allowHighRisk) {
            accept.add(StepUpReasons.STEP_UP_HIGH_RISK);
        }
        this.acceptedStepUps = Set.copyOf(accept);
        this.rejectIpChange = builder.rejectIpChange;
        this.intentResolver = builder.intentResolver;
    }

    /**
     * Creates a new {@link BotGuardGuard} builder for fixed server-side {@code action}.
     */
    public static Builder builder(BotGuardClient client, String action) {
        return new Builder(client, action);
    }

    /**
     * Extracts the captcha token from POST form fields first, falling back to the
     * {@code X-BotGuard-Token} request header (case-insensitive). Never consults URL query strings.
     */
    public static String extractToken(Map<String, String> formFields, Map<String, String> headers) {
        return extractToken(DEFAULT_TOKEN_FIELD, formFields, headers);
    }

    /**
     * Extracts the captcha token using a custom {@code tokenField} name from POST form fields first,
     * falling back to the {@code X-BotGuard-Token} request header (case-insensitive).
     */
    public static String extractToken(
            String tokenField, Map<String, String> formFields, Map<String, String> headers) {
        String field = (tokenField == null || tokenField.isEmpty()) ? DEFAULT_TOKEN_FIELD : tokenField;
        if (formFields != null) {
            String val = formFields.get(field);
            if (val != null && !val.isEmpty()) {
                return val;
            }
        }
        if (headers != null) {
            String direct = headers.get(TOKEN_HEADER);
            if (direct != null && !direct.isEmpty()) {
                return direct;
            }
            for (Map.Entry<String, String> entry : headers.entrySet()) {
                if (TOKEN_HEADER.equalsIgnoreCase(entry.getKey())
                        && entry.getValue() != null
                        && !entry.getValue().isEmpty()) {
                    return entry.getValue();
                }
            }
        }
        return "";
    }

    /**
     * Normalizes a request-derived remote address (e.g. {@code 203.0.113.5:54321},
     * {@code [2001:db8::1]:8443}, {@code fe80::1%en0}) into a bare IP literal, or {@code ""} when
     * empty or unparseable so malformed untrusted headers never trigger a 500 error.
     */
    public static String normalizeClientIp(String rawAddress) {
        return IpValidator.normalizeClientIp(rawAddress);
    }

    public String appKey() {
        return appKey;
    }

    public String action() {
        return action;
    }

    public String tokenField() {
        return tokenField;
    }

    /**
     * Verifies {@code token} against the gateway and evaluates all configured policies.
     */
    public GuardDecision check(String token) {
        return check(token, null, null, null);
    }

    /**
     * Verifies {@code token} with visitor {@code clientIp} (normalized safely) and evaluates all
     * configured policies.
     */
    public GuardDecision check(String token, String clientIp) {
        return check(token, clientIp, null, null);
    }

    /**
     * Verifies {@code token} with visitor {@code clientIp} and explicit raw {@code intent} subject,
     * then evaluates all configured policies.
     */
    public GuardDecision check(String token, String clientIp, String intent) {
        return check(token, clientIp, intent, null);
    }

    /**
     * Verifies {@code token} with visitor {@code clientIp}, explicit raw {@code intent} subject,
     * and server-issued {@code requestId}, then evaluates all configured policies.
     */
    public GuardDecision check(String token, String clientIp, String intent, String requestId) {
        String resolvedIntent = intent;
        if ((resolvedIntent == null || resolvedIntent.isEmpty()) && intentResolver != null) {
            resolvedIntent = intentResolver.get();
        }
        String normalizedIp = IpValidator.normalizeClientIp(clientIp);

        VerifyRequest.Builder reqBuilder = VerifyRequest.builder(token == null ? "" : token, action)
                .appKey(appKey);
        if (requestId != null && !requestId.isEmpty()) {
            reqBuilder.requestId(requestId);
        }
        if (!normalizedIp.isEmpty()) {
            reqBuilder.clientIp(normalizedIp);
        }
        if (resolvedIntent != null && !resolvedIntent.isEmpty()) {
            reqBuilder.intent(resolvedIntent);
        }

        try {
            VerifyResult result = client.verify(reqBuilder.build());
            return evaluate(result);
        } catch (BotGuardUnavailableException unavailable) {
            return GuardDecision.unavailable(unavailable);
        } catch (BotGuardCallerException caller) {
            return GuardDecision.misconfigured(caller);
        }
    }

    /**
     * Verifies a request context {@code context} using functional extractors (for example from a
     * {@code jakarta.servlet.http.HttpServletRequest}) without introducing compile-time Servlet
     * dependencies.
     */
    public <C> GuardDecision checkContext(
            C context,
            Function<C, String> tokenExtractor,
            Function<C, String> clientIpExtractor,
            Function<C, String> intentExtractor) {
        Objects.requireNonNull(tokenExtractor, "tokenExtractor");
        String token = tokenExtractor.apply(context);
        String clientIp = clientIpExtractor != null ? clientIpExtractor.apply(context) : null;
        String intent = intentExtractor != null ? intentExtractor.apply(context) : null;
        return check(token, clientIp, intent, null);
    }

    /**
     * Applies this guard's origin allowlist, IP-change policy, and step-up rules to an already
     * verified {@link VerifyResult}.
     */
    public GuardDecision evaluate(VerifyResult result) {
        Objects.requireNonNull(result, "result");
        if (!result.isPassed()) {
            return GuardDecision.rejected(result);
        }
        if (!allowedOrigins.isEmpty() && !OriginMatcher.matchesAny(allowedOrigins, result.origin())) {
            return GuardDecision.rejected(result.withRejection(Reasons.ORIGIN_NOT_ALLOWED));
        }
        if (rejectIpChange && result.isIpChanged()) {
            return GuardDecision.rejected(result.withRejection(Reasons.VERIFY_IP_CHANGED));
        }
        String why = result.stepUp();
        if (why != null && !acceptedStepUps.contains(why)) {
            return GuardDecision.rejected(result.withRejection(why));
        }
        return GuardDecision.allowed(result);
    }

    /**
     * Builder for {@link BotGuardGuard}.
     */
    public static final class Builder {
        private final BotGuardClient client;
        private final String action;
        private String appKey;
        private String tokenField = DEFAULT_TOKEN_FIELD;
        private final List<String> allowedOrigins = new ArrayList<>();
        private boolean allowFallback;
        private boolean allowDegraded;
        private boolean allowHighRisk;
        private boolean rejectIpChange;
        private Supplier<String> intentResolver;

        private Builder(BotGuardClient client, String action) {
            if (client == null) {
                throw new IllegalArgumentException("client must not be null");
            }
            if (action == null || !BotGuardClient.ACTION_PATTERN.matcher(action).matches()) {
                throw new IllegalArgumentException(
                        "Invalid action: expected ^[a-z0-9_]{1,32}$ (got: " + action + ")");
            }
            this.client = client;
            this.action = action;
            this.appKey = client.appKey();
        }

        public Builder appKey(String appKey) {
            this.appKey = appKey;
            return this;
        }

        public Builder tokenField(String tokenField) {
            this.tokenField = tokenField;
            return this;
        }

        /**
         * Configures allowed token origins ({@code *}, exact {@code scheme://host[:port]} /
         * {@code app://<id>}, or multi-label subdomain wildcard {@code scheme://*.domain[:port]}),
         * matching {@code domain.OriginMatches}.
         */
        public Builder allowedOrigins(Collection<String> origins) {
            this.allowedOrigins.clear();
            if (origins != null) {
                for (String raw : origins) {
                    String normalized = OriginMatcher.normalizePattern(raw);
                    if (normalized == null) {
                        throw new IllegalArgumentException("Invalid allowed origin pattern: " + raw);
                    }
                    this.allowedOrigins.add(normalized);
                }
            }
            return this;
        }

        /**
         * Varargs convenience overload for {@link #allowedOrigins(Collection)}.
         */
        public Builder allowedOrigins(String... origins) {
            return allowedOrigins(origins == null ? List.of() : Arrays.asList(origins));
        }

        public Builder allowFallback(boolean allowFallback) {
            this.allowFallback = allowFallback;
            return this;
        }

        public Builder allowDegraded(boolean allowDegraded) {
            this.allowDegraded = allowDegraded;
            return this;
        }

        public Builder allowHighRisk(boolean allowHighRisk) {
            this.allowHighRisk = allowHighRisk;
            return this;
        }

        public Builder rejectIpChange(boolean rejectIpChange) {
            this.rejectIpChange = rejectIpChange;
            return this;
        }

        /**
         * Configures an optional supplier resolving the raw business intent subject when not passed
         * explicitly to {@code check(...)}.
         */
        public Builder intentResolver(Supplier<String> intentResolver) {
            this.intentResolver = intentResolver;
            return this;
        }

        public BotGuardGuard build() {
            if (appKey == null || !BotGuardClient.APP_KEY_PATTERN.matcher(appKey).matches()) {
                throw new IllegalArgumentException(
                        "BotGuardGuard requires a valid appKey matching ^[A-Za-z0-9_-]{8,64}$");
            }
            return new BotGuardGuard(this);
        }
    }
}
