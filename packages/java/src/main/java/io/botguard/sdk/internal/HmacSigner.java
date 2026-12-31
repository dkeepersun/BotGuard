package io.botguard.sdk.internal;

import java.nio.charset.StandardCharsets;
import java.security.InvalidKeyException;
import java.security.MessageDigest;
import java.security.NoSuchAlgorithmException;
import java.security.SecureRandom;
import java.util.Base64;
import javax.crypto.Mac;
import javax.crypto.spec.SecretKeySpec;

/**
 * Cryptographic helpers for {@code BG1-HMAC-SHA256} request signing and {@code bgi1} pre-signed
 * intent tickets.
 */
public final class HmacSigner {

    public static final String VERIFY_SCHEME = "BG1-HMAC-SHA256";
    public static final String INTENT_SCHEME = "BG1-INTENT-HMAC-SHA256";
    public static final String VERIFY_PATH = "/v1/verify";

    public static final String HEADER_SECRET_ID = "X-BG-Secret-Id";
    public static final String HEADER_TIMESTAMP = "X-BG-Timestamp";
    public static final String HEADER_NONCE = "X-BG-Nonce";
    public static final String HEADER_SIGNATURE = "X-BG-Signature";

    private static final SecureRandom RNG = new SecureRandom();
    private static final Base64.Encoder BASE64URL_NOPAD = Base64.getUrlEncoder().withoutPadding();
    private static final char[] HEX = "0123456789abcdef".toCharArray();

    private HmacSigner() {
    }

    /**
     * Computes lowercase 64-character hex SHA-256 of {@code data}.
     */
    public static String sha256Hex(byte[] data) {
        try {
            MessageDigest md = MessageDigest.getInstance("SHA-256");
            return toHex(md.digest(data));
        } catch (NoSuchAlgorithmException e) {
            throw new IllegalStateException("SHA-256 unavailable in JVM", e);
        }
    }

    /**
     * Builds the canonical {@code BG1-HMAC-SHA256} message string for a request.
     */
    public static String canonical(String method, String path, long timestamp, String nonce, byte[] rawBodyBytes) {
        return VERIFY_SCHEME + "\n"
                + method + "\n"
                + path + "\n"
                + timestamp + "\n"
                + nonce + "\n"
                + sha256Hex(rawBodyBytes);
    }

    /**
     * Builds the canonical {@code BG1-INTENT-HMAC-SHA256} message string for a {@code bgi1} intent ticket.
     */
    public static String intentCanonical(String appKey, String action, long exp, String intentHash) {
        return INTENT_SCHEME + "\n"
                + appKey + "\n"
                + action + "\n"
                + exp + "\n"
                + intentHash;
    }

    /**
     * Computes lowercase 64-character hex HMAC-SHA256 of UTF-8 {@code canonical} using {@code secretKeyBytes}.
     */
    public static String hmacSha256Hex(byte[] secretKeyBytes, String canonical) {
        try {
            Mac mac = Mac.getInstance("HmacSHA256");
            mac.init(new SecretKeySpec(secretKeyBytes, "HmacSHA256"));
            byte[] digest = mac.doFinal(canonical.getBytes(StandardCharsets.UTF_8));
            return toHex(digest);
        } catch (NoSuchAlgorithmException | InvalidKeyException e) {
            throw new IllegalStateException("HmacSHA256 unavailable or invalid key", e);
        }
    }

    /**
     * Constant-time verification of a 64-character lowercase hex HMAC-SHA256 signature.
     */
    public static boolean verifySignature(byte[] secretKeyBytes, String canonical, String signatureHex) {
        if (signatureHex == null || signatureHex.length() != 64) {
            return false;
        }
        for (int i = 0; i < 64; i++) {
            char c = signatureHex.charAt(i);
            if (!((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f'))) {
                return false;
            }
        }
        String expected = hmacSha256Hex(secretKeyBytes, canonical);
        return MessageDigest.isEqual(
                expected.getBytes(StandardCharsets.US_ASCII),
                signatureHex.getBytes(StandardCharsets.US_ASCII));
    }

    /**
     * Generates a fresh 32-character CSPRNG base64url nonce (24 random bytes).
     */
    public static String newNonce() {
        byte[] bytes = new byte[24];
        RNG.nextBytes(bytes);
        return BASE64URL_NOPAD.encodeToString(bytes);
    }

    /**
     * Encodes bytes as lowercase hexadecimal.
     */
    public static String toHex(byte[] bytes) {
        char[] out = new char[bytes.length * 2];
        for (int i = 0; i < bytes.length; i++) {
            int b = bytes[i] & 0xFF;
            out[i * 2] = HEX[b >>> 4];
            out[i * 2 + 1] = HEX[b & 0x0F];
        }
        return new String(out);
    }
}
