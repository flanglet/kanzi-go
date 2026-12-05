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

package bitstream

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
)

// DefaultOutputBitStream is the default implementation of OutputBitStream
type DefaultOutputBitStream struct {
	closed    bool
	written   int64
	position  int    // index of current byte in buffer
	availBits uint   // bits not consumed in current
	current   uint64 // cached bits
	os        io.WriteCloser
	buffer    []byte
}

// NewDefaultOutputBitStream creates a bitstream for writing, using the provided stream as
// the underlying I/O object.
func NewDefaultOutputBitStream(stream io.WriteCloser, bufferSize uint) (*DefaultOutputBitStream, error) {
	if stream == nil {
		return nil, errors.New("Invalid null output stream parameter")
	}

	if bufferSize < 1024 {
		return nil, errors.New("Invalid buffer size parameter (must be at least 1024 bytes)")
	}

	if bufferSize > 1<<29 {
		return nil, errors.New("Invalid buffer size parameter (must be at most 536870912 bytes)")
	}

	if bufferSize&7 != 0 {
		return nil, errors.New("Invalid buffer size (must be a multiple of 8)")
	}

	this := &DefaultOutputBitStream{}
	this.buffer = make([]byte, bufferSize)
	this.os = stream
	this.availBits = 64

	return this, nil
}

// WriteBit writes the least significant bit of the input integer. Panics if the bitstream is closed
func (this *DefaultOutputBitStream) WriteBit(bit int) {
	if this.availBits <= 1 { // availBits = 0 if stream is closed => force push() => panic
		this.push(this.current | uint64(bit&1))
		this.current = 0
		this.availBits = 64
	} else {
		this.availBits--
		this.current |= (uint64(bit&1) << this.availBits)
	}
}

// WriteBits writes 'count' from 'value' to the bitstream.
// A zero count is a successful no-op, including when the bitstream is closed.
// Otherwise, panics if the bitstream is closed or 'count' is outside of [0..64].
// Returns the number of written bits.
func (this *DefaultOutputBitStream) WriteBits(value uint64, count uint) uint {
	if count == 0 {
		return 0
	}

	if count > 64 {
		panic(fmt.Errorf("Invalid bit count: %d (must be in [0..64])", count))
	}

	this.current |= ((value << (64 - count)) >> (64 - this.availBits))

	if count >= this.availBits {
		// Not enough spots available in 'current'
		remaining := count - this.availBits
		this.push(this.current)
		this.current = value << (64 - remaining)
		this.availBits = 64 - remaining
	} else {
		this.availBits -= count
	}

	return count
}

// WriteArray writes 'count' bits from 'bits' to the bitstream.
// Panics if the bitstream is closed or 'count' bigger than the number of bits
// in the 'bits' slice. Returns the number of written bits.
func (this *DefaultOutputBitStream) WriteArray(bits []byte, count uint) uint {
	if this.Closed() {
		panic(errors.New("Stream closed"))
	}

	if count > uint(len(bits)<<3) {
		panic(fmt.Errorf("Invalid length: %d (must be in [1..%d])", count, len(bits)<<3))
	}

	if count == 0 {
		return 0
	}

	remaining := int(count)
	start := 0

	// Byte aligned cursor ?
	if this.availBits&7 == 0 {
		// Flush whole bytes already cached in this.current into this.buffer
		for this.availBits < 64 {
			this.buffer[this.position] = byte(this.current >> 56)
			this.position++
			this.current <<= 8
			this.availBits += 8

			if this.position >= len(this.buffer)-8 {
				if err := this.flush(); err != nil {
					panic(err)
				}
			}
		}

		remBytes := remaining >> 3

		// For large aligned writes, flush the internal buffer and write directly
		// to the underlying stream to avoid an extra copy.
		if remBytes >= len(this.buffer) {
			if this.position > 0 {
				if err := this.flush(); err != nil {
					panic(err)
				}
			}

			buf := bits[start : start+remBytes]

			for len(buf) > 0 {
				n, err := this.os.Write(buf)

				if err != nil {
					panic(err)
				}

				if n <= 0 || n > len(buf) {
					panic(io.ErrShortWrite)
				}

				buf = buf[n:]
			}

			this.written += int64(remBytes) << 3
			start += remBytes
			remaining -= remBytes << 3
			remBytes = 0
		}

		// Copy any remaining whole bytes into the internal buffer
		maxPos := len(this.buffer) - 8

		for remBytes > 0 {
			space := maxPos - this.position

			if remBytes >= space {
				copy(this.buffer[this.position:], bits[start:start+space])
				start += space
				remBytes -= space
				remaining -= space << 3
				this.position = maxPos

				if err := this.flush(); err != nil {
					panic(err)
				}
			} else {
				copy(this.buffer[this.position:], bits[start:start+remBytes])
				start += remBytes
				this.position += remBytes
				remaining -= remBytes << 3
				break
			}
		}
	} else if remaining >= 64 {
		// Not byte aligned: flush whole bytes from this.current so usedBits (64 - availBits)
		// is in [1..7]. Each output byte then combines the low 'freeBits' of the previous
		// input byte with the high 'usedBits' of the next input byte.
		for this.availBits <= 56 {
			this.buffer[this.position] = byte(this.current >> 56)
			this.position++
			this.current <<= 8
			this.availBits += 8

			if this.position >= len(this.buffer)-8 {
				if err := this.flush(); err != nil {
					panic(err)
				}
			}
		}

		shr := 64 - this.availBits // usedBits in [1..7]
		shl := 8 - shr             // freeBits in [1..7]
		maxPos := len(this.buffer) - 8
		remBytes := remaining >> 3

		for remBytes > 0 {
			if this.position >= maxPos {
				if err := this.flush(); err != nil {
					panic(err)
				}
			}

			n := min(remBytes, maxPos-this.position)
			src := bits[start : start+n]
			dst := this.buffer[this.position : this.position+n]

			// First byte stitches the pending high bits in this.current with src[0]
			dst[0] = byte(uint(byte(this.current>>56)) | (uint(src[0]) >> shr))

			k := 1

			// Process 8 bytes at a time: shifting a big-endian 64-bit word left by 'shl'
			// aligns bytes 0..6 directly, leaving only the low 'shl' bits of byte 7 to OR in.
			for ; k+8 <= n; k += 8 {
				prev := binary.BigEndian.Uint64(src[k-1:])
				out := (prev << shl) | (uint64(src[k+7]) >> shr)
				binary.BigEndian.PutUint64(dst[k:], out)
			}

			// Scalar tail for the remaining < 8 bytes in this buffer chunk
			for ; k < n; k++ {
				dst[k] = byte((uint(src[k-1]) << shl) | (uint(src[k]) >> shr))
			}

			// Carry the unconsumed low 'shr' bits of the last written byte at the top of this.current
			this.current = uint64(byte(uint(src[n-1])<<shl)) << 56
			this.position += n
			start += n
			remBytes -= n
			remaining -= n << 3
		}
	}

	// Last bytes
	for remaining >= 8 {
		this.WriteBits(uint64(bits[start]), 8)
		start++
		remaining -= 8
	}

	if remaining > 0 {
		this.WriteBits(uint64(bits[start])>>uint(8-remaining), uint(remaining))
	}

	return count
}

// Push 64 bits into buffer.
func (this *DefaultOutputBitStream) push(val uint64) {
	binary.BigEndian.PutUint64(this.buffer[this.position:this.position+8], val)
	this.position += 8

	if this.position >= len(this.buffer)-8 {
		if err := this.flush(); err != nil {
			panic(err)
		}
	}
}

// Write buffer into underlying stream
func (this *DefaultOutputBitStream) flush() error {
	if this.Closed() {
		return errors.New("Stream closed")
	}

	if this.position > 0 {
		buf := this.buffer[0:this.position]

		for len(buf) > 0 {
			n, err := this.os.Write(buf)

			if err != nil {
				return err
			}

			if n <= 0 || n > len(buf) {
				return io.ErrShortWrite
			}

			buf = buf[n:]
		}

		this.written += (int64(this.position) << 3)
		this.position = 0
	}

	return nil
}

// Close prevents further writes
func (this *DefaultOutputBitStream) Close() error {
	if this.Closed() {
		return nil
	}

	savedBitIndex := this.availBits
	savedPosition := this.position
	savedCurrent := this.current

	// Push last bytes (the very last byte may be incomplete)
	for shift := uint(56); this.availBits < 64; shift -= 8 {
		this.buffer[this.position] = byte(this.current >> shift)
		this.position++
		this.availBits += 8
	}

	this.written -= int64(this.availBits - 64) // can be negative
	this.availBits = 64

	if err := this.flush(); err != nil {
		// Revert fields to allow subsequent attempts in case of transient failure
		this.availBits = savedBitIndex
		this.position = savedPosition
		this.current = savedCurrent
		return err
	}

	// Reset fields to force a flush() and trigger an error
	// on WriteBit() or WriteBits()
	this.closed = true
	this.position = 0
	this.availBits = 0
	this.written -= 64 // adjust because this.availBits = 0
	this.buffer = make([]byte, 8)
	return nil
}

// Written returns the number of bits written so far
func (this *DefaultOutputBitStream) Written() uint64 {
	// Number of bits flushed + bytes written in memory + bits written in memory
	return uint64(this.written + int64(this.position<<3) + int64(64-this.availBits))
}

// Closed says whether this stream can be written to
func (this *DefaultOutputBitStream) Closed() bool {
	return this.closed
}
