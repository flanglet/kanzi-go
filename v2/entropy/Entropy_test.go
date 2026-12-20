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
	"bytes"
	"errors"
	"fmt"
	"math/rand"
	"testing"

	kanzi "github.com/flanglet/kanzi-go/v2"
	"github.com/flanglet/kanzi-go/v2/bitstream"
	"github.com/flanglet/kanzi-go/v2/internal"
)

func fpaqVarIntLength(buf []byte) int {
	for i, b := range buf {
		if b < 0x80 {
			return i + 1
		}
	}

	return 0
}

func TestHuffman(t *testing.T) {
	if err := testEntropyCorrectness("HUFFMAN", testing.Verbose()); err != nil {
		t.Error(err)
	}
}

func TestHuffman1(t *testing.T) {
	if codecType, err := GetType("huffman0"); err != nil || codecType != HUFFMAN0_TYPE {
		t.Fatalf("GetType(huffman0) returned (%d, %v), want (%d, nil)", codecType, err, HUFFMAN0_TYPE)
	}

	if codecType, err := GetType("huffman1"); err != nil || codecType != HUFFMAN1_TYPE {
		t.Fatalf("GetType(huffman1) returned (%d, %v), want (%d, nil)", codecType, err, HUFFMAN1_TYPE)
	}

	if codecName, err := GetName(HUFFMAN1_TYPE); err != nil || codecName != "HUFFMAN1" {
		t.Fatalf("GetName(HUFFMAN1_TYPE) returned (%q, %v), want (%q, nil)", codecName, err, "HUFFMAN1")
	}

	if err := testEntropyCorrectness("HUFFMAN1", testing.Verbose()); err != nil {
		t.Fatal(err)
	}

	sizes := []int{0, 1, 31, 32, 33, 35, 1024, 8191, 8192, 8193, 8225,
		32767, 32768, 32769, 32801, 131071, 131072, 131073, 262143, 262144,
		262145, 262177, 524287, 524288, 524289, 524321}

	for pattern := 0; pattern < 4; pattern++ {
		for _, size := range sizes {
			src := make([]byte, size+6)
			dst := make([]byte, size+6)
			for i := range src {
				src[i] = 93
				dst[i] = 93
			}

			state := uint32(12345)

			for i := 0; i < size; i++ {
				state = state*1664525 + 1013904223

				switch pattern {
				case 0:
					src[i+3] = 7
				case 1:
					src[i+3] = byte(i & 255)
				case 2:
					src[i+3] = byte(state >> 24)
				default:
					if state>>24 < 240 {
						src[i+3] = 0
					} else {
						src[i+3] = byte(state >> 16)
					}
				}
			}

			bs := internal.NewBufferStream()
			obs, err := bitstream.NewDefaultOutputBitStream(bs, 16384)

			if err != nil {
				t.Fatal(err)
			}

			enc, err := NewHuffmanEncoderWithOrder(obs, 1, 1024)

			if err != nil {
				t.Fatal(err)
			}

			if written, err := enc.Write(src[3 : 3+size]); err != nil || written != size {
				t.Fatalf("Huffman1 encode returned (%d, %v), want (%d, nil) for size %d pattern %d", written, err, size, size, pattern)
			}

			obs.WriteBits(0x12345678, 32)

			if err = obs.Close(); err != nil {
				t.Fatal(err)
			}

			ibs, err := bitstream.NewDefaultInputBitStream(bs, 16384)

			if err != nil {
				t.Fatal(err)
			}

			dec, err := NewHuffmanDecoderWithOrder(ibs, 1, 1024)

			if err != nil {
				t.Fatal(err)
			}

			if read, err := dec.Read(dst[3 : 3+size]); err != nil || read != size {
				t.Fatalf("Huffman1 decode returned (%d, %v), want (%d, nil) for size %d pattern %d", read, err, size, size, pattern)
			}

			if !bytes.Equal(src, dst) {
				t.Fatalf("Huffman1 round-trip mismatch for size %d, pattern %d", size, pattern)
			}

			if marker := ibs.ReadBits(32); marker != 0x12345678 {
				t.Fatalf("Huffman1 consumed %d bits beyond its payload", marker)
			}

			if err = ibs.Close(); err != nil {
				t.Fatal(err)
			}
		}
	}

	bs := internal.NewBufferStream()
	obs, err := bitstream.NewDefaultOutputBitStream(bs, 16384)

	if err != nil {
		t.Fatal(err)
	}

	for i := 0; i < 256; i++ {
		if _, err = EncodeAlphabet(obs, nil); err != nil {
			t.Fatal(err)
		}
	}

	for i := 0; i < 4; i++ {
		WriteVarInt(obs, 8)
	}

	obs.WriteBits(0, 32)

	if err = obs.Close(); err != nil {
		t.Fatal(err)
	}

	ibs, err := bitstream.NewDefaultInputBitStream(bs, 16384)

	if err != nil {
		t.Fatal(err)
	}

	dec, err := NewHuffmanDecoderWithOrder(ibs, 1, 1024)

	if err != nil {
		t.Fatal(err)
	}

	if _, err = dec.Read(make([]byte, 32)); err == nil {
		t.Fatal("Huffman1 accepted a payload that references an empty context")
	}
}

func TestExpGolombUnsignedRoundTrip(t *testing.T) {
	const size = 256
	values := make([]byte, size)

	for i := range values {
		values[i] = byte(i)
	}

	bs := internal.NewBufferStream()
	obs, err := bitstream.NewDefaultOutputBitStream(bs, 16384)

	if err != nil {
		t.Fatalf("create output bitstream: %v", err)
	}

	encoder, err := NewExpGolombEncoder(obs, false)

	if err != nil {
		t.Fatalf("create unsigned Exp-Golomb encoder: %v", err)
	}

	if written, err := encoder.Write(values); err != nil || written != size {
		t.Fatalf("unsigned Exp-Golomb encode returned (%d, %v), want (%d, nil)", written, err, size)
	}

	encoder.Dispose()

	if err = obs.Close(); err != nil {
		t.Fatalf("close output bitstream: %v", err)
	}

	ibs, err := bitstream.NewDefaultInputBitStream(bs, 16384)

	if err != nil {
		t.Fatalf("create input bitstream: %v", err)
	}

	decoder, err := NewExpGolombDecoder(ibs, false)

	if err != nil {
		t.Fatalf("create unsigned Exp-Golomb decoder: %v", err)
	}

	decoded := make([]byte, size)

	if read, err := decoder.Read(decoded); err != nil || read != size {
		t.Fatalf("unsigned Exp-Golomb decode returned (%d, %v), want (%d, nil)", read, err, size)
	}

	decoder.Dispose()

	if err = ibs.Close(); err != nil {
		t.Fatalf("close input bitstream: %v", err)
	}

	if !bytes.Equal(values, decoded) {
		t.Fatal("unsigned Exp-Golomb round-trip mismatch")
	}
}

func TestExpGolombSignedRoundTrip(t *testing.T) {
	const size = 256
	values := make([]byte, size)

	for i := range values {
		values[i] = byte(i)
	}

	bs := internal.NewBufferStream()
	obs, err := bitstream.NewDefaultOutputBitStream(bs, 16384)

	if err != nil {
		t.Fatalf("create output bitstream: %v", err)
	}

	encoder, err := NewExpGolombEncoder(obs, true)

	if err != nil {
		t.Fatalf("create signed Exp-Golomb encoder: %v", err)
	}

	if written, err := encoder.Write(values); err != nil || written != size {
		t.Fatalf("signed Exp-Golomb encode returned (%d, %v), want (%d, nil)", written, err, size)
	}

	encoder.Dispose()

	if err = obs.Close(); err != nil {
		t.Fatalf("close output bitstream: %v", err)
	}

	ibs, err := bitstream.NewDefaultInputBitStream(bs, 16384)

	if err != nil {
		t.Fatalf("create input bitstream: %v", err)
	}

	decoder, err := NewExpGolombDecoder(ibs, true)

	if err != nil {
		t.Fatalf("create signed Exp-Golomb decoder: %v", err)
	}

	decoded := make([]byte, size)

	if read, err := decoder.Read(decoded); err != nil || read != size {
		t.Fatalf("signed Exp-Golomb decode returned (%d, %v), want (%d, nil)", read, err, size)
	}

	decoder.Dispose()

	if err = ibs.Close(); err != nil {
		t.Fatalf("close input bitstream: %v", err)
	}

	if !bytes.Equal(values, decoded) {
		t.Fatal("signed Exp-Golomb round-trip mismatch")
	}
}

func TestNoneCodecRejectsNilBitstream(t *testing.T) {
	if _, err := NewEntropyEncoder(nil, nil, NONE_TYPE); err == nil {
		t.Fatal("expected NONE encoder factory to reject nil bitstream")
	}

	if _, err := NewEntropyDecoder(nil, nil, NONE_TYPE); err == nil {
		t.Fatal("expected NONE decoder factory to reject nil bitstream")
	}

	if _, err := NewNullEntropyEncoder(nil); err == nil {
		t.Fatal("expected null encoder constructor to reject nil bitstream")
	}

	if _, err := NewNullEntropyDecoder(nil); err == nil {
		t.Fatal("expected null decoder constructor to reject nil bitstream")
	}
}

func TestVarIntUtils(t *testing.T) {
	values := []uint32{
		0,
		1,
		127,
		128,
		255,
		16384,
		1<<21 - 1,
		1 << 21,
		1<<28 - 1,
		1 << 28,
		^uint32(0),
	}

	for _, value := range values {
		t.Run(fmt.Sprintf("value_%d", value), func(t *testing.T) {
			bs := internal.NewBufferStream()
			obs, err := bitstream.NewDefaultOutputBitStream(bs, 16384)

			if err != nil {
				t.Fatalf("create output bitstream: %v", err)
			}

			written := WriteVarInt(obs, value)

			if err = obs.Close(); err != nil {
				t.Fatalf("close output bitstream: %v", err)
			}

			expectedWritten := 1

			for v := value; v >= 128; v >>= 7 {
				expectedWritten++
			}

			if written != expectedWritten {
				t.Fatalf("invalid encoded length: got %d, want %d", written, expectedWritten)
			}

			if bs.Len() != expectedWritten {
				t.Fatalf("invalid stream length: got %d, want %d", bs.Len(), expectedWritten)
			}

			ibs, err := bitstream.NewDefaultInputBitStream(bs, 16384)

			if err != nil {
				t.Fatalf("create input bitstream: %v", err)
			}

			decoded := ReadVarInt(ibs)

			if err = ibs.Close(); err != nil {
				t.Fatalf("close input bitstream: %v", err)
			}

			if decoded != value {
				t.Fatalf("invalid decoded value: got %d, want %d", decoded, value)
			}
		})
	}
}

func TestPredictorFactoryErrors(t *testing.T) {
	bufferStream := internal.NewBufferStream()
	obs, err := bitstream.NewDefaultOutputBitStream(bufferStream, 16384)

	if err != nil {
		t.Fatalf("create output bitstream: %v", err)
	}

	ibs, err := bitstream.NewDefaultInputBitStream(internal.NewBufferStream(), 16384)

	if err != nil {
		t.Fatalf("create input bitstream: %v", err)
	}

	tests := []struct {
		name string
		ctx  map[string]any
		typ  uint32
	}{
		{name: "CM_InvalidBsVersion", ctx: map[string]any{"bsVersion": "bad"}, typ: CM_TYPE},
		{name: "TPAQ_InvalidBsVersion", ctx: map[string]any{"bsVersion": "bad"}, typ: TPAQ_TYPE},
		{name: "TPAQX_InvalidBlockSize", ctx: map[string]any{"entropy": "TPAQX", "blockSize": "bad"}, typ: TPAQX_TYPE},
	}

	for _, tc := range tests {
		t.Run(tc.name+"_Encoder", func(t *testing.T) {
			if _, err := NewEntropyEncoder(obs, tc.ctx, tc.typ); err == nil {
				t.Fatal("expected encoder factory to reject invalid predictor context")
			}
		})

		t.Run(tc.name+"_Decoder", func(t *testing.T) {
			if _, err := NewEntropyDecoder(ibs, tc.ctx, tc.typ); err == nil {
				t.Fatal("expected decoder factory to reject invalid predictor context")
			}
		})
	}

	if err = obs.Close(); err != nil {
		t.Fatalf("close output bitstream: %v", err)
	}

	if err = ibs.Close(); err != nil {
		t.Fatalf("close input bitstream: %v", err)
	}
}

func TestEncodeAlphabetUsesSliceLength(t *testing.T) {
	bs := internal.NewBufferStream()
	obs, err := bitstream.NewDefaultOutputBitStream(bs, 16384)

	if err != nil {
		t.Fatalf("create output bitstream: %v", err)
	}

	backing := make([]int, 256)
	copy(backing, []int{1, 3, 5})
	alphabet := backing[:3]
	count, err := EncodeAlphabet(obs, alphabet)

	if err != nil {
		t.Fatalf("encode alphabet: %v", err)
	}

	if count != len(alphabet) {
		t.Fatalf("invalid symbol count: got %d, want %d", count, len(alphabet))
	}

	if err = obs.Close(); err != nil {
		t.Fatalf("close output bitstream: %v", err)
	}

	ibs, err := bitstream.NewDefaultInputBitStream(bs, 16384)

	if err != nil {
		t.Fatalf("create input bitstream: %v", err)
	}

	decoded := make([]int, 256)
	read, err := DecodeAlphabet(ibs, decoded)

	if err != nil {
		t.Fatalf("decode alphabet: %v", err)
	}

	if read != len(alphabet) {
		t.Fatalf("invalid decoded count: got %d, want %d", read, len(alphabet))
	}

	for i, v := range alphabet {
		if decoded[i] != v {
			t.Fatalf("invalid decoded symbol at %d: got %d, want %d", i, decoded[i], v)
		}
	}

	if err = ibs.Close(); err != nil {
		t.Fatalf("close input bitstream: %v", err)
	}
}

func TestDecodeAlphabetRejectsShortDestination(t *testing.T) {
	bs := internal.NewBufferStream()
	obs, err := bitstream.NewDefaultOutputBitStream(bs, 16384)

	if err != nil {
		t.Fatalf("create output bitstream: %v", err)
	}

	if _, err = EncodeAlphabet(obs, []int{1, 3, 5}); err != nil {
		t.Fatalf("encode alphabet: %v", err)
	}

	if err = obs.Close(); err != nil {
		t.Fatalf("close output bitstream: %v", err)
	}

	ibs, err := bitstream.NewDefaultInputBitStream(bs, 16384)

	if err != nil {
		t.Fatalf("create input bitstream: %v", err)
	}

	if _, err = DecodeAlphabet(ibs, make([]int, 2)); err == nil {
		t.Fatal("expected decode alphabet to reject short destination slice")
	}

	if err = ibs.Close(); err != nil {
		t.Fatalf("close input bitstream: %v", err)
	}
}

func TestFPAQCodecSpecificPatterns(t *testing.T) {
	type testCase struct {
		name  string
		input []byte
	}

	testCases := []testCase{
		{
			name:  "FPAQ_RepeatingPattern_LMN",
			input: []byte(strRepeat("LMN", 20)), // 60 bytes
		},
		{
			name:  "FPAQ_ChangingPattern_P30Q30R30PP",
			input: []byte(strRepeat("P", 30) + strRepeat("Q", 30) + strRepeat("R", 30) + "PP"),
		},
		{
			name:  "FPAQ_AlternatingSymbols_STST",
			input: []byte(strRepeat("ST", 30)), // 60 bytes
		},
		{
			name:  "FPAQ_AllSame_W50",
			input: []byte(strRepeat("W", 50)),
		},
		{
			name:  "FPAQ_AlmostAllSame_X50Y1",
			input: []byte(strRepeat("X", 50) + "Y"),
		},
		{
			name:  "FPAQ_SingleSymbol_V",
			input: []byte("V"),
		},
		{
			name:  "FPAQ_TwoDifferentSymbols_IJ",
			input: []byte("IJ"),
		},
		{
			name:  "FPAQ_TwoSameSymbols_KK",
			input: []byte("KK"),
		},
		{
			name:  "FPAQ_EmptyInput",
			input: []byte{},
		},
		{
			name: "FPAQ_DistantRepetition_ABCDEFXABC",
			// Using 5 repeats to make it reasonably long for FPAQ's context modeling
			input: []byte(strRepeat("ABCDEFXABC", 5)),
		},
		{
			name: "FPAQ_AllByteValues",
			input: func() []byte {
				res := make([]byte, 256)
				for i := 0; i < 256; i++ {
					res[i] = byte(i)
				}
				return res
			}(),
		},
		{
			name:  "FPAQ_MixedFrequencies",
			input: []byte(strRepeat("L", 50) + strRepeat("M", 20) + strRepeat("N", 5) + strRepeat("O", 1) + strRepeat("L", 20)),
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Logf("Testing FPAQ Codec with pattern: %s (length %d)", tc.name, len(tc.input))

			bufferStream := internal.NewBufferStream()
			obs, err := bitstream.NewDefaultOutputBitStream(bufferStream, 16384)
			if err != nil {
				t.Fatalf("Failed to create OutputBitStream: %v", err)
			}

			encoder := getEncoder("FPAQ", obs, 8)
			if encoder == nil {
				t.Fatalf("Cannot create FPAQ encoder")
			}

			originalLength := len(tc.input)
			byteWritten, err := encoder.Write(tc.input)
			if err != nil {
				t.Fatalf("Error during FPAQ encoding: %v", err)
			}
			if byteWritten != originalLength {
				t.Fatalf("FPAQ Encoder.Write returned %d, expected %d", byteWritten, originalLength)
			}

			encoder.Dispose()
			if err := obs.Close(); err != nil {
				t.Fatalf("Error closing OutputBitStream for FPAQ: %v", err)
			}

			encodedLength := int((obs.Written() + 7) / 8)
			t.Logf("Original length: %d, Encoded length (FPAQ): %d", originalLength, encodedLength)

			if originalLength > 10 { // Only check for reasonable length inputs
				isPredictable := tc.name == "FPAQ_RepeatingPattern_LMN" ||
					tc.name == "FPAQ_AlternatingSymbols_STST" ||
					tc.name == "FPAQ_AllSame_W50" ||
					tc.name == "FPAQ_DistantRepetition_ABCDEFXABC"

				if isPredictable && encodedLength >= originalLength {
					t.Logf("Warning: Predictable pattern '%s' for FPAQ did not compress. Original: %d, Encoded: %d. This might be acceptable for some short patterns or specific FPAQ configurations.", tc.name, originalLength, encodedLength)
				}
			}

			ibs, err := bitstream.NewDefaultInputBitStream(bufferStream, 16384)
			if err != nil {
				t.Fatalf("Failed to create InputBitStream for FPAQ: %v", err)
			}

			decoder := getDecoder("FPAQ", ibs, 8)
			if decoder == nil {
				t.Fatalf("Cannot create FPAQ decoder")
			}

			decodedBytes := make([]byte, originalLength)
			if originalLength > 0 {
				bytesRead, err := decoder.Read(decodedBytes)
				if err != nil {
					t.Fatalf("Error during FPAQ decoding: %v", err)
				}
				if bytesRead != originalLength {
					t.Fatalf("FPAQ Decoder.Read returned %d, expected %d", bytesRead, originalLength)
				}
			}

			decoder.Dispose()
			if err := ibs.Close(); err != nil {
				t.Fatalf("Error closing InputBitStream for FPAQ: %v", err)
			}

			if !bytes.Equal(tc.input, decodedBytes) {
				t.Errorf("FPAQ: Decoded data does not match original for test case: %s.\nOriginal (len %d): %q\nDecoded  (len %d): %q",
					tc.name, len(tc.input), string(tc.input), len(decodedBytes), string(decodedBytes))
			}
		})
	}
}

func TestFPAQZeroDeclaredSize(t *testing.T) {
	const size = 1 << 20
	values := make([]byte, size)

	for i := range values {
		values[i] = byte((i * 17) & 0xFF)
	}

	bufferStream := internal.NewBufferStream()
	obs, err := bitstream.NewDefaultOutputBitStream(bufferStream, 16384)

	if err != nil {
		t.Fatalf("Failed to create OutputBitStream: %v", err)
	}

	encoder := getEncoder("FPAQ", obs, 8)

	if encoder == nil {
		t.Fatal("Cannot create FPAQ encoder")
	}

	written, err := encoder.Write(values)

	if err != nil {
		t.Fatalf("Error during FPAQ encoding: %v", err)
	}

	if written != len(values) {
		t.Fatalf("FPAQ Encoder.Write returned %d, expected %d", written, len(values))
	}

	encoder.Dispose()

	if err = obs.Close(); err != nil {
		t.Fatalf("Error closing OutputBitStream for FPAQ: %v", err)
	}

	encoded := make([]byte, bufferStream.Len())
	_, err = bufferStream.Read(encoded)

	if err != nil {
		t.Fatalf("Error reading encoded FPAQ payload: %v", err)
	}

	skip := fpaqVarIntLength(encoded)

	if skip <= 0 {
		t.Fatal("Could not parse FPAQ declared size")
	}

	mutated := make([]byte, 1+len(encoded)-skip)
	mutated[0] = 0
	copy(mutated[1:], encoded[skip:])
	ibs, err := bitstream.NewDefaultInputBitStream(internal.NewBufferStream(mutated), 16384)

	if err != nil {
		t.Fatalf("Failed to create InputBitStream for FPAQ: %v", err)
	}

	decoder := getDecoder("FPAQ", ibs, 8)

	if decoder == nil {
		t.Fatal("Cannot create FPAQ decoder")
	}

	decoded := make([]byte, len(values))
	read, err := decoder.Read(decoded)
	decoder.Dispose()

	if closeErr := ibs.Close(); closeErr != nil {
		t.Fatalf("Error closing InputBitStream for FPAQ: %v", closeErr)
	}

	if err == nil && read == len(values) {
		t.Fatal("Malformed zero-sized FPAQ payload was accepted")
	}
}

func TestCMEntropyBufferGrowth(t *testing.T) {
	const size = 1 << 20
	values := make([]byte, size)
	decoded := make([]byte, size)
	for i := range decoded {
		decoded[i] = 0xAA
	}

	bufferStream := internal.NewBufferStream()
	obs, err := bitstream.NewDefaultOutputBitStream(bufferStream, 1<<15)
	if err != nil {
		t.Fatalf("Failed to create OutputBitStream: %v", err)
	}

	encoder, err := NewCMEntropyEncoder(obs)
	if err != nil {
		t.Fatalf("Cannot create CMEntropyEncoder: %v", err)
	}

	written, err := encoder.Write(values)
	if err != nil || written != size {
		t.Fatalf("CMEntropyEncoder.Write returned (%d, %v), want (%d, nil)", written, err, size)
	}
	encoder.Dispose()
	if err = obs.Close(); err != nil {
		t.Fatalf("Error closing OutputBitStream: %v", err)
	}

	ibs, err := bitstream.NewDefaultInputBitStream(bufferStream, 1<<15)
	if err != nil {
		t.Fatalf("Failed to create InputBitStream: %v", err)
	}

	decoder, err := NewCMEntropyDecoder(ibs)
	if err != nil {
		t.Fatalf("Cannot create CMEntropyDecoder: %v", err)
	}

	read, err := decoder.Read(decoded)
	if err != nil || read != size {
		t.Fatalf("CMEntropyDecoder.Read returned (%d, %v), want (%d, nil)", read, err, size)
	}
	decoder.Dispose()
	if err = ibs.Close(); err != nil {
		t.Fatalf("Error closing InputBitStream: %v", err)
	}

	if !bytes.Equal(values, decoded) {
		t.Fatal("Mismatch in CM entropy buffer growth test")
	}
}

func TestBinaryEntropyZeroDeclaredSize(t *testing.T) {
	const size = 1 << 20
	values := make([]byte, size)

	bufferStream := internal.NewBufferStream()
	obs, err := bitstream.NewDefaultOutputBitStream(bufferStream, 16384)

	if err != nil {
		t.Fatalf("Failed to create OutputBitStream: %v", err)
	}

	encoder := getEncoder("CM", obs, 8)

	if encoder == nil {
		t.Fatal("Cannot create binary entropy encoder")
	}

	written, err := encoder.Write(values)

	if err != nil {
		t.Fatalf("Error during binary entropy encoding: %v", err)
	}

	if written != len(values) {
		t.Fatalf("Binary entropy encoder.Write returned %d, expected %d", written, len(values))
	}

	encoder.Dispose()

	if err = obs.Close(); err != nil {
		t.Fatalf("Error closing OutputBitStream for binary entropy codec: %v", err)
	}

	encoded := make([]byte, bufferStream.Len())
	_, err = bufferStream.Read(encoded)

	if err != nil {
		t.Fatalf("Error reading encoded binary entropy payload: %v", err)
	}

	skip := fpaqVarIntLength(encoded)

	if skip <= 0 {
		t.Fatal("Could not parse binary entropy declared size")
	}

	mutated := make([]byte, 1+len(encoded)-skip)
	mutated[0] = 0
	copy(mutated[1:], encoded[skip:])
	ibs, err := bitstream.NewDefaultInputBitStream(internal.NewBufferStream(mutated), 16384)

	if err != nil {
		t.Fatalf("Failed to create InputBitStream for binary entropy codec: %v", err)
	}

	decoder := getDecoder("CM", ibs, 8)

	if decoder == nil {
		t.Fatal("Cannot create binary entropy decoder")
	}

	decoded := make([]byte, len(values))
	read, err := decoder.Read(decoded)
	decoder.Dispose()

	if closeErr := ibs.Close(); closeErr != nil {
		t.Fatalf("Error closing InputBitStream for binary entropy codec: %v", closeErr)
	}

	if err == nil && read == len(values) {
		t.Fatal("Malformed zero-sized binary entropy payload was accepted")
	}
}

func TestTPAQCodecSpecificPatterns(t *testing.T) {
	type testCase struct {
		name  string
		input []byte
	}

	testCases := []testCase{
		{
			name:  "TPAQ_RepeatingPattern_XYZ",
			input: []byte(strRepeat("XYZ", 20)), // 60 bytes
		},
		{
			name:  "TPAQ_ChangingPattern_D30E30F30DD",
			input: []byte(strRepeat("D", 30) + strRepeat("E", 30) + strRepeat("F", 30) + "DD"),
		},
		{
			name:  "TPAQ_AlternatingSymbols_UVUV",
			input: []byte(strRepeat("UV", 30)), // 60 bytes
		},
		{
			name:  "TPAQ_AllSame_K50",
			input: []byte(strRepeat("K", 50)),
		},
		{
			name:  "TPAQ_AlmostAllSame_G50H1",
			input: []byte(strRepeat("G", 50) + "H"),
		},
		{
			name:  "TPAQ_SingleSymbol_Q",
			input: []byte("Q"),
		},
		{
			name:  "TPAQ_TwoDifferentSymbols_RS",
			input: []byte("RS"),
		},
		{
			name:  "TPAQ_TwoSameSymbols_TT",
			input: []byte("TT"),
		},
		{
			name:  "TPAQ_EmptyInput",
			input: []byte{},
		},
		{
			name:  "TPAQ_DistantRepetition_DEFGHIDEF",
			input: []byte(strRepeat("DEFGHIDEF", 5)), // e.g., DEFGHIDEFDEFGHIDEF...
		},
		{
			name: "TPAQ_AllByteValues",
			input: func() []byte {
				res := make([]byte, 256)
				for i := 0; i < 256; i++ {
					res[i] = byte(i)
				}
				return res
			}(),
		},
		{
			name:  "TPAQ_MixedFrequencies",
			input: []byte(strRepeat("X", 50) + strRepeat("Y", 20) + strRepeat("Z", 5) + strRepeat("W", 1) + strRepeat("X", 20)),
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Logf("Testing TPAQ Codec with pattern: %s (length %d)", tc.name, len(tc.input))

			bufferStream := internal.NewBufferStream()
			obs, err := bitstream.NewDefaultOutputBitStream(bufferStream, 16384)
			if err != nil {
				t.Fatalf("Failed to create OutputBitStream: %v", err)
			}

			encoder := getEncoder("TPAQ", obs, 8)
			if encoder == nil {
				t.Fatalf("Cannot create TPAQ encoder")
			}

			originalLength := len(tc.input)
			byteWritten, err := encoder.Write(tc.input)
			if err != nil {
				t.Fatalf("Error during TPAQ encoding: %v", err)
			}
			if byteWritten != originalLength {
				t.Fatalf("TPAQ Encoder.Write returned %d, expected %d", byteWritten, originalLength)
			}

			encoder.Dispose()
			if err := obs.Close(); err != nil {
				t.Fatalf("Error closing OutputBitStream for TPAQ: %v", err)
			}

			encodedLength := bufferStream.Len()
			t.Logf("Original length: %d, Encoded length (TPAQ): %d", originalLength, encodedLength)

			if originalLength > 10 {
				isPredictable := tc.name == "TPAQ_RepeatingPattern_XYZ" ||
					tc.name == "TPAQ_AlternatingSymbols_UVUV" ||
					tc.name == "TPAQ_AllSame_K50" ||
					tc.name == "TPAQ_DistantRepetition_DEFGHIDEF"

				if isPredictable && encodedLength >= originalLength {
					t.Logf("Warning: Predictable pattern '%s' for TPAQ did not compress. Original: %d, Encoded: %d. This might be acceptable for some short patterns or specific TPAQ configurations.", tc.name, originalLength, encodedLength)
				}
			}

			ibs, err := bitstream.NewDefaultInputBitStream(bufferStream, 16384)
			if err != nil {
				t.Fatalf("Failed to create InputBitStream for TPAQ: %v", err)
			}

			decoder := getDecoder("TPAQ", ibs, 8)
			if decoder == nil {
				t.Fatalf("Cannot create TPAQ decoder")
			}

			decodedBytes := make([]byte, originalLength)
			if originalLength > 0 {
				bytesRead, err := decoder.Read(decodedBytes)
				if err != nil {
					t.Fatalf("Error during TPAQ decoding: %v", err)
				}
				if bytesRead != originalLength {
					t.Fatalf("TPAQ Decoder.Read returned %d, expected %d", bytesRead, originalLength)
				}
			}

			decoder.Dispose()
			if err := ibs.Close(); err != nil {
				t.Fatalf("Error closing InputBitStream for TPAQ: %v", err)
			}

			if !bytes.Equal(tc.input, decodedBytes) {
				t.Errorf("TPAQ: Decoded data does not match original for test case: %s.\nOriginal (len %d): %q\nDecoded  (len %d): %q",
					tc.name, len(tc.input), string(tc.input), len(decodedBytes), string(decodedBytes))
			}
		})
	}
}

func TestANS0(t *testing.T) {
	if err := testEntropyCorrectness("ANS0", testing.Verbose()); err != nil {
		t.Error(err)
	}
}
func TestANS1(t *testing.T) {
	if err := testEntropyCorrectness("ANS1", testing.Verbose()); err != nil {
		t.Error(err)
	}
}

func TestANS1PackedThenFallback(t *testing.T) {
	const packedSize = 1 << 20
	const tailSize = 4099
	const marker = 0x12345678
	const unusedContext = 255
	// ANS1 scales the constructor's base chunk size by 256.
	const baseChunkSize = packedSize >> 8

	input := make([]byte, packedSize+tailSize)
	rng := rand.New(rand.NewSource(127))

	// The two chunks use disjoint sets of nonzero contexts.
	for i := range input[:packedSize] {
		input[i] = byte(128 + rng.Intn(64))
	}

	for i := packedSize; i < len(input); i++ {
		input[i] = byte(1 + rng.Intn(17))
	}

	buffer := internal.NewBufferStream()
	obs, err := bitstream.NewDefaultOutputBitStream(buffer, 16384)

	if err != nil {
		t.Fatal(err)
	}

	enc, err := NewANSRangeEncoder(obs, 1, baseChunkSize, 12)

	if err != nil {
		t.Fatal(err)
	}

	if n, err := enc.Write(input); err != nil || n != len(input) {
		t.Fatalf("encode returned (%d, %v), want %d bytes", n, err, len(input))
	}

	obs.WriteBits(marker, 32)

	if err := obs.Close(); err != nil {
		t.Fatal(err)
	}

	ibs, err := bitstream.NewDefaultInputBitStream(buffer, 16384)

	if err != nil {
		t.Fatal(err)
	}

	defer ibs.Close()
	dec, err := NewANSRangeDecoder(ibs, 1, baseChunkSize)

	if err != nil {
		t.Fatal(err)
	}

	decoded := make([]byte, len(input))

	if n, err := dec.Read(decoded); err != nil || n != len(input) {
		t.Fatalf("decode returned (%d, %v), want %d bytes", n, err, len(input))
	}

	if !bytes.Equal(input, decoded) {
		t.Fatal("ANS1 output differs across the packed/fallback chunk boundary")
	}

	if len(dec.packedEmptyContexts) != 256 || !dec.packedEmptyContexts[unusedContext] ||
		!dec.emptyContexts[unusedContext] || dec.symbols[unusedContext<<8].freq != (1<<11)-1 {
		t.Fatal("both table representations must initialize the unused context independently")
	}

	if got := ibs.ReadBits(32); got != marker {
		t.Fatalf("marker after ANS1 payload: got %#x, want %#x", got, marker)
	}
}

func TestANS1ImplicitContext(t *testing.T) {
	const size = 40
	alphabet := []int{1}

	// Exercise both freshly allocated tables and tables from an earlier chunk.
	for warm := 0; warm < 2; warm++ {
		bufferStream := internal.NewBufferStream()
		obs, err := bitstream.NewDefaultOutputBitStream(bufferStream, 16384)

		if err != nil {
			t.Fatalf("create output bitstream: %v", err)
		}

		previous := bytes.Repeat([]byte{1}, size)

		if warm != 0 {
			encoder, err := NewANSRangeEncoder(obs, 1)

			if err != nil {
				t.Fatalf("create ANS1 encoder: %v", err)
			}

			if written, err := encoder.Write(previous); err != nil || written != size {
				t.Fatalf("ANS1 warm-up encode returned (%d, %v), want (%d, nil)", written, err, size)
			}
		}

		// Context 0 emits 1; empty contexts implicitly emit 0.
		obs.WriteBits(0, 3) // log range = 8
		if _, err = EncodeAlphabet(obs, alphabet); err != nil {
			t.Fatalf("encode ANS1 context 0 alphabet: %v", err)
		}

		for i := 1; i < 256; i++ {
			if _, err = EncodeAlphabet(obs, nil); err != nil {
				t.Fatalf("encode ANS1 empty context %d alphabet: %v", i, err)
			}
		}

		WriteVarInt(obs, 8)

		for i := 0; i < 4; i++ {
			obs.WriteBits(1<<15, 32)
		}

		obs.WriteBits(0, 64)

		if err = obs.Close(); err != nil {
			t.Fatalf("close output bitstream: %v", err)
		}

		ibs, err := bitstream.NewDefaultInputBitStream(bufferStream, 16384)

		if err != nil {
			t.Fatalf("create input bitstream: %v", err)
		}

		decoder, err := NewANSRangeDecoder(ibs, 1)

		if err != nil {
			t.Fatalf("create ANS1 decoder: %v", err)
		}

		decoded := make([]byte, size)

		if warm != 0 {
			if read, err := decoder.Read(decoded); err != nil || read != size || !bytes.Equal(decoded, previous) {
				t.Fatalf("ANS1 warm-up decode returned (%d, %v), want (%d, nil)", read, err, size)
			}
		}

		if read, err := decoder.Read(decoded); err != nil || read != size {
			t.Fatalf("ANS1 implicit-context decode returned (%d, %v), want (%d, nil)", read, err, size)
		}

		for i := range decoded {
			if decoded[i] != byte(1-((i%(size/4))&1)) {
				t.Fatalf("ANS1 implicit-context output mismatch at byte %d: got %d", i, decoded[i])
			}
		}

		decoder.Dispose()
		if err = ibs.Close(); err != nil {
			t.Fatalf("close input bitstream: %v", err)
		}
	}
}

func TestRange(t *testing.T) {
	if err := testEntropyCorrectness("RANGE", testing.Verbose()); err != nil {
		t.Error(err)
	}
}
func TestFPAQ(t *testing.T) {
	if err := testEntropyCorrectness("FPAQ", testing.Verbose()); err != nil {
		t.Error(err)
	}
}
func TestCM(t *testing.T) {
	if err := testEntropyCorrectness("CM", testing.Verbose()); err != nil {
		t.Error(err)
	}
}
func TestTPAQ(t *testing.T) {
	// TPAQEncoder always emits the v8 payload header bit; v6/v7 decoding is covered by TestDecodeReferenceStreams.
	if err := testEntropyVersionCorrectness("TPAQ", 8, testing.Verbose()); err != nil {
		t.Error(err)
	}
}

func getEncoder(name string, obs kanzi.OutputBitStream, versions ...uint) kanzi.EntropyEncoder {
	ctx := make(map[string]any)
	ctx["entropy"] = name
	ctx["bsVersion"] = uint(6)
	if len(versions) != 0 {
		ctx["bsVersion"] = versions[0]
	}
	eType, _ := GetType(name)

	res, err := NewEntropyEncoder(obs, ctx, eType)

	if err != nil {
		panic(err.Error())
	}

	return res
}

func getDecoder(name string, ibs kanzi.InputBitStream, versions ...uint) kanzi.EntropyDecoder {
	ctx := make(map[string]any)
	ctx["entropy"] = name
	ctx["bsVersion"] = uint(6)
	if len(versions) != 0 {
		ctx["bsVersion"] = versions[0]
	}
	eType, _ := GetType(name)

	res, err := NewEntropyDecoder(ibs, ctx, eType)

	if err != nil {
		panic(err.Error())
	}

	return res
}

func testEntropyCorrectness(codecName string, verbose bool) error {
	for _, version := range []uint{6, 7, 8} {
		if err := testEntropyVersionCorrectness(codecName, version, verbose); err != nil {
			return fmt.Errorf("%s v%d seed=0x454E5452: %w", codecName, version, err)
		}
	}
	return nil
}

func testEntropyVersionCorrectness(codecName string, version uint, verbose bool) error {
	rng := rand.New(rand.NewSource(0x454E5452))

	type entropyTestCase struct {
		name  string
		input []byte
		// ii serves to preserve the old random generation logic for ii dependent cases
		// It's not strictly necessary if we generate all inputs directly, but helps map old default cases.
		ii int
	}

	generateRandomData := func(loop_ii int, size int) []byte {
		data := make([]byte, size)
		// This replicates the logic from the old 'default' case in the switch
		baseVal := 64 + 4*loop_ii
		randRange := 8*loop_ii + 1
		if randRange <= 0 { // prevent panic with rand.Intn if loop_ii is 0 or negative (not expected here)
			randRange = 1
		}
		for i := range data {
			data[i] = byte(baseVal + rng.Intn(randRange))
		}
		return data
	}

	testCases := []entropyTestCase{
		{name: "all_identical_40_bytes_of_2", input: func() []byte {
			v := make([]byte, 40)
			for i := range v {
				v[i] = byte(2)
			}
			return v
		}(), ii: 1},
		{name: "specific_sequence_16_bytes_ascii_like", input: []byte{0x3d, 0x4d, 0x54, 0x47, 0x5a, 0x36, 0x39, 0x26, 0x72, 0x6f, 0x6c, 0x65, 0x3d, 0x70, 0x72, 0x65}, ii: 2},
		{name: "specific_sequence_16_bytes_mixed", input: []byte{0, 0, 32, 15, 252, 16, 0, 16, 0, 7, 255, 252, 224, 0, 31, 255}, ii: 3},
		{name: "alternating_two_symbols_40_bytes", input: func() []byte {
			v := make([]byte, 40)
			for i := range v {
				v[i] = byte(2 + (i & 1))
			}
			return v
		}(), ii: 4},
		{name: "single_byte_42", input: []byte{42}, ii: 5},
		{name: "two_bytes_42_42", input: []byte{42, 42}, ii: 6},
		// Cases previously covered by 'default' (ii from 7 to 19)
		{name: "random_data_256_bytes_ii_7", input: generateRandomData(7, 256), ii: 7},
		{name: "random_data_256_bytes_ii_8", input: generateRandomData(8, 256), ii: 8},
		{name: "random_data_256_bytes_ii_9", input: generateRandomData(9, 256), ii: 9},
		{name: "random_data_256_bytes_ii_10", input: generateRandomData(10, 256), ii: 10},
		{name: "random_data_256_bytes_ii_11", input: generateRandomData(11, 256), ii: 11},
		{name: "random_data_256_bytes_ii_12", input: generateRandomData(12, 256), ii: 12},
		{name: "random_data_256_bytes_ii_13", input: generateRandomData(13, 256), ii: 13},
		{name: "random_data_256_bytes_ii_14", input: generateRandomData(14, 256), ii: 14},
		{name: "random_data_256_bytes_ii_15", input: generateRandomData(15, 256), ii: 15},
		{name: "random_data_256_bytes_ii_16", input: generateRandomData(16, 256), ii: 16},
		{name: "random_data_256_bytes_ii_17", input: generateRandomData(17, 256), ii: 17},
		{name: "random_data_256_bytes_ii_18", input: generateRandomData(18, 256), ii: 18},
		{name: "random_data_256_bytes_ii_19", input: generateRandomData(19, 256), ii: 19},
		// End of 'default' cases
		{name: "empty_input", input: []byte{}, ii: 20},
		{name: "all_256_byte_values", input: func() []byte {
			v := make([]byte, 256)
			for i := 0; i < 256; i++ {
				v[i] = byte(i)
			}
			return v
		}(), ii: 21},
		{name: "single_byte_repeated_1024_times_42", input: func() []byte {
			v := make([]byte, 1024)
			for i := 0; i < 1024; i++ {
				v[i] = byte(42)
			}
			return v
		}(), ii: 22},
		{name: "alternating_AB_1024_bytes", input: func() []byte {
			v := make([]byte, 1024)
			for i := 0; i < 1024; i++ {
				if i%2 == 0 {
					v[i] = byte('A')
				} else {
					v[i] = byte('B')
				}
			}
			return v
		}(), ii: 23},
		{name: "random_data_4096_bytes", input: func() []byte {
			v := make([]byte, 4096)
			for i := 0; i < 4096; i++ {
				v[i] = byte(rng.Intn(256))
			}
			return v
		}(), ii: 24},
		{name: "sparse_data_4096_bytes_mostly_zeros", input: func() []byte {
			v := make([]byte, 4096)
			for i := 1; i < 256; i++ {
				if i*16 < len(v) {
					v[i*16] = byte(i)
				}
			}
			return v
		}(), ii: 25},
	}

	// Test behavior
	for _, tc := range testCases {
		values := tc.input // Use tc.input as 'values' for minimal changes to core logic

		if verbose {
			fmt.Printf("\n\nTest %s (Codec: %s, original ii: %d)", tc.name, codecName, tc.ii)

			fmt.Printf("\nOriginal: \n")
			if len(values) > 0 {
				for i := range values {
					fmt.Printf("%d ", values[i])
				}
			} else {
				fmt.Printf("(empty)")
			}

			println()
			fmt.Printf("\nEncoded: \n")
		}
		bs := internal.NewBufferStream()
		obs, _ := bitstream.NewDefaultOutputBitStream(bs, 16384)
		//dbgbs, _ := bitstream.NewDebugOutputBitStream(obs, os.Stdout)
		//dbgbs.ShowByte(true)
		//dbgbs.Mark(true)
		//ec := getEncoder(codecName, dbgbs)
		ec := getEncoder(codecName, obs, version)

		if ec == nil {
			return errors.New("Cannot create entropy encoder")
		}

		if n, err := ec.Write(values); err != nil || n != len(values) {
			return fmt.Errorf("encode returned (%d, %v), want (%d, nil)", n, err, len(values))
		}

		ec.Dispose()
		obs.Close()
		//dbgbs.Close()

		if verbose {
			println()
			fmt.Printf("\nDecoded: \n")
		}
		ibs, _ := bitstream.NewDefaultInputBitStream(bs, 16384)
		decodeVersion := version
		if codecName == "FPAQ" || codecName == "CM" {
			// Even legacy encoder contexts must produce version 8 payloads.
			decodeVersion = 8
		}
		ed := getDecoder(codecName, ibs, decodeVersion)

		if ed == nil {
			return errors.New("Cannot create entropy decoder")
		}

		ok := true
		values2 := make([]byte, len(values))

		// For empty input, Read might not be called or might behave differently
		// depending on the encoder/decoder implementation.
		// The core idea is that encoding an empty slice and then decoding it
		// should result in an empty slice.
		if len(values) > 0 {
			if n, err := ed.Read(values2); err != nil || n != len(values2) {
				return fmt.Errorf("decode returned (%d, %v), want (%d, nil)", n, err, len(values2))
			}
		} else if len(values2) != 0 {
			// If input was empty, values2 should also be empty.
			// Some decoders might initialize values2, ensure it's reset or handled.
			// Alternatively, ensure Read handles 0-length buffer correctly.
			// For robustness, if values is empty, values2 should remain/be empty.
			// If Read was called and populated values2 for an empty input, that's a mismatch.
			// However, typical behavior is Read won't read anything if 0 bytes were encoded.
			// Let's assume Read handles it, but if not, values2 might need to be explicitly empty.
			// values2 = []byte{} // If Read doesn't handle it, this might be needed.
		}

		ed.Dispose()

		if len(values) > 0 {
			for i := range values2 {
				if verbose {
					fmt.Printf("%v ", values2[i])
				}

				if values[i] != values2[i] {
					ok = false
				}
			}
		} else if len(values2) != 0 {
			// If original was empty, decoded should be empty too.
			return errors.New("(decoded non-empty for empty input)")
		}

		if ok == true {
			if verbose {
				fmt.Printf("\nIdentical")
			}
		} else {
			if verbose {
				fmt.Printf("\n! *** Different *** !")
			}

			return errors.New("Input and inverse are different")
		}

		ibs.Close()
		bs.Close()

		if verbose {
			println()
		}
	}

	return nil // Error type remains error, but return nil for success
}

// Helper function to repeat string for test data generation (similar to strings.Repeat)
func strRepeat(s string, count int) string {
	if count <= 0 {
		return ""
	}
	var res []byte
	for i := 0; i < count; i++ {
		res = append(res, s...)
	}
	return string(res)
}

func TestCMCodecSpecificPatterns(t *testing.T) {
	type testCase struct {
		name  string
		input []byte
	}

	// strRepeat is now a global helper function

	testCases := []testCase{
		{
			name: "RepeatingPattern_ABC",
			// Longer to give CM more context and see better compression. CM uses a rolling context.
			input: []byte(strRepeat("ABC", 20)), // "ABCABC...ABC" (60 bytes)
		},
		{
			name: "ChangingPattern_A30B30C30AA",
			// Tests adaptation to new statistics then re-adaptation to old ones.
			input: []byte(strRepeat("A", 30) + strRepeat("B", 30) + strRepeat("C", 30) + "AA"),
		},
		{
			name:  "AlternatingSymbols_ABAB",
			input: []byte(strRepeat("AB", 30)), // "ABAB...AB" (60 bytes)
		},
		{
			name:  "AllSame_Z50",
			input: []byte(strRepeat("Z", 50)),
		},
		{
			name: "AlmostAllSame_A50B1",
			// Tests how a single different byte affects compression after a long same-byte run.
			input: []byte(strRepeat("A", 50) + "B"),
		},
		{
			name:  "SingleSymbol",
			input: []byte("X"),
		},
		{
			name:  "TwoDifferentSymbols", // More descriptive
			input: []byte("XY"),
		},
		{
			name:  "TwoSameSymbols",
			input: []byte("XX"),
		},
		{
			name:  "EmptyInput",
			input: []byte{},
		},
		{
			// A pattern that might be tricky if context depth is small
			name:  "DistantRepetition_ABCAXYZABC",
			input: []byte("ABCAXYZABCAXYZABCAXYZABCAXYZ"),
		},
		{
			// Test with all 256 byte values, somewhat random but fixed
			name: "AllByteValues",
			input: func() []byte {
				res := make([]byte, 256)
				for i := 0; i < 256; i++ {
					res[i] = byte(i)
				}
				return res
			}(),
		},
		{
			// Test with a mix of high and low frequency symbols
			name:  "MixedFrequencies",
			input: []byte(strRepeat("A", 50) + strRepeat("B", 20) + strRepeat("C", 5) + strRepeat("D", 1) + strRepeat("A", 20)),
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Logf("Testing CM Codec with pattern: %s (length %d)", tc.name, len(tc.input))

			bufferStream := internal.NewBufferStream()
			obs, err := bitstream.NewDefaultOutputBitStream(bufferStream, 16384)
			if err != nil {
				t.Fatalf("Failed to create OutputBitStream: %v", err)
			}

			encoder := getEncoder("CM", obs, 8)
			if encoder == nil {
				t.Fatalf("Cannot create CM encoder")
			}

			originalLength := len(tc.input)
			byteWritten, err := encoder.Write(tc.input)
			if err != nil {
				t.Fatalf("Error during encoding: %v", err)
			}
			if byteWritten != originalLength {
				t.Fatalf("Encoder.Write returned %d, expected %d", byteWritten, originalLength)
			}

			encoder.Dispose()
			// It's critical to Close the OutputBitStream to flush any buffered bits to the underlying stream.
			if err := obs.Close(); err != nil {
				t.Fatalf("Error closing OutputBitStream: %v", err)
			}

			encodedLength := bufferStream.Len()
			t.Logf("Original length: %d, Encoded length: %d", originalLength, encodedLength)

			// Soft check for compression on predictable patterns
			// Allow for some overhead, especially for short inputs.
			// For CM, highly predictable patterns should generally compress.
			if originalLength > 10 { // Only check for reasonable length inputs
				isPredictable := tc.name == "RepeatingPattern_ABC" ||
					tc.name == "AlternatingSymbols_ABAB" ||
					tc.name == "AllSame_Z50" ||
					tc.name == "DistantRepetition_ABCAXYZABC"

				if isPredictable && encodedLength >= originalLength {
					t.Logf("Warning: Predictable pattern '%s' did not compress. Original: %d, Encoded: %d. This might be acceptable for some short patterns or specific CM configurations.", tc.name, originalLength, encodedLength)
				}
				if tc.name == "AllByteValues" && encodedLength < originalLength {
					t.Logf("Info: 'AllByteValues' (random-like) compressed from %d to %d. This is good.", originalLength, encodedLength)
				}
			}

			// Prepare for decoding
			ibs, err := bitstream.NewDefaultInputBitStream(bufferStream, 16384)
			if err != nil {
				t.Fatalf("Failed to create InputBitStream: %v", err)
			}

			decoder := getDecoder("CM", ibs, 8)
			if decoder == nil {
				t.Fatalf("Cannot create CM decoder")
			}

			decodedBytes := make([]byte, originalLength)
			if originalLength > 0 {
				bytesRead, err := decoder.Read(decodedBytes)
				if err != nil {
					t.Fatalf("Error during decoding: %v", err)
				}
				if bytesRead != originalLength {
					t.Fatalf("Decoder.Read returned %d, expected %d", bytesRead, originalLength)
				}
			} else {
				// For 0 length input, Read shouldn't be called with a non-empty buffer,
				// or if it is, it should read 0 bytes and not error.
				// The current make([]byte, 0) handles this.
				// If Read were called, it should return 0.
			}

			decoder.Dispose()
			if err := ibs.Close(); err != nil { // Input stream should also be closed
				t.Fatalf("Error closing InputBitStream: %v", err)
			}

			// Verify
			if !bytes.Equal(tc.input, decodedBytes) {
				t.Errorf("Decoded data does not match original for test case: %s.\nOriginal (len %d): %q\nDecoded  (len %d): %q",
					tc.name, len(tc.input), string(tc.input), len(decodedBytes), string(decodedBytes))
				// For very long strings, you might not want to print the full content.
				// Consider printing lengths and first/last N bytes if mismatch.
			}
		})
	}
}
