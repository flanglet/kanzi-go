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
	"encoding/binary"
	"fmt"
	internal "github.com/flanglet/kanzi-go/v2/internal"
	"math/bits"
)

const (
	_TPAQ_MAX_LENGTH            = 88
	_TPAQ_BUFFER_SIZE           = 64 * 1024 * 1024
	_TPAQ_HASH_SIZE             = 16 * 1024 * 1024
	_TPAQ_MASK_80808080         = int32(-2139062144) // 0x80808080
	_TPAQ_MASK_F0F0F000         = int32(-252645376)  // 0xF0F0F000
	_TPAQ_MASK_4F4FFFFF         = int32(1330642943)  // 0x4F4FFFFF
	_TPAQ_MASK_FFFF0000         = int32(-65536)      // 0xFFFF0000
	_TPAQ_HASH                  = int32(0x7FEB352D)
	_TPAQ_HASH_TAG              = uint32(0x9E3779B1)
	_TPAQ_LOGICAL_SHIFT_VERSION = uint(7)
	_TPAQ_BEGIN_LEARN_RATE      = 60 << 7
	_TPAQ_END_LEARN_RATE        = 11 << 7
)

// States represent a bit history within some context.
// State 0 is the starting state (no bits seen).
// States 1-30 represent all possible sequences of 1-4 bits.
// States 31-252 represent a pair of counts, (n0,n1), the number
//
//	of 0 and 1 bits respectively.  If n0+n1 < 16 then there are
//	two states for each pair, depending on if a 0 or 1 was the last
//	bit seen.
//
// If n0 and n1 are too large, then there is no state to represent this
// pair, so another state with about the same ratio of n0/n1 is substituted.
// Also, when a bit is observed and the count of the opposite bit is large,
// then part of this count is discarded to favor newer data over old.
var _TPAQ_STATE_TRANSITIONS = [][]uint8{
	// Bit 0
	{
		1, 3, 143, 4, 5, 6, 7, 8, 9, 10,
		11, 12, 13, 14, 15, 16, 17, 18, 19, 20,
		21, 22, 23, 24, 25, 26, 27, 28, 29, 30,
		31, 32, 33, 34, 35, 36, 37, 38, 39, 40,
		41, 42, 43, 44, 45, 46, 47, 48, 49, 50,
		51, 52, 47, 54, 55, 56, 57, 58, 59, 60,
		61, 62, 63, 64, 65, 66, 67, 68, 69, 6,
		71, 71, 71, 61, 75, 56, 77, 78, 77, 80,
		81, 82, 83, 84, 85, 86, 87, 88, 77, 90,
		91, 92, 80, 94, 95, 96, 97, 98, 99, 90,
		101, 94, 103, 101, 102, 104, 107, 104, 105, 108,
		111, 112, 113, 114, 115, 116, 92, 118, 94, 103,
		119, 122, 123, 94, 113, 126, 113, 128, 129, 114,
		131, 132, 112, 134, 111, 134, 110, 134, 134, 128,
		128, 142, 143, 115, 113, 142, 128, 148, 149, 79,
		148, 142, 148, 150, 155, 149, 157, 149, 159, 149,
		131, 101, 98, 115, 114, 91, 79, 58, 1, 170,
		129, 128, 110, 174, 128, 176, 129, 174, 179, 174,
		176, 141, 157, 179, 185, 157, 187, 188, 168, 151,
		191, 192, 188, 187, 172, 175, 170, 152, 185, 170,
		176, 170, 203, 148, 185, 203, 185, 192, 209, 188,
		211, 192, 213, 214, 188, 216, 168, 84, 54, 54,
		221, 54, 55, 85, 69, 63, 56, 86, 58, 230,
		231, 57, 229, 56, 224, 54, 54, 66, 58, 54,
		61, 57, 222, 78, 85, 82, 0, 0, 0, 0,
		0, 0, 0, 0, 0, 0,
	},
	// Bit 1
	{
		2, 163, 169, 163, 165, 89, 245, 217, 245, 245,
		233, 244, 227, 74, 221, 221, 218, 226, 243, 218,
		238, 242, 74, 238, 241, 240, 239, 224, 225, 221,
		232, 72, 224, 228, 223, 225, 238, 73, 167, 76,
		237, 234, 231, 72, 31, 63, 225, 237, 236, 235,
		53, 234, 53, 234, 229, 219, 229, 233, 232, 228,
		226, 72, 74, 222, 75, 220, 167, 57, 218, 70,
		168, 72, 73, 74, 217, 76, 167, 79, 79, 166,
		162, 162, 162, 162, 165, 89, 89, 165, 89, 162,
		93, 93, 93, 161, 100, 93, 93, 93, 93, 93,
		161, 102, 120, 104, 105, 106, 108, 106, 109, 110,
		160, 134, 108, 108, 126, 117, 117, 121, 119, 120,
		107, 124, 117, 117, 125, 127, 124, 139, 130, 124,
		133, 109, 110, 135, 110, 136, 137, 138, 127, 140,
		141, 145, 144, 124, 125, 146, 147, 151, 125, 150,
		127, 152, 153, 154, 156, 139, 158, 139, 156, 139,
		130, 117, 163, 164, 141, 163, 147, 2, 2, 199,
		171, 172, 173, 177, 175, 171, 171, 178, 180, 172,
		181, 182, 183, 184, 186, 178, 189, 181, 181, 190,
		193, 182, 182, 194, 195, 196, 197, 198, 169, 200,
		201, 202, 204, 180, 205, 206, 207, 208, 210, 194,
		212, 184, 215, 193, 184, 208, 193, 163, 219, 168,
		94, 217, 223, 224, 225, 76, 227, 217, 229, 219,
		79, 86, 165, 217, 214, 225, 216, 216, 234, 75,
		214, 237, 74, 74, 163, 217, 0, 0, 0, 0,
		0, 0, 0, 0, 0, 0,
	},
}

var _TPAQ_STATE_MAP = []int32{
	-31, -400, 406, -547, -642, -743, -827, -901,
	-901, -974, -945, -955, -1060, -1031, -1044, -956,
	-994, -1035, -1147, -1069, -1111, -1145, -1096, -1084,
	-1171, -1199, -1062, -1498, -1199, -1199, -1328, -1405,
	-1275, -1248, -1167, -1448, -1441, -1199, -1357, -1160,
	-1437, -1428, -1238, -1343, -1526, -1331, -1443, -2047,
	-2047, -2044, -2047, -2047, -2047, -232, -414, -573,
	-517, -768, -627, -666, -644, -740, -721, -829,
	-770, -963, -863, -1099, -811, -830, -277, -1036,
	-286, -218, -42, -411, 141, -1014, -1028, -226,
	-469, -540, -573, -581, -594, -610, -628, -711,
	-670, -144, -408, -485, -464, -173, -221, -310,
	-335, -375, -324, -413, -99, -179, -105, -150,
	-63, -9, 56, 83, 119, 144, 198, 118,
	-42, -96, -188, -285, -376, 107, -138, 38,
	-82, 186, -114, -190, 200, 327, 65, 406,
	108, -95, 308, 171, -18, 343, 135, 398,
	415, 464, 514, 494, 508, 519, 92, -123,
	343, 575, 585, 516, -7, -156, 209, 574,
	613, 621, 670, 107, 989, 210, 961, 246,
	254, -12, -108, 97, 281, -143, 41, 173,
	-209, 583, -55, 250, 354, 558, 43, 274,
	14, 488, 545, 84, 528, 519, 587, 634,
	663, 95, 700, 94, -184, 730, 742, 162,
	-10, 708, 692, 773, 707, 855, 811, 703,
	790, 871, 806, 9, 867, 840, 990, 1023,
	1409, 194, 1397, 183, 1462, 178, -23, 1403,
	247, 172, 1, -32, -170, 72, -508, -46,
	-365, -26, -146, 101, -18, -163, -422, -461,
	-146, -69, -78, -319, -334, -232, -99, 0,
	47, -74, 0, -452, 14, -57, 1, 1,
	1, 1, 1, 1, 1, 1, 1, 1,
}

var _TPAQ_MATCH_PRED = [_TPAQ_MAX_LENGTH]int32{
	0, 64, 128, 192, 256, 320, 384, 448,
	512, 576, 640, 704, 768, 832, 896, 960,
	1024, 1038, 1053, 1067, 1082, 1096, 1111, 1125,
	1139, 1154, 1168, 1183, 1197, 1211, 1226, 1240,
	1255, 1269, 1284, 1298, 1312, 1327, 1341, 1356,
	1370, 1385, 1399, 1413, 1428, 1442, 1457, 1471,
	1486, 1500, 1514, 1529, 1543, 1558, 1572, 1586,
	1601, 1615, 1630, 1644, 1659, 1673, 1687, 1702,
	1716, 1731, 1745, 1760, 1774, 1788, 1803, 1817,
	1832, 1846, 1861, 1875, 1889, 1904, 1918, 1933,
	1947, 1961, 1976, 1990, 2005, 2019, 2034, 2047,
}

func hashTPAQ(x, y int32) int32 {
	h := x*_TPAQ_HASH ^ y*_TPAQ_HASH
	return h>>1 ^ h>>9 ^ x>>2 ^ y>>3 ^ _TPAQ_HASH
}

func hashTPAQLogical(x, y int32) int32 {
	h := x*_TPAQ_HASH ^ y*_TPAQ_HASH
	return h>>1 ^ h>>9 ^ int32(uint32(x)>>2) ^ int32(uint32(y)>>3) ^ _TPAQ_HASH
}

const _TPAQ_FIELD_SEP_MASK uint64 = (1 << '\t') | (1 << ' ') | (1 << ',') | (1 << ';')

type tpaqFieldState struct {
	pos   int32  // start position in buffer on the previous line
	len   uint16 // byte length on the previous line
	score uint8  // vertical alignment confidence (0..255)
}

// tpaqModel is the internal probability model used by TPAQEncoder and TPAQDecoder.
// It uses a mixer to combine initial predictions derived for several
// local contexts and a secondary symbol estimation to improve the
// prediction from the mixer.
// Initially based on Tangelo 2.4 (by Jan Ondrus).
// PAQ8 is written by Matt Mahoney.
// See http://encode.su/threads/1738-TANGELO-new-compressor-(derived-from-PAQ8-FP8)
type tpaqModel struct {
	pr                   int   // next predicted value (0-4095)
	c0                   int32 // bitwise context: last 0-7 bits with a leading 1 (1-255)
	c4                   int32 // last 4 whole bytes, last is in low 8 bits
	c8                   int32 // last 8 to 4 whole bytes, last is in low 8 bits
	bpos                 uint  // number of bits in c0 (0-7)
	pos                  int32
	lineStart            int32
	stride               int32
	repeat               int32
	recordEnd            uint32
	fieldIdx             int32
	fieldStart           int32
	fieldOff             int32
	fieldHits            int32
	fields               [32]tpaqFieldState
	period               int32
	column               int32
	binCount             int32
	matchLen             int32
	matchPos             int32
	matchVal             int32
	hash                 int32
	minBypassLength      int32
	minBypassProbability int
	expectedByte         int
	pairIndex            uint32
	confidenceIndex      uint32
	watchMatch           bool
	attempted            bool
	byteStates           []uint8
	confidenceStates     []uint8
	byteProbs            [256]int32
	confidenceProbs      [256]int32
	bsVersion            uint
	statesMask           int32
	mixersMask           int32
	hashMask             int32
	bufferMask           int32
	sse0                 *LogisticAdaptiveProbMap
	sse1                 *LogisticAdaptiveProbMap
	mixers               []tpaqMixer
	mixer                *tpaqMixer // current mixer
	useDeadband          bool       // Version 8+ model behavior; version 7 keeps legacy updates and contexts.
	buffer               []uint8
	hashes               []int32 // hash table(context, buffer position)
	bigStatesMap         []uint8 // hash table(context, prediction)
	smallStatesMap0      []uint8 // hash table(context, prediction)
	smallStatesMap1      []uint8 // hash table(context, prediction)
	cp0                  *uint8  // context pointers
	cp1                  *uint8
	cp2                  *uint8
	cp3                  *uint8
	cp4                  *uint8
	cp5                  *uint8
	cp6                  *uint8
	ctx0                 int32 // contexts
	ctx1                 int32
	ctx2                 int32
	ctx3                 int32
	ctx4                 int32
	ctx5                 int32
	ctx6                 int32
	extra                bool
	useLogicalShift      bool
	useHashTag           bool
	hashTagMask          uint32
	pendingPrediction    bool
	pendingCp6           bool
	pendingCp6Bit        byte
	contextMatchLen      int32
	pendingSseBit        byte
	mp0, mp1, mp2, mp3   int32
	mp4, mp5, mp6, mp7   int32
	mpr                  int
	mlogit               int
}

func newTPAQModel(ctx *map[string]any, extra bool) (*tpaqModel, error) {
	this := &tpaqModel{
		extra:                extra,
		minBypassLength:      6,
		minBypassProbability: 4000,
	}
	statesSize := uint(1) << 28
	mixersSize := uint(1) << 12
	hashSize := uint(_TPAQ_HASH_SIZE)
	bsVersion := uint(8)
	extraMem := uint(0)

	if extra {
		extraMem = 1
	}

	bufferSize := uint(_TPAQ_BUFFER_SIZE)
	blockSizeForTag := uint(0)

	if ctx != nil {
		if val, containsKey := (*ctx)["tpaqBypassMinLength"]; containsKey {
			minLen, ok := val.(uint)

			if ok == false {
				return nil, fmt.Errorf("TPAQ predictor: invalid tpaqBypassMinLength parameter type")
			}

			this.minBypassLength = int32(minLen)
		}

		if val, containsKey := (*ctx)["tpaqBypassMinProbability"]; containsKey {
			minProb, ok := val.(uint)

			if ok == false {
				return nil, fmt.Errorf("TPAQ predictor: invalid tpaqBypassMinProbability parameter type")
			}

			this.minBypassProbability = int(minProb)
		}

		// Block size requested by the user
		// The user can request a big block size to force more states
		rbsz := uint(32768)

		if val, containsKey := (*ctx)["blockSize"]; containsKey {
			var ok bool
			rbsz, ok = val.(uint)

			if ok == false {
				return nil, fmt.Errorf("TPAQ predictor: invalid blockSize parameter type")
			}
		}

		rbsz = max(rbsz, 64)

		switch s := rbsz; {
		case s >= 64*1024*1024:
			statesSize = 1 << 28
		case s >= 16*1024*1024:
			statesSize = 1 << 27
		case s >= 4*1024*1024:
			statesSize = 1 << 26
		case s >= 1024*1024:
			statesSize = 1 << 24
		default:
			statesSize = 1 << 22
		}

		absz := rbsz

		// Actual size of the current block
		// Too many mixers hurts compression for small blocks.
		// Too few mixers hurts compression for big blocks.
		if val, containsKey := (*ctx)["size"]; containsKey {
			var ok bool
			absz, ok = val.(uint)

			if ok == false {
				return nil, fmt.Errorf("TPAQ predictor: invalid size parameter type")
			}
		}

		absz = max(absz, 64)
		blockSizeForTag = absz

		switch s := absz; {
		case s >= 32*1024*1024:
			mixersSize = 1 << 16
		case s >= 16*1024*1024:
			mixersSize = 1 << 15
		case s >= 8*1024*1024:
			mixersSize = 1 << 14
		case s >= 4*1024*1024:
			mixersSize = 1 << 13
		case s >= 1024*1024:
			mixersSize = 1 << 11
		default:
			mixersSize = 1 << 8
		}

		bufferSize = min(bufferSize, rbsz)
		mxsz := uint(1 << 30)

		if absz < (1 << 26) {
			mxsz = absz * 16
		}

		hashSize = min(hashSize, mxsz)

		if val, containsKey := (*ctx)["bsVersion"]; containsKey {
			var ok bool
			bsVersion, ok = val.(uint)

			if ok == false {
				return nil, fmt.Errorf("TPAQ predictor: invalid bsVersion parameter type")
			}
		}
	}

	if bsVersion > 6 {
		// The ring buffer and hash table use bit masks for indexing.
		// Normalize their sizes to powers of two before creating the masks.
		bufferSize = uint(1) << internal.Log2NoCheck(uint32(bufferSize))
		hashSize = uint(1) << internal.Log2NoCheck(uint32(hashSize))
	}

	this.bsVersion = bsVersion
	this.useDeadband = (ctx == nil) || (bsVersion >= 8)
	// Java and Go bitstreams generated in version 6 drifted from the C++ bitstreams.
	// Version 7 reconciles the implementations; version 8 adds deadband/byte-bypass/v8 contexts.
	this.useLogicalShift = (ctx == nil) || (bsVersion >= _TPAQ_LOGICAL_SHIFT_VERSION)

	mixerShift := uint(2)

	if bsVersion >= 8 {
		mixerShift = 3
	}

	mixersSize <<= (mixerShift * extraMem)
	statesSize <<= (2 * extraMem)
	hashSize <<= (2 * extraMem)

	// Cap hash size for java compatibility
	if bsVersion > 5 {
		hashSize = min(hashSize, 1024*1024*1024)
	}

	// Pack a 6-bit verification tag in bits 31..26 of hashes[] when the block fits
	// without wrapping over the initial zero padding.
	// v8 checks full c4 (findMatch requires len >= 4); v7 checks bytes [-3, -2] (c4 & 0x00FFFF00).
	tagPad := uint(2)
	this.hashTagMask = 0x00FFFF00

	if this.useDeadband {
		tagPad = 3
		this.hashTagMask = 0xFFFFFFFF
	}

	this.useHashTag = (bsVersion >= 7) && (blockSizeForTag > 0) &&
		(bufferSize > tagPad) && (blockSizeForTag <= bufferSize-tagPad)

	this.mixers = make([]tpaqMixer, mixersSize)

	for i := range this.mixers {
		this.mixers[i].init()
	}

	this.mixer = &this.mixers[0]
	this.pr = 2048
	this.c0 = 1
	this.bpos = 8
	this.mpr = 2048
	this.bigStatesMap = make([]uint8, statesSize)
	this.smallStatesMap0 = make([]uint8, 1<<16)
	this.smallStatesMap1 = make([]uint8, 1<<24)
	this.hashes = make([]int32, hashSize)
	this.buffer = make([]uint8, bufferSize)
	this.byteStates = make([]uint8, 65536)
	this.confidenceStates = make([]uint8, 1<<18)

	for i := range this.byteProbs {
		this.byteProbs[i] = 1 << 29
		this.confidenceProbs[i] = 1 << 29
	}

	this.statesMask = int32(statesSize - 1)
	this.mixersMask = int32(mixersSize-1) & ^1
	this.hashMask = int32(hashSize - 1)
	this.bufferMask = int32(bufferSize - 1)
	this.cp0 = &this.smallStatesMap0[0]
	this.cp1 = &this.smallStatesMap1[0]
	this.cp2 = &this.bigStatesMap[0]
	this.cp3 = &this.bigStatesMap[0]
	this.cp4 = &this.bigStatesMap[0]
	this.cp5 = &this.bigStatesMap[0]
	this.cp6 = &this.bigStatesMap[0]

	var err error

	if this.extra == true {
		this.sse0, err = newLogisticAdaptiveProbMap(256, 6)

		if err == nil {
			sse1Size := uint(65536)

			if bsVersion >= 8 {
				sse1Size = 262144
			}

			this.sse1, err = newLogisticAdaptiveProbMap(sse1Size, 7)
		}
	} else {
		this.sse0, err = newLogisticAdaptiveProbMap(256, 7)
	}

	return this, err
}

func (this *tpaqModel) updateBit(bit byte) {
	this.c0 += (this.c0 + int32(bit))
	this.bpos--
	this.computePrediction(true, bit)
}

func (this *tpaqModel) updateLastBit(bit byte) {
	updateState := this.mixer.update(int(bit), this.useDeadband, this.mpr,
		this.mp0, this.mp1, this.mp2, this.mp3, this.mp4, this.mp5, this.mp6, this.mp7)
	this.c0 += (this.c0 + int32(bit))
	this.bpos--
	this.advanceByte(int(this.c0 & 255))

	if updateState == true {
		table := _TPAQ_STATE_TRANSITIONS[bit]
		*this.cp0 = table[*this.cp0]
		*this.cp1 = table[*this.cp1]
		*this.cp2 = table[*this.cp2]
		*this.cp3 = table[*this.cp3]
		*this.cp4 = table[*this.cp4]
		*this.cp5 = table[*this.cp5]
	}

	// Retain the legacy ordering if cp6 aliases a state read for the next byte.
	this.pendingCp6 = this.extra && updateState
	this.pendingCp6Bit = bit
	this.pendingSseBit = bit
	this.pendingPrediction = true
}

func (this *tpaqModel) preparePrediction() {
	// If the code reaches bit prediction after a bypass candidate, its match flag was
	// rejected. Drop that match before predicting the byte's first bit.
	if this.attempted {
		this.attempted = false
		this.matchLen = 0
		this.contextMatchLen = 0
	}

	if this.pendingPrediction {
		this.prepareBytePrediction()
	}
}

func (this *tpaqModel) computePrediction(update bool, bit byte) {
	// Get initial predictions
	// It has been observed that accessing memory via [ctx ^ c] is significantly faster
	// on SandyBridge/Windows and slower on SkyLake/Linux except when [ctx & 255 == 0]
	// (with c < 256). Hence, use XOR for this.ctx5 which is the only context that fulfills
	// the condition.
	y := int(bit)
	table := _TPAQ_STATE_TRANSITIONS[bit]
	updateState := update && this.mixer.update(y, this.useDeadband, this.mpr,
		this.mp0, this.mp1, this.mp2, this.mp3, this.mp4, this.mp5, this.mp6, this.mp7)

	if updateState == true {
		*this.cp0 = table[*this.cp0]
		*this.cp1 = table[*this.cp1]
		*this.cp2 = table[*this.cp2]
		*this.cp3 = table[*this.cp3]
		*this.cp4 = table[*this.cp4]
		*this.cp5 = table[*this.cp5]
	}

	c := this.c0
	this.cp0 = &this.smallStatesMap0[this.ctx0+c]
	p0 := _TPAQ_STATE_MAP[*this.cp0]
	this.cp1 = &this.smallStatesMap1[this.ctx1+c]
	p1 := _TPAQ_STATE_MAP[*this.cp1]
	this.cp2 = &this.bigStatesMap[(this.ctx2+c)&this.statesMask]
	p2 := _TPAQ_STATE_MAP[*this.cp2]
	this.cp3 = &this.bigStatesMap[(this.ctx3+c)&this.statesMask]
	p3 := _TPAQ_STATE_MAP[*this.cp3]
	this.cp4 = &this.bigStatesMap[(this.ctx4+c)&this.statesMask]
	p4 := _TPAQ_STATE_MAP[*this.cp4]
	this.cp5 = &this.bigStatesMap[(this.ctx5^c)&this.statesMask]
	p5 := _TPAQ_STATE_MAP[*this.cp5]

	p7 := int32(0)

	if this.matchLen != 0 {
		p7 = this.getMatchContextPred()
	}

	var p int

	if this.extra == false {
		// Mix predictions using NN
		this.mp0 = p0
		this.mp1 = p1
		this.mp2 = p2
		this.mp3 = p3
		this.mp4 = p4
		this.mp5 = p5
		this.mp6 = p7
		this.mp7 = p7
		this.mlogit = this.mixer.getLogit(p0, p1, p2, p3, p4, p5, p7, p7)
		p = internal.Squash(this.mlogit)
		this.mpr = p

		// SSE (Secondary Symbol Estimation): v8+ runs unconditionally for TPAQ,
		// while v7 keeps the legacy binCount < (pos >> 3) gate.
		if this.useDeadband || (this.binCount < (this.pos >> 3)) {
			var pSse int

			if this.useDeadband {
				pSse = this.sse0.GetLogit(y, this.mlogit, int(c))
			} else {
				pSse = this.sse0.Get(y, p, int(c))
			}

			p = (3*pSse + p) >> 2
		}
	} else {
		// One more prediction
		if update && updateState {
			*this.cp6 = table[*this.cp6]
		} else if !update && this.pendingCp6 {
			*this.cp6 = _TPAQ_STATE_TRANSITIONS[this.pendingCp6Bit][*this.cp6]
			this.pendingCp6 = false
		}

		this.cp6 = &this.bigStatesMap[(this.ctx6+c)&this.statesMask]
		p6 := _TPAQ_STATE_MAP[*this.cp6]

		// Mix predictions using NN
		this.mp0 = p0
		this.mp1 = p1
		this.mp2 = p2
		this.mp3 = p3
		this.mp4 = p4
		this.mp5 = p5
		this.mp6 = p6
		this.mp7 = p7
		this.mlogit = this.mixer.getLogit(p0, p1, p2, p3, p4, p5, p6, p7)
		p = internal.Squash(this.mlogit)
		this.mpr = p

		// SSE (Secondary Symbol Estimation)
		sse1Ctx := int(this.ctx0 + c)

		if this.bsVersion >= 8 {
			if (this.c4 & 0xFF) == ((this.c4 >> 8) & 0xFF) {
				sse1Ctx += 65536
			}

			if this.matchLen > 0 {
				sse1Ctx += 131072
			}
		}

		if this.binCount < (this.pos >> 3) {
			if this.useDeadband {
				p = this.sse1.GetLogit(y, this.mlogit, sse1Ctx)
			} else {
				p = this.sse1.Get(y, p, sse1Ctx)
			}
		} else if (this.bsVersion >= 8) || (this.binCount >= (this.pos >> 2)) {
			var pSse int

			if this.useDeadband {
				pSse = this.sse0.GetLogit(y, this.mlogit, int(c))
			} else {
				pSse = this.sse0.Get(y, p, int(c))
			}

			p = (3*pSse + p) >> 2
			p = (3*this.sse1.Get(y, p, sse1Ctx) + p) >> 2
		} else {
			var pSse int

			if this.useDeadband {
				pSse = this.sse1.GetLogit(y, this.mlogit, sse1Ctx)
			} else {
				pSse = this.sse1.Get(y, p, sse1Ctx)
			}

			p = (3*pSse + p) >> 2
		}
	}

	this.pr = p + int(uint32(p-2048)>>31)
}

// Sum how much each byte differs from the byte k positions earlier (wrapping around 256)
// over the 1 KiB window ending at end.
func (this *tpaqModel) deltaSum(end, k int32) int {
	sum := 0

	for i := end - 1024; i < end; i++ {
		d := (int(this.buffer[i&this.bufferMask]) - int(this.buffer[(i-k)&this.bufferMask])) & 0xFF

		if d <= 128 {
			sum += d
		} else {
			sum += 256 - d
		}
	}

	return sum
}

// Compare the candidate stride with its neighbor to reject runs and padding.
func (this *tpaqModel) checkPeriod(end, period int32) bool {
	// For 3- and 4-byte audio/image samples, check that over this 1 KiB window
	// the average byte change at period is < 48/byte, < 60% of both neighbors,
	// and at least 1.5/byte (3 * 512 = 1536) smaller than both neighbors.
	if period == 3 || period == 4 {
		dk := this.deltaSum(end, period)
		adj := this.deltaSum(end, period-1)
		dp := this.deltaSum(end, period+1)

		if dp < adj {
			adj = dp
		}

		return dk < 48*1024 && dk*5 < adj*3 && adj-dk > 3*512
	}

	hits := 0
	adjacent := 0

	for i := end - 1024; i < end; i++ {
		b := this.buffer[i&this.bufferMask]

		if b == this.buffer[(i-period)&this.bufferMask] {
			hits++
		}

		if b == this.buffer[(i-period-1)&this.bufferMask] {
			adjacent++
		}
	}

	return hits > 128 && hits > 4*adjacent
}

// Detect a repeating binary record stride (2..128 bytes) by scanning the
// last 1 KiB ending at `end`, then confirming on earlier windows.
func (this *tpaqModel) detectPeriod(end int32) int32 {
	binWin := 0
	nonText := 0

	for i := end - 1024; i < end; i++ {
		b := this.buffer[i&this.bufferMask]

		if b >= 0x80 {
			binWin++
			nonText++
		} else if b < 32 && b != '\t' && b != '\n' && b != '\r' {
			nonText++
		}
	}

	// First check for 3-byte (RGB) or 4-byte (16-bit stereo audio / RGBA) sample spacing.
	if nonText >= 256 {
		bestK := int32(0)
		bestDk := 1 << 30
		prevEnd := end - 32768

		if end <= 32768 {
			prevEnd = end - 8192
		}

		for k := int32(3); k <= 4; k++ {
			if this.checkPeriod(end, k) && this.checkPeriod(prevEnd, k) {
				dk := this.deltaSum(end, k)

				// Skip 4-byte spacing if 2-byte spacing is already closer
				// (avoids mistaking 2-byte data for 4-byte data).
				if k == 4 && dk*5 >= this.deltaSum(end, 2)*3 {
					continue
				}

				if dk < bestDk {
					bestDk = dk
					bestK = k
				}
			}
		}

		if bestK != 0 {
			return bestK
		}
	}

	// Require >= 25% high-bit bytes for general binary record detection.
	if binWin < 256 {
		return 0
	}

	best := 0
	period := int32(0)
	total := 0

	for k := int32(1); k <= 128; k++ {
		hits := 0

		for i := end - 1024; i < end; i++ {
			if this.buffer[i&this.bufferMask] == this.buffer[(i-k)&this.bufferMask] {
				hits++
			}
		}

		total += hits

		// Prefer the shorter period when a multiple scores within 5%.
		if hits > best+best/20 {
			best = hits
			period = k
		}
	}

	// Require > 12.5% matches and a strong peak above mean (4x at 16 KiB, 8x at 128 KiB).
	mult := 16
	if end <= 32768 {
		mult = 32
	}

	if period < 2 || best <= 128 || best*mult <= total {
		return 0
	}

	if end <= 32768 {
		if this.checkPeriod(end-8192, period) && this.checkPeriod(end, period) {
			return period
		}

		return 0
	}

	if this.checkPeriod(end-32768, period) && this.checkPeriod(end-16384, period) && this.checkPeriod(end, period) {
		return period
	}

	return 0
}

// For structured files/records, score the finished field against the same
// field on the previous line, save its span for the next line, and reset counters.
func (this *tpaqModel) advanceField(endOfLine bool) {
	if this.fieldIdx < 32 {
		f := &this.fields[this.fieldIdx]
		if this.fieldOff > 0 && f.len > 0 && this.fieldHits*2 >= this.fieldOff {
			f.score = uint8(min(255, int(f.score)+16))
		} else if f.score > 24 {
			f.score -= 24
		} else {
			f.score = 0
		}
		f.pos = this.fieldStart
		f.len = uint16(min(this.fieldOff, 65535))
	}

	if endOfLine {
		for i := this.fieldIdx + 1; i < 32; i++ {
			this.fields[i].len = 0
			if this.fields[i].score > 24 {
				this.fields[i].score -= 24
			} else {
				this.fields[i].score = 0
			}
		}

		this.fieldIdx = 0
	} else {
		this.fieldIdx++
	}

	this.fieldStart = this.pos
	this.fieldOff = 0
	this.fieldHits = 0
}

func (this *tpaqModel) advanceByte(value int) {
	this.contextMatchLen = this.matchLen
	this.buffer[this.pos&this.bufferMask] = uint8(value)
	this.pos++

	// Track active binary period (recheck every 64 KiB) or probe at 16 KiB and 128 KiB.
	if this.period != 0 {
		this.column++

		if this.column == this.period {
			this.column = 0
		}

		if (this.pos&0xFFFF) == 0 && !this.checkPeriod(this.pos, this.period) {
			this.period = 0
			this.column = 0
		}
	} else if (this.pos == 16384 || this.pos == 131072) && this.bsVersion >= 8 &&
		this.bufferMask >= this.pos-1 {
		this.period = this.detectPeriod(this.pos)
	}

	// Track fixed-width lines and variable-length delimited fields in structured text records.
	if this.bsVersion >= 8 {
		if value == '\n' {
			length := this.pos - this.lineStart
			if length == this.stride {
				this.repeat++
			} else {
				this.repeat = 0
			}
			this.stride = length
			this.lineStart = this.pos

			// Cache the exclusive end of the eligible record once per line.
			this.recordEnd = 0
			if this.repeat >= 2 && length >= 8 && length <= 1024 {
				this.recordEnd = uint32(this.pos) + uint32(length)
			}

			if this.period == 0 && this.binCount < (this.pos>>2) {
				this.advanceField(true)
			}
		} else if this.period == 0 && this.binCount < (this.pos>>2) {
			// Common structured record separators: space, tab, comma, semicolon, pipe.
			isSep := (uint(value) < 64 && ((_TPAQ_FIELD_SEP_MASK>>uint(value))&1) != 0) || value == '|'

			if isSep {
				if value != ' ' || (this.c4&0xFF) != ' ' {
					this.advanceField(false)
				} else {
					this.fieldStart = this.pos
				}
			} else if value != '\r' {
				// Count bytes matching the previous line at the same (field, offset).
				if this.fieldIdx < 32 {
					f := &this.fields[this.fieldIdx]

					if this.fieldOff < int32(f.len) && uint32(this.pos-f.pos) <= uint32(this.bufferMask) {
						ab := int(this.buffer[(f.pos+this.fieldOff)&this.bufferMask])
						if value == ab || (uint(value-'0') < 10 && uint(ab-'0') < 10) {
							this.fieldHits++
						}
					}
				}

				this.fieldOff++
			}
		}
	}

	this.c8 = (this.c8 << 8) | ((this.c4 >> 24) & 0xFF)
	this.c4 = (this.c4 << 8) | int32(value&0xFF)
	this.hash = (((this.hash * _TPAQ_HASH) << 4) + this.c4) & this.hashMask
	this.c0 = 1
	this.bpos = 8
	this.binCount += ((this.c4 >> 7) & 1)

	this.findMatch()

	// matchVal is only consumed when matchLen > 0; avoid reading buffer on misses.
	if this.matchLen > 0 {
		this.matchVal = int32(this.buffer[this.matchPos&this.bufferMask]) | 0x100
	}

	// Keep track of current position (with optional 6-bit tag in bits 31..26)
	if this.useHashTag {
		tag := ((uint32(this.c4) & this.hashTagMask) * _TPAQ_HASH_TAG) & 0xFC000000
		this.hashes[this.hash] = int32(tag) | this.pos
	} else {
		this.hashes[this.hash] = this.pos
	}
}

func (this *tpaqModel) skipByte(value int) {
	// The byte flag is coded outside the bit predictor. Complete the one
	// deferred state transition from the preceding byte, then advance the
	// byte contexts without running eight bit-level updates.
	if this.pendingCp6 {
		*this.cp6 = _TPAQ_STATE_TRANSITIONS[this.pendingCp6Bit][*this.cp6]
		this.pendingCp6 = false
	}

	this.advanceByte(value)
	this.pendingPrediction = true
}

func (this *tpaqModel) getByteBypassProbability() (int, int) {
	this.attempted = false
	this.watchMatch = (this.matchLen >= this.minBypassLength) && (this.matchLen > 0)

	// A negative result makes the caller use the regular eight-bit path.
	if this.watchMatch == false {
		return -1, 0
	}

	this.expectedByte = int(this.matchVal & 255)
	this.pairIndex = (uint32(this.c4&255) << 8) | uint32(this.expectedByte)
	this.confidenceIndex = uint32(this.hash) & ((1 << 18) - 1)
	p1 := int(uint32(this.byteProbs[this.byteStates[this.pairIndex]]) >> 18)
	p2 := int(uint32(this.confidenceProbs[this.confidenceStates[this.confidenceIndex]]) >> 18)
	p := (p1 + 7*p2 + 4) >> 3

	if p <= this.minBypassProbability {
		return -1, 0
	}

	this.attempted = true

	if p < 4095 {
		return p, this.expectedByte
	}

	return 4095, this.expectedByte
}

func (this *tpaqModel) updateByteBypass(value int) bool {
	if this.watchMatch == false {
		this.attempted = false
		return false
	}

	matched := value == this.expectedByte
	s1 := this.byteStates[this.pairIndex]
	s2 := this.confidenceStates[this.confidenceIndex]
	y := int32(0)

	if matched {
		y = 1
	}

	this.byteProbs[s1] += ((y << 30) - this.byteProbs[s1]) >> 10
	this.confidenceProbs[s2] += ((y << 30) - this.confidenceProbs[s2]) >> 10
	this.byteStates[this.pairIndex] = _TPAQ_STATE_TRANSITIONS[y][s1]
	this.confidenceStates[this.confidenceIndex] = _TPAQ_STATE_TRANSITIONS[y][s2]
	bypass := this.attempted && matched
	this.attempted = false
	return bypass
}

func (this *tpaqModel) setBinaryContext6() {
	if this.useLogicalShift {
		this.ctx6 = hashTPAQLogical(this.c4&_TPAQ_MASK_FFFF0000, int32(uint32(this.c8)>>16))
	} else {
		this.ctx6 = hashTPAQ(this.c4&_TPAQ_MASK_FFFF0000, this.c8>>16)
	}
}

func (this *tpaqModel) prepareBytePrediction() {
	this.pendingPrediction = false
	this.ctx2 = createContext(2, this.c4&0x00FFFFFF)
	this.ctx3 = createContext(3, this.c4)

	// For periodic binary data, mix by column and use the preceding record.
	if this.period != 0 {
		col := this.column
		above := int32(this.buffer[(this.pos-this.period)&this.bufferMask])
		this.ctx1 = ((col << 8) | (this.c4 & 0xFF)) << 8
		this.ctx4 = createContext(4, (col<<8)|above)
		this.ctx5 = createContext(5, (col<<16)|(this.c4&0xFFFF))

		// For 3- and 4-byte audio/image samples, predict the next byte by continuing
		// the trend of the last two samples in the same channel, and pick a mixer
		// by channel, brightness/level band, and match state.
		if this.period == 3 || this.period == 4 {
			prev2 := int32(this.buffer[(this.pos-(this.period<<1))&this.bufferMask])
			pred := (2*above - prev2) & 0xFF
			this.ctx0 = pred << 8
			mIdx := (((col << 3) | (above >> 5)) << 1) & this.mixersMask

			if this.contextMatchLen != 0 {
				mIdx++
			}

			this.mixer = &this.mixers[mIdx]
		} else {
			this.ctx0 = col << 8
			this.mixer = &this.mixers[(col<<1)&this.mixersMask]
		}

		if this.extra == true {
			this.setBinaryContext6()
		}

		this.computePrediction(false, this.pendingSseBit)
		return
	}

	// Select Neural Net
	if this.contextMatchLen != 0 {
		this.mixer = &this.mixers[(this.c4&this.mixersMask)+1]
	} else {
		this.mixer = &this.mixers[this.c4&this.mixersMask]
	}

	// Add contexts to NN
	this.ctx0 = (this.c4 & 0xFF) << 8
	this.ctx1 = (this.c4 & 0xFFFF) << 8

	if this.binCount < this.pos>>2 {
		// Mostly text or mixed
		if !this.extra && this.useDeadband && this.contextMatchLen == 0 {
			this.ctx4 = createContext(4, int32(uint32(this.c4)&0xF0F0F0FF))
		} else {
			this.ctx4 = createContext(this.ctx1, this.c4^(this.c8&0xFFFF))
		}

		this.ctx5 = this.c8 & _TPAQ_MASK_F0F0F000

		if this.useLogicalShift {
			this.ctx5 |= int32(uint32(this.c4&_TPAQ_MASK_F0F0F000) >> 4)
		} else {
			this.ctx5 |= (this.c4 & _TPAQ_MASK_F0F0F000) >> 4
		}

		if this.extra == true {
			var h1, h2 int32

			if this.c4&_TPAQ_MASK_80808080 == 0 {
				h1 = this.c4 & _TPAQ_MASK_4F4FFFFF
			} else {
				h1 = this.c4 & _TPAQ_MASK_80808080
			}

			if this.c8&_TPAQ_MASK_80808080 == 0 {
				h2 = this.c8 & _TPAQ_MASK_4F4FFFFF
			} else {
				h2 = this.c8 & _TPAQ_MASK_80808080
			}

			if this.useLogicalShift {
				this.ctx6 = hashTPAQLogical(h1<<2, int32(uint32(h2)>>2))
			} else {
				this.ctx6 = hashTPAQ(h1<<2, h2>>2)
			}
		}
	} else {
		// Mostly binary
		this.ctx4 = createContext(_TPAQ_HASH+this.contextMatchLen, this.c4^(this.c4&0x000FFFFF))
		this.ctx5 = this.ctx0 | (this.c8 << 16)

		if this.extra == true {
			this.setBinaryContext6()
		}
	}

	// In fixed-width records, the byte above often predicts the next byte.
	// Require three equal-length lines before using a column-specific
	// context and mixer to avoid accidental matches in ordinary text.
	if (this.extra || this.binCount < this.pos>>2) && uint32(this.pos) < this.recordEnd {
		col := this.pos - this.lineStart
		above := int32(this.buffer[(this.pos-this.stride)&this.bufferMask])
		if this.extra && this.bsVersion >= 8 {
			this.ctx4 = createContext(_TPAQ_HASH+this.contextMatchLen, this.c4^(this.c4&0x000FFFFF))
		}
		this.ctx5 = createContext(5, int32(uint32(col)*0x9E3779B1)^(above<<16)^(this.c4&0xFFFF))
		idx := ((col*257 + (this.c4 & 0xFF)) << 1) & this.mixersMask
		if this.contextMatchLen != 0 {
			idx++
		}
		this.mixer = &this.mixers[idx]
	} else if this.bsVersion >= 8 && this.binCount < this.pos>>2 && this.fieldIdx < 32 {
		// In variable-length structured files/records (logs, CSVs), align
		// high-confidence fields with the previous line's same field.
		f := &this.fields[this.fieldIdx]

		// Activate once vertical alignment confidence reaches 64 (~4 aligned lines),
		// up through the previous field's trailing separator, while still in the ring buffer.
		if f.score >= 64 && this.fieldOff <= int32(f.len) && uint32(this.pos-f.pos) <= uint32(this.bufferMask) {
			// Fetch the byte at the same (field, offset) on the previous line and pack
			// (fieldIdx, clamped offset) into a 10-bit position ID to index ctx5 and the mixer.
			above := int32(this.buffer[(f.pos+this.fieldOff)&this.bufferMask])
			fid := (this.fieldIdx << 5) | min(this.fieldOff, 31)
			this.ctx5 = createContext(5, int32(uint32(fid)*0x9E3779B1)^(above<<16)^(this.c4&0xFFFF))
			idx := ((fid*257 + (this.c4 & 0xFF)) << 1) & this.mixersMask
			if this.contextMatchLen != 0 {
				idx++
			}
			this.mixer = &this.mixers[idx]
		}
	}

	this.computePrediction(false, this.pendingSseBit)
}

func (this *tpaqModel) prediction() int {
	return this.pr
}

func (this *tpaqModel) findMatch() {
	// Update ongoing sequence match or detect match in the buffer (LZ like)
	if this.matchLen > 0 {
		if this.matchLen < _TPAQ_MAX_LENGTH {
			this.matchLen++
		}

		this.matchPos++
		return
	}

	// Retrieve match position
	entry := this.hashes[this.hash]

	if entry == 0 {
		return
	}

	if this.useHashTag {
		if ((uint32(entry) ^ ((uint32(this.c4) & this.hashTagMask) * _TPAQ_HASH_TAG)) & 0xFC000000) != 0 {
			return
		}

		this.matchPos = entry & 0x03FFFFFF
	} else {
		this.matchPos = entry
	}

	// Detect match
	if this.matchPos != 0 && uint32(this.pos-this.matchPos) <= uint32(this.bufferMask) {
		start := int32(2)

		if this.useDeadband {
			start = 1
		}

		maxR := int32(_TPAQ_MAX_LENGTH) + start - 1
		r := start

		// Compare 8 bytes at once when both logical ranges are physically
		// contiguous. Wrapping ranges use the scalar path below.
		for r+7 <= maxR {
			p0 := (this.pos - r - 7) & this.bufferMask
			p1 := (this.matchPos - r - 7) & this.bufferMask

			if p0 > this.bufferMask-7 || p1 > this.bufferMask-7 {
				break
			}

			// Read as big endian so the newest byte (pos - r) is in the low bits,
			// allowing TrailingZeros64() to count backward matching bytes directly.
			diff := binary.BigEndian.Uint64(this.buffer[p0:]) ^ binary.BigEndian.Uint64(this.buffer[p1:])

			if diff != 0 {
				length := (r - start) + int32(bits.TrailingZeros64(diff)>>3)

				if this.useDeadband {
					if length >= 4 {
						this.matchLen = length - 1
					} else {
						this.matchLen = 0
					}
				} else {
					this.matchLen = length &^ 1
				}

				return
			}

			r += 8
		}

		for r <= maxR {
			if this.buffer[(this.pos-r)&this.bufferMask] != this.buffer[(this.matchPos-r)&this.bufferMask] {
				break
			}

			r++
		}

		length := r - start

		if this.useDeadband {
			if length >= 4 {
				this.matchLen = length - 1
			} else {
				this.matchLen = 0
			}
		} else {
			this.matchLen = length &^ 1
		}
	}
}

// Get a squashed prediction (in [-2047..2048]) from the match model
func (this *tpaqModel) getMatchContextPred() int32 {
	m := this.matchVal >> (this.bpos - 1)

	if this.c0 == m>>1 {
		p := _TPAQ_MATCH_PRED[this.matchLen-1]

		if (m & 1) == 0 {
			return -p
		}

		return p
	}

	this.matchLen = 0
	return 0
}

func createContext(ctxID, cx int32) int32 {
	c := uint32(cx*987654323 + ctxID)
	return int32(bits.RotateLeft32(c, 16)*123456791) + ctxID
}

// tpaqMixer a mixer that combines models using neural networks with 8 inputs.
// Per-bit scratch inputs/outputs live on tpaqModel to keep each mixer compact.
type tpaqMixer struct {
	skew                           int32
	w0, w1, w2, w3, w4, w5, w6, w7 int32
	learnRate                      int32
}

func (this *tpaqMixer) init() {
	this.skew = 0
	this.w0 = 32768
	this.w1 = 32768
	this.w2 = 32768
	this.w3 = 32768
	this.w4 = 32768
	this.w5 = 32768
	this.w6 = 32768
	this.w7 = 32768
	this.learnRate = _TPAQ_BEGIN_LEARN_RATE
}

// Adjust weights to minimize coding cost of last prediction
func (this *tpaqMixer) update(bit int, useDeadband bool, pr int,
	p0, p1, p2, p3, p4, p5, p6, p7 int32) bool {
	errorVal := (bit << 12) - pr

	if useDeadband && errorVal >= -64 && errorVal <= 64 {
		return false
	}

	err := (int32(errorVal) * this.learnRate) >> 10

	if err == 0 {
		return true
	}

	// Quickly decaying learn rate
	this.learnRate -= int32(uint32(_TPAQ_END_LEARN_RATE-this.learnRate) >> 31)
	this.skew += err

	// Train Neural Network: update weights
	this.w0 += ((p0 * err) >> 12)
	this.w1 += ((p1 * err) >> 12)
	this.w2 += ((p2 * err) >> 12)
	this.w3 += ((p3 * err) >> 12)
	this.w4 += ((p4 * err) >> 12)
	this.w5 += ((p5 * err) >> 12)
	this.w6 += ((p6 * err) >> 12)
	this.w7 += ((p7 * err) >> 12)
	return true
}

// Returns the logit prediction by mixing the predictions provided as input
func (this *tpaqMixer) getLogit(p0, p1, p2, p3, p4, p5, p6, p7 int32) int {
	// Neural Network dot product (sum weights*inputs)
	return int((this.w0*p0 + this.w1*p1 + this.w2*p2 + this.w3*p3 +
		this.w4*p4 + this.w5*p5 + this.w6*p6 + this.w7*p7 +
		this.skew + 65536) >> 17)
}
