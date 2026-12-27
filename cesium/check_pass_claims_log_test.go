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
	"encoding/binary"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	. "github.com/synnaxlabs/alamos/testutil"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/rewrite"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

var _ = Describe("Claims beside the check pass, on the pointer log", func() {
	const (
		tryInterval                   = time.Minute
		lateKey     cesium.ChannelKey = 9
	)
	var (
		logs *observer.ObservedLogs
		fake *timetestutil.Clock
		opts []cesium.Option
	)
	BeforeEach(func() {
		ins, l := ObservedInstrumentation(zapcore.DebugLevel)
		logs = l
		fake = timetestutil.NewClock(time.Unix(0, 0))
		opts = []cesium.Option{
			cesium.WithInstrumentation(ins),
			cesium.WithClock(fake),
			cesium.WithGCConfig(
				rewrite.GCConfig{Rate: unpaced, TryInterval: tryInterval},
			),
		}
	})

	// typesOn returns the data types of the clock index, and of int32 channels on it:
	// lateKey and each of data.
	typesOn := func(
		index cesium.ChannelKey,
		data ...cesium.ChannelKey,
	) map[cesium.ChannelKey]telem.DataType {
		types := map[cesium.ChannelKey]telem.DataType{
			index:   telem.TimestampT,
			lateKey: telem.Int32T,
		}
		for _, key := range data {
			types[key] = telem.Int32T
		}
		return types
	}
	// frameOf returns a frame of n samples of lateKey, from 101.
	frameOf := func(n int) cesium.Frame {
		values := make([]int32, n)
		for i := range values {
			values[i] = int32(101 + i)
		}
		return telem.UnaryFrame(lateKey, telem.NewSeriesV(values...))
	}
	// retry lets the pass begin its second round, and waits for the end of it.
	retry := func(base int) {
		GinkgoHelper()
		Eventually(fake.Pending).Should(Equal(base + 1))
		fake.Advance(tryInterval)
		Eventually(counted(logs, roundDone)).Should(Equal(2))
		Expect(counted(logs, riseCut)()).To(Equal(1))
		Expect(logs.FilterMessage(failedCheck).AllUntimed()).To(BeEmpty())
	}

	Describe("While the log write of a cut waits", func() {
		var (
			root fallenRoot
			disk *holdFS
			db   *cesium.DB
		)
		BeforeEach(func(ctx SpecContext) {
			root = fallenRoot{
				index:  1,
				data:   2,
				stamps: []int64{1, 3, 2, 4},
				first:  3,
			}
			disk = &holdFS{FS: xfs.NewMem()}
			root.write(disk)
			db, _ = startPass(ctx, disk, func() {
				// The cut of the stamp 2 takes out the time between 3 and 4.
				disk.hold(binary.LittleEndian.AppendUint64(
					binary.LittleEndian.AppendUint64(
						nil,
						uint64(3*telem.SecondTS+1),
					),
					uint64(4*telem.SecondTS),
				))
			}, opts...)
			DeferCleanup(disk.unhold)
			Eventually(disk.waiting).Should(Receive())
		})
		// waits runs call beside the held cut, expects it to wait for the cut, and
		// returns once both ended.
		waits := func(call func() error) {
			GinkgoHelper()
			ended := make(chan error, 1)
			go func() { ended <- call() }()
			Consistently(ended).ShouldNot(Receive())
			disk.unhold()
			Eventually(ended).Should(Receive(BeNil()))
			Eventually(counted(logs, roundDone)).Should(Equal(1))
			Expect(counted(logs, riseCut)()).To(Equal(1))
			Expect(logs.FilterMessage(failedCheck).AllUntimed()).To(BeEmpty())
		}

		It(
			"Should make a delete of the same time wait, and then remove its range",
			func(
				ctx SpecContext,
			) {
				waits(func() error {
					return db.DeleteTimeRange(
						ctx,
						[]cesium.ChannelKey{root.index, root.data},
						nil,
						telem.TimeRange{
							Start: 3 * telem.SecondTS,
							End:   4 * telem.SecondTS,
						},
					)
				})
				Expect(root.seconds(ctx, db)).
					To(Equal(keptSeconds(map[int64]int32{1: 1, 4: 4})))
			},
		)

		It("Should make the open of a writer of the same time wait, and then take its "+
			"commit", func(ctx SpecContext) {
			var w *cesium.Writer
			waits(func() (err error) {
				w, err = db.OpenWriter(ctx, cesium.WriterConfig{
					Channels: []cesium.ChannelKey{root.index, root.data},
					Types:    typesOn(root.index, root.data),
					Clock:    root.index,
					Start:    3*telem.SecondTS + 500*telem.TimeStamp(telem.Millisecond),
				})
				return err
			})
			Expect(w.Close(ctx)).To(Succeed())
		})

		DescribeTable(
			"Should make the open of a writer against the stored stamps wait, "+
				"and then take its samples at the stamps that stay",
			func(
				ctx SpecContext,
				bounded bool,
			) {
				var w *cesium.Writer
				waits(func() (err error) {
					w, err = db.OpenWriter(ctx, cesium.WriterConfig{
						Channels: []cesium.ChannelKey{lateKey},
						Types:    typesOn(root.index),
						Clock:    root.index,
						Start:    telem.SecondTS,
						Bounded:  bounded,
					})
					return err
				})
				MustSucceed2(w.Write(ctx, frameOf(3), nil))
				MustSucceed2(w.Commit(ctx, nil))
				Expect(w.Close(ctx)).To(Succeed())
				late := root
				late.data = lateKey
				Expect(late.seconds(ctx, db)).
					To(Equal(keptSeconds(map[int64]int32{1: 101, 3: 102, 4: 103})))
			},
			Entry("when it claims all later time", false),
			Entry("when it is bounded", true),
		)
	})

	It(
		"Should leave a fallen pointer of a clock while a writer of the clock is open in "+
			"the time that its cut raises, and cut it in the next round",
		func(
			ctx SpecContext,
		) {
			root := fallenRoot{
				index: 1, data: 2,
				stamps: []int64{1, 2, 3, 4, 5, 6, 7, 8, 9, 5, 11, 12, 13, 14, 15},
				first:  10, split: 10,
			}
			disk := xfs.NewMem()
			root.write(disk)
			gate := newOpGateFS(disk)
			db, _ := startPass(
				ctx, gate, func() { gate.arm("read", ".domain") }, opts...,
			)
			Eventually(gate.waiting).Should(Receive())
			awaitSwitchArmed(fake)
			base := fake.Pending()
			// The cut raises the last stamp of the first pointer of the index from 5 to
			// 9.
			at := 7 * telem.SecondTS
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: []cesium.ChannelKey{root.index},
				Types:    typesOn(root.index),
				Clock:    root.index,
				Start:    at,
			}))
			close(gate.release)
			Eventually(counted(logs, roundDone)).Should(Equal(1))
			Expect(counted(logs, heldCut)()).To(Equal(1))
			Expect(counted(logs, riseCut)()).To(BeZero())
			MustSucceed2(w.Write(ctx, telem.UnaryFrame(
				root.index,
				telem.NewSeries([]telem.TimeStamp{at}),
			), nil))
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Close(ctx)).To(Succeed())
			retry(base)
			Expect(root.seconds(ctx, db)).To(Equal(keptSeconds(map[int64]int32{
				1:  1,
				2:  2,
				3:  3,
				4:  4,
				5:  5,
				6:  6,
				7:  0,
				11: 11,
				12: 12,
				13: 13,
				14: 14,
				15: 15,
			})))
		},
	)

	DescribeTable("Should cut a fallen pointer of a clock in the next round when a "+
		"writer of the clock commits in the time of its raise during the pass", func(
		ctx SpecContext,
		next bool,
	) {
		// The first pointer of the index holds the stamps 1 to 9000 and then 5000,
		// over two blocks. With next, a second one holds 10001 to 10005.
		stamps := make([]int64, 0, 9006)
		for s := range int64(9000) {
			stamps = append(stamps, s+1)
		}
		stamps = append(stamps, 5000)
		root := fallenRoot{index: 1, data: 2, first: 1, to: 2}
		if next {
			root.split = len(stamps)
			for s := range int64(5) {
				stamps = append(stamps, 10001+s)
			}
		}
		root.stamps = stamps
		disk := xfs.NewMem()
		root.write(disk)
		gate := newOpGateFS(disk)
		// The pass reads each block two times, and finds the next pointer of the index
		// in its first block. At this rate, the read of a block takes time.
		db, _ := startPass(
			ctx,
			gate,
			func() { gate.armAfter(2, "read", "1/1.domain") },
			append(opts, cesium.WithGCConfig(
				rewrite.GCConfig{Rate: 1 << 40, TryInterval: tryInterval},
			))...,
		)
		Eventually(gate.waiting).Should(Receive())
		awaitSwitchArmed(fake)
		base := fake.Pending()
		at := 7000 * telem.SecondTS
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: []cesium.ChannelKey{root.index},
			Types:    typesOn(root.index),
			Clock:    root.index,
			Start:    at,
		}))
		MustSucceed2(w.Write(ctx, telem.UnaryFrame(
			root.index,
			telem.NewSeries([]telem.TimeStamp{at}),
		), nil))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close(ctx)).To(Succeed())
		// In each round, the rate of the pass makes it wait on the clock before its
		// second block.
		pace := func() {
			GinkgoHelper()
			Eventually(fake.Pending).Should(Equal(base + 1))
			fake.Advance(time.Second)
		}
		close(gate.release)
		pace()
		Eventually(counted(logs, roundDone)).Should(Equal(1))
		Expect(counted(logs, riseCut)()).To(BeZero())
		Eventually(fake.Pending).Should(Equal(base + 1))
		fake.Advance(tryInterval)
		pace()
		Eventually(counted(logs, roundDone)).Should(Equal(2))
		Expect(counted(logs, riseCut)()).To(Equal(1))
		Expect(logs.FilterMessage(failedCheck).AllUntimed()).To(BeEmpty())
		want := map[int64]int32{1: 1, 2: 2}
		for s := int64(3); s <= 7000; s++ {
			want[s] = 0
		}
		if next {
			for s := int64(10001); s <= 10005; s++ {
				want[s] = 0
			}
		}
		Expect(root.seconds(ctx, db)).To(Equal(keptSeconds(want)))
	},
		Entry("below the next pointer", true),
		Entry("in the last pointer", false),
	)

	It("Should leave a segment whose cut meets a delete in flight, and cut it in the "+
		"next round", func(ctx SpecContext) {
		root := fallenRoot{index: 1, data: 2, stamps: []int64{1, 3, 2, 4}, first: 3}
		disk := &holdFS{FS: xfs.NewMem()}
		root.write(disk)
		gate := newOpGateFS(disk)
		db, _ := startPass(
			ctx, gate, func() { gate.arm("read", ".domain") }, opts...,
		)
		Eventually(gate.waiting).Should(Receive())
		awaitSwitchArmed(fake)
		base := fake.Pending()
		tr := telem.TimeRange{Start: telem.SecondTS, End: 2 * telem.SecondTS}
		disk.hold(binary.LittleEndian.AppendUint64(
			binary.LittleEndian.AppendUint64(nil, uint64(tr.Start)),
			uint64(tr.End),
		))
		DeferCleanup(disk.unhold)
		deleted := make(chan error, 1)
		go func() {
			deleted <- db.DeleteTimeRange(
				ctx, []cesium.ChannelKey{root.index, root.data}, nil, tr,
			)
		}()
		Eventually(disk.waiting).Should(Receive())
		close(gate.release)
		Eventually(counted(logs, roundDone)).Should(Equal(1))
		Expect(counted(logs, heldCut)()).To(Equal(1))
		Expect(counted(logs, riseCut)()).To(BeZero())
		Expect(checkFiles(disk, root.index)).
			To(Equal(map[cesium.ChannelKey]int{root.index: 0}))
		disk.unhold()
		Eventually(deleted).Should(Receive(BeNil()))
		retry(base)
		Expect(root.seconds(ctx, db)).
			To(Equal(keptSeconds(map[int64]int32{3: 2, 4: 4})))
		Expect(checkFiles(disk, root.index)).
			To(Equal(map[cesium.ChannelKey]int{root.index: 1}))
	})

	It(
		"Should leave a segment whose stamps an open writer can still write against",
		func(
			ctx SpecContext,
		) {
			disk := MustSucceed(fault.New(fault.Config{}))
			old := writePassRoot(disk)
			// Pointer 1 of the index holds the stamps 11 to 20. The lost one is 15.
			p := indexPointers(disk, passIdx)[1]
			zero(disk, oldFileName(passIdx, p), p.offset+4*8, 8)
			disk.Writeback()
			gate := newOpGateFS(disk)
			db, _ := startPass(
				ctx, gate, func() { gate.arm("read", ".domain") }, opts...,
			)
			Eventually(gate.waiting).Should(Receive())
			awaitSwitchArmed(fake)
			base := fake.Pending()
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: []cesium.ChannelKey{lateKey},
				Types:    typesOn(passIdx),
				Clock:    passIdx,
				Start:    old.stamps[5],
				Bounded:  true,
			}))
			// The samples reach the stamps of pointer 1, which no claim holds yet.
			MustSucceed2(w.Write(ctx, frameOf(12), nil))
			close(gate.release)
			Eventually(counted(logs, roundDone)).Should(Equal(1))
			Expect(counted(logs, heldCut)()).To(Equal(1))
			Expect(counted(logs, riseCut)()).To(BeZero())
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Close(ctx)).To(Succeed())
			retry(base)
			keys := []cesium.ChannelKey{passIdx, passI32, passStr}
			Expect(dataOf(ctx, db, keys)).To(Equal(old.without(14, 15)))
			late := make([]int32, 0, 11)
			for i := range int32(12) {
				// Sample 9 of the writer has the lost stamp.
				if i != 9 {
					late = append(late, 101+i)
				}
			}
			Expect(dataOf(ctx, db, []cesium.ChannelKey{lateKey})).
				To(Equal(map[cesium.ChannelKey][]byte{lateKey: telem.NewSeries(late).Data}))
		},
	)
})
