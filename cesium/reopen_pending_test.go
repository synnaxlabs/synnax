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
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/checkpoint"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/place"
	"github.com/synnaxlabs/cesium/internal/state"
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
	beforeWrite      func([]byte, int64) error
	refusedClose     func() error
	next             bool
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
	if f.fault.next {
		live = name == log.Name(2)
	}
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
	refused       bool
}

func (f *reopenFile) WriteAt(b []byte, off int64) (int, error) {
	if f.live && f.fault.beforeWrite != nil {
		if err := f.fault.beforeWrite(b, off); err != nil {
			f.refused = true
			return 0, err
		}
	}
	if f.live && off == f.fault.offset {
		if f.fault.writes.Add(1) <= f.fault.refusals {
			return 0, syscall.ENOSPC
		}
		f.written = true
	}
	return f.File.WriteAt(b, off)
}

func (f *reopenFile) Close() error {
	if err := f.File.Close(); err != nil {
		return err
	}
	if f.refused && f.fault.refusedClose != nil {
		return f.fault.refusedClose()
	}
	return nil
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
		clean   log.Frame
		fault   *reopenFault
		opts    []cesium.Option
		timers  chan *time.Timer
		notices chan error
		keys    = []cesium.ChannelKey{1}
		cfg     = cesium.WriterConfig{
			Clock:    1,
			Channels: keys,
			Types:    map[cesium.ChannelKey]telem.DataType{1: telem.TimestampT},
		}
		tr = telem.TimeRange{Start: 1, End: 100}
	)
	BeforeEach(func() {
		DeferCleanup(
			func() { root, dir, fault, timers, notices = nil, nil, nil, nil, nil },
		)
	})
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
			cesium.WithLogDeleteReserve(log.MinDeleteReserve),
			cesium.WithLogFileSize(telem.Size(log.MinFileSizeAt(log.MinDeleteReserve))),
		}
		first := MustSucceed(
			cesium.Open(
				ctx,
				"db",
				append(
					opts,
					cesium.WithFS(root),
					heldIdentity(MustSucceed(root.Sub("db"))),
				)...,
			),
		)
		work, stop := context.WithCancel(ctx)
		defer stop()
		done := run(work, first)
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
		opts = append(
			opts,
			cesium.WithFS(
				reopenFS{FS: root, fault: fault},
			),
			heldIdentity(MustSucceed(root.Sub("db"))),
			cesium.WithClock(retryClock{Clock: xtime.Real, timers: timers}),
			cesium.WithErrorHandler(func(err error) { notices <- err }),
		)
	})

	fillLog := func() (uint64, int64) {
		GinkgoHelper()
		b := MustSucceed(xfs.ReadFile(dir, log.Name(1)))
		id := MustBeOk(log.HeaderDB(b))
		size := int64(len(b))
		for off := fault.offset; off < size; off += log.BlockSize {
			clean.PrevCRC = clean.CRC
			copy(b[off:], clean.Append(nil, id, 1, uint64(off)))
		}
		file := MustSucceed(dir.Open(log.Name(1), os.O_RDWR))
		Expect(MustSucceed(file.WriteAt(b, 0))).To(Equal(len(b)))
		Expect(file.Sync()).To(Succeed())
		Expect(file.Close()).To(Succeed())
		return id, size
	}

	DescribeTable("restarts after a clean mark in the last block",
		func(ctx SpecContext, prepared int64) {
			id, size := fillLog()
			next := log.Name(2)
			Expect(dir.Remove(next)).To(Succeed())
			if prepared > 0 {
				Expect(log.Prepare(dir, 2, prepared)).To(Succeed())
			}
			db := MustSucceed(cesium.Open(ctx, "db", opts...))
			read(ctx, db)
			b := MustSucceed(xfs.ReadFile(dir, next))
			Expect(int64(len(b))).To(Equal(size))
			header := MustSucceed(log.DecodeHeader(b, id, 2, 0))
			Expect(header.PrevCRC).To(Equal(clean.CRC))
			Expect(header.Sequence).To(Equal(clean.Sequence))
			mark := MustSucceed(
				log.DecodeFrame(b[log.FramesStart:], id, 2, log.FramesStart),
			)
			Expect(mark.PrevCRC).To(Equal(header.CRC()))
			Expect(mark.Sequence).To(Equal(clean.Sequence))
			Expect(mark.Count).To(Equal(uint32(1)))
			var entry log.Entry
			entry.Add(&log.Restart{})
			Expect(mark.Entries).To(Equal(entry.Bytes()))
			Expect(MustSucceed(dir.Stat(log.Name(1))).Size()).To(Equal(size))
			Expect(db.Close(ctx)).To(Succeed())
			nextDB := MustOpenContext(cesium.Open(ctx, "db", opts...))
			read(ctx, nextDB)
			Expect(notices).To(BeEmpty())
		},
		Entry("with no next log", int64(0)),
		Entry("with an incomplete next log", int64(log.FramesStart+log.BlockSize)),
		Entry("with a whole next log", log.MinFileSizeAt(log.MinDeleteReserve)),
		Entry("with a larger next log", 2*log.MinFileSizeAt(log.MinDeleteReserve)),
	)

	It(
		"keeps an oversized restart pending without retry or log growth",
		func(ctx SpecContext) {
			var entry log.Entry
			entry.Add(&log.Restart{})
			base := log.FrameHeaderSize + len(entry.Bytes())
			entry.Add(&log.Tombstone{})
			step := log.FrameHeaderSize + len(entry.Bytes()) - base
			n := (log.MaxFrame-base)/step + 1
			size := base + n*step
			// Leave room for the entire entry so only the frame limit can stop it.
			const capacity = log.FramesStart + log.MaxFrame + log.BlockSize
			Expect(size + log.FramesStart).To(BeNumerically("<", capacity))
			id := MustBeOk(log.HeaderDB(MustSucceed(xfs.ReadFile(dir, log.Name(1)))))
			Expect(log.Prepare(dir, 2, capacity)).To(Succeed())
			file := MustSucceed(dir.Open(log.Name(2), os.O_RDWR))
			Expect(log.WriteHeader(file, log.Header{
				DB: id, Generation: 2, Sequence: clean.Sequence, Size: capacity,
				PrevCRC: clean.CRC,
			})).To(Succeed())
			Expect(file.Sync()).To(Succeed())
			Expect(file.Close()).To(Succeed())

			data := MustSucceed(xfs.ReadFile(dir, "1/0000000000000001.seg"))
			code := uint8(telem.CodeOf(telem.TimestampT))
			kept := state.Segment{
				ID: 1, Clock: 1, Version: 1, DataType: code, Length: 24, Sealed: true,
				TailCRC: place.Segment(id, 1, 0, 1, code, 1).Sum(data),
				Pointers: state.NewPointers(state.Pointer{
					First: 10, Last: 30, Length: 24, Samples: 3,
					Alignment: telem.NewAlignment(1, 0),
				}),
			}
			ps := make([]state.Pointer, n)
			for i := range ps {
				stamp := telem.TimeStamp(100 + i)
				ps[i] = state.Pointer{
					First: stamp, Last: stamp, Samples: 1, Length: 8,
					Offset: uint32(i * 8), Alignment: telem.NewAlignment(2, uint32(i)),
				}
			}
			short := state.Segment{
				ID: 2, Clock: 1, Version: 1, DataType: code, Length: uint32(n * 8),
				Pointers: state.NewPointers(ps...),
			}
			empty := MustSucceed(
				dir.Open("1/0000000000000002.seg", os.O_CREATE|os.O_RDWR),
			)
			Expect(empty.Close()).To(Succeed())
			Expect(checkpoint.Write(dir, id, 2, &state.Snapshot{
				Sequence: clean.Sequence - 1,
				Limits:   state.Limits{Segments: 3, Alignments: 3},
				Channels: []*state.Channel{state.NewChannel(1, kept, short)},
			})).To(Succeed())

			fault.next, fault.offset, fault.refusals = true, log.FramesStart, 0
			opts = append(opts, cesium.WithLogFileSize(capacity))
			db := MustSucceed(cesium.Open(ctx, "db", opts...))
			work, stop := context.WithCancel(ctx)
			defer stop()
			done := run(work, db)
			want := fmt.Sprintf("Restart needs %d bytes, limit %d", size, log.MaxFrame)
			Eventually(
				notices,
			).Should(Receive(MatchError(ContainSubstring("short segment 2"))))
			var pending error
			Eventually(notices).Should(Receive(&pending))
			Expect(pending).To(MatchError(ContainSubstring(want)))
			Expect(pending.Error()).NotTo(ContainSubstring("dropped"))
			read(ctx, db)
			Expect(
				db.OpenWriter(ctx, cfg),
			).Error().
				To(MatchError(ContainSubstring(want)))
			Expect(db.Delete(keys)).To(MatchError(ContainSubstring(want)))
			Consistently(timers, 25*time.Millisecond).ShouldNot(Receive())
			stop()
			Eventually(done).Should(Receive(BeNil()))
			Expect(db.Close(ctx)).To(Succeed())
			Expect(timers).To(BeEmpty())
			Expect(notices).To(BeEmpty())
			Expect(fault.writes.Load()).To(BeZero())
			b := MustSucceed(xfs.ReadFile(dir, log.Name(2)))
			Expect(b).To(HaveLen(capacity))
			Expect(log.NextMagic(b, 0, log.FramesStart)).To(Equal(int64(-1)))
			Expect(MustSucceed(dir.Exists(log.Name(3)))).To(BeFalse())
		},
	)

	It("stops after a failed switch header sync", func(ctx SpecContext) {
		_, size := fillLog()
		Expect(log.Prepare(dir, 2, size)).To(Succeed())
		fault.next, fault.failedSync = true, true
		fault.offset, fault.refusals = 0, 0
		db := MustSucceed(cesium.Open(ctx, "db", opts...))
		Eventually(notices).Should(Receive(MatchError(log.ErrSyncFailed)))
		work, stop := context.WithCancel(ctx)
		defer stop()
		done := run(work, db)
		read(ctx, db)
		Expect(db.Delete(keys)).To(MatchError(log.ErrSyncFailed))
		stop()
		Eventually(done).Should(Receive(BeNil()))
		Expect(db.Close(ctx)).To(Succeed())
		Expect(timers).To(BeEmpty())
		Expect(fault.writes.Load()).To(Equal(int32(1)))
		b := MustSucceed(xfs.ReadFile(dir, log.Name(2)))
		Expect(log.NextMagic(b, 0, log.FramesStart)).To(Equal(int64(-1)))
		Expect(MustSucceed(dir.Stat(log.Name(1))).Size()).To(Equal(size))
		next := MustOpenContext(
			cesium.Open(
				ctx,
				"db",
				append(
					opts,
					cesium.WithFS(root),
					heldIdentity(MustSucceed(root.Sub("db"))),
				)...,
			),
		)
		read(ctx, next)
		id := MustBeOk(log.HeaderDB(b))
		header := MustSucceed(log.DecodeHeader(b, id, 2, 0))
		b = MustSucceed(xfs.ReadFile(dir, log.Name(2)))
		plain := MustSucceed(
			log.DecodeFrame(b[log.FramesStart:], id, 2, log.FramesStart),
		)
		Expect(plain.Count).To(BeZero())
		Expect(plain.Clean).To(BeFalse())
		Expect(plain.Sequence).To(Equal(header.Sequence))
		Expect(plain.PrevCRC).To(Equal(header.CRC()))
	})

	It(
		"refuses a writer of a group before it checks the group or takes a clock key",
		func(ctx SpecContext) {
			lease := &clockLease{}
			db := MustSucceed(cesium.Open(
				ctx,
				"db",
				append(opts, cesium.WithClockKeys(lease.take))...,
			))
			Eventually(notices).Should(Receive(MatchError(syscall.ENOSPC)))
			db.SetRecordedClocks([]cesium.ChannelKey{1})
			Expect(db.OpenWriter(ctx, cesium.WriterConfig{
				Groups: []cesium.Group{{Keys: []cesium.ChannelKey{2}}},
				Types:  map[cesium.ChannelKey]telem.DataType{2: telem.Int64T},
				Start:  telem.SecondTS,
			})).Error().To(MatchError(syscall.ENOSPC))
			Expect(lease.count()).To(BeZero())
			Expect(db.Close(ctx)).To(Succeed())
		},
	)

	DescribeTable(
		"refuses a writer of a group with a source before it finds the clock of the "+
			"source",
		func(ctx SpecContext, unstored bool) {
			db := MustSucceed(cesium.Open(ctx, "db", opts...))
			Eventually(notices).Should(Receive(MatchError(syscall.ENOSPC)))
			db.SetRecordedClocks([]cesium.ChannelKey{1})
			Expect(db.OpenWriter(ctx, cesium.WriterConfig{
				Groups: []cesium.Group{{TimeOf: 2, Keys: []cesium.ChannelKey{3}}},
				Types: map[cesium.ChannelKey]telem.DataType{
					2: telem.Int64T,
					3: telem.Int64T,
				},
				Start:    telem.SecondTS,
				Unstored: unstored,
			})).Error().To(MatchError(syscall.ENOSPC))
			Expect(db.Close(ctx)).To(Succeed())
		},
		Entry("stored", false, SpecTimeout(30*time.Second)),
		Entry("unstored", true, SpecTimeout(30*time.Second)),
	)

	It("answers a read of the records", func(ctx SpecContext) {
		db := MustSucceed(cesium.Open(ctx, "db", opts...))
		Eventually(notices).Should(Receive(MatchError(syscall.ENOSPC)))
		work, stop := context.WithCancel(ctx)
		defer stop()
		done := run(work, db)
		Expect(db.ClockGroups(ctx, keys, tr)).To(Equal([][]cesium.ChannelKey{keys}))
		Expect(db.LatestClockGroups(ctx, keys)).
			To(Equal([][]cesium.ChannelKey{keys}))
		Expect(db.Types(ctx, 1, tr)).To(Equal([]telem.DataType{telem.TimestampT}))
		stop()
		Eventually(done).Should(Receive(BeNil()))
		Expect(db.Close(ctx)).To(Succeed())
		Expect(db.ClockGroups(ctx, keys, tr)).Error().
			To(MatchError(cesium.ErrDBClosed))
	}, SpecTimeout(10*time.Second))

	It("refuses to find the clocks of a delete", func(ctx SpecContext) {
		db := MustSucceed(cesium.Open(ctx, "db", opts...))
		Eventually(notices).Should(Receive(MatchError(syscall.ENOSPC)))
		Expect(db.Clocks(ctx, keys, tr)).Error().To(MatchError(syscall.ENOSPC))
		Expect(db.Close(ctx)).To(Succeed())
		Expect(db.Clocks(ctx, keys, tr)).Error().To(MatchError(cesium.ErrDBClosed))
	}, SpecTimeout(10*time.Second))

	It("refuses to find the newest stamps", func(ctx SpecContext) {
		db := MustSucceed(cesium.Open(ctx, "db", opts...))
		Eventually(notices).Should(Receive(MatchError(syscall.ENOSPC)))
		Expect(db.LastStamps(ctx, keys)).Error().To(MatchError(syscall.ENOSPC))
		Expect(db.Close(ctx)).To(Succeed())
	}, SpecTimeout(10*time.Second))

	It("refuses to find and to copy the unused stamps of a clock", func(
		ctx SpecContext,
	) {
		db := MustSucceed(cesium.Open(ctx, "db", opts...))
		Eventually(notices).Should(Receive(MatchError(syscall.ENOSPC)))
		Expect(db.UnusedStamps(ctx, keys)).Error().To(MatchError(syscall.ENOSPC))
		Expect(db.CopyUnusedStamps(ctx, 1, 2)).Error().
			To(MatchError(syscall.ENOSPC))
		Expect(db.Close(ctx)).To(Succeed())
	}, SpecTimeout(10*time.Second))

	It(
		"refuses stored mutations before Run and closes without a mark",
		func(ctx SpecContext) {
			before := MustSucceed(xfs.ReadFile(dir, log.Name(1)))
			db := MustSucceed(cesium.Open(ctx, "db", opts...))
			Eventually(notices).Should(Receive(MatchError(syscall.ENOSPC)))
			read(ctx, db)
			Expect(db.OpenWriter(ctx, cfg)).Error().To(MatchError(syscall.ENOSPC))
			Expect(db.Delete(keys)).To(MatchError(syscall.ENOSPC))
			Expect(
				db.DeleteTimeRange(ctx, keys, nil, tr),
			).To(MatchError(syscall.ENOSPC))
			invalid := telem.TimeRange{Start: 20, End: 10}
			Expect(
				db.DeleteTimeRange(ctx, keys, nil, invalid),
			).To(MatchError(validate.ErrValidation))
			stream := cfg
			stream.Unstored = true
			Expect(MustSucceed(db.OpenWriter(ctx, stream)).Close(ctx)).To(Succeed())
			Expect(db.Close(ctx)).To(Succeed())
			Expect(db.Delete(keys)).To(MatchError(cesium.ErrDBClosed))
			Expect(
				db.DeleteTimeRange(ctx, keys, nil, tr),
			).To(MatchError(cesium.ErrDBClosed))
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
			Expect(notices).To(BeEmpty())
			Eventually(func() error {
				return db.DeleteTimeRange(
					ctx,
					keys,
					nil,
					telem.TimeRange{Start: 1, End: 1},
				)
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
		"adds and clears a second refusal cause without repeating an equal pair",
		func(ctx SpecContext) {
			fault.beforeWrite = func(_ []byte, off int64) error {
				if off == fault.offset {
					fault.writes.Add(1)
					return &os.PathError{
						Op:   "write",
						Path: log.Name(1),
						Err:  syscall.ENOSPC,
					}
				}
				return nil
			}
			fault.refusedClose = func() error {
				if n := fault.writes.Load(); n == 2 || n == 3 {
					return &os.PathError{
						Op:   "close",
						Path: log.Name(1),
						Err:  syscall.EIO,
					}
				}
				return nil
			}
			db := MustOpenContext(cesium.Open(ctx, "db", opts...))
			Eventually(notices).Should(Receive(MatchError(syscall.ENOSPC)))
			work, stop := context.WithCancel(ctx)
			defer stop()
			done := run(work, db)
			tick()
			var pair error
			Eventually(notices).Should(Receive(&pair))
			Expect(pair).To(MatchError(syscall.ENOSPC))
			Expect(pair).To(MatchError(syscall.EIO))
			Expect(db.Delete(keys)).To(MatchError(syscall.EIO))
			tick()
			tick()
			var single error
			Eventually(notices).Should(Receive(&single))
			Expect(single).To(MatchError(syscall.ENOSPC))
			Expect(single).NotTo(MatchError(syscall.EIO))
			Expect(db.Delete(keys)).NotTo(MatchError(syscall.EIO))
			Expect(fault.writes.Load()).To(Equal(int32(4)))
			stop()
			Eventually(done).Should(Receive(BeNil()))
			Expect(notices).To(BeEmpty())
		},
	)

	It("updates a changed refusal and reports it only once", func(ctx SpecContext) {
		fault.beforeWrite = func(_ []byte, off int64) error {
			if off == fault.offset && fault.writes.Load() > 0 {
				return &os.PathError{Op: "write", Path: log.Name(1), Err: syscall.EIO}
			}
			return nil
		}
		db := MustOpenContext(cesium.Open(ctx, "db", opts...))
		Eventually(notices).Should(Receive(MatchError(syscall.ENOSPC)))
		work, stop := context.WithCancel(ctx)
		defer stop()
		done := run(work, db)
		tick()
		Eventually(notices).Should(Receive(MatchError(syscall.EIO)))
		tick()
		var waiting *time.Timer
		Eventually(timers).Should(Receive(&waiting))
		Expect(notices).To(BeEmpty())
		Expect(db.Delete(keys)).To(MatchError(syscall.EIO))
		Expect(db.DeleteTimeRange(ctx, keys, nil, tr)).To(MatchError(syscall.EIO))
		Expect(db.OpenWriter(ctx, cfg)).Error().To(MatchError(syscall.EIO))
		read(ctx, db)
		stop()
		Eventually(done).Should(Receive(BeNil()))
		Expect(waiting.Stop()).To(BeFalse())
	})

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
