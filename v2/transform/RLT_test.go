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
	"encoding/hex"
	"encoding/json"
	"os"
	"testing"
)

func TestRLTEncodingPolicy(t *testing.T) {
	data, err := os.ReadFile("testdata/rlt-reference.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Name, Entropy string
		Segments      []struct {
			Hex   string
			Value byte
			Count int
		}
		Accepted      bool
		Read, Written uint
		Encoded       string
	}
	if err := json.Unmarshal(data, &cases); err != nil {
		t.Fatal(err)
	}
	if len(cases) == 0 {
		t.Fatal("empty reference corpus")
	}
	for _, tc := range cases {
		t.Run(tc.Name, func(t *testing.T) {
			var input []byte
			for _, s := range tc.Segments {
				if s.Hex != "" {
					literal, err := hex.DecodeString(s.Hex)
					if err != nil {
						t.Fatal(err)
					}
					input = append(input, literal...)
				} else {
					input = append(input, bytes.Repeat([]byte{s.Value}, s.Count)...)
				}
			}
			expected, err := hex.DecodeString(tc.Encoded)
			if err != nil {
				t.Fatal(err)
			}
			// Empty entropy tests the no-context constructor as well as contextual coders.
			codec, err := NewRLT()
			if tc.Entropy != "" {
				ctx := map[string]any{"entropy": tc.Entropy}
				codec, err = NewRLTWithCtx(&ctx)
			}
			if err != nil {
				t.Fatal(err)
			}
			capacity := codec.MaxEncodedLen(len(input))
			guarded := bytes.Repeat([]byte{0xA5}, capacity+2)
			dst := guarded[1 : capacity+1 : capacity+1]
			read, written, err := codec.Forward(input, dst)
			if (err == nil) != tc.Accepted || read != tc.Read || written != tc.Written {
				t.Fatalf("forward=(%d,%d,%v), want read=%d written=%d accepted=%v", read, written, err, tc.Read, tc.Written, tc.Accepted)
			}
			if written > uint(len(dst)) || !bytes.Equal(dst[:written], expected) {
				t.Fatal("encoding differs from C++ reference")
			}
			if guarded[0] != 0xA5 || guarded[len(guarded)-1] != 0xA5 {
				t.Fatal("forward wrote outside destination")
			}
			if !tc.Accepted {
				return
			}
			out := bytes.Repeat([]byte{0xA5}, len(input)+2)
			decoder, _ := NewRLT()
			n, m, err := decoder.Inverse(dst[:written], out[1:len(out)-1:len(out)-1])
			if err != nil || n != written || m != uint(len(input)) || !bytes.Equal(out[1:len(out)-1], input) {
				t.Fatalf("inverse=(%d,%d,%v): roundtrip mismatch", n, m, err)
			}
			if out[0] != 0xA5 || out[len(out)-1] != 0xA5 {
				t.Fatal("inverse wrote outside destination")
			}
		})
	}
}
