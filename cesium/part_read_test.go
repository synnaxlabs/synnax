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
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/index"
	"github.com/synnaxlabs/cesium/internal/place"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Part reads", func() {
	var (
		mem fs.FS
		db  *cesium.DB
	)
	// sealed is the time range of the samples of the sealed segment that the part
	// holds.
	sealed := telem.TimeRange{Start: telem.SecondTS, End: 2 * telem.SecondTS}
	BeforeEach(func(ctx SpecContext) {
		mem = fs.NewMem()
		clock := timetestutil.NewClock(time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC))
		db = MustSucceed(cesium.Open(
			ctx,
			"",
			cesium.WithFS(mem), heldIdentity(mem),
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

	It("Should reject a reverse seek before a failed part can give a prefix", func(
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
		Expect(iter.SeekLast(ctx)).To(BeFalse())
		checkFailure(iter.Error())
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
	It("Should reject a missing second part before starting a chunk",
		func(ctx SpecContext) {
			mem := fs.NewMem()
			clock := timetestutil.NewClock(time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC))
			db := MustSucceed(cesium.Open(
				ctx, "", cesium.WithFS(mem), heldIdentity(mem), cesium.WithPointerLog(),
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
			heads := []string{"0000000000000002.head", "0000000000000003.head"}
			for n, head := range heads {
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
			}).Should(MatchError(place.ErrCorrupt))
			iter := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
				Bounds:        telem.TimeRangeMax,
				Channels:      []cesium.ChannelKey{2},
				AutoChunkSize: 2,
			}))
			DeferCleanup(iter.Close)
			Expect(iter.SeekFirst(ctx)).To(BeFalse())
			Expect(iter.Error()).To(MatchError(place.ErrCorrupt))
			Expect(iter.Next(ctx, cesium.AutoSpan)).To(BeFalse())
			Expect(iter.Error()).To(MatchError(place.ErrCorrupt))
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

var _ = Describe("Part reopen", func() {
	It("Should call the clear handler at the first head that commits after an open "+
		"whose head names a part, and not at the open", func(ctx SpecContext) {
		mem := fs.NewMem()
		clock := timetestutil.NewClock(time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC))
		cleared := make(chan error, 10)
		open := func() (*cesium.DB, func()) {
			GinkgoHelper()
			db := MustSucceed(cesium.Open(
				ctx,
				"",
				cesium.WithFS(mem), heldIdentity(mem),
				cesium.WithPointerLog(),
				cesium.WithClock(clock),
				cesium.WithLogFileSize(minLogFileSize),
				cesium.WithPartSize(telem.Byte),
				cesium.WithClearHandler(func(marker error) { cleared <- marker }),
			))
			return db, StartRun(db.Run)
		}
		db, stop := open()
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
		Expect(mem.Exists("0000000000000001.part")).To(BeTrue())
		Eventually(cleared).Should(Receive(beMarked(cesium.ErrCheckpointFailed)))
		stop()
		Expect(db.Close(ctx)).To(Succeed())
		Expect(cleared).ToNot(Receive())
		db, stop = open()
		DeferCleanup(func(ctx SpecContext) {
			stop()
			Expect(db.Close(ctx)).To(Succeed())
		})
		Expect(cleared).ToNot(Receive())
		Expect(write(ctx, db, 2*telem.SecondTS, telem.UnaryFrame(
			cesium.ChannelKey(1),
			telem.NewSeries([]telem.TimeStamp{2 * telem.SecondTS}),
		))).To(Succeed())
		Eventually(func() chan error {
			clock.Advance(25 * time.Hour)
			return cleared
		}).Should(Receive(beMarked(cesium.ErrCheckpointFailed)))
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
				cesium.WithFS(gate), heldIdentity(gate),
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
			// The state forgets the segments on a step after the head, so wait until a
			// read needs part 1. The failed open leaves nothing in the part cache.
			Expect(gate.Rename(part, "held")).To(Succeed())
			Eventually(func() error {
				_, err := db.Read(ctx, telem.TimeRangeMax, 1)
				return err
			}).Should(MatchError(place.ErrCorrupt))
			Expect(gate.Rename("held", part)).To(Succeed())
			type seek struct {
				iter  *cesium.Iterator
				found bool
			}
			sought := make(chan seek, 1)
			release := gate.arm(".part")
			go func() {
				defer GinkgoRecover()
				iter := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
					Bounds:   telem.TimeRangeMax,
					Channels: []cesium.ChannelKey{1},
				}))
				sought <- seek{iter: iter, found: iter.SeekFirst(ctx)}
			}()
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
			var held seek
			Eventually(sought).Should(Receive(&held))
			Expect(held.found).To(BeTrue())
			iter := held.iter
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
			cesium.WithFS(mem), heldIdentity(mem),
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

var _ = Describe("Deletes over parts", func() {
	var (
		mem   fs.FS
		clock *timetestutil.Clock
		db    *cesium.DB
		stop  func()
		want  []int64
	)
	open := func(ctx context.Context) {
		GinkgoHelper()
		db = MustSucceed(cesium.Open(
			ctx,
			"",
			cesium.WithFS(mem), heldIdentity(mem),
			cesium.WithPointerLog(),
			cesium.WithClock(clock),
			cesium.WithLogFileSize(minLogFileSize),
			cesium.WithPartSize(telem.Byte),
		))
	}
	read := func(ctx context.Context) []int64 {
		GinkgoHelper()
		frame := MustSucceed(db.Read(ctx, telem.TimeRangeMax, 2))
		got := make([]int64, 0, len(want))
		for _, s := range frame.Get(2).Series {
			got = append(got, s.Unmarshal[int64]()...)
		}
		return got
	}
	// sizes returns the stored size of the index and of the data channel.
	sizes := func() [2]telem.Size {
		GinkgoHelper()
		keys := MustSucceed(db.Keys())
		Expect(keys).To(HaveLen(2))
		return [2]telem.Size{keys[0].Size, keys[1].Size}
	}
	// left checks that db holds and counts only what the delete left.
	left := func(ctx context.Context) {
		GinkgoHelper()
		Expect(read(ctx)).To(Equal(want))
		Expect(sizes()).To(Equal([2]telem.Size{240, 80}))
	}
	// reopen closes db, opens it again, and checks it before and after Run.
	reopen := func(ctx context.Context) {
		GinkgoHelper()
		stop()
		Expect(db.Close(ctx)).To(Succeed())
		open(ctx)
		// The open tags the parted segments, so a read needs their part before Run too.
		left(ctx)
		stop = StartRun(db.Run)
		left(ctx)
	}
	BeforeEach(func(ctx SpecContext) {
		mem = fs.NewMem()
		clock = timetestutil.NewClock(time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC))
		open(ctx)
		stop = StartRun(db.Run)
		DeferCleanup(func(ctx SpecContext) {
			stop()
			Expect(db.Close(ctx)).To(Succeed())
		})
		createWithIndex(ctx, db, 1, 2, telem.Int64T)
		values := make([]int64, 30)
		// Write in reverse time order so each writer needs a new segment.
		for w := 2; w >= 0; w-- {
			stamps := make([]telem.TimeStamp, 10)
			vals := make([]int64, 10)
			for i := range 10 {
				stamps[i] = telem.TimeStamp(w*10+i+1) * telem.SecondTS
				vals[i] = int64(w*10 + i)
			}
			copy(values[w*10:], vals)
			Expect(write(ctx, db, stamps[0], telem.MultiFrame(
				[]cesium.ChannelKey{1, 2},
				[]telem.Series{telem.NewSeries(stamps), telem.NewSeries(vals)},
			))).To(Succeed())
		}
		Expect(sizes()).To(Equal([2]telem.Size{240, 240}))
		switchTwice(clock, mem)
		Expect(mem.Exists("0000000000000001.part")).To(BeTrue())
		Expect(lo.CountBy(MustSucceed(mem.List("2")), func(info fs.FileInfo) bool {
			return strings.HasSuffix(info.Name(), ".seg")
		})).To(Equal(3))
		Expect(sizes()).To(Equal([2]telem.Size{240, 240}))
		// Samples 4 to 23 sit at seconds 5 to 24, across all three parted segments.
		Expect(db.DeleteTimeRange(ctx, []cesium.ChannelKey{2}, telem.TimeRange{
			Start: 5 * telem.SecondTS,
			End:   25 * telem.SecondTS,
		})).To(Succeed())
		want = append(slices.Clone(values[:4]), values[24:]...)
		left(ctx)
	})

	It("Should read and size what a delete in parts leaves across the switch that "+
		"folds its kills and a reopen, before and after Run", func(ctx SpecContext) {
		clock.Advance(25 * time.Hour)
		Eventually(func() (bool, error) {
			return mem.Exists("0000000000000004.head")
		}).Should(BeTrue())
		Eventually(read).WithContext(ctx).Should(Equal(want))
		Expect(sizes()).To(Equal([2]telem.Size{240, 80}))
		reopen(ctx)
	})

	It("Should replay a delete over parted segments at a reopen", func(
		ctx SpecContext,
	) {
		reopen(ctx)
		Expect(mem.Exists("0000000000000004.head")).To(BeFalse())
	})
})

var _ = Describe("Channel deletes over parts", func() {
	DescribeTable("Should write each head after a channel delete kills the records of "+
		"the channel in a part, and reopen with the samples of the kept channel",
		func(ctx SpecContext, held bool) {
			mem := fs.NewMem()
			clock := timetestutil.NewClock(time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC))
			var (
				mu       sync.Mutex
				reported []error
			)
			open := func() (*cesium.DB, func()) {
				GinkgoHelper()
				db := MustSucceed(cesium.Open(
					ctx,
					"",
					cesium.WithFS(mem), heldIdentity(mem),
					cesium.WithPointerLog(),
					cesium.WithClock(clock),
					cesium.WithLogFileSize(minLogFileSize),
					cesium.WithPartSize(telem.Byte),
					cesium.WithErrorHandler(func(err error) {
						mu.Lock()
						defer mu.Unlock()
						reported = append(reported, err)
					}),
				))
				return db, StartRun(db.Run)
			}
			failures := func() error {
				mu.Lock()
				defer mu.Unlock()
				return errors.Join(reported...)
			}
			// committed reports whether head exists, or each error that the handler
			// got, so a refused head fails the spec with its cause.
			committed := func(head string) func() (bool, error) {
				return func() (bool, error) {
					if err := failures(); err != nil {
						return false, err
					}
					return mem.Exists(head)
				}
			}
			db, stop := open()
			Expect(db.CreateChannel(
				ctx,
				cesium.Channel{Key: 1, IsIndex: true, DataType: telem.TimestampT},
				cesium.Channel{Key: 2, IsIndex: true, DataType: telem.TimestampT},
			)).To(Succeed())
			stamps := []telem.TimeStamp{telem.SecondTS, 2 * telem.SecondTS}
			Expect(write(ctx, db, telem.SecondTS, telem.MultiFrame(
				[]cesium.ChannelKey{1, 2},
				[]telem.Series{telem.NewSeries(stamps), telem.NewSeries(stamps)},
			))).To(Succeed())
			// Part 1 holds the records of both keys.
			switchTwice(clock, mem)
			const part = "0000000000000001.part"
			Expect(mem.Exists(part)).To(BeTrue())
			var iter *cesium.Iterator
			if held {
				iter = MustSucceed(db.OpenIterator(cesium.IteratorConfig{
					Bounds:   telem.TimeRangeMax,
					Channels: []cesium.ChannelKey{2},
				}))
				Expect(iter.SeekFirst(ctx)).To(BeTrue())
			}
			Expect(db.Delete([]cesium.ChannelKey{2})).To(Succeed())
			if held {
				var got []telem.Series
				for iter.Next(ctx, cesium.AutoSpan) {
					got = append(got, iter.Value().Get(2).Series...)
				}
				Expect(iter.Error()).To(Succeed())
				Expect(got).To(ConsistOf(MatchSeriesDataV(stamps...)))
				Expect(iter.Close()).To(Succeed())
			}
			// Run logs the Drop of key 2 after the delete, and removes the directory of
			// the key once the log covers the Drop and no read uses its files. Switch 4
			// then kills the record of key 2 in part 1 and writes the live record of
			// key 1 to part 2, and switch 5 leaves part 1 out of both live heads. A log
			// switches only when it holds an entry, so a write to key 1 fills log 4.
			Eventually(
				func() (bool, error) { return mem.Exists("2") },
			).Should(BeFalse())
			clock.Advance(25 * time.Hour)
			Eventually(committed("0000000000000004.head")).Should(BeTrue())
			Expect(mem.Exists("0000000000000002.part")).To(BeTrue())
			Expect(mem.Exists(part)).To(BeTrue())
			Expect(write(ctx, db, 3*telem.SecondTS, telem.UnaryFrame(
				cesium.ChannelKey(1),
				telem.NewSeries([]telem.TimeStamp{3 * telem.SecondTS}),
			))).To(Succeed())
			clock.Advance(25 * time.Hour)
			Eventually(committed("0000000000000005.head")).Should(BeTrue())
			Eventually(func() (bool, error) { return mem.Exists(part) }).
				Should(BeFalse())
			stop()
			Expect(db.Close(ctx)).To(Succeed())
			db, stop = open()
			DeferCleanup(func(ctx SpecContext) {
				stop()
				Expect(db.Close(ctx)).To(Succeed())
			})
			frame := MustSucceed(db.Read(ctx, telem.TimeRangeMax, 1))
			Expect(frame.Get(1).Series).To(ConsistOf(
				MatchSeriesDataV(stamps...),
				MatchSeriesDataV(3*telem.SecondTS),
			))
			Expect(db.RetrieveChannel(ctx, 2)).Error().
				To(MatchError(cesium.ErrChannelNotFound))
			Expect(mem.Exists(part)).To(BeFalse())
			Expect(failures()).To(Succeed())
		},
		Entry("with no read open", false),
		Entry("while a read holds the deleted channel", true),
	)
})

var _ = Describe("Frozen part keep", func() {
	// Part 1 holds the records of keys 1 and 2 until switch 5 drops it.
	stamps := []telem.TimeStamp{telem.SecondTS, 2 * telem.SecondTS}
	var (
		mem    fs.FS
		clock  *timetestutil.Clock
		db     *cesium.DB
		stop   func()
		iter   *cesium.Iterator
		faults chan error
		// removed is false to fail the next removal of partFile.
		removed *atomic.Bool
	)
	writeAt := func(
		ctx SpecContext,
		key cesium.ChannelKey,
		stamps ...telem.TimeStamp,
	) {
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
	BeforeEach(func(ctx SpecContext) {
		mem, faults, removed = fs.NewMem(), make(chan error, 4), &atomic.Bool{}
		removed.Store(true)
		clock = timetestutil.NewClock(time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC))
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
		for _, key := range []cesium.ChannelKey{1, 2} {
			Expect(db.CreateChannel(ctx, cesium.Channel{
				Key:      key,
				IsIndex:  true,
				DataType: telem.TimestampT,
			})).To(Succeed())
			writeAt(ctx, key, stamps...)
		}
		switchTwice(clock, mem)
		// The state gives the keys their part ranges on a step after the head, so wait
		// until a read needs part 1. The failed open leaves nothing in the part cache.
		Expect(mem.Rename(partFile, "held")).To(Succeed())
		Eventually(func() error {
			_, err := db.Read(ctx, telem.TimeRangeMax, 2)
			return err
		}).Should(MatchError(place.ErrCorrupt))
		Expect(mem.Rename("held", partFile)).To(Succeed())
		writeAt(ctx, 2, 10*telem.SecondTS)
		iter = MustSucceed(db.OpenIterator(cesium.IteratorConfig{
			Bounds:   telem.TimeRangeMax,
			Channels: []cesium.ChannelKey{2},
		}))
		Expect(iter.SeekLast(ctx)).To(BeTrue())
	})
	JustBeforeEach(func(ctx SpecContext) {
		// The next step after the delete freezes key 2. The delete leaves part 1 half
		// dead, so switch 4 writes the record of key 1 to part 2, and switch 5 drops
		// part 1. A log switches only when it holds an entry, so writes to key 1 fill
		// logs 4 and 5. The step of switch 6 comes after the drop of switch 5.
		deleteKeys(db, 2)
		Expect(iter.SeekLast(ctx)).To(BeTrue())
		switchTo("0000000000000004.head")
		writeAt(ctx, 1, 5*telem.SecondTS)
		switchTo("0000000000000005.head")
		writeAt(ctx, 1, 6*telem.SecondTS)
		switchTo("0000000000000006.head")
	})

	It("Should read every sample of a frozen key after two switches drop the part "+
		"that its load names, and remove the part at Close", func(ctx SpecContext) {
		// Key 2 froze with the load that names part 1, so the part stays until Close.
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
			Expect(iter.Close()).To(Succeed())
			Eventually(func() (bool, error) { return mem.Exists(partFile) }).
				Should(BeFalse())
			fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, 1))
			Expect(fr.Get(1).Series).To(ConsistOf(
				MatchSeriesDataV(stamps...),
				MatchSeriesDataV(5*telem.SecondTS),
				MatchSeriesDataV(6*telem.SecondTS),
			))
		})

	Context("when the removal of the part fails", func() {
		BeforeEach(func() { removed.Store(false) })

		It("Should report the failure, and remove the part at the next Open",
			func(ctx SpecContext) {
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
				again := DeferCloseContext(
					openDBOnFS(ctx, mem, cesium.WithPointerLog()),
				)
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
})

var _ = Describe("Clock discovery after a failed part read", func() {
	DescribeTable("Should keep the original registration until the old clock is known",
		func(ctx SpecContext, cut, retry bool) {
			db := openPartedDB(ctx, true)
			Expect(db.CreateChannel(
				ctx,
				cesium.Channel{Key: clock1, IsIndex: true, DataType: telem.TimestampT},
				cesium.Channel{Key: clock2, IsIndex: true, DataType: telem.TimestampT},
				cesium.Channel{Key: data1, Index: clock2, DataType: telem.Int64T},
			)).To(Succeed())
			r := rand.New(rand.NewPCG(3, 7724))
			writeSlot := func(i int, clock cesium.ChannelKey) cesium.Frame {
				GinkgoHelper()
				fr := slotFrame(r, i, 20, clock, data1)
				Expect(write(ctx, db.DB, slot(i), fr)).To(Succeed())
				db.switchHead()
				return fr
			}
			old := writeSlot(0, clock2)
			writeSlot(1, clock2)
			db.moveToClock1(ctx, data1)
			for i := 2; i < 6; i++ {
				writeSlot(i, clock1)
			}
			db.reopen(ctx)
			other := MustOpen(db.OpenIterator(cesium.IteratorConfig{
				Channels: []cesium.ChannelKey{clock1},
				Bounds:   slot(3).Range(slot(4)),
			}))
			Expect(other.SeekFirst(ctx)).To(BeTrue())
			iter := MustOpen(db.OpenIterator(cesium.IteratorConfig{
				Channels: []cesium.ChannelKey{data1},
				Timed:    []cesium.ChannelKey{data1},
				Bounds:   slot(0).Range(slot(1)),
			}))
			part := db.parts()[0]
			Expect(db.fs.Rename(part, "held")).To(Succeed())
			Expect(iter.SeekFirst(ctx)).To(BeFalse())
			Expect(iter.Error()).To(MatchError(place.ErrCorrupt))
			Expect(db.fs.Rename("held", part)).To(Succeed())
			remove := func(clock cesium.ChannelKey, i int) {
				GinkgoHelper()
				Expect(db.DeleteTimeRange(
					ctx, []cesium.ChannelKey{clock, data1}, slot(i).Range(slot(i+1)),
				)).To(Succeed())
			}
			remove(clock1, 3)
			if cut {
				remove(clock2, 1)
			}
			Expect(db.fs.Rename(part, "held")).To(Succeed())
			Expect(iter.SeekFirst(ctx)).To(BeFalse())
			Expect(iter.Error()).To(MatchError(place.ErrCorrupt))
			Expect(db.fs.Rename("held", part)).To(Succeed())
			if retry {
				iter.SeekFirst(ctx)
			}
			switch {
			case !retry:
				Expect(iter.Close()).To(MatchError(place.ErrCorrupt))
			case cut:
				Expect(iter.Next(ctx, cesium.AutoSpan)).To(BeFalse())
				Expect(iter.Error()).To(MatchError(index.ErrDiscontinuous))
				Expect(iter.Close()).To(MatchError(index.ErrDiscontinuous))
			default:
				Expect(iter.Next(ctx, cesium.AutoSpan)).To(BeTrue())
				Expect(iter.Error()).To(Succeed())
				for _, key := range []cesium.ChannelKey{clock2, data1} {
					Expect(iter.Value().Get(key).Series).To(HaveLen(1))
					Expect(iter.Value().Get(key).Series[0].Data).
						To(Equal(old.Get(key).Series[0].Data))
				}
				Expect(iter.Close()).To(Succeed())
			}
			Expect(other.Next(ctx, cesium.AutoSpan)).To(BeTrue())
			Expect(other.Error()).To(Succeed())
			Expect(other.Close()).To(Succeed())
		},
		Entry("when the old clock still has every stamp", false, true),
		Entry("when the old clock lost stamps", true, true),
		Entry("when the reader closes before a retry", false, false),
	)
})

var _ = Describe("Two windows on the same clock", func() {
	DescribeTable("Should skip only the data key with the failed window",
		func(ctx SpecContext, keys []cesium.ChannelKey) {
			db := openPartedDB(ctx, true)
			Expect(db.CreateChannel(
				ctx,
				cesium.Channel{Key: clock1, IsIndex: true, DataType: telem.TimestampT},
				cesium.Channel{Key: data1, Index: clock1, DataType: telem.Int64T},
				cesium.Channel{Key: data2, Index: clock1, DataType: telem.Int64T},
			)).To(Succeed())
			r := rand.New(rand.NewPCG(3, 7724))
			first := slotFrame(r, 0, 20, clock1, data1)
			Expect(write(ctx, db.DB, slot(0), first)).To(Succeed())
			db.switchHead()
			second := telem.UnaryFrame(data2, first.Get(data1).Series[0])
			Expect(write(ctx, db.DB, slot(0), second)).To(Succeed())
			db.switchHead()
			db.switchHead()
			db.reopen(ctx)
			parts := db.parts()
			Expect(parts).To(HaveLen(2))
			Expect(db.fs.Rename(parts[1], "held")).To(Succeed())
			iter := MustOpen(db.OpenIterator(cesium.IteratorConfig{
				Channels: keys,
				Timed:    []cesium.ChannelKey{data1},
				Bounds:   slot(0).Range(slot(1)),
			}))
			Expect(iter.SeekFirst(ctx)).To(BeTrue())
			Expect(iter.Error()).To(MatchError(place.ErrCorrupt))
			Expect(MustBeOk(errors.AsType[cesium.ChannelError](iter.Error())).Key).
				To(Equal(data2))
			Expect(db.fs.Rename("held", parts[1])).To(Succeed())
			Expect(iter.Next(ctx, cesium.AutoSpan)).To(BeTrue())
			Expect(iter.Value().Get(data2).Series).To(BeEmpty())
			for _, key := range []cesium.ChannelKey{clock1, data1} {
				Expect(iter.Value().Get(key).Series).To(HaveLen(1))
				Expect(iter.Value().Get(key).Series[0].Data).
					To(Equal(first.Get(key).Series[0].Data))
			}
			Expect(iter.Error()).To(MatchError(place.ErrCorrupt))
			Expect(iter.SeekFirst(ctx)).To(BeTrue())
			Expect(iter.Next(ctx, cesium.AutoSpan)).To(BeTrue())
			Expect(iter.Value().Get(data2).Series).To(HaveLen(1))
			Expect(iter.Value().Get(data2).Series[0].Data).
				To(Equal(first.Get(data1).Series[0].Data))
			Expect(iter.Close()).To(Succeed())
		},
		Entry("failed key first", []cesium.ChannelKey{data2, data1}),
		Entry("failed key last", []cesium.ChannelKey{data1, data2}),
	)
})

var _ = Describe("A clock first found during a failed freeze", func() {
	DescribeTable("Should use only proven stamps after a retry",
		func(ctx SpecContext, known, cut, timed, reversed bool) {
			db := openPartedDB(ctx, true)
			Expect(db.CreateChannel(
				ctx,
				cesium.Channel{Key: clock1, IsIndex: true, DataType: telem.TimestampT},
				cesium.Channel{Key: clock2, IsIndex: true, DataType: telem.TimestampT},
				cesium.Channel{Key: data1, Index: clock2, DataType: telem.Int64T},
				cesium.Channel{Key: data2, Index: clock2, DataType: telem.Int64T},
			)).To(Succeed())
			old := telem.NewSeriesSecondsTSV(1, 2, 5)
			data := telem.NewSeriesV[int64](10, 20, 30)
			Expect(write(ctx, db.DB, slot(0), telem.MultiFrame(
				[]cesium.ChannelKey{clock2, data1}, []telem.Series{old, data},
			))).To(Succeed())
			db.switchHead()
			r := rand.New(rand.NewPCG(3, 7724))
			second := slotFrame(r, 1, 20, clock2, data2)
			Expect(write(ctx, db.DB, slot(1), second)).To(Succeed())
			db.switchHead()
			db.moveToClock1(ctx, data1)
			db.moveToClock1(ctx, data2)

			var home telem.Series
			for i := 2; i < 9; i++ {
				keys := []cesium.ChannelKey{data1, data2}
				if i >= 7 {
					keys = keys[:1]
				}
				fr := slotFrame(r, i, 20, clock1, keys...)
				if i == 4 {
					home = fr.Get(data1).Series[0]
				}
				Expect(write(ctx, db.DB, slot(i), fr)).To(Succeed())
				db.switchHead()
			}
			db.reopen(ctx)
			bounds := func(i int) telem.TimeRange {
				return slot(i).Range(slot(i + 1))
			}
			cfg := cesium.IteratorConfig{
				Channels: []cesium.ChannelKey{data1, data2},
				Bounds:   bounds(4),
			}
			if reversed {
				slices.Reverse(cfg.Channels)
			}
			if timed {
				cfg.Timed = cfg.Channels
			}
			if known {
				// A cut before the read cannot invalidate the stamps it observes.
				extra := slotFrame(r, 10, 3, clock2)
				Expect(write(ctx, db.DB, slot(10), extra)).To(Succeed())
				Expect(db.DeleteTimeRange(
					ctx, []cesium.ChannelKey{clock2}, bounds(10),
				)).To(Succeed())
				cfg.Bounds = bounds(0)
			}
			iter := MustOpen(db.OpenIterator(cfg))
			parts := db.parts()
			if known {
				Expect(iter.SeekFirst(ctx)).To(BeTrue())
				Expect(iter.Next(ctx, cesium.AutoSpan)).To(BeTrue())
				Expect(iter.Error()).To(Succeed())
			} else {
				// Neither window can name the old clock on the first load.
				Expect(db.fs.Rename(parts[4], "initial")).To(Succeed())
				Expect(iter.SeekFirst(ctx)).To(BeFalse())
				Expect(iter.Error()).To(MatchError(place.ErrCorrupt))
				Expect(db.fs.Rename("initial", parts[4])).To(Succeed())
			}
			deleteKeys(db.DB, data1)
			current := old
			if cut {
				Expect(db.DeleteTimeRange(
					ctx, []cesium.ChannelKey{clock2, data2}, bounds(0),
				)).To(Succeed())
				current = telem.NewSeriesSecondsTSV(1, 4, 5)
				Expect(write(ctx, db.DB, slot(0), telem.UnaryFrame(
					clock2, current,
				))).To(Succeed())
			}
			// The last part is outside the window of data2. Only the freeze needs it.
			part := parts[len(parts)-1]
			Expect(db.fs.Rename(part, "held")).To(Succeed())
			iter.SetBounds(bounds(1))
			for range 2 {
				Expect(iter.SeekFirst(ctx)).To(BeTrue())
				Expect(iter.Error()).To(MatchError(place.ErrCorrupt))
				Expect(MustBeOk(errors.AsType[cesium.ChannelError](iter.Error())).Key).
					To(Equal(data1))
				Expect(iter.Next(ctx, cesium.AutoSpan)).To(BeTrue())
				Expect(iter.Value().Get(data2).Series).To(HaveLen(1))
				Expect(iter.Value().Get(data2).Series[0].Data).
					To(Equal(second.Get(data2).Series[0].Data))
			}
			Expect(db.fs.Rename("held", part)).To(Succeed())
			expectData := func(i int, key cesium.ChannelKey, want telem.Series) {
				GinkgoHelper()
				iter.SetBounds(bounds(i))
				Expect(iter.SeekFirst(ctx)).To(BeTrue())
				Expect(iter.Next(ctx, cesium.AutoSpan)).To(BeTrue())
				Expect(iter.Error()).To(Succeed())
				Expect(iter.Value().Get(key).Series).To(HaveLen(1))
				Expect(iter.Value().Get(key).Series[0].Data).To(Equal(want.Data))
			}
			expectData(4, data1, home)
			expectData(1, data2, second.Get(data2).Series[0])
			fresh := MustSucceed(db.Read(ctx, bounds(0), clock2))
			Expect(fresh.Get(clock2).Series).To(HaveLen(1))
			Expect(fresh.Get(clock2).Series[0].Data).To(Equal(current.Data))
			if known || !cut {
				expectData(0, data1, data)
				if timed {
					Expect(iter.Value().Get(clock2).Series).To(HaveLen(1))
					Expect(iter.Value().Get(clock2).Series[0].Data).To(Equal(old.Data))
				}
				Expect(iter.Close()).To(Succeed())
				return
			}
			iter.SetBounds(slot(0).Range(slot(2)))
			Expect(iter.SeekFirst(ctx)).To(BeTrue())
			Expect(iter.Error()).To(MatchError(index.ErrDiscontinuous))
			Expect(iter.Next(ctx, cesium.AutoSpan)).To(BeTrue())
			Expect(iter.Value().Get(data1).Series).To(BeEmpty())
			Expect(iter.Value().Get(data2).Series).To(HaveLen(1))
			iter.SetBounds(bounds(0))
			Expect(iter.SeekLast(ctx)).To(BeFalse())
			Expect(iter.Error()).To(MatchError(index.ErrDiscontinuous))
			Expect(iter.Prev(ctx, cesium.AutoSpan)).To(BeFalse())
			Expect(iter.Value().Count()).To(BeZero())
			Expect(iter.Close()).To(MatchError(index.ErrDiscontinuous))
		},
		Entry("timed", false, true, true, false),
		Entry("untimed with the sibling first", false, true, false, true),
		Entry("on a clock the read already held", true, true, true, false),
		Entry("on a clock that lost no stamps", false, false, true, true),
	)
})

var _ = Describe("Claims over parts", func() {
	// Part 1 holds the records of keys 1 and 2, whose samples sit at seconds 1 to 3,
	// and of key 4, whose sample sits at second 100.
	var (
		mem   *gateFS
		clock *timetestutil.Clock
		db    *cesium.DB
		errs  chan error
	)
	// openAt opens a writer of keys from start on clock 1.
	openAt := func(
		ctx context.Context,
		start telem.TimeStamp,
		keys ...cesium.ChannelKey,
	) (*cesium.Writer, error) {
		return db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: keys,
			Clock:    1,
			Start:    start,
		})
	}
	hide := func() {
		GinkgoHelper()
		Expect(mem.Rename(partFile, "held")).To(Succeed())
	}
	restore := func() {
		GinkgoHelper()
		Expect(mem.Rename("held", partFile)).To(Succeed())
	}
	// refusal matches the error of a claim that starts inside the records of the part.
	refusal := SatisfyAll(
		MatchError(validate.ErrValidation),
		MatchError(ContainSubstring(
			"inside its stored data from 1000000000 to 3000000000",
		)),
	)
	BeforeEach(func(ctx SpecContext) {
		mem, errs = &gateFS{FS: fs.NewMem()}, make(chan error, 10)
		clock = timetestutil.NewClock(time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC))
		db = MustSucceed(cesium.Open(
			ctx,
			"",
			cesium.WithFS(mem), heldIdentity(mem),
			cesium.WithPointerLog(),
			cesium.WithClock(clock),
			cesium.WithLogFileSize(minLogFileSize),
			cesium.WithPartSize(telem.Byte),
			cesium.WithErrorHandler(func(err error) { errs <- err }),
		))
		stop := StartRun(db.Run)
		DeferCleanup(func(ctx SpecContext) {
			stop()
			Expect(db.Close(ctx)).To(Succeed())
		})
		createWithIndex(ctx, db, 1, 2, telem.Int64T)
	})
	JustBeforeEach(func(ctx SpecContext) {
		Expect(db.CreateChannel(
			ctx,
			cesium.Channel{Key: 3, Index: 1, DataType: telem.Int64T},
		)).To(Succeed())
		Expect(write(ctx, db, telem.SecondTS, telem.MultiFrame(
			[]cesium.ChannelKey{1, 2},
			[]telem.Series{
				telem.NewSeriesSecondsTSV(1, 2, 3),
				telem.NewSeriesV[int64](10, 20, 30),
			},
		))).To(Succeed())
		Expect(db.CreateChannel(
			ctx,
			cesium.Channel{Key: 4, IsIndex: true, DataType: telem.TimestampT},
		)).To(Succeed())
		Expect(write(ctx, db, 100*telem.SecondTS, telem.UnaryFrame(
			cesium.ChannelKey(4),
			telem.NewSeriesSecondsTSV(100),
		))).To(Succeed())
		switchTwice(clock, mem)
		// The state gives the keys their part ranges on a step after the head, so wait
		// until the start of a writer needs part 1. The failed open leaves nothing in
		// the part cache.
		hide()
		Eventually(func() error {
			_, err := openAt(ctx, 2*telem.SecondTS, 1)
			return err
		}).Should(MatchError(place.ErrCorrupt))
	})

	It("Should check the start of a writer against the records that parts hold, "+
		"through the part cache", func(ctx SpecContext) {
		// The stamps of key 1 end before the start, so the open reads no part, although
		// the stamps of key 4 take those of the part past it.
		w := MustSucceed(openAt(ctx, 10*telem.SecondTS, 1))
		Expect(w.Close(ctx)).To(Succeed())
		restore()
		Expect(openAt(ctx, 2*telem.SecondTS, 1)).Error().To(refusal)
		// The part cache holds the records now, so the check reads no part.
		hide()
		Expect(openAt(ctx, 2*telem.SecondTS, 1)).Error().To(refusal)
	})

	It(
		"Should keep a part that two switches drop while a claim loads it, and load the "+
			"claim again from the parts of the last head",
		func(ctx SpecContext) {
			restore()
			release := mem.arm(".part")
			opened := make(chan error, 1)
			go func() {
				_, err := openAt(ctx, 2*telem.SecondTS, 1)
				opened <- err
			}()
			Eventually(mem.waiting).Should(BeClosed())
			// The delete leaves one live record in part 1, so switch 4 writes it to
			// part 2, and switch 5 leaves part 1 out of both live heads. A log switches
			// only when it holds an entry, so a write to key 4 fills log 4.
			Expect(
				db.DeleteTimeRange(ctx, []cesium.ChannelKey{2, 4}, telem.TimeRangeMax),
			).
				To(Succeed())
			clock.Advance(25 * time.Hour)
			Eventually(func() (bool, error) {
				return mem.Exists("0000000000000004.head")
			}).Should(BeTrue())
			Expect(write(ctx, db, 200*telem.SecondTS, telem.UnaryFrame(
				cesium.ChannelKey(4),
				telem.NewSeriesSecondsTSV(200),
			))).To(Succeed())
			clock.Advance(25 * time.Hour)
			Eventually(func() (bool, error) {
				return mem.Exists("0000000000000005.head")
			}).Should(BeTrue())
			Consistently(func() (bool, error) { return mem.Exists(partFile) }).
				WithTimeout(100 * time.Millisecond).
				Should(BeTrue())
			release()
			Eventually(opened).Should(Receive(refusal))
			Eventually(func() (bool, error) { return mem.Exists(partFile) }).
				Should(BeFalse())
		},
	)

	It("Should check a commit against the records that parts hold", func(
		ctx SpecContext,
	) {
		commitAt := func() error {
			GinkgoHelper()
			w := MustSucceed(openAt(ctx, telem.SecondTS/2, 1))
			MustSucceed2(w.Write(ctx, telem.UnaryFrame(
				cesium.ChannelKey(1),
				telem.NewSeries(
					[]telem.TimeStamp{telem.SecondTS / 2, 2 * telem.SecondTS},
				),
			), nil))
			_, _, err := w.Commit(ctx, nil)
			return errors.Join(err, w.Close(ctx))
		}
		Expect(commitAt()).To(MatchError(place.ErrCorrupt))
		restore()
		Expect(commitAt()).To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring(
				"overlaps its stored data from 1000000000 to 3000000000",
			)),
		))
	})

	It("Should check the stamps of a writer of data against the records of its "+
		"clock that parts hold", func(ctx SpecContext) {
		commitData := func() error {
			GinkgoHelper()
			w := MustSucceed(openAt(ctx, telem.SecondTS, 3))
			_, _, err := w.Write(ctx, telem.UnaryFrame(
				cesium.ChannelKey(3),
				telem.NewSeriesV[int64](1, 2, 3),
			), nil)
			if err == nil {
				_, _, err = w.Commit(ctx, nil)
			}
			return errors.Join(err, w.Close(ctx))
		}
		Expect(commitData()).To(MatchError(place.ErrCorrupt))
		restore()
		Expect(commitData()).To(Succeed())
		Expect(MustSucceed(db.Read(ctx, telem.TimeRangeMax, 3)).Get(3).Series).
			To(ConsistOf(MatchSeriesDataV[int64](1, 2, 3)))
	})

	It("Should check the clock that a writer of data takes against the records that "+
		"parts hold", func(ctx SpecContext) {
		takeClock := func() error {
			GinkgoHelper()
			w := MustSucceed(openAt(ctx, telem.SecondTS, 3))
			_, _, err := w.Write(ctx, telem.MultiFrame(
				[]cesium.ChannelKey{1, 3},
				[]telem.Series{
					telem.NewSeriesSecondsTSV(2),
					telem.NewSeriesV[int64](1),
				},
			), nil)
			return errors.Join(err, w.Close(ctx))
		}
		Expect(takeClock()).To(MatchError(place.ErrCorrupt))
		restore()
		Expect(takeClock()).To(refusal)
	})

	Describe("Handoff", func() {
		var to *cesium.Writer
		BeforeEach(func(ctx SpecContext) {
			// Open the receiver before the write puts its start inside the part.
			w := MustSucceed(openAt(ctx, 10*telem.SecondTS, 1))
			to = MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels:   []cesium.ChannelKey{1},
				Clock:      1,
				Start:      2 * telem.SecondTS,
				Inheriting: true,
			}))
			DeferCleanup(func(ctx SpecContext) { Expect(to.Close(ctx)).To(Succeed()) })
			Expect(w.Close(ctx)).To(Succeed())
		})

		It("Should check a handoff against the records that parts hold", func(
			ctx SpecContext,
		) {
			from := MustSucceed(openAt(ctx, 10*telem.SecondTS, 1))
			DeferCleanup(func(ctx SpecContext) {
				Expect(from.Close(ctx)).To(Succeed())
			})
			Expect(db.Handoff(ctx, 1, from, to)).To(MatchError(place.ErrCorrupt))
			restore()
			Expect(db.Handoff(ctx, 1, from, to)).To(refusal)
		})
	})

	Describe("Channel deletes", func() {
		// removed reports whether the directory of key is gone.
		removed := func(key cesium.ChannelKey) func() (bool, error) {
			return func() (bool, error) {
				exists, err := mem.Exists(strconv.Itoa(int(key)))
				return !exists, err
			}
		}

		It(
			"Should remove a clock with the data channels that a part holds on it",
			func() {
				restore()
				Expect(db.Delete([]cesium.ChannelKey{1, 2, 3})).To(Succeed())
				Eventually(removed(2)).Should(BeTrue())
				Eventually(removed(1)).Should(BeTrue())
			},
		)

		It(
			"Should remove a clock when the key of a deleted user moved to another clock",
			func(ctx SpecContext) {
				restore()
				Expect(db.Delete([]cesium.ChannelKey{2, 3})).To(Succeed())
				Eventually(removed(2)).Should(BeTrue())
				Eventually(func() error {
					return db.CreateChannel(
						ctx,
						cesium.Channel{Key: 2, Index: 4, DataType: telem.Int64T},
					)
				}).Should(Succeed())
				Expect(write(ctx, db, 200*telem.SecondTS, telem.MultiFrame(
					[]cesium.ChannelKey{4, 2},
					[]telem.Series{
						telem.NewSeriesSecondsTSV(200),
						telem.NewSeriesV[int64](40),
					},
				))).To(Succeed())
				Expect(db.Delete([]cesium.ChannelKey{1})).To(Succeed())
				Eventually(removed(1)).Should(BeTrue())
				Expect(removed(2)()).To(BeFalse())
			},
		)

		It("Should remove a data channel without reading a part", func() {
			Expect(db.Delete([]cesium.ChannelKey{2})).To(Succeed())
			Eventually(removed(2)).Should(BeTrue())
			Expect(errs).ToNot(Receive())
		})

		It(
			"Should keep the files of a clock while it cannot read its users from a part, "+
				"and remove them on the next delete",
			func() {
				Expect(db.Delete([]cesium.ChannelKey{4})).To(Succeed())
				Eventually(errs).Should(Receive(SatisfyAll(
					MatchError(place.ErrCorrupt),
					beMarked(cesium.ErrRemoveFailed),
				)))
				Expect(removed(4)()).To(BeFalse())
				restore()
				Expect(db.Delete([]cesium.ChannelKey{4})).To(Succeed())
				Eventually(removed(4)).Should(BeTrue())
			},
		)
	})

	It("Should find the ends of a delete in the records that parts hold", func(
		ctx SpecContext,
	) {
		tr := telem.TimeRange{Start: 2 * telem.SecondTS, End: 3 * telem.SecondTS}
		Expect(db.DeleteTimeRange(ctx, []cesium.ChannelKey{2}, tr)).
			To(MatchError(place.ErrCorrupt))
		restore()
		Expect(db.DeleteTimeRange(ctx, []cesium.ChannelKey{2}, tr)).To(Succeed())
		Expect(MustSucceed(db.Read(ctx, telem.TimeRangeMax, 2)).Get(2).Series).
			To(ConsistOf(MatchSeriesDataV[int64](10), MatchSeriesDataV[int64](30)))
	})
})

var _ = Describe("Claims in a stretch over parts", func() {
	It("Should refuse a writer that starts in the gap after a parted segment of a "+
		"stretch", func(ctx SpecContext) {
		const partFile = "0000000000000001.part"
		mem := fs.NewMem()
		clock := timetestutil.NewClock(time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC))
		// A cap of two samples of key 2 seals the segment of each session.
		db := MustSucceed(cesium.Open(
			ctx,
			"",
			cesium.WithFS(mem), heldIdentity(mem),
			cesium.WithPointerLog(),
			cesium.WithClock(clock),
			cesium.WithLogFileSize(minLogFileSize),
			cesium.WithPartSize(telem.Byte),
			cesium.WithFileSizeCap(32),
		))
		stop := StartRun(db.Run)
		DeferCleanup(func(ctx SpecContext) {
			stop()
			Expect(db.Close(ctx)).To(Succeed())
		})
		createWithIndex(ctx, db, 1, 2, telem.UUIDT)
		keys := []cesium.ChannelKey{1, 2}
		// session writes the keys at stamps in one writer, which goes on with the
		// stretch of the session before it.
		session := func(stamps ...telem.TimeStamp) {
			GinkgoHelper()
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: keys,
				Clock:    1,
				Start:    stamps[0],
			}))
			MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
				telem.NewSeries(stamps),
				{DataType: telem.UUIDT, Data: make([]byte, 16*len(stamps))},
			}), nil))
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Close(ctx)).To(Succeed())
		}
		session(10*telem.SecondTS, 20*telem.SecondTS)
		session(34*telem.SecondTS, 44*telem.SecondTS)
		// A log switches only when it holds an entry, so a write to key 3 fills each.
		Expect(db.CreateChannel(
			ctx,
			cesium.Channel{Key: 3, IsIndex: true, DataType: telem.TimestampT},
		)).To(Succeed())
		heads := []string{"0000000000000002.head", "0000000000000003.head"}
		for i, head := range heads {
			stamp := telem.TimeStamp(100+i) * telem.SecondTS
			Expect(write(ctx, db, stamp, telem.UnaryFrame(
				cesium.ChannelKey(3),
				telem.NewSeries([]telem.TimeStamp{stamp}),
			))).To(Succeed())
			clock.Advance(25 * time.Hour)
			Eventually(func() (bool, error) { return mem.Exists(head) }).
				Should(BeTrue())
		}
		openAt := func(start telem.TimeStamp) error {
			w, err := db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: []cesium.ChannelKey{2},
				Clock:    1,
				Start:    start,
				Bounded:  true,
			})
			if err == nil {
				Expect(w.Close(ctx)).To(Succeed())
			}
			return err
		}
		// Wait until the start of a writer in the first session reads part 1.
		Expect(mem.Rename(partFile, "held")).To(Succeed())
		Eventually(func() error { return openAt(15 * telem.SecondTS) }).
			Should(MatchError(place.ErrCorrupt))
		Expect(mem.Rename("held", partFile)).To(Succeed())
		Expect(openAt(27 * telem.SecondTS)).To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring(
				"inside its stored data from 20000000001 to 44000000000",
			)),
		))
	})
})
