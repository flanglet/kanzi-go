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
	"fmt"
	stdio "io"
	"testing"
)

func TestStreamChunkedRoundTrip(t *testing.T) {
	input := make([]byte, 3*1024+37)
	state := uint32(12345)
	for i := range input {
		state = state*1664525 + 1013904223
		switch i / 1024 {
		case 0:
			input[i] = 'a'
		case 1:
			input[i] = byte(state >> 24)
		default:
			input[i] = byte(i % 13)
		}
	}
	for _, pipeline := range [][2]string{{"LZ", "HUFFMAN"}, {"ROLZ", "NONE"}, {"BWT", "FPAQ"}} {
		for _, jobs := range []uint{1, 2, 4} {
			for _, checksum := range []uint{0, 32, 64} {
				for _, chunks := range []struct {
					name          string
					writes, reads []int
				}{
					{"whole", []int{len(input)}, []int{len(input) + 1}},
					{"one-byte", []int{1}, []int{1}},
					{"irregular", []int{17, 1023, 2, 511}, []int{3, 1025, 7, 64}},
				} {
					t.Run(fmt.Sprintf("%s/%s/jobs%d/checksum%d/%s", pipeline[0], pipeline[1], jobs, checksum, chunks.name), func(t *testing.T) {
						checkStreamChunks(t, input, pipeline[0], pipeline[1], jobs, checksum, chunks.writes, chunks.reads)
					})
				}
			}
		}
	}
	for _, size := range []int{0, 1023, 1024, 1025} {
		t.Run(fmt.Sprintf("length%d", size), func(t *testing.T) {
			checkStreamChunks(t, input[:size], "LZ", "ANS0", 2, 0, []int{17, 1023}, []int{1, 511})
		})
	}
}

func checkStreamChunks(t *testing.T, input []byte, transform, entropy string, jobs, checksum uint, writes, reads []int) {
	t.Helper()
	expected := append([]byte(nil), input...)
	compressed := &memoryWriteCloser{}
	w, err := NewWriter(compressed, transform, entropy, 1024, jobs, checksum, int64(len(input)), false)
	if err != nil {
		t.Fatal(err)
	}
	for pos, step := 0, 0; pos < len(input); step++ {
		end := min(pos+writes[step%len(writes)], len(input))
		n, err := w.Write(input[pos:end])
		if err != nil || n != end-pos {
			t.Fatalf("write at %d returned (%d, %v), want %d", pos, n, err, end-pos)
		}
		pos = end
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(input, expected) {
		t.Fatal("writer modified input")
	}
	r, err := NewReader(stdio.NopCloser(bytes.NewReader(compressed.data)), jobs)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	var got []byte
	for step := 0; ; step++ {
		size := reads[step%len(reads)]
		guarded := bytes.Repeat([]byte{0xA5}, size+2)
		buf := guarded[1 : len(guarded)-1]
		n, err := r.Read(buf)
		if n < 0 || n > len(buf) {
			t.Fatalf("invalid read count %d", n)
		}
		if guarded[0] != 0xA5 || guarded[len(guarded)-1] != 0xA5 {
			t.Fatal("read wrote outside destination")
		}
		got = append(got, buf[:n]...)
		if len(got) > len(expected) {
			t.Fatal("decoded excess data")
		}
		if err == stdio.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if n == 0 {
			t.Fatal("read made no progress")
		}
	}
	if !bytes.Equal(got, expected) {
		t.Fatalf("decoded bytes differ: got %d, want %d", len(got), len(expected))
	}
	buf := []byte{0xA5}
	if n, err := r.Read(buf); n != 0 || err != stdio.EOF || buf[0] != 0xA5 {
		t.Fatalf("read after EOF returned (%d, %v), byte=%x", n, err, buf[0])
	}
}
