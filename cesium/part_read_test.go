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
	"math/rand/v2"
	"os"
	"runtime"
	"slices"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/place"
	"github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/io/fs"
	fstestutil "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
)

var _ = Describe("Part reads", func() {
	var (
		mem fs.FS
		db  *cesium.DB
	)
	// sealed is the time range of the samples of the sealed segment that the part
	// holds.
	sealed := telem.TimeRange{Start: telem.SecondTS, End: 2 * telem.SecondTS}
	// index is the channel of key 1, which each spec writes.
	index := testutil.Channel{Key: 1, IsIndex: true, DataType: telem.TimestampT}
	BeforeEach(func(ctx SpecContext) {
		mem = fs.NewMem()
		clock := timetestutil.NewClock(
			time.Date(2026, time.November, 1, 0, 0, 0, 0, time.UTC),
		)
		watch, taken := watchHeads()
		db = mustOpenParted(ctx, mem, clock, watch)
		Expect(write(ctx, db, telem.SecondTS, telem.UnaryFrame(
			cesium.ChannelKey(1),
			telem.NewSeries([]telem.TimeStamp{telem.SecondTS}),
		), index)).To(Succeed())
		switchTwice(clock, taken)
		Expect(mem.Exists(partFile)).To(BeTrue())
	})

	It("Should read the samples of a sealed segment whose record a part holds",
		func(ctx SpecContext) {
			f := MustSucceed(mem.Open(partFile, os.O_RDONLY))
			b := make([]byte, MustSucceed(f.Stat()).Size())
			MustSucceed(f.ReadAt(b, 0))
			Expect(f.Close()).To(Succeed())
			Expect(mem.Remove(partFile)).To(Succeed())
			// The read fails while the part is gone once the state forgets the segment.
			Eventually(func() error {
				_, err := db.Read(ctx, sealed, 1)
				return err
			}).Should(MatchError(place.ErrCorrupt))
			f = MustSucceed(mem.Open(partFile, os.O_CREATE|os.O_RDWR))
			MustSucceed(f.WriteAt(b, 0))
			Expect(f.Close()).To(Succeed())
			Expect(MustSucceed(db.Read(ctx, sealed, 1)).Get(1).Series).To(ConsistOf(
				MatchSeriesDataV(telem.SecondTS),
			))
		})

	flipPart := func() {
		GinkgoHelper()
		f := MustSucceed(mem.Open(partFile, os.O_RDWR))
		b := make([]byte, 1)
		MustSucceed(f.ReadAt(b, 4096+10))
		b[0] ^= 0xFF
		MustSucceed(f.WriteAt(b, 4096+10))
		Expect(f.Close()).To(Succeed())
	}
	failPart := func(ctx SpecContext) {
		GinkgoHelper()
		flipPart()
		Eventually(func() error {
			_, err := db.Read(ctx, sealed, 1)
			return err
		}).Should(SatisfyAll(
			MatchError(place.ErrCorrupt),
			MatchError(ContainSubstring("fails its check")),
		))
	}

	checkFailure := func(err error) {
		GinkgoHelper()
		Expect(err).To(MatchError(place.ErrCorrupt))
		Expect(MustBeOK(errors.AsType[cesium.ChannelError](err)).Key).
			To(Equal(cesium.ChannelKey(1)))
		Expect(strings.Count(err.Error(), "channel <1>")).To(Equal(1))
	}

	DescribeTable(
		"Should retry a failed part only on a new seek",
		func(ctx SpecContext, seek func(*cesium.Iterator, context.Context) bool) {
			failPart(ctx)
			iter := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
				Bounds: sealed, Channels: []cesium.ChannelKey{1},
			}))
			DeferCleanup(iter.Close)
			Expect(seek(iter, ctx)).To(BeFalse())
			checkFailure(iter.Error())
			flipPart()
			Expect(iter.Next(ctx, cesium.AutoSpan)).To(BeFalse())
			Expect(iter.Prev(ctx, cesium.AutoSpan)).To(BeFalse())
			checkFailure(iter.Error())
			Expect(seek(iter, ctx)).To(BeTrue())
			Expect(iter.Error()).To(Succeed())
			Expect(iter.Close()).To(Succeed())
		},
		Entry("first", (*cesium.Iterator).SeekFirst),
		Entry("last", (*cesium.Iterator).SeekLast),
		Entry(
			"forward",
			func(i *cesium.Iterator, ctx context.Context) bool {
				return i.SeekGE(ctx, sealed.Start)
			},
		),
		Entry(
			"backward",
			func(i *cesium.Iterator, ctx context.Context) bool {
				return i.SeekLE(ctx, sealed.Start)
			},
		),
	)

	It("Should report a failed part before moving past a fixed chunk", func(
		ctx SpecContext,
	) {
		failPart(ctx)
		iter := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
			Bounds: sealed, Channels: []cesium.ChannelKey{1},
		}))
		DeferCleanup(iter.Close)
		Expect(iter.Prev(ctx, telem.Second)).To(BeFalse())
		checkFailure(iter.Error())
		flipPart()
		iter.SetBounds(sealed)
		Expect(iter.Error()).To(Succeed())
		Expect(iter.Prev(ctx, telem.Second)).To(BeTrue())
		Expect(
			iter.Value().Get(1).Series,
		).To(ConsistOf(MatchSeriesDataV(telem.SecondTS)))
		Expect(iter.Close()).To(Succeed())
	})

	DescribeTable("Should keep a timed sibling when a clock part fails",
		func(ctx SpecContext, span telem.TimeSpan, reduction telem.Reduction) {
			chs := withIndex(2, 3, telem.Int64T)
			Expect(write(ctx, db, sealed.Start, telem.MultiFrame(
				[]cesium.ChannelKey{2, 3},
				[]telem.Series{
					telem.NewSeriesV(sealed.Start),
					telem.NewSeriesV(int64(7)),
				},
			), chs...)).To(Succeed())
			failPart(ctx)
			iter := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
				Channels:  []cesium.ChannelKey{1, 3},
				Timed:     []cesium.ChannelKey{3},
				Bounds:    sealed,
				Reduction: reduction,
			}))
			DeferCleanup(func() { checkFailure(iter.Close()) })
			Expect(iter.SeekFirst(ctx)).To(BeTrue())
			checkFailure(iter.Error())
			Expect(iter.Next(ctx, span)).To(BeTrue())
			Expect(iter.Value().Get(1).Series).To(BeEmpty())
			Expect(
				iter.Value().Get(2).Series,
			).To(ConsistOf(MatchSeriesDataV(sealed.Start)))
			Expect(iter.Value().Get(3).Series).To(ConsistOf(MatchSeriesDataV(int64(7))))
			checkFailure(iter.Error())
		},
		Entry("auto", cesium.AutoSpan, telem.Reduction{}),
		Entry("fixed", telem.Second, telem.Reduction{}),
		Entry("limited", telem.Second, telem.Reduction{Variant: telem.LimitReduction{
			Aggregation: telem.AggregationAverage, PointLimit: 1,
		}}),
	)

	It("Should reject a reverse seek before a failed part can give a prefix", func(
		ctx SpecContext,
	) {
		failPart(ctx)
		last := 3 * telem.SecondTS
		Expect(write(ctx, db, last, telem.UnaryFrame(
			cesium.ChannelKey(1), telem.NewSeriesV(last),
		), index)).To(Succeed())
		iter := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
			Bounds: telem.TimeRangeMax, Channels: []cesium.ChannelKey{1},
		}))
		DeferCleanup(func() { checkFailure(iter.Close()) })
		Expect(iter.SeekLast(ctx)).To(BeFalse())
		checkFailure(iter.Error())
		Expect(iter.Prev(ctx, cesium.AutoSpan)).To(BeFalse())
		Expect(iter.Valid()).To(BeFalse())
		Expect(iter.Value().Count()).To(BeZero())
		checkFailure(iter.Error())
	})

	DescribeTable(
		"Should read nothing, with no error, in bounds that need no sample of a "+
			"damaged part, and read the part once wider bounds need it",
		func(ctx SpecContext, bounds telem.TimeRange, repaired bool) {
			failPart(ctx)
			Expect(MustSucceed(db.Read(ctx, bounds, 1)).Count()).To(BeZero())
			iter := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
				Bounds:   bounds,
				Channels: []cesium.ChannelKey{1},
			}))
			Expect(iter.SeekFirst(ctx)).To(BeFalse())
			Expect(iter.SeekLast(ctx)).To(BeFalse())
			Expect(iter.Valid()).To(BeFalse())
			Expect(iter.Error()).To(Succeed())
			if repaired {
				flipPart()
			}
			iter.SetBounds(sealed)
			Expect(iter.SeekFirst(ctx)).To(Equal(repaired))
			if !repaired {
				Expect(iter.Close()).To(MatchError(place.ErrCorrupt))
				return
			}
			Expect(iter.Next(ctx, cesium.AutoSpan)).To(BeTrue())
			Expect(
				iter.Value().Get(1).Series,
			).To(ConsistOf(MatchSeriesDataV(telem.SecondTS)))
			Expect(iter.Close()).To(Succeed())
		},
		Entry("empty, at the first stamp of the part, which stays damaged",
			sealed.Start.Range(sealed.Start), false),
		Entry("empty, at the first stamp of the part, which a repair heals first",
			sealed.Start.Range(sealed.Start), true),
		Entry("all before the part, which stays damaged",
			telem.TimeRange{End: sealed.Start}, false),
	)
})

var _ = Describe("Reads over parts that keep their last load", func() {
	var (
		db  *partedDB
		old cesium.Frame
	)
	// The samples of data1 in slot 0 are in part 1 on clock2, and those in slots 1 to 3
	// on clock1. The read opens on slot 2 alone, so the parts that it reaches do not
	// name clock2.
	BeforeEach(func(ctx SpecContext) {
		db = openPartedDB(ctx, true)
		r := rand.New(rand.NewPCG(1, 7724))
		old = slotFrame(r, 0, 20, clock2, data1)
		Expect(write(ctx, db.DB, slot(0), old, slotChannels(clock2, data1)...)).
			To(Succeed())
		db.switchHead()
		db.reopen(ctx)
		for i := 1; i < 4; i++ {
			fr := slotFrame(r, i, 20, clock1, data1)
			Expect(write(ctx, db.DB, slot(i), fr, slotChannels(clock1, data1)...)).
				To(Succeed())
			db.switchHead()
		}
		// The switch after a seal moves the sealed records to a part.
		Expect(write(
			ctx,
			db.DB,
			slot(4),
			slotFrame(r, 4, 20, clock1, data1),
			slotChannels(clock1, data1)...,
		)).To(Succeed())
		db.switchHead()
		db.reopen(ctx)
	})
	open := func(ctx context.Context) *cesium.Iterator {
		GinkgoHelper()
		iter := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
			Channels: []cesium.ChannelKey{data1},
			Timed:    []cesium.ChannelKey{data1},
			Bounds:   slot(2).Range(slot(3)),
		}))
		Expect(iter.SeekFirst(ctx)).To(BeTrue())
		Expect(iter.Next(ctx, cesium.AutoSpan)).To(BeTrue())
		return iter
	}
	// cutSlot deletes the samples of slot i from clock and data1.
	cutSlot := func(ctx context.Context, clock cesium.ChannelKey, i int) {
		GinkgoHelper()
		Expect(db.DeleteTimeRange(
			ctx,
			[]cesium.ChannelKey{clock, data1},
			nil,
			slot(i).Range(slot(i+1)),
		)).To(Succeed())
	}
	// cutClock cuts clock1, so the next step of a read on it keeps its last load.
	cutClock := func(ctx context.Context) {
		GinkgoHelper()
		cutSlot(ctx, clock1, 3)
	}
	// readOld moves the bounds of iter to slot 0, and returns the values of data1 and
	// their stamps there.
	readOld := func(
		ctx context.Context,
		iter *cesium.Iterator,
	) ([]int64, []telem.TimeStamp) {
		GinkgoHelper()
		iter.SetBounds(slot(0).Range(slot(1)))
		iter.SeekFirst(ctx)
		var (
			values []int64
			stamps []telem.TimeStamp
		)
		for iter.Next(ctx, cesium.AutoSpan) {
			for _, s := range iter.Value().Get(data1).Series {
				values = append(values, s.Unmarshal[int64]()...)
			}
			for _, s := range iter.Value().Get(clock2).Series {
				stamps = append(stamps, s.Unmarshal[telem.TimeStamp]()...)
			}
		}
		return values, stamps
	}
	expectOld := func(ctx context.Context, iter *cesium.Iterator) {
		GinkgoHelper()
		values, stamps := readOld(ctx, iter)
		Expect(iter.Close()).To(Succeed())
		Expect(values).To(Equal(old.Get(data1).Series[0].Unmarshal[int64]()))
		Expect(stamps).To(Equal(old.Get(clock2).Series[0].Unmarshal[telem.TimeStamp]()))
	}
	expectNone := func(ctx context.Context, iter *cesium.Iterator) {
		GinkgoHelper()
		values, stamps := readOld(ctx, iter)
		Expect(iter.Error()).To(Succeed())
		Expect(iter.Close()).To(Succeed())
		Expect(values).To(BeEmpty())
		Expect(stamps).To(BeEmpty())
	}

	It(
		"Should read an old part on a clock that the bounds did not reach before",
		func(ctx SpecContext) {
			expectOld(ctx, open(ctx))
		},
	)

	It("Should read an old part on such a clock after a delete cut the first clock",
		func(ctx SpecContext) {
			iter := open(ctx)
			cutClock(ctx)
			Expect(iter.SeekFirst(ctx)).To(BeTrue())
			expectOld(ctx, iter)
		})

	// switchAway switches the log twice, so the heads after it hold no record that a
	// delete before it took.
	switchAway := func(ctx context.Context) {
		GinkgoHelper()
		db.switchHead()
		fr := slotFrame(rand.New(rand.NewPCG(3, 964)), 5, 20, clock1)
		Expect(write(ctx, db.DB, slot(5), fr, slotChannels(clock1)...)).To(Succeed())
		db.switchHead()
	}

	DescribeTable("Should read no sample of an old part that deletes cut from both "+
		"clocks between the calls of a read", func(ctx SpecContext, away bool) {
		iter := open(ctx)
		cutClock(ctx)
		Expect(iter.SeekFirst(ctx)).To(BeTrue())
		cutSlot(ctx, clock2, 0)
		if away {
			switchAway(ctx)
		}
		expectNone(ctx, iter)
	},
		Entry("before a switch", false),
		Entry("after two switches", true),
	)

	It("Should read an old part on such a clock after a range delete between two "+
		"calls empties the bounds", func(ctx SpecContext) {
		iter := open(ctx)
		cutSlot(ctx, clock1, 2)
		switchAway(ctx)
		Expect(iter.SeekFirst(ctx)).To(BeFalse())
		Expect(iter.Error()).To(Succeed())
		expectOld(ctx, iter)
	})

	It(
		"Should fail each call after a Delete of its key, also as the bounds move to an "+
			"old part",
		func(ctx SpecContext) {
			iter := open(ctx)
			deleteKeys(db.DB, data1)
			switchAway(ctx)
			Expect(iter.SeekFirst(ctx)).To(BeFalse())
			Expect(iter.Error()).To(MatchError(cesium.ErrChannelNotFound))
			values, stamps := readOld(ctx, iter)
			Expect(values).To(BeEmpty())
			Expect(stamps).To(BeEmpty())
			Expect(iter.Close()).To(MatchError(cesium.ErrChannelNotFound))
		},
	)

	It("Should read no sample of an old part whose clock got other stamps between two "+
		"calls", func(ctx SpecContext) {
		iter := open(ctx)
		cutSlot(ctx, clock2, 0)
		other := slotFrame(rand.New(rand.NewPCG(2, 7724)), 0, 20, clock2)
		Expect(write(ctx, db.DB, slot(0), other, slotChannels(clock2)...)).To(Succeed())
		cutClock(ctx)
		Expect(iter.SeekFirst(ctx)).To(BeTrue())
		expectNone(ctx, iter)
	})

	DescribeTable(
		"Should fail a call when a Delete takes its key during the first load",
		func(
			ctx SpecContext,
			call func(context.Context, *cesium.Iterator) (bool, error),
		) {
			disk := fstestutil.Intercept(db.fs)
			db.fs = disk
			db.reopen(ctx)
			iter := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
				Channels: []cesium.ChannelKey{data1},
				Bounds:   telem.TimeRangeMax,
			}))
			// Part 1 names clock2, which the open did not know, so the load reads the
			// part and then loads the state again. The gate holds the read of the part
			// until the Delete is complete.
			gate := disk.Hold(nth(1, at(db.parts()[0], fstestutil.OpOpen)))
			ended := make(chan struct{})
			go func() {
				defer GinkgoRecover()
				defer close(ended)
				Expect(call(ctx, iter)).Error().
					To(MatchError(cesium.ErrChannelNotFound))
			}()
			Eventually(gate.Held).Should(BeClosed())
			deleteKeys(db.DB, data1)
			gate.Release()
			Eventually(ended).Should(BeClosed())
			Expect(iter.Error()).To(MatchError(cesium.ErrChannelNotFound))
			Expect(iter.Close()).To(MatchError(cesium.ErrChannelNotFound))
		},
		Entry("in a step", func(ctx context.Context, i *cesium.Iterator) (bool, error) {
			return i.Prev(ctx, cesium.AutoSpan), i.Error()
		}),
		Entry("in chunks", func(ctx context.Context, i *cesium.Iterator) (bool, error) {
			return i.PrevChunks(ctx, telem.TimeSpanMax, func(cesium.Frame) error {
				return nil
			})
		}),
		Entry("in a seek", func(ctx context.Context, i *cesium.Iterator) (bool, error) {
			return i.SeekFirst(ctx), i.Error()
		}),
	)
})

var _ = Describe("The parts that a read takes", func() {
	var db *partedDB
	chs := withIndex(clock1, data1, telem.Uint8T)
	BeforeEach(func(ctx SpecContext) { db = openPartedDB(ctx, true) })
	stamp := func(i int) telem.TimeStamp { return telem.TimeStamp(i+1) * telem.SecondTS }
	// frame returns n samples of clock1 from sample first on, a second apart, and the
	// samples of data1 there.
	frame := func(first, n int) cesium.Frame {
		stamps, values := make([]telem.TimeStamp, n), make([]uint8, n)
		for i := range n {
			stamps[i], values[i] = stamp(first+i), uint8(first+i)
		}
		return telem.MultiFrame(
			[]cesium.ChannelKey{clock1, data1},
			[]telem.Series{telem.NewSeries(stamps), telem.NewSeries(values)},
		)
	}
	// values returns the samples of data1 that iter reads in its bounds.
	values := func(ctx context.Context, iter *cesium.Iterator) []uint8 {
		GinkgoHelper()
		var out []uint8
		for iter.SeekFirst(ctx); iter.Next(ctx, cesium.AutoSpan); {
			for _, s := range iter.Value().Get(data1).Series {
				out = append(out, s.Unmarshal[uint8]()...)
			}
		}
		Expect(iter.Error()).To(Succeed())
		return out
	}
	samples := func(first, n int) []uint8 {
		return frame(first, n).Get(data1).Series[0].Unmarshal[uint8]()
	}

	It(
		"Should read disjoint bounds concurrently on the same key",
		func(ctx SpecContext) {
			for i := range 6 {
				start := 1000 * i
				Expect(write(ctx, db.DB, stamp(start), frame(start, 20), chs...)).
					To(Succeed())
				db.switchHead()
			}
			db.reopen(ctx)
			done := make(chan struct{}, 8)
			start := make(chan struct{})
			for i := range 8 {
				go func() {
					defer GinkgoRecover()
					defer func() { done <- struct{}{} }()
					<-start
					for j := range 12 {
						first := 4000 * ((i + j) % 2)
						iter := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
							Channels: []cesium.ChannelKey{data1},
							Bounds:   stamp(first).Range(stamp(first + 20)),
						}))
						got := values(ctx, iter)
						Expect(iter.Close()).To(Succeed())
						Expect(got).To(Equal(samples(first, 20)))
					}
				}()
			}
			close(start)
			for range 8 {
				Eventually(done).Should(Receive())
			}
		},
	)

	It("Should discard the part records of a dropped key before reusing its number",
		func(ctx SpecContext) {
			for _, first := range []int{0, 1000} {
				Expect(write(ctx, db.DB, stamp(first), frame(first, 20), chs...)).
					To(Succeed())
				db.switchHead()
			}
			db.reopen(ctx)
			read := func() []uint8 {
				GinkgoHelper()
				iter := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
					Channels: []cesium.ChannelKey{data1},
					Bounds:   stamp(0).Range(stamp(20)),
				}))
				got := values(ctx, iter)
				Expect(iter.Close()).To(Succeed())
				return got
			}
			Expect(read()).To(Equal(samples(0, 20)))
			deleteKeys(db.DB, data1)
			Eventually(func() (bool, error) {
				return db.fs.Exists(channelKeyToPath(data1))
			}).Should(BeFalse())
			// The delete ends after it syncs the removal of the directory.
			Eventually(db.Keys).ShouldNot(ContainElement(HaveField("Key", data1)))
			Expect(read()).To(BeEmpty())
			for _, first := range []int{2000, 3000} {
				Expect(write(ctx, db.DB, stamp(first), frame(first, 20), chs...)).
					To(Succeed())
				db.switchHead()
			}
			Expect(read()).To(BeEmpty())
		})

	It("Should stop at the neighbor that starts at the exclusive end of the bounds",
		func(ctx SpecContext) {
			for i := range 5 {
				first := 1000 * i
				Expect(write(ctx, db.DB, stamp(first), frame(first, 20), chs...)).
					To(Succeed())
				db.switchHead()
			}
			db.reopen(ctx)
			Expect(db.fs.Remove(db.parts()[2])).To(Succeed())
			iter := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
				Channels: []cesium.ChannelKey{data1},
				Bounds:   stamp(0).Range(stamp(1000)),
			}))
			Expect(values(ctx, iter)).To(Equal(samples(0, 20)))
			Expect(iter.SeekLast(ctx)).To(BeTrue())
			iter.SetBounds(stamp(0).Range(stamp(2020)))
			Expect(iter.SeekFirst(ctx)).To(BeFalse())
			Expect(iter.Close()).To(MatchError(place.ErrCorrupt))
		})

	It("Should widen the bounds over a new head after an empty read", func(
		ctx SpecContext,
	) {
		for i := range 4 {
			first := 1000 * i
			Expect(write(ctx, db.DB, stamp(first), frame(first, 20), chs...)).
				To(Succeed())
			db.switchHead()
		}
		db.reopen(ctx)
		iter := MustOpen(db.OpenIterator(cesium.IteratorConfig{
			Channels: []cesium.ChannelKey{data1},
			Bounds:   stamp(0).Range(stamp(1000)),
		}))
		Expect(values(ctx, iter)).To(Equal(samples(0, 20)))
		for _, tr := range []telem.TimeRange{
			{},
			stamp(0).Range(telem.TimeStampMin),
		} {
			iter.SetBounds(tr)
			Expect(values(ctx, iter)).To(BeEmpty())
		}
		Expect(write(ctx, db.DB, stamp(4000), frame(4000, 20), chs...)).To(Succeed())
		db.switchHead()
		iter.SetBounds(stamp(3000).Range(stamp(4020)))
		Expect(
			values(ctx, iter),
		).To(Equal(slices.Concat(samples(3000, 20), samples(4000, 20))))
	})

	It("Should read no file of a part that the bounds do not reach",
		func(ctx SpecContext) {
			for i := range 6 {
				first := 1000 * i
				Expect(write(ctx, db.DB, stamp(first), frame(first, 20), chs...)).
					To(Succeed())
				db.switchHead()
			}
			db.reopen(ctx)
			Expect(db.fs.Remove(db.parts()[0])).To(Succeed())
			Expect(db.Read(ctx, telem.TimeRangeMax, data1)).
				Error().To(MatchError(place.ErrCorrupt))
			iter := MustOpen(db.OpenIterator(cesium.IteratorConfig{
				Channels: []cesium.ChannelKey{data1},
				Bounds:   stamp(3000).Range(stamp(3020)),
			}))
			Expect(values(ctx, iter)).To(Equal(samples(3000, 20)))
		})

	// writeSplit writes a range of 400 samples of data1 that four segments of clock1
	// time, each in its own part, and then 20 samples of both at 2000 and at 3000.
	writeSplit := func(ctx context.Context) {
		GinkgoHelper()
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: []cesium.ChannelKey{clock1},
			Types:    testutil.Types(chs...),
			Clock:    clock1,
			Start:    stamp(0),
		}))
		for i := range 4 {
			fr := frame(100*i, 100).KeepKeys(set.New(clock1))
			MustSucceed2(w.Write(ctx, fr, nil))
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Sync(ctx)).To(Succeed())
			db.switchHead()
		}
		Expect(w.Close(ctx)).To(Succeed())
		fr := frame(0, 400).KeepKeys(set.New(data1))
		Expect(write(ctx, db.DB, stamp(0), fr, chs...)).To(Succeed())
		for _, first := range []int{2000, 3000} {
			Expect(write(ctx, db.DB, stamp(first), frame(first, 20), chs...)).
				To(Succeed())
			db.switchHead()
		}
		db.reopen(ctx)
	}

	DescribeTable(
		"Should read ten samples of a range that four parts of its clock time",
		func(ctx SpecContext, first int) {
			writeSplit(ctx)
			iter := MustOpen(db.OpenIterator(cesium.IteratorConfig{
				Channels: []cesium.ChannelKey{data1},
				Bounds:   stamp(first).Range(stamp(first + 10)),
			}))
			Expect(values(ctx, iter)).To(Equal(samples(first, 10)))
		},
		Entry("at its start", 0),
		Entry("in its middle", 150),
		Entry("at its end", 390),
	)

	It("Should read a range that the bounds cut when its key drops during a call, and "+
		"fail the next call", func(ctx SpecContext) {
		writeSplit(ctx)
		iter := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
			Channels: []cesium.ChannelKey{data1},
			Bounds:   stamp(350).Range(stamp(360)),
		}))
		Expect(iter.SeekFirst(ctx)).To(BeTrue())
		var (
			out     []uint8
			dropped bool
		)
		Expect(iter.NextChunks(ctx, cesium.AutoSpan, func(fr cesium.Frame) error {
			for _, s := range fr.Get(data1).Series {
				out = append(out, s.Unmarshal[uint8]()...)
			}
			if !dropped {
				dropped = true
				deleteKeys(db.DB, data1)
			}
			return nil
		})).To(BeTrue())
		Expect(out).To(Equal(samples(350, 10)))
		Expect(iter.SeekFirst(ctx)).To(BeFalse())
		Expect(iter.Close()).To(MatchError(cesium.ErrChannelNotFound))
	})
})

// The samples of data1 and data2 in slots 0 and 1 are in old parts on clock2, and those
// in the later slots on clock1.
var _ = Describe("Reads of two keys over parts on an old clock", func() {
	DescribeTable(
		"Should give a key the stamps of the old clock at the next call after a delete "+
			"cut the clock and another key on it drops",
		func(ctx SpecContext, cut int, rewritten, apart bool) {
			db := openPartedDB(ctx, true)
			// The other key has the old clock too, or never had it when apart is set.
			r := rand.New(rand.NewPCG(3, 7724))
			writeSlot := func(i int, clock cesium.ChannelKey) cesium.Frame {
				GinkgoHelper()
				keys := []cesium.ChannelKey{data1, data2}
				if apart && clock == clock2 {
					fr := slotFrame(r, i, 20, clock1, data1)
					chs := slotChannels(clock1, data1)
					Expect(write(ctx, db.DB, slot(i), fr, chs...)).
						To(Succeed())
					keys = keys[1:]
				}
				fr := slotFrame(r, i, 20, clock, keys...)
				Expect(write(ctx, db.DB, slot(i), fr, slotChannels(clock, keys...)...)).
					To(Succeed())
				db.switchHead()
				return fr
			}
			old := writeSlot(0, clock2)
			writeSlot(1, clock2)
			// The writes after the reopen time both keys on clock1.
			db.reopen(ctx)
			for i := 2; i < 6; i++ {
				writeSlot(i, clock1)
			}
			db.reopen(ctx)

			iter := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
				Channels: []cesium.ChannelKey{data2},
				Timed:    []cesium.ChannelKey{data2},
				Bounds:   slot(3).Range(slot(4)),
			}))
			Expect(iter.SeekFirst(ctx)).To(BeTrue())
			Expect(iter.Next(ctx, cesium.AutoSpan)).To(BeTrue())
			Expect(db.DeleteTimeRange(
				ctx,
				[]cesium.ChannelKey{clock2, data1, data2},
				nil,
				slot(cut).Range(slot(cut+1)),
			)).To(Succeed())
			if rewritten {
				other := slotFrame(r, cut, 20, clock2)
				Expect(write(ctx, db.DB, slot(cut), other, slotChannels(clock2)...)).
					To(Succeed())
			}
			deleteKeys(db.DB, data1)
			Expect(iter.SeekFirst(ctx)).To(BeTrue())
			iter.SetBounds(slot(0).Range(slot(1)))
			iter.SeekFirst(ctx)
			var (
				values []int64
				stamps []telem.TimeStamp
			)
			for iter.Next(ctx, cesium.AutoSpan) {
				for _, s := range iter.Value().Get(data2).Series {
					values = append(values, s.Unmarshal[int64]()...)
				}
				for _, s := range iter.Value().Get(clock2).Series {
					stamps = append(stamps, s.Unmarshal[telem.TimeStamp]()...)
				}
			}
			Expect(iter.Error()).To(Succeed())
			Expect(iter.Close()).To(Succeed())
			if cut == 0 {
				Expect(values).To(BeEmpty())
				Expect(stamps).To(BeEmpty())
				return
			}
			Expect(values).To(Equal(old.Get(data2).Series[0].Unmarshal[int64]()))
			Expect(stamps).
				To(Equal(old.Get(clock2).Series[0].Unmarshal[telem.TimeStamp]()))
		},
		Entry("in another old range", 1, false, false),
		Entry("in another old range that got other stamps", 1, true, false),
		Entry("in the range itself", 0, false, false),
		Entry("in the range itself, which got other stamps", 0, true, false),
		Entry("in another old range, and it never had that clock", 1, false, true),
		Entry(
			"in another old range that got other stamps, and it never had that clock",
			1,
			true,
			true,
		),
	)
})

var _ = Describe("A frozen key over parts", func() {
	It("Should hold only the windows that it reads", func(ctx SpecContext) {
		if raceEnabled {
			Skip("the race detector adds allocations of its own")
		}
		// One sample fills a file, so each sample of the history is a segment.
		const history = 5000
		db := openSizedPartedDB(ctx, true, 8*telem.Byte)
		chs := slotChannels(clock1, data1)
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: []cesium.ChannelKey{clock1, data1},
			Types:    testutil.Types(chs...),
			Clock:    clock1,
			Start:    slot(0),
		}))
		// A write after a full file starts a segment in a new file.
		old := make([]int64, history)
		for j := range history {
			old[j] = int64(j)
			fr := telem.UnaryFrame(clock1, telem.NewSeriesV(slot(0)+telem.TimeStamp(j)))
			fr = fr.Append(data1, telem.NewSeriesV(old[j]))
			MustSucceed2(w.Write(ctx, fr, nil))
			MustSucceed2(w.Commit(ctx, nil))
			select {
			case <-w.SyncDue():
				Expect(w.Sync(ctx)).To(Succeed())
			default:
			}
		}
		Expect(w.Close(ctx)).To(Succeed())
		db.catchUp()
		db.switchHead()
		r := rand.New(rand.NewPCG(4, 964))
		for i := 1; i < 3; i++ {
			fr := slotFrame(r, i, 4, clock1, data1)
			Expect(write(ctx, db.DB, slot(i), fr, chs...)).To(Succeed())
			db.switchHead()
		}
		db.reopen(ctx)
		iter := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
			Channels: []cesium.ChannelKey{data1},
			Bounds:   slot(2).Range(slot(3)),
		}))
		DeferCleanup(func() { Expect(iter.Close()).To(Succeed()) })
		Expect(iter.SeekFirst(ctx)).To(BeTrue())
		Expect(iter.Next(ctx, cesium.AutoSpan)).To(BeTrue())
		Expect(db.DeleteTimeRange(
			ctx,
			[]cesium.ChannelKey{clock1, data1},
			nil,
			slot(1).Range(slot(2)),
		)).To(Succeed())
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		Expect(iter.SeekFirst(ctx)).To(BeTrue())
		Expect(iter.Next(ctx, cesium.AutoSpan)).To(BeTrue())
		runtime.ReadMemStats(&after)
		// The records of both keys would take about 104 bytes each in memory.
		Expect(
			after.TotalAlloc - before.TotalAlloc,
		).To(BeNumerically("<", 2*history*104))
		iter.SetBounds(slot(0).Range(slot(1)))
		Expect(iter.SeekFirst(ctx)).To(BeTrue())
		var values []int64
		for iter.Next(ctx, cesium.AutoSpan) {
			for _, s := range iter.Value().Get(data1).Series {
				values = append(values, s.Unmarshal[int64]()...)
			}
		}
		Expect(iter.Error()).To(Succeed())
		Expect(values).To(Equal(old))
	})
})
