package io.botguard.sdk;

import java.nio.charset.StandardCharsets;
import java.util.Arrays;
import java.util.Collections;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import java.util.Optional;

/**
 * Immutable HTTP response returned by a {@link Transport}.
 */
public final class TransportResponse {

    private final int statusCode;
    private final Map<String, List<String>> headers;
    private final byte[] body;
    private final boolean truncated;

    public TransportResponse(
            int statusCode, Map<String, List<String>> headers, byte[] body, boolean truncated) {
        this.statusCode = statusCode;
        Map<String, List<String>> copy = new LinkedHashMap<>();
        if (headers != null) {
            for (Map.Entry<String, List<String>> entry : headers.entrySet()) {
                if (entry.getKey() != null && entry.getValue() != null) {
                    copy.put(entry.getKey(), List.copyOf(entry.getValue()));
                }
            }
        }
        this.headers = Collections.unmodifiableMap(copy);
        this.body = body == null ? new byte[0] : Arrays.copyOf(body, body.length);
        this.truncated = truncated;
    }

    public static TransportResponse of(int statusCode, String body) {
        return of(statusCode, Map.of(), body);
    }

    public static TransportResponse of(int statusCode, Map<String, String> singleHeaders, String body) {
        Map<String, List<String>> multi = new LinkedHashMap<>();
        if (singleHeaders != null) {
            for (Map.Entry<String, String> entry : singleHeaders.entrySet()) {
                if (entry.getKey() != null && entry.getValue() != null) {
                    multi.put(entry.getKey(), List.of(entry.getValue()));
                }
            }
        }
        byte[] bytes = body == null ? new byte[0] : body.getBytes(StandardCharsets.UTF_8);
        return new TransportResponse(statusCode, multi, bytes, false);
    }

    public int statusCode() {
        return statusCode;
    }

    public Map<String, List<String>> headers() {
        return headers;
    }

    public Optional<String> firstHeader(String name) {
        if (name == null) {
            return Optional.empty();
        }
        String target = name.toLowerCase(Locale.ROOT);
        for (Map.Entry<String, List<String>> entry : headers.entrySet()) {
            if (entry.getKey().toLowerCase(Locale.ROOT).equals(target) && !entry.getValue().isEmpty()) {
                return Optional.ofNullable(entry.getValue().get(0));
            }
        }
        return Optional.empty();
    }

    public byte[] body() {
        return Arrays.copyOf(body, body.length);
    }

    public String bodyUtf8() {
        return new String(body, StandardCharsets.UTF_8);
    }

    public boolean isTruncated() {
        return truncated;
    }
}
