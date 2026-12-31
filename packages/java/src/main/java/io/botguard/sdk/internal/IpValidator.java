package io.botguard.sdk.internal;

import java.util.ArrayList;
import java.util.List;

/**
 * Pure lexical IPv4 and IPv6 literal validator and normalizer.
 *
 * <p>Never invokes {@code InetAddress} so DNS resolution can never be triggered by caller or
 * untrusted request inputs.
 */
public final class IpValidator {

    public static final int MAX_IP_LENGTH = 64;

    private IpValidator() {
    }

    /**
     * Validates a strict bare IPv4 or IPv6 literal (1..64 ASCII characters, no port, no brackets,
     * no CIDR {@code /}, no {@code %zone} suffix, and no whitespace).
     */
    public static boolean isValidLiteral(String value) {
        if (value == null || value.isEmpty() || value.length() > MAX_IP_LENGTH) {
            return false;
        }
        for (int i = 0; i < value.length(); i++) {
            char c = value.charAt(i);
            if (c <= ' ' || c > 0x7E || c == '[' || c == ']' || c == '/' || c == '%') {
                return false;
            }
        }
        if (value.indexOf(':') >= 0) {
            return isValidIpv6(value);
        }
        return isValidIpv4(value);
    }

    /**
     * Validates a strict dotted-quad IPv4 literal without leading zeros.
     */
    public static boolean isValidIpv4(String s) {
        if (s == null || s.length() < 7 || s.length() > 15) {
            return false;
        }
        int octets = 0;
        int start = 0;
        int len = s.length();
        for (int i = 0; i <= len; i++) {
            if (i == len || s.charAt(i) == '.') {
                int segLen = i - start;
                if (segLen < 1 || segLen > 3) {
                    return false;
                }
                if (segLen > 1 && s.charAt(start) == '0') {
                    return false;
                }
                int val = 0;
                for (int j = start; j < i; j++) {
                    char c = s.charAt(j);
                    if (c < '0' || c > '9') {
                        return false;
                    }
                    val = val * 10 + (c - '0');
                }
                if (val > 255) {
                    return false;
                }
                octets++;
                start = i + 1;
            }
        }
        return octets == 4;
    }

    /**
     * Validates an RFC 4291 IPv6 literal (without {@code %zone} or brackets), including {@code ::}
     * compression and trailing IPv4-embedded notation (e.g. {@code ::ffff:203.0.113.5}).
     */
    public static boolean isValidIpv6(String s) {
        if (s == null || s.length() < 2 || s.length() > MAX_IP_LENGTH) {
            return false;
        }
        if (s.startsWith(":") && !s.startsWith("::")) {
            return false;
        }
        if (s.endsWith(":") && !s.endsWith("::")) {
            return false;
        }

        int doubleColon = s.indexOf("::");
        if (doubleColon >= 0) {
            if (s.indexOf("::", doubleColon + 2) >= 0) {
                return false;
            }
            String leftPart = s.substring(0, doubleColon);
            String rightPart = s.substring(doubleColon + 2);
            List<String> left = leftPart.isEmpty() ? List.of() : splitPreserveEmpty(leftPart, ':');
            List<String> right = rightPart.isEmpty() ? List.of() : splitPreserveEmpty(rightPart, ':');

            for (String seg : left) {
                if (!isHexGroup(seg)) {
                    return false;
                }
            }

            int rightGroups = 0;
            if (!right.isEmpty()) {
                int lastIdx = right.size() - 1;
                for (int i = 0; i < lastIdx; i++) {
                    if (!isHexGroup(right.get(i))) {
                        return false;
                    }
                    rightGroups++;
                }
                String last = right.get(lastIdx);
                if (last.indexOf('.') >= 0) {
                    if (!isValidIpv4(last)) {
                        return false;
                    }
                    rightGroups += 2;
                } else {
                    if (!isHexGroup(last)) {
                        return false;
                    }
                    rightGroups += 1;
                }
            }

            int totalExplicitGroups = left.size() + rightGroups;
            return totalExplicitGroups <= 7;
        }

        List<String> groups = splitPreserveEmpty(s, ':');
        if (groups.isEmpty()) {
            return false;
        }
        int lastIdx = groups.size() - 1;
        String last = groups.get(lastIdx);
        if (last.indexOf('.') >= 0) {
            if (groups.size() != 7) {
                return false;
            }
            for (int i = 0; i < 6; i++) {
                if (!isHexGroup(groups.get(i))) {
                    return false;
                }
            }
            return isValidIpv4(last);
        }

        if (groups.size() != 8) {
            return false;
        }
        for (String seg : groups) {
            if (!isHexGroup(seg)) {
                return false;
            }
        }
        return true;
    }

    /**
     * Cleans a Servlet/HTTP remote address (such as {@code 203.0.113.5:54321},
     * {@code [2001:db8::1]:8443}, {@code [2001:db8::1]}, or {@code fe80::1%eth0}) into a bare IP
     * literal, or {@code ""} when empty or unparseable. Never performs DNS resolution.
     */
    public static String normalizeClientIp(String raw) {
        if (raw == null) {
            return "";
        }
        String host = raw.trim();
        if (host.isEmpty() || host.indexOf(',') >= 0) {
            return "";
        }
        if (host.startsWith("[")) {
            int closeIdx = host.indexOf(']');
            if (closeIdx < 0) {
                return "";
            }
            String rest = host.substring(closeIdx + 1);
            if (!rest.isEmpty() && !isColonPort(rest)) {
                return "";
            }
            host = host.substring(1, closeIdx);
        } else {
            int firstColon = host.indexOf(':');
            int lastColon = host.lastIndexOf(':');
            if (firstColon > 0 && firstColon == lastColon && isColonPort(host.substring(firstColon))) {
                host = host.substring(0, firstColon);
            }
        }
        int zoneIdx = host.indexOf('%');
        if (zoneIdx >= 0) {
            host = host.substring(0, zoneIdx);
        }
        return isValidLiteral(host) ? host : "";
    }

    private static boolean isColonPort(String s) {
        if (s.length() < 2 || s.length() > 6 || s.charAt(0) != ':') {
            return false;
        }
        int port = 0;
        for (int i = 1; i < s.length(); i++) {
            char c = s.charAt(i);
            if (c < '0' || c > '9') {
                return false;
            }
            port = port * 10 + (c - '0');
        }
        return port <= 65535;
    }

    private static boolean isHexGroup(String seg) {
        int len = seg.length();
        if (len < 1 || len > 4) {
            return false;
        }
        for (int i = 0; i < len; i++) {
            char c = seg.charAt(i);
            boolean hex = (c >= '0' && c <= '9')
                    || (c >= 'a' && c <= 'f')
                    || (c >= 'A' && c <= 'F');
            if (!hex) {
                return false;
            }
        }
        return true;
    }

    private static List<String> splitPreserveEmpty(String s, char sep) {
        List<String> parts = new ArrayList<>(8);
        int start = 0;
        int len = s.length();
        for (int i = 0; i < len; i++) {
            if (s.charAt(i) == sep) {
                parts.add(s.substring(start, i));
                start = i + 1;
            }
        }
        parts.add(s.substring(start, len));
        return parts;
    }
}
