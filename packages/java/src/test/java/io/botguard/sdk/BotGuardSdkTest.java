package io.botguard.sdk;

import com.sun.net.httpserver.HttpExchange;
import com.sun.net.httpserver.HttpServer;
import io.botguard.sdk.internal.HmacSigner;
import io.botguard.sdk.internal.IpValidator;
import io.botguard.sdk.internal.Json;
import io.botguard.sdk.internal.OriginMatcher;
import java.io.IOException;
import java.io.OutputStream;
import java.lang.reflect.InvocationTargetException;
import java.lang.reflect.Method;
import java.lang.reflect.Modifier;
import java.math.BigInteger;
import java.net.InetSocketAddress;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.time.Clock;
import java.time.Duration;
import java.time.Instant;
import java.time.ZoneOffset;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.Comparator;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.concurrent.atomic.AtomicBoolean;
import java.util.concurrent.atomic.AtomicInteger;
import java.util.concurrent.atomic.AtomicLong;
import java.util.concurrent.atomic.AtomicReference;

/**
 * Zero-dependency cross-language fixture and unit test suite for {@code io.botguard:botguard-sdk}.
 *
 * <p>Compatible with both standalone execution ({@code java -ea io.botguard.sdk.BotGuardSdkTest})
 * and Maven Surefire's built-in POJO test runner ({@code public void test*()}).
 */
public final class BotGuardSdkTest {

    private static final String TEST_SECRET_ID = "key_fixture_1";
    private static final String TEST_SECRET_KEY = "s3cret-fixture-key-for-outcomes-test";
    private static final String TEST_APP_KEY = "app_fixture1";

    public BotGuardSdkTest() {
    }

    public static void main(String[] args) throws Exception {
        BotGuardSdkTest instance = new BotGuardSdkTest();
        List<Method> testMethods = new ArrayList<>();
        for (Method m : BotGuardSdkTest.class.getDeclaredMethods()) {
            if (Modifier.isPublic(m.getModifiers())
                    && !Modifier.isStatic(m.getModifiers())
                    && m.getParameterCount() == 0
                    && m.getName().startsWith("test")) {
                testMethods.add(m);
            }
        }
        testMethods.sort(Comparator.comparing(Method::getName));
        if (testMethods.isEmpty()) {
            throw new AssertionError("No test methods discovered on BotGuardSdkTest");
        }

        int passed = 0;
        for (Method m : testMethods) {
            try {
                m.invoke(instance);
                passed++;
                System.out.println("  PASS " + m.getName());
            } catch (InvocationTargetException ite) {
                Throwable cause = ite.getCause() != null ? ite.getCause() : ite;
                System.err.println("  FAIL " + m.getName() + ": " + cause);
                if (cause instanceof Exception ex) {
                    throw ex;
                }
                if (cause instanceof Error err) {
                    throw err;
                }
                throw new RuntimeException(cause);
            }
        }
        System.out.println("OK (" + passed + " Java SDK test groups passed)");
    }

    public void testHmacSignatureFixtures() throws Exception {
        Path fixture = resolveFixturesDir().resolve("hmac-signature-v1.json");
        String content = Files.readString(fixture, StandardCharsets.UTF_8);
        Object parsed = Json.parse(content);
        assertTrue(parsed instanceof List<?>, "hmac-signature-v1.json root must be array");
        List<?> cases = (List<?>) parsed;
        assertTrue(cases.size() >= 2, "expected at least 2 signature fixtures");

        for (Object item : cases) {
            Map<String, Object> fx = asMap(item);
            String name = asString(fx.get("name"));
            String secretKey = asString(fx.get("secret_key"));
            String method = asString(fx.get("method"));
            String path = asString(fx.get("path"));
            long timestamp = asLong(fx.get("timestamp"));
            String nonce = asString(fx.get("nonce"));
            String body = asString(fx.get("body"));
            String expectedCanonical = asString(fx.get("canonical"));
            String expectedSignature = asString(fx.get("signature"));

            byte[] bodyBytes = body.getBytes(StandardCharsets.UTF_8);
            byte[] keyBytes = secretKey.getBytes(StandardCharsets.UTF_8);

            String gotCanonical = HmacSigner.canonical(method, path, timestamp, nonce, bodyBytes);
            assertEquals(expectedCanonical, gotCanonical, name + ": canonical mismatch");

            String gotSig = HmacSigner.hmacSha256Hex(keyBytes, gotCanonical);
            assertEquals(expectedSignature, gotSig, name + ": signature mismatch");

            assertTrue(
                    HmacSigner.verifySignature(keyBytes, gotCanonical, expectedSignature),
                    name + ": verifySignature failed");
            assertFalse(
                    HmacSigner.verifySignature(
                            keyBytes, gotCanonical, expectedSignature.toUpperCase()),
                    name + ": uppercase hex must be rejected");
            assertFalse(
                    HmacSigner.verifySignature(keyBytes, gotCanonical, "0".repeat(64)),
                    name + ": zeroed signature must fail");
            assertFalse(
                    HmacSigner.verifySignature(keyBytes, gotCanonical, "short"),
                    name + ": short signature must fail");
            assertFalse(
                    HmacSigner.verifySignature(
                            "wrong-key".getBytes(StandardCharsets.UTF_8),
                            gotCanonical,
                            expectedSignature),
                    name + ": wrong key must fail");
        }

        String generatedNonce = HmacSigner.newNonce();
        assertTrue(
                generatedNonce.matches("^[A-Za-z0-9_-]{32}$"),
                "unexpected CSPRNG nonce format: " + generatedNonce);
    }

    public void testVerifyOutcomesFixturesOfflineAndLiveHttp() throws Exception {
        Path fixture = resolveFixturesDir().resolve("verify-outcomes-v1.json");
        Map<String, Object> suite = Json.parseObject(Files.readString(fixture, StandardCharsets.UTF_8));
        assertEquals("v1", suite.get("version"), "verify-outcomes-v1 version");
        assertTrue(suite.get("cases") instanceof List<?>, "cases must be list");
        List<?> cases = (List<?>) suite.get("cases");
        assertTrue(cases.size() >= 36, "expected >= 36 verify outcome cases, got " + cases.size());

        Map<String, Object> reqSpec = asMap(suite.get("request"));
        VerifyRequest verifyReq = VerifyRequest.builder(
                        asString(reqSpec.get("token")),
                        asString(reqSpec.get("action")))
                .appKey(asString(reqSpec.get("app_key")))
                .requestId(asString(reqSpec.get("request_id")))
                .build();

        // 1. Run every fixture case against offline functional Transport
        for (Object rawCase : cases) {
            Map<String, Object> tc = asMap(rawCase);
            String caseName = asString(tc.get("name"));
            Map<String, Object> respSpec = asMap(tc.get("response"));
            Map<String, Object> exp = asMap(tc.get("expect"));

            int respStatus = (int) asLong(respSpec.get("status"));
            Map<String, String> respHeaders = asStringValueMap(respSpec.get("headers"));
            String respBody = respSpec.get("body") instanceof String s ? s : "";

            AtomicInteger calls = new AtomicInteger();
            Transport mockTransport = req -> {
                calls.incrementAndGet();
                assertSignedVerifyRequest(req, TEST_SECRET_ID, TEST_SECRET_KEY);
                return TransportResponse.of(respStatus, respHeaders, respBody);
            };

            String outcome = asString(exp.get("outcome"));
            boolean nonRetryable = "caller_error".equals(outcome)
                    || ("unknown".equals(outcome)
                            && (Boolean.TRUE.equals(exp.get("protocol")) || respStatus == 429));

            BotGuardClient client = BotGuardClient.builder(
                            "https://botguard.example.com/",
                            TEST_SECRET_ID,
                            TEST_SECRET_KEY)
                    .appKey(verifyReq.appKey())
                    .maxRetries(nonRetryable ? 2 : 0)
                    .retryInitialBackoff(Duration.ZERO)
                    .transport(mockTransport)
                    .build();

            assertVerifyCaseOutcome("offline[" + caseName + "]", client, verifyReq, exp);
            assertEquals(Integer.valueOf(1), Integer.valueOf(calls.get()), caseName + ": call count");
        }

        // 2. Run the full fixture suite over real java.net.http.HttpClient against local HttpServer
        //    (including 302 redirect-trap verification!)
        AtomicInteger serverStatus = new AtomicInteger(200);
        AtomicReference<Map<String, String>> serverHeaders = new AtomicReference<>(Map.of());
        AtomicReference<byte[]> serverBody = new AtomicReference<>(new byte[0]);
        AtomicInteger serverCalls = new AtomicInteger();
        AtomicBoolean redirectFollowed = new AtomicBoolean(false);

        HttpServer server = HttpServer.create(new InetSocketAddress("127.0.0.1", 0), 0);
        server.setExecutor(null);
        server.createContext("/redirect-trap", exchange -> {
            redirectFollowed.set(true);
            byte[] trap = "{\"trap\":true}".getBytes(StandardCharsets.UTF_8);
            exchange.sendResponseHeaders(200, trap.length);
            try (OutputStream os = exchange.getResponseBody()) {
                os.write(trap);
            }
        });
        server.createContext("/v1/verify", (HttpExchange exchange) -> {
            byte[] raw = exchange.getRequestBody().readAllBytes();
            String sid = exchange.getRequestHeaders().getFirst(HmacSigner.HEADER_SECRET_ID);
            String tsStr = exchange.getRequestHeaders().getFirst(HmacSigner.HEADER_TIMESTAMP);
            String nonce = exchange.getRequestHeaders().getFirst(HmacSigner.HEADER_NONCE);
            String sig = exchange.getRequestHeaders().getFirst(HmacSigner.HEADER_SIGNATURE);

            long ts = tsStr != null ? Long.parseLong(tsStr) : -1L;
            String canonical = HmacSigner.canonical("POST", "/v1/verify", ts, nonce == null ? "" : nonce, raw);
            boolean signed = "POST".equals(exchange.getRequestMethod())
                    && TEST_SECRET_ID.equals(sid)
                    && HmacSigner.verifySignature(
                            TEST_SECRET_KEY.getBytes(StandardCharsets.UTF_8), canonical, sig);

            serverCalls.incrementAndGet();
            if (!signed) {
                byte[] unauthorized = "{\"code\":\"UNAUTHORIZED\",\"message\":\"bad signature\"}"
                        .getBytes(StandardCharsets.UTF_8);
                exchange.getResponseHeaders().set("Content-Type", "application/json");
                exchange.sendResponseHeaders(401, unauthorized.length);
                try (OutputStream os = exchange.getResponseBody()) {
                    os.write(unauthorized);
                }
                return;
            }

            for (Map.Entry<String, String> h : serverHeaders.get().entrySet()) {
                exchange.getResponseHeaders().set(h.getKey(), h.getValue());
            }
            byte[] out = serverBody.get();
            int st = serverStatus.get();
            exchange.sendResponseHeaders(st, out.length == 0 ? -1 : out.length);
            if (out.length > 0) {
                try (OutputStream os = exchange.getResponseBody()) {
                    os.write(out);
                }
            } else {
                exchange.getResponseBody().close();
            }
        });
        server.start();
        try {
            String endpoint = "http://127.0.0.1:" + server.getAddress().getPort();
            for (Object rawCase : cases) {
                Map<String, Object> tc = asMap(rawCase);
                String caseName = asString(tc.get("name"));
                Map<String, Object> respSpec = asMap(tc.get("response"));
                Map<String, Object> exp = asMap(tc.get("expect"));

                int respStatus = (int) asLong(respSpec.get("status"));
                serverStatus.set(respStatus);
                serverHeaders.set(asStringValueMap(respSpec.get("headers")));
                String bodyStr = respSpec.get("body") instanceof String s ? s : "";
                serverBody.set(bodyStr.getBytes(StandardCharsets.UTF_8));
                serverCalls.set(0);
                redirectFollowed.set(false);

                String outcome = asString(exp.get("outcome"));
                boolean nonRetryable = "caller_error".equals(outcome)
                        || ("unknown".equals(outcome)
                                && (Boolean.TRUE.equals(exp.get("protocol")) || respStatus == 429));

                BotGuardClient liveClient = BotGuardClient.builder(
                                endpoint, TEST_SECRET_ID, TEST_SECRET_KEY)
                        .appKey(verifyReq.appKey())
                        .maxRetries(nonRetryable ? 2 : 0)
                        .retryInitialBackoff(Duration.ZERO)
                        .build();

                assertVerifyCaseOutcome("live[" + caseName + "]", liveClient, verifyReq, exp);
                assertEquals(
                        Integer.valueOf(1),
                        Integer.valueOf(serverCalls.get()),
                        "live " + caseName + ": call count");
                assertFalse(redirectFollowed.get(), "live " + caseName + ": must never follow redirect");
            }

            // Also verify oversized (> 64 KiB) HTTP response is aborted as a non-retryable protocol error
            serverStatus.set(200);
            serverHeaders.set(Map.of("Content-Type", "application/json"));
            serverBody.set(("{\"x\":\"" + "a".repeat(70 * 1024) + "\"}").getBytes(StandardCharsets.UTF_8));
            serverCalls.set(0);

            BotGuardClient oversizedClient = BotGuardClient.builder(
                            endpoint, TEST_SECRET_ID, TEST_SECRET_KEY)
                    .appKey(verifyReq.appKey())
                    .maxRetries(2)
                    .retryInitialBackoff(Duration.ZERO)
                    .build();
            BotGuardUnavailableException oversizedEx = assertThrows(
                    BotGuardUnavailableException.class,
                    () -> oversizedClient.verify(verifyReq),
                    "oversized response must throw BotGuardUnavailableException");
            assertTrue(oversizedEx.isProtocol(), "oversized response must mark isProtocol=true");
            assertEquals(Integer.valueOf(200), Integer.valueOf(oversizedEx.httpStatus()), "oversized status");
            assertEquals(
                    Integer.valueOf(1),
                    Integer.valueOf(serverCalls.get()),
                    "oversized protocol error must not retry");
        } finally {
            server.stop(0);
        }
    }

    public void testIntentTicketFixturesAndBuiltins() throws Exception {
        // 1. Built-in bgi1 intent hashing, signing, and /v1/verify intent binding tests
        String asciiHash = BotGuardClient.hashIntent("user:alice@example.com");
        assertEquals(64, asciiHash.length(), "hashIntent length");
        assertTrue(asciiHash.matches("^[0-9a-f]{64}$"), "hashIntent lowercase hex");
        assertEquals(
                HmacSigner.sha256Hex("user:alice@example.com".getBytes(StandardCharsets.UTF_8)),
                asciiHash,
                "ASCII hashIntent SHA-256");

        // Whitespace must NOT be trimmed
        String untrimmedHash = BotGuardClient.hashIntent("  user:alice@example.com  ");
        assertFalse(asciiHash.equals(untrimmedHash), "hashIntent must not trim whitespace");

        // Multi-byte UTF-8 subject & exact 512-byte UTF-8 boundary
        String utf8Subject = "订单:2026-手机-13800138000";
        String utf8Hash = BotGuardClient.hashIntent(utf8Subject);
        assertEquals(
                HmacSigner.sha256Hex(utf8Subject.getBytes(StandardCharsets.UTF_8)),
                utf8Hash,
                "UTF-8 hashIntent");

        String exact512Ascii = "x".repeat(512);
        assertEquals(64, BotGuardClient.hashIntent(exact512Ascii).length(), "512-byte ASCII valid");

        // 170 * 3-byte CJK + 2 ASCII = 512 UTF-8 bytes (valid); 171 * 3-byte CJK = 513 UTF-8 bytes (invalid)
        String exact512Utf8 = "中".repeat(170) + "ab";
        assertEquals(512, exact512Utf8.getBytes(StandardCharsets.UTF_8).length, "512 UTF-8 byte setup");
        assertEquals(64, BotGuardClient.hashIntent(exact512Utf8).length(), "512-byte CJK valid");

        for (String badSubject : Arrays.asList(null, "", "x".repeat(513), "中".repeat(171), "\uD800")) {
            BotGuardCallerException err = assertThrows(
                    BotGuardCallerException.class,
                    () -> BotGuardClient.hashIntent(badSubject),
                    "invalid subject should fail");
            assertEquals("INVALID_REQUEST", err.code(), "hashIntent invalid code");
            assertEquals(Integer.valueOf(0), Integer.valueOf(err.httpStatus()), "hashIntent local status 0");
        }

        // Built-in signIntent / signIntentAt verification
        Instant fixedNow = Instant.ofEpochSecond(1_790_000_000L);
        BotGuardClient intentClient = BotGuardClient.builder(
                        "https://botguard.example.com",
                        "sid_intent_1",
                        "s3cret-intent-key-中文")
                .appKey("app_demo1234")
                .clock(Clock.fixed(fixedNow, ZoneOffset.UTC))
                .transport(req -> TransportResponse.of(200, "{}"))
                .build();

        String defaultTicket = intentClient.signIntent("checkout", utf8Subject);
        String explicit300Ticket = intentClient.signIntent(
                "checkout", utf8Subject, Duration.ofSeconds(300));
        String atTicket = intentClient.signIntentAt(
                "checkout", utf8Subject, Duration.ofSeconds(300), fixedNow);
        assertEquals(atTicket, defaultTicket, "default 300s signIntent matches signIntentAt");
        assertEquals(atTicket, explicit300Ticket, "300s Duration signIntent matches signIntentAt");

        long expectedExp = 1_790_000_300L;
        String expectedCanonical = "BG1-INTENT-HMAC-SHA256\napp_demo1234\ncheckout\n"
                + expectedExp + "\n" + utf8Hash;
        String expectedMac = HmacSigner.hmacSha256Hex(
                "s3cret-intent-key-中文".getBytes(StandardCharsets.UTF_8), expectedCanonical);
        assertEquals(
                "bgi1.sid_intent_1." + expectedExp + "." + utf8Hash + "." + expectedMac,
                atTicket,
                "bgi1 wire format match");

        // Boundary TTLs: 1s and 86400s succeed; 0s, -1s, 500ms, 86401s, 86400s+1ns fail
        assertTrue(
                intentClient.signIntentAt("login", "u:1", Duration.ofSeconds(1), fixedNow)
                        .startsWith("bgi1.sid_intent_1.1790000001."),
                "1s TTL valid");
        assertTrue(
                intentClient.signIntentAt("login", "u:1", Duration.ofSeconds(86_400), fixedNow)
                        .startsWith("bgi1.sid_intent_1.1790086400."),
                "86400s TTL valid");

        for (Duration badTtl : Arrays.asList(
                null,
                Duration.ZERO,
                Duration.ofSeconds(-1),
                Duration.ofMillis(999),
                Duration.ofSeconds(86_401),
                Duration.ofSeconds(86_400, 1))) {
            BotGuardCallerException ex = assertThrows(
                    BotGuardCallerException.class,
                    () -> intentClient.signIntentAt("login", "u:1", badTtl, fixedNow),
                    "bad TTL must fail: " + badTtl);
            assertEquals("INVALID_REQUEST", ex.code(), "bad TTL code");
        }

        // Invalid action, missing appKey, invalid secretId, null Instant
        assertEquals(
                "INVALID_REQUEST",
                assertThrows(
                                BotGuardCallerException.class,
                                () -> intentClient.signIntent("Bad-Action", "u:1"),
                                "uppercase action must fail")
                        .code(),
                "invalid action code");
        assertEquals(
                "INVALID_REQUEST",
                assertThrows(
                                BotGuardCallerException.class,
                                () -> intentClient.signIntentAt("login", "u:1", Duration.ofSeconds(60), null),
                                "null Instant must fail")
                        .code(),
                "null Instant code");

        BotGuardClient noAppClient = BotGuardClient.builder(
                        "https://botguard.example.com", "sid_intent_1", "secret")
                .transport(req -> TransportResponse.of(200, "{}"))
                .build();
        assertEquals(
                "INVALID_REQUEST",
                assertThrows(
                                BotGuardCallerException.class,
                                () -> noAppClient.signIntent("login", "u:1"),
                                "missing appKey must fail")
                        .code(),
                "missing appKey code");

        BotGuardClient shortSidClient = BotGuardClient.builder(
                        "https://botguard.example.com", "short", "secret")
                .appKey("app_demo1234")
                .transport(req -> TransportResponse.of(200, "{}"))
                .build();
        assertEquals(
                "INVALID_REQUEST",
                assertThrows(
                                BotGuardCallerException.class,
                                () -> shortSidClient.signIntent("login", "u:1"),
                                "short secretId must fail")
                        .code(),
                "short secretId code");

        // Built-in /v1/verify intent & intentHash serialization, omission, validation, and INTENT_MISMATCH
        AtomicReference<String> lastVerifyBody = new AtomicReference<>();
        BotGuardClient verifyClient = BotGuardClient.builder(
                        "https://botguard.example.com", TEST_SECRET_ID, TEST_SECRET_KEY)
                .appKey(TEST_APP_KEY)
                .maxRetries(0)
                .transport(req -> {
                    assertSignedVerifyRequest(req, TEST_SECRET_ID, TEST_SECRET_KEY);
                    lastVerifyBody.set(req.bodyUtf8());
                    Map<String, Object> bodyMap = Json.parseObject(req.bodyUtf8());
                    if (utf8Hash.equals(bodyMap.get("intent_hash"))) {
                        return TransportResponse.of(
                                200,
                                "{\"code\":\"OK\",\"data\":{\"success\":true,\"app_key\":\""
                                        + TEST_APP_KEY
                                        + "\",\"action\":\"checkout\",\"verified_at\":1790000050},\"request_id\":\"gw_ok\"}");
                    }
                    return TransportResponse.of(
                            200,
                            "{\"code\":\"OK\",\"data\":{\"success\":false,\"reason\":\"INTENT_MISMATCH\"},\"request_id\":\"gw_im\"}");
                })
                .build();

        // Raw intent hashed locally; raw PII never appears in outgoing JSON body
        VerifyResult intentPass = verifyClient.verify(
                VerifyRequest.builder("bgt1.app.tok1", "checkout")
                        .requestId("req_intent_1")
                        .intent(utf8Subject)
                        .build());
        assertTrue(intentPass.isPassed(), "verify with matching raw intent passes");
        assertTrue(
                lastVerifyBody.get().contains("\"intent_hash\":\"" + utf8Hash + "\""),
                "intent_hash must be sent");
        assertFalse(
                lastVerifyBody.get().contains("13800138000"),
                "raw PII subject must never be transmitted");

        // Pre-hashed intentHash accepted and INTENT_MISMATCH handled cleanly as rejection
        String otherHash = BotGuardClient.hashIntent("order:other");
        VerifyResult mismatchRes = verifyClient.verify(
                VerifyRequest.builder("bgt1.app.tok2", "checkout")
                        .requestId("req_intent_2")
                        .intentHash(otherHash)
                        .build());
        assertFalse(mismatchRes.isPassed(), "INTENT_MISMATCH must not pass");
        assertEquals(Reasons.INTENT_MISMATCH, mismatchRes.reason(), "INTENT_MISMATCH reason");
        assertEquals("req_intent_2", mismatchRes.requestId(), "INTENT_MISMATCH requestId");

        // Both unset / empty -> intent_hash and client_ip MUST be completely omitted from JSON
        verifyClient.verify(
                VerifyRequest.builder("bgt1.app.tok3", "checkout")
                        .requestId("req_omit")
                        .clientIp("")
                        .intent("")
                        .intentHash("")
                        .build());
        assertEquals(
                "{\"app_key\":\"app_fixture1\",\"token\":\"bgt1.app.tok3\",\"action\":\"checkout\",\"request_id\":\"req_omit\"}",
                lastVerifyBody.get(),
                "unset client_ip and intent_hash must be omitted");

        // Both intent and intentHash non-empty -> BotGuardCallerException("INVALID_REQUEST")
        BotGuardCallerException bothEx = assertThrows(
                BotGuardCallerException.class,
                () -> verifyClient.verify(
                        VerifyRequest.builder("bgt1.app.tok4", "checkout")
                                .requestId("req_both")
                                .intent("user:1")
                                .intentHash(utf8Hash)
                                .build()),
                "setting both intent and intentHash must throw");
        assertEquals("INVALID_REQUEST", bothEx.code(), "both intent & intentHash code");
        assertEquals("req_both", bothEx.requestId(), "requestId echoed");

        // Invalid intentHash (uppercase, wrong length) and oversized intent (> 512 bytes)
        for (String badHash : List.of(utf8Hash.toUpperCase(), "abc123", "g".repeat(64))) {
            BotGuardCallerException badHashEx = assertThrows(
                    BotGuardCallerException.class,
                    () -> verifyClient.verify(
                            VerifyRequest.builder("bgt1.app.tok4", "checkout")
                                    .requestId("req_bad_hash")
                                    .intentHash(badHash)
                                    .build()),
                    "bad intentHash must throw: " + badHash);
            assertEquals("INVALID_REQUEST", badHashEx.code(), "bad intentHash code");
        }
        BotGuardCallerException longIntentEx = assertThrows(
                BotGuardCallerException.class,
                () -> verifyClient.verify(
                        VerifyRequest.builder("bgt1.app.tok4", "checkout")
                                .requestId("req_long_intent")
                                .intent("a".repeat(513))
                                .build()),
                "513-byte intent must throw");
        assertEquals("INVALID_REQUEST", longIntentEx.code(), "513-byte intent code");

        // 2. Dynamically load api/fixtures/intent-ticket-v1.json when present on disk
        Path intentFixture = resolveFixturesDir().resolve("intent-ticket-v1.json");
        if (Files.isRegularFile(intentFixture)) {
            runDynamicIntentTicketFixture(intentFixture);
        }
    }

    private static void runDynamicIntentTicketFixture(Path fixturePath) throws IOException {
        Object root = Json.parse(Files.readString(fixturePath, StandardCharsets.UTF_8));
        Map<String, Object> defaults = new LinkedHashMap<>();
        List<Map<String, Object>> validCases = new ArrayList<>();
        List<Map<String, Object>> invalidCases = new ArrayList<>();

        if (root instanceof List<?> listRoot) {
            for (Object elem : listRoot) {
                Map<String, Object> c = asMap(elem);
                if (isInvalidIntentFixtureCase(c)) {
                    invalidCases.add(c);
                } else {
                    validCases.add(c);
                }
            }
        } else if (root instanceof Map<?, ?> mapRoot) {
            Map<String, Object> obj = Json.asStringMap(mapRoot);
            for (Map.Entry<String, Object> entry : obj.entrySet()) {
                if (!(entry.getValue() instanceof List<?>) && !(entry.getValue() instanceof Map<?, ?>)) {
                    defaults.put(entry.getKey(), entry.getValue());
                }
            }
            for (String defKey : List.of("defaults", "client", "config", "common", "request")) {
                if (obj.get(defKey) instanceof Map<?, ?> sub) {
                    defaults.putAll(Json.asStringMap(sub));
                }
            }
            for (Map.Entry<String, Object> entry : obj.entrySet()) {
                if (!(entry.getValue() instanceof List<?> list)) {
                    continue;
                }
                String lowerKey = entry.getKey().toLowerCase();
                boolean keyMarksInvalid = lowerKey.contains("invalid") || lowerKey.contains("error");
                for (Object elem : list) {
                    if (!(elem instanceof Map<?, ?>)) {
                        continue;
                    }
                    Map<String, Object> c = asMap(elem);
                    if (keyMarksInvalid || isInvalidIntentFixtureCase(c)) {
                        invalidCases.add(c);
                    } else {
                        validCases.add(c);
                    }
                }
            }
        }

        assertTrue(
                !validCases.isEmpty(),
                "intent-ticket-v1.json exists on disk but yielded 0 valid test vectors");

        for (Map<String, Object> tc : validCases) {
            String name = tc.get("name") instanceof String n ? n : "valid-intent-vector";
            Map<String, Object> in = tc.get("input") instanceof Map<?, ?> sub ? Json.asStringMap(sub) : tc;
            Map<String, Object> exp = tc.get("expect") instanceof Map<?, ?> sub ? Json.asStringMap(sub) : tc;

            String subject = resolveFixtureSubject(in, defaults);
            String gotHash = BotGuardClient.hashIntent(subject);
            if (exp.get("intent_hash") instanceof String expectedHash) {
                assertEquals(expectedHash, gotHash, name + ": intent_hash");
            } else if (exp.get("hash") instanceof String expectedHash) {
                assertEquals(expectedHash, gotHash, name + ": hash");
            }

            boolean hasTicketExpectation = exp.containsKey("ticket")
                    || exp.containsKey("canonical")
                    || exp.containsKey("mac");
            if (!hasTicketExpectation) {
                continue;
            }

            String appKey = pickString(in, defaults, "app_key");
            String secretId = pickString(in, defaults, "secret_id");
            String secretKey = pickString(in, defaults, "secret_key");
            String action = pickString(in, defaults, "action");
            long nowEpoch = pickLong(in, defaults, "now");
            Long ttlSec = pickOptionalLong(in, defaults, "ttl_seconds", "ttl");

            long effectiveTtl = ttlSec != null ? ttlSec.longValue() : 300L;
            if (exp.get("canonical") instanceof String expectedCanonical) {
                String gotCanonical = HmacSigner.intentCanonical(
                        appKey, action, nowEpoch + effectiveTtl, gotHash);
                assertEquals(expectedCanonical, gotCanonical, name + ": canonical");
            }
            if (exp.get("mac") instanceof String expectedMac) {
                String canonical = HmacSigner.intentCanonical(
                        appKey, action, nowEpoch + effectiveTtl, gotHash);
                String gotMac = HmacSigner.hmacSha256Hex(
                        secretKey.getBytes(StandardCharsets.UTF_8), canonical);
                assertEquals(expectedMac, gotMac, name + ": mac");
            }

            Instant nowInstant = Instant.ofEpochSecond(nowEpoch);
            BotGuardClient client = BotGuardClient.builder(
                            "https://botguard.example.com", secretId, secretKey)
                    .appKey(appKey)
                    .clock(Clock.fixed(nowInstant, ZoneOffset.UTC))
                    .transport(req -> TransportResponse.of(200, "{}"))
                    .build();

            String gotTicket = ttlSec != null
                    ? client.signIntentAt(action, subject, Duration.ofSeconds(ttlSec.longValue()), nowInstant)
                    : client.signIntent(action, subject);

            if (exp.get("ticket") instanceof String expectedTicket) {
                assertEquals(expectedTicket, gotTicket, name + ": ticket");
            }
        }

        for (Map<String, Object> tc : invalidCases) {
            String name = tc.get("name") instanceof String n ? n : "invalid-intent-case";
            Map<String, Object> in = tc.get("input") instanceof Map<?, ?> sub ? Json.asStringMap(sub) : tc;

            String appKey = pickWithFallback(in, defaults, "app_key", "app_fixture1");
            String secretId = pickWithFallback(in, defaults, "secret_id", "sid_fixture1");
            String secretKey = pickWithFallback(in, defaults, "secret_key", "s3cret_fixture_key");
            String action = pickWithFallback(in, defaults, "action", "login");
            String subject = hasSubjectKey(in, defaults) ? resolveFixtureSubject(in, defaults) : "user:1";
            Long nowVal = pickOptionalLong(in, defaults, "now");
            long nowEpoch = nowVal != null ? nowVal.longValue() : 1_790_000_000L;
            Long ttlSec = pickOptionalLong(in, defaults, "ttl_seconds", "ttl");

            boolean rejected = false;
            try {
                BotGuardClient client = BotGuardClient.builder(
                                "https://botguard.example.com",
                                secretId,
                                secretKey)
                        .appKey(appKey)
                        .clock(Clock.fixed(Instant.ofEpochSecond(nowEpoch), ZoneOffset.UTC))
                        .transport(req -> TransportResponse.of(200, "{}"))
                        .build();
                if (ttlSec != null) {
                    client.signIntentAt(
                            action,
                            subject,
                            Duration.ofSeconds(ttlSec.longValue()),
                            Instant.ofEpochSecond(nowEpoch));
                } else {
                    client.signIntent(action, subject);
                }
            } catch (BotGuardCallerException callerEx) {
                assertEquals("INVALID_REQUEST", callerEx.code(), name + ": expected INVALID_REQUEST");
                rejected = true;
            } catch (IllegalArgumentException iae) {
                // Only permitted when secretId or secretKey itself was explicitly null/empty
                assertTrue(
                        secretId == null || secretId.isEmpty() || secretKey == null || secretKey.isEmpty(),
                        name + ": unexpected IllegalArgumentException: " + iae.getMessage());
                rejected = true;
            }
            assertTrue(rejected, name + ": expected invalid intent case to fail");
        }
    }

    public void testRetryResigningAndBounds() {
        AtomicLong epoch = new AtomicLong(1_790_000_100L);
        Clock advancingClock = new Clock() {
            @Override
            public ZoneOffset getZone() {
                return ZoneOffset.UTC;
            }

            @Override
            public Clock withZone(java.time.ZoneId zone) {
                return this;
            }

            @Override
            public Instant instant() {
                return Instant.ofEpochSecond(epoch.getAndAdd(5L));
            }
        };

        AtomicInteger nonceSeq = new AtomicInteger(0);
        List<TransportRequest> captured = new ArrayList<>();

        BotGuardClient client = BotGuardClient.builder(
                        "https://botguard.example.com", TEST_SECRET_ID, TEST_SECRET_KEY)
                .appKey(TEST_APP_KEY)
                .maxRetries(2)
                .retryInitialBackoff(Duration.ZERO)
                .clock(advancingClock)
                .nonceSupplier(() -> String.format("nonce_retry_%08d", nonceSeq.incrementAndGet()))
                .transport(req -> {
                    assertSignedVerifyRequest(req, TEST_SECRET_ID, TEST_SECRET_KEY);
                    captured.add(req);
                    int n = captured.size();
                    if (n == 1) {
                        throw new IOException("simulated transient socket reset");
                    }
                    if (n == 2) {
                        return TransportResponse.of(
                                504, "{\"code\":\"UNAVAILABLE\",\"message\":\"gateway timeout\"}");
                    }
                    return TransportResponse.of(
                            200,
                            "{\"code\":\"OK\",\"data\":{\"success\":true,\"app_key\":\""
                                    + TEST_APP_KEY
                                    + "\",\"action\":\"login\",\"verified_at\":1790000115},\"request_id\":\"gw_retry\"}");
                })
                .build();

        VerifyResult res = client.verifyToken("bgt1.app.retry_tok", "login");
        assertTrue(res.isPassed(), "retry sequence should succeed on 3rd attempt");
        assertEquals(3, captured.size(), "expected 3 total attempts");

        String body0 = captured.get(0).bodyUtf8();
        assertEquals(body0, captured.get(1).bodyUtf8(), "retry 1 must send identical JSON bytes");
        assertEquals(body0, captured.get(2).bodyUtf8(), "retry 2 must send identical JSON bytes");

        String ts0 = captured.get(0).header(HmacSigner.HEADER_TIMESTAMP);
        String ts1 = captured.get(1).header(HmacSigner.HEADER_TIMESTAMP);
        String ts2 = captured.get(2).header(HmacSigner.HEADER_TIMESTAMP);
        assertFalse(ts0.equals(ts1), "retry 1 must sign fresh timestamp");
        assertFalse(ts1.equals(ts2), "retry 2 must sign fresh timestamp");

        String nonce0 = captured.get(0).header(HmacSigner.HEADER_NONCE);
        String nonce1 = captured.get(1).header(HmacSigner.HEADER_NONCE);
        String nonce2 = captured.get(2).header(HmacSigner.HEADER_NONCE);
        assertFalse(nonce0.equals(nonce1), "retry 1 must sign fresh nonce");
        assertFalse(nonce1.equals(nonce2), "retry 2 must sign fresh nonce");

        String sig0 = captured.get(0).header(HmacSigner.HEADER_SIGNATURE);
        String sig1 = captured.get(1).header(HmacSigner.HEADER_SIGNATURE);
        String sig2 = captured.get(2).header(HmacSigner.HEADER_SIGNATURE);
        assertFalse(sig0.equals(sig1), "retry 1 must compute fresh HMAC signature");
        assertFalse(sig1.equals(sig2), "retry 2 must compute fresh HMAC signature");

        // Verify maxRetries upper bound is clamped to 3 (1 initial + 3 retries = 4 total calls)
        AtomicInteger boundedCalls = new AtomicInteger(0);
        BotGuardClient clampedHigh = BotGuardClient.builder(
                        "https://botguard.example.com", TEST_SECRET_ID, TEST_SECRET_KEY)
                .appKey(TEST_APP_KEY)
                .maxRetries(99)
                .retryInitialBackoff(Duration.ZERO)
                .transport(req -> {
                    boundedCalls.incrementAndGet();
                    return TransportResponse.of(502, "Bad Gateway");
                })
                .build();
        BotGuardUnavailableException exhausted = assertThrows(
                BotGuardUnavailableException.class,
                () -> clampedHigh.verifyToken("bgt1.app.tok", "login"),
                "exhausting 502 retries must throw");
        assertEquals(Integer.valueOf(502), Integer.valueOf(exhausted.httpStatus()), "502 status");
        assertEquals(4, boundedCalls.get(), "maxRetries(99) must clamp to 3 retries (4 attempts)");

        // Verify default maxRetries is 1 (1 initial + 1 retry = 2 total calls)
        AtomicInteger defaultCalls = new AtomicInteger(0);
        BotGuardClient defaultRetryClient = BotGuardClient.builder(
                        "https://botguard.example.com", TEST_SECRET_ID, TEST_SECRET_KEY)
                .appKey(TEST_APP_KEY)
                .retryInitialBackoff(Duration.ZERO)
                .transport(req -> {
                    defaultCalls.incrementAndGet();
                    return TransportResponse.of(503, "{\"code\":\"UNAVAILABLE\"}");
                })
                .build();
        assertThrows(
                BotGuardUnavailableException.class,
                () -> defaultRetryClient.verifyToken("bgt1.app.tok", "login"),
                "default maxRetries=1 throws after 2 attempts");
        assertEquals(2, defaultCalls.get(), "default maxRetries must be 1 (2 attempts)");

        // Verify Retry-After HTTP-date parsing (IMF-fixdate / RFC 1123, RFC 850, and past dates)
        Clock fixedClock = Clock.fixed(Instant.ofEpochSecond(1_790_000_000L), ZoneOffset.UTC);
        String rfc1123Plus60 = java.time.format.DateTimeFormatter.RFC_1123_DATE_TIME.format(
                Instant.ofEpochSecond(1_790_000_060L).atOffset(ZoneOffset.UTC));
        assertEquals(
                Long.valueOf(60L),
                BotGuardClient.parseRetryAfter(rfc1123Plus60, 1_790_000_000L),
                "HTTP-date Retry-After delta");
        assertEquals(
                Long.valueOf(0L),
                BotGuardClient.parseRetryAfter("Sun, 06 Nov 1994 08:49:37 GMT", fixedClock.instant().getEpochSecond()),
                "past HTTP-date clamps to 0");
        assertEquals(null, BotGuardClient.parseRetryAfter("not-a-date", 1_790_000_000L), "invalid Retry-After");
    }

    public void testLocalValidationShortCircuitAndLexicalIpNoDns() {
        AtomicInteger httpCalls = new AtomicInteger(0);
        BotGuardClient client = BotGuardClient.builder(
                        "https://botguard.example.com", "sid_secret_1", "super-secret-value-xyz")
                .appKey(TEST_APP_KEY)
                .transport(req -> {
                    httpCalls.incrementAndGet();
                    return TransportResponse.of(
                            200,
                            "{\"code\":\"OK\",\"data\":{\"success\":true,\"app_key\":\""
                                    + TEST_APP_KEY
                                    + "\",\"action\":\"login\",\"verified_at\":1790000000}}");
                })
                .build();

        // Secret key redaction
        assertTrue(client.toString().contains("[REDACTED]"), "toString must redact secretKey");
        assertFalse(client.toString().contains("super-secret-value-xyz"), "secretKey leaked in toString");

        // Token short-circuit: null, blank, whitespace, non-ASCII, >256 chars -> local TOKEN_INVALID
        for (String badTok : Arrays.asList(
                null, "", "   ", "tok with space", "tok\nnewline", "中文token", "a".repeat(257))) {
            VerifyResult r = client.verify(
                    VerifyRequest.builder(badTok, "login").requestId("req_local_1").build());
            assertFalse(r.isPassed(), "bad token must be rejected locally: " + badTok);
            assertEquals(Reasons.TOKEN_INVALID, r.reason(), "bad token reason");
            assertEquals("req_local_1", r.requestId(), "bad token preserves requestId");
        }
        assertEquals(0, httpCalls.get(), "local token short-circuit must make 0 HTTP calls");

        // Valid IPv4 and IPv6 literals
        List<String> validIps = List.of(
                "0.0.0.0",
                "127.0.0.1",
                "203.0.113.5",
                "255.255.255.255",
                "::",
                "::1",
                "1::",
                "2001:db8::1",
                "2001:0db8:85a3:0000:0000:8a2e:0370:7334",
                "fe80::1",
                "::ffff:203.0.113.5",
                "64:ff9b::192.0.2.33",
                "1:2:3:4:5:6:203.0.113.5",
                "1:2:3:4:5::203.0.113.5",
                "1:2:3:4:5:6:7::");
        for (String ip : validIps) {
            assertTrue(IpValidator.isValidLiteral(ip), "expected valid IP literal: " + ip);
        }

        // Invalid IP literals (including hostnames that would stall on DNS if InetAddress were used!)
        List<String> invalidIps = List.of(
                "example.com",
                "unresolvable-host-no-dns-lookup-99999.invalid",
                "localhost",
                "203.0.113.5:8080",
                "[::1]",
                "[::1]:8080",
                "203.0.113.0/24",
                "2001:db8::/48",
                "fe80::1%eth0",
                "01.2.3.4",
                "256.0.0.1",
                "1.2.3",
                "1.2.3.4.5",
                "1.2.3.",
                ".1.2.3.4",
                ":1",
                "1:",
                "2001:::1",
                "2001:db8::1::2",
                "1:2:3:4:5:6:7:8:9",
                "1:2:3:4:5:6:7:8::",
                "1:2:3:4:5:6::203.0.113.5",
                "12345::1",
                "2001:db8::zzzz",
                " 203.0.113.5",
                "203.0.113.5 ",
                "1".repeat(65));

        long startNanos = System.nanoTime();
        for (String badIp : invalidIps) {
            assertFalse(IpValidator.isValidLiteral(badIp), "expected invalid IP literal: " + badIp);
            BotGuardCallerException ex = assertThrows(
                    BotGuardCallerException.class,
                    () -> client.verify(
                            VerifyRequest.builder("bgt1.app.tok", "login")
                                    .requestId("req_ip")
                                    .clientIp(badIp)
                                    .build()),
                    "invalid clientIp must throw CallerException: " + badIp);
            assertEquals("INVALID_REQUEST", ex.code(), "invalid clientIp code");
            assertEquals(Integer.valueOf(0), Integer.valueOf(ex.httpStatus()), "local validation status 0");
            assertEquals("req_ip", ex.requestId(), "valid requestId echoed");
        }
        long elapsedMs = (System.nanoTime() - startNanos) / 1_000_000L;
        assertTrue(elapsedMs < 250L, "lexical IP validation took too long (" + elapsedMs + "ms); DNS leak?");
        assertEquals(0, httpCalls.get(), "invalid clientIp must never hit transport");

        // Auto-generated UUID v4 requestId when null or empty
        VerifyRequest autoRid1 = VerifyRequest.builder("tok", "login").build();
        VerifyRequest autoRid2 = VerifyRequest.builder("tok", "login").requestId("").build();
        assertTrue(autoRid1.requestId().matches("^[0-9a-f-]{36}$"), "UUID v4 generated when omitted");
        assertTrue(autoRid2.requestId().matches("^[0-9a-f-]{36}$"), "UUID v4 generated when empty");
        assertEquals('4', autoRid1.requestId().charAt(14), "UUID v4 version nibble");

        // Invalid requestId is NOT echoed on exception
        BotGuardCallerException badRidEx = assertThrows(
                BotGuardCallerException.class,
                () -> client.verify(
                        VerifyRequest.builder("bgt1.app.tok", "login")
                                .requestId("bad request id")
                                .build()),
                "spaces in requestId must fail");
        assertEquals("INVALID_REQUEST", badRidEx.code(), "bad requestId code");
        assertEquals(null, badRidEx.requestId(), "malformed requestId must not be echoed");
    }

    public void testBotGuardGuardAndOriginMatchingMatrix() {
        // 1. Exact parity with internal/domain/domain_test.go origin normalization & wildcard matching
        Map<String, String> validPatterns = new LinkedHashMap<>();
        validPatterns.put("*", "*");
        validPatterns.put("https://*.Example.COM", "https://*.example.com");
        validPatterns.put("https://*.example.com:443", "https://*.example.com");
        validPatterns.put("http://*.example.com:8080/", "http://*.example.com:8080");
        validPatterns.put("https://*.shop.example.com", "https://*.shop.example.com");
        validPatterns.put("https://Shop.Example.com", "https://shop.example.com");
        validPatterns.put("https://[::1]:8443", "https://[::1]:8443");
        validPatterns.put("app://com.example.shop", "app://com.example.shop");
        validPatterns.put("APP://Com.Example.Shop/", "app://com.example.shop");

        for (Map.Entry<String, String> e : validPatterns.entrySet()) {
            assertEquals(
                    e.getValue(),
                    OriginMatcher.normalizePattern(e.getKey()),
                    "normalizePattern(" + e.getKey() + ")");
        }

        List<String> invalidPatterns = List.of(
                "",
                "**",
                "*.example.com",
                "https://*",
                "https://*.com",
                "https://*.*.example.com",
                "https://a.*.example.com",
                "https://*example.com",
                "https://*.example.com/path",
                "ftp://*.example.com",
                "app://*.example",
                "https://*.[::1]",
                "https://*..example.com",
                "https://x*.example.com");
        for (String bad : invalidPatterns) {
            assertEquals(null, OriginMatcher.normalizePattern(bad), "bad pattern must be rejected: " + bad);
        }

        assertTrue(OriginMatcher.matches("*", "https://anything.test"), "* matches https");
        assertTrue(OriginMatcher.matches("*", "app://com.example.shop"), "* matches app://");
        assertFalse(OriginMatcher.matches("*", null), "* requires non-null origin");
        assertTrue(
                OriginMatcher.matches("https://shop.example.com", "https://Shop.Example.com:443"),
                "exact match with default 443 normalized");
        assertFalse(
                OriginMatcher.matches("https://shop.example.com", "https://shop.example.com:8443"),
                "port mismatch");
        assertTrue(
                OriginMatcher.matches("https://*.example.com", "https://a.example.com"),
                "1-level subdomain");
        assertTrue(
                OriginMatcher.matches("https://*.example.com", "https://a.b.example.com"),
                "2-level subdomain");
        assertFalse(
                OriginMatcher.matches("https://*.example.com", "https://example.com"),
                "wildcard does not match apex domain");
        assertFalse(
                OriginMatcher.matches("https://*.example.com", "http://a.example.com"),
                "scheme mismatch");
        assertFalse(
                OriginMatcher.matches("https://*.example.com", "https://aexample.com"),
                "suffix boundary check");
        assertTrue(
                OriginMatcher.matches("https://*.example.com:8443", "https://a.example.com:8443"),
                "wildcard with explicit port");

        // 2. BotGuardGuard policy matrix (origins, IP change, step-up flags, intentResolver, errors)
        AtomicReference<TransportResponse> mockResp = new AtomicReference<>();
        AtomicReference<Map<String, Object>> sentPayload = new AtomicReference<>();

        BotGuardClient client = BotGuardClient.builder(
                        "https://botguard.example.com", TEST_SECRET_ID, TEST_SECRET_KEY)
                .appKey(TEST_APP_KEY)
                .maxRetries(0)
                .transport(req -> {
                    sentPayload.set(Json.parseObject(req.bodyUtf8()));
                    return mockResp.get();
                })
                .build();

        BotGuardGuard strictGuard = BotGuardGuard.builder(client, "login")
                .allowedOrigins(List.of("https://shop.example.com", "https://*.partner.example"))
                .rejectIpChange(true)
                .intentResolver(() -> "user:bob@example.com")
                .build();

        // Allowed low-risk pass from allowed subdomain, normalized clientIp, resolved intent
        mockResp.set(TransportResponse.of(
                200,
                "{\"code\":\"OK\",\"data\":{\"success\":true,\"app_key\":\""
                        + TEST_APP_KEY
                        + "\",\"action\":\"login\",\"verified_at\":1790000030,"
                        + "\"challenge_kind\":\"slider\",\"risk_level\":\"low\",\"risk_reasons\":[],"
                        + "\"origin\":\"https://m.partner.example\"}}"));
        GuardDecision allowDec = strictGuard.check("bgt1.app.ok", "[2001:db8::9]:54321");
        assertTrue(allowDec.isAllowed(), "expected allowed decision");
        assertEquals(200, allowDec.status(), "allowed status");
        assertEquals("OK", allowDec.code(), "allowed code");
        assertEquals(null, allowDec.stepUp(), "no step-up");
        assertTrue(allowDec.verifyResult().isPassed(), "verifyResult passed");
        assertEquals("2001:db8::9", sentPayload.get().get("client_ip"), "normalized IPv6 literal sent");
        assertEquals(
                BotGuardClient.hashIntent("user:bob@example.com"),
                sentPayload.get().get("intent_hash"),
                "intentResolver subject hashed and sent");

        // Unparseable clientIp (e.g. hostname in remoteAddr) is stripped to "" instead of causing 500
        GuardDecision dirtyIpDec = strictGuard.check("bgt1.app.ok", "untrusted.example.com:8080");
        assertTrue(dirtyIpDec.isAllowed(), "unparseable remoteAddr omitted cleanly");
        assertFalse(sentPayload.get().containsKey("client_ip"), "unparseable client_ip omitted");

        // Disallowed origin -> 403 BOTGUARD_REJECTED with reason ORIGIN_NOT_ALLOWED
        mockResp.set(TransportResponse.of(
                200,
                "{\"code\":\"OK\",\"data\":{\"success\":true,\"app_key\":\""
                        + TEST_APP_KEY
                        + "\",\"action\":\"login\",\"verified_at\":1790000030,"
                        + "\"challenge_kind\":\"slider\",\"risk_level\":\"low\",\"risk_reasons\":[],"
                        + "\"origin\":\"https://evil.example\"}}"));
        GuardDecision badOriginDec = strictGuard.check("bgt1.app.ok");
        assertFalse(badOriginDec.isAllowed(), "disallowed origin must be rejected");
        assertEquals(403, badOriginDec.status(), "origin reject status 403");
        assertEquals(GuardDecision.CODE_REJECTED, badOriginDec.code(), "origin reject code");
        assertEquals(Reasons.ORIGIN_NOT_ALLOWED, badOriginDec.verifyResult().reason(), "origin reason");
        assertEquals("https://evil.example", badOriginDec.verifyResult().origin(), "preserves origin");

        // IP changed when rejectIpChange=true -> 403 BOTGUARD_REJECTED with VERIFY_IP_CHANGED
        assertEquals("EXACT_IP_CHANGED", Reasons.EXACT_IP_CHANGED, "Reasons.EXACT_IP_CHANGED");
        for (String ipReason : List.of(Reasons.IP_CHANGED, Reasons.EXACT_IP_CHANGED, Reasons.VERIFY_IP_CHANGED)) {
            mockResp.set(TransportResponse.of(
                    200,
                    "{\"code\":\"OK\",\"data\":{\"success\":true,\"app_key\":\""
                            + TEST_APP_KEY
                            + "\",\"action\":\"login\",\"verified_at\":1790000030,"
                            + "\"challenge_kind\":\"slider\",\"risk_level\":\"low\","
                            + "\"risk_reasons\":[\"" + ipReason + "\"],\"origin\":\"https://shop.example.com\"}}"));
            GuardDecision ipDec = strictGuard.check("bgt1.app.ok");
            assertFalse(ipDec.isAllowed(), ipReason + " rejected when rejectIpChange=true");
            assertEquals(403, ipDec.status(), ipReason + " status 403");
            assertEquals(GuardDecision.CODE_REJECTED, ipDec.code(), ipReason + " code");
            assertEquals(Reasons.VERIFY_IP_CHANGED, ipDec.verifyResult().reason(), ipReason + " reason");
        }

        // Step-up rejection vs opt-in allowance across all 3 step-up types
        VerifyResult fallbackPass = VerifyResult.passed(
                TEST_APP_KEY, "login", 1790000030L, "fallback", "low",
                List.of("FALLBACK_CHOSEN"), "https://shop.example.com", "r1");
        VerifyResult degradedPass = VerifyResult.passed(
                TEST_APP_KEY, "login", 1790000030L, "invisible", "medium",
                List.of("CAPACITY_DEGRADED"), "https://shop.example.com", "r2");
        VerifyResult highRiskPass = VerifyResult.passed(
                TEST_APP_KEY, "login", 1790000030L, "spatial", "high",
                List.of("WORKER_MISMATCH"), "https://shop.example.com", "r3");

        for (VerifyResult suRes : List.of(fallbackPass, degradedPass, highRiskPass)) {
            GuardDecision blocked = strictGuard.evaluate(suRes);
            assertFalse(blocked.isAllowed(), "default guard must block " + suRes.stepUp());
            assertEquals(403, blocked.status(), "step-up status 403");
            assertEquals(GuardDecision.CODE_STEP_UP, blocked.code(), "step-up code");
            assertEquals(suRes.stepUp(), blocked.stepUp(), "step-up reason");
            assertEquals(suRes.stepUp(), blocked.verifyResult().reason(), "held verifyResult reason");
            assertTrue(
                    blocked.toJsonBody().contains("\"code\":\"BOTGUARD_STEP_UP\""),
                    "JSON body carries BOTGUARD_STEP_UP");
        }

        BotGuardGuard permissiveGuard = BotGuardGuard.builder(client, "login")
                .allowedOrigins(List.of("*"))
                .allowFallback(true)
                .allowDegraded(true)
                .allowHighRisk(true)
                .rejectIpChange(false)
                .build();
        for (VerifyResult suRes : List.of(fallbackPass, degradedPass, highRiskPass)) {
            GuardDecision permitted = permissiveGuard.evaluate(suRes);
            assertTrue(permitted.isAllowed(), "opted-in guard allows " + suRes.stepUp());
            assertEquals(200, permitted.status(), "allowed status 200");
            assertEquals(GuardDecision.CODE_OK, permitted.code(), "allowed code OK");
            assertEquals(suRes.stepUp(), permitted.stepUp(), "stepUp still reported when allowed");
        }

        // Token extraction priority: form field beats header; header lookup is case-insensitive
        assertEquals(
                "from_form",
                BotGuardGuard.extractToken(
                        Map.of("botguard_token", "from_form"),
                        Map.of("x-botguard-token", "from_header")),
                "form field beats header");
        assertEquals(
                "from_header",
                BotGuardGuard.extractToken(
                        Map.of(),
                        Map.of("x-botguard-token", "from_header")),
                "case-insensitive header fallback");

        // Guard error mapping: 429 -> 503 BOTGUARD_UNAVAILABLE with Retry-After; 401 -> 500 BOTGUARD_MISCONFIGURED
        mockResp.set(TransportResponse.of(
                429,
                Map.of("Retry-After", "12"),
                "{\"code\":\"RATE_LIMITED\",\"message\":\"too many requests\"}"));
        GuardDecision unavailableDec = permissiveGuard.check("bgt1.app.ok");
        assertFalse(unavailableDec.isAllowed(), "429 must not allow");
        assertEquals(503, unavailableDec.status(), "unavailable maps to 503");
        assertEquals(GuardDecision.CODE_UNAVAILABLE, unavailableDec.code(), "unavailable code");
        assertEquals(Long.valueOf(12L), unavailableDec.retryAfterSeconds(), "Retry-After propagated");
        assertEquals(null, unavailableDec.verifyResult(), "verifyResult null on exception");

        mockResp.set(TransportResponse.of(
                401, "{\"code\":\"UNAUTHORIZED\",\"message\":\"bad key\"}"));
        GuardDecision misconfigDec = permissiveGuard.check("bgt1.app.ok");
        assertFalse(misconfigDec.isAllowed(), "401 must not allow");
        assertEquals(500, misconfigDec.status(), "caller error maps to 500");
        assertEquals(GuardDecision.CODE_MISCONFIGURED, misconfigDec.code(), "misconfigured code");
        assertEquals(null, misconfigDec.verifyResult(), "verifyResult null on caller error");
    }

    public void testJsonRfc8259ParserAndWriter() {
        String sample = "{\"str\":\"hello \\\"world\\\" \\\\ \\/ \\b\\f\\n\\r\\t \\u4e2d\\u6587 \\uD83D\\uDE80\","
                + "\"int\":-9007199254740991,"
                + "\"big\":99999999999999999999999999999,"
                + "\"float\":-12.5e-2,"
                + "\"boolTrue\":true,"
                + "\"boolFalse\":false,"
                + "\"nil\":null,"
                + "\"arr\":[1,\"🚀\",{\"k\":\"\\u0001\"}]}";

        Map<String, Object> obj = Json.parseObject(sample);
        assertEquals(
                "hello \"world\" \\ / \b\f\n\r\t 中文 🚀",
                obj.get("str"),
                "RFC 8259 string escapes & surrogate pairs");
        assertEquals(Long.valueOf(-9007199254740991L), obj.get("int"), "long integer");
        assertEquals(new BigInteger("99999999999999999999999999999"), obj.get("big"), "BigInteger");
        assertTrue(obj.get("float") instanceof Double, "fractional number parsed as Double");
        assertEquals(Boolean.TRUE, obj.get("boolTrue"), "true");
        assertEquals(Boolean.FALSE, obj.get("boolFalse"), "false");
        assertEquals(null, obj.get("nil"), "null");

        String roundTrip = Json.stringify(obj);
        Map<String, Object> reparsed = Json.parseObject(roundTrip);
        assertEquals(obj, reparsed, "JSON round-trip equality");

        // Malformed JSON inputs must throw JsonException
        List<String> malformed = List.of(
                "",
                "   ",
                "{",
                "{\"a\":1,}",
                "[1,2,]",
                "{\"a\":01}",
                "{\"a\":+1}",
                "{\"a\":1.}",
                "{\"a\":1e}",
                "\"unescaped\nnewline\"",
                "\"\\x41\"",
                "\"\\uD83D\"",
                "\"\\uDE80\"",
                "\"\\uD83D\\u0041\"",
                "{\"a\":1} trailing",
                "[".repeat(140) + "]".repeat(140));
        for (String bad : malformed) {
            assertThrows(
                    Json.JsonException.class,
                    () -> Json.parse(bad),
                    "expected JsonException for malformed input: " + bad);
        }
    }

    private static void assertSignedVerifyRequest(
            TransportRequest req, String expectedSecretId, String expectedSecretKey) {
        assertEquals("POST", req.method(), "HTTP method");
        assertTrue(req.url().endsWith("/v1/verify"), "URL path must end with /v1/verify");
        assertEquals("application/json", req.header("Content-Type"), "Content-Type");
        assertEquals(expectedSecretId, req.header(HmacSigner.HEADER_SECRET_ID), "X-BG-Secret-Id");

        String tsStr = req.header(HmacSigner.HEADER_TIMESTAMP);
        String nonce = req.header(HmacSigner.HEADER_NONCE);
        String sig = req.header(HmacSigner.HEADER_SIGNATURE);
        assertTrue(tsStr != null && tsStr.matches("^-?\\d+$"), "valid timestamp header");
        assertTrue(nonce != null && !nonce.isEmpty(), "non-empty nonce header");

        String canonical = HmacSigner.canonical(
                "POST", "/v1/verify", Long.parseLong(tsStr), nonce, req.body());
        assertTrue(
                HmacSigner.verifySignature(
                        expectedSecretKey.getBytes(StandardCharsets.UTF_8), canonical, sig),
                "request BG1-HMAC-SHA256 signature verification failed");
    }

    private static void assertVerifyCaseOutcome(
            String label,
            BotGuardClient client,
            VerifyRequest verifyReq,
            Map<String, Object> exp) {
        String outcome = asString(exp.get("outcome"));
        switch (outcome) {
            case "passed" -> {
                VerifyResult res = client.verify(verifyReq);
                assertTrue(res.isPassed(), label + ": expected passed");
                assertFalse(res.isRejected(), label + ": expected !rejected");
                assertEquals(null, res.reason(), label + ": reason");
                assertEquals(verifyReq.appKey(), res.appKey(), label + ": appKey");
                assertEquals(verifyReq.action(), res.action(), label + ": action");
                assertEquals(verifyReq.requestId(), res.requestId(), label + ": requestId");
                assertEquals(asLong(exp.get("verified_at")), res.verifiedAt(), label + ": verifiedAt");
                assertEquals(exp.get("challenge_kind"), res.challengeKind(), label + ": challengeKind");
                assertEquals(exp.get("risk_level"), res.riskLevel(), label + ": riskLevel");
                assertEquals(exp.get("risk_reasons"), res.riskReasons(), label + ": riskReasons");
                assertEquals(exp.get("origin"), res.origin(), label + ": origin");
                assertEquals(exp.get("step_up"), res.stepUp(), label + ": stepUp");
                assertEquals(exp.get("ip_changed"), Boolean.valueOf(res.isIpChanged()), label + ": ipChanged");
            }
            case "rejected" -> {
                VerifyResult res = client.verify(verifyReq);
                assertFalse(res.isPassed(), label + ": expected !passed");
                assertTrue(res.isRejected(), label + ": expected rejected");
                assertEquals(exp.get("reason"), res.reason(), label + ": reason");
                assertEquals(verifyReq.requestId(), res.requestId(), label + ": requestId");
                assertEquals(null, res.stepUp(), label + ": stepUp");
                assertFalse(res.isIpChanged(), label + ": ipChanged");
            }
            case "caller_error" -> {
                BotGuardCallerException err = assertThrows(
                        BotGuardCallerException.class,
                        () -> client.verify(verifyReq),
                        label + ": expected BotGuardCallerException");
                assertEquals((int) asLong(exp.get("status")), err.httpStatus(), label + ": httpStatus");
                assertEquals(exp.get("code"), err.code(), label + ": code");
                assertEquals(verifyReq.requestId(), err.requestId(), label + ": requestId");
            }
            case "unknown" -> {
                BotGuardUnavailableException err = assertThrows(
                        BotGuardUnavailableException.class,
                        () -> client.verify(verifyReq),
                        label + ": expected BotGuardUnavailableException");
                assertEquals((int) asLong(exp.get("status")), err.httpStatus(), label + ": httpStatus");
                assertEquals(exp.get("code"), err.code(), label + ": code");
                assertEquals(
                        exp.get("protocol"),
                        Boolean.valueOf(err.isProtocol()),
                        label + ": isProtocol");
                Long expectedRetry = exp.get("retry_after_seconds") instanceof Number n
                        ? Long.valueOf(n.longValue())
                        : null;
                assertEquals(expectedRetry, err.retryAfterSeconds(), label + ": retryAfterSeconds");
                assertEquals(verifyReq.requestId(), err.requestId(), label + ": requestId");
            }
            default -> throw new AssertionError(label + ": unknown expected outcome " + outcome);
        }
    }

    private static Path resolveFixturesDir() {
        String prop = System.getProperty("botguard.fixtures.dir");
        if (prop != null && !prop.isEmpty()) {
            Path p = Path.of(prop);
            if (Files.isDirectory(p)) {
                return p;
            }
        }
        Path cursor = Path.of("").toAbsolutePath();
        for (int i = 0; i < 6 && cursor != null; i++) {
            Path candidate = cursor.resolve("api").resolve("fixtures");
            if (Files.isRegularFile(candidate.resolve("verify-outcomes-v1.json"))) {
                return candidate;
            }
            cursor = cursor.getParent();
        }
        throw new AssertionError("Could not locate api/fixtures directory from " + Path.of("").toAbsolutePath());
    }

    private static boolean isInvalidIntentFixtureCase(Map<String, Object> c) {
        if (Boolean.FALSE.equals(c.get("valid")) || Boolean.TRUE.equals(c.get("invalid"))) {
            return true;
        }
        if (c.containsKey("error") || c.containsKey("expect_error")) {
            return true;
        }
        if (c.get("expect") instanceof Map<?, ?> rawExp) {
            Map<String, Object> exp = Json.asStringMap(rawExp);
            Object outcome = exp.get("outcome");
            return "caller_error".equals(outcome)
                    || "error".equals(outcome)
                    || "invalid".equals(outcome)
                    || exp.containsKey("error")
                    || Boolean.FALSE.equals(exp.get("valid"));
        }
        return false;
    }

    private static String resolveFixtureSubject(
            Map<String, Object> in, Map<String, Object> defaults) {
        if (in.containsKey("subject")) {
            return in.get("subject") instanceof String s ? s : null;
        }
        if (in.get("subject_repeat") instanceof Map<?, ?> rawRep) {
            Map<String, Object> rep = Json.asStringMap(rawRep);
            String unit = asString(rep.get("value") != null ? rep.get("value") : rep.get("char"));
            int count = (int) asLong(rep.get("count"));
            return unit.repeat(count);
        }
        return defaults.get("subject") instanceof String s ? s : null;
    }

    private static boolean hasSubjectKey(Map<String, Object> in, Map<String, Object> defaults) {
        return in.containsKey("subject")
                || in.containsKey("subject_repeat")
                || defaults.containsKey("subject");
    }

    private static String pickWithFallback(
            Map<String, Object> in, Map<String, Object> defaults, String key, String fallback) {
        if (in.containsKey(key)) {
            return in.get(key) instanceof String s ? s : null;
        }
        if (defaults.containsKey(key)) {
            return defaults.get(key) instanceof String s ? s : null;
        }
        return fallback;
    }

    private static String pickString(
            Map<String, Object> in, Map<String, Object> defaults, String key) {
        String val = pickNullableString(in, defaults, key);
        if (val == null) {
            throw new AssertionError("Missing required fixture string key '" + key + "'");
        }
        return val;
    }

    private static String pickNullableString(
            Map<String, Object> in, Map<String, Object> defaults, String key) {
        if (in.containsKey(key)) {
            return in.get(key) instanceof String s ? s : null;
        }
        return defaults.get(key) instanceof String s ? s : null;
    }

    private static long pickLong(
            Map<String, Object> in, Map<String, Object> defaults, String key) {
        Long val = pickOptionalLong(in, defaults, key);
        if (val == null) {
            throw new AssertionError("Missing required fixture integer key '" + key + "'");
        }
        return val.longValue();
    }

    private static Long pickOptionalLong(
            Map<String, Object> in, Map<String, Object> defaults, String... keys) {
        for (String key : keys) {
            if (in.containsKey(key)) {
                return in.get(key) instanceof Number n ? Long.valueOf(n.longValue()) : null;
            }
        }
        for (String key : keys) {
            if (defaults.containsKey(key) && defaults.get(key) instanceof Number n) {
                return Long.valueOf(n.longValue());
            }
        }
        return null;
    }

    private static Map<String, Object> asMap(Object obj) {
        if (!(obj instanceof Map<?, ?> raw)) {
            throw new AssertionError("Expected JSON object, got: " + obj);
        }
        return Json.asStringMap(raw);
    }

    private static Map<String, String> asStringValueMap(Object obj) {
        if (!(obj instanceof Map<?, ?> raw)) {
            return Map.of();
        }
        Map<String, String> out = new LinkedHashMap<>();
        for (Map.Entry<?, ?> entry : raw.entrySet()) {
            if (entry.getKey() instanceof String k && entry.getValue() instanceof String v) {
                out.put(k, v);
            }
        }
        return out;
    }

    private static String asString(Object obj) {
        if (!(obj instanceof String s)) {
            throw new AssertionError("Expected String, got: " + obj);
        }
        return s;
    }

    private static long asLong(Object obj) {
        if (!(obj instanceof Number n)) {
            throw new AssertionError("Expected Number, got: " + obj);
        }
        return n.longValue();
    }

    private static void assertTrue(boolean condition, String message) {
        if (!condition) {
            throw new AssertionError(message);
        }
    }

    private static void assertFalse(boolean condition, String message) {
        if (condition) {
            throw new AssertionError(message);
        }
    }

    private static void assertEquals(Object expected, Object actual, String message) {
        if (!Objects.equals(expected, actual)) {
            throw new AssertionError(
                    message + " (expected=" + expected + ", actual=" + actual + ")");
        }
    }

    private static <T extends Throwable> T assertThrows(
            Class<T> expectedType, ThrowingRunnable action, String message) {
        try {
            action.run();
        } catch (Throwable t) {
            if (expectedType.isInstance(t)) {
                return expectedType.cast(t);
            }
            throw new AssertionError(
                    message + " (expected " + expectedType.getSimpleName() + ", got " + t + ")", t);
        }
        throw new AssertionError(message + " (no exception thrown)");
    }

    @FunctionalInterface
    private interface ThrowingRunnable {
        void run() throws Exception;
    }
}
