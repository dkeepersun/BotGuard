package io.botguard.sdk;

import java.util.UUID;

/**
 * Immutable parameters for a single {@code POST /v1/verify} call.
 *
 * <p>Keep {@link #requestId()} stable across application-level retries of the same business
 * operation so the gateway returns its idempotent decision rather than consuming the token twice.
 */
public final class VerifyRequest {

    private final String token;
    private final String action;
    private final String appKey;
    private final boolean appKeyConfigured;
    private final String requestId;
    private final String clientIp;
    private final String intent;
    private final String intentHash;

    private VerifyRequest(Builder builder) {
        this.token = builder.token;
        this.action = builder.action;
        this.appKey = builder.appKey;
        this.appKeyConfigured = builder.appKeyConfigured;
        this.requestId = (builder.requestId == null || builder.requestId.isEmpty())
                ? UUID.randomUUID().toString()
                : builder.requestId;
        this.clientIp = builder.clientIp;
        this.intent = builder.intent;
        this.intentHash = builder.intentHash;
    }

    /**
     * Creates a new builder for verifying {@code token} against fixed server-side {@code action}.
     */
    public static Builder builder(String token, String action) {
        return new Builder(token, action);
    }

    public String token() {
        return token;
    }

    public String action() {
        return action;
    }

    public String appKey() {
        return appKey;
    }

    boolean isAppKeyConfigured() {
        return appKeyConfigured;
    }

    public String requestId() {
        return requestId;
    }

    public String clientIp() {
        return clientIp;
    }

    public String intent() {
        return intent;
    }

    public String intentHash() {
        return intentHash;
    }

    /**
     * Builder for {@link VerifyRequest}.
     */
    public static final class Builder {
        private final String token;
        private final String action;
        private String appKey;
        private boolean appKeyConfigured;
        private String requestId;
        private String clientIp;
        private String intent;
        private String intentHash;

        private Builder(String token, String action) {
            this.token = token;
            this.action = action;
        }

        public Builder appKey(String appKey) {
            this.appKey = appKey;
            this.appKeyConfigured = true;
            return this;
        }

        /**
         * Sets the idempotency {@code request_id}. When {@code null} or empty, {@link #build()}
         * auto-generates a fresh UUID v4.
         */
        public Builder requestId(String requestId) {
            this.requestId = requestId;
            return this;
        }

        /**
         * Sets the visitor's bare IPv4 or IPv6 literal (without port, brackets, CIDR, or zone).
         * Omitted from the JSON payload when {@code null} or empty.
         */
        public Builder clientIp(String clientIp) {
            this.clientIp = clientIp;
            return this;
        }

        /**
         * Sets the raw UTF-8 business intent subject (1..512 UTF-8 bytes), which the SDK hashes
         * locally via {@link BotGuardClient#hashIntent(String)} so raw PII never leaves the server.
         * Mutually exclusive with {@link #intentHash(String)}.
         */
        public Builder intent(String intent) {
            this.intent = intent;
            return this;
        }

        /**
         * Sets a pre-computed 64-character lowercase hex SHA-256 {@code intent_hash}.
         * Mutually exclusive with {@link #intent(String)}.
         */
        public Builder intentHash(String intentHash) {
            this.intentHash = intentHash;
            return this;
        }

        public VerifyRequest build() {
            return new VerifyRequest(this);
        }
    }
}
