<?php

declare(strict_types=1);

/**
 * What an attacker's script does: solve sha256-target-v1 (or RFC 9106
 * argon2id-target-v1 via ext-sodium) outside any browser. It exists to show
 * honestly that PoW raises cost—and memory-hard Argon2id narrows GPU/ASIC
 * advantage—but does not by itself distinguish a human from a script.
 */
final class BotSolver
{
    /**
     * @param array{puzzles: int, target: string, memory_kib?: int, iterations?: int} $params
     * @return array{nonces: list<string>, attempts: int}
     */
    public static function solve(string $algorithm, string $challengeId, array $params): array
    {
        $target = hex2bin($params['target']);
        if ($target === false) {
            throw new RuntimeException('invalid target hex');
        }
        if ($algorithm === 'sha256-target-v1') {
            $nonces = [];
            $attempts = 0;
            for ($i = 0; $i < $params['puzzles']; $i++) {
                for ($n = 0; ; $n++) {
                    $attempts++;
                    $digest = hash('sha256', "BG1\n$algorithm\n$challengeId\n$i\n$n", true);
                    // Binary strcmp compares unsigned bytes: big-endian digest < target.
                    if (strcmp($digest, $target) < 0) {
                        $nonces[] = (string) $n;
                        break;
                    }
                }
            }
            return ['nonces' => $nonces, 'attempts' => $attempts];
        }
        if ($algorithm === 'argon2id-target-v1' && function_exists('sodium_crypto_pwhash')) {
            $salt = base64_decode(strtr($challengeId, '-_', '+/'), true);
            if ($salt === false || strlen($salt) !== SODIUM_CRYPTO_PWHASH_SALTBYTES) {
                throw new RuntimeException('invalid argon2id salt');
            }
            $memBytes = (int) ($params['memory_kib'] ?? 1024) * 1024;
            $iters = (int) ($params['iterations'] ?? 2);
            $nonces = [];
            $attempts = 0;
            for ($i = 0; $i < $params['puzzles']; $i++) {
                for ($n = 0; ; $n++) {
                    $attempts++;
                    $digest = sodium_crypto_pwhash(
                        32,
                        "BG1\n$algorithm\n$challengeId\n$i\n$n",
                        $salt,
                        $iters,
                        $memBytes,
                        SODIUM_CRYPTO_PWHASH_ALG_ARGON2ID13,
                    );
                    if (strcmp($digest, $target) < 0) {
                        $nonces[] = (string) $n;
                        break;
                    }
                }
            }
            return ['nonces' => $nonces, 'attempts' => $attempts];
        }
        throw new RuntimeException("unsupported algorithm $algorithm");
    }
}
