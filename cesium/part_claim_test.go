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
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/checkpoint"
	"github.com/synnaxlabs/cesium/internal/place"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/io/fs"
	fstestutil "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
	"github.com/synnaxlabs/x/validate"
)

const (
	// partStampsSize is the number of samples of each commit of the clock.
	partStampsSize = 10
	// partStampsFirst is the first of the data keys that each take one write.
	partStampsFirst cesium.ChannelKey = 100
)

// partStampsClock commits the clock five times and returns the seconds that it holds.
// It moves two switches past the first three commits, so a part holds at least the
// first two while the live log holds the rest. With domains, each commit has a domain
// of its own, 10 s after the one before it. Without, one writer makes them all in one
// domain with no gap, and its last segment is open at the switches.
func partStampsClock(ctx context.Context, r *partLoadRun, domains bool) []float64 {
	GinkgoHelper()
	var (
		w     *cesium.Writer
		all   = make([]float64, 0, 5*partStampsSize)
		every = partStampsSize
		keys  = []cesium.ChannelKey{partDelIndex, partDelData}
	)
	if domains {
		every = 2 * partStampsSize
	}
	for i := range 5 {
		if i == 3 {
			partStampsSwitch(ctx, r, i)
		}
		stamps := make([]telem.TimeStamp, partStampsSize)
		values := make([]float64, partStampsSize)
		for j := range stamps {
			second := 100 + every*i + j
			stamps[j] = telem.TimeStamp(second) * telem.SecondTS
			values[j] = float64(second)
		}
		if w == nil {
			w = MustSucceed(r.db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: keys,
				Clock:    partDelIndex,
				Start:    stamps[0],
				Types:    partDelTypes,
			}))
		}
		MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
			telem.NewSeries(stamps), telem.NewSeries(values),
		}), nil))
		MustSucceed2(w.Commit(ctx, nil))
		all = append(all, values...)
		if domains || i == 4 {
			Expect(w.Close(ctx)).To(Succeed())
			w = nil
		}
	}
	found := set.New[uint32]()
	fr := MustSucceed(r.db.Read(ctx, telem.TimeRangeMax, partDelIndex))
	for _, s := range fr.Get(partDelIndex).Series {
		found.Add(s.Alignment.DomainIndex())
	}
	want := 1
	if domains {
		want = 5
	}
	Expect(found).To(HaveLen(want), "the domains of the clock")
	return all
}

// partStampsSwitch moves the records of the first commits of the clock to a part, and
// expects that a part holds at least two of them, which the live log then lacks.
func partStampsSwitch(ctx context.Context, r *partLoadRun, commits int) {
	GinkgoHelper()
	r.switchHead(ctx)
	r.switchHead(ctx)
	r.barrier(ctx)
	head, _ := partedNewest(r.disk)
	_, snap := MustSucceed2(checkpoint.Read(r.disk, head))
	live := 0
	for _, ch := range snap.Channels {
		if ch.Key == partDelIndex {
			for range ch.All() {
				live++
			}
		}
	}
	Expect(commits-live).To(BeNumerically(">=", 2), "clock records in the part")
}

// partStampsWrite writes values, which are the seconds of stored stamps, to key against
// those stamps, and returns the samples that key then has at them.
func partStampsWrite(
	ctx context.Context,
	r *partLoadRun,
	key cesium.ChannelKey,
	values []float64,
) ([]float64, error) {
	GinkgoHelper()
	first, last := values[0], values[len(values)-1]
	w, err := r.db.OpenWriter(ctx, cesium.WriterConfig{
		Channels: []cesium.ChannelKey{key},
		Clock:    partDelIndex,
		Start:    telem.TimeStamp(first) * telem.SecondTS,
		Types: testutil.Types(
			testutil.Channel{
				Key:      partDelIndex,
				IsIndex:  true,
				DataType: telem.TimestampT,
			},
			testutil.Channel{Key: key, Index: partDelIndex, DataType: telem.Float64T},
		),
	})
	if err != nil {
		return nil, err
	}
	if _, _, err = w.Write(
		ctx, telem.UnaryFrame(key, telem.NewSeries(values)), nil,
	); err == nil {
		_, _, err = w.Commit(ctx, nil)
	}
	if err = errors.Join(err, w.Close(ctx)); err != nil {
		return nil, err
	}
	// A read that starts inside the samples shows a wrong stamp.
	half := values[len(values)/2:]
	Expect(r.values(
		ctx, key, partLoadSpan(int(half[0]), int(last-half[0])+1),
	)).To(Equal(half), "the second half of %v", values)
	return r.values(ctx, key, partLoadSpan(int(first), int(last-first)+1)), nil
}

// partGapWant returns the values of the workload less cut, with the writes that start
// at each second of added. A write of ten samples from a holds the stamps from a s to
// a+9 s, and the value of each is its stamp in seconds, negated.
func partGapWant(cut telem.TimeRange, added ...int) []float64 {
	var out []float64
	for s := range 1000 {
		stamp := telem.TimeStamp(s) * telem.SecondTS
		commit := s/100 - 1
		if commit >= 0 && commit < partDelCommits && s%100 < 10 &&
			!cut.ContainsStamp(stamp) {
			out = append(out, float64(s))
		}
		for _, a := range added {
			if s >= a && s < a+10 {
				out = append(out, -float64(s))
			}
		}
	}
	return out
}

// partGapWrite writes ten samples to the workload keys from start seconds, and commits.
func partGapWrite(ctx context.Context, db *cesium.DB, start int) error {
	stamps := make([]telem.TimeStamp, 10)
	values := make([]float64, 10)
	for j := range stamps {
		stamps[j] = telem.TimeStamp(start+j) * telem.SecondTS
		values[j] = -float64(start + j)
	}
	return commitOn(ctx, db, partDelIndex, stamps[0], partDelTypes, telem.MultiFrame(
		[]cesium.ChannelKey{partDelIndex, partDelData},
		[]telem.Series{telem.NewSeries(stamps), telem.NewSeries(values)},
	))
}

// partGapIterate reads the data key of db with an iterator in steps of chunk samples,
// forward or back, and returns the values in time order.
func partGapIterate(
	ctx context.Context,
	db *cesium.DB,
	chunk int64,
	back bool,
) []float64 {
	GinkgoHelper()
	iter := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
		Channels:      []cesium.ChannelKey{partDelIndex, partDelData},
		Bounds:        telem.TimeRangeMax,
		AutoChunkSize: chunk,
	}))
	seek, move := iter.SeekFirst, iter.Next
	if back {
		seek, move = iter.SeekLast, iter.Prev
	}
	Expect(seek(ctx)).To(BeTrue())
	var steps [][]float64
	for move(ctx, cesium.AutoSpan) {
		step := make([]float64, 0, chunk)
		for _, s := range iter.Value().Get(partDelData).Series {
			step = append(step, s.Unmarshal[float64]()...)
		}
		steps = append(steps, step)
	}
	Expect(iter.Error()).To(Succeed())
	Expect(iter.Close()).To(Succeed())
	if back {
		slices.Reverse(steps)
	}
	return slices.Concat(steps...)
}

var _ = Describe("Claims over parts", func() {
	// Part 1 holds the records of keys 1 and 2, whose samples sit at seconds 1 to 3,
	// and of key 4, whose sample sits at second 100.
	var (
		mem   *fstestutil.Interceptor
		clock *timetestutil.Clock
		watch cesium.Option
		taken *heads
		db    *cesium.DB
		errs  chan error
		stop  func()
		// chs are the channels of keys 1 to 4.
		chs = append(
			withIndex(1, 2, telem.Int64T),
			testutil.Channel{Key: 3, Index: 1, DataType: telem.Int64T},
			testutil.Channel{Key: 4, IsIndex: true, DataType: telem.TimestampT},
		)
	)
	// openAt opens a writer of keys from start on clock 1.
	openAt := func(
		ctx context.Context,
		start telem.TimeStamp,
		keys ...cesium.ChannelKey,
	) (*cesium.Writer, error) {
		return db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: keys,
			Types:    testutil.Types(chs...),
			Clock:    1,
			Start:    start,
		})
	}
	open := func(ctx context.Context) {
		GinkgoHelper()
		db = openParted(ctx, mem, clock,
			watch,
			cesium.WithErrorHandler(func(err error) { errs <- err }),
		)
		stop = StartRun(db.Run)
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
			"inside its stored data from "+
				"1970-01-01T00:00:01Z to 1970-01-01T00:00:03Z",
		)),
	)
	BeforeEach(func(ctx SpecContext) {
		mem, errs = fstestutil.Intercept(fs.NewMem()), make(chan error, 10)
		clock = timetestutil.NewClock(
			time.Date(2026, time.November, 1, 0, 0, 0, 0, time.UTC),
		)
		watch, taken = watchHeads()
		open(ctx)
		DeferCleanup(func(ctx SpecContext) {
			stop()
			Expect(db.Close(ctx)).To(Succeed())
		})
	})
	JustBeforeEach(func(ctx SpecContext) {
		Expect(write(ctx, db, telem.SecondTS, telem.MultiFrame(
			[]cesium.ChannelKey{1, 2},
			[]telem.Series{
				telem.NewSeriesSecondsTSV(1, 2, 3),
				telem.NewSeriesV[int64](10, 20, 30),
			},
		), chs...)).To(Succeed())
		Expect(write(ctx, db, 100*telem.SecondTS, telem.UnaryFrame(
			cesium.ChannelKey(4),
			telem.NewSeriesSecondsTSV(100),
		), chs...)).To(Succeed())
		switchTwice(clock, taken)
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
			gate := mem.Hold(nth(1, at(".part", fstestutil.OpOpen)))
			opened := make(chan error, 1)
			go func() {
				_, err := openAt(ctx, 2*telem.SecondTS, 1)
				opened <- err
			}()
			Eventually(gate.Held).Should(BeClosed())
			// The delete leaves one live record in part 1, so switch 4 writes it to
			// part 2, and switch 5 leaves part 1 out of both live heads. A log switches
			// only when it holds an entry, so a write to key 4 fills log 4.
			Expect(
				db.DeleteTimeRange(
					ctx,
					[]cesium.ChannelKey{2, 4},
					nil,
					telem.TimeRangeMax,
				),
			).
				To(Succeed())
			clock.Advance(25 * time.Hour)
			taken.await(4)
			Expect(write(ctx, db, 200*telem.SecondTS, telem.UnaryFrame(
				cesium.ChannelKey(4),
				telem.NewSeriesSecondsTSV(200),
			), chs...)).To(Succeed())
			clock.Advance(25 * time.Hour)
			taken.await(5)
			Consistently(func() (bool, error) { return mem.Exists(partFile) }).
				WithTimeout(100 * time.Millisecond).
				Should(BeTrue())
			gate.Release()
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
				"overlaps its stored data from "+
					"1970-01-01T00:00:01Z to 1970-01-01T00:00:03Z",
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

	DescribeTable(
		"Should check the commits of a writer that waited for a close against the "+
			"stored data of a part that fails to read",
		func(
			ctx SpecContext,
			again bool,
			at telem.TimeStamp,
			result types.GomegaMatcher,
		) {
			if again {
				stop()
				Expect(db.Close(ctx)).To(Succeed())
				open(ctx)
			}
			from := MustSucceed(openAt(ctx, 10*telem.SecondTS, 1))
			to := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels:   []cesium.ChannelKey{1},
				Types:      testutil.Types(chs...),
				Clock:      1,
				Start:      2 * telem.SecondTS,
				Inheriting: true,
			}))
			Expect(from.Close(ctx)).To(Succeed())
			MustSucceed2(to.Write(ctx, telem.UnaryFrame(
				cesium.ChannelKey(1), telem.NewSeriesSecondsTSV(at),
			), nil))
			_, _, err := to.Commit(ctx, nil)
			Expect(errors.Join(err, to.Close(ctx))).To(result)
		},
		Entry("at a stamp in the part", false, telem.TimeStamp(2),
			MatchError(place.ErrCorrupt)),
		Entry("after the part", false, telem.TimeStamp(4), Succeed()),
		Entry("at a stamp in the part, after a reopen", true, telem.TimeStamp(2),
			MatchError(place.ErrCorrupt)),
		Entry("after the part, after a reopen", true, telem.TimeStamp(4), Succeed()),
	)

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
				moved := testutil.Channel{Key: 2, Index: 4, DataType: telem.Int64T}
				// The writer refuses key 2 until the delete removes it.
				Eventually(func() error {
					return write(ctx, db, 200*telem.SecondTS, telem.MultiFrame(
						[]cesium.ChannelKey{4, 2},
						[]telem.Series{
							telem.NewSeriesSecondsTSV(200),
							telem.NewSeriesV[int64](40),
						},
					), chs[3], moved)
				}).Should(Succeed())
				Expect(db.Delete([]cesium.ChannelKey{1})).To(Succeed())
				Eventually(removed(1)).Should(BeTrue())
				Expect(removed(2)()).To(BeFalse())
			},
		)

		DescribeTable(
			"Should keep the files while a delete cannot read a part, and remove them "+
				"on the next delete, for",
			func(key cesium.ChannelKey) {
				Expect(db.Delete([]cesium.ChannelKey{key})).To(Succeed())
				Eventually(errs).Should(Receive(SatisfyAll(
					MatchError(place.ErrCorrupt),
					beMarked(cesium.ErrRemoveFailed),
				)))
				Expect(removed(key)()).To(BeFalse())
				// The channel stays refused until its delete ends.
				Expect(db.OpenIterator(cesium.IteratorConfig{
					Bounds:   telem.TimeRangeMax,
					Channels: []cesium.ChannelKey{key},
				})).Error().To(MatchError(cesium.ErrChannelNotFound))
				restore()
				Expect(db.Delete([]cesium.ChannelKey{key})).To(Succeed())
				Eventually(removed(key)).Should(BeTrue())
			},
			Entry(
				"a data channel, which the part could name as a clock",
				cesium.ChannelKey(2),
			),
			Entry("a clock, whose users the part could name", cesium.ChannelKey(4)),
		)
	})

	It("Should find the ends of a delete in the records that parts hold", func(
		ctx SpecContext,
	) {
		tr := telem.TimeRange{Start: 2 * telem.SecondTS, End: 3 * telem.SecondTS}
		Expect(db.DeleteTimeRange(ctx, []cesium.ChannelKey{2}, nil, tr)).
			To(MatchError(place.ErrCorrupt))
		restore()
		Expect(db.DeleteTimeRange(ctx, []cesium.ChannelKey{2}, nil, tr)).To(Succeed())
		Expect(MustSucceed(db.Read(ctx, telem.TimeRangeMax, 2)).Get(2).Series).
			To(ConsistOf(MatchSeriesDataV[int64](10), MatchSeriesDataV[int64](30)))
	})
})

var _ = Describe("Claims in a stretch over parts", func() {
	It("Should refuse a writer that starts in the gap after a parted segment of a "+
		"stretch", func(ctx SpecContext) {
		mem := fs.NewMem()
		clock := timetestutil.NewClock(
			time.Date(2026, time.November, 1, 0, 0, 0, 0, time.UTC),
		)
		// A cap of two samples of key 2 seals the segment of each session.
		db := mustOpenParted(ctx, mem, clock, cesium.WithFileSizeCap(32))
		awaitSwitchArmed(clock)
		chs := append(
			withIndex(1, 2, telem.UUIDT),
			testutil.Channel{Key: 3, IsIndex: true, DataType: telem.TimestampT},
		)
		keys := []cesium.ChannelKey{1, 2}
		// session writes the keys at stamps in one writer, which goes on with the
		// stretch of the session before it.
		session := func(stamps ...telem.TimeStamp) {
			GinkgoHelper()
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Types:    testutil.Types(chs...),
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
		heads := []string{"0000000000000002.head", "0000000000000003.head"}
		for i, head := range heads {
			stamp := telem.TimeStamp(100+i) * telem.SecondTS
			Expect(write(ctx, db, stamp, telem.UnaryFrame(
				cesium.ChannelKey(3),
				telem.NewSeries([]telem.TimeStamp{stamp}),
			), chs...)).To(Succeed())
			clock.Advance(25 * time.Hour)
			Eventually(func() (bool, error) { return mem.Exists(head) }).
				Should(BeTrue())
		}
		openAt := func(start telem.TimeStamp) error {
			GinkgoHelper()
			w, err := db.OpenWriter(ctx, cesium.WriterConfig{
				Types:    testutil.Types(chs...),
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
				"inside its stored data from "+
					"1970-01-01T00:00:20.000000001Z to 1970-01-01T00:00:44Z",
			)),
		))
	})
})

var _ = Describe("Commits before the last stamp in parts", func() {
	It("Should report a history change only when a live part record comes after it",
		func(ctx SpecContext) {
			// One sample fills a file, so each commit of one sample seals a segment.
			db := openSizedPartedDB(ctx, true, 8*telem.Byte)
			keys := []cesium.ChannelKey{clock1, data1}
			chs := []testutil.Channel{
				{Key: clock1, IsIndex: true, DataType: telem.TimestampT},
				{Key: data1, Index: clock1, DataType: telem.Int64T},
				{Key: clock2, IsIndex: true, DataType: telem.TimestampT},
			}
			// commit commits one sample of keys at each of stamps, in seconds.
			commit := func(stamps ...telem.TimeStamp) {
				GinkgoHelper()
				w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
					Start:    stamps[0] * telem.SecondTS,
					Channels: keys,
					Types:    testutil.Types(chs...),
					Clock:    clock1,
				}))
				for _, stamp := range stamps {
					MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
						telem.NewSeriesSecondsTSV(stamp),
						telem.NewSeriesV[int64](int64(stamp)),
					}), nil))
					MustSucceed2(w.Commit(ctx, nil))
				}
				Expect(w.Close(ctx)).To(Succeed())
			}
			commit(10, 11)
			commit(50, 51)
			db.catchUp()
			db.switchHead()
			// Writes of another channel give the later switches their log entries.
			for i := range 2 {
				Expect(write(ctx, db.DB, slot(i+1), telem.UnaryFrame(
					clock2,
					telem.NewSeriesV(slot(i+1)),
				), chs...)).To(Succeed())
				db.switchHead()
			}
			// After the reopen the state holds no segment of keys, so only the last
			// stamp in parts is later than a commit before it.
			db.reopen(ctx)
			var (
				mu      sync.Mutex
				changes []cesium.HistoryChange
			)
			DeferCleanup(db.OnHistoryChange(
				func(_ context.Context, c cesium.HistoryChange) {
					mu.Lock()
					defer mu.Unlock()
					changes = append(changes, c)
				},
			))
			// take returns the changes so far, and forgets them.
			take := func() []cesium.HistoryChange {
				mu.Lock()
				defer mu.Unlock()
				out := slices.Clone(changes)
				changes = nil
				return out
			}
			// of returns the change of each key at stamp, in seconds.
			of := func(stamp telem.TimeStamp) []cesium.HistoryChange {
				tr := (stamp * telem.SecondTS).Range(stamp*telem.SecondTS + 1)
				return []cesium.HistoryChange{
					{Key: clock1, TimeRange: tr, Kind: cesium.HistoryAdded},
					{Key: data1, TimeRange: tr, Kind: cesium.HistoryAdded},
				}
			}
			commit(30)
			Expect(take()).To(ConsistOf(of(30)))
			Expect(db.DeleteTimeRange(
				ctx,
				keys,
				nil,
				(40 * telem.SecondTS).Range(60*telem.SecondTS),
			)).To(Succeed())
			take()
			// The delete takes the part records after the commit, and moves the last
			// stamp in parts back only to its start, which is still later.
			commit(33)
			// The segment at 30 s makes this commit a history change without parts.
			commit(20)
			Expect(take()).To(ConsistOf(of(20)))
		})
})

var _ = Describe("Check: a write against stored stamps in a part and in the live log",
	func() {
		DescribeTable("Should take each span of the stamps",
			func(ctx SpecContext, domains bool, deleted int, reopen bool) {
				r := newPartLoadRun(ctx, 1)
				stored := partStampsClock(ctx, r, domains)
				if deleted > 0 {
					// The rest of the first segment is a new record in the live log,
					// before the second segment in the part.
					Expect(r.db.DeleteTimeRange(
						ctx,
						[]cesium.ChannelKey{partDelIndex, partDelData},
						nil,
						partLoadSpan(100, deleted),
					)).To(Succeed())
					stored = stored[deleted:]
				}
				if reopen {
					r.reopen(ctx)
				}
				var (
					key      = partStampsFirst
					failures []string
				)
				for from := 0; from < len(stored); from += 4 {
					for to := from + 1; to <= len(stored); to += 5 {
						want := stored[from:to]
						got, err := partStampsWrite(ctx, r, key, want)
						if fmt.Sprint(got) != fmt.Sprint(want) {
							failures = append(failures, fmt.Sprintf(
								"%v: %v, %v", want, got, err,
							))
						}
						key++
					}
				}
				Expect(failures).To(BeEmpty())
				r.close(ctx)
			},
			Entry("in one domain", false, 0, false),
			Entry("in one domain, after an open", false, 0, true),
			Entry("in one domain, from the rest of a cut segment", false, 5, false),
			Entry("in one domain, from that rest after an open", false, 5, true),
			Entry("in a domain for each commit", true, 0, false),
			Entry("in a domain for each commit, after an open", true, 0, true),
			Entry("in those domains, from the rest of a cut segment", true, 5, false),
		)
	})

var _ = Describe("Check: writes around parted segments that a delete cut", func() {
	DescribeTable(
		"Should take a write into the cut and refuse one into stored data, before and "+
			"after a reopen, and read every sample in order",
		func(ctx SpecContext, sizeCap telem.Size) {
			wl := openPartWorkload(ctx, sizeCap)
			keys := []cesium.ChannelKey{partDelIndex, partDelData}
			// The delete trims the tail of commit 1 and the head of commit 4, and takes
			// out commits 2 and 3.
			cut := telem.NewRangeSeconds(205, 505)
			Expect(wl.db.DeleteTimeRange(ctx, keys, nil, cut)).To(Succeed())
			check := func(want []float64) {
				GinkgoHelper()
				Expect(partDelRead(ctx, wl.db)).To(Equal(want), "a read")
				for _, chunk := range []int64{3, 1000} {
					Expect(partGapIterate(ctx, wl.db, chunk, false)).
						To(Equal(want), "an iterator forward in steps of %d", chunk)
					Expect(partGapIterate(ctx, wl.db, chunk, true)).
						To(Equal(want), "an iterator back in steps of %d", chunk)
				}
			}
			conflict := MatchError(state.ErrWriteConflict)

			Expect(partGapWrite(ctx, wl.db, 250)).To(Succeed())
			Expect(partGapWrite(ctx, wl.db, 400)).To(Succeed())
			Expect(partGapWrite(ctx, wl.db, 605)).To(conflict, "a start in commit 5")
			Expect(partGapWrite(ctx, wl.db, 500)).To(conflict, "a write over commit 4")
			Expect(partGapWrite(ctx, wl.db, 245)).To(conflict, "a write over a write")
			want := partGapWant(cut, 250, 400)
			check(want)
			wl.switchHead(ctx)
			wl.barrier(ctx)
			check(want)

			wl.reopen(ctx)
			check(want)
			Expect(partGapWrite(ctx, wl.db, 350)).To(Succeed())
			Expect(partGapWrite(ctx, wl.db, 105)).To(conflict, "a start in commit 0")
			Expect(partGapWrite(ctx, wl.db, 405)).To(conflict, "a start in a write")
			Expect(partGapWrite(ctx, wl.db, 345)).To(conflict, "a write over a write")
			want = partGapWant(cut, 250, 350, 400)
			check(want)
			wl.switchHead(ctx)
			wl.barrier(ctx)
			check(want)
			wl.reopen(ctx)
			check(want)
			wl.close(ctx)
		},
		Entry("segments of three commits", 200*telem.Byte),
		Entry("a segment for each commit", 1*telem.Byte),
	)
})
