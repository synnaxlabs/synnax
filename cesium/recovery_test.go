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
	"encoding/binary"
	"math/rand/v2"
	"os"
	"strconv"
	"strings"
	"sync/atomic"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/checkpoint"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/place"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/cesium/testutil/oldlayout"
	xerrors "github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Recovery", func() {
	var fs xfs.FS
	BeforeEach(func() {
		DeferCleanup(func() { fs = nil })
	})
	BeforeEach(func() { DeferCleanup(func() { fs = nil }) })
	BeforeEach(func() { fs = xfs.NewMem() })
	open := func(ctx context.Context) (*cesium.DB, error) {
		return cesium.Open(
			ctx,
			"",
			cesium.WithFS(fs), heldIdentity(fs),
			cesium.WithPointerLog(),
			cesium.WithLogFileSize(minLogFileSize),
			cesium.WithRandom(rand.NewPCG(1, 2)),
		)
	}
	// cycle opens the database, runs it, and closes it.
	cycle := func(ctx context.Context) {
		GinkgoHelper()
		db := MustSucceed(open(ctx))
		stop := StartRun(db.Run)
		stop()
		Expect(db.Close(ctx)).To(Succeed())
	}
	// frameOffsets returns the offsets of the frames of log 1, which hold only marks.
	frameOffsets := func() []int64 {
		GinkgoHelper()
		f := MustSucceed(fs.Open(log.Name(1), os.O_RDONLY))
		defer func() { Expect(f.Close()).To(Succeed()) }()
		var offsets []int64
		b := make([]byte, 4)
		for off := int64(log.FramesStart); off < 1<<20; off += log.BlockSize {
			MustSucceed(f.ReadAt(b, off))
			if binary.LittleEndian.Uint32(b) == 0x464C5043 {
				offsets = append(offsets, off)
			}
		}
		return offsets
	}
	// frameHeader returns the bytes of the frame header at off of log 1.
	frameHeader := func(off int64) []byte {
		GinkgoHelper()
		f := MustSucceed(fs.Open(log.Name(1), os.O_RDONLY))
		defer func() { Expect(f.Close()).To(Succeed()) }()
		b := make([]byte, log.FrameHeaderSize)
		MustSucceed(f.ReadAt(b, off))
		return b
	}
	// frameStarts returns the offsets of the frames of log 1. Each starts where the
	// frame before ends or at the next block.
	frameStarts := func() []int64 {
		GinkgoHelper()
		var starts []int64
		for off := int64(log.FramesStart); ; {
			size, ok := log.FrameSize(frameHeader(off))
			if !ok {
				next := (off + log.BlockSize - 1) &^ (log.BlockSize - 1)
				if size, ok = log.FrameSize(frameHeader(next)); !ok {
					return starts
				}
				off = next
			}
			starts = append(starts, off)
			off += int64(size)
		}
	}
	flip := func(off int64) {
		GinkgoHelper()
		f := MustSucceed(fs.Open(log.Name(1), os.O_RDWR))
		b := make([]byte, 1)
		MustSucceed(f.ReadAt(b, off))
		b[0] ^= 0xFF
		MustSucceed(f.WriteAt(b, off))
		Expect(f.Close()).To(Succeed())
	}

	It("Should open a new database in an empty root, and open it again", func(
		ctx SpecContext,
	) {
		cycle(ctx)
		Expect(fs.Exists("0000000000000001.head")).To(BeTrue())
		Expect(fs.Exists(log.Name(1))).To(BeTrue())
		cycle(ctx)
		// The second open writes a plain mark before its close writes a clean one.
		Expect(frameOffsets()).To(HaveLen(3))
	})

	It("Should close a database that never ran", func(ctx SpecContext) {
		db := MustSucceed(open(ctx))
		Expect(db.Close(ctx)).To(Succeed())
		cycle(ctx)
	})

	DescribeTable("Should convert a root that holds the old layout",
		func(ctx SpecContext, empty ...string) {
			Expect(oldlayout.Write(fs, oldlayout.Key{Channel: oldlayout.Channel{
				Key:      1,
				Index:    1,
				IsIndex:  true,
				DataType: telem.TimestampT,
				Version:  3,
			}})).To(Succeed())
			for _, name := range empty {
				Expect(xfs.WriteFile(fs, name, nil)).To(Succeed())
			}
			db := MustSucceed(open(ctx))
			Expect(db.RetrieveChannel(ctx, 1)).To(And(
				HaveField("IsIndex", true),
				HaveField("DataType", telem.TimestampT),
			))
			Expect(db.Close(ctx)).To(Succeed())
			Expect(fs.Exists(checkpoint.Name(1))).To(BeTrue())
		},
		Entry("alone"),
		Entry("with a create cut short", log.Name(1), checkpoint.Name(1)),
	)

	DescribeTable("Should be refused by CheckOldLayout, which leaves the root as it is",
		func(ctx SpecContext, headless bool) {
			cycle(ctx)
			names := func() []string {
				GinkgoHelper()
				infos := MustSucceed(fs.List(""))
				names := make([]string, 0, len(infos))
				for _, i := range infos {
					names = append(names, i.Name())
				}
				return names
			}
			if headless {
				for _, name := range names() {
					if strings.HasSuffix(name, ".head") {
						Expect(fs.Remove(name)).To(Succeed())
					}
				}
			}
			before := names()
			beRefused := And(
				MatchError(func(err error) bool {
					return xerrors.Is(err, xerrors.ErrUnsupported)
				}, "errors.ErrUnsupported"),
				MatchError("a newer version of Synnax wrote this data, and this "+
					"version cannot read it, so start the newer version"),
			)
			Expect(cesium.CheckOldLayout(fs)).To(beRefused)
			Expect(names()).To(Equal(before))
			if headless {
				Expect(open(ctx)).Error().To(MatchError(place.ErrCorrupt))
				Expect(names()).To(Equal(before))
				return
			}
			cycle(ctx)
		},
		Entry("a root with heads and logs", false),
		Entry("a root with only logs, which the pointer log refuses too", true),
	)

	It("Should read a log of synced frames at most twice at open", func(
		ctx SpecContext,
	) {
		for range 8 {
			cycle(ctx)
		}
		// Each open after the first writes a plain mark, and each close a clean one.
		Expect(frameOffsets()).To(HaveLen(15))
		info := MustSucceed(fs.Stat(log.Name(1)))
		var read atomic.Int64
		fs = logReadFS{FS: fs, read: &read, opened: new(atomic.Int64)}
		cycle(ctx)
		Expect(read.Load()).To(BeNumerically("<=", 2*info.Size()+log.BlockSize))
	})

	It("Should open log 1 the same number of times at open, however many frames "+
		"it holds",
		func(ctx SpecContext) {
			opens := func() int64 {
				GinkgoHelper()
				files := fs
				var read, opened atomic.Int64
				fs = logReadFS{FS: files, read: &read, opened: &opened}
				cycle(ctx)
				fs = files
				return opened.Load()
			}
			cycle(ctx)
			few := opens()
			for range 16 {
				cycle(ctx)
			}
			Expect(opens()).To(Equal(few))
		},
	)

	DescribeTable(
		"Should read a frame of entries again when its first read fails its check",
		func(ctx SpecContext, at int64) {
			db := MustSucceed(open(ctx))
			stop := StartRun(db.Run)
			Expect(db.CreateChannel(ctx, cesium.Channel{
				Key:      1,
				IsIndex:  true,
				DataType: telem.TimestampT,
			})).To(Succeed())
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: []cesium.ChannelKey{1},
				Start:    telem.SecondTS,
				Clock:    1,
			}))
			MustSucceed2(w.Write(ctx, telem.MultiFrame(
				[]cesium.ChannelKey{1},
				[]telem.Series{telem.NewSeriesSecondsTSV(1, 2)},
			), nil))
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Close(ctx)).To(Succeed())
			stop()
			Expect(db.Close(ctx)).To(Succeed())
			var entries int64
			for _, off := range frameOffsets() {
				if size, ok := log.FrameSize(frameHeader(off)); ok &&
					size > log.FrameHeaderSize {
					entries = off
					break
				}
			}
			Expect(entries).ToNot(BeZero())
			fs = damageFS{FS: fs, at: entries + at, done: &atomic.Bool{}}
			db = MustSucceed(open(ctx))
			DeferCleanup(func(ctx SpecContext) { Expect(db.Close(ctx)).To(Succeed()) })
			DeferCleanup(StartRun(db.Run))
			fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, 1))
			Expect(fr.Get(1).Series[0]).To(
				MatchSeriesData(telem.NewSeriesSecondsTSV(1, 2)),
			)
		},
		Entry("in the header", int64(1)),
		Entry("in the entries", int64(log.FrameHeaderSize)),
	)

	It("Should read a frame at the end of the last frame again when the frame "+
		"after it starts at the next block",
		func(ctx SpecContext) {
			db := MustSucceed(open(ctx))
			stop := StartRun(db.Run)
			Expect(db.CreateChannel(ctx, cesium.Channel{
				Key:      1,
				IsIndex:  true,
				DataType: telem.TimestampT,
			})).To(Succeed())
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: []cesium.ChannelKey{1},
				Start:    telem.SecondTS,
				Clock:    1,
			}))
			for i := range 6 {
				MustSucceed2(w.Write(ctx, telem.MultiFrame(
					[]cesium.ChannelKey{1},
					[]telem.Series{telem.NewSeriesSecondsTSV(telem.TimeStamp(i + 1))},
				), nil))
				MustSucceed2(w.Commit(ctx, nil))
			}
			Expect(w.Close(ctx)).To(Succeed())
			stop()
			Expect(db.Close(ctx)).To(Succeed())
			starts := frameStarts()
			var at int64
			for i, off := range starts[:len(starts)-1] {
				size := MustBeOk(log.FrameSize(frameHeader(off)))
				if off%log.BlockSize != 0 && size > log.FrameHeaderSize &&
					starts[i+1] != off+int64(size) {
					at = off
					break
				}
			}
			Expect(at).ToNot(BeZero())
			fs = damageFS{FS: fs, at: at + log.FrameHeaderSize, done: &atomic.Bool{}}
			db = MustSucceed(open(ctx))
			DeferCleanup(func(ctx SpecContext) { Expect(db.Close(ctx)).To(Succeed()) })
			DeferCleanup(StartRun(db.Run))
			fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, 1))
			Expect(fr.Get(1).Data()).To(
				Equal(telem.NewSeriesSecondsTSV(1, 2, 3, 4, 5, 6).Data),
			)
		},
	)

	It("Should read a log whose size grows while recovery reads it", func(
		ctx SpecContext,
	) {
		cycle(ctx)
		fs = growingFS{FS: fs}
		cycle(ctx)
	})

	It("Should make each new log file the size of the log file size option", func(
		ctx SpecContext,
	) {
		db := MustSucceed(cesium.Open(
			ctx,
			"",
			cesium.WithFS(fs), heldIdentity(fs),
			cesium.WithPointerLog(),
			cesium.WithLogFileSize(minLogFileSize),
		))
		stop := StartRun(db.Run)
		Expect(db.CreateChannel(ctx, cesium.Channel{
			Key:      1,
			IsIndex:  true,
			DataType: telem.TimestampT,
		})).To(Succeed())
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: []cesium.ChannelKey{1},
			Clock:    1,
			Start:    telem.SecondTS,
		}))
		// Each commit syncs a frame of one block, so 1,000 commits pass three quarters
		// of the log and switch it.
		for i := range 1_000 {
			stamp := telem.TimeStamp(i+1) * telem.SecondTS
			MustSucceed2(w.Write(ctx, telem.UnaryFrame(
				cesium.ChannelKey(1),
				telem.NewSeries([]telem.TimeStamp{stamp}),
			), nil))
			MustSucceed2(w.Commit(ctx, nil))
		}
		Expect(w.Close(ctx)).To(Succeed())
		Eventually(func() (bool, error) { return fs.Exists(log.Name(2)) }).
			Should(BeTrue())
		stop()
		Expect(db.Close(ctx)).To(Succeed())
		db = MustSucceed(cesium.Open(
			ctx,
			"",
			cesium.WithFS(fs), heldIdentity(fs),
			cesium.WithPointerLog(),
			cesium.WithLogFileSize(minLogFileSize),
		))
		StartRun(db.Run)()
		Expect(db.Close(ctx)).To(Succeed())
		var logs int
		for _, info := range MustSucceed(fs.List("")) {
			if strings.HasSuffix(info.Name(), ".log") {
				logs++
				Expect(info.Size()).To(Equal(int64(minLogFileSize)), info.Name())
			}
		}
		Expect(logs).To(BeNumerically(">=", 2))
	})

	DescribeTable("Should refuse a log file size that is not whole 4 KiB blocks of "+
		"8 MiB or more", func(ctx SpecContext, size telem.Size) {
		Expect(cesium.Open(
			ctx,
			"",
			cesium.WithFS(fs), heldIdentity(fs),
			cesium.WithPointerLog(),
			cesium.WithLogFileSize(size),
		)).Error().To(MatchError(validate.ErrValidation))
		Expect(fs.List("")).To(BeEmpty())
	},
		Entry("under 8 MiB", telem.Size(minLogFileSize-log.BlockSize)),
		Entry("not whole blocks", telem.Size(minLogFileSize+1)),
	)

	It("Should refuse a file size cap above 1 GiB, and take a cap of 1 GiB", func(
		ctx SpecContext,
	) {
		Expect(cesium.Open(
			ctx,
			"",
			cesium.WithFS(fs), heldIdentity(fs),
			cesium.WithPointerLog(),
			cesium.WithLogFileSize(minLogFileSize),
			cesium.WithFileSizeCap(1<<30+1),
		)).Error().To(MatchError(validate.ErrValidation))
		Expect(fs.List("")).To(BeEmpty())
		db := MustSucceed(cesium.Open(
			ctx,
			"",
			cesium.WithFS(fs), heldIdentity(fs),
			cesium.WithPointerLog(),
			cesium.WithLogFileSize(minLogFileSize),
			cesium.WithFileSizeCap(1<<30),
		))
		Expect(db.Close(ctx)).To(Succeed())
	})

	It("Should cut a torn tail after the last frame", func(ctx SpecContext) {
		cycle(ctx)
		last := frameOffsets()[0]
		f := MustSucceed(fs.Open(log.Name(1), os.O_RDWR))
		MustSucceed(f.WriteAt([]byte("torn bytes of a frame"), last+log.BlockSize))
		Expect(f.Close()).To(Succeed())
		cycle(ctx)
	})

	It("Should refuse a log with a valid frame after a bad one", func(ctx SpecContext) {
		cycle(ctx)
		cycle(ctx)
		offsets := frameOffsets()
		Expect(offsets).To(HaveLen(3))
		flip(offsets[0] + 8)
		Expect(open(ctx)).Error().To(And(
			MatchError(place.ErrCorrupt),
			MatchError(ContainSubstring("holds a valid frame at")),
		))
	})

	It(
		"Should refuse a log with a valid frame after a bad one that only a second read "+
			"finds",
		func(ctx SpecContext) {
			cycle(ctx)
			cycle(ctx)
			offsets := frameOffsets()
			Expect(offsets).To(HaveLen(3))
			flip(offsets[0] + 8)
			for _, off := range offsets[1:] {
				fs = damageFS{FS: fs, at: off + 8, done: &atomic.Bool{}}
			}
			Expect(open(ctx)).Error().To(And(
				MatchError(place.ErrCorrupt),
				MatchError(ContainSubstring("holds a valid frame at")),
			))
		},
	)

	It("Should refuse a log whose valid frame after its last one only a second read "+
		"finds, across the end of a block of that read", func(ctx SpecContext) {
		// block is the size of the blocks of the second read.
		const block = 4 << 20
		cycle(ctx)
		cycle(ctx)
		f := MustSucceed(fs.Open(log.Name(1), os.O_RDWR))
		b := make([]byte, 1<<20)
		MustSucceed(f.ReadAt(b, 0))
		end := int64(0)
		for off := int64(log.FramesStart); off+log.FrameHeaderSize <= int64(len(b)); off += 8 {
			if n, ok := log.FrameSize(b[off:]); ok {
				end = off + int64(n)
			}
		}
		Expect(end).ToNot(BeZero())
		// The frame starts in the last 64 bytes of the first block from the end of the
		// last frame, and ends past it.
		at := (end + block - 64) &^ 7
		frame := log.Frame{Count: 1, Sequence: 1, Entries: make([]byte, 256)}
		MustSucceed(f.WriteAt(
			frame.Append(nil, binary.LittleEndian.Uint64(b[16:]), 1, uint64(at)),
			at,
		))
		Expect(f.Close()).To(Succeed())
		fs = tailFS{FS: fs, from: at, done: &atomic.Bool{}}
		Expect(open(ctx)).Error().To(And(
			MatchError(place.ErrCorrupt),
			MatchError(ContainSubstring("holds a valid frame at "+strconv.FormatInt(
				at,
				10,
			))),
		))
	})

	DescribeTable("Should start a new database over a create that a crash cut short",
		func(ctx SpecContext, size, head int) {
			Expect(xfs.WriteFile(fs, log.Name(1), make([]byte, size))).To(Succeed())
			if head >= 0 {
				Expect(checkpoint.Write(fs, 1, 1, &state.Snapshot{})).To(Succeed())
				whole := MustSucceed(xfs.ReadFile(fs, checkpoint.Name(1)))
				clear(whole[:512])
				Expect(xfs.WriteFile(
					fs,
					checkpoint.Name(1),
					whole[:min(head, len(whole))],
				)).To(Succeed())
			}
			cycle(ctx)
			cycle(ctx)
			Expect(fs.Exists(log.Name(2))).To(BeTrue())
		},
		Entry("after the create of log 1", 0, -1),
		Entry("in the zeros of log 1", minLogFileSize/2, -1),
		Entry("after the zeros of log 1", minLogFileSize, -1),
		Entry("after the create of head 1", minLogFileSize, 0),
		Entry("before the header sector of head 1", minLogFileSize, 1<<20),
	)

	It("Should start log 1 again when a crash tore its headers", func(
		ctx SpecContext,
	) {
		b := make([]byte, minLogFileSize)
		header := log.Header{DB: 1, Generation: 1, Size: minLogFileSize}
		copy(b, header.Encode(0)[:32])
		Expect(xfs.WriteFile(fs, log.Name(1), b)).To(Succeed())
		Expect(checkpoint.Write(fs, 1, 1, &state.Snapshot{})).To(Succeed())
		cycle(ctx)
		cycle(ctx)
		Expect(MustSucceed(xfs.ReadFile(fs, log.Name(1)))[:log.HeaderSize]).ToNot(
			Equal(b[:log.HeaderSize]),
		)
	})

	DescribeTable("Should refuse to open log 1 when a crash tore its headers and a "+
		"later file exists, and repair it as a bad log, not a new one",
		func(ctx SpecContext, later func()) {
			b := make([]byte, minLogFileSize)
			header := log.Header{DB: 1, Generation: 1, Size: minLogFileSize}
			copy(b, header.Encode(0)[:32])
			Expect(xfs.WriteFile(fs, log.Name(1), b)).To(Succeed())
			Expect(checkpoint.Write(fs, 1, 1, &state.Snapshot{})).To(Succeed())
			later()
			Expect(open(ctx)).Error().To(And(
				MatchError(place.ErrCorrupt),
				MatchError(ContainSubstring("log 1 is missing or holds no header that "+
					"passes its checks, but the root holds its head or a later log")),
			))
			Expect(xfs.ReadFile(fs, log.Name(1))).To(Equal(b))
			rep := MustSucceed(cesium.Repair(
				ctx,
				"",
				func(cesium.Report) bool { return true },
				cesium.WithFS(fs), heldIdentity(fs),
				cesium.WithPointerLog(),
				cesium.WithLogFileSize(minLogFileSize),
				cesium.WithRandom(rand.NewPCG(1, 2)),
			))
			Expect(rep.Repaired).To(BeTrue())
			Expect(rep.BadFiles).To(ContainElement(cesium.BadFile{
				File:   log.Name(1),
				Reason: "no header of the log passes its check",
				Name:   log.Name(1) + ".damaged",
			}))
			Expect(xfs.ReadFile(fs, log.Name(1)+".damaged")).To(Equal(b))
			cycle(ctx)
		},
		Entry("when it is log 2", func() {
			Expect(xfs.WriteFile(
				fs,
				log.Name(2),
				make([]byte, minLogFileSize),
			)).To(Succeed())
		}),
		Entry("when it is head 2", func() {
			Expect(xfs.WriteFile(fs, checkpoint.Name(2), make([]byte, 512))).
				To(Succeed())
		}),
	)

	It("Should open a head that names parts, keep them at the next switch, and remove "+
		"a part that no head names", func(ctx SpecContext) {
		const logSize = 8 * log.MinDeleteReserve
		open := func() *cesium.DB {
			GinkgoHelper()
			return MustSucceed(cesium.Open(
				ctx,
				"",
				cesium.WithFS(fs), heldIdentity(fs),
				cesium.WithPointerLog(),
				cesium.WithLogDeleteReserve(log.MinDeleteReserve),
				cesium.WithLogFileSize(logSize),
				cesium.WithFileSizeCap(16*telem.Byte),
			))
		}
		// fill commits one sample of each second from first until head generation
		// exists, and returns the next second.
		fill := func(db *cesium.DB, first telem.TimeStamp, generation uint64) telem.TimeStamp {
			GinkgoHelper()
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: []cesium.ChannelKey{1},
				Clock:    1,
				Start:    first * telem.SecondTS,
			}))
			next := first
			for ; next < first+5_000; next++ {
				if MustSucceed(fs.Exists(checkpoint.Name(generation))) {
					break
				}
				MustSucceed2(w.Write(ctx, telem.UnaryFrame(
					cesium.ChannelKey(1),
					telem.NewSeriesSecondsTSV(next),
				), nil))
				MustSucceed2(w.Commit(ctx, nil))
				select {
				case <-w.SyncDue():
					Expect(w.Sync(ctx)).To(Succeed())
				default:
				}
			}
			Expect(w.Close(ctx)).To(Succeed())
			Expect(fs.Exists(checkpoint.Name(generation))).To(BeTrue())
			return next
		}
		expectRead := func(db *cesium.DB, end telem.TimeStamp) {
			GinkgoHelper()
			stamps := make([]telem.TimeStamp, 0, end-1)
			for s := telem.TimeStamp(1); s < end; s++ {
				stamps = append(stamps, s)
			}
			fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, 1))
			Expect(
				fr.Get(1).Data(),
			).To(Equal(telem.NewSeriesSecondsTSV(stamps...).Data))
		}
		parts := func() map[string][]byte {
			GinkgoHelper()
			files := make(map[string][]byte)
			for _, info := range MustSucceed(fs.List("")) {
				if strings.HasSuffix(info.Name(), ".part") {
					files[info.Name()] = MustSucceed(xfs.ReadFile(fs, info.Name()))
				}
			}
			return files
		}
		db := open()
		stop := StartRun(db.Run)
		Expect(db.CreateChannel(ctx, cesium.Channel{
			Key:      1,
			IsIndex:  true,
			DataType: telem.TimestampT,
		})).To(Succeed())
		end := fill(db, 1, 2)
		stop()
		Expect(db.Close(ctx)).To(Succeed())
		h, s := MustSucceed2(checkpoint.Read(fs, 2))
		Expect(fs.Remove(checkpoint.Name(2))).To(Succeed())
		failed := make(chan error, 1)
		c := MustSucceed(checkpoint.New(checkpoint.Config{
			FS:         fs,
			DB:         h.DB,
			LogSize:    logSize,
			OnPrepared: func(uint64, error) {},
			OnFailed:   func(_ uint64, err error) { failed <- err },
			Executor:   func(f func()) { go f() },
			PartSize:   1,
		}))
		c.Head(2, s)
		stopped, cancel := context.WithCancel(ctx)
		cancel()
		c.Run(stopped)
		Expect(failed).ToNot(Receive())
		written := parts()
		Expect(written).ToNot(BeEmpty())
		const stray = "00000000000000ff.part"
		Expect(xfs.WriteFile(fs, stray, []byte(stray))).To(Succeed())

		db = open()
		stop = StartRun(db.Run)
		expectRead(db, end)
		Eventually(func() (bool, error) { return fs.Exists(stray) }).Should(BeFalse())
		Expect(parts()).To(Equal(written))
		end = fill(db, end, 3)
		stop()
		Expect(db.Close(ctx)).To(Succeed())
		Expect(parts()).To(Equal(written))

		db = open()
		DeferCleanup(func(ctx SpecContext) { Expect(db.Close(ctx)).To(Succeed()) })
		DeferCleanup(StartRun(db.Run))
		expectRead(db, end)
	})

	It("Should refuse a head 1 that is not complete when log 1 holds a frame", func(
		ctx SpecContext,
	) {
		cycle(ctx)
		f := MustSucceed(fs.Open("0000000000000001.head", os.O_RDWR))
		MustSucceed(f.WriteAt(make([]byte, 512), 0))
		Expect(f.Close()).To(Succeed())
		Expect(fs.Remove(log.Name(2))).To(Succeed())
		Expect(open(ctx)).Error().To(MatchError(place.ErrCorrupt))
	})

	It("Should open again after an open that logs its Restart in the next log",
		func(ctx SpecContext) {
			// The full disk keeps log 2 from being made, so writes pass three quarters
			// of log 1.
			fs = fullDiskFS{
				FS:       xfs.NewMem(),
				live:     log.Name(1),
				segments: &atomic.Bool{},
			}
			db := MustSucceed(open(ctx))
			stop := StartRun(db.Run)
			keys := make([]cesium.ChannelKey, 64)
			channels := make([]cesium.Channel, len(keys))
			for i := range keys {
				keys[i] = cesium.ChannelKey(i + 1)
				channels[i] = cesium.Channel{
					Key:      keys[i],
					Index:    keys[0],
					DataType: telem.Int64T,
				}
			}
			channels[0] = cesium.Channel{
				Key: keys[0], IsIndex: true, DataType: telem.TimestampT,
			}
			Expect(db.CreateChannel(ctx, channels...)).To(Succeed())
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: keys,
				Clock:    keys[0],
				Start:    telem.SecondTS,
			}))
			var (
				err error
				n   int
			)
			for err == nil {
				n++
				series := make([]telem.Series, len(keys))
				series[0] = telem.NewSeriesSecondsTSV(telem.TimeStamp(n))
				for i := 1; i < len(keys); i++ {
					series[i] = telem.NewSeriesV(int64(n))
				}
				fr := telem.MultiFrame(keys, series)
				if _, _, err = w.Write(ctx, fr, nil); err != nil {
					break
				}
				if _, _, err = w.Commit(ctx, nil); err == nil {
					err = w.Sync(ctx)
				}
			}
			Expect(err).To(MatchError(ContainSubstring("log file is full")))
			Expect(w.Close(ctx)).To(MatchError(ContainSubstring("log file is full")))
			// crash stops the database after it copies the files as a crash leaves
			// them, and opens and runs the copy.
			crash := func() {
				GinkgoHelper()
				// The log removes log 2 after each open of it that the full disk fails,
				// so a copy can find log 2 gone after it lists it, and tries again.
				var cp xfs.FS
				Eventually(func() error {
					cp = xfs.NewMem()
					return xfs.CopyDir(fs, cp, "")
				}).Should(Succeed())
				stop()
				Expect(db.Close(ctx)).To(Succeed())
				fs = cp
				db = MustSucceed(open(ctx))
				stop = StartRun(db.Run)
			}
			// This open logs its Restart in log 1, then makes log 2.
			crash()
			Eventually(func() int64 {
				for _, info := range MustSucceed(fs.List("")) {
					if info.Name() == log.Name(2) {
						return info.Size()
					}
				}
				return 0
			}).Should(BeEquivalentTo(minLogFileSize))
			// The Restart of this open passes three quarters of log 1, so it goes in
			// log 2, which then gets a head.
			crash()
			Eventually(func() error {
				_, _, err := checkpoint.Read(fs, 2)
				return err
			}).Should(Succeed())
			stop()
			Expect(db.Close(ctx)).To(Succeed())
			db = MustSucceed(open(ctx))
			stop = StartRun(db.Run)
			Expect(MustSucceed(db.Read(ctx, telem.TimeRangeMax, keys[1])).Len()).
				To(BeEquivalentTo(n - 1))
			stop()
			Expect(db.Close(ctx)).To(Succeed())
		})

	It("Should write no block of head 1 at open, so that a crash at open keeps the "+
		"database", func(ctx SpecContext) {
		cycle(ctx)
		mem := fs
		fs = headCrashFS{FS: mem}
		cycle(ctx)
		fs = mem
		cycle(ctx)
	})
})

// logReadFS counts the opens of log 1 and the bytes read from it.
type logReadFS struct {
	xfs.FS
	read   *atomic.Int64
	opened *atomic.Int64
}

func (f logReadFS) Sub(name string) (xfs.FS, error) {
	sub, err := f.FS.Sub(name)
	if err != nil || name != "" {
		return sub, err
	}
	return logReadFS{FS: sub, read: f.read, opened: f.opened}, nil
}

func (f logReadFS) Open(name string, flag int) (xfs.File, error) {
	file, err := f.FS.Open(name, flag)
	if err != nil || name != log.Name(1) {
		return file, err
	}
	f.opened.Add(1)
	return logReadFile{File: file, read: f.read}, nil
}

type logReadFile struct {
	xfs.File
	read *atomic.Int64
}

func (f logReadFile) ReadAt(p []byte, off int64) (int, error) {
	n, err := f.File.ReadAt(p, off)
	f.read.Add(int64(n))
	return n, err
}

// tailFS zeroes the bytes of log 1 from from on in the first read that covers from.
type tailFS struct {
	xfs.FS
	from int64
	done *atomic.Bool
}

func (f tailFS) Sub(name string) (xfs.FS, error) {
	sub, err := f.FS.Sub(name)
	if err != nil || name != "" {
		return sub, err
	}
	return tailFS{FS: sub, from: f.from, done: f.done}, nil
}

func (f tailFS) Open(name string, flag int) (xfs.File, error) {
	file, err := f.FS.Open(name, flag)
	if err != nil || name != log.Name(1) {
		return file, err
	}
	return tailFile{File: file, fs: f}, nil
}

type tailFile struct {
	xfs.File
	fs tailFS
}

func (f tailFile) ReadAt(p []byte, off int64) (int, error) {
	n, err := f.File.ReadAt(p, off)
	covers := f.fs.from >= off && f.fs.from < off+int64(n)
	if covers && f.fs.done.CompareAndSwap(false, true) {
		clear(p[f.fs.from-off : n])
	}
	return n, err
}

// damageFS damages the byte at of log 1 in the first read that covers it.
type damageFS struct {
	xfs.FS
	at   int64
	done *atomic.Bool
}

func (f damageFS) Sub(name string) (xfs.FS, error) {
	sub, err := f.FS.Sub(name)
	if err != nil || name != "" {
		return sub, err
	}
	return damageFS{FS: sub, at: f.at, done: f.done}, nil
}

func (f damageFS) Open(name string, flag int) (xfs.File, error) {
	file, err := f.FS.Open(name, flag)
	if err != nil || name != log.Name(1) {
		return file, err
	}
	return damageFile{File: file, fs: f}, nil
}

type damageFile struct {
	xfs.File
	fs damageFS
}

func (f damageFile) ReadAt(p []byte, off int64) (int, error) {
	n, err := f.File.ReadAt(p, off)
	covers := f.fs.at >= off && f.fs.at < off+int64(n)
	if covers && f.fs.done.CompareAndSwap(false, true) {
		p[f.fs.at-off] ^= 0xFF
	}
	return n, err
}

// growingFS gives the log of generation 1 a size that grows by 1 MiB at each call, as
// the live file of a writer on another database of the same files does.
type growingFS struct{ xfs.FS }

func (f growingFS) Sub(name string) (xfs.FS, error) {
	sub, err := f.FS.Sub(name)
	if err != nil || name != "" {
		return sub, err
	}
	return growingFS{FS: sub}, nil
}

func (f growingFS) Open(name string, flag int) (xfs.File, error) {
	file, err := f.FS.Open(name, flag)
	if err != nil || name != log.Name(1) {
		return file, err
	}
	return growingFile{File: file}, nil
}

type growingFile struct{ xfs.File }

func (f growingFile) Stat() (os.FileInfo, error) {
	info, err := f.File.Stat()
	return &growingInfo{FileInfo: info}, err
}

type growingInfo struct {
	os.FileInfo
	calls int64
}

func (i *growingInfo) Size() int64 {
	i.calls++
	return i.FileInfo.Size() + (i.calls-1)<<20
}

var errHeadCrash = xerrors.New("crash at a write of a head")

// headCrashFS models a crash at each write of a head: the write zeros each block that
// it touches, then fails.
type headCrashFS struct{ xfs.FS }

func (f headCrashFS) Sub(name string) (xfs.FS, error) {
	sub, err := f.FS.Sub(name)
	if err != nil || name != "" {
		return sub, err
	}
	return headCrashFS{FS: sub}, nil
}

func (f headCrashFS) Open(name string, flag int) (xfs.File, error) {
	file, err := f.FS.Open(name, flag)
	if err != nil || !strings.HasSuffix(name, ".head") {
		return file, err
	}
	return headCrashFile{File: file}, nil
}

type headCrashFile struct{ xfs.File }

func (f headCrashFile) WriteAt(p []byte, off int64) (int, error) {
	start := off &^ (log.BlockSize - 1)
	end := (off + int64(len(p)) + log.BlockSize - 1) &^ (log.BlockSize - 1)
	if _, err := f.File.WriteAt(make([]byte, end-start), start); err != nil {
		return 0, err
	}
	return 0, errHeadCrash
}
