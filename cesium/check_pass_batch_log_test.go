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
	"encoding/binary"
	"math/rand/v2"
	"strings"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	. "github.com/synnaxlabs/alamos/testutil"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/cesium/testutil/oldlayout"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

// bigLogFS counts the log writes of at least least bytes, without those that fill a new
// log file with zeros.
type bigLogFS struct {
	xfs.FS
	least int
	count atomic.Int32
}

func (f *bigLogFS) Sub(name string) (xfs.FS, error) {
	if name != "" {
		return f.FS.Sub(name)
	}
	return f, nil
}

func (f *bigLogFS) Open(name string, flag int) (xfs.File, error) {
	file, err := f.FS.Open(name, flag)
	if err != nil || !strings.HasSuffix(name, ".log") {
		return file, err
	}
	return bigLogFile{File: file, fs: f}, nil
}

type bigLogFile struct {
	xfs.File
	fs *bigLogFS
}

func (f bigLogFile) WriteAt(p []byte, off int64) (int, error) {
	if len(p) >= f.fs.least && len(bytes.Trim(p, "\x00")) > 0 {
		f.fs.count.Add(1)
	}
	return f.File.WriteAt(p, off)
}

// fallen returns the stamp in seconds of sample i of a clock whose stamps rise in
// groups of three samples, where the middle one falls below the first: 2, 1, 3, 5, 4,
// 6, and so on. The check pass cuts each middle sample.
func fallen(i int) int64 { return int64(i/3*3) + [3]int64{2, 1, 3}[i%3] }

var _ = Describe("Check pass with many cuts in a segment, on the pointer log", func() {
	DescribeTable("Should cut them in as few log entries as fit, and warn once", func(
		ctx SpecContext,
		entries int,
		opts ...cesium.Option,
	) {
		// A cut takes out the middle sample of each group of three. No stamp falls at
		// the start of the second data pointer, so each sample keeps its stamp.
		const n = 1500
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
		disk := &bigLogFS{FS: xfs.NewMem(), least: 16 << 10}
		root.write(disk)
		ins, logs := ObservedInstrumentation(zapcore.DebugLevel)
		db, _ := startPass(
			ctx,
			disk,
			func() { disk.count.Store(0) },
			append(opts, cesium.WithInstrumentation(ins))...,
		)
		Eventually(counted(logs, roundDone)).Should(Equal(1))
		Expect(disk.count.Load()).To(Equal(int32(entries)))
		cuts := logs.FilterMessage(riseCut).AllUntimed()
		Expect(cuts).To(HaveLen(1))
		Expect(cuts[0].ContextMap()).To(SatisfyAll(
			HaveKeyWithValue("key", root.index),
			HaveKeyWithValue("data_channels", int64(1)),
			HaveKeyWithValue("samples", int64(n)),
			HaveKeyWithValue("range", telem.TimeRange{
				Start: 2*telem.SecondTS + 1,
				End:   3 * n * telem.SecondTS,
			}.String()),
		))
		data := MustSucceed(dataOf(ctx, db, []cesium.ChannelKey{root.data}))
		Expect(data[root.data]).To(Equal(telem.NewSeries(values).Data))
		Expect(checkFiles(disk, root.index, root.data)).
			To(Equal(map[cesium.ChannelKey]int{root.index: 1, root.data: 1}))
	},
		Entry("in one when they fit", 1),
		Entry("in two when an entry holds 1,365 cuts of the two keys", 2,
			cesium.WithLogDeleteReserve(log.MinDeleteReserve)),
	)

	It("Should cut the spans of a key whose later samples lie in an older file", func(
		ctx SpecContext,
	) {
		values := telem.NewSeriesV[int32](1, 2, 3, 4, 5, 6, 7, 8, 9).Data
		stamps := telem.NewSeriesSecondsTSV(1, 2, 3, 4, 5, 6, 7, 8, 9).Data
		disk := xfs.NewMem()
		Expect(oldlayout.Write(disk, oldlayout.Key{
			Channel: oldlayout.Channel{
				Name:     "time",
				DataType: telem.TimestampT,
				Key:      1,
				Index:    1,
				IsIndex:  true,
				Version:  3,
			},
			Counter: 1,
			Pointers: []oldlayout.Pointer{{
				Start: telem.SecondTS, End: 9*telem.SecondTS + 1, File: 1, Size: 72,
			}},
			Files: map[uint16][]byte{1: stamps},
		}, oldlayout.Key{
			Channel: oldlayout.Channel{
				Name: "data", DataType: telem.Int32T, Key: 2, Index: 1, Version: 3,
			},
			Counter: 2,
			Pointers: []oldlayout.Pointer{
				{Start: telem.SecondTS, End: 4*telem.SecondTS + 1, File: 2, Size: 16},
				{
					Start: 5 * telem.SecondTS,
					End:   9*telem.SecondTS + 1,
					File:  1,
					Size:  20,
				},
			},
			Files: map[uint16][]byte{2: values[:16], 1: values[16:]},
		}, oldlayout.Key{
			Channel: oldlayout.Channel{
				Name: "short", DataType: telem.Int32T, Key: 3, Index: 1, Version: 3,
			},
			Counter: 1,
			Pointers: []oldlayout.Pointer{
				{Start: telem.SecondTS, End: 2*telem.SecondTS + 1, File: 1, Size: 8},
			},
			Files: map[uint16][]byte{1: values[:8]},
		})).To(Succeed())
		ins, logs := ObservedInstrumentation(zapcore.DebugLevel)
		db, _ := startPass(ctx, disk, func() {
			// The first span starts in the first pointer of the key and ends in the
			// second one, which holds all of the second span.
			zero(disk, "1/1.domain", 3*8, 2*8)
			zero(disk, "1/1.domain", 7*8, 8)
		}, cesium.WithInstrumentation(ins))
		Eventually(counted(logs, roundDone)).Should(Equal(1))
		Expect(logs.FilterMessage(failedCheck).AllUntimed()).To(BeEmpty())
		cuts := logs.FilterMessage(riseCut).AllUntimed()
		Expect(cuts).To(HaveLen(1))
		// Key 3 has no sample at a bad stamp.
		Expect(cuts[0].ContextMap()).To(SatisfyAll(
			HaveKeyWithValue("data_channels", int64(1)),
			HaveKeyWithValue("samples", int64(3)),
		))
		Expect(dataOf(ctx, db, []cesium.ChannelKey{1, 2, 3})).
			To(Equal(map[cesium.ChannelKey][]byte{
				1: telem.NewSeriesSecondsTSV(1, 2, 3, 6, 7, 9).Data,
				2: telem.NewSeriesV[int32](1, 2, 3, 6, 7, 9).Data,
				3: telem.NewSeriesV[int32](1, 2).Data,
			}))
	})

	It("Should cut the spans of each entry after one that a claim holds, and the "+
		"others in the next round", func(ctx SpecContext) {
		// The second pointer of the index has 1,400 groups of three samples whose
		// middle one falls, and an entry holds 1,365 cuts of the two keys. The first
		// one has 10 groups, and a writer claims the clock in the gap between the two.
		const (
			tryInterval = time.Minute
			lateKey     = cesium.ChannelKey(3)
			first, n    = 10, 1410
			gap         = 10
		)
		stamps, values := make([]telem.TimeStamp, 3*n), make([]int32, 3*n)
		var kept []int32
		for i := range stamps {
			s := fallen(i)
			if i >= 3*first {
				s += 3 * gap
			}
			stamps[i], values[i] = telem.TimeStamp(s)*telem.SecondTS, int32(i)
			if i%3 != 1 {
				kept = append(kept, int32(i))
			}
		}
		pointersOf := func(density uint32) []oldlayout.Pointer {
			return []oldlayout.Pointer{{
				Start: 2 * telem.SecondTS, End: 3*first*telem.SecondTS + 1, File: 1,
				Size: 3 * first * density,
			}, {
				Start: (3*(first+gap) + 2) * telem.SecondTS,
				End:   3*(n+gap)*telem.SecondTS + 1, File: 1,
				Offset: 3 * first * density, Size: 3 * (n - first) * density,
			}}
		}
		disk := newOpGateFS(xfs.NewMem())
		Expect(oldlayout.Write(disk, oldlayout.Key{
			Channel: oldlayout.Channel{
				Name:     "time",
				DataType: telem.TimestampT,
				Key:      1,
				Index:    1,
				IsIndex:  true,
				Version:  3,
			},
			Counter:  1,
			Pointers: pointersOf(8),
			Files:    map[uint16][]byte{1: telem.NewSeries(stamps).Data},
		}, oldlayout.Key{
			Channel: oldlayout.Channel{
				Name: "data", DataType: telem.Int32T, Key: 2, Index: 1, Version: 3,
			},
			Counter:  1,
			Pointers: pointersOf(4),
			Files:    map[uint16][]byte{1: telem.NewSeries(values).Data},
		})).To(Succeed())
		fake := timetestutil.NewClock(time.Unix(0, 0))
		ins, logs := ObservedInstrumentation(zapcore.DebugLevel)
		db, _ := startPass(
			ctx,
			disk,
			func() { disk.arm("read", ".domain") },
			cesium.WithInstrumentation(ins),
			cesium.WithClock(fake),
			cesium.WithLogDeleteReserve(log.MinDeleteReserve),
			// The clock stands still, so no read may cost 1 ns at the rate.
			cesium.WithGCConfig(
				cesium.GCConfig{Rate: 1 << 60, TryInterval: tryInterval},
			),
		)
		Eventually(disk.waiting).Should(Receive())
		awaitSwitchArmed(fake)
		base := fake.Pending()
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: []cesium.ChannelKey{1, lateKey},
			Clock:    1,
			Start:    3 * (first + gap/2) * telem.SecondTS,
			Bounded:  true,
			Types:    testutil.Types(withIndex(1, lateKey, telem.Int32T)...),
		}))
		close(disk.release)
		Eventually(counted(logs, roundDone)).Should(Equal(1))
		Expect(counted(logs, heldCut)()).To(Equal(1))
		warned := func(samples int) {
			GinkgoHelper()
			cuts := logs.FilterMessage(riseCut).AllUntimed()
			Expect(cuts[len(cuts)-1].ContextMap()).To(SatisfyAll(
				HaveKeyWithValue("data_channels", int64(1)),
				HaveKeyWithValue("samples", int64(samples)),
			))
		}
		warned(1365)
		Expect(w.Close(ctx)).To(Succeed())
		Eventually(fake.Pending).Should(Equal(base + 1))
		fake.Advance(tryInterval)
		Eventually(counted(logs, roundDone)).Should(Equal(2))
		Expect(logs.FilterMessage(failedCheck).AllUntimed()).To(BeEmpty())
		Expect(counted(logs, riseCut)()).To(Equal(2))
		warned(n - 1365)
		Expect(dataOf(ctx, db, []cesium.ChannelKey{2})).
			To(Equal(map[cesium.ChannelKey][]byte{2: telem.NewSeries(kept).Data}))
	})

	It("Should cut the spans that a crash between two entries left, after a reopen",
		func(ctx SpecContext) {
			// A cut takes out the middle sample of each group of three, and an entry
			// holds 1,365 cuts of the two keys. No stamp falls at the start of the
			// second data pointer, so each sample keeps its stamp.
			const n = 1500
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
			kept := map[cesium.ChannelKey][]byte{
				root.data: telem.NewSeries(values).Data,
			}
			lost := MustSucceed(fault.New(fault.Config{}))
			root.write(lost)
			lost.Writeback()
			disk := &holdFS{FS: lost}
			expectCut := func(
				db *cesium.DB,
				fs xfs.FS,
				logs *observer.ObservedLogs,
				samples int,
			) {
				GinkgoHelper()
				Eventually(counted(logs, roundDone)).Should(Equal(1))
				Expect(logs.FilterMessage(failedCheck).AllUntimed()).To(BeEmpty())
				cuts := logs.FilterMessage(riseCut).AllUntimed()
				Expect(cuts).To(HaveLen(1))
				Expect(cuts[0].ContextMap()).
					To(HaveKeyWithValue("samples", int64(samples)))
				Expect(dataOf(ctx, db, []cesium.ChannelKey{root.data})).To(Equal(kept))
				Expect(checkFiles(fs, root.index)).
					To(Equal(map[cesium.ChannelKey]int{root.index: 1}))
			}
			ins, logs := ObservedInstrumentation(zapcore.DebugLevel)
			db, _ := startPass(ctx, disk, func() {
				// The second entry holds the first cut.
				disk.hold(binary.LittleEndian.AppendUint64(
					binary.LittleEndian.AppendUint64(nil, uint64(2*telem.SecondTS+1)),
					uint64(3*telem.SecondTS),
				))
			}, cesium.WithInstrumentation(ins),
				cesium.WithLogDeleteReserve(log.MinDeleteReserve))
			DeferCleanup(disk.unhold)
			Eventually(disk.waiting).Should(Receive())
			image := MustSucceed(lost.Crash(fault.CrashConfig{}))
			disk.unhold()
			expectCut(db, disk, logs, n)
			ins, logs = ObservedInstrumentation(zapcore.DebugLevel)
			db, _ = startPass(ctx, image, func() {}, cesium.WithInstrumentation(ins))
			expectCut(db, image, logs, n-1365)
		},
	)

	It("Should warn of the cuts of a round that a close ends early", func(
		ctx SpecContext,
	) {
		lost := MustSucceed(fault.New(fault.Config{}))
		old := writePassRoot(lost)
		disk := &holdFS{FS: lost}
		gate := newOpGateFS(disk)
		ins, logs := ObservedInstrumentation(zapcore.DebugLevel)
		_, closeDB := startPass(ctx, gate, func() {
			// The pass reads the newest pointer first, so it cuts sample 34 first.
			ptrs := indexPointers(disk, passIdx)
			for _, i := range []int{14, 34} {
				p := ptrs[i/10]
				zero(disk, oldFileName(passIdx, p), p.offset+8*int64(i%10), 8)
			}
			disk.hold(binary.LittleEndian.AppendUint64(
				binary.LittleEndian.AppendUint64(nil, uint64(old.stamps[33]+1)),
				uint64(old.stamps[35]),
			))
		}, cesium.WithInstrumentation(ins))
		DeferCleanup(disk.unhold)
		Eventually(disk.waiting).Should(Receive())
		gate.arm("read", ".domain")
		disk.unhold()
		Eventually(gate.waiting).Should(Receive())
		Expect(counted(logs, riseCut)()).To(BeZero())
		closed := make(chan struct{})
		go func() {
			defer GinkgoRecover()
			defer close(closed)
			closeDB()
		}()
		Consistently(closed).ShouldNot(BeClosed())
		close(gate.release)
		Eventually(closed).Should(BeClosed())
		Expect(counted(logs, roundDone)()).To(BeZero())
		cuts := logs.FilterMessage(riseCut).AllUntimed()
		Expect(cuts).To(HaveLen(1))
		Expect(cuts[0].ContextMap()).To(HaveKeyWithValue("samples", int64(1)))
	})

	It("Should cut random lost stamps with the samples that they time of each key, in "+
		"pointers that start at other samples than those of the index", func(
		ctx SpecContext,
	) {
		r := rand.New(rand.NewPCG(uint64(GinkgoRandomSeed()), 2))
		for range 10 {
			disk := MustSucceed(fault.New(fault.Config{}))
			old := writePassRoot(disk)
			ptrs := indexPointers(disk, passIdx)
			var (
				lost   []int
				stamps []telem.TimeStamp
				ints   []int32
				strs   []string
			)
			for i := range passN {
				if r.IntN(3) == 0 {
					lost = append(lost, i)
					continue
				}
				stamps = append(stamps, old.stamps[i])
				ints = append(ints, old.ints[i])
				strs = append(strs, old.strs[i])
			}
			ins, logs := ObservedInstrumentation(zapcore.DebugLevel)
			db, closeDB := startPass(ctx, disk, func() {
				for _, i := range lost {
					p := ptrs[i/10]
					zero(disk, oldFileName(passIdx, p), p.offset+8*int64(i%10), 8)
				}
			}, cesium.WithInstrumentation(ins))
			Eventually(counted(logs, roundDone)).Should(Equal(1))
			Expect(logs.FilterMessage(failedCheck).AllUntimed()).To(BeEmpty())
			// Each pointer of the index has its own segment, and one line names them
			// all.
			cuts := logs.FilterMessage(riseCut).AllUntimed()
			Expect(cuts).To(HaveLen(min(1, len(lost))))
			for _, l := range cuts {
				Expect(l.ContextMap()).To(SatisfyAll(
					HaveKeyWithValue("key", passIdx),
					HaveKeyWithValue("data_channels", int64(2)),
					HaveKeyWithValue("samples", int64(len(lost))),
				))
			}
			Expect(dataOf(ctx, db, []cesium.ChannelKey{passIdx, passI32, passStr})).
				To(Equal(map[cesium.ChannelKey][]byte{
					passIdx: telem.NewSeries(stamps).Data,
					passI32: telem.NewSeries(ints).Data,
					passStr: telem.NewSeries(strs).Data,
				}), "lost stamps %v", lost)
			closeDB()
		}
	})
})
