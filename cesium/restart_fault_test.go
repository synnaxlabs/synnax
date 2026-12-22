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
	"fmt"
	"os"
	"sync/atomic"
	"syscall"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/checkpoint"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
)

type restartFaultFS struct {
	xfs.FS
	name     string
	fault    error
	refused  bool
	attempts atomic.Int32
}

func (fs *restartFaultFS) Sub(name string) (xfs.FS, error) {
	if name == "" {
		return fs, nil
	}
	return fs.FS.Sub(name)
}

func (fs *restartFaultFS) Open(name string, flag int) (xfs.File, error) {
	f, err := fs.FS.Open(name, flag)
	if err != nil || name != fs.name || flag != os.O_RDWR {
		return f, err
	}
	return &restartFaultFile{File: f, fs: fs}, nil
}

type restartFaultFile struct {
	xfs.File
	fs              *restartFaultFS
	header, pending bool
}

func (f *restartFaultFile) WriteAt(p []byte, off int64) (int, error) {
	if off < log.FramesStart {
		f.header = true
	}
	// The rewrite writes the header and the last frame on one handle. The
	// Restart writes on a new one.
	if !f.header || f.fs.name == log.Name(2) && off == 0 {
		if f.fs.attempts.Add(1) == 1 {
			if f.fs.refused {
				return 0, f.fs.fault
			}
			f.pending = true
		}
	}
	return f.File.WriteAt(p, off)
}

func (f *restartFaultFile) Sync() error {
	if f.pending {
		return f.fs.fault
	}
	return f.File.Sync()
}

var _ = Describe("Restart frame limits", func() {
	const dbID = 17
	root := func(size int64, head *state.Snapshot, full bool) xfs.FS {
		GinkgoHelper()
		fs := xfs.NewMem()
		Expect(checkpoint.Write(fs, dbID, 1, head)).To(Succeed())
		Expect(log.Prepare(fs, 1, size)).To(Succeed())
		f := MustSucceed(fs.Open(log.Name(1), os.O_RDWR))
		h := log.Header{DB: dbID, Generation: 1, Size: uint64(size), Sequence: 1}
		Expect(log.WriteHeader(f, h)).To(Succeed())
		if full {
			mark := log.Frame{Sequence: 1, PrevCRC: h.CRC()}
			for off := int64(log.FramesStart); off < size*3/4; off += log.BlockSize {
				MustSucceed(f.WriteAt(mark.Append(nil, dbID, 1, uint64(off)), off))
				mark.PrevCRC = mark.CRC
			}
		}
		Expect(f.Sync()).To(Succeed())
		Expect(f.Close()).To(Succeed())
		return fs
	}
	cleanLog := func(free int) (xfs.FS, uint32) {
		GinkgoHelper()
		fs := root(minLogFileSize, &state.Snapshot{}, false)
		f := MustSucceed(fs.Open(log.Name(1), os.O_RDWR))
		b := make([]byte, log.HeaderSize)
		MustSucceed(f.ReadAt(b, 0))
		h := MustSucceed(log.DecodeHeader(b, dbID, 1, 0))
		mark := log.Frame{Sequence: h.Sequence, PrevCRC: h.CRC()}
		end := int64(minLogFileSize - free*log.BlockSize)
		for off := int64(log.FramesStart); off < end; off += log.BlockSize {
			mark.Clean = off+log.BlockSize == end
			MustSucceed(f.WriteAt(mark.Append(nil, dbID, 1, uint64(off)), off))
			mark.PrevCRC = mark.CRC
		}
		Expect(f.Sync()).To(Succeed())
		Expect(f.Close()).To(Succeed())
		return fs, mark.CRC
	}

	DescribeTable("Should replace a clean stop before any write", func(
		ctx SpecContext, free int, linked, refused bool,
	) {
		fs, prev := cleanLog(free)
		gen, off := uint64(1), uint64(minLogFileSize-free*log.BlockSize)
		if linked {
			Expect(log.Prepare(fs, 2, minLogFileSize)).To(Succeed())
			f := MustSucceed(fs.Open(log.Name(2), os.O_RDWR))
			h := log.Header{
				DB:         dbID,
				Generation: 2,
				Sequence:   1,
				Size:       minLogFileSize,
				PrevCRC:    prev,
			}
			Expect(log.WriteHeader(f, h)).To(Succeed())
			Expect(f.Sync()).To(Succeed())
			Expect(f.Close()).To(Succeed())
			prev, gen, off = h.CRC(), 2, log.FramesStart
		}
		var full atomic.Bool
		clock := timetestutil.NewClock(time.Now())
		input := fs
		var failure error
		if refused {
			if free > 0 {
				failure = errors.New("plain mark refused")
				input = &restartFaultFS{
					FS: fs, name: log.Name(1), fault: failure, refused: true,
				}
			} else {
				full.Store(true)
				failure = syscall.ENOSPC
				input = logSpaceFS{FS: fs, full: &full}
			}
		}
		reports := make(chan error, 4)
		// The step that makes log 2 gives its file the full size before it marks log 2
		// ready, so the wait for log 2 also waits until no step runs.
		var steps atomic.Int32
		exec := func(f func()) {
			steps.Add(1)
			go func() {
				defer steps.Add(-1)
				f()
			}()
		}
		open := func() *cesium.DB {
			return openDBOnFS(
				ctx,
				input,
				cesium.WithPointerLog(),
				cesium.WithClock(clock),
				cesium.WithExecutor(exec),
				cesium.WithErrorHandler(func(err error) { reports <- err }),
			)
		}
		before := MustSucceed(xfs.ReadFile(fs, log.Name(1)))
		db := open()
		if refused {
			Expect(reports).To(Receive(MatchError(failure)))
			Expect(db.Delete([]cesium.ChannelKey{1})).To(MatchError(failure))
			Expect(MustSucceed(xfs.ReadFile(fs, log.Name(1)))).To(Equal(before))
			if free == 0 {
				Expect(db.Close(ctx)).To(Succeed())
				Expect(MustSucceed(xfs.ReadFile(fs, log.Name(1)))).To(Equal(before))
				db = open()
				Expect(reports).To(Receive(MatchError(failure)))
			}
		}
		stop := StartRun(db.Run)
		if refused {
			Eventually(clock.Pending).Should(Equal(1))
			full.Store(false)
			clock.Advance(time.Second)
		}
		restart := free == 0 && !linked
		if restart {
			gen, off = 2, log.FramesStart
		}
		Eventually(func(g Gomega) {
			b, err := xfs.ReadFile(fs, log.Name(gen))
			g.Expect(err).NotTo(HaveOccurred())
			g.Expect(b).To(HaveLen(minLogFileSize))
			frame, err := log.DecodeFrame(b[off:], dbID, gen, off)
			g.Expect(err).NotTo(HaveOccurred())
			g.Expect(frame.Clean).To(BeFalse())
			g.Expect(frame.Sequence).To(Equal(uint64(1)))
			if restart {
				h, err := log.DecodeHeader(b, dbID, 2, 0)
				g.Expect(err).NotTo(HaveOccurred())
				g.Expect(h.PrevCRC).To(Equal(prev))
				g.Expect(frame.PrevCRC).To(Equal(h.CRC()))
				g.Expect(frame.Count).To(Equal(uint32(1)))
				var d log.Decoder
				_, err = d.Reset(frame.Entries)
				g.Expect(err).NotTo(HaveOccurred())
				rec, ok, err := d.Next()
				g.Expect(err).NotTo(HaveOccurred())
				g.Expect(ok).To(BeTrue())
				g.Expect(rec).To(BeAssignableToTypeOf(&log.Restart{}))
			} else {
				g.Expect(frame.PrevCRC).To(Equal(prev))
				g.Expect(frame.Count).To(BeZero())
				g.Expect(frame.Entries).To(BeEmpty())
				g.Expect(fs.Exists(checkpoint.Name(2))).To(BeFalse())
			}
		}).Should(Succeed())
		if gen == 1 {
			Eventually(func(g Gomega) {
				info, err := fs.Stat(log.Name(2))
				g.Expect(err).NotTo(HaveOccurred())
				g.Expect(info.Size()).To(Equal(int64(minLogFileSize)))
				g.Expect(steps.Load()).To(BeZero())
			}).Should(Succeed())
		}
		key := cesium.ChannelKey(100)
		Expect(db.CreateChannel(ctx, cesium.Channel{
			Key: key, IsIndex: true, DataType: telem.TimestampT,
		})).To(Succeed())
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: []cesium.ChannelKey{key}, Clock: key, Start: telem.SecondTS,
		}))
		MustSucceed2(
			w.Write(ctx, telem.UnaryFrame(key, telem.NewSeriesV(telem.SecondTS)), nil),
		)
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Sync(ctx)).To(Succeed())
		Expect(w.Close(ctx)).To(Succeed())
		stop()
		Expect(db.Close(ctx)).To(Succeed())
		re := mustOpenDBOnFS(ctx, fs, cesium.WithPointerLog())
		Expect(
			MustSucceed(re.Read(ctx, telem.TimeRangeMax, key)).Get(key).Len(),
		).To(Equal(int64(1)))
	},
		Entry("in the final block", 1, false, false),
		Entry("in a linked log with no frame", 0, true, false),
		Entry("with Restart in a new log", 0, false, false),
		Entry("after a refused plain mark", 3, false, true),
		Entry("after a second open with no room for Restart", 0, false, true),
	)
	DescribeTable(
		"Should stop writing after a failed sync",
		func(ctx SpecContext, next, clean bool) {
			var fs xfs.FS
			if clean {
				fs, _ = cleanLog(1)
			} else {
				fs = root(minLogFileSize, &state.Snapshot{}, next)
			}
			fault := &restartFaultFS{
				FS:    fs,
				name:  log.Name(1),
				fault: errors.New("failed restart sync"),
			}
			if next {
				Expect(log.Prepare(fs, 2, minLogFileSize)).To(Succeed())
				fault.name = log.Name(2)
			}
			var reported []error
			clock := timetestutil.NewClock(time.Now())
			db := openDBOnFS(
				ctx,
				fault,
				cesium.WithPointerLog(),
				cesium.WithClock(clock),
				cesium.WithErrorHandler(func(err error) {
					reported = append(reported, err)
				}),
			)
			Expect(
				reported,
			).To(ConsistOf(SatisfyAll(MatchError(fault.fault), beMarked(log.ErrSyncFailed))))
			before := MustSucceed(xfs.ReadFile(fs, fault.name))
			stop := StartRun(db.Run)
			Expect(db.Delete([]cesium.ChannelKey{1})).To(MatchError(fault.fault))
			clock.Advance(time.Minute)
			stop()
			Expect(db.Close(ctx)).To(Succeed())
			Expect(MustSucceed(xfs.ReadFile(fs, fault.name))).To(Equal(before))
			Expect(fs.Exists(checkpoint.Name(2))).To(BeFalse())
		},
		Entry("of the live frame", false, false),
		Entry("of a plain mark", false, true),
		Entry("of the switch header", true, false),
	)

	It(
		"Should leave an oversized repair pending without advancing the log",
		func(ctx SpecContext) {
			const (
				count = 32
				per   = 6000
				size  = 2 * log.MaxFrame
			)
			head := &state.Snapshot{
				Limits: state.Limits{Segments: count + 1, Alignments: count*per + 1},
			}
			segs := make([]state.Segment, count)
			for i := range segs {
				ps := make([]state.Pointer, per)
				for j := range ps {
					at := uint32(i*per + j + 1)
					ps[j] = state.Pointer{
						First:     telem.TimeStamp(at),
						Last:      telem.TimeStamp(at),
						Alignment: telem.NewAlignment(at, 0),
						Offset:    uint32(8 * j),
						Length:    8,
						Samples:   1,
					}
				}
				segs[i] = state.Segment{
					ID:       uint64(i + 1),
					Clock:    1,
					Version:  1,
					DataType: uint8(telem.CodeOf(telem.TimestampT)),
					Length:   8 * per,
					Pointers: state.NewPointers(ps...),
				}
			}
			head.Channels = []*state.Channel{state.NewChannel(1, segs...)}
			fs := root(size, head, false)
			dir := MustSucceed(fs.Sub("1"))
			for _, seg := range segs {
				Expect(
					xfs.WriteFile(dir, fmt.Sprintf("%016x.seg", seg.ID), nil),
				).To(Succeed())
			}
			before := MustSucceed(xfs.ReadFile(fs, log.Name(1)))
			var reported []error
			db := openDBOnFS(
				ctx,
				fs,
				cesium.WithPointerLog(),
				cesium.WithLogFileSize(size),
				cesium.WithErrorHandler(func(err error) {
					reported = append(reported, err)
				}),
			)
			Expect(
				reported,
			).To(ContainElement(MatchError(ContainSubstring(fmt.Sprintf("limit %d", log.MaxFrame)))))
			Expect(db.Close(ctx)).To(Succeed())
			Expect(fs.Exists(log.Name(2))).To(BeFalse())
			Expect(MustSucceed(xfs.ReadFile(fs, log.Name(1)))).To(Equal(before))
		},
	)
})
