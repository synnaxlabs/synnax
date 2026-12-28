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
	"fmt"
	"testing"

	"github.com/synnaxlabs/x/telem"
)

// BenchmarkReduceLive reduces one second of 1,000 channels at 1 kHz that comes in 25
// frames, in groups of 100 samples, so frames cut groups. One op is one second of data.
func BenchmarkReduceLive(b *testing.B) {
	const (
		channels = 1000
		frames   = 25
		samples  = 40
		group    = 100
	)
	for _, dt := range []telem.DataType{telem.Float32T, telem.Float64T, telem.Int16T} {
		for _, agg := range []telem.Aggregation{
			telem.AggregationDecimate,
			telem.AggregationAverage,
			telem.AggregationMinMax,
		} {
			b.Run(fmt.Sprintf("%s/%s", dt, agg), func(b *testing.B) {
				in := make([]telem.Series, frames)
				for i := range in {
					in[i] = telem.Series{
						DataType:  dt,
						Data:      make([]byte, dt.Density().Size(samples)),
						Alignment: telem.NewAlignment(1, uint32(i*samples)),
					}
				}
				b.ReportAllocs()
				for b.Loop() {
					for range channels {
						var (
							held telem.Series
							tail *telem.Group
						)
						for _, s := range in {
							reduced, head, next := s.ReduceCut(agg, group)
							if tail != nil && head != nil &&
								tail.Start() == head.Start() {
								var merged telem.Group
								held, reduced, merged = held.AbsorbNext(
									reduced,
									*tail,
									*head,
								)
								if reduced.Len() == 0 {
									tail = nil
									if next != nil {
										tail = &merged
									}
									continue
								}
							}
							held, tail = reduced, next
						}
					}
				}
			})
		}
	}
}
