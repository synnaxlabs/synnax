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
	"bytes"
	"context"
	"fmt"
	"maps"
	"math/rand/v2"
	"slices"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	. "github.com/synnaxlabs/alamos/testutil"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/rewrite"
	"github.com/synnaxlabs/cesium/testutil/oldlayout"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	fstestutil "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"go.uber.org/zap/zapcore"
)

var (
	// aboveLast are stamps of an index whose first pointer ends at the fallen 107, and
	// keeps 111 and 112 above it, between spans.
	aboveLast = []int64{100, 105, 107, 106, 104, 111, 109, 112, 107, 212, 213}
	// keptAboveLast are the samples of aboveLast that a check keeps.
	keptAboveLast = map[int64]int32{
		100: 1, 105: 2, 107: 3, 111: 6, 112: 8, 212: 10, 213: 11,
	}
)

var _ = Describe("Check pass cuts of the pointer log", func() {
	var (
		disk *fault.FS
		old  passSamples
	)
	BeforeEach(func() {
		disk = MustSucceed(fault.New(fault.Config{}))
		old = writePassRoot(disk)
		disk.Writeback()
	})

	DescribeTable(
		"Should cut the stamps of an old index that do not rise, by position, "+
			"with the samples that they time, and keep those that repeat",
		func(
			ctx SpecContext,
			after bool,
			stamps map[int]int64,
			lost ...int,
		) {
			// The first pointer of the int32 key, a timed key, ends with sample 14.
			Expect(indexPointers(disk, passI32)[0].size).To(Equal(int64(15 * 4)))
			now := old
			now.stamps = slices.Clone(old.stamps)
			for i, stamp := range stamps {
				now.stamps[i] = telem.TimeStamp(stamp) * telem.SecondTS
			}
			want, segs := now.without(lost...), segmentCounts(disk, passKeys...)
			if len(lost) == 10 {
				// The cut empties a segment of both keys, which then keeps no check.
				segs[passIdx]--
				segs[passStr]--
			}
			change := func() { setStamps(disk, stamps) }
			if !after {
				change()
				disk.Writeback()
				change = nil
			}
			open := func(opened func(), warnings types.GomegaMatcher) {
				GinkgoHelper()
				p := openPass(ctx, disk, opened, cesium.WithReadsChecked())
				p.rounds(1)
				Expect(p.cuts()).To(warnings)
				Expect(dataOf(ctx, p.DB, passKeys)).To(Equal(want))
				Expect(checkFiles(disk, passKeys...)).To(Equal(segs))
				p.close()
			}
			if len(lost) == 0 {
				open(change, BeEmpty())
			} else {
				// The range lies between the kept stamps on both sides, or ends with
				// the pointer, which holds 10 samples.
				first, last := lost[0], lost[len(lost)-1]
				tr := telem.TimeRange{
					Start: old.stamps[first],
					End:   old.stamps[last] + 1,
				}
				if first%10 > 0 {
					tr.Start = old.stamps[first-1] + 1
				}
				if last%10 < 9 {
					tr.End = old.stamps[last+1]
				}
				open(change, ConsistOf(SatisfyAll(
					HaveKeyWithValue("key", passIdx),
					HaveKeyWithValue("samples", int64(len(lost))),
					HaveKeyWithValue("range", tr.String()),
				)))
			}
			// The cuts are durable, and the reopen finds no stamp that does not rise.
			open(nil, BeEmpty())
		},
		Entry("a zero", false, map[int]int64{2: 0}, 2),
		Entry("two zeros", false, map[int]int64{2: 0, 3: 0}, 2, 3),
		Entry("a zero, then a repeat of the stamp before it", false,
			map[int]int64{3: 0, 4: 3}, 3, 4),
		Entry(
			"two spans in one pointer",
			false,
			map[int]int64{2: 0, 5: 0, 6: 0},
			2,
			5,
			6,
		),
		Entry("a zero at the last sample of a pointer of a timed key", false,
			map[int]int64{14: 0}, 14),
		Entry("a fall back at the last sample of a pointer of a timed key", false,
			map[int]int64{14: 12}, 14),
		Entry("a repeat of the stamp before it", false, map[int]int64{3: 3}),
		Entry("a repeat at the end of the pointer", false, map[int]int64{9: 9}),
		Entry("repeats of its first stamp in every later sample", false, map[int]int64{
			1: 1, 2: 1, 3: 1, 4: 1, 5: 1, 6: 1, 7: 1, 8: 1, 9: 1,
		}),
		Entry("repeats up to the last sample of a pointer of a timed key", false,
			map[int]int64{13: 13, 14: 13}),
		Entry("the first stamps, zeroed after the conversion", true,
			map[int]int64{0: 0, 1: 0}, 0, 1),
		Entry("the first stamps of a pointer that starts inside a pointer of a timed "+
			"key, zeroed after the conversion", true,
			map[int]int64{10: 0, 11: 0}, 10, 11),
		Entry("each stamp of that pointer, zeroed after the conversion", true,
			map[int]int64{
				10: 0, 11: 0, 12: 0, 13: 0, 14: 0, 15: 0, 16: 0, 17: 0, 18: 0, 19: 0,
			},
			10, 11, 12, 13, 14, 15, 16, 17, 18, 19),
	)

	It("Should read rising stamps, none of them zero, and each sample at its own "+
		"stamp, from each crash image of a write of the old layout", func(
		ctx SpecContext,
	) {
		for image := range uint64(32) {
			By(fmt.Sprintf("image %d", image))
			written := MustSucceed(fault.New(fault.Config{}))
			writePassRoot(written)
			crashed := MustSucceed(written.Crash(fault.CrashConfig{
				RunKey:            image,
				EntrySurvivalRate: 0.5,
				DataSurvivalRate:  0.5,
			}))
			p := openPass(ctx, crashed, nil)
			p.rounds(1)
			fr := MustSucceed(p.Read(ctx, telem.TimeRangeMax, passKeys...))
			each := func(
				key cesium.ChannelKey,
				f func(at telem.Alignment, series telem.Series, j int),
			) {
				for _, series := range fr.Get(key).Series {
					for j := range int(series.Len()) {
						f(series.Alignment.AddSamples(uint32(j)), series, j)
					}
				}
			}
			stampAt := make(map[telem.Alignment]telem.TimeStamp)
			var prev telem.TimeStamp
			each(passIdx, func(at telem.Alignment, series telem.Series, j int) {
				stamp := series.ValueAt[telem.TimeStamp](j)
				Expect(stamp).To(BeNumerically(">", prev))
				prev, stampAt[at] = stamp, stamp
			})
			each(passI32, func(at telem.Alignment, series telem.Series, j int) {
				v := telem.TimeStamp(series.ValueAt[int32](j)) * telem.SecondTS
				Expect(stampAt).To(HaveKeyWithValue(at, v))
			})
			each(passStr, func(at telem.Alignment, series telem.Series, j int) {
				Expect(stampAt).To(HaveKey(at))
				i := int(stampAt[at]/telem.SecondTS) - 1
				Expect(series.At(j)).To(HaveLen(i%7 + 1))
			})
			p.close()
		}
	})

	It("Should finish the pass after a crash at each of its events, and keep the cuts "+
		"of the rise check", func(ctx SpecContext) {
		// A zero inside the oldest index pointer gives the pass two entries: the
		// Tombstones of the rise check, then the Check.
		loseStamps(disk, 2)
		disk.Writeback()
		want := old.without(2)
		segs := segmentCounts(disk, passKeys...)
		// check opens image, a crash image of the pass, on a goroutine of the pass, so
		// it returns errors and asserts nothing.
		check := func(image *fault.FS) error {
			ins, logs := ObservedInstrumentation(zapcore.DebugLevel)
			// The spec can end while a check runs, and GoRun panics off the Ginkgo
			// goroutine once its context ends, so a check ignores that end.
			ctx := context.WithoutCancel(ctx)
			id, _, err := cesium.RootIdentity(image)
			if err != nil {
				return err
			}
			db, err := cesium.Open(
				ctx,
				"",
				cesium.WithFS(image),
				cesium.WithReadsChecked(),
				cesium.WithLogFileSize(minLogFileSize),
				cesium.WithInstrumentation(ins),
				cesium.WithIdentity(id),
				cesium.WithGCConfig(rewrite.GCConfig{Rate: unpaced}),
			)
			if err != nil {
				return err
			}
			stop := GoRun(ctx, db.Run)
			for deadline := time.Now().Add(30 * time.Second); counted(
				logs,
				roundDone,
			)() == 0; {
				if time.Now().After(deadline) {
					return errors.Join(
						errors.New("the pass did not finish"),
						stop(),
						db.Close(ctx),
					)
				}
				time.Sleep(time.Millisecond)
			}
			got, err := dataOf(ctx, db, passKeys)
			files, filesErr := checkFiles(image, passKeys...)
			if err = errors.Join(err, filesErr, stop(), db.Close(ctx)); err != nil {
				return err
			}
			if !maps.EqualFunc(got, want, bytes.Equal) {
				return errors.New("the read differs from the cut samples")
			}
			if !maps.Equal(files, segs) {
				return errors.Newf("the check files %v differ from the segments %v",
					files, segs)
			}
			return nil
		}
		crashFS, startCrashes, stopCrashes := takeCrashes(disk, check)
		p := openPass(ctx, crashFS, startCrashes)
		// A failed spec checks no more images while its cleanup closes the DB.
		DeferCleanup(func() { stopCrashes() })
		// The pass checks a crash image at each of its events before it goes on, so it
		// takes about half the default wait alone under the race detector.
		Eventually(counted(p.logs, roundDone)).WithTimeout(time.Minute).Should(Equal(1))
		images, failures := stopCrashes()
		Expect(dataOf(ctx, p.DB, passKeys)).To(Equal(want))
		Expect(images).To(BeNumerically(">", 10))
		Expect(failures).To(BeEmpty())
	})
})

var _ = Describe("Check pass cuts after a clock fell back, on the pointer log", func() {
	DescribeTable("Should end each pointer at the last stamp that it keeps, so that a "+
		"read by time finds each sample at its own stamp", func(
		ctx SpecContext,
		r fallenRoot,
		want map[int64]int32,
	) {
		disk := xfs.NewMem()
		r.write(disk)
		// A close writes no checkpoint, so the reopen replays the cuts from the log.
		for _, opts := range [][]cesium.Option{nil, {cesium.WithReadsChecked()}} {
			p := openPass(ctx, disk, nil, opts...)
			p.rounds(1)
			r.expectSeconds(ctx, p.DB, want)
			Expect(checkFiles(disk, r.index, r.data)).To(HaveEach(1))
			p.close()
		}
	},
		Entry("in the last sample of the pointer",
			fallenRoot{index: 1, data: 2, stamps: []int64{1, 3, 2, 4}, first: 3},
			map[int64]int32{1: 1, 3: 2, 4: 4}),
		Entry("twice in one pointer, the second time in its last sample",
			fallenRoot{index: 1, data: 2, stamps: []int64{1, 5, 2, 6, 3, 7}, first: 5},
			map[int64]int32{1: 1, 5: 2, 6: 4, 7: 6}),
		Entry("in a key that the pass checks before its index",
			fallenRoot{index: 2, data: 1, stamps: []int64{1, 3, 2, 4}, first: 3},
			map[int64]int32{1: 1, 3: 2, 4: 4}),
		Entry("twice in a pointer that ends in the second fall, with one after it",
			fallenRoot{
				index:  1,
				data:   2,
				stamps: []int64{1, 5, 2, 6, 3, 4, 8, 9, 10},
				first:  5,
			},
			map[int64]int32{1: 1, 5: 2, 6: 4, 8: 7, 9: 8, 10: 9}),
		Entry("at both ends of a pointer, below a stamp that the one before it keeps",
			fallenRoot{
				index: 1, data: 2,
				stamps: []int64{7, 5, 12, 8, 11, 14, 11, 20},
				first:  4, to: 7,
			},
			map[int64]int32{7: 1, 12: 3, 14: 6, 20: 0}),
		Entry("in the first sample of a pointer that follows samples with no data",
			fallenRoot{
				index: 1, data: 2, stamps: []int64{1, 5, 2, 3, 8}, first: 1, from: 3,
			},
			map[int64]int32{1: 1, 5: 0, 8: 5}),
		Entry("in the last sample of an index pointer, below the stamps before it",
			fallenRoot{
				index: 1, data: 2,
				stamps: []int64{1, 2, 3, 4, 5, 6, 7, 8, 9, 5, 11, 12, 13, 14, 15},
				first:  10, split: 10,
			},
			map[int64]int32{
				1: 1, 2: 2, 3: 3, 4: 4, 5: 5, 6: 6, 7: 7, 8: 8, 9: 9,
				11: 11, 12: 12, 13: 13, 14: 14, 15: 15,
			}),
		Entry("in the last sample of an index pointer, after a stamp that reaches the "+
			"next pointer",
			fallenRoot{
				index: 1, data: 2,
				stamps: []int64{1, 2, 3, 4, 5, 6, 7, 8, 11, 5, 11, 12, 13, 14, 15},
				first:  10, split: 10,
			},
			map[int64]int32{
				1: 1, 2: 2, 3: 3, 4: 4, 5: 5, 6: 6, 7: 7, 8: 8,
				11: 11, 12: 12, 13: 13, 14: 14, 15: 15,
			}),
		Entry("in an index pointer after a stamp above its last one",
			fallenRoot{
				index: 1, data: 2,
				stamps: []int64{1, 2, 3, 9, 4, 6, 7, 8, 11, 12, 13},
				first:  8, split: 8,
			},
			map[int64]int32{
				1: 1, 2: 2, 3: 3, 4: 5, 6: 6, 7: 7, 8: 8, 11: 9, 12: 10, 13: 11,
			}),
		Entry("in an index pointer that keeps stamps above its last one around spans",
			fallenRoot{index: 1, data: 2, stamps: aboveLast, first: 9, split: 9},
			keptAboveLast),
		Entry(
			"in the last sample of the last index pointer, below the stamps before it",
			fallenRoot{
				index: 1, data: 2,
				stamps: []int64{1, 2, 3, 4, 5, 6, 7, 8, 9, 5},
				first:  4,
			},
			map[int64]int32{1: 1, 2: 2, 3: 3, 4: 4, 5: 5, 6: 6, 7: 7, 8: 8, 9: 9},
		),
		Entry(
			"in the last sample of the last index pointer, which rises from the "+
				"stamps before them",
			fallenRoot{index: 1, data: 2, stamps: []int64{2, 4, 6, 8, 3}, first: 5},
			map[int64]int32{2: 1, 4: 2, 6: 3, 8: 4},
		),
	)

	It("Should finish a cut of several entries after a crash between them, and check "+
		"the segment only after the last one", func(ctx SpecContext) {
		r := fallenRoot{index: 1, data: 2, stamps: aboveLast, first: 9, split: 9}
		disk := MustSucceed(fault.New(fault.Config{}))
		r.write(disk)
		calls := fstestutil.Intercept(disk)
		var held *fstestutil.Gate
		p := openPass(ctx, calls, func() {
			// The first entry cuts 107 at the end of the first pointer of the index,
			// which raises its last stamp to 112. The second one cuts 109, after 111
			// and up to 112.
			held = calls.Hold(tombstoneWrite(
				(111*telem.SecondTS + 1).Range(112 * telem.SecondTS),
			))
		})
		// Hold came before the open, so its own cleanup runs after the close of the DB.
		DeferCleanup(held.Release)
		Eventually(held.Held).Should(BeClosed())
		image := MustSucceed(disk.Crash(fault.CrashConfig{EntrySurvivalRate: 1}))
		held.Release()
		p.close()
		Expect(checkFiles(image, r.index)).To(HaveEach(0))
		p = openPass(ctx, image, nil)
		p.rounds(1)
		r.expectSeconds(ctx, p.DB, keptAboveLast)
		Expect(checkFiles(image, r.index)).To(HaveEach(1))
	})

	DescribeTable("Should delete a group of equal stamps from its first sample, with "+
		"the samples that it times, when a delete starts or ends at its stamp", func(
		ctx SpecContext,
		first int,
		tr telem.TimeRange,
		stamps []telem.TimeStamp,
		values []int32,
	) {
		// The stamp 3 times three samples, at the end of the first pointer of the
		// int32 key with a first of 5, and inside it with a first of 7.
		r := fallenRoot{
			index: 1, data: 2, stamps: []int64{1, 2, 3, 3, 3, 4, 5, 6}, first: first,
		}
		disk := xfs.NewMem()
		r.write(disk)
		keys := []cesium.ChannelKey{r.index, r.data}
		want := map[cesium.ChannelKey][]byte{
			r.index: telem.NewSeriesSecondsTSV(stamps...).Data,
			r.data:  telem.NewSeries(values).Data,
		}
		p := openPass(ctx, disk, nil)
		p.rounds(1)
		Expect(p.cuts()).To(BeEmpty())
		tr.Start, tr.End = tr.Start*telem.SecondTS, tr.End*telem.SecondTS
		Expect(p.DeleteTimeRange(ctx, keys, nil, tr)).To(Succeed())
		Expect(dataOf(ctx, p.DB, keys)).To(Equal(want))
		p.close()
		p = openPass(ctx, disk, nil, cesium.WithReadsChecked())
		p.rounds(1)
		Expect(dataOf(ctx, p.DB, keys)).To(Equal(want))
	},
		Entry("a delete that starts at the stamp, at the end of a pointer", 5,
			telem.TimeRange{Start: 3, End: 10},
			[]telem.TimeStamp{1, 2}, []int32{1, 2}),
		Entry("a delete that ends at the stamp, at the end of a pointer", 5,
			telem.TimeRange{Start: 2, End: 3},
			[]telem.TimeStamp{1, 3, 3, 3, 4, 5, 6}, []int32{1, 3, 4, 5, 6, 7, 8}),
		Entry("a delete of the stamp alone, at the end of a pointer", 5,
			telem.TimeRange{Start: 3, End: 4},
			[]telem.TimeStamp{1, 2, 4, 5, 6}, []int32{1, 2, 6, 7, 8}),
		Entry("a delete that starts at the stamp, inside a pointer", 7,
			telem.TimeRange{Start: 3, End: 5},
			[]telem.TimeStamp{1, 2, 5, 6}, []int32{1, 2, 7, 8}),
		Entry("a delete that ends at the stamp, inside a pointer", 7,
			telem.TimeRange{Start: 1, End: 3},
			[]telem.TimeStamp{3, 3, 3, 4, 5, 6}, []int32{3, 4, 5, 6, 7, 8}),
	)

	It("Should delete from a stamp of a pointer that the pass did not check yet, when "+
		"the stamp before the cut lies below the first one of the pointer", func(
		ctx SpecContext,
	) {
		r := fallenRoot{index: 1, data: 2, stamps: []int64{5, 3, 7, 8, 9}, first: 4}
		disk := xfs.NewMem()
		r.write(disk)
		keys := []cesium.ChannelKey{r.index, r.data}
		held := holdPass(ctx, disk)
		// The search of the left cut ends after the stamp 3.
		tr := telem.TimeRange{Start: 6 * telem.SecondTS, End: 9 * telem.SecondTS}
		Expect(held.DeleteTimeRange(ctx, keys, nil, tr)).To(Succeed())
		held.release()
		held.rounds(1)
		held.close()
		p := openPass(ctx, disk, nil, cesium.WithReadsChecked())
		p.rounds(1)
		Expect(dataOf(ctx, p.DB, keys)).To(Equal(map[cesium.ChannelKey][]byte{
			r.index: telem.NewSeriesSecondsTSV(5, 9).Data,
			r.data:  telem.NewSeries([]int32{1, 5}).Data,
		}))
	})

	DescribeTable("Should take a write of a new key whose samples end on a repeat of "+
		"the first or the last stamp of a pointer of its clock", func(
		ctx SpecContext,
		stamps []int64,
		start telem.TimeStamp,
	) {
		const key cesium.ChannelKey = 3
		r := fallenRoot{index: 1, data: 2, stamps: stamps, first: 2}
		disk := xfs.NewMem()
		r.write(disk)
		p := openPass(ctx, disk, nil)
		p.rounds(1)
		values := telem.NewSeries([]int64{7, 8})
		Expect(write(
			ctx,
			p.DB,
			start*telem.SecondTS,
			telem.UnaryFrame(key, values),
			withIndex(r.index, key, telem.Int64T)...,
		)).To(Succeed())
		Expect(dataOf(ctx, p.DB, []cesium.ChannelKey{key})).
			To(Equal(map[cesium.ChannelKey][]byte{key: values.Data}))
	},
		Entry("a repeat of the first stamp",
			[]int64{1, 1, 1, 2, 3}, telem.TimeStamp(1)),
		Entry("a repeat of the last stamp",
			[]int64{1, 2, 3, 3, 3}, telem.TimeStamp(2)),
	)

	It("Should cut the last spans first when the cuts of a pointer need two entries",
		func(ctx SpecContext) {
			// The second entry holds only the cut of the first fall. The number of
			// samples makes the search of the conversion find the second pointer at the
			// stamp 4.
			const falls = perEntry
			r := fallenRoot{
				index: 1, data: 2, stamps: []int64{1, 5, 2, 6}, first: 5 + 2*falls,
			}
			stamps := []telem.TimeStamp{1, 5, 6}
			values := []int32{1, 2, 4}
			rise := func(copies ...int64) {
				stamps = append(stamps, telem.TimeStamp(copies[0]))
				values = append(values, int32(len(r.stamps)+1))
				r.stamps = append(r.stamps, copies...)
			}
			s := int64(7)
			for ; s < 7+falls; s++ {
				rise(s, s-1)
			}
			r.stamps = append(r.stamps, 3, 4)
			for ; len(r.stamps) < 2*r.first-1; s++ {
				rise(s)
			}
			kept := map[cesium.ChannelKey][]byte{
				r.index: telem.NewSeriesSecondsTSV(stamps...).Data,
				r.data:  telem.NewSeries(values).Data,
			}
			disk := xfs.NewMem()
			r.write(disk)
			want := []any{HaveKeyWithValue("samples", int64(falls+3))}
			for range 2 {
				p := openPass(ctx, disk, nil, smallEntries)
				p.rounds(1)
				Expect(dataOf(ctx, p.DB, []cesium.ChannelKey{r.index, r.data})).
					To(Equal(kept))
				Expect(p.cuts()).To(ConsistOf(want...))
				p.close()
				// The cut is durable, so the reopen makes none.
				want = nil
			}
		},
	)

	It("Should report the cuts of a segment as a history change of each key that lost "+
		"samples", func(ctx SpecContext) {
		// The stamps 3 and 4 fall back.
		stamps := []int64{1, 2, 5, 3, 6, 4, 7}
		all := [2]int{0, len(stamps)}
		disk := xfs.NewMem()
		Expect(oldlayout.Write(
			disk,
			fallenKey(1, 1, stamps, all),
			fallenKey(2, 1, stamps, all),
			// Key 3 ends before the first fall.
			fallenKey(3, 1, stamps, [2]int{0, 2}),
		)).To(Succeed())
		ins, logs := ObservedInstrumentation(zapcore.DebugLevel)
		db := DeferCloseContext(openDBOnFS(
			ctx,
			disk,
			cesium.WithInstrumentation(ins),
		))
		changes := observeHistory(db)
		StartRun(db.Run)
		pass{DB: db, logs: logs}.rounds(1)
		Expect(changes).To(HaveLen(2))
		start, end := 5*telem.SecondTS+1, 7*telem.SecondTS
		var first, second cesium.HistoryChange
		Eventually(changes).Should(Receive(&first))
		Eventually(changes).Should(Receive(&second))
		Expect([]cesium.HistoryChange{first, second}).To(ConsistOf(
			historyChange(cesium.HistoryLost, 1, start, end),
			historyChange(cesium.HistoryLost, 2, start, end),
		))
	})
})

var _ = Describe("Check pass with many cuts in a segment, on the pointer log", func() {
	const n = 1500
	// manyFalls returns a root of n groups of three samples whose middle one falls, and
	// what the data key keeps. No stamp falls at the start of the second data pointer,
	// so each sample keeps its stamp.
	manyFalls := func() (fallenRoot, map[cesium.ChannelKey][]byte) {
		root := fallenRoot{
			index: 1, data: 2, stamps: make([]int64, 3*n), first: 3*n/2 + 2,
		}
		var values []int32
		for i := range root.stamps {
			root.stamps[i] = fallen(i)
			if i%3 != 1 {
				values = append(values, int32(i+1))
			}
		}
		return root, map[cesium.ChannelKey][]byte{2: telem.NewSeries(values).Data}
	}

	DescribeTable("Should cut them in as few log entries as fit, and warn once", func(
		ctx SpecContext,
		entries int,
		opts ...cesium.Option,
	) {
		root, kept := manyFalls()
		disk := fstestutil.Intercept(xfs.NewMem())
		root.write(disk)
		var writes atomic.Int32
		p := openPass(ctx, disk, func() {
			// Count the large log writes, but not the zeros that fill a new file.
			disk.Add(logWrite, func(
				c *fstestutil.Call,
				next func() error,
			) error {
				if len(c.Data) >= 16<<10 && len(bytes.Trim(c.Data, "\x00")) > 0 {
					writes.Add(1)
				}
				return next()
			})
		}, opts...)
		p.rounds(1)
		Expect(writes.Load()).To(Equal(int32(entries)))
		Expect(p.cuts()).To(ConsistOf(SatisfyAll(
			HaveKeyWithValue("key", root.index),
			HaveKeyWithValue("data_channels", int64(1)),
			HaveKeyWithValue("samples", int64(n)),
			HaveKeyWithValue("range", telem.TimeRange{
				Start: 2*telem.SecondTS + 1,
				End:   3 * n * telem.SecondTS,
			}.String()),
		)))
		Expect(dataOf(ctx, p.DB, []cesium.ChannelKey{2})).To(Equal(kept))
		Expect(checkFiles(disk, 1, 2)).To(HaveEach(1))
	},
		Entry("in one when they fit", 1),
		Entry("in two when an entry holds 1,365 cuts of the two keys", 2, smallEntries),
	)

	It("Should cut the spans of a key whose later samples lie in an older file", func(
		ctx SpecContext,
	) {
		stamps := []int64{1, 2, 3, 4, 5, 6, 7, 8, 9}
		data := fallenKey(2, 1, stamps, [2]int{0, 4}, [2]int{4, 9})
		data.Counter = 2
		data.Files = map[uint16][]byte{2: data.Files[1][:16], 1: data.Files[1][16:]}
		data.Pointers[0].File, data.Pointers[1].Offset = 2, 0
		disk := xfs.NewMem()
		Expect(oldlayout.Write(
			disk,
			fallenKey(1, 1, stamps, [2]int{0, 9}),
			data,
			fallenKey(3, 1, stamps[:2], [2]int{0, 2}),
		)).To(Succeed())
		p := openPass(ctx, disk, func() {
			// The first span starts in the first pointer of the key and ends in the
			// second one, which holds all of the second span.
			zero(disk, "1/1.domain", 3*8, 2*8)
			zero(disk, "1/1.domain", 7*8, 8)
		})
		p.rounds(1)
		// Key 3 has no sample at a bad stamp.
		Expect(p.cuts()).To(ConsistOf(SatisfyAll(
			HaveKeyWithValue("data_channels", int64(1)),
			HaveKeyWithValue("samples", int64(3)),
		)))
		Expect(dataOf(ctx, p.DB, []cesium.ChannelKey{1, 2, 3})).
			To(Equal(map[cesium.ChannelKey][]byte{
				1: telem.NewSeriesSecondsTSV(1, 2, 3, 6, 7, 9).Data,
				2: telem.NewSeriesV[int32](1, 2, 3, 6, 7, 9).Data,
				3: telem.NewSeriesV[int32](1, 2).Data,
			}))
	})

	It("Should cut the spans that a crash between two entries left, after a reopen",
		func(ctx SpecContext) {
			root, kept := manyFalls()
			lost := MustSucceed(fault.New(fault.Config{}))
			root.write(lost)
			lost.Writeback()
			disk := fstestutil.Intercept(lost)
			expectCut := func(p pass, fs xfs.FS, samples int) {
				GinkgoHelper()
				p.rounds(1)
				Expect(p.cuts()).
					To(ConsistOf(HaveKeyWithValue("samples", int64(samples))))
				Expect(dataOf(ctx, p.DB, []cesium.ChannelKey{2})).To(Equal(kept))
				Expect(checkFiles(fs, 1)).To(Equal(map[cesium.ChannelKey]int{1: 1}))
			}
			var held *fstestutil.Gate
			p := openPass(ctx, disk, func() {
				// The second entry holds the first cut.
				held = disk.Hold(tombstoneWrite(
					(2*telem.SecondTS + 1).Range(3 * telem.SecondTS),
				))
			}, smallEntries)
			// Hold came before the open, so its own cleanup runs after the close of the
			// DB.
			DeferCleanup(held.Release)
			Eventually(held.Held).Should(BeClosed())
			image := MustSucceed(lost.Crash(fault.CrashConfig{}))
			held.Release()
			expectCut(p, disk, n)
			expectCut(openPass(ctx, image, nil), image, n-perEntry)
		},
	)

	It("Should warn of the cuts of a round that a close ends early", func(
		ctx SpecContext,
	) {
		lost := MustSucceed(fault.New(fault.Config{}))
		old := writePassRoot(lost)
		disk := fstestutil.Intercept(lost)
		var held *fstestutil.Gate
		p := openPass(ctx, disk, func() {
			// The pass reads the newest pointer first, so it cuts sample 34 first.
			loseStamps(disk, 14, 34)
			held = disk.Hold(tombstoneWrite((old.stamps[33] + 1).Range(old.stamps[35])))
		})
		// Hold came before the open, so its own cleanup runs after the close of the DB.
		DeferCleanup(held.Release)
		Eventually(held.Held).Should(BeClosed())
		gate := disk.Hold(nth(1, oldReads))
		held.Release()
		Eventually(gate.Held).Should(BeClosed())
		Expect(p.cuts()).To(BeEmpty())
		closed := make(chan struct{})
		go func() {
			defer GinkgoRecover()
			defer close(closed)
			p.close()
		}()
		Consistently(closed).ShouldNot(BeClosed())
		gate.Release()
		Eventually(closed).Should(BeClosed())
		Expect(counted(p.logs, roundDone)()).To(BeZero())
		Expect(p.cuts()).To(ConsistOf(HaveKeyWithValue("samples", int64(1))))
	})

	It("Should cut random lost stamps with the samples that they time of each key, in "+
		"pointers that start at other samples than those of the index", func(
		ctx SpecContext,
	) {
		r := rand.New(rand.NewPCG(uint64(GinkgoRandomSeed()), 2))
		for range 10 {
			disk := MustSucceed(fault.New(fault.Config{}))
			old := writePassRoot(disk)
			var lost []int
			for i := range passN {
				if r.IntN(3) == 0 {
					lost = append(lost, i)
				}
			}
			p := openPass(ctx, disk, func() { loseStamps(disk, lost...) })
			p.rounds(1)
			// Each pointer of the index has its own segment, and one line names them
			// all.
			cuts := p.cuts()
			Expect(cuts).To(HaveLen(min(1, len(lost))))
			Expect(cuts).To(HaveEach(SatisfyAll(
				HaveKeyWithValue("key", passIdx),
				HaveKeyWithValue("data_channels", int64(2)),
				HaveKeyWithValue("samples", int64(len(lost))),
			)))
			Expect(dataOf(ctx, p.DB, passKeys)).
				To(Equal(old.without(lost...)), "lost stamps %v", lost)
			p.close()
		}
	})
})
