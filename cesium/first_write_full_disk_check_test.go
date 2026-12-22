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
	"path"
	"sync/atomic"
	"syscall"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// errDirFault is the error of a directory sync that a fullDirFS fails.
var errDirFault = errors.New("injected fault of a directory sync")

// fullDirFS fails each write to a segment file of the channel in full, as a full disk
// does. Key zero names none. It fails each directory sync while dirs is true.
type fullDirFS struct {
	xfs.FS
	full *atomic.Uint32
	dirs *atomic.Bool
}

func (f fullDirFS) Sub(name string) (xfs.FS, error) {
	sub, err := f.FS.Sub(name)
	if err != nil {
		return nil, err
	}
	f.FS = sub
	return f, nil
}

func (f fullDirFS) SyncDir(name string) error {
	if f.dirs.Load() {
		return errDirFault
	}
	return f.FS.SyncDir(name)
}

func (f fullDirFS) Open(name string, flag int) (xfs.File, error) {
	file, err := f.FS.Open(name, flag)
	if err != nil || path.Ext(name) != ".seg" {
		return file, err
	}
	return fullDirFile{File: file, dir: path.Dir(name), full: f.full}, nil
}

type fullDirFile struct {
	xfs.File
	dir  string
	full *atomic.Uint32
}

func (f fullDirFile) WriteAt(p []byte, off int64) (int, error) {
	if f.dir == channelKeyToPath(f.full.Load()) {
		return 0, syscall.ENOSPC
	}
	return f.File.WriteAt(p, off)
}

var _ = Describe("Check: a segment whose first write finds a full disk", func() {
	const idx, data = cesium.ChannelKey(1), cesium.ChannelKey(2)
	keys := []cesium.ChannelKey{idx, data}

	// open opens a writer of the clock and the data at second start.
	open := func(
		ctx SpecContext,
		db *cesium.DB,
		start telem.TimeStamp,
	) *cesium.Writer {
		GinkgoHelper()
		return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: keys,
			Clock:    idx,
			Start:    start * telem.SecondTS,
			Types: testutil.Types(
				testutil.Channel{Key: idx, IsIndex: true, DataType: telem.TimestampT},
				testutil.Channel{Key: data, Index: idx, DataType: telem.Int64T},
			),
		}))
	}

	// expectKept crashes disk, with nothing on it that no sync made durable, and
	// expects an Open to give the samples of seconds and to take a new commit.
	expectKept := func(ctx SpecContext, disk *fault.FS, seconds ...telem.TimeStamp) {
		GinkgoHelper()
		db := mustOpenDBOnFS(
			ctx,
			MustSucceed(disk.Crash(fault.CrashConfig{RunKey: 1})),
			cesium.WithPointerLog(),
		)
		w := open(ctx, db, 100)
		Expect(commitSeconds(ctx, w, keys, 100)).To(Succeed())
		Expect(w.Close(ctx)).To(Succeed())
		values := make([]int64, 0, len(seconds)+1)
		for _, s := range append(seconds, 100) {
			values = append(values, int64(s))
		}
		f := MustSucceed(db.Read(ctx, telem.TimeRangeMax, data))
		var got []byte
		for s := range f.Series() {
			got = append(got, s.Data...)
		}
		Expect(got).To(Equal(telem.NewSeries(values).Data))
	}

	// next is what comes after the write that found no room, which breaks its writer.
	type next int
	const (
		// nothing is the close of the broken writer alone.
		nothing next = iota
		// another is the next writer.
		another
		// restarted is the next writer after a restart of the DB.
		restarted
	)

	DescribeTable("Should keep each synced sample over a power loss",
		func(ctx SpecContext, full cesium.ChannelKey, rolls bool, then next) {
			disk := MustSucceed(fault.New(fault.Config{RunKey: 1}))
			fs := fullDirFS{FS: disk, full: &atomic.Uint32{}, dirs: &atomic.Bool{}}
			opts := []cesium.Option{cesium.WithPointerLog()}
			if rolls {
				// Each commit seals its segment, so the next write creates one.
				opts = append(opts, cesium.WithFileSizeCap(1))
			}
			var (
				db   *cesium.DB
				stop func()
				kept []telem.TimeStamp
			)
			start := func() {
				GinkgoHelper()
				db = DeferCloseContext(openDBOnFS(ctx, fs, opts...))
				stop = StartRun(db.Run)
			}
			start()
			w := open(ctx, db, 10)
			if rolls {
				Expect(commitSeconds(ctx, w, keys, 10, 11)).To(Succeed())
				kept = append(kept, 10, 11)
			}
			fs.full.Store(full)
			Expect(commitSeconds(ctx, w, keys, 20, 21)).To(MatchError(syscall.ENOSPC))
			fs.full.Store(0)
			Expect(w.Close(ctx)).To(MatchError(syscall.ENOSPC))
			if then == restarted {
				stop()
				Expect(db.Close(ctx)).To(Succeed())
				start()
			}
			if then != nothing {
				w = open(ctx, db, 30)
				Expect(commitSeconds(ctx, w, keys, 30, 31)).To(Succeed())
				DeferCleanup(func() { Expect(w.Close(ctx)).To(Succeed()) })
				kept = append(kept, 30, 31)
			}
			expectKept(ctx, disk, kept...)
		},
		Entry("of no writer, after the clock found no room", idx, false, nothing),
		Entry("of no writer, after the data found no room", data, false, nothing),
		Entry("of a new writer, after the clock found no room", idx, false, another),
		Entry("of a new writer, after the data found no room", data, false, another),
		Entry("after a restart, when the clock found no room", idx, false, restarted),
		Entry("after a restart, when the data found no room", data, false, restarted),
		Entry("from before a roll of the clock that found no room", idx, true, nothing),
		Entry("from before a roll of the data that found no room", data, true, nothing),
		Entry("of a new writer, after a roll of the clock", idx, true, another),
		Entry("of a new writer, after a roll of the data", data, true, another),
		Entry("after a restart and a roll of the clock", idx, true, restarted),
		Entry("after a restart and a roll of the data", data, true, restarted),
	)

	It("Should keep the samples of the next writer after a failed directory sync too",
		func(ctx SpecContext) {
			disk := MustSucceed(fault.New(fault.Config{RunKey: 1}))
			fs := fullDirFS{FS: disk, full: &atomic.Uint32{}, dirs: &atomic.Bool{}}
			db := mustOpenDBOnFS(ctx, fs, cesium.WithPointerLog())
			fs.full.Store(idx)
			fs.dirs.Store(true)
			w := open(ctx, db, 10)
			// The first write of a key makes its directory, so the sync of the root
			// fails before the segment write finds no room.
			Expect(commitSeconds(ctx, w, keys, 10, 11)).To(MatchError(errDirFault))
			Expect(w.Close(ctx)).To(MatchError(errDirFault))
			fs.full.Store(0)
			fs.dirs.Store(false)
			w = open(ctx, db, 30)
			Expect(commitSeconds(ctx, w, keys, 30, 31)).To(Succeed())
			expectKept(ctx, disk, 30, 31)
			Expect(w.Close(ctx)).To(Succeed())
		},
	)
})
