// PoW solver for sha256-target-v1 and argon2id-target-v1 (api/contract-v1.md).
// Pure functions so the same code runs in the Web Worker and in Node tests
// against shared fixtures.

import { argon2id, createArgon2idScratch, decodeChallengeSalt, validateArgon2idParams } from './argon2id.js';

export const ALGORITHM = 'sha256-target-v1';
export const ALGORITHM_ARGON2ID = 'argon2id-target-v1';

const encoder = new TextEncoder();
const FRAME_BUDGET_MS = 16;

// Yields to the browser rendering / input loop when main-thread PoW fallback
// runs past a 16 ms frame budget so animations and pointer drags never jank.
export function yieldToMain() {
  if (typeof globalThis.scheduler?.yield === 'function') {
    return globalThis.scheduler.yield();
  }
  if (typeof globalThis.MessageChannel === 'function') {
    return new Promise((resolve) => {
      const ch = new globalThis.MessageChannel();
      ch.port1.onmessage = () => {
        ch.port1.close();
        resolve();
      };
      ch.port2.postMessage(null);
    });
  }
  if (typeof setTimeout === 'function') {
    return new Promise((resolve) => setTimeout(resolve, 0));
  }
  return Promise.resolve();
}

function clockNow() {
  if (typeof globalThis.performance?.now === 'function') return globalThis.performance.now();
  if (typeof globalThis.Date?.now === 'function') return globalThis.Date.now();
  return 0;
}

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
  yieldMain = typeof globalThis.document !== 'undefined',
} = {}) {
  if (algorithm !== ALGORITHM && algorithm !== ALGORITHM_ARGON2ID) {
    throw new Error(`unsupported algorithm ${algorithm}`);
  }
  const target = hexToBytes(targetHex);
  let frameDeadline = yieldMain ? clockNow() + FRAME_BUDGET_MS : Infinity;
  if (algorithm === ALGORITHM_ARGON2ID) {
    const { memoryKiB, iterations } = validateArgon2idParams(params);
    const salt = decodeChallengeSalt(challengeId);
    if (shouldStop()) return null;
    // Allocate the memoryKiB * 256 Uint32Array arena once and reuse across nonces.
    const scratch = createArgon2idScratch(memoryKiB);
    for (let n = 0; ; n++) {
      if (n > 0) {
        if (yieldMain && clockNow() >= frameDeadline) {
          await yieldToMain();
          frameDeadline = clockNow() + FRAME_BUDGET_MS;
        } else {
          await Promise.resolve();
        }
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
      if (yieldMain && n > 0 && clockNow() >= frameDeadline) {
        await yieldToMain();
        frameDeadline = clockNow() + FRAME_BUDGET_MS;
      }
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
