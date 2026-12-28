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
	"cmp"
	"context"
	"encoding/binary"
	"fmt"
	"slices"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	. "github.com/synnaxlabs/alamos/testutil"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/checkpoint"
	"github.com/synnaxlabs/cesium/internal/index"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/rewrite"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/cesium/testutil/oldlayout"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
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

// fallenRoot is an old root of an index and an int32 key that the index times. The
// index has one pointer, and the int32 key has two.
type fallenRoot struct {
	index, data cesium.ChannelKey
	// stamps are the seconds of the samples of the index. Sample i of data is i + 1.
	stamps []int64
	// first is the number of samples of data in its first pointer.
	first int
	// from and to bound the samples in the second pointer of data. Zero stands for
	// the sample after the first pointer, and for the end of the stamps. Data has no
	// second pointer when it would hold no sample.
	from, to int
	// split, when not zero, is the first sample of the second pointer of the index.
	split int
}

// write writes r to fs on the old layout.
func (r fallenRoot) write(fs xfs.FS) {
	GinkgoHelper()
	n := len(r.stamps)
	index := [][2]int{{0, n}}
	if r.split > 0 {
		index = [][2]int{{0, r.split}, {r.split, n}}
	}
	data := [][2]int{{0, r.first}}
	if from, to := cmp.Or(r.from, r.first), cmp.Or(r.to, n); from < to {
		data = append(data, [2]int{from, to})
	}
	Expect(oldlayout.Write(
		fs,
		fallenKey(r.index, r.index, r.stamps, index...),
		fallenKey(r.data, r.index, r.stamps, data...),
	)).To(Succeed())
}

// fallenKey returns the old layout of key, whose samples index times at the seconds
// stamps: the stamps of index itself, and int32 samples of another key, where sample i
// is i + 1. Each pointer holds the samples from its first number up to its second one,
// and has the end that the stamp of its last sample gives it.
func fallenKey(
	key, index cesium.ChannelKey,
	stamps []int64,
	pointers ...[2]int,
) oldlayout.Key {
	k := oldlayout.Key{
		Channel: oldlayout.Channel{
			Name:     fmt.Sprintf("channel_%d", key),
			DataType: telem.Int32T,
			Key:      key,
			Index:    index,
			IsIndex:  key == index,
			Version:  3,
		},
		Counter: 1,
	}
	if key == index {
		k.Channel.DataType = telem.TimestampT
	}
	var samples []byte
	for i, s := range stamps {
		if key == index {
			stamp := uint64(telem.TimeStamp(s) * telem.SecondTS)
			samples = binary.LittleEndian.AppendUint64(samples, stamp)
		} else {
			samples = binary.LittleEndian.AppendUint32(samples, uint32(i+1))
		}
	}
	k.Files = map[uint16][]byte{1: samples}
	density := len(samples) / len(stamps)
	for _, p := range pointers {
		k.Pointers = append(k.Pointers, oldlayout.Pointer{
			Start:  telem.TimeStamp(stamps[p[0]]) * telem.SecondTS,
			End:    telem.TimeStamp(stamps[p[1]-1])*telem.SecondTS + 1,
			File:   1,
			Offset: uint32(p[0] * density),
			Size:   uint32((p[1] - p[0]) * density),
		})
	}
	return k
}

// second is what a read of one second of a fallenRoot returns.
type second struct {
	stamps []int64
	values []int32
}

// seconds returns what a read of each second of r returns, without the empty ones.
func (r fallenRoot) seconds(
	ctx context.Context,
	db *cesium.DB,
) (map[int64]second, error) {
	out := make(map[int64]second)
	for s := range slices.Max(r.stamps) + 1 {
		start := telem.TimeStamp(s) * telem.SecondTS
		fr, err := db.Read(ctx, start.SpanRange(telem.Second), r.index, r.data)
		if err != nil {
			return nil, err
		}
		var got second
		for _, series := range fr.Get(r.index).Series {
			for i := range int(series.Len()) {
				stamp := series.ValueAt[telem.TimeStamp](i)
				got.stamps = append(got.stamps, int64(stamp/telem.SecondTS))
			}
		}
		for _, series := range fr.Get(r.data).Series {
			for i := range int(series.Len()) {
				got.values = append(got.values, series.ValueAt[int32](i))
			}
		}
		if len(got.stamps)+len(got.values) > 0 {
			out[s] = got
		}
	}
	return out, nil
}

// keptSeconds returns the seconds of a fallenRoot that holds want, the value at each
// second, or 0 where only the index has a sample, and nothing else.
func keptSeconds(want map[int64]int32) map[int64]second {
	out := make(map[int64]second, len(want))
	for s, value := range want {
		kept := second{stamps: []int64{s}}
		if value != 0 {
			kept.values = []int32{value}
		}
		out[s] = kept
	}
	return out
}

var _ = Describe("Check pass after a clock fell back, on the pointer log", func() {
	DescribeTable(
		"Should end each pointer at the last stamp that it keeps, so that a "+
			"read by time finds each sample at its own stamp",
		func(
			ctx SpecContext,
			r fallenRoot,
			want map[int64]int32,
		) {
			disk := xfs.NewMem()
			r.write(disk)
			ins, logs := ObservedInstrumentation(zapcore.DebugLevel)
			db, closeDB := startPass(
				ctx,
				disk,
				func() {},
				cesium.WithInstrumentation(ins),
			)
			Eventually(counted(logs, roundDone)).Should(Equal(1))
			Expect(logs.FilterMessage(failedCheck).AllUntimed()).To(BeEmpty())
			Expect(r.seconds(ctx, db)).To(Equal(keptSeconds(want)))
			Expect(checkFiles(disk, r.index, r.data)).
				To(Equal(map[cesium.ChannelKey]int{r.index: 1, r.data: 1}))
			closeDB()
			// A close writes no checkpoint, so the reopen replays the cuts from the
			// log.
			db, _ = startPass(
				ctx,
				disk,
				func() {},
				cesium.WithInstrumentation(ins),
				cesium.WithReadsChecked(),
			)
			Eventually(counted(logs, roundDone)).Should(Equal(2))
			Expect(logs.FilterMessage(failedCheck).AllUntimed()).To(BeEmpty())
			Expect(r.seconds(ctx, db)).To(Equal(keptSeconds(want)))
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
			"in the last sample of the last index pointer, which rises from the stamps "+
				"before them",
			fallenRoot{index: 1, data: 2, stamps: []int64{2, 4, 6, 8, 3}, first: 5},
			map[int64]int32{2: 1, 4: 2, 6: 3, 8: 4},
		),
	)

	It("Should finish a cut of several entries after a crash between them, and check "+
		"the segment only after the last one", func(ctx SpecContext) {
		r := fallenRoot{index: 1, data: 2, stamps: aboveLast, first: 9, split: 9}
		disk := MustSucceed(fault.New(fault.Config{}))
		r.write(disk)
		hold := &holdFS{FS: disk}
		_, closeDB := startPass(ctx, hold, func() {
			// The first entry cuts 107 at the end of the first pointer of the index,
			// which raises its last stamp to 112. The second one cuts 109, after 111
			// and up to 112.
			hold.hold(binary.LittleEndian.AppendUint64(
				binary.LittleEndian.AppendUint64(nil, uint64(111*telem.SecondTS+1)),
				uint64(112*telem.SecondTS),
			))
		})
		DeferCleanup(hold.unhold)
		Eventually(hold.waiting).Should(Receive())
		image := MustSucceed(disk.Crash(fault.CrashConfig{EntrySurvivalRate: 1}))
		hold.unhold()
		closeDB()
		Expect(checkFiles(image, r.index)).
			To(Equal(map[cesium.ChannelKey]int{r.index: 0}))
		ins, logs := ObservedInstrumentation(zapcore.DebugLevel)
		db, _ := startPass(ctx, image, func() {}, cesium.WithInstrumentation(ins))
		Eventually(counted(logs, roundDone)).Should(Equal(1))
		Expect(logs.FilterMessage(failedCheck).AllUntimed()).To(BeEmpty())
		Expect(r.seconds(ctx, db)).To(Equal(keptSeconds(keptAboveLast)))
		Expect(checkFiles(image, r.index)).
			To(Equal(map[cesium.ChannelKey]int{r.index: 1}))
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
		ins, logs := ObservedInstrumentation(zapcore.DebugLevel)
		keys := []cesium.ChannelKey{r.index, r.data}
		want := map[cesium.ChannelKey][]byte{
			r.index: telem.NewSeriesSecondsTSV(stamps...).Data,
			r.data:  telem.NewSeries(values).Data,
		}
		db, closeDB := startPass(ctx, disk, func() {}, cesium.WithInstrumentation(ins))
		Eventually(counted(logs, roundDone)).Should(Equal(1))
		Expect(counted(logs, riseCut)()).To(BeZero())
		tr.Start, tr.End = tr.Start*telem.SecondTS, tr.End*telem.SecondTS
		Expect(db.DeleteTimeRange(ctx, keys, nil, tr)).To(Succeed())
		Expect(dataOf(ctx, db, keys)).To(Equal(want))
		closeDB()
		db, _ = startPass(
			ctx,
			disk,
			func() {},
			cesium.WithInstrumentation(ins),
			cesium.WithReadsChecked(),
		)
		Eventually(counted(logs, roundDone)).Should(Equal(2))
		Expect(dataOf(ctx, db, keys)).To(Equal(want))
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
		"the stamp before the cut lies below the first one of the pointer",
		func(ctx SpecContext) {
			r := fallenRoot{index: 1, data: 2, stamps: []int64{5, 3, 7, 8, 9}, first: 4}
			disk := xfs.NewMem()
			r.write(disk)
			gate := newOpGateFS(disk)
			ins, logs := ObservedInstrumentation(zapcore.DebugLevel)
			keys := []cesium.ChannelKey{r.index, r.data}
			db, closeDB := startPass(
				ctx,
				gate,
				func() { gate.arm("read", ".domain") },
				cesium.WithInstrumentation(ins),
			)
			Eventually(gate.waiting).Should(Receive())
			// The search of the left cut ends after the stamp 3.
			tr := telem.TimeRange{Start: 6 * telem.SecondTS, End: 9 * telem.SecondTS}
			Expect(db.DeleteTimeRange(ctx, keys, nil, tr)).To(Succeed())
			close(gate.release)
			Eventually(counted(logs, roundDone)).Should(Equal(1))
			closeDB()
			db, _ = startPass(
				ctx,
				disk,
				func() {},
				cesium.WithInstrumentation(ins),
				cesium.WithReadsChecked(),
			)
			Eventually(counted(logs, roundDone)).Should(Equal(2))
			Expect(dataOf(ctx, db, keys)).To(Equal(map[cesium.ChannelKey][]byte{
				r.index: telem.NewSeriesSecondsTSV(5, 9).Data,
				r.data:  telem.NewSeries([]int32{1, 5}).Data,
			}))
		},
	)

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
		ins, logs := ObservedInstrumentation(zapcore.DebugLevel)
		db, _ := startPass(ctx, disk, func() {}, cesium.WithInstrumentation(ins))
		Eventually(counted(logs, roundDone)).Should(Equal(1))
		Expect(write(
			ctx,
			db,
			start*telem.SecondTS,
			telem.MultiFrame(
				[]cesium.ChannelKey{key},
				[]telem.Series{telem.NewSeries([]int64{7, 8})},
			),
			withIndex(r.index, key, telem.Int64T)...,
		)).To(Succeed())
		Expect(dataOf(ctx, db, []cesium.ChannelKey{key})).To(Equal(
			map[cesium.ChannelKey][]byte{key: telem.NewSeries([]int64{7, 8}).Data},
		))
	},
		Entry("a repeat of the first stamp",
			[]int64{1, 1, 1, 2, 3}, telem.TimeStamp(1)),
		Entry("a repeat of the last stamp",
			[]int64{1, 2, 3, 3, 3}, telem.TimeStamp(2)),
	)

	It("Should cut the last spans first when the cuts of a pointer need two entries",
		func(ctx SpecContext) {
			// An entry holds 1,365 cuts of the two keys, so the second one holds only
			// that of the first fall. The number of samples makes the search of the
			// conversion find the second pointer at the stamp 4.
			const falls = 1365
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
			ins, logs := ObservedInstrumentation(zapcore.DebugLevel)
			for round := range 2 {
				db, closeDB := startPass(
					ctx,
					disk,
					func() {},
					cesium.WithInstrumentation(ins),
					cesium.WithLogDeleteReserve(log.MinDeleteReserve),
				)
				Eventually(counted(logs, roundDone)).Should(Equal(round + 1))
				Expect(logs.FilterMessage(failedCheck).AllUntimed()).To(BeEmpty())
				Expect(dataOf(ctx, db, []cesium.ChannelKey{r.index, r.data})).
					To(Equal(kept))
				closeDB()
			}
			cuts := logs.FilterMessage(riseCut).AllUntimed()
			Expect(cuts).To(HaveLen(1))
			Expect(cuts[0].ContextMap()).
				To(HaveKeyWithValue("samples", int64(falls+3)))
		},
	)

	It(
		"Should cut the index after a reopen when an earlier open checked the timed key "+
			"only",
		func(ctx SpecContext) {
			r := fallenRoot{index: 1, data: 2, stamps: []int64{1, 3, 2, 4}, first: 3}
			disk := xfs.NewMem()
			r.write(disk)
			flip := &flipFS{FS: disk}
			ins, logs := ObservedInstrumentation(zapcore.DebugLevel)
			_, closeDB := startPass(
				ctx,
				flip,
				func() { flip.arm("1/1.domain", 1, 2, 3) },
				cesium.WithInstrumentation(ins),
			)
			Eventually(counted(logs, roundDone)).Should(Equal(1))
			Expect(counted(logs, failedRead)()).To(Equal(1))
			Expect(counted(logs, riseCut)()).To(BeZero())
			Expect(checkFiles(disk, r.index, r.data)).
				To(Equal(map[cesium.ChannelKey]int{r.index: 0, r.data: 1}))
			closeDB()
			db, _ := startPass(ctx, disk, func() {}, cesium.WithInstrumentation(ins))
			Eventually(counted(logs, roundDone)).Should(Equal(2))
			Expect(logs.FilterMessage(failedCheck).AllUntimed()).To(BeEmpty())
			Expect(counted(logs, riseCut)()).To(Equal(1))
			Expect(r.seconds(ctx, db)).
				To(Equal(keptSeconds(map[int64]int32{1: 1, 3: 2, 4: 4})))
			Expect(checkFiles(disk, r.index, r.data)).
				To(Equal(map[cesium.ChannelKey]int{r.index: 1, r.data: 1}))
		},
	)

	DescribeTable(
		"Should cut the samples that a writer stored against the stamps of a "+
			"clock that fell back, before the pass",
		func(
			ctx SpecContext,
			r fallenRoot,
			want, wantLate map[int64]int32,
		) {
			const lateKey cesium.ChannelKey = 3
			disk := xfs.NewMem()
			r.write(disk)
			gate := newOpGateFS(disk)
			ins, logs := ObservedInstrumentation(zapcore.DebugLevel)
			db, closeDB := startPass(
				ctx,
				gate,
				func() { gate.arm("read", ".domain") },
				cesium.WithInstrumentation(ins),
			)
			Eventually(gate.waiting).Should(Receive())
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: []cesium.ChannelKey{lateKey},
				Types:    testutil.Types(withIndex(r.index, lateKey, telem.Int32T)...),
				Clock:    r.index,
				Start:    telem.TimeStamp(r.stamps[0]) * telem.SecondTS,
			}))
			values := make([]int32, r.first)
			for i := range values {
				values[i] = int32(101 + i)
			}
			MustSucceed2(w.Write(
				ctx,
				telem.UnaryFrame(lateKey, telem.NewSeriesV(values...)),
				nil,
			))
			// The commit ends at the stamp of its last sample, below an earlier one.
			Expect(MustSucceed2(w.Commit(ctx, nil))).
				To(Equal(telem.TimeStamp(r.stamps[r.first-1])*telem.SecondTS + 1))
			Expect(w.Close(ctx)).To(Succeed())
			late := r
			late.data = lateKey
			keptLate := keptSeconds(wantLate)
			for s := range want {
				if _, ok := keptLate[s]; !ok {
					keptLate[s] = second{stamps: []int64{s}}
				}
			}
			kept := func(db *cesium.DB) {
				GinkgoHelper()
				Expect(logs.FilterMessage(failedCheck).AllUntimed()).To(BeEmpty())
				Expect(r.seconds(ctx, db)).To(Equal(keptSeconds(want)))
				Expect(late.seconds(ctx, db)).To(Equal(keptLate))
				Expect(checkFiles(disk, r.index)).
					To(Equal(map[cesium.ChannelKey]int{r.index: 1}))
			}
			close(gate.release)
			Eventually(counted(logs, roundDone)).Should(Equal(1))
			kept(db)
			closeDB()
			db, _ = startPass(
				ctx,
				disk,
				func() {},
				cesium.WithInstrumentation(ins),
				cesium.WithReadsChecked(),
			)
			Eventually(counted(logs, roundDone)).Should(Equal(2))
			kept(db)
		},
		Entry("in its last sample",
			fallenRoot{index: 1, data: 2, stamps: []int64{1, 3, 2, 4}, first: 3},
			map[int64]int32{1: 1, 3: 2, 4: 4},
			map[int64]int32{1: 101, 3: 102}),
		Entry("twice, the second time in its last sample",
			fallenRoot{index: 1, data: 2, stamps: []int64{1, 5, 2, 6, 3, 7}, first: 5},
			map[int64]int32{1: 1, 5: 2, 6: 4, 7: 6},
			map[int64]int32{1: 101, 5: 102, 6: 104}),
	)

	It("Should hold the cut while a writer claims the stamp that the cut raises a "+
		"pointer to", func(ctx SpecContext) {
		const tryInterval = time.Minute
		// The second pointer of key 2 skips a sample, so it does not go on with the
		// first one, and the time from 2 up to 5 holds no stored data of key 2.
		r := fallenRoot{
			index:  1,
			data:   2,
			stamps: []int64{1, 3, 2, 4, 5},
			first:  3,
			from:   4,
		}
		disk := xfs.NewMem()
		r.write(disk)
		gate := newOpGateFS(disk)
		fake := timetestutil.NewClock(time.Unix(0, 0))
		ins, logs := ObservedInstrumentation(zapcore.DebugLevel)
		db, _ := startPass(
			ctx,
			gate,
			func() { gate.arm("read", ".domain") },
			cesium.WithInstrumentation(ins),
			cesium.WithClock(fake),
			cesium.WithGCConfig(
				rewrite.GCConfig{Rate: unpaced, TryInterval: tryInterval},
			),
		)
		Eventually(gate.waiting).Should(Receive())
		awaitSwitchArmed(fake)
		base := fake.Pending()
		// The first pointer of the key ends at 2, so the writer opens after it, and its
		// claim holds 3 only. The cut takes out no time before the stamp after 3.
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: []cesium.ChannelKey{r.data},
			Types:    testutil.Types(withIndex(r.index, r.data, telem.Int32T)...),
			Clock:    r.index,
			Start:    3 * telem.SecondTS,
			Bounded:  true,
		}))
		close(gate.release)
		Eventually(counted(logs, roundDone)).Should(Equal(1))
		Expect(counted(logs, heldCut)()).To(Equal(1))
		Expect(counted(logs, riseCut)()).To(BeZero())
		Expect(w.Close(ctx)).To(Succeed())
		Eventually(fake.Pending).Should(Equal(base + 1))
		fake.Advance(tryInterval)
		Eventually(counted(logs, roundDone)).Should(Equal(2))
		Expect(counted(logs, riseCut)()).To(Equal(1))
		Expect(r.seconds(ctx, db)).
			To(Equal(keptSeconds(map[int64]int32{1: 1, 3: 2, 4: 0, 5: 5})))
	})

	// changeDuringPass writes an old root of keys, holds the pass before its first
	// read, and calls change. With parted, the switch at the open first moves the
	// records of the keys to a part. It returns the database once the pass ends a
	// round.
	changeDuringPass := func(
		ctx SpecContext,
		parted bool,
		keys []oldlayout.Key,
		change func(*cesium.DB),
		opts ...cesium.Option,
	) (*cesium.DB, xfs.FS, *observer.ObservedLogs, func()) {
		GinkgoHelper()
		disk := xfs.NewMem()
		Expect(oldlayout.Write(disk, keys...)).To(Succeed())
		gate := newOpGateFS(disk)
		ins, logs := ObservedInstrumentation(zapcore.DebugLevel)
		opts = append(opts, cesium.WithInstrumentation(ins))
		if parted {
			opts = append(opts, cesium.WithPartSize(telem.Byte))
		}
		db, closeDB := startPass(
			ctx,
			gate,
			func() { gate.arm("read", ".domain") },
			opts...,
		)
		Eventually(gate.waiting).Should(Receive())
		if parted {
			(&heads{logs: logs}).await(2)
			_, head := MustSucceed2(checkpoint.Read(disk, 2))
			for _, ch := range head.Channels {
				Expect(ch.Len()).To(BeZero())
			}
		}
		change(db)
		close(gate.release)
		Eventually(counted(logs, roundDone)).Should(BeNumerically(">=", 1))
		return db, disk, logs, closeDB
	}

	// commitDuringPass is changeDuringPass of index 1, with the stamps in seconds, and
	// of key 2 with one pointer over the samples from pointer[0] up to pointer[1]. It
	// makes each of commits, a second and a value, in order, each with its own writer
	// of key 2 with the index as its clock, and also returns the errors of each writer.
	commitDuringPass := func(
		ctx SpecContext,
		stamps []int64,
		pointer [2]int,
		parted bool,
		commits ...[2]int64,
	) (*cesium.DB, xfs.FS, *observer.ObservedLogs, func(), []error) {
		GinkgoHelper()
		errs := make([]error, len(commits))
		change := func(db *cesium.DB) {
			for i, c := range commits {
				w, err := db.OpenWriter(ctx, cesium.WriterConfig{
					Channels: []cesium.ChannelKey{2},
					Types:    testutil.Types(withIndex(1, 2, telem.Int32T)...),
					Clock:    1,
					Start:    telem.TimeStamp(c[0]) * telem.SecondTS,
				})
				if err != nil {
					errs[i] = err
					continue
				}
				frame := telem.UnaryFrame(
					cesium.ChannelKey(2),
					telem.NewSeriesV(int32(c[1])),
				)
				if _, _, err = w.Write(ctx, frame, nil); err == nil {
					_, _, err = w.Commit(ctx, nil)
				}
				// A writer closes with the error of its failed write or commit.
				errs[i] = errors.Join(err, w.Close(ctx))
			}
		}
		db, disk, logs, closeDB := changeDuringPass(
			ctx,
			parted,
			[]oldlayout.Key{
				fallenKey(1, 1, stamps, [2]int{0, len(stamps)}),
				fallenKey(2, 1, stamps, pointer),
			},
			change,
		)
		return db, disk, logs, closeDB, errs
	}

	// valuesAt returns the samples of key 2 in the second at.
	valuesAt := func(ctx SpecContext, db *cesium.DB, at int64) []int32 {
		GinkgoHelper()
		start := telem.TimeStamp(at) * telem.SecondTS
		fr := MustSucceed(db.Read(ctx, start.SpanRange(telem.Second), 2))
		var out []int32
		for _, series := range fr.Get(2).Series {
			for i := range int(series.Len()) {
				out = append(out, series.ValueAt[int32](i))
			}
		}
		return out
	}

	It(
		"Should keep a sample that a writer commits during the pass at a stamp that the "+
			"cut keeps and the key holds no sample of",
		func(ctx SpecContext) {
			stamps := []int64{10, 20, 30, 25, 40}
			db, disk, logs, closeDB, errs := commitDuringPass(
				ctx,
				stamps,
				[2]int{0, 2},
				false,
				[2]int64{30, 99},
			)
			Expect(errs).To(Equal([]error{nil}))
			r := fallenRoot{index: 1, data: 2, stamps: stamps}
			want := keptSeconds(map[int64]int32{10: 1, 20: 2, 30: 99, 40: 0})
			checked := func(db *cesium.DB, logs *observer.ObservedLogs) {
				GinkgoHelper()
				Expect(logs.FilterMessage(failedCheck).AllUntimed()).To(BeEmpty())
				Expect(r.seconds(ctx, db)).To(Equal(want))
				Expect(checkFiles(disk, 1, 2)).
					To(Equal(map[cesium.ChannelKey]int{1: 1, 2: 1}))
			}
			Expect(counted(logs, riseCut)()).To(Equal(1))
			checked(db, logs)
			closeDB()
			// A close writes no checkpoint, so the reopen replays the cut from the log.
			ins, logs := ObservedInstrumentation(zapcore.DebugLevel)
			db, _ = startPass(
				ctx,
				disk,
				func() {},
				cesium.WithInstrumentation(ins),
				cesium.WithReadsChecked(),
			)
			Eventually(counted(logs, roundDone)).Should(Equal(1))
			checked(db, logs)
		},
	)

	DescribeTable(
		"Should keep a sample that a writer commits during the pass at a stamp "+
			"that the cut keeps, and refuse a write at a stamp that the cut takes out",
		func(ctx SpecContext, commits ...[2]int64) {
			// A write at 25 would give key 2 a pointer that starts at a stamp below an
			// earlier one, which a Tombstone of the pass from 25 would reach past.
			db, _, logs, _, errs := commitDuringPass(
				ctx,
				[]int64{10, 20, 30, 25, 40},
				[2]int{0, 2},
				false,
				commits...,
			)
			Expect(errs).To(HaveLen(2))
			for i, c := range commits {
				switch {
				case c[0] == 30:
					Expect(errs[i]).ToNot(HaveOccurred())
				case i == 0:
					Expect(errs[i]).To(SatisfyAll(
						MatchError(index.ErrDiscontinuous),
						MatchError(ContainSubstring("does not exist in the index")),
					))
				default:
					// The commit at 30 gives key 2 stored data from just after 20, so a
					// writer at 25 starts inside it.
					Expect(errs[i]).To(SatisfyAll(
						MatchError(state.ErrWriteConflict),
						MatchError(ContainSubstring("inside its stored data")),
					))
				}
			}
			Expect(counted(logs, riseCut)()).To(Equal(1))
			Expect(valuesAt(ctx, db, 25)).To(BeEmpty())
			Expect(valuesAt(ctx, db, 30)).To(Equal([]int32{99}))
		},
		Entry("25, then 30", [2]int64{25, 98}, [2]int64{30, 99}),
		Entry("30, then 25", [2]int64{30, 99}, [2]int64{25, 98}),
	)

	It("Should keep the sample of a key after a fallen stamp that a writer commits at "+
		"during the pass", func(ctx SpecContext) {
		// The conversion finds 50 for key 2, and a writer finds 45, which falls below
		// 50, since each binary search of the stamps takes another path. The cut of 45
		// then reaches 50 in time.
		db, _, logs, _, errs := commitDuringPass(
			ctx,
			[]int64{10, 20, 30, 40, 50, 25, 45, 60, 70, 80},
			[2]int{4, 5},
			false,
			[2]int64{45, 99},
		)
		Expect(errs).To(Equal([]error{nil}))
		Expect(counted(logs, riseCut)()).To(Equal(1))
		Expect(logs.FilterMessage(failedCheck).AllUntimed()).To(BeEmpty())
		Expect(valuesAt(ctx, db, 50)).To(Equal([]int32{5}))
		Expect(valuesAt(ctx, db, 45)).To(BeEmpty())
	})

	It("Should refuse a commit during the pass at a stamp of an unchecked clock that "+
		"the key holds a sample at", func(ctx SpecContext) {
		// The pointer of key 2 ends at 25, the stamp of its last sample, so a read by
		// time misses its sample at 30.
		db, _, logs, _, errs := commitDuringPass(
			ctx,
			[]int64{10, 20, 30, 25, 40},
			[2]int{0, 4},
			false,
			[2]int64{30, 99},
		)
		Expect(errs).To(HaveLen(1))
		Expect(errs[0]).To(SatisfyAll(
			MatchError(state.ErrWriteConflict),
			MatchError(ContainSubstring("key 2 holds the sample at alignment")),
		))
		Expect(counted(logs, riseCut)()).To(Equal(1))
		Expect(valuesAt(ctx, db, 30)).To(Equal([]int32{3}))
	})

	It("Should refuse a commit during the pass at a stamp of an unchecked clock that "+
		"the key holds a sample at in a part", func(ctx SpecContext) {
		// The switch at the open moves the records of both keys to a part, so the
		// writer loads them to check its commit.
		db, _, logs, _, errs := commitDuringPass(
			ctx,
			[]int64{10, 20, 30, 25, 40},
			[2]int{0, 4},
			true,
			[2]int64{30, 99},
		)
		Expect(errs).To(HaveLen(1))
		Expect(errs[0]).To(SatisfyAll(
			MatchError(state.ErrWriteConflict),
			MatchError(ContainSubstring("key 2 holds the sample at alignment")),
		))
		Expect(counted(logs, riseCut)()).To(Equal(1))
		Expect(valuesAt(ctx, db, 30)).To(Equal([]int32{3}))
	})

	It(
		"Should cut a key whose records all lie in a part with the clock that falls",
		func(ctx SpecContext) {
			db, disk, logs, _, _ := commitDuringPass(
				ctx,
				[]int64{10, 20, 30, 25, 40},
				[2]int{0, 5},
				true,
			)
			Expect(logs.FilterMessage(failedCheck).AllUntimed()).To(BeEmpty())
			Expect(counted(logs, riseCut)()).To(Equal(1))
			Expect(valuesAt(ctx, db, 25)).To(BeEmpty())
			Expect(valuesAt(ctx, db, 30)).To(Equal([]int32{3}))
			Expect(valuesAt(ctx, db, 40)).To(Equal([]int32{5}))
			Expect(checkFiles(disk, 1, 2)).
				To(Equal(map[cesium.ChannelKey]int{1: 1, 2: 1}))
		},
	)

	It(
		"Should cut a clock that falls after a delete of a channel with all its records "+
			"in a part",
		func(ctx SpecContext) {
			stamps := []int64{10, 20, 30, 25, 40}
			db, _, logs, _ := changeDuringPass(
				ctx,
				true,
				[]oldlayout.Key{
					fallenKey(1, 1, stamps, [2]int{0, 5}),
					fallenKey(2, 1, stamps, [2]int{0, 5}),
					fallenKey(3, 1, stamps, [2]int{0, 5}),
				},
				func(db *cesium.DB) {
					Expect(db.Delete([]cesium.ChannelKey{3})).To(Succeed())
				},
				cesium.WithGCConfig(
					rewrite.GCConfig{Rate: unpaced, TryInterval: 10 * time.Millisecond},
				),
			)
			// A round that meets the delete before its Drop leaves the cut to the next.
			Eventually(counted(logs, riseCut)).Should(Equal(1))
			Expect(logs.FilterMessage(failedCheck).AllUntimed()).To(BeEmpty())
			Expect(valuesAt(ctx, db, 25)).To(BeEmpty())
			Expect(valuesAt(ctx, db, 40)).To(Equal([]int32{5}))
		},
	)

	It(
		"Should report no cut when a delete takes the samples of the clock before the cut",
		func(ctx SpecContext) {
			stamps := []int64{10, 20, 30, 25, 40}
			_, _, logs, _ := changeDuringPass(
				ctx,
				false,
				[]oldlayout.Key{
					fallenKey(1, 1, stamps, [2]int{0, 5}),
					fallenKey(2, 1, stamps, [2]int{0, 5}),
				},
				func(db *cesium.DB) {
					keys := []cesium.ChannelKey{1, 2}
					Expect(db.DeleteTimeRange(ctx, keys, nil, telem.TimeRangeMax)).
						To(Succeed())
				},
			)
			Expect(logs.FilterMessage(failedCheck).AllUntimed()).To(BeEmpty())
			Expect(counted(logs, riseCut)()).To(BeZero())
		},
	)

	It(
		"Should keep the new samples of a key on a second clock when the pass cuts its "+
			"first clock at the same times",
		func(ctx SpecContext) {
			// The cut of the stamp 25 takes the times after 30 and before 40.
			stamps, seconds := []int64{10, 20, 30, 25, 40}, []int64{10, 20, 30, 35, 40}
			db, _, logs, _ := changeDuringPass(
				ctx,
				true,
				[]oldlayout.Key{
					fallenKey(1, 1, stamps, [2]int{0, 5}),
					fallenKey(2, 1, stamps, [2]int{0, 5}),
				},
				func(db *cesium.DB) {
					keys := []cesium.ChannelKey{2}
					Expect(db.DeleteTimeRange(ctx, keys, nil, telem.TimeRangeMax)).
						To(Succeed())
					w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
						Channels: []cesium.ChannelKey{3, 2},
						Types:    testutil.Types(withIndex(3, 2, telem.Int32T)...),
						Clock:    3,
						Start:    10 * telem.SecondTS,
					}))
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
				},
			)
			for _, s := range seconds {
				Expect(valuesAt(ctx, db, s)).To(Equal([]int32{int32(s)}))
			}
			Expect(logs.FilterMessage(failedCheck).AllUntimed()).To(BeEmpty())
			Expect(counted(logs, riseCut)()).To(Equal(1))
		},
	)

	It(
		"Should refuse a delete that cuts a pointer above its last stamp until the pass "+
			"checks the clock",
		func(ctx SpecContext) {
			// The stamps fall from 30 to 25, so the pointer of key 2 from 10 to 25
			// holds 30, and its next pointer starts at 27, below 30. The search of the
			// pointer for the end of the delete, 22, finds 30.
			stamps := []int64{10, 20, 30, 25, 27, 40, 50}
			disk := xfs.NewMem()
			Expect(oldlayout.Write(
				disk,
				fallenKey(1, 1, stamps, [2]int{0, len(stamps)}),
				fallenKey(2, 1, stamps, [2]int{0, 4}, [2]int{4, len(stamps)}),
			)).To(Succeed())
			gate := newOpGateFS(disk)
			ins, logs := ObservedInstrumentation(zapcore.DebugLevel)
			db, _ := startPass(
				ctx,
				gate,
				func() { gate.arm("read", ".domain") },
				cesium.WithInstrumentation(ins),
			)
			Eventually(gate.waiting).Should(Receive())
			tr := (15 * telem.SecondTS).Range(22 * telem.SecondTS)
			Expect(
				db.DeleteTimeRange(ctx, []cesium.ChannelKey{2}, nil, tr),
			).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("channel <2>")),
				MatchError(
					ContainSubstring("once the check has checked those samples"),
				),
			))
			Expect(valuesAt(ctx, db, 20)).To(Equal([]int32{2}))
			close(gate.release)
			Eventually(counted(logs, roundDone)).Should(Equal(1))
			Expect(
				db.DeleteTimeRange(ctx, []cesium.ChannelKey{2}, nil, tr),
			).To(Succeed())
			Expect(valuesAt(ctx, db, 10)).To(Equal([]int32{1}))
			Expect(valuesAt(ctx, db, 20)).To(BeEmpty())
			Expect(valuesAt(ctx, db, 30)).To(Equal([]int32{3}))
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
		Eventually(counted(logs, roundDone)).Should(Equal(1))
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
