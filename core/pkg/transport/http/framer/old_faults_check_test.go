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
	"github.com/synnaxlabs/gorp"
	svcchannel "github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	svcframer "github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: old faults of calculations", func() {
	createInput := func(ctx SpecContext, end int) svcchannel.Channel {
		GinkgoHelper()
		stamps, values := make([]telem.TimeStamp, end), make([]float64, end)
		for i := range end {
			stamps[i], values[i] = telem.TimeStamp(i+1)*telem.SecondTS, float64(i+1)
		}
		index, channels := createIndexed(ctx, telem.Float64T)
		write(
			ctx, index, telem.NewSeries(stamps), channels, telem.NewSeries(values),
		)
		return channels[0]
	}
	createCalc := func(ctx SpecContext, calc svcchannel.Channel) svcchannel.Channel {
		GinkgoHelper()
		calc.Name, calc.DataType = UniqueChannelName(), telem.Float64T
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return channelSvc.NewWriter(tx).Create(ctx, &calc)
		})).To(Succeed())
		return calc
	}
	// samples gives each sample as "seconds:value", in the order of the read.
	samples := func(
		ctx SpecContext, calc svcchannel.Channel, chunk int64, latest bool,
	) []string {
		GinkgoHelper()
		iter := MustSucceed(framerSvc.OpenIterator(ctx, svcframer.IteratorConfig{
			Keys:      svcchannel.Keys{calc.Key(), calc.Index()},
			Bounds:    readBounds,
			ChunkSize: chunk,
		}))
		out := []string{}
		take := func() {
			fr := iter.Value()
			var stamps []telem.TimeStamp
			for _, s := range fr.Get(calc.Index()).Series {
				stamps = append(stamps, s.Unmarshal[telem.TimeStamp]()...)
			}
			var values []float64
			for _, s := range fr.Get(calc.Key()).Series {
				values = append(values, s.Unmarshal[float64]()...)
			}
			Expect(stamps).To(HaveLen(len(values)))
			for i, v := range values {
				out = append(out, fmt.Sprintf(
					"%.1f:%g", float64(stamps[i])/float64(telem.SecondTS), v,
				))
			}
		}
		if latest {
			if iter.SeekLast() && iter.Prev(svcframer.IteratorAutoSpan) {
				take()
			}
		} else if iter.SeekFirst() {
			for iter.Next(svcframer.IteratorAutoSpan) {
				take()
			}
		}
		Expect(iter.Close()).To(Succeed())
		return out
	}

	DescribeTable("SY-8200: latest values of a join", func(
		ctx SpecContext, firstEnd, secondEnd int,
	) {
		first, second := createInput(ctx, firstEnd), createInput(ctx, secondEnd)
		calc := createCalc(ctx, svcchannel.Channel{
			Expression: "return " + first.Name + " + " + second.Name,
		})
		all := samples(ctx, calc, 0, false)
		fmt.Fprintln(GinkgoWriter, "DUMP forward chunk 0", len(all), all)
		small := samples(ctx, calc, 1, false)
		fmt.Fprintln(GinkgoWriter, "DUMP forward chunk 1", len(small), small)
		one, ten := samples(ctx, calc, 1, true), samples(ctx, calc, 10, true)
		fmt.Fprintln(GinkgoWriter, "DUMP latest 1", one)
		fmt.Fprintln(GinkgoWriter, "DUMP latest 10", ten)
		Expect(one).To(Equal(all[len(all)-1:]))
		Expect(ten).To(Equal(all[len(all)-10:]))
	},
		Entry("both to 60 s", 60, 60),
		Entry("first to 60 s, second to 40 s", 60, 40),
		Entry("first to 40 s, second to 60 s", 40, 60),
	)

	DescribeTable("SY-8199: a window with a reset channel", func(
		ctx SpecContext, duration telem.TimeSpan,
	) {
		in := createInput(ctx, 12)
		resetIndex, resets := createIndexed(ctx, telem.BooleanT)
		write(
			ctx, resetIndex,
			telem.NewSeriesV(2500*telem.MillisecondTS, 6500*telem.MillisecondTS,
				9500*telem.MillisecondTS),
			resets,
			telem.NewSeriesV(false, true, false),
		)
		calc := createCalc(ctx, svcchannel.Channel{
			Expression: "return " + in.Name,
			Operations: []svcchannel.Operation{{
				Type:         svcchannel.OperationTypeAvg,
				Duration:     duration,
				ResetChannel: resets[0].Key(),
			}},
		})
		plain := createCalc(ctx, svcchannel.Channel{
			Expression: "return " + in.Name,
			Operations: []svcchannel.Operation{{
				Type: svcchannel.OperationTypeAvg, Duration: duration,
			}},
		})
		var at7 []string
		for _, chunk := range []int64{0, 1, 3} {
			out := samples(ctx, calc, chunk, false)
			fmt.Fprintln(GinkgoWriter, "DUMP reset chunk", chunk, out)
			fmt.Fprintln(GinkgoWriter, "DUMP plain chunk", chunk,
				samples(ctx, plain, chunk, false))
			if chunk == 1 {
				at7 = out
			}
		}
		Expect(at7).To(ContainElement("7.0:7"))
	},
		Entry("over 4 s", 4*telem.Second),
		Entry("with no duration", telem.TimeSpan(0)),
	)
})
