// Pure zero-dependency RFC 9106 Argon2id (v=0x13, y=2) and RFC 7693 BLAKE2b
// using Uint32Array (lo, hi) 64-bit word pairs (no BigInt, ES2017-clean).

export const MIN_MEMORY_KIB = 64;
export const MAX_MEMORY_KIB = 65536;
export const MIN_ITERATIONS = 1;
export const MAX_ITERATIONS = 16;
export const SALT_BYTES = 16;
export const TAG_BYTES = 32;

const TWO32 = 4294967296;
const BLOCK_WORDS_U64 = 128;
const BLOCK_WORDS_U32 = 256; // 1024 bytes = 128 * (lo, hi) uint32 pairs

// BLAKE2b IV as [lo0, hi0, lo1, hi1, ..., lo7, hi7].
const BLAKE2B_IV = new Uint32Array([
  0xf3bcc908, 0x6a09e667,
  0x84caa73b, 0xbb67ae85,
  0xfe94f82b, 0x3c6ef372,
  0x5f1d36f1, 0xa54ff53a,
  0xade682d1, 0x510e527f,
  0x2b3e6c1f, 0x9b05688c,
  0xfb41bd6b, 0x1f83d9ab,
  0x137e2179, 0x5be0cd19,
]);

const BLAKE2B_SIGMA = [
  [0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15],
  [14, 10, 4, 8, 9, 15, 13, 6, 1, 12, 0, 2, 11, 7, 5, 3],
  [11, 8, 12, 0, 5, 2, 15, 13, 10, 14, 3, 6, 7, 1, 9, 4],
  [7, 9, 3, 1, 13, 12, 11, 14, 2, 6, 5, 10, 4, 0, 15, 8],
  [9, 0, 5, 7, 2, 4, 10, 15, 14, 1, 11, 12, 6, 8, 3, 13],
  [2, 12, 6, 10, 0, 11, 8, 3, 4, 13, 7, 5, 15, 14, 1, 9],
  [12, 5, 1, 15, 14, 13, 4, 10, 0, 7, 6, 3, 9, 2, 8, 11],
  [13, 11, 7, 14, 12, 1, 3, 9, 5, 0, 15, 4, 8, 6, 2, 10],
  [6, 15, 14, 9, 11, 3, 0, 8, 12, 2, 13, 7, 1, 4, 10, 5],
  [10, 2, 8, 4, 7, 6, 1, 5, 15, 11, 9, 14, 3, 12, 13, 0],
];

const B64URL = 'ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_';
const B64URL_LUT = new Int16Array(128).fill(-1);
for (let i = 0; i < B64URL.length; i++) B64URL_LUT[B64URL.charCodeAt(i)] = i;

/** Decodes a 22-char raw base64url challenge_id into its 16 salt bytes. */
export function decodeChallengeSalt(challengeId) {
  if (typeof challengeId !== 'string' || challengeId.length !== 22) {
    throw new Error('argon2id challenge_id must decode to 16 raw base64url bytes');
  }
  const vals = new Uint8Array(22);
  for (let i = 0; i < 22; i++) {
    const code = challengeId.charCodeAt(i);
    const v = code < 128 ? B64URL_LUT[code] : -1;
    if (v < 0) throw new Error('argon2id challenge_id must decode to 16 raw base64url bytes');
    vals[i] = v;
  }
  const out = new Uint8Array(SALT_BYTES);
  let o = 0;
  for (let i = 0; i < 20; i += 4) {
    const n = (vals[i] << 18) | (vals[i + 1] << 12) | (vals[i + 2] << 6) | vals[i + 3];
    out[o++] = (n >>> 16) & 0xff;
    out[o++] = (n >>> 8) & 0xff;
    out[o++] = n & 0xff;
  }
  out[15] = ((vals[20] << 2) | (vals[21] >>> 4)) & 0xff;
  return out;
}

/** Validates PoW Argon2id cost parameters. */
export function validateArgon2idParams(params) {
  if (!params || typeof params !== 'object') throw new Error('missing argon2id params');
  const mem = params.memory_kib;
  const it = params.iterations;
  if (!Number.isInteger(mem) || mem < MIN_MEMORY_KIB || mem > MAX_MEMORY_KIB || (mem & 3) !== 0) {
    throw new Error('invalid argon2id memory_kib');
  }
  if (!Number.isInteger(it) || it < MIN_ITERATIONS || it > MAX_ITERATIONS) {
    throw new Error('invalid argon2id iterations');
  }
  return { memoryKiB: mem, iterations: it };
}

/** Allocates a reusable Argon2id scratch workspace for memoryKiB KiB. */
export function createArgon2idScratch(memoryKiB) {
  return {
    arena: new Uint32Array(memoryKiB * BLOCK_WORDS_U32),
    r: new Uint32Array(BLOCK_WORDS_U32),
    z: new Uint32Array(BLOCK_WORDS_U32),
    input: new Uint32Array(BLOCK_WORDS_U32),
    addr: new Uint32Array(BLOCK_WORDS_U32),
    tmp: new Uint32Array(BLOCK_WORDS_U32),
    zero: new Uint32Array(BLOCK_WORDS_U32),
    rawBlock: new Uint8Array(1024),
  };
}

function blake2bG(v, a, b, c, d, ix, iy, m) {
  const a2 = a << 1, b2 = b << 1, c2 = c << 1, d2 = d << 1;
  const ix2 = ix << 1, iy2 = iy << 1;
  let al = v[a2], ah = v[a2 + 1];
  let bl = v[b2], bh = v[b2 + 1];
  let cl = v[c2], ch = v[c2 + 1];
  let dl = v[d2], dh = v[d2 + 1];

  let s = al + bl + m[ix2];
  al = s >>> 0;
  ah = (ah + bh + m[ix2 + 1] + ((s / TWO32) | 0)) >>> 0;

  let xl = dl ^ al, xh = dh ^ ah;
  dl = xh >>> 0;
  dh = xl >>> 0;

  s = cl + dl;
  cl = s >>> 0;
  ch = (ch + dh + ((s / TWO32) | 0)) >>> 0;

  xl = bl ^ cl; xh = bh ^ ch;
  bl = ((xl >>> 24) | (xh << 8)) >>> 0;
  bh = ((xh >>> 24) | (xl << 8)) >>> 0;

  s = al + bl + m[iy2];
  al = s >>> 0;
  ah = (ah + bh + m[iy2 + 1] + ((s / TWO32) | 0)) >>> 0;

  xl = dl ^ al; xh = dh ^ ah;
  dl = ((xl >>> 16) | (xh << 16)) >>> 0;
  dh = ((xh >>> 16) | (xl << 16)) >>> 0;

  s = cl + dl;
  cl = s >>> 0;
  ch = (ch + dh + ((s / TWO32) | 0)) >>> 0;

  xl = bl ^ cl; xh = bh ^ ch;
  bl = ((xl << 1) | (xh >>> 31)) >>> 0;
  bh = ((xh << 1) | (xl >>> 31)) >>> 0;

  v[a2] = al; v[a2 + 1] = ah;
  v[b2] = bl; v[b2 + 1] = bh;
  v[c2] = cl; v[c2 + 1] = ch;
  v[d2] = dl; v[d2 + 1] = dh;
}

const b2V = new Uint32Array(32);
const b2M = new Uint32Array(32);

function blake2bCompress(h, block, tLo, tHi, last) {
  for (let i = 0; i < 32; i++) {
    const off = i << 2;
    b2M[i] = (block[off] | (block[off + 1] << 8) | (block[off + 2] << 16) | (block[off + 3] << 24)) >>> 0;
  }
  for (let i = 0; i < 16; i++) {
    b2V[i] = h[i];
    b2V[i + 16] = BLAKE2B_IV[i];
  }
  b2V[24] = (b2V[24] ^ tLo) >>> 0;
  b2V[25] = (b2V[25] ^ tHi) >>> 0;
  if (last) {
    b2V[28] = (b2V[28] ^ 0xffffffff) >>> 0;
    b2V[29] = (b2V[29] ^ 0xffffffff) >>> 0;
  }
  for (let round = 0; round < 12; round++) {
    const s = BLAKE2B_SIGMA[round % 10];
    blake2bG(b2V, 0, 4, 8, 12, s[0], s[1], b2M);
    blake2bG(b2V, 1, 5, 9, 13, s[2], s[3], b2M);
    blake2bG(b2V, 2, 6, 10, 14, s[4], s[5], b2M);
    blake2bG(b2V, 3, 7, 11, 15, s[6], s[7], b2M);
    blake2bG(b2V, 0, 5, 10, 15, s[8], s[9], b2M);
    blake2bG(b2V, 1, 6, 11, 12, s[10], s[11], b2M);
    blake2bG(b2V, 2, 7, 8, 13, s[12], s[13], b2M);
    blake2bG(b2V, 3, 4, 9, 14, s[14], s[15], b2M);
  }
  for (let i = 0; i < 16; i++) {
    h[i] = (h[i] ^ b2V[i] ^ b2V[i + 16]) >>> 0;
  }
}

function createBlake2b(outLen) {
  const h = new Uint32Array(BLAKE2B_IV);
  h[0] = (h[0] ^ 0x01010000 ^ outLen) >>> 0;
  const buf = new Uint8Array(128);
  const le = new Uint8Array(4);
  let bufLen = 0;
  let tLo = 0;
  let tHi = 0;
  const addCount = (n) => {
    const sum = tLo + n;
    tLo = sum >>> 0;
    tHi = (tHi + ((sum / TWO32) | 0)) >>> 0;
  };
  return {
    write(bytes) {
      let off = 0;
      let rem = bytes.length;
      while (rem > 0) {
        if (bufLen === 128) {
          addCount(128);
          blake2bCompress(h, buf, tLo, tHi, false);
          bufLen = 0;
        }
        const take = rem < 128 - bufLen ? rem : 128 - bufLen;
        buf.set(bytes.subarray(off, off + take), bufLen);
        bufLen += take;
        off += take;
        rem -= take;
      }
    },
    writeLE32(val) {
      le[0] = val & 0xff;
      le[1] = (val >>> 8) & 0xff;
      le[2] = (val >>> 16) & 0xff;
      le[3] = (val >>> 24) & 0xff;
      this.write(le);
    },
    sum(out, dstOff = 0) {
      addCount(bufLen);
      buf.fill(0, bufLen);
      blake2bCompress(h, buf, tLo, tHi, true);
      for (let i = 0; i < outLen; i++) {
        out[dstOff + i] = (h[i >>> 2] >>> ((i & 3) << 3)) & 0xff;
      }
    },
  };
}

function blake2bSum(out, dstOff, input, outLen) {
  const st = createBlake2b(outLen);
  st.write(input);
  st.sum(out, dstOff);
}

// RFC 9106 §3.3 variable-length hash H'^T(input) writing out.length = T bytes.
function blake2bLong(out, input) {
  const outLen = out.length;
  if (outLen <= 64) {
    const st = createBlake2b(outLen);
    st.writeLE32(outLen);
    st.write(input);
    st.sum(out, 0);
    return;
  }
  const r = (((outLen + 31) / 32) | 0) - 2;
  const v = new Uint8Array(64);
  const st = createBlake2b(64);
  st.writeLE32(outLen);
  st.write(input);
  st.sum(v, 0);
  out.set(v.subarray(0, 32), 0);
  let pos = 32;
  for (let i = 1; i < r; i++) {
    blake2bSum(v, 0, v, 64);
    out.set(v.subarray(0, 32), pos);
    pos += 32;
  }
  blake2bSum(out, pos, v, outLen - pos);
}

// Exact high 32 bits of unsigned 32-bit u * v without BigInt or float53 loss.
function mul32Hi(u, v) {
  const u0 = u & 0xffff, u1 = u >>> 16;
  const v0 = v & 0xffff, v1 = v >>> 16;
  const w0 = Math.imul(u0, v0) >>> 0;
  const t = (Math.imul(u1, v0) >>> 0) + (w0 >>> 16);
  const w1 = (t & 0xffff) + (Math.imul(u0, v1) >>> 0);
  return (Math.imul(u1, v1) + (t >>> 16) + (w1 >>> 16)) >>> 0;
}

// Argon2 GB round on 4 words in Z at uint32 offsets (a, b, c, d).
function gbInPlace(z, a, b, c, d) {
  let al = z[a], ah = z[a + 1];
  let bl = z[b], bh = z[b + 1];
  let cl = z[c], ch = z[c + 1];
  let dl = z[d], dh = z[d + 1];

  // a = a + b + 2 * lo32(a) * lo32(b)
  let pLo = Math.imul(al, bl) >>> 0;
  let pHi = mul32Hi(al, bl);
  let mLo = (pLo << 1) >>> 0;
  let mHi = ((pHi << 1) | (pLo >>> 31)) >>> 0;
  let s = al + bl + mLo;
  al = s >>> 0;
  ah = (ah + bh + mHi + ((s / TWO32) | 0)) >>> 0;

  // d = rotr64(d ^ a, 32)
  let xl = dl ^ al, xh = dh ^ ah;
  dl = xh >>> 0;
  dh = xl >>> 0;

  // c = c + d + 2 * lo32(c) * lo32(d)
  pLo = Math.imul(cl, dl) >>> 0;
  pHi = mul32Hi(cl, dl);
  mLo = (pLo << 1) >>> 0;
  mHi = ((pHi << 1) | (pLo >>> 31)) >>> 0;
  s = cl + dl + mLo;
  cl = s >>> 0;
  ch = (ch + dh + mHi + ((s / TWO32) | 0)) >>> 0;

  // b = rotr64(b ^ c, 24)
  xl = bl ^ cl; xh = bh ^ ch;
  bl = ((xl >>> 24) | (xh << 8)) >>> 0;
  bh = ((xh >>> 24) | (xl << 8)) >>> 0;

  // a = a + b + 2 * lo32(a) * lo32(b)
  pLo = Math.imul(al, bl) >>> 0;
  pHi = mul32Hi(al, bl);
  mLo = (pLo << 1) >>> 0;
  mHi = ((pHi << 1) | (pLo >>> 31)) >>> 0;
  s = al + bl + mLo;
  al = s >>> 0;
  ah = (ah + bh + mHi + ((s / TWO32) | 0)) >>> 0;

  // d = rotr64(d ^ a, 16)
  xl = dl ^ al; xh = dh ^ ah;
  dl = ((xl >>> 16) | (xh << 16)) >>> 0;
  dh = ((xh >>> 16) | (xl << 16)) >>> 0;

  // c = c + d + 2 * lo32(c) * lo32(d)
  pLo = Math.imul(cl, dl) >>> 0;
  pHi = mul32Hi(cl, dl);
  mLo = (pLo << 1) >>> 0;
  mHi = ((pHi << 1) | (pLo >>> 31)) >>> 0;
  s = cl + dl + mLo;
  cl = s >>> 0;
  ch = (ch + dh + mHi + ((s / TWO32) | 0)) >>> 0;

  // b = rotr64(b ^ c, 63)
  xl = bl ^ cl; xh = bh ^ ch;
  bl = ((xl << 1) | (xh >>> 31)) >>> 0;
  bh = ((xh << 1) | (xl >>> 31)) >>> 0;

  z[a] = al; z[a + 1] = ah;
  z[b] = bl; z[b + 1] = bh;
  z[c] = cl; z[c + 1] = ch;
  z[d] = dl; z[d + 1] = dh;
}

function argon2Permute(z, i0, i1, i2, i3, i4, i5, i6, i7, i8, i9, i10, i11, i12, i13, i14, i15) {
  gbInPlace(z, i0, i4, i8, i12);
  gbInPlace(z, i1, i5, i9, i13);
  gbInPlace(z, i2, i6, i10, i14);
  gbInPlace(z, i3, i7, i11, i15);
  gbInPlace(z, i0, i5, i10, i15);
  gbInPlace(z, i1, i6, i11, i12);
  gbInPlace(z, i2, i7, i8, i13);
  gbInPlace(z, i3, i4, i9, i14);
}

function argon2Compress(dst, dstOff, x, xOff, y, yOff, r, z, xorMode) {
  for (let i = 0; i < BLOCK_WORDS_U32; i++) {
    const v = (x[xOff + i] ^ y[yOff + i]) >>> 0;
    r[i] = v;
    z[i] = v;
  }
  for (let b = 0; b < BLOCK_WORDS_U32; b += 32) {
    argon2Permute(
      z,
      b, b + 2, b + 4, b + 6, b + 8, b + 10, b + 12, b + 14,
      b + 16, b + 18, b + 20, b + 22, b + 24, b + 26, b + 28, b + 30,
    );
  }
  for (let b = 0; b < 32; b += 4) {
    argon2Permute(
      z,
      b, b + 2, b + 32, b + 34, b + 64, b + 66, b + 96, b + 98,
      b + 128, b + 130, b + 160, b + 162, b + 192, b + 194, b + 224, b + 226,
    );
  }
  if (xorMode) {
    for (let i = 0; i < BLOCK_WORDS_U32; i++) {
      dst[dstOff + i] = (dst[dstOff + i] ^ z[i] ^ r[i]) >>> 0;
    }
  } else {
    for (let i = 0; i < BLOCK_WORDS_U32; i++) {
      dst[dstOff + i] = (z[i] ^ r[i]) >>> 0;
    }
  }
}

const EMPTY_BYTES = new Uint8Array(0);

/**
 * Evaluates RFC 9106 Argon2id (v=0x13, y=2).
 * Supports multi-lane / secret / ad options for RFC 9106 §5.3 verification, and
 * reuses `scratch` across PoW nonce attempts when provided.
 */
export function argon2idRaw(password, salt, {
  memoryKiB,
  iterations,
  lanes = 1,
  tagLen = TAG_BYTES,
  secret = EMPTY_BYTES,
  associatedData = EMPTY_BYTES,
  scratch = null,
} = {}) {
  const segmentLength = (memoryKiB / (4 * lanes)) | 0;
  const laneLength = 4 * segmentLength;
  const memBlocks = lanes * laneLength;
  const ws = scratch && scratch.arena && scratch.arena.length >= memBlocks * BLOCK_WORDS_U32
    ? scratch
    : createArgon2idScratch(memBlocks);
  const { arena, r, z, input, addr, tmp, zero, rawBlock } = ws;

  // Pre-hashing H_0 (RFC 9106 §3.2.1).
  const pre = createBlake2b(64);
  pre.writeLE32(lanes);
  pre.writeLE32(tagLen);
  pre.writeLE32(memoryKiB);
  pre.writeLE32(iterations);
  pre.writeLE32(0x13);
  pre.writeLE32(2); // Argon2id (y = 2)
  pre.writeLE32(password.length);
  pre.write(password);
  pre.writeLE32(salt.length);
  pre.write(salt);
  pre.writeLE32(secret.length);
  pre.write(secret);
  pre.writeLE32(associatedData.length);
  pre.write(associatedData);
  const h0Ext = new Uint8Array(72);
  pre.sum(h0Ext, 0);

  const putLE32 = (arr, off, v) => {
    arr[off] = v & 0xff;
    arr[off + 1] = (v >>> 8) & 0xff;
    arr[off + 2] = (v >>> 16) & 0xff;
    arr[off + 3] = (v >>> 24) & 0xff;
  };

  for (let lane = 0; lane < lanes; lane++) {
    for (let col = 0; col < 2; col++) {
      putLE32(h0Ext, 64, col);
      putLE32(h0Ext, 68, lane);
      blake2bLong(rawBlock, h0Ext);
      const base = (lane * laneLength + col) * BLOCK_WORDS_U32;
      for (let i = 0; i < BLOCK_WORDS_U32; i++) {
        const off = i << 2;
        arena[base + i] = (rawBlock[off] | (rawBlock[off + 1] << 8) | (rawBlock[off + 2] << 16) | (rawBlock[off + 3] << 24)) >>> 0;
      }
    }
  }

  zero.fill(0);
  for (let pass = 0; pass < iterations; pass++) {
    const xorMode = pass !== 0;
    for (let slice = 0; slice < 4; slice++) {
      const dataIndependent = pass === 0 && slice < 2;
      for (let lane = 0; lane < lanes; lane++) {
        let counter = 0;
        const nextAddresses = () => {
          counter++;
          input[12] = counter >>> 0;
          input[13] = 0;
          argon2Compress(tmp, 0, zero, 0, input, 0, r, z, false);
          argon2Compress(addr, 0, zero, 0, tmp, 0, r, z, false);
        };
        if (dataIndependent) {
          input.fill(0);
          input[0] = pass;
          input[2] = lane;
          input[4] = slice;
          input[6] = memBlocks;
          input[8] = iterations;
          input[10] = 2; // Argon2id (y = 2)
          if (pass === 0 && slice === 0) nextAddresses();
        }

        const startIdx = pass === 0 && slice === 0 ? 2 : 0;
        let curCol = slice * segmentLength + startIdx;
        const laneBase = lane * laneLength;
        for (let idx = startIdx; idx < segmentLength; idx++) {
          const prevCol = curCol === 0 ? laneLength - 1 : curCol - 1;
          let j1 = 0;
          let j2 = 0;
          if (dataIndependent) {
            if ((idx & 127) === 0) nextAddresses();
            const aOff = (idx & 127) << 1;
            j1 = addr[aOff];
            j2 = addr[aOff + 1];
          } else {
            const pOff = (laneBase + prevCol) * BLOCK_WORDS_U32;
            j1 = arena[pOff];
            j2 = arena[pOff + 1];
          }

          const refLane = pass === 0 && slice === 0 ? lane : j2 % lanes;
          let refAreaSize = 0;
          if (pass === 0) {
            if (slice === 0) refAreaSize = idx - 1;
            else if (refLane === lane) refAreaSize = slice * segmentLength + idx - 1;
            else if (idx === 0) refAreaSize = slice * segmentLength - 1;
            else refAreaSize = slice * segmentLength;
          } else if (refLane === lane) {
            refAreaSize = laneLength - segmentLength + idx - 1;
          } else if (idx === 0) {
            refAreaSize = laneLength - segmentLength - 1;
          } else {
            refAreaSize = laneLength - segmentLength;
          }

          const x = mul32Hi(j1, j1);
          const y = mul32Hi(refAreaSize >>> 0, x);
          const relPos = refAreaSize - 1 - y;
          const startPos = pass !== 0 && slice !== 3 ? (slice + 1) * segmentLength : 0;
          const refCol = (startPos + relPos) % laneLength;

          argon2Compress(
            arena, (laneBase + curCol) * BLOCK_WORDS_U32,
            arena, (laneBase + prevCol) * BLOCK_WORDS_U32,
            arena, (refLane * laneLength + refCol) * BLOCK_WORDS_U32,
            r, z, xorMode,
          );
          curCol++;
        }
      }
    }
  }

  const finalBase = (laneLength - 1) * BLOCK_WORDS_U32;
  for (let i = 0; i < BLOCK_WORDS_U32; i++) {
    let w = arena[finalBase + i];
    for (let lane = 1; lane < lanes; lane++) {
      w = (w ^ arena[(lane * laneLength + laneLength - 1) * BLOCK_WORDS_U32 + i]) >>> 0;
    }
    const off = i << 2;
    rawBlock[off] = w & 0xff;
    rawBlock[off + 1] = (w >>> 8) & 0xff;
    rawBlock[off + 2] = (w >>> 16) & 0xff;
    rawBlock[off + 3] = (w >>> 24) & 0xff;
  }

  const out = new Uint8Array(tagLen);
  blake2bLong(out, rawBlock);
  return out;
}

/** Single-lane 32-byte Argon2id used by argon2id-target-v1 PoW. */
export function argon2id(password, salt, memoryKiB, iterations, scratch = null) {
  return argon2idRaw(password, salt, { memoryKiB, iterations, lanes: 1, tagLen: TAG_BYTES, scratch });
}
