// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package framer_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	calctestutil "github.com/synnaxlabs/synnax/pkg/service/calculation/testutil"
	svcchannel "github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	svcframer "github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: the latest read of a calculation", func() {
	// createInput creates a channel on an index of its own, and writes its seconds as
	// its value each second from 1 s to end.
	createInput := func(ctx SpecContext, end int) svcchannel.Channel {
		GinkgoHelper()
		stamps, values := make([]telem.TimeStamp, end), make([]float64, end)
		for i := range end {
			stamps[i], values[i] = telem.TimeStamp(i+1)*telem.SecondTS, float64(i+1)
		}
		index, channels := createIndexed(ctx, telem.Float64T)
		write(
			ctx,
			index,
			telem.NewSeries(stamps),
			channels,
			telem.NewSeries(values),
		)
		return channels[0]
	}

	DescribeTable(
		"Should give the newest stored values when newer inputs give none",
		func(ctx SpecContext, end, count int, latest uint32) {
			primary, other := createInput(ctx, 60), createInput(ctx, end)
			calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Name:       UniqueChannelName(),
				Expression: "return " + primary.Name + " + " + other.Name,
				Primary:    new(primary.Key()),
			}))
			samples := func(latest uint32) []float64 {
				GinkgoHelper()
				res := response(
					[]svcchannel.Channel{calc},
					nil,
					svcframer.IteratorConfig{ChunkSize: int64(latest)},
				)
				res.Latest = latest
				return telem.Series{
					DataType: calc.DataType,
					Data:     encodeSamples(ctx, res, calc),
				}.Unmarshal[float64]()
			}
			// The calculation holds the last value of the other input for a while.
			want := make([]float64, count)
			for i := range want {
				want[i] = float64(i + 1 + min(i+1, end))
			}
			Expect(samples(0)).To(Equal(want))
			Expect(samples(latest)).To(Equal(want[count-int(latest):]))
		},
		Entry("one value, inputs that end together", 60, 60, uint32(1)),
		Entry("one value, an input that ends early", 40, 43, uint32(1)),
		Entry("ten values, an input that ends early", 40, 43, uint32(10)),
		Entry("thirty values, an input that ends early", 40, 43, uint32(30)),
	)
})
