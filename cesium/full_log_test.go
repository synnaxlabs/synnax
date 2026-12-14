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
	"os"
	"path"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/log"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// logSpaceFS stands for a disk with no space for a new log while full is true: it
// refuses to create a log file and to write a log file other than log 1. When freed
// holds a path, the removal of the file at that path clears full.
type logSpaceFS struct {
	xfs.FS
	dir   string
	full  *atomic.Bool
	freed *atomic.Value
}

func (f logSpaceFS) Sub(name string) (xfs.FS, error) {
	sub, err := f.FS.Sub(name)
	if err != nil {
		return nil, err
	}
	return logSpaceFS{
		FS:    sub,
		dir:   path.Join(f.dir, name),
		full:  f.full,
		freed: f.freed,
	}, nil
}

func (f logSpaceFS) Open(name string, flag int) (xfs.File, error) {
	if !strings.HasSuffix(name, ".log") || path.Base(name) == log.Name(1) {
		return f.FS.Open(name, flag)
	}
	if f.full.Load() && flag&os.O_CREATE != 0 {
		exists, err := f.Exists(name)
		if err != nil {
			return nil, err
		}
		if !exists {
			return nil, syscall.ENOSPC
		}
	}
	file, err := f.FS.Open(name, flag)
	if err != nil {
		return nil, err
	}
	return logSpaceFile{File: file, full: f.full}, nil
}

func (f logSpaceFS) Remove(name string) error {
	if err := f.FS.Remove(name); err != nil {
		return err
	}
	if f.freed != nil && f.freed.Load() == path.Join(f.dir, name) {
		f.full.Store(false)
	}
	return nil
}

type logSpaceFile struct {
	xfs.File
	full *atomic.Bool
}

func (f logSpaceFile) WriteAt(p []byte, off int64) (int, error) {
	if f.full.Load() {
		return 0, syscall.ENOSPC
	}
	return f.File.WriteAt(p, off)
}

var _ = Describe("A full log", func() {
	It("Should take writes again with no restart once the disk has space for the "+
		"next log", func(ctx SpecContext) {
		var full atomic.Bool
		full.Store(true)
		mem := xfs.NewMem()
		db := mustOpenDBOnFS(
			ctx,
			logSpaceFS{FS: mem, full: &full},
			cesium.WithPointerLog(),
		)
		key := GenerateChannelKey()
		Expect(db.CreateChannel(
			ctx,
			cesium.Channel{Key: key, IsIndex: true, DataType: telem.TimestampT},
		)).To(Succeed())
		open := func(i int) (*cesium.Writer, error) {
			return db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: []cesium.ChannelKey{key},
				Clock:    key,
				Start:    telem.TimeStamp(i) * telem.SecondTS,
			})
		}
		// write writes, commits, and syncs the sample of key at i seconds.
		write := func(w *cesium.Writer, i int) error {
			fr := telem.UnaryFrame(key, telem.NewSeriesSecondsTSV(telem.TimeStamp(i)))
			if _, _, err := w.Write(ctx, fr, nil); err != nil {
				return err
			}
			if _, _, err := w.Commit(ctx, nil); err != nil {
				return err
			}
			return w.Sync(ctx)
		}
		w := MustSucceed(open(1))
		i := 1
		var err error
		for ; err == nil; i++ {
			Expect(i).To(BeNumerically("<", 100_000))
			err = write(w, i)
		}
		refused := And(
			MatchError(ContainSubstring("log file is full")),
			MatchError(syscall.ENOSPC),
		)
		Expect(err).To(refused)
		Expect(w.Close()).To(refused)
		full.Store(false)
		Eventually(func() error {
			i++
			w, err := open(i)
			if err != nil {
				return err
			}
			return errors.Join(write(w, i), w.Close())
		}).WithTimeout(10 * time.Second).Should(Succeed())
	})

	It("Should free the file of a segment that a delete emptied while a writer held "+
		"it, and take writes again with no restart once that file goes", func(
		ctx SpecContext,
	) {
		var (
			full  atomic.Bool
			freed atomic.Value
		)
		full.Store(true)
		mem := xfs.NewMem()
		db := mustOpenDBOnFS(
			ctx,
			logSpaceFS{FS: mem, full: &full, freed: &freed},
			cesium.WithPointerLog(),
		)
		idx, filler := GenerateChannelKey(), GenerateChannelKey()
		Expect(db.CreateChannel(
			ctx,
			cesium.Channel{Key: idx, IsIndex: true, DataType: telem.TimestampT},
			cesium.Channel{Key: filler, IsIndex: true, DataType: telem.TimestampT},
		)).To(Succeed())
		open := func(key cesium.ChannelKey, i int) (*cesium.Writer, error) {
			return db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: []cesium.ChannelKey{key},
				Clock:    key,
				Start:    telem.TimeStamp(i) * telem.SecondTS,
			})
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
			return w.Sync(ctx)
		}
		first := MustSucceed(open(idx, 1))
		Expect(write(first, idx, 1)).To(Succeed())
		Expect(first.Close()).To(Succeed())
		w := MustSucceed(open(filler, 1))
		i := 1
		var err error
		for ; err == nil; i++ {
			Expect(i).To(BeNumerically("<", 100_000))
			err = write(w, filler, i)
		}
		refused := MatchError(ContainSubstring("log file is full"))
		Expect(err).To(refused)
		Expect(w.Close()).To(refused)
		var segments []string
		for _, info := range MustSucceed(mem.List(channelKeyToPath(idx))) {
			if strings.HasSuffix(info.Name(), ".seg") {
				segments = append(segments, info.Name())
			}
		}
		Expect(segments).To(HaveLen(1))
		freed.Store(path.Join(channelKeyToPath(idx), segments[0]))
		// next takes over the segment of first, which the delete then empties.
		next := MustSucceed(open(idx, 2))
		Expect(db.DeleteTimeRange(
			ctx,
			[]cesium.ChannelKey{idx},
			telem.SecondTS.Range(2*telem.SecondTS),
		)).To(Succeed())
		Expect(next.Close()).To(refused)
		Eventually(full.Load).WithTimeout(10 * time.Second).Should(BeFalse())
		Eventually(func() error {
			i++
			w, err := open(filler, i)
			if err != nil {
				return err
			}
			return errors.Join(write(w, filler, i), w.Close())
		}).WithTimeout(10 * time.Second).Should(Succeed())
		Expect(mem.Exists(log.Name(2))).To(BeTrue())
	})
})
