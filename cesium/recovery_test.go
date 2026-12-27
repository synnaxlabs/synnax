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
	"github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/cesium/testutil/oldlayout"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Recovery", func() {
	var fs xfs.FS
	BeforeEach(func() {
		DeferCleanup(func() { fs = nil })
		fs = xfs.NewMem()
	})
	open := func(ctx context.Context) (*cesium.DB, error) {
		return cesium.Open(
			ctx,
			"",
			cesium.WithFS(fs), heldIdentity(fs),
			cesium.WithLogFileSize(minLogFileSize),
			cesium.WithRandom(rand.NewPCG(1, 2)),
		)
	}
	// intercept puts rules between the database and fs.
	intercept := func() *Interceptor {
		disk := Intercept(fs)
		fs = disk
		return disk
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
			Expect(db.Close(ctx)).To(Succeed())
			Expect(fs.Exists(checkpoint.Name(1))).To(BeTrue())
		},
		Entry("alone"),
		Entry("with a create cut short", log.Name(1), checkpoint.Name(1)),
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
		intercept().Add(readsOf(log.Name(1)), func(c *Call, next func() error) error {
			err := next()
			read.Add(int64(len(c.Data)))
			return err
		})
		cycle(ctx)
		Expect(read.Load()).To(BeNumerically("<=", 2*info.Size()+log.BlockSize))
	})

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
			cesium.WithLogFileSize(minLogFileSize),
		))
		stop := StartRun(db.Run)
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Types:    map[cesium.ChannelKey]telem.DataType{1: telem.TimestampT},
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
			cesium.WithLogFileSize(minLogFileSize),
			cesium.WithFileSizeCap(1<<30+1),
		)).Error().To(MatchError(validate.ErrValidation))
		Expect(fs.List("")).To(BeEmpty())
		db := MustSucceed(cesium.Open(
			ctx,
			"",
			cesium.WithFS(fs), heldIdentity(fs),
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

	DescribeTable("Should refuse a log with a valid frame after a bad one",
		func(ctx SpecContext, misread bool) {
			cycle(ctx)
			cycle(ctx)
			offsets := frameOffsets()
			Expect(offsets).To(HaveLen(3))
			flip(offsets[0] + 8)
			if misread {
				disk := intercept()
				for _, off := range offsets[1:] {
					disk.Add(badRead(log.Name(1), off+8, flipByte))
				}
			}
			Expect(open(ctx)).Error().To(And(
				MatchError(place.ErrCorrupt),
				MatchError(ContainSubstring("holds a valid frame at")),
			))
		},
		Entry("that the first read finds", false),
		Entry("that only a second read finds", true),
	)

	// window is the size of the windows of the second read of a log.
	const window = 16 * log.BlockSize
	DescribeTable("Should refuse a log whose valid frame after its last one only a "+
		"second read finds", func(ctx SpecContext, from int64) {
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
		at := (end + from) &^ 7
		frame := log.Frame{Count: 1, Sequence: 1, Entries: make([]byte, 256)}
		MustSucceed(f.WriteAt(
			frame.Append(nil, binary.LittleEndian.Uint64(b[16:]), 1, uint64(at)),
			at,
		))
		Expect(f.Close()).To(Succeed())
		intercept().Add(badRead(log.Name(1), at, zeroBytes))
		Expect(open(ctx)).Error().To(And(
			MatchError(place.ErrCorrupt),
			MatchError(ContainSubstring("holds a valid frame at "+strconv.FormatInt(
				at,
				10,
			))),
		))
	},
		Entry("across the end of a window of that read", int64(window-64)),
		Entry("in a later window of that read", int64(64*window+64)),
	)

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
				Types:    map[cesium.ChannelKey]telem.DataType{1: telem.TimestampT},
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
				DataOf(fr.Get(1)),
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
			channels := make([]testutil.Channel, len(keys))
			for i := range keys {
				keys[i] = cesium.ChannelKey(i + 1)
				channels[i] = testutil.Channel{
					Key:      keys[i],
					Index:    keys[0],
					DataType: telem.Int64T,
				}
			}
			channels[0] = testutil.Channel{
				Key: keys[0], IsIndex: true, DataType: telem.TimestampT,
			}
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: keys,
				Types:    testutil.Types(channels...),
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
		var heads atomic.Int64
		intercept().Add(On(OpWriteAt), func(c *Call, next func() error) error {
			if strings.HasSuffix(c.Path, ".head") {
				heads.Add(1)
			}
			return next()
		})
		cycle(ctx)
		Expect(heads.Load()).To(BeZero())
	})
})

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
