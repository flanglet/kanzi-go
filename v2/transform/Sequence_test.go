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
	"errors"
	"fmt"
	"testing"

	kanzi "github.com/flanglet/kanzi-go/v2"
)

type sequenceProbe struct {
	t      *testing.T
	id     byte
	reject bool
	calls  *[]string
}

func (p *sequenceProbe) MaxEncodedLen(n int) int { return n + 1 }
func (p *sequenceProbe) Forward(src, dst []byte) (uint, uint, error) {
	*p.calls = append(*p.calls, fmt.Sprintf("F%d", p.id))
	if len(dst) != len(src)+1 {
		p.t.Fatalf("stage %d destination=%d, want %d", p.id, len(dst), len(src)+1)
	}
	if p.reject {
		for i := range dst {
			dst[i] = 0xEE
		}
		return uint(len(src) / 2), uint(len(dst)), errors.New("intentional stage rejection")
	}
	copy(dst, src)
	dst[len(src)] = p.id
	return uint(len(src)), uint(len(src) + 1), nil
}
func (p *sequenceProbe) Inverse(src, dst []byte) (uint, uint, error) {
	*p.calls = append(*p.calls, fmt.Sprintf("I%d", p.id))
	if p.reject {
		p.t.Fatal("inverse called for rejected stage")
	}
	if len(src) == 0 || src[len(src)-1] != p.id {
		return 0, 0, errors.New("wrong inverse order")
	}
	copy(dst, src[:len(src)-1])
	return uint(len(src)), uint(len(src) - 1), nil
}

func TestSequenceStageFailureRecovery(t *testing.T) {
	for stages := 1; stages <= 8; stages++ {
		for mask := 0; mask < 1<<stages; mask++ {
			for _, spare := range []int{0, 32} {
				t.Run(fmt.Sprintf("stages%d/reject%x/spare%d", stages, mask, spare), func(t *testing.T) {
					original := []byte("sequence payload")
					storage := bytes.Repeat([]byte{0xA5}, len(original)+spare+2)
					src := storage[1 : 1+len(original) : 1+len(original)+spare]
					copy(src, original)
					var calls, wantCalls []string
					var probes []kanzi.ByteTransform
					expected := append([]byte(nil), original...)
					flags := byte(0xFF)
					for i := 0; i < stages; i++ {
						reject := mask&(1<<i) != 0
						probes = append(probes, &sequenceProbe{t, byte(i + 1), reject, &calls})
						wantCalls = append(wantCalls, fmt.Sprintf("F%d", i+1))
						if !reject {
							expected = append(expected, byte(i+1))
							flags &^= 1 << uint(7-i)
						}
					}
					seq, err := NewByteTransformSequence(probes)
					if err != nil {
						t.Fatal(err)
					}
					size := seq.MaxEncodedLen(len(src)) + 17
					guard := bytes.Repeat([]byte{0xA5}, size+2)
					dst := guard[1 : size+1 : size+1]
					n, m, err := seq.Forward(src, dst)
					if err != nil || n != uint(len(original)) || m != uint(len(expected)) || !bytes.Equal(dst[:m], expected) {
						t.Fatalf("forward=(%d,%d,%v) output=%x want=%x", n, m, err, dst[:m], expected)
					}
					if seq.SkipFlags() != flags {
						t.Fatalf("skip flags=%02x want=%02x", seq.SkipFlags(), flags)
					}
					if guard[0] != 0xA5 || guard[len(guard)-1] != 0xA5 || storage[0] != 0xA5 || storage[len(storage)-1] != 0xA5 {
						t.Fatal("forward wrote outside buffers")
					}
					for i := stages - 1; i >= 0; i-- {
						if mask&(1<<i) == 0 {
							wantCalls = append(wantCalls, fmt.Sprintf("I%d", i+1))
						}
					}
					// Inverse needs room for intermediate representations, including expanded stages.
					outGuard := bytes.Repeat([]byte{0xA5}, seq.MaxEncodedLen(len(original))+2)
					seq.SetSkipFlags(flags)
					n, k, err := seq.Inverse(append([]byte(nil), dst[:m]...), outGuard[1:len(outGuard)-1:len(outGuard)-1])
					if err != nil || n != m || k != uint(len(original)) || !bytes.Equal(outGuard[1:1+int(k)], original) {
						t.Fatalf("inverse=(%d,%d,%v)", n, k, err)
					}
					if outGuard[0] != 0xA5 || outGuard[len(outGuard)-1] != 0xA5 {
						t.Fatal("inverse wrote outside destination")
					}
					if fmt.Sprint(calls) != fmt.Sprint(wantCalls) {
						t.Fatalf("calls=%v want=%v", calls, wantCalls)
					}
				})
			}
		}
	}
}

type stageShrinkProbe struct{}

func (p *stageShrinkProbe) MaxEncodedLen(n int) int { return n }
func (p *stageShrinkProbe) Forward(src, dst []byte) (uint, uint, error) {
	copy(dst, src[:len(src)/2])
	return uint(len(src)), uint(len(src) / 2), nil
}
func (p *stageShrinkProbe) Inverse(src, dst []byte) (uint, uint, error) {
	return 0, 0, errors.New("not implemented")
}

type smallInputExpandingProbe struct{}

func (p *smallInputExpandingProbe) MaxEncodedLen(n int) int {
	if n < 16 {
		return 64
	}
	return n
}
func (p *smallInputExpandingProbe) Forward(src, dst []byte) (uint, uint, error) {
	return uint(len(src)), 32, nil
}
func (p *smallInputExpandingProbe) Inverse(src, dst []byte) (uint, uint, error) {
	return 0, 0, errors.New("not implemented")
}

func TestSequenceRejectsFinalOverflow(t *testing.T) {
	// Stage 0 shrinks 16 -> 8 into dst (len 16); stage 1 expands 8 -> 32 into a temp buffer (inIsDst == false),
	// exercising the final dst capacity guard without violating stage slice bounds.
	probes := []kanzi.ByteTransform{&stageShrinkProbe{}, &smallInputExpandingProbe{}}
	seq, err := NewByteTransformSequence(probes)
	if err != nil {
		t.Fatal(err)
	}
	src := make([]byte, 16)
	dst := make([]byte, seq.MaxEncodedLen(len(src)))
	n, m, err := seq.Forward(src, dst)
	if err == nil || n != 0 || m != 0 || seq.SkipFlags() != _TRANSFORM_SKIP_MASK {
		t.Fatalf("Forward=(%d,%d,%v) skip=%02x, want error and zero counts", n, m, err, seq.SkipFlags())
	}
}
