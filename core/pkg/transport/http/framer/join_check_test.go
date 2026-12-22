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
	"math"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	svcchannel "github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	svcframer "github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// input is a channel that holds its time in seconds as its value, from start, every
// step, for count samples.
type input struct {
	start, step telem.TimeSpan
	count       int
}

func (i input) at(n int) telem.TimeStamp {
	return telem.TimeStamp(i.start + telem.TimeSpan(n)*i.step)
}

// held returns the value at or before ts, and false before the first sample.
func (i input) held(ts telem.TimeStamp) (float64, bool) {
	if ts < i.at(0) {
		return 0, false
	}
	n := min(int(telem.TimeSpan(ts-i.at(0))/i.step), i.count-1)
	return float64(i.at(n)) / float64(telem.SecondTS), true
}

var _ = Describe("Check: stored joins of two indexes", func() {
	create := func(ctx SpecContext, in input, perWrite int) svcchannel.Channel {
		GinkgoHelper()
		index, channels := createIndexed(ctx, telem.Float64T)
		keys := svcchannel.Keys{index.Key(), channels[0].Key()}
		w := MustSucceed(framerSvc.OpenWriter(ctx, svcframer.WriterConfig{
			Start: in.at(0), Keys: keys,
		}))
		for from := 0; from < in.count; from += perWrite {
			var (
				stamps []telem.TimeStamp
				values []float64
			)
			for n := from; n < min(from+perWrite, in.count); n++ {
				stamps = append(stamps, in.at(n))
				values = append(values, float64(in.at(n))/float64(telem.SecondTS))
			}
			Expect(w.Write(frame.NewMulti(keys, []telem.Series{
				telem.NewSeries(stamps), telem.NewSeries(values),
			}))).To(BeTrue())
		}
		Expect(w.Close()).To(Succeed())
		return channels[0]
	}

	DescribeTable("joins", func(ctx SpecContext, first, second input) {
		total := 0
		for _, perWrite := range []int{1 << 20, 1} {
			a, b := create(ctx, first, perWrite), create(ctx, second, perWrite)
			calc := svcchannel.Channel{
				Name: UniqueChannelName(), DataType: telem.Float64T,
				Expression: "return " + a.Name + " + " + b.Name,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).Create(ctx, &calc)
			})).To(Succeed())
			for _, bounds := range []telem.TimeRange{
				{Start: 0, End: 100 * telem.SecondTS},
				{Start: 30 * telem.SecondTS, End: 50 * telem.SecondTS},
			} {
				iter := MustSucceed(
					framerSvc.OpenIterator(ctx, svcframer.IteratorConfig{
						Keys: svcchannel.Keys{calc.Key(), calc.Index()}, Bounds: bounds,
					}),
				)
				var (
					stamps []telem.TimeStamp
					values []float64
				)
				if iter.SeekFirst() {
					for iter.Next(svcframer.IteratorAutoSpan) {
						fr := iter.Value()
						for _, s := range fr.Get(calc.Index()).Series {
							stamps = append(stamps, s.Unmarshal[telem.TimeStamp]()...)
						}
						for _, s := range fr.Get(calc.Key()).Series {
							values = append(values, s.Unmarshal[float64]()...)
						}
					}
				}
				Expect(iter.Close()).To(Succeed())
				Expect(stamps).To(HaveLen(len(values)))
				wrong, worst, example := 0, 0.0, ""
				for i, v := range values {
					x, okX := first.held(stamps[i])
					y, okY := second.held(stamps[i])
					off := math.Abs(v - x - y)
					if okX && okY && off < 1e-6 {
						continue
					}
					wrong++
					if off >= worst {
						worst = off
						example = fmt.Sprintf("at %.3f s: %g, by hand %g",
							float64(stamps[i])/float64(telem.SecondTS), v, x+y)
					}
				}
				total += wrong
				fmt.Fprintf(
					GinkgoWriter,
					"DUMP one write %v, read %v to %v s: %d values, %d wrong, worst off by %g (%s)\n",
					perWrite > 1,
					bounds.Start/telem.SecondTS,
					bounds.End/telem.SecondTS,
					len(values),
					wrong,
					worst,
					example,
				)
			}
		}
		Expect(total).To(BeZero())
	},
		Entry(
			"control: the same stamps",
			input{
				telem.Second,
				telem.Second,
				60,
			},
			input{telem.Second, telem.Second, 60},
		),
		Entry("a1: 10 Hz + 1 Hz, end together",
			input{telem.Second, 100 * telem.Millisecond, 591},
			input{telem.Second, telem.Second, 60}),
		Entry("a2: 1 Hz + 10 Hz, end together",
			input{telem.Second, telem.Second, 60},
			input{telem.Second, 100 * telem.Millisecond, 591}),
		Entry("b1: 1 Hz each, the second starts 20 s later",
			input{telem.Second, telem.Second, 60},
			input{21 * telem.Second, telem.Second, 40}),
		Entry("b2: 1 Hz each, the first starts 20 s later",
			input{21 * telem.Second, telem.Second, 40},
			input{telem.Second, telem.Second, 60}),
		Entry("c1: 1 Hz each, the second 5 ms later",
			input{telem.Second, telem.Second, 60},
			input{telem.Second + 5*telem.Millisecond, telem.Second, 60}),
		Entry("c2: 1 Hz each, the first 5 ms later",
			input{telem.Second + 5*telem.Millisecond, telem.Second, 60},
			input{telem.Second, telem.Second, 60}),
	)
})
