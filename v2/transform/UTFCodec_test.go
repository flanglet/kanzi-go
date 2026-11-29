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
	"fmt"
	"testing"
	"unicode/utf8"
)

func TestUTFCodecWidthsAndCapacities(t *testing.T) {
	codec, _ := NewUTFCodec()
	cases := []struct {
		name string
		data []byte
	}{
		{"mixed-widths", bytes.Repeat([]byte("Aé€😀"), 2048)},
		{"unicode-boundaries", bytes.Repeat([]byte("\u0080\u07ff\u0800\ud7ff\ue000\uffff\U00010000\U0010ffff"), 1024)},
		{"BOM", append([]byte{0xEF, 0xBB, 0xBF}, bytes.Repeat([]byte("é€😀"), 2048)...)},
	}
	for _, symbols := range []int{127, 128, 129, 255, 256} {
		var alphabet []byte
		for i := 0; i < symbols; i++ {
			alphabet = utf8.AppendRune(alphabet, rune(0x800+i))
		}
		cases = append(cases, struct {
			name string
			data []byte
		}{fmt.Sprintf("dictionary%d", symbols), bytes.Repeat(alphabet, 64)})
	}
	// Blocks may split UTF sequences. Leading continuations and up to three final
	// partial code-point bytes are preserved verbatim, rather than rejected.
	for n := 1; n <= 3; n++ {
		data := append(bytes.Repeat([]byte{0x80}, n), bytes.Repeat([]byte("é€😀"), 1024)...)
		data = append(data, []byte{0xF0, 0x90, 0x80}[:n]...)
		cases = append(cases, struct {
			name string
			data []byte
		}{fmt.Sprintf("split-boundary%d", n), data})
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			encoded := make([]byte, codec.MaxEncodedLen(len(tc.data)))
			n, m, err := codec.Forward(tc.data, encoded)
			if err != nil || n != uint(len(tc.data)) {
				t.Fatalf("forward=(%d,%d,%v)", n, m, err)
			}
			if len(tc.name) > 10 && tc.name[:10] == "dictionary" {
				var want int
				if _, err := fmt.Sscanf(tc.name, "dictionary%d", &want); err != nil {
					t.Fatal(err)
				}
				if got := int(binary.BigEndian.Uint16(encoded[2:4])); got != want {
					t.Fatalf("dictionary size=%d, want %d", got, want)
				}
			}
			for _, delta := range []int{-1, 0, 1, 4} {
				t.Run(fmt.Sprintf("capacity%+d", delta), func(t *testing.T) {
					size := len(tc.data) + delta
					guard := bytes.Repeat([]byte{0xA5}, size+6)
					out := guard[3 : 3+size : 3+size]
					inv, _ := NewUTFCodec()
					read, written, err := inv.Inverse(encoded[:m], out)
					if delta < 0 {
						if err == nil {
							t.Fatal("undersized destination accepted")
						}
					} else if err != nil || read != m || written != uint(len(tc.data)) || !bytes.Equal(out[:written], tc.data) {
						t.Fatalf("inverse=(%d,%d,%v): mismatch", read, written, err)
					}
					if !bytes.Equal(guard[:3], []byte{0xA5, 0xA5, 0xA5}) || !bytes.Equal(guard[len(guard)-3:], []byte{0xA5, 0xA5, 0xA5}) {
						t.Fatal("wrote outside destination slice")
					}
				})
			}
		})
	}
}

func TestUTFCodecRejectsInvalidInteriorSequences(t *testing.T) {
	codec, _ := NewUTFCodec()
	valid := bytes.Repeat([]byte("é"), 2048)
	for _, tc := range []struct {
		name    string
		invalid []byte
	}{
		{"overlong-two", []byte{0xC0, 0x80}}, {"overlong-three", []byte{0xE0, 0x80, 0x80}},
		{"surrogate", []byte{0xED, 0xA0, 0x80}}, {"overlong-four", []byte{0xF0, 0x80, 0x80, 0x80}},
		{"above-max", []byte{0xF4, 0x90, 0x80, 0x80}}, {"invalid-lead", []byte{0xF5, 0x80, 0x80, 0x80}},
		{"bad-continuation", []byte{0xE2, 0x28, 0xA1}}, {"lone-continuation", []byte{0x80}},
	} {
		for _, pos := range []int{2048, len(valid) - 6} {
			t.Run(fmt.Sprintf("%s/offset%d", tc.name, pos), func(t *testing.T) {
				data := append([]byte(nil), valid...)
				copy(data[pos:], tc.invalid)
				dst := make([]byte, codec.MaxEncodedLen(len(data)))
				if _, _, err := codec.Forward(data, dst); err == nil {
					t.Fatal("invalid interior UTF accepted")
				}
				// Reusing the encoder after a failed block must not retain partial frequencies.
				n, _, err := codec.Forward(valid, dst)
				if err != nil || n != uint(len(valid)) {
					t.Fatalf("valid block after rejection: %d,%v", n, err)
				}
			})
		}
	}
}

func TestUTFCodecMalformedDictionaryAndAliases(t *testing.T) {
	for _, tc := range []struct {
		name    string
		encoded []byte
	}{
		{"zero-dictionary", []byte{0, 0, 0, 0, 1, 2, 3, 4}},
		{"oversized-dictionary", []byte{0, 0, 0x80, 0, 1, 2, 3, 4}},
		{"truncated-dictionary", []byte{0, 0, 0, 2, 0, 0, 65, 1}},
		{"invalid-packed-symbol", []byte{0, 0, 0, 1, 0xF8, 0, 0, 0, 1, 2, 3, 4}},
		{"undefined-alias", []byte{0, 0, 0, 1, 0, 0, 65, 1, 1, 2, 3, 4}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			codec, _ := NewUTFCodec()
			guard := bytes.Repeat([]byte{0xA5}, 66)
			if _, _, err := codec.Inverse(tc.encoded, guard[1:65:65]); err == nil {
				t.Fatal("malformed encoding accepted")
			}
			if guard[0] != 0xA5 || guard[65] != 0xA5 {
				t.Fatal("wrote outside destination")
			}
		})
	}
}

func TestUTFCodecMalformedTwoByteAliases(t *testing.T) {
	var alphabet []byte
	for i := 0; i < 129; i++ {
		alphabet = utf8.AppendRune(alphabet, rune(0x800+i))
	}
	input := bytes.Repeat(alphabet, 64)
	encoder, _ := NewUTFCodec()
	encoded := make([]byte, encoder.MaxEncodedLen(len(input)))
	_, _, err := encoder.Forward(input, encoded)
	if err != nil {
		t.Fatal(err)
	}
	if n := int(binary.BigEndian.Uint16(encoded[2:4])); n != 129 {
		t.Fatalf("dictionary size=%d", n)
	}
	dictionaryEnd := 4 + 3*129
	for _, aliases := range [][]byte{{0x80}, {0x80, 0xFF}} {
		t.Run(fmt.Sprintf("%x", aliases), func(t *testing.T) {
			malformed := append([]byte(nil), encoded[:dictionaryEnd]...)
			malformed[0], malformed[1] = 0, 0
			malformed = append(malformed, aliases...)
			malformed = append(malformed, 1, 2, 3, 4) // Four literal tail bytes.
			decoder, _ := NewUTFCodec()
			guarded := bytes.Repeat([]byte{0xA5}, 66)
			if _, _, err := decoder.Inverse(malformed, guarded[1:65:65]); err == nil {
				t.Fatal("invalid extended alias accepted")
			}
			if guarded[0] != 0xA5 || guarded[65] != 0xA5 {
				t.Fatal("wrote outside destination")
			}
		})
	}
}
