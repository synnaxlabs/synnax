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
	"os"
	"strconv"
	"syscall"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/place"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	xtime "github.com/synnaxlabs/x/time"
)

var _ = Describe("Repair of a short data segment", func() {
	const kept = 8192
	var (
		root, dir xfs.FS
		opts      []cesium.Option
		name      string
		unclean   []byte
		keys      = []cesium.ChannelKey{1, 2}
		tr        = telem.TimeRange{Start: 1, End: 10000}
		notices   chan error
	)
	BeforeEach(func() {
		DeferCleanup(func() { root, dir, notices = nil, nil, nil })
	})
	run := func(ctx context.Context, db *cesium.DB) func() {
		GinkgoHelper()
		work, stop := context.WithCancel(ctx)
		done := make(chan error, 1)
		go func() { done <- db.Run(work) }()
		return func() {
			GinkgoHelper()
			stop()
			Eventually(done).Should(Receive(BeNil()))
			Expect(db.Close(ctx)).To(Succeed())
		}
	}
	write := func(ctx context.Context, w *cesium.Writer, stamps []telem.TimeStamp) {
		GinkgoHelper()
		frame := telem.MultiFrame(keys, []telem.Series{
			telem.NewSeries(stamps), telem.NewSeries(make([]int64, len(stamps))),
		})
		_, skipped := MustSucceed2(w.Write(ctx, frame, nil))
		Expect(skipped).To(BeFalse())
		_, skipped = MustSucceed2(w.Commit(ctx, nil))
		Expect(skipped).To(BeFalse())
		Expect(w.Close(ctx)).To(Succeed())
	}
	// segmentOf returns the path of the one segment file of key.
	segmentOf := func(key cesium.ChannelKey) string {
		GinkgoHelper()
		names := filesEnding(dir, key, ".seg")
		Expect(names).To(HaveLen(1))
		return strconv.Itoa(int(key)) + "/" + names[0]
	}
	shorten := func(size int64) {
		GinkgoHelper()
		file := MustSucceed(dir.Open(name, os.O_RDWR))
		Expect(file.Truncate(size)).To(Succeed())
		Expect(file.Sync()).To(Succeed())
		Expect(file.Close()).To(Succeed())
	}
	read := func(ctx context.Context, db *cesium.DB, n int64) {
		GinkgoHelper()
		frame := MustSucceed(db.Read(ctx, tr, keys...))
		Expect(frame.Get(1).Len()).To(Equal(n))
		Expect(frame.Get(2).Len()).To(Equal(n))
	}
	BeforeEach(func(ctx SpecContext) {
		root = xfs.NewMem()
		notices = make(chan error, 12)
		opts = []cesium.Option{
			cesium.WithFS(root), heldIdentity(MustSucceed(root.Sub("db"))),
			cesium.WithPointerLog(),
			cesium.WithLogDeleteReserve(log.MinDeleteReserve),
			cesium.WithLogFileSize(telem.Size(log.MinFileSizeAt(log.MinDeleteReserve))),
			cesium.WithErrorHandler(func(err error) { notices <- err }),
		}
		db := MustSucceed(cesium.Open(ctx, "db", opts...))
		closeDB := run(ctx, db)
		Expect(db.CreateChannel(ctx,
			cesium.Channel{Key: 1, IsIndex: true, DataType: telem.TimestampT},
			cesium.Channel{Key: 2, Index: 1, DataType: telem.Int64T},
		)).To(Succeed())
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Start: 1, Clock: 1, Channels: keys,
		}))
		stamps := make([]telem.TimeStamp, kept+1)
		for i := range stamps {
			stamps[i] = telem.TimeStamp(i + 1)
		}
		write(ctx, w, stamps)
		read(ctx, db, kept+1)
		dir = MustSucceed(root.Sub("db"))
		unclean = MustSucceed(xfs.ReadFile(dir, log.Name(1)))
		closeDB()
		name = segmentOf(2)
		Expect(MustSucceed(dir.Stat(name)).Size()).To(Equal(int64(65548)))
		Expect(notices).To(BeEmpty())
	})

	openPending := func(ctx SpecContext, size int64, fault *reopenFault) (
		db *cesium.DB, last log.Frame, timers chan *time.Timer,
	) {
		GinkgoHelper()
		file := MustSucceed(dir.Open(log.Name(1), os.O_RDWR))
		Expect(MustSucceed(file.WriteAt(unclean, 0))).To(Equal(len(unclean)))
		Expect(file.Sync()).To(Succeed())
		Expect(file.Close()).To(Succeed())
		shorten(size)
		id := MustBeOk(log.HeaderDB(unclean))
		at := int64(log.FramesStart)
		for {
			off := log.NextMagic(unclean, 0, at)
			if off < 0 {
				break
			}
			last = MustSucceed(log.DecodeFrame(unclean[off:], id, 1, uint64(off)))
			at = off + int64(last.Size())
		}
		Expect(last.Clean).To(BeFalse())
		start := (at + log.BlockSize - 1) &^ (log.BlockSize - 1)
		fault.offset, fault.refusals = start, 1
		timers = make(chan *time.Timer, 8)
		config := append(
			opts,
			cesium.WithClock(retryClock{Clock: xtime.Real, timers: timers}),
			cesium.WithFS(
				reopenFS{FS: root, fault: fault},
			),
			heldIdentity(MustSucceed(root.Sub("db"))),
		)
		db = MustSucceed(cesium.Open(ctx, "db", config...))
		var cause, pending error
		Eventually(notices).Should(Receive(&cause))
		Expect(cause).To(MatchError(place.ErrCorrupt))
		Eventually(notices).Should(Receive(&pending))
		Expect(pending).To(MatchError(syscall.ENOSPC))
		Expect(pending).To(MatchError(place.ErrCorrupt))
		Expect(pending.Error()).To(ContainSubstring("short segment"))
		Expect(pending.Error()).NotTo(ContainSubstring("dropped"))
		if size < 65540 {
			Expect(pending.Error()).To(ContainSubstring("lost trailer"))
		} else {
			Expect(pending.Error()).NotTo(ContainSubstring("lost trailer"))
		}
		err := db.Delete(keys)
		Expect(err).To(MatchError(syscall.ENOSPC))
		Expect(err).NotTo(MatchError(place.ErrCorrupt))
		Expect(
			MustSucceed(db.Read(ctx, tr, 1)).Get(1).Len(),
		).To(Equal(int64(kept + 1)))
		return db, last, timers
	}

	It("reports durable cuts even if the log cannot resume", func(ctx SpecContext) {
		fault := &reopenFault{activationFailed: true}
		db, _, timers := openPending(ctx, 65536, fault)
		done := make(chan error, 1)
		go func() { done <- db.Run(ctx) }()
		var timer *time.Timer
		Eventually(timers).Should(Receive(&timer))
		Expect(timer.Reset(0)).To(BeTrue())
		Eventually(done).Should(Receive(MatchError(syscall.EIO)))
		Expect(db.Close(ctx)).To(MatchError(syscall.EIO))
		Expect(fault.synced.Load()).To(BeTrue())
		Expect(fault.writes.Load()).To(Equal(int32(2)))
		next := MustOpenContext(cesium.Open(ctx, "db", opts...))
		read(ctx, next, kept)
		var report error
		Eventually(notices).Should(Receive(&report))
		Expect(report).To(MatchError(place.ErrCorrupt))
		Expect(report.Error()).To(ContainSubstring("lost trailer"))
		Expect(report.Error()).To(ContainSubstring("dropped the samples of key 2"))
		Expect(report.Error()).To(ContainSubstring("dropped the samples of key 1"))
		Expect(notices).To(BeEmpty())
	})

	DescribeTable("keeps the first full block and removes only the absent sample",
		func(ctx SpecContext, size int64) {
			fault := &reopenFault{}
			db, last, timers := openPending(ctx, size, fault)
			id := MustBeOk(log.HeaderDB(unclean))
			start := fault.offset
			closeDB := run(ctx, db)
			var timer *time.Timer
			Eventually(timers).Should(Receive(&timer))
			Expect(timer.Reset(0)).To(BeTrue())
			var report error
			Eventually(notices).Should(Receive(&report))
			Expect(report).To(MatchError(place.ErrCorrupt))
			Expect(report.Error()).To(ContainSubstring("dropped the samples of key 2"))
			Expect(report.Error()).To(ContainSubstring("dropped the samples of key 1"))
			read(ctx, db, kept)
			closeDB()
			Expect(fault.writes.Load()).To(Equal(int32(2)))
			b := MustSucceed(xfs.ReadFile(dir, log.Name(1)))
			frame := MustSucceed(log.DecodeFrame(b[start:], id, 1, uint64(start)))
			Expect(frame.PrevCRC).To(Equal(last.CRC))
			Expect(frame.Sequence).To(Equal(last.Sequence + uint64(last.Count)))
			Expect(frame.Count).To(Equal(uint32(1)))
			var dec log.Decoder
			Expect(MustSucceed(dec.Reset(frame.Entries))).To(Equal(len(frame.Entries)))
			for _, key := range []uint32{2, 1} {
				record, ok := MustSucceed2(dec.Next())
				Expect(ok).To(BeTrue())
				cut, isCut := record.(*log.Tombstone)
				Expect(isCut).To(BeTrue())
				Expect(cut.Key).To(Equal(key))
				Expect(cut.Start).To(Equal(int64(kept + 1)))
				Expect(cut.End).To(Equal(int64(kept + 2)))
				Expect(cut.Left.Stamp).To(Equal(int64(kept)))
			}
			record, ok := MustSucceed2(dec.Next())
			Expect(ok).To(BeTrue())
			Expect(record).To(Equal(&log.Restart{}))
			_, more := MustSucceed2(dec.Next())
			Expect(more).To(BeFalse())
			next := MustOpenContext(cesium.Open(ctx, "db", opts...))
			read(ctx, next, kept)
			Expect(MustSucceed(dir.Stat(name)).Size()).To(Equal(size))
			Expect(notices).To(BeEmpty())
		},
		Entry("without the trailer", int64(65536)),
		Entry("with one trailer byte", int64(65537)),
		Entry("with two trailer bytes", int64(65538)),
		Entry("with three trailer bytes", int64(65539)),
		Entry("with an intact trailer", int64(65540)),
	)

	It(
		"reports the first durable range when takeover refuses the second",
		func(ctx SpecContext) {
			id := MustBeOk(log.HeaderDB(unclean))
			fault := &reopenFault{offset: -1}
			fault.beforeWrite = func(b []byte, off int64) error {
				if off < log.FramesStart {
					return nil
				}
				frame, err := log.DecodeFrame(b, id, 1, uint64(off))
				if err != nil || frame.Count == 0 {
					return err
				}
				var dec log.Decoder
				if _, err = dec.Reset(frame.Entries); err != nil {
					return err
				}
				record, _, err := dec.Next()
				if cut, ok := record.(*log.Tombstone); ok && cut.Start == 4097 {
					return syscall.ENOSPC
				}
				return err
			}
			fs := reopenFS{FS: root, fault: fault}
			db := MustSucceed(
				cesium.Open(
					ctx,
					"db",
					append(
						opts,
						cesium.WithFS(fs),
						heldIdentity(MustSucceed(fs.Sub("db"))),
					)...,
				),
			)
			closeDB := run(ctx, db)
			defer closeDB()
			gap := telem.TimeRange{Start: 4096, End: 4097}
			Expect(db.DeleteTimeRange(ctx, keys, nil, gap)).To(Succeed())
			shorten(0)
			cfg := cesium.WriterConfig{Start: 9000, Clock: 1, Channels: keys}
			Expect(db.OpenWriter(ctx, cfg)).Error().To(MatchError(syscall.ENOSPC))
			Expect(MustSucceed(db.Read(ctx, tr, 1)).Get(1).Len()).To(Equal(int64(4097)))
			var report error
			Eventually(notices).Should(Receive(&report))
			Expect(report).To(MatchError(place.ErrCorrupt))
			Expect(report.Error()).To(ContainSubstring("short segment"))
			Expect(report.Error()).To(ContainSubstring("of channel 2"))
			for _, key := range keys {
				Expect(
					report.Error(),
				).To(ContainSubstring("key %d from 1 to 4096", key))
			}
			Expect(report.Error()).NotTo(ContainSubstring("from 4097"))
			Expect(report.Error()).NotTo(ContainSubstring("sealed segment"))
			Expect(notices).To(BeEmpty())
		},
	)

	It("repairs before takeover and continues in a new segment", func(ctx SpecContext) {
		shorten(65540)
		db := MustSucceed(cesium.Open(ctx, "db", opts...))
		closeDB := run(ctx, db)
		writer := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Start: 9000, Clock: 1, Channels: keys,
		}))
		var report error
		Eventually(notices).Should(Receive(&report))
		Expect(report).To(MatchError(place.ErrCorrupt))
		Expect(report.Error()).To(ContainSubstring("dropped the samples of key 2"))
		read(ctx, db, kept)
		write(ctx, writer, []telem.TimeStamp{9000})
		closeDB()
		Expect(MustSucceed(dir.Stat(name)).Size()).To(Equal(int64(65540)))
		next := MustOpenContext(cesium.Open(ctx, "db", opts...))
		read(ctx, next, kept+1)
		later := MustSucceed(next.Read(ctx, telem.TimeRange{Start: 9000, End: 9001}, 2))
		Expect(later.Get(2).Len()).To(Equal(int64(1)))
	})

	It("cuts every key at the end of the checked blocks of a short clock segment",
		func(ctx SpecContext) {
			name = segmentOf(1)
			shorten(65540)
			db := MustSucceed(cesium.Open(ctx, "db", opts...))
			closeDB := run(ctx, db)
			defer closeDB()
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Start: 9000, Clock: 1, Channels: keys,
			}))
			Expect(w.Close(ctx)).To(Succeed())
			read(ctx, db, kept)
			var report error
			Eventually(notices).Should(Receive(&report))
			Expect(report.Error()).To(ContainSubstring("of channel 1"))
			Expect(report.Error()).To(ContainSubstring("dropped the samples of key 2"))
			Expect(report.Error()).To(ContainSubstring("dropped the samples of key 1"))
		})

	It("keeps the records of a short clock segment whose last block has no trailer",
		func(ctx SpecContext) {
			name = segmentOf(1)
			shorten(65538)
			db := MustSucceed(cesium.Open(ctx, "db", opts...))
			closeDB := run(ctx, db)
			defer closeDB()
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Start: 9000, Clock: 1, Channels: keys,
			}))
			Expect(w.Close(ctx)).To(Succeed())
			Expect(
				MustSucceed(db.Read(ctx, tr, 2)).Get(2).Len(),
			).To(Equal(int64(kept + 1)))
			var report error
			Eventually(notices).Should(Receive(&report))
			Expect(report).To(MatchError(place.ErrCorrupt))
			Expect(report.Error()).To(ContainSubstring("lost trailer"))
			Expect(report.Error()).NotTo(ContainSubstring("dropped"))
			Expect(notices).To(BeEmpty())
		})

	It("keeps the samples of the clock when a key written on its stored stamps tears",
		func(ctx SpecContext) {
			const stopped = 100
			db := MustSucceed(cesium.Open(ctx, "db", opts...))
			closeDB := run(ctx, db)
			Expect(db.CreateChannel(ctx, cesium.Channel{
				Key: 3, Index: 1, DataType: telem.Int64T,
			})).To(Succeed())
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Start: 1, Clock: 1, Channels: []cesium.ChannelKey{3},
			}))
			MustSucceed2(w.Write(ctx, telem.MultiFrame(
				[]cesium.ChannelKey{3},
				[]telem.Series{telem.NewSeries(make([]int64, stopped))},
			), nil))
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Close(ctx)).To(Succeed())
			Expect(
				MustSucceed(db.Read(ctx, tr, 3)).Get(3).Len(),
			).To(Equal(int64(stopped)))
			closeDB()
			name = segmentOf(3)
			shorten(0)
			db = MustSucceed(cesium.Open(ctx, "db", opts...))
			closeDB = run(ctx, db)
			w = MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Start: 9000, Clock: 1, Channels: []cesium.ChannelKey{3},
			}))
			Expect(w.Close(ctx)).To(Succeed())
			closeDB()
			next := MustOpenContext(cesium.Open(ctx, "db", opts...))
			read(ctx, next, kept+1)
			Expect(MustSucceed(next.Read(ctx, tr, 3)).Get(3).Len()).To(BeZero())
			var report error
			Eventually(notices).Should(Receive(&report))
			Expect(report.Error()).To(ContainSubstring("of channel 3"))
			Expect(report.Error()).To(ContainSubstring("key 3 from 1 to 101"))
			Expect(report.Error()).NotTo(ContainSubstring("key 1 from"))
			Expect(report.Error()).NotTo(ContainSubstring("key 2 from"))
		})
})
