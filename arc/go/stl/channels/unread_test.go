// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package channels_test

import (
	"math"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/stl/channels"
	"github.com/synnaxlabs/arc/stl/series"
	"github.com/synnaxlabs/arc/stl/strings"
	"github.com/synnaxlabs/arc/stl/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Reads of new samples", func() {
	var (
		cs *channels.ProgramState
		ss *series.ProgramState
		rt *testutil.Runtime
	)

	BeforeEach(func(ctx SpecContext) {
		cs = newState([]channels.Digest{
			{Key: 1, Name: "fast", DataType: telem.Float64T},
			{Key: 2, Name: "other", DataType: telem.Float64T},
			{Key: 3, Name: "label", DataType: telem.StringT},
			{Key: 4, Name: "armed", DataType: telem.BooleanT},
		})
		ss = series.NewProgramState()
		rt = testutil.NewRuntime(ctx)
		MustSucceed(channels.NewHost(
			ctx, rt.Underlying(), cs, ss, strings.NewProgramState(),
		))
		rt.Passthrough(ctx, "channels")
	})

	AfterEach(func(ctx SpecContext) { Expect(rt.Close(ctx)).To(Succeed()) })

	// cycle ingests each of data for the channel key in a cycle that runs no reader.
	cycle := func(key uint32, data ...telem.Series) {
		for _, ser := range data {
			cs.Ingest(telem.UnaryFrame[uint32](key, ser))
		}
		cs.ClearReads()
	}
	// again reads the channel key in the current run.
	again := func(ctx SpecContext, key uint32) telem.Series {
		GinkgoHelper()
		read := rt.Call(ctx, "channels", "read_series_f64", testutil.U32(key))
		return MustBeOK(ss.Get(testutil.AsU32(read[0])))
	}
	// read runs node, which reads the channel key once.
	read := func(ctx SpecContext, node string, key uint32) telem.Series {
		GinkgoHelper()
		cs.SetNode(node)
		cs.StartRun()
		return again(ctx, key)
	}

	It("Should give each run the samples since the last one of its node", func(
		ctx SpecContext,
	) {
		Expect(read(ctx, "a", 1).Len()).To(BeZero())
		cycle(1, telem.NewSeriesV(1.0), telem.NewSeriesV(2.0))
		Expect(read(ctx, "b", 1).Len()).To(BeZero())
		cycle(1, telem.NewSeriesV(3.0))
		Expect(read(ctx, "a", 1)).To(MatchSeriesDataV(1.0, 2.0, 3.0))
		Expect(read(ctx, "a", 1).Len()).To(BeZero())
		Expect(read(ctx, "b", 1)).To(MatchSeriesDataV(3.0))
	})

	It("Should give each read of one run the same samples", func(
		ctx SpecContext,
	) {
		cs.SetNode("a")
		cs.StartRun()
		cs.Ingest(telem.UnaryFrame[uint32](1, telem.NewSeriesV(1.0, 2.0)))
		for range 2 {
			Expect(again(ctx, 1)).To(MatchSeriesDataV(1.0, 2.0))
		}
		cs.StartRun()
		Expect(again(ctx, 1).Len()).To(BeZero())
	})

	It("Should give the first run the samples since the last ClearReads", func(
		ctx SpecContext,
	) {
		cycle(1, telem.NewSeriesV(1.0))
		cs.Ingest(telem.UnaryFrame[uint32](1, telem.NewSeriesV(2.0)))
		cs.Ingest(telem.UnaryFrame[uint32](1, telem.NewSeriesV(3.0)))
		Expect(read(ctx, "a", 1)).To(MatchSeriesDataV(2.0, 3.0))
	})

	It("Should keep a position for each channel of a node", func(
		ctx SpecContext,
	) {
		read(ctx, "a", 1)
		read(ctx, "a", 2)
		cycle(1, telem.NewSeriesV(1.0))
		cycle(2, telem.NewSeriesV(2.0))
		Expect(read(ctx, "a", 2)).To(MatchSeriesDataV(2.0))
		Expect(read(ctx, "a", 1)).To(MatchSeriesDataV(1.0))
	})

	It("Should convert the samples of an earlier data type", func(
		ctx SpecContext,
	) {
		read(ctx, "a", 1)
		cycle(1, telem.NewSeriesV[int32](1, 2))
		cycle(1, telem.NewSeriesV(3.5))
		Expect(read(ctx, "a", 1)).To(MatchSeriesDataV(1.0, 2.0, 3.5))
	})

	It("Should fail once for samples that do not convert, then go on", func(
		ctx SpecContext,
	) {
		read(ctx, "a", 1)
		cycle(1, telem.NewSeriesV(1.0))
		cycle(1, telem.NewSeriesV("a"))
		cs.StartRun()
		Expect(
			func() { again(ctx, 1) },
		).To(PanicWith(ContainSubstring("cannot convert")))
		cycle(1, telem.NewSeriesV(2.0))
		Expect(read(ctx, "a", 1)).To(MatchSeriesDataV(2.0))
	})

	It("Should start again after ClearNode", func(
		ctx SpecContext,
	) {
		read(ctx, "a", 1)
		read(ctx, "b", 1)
		cycle(1, telem.NewSeriesV(1.0))
		cycle(2, telem.NewSeriesV(1.0))
		cs.ClearNode("a")
		cycle(1, telem.NewSeriesV(2.0))
		Expect(read(ctx, "a", 1).Len()).To(BeZero())
		Expect(read(ctx, "b", 1)).To(MatchSeriesDataV(1.0, 2.0))
	})

	Describe("Limits", func() {
		It("Should drop the oldest series past 1024 and record one skip", func(
			ctx SpecContext,
		) {
			read(ctx, "a", 1)
			for i := range 1024 {
				cycle(1, telem.NewSeriesV(float64(i)))
			}
			Expect(cs.TakeSkips()).To(BeEmpty())
			for i := range 3 {
				cycle(1, telem.NewSeriesV(float64(1024+i)))
			}
			Expect(cs.TakeSkips()).
				To(Equal([]channels.Skip{{Key: 1, Name: "fast", Unread: true}}))
			got := read(ctx, "a", 1).Unmarshal[float64]()
			Expect(got).To(HaveLen(1024))
			Expect(got[0]).To(Equal(3.0))
			Expect(got[1023]).To(Equal(1026.0))
		})

		It("Should bound the bytes of all channels and keep the newest series", func(
			ctx SpecContext,
		) {
			quarter := telem.MakeSeries(telem.Float64T, 4<<20/8)
			read(ctx, "a", 1)
			read(ctx, "a", 2)
			cycle(2, quarter, quarter)
			cycle(1, quarter, quarter)
			Expect(cs.TakeSkips()).To(BeEmpty())
			cycle(1, telem.NewSeriesV(1.0))
			Expect(cs.TakeSkips()).To(HaveLen(1))
			Expect(read(ctx, "a", 1).Len()).To(Equal(int64(4<<20/8 + 1)))
			Expect(read(ctx, "a", 2).Len()).To(Equal(int64(2 * 4 << 20 / 8)))

			By("Counting nothing for the samples that each reader took")
			cycle(1, quarter, quarter, quarter, quarter)
			Expect(cs.TakeSkips()).To(BeEmpty())
			Expect(read(ctx, "a", 1).Len()).To(Equal(int64(4 * 4 << 20 / 8)))

			By("Keeping one series that passes the limit alone")
			cycle(1, telem.MakeSeries(telem.Float64T, 20<<20/8))
			Expect(cs.TakeSkips()).To(BeEmpty())
			Expect(read(ctx, "a", 1).Len()).To(Equal(int64(20 << 20 / 8)))
		})

		It("Should drop the samples of the channel that holds the most bytes", func(
			ctx SpecContext,
		) {
			quarter := telem.MakeSeries(telem.Float64T, 4<<20/8)
			read(ctx, "slow", 1)
			read(ctx, "a", 2)
			cycle(1, quarter, quarter, quarter, quarter)
			cycle(
				2,
				telem.NewSeriesV(1.0),
				telem.NewSeriesV(2.0),
				telem.NewSeriesV(3.0),
			)
			Expect(cs.TakeSkips()).
				To(Equal([]channels.Skip{{Key: 1, Name: "fast", Unread: true}}))
			Expect(read(ctx, "a", 2)).To(MatchSeriesDataV(1.0, 2.0, 3.0))
			Expect(read(ctx, "slow", 1).Len()).To(Equal(int64(3 * 4 << 20 / 8)))
		})

		It("Should keep nothing for a node that ClearNode forgot", func(
			ctx SpecContext,
		) {
			quarter := telem.MakeSeries(telem.Float64T, 4<<20/8)
			read(ctx, "a", 1)
			cycle(1, quarter, quarter, quarter, quarter)
			cs.ClearNode("a")
			read(ctx, "a", 2)
			cycle(2, quarter, quarter, quarter, quarter)
			Expect(cs.TakeSkips()).To(BeEmpty())
		})
	})

	Describe("Host functions", func() {
		BeforeEach(func() {
			cs.SetNode("a")
			cs.StartRun()
		})

		It("Should read and write a series", func(ctx SpecContext) {
			cs.Ingest(telem.UnaryFrame[uint32](1, telem.NewSeriesV(1.0, 2.0)))
			read := rt.Call(ctx, "channels", "read_series_f64", testutil.U32(1))
			rt.Call(ctx, "channels", "write_series_f64", testutil.U32(2), read[0])
			fr, _, changed := cs.Flush(telem.Frame[uint32]{}, 1)
			Expect(changed).To(BeTrue())
			Expect(fr.Get(2).Series).To(HaveExactElements(MatchSeriesDataV(1.0, 2.0)))
		})

		It("Should name the channel of a read that does not convert", func(
			ctx SpecContext,
		) {
			cs.Ingest(telem.UnaryFrame[uint32](4, telem.NewSeriesV("on")))
			Expect(func() {
				rt.Call(ctx, "channels", "read_series_bool", testutil.U32(4))
			}).To(PanicWith(ContainSubstring(
				"channel armed (4): cannot convert a string series to boolean",
			)))
		})

		DescribeTable("Should write nothing for a handle with no samples",
			func(ctx SpecContext, handle func() uint32) {
				rt.Call(
					ctx, "channels", "write_series_f64",
					testutil.U32(2), testutil.U32(handle()),
				)
				Expect(cs.TakeWriteError()).To(Succeed())
				_, _, changed := cs.Flush(telem.Frame[uint32]{}, 1)
				Expect(changed).To(BeFalse())
			},
			Entry("an empty series", func() uint32 {
				return ss.Store(telem.MakeSeries(telem.Float64T, 0))
			}),
			Entry("an unknown handle", func() uint32 { return math.MaxUint32 }),
		)

		It("Should panic when the writes of a cycle pass the series limit", func(
			ctx SpecContext,
		) {
			big := ss.StoreView(telem.MakeSeries(telem.Float64T, series.MaxBytes/2/8))
			write := func() {
				rt.Call(
					ctx, "channels", "write_series_f64",
					testutil.U32(2), testutil.U32(big),
				)
			}
			write()
			Expect(write).To(PanicWith(ContainSubstring(series.ErrLimit.Error())))
		})
	})
})
