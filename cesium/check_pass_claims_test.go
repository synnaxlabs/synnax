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
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/checkpoint"
	"github.com/synnaxlabs/cesium/internal/index"
	"github.com/synnaxlabs/cesium/internal/rewrite"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/cesium/testutil/oldlayout"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	fstestutil "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// lateKey is a key that a spec writes beside the pass.
const lateKey cesium.ChannelKey = 9

// lateFrame returns a frame of n samples of lateKey, from 101 on.
func lateFrame(n int) cesium.Frame {
	values := make([]int32, n)
	for i := range values {
		values[i] = int32(101 + i)
	}
	return telem.UnaryFrame(lateKey, telem.NewSeries(values))
}

var _ = Describe("Check pass cuts that a claim holds", func() {
	It("Should try again a cut that a writer's claim holds, after TryInterval", func(
		ctx SpecContext,
	) {
		disk := MustSucceed(fault.New(fault.Config{}))
		old := writePassRoot(disk)
		loseStamps(disk, 2)
		disk.Writeback()
		segs := segmentCounts(disk, passKeys...)
		p := holdPass(ctx, disk)
		// A writer of a new key timed by the clock claims the clock from its start, so
		// its claim reaches the cut of the zeroed stamp.
		w := MustSucceed(writerOn(ctx, p.DB, passIdx, old.stamps[0], false, lateKey))
		p.expectHeld()
		Expect(w.Close(ctx)).To(Succeed())
		Eventually(p.fake.Pending).Should(Equal(p.base + 1))
		p.fake.Advance(tryInterval - time.Millisecond)
		Consistently(p.cuts).Should(BeEmpty())
		Expect(p.fake.Pending()).To(Equal(p.base + 1))
		p.fake.Advance(time.Millisecond)
		p.rounds(2)
		Expect(p.cuts()).To(HaveLen(1))
		Expect(checkFiles(disk, passKeys...)).To(Equal(segs))
		Expect(dataOf(ctx, p.DB, passKeys)).To(Equal(old.without(2)))
	})

	It("Should report nothing at a stop between two rounds", func(ctx SpecContext) {
		disk := MustSucceed(fault.New(fault.Config{}))
		old := writePassRoot(disk)
		loseStamps(disk, 2)
		disk.Writeback()
		var errs errorLog
		p := holdPass(ctx, disk, errs.handler())
		w := MustSucceed(writerOn(ctx, p.DB, passIdx, old.stamps[0], false, lateKey))
		p.expectHeld()
		Expect(w.Close(ctx)).To(Succeed())
		Eventually(p.fake.Pending).Should(Equal(p.base + 1))
		p.close()
		p.expectQuiet(&errs)
	})

	It("Should cut the spans of each entry after one that a claim holds, and the "+
		"others in the next round", func(ctx SpecContext) {
		// The second pointer of the index has 1,400 groups of three samples whose
		// middle one falls. The first one has 10 groups, and a writer claims the clock
		// in the gap between the two.
		const (
			first, n = 10, 1410
			gap      = 10
		)
		stamps := make([]int64, 3*n)
		var kept []int32
		for i := range stamps {
			if stamps[i] = fallen(i); i >= 3*first {
				stamps[i] += 3 * gap
			}
			if i%3 != 1 {
				kept = append(kept, int32(i+1))
			}
		}
		disk := xfs.NewMem()
		pointers := [][2]int{{0, 3 * first}, {3 * first, 3 * n}}
		Expect(oldlayout.Write(
			disk,
			fallenKey(1, 1, stamps, pointers...),
			fallenKey(2, 1, stamps, pointers...),
		)).To(Succeed())
		p := holdPass(ctx, disk, smallEntries)
		start := 3 * (first + gap/2) * telem.SecondTS
		w := MustSucceed(writerOn(ctx, p.DB, 1, start, true, 1, lateKey))
		p.release()
		p.rounds(1)
		Expect(counted(p.logs, heldCut)()).To(Equal(1))
		cutOf := func(samples int64) types.GomegaMatcher {
			return SatisfyAll(
				HaveKeyWithValue("data_channels", int64(1)),
				HaveKeyWithValue("samples", samples),
			)
		}
		Expect(p.cuts()).To(HaveExactElements(cutOf(perEntry)))
		Expect(w.Close(ctx)).To(Succeed())
		p.retry()
		Expect(p.cuts()).To(HaveExactElements(cutOf(perEntry), cutOf(n-perEntry)))
		Expect(dataOf(ctx, p.DB, []cesium.ChannelKey{2})).
			To(Equal(map[cesium.ChannelKey][]byte{2: telem.NewSeries(kept).Data}))
	})

	It("Should hold the cut while a writer claims the stamp that the cut raises a "+
		"pointer to", func(ctx SpecContext) {
		// The second pointer of key 2 skips a sample, so it does not go on with the
		// first one, and the time from 2 up to 5 holds no stored data of key 2.
		r := fallenRoot{
			index: 1, data: 2, stamps: []int64{1, 3, 2, 4, 5}, first: 3, from: 4,
		}
		disk := xfs.NewMem()
		r.write(disk)
		p := holdPass(ctx, disk)
		// The first pointer of the key ends at 2, so the writer opens after it, and its
		// claim holds 3 only. The cut takes out no time before the stamp after 3.
		w := MustSucceed(writerOn(ctx, p.DB, r.index, 3*telem.SecondTS, true, r.data))
		p.expectHeld()
		Expect(w.Close(ctx)).To(Succeed())
		p.retry()
		Expect(p.cuts()).To(HaveLen(1))
		r.expectSeconds(ctx, p.DB, map[int64]int32{1: 1, 3: 2, 4: 0, 5: 5})
	})

	It("Should leave a fallen pointer of a clock while a writer of the clock is open "+
		"in the time that its cut raises, and cut it in the next round", func(
		ctx SpecContext,
	) {
		r := fallenRoot{
			index: 1, data: 2,
			stamps: []int64{1, 2, 3, 4, 5, 6, 7, 8, 9, 5, 11, 12, 13, 14, 15},
			first:  10, split: 10,
		}
		disk := xfs.NewMem()
		r.write(disk)
		p := holdPass(ctx, disk)
		// The cut raises the last stamp of the first pointer of the index from 5 to 9.
		w := MustSucceed(writerOn(ctx, p.DB, r.index, 7*telem.SecondTS, false, r.index))
		p.expectHeld()
		mustWrite(ctx, w, telem.UnaryFrame(r.index, telem.NewSeriesSecondsTSV(7)))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close(ctx)).To(Succeed())
		p.retry()
		Expect(p.cuts()).To(HaveLen(1))
		r.expectSeconds(ctx, p.DB, map[int64]int32{
			1: 1, 2: 2, 3: 3, 4: 4, 5: 5, 6: 6, 7: 0, 11: 11, 12: 12, 13: 13, 14: 14,
			15: 15,
		})
	})

	DescribeTable("Should cut a fallen pointer of a clock in the next round when a "+
		"writer of the clock commits in the time of its raise during the pass", func(
		ctx SpecContext,
		next bool,
	) {
		// The first pointer of the index holds the stamps 1 to 9000 and then 5000,
		// over two blocks. With next, a second one holds 10001 to 10005.
		r := fallenRoot{index: 1, data: 2, first: 1, to: 2}
		want := map[int64]int32{1: 1, 2: 2}
		for s := range int64(9000) {
			r.stamps = append(r.stamps, s+1)
			if s >= 2 && s < 7000 {
				want[s+1] = 0
			}
		}
		r.stamps = append(r.stamps, 5000)
		if next {
			r.split = len(r.stamps)
			for s := range int64(5) {
				r.stamps = append(r.stamps, 10001+s)
				want[10001+s] = 0
			}
		}
		disk := xfs.NewMem()
		r.write(disk)
		// The pass reads each block two times, and finds the next pointer of the index
		// in its first block. At this rate, the read of a block takes time.
		p := holdPassAt(ctx, disk, nth(3, readsOf("1/1.domain")),
			cesium.WithGCConfig(
				rewrite.GCConfig{Rate: 1 << 40, TryInterval: tryInterval},
			),
		)
		at := 7000 * telem.SecondTS
		w := MustSucceed(writerOn(ctx, p.DB, r.index, at, false, r.index))
		mustWrite(ctx, w, telem.UnaryFrame(r.index, telem.NewSeriesV(at)))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close(ctx)).To(Succeed())
		// In each round, the rate of the pass makes it wait on the clock before its
		// second block.
		advance := func(by time.Duration) {
			GinkgoHelper()
			Eventually(p.fake.Pending).Should(Equal(p.base + 1))
			p.fake.Advance(by)
		}
		p.release()
		advance(time.Second)
		p.rounds(1)
		Expect(p.cuts()).To(BeEmpty())
		advance(tryInterval)
		advance(time.Second)
		p.rounds(2)
		Expect(p.cuts()).To(HaveLen(1))
		r.expectSeconds(ctx, p.DB, want)
	},
		Entry("below the next pointer", true),
		Entry("in the last pointer", false),
	)

	It("Should leave a segment whose cut meets a delete in flight, and cut it in the "+
		"next round", func(ctx SpecContext) {
		r := fallenRoot{index: 1, data: 2, stamps: []int64{1, 3, 2, 4}, first: 3}
		disk := fstestutil.Intercept(xfs.NewMem())
		r.write(disk)
		p := holdPass(ctx, disk)
		tr := telem.TimeRange{Start: telem.SecondTS, End: 2 * telem.SecondTS}
		held := disk.Hold(tombstoneWrite(tr))
		deleted := make(chan error, 1)
		go func() {
			deleted <- p.DeleteTimeRange(
				ctx, []cesium.ChannelKey{r.index, r.data}, nil, tr,
			)
		}()
		Eventually(held.Held).Should(BeClosed())
		p.expectHeld()
		Expect(checkFiles(disk, r.index)).To(HaveEach(0))
		held.Release()
		Eventually(deleted).Should(Receive(BeNil()))
		p.retry()
		Expect(p.cuts()).To(HaveLen(1))
		r.expectSeconds(ctx, p.DB, map[int64]int32{3: 2, 4: 4})
		Expect(checkFiles(disk, r.index)).To(HaveEach(1))
	})

	It("Should leave a segment whose stamps an open writer can still write against",
		func(ctx SpecContext) {
			disk := MustSucceed(fault.New(fault.Config{}))
			old := writePassRoot(disk)
			// Pointer 1 of the index holds the stamps 11 to 20. The lost one is 15.
			loseStamps(disk, 14)
			disk.Writeback()
			p := holdPass(ctx, disk)
			w := MustSucceed(
				writerOn(ctx, p.DB, passIdx, old.stamps[5], true, lateKey),
			)
			// The samples reach the stamps of pointer 1, which no claim holds yet.
			MustSucceed2(w.Write(ctx, lateFrame(12), nil))
			p.expectHeld()
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Close(ctx)).To(Succeed())
			p.retry()
			Expect(p.cuts()).To(HaveLen(1))
			Expect(dataOf(ctx, p.DB, passKeys)).To(Equal(old.without(14)))
			// Sample 9 of the writer has the lost stamp.
			Expect(dataOf(ctx, p.DB, []cesium.ChannelKey{lateKey})).
				To(Equal(map[cesium.ChannelKey][]byte{lateKey: telem.NewSeriesV[int32](
					101, 102, 103, 104, 105, 106, 107, 108, 109, 111, 112,
				).Data}))
		},
	)

	Describe("While the log write of a cut waits", func() {
		var (
			r    fallenRoot
			disk *fstestutil.Interceptor
			held *fstestutil.Gate
			p    pass
		)
		BeforeEach(func(ctx SpecContext) {
			r = fallenRoot{index: 1, data: 2, stamps: []int64{1, 3, 2, 4}, first: 3}
			disk = fstestutil.Intercept(xfs.NewMem())
			r.write(disk)
			p = openPass(ctx, disk, func() {
				// The cut of the stamp 2 takes out the time between 3 and 4.
				held = disk.Hold(tombstoneWrite(
					(3*telem.SecondTS + 1).Range(4 * telem.SecondTS),
				))
			})
			// Hold came before the open, so its own cleanup runs after the close of the
			// DB.
			DeferCleanup(held.Release)
			Eventually(held.Held).Should(BeClosed())
		})
		// waits calls call beside the held cut, expects it to wait for the cut, and
		// returns once both ended.
		waits := func(call func() error) {
			GinkgoHelper()
			ended := make(chan error, 1)
			go func() { ended <- call() }()
			Consistently(ended).ShouldNot(Receive())
			held.Release()
			Eventually(ended).Should(Receive(BeNil()))
			p.rounds(1)
			Expect(p.cuts()).To(HaveLen(1))
		}

		It("Should make a delete of the same time wait, and then remove its range",
			func(ctx SpecContext) {
				tr := (3 * telem.SecondTS).Range(4 * telem.SecondTS)
				waits(func() error {
					keys := []cesium.ChannelKey{r.index, r.data}
					return p.DeleteTimeRange(ctx, keys, nil, tr)
				})
				r.expectSeconds(ctx, p.DB, map[int64]int32{1: 1, 4: 4})
			},
		)

		It("Should make the open of a writer of the same time wait, then succeed", func(
			ctx SpecContext,
		) {
			start := 3*telem.SecondTS + telem.SecondTS/2
			waits(func() error {
				w, err := writerOn(ctx, p.DB, r.index, start, false, r.index, r.data)
				if err != nil {
					return err
				}
				return w.Close(ctx)
			})
		})

		DescribeTable("Should make the open of a writer against the stored stamps "+
			"wait, and then take its samples at the stamps that stay", func(
			ctx SpecContext,
			bounded bool,
		) {
			var w *cesium.Writer
			waits(func() (err error) {
				w, err = writerOn(
					ctx, p.DB, r.index, telem.SecondTS, bounded, lateKey,
				)
				return err
			})
			mustWrite(ctx, w, lateFrame(3))
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Close(ctx)).To(Succeed())
			late := r
			late.data = lateKey
			late.expectSeconds(ctx, p.DB, map[int64]int32{1: 101, 3: 102, 4: 103})
		},
			Entry("when it claims all later time", false),
			Entry("when it is bounded", true),
		)
	})
})

var _ = Describe("Check pass that cuts a clock beside other changes", func() {
	// fell are the stamps of a clock that falls from 30 to 25, which the pass cuts.
	fell := []int64{10, 20, 30, 25, 40}

	DescribeTable(
		"Should cut the samples that a writer stored against the stamps of a "+
			"clock that fell back, before the pass",
		func(
			ctx SpecContext,
			r fallenRoot,
			want, wantLate map[int64]int32,
		) {
			disk := xfs.NewMem()
			r.write(disk)
			held := holdPass(ctx, disk)
			start := telem.TimeStamp(r.stamps[0]) * telem.SecondTS
			w := MustSucceed(writerOn(ctx, held.DB, r.index, start, false, lateKey))
			MustSucceed2(w.Write(ctx, lateFrame(r.first), nil))
			// The commit ends at the stamp of its last sample, below an earlier one.
			Expect(MustSucceed2(w.Commit(ctx, nil))).
				To(Equal(telem.TimeStamp(r.stamps[r.first-1])*telem.SecondTS + 1))
			Expect(w.Close(ctx)).To(Succeed())
			held.release()
			late := r
			late.data = lateKey
			expect := func(p pass) {
				GinkgoHelper()
				p.rounds(1)
				r.expectSeconds(ctx, p.DB, want)
				late.expectSeconds(ctx, p.DB, wantLate)
				Expect(checkFiles(disk, r.index)).To(HaveEach(1))
				p.close()
			}
			expect(held.pass)
			expect(openPass(ctx, disk, nil, cesium.WithReadsChecked()))
		},
		Entry("in its last sample",
			fallenRoot{index: 1, data: 2, stamps: []int64{1, 3, 2, 4}, first: 3},
			map[int64]int32{1: 1, 3: 2, 4: 4},
			map[int64]int32{1: 101, 3: 102, 4: 0}),
		Entry("twice, the second time in its last sample",
			fallenRoot{index: 1, data: 2, stamps: []int64{1, 5, 2, 6, 3, 7}, first: 5},
			map[int64]int32{1: 1, 5: 2, 6: 4, 7: 6},
			map[int64]int32{1: 101, 5: 102, 6: 104, 7: 0}),
	)

	// holdKeys returns a pass that waits before its first read of an old root: index 1
	// with stamps, and a key from 2 on for each of pointers, whose one pointer holds
	// the samples from its first number up to its second one. With parted, the switch
	// at the open first moves the records of the keys to a part.
	holdKeys := func(
		ctx SpecContext,
		parted bool,
		stamps []int64,
		pointers ...[2]int,
	) (heldPass, xfs.FS) {
		GinkgoHelper()
		keys := make([]oldlayout.Key, 0, 1+len(pointers))
		keys = append(keys, fallenKey(1, 1, stamps, [2]int{0, len(stamps)}))
		for i, pointer := range pointers {
			keys = append(keys, fallenKey(cesium.ChannelKey(i+2), 1, stamps, pointer))
		}
		disk := xfs.NewMem()
		Expect(oldlayout.Write(disk, keys...)).To(Succeed())
		if !parted {
			return holdPass(ctx, disk), disk
		}
		p := holdPass(ctx, disk, cesium.WithPartSize(telem.Byte))
		(&heads{logs: p.logs}).await(2)
		_, head := MustSucceed2(checkpoint.Read(disk, 2))
		for _, ch := range head.Channels {
			Expect(ch.Len()).To(BeZero())
		}
		return p, disk
	}

	// commit stores value at the second at of key 2, with its own writer on index 1.
	commit := func(ctx SpecContext, p heldPass, at int64, value int32) error {
		start := telem.TimeStamp(at) * telem.SecondTS
		w, err := writerOn(ctx, p.DB, 1, start, false, 2)
		if err != nil {
			return err
		}
		frame := telem.UnaryFrame(cesium.ChannelKey(2), telem.NewSeriesV(value))
		if _, _, err = w.Write(ctx, frame, nil); err == nil {
			_, _, err = w.Commit(ctx, nil)
		}
		// A writer closes with the error of its failed write or commit.
		return errors.Join(err, w.Close(ctx))
	}

	// valuesAt returns the samples of key 2 in the second at.
	valuesAt := func(ctx SpecContext, p heldPass, at int64) []int64 {
		GinkgoHelper()
		start := telem.TimeStamp(at) * telem.SecondTS
		return intsOf(MustSucceed(p.Read(ctx, start.SpanRange(telem.Second), 2)), 2)
	}

	DescribeTable("Should keep a sample that a writer commits during the pass at a "+
		"stamp that the cut keeps and the key holds no sample of, and refuse a write "+
		"at a stamp that the cut takes out", func(ctx SpecContext, seconds ...int64) {
		r := fallenRoot{index: 1, data: 2, stamps: fell}
		held, disk := holdKeys(ctx, false, fell, [2]int{0, 2})
		for i, at := range seconds {
			err := commit(ctx, held, at, int32(at))
			// A write at 25 would give key 2 a pointer that starts at a stamp below an
			// earlier one, which a Tombstone of the pass from 25 would reach past.
			switch {
			case at == 30:
				Expect(err).ToNot(HaveOccurred())
			case i == 0:
				Expect(err).To(SatisfyAll(
					MatchError(index.ErrDiscontinuous),
					MatchError(ContainSubstring("does not exist in the index")),
				))
			default:
				// The commit at 30 gives key 2 stored data from just after 20, so a
				// writer at 25 starts inside it.
				Expect(err).To(SatisfyAll(
					MatchError(state.ErrWriteConflict),
					MatchError(ContainSubstring("inside its stored data")),
				))
			}
		}
		held.release()
		expect := func(p pass, cuts int) {
			GinkgoHelper()
			p.rounds(1)
			Expect(p.cuts()).To(HaveLen(cuts))
			r.expectSeconds(ctx, p.DB, map[int64]int32{10: 1, 20: 2, 30: 30, 40: 0})
			Expect(checkFiles(disk, 1, 2)).To(HaveEach(1))
			p.close()
		}
		expect(held.pass, 1)
		// A close writes no checkpoint, so the reopen replays the cut from the log.
		expect(openPass(ctx, disk, nil, cesium.WithReadsChecked()), 0)
	},
		Entry("30", int64(30)),
		Entry("25, then 30", int64(25), int64(30)),
		Entry("30, then 25", int64(30), int64(25)),
	)

	It("Should keep the sample of a key after a fallen stamp that a writer commits at "+
		"during the pass", func(ctx SpecContext) {
		// The conversion finds 50 for key 2, and a writer finds 45, which falls below
		// 50, since each binary search of the stamps takes another path. The cut of 45
		// then reaches 50 in time.
		stamps := []int64{10, 20, 30, 40, 50, 25, 45, 60, 70, 80}
		p, _ := holdKeys(ctx, false, stamps, [2]int{4, 5})
		Expect(commit(ctx, p, 45, 99)).To(Succeed())
		p.release()
		p.rounds(1)
		Expect(p.cuts()).To(HaveLen(1))
		Expect(valuesAt(ctx, p, 50)).To(Equal([]int64{5}))
		Expect(valuesAt(ctx, p, 45)).To(BeEmpty())
	})

	DescribeTable("Should refuse a commit during the pass at a stamp of an unchecked "+
		"clock that the key holds a sample at", func(ctx SpecContext, parted bool) {
		// The pointer of key 2 ends at 25, the stamp of its last sample, so a read by
		// time misses its sample at 30.
		p, _ := holdKeys(ctx, parted, fell, [2]int{0, 4})
		Expect(commit(ctx, p, 30, 99)).To(SatisfyAll(
			MatchError(state.ErrWriteConflict),
			MatchError(
				ContainSubstring("channel <2>: commit of 1 samples at alignment"),
			),
			MatchError(ContainSubstring("on clock stamps with no check yet")),
		))
		p.release()
		p.rounds(1)
		Expect(p.cuts()).To(HaveLen(1))
		Expect(valuesAt(ctx, p, 30)).To(Equal([]int64{3}))
	},
		Entry("in memory", false),
		// The writer loads the records of both keys to check its commit.
		Entry("in a part", true),
	)

	It("Should check a segment of one sample whose record lies in a part", func(
		ctx SpecContext,
	) {
		p, disk := holdKeys(ctx, true, []int64{10}, [2]int{0, 1})
		p.release()
		p.rounds(1)
		Expect(checkFiles(disk, 1, 2)).To(HaveEach(1))
	})

	It("Should cut a key whose records all lie in a part with the clock that falls",
		func(ctx SpecContext) {
			p, disk := holdKeys(ctx, true, fell, [2]int{0, 5})
			p.release()
			p.rounds(1)
			Expect(p.cuts()).To(HaveLen(1))
			Expect(valuesAt(ctx, p, 25)).To(BeEmpty())
			Expect(valuesAt(ctx, p, 30)).To(Equal([]int64{3}))
			Expect(valuesAt(ctx, p, 40)).To(Equal([]int64{5}))
			Expect(checkFiles(disk, 1, 2)).To(HaveEach(1))
		},
	)

	It(
		"Should cut a clock that falls after a delete of a channel with all its "+
			"records in a part",
		func(ctx SpecContext) {
			p, _ := holdKeys(ctx, true, fell, [2]int{0, 5}, [2]int{0, 5})
			Expect(p.Delete([]cesium.ChannelKey{3})).To(Succeed())
			p.release()
			// A round that meets the delete before its Drop leaves the cut to the next.
			Eventually(func() []map[string]any {
				p.fake.Advance(tryInterval)
				return p.cuts()
			}).Should(HaveLen(1))
			Expect(p.logs.FilterMessage(failedCheck).AllUntimed()).To(BeEmpty())
			Expect(valuesAt(ctx, p, 25)).To(BeEmpty())
			Expect(valuesAt(ctx, p, 40)).To(Equal([]int64{5}))
		},
	)

	It("Should report no cut when a delete takes the samples of the clock before the "+
		"cut", func(ctx SpecContext) {
		p, _ := holdKeys(ctx, false, fell, [2]int{0, 5})
		keys := []cesium.ChannelKey{1, 2}
		Expect(p.DeleteTimeRange(ctx, keys, nil, telem.TimeRangeMax)).To(Succeed())
		p.release()
		p.rounds(1)
		Expect(p.cuts()).To(BeEmpty())
	})

	It("Should keep the new samples of a key on a second clock when the pass cuts its "+
		"first clock at the same times", func(ctx SpecContext) {
		p, _ := holdKeys(ctx, true, fell, [2]int{0, 5})
		Expect(p.DeleteTimeRange(
			ctx, []cesium.ChannelKey{2}, nil, telem.TimeRangeMax,
		)).To(Succeed())
		w := MustSucceed(writerOn(ctx, p.DB, 3, 10*telem.SecondTS, false, 3, 2))
		// The cut of the stamp 25 takes the times after 30 and before 40.
		seconds := []int64{10, 20, 30, 35, 40}
		for _, s := range seconds {
			mustWrite(ctx, w, telem.MultiFrame(
				[]cesium.ChannelKey{3, 2},
				[]telem.Series{
					telem.NewSeriesSecondsTSV(telem.TimeStamp(s)),
					telem.NewSeriesV(int32(s)),
				},
			))
			Expect(w.EndDomain(ctx, nil)).To(BeFalse())
		}
		Expect(w.Close(ctx)).To(Succeed())
		p.release()
		p.rounds(1)
		for _, s := range seconds {
			Expect(valuesAt(ctx, p, s)).To(Equal([]int64{s}))
		}
		Expect(p.cuts()).To(HaveLen(1))
	})

	It(
		"Should refuse a delete that cuts a pointer above its last stamp until the "+
			"pass checks the clock",
		func(ctx SpecContext) {
			// The stamps fall from 30 to 25, so the pointer of key 2 from 10 to 25
			// holds 30, and its next pointer starts at 27, below 30. The search of the
			// pointer for the end of the delete, 22, finds 30.
			r := fallenRoot{
				index:  1,
				data:   2,
				stamps: []int64{10, 20, 30, 25, 27, 40, 50},
				first:  4,
			}
			disk := xfs.NewMem()
			r.write(disk)
			p := holdPass(ctx, disk)
			tr := (15 * telem.SecondTS).Range(22 * telem.SecondTS)
			cut := func() error {
				return p.DeleteTimeRange(ctx, []cesium.ChannelKey{2}, nil, tr)
			}
			Expect(cut()).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("channel <2>")),
				MatchError(
					ContainSubstring("once the check has checked those samples"),
				),
			))
			Expect(valuesAt(ctx, p, 20)).To(Equal([]int64{2}))
			p.release()
			p.rounds(1)
			Expect(cut()).To(Succeed())
			Expect(valuesAt(ctx, p, 10)).To(Equal([]int64{1}))
			Expect(valuesAt(ctx, p, 20)).To(BeEmpty())
			Expect(valuesAt(ctx, p, 30)).To(Equal([]int64{3}))
		},
	)
})
