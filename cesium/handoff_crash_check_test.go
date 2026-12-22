// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package cesium_test

import (
	"math/rand/v2"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// handoffCrash is a DB on a disk that can crash, with an index and one data channel on
// it. Each sample of the data channel is its stamp in seconds less 9.
type handoffCrash struct {
	disk        *fault.FS
	db          *cesium.DB
	clock, data cesium.ChannelKey
	// open holds each writer that has not closed.
	open []*cesium.Writer
}

func newHandoffCrash(ctx SpecContext) *handoffCrash {
	GinkgoHelper()
	h := &handoffCrash{
		disk:  MustSucceed(fault.New(fault.Config{})),
		clock: GenerateChannelKey(),
		data:  GenerateChannelKey(),
	}
	h.db = mustOpenDBOnFS(
		ctx,
		h.disk,
		cesium.WithPointerLog(),
		cesium.WithRandom(rand.NewPCG(1, 2)),
	)
	return h
}

// writer opens a writer of the clock and the data with cfg.
func (h *handoffCrash) writer(ctx SpecContext, cfg cesium.WriterConfig) *cesium.Writer {
	GinkgoHelper()
	cfg.Channels = []cesium.ChannelKey{h.clock, h.data}
	cfg.Clock = h.clock
	cfg.Types = testutil.Types(
		testutil.Channel{Key: h.clock, IsIndex: true, DataType: telem.TimestampT},
		testutil.Channel{Key: h.data, Index: h.clock, DataType: telem.Int64T},
	)
	w := MustSucceed(h.db.OpenWriter(ctx, cfg))
	h.open = append(h.open, w)
	return w
}

// commit writes the samples at seconds to w and commits them.
func (h *handoffCrash) commit(ctx SpecContext, w *cesium.Writer, seconds ...int64) {
	GinkgoHelper()
	stamps := make([]telem.TimeStamp, len(seconds))
	values := make([]int64, len(seconds))
	for i, s := range seconds {
		stamps[i], values[i] = telem.TimeStamp(s), s-9
	}
	mustWrite(ctx, w, telem.MultiFrame(
		[]cesium.ChannelKey{h.clock, h.data},
		[]telem.Series{
			telem.NewSeriesSecondsTSV(stamps...),
			telem.NewSeriesV(values...),
		},
	))
	MustSucceed2(w.Commit(ctx, nil))
}

// hand moves the keys of from to a writer that starts after second, and returns it.
func (h *handoffCrash) hand(
	ctx SpecContext,
	from *cesium.Writer,
	second int64,
) *cesium.Writer {
	GinkgoHelper()
	to := h.writer(ctx, cesium.WriterConfig{
		Start:      telem.TimeStamp(second)*telem.SecondTS + 1,
		Inheriting: true,
	})
	Expect(h.db.Handoff(ctx, h.clock, from, to)).To(Succeed())
	return to
}

func (h *handoffCrash) close(ctx SpecContext, w *cesium.Writer) {
	GinkgoHelper()
	Expect(w.Close(ctx)).To(Succeed())
	for i, o := range h.open {
		if o == w {
			h.open = append(h.open[:i], h.open[i+1:]...)
			return
		}
	}
}

// recovered opens a DB on img and returns the stamps in seconds and the samples that
// it reads.
func (h *handoffCrash) recovered(ctx SpecContext, img *fault.FS) ([]int64, []int64) {
	GinkgoHelper()
	db := openDBOnFS(
		ctx,
		img,
		cesium.WithPointerLog(),
		cesium.WithRandom(rand.NewPCG(1, 2)),
	)
	stop := GoRun(ctx, db.Run)
	fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, h.clock, h.data))
	stamps := make([]int64, 0, fr.Get(h.clock).Len())
	values := make([]int64, 0, fr.Get(h.data).Len())
	for _, s := range fr.Get(h.clock).Series {
		for _, ts := range s.Unmarshal[telem.TimeStamp]() {
			stamps = append(stamps, int64(ts/telem.SecondTS))
		}
	}
	for _, s := range fr.Get(h.data).Series {
		values = append(values, s.Unmarshal[int64]()...)
	}
	Expect(stop()).To(Succeed())
	Expect(db.Close(ctx)).To(Succeed())
	return stamps, values
}

var _ = Describe("Check: crash images after a handoff between open writers", func() {
	// crashes holds the image of only the durable state, and images that keep a random
	// part of the rest.
	crashes := make([]fault.CrashConfig, 1, 17)
	for k := range uint64(8) {
		for _, ordered := range []bool{false, true} {
			crashes = append(crashes, fault.CrashConfig{
				RunKey:            k,
				DataSurvivalRate:  0.5,
				TornRate:          0.5,
				EntrySurvivalRate: 0.5,
				EntriesOrdered:    ordered,
			})
		}
	}
	// expectKept checks that each crash image of h reads the samples at seconds, then
	// closes the writers of h.
	expectKept := func(ctx SpecContext, h *handoffCrash, seconds ...int64) {
		GinkgoHelper()
		values := make([]int64, len(seconds))
		for i, s := range seconds {
			values[i] = s - 9
		}
		for _, cfg := range crashes {
			gotStamps, gotValues := h.recovered(ctx, MustSucceed(h.disk.Crash(cfg)))
			Expect(gotStamps).To(Equal(seconds), "crash %+v", cfg)
			Expect(gotValues).To(Equal(values), "crash %+v", cfg)
		}
		for len(h.open) > 0 {
			h.close(ctx, h.open[len(h.open)-1])
		}
	}
	// steps runs the steps after the handoff of from to to, and returns the last
	// second that a sync or a close made durable.
	type steps func(ctx SpecContext, h *handoffCrash, from, to *cesium.Writer) int64
	DescribeTable("Should keep every commit that a sync or a close of the next "+
		"writer covers",
		func(ctx SpecContext, syncFirst bool, run steps) {
			h := newHandoffCrash(ctx)
			from := h.writer(ctx, cesium.WriterConfig{Start: 10 * telem.SecondTS})
			if syncFirst {
				h.commit(ctx, from, 10, 11)
				Expect(from.Sync(ctx)).To(Succeed())
				h.commit(ctx, from, 12, 13)
			} else {
				h.commit(ctx, from, 10, 11, 12, 13)
			}
			last := run(ctx, h, from, h.hand(ctx, from, 13))
			var want []int64
			for s := int64(10); s <= last; s++ {
				want = append(want, s)
			}
			expectKept(ctx, h, want...)
		},
		Entry("at a sync of the next writer, with the old writer open", false,
			steps(func(ctx SpecContext, h *handoffCrash, _, to *cesium.Writer) int64 {
				h.commit(ctx, to, 14)
				Expect(to.Sync(ctx)).To(Succeed())
				return 14
			})),
		Entry(
			"at a sync of the next writer, after the old writer closes",
			false,
			steps(
				func(ctx SpecContext, h *handoffCrash, from, to *cesium.Writer) int64 {
					h.close(ctx, from)
					h.commit(ctx, to, 14)
					Expect(to.Sync(ctx)).To(Succeed())
					return 14
				},
			),
		),
		Entry("at a sync of the next writer, which wrote nothing", false,
			steps(func(ctx SpecContext, _ *handoffCrash, _, to *cesium.Writer) int64 {
				Expect(to.Sync(ctx)).To(Succeed())
				return 13
			})),
		Entry(
			"at a close of the next writer, which wrote nothing",
			false,
			steps(
				func(ctx SpecContext, h *handoffCrash, from, to *cesium.Writer) int64 {
					h.close(ctx, from)
					h.close(ctx, to)
					return 13
				},
			),
		),
		Entry("at a close of the next writer, before the old writer closes", false,
			steps(func(ctx SpecContext, h *handoffCrash, _, to *cesium.Writer) int64 {
				h.commit(ctx, to, 14)
				h.close(ctx, to)
				return 14
			})),
		Entry("at a sync of the next writer, after the old writer synced its first "+
			"commit", true,
			steps(func(ctx SpecContext, _ *handoffCrash, _, to *cesium.Writer) int64 {
				Expect(to.Sync(ctx)).To(Succeed())
				return 13
			})),
		Entry(
			"at a sync of the last writer of a second handoff",
			false,
			steps(
				func(ctx SpecContext, h *handoffCrash, from, to *cesium.Writer) int64 {
					h.commit(ctx, to, 14)
					last := h.hand(ctx, to, 14)
					h.close(ctx, to)
					h.close(ctx, from)
					h.commit(ctx, last, 15)
					Expect(last.Sync(ctx)).To(Succeed())
					return 15
				},
			),
		),
		Entry(
			"at a sync of the next writer, after a second handoff of the old writer",
			false,
			steps(
				func(ctx SpecContext, h *handoffCrash, from, to *cesium.Writer) int64 {
					Expect(h.db.Handoff(ctx, h.clock, from, to)).To(Succeed())
					h.close(ctx, from)
					h.commit(ctx, to, 14)
					Expect(to.Sync(ctx)).To(Succeed())
					return 14
				},
			),
		),
	)

	It("Should refuse a handoff from a bounded writer to a writer with no claim, and "+
		"keep the commits that the bounded writer syncs after it", func(ctx SpecContext) {
		h := newHandoffCrash(ctx)
		// A writer that claims the keys from 100 s leaves the next writer no claim, so
		// only the bound of from refuses the handoff.
		h.writer(ctx, cesium.WriterConfig{Start: 100 * telem.SecondTS})
		from := h.writer(ctx, cesium.WriterConfig{
			Start:   10 * telem.SecondTS,
			Bounded: true,
		})
		h.commit(ctx, from, 10, 11)
		to := h.writer(ctx, cesium.WriterConfig{
			Start:      13*telem.SecondTS + 1,
			Inheriting: true,
		})
		Expect(h.db.Handoff(ctx, h.clock, from, to)).Error().To(SatisfyAll(
			MatchError(ContainSubstring("is bounded")),
			beMarked(cesium.ErrHandoffRefused),
		))
		h.commit(ctx, from, 12)
		Expect(from.Sync(ctx)).To(Succeed())
		expectKept(ctx, h, 10, 11, 12)
	})

	It("Should refuse a handoff of a writer to itself, and keep the writer",
		func(ctx SpecContext) {
			h := newHandoffCrash(ctx)
			w := h.writer(ctx, cesium.WriterConfig{Start: 10 * telem.SecondTS})
			h.commit(ctx, w, 10, 11)
			Expect(
				h.db.Handoff(ctx, h.clock, w, w),
			).To(beMarked(cesium.ErrHandoffRefused))
			h.commit(ctx, w, 12)
			Expect(w.Sync(ctx)).To(Succeed())
			stamps, values := h.recovered(
				ctx,
				MustSucceed(h.disk.Crash(fault.CrashConfig{})),
			)
			Expect(stamps).To(Equal([]int64{10, 11, 12}))
			Expect(values).To(Equal([]int64{1, 2, 3}))
			h.close(ctx, w)
		})
})
