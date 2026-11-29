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

package io

import (
	"bytes"
	"errors"
	"fmt"
	stdio "io"
	"testing"
)

func TestReaderRejectsTruncatedStreams(t *testing.T) {
	input := bytes.Repeat([]byte("truncation regression payload"), 256)
	for _, transform := range []string{"NONE", "LZ", "BWT+FRZRLT"} {
		encoded := compressToBytes(t, input, transform, "HUFFMAN", 1024, 2, 32, false)
		// Prefixes omit required header/payload/terminator bytes. No requirement is
		// imposed on arbitrary byte mutations: some still describe valid streams.
		for _, cut := range []int{1, 3, 8, len(encoded) / 2, len(encoded) - 1} {
			t.Run(fmt.Sprintf("%s/cut%d", transform, cut), func(t *testing.T) {
				r, err := NewReader(stdio.NopCloser(bytes.NewReader(encoded[:cut])), 2)
				if err != nil {
					return
				}
				defer r.Close()
				var got []byte
				for calls := 0; calls <= len(input)+1; calls++ {
					guarded := bytes.Repeat([]byte{0xA5}, 259)
					n, err := r.Read(guarded[1:258:258])
					if n < 0 || n > 257 {
						t.Fatalf("invalid count %d", n)
					}
					if guarded[0] != 0xA5 || guarded[258] != 0xA5 {
						t.Fatal("wrote outside destination")
					}
					got = append(got, guarded[1:1+n]...)
					if len(got) > len(input) {
						t.Fatal("excess decoded data")
					}
					if err != nil {
						if errors.Is(err, stdio.EOF) {
							t.Fatal("truncated stream accepted as clean EOF")
						}
						return
					}
					if n == 0 {
						t.Fatal("reader made no progress")
					}
				}
				t.Fatal("reader failed to terminate")
			})
		}
	}
}

func TestBWTFRZRLTStreamRoundTrip(t *testing.T) {
	input := bytes.Repeat([]byte("banana bandana and repeated ranks\n"), 256)
	checkStreamChunks(t, input, "BWT+FRZRLT", "ANS0", 2, 32, []int{17, 1023, 7}, []int{3, 1025, 11})
}
