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
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/log"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// fullDiskFS fails, as a full disk does, each write to a log file other than live, so
// no next log file can be made, and each sync of a segment file once segments is set.
// The live log file is whole from its start, so its writes need no new room.
type fullDiskFS struct {
	xfs.FS
	// live is the only log file that takes writes, or "" when each one does.
	live string
	// logs fails each write of a log file while it is true.
	logs     *atomic.Bool
	segments *atomic.Bool
}

func (f fullDiskFS) Sub(name string) (xfs.FS, error) {
	sub, err := f.FS.Sub(name)
	if err != nil {
		return nil, err
	}
	return fullDiskFS{FS: sub, live: f.live, logs: f.logs, segments: f.segments}, nil
}

func (f fullDiskFS) Open(name string, flag int) (xfs.File, error) {
	file, err := f.FS.Open(name, flag)
	if err != nil {
		return nil, err
	}
	switch {
	case strings.HasSuffix(name, ".log"):
		return fullDiskFile{
			File:   file,
			writes: f.live != "" && path.Base(name) != f.live,
			logs:   f.logs,
		}, nil
	case strings.HasSuffix(name, ".seg"):
		return fullDiskFile{File: file, syncs: f.segments}, nil
	}
	return file, nil
}

type fullDiskFile struct {
	xfs.File
	writes bool
	logs   *atomic.Bool
	syncs  *atomic.Bool
}

func (f fullDiskFile) WriteAt(p []byte, off int64) (int, error) {
	if f.writes || (f.logs != nil && f.logs.Load()) {
		return 0, syscall.ENOSPC
	}
	return f.File.WriteAt(p, off)
}

func (f fullDiskFile) Sync() error {
	if f.syncs != nil && f.syncs.Load() {
		return syscall.ENOSPC
	}
	return f.File.Sync()
}

var _ = Describe("Deletes on a full disk", func() {
	It("Should log the Seals of a refused entry and a failed segment sync, and a "+
		"Tombstone, in the delete reserve, and free the files", func(ctx SpecContext) {
		var segmentsFull atomic.Bool
		mem := xfs.NewMem()
		db := mustOpenDBOnFS(
			ctx,
			fullDiskFS{FS: mem, live: log.Name(1), segments: &segmentsFull},
			cesium.WithPointerLog(),
		)
		idx := GenerateChannelKey()
		keys := make([]cesium.ChannelKey, 1, 64)
		channels := make([]cesium.Channel, 1, 64)
		keys[0] = idx
		channels[0] = cesium.Channel{
			Key: idx, IsIndex: true, DataType: telem.TimestampT,
		}
		for range 63 {
			key := GenerateChannelKey()
			keys = append(keys, key)
			channels = append(channels, cesium.Channel{
				Key:      key,
				Index:    idx,
				DataType: telem.Int64T,
			})
		}
		Expect(db.CreateChannel(ctx, channels...)).To(Succeed())
		// write writes and commits one sample of each key at i seconds, and syncs, so
		// each commit goes to the log as its own entry.
		write := func(w *cesium.Writer, i int) error {
			series := make([]telem.Series, len(keys))
			series[0] = telem.NewSeriesSecondsTSV(telem.TimeStamp(i))
			for k := range keys[1:] {
				series[k+1] = telem.NewSeriesV(int64(i))
			}
			if _, _, err := w.Write(
				ctx,
				telem.MultiFrame(keys, series),
				nil,
			); err != nil {
				return err
			}
			if _, _, err := w.Commit(ctx, nil); err != nil {
				return err
			}
			return w.Sync()
		}
		filler := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: keys,
			Clock:    idx,
			Start:    telem.SecondTS,
		}))
		var (
			err  error
			last int
		)
		for err == nil {
			last++
			err = write(filler, last)
		}
		Expect(err).To(MatchError(ContainSubstring("log file is full")))
		Expect(filler.Close()).To(MatchError(ContainSubstring("log file is full")))
		segmentsFull.Store(true)
		held := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: keys,
			Clock:    idx,
			Start:    telem.TimeStamp(last+1) * telem.SecondTS,
		}))
		// The full log refuses the Seals of the failed segment sync, so the state holds
		// them until the delete logs them in the delete reserve.
		Expect(write(held, last+1)).To(MatchError(syscall.ENOSPC))
		Expect(held.Close()).To(MatchError(syscall.ENOSPC))
		Expect(db.DeleteTimeRange(ctx, keys[1:2], telem.TimeRangeMax)).To(Succeed())
		Expect(MustSucceed(db.Read(ctx, telem.TimeRangeMax, keys[1])).Len()).
			To(BeZero())
		Eventually(func() int {
			segments := 0
			for _, info := range MustSucceed(mem.List(channelKeyToPath(keys[1]))) {
				if strings.HasSuffix(info.Name(), ".seg") {
					segments++
				}
			}
			return segments
		}).WithTimeout(10 * time.Second).Should(BeZero())
	})

	DescribeTable("Should log the Seal of a segment that a writer took over and "+
		"sealed, after a take back, so a delete that empties it unlinks its file", func(
		ctx SpecContext,
		logFull bool,
		failure types.GomegaMatcher,
	) {
		var segmentsFull atomic.Bool
		mem := xfs.NewMem()
		db := mustOpenDBOnFS(
			ctx,
			fullDiskFS{FS: mem, live: log.Name(1), segments: &segmentsFull},
			cesium.WithPointerLog(),
		)
		idx, data, other := GenerateChannelKey(), GenerateChannelKey(),
			GenerateChannelKey()
		Expect(db.CreateChannel(
			ctx,
			cesium.Channel{Key: idx, IsIndex: true, DataType: telem.TimestampT},
			cesium.Channel{Key: data, Index: idx, DataType: telem.Int64T},
			cesium.Channel{Key: other, IsIndex: true, DataType: telem.TimestampT},
		)).To(Succeed())
		// write writes and commits one sample of each of keys at i seconds, and syncs.
		write := func(keys []cesium.ChannelKey, i int, w *cesium.Writer) error {
			series := []telem.Series{telem.NewSeriesSecondsTSV(telem.TimeStamp(i))}
			if len(keys) > 1 {
				series = append(series, telem.NewSeriesV(int64(i)))
			}
			fr := telem.MultiFrame(keys, series)
			if _, _, err := w.Write(ctx, fr, nil); err != nil {
				return err
			}
			if _, _, err := w.Commit(ctx, nil); err != nil {
				return err
			}
			return w.Sync()
		}
		open := func(keys []cesium.ChannelKey, i int) *cesium.Writer {
			return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: keys,
				Clock:    keys[0],
				Start:    telem.TimeStamp(i) * telem.SecondTS,
			}))
		}
		keys := []cesium.ChannelKey{idx, data}
		first := open(keys, 1)
		Expect(write(keys, 1, first)).To(Succeed())
		Expect(first.Close()).To(Succeed())
		if logFull {
			filler := open([]cesium.ChannelKey{other}, 1)
			var err error
			for i := 1; err == nil; i++ {
				err = write([]cesium.ChannelKey{other}, i, filler)
			}
			Expect(err).To(failure)
			Expect(filler.Close()).To(failure)
		} else {
			segmentsFull.Store(true)
		}
		// The next writer takes over the open segments of first and seals them in its
		// own entry, which the failure loses.
		next := open(keys, 2)
		Expect(write(keys, 2, next)).To(failure)
		Expect(next.Close()).To(failure)
		Expect(db.DeleteTimeRange(ctx, keys[1:], telem.TimeRangeMax)).To(Succeed())
		Eventually(func() int {
			segments := 0
			for _, info := range MustSucceed(mem.List(channelKeyToPath(data))) {
				if strings.HasSuffix(info.Name(), ".seg") {
					segments++
				}
			}
			return segments
		}).WithTimeout(10 * time.Second).Should(BeZero())
	},
		Entry("when a full log refuses its entry", true,
			MatchError(ContainSubstring("log file is full"))),
		Entry("when its segment sync fails", false, MatchError(syscall.ENOSPC)),
	)

	It("Should log a refused Seal once when a later entry of its writer reaches the "+
		"log after a failed segment sync", func(ctx SpecContext) {
		var logsFull, segmentsFull atomic.Bool
		mem := xfs.NewMem()
		db := mustOpenDBOnFS(
			ctx,
			fullDiskFS{FS: mem, logs: &logsFull, segments: &segmentsFull},
			cesium.WithPointerLog(),
		)
		idx, filler := GenerateChannelKey(), GenerateChannelKey()
		Expect(db.CreateChannel(
			ctx,
			cesium.Channel{Key: idx, IsIndex: true, DataType: telem.TimestampT},
			cesium.Channel{Key: filler, IsIndex: true, DataType: telem.TimestampT},
		)).To(Succeed())
		open := func(key cesium.ChannelKey, i int) *cesium.Writer {
			GinkgoHelper()
			return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: []cesium.ChannelKey{key},
				Clock:    key,
				Start:    telem.TimeStamp(i) * telem.SecondTS,
			}))
		}
		// write writes, commits, and syncs the sample of key at i seconds.
		write := func(w *cesium.Writer, key cesium.ChannelKey, i int) error {
			fr := telem.UnaryFrame(key, telem.NewSeriesSecondsTSV(telem.TimeStamp(i)))
			if _, _, err := w.Write(ctx, fr, nil); err != nil {
				return err
			}
			if _, _, err := w.Commit(ctx, nil); err != nil {
				return err
			}
			return w.Sync()
		}
		first := open(idx, 1)
		Expect(write(first, idx, 1)).To(Succeed())
		Expect(first.Close()).To(Succeed())
		// next seals the segment of first that it takes over in its entry, which the
		// failed segment sync and the failed log write lose. Its close syncs the
		// segment again, which fails, and its entry reaches the log.
		next := open(idx, 2)
		segmentsFull.Store(true)
		logsFull.Store(true)
		Expect(write(next, idx, 2)).To(MatchError(syscall.ENOSPC))
		logsFull.Store(false)
		Expect(next.Close()).To(MatchError(syscall.ENOSPC))
		segmentsFull.Store(false)
		// The switch to log 2 logs each Seal that the state holds, and the log asks for
		// log 3 after it.
		w := open(filler, 1)
		i := 1
		for ; !MustSucceed(mem.Exists(log.Name(3))); i++ {
			Expect(i).To(BeNumerically("<", 100_000))
			Expect(write(w, filler, i)).To(Succeed())
		}
		Expect(write(w, filler, i)).To(Succeed())
		Expect(write(w, filler, i+1)).To(Succeed())
		Expect(w.Close()).To(Succeed())
	})

	DescribeTable("Should free the file of a segment that a delete emptied while a "+
		"writer held it, once the full log refuses the Seal of the writer",
		func(ctx SpecContext, written bool) {
			mem := xfs.NewMem()
			db := mustOpenDBOnFS(
				ctx,
				fullDiskFS{FS: mem, live: log.Name(1), segments: new(atomic.Bool)},
				cesium.WithPointerLog(),
			)
			idx, filler := GenerateChannelKey(), GenerateChannelKey()
			Expect(db.CreateChannel(
				ctx,
				cesium.Channel{Key: idx, IsIndex: true, DataType: telem.TimestampT},
				cesium.Channel{Key: filler, IsIndex: true, DataType: telem.TimestampT},
			)).To(Succeed())
			open := func(key cesium.ChannelKey, i int) *cesium.Writer {
				GinkgoHelper()
				return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
					Channels: []cesium.ChannelKey{key},
					Clock:    key,
					Start:    telem.TimeStamp(i) * telem.SecondTS,
				}))
			}
			// write writes, commits, and syncs the sample of key at i seconds.
			write := func(w *cesium.Writer, key cesium.ChannelKey, i int) error {
				fr := telem.UnaryFrame(
					key,
					telem.NewSeriesSecondsTSV(telem.TimeStamp(i)),
				)
				if _, _, err := w.Write(ctx, fr, nil); err != nil {
					return err
				}
				if _, _, err := w.Commit(ctx, nil); err != nil {
					return err
				}
				return w.Sync()
			}
			first := open(idx, 1)
			Expect(write(first, idx, 1)).To(Succeed())
			Expect(first.Close()).To(Succeed())
			w := open(filler, 1)
			var err error
			for i := 1; err == nil; i++ {
				err = write(w, filler, i)
			}
			full := MatchError(ContainSubstring("log file is full"))
			Expect(err).To(full)
			Expect(w.Close()).To(full)
			// next takes over the segment of first, which the delete then empties.
			next := open(idx, 2)
			Expect(db.DeleteTimeRange(
				ctx,
				[]cesium.ChannelKey{idx},
				telem.SecondTS.Range(2*telem.SecondTS),
			)).To(Succeed())
			if written {
				Expect(write(next, idx, 2)).To(full)
			}
			Expect(next.Close()).To(full)
			Eventually(func() []string {
				var segments []string
				for _, info := range MustSucceed(mem.List(channelKeyToPath(idx))) {
					if strings.HasSuffix(info.Name(), ".seg") {
						segments = append(segments, info.Name())
					}
				}
				return segments
			}).WithTimeout(10 * time.Second).Should(BeEmpty())
		},
		Entry("after a refused write", true),
		Entry("at a close with no write", false),
	)

	It("Should leave the delete reserve to deletes when writers past the commit limit "+
		"take back their samples", func(ctx SpecContext) {
		mem := xfs.NewMem()
		db := mustOpenDBOnFS(
			ctx,
			fullDiskFS{FS: mem, live: log.Name(1), segments: new(atomic.Bool)},
			cesium.WithPointerLog(),
		)
		// Each refused writer takes back the sample of its own segment, and a Seal of
		// one segment fills at least a block of 4 KiB, so 400 writers pass the 1 MiB
		// reserve.
		const writers = 400
		keys := make([]cesium.ChannelKey, writers+1)
		channels := make([]cesium.Channel, writers+1)
		for i := range keys {
			keys[i] = GenerateChannelKey()
			channels[i] = cesium.Channel{
				Key: keys[i], IsIndex: true, DataType: telem.TimestampT,
			}
		}
		Expect(db.CreateChannel(ctx, channels...)).To(Succeed())
		open := func(key cesium.ChannelKey) *cesium.Writer {
			GinkgoHelper()
			return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: []cesium.ChannelKey{key},
				Clock:    key,
				Start:    telem.SecondTS,
			}))
		}
		// write writes, commits, and syncs the sample of key at i seconds.
		write := func(w *cesium.Writer, key cesium.ChannelKey, i int) error {
			fr := telem.UnaryFrame(key, telem.NewSeriesSecondsTSV(telem.TimeStamp(i)))
			if _, _, err := w.Write(ctx, fr, nil); err != nil {
				return err
			}
			if _, _, err := w.Commit(ctx, nil); err != nil {
				return err
			}
			return w.Sync()
		}
		held := make([]*cesium.Writer, writers)
		for i := range held {
			held[i] = open(keys[i])
			Expect(write(held[i], keys[i], 1)).To(Succeed())
		}
		filler := open(keys[writers])
		var err error
		for i := 1; err == nil; i++ {
			err = write(filler, keys[writers], i)
		}
		full := MatchError(ContainSubstring("log file is full"))
		Expect(err).To(full)
		Expect(filler.Close()).To(full)
		for i, w := range held {
			Expect(write(w, keys[i], 2)).To(full)
			Expect(w.Close()).To(full)
		}
		Expect(db.DeleteTimeRange(ctx, keys[:1], telem.TimeRangeMax)).To(Succeed())
		Eventually(func() []string {
			var segments []string
			for _, info := range MustSucceed(mem.List(channelKeyToPath(keys[0]))) {
				if strings.HasSuffix(info.Name(), ".seg") {
					segments = append(segments, info.Name())
				}
			}
			return segments
		}).WithTimeout(10 * time.Second).Should(BeEmpty())
	})
})
