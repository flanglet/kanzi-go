/*
Copyright 2011-2026 Frederic Langlet
Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

                http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package entropy

import "errors"

const (
	_CM_MODEL_FAST_RATE   = 2
	_CM_MODEL_MEDIUM_RATE = 4
	_CM_MODEL_SLOW_RATE   = 6
	_CM_MODEL_PSCALE      = 65536
)

// cmEntropyModel holds the adaptive order-0, order-1, and SSE tables shared by
// CMEntropyEncoder and CMEntropyDecoder.
type cmEntropyModel struct {
	c1        byte
	c2        byte
	runMask   int
	bsVersion uint
	counter1  [256][257]uint16
	counter2  [1024][17]int32
}

func resolveCMVersion(ctx *map[string]any) (uint, error) {
	if ctx != nil {
		if val, ok := (*ctx)["bsVersion"]; ok {
			version, ok := val.(uint)
			if !ok {
				return 0, errors.New("CM codec: invalid bsVersion parameter type")
			}
			return version, nil
		}
	}
	return 8, nil
}

func newCMEntropyModel(ctx *map[string]any, forceV8 bool) (*cmEntropyModel, error) {
	bsVersion, err := resolveCMVersion(ctx)
	if err != nil {
		return nil, err
	}
	if forceV8 {
		bsVersion = 8
	}

	m := &cmEntropyModel{bsVersion: bsVersion}
	offset := int32(0)
	sseCount := 512
	if bsVersion >= 8 {
		offset = 2048
		sseCount = 1024
	}
	last := int32(65536)
	if bsVersion >= 7 {
		last = 65535
	}

	for i := 0; i < 256; i++ {
		for j := 0; j <= 256; j++ {
			m.counter1[i][j] = _CM_MODEL_PSCALE >> 1
		}
	}

	for i := 0; i < sseCount; i++ {
		for j := 0; j < 16; j++ {
			m.counter2[i][j] = int32(j<<12) + offset
		}
		m.counter2[i][16] = last
	}

	return m, nil
}
