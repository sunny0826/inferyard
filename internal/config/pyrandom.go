package config

import (
	"crypto/sha512"
	"encoding/binary"
	"math/bits"
)

// pyMT19937 implements CPython's Mersenne Twister (Modules/_randommodule.c + Lib/random.py)
// for exact parity with `random.Random(seed_bytes).shuffle(order)` in config/planning.py.
type pyMT19937 struct {
	mt  [624]uint32
	mti int
}

func newPyMT19937FromBytes(seedBytes []byte) *pyMT19937 {
	h := sha512.Sum512(seedBytes)
	combined := make([]byte, len(seedBytes)+len(h))
	copy(combined, seedBytes)
	copy(combined[len(seedBytes):], h[:])

	// Convert big-endian bytes to LSB-first uint32 key words matching CPython int.from_bytes(a, 'big').
	wordCount := (len(combined) + 3) / 4
	padded := make([]byte, wordCount*4)
	copy(padded[len(padded)-len(combined):], combined)
	key := make([]uint32, wordCount)
	for i := 0; i < wordCount; i++ {
		off := len(padded) - (i+1)*4
		key[i] = binary.BigEndian.Uint32(padded[off : off+4])
	}
	for len(key) > 1 && key[len(key)-1] == 0 {
		key = key[:len(key)-1]
	}

	m := &pyMT19937{}
	m.initByArray(key)
	return m
}

func (m *pyMT19937) initGenrand(s uint32) {
	m.mt[0] = s
	for m.mti = 1; m.mti < 624; m.mti++ {
		prev := m.mt[m.mti-1]
		m.mt[m.mti] = 1812433253*(prev^(prev>>30)) + uint32(m.mti)
	}
}

func (m *pyMT19937) initByArray(key []uint32) {
	m.initGenrand(19650218)
	i, j := 1, 0
	k := 624
	if len(key) > k {
		k = len(key)
	}
	for ; k > 0; k-- {
		prev := m.mt[i-1]
		m.mt[i] = (m.mt[i] ^ ((prev ^ (prev >> 30)) * 1664525)) + key[j] + uint32(j)
		i++
		j++
		if i >= 624 {
			m.mt[0] = m.mt[623]
			i = 1
		}
		if j >= len(key) {
			j = 0
		}
	}
	for k = 623; k > 0; k-- {
		prev := m.mt[i-1]
		m.mt[i] = (m.mt[i] ^ ((prev ^ (prev >> 30)) * 1566083941)) - uint32(i)
		i++
		if i >= 624 {
			m.mt[0] = m.mt[623]
			i = 1
		}
	}
	m.mt[0] = 0x80000000
}

func (m *pyMT19937) genrandUint32() uint32 {
	const (
		n         = 624
		mid       = 397
		matrixA   = 0x9908b0df
		upperMask = 0x80000000
		lowerMask = 0x7fffffff
	)
	if m.mti >= n {
		var kk int
		for kk = 0; kk < n-mid; kk++ {
			y := (m.mt[kk] & upperMask) | (m.mt[kk+1] & lowerMask)
			m.mt[kk] = m.mt[kk+mid] ^ (y >> 1) ^ ((y & 1) * matrixA)
		}
		for ; kk < n-1; kk++ {
			y := (m.mt[kk] & upperMask) | (m.mt[kk+1] & lowerMask)
			m.mt[kk] = m.mt[kk+(mid-n)] ^ (y >> 1) ^ ((y & 1) * matrixA)
		}
		y := (m.mt[n-1] & upperMask) | (m.mt[0] & lowerMask)
		m.mt[n-1] = m.mt[mid-1] ^ (y >> 1) ^ ((y & 1) * matrixA)
		m.mti = 0
	}
	y := m.mt[m.mti]
	m.mti++
	y ^= y >> 11
	y ^= (y << 7) & 0x9d2c5680
	y ^= (y << 15) & 0xefc60000
	y ^= y >> 18
	return y
}

func (m *pyMT19937) getrandbits(k int) uint32 {
	if k <= 0 {
		return 0
	}
	return m.genrandUint32() >> uint(32-k)
}

func (m *pyMT19937) randbelow(n int) int {
	k := bits.Len(uint(n))
	for {
		r := int(m.getrandbits(k))
		if r < n {
			return r
		}
	}
}

func pySeededShuffle(seedBytes []byte, items []string) {
	if len(items) <= 1 {
		return
	}
	mt := newPyMT19937FromBytes(seedBytes)
	for i := len(items) - 1; i >= 1; i-- {
		j := mt.randbelow(i + 1)
		items[i], items[j] = items[j], items[i]
	}
}
