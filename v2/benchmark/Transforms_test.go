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

package benchmark

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"math/rand"
	"testing"

	kanzi "github.com/flanglet/kanzi-go/v2"
	"github.com/flanglet/kanzi-go/v2/transform"
)

func getTransform(name string) (kanzi.ByteTransform, error) {
	ctx := make(map[string]any)
	ctx["transform"] = name
	ctx["bsVersion"] = uint(8)

	switch name {
	case "LZF":
		ctx["lz"] = transform.LZF_TYPE
		return transform.NewLZCodecWithCtx(&ctx)
	case "LZPX", "LZPX2":
		ctx["lzpxType"] = 1
		if name == "LZPX2" {
			ctx["lzpxType"] = 2
		}
		return transform.NewLZPXCodecWithCtx(&ctx)
	case "FRZRLT":
		return transform.NewFRZRLTWithCtx(&ctx)
	case "MM":
		return transform.NewFSDCodecWithCtx(&ctx)
	case "EXE":
		return transform.NewEXECodecWithCtx(&ctx)
	case "DNA":
		ctx["packOnlyDNA"] = true
		return transform.NewAliasCodecWithCtx(&ctx)
	case "LZ":
		ctx["lz"] = transform.LZ_TYPE
		res, err := transform.NewLZCodecWithCtx(&ctx)
		return res, err

	case "LZX":
		ctx["lz"] = transform.LZX_TYPE
		res, err := transform.NewLZCodecWithCtx(&ctx)
		return res, err

	case "LZP":
		ctx["lz"] = transform.LZP_TYPE
		res, err := transform.NewLZCodecWithCtx(&ctx)
		return res, err

	case "ALIAS":
		res, err := transform.NewAliasCodecWithCtx(&ctx)
		return res, err

	case "NONE":
		res, err := transform.NewNullTransformWithCtx(&ctx)
		return res, err

	case "ZRLT":
		res, err := transform.NewZRLTWithCtx(&ctx)
		return res, err

	case "RLT":
		res, err := transform.NewRLTWithCtx(&ctx)
		return res, err

	case "SRT":
		res, err := transform.NewSRTWithCtx(&ctx)
		return res, err

	case "ROLZ", "ROLZX":
		res, err := transform.NewROLZCodecWithCtx(&ctx)
		return res, err

	case "RANK":
		res, err := transform.NewSBRT(transform.SBRT_MODE_RANK)
		return res, err

	case "MTFT":
		res, err := transform.NewSBRT(transform.SBRT_MODE_MTF)
		return res, err

	case "TEXT":
		res, err := transform.NewTextCodecWithCtx(&ctx)
		return res, err

	case "UTF":
		res, err := transform.NewUTFCodecWithCtx(&ctx)
		return res, err

	default:
		panic(fmt.Errorf("No such transform: '%s'", name))
	}
}

func BenchmarkLZ(b *testing.B) {
	benchmarkTransformRoundTrip(b, "LZ", 50000)
}

func BenchmarkLZP(b *testing.B) {
	benchmarkTransformRoundTrip(b, "LZP", 50000)
}

func BenchmarkLZX(b *testing.B) {
	benchmarkTransformRoundTrip(b, "LZX", 50000)
}

func BenchmarkLZF(b *testing.B)    { benchmarkTransformRoundTrip(b, "LZF", 50000) }
func BenchmarkLZPX(b *testing.B)   { benchmarkTransformRoundTrip(b, "LZPX", 50000) }
func BenchmarkLZPX2(b *testing.B)  { benchmarkTransformRoundTrip(b, "LZPX2", 50000) }
func BenchmarkFRZRLT(b *testing.B) { benchmarkTransformRoundTrip(b, "FRZRLT", 50000) }
func BenchmarkMM(b *testing.B)     { benchmarkTransformRoundTrip(b, "MM", 50000) }
func BenchmarkEXE(b *testing.B)    { benchmarkTransformRoundTrip(b, "EXE", 50000) }
func BenchmarkDNA(b *testing.B)    { benchmarkTransformRoundTrip(b, "DNA", 50000) }

func BenchmarkCopy(b *testing.B) {
	benchmarkTransformRoundTrip(b, "NONE", 50000)
}

func BenchmarkAlias(b *testing.B) {
	benchmarkTransformRoundTrip(b, "ALIAS", 50000)
}

func BenchmarkROLZ(b *testing.B) {
	benchmarkTransformRoundTrip(b, "ROLZ", 50000)
}

func BenchmarkZRLT(b *testing.B) {
	benchmarkTransformRoundTrip(b, "ZRLT", 50000)
}

func BenchmarkRLT(b *testing.B) {
	benchmarkTransformRoundTrip(b, "RLT", 50000)
}

func BenchmarkSRT(b *testing.B) {
	benchmarkTransformRoundTrip(b, "SRT", 50000)
}

func BenchmarkROLZX(b *testing.B) {
	benchmarkTransformRoundTrip(b, "ROLZX", 50000)
}

func BenchmarkRank(b *testing.B) {
	benchmarkTransformRoundTrip(b, "RANK", 50000)
}

func BenchmarkMTFT(b *testing.B) {
	benchmarkTransformRoundTrip(b, "MTFT", 50000)
}

func BenchmarkText(b *testing.B) {
	benchmarkTransformRoundTrip(b, "TEXT", 256*1024)
}

func BenchmarkUTF(b *testing.B) {
	benchmarkTransformRoundTrip(b, "UTF", 256*1024)
}

func benchmarkTransformRoundTrip(b *testing.B, name string, size int) {
	input := makeBenchmarkInput(name, size, 1234567)
	fwd, err := getTransform(name)

	if err != nil {
		b.Fatalf("cannot create forward transform '%s': %v", name, err)
	}

	inv, err := getTransform(name)

	if err != nil {
		b.Fatalf("cannot create inverse transform '%s': %v", name, err)
	}

	output := make([]byte, fwd.MaxEncodedLen(len(input)))
	padding := 0
	if name == "LZ" || name == "LZX" {
		padding = 16
	} else if name == "LZF" {
		padding = 15
	}
	reverse := make([]byte, len(input)+padding)
	_, dstIdx, err := fwd.Forward(input, output)

	if err != nil {
		b.Fatalf("forward preflight failed for %s: %v", name, err)
	}

	if _, _, err = inv.Inverse(output[:dstIdx], reverse); err != nil {
		b.Fatalf("inverse preflight failed for %s: %v", name, err)
	}

	if !bytes.Equal(input, reverse[:len(input)]) {
		b.Fatalf("preflight mismatch for %s", name)
	}

	b.ReportAllocs()
	b.SetBytes(int64(len(input)))
	b.ResetTimer()

	for i := 0; i < b.N; i++ {
		_, dstIdx, err = fwd.Forward(input, output)

		if err != nil {
			b.Fatalf("forward failed for %s: %v", name, err)
		}

		if _, _, err = inv.Inverse(output[:dstIdx], reverse); err != nil {
			b.Fatalf("inverse failed for %s: %v", name, err)
		}
	}
}

func makeBenchmarkInput(name string, size int, seed int64) []byte {
	input := make([]byte, size)

	switch name {
	case "MM":
		for i := range input {
			input[i] = byte(i / 4)
		}
		return input
	case "DNA":
		bases := []byte("ACGT")
		for i := range input {
			input[i] = bases[(i*17+i/13)%len(bases)]
		}
		return input
	case "EXE":
		// Minimal PE32 with a mapped executable section and relative CALLs.
		for i := range input {
			input[i] = 0x90
		}
		const pe, codeStart = 0x80, 512
		codeLen := len(input) - codeStart
		input[0], input[1] = 'M', 'Z'
		binary.LittleEndian.PutUint32(input[60:], pe)
		copy(input[pe:], []byte{'P', 'E', 0, 0})
		binary.LittleEndian.PutUint16(input[pe+4:], 0x014C)
		binary.LittleEndian.PutUint16(input[pe+6:], 1)
		binary.LittleEndian.PutUint16(input[pe+20:], 224)
		binary.LittleEndian.PutUint32(input[pe+28:], uint32(codeLen))
		binary.LittleEndian.PutUint32(input[pe+44:], 0x1000)
		section := pe + 24 + 224
		binary.LittleEndian.PutUint32(input[section+8:], uint32(codeLen))
		binary.LittleEndian.PutUint32(input[section+12:], 0x1000)
		binary.LittleEndian.PutUint32(input[section+16:], uint32(codeLen))
		binary.LittleEndian.PutUint32(input[section+20:], codeStart)
		binary.LittleEndian.PutUint32(input[section+36:], 0x60000020)
		for i := codeStart; i+5 <= len(input); i += 5 {
			input[i] = 0xE8
			clear(input[i+1 : i+5])
		}
		return input
	case "TEXT":
		sample := []byte("The quick brown fox jumps over the lazy dog. This benchmark line is repeated for text transform validation.\r\n")
		for i := range input {
			input[i] = sample[i%len(sample)]
		}
		return input

	case "UTF":
		// Generate valid UTF-8 with a high ratio of multibyte symbols.
		// Keep rune boundaries intact to avoid trailing partial code points.
		pair := []byte{0xC3, 0xA9} // "é"
		n := len(input) / 2

		for i := 0; i < n; i++ {
			copy(input[2*i:], pair)
		}

		if len(input)&1 != 0 {
			input[len(input)-1] = 'a'
		}
		return input
	}

	// Generic compressible data with runs. Keep leading zeros to help ZRLT.
	for i := 0; i < min(32, len(input)); i++ {
		input[i] = 0
	}

	r := rand.New(rand.NewSource(seed))
	n := min(32, len(input))

	for n < len(input) {
		val := byte(r.Intn(64))

		if val%7 == 0 {
			val = 0
		}

		run := r.Intn(120) - 20
		run = max(run, 1)
		end := min(len(input), n+run)

		for ; n < end; n++ {
			input[n] = val
		}
	}

	return input
}
