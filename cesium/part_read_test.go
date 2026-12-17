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
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/place"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/io/fs/testutil"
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
	// partFile is the first part, and sealed the time range of the samples of the
	// sealed segment that it holds.
	const partFile = "0000000000000001.part"
	sealed := telem.TimeRange{Start: telem.SecondTS, End: 2 * telem.SecondTS}
	BeforeEach(func(ctx SpecContext) {
		mem = fs.NewMem()
		clock := timetestutil.NewClock(time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC))
		db = MustSucceed(cesium.Open(
			ctx,
			"",
			cesium.WithFS(mem),
			cesium.WithPointerLog(),
			cesium.WithClock(clock),
			cesium.WithLogFileSize(minLogFileSize),
			cesium.WithPartSize(telem.Byte),
		))
		stop := StartRun(db.Run)
		DeferCleanup(func(ctx SpecContext) {
			stop()
			Expect(db.Close(ctx)).To(Succeed())
		})
		Expect(db.CreateChannel(ctx, cesium.Channel{
			Key:      1,
			IsIndex:  true,
			DataType: telem.TimestampT,
		})).To(Succeed())
		Expect(write(ctx, db, telem.SecondTS, telem.UnaryFrame(
			cesium.ChannelKey(1),
			telem.NewSeries([]telem.TimeStamp{telem.SecondTS}),
		))).To(Succeed())
		switchTwice(clock, mem)
		Expect(mem.Exists(partFile)).To(BeTrue())
	})

	It("Should read the samples of a sealed segment whose record a part holds",
		func(ctx SpecContext) {
			f := MustSucceed(mem.Open(partFile, os.O_RDONLY))
			b := make([]byte, MustSucceed(f.Stat()).Size())
			MustSucceed(f.ReadAt(b, 0))
			Expect(f.Close()).To(Succeed())
			Expect(mem.Remove(partFile)).To(Succeed())
			// The read fails while the part is gone once the state tags the segment.
			Eventually(func() error {
				_, err := db.Read(ctx, sealed, 1)
				return err
			}).Should(MatchError(os.ErrNotExist))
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
		Expect(MustBeOk(errors.AsType[cesium.ChannelError](err)).Key).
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
			createWithIndex(ctx, db, 2, 3, telem.Int64T)
			Expect(write(ctx, db, sealed.Start, telem.MultiFrame(
				[]cesium.ChannelKey{2, 3},
				[]telem.Series{
					telem.NewSeriesV(sealed.Start),
					telem.NewSeriesV(int64(7)),
				},
			))).To(Succeed())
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

	It("Should discard the prefix before a failed part on a reverse read", func(
		ctx SpecContext,
	) {
		last := 3 * telem.SecondTS
		Expect(write(ctx, db, last, telem.UnaryFrame(
			cesium.ChannelKey(1), telem.NewSeriesV(last),
		))).To(Succeed())
		failPart(ctx)
		iter := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
			Bounds: telem.TimeRangeMax, Channels: []cesium.ChannelKey{1},
		}))
		DeferCleanup(func() { checkFailure(iter.Close()) })
		Expect(iter.SeekLast(ctx)).To(BeTrue())
		Expect(iter.Prev(ctx, cesium.AutoSpan)).To(BeFalse())
		Expect(iter.Valid()).To(BeFalse())
		Expect(iter.Value().Count()).To(BeZero())
		checkFailure(iter.Error())
	})

	It("Should skip a damaged part on an empty read at its first stamp", func(
		ctx SpecContext,
	) {
		failPart(ctx)
		empty := sealed.Start.Range(sealed.Start)
		Expect(MustSucceed(db.Read(ctx, empty, 1)).Count()).To(BeZero())
	})

	DescribeTable("Should widen an empty seek at the first stamp of a damaged part",
		func(ctx SpecContext, repaired bool) {
			failPart(ctx)
			iter := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
				Bounds:   sealed.Start.Range(sealed.Start),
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
		Entry("while the part is still damaged", false),
		Entry("after a repair", true),
	)

	It("Should fail a read once its part fails its checks", func(ctx SpecContext) {
		failPart(ctx)
		before := telem.TimeRange{End: sealed.Start}
		Expect(MustSucceed(db.Read(ctx, before, 1)).Count()).To(BeZero())
		iter := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
			Bounds:   before,
			Channels: []cesium.ChannelKey{1},
		}))
		Expect(iter.SeekFirst(ctx)).To(BeFalse())
		Expect(iter.Error()).To(Succeed())
		iter.SetBounds(sealed)
		Expect(iter.SeekFirst(ctx)).To(BeFalse())
		Expect(iter.Close()).To(MatchError(place.ErrCorrupt))
	})
})

var _ = Describe("Clock parts", func() {
	It("Should report the failure of the next clock part when splitting a chunk",
		func(ctx SpecContext) {
			mem := fs.NewMem()
			clock := timetestutil.NewClock(time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC))
			db := MustSucceed(cesium.Open(
				ctx, "", cesium.WithFS(mem), cesium.WithPointerLog(),
				cesium.WithClock(clock), cesium.WithPartSize(telem.Byte),
				cesium.WithLogFileSize(minLogFileSize),
			))
			stop := StartRun(db.Run)
			DeferCleanup(func(ctx SpecContext) {
				stop()
				Expect(db.Close(ctx)).To(Succeed())
			})
			createWithIndex(ctx, db, 1, 2, telem.Int64T)
			switchTo := func(head string) {
				GinkgoHelper()
				clock.Advance(25 * time.Hour)
				Eventually(
					func() (bool, error) { return mem.Exists(head) },
				).Should(BeTrue())
			}
			for n, head := range []string{"0000000000000002.head", "0000000000000003.head"} {
				first := int64(4*n + 1)
				stamps := telem.NewSeriesSecondsTSV(
					telem.TimeStamp(first), telem.TimeStamp(first+1),
					telem.TimeStamp(first+2), telem.TimeStamp(first+3),
				)
				data := telem.NewSeriesV(first, first+1, first+2, first+3)
				Expect(
					write(
						ctx,
						db,
						telem.TimeStamp(first)*telem.SecondTS,
						telem.MultiFrame(
							[]cesium.ChannelKey{1, 2}, []telem.Series{stamps, data},
						),
					),
				).To(Succeed())
				switchTo(head)
			}
			switchTo("0000000000000004.head")
			const part = "0000000000000002.part"
			Expect(mem.Rename(part, "held")).To(Succeed())
			Eventually(func() error {
				_, err := db.Read(ctx, (8 * telem.SecondTS).SpanRange(telem.Second), 1)
				return err
			}).Should(MatchError(os.ErrNotExist))
			iter := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
				Bounds:        telem.TimeRangeMax,
				Channels:      []cesium.ChannelKey{2},
				AutoChunkSize: 2,
			}))
			DeferCleanup(iter.Close)
			Expect(iter.SeekFirst(ctx)).To(BeTrue())
			Expect(iter.Next(ctx, cesium.AutoSpan)).To(BeFalse())
			Expect(iter.Error()).To(MatchError(os.ErrNotExist))
			Expect(iter.Valid()).To(BeFalse())
			Expect(mem.Rename("held", part)).To(Succeed())
			Expect(iter.SeekFirst(ctx)).To(BeTrue())
			Expect(iter.Next(ctx, cesium.AutoSpan)).To(BeTrue())
			Expect(
				iter.Value().Get(2).Series,
			).To(ConsistOf(MatchSeriesDataV[int64](1, 2)))
			Expect(iter.Error()).To(Succeed())
		})
})

// gateFS holds the first open of a file with the armed suffix until release.
type gateFS struct {
	fs.FS
	mu      sync.Mutex
	suffix  string
	waiting chan struct{}
	release chan struct{}
}

func (f *gateFS) Sub(name string) (fs.FS, error) {
	if name != "" {
		return f.FS.Sub(name)
	}
	return f, nil
}

func (f *gateFS) Open(name string, flag int) (fs.File, error) {
	f.mu.Lock()
	held := f.suffix != "" && strings.HasSuffix(name, f.suffix)
	waiting, release := f.waiting, f.release
	if held {
		f.suffix = ""
	}
	f.mu.Unlock()
	if held {
		close(waiting)
		<-release
	}
	return f.FS.Open(name, flag)
}

func (f *gateFS) arm(suffix string) func() {
	f.mu.Lock()
	defer f.mu.Unlock()
	release := make(chan struct{})
	f.suffix, f.waiting, f.release = suffix, make(chan struct{}), release
	resume := sync.OnceFunc(func() { close(release) })
	DeferCleanup(resume)
	return resume
}

var _ = Describe("Part tags at shutdown", func() {
	It("Should finish a head after the state closes without reporting a fault",
		func(ctx SpecContext) {
			mem := newOpenFS(fs.NewMem())
			gate := &gateFS{FS: mem}
			clock := timetestutil.NewClock(time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC))
			faults := make(chan error, 4)
			db := DeferCloseContext(openDBOnFS(ctx, gate,
				cesium.WithPointerLog(),
				cesium.WithClock(clock),
				cesium.WithErrorHandler(func(err error) { faults <- err }),
			))
			runCtx, cancel := context.WithCancel(ctx)
			defer cancel()
			stop := GoRun(runCtx, db.Run)
			DeferCleanup(func() { Expect(stop()).To(Succeed()) })
			createWithIndex(ctx, db, 1, 2, telem.Int64T)
			Expect(write(ctx, db, telem.SecondTS, telem.UnaryFrame(
				cesium.ChannelKey(1),
				telem.NewSeriesV(telem.SecondTS),
			))).To(Succeed())
			release := gate.arm(".head")
			clock.Advance(25 * time.Hour)
			Eventually(gate.waiting).Should(BeClosed())
			const live = "0000000000000002.log"
			Expect(mem.openUnder(live)).To(Equal(live))
			cancel()
			Eventually(mem.openUnder).WithArguments(live).Should(BeEmpty())
			release()
			Expect(stop()).To(Succeed())
			Expect(faults).ToNot(Receive())
		})
})

var _ = Describe("Part keep", func() {
	It("Should read a part that a rewrite and a switch drop while a load that holds "+
		"its tags reads it, and remove the part once the read closes",
		func(ctx SpecContext) {
			gate := &gateFS{FS: fs.NewMem()}
			clock := timetestutil.NewClock(time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC))
			db := MustSucceed(cesium.Open(
				ctx,
				"",
				cesium.WithFS(gate),
				cesium.WithPointerLog(),
				cesium.WithClock(clock),
				cesium.WithLogFileSize(minLogFileSize),
				cesium.WithPartSize(telem.Byte),
			))
			stop := StartRun(db.Run)
			DeferCleanup(func(ctx SpecContext) {
				stop()
				Expect(db.Close(ctx)).To(Succeed())
			})
			createWithIndex(ctx, db, 1, 2, telem.Int64T)
			stamps := []telem.TimeStamp{telem.SecondTS, 2 * telem.SecondTS}
			Expect(write(ctx, db, telem.SecondTS, telem.MultiFrame(
				[]cesium.ChannelKey{1, 2},
				[]telem.Series{telem.NewSeries(stamps), telem.NewSeriesV[int64](1, 2)},
			))).To(Succeed())
			// Part 1 holds the records of both keys.
			switchTwice(clock, gate)
			const part = "0000000000000001.part"
			Expect(gate.Exists(part)).To(BeTrue())
			// The state tags the segments on a step after the head, so wait until a
			// read needs part 1. The failed open leaves nothing in the part cache.
			Expect(gate.Rename(part, "held")).To(Succeed())
			Eventually(func() error {
				_, err := db.Read(ctx, telem.TimeRangeMax, 1)
				return err
			}).Should(MatchError(os.ErrNotExist))
			Expect(gate.Rename("held", part)).To(Succeed())
			iter := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
				Bounds:   telem.TimeRangeMax,
				Channels: []cesium.ChannelKey{1},
			}))
			release := gate.arm(".part")
			sought := make(chan bool, 1)
			go func() { sought <- iter.SeekFirst(ctx) }()
			Eventually(gate.waiting).Should(BeClosed())
			// The delete leaves part 1 half dead, so switch 4 writes its live record to
			// part 2, and switch 5 leaves part 1 out of both live heads. A log switches
			// only when it holds an entry, so a write to key 3 fills log 4.
			Expect(db.DeleteTimeRange(
				ctx,
				[]cesium.ChannelKey{2},
				telem.TimeRangeMax,
			)).To(Succeed())
			clock.Advance(25 * time.Hour)
			Eventually(func() (bool, error) {
				return gate.Exists("0000000000000004.head")
			}).Should(BeTrue())
			Expect(db.CreateChannel(ctx, cesium.Channel{
				Key:      3,
				IsIndex:  true,
				DataType: telem.TimestampT,
			})).To(Succeed())
			Expect(write(ctx, db, 3*telem.SecondTS, telem.UnaryFrame(
				cesium.ChannelKey(3),
				telem.NewSeries([]telem.TimeStamp{3 * telem.SecondTS}),
			))).To(Succeed())
			clock.Advance(25 * time.Hour)
			Eventually(func() (bool, error) {
				return gate.Exists("0000000000000005.head")
			}).Should(BeTrue())
			Expect(gate.Exists("0000000000000002.part")).To(BeTrue())
			Expect(gate.Exists(part)).To(BeTrue())
			release()
			Eventually(sought).Should(Receive(BeTrue()))
			// Next can release the last load of part 1 when it picks up part 2.
			Expect(gate.Exists(part)).To(BeTrue())
			var got []telem.Series
			for iter.Next(ctx, cesium.AutoSpan) {
				got = append(got, iter.Value().Get(1).Series...)
			}
			Expect(iter.Error()).To(Succeed())
			Expect(got).To(ConsistOf(MatchSeriesDataV(stamps...)))
			Expect(iter.Close()).To(Succeed())
			Eventually(func() (bool, error) { return gate.Exists(part) }).
				Should(BeFalse())
		})

	It("Should keep a part while the older head names it, and remove it once a switch "+
		"leaves it out of both live heads and no read holds it", func(ctx SpecContext) {
		mem := fs.NewMem()
		clock := timetestutil.NewClock(time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC))
		db := MustSucceed(cesium.Open(
			ctx,
			"",
			cesium.WithFS(mem),
			cesium.WithPointerLog(),
			cesium.WithClock(clock),
			cesium.WithLogFileSize(minLogFileSize),
			cesium.WithPartSize(telem.Byte),
		))
		stop := StartRun(db.Run)
		DeferCleanup(func(ctx SpecContext) {
			stop()
			Expect(db.Close(ctx)).To(Succeed())
		})
		createWithIndex(ctx, db, 1, 2, telem.Int64T)
		stamps := []telem.TimeStamp{telem.SecondTS, 2 * telem.SecondTS}
		Expect(write(ctx, db, telem.SecondTS, telem.MultiFrame(
			[]cesium.ChannelKey{1, 2},
			[]telem.Series{telem.NewSeries(stamps), telem.NewSeriesV[int64](1, 2)},
		))).To(Succeed())
		// Part 1 holds the records of both keys.
		switchTwice(clock, mem)
		const part = "0000000000000001.part"
		Expect(mem.Exists(part)).To(BeTrue())
		iter := MustOpen(db.OpenIterator(cesium.IteratorConfig{
			Bounds:   telem.TimeRangeMax,
			Channels: []cesium.ChannelKey{1},
		}))
		Expect(iter.SeekFirst(ctx)).To(BeTrue())
		// The delete leaves part 1 half dead, so switch 4 writes its live record to
		// part 2, and switch 5 leaves part 1 out of both live heads. A log switches
		// only when it holds an entry, so a write to key 3 fills log 4.
		Expect(db.DeleteTimeRange(
			ctx,
			[]cesium.ChannelKey{2},
			telem.TimeRangeMax,
		)).To(Succeed())
		clock.Advance(25 * time.Hour)
		Eventually(func() (bool, error) {
			return mem.Exists("0000000000000004.head")
		}).Should(BeTrue())
		Expect(mem.Exists("0000000000000002.part")).To(BeTrue())
		Expect(mem.Exists(part)).To(BeTrue())
		Expect(db.CreateChannel(ctx, cesium.Channel{
			Key:      3,
			IsIndex:  true,
			DataType: telem.TimestampT,
		})).To(Succeed())
		Expect(write(ctx, db, 3*telem.SecondTS, telem.UnaryFrame(
			cesium.ChannelKey(3),
			telem.NewSeries([]telem.TimeStamp{3 * telem.SecondTS}),
		))).To(Succeed())
		clock.Advance(25 * time.Hour)
		Eventually(func() (bool, error) {
			return mem.Exists("0000000000000005.head")
		}).Should(BeTrue())
		Consistently(func() (bool, error) { return mem.Exists(part) }).Should(BeTrue())
		Expect(iter.Close()).To(Succeed())
		Eventually(func() (bool, error) { return mem.Exists(part) }).Should(BeFalse())
		frame := MustSucceed(db.Read(ctx, telem.TimeRangeMax, 1))
		Expect(frame.Get(1).Series).To(ConsistOf(MatchSeriesDataV(stamps...)))
	})
})

var _ = Describe("Frozen part keep", func() {
	// partFile holds the records of keys 1 and 2 until switch 5 drops it.
	const partFile = "0000000000000001.part"
	stamps := []telem.TimeStamp{telem.SecondTS, 2 * telem.SecondTS}
	var (
		mem    fs.FS
		db     *cesium.DB
		stop   func()
		iter   *cesium.Iterator
		faults chan error
		// removed is false to fail the next removal of partFile.
		removed *atomic.Bool
	)
	BeforeEach(func(ctx SpecContext) {
		mem, faults, removed = fs.NewMem(), make(chan error, 4), &atomic.Bool{}
		removed.Store(true)
		clock := timetestutil.NewClock(time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC))
		db = MustSucceed(cesium.Open(
			ctx,
			"",
			cesium.WithFS(failRemoveOnceFS{
				FS: mem, name: partFile, err: ErrFault, failed: removed,
			}),
			cesium.WithPointerLog(),
			cesium.WithClock(clock),
			cesium.WithLogFileSize(minLogFileSize),
			cesium.WithPartSize(telem.Byte),
			cesium.WithErrorHandler(func(err error) { faults <- err }),
		))
		stop = StartRun(db.Run)
		DeferCleanup(func(ctx SpecContext) {
			stop()
			Expect(db.Close(ctx)).To(Succeed())
		})
		writeAt := func(key cesium.ChannelKey, stamps ...telem.TimeStamp) {
			GinkgoHelper()
			Expect(write(ctx, db, stamps[0], telem.UnaryFrame(
				key,
				telem.NewSeries(stamps),
			))).To(Succeed())
		}
		switchTo := func(head string) {
			GinkgoHelper()
			clock.Advance(25 * time.Hour)
			Eventually(func() (bool, error) { return mem.Exists(head) }).
				Should(BeTrue())
		}
		for _, key := range []cesium.ChannelKey{1, 2} {
			Expect(db.CreateChannel(ctx, cesium.Channel{
				Key:      key,
				IsIndex:  true,
				DataType: telem.TimestampT,
			})).To(Succeed())
			writeAt(key, stamps...)
		}
		switchTwice(clock, mem)
		// The state tags the segments on a step after the head, so wait until a read
		// needs part 1. The failed open leaves nothing in the part cache.
		Expect(mem.Rename(partFile, "held")).To(Succeed())
		Eventually(func() error {
			_, err := db.Read(ctx, telem.TimeRangeMax, 2)
			return err
		}).Should(MatchError(os.ErrNotExist))
		Expect(mem.Rename("held", partFile)).To(Succeed())
		// The last segment of key 2 is in no part, so a seek to it reads no part.
		writeAt(2, 10*telem.SecondTS)
		iter = MustSucceed(db.OpenIterator(cesium.IteratorConfig{
			Bounds:   telem.TimeRangeMax,
			Channels: []cesium.ChannelKey{2},
		}))
		Expect(iter.SeekLast(ctx)).To(BeTrue())
		// The next step after the delete freezes key 2. The delete leaves part 1 half
		// dead, so switch 4 writes the record of key 1 to part 2, and switch 5 drops
		// part 1. A log switches only when it holds an entry, so writes to key 1 fill
		// logs 4 and 5. The step of switch 6 comes after the drop of switch 5.
		deleteKeys(db, 2)
		Expect(iter.SeekLast(ctx)).To(BeTrue())
		switchTo("0000000000000004.head")
		writeAt(1, 5*telem.SecondTS)
		switchTo("0000000000000005.head")
		writeAt(1, 6*telem.SecondTS)
		switchTo("0000000000000006.head")
	})

	It("Should read the parts of a frozen key after two switches drop them, and "+
		"remove the parts once the read closes", func(ctx SpecContext) {
		Expect(mem.Exists(partFile)).To(BeTrue())
		Expect(iter.SeekFirst(ctx)).To(BeTrue())
		var got []telem.Series
		for iter.Next(ctx, cesium.AutoSpan) {
			got = append(got, iter.Value().Get(2).Series...)
		}
		Expect(iter.Error()).To(Succeed())
		Expect(got).To(ConsistOf(
			MatchSeriesDataV(stamps...),
			MatchSeriesDataV(10*telem.SecondTS),
		))
		Expect(iter.Close()).To(Succeed())
		Eventually(func() (bool, error) { return mem.Exists(partFile) }).
			Should(BeFalse())
		Expect(faults).ToNot(Receive())
	})

	It("Should read a key without the parts that a switch dropped before the read",
		func(ctx SpecContext) {
			Expect(mem.Rename(partFile, "held")).To(Succeed())
			fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, 1))
			Expect(fr.Get(1).Series).To(ConsistOf(
				MatchSeriesDataV(stamps...),
				MatchSeriesDataV(5*telem.SecondTS),
				MatchSeriesDataV(6*telem.SecondTS),
			))
			Expect(mem.Rename("held", partFile)).To(Succeed())
			Expect(iter.Close()).To(Succeed())
		})

	It("Should report a part that it fails to remove, and remove it at the next Open",
		func(ctx SpecContext) {
			removed.Store(false)
			Expect(iter.Close()).To(Succeed())
			Eventually(faults).Should(Receive(SatisfyAll(
				MatchError(ErrFault),
				MatchError(ContainSubstring(
					"failed to remove a part that a switch dropped",
				)),
				beMarked(cesium.ErrCleanFailed),
			)))
			Expect(mem.Exists(partFile)).To(BeTrue())
			stop()
			Expect(db.Close(ctx)).To(Succeed())
			again := DeferCloseContext(openDBOnFS(ctx, mem, cesium.WithPointerLog()))
			StartRun(again.Run)
			Eventually(func() (bool, error) { return mem.Exists(partFile) }).
				Should(BeFalse())
			fr := MustSucceed(again.Read(ctx, telem.TimeRangeMax, 1))
			Expect(fr.Get(1).Series).To(ConsistOf(
				MatchSeriesDataV(stamps...),
				MatchSeriesDataV(5*telem.SecondTS),
				MatchSeriesDataV(6*telem.SecondTS),
			))
		})
})
