package io.botguard.sdk.internal;

import java.net.URI;
import java.net.URISyntaxException;
import java.util.Collection;
import java.util.Locale;
import java.util.regex.Pattern;

/**
 * Origin normalization and wildcard pattern matching mirroring {@code internal/domain.OriginMatches}.
 */
public final class OriginMatcher {

    public static final String ANY_ORIGIN = "*";
    private static final String WILDCARD_HOST = "://*.";
    private static final Pattern APP_ID_PATTERN = Pattern.compile("^[a-z0-9]+([._-][a-z0-9]+)*$");

    private OriginMatcher() {
    }

    /**
     * Normalizes a bare origin ({@code http(s)://host[:port]} or {@code app://<id>}) to lowercase
     * with default ports removed, or returns {@code null} if invalid.
     */
    public static String normalizeOrigin(String raw) {
        if (raw == null || raw.isEmpty() || "null".equalsIgnoreCase(raw) || raw.length() > 255) {
            return null;
        }
        String lower = raw.toLowerCase(Locale.ROOT);
        if (lower.startsWith("app://")) {
            String id = lower.substring("app://".length());
            if (id.endsWith("/")) {
                id = id.substring(0, id.length() - 1);
            }
            if (!APP_ID_PATTERN.matcher(id).matches()) {
                return null;
            }
            return "app://" + id;
        }

        final URI uri;
        try {
            uri = new URI(raw);
        } catch (URISyntaxException e) {
            return null;
        }
        if (uri.getRawUserInfo() != null || uri.getRawQuery() != null || uri.getRawFragment() != null
                || uri.isOpaque()) {
            return null;
        }
        String path = uri.getRawPath();
        if (path != null && !path.isEmpty() && !"/".equals(path)) {
            return null;
        }
        String scheme = uri.getScheme();
        if (scheme == null) {
            return null;
        }
        scheme = scheme.toLowerCase(Locale.ROOT);
        if (!"http".equals(scheme) && !"https".equals(scheme)) {
            return null;
        }
        String authority = uri.getRawAuthority();
        if (authority == null || authority.isEmpty() || authority.indexOf('@') >= 0) {
            return null;
        }
        String host = uri.getHost();
        if (host == null || host.isEmpty()) {
            return null;
        }
        host = host.toLowerCase(Locale.ROOT);
        // URI.getHost() keeps brackets around IPv6 literals, e.g. "[::1]".
        String bareHost = host.startsWith("[") && host.endsWith("]")
                ? host.substring(1, host.length() - 1)
                : host;
        if (bareHost.isEmpty()) {
            return null;
        }
        if (host.startsWith("[") && !IpValidator.isValidIpv6(bareHost)) {
            return null;
        }

        int port = uri.getPort();
        // Reject explicit empty port like "https://example.com:"
        int colonCheck = authority.lastIndexOf(':');
        int bracketClose = authority.lastIndexOf(']');
        if (colonCheck > bracketClose && port < 0) {
            return null;
        }
        if (("http".equals(scheme) && port == 80) || ("https".equals(scheme) && port == 443)) {
            port = -1;
        }

        String formattedHost = bareHost.indexOf(':') >= 0 ? "[" + bareHost + "]" : bareHost;
        if (port > 0) {
            if (port > 65535) {
                return null;
            }
            return scheme + "://" + formattedHost + ":" + port;
        }
        return scheme + "://" + formattedHost;
    }

    /**
     * Normalizes an origin pattern: {@code *}, an exact origin ({@code http(s)://host[:port]} or
     * {@code app://<id>}), or a multi-label subdomain wildcard ({@code http(s)://*.domain[:port]}).
     * Returns {@code null} if invalid.
     */
    public static String normalizePattern(String raw) {
        if (raw == null) {
            return null;
        }
        String trimmed = raw.trim();
        if (trimmed.isEmpty()) {
            return null;
        }
        if (ANY_ORIGIN.equals(trimmed)) {
            return ANY_ORIGIN;
        }
        if (trimmed.indexOf('*') < 0) {
            return normalizeOrigin(trimmed);
        }
        String lower = trimmed.toLowerCase(Locale.ROOT);
        int idx = lower.indexOf(WILDCARD_HOST);
        if (idx <= 0) {
            return null;
        }
        String scheme = lower.substring(0, idx);
        String rest = lower.substring(idx + WILDCARD_HOST.length());
        if (scheme.indexOf('*') >= 0 || rest.indexOf('*') >= 0 || rest.isEmpty()) {
            return null;
        }
        if (rest.startsWith(".") || rest.contains("..")) {
            return null;
        }
        String standIn = "wildcard.";
        String normalized = normalizeOrigin(scheme + "://" + standIn + rest);
        String expectedPrefix = scheme + "://" + standIn;
        if (normalized == null || normalized.startsWith("app://") || !normalized.startsWith(expectedPrefix)) {
            return null;
        }
        String domain = normalized.substring(expectedPrefix.length());
        int colon = domain.indexOf(':');
        String host = colon >= 0 ? domain.substring(0, colon) : domain;
        if (host.indexOf('.') < 0 || host.startsWith("[") || host.startsWith(".") || host.endsWith(".")) {
            return null;
        }
        return scheme + WILDCARD_HOST + domain;
    }

    /**
     * Matches a raw or normalized origin against a normalized pattern, mirroring
     * {@code domain.OriginMatches}.
     */
    public static boolean matches(String normalizedPattern, String rawOrigin) {
        String origin = normalizeOrigin(rawOrigin);
        if (origin == null || normalizedPattern == null) {
            return false;
        }
        if (ANY_ORIGIN.equals(normalizedPattern)) {
            return true;
        }
        int i = normalizedPattern.indexOf(WILDCARD_HOST);
        if (i < 0) {
            return normalizedPattern.equals(origin);
        }
        String prefix = normalizedPattern.substring(0, i + "://".length());
        String suffix = normalizedPattern.substring(i + WILDCARD_HOST.length() - 1); // starts with '.'
        return origin.length() > prefix.length() + suffix.length()
                && origin.startsWith(prefix)
                && origin.endsWith(suffix);
    }

    /**
     * Returns {@code true} if {@code rawOrigin} matches at least one pattern in
     * {@code normalizedPatterns}.
     */
    public static boolean matchesAny(Collection<String> normalizedPatterns, String rawOrigin) {
        String origin = normalizeOrigin(rawOrigin);
        if (origin == null) {
            return false;
        }
        for (String pattern : normalizedPatterns) {
            if (ANY_ORIGIN.equals(pattern)) {
                return true;
            }
            int i = pattern.indexOf(WILDCARD_HOST);
            if (i < 0) {
                if (pattern.equals(origin)) {
                    return true;
                }
                continue;
            }
            String prefix = pattern.substring(0, i + "://".length());
            String suffix = pattern.substring(i + WILDCARD_HOST.length() - 1);
            if (origin.length() > prefix.length() + suffix.length()
                    && origin.startsWith(prefix)
                    && origin.endsWith(suffix)) {
                return true;
            }
        }
        return false;
    }
}
