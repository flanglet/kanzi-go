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

// DefaultInputBitStream is the default implementation of InputBitStream
type DefaultInputBitStream struct {
	closed      bool
	read        int64
	position    int  // index of current byte (consumed if bitIndex == -1)
	availBits   uint // bits not consumed in current
	is          io.ReadCloser
	buffer      []byte
	maxPosition int
	current     uint64 // cached bits
	pendingErr  error
}

// NewDefaultInputBitStream creates a bitstream for reading, using the provided stream as
// the underlying I/O object.
func NewDefaultInputBitStream(stream io.ReadCloser, bufferSize uint) (*DefaultInputBitStream, error) {
	if stream == nil {
		return nil, errors.New("Invalid null input stream parameter")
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

	this := &DefaultInputBitStream{}
	this.buffer = make([]byte, bufferSize)
	this.is = stream
	this.availBits = 0
	this.maxPosition = -1
	return this, nil
}

// ReadBit returns the next bit
func (this *DefaultInputBitStream) ReadBit() int {
	if this.availBits == 0 {
		this.current, this.availBits = this.pull() // Panic if stream is closed
	}

	this.availBits--
	return int(this.current>>this.availBits) & 1
}

// ReadBits reads 'count' bits from the stream and returns them as an uint64.
// It panics if the count is outside of the [1..64] range or the stream is closed.
// Returns the number of bits read.
func (this *DefaultInputBitStream) ReadBits(count uint) uint64 {
	if count == 0 || count > 64 {
		panic(fmt.Errorf("Invalid bit count: %d (must be in [1..64])", count))
	}

	if count <= this.availBits {
		// Enough spots available in 'current'
		this.availBits -= count
		return (this.current >> this.availBits) & (0xFFFFFFFFFFFFFFFF >> (64 - count))
	}

	// Not enough spots available in 'current'
	count -= this.availBits
	res := this.current & (0xFFFFFFFFFFFFFFFF >> (64 - this.availBits))
	this.current, this.availBits = this.pull()
	return (res << count) | this.ReadBits(count) // handle this.availBits < count (at EOS)
}

// ReadArray reads 'count' bits from the stream and returns them to the 'bits'
// slice. It panics if the stream is closed or the number of bits to read exceeds
// the length of the 'bits' slice. Returns the number of bits read.
func (this *DefaultInputBitStream) ReadArray(bits []byte, count uint) uint {
	if this.Closed() {
		panic(errors.New("Stream closed"))
	}

	if count == 0 {
		return 0
	}

	remaining := int(count)
	start := 0

	// Byte aligned cursor ?
	if this.availBits&7 == 0 {
		// Drain any whole bytes already cached in this.current
		for this.availBits != 0 && remaining >= 8 {
			this.availBits -= 8
			bits[start] = byte(this.current >> this.availBits)
			start++
			remaining -= 8
		}

		if remaining >= 8 {
			availBytes := this.maxPosition + 1 - this.position
			remBytes := remaining >> 3

			// First drain any bytes still sitting in the internal buffer
			if availBytes > 0 {
				copyBytes := min(remBytes, availBytes)
				copy(bits[start:start+copyBytes], this.buffer[this.position:this.position+copyBytes])
				this.position += copyBytes
				start += copyBytes
				remBytes -= copyBytes
				remaining -= copyBytes << 3
			}

			// For large aligned reads, bypass the internal buffer and read directly
			// into the destination slice to avoid an extra copy.
			if remBytes >= len(this.buffer) {
				this.read += int64(this.position << 3)
				this.position = 0
				this.maxPosition = -1

				if this.pendingErr != nil {
					panic(this.pendingErr)
				}

				for remBytes >= len(this.buffer) {
					size, err := this.is.Read(bits[start : start+remBytes])

					if size <= 0 {
						if err != nil {
							panic(err)
						}

						panic(errors.New("No more data to read in the bitstream"))
					}

					this.read += int64(size << 3)
					start += size
					remBytes -= size
					remaining -= size << 3

					if err != nil {
						this.pendingErr = err
						break
					}
				}
			}

			// Refill the internal buffer for any remaining whole bytes
			for remBytes > 0 {
				got, err := this.readFromInputStream(len(this.buffer))

				if err != nil {
					panic(err)
				}

				copyBytes := min(remBytes, got)
				copy(bits[start:start+copyBytes], this.buffer[this.position:this.position+copyBytes])
				this.position += copyBytes
				start += copyBytes
				remBytes -= copyBytes
				remaining -= copyBytes << 3
			}
		}
	} else if remaining >= 64 {
		// Not byte aligned: drain whole bytes from this.current so availBits is in [1..7].
		// Each output byte then combines the low 'shr' bits of the previous input byte
		// with the high 'shl = 8 - shr' bits of the next input byte.
		for this.availBits >= 8 {
			this.availBits -= 8
			bits[start] = byte(this.current >> this.availBits)
			start++
			remaining -= 8
		}

		shr := this.availBits
		shl := 8 - shr
		remBytes := remaining >> 3

		for remBytes > 0 {
			if this.position > this.maxPosition {
				if _, err := this.readFromInputStream(len(this.buffer)); err != nil {
					panic(err)
				}
			}

			availBytes := this.maxPosition + 1 - this.position
			n := min(remBytes, availBytes)
			src := this.buffer[this.position : this.position+n]
			dst := bits[start : start+n]

			// First byte stitches the leftover bits in this.current with src[0]
			dst[0] = byte((uint(byte(this.current)) << shl) | (uint(src[0]) >> shr))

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

			// Carry the unconsumed low 'shr' bits of the last read byte in this.current
			this.current = uint64(src[n-1])
			this.position += n
			start += n
			remBytes -= n
			remaining -= n << 3
		}
	}

	// Last bytes
	for remaining >= 8 {
		bits[start] = byte(this.ReadBits(8))
		start++
		remaining -= 8
	}

	if remaining > 0 {
		bits[start] = byte(this.ReadBits(uint(remaining)) << uint(8-remaining))
	}

	return count
}

func (this *DefaultInputBitStream) readFromInputStream(count int) (int, error) {
	if this.Closed() {
		return 0, errors.New("Stream closed")
	}

	if count == 0 {
		return 0, nil
	}

	if this.pendingErr != nil {
		this.maxPosition = -1
		return 0, this.pendingErr
	}

	this.read += (int64(this.position << 3))
	size, err := this.is.Read(this.buffer[0:count])
	this.position = 0

	if size <= 0 {
		this.maxPosition = -1

		if err != nil {
			return 0, err
		}

		return 0, errors.New("No more data to read in the bitstream")
	}

	this.maxPosition = size - 1

	// Defer this.pendingErr until the buffered bytes are exhausted.
	this.pendingErr = err
	return size, nil
}

// HasMoreToRead returns false is the stream is closed or there is no
// more bit to read.
func (this *DefaultInputBitStream) HasMoreToRead() (bool, error) {
	if this.Closed() {
		return false, errors.New("Stream closed")
	}

	if this.position <= this.maxPosition || this.availBits != 0 {
		return true, nil
	}

	if this.pendingErr != nil {
		return false, this.pendingErr
	}

	_, err := this.readFromInputStream(len(this.buffer))
	return err == nil, err
}

// Pull 64 bits from buffer.
func (this *DefaultInputBitStream) pull() (uint64, uint) {
	if this.position > this.maxPosition {
		if _, err := this.readFromInputStream(len(this.buffer)); err != nil {
			panic(err)
		}
	}

	if this.position+7 > this.maxPosition {
		// End of stream: overshoot max position => adjust bit index
		shift := uint(this.maxPosition-this.position) << 3
		avail := shift + 8
		val := uint64(0)

		for this.position <= this.maxPosition {
			val |= (uint64(this.buffer[this.position]&0xFF) << shift)
			this.position++
			shift -= 8
		}

		return val, avail
	} else {
		// Regular processing, buffer length is multiple of 8
		this.position += 8
		return binary.BigEndian.Uint64(this.buffer[this.position-8 : this.position]), 64
	}

}

// Close prevents further reads (beyond the available bits)
func (this *DefaultInputBitStream) Close() error {
	if this.Closed() {
		return nil
	}

	this.closed = true

	// Reset fields to force a readFromInputStream() and trigger an error
	// on ReadBit() or ReadBits()
	this.read -= int64(this.availBits) // can be negative
	this.availBits = 0
	this.maxPosition = -1
	this.pendingErr = nil
	return nil
}

// Read returns the number of bits read so far
func (this *DefaultInputBitStream) Read() uint64 {
	return uint64(this.read + int64(this.position)<<3 - int64(this.availBits))
}

// Closed says whether this stream can be read from
func (this *DefaultInputBitStream) Closed() bool {
	return this.closed
}
