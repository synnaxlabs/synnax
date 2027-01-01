// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package telem_test

import (
	"testing"

	"github.com/synnaxlabs/x/telem"
)

func BenchmarkNewStringSeries(b *testing.B) {
	data := make([]string, 1024)
	for i := range data {
		data[i] = "temperature_sensor_01"
	}
	b.ReportAllocs()
	for b.Loop() {
		_ = telem.NewSeries(data)
	}
}

func BenchmarkMarshalVariableSample(b *testing.B) {
	sample, out := []byte("temperature_sensor_01"), make([][]byte, 16)
	b.ReportAllocs()
	for i := 0; b.Loop(); i++ {
		out[i%len(out)] = telem.MarshalVariableSample(sample)
	}
}
