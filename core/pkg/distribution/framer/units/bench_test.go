// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package units_test

import (
	"fmt"
	"testing"

	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/units"
	"github.com/synnaxlabs/x/telem"
)

// BenchmarkConvert converts one live frame of 1,000 channels for one reader. None holds
// channels with no unit, Same samples in the unit of the reader, and Convert samples in
// another one.
func BenchmarkConvert(b *testing.B) {
	const channels = 1_000
	for _, bench := range []struct {
		name  string
		units map[uint16]string
		unit  uint16
	}{
		{name: "None"},
		{name: "Same", units: map[uint16]string{1: "psi", 2: "bar"}, unit: 2},
		{name: "Convert", units: map[uint16]string{1: "psi", 2: "bar"}, unit: 1},
	} {
		for _, samples := range []int{1, 100} {
			b.Run(
				fmt.Sprintf("%s/samples=%d", bench.name, samples),
				func(b *testing.B) {
					var (
						records = newRecords()
						keys    = make(channel.Keys, channels)
						series  = make([]telem.Series, channels)
						current = uint16(len(bench.units))
					)
					for i := range keys {
						keys[i] = channel.Key(i + 1)
						records.channels[keys[i]] = channel.Channel{
							RawKey: keys[i], Unit: current, Units: bench.units,
						}
						series[i] = telem.NewSeries(make([]float32, samples))
						series[i].Unit = bench.unit
					}
					reader := units.NewReader(records)
					if err := reader.Update(
						b.Context(),
						units.Selection{},
						keys,
					); err != nil {
						b.Fatal(err)
					}
					fr := frame.NewMulti(keys, series)
					b.ReportAllocs()
					b.ResetTimer()
					for range b.N {
						if _, err := reader.Convert(b.Context(), fr); err != nil {
							b.Fatal(err)
						}
					}
				},
			)
		}
	}
}
