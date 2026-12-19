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
	"strings"
	"sync"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
)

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
	// partFile holds the records of keys 1 and 2 until a switch drops it.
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
		Expect(mem.Exists(partFile)).To(BeTrue())
		// A log switches only when it holds an entry, so a write to key 1 fills each
		// one. The state tags the segments of part 1 before switch 4.
		writeAt(1, 5*telem.SecondTS)
		switchTo("0000000000000004.head")
		iter = MustSucceed(db.OpenIterator(cesium.IteratorConfig{
			Bounds:   telem.TimeRangeMax,
			Channels: []cesium.ChannelKey{2},
		}))
		Expect(iter.SeekFirst(ctx)).To(BeTrue())
		// The seek after the delete freezes key 2. The delete leaves part 1 half dead,
		// so switch 5 writes the record of key 1 to another part, and switch 6 drops
		// part 1. The step of switch 7 comes after the drop.
		deleteKeys(db, 2)
		Expect(iter.SeekFirst(ctx)).To(BeTrue())
		switchTo("0000000000000005.head")
		writeAt(1, 6*telem.SecondTS)
		switchTo("0000000000000006.head")
		writeAt(1, 7*telem.SecondTS)
		switchTo("0000000000000007.head")
	})

	It("Should keep the part of a frozen key that a switch drops until the read closes",
		func(ctx SpecContext) {
			Expect(mem.Exists(partFile)).To(BeTrue())
			Expect(iter.SeekFirst(ctx)).To(BeTrue())
			Expect(iter.Next(ctx, cesium.AutoSpan)).To(BeTrue())
			Expect(
				iter.Value().Get(2).Series,
			).To(ConsistOf(MatchSeriesDataV(stamps...)))
			Expect(iter.Close()).To(Succeed())
			Eventually(func() (bool, error) { return mem.Exists(partFile) }).
				Should(BeFalse())
			Expect(faults).ToNot(Receive())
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
				MatchSeriesDataV(7*telem.SecondTS),
			))
		})
})
