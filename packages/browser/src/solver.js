// PoW solver for sha256-target-v1 and argon2id-target-v1 (api/contract-v1.md).
// Pure functions so the same code runs in the Web Worker and in Node tests
// against shared fixtures.

import { argon2id, createArgon2idScratch, decodeChallengeSalt, validateArgon2idParams } from './argon2id.js';

export const ALGORITHM = 'sha256-target-v1';
export const ALGORITHM_ARGON2ID = 'argon2id-target-v1';

const encoder = new TextEncoder();

export function hexToBytes(hex) {
  if (!/^[0-9a-f]{64}$/.test(hex)) throw new Error('target must be 64 lowercase hex chars');
  const out = new Uint8Array(32);
  for (let i = 0; i < 32; i++) out[i] = parseInt(hex.slice(i * 2, i * 2 + 2), 16);
  return out;
}

export function proofInput(algorithm, challengeId, index, nonce) {
  return encoder.encode(`BG1\n${algorithm}\n${challengeId}\n${index}\n${nonce}`);
}

// Big-endian comparison: digest < target.
export function below(digest, target) {
  for (let i = 0; i < 32; i++) {
    if (digest[i] !== target[i]) return digest[i] < target[i];
  }
  return false;
}

async function sha256(bytes) {
  return new Uint8Array(await crypto.subtle.digest('SHA-256', bytes));
}

export async function check(algorithm, challengeId, index, nonce, target, params = null, scratch = null) {
  const targetBytes = typeof target === 'string' ? hexToBytes(target) : target;
  if (algorithm === ALGORITHM) {
    return below(await sha256(proofInput(algorithm, challengeId, index, nonce)), targetBytes);
  }
  if (algorithm === ALGORITHM_ARGON2ID) {
    const { memoryKiB, iterations } = validateArgon2idParams(params);
    const salt = decodeChallengeSalt(challengeId);
    const digest = argon2id(proofInput(algorithm, challengeId, index, nonce), salt, memoryKiB, iterations, scratch);
    return below(digest, targetBytes);
  }
  throw new Error(`unsupported algorithm ${algorithm}`);
}

// Finds the smallest valid nonce for one puzzle. shouldStop is polled so a
// reset or timeout can cancel; onAttempts reports progress in batches.
export async function solvePuzzle(algorithm, challengeId, index, targetHex, {
  params = null,
  shouldStop = () => false,
  onAttempts = () => {},
} = {}) {
  if (algorithm !== ALGORITHM && algorithm !== ALGORITHM_ARGON2ID) {
    throw new Error(`unsupported algorithm ${algorithm}`);
  }
  const target = hexToBytes(targetHex);
  if (algorithm === ALGORITHM_ARGON2ID) {
    const { memoryKiB, iterations } = validateArgon2idParams(params);
    const salt = decodeChallengeSalt(challengeId);
    if (shouldStop()) return null;
    // Allocate the memoryKiB * 256 Uint32Array arena once and reuse across nonces.
    const scratch = createArgon2idScratch(memoryKiB);
    for (let n = 0; ; n++) {
      if (n > 0) {
        await Promise.resolve();
        if (shouldStop()) return null;
      }
      const nonce = String(n);
      const digest = argon2id(proofInput(algorithm, challengeId, index, nonce), salt, memoryKiB, iterations, scratch);
      onAttempts(1);
      if (below(digest, target)) {
        return { nonce, attempts: n + 1 };
      }
      if (shouldStop()) return null;
    }
  }

  let reported = 0;
  for (let n = 0; ; n++) {
    if ((n & 255) === 0) {
      if (shouldStop()) return null;
      onAttempts(n - reported);
      reported = n;
    }
    if (await check(algorithm, challengeId, index, String(n), target)) {
      onAttempts(n + 1 - reported);
      return { nonce: String(n), attempts: n + 1 };
    }
  }
}
