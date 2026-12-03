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
	"math/bits"

	kanzi "github.com/flanglet/kanzi-go/v2"
	internal "github.com/flanglet/kanzi-go/v2/internal"
)

// Implementation of an Asymmetric Numeral System codec.
// See "Asymmetric Numeral System" by Jarek Duda at http://arxiv.org/abs/0902.0271
// Some code has been ported from https://github.com/rygorous/ryg_rans
// For an alternate C implementation example, see https://github.com/Cyan4973/FiniteStateEntropy

const (
	_ANS_TOP                   = 1 << 15 // max possible for ANS_TOP=1<23
	_DEFAULT_ANS0_CHUNK_SIZE   = 16384
	_ANS_MIN_CHUNK_SIZE        = 1024
	_ANS_MAX_CHUNK_SIZE        = 1 << 27 // 8*MAX_CHUNK_SIZE must not overflow
	_DEFAULT_ANS_LOG_RANGE     = uint(12)
	_ANS_DECODE_CHECK_INTERVAL = 128
	_ANS_PACKED_MIN_CHUNK_SIZE = 1 << 20
	_ANS_PAYLOAD_GUARD         = 2*_ANS_DECODE_CHECK_INTERVAL + 2
)

// ANSRangeEncoder Asymmetric Numeral System Encoder
type ANSRangeEncoder struct {
	bitstream kanzi.OutputBitStream
	freqs     []int
	symbols   []encSymbol
	buffer    []byte
	chunkSize int
	order     uint
	logRange  uint
}

// NewANSRangeEncoder creates an instance of ANS encoder.
// The chunk size indicates how many bytes are encoded (per block) before
// resetting the frequency stats. 0 means that frequencies calculated at the
// beginning of the block apply to the whole block
// Since the number of args is variable, this function can be called like this:
// NewANSRangeEncoder(bs) or NewANSRangeEncoder(bs, 0, 16384, 12)
// Arguments are order, chunk size and log range.
// chunkSize = 0 means 'use input buffer length' during decoding
func NewANSRangeEncoder(bs kanzi.OutputBitStream, args ...uint) (*ANSRangeEncoder, error) {
	if bs == nil {
		return nil, errors.New("ANS codec: Invalid null bitstream parameter")
	}

	if len(args) > 3 {
		return nil, errors.New("ANS codec: At most order, chunk size and log range can be provided")
	}

	chkSize := _DEFAULT_ANS0_CHUNK_SIZE
	logRange := _DEFAULT_ANS_LOG_RANGE
	order := uint(0)

	if len(args) > 0 {
		order = args[0]

		if order != 0 && order != 1 {
			return nil, errors.New("ANS codec: The order must be 0 or 1")
		}

		if len(args) > 1 {
			chkSize = int(args[1])

			if chkSize < _ANS_MIN_CHUNK_SIZE {
				return nil, fmt.Errorf("ANS codec: The chunk size must be at least %d", _ANS_MIN_CHUNK_SIZE)
			}

			if chkSize > _ANS_MAX_CHUNK_SIZE {
				return nil, fmt.Errorf("ANS codec: The chunk size must be at most %d", _ANS_MAX_CHUNK_SIZE)
			}
		}

		if len(args) > 2 {
			logRange = args[2]

			if logRange < 8 || logRange > 15 {
				return nil, fmt.Errorf("ANS codec: Invalid range: %d (must be in [8..15])", logRange)
			}
		}

		if order == 1 {
			chkSize = int(min(uint64(chkSize)<<8, uint64(_ANS_MAX_CHUNK_SIZE)))
		}
	}

	this := &ANSRangeEncoder{}
	this.bitstream = bs
	this.order = order
	dim := int(255*order + 1)
	this.freqs = make([]int, dim*257) // freqs[x][256] = total(freqs[x][0..255])
	this.symbols = make([]encSymbol, dim*256)
	this.buffer = make([]byte, 0)
	this.logRange = max(logRange-order, 8)
	this.chunkSize = int(chkSize)
	return this, nil
}

// NewANSRangeEncoderWithCtx creates a new instance of ANSRangeEncoder providing a
// context map.
func NewANSRangeEncoderWithCtx(bs kanzi.OutputBitStream, ctx *map[string]any, args ...uint) (*ANSRangeEncoder, error) {
	if bs == nil {
		return nil, errors.New("ANS codec: Invalid null bitstream parameter")
	}

	chkSize := _DEFAULT_ANS0_CHUNK_SIZE
	logRange := _DEFAULT_ANS_LOG_RANGE
	order := uint(0)

	if len(args) > 0 {
		order = args[0]

		if order != 0 && order != 1 {
			return nil, errors.New("ANS codec: The order must be 0 or 1")
		}

		if len(args) > 1 {
			chkSize = int(args[1])

			if chkSize < _ANS_MIN_CHUNK_SIZE {
				return nil, fmt.Errorf("ANS codec: The chunk size must be at least %d", _ANS_MIN_CHUNK_SIZE)
			}

			if chkSize > _ANS_MAX_CHUNK_SIZE {
				return nil, fmt.Errorf("ANS codec: The chunk size must be at most %d", _ANS_MAX_CHUNK_SIZE)
			}
		}

		if len(args) > 2 {
			logRange = args[2]

			if logRange < 8 || logRange > 15 {
				return nil, fmt.Errorf("ANS codec: Invalid range: %d (must be in [8..15])", logRange)
			}
		}

		if order == 1 {
			chkSize = int(min(uint64(chkSize)<<8, uint64(_ANS_MAX_CHUNK_SIZE)))
		}
	}

	this := &ANSRangeEncoder{}
	this.bitstream = bs
	this.order = order
	dim := int(255*order + 1)
	this.freqs = make([]int, dim*257) // freqs[x][256] = total(freqs[x][0..255])
	this.symbols = make([]encSymbol, dim*256)
	this.buffer = make([]byte, 0)
	this.logRange = max(logRange-order, 8)
	this.chunkSize = int(chkSize)
	return this, nil
}

// Compute cumulated frequencies and encode header
func (this *ANSRangeEncoder) updateFrequencies(frequencies []int, lr uint) (int, error) {
	res := 0
	endk := int(255*this.order + 1)
	this.bitstream.WriteBits(uint64(lr-8), 3) // logRange
	var alphabet [256]int
	var err error

	for k := 0; k < endk; k++ {
		f := frequencies[257*k : 257*(k+1)]
		symb := this.symbols[k<<8 : (k+1)<<8]
		var alphabetSize int

		if f[256] > 0 {
			alphabetSize, err = NormalizeFrequencies(f[:256], alphabet[:], f[256], 1<<lr)

			if err != nil {
				break
			}

			sum := 0

			for _, s := range alphabet[:alphabetSize] {
				symb[s].reset(sum, f[s], lr)
				sum += f[s]
			}
		}

		if this.order == 1 && alphabetSize == 0 {
			// The empty alphabet marker implicitly models the singleton {0}.
			symb[0].reset(0, 1<<lr, lr)
		}

		if err = this.encodeHeader(alphabet[0:alphabetSize], f, lr); err != nil {
			break
		}

		res += alphabetSize
	}

	return res, err
}

// Encodes alphabet and frequencies into the bitstream
func (this *ANSRangeEncoder) encodeHeader(alphabet []int, frequencies []int, lr uint) error {
	if _, err := EncodeAlphabet(this.bitstream, alphabet); err != nil {
		return err
	}

	alphabetSize := len(alphabet)

	if alphabetSize <= 1 {
		return nil
	}

	chkSize := 8

	if alphabetSize < 64 {
		chkSize = 6
	}

	llr := uint(3)

	for 1<<llr <= lr {
		llr++
	}

	// Encode all frequencies (but the first one) by chunks
	for i := 1; i < alphabetSize; i += chkSize {
		max := frequencies[alphabet[i]] - 1
		logMax := uint(0)
		endj := min(i+chkSize, alphabetSize)

		// Search for max frequency log size in next chunk
		for j := i + 1; j < endj; j++ {
			if frequencies[alphabet[j]]-1 > max {
				max = frequencies[alphabet[j]] - 1
			}
		}

		for 1<<logMax <= max {
			logMax++
		}

		this.bitstream.WriteBits(uint64(logMax), llr)

		if logMax == 0 {
			// all frequencies equal one in this chunk
			continue
		}

		// Write frequencies
		for j := i; j < endj; j++ {
			this.bitstream.WriteBits(uint64(frequencies[alphabet[j]]-1), logMax)
		}
	}

	return nil
}

// Write  Dynamically compute the frequencies for every chunk of data in the block
// and encode each chunk of the block sequentially
func (this *ANSRangeEncoder) Write(block []byte) (int, error) {
	if block == nil {
		return 0, errors.New("Invalid null block parameter")
	}

	if len(block) <= 32 {
		this.bitstream.WriteArray(block, uint(8*len(block)))
		return len(block), nil
	}

	size := min(this.chunkSize, len(block))
	extra := max(size>>3, min(size, 1<<16))
	bufSize := size + extra

	// Add some padding
	if len(this.buffer) < bufSize {
		this.buffer = make([]byte, bufSize)
	}

	end := len(block)
	startChunk := 0

	for startChunk < end {
		endChunk := min(startChunk+this.chunkSize, end)
		alphabetSize, err := this.rebuildStatistics(block[startChunk:endChunk], this.logRange)

		if err != nil {
			return end, err
		}

		if this.order == 1 || alphabetSize > 1 {
			this.encodeChunk(block[startChunk:endChunk])
		}

		startChunk = endChunk
	}

	return end, nil
}

func (this *ANSRangeEncoder) encodeSymbol(n int, st int, sym encSymbol) (int, int) {
	var x int

	if st >= int(sym.xMax) {
		x = 1
	} else {
		x = 0
	}

	binary.BigEndian.PutUint16(this.buffer[n-1:n+1], uint16(st))
	n -= 2 * x
	st >>= (-x & 16)

	q := uint32((uint64(uint32(st)) * uint64(sym.invFreq)) >> sym.invShift)
	return n, st + int(sym.bias) + int(q)*int(sym.cmplFreq)
}

func (this *ANSRangeEncoder) encodeChunk(block []byte) {
	st0 := _ANS_TOP
	st1 := _ANS_TOP
	st2 := _ANS_TOP
	st3 := _ANS_TOP
	n := len(this.buffer) - 1
	symbols := this.symbols
	end4 := len(block) & -4

	for i := len(block) - 1; i >= end4; i-- {
		this.buffer[n] = block[i]
		n--
	}

	if this.order == 0 {
		symb := symbols[0:256]

		for i := end4 - 1; i > 0; i -= 4 {
			n, st0 = this.encodeSymbol(n, st0, symb[block[i]])
			n, st1 = this.encodeSymbol(n, st1, symb[block[i-1]])
			n, st2 = this.encodeSymbol(n, st2, symb[block[i-2]])
			n, st3 = this.encodeSymbol(n, st3, symb[block[i-3]])
		}
	} else if end4 != 0 { // Order 1 with at least one symbol per lane.
		quarter := end4 >> 2
		i0 := 1*quarter - 2
		i1 := 2*quarter - 2
		i2 := 3*quarter - 2
		i3 := end4 - 2
		prv0 := int(block[i0+1])
		prv1 := int(block[i1+1])
		prv2 := int(block[i2+1])
		prv3 := int(block[i3+1])

		for i0 >= 0 {
			cur0 := int(block[i0])
			n, st0 = this.encodeSymbol(n, st0, symbols[(cur0<<8)|prv0])
			cur1 := int(block[i1])
			n, st1 = this.encodeSymbol(n, st1, symbols[(cur1<<8)|prv1])
			cur2 := int(block[i2])
			n, st2 = this.encodeSymbol(n, st2, symbols[(cur2<<8)|prv2])
			cur3 := int(block[i3])
			n, st3 = this.encodeSymbol(n, st3, symbols[(cur3<<8)|prv3])
			prv0 = cur0
			prv1 = cur1
			prv2 = cur2
			prv3 = cur3
			i0--
			i1--
			i2--
			i3--
		}

		// Last symbols
		n, st0 = this.encodeSymbol(n, st0, symbols[prv0])
		n, st1 = this.encodeSymbol(n, st1, symbols[prv1])
		n, st2 = this.encodeSymbol(n, st2, symbols[prv2])
		n, st3 = this.encodeSymbol(n, st3, symbols[prv3])
	}

	n++

	// Write chunk size
	WriteVarInt(this.bitstream, uint32(len(this.buffer)-n))

	// Write final ANS state
	this.bitstream.WriteBits(uint64(st0), 32)
	this.bitstream.WriteBits(uint64(st1), 32)
	this.bitstream.WriteBits(uint64(st2), 32)
	this.bitstream.WriteBits(uint64(st3), 32)

	if len(this.buffer) != n {
		// Write encoded data to bitstream
		this.bitstream.WriteArray(this.buffer[n:], 8*uint(len(this.buffer)-n))
	}
}

// Compute chunk frequencies, cumulated frequencies and encode chunk header
func (this *ANSRangeEncoder) rebuildStatistics(block []byte, lr uint) (int, error) {
	clear(this.freqs)

	if this.order == 0 {
		internal.ComputeHistogram(block, this.freqs, true, true)
	} else {
		quarter := len(block) >> 2

		if quarter == 0 {
			internal.ComputeHistogram(block, this.freqs, false, true)
		} else {
			internal.ComputeHistogram(block[0*quarter:1*quarter], this.freqs, false, true)
			internal.ComputeHistogram(block[1*quarter:2*quarter], this.freqs, false, true)
			internal.ComputeHistogram(block[2*quarter:3*quarter], this.freqs, false, true)
			internal.ComputeHistogram(block[3*quarter:4*quarter], this.freqs, false, true)
		}
	}

	return this.updateFrequencies(this.freqs, lr)
}

// Dispose this implementation does nothing
func (this *ANSRangeEncoder) Dispose() {
}

// BitStream returns the underlying bitstream
func (this *ANSRangeEncoder) BitStream() kanzi.OutputBitStream {
	return this.bitstream
}

type encSymbol struct {
	xMax     int32  // Exclusive upper bound of the pre-normalization interval
	invFreq  uint32 // Fixed-point reciprocal frequency
	bias     int32
	cmplFreq uint16 // Complement of frequency: (1 << logRange) - freq
	invShift uint16 // Reciprocal shift
}

func (this *encSymbol) reset(cumFreq, freq int, logRange uint) {
	// Make sure xMax is a positive int32. Compatibility with Java implementation.
	freq = min(freq, (1<<logRange)-1)
	this.xMax = int32(((_ANS_TOP >> logRange) << 16) * freq)
	this.cmplFreq = uint16((1 << logRange) - freq)

	if freq < 2 {
		this.invFreq = 0xFFFFFFFF
		this.invShift = 32
		this.bias = int32(cumFreq + (1 << logRange) - 1)
	} else {
		shift := bits.Len32(uint32(freq - 1))

		// Alverson, "Integer Division using reciprocals"
		this.invFreq = uint32(((uint64(1) << (shift + 31)) + uint64(freq-1)) / uint64(freq))
		this.invShift = uint16(shift + 31)
		this.bias = int32(cumFreq)
	}
}

// ANSRangeDecoder Asymmetric Numeral System Decoder
type ANSRangeDecoder struct {
	bitstream           kanzi.InputBitStream
	freqs               []int
	symbols             []decSymbol
	f2s                 []byte // mapping frequency -> symbol
	emptyContexts       [256]bool
	packedEmptyContexts []bool
	packed              []uint32
	buffer              []byte
	chunkSize           int
	logRange            uint
	order               uint
	bsVersion           uint
}

// NewANSRangeDecoder creates an instance of ANS decoder.
// The chunk size indicates how many bytes are encoded (per block) before
// resetting the frequency stats.
// Since the number of args is variable, this function can be called like this:
// NewANSRangeDecoder(bs) or NewANSRangeDecoder(bs, 0, 16384, 12)
// Arguments are order and chunk size
// chunkSize = 0 means 'use input buffer length' during decoding
func NewANSRangeDecoder(bs kanzi.InputBitStream, args ...uint) (*ANSRangeDecoder, error) {
	if bs == nil {
		return nil, errors.New("ANS codec: Invalid null bitstream parameter")
	}

	if len(args) > 3 {
		return nil, errors.New("ANS codec: At most order, chunk size and bitstream version can be provided")
	}

	chkSize := _DEFAULT_ANS0_CHUNK_SIZE
	order := uint(0)

	if len(args) > 0 {
		order = args[0]

		if order != 0 && order != 1 {
			return nil, errors.New("ANS codec: The order must be 0 or 1")
		}

		if len(args) > 1 {
			chkSize = int(args[1])

			if chkSize < _ANS_MIN_CHUNK_SIZE {
				return nil, fmt.Errorf("ANS codec: The chunk size must be at least %d", _ANS_MIN_CHUNK_SIZE)
			}

			if chkSize > _ANS_MAX_CHUNK_SIZE {
				return nil, fmt.Errorf("ANS codec: The chunk size must be at most %d", _ANS_MAX_CHUNK_SIZE)
			}
		}

		if order == 1 {
			chkSize = int(min(uint64(chkSize)<<8, uint64(_ANS_MAX_CHUNK_SIZE)))
		}
	}

	this := &ANSRangeDecoder{}
	this.bitstream = bs
	this.chunkSize = int(chkSize)
	this.order = order
	dim := int(255*order + 1)
	this.freqs = make([]int, dim*256)
	this.buffer = make([]byte, 0)
	this.f2s = make([]byte, 0)
	this.symbols = make([]decSymbol, dim*256)
	this.bsVersion = 6
	this.logRange = _DEFAULT_ANS_LOG_RANGE
	return this, nil
}

// NewANSRangeDecoderWithCtx creates a new instance of ANSRangeDecoder providing a
// context map.
func NewANSRangeDecoderWithCtx(bs kanzi.InputBitStream, ctx *map[string]any, args ...uint) (*ANSRangeDecoder, error) {
	if bs == nil {
		return nil, errors.New("ANS codec: Invalid null bitstream parameter")
	}

	chkSize := _DEFAULT_ANS0_CHUNK_SIZE
	order := uint(0)
	bsVersion := uint(6)

	if ctx != nil {
		if val, containsKey := (*ctx)["bsVersion"]; containsKey {
			var ok bool
			bsVersion, ok = val.(uint)

			if ok == false {
				return nil, errors.New("ANS codec: invalid bitstream version type")
			}

			if bsVersion < 4 {
				// Prior to bitstream V4, the default chunk size was 32768
				chkSize = 32768
			}
		}
	}

	if len(args) > 0 {
		order = args[0]

		if order != 0 && order != 1 {
			return nil, errors.New("ANS codec: The order must be 0 or 1")
		}

		if len(args) > 1 {
			chkSize = int(args[1])

			if chkSize < _ANS_MIN_CHUNK_SIZE {
				return nil, fmt.Errorf("ANS codec: The chunk size must be at least %d", _ANS_MIN_CHUNK_SIZE)
			}

			if chkSize > _ANS_MAX_CHUNK_SIZE {
				return nil, fmt.Errorf("ANS codec: The chunk size must be at most %d", _ANS_MAX_CHUNK_SIZE)
			}
		}

		if order == 1 {
			chkSize = int(min(uint64(chkSize)<<8, uint64(_ANS_MAX_CHUNK_SIZE)))
		}
	}

	this := &ANSRangeDecoder{}
	this.bitstream = bs
	this.chunkSize = int(chkSize)
	this.order = order
	dim := int(255*order + 1)
	this.freqs = make([]int, dim*256)
	this.buffer = make([]byte, 0)
	this.f2s = make([]byte, 0)
	this.symbols = make([]decSymbol, dim*256)
	this.bsVersion = bsVersion
	return this, nil
}

// Decodes alphabet and frequencies from the bitstream
func (this *ANSRangeDecoder) decodeHeader(frequencies, alphabet []int, usePackedOrder1 bool) (int, error) {
	logRange := uint(8 + this.bitstream.ReadBits(3))

	if this.order == 1 && logRange != this.logRange {
		clear(this.emptyContexts[:])
	}

	this.logRange = logRange

	if this.logRange < 8 || this.logRange > 15 {
		return 0, fmt.Errorf("Invalid bitstream: range = %d (must be in [8..15])", this.logRange)
	}

	res := 0
	dim := int(255*this.order + 1)
	scale := 1 << this.logRange
	packed := this.bsVersion != 1 && ((this.order == 0 && this.logRange == 12) ||
		(usePackedOrder1 && this.logRange == 11))

	if packed && this.packed == nil {
		this.packed = make([]uint32, dim*scale)

		if this.order == 1 {
			this.packedEmptyContexts = make([]bool, dim)
		}
	}

	if !packed && len(this.f2s) < dim*scale {
		this.f2s = make([]byte, dim*scale)
	}

	llr := uint(3)

	for 1<<llr <= this.logRange {
		llr++
	}

	for k := 0; k < dim; k++ {
		alphabetSize, err := DecodeAlphabet(this.bitstream, alphabet)

		if err != nil {
			return alphabetSize, err
		}

		if alphabetSize == 0 {
			if this.order == 1 && k == 0 {
				err := errors.New("Invalid bitstream: missing ANS1 context 0")
				return alphabetSize, err
			}

			// Empty ANS1 alphabets implicitly model the singleton {0}.
			if packed && this.order == 1 {
				if !this.packedEmptyContexts[k] {
					row := this.packed[k*scale : (k+1)*scale]
					entry := uint32(scale-1) << 19

					for j := range row {
						row[j] = entry + uint32(j)
					}

					this.packedEmptyContexts[k] = true
				}
			} else if this.order == 1 && !this.emptyContexts[k] {
				freq2sym := this.f2s[k<<this.logRange : (k+1)<<this.logRange]
				clear(freq2sym)
				this.symbols[k<<8].reset(0, scale, this.logRange)
				this.emptyContexts[k] = true
			}

			continue
		}

		f := frequencies[k<<8 : (k+1)<<8]

		chkSize := 8

		if alphabetSize < 64 {
			chkSize = 6
		}

		sum := 0

		// Decode all frequencies (but the first one) by chunks
		for i := 1; i < alphabetSize; i += chkSize {
			// Read frequencies size for current chunk
			logMax := uint(this.bitstream.ReadBits(llr))

			if 1<<logMax > scale {
				err := fmt.Errorf("Invalid bitstream: incorrect frequency size %d in ANS range decoder", logMax)
				return alphabetSize, err
			}

			endj := min(i+chkSize, alphabetSize)

			// Read frequencies
			for j := i; j < endj; j++ {
				freq := 1

				if logMax > 0 {
					freq = int(1 + this.bitstream.ReadBits(logMax))

					if freq <= 0 || freq >= scale {
						err := fmt.Errorf("Invalid bitstream: incorrect frequency %d for symbol '%d' in ANS range decoder", freq, alphabet[j])
						return alphabetSize, err
					}
				}

				f[alphabet[j]] = freq
				sum += freq
			}
		}

		// Infer first frequency
		if scale <= sum {
			err := fmt.Errorf("Invalid bitstream: ANS frequency sum %d must be less than scale %d in context %d", sum, scale, k)
			return alphabetSize, err
		}

		f[alphabet[0]] = scale - sum
		sum = 0
		var symb []decSymbol
		var freq2sym []byte

		if packed == false {
			symb = this.symbols[k<<8 : (k+1)<<8]
			freq2sym = this.f2s[k<<this.logRange : (k+1)<<this.logRange]
		}

		// Only frequencies just read from this header are needed.
		for _, s := range alphabet[:alphabetSize] {
			freqSym := f[s]

			if packed {
				freq := uint32(min(freqSym, scale-1))
				entry := uint32(s)<<24 | freq<<12 // ANS0: symbol, frequency, offset.

				if this.order == 1 {
					entry = freq<<19 | uint32(s)<<11 // ANS1: frequency, symbol, offset.
				}

				begin := k*scale + sum
				row := this.packed[begin : begin+freqSym]

				for j := range row {
					row[j] = entry + uint32(j)
				}
			} else {
				entries := freq2sym[sum : sum+freqSym]

				for j := range entries {
					entries[j] = byte(s)
				}

				symb[s].reset(sum, freqSym, this.logRange)
			}

			sum += freqSym
		}

		if packed && this.order == 1 {
			this.packedEmptyContexts[k] = false
		} else if !packed {
			this.emptyContexts[k] = false
		}

		res += alphabetSize
	}

	return res, nil
}

// Decode data from the bitstream and write them, chunk by chunk,
// into the block.
func (this *ANSRangeDecoder) Read(block []byte) (int, error) {
	if block == nil {
		return 0, errors.New("Invalid null block parameter")
	}

	if len(block) <= 32 {
		this.bitstream.ReadArray(block, uint(8*len(block)))
		return len(block), nil
	}

	end := len(block)
	var err error
	startChunk := 0
	var alphabet [256]int

	for startChunk < end {
		endChunk := min(startChunk+this.chunkSize, end)
		usePackedOrder1 := this.order == 1 && endChunk-startChunk >= _ANS_PACKED_MIN_CHUNK_SIZE
		alphabetSize, errH := this.decodeHeader(this.freqs, alphabet[:], usePackedOrder1)

		if errH != nil || alphabetSize == 0 {
			return startChunk, errH
		}

		if this.order == 0 && alphabetSize == 1 {
			// Shortcut for chunks with only one symbol
			for i := startChunk; i < endChunk; i++ {
				block[i] = byte(alphabet[0])
			}
		} else {
			if this.bsVersion == 1 {
				this.decodeChunkV1(block[startChunk:endChunk])
			} else {
				if this.decodeChunkV2(block[startChunk:endChunk], usePackedOrder1) == false {
					err = errors.New("Invalid bitstream: incorrect chunk size")
					break
				}
			}
		}

		startChunk = endChunk
	}

	return startChunk, err
}

func (this *ANSRangeDecoder) decodeChunkV1(block []byte) {
	// Read chunk size
	sz := ReadVarInt(this.bitstream) & (_ANS_MAX_CHUNK_SIZE - 1)

	// Read initial ANS state
	st0 := int(this.bitstream.ReadBits(32))
	st1 := 0

	if this.order == 0 {
		st1 = int(this.bitstream.ReadBits(32))
	}

	if sz == 0 {
		return
	}

	// Add some padding
	if len(this.buffer) < int(sz) {
		this.buffer = make([]byte, sz+(sz>>3))
	}

	// Read encoded data
	this.bitstream.ReadArray(this.buffer[0:sz], uint(8*sz))

	n := 0
	lr := this.logRange
	mask := (1 << lr) - 1

	if this.order == 0 {
		freq2sym := this.f2s[0 : mask+1]
		symb := this.symbols[0:256]
		end2 := (len(block) & -2) - 1

		for i := 0; i < end2; i += 2 {
			cur1 := freq2sym[st1&mask]
			block[i] = cur1
			sym1 := symb[cur1]
			cur0 := freq2sym[st0&mask]
			block[i+1] = cur0
			sym0 := symb[cur0]

			// Compute next ANS state
			// D(x) = (s, q_s (x/M) + mod(x,M) - b_s) where s is such b_s <= x mod M < b_{s+1}
			st1 = sym1.freq*(st1>>lr) + (st1 & mask) - sym1.cumFreq
			st0 = sym0.freq*(st0>>lr) + (st0 & mask) - sym0.cumFreq

			// Normalize
			for st1 < _ANS_TOP {
				st1 = (st1 << 8) | int(this.buffer[n])
				st1 = (st1 << 8) | int(this.buffer[n+1])
				n += 2
			}

			for st0 < _ANS_TOP {
				st0 = (st0 << 8) | int(this.buffer[n])
				st0 = (st0 << 8) | int(this.buffer[n+1])
				n += 2
			}
		}

		if len(block)&1 != 0 {
			block[len(block)-1] = this.buffer[sz-1]
		}
	} else { // order1
		prv := int(0)

		for i := range block {
			cur := this.f2s[(prv<<lr)|(st0&mask)]
			block[i] = cur
			sym := this.symbols[(prv<<8)|int(cur)]

			// Compute next ANS state
			// D(x) = (s, q_s (x/M) + mod(x,M) - b_s) where s is such b_s <= x mod M < b_{s+1}
			st0 = sym.freq*(st0>>lr) + (st0 & mask) - sym.cumFreq

			// Normalize
			for st0 < _ANS_TOP {
				st0 = (st0 << 8) | int(this.buffer[n])
				st0 = (st0 << 8) | int(this.buffer[n+1])
				n += 2
			}

			prv = int(cur)
		}
	}
}

func (this *ANSRangeDecoder) decodeSymbol(n int, st int, sym decSymbol, mask int) (int, int) {
	// Compute next ANS state
	// D(x) = (s, q_s (x/M) + mod(x,M) - b_s) where s is such b_s <= x mod M < b_{s+1}
	st = sym.freq*(st>>this.logRange) + (st & mask) - sym.cumFreq

	// Normalize
	if st < _ANS_TOP {
		st = (st << 16) | (int(this.buffer[n]) << 8) | int(this.buffer[n+1])
		n += 2
	}

	return n, st
}

func (this *ANSRangeDecoder) decodeSymbol11(n, st int, sym decSymbol) (int, int) {
	st = sym.freq*(st>>11) + (st & 2047) - sym.cumFreq

	if st < _ANS_TOP {
		st = (st << 16) | int(binary.BigEndian.Uint16(this.buffer[n:n+2]))
		n += 2
	}

	return n, st
}

func (this *ANSRangeDecoder) decodeSymbolUnbranched(n int, st int, sym decSymbol, mask int) (int, int) {
	// Compute next ANS state
	// D(x) = (s, q_s (x/M) + mod(x,M) - b_s) where s is such b_s <= x mod M < b_{s+1}
	st = sym.freq*(st>>this.logRange) + (st & mask) - sym.cumFreq

	// Speculatively read two guarded bytes and select them only when needed.
	x := -1
	if st >= _ANS_TOP {
		x = 0
	}
	bytes := (int(this.buffer[n]) << 8) | int(this.buffer[n+1])
	st = (st << uint(x&16)) | (x & bytes)
	n -= x + x

	return n, st
}

func (this *ANSRangeDecoder) decodeSymbolPacked(n int, st int, entry uint32) (int, int) {
	freq := int((entry >> 12) & 4095)
	offset := int(entry & 4095)
	st = freq*(st>>12) + offset

	x := -1
	if st >= _ANS_TOP {
		x = 0
	}
	bytes := (int(this.buffer[n]) << 8) | int(this.buffer[n+1])
	st = (st << uint(x&16)) | (x & bytes)
	n -= x + x

	return n, st
}

func (this *ANSRangeDecoder) decodeChunkV2(block []byte, usePackedOrder1 bool) bool {
	// Read chunk size
	sz := ReadVarInt(this.bitstream)

	if sz >= _ANS_MAX_CHUNK_SIZE {
		return false
	}

	// Read initial ANS state
	st0 := int(this.bitstream.ReadBits(32))
	st1 := int(this.bitstream.ReadBits(32))
	st2 := int(this.bitstream.ReadBits(32))
	st3 := int(this.bitstream.ReadBits(32))

	if len(block) == 0 {
		return true
	}

	size := min(this.chunkSize, len(block))
	extra := max(size>>3, min(size, 1<<16))
	minBufSize := size + extra + _ANS_PAYLOAD_GUARD

	if len(this.buffer) < minBufSize {
		this.buffer = make([]byte, minBufSize)
	}

	szBytes := int(sz)

	if szBytes > len(this.buffer)-_ANS_PAYLOAD_GUARD {
		return false
	}

	// Read compressed data
	this.bitstream.ReadArray(this.buffer[:szBytes], uint(8*sz))
	clear(this.buffer[szBytes : szBytes+_ANS_PAYLOAD_GUARD])

	n := 0
	lr := this.logRange
	mask := (1 << lr) - 1
	end4 := len(block) & -4

	if this.order == 0 {
		if lr == 12 {
			packed := this.packed

			for batch := 0; batch < end4; batch += _ANS_DECODE_CHECK_INTERVAL {
				endBatch := min(batch+_ANS_DECODE_CHECK_INTERVAL, end4)

				for i := batch; i < endBatch; i += 4 {
					entry3 := packed[st3&mask]
					block[i] = byte(entry3 >> 24)
					n, st3 = this.decodeSymbolPacked(n, st3, entry3)
					entry2 := packed[st2&mask]
					block[i+1] = byte(entry2 >> 24)
					n, st2 = this.decodeSymbolPacked(n, st2, entry2)
					entry1 := packed[st1&mask]
					block[i+2] = byte(entry1 >> 24)
					n, st1 = this.decodeSymbolPacked(n, st1, entry1)
					entry0 := packed[st0&mask]
					block[i+3] = byte(entry0 >> 24)
					n, st0 = this.decodeSymbolPacked(n, st0, entry0)
				}

				if n > szBytes {
					return false
				}
			}
		} else {
			freq2sym := this.f2s[0 : mask+1]
			symb := this.symbols[0:256]

			for batch := 0; batch < end4; batch += _ANS_DECODE_CHECK_INTERVAL {
				endBatch := min(batch+_ANS_DECODE_CHECK_INTERVAL, end4)

				for i := batch; i < endBatch; i += 4 {
					cur3 := freq2sym[st3&mask]
					block[i] = cur3
					n, st3 = this.decodeSymbolUnbranched(n, st3, symb[cur3], mask)
					cur2 := freq2sym[st2&mask]
					block[i+1] = cur2
					n, st2 = this.decodeSymbolUnbranched(n, st2, symb[cur2], mask)
					cur1 := freq2sym[st1&mask]
					block[i+2] = cur1
					n, st1 = this.decodeSymbolUnbranched(n, st1, symb[cur1], mask)
					cur0 := freq2sym[st0&mask]
					block[i+3] = cur0
					n, st0 = this.decodeSymbolUnbranched(n, st0, symb[cur0], mask)
				}

				if n > szBytes {
					return false
				}
			}
		}
	} else { // order 1
		quarter := end4 >> 2
		i0, i1, i2, i3 := 0, 1*quarter, 2*quarter, 3*quarter
		prv0, prv1, prv2, prv3 := 0, 0, 0, 0

		for batch := 0; batch < quarter; batch += _ANS_DECODE_CHECK_INTERVAL >> 2 {
			endBatch := min(batch+(_ANS_DECODE_CHECK_INTERVAL>>2), quarter)

			if lr == 11 && usePackedOrder1 {
				packed := this.packed

				for i0 < endBatch {
					e3 := packed[(prv3<<11)+(st3&2047)]
					e2 := packed[(prv2<<11)+(st2&2047)]
					e1 := packed[(prv1<<11)+(st1&2047)]
					e0 := packed[(prv0<<11)+(st0&2047)]
					st3 = int(e3>>19)*(st3>>11) + int(e3&2047)
					st2 = int(e2>>19)*(st2>>11) + int(e2&2047)
					st1 = int(e1>>19)*(st1>>11) + int(e1&2047)
					st0 = int(e0>>19)*(st0>>11) + int(e0&2047)

					if st3 < _ANS_TOP {
						st3 = (st3 << 16) | int(binary.BigEndian.Uint16(this.buffer[n:n+2]))
						n += 2
					}

					if st2 < _ANS_TOP {
						st2 = (st2 << 16) | int(binary.BigEndian.Uint16(this.buffer[n:n+2]))
						n += 2
					}

					if st1 < _ANS_TOP {
						st1 = (st1 << 16) | int(binary.BigEndian.Uint16(this.buffer[n:n+2]))
						n += 2
					}

					if st0 < _ANS_TOP {
						st0 = (st0 << 16) | int(binary.BigEndian.Uint16(this.buffer[n:n+2]))
						n += 2
					}

					prv3 = int(byte(e3 >> 11))
					block[i3] = byte(prv3)
					prv2 = int(byte(e2 >> 11))
					block[i2] = byte(prv2)
					prv1 = int(byte(e1 >> 11))
					block[i1] = byte(prv1)
					prv0 = int(byte(e0 >> 11))
					block[i0] = byte(prv0)
					i0++
					i1++
					i2++
					i3++
				}
			} else if lr == 11 {
				for i0 < endBatch {
					cur3 := this.f2s[(prv3<<11)+(st3&2047)]
					block[i3] = cur3
					n, st3 = this.decodeSymbol11(n, st3, this.symbols[(prv3<<8)|int(cur3)])
					prv3 = int(cur3)
					cur2 := this.f2s[(prv2<<11)+(st2&2047)]
					block[i2] = cur2
					n, st2 = this.decodeSymbol11(n, st2, this.symbols[(prv2<<8)|int(cur2)])
					prv2 = int(cur2)
					cur1 := this.f2s[(prv1<<11)+(st1&2047)]
					block[i1] = cur1
					n, st1 = this.decodeSymbol11(n, st1, this.symbols[(prv1<<8)|int(cur1)])
					prv1 = int(cur1)
					cur0 := this.f2s[(prv0<<11)+(st0&2047)]
					block[i0] = cur0
					n, st0 = this.decodeSymbol11(n, st0, this.symbols[(prv0<<8)|int(cur0)])
					prv0 = int(cur0)
					i0++
					i1++
					i2++
					i3++
				}
			} else {
				for i0 < endBatch {
					symbols3 := this.symbols[prv3<<8 : (prv3<<8)+256]
					symbols2 := this.symbols[prv2<<8 : (prv2<<8)+256]
					symbols1 := this.symbols[prv1<<8 : (prv1<<8)+256]
					symbols0 := this.symbols[prv0<<8 : (prv0<<8)+256]
					cur3 := this.f2s[(prv3<<this.logRange)+(st3&mask)]
					block[i3] = cur3
					n, st3 = this.decodeSymbol(n, st3, symbols3[cur3], mask)
					cur2 := this.f2s[(prv2<<this.logRange)+(st2&mask)]
					block[i2] = cur2
					n, st2 = this.decodeSymbol(n, st2, symbols2[cur2], mask)
					cur1 := this.f2s[(prv1<<this.logRange)+(st1&mask)]
					block[i1] = cur1
					n, st1 = this.decodeSymbol(n, st1, symbols1[cur1], mask)
					cur0 := this.f2s[(prv0<<this.logRange)+(st0&mask)]
					block[i0] = cur0
					n, st0 = this.decodeSymbol(n, st0, symbols0[cur0], mask)
					prv3 = int(cur3)
					prv2 = int(cur2)
					prv1 = int(cur1)
					prv0 = int(cur0)
					i0++
					i1++
					i2++
					i3++
				}
			}

			if n > szBytes {
				return false
			}
		}
	}

	tail := len(block) - end4

	if szBytes-n < tail {
		return false
	}

	for i := end4; i < len(block); i++ {
		block[i] = this.buffer[n]
		n++
	}

	return n == szBytes
}

// BitStream returns the underlying bitstream
func (this *ANSRangeDecoder) BitStream() kanzi.InputBitStream {
	return this.bitstream
}

// Dispose this implementation does nothing
func (this *ANSRangeDecoder) Dispose() {
}

type decSymbol struct {
	cumFreq int
	freq    int
}

func (this *decSymbol) reset(cumFreq, freq int, logRange uint) {
	// Mirror encoder
	freq = min(freq, (1<<logRange)-1)
	this.cumFreq = cumFreq
	this.freq = freq
}
