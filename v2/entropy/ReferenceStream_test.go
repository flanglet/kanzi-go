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
	"fmt"
	"os"
	"testing"

	"github.com/flanglet/kanzi-go/v2/bitstream"
	"github.com/flanglet/kanzi-go/v2/internal"
)

// These streams come from Java, not the Go encoder under test. See testdata/README.md.
func TestDecodeReferenceStreams(t *testing.T) {
	want, err := os.ReadFile("testdata/reference-input.bin")
	if err != nil {
		t.Fatal(err)
	}
	for _, codec := range []struct {
		name string
		typ  uint32
	}{{"tpaq", TPAQ_TYPE}, {"tpaqx", TPAQX_TYPE}} {
		for _, version := range []uint{6, 7, 8} {
			t.Run(fmt.Sprintf("%s/v%d", codec.name, version), func(t *testing.T) {
				encoded, err := os.ReadFile(fmt.Sprintf("testdata/%s-v%d.bin", codec.name, version))
				if err != nil {
					t.Fatal(err)
				}
				ibs, err := bitstream.NewDefaultInputBitStream(internal.NewBufferStream(encoded), 16384)
				if err != nil {
					t.Fatal(err)
				}
				defer ibs.Close()
				name := "TPAQ"
				if codec.typ == TPAQX_TYPE {
					name = "TPAQX"
				}
				ctx := map[string]any{"entropy": name, "bsVersion": version, "blockSize": uint(32768), "size": uint(len(want))}
				decoder, err := NewEntropyDecoder(ibs, ctx, codec.typ)
				if err != nil {
					t.Fatal(err)
				}
				defer decoder.Dispose()
				guarded := bytes.Repeat([]byte{0xA5}, len(want)+2)
				got := guarded[1 : len(guarded)-1]
				n, err := decoder.Read(got)
				if err != nil || n != len(want) {
					t.Fatalf("decode returned (%d, %v), want (%d, nil)", n, err, len(want))
				}
				if !bytes.Equal(got, want) {
					t.Fatal("reference plaintext mismatch")
				}
				if guarded[0] != 0xA5 || guarded[len(guarded)-1] != 0xA5 {
					t.Fatal("wrote outside destination")
				}
			})
		}
	}
}
