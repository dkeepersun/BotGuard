package io.botguard.sdk;

import io.botguard.sdk.internal.HmacSigner;
import io.botguard.sdk.internal.IpValidator;
import io.botguard.sdk.internal.Json;
import java.io.ByteArrayOutputStream;
import java.io.IOException;
import java.io.InputStream;
import java.net.URI;
import java.net.URISyntaxException;
import java.net.http.HttpClient;
import java.net.http.HttpRequest;
import java.net.http.HttpResponse;
import java.nio.ByteBuffer;
import java.nio.CharBuffer;
import java.nio.charset.CharacterCodingException;
import java.nio.charset.CharsetEncoder;
import java.nio.charset.CodingErrorAction;
import java.nio.charset.StandardCharsets;
import java.time.Clock;
import java.time.Duration;
import java.time.Instant;
import java.time.ZoneOffset;
import java.time.ZonedDateTime;
import java.time.format.DateTimeFormatter;
import java.time.format.DateTimeFormatterBuilder;
import java.time.format.DateTimeParseException;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import java.util.Objects;
import java.util.function.Supplier;
import java.util.regex.Pattern;

/**
 * Thread-safe, zero-dependency Java 17+ server-side BotGuard client for {@code POST /v1/verify} and
 * offline {@code bgi1} pre-signed business intent tickets.
 */
public final class BotGuardClient {

    public static final Duration DEFAULT_TIMEOUT = Duration.ofSeconds(3);
    public static final Duration MIN_TIMEOUT = Duration.ofMillis(50);
    public static final Duration DEFAULT_RETRY_INITIAL_BACKOFF = Duration.ofMillis(50);
    public static final Duration DEFAULT_INTENT_TTL = Duration.ofSeconds(300);
    public static final int DEFAULT_MAX_RETRIES = 1;
    public static final int MAX_RETRIES_LIMIT = 3;
    public static final int MAX_RESPONSE_BYTES = 64 * 1024;
    public static final int MAX_INTENT_SUBJECT_BYTES = 512;
    public static final long MIN_INTENT_TTL_SECONDS = 1L;
    public static final long MAX_INTENT_TTL_SECONDS = 86_400L;

    static final Pattern APP_KEY_PATTERN = Pattern.compile("^[A-Za-z0-9_-]{8,64}$");
    static final Pattern SECRET_ID_PATTERN = Pattern.compile("^[A-Za-z0-9_-]{8,64}$");
    static final Pattern ACTION_PATTERN = Pattern.compile("^[a-z0-9_]{1,32}$");
    static final Pattern REQUEST_ID_PATTERN = Pattern.compile("^[A-Za-z0-9_-]{1,64}$");
    static final Pattern TOKEN_PATTERN = Pattern.compile("^[A-Za-z0-9._-]{1,256}$");
    static final Pattern INTENT_HASH_PATTERN = Pattern.compile("^[0-9a-f]{64}$");
    private static final Pattern DIGITS_PATTERN = Pattern.compile("^\\d+$");

    private static final DateTimeFormatter RFC_850_DATE =
            new DateTimeFormatterBuilder()
                    .parseCaseInsensitive()
                    .appendPattern("EEEE, dd-MMM-yy HH:mm:ss 'GMT'")
                    .toFormatter(Locale.US)
                    .withZone(ZoneOffset.UTC);

    private static final DateTimeFormatter ASCTIME_DATE =
            new DateTimeFormatterBuilder()
                    .parseCaseInsensitive()
                    .appendPattern("EEE MMM ppd HH:mm:ss yyyy")
                    .toFormatter(Locale.US)
                    .withZone(ZoneOffset.UTC);

    private final URI verifyUri;
    private final String secretId;
    private final byte[] secretKeyBytes;
    private final String appKey;
    private final Duration timeout;
    private final int maxRetries;
    private final Duration retryInitialBackoff;
    private final Clock clock;
    private final Supplier<String> nonceSupplier;
    private final Transport transport;

    private BotGuardClient(Builder builder) {
        this.verifyUri = builder.verifyUri;
        this.secretId = builder.secretId;
        this.secretKeyBytes = Arrays.copyOf(builder.secretKeyBytes, builder.secretKeyBytes.length);
        this.appKey = (builder.appKey == null || builder.appKey.isEmpty()) ? null : builder.appKey;
        this.timeout = clampTimeout(builder.timeout);
        this.maxRetries = clampRetries(builder.maxRetries);
        this.retryInitialBackoff = clampBackoff(builder.retryInitialBackoff);
        this.clock = builder.clock != null ? builder.clock : Clock.systemUTC();
        this.nonceSupplier = builder.nonceSupplier != null ? builder.nonceSupplier : HmacSigner::newNonce;
        if (builder.transport != null) {
            this.transport = builder.transport;
        } else {
            HttpClient hc = builder.httpClient != null
                    ? builder.httpClient
                    : HttpClient.newBuilder()
                            .followRedirects(HttpClient.Redirect.NEVER)
                            .connectTimeout(this.timeout)
                            .build();
            this.transport = new HttpClientTransport(hc);
        }
    }

    /**
     * Creates a new builder for a BotGuard gateway endpoint and server secret pair.
     */
    public static Builder builder(String endpoint, String secretId, String secretKey) {
        return new Builder(endpoint, secretId, secretKey);
    }

    /**
     * Validates that {@code subject} is non-null UTF-8 of length {@code 1..512} bytes (without
     * trimming whitespace) and returns its 64-character lowercase hexadecimal SHA-256 digest.
     *
     * @throws BotGuardCallerException with code {@code "INVALID_REQUEST"} if {@code subject} is
     *     {@code null}, empty, malformed UTF-16, or exceeds 512 UTF-8 bytes
     */
    public static String hashIntent(String subject) {
        return hashIntentWithRequestId(subject, null);
    }

    private static String hashIntentWithRequestId(String subject, String requestId) {
        if (subject == null || subject.isEmpty()) {
            throw new BotGuardCallerException(
                    "INVALID_REQUEST",
                    0,
                    requestId,
                    "intent subject must be 1..512 UTF-8 bytes (got empty/null)");
        }
        byte[] utf8 = encodeStrictUtf8(subject, requestId);
        if (utf8.length < 1 || utf8.length > MAX_INTENT_SUBJECT_BYTES) {
            throw new BotGuardCallerException(
                    "INVALID_REQUEST",
                    0,
                    requestId,
                    "intent subject must be 1..512 UTF-8 bytes (got " + utf8.length + " bytes)");
        }
        return HmacSigner.sha256Hex(utf8);
    }

    private static byte[] encodeStrictUtf8(String text, String requestId) {
        CharsetEncoder encoder = StandardCharsets.UTF_8
                .newEncoder()
                .onMalformedInput(CodingErrorAction.REPORT)
                .onUnmappableCharacter(CodingErrorAction.REPORT);
        try {
            ByteBuffer buf = encoder.encode(CharBuffer.wrap(text));
            byte[] out = new byte[buf.remaining()];
            buf.get(out);
            return out;
        } catch (CharacterCodingException e) {
            throw new BotGuardCallerException(
                    "INVALID_REQUEST",
                    0,
                    requestId,
                    "intent subject contains invalid UTF-16 surrogate sequence",
                    e);
        }
    }

    /**
     * Returns the default {@code app_key} configured on this client, or {@code null} if unset.
     */
    public String appKey() {
        return appKey;
    }

    /**
     * Returns the resolved {@code /v1/verify} endpoint URL.
     */
    public String verifyUrl() {
        return verifyUri.toString();
    }

    /**
     * Verifies {@code token} for fixed server-side {@code action} using the client's configured
     * default {@code appKey} and a freshly generated {@code request_id}.
     */
    public VerifyResult verifyToken(String token, String action) {
        if (appKey == null || appKey.isEmpty()) {
            throw new BotGuardCallerException(
                    "NOT_CONFIGURED",
                    0,
                    null,
                    "verifyToken requires appKey to be configured on BotGuardClient.builder");
        }
        return verify(VerifyRequest.builder(token, action).appKey(appKey).build());
    }

    /**
     * Verifies a {@link VerifyRequest} against {@code POST /v1/verify}.
     */
    public VerifyResult verify(VerifyRequest request) {
        if (request == null) {
            throw new BotGuardCallerException(
                    "INVALID_REQUEST", 0, null, "VerifyRequest must not be null");
        }

        String rawRid = request.requestId();
        boolean validRid = rawRid != null && REQUEST_ID_PATTERN.matcher(rawRid).matches();
        String echoRid = validRid ? rawRid : null;

        String resolvedAppKey = request.isAppKeyConfigured() ? request.appKey() : this.appKey;
        if (resolvedAppKey == null || !APP_KEY_PATTERN.matcher(resolvedAppKey).matches()) {
            throw new BotGuardCallerException(
                    "INVALID_REQUEST",
                    0,
                    echoRid,
                    "Invalid app_key: expected ^[A-Za-z0-9_-]{8,64}$");
        }
        if (request.action() == null || !ACTION_PATTERN.matcher(request.action()).matches()) {
            throw new BotGuardCallerException(
                    "INVALID_REQUEST",
                    0,
                    echoRid,
                    "Invalid action: expected ^[a-z0-9_]{1,32}$");
        }
        if (!validRid) {
            throw new BotGuardCallerException(
                    "INVALID_REQUEST",
                    0,
                    null,
                    "Invalid request_id: expected ^[A-Za-z0-9_-]{1,64}$");
        }

        String clientIp = request.clientIp();
        if (clientIp != null && !clientIp.isEmpty() && !IpValidator.isValidLiteral(clientIp)) {
            throw new BotGuardCallerException(
                    "INVALID_REQUEST",
                    0,
                    rawRid,
                    "Invalid client_ip: expected bare IPv4 or IPv6 literal without port, brackets, CIDR, or zone");
        }

        String rawIntent = request.intent();
        String rawIntentHash = request.intentHash();
        boolean hasIntent = rawIntent != null && !rawIntent.isEmpty();
        boolean hasIntentHash = rawIntentHash != null && !rawIntentHash.isEmpty();
        if (hasIntent && hasIntentHash) {
            throw new BotGuardCallerException(
                    "INVALID_REQUEST",
                    0,
                    rawRid,
                    "VerifyRequest cannot specify both intent and intentHash");
        }

        String resolvedIntentHash = null;
        if (hasIntent) {
            resolvedIntentHash = hashIntentWithRequestId(rawIntent, rawRid);
        } else if (hasIntentHash) {
            if (!INTENT_HASH_PATTERN.matcher(rawIntentHash).matches()) {
                throw new BotGuardCallerException(
                        "INVALID_REQUEST",
                        0,
                        rawRid,
                        "Invalid intentHash: expected ^[0-9a-f]{64}$");
            }
            resolvedIntentHash = rawIntentHash;
        }

        String token = request.token();
        if (token == null || !TOKEN_PATTERN.matcher(token).matches()) {
            return VerifyResult.rejected(Reasons.TOKEN_INVALID, rawRid);
        }

        Map<String, Object> payload = new LinkedHashMap<>(6);
        payload.put("app_key", resolvedAppKey);
        payload.put("token", token);
        payload.put("action", request.action());
        payload.put("request_id", rawRid);
        if (clientIp != null && !clientIp.isEmpty()) {
            payload.put("client_ip", clientIp);
        }
        if (resolvedIntentHash != null) {
            payload.put("intent_hash", resolvedIntentHash);
        }
        byte[] bodyBytes = Json.stringify(payload).getBytes(StandardCharsets.UTF_8);

        for (int attempt = 0; ; attempt++) {
            try {
                return attemptVerify(resolvedAppKey, request.action(), rawRid, bodyBytes);
            } catch (BotGuardUnavailableException ex) {
                boolean retryable = !ex.isProtocol() && ex.httpStatus() != 429;
                if (!retryable || attempt >= maxRetries) {
                    throw ex;
                }
                sleepBackoff(attempt, rawRid);
            }
        }
    }

    /**
     * Pre-signs an offline {@code bgi1} business intent ticket using the default 300-second TTL and
     * this client's {@link Clock}.
     */
    public String signIntent(String action, String subject) {
        return signIntent(action, subject, DEFAULT_INTENT_TTL);
    }

    /**
     * Pre-signs an offline {@code bgi1} business intent ticket using {@code ttl} and this client's
     * {@link Clock}.
     */
    public String signIntent(String action, String subject, Duration ttl) {
        return signIntentAt(action, subject, ttl, clock.instant());
    }

    /**
     * Pre-signs an offline {@code bgi1} business intent ticket at an explicit {@link Instant}
     * {@code now}.
     *
     * @return {@code "bgi1." + secretId + "." + exp + "." + intentHash + "." + mac}
     * @throws BotGuardCallerException with code {@code "INVALID_REQUEST"} if {@code appKey},
     *     {@code secretId}, {@code action}, {@code ttl} ({@code 1..86400} seconds), {@code now}, or
     *     {@code subject} ({@code 1..512} UTF-8 bytes) is invalid
     */
    public String signIntentAt(String action, String subject, Duration ttl, Instant now) {
        if (appKey == null || !APP_KEY_PATTERN.matcher(appKey).matches()) {
            throw new BotGuardCallerException(
                    "INVALID_REQUEST",
                    0,
                    null,
                    "signIntent requires a valid appKey matching ^[A-Za-z0-9_-]{8,64}$");
        }
        if (!SECRET_ID_PATTERN.matcher(secretId).matches()) {
            throw new BotGuardCallerException(
                    "INVALID_REQUEST",
                    0,
                    null,
                    "signIntent requires secretId matching ^[A-Za-z0-9_-]{8,64}$");
        }
        if (action == null || !ACTION_PATTERN.matcher(action).matches()) {
            throw new BotGuardCallerException(
                    "INVALID_REQUEST",
                    0,
                    null,
                    "Invalid action: expected ^[a-z0-9_]{1,32}$");
        }
        if (ttl == null
                || ttl.isNegative()
                || ttl.isZero()
                || ttl.compareTo(Duration.ofSeconds(MIN_INTENT_TTL_SECONDS)) < 0
                || ttl.compareTo(Duration.ofSeconds(MAX_INTENT_TTL_SECONDS)) > 0) {
            throw new BotGuardCallerException(
                    "INVALID_REQUEST",
                    0,
                    null,
                    "Invalid ttl: expected 1 <= ttl.toSeconds() <= 86400");
        }
        long ttlSeconds = ttl.toSeconds();
        if (ttlSeconds < MIN_INTENT_TTL_SECONDS || ttlSeconds > MAX_INTENT_TTL_SECONDS) {
            throw new BotGuardCallerException(
                    "INVALID_REQUEST",
                    0,
                    null,
                    "Invalid ttl: expected 1 <= ttl.toSeconds() <= 86400");
        }
        if (now == null) {
            throw new BotGuardCallerException(
                    "INVALID_REQUEST", 0, null, "now must not be null");
        }

        String intentHash = hashIntent(subject);
        long exp;
        try {
            exp = Math.addExact(now.getEpochSecond(), ttlSeconds);
        } catch (ArithmeticException overflow) {
            throw new BotGuardCallerException(
                    "INVALID_REQUEST", 0, null, "exp timestamp overflow", overflow);
        }
        if (exp <= 0) {
            throw new BotGuardCallerException(
                    "INVALID_REQUEST", 0, null, "exp timestamp must be positive");
        }

        String canonical = HmacSigner.intentCanonical(appKey, action, exp, intentHash);
        String mac = HmacSigner.hmacSha256Hex(secretKeyBytes, canonical);
        return "bgi1." + secretId + "." + exp + "." + intentHash + "." + mac;
    }

    @Override
    public String toString() {
        return "BotGuardClient{url=" + verifyUri
                + ", secretId=" + secretId
                + ", secretKey=[REDACTED]"
                + ", appKey=" + appKey
                + '}';
    }

    private VerifyResult attemptVerify(
            String expectedAppKey, String expectedAction, String requestId, byte[] bodyBytes) {
        long timestamp = clock.instant().getEpochSecond();
        String nonce = nonceSupplier.get();
        if (nonce == null || nonce.isEmpty() || nonce.indexOf('\n') >= 0 || nonce.indexOf('\r') >= 0) {
            throw new BotGuardCallerException(
                    "INVALID_REQUEST", 0, requestId, "nonceSupplier returned empty or invalid nonce");
        }

        String canonical = HmacSigner.canonical(
                "POST", HmacSigner.VERIFY_PATH, timestamp, nonce, bodyBytes);
        String signature = HmacSigner.hmacSha256Hex(secretKeyBytes, canonical);

        Map<String, String> headers = new LinkedHashMap<>(6);
        headers.put("Content-Type", "application/json");
        headers.put(HmacSigner.HEADER_SECRET_ID, secretId);
        headers.put(HmacSigner.HEADER_TIMESTAMP, Long.toString(timestamp));
        headers.put(HmacSigner.HEADER_NONCE, nonce);
        headers.put(HmacSigner.HEADER_SIGNATURE, signature);

        TransportRequest transportReq = new TransportRequest(
                verifyUri, "POST", headers, bodyBytes, timeout);
        final TransportResponse resp;
        try {
            resp = transport.send(transportReq);
        } catch (InterruptedException ie) {
            Thread.currentThread().interrupt();
            throw new BotGuardUnavailableException(
                    null,
                    0,
                    null,
                    requestId,
                    false,
                    "BotGuard request interrupted: " + ie.getMessage(),
                    ie);
        } catch (IOException | RuntimeException err) {
            if (err instanceof BotGuardException bgErr) {
                throw bgErr;
            }
            throw new BotGuardUnavailableException(
                    null,
                    0,
                    null,
                    requestId,
                    false,
                    "BotGuard network error: " + err.getMessage(),
                    err);
        }

        if (resp == null) {
            throw new BotGuardUnavailableException(
                    null, 0, null, requestId, false, "Transport returned null response", null);
        }

        int status = resp.statusCode();
        byte[] rawBody = resp.body();
        if (resp.isTruncated() || rawBody.length > MAX_RESPONSE_BYTES) {
            throw new BotGuardUnavailableException(
                    null,
                    status,
                    null,
                    requestId,
                    true,
                    "BotGuard response exceeded maximum size limit (HTTP " + status + ")",
                    null);
        }

        Map<String, Object> parsed = null;
        try {
            String text = new String(rawBody, StandardCharsets.UTF_8);
            Object obj = Json.parse(text);
            if (obj instanceof Map<?, ?> rawMap) {
                parsed = Json.asStringMap(rawMap);
            }
        } catch (Json.JsonException ignored) {
            parsed = null;
        }

        String code = null;
        String message = "HTTP " + status;
        if (parsed != null) {
            if (parsed.get("code") instanceof String c && !c.isEmpty()) {
                code = c;
            }
            if (parsed.get("message") instanceof String m) {
                message = m;
            }
        }

        if (status == 200) {
            return parseOk(expectedAppKey, expectedAction, requestId, parsed);
        }
        if (status == 429 || (status >= 500 && status <= 599)) {
            Long retryAfter = parseRetryAfter(
                    resp.firstHeader("Retry-After").orElse(null),
                    clock.instant().getEpochSecond());
            throw new BotGuardUnavailableException(
                    code, status, retryAfter, requestId, false, message, null);
        }
        if (status >= 300 && status <= 499) {
            String callerMsg = code == null
                    ? "BotGuard returned HTTP " + status + "; check endpoint and gateway configuration"
                    : message;
            throw new BotGuardCallerException(code, status, requestId, callerMsg);
        }
        throw new BotGuardUnavailableException(
                code,
                status,
                null,
                requestId,
                true,
                "BotGuard returned unexpected HTTP status " + status,
                null);
    }

    private static VerifyResult parseOk(
            String expectedAppKey,
            String expectedAction,
            String requestId,
            Map<String, Object> envelope) {
        if (envelope == null || !"OK".equals(envelope.get("code"))) {
            throw protocolError(requestId, "BotGuard 200 response envelope missing code=\"OK\"");
        }
        if (!(envelope.get("data") instanceof Map<?, ?> rawData)) {
            throw protocolError(requestId, "BotGuard 200 response missing data object");
        }
        Map<String, Object> data = Json.asStringMap(rawData);
        if (!(data.get("success") instanceof Boolean success)) {
            throw protocolError(requestId, "BotGuard 200 response missing boolean data.success");
        }

        if (!success.booleanValue()) {
            if (!(data.get("reason") instanceof String reason) || reason.isEmpty()) {
                throw protocolError(requestId, "BotGuard rejection missing non-empty data.reason");
            }
            return VerifyResult.rejected(reason, requestId);
        }

        Object appKeyVal = data.get("app_key");
        Object actionVal = data.get("action");
        Object verifiedAtVal = data.get("verified_at");
        if (!expectedAppKey.equals(appKeyVal)
                || !expectedAction.equals(actionVal)
                || !(verifiedAtVal instanceof Long verifiedAt)) {
            throw protocolError(
                    requestId,
                    "BotGuard pass response did not match requested app_key/action or lacked integer verified_at");
        }

        String challengeKind = data.get("challenge_kind") instanceof String ck ? ck : null;
        String riskLevel = data.get("risk_level") instanceof String rl ? rl : null;
        String origin = data.get("origin") instanceof String orig ? orig : null;

        List<String> riskReasons = new ArrayList<>();
        if (data.get("risk_reasons") instanceof List<?> rawList) {
            for (Object item : rawList) {
                if (item instanceof String s) {
                    riskReasons.add(s);
                }
            }
        }

        return VerifyResult.passed(
                expectedAppKey,
                expectedAction,
                verifiedAt.longValue(),
                challengeKind,
                riskLevel,
                riskReasons,
                origin,
                requestId);
    }

    private static BotGuardUnavailableException protocolError(String requestId, String message) {
        return new BotGuardUnavailableException(null, 200, null, requestId, true, message, null);
    }

    private void sleepBackoff(int attempt, String requestId) {
        if (retryInitialBackoff.isZero()) {
            return;
        }
        long millis;
        try {
            millis = Math.multiplyExact(retryInitialBackoff.toMillis(), 1L << attempt);
        } catch (ArithmeticException overflow) {
            millis = 5_000L;
        }
        if (millis <= 0L) {
            return;
        }
        try {
            Thread.sleep(millis);
        } catch (InterruptedException ie) {
            Thread.currentThread().interrupt();
            throw new BotGuardUnavailableException(
                    null,
                    0,
                    null,
                    requestId,
                    false,
                    "BotGuard retry backoff interrupted",
                    ie);
        }
    }

    static Long parseRetryAfter(String headerValue, long nowEpochSeconds) {
        if (headerValue == null) {
            return null;
        }
        String cleaned = headerValue.trim().replaceAll("\\s+", " ");
        if (cleaned.isEmpty()) {
            return null;
        }
        if (DIGITS_PATTERN.matcher(cleaned).matches()) {
            try {
                return Long.valueOf(cleaned);
            } catch (NumberFormatException overflow) {
                return null;
            }
        }
        for (DateTimeFormatter fmt : List.of(
                DateTimeFormatter.RFC_1123_DATE_TIME, RFC_850_DATE, ASCTIME_DATE)) {
            try {
                long targetEpoch = ZonedDateTime.parse(cleaned, fmt).toInstant().getEpochSecond();
                return Long.valueOf(Math.max(0L, targetEpoch - nowEpochSeconds));
            } catch (DateTimeParseException ignored) {
                // try next HTTP-date format
            }
        }
        return null;
    }

    private static Duration clampTimeout(Duration timeout) {
        if (timeout == null || timeout.isZero() || timeout.isNegative()) {
            return DEFAULT_TIMEOUT;
        }
        return timeout.compareTo(MIN_TIMEOUT) < 0 ? MIN_TIMEOUT : timeout;
    }

    private static int clampRetries(int retries) {
        if (retries < 0) {
            return 0;
        }
        return Math.min(MAX_RETRIES_LIMIT, retries);
    }

    private static Duration clampBackoff(Duration backoff) {
        if (backoff == null) {
            return DEFAULT_RETRY_INITIAL_BACKOFF;
        }
        if (backoff.isNegative()) {
            return Duration.ZERO;
        }
        return backoff;
    }

    private static URI buildVerifyUri(String endpoint) {
        if (endpoint == null || (!endpoint.startsWith("https://") && !endpoint.startsWith("http://"))) {
            throw new IllegalArgumentException(
                    "endpoint must start with http:// or https:// (got: " + endpoint + ")");
        }
        String base = endpoint;
        while (base.endsWith("/")) {
            base = base.substring(0, base.length() - 1);
        }
        final URI uri;
        try {
            uri = new URI(base + HmacSigner.VERIFY_PATH);
        } catch (URISyntaxException e) {
            throw new IllegalArgumentException("Invalid endpoint URI: " + endpoint, e);
        }
        if (uri.getHost() == null || uri.getHost().isEmpty()) {
            throw new IllegalArgumentException("Invalid endpoint host: " + endpoint);
        }
        return uri;
    }

    private static final class HttpClientTransport implements Transport {
        private final HttpClient httpClient;

        HttpClientTransport(HttpClient httpClient) {
            this.httpClient = Objects.requireNonNull(httpClient, "httpClient");
        }

        @Override
        public TransportResponse send(TransportRequest request)
                throws IOException, InterruptedException {
            HttpRequest.Builder reqBuilder = HttpRequest.newBuilder()
                    .uri(request.uri())
                    .timeout(request.timeout())
                    .method(
                            request.method(),
                            HttpRequest.BodyPublishers.ofByteArray(request.body()));
            for (Map.Entry<String, String> entry : request.headers().entrySet()) {
                reqBuilder.header(entry.getKey(), entry.getValue());
            }

            HttpResponse<InputStream> response = httpClient.send(
                    reqBuilder.build(), HttpResponse.BodyHandlers.ofInputStream());

            byte[] body;
            boolean truncated = false;
            try (InputStream in = response.body()) {
                ByteArrayOutputStream out = new ByteArrayOutputStream(512);
                byte[] buf = new byte[4096];
                int total = 0;
                int n;
                while ((n = in.read(buf)) != -1) {
                    total += n;
                    if (total > MAX_RESPONSE_BYTES) {
                        truncated = true;
                        break;
                    }
                    out.write(buf, 0, n);
                }
                body = truncated ? new byte[0] : out.toByteArray();
            }

            return new TransportResponse(
                    response.statusCode(), response.headers().map(), body, truncated);
        }
    }

    /**
     * Builder for {@link BotGuardClient}.
     */
    public static final class Builder {
        private final URI verifyUri;
        private final String secretId;
        private final byte[] secretKeyBytes;
        private String appKey;
        private Duration timeout = DEFAULT_TIMEOUT;
        private int maxRetries = DEFAULT_MAX_RETRIES;
        private Duration retryInitialBackoff = DEFAULT_RETRY_INITIAL_BACKOFF;
        private HttpClient httpClient;
        private Clock clock = Clock.systemUTC();
        private Supplier<String> nonceSupplier = HmacSigner::newNonce;
        private Transport transport;

        private Builder(String endpoint, String secretId, String secretKey) {
            if (secretId == null || secretId.isEmpty() || secretKey == null || secretKey.isEmpty()) {
                throw new IllegalArgumentException("secretId and secretKey must not be null or empty");
            }
            this.verifyUri = buildVerifyUri(endpoint);
            this.secretId = secretId;
            this.secretKeyBytes = secretKey.getBytes(StandardCharsets.UTF_8);
        }

        public Builder appKey(String appKey) {
            this.appKey = appKey;
            return this;
        }

        public Builder timeout(Duration timeout) {
            this.timeout = timeout;
            return this;
        }

        /**
         * Sets maximum automatic retry count on network/timeout or {@code 5xx} errors (default
         * {@code 1}, bounded to {@code 0..3}). {@code 4xx} and {@code 429} are never retried.
         */
        public Builder maxRetries(int maxRetries) {
            this.maxRetries = maxRetries;
            return this;
        }

        public Builder retryInitialBackoff(Duration retryInitialBackoff) {
            this.retryInitialBackoff = retryInitialBackoff;
            return this;
        }

        public Builder httpClient(HttpClient httpClient) {
            this.httpClient = httpClient;
            return this;
        }

        public Builder clock(Clock clock) {
            this.clock = clock;
            return this;
        }

        public Builder nonceSupplier(Supplier<String> nonceSupplier) {
            this.nonceSupplier = nonceSupplier;
            return this;
        }

        public Builder transport(Transport transport) {
            this.transport = transport;
            return this;
        }

        public BotGuardClient build() {
            return new BotGuardClient(this);
        }
    }
}
