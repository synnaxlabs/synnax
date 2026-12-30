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
	"fmt"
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
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	fstestutil "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
)

// partSwitchClock is a clock of its own whose key comes after each other key of a
// partLoadRun, so that a load for a delete of several keys reads its Channel last.
const partSwitchClock cesium.ChannelKey = 9

// partSwitchCommit commits a sample at each second of tr to the index clock and to
// each float64 channel of data, whose samples are their own second.
func partSwitchCommit(
	ctx context.Context,
	db *cesium.DB,
	tr telem.TimeRange,
	clock cesium.ChannelKey,
	data ...cesium.ChannelKey,
) {
	GinkgoHelper()
	var (
		stamps []telem.TimeStamp
		values []float64
	)
	for t := tr.Start; t < tr.End; t += telem.SecondTS {
		stamps = append(stamps, t)
		values = append(values, float64(t/telem.SecondTS))
	}
	keys := append([]cesium.ChannelKey{clock}, data...)
	series := make([]telem.Series, 0, len(keys))
	series = append(series, telem.NewSeries(stamps))
	chs := make([]testutil.Channel, 0, len(keys))
	chs = append(chs, testutil.Channel{
		Key: clock, IsIndex: true, DataType: telem.TimestampT,
	})
	for _, key := range data {
		series = append(series, telem.NewSeries(values))
		chs = append(chs, testutil.Channel{
			Key: key, Index: clock, DataType: telem.Float64T,
		})
	}
	Expect(commitOn(
		ctx,
		db,
		clock,
		tr.Start,
		testutil.Types(chs...),
		telem.MultiFrame(keys, series),
	)).To(Succeed())
}

// partSwitchSeconds returns the stored stamps of clock in seconds.
func partSwitchSeconds(
	ctx context.Context,
	db *cesium.DB,
	clock cesium.ChannelKey,
) []int {
	GinkgoHelper()
	out := []int{}
	for _, s := range MustSucceed(db.Read(ctx, telem.TimeRangeMax, clock)).
		Get(clock).Series {
		for _, t := range s.Unmarshal[telem.TimeStamp]() {
			out = append(out, int(t/telem.SecondTS))
		}
	}
	return out
}

func partSwitchSpan(start, end int) []int {
	out := make([]int, 0, end-start)
	for s := start; s < end; s++ {
		out = append(out, s)
	}
	return out
}

// partDelChannels are the channels that the writers of a partWorkload write.
var partDelChannels = []testutil.Channel{
	{Key: partDelIndex, IsIndex: true, DataType: telem.TimestampT},
	{Key: partDelData, Index: partDelIndex, DataType: telem.Float64T},
	{Key: partDelNudge, IsIndex: true, DataType: telem.TimestampT},
}

// partIterSwitches is the number of switches after the delete. The parts that the
// delete cuts leave the last two heads within them.
const partIterSwitches = 3

// partIterFiles returns the paths of the files in fs, less the log files, which a
// switch prepares in the background.
func partIterFiles(fs xfs.FS) ([]string, error) {
	var out []string
	var walk func(dir string) error
	walk = func(dir string) error {
		entries, err := fs.List(dir)
		if err != nil {
			return err
		}
		for _, e := range entries {
			name := e.Name()
			if dir != "" {
				name = dir + "/" + name
			}
			if e.IsDir() {
				if err = walk(name); err != nil {
					return err
				}
			} else if !strings.HasSuffix(name, ".log") {
				out = append(out, name)
			}
		}
		return nil
	}
	err := walk("")
	slices.Sort(out)
	return out, err
}

func partIterParts(files []string) []string {
	return slices.DeleteFunc(slices.Clone(files), func(f string) bool {
		return !strings.HasSuffix(f, ".part")
	})
}

type partIterResult struct {
	// read holds the values that the iterator read.
	read []float64
	// steps holds, for each Next after the first, whether it read data.
	steps []bool
	// final holds the files of the disk once the DB closes.
	final []string
}

// partWorkload is the workload of check 2 on its own disk, with parts at each switch.
type partWorkload struct {
	disk    *fault.FS
	clock   *timetestutil.Clock
	sizeCap telem.Size
	// watch makes each open of the database log to taken.
	watch  cesium.Option
	taken  *heads
	db     *cesium.DB
	stop   func()
	nudges int
}

// openPartWorkload writes the workload of check 2 to a new disk, and moves two switches
// past it, so that parts hold its segments.
func openPartWorkload(ctx context.Context, sizeCap telem.Size) *partWorkload {
	GinkgoHelper()
	wl := &partWorkload{
		disk:    MustSucceed(fault.New(fault.Config{})),
		clock:   timetestutil.NewClock(time.Unix(1_000_000, 0)),
		sizeCap: sizeCap,
	}
	wl.watch, wl.taken = watchHeads()
	wl.open(ctx)
	partDelWrite(ctx, wl.db, partDelTypes)
	wl.switchHead(ctx)
	wl.switchHead(ctx)
	_, parts := partedNewest(wl.disk)
	Expect(parts).To(BeNumerically(">", 0), "parts after two switches")
	Expect(partDelRead(ctx, wl.db)).To(Equal(partDelValues(telem.TimeRange{})))
	return wl
}

func (wl *partWorkload) open(ctx context.Context) {
	GinkgoHelper()
	wl.db = MustSucceed(partDelOpen(ctx, wl.disk, wl.clock, wl.sizeCap, wl.watch))
	wl.stop = StartRun(wl.db.Run)
}

func (wl *partWorkload) close(ctx context.Context) {
	GinkgoHelper()
	wl.stop()
	Expect(wl.db.Close(ctx)).To(Succeed())
}

func (wl *partWorkload) reopen(ctx context.Context) {
	GinkgoHelper()
	wl.close(ctx)
	wl.open(ctx)
}

// nudge commits one sample to partDelNudge, so that the live log holds an entry.
func (wl *partWorkload) nudge(ctx context.Context) {
	GinkgoHelper()
	wl.nudges++
	stamp := telem.TimeStamp(10_000+wl.nudges) * telem.SecondTS
	fr := telem.UnaryFrame(partDelNudge, telem.NewSeries([]telem.TimeStamp{stamp}))
	Expect(commitOn(ctx, wl.db, partDelNudge, stamp, partDelTypes, fr)).To(Succeed())
}

// switchHead moves the workload to its next head.
func (wl *partWorkload) switchHead(ctx context.Context) {
	GinkgoHelper()
	partDelSwitch(wl.taken, wl.clock, func() { wl.nudge(ctx) })
}

// barrier returns once the state applies the part tags of the last switch, since a
// writer open queues behind them.
func (wl *partWorkload) barrier(ctx context.Context) {
	GinkgoHelper()
	w := MustSucceed(wl.db.OpenWriter(ctx, cesium.WriterConfig{
		Channels: []cesium.ChannelKey{partDelNudge},
		Clock:    partDelNudge,
		Start:    20_000 * telem.SecondTS,
		Types:    partDelTypes,
	}))
	Expect(w.Close(ctx)).To(Succeed())
}

// partIterRun opens the workload, deletes cut from it, and moves partIterSwitches
// switches past the delete. When twin holds the final files of a run with no iterator,
// an iterator reads the first commit before the delete. While it is idle after the
// switches, it waits until the disk holds no part that twin lacks, then reads a step
// for each later commit and closes before the DB.
func partIterRun(
	ctx context.Context,
	sizeCap telem.Size,
	cut telem.TimeRange,
	twin []string,
) partIterResult {
	GinkgoHelper()
	var res partIterResult
	wl := openPartWorkload(ctx, sizeCap)
	keys := []cesium.ChannelKey{partDelIndex, partDelData}
	held := twin != nil
	var iter *cesium.Iterator
	readNext := func() bool {
		GinkgoHelper()
		if !iter.Next(ctx, 100*telem.Second) {
			return false
		}
		for _, s := range iter.Value().Get(partDelData).Series {
			res.read = append(res.read, s.Unmarshal[float64]()...)
		}
		return true
	}
	if held {
		iter = MustSucceed(wl.db.OpenIterator(cesium.IteratorConfig{
			Channels: keys,
			Bounds:   telem.TimeRangeMax,
		}))
		Expect(iter.SeekFirst(ctx)).To(BeTrue())
		Expect(readNext()).To(BeTrue())
	}
	Expect(wl.db.DeleteTimeRange(ctx, keys, nil, cut)).To(Succeed())
	for range partIterSwitches {
		wl.switchHead(ctx)
	}
	wl.barrier(ctx)
	Expect(partDelRead(ctx, wl.db)).To(Equal(partDelValues(cut)))
	if held {
		Eventually(func() ([]string, error) {
			files, err := partIterFiles(wl.disk)
			return slices.DeleteFunc(partIterParts(files), func(p string) bool {
				return slices.Contains(twin, p)
			}), err
		}).Should(BeEmpty(), "parts that only the idle iterator keeps")
		for range partDelCommits - 1 {
			res.steps = append(res.steps, readNext())
		}
		Expect(iter.Error()).To(Succeed())
		Expect(iter.Close()).To(Succeed())
	}
	wl.close(ctx)
	res.final = MustSucceed(partIterFiles(wl.disk))
	return res
}

var _ = Describe("Part keep", func() {
	It("Should read a part that a rewrite and a switch drop during a seek that holds "+
		"its tags, remove the part once the seek ends while the read stays open, and "+
		"read on from the part that holds the live record",
		func(ctx SpecContext) {
			disk := fstestutil.Intercept(xfs.NewMem())
			clock := timetestutil.NewClock(time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC))
			watch, taken := watchHeads()
			db := mustOpenParted(ctx, disk, clock, watch)
			chs := withIndex(1, 2, telem.Int64T)
			stamps := []telem.TimeStamp{telem.SecondTS, 2 * telem.SecondTS}
			Expect(write(ctx, db, telem.SecondTS, telem.MultiFrame(
				[]cesium.ChannelKey{1, 2},
				[]telem.Series{telem.NewSeries(stamps), telem.NewSeriesV[int64](1, 2)},
			), chs...)).To(Succeed())
			// Part 1 holds the records of both keys.
			switchTwice(clock, taken)
			const part = "0000000000000001.part"
			Expect(disk.Exists(part)).To(BeTrue())
			// The state forgets the segments on a step after the head, so wait until a
			// read needs part 1. The failed open leaves nothing in the part cache.
			Expect(disk.Rename(part, "held")).To(Succeed())
			Eventually(func() error {
				_, err := db.Read(ctx, telem.TimeRangeMax, 1)
				return err
			}).Should(MatchError(place.ErrCorrupt))
			Expect(disk.Rename("held", part)).To(Succeed())
			type seek struct {
				iter  *cesium.Iterator
				found bool
			}
			sought := make(chan seek, 1)
			gate := disk.Hold(nth(1, at(".part", fstestutil.OpOpen)))
			go func() {
				defer GinkgoRecover()
				iter := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
					Bounds:   telem.TimeRangeMax,
					Channels: []cesium.ChannelKey{1},
				}))
				sought <- seek{iter: iter, found: iter.SeekFirst(ctx)}
			}()
			Eventually(gate.Held).Should(BeClosed())
			// The delete leaves part 1 half dead, so switch 4 writes its live record to
			// part 2, and switch 5 leaves part 1 out of both live heads. A log switches
			// only when it holds an entry, so a write to key 3 fills log 4.
			Expect(db.DeleteTimeRange(
				ctx,
				[]cesium.ChannelKey{2},
				nil,
				telem.TimeRangeMax,
			)).To(Succeed())
			clock.Advance(25 * time.Hour)
			taken.await(4)
			chs = append(chs, testutil.Channel{
				Key:      3,
				IsIndex:  true,
				DataType: telem.TimestampT,
			})
			Expect(write(ctx, db, 3*telem.SecondTS, telem.UnaryFrame(
				cesium.ChannelKey(3),
				telem.NewSeries([]telem.TimeStamp{3 * telem.SecondTS}),
			), chs...)).To(Succeed())
			clock.Advance(25 * time.Hour)
			taken.await(5)
			Expect(disk.Exists("0000000000000002.part")).To(BeTrue())
			Expect(disk.Exists(part)).To(BeTrue())
			gate.Release()
			var held seek
			Eventually(sought).Should(Receive(&held))
			Expect(held.found).To(BeTrue())
			iter := held.iter
			Eventually(func() (bool, error) { return disk.Exists(part) }).
				Should(BeFalse())
			var got []telem.Series
			for iter.Next(ctx, cesium.AutoSpan) {
				got = append(got, iter.Value().Get(1).Series...)
			}
			Expect(iter.Error()).To(Succeed())
			Expect(got).To(ConsistOf(MatchSeriesDataV(stamps...)))
			Expect(iter.Close()).To(Succeed())
		})

	It("Should keep a part while the older head names it, and remove it once a switch "+
		"leaves it out of both live heads while an idle read stays open", func(
		ctx SpecContext,
	) {
		mem := xfs.NewMem()
		clock := timetestutil.NewClock(time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC))
		watch, taken := watchHeads()
		db := mustOpenParted(ctx, mem, clock, watch)
		chs := withIndex(1, 2, telem.Int64T)
		stamps := []telem.TimeStamp{telem.SecondTS, 2 * telem.SecondTS}
		Expect(write(ctx, db, telem.SecondTS, telem.MultiFrame(
			[]cesium.ChannelKey{1, 2},
			[]telem.Series{telem.NewSeries(stamps), telem.NewSeriesV[int64](1, 2)},
		), chs...)).To(Succeed())
		// Part 1 holds the records of both keys.
		switchTwice(clock, taken)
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
			nil,
			telem.TimeRangeMax,
		)).To(Succeed())
		clock.Advance(25 * time.Hour)
		taken.await(4)
		Expect(mem.Exists("0000000000000002.part")).To(BeTrue())
		Expect(mem.Exists(part)).To(BeTrue())
		chs = append(chs, testutil.Channel{
			Key:      3,
			IsIndex:  true,
			DataType: telem.TimestampT,
		})
		Expect(write(ctx, db, 3*telem.SecondTS, telem.UnaryFrame(
			cesium.ChannelKey(3),
			telem.NewSeries([]telem.TimeStamp{3 * telem.SecondTS}),
		), chs...)).To(Succeed())
		clock.Advance(25 * time.Hour)
		taken.await(5)
		Eventually(func() (bool, error) { return mem.Exists(part) }).Should(BeFalse())
		Expect(iter.Next(ctx, cesium.AutoSpan)).To(BeTrue())
		Expect(iter.Value().Get(1).Series).To(ConsistOf(MatchSeriesDataV(stamps...)))
		frame := MustSucceed(db.Read(ctx, telem.TimeRangeMax, 1))
		Expect(frame.Get(1).Series).To(ConsistOf(MatchSeriesDataV(stamps...)))
	})

	It("Should read every sample of a data key with its stamps after a switch "+
		"removes the part of its clock between two calls", func(ctx SpecContext) {
		mem := xfs.NewMem()
		clock := timetestutil.NewClock(time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC))
		watch, taken := watchHeads()
		db := mustOpenParted(ctx, mem, clock, watch)
		chs := append(
			withIndex(1, 2, telem.Int64T),
			testutil.Channel{Key: 4, Index: 1, DataType: telem.Int64T},
			testutil.Channel{Key: 5, Index: 1, DataType: telem.Int64T},
		)
		stamps := []telem.TimeStamp{telem.SecondTS, 2 * telem.SecondTS}
		Expect(write(ctx, db, telem.SecondTS, telem.MultiFrame(
			[]cesium.ChannelKey{1, 2, 4, 5},
			[]telem.Series{
				telem.NewSeries(stamps),
				telem.NewSeriesV[int64](1, 2),
				telem.NewSeriesV[int64](3, 4),
				telem.NewSeriesV[int64](5, 6),
			},
		), chs...)).To(Succeed())
		// Part 1 holds the records of the clock and of the three data keys.
		switchTwice(clock, taken)
		const part = "0000000000000001.part"
		Expect(mem.Exists(part)).To(BeTrue())
		iter := MustOpen(db.OpenIterator(cesium.IteratorConfig{
			Bounds:   telem.TimeRangeMax,
			Channels: []cesium.ChannelKey{2},
		}))
		Expect(iter.SeekFirst(ctx)).To(BeTrue())
		Expect(iter.Next(ctx, telem.Second)).To(BeTrue())
		first := iter.Value().Get(2).Series
		Expect(first).To(ConsistOf(MatchSeriesDataV[int64](1)))
		Expect(first[0].TimeRange).To(Equal(telem.SecondTS.SpanRange(telem.Second)))
		// The delete leaves part 1 half dead, so switch 4 writes the live records of
		// the clock and key 2 to part 2, and switch 5 leaves part 1 out of both live
		// heads. A log switches only when it holds an entry, so a write to key 3 fills
		// log 4.
		Expect(db.DeleteTimeRange(
			ctx,
			[]cesium.ChannelKey{4, 5},
			nil,
			telem.TimeRangeMax,
		)).To(Succeed())
		clock.Advance(25 * time.Hour)
		taken.await(4)
		Expect(mem.Exists("0000000000000002.part")).To(BeTrue())
		chs = append(chs, testutil.Channel{
			Key:      3,
			IsIndex:  true,
			DataType: telem.TimestampT,
		})
		Expect(write(ctx, db, 3*telem.SecondTS, telem.UnaryFrame(
			cesium.ChannelKey(3),
			telem.NewSeries([]telem.TimeStamp{3 * telem.SecondTS}),
		), chs...)).To(Succeed())
		clock.Advance(25 * time.Hour)
		taken.await(5)
		Eventually(func() (bool, error) { return mem.Exists(part) }).Should(BeFalse())
		Expect(iter.Next(ctx, telem.Second)).To(BeTrue())
		second := iter.Value().Get(2).Series
		Expect(second).To(ConsistOf(MatchSeriesDataV[int64](2)))
		Expect(second[0].TimeRange).To(
			Equal((2 * telem.SecondTS).Range(2*telem.SecondTS + 1)),
		)
		Expect(iter.Next(ctx, telem.Second)).To(BeFalse())
		Expect(iter.Error()).To(Succeed())
	})
})

var _ = Describe("Deletes over parts", func() {
	var (
		mem   xfs.FS
		clock *timetestutil.Clock
		watch cesium.Option
		taken *heads
		db    *cesium.DB
		stop  func()
		want  []int64
	)
	open := func(ctx context.Context) {
		GinkgoHelper()
		db = openParted(ctx, mem, clock, watch)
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
		mem = xfs.NewMem()
		clock = timetestutil.NewClock(time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC))
		watch, taken = watchHeads()
		open(ctx)
		stop = StartRun(db.Run)
		DeferCleanup(func(ctx SpecContext) {
			stop()
			Expect(db.Close(ctx)).To(Succeed())
		})
		chs := withIndex(1, 2, telem.Int64T)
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
			), chs...)).To(Succeed())
		}
		Expect(sizes()).To(Equal([2]telem.Size{240, 240}))
		switchTwice(clock, taken)
		Expect(mem.Exists("0000000000000001.part")).To(BeTrue())
		Expect(lo.CountBy(MustSucceed(mem.List("2")), func(info xfs.FileInfo) bool {
			return strings.HasSuffix(info.Name(), ".seg")
		})).To(Equal(3))
		Expect(sizes()).To(Equal([2]telem.Size{240, 240}))
		// Samples 4 to 23 sit at seconds 5 to 24, across all three parted segments.
		Expect(db.DeleteTimeRange(ctx, []cesium.ChannelKey{2}, nil, telem.TimeRange{
			Start: 5 * telem.SecondTS,
			End:   25 * telem.SecondTS,
		})).To(Succeed())
		want = append(slices.Clone(values[:4]), values[24:]...)
		left(ctx)
	})

	It("Should read and size what a delete in parts leaves across the switch that "+
		"folds its kills and a reopen, before and after Run", func(ctx SpecContext) {
		clock.Advance(25 * time.Hour)
		taken.await(4)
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
			mem := xfs.NewMem()
			clock := timetestutil.NewClock(time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC))
			watch, taken := watchHeads()
			var (
				mu       sync.Mutex
				reported []error
			)
			open := func() (*cesium.DB, func()) {
				GinkgoHelper()
				db := openParted(ctx, mem, clock,
					watch,
					cesium.WithErrorHandler(func(err error) {
						mu.Lock()
						defer mu.Unlock()
						reported = append(reported, err)
					}),
				)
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
			chs := []testutil.Channel{
				{Key: 1, IsIndex: true, DataType: telem.TimestampT},
				{Key: 2, IsIndex: true, DataType: telem.TimestampT},
			}
			stamps := []telem.TimeStamp{telem.SecondTS, 2 * telem.SecondTS}
			Expect(write(ctx, db, telem.SecondTS, telem.MultiFrame(
				[]cesium.ChannelKey{1, 2},
				[]telem.Series{telem.NewSeries(stamps), telem.NewSeries(stamps)},
			), chs...)).To(Succeed())
			// Part 1 holds the records of both keys.
			switchTwice(clock, taken)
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
				Expect(iter.Next(ctx, cesium.AutoSpan)).To(BeFalse())
				Expect(iter.Error()).To(MatchError(cesium.ErrChannelNotFound))
				Expect(iter.Close()).To(MatchError(cesium.ErrChannelNotFound))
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
			), chs...)).To(Succeed())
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
			Expect(db.Keys()).ToNot(ContainElement(
				HaveField("Key", cesium.ChannelKey(2)),
			))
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
		mem    xfs.FS
		clock  *timetestutil.Clock
		watch  cesium.Option
		taken  *heads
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
		), testutil.Channel{Key: key, IsIndex: true, DataType: telem.TimestampT})).
			To(Succeed())
	}
	switchTo := func(generation uint64) {
		GinkgoHelper()
		clock.Advance(25 * time.Hour)
		taken.await(generation)
	}
	BeforeEach(func(ctx SpecContext) {
		mem, faults, removed = xfs.NewMem(), make(chan error, 4), &atomic.Bool{}
		removed.Store(true)
		clock = timetestutil.NewClock(time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC))
		watch, taken = watchHeads()
		db = openParted(ctx, failRemoveOnceFS{
			FS: mem, name: partFile, err: fstestutil.ErrFault, failed: removed,
		}, clock,
			watch,
			cesium.WithChunkSize(2),
			cesium.WithErrorHandler(func(err error) { faults <- err }),
		)
		stop = StartRun(db.Run)
		DeferCleanup(func(ctx SpecContext) {
			stop()
			Expect(db.Close(ctx)).To(Succeed())
		})
		for _, key := range []cesium.ChannelKey{1, 2} {
			writeAt(ctx, key, stamps...)
		}
		switchTwice(clock, taken)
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
		Expect(iter.SeekFirst(ctx)).To(BeTrue())
	})
	// drop deletes key 2. The delete leaves part 1 half dead, so switch 4 writes the
	// record of key 1 to part 2, and switch 5 drops part 1. A log switches only when it
	// holds an entry, so writes to key 1 fill logs 4 and 5. The step of switch 6 comes
	// after the drop of switch 5.
	drop := func(ctx SpecContext) {
		GinkgoHelper()
		deleteKeys(db, 2)
		switchTo(4)
		writeAt(ctx, 1, 5*telem.SecondTS)
		switchTo(5)
		writeAt(ctx, 1, 6*telem.SecondTS)
		switchTo(6)
	}

	It("Should read every sample of a key that a Delete takes during a call while "+
		"two switches drop the part that its load names, and remove the part once the "+
		"call ends", func(ctx SpecContext) {
		var (
			got   []telem.Series
			calls int
		)
		Expect(iter.NextChunks(ctx, telem.TimeSpanMax, func(fr cesium.Frame) error {
			got = append(got, fr.Get(2).Series...)
			if calls++; calls == 1 {
				drop(ctx)
				Expect(mem.Exists(partFile)).To(BeTrue())
			}
			return nil
		})).To(BeTrue())
		Expect(iter.Error()).To(Succeed())
		Expect(calls).To(BeNumerically(">", 1))
		Expect(got).To(ConsistOf(
			MatchSeriesDataV(stamps...),
			MatchSeriesDataV(10*telem.SecondTS),
		))
		Eventually(func() (bool, error) { return mem.Exists(partFile) }).
			Should(BeFalse())
		Expect(iter.SeekFirst(ctx)).To(BeFalse())
		Expect(iter.Close()).To(MatchError(cesium.ErrChannelNotFound))
		Expect(faults).ToNot(Receive())
	})

	It("Should remove a part that a switch drops while an idle read of a deleted key "+
		"stays open, and read a key without it", func(ctx SpecContext) {
		drop(ctx)
		Eventually(func() (bool, error) { return mem.Exists(partFile) }).
			Should(BeFalse())
		Expect(iter.Close()).To(Succeed())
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
				drop(ctx)
				Expect(iter.Close()).To(Succeed())
				Eventually(faults).Should(Receive(SatisfyAll(
					MatchError(fstestutil.ErrFault),
					MatchError(ContainSubstring(
						"failed to remove a part that a switch dropped",
					)),
					beMarked(cesium.ErrCleanFailed),
				)))
				Expect(mem.Exists(partFile)).To(BeTrue())
				stop()
				Expect(db.Close(ctx)).To(Succeed())
				again := DeferCloseContext(
					openDBOnFS(ctx, mem),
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

var _ = Describe("Forgotten segments", func() {
	var r *partRoot
	BeforeEach(func(ctx SpecContext) { r = createPartRoot(ctx) })

	It("Should read whole after a reopen and after later switches", func(
		ctx SpecContext,
	) {
		files := r.segments("1", "2", "3")
		Expect(r.read(ctx)).To(Equal([]int64{10, 11, 12}))
		r.reopen(ctx)
		Expect(r.read(ctx)).To(Equal([]int64{10, 11, 12}))
		r.switchLog(ctx)
		Expect(r.read(ctx)).To(Equal([]int64{10, 11, 12}))
		Expect(r.segments("1", "2", "3")).To(Equal(files))
	})

	It("Should lose the samples of a delete, before and after a switch and a reopen",
		func(ctx SpecContext) {
			Expect(r.delete(ctx, 11, 12)).To(Succeed())
			Expect(r.read(ctx)).To(Equal([]int64{10, 12}))
			r.reopen(ctx)
			Expect(r.read(ctx)).To(Equal([]int64{10, 12}))
			r.switchLog(ctx)
			Expect(r.read(ctx)).To(Equal([]int64{10, 12}))
			Expect(r.delete(ctx, 0, 100)).To(Succeed())
			Expect(r.read(ctx)).To(BeEmpty())
			r.switchLog(ctx)
			r.reopen(ctx)
			Expect(r.read(ctx)).To(BeEmpty())
		})

	It(
		"Should replay two deletes, and a write between them, over a record that only a "+
			"part holds, after the process was killed",
		func(ctx SpecContext) {
			Expect(r.write(ctx, 20, 21, 22, 23, 24)).To(Succeed())
			switchTwice(r.clock, r.taken)
			Expect(r.delete(ctx, 22, 23)).To(Succeed())
			Expect(r.write(ctx, 22)).To(Succeed())
			Expect(r.delete(ctx, 21, 24)).To(Succeed())
			left := []int64{10, 11, 12, 20, 24}
			Expect(r.read(ctx)).To(Equal(left))
			size := r.size()
			r.kill(ctx)
			Expect(r.read(ctx)).To(Equal(left))
			Expect(r.size()).To(Equal(size))
			for _, second := range []int64{20, 24} {
				Expect(r.write(ctx, second)).To(MatchError(state.ErrWriteConflict))
			}
			Expect(r.write(ctx, 21, 22, 23)).To(Succeed())
			Expect(r.read(ctx)).To(Equal([]int64{10, 11, 12, 20, 21, 22, 23, 24}))
			Expect(r.failures()).To(BeEmpty())
		},
	)

	DescribeTable(
		"Should refuse a write over the samples that stay, and take one in a gap",
		func(ctx SpecContext, between func(context.Context)) {
			Expect(r.delete(ctx, 11, 12)).To(Succeed())
			between(ctx)
			for _, second := range []int64{10, 12} {
				Expect(r.write(ctx, second)).To(MatchError(state.ErrWriteConflict))
			}
			Expect(r.write(ctx, 11)).To(Succeed())
			Expect(r.read(ctx)).To(Equal([]int64{10, 11, 12}))
		},
		Entry("at once", func(context.Context) {}),
		Entry("after a switch", func(ctx context.Context) { r.switchLog(ctx) }),
		Entry("after a reopen", func(ctx context.Context) { r.reopen(ctx) }),
		Entry("after a switch and a reopen", func(ctx context.Context) {
			r.switchLog(ctx)
			r.reopen(ctx)
		}),
	)

	DescribeTable(
		"Should read no part for a write after the last sample of its channels, also "+
			"when another channel of the part ends far ahead",
		func(
			ctx SpecContext,
			before func(context.Context),
			kept []int64,
			second int64,
		) {
			before(ctx)
			r.fail(".part")
			Expect(r.write(ctx, second)).To(Succeed())
			r.fail("")
			Expect(r.read(ctx)).To(Equal(append(kept, second)))
		},
		Entry("at once", func(context.Context) {}, []int64{10, 11, 12}, int64(13)),
		Entry(
			"after a reopen",
			func(ctx context.Context) { r.reopen(ctx) },
			[]int64{10, 11, 12},
			int64(13),
		),
		Entry(
			"after a delete of the last sample",
			func(ctx context.Context) { Expect(r.delete(ctx, 12, 13)).To(Succeed()) },
			[]int64{10, 11},
			int64(12),
		),
		Entry(
			"after a delete of the last sample, a switch, and a reopen",
			func(ctx context.Context) {
				Expect(r.delete(ctx, 12, 13)).To(Succeed())
				r.switchLog(ctx)
				r.reopen(ctx)
			},
			[]int64{10, 11},
			int64(12),
		),
	)

	It("Should refuse a delete of stamps that samples in the part use, also after a "+
		"reopen, and take it once the samples are gone", func(ctx SpecContext) {
		second := (11 * telem.SecondTS).Range(12 * telem.SecondTS)
		deleteStamp := func() error {
			return r.db.DeleteTimeRange(ctx, []cesium.ChannelKey{1}, nil, second)
		}
		refused := MatchError(ContainSubstring("channel <2>: needs these timestamps"))
		Expect(deleteStamp()).To(refused)
		r.reopen(ctx)
		Expect(deleteStamp()).To(refused)
		Expect(r.read(ctx)).To(Equal([]int64{10, 11, 12}))
		Expect(
			r.db.DeleteTimeRange(ctx, []cesium.ChannelKey{2}, nil, second),
		).To(Succeed())
		Expect(deleteStamp()).To(Succeed())
		Expect(r.read(ctx)).To(Equal([]int64{10, 12}))
	})

	// deleteAhead writes a sample far after the others and deletes it from a part.
	deleteAhead := func(ctx context.Context) {
		GinkgoHelper()
		Expect(r.write(ctx, 100)).To(Succeed())
		r.switchLog(ctx)
		Expect(r.delete(ctx, 50, 101)).To(Succeed())
	}

	DescribeTable(
		"Should report a change of the history for a write before the stored "+
			"samples, and none for one after them",
		func(ctx SpecContext, prepare func(ctx context.Context)) {
			prepare(ctx)
			changes := observeHistory(r.db)
			Expect(r.write(ctx, 13)).To(Succeed())
			Expect(changes).To(BeEmpty())
			Expect(r.write(ctx, 5)).To(Succeed())
			Expect(changes).To(HaveLen(2))
			Expect(changes).To(Receive(HaveField("Key", BeEquivalentTo(1))))
			Expect(changes).To(Receive(HaveField("Key", BeEquivalentTo(2))))
			Expect(r.read(ctx)).To(Equal([]int64{5, 10, 11, 12, 13}))
		},
		Entry("with no delete", func(context.Context) {}),
		Entry("before the start of a delete far ahead", deleteAhead),
		Entry("before a delete far ahead and a switch", func(ctx context.Context) {
			deleteAhead(ctx)
			r.switchLog(ctx)
		}),
		Entry("before a delete far ahead, a switch, and a reopen",
			func(ctx context.Context) {
				deleteAhead(ctx)
				r.switchLog(ctx)
				r.reopen(ctx)
			}),
	)

	It("Should remove the directory of a deleted channel while an idle read of it "+
		"stays open, and fail the next call of the read", func(ctx SpecContext) {
		iter := MustSucceed(r.db.OpenIterator(cesium.IteratorConfig{
			Bounds:   telem.TimeRangeMax,
			Channels: []cesium.ChannelKey{2},
		}))
		Expect(iter.SeekFirst(ctx)).To(BeTrue())
		deleteKeys(r.db, 2)
		Eventually(func() (bool, error) { return r.Exists("2") }).Should(BeFalse())
		Expect(iter.Next(ctx, cesium.AutoSpan)).To(BeFalse())
		Expect(iter.Close()).To(MatchError(cesium.ErrChannelNotFound))
	})

	It("Should count their bytes after a switch, a reopen, and a delete", func(
		ctx SpecContext,
	) {
		// Seven samples of 8 B: three of each of channels 1 and 2, and one of channel
		// 3.
		Expect(r.size()).To(Equal(telem.Size(56)))
		r.reopen(ctx)
		Expect(r.size()).To(Equal(telem.Size(56)))
		r.switchLog(ctx)
		Expect(r.size()).To(Equal(telem.Size(56)))
		Expect(r.delete(ctx, 11, 12)).To(Succeed())
		Expect(r.size()).To(Equal(telem.Size(40)))
		r.switchLog(ctx)
		Expect(r.size()).To(Equal(telem.Size(40)))
		r.reopen(ctx)
		Expect(r.size()).To(Equal(telem.Size(40)))
	})

	It("Should place the samples of a later channel on their stamps", func(
		ctx SpecContext,
	) {
		chs := withIndex(1, 4, telem.Int64T)
		late := telem.UnaryFrame(cesium.ChannelKey(4), telem.NewSeriesV[int64](1, 2))
		Expect(write(ctx, r.db, 11*telem.SecondTS, late, chs...)).To(Succeed())
		fr := MustSucceed(r.db.Read(ctx, telem.TimeRangeMax, 1, 4))
		Expect(fr.Get(4).Series).To(ConsistOf(MatchSeriesDataV[int64](1, 2)))
		Expect(write(ctx, r.db, 13*telem.SecondTS, late, chs...)).To(SatisfyAll(
			MatchError(index.ErrDiscontinuous),
			MatchError(ContainSubstring("channel <4>: clock <1>:")),
		))
		Expect(r.failures()).To(BeEmpty())
		after := MustSucceed(r.db.Read(ctx, telem.TimeRangeMax, 1, 4))
		Expect(after.Get(4).Series).To(Equal(fr.Get(4).Series))
	})

	It("Should keep the files of a deleted clock and of its only user, a channel "+
		"whose records a part holds, until a delete of the user",
		func(ctx SpecContext) {
			r.close(ctx)
			files := r.segments("1", "2")
			r.open(ctx)
			Expect(r.failures()).To(BeEmpty())
			// The removal takes the keys in order, so it left key 1 before key 3 goes.
			Expect(r.db.Delete([]cesium.ChannelKey{1, 3})).To(Succeed())
			Eventually(r.Exists).WithArguments("3").Should(BeFalse())
			Expect(r.segments("1", "2")).To(Equal(files))
			Expect(r.db.Delete([]cesium.ChannelKey{2})).To(Succeed())
			Eventually(r.Exists).WithArguments("2").Should(BeFalse())
			Eventually(r.Exists).WithArguments("1").Should(BeFalse())
		})
})

var _ = Describe("Check: a delete over parted segments that a switch meets", func() {
	DescribeTable("Should delete from a clock whose first part comes while the delete "+
		"loads the records of another key",
		func(ctx SpecContext, at, switches int, emptied bool) {
			r := newPartLoadRun(ctx, 1)
			partSwitchCommit(
				ctx, r.db, partLoadSpan(100, 20), partDelIndex, partDelData,
			)
			r.switchHead(ctx)
			r.switchHead(ctx)
			// The part cache of the new process holds no record.
			r.reopen(ctx)
			partSwitchCommit(ctx, r.db, partLoadSpan(100, 20), partSwitchClock)

			landed := false
			first := []cesium.ChannelKey{partDelIndex, partDelData}
			r.hook.set(at, func() {
				defer GinkgoRecover()
				landed = true
				if emptied {
					// The next switch drops the part, so the first part of the clock
					// is the only part of the head.
					Expect(
						r.db.DeleteTimeRange(ctx, first, nil, partLoadSpan(0, 1000)),
					).
						To(Succeed())
				}
				for range switches {
					r.switchHead(ctx)
				}
				r.barrier(ctx)
			}, nil)
			Expect(r.db.DeleteTimeRange(
				ctx,
				[]cesium.ChannelKey{partDelIndex, partDelData, partSwitchClock},
				nil,
				partLoadSpan(105, 10),
			)).To(Succeed())
			r.hook.set(0, nil, nil)
			Expect(landed).To(BeTrue(), "the switches land in the load of the delete")

			kept := append(partSwitchSpan(100, 105), partSwitchSpan(115, 120)...)
			other := kept
			if emptied {
				other = []int{}
			}
			expectKept := func() {
				GinkgoHelper()
				Expect(partSwitchSeconds(ctx, r.db, partSwitchClock)).To(Equal(kept))
				Expect(partSwitchSeconds(ctx, r.db, partDelIndex)).To(Equal(other))
			}
			expectKept()
			r.reopen(ctx)
			expectKept()
			r.switchHead(ctx)
			r.switchHead(ctx)
			r.reopen(ctx)
			expectKept()
			r.close(ctx)
		},
		func(at, switches int, emptied bool) string {
			return fmt.Sprintf(
				"part call %d, %d switches, other key emptied: %t",
				at, switches, emptied,
			)
		},
		Entry(nil, 0, 1, true),
		Entry(nil, 0, 2, true),
		Entry(nil, 1, 1, true),
		Entry(nil, 0, 1, false),
		Entry(nil, 1, 1, false),
		Entry(nil, 1, 2, false),
	)

	DescribeTable("Should remove a clock and its many data channels when a switch "+
		"meets the search for the users of the clock, and let their keys start again",
		func(ctx SpecContext, at, switches int, fresh bool) {
			const channels = 40
			r := newPartLoadRun(ctx, 1)
			keys := make([]cesium.ChannelKey, 0, 1+channels)
			keys = append(keys, partSwitchClock)
			for i := range cesium.ChannelKey(channels) {
				keys = append(keys, 100+i)
			}
			// Each part holds records of the clock and of a quarter of the channels.
			for i := range 4 {
				data := keys[1+i*channels/4 : 1+(i+1)*channels/4]
				partSwitchCommit(
					ctx, r.db, partLoadSpan(100+20*i, 10), partSwitchClock, data...,
				)
				r.switchHead(ctx)
			}
			r.switchHead(ctx)
			parts := func() []string {
				GinkgoHelper()
				return slices.DeleteFunc(
					MustSucceed(partIterFiles(r.disk)),
					func(f string) bool { return !strings.HasSuffix(f, ".part") },
				)
			}
			before := parts()
			if fresh {
				// A write reads the newest part record of the clock to tell that it
				// stores its own stamps, so it comes before the reopen that empties
				// the part cache.
				partSwitchCommit(
					ctx, r.db, partLoadSpan(500, 10), partSwitchClock, keys[1:]...,
				)
			}
			r.reopen(ctx)
			Expect(parts()).To(Equal(before), "the records of the write stay in memory")

			landed := make(chan struct{})
			r.hook.set(at, func() {
				defer GinkgoRecover()
				defer close(landed)
				for range switches {
					r.switchHead(ctx)
				}
				r.barrier(ctx)
			}, nil)
			Expect(r.db.Delete(keys)).To(Succeed())
			select {
			case <-landed:
			case <-time.After(5 * time.Second):
				Fail("the removal of the channels reads no part")
			}
			r.hook.set(0, nil, nil)
			removed := func(g Gomega) {
				for _, key := range keys {
					dir := strconv.Itoa(int(key))
					g.Expect(r.disk.Exists(dir)).To(BeFalse(), dir)
				}
			}
			Eventually(removed).WithContext(ctx).WithTimeout(10 * time.Second).
				Should(Succeed())

			expectNew := func() {
				GinkgoHelper()
				for _, key := range []cesium.ChannelKey{keys[1], keys[channels]} {
					fr := MustSucceed(r.db.Read(ctx, telem.TimeRangeMax, key))
					got := make([]float64, 0, 3)
					for _, s := range fr.Get(key).Series {
						got = append(got, s.Unmarshal[float64]()...)
					}
					Expect(got).To(Equal([]float64{900, 901, 902}), "key %d", key)
				}
				Expect(partSwitchSeconds(ctx, r.db, partSwitchClock)).
					To(Equal(partSwitchSpan(900, 903)))
			}
			r.reopen(ctx)
			partSwitchCommit(
				ctx, r.db, partLoadSpan(900, 3), partSwitchClock, keys[1:]...,
			)
			expectNew()
			for range 3 {
				r.switchHead(ctx)
			}
			r.reopen(ctx)
			expectNew()
			r.close(ctx)
			// Four parts held the records of the channels, beside one other record
			// each.
			after := parts()
			gone := slices.DeleteFunc(before, func(f string) bool {
				return slices.Contains(after, f)
			})
			Expect(len(gone)).To(BeNumerically(">=", 4), "parts that a switch let go")
		},
		func(at, switches int, fresh bool) string {
			return fmt.Sprintf(
				"part call %d, %d switches, records in memory: %t",
				at, switches, fresh,
			)
		},
		Entry(nil, 0, 1, false),
		Entry(nil, 1, 1, false),
		Entry(nil, 2, 2, false),
		Entry(nil, 0, 1, true),
		Entry(nil, 1, 2, true),
	)
})

var _ = Describe("Check: an iterator over parted segments across a delete", func() {
	DescribeTable(
		"Should read the state of the delete at each step after it, keep no part "+
			"while idle, and leave the files of a DB that no iterator read once it closes",
		func(ctx SpecContext, sizeCap telem.Size) {
			// The delete trims the tail of commit 1 and the head of commit 4, and takes
			// out commits 2 and 3.
			cut := telem.NewRangeSeconds(205, 505)
			twin := partIterRun(ctx, sizeCap, cut, nil)
			res := partIterRun(ctx, sizeCap, cut, twin.final)
			Expect(res.read).To(Equal(partDelValues(cut)))
			Expect(res.steps).To(
				Equal([]bool{true, false, false, true, true}),
				"a step for each commit after the first, with data where the delete "+
					"left some",
			)
			Expect(res.final).To(Equal(twin.final))
		},
		Entry("segments of three commits", 200*telem.Byte),
		Entry("a segment for each commit", 1*telem.Byte),
	)
})
