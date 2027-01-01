// Pure-stdlib RFC 9106 Argon2id (v=0x13, y=2) and RFC 7693 BLAKE2b.
package pow

import (
	"encoding/binary"
	"math/bits"
)

const argon2BlockWords = 128 // 1024 bytes = 128 little-endian uint64 words

type argon2Block [argon2BlockWords]uint64

var blake2bIV = [8]uint64{
	0x6a09e667f3bcc908, 0xbb67ae8584caa73b,
	0x3c6ef372fe94f82b, 0xa54ff53a5f1d36f1,
	0x510e527fade682d1, 0x9b05688c2b3e6c1f,
	0x1f83d9abfb41bd6b, 0x5be0cd19137e2179,
}

var blake2bSigma = [10][16]uint8{
	{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15},
	{14, 10, 4, 8, 9, 15, 13, 6, 1, 12, 0, 2, 11, 7, 5, 3},
	{11, 8, 12, 0, 5, 2, 15, 13, 10, 14, 3, 6, 7, 1, 9, 4},
	{7, 9, 3, 1, 13, 12, 11, 14, 2, 6, 5, 10, 4, 0, 15, 8},
	{9, 0, 5, 7, 2, 4, 10, 15, 14, 1, 11, 12, 6, 8, 3, 13},
	{2, 12, 6, 10, 0, 11, 8, 3, 4, 13, 7, 5, 15, 14, 1, 9},
	{12, 5, 1, 15, 14, 13, 4, 10, 0, 7, 6, 3, 9, 2, 8, 11},
	{13, 11, 7, 14, 12, 1, 3, 9, 5, 0, 15, 4, 8, 6, 2, 10},
	{6, 15, 14, 9, 11, 3, 0, 8, 12, 2, 13, 7, 1, 4, 10, 5},
	{10, 2, 8, 4, 7, 6, 1, 5, 15, 11, 9, 14, 3, 12, 13, 0},
}

type blake2bState struct {
	h      [8]uint64
	buf    [128]byte
	bufLen int
	tLo    uint64
	tHi    uint64
	outLen int
}

func blake2bInit(s *blake2bState, outLen int) {
	*s = blake2bState{h: blake2bIV, outLen: outLen}
	s.h[0] ^= 0x01010000 ^ uint64(outLen)
}

func (s *blake2bState) addCount(n uint64) {
	var carry uint64
	s.tLo, carry = bits.Add64(s.tLo, n, 0)
	s.tHi += carry
}

func (s *blake2bState) write(p []byte) {
	for len(p) > 0 {
		if s.bufLen == 128 {
			s.addCount(128)
			blake2bCompress(&s.h, &s.buf, s.tLo, s.tHi, false)
			s.bufLen = 0
		}
		n := copy(s.buf[s.bufLen:], p)
		s.bufLen += n
		p = p[n:]
	}
}

func (s *blake2bState) writeLE32(v uint32) {
	var b [4]byte
	binary.LittleEndian.PutUint32(b[:], v)
	s.write(b[:])
}

func (s *blake2bState) sum(out []byte) {
	s.addCount(uint64(s.bufLen))
	clear(s.buf[s.bufLen:])
	blake2bCompress(&s.h, &s.buf, s.tLo, s.tHi, true)
	var full [64]byte
	for i, w := range s.h {
		binary.LittleEndian.PutUint64(full[i*8:], w)
	}
	copy(out[:s.outLen], full[:s.outLen])
}

func blake2bSum(out, in []byte, outLen int) {
	var s blake2bState
	blake2bInit(&s, outLen)
	s.write(in)
	s.sum(out)
}

func blake2bCompress(h *[8]uint64, block *[128]byte, tLo, tHi uint64, last bool) {
	var m [16]uint64
	for i := range 16 {
		m[i] = binary.LittleEndian.Uint64(block[i*8:])
	}
	v := [16]uint64{
		h[0], h[1], h[2], h[3], h[4], h[5], h[6], h[7],
		blake2bIV[0], blake2bIV[1], blake2bIV[2], blake2bIV[3],
		blake2bIV[4] ^ tLo, blake2bIV[5] ^ tHi, blake2bIV[6], blake2bIV[7],
	}
	if last {
		v[14] ^= 0xffffffffffffffff
	}
	g := func(a, b, c, d int, x, y uint64) {
		v[a] = v[a] + v[b] + x
		v[d] = bits.RotateLeft64(v[d]^v[a], -32)
		v[c] = v[c] + v[d]
		v[b] = bits.RotateLeft64(v[b]^v[c], -24)
		v[a] = v[a] + v[b] + y
		v[d] = bits.RotateLeft64(v[d]^v[a], -16)
		v[c] = v[c] + v[d]
		v[b] = bits.RotateLeft64(v[b]^v[c], -63)
	}
	for round := range 12 {
		s := &blake2bSigma[round%10]
		g(0, 4, 8, 12, m[s[0]], m[s[1]])
		g(1, 5, 9, 13, m[s[2]], m[s[3]])
		g(2, 6, 10, 14, m[s[4]], m[s[5]])
		g(3, 7, 11, 15, m[s[6]], m[s[7]])
		g(0, 5, 10, 15, m[s[8]], m[s[9]])
		g(1, 6, 11, 12, m[s[10]], m[s[11]])
		g(2, 7, 8, 13, m[s[12]], m[s[13]])
		g(3, 4, 9, 14, m[s[14]], m[s[15]])
	}
	for i := range 8 {
		h[i] ^= v[i] ^ v[i+8]
	}
}

// blake2bLong implements RFC 9106 §3.3 variable-length hash H'^T(in),
// writing len(out) = T bytes into out.
func blake2bLong(out, in []byte) {
	outLen := len(out)
	if outLen <= 64 {
		var s blake2bState
		blake2bInit(&s, outLen)
		s.writeLE32(uint32(outLen))
		s.write(in)
		s.sum(out)
		return
	}
	r := (outLen+31)/32 - 2
	var v [64]byte
	var s blake2bState
	blake2bInit(&s, 64)
	s.writeLE32(uint32(outLen))
	s.write(in)
	s.sum(v[:])
	copy(out[:32], v[:32])
	pos := 32
	for i := 1; i < r; i++ {
		blake2bSum(v[:], v[:], 64)
		copy(out[pos:pos+32], v[:32])
		pos += 32
	}
	blake2bSum(out[pos:], v[:], outLen-pos)
}

func fBlaMka(x, y uint64) uint64 {
	return x + y + 2*uint64(uint32(x))*uint64(uint32(y))
}

func gb(a, b, c, d uint64) (uint64, uint64, uint64, uint64) {
	a = fBlaMka(a, b)
	d = bits.RotateLeft64(d^a, -32)
	c = fBlaMka(c, d)
	b = bits.RotateLeft64(b^c, -24)
	a = fBlaMka(a, b)
	d = bits.RotateLeft64(d^a, -16)
	c = fBlaMka(c, d)
	b = bits.RotateLeft64(b^c, -63)
	return a, b, c, d
}

func argon2Permute(
	p0, p1, p2, p3, p4, p5, p6, p7,
	p8, p9, p10, p11, p12, p13, p14, p15 *uint64,
) {
	v0, v1, v2, v3 := *p0, *p1, *p2, *p3
	v4, v5, v6, v7 := *p4, *p5, *p6, *p7
	v8, v9, v10, v11 := *p8, *p9, *p10, *p11
	v12, v13, v14, v15 := *p12, *p13, *p14, *p15

	v0, v4, v8, v12 = gb(v0, v4, v8, v12)
	v1, v5, v9, v13 = gb(v1, v5, v9, v13)
	v2, v6, v10, v14 = gb(v2, v6, v10, v14)
	v3, v7, v11, v15 = gb(v3, v7, v11, v15)
	v0, v5, v10, v15 = gb(v0, v5, v10, v15)
	v1, v6, v11, v12 = gb(v1, v6, v11, v12)
	v2, v7, v8, v13 = gb(v2, v7, v8, v13)
	v3, v4, v9, v14 = gb(v3, v4, v9, v14)

	*p0, *p1, *p2, *p3 = v0, v1, v2, v3
	*p4, *p5, *p6, *p7 = v4, v5, v6, v7
	*p8, *p9, *p10, *p11 = v8, v9, v10, v11
	*p12, *p13, *p14, *p15 = v12, v13, v14, v15
}

// argon2Compress computes G(x, y) into dst, overwriting dst on pass 0 and
// XORing into dst on subsequent passes (RFC 9106 §3.2.2, v=0x13).
func argon2Compress(dst, x, y *argon2Block, xor bool) {
	var r, z argon2Block
	for i := range argon2BlockWords {
		v := x[i] ^ y[i]
		r[i] = v
		z[i] = v
	}
	for i := 0; i < 128; i += 16 {
		argon2Permute(
			&z[i+0], &z[i+1], &z[i+2], &z[i+3],
			&z[i+4], &z[i+5], &z[i+6], &z[i+7],
			&z[i+8], &z[i+9], &z[i+10], &z[i+11],
			&z[i+12], &z[i+13], &z[i+14], &z[i+15],
		)
	}
	for i := 0; i < 16; i += 2 {
		argon2Permute(
			&z[i+0], &z[i+1], &z[i+16], &z[i+17],
			&z[i+32], &z[i+33], &z[i+48], &z[i+49],
			&z[i+64], &z[i+65], &z[i+80], &z[i+81],
			&z[i+96], &z[i+97], &z[i+112], &z[i+113],
		)
	}
	if xor {
		for i := range argon2BlockWords {
			dst[i] ^= z[i] ^ r[i]
		}
	} else {
		for i := range argon2BlockWords {
			dst[i] = z[i] ^ r[i]
		}
	}
}

func argon2Prehash(password, salt, secret, ad []byte, timeCost, memoryKiB, lanes, tagLen uint32) [64]byte {
	var s blake2bState
	blake2bInit(&s, 64)
	s.writeLE32(lanes)
	s.writeLE32(tagLen)
	s.writeLE32(memoryKiB)
	s.writeLE32(timeCost)
	s.writeLE32(0x13)
	s.writeLE32(2) // Argon2id (y = 2)
	s.writeLE32(uint32(len(password)))
	s.write(password)
	s.writeLE32(uint32(len(salt)))
	s.write(salt)
	s.writeLE32(uint32(len(secret)))
	s.write(secret)
	s.writeLE32(uint32(len(ad)))
	s.write(ad)
	var h0 [64]byte
	s.sum(h0[:])
	return h0
}

// argon2idInto evaluates RFC 9106 Argon2id (v=0x13, y=2) into out (len(out) == tagLen),
// reusing scratch when cap(scratch) >= m' blocks.
func argon2idInto(out, password, salt, secret, ad []byte, timeCost, memoryKiB, lanes uint32, scratch []argon2Block) []argon2Block {
	tagLen := uint32(len(out))
	var h0Ext [72]byte
	h0 := argon2Prehash(password, salt, secret, ad, timeCost, memoryKiB, lanes, tagLen)
	copy(h0Ext[:64], h0[:])

	segmentLength := memoryKiB / (4 * lanes)
	laneLength := 4 * segmentLength
	memBlocks := lanes * laneLength
	if uint32(cap(scratch)) < memBlocks {
		scratch = make([]argon2Block, memBlocks)
	} else {
		scratch = scratch[:memBlocks]
	}

	var rawBlock [1024]byte
	for lane := uint32(0); lane < lanes; lane++ {
		for col := uint32(0); col < 2; col++ {
			binary.LittleEndian.PutUint32(h0Ext[64:68], col)
			binary.LittleEndian.PutUint32(h0Ext[68:72], lane)
			blake2bLong(rawBlock[:], h0Ext[:72])
			b := &scratch[lane*laneLength+col]
			for k := range argon2BlockWords {
				b[k] = binary.LittleEndian.Uint64(rawBlock[k*8:])
			}
		}
	}

	var zeroBlock argon2Block
	for pass := uint32(0); pass < timeCost; pass++ {
		for slice := uint32(0); slice < 4; slice++ {
			dataIndependent := pass == 0 && slice < 2
			for lane := uint32(0); lane < lanes; lane++ {
				var inputBlock, addrBlock, tmpBlock argon2Block
				nextAddresses := func() {
					inputBlock[6]++
					argon2Compress(&tmpBlock, &zeroBlock, &inputBlock, false)
					argon2Compress(&addrBlock, &zeroBlock, &tmpBlock, false)
				}
				if dataIndependent {
					inputBlock[0] = uint64(pass)
					inputBlock[1] = uint64(lane)
					inputBlock[2] = uint64(slice)
					inputBlock[3] = uint64(memBlocks)
					inputBlock[4] = uint64(timeCost)
					inputBlock[5] = 2 // Argon2id (y = 2)
					if pass == 0 && slice == 0 {
						nextAddresses()
					}
				}

				startIdx := uint32(0)
				if pass == 0 && slice == 0 {
					startIdx = 2
				}
				curCol := slice*segmentLength + startIdx
				laneBase := lane * laneLength
				for idx := startIdx; idx < segmentLength; idx++ {
					var prevCol uint32
					if curCol == 0 {
						prevCol = laneLength - 1
					} else {
						prevCol = curCol - 1
					}

					var pseudoRand uint64
					if dataIndependent {
						if idx%argon2BlockWords == 0 {
							nextAddresses()
						}
						pseudoRand = addrBlock[idx%argon2BlockWords]
					} else {
						pseudoRand = scratch[laneBase+prevCol][0]
					}

					j1 := uint32(pseudoRand)
					j2 := uint32(pseudoRand >> 32)
					refLane := j2 % lanes
					if pass == 0 && slice == 0 {
						refLane = lane
					}

					var refAreaSize uint32
					if pass == 0 {
						switch {
						case slice == 0:
							refAreaSize = idx - 1
						case refLane == lane:
							refAreaSize = slice*segmentLength + idx - 1
						case idx == 0:
							refAreaSize = slice*segmentLength - 1
						default:
							refAreaSize = slice * segmentLength
						}
					} else {
						switch {
						case refLane == lane:
							refAreaSize = laneLength - segmentLength + idx - 1
						case idx == 0:
							refAreaSize = laneLength - segmentLength - 1
						default:
							refAreaSize = laneLength - segmentLength
						}
					}

					relPos := uint64(j1)
					relPos = (relPos * relPos) >> 32
					relPos = uint64(refAreaSize) - 1 - ((uint64(refAreaSize) * relPos) >> 32)

					startPos := uint32(0)
					if pass != 0 && slice != 3 {
						startPos = (slice + 1) * segmentLength
					}
					refCol := (startPos + uint32(relPos)) % laneLength

					argon2Compress(
						&scratch[laneBase+curCol],
						&scratch[laneBase+prevCol],
						&scratch[refLane*laneLength+refCol],
						pass != 0,
					)
					curCol++
				}
			}
		}
	}

	finalBlock := scratch[laneLength-1]
	for lane := uint32(1); lane < lanes; lane++ {
		b := &scratch[lane*laneLength+laneLength-1]
		for k := range argon2BlockWords {
			finalBlock[k] ^= b[k]
		}
	}
	for k := range argon2BlockWords {
		binary.LittleEndian.PutUint64(rawBlock[k*8:], finalBlock[k])
	}
	blake2bLong(out, rawBlock[:])
	return scratch
}

func argon2idSum32(password, salt []byte, memoryKiB, iterations int, scratch []argon2Block) ([32]byte, []argon2Block) {
	var out [32]byte
	scratch = argon2idInto(out[:], password, salt, nil, nil, uint32(iterations), uint32(memoryKiB), 1, scratch)
	return out, scratch
}
