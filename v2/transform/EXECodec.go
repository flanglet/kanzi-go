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
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"math/bits"

	internal "github.com/flanglet/kanzi-go/v2/internal"
)

// EXECodec is a codec that replaces relative jumps addresses with
// absolute ones in X86 code (to improve entropy coding).

const (
	_EXE_X86_MASK_JUMP        = 0xFE
	_EXE_X86_INSTRUCTION_JUMP = 0xE8
	_EXE_X86_INSTRUCTION_JCC  = 0x80
	_EXE_X86_TWO_BYTE_PREFIX  = 0x0F
	_EXE_X86_MASK_JCC         = 0xF0
	_EXE_X86_ESCAPE           = 0x9B
	_EXE_NOT_EXE              = 0x80
	_EXE_X86                  = 0x40
	_EXE_ARM64                = 0x20
	_EXE_MASK_DT              = 0x0F
	_EXE_X86_ADDR_MASK        = (1 << 24) - 1
	_EXE_MASK_ADDRESS         = 0xF0F0F0F0
	_EXE_ARM_B_ADDR_MASK      = (1 << 26) - 1
	_EXE_ARM_B_OPCODE_MASK    = 0xFFFFFFFF ^ _EXE_ARM_B_ADDR_MASK
	_EXE_ARM_B_ADDR_SGN_MASK  = 1 << 25
	_EXE_ARM_OPCODE_B         = 0x14000000 // 6 bit opcode
	_EXE_ARM_OPCODE_BL        = 0x94000000 // 6 bit opcode
	_EXE_ARM_CB_REG_BITS      = 5          // lowest bits for register
	_EXE_ARM_CB_ADDR_MASK     = 0x00FFFFE0 // 18 bit addr mask
	_EXE_ARM_CB_ADDR_SGN_MASK = 1 << 18
	_EXE_ARM_CB_OPCODE_MASK   = 0x7F000000
	_EXE_ARM_OPCODE_CBZ       = 0x34000000 // 8 bit opcode
	_EXE_ARM_OPCODE_CBNZ      = 0x35000000 // 8 bit opcode
	_EXE_WIN_PE               = 0x00004550
	_EXE_WIN_X86_ARCH         = 0x014C
	_EXE_WIN_AMD64_ARCH       = 0x8664
	_EXE_WIN_ARM64_ARCH       = 0xAA64
	_EXE_ELF_X86_ARCH         = 0x03
	_EXE_ELF_AMD64_ARCH       = 0x3E
	_EXE_ELF_ARM64_ARCH       = 0xB7
	_EXE_MAC_AMD64_ARCH       = 0x01000007
	_EXE_MAC_ARM64_ARCH       = 0x0100000C
	_EXE_MAC_MH_EXECUTE       = 0x02
	_EXE_MAC_LC_SEGMENT       = 0x01
	_EXE_MAC_LC_SEGMENT64     = 0x19
	_EXE_MIN_BLOCK_SIZE       = 4096
	_EXE_MAX_BLOCK_SIZE       = (1 << (26 + 2)) - 1 // max offset << 2

)

// EXECodec a codec for x86 code
type EXECodec struct {
	ctx          *map[string]any
	isBsVersion2 bool
}

// NewEXECodec creates a new instance of EXECodec
func NewEXECodec() (*EXECodec, error) {
	this := &EXECodec{}
	this.isBsVersion2 = false
	return this, nil
}

// NewEXECodecWithCtx creates a new instance of EXECodec using a
// configuration map as parameter.
func NewEXECodecWithCtx(ctx *map[string]any) (*EXECodec, error) {
	this := &EXECodec{}
	this.ctx = ctx
	bsVersion := uint(2)

	if ctx != nil {
		if val, containsKey := (*ctx)["bsVersion"]; containsKey {
			var ok bool
			bsVersion, ok = val.(uint)

			if ok == false {
				return nil, errors.New("Exe codec: invalid bitstream version type")
			}
		}
	}

	this.isBsVersion2 = bsVersion < 3
	return this, nil
}

// Forward applies the function to the src and writes the result
// to the destination. Returns number of bytes read, number of bytes
// written and possibly an error. If the source data does not represent
// X86 code, an error is returned.
func (this *EXECodec) Forward(src, dst []byte) (uint, uint, error) {
	if len(src) == 0 || len(dst) == 0 {
		return 0, 0, nil
	}

	if &src[0] == &dst[0] {
		return 0, 0, errors.New("Input and output buffers cannot be equal")
	}

	count := len(src)

	if count < _EXE_MIN_BLOCK_SIZE {
		return 0, 0, fmt.Errorf("ExeCodec forward failed: Block too small - size: %d, min %d)", count, _EXE_MIN_BLOCK_SIZE)
	}

	if count > _EXE_MAX_BLOCK_SIZE {
		return 0, 0, fmt.Errorf("ExeCodec forward failed: Block too big - size: %d, max %d", count, _EXE_MAX_BLOCK_SIZE)
	}

	if n := this.MaxEncodedLen(count); len(dst) < n {
		return 0, 0, fmt.Errorf("ExeCodec forward transform skip: Output buffer too small - size: %d, required %d", len(dst), n)
	}

	if this.ctx != nil {
		if val, containsKey := (*this.ctx)["dataType"]; containsKey {
			dt, ok := val.(internal.DataType)

			if ok == false {
				return 0, 0, errors.New("ExeCodec forward transform failed: invalid data type")
			}

			if dt != internal.DT_UNDEFINED && dt != internal.DT_EXE && dt != internal.DT_BIN {
				return 0, 0, fmt.Errorf("ExeCodec forward transform skip: Input is not an executable")
			}
		}
	}

	codeStart := 0
	codeEnd := count
	mode := detectExeType(src, &codeStart, &codeEnd)

	if mode&_EXE_NOT_EXE != 0 {
		if this.ctx != nil {
			(*this.ctx)["dataType"] = internal.DataType(mode & _EXE_MASK_DT)
		}

		return 0, 0, fmt.Errorf("ExeCodec forward transform skip: Input is not an executable")
	}

	mode &= ^byte(_EXE_MASK_DT)
	var read uint
	var written uint
	var err error

	if mode == _EXE_X86 {
		read, written, err = this.forwardX86(src, dst, codeStart, codeEnd)
	} else if mode == _EXE_ARM64 {
		read, written, err = this.forwardARM(src, dst, codeStart, codeEnd)
	} else {
		return 0, 0, fmt.Errorf("ExeCodec forward transform skip: Input is not a supported executable format")
	}

	if err == nil && this.ctx != nil {
		(*this.ctx)["dataType"] = internal.DT_EXE
	}

	return read, written, err
}

func (this *EXECodec) forwardX86(src, dst []byte, codeStart, codeEnd int) (uint, uint, error) {
	srcIdx := codeStart
	dstIdx := 9
	matches := 0
	dstEnd := len(dst) - 5
	dst[0] = _EXE_X86
	matches = 0
	boundaryReached := false

	if codeStart < 0 || codeEnd < codeStart || codeEnd > len(src) {
		return 0, 0, fmt.Errorf("ExeCodec forward transform skip: Input is not a supported executable format")
	}

	if codeStart > 0 {
		copy(dst[dstIdx:], src[0:codeStart])
		dstIdx += codeStart
	}

	// Estimate distinct offsets and targets with the same 16-bit hash.
	// Relocated copies of code can share offsets but have different targets.
	const hash uint32 = 0x9E3779B1
	var relative, absolute [1 << 11]uint32

	for srcIdx < codeEnd && dstIdx < dstEnd {
		if codeEnd-srcIdx >= 8 && dstEnd-dstIdx >= 8 && !exeHasSpecial(binary.LittleEndian.Uint64(src[srcIdx:])) {
			copy(dst[dstIdx:dstIdx+8], src[srcIdx:srcIdx+8])
			srcIdx += 8
			dstIdx += 8
			continue
		}
		if src[srcIdx] == _EXE_X86_TWO_BYTE_PREFIX {
			if srcIdx+1 >= codeEnd {
				boundaryReached = true
				break
			}

			if (src[srcIdx+1] & _EXE_X86_MASK_JCC) == _EXE_X86_INSTRUCTION_JCC {
				if srcIdx+5 >= codeEnd {
					boundaryReached = true
					break
				}
			}

			dst[dstIdx] = src[srcIdx]
			srcIdx++
			dstIdx++

			if (src[srcIdx] & _EXE_X86_MASK_JCC) != _EXE_X86_INSTRUCTION_JCC {
				// Not a relative jump
				if src[srcIdx] == _EXE_X86_ESCAPE {
					dst[dstIdx] = _EXE_X86_ESCAPE
					dstIdx++
				}

				dst[dstIdx] = src[srcIdx]
				srcIdx++
				dstIdx++
				continue
			}

			if srcIdx+4 >= codeEnd {
				boundaryReached = true
				break
			}
		} else if (src[srcIdx] & _EXE_X86_MASK_JUMP) != _EXE_X86_INSTRUCTION_JUMP {
			// Not a relative call
			if src[srcIdx] == _EXE_X86_ESCAPE {
				dst[dstIdx] = _EXE_X86_ESCAPE
				dstIdx++
			}

			dst[dstIdx] = src[srcIdx]
			srcIdx++
			dstIdx++
			continue
		} else if srcIdx+4 >= codeEnd {
			boundaryReached = true
			break
		}

		// Current instruction is a jump/call.
		sgn := src[srcIdx+4]
		offset := int(binary.LittleEndian.Uint32(src[srcIdx+1:]))

		if (sgn != 0 && sgn != 0xFF) || (offset == 0xFF000000) {
			dst[dstIdx] = _EXE_X86_ESCAPE
			dst[dstIdx+1] = src[srcIdx]
			srcIdx++
			dstIdx += 2
			continue
		}

		// Absolute target address = srcIdx + 5 + offset. Let us ignore the +5
		addr := srcIdx

		if sgn == 0 {
			addr += offset
		} else {
			addr -= (-offset & _EXE_X86_ADDR_MASK)
		}

		h1 := (uint32(offset) * hash) >> 16
		h2 := (uint32(addr) * hash) >> 16
		relative[h1>>5] |= 1 << (h1 & 31)
		absolute[h2>>5] |= 1 << (h2 & 31)
		dst[dstIdx] = src[srcIdx]
		binary.BigEndian.PutUint32(dst[dstIdx+1:], uint32(addr^_EXE_MASK_ADDRESS))
		srcIdx += 5
		dstIdx += 5
		matches++
	}

	if matches < 16 {
		return uint(srcIdx), uint(dstIdx), errors.New("ExeCodec forward transform skip: Too few calls/jumps")
	}

	count := len(src)

	// Cap expansion due to false positives
	if (srcIdx < codeEnd) && (boundaryReached == false) {
		return uint(srcIdx), uint(dstIdx), errors.New("ExeCodec forward transform skip: Too many false positives")
	}

	if dstIdx+(count-srcIdx) > dstEnd {
		return uint(srcIdx), uint(dstIdx), errors.New("ExeCodec forward transform skip: Too many false positives")
	}

	binary.LittleEndian.PutUint32(dst[1:], uint32(codeStart))
	binary.LittleEndian.PutUint32(dst[5:], uint32(dstIdx))
	copy(dst[dstIdx:], src[srcIdx:count])
	dstIdx += (count - srcIdx)

	// Cap expansion due to false positives
	if dstIdx > count+(count/50) {
		return uint(srcIdx), uint(dstIdx), errors.New("ExeCodec forward transform skip: Too many false positives")
	}

	// Reject conversions that make addresses less repetitive. Ignore small
	// occupancy differences, especially when both bitmaps are nearly full.
	relativeCount, absoluteCount := 0, 0

	for i := range relative {
		relativeCount += bits.OnesCount32(relative[i])
		absoluteCount += bits.OnesCount32(absolute[i])
	}

	if absoluteCount > relativeCount+256 {
		return uint(srcIdx), uint(dstIdx), errors.New("ExeCodec forward transform skip: Absolute addresses are less repetitive")
	}

	return uint(count), uint(dstIdx), nil
}

// Inverse applies the reverse function to the src and writes the result
// to the destination. Returns number of bytes read, number of bytes
// written and possibly an error.
func (this *EXECodec) Inverse(src, dst []byte) (uint, uint, error) {
	if len(src) == 0 || len(dst) == 0 {
		return 0, 0, nil
	}

	if &src[0] == &dst[0] {
		return 0, 0, errors.New("Input and output buffers cannot be equal")
	}

	// Old format
	if this.isBsVersion2 == true {
		return this.inverseV2(src, dst)
	}

	if len(src) < 9 {
		return 0, 0, errors.New("ExeCodec inverse transform failed: invalid data")
	}

	mode := src[0]

	if mode == _EXE_X86 {
		return this.inverseX86(src, dst)
	}

	if mode == _EXE_ARM64 {
		return this.inverseARM(src, dst)
	}

	return 0, 0, errors.New("ExeCodec inverse transform failed: unknown binary type")
}

func (this *EXECodec) inverseX86(src, dst []byte) (uint, uint, error) {
	srcIdx := 9
	dstIdx := 0
	codeStart := int(binary.LittleEndian.Uint32(src[1:]))
	codeEnd := int(binary.LittleEndian.Uint32(src[5:]))

	// Sanity check
	if codeStart < 0 || codeEnd < srcIdx || codeEnd > len(src) || codeStart > codeEnd-srcIdx || codeStart > len(dst)-dstIdx {
		return 0, 0, errors.New("ExeCodec inverse transform failed: invalid data")
	}

	if codeStart > 0 {
		copy(dst[dstIdx:], src[srcIdx:srcIdx+codeStart])
		dstIdx += codeStart
		srcIdx += codeStart
	}

	for srcIdx < codeEnd {
		if codeEnd-srcIdx >= 8 && len(dst)-dstIdx >= 8 && !exeHasSpecial(binary.LittleEndian.Uint64(src[srcIdx:])) {
			copy(dst[dstIdx:dstIdx+8], src[srcIdx:srcIdx+8])
			srcIdx += 8
			dstIdx += 8
			continue
		}
		if src[srcIdx] == _EXE_X86_TWO_BYTE_PREFIX {
			if srcIdx+1 >= codeEnd {
				// Accept legacy streams where a trailing 0x0F was emitted in
				// the code section and the remaining bytes were copied as tail.
				if dstIdx >= len(dst) {
					return 0, 0, errors.New("ExeCodec inverse transform failed: invalid data")
				}

				dst[dstIdx] = src[srcIdx]
				srcIdx++
				dstIdx++
				break
			}

			if dstIdx >= len(dst) {
				return 0, 0, errors.New("ExeCodec inverse transform failed: invalid data")
			}

			dst[dstIdx] = src[srcIdx]
			srcIdx++
			dstIdx++

			if (src[srcIdx] & _EXE_X86_MASK_JCC) != _EXE_X86_INSTRUCTION_JCC {
				// Not a relative jump
				if src[srcIdx] == _EXE_X86_ESCAPE {
					srcIdx++

					if srcIdx >= codeEnd {
						return 0, 0, errors.New("ExeCodec inverse transform failed: invalid data")
					}
				}

				if dstIdx >= len(dst) {
					return 0, 0, errors.New("ExeCodec inverse transform failed: invalid data")
				}

				dst[dstIdx] = src[srcIdx]
				srcIdx++
				dstIdx++
				continue
			}
		} else if (src[srcIdx] & _EXE_X86_MASK_JUMP) != _EXE_X86_INSTRUCTION_JUMP {
			// Not a relative call
			if src[srcIdx] == _EXE_X86_ESCAPE {
				srcIdx++

				if srcIdx >= codeEnd {
					return 0, 0, errors.New("ExeCodec inverse transform failed: invalid data")
				}
			}

			if dstIdx >= len(dst) {
				return 0, 0, errors.New("ExeCodec inverse transform failed: invalid data")
			}

			dst[dstIdx] = src[srcIdx]
			srcIdx++
			dstIdx++
			continue
		}

		if srcIdx+4 >= codeEnd {
			return 0, 0, errors.New("ExeCodec inverse transform failed: invalid data")
		}

		if dstIdx+5 > len(dst) {
			return 0, 0, errors.New("ExeCodec inverse transform failed: invalid data")
		}

		// Current instruction is a jump/call. Decode absolute address
		addr := int64(int32(binary.BigEndian.Uint32(src[srcIdx+1:]) ^ uint32(_EXE_MASK_ADDRESS)))
		offset := addr - int64(dstIdx)
		var encodedOffset int32

		if offset >= 0 {
			encodedOffset = int32(offset)
		} else {
			encodedOffset = -int32((-offset) & _EXE_X86_ADDR_MASK)
		}

		dst[dstIdx] = src[srcIdx]
		srcIdx++
		dstIdx++

		binary.LittleEndian.PutUint32(dst[dstIdx:], uint32(encodedOffset))

		srcIdx += 4
		dstIdx += 4
	}

	count := len(src)

	if dstIdx+(count-srcIdx) > len(dst) {
		return 0, 0, errors.New("ExeCodec inverse transform failed: invalid data")
	}

	if srcIdx < count {
		copy(dst[dstIdx:], src[srcIdx:count])
		dstIdx += (count - srcIdx)
	}

	return uint(count), uint(dstIdx), nil
}

func (this *EXECodec) inverseV2(src, dst []byte) (uint, uint, error) {
	count := len(src)
	srcIdx := 0
	dstIdx := 0
	end := count - 8

	if count > len(dst) {
		return 0, 0, errors.New("ExeCodec inverse transform failed: invalid data")
	}

	for srcIdx < end {
		dst[dstIdx] = src[srcIdx]
		dstIdx++
		srcIdx++

		// Relative jump ?
		if src[srcIdx-1]&_EXE_X86_MASK_JUMP != _EXE_X86_INSTRUCTION_JUMP {
			continue
		}

		if src[srcIdx] == 0xF5 {
			// Not an encoded address. Skip escape symbol
			srcIdx++
			continue
		}

		sgn := src[srcIdx] - 1

		// Invalid sign of jump address difference => false positive ?
		if sgn != 0 && sgn != 0xFF {
			continue
		}

		addr := (0xD5 ^ int32(src[srcIdx+3])) |
			((0xD5 ^ int32(src[srcIdx+2])) << 8) |
			((0xD5 ^ int32(src[srcIdx+1])) << 16) |
			((0xFF & int32(sgn)) << 24)

		addr -= int32(dstIdx)
		dst[dstIdx] = byte(addr)
		dst[dstIdx+1] = byte(addr >> 8)
		dst[dstIdx+2] = byte(addr >> 16)
		dst[dstIdx+3] = sgn
		srcIdx += 4
		dstIdx += 4
	}

	for srcIdx < count {
		dst[dstIdx] = src[srcIdx]
		dstIdx++
		srcIdx++
	}

	return uint(srcIdx), uint(dstIdx), nil
}

func (this *EXECodec) forwardARM(src, dst []byte, codeStart, codeEnd int) (uint, uint, error) {
	srcIdx := codeStart
	dstIdx := 9
	matches := 0
	dstEnd := len(dst) - 8
	dst[0] = _EXE_ARM64
	matches = 0

	if codeStart < 0 || codeEnd < codeStart || codeEnd > len(src) {
		return 0, 0, fmt.Errorf("ExeCodec forward failed: Input is not a supported executable format")
	}

	if codeStart > 0 {
		copy(dst[dstIdx:], src[0:codeStart])
		dstIdx += codeStart
	}

	for srcIdx+4 <= codeEnd && dstIdx < dstEnd {
		instr := int(binary.LittleEndian.Uint32(src[srcIdx:]))
		opcode1 := instr & _EXE_ARM_B_OPCODE_MASK
		//opcode2 := instr & ARM_CB_OPCODE_MASK
		isBL := (opcode1 == _EXE_ARM_OPCODE_B) || (opcode1 == _EXE_ARM_OPCODE_BL) // unconditional jump
		// disable for now ... isCB = (opcode2 == ARM_OPCODE_CBZ) || (opcode2 == ARM_OPCODE_CBNZ) // conditional jump
		//isCB := false

		if isBL == false { // && isCB == false {
			// Not a relative jump
			copy(dst[dstIdx:], src[srcIdx:srcIdx+4])
			srcIdx += 4
			dstIdx += 4
			continue
		}

		var addr int
		var val int

		if isBL == true {
			// opcode(6) + sgn(1) + offset(25)
			// Absolute target address = srcIdx +/- (offset*4)
			offset := int(int32(instr & _EXE_ARM_B_ADDR_MASK))

			if instr&_EXE_ARM_B_ADDR_SGN_MASK == 0 {
				addr = srcIdx + 4*offset
			} else {
				addr = srcIdx - 4*int(int32(-offset&_EXE_ARM_B_ADDR_MASK))
			}

			if addr < 0 {
				addr = 0
			}

			val = opcode1 | (addr >> 2)
		} else { // isCB == true
			// opcode(8) + sgn(1) + offset(18) + register(5)
			// Absolute target address = srcIdx +/- (offset*4)
			offset := (instr & _EXE_ARM_CB_ADDR_MASK) >> _EXE_ARM_CB_REG_BITS

			if instr&_EXE_ARM_CB_ADDR_SGN_MASK == 0 {
				addr = srcIdx + 4*offset
			} else {
				addr = srcIdx + 4*(0xFFFC0000|offset)
			}

			if addr < 0 {
				addr = 0
			}

			val = (instr & ^_EXE_ARM_CB_ADDR_MASK) | ((addr >> 2) << _EXE_ARM_CB_REG_BITS)
		}

		if addr == 0 {
			binary.LittleEndian.PutUint32(dst[dstIdx:], uint32(val)) // 0 address as escape
			copy(dst[dstIdx+4:], src[srcIdx:srcIdx+4])
			srcIdx += 4
			dstIdx += 8
			continue
		}

		binary.LittleEndian.PutUint32(dst[dstIdx:], uint32(val))
		srcIdx += 4
		dstIdx += 4
		matches++
	}

	if matches < 16 {
		return uint(srcIdx), uint(dstIdx), errors.New("ExeCodec forward transform skip: Too few calls/jumps")
	}

	count := len(src)

	// Cap expansion due to false positives
	if (srcIdx+4 <= codeEnd && dstIdx >= dstEnd) || dstIdx+(count-srcIdx) > dstEnd {
		return uint(srcIdx), uint(dstIdx), errors.New("ExeCodec forward transform skip: Too many false positives")
	}

	binary.LittleEndian.PutUint32(dst[1:], uint32(codeStart))
	binary.LittleEndian.PutUint32(dst[5:], uint32(dstIdx))
	copy(dst[dstIdx:], src[srcIdx:count])
	dstIdx += (count - srcIdx)

	// Cap expansion due to false positives
	if dstIdx > count+(count/50) {
		return uint(srcIdx), uint(dstIdx), errors.New("ExeCodec forward transform skip: Too many false positives")
	}

	return uint(count), uint(dstIdx), nil
}

func (this *EXECodec) inverseARM(src, dst []byte) (uint, uint, error) {
	srcIdx := 9
	dstIdx := 0
	codeStart := int(binary.LittleEndian.Uint32(src[1:]))
	codeEnd := int(binary.LittleEndian.Uint32(src[5:]))

	// Sanity check
	if codeStart < 0 || codeEnd < srcIdx || codeEnd > len(src) || codeStart > codeEnd-srcIdx || codeStart > len(dst)-dstIdx {
		return 0, 0, errors.New("ExeCodec inverse transform failed: invalid data")
	}

	if codeStart > 0 {
		copy(dst[dstIdx:], src[srcIdx:srcIdx+codeStart])
		dstIdx += codeStart
		srcIdx += codeStart
	}

	for srcIdx < codeEnd {
		if srcIdx+4 > codeEnd {
			return 0, 0, errors.New("ExeCodec inverse transform failed: invalid data")
		}

		if dstIdx+4 > len(dst) {
			return 0, 0, errors.New("ExeCodec inverse transform failed: invalid data")
		}

		instr := int(binary.LittleEndian.Uint32(src[srcIdx:]))
		opcode1 := instr & _EXE_ARM_B_OPCODE_MASK
		//copcode2 := instr & ARM_CB_OPCODE_MASK
		isBL := (opcode1 == _EXE_ARM_OPCODE_B) || (opcode1 == _EXE_ARM_OPCODE_BL) // unconditional jump
		// disable for now ... isCB = (opcode2 == ARM_OPCODE_CBZ) || (opcode2 == ARM_OPCODE_CBNZ); // conditional jump
		//isCB := false

		if isBL == false { //} && isCB == false {
			// Not a relative jump
			copy(dst[dstIdx:], src[srcIdx:srcIdx+4])
			srcIdx += 4
			dstIdx += 4
			continue
		}

		// Decode absolute address
		var addr int
		var val int

		if isBL == true {
			addr = (instr & _EXE_ARM_B_ADDR_MASK) << 2
			offset := (addr - dstIdx) >> 2
			val = opcode1 | (offset & _EXE_ARM_B_ADDR_MASK)
		} else {
			addr = ((instr & _EXE_ARM_CB_ADDR_MASK) >> _EXE_ARM_CB_REG_BITS) << 2
			offset := (addr - dstIdx) >> 2
			val = (instr & ^_EXE_ARM_CB_ADDR_MASK) | (offset << _EXE_ARM_CB_REG_BITS)
		}

		if addr == 0 {
			if srcIdx+8 > codeEnd {
				return 0, 0, errors.New("ExeCodec inverse transform failed: invalid data")
			}

			copy(dst[dstIdx:], src[srcIdx+4:srcIdx+8])
			srcIdx += 8
			dstIdx += 4
			continue
		}

		binary.LittleEndian.PutUint32(dst[dstIdx:], uint32(val))
		srcIdx += 4
		dstIdx += 4
	}

	count := len(src)

	if dstIdx+(count-srcIdx) > len(dst) {
		return 0, 0, errors.New("ExeCodec inverse transform failed: invalid data")
	}

	if srcIdx < count {
		copy(dst[dstIdx:], src[srcIdx:count])
		dstIdx += (count - srcIdx)
	}

	return uint(count), uint(dstIdx), nil
}

// MaxEncodedLen returns the max size required for the encoding output buffer
func (this *EXECodec) MaxEncodedLen(srcLen int) int {
	// Allocate some extra buffer for incompressible data.
	if srcLen <= 256 {
		return srcLen + 32
	}

	return srcLen + srcLen/8
}

func exeHasSpecial(word uint64) bool {
	const ones uint64 = 0x0101010101010101
	const high uint64 = 0x8080808080808080
	a := word ^ 0x0F0F0F0F0F0F0F0F
	b := word ^ 0x9B9B9B9B9B9B9B9B
	c := (word & 0xFEFEFEFEFEFEFEFE) ^ 0xE8E8E8E8E8E8E8E8
	return ((a-ones)&^a&high)|((b-ones)&^b&high)|((c-ones)&^c&high) != 0
}

func detectExeType(src []byte, codeStart, codeEnd *int) byte {
	// Let us check the first bytes ... but this may not be the first block
	// Best effort
	magic := internal.GetMagicType(src)
	arch := 0
	blockSize := len(src)

	if parseExeHeader(src, magic, &arch, codeStart, codeEnd) == true {
		if *codeStart < 0 || *codeStart > blockSize || *codeEnd < *codeStart || *codeEnd > blockSize {
			return _EXE_NOT_EXE | byte(internal.DT_UNDEFINED)
		}

		if (arch == _EXE_ELF_X86_ARCH) || (arch == _EXE_ELF_AMD64_ARCH) {
			return _EXE_X86
		}

		if (arch == _EXE_WIN_X86_ARCH) || (arch == _EXE_WIN_AMD64_ARCH) {
			return _EXE_X86
		}

		if arch == _EXE_MAC_AMD64_ARCH {
			return _EXE_X86
		}

		if (arch == _EXE_ELF_ARM64_ARCH) || (arch == _EXE_WIN_ARM64_ARCH) {
			return _EXE_ARM64
		}

		if arch == _EXE_MAC_ARM64_ARCH {
			return _EXE_ARM64
		}
	}

	if *codeStart < 0 || *codeStart > blockSize || *codeEnd < *codeStart || *codeEnd > blockSize {
		return _EXE_NOT_EXE | byte(internal.DT_UNDEFINED)
	}

	if len(src) == 0 {
		return _EXE_NOT_EXE | byte(internal.DT_UNDEFINED)
	}

	jumpsX86 := 0
	jumpsARM64 := 0
	count := *codeEnd - *codeStart
	var histo [256]int

	// The opcode scan skips bytes after an x86 0x0F prefix. Without that prefix,
	// a plain histogram preserves the data type passed to subsequent transforms.
	// If either 0x00 or 0xFF is absent, its minimum frequency cannot be met.
	if count >= 16384 {
		code := src[*codeStart:*codeEnd]

		if bytes.IndexByte(code, _EXE_X86_TWO_BYTE_PREFIX) < 0 &&
			(bytes.IndexByte(code, 0) < 0 || bytes.IndexByte(code, 0xFF) < 0) {
			internal.ComputeHistogram(code, histo[:], true, false)
			return _EXE_NOT_EXE | byte(internal.DetectSimpleType(count, histo[:]))
		}
	}

	for i := *codeStart; i < *codeEnd; i++ {
		if i&3 == 0 && *codeEnd-i >= 8 && !exeHasSpecial(binary.LittleEndian.Uint64(src[i:])) {
			for j := range 8 {
				histo[src[i+j]]++
			}
			for j := 0; j < 8; j += 4 {
				instr := binary.LittleEndian.Uint32(src[i+j:])
				opcode := instr & _EXE_ARM_B_OPCODE_MASK
				cbOpcode := instr & _EXE_ARM_CB_OPCODE_MASK
				if opcode == _EXE_ARM_OPCODE_B || opcode == _EXE_ARM_OPCODE_BL || cbOpcode == _EXE_ARM_OPCODE_CBZ || cbOpcode == _EXE_ARM_OPCODE_CBNZ {
					jumpsARM64++
				}
			}
			i += 7
			continue
		}
		histo[src[i]]++

		// X86
		if i+4 < *codeEnd && (src[i]&_EXE_X86_MASK_JUMP) == _EXE_X86_INSTRUCTION_JUMP {
			if (src[i+4] == 0) || (src[i+4] == 0xFF) {
				// Count relative jumps (CALL = E8/ JUMP = E9 .. .. .. 00/FF)
				jumpsX86++
				continue
			}
		} else if src[i] == _EXE_X86_TWO_BYTE_PREFIX && i+1 < *codeEnd {
			j := i + 1

			if ((src[j] == 0x38) || (src[j] == 0x3A)) && j+1 < *codeEnd {
				j++
			}

			// Count relative conditional jumps (0x0F 0x8?) with 16/32 offsets
			if (src[j] & _EXE_X86_MASK_JCC) == _EXE_X86_INSTRUCTION_JCC {
				jumpsX86++
				i = j
				continue
			}

			i = j
		}

		// ARM
		if (i&3) != 0 || i+4 > *codeEnd {
			continue
		}

		instr := binary.LittleEndian.Uint32(src[i:])
		opcode1 := instr & _EXE_ARM_B_OPCODE_MASK
		opcode2 := instr & _EXE_ARM_CB_OPCODE_MASK

		if (opcode1 == _EXE_ARM_OPCODE_B) || (opcode1 == _EXE_ARM_OPCODE_BL) || (opcode2 == _EXE_ARM_OPCODE_CBZ) || (opcode2 == _EXE_ARM_OPCODE_CBNZ) {
			jumpsARM64++
		}
	}

	var dt internal.DataType

	if dt = internal.DetectSimpleType(count, histo[:]); dt != internal.DT_BIN {
		return _EXE_NOT_EXE | byte(dt)
	}

	// Filter out (some/many) multimedia files
	smallVals := 0

	for _, h := range histo[0:16] {
		smallVals += h
	}

	if histo[0] < (count/10) || smallVals > (count/2) || histo[255] < (count/100) {
		return _EXE_NOT_EXE | byte(dt)
	}

	// Ad-hoc thresholds
	if jumpsX86 >= (count / 200) {
		return _EXE_X86
	}

	if jumpsARM64 >= (count / 200) {
		return _EXE_ARM64
	}

	// Number of jump instructions too small => either not an exe or not worth the change, skip.
	return _EXE_NOT_EXE | byte(dt)
}

func setExeCodeRange(count int, codeStart, codeEnd *int, start, length int64) bool {
	if start < 0 || length < 0 || start > int64(count) || length > int64(count)-start {
		return false
	}

	if *codeStart == 0 {
		*codeStart = int(start)
	}

	*codeEnd = int(start + length)
	return true
}

// Return true if known header
func parseExeHeader(src []byte, magic uint, arch, codeStart, codeEnd *int) bool {
	count := len(src)

	if magic == internal.WIN_MAGIC {
		if count >= 64 {
			posPE := int(binary.LittleEndian.Uint32(src[60:]))

			if (posPE > 0) && (posPE <= count-48) && (int(binary.LittleEndian.Uint32(src[posPE:])) == _EXE_WIN_PE) {
				numSections := int(binary.LittleEndian.Uint16(src[posPE+6:]))
				optionalHeaderSize := int(binary.LittleEndian.Uint16(src[posPE+20:]))
				sectionTable := int64(posPE) + 24 + int64(optionalHeaderSize)

				if numSections <= 0 || optionalHeaderSize < 24 || sectionTable > int64(count) ||
					int64(numSections) > (int64(count)-sectionTable)/40 {
					return false
				}

				baseCodeRVA := binary.LittleEndian.Uint32(src[posPE+44:])
				sizeOfCode := binary.LittleEndian.Uint32(src[posPE+28:])
				foundCodeSection := false

				// Map BaseOfCode (an RVA) to the corresponding bytes on disk.
				for i := range numSections {
					section := int(sectionTable) + i*40
					virtualSize := binary.LittleEndian.Uint32(src[section+8:])
					virtualAddress := binary.LittleEndian.Uint32(src[section+12:])
					rawSize := binary.LittleEndian.Uint32(src[section+16:])
					rawOffset := binary.LittleEndian.Uint32(src[section+20:])
					characteristics := binary.LittleEndian.Uint32(src[section+36:])
					virtualSpan := max(rawSize, virtualSize)

					virtualEnd := uint64(virtualAddress) + uint64(virtualSpan)

					if characteristics&0x20000000 == 0 || uint64(baseCodeRVA) < uint64(virtualAddress) ||
						uint64(baseCodeRVA) >= virtualEnd {
						continue
					}

					delta := uint64(baseCodeRVA) - uint64(virtualAddress)

					if delta >= uint64(rawSize) {
						continue
					}

					fileOffset := uint64(rawOffset) + delta

					if fileOffset >= uint64(count) {
						continue
					}

					codeLength := uint64(rawSize) - delta

					if sizeOfCode != 0 && uint64(sizeOfCode) < codeLength {
						codeLength = uint64(sizeOfCode)
					}

					if remaining := uint64(count) - fileOffset; remaining < codeLength {
						codeLength = remaining
					}

					if codeLength < 64 {
						continue
					}

					if !setExeCodeRange(count, codeStart, codeEnd, int64(fileOffset), int64(codeLength)) {
						return false
					}

					foundCodeSection = true
					break
				}

				if !foundCodeSection {
					return false
				}

				*arch = int(binary.LittleEndian.Uint16(src[posPE+4:]))
			}

			return true
		}
	} else if magic == internal.ELF_MAGIC {
		isLittleEndian := src[5] == 1

		if count >= 64 {
			*codeStart = 0

			if isLittleEndian == true {
				// Little Endian
				if src[4] == 2 {
					// 64 bits
					nbEntries := int(binary.LittleEndian.Uint16(src[0x3C:]))
					szEntry := int(binary.LittleEndian.Uint16(src[0x3A:]))
					posSection := int64(binary.LittleEndian.Uint64(src[0x28:]))

					if szEntry <= 0 || posSection < 0 || posSection > int64(count)-0x28 {
						return false
					}

					for i := range nbEntries {
						startEntry := posSection + int64(i)*int64(szEntry)

						if startEntry > int64(count)-0x28 {
							return false
						}

						typeSection := int(binary.LittleEndian.Uint32(src[startEntry+4:]))
						offSection := int64(binary.LittleEndian.Uint64(src[startEntry+0x18:]))
						lenSection := int64(binary.LittleEndian.Uint64(src[startEntry+0x20:]))

						if typeSection == 1 && (binary.LittleEndian.Uint64(src[startEntry+8:])&4) != 0 && lenSection >= 64 {
							if !setExeCodeRange(count, codeStart, codeEnd, offSection, lenSection) {
								return false
							}
						}
					}
				} else {
					// 32 bits
					nbEntries := int(binary.LittleEndian.Uint16(src[0x30:]))
					szEntry := int(binary.LittleEndian.Uint16(src[0x2E:]))
					posSection := int64(binary.LittleEndian.Uint32(src[0x20:]))

					if szEntry <= 0 || posSection < 0 || posSection > int64(count)-0x18 {
						return false
					}

					for i := range nbEntries {
						startEntry := posSection + int64(i)*int64(szEntry)

						if startEntry > int64(count)-0x18 {
							return false
						}

						typeSection := int(binary.LittleEndian.Uint32(src[startEntry+4:]))
						offSection := int64(binary.LittleEndian.Uint32(src[startEntry+0x10:]))
						lenSection := int64(binary.LittleEndian.Uint32(src[startEntry+0x14:]))

						if typeSection == 1 && (binary.LittleEndian.Uint32(src[startEntry+8:])&4) != 0 && lenSection >= 64 {
							if !setExeCodeRange(count, codeStart, codeEnd, offSection, lenSection) {
								return false
							}
						}
					}
				}

				*arch = int(binary.LittleEndian.Uint16(src[18:]))
			} else {
				// Big Endian
				if src[4] == 2 {
					// 64 bits
					nbEntries := int(binary.BigEndian.Uint16(src[0x3C:]))
					szEntry := int(binary.BigEndian.Uint16(src[0x3A:]))
					posSection := int64(binary.BigEndian.Uint64(src[0x28:]))

					if szEntry <= 0 || posSection < 0 || posSection > int64(count)-0x28 {
						return false
					}

					for i := range nbEntries {
						startEntry := posSection + int64(i)*int64(szEntry)

						if startEntry > int64(count)-0x28 {
							return false
						}

						typeSection := int(binary.BigEndian.Uint32(src[startEntry+4:]))
						offSection := int64(binary.BigEndian.Uint64(src[startEntry+0x18:]))
						lenSection := int64(binary.BigEndian.Uint64(src[startEntry+0x20:]))

						if typeSection == 1 && (binary.BigEndian.Uint64(src[startEntry+8:])&4) != 0 && lenSection >= 64 {
							if !setExeCodeRange(count, codeStart, codeEnd, offSection, lenSection) {
								return false
							}
						}
					}
				} else {
					// 32 bits
					nbEntries := int(binary.BigEndian.Uint16(src[0x30:]))
					szEntry := int(binary.BigEndian.Uint16(src[0x2E:]))
					posSection := int64(binary.BigEndian.Uint32(src[0x20:]))

					if szEntry <= 0 || posSection < 0 || posSection > int64(count)-0x18 {
						return false
					}

					for i := range nbEntries {
						startEntry := posSection + int64(i)*int64(szEntry)

						if startEntry > int64(count)-0x18 {
							return false
						}

						typeSection := int(binary.BigEndian.Uint32(src[startEntry+4:]))
						offSection := int64(binary.BigEndian.Uint32(src[startEntry+0x10:]))
						lenSection := int64(binary.BigEndian.Uint32(src[startEntry+0x14:]))

						if typeSection == 1 && (binary.BigEndian.Uint32(src[startEntry+8:])&4) != 0 && lenSection >= 64 {
							if !setExeCodeRange(count, codeStart, codeEnd, offSection, lenSection) {
								return false
							}
						}
					}
				}

				*arch = int(binary.BigEndian.Uint16(src[18:]))
			}

			*codeStart = min(*codeStart, count)
			*codeEnd = min(*codeEnd, count)
			return true
		}
	} else if (magic == internal.MAC_MAGIC32) || (magic == internal.MAC_CIGAM32) ||
		(magic == internal.MAC_MAGIC64) || (magic == internal.MAC_CIGAM64) {
		is64Bits := magic == internal.MAC_MAGIC64 || magic == internal.MAC_CIGAM64
		*codeStart = 0

		if count >= 64 {
			mode := binary.LittleEndian.Uint32(src[12:])

			if mode != _EXE_MAC_MH_EXECUTE {
				return false
			}

			*arch = int(binary.LittleEndian.Uint32(src[4:]))
			nbCmds := int(binary.LittleEndian.Uint32(src[0x10:]))
			cmd := 0
			pos := 0x1C

			if is64Bits == true {
				pos = 0x20
			}

			for cmd < nbCmds {
				if pos < 0 || pos > count-8 {
					return false
				}

				ldCmd := int(binary.LittleEndian.Uint32(src[pos:]))
				szCmd := int(binary.LittleEndian.Uint32(src[pos+4:]))
				szSegHdr := 0x38

				if is64Bits == true {
					szSegHdr = 0x48
				}

				if szCmd < 8 || szCmd > count-pos {
					return false
				}

				if ldCmd == _EXE_MAC_LC_SEGMENT || ldCmd == _EXE_MAC_LC_SEGMENT64 {
					if pos > count-14 || pos > count-szSegHdr {
						return false
					}

					nameSegment := binary.BigEndian.Uint64(src[pos+8:]) >> 16

					if nameSegment == 0x5F5F54455854 {
						posSection := pos + szSegHdr
						minSectionSize := 0x30

						if is64Bits == true {
							minSectionSize = 0x38
						}

						if posSection > count-minSectionSize {
							return false
						}

						nameSection := binary.BigEndian.Uint64(src[posSection:]) >> 16

						if nameSection == 0x5F5F74657874 {
							// Text section in TEXT segment
							if is64Bits == true {
								if !setExeCodeRange(count, codeStart, codeEnd,
									int64(binary.LittleEndian.Uint64(src[posSection+0x30:])),
									int64(binary.LittleEndian.Uint32(src[posSection+0x28:]))) {
									return false
								}
								break
							} else {
								if !setExeCodeRange(count, codeStart, codeEnd,
									int64(binary.LittleEndian.Uint32(src[posSection+0x2C:])),
									int64(binary.LittleEndian.Uint32(src[posSection+0x28:]))) {
									return false
								}
								break
							}
						}
					}
				}

				cmd++
				pos += szCmd
			}

			*codeStart = min(*codeStart, count)
			*codeEnd = min(*codeEnd, count)
			return true
		}
	}

	return false
}
