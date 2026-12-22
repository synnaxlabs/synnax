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
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: the writer that a waiting writer waited for", func() {
	const s = telem.SecondTS
	var (
		root                fs.FS
		db                  *cesium.DB
		stop                func()
		clock, data, beside cesium.ChannelKey
		chTypes             map[cesium.ChannelKey]telem.DataType
	)
	openDB := func(ctx SpecContext) {
		GinkgoHelper()
		db = openDBOnFS(ctx, root, cesium.WithClockKeys((&clockLease{}).take))
		db.SetRecordedClocks([]cesium.ChannelKey{clock})
		stop = StartRun(db.Run)
	}
	closeDB := func(ctx SpecContext) {
		GinkgoHelper()
		stop()
		Expect(db.Close(ctx)).To(Succeed())
	}
	BeforeEach(func(ctx SpecContext) {
		root = fs.NewMem()
		clock, data, beside = GenerateChannelKey(), GenerateChannelKey(),
			GenerateChannelKey()
		chTypes = map[cesium.ChannelKey]telem.DataType{
			clock:  telem.TimestampT,
			data:   telem.Int64T,
			beside: telem.Int64T,
		}
		openDB(ctx)
		DeferCleanup(closeDB)
	})
	open := func(ctx context.Context, start telem.TimeStamp) *cesium.Writer {
		GinkgoHelper()
		return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels:   []cesium.ChannelKey{clock, data},
			Types:      chTypes,
			Clock:      clock,
			Start:      start,
			Inheriting: true,
		}))
	}
	frame := func(stamp telem.TimeStamp) cesium.Frame {
		return telem.MultiFrame(
			[]cesium.ChannelKey{clock, data},
			[]telem.Series{
				telem.NewSeriesV(stamp), telem.NewSeriesV(int64(stamp / s)),
			},
		)
	}
	put := func(ctx context.Context, w *cesium.Writer, stamp telem.TimeStamp) {
		GinkgoHelper()
		mustWrite(ctx, w, frame(stamp))
		mustCommit(ctx, w)
	}
	// store stores a sample at stamp with w, which then closes.
	store := func(ctx context.Context, w *cesium.Writer, stamp telem.TimeStamp) {
		GinkgoHelper()
		put(ctx, w, stamp)
		Expect(w.Close(ctx)).To(Succeed())
	}
	stored := func(ctx context.Context) (stamps []telem.TimeStamp) {
		GinkgoHelper()
		for _, series := range MustSucceed(db.Read(ctx, telem.TimeRangeMax, clock)).
			Get(clock).Series {
			stamps = append(stamps, series.Unmarshal[telem.TimeStamp]()...)
		}
		return stamps
	}
	// expectMoved sends 30 s on late, and expects the stamps want and one moved sample.
	expectMoved := func(
		ctx context.Context,
		late *cesium.Writer,
		want ...telem.TimeStamp,
	) {
		GinkgoHelper()
		put(ctx, late, 30*s)
		moved, _ := late.TakeMoved()
		Expect(stored(ctx)).To(Equal(want))
		Expect(moved).To(HaveLen(1))
		Expect(late.Close(ctx)).To(Succeed())
	}

	DescribeTable("Should move a sample past the writer that it waited for, after an "+
		"earlier writer stored 100 s",
		func(ctx SpecContext, between bool) {
			first := open(ctx, 0)
			silent := open(ctx, 0)
			store(ctx, first, 100*s)
			// holder opens after first closed, and late waits for holder.
			holder := open(ctx, 0)
			mustWrite(ctx, holder, frame(50*s))
			late := open(ctx, 0)
			mustCommit(ctx, holder)
			Expect(holder.Close(ctx)).To(Succeed())
			if between {
				// silent takes the channel, stores nothing, and closes.
				mustWrite(ctx, silent, frame(20*s))
			}
			Expect(silent.Close(ctx)).To(Succeed())
			expectMoved(ctx, late, 50*s, 50*s+1, 100*s)
		},
		Entry("with no writer between them", false),
		Entry("with a writer between them that waited for the earlier one and stored "+
			"nothing", true),
	)

	DescribeTable("Should move a sample past the writer that it waited for, also when "+
		"a writer that stored nothing went on after the stored 100 s",
		func(ctx SpecContext, restart, between bool) {
			store(ctx, open(ctx, 0), 100*s)
			if restart {
				closeDB(ctx)
				openDB(ctx)
			}
			holder := open(ctx, 0)
			mustWrite(ctx, holder, frame(50*s))
			late := open(ctx, 0)
			mustCommit(ctx, holder)
			Expect(holder.Close(ctx)).To(Succeed())
			if between {
				Expect(open(ctx, 101*s).Close(ctx)).To(Succeed())
			}
			expectMoved(ctx, late, 50*s, 50*s+1, 100*s)
		},
		Entry("in one open of the database, with no writer between", false, false),
		Entry("in one open of the database", false, true),
		Entry("after a restart, with no writer between", true, false),
		Entry("after a restart", true, true),
	)

	DescribeTable("Should move a sample past the latest one of the writers that were "+
		"open at the same time",
		func(ctx SpecContext, earlier bool) {
			var after []telem.TimeStamp
			if earlier {
				store(ctx, open(ctx, 0), 100*s)
				after = append(after, 100*s)
			}
			holder := open(ctx, 0)
			mustWrite(ctx, holder, frame(60*s))
			late := open(ctx, 0)
			mustCommit(ctx, holder)
			Expect(holder.Close(ctx)).To(Succeed())
			store(ctx, open(ctx, 0), 50*s)
			expectMoved(ctx, late, append(
				[]telem.TimeStamp{50 * s, 60 * s, 60*s + 1}, after...,
			)...)
		},
		Entry("with no earlier writer", false),
		Entry("with an earlier writer that stored 100 s", true),
	)

	DescribeTable(
		"Should move a sample past the last writer that it waited for, after "+
			"one that stored nothing closed",
		func(ctx SpecContext, start telem.TimeStamp, handoff bool) {
			store(ctx, open(ctx, 0), 100*s)
			silent := open(ctx, start)
			late := open(ctx, 0)
			if handoff {
				holder := open(ctx, 0)
				Expect(db.Handoff(ctx, clock, silent, holder)).To(Succeed())
				Expect(silent.Close(ctx)).To(Succeed())
				store(ctx, holder, 50*s)
			} else {
				Expect(silent.Close(ctx)).To(Succeed())
				store(ctx, open(ctx, 0), 50*s)
			}
			expectMoved(ctx, late, 50*s, 50*s+1, 100*s)
		},
		// Only a writer that starts after the stored 100 s goes on with their segment.
		// One with no start starts now.
		Entry("that started before the stored 100 s", 1*s, false),
		Entry("that started after the stored 100 s", 101*s, false),
		Entry("that had no start", 0*s, false),
		Entry("that started before the stored 100 s and handed off", 1*s, true),
		Entry("that started after the stored 100 s and handed off", 101*s, true),
		Entry("that had no start and handed off", 0*s, true),
	)

	DescribeTable("Should move a sample past a writer that handed off before the open "+
		"and was open after it, when the next one stored nothing",
		func(ctx SpecContext, closes bool) {
			first, silent := open(ctx, 0), open(ctx, 0)
			put(ctx, first, 100*s)
			Expect(db.Handoff(ctx, clock, first, silent)).To(Succeed())
			late := open(ctx, 0)
			if closes {
				Expect(first.Close(ctx)).To(Succeed())
			}
			Expect(silent.Close(ctx)).To(Succeed())
			expectMoved(ctx, late, 100*s, 100*s+1)
			if !closes {
				Expect(first.Close(ctx)).To(Succeed())
			}
		},
		Entry("while the first one stays open", false),
		Entry("after the first one closed", true),
	)

	Context("With a second data channel", func() {
		openOf := func(
			ctx context.Context,
			start telem.TimeStamp,
			keys ...cesium.ChannelKey,
		) *cesium.Writer {
			GinkgoHelper()
			return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels:   keys,
				Types:      chTypes,
				Clock:      clock,
				Start:      start,
				Inheriting: true,
			}))
		}
		putBoth := func(
			ctx context.Context,
			w *cesium.Writer,
			stamp telem.TimeStamp,
		) {
			GinkgoHelper()
			mustWrite(ctx, w, telem.MultiFrame(
				[]cesium.ChannelKey{clock, data, beside},
				[]telem.Series{
					telem.NewSeriesV(stamp),
					telem.NewSeriesV(int64(stamp / s)),
					telem.NewSeriesV(int64(stamp / s)),
				},
			))
			mustCommit(ctx, w)
		}

		// The last writer wrote both channels. The one before it wrote only one of
		// them, at a later stamp. last opens before late, since it holds beside from
		// its open on.
		It("Should move a sample past the latest one of the writers that were open at "+
			"the same time", func(ctx SpecContext) {
			first := open(ctx, 0)
			last := openOf(ctx, 0, clock, data, beside)
			late := openOf(ctx, 0, clock, data, beside)
			store(ctx, first, 100*s)
			putBoth(ctx, last, 50*s)
			Expect(last.Close(ctx)).To(Succeed())
			putBoth(ctx, late, 30*s)
			Expect(stored(ctx)).To(Equal([]telem.TimeStamp{
				50 * s, 100 * s, 100*s + 1,
			}))
			Expect(late.Close(ctx)).To(Succeed())
		})

		It("Should move no sample when the second channel got its samples at stored "+
			"stamps", func(ctx SpecContext) {
			first := open(ctx, 0)
			put(ctx, first, 100*s)
			// placed closes only when the stamps that it uses are durable.
			Expect(first.Sync(ctx)).To(Succeed())
			placed := openOf(ctx, 100*s, beside)
			late := openOf(ctx, 0, clock, data, beside)
			mustWrite(ctx, placed, telem.UnaryFrame(
				beside,
				telem.NewSeriesV[int64](100),
			))
			mustCommit(ctx, placed)
			Expect(placed.Close(ctx)).To(Succeed())
			Expect(first.Close(ctx)).To(Succeed())
			putBoth(ctx, late, 30*s)
			Expect(stored(ctx)).To(Equal([]telem.TimeStamp{30 * s, 100 * s}))
			Expect(late.Close(ctx)).To(Succeed())
		})

		It("Should move no sample when no writer that was open at the same time wrote "+
			"the second channel", func(ctx SpecContext) {
			earlier := openOf(ctx, 0, clock, data, beside)
			putBoth(ctx, earlier, 10*s)
			Expect(earlier.Close(ctx)).To(Succeed())
			first, late := open(ctx, 0), openOf(ctx, 0, clock, data, beside)
			store(ctx, first, 100*s)
			putBoth(ctx, late, 30*s)
			Expect(stored(ctx)).To(Equal([]telem.TimeStamp{10 * s, 30 * s, 100 * s}))
			Expect(late.Close(ctx)).To(Succeed())
		})
	})

	DescribeTable("Should move no sample past a writer that closed before the open, "+
		"after a delete of the samples of the one that was open at the same time",
		func(ctx SpecContext, earlier bool) {
			var want []telem.TimeStamp
			if earlier {
				store(ctx, open(ctx, 0), 50*s)
				want = append(want, 50*s)
			}
			holder, late := open(ctx, 0), open(ctx, 0)
			store(ctx, holder, 100*s)
			Expect(db.DeleteTimeRange(
				ctx,
				[]cesium.ChannelKey{clock, data},
				nil,
				telem.TimeRange{Start: 90 * s, End: 110 * s},
			)).To(Succeed())
			put(ctx, late, 30*s)
			Expect(stored(ctx)).To(Equal(append([]telem.TimeStamp{30 * s}, want...)))
			Expect(late.Close(ctx)).To(Succeed())
		},
		Entry("with no earlier writer", false),
		Entry("with an earlier writer", true),
	)

	// Two closed writers give one record, which knows only its first stamp and its end.
	// The sample then passes that of a writer that closed before the open: too far, but
	// never out of order.
	It("Should move a sample past the last one left after a delete, when the writers "+
		"that were open at the same time stored some before and after it", func(
		ctx SpecContext,
	) {
		store(ctx, open(ctx, 0), 50*s)
		before, after, late := open(ctx, 0), open(ctx, 0), open(ctx, 0)
		store(ctx, before, 20*s)
		store(ctx, after, 100*s)
		Expect(db.DeleteTimeRange(
			ctx,
			[]cesium.ChannelKey{clock, data},
			nil,
			telem.TimeRange{Start: 90 * s, End: 110 * s},
		)).To(Succeed())
		expectMoved(ctx, late, 20*s, 50*s, 50*s+1)
	})

	DescribeTable("Should move no sample past those that a writer put on stored stamps",
		func(ctx SpecContext, last bool, want ...telem.TimeStamp) {
			openOf := func(
				start telem.TimeStamp,
				key cesium.ChannelKey,
			) *cesium.Writer {
				GinkgoHelper()
				return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
					Channels:   []cesium.ChannelKey{key},
					Types:      chTypes,
					Clock:      clock,
					Start:      start,
					Inheriting: true,
				}))
			}
			stamps := openOf(100*s, clock)
			mustWrite(ctx, stamps, telem.UnaryFrame(
				clock,
				telem.NewSeriesV(100*s),
			))
			mustCommit(ctx, stamps)
			Expect(stamps.Close(ctx)).To(Succeed())

			// holder keeps the clock from late, and stores nothing.
			holder, placed := openOf(0, clock), openOf(100*s, data)
			late := open(ctx, 0)
			mustWrite(ctx, placed, telem.UnaryFrame(
				data,
				telem.NewSeriesV[int64](100),
			))
			mustCommit(ctx, placed)
			Expect(placed.Close(ctx)).To(Succeed())
			if last {
				Expect(holder.Close(ctx)).To(Succeed())
			} else {
				next := open(ctx, 0)
				Expect(holder.Close(ctx)).To(Succeed())
				store(ctx, next, 50*s)
			}
			put(ctx, late, 30*s)
			Expect(stored(ctx)).To(Equal(want))
			Expect(late.Close(ctx)).To(Succeed())
		},
		Entry("when that writer was the last one", true, 30*s, 100*s),
		Entry("when the last one stored earlier samples on its own stamps", false,
			30*s, 50*s, 100*s),
	)
})
