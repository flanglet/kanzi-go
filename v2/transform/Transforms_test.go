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
	"bytes" // Added for bytes.Repeat and bytes.Equal
	"encoding/binary"
	"fmt"
	"math/rand"
	"testing"

	kanzi "github.com/flanglet/kanzi-go/v2"
)

// Keep this aligned with the active stream format. Pending v8 codecs and their
// tests must advance together; v8-only assertions do not apply to v7 releases.
const transformTestBitstreamVersion = uint(8)

// transformTestCase holds data for a single test case for testTransformCorrectness.
type transformTestCase struct {
	name        string
	inputData   []byte
	rng         int    // Specific rng value for this test case, if different from default.
	skip        bool   // Flag to skip this test case if necessary
	expectation string // "success", "reject", or "" for data-dependent selection
}

// specificTransformTestCase holds data for specific codec tests.
type specificTransformTestCase struct {
	name        string
	transformID string // e.g., "LZ", "RLT"
	input       []byte
	description string // What this test case is trying to achieve
}

func getTransform(name string) (kanzi.ByteTransform, error) {
	ctx := make(map[string]any)
	ctx["transform"] = name
	ctx["bsVersion"] = transformTestBitstreamVersion

	switch name {
	case "LZ":
		ctx["lz"] = LZ_TYPE
		res, err := NewLZCodecWithCtx(&ctx)
		return res, err
	case "LZX":
		ctx["lz"] = LZX_TYPE
		res, err := NewLZCodecWithCtx(&ctx)
		return res, err
	case "LZF":
		ctx["lz"] = LZF_TYPE
		res, err := NewLZCodecWithCtx(&ctx)
		return res, err
	case "LZP":
		ctx["lz"] = LZP_TYPE
		res, err := NewLZCodecWithCtx(&ctx)
		return res, err
	case "LZPX":
		ctx["lz"] = LZPX_TYPE
		res, err := NewLZCodecWithCtx(&ctx)
		return res, err
	case "ALIAS":
		res, err := NewAliasCodecWithCtx(&ctx)
		return res, err
	case "NONE":
		res, err := NewNullTransformWithCtx(&ctx)
		return res, err
	case "FRZRLT":
		return NewFRZRLTWithCtx(&ctx)
	case "ZRLT":
		res, err := NewZRLTWithCtx(&ctx)
		return res, err
	case "RLT":
		res, err := NewRLTWithCtx(&ctx)
		return res, err
	case "SRT":
		res, err := NewSRTWithCtx(&ctx)
		return res, err
	case "ROLZ", "ROLZX":
		res, err := NewROLZCodecWithCtx(&ctx)
		return res, err
	case "RANK":
		res, err := NewSBRT(SBRT_MODE_RANK)
		return res, err
	case "MTFT":
		res, err := NewSBRT(SBRT_MODE_MTF)
		return res, err
	case "MM":
		res, err := NewFSDCodecWithCtx(&ctx)
		return res, err
	case "EXE":
		res, err := NewEXECodecWithCtx(&ctx)
		return res, err
	case "TEXT":
		res, err := NewTextCodecWithCtx(&ctx)
		return res, err
	case "UTF":
		res, err := NewUTFCodecWithCtx(&ctx)
		return res, err
	default:
		panic(fmt.Errorf("No such transform: '%s'", name))
	}
}

// Generic Tests (using testTransformCorrectness)
func TestLZ(t *testing.T)        { testTransformCorrectness("LZ", t) }
func TestLZX(t *testing.T)       { testTransformCorrectness("LZX", t) }
func TestLZP(t *testing.T)       { testTransformCorrectness("LZP", t) }
func TestLZF(t *testing.T)       { testLZFRoundTrip(t) }
func TestROLZ(t *testing.T)      { testTransformCorrectness("ROLZ", t) }
func TestROLZX(t *testing.T)     { testTransformCorrectness("ROLZX", t) }
func TestCopy(t *testing.T)      { testTransformCorrectness("NONE", t) }
func TestAlias(t *testing.T)     { testTransformCorrectness("ALIAS", t) }
func TestZRLT(t *testing.T)      { testTransformCorrectness("ZRLT", t) }
func TestRLT(t *testing.T)       { testTransformCorrectness("RLT", t) }
func TestSRT(t *testing.T)       { testTransformCorrectness("SRT", t) }
func TestMM(t *testing.T)        { testTransformCorrectness("MM", t) }
func TestRank(t *testing.T)      { testTransformCorrectness("RANK", t) }
func TestMTFT(t *testing.T)      { testTransformCorrectness("MTFT", t) }
func TestEXECodec(t *testing.T)  { testTransformCorrectness("EXE", t) }
func TestTextCodec(t *testing.T) { testTransformCorrectness("TEXT", t) }
func TestUTFCodec(t *testing.T)  { testTransformCorrectness("UTF", t) }

func TestFSDBucketedRoundTrip(t *testing.T) {
	const dist = 4
	const bucketLength = 1 << 15
	const size = 2 * dist * bucketLength
	data := make([]byte, size)

	for lane := range dist {
		value := lane*37 + 17

		for sample := range size / dist {
			data[sample*dist+lane] = byte(value)

			if (sample*17+lane*13)%5 == 0 {
				value++
			}
		}
	}

	ctx := map[string]any{"bsVersion": uint(7)}
	codec, err := NewFSDCodecWithCtx(&ctx)

	if err != nil {
		t.Fatalf("create FSD codec: %v", err)
	}

	encoded := make([]byte, codec.MaxEncodedLen(size))
	read, written, err := codec.Forward(data, encoded)

	if err != nil {
		t.Fatalf("FSD forward: %v", err)
	}

	if read != uint(size) || written != uint(size+2) {
		t.Fatalf("unexpected FSD forward result: read=%d written=%d", read, written)
	}

	if encoded[1] != dist || encoded[0]&2 == 0 {
		t.Fatalf("invalid bucketed FSD header: mode=%d distance=%d", encoded[0], encoded[1])
	}

	outputIndex := 2 + dist
	tileLength := dist * bucketLength

	for tileStart := 0; tileStart < size; tileStart += tileLength {
		tileEnd := min(tileStart+tileLength, size)

		for lane := range dist {
			firstPos := tileStart + lane

			if tileStart == 0 {
				firstPos += dist
			}

			for pos := firstPos; pos < tileEnd; pos += dist {
				var expected byte

				if encoded[0]&1 == 0 {
					residual := uint8(int32(data[pos]) - int32(data[pos-dist]))
					zigzag := uint32(residual) << 1

					if residual&0x80 != 0 {
						zigzag = (uint32(256)-uint32(residual))<<1 - 1
					}

					expected = byte(zigzag)
				} else {
					expected = data[pos] ^ data[pos-dist]
				}

				if encoded[outputIndex] != expected {
					t.Fatalf("bucketed FSD output order mismatch at %d", outputIndex)
				}

				outputIndex++
			}
		}
	}

	if outputIndex != int(written) {
		t.Fatalf("bucketed FSD output length mismatch: got=%d want=%d", outputIndex, written)
	}

	decoded := make([]byte, size)
	read, decodedSize, err := codec.Inverse(encoded[:int(written)], decoded)

	if err != nil {
		t.Fatalf("FSD inverse: %v", err)
	}

	if read != written || decodedSize != uint(size) || !bytes.Equal(data, decoded) {
		t.Fatal("bucketed FSD round trip mismatch")
	}
}

func TestFSDLegacyInverse(t *testing.T) {
	encoded := []byte{0, 2, 10, 20, 2, 3, 0, 2}
	expected := []byte{10, 20, 11, 18, 11, 19}
	ctx := map[string]any{"bsVersion": uint(6)}
	codec, err := NewFSDCodecWithCtx(&ctx)

	if err != nil {
		t.Fatalf("create FSD codec: %v", err)
	}

	decoded := make([]byte, len(expected))
	read, written, err := codec.Inverse(encoded, decoded)

	if err != nil {
		t.Fatalf("FSD legacy inverse: %v", err)
	}

	if read != uint(len(encoded)) || written != uint(len(expected)) || !bytes.Equal(decoded, expected) {
		t.Fatal("FSD legacy inverse mismatch")
	}
}

func TestInverseMalformedInput(t *testing.T) {
	tests := []struct {
		name      string
		transform kanzi.ByteTransform
		src       []byte
		dst       []byte
	}{
		{"RLT missing initial literal", &RLT{}, []byte{0}, make([]byte, 8)},
		{"RLT incomplete escaped literal", &RLT{}, []byte{0, 0}, make([]byte, 8)},
		{"SRT truncated header", &SRT{}, []byte{0x80}, make([]byte, 8)},
		{"Alias truncated one-symbol header", &AliasCodec{}, []byte{255, 0}, make([]byte, 8)},
		{"Alias packed output too large", &AliasCodec{}, []byte{252, 1, 2, 3, 4, 3, 1, 2, 3}, make([]byte, 1)},
		{"Alias truncated digram header", &AliasCodec{}, []byte{16, 0}, make([]byte, 8)},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			defer func() {
				if recovered := recover(); recovered != nil {
					t.Fatalf("inverse panicked: %v", recovered)
				}
			}()

			_, _, err := test.transform.Inverse(test.src, test.dst)

			if err == nil {
				t.Fatal("expected an error for malformed input")
			}
		})
	}

	t.Run("SRT inconsistent frequency table", func(t *testing.T) {
		encoded := make([]byte, 257+1024)
		encoded[0] = 0xFF // frequency[0] = 1023
		encoded[1] = 0x07
		encoded[2] = 2 // frequency[1] = 2
		encoded[257+1] = 1
		encoded[257+1023] = 1

		input := append([]byte(nil), encoded...)
		dst := bytes.Repeat([]byte{0x7E}, 1024)
		_, _, err := (&SRT{}).Inverse(input, dst)

		if err == nil {
			t.Fatal("expected an error for an inconsistent frequency table")
		}
	})

	t.Run("ROLZX truncated arithmetic stream", func(t *testing.T) {
		encoded := []byte{0x00, 0x00, 0x02, 0x00, 0x00, 0x00, 0x7F,
			0xB1, 0x47, 0x07, 0x91, 0x2F, 0xBF}
		dst := bytes.Repeat([]byte{0x7E}, 512)
		codec, err := NewROLZCodecWithFlag(true)

		if err != nil {
			t.Fatalf("failed to create ROLZX codec: %v", err)
		}

		_, _, err = codec.Inverse(encoded, dst)

		if err == nil {
			t.Fatal("expected an error for a truncated arithmetic stream")
		}
	})

	t.Run("TextCodec truncated dictionary sequences", func(t *testing.T) {
		encoded := [][]byte{{0x00, 0x0F}, {0x10, 0x0F}}
		codec, err := NewTextCodec()

		if err != nil {
			t.Fatalf("failed to create text codec: %v", err)
		}

		for _, stream := range encoded {
			dst := bytes.Repeat([]byte{0x7E}, 16)
			_, _, err = codec.Inverse(stream, dst)

			if err == nil {
				t.Fatal("expected an error for a truncated dictionary sequence")
			}
		}
	})
}

func TestTransformInvalidContextTypes(t *testing.T) {
	src := make([]byte, 1024)
	rltDataTypeCtx := map[string]any{"dataType": "invalid"}
	rltDataType, _ := NewRLTWithCtx(&rltDataTypeCtx)
	rltEntropyCtx := map[string]any{"entropy": 42}
	rltEntropy, _ := NewRLTWithCtx(&rltEntropyCtx)
	aliasCtx := map[string]any{"dataType": "invalid"}
	alias, _ := NewAliasCodecWithCtx(&aliasCtx)

	tests := []struct {
		name      string
		transform kanzi.ByteTransform
		dst       []byte
	}{
		{"RLT invalid data type", rltDataType, make([]byte, rltDataType.MaxEncodedLen(len(src)))},
		{"RLT invalid entropy type", rltEntropy, make([]byte, rltEntropy.MaxEncodedLen(len(src)))},
		{"Alias invalid data type", alias, make([]byte, alias.MaxEncodedLen(len(src)))},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			defer func() {
				if recovered := recover(); recovered != nil {
					t.Fatalf("forward panicked: %v", recovered)
				}
			}()

			_, _, err := test.transform.Forward(src, test.dst)

			if err == nil {
				t.Fatal("expected an error for an invalid context value")
			}
		})
	}
}

func TestTextCodecSelfDescribing(t *testing.T) {
	sample := bytes.Repeat([]byte("The quick brown fox jumps over the lazy dog. Text compression works best on repeated natural language content.\n"), 32)

	for encType := 1; encType <= 2; encType++ {
		encCtx := make(map[string]any)
		encCtx["textcodec"] = encType
		encCtx["bsVersion"] = uint(7)
		encCtx["blockSize"] = uint(len(sample))
		encoder, err := NewTextCodecWithCtx(&encCtx)

		if err != nil {
			t.Fatalf("encoder init failed for codec %d: %v", encType, err)
		}

		encoded := make([]byte, encoder.MaxEncodedLen(len(sample)))
		read, written, err := encoder.Forward(sample, encoded)

		if err != nil {
			t.Fatalf("encode failed for codec %d: %v", encType, err)
		}

		if int(read) != len(sample) || written == 0 {
			t.Fatalf("unexpected encode result for codec %d: read=%d written=%d", encType, read, written)
		}

		gotType := 1

		if encoded[0]&_TC_MASK_TEXT_CODEC != 0 {
			gotType = 2
		}

		if gotType != encType {
			t.Fatalf("invalid codec selector in header: got %d want %d", gotType, encType)
		}

		decCtx := make(map[string]any)
		decCtx["textcodec"] = 3 - encType
		decCtx["bsVersion"] = uint(7)
		decoder, err := NewTextCodecWithCtx(&decCtx)

		if err != nil {
			t.Fatalf("decoder init failed for codec %d: %v", encType, err)
		}

		decoded := make([]byte, len(sample))
		encodedSize := written
		read, written, err = decoder.Inverse(encoded[:encodedSize], decoded)

		if err != nil {
			t.Fatalf("decode failed for codec %d: %v", encType, err)
		}

		if int(read) != len(encoded[:encodedSize]) {
			t.Fatalf("unexpected decoded input length for codec %d: %d", encType, read)
		}

		if int(written) != len(sample) || !bytes.Equal(sample, decoded[:written]) {
			t.Fatalf("round-trip mismatch for codec %d", encType)
		}
	}

	// Verify TextCodec2 v8 expanded 2-byte index range (0xC0..0xEF, indices 8255..12350)
	// vs v7 (where 0xE0..0xEF is rejected and indices >= 8255 use 3 bytes).
	{
		var vocab bytes.Buffer
		vocab.Grow(1024 * 256)

		// Repeat enough times for both versions to clear the 6.25% reduction threshold.
		for range 2 {
			for w := range 18000 {
				var word [7]byte
				n := w
				for k := range 5 {
					word[k] = byte('a' + (n % 26))
					n /= 26
				}
				if (w & 7) == 7 {
					word[5] = '.'
				} else {
					word[5] = ','
				}
				if (w & 15) == 15 {
					word[6] = '\n'
				} else {
					word[6] = ' '
				}
				vocab.Write(word[:])
			}
		}

		src := vocab.Bytes()

		versions := []uint{7}
		if transformTestBitstreamVersion >= 8 {
			versions = append(versions, 8)
		}
		encoded := make(map[uint][]byte)
		for _, version := range versions {
			ctx := map[string]any{"textcodec": 2, "bsVersion": version, "blockSize": uint(4 * 1024 * 1024)}
			codec, err := NewTextCodecWithCtx(&ctx)
			if err != nil {
				t.Fatalf("TextCodec2 v%d init failed: %v", version, err)
			}
			out := make([]byte, codec.MaxEncodedLen(len(src)))
			read, written, err := codec.Forward(src, out)
			if err != nil || read != uint(len(src)) {
				t.Fatalf("TextCodec2 v%d forward: read=%d err=%v", version, read, err)
			}
			encoded[version] = out[:written]
			decoded := make([]byte, len(src))
			n, m, err := codec.Inverse(encoded[version], decoded)
			if err != nil || n != written || m != uint(len(src)) || !bytes.Equal(src, decoded) {
				t.Fatalf("TextCodec2 v%d large-vocabulary round-trip: read=%d written=%d err=%v", version, n, m, err)
			}
		}
		if transformTestBitstreamVersion >= 8 {
			if len(encoded[8]) >= len(encoded[7]) {
				t.Fatalf("TextCodec2 v8 did not use 2-byte 0xE0..0xEF range (%d vs %d)", len(encoded[8]), len(encoded[7]))
			}
			ctx7 := map[string]any{"textcodec": 2, "bsVersion": uint(7)}
			decoder7, err := NewTextCodecWithCtx(&ctx7)
			if err != nil {
				t.Fatal(err)
			}
			if _, _, err := decoder7.Inverse(encoded[8], make([]byte, len(src))); err == nil {
				t.Fatal("TextCodec2 v7 decoder should reject 0xE0..0xEF word index byte")
			}
		}
	}

	// Verify TextCodec1 v7 and v8 round-trips across 1-byte, 2-byte, and 3-byte
	// word indices (both exact-case and flipped-case) and all 6 literal escape bytes.
	{
		var vocab bytes.Buffer
		vocab.Grow(1024 * 256)
		escChars := [6]byte{0x0E, 0x0F, 0x1C, 0x1D, 0x1E, 0x1F}

		// TextCodec1 needs an extra repetition to offset its longer word indices and clear 6.25%.
		for pass := range 3 {
			for w := range 22000 {
				var word [7]byte
				n := w
				for k := range 5 {
					word[k] = byte('a' + (n % 26))
					n /= 26
				}
				if pass == 1 && (w&1) != 0 {
					word[0] -= 'a' - 'A'
				}
				if (w & 31) == 0 {
					word[5] = escChars[(w>>5)%6]
				} else {
					word[5] = ','
				}
				if (w & 15) == 15 {
					word[6] = '\n'
				} else {
					word[6] = ' '
				}
				vocab.Write(word[:])
			}
		}

		src := vocab.Bytes()

		for ver := uint(7); ver <= transformTestBitstreamVersion; ver++ {
			ctx := map[string]any{"textcodec": 1, "bsVersion": ver, "blockSize": uint(4 * 1024 * 1024)}
			codec, err := NewTextCodecWithCtx(&ctx)
			if err != nil {
				t.Fatalf("TextCodec1 v%d init failed: %v", ver, err)
			}

			out := make([]byte, codec.MaxEncodedLen(len(src)))
			_, written, err := codec.Forward(src, out)
			if err != nil {
				t.Fatalf("TextCodec1 v%d large-vocabulary forward failed: %v", ver, err)
			}

			dec := make([]byte, len(src))
			if _, w, err := codec.Inverse(out[:written], dec); err != nil || int(w) != len(src) || !bytes.Equal(src, dec) {
				t.Fatalf("TextCodec1 v%d large-vocabulary round-trip failed: %v", ver, err)
			}
		}

		// A single pass of unique words has < 6.25% reduction and must be rejected cleanly.
		onePass := src[:len(src)/3]

		for encType := 1; encType <= 2; encType++ {
			ctx := map[string]any{"textcodec": encType, "bsVersion": uint(8), "blockSize": uint(len(onePass))}
			codec, err := NewTextCodecWithCtx(&ctx)
			if err != nil {
				t.Fatalf("TextCodec%d init failed: %v", encType, err)
			}

			out := make([]byte, codec.MaxEncodedLen(len(onePass)))
			if _, _, err = codec.Forward(onePass, out); err == nil {
				t.Fatalf("TextCodec%d should reject block with < 6.25%% reduction", encType)
			}

			if _, hasDataType := ctx["dataType"]; hasDataType {
				t.Fatalf("rejected TextCodec%d forward should not mark dataType as DT_TEXT", encType)
			}
		}
	}
}

func TestROLZInverseLiteralOnlyChunkAfterCompressedChunk(t *testing.T) {
	input := bytes.Repeat([]byte{'A'}, _ROLZ_CHUNK_SIZE)

	for i := range 64 {
		input = append(input, byte(i))
	}

	input = append(input, 0xCA, 0xFE, 0xBA, 0xBE)
	fwdTransform, err := getTransform("ROLZ")

	if err != nil {
		t.Fatalf("create ROLZ transform: %v", err)
	}

	output := make([]byte, fwdTransform.MaxEncodedLen(len(input)))
	_, encoded, err := fwdTransform.Forward(input, output)

	if err != nil {
		t.Fatalf("forward ROLZ: %v", err)
	}

	invTransform, err := getTransform("ROLZ")

	if err != nil {
		t.Fatalf("create inverse ROLZ transform: %v", err)
	}

	reverse := make([]byte, len(input))
	_, decoded, err := invTransform.Inverse(output[:encoded], reverse)

	if err != nil {
		t.Fatalf("inverse ROLZ: %v", err)
	}

	if decoded != uint(len(input)) {
		t.Fatalf("decoded length=%d, want %d", decoded, len(input))
	}

	if bytes.Equal(reverse, input) == false {
		t.Fatal("ROLZ inverse mismatch across chunk boundary")
	}
}

// ROLZX detects ACGT as DNA and hashes 8 bytes (getKey2); the DNA branch must read
// backward (delta=8) and tag the block (flags|=4), else it overran the buffer near
// the chunk end. Mirrors rolzCodec1 and the C++/Java references.
func TestROLZXDNARoundTrip(t *testing.T) {
	acgt := []byte("ACGT")

	for _, size := range []int{_ROLZ_MIN_BLOCK_SIZE, 65, 70, 128, 256, 1024, 4096, 70000} {
		t.Run(fmt.Sprintf("size%d", size), func(t *testing.T) {
			input := make([]byte, size)
			for i := range input {
				input[i] = acgt[i&3]
			}

			fwd, err := getTransform("ROLZX")
			if err != nil {
				t.Fatalf("create ROLZX transform: %v", err)
			}

			output := make([]byte, fwd.MaxEncodedLen(size))
			var dstIdx uint

			func() {
				defer func() {
					if r := recover(); r != nil {
						t.Fatalf("ROLZX forward panicked on DNA data (size=%d): %v", size, r)
					}
				}()
				_, dstIdx, err = fwd.Forward(input, output)
			}()

			if err != nil {
				t.Fatalf("forward ROLZX on DNA data (size=%d): %v", size, err)
			}

			if output[4]&0x0E != 4 {
				t.Fatalf("data not tagged as DNA: header flags=%#x", output[4])
			}

			inv, err := getTransform("ROLZX")
			if err != nil {
				t.Fatalf("create inverse ROLZX transform: %v", err)
			}

			reverse := make([]byte, size)
			_, decoded, err := inv.Inverse(output[:dstIdx], reverse)

			if err != nil {
				t.Fatalf("inverse ROLZX on DNA data (size=%d): %v", size, err)
			}

			if decoded != uint(size) || bytes.Equal(input, reverse) == false {
				t.Fatalf("ROLZX DNA round-trip mismatch at size %d (decoded %d)", size, decoded)
			}
		})
	}
}

func TestROLZIncompressibleRejectsCleanly(t *testing.T) {
	raw := make([]byte, 700)
	s := uint32(0x12345678)

	for i := range raw {
		s = s*1664525 + 1013904223
		raw[i] = byte(s >> 24)
	}

	for _, name := range []string{"ROLZ", "ROLZX"} {
		for length := 648; length <= 660; length++ {
			fwd, err := getTransform(name)
			if err != nil {
				t.Fatalf("create %s transform: %v", name, err)
			}

			dst := make([]byte, fwd.MaxEncodedLen(length))
			if _, _, err := fwd.Forward(raw[:length], dst); err == nil {
				t.Fatalf("%s forward unexpectedly succeeded on incompressible block (len=%d)", name, length)
			}
		}
	}
}

// generateTransformTestCases creates the suite of generic test cases.
func generateTransformTestCases(transformName string) []transformTestCase {
	rng := rand.New(rand.NewSource(0x4B414E5A)) // Fixed seed for reproducible cases.
	testCases := []transformTestCase{}
	defaultRng := 256

	testCases = append(testCases, transformTestCase{name: "EmptyInput", inputData: []byte{}, rng: defaultRng})
	testCases = append(testCases, transformTestCase{name: "SingleByteA", inputData: []byte{'A'}, rng: defaultRng})
	testCases = append(testCases, transformTestCase{name: "TwoIdenticalBytesAA", inputData: []byte{'A', 'A'}, rng: defaultRng})
	testCases = append(testCases, transformTestCase{name: "TwoDifferentBytesAB", inputData: []byte{'A', 'B'}, rng: defaultRng})

	allByteValues := make([]byte, 256)
	for i := range 256 {
		allByteValues[i] = byte(i)
	}
	testCases = append(testCases, transformTestCase{name: "All256ByteValues", inputData: allByteValues, rng: defaultRng})

	testCases = append(testCases, transformTestCase{
		name:      "Original_SpecificSequence_0",
		inputData: []byte{0, 1, 2, 2, 2, 2, 7, 9, 9, 16, 16, 16, 1, 3, 3, 3, 3, 3, 3, 3, 3, 3, 3, 3, 3, 3, 3, 3, 3, 3, 3, 3},
		rng:       defaultRng,
	})

	input1 := make([]byte, 80000)
	for i := range input1 {
		input1[i] = 8
	}
	input1[0] = 1
	testCases = append(testCases, transformTestCase{name: "Original_AllEights_OneOne_80k_1", inputData: input1, rng: defaultRng})
	testCases = append(testCases, transformTestCase{name: "Original_ShortRepeats_2", inputData: []byte{0, 0, 1, 1, 2, 2, 2, 2, 2, 2, 2, 3, 3, 3}, rng: defaultRng})

	for i := 3; i < 6; i++ {
		size := 1 << uint(i+6)
		input := make([]byte, size)
		currentRng := 100
		if transformName == "ZRLT" {
			currentRng = 5
		}
		for j := range input {
			val := byte(rng.Intn(currentRng))
			if val >= 33 {
				val = 0
			}
			input[j] = val
		}
		testCases = append(testCases, transformTestCase{name: fmt.Sprintf("Original_LotsOfZeros_%d_size%d", i, size), inputData: input, rng: currentRng})
	}

	input6 := make([]byte, 512)
	currentRng6 := defaultRng
	if transformName == "ZRLT" {
		currentRng6 = 5
	}
	for i := 0; i < 20 && i < len(input6); i++ {
		input6[i] = 0
	}
	for i := 20; i < len(input6); i++ {
		input6[i] = byte(rng.Intn(currentRng6))
	}
	testCases = append(testCases, transformTestCase{name: "Original_Random_WithInitialZeros_6_size512", inputData: input6, rng: currentRng6})

	rndGen := rand.New(rand.NewSource(0x524C454E))
	for i := 7; i < 50; i++ {
		inputNext := make([]byte, 1024)
		currentRngNext := defaultRng
		if transformName == "ZRLT" {
			currentRngNext = 5
		}
		for j := 0; j < 20 && j < len(inputNext); j++ {
			inputNext[j] = 0
		}
		idx := 20
		for idx < len(inputNext) {
			length := rndGen.Intn(120)
			if length%3 == 0 {
				length = 1
			}
			if length == 0 {
				length = 1
			}
			val := byte(rng.Intn(currentRngNext))
			end := min(idx+length, len(inputNext))
			for j := idx; j < end; j++ {
				inputNext[j] = val
			}
			idx += length
			if idx >= len(inputNext) && length > 0 {
				break
			}
		}
		testCases = append(testCases, transformTestCase{name: fmt.Sprintf("Original_RandomLengthsRandomValues_%d_size1024", i), inputData: inputNext, rng: currentRngNext})
	}
	required := bytes.Repeat([]byte{0}, 8192)
	switch transformName {
	case "TEXT":
		required = makeTextInput(4 * _TC_MIN_BLOCK_SIZE)
	case "UTF":
		required = makeUTFInput(4 * _UTF_MIN_BLOCKSIZE)
	case "EXE":
		required = createPEBlock(_EXE_WIN_X86_ARCH)
		fillX86Code(required, 512, 4096)
	case "MM":
		// Slowly changing samples make a useful delta transform.
		for i := range required {
			required[i] = byte(i / 4)
		}
	}
	testCases = append(testCases, transformTestCase{
		name: "RequiredSuccess", inputData: required, expectation: "success",
	})
	switch transformName {
	case "LZ", "LZX", "LZP", "ROLZ", "ROLZX", "ALIAS", "RLT", "MM", "EXE", "TEXT", "UTF":
		testCases = append(testCases, transformTestCase{
			name: "RequiredRejectBelowMinimum", inputData: []byte{7}, expectation: "reject",
		})
	}

	return testCases
}

// testTransformCorrectness is the generic test function.
func testTransformCorrectness(transformName string, t *testing.T) {
	t.Log("input RNG seeds: 0x4B414E5A, 0x524C454E")
	testCases := generateTransformTestCases(transformName)
	successes := 0

	if testing.Verbose() {
		fmt.Println()
		fmt.Printf("=== Testing %s (Generic Cases) === ", transformName)
	}

	for _, tc := range testCases {
		if tc.skip {
			if testing.Verbose() {
				fmt.Printf(" Skipping Test Case: %s ", tc.name)
			}
			continue
		}

		currentTestCase := tc
		t.Run(currentTestCase.name, func(t_run *testing.T) {
			if testing.Verbose() {
				fmt.Printf(" Test Case: %s ", currentTestCase.name)
			}

			input := currentTestCase.inputData
			size := len(input)

			fwdTransform, err := getTransform(transformName)
			if err != nil {
				t_run.Errorf("Cannot create transform '%s': %v", transformName, err)
				return
			}

			output := make([]byte, fwdTransform.MaxEncodedLen(size))
			reverse := make([]byte, size)
			reverseBuf := reverse

			if size > 0 && (transformName == "LZ" || transformName == "LZX") {
				// LZ/LZX inverse uses a fixed-width 16-byte match copy and
				// requires trailing destination padding.
				reverseBuf = make([]byte, size+16)
			} else if size > 0 && transformName == "LZF" {
				reverseBuf = make([]byte, size+15)
			}

			for i := range reverseBuf {
				reverseBuf[i] = 0xA5
			}

			for i := range output {
				output[i] = 0xAA
			}

			if testing.Verbose() {
				fmt.Printf("Original (%d bytes): ", size)
				if size > 0 && size <= 64 {
					for i := range input {
						fmt.Printf("%v ", input[i])
					}
					fmt.Println()
				} else if size > 0 {
					fmt.Printf("(data too long to print, first byte: %v) ", input[0])
				} else {
					fmt.Println("(empty input)")
				}
			}

			srcIdx, dstIdx, errFwd := fwdTransform.Forward(input, output)

			if srcIdx > uint(size) || dstIdx > uint(len(output)) {
				t_run.Fatalf("invalid forward counts: read=%d written=%d", srcIdx, dstIdx)
			}
			if currentTestCase.expectation == "reject" {
				if errFwd == nil {
					t_run.Fatal("expected forward rejection")
				}
				return
			}
			if errFwd != nil {
				if currentTestCase.expectation == "success" {
					t_run.Fatalf("required encoding rejected: %v", errFwd)
				}
				t_run.Skipf("data-dependent transform rejection: %v", errFwd)
			}
			if srcIdx != uint(size) || (size > 0 && dstIdx == 0) {
				t_run.Fatalf("incomplete encoding: read=%d written=%d input=%d", srcIdx, dstIdx, size)
			}
			if size > 0 {
				successes++
			}

			dataToDecode := output[0:dstIdx]

			if testing.Verbose() {
				fmt.Printf("Coded (%d bytes): ", dstIdx)
				if dstIdx > 0 && dstIdx <= 64 {
					for i := range dataToDecode {
						fmt.Printf("%v ", dataToDecode[i])
					}
					fmt.Println()
				} else if dstIdx > 0 {
					fmt.Printf("(data too long to print, first byte: %v) ", dataToDecode[0])
				} else {
					fmt.Println("(empty output)")
				}
			}

			if testing.Verbose() {
				if size > 0 && dstIdx > 0 {
					fmt.Printf("(Compression ratio: %v%%) ", int(dstIdx)*100/size)
				} else if size == 0 && dstIdx == 0 { /* Correctly transformed empty to empty */
				} else if size > 0 && dstIdx == 0 && errFwd == nil {
					fmt.Printf("(Resulted in empty output from non-empty input without error) ")
				}
			}

			invTransform, err := getTransform(transformName)
			if err != nil {
				t_run.Errorf("Cannot create transform '%s' for inverse: %v", transformName, err)
				return
			}

			read, written, errInv := invTransform.Inverse(dataToDecode, reverseBuf)
			if errInv != nil {
				t_run.Fatalf("inverse failed: %v", errInv)
			}
			wantRead := dstIdx
			if size > 0 && (transformName == "LZ" || transformName == "LZX") {
				// LZ inverse returns the end of its separate match stream.
				wantRead = uint(binary.LittleEndian.Uint32(dataToDecode[0:])) +
					uint(binary.LittleEndian.Uint32(dataToDecode[4:])) +
					uint(binary.LittleEndian.Uint32(dataToDecode[8:]))
			}
			if read != wantRead || written != uint(size) {
				t_run.Fatalf("incomplete inverse: read=%d want=%d written=%d want=%d", read, wantRead, written, size)
			}

			reverse = reverseBuf[:size]

			if testing.Verbose() {
				fmt.Printf("Decoded (%d bytes): ", len(reverse))
			}

			if len(input) != len(reverse) {
				if !(size > 0 && dstIdx == 0 && errFwd == nil && len(reverse) == 0) {
					t_run.Errorf("Length mismatch for transform %s. Original: %d, Decoded: %d", transformName, len(input), len(reverse))
					return
				} else {
					t_run.Errorf("Data mismatch for transform %s: Original non-empty data resulted in empty data after forward/inverse. Original len: %d", transformName, len(input))
					return
				}
			}

			idx := -1
			for i := range input {
				if input[i] != reverse[i] {
					idx = i
					break
				}
			}

			if idx == -1 {
				if testing.Verbose() {
					if size > 0 && size <= 64 {
						for i := range reverse {
							fmt.Printf("%v ", reverse[i])
						}
						fmt.Println()
					}
					fmt.Println("Identical")
				}
			} else {
				t_run.Errorf("Data mismatch after inverse transform %s at index %v. Original: %v, Decoded: %v", transformName, idx, input[idx], reverse[idx])
				start := max(idx-5, 0)
				endOrig := min(idx+5, len(input))
				endRev := min(idx+5, len(reverse))

				if testing.Verbose() {
					fmt.Printf("Original around %d: %v ", idx, input[start:endOrig])
					fmt.Printf("Decoded around %d: %v ", idx, reverse[start:endRev])
				}
				return
			}
		})
	}
	if successes == 0 {
		t.Error("no successful nonempty encoding")
	}

	if testing.Verbose() {
		fmt.Println()
	}
}

// runSpecificTransformTest executes a single specific test case.
func runSpecificTransformTest(t *testing.T, tc specificTransformTestCase) {
	t.Helper() // Marks this function as a test helper

	if testing.Verbose() {
		fmt.Printf(" Running specific test: %s for %s (%s) ", tc.name, tc.transformID, tc.description)
	}

	fwdTransform, err := getTransform(tc.transformID)
	if err != nil {
		t.Errorf("[%s] Cannot create transform '%s': %v", tc.name, tc.transformID, err)
		return
	}

	input := tc.input
	size := len(input)
	output := make([]byte, fwdTransform.MaxEncodedLen(size))
	reverse := make([]byte, size)
	reverseBuf := reverse

	if size > 0 && (tc.transformID == "LZ" || tc.transformID == "LZX") {
		// LZ/LZX inverse uses a fixed-width 16-byte match copy and
		// requires trailing destination padding.
		reverseBuf = make([]byte, size+16)
	} else if size > 0 && tc.transformID == "LZF" {
		reverseBuf = make([]byte, size+15)
	}

	if testing.Verbose() {
		fmt.Printf("Original (%d bytes): ", size)
		if size <= 128 {
			fmt.Printf("%v ", input)
		} else {
			fmt.Printf("(first 64 bytes: %v...) ", input[:64])
		}
	}

	srcIdx, dstIdx, errFwd := fwdTransform.Forward(input, output)
	if errFwd != nil {
		fmt.Printf("[%s] Forward transform error for %s: %v (src: %d, dst: %d)", tc.name, tc.transformID, errFwd, srcIdx, dstIdx)
		return
	}

	dataToDecode := output[0:dstIdx]

	if testing.Verbose() {
		fmt.Printf("Coded (%d bytes): ", dstIdx)
		if dstIdx <= 128 {
			fmt.Printf("%v ", dataToDecode)
		} else {
			fmt.Printf("(first 64 bytes: %v...) ", dataToDecode[:64])
		}
		if size > 0 && dstIdx > 0 {
			fmt.Printf("(Compression ratio: %v%%) ", int(dstIdx)*100/size)
		}
	}

	// Allow forward to produce empty from non-empty if that's the transform's nature (e.g. ZRLT on non-zeros)
	// The crucial part is whether inverse reconstructs the original.
	if size > 0 && dstIdx == 0 && errFwd == nil && testing.Verbose() {
		fmt.Printf("[%s] Warning: %s transformed non-empty input to empty output without error.  ", tc.name, tc.transformID)
	}

	invTransform, err := getTransform(tc.transformID)
	if err != nil {
		t.Errorf("[%s] Cannot create transform '%s' for inverse: %v", tc.name, tc.transformID, err)
		return
	}

	_, _, errInv := invTransform.Inverse(dataToDecode, reverseBuf)
	if errInv != nil {
		t.Errorf("[%s] Decoding error for %s: %v. Input to Inverse was %d bytes.", tc.name, tc.transformID, errInv, len(dataToDecode))
		return
	}

	reverse = reverseBuf[:size]

	if !bytes.Equal(input, reverse) {
		t.Errorf("[%s] Data mismatch after inverse for %s. Expected: %v, Got: %v", tc.name, tc.transformID, input, reverse)
		// Print more details for easier debugging if lengths are same but content differs
		if len(input) == len(reverse) {
			for i := range input {
				if input[i] != reverse[i] {
					if testing.Verbose() {
						fmt.Printf("First mismatch at index %d: Expected %v, Got %v ", i, input[i], reverse[i])
					}

					start := max(i-10, 0)
					end := min(i+10, len(input))
					if testing.Verbose() {
						fmt.Printf("Expected around mismatch: %v ", input[start:end])
						fmt.Printf("Got around mismatch:      %v ", reverse[start:end])
					}

					break
				}
			}
		} else {
			if testing.Verbose() {
				fmt.Printf("Length mismatch: Expected %d, Got %d ", len(input), len(reverse))
			}
		}
	} else {
		if testing.Verbose() {
			fmt.Printf("Identical reconstruction for %s.  ", tc.name)
		}
	}
}

// TestLZCodecSpecifics provides targeted tests for LZ, LZX, and LZP codecs.
func TestLZCodecSpecifics(t *testing.T) {
	const seed = 0x4C5A
	t.Logf("seed=%d", seed)
	rng := rand.New(rand.NewSource(seed))
	lzTransforms := []string{"LZ", "LZX", "LZP", "LZF"}

	baseTestCases := []struct {
		name        string
		description string
		input       []byte
	}{
		{
			name:        "HighlyRepetitiveShortPattern",
			description: "Tests compression of short, highly repeated patterns.",
			input:       bytes.Repeat([]byte{'a', 'b', 'c'}, 100), // "abcabcabc..."
		},
		{
			name:        "HighlyRepetitiveLongPattern",
			description: "Tests compression of longer, highly repeated patterns.",
			input:       bytes.Repeat([]byte("abcdefghijklmnop"), 50), // "abcdefghijklmnopabcdefghijklmnop..."
		},
		{
			name:        "DistantMatches",
			description: "Tests if distant matches are found.",
			input:       append(append(bytes.Repeat([]byte{'X'}, 500), []byte("UNIQUEPATTERN")...), bytes.Repeat([]byte{'Y'}, 500)...),
			// Expect "UNIQUEPATTERN" to be potentially non-optimal if dictionary is small or flushed.
			// This test is more about correctness with varying data.
		},
		{
			name:        "LongerDistantMatch",
			description: "A pattern, then lots of other data, then the pattern again.",
			input:       append(append([]byte("REPEAT_ME_PLZ_12345"), bytes.Repeat([]byte{'z'}, 2048)...), []byte("REPEAT_ME_PLZ_12345")...),
		},
		{
			name:        "IncompressibleRandom_1k",
			description: "Tests behavior with incompressible random data (low compression expected).",
			input: func() []byte {
				data := make([]byte, 1024)
				for i := range data {
					data[i] = byte(rng.Intn(256))
				}
				return data
			}(),
		},
		{
			name:        "AllSameBytes_1k",
			description: "Tests with a kilobyte of the same byte (high compression expected).",
			input:       bytes.Repeat([]byte{'Z'}, 1024),
		},
		{
			name:        "AlternatingTwoBytes_1k",
			description: "Tests with alternating two bytes (e.g., ABABAB...).",
			input: func() []byte {
				data := make([]byte, 1024)
				for i := 0; i < len(data); i += 2 {
					data[i] = 'A'
					if i+1 < len(data) {
						data[i+1] = 'B'
					}
				}
				return data
			}(),
		},
		{
			name:        "EmptyInputSpecific",
			description: "Specific test for empty input.",
			input:       []byte{},
		},
		{
			name:        "SingleByteInputSpecific",
			description: "Specific test for a single byte input.",
			input:       []byte{'X'},
		},
	}

	for _, transformID := range lzTransforms {
		t.Run(transformID, func(t_run *testing.T) {
			for _, tc := range baseTestCases {
				// Create a full specificTransformTestCase
				specificTC := specificTransformTestCase{
					name:        fmt.Sprintf("%s_%s", transformID, tc.name),
					transformID: transformID,
					input:       tc.input,
					description: tc.description,
				}
				// Run the test using a sub-test for each case to ensure isolation
				t_run.Run(tc.name, func(t_case *testing.T) {
					runSpecificTransformTest(t_case, specificTC)
				})
			}
		})
	}
}

func testLZFRoundTrip(t *testing.T) {
	t.Helper()

	input := bytes.Repeat([]byte("LZF raw codec round trip: "), 128)
	forward, err := getTransform("LZF")

	if err != nil {
		t.Fatalf("create LZF transform: %v", err)
	}

	encoded := make([]byte, forward.MaxEncodedLen(len(input)))
	read, written, err := forward.Forward(input, encoded)

	if err != nil {
		t.Fatalf("forward LZF: %v", err)
	}

	if read != uint(len(input)) || written == 0 {
		t.Fatalf("unexpected LZF forward counts: read=%d written=%d", read, written)
	}

	inverse, err := getTransform("LZF")

	if err != nil {
		t.Fatalf("create inverse LZF transform: %v", err)
	}

	decoded := make([]byte, len(input)+15)
	_, decodedSize, err := inverse.Inverse(encoded[:written], decoded)

	if err != nil {
		t.Fatalf("inverse LZF: %v", err)
	}

	if decodedSize != uint(len(input)) || !bytes.Equal(input, decoded[:len(input)]) {
		t.Fatalf("LZF round trip mismatch: decoded=%d", decodedSize)
	}

	transformType, err := GetType("LZF")

	if err != nil {
		t.Fatalf("parse LZF transform label: %v", err)
	}

	name, err := GetName(transformType)

	if err != nil || name != "LZF" {
		t.Fatalf("LZF transform label mismatch: name=%q err=%v", name, err)
	}

	ctx := make(map[string]any)
	if _, err = New(&ctx, transformType); err != nil {
		t.Fatalf("create LZF transform from type: %v", err)
	}
}

func TestLZFDecoderValidation(t *testing.T) {
	codec, err := NewLZFCodec()
	if err != nil {
		t.Fatalf("create LZF codec: %v", err)
	}

	// V7 literals encode length+15 and repeat matches use 0x00..0x0F.
	// V8 literals encode length-1 and repeat matches use 0x30..0x3F.
	literalToken, repeatToken := byte(24+15), byte(0)
	if transformTestBitstreamVersion >= 8 {
		literalToken, repeatToken = 24-1, 0x30
	}
	validPayload := append([]byte{literalToken}, bytes.Repeat([]byte{0x5A}, 24)...)
	valid := makeLZFTestStream(24, 0x08, validPayload)
	badFlags := append([]byte(nil), valid...)
	badFlags[4] |= 0x20
	shortLiterals := makeLZFTestStream(24, 0x08, append([]byte{literalToken}, bytes.Repeat([]byte{0x5A}, 23)...))
	badDistance := makeLZFTestStream(24, 0x08, []byte{repeatToken})

	cases := []struct {
		name   string
		stream []byte
		valid  bool
	}{
		{name: "final literal run", stream: valid, valid: true},
		{name: "reserved flags", stream: badFlags},
		{name: "truncated final literals", stream: shortLiterals},
		{name: "repeat before distance", stream: badDistance},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			guarded := make([]byte, len(tc.stream)+_LZF_READ_LENGTH_GUARD)
			copy(guarded, tc.stream)
			dst := make([]byte, 24+15)
			_, decoded, decodeErr := codec.Inverse(guarded[:len(tc.stream)], dst)

			if tc.valid {
				if decodeErr != nil || decoded != 24 || !bytes.Equal(dst[:24], bytes.Repeat([]byte{0x5A}, 24)) {
					t.Fatalf("valid literal block rejected: decoded=%d err=%v", decoded, decodeErr)
				}
			} else if decodeErr == nil {
				t.Fatal("malformed block accepted")
			}
		})
	}
}

func makeLZFTestStream(size int, flags byte, payload []byte) []byte {
	stream := make([]byte, 5+len(payload))
	stream[0] = byte(size)
	stream[1] = byte(size >> 8)
	stream[2] = byte(size >> 16)
	stream[3] = byte(size >> 24)
	stream[4] = flags
	copy(stream[5:], payload)
	return stream
}

// TestLZXDestinationPadding verifies the destination-buffer contract of the
// fixed-width 16-byte match copy used by LZ/LZX inverse transforms.
func TestLZXDestinationPadding(t *testing.T) {
	input := make([]byte, 128)

	for i := range input {
		input[i] = byte(i & 15)
	}

	for _, transformID := range []string{"LZ", "LZX"} {
		t.Run(transformID, func(t *testing.T) {
			forward, err := getTransform(transformID)

			if err != nil {
				t.Fatalf("create %s transform: %v", transformID, err)
			}

			encoded := make([]byte, forward.MaxEncodedLen(len(input)))
			_, encodedSize, err := forward.Forward(input, encoded)

			if err != nil {
				t.Fatalf("forward %s: %v", transformID, err)
			}

			inverse, err := getTransform(transformID)

			if err != nil {
				t.Fatalf("create inverse %s transform: %v", transformID, err)
			}

			padded := bytes.Repeat([]byte{0x7E}, len(input)+16)
			_, decoded, err := inverse.Inverse(encoded[:encodedSize], padded)

			if err != nil {
				t.Fatalf("inverse %s with padded destination: %v", transformID, err)
			}

			if decoded != uint(len(input)) || !bytes.Equal(input, padded[:len(input)]) {
				t.Fatalf("%s inverse mismatch: decoded=%d", transformID, decoded)
			}
		})
	}
}

func makeUTFInput(size int) []byte {
	input := make([]byte, size)
	n := size / 2

	for i := range n {
		input[2*i] = 0xC3
		input[2*i+1] = 0xA9 // "é"
	}

	if size&1 != 0 {
		input[size-1] = 'a'
	}

	return input
}

func makeTextInput(size int) []byte {
	input := make([]byte, size)
	sample := []byte("The quick brown fox jumps over the lazy dog. This is a text block used for transform round-trip tests.\r\n")

	for i := range input {
		input[i] = sample[i%len(sample)]
	}

	return input
}

func TestUTFCodecMinBlockAndRoundTrip(t *testing.T) {
	fwd, err := NewUTFCodec()

	if err != nil {
		t.Fatalf("cannot create UTF codec: %v", err)
	}

	small := makeUTFInput(_UTF_MIN_BLOCKSIZE - 1)
	dst := make([]byte, fwd.MaxEncodedLen(len(small)))

	if _, _, err = fwd.Forward(small, dst); err == nil {
		t.Fatalf("expected UTF forward to fail below min block size (%d)", _UTF_MIN_BLOCKSIZE)
	}

	input := makeUTFInput(4 * _UTF_MIN_BLOCKSIZE)
	dst = make([]byte, fwd.MaxEncodedLen(len(input)))
	reverse := make([]byte, len(input))
	_, dstIdx, err := fwd.Forward(input, dst)

	if err != nil {
		t.Fatalf("UTF forward failed for valid input: %v", err)
	}

	inv, err := NewUTFCodec()

	if err != nil {
		t.Fatalf("cannot create UTF codec inverse: %v", err)
	}

	if _, _, err = inv.Inverse(dst[:dstIdx], reverse); err != nil {
		t.Fatalf("UTF inverse failed: %v", err)
	}

	if !bytes.Equal(input, reverse) {
		t.Fatalf("UTF round-trip mismatch")
	}
}

func TestTextCodecMinBlockAndRoundTrip(t *testing.T) {
	fwd, err := NewTextCodec()

	if err != nil {
		t.Fatalf("cannot create Text codec: %v", err)
	}

	small := makeTextInput(_TC_MIN_BLOCK_SIZE - 1)
	dst := make([]byte, fwd.MaxEncodedLen(len(small)))

	if _, _, err = fwd.Forward(small, dst); err == nil {
		t.Fatalf("expected Text forward to fail below min block size (%d)", _TC_MIN_BLOCK_SIZE)
	}

	input := makeTextInput(4 * _TC_MIN_BLOCK_SIZE)
	dst = make([]byte, fwd.MaxEncodedLen(len(input)))
	reverse := make([]byte, len(input))
	_, dstIdx, err := fwd.Forward(input, dst)

	if err != nil {
		t.Fatalf("Text forward failed for valid input: %v", err)
	}

	inv, err := NewTextCodec()

	if err != nil {
		t.Fatalf("cannot create Text codec inverse: %v", err)
	}

	if _, _, err = inv.Inverse(dst[:dstIdx], reverse); err != nil {
		t.Fatalf("Text inverse failed: %v", err)
	}

	if !bytes.Equal(input, reverse) {
		t.Fatalf("Text round-trip mismatch")
	}
}

func TestLZPVersionedWireFormat(t *testing.T) {
	input := make([]byte, 4096)
	// Five literals, a distance-one match with extended length, then three literals.
	legacy := append([]byte{0, 0, 0, 0, 0, 0xFC}, bytes.Repeat([]byte{0xFE}, 15)...)
	legacy = append(legacy, 214, 0, 0, 0)

	for _, version := range []uint{7, 8} {
		t.Run(fmt.Sprintf("v%d", version), func(t *testing.T) {
			ctx := map[string]any{"bsVersion": version}
			codec, err := NewLZPCodecWithCtx(&ctx)
			if err != nil {
				t.Fatal(err)
			}

			want := legacy
			if version == 8 {
				want = append([]byte{62}, legacy...)

				encoded := make([]byte, codec.MaxEncodedLen(len(input)))
				read, written, err := codec.Forward(input, encoded)
				if err != nil || read != uint(len(input)) || !bytes.Equal(encoded[:written], want) {
					t.Fatalf("forward: read=%d written=%d err=%v", read, written, err)
				}
			}

			decoded := make([]byte, len(input))
			read, written, err := codec.Inverse(want, decoded)
			if err != nil || read != uint(len(want)) || written != uint(len(input)) || !bytes.Equal(decoded, input) {
				t.Fatalf("inverse: read=%d written=%d err=%v", read, written, err)
			}

			headerSize := len(want) - len(legacy)
			for _, cut := range []int{headerSize + 3, headerSize + 6, headerSize + 7} {
				if _, _, err := codec.Inverse(want[:cut], decoded); err == nil {
					t.Fatalf("accepted truncated input at %d", cut)
				}
			}
		})
	}

	// A v8 stream with a two-byte minimum match and the reserved high bit set.
	codec, err := NewLZPCodec()
	if err != nil {
		t.Fatal(err)
	}
	stream := []byte{0x80, 0, 0, 0, 0, 0, 0xFC, 6}
	decoded := make([]byte, 13)
	if _, written, err := codec.Inverse(stream, decoded); err != nil || written != 13 ||
		!bytes.Equal(decoded, input[:13]) {
		t.Fatalf("alternate minimum match: written=%d err=%v", written, err)
	}
}

func TestLZPX(t *testing.T) {
	sizes := []int{128, 1024, 65535, 65536, 65537, 131073}

	for lzpxType := 1; lzpxType <= 2; lzpxType++ {
		ctx := map[string]any{"lzpxType": lzpxType}
		codec, err := NewLZPXCodecWithCtx(&ctx)

		if err != nil {
			t.Fatalf("create LZPX codec: %v", err)
		}

		seed := uint32(1)

		for mode := range 4 {
			for _, size := range sizes {
				src := make([]byte, size)
				enc := make([]byte, size)
				dec := make([]byte, size)

				for i := range size {
					seed = seed*1664525 + 1013904223

					switch mode {
					case 0:
						src[i] = 7
					case 1:
						src[i] = byte(i % 13)
					case 2:
						src[i] = byte(seed >> 24)
					default:
						src[i] = byte((seed >> 24) & 3)
					}
				}

				inRead, outWritten, err := codec.Forward(src, enc)

				if err != nil {
					if inRead != 0 || outWritten != 0 || (mode < 2 && size >= 1024) {
						t.Fatalf("LZPX forward failed unexpectedly (type=%d mode=%d size=%d): %v", lzpxType, mode, size, err)
					}

					continue
				}

				if int(inRead) != size {
					t.Fatalf("LZPX forward read mismatch: got %d want %d", inRead, size)
				}

				length := int(outWritten)
				decRead, decWritten, err := codec.Inverse(enc[:length], dec)

				if err != nil || int(decRead) != length || int(decWritten) != size || !bytes.Equal(src, dec) {
					t.Fatalf("LZPX round-trip failed (type=%d mode=%d size=%d): read=%d/%d written=%d/%d err=%v",
						lzpxType, mode, size, decRead, length, decWritten, size, err)
				}

				if _, _, err = codec.Inverse(enc[:length-1], dec); err == nil {
					t.Fatalf("LZPX truncated inverse succeeded unexpectedly (type=%d mode=%d size=%d)", lzpxType, mode, size)
				}

				if _, _, err = codec.Inverse(enc[:length], dec[:size-1]); err == nil {
					t.Fatalf("LZPX undersized dst inverse succeeded unexpectedly (type=%d mode=%d size=%d)", lzpxType, mode, size)
				}
			}
		}
	}

	codec, err := NewLZPXCodec()

	if err != nil {
		t.Fatalf("create LZPX codec: %v", err)
	}

	// A non-default minimum length: five literals followed by a length-4
	// overlapping match. Absent byte 0 is EOB and absent byte 1 is length 4.
	encoded := make([]byte, 40)
	encoded[0] = 2
	encoded[13] = 2 // Literal 'a' (97)
	for i := 33; i < 38; i++ {
		encoded[i] = 'a'
	}
	encoded[38] = 1
	decoded := make([]byte, 9)
	_, decWritten, err := codec.Inverse(encoded, decoded)

	if err != nil || decWritten != 9 {
		t.Fatalf("LZPX non-default minMatch failed: written=%d err=%v", decWritten, err)
	}

	for i := range 9 {
		if decoded[i] != 'a' {
			t.Fatalf("LZPX non-default minMatch mismatch at %d: %d", i, decoded[i])
		}
	}

	// A match cannot precede the four bytes needed to seed its hash context.
	earlyMatch := make([]byte, 37)
	earlyMatch[33] = 1
	earlyMatchOutput := make([]byte, 8)

	if _, _, err = codec.Inverse(earlyMatch, earlyMatchOutput); err == nil {
		t.Fatal("LZPX early match validation failed")
	}

	// Fewer than 4 absent codes leaves no room for EOB, short match, and both extended prefixes.
	tooFewCodes := bytes.Repeat([]byte{0xFF}, 38)
	tooFewCodes[0] = 0
	tooFewCodes[1] = 0xF8 // absent codes: 0, 1, 2 only (nbCodes = 3)
	for i := 33; i < 37; i++ {
		tooFewCodes[i] = 'a'
	}
	tooFewCodes[37] = 0
	fewCodesOut := make([]byte, 8)

	if _, _, err = codec.Inverse(tooFewCodes, fewCodesOut); err == nil {
		t.Fatal("LZPX nbCodes < 4 validation failed")
	}

	// Truncated extended-1, truncated LEB128 extended-2, and overlong LEB128 must fail cleanly.
	truncExt := make([]byte, 48)
	truncExt[13] = 2 // 'a' (97) literal; maxShort = 253, code 254 = ext1, code 255 = ext2
	for i := 33; i < 37; i++ {
		truncExt[i] = 'a'
	}
	truncExt[37] = 254 // extended-1 token with missing offset byte
	truncExtOut := make([]byte, 32)

	if _, _, err = codec.Inverse(truncExt[:38], truncExtOut); err == nil {
		t.Fatal("LZPX truncated extended-1 validation failed")
	}

	truncExt[37] = 255
	truncExt[38] = 0x80 // extended-2 LEB128 with continuation bit at EOF

	if _, _, err = codec.Inverse(truncExt[:39], truncExtOut); err == nil {
		t.Fatal("LZPX truncated LEB128 validation failed")
	}

	truncExt[39] = 0x80
	truncExt[40] = 0x80
	truncExt[41] = 0x80
	truncExt[42] = 0x80 // 5th LEB128 byte exceeds max shift (21)
	truncExt[43] = 0

	if _, _, err = codec.Inverse(truncExt[:44], truncExtOut); err == nil {
		t.Fatal("LZPX overlong LEB128 validation failed")
	}
}

func TestRLTHeader(t *testing.T) {
	// Code 1 always means four bytes and is invalid for a minimum of five.
	for version := uint(7); version <= 9; version++ {
		ctx := map[string]any{"bsVersion": version}
		codec, err := NewRLTWithCtx(&ctx)
		if err != nil {
			t.Fatal(err)
		}

		for n := 3; n <= 6; n++ {
			encoded := []byte{0, byte(n), 65, 0, 1}
			decoded := make([]byte, 8)
			start := 0
			if version < 8 {
				start = 1
			}
			encoded[start] = 0
			valid := (version < 8) || (n == 4)
			_, written, err := codec.Inverse(encoded[start:], decoded)

			if (err == nil) != valid {
				t.Fatalf("version=%d minRun=%d: got err=%v, want valid=%v", version, n, err, valid)
			}
			if valid && (written != 4 || !bytes.Equal(decoded[:4], []byte("AAAA"))) {
				t.Fatalf("version=%d minRun=%d: written=%d decoded=%q", version, n, written, decoded[:written])
			}
		}
	}

	// Exercise four-byte runs in both the main loop and the tail.
	names := []string{"", "NONE", "HUFFMAN", "tpaq", "TPAQX"}

	for i, name := range names {
		standalone, err := NewRLT()
		if err != nil {
			t.Fatal(err)
		}
		codec := standalone
		if i > 0 {
			cfg := map[string]any{"entropy": name}
			codec, err = NewRLTWithCtx(&cfg)
			if err != nil {
				t.Fatal(err)
			}
		}

		data := bytes.Repeat([]byte{0xFE}, 32)
		for j := 4; j < 28; j++ {
			data[j] = 0xFD
		}
		buf := make([]byte, 64)
		result := make([]byte, 32)
		minimum := byte(4)
		wantLen := uint(11)
		if i >= 3 {
			minimum = 5
			wantLen = 13
		}

		_, written, err := codec.Forward(data, buf)
		if err != nil || buf[1] != minimum || written != wantLen {
			t.Fatalf("entropy=%q: written=%d minRun=%d err=%v", name, written, buf[1], err)
		}

		_, decWritten, err := standalone.Inverse(buf[:written], result)
		if err != nil || decWritten != 32 || !bytes.Equal(data, result) {
			t.Fatalf("entropy=%q inverse failed: written=%d err=%v", name, decWritten, err)
		}
	}

	// Non-skewed binary blocks (binBytes >= 12.5%, maxFreq < 50%) should select minRun = 4 even for TPAQ.
	{
		binCfg := map[string]any{"entropy": "TPAQ"}
		binEncoder, err := NewRLTWithCtx(&binCfg)
		if err != nil {
			t.Fatal(err)
		}
		standalone, err := NewRLT()
		if err != nil {
			t.Fatal(err)
		}
		binData := make([]byte, 32)
		for k := range 8 {
			for j := range 4 {
				binData[4*k+j] = byte(0x80 + k)
			}
		}
		binBuf := make([]byte, 64)
		binOut := make([]byte, 32)

		_, written, err := binEncoder.Forward(binData, binBuf)
		if err != nil || binBuf[1] != 4 || written != 26 {
			t.Fatalf("TPAQ binary minRun: written=%d minRun=%d err=%v", written, binBuf[1], err)
		}

		_, decWritten, err := standalone.Inverse(binBuf[:written], binOut)
		if err != nil || decWritten != 32 || !bytes.Equal(binData, binOut) {
			t.Fatalf("TPAQ binary inverse failed: written=%d err=%v", decWritten, err)
		}
	}

	// Even a legacy context must emit the current format.
	ctx := map[string]any{"bsVersion": uint(7), "entropy": "TPAQX"}
	codec, err := NewRLTWithCtx(&ctx)
	if err != nil {
		t.Fatal(err)
	}
	src := bytes.Repeat([]byte{0xFE}, 32)
	dst := make([]byte, 64)

	_, written, err := codec.Forward(src, dst)
	if err != nil || written != 5 || dst[1] != 5 || dst[4] != 29 {
		t.Fatalf("legacy context forward: written=%d minRun=%d code=%d err=%v", written, dst[1], dst[4], err)
	}

	current, err := NewRLT()
	if err != nil {
		t.Fatal(err)
	}
	dst[4] = 2
	restored := make([]byte, 32)
	if _, decWritten, err := current.Inverse(dst[:5], restored); err != nil || decWritten != 5 {
		t.Fatalf("code 2 inverse: written=%d err=%v", decWritten, err)
	}

	for size := 1; size <= 2; size++ {
		if _, _, err := current.Inverse(dst[:size], restored); err == nil {
			t.Fatalf("accepted truncated RLT stream of size %d", size)
		}
	}
}

// Fixed structural truncations complement the targeted malformed-token tests.
// Unframed transforms may accept a prefix as a shorter valid block; every case
// must still return bounded counts and respect the destination slice.
func TestDecoderTruncatedPrefixes(t *testing.T) {
	for _, name := range []string{"RLT", "FRZRLT", "LZ", "LZX", "LZP", "LZF", "TEXT", "UTF"} {
		t.Run(name, func(t *testing.T) {
			src := bytes.Repeat([]byte{7}, 4096)
			if name == "TEXT" {
				src = makeTextInput(4096)
			}
			if name == "UTF" {
				src = makeUTFInput(4096)
			}
			enc, err := getTransform(name)
			if err != nil {
				t.Fatal(err)
			}
			encoded := make([]byte, enc.MaxEncodedLen(len(src)))
			n, m, err := enc.Forward(src, encoded)
			if err != nil || n != uint(len(src)) {
				t.Fatalf("seed forward=(%d,%d,%v)", n, m, err)
			}
			cuts := map[int]bool{int(m) / 2: true}
			for i := 1; i < min(int(m), 20); i++ {
				cuts[i] = true
			}
			for i := max(1, int(m)-8); i < int(m); i++ {
				cuts[i] = true
			}
			for cut := 1; cut < int(m); cut++ {
				if !cuts[cut] {
					continue
				}
				t.Run(fmt.Sprintf("cut%d", cut), func(t *testing.T) {
					dec, err := getTransform(name)
					if err != nil {
						t.Fatal(err)
					}
					// Preserve documented fixed-width source/destination guards for LZ codecs.
					backing := make([]byte, cut+16)
					copy(backing, encoded[:cut])
					padding := 0
					if name == "LZ" || name == "LZX" {
						padding = 16
					} else if name == "LZF" {
						padding = 15
					}
					size := len(src) + padding
					guard := bytes.Repeat([]byte{0xA5}, size+2)
					read, written, _ := dec.Inverse(backing[:cut], guard[1:size+1:size+1])
					if read > uint(cut) || written > uint(size) {
						t.Fatalf("unbounded counts: read=%d written=%d", read, written)
					}
					if guard[0] != 0xA5 || guard[len(guard)-1] != 0xA5 {
						t.Fatal("wrote outside destination")
					}
				})
			}
		})
	}
}
