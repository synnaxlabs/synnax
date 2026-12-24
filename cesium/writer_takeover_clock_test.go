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
	"fmt"
	"slices"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Takeover", func() {
	var (
		db           *cesium.DB
		handled      *handledErrors
		d1, d2, d3   cesium.ChannelKey
		chTypes      map[cesium.ChannelKey]telem.DataType
		next         telem.TimeStamp
		moving, both []cesium.ChannelKey
		// stop stops the Run of db.
		stop func()
	)
	start := func(ctx SpecContext, fs xfs.FS) {
		GinkgoHelper()
		handled = &handledErrors{}
		lease := &clockLease{}
		db = DeferCloseContext(openDBOnFS(
			ctx,
			fs,
			cesium.WithClockKeys(lease.take),
			cesium.WithErrorHandler(handled.add),
		))
		db.SetRecordedClocks(nil)
		stop = StartRun(db.Run)
	}
	BeforeEach(func() {
		d1, d2, d3 = GenerateChannelKey(), GenerateChannelKey(), GenerateChannelKey()
		moving, both = []cesium.ChannelKey{d1}, []cesium.ChannelKey{d1, d2}
		chTypes = map[cesium.ChannelKey]telem.DataType{
			d1: telem.Int64T,
			d2: telem.Int64T,
			d3: telem.Int64T,
		}
		next = 10
	})
	// open opens a writer of g from next that inherits the claims of other writers.
	open := func(ctx SpecContext, g cesium.Group) *cesium.Writer {
		GinkgoHelper()
		return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Types:      chTypes,
			Groups:     []cesium.Group{g},
			Start:      next * telem.SecondTS,
			Inheriting: true,
		}))
	}
	// frame returns the frame of keys at next under the clock of w, and advances next.
	// Each sample is its second.
	frame := func(w *cesium.Writer, keys ...cesium.ChannelKey) cesium.Frame {
		series := make([]telem.Series, 0, len(keys)+1)
		series = append(series, telem.NewSeriesSecondsTSV(next))
		for range keys {
			series = append(series, telem.NewSeriesV(int64(next)))
		}
		next++
		return telem.MultiFrame(
			slices.Concat([]cesium.ChannelKey{w.Clocks()[0]}, keys),
			series,
		)
	}
	step := func(ctx SpecContext, w *cesium.Writer, keys ...cesium.ChannelKey) {
		GinkgoHelper()
		mustWrite(ctx, w, frame(w, keys...))
	}
	// pause leaves d1 out of n committed frames of w, each followed by a frame of both.
	pause := func(ctx SpecContext, w *cesium.Writer, n int) {
		GinkgoHelper()
		for range n {
			step(ctx, w, d2)
			mustCommit(ctx, w)
			step(ctx, w, both...)
		}
	}
	stored := func(ctx SpecContext, key cesium.ChannelKey) []int64 {
		GinkgoHelper()
		read := MustSucceed(db.Read(ctx, telem.TimeRangeMax, key)).Get(key)
		out := make([]int64, 0, read.Len())
		for _, s := range read.Series {
			out = append(out, s.Unmarshal[int64]()...)
		}
		return out
	}
	// expectLost expects a write of d1 on w to fail as a write of a key that another
	// writer claims.
	expectLost := func(ctx SpecContext, w *cesium.Writer) {
		GinkgoHelper()
		_, _, err := w.Write(ctx, frame(w, both...), nil)
		_, held := errors.AsType[cesium.HeldError](err)
		Expect(held).To(BeTrue(), "got %v", err)
	}

	It("Should commit the samples of the writer that loses a channel, and store those "+
		"of the other writer after them", func(ctx SpecContext) {
		start(ctx, xfs.NewMem())
		from := DeferCloseContext(open(ctx, cesium.Group{Keys: both}))
		step(ctx, from, both...)
		step(ctx, from, both...)
		to := DeferCloseContext(open(ctx, cesium.Group{Keys: moving}))
		Expect(db.Takeover(ctx, from, to, d1)).To(Succeed())
		Expect(stored(ctx, d1)).To(Equal([]int64{10, 11}))
		Expect(stored(ctx, d2)).To(Equal([]int64{10, 11}))
		expectLost(ctx, from)
		step(ctx, to, d1)
		mustCommit(ctx, to)
		Expect(stored(ctx, d1)).To(Equal([]int64{10, 11, 13}))
		Expect(handled.list()).To(BeEmpty())
	})

	Describe("With later stored data of the channel", func() {
		// take stores d1 at 30 s and 31 s, then at 10 s by a writer that still claims
		// it. It returns a writer from begin that took d1 to its own clock.
		take := func(ctx SpecContext, begin telem.TimeStamp) *cesium.Writer {
			GinkgoHelper()
			start(ctx, xfs.NewMem())
			next = 30
			later := open(ctx, cesium.Group{Keys: moving})
			step(ctx, later, d1)
			step(ctx, later, d1)
			mustCommit(ctx, later)
			Expect(later.Close(ctx)).To(Succeed())
			next = 10
			from := DeferCloseContext(open(ctx, cesium.Group{Keys: both}))
			step(ctx, from, both...)
			next = begin
			to := open(ctx, cesium.Group{Keys: moving})
			Expect(db.Takeover(ctx, from, to, d1)).To(Succeed())
			return to
		}

		DescribeTable("Should store the samples of the other writer that are free",
			func(ctx SpecContext, begin, first telem.TimeStamp, want []int64) {
				to := take(ctx, begin)
				next = first
				step(ctx, to, d1)
				step(ctx, to, d1)
				mustCommit(ctx, to)
				Expect(to.Close(ctx)).To(Succeed())
				Expect(stored(ctx, d1)).To(Equal(want))
				Expect(handled.list()).To(BeEmpty())
			},
			Entry("before that data", telem.TimeStamp(20), telem.TimeStamp(20),
				[]int64{10, 20, 21, 30, 31}),
			Entry("after that data", telem.TimeStamp(20), telem.TimeStamp(32),
				[]int64{10, 30, 31, 32, 33}),
			Entry("after that data, from a start inside it", telem.TimeStamp(30),
				telem.TimeStamp(32), []int64{10, 30, 31, 32, 33}),
		)

		DescribeTable("Should refuse a commit over that data and keep it", func(
			ctx SpecContext,
			begin, at telem.TimeStamp,
		) {
			to := take(ctx, begin)
			next = at
			step(ctx, to, d1)
			overlap := SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("its stored data from")),
			)
			Expect(to.Commit(ctx, nil)).Error().To(overlap)
			Expect(to.Close(ctx)).To(overlap)
			Expect(stored(ctx, d1)).To(Equal([]int64{10, 30, 31}))
		},
			Entry("at its first sample", telem.TimeStamp(20), telem.TimeStamp(30)),
			Entry("at its last sample", telem.TimeStamp(20), telem.TimeStamp(31)),
			Entry("at its first sample, from a start there", telem.TimeStamp(30),
				telem.TimeStamp(30)),
			Entry("at its last sample, from a start inside it", telem.TimeStamp(30),
				telem.TimeStamp(31)),
		)
	})

	DescribeTable(
		"Should store the next samples of a writer that gets a channel back when the "+
			"other writer closes",
		func(ctx SpecContext, writers, samples int, writes bool, gap telem.TimeStamp) {
			start(ctx, xfs.NewMem())
			var want1, want2 []int64
			from := DeferCloseContext(open(ctx, cesium.Group{Keys: both}))
			fromStep := func() {
				GinkgoHelper()
				want1, want2 = append(want1, int64(next)), append(want2, int64(next))
				step(ctx, from, both...)
			}
			fromStep()
			mustCommit(ctx, from)
			for i := range writers {
				to := open(ctx, cesium.Group{Keys: moving})
				if i == 0 {
					Expect(db.Takeover(ctx, from, to, d1)).To(Succeed())
				}
				for range samples {
					want1 = append(want1, int64(next))
					step(ctx, to, d1)
				}
				mustCommit(ctx, to)
				if writes {
					// No commit stores this sample before from gets d1 back.
					want2 = append(want2, int64(next))
					MustSucceed2(from.Write(
						ctx,
						frame(from, both...),
						func(k cesium.ChannelKey) bool { return k == d1 },
					))
				}
				Expect(to.Close(ctx)).To(Succeed())
			}
			next += gap
			fromStep()
			fromStep()
			mustCommit(ctx, from)
			Expect(stored(ctx, d1)).To(Equal(want1))
			Expect(stored(ctx, d2)).To(Equal(want2))
			Expect(handled.list()).To(BeEmpty())
		},
		Entry("with no write in between", 1, 1, false, telem.TimeStamp(0)),
		Entry("after many samples of the other writer", 1, 50, false,
			telem.TimeStamp(0)),
		Entry("after two other writers", 2, 1, false, telem.TimeStamp(0)),
		Entry("after more time than one segment holds", 1, 1, false,
			telem.TimeStamp(8*24*3600)),
		Entry("with samples of another channel that no commit stored yet", 1, 1, true,
			telem.TimeStamp(0)),
	)

	It("Should move nothing when the first writer does not claim the channel", func(
		ctx SpecContext,
	) {
		start(ctx, xfs.NewMem())
		from := DeferCloseContext(open(ctx, cesium.Group{Keys: both}))
		step(ctx, from, both...)
		to := DeferCloseContext(open(ctx, cesium.Group{Keys: moving}))
		Expect(db.Takeover(ctx, from, to, d3)).To(Succeed())
		step(ctx, from, both...)
		Expect(db.Takeover(ctx, from, to, d1)).To(Succeed())
		Expect(db.Takeover(ctx, from, to, d1)).To(Succeed())
		step(ctx, to, d1)
		mustCommit(ctx, to)
		Expect(stored(ctx, d1)).To(Equal([]int64{10, 11, 12}))
	})

	It("Should take a channel that a pause moved to another clock of the first writer",
		func(ctx SpecContext) {
			start(ctx, xfs.NewMem())
			from := DeferCloseContext(
				open(ctx, cesium.Group{Keys: both, Adaptive: true}),
			)
			step(ctx, from, both...)
			pause(ctx, from, 64)
			mustCommit(ctx, from)
			want := stored(ctx, d1)
			Expect(want).To(HaveLen(65))
			to := DeferCloseContext(open(ctx, cesium.Group{Keys: moving}))
			Expect(db.Takeover(ctx, from, to, d1)).To(Succeed())
			expectLost(ctx, from)
			want = append(want, int64(next))
			step(ctx, to, d1)
			mustCommit(ctx, to)
			Expect(stored(ctx, d1)).To(Equal(want))
		})

	It("Should take a channel that a pause moves while the takeover waits for a sync",
		func(ctx SpecContext) {
			hold := &syncHold{
				dirs:    []string{channelKeyToPath(d2)},
				held:    make(chan struct{}),
				release: make(chan struct{}),
			}
			release := sync.OnceFunc(func() { close(hold.release) })
			DeferCleanup(release)
			start(ctx, holdSyncFS{FS: xfs.NewMem(), h: hold})
			from := DeferCloseContext(
				open(ctx, cesium.Group{Keys: both, Adaptive: true}),
			)
			step(ctx, from, both...)
			pause(ctx, from, 63)
			step(ctx, from, d2)
			mustCommit(ctx, from)
			want := stored(ctx, d1)
			to := DeferCloseContext(open(ctx, cesium.Group{Keys: moving}))
			hold.armed.Store(true)
			synced, taken := make(chan error, 1), make(chan error, 1)
			go func() { synced <- from.Sync(ctx) }()
			Eventually(ctx, hold.held).Should(BeClosed())
			go func() { taken <- db.Takeover(ctx, from, to, d1) }()
			Consistently(taken).ShouldNot(Receive())
			want = append(want, int64(next))
			fr := mustWrite(ctx, from, frame(from, both...))
			Expect(fr.Get(d1).Series[0].Clock).ToNot(Equal(from.Clocks()[0]))
			release()
			Eventually(ctx, synced).Should(Receive(Succeed()))
			Eventually(ctx, taken).Should(Receive(Succeed()))
			expectLost(ctx, from)
			want = append(want, int64(next))
			step(ctx, to, d1)
			mustCommit(ctx, to)
			Expect(stored(ctx, d1)).To(Equal(want))
		}, SpecTimeout(time.Minute))

	DescribeTable("Should refuse a channel of a writer that takes its times from "+
		"another channel",
		func(ctx SpecContext, sameSource bool) {
			start(ctx, xfs.NewMem())
			source := DeferCloseContext(
				open(ctx, cesium.Group{Keys: []cesium.ChannelKey{d3}}),
			)
			step(ctx, source, d3)
			mustCommit(ctx, source)
			Expect(source.Sync(ctx)).To(Succeed())
			next = 10
			from := DeferCloseContext(open(ctx, cesium.Group{Keys: moving, TimeOf: d3}))
			mustWrite(ctx, from, telem.UnaryFrame(d1, telem.NewSeriesV[int64](10)))
			g := cesium.Group{Keys: moving}
			if sameSource {
				g.TimeOf = d3
			} else {
				next = 20
			}
			to := DeferCloseContext(open(ctx, g))
			Expect(db.Takeover(ctx, from, to, d1)).To(SatisfyAll(
				MatchError(errors.ErrUnsupported),
				MatchError(ContainSubstring(fmt.Sprintf("channel <%d>", d1))),
				Not(beMarked(cesium.ErrTakeoverRefused)),
			))
			mustCommit(ctx, from)
			Expect(stored(ctx, d1)).To(Equal([]int64{10}))
		},
		Entry("when the other writer picks its clock", false),
		Entry("when both take them from one channel, so they share a clock", true),
	)

	DescribeTable("Should refuse a takeover that the first writer cannot give", func(
		ctx SpecContext,
		arrange func(SpecContext) (from, to *cesium.Writer),
		matcher OmegaMatcher,
	) {
		start(ctx, xfs.NewMem())
		from, to := arrange(ctx)
		Expect(db.Takeover(ctx, from, to, d1)).
			To(SatisfyAll(matcher, beMarked(cesium.ErrTakeoverRefused)))
	},
		Entry("because it is bounded", func(ctx SpecContext) (from, to *cesium.Writer) {
			// A later writer holds d1, so to does not claim it at its open.
			DeferCloseContext(MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Types:  chTypes,
				Groups: []cesium.Group{{Keys: moving}},
				Start:  100 * telem.SecondTS,
			})))
			from = DeferCloseContext(MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Types:   chTypes,
				Groups:  []cesium.Group{{Keys: both}},
				Start:   next * telem.SecondTS,
				Bounded: true,
			})))
			step(ctx, from, both...)
			mustCommit(ctx, from)
			to = DeferCloseContext(open(ctx, cesium.Group{Keys: moving}))
			return from, to
		}, SatisfyAll(
			MatchError(errors.ErrUnsupported),
			MatchError(ContainSubstring("is bounded")),
		)),
		Entry("because it closed", func(ctx SpecContext) (from, to *cesium.Writer) {
			from = open(ctx, cesium.Group{Keys: both})
			step(ctx, from, both...)
			mustCommit(ctx, from)
			Expect(from.Close(ctx)).To(Succeed())
			to = DeferCloseContext(open(ctx, cesium.Group{Keys: moving}))
			return from, to
		}, MatchError(cesium.ErrWriterClosed)),
		Entry("because it failed", func(ctx SpecContext) (from, to *cesium.Writer) {
			from = open(ctx, cesium.Group{Keys: both})
			Expect(from.Write(ctx, telem.MultiFrame(
				[]cesium.ChannelKey{from.Clocks()[0], d1, d2},
				[]telem.Series{
					telem.NewSeriesSecondsTSV(11, 10),
					telem.NewSeriesV[int64](11, 10),
					telem.NewSeriesV[int64](11, 10),
				},
			), nil)).Error().To(MatchError(ContainSubstring("time out of order")))
			DeferCleanup(func(ctx SpecContext) {
				Expect(from.Close(ctx)).
					To(MatchError(ContainSubstring("time out of order")))
			})
			to = DeferCloseContext(open(ctx, cesium.Group{Keys: moving}))
			return from, to
		}, MatchError(ContainSubstring("time out of order"))),
	)

	It("Should fail once the database closed", func(ctx SpecContext) {
		start(ctx, xfs.NewMem())
		from := open(ctx, cesium.Group{Keys: both})
		to := open(ctx, cesium.Group{Keys: moving})
		Expect(to.Close(ctx)).To(Succeed())
		Expect(from.Close(ctx)).To(Succeed())
		stop()
		Expect(db.Close(ctx)).To(Succeed())
		Expect(db.Takeover(ctx, from, to, d1)).To(MatchError(cesium.ErrDBClosed))
	})

	It("Should refuse a writer that stores no samples, and a takeover by the same "+
		"writer", func(ctx SpecContext) {
		start(ctx, xfs.NewMem())
		from := DeferCloseContext(open(ctx, cesium.Group{Keys: both}))
		step(ctx, from, both...)
		to := DeferCloseContext(MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Types:    chTypes,
			Groups:   []cesium.Group{{Keys: moving}},
			Start:    next * telem.SecondTS,
			Unstored: true,
		})))
		Expect(db.Takeover(ctx, from, to, d1)).To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("store samples on two clocks")),
			Not(beMarked(cesium.ErrTakeoverRefused)),
		))
		Expect(db.Takeover(ctx, from, from, d1)).To(SatisfyAll(
			MatchError(validate.ErrValidation),
			beMarked(cesium.ErrTakeoverRefused),
		))
		step(ctx, from, both...)
		mustCommit(ctx, from)
		Expect(stored(ctx, d1)).To(Equal([]int64{10, 11}))
	})
})
