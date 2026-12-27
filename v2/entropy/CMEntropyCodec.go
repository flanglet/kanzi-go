/*
Copyright 2011-2026 Frederic Langlet
Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

                http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package entropy

import (
	"encoding/binary"
	"errors"
	"fmt"

	kanzi "github.com/flanglet/kanzi-go/v2"
)

const (
	_CM_TOP            = uint64(0x00FFFFFFFFFFFFFF)
	_CM_MASK_0_56      = uint64(0x00FFFFFFFFFFFFFF)
	_CM_MASK_0_24      = uint64(0x0000000000FFFFFF)
	_CM_MASK_0_32      = uint64(0x00000000FFFFFFFF)
	_CM_MIN_RANGE      = uint64(0x0000000001000000)
	_CM_MAX_BLOCK_SIZE = 1 << 30
	_CM_MAX_CHUNK_SIZE = 1 << 26
)

func growCMBuffer(buf []byte, required int, preserve int, minGrow int) []byte {
	if len(buf) >= required {
		return buf
	}

	grownSize := len(buf) + max(len(buf)>>2, minGrow)
	newSize := max(required, max(grownSize, 1024))
	newBuf := make([]byte, newSize)
	if preserve > 0 && len(buf) > 0 {
		copy(newBuf, buf[:min(preserve, len(buf))])
	}
	return newBuf
}

// CMEntropyEncoder combines the CM probability model and carry-propagating
// 56-bit binary range coder in a single specialized encoder.
type CMEntropyEncoder struct {
	model     *cmEntropyModel
	bitstream kanzi.OutputBitStream
	buffer    []byte
	cache     uint32
	csz       uint32
	outIdx    int
	disposed  bool
}

// NewCMEntropyEncoder creates a v8 CMEntropyEncoder.
func NewCMEntropyEncoder(bs kanzi.OutputBitStream) (*CMEntropyEncoder, error) {
	return NewCMEntropyEncoderWithCtx(bs, nil)
}

// NewCMEntropyEncoderWithCtx creates a v8 CMEntropyEncoder validating ctx.
func NewCMEntropyEncoderWithCtx(bs kanzi.OutputBitStream, ctx *map[string]any) (*CMEntropyEncoder, error) {
	if bs == nil {
		return nil, errors.New("CM codec: Invalid null bitstream parameter")
	}

	model, err := newCMEntropyModel(ctx, true)
	if err != nil {
		return nil, err
	}

	return &CMEntropyEncoder{
		model:     model,
		bitstream: bs,
	}, nil
}

// BitStream returns the underlying OutputBitStream.
func (this *CMEntropyEncoder) BitStream() kanzi.OutputBitStream { return this.bitstream }

// Dispose has no buffered range state because Write flushes every chunk.
func (this *CMEntropyEncoder) Dispose() { this.disposed = true }

//go:noinline
func (this *CMEntropyEncoder) normalize(low, rng uint64) (uint64, uint64) {
	carry := uint32(low >> 56)
	top32 := uint32(low >> 24)
	if top32 != 0xFFFFFFFF || carry != 0 {
		need := this.outIdx + int(this.csz<<2) + 16
		if need > len(this.buffer) {
			this.buffer = growCMBuffer(this.buffer, need, this.outIdx, 1<<10)
		}
		out := this.buffer
		idx := this.outIdx
		temp := this.cache
		for this.csz > 0 {
			binary.BigEndian.PutUint32(out[idx:idx+4], temp+carry)
			idx += 4
			temp = 0xFFFFFFFF
			this.csz--
		}
		this.outIdx = idx
		this.cache = top32
	}
	this.csz++
	return (low & _CM_MASK_0_24) << 32, rng << 32
}

func cmEncodeRange(low, rng uint64, pred int, bit int) (uint64, uint64) {
	bound := (rng >> 12) * uint64(pred)
	if bit != 0 {
		return low, bound
	}
	return low + bound, rng - bound
}

// Write encodes block into the bitstream in CM v8 format.
func (this *CMEntropyEncoder) Write(block []byte) (int, error) {
	count := len(block)
	if count >= _CM_MAX_BLOCK_SIZE {
		return 0, fmt.Errorf("CM codec: Invalid block size parameter (max is 1<<30): got %v", count)
	}
	if count == 0 {
		return 0, nil
	}

	length := max(count, 64)
	if length >= _CM_MAX_CHUNK_SIZE {
		if length/8 < _CM_MAX_CHUNK_SIZE {
			length = count >> 3
		} else {
			length = count >> 4
		}
	}

	extra := max(length>>3, min(length, 1<<16))
	req := int(min(uint64(length)+uint64(extra), uint64(0x7FFFFFFF)))
	this.buffer = growCMBuffer(this.buffer, req, 0, 1<<10)

	m := this.model
	startChunk := 0
	for startChunk < count {
		chunkSize := min(length, count-startChunk)
		chunk := block[startChunk : startChunk+chunkSize]
		c1, c2, runMask := m.c1, m.c2, m.runMask
		low, rng := uint64(0), _CM_TOP
		this.cache = 0
		this.csz = 1
		this.outIdx = 0

		for _, v := range chunk {
			c1WithSentinel := 0x100 | int(c1)

			bits := uint(v) + 256
			for shift := uint(7); ; shift-- {
				ctx := byte(bits >> (shift + 1))
				bit := int(v>>shift) & 1

				pc1 := &m.counter1[ctx]
				a := int(pc1[256])
				b := int(pc1[c1])
				p := (13*(a+b) + 6*int(pc1[c2])) >> 5
				// Track whether the bits of the current byte seen so far still match the previous
				// byte c1, and if so, whether c1's next bit is 0 or 1. This lets SSE predict byte
				// repeats directly and stop predicting a repeat as soon as any bit differs from c1:
				// - shifted: shifts (0x100 | c1) right to the current bit position so (shifted >> 1)
				//   matches ctx when all prior bits equal c1, and (shifted & 1) is c1's current bit.
				// - c1Match: selects the SSE bank (0 = already differed from c1, 0x200 = matches c1
				//   so far and c1's bit is 0, 0x400 = matches c1 so far and c1's bit is 1).
				shifted := c1WithSentinel >> shift
				c1Match := 0
				if (shifted >> 1) == int(ctx) {
					c1Match = 0x200 << (shifted & 1)
				}
				sseCtx := int(ctx) | runMask | c1Match
				idx := (p >> 12) & 15
				pc2 := &m.counter2[sseCtx]
				pred := (p + p + 3*(int(pc2[idx])+int(pc2[idx+1])) + 64) >> 7

				low, rng = cmEncodeRange(low, rng, pred, bit)

				offset := (_CM_MODEL_PSCALE - 16) & -bit
				pc1[256] = uint16(a - ((a - offset) >> _CM_MODEL_FAST_RATE))
				pc1[c1] = uint16(b - ((b - offset) >> _CM_MODEL_MEDIUM_RATE))
				c20 := int(pc2[idx])
				c21 := int(pc2[idx+1])
				pc2[idx] = int32(c20 - ((c20 - offset) >> _CM_MODEL_SLOW_RATE))
				pc2[idx+1] = int32(c21 - ((c21 - offset) >> _CM_MODEL_SLOW_RATE))

				if rng < _CM_MIN_RANGE {
					low, rng = this.normalize(low, rng)
				}
				if shift == 0 {
					break
				}
			}

			c2 = c1
			c1 = v
			if c1 == c2 {
				runMask = 0x100
			} else {
				runMask = 0
			}
		}

		need := this.outIdx + int(this.csz<<2) + 16
		if need > len(this.buffer) {
			this.buffer = growCMBuffer(this.buffer, need, this.outIdx, 1<<10)
		}
		out := this.buffer
		idx := this.outIdx
		carry := uint32(low >> 56)
		top32 := uint32(low >> 24)
		temp := this.cache
		for this.csz > 0 {
			binary.BigEndian.PutUint32(out[idx:idx+4], temp+carry)
			idx += 4
			temp = 0xFFFFFFFF
			this.csz--
		}
		binary.BigEndian.PutUint32(out[idx:idx+4], top32)
		idx += 4
		out[idx] = byte(low >> 16)
		out[idx+1] = byte(low >> 8)
		out[idx+2] = byte(low)
		idx += 3

		// The initial dummy cache word at offset 0 is always 0 and omitted.
		payloadLen := idx - 4
		m.c1, m.c2, m.runMask = c1, c2, runMask

		WriteVarInt(this.bitstream, uint32(payloadLen))
		this.bitstream.WriteArray(out[4:idx], uint(8*payloadLen))
		startChunk += chunkSize
	}

	return count, nil
}

// CMEntropyDecoder combines the CM probability model and binary range decoder
// supporting both legacy (<= v7) and v8 formats.
type CMEntropyDecoder struct {
	model     *cmEntropyModel
	low       uint64
	high      uint64
	current   uint64
	bitstream kanzi.InputBitStream
	buffer    []byte
}

// NewCMEntropyDecoder creates a v8 CMEntropyDecoder.
func NewCMEntropyDecoder(bs kanzi.InputBitStream) (*CMEntropyDecoder, error) {
	return NewCMEntropyDecoderWithCtx(bs, nil)
}

// NewCMEntropyDecoderWithCtx creates a CMEntropyDecoder configured by ctx.
func NewCMEntropyDecoderWithCtx(bs kanzi.InputBitStream, ctx *map[string]any) (*CMEntropyDecoder, error) {
	if bs == nil {
		return nil, errors.New("CM codec: Invalid null bitstream parameter")
	}

	model, err := newCMEntropyModel(ctx, false)
	if err != nil {
		return nil, err
	}

	return &CMEntropyDecoder{
		model:     model,
		high:      _CM_TOP,
		bitstream: bs,
	}, nil
}

// BitStream returns the underlying InputBitStream.
func (this *CMEntropyDecoder) BitStream() kanzi.InputBitStream { return this.bitstream }

// Dispose does nothing.
func (this *CMEntropyDecoder) Dispose() {}

func (this *CMEntropyDecoder) readPayload(szBytes int) {
	if szBytes <= len(this.buffer) {
		if szBytes != 0 {
			this.bitstream.ReadArray(this.buffer, uint(8*szBytes))
		}
		return
	}

	// Read incrementally so a bogus szBytes in a truncated stream cannot
	// trigger a huge upfront allocation before hitting EOF.
	offset := 0
	for offset < szBytes {
		step := max(len(this.buffer), 65536)
		toRead := min(szBytes-offset, step)
		if offset+toRead > len(this.buffer) {
			this.buffer = growCMBuffer(this.buffer, offset+toRead, offset, 1<<20)
		}
		this.bitstream.ReadArray(this.buffer[offset:], uint(8*toRead))
		offset += toRead
	}
}

// Read decodes data from the bitstream into block.
func (this *CMEntropyDecoder) Read(block []byte) (int, error) {
	count := len(block)
	if count >= _CM_MAX_BLOCK_SIZE {
		return 0, fmt.Errorf("CM codec: Invalid block size parameter (max is 1<<30): got %v", count)
	}
	if count == 0 {
		return 0, nil
	}

	if this.model.bsVersion >= 8 {
		return this.readV8(block)
	}
	return this.readV7(block)
}

//go:noinline
func cmDecodeRenormV8(rng, code uint64, data []byte, idx int) (uint64, uint64, int) {
	if idx < 0 || idx+4 > len(data) {
		return 0, 0, -1
	}
	win := data[idx : idx+4]
	return rng << 32, code<<32 | uint64(binary.BigEndian.Uint32(win)), idx + 4
}

func (this *CMEntropyDecoder) readV8(block []byte) (int, error) {
	count := len(block)
	length := max(count, 64)
	if length >= _CM_MAX_CHUNK_SIZE {
		if length/8 < _CM_MAX_CHUNK_SIZE {
			length = count >> 3
		} else {
			length = count >> 4
		}
	}

	this.buffer = growCMBuffer(this.buffer, length+(length>>3), 0, 1<<20)

	m := this.model
	startChunk := 0
	for startChunk < count {
		chunkSize := min(length, count-startChunk)
		szBytes := uint(ReadVarInt(this.bitstream))
		maxEncodedSize := min(uint64(chunkSize)<<5, uint64(^uint(0)>>3))
		if szBytes < 7 || uint64(szBytes) > maxEncodedSize {
			return startChunk, errors.New("CM codec: Invalid bitstream")
		}

		this.readPayload(int(szBytes))
		data := this.buffer[:szBytes]
		_ = data[6]
		code := uint64(data[0])<<48 | uint64(data[1])<<40 | uint64(data[2])<<32 |
			uint64(data[3])<<24 | uint64(data[4])<<16 | uint64(data[5])<<8 | uint64(data[6])
		inIdx := 7
		rng := _CM_TOP
		c1, c2, runMask := m.c1, m.c2, m.runMask
		out := block[startChunk : startChunk+chunkSize]

		for i := range out {
			c1WithSentinel := 0x100 | int(c1)
			ctx := byte(1)

			for bp := uint(7); ; bp-- {
				pc1 := &m.counter1[ctx]
				a := int(pc1[256])
				bVal := int(pc1[c1])
				p := (13*(a+bVal) + 6*int(pc1[c2])) >> 5
				shifted := c1WithSentinel >> bp
				c1Match := 0
				if (shifted >> 1) == int(ctx) {
					c1Match = 0x200 << (shifted & 1)
				}
				sseCtx := int(ctx) | runMask | c1Match
				idx := (p >> 12) & 15
				pc2 := &m.counter2[sseCtx]
				pred := (p + p + 3*(int(pc2[idx])+int(pc2[idx+1])) + 64) >> 7

				bound := (rng >> 12) * uint64(pred)
				c20 := int(pc2[idx])
				c21 := int(pc2[idx+1])

				if code < bound {
					rng = bound
					const offset = _CM_MODEL_PSCALE - 16
					pc1[256] = uint16(a - ((a - offset) >> _CM_MODEL_FAST_RATE))
					pc1[c1] = uint16(bVal - ((bVal - offset) >> _CM_MODEL_MEDIUM_RATE))
					pc2[idx] = int32(c20 - ((c20 - offset) >> _CM_MODEL_SLOW_RATE))
					pc2[idx+1] = int32(c21 - ((c21 - offset) >> _CM_MODEL_SLOW_RATE))
					ctx = (ctx << 1) | 1
					if rng < _CM_MIN_RANGE {
						rng, code, inIdx = cmDecodeRenormV8(rng, code, data, inIdx)
					}
				} else {
					code -= bound
					rng -= bound
					pc1[256] = uint16(a - (a >> _CM_MODEL_FAST_RATE))
					pc1[c1] = uint16(bVal - (bVal >> _CM_MODEL_MEDIUM_RATE))
					pc2[idx] = int32(c20 - (c20 >> _CM_MODEL_SLOW_RATE))
					pc2[idx+1] = int32(c21 - (c21 >> _CM_MODEL_SLOW_RATE))
					ctx <<= 1
					if rng < _CM_MIN_RANGE {
						rng, code, inIdx = cmDecodeRenormV8(rng, code, data, inIdx)
					}
				}
				if bp == 0 {
					break
				}
			}

			if inIdx < 0 {
				return startChunk, errors.New("Invalid bitstream: binary entropy payload underrun")
			}

			c2 = c1
			c1 = ctx
			if c1 == c2 {
				runMask = 0x100
			} else {
				runMask = 0
			}
			out[i] = ctx
		}

		m.c1, m.c2, m.runMask = c1, c2, runMask
		if inIdx != int(szBytes) {
			return startChunk, errors.New("CM codec: Invalid bitstream")
		}
		startChunk += chunkSize
	}

	return count, nil
}

//go:noinline
func cmDecodeRenormV7(low, high, current uint64, data []byte, idx int) (uint64, uint64, uint64, int) {
	if idx < 0 || idx+4 > len(data) {
		return 0, 0, 0, -1
	}
	low = (low << 32) & _CM_MASK_0_56
	high = ((high << 32) | _CM_MASK_0_32) & _CM_MASK_0_56
	val := uint64(binary.BigEndian.Uint32(data[idx : idx+4]))
	current = ((current << 32) | val) & _CM_MASK_0_56
	return low, high, current, idx + 4
}

func (this *CMEntropyDecoder) readV7(block []byte) (int, error) {
	count := len(block)
	length := max(count, 64)
	if length >= _CM_MAX_CHUNK_SIZE {
		if length/8 < _CM_MAX_CHUNK_SIZE {
			length = count >> 3
		} else {
			length = count >> 4
		}
	}

	this.buffer = growCMBuffer(this.buffer, length+(length>>3), 0, 1<<20)

	m := this.model
	startChunk := 0
	for startChunk < count {
		chunkSize := min(length, count-startChunk)
		szBytes := uint(ReadVarInt(this.bitstream))
		maxEncodedSize := min(uint64(chunkSize)<<5, uint64(^uint(0)>>3))
		if uint64(szBytes) > maxEncodedSize {
			return startChunk, errors.New("CM codec: Invalid bitstream")
		}

		current := this.bitstream.ReadBits(56)
		this.readPayload(int(szBytes))
		data := this.buffer[:szBytes]
		inIdx := 0
		low, high := this.low, this.high
		c1, c2, runMask := m.c1, m.c2, m.runMask
		out := block[startChunk : startChunk+chunkSize]

		for i := range out {
			ctx := byte(1)
			for range 8 {
				pc1 := &m.counter1[ctx]
				a := int(pc1[256])
				bVal := int(pc1[c1])
				p := (13*(a+bVal) + 6*int(pc1[c2])) >> 5
				sseCtx := (int(ctx) | runMask) & 0x1FF
				idx := (p >> 12) & 15
				pc2 := &m.counter2[sseCtx]
				pred := (p + p + 3*(int(pc2[idx])+int(pc2[idx+1])) + 64) >> 7

				split := ((((high - low) >> 4) * uint64(pred)) >> 8) + low
				var bit int
				if split >= current {
					bit = 1
					high = split
				} else {
					bit = 0
					low = split + 1
				}

				offset := (_CM_MODEL_PSCALE - 16) & -bit
				pc1[256] = uint16(a - ((a - offset) >> _CM_MODEL_FAST_RATE))
				pc1[c1] = uint16(bVal - ((bVal - offset) >> _CM_MODEL_MEDIUM_RATE))
				c20 := int(pc2[idx])
				c21 := int(pc2[idx+1])
				pc2[idx] = int32(c20 - ((c20 - offset) >> _CM_MODEL_SLOW_RATE))
				pc2[idx+1] = int32(c21 - ((c21 - offset) >> _CM_MODEL_SLOW_RATE))
				ctx = ctx<<1 | byte(bit)

				if (low^high)>>24 == 0 {
					low, high, current, inIdx = cmDecodeRenormV7(low, high, current, data, inIdx)
				}
			}

			if inIdx < 0 {
				return startChunk, errors.New("Invalid bitstream: binary entropy payload underrun")
			}

			c2 = c1
			c1 = ctx
			if c1 == c2 {
				runMask = 0x100
			} else {
				runMask = 0
			}
			out[i] = ctx
		}

		this.low, this.high, this.current = low, high, current
		m.c1, m.c2, m.runMask = c1, c2, runMask
		if inIdx != int(szBytes) {
			return startChunk, errors.New("CM codec: Invalid bitstream")
		}
		startChunk += chunkSize
	}

	return count, nil
}
