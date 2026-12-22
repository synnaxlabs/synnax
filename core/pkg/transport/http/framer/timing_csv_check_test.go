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
	"fmt"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	calctestutil "github.com/synnaxlabs/synnax/pkg/service/calculation/testutil"
	svcchannel "github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	svcframer "github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: a CSV of a calculation beside its inputs", func() {
	calculate := func(ctx SpecContext, expression string) svcchannel.Channel {
		GinkgoHelper()
		return MustSucceed(creator.Create(ctx, calctestutil.Calculation{
			Name:       UniqueChannelName(),
			DataType:   telem.Float64T,
			Expression: "return " + expression,
		}))
	}

	DescribeTable("Should give one line for each stamp of two channels of one task, "+
		"with no empty cell",
		func(ctx SpecContext, n int, step telem.TimeSpan, chunk int64) {
			index, inputs := createIndexed(ctx, telem.Float64T, telem.Float64T)
			var (
				stamps = make([]telem.TimeStamp, n)
				a, b   = make([]float64, n), make([]float64, n)
				want   = make([]string, n)
			)
			for i := range n {
				stamps[i] = telem.SecondTS.Add(telem.TimeSpan(i) * step)
				a[i], b[i] = float64(3*i), float64(i)
				want[i] = fmt.Sprintf("%d,%d,%d,%d", stamps[i], 3*i, i, 2*i)
			}
			// Two sessions, so the read crosses a stretch.
			for _, part := range [][2]int{{0, n / 3}, {n / 3, n}} {
				write(
					ctx,
					index,
					telem.NewSeries(stamps[part[0]:part[1]]),
					inputs,
					telem.NewSeries(a[part[0]:part[1]]),
					telem.NewSeries(b[part[0]:part[1]]),
				)
			}
			output := calculate(ctx, inputs[0].Name+" - "+inputs[1].Name)
			res := response(
				[]svcchannel.Channel{inputs[0], inputs[1], output},
				[]svcchannel.Channel{index},
				svcframer.IteratorConfig{ChunkSize: chunk},
			)
			res.TimeRanges = []telem.TimeRange{{End: stamps[n-1] + 1}}
			Expect(csvRows(MustSucceed(encode(ctx, csvEncoder, res)))).To(Equal(want))
		},
		Entry("at 1 kHz", 5000, telem.Millisecond, int64(0)),
		Entry("at 1 kHz in small chunks", 5000, telem.Millisecond, int64(97)),
		Entry("at 1 Hz", 60, telem.Second, int64(0)),
		Entry("one sample each minute", 12, telem.Minute, int64(5)),
	)

	It("Should put a slower input's changes on the lines of the faster one", func(
		ctx SpecContext,
	) {
		fast, pressure := createIndexed(ctx, telem.Float64T)
		slow, offset := createIndexed(ctx, telem.Float64T)
		var (
			n      = 40
			stamps = make([]telem.TimeStamp, n)
			values = make([]float64, n)
		)
		for i := range n {
			stamps[i] = telem.SecondTS.Add(telem.TimeSpan(i) * 100 * telem.Millisecond)
			values[i] = float64(i)
		}
		write(ctx, fast, telem.NewSeries(stamps), pressure, telem.NewSeries(values))
		write(
			ctx,
			slow,
			telem.NewSeriesV(telem.SecondTS, stamps[20]),
			offset,
			telem.NewSeriesV[float64](100, 200),
		)
		output := calculate(ctx, pressure[0].Name+" + "+offset[0].Name)
		rows := csvRows(MustSucceed(encode(ctx, csvEncoder, response(
			[]svcchannel.Channel{pressure[0], output},
			[]svcchannel.Channel{fast},
			svcframer.IteratorConfig{},
		))))
		want := make([]string, n)
		for i := range n {
			sum := i + 100
			if i >= 20 {
				sum = i + 200
			}
			want[i] = fmt.Sprintf("%d,%d,%d", stamps[i], i, sum)
		}
		Expect(rows).To(Equal(want))
	})

	// The chain gives a series for each output, all in one stretch.
	DescribeTable("Should keep each second line of a slow chain with a stride of 2",
		func(ctx SpecContext, n int, chunk int64) {
			index, pressure := createIndexed(ctx, telem.Float64T)
			typed, offset := createIndexed(ctx, telem.Float64T)
			write(ctx, typed, telem.NewSeriesV(telem.SecondTS), offset,
				telem.NewSeriesV[float64](7))
			for i := range n {
				write(ctx, index, telem.NewSeriesV(telem.TimeStamp(i+2)*telem.SecondTS),
					pressure, telem.NewSeriesV(float64(i)))
			}
			inner := calculate(ctx, pressure[0].Name+" + "+offset[0].Name)
			output := calculate(ctx, inner.Name+" - "+pressure[0].Name)
			var want []string
			for i := 0; i < n; i += 2 {
				want = append(want, fmt.Sprintf(
					"%d,7", telem.TimeStamp(i+2)*telem.SecondTS,
				))
			}
			Expect(csvRows(MustSucceed(encode(ctx, csvEncoder, response(
				[]svcchannel.Channel{output},
				nil,
				svcframer.IteratorConfig{
					ChunkSize: chunk,
					Reduction: telem.Reduction{
						Variant: telem.StrideReduction{Factor: 2},
					},
				},
			))))).To(Equal(want))
		},
		Entry("of an even count", 12, int64(0)),
		Entry("of an odd count", 13, int64(0)),
		Entry("in chunks of an odd size", 13, int64(3)),
	)
})
