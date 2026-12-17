/*
Copyright 2011-2026 Frederic Langlet
Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
you may obtain a copy of the License at

                http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package transform

import (
	"encoding/binary"
	"errors"
	"math/bits"
)

// FRZRLT fuses Move-Quarter rank promotion with base-2 zero-run encoding.
// Its output never exceeds the input size; ineffective blocks are skipped.
type FRZRLT struct{}

func NewFRZRLT() (*FRZRLT, error) {
	return &FRZRLT{}, nil
}

func NewFRZRLTWithCtx(_ *map[string]any) (*FRZRLT, error) {
	return NewFRZRLT()
}

func (this *FRZRLT) MaxEncodedLen(srcLen int) int {
	return srcLen
}

func (this *FRZRLT) Forward(src, dst []byte) (uint, uint, error) {
	if len(src) == 0 {
		return 0, 0, nil
	}
	if len(dst) < len(src) {
		return 0, 0, errors.New("FRZRLT forward transform failed: output buffer is too small")
	}
	if &src[0] == &dst[0] {
		return 0, 0, errors.New("Input and output buffers cannot be equal")
	}
	// Bijective rank/symbol tables: r2s[r] holds symbol at rank r, s2r[c] holds rank of c.
	var r2s, s2r [256]byte
	for i := range r2s {
		r2s[i] = byte(i)
		s2r[i] = byte(i)
	}
	keepMask := [8]uint64{
		0xFFFFFFFFFFFFFFFF, 0xFFFFFFFFFFFF0000,
		0xFFFFFFFFFF000000, 0xFFFFFFFF00000000,
		0xFFFFFF00000000FF, 0xFFFF0000000000FF,
		0xFF000000000000FF, 0x00000000000000FF,
	}
	shiftMask := [8]uint64{
		0x0000000000000000, 0x000000000000FF00,
		0x0000000000FFFF00, 0x00000000FFFFFF00,
		0x000000FFFFFF0000, 0x0000FFFFFFFF0000,
		0x00FFFFFFFFFF0000, 0xFFFFFFFFFFFF0000,
	}
	lowKeep := [8]uint64{
		0x0000000000000000, 0x00000000000000FF,
		0x000000000000FFFF, 0x0000000000FFFFFF,
		0x00000000FFFFFFFF, 0x000000FFFFFFFFFF,
		0x0000FFFFFFFFFFFF, 0x00FFFFFFFFFFFFFF,
	}
	// Keep r2s[0..7] in a register; s2r is only maintained for ranks >= 8.
	r07 := uint64(0x0706050403020100)
	srcIdx, dstIdx := 0, 0
	for srcIdx < len(src) {
		c0 := byte(r07)
		// Fast path for rank-0 runs: repeated occurrences of r2s[0] leave rank tables unchanged.
		if src[srcIdx] == c0 {
			runLength := 1
			// Only enter the 64-bit word scan for runs of length >= 2 to avoid overhead on length-1 runs.
			if srcIdx+1 < len(src) && src[srcIdx+1] == c0 {
				runLength = 2
				repeated := uint64(c0) * 0x0101010101010101
				for len(src)-srcIdx-runLength >= 8 {
					word := binary.LittleEndian.Uint64(src[srcIdx+runLength:]) ^ repeated
					if word != 0 {
						runLength += bits.TrailingZeros64(word) >> 3
						break
					}
					runLength += 8
				}
				for srcIdx+runLength < len(src) && src[srcIdx+runLength] == c0 {
					runLength++
				}
			}
			srcIdx += runLength
			// Fast emit for 1-byte run codes (length 1 -> 0, length 2 -> 1).
			if runLength <= 2 {
				if dstIdx == len(src) {
					return uint(srcIdx), uint(dstIdx), errors.New("FRZRLT forward transform would expand input")
				}
				dst[dstIdx] = byte(runLength - 1)
				dstIdx++
				continue
			}
			// Encode runLength in base-2: emit bits of (runLength + 1) except the MSB.
			run := uint64(runLength) + 1
			log := bits.Len64(run) - 1
			if log > len(src)-dstIdx {
				return uint(srcIdx), uint(dstIdx), errors.New("FRZRLT forward transform would expand input")
			}
			for log >= 4 {
				word := uint32((run>>uint(log-1))&1)<<24 | uint32((run>>uint(log-2))&1)<<16 | uint32((run>>uint(log-3))&1)<<8 | uint32((run>>uint(log-4))&1)
				binary.BigEndian.PutUint32(dst[dstIdx:], word)
				dstIdx += 4
				log -= 4
			}
			for log > 0 {
				log--
				dst[dstIdx] = byte((run >> uint(log)) & 1)
				dstIdx++
			}
			continue
		}
		// Non-zero rank: encode r in [1..253] as (r + 1), or escape r in [254..255] via 0xFF.
		c := src[srcIdx]
		srcIdx++
		x := r07 ^ (uint64(c) * 0x0101010101010101)
		m := (x - 0x0101010101010101) & ^x & 0x8080808080808080
		if m != 0 {
			if dstIdx == len(src) {
				return uint(srcIdx), uint(dstIdx), errors.New("FRZRLT forward transform would expand input")
			}
			rank := bits.TrailingZeros64(m) >> 3
			dst[dstIdx] = byte(rank + 1)
			dstIdx++
			r07 = (r07 & keepMask[rank]) | ((r07 << 8) & shiftMask[rank]) | (uint64(c) << uint((rank>>2)<<3))
		} else {
			rank := int(s2r[c])
			needed := 1
			if rank >= 254 {
				needed = 2
			}
			if needed > len(src)-dstIdx {
				return uint(srcIdx), uint(dstIdx), errors.New("FRZRLT forward transform would expand input")
			}
			if rank >= 254 {
				dst[dstIdx] = 255
				dst[dstIdx+1] = byte(rank - 254)
				dstIdx += 2
			} else {
				dst[dstIdx] = byte(rank + 1)
				dstIdx++
			}
			// Move-Quarter update: promote c from rank to pos = rank >> 2.
			pos := rank >> 2
			if pos < 8 {
				evicted := byte(r07 >> 56)
				lk := lowKeep[pos]
				r07 = (r07 & lk) | ((r07 & ^lk) << 8) | (uint64(c) << uint(pos<<3))
				for k := rank; k > 8; k-- {
					previous := r2s[k-1]
					r2s[k] = previous
					s2r[previous] = byte(k)
				}
				r2s[8] = evicted
				s2r[evicted] = 8
			} else {
				for k := rank; k > pos; k-- {
					previous := r2s[k-1]
					r2s[k] = previous
					s2r[previous] = byte(k)
				}
				r2s[pos] = c
				s2r[c] = byte(pos)
			}
		}
	}
	return uint(srcIdx), uint(dstIdx), nil
}

func (this *FRZRLT) Inverse(src, dst []byte) (uint, uint, error) {
	if len(src) == 0 {
		return 0, 0, nil
	}
	if len(dst) == 0 {
		return 0, 0, errors.New("FRZRLT inverse transform failed: output buffer is too small")
	}
	if &src[0] == &dst[0] {
		return 0, 0, errors.New("Input and output buffers cannot be equal")
	}
	// Inverse only needs r2s[256]; keep r2s[0..7] resident in a 64-bit register
	// to eliminate memory traffic on hot small ranks.
	var r2s [256]byte
	for i := range r2s {
		r2s[i] = byte(i)
	}
	keepMask := [8]uint64{
		0xFFFFFFFFFFFFFFFF, 0xFFFFFFFFFFFF0000,
		0xFFFFFFFFFF000000, 0xFFFFFFFF00000000,
		0xFFFFFF00000000FF, 0xFFFF0000000000FF,
		0xFF000000000000FF, 0x00000000000000FF,
	}
	shiftMask := [8]uint64{
		0x0000000000000000, 0x000000000000FF00,
		0x0000000000FFFF00, 0x00000000FFFFFF00,
		0x000000FFFFFF0000, 0x0000FFFFFFFF0000,
		0x00FFFFFFFFFF0000, 0xFFFFFFFFFFFF0000,
	}
	r07 := uint64(0x0706050403020100)
	srcIdx, dstIdx := 0, 0
	for srcIdx < len(src) {
		val := src[srcIdx]
		// Decode zero-run codes (bytes 0 and 1) directly as repeated emissions of r2s[0].
		if val <= 1 {
			c0 := byte(r07)
			// Fast path for 1-byte zero-run codes (length 1 or 2) followed by a non-zero rank byte.
			if srcIdx+1 < len(src) && src[srcIdx+1] > 1 {
				runLength := 1 + int(val)
				if runLength > len(dst)-dstIdx {
					return uint(srcIdx), uint(dstIdx), errors.New("FRZRLT inverse transform failed: output buffer is too small")
				}
				dst[dstIdx] = c0
				if val != 0 {
					dst[dstIdx+1] = c0
				}
				dstIdx += runLength
				srcIdx++
				val = src[srcIdx]
			} else {
				// Multi-byte bijective base-2 run length: reconstruct (runLength + 1) with forced MSB = 1.
				run := uint64(1)
				limit := uint64(len(dst)-dstIdx) + 1
				for {
					if run > (limit-uint64(val))/2 {
						return uint(srcIdx), uint(dstIdx), errors.New("FRZRLT inverse transform failed: invalid run length")
					}
					run = run*2 + uint64(val)
					srcIdx++
					if srcIdx == len(src) {
						break
					}
					val = src[srcIdx]
					if val > 1 {
						break
					}
				}
				runLength := int(run - 1)
				if runLength <= 16 && dstIdx+16 <= len(dst) {
					c8 := uint64(c0) * 0x0101010101010101
					binary.LittleEndian.PutUint64(dst[dstIdx:], c8)
					if runLength > 8 {
						binary.LittleEndian.PutUint64(dst[dstIdx+8:], c8)
					}
				} else {
					for i := 0; i < runLength; i++ {
						dst[dstIdx+i] = c0
					}
				}
				dstIdx += runLength
				if srcIdx == len(src) {
					break
				}
			}
		}
		if dstIdx == len(dst) {
			return uint(srcIdx), uint(dstIdx), errors.New("FRZRLT inverse transform failed: output buffer is too small")
		}
		var rank int
		if val == 255 {
			srcIdx++
			if srcIdx == len(src) || src[srcIdx] > 1 {
				return uint(srcIdx), uint(dstIdx), errors.New("FRZRLT inverse transform failed: invalid escape")
			}
			rank = 254 + int(src[srcIdx])
			srcIdx++
		} else {
			rank = int(val) - 1
			srcIdx++
		}
		if rank < 8 {
			c := (r07 >> uint(rank<<3)) & 0xFF
			dst[dstIdx] = byte(c)
			dstIdx++
			r07 = (r07 & keepMask[rank]) | ((r07 << 8) & shiftMask[rank]) | (c << uint((rank&4)<<1))
		} else {
			c := r2s[rank]
			dst[dstIdx] = c
			dstIdx++
			pos := rank >> 2
			if pos < 8 {
				binary.LittleEndian.PutUint64(r2s[:], r07)
				copy(r2s[pos+1:rank+1], r2s[pos:rank])
				r2s[pos] = c
				r07 = binary.LittleEndian.Uint64(r2s[:])
			} else {
				copy(r2s[pos+1:rank+1], r2s[pos:rank])
				r2s[pos] = c
			}
		}
	}
	return uint(srcIdx), uint(dstIdx), nil
}
