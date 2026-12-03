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
	internal "github.com/flanglet/kanzi-go/v2/internal"
)

const (
	_HUF_MIN_CHUNK_SIZE       = 1024
	_HUF_MAX_CHUNK_SIZE       = 1 << 14
	_HUF_ORDER1_CHUNK_SHIFT   = 5
	_HUF_ORDER1_CONTEXTS      = 256
	_HUF_FRAGMENT_GUARD_BYTES = 8
	_HUF_MAX_SYMBOL_SIZE_V4   = 12
	_HUF_DECODING_MASK_V4     = (1 << _HUF_MAX_SYMBOL_SIZE_V4) - 1
)

// Return the number of codes generated
func generateCanonicalCodes(sizes []byte, codes []uint16, symbols []int, maxSymbolSize int) (int, error) {
	count := len(symbols)

	if count == 0 {
		return 0, nil
	}

	if count > 256 {
		return -1, errors.New("Could not generate Huffman codes: invalid symbol count")
	}

	if count > 1 {
		sorted := true
		prev := -1
		var offsets [_HUF_MAX_SYMBOL_SIZE_V4 + 1]uint16

		for _, s := range symbols {
			if s < 0 || s > 255 {
				return -1, errors.New("Could not generate Huffman codes: invalid symbol")
			}

			length := sizes[s]

			if length == 0 {
				return -1, errors.New("Could not generate Huffman codes: invalid code length")
			}

			if int(length) > maxSymbolSize || int(length) > _HUF_MAX_SYMBOL_SIZE_V4 {
				return -1, fmt.Errorf("Could not generate Huffman codes: max code length (%d bits) exceeded", maxSymbolSize)
			}

			sorted = sorted && s > prev
			prev = s
			offsets[length]++
		}

		var offset uint16

		for length := 1; length <= _HUF_MAX_SYMBOL_SIZE_V4; length++ {
			n := offsets[length]
			offsets[length] = offset
			offset += n
		}

		if sorted {
			var tmp [256]int

			for _, s := range symbols {
				length := sizes[s]
				tmp[offsets[length]] = s
				offsets[length]++
			}

			copy(symbols, tmp[:count])
		} else {
			var present [256]bool

			for _, s := range symbols {
				if present[s] {
					return -1, errors.New("Could not generate Huffman codes: duplicate symbol")
				}

				present[s] = true
			}

			// Scanning symbols in value order preserves the tie break.
			for s, found := range &present {
				if found {
					length := sizes[s]
					symbols[offsets[length]] = s
					offsets[length]++
				}
			}
		}
	}

	code := uint16(0)
	curLen := sizes[symbols[0]]

	for _, s := range symbols {
		code <<= (sizes[s] - curLen)
		curLen = sizes[s]
		codes[s] = code
		code++
	}

	return count, nil
}

// HuffmanEncoder  Implementation of a static Huffman encoder.
// Uses in place generation of canonical codes instead of a tree
type HuffmanEncoder struct {
	bitstream   kanzi.OutputBitStream
	codes       [256]uint16
	buffer      []byte
	freqs       []int
	codesOrder1 []uint16
	chunkSize   int
	order       int
}

// NewHuffmanEncoder creates an instance of HuffmanEncoder.
// Since the number of args is variable, this function can be called like this:
// NewHuffmanEncoder(bs) or NewHuffmanEncoder(bs, 16384) (the second argument
// being the chunk size)
func NewHuffmanEncoder(bs kanzi.OutputBitStream, args ...int) (*HuffmanEncoder, error) {
	return NewHuffmanEncoderWithOrder(bs, 0, args...)
}

// NewHuffmanEncoderWithOrder creates a Huffman encoder for the requested order.
// The optional chunk size is the order-0 base size and is multiplied by 32 for
// order 1.
func NewHuffmanEncoderWithOrder(bs kanzi.OutputBitStream, order int, args ...int) (*HuffmanEncoder, error) {
	if bs == nil {
		return nil, errors.New("Huffman codec: Invalid null bitstream parameter")
	}

	if order != 0 && order != 1 {
		return nil, errors.New("Huffman codec: The order must be 0 or 1")
	}

	if len(args) > 1 {
		return nil, errors.New("Huffman codec: At most one chunk size can be provided")
	}

	chkSize := _HUF_MAX_CHUNK_SIZE

	if len(args) == 1 {
		chkSize = args[0]

		if chkSize < _HUF_MIN_CHUNK_SIZE {
			return nil, fmt.Errorf("Huffman codec: The chunk size must be at least %d", _HUF_MIN_CHUNK_SIZE)
		}

		if chkSize > _HUF_MAX_CHUNK_SIZE {
			return nil, fmt.Errorf("Huffman codec: The chunk size must be at most %d", _HUF_MAX_CHUNK_SIZE)
		}
	}

	this := &HuffmanEncoder{}
	this.bitstream = bs
	this.chunkSize = chkSize << (order * _HUF_ORDER1_CHUNK_SHIFT)
	this.order = order

	// Default frequencies, sizes and codes
	for i := range &this.codes {
		this.codes[i] = uint16(i)
	}

	return this, nil
}

// Rebuild Huffman codes
func (this *HuffmanEncoder) updateFrequencies(freqs []int) (int, error) {
	if freqs == nil || len(freqs) != 256 {
		return 0, errors.New("Huffman codec: Invalid frequencies parameter")
	}

	count := 0
	var sizes [256]byte
	var alphabet [256]int

	for i := range &this.codes {
		this.codes[i] = 0

		if freqs[i] > 0 {
			alphabet[count] = i
			count++
		}
	}

	symbols := alphabet[0:count]

	if _, err := EncodeAlphabet(this.bitstream, symbols); err != nil {
		return count, err
	}

	if count == 0 {
		return 0, nil
	}

	if count == 1 {
		this.codes[symbols[0]] = 1 << 12
		sizes[symbols[0]] = 1
	} else {
		var ranks [256]int

		// Sort ranks by increasing freqs (first key) and increasing value (second key)
		for i := range symbols {
			ranks[i] = (freqs[symbols[i]] << 8) | symbols[i]
		}

		var maxCodeLen int
		var err error

		if maxCodeLen, err = this.computeCodeLengths(sizes[:], ranks[0:count]); err != nil {
			return count, err
		}

		if maxCodeLen > _HUF_MAX_SYMBOL_SIZE_V4 {
			maxCodeLen = limitCodeLengths(freqs, sizes[:], ranks[:count])
		}

		if maxCodeLen > _HUF_MAX_SYMBOL_SIZE_V4 {
			// Unlikely branch when no codes could be found that fit within _HUF_MAX_SYMBOL_SIZE_V4 width
			for i := 0; i < count; i++ {
				this.codes[alphabet[i]] = uint16(i)
				sizes[alphabet[i]] = 8
			}
		} else {
			copy(ranks[:], symbols)

			if _, err = generateCanonicalCodes(sizes[:], this.codes[:], ranks[0:count], _HUF_MAX_SYMBOL_SIZE_V4); err != nil {
				return count, err
			}
		}
	}

	// Transmit code lengths only, frequencies and codes do not matter
	egenc, err := NewExpGolombEncoder(this.bitstream, true)

	if err != nil {
		return count, err
	}

	prevSize := byte(2)

	// Pack size and code (size <= _HUF_MAX_SYMBOL_SIZE bits)
	// Unary encode the length differences
	for _, s := range symbols {
		curSize := sizes[s]
		this.codes[s] |= (uint16(curSize) << 12)
		egenc.EncodeByte(curSize - prevSize)
		prevSize = curSize
	}

	egenc.Dispose()
	return count, nil
}

func limitCodeLengths(freqs []int, sizes []byte, ranks []int) int {
	const maxLen = _HUF_MAX_SYMBOL_SIZE_V4
	kraftSum := 0

	// Clamp lengths and sum Kraft weights in units of 2^-maxLen.
	for _, s := range ranks {
		sizes[s] = min(sizes[s], maxLen)
		kraftSum += 1 << (maxLen - sizes[s])
	}

	debt := kraftSum - (1 << maxLen)

	if debt <= 0 {
		return maxLen
	}

	// Repay the excess by lengthening the lowest-cost eligible symbol.
	for debt > 0 {
		bestSymbol := -1
		bestStep := 0
		bestCost := ^uint64(0)

		for _, s := range ranks {
			idx := maxLen - 1 - int(sizes[s])

			if idx < 0 {
				continue
			}

			step := 1 << idx

			if step > debt {
				break
			}

			cost := (uint64(freqs[s]) << (maxLen - 1)) >> idx

			if cost < bestCost {
				bestCost = cost
				bestSymbol = s
				bestStep = step
			}
		}

		if bestSymbol < 0 {
			for _, s := range ranks {
				if sizes[s] < maxLen {
					bestSymbol = s
					bestStep = 1 << (maxLen - 1 - sizes[s])
					break
				}
			}
		}

		sizes[bestSymbol]++
		debt -= bestStep
	}

	// Use any remaining capacity to shorten the highest-frequency eligible symbol.
	for spare := -debt; spare > 0; {
		bestSymbol := -1
		bestStep := 0

		for i := len(ranks) - 1; i >= 0; i-- {
			s := ranks[i]

			if sizes[s] <= 1 {
				continue
			}

			step := 1 << (maxLen - sizes[s])

			if step <= spare {
				bestSymbol = s
				bestStep = step
				break
			}
		}

		if bestSymbol < 0 {
			break
		}

		sizes[bestSymbol]--
		spare -= bestStep
	}

	return maxLen
}

// Sort by increasing frequency, preserving the initial symbol order for ties.
func sortHuffmanRanks(ranks []int) {
	if len(ranks) < 24 {
		for i := 1; i < len(ranks); i++ {
			rank := ranks[i]
			j := i

			for j > 0 && ranks[j-1] > rank {
				ranks[j] = ranks[j-1]
				j--
			}

			ranks[j] = rank
		}

		return
	}

	var low, mid [256]int
	var high [16]int
	var tmp [256]int
	maxFreqBits := 0

	for _, rank := range ranks {
		freq := rank >> 8
		maxFreqBits |= freq
		low[freq&255]++
		mid[(freq>>8)&255]++
	}

	lowOffset, midOffset := 0, 0

	for i := range &low {
		low[i], lowOffset = lowOffset, lowOffset+low[i]
		mid[i], midOffset = midOffset, midOffset+mid[i]
	}

	for _, rank := range ranks {
		key := (rank >> 8) & 255
		tmp[low[key]] = rank
		low[key]++
	}

	if maxFreqBits < 256 {
		copy(ranks, tmp[:len(ranks)])
		return
	}

	for _, rank := range tmp[:len(ranks)] {
		key := (rank >> 16) & 255
		ranks[mid[key]] = rank
		mid[key]++
		high[rank>>24]++
	}

	if maxFreqBits < 65536 {
		return
	}

	offset := 0

	for i := range &high {
		high[i], offset = offset, offset+high[i]
	}

	for _, rank := range ranks {
		key := rank >> 24
		tmp[high[key]] = rank
		high[key]++
	}

	copy(ranks, tmp[:len(ranks)])
}

// Called only when more than 1 symbol (len(ranks) >= 2)
func (this *HuffmanEncoder) computeCodeLengths(sizes []byte, ranks []int) (int, error) {
	var frequencies [256]int
	freqs := frequencies[0:len(ranks)]
	sortHuffmanRanks(ranks)

	if ranks[0]>>8 == 0 {
		return 0, errors.New("Could not generate Huffman codes: invalid code length 0")
	}

	for i := range ranks {
		freqs[i] = ranks[i] >> 8
		ranks[i] &= 0xFF
	}

	// See [In-Place Calculation of Minimum-Redundancy Codes]
	// by Alistair Moffat & Jyrki Katajainen
	computeInPlaceSizesPhase1(freqs)
	maxCodeLen := computeInPlaceSizesPhase2(freqs)

	for i := range freqs {
		sizes[ranks[i]] = byte(freqs[i])
	}

	return maxCodeLen, nil
}

func computeInPlaceSizesPhase1(data []int) {
	n := len(data)

	for s, r, t := 0, 0, 0; t < n-1; t++ {
		sum := 0

		for i := 0; i < 2; i++ {
			if s >= n || (r < t && data[r] < data[s]) {
				sum += data[r]
				data[r] = t
				r++
				continue
			}

			sum += data[s]

			if s > t {
				data[s] = 0
			}

			s++
		}

		data[t] = sum
	}
}

// len(data) must be at least 2
func computeInPlaceSizesPhase2(data []int) int {
	if len(data) < 2 {
		return 0
	}

	levelTop := len(data) - 2 //root
	depth := 1
	i := len(data)
	totalNodesAtLevel := 2

	for i > 0 {
		k := levelTop

		for k > 0 && data[k-1] >= levelTop {
			k--
		}

		internalNodesAtLevel := levelTop - k
		leavesAtLevel := totalNodesAtLevel - internalNodesAtLevel

		for j := 0; j < leavesAtLevel; j++ {
			i--
			data[i] = depth
		}

		totalNodesAtLevel = internalNodesAtLevel << 1
		levelTop = k
		depth++
	}

	return depth - 1
}

// Write encodes the data provided into the bitstream. Return the number of byte
// written to the bitstream.  Dynamically compute the frequencies for every
// chunk of data in the block
func (this *HuffmanEncoder) Write(block []byte) (int, error) {
	if block == nil {
		return 0, errors.New("Huffman codec: Invalid null block parameter")
	}

	if len(block) == 0 {
		return 0, nil
	}

	if this.order == 1 {
		return this.writeOrder1(block)
	}

	end := len(block)
	startChunk := 0
	minBufLen := min(this.chunkSize+(this.chunkSize>>3), 2*len(block))
	minBufLen = max(minBufLen, 65536)

	if len(this.buffer) < minBufLen {
		this.buffer = make([]byte, minBufLen)
	}

	for startChunk < end {
		sizeChunk := min(this.chunkSize, end-startChunk)

		if sizeChunk < 32 {
			// Special case for small chunks
			this.bitstream.WriteArray(block[startChunk:], uint(8*sizeChunk))
		} else {
			var freqs [256]int
			internal.ComputeHistogram(block[startChunk:startChunk+sizeChunk], freqs[:], true, false)
			count, err := this.updateFrequencies(freqs[:])

			if err != nil {
				return startChunk, err
			}

			// Skip chunk if only one symbol
			if count > 1 {
				this.encodeChunk(block[startChunk:], sizeChunk)
			}
		}

		startChunk += sizeChunk
	}

	return len(block), nil
}

// writeOrder1 encodes four independent fragments with initial context zero.
func (this *HuffmanEncoder) writeOrder1(block []byte) (int, error) {
	if this.freqs == nil {
		this.freqs = make([]int, _HUF_ORDER1_CONTEXTS*256)
	}

	if this.codesOrder1 == nil {
		this.codesOrder1 = make([]uint16, _HUF_ORDER1_CONTEXTS*256)
	}

	for startChunk := 0; startChunk < len(block); {
		sizeChunk := min(this.chunkSize, len(block)-startChunk)
		src := block[startChunk : startChunk+sizeChunk]

		if sizeChunk < 32 {
			this.bitstream.WriteArray(src, uint(8*sizeChunk))
			startChunk += sizeChunk
			continue
		}

		clear(this.freqs)
		fragSize := sizeChunk / 4

		for j := 0; j < 4; j++ {
			internal.ComputeHistogram(src[j*fragSize:(j+1)*fragSize], this.freqs, false, false)
		}

		for ctx := 0; ctx < _HUF_ORDER1_CONTEXTS; ctx++ {
			base := ctx << 8
			freqs := this.freqs[base : base+256]
			hasSymbol := false

			for _, f := range freqs {
				if f != 0 {
					hasSymbol = true
					break
				}
			}

			if !hasSymbol {
				this.bitstream.WriteBits((_FULL_ALPHABET<<1)|_ALPHABET_0, 2)
				continue
			}

			if _, err := this.updateFrequencies(freqs); err != nil {
				return startChunk, err
			}

			copy(this.codesOrder1[base:base+256], this.codes[:])
		}

		// Give each fragment room for twelve bits per symbol and 64-bit stores.
		stride := ((fragSize*_HUF_MAX_SYMBOL_SIZE_V4 + 7) >> 3) + 8
		minBufSize := 4 * stride

		if len(this.buffer) < minBufSize {
			this.buffer = make([]byte, minBufSize)
		}

		var nbBits [4]uint32
		var states [4]uint64
		var pendingBits, prevs [4]int
		positions := [4]int{0, stride, 2 * stride, 3 * stride}
		fragSize4 := fragSize &^ 3

		for i := 0; i < fragSize4; i += 4 {
			for j := 0; j < 4; j++ {
				base := j*fragSize + i
				s0, s1, s2, s3 := int(src[base]), int(src[base+1]), int(src[base+2]), int(src[base+3])
				c0 := this.codesOrder1[(prevs[j]<<8)|s0]
				c1 := this.codesOrder1[(s0<<8)|s1]
				c2 := this.codesOrder1[(s1<<8)|s2]
				c3 := this.codesOrder1[(s2<<8)|s3]
				l0, l1, l2, l3 := c0>>12, c1>>12, c2>>12, c3>>12
				pack01 := (uint64(c0&0x0FFF) << l1) | uint64(c1&0x0FFF)
				pack23 := (uint64(c2&0x0FFF) << l3) | uint64(c3&0x0FFF)
				state := (states[j] << (l0 + l1)) | pack01
				state = (state << (l2 + l3)) | pack23
				bits := pendingBits[j] + int(l0+l1+l2+l3)
				pos := positions[j]
				binary.BigEndian.PutUint64(this.buffer[pos:pos+8], state<<(64-bits))
				positions[j] += bits >> 3
				pendingBits[j] = bits & 7
				states[j] = state
				prevs[j] = s3
			}
		}

		for j := 0; j < 4; j++ {
			prev, state, bits, pos := prevs[j], states[j], pendingBits[j], positions[j]
			fragStart := j * fragSize
			fragEnd := fragStart + fragSize
			end4 := fragStart + fragSize4

			for i := end4; i < fragEnd; i++ {
				code := this.codesOrder1[(prev<<8)|int(src[i])]
				codeLen := int(code >> 12)
				state = (state << uint(codeLen)) | uint64(code&0x0FFF)
				bits += codeLen
				prev = int(src[i])
			}

			nbBits[j] = uint32((pos-j*stride)*8 + bits)

			for bits >= 8 {
				bits -= 8
				this.buffer[pos] = byte(state >> uint(bits))
				pos++
			}

			if bits != 0 {
				this.buffer[pos] = byte(state << uint(8-bits))
			}
		}

		for j := 0; j < 4; j++ {
			WriteVarInt(this.bitstream, nbBits[j])
		}

		for j := 0; j < 4; j++ {
			this.bitstream.WriteArray(this.buffer[j*stride:], uint(nbBits[j]))
		}

		for i := 4 * fragSize; i < sizeChunk; i++ {
			this.bitstream.WriteBits(uint64(src[i]), 8)
		}

		startChunk += sizeChunk
	}

	return len(block), nil
}

func (this *HuffmanEncoder) encodeChunk(block []byte, count int) {
	nbBits := [4]uint32{0}
	szFrag := count / 4
	szFrag4 := szFrag & ^3
	szBuf := len(this.buffer) / 4

	// Encode chunk
	for j := 0; j < 4; j++ {
		src := block[j*szFrag:]
		buf := this.buffer[j*szBuf:]
		c := this.codes
		idx := 0
		state := uint64(0)
		bits := 0 // number of accumulated bits

		// Encode fragments sequentially
		for i := 0; i < szFrag4; i += 4 {
			var code uint16
			code = c[src[i]]
			codeLen0 := code >> 12
			state = (state << codeLen0) | uint64(code&0x0FFF)
			code = c[src[i+1]]
			codeLen1 := code >> 12
			state = (state << codeLen1) | uint64(code&0x0FFF)
			code = c[src[i+2]]
			codeLen2 := code >> 12
			state = (state << codeLen2) | uint64(code&0x0FFF)
			code = c[src[i+3]]
			codeLen3 := code >> 12
			state = (state << codeLen3) | uint64(code&0x0FFF)
			bits += int(codeLen0 + codeLen1 + codeLen2 + codeLen3)
			binary.BigEndian.PutUint64(buf[idx:idx+8], state<<uint(64-bits)) // bits cannot be 0
			idx += (bits >> 3)
			bits &= 7
		}

		// Fragment last bytes
		for i := szFrag4; i < szFrag; i++ {
			code := c[src[i]]
			codeLen := (code >> 12)
			state = (state << codeLen) | uint64(code&0x0FFF)
			bits += int(codeLen)
		}

		nbBits[j] = uint32((idx * 8) + bits)

		for bits >= 8 {
			bits -= 8
			buf[idx] = byte(state >> uint(bits))
			idx++
		}

		if bits > 0 {
			buf[idx] = byte(state << uint(8-bits))
			idx++
		}
	}

	// Write chunk size in bits
	WriteVarInt(this.bitstream, nbBits[0])
	WriteVarInt(this.bitstream, nbBits[1])
	WriteVarInt(this.bitstream, nbBits[2])
	WriteVarInt(this.bitstream, nbBits[3])

	// Write compressed data to the stream
	this.bitstream.WriteArray(this.buffer[0*szBuf:], uint(nbBits[0]))
	this.bitstream.WriteArray(this.buffer[1*szBuf:], uint(nbBits[1]))
	this.bitstream.WriteArray(this.buffer[2*szBuf:], uint(nbBits[2]))
	this.bitstream.WriteArray(this.buffer[3*szBuf:], uint(nbBits[3]))

	// Chunk last bytes
	count4 := 4 * szFrag

	for i := count4; i < count; i++ {
		this.bitstream.WriteBits(uint64(block[i]), 8)
	}
}

// Dispose this implementation does nothing
func (this *HuffmanEncoder) Dispose() {
}

// BitStream returns the underlying bitstream
func (this *HuffmanEncoder) BitStream() kanzi.OutputBitStream {
	return this.bitstream
}

// HuffmanDecoder Implementation of a static Huffman decoder.
// Uses tables to decode symbols
type HuffmanDecoder struct {
	bitstream     kanzi.InputBitStream
	codes         [256]uint16
	alphabet      [256]int
	sizes         [256]byte
	buffer        []byte
	table         []uint16 // decoding table: code -> size, symbol
	tablesOrder1  []uint16
	chunkSize     int
	order         int
	bsVersion     uint
	maxSymbolSize int
}

// NewHuffmanDecoder creates an instance of HuffmanDecoder.
// Since the number of args is variable, this function can be called like this:
// NewHuffmanDecoder(bs) or NewHuffmanDecoder(bs, 16384) (the second argument
// being the chunk size)
func NewHuffmanDecoder(bs kanzi.InputBitStream, args ...int) (*HuffmanDecoder, error) {
	return NewHuffmanDecoderWithCtxAndOrder(bs, nil, 0, args...)
}

// NewHuffmanDecoderWithOrder creates a Huffman decoder for the requested order.
// The optional chunk size is the order-0 base size and is multiplied by 32 for
// order 1.
func NewHuffmanDecoderWithOrder(bs kanzi.InputBitStream, order int, args ...int) (*HuffmanDecoder, error) {
	return NewHuffmanDecoderWithCtxAndOrder(bs, nil, order, args...)
}

func newHuffmanDecoder(bs kanzi.InputBitStream, ctx *map[string]any, order int, args ...int) (*HuffmanDecoder, error) {
	if bs == nil {
		return nil, errors.New("Huffman codec: Invalid null bitstream parameter")
	}

	if order != 0 && order != 1 {
		return nil, errors.New("Huffman codec: The order must be 0 or 1")
	}

	if len(args) > 1 {
		return nil, errors.New("Huffman codec: At most one chunk size can be provided")
	}

	chkSize := _HUF_MAX_CHUNK_SIZE

	if len(args) == 1 {
		chkSize = args[0]

		if chkSize < 1024 {
			return nil, errors.New("Huffman codec: The chunk size must be at least 1024")
		}

		if chkSize > _HUF_MAX_CHUNK_SIZE {
			return nil, fmt.Errorf("Huffman codec: The chunk size must be at most %d", _HUF_MAX_CHUNK_SIZE)
		}
	}

	bsVersion := uint(6)

	if ctx != nil {
		if val, containsKey := (*ctx)["bsVersion"]; containsKey {
			var ok bool
			bsVersion, ok = val.(uint)

			if ok == false {
				return nil, errors.New("Huffman codec: invalid bitstream version type")
			}
		}
	}

	this := &HuffmanDecoder{
		bitstream:     bs,
		bsVersion:     bsVersion,
		maxSymbolSize: _HUF_MAX_SYMBOL_SIZE_V4,
		table:         make([]uint16, 1<<_HUF_MAX_SYMBOL_SIZE_V4),
		chunkSize:     chkSize << (order * _HUF_ORDER1_CHUNK_SHIFT),
		order:         order,
		buffer:        make([]byte, 0),
	}

	// Default lengths & canonical codes
	for i := 0; i < 256; i++ {
		this.sizes[i] = 8
		this.codes[i] = uint16(i)
	}

	return this, nil
}

// NewHuffmanDecoderWithCtx creates an instance of HuffmanDecoder providing a
// context map.
func NewHuffmanDecoderWithCtx(bs kanzi.InputBitStream, ctx *map[string]any) (*HuffmanDecoder, error) {
	return newHuffmanDecoder(bs, ctx, 0)
}

// NewHuffmanDecoderWithCtxAndOrder creates a Huffman decoder with a context map
// and the requested order.
func NewHuffmanDecoderWithCtxAndOrder(bs kanzi.InputBitStream, ctx *map[string]any,
	order int, args ...int) (*HuffmanDecoder, error) {
	return newHuffmanDecoder(bs, ctx, order, args...)
}

// readLengths decodes the code lengths from the bitstream and generates
// the Huffman codes for decoding.
func (this *HuffmanDecoder) readLengths() (int, error) {
	count, err := DecodeAlphabet(this.bitstream, this.alphabet[:])

	if count == 0 || err != nil {
		return count, err
	}

	egdec, err := NewExpGolombDecoder(this.bitstream, true)

	if err != nil {
		return 0, err
	}

	curSize := int8(2)
	symbols := this.alphabet[0:count]

	// Decode lengths
	for _, s := range symbols {
		if s > 255 {
			return 0, fmt.Errorf("Invalid bitstream: incorrect Huffman symbol %d", s)
		}

		this.codes[s] = 0
		curSize += int8(egdec.DecodeByte())

		if curSize <= 0 || curSize > int8(this.maxSymbolSize) {
			return 0, fmt.Errorf("Invalid bitstream: incorrect size %d for Huffman symbol %d", curSize, s)
		}

		this.sizes[s] = byte(curSize)
	}

	if _, err := generateCanonicalCodes(this.sizes[:], this.codes[:], symbols, this.maxSymbolSize); err != nil {
		return count, err
	}

	egdec.Dispose()
	return count, nil
}

// max(CodeLen) must be <= _HUF_MAX_SYMBOL_SIZE
func (this *HuffmanDecoder) buildDecodingTable(count int) bool {
	prevEnd := 0

	for _, s := range this.alphabet[:count] {
		length := int(this.sizes[s])
		width := 1 << (this.maxSymbolSize - length)
		idx := int(this.codes[s]) * width
		end := idx + width

		if idx < prevEnd || end > len(this.table) {
			return false
		}

		// Unused prefixes must consume a nonzero number of bits.
		gap := this.table[prevEnd:idx]

		for i := range gap {
			gap[i] = 7
		}

		val := (uint16(s) << 8) | uint16(length)
		entries := this.table[idx:end]

		for i := range entries {
			entries[i] = val
		}

		prevEnd = end
	}

	tail := this.table[prevEnd:]

	for i := range tail {
		tail[i] = 7
	}

	return true
}

// Read decodes data from the bitstream and return it in the provided buffer.
// Return the number of bytes read from the bitstream
func (this *HuffmanDecoder) Read(block []byte) (int, error) {
	if block == nil {
		return 0, errors.New("Huffman codec: Invalid null block parameter")
	}

	if len(block) == 0 {
		return 0, nil
	}

	if this.order == 1 {
		return this.decodeOrder1(block)
	}

	if this.bsVersion < 6 {
		return this.decodeV5(block)
	}

	return this.decodeV6(block)
}

func (this *HuffmanDecoder) decodeV5(block []byte) (int, error) {
	end := len(block)
	startChunk := 0

	for startChunk < end {
		sizeChunk := min(this.chunkSize, end-startChunk)

		// For each chunk, read code lengths, rebuild codes, rebuild decoding table
		alphabetSize, err := this.readLengths()

		if alphabetSize == 0 || err != nil {
			return startChunk, err
		}

		if alphabetSize == 1 {
			val := byte(this.alphabet[0])
			b := block[startChunk : startChunk+sizeChunk]

			// Shortcut for chunks with only one symbol
			for i := range b {
				b[i] = val
			}
		} else {
			if this.buildDecodingTable(alphabetSize) == false {
				return 0, errors.New("Invalid bitstream: incorrect symbol size")
			}

			_, err = this.decodeChunkV5(block[startChunk:], sizeChunk)

			if err != nil {
				return startChunk, err
			}
		}

		startChunk += sizeChunk
	}

	return len(block), nil
}

func (this *HuffmanDecoder) decodeV6(block []byte) (int, error) {
	end := len(block)
	startChunk := 0

	for startChunk < end {
		sizeChunk := min(this.chunkSize, end-startChunk)

		if sizeChunk < 32 {
			// Special case for small chunks
			this.bitstream.ReadArray(block[startChunk:], uint(8*sizeChunk))
		} else {
			// For each chunk, read code lengths, rebuild codes, rebuild decoding table
			alphabetSize, err := this.readLengths()

			if alphabetSize == 0 || err != nil {
				return startChunk, err
			}

			if alphabetSize == 1 {
				val := byte(this.alphabet[0])
				b := block[startChunk : startChunk+sizeChunk]

				// Shortcut for chunks with only one symbol
				for i := range b {
					b[i] = val
				}

			} else {
				if this.buildDecodingTable(alphabetSize) == false {
					return startChunk, errors.New("Invalid bitstream: incorrect symbol size")
				}

				_, err = this.decodeChunkV6(block[startChunk:], sizeChunk)

				if err != nil {
					return startChunk, err
				}
			}
		}

		startChunk += sizeChunk
	}

	return len(block), nil
}

func (this *HuffmanDecoder) decodeOrder1(block []byte) (int, error) {
	if this.tablesOrder1 == nil {
		this.tablesOrder1 = make([]uint16, _HUF_ORDER1_CONTEXTS*(1<<_HUF_MAX_SYMBOL_SIZE_V4))
	}

	for startChunk := 0; startChunk < len(block); {
		sizeChunk := min(this.chunkSize, len(block)-startChunk)
		dst := block[startChunk : startChunk+sizeChunk]

		if sizeChunk < 32 {
			this.bitstream.ReadArray(dst, uint(8*sizeChunk))
			startChunk += sizeChunk
			continue
		}

		for ctx := 0; ctx < _HUF_ORDER1_CONTEXTS; ctx++ {
			count, err := this.readLengths()

			if err != nil {
				return startChunk, err
			}

			table := this.tablesOrder1[ctx<<_HUF_MAX_SYMBOL_SIZE_V4 : (ctx+1)<<_HUF_MAX_SYMBOL_SIZE_V4]

			if count == 0 {
				if table[0] != 0 {
					clear(table)
				}

				continue
			}

			prevEnd := 0

			for i := 0; i < count; i++ {
				sym := this.alphabet[i]
				length := int(this.sizes[sym])
				width := 1 << (_HUF_MAX_SYMBOL_SIZE_V4 - length)
				begin := int(this.codes[sym]) * width
				end := begin + width

				if begin < prevEnd || end > len(table) {
					return startChunk, errors.New("Invalid bitstream: incorrect Huffman code")
				}

				clear(table[prevEnd:begin])
				val := uint16((sym << 8) | length)
				entries := table[begin:end]

				for k := range entries {
					entries[k] = val
				}

				prevEnd = end
			}

			clear(table[prevEnd:])
		}

		fragSize := sizeChunk / 4
		var nbBits [4]uint32

		for j := 0; j < 4; j++ {
			nbBits[j] = ReadVarInt(this.bitstream)

			if nbBits[j] < uint32(fragSize) || uint64(nbBits[j]) > uint64(fragSize)*_HUF_MAX_SYMBOL_SIZE_V4 {
				return startChunk, errors.New("Invalid bitstream: incorrect Huffman stream size")
			}
		}

		stride := ((fragSize*_HUF_MAX_SYMBOL_SIZE_V4 + 7) >> 3) + _HUF_FRAGMENT_GUARD_BYTES

		if len(this.buffer) < 4*stride {
			this.buffer = make([]byte, 4*stride)
		}

		for j, bits := range nbBits {
			this.readFragment(j*stride, bits)
		}

		buf0 := this.buffer[0:stride]
		dst0 := dst[0:fragSize]
		buf1 := this.buffer[stride : 2*stride]
		dst1 := dst[fragSize : 2*fragSize]
		buf2 := this.buffer[2*stride : 3*stride]
		dst2 := dst[2*fragSize : 3*fragSize]
		buf3 := this.buffer[3*stride : 4*stride]
		dst3 := dst[3*fragSize : 4*fragSize]
		table := this.tablesOrder1
		bitPos0, bitPos1, bitPos2, bitPos3 := 0, 0, 0, 0
		prev0, prev1, prev2, prev3 := 0, 0, 0, 0
		invalid := 0
		n := 0

		// Load an MSB-aligned window per fragment. At least 57 bits fit in each window.
		for n <= fragSize-4 {
			state0 := binary.BigEndian.Uint64(buf0[bitPos0>>3:]) << (bitPos0 & 7)
			state1 := binary.BigEndian.Uint64(buf1[bitPos1>>3:]) << (bitPos1 & 7)
			state2 := binary.BigEndian.Uint64(buf2[bitPos2>>3:]) << (bitPos2 & 7)
			state3 := binary.BigEndian.Uint64(buf3[bitPos3>>3:]) << (bitPos3 & 7)

			v00 := table[(prev0<<_HUF_MAX_SYMBOL_SIZE_V4)|int(state0>>(64-_HUF_MAX_SYMBOL_SIZE_V4))]
			v10 := table[(prev1<<_HUF_MAX_SYMBOL_SIZE_V4)|int(state1>>(64-_HUF_MAX_SYMBOL_SIZE_V4))]
			v20 := table[(prev2<<_HUF_MAX_SYMBOL_SIZE_V4)|int(state2>>(64-_HUF_MAX_SYMBOL_SIZE_V4))]
			v30 := table[(prev3<<_HUF_MAX_SYMBOL_SIZE_V4)|int(state3>>(64-_HUF_MAX_SYMBOL_SIZE_V4))]
			len00 := int(uint8(v00))
			len10 := int(uint8(v10))
			len20 := int(uint8(v20))
			len30 := int(uint8(v30))
			invalid |= (len00 - 1) | (len10 - 1) | (len20 - 1) | (len30 - 1)
			state0 <<= len00
			state1 <<= len10
			state2 <<= len20
			state3 <<= len30
			prev0 = int(v00 >> 8)
			dst0[n+0] = byte(prev0)
			prev1 = int(v10 >> 8)
			dst1[n+0] = byte(prev1)
			prev2 = int(v20 >> 8)
			dst2[n+0] = byte(prev2)
			prev3 = int(v30 >> 8)
			dst3[n+0] = byte(prev3)

			v01 := table[(prev0<<_HUF_MAX_SYMBOL_SIZE_V4)|int(state0>>(64-_HUF_MAX_SYMBOL_SIZE_V4))]
			v11 := table[(prev1<<_HUF_MAX_SYMBOL_SIZE_V4)|int(state1>>(64-_HUF_MAX_SYMBOL_SIZE_V4))]
			v21 := table[(prev2<<_HUF_MAX_SYMBOL_SIZE_V4)|int(state2>>(64-_HUF_MAX_SYMBOL_SIZE_V4))]
			v31 := table[(prev3<<_HUF_MAX_SYMBOL_SIZE_V4)|int(state3>>(64-_HUF_MAX_SYMBOL_SIZE_V4))]
			len01 := int(uint8(v01))
			len11 := int(uint8(v11))
			len21 := int(uint8(v21))
			len31 := int(uint8(v31))
			invalid |= (len01 - 1) | (len11 - 1) | (len21 - 1) | (len31 - 1)
			state0 <<= len01
			state1 <<= len11
			state2 <<= len21
			state3 <<= len31
			prev0 = int(v01 >> 8)
			dst0[n+1] = byte(prev0)
			prev1 = int(v11 >> 8)
			dst1[n+1] = byte(prev1)
			prev2 = int(v21 >> 8)
			dst2[n+1] = byte(prev2)
			prev3 = int(v31 >> 8)
			dst3[n+1] = byte(prev3)

			v02 := table[(prev0<<_HUF_MAX_SYMBOL_SIZE_V4)|int(state0>>(64-_HUF_MAX_SYMBOL_SIZE_V4))]
			v12 := table[(prev1<<_HUF_MAX_SYMBOL_SIZE_V4)|int(state1>>(64-_HUF_MAX_SYMBOL_SIZE_V4))]
			v22 := table[(prev2<<_HUF_MAX_SYMBOL_SIZE_V4)|int(state2>>(64-_HUF_MAX_SYMBOL_SIZE_V4))]
			v32 := table[(prev3<<_HUF_MAX_SYMBOL_SIZE_V4)|int(state3>>(64-_HUF_MAX_SYMBOL_SIZE_V4))]
			len02 := int(uint8(v02))
			len12 := int(uint8(v12))
			len22 := int(uint8(v22))
			len32 := int(uint8(v32))
			invalid |= (len02 - 1) | (len12 - 1) | (len22 - 1) | (len32 - 1)
			state0 <<= len02
			state1 <<= len12
			state2 <<= len22
			state3 <<= len32
			prev0 = int(v02 >> 8)
			dst0[n+2] = byte(prev0)
			prev1 = int(v12 >> 8)
			dst1[n+2] = byte(prev1)
			prev2 = int(v22 >> 8)
			dst2[n+2] = byte(prev2)
			prev3 = int(v32 >> 8)
			dst3[n+2] = byte(prev3)

			v03 := table[(prev0<<_HUF_MAX_SYMBOL_SIZE_V4)|int(state0>>(64-_HUF_MAX_SYMBOL_SIZE_V4))]
			v13 := table[(prev1<<_HUF_MAX_SYMBOL_SIZE_V4)|int(state1>>(64-_HUF_MAX_SYMBOL_SIZE_V4))]
			v23 := table[(prev2<<_HUF_MAX_SYMBOL_SIZE_V4)|int(state2>>(64-_HUF_MAX_SYMBOL_SIZE_V4))]
			v33 := table[(prev3<<_HUF_MAX_SYMBOL_SIZE_V4)|int(state3>>(64-_HUF_MAX_SYMBOL_SIZE_V4))]
			len03 := int(uint8(v03))
			len13 := int(uint8(v13))
			len23 := int(uint8(v23))
			len33 := int(uint8(v33))
			invalid |= (len03 - 1) | (len13 - 1) | (len23 - 1) | (len33 - 1)
			prev0 = int(v03 >> 8)
			dst0[n+3] = byte(prev0)
			prev1 = int(v13 >> 8)
			dst1[n+3] = byte(prev1)
			prev2 = int(v23 >> 8)
			dst2[n+3] = byte(prev2)
			prev3 = int(v33 >> 8)
			dst3[n+3] = byte(prev3)

			bitPos0 += len00 + len01 + len02 + len03
			bitPos1 += len10 + len11 + len12 + len13
			bitPos2 += len20 + len21 + len22 + len23
			bitPos3 += len30 + len31 + len32 + len33
			n += 4
		}

		if invalid < 0 {
			return startChunk, errors.New("Invalid bitstream: invalid Huffman context")
		}

		if n < fragSize {
			state0 := binary.BigEndian.Uint64(buf0[bitPos0>>3:]) << (bitPos0 & 7)
			state1 := binary.BigEndian.Uint64(buf1[bitPos1>>3:]) << (bitPos1 & 7)
			state2 := binary.BigEndian.Uint64(buf2[bitPos2>>3:]) << (bitPos2 & 7)
			state3 := binary.BigEndian.Uint64(buf3[bitPos3>>3:]) << (bitPos3 & 7)

			for n < fragSize {
				v0 := table[(prev0<<_HUF_MAX_SYMBOL_SIZE_V4)|int(state0>>(64-_HUF_MAX_SYMBOL_SIZE_V4))]
				len0 := int(uint8(v0))
				v1 := table[(prev1<<_HUF_MAX_SYMBOL_SIZE_V4)|int(state1>>(64-_HUF_MAX_SYMBOL_SIZE_V4))]
				len1 := int(uint8(v1))
				v2 := table[(prev2<<_HUF_MAX_SYMBOL_SIZE_V4)|int(state2>>(64-_HUF_MAX_SYMBOL_SIZE_V4))]
				len2 := int(uint8(v2))
				v3 := table[(prev3<<_HUF_MAX_SYMBOL_SIZE_V4)|int(state3>>(64-_HUF_MAX_SYMBOL_SIZE_V4))]
				len3 := int(uint8(v3))

				if len0 == 0 || len1 == 0 || len2 == 0 || len3 == 0 {
					return startChunk, errors.New("Invalid bitstream: invalid Huffman context")
				}

				state0 <<= len0
				bitPos0 += len0
				prev0 = int(v0 >> 8)
				dst0[n] = byte(prev0)
				state1 <<= len1
				bitPos1 += len1
				prev1 = int(v1 >> 8)
				dst1[n] = byte(prev1)
				state2 <<= len2
				bitPos2 += len2
				prev2 = int(v2 >> 8)
				dst2[n] = byte(prev2)
				state3 <<= len3
				bitPos3 += len3
				prev3 = int(v3 >> 8)
				dst3[n] = byte(prev3)
				n++
			}
		}

		if bitPos0 != int(nbBits[0]) || bitPos1 != int(nbBits[1]) ||
			bitPos2 != int(nbBits[2]) || bitPos3 != int(nbBits[3]) {
			return startChunk, errors.New("Invalid bitstream: incorrect Huffman stream size")
		}

		for i := 4 * fragSize; i < sizeChunk; i++ {
			dst[i] = byte(this.bitstream.ReadBits(8))
		}

		startChunk += sizeChunk
	}

	return len(block), nil
}

func (this *HuffmanDecoder) decodeChunkV6(block []byte, count int) (int, error) {
	// Read fragment sizes
	szBits0 := ReadVarInt(this.bitstream)
	szBits1 := ReadVarInt(this.bitstream)
	szBits2 := ReadVarInt(this.bitstream)
	szBits3 := ReadVarInt(this.bitstream)

	szFrag := count / 4
	minBits := uint32(szFrag)
	maxBits := uint32(szFrag * _HUF_MAX_SYMBOL_SIZE_V4)

	if szBits0 < minBits || szBits1 < minBits || szBits2 < minBits || szBits3 < minBits ||
		szBits0 > maxBits || szBits1 > maxBits || szBits2 > maxBits || szBits3 > maxBits {
		return 0, errors.New("Invalid bitstream: incorrect stream size")
	}

	stride := (int(maxBits+7) >> 3) + _HUF_FRAGMENT_GUARD_BYTES

	if len(this.buffer) < 4*stride {
		this.buffer = make([]byte, 4*stride)
	}

	this.readFragment(0, szBits0)
	this.readFragment(stride, szBits1)
	this.readFragment(2*stride, szBits2)
	this.readFragment(3*stride, szBits3)

	buf0 := this.buffer[0:stride]
	dst0 := block[0:szFrag]
	buf1 := this.buffer[stride : 2*stride]
	dst1 := block[szFrag : 2*szFrag]
	buf2 := this.buffer[2*stride : 3*stride]
	dst2 := block[2*szFrag : 3*szFrag]
	buf3 := this.buffer[3*stride : 4*stride]
	dst3 := block[3*szFrag : 4*szFrag]
	table := this.table
	bitPos0, bitPos1, bitPos2, bitPos3 := 0, 0, 0, 0
	n := 0

	// Load an MSB-aligned window per fragment. At least 57 bits fit in each window.
	for n <= szFrag-4 {
		state0 := binary.BigEndian.Uint64(buf0[bitPos0>>3:]) << (bitPos0 & 7)
		state1 := binary.BigEndian.Uint64(buf1[bitPos1>>3:]) << (bitPos1 & 7)
		state2 := binary.BigEndian.Uint64(buf2[bitPos2>>3:]) << (bitPos2 & 7)
		state3 := binary.BigEndian.Uint64(buf3[bitPos3>>3:]) << (bitPos3 & 7)

		v00 := table[state0>>(64-_HUF_MAX_SYMBOL_SIZE_V4)]
		v10 := table[state1>>(64-_HUF_MAX_SYMBOL_SIZE_V4)]
		v20 := table[state2>>(64-_HUF_MAX_SYMBOL_SIZE_V4)]
		v30 := table[state3>>(64-_HUF_MAX_SYMBOL_SIZE_V4)]
		state0 <<= uint8(v00)
		state1 <<= uint8(v10)
		state2 <<= uint8(v20)
		state3 <<= uint8(v30)

		v01 := table[state0>>(64-_HUF_MAX_SYMBOL_SIZE_V4)]
		v11 := table[state1>>(64-_HUF_MAX_SYMBOL_SIZE_V4)]
		v21 := table[state2>>(64-_HUF_MAX_SYMBOL_SIZE_V4)]
		v31 := table[state3>>(64-_HUF_MAX_SYMBOL_SIZE_V4)]
		state0 <<= uint8(v01)
		state1 <<= uint8(v11)
		state2 <<= uint8(v21)
		state3 <<= uint8(v31)

		v02 := table[state0>>(64-_HUF_MAX_SYMBOL_SIZE_V4)]
		v12 := table[state1>>(64-_HUF_MAX_SYMBOL_SIZE_V4)]
		v22 := table[state2>>(64-_HUF_MAX_SYMBOL_SIZE_V4)]
		v32 := table[state3>>(64-_HUF_MAX_SYMBOL_SIZE_V4)]
		state0 <<= uint8(v02)
		state1 <<= uint8(v12)
		state2 <<= uint8(v22)
		state3 <<= uint8(v32)

		v03 := table[state0>>(64-_HUF_MAX_SYMBOL_SIZE_V4)]
		v13 := table[state1>>(64-_HUF_MAX_SYMBOL_SIZE_V4)]
		v23 := table[state2>>(64-_HUF_MAX_SYMBOL_SIZE_V4)]
		v33 := table[state3>>(64-_HUF_MAX_SYMBOL_SIZE_V4)]

		binary.LittleEndian.PutUint32(dst0[n:n+4], uint32(v00>>8)|
			(uint32(v01>>8)<<8)|(uint32(v02>>8)<<16)|(uint32(v03>>8)<<24))
		bitPos0 += int(uint8(v00 + v01 + v02 + v03))
		binary.LittleEndian.PutUint32(dst1[n:n+4], uint32(v10>>8)|
			(uint32(v11>>8)<<8)|(uint32(v12>>8)<<16)|(uint32(v13>>8)<<24))
		bitPos1 += int(uint8(v10 + v11 + v12 + v13))
		binary.LittleEndian.PutUint32(dst2[n:n+4], uint32(v20>>8)|
			(uint32(v21>>8)<<8)|(uint32(v22>>8)<<16)|(uint32(v23>>8)<<24))
		bitPos2 += int(uint8(v20 + v21 + v22 + v23))
		binary.LittleEndian.PutUint32(dst3[n:n+4], uint32(v30>>8)|
			(uint32(v31>>8)<<8)|(uint32(v32>>8)<<16)|(uint32(v33>>8)<<24))
		bitPos3 += int(uint8(v30 + v31 + v32 + v33))
		n += 4
	}

	if n < szFrag {
		state0 := binary.BigEndian.Uint64(buf0[bitPos0>>3:]) << (bitPos0 & 7)
		state1 := binary.BigEndian.Uint64(buf1[bitPos1>>3:]) << (bitPos1 & 7)
		state2 := binary.BigEndian.Uint64(buf2[bitPos2>>3:]) << (bitPos2 & 7)
		state3 := binary.BigEndian.Uint64(buf3[bitPos3>>3:]) << (bitPos3 & 7)

		for n < szFrag {
			v0 := table[state0>>(64-_HUF_MAX_SYMBOL_SIZE_V4)]
			len0 := int(uint8(v0))
			v1 := table[state1>>(64-_HUF_MAX_SYMBOL_SIZE_V4)]
			len1 := int(uint8(v1))
			v2 := table[state2>>(64-_HUF_MAX_SYMBOL_SIZE_V4)]
			len2 := int(uint8(v2))
			v3 := table[state3>>(64-_HUF_MAX_SYMBOL_SIZE_V4)]
			len3 := int(uint8(v3))

			state0 <<= len0
			bitPos0 += len0
			dst0[n] = byte(v0 >> 8)
			state1 <<= len1
			bitPos1 += len1
			dst1[n] = byte(v1 >> 8)
			state2 <<= len2
			bitPos2 += len2
			dst2[n] = byte(v2 >> 8)
			state3 <<= len3
			bitPos3 += len3
			dst3[n] = byte(v3 >> 8)
			n++
		}
	}

	// Process any remaining bytes at the end of the whole chunk
	count4 := 4 * szFrag

	for i := count4; i < count; i++ {
		block[i] = byte(this.bitstream.ReadBits(8))
	}

	if bitPos0 != int(szBits0) || bitPos1 != int(szBits1) ||
		bitPos2 != int(szBits2) || bitPos3 != int(szBits3) {
		return 0, errors.New("Invalid bitstream: incorrect Huffman stream size")
	}

	return count, nil
}

func (this *HuffmanDecoder) readFragment(base int, bits uint32) {
	end := base + int((bits+7)>>3)
	this.bitstream.ReadArray(this.buffer[base:end], uint(bits))
	clear(this.buffer[end : end+_HUF_FRAGMENT_GUARD_BYTES])
}

func (this *HuffmanDecoder) decodeChunkV5(block []byte, count int) (int, error) {
	// Read number of streams. Only 1 stream supported
	if this.bitstream.ReadBits(2) != 0 {
		return 0, errors.New("Invalid Huffman data: only one stream supported in this version")
	}

	// Read chunk size
	szBits := ReadVarInt(this.bitstream)

	// A non-empty chunk with multiple symbols cannot have an empty
	// encoded payload. Reject malformed input instead of reporting a
	// successful decode while leaving the destination untouched.
	if szBits == 0 {
		return 0, errors.New("Invalid bitstream: empty Huffman payload")
	}

	// Read compressed data from the bitstream
	if szBits != 0 {
		sz := int(szBits+7) >> 3
		minLenBuf := max(sz+(sz>>3), 1024)

		if len(this.buffer) < int(minLenBuf) {
			this.buffer = make([]byte, minLenBuf)
		}

		this.bitstream.ReadArray(this.buffer, uint(szBits))
		state := uint64(0)
		bits := uint8(0)
		idx := 0
		n := 0

		for idx < sz-8 {
			shift := (56 - bits) & ^uint8(0x07)
			state = (state << shift) | (binary.BigEndian.Uint64(this.buffer[idx:idx+8]) >> (64 - shift))
			idx += int(shift >> 3)
			bs := bits + shift - _HUF_MAX_SYMBOL_SIZE_V4
			val0 := this.table[(state>>bs)&_HUF_DECODING_MASK_V4]
			bs -= uint8(val0)
			val1 := this.table[(state>>bs)&_HUF_DECODING_MASK_V4]
			bs -= uint8(val1)
			val2 := this.table[(state>>bs)&_HUF_DECODING_MASK_V4]
			bs -= uint8(val2)
			val3 := this.table[(state>>bs)&_HUF_DECODING_MASK_V4]
			bs -= uint8(val3)
			bits = bs + _HUF_MAX_SYMBOL_SIZE_V4
			block[n+0] = byte(val0 >> 8)
			block[n+1] = byte(val1 >> 8)
			block[n+2] = byte(val2 >> 8)
			block[n+3] = byte(val3 >> 8)
			n += 4
		}

		// Last bytes
		for n < count {
			for (bits < _HUF_MAX_SYMBOL_SIZE_V4) && (idx < sz) {
				state = (state << 8) | uint64(this.buffer[idx]&0xFF)
				idx++

				// 'bits' may overshoot when idx == sz due to padding state bits
				// It is necessary to compute proper table indexes
				// and has no consequences (except bits != 0 at the end of chunk)
				bits += 8
			}

			// Sanity check
			if bits > 64 {
				return n, errors.New("Invalid bitstream: incorrect symbol size")
			}

			var val uint16

			if bits >= _HUF_MAX_SYMBOL_SIZE_V4 {
				val = this.table[(state>>(bits-_HUF_MAX_SYMBOL_SIZE_V4))&_HUF_DECODING_MASK_V4]
			} else {
				val = this.table[(state<<(_HUF_MAX_SYMBOL_SIZE_V4-bits))&_HUF_DECODING_MASK_V4]
			}

			bits -= uint8(val)
			block[n] = byte(val >> 8)
			n++
		}

		if ((idx << 3) - int(bits)) != int(szBits) {
			return 0, errors.New("Invalid bitstream: incorrect Huffman stream size")
		}
	}

	return count, nil
}

// BitStream returns the underlying bitstream
func (this *HuffmanDecoder) BitStream() kanzi.InputBitStream {
	return this.bitstream
}

// Dispose this implementation does nothing
func (this *HuffmanDecoder) Dispose() {
}
