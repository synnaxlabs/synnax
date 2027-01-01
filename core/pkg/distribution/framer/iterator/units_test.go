// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package iterator_test

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/iterator"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/units"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Units", func() {
	const (
		kPa   uint16 = 1
		bar   uint16 = 2
		volts uint16 = 3
		pa    uint16 = 4
	)
	// stretch holds the samples of one series.
	type stretch struct {
		unit   uint16
		values []float64
	}
	var (
		dist testutil.Node
		pt1  channel.Key
	)
	// give gives pt1 the current unit, and texts to its units.
	give := func(ctx context.Context, current uint16, texts map[uint16]string) {
		GinkgoHelper()
		MustSucceed(dist.CreateChannels(ctx, []channel.Channel{{
			RawKey:   pt1,
			Name:     "pt_1",
			DataType: telem.Float64T,
			Unit:     current,
			Units:    texts,
		}}))
	}
	// write writes values to pt1 in its current unit, at each second from start.
	write := func(ctx context.Context, start telem.TimeStamp, values ...float64) {
		GinkgoHelper()
		w := MustSucceed(dist.Framer.OpenWriter(ctx, writer.Config{
			Keys:           channel.Keys{pt1},
			Start:          start * telem.SecondTS,
			Sync:           new(true),
			ControlSubject: testSubject,
		}))
		stamps := make([]telem.TimeStamp, len(values))
		for i := range stamps {
			stamps[i] = start + telem.TimeStamp(i)
		}
		Expect(w.Write(frame.NewMulti(
			channel.Keys{w.Clocks()[pt1], pt1},
			[]telem.Series{
				telem.NewSeriesSecondsTSV(stamps...),
				telem.NewSeries(values),
			},
		))).To(BeTrue())
		Expect(w.Close()).To(Succeed())
	}
	open := func(ctx context.Context, s units.Selection) *iterator.Iterator {
		GinkgoHelper()
		return MustSucceed(dist.Framer.OpenIterator(ctx, iterator.Config{
			Keys:   channel.Keys{pt1},
			Bounds: telem.TimeRangeMax,
			Units:  s,
		}))
	}
	// drain returns the samples of pt1 that iter reads next, up to its last one, and
	// closes iter.
	drain := func(iter *iterator.Iterator) []stretch {
		GinkgoHelper()
		Expect(iter.Next(telem.TimeSpanMax)).To(BeTrue())
		series := iter.Value().Get(pt1).Series
		out := make([]stretch, 0, len(series))
		for _, s := range series {
			out = append(out, stretch{unit: s.Unit, values: s.Unmarshal[float64]()})
		}
		Expect(iter.Close()).To(Succeed())
		return out
	}
	read := func(ctx context.Context, s units.Selection) []stretch {
		GinkgoHelper()
		iter := open(ctx, s)
		Expect(iter.SeekFirst()).To(BeTrue())
		return drain(iter)
	}

	BeforeEach(func(ctx SpecContext) {
		dist = testutil.NewNode(ctx)
		pt1 = MustSucceed(dist.CreateChannels(ctx, []channel.Channel{{
			Name:     "pt_1",
			DataType: telem.Float64T,
		}}))[0].Key()
	})

	Describe("Over a change of the unit", func() {
		BeforeEach(func(ctx SpecContext) {
			give(ctx, kPa, map[uint16]string{kPa: "kPa"})
			write(ctx, 10, 100, 200)
			give(ctx, bar, map[uint16]string{kPa: "kPa", bar: "bar"})
			write(ctx, 20, 3, 4)
		})

		DescribeTable("Should give each sample in the unit of the reader",
			func(ctx SpecContext, s func() units.Selection, expected ...stretch) {
				Expect(read(ctx, s())).To(Equal(expected))
			},
			Entry(
				"the current unit of the channel",
				func() units.Selection { return units.Selection{} },
				stretch{unit: bar, values: []float64{1, 2}},
				stretch{unit: bar, values: []float64{3, 4}},
			),
			Entry(
				"the unit that each sample was recorded in",
				func() units.Selection { return units.Selection{Stored: true} },
				stretch{unit: kPa, values: []float64{100, 200}},
				stretch{unit: bar, values: []float64{3, 4}},
			),
			Entry(
				"a unit by key",
				func() units.Selection {
					return units.Selection{Keys: map[channel.Key]uint16{pt1: kPa}}
				},
				stretch{unit: kPa, values: []float64{100, 200}},
				stretch{unit: kPa, values: []float64{300, 400}},
			),
			Entry(
				"a unit that the channel never had",
				func() units.Selection {
					return units.Selection{Texts: map[channel.Key]string{pt1: "Pa"}}
				},
				stretch{unit: telem.NamedUnit, values: []float64{1e5, 2e5}},
				stretch{unit: telem.NamedUnit, values: []float64{3e5, 4e5}},
			),
		)

		It("Should give the same numbers after a new label of a unit", func(
			ctx SpecContext,
		) {
			iter := open(ctx, units.Selection{})
			give(ctx, bar, map[uint16]string{kPa: "Pa", bar: "bar"})
			Expect(iter.SeekFirst()).To(BeTrue())
			Expect(drain(iter)).To(Equal([]stretch{
				{unit: bar, values: []float64{1, 2}},
				{unit: bar, values: []float64{3, 4}},
			}))
		})

		It("Should convert the samples in a unit that the channel gets later", func(
			ctx SpecContext,
		) {
			iter := open(ctx, units.Selection{})
			give(ctx, pa, map[uint16]string{kPa: "kPa", bar: "bar", pa: "Pa"})
			write(ctx, 30, 5e5)
			Expect(iter.SeekGE(30 * telem.SecondTS)).To(BeTrue())
			Expect(drain(iter)).
				To(Equal([]stretch{{unit: bar, values: []float64{5}}}))
		})

		It("Should not open for a unit that the channel does not have", func(
			ctx SpecContext,
		) {
			Expect(dist.Framer.OpenIterator(ctx, iterator.Config{
				Keys:   channel.Keys{pt1},
				Bounds: telem.TimeRangeMax,
				Units:  units.Selection{Keys: map[channel.Key]uint16{pt1: 9}},
			})).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(`channel "pt_1" has no unit 9`)),
			))
		})
	})

	It("Should give the samples that cannot convert as they are, with their own unit",
		func(ctx SpecContext) {
			write(ctx, 5, 7)
			give(ctx, volts, map[uint16]string{volts: "V"})
			write(ctx, 10, 0.5)
			give(ctx, bar, map[uint16]string{volts: "V", bar: "bar"})
			write(ctx, 20, 3)
			Expect(read(ctx, units.Selection{})).To(Equal([]stretch{
				{unit: 0, values: []float64{7}},
				{unit: volts, values: []float64{0.5}},
				{unit: bar, values: []float64{3}},
			}))
		})
})
