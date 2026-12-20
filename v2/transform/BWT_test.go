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
	"fmt"
	"math/rand"
	"testing"

	kanzi "github.com/flanglet/kanzi-go/v2"
)

func TestBWT(b *testing.T) {
	if err := testCorrectnessBWT(true, testing.Verbose()); err != nil {
		b.Errorf("seed base=0x425754: %v", err)
	}
}

func TestBWTS(b *testing.T) {
	if err := testCorrectnessBWT(false, testing.Verbose()); err != nil {
		b.Errorf("seed base=0x425754: %v", err)
	}
}

func TestTransformCapacityValidation(t *testing.T) {
	src := []byte{1, 2}
	dst := []byte{0x7E}

	tfBWT, _ := NewBWT()

	if _, _, err := tfBWT.Forward(src, dst); err == nil {
		t.Fatal("BWT should reject an undersized output buffer")
	}

	if _, _, err := tfBWT.Inverse(src, dst); err == nil {
		t.Fatal("BWT inverse should reject an undersized output buffer")
	}

	tfBWTS, _ := NewBWTS()

	if _, _, err := tfBWTS.Forward(src, dst); err == nil {
		t.Fatal("BWTS should reject an undersized output buffer")
	}

	if _, _, err := tfBWTS.Inverse(src, dst); err == nil {
		t.Fatal("BWTS inverse should reject an undersized output buffer")
	}

	tfSBRT, _ := NewSBRT(SBRT_MODE_RANK)

	if _, _, err := tfSBRT.Forward(src, dst); err == nil {
		t.Fatal("SBRT should reject an undersized output buffer")
	}

	if _, _, err := tfSBRT.Inverse(src, dst); err == nil {
		t.Fatal("SBRT inverse should reject an undersized output buffer")
	}
}

func TestBWTInvalidSecondaryIndex(t *testing.T) {
	const largeSize = 1024
	const smallSize = 256

	encoder, _ := NewBWT()
	decoder, _ := NewBWT()

	largeInput := make([]byte, largeSize)

	for i := range largeInput {
		largeInput[i] = byte(i)
	}

	largeTransform := make([]byte, largeSize)
	largeReverse := make([]byte, largeSize)

	if _, _, err := encoder.Forward(largeInput, largeTransform); err != nil {
		t.Fatalf("large forward failed: %v", err)
	}

	for i := 0; i < GetBWTChunks(largeSize); i++ {
		decoder.SetPrimaryIndex(i, encoder.PrimaryIndex(i))
	}

	if _, _, err := decoder.Inverse(largeTransform, largeReverse); err != nil {
		t.Fatalf("large inverse failed: %v", err)
	}

	smallInput := make([]byte, smallSize)

	for i := range smallInput {
		smallInput[i] = byte((i * 17) & 0xFF)
	}

	smallTransform := make([]byte, smallSize)
	smallReverse := make([]byte, smallSize)

	if _, _, err := encoder.Forward(smallInput, smallTransform); err != nil {
		t.Fatalf("small forward failed: %v", err)
	}

	for i := 0; i < GetBWTChunks(smallSize); i++ {
		decoder.SetPrimaryIndex(i, encoder.PrimaryIndex(i))
	}

	decoder.SetPrimaryIndex(1, uint(smallSize+1))

	if _, _, err := decoder.Inverse(smallTransform, smallReverse); err == nil {
		t.Fatal("inverse should reject a secondary index greater than the active block size")
	}
}

func testCorrectnessBWT(isBWT, verbose bool) error {
	if verbose {
		if isBWT {
			fmt.Println("Test BWT")
		} else {
			fmt.Println("Test BWTS")
		}
	}

	// Test behavior
	for ii := 1; ii <= 20; ii++ {
		if verbose {
			fmt.Printf("\nTest %v\n", ii)
		}

		rnd := rand.New(rand.NewSource(0x425754 + int64(ii)))

		var buf1 []byte
		var buf2 []byte
		var buf3 []byte

		if ii == 1 {
			buf1 = []byte("mississippi")
		} else if ii == 2 {
			buf1 = []byte("3.14159265358979323846264338327950288419716939937510")
		} else if ii == 3 {
			buf1 = []byte("SIX.MIXED.PIXIES.SIFT.SIXTY.PIXIE.DUST.BOXES")
		} else if ii < 19 {
			buf1 = make([]byte, 128)

			for i := range buf1 {
				buf1[i] = byte(65 + rnd.Intn(4*ii))
			}
		} else if ii < 20 {
			buf1 = make([]byte, _BWT_BLOCK_SIZE_THRESHOLD2/2)

			for i := range buf1 {
				buf1[i] = byte(i)
			}
		} else {
			buf1 = make([]byte, _BWT_BLOCK_SIZE_THRESHOLD2*2)

			for i := range buf1 {
				buf1[i] = byte(i)
			}
		}

		buf2 = make([]byte, len(buf1))
		buf3 = make([]byte, len(buf1))
		var tf kanzi.ByteTransform

		if isBWT {
			tf, _ = NewBWT()
		} else {
			tf, _ = NewBWTS()
		}

		str1 := string(buf1)

		if verbose {
			if len(str1) < 512 {
				fmt.Printf("Input:   %s\n", str1)
			}
		}

		_, _, err1 := tf.Forward(buf1, buf2)

		if err1 != nil {
			return fmt.Errorf("Error: %v\n", err1)
		}

		str2 := string(buf2)

		if verbose {
			if len(str2) < 512 {
				fmt.Printf("Encoded: %s", str2)
			}
		}

		if isBWT {
			bwt := tf.(*BWT)
			chunks := GetBWTChunks(len(buf1))
			pi := make([]uint, chunks)

			for i := range pi {
				pi[i] = bwt.PrimaryIndex(i)

				if verbose {
					fmt.Printf("(Primary index=%v)\n", pi[i])
				}
			}

			tf, _ = NewBWT()
			bwt = tf.(*BWT)

			for i := range pi {
				bwt.SetPrimaryIndex(i, pi[i])
			}
		} else {
			tf, _ = NewBWTS()

			if verbose {
				if len(str2) < 512 {
					fmt.Printf("Encoded: %s\n", str2)
				}
			}
		}

		_, _, err2 := tf.Inverse(buf2, buf3)

		if err2 != nil {
			return fmt.Errorf("Error: %v\n", err2)
		}

		str3 := string(buf3)

		if verbose {
			if len(str3) < 512 {
				fmt.Printf("Output:  %s\n", str3)
			}
		}

		if str1 == str3 {
			if verbose {
				fmt.Println("Identical")
			}
		} else {
			idx := -1

			for i := range buf1 {
				if buf1[i] != buf3[i] {
					idx = i
					break
				}
			}

			return fmt.Errorf("Different at index %v %v <-> %v", idx, buf1[idx], buf3[idx])
		}
	}

	return error(nil)
}
