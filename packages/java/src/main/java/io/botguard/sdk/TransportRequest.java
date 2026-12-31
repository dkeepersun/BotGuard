package io.botguard.sdk;

import java.net.URI;
import java.nio.charset.StandardCharsets;
import java.time.Duration;
import java.util.Arrays;
import java.util.Collections;
import java.util.LinkedHashMap;
import java.util.Map;
import java.util.Objects;

/**
 * Immutable HTTP request passed to a {@link Transport}.
 */
public final class TransportRequest {

    private final URI uri;
    private final String method;
    private final Map<String, String> headers;
    private final byte[] body;
    private final Duration timeout;

    public TransportRequest(
            URI uri, String method, Map<String, String> headers, byte[] body, Duration timeout) {
        this.uri = Objects.requireNonNull(uri, "uri");
        this.method = Objects.requireNonNull(method, "method");
        this.headers = Collections.unmodifiableMap(new LinkedHashMap<>(Objects.requireNonNull(headers, "headers")));
        this.body = Arrays.copyOf(Objects.requireNonNull(body, "body"), body.length);
        this.timeout = Objects.requireNonNull(timeout, "timeout");
    }

    public URI uri() {
        return uri;
    }

    public String url() {
        return uri.toString();
    }

    public String method() {
        return method;
    }

    public Map<String, String> headers() {
        return headers;
    }

    public String header(String name) {
        if (name == null) {
            return null;
        }
        String direct = headers.get(name);
        if (direct != null) {
            return direct;
        }
        for (Map.Entry<String, String> entry : headers.entrySet()) {
            if (name.equalsIgnoreCase(entry.getKey())) {
                return entry.getValue();
            }
        }
        return null;
    }

    public byte[] body() {
        return Arrays.copyOf(body, body.length);
    }

    public String bodyUtf8() {
        return new String(body, StandardCharsets.UTF_8);
    }

    public Duration timeout() {
        return timeout;
    }
}
