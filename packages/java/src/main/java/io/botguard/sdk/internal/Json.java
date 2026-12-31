package io.botguard.sdk.internal;

import java.math.BigDecimal;
import java.math.BigInteger;
import java.util.ArrayList;
import java.util.Collections;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;

/**
 * Zero-dependency RFC 8259 JSON parser and serializer.
 */
public final class Json {

    private static final int MAX_DEPTH = 128;
    private static final char[] HEX = "0123456789abcdef".toCharArray();

    private Json() {
    }

    /**
     * Signals malformed RFC 8259 JSON input.
     */
    public static final class JsonException extends RuntimeException {
        private static final long serialVersionUID = 1L;

        public JsonException(String message) {
            super(message);
        }

        public JsonException(String message, Throwable cause) {
            super(message, cause);
        }
    }

    /**
     * Parses an RFC 8259 JSON text into {@link Map}, {@link List}, {@link String},
     * {@link Long}, {@link BigInteger}, {@link Double}, {@link Boolean}, or {@code null}.
     */
    public static Object parse(String json) {
        if (json == null) {
            throw new JsonException("JSON input must not be null");
        }
        Parser p = new Parser(json);
        p.skipWhitespace();
        if (p.eof()) {
            throw new JsonException("Empty JSON input");
        }
        Object value = p.readValue(0);
        p.skipWhitespace();
        if (!p.eof()) {
            throw p.error("Unexpected trailing character");
        }
        return value;
    }

    /**
     * Parses a JSON object (`{...}`) into an immutable-key-ordered {@link Map}.
     */
    public static Map<String, Object> parseObject(String json) {
        Object parsed = parse(json);
        if (!(parsed instanceof Map<?, ?> rawMap)) {
            throw new JsonException("Expected JSON object at root");
        }
        return asStringMap(rawMap);
    }

    /**
     * Safely converts an arbitrary {@link Map} produced by {@link #parse(String)} to a typed
     * {@code Map<String, Object>}.
     */
    public static Map<String, Object> asStringMap(Map<?, ?> rawMap) {
        Map<String, Object> out = new LinkedHashMap<>(rawMap.size());
        for (Map.Entry<?, ?> entry : rawMap.entrySet()) {
            if (!(entry.getKey() instanceof String key)) {
                throw new JsonException("JSON object key is not a String");
            }
            out.put(key, entry.getValue());
        }
        return Collections.unmodifiableMap(out);
    }

    /**
     * Serializes a Java value ({@code null}, {@link Boolean}, {@link Number}, {@link CharSequence},
     * {@link Map}, {@link Iterable}, or {@code Object[]}) to compact RFC 8259 JSON.
     */
    public static String stringify(Object value) {
        StringBuilder sb = new StringBuilder(128);
        writeValue(sb, value, 0);
        return sb.toString();
    }

    private static void writeValue(StringBuilder sb, Object value, int depth) {
        if (depth > MAX_DEPTH) {
            throw new IllegalArgumentException("JSON nesting exceeds maximum depth");
        }
        if (value == null) {
            sb.append("null");
            return;
        }
        if (value instanceof Boolean b) {
            sb.append(b.booleanValue() ? "true" : "false");
            return;
        }
        if (value instanceof Integer || value instanceof Long || value instanceof Short
                || value instanceof Byte || value instanceof BigInteger) {
            sb.append(value.toString());
            return;
        }
        if (value instanceof Double d) {
            if (d.isNaN() || d.isInfinite()) {
                throw new IllegalArgumentException("Non-finite Double cannot be serialized to JSON");
            }
            sb.append(d.toString());
            return;
        }
        if (value instanceof Float f) {
            if (f.isNaN() || f.isInfinite()) {
                throw new IllegalArgumentException("Non-finite Float cannot be serialized to JSON");
            }
            sb.append(f.toString());
            return;
        }
        if (value instanceof BigDecimal bd) {
            sb.append(bd.toString());
            return;
        }
        if (value instanceof Number n) {
            double dv = n.doubleValue();
            if (Double.isNaN(dv) || Double.isInfinite(dv)) {
                throw new IllegalArgumentException("Non-finite Number cannot be serialized to JSON");
            }
            sb.append(n.toString());
            return;
        }
        if (value instanceof CharSequence cs) {
            writeString(sb, cs);
            return;
        }
        if (value instanceof Map<?, ?> map) {
            sb.append('{');
            boolean first = true;
            for (Map.Entry<?, ?> entry : map.entrySet()) {
                if (!(entry.getKey() instanceof CharSequence key)) {
                    throw new IllegalArgumentException("JSON object keys must be strings");
                }
                if (!first) {
                    sb.append(',');
                }
                first = false;
                writeString(sb, key);
                sb.append(':');
                writeValue(sb, entry.getValue(), depth + 1);
            }
            sb.append('}');
            return;
        }
        if (value instanceof Iterable<?> iterable) {
            sb.append('[');
            boolean first = true;
            for (Object elem : iterable) {
                if (!first) {
                    sb.append(',');
                }
                first = false;
                writeValue(sb, elem, depth + 1);
            }
            sb.append(']');
            return;
        }
        if (value instanceof Object[] array) {
            sb.append('[');
            for (int i = 0; i < array.length; i++) {
                if (i > 0) {
                    sb.append(',');
                }
                writeValue(sb, array[i], depth + 1);
            }
            sb.append(']');
            return;
        }
        throw new IllegalArgumentException("Unsupported JSON value type: " + value.getClass().getName());
    }

    private static void writeString(StringBuilder sb, CharSequence s) {
        sb.append('"');
        int len = s.length();
        for (int i = 0; i < len; i++) {
            char c = s.charAt(i);
            switch (c) {
                case '"' -> sb.append("\\\"");
                case '\\' -> sb.append("\\\\");
                case '\b' -> sb.append("\\b");
                case '\f' -> sb.append("\\f");
                case '\n' -> sb.append("\\n");
                case '\r' -> sb.append("\\r");
                case '\t' -> sb.append("\\t");
                default -> {
                    if (c < 0x20) {
                        sb.append("\\u00");
                        sb.append(HEX[(c >>> 4) & 0x0F]);
                        sb.append(HEX[c & 0x0F]);
                    } else if (Character.isHighSurrogate(c)) {
                        if (i + 1 >= len || !Character.isLowSurrogate(s.charAt(i + 1))) {
                            throw new IllegalArgumentException("Unpaired high UTF-16 surrogate in string");
                        }
                        sb.append(c);
                        sb.append(s.charAt(++i));
                    } else if (Character.isLowSurrogate(c)) {
                        throw new IllegalArgumentException("Unpaired low UTF-16 surrogate in string");
                    } else {
                        sb.append(c);
                    }
                }
            }
        }
        sb.append('"');
    }

    private static final class Parser {
        private final String s;
        private final int len;
        private int pos;

        Parser(String s) {
            this.s = s;
            this.len = s.length();
            this.pos = 0;
        }

        boolean eof() {
            return pos >= len;
        }

        void skipWhitespace() {
            while (pos < len) {
                char c = s.charAt(pos);
                if (c == ' ' || c == '\t' || c == '\n' || c == '\r') {
                    pos++;
                } else {
                    break;
                }
            }
        }

        Object readValue(int depth) {
            if (depth > MAX_DEPTH) {
                throw error("Maximum JSON nesting depth exceeded");
            }
            skipWhitespace();
            if (eof()) {
                throw error("Unexpected end of JSON input");
            }
            char c = s.charAt(pos);
            return switch (c) {
                case '{' -> readObject(depth + 1);
                case '[' -> readArray(depth + 1);
                case '"' -> readString();
                case 't' -> readLiteral("true", Boolean.TRUE);
                case 'f' -> readLiteral("false", Boolean.FALSE);
                case 'n' -> readLiteral("null", null);
                default -> {
                    if (c == '-' || (c >= '0' && c <= '9')) {
                        yield readNumber();
                    }
                    throw error("Unexpected character '" + c + "'");
                }
            };
        }

        Map<String, Object> readObject(int depth) {
            pos++; // '{'
            skipWhitespace();
            Map<String, Object> map = new LinkedHashMap<>();
            if (!eof() && s.charAt(pos) == '}') {
                pos++;
                return Collections.unmodifiableMap(map);
            }
            while (true) {
                skipWhitespace();
                if (eof() || s.charAt(pos) != '"') {
                    throw error("Expected string key in JSON object");
                }
                String key = readString();
                skipWhitespace();
                if (eof() || s.charAt(pos) != ':') {
                    throw error("Expected ':' after object key");
                }
                pos++; // ':'
                Object value = readValue(depth);
                map.put(key, value);
                skipWhitespace();
                if (eof()) {
                    throw error("Unterminated JSON object");
                }
                char next = s.charAt(pos);
                if (next == '}') {
                    pos++;
                    return Collections.unmodifiableMap(map);
                }
                if (next != ',') {
                    throw error("Expected ',' or '}' in JSON object");
                }
                pos++; // ','
            }
        }

        List<Object> readArray(int depth) {
            pos++; // '['
            skipWhitespace();
            List<Object> list = new ArrayList<>();
            if (!eof() && s.charAt(pos) == ']') {
                pos++;
                return Collections.unmodifiableList(list);
            }
            while (true) {
                Object elem = readValue(depth);
                list.add(elem);
                skipWhitespace();
                if (eof()) {
                    throw error("Unterminated JSON array");
                }
                char next = s.charAt(pos);
                if (next == ']') {
                    pos++;
                    return Collections.unmodifiableList(list);
                }
                if (next != ',') {
                    throw error("Expected ',' or ']' in JSON array");
                }
                pos++; // ','
            }
        }

        String readString() {
            pos++; // opening '"'
            StringBuilder sb = new StringBuilder();
            while (pos < len) {
                char c = s.charAt(pos++);
                if (c == '"') {
                    return sb.toString();
                }
                if (c < 0x20) {
                    throw error("Unescaped control character in JSON string");
                }
                if (c != '\\') {
                    if (Character.isHighSurrogate(c)) {
                        if (pos >= len || !Character.isLowSurrogate(s.charAt(pos))) {
                            throw error("Unpaired high surrogate in JSON string");
                        }
                        sb.append(c);
                        sb.append(s.charAt(pos++));
                    } else if (Character.isLowSurrogate(c)) {
                        throw error("Unpaired low surrogate in JSON string");
                    } else {
                        sb.append(c);
                    }
                    continue;
                }
                if (pos >= len) {
                    throw error("Unterminated escape sequence in JSON string");
                }
                char esc = s.charAt(pos++);
                switch (esc) {
                    case '"' -> sb.append('"');
                    case '\\' -> sb.append('\\');
                    case '/' -> sb.append('/');
                    case 'b' -> sb.append('\b');
                    case 'f' -> sb.append('\f');
                    case 'n' -> sb.append('\n');
                    case 'r' -> sb.append('\r');
                    case 't' -> sb.append('\t');
                    case 'u' -> {
                        char unit = readHexQuad();
                        if (Character.isHighSurrogate(unit)) {
                            if (pos + 1 >= len || s.charAt(pos) != '\\' || s.charAt(pos + 1) != 'u') {
                                throw error("Unpaired high surrogate escape in JSON string");
                            }
                            pos += 2; // consume backslash + 'u'
                            char low = readHexQuad();
                            if (!Character.isLowSurrogate(low)) {
                                throw error("Expected low surrogate escape after high surrogate");
                            }
                            sb.appendCodePoint(Character.toCodePoint(unit, low));
                        } else if (Character.isLowSurrogate(unit)) {
                            throw error("Unpaired low surrogate escape in JSON string");
                        } else {
                            sb.append(unit);
                        }
                    }
                    default -> throw error("Invalid escape sequence '\\" + esc + "'");
                }
            }
            throw error("Unterminated JSON string");
        }

        char readHexQuad() {
            if (pos + 4 > len) {
                throw error("Incomplete \\uXXXX escape in JSON string");
            }
            int code = 0;
            for (int i = 0; i < 4; i++) {
                char h = s.charAt(pos++);
                int digit = hexDigit(h);
                if (digit < 0) {
                    throw error("Invalid hex digit in \\uXXXX escape");
                }
                code = (code << 4) | digit;
            }
            return (char) code;
        }

        Object readLiteral(String expected, Object value) {
            int elen = expected.length();
            if (pos + elen > len || !s.regionMatches(pos, expected, 0, elen)) {
                throw error("Expected '" + expected + "'");
            }
            pos += elen;
            return value;
        }

        Number readNumber() {
            int start = pos;
            if (s.charAt(pos) == '-') {
                pos++;
                if (pos >= len) {
                    throw error("Invalid number '-'");
                }
            }
            char first = s.charAt(pos);
            if (first == '0') {
                pos++;
                if (pos < len) {
                    char afterZero = s.charAt(pos);
                    if (afterZero >= '0' && afterZero <= '9') {
                        throw error("Leading zeros are not allowed in JSON numbers");
                    }
                }
            } else if (first >= '1' && first <= '9') {
                pos++;
                while (pos < len && s.charAt(pos) >= '0' && s.charAt(pos) <= '9') {
                    pos++;
                }
            } else {
                throw error("Invalid JSON number");
            }

            boolean isFloat = false;
            if (pos < len && s.charAt(pos) == '.') {
                isFloat = true;
                pos++;
                if (pos >= len || s.charAt(pos) < '0' || s.charAt(pos) > '9') {
                    throw error("Expected digit after decimal point in JSON number");
                }
                while (pos < len && s.charAt(pos) >= '0' && s.charAt(pos) <= '9') {
                    pos++;
                }
            }

            if (pos < len && (s.charAt(pos) == 'e' || s.charAt(pos) == 'E')) {
                isFloat = true;
                pos++;
                if (pos < len && (s.charAt(pos) == '+' || s.charAt(pos) == '-')) {
                    pos++;
                }
                if (pos >= len || s.charAt(pos) < '0' || s.charAt(pos) > '9') {
                    throw error("Expected digit in exponent of JSON number");
                }
                while (pos < len && s.charAt(pos) >= '0' && s.charAt(pos) <= '9') {
                    pos++;
                }
            }

            String token = s.substring(start, pos);
            try {
                if (!isFloat) {
                    try {
                        return Long.valueOf(token);
                    } catch (NumberFormatException overflow) {
                        return new BigInteger(token);
                    }
                }
                double d = Double.parseDouble(token);
                if (Double.isInfinite(d) || Double.isNaN(d)) {
                    return new BigDecimal(token);
                }
                return Double.valueOf(d);
            } catch (NumberFormatException ex) {
                throw new JsonException("Malformed JSON number: " + token, ex);
            }
        }

        JsonException error(String msg) {
            return new JsonException(msg + " at offset " + pos);
        }

        private static int hexDigit(char c) {
            if (c >= '0' && c <= '9') {
                return c - '0';
            }
            if (c >= 'a' && c <= 'f') {
                return c - 'a' + 10;
            }
            if (c >= 'A' && c <= 'F') {
                return c - 'A' + 10;
            }
            return -1;
        }
    }
}
