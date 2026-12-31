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

// Implementation of an escaped RLE
// Run length encoding:
// RUN_LEN_ENCODE1 = 224 => RUN_LEN_ENCODE2 = 31*224 = 6944
// 4    <= runLen < 224+4      -> 1 byte
// 228  <= runLen < 6944+228   -> 2 bytes
// 7172 <= runLen < 65535+7172 -> 3 bytes

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math/bits"
	"strings"

	internal "github.com/flanglet/kanzi-go/v2/internal"
)

const (
	_RLT_RUN_LEN_ENCODE1  = 224                               // used to encode run length
	_RLT_RUN_LEN_ENCODE2  = (255 - _RLT_RUN_LEN_ENCODE1) << 8 // used to encode run length
	_RLT_RUN_THRESHOLD    = 3
	_RLT_MAX_RUN          = 0xFFFF + _RLT_RUN_LEN_ENCODE2 + _RLT_RUN_THRESHOLD - 1
	_RLT_MAX_RUN8         = _RLT_MAX_RUN - 8
	_RLT_MIN_BLOCK_LENGTH = 16
)

// RLT a Run Length Transform with escape symbol
type RLT struct {
	ctx       *map[string]any
	bsVersion uint
}

// NewRLT creates a new instance of RLT
func NewRLT() (*RLT, error) {
	this := &RLT{bsVersion: 8}
	return this, nil
}

// NewRLTWithCtx creates a new instance of RLT using a
// configuration map as parameter.
func NewRLTWithCtx(ctx *map[string]any) (*RLT, error) {
	bsVersion := uint(8)

	if ctx != nil {
		if val, containsKey := (*ctx)["bsVersion"]; containsKey {
			var ok bool
			bsVersion, ok = val.(uint)

			if !ok {
				return nil, errors.New("RLT: invalid bitstream version type")
			}
		}
	}

	this := &RLT{ctx: ctx, bsVersion: bsVersion}
	return this, nil
}

// Forward applies the function to the src and writes the result
// to the destination. Returns number of bytes read, number of bytes
// written and possibly an error.
func (this *RLT) Forward(src, dst []byte) (uint, uint, error) {
	if len(src) == 0 || len(dst) == 0 {
		return 0, 0, nil
	}

	if len(src) < _RLT_MIN_BLOCK_LENGTH {
		return 0, 0, errors.New("RLT forward transform skip: input buffer is too small")
	}

	if &src[0] == &dst[0] {
		return 0, 0, errors.New("Input and output buffers cannot be equal")
	}

	if n := this.MaxEncodedLen(len(src)); len(dst) < n {
		return 0, 0, fmt.Errorf("RLT forward transform skip: output buffer is too small - size: %d, required %d", len(dst), n)
	}

	dt := internal.DT_UNDEFINED
	isTPAQ := false

	if this.ctx != nil {
		if val, containsKey := (*this.ctx)["dataType"]; containsKey {
			var ok bool
			dt, ok = val.(internal.DataType)

			if ok == false {
				return 0, 0, errors.New("RLT forward transform failed: invalid data type")
			}

			if dt == internal.DT_DNA || dt == internal.DT_BASE64 || dt == internal.DT_UTF8 {
				return 0, 0, fmt.Errorf("RLT forward transform skip")
			}
		}
		if val, containsKey := (*this.ctx)["entropy"]; containsKey {
			entropyName, ok := val.(string)
			if !ok {
				return 0, 0, errors.New("RLT forward transform failed: invalid entropy type")
			}
			entropyType := strings.ToUpper(entropyName)
			isTPAQ = (entropyType == "TPAQ") || (entropyType == "TPAQX")
		}
	}

	freqs := [256]int{}
	internal.ComputeHistogram(src, freqs[:], true, false)

	if dt == internal.DT_UNDEFINED {
		dt = internal.DetectSimpleType(len(src), freqs[:])

		if this.ctx != nil && dt != internal.DT_UNDEFINED {
			(*this.ctx)["dataType"] = dt
		}

		if dt == internal.DT_DNA || dt == internal.DT_BASE64 || dt == internal.DT_UTF8 {
			return 0, 0, fmt.Errorf("RLT forward transform skip")
		}
	}

	minRun := 4

	if isTPAQ {
		binBytes := 0
		maxFreq := 0

		for i, f := range &freqs {
			if f > maxFreq {
				maxFreq = f
			}
			if i >= 128 {
				binBytes += f
			}
		}

		// Keep 4-byte runs as literals for TPAQ on text/structured data (binBytes < 12.5%)
		// and on heavily skewed blocks (maxFreq >= 50%); encode them on binaries.
		if binBytes < (len(src)>>3) || maxFreq >= (len(src)>>1) {
			minRun = 5
		}
	}

	minIdx := 0

	// Select escape symbol
	if freqs[minIdx] > 0 {
		for i, f := range &freqs {
			if f < freqs[minIdx] {
				minIdx = i

				if f == 0 {
					break
				}
			}
		}
	}
	escape := byte(minIdx)
	hasEscape := freqs[minIdx] > 0
	srcIdx, dstIdx := 0, 0
	srcEnd, dstEnd := len(src), len(dst)
	srcEnd8 := srcEnd - 8
	res := true
	dst[dstIdx] = escape
	dstIdx++
	dst[dstIdx] = byte(minRun)
	dstIdx++
	const MASK_01_6 uint64 = (0x00000101 << 32) | 0x01010101
	const MASK_80_6 uint64 = (0x00008080 << 32) | 0x80808080
	const MASK_01_8 uint64 = (0x01010101 << 32) | 0x01010101
	escMask := MASK_01_6 * uint64(escape)
	runMask := uint64(0x00FFFFFF)
	if minRun == 5 {
		runMask = 0xFFFFFFFF
	}

	// Main loop: load 8 bytes at a time and test whether the leading minRun bytes
	// are identical ((d1 & runMask) == 0). If not, copy 6 literal bytes at once
	// whenever the 6 leading positions contain no 3-byte repeat and no escape byte.
	if hasEscape == false {
		for srcIdx < srcEnd8 {
			x := binary.LittleEndian.Uint64(src[srcIdx:])
			d1 := x ^ (x >> 8)

			if (d1 & runMask) != 0 {
				d2 := d1 | (d1 >> 8)
				z := ((d2 - MASK_01_6) & ^d2) & MASK_80_6

				if (z == 0) && (dstIdx+8 <= dstEnd) {
					binary.LittleEndian.PutUint64(dst[dstIdx:], x)
					srcIdx += 6
					dstIdx += 6
					continue
				}

				if dstIdx >= dstEnd {
					res = false
					break
				}

				dst[dstIdx] = byte(x)
				dstIdx++
				srcIdx++
				continue
			}

			cur := byte(x)
			v64 := MASK_01_8 * uint64(cur)
			diff0 := x ^ v64
			var run int

			if diff0 != 0 {
				run = bits.TrailingZeros64(diff0) >> 3
				srcIdx += run
			} else {
				run = 8
				srcIdx += 8

				for (run < _RLT_MAX_RUN8) && (srcIdx <= srcEnd8) {
					diff := binary.LittleEndian.Uint64(src[srcIdx:]) ^ v64

					if diff == 0 {
						srcIdx += 8
						run += 8
					} else {
						n := bits.TrailingZeros64(diff) >> 3
						srcIdx += n
						run += n
						break
					}
				}

				for (run < _RLT_MAX_RUN) && (srcIdx < srcEnd) && (src[srcIdx] == cur) {
					srcIdx++
					run++
				}
			}

			if dstIdx+6 >= dstEnd {
				res = false
				break
			}

			dstIdx += emitRunLength(dst[dstIdx:], run, escape, cur)
		}
	} else {
		for srcIdx < srcEnd8 {
			x := binary.LittleEndian.Uint64(src[srcIdx:])
			d1 := x ^ (x >> 8)

			if (d1 & runMask) != 0 {
				d2 := d1 | (d1 >> 8)
				e := x ^ escMask
				z := (((d2 - MASK_01_6) & ^d2) | ((e - MASK_01_6) & ^e)) & MASK_80_6

				if (z == 0) && (dstIdx+8 <= dstEnd) {
					binary.LittleEndian.PutUint64(dst[dstIdx:], x)
					srcIdx += 6
					dstIdx += 6
					continue
				}

				cur := byte(x)

				if cur != escape {
					if dstIdx >= dstEnd {
						res = false
						break
					}

					dst[dstIdx] = cur
					dstIdx++
					srcIdx++
				} else {
					if dstIdx+2 >= dstEnd {
						res = false
						break
					}

					dst[dstIdx] = escape
					dstIdx++
					dst[dstIdx] = 0
					dstIdx++
					srcIdx++
				}

				continue
			}

			cur := byte(x)
			v64 := MASK_01_8 * uint64(cur)
			diff0 := x ^ v64
			var run int

			if diff0 != 0 {
				run = bits.TrailingZeros64(diff0) >> 3
				srcIdx += run
			} else {
				run = 8
				srcIdx += 8

				for (run < _RLT_MAX_RUN8) && (srcIdx <= srcEnd8) {
					diff := binary.LittleEndian.Uint64(src[srcIdx:]) ^ v64

					if diff == 0 {
						srcIdx += 8
						run += 8
					} else {
						n := bits.TrailingZeros64(diff) >> 3
						srcIdx += n
						run += n
						break
					}
				}

				for (run < _RLT_MAX_RUN) && (srcIdx < srcEnd) && (src[srcIdx] == cur) {
					srcIdx++
					run++
				}
			}

			if dstIdx+6 >= dstEnd {
				res = false
				break
			}

			dstIdx += emitRunLength(dst[dstIdx:], run, escape, cur)
		}
	}

	if res == true {
		// Emit the last few bytes
		for srcIdx < srcEnd {
			cur := src[srcIdx]
			srcIdx++
			run := 1

			for (srcIdx < srcEnd) && (src[srcIdx] == cur) {
				srcIdx++
				run++
			}

			if run >= minRun {
				if dstIdx+6 >= dstEnd {
					res = false
					break
				}

				dstIdx += emitRunLength(dst[dstIdx:], run, escape, cur)
			} else if cur != escape {
				if dstIdx+run >= dstEnd {
					res = false
					break
				}

				for ; run > 0; run-- {
					dst[dstIdx] = cur
					dstIdx++
				}
			} else {
				if dstIdx+(2*run) >= dstEnd {
					res = false
					break
				}

				for ; run > 0; run-- {
					dst[dstIdx] = escape
					dstIdx++
					dst[dstIdx] = 0
					dstIdx++
				}
			}
		}

		res = res && srcIdx == srcEnd
	}

	var err error
	maxDst := srcIdx
	if srcIdx >= 1024 {
		// Require a stronger reduction (>= 3.1%) when every byte value is present so
		// literal escape pairs do not hurt downstream compression on binary/multimedia blocks.
		if hasEscape {
			maxDst -= srcIdx >> 5
		} else {
			maxDst -= srcIdx >> 10
		}
	}
	if !res {
		err = errors.New("RLT forward transform skip: output buffer is too small")
	} else if dstIdx >= maxDst {
		err = errors.New("RLT forward transform skip: no compression")
	}
	return uint(srcIdx), uint(dstIdx), err
}

func emitRunLength(dst []byte, run int, escape, val byte) int {
	dst[0] = val
	dst[1] = 0
	dstIdx := 1
	if val == escape {
		dstIdx = 2
	}
	dst[dstIdx] = escape
	dstIdx++
	run -= _RLT_RUN_THRESHOLD

	// Encode run length
	if run < _RLT_RUN_LEN_ENCODE1 {
		dst[dstIdx] = byte(run)
		return dstIdx + 1
	}

	if run < _RLT_RUN_LEN_ENCODE2 {
		run -= _RLT_RUN_LEN_ENCODE1
		dst[dstIdx] = byte(_RLT_RUN_LEN_ENCODE1 + (run >> 8))
		dstIdx++
	} else {
		run -= _RLT_RUN_LEN_ENCODE2
		dst[dstIdx] = byte(0xFF)
		dst[dstIdx+1] = byte(run >> 8)
		dstIdx += 2
	}

	dst[dstIdx] = byte(run)
	return dstIdx + 1
}

// Inverse applies the reverse function to the src and writes the result
// to the destination. Returns number of bytes read, number of bytes
// written and possibly an error.
func (this *RLT) Inverse(src, dst []byte) (uint, uint, error) {
	if len(src) == 0 || len(dst) == 0 {
		return 0, 0, nil
	}

	if &src[0] == &dst[0] {
		return 0, 0, errors.New("Input and output buffers cannot be equal")
	}

	srcIdx := 0
	dstIdx := 0
	srcEnd := len(src)
	dstEnd := len(dst)
	escape := src[srcIdx]
	srcIdx++
	var err error

	// Older streams have no minimum field and allow runs of four.
	minRun := 4

	if this.bsVersion >= 8 {
		if srcIdx >= srcEnd {
			return uint(srcIdx), uint(dstIdx), errors.New("RLT inverse transform failed: invalid data")
		}

		minRun = int(src[srcIdx])
		srcIdx++

		if minRun != 4 && minRun != 5 {
			return uint(srcIdx), uint(dstIdx), errors.New("RLT inverse transform failed: invalid minimum run length")
		}
	}

	if srcIdx >= srcEnd {
		return uint(srcIdx), uint(dstIdx), errors.New("RLT inverse transform failed: invalid data")
	}

	if src[srcIdx] == escape {
		srcIdx++

		// The data cannot start with a run but may start with an escape literal
		if srcIdx < srcEnd && src[srcIdx] != 0 {
			return uint(srcIdx), uint(dstIdx), errors.New("RLT inverse transform failed: input starts with a run")
		}

		if srcIdx >= srcEnd || dstIdx >= dstEnd {
			return uint(srcIdx), uint(dstIdx), errors.New("RLT inverse transform failed: invalid data")
		}

		srcIdx++
		dst[dstIdx] = escape
		dstIdx++
	}

	// Main loop
	for srcIdx < srcEnd {
		if src[srcIdx] != escape {
			// Literal
			if dstIdx >= dstEnd {
				err = errors.New("RLT inverse transform failed: invalid data")
				break
			}

			dst[dstIdx] = src[srcIdx]
			srcIdx++
			dstIdx++
			continue
		}

		srcIdx++

		if srcIdx >= srcEnd {
			err = errors.New("RLT inverse transform failed: invalid data")
			break
		}

		run := int(src[srcIdx])
		srcIdx++

		if run == 0 {
			// Just an escape symbol, not a run
			if dstIdx >= dstEnd {
				err = errors.New("RLT inverse transform failed: invalid data")
				break
			}

			dst[dstIdx] = escape
			dstIdx++
			continue
		}

		// Decode the length
		if run == 0xFF {
			if srcIdx+1 >= srcEnd {
				err = errors.New("RLT inverse transform failed: invalid data")
				break
			}

			run = (int(src[srcIdx]) << 8) | int(src[srcIdx+1])
			srcIdx += 2
			run += _RLT_RUN_LEN_ENCODE2
		} else if run >= _RLT_RUN_LEN_ENCODE1 {
			if srcIdx >= srcEnd {
				err = errors.New("RLT inverse transform failed: invalid data")
				break
			}

			run = ((run - _RLT_RUN_LEN_ENCODE1) << 8) | int(src[srcIdx])
			run += _RLT_RUN_LEN_ENCODE1
			srcIdx++
		}

		run += (_RLT_RUN_THRESHOLD - 1)

		// Sanity check
		if run < minRun-1 || run > _RLT_MAX_RUN || run > dstEnd-dstIdx || dstIdx == 0 {
			err = errors.New("RLT inverse transform failed: invalid run length")
			break
		}

		// Emit 'run' times the previous byte
		val := dst[dstIdx-1]
		d := dst[dstIdx : dstIdx+run]

		for i := range d {
			d[i] = val
		}

		dstIdx += run
	}

	if err == nil && srcIdx != srcEnd {
		err = errors.New("RLT inverse transform failed: invalid data")
	}

	return uint(srcIdx), uint(dstIdx), err
}

// MaxEncodedLen returns the max size required for the encoding output buffer
func (this *RLT) MaxEncodedLen(srcLen int) int {
	if srcLen <= 512 {
		return srcLen + 32
	}

	return srcLen
}
