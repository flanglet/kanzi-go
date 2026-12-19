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
	_TPAQ_TOP       = uint64(0x00FFFFFFFFFFFFFF)
	_TPAQ_MASK_0_56 = uint64(0x00FFFFFFFFFFFFFF)
	_TPAQ_MASK_0_24 = uint64(0x0000000000FFFFFF)
	_TPAQ_MASK_0_32 = uint64(0x00000000FFFFFFFF)
	_TPAQ_MAX_BLOCK = 1 << 30
	_TPAQ_MAX_CHUNK = 1 << 26
)

func growTPAQBuffer(buf []byte, required int, minGrow int) []byte {
	if len(buf) >= required {
		return buf
	}

	grownSize := len(buf) + max(len(buf)>>2, minGrow)
	newSize := max(required, max(grownSize, 1024))
	newBuf := make([]byte, newSize)
	copy(newBuf, buf)
	return newBuf
}

func resolveTPAQExtra(ctx *map[string]any) (bool, error) {
	if ctx == nil {
		return false, nil
	}

	if val, containsKey := (*ctx)["entropy"]; containsKey {
		codec, ok := val.(string)

		if ok == false {
			return false, fmt.Errorf("TPAQ codec: invalid entropy parameter type")
		}

		return codec == "TPAQX", nil
	}

	return false, nil
}

// TPAQEncoder combines the TPAQ model and binary range coder in one entropy encoder.
type TPAQEncoder struct {
	model      *tpaqModel
	low        uint64
	high       uint64
	bitstream  kanzi.OutputBitStream
	disposed   bool
	byteBypass bool
	buffer     []byte
	index      int
}

// NewTPAQEncoder creates a TPAQEncoder using the context's entropy name to select TPAQ/TPAQX.
func NewTPAQEncoder(bs kanzi.OutputBitStream, ctx *map[string]any) (*TPAQEncoder, error) {
	extra, err := resolveTPAQExtra(ctx)

	if err != nil {
		return nil, err
	}

	return newTPAQEncoderWithMode(bs, ctx, extra, false)
}

func newTPAQEncoderWithMode(bs kanzi.OutputBitStream, ctx *map[string]any,
	extra bool, defaultByteBypass bool) (*TPAQEncoder, error) {
	if bs == nil {
		return nil, errors.New("TPAQ codec: Invalid null bitstream parameter")
	}

	model, err := newTPAQModel(ctx, extra)

	if err != nil {
		return nil, err
	}

	byteBypass := defaultByteBypass

	if ctx != nil {
		if val, containsKey := (*ctx)["tpaqByteBypass"]; containsKey {
			flag, ok := val.(uint)

			if ok == false {
				return nil, fmt.Errorf("TPAQ codec: invalid tpaqByteBypass parameter type")
			}

			byteBypass = flag != 0
		}
	}

	this := &TPAQEncoder{
		model:      model,
		low:        0,
		high:       _TPAQ_TOP,
		bitstream:  bs,
		byteBypass: byteBypass,
		buffer:     make([]byte, 0),
	}

	// Encoders now emit v8, so always store the selected mode in the entropy payload.
	if this.byteBypass {
		this.bitstream.WriteBits(1, 1)
	} else {
		this.bitstream.WriteBits(0, 1)
	}

	return this, nil
}

// Write encodes block into the bitstream and returns the number of bytes consumed.
func (this *TPAQEncoder) Write(block []byte) (int, error) {
	count := len(block)

	if count >= _TPAQ_MAX_BLOCK {
		return -1, errors.New("TPAQ codec: Invalid block size parameter (max is 1<<30)")
	}

	if count == 0 {
		return 0, nil
	}

	startChunk := 0
	end := count
	length := max(count, 64)

	if length >= _TPAQ_MAX_CHUNK {
		if length/8 < _TPAQ_MAX_CHUNK {
			length = count >> 3
		} else {
			length = count >> 4
		}
	}

	extra := max(length>>3, min(length, 1<<16))
	bufSize := length + extra
	this.buffer = growTPAQBuffer(this.buffer, bufSize, 1<<10)

	for startChunk < end {
		chunkSize := min(length, end-startChunk)
		endChunk := startChunk + chunkSize
		this.index = 0

		for i := startChunk; i < endChunk; i++ {
			this.encodeByte(block[i])
		}

		WriteVarInt(this.bitstream, uint32(this.index))
		this.bitstream.WriteArray(this.buffer, uint(8*this.index))
		startChunk = endChunk

		if startChunk < end {
			this.bitstream.WriteBits(this.low|_TPAQ_MASK_0_24, 56)
		}
	}

	return count, nil
}

func (this *TPAQEncoder) flush() {
	if len(this.buffer)-this.index < 4 {
		this.buffer = growTPAQBuffer(this.buffer, this.index+4, 1<<10)
	}

	binary.BigEndian.PutUint32(this.buffer[this.index:], uint32(this.high>>24))
	this.index += 4
	this.low <<= 32
	this.high = (this.high << 32) | _TPAQ_MASK_0_32
}

func (this *TPAQEncoder) encodeFirstBit(bit byte) {
	this.model.preparePrediction()
	this.encodeBit(bit)
}

func (this *TPAQEncoder) encodeBit(bit byte) {
	value := byte(0)

	if bit != 0 {
		value = 1
	}

	mid := this.low + ((((this.high - this.low) >> 4) * uint64(this.model.prediction())) >> 8)

	if value != 0 {
		this.high = mid
	} else {
		this.low = mid + 1
	}

	this.model.updateBit(value)

	if ((this.low ^ this.high) >> 24) == 0 {
		this.flush()
	}
}

func (this *TPAQEncoder) encodeLastBit(bit byte) {
	value := byte(0)

	if bit != 0 {
		value = 1
	}

	mid := this.low + ((((this.high - this.low) >> 4) * uint64(this.model.prediction())) >> 8)

	if value != 0 {
		this.high = mid
	} else {
		this.low = mid + 1
	}

	this.model.updateLastBit(value)

	if ((this.low ^ this.high) >> 24) == 0 {
		this.flush()
	}
}

func (this *TPAQEncoder) encodeBypassBit(bit int, pred int) {
	mid := this.low + ((((this.high - this.low) >> 4) * uint64(pred)) >> 8)

	if bit != 0 {
		this.high = mid
	} else {
		this.low = mid + 1
	}

	if ((this.low ^ this.high) >> 24) == 0 {
		this.flush()
	}
}

func (this *TPAQEncoder) encodeByte(value byte) {
	val := int(value)

	// A confident match uses one match-success decision instead of eight bit decisions.
	if this.byteBypass {
		p, expected := this.model.getByteBypassProbability()

		if p >= 0 {
			matched := 0

			if val == expected {
				matched = 1
			}

			this.encodeBypassBit(matched, p)

			if matched != 0 {
				// Update match statistics and advance byte contexts without bit-level updates.
				this.model.updateByteBypass(val)
				this.model.skipByte(val)
				return
			}
		}
	}

	// No confident match, or a rejected one: code the byte through the regular bit model.
	this.encodeFirstBit(value & 0x80)
	this.encodeBit(value & 0x40)
	this.encodeBit(value & 0x20)
	this.encodeBit(value & 0x10)
	this.encodeBit(value & 0x08)
	this.encodeBit(value & 0x04)
	this.encodeBit(value & 0x02)
	this.encodeLastBit(value & 0x01)

	// Train match confidence on the actual byte so later bypass decisions are calibrated.
	if this.byteBypass {
		this.model.updateByteBypass(val)
	}
}

// BitStream returns the underlying output bitstream.
func (this *TPAQEncoder) BitStream() kanzi.OutputBitStream {
	return this.bitstream
}

// Dispose flushes the remaining range bits to the bitstream.
func (this *TPAQEncoder) Dispose() {
	if this.disposed {
		return
	}

	this.disposed = true
	this.bitstream.WriteBits(this.low|_TPAQ_MASK_0_24, 56)
}

// TPAQDecoder combines the TPAQ model and binary range coder in one entropy decoder.
type TPAQDecoder struct {
	model      *tpaqModel
	low        uint64
	high       uint64
	current    uint64
	bitstream  kanzi.InputBitStream
	byteBypass bool
	buffer     []byte
	index      int
	payloadEnd int
	err        error
}

// NewTPAQDecoder creates a TPAQDecoder using the context's entropy name to select TPAQ/TPAQX.
func NewTPAQDecoder(bs kanzi.InputBitStream, ctx *map[string]any) (*TPAQDecoder, error) {
	extra, err := resolveTPAQExtra(ctx)

	if err != nil {
		return nil, err
	}

	return newTPAQDecoderWithMode(bs, ctx, extra)
}

func newTPAQDecoderWithMode(bs kanzi.InputBitStream, ctx *map[string]any,
	extra bool) (*TPAQDecoder, error) {
	if bs == nil {
		return nil, errors.New("TPAQ codec: Invalid null bitstream parameter")
	}

	model, err := newTPAQModel(ctx, extra)

	if err != nil {
		return nil, err
	}

	this := &TPAQDecoder{
		model:     model,
		low:       0,
		high:      _TPAQ_TOP,
		bitstream: bs,
		buffer:    make([]byte, 0),
	}

	// The decoder gets the mode from the payload, not from a context option; v7 has no bit.
	bsVersion := uint(8)

	if ctx != nil {
		if val, containsKey := (*ctx)["bsVersion"]; containsKey {
			bsVersion = val.(uint)
		}
	}

	if bsVersion >= 8 {
		this.byteBypass = this.bitstream.ReadBits(1) != 0
	}

	return this, nil
}

// Read decodes data from the bitstream into block and returns the number of bytes decoded.
func (this *TPAQDecoder) Read(block []byte) (int, error) {
	count := len(block)

	if count >= _TPAQ_MAX_BLOCK {
		return -1, errors.New("TPAQ codec: Invalid block size parameter (max is 1<<30)")
	}

	if count == 0 {
		return 0, nil
	}

	startChunk := 0
	end := count
	length := max(count, 64)

	if length >= _TPAQ_MAX_CHUNK {
		if length/8 < _TPAQ_MAX_CHUNK {
			length = count >> 3
		} else {
			length = count >> 4
		}
	}

	this.buffer = growTPAQBuffer(this.buffer, length+(length>>3), 1<<20)

	for startChunk < end {
		chunkSize := min(length, end-startChunk)
		szBytes := ReadVarInt(this.bitstream)
		maxEncodedSize := min(uint64(chunkSize)<<5, uint64(^uint(0)>>3))

		if uint64(szBytes) > maxEncodedSize {
			return 0, errors.New("TPAQ codec: Invalid bitstream")
		}

		this.payloadEnd = int(szBytes)
		this.current = this.bitstream.ReadBits(56)

		if int(szBytes) <= len(this.buffer) {
			if szBytes != 0 {
				this.bitstream.ReadArray(this.buffer, uint(8*szBytes))
			}
		} else {
			// Read incrementally so a bogus szBytes in a truncated stream cannot
			// trigger a huge upfront allocation before hitting EOF.
			offset := 0
			target := int(szBytes)

			for offset < target {
				step := max(len(this.buffer), 65536)
				toRead := min(target-offset, step)

				if offset+toRead > len(this.buffer) {
					this.buffer = growTPAQBuffer(this.buffer, offset+toRead, 1<<20)
				}

				this.bitstream.ReadArray(this.buffer[offset:], uint(8*toRead))
				offset += toRead
			}
		}

		this.index = 0
		this.err = nil
		endChunk := startChunk + chunkSize

		for i := startChunk; i < endChunk; i++ {
			block[i] = this.decodeByte()

			if this.err != nil {
				return startChunk, this.err
			}
		}

		if this.index != this.payloadEnd {
			return 0, errors.New("TPAQ codec: Invalid bitstream")
		}

		startChunk = endChunk
	}

	return count, nil
}

func (this *TPAQDecoder) read() {
	if this.index+4 > this.payloadEnd {
		if this.err == nil {
			this.err = errors.New("Invalid bitstream: binary entropy payload underrun")
		}
		return
	}

	this.low = (this.low << 32) & _TPAQ_MASK_0_56
	this.high = ((this.high << 32) | _TPAQ_MASK_0_32) & _TPAQ_MASK_0_56
	val := uint64(binary.BigEndian.Uint32(this.buffer[this.index:]))
	this.current = ((this.current << 32) | val) & _TPAQ_MASK_0_56
	this.index += 4
}

func (this *TPAQDecoder) decodeFirstBit() byte {
	this.model.preparePrediction()
	return this.decodeBit()
}

func (this *TPAQDecoder) decodeBit() byte {
	split := ((((this.high - this.low) >> 4) * uint64(this.model.prediction())) >> 8) + this.low
	var bit byte

	if split >= this.current {
		bit = 1
		this.high = split
	} else {
		bit = 0
		this.low = split + 1
	}

	this.model.updateBit(bit)

	if ((this.low ^ this.high) >> 24) == 0 {
		this.read()
	}

	return bit
}

func (this *TPAQDecoder) decodeLastBit() byte {
	split := ((((this.high - this.low) >> 4) * uint64(this.model.prediction())) >> 8) + this.low
	var bit byte

	if split >= this.current {
		bit = 1
		this.high = split
	} else {
		bit = 0
		this.low = split + 1
	}

	this.model.updateLastBit(bit)

	if ((this.low ^ this.high) >> 24) == 0 {
		this.read()
	}

	return bit
}

func (this *TPAQDecoder) decodeBypassBit(pred int) int {
	split := ((((this.high - this.low) >> 4) * uint64(pred)) >> 8) + this.low
	bit := 0

	if split >= this.current {
		bit = 1
		this.high = split
	} else {
		this.low = split + 1
	}

	if ((this.low ^ this.high) >> 24) == 0 {
		this.read()
	}

	return bit
}

func (this *TPAQDecoder) decodeByte() byte {
	// A confident match uses one match-success decision instead of eight bit decisions.
	if this.byteBypass {
		p, expected := this.model.getByteBypassProbability()

		if p >= 0 {
			if this.decodeBypassBit(p) != 0 {
				// Update match statistics and advance byte contexts without bit-level updates.
				this.model.updateByteBypass(expected)
				this.model.skipByte(expected)
				return byte(expected)
			}
		}
	}

	// No confident match, or a rejected one: decode the byte through the regular bit model.
	value := (this.decodeFirstBit() << 7) |
		(this.decodeBit() << 6) |
		(this.decodeBit() << 5) |
		(this.decodeBit() << 4) |
		(this.decodeBit() << 3) |
		(this.decodeBit() << 2) |
		(this.decodeBit() << 1) |
		this.decodeLastBit()

	// Train match confidence on the decoded byte so later bypass decisions are calibrated.
	if this.byteBypass {
		this.model.updateByteBypass(int(value))
	}

	return value
}

// BitStream returns the underlying input bitstream.
func (this *TPAQDecoder) BitStream() kanzi.InputBitStream {
	return this.bitstream
}

// Dispose does nothing for TPAQDecoder.
func (this *TPAQDecoder) Dispose() {
}
