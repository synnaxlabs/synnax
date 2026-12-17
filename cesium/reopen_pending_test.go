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
	"syscall"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/log"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	xtime "github.com/synnaxlabs/x/time"
	"github.com/synnaxlabs/x/validate"
)

type retryClock struct {
	xtime.Clock
	timers chan *time.Timer
}

func (c retryClock) RunAt(_ time.Time, fn func()) xtime.Timer {
	timer := time.AfterFunc(time.Hour, fn)
	c.timers <- timer
	return timer
}

type reopenFault struct {
	offset           int64
	writes           atomic.Int32
	refusals         int32
	failedSync       bool
	afterSync        func()
	synced           atomic.Bool
	activationFailed bool
	read             atomic.Pointer[heldRead]
}

type heldRead struct {
	started chan struct{}
	release sync.WaitGroup
}

type reopenFS struct {
	xfs.FS
	fault *reopenFault
}

func (f reopenFS) Sub(name string) (xfs.FS, error) {
	sub, err := f.FS.Sub(name)
	if err != nil {
		return nil, err
	}
	f.FS = sub
	return f, nil
}

func (f reopenFS) Open(name string, flag int) (xfs.File, error) {
	live := name == log.Name(1)
	if live && f.fault.activationFailed && f.fault.synced.Load() {
		return nil, syscall.EIO
	}
	file, err := f.FS.Open(name, flag)
	if err != nil || (!live && !strings.HasSuffix(name, ".seg")) {
		return file, err
	}
	return &reopenFile{File: file, fault: f.fault, live: live}, nil
}

type reopenFile struct {
	xfs.File
	fault         *reopenFault
	live, written bool
}

func (f *reopenFile) WriteAt(b []byte, off int64) (int, error) {
	if f.live && off == f.fault.offset {
		if f.fault.writes.Add(1) <= f.fault.refusals {
			return 0, syscall.ENOSPC
		}
		f.written = true
	}
	return f.File.WriteAt(b, off)
}

func (f *reopenFile) Sync() error {
	if !f.written {
		return f.File.Sync()
	}
	if f.fault.failedSync {
		return syscall.EIO
	}
	if err := f.File.Sync(); err != nil {
		return err
	}
	f.fault.synced.Store(true)
	if f.fault.afterSync != nil {
		f.fault.afterSync()
	}
	return nil
}

func (f *reopenFile) ReadAt(b []byte, off int64) (int, error) {
	if !f.live {
		if h := f.fault.read.Swap(nil); h != nil {
			close(h.started)
			h.release.Wait()
		}
	}
	return f.File.ReadAt(b, off)
}

var _ = Describe("Pending pointer log recovery", func() {
	var (
		root    xfs.FS
		dir     xfs.FS
		fault   *reopenFault
		opts    []cesium.Option
		timers  chan *time.Timer
		notices chan error
		keys    = []cesium.ChannelKey{1}
		cfg     = cesium.WriterConfig{Clock: 1, Channels: keys}
		tr      = telem.TimeRange{Start: 1, End: 100}
	)
	run := func(ctx context.Context, db *cesium.DB) chan error {
		done := make(chan error, 1)
		go func() { done <- db.Run(ctx) }()
		return done
	}
	tick := func() {
		GinkgoHelper()
		var timer *time.Timer
		Eventually(timers).Should(Receive(&timer))
		Expect(timer.Reset(0)).To(BeTrue())
	}
	read := func(ctx context.Context, db *cesium.DB) {
		GinkgoHelper()
		frame := MustSucceed(db.Read(ctx, tr, 1))
		Expect(frame.Get(1).Len()).To(Equal(int64(3)))
	}
	BeforeEach(func(ctx SpecContext) {
		root = xfs.NewMem()
		opts = []cesium.Option{
			cesium.WithPointerLog(),
			cesium.WithLogDeleteReserve(log.MinDeleteReserve),
			cesium.WithLogFileSize(telem.Size(log.MinFileSizeAt(log.MinDeleteReserve))),
		}
		first := MustSucceed(
			cesium.Open(ctx, "db", append(opts, cesium.WithFS(root))...),
		)
		work, stop := context.WithCancel(ctx)
		defer stop()
		done := run(work, first)
		Expect(first.CreateChannel(ctx, cesium.Channel{
			Key: 1, IsIndex: true, DataType: telem.TimestampT,
		})).To(Succeed())
		writer := MustSucceed(first.OpenWriter(ctx, cfg))
		frame := telem.UnaryFrame(
			keys[0],
			telem.NewSeriesV[telem.TimeStamp](10, 20, 30),
		)
		_, skipped := MustSucceed2(writer.Write(ctx, frame, nil))
		Expect(skipped).To(BeFalse())
		_, skipped = MustSucceed2(writer.Commit(ctx, nil))
		Expect(skipped).To(BeFalse())
		Expect(writer.Close(ctx)).To(Succeed())
		read(ctx, first)
		stop()
		Eventually(done).Should(Receive(BeNil()))
		Expect(first.Close(ctx)).To(Succeed())
		dir = MustSucceed(root.Sub("db"))
		b := MustSucceed(xfs.ReadFile(dir, log.Name(1)))
		id := MustBeOk(log.HeaderDB(b))
		var clean log.Frame
		at := int64(log.FramesStart)
		for {
			off := log.NextMagic(b, 0, at)
			Expect(off).To(BeNumerically(">=", at))
			clean = MustSucceed(log.DecodeFrame(b[off:], id, 1, uint64(off)))
			at = off + int64(clean.Size())
			if clean.Clean {
				break
			}
		}
		fault = &reopenFault{
			offset:   (at + log.BlockSize - 1) &^ (log.BlockSize - 1),
			refusals: 1,
		}
		timers = make(chan *time.Timer, 8)
		notices = make(chan error, 8)
		opts = append(opts,
			cesium.WithFS(reopenFS{FS: root, fault: fault}),
			cesium.WithClock(retryClock{Clock: xtime.Real, timers: timers}),
			cesium.WithErrorHandler(func(err error) { notices <- err }),
		)
	})

	It(
		"refuses stored mutations before Run and closes without a mark",
		func(ctx SpecContext) {
			before := MustSucceed(xfs.ReadFile(dir, log.Name(1)))
			db := MustSucceed(cesium.Open(ctx, "db", opts...))
			Eventually(notices).Should(Receive(MatchError(syscall.ENOSPC)))
			read(ctx, db)
			_, err := db.OpenWriter(ctx, cfg)
			Expect(err).To(MatchError(syscall.ENOSPC))
			Expect(db.Delete(keys)).To(MatchError(syscall.ENOSPC))
			Expect(db.DeleteTimeRange(ctx, keys, tr)).To(MatchError(syscall.ENOSPC))
			invalid := telem.TimeRange{Start: 20, End: 10}
			Expect(
				db.DeleteTimeRange(ctx, keys, invalid),
			).To(MatchError(validate.ErrValidation))
			stream := cfg
			stream.Unstored = true
			Expect(MustSucceed(db.OpenWriter(ctx, stream)).Close(ctx)).To(Succeed())
			Expect(db.Close(ctx)).To(Succeed())
			Expect(db.Delete(keys)).To(MatchError(cesium.ErrDBClosed))
			Expect(db.DeleteTimeRange(ctx, keys, tr)).To(MatchError(cesium.ErrDBClosed))
			Expect(fault.writes.Load()).To(Equal(int32(1)))
			Expect(MustSucceed(xfs.ReadFile(dir, log.Name(1)))).To(Equal(before))
		},
	)

	It(
		"retries before admission and keeps an old reader usable",
		func(ctx SpecContext) {
			fault.refusals = 2
			db := MustOpenContext(cesium.Open(ctx, "db", opts...))
			Eventually(notices).Should(Receive(MatchError(syscall.ENOSPC)))
			it := MustOpen(
				db.OpenIterator(cesium.IteratorConfig{Channels: keys, Bounds: tr}),
			)
			Expect(it.SeekFirst(ctx)).To(BeTrue())
			work, stop := context.WithCancel(ctx)
			defer stop()
			done := run(work, db)
			tick()
			Eventually(fault.writes.Load).Should(Equal(int32(2)))
			Expect(db.Delete(keys)).To(MatchError(syscall.ENOSPC))
			tick()
			Eventually(func() error {
				return db.DeleteTimeRange(ctx, keys, telem.TimeRange{Start: 1, End: 1})
			}).Should(Succeed())
			Expect(fault.synced.Load()).To(BeTrue())
			Expect(it.Next(ctx, telem.TimeSpanMax)).To(BeTrue())
			Expect(it.Value().Get(1).Len()).To(Equal(int64(3)))
			writer := MustSucceed(db.OpenWriter(ctx, cfg))
			Expect(writer.Close(ctx)).To(Succeed())
			stop()
			Eventually(done).Should(Receive(BeNil()))
			Expect(fault.writes.Load()).To(Equal(int32(3)))
		},
	)

	It(
		"drains a read on cancellation without waiting for an idle iterator",
		func(ctx SpecContext) {
			db := MustOpenContext(cesium.Open(ctx, "db", opts...))
			Eventually(notices).Should(Receive(MatchError(syscall.ENOSPC)))
			idle := MustOpen(
				db.OpenIterator(cesium.IteratorConfig{Channels: keys, Bounds: tr}),
			)
			Expect(idle.SeekFirst(ctx)).To(BeTrue())
			work, stop := context.WithCancel(ctx)
			defer stop()
			done := run(work, db)
			var timer *time.Timer
			Eventually(timers).Should(Receive(&timer))
			held := &heldRead{started: make(chan struct{})}
			held.release.Add(1)
			release := sync.OnceFunc(held.release.Done)
			defer release()
			reader := MustOpen(
				db.OpenIterator(cesium.IteratorConfig{Channels: keys, Bounds: tr}),
			)
			Expect(reader.SeekFirst(ctx)).To(BeTrue())
			fault.read.Store(held)
			result := make(chan bool, 1)
			go func() { result <- reader.Next(ctx, telem.TimeSpanMax) }()
			Eventually(held.started).Should(BeClosed())
			stop()
			Consistently(done, 25*time.Millisecond).ShouldNot(Receive())
			release()
			Eventually(result).Should(Receive(BeTrue()))
			Expect(reader.Value().Get(1).Len()).To(Equal(int64(3)))
			Eventually(done).Should(Receive(BeNil()))
			Expect(timer.Stop()).To(BeFalse())
			Expect(fault.writes.Load()).To(Equal(int32(1)))
		},
	)

	It("never retries a failed active sync", func(ctx SpecContext) {
		fault.refusals, fault.failedSync = 0, true
		db := MustOpenContext(cesium.Open(ctx, "db", opts...))
		Eventually(notices).Should(Receive(MatchError(log.ErrSyncFailed)))
		work, stop := context.WithCancel(ctx)
		defer stop()
		done := run(work, db)
		read(ctx, db)
		Expect(db.Delete(keys)).To(MatchError(log.ErrSyncFailed))
		stop()
		Eventually(done).Should(Receive(BeNil()))
		Expect(timers).To(BeEmpty())
		Expect(fault.writes.Load()).To(Equal(int32(1)))
	})

	It(
		"finishes activation if cancellation races a successful sync",
		func(ctx SpecContext) {
			work, stop := context.WithCancel(ctx)
			defer stop()
			fault.afterSync = stop
			db := MustOpenContext(cesium.Open(ctx, "db", opts...))
			Eventually(notices).Should(Receive(MatchError(syscall.ENOSPC)))
			done := run(work, db)
			tick()
			Eventually(done).Should(Receive(BeNil()))
			Expect(fault.writes.Load()).To(Equal(int32(2)))
			b := MustSucceed(xfs.ReadFile(dir, log.Name(1)))
			id := MustBeOk(log.HeaderDB(b))
			at := fault.offset + log.BlockSize
			last := MustSucceed(log.DecodeFrame(b[at:], id, 1, uint64(at)))
			Expect(last.Clean).To(BeTrue())
		},
	)

	It(
		"returns activation failure without rewriting the durable mark",
		func(ctx SpecContext) {
			fault.activationFailed = true
			db := MustSucceed(cesium.Open(ctx, "db", opts...))
			Eventually(notices).Should(Receive(MatchError(syscall.ENOSPC)))
			done := run(ctx, db)
			tick()
			Eventually(done).Should(Receive(MatchError(syscall.EIO)))
			Expect(db.Close(ctx)).To(MatchError(syscall.EIO))
			Expect(fault.writes.Load()).To(Equal(int32(2)))
			Expect(timers).To(BeEmpty())
		},
	)
})
