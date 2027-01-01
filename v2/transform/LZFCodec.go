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

const (
	_LZF_HASH_LOG          = 18
	_LZF_SHORT_HASH_LOG    = 15
	_LZF_MIN_MATCH         = 4
	_LZF_MIN_DISTANCE      = 8
	_LZF_MAX_DISTANCE      = (1 << 26) - 2
	_LZF_MAX_MATCH         = 65793
	_LZF_TAIL              = 18
	_LZF_MIN_BLOCK_LENGTH  = 6 + _LZF_TAIL
	_LZF_READ_LENGTH_GUARD = 4
	// With 8 tag bits in 32-bit hashes[], storing (pos + 1) fits up to 2^24 - 1.
	// Since anchor <= count - _LZF_TAIL (count - 18), blocks up to 16 MiB never overflow.
	_LZF_MAX_TAGGED_BLOCK = 1 << 24
	_LZF_POS_MASK         = uint32(0x00FFFFFF)
	_LZF_TAG_MASK         = uint32(0xFF000000)
)

// LZFCodec is a fast raw LZ77 codec intended for use without an entropy coder.
type LZFCodec struct {
	hashes      []int32
	shortHashes []int32
}

// NewLZFCodec creates a new LZFCodec.
func NewLZFCodec() (*LZFCodec, error) {
	return &LZFCodec{}, nil
}

// NewLZFCodecWithCtx creates a new LZFCodec using a configuration map.
func NewLZFCodecWithCtx(_ *map[string]any) (*LZFCodec, error) {
	return NewLZFCodec()
}

// MaxEncodedLen returns the maximum required output buffer size.
func (this *LZFCodec) MaxEncodedLen(srcLen int) int {
	if srcLen <= 1024 {
		return srcLen + 32
	}

	return srcLen + srcLen/64 + 32
}

func hashProductLZF(value uint64) uint64 {
	return (value << 16) * uint64(0xCF1BBCDCB7A56463)
}

func hash4ProductLZF(value uint64) uint64 {
	return (value << 32) * uint64(0xCF1BBCDCB7A56463)
}

func storeHashLZF(hashes []int32, value uint64, hashShift, tagShift uint, pos int, useTag, short bool) {
	var prod uint64
	if short {
		prod = hash4ProductLZF(value)
	} else {
		prod = hashProductLZF(value)
	}

	if useTag {
		tag := uint32(prod>>tagShift) & _LZF_TAG_MASK
		hashes[uint32(prod>>hashShift)] = int32(tag | uint32(pos+1))
	} else {
		hashes[uint32(prod>>hashShift)] = int32(pos)
	}
}

// probeHashLZF looks up the previous position stored for the 4-byte (short) or
// 6-byte prefix in value. It also returns the bucket index, the value to store
// back, and whether the stored 8-bit hash tag matches so misses skip reading src.
func probeHashLZF(hashes []int32, value uint64, hashShift, tagShift uint, pos int, useTag, short bool) (int, uint32, int32, bool) {
	var prod uint64
	if short {
		prod = hash4ProductLZF(value)
	} else {
		prod = hashProductLZF(value)
	}

	idx := uint32(prod >> hashShift)

	if useTag {
		tag := uint32(prod>>tagShift) & _LZF_TAG_MASK
		entry := uint32(hashes[idx])
		tagOk := (entry & _LZF_TAG_MASK) == tag
		// Empty slot is 0, so (0 & _LZF_POS_MASK) - 1 yields -1 without a branch.
		return int(entry&_LZF_POS_MASK) - 1, idx, int32(tag | uint32(pos+1)), tagOk
	}

	return int(hashes[idx]), idx, int32(pos), true
}

func findMatchLZF(src []byte, pos, ref, limit, startLen int) int {
	length := startLen

	for length+8 <= limit {
		diff := binary.LittleEndian.Uint64(src[pos+length:]) ^ binary.LittleEndian.Uint64(src[ref+length:])

		if diff != 0 {
			return length + (bits.TrailingZeros64(diff) >> 3)
		}

		length += 8
	}

	for length < limit && src[pos+length] == src[ref+length] {
		length++
	}

	return length
}

func writeLengthLZF(dst []byte, length int) int {
	if length < 254 {
		dst[0] = byte(length)
		return 1
	}

	if length < 65790 {
		length -= 254
		dst[0] = 254
		dst[1] = byte(length >> 8)
		dst[2] = byte(length)
		return 3
	}

	length -= 255
	dst[0] = 255
	dst[1] = byte(length >> 16)
	dst[2] = byte(length >> 8)
	dst[3] = byte(length)
	return 4
}

func readLengthLZF(src []byte, pos *int, end int) (int, bool) {
	if *pos >= end {
		return 0, false
	}

	length := int(src[*pos])
	(*pos)++

	if length < 254 {
		return length, true
	}

	if length == 254 {
		length += (int(src[*pos]) << 8) | int(src[*pos+1])
		*pos += 2
		return length, true
	}

	length += (int(src[*pos]) << 16) | (int(src[*pos+1]) << 8) | int(src[*pos+2])
	*pos += 3
	return length, true
}

// Forward applies the LZF transform to src and writes the result to dst.
func (this *LZFCodec) Forward(src, dst []byte) (uint, uint, error) {
	if len(src) == 0 || len(dst) == 0 {
		return 0, 0, nil
	}

	count := len(src)

	if count < _LZF_MIN_BLOCK_LENGTH {
		return 0, 0, errors.New("LZF forward transform skip: block too small")
	}

	if len(dst) < this.MaxEncodedLen(count) {
		return 0, 0, errors.New("LZF forward transform skip: output buffer is too small")
	}

	hashLog := _LZF_HASH_LOG
	shortLog := _LZF_SHORT_HASH_LOG

	if count <= 2048 {
		hashLog = 12
		shortLog = 11
	} else if count <= 16384 {
		hashLog = 15
		shortLog = 13
	} else if count <= 131072 {
		hashLog = 17
		shortLog = 14
	}

	hashSize := 1 << hashLog

	if len(this.hashes) < hashSize {
		this.hashes = make([]int32, hashSize)
	}

	shortSize := 1 << shortLog

	if len(this.shortHashes) < shortSize {
		this.shortHashes = make([]int32, shortSize)
	}

	if count <= _LZF_MAX_TAGGED_BLOCK {
		if hashLog == _LZF_HASH_LOG {
			return forwardTaggedDefaultLZF(this.hashes, this.shortHashes, src, dst)
		}

		return forwardLoopLZF(this.hashes, this.shortHashes, src, dst, uint(hashLog), uint(shortLog), true)
	}

	// count > _LZF_MAX_TAGGED_BLOCK (> 16 MiB) always uses _LZF_HASH_LOG.
	return forwardLoopLZF(this.hashes, this.shortHashes, src, dst, _LZF_HASH_LOG, _LZF_SHORT_HASH_LOG, false)
}

// forwardTaggedDefaultLZF specializes the common hashLog == _LZF_HASH_LOG tagged path
// so Go eliminates the useTag branches, uses constant shifts, and drops hash table bounds checks.
func forwardTaggedDefaultLZF(hashes, shortHashes []int32, src, dst []byte) (uint, uint, error) {
	const hashLog = _LZF_HASH_LOG
	const shortLog = _LZF_SHORT_HASH_LOG
	const hashShift = uint(64 - hashLog)
	const tagShift = uint(32 - hashLog)
	const shortShift = uint(64 - shortLog)
	const shortTagShift = uint(32 - shortLog)
	const hashSize = 1 << hashLog
	const shortSize = 1 << shortLog
	hashes = hashes[:hashSize]
	shortHashes = shortHashes[:shortSize]

	count := len(src)
	clear(hashes)
	clear(shortHashes)

	srcEnd := count - _LZF_TAIL
	maxDistance := _LZF_MAX_DISTANCE

	if srcEnd < 4*262144 {
		maxDistance = 262151
	}

	pos := 0
	anchor := 0
	encoded := 5
	repeat := 0
	repStreak := 0
	misses := 0

	for pos < srcEnd-6 {
		ref := -1
		length := 0
		startPos := pos
		currentWord := binary.LittleEndian.Uint64(src[pos:])
		prod0 := hashProductLZF(currentWord)
		idx := uint32(prod0 >> hashShift)
		tag0 := uint32(prod0>>tagShift) & _LZF_TAG_MASK
		entry0 := uint32(hashes[idx])
		tagOk0 := (entry0 & _LZF_TAG_MASK) == tag0
		// Empty slot is 0, so (0 & _LZF_POS_MASK) - 1 yields -1 without a branch.
		candidate := int(entry0&_LZF_POS_MASK) - 1
		store0 := int32(tag0 | uint32(pos+1))

		pos1 := startPos + 1
		nextWord := currentWord >> 8
		isRepeat := false
		matchAtPos1 := false
		// Use the pos+1 bound for both searches to avoid recomputing it.
		remaining := srcEnd - startPos
		maxMatch := min(remaining-1, _LZF_MAX_MATCH)

		// Try the repeat distance at the current and next positions before hash lookups.
		if repeat >= _LZF_MIN_DISTANCE && repeat <= startPos &&
			binary.LittleEndian.Uint32(src[startPos:]) == binary.LittleEndian.Uint32(src[startPos-repeat:]) {
			if pos-candidate >= _LZF_MIN_DISTANCE {
				hashes[idx] = store0
			}

			ref = startPos - repeat
			isRepeat = true
		} else if repeat >= _LZF_MIN_DISTANCE && repeat <= pos1 &&
			binary.LittleEndian.Uint32(src[pos1:]) == binary.LittleEndian.Uint32(src[pos1-repeat:]) {
			if pos-candidate >= _LZF_MIN_DISTANCE {
				hashes[idx] = store0
			}

			pos = pos1
			ref = pos1 - repeat
			isRepeat = true
			matchAtPos1 = true
		} else {
			candidateDistance := pos - candidate
			prefixMatch := tagOk0 && candidate >= 0 && candidateDistance <= maxDistance &&
				((currentWord^binary.LittleEndian.Uint64(src[candidate:]))&uint64(0x0000FFFFFFFFFFFF)) == 0

			if !prefixMatch {
				// Keep a matching candidate while it is too close to encode; later
				// positions may use it once its distance reaches _LZF_MIN_DISTANCE.
				hashes[idx] = store0
			} else if candidateDistance >= _LZF_MIN_DISTANCE {
				hashes[idx] = store0
				ref = candidate
				length = findMatchLZF(src, pos, ref, maxMatch, 6)
			}

			// Fall back to the smaller 4-byte hash table when the 6-byte table misses.
			if ref < 0 {
				prodS := hash4ProductLZF(currentWord)
				hs := uint32(prodS >> shortShift)
				tagS := uint32(prodS>>shortTagShift) & _LZF_TAG_MASK
				entryS := uint32(shortHashes[hs])
				tagOkS := (entryS & _LZF_TAG_MASK) == tagS
				candS := int(entryS&_LZF_POS_MASK) - 1
				storeS := int32(tagS | uint32(pos+1))
				distS := pos - candS
				hitS := tagOkS && candS >= 0 && distS <= maxDistance &&
					binary.LittleEndian.Uint32(src[pos:]) == binary.LittleEndian.Uint32(src[candS:])

				if !hitS {
					shortHashes[hs] = storeS
				} else if distS >= _LZF_MIN_DISTANCE {
					shortHashes[hs] = storeS

					// A 3-byte distance token takes 4 bytes, so require at least 5 matching bytes.
					if distS < 262152 || src[pos+4] == src[candS+4] {
						ref = candS
					}
				}
			}

			if ref < 0 {
				pos += 1 + (misses >> 5)
				misses++
				continue
			}
		}

		if length == 0 {
			length = findMatchLZF(src, pos, ref, maxMatch, _LZF_MIN_MATCH)
		}

		// If startPos also has a valid hash candidate, prefer it when it yields a longer match.
		if matchAtPos1 {
			candidateDistance := startPos - candidate

			if tagOk0 && candidate >= 0 && candidateDistance >= _LZF_MIN_DISTANCE && candidateDistance <= maxDistance &&
				binary.LittleEndian.Uint32(src[startPos+length-3:]) == binary.LittleEndian.Uint32(src[candidate+length-3:]) &&
				((currentWord^binary.LittleEndian.Uint64(src[candidate:]))&uint64(0x0000FFFFFFFFFFFF)) == 0 {
				length0 := findMatchLZF(src, startPos, candidate, maxMatch, 6)

				if length0 > length+1 {
					pos = startPos
					ref = candidate
					length = length0
					isRepeat = false
					matchAtPos1 = false
				}
			}
		}

		// Probe the next position (6-byte table first, then 4-byte table) and prefer
		// a competing match that justifies any extra distance or literal-header bytes.
		if length < remaining {
			prod1 := hashProductLZF(nextWord)
			h1 := uint32(prod1 >> hashShift)
			tag1 := uint32(prod1>>tagShift) & _LZF_TAG_MASK
			entry1 := uint32(hashes[h1])
			tagOk1 := (entry1 & _LZF_TAG_MASK) == tag1
			candidate1 := int(entry1&_LZF_POS_MASK) - 1
			store1 := int32(tag1 | uint32(pos1+1))
			candidateDistance1 := pos1 - candidate1

			// Hash entries always refer to previously scanned positions.
			prefixMatch1 := tagOk1 && candidate1 >= 0 && candidateDistance1 <= maxDistance &&
				((nextWord^binary.LittleEndian.Uint64(src[candidate1:]))&uint64(0x0000FFFFFFFFFFFF)) == 0
			bestC1 := -1

			if candidateDistance1 >= _LZF_MIN_DISTANCE {
				hashes[h1] = store1

				// Test the last four bytes before extending a competing match.
				if prefixMatch1 && binary.LittleEndian.Uint32(src[pos1+length-3:]) == binary.LittleEndian.Uint32(src[candidate1+length-3:]) {
					bestC1 = candidate1
				}
			} else if !prefixMatch1 {
				// Keep a matching candidate while it is too close to encode;
				// later positions may use it once its distance reaches _LZF_MIN_DISTANCE.
				hashes[h1] = store1
			}

			if bestC1 < 0 {
				prodS1 := hash4ProductLZF(nextWord)
				hs1 := uint32(prodS1 >> shortShift)
				tagS1 := uint32(prodS1>>shortTagShift) & _LZF_TAG_MASK
				entryS1 := uint32(shortHashes[hs1])
				tagOkS1 := (entryS1 & _LZF_TAG_MASK) == tagS1
				candS1 := int(entryS1&_LZF_POS_MASK) - 1
				storeS1 := int32(tagS1 | uint32(pos1+1))
				distS1 := pos1 - candS1
				hitS1 := tagOkS1 && candS1 >= 0 && distS1 <= maxDistance &&
					binary.LittleEndian.Uint32(src[pos1:]) == binary.LittleEndian.Uint32(src[candS1:])

				if distS1 >= _LZF_MIN_DISTANCE {
					shortHashes[hs1] = storeS1

					if hitS1 && binary.LittleEndian.Uint32(src[pos1+length-3:]) == binary.LittleEndian.Uint32(src[candS1+length-3:]) {
						bestC1 = candS1
					}
				} else if !hitS1 {
					shortHashes[hs1] = storeS1
				}
			}

			if bestC1 >= 0 {
				length1 := findMatchLZF(src, pos1, bestC1, maxMatch, _LZF_MIN_MATCH)
				take1 := length1 > length+3

				if !take1 {
					v0 := uint32((pos - ref) - _LZF_MIN_DISTANCE)
					w0 := 0

					if !isRepeat {
						if v0 < 1024 {
							w0 = 1
						} else if v0 < 262144 {
							w0 = 2
						} else {
							w0 = 3
						}
					}

					d1 := pos1 - bestC1
					v1 := uint32(d1 - _LZF_MIN_DISTANCE)
					w1 := 0

					if d1 != repeat {
						if v1 < 1024 {
							w1 = 1
						} else if v1 < 262144 {
							w1 = 2
						} else {
							w1 = 3
						}
					}

					penalty := max(w1-w0, 0)

					if pos == anchor && !matchAtPos1 {
						penalty++
					}

					take1 = length1 > length+penalty
				}

				if take1 {
					pos = pos1
					ref = bestC1
					length = length1
				}
			}
		}

		for pos > anchor && ref > 0 && src[pos-1] == src[ref-1] && length < _LZF_MAX_MATCH {
			pos--
			ref--
			length++
		}

		literals := pos - anchor
		lenExtra := length - _LZF_MIN_MATCH
		lenNibble := min(lenExtra, 15)
		distance := pos - ref

		if literals == 1 && distance == repeat {
			// Fused 1-literal + repeat match token 0011MMMM.
			dst[encoded] = byte(0x30 | lenNibble)
			dst[encoded+1] = src[anchor]
			encoded += 2
			repStreak++
		} else {
			if literals > 0 {
				if literals < 32 {
					dst[encoded] = byte(literals - 1)
					encoded++
				} else {
					if literals >= 1<<24 {
						return uint(count), uint(encoded), errors.New("LZF forward transform skip: too many literals")
					}

					dst[encoded] = 0x1F
					encoded++
					encoded += writeLengthLZF(dst[encoded:], literals-32)
				}

				copy(dst[encoded:], src[anchor:anchor+literals])
				encoded += literals
			}

			if distance == repeat {
				dst[encoded] = byte(0x20 | lenNibble)
				encoded++
				repStreak++
			} else {
				value := uint32(distance - _LZF_MIN_DISTANCE)
				width := 1

				if value >= 262144 {
					width = 3
				} else if value >= 1024 {
					width = 2
				}

				dst[encoded] = byte((width << 6) | (int(value&3) << 4) | lenNibble)
				encoded++
				binary.LittleEndian.PutUint32(dst[encoded:], value>>2)
				encoded += width
				repeat = distance
				repStreak = 0
			}
		}

		if lenNibble == 15 {
			encoded += writeLengthLZF(dst[encoded:], lenExtra-15)
		}

		anchor = pos + length

		if repStreak <= 2 {
			startWord := binary.LittleEndian.Uint64(src[pos+2:])
			storeHashLZF(hashes, startWord, hashShift, tagShift, pos+2, true, false)
			storeHashLZF(shortHashes, startWord, shortShift, shortTagShift, pos+2, true, true)

			if length >= 6 {
				storeHashLZF(hashes, startWord>>8, hashShift, tagShift, pos+3, true, false)
				storeHashLZF(hashes, startWord>>16, hashShift, tagShift, pos+4, true, false)
			}

			if length > 24 {
				step := 6 + (length >> 4)
				for p := pos + 6; p < anchor-4; p += step {
					w := binary.LittleEndian.Uint64(src[p:])
					storeHashLZF(hashes, w, hashShift, tagShift, p, true, false)
					storeHashLZF(shortHashes, w, shortShift, shortTagShift, p, true, true)
				}
			}

			tailWord := binary.LittleEndian.Uint64(src[anchor-4:])
			storeHashLZF(hashes, tailWord, hashShift, tagShift, anchor-4, true, false)
			storeHashLZF(hashes, tailWord>>8, hashShift, tagShift, anchor-3, true, false)
			storeHashLZF(hashes, tailWord>>16, hashShift, tagShift, anchor-2, true, false)
			w1 := binary.LittleEndian.Uint64(src[anchor-1:])
			storeHashLZF(hashes, w1, hashShift, tagShift, anchor-1, true, false)
			storeHashLZF(shortHashes, tailWord>>16, shortShift, shortTagShift, anchor-2, true, true)
			storeHashLZF(shortHashes, w1, shortShift, shortTagShift, anchor-1, true, true)
		} else if length > 24 {
			step := 6 + (length >> 4)
			for p := pos + 2; p < anchor; p += step {
				storeHashLZF(hashes, binary.LittleEndian.Uint64(src[p:]), hashShift, tagShift, p, true, false)
			}
		}

		pos = anchor
		misses = 0
	}

	literals := count - anchor

	if literals < 32 {
		dst[encoded] = byte(literals - 1)
		encoded++
	} else {
		if literals >= 1<<24 {
			return uint(count), uint(encoded), errors.New("LZF forward transform skip: too many literals")
		}

		dst[encoded] = 0x1F
		encoded++
		encoded += writeLengthLZF(dst[encoded:], literals-32)
	}

	copy(dst[encoded:], src[anchor:])
	encoded += literals

	if encoded > count-count/100 {
		return uint(count), uint(encoded), errors.New("LZF forward transform skip: no compression")
	}

	flags := 0x20 | ((_LZF_MIN_MATCH - 2) << 1)
	if maxDistance == _LZF_MAX_DISTANCE {
		flags |= 1
	}

	binary.LittleEndian.PutUint32(dst, uint32(count))
	dst[4] = byte(flags)
	return uint(count), uint(encoded), nil
}

func forwardLoopLZF(hashes, shortHashes []int32, src, dst []byte, hashLog, shortLog uint, useTag bool) (uint, uint, error) {
	count := len(src)
	hashSize := 1 << hashLog
	shortSize := 1 << shortLog
	hashShift := 64 - hashLog
	tagShift := 32 - hashLog
	shortShift := 64 - shortLog
	shortTagShift := 32 - shortLog

	if useTag {
		clear(hashes[:hashSize])
		clear(shortHashes[:shortSize])
	} else {
		for i := range hashSize {
			hashes[i] = -1
		}
		for i := range shortSize {
			shortHashes[i] = -1
		}
	}

	srcEnd := count - _LZF_TAIL
	maxDistance := _LZF_MAX_DISTANCE

	if srcEnd < 4*262144 {
		maxDistance = 262151
	}

	pos := 0
	anchor := 0
	encoded := 5
	repeat := 0
	repStreak := 0
	misses := 0

	for pos < srcEnd-6 {
		ref := -1
		length := 0
		startPos := pos
		currentWord := binary.LittleEndian.Uint64(src[pos:])
		candidate, idx, store0, tagOk0 := probeHashLZF(hashes, currentWord, hashShift, tagShift, pos, useTag, false)

		pos1 := startPos + 1
		nextWord := currentWord >> 8
		isRepeat := false
		matchAtPos1 := false
		// Use the pos+1 bound for both searches to avoid recomputing it.
		remaining := srcEnd - startPos
		maxMatch := min(remaining-1, _LZF_MAX_MATCH)

		// Try the repeat distance at the current and next positions before hash lookups.
		if repeat >= _LZF_MIN_DISTANCE && repeat <= startPos &&
			binary.LittleEndian.Uint32(src[startPos:]) == binary.LittleEndian.Uint32(src[startPos-repeat:]) {
			if pos-candidate >= _LZF_MIN_DISTANCE {
				hashes[idx] = store0
			}

			ref = startPos - repeat
			isRepeat = true
		} else if repeat >= _LZF_MIN_DISTANCE && repeat <= pos1 &&
			binary.LittleEndian.Uint32(src[pos1:]) == binary.LittleEndian.Uint32(src[pos1-repeat:]) {
			if pos-candidate >= _LZF_MIN_DISTANCE {
				hashes[idx] = store0
			}

			pos = pos1
			ref = pos1 - repeat
			isRepeat = true
			matchAtPos1 = true
		} else {
			candidateDistance := pos - candidate
			prefixMatch := tagOk0 && candidate >= 0 && candidateDistance <= maxDistance &&
				((currentWord^binary.LittleEndian.Uint64(src[candidate:]))&uint64(0x0000FFFFFFFFFFFF)) == 0

			if !prefixMatch {
				// Keep a matching candidate while it is too close to encode; later
				// positions may use it once its distance reaches _LZF_MIN_DISTANCE.
				hashes[idx] = store0
			} else if candidateDistance >= _LZF_MIN_DISTANCE {
				hashes[idx] = store0
				ref = candidate
				length = findMatchLZF(src, pos, ref, maxMatch, 6)
			}

			// Fall back to the smaller 4-byte hash table when the 6-byte table misses.
			if ref < 0 {
				candS, hs, storeS, tagOkS := probeHashLZF(shortHashes, currentWord, shortShift, shortTagShift, pos, useTag, true)
				distS := pos - candS
				hitS := tagOkS && candS >= 0 && distS <= maxDistance &&
					binary.LittleEndian.Uint32(src[pos:]) == binary.LittleEndian.Uint32(src[candS:])

				if !hitS {
					shortHashes[hs] = storeS
				} else if distS >= _LZF_MIN_DISTANCE {
					shortHashes[hs] = storeS

					// A 3-byte distance token takes 4 bytes, so require at least 5 matching bytes.
					if distS < 262152 || src[pos+4] == src[candS+4] {
						ref = candS
					}
				}
			}

			if ref < 0 {
				pos += 1 + (misses >> 5)
				misses++
				continue
			}
		}

		if length == 0 {
			length = findMatchLZF(src, pos, ref, maxMatch, _LZF_MIN_MATCH)
		}

		// If startPos also has a valid hash candidate, prefer it when it yields a longer match.
		if matchAtPos1 {
			candidateDistance := startPos - candidate

			if tagOk0 && candidate >= 0 && candidateDistance >= _LZF_MIN_DISTANCE && candidateDistance <= maxDistance &&
				binary.LittleEndian.Uint32(src[startPos+length-3:]) == binary.LittleEndian.Uint32(src[candidate+length-3:]) &&
				((currentWord^binary.LittleEndian.Uint64(src[candidate:]))&uint64(0x0000FFFFFFFFFFFF)) == 0 {
				length0 := findMatchLZF(src, startPos, candidate, maxMatch, 6)

				if length0 > length+1 {
					pos = startPos
					ref = candidate
					length = length0
					isRepeat = false
					matchAtPos1 = false
				}
			}
		}

		// Probe the next position (6-byte table first, then 4-byte table) and prefer
		// a competing match that justifies any extra distance or literal-header bytes.
		if length < remaining {
			candidate1, h1, store1, tagOk1 := probeHashLZF(hashes, nextWord, hashShift, tagShift, pos1, useTag, false)
			candidateDistance1 := pos1 - candidate1

			// Hash entries always refer to previously scanned positions.
			prefixMatch1 := tagOk1 && candidate1 >= 0 && candidateDistance1 <= maxDistance &&
				((nextWord^binary.LittleEndian.Uint64(src[candidate1:]))&uint64(0x0000FFFFFFFFFFFF)) == 0
			bestC1 := -1

			if candidateDistance1 >= _LZF_MIN_DISTANCE {
				hashes[h1] = store1

				// Test the last four bytes before extending a competing match.
				if prefixMatch1 && binary.LittleEndian.Uint32(src[pos1+length-3:]) == binary.LittleEndian.Uint32(src[candidate1+length-3:]) {
					bestC1 = candidate1
				}
			} else if !prefixMatch1 {
				// Keep a matching candidate while it is too close to encode;
				// later positions may use it once its distance reaches _LZF_MIN_DISTANCE.
				hashes[h1] = store1
			}

			if bestC1 < 0 {
				candS1, hs1, storeS1, tagOkS1 := probeHashLZF(shortHashes, nextWord, shortShift, shortTagShift, pos1, useTag, true)
				distS1 := pos1 - candS1
				hitS1 := tagOkS1 && candS1 >= 0 && distS1 <= maxDistance &&
					binary.LittleEndian.Uint32(src[pos1:]) == binary.LittleEndian.Uint32(src[candS1:])

				if distS1 >= _LZF_MIN_DISTANCE {
					shortHashes[hs1] = storeS1

					if hitS1 && binary.LittleEndian.Uint32(src[pos1+length-3:]) == binary.LittleEndian.Uint32(src[candS1+length-3:]) {
						bestC1 = candS1
					}
				} else if !hitS1 {
					shortHashes[hs1] = storeS1
				}
			}

			if bestC1 >= 0 {
				length1 := findMatchLZF(src, pos1, bestC1, maxMatch, _LZF_MIN_MATCH)
				take1 := length1 > length+3

				if !take1 {
					v0 := uint32((pos - ref) - _LZF_MIN_DISTANCE)
					w0 := 0

					if !isRepeat {
						if v0 < 1024 {
							w0 = 1
						} else if v0 < 262144 {
							w0 = 2
						} else {
							w0 = 3
						}
					}

					d1 := pos1 - bestC1
					v1 := uint32(d1 - _LZF_MIN_DISTANCE)
					w1 := 0

					if d1 != repeat {
						if v1 < 1024 {
							w1 = 1
						} else if v1 < 262144 {
							w1 = 2
						} else {
							w1 = 3
						}
					}

					penalty := max(w1-w0, 0)

					if pos == anchor && !matchAtPos1 {
						penalty++
					}

					take1 = length1 > length+penalty
				}

				if take1 {
					pos = pos1
					ref = bestC1
					length = length1
				}
			}
		}

		for pos > anchor && ref > 0 && src[pos-1] == src[ref-1] && length < _LZF_MAX_MATCH {
			pos--
			ref--
			length++
		}

		literals := pos - anchor

		// Token bits    Meaning
		// 000LLLLL      For tokens 0x00..0x1E, literal count = LLLLL + 1 (1..31 bytes).
		//               Token 0x1F is followed by an encoded length N for 32 + N literals.
		// 0010MMMM      Repeat-distance match.
		// 0011MMMM      1 literal byte followed immediately by a repeat-distance match.
		// FFDDMMMM      Explicit-distance match (FF=01,10,11); FF selects
		//               1-3 distance bytes and DD holds the low two bits of (distance - 8).
		// For either match type, MMMM=0..14 means length 4..18; MMMM=15
		// adds an extension for (length - 19).
		lenExtra := length - _LZF_MIN_MATCH
		lenNibble := min(lenExtra, 15)
		distance := pos - ref

		if literals == 1 && distance == repeat {
			// Fused 1-literal + repeat match token 0011MMMM.
			dst[encoded] = byte(0x30 | lenNibble)
			dst[encoded+1] = src[anchor]
			encoded += 2
			repStreak++
		} else {
			if literals > 0 {
				if literals < 32 {
					dst[encoded] = byte(literals - 1)
					encoded++
				} else {
					if literals >= 1<<24 {
						return uint(count), uint(encoded), errors.New("LZF forward transform skip: too many literals")
					}

					dst[encoded] = 0x1F
					encoded++
					encoded += writeLengthLZF(dst[encoded:], literals-32)
				}

				copy(dst[encoded:], src[anchor:anchor+literals])
				encoded += literals
			}

			if distance == repeat {
				// Repeat match token 0010MMMM: reuse the last match distance.
				// The fixed prefix is a type marker, not encoded distance bits.
				dst[encoded] = byte(0x20 | lenNibble)
				encoded++
				repStreak++
			} else {
				// Pack (distance - 8): low two bits in DD, remaining bits in
				// 1/2/3 little-endian bytes. One byte covers distances 8..1031;
				// two cover 1032..262151; larger distances use three bytes.
				value := uint32(distance - _LZF_MIN_DISTANCE)
				width := 1

				if value >= 262144 {
					width = 3
				} else if value >= 1024 {
					width = 2
				}

				dst[encoded] = byte((width << 6) | (int(value&3) << 4) | lenNibble)
				encoded++
				binary.LittleEndian.PutUint32(dst[encoded:], value>>2)
				encoded += width
				repeat = distance
				repStreak = 0
			}
		}

		if lenNibble == 15 {
			encoded += writeLengthLZF(dst[encoded:], lenExtra-15)
		}

		anchor = pos + length

		if repStreak <= 2 {
			startWord := binary.LittleEndian.Uint64(src[pos+2:])
			storeHashLZF(hashes, startWord, hashShift, tagShift, pos+2, useTag, false)
			storeHashLZF(shortHashes, startWord, shortShift, shortTagShift, pos+2, useTag, true)

			if length >= 6 {
				storeHashLZF(hashes, startWord>>8, hashShift, tagShift, pos+3, useTag, false)
				storeHashLZF(hashes, startWord>>16, hashShift, tagShift, pos+4, useTag, false)
			}

			if length > 24 {
				step := 6 + (length >> 4)
				for p := pos + 6; p < anchor-4; p += step {
					w := binary.LittleEndian.Uint64(src[p:])
					storeHashLZF(hashes, w, hashShift, tagShift, p, useTag, false)
					storeHashLZF(shortHashes, w, shortShift, shortTagShift, p, useTag, true)
				}
			}

			tailWord := binary.LittleEndian.Uint64(src[anchor-4:])
			storeHashLZF(hashes, tailWord, hashShift, tagShift, anchor-4, useTag, false)
			storeHashLZF(hashes, tailWord>>8, hashShift, tagShift, anchor-3, useTag, false)
			storeHashLZF(hashes, tailWord>>16, hashShift, tagShift, anchor-2, useTag, false)
			w1 := binary.LittleEndian.Uint64(src[anchor-1:])
			storeHashLZF(hashes, w1, hashShift, tagShift, anchor-1, useTag, false)
			storeHashLZF(shortHashes, tailWord>>16, shortShift, shortTagShift, anchor-2, useTag, true)
			storeHashLZF(shortHashes, w1, shortShift, shortTagShift, anchor-1, useTag, true)
		} else if length > 24 {
			step := 6 + (length >> 4)
			for p := pos + 2; p < anchor; p += step {
				storeHashLZF(hashes, binary.LittleEndian.Uint64(src[p:]), hashShift, tagShift, p, useTag, false)
			}
		}

		pos = anchor
		misses = 0
	}

	literals := count - anchor

	if literals < 32 {
		dst[encoded] = byte(literals - 1)
		encoded++
	} else {
		if literals >= 1<<24 {
			return uint(count), uint(encoded), errors.New("LZF forward transform skip: too many literals")
		}

		dst[encoded] = 0x1F
		encoded++
		encoded += writeLengthLZF(dst[encoded:], literals-32)
	}

	copy(dst[encoded:], src[anchor:])
	encoded += literals

	if encoded > count-count/100 {
		return uint(count), uint(encoded), errors.New("LZF forward transform skip: no compression")
	}

	flags := 0x20 | ((_LZF_MIN_MATCH - 2) << 1)
	if maxDistance == _LZF_MAX_DISTANCE {
		flags |= 1
	}

	binary.LittleEndian.PutUint32(dst, uint32(count))
	dst[4] = byte(flags)
	return uint(count), uint(encoded), nil
}

// Inverse applies the inverse LZF transform to src and writes the result to dst.
func (this *LZFCodec) Inverse(src, dst []byte) (uint, uint, error) {
	if len(src) == 0 || len(dst) == 0 {
		return 0, 0, nil
	}

	count := len(src)
	if count < 6 || cap(src) < _LZF_READ_LENGTH_GUARD || count > cap(src)-_LZF_READ_LENGTH_GUARD {
		return 0, 0, errors.New("LZF inverse transform failed: invalid input or missing guard bytes")
	}

	if len(dst) < 15 || &src[0] == &dst[0] {
		return 0, 0, errors.New("LZF inverse transform failed: invalid output buffer")
	}

	src = src[:count+_LZF_READ_LENGTH_GUARD]
	size := uint64(binary.LittleEndian.Uint32(src))

	if size < uint64(_LZF_MIN_BLOCK_LENGTH) || size > uint64(len(dst)-15) {
		return 0, 0, errors.New("LZF inverse transform failed: invalid output size")
	}

	flags := int(src[4])
	if flags&0xC0 != 0 {
		return 0, 0, errors.New("LZF inverse transform failed: invalid flags")
	}

	fusedRep1 := (flags & 0x20) != 0
	matchBase := 0x30
	extLitTok := 0x2F
	extLitBase := 48
	if fusedRep1 {
		matchBase = 0x20
		extLitTok = 0x1F
		extLitBase = 32
	}

	minMatch := ((flags >> 1) & 15) + 2
	maxDistance := 262151

	if flags&1 != 0 {
		maxDistance = _LZF_MAX_DISTANCE
	}

	oend := int(size)
	oLimit := oend - _LZF_TAIL
	oSafe64 := 0
	if oend >= 64 {
		oSafe64 = oend - 64
	}

	ip := 5
	op := 0
	repeat := 0
	token := int(src[ip])
	ip++

	for {
		if token < matchBase {
			// Standalone literal tokens encode lengths 1..(extLitBase-1);
			// extLitTok extends from extLitBase bytes.
			literals := token + 1

			if token < 16 && oend-op >= 16+_LZF_TAIL && count-ip >= 16+_LZF_TAIL {
				binary.LittleEndian.PutUint64(dst[op:], binary.LittleEndian.Uint64(src[ip:]))
				binary.LittleEndian.PutUint64(dst[op+8:], binary.LittleEndian.Uint64(src[ip+8:]))
				op += literals
				ip += literals
				// A literal run is normally followed immediately by a match token; skip loop re-dispatch.
				token = int(src[ip])
				ip++

				if token < matchBase {
					continue
				}
			} else {
				if token == extLitTok {
					extra, ok := readLengthLZF(src, &ip, count)
					if !ok {
						return uint(ip), uint(op), errors.New("LZF inverse transform failed: truncated literal length")
					}

					literals = extLitBase + extra
				}

				if literals == count-ip {
					if literals < _LZF_TAIL || literals != oend-op {
						return uint(ip), uint(op), errors.New("LZF inverse transform failed: invalid final literals")
					}

					copy(dst[op:op+literals], src[ip:ip+literals])
					op += literals
					return uint(count), uint(op), nil
				}

				if literals > oLimit-op || literals > count-ip-_LZF_TAIL {
					return uint(ip), uint(op), errors.New("LZF inverse transform failed: invalid literal length")
				}

				// Emit literals (64-byte unrolled loop when both buffers have safe headroom).
				inRem := count - ip

				if literals <= oSafe64-op && inRem >= 64 && literals <= inRem-64 {
					i := 0
					for {
						binary.LittleEndian.PutUint64(dst[op+i:], binary.LittleEndian.Uint64(src[ip+i:]))
						binary.LittleEndian.PutUint64(dst[op+i+8:], binary.LittleEndian.Uint64(src[ip+i+8:]))
						binary.LittleEndian.PutUint64(dst[op+i+16:], binary.LittleEndian.Uint64(src[ip+i+16:]))
						binary.LittleEndian.PutUint64(dst[op+i+24:], binary.LittleEndian.Uint64(src[ip+i+24:]))
						binary.LittleEndian.PutUint64(dst[op+i+32:], binary.LittleEndian.Uint64(src[ip+i+32:]))
						binary.LittleEndian.PutUint64(dst[op+i+40:], binary.LittleEndian.Uint64(src[ip+i+40:]))
						binary.LittleEndian.PutUint64(dst[op+i+48:], binary.LittleEndian.Uint64(src[ip+i+48:]))
						binary.LittleEndian.PutUint64(dst[op+i+56:], binary.LittleEndian.Uint64(src[ip+i+56:]))
						i += 64
						if i >= literals {
							break
						}
					}
				} else {
					i := 0
					for {
						binary.LittleEndian.PutUint64(dst[op+i:], binary.LittleEndian.Uint64(src[ip+i:]))
						binary.LittleEndian.PutUint64(dst[op+i+8:], binary.LittleEndian.Uint64(src[ip+i+8:]))
						i += 16
						if i >= literals {
							break
						}
					}
				}

				ip += literals
				op += literals

				if ip >= count {
					return uint(ip), uint(op), errors.New("LZF inverse transform failed: missing final literal run")
				}

				token = int(src[ip])
				ip++

				if token < matchBase {
					continue
				}
			}
		}

		// Match token: repeat (0010MMMM / 0011MMMM), or
		// FFDDMMMM carrying one to three explicit distance bytes.
		distance := repeat
		width := token >> 6

		if width != 0 {
			if width > count-ip {
				return uint(ip), uint(op), errors.New("LZF inverse transform failed: truncated distance")
			}

			mask := uint32(1)<<(8*width) - 1
			value := binary.LittleEndian.Uint32(src[ip:]) & mask
			distance = int((value<<2)|uint32((token>>4)&3)) + _LZF_MIN_DISTANCE
			ip += width
		} else if fusedRep1 && (token&0x10) != 0 {
			// 0x30..0x3F: 1 literal byte followed immediately by a repeat match.
			if ip >= count || op >= oLimit {
				return uint(ip), uint(op), errors.New("LZF inverse transform failed: truncated repeat literal")
			}

			dst[op] = src[ip]
			op++
			ip++
		}

		length := token & 15
		if distance < _LZF_MIN_DISTANCE || distance > maxDistance || distance > op {
			return uint(ip), uint(op), errors.New("LZF inverse transform failed: invalid distance")
		}

		if length == 15 {
			extra, ok := readLengthLZF(src, &ip, count)
			if !ok {
				return uint(ip), uint(op), errors.New("LZF inverse transform failed: truncated match length")
			}

			length += extra
		}

		length += minMatch
		if length > oLimit-op {
			return uint(ip), uint(op), errors.New("LZF inverse transform failed: invalid match length")
		}

		ref := op - distance
		repeat = distance

		// For matches up to 20 bytes, a fixed 20-byte copy in 8/8/4-byte chunks
		// is safe for all distance >= 8 because length >= 2 and length <= oend - op - 18
		// imply op + 20 <= oend.
		if length <= 20 {
			binary.LittleEndian.PutUint64(dst[op:], binary.LittleEndian.Uint64(dst[ref:]))
			binary.LittleEndian.PutUint64(dst[op+8:], binary.LittleEndian.Uint64(dst[ref+8:]))
			binary.LittleEndian.PutUint32(dst[op+16:], binary.LittleEndian.Uint32(dst[ref+16:]))
			op += length
		} else {
			mEnd := op + length

			if distance >= 16 {
				if mEnd <= oSafe64 {
					for {
						binary.LittleEndian.PutUint64(dst[op:], binary.LittleEndian.Uint64(dst[ref:]))
						binary.LittleEndian.PutUint64(dst[op+8:], binary.LittleEndian.Uint64(dst[ref+8:]))
						binary.LittleEndian.PutUint64(dst[op+16:], binary.LittleEndian.Uint64(dst[ref+16:]))
						binary.LittleEndian.PutUint64(dst[op+24:], binary.LittleEndian.Uint64(dst[ref+24:]))
						binary.LittleEndian.PutUint64(dst[op+32:], binary.LittleEndian.Uint64(dst[ref+32:]))
						binary.LittleEndian.PutUint64(dst[op+40:], binary.LittleEndian.Uint64(dst[ref+40:]))
						binary.LittleEndian.PutUint64(dst[op+48:], binary.LittleEndian.Uint64(dst[ref+48:]))
						binary.LittleEndian.PutUint64(dst[op+56:], binary.LittleEndian.Uint64(dst[ref+56:]))
						op += 64
						ref += 64
						if op >= mEnd {
							break
						}
					}
				} else {
					for {
						binary.LittleEndian.PutUint64(dst[op:], binary.LittleEndian.Uint64(dst[ref:]))
						binary.LittleEndian.PutUint64(dst[op+8:], binary.LittleEndian.Uint64(dst[ref+8:]))
						op += 16
						ref += 16
						if op >= mEnd {
							break
						}
					}
				}
			} else {
				for {
					binary.LittleEndian.PutUint64(dst[op:], binary.LittleEndian.Uint64(dst[ref:]))
					op += 8
					ref += 8
					if op >= mEnd {
						break
					}
				}
			}

			op = mEnd
		}

		if ip >= count {
			break
		}

		token = int(src[ip])
		ip++
	}

	return uint(ip), uint(op), errors.New("LZF inverse transform failed: missing final literal run")
}
