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

package entropy

import (
	"encoding/binary"
	"errors"
	"fmt"

	kanzi "github.com/flanglet/kanzi-go/v2"
)

const (
	_FPAQ_PSCALE             = 1 << 16
	_FPAQ_DEFAULT_CHUNK_SIZE = 4 * 1024 * 1024
	_FPAQ_ENTROPY_TOP        = uint64(0x00FFFFFFFFFFFFFF)
	_FPAQ_MASK_0_56          = uint64(0x00FFFFFFFFFFFFFF)
	_FPAQ_MASK_0_24          = uint64(0x0000000000FFFFFF)
	_FPAQ_MASK_0_32          = uint64(0x00000000FFFFFFFF)
)

// FPAQEncoder entropy encoder derived from fpaq0r by Matt Mahoney & Alexander Ratushnyak.
// See http://mattmahoney.net/dc/#fpaq0.
// Simple (and fast) adaptive entropy bit encoder
type FPAQEncoder struct {
	bitstream kanzi.OutputBitStream
	lanes     [4]fpaqEncoderLane
}

// NewFPAQEncoder creates a version 8 FPAQ encoder.
func NewFPAQEncoder(bs kanzi.OutputBitStream) (*FPAQEncoder, error) {
	if bs == nil {
		return nil, errors.New("FPAQ codec: Invalid null bitstream parameter")
	}
	enc := &FPAQEncoder{bitstream: bs}
	for i := range enc.lanes {
		enc.lanes[i].model.init()
	}
	return enc, nil
}

// NewFPAQEncoderWithCtx always emits v8, regardless of the input version.
func NewFPAQEncoderWithCtx(bs kanzi.OutputBitStream, _ *map[string]any) (*FPAQEncoder, error) {
	return NewFPAQEncoder(bs)
}

// BitStream returns the underlying bitstream.
func (this *FPAQEncoder) BitStream() kanzi.OutputBitStream { return this.bitstream }

// Dispose has no work to do because each lane is flushed in Write.
func (this *FPAQEncoder) Dispose() {}

// FPAQDecoder entropy decoder derived from fpaq0r by Matt Mahoney & Alexander Ratushnyak.
// See http://mattmahoney.net/dc/#fpaq0.
// Simple (and fast) adaptive entropy bit decoder
type FPAQDecoder struct {
	lanes        *[4]fpaqModel
	low          uint64
	high         uint64
	current      uint64
	bitstream    kanzi.InputBitStream
	buffer       []byte
	bufLimit     int
	index        int
	probs        [4][]int // probability of bit=1
	p            []int    // pointer to current prob
	ctx          byte     // previous bits
	isBsVersion3 bool
}

// NewFPAQDecoder creates a version 8 FPAQ decoder.
func NewFPAQDecoder(bs kanzi.InputBitStream) (*FPAQDecoder, error) {
	return NewFPAQDecoderWithCtx(bs, nil)
}

// NewFPAQDecoderWithCtx creates an instance of FPAQDecoder providing a
// context map.
func NewFPAQDecoderWithCtx(bs kanzi.InputBitStream, ctx *map[string]any) (*FPAQDecoder, error) {
	if bs == nil {
		return nil, errors.New("FPAQ codec: Invalid null bitstream parameter")
	}

	this := &FPAQDecoder{}
	version, err := fpaqVersion(ctx)
	if err != nil {
		return nil, err
	}
	if version >= 8 {
		this.bitstream = bs
		this.lanes = new([4]fpaqModel)
		for i := range this.lanes {
			this.lanes[i].init()
		}
		return this, nil
	}
	this.low = 0
	this.high = _FPAQ_ENTROPY_TOP
	this.bitstream = bs
	this.buffer = make([]byte, 0)
	this.index = 0
	this.ctx = 1

	for i := 0; i < 4; i++ {
		this.probs[i] = make([]int, 256)

		for j := range this.probs[0] {
			this.probs[i][j] = _FPAQ_PSCALE >> 1
		}
	}

	this.p = this.probs[0]
	this.isBsVersion3 = version < 4
	return this, nil
}

func (this *FPAQDecoder) decodeBitV1(pred int) byte {
	// Calculate interval split
	split := ((((this.high - this.low) >> 4) * uint64(pred)) >> 8) + this.low
	var bit byte

	// Update probabilities
	if split >= this.current {
		bit = 1
		this.high = split
		this.p[this.ctx] -= ((this.p[this.ctx] - _FPAQ_PSCALE + 64) >> 6)
		this.ctx += (this.ctx + 1)
	} else {
		bit = 0
		this.low = -^split
		this.p[this.ctx] -= (this.p[this.ctx] >> 6)
		this.ctx += this.ctx
	}

	// Read 32 bits from bitstream
	for (this.low^this.high)>>24 == 0 {
		this.read()
	}

	return bit
}

func decodeFPAQBitV2(low, high, current *uint64, p []int, ctx *byte, index *int, buf []byte, limit int) {
	// Calculate interval split
	split := ((((*high - *low) >> 8) * uint64(p[*ctx])) >> 8) + *low
	// Update probabilities
	if split >= *current {
		*high = split
		p[*ctx] -= ((p[*ctx] - _FPAQ_PSCALE + 64) >> 6)
		*ctx += (*ctx + 1)
	} else {
		*low = -^split
		p[*ctx] -= (p[*ctx] >> 6)
		*ctx += *ctx
	}

	// Renormalize the local range state after each bit.
	if (*low ^ *high) < (1 << 24) {
		renormalizeFPAQDecoder(low, high, current, index, buf, limit)
	}
}

func renormalizeFPAQDecoder(low, high, current *uint64, index *int, buf []byte, limit int) {
	*low = (*low << 32) & _FPAQ_MASK_0_56
	*high = ((*high << 32) | _FPAQ_MASK_0_32) & _FPAQ_MASK_0_56
	*current = (*current << 32) & _FPAQ_MASK_0_56

	if *index+4 > limit {
		*index = limit + 1
	} else {
		val := uint64(binary.BigEndian.Uint32(buf[*index:]))
		*current |= val
		*index += 4
	}
}

func (this *FPAQDecoder) read() {
	this.low = (this.low << 32) & _FPAQ_MASK_0_56
	this.high = ((this.high << 32) | _FPAQ_MASK_0_32) & _FPAQ_MASK_0_56

	if this.index+4 > this.bufLimit {
		this.current = (this.current << 32) & _FPAQ_MASK_0_56
		this.index = this.bufLimit + 1
		return
	}

	val := uint64(binary.BigEndian.Uint32(this.buffer[this.index:]))
	this.current = ((this.current << 32) | val) & _FPAQ_MASK_0_56
	this.index += 4
}

// Read decodes data from the bitstream and return it in the provided buffer.
// Return the number of bytes read from the bitstream.
// Splits big blocks into chunks and decode the chunks byte by byte sequentially from the bitstream.
func (this *FPAQDecoder) Read(block []byte) (int, error) {
	count := len(block)

	if count >= 1<<30 {
		return 0, fmt.Errorf("FPAQ codec: Invalid block size parameter (max is 1<<30): got %v", count)
	}

	if this.lanes != nil {
		return this.readV8(block)
	}
	startChunk := 0
	end := count

	// Split block into chunks, read bit array from bitstream and decode chunk
	for startChunk < end {
		chunkSize := min(_FPAQ_DEFAULT_CHUNK_SIZE, end-startChunk)
		szBytes := int(ReadVarInt(this.bitstream))

		// A payload belongs to one chunk, not to the whole block. Besides
		// preventing excessive allocations, this keeps the bit count below
		// the range where 8*szBytes could overflow.
		if szBytes < 0 || uint64(szBytes) > uint64(chunkSize)<<1 {
			return 0, fmt.Errorf("FPAQ codec: Invalid chunk size (%v)", szBytes)
		}

		this.ensureBuffer(szBytes)

		this.current = this.bitstream.ReadBits(56)

		// read() checks bufLimit before accessing the buffer, so no padding or
		// clearing beyond the payload is necessary.
		if szBytes != 0 {
			this.bitstream.ReadArray(this.buffer, uint(8*szBytes))
		}

		this.bufLimit = szBytes
		this.index = 0
		buf := block[startChunk : startChunk+chunkSize]

		if this.isBsVersion3 == true {
			this.p = this.probs[0]

			for i := range buf {
				this.ctx = 1
				this.decodeBitV1(this.p[this.ctx] >> 4)
				this.decodeBitV1(this.p[this.ctx] >> 4)
				this.decodeBitV1(this.p[this.ctx] >> 4)
				this.decodeBitV1(this.p[this.ctx] >> 4)
				this.decodeBitV1(this.p[this.ctx] >> 4)
				this.decodeBitV1(this.p[this.ctx] >> 4)
				this.decodeBitV1(this.p[this.ctx] >> 4)
				this.decodeBitV1(this.p[this.ctx] >> 4)
				buf[i] = byte(this.ctx)

				if this.index > szBytes {
					return 0, fmt.Errorf("FPAQ codec: Invalid bitstream")
				}

				this.p = this.probs[(this.ctx&0xFF)>>6]
			}
		} else {
			p := this.probs[0]
			low := this.low
			high := this.high
			current := this.current
			index := 0
			ctx := byte(1)
			payload := this.buffer[:szBytes]

			for i := range buf {
				ctx = 1
				decodeFPAQBitV2(&low, &high, &current, p, &ctx, &index, payload, szBytes)
				decodeFPAQBitV2(&low, &high, &current, p, &ctx, &index, payload, szBytes)
				decodeFPAQBitV2(&low, &high, &current, p, &ctx, &index, payload, szBytes)
				decodeFPAQBitV2(&low, &high, &current, p, &ctx, &index, payload, szBytes)
				decodeFPAQBitV2(&low, &high, &current, p, &ctx, &index, payload, szBytes)
				decodeFPAQBitV2(&low, &high, &current, p, &ctx, &index, payload, szBytes)
				decodeFPAQBitV2(&low, &high, &current, p, &ctx, &index, payload, szBytes)
				decodeFPAQBitV2(&low, &high, &current, p, &ctx, &index, payload, szBytes)
				buf[i] = ctx

				if index > szBytes {
					this.low = low
					this.high = high
					this.current = current
					this.index = index
					this.ctx = ctx
					this.p = p
					return 0, fmt.Errorf("FPAQ codec: Invalid bitstream")
				}

				p = this.probs[(ctx&0xFF)>>6]
			}

			this.low = low
			this.high = high
			this.current = current
			this.index = index
			this.ctx = ctx
			this.p = p
		}

		if this.index != szBytes {
			return 0, fmt.Errorf("FPAQ codec: Invalid bitstream")
		}

		startChunk += chunkSize
	}

	return count, nil
}

// BitStream returns the underlying bitstream
func (this *FPAQDecoder) BitStream() kanzi.InputBitStream {
	return this.bitstream
}

// Dispose must be called before getting rid of the entropy decoder
// This implementation does nothing.
func (this *FPAQDecoder) Dispose() {
}

func (this *FPAQDecoder) ensureBuffer(required int) {
	if len(this.buffer) >= required {
		return
	}
	grown := len(this.buffer) + max(len(this.buffer)>>2, 1024)
	this.buffer = make([]byte, max(required, grown))
}

func fpaqVersion(ctx *map[string]any) (uint, error) {
	if ctx != nil {
		if v, ok := (*ctx)["bsVersion"]; ok {
			version, ok := v.(uint)
			if !ok {
				return 0, errors.New("FPAQ codec: invalid bitstream version type")
			}
			return version, nil
		}
	}
	return 8, nil
}

// V8 splits a chunk into contiguous quarters. Each lane retains its model
// across chunks but restarts its range and previous-byte context.
type fpaqModel [4][256]uint16

func (m *fpaqModel) init() {
	for i := range m {
		for j := range m[i] {
			m[i][j] = _FPAQ_PSCALE >> 1
		}
	}
}

type fpaqEncoderLane struct {
	model   fpaqModel
	cache   uint32
	pending int
	data    []byte
}

func (l *fpaqEncoderLane) start(size int) {
	l.cache, l.pending = 0, 1
	if cap(l.data) < size+16 {
		l.data = make([]byte, 0, size+size/8+16)
	}
	l.data = l.data[:0]
}

// Delay all-ones words until a carry can no longer change them.
func (l *fpaqEncoderLane) flushCache(carry uint32) {
	word := l.cache
	for ; l.pending > 0; l.pending-- {
		l.data = binary.BigEndian.AppendUint32(l.data, word+carry)
		word = 0xffffffff
	}
}

//go:noinline
func (l *fpaqEncoderLane) normalize(low, width uint64) (uint64, uint64) {
	carry, top := uint32(low>>56), uint32(low>>24)
	if top != 0xffffffff || carry != 0 {
		l.flushCache(carry)
		l.cache = top
	}
	l.pending++
	return (low & _FPAQ_MASK_0_24) << 32, width << 32
}

func (l *fpaqEncoderLane) finish(low uint64) []byte {
	l.flushCache(uint32(low >> 56))
	l.data = binary.BigEndian.AppendUint32(l.data, uint32(low>>24))
	l.data = append(l.data, byte(low>>16), byte(low>>8), byte(low))
	return l.data[4:] // omit the initial dummy cache word
}

func fpaqEncodeBit(p *[256]uint16, ctx uint8, bit int, rate uint, low, width uint64) (uint64, uint64) {
	prob := int(p[ctx])
	bound := (width >> 16) * uint64(prob)
	if bit == 0 {
		low += bound
		width -= bound
	} else {
		width = bound
	}
	p[ctx] = uint16(prob - ((prob - ((_FPAQ_PSCALE - (1 << rate)) & -bit)) >> rate))
	return low, width
}

// Write encodes a block as four independent lanes per chunk.
func (this *FPAQEncoder) Write(block []byte) (int, error) {
	if len(block) >= 1<<30 {
		return 0, fmt.Errorf("FPAQ codec: invalid block size %d", len(block))
	}
	count := len(block)
	lanes := &this.lanes
	for len(block) > 0 {
		n := min(len(block), _FPAQ_DEFAULT_CHUNK_SIZE)
		q := n / 4
		lanes[0].start(q + 3)
		lanes[1].start(q + 3)
		lanes[2].start(q + 3)
		lanes[3].start(q + 3)
		low0, width0 := uint64(0), _FPAQ_ENTROPY_TOP
		low1, width1 := uint64(0), _FPAQ_ENTROPY_TOP
		low2, width2 := uint64(0), _FPAQ_ENTROPY_TOP
		low3, width3 := uint64(0), _FPAQ_ENTROPY_TOP
		p0, p1 := &lanes[0].model[0], &lanes[1].model[0]
		p2, p3 := &lanes[2].model[0], &lanes[3].model[0]

		if q > 0 {
			b0 := block[:q:q]
			b1 := block[q : 2*q : 2*q]
			b2 := block[2*q : 3*q : 3*q]
			b3 := block[3*q : 4*q : 4*q]
			for i := 0; i < q; i++ {
				v0, v1, v2, v3 := b0[i], b1[i], b2[i], b3[i]
				bits0, bits1 := uint(v0)+256, uint(v1)+256
				bits2, bits3 := uint(v2)+256, uint(v3)+256

				low0, width0 = fpaqEncodeBit(p0, 1, int(v0>>7)&1, 5, low0, width0)
				if width0 < 1<<24 {
					low0, width0 = lanes[0].normalize(low0, width0)
				}
				low1, width1 = fpaqEncodeBit(p1, 1, int(v1>>7)&1, 5, low1, width1)
				if width1 < 1<<24 {
					low1, width1 = lanes[1].normalize(low1, width1)
				}
				low2, width2 = fpaqEncodeBit(p2, 1, int(v2>>7)&1, 5, low2, width2)
				if width2 < 1<<24 {
					low2, width2 = lanes[2].normalize(low2, width2)
				}
				low3, width3 = fpaqEncodeBit(p3, 1, int(v3>>7)&1, 5, low3, width3)
				if width3 < 1<<24 {
					low3, width3 = lanes[3].normalize(low3, width3)
				}

				low0, width0 = fpaqEncodeBit(p0, byte(bits0>>7), int(v0>>6)&1, 5, low0, width0)
				if width0 < 1<<24 {
					low0, width0 = lanes[0].normalize(low0, width0)
				}
				low1, width1 = fpaqEncodeBit(p1, byte(bits1>>7), int(v1>>6)&1, 5, low1, width1)
				if width1 < 1<<24 {
					low1, width1 = lanes[1].normalize(low1, width1)
				}
				low2, width2 = fpaqEncodeBit(p2, byte(bits2>>7), int(v2>>6)&1, 5, low2, width2)
				if width2 < 1<<24 {
					low2, width2 = lanes[2].normalize(low2, width2)
				}
				low3, width3 = fpaqEncodeBit(p3, byte(bits3>>7), int(v3>>6)&1, 5, low3, width3)
				if width3 < 1<<24 {
					low3, width3 = lanes[3].normalize(low3, width3)
				}

				low0, width0 = fpaqEncodeBit(p0, byte(bits0>>6), int(v0>>5)&1, 5, low0, width0)
				if width0 < 1<<24 {
					low0, width0 = lanes[0].normalize(low0, width0)
				}
				low1, width1 = fpaqEncodeBit(p1, byte(bits1>>6), int(v1>>5)&1, 5, low1, width1)
				if width1 < 1<<24 {
					low1, width1 = lanes[1].normalize(low1, width1)
				}
				low2, width2 = fpaqEncodeBit(p2, byte(bits2>>6), int(v2>>5)&1, 5, low2, width2)
				if width2 < 1<<24 {
					low2, width2 = lanes[2].normalize(low2, width2)
				}
				low3, width3 = fpaqEncodeBit(p3, byte(bits3>>6), int(v3>>5)&1, 5, low3, width3)
				if width3 < 1<<24 {
					low3, width3 = lanes[3].normalize(low3, width3)
				}

				low0, width0 = fpaqEncodeBit(p0, byte(bits0>>5), int(v0>>4)&1, 5, low0, width0)
				if width0 < 1<<24 {
					low0, width0 = lanes[0].normalize(low0, width0)
				}
				low1, width1 = fpaqEncodeBit(p1, byte(bits1>>5), int(v1>>4)&1, 5, low1, width1)
				if width1 < 1<<24 {
					low1, width1 = lanes[1].normalize(low1, width1)
				}
				low2, width2 = fpaqEncodeBit(p2, byte(bits2>>5), int(v2>>4)&1, 5, low2, width2)
				if width2 < 1<<24 {
					low2, width2 = lanes[2].normalize(low2, width2)
				}
				low3, width3 = fpaqEncodeBit(p3, byte(bits3>>5), int(v3>>4)&1, 5, low3, width3)
				if width3 < 1<<24 {
					low3, width3 = lanes[3].normalize(low3, width3)
				}

				low0, width0 = fpaqEncodeBit(p0, byte(bits0>>4), int(v0>>3)&1, 6, low0, width0)
				if width0 < 1<<24 {
					low0, width0 = lanes[0].normalize(low0, width0)
				}
				low1, width1 = fpaqEncodeBit(p1, byte(bits1>>4), int(v1>>3)&1, 6, low1, width1)
				if width1 < 1<<24 {
					low1, width1 = lanes[1].normalize(low1, width1)
				}
				low2, width2 = fpaqEncodeBit(p2, byte(bits2>>4), int(v2>>3)&1, 6, low2, width2)
				if width2 < 1<<24 {
					low2, width2 = lanes[2].normalize(low2, width2)
				}
				low3, width3 = fpaqEncodeBit(p3, byte(bits3>>4), int(v3>>3)&1, 6, low3, width3)
				if width3 < 1<<24 {
					low3, width3 = lanes[3].normalize(low3, width3)
				}

				low0, width0 = fpaqEncodeBit(p0, byte(bits0>>3), int(v0>>2)&1, 6, low0, width0)
				if width0 < 1<<24 {
					low0, width0 = lanes[0].normalize(low0, width0)
				}
				low1, width1 = fpaqEncodeBit(p1, byte(bits1>>3), int(v1>>2)&1, 6, low1, width1)
				if width1 < 1<<24 {
					low1, width1 = lanes[1].normalize(low1, width1)
				}
				low2, width2 = fpaqEncodeBit(p2, byte(bits2>>3), int(v2>>2)&1, 6, low2, width2)
				if width2 < 1<<24 {
					low2, width2 = lanes[2].normalize(low2, width2)
				}
				low3, width3 = fpaqEncodeBit(p3, byte(bits3>>3), int(v3>>2)&1, 6, low3, width3)
				if width3 < 1<<24 {
					low3, width3 = lanes[3].normalize(low3, width3)
				}

				low0, width0 = fpaqEncodeBit(p0, byte(bits0>>2), int(v0>>1)&1, 6, low0, width0)
				if width0 < 1<<24 {
					low0, width0 = lanes[0].normalize(low0, width0)
				}
				low1, width1 = fpaqEncodeBit(p1, byte(bits1>>2), int(v1>>1)&1, 6, low1, width1)
				if width1 < 1<<24 {
					low1, width1 = lanes[1].normalize(low1, width1)
				}
				low2, width2 = fpaqEncodeBit(p2, byte(bits2>>2), int(v2>>1)&1, 6, low2, width2)
				if width2 < 1<<24 {
					low2, width2 = lanes[2].normalize(low2, width2)
				}
				low3, width3 = fpaqEncodeBit(p3, byte(bits3>>2), int(v3>>1)&1, 6, low3, width3)
				if width3 < 1<<24 {
					low3, width3 = lanes[3].normalize(low3, width3)
				}

				low0, width0 = fpaqEncodeBit(p0, byte(bits0>>1), int(v0)&1, 6, low0, width0)
				if width0 < 1<<24 {
					low0, width0 = lanes[0].normalize(low0, width0)
				}
				low1, width1 = fpaqEncodeBit(p1, byte(bits1>>1), int(v1)&1, 6, low1, width1)
				if width1 < 1<<24 {
					low1, width1 = lanes[1].normalize(low1, width1)
				}
				low2, width2 = fpaqEncodeBit(p2, byte(bits2>>1), int(v2)&1, 6, low2, width2)
				if width2 < 1<<24 {
					low2, width2 = lanes[2].normalize(low2, width2)
				}
				low3, width3 = fpaqEncodeBit(p3, byte(bits3>>1), int(v3)&1, 6, low3, width3)
				if width3 < 1<<24 {
					low3, width3 = lanes[3].normalize(low3, width3)
				}

				p0, p1 = &lanes[0].model[v0>>6], &lanes[1].model[v1>>6]
				p2, p3 = &lanes[2].model[v2>>6], &lanes[3].model[v3>>6]
			}
		}

		for _, v := range block[4*q : n] {
			bits := uint(v) + 256
			for shift := uint(7); ; shift-- {
				rate := uint(5)
				if shift < 4 {
					rate = 6
				}
				low3, width3 = fpaqEncodeBit(p3, byte(bits>>(shift+1)), int(v>>shift)&1, rate, low3, width3)
				if width3 < 1<<24 {
					low3, width3 = lanes[3].normalize(low3, width3)
				}
				if shift == 0 {
					break
				}
			}
			p3 = &lanes[3].model[v>>6]
		}

		data := [4][]byte{
			lanes[0].finish(low0),
			lanes[1].finish(low1),
			lanes[2].finish(low2),
			lanes[3].finish(low3),
		}
		total := len(data[0]) + len(data[1]) + len(data[2]) + len(data[3])
		WriteVarInt(this.bitstream, uint32(total))
		for _, buf := range data[:3] {
			WriteVarInt(this.bitstream, uint32(len(buf)))
		}
		for _, buf := range data {
			this.bitstream.WriteArray(buf, uint(8*len(buf)))
		}
		block = block[n:]
	}
	return count, nil
}

func fpaqReadSeed(buf []byte) uint64 {
	_ = buf[6]
	return uint64(buf[0])<<48 | uint64(buf[1])<<40 | uint64(buf[2])<<32 |
		uint64(buf[3])<<24 | uint64(buf[4])<<16 | uint64(buf[5])<<8 | uint64(buf[6])
}

//go:noinline
func fpaqDecodeRenorm(width, code uint64, data []byte, idx int) (uint64, uint64, int) {
	if idx < 0 || idx+4 > len(data) {
		return 0, 0, -1
	}
	win := data[idx : idx+4]
	return width << 32, code<<32 | uint64(binary.BigEndian.Uint32(win)), idx + 4
}

func fpaqDecodeBit(p *[256]uint16, ctx byte, rate uint, width, code uint64) (byte, uint64, uint64) {
	prob := int(p[ctx])
	bound := (width >> 16) * uint64(prob)
	bit := 0
	if code < bound {
		bit = 1
		width = bound
	} else {
		code -= bound
		width -= bound
	}
	p[ctx] = uint16(prob - ((prob - ((_FPAQ_PSCALE - (1 << rate)) & -bit)) >> rate))
	return ctx<<1 | byte(bit), width, code
}

func (this *FPAQDecoder) readV8(block []byte) (int, error) {
	count := len(block)
	lanes := this.lanes
	for len(block) > 0 {
		n := min(len(block), _FPAQ_DEFAULT_CHUNK_SIZE)
		total := int(ReadVarInt(this.bitstream))
		if total < 28 || total > 2*n+28 {
			return 0, errors.New("FPAQ codec: invalid chunk size")
		}
		var sizes [4]int
		remaining := total
		for k := 0; k < 3; k++ {
			size := int(ReadVarInt(this.bitstream))
			if size < 7 || size > remaining-7*(3-k) {
				return 0, errors.New("FPAQ codec: invalid lane size")
			}
			sizes[k] = size
			remaining -= size
		}
		sizes[3] = remaining
		this.ensureBuffer(total)
		this.bitstream.ReadArray(this.buffer, uint(total*8))

		buf0 := this.buffer[:sizes[0]]
		off1 := sizes[0] + sizes[1]
		buf1 := this.buffer[sizes[0]:off1]
		off2 := off1 + sizes[2]
		buf2 := this.buffer[off1:off2]
		buf3 := this.buffer[off2:total]

		code0, code1 := fpaqReadSeed(buf0), fpaqReadSeed(buf1)
		code2, code3 := fpaqReadSeed(buf2), fpaqReadSeed(buf3)
		width0, width1 := _FPAQ_ENTROPY_TOP, _FPAQ_ENTROPY_TOP
		width2, width3 := _FPAQ_ENTROPY_TOP, _FPAQ_ENTROPY_TOP
		idx0, idx1, idx2, idx3 := 7, 7, 7, 7
		p0, p1 := &lanes[0][0], &lanes[1][0]
		p2, p3 := &lanes[2][0], &lanes[3][0]

		q := n / 4
		if q > 0 {
			b0 := block[:q:q]
			b1 := block[q : 2*q : 2*q]
			b2 := block[2*q : 3*q : 3*q]
			b3 := block[3*q : 4*q : 4*q]
			for i := 0; i < q; i++ {
				var c0, c1, c2, c3 byte = 1, 1, 1, 1

				c0, width0, code0 = fpaqDecodeBit(p0, c0, 5, width0, code0)
				if width0 < 1<<24 {
					width0, code0, idx0 = fpaqDecodeRenorm(width0, code0, buf0, idx0)
				}
				c1, width1, code1 = fpaqDecodeBit(p1, c1, 5, width1, code1)
				if width1 < 1<<24 {
					width1, code1, idx1 = fpaqDecodeRenorm(width1, code1, buf1, idx1)
				}
				c2, width2, code2 = fpaqDecodeBit(p2, c2, 5, width2, code2)
				if width2 < 1<<24 {
					width2, code2, idx2 = fpaqDecodeRenorm(width2, code2, buf2, idx2)
				}
				c3, width3, code3 = fpaqDecodeBit(p3, c3, 5, width3, code3)
				if width3 < 1<<24 {
					width3, code3, idx3 = fpaqDecodeRenorm(width3, code3, buf3, idx3)
				}

				c0, width0, code0 = fpaqDecodeBit(p0, c0, 5, width0, code0)
				if width0 < 1<<24 {
					width0, code0, idx0 = fpaqDecodeRenorm(width0, code0, buf0, idx0)
				}
				c1, width1, code1 = fpaqDecodeBit(p1, c1, 5, width1, code1)
				if width1 < 1<<24 {
					width1, code1, idx1 = fpaqDecodeRenorm(width1, code1, buf1, idx1)
				}
				c2, width2, code2 = fpaqDecodeBit(p2, c2, 5, width2, code2)
				if width2 < 1<<24 {
					width2, code2, idx2 = fpaqDecodeRenorm(width2, code2, buf2, idx2)
				}
				c3, width3, code3 = fpaqDecodeBit(p3, c3, 5, width3, code3)
				if width3 < 1<<24 {
					width3, code3, idx3 = fpaqDecodeRenorm(width3, code3, buf3, idx3)
				}

				c0, width0, code0 = fpaqDecodeBit(p0, c0, 5, width0, code0)
				if width0 < 1<<24 {
					width0, code0, idx0 = fpaqDecodeRenorm(width0, code0, buf0, idx0)
				}
				c1, width1, code1 = fpaqDecodeBit(p1, c1, 5, width1, code1)
				if width1 < 1<<24 {
					width1, code1, idx1 = fpaqDecodeRenorm(width1, code1, buf1, idx1)
				}
				c2, width2, code2 = fpaqDecodeBit(p2, c2, 5, width2, code2)
				if width2 < 1<<24 {
					width2, code2, idx2 = fpaqDecodeRenorm(width2, code2, buf2, idx2)
				}
				c3, width3, code3 = fpaqDecodeBit(p3, c3, 5, width3, code3)
				if width3 < 1<<24 {
					width3, code3, idx3 = fpaqDecodeRenorm(width3, code3, buf3, idx3)
				}

				c0, width0, code0 = fpaqDecodeBit(p0, c0, 5, width0, code0)
				if width0 < 1<<24 {
					width0, code0, idx0 = fpaqDecodeRenorm(width0, code0, buf0, idx0)
				}
				c1, width1, code1 = fpaqDecodeBit(p1, c1, 5, width1, code1)
				if width1 < 1<<24 {
					width1, code1, idx1 = fpaqDecodeRenorm(width1, code1, buf1, idx1)
				}
				c2, width2, code2 = fpaqDecodeBit(p2, c2, 5, width2, code2)
				if width2 < 1<<24 {
					width2, code2, idx2 = fpaqDecodeRenorm(width2, code2, buf2, idx2)
				}
				c3, width3, code3 = fpaqDecodeBit(p3, c3, 5, width3, code3)
				if width3 < 1<<24 {
					width3, code3, idx3 = fpaqDecodeRenorm(width3, code3, buf3, idx3)
				}

				c0, width0, code0 = fpaqDecodeBit(p0, c0, 6, width0, code0)
				if width0 < 1<<24 {
					width0, code0, idx0 = fpaqDecodeRenorm(width0, code0, buf0, idx0)
				}
				c1, width1, code1 = fpaqDecodeBit(p1, c1, 6, width1, code1)
				if width1 < 1<<24 {
					width1, code1, idx1 = fpaqDecodeRenorm(width1, code1, buf1, idx1)
				}
				c2, width2, code2 = fpaqDecodeBit(p2, c2, 6, width2, code2)
				if width2 < 1<<24 {
					width2, code2, idx2 = fpaqDecodeRenorm(width2, code2, buf2, idx2)
				}
				c3, width3, code3 = fpaqDecodeBit(p3, c3, 6, width3, code3)
				if width3 < 1<<24 {
					width3, code3, idx3 = fpaqDecodeRenorm(width3, code3, buf3, idx3)
				}

				c0, width0, code0 = fpaqDecodeBit(p0, c0, 6, width0, code0)
				if width0 < 1<<24 {
					width0, code0, idx0 = fpaqDecodeRenorm(width0, code0, buf0, idx0)
				}
				c1, width1, code1 = fpaqDecodeBit(p1, c1, 6, width1, code1)
				if width1 < 1<<24 {
					width1, code1, idx1 = fpaqDecodeRenorm(width1, code1, buf1, idx1)
				}
				c2, width2, code2 = fpaqDecodeBit(p2, c2, 6, width2, code2)
				if width2 < 1<<24 {
					width2, code2, idx2 = fpaqDecodeRenorm(width2, code2, buf2, idx2)
				}
				c3, width3, code3 = fpaqDecodeBit(p3, c3, 6, width3, code3)
				if width3 < 1<<24 {
					width3, code3, idx3 = fpaqDecodeRenorm(width3, code3, buf3, idx3)
				}

				c0, width0, code0 = fpaqDecodeBit(p0, c0, 6, width0, code0)
				if width0 < 1<<24 {
					width0, code0, idx0 = fpaqDecodeRenorm(width0, code0, buf0, idx0)
				}
				c1, width1, code1 = fpaqDecodeBit(p1, c1, 6, width1, code1)
				if width1 < 1<<24 {
					width1, code1, idx1 = fpaqDecodeRenorm(width1, code1, buf1, idx1)
				}
				c2, width2, code2 = fpaqDecodeBit(p2, c2, 6, width2, code2)
				if width2 < 1<<24 {
					width2, code2, idx2 = fpaqDecodeRenorm(width2, code2, buf2, idx2)
				}
				c3, width3, code3 = fpaqDecodeBit(p3, c3, 6, width3, code3)
				if width3 < 1<<24 {
					width3, code3, idx3 = fpaqDecodeRenorm(width3, code3, buf3, idx3)
				}

				c0, width0, code0 = fpaqDecodeBit(p0, c0, 6, width0, code0)
				if width0 < 1<<24 {
					width0, code0, idx0 = fpaqDecodeRenorm(width0, code0, buf0, idx0)
				}
				c1, width1, code1 = fpaqDecodeBit(p1, c1, 6, width1, code1)
				if width1 < 1<<24 {
					width1, code1, idx1 = fpaqDecodeRenorm(width1, code1, buf1, idx1)
				}
				c2, width2, code2 = fpaqDecodeBit(p2, c2, 6, width2, code2)
				if width2 < 1<<24 {
					width2, code2, idx2 = fpaqDecodeRenorm(width2, code2, buf2, idx2)
				}
				c3, width3, code3 = fpaqDecodeBit(p3, c3, 6, width3, code3)
				if width3 < 1<<24 {
					width3, code3, idx3 = fpaqDecodeRenorm(width3, code3, buf3, idx3)
				}

				if (idx0 | idx1 | idx2 | idx3) < 0 {
					return 0, errors.New("FPAQ codec: lane underrun")
				}

				b0[i], b1[i], b2[i], b3[i] = c0, c1, c2, c3
				p0, p1 = &lanes[0][c0>>6], &lanes[1][c1>>6]
				p2, p3 = &lanes[2][c2>>6], &lanes[3][c3>>6]
			}
		}

		for i := 4 * q; i < n; i++ {
			var c3 byte = 1
			for j := 0; j < 4; j++ {
				c3, width3, code3 = fpaqDecodeBit(p3, c3, 5, width3, code3)
				if width3 < 1<<24 {
					width3, code3, idx3 = fpaqDecodeRenorm(width3, code3, buf3, idx3)
				}
			}
			for j := 0; j < 4; j++ {
				c3, width3, code3 = fpaqDecodeBit(p3, c3, 6, width3, code3)
				if width3 < 1<<24 {
					width3, code3, idx3 = fpaqDecodeRenorm(width3, code3, buf3, idx3)
				}
			}
			if idx3 < 0 {
				return 0, errors.New("FPAQ codec: lane underrun")
			}
			block[i] = c3
			p3 = &lanes[3][c3>>6]
		}

		if idx0 != len(buf0) || idx1 != len(buf1) || idx2 != len(buf2) || idx3 != len(buf3) {
			return 0, errors.New("FPAQ codec: unused lane data")
		}
		block = block[n:]
	}
	return count, nil
}
