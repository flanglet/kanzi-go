/*
Copyright 2011-2026 Frederic Langlet
Licensed under the Apache License, Version 2.0 (the "License")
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
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"math/bits"

	kanzi "github.com/flanglet/kanzi-go/v2"
	internal "github.com/flanglet/kanzi-go/v2/internal"
)

const (
	_LZX_HASH_SEED        = 0x1E35A7BD
	_LZX_HASH_LOG1        = 16
	_LZX_HASH_RSHIFT1     = 64 - _LZX_HASH_LOG1
	_LZX_HASH_LSHIFT1     = 24
	_LZX_HASH_LOG2        = 19
	_LZX_HASH_RSHIFT2     = 64 - _LZX_HASH_LOG2
	_LZX_HASH_LSHIFT2     = 24
	_LZX_MAX_DISTANCE1    = (1 << 16) - 2
	_LZX_MAX_DISTANCE2    = (1 << 24) - 2
	_LZX_MIN_MATCH4       = 4
	_LZX_MIN_MATCH6       = 6
	_LZX_MIN_MATCH9       = 9
	_LZX_MAX_MATCH        = 65535 + 254 + _LZX_MIN_MATCH4
	_LZX_MIN_BLOCK_LENGTH = 24
	_LZP_HASH_SEED        = 0x7FEB352D
	_LZP_HASH_LOG         = 16
	_LZP_HASH_SHIFT       = 32 - _LZP_HASH_LOG
	_LZP_MIN_MATCH96      = 96
	_LZP_MIN_MATCH64      = 64
	_LZP_MATCH_FLAG       = 0xFC
	_LZP_MIN_BLOCK_LENGTH = 128
	_LZ_READ_LENGTH_GUARD = 4
)

// LZCodec encapsulates an implementation of a Lempel-Ziv codec
type LZCodec struct {
	delegate kanzi.ByteTransform
}

// NewLZCodec creates a new instance of LZCodec
func NewLZCodec() (*LZCodec, error) {
	this := &LZCodec{}
	d, err := NewLZXCodec()
	this.delegate = d
	return this, err
}

// MaxEncodedLen returns the max size required for the encoding output buffer
func (this *LZCodec) MaxEncodedLen(srcLen int) int {
	return this.delegate.MaxEncodedLen(srcLen)
}

// NewLZCodecWithCtx creates a new instance of LZCodec using a
// configuration map as parameter.
func NewLZCodecWithCtx(ctx *map[string]any) (*LZCodec, error) {
	this := &LZCodec{}

	var err error
	var d kanzi.ByteTransform

	if ctx != nil {
		if val, containsKey := (*ctx)["lz"]; containsKey {
			lzType, ok := val.(uint64)

			if ok == false {
				return nil, errors.New("LZ codec: invalid lz type")
			}

			if lzType == LZP_TYPE {
				d, err = NewLZPCodecWithCtx(ctx)
				this.delegate = d
			} else if lzType == LZPX_TYPE {
				d, err = NewLZPXCodecWithCtx(ctx)
				this.delegate = d
			} else if lzType == LZF_TYPE {
				d, err = NewLZFCodecWithCtx(ctx)
				this.delegate = d
			}
		}
	}

	if this.delegate == nil && err == nil {
		d, err = NewLZXCodecWithCtx(ctx)
		this.delegate = d
	}

	return this, err
}

// Forward applies the function to the src and writes the result
// to the destination. Returns number of bytes read, number of bytes
// written and possibly an error.
func (this *LZCodec) Forward(src, dst []byte) (uint, uint, error) {
	if len(src) == 0 || len(dst) == 0 {
		return 0, 0, nil
	}

	if &src[0] == &dst[0] {
		return 0, 0, errors.New("Input and output buffers cannot be equal")
	}

	return this.delegate.Forward(src, dst)
}

// Inverse applies the reverse function to the src and writes the result
// to the destination. Returns number of bytes read, number of bytes
// written and possibly an error.
func (this *LZCodec) Inverse(src, dst []byte) (uint, uint, error) {
	if len(src) == 0 || len(dst) == 0 {
		return 0, 0, nil
	}

	if &src[0] == &dst[0] {
		return 0, 0, errors.New("Input and output buffers cannot be equal")
	}

	return this.delegate.Inverse(src, dst)
}

// LZXCodec Simple byte oriented LZ77 implementation.
// It is a based on a heavily modified LZ4 with a bigger window, a bigger
// hash map, 3+n*8 bit literal lengths and 17 or 24 bit match lengths.
type LZXCodec struct {
	hashes    []int32
	mLenBuf   []byte
	mBuf      []byte
	tkBuf     []byte
	litLenBuf []byte
	extra     bool
	ctx       *map[string]any
	bsVersion uint
}

// NewLZXCodec creates a new instance of LZXCodec
func NewLZXCodec() (*LZXCodec, error) {
	this := &LZXCodec{}
	this.hashes = make([]int32, 0)
	this.mLenBuf = make([]byte, 0)
	this.mBuf = make([]byte, 0)
	this.tkBuf = make([]byte, 0)
	this.litLenBuf = make([]byte, 0)
	this.extra = false
	this.bsVersion = 8
	return this, nil
}

// NewLZXCodecWithCtx creates a new instance of LZXCodec using a
// configuration map as parameter.
func NewLZXCodecWithCtx(ctx *map[string]any) (*LZXCodec, error) {
	this := &LZXCodec{}
	this.hashes = make([]int32, 0)
	this.mLenBuf = make([]byte, 0)
	this.mBuf = make([]byte, 0)
	this.tkBuf = make([]byte, 0)
	this.litLenBuf = make([]byte, 0)
	this.extra = false
	this.ctx = ctx
	this.bsVersion = uint(8)

	if ctx != nil {
		if val, containsKey := (*ctx)["lz"]; containsKey {
			lzType, ok := val.(uint64)

			if ok == false {
				return nil, errors.New("LZX codec: invalid lz type")
			}

			this.extra = lzType == LZX_TYPE
		}

		if val, containsKey := (*ctx)["bsVersion"]; containsKey {
			bsVersion, ok := val.(uint)

			if ok == false {
				return nil, errors.New("LZX codec: invalid bitstream version type")
			}

			this.bsVersion = bsVersion
		}
	}

	return this, nil
}

func emitLengthLZ(block []byte, length int) int {
	if length < 254 {
		block[0] = byte(length)
		return 1
	}

	if length < 65536+254 {
		length -= 254
		block[0] = byte(254)
		block[1] = byte(length >> 8)
		block[2] = byte(length)
		return 3
	}

	length -= 255
	block[0] = byte(255)
	block[1] = byte(length >> 16)
	block[2] = byte(length >> 8)
	block[3] = byte(length)
	return 4
}

func readLengthLZ(block []byte) (int, int) {
	res := int(block[0])

	if res < 254 {
		return res, 1
	}

	if res == 254 {
		res += (int(block[1]) << 8)
		res += int(block[2])
		return res, 3
	}

	res += (int(block[1]) << 16)
	res += (int(block[2]) << 8)
	res += int(block[3])
	return res, 4
}

func emitLiteralsLZ(src, dst []byte) {
	copy(dst, src)
}

func (this *LZXCodec) hash(p []byte) uint32 {
	return this.hashWord(binary.LittleEndian.Uint64(p))
}

func (this *LZXCodec) hashWord(value uint64) uint32 {
	if this.extra == true {
		return uint32(((value << _LZX_HASH_LSHIFT2) * _LZX_HASH_SEED) >> _LZX_HASH_RSHIFT2)
	}

	return uint32(((value << _LZX_HASH_LSHIFT1) * _LZX_HASH_SEED) >> _LZX_HASH_RSHIFT1)
}

// Forward applies the function to the src and writes the result
// to the destination. Returns number of bytes read, number of bytes
// written and possibly an error.
func (this *LZXCodec) Forward(src, dst []byte) (uint, uint, error) {
	// Forward LZ processing:
	// 1. Allocate/reset the hash table and staging buffers.
	// 2. Reserve the last 18 input bytes as a safe literal tail.
	// 3. At each position:
	//    - hash the current position;
	//    - test the repeat distances and hash candidates;
	//    - optionally test matches at srcIdx + 1 and srcIdx + 2;
	//    - extend the selected match backwards to reduce the literal run.
	// 4. Emit the literal length, repeat or explicit distance, match length,
	//    and literals.
	// 5. Insert sampled positions covered by the match into the hash table.
	// 6. Append the final literals and concatenate the staging buffers.
	if len(src) == 0 || len(dst) == 0 {
		return 0, 0, nil
	}

	count := len(src)

	if n := this.MaxEncodedLen(count); len(dst) < n {
		return 0, 0, fmt.Errorf("LZCodec forward transform skip: output buffer is too small - size: %d, required %d", len(dst), n)
	}

	// If too small, skip
	if count < _LZX_MIN_BLOCK_LENGTH {
		return 0, 0, errors.New("LZCodec forward transform skip: block too small, skip")
	}

	if len(this.hashes) == 0 {
		if this.extra == true {
			this.hashes = make([]int32, 1<<_LZX_HASH_LOG2)
		} else {
			this.hashes = make([]int32, 1<<_LZX_HASH_LOG1)
		}
	} else {
		clear(this.hashes)
	}

	minBufSize := max(count/4, 256)

	if len(this.mLenBuf) < minBufSize {
		this.mLenBuf = make([]byte, minBufSize)
	}

	if len(this.mBuf) < minBufSize {
		this.mBuf = make([]byte, minBufSize)
	}

	if len(this.tkBuf) < minBufSize {
		this.tkBuf = make([]byte, minBufSize)
	}

	if len(this.litLenBuf) < minBufSize {
		this.litLenBuf = make([]byte, minBufSize)
	}

	splitLitLen := this.bsVersion >= 8
	srcEnd := count - 16 - 2
	maxDist := _LZX_MAX_DISTANCE2
	hdrIdx := 13

	if splitLitLen {
		hdrIdx = 17
	}

	dst[hdrIdx-1] = 1

	if srcEnd < 4*_LZX_MAX_DISTANCE1 {
		maxDist = _LZX_MAX_DISTANCE1
		dst[hdrIdx-1] = 0
	}

	minMatch := _LZX_MIN_MATCH4

	if this.ctx != nil {
		if val, containsKey := (*this.ctx)["dataType"]; containsKey {
			dt, ok := val.(internal.DataType)

			if ok == false {
				return 0, 0, errors.New("LZCodec forward transform failed: invalid data type")
			}

			if dt == internal.DT_DNA {
				// Longer min match for DNA input
				minMatch = _LZX_MIN_MATCH6
			} else if dt == internal.DT_SMALL_ALPHABET {
				return 0, 0, errors.New("LZCodec forward transform skip: Small alphabet")
			}
		}
	}

	// dst[hdrIdx-1] = 0000MMMD (4 bits + 3 bits minMatch + 1 bit max distance)
	dst[hdrIdx-1] |= byte(((minMatch - 2) & 0x07) << 1) // minMatch in [2..9]
	srcIdx := 0
	dstIdx := hdrIdx
	anchor := 0
	mLenIdx := 0
	mIdx := 0
	tkIdx := 0
	litLenIdx := 0
	var repd = []int{count, count}
	repdIdx := 0
	srcInc := 0

	for srcIdx < srcEnd {
		bestLen := 0
		word0 := binary.LittleEndian.Uint64(src[srcIdx:])
		word1 := word0 >> 8
		word2 := word1 >> 8
		srcIdx1 := srcIdx + 1
		minRef := max(srcIdx-maxDist, 0)
		h0 := this.hashWord(word0)
		ref0 := int(this.hashes[h0])
		this.hashes[h0] = int32(srcIdx)
		maxMatch := min(srcEnd-srcIdx1, _LZX_MAX_MATCH)
		ref := srcIdx1 - repd[repdIdx]

		// Check repd first
		if ref > minRef && uint32(word1) == binary.LittleEndian.Uint32(src[ref:]) {
			bestLen = findMatchLZX(src, srcIdx1, ref, maxMatch)
		} else {
			ref = srcIdx1 - repd[repdIdx^1]

			if ref > minRef && uint32(word1) == binary.LittleEndian.Uint32(src[ref:]) {
				bestLen = findMatchLZX(src, srcIdx1, ref, maxMatch)
			}
		}

		if bestLen < minMatch {
			ref = ref0

			if ref > minRef && uint32(word0) == binary.LittleEndian.Uint32(src[ref:]) {
				bestLen = findMatchLZX(src, srcIdx, ref, min(srcEnd-srcIdx, _LZX_MAX_MATCH))
			}

			if bestLen < minMatch {
				srcIdx = srcIdx1 + (srcInc >> 6)
				srcInc++
				repdIdx = 0
				continue
			}

			if srcIdx-ref != repd[0] && srcIdx-ref != repd[1] {
				// Check if better match at next position
				h1 := this.hashWord(word1)
				ref1 := int(this.hashes[h1])
				this.hashes[h1] = int32(srcIdx1)

				// Find a match
				if ref1 > minRef+1 && binary.LittleEndian.Uint32(src[srcIdx1+bestLen-3:]) == binary.LittleEndian.Uint32(src[ref1+bestLen-3:]) {
					bestLen1 := findMatchLZX(src, srcIdx1, ref1, maxMatch)

					// Select best match
					if bestLen1 >= bestLen {
						ref = ref1
						bestLen = bestLen1
						srcIdx = srcIdx1
					}
				}

				if this.extra {
					srcIdx2 := srcIdx1 + 1
					h2 := this.hashWord(word2)
					ref2 := int(this.hashes[h2])
					this.hashes[h2] = int32(srcIdx2)
					if ref2 > minRef+2 && binary.LittleEndian.Uint32(src[srcIdx2+bestLen-3:]) == binary.LittleEndian.Uint32(src[ref2+bestLen-3:]) {
						bestLen2 := findMatchLZX(src, srcIdx2, ref2, min(srcEnd-srcIdx2, _LZX_MAX_MATCH))
						if bestLen2 >= bestLen {
							ref = ref2
							bestLen = bestLen2
							srcIdx = srcIdx2
						}
					}
				}
			}

			// Extend backwards: gate on 1 byte first since most matches cannot extend.
			if (srcIdx > anchor) && (ref > 0) && (src[srcIdx-1] == src[ref-1]) {
				maxBack := min(srcIdx-anchor, ref)
				back := 1

				for back+8 <= maxBack {
					diff := binary.BigEndian.Uint64(src[srcIdx-back-8:]) ^
						binary.BigEndian.Uint64(src[ref-back-8:])

					if diff != 0 {
						back += bits.TrailingZeros64(diff) >> 3
						maxBack = back
						break
					}

					back += 8
				}

				for (back < maxBack) && (src[srcIdx-back-1] == src[ref-back-1]) {
					back++
				}

				bestLen += back
				ref -= back
				srcIdx -= back
			}

			if bestLen > _LZX_MAX_MATCH {
				srcIdx += (bestLen - _LZX_MAX_MATCH)
				ref += (bestLen - _LZX_MAX_MATCH)
				bestLen = _LZX_MAX_MATCH
			}
		} else {
			if src[srcIdx] == src[ref-1] && bestLen < _LZX_MAX_MATCH {
				bestLen++
				ref--
			} else {
				srcIdx++
				this.hashes[this.hashWord(word1)] = int32(srcIdx)
			}
		}

		// Emit match
		srcInc = 0

		// Token: 3 bits litLen + 2 bits flag + 3 bits mLen (LLLFFMMM)
		//    or  3 bits litLen + 3 bits flag + 2 bits mLen (LLLFFFMM)
		// LLL : <= 7 --> LLL == literal length (if 7, remainder encoded outside of token)
		// MMM : <= 7 --> MMM == match length (if 7, remainder encoded outside of token)
		// MM  : <= 3 --> MM  == match length (if 3, remainder encoded outside of token)
		// FF = 01    --> 1 byte dist
		// FF = 10    --> 2 byte dist
		// FF = 11    --> 3 byte dist
		// FFF = 000  --> dist == repd0
		// FFF = 001  --> dist == repd1
		dist := srcIdx - ref
		mLen := bestLen - minMatch
		var token, mLenTh int

		if dist == repd[0] {
			token = 0x00
			mLenTh = 3
		} else if dist == repd[1] {
			token = 0x04
			mLenTh = 3
		} else {
			mLenTh = 7

			// Emit distance since not a repeat
			//   1-byte distance: dist - 1
			//   2-byte distance: dist - 257
			//   3-byte distance: dist - 65793
			encodedDist := dist - 1

			if encodedDist < 256 {
				this.mBuf[mIdx] = byte(encodedDist)
				mIdx++
				token = 0x08
			} else if encodedDist < 65792 {
				value := uint32(encodedDist-256) << 16
				binary.BigEndian.PutUint32(this.mBuf[mIdx:], value)
				mIdx += 2
				token = 0x10
			} else {
				value := uint32(encodedDist-65792) << 8
				binary.BigEndian.PutUint32(this.mBuf[mIdx:], value)
				mIdx += 3
				token = 0x18
			}
		}

		// Emit match length
		if mLen >= mLenTh {
			token += mLenTh
			mLenIdx += emitLengthLZ(this.mLenBuf[mLenIdx:], mLen-mLenTh)
		} else {
			token += mLen
		}

		repd[1] = repd[0]
		repd[0] = dist
		repdIdx = 1
		litLen := srcIdx - anchor

		// Emit token
		// Literals to process ?
		if litLen == 0 {
			this.tkBuf[tkIdx] = byte(token)
			tkIdx++
		} else {
			// Emit literal length
			if litLen >= 7 {
				if litLen >= 1<<24 {
					return 0, 0, errors.New("LZCodec forward transform skip: too many literals")
				}

				this.tkBuf[tkIdx] = byte((7 << 5) | token)
				tkIdx++

				if splitLitLen {
					litLenIdx += emitLengthLZ(this.litLenBuf[litLenIdx:], litLen-7)
				} else {
					dstIdx += emitLengthLZ(dst[dstIdx:], litLen-7)
				}
			} else {
				this.tkBuf[tkIdx] = byte((litLen << 5) | token)
				tkIdx++
			}

			// Emit literals
			emitLiteralsLZ(src[anchor:anchor+litLen], dst[dstIdx:])
			dstIdx += litLen
		}

		if mIdx >= len(this.mBuf)-8 {
			extraBuf := make([]byte, len(this.mBuf)/2)
			this.mBuf = append(this.mBuf, extraBuf...)
		}

		// Fill this.hashes and update positions. The current position was already
		// inserted above; sample four positions out of every eight (offsets
		// 1, 3, 5, and 7; two even and two odd) to reduce hash-table work
		// while retaining coverage.
		anchor = srcIdx + bestLen
		hashIdx := srcIdx + 1

		for hashIdx+6 < anchor {
			this.hashes[this.hash(src[hashIdx:])] = int32(hashIdx)
			this.hashes[this.hash(src[hashIdx+2:])] = int32(hashIdx + 2)
			this.hashes[this.hash(src[hashIdx+4:])] = int32(hashIdx + 4)
			this.hashes[this.hash(src[hashIdx+6:])] = int32(hashIdx + 6)
			hashIdx += 8
		}

		this.hashes[this.hash(src[anchor-4:])] = int32(anchor - 4)
		this.hashes[this.hash(src[anchor-3:])] = int32(anchor - 3)
		this.hashes[this.hash(src[anchor-2:])] = int32(anchor - 2)
		this.hashes[this.hash(src[anchor-1:])] = int32(anchor - 1)
		srcIdx = anchor
	}

	// Emit last literals
	litLen := count - anchor
	litLenSlack := 0

	if litLen >= 7 {
		litLenSlack = 4
	}

	if dstIdx+litLen+tkIdx+mIdx+mLenIdx+litLenIdx+litLenSlack >= count {
		return uint(count), uint(dstIdx), errors.New("LZCodec forward transform skip: no compression")
	}

	if litLen >= 7 {
		this.tkBuf[tkIdx] = byte(7 << 5)
		tkIdx++

		if splitLitLen {
			litLenIdx += emitLengthLZ(this.litLenBuf[litLenIdx:], litLen-7)
		} else {
			dstIdx += emitLengthLZ(dst[dstIdx:], litLen-7)
		}
	} else {
		this.tkBuf[tkIdx] = byte(litLen << 5)
		tkIdx++
	}

	copy(dst[dstIdx:], src[anchor:anchor+litLen])
	dstIdx += litLen

	if dstIdx+tkIdx+mIdx+mLenIdx+litLenIdx >= count {
		return uint(count), uint(dstIdx), errors.New("LZCodec forward transform skip: no compression")
	}

	// Emit buffers: literals + tokens + matches (+ mLen + litLen in bsVersion >= 8)
	binary.LittleEndian.PutUint32(dst[0:], uint32(dstIdx))
	binary.LittleEndian.PutUint32(dst[4:], uint32(tkIdx))
	binary.LittleEndian.PutUint32(dst[8:], uint32(mIdx))

	if splitLitLen {
		binary.LittleEndian.PutUint32(dst[12:], uint32(mLenIdx))
	}

	copy(dst[dstIdx:], this.tkBuf[0:tkIdx])
	dstIdx += tkIdx
	copy(dst[dstIdx:], this.mBuf[0:mIdx])
	dstIdx += mIdx
	copy(dst[dstIdx:], this.mLenBuf[0:mLenIdx])
	dstIdx += mLenIdx

	if splitLitLen {
		copy(dst[dstIdx:], this.litLenBuf[0:litLenIdx])
		dstIdx += litLenIdx
	}

	if dstIdx > count-count/100 {
		return uint(count), uint(dstIdx), errors.New("LZCodec forward transform skip: no compression")
	}

	return uint(count), uint(dstIdx), nil
}

func findMatchLZX(src []byte, srcIdx, ref, maxMatch int) int {
	bestLen := 0

	for bestLen+8 <= maxMatch {
		diff := binary.LittleEndian.Uint64(src[srcIdx+bestLen:]) ^ binary.LittleEndian.Uint64(src[ref+bestLen:])

		if diff != 0 {
			bestLen += (bits.TrailingZeros64(diff) >> 3)
			break
		}

		bestLen += 8
	}

	return bestLen
}

// Inverse applies the reverse function to the src and writes the result
// to the destination. Returns number of bytes read, number of bytes
// written and possibly an error.
func (this *LZXCodec) Inverse(src, dst []byte) (uint, uint, error) {
	// The versioned decoders rely on the caller-provided trailing input
	// padding for readLengthLZ() lookahead and direct distance reads.
	if len(src) == 0 || len(dst) == 0 {
		return 0, 0, nil
	}

	if len(src) < 13 {
		return 0, 0, errors.New("LZCodec inverse transform failed: invalid data")
	}

	if this.bsVersion < 6 {
		return this.inverseV4(src, dst)
	}

	if this.bsVersion < 7 {
		return this.inverseV6(src, dst)
	}

	if this.bsVersion < 8 {
		return this.inverseV7(src, dst)
	}

	return this.inverseV8(src, dst)
}

func (this *LZXCodec) inverseV8(src, dst []byte) (uint, uint, error) {
	count := len(src)

	if count < 17 {
		return 0, 0, errors.New("LZCodec inverse transform failed: invalid data")
	}

	if (cap(src) < _LZ_READ_LENGTH_GUARD) || (count > cap(src)-_LZ_READ_LENGTH_GUARD) {
		return 0, 0, errors.New("LZCodec inverse transform failed: input buffer has no guard bytes")
	}

	// Keep the logical count unchanged while exposing the caller-provided tail
	// to readLengthLZ() and the direct distance read.
	src = src[:count+_LZ_READ_LENGTH_GUARD]

	tkIdx := int(binary.LittleEndian.Uint32(src[0:]))
	tkLen := int(binary.LittleEndian.Uint32(src[4:]))
	mLenB := int(binary.LittleEndian.Uint32(src[8:]))

	if tkIdx < 17 || tkIdx > count || tkLen < 0 || tkLen > count-tkIdx || mLenB < 0 || mLenB > count-tkIdx-tkLen {
		return 0, 0, errors.New("LZCodec inverse transform failed: invalid data")
	}

	rem := count - tkIdx - tkLen - mLenB
	mLenLen := int(binary.LittleEndian.Uint32(src[12:]))

	if mLenLen < 0 || mLenLen > rem {
		return 0, 0, errors.New("LZCodec inverse transform failed: invalid data")
	}

	mIdx := tkIdx + tkLen
	mLenIdx := mIdx + mLenB
	litLenIdx := mLenIdx + mLenLen

	tokenEnd := mIdx
	matchEnd := mLenIdx
	mLenEnd := litLenIdx

	srcEnd := tkIdx - 13
	litEnd := tkIdx
	dstLimit := len(dst)
	mFlag := int(src[16]) & 0x01
	dstEnd := len(dst) - 16
	maxDist := _LZX_MAX_DISTANCE2

	if mFlag == 0 {
		maxDist = _LZX_MAX_DISTANCE1
	}

	minMatch := ((int(src[16]) >> 1) & 0x07) + 2
	srcIdx := 17
	dstIdx := 0
	repd0 := count
	repd1 := count
	distBias := [4]uint32{0, 1, 257, 65793}

	for {
		if tkIdx >= tokenEnd {
			return uint(srcIdx), uint(dstIdx), errors.New("LZCodec inverse transform failed: invalid data")
		}

		token := int(src[tkIdx])
		tkIdx++

		// Get match length and distance
		var mLen, dist int
		f := token & 0x18

		if f == 0 {
			// Repetition distance, read mLen fully outside of token
			mLen = token & 0x03

			if mLen == 3 {
				if mLenIdx >= mLenEnd {
					return uint(mIdx), uint(dstIdx), errors.New("LZCodec inverse transform failed: invalid match length")
				}

				ml, mlIdx := readLengthLZ(src[mLenIdx:])

				if mlIdx > mLenEnd-mLenIdx {
					return uint(mIdx), uint(dstIdx), errors.New("LZCodec inverse transform failed: invalid match length")
				}

				mLen += (minMatch + ml)
				mLenIdx += mlIdx
			} else {
				mLen += minMatch
			}

			if token&0x04 == 0 {
				dist = repd0
			} else {
				dist = repd1
			}
		} else {
			// Read mLen remainder (if any) outside of token
			mLen = token & 0x07

			if mLen == 7 {
				if mLenIdx >= mLenEnd {
					return uint(mIdx), uint(dstIdx), errors.New("LZCodec inverse transform failed: invalid match length")
				}

				ml, mlIdx := readLengthLZ(src[mLenIdx:])

				if mlIdx > mLenEnd-mLenIdx {
					return uint(mIdx), uint(dstIdx), errors.New("LZCodec inverse transform failed: invalid match length")
				}

				mLen += (minMatch + ml)
				mLenIdx += mlIdx
			} else {
				mLen += minMatch
			}

			width := (token >> 3) & 3

			if width > matchEnd-mIdx {
				return uint(mIdx), uint(dstIdx), errors.New("LZCodec inverse transform failed: invalid distance")
			}

			value := binary.BigEndian.Uint32(src[mIdx:])
			dist = int((value >> uint(32-(token&0x18))) + distBias[width])
			mIdx += width
		}

		if token >= 32 {
			// Get literal length
			var litLen int

			if token >= 0xE0 {
				if litLenIdx >= count {
					return uint(srcIdx), uint(dstIdx), errors.New("LZCodec inverse transform failed: invalid literal length")
				}

				ll, llIdx := readLengthLZ(src[litLenIdx:])

				if llIdx > count-litLenIdx {
					return uint(srcIdx), uint(dstIdx), errors.New("LZCodec inverse transform failed: invalid literal length")
				}

				litLen = 7 + ll
				litLenIdx += llIdx
			} else {
				litLen = token >> 5
			}

			if litLen > dstLimit-dstIdx || litLen > litEnd-srcIdx {
				return uint(srcIdx), uint(dstIdx), errors.New("LZCodec inverse transform failed: invalid literal length")
			}

			// Emit literals
			if litLen <= 16 && dstIdx+16 <= dstLimit && srcIdx+16 <= len(src) {
				copy(dst[dstIdx:dstIdx+16], src[srcIdx:srcIdx+16])
			} else if dstIdx+litLen >= dstEnd {
				copy(dst[dstIdx:], src[srcIdx:srcIdx+litLen])
			} else {
				emitLiteralsLZ(src[srcIdx:srcIdx+litLen], dst[dstIdx:])
			}

			srcIdx += litLen
			dstIdx += litLen

			if srcIdx >= srcEnd {
				break
			}
		}

		repd1 = repd0
		repd0 = dist
		mEnd := dstIdx + mLen
		ref := dstIdx - dist

		// Sanity check
		if ref < 0 || dist > maxDist || mEnd > dstEnd {
			return uint(srcIdx), uint(dstIdx), fmt.Errorf("LZCodec: invalid distance decoded: %d", dist)
		}

		// Copy match
		if dist >= 16 {
			if mLen <= 16 {
				// The decoder reserves 16 bytes past dstEnd, and mLen >= 2 implies dstIdx+16 <= len(dst).
				copy(dst[dstIdx:dstIdx+16], dst[ref:ref+16])
			} else {
				for {
					// The decoder reserves trailing padding for this 16-byte copy,
					// which may write up to 15 bytes past mEnd.
					copy(dst[dstIdx:dstIdx+16], dst[ref:ref+16])
					ref += 16
					dstIdx += 16

					if dstIdx >= mEnd {
						break
					}
				}
			}
		} else {
			for i := 0; i < mLen; i++ {
				dst[dstIdx+i] = dst[ref+i]
			}
		}

		dstIdx = mEnd
	}

	var err error

	if srcIdx != litEnd || tkIdx != tokenEnd || mIdx != matchEnd || mLenIdx != mLenEnd || litLenIdx != count {
		err = errors.New("LZCodec inverse transform failed")
	}

	return uint(mIdx), uint(dstIdx), err
}

func (this *LZXCodec) inverseV7(src, dst []byte) (uint, uint, error) {
	count := len(src)

	if (cap(src) < _LZ_READ_LENGTH_GUARD) || (count > cap(src)-_LZ_READ_LENGTH_GUARD) {
		return 0, 0, errors.New("LZCodec inverse transform failed: input buffer has no guard bytes")
	}

	// Keep the logical count unchanged while exposing the caller-provided tail
	// to readLengthLZ() and the direct distance read.
	src = src[:count+_LZ_READ_LENGTH_GUARD]

	tkIdx := int(binary.LittleEndian.Uint32(src[0:]))
	mIdx := int(binary.LittleEndian.Uint32(src[4:]))
	mLenIdx := int(binary.LittleEndian.Uint32(src[8:]))

	if (tkIdx < 0) || (mIdx < 0) || (mLenIdx < 0) {
		return 0, 0, errors.New("LZCodec inverse transform failed: invalid data")
	}

	if (tkIdx <= 13) || (tkIdx > count) || (mIdx > count-tkIdx) || (mLenIdx > count-tkIdx-mIdx) {
		return 0, 0, errors.New("LZCodec inverse transform failed: invalid data")
	}

	mIdx += tkIdx
	mLenIdx += mIdx

	tokenEnd := mIdx
	matchEnd := mLenIdx

	srcEnd := tkIdx - 13
	litEnd := tkIdx
	dstLimit := len(dst)
	mFlag := int(src[12]) & 0x01
	dstEnd := len(dst) - 16
	maxDist := _LZX_MAX_DISTANCE2

	if mFlag == 0 {
		maxDist = _LZX_MAX_DISTANCE1
	}

	minMatch := ((int(src[12]) >> 1) & 0x07) + 2
	srcIdx := 13
	dstIdx := 0
	repd0 := count
	repd1 := count
	distBias := [4]uint32{0, 1, 257, 65793}

	for {
		if tkIdx >= tokenEnd {
			return uint(srcIdx), uint(dstIdx), errors.New("LZCodec inverse transform failed: invalid data")
		}

		token := int(src[tkIdx])
		tkIdx++

		// Get match length and distance
		var mLen, dist int
		f := token & 0x18

		if f == 0 {
			// Repetition distance, read mLen fully outside of token
			mLen = token & 0x03

			if mLen == 3 {
				if mLenIdx >= count {
					return uint(mIdx), uint(dstIdx), errors.New("LZCodec inverse transform failed: invalid match length")
				}

				ml, mlIdx := readLengthLZ(src[mLenIdx:])
				mLen += (minMatch + ml)
				mLenIdx += mlIdx
			} else {
				mLen += minMatch
			}

			if token&0x04 == 0 {
				dist = repd0
			} else {
				dist = repd1
			}
		} else {
			// Read mLen remainder (if any) outside of token
			mLen = token & 0x07

			if mLen == 7 {
				if mLenIdx >= count {
					return uint(mIdx), uint(dstIdx), errors.New("LZCodec inverse transform failed: invalid match length")
				}

				ml, mlIdx := readLengthLZ(src[mLenIdx:])
				mLen += (minMatch + ml)
				mLenIdx += mlIdx
			} else {
				mLen += minMatch
			}

			if mIdx >= count {
				return uint(mIdx), uint(dstIdx), errors.New("LZCodec inverse transform failed: invalid distance")
			}

			width := (token >> 3) & 3
			value := binary.BigEndian.Uint32(src[mIdx:])
			dist = int((value >> uint(32-(token&0x18))) + distBias[width])
			mIdx += width
		}

		if token >= 32 {
			// Get literal length
			var litLen int

			if token >= 0xE0 {
				ll, llIdx := readLengthLZ(src[srcIdx:])
				litLen = 7 + ll
				srcIdx += llIdx
			} else {
				litLen = token >> 5
			}

			if litLen > dstLimit-dstIdx || litLen > litEnd-srcIdx {
				return uint(srcIdx), uint(dstIdx), errors.New("LZCodec inverse transform failed: invalid literal length")
			}

			// Emit literals
			if litLen <= 16 && dstIdx+16 <= dstLimit && srcIdx+16 <= len(src) {
				copy(dst[dstIdx:dstIdx+16], src[srcIdx:srcIdx+16])
			} else if dstIdx+litLen >= dstEnd {
				copy(dst[dstIdx:], src[srcIdx:srcIdx+litLen])
			} else {
				emitLiteralsLZ(src[srcIdx:srcIdx+litLen], dst[dstIdx:])
			}

			srcIdx += litLen
			dstIdx += litLen

			if srcIdx >= srcEnd {
				break
			}
		}

		repd1 = repd0
		repd0 = dist
		mEnd := dstIdx + mLen
		ref := dstIdx - dist

		// Sanity check
		if ref < 0 || dist > maxDist || mEnd > dstEnd {
			return uint(srcIdx), uint(dstIdx), fmt.Errorf("LZCodec: invalid distance decoded: %d", dist)
		}

		// Copy match
		if dist >= 16 {
			if mLen <= 16 {
				// The decoder reserves 16 bytes past dstEnd, and mLen >= 2 implies dstIdx+16 <= len(dst).
				copy(dst[dstIdx:dstIdx+16], dst[ref:ref+16])
			} else {
				for {
					// The decoder reserves trailing padding for this 16-byte copy,
					// which may write up to 15 bytes past mEnd.
					copy(dst[dstIdx:dstIdx+16], dst[ref:ref+16])
					ref += 16
					dstIdx += 16

					if dstIdx >= mEnd {
						break
					}
				}
			}
		} else {
			for i := 0; i < mLen; i++ {
				dst[dstIdx+i] = dst[ref+i]
			}
		}

		dstIdx = mEnd
	}

	var err error

	if srcIdx != srcEnd+13 || tkIdx != tokenEnd || mIdx != matchEnd || mLenIdx != count {
		err = errors.New("LZCodec inverse transform failed")
	}

	return uint(mIdx), uint(dstIdx), err
}

func (this *LZXCodec) inverseV6(src, dst []byte) (uint, uint, error) {
	count := len(src)

	if (cap(src) < _LZ_READ_LENGTH_GUARD) || (count > cap(src)-_LZ_READ_LENGTH_GUARD) {
		return 0, 0, errors.New("LZCodec inverse transform failed: input buffer has no guard bytes")
	}

	// Keep the logical count unchanged while exposing the caller-provided tail
	// to readLengthLZ().
	src = src[:count+_LZ_READ_LENGTH_GUARD]

	tkIdx := int(binary.LittleEndian.Uint32(src[0:]))
	mIdx := int(binary.LittleEndian.Uint32(src[4:]))
	mLenIdx := int(binary.LittleEndian.Uint32(src[8:]))

	if (tkIdx < 0) || (mIdx < 0) || (mLenIdx < 0) {
		return 0, 0, errors.New("LZCodec inverse transform failed: invalid data")
	}

	if (tkIdx <= 13) || (tkIdx > count) || (mIdx > count-tkIdx) || (mLenIdx > count-tkIdx-mIdx) {
		return 0, 0, errors.New("LZCodec inverse transform failed: invalid data")
	}

	mIdx += tkIdx
	mLenIdx += mIdx

	tokenEnd := mIdx
	matchEnd := mLenIdx

	srcEnd := tkIdx - 13
	litEnd := tkIdx
	dstLimit := len(dst)
	mFlag := int(src[12]) & 0x01
	dstEnd := len(dst) - 16
	maxDist := _LZX_MAX_DISTANCE2

	if mFlag == 0 {
		maxDist = _LZX_MAX_DISTANCE1
	}

	minMatch := ((int(src[12]) >> 1) & 0x07) + 2
	srcIdx := 13
	dstIdx := 0
	repd0 := count
	repd1 := count

	for {
		if tkIdx >= tokenEnd {
			return uint(srcIdx), uint(dstIdx), errors.New("LZCodec inverse transform failed: invalid data")
		}

		token := int(src[tkIdx])
		tkIdx++

		if token >= 32 {
			// Get literal length
			var litLen int

			if token >= 0xE0 {
				ll, llIdx := readLengthLZ(src[srcIdx:])
				litLen = 7 + ll
				srcIdx += llIdx
			} else {
				litLen = token >> 5
			}

			if litLen > dstLimit-dstIdx || litLen > litEnd-srcIdx {
				return uint(srcIdx), uint(dstIdx), errors.New("LZCodec inverse transform failed: invalid literal length")
			}

			// Emit literals
			if dstIdx+litLen >= dstEnd {
				copy(dst[dstIdx:], src[srcIdx:srcIdx+litLen])
			} else {
				emitLiteralsLZ(src[srcIdx:srcIdx+litLen], dst[dstIdx:])
			}

			srcIdx += litLen
			dstIdx += litLen

			if srcIdx >= srcEnd {
				break
			}
		}

		// Get match length and distance
		var mLen, dist int
		f := token & 0x18

		if f == 0 {
			// Repetition distance, read mLen fully outside of token
			mLen = token & 0x03

			if mLen == 3 {
				if mLenIdx >= count {
					return uint(mIdx), uint(dstIdx), errors.New("LZCodec inverse transform failed: invalid match length")
				}

				ml, mlIdx := readLengthLZ(src[mLenIdx:])
				mLen += (minMatch + ml)
				mLenIdx += mlIdx
			} else {
				mLen += minMatch
			}

			if token&0x04 == 0 {
				dist = repd0
			} else {
				dist = repd1
			}
		} else {
			// Read mLen remainder (if any) outside of token
			mLen = token & 0x07

			if mLen == 7 {
				if mLenIdx >= count {
					return uint(mIdx), uint(dstIdx), errors.New("LZCodec inverse transform failed: invalid match length")
				}

				ml, mlIdx := readLengthLZ(src[mLenIdx:])
				mLen += (minMatch + ml)
				mLenIdx += mlIdx
			} else {
				mLen += minMatch
			}

			if mIdx >= count {
				return uint(mIdx), uint(dstIdx), errors.New("LZCodec inverse transform failed: invalid distance")
			}

			dist = int(src[mIdx])
			mIdx++

			if f >= 0x10 {
				dist = (dist << 8) | int(src[mIdx])
				mIdx++

				if f == 0x18 {
					dist = (dist << 8) | int(src[mIdx])
					mIdx++
				}
			}
		}

		repd1 = repd0
		repd0 = dist
		mEnd := dstIdx + mLen
		ref := dstIdx - dist

		// Sanity check
		if dist == 0 || ref < 0 || dist > maxDist || mEnd > dstEnd {
			return uint(srcIdx), uint(dstIdx), fmt.Errorf("LZCodec: invalid distance decoded: %d", dist)
		}

		// Copy match
		if dist >= 16 {
			for {
				// The decoder reserves trailing padding for this 16-byte copy,
				// which may write up to 15 bytes past mEnd.
				copy(dst[dstIdx:], dst[ref:ref+16])
				ref += 16
				dstIdx += 16

				if dstIdx >= mEnd {
					break
				}
			}
		} else {
			for i := 0; i < mLen; i++ {
				dst[dstIdx+i] = dst[ref+i]
			}
		}

		dstIdx = mEnd
	}

	var err error

	if srcIdx != srcEnd+13 || tkIdx != tokenEnd || mIdx != matchEnd || mLenIdx != count {
		err = errors.New("LZCodec inverse transform failed")
	}

	return uint(mIdx), uint(dstIdx), err
}

func (this *LZXCodec) inverseV4(src, dst []byte) (uint, uint, error) {
	count := len(src)

	if (cap(src) < _LZ_READ_LENGTH_GUARD) || (count > cap(src)-_LZ_READ_LENGTH_GUARD) {
		return 0, 0, errors.New("LZCodec inverse transform failed: input buffer has no guard bytes")
	}

	// Keep the logical count unchanged while exposing the caller-provided tail
	// to readLengthLZ().
	src = src[:count+_LZ_READ_LENGTH_GUARD]

	tkIdx := int(binary.LittleEndian.Uint32(src[0:]))
	mIdx := int(binary.LittleEndian.Uint32(src[4:]))
	mLenIdx := int(binary.LittleEndian.Uint32(src[8:]))

	if (tkIdx < 0) || (mIdx < 0) || (mLenIdx < 0) {
		return 0, 0, errors.New("LZCodec inverse transform failed: invalid data")
	}

	if (tkIdx <= 13) || (tkIdx > count) || (mIdx > count-tkIdx) || (mLenIdx > count-tkIdx-mIdx) {
		return 0, 0, errors.New("LZCodec inverse transform failed: invalid data")
	}

	mIdx += tkIdx
	mLenIdx += mIdx

	tokenEnd := mIdx
	matchEnd := mLenIdx

	srcEnd := tkIdx - 13
	dstLimit := len(dst)
	mFlag := int(src[12]) & 0x01
	dstEnd := len(dst) - 16
	maxDist := _LZX_MAX_DISTANCE2

	if mFlag == 0 {
		maxDist = _LZX_MAX_DISTANCE1
	}

	mmIdx := (int(src[12]) >> 1) & 0x03
	var minMatches = []int{_LZX_MIN_MATCH4, _LZX_MIN_MATCH9, _LZX_MIN_MATCH6, _LZX_MIN_MATCH6}
	minMatch := minMatches[mmIdx]

	litEnd := tkIdx
	srcIdx := 13
	dstIdx := 0
	repd0 := 0
	repd1 := 0

	for {
		if tkIdx >= tokenEnd {
			return uint(srcIdx), uint(dstIdx), errors.New("LZCodec inverse transform failed: invalid data")
		}

		token := int(src[tkIdx])
		tkIdx++

		if token >= 32 {
			// Get literal length
			var litLen int

			if token >= 0xE0 {
				ll, delta := readLengthLZ(src[srcIdx:])
				litLen = 7 + ll
				srcIdx += delta
			} else {
				litLen = token >> 5
			}

			if litLen > dstLimit-dstIdx || litLen > litEnd-srcIdx {
				return uint(srcIdx), uint(dstIdx), errors.New("LZCodec inverse transform failed: invalid literal length")
			}

			// Emit literals
			if dstIdx+litLen >= dstEnd {
				copy(dst[dstIdx:], src[srcIdx:srcIdx+litLen])
			} else {
				emitLiteralsLZ(src[srcIdx:srcIdx+litLen], dst[dstIdx:])
			}

			srcIdx += litLen
			dstIdx += litLen

			if srcIdx >= srcEnd {
				break
			}
		}

		// Get match length and distance
		mLen := token & 0x0F
		var dist int

		if mLen == 15 {
			// Repetition distance, read mLen fully outside of token
			if mLenIdx >= count {
				return uint(mIdx), uint(dstIdx), errors.New("LZCodec inverse transform failed: invalid match length")
			}

			ll, delta := readLengthLZ(src[mLenIdx:])
			mLen = minMatch + ll
			mLenIdx += delta

			if token&0x10 == 0 {
				dist = repd0
			} else {
				dist = repd1
			}
		} else {
			// Read mLen remainder (if any) outside of token
			if mLen == 14 {
				if mLenIdx >= count {
					return uint(mIdx), uint(dstIdx), errors.New("LZCodec inverse transform failed: invalid match length")
				}

				ll, delta := readLengthLZ(src[mLenIdx:])
				mLen = 14 + minMatch + ll
				mLenIdx += delta
			} else {
				mLen += minMatch
			}

			if mIdx >= count {
				return uint(mIdx), uint(dstIdx), errors.New("LZCodec inverse transform failed: invalid distance")
			}

			dist = int(src[mIdx])
			mIdx++

			if mFlag != 0 {
				dist = (dist << 8) | int(src[mIdx])
				mIdx++
			}

			if token&0x10 != 0 {
				dist = (dist << 8) | int(src[mIdx])
				mIdx++
			}
		}

		repd1 = repd0
		repd0 = dist
		mEnd := dstIdx + mLen
		ref := dstIdx - dist

		// Sanity check
		if dist == 0 || ref < 0 || dist > maxDist || mEnd > dstEnd {
			return uint(srcIdx), uint(dstIdx), fmt.Errorf("LZCodec: invalid distance decoded: %d", dist)
		}

		// Copy match
		if dist >= 16 {
			for {
				// The decoder reserves trailing padding for this 16-byte copy,
				// which may write up to 15 bytes past mEnd.
				copy(dst[dstIdx:], dst[ref:ref+16])
				ref += 16
				dstIdx += 16

				if dstIdx >= mEnd {
					break
				}
			}
		} else {
			for i := 0; i < mLen; i++ {
				dst[dstIdx+i] = dst[ref+i]
			}
		}

		dstIdx = mEnd
	}

	var err error

	if srcIdx != srcEnd+13 || tkIdx != tokenEnd || mIdx != matchEnd || mLenIdx != count {
		err = errors.New("LZCodec inverse transform failed")
	}

	return uint(mIdx), uint(dstIdx), err
}

// MaxEncodedLen returns the max size required for the encoding output buffer
func (this LZXCodec) MaxEncodedLen(srcLen int) int {
	// Keep four guard bytes after the encoded data for direct distance reads
	// and readLengthLZ().
	if srcLen <= 1024 {
		return srcLen + 16 + _LZ_READ_LENGTH_GUARD
	}

	return srcLen + srcLen/64 + _LZ_READ_LENGTH_GUARD
}

// LZPCodec an implementation of the Lempel Ziv Predict algorithm
type LZPCodec struct {
	hashes            []int32
	isBsVersion3      bool
	hasMinMatchHeader bool
}

// NewLZPCodec creates a new instance of LZPCodec
func NewLZPCodec() (*LZPCodec, error) {
	this := &LZPCodec{}
	this.hashes = make([]int32, 0)
	this.hasMinMatchHeader = true
	return this, nil
}

// NewLZPCodecWithCtx creates a new instance of LZPCodec using a
// configuration map as parameter.
func NewLZPCodecWithCtx(ctx *map[string]any) (*LZPCodec, error) {
	this := &LZPCodec{}
	this.hashes = make([]int32, 0)
	bsVersion := uint(8)

	if ctx != nil {
		if val, containsKey := (*ctx)["bsVersion"]; containsKey {
			var ok bool
			bsVersion, ok = val.(uint)

			if ok == false {
				return nil, errors.New("LZP codec: invalid bitstream version type")
			}
		}
	}

	this.isBsVersion3 = bsVersion < 4
	this.hasMinMatchHeader = bsVersion >= 8
	return this, nil
}

// Forward applies the function to the src and writes the result
// to the destination. Returns number of bytes read, number of bytes
// written and possibly an error.
func (this *LZPCodec) Forward(src, dst []byte) (uint, uint, error) {
	if len(src) == 0 || len(dst) == 0 {
		return 0, 0, nil
	}

	count := len(src)

	if n := this.MaxEncodedLen(count); len(dst) < n {
		return 0, 0, fmt.Errorf("Output buffer is too small - size: %d, required %d", len(dst), n)
	}

	// If too small, skip
	if count < _LZP_MIN_BLOCK_LENGTH {
		return 0, 0, fmt.Errorf("Block too small, skip")
	}

	srcEnd := count
	dstEnd := count - (count >> 6)

	if len(this.hashes) == 0 {
		this.hashes = make([]int32, 1<<_LZP_HASH_LOG)
	} else {
		clear(this.hashes)
	}

	dstIdx := 0

	dst[dstIdx] = byte((_LZP_MIN_MATCH64 - 2) & 0x7F)
	dstIdx++

	copy(dst[dstIdx:], src[:4])
	dstIdx += 4
	ctx := binary.LittleEndian.Uint32(src)
	srcIdx := 4

	for (srcIdx < srcEnd-_LZP_MIN_MATCH64) && (dstIdx < dstEnd) {
		h := (_LZP_HASH_SEED * ctx) >> _LZP_HASH_SHIFT
		ref := int(this.hashes[h])
		this.hashes[h] = int32(srcIdx)
		bestLen := 0

		// Check the last word of the minimum match before the remaining bytes.
		const prefix = _LZP_MIN_MATCH64 - 8
		if ref != 0 &&
			binary.LittleEndian.Uint64(src[srcIdx+prefix:]) == binary.LittleEndian.Uint64(src[ref+prefix:]) &&
			bytes.Equal(src[srcIdx:srcIdx+prefix], src[ref:ref+prefix]) {
			bestLen = _LZP_MIN_MATCH64 + this.findMatch(src, srcIdx+_LZP_MIN_MATCH64,
				ref+_LZP_MIN_MATCH64, srcEnd-srcIdx-_LZP_MIN_MATCH64)
		}

		// No good match ?
		if bestLen < _LZP_MIN_MATCH64 {
			val := uint32(src[srcIdx])
			ctx = (ctx << 8) | val
			dst[dstIdx] = src[srcIdx]
			srcIdx++
			dstIdx++

			if ref != 0 && val == _LZP_MATCH_FLAG {
				if dstIdx >= dstEnd {
					return uint(srcIdx), uint(dstIdx), errors.New("LZP forward transform skip: output buffer too small")
				}

				dst[dstIdx] = byte(0xFF)
				dstIdx++
			}

			continue
		}

		srcIdx += bestLen
		ctx = binary.LittleEndian.Uint32(src[srcIdx-4:])
		dst[dstIdx] = _LZP_MATCH_FLAG
		dstIdx++
		bestLen -= _LZP_MIN_MATCH64

		// Emit match length
		for bestLen >= 254 && dstIdx < dstEnd {
			bestLen -= 254
			dst[dstIdx] = 0xFE
			dstIdx++
		}

		if dstIdx >= dstEnd {
			return uint(srcIdx), uint(dstIdx), errors.New("LZP forward transform skip: output buffer too small")
		}

		dst[dstIdx] = byte(bestLen)
		dstIdx++
	}

	for (srcIdx < srcEnd) && (dstIdx < dstEnd) {
		h := (_LZP_HASH_SEED * ctx) >> _LZP_HASH_SHIFT
		ref := this.hashes[h]
		this.hashes[h] = int32(srcIdx)
		val := uint32(src[srcIdx])
		ctx = (ctx << 8) | val
		dst[dstIdx] = src[srcIdx]
		srcIdx++
		dstIdx++

		if (ref != 0) && (val == _LZP_MATCH_FLAG) {
			if dstIdx >= dstEnd {
				return uint(srcIdx), uint(dstIdx), errors.New("LZP forward transform skip: output buffer too small")
			}

			dst[dstIdx] = 0xFF
			dstIdx++
		}
	}

	var err error

	if (srcIdx != count) || (dstIdx >= dstEnd) {
		err = errors.New("LZP forward transform skip: output buffer too small")
	}

	return uint(srcIdx), uint(dstIdx), err
}

// Inverse applies the reverse function to the src and writes the result
// to the destination. Returns number of bytes read, number of bytes
// written and possibly an error.
func (this *LZPCodec) Inverse(src, dst []byte) (uint, uint, error) {
	if len(src) == 0 || len(dst) == 0 {
		return 0, 0, nil
	}

	headerSize := 0

	if this.hasMinMatchHeader {
		headerSize = 1
	}

	if len(src) < headerSize+4 {
		return 0, 0, errors.New("LZP inverse transform failed: block too small")
	}

	if len(dst) < len(src) {
		return 0, 0, errors.New("LZP inverse transform failed: output buffer too small")
	}

	if len(this.hashes) == 0 {
		this.hashes = make([]int32, 1<<_LZP_HASH_LOG)
	} else {
		clear(this.hashes)
	}

	srcEnd := len(src)
	dstEnd := len(dst)
	minMatch := _LZP_MIN_MATCH64

	if headerSize != 0 {
		minMatch = int(src[0]&0x7F) + 2
	} else if this.isBsVersion3 {
		minMatch = _LZP_MIN_MATCH96
	}

	srcIdx := headerSize + 4
	copy(dst, src[headerSize:srcIdx])
	ctx := binary.LittleEndian.Uint32(dst)
	dstIdx := 4
	res := true

	hashes := this.hashes

	for srcIdx < srcEnd {
		// Fast path: process 8 ordinary literals at a time when no byte is _LZP_MATCH_FLAG.
		for srcIdx+8 <= srcEnd && dstIdx+8 <= dstEnd {
			w := binary.LittleEndian.Uint64(src[srcIdx:])
			x := w ^ 0xFCFCFCFCFCFCFCFC

			if ((x - 0x0101010101010101) & ^x & 0x8080808080808080) != 0 {
				break
			}

			binary.LittleEndian.PutUint64(dst[dstIdx:], w)
			hashes[(_LZP_HASH_SEED*ctx)>>_LZP_HASH_SHIFT] = int32(dstIdx)
			ctx = (ctx << 8) | uint32(w&0xFF)
			hashes[(_LZP_HASH_SEED*ctx)>>_LZP_HASH_SHIFT] = int32(dstIdx + 1)
			ctx = (ctx << 8) | uint32((w>>8)&0xFF)
			hashes[(_LZP_HASH_SEED*ctx)>>_LZP_HASH_SHIFT] = int32(dstIdx + 2)
			ctx = (ctx << 8) | uint32((w>>16)&0xFF)
			hashes[(_LZP_HASH_SEED*ctx)>>_LZP_HASH_SHIFT] = int32(dstIdx + 3)
			ctx = (ctx << 8) | uint32((w>>24)&0xFF)
			hashes[(_LZP_HASH_SEED*ctx)>>_LZP_HASH_SHIFT] = int32(dstIdx + 4)
			ctx = (ctx << 8) | uint32((w>>32)&0xFF)
			hashes[(_LZP_HASH_SEED*ctx)>>_LZP_HASH_SHIFT] = int32(dstIdx + 5)
			ctx = (ctx << 8) | uint32((w>>40)&0xFF)
			hashes[(_LZP_HASH_SEED*ctx)>>_LZP_HASH_SHIFT] = int32(dstIdx + 6)
			ctx = (ctx << 8) | uint32((w>>48)&0xFF)
			hashes[(_LZP_HASH_SEED*ctx)>>_LZP_HASH_SHIFT] = int32(dstIdx + 7)
			ctx = (ctx << 8) | uint32(w>>56)
			srcIdx += 8
			dstIdx += 8
		}

		if srcIdx >= srcEnd {
			break
		}

		h := (_LZP_HASH_SEED * ctx) >> _LZP_HASH_SHIFT
		ref := int(hashes[h])
		hashes[h] = int32(dstIdx)

		if src[srcIdx] != _LZP_MATCH_FLAG || ref == 0 {
			if dstIdx >= dstEnd {
				return uint(srcIdx), uint(dstIdx), errors.New("LZP inverse transform failed: output buffer too small")
			}

			dst[dstIdx] = src[srcIdx]
			ctx = (ctx << 8) | uint32(dst[dstIdx])
			srcIdx++
			dstIdx++
			continue
		}

		srcIdx++

		if srcIdx >= srcEnd {
			return uint(srcIdx), uint(dstIdx), errors.New("LZP inverse transform failed: invalid data")
		}

		if src[srcIdx] == 0xFF {
			if dstIdx >= dstEnd {
				return uint(srcIdx), uint(dstIdx), errors.New("LZP inverse transform failed: output buffer too small")
			}

			dst[dstIdx] = _LZP_MATCH_FLAG
			ctx = (ctx << 8) | uint32(_LZP_MATCH_FLAG)
			srcIdx++
			dstIdx++
			continue
		}

		mLen := uint64(minMatch)

		if src[srcIdx] == 0xFE {
			for srcIdx < srcEnd && src[srcIdx] == 0xFE {
				srcIdx++
				mLen += 254
			}

			if srcIdx >= srcEnd {
				res = false
				break
			}
		}

		mLen += uint64(src[srcIdx])
		srcIdx++

		if mLen > uint64(dstEnd-dstIdx) {
			res = false
			break
		}

		matchLen := int(mLen)

		if matchLen <= dstIdx-ref {
			copy(dst[dstIdx:], dst[ref:ref+matchLen])
		} else {
			for i := range matchLen {
				dst[dstIdx+i] = dst[ref+i]
			}
		}

		dstIdx += matchLen
		ctx = binary.LittleEndian.Uint32(dst[dstIdx-4:])
	}

	var err error

	if res == false || (srcIdx != srcEnd) {
		err = errors.New("LZP inverse transform failed: output buffer too small")
	}

	return uint(srcIdx), uint(dstIdx), err
}

func (this *LZPCodec) findMatch(src []byte, srcIdx, ref, maxMatch int) int {
	bestLen := 0
	matchLimit := maxMatch - 8

	for bestLen <= matchLimit {
		diff := binary.LittleEndian.Uint64(src[srcIdx+bestLen:]) ^ binary.LittleEndian.Uint64(src[ref+bestLen:])

		if diff != 0 {
			bestLen += (bits.TrailingZeros64(diff) >> 3)
			break
		}

		bestLen += 8
	}

	return bestLen
}

// MaxEncodedLen returns the max size required for the encoding output buffer
func (this LZPCodec) MaxEncodedLen(srcLen int) int {
	if srcLen <= 1024 {
		return srcLen + 16
	}

	return srcLen + srcLen/64
}
