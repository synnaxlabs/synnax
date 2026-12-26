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
	"path"
	"slices"
	"strings"
	"sync"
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
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

// logSpaceFS stands for a disk with no space for a new log while full is true: it
// refuses to create a log file, and each write past offset 0 of a log file other than
// log 1, so a header keeps its first copy alone. When freed holds a path, the removal
// of the file at that path clears full.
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
	if f.full.Load() && off > 0 {
		return 0, syscall.ENOSPC
	}
	return f.File.WriteAt(p, off)
}

// cowFS stands for a copy-on-write disk with no free block while full is true: it
// refuses each write to a log file, in the delete reserve too.
type cowFS struct {
	xfs.FS
	full *atomic.Bool
}

func (f cowFS) Sub(name string) (xfs.FS, error) {
	sub, err := f.FS.Sub(name)
	if err != nil {
		return nil, err
	}
	return cowFS{FS: sub, full: f.full}, nil
}

func (f cowFS) Open(name string, flag int) (xfs.File, error) {
	file, err := f.FS.Open(name, flag)
	if err != nil || !strings.HasSuffix(name, ".log") {
		return file, err
	}
	return cowFile{File: file, full: f.full}, nil
}

type cowFile struct {
	xfs.File
	full *atomic.Bool
}

func (f cowFile) WriteAt(p []byte, off int64) (int, error) {
	if f.full.Load() {
		return 0, syscall.ENOSPC
	}
	return f.File.WriteAt(p, off)
}

// rootFS calls onRemove before each removal in the root of a database, and onSync in
// place of each sync of the root, when they are set.
type rootFS struct {
	xfs.FS
	onRemove func(name string)
	onSync   func() error
}

func (f rootFS) Sub(name string) (xfs.FS, error) {
	if name == "" {
		return f, nil
	}
	return f.FS.Sub(name)
}

func (f rootFS) Remove(name string) error {
	if f.onRemove != nil {
		f.onRemove(name)
	}
	return f.FS.Remove(name)
}

func (f rootFS) SyncDir(name string) error {
	if name == "" && f.onSync != nil {
		return f.onSync()
	}
	return f.FS.SyncDir(name)
}

var _ = Describe("A full log", func() {
	open := func(
		ctx context.Context,
		db *cesium.DB,
		key cesium.ChannelKey,
		i int,
	) (*cesium.Writer, error) {
		return db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: []cesium.ChannelKey{key},
			Clock:    key,
			Start:    telem.TimeStamp(i) * telem.SecondTS,
			Types:    map[cesium.ChannelKey]telem.DataType{key: telem.TimestampT},
		})
	}
	// write writes, commits, and syncs the sample of key at i seconds.
	write := func(
		ctx context.Context,
		w *cesium.Writer,
		key cesium.ChannelKey,
		i int,
	) error {
		fr := telem.UnaryFrame(key, telem.NewSeriesSecondsTSV(telem.TimeStamp(i)))
		if _, _, err := w.Write(ctx, fr, nil); err != nil {
			return err
		}
		if _, _, err := w.Commit(ctx, nil); err != nil {
			return err
		}
		return w.Sync(ctx)
	}
	// fill writes the samples of key from 1 second on until the log refuses one, and
	// returns the second of that one.
	fill := func(ctx context.Context, db *cesium.DB, key cesium.ChannelKey) int {
		GinkgoHelper()
		w := MustSucceed(open(ctx, db, key, 1))
		for i := 1; ; i++ {
			Expect(i).To(BeNumerically("<", 100_000))
			if err := write(ctx, w, key, i); err != nil {
				refused := And(
					MatchError(ContainSubstring("log file is full")),
					MatchError(syscall.ENOSPC),
				)
				Expect(err).To(refused)
				Expect(w.Close(ctx)).To(refused)
				return i
			}
		}
	}
	// heals expects a write of key past i seconds to succeed with no restart.
	heals := func(ctx context.Context, db *cesium.DB, key cesium.ChannelKey, i int) {
		GinkgoHelper()
		Eventually(func() error {
			i++
			w, err := open(ctx, db, key, i)
			if err != nil {
				return err
			}
			return errors.Join(write(ctx, w, key, i), w.Close(ctx))
		}).WithTimeout(10 * time.Second).Should(Succeed())
	}

	It("Should take writes again with no restart once the disk has space for the "+
		"next log", func(ctx SpecContext) {
		var full atomic.Bool
		full.Store(true)
		mem := xfs.NewMem()
		db := mustOpenDBOnFS(
			ctx,
			logSpaceFS{FS: mem, full: &full},
		)
		key := GenerateChannelKey()
		refused := fill(ctx, db, key)
		full.Store(false)
		heals(ctx, db, key, refused)
	})

	It("Should keep a channel whose delete a full copy-on-write disk refuses, and "+
		"delete it with no restart once the disk has space", func(ctx SpecContext) {
		var full atomic.Bool
		db := mustOpenDBOnFS(
			ctx,
			cowFS{FS: xfs.NewMem(), full: &full},
		)
		key := GenerateChannelKey()
		w := MustSucceed(open(ctx, db, key, 1))
		Expect(write(ctx, w, key, 1)).To(Succeed())
		Expect(w.Close(ctx)).To(Succeed())
		full.Store(true)
		Expect(db.Delete([]cesium.ChannelKey{key})).To(MatchError(syscall.ENOSPC))
		Expect(db.Keys()).To(ContainElement(
			SatisfyAll(HaveField("Key", key), HaveField("Deleted", false)),
		))
		Expect(MustSucceed(db.Read(ctx, telem.TimeRangeMax, key)).Get(key).Series).
			To(ConsistOf(MatchSeriesDataV(telem.SecondTS)))
		full.Store(false)
		Eventually(func() error {
			return db.Delete([]cesium.ChannelKey{key})
		}).WithTimeout(10 * time.Second).Should(Succeed())
		Expect(db.Keys()).ToNot(ContainElement(
			SatisfyAll(HaveField("Key", key), HaveField("Deleted", false)),
		))
	})

	It("Should take writes in the live log when the disk fills at the header of the "+
		"next log, and keep them through a crash", func(ctx SpecContext) {
		var full atomic.Bool
		mem := xfs.NewMem()
		db := mustOpenDBOnFS(
			ctx,
			logSpaceFS{FS: mem, full: &full},
		)
		key := GenerateChannelKey()
		live := MustSucceed(mem.Stat(log.Name(1)))
		Eventually(func(g Gomega) {
			next, err := mem.Stat(log.Name(2))
			g.Expect(err).ToNot(HaveOccurred())
			g.Expect(next.Size()).To(Equal(live.Size()))
		}).Should(Succeed())
		full.Store(true)
		refused := fill(ctx, db, key)
		Expect(mem.Exists(log.Name(2))).To(BeFalse())
		image := xfs.NewMem()
		Expect(xfs.CopyDir(mem, image, "")).To(Succeed())
		crashed := mustOpenDBOnFS(ctx, image)
		fr := MustSucceed(crashed.Read(ctx, telem.TimeRangeMax, key))
		Expect(fr.Get(key).Len()).To(BeEquivalentTo(refused - 1))
		full.Store(false)
		heals(ctx, db, key, refused)
	})

	It("Should open after a crash cuts short the removal of a next log whose header "+
		"failed, and a later power loss", func(ctx SpecContext) {
		var (
			full       atomic.Bool
			mem, image = xfs.NewMem(), xfs.NewMem()
			next       = log.Name(2)
			removal    sync.Once
			copied     = make(chan error, 1)
		)
		db := mustOpenDBOnFS(
			ctx,
			logSpaceFS{FS: rootFS{FS: mem, onRemove: func(name string) {
				if name == next {
					removal.Do(func() { copied <- xfs.CopyDir(mem, image, "") })
				}
			}}, full: &full},
		)
		key := GenerateChannelKey()
		live := MustSucceed(mem.Stat(log.Name(1)))
		Eventually(func(g Gomega) {
			info, err := mem.Stat(next)
			g.Expect(err).ToNot(HaveOccurred())
			g.Expect(info.Size()).To(Equal(live.Size()))
		}).Should(Succeed())
		full.Store(true)
		fill(ctx, db, key)
		Expect(copied).To(Receive(BeNil()))

		// The process dies after the removal, before it syncs the root. The power fails
		// at the first sync of the root after that, which undoes the removal.
		removed := MustSucceed(xfs.ReadFile(image, next))
		Expect(image.Remove(next)).To(Succeed())
		var (
			lost = xfs.NewMem()
			loss sync.Once
		)
		restarted := mustOpenDBOnFS(
			ctx,
			logSpaceFS{FS: rootFS{FS: image, onSync: func() error {
				loss.Do(func() { copied <- xfs.CopyDir(image, lost, "") })
				return nil
			}}, full: &full},
		)
		Eventually(copied).Should(Receive(BeNil()))
		Expect(xfs.WriteFile(lost, next, removed)).To(Succeed())
		after := mustOpenDBOnFS(ctx, lost)
		Expect(MustSucceed(after.Read(ctx, telem.TimeRangeMax, key))).
			To(MatchFrame(MustSucceed(
				restarted.Read(ctx, telem.TimeRangeMax, key),
			)))
	})

	It("Should refuse to open after a clean stop when the root does not sync, as a "+
		"removed next log could come back", func(ctx SpecContext) {
		mem := xfs.NewMem()
		db := openDBOnFS(ctx, mem)
		StartRun(db.Run)()
		Expect(db.Close(ctx)).To(Succeed())
		refused := errors.New("the root does not sync")
		Expect(cesium.Open(
			ctx,
			"",
			cesium.WithFS(rootFS{FS: mem, onSync: func() error { return refused }}),
			heldIdentity(mem),
			cesium.WithLogFileSize(minLogFileSize),
		)).Error().To(MatchError(refused))
		mustOpenDBOnFS(ctx, mem)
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
		)
		idx, filler := GenerateChannelKey(), GenerateChannelKey()
		first := MustSucceed(open(ctx, db, idx, 1))
		Expect(write(ctx, first, idx, 1)).To(Succeed())
		Expect(first.Close(ctx)).To(Succeed())
		refused := fill(ctx, db, filler)
		var segments []string
		for _, info := range MustSucceed(mem.List(channelKeyToPath(idx))) {
			if strings.HasSuffix(info.Name(), ".seg") {
				segments = append(segments, info.Name())
			}
		}
		Expect(segments).To(HaveLen(1))
		freed.Store(path.Join(channelKeyToPath(idx), segments[0]))
		// next takes over the segment of first, which the delete then empties.
		next := MustSucceed(open(ctx, db, idx, 2))
		Expect(db.DeleteTimeRange(
			ctx,
			[]cesium.ChannelKey{idx},
			nil,
			telem.SecondTS.Range(2*telem.SecondTS),
		)).To(Succeed())
		Expect(next.Close(ctx)).To(Succeed())
		Eventually(full.Load).WithTimeout(10 * time.Second).Should(BeFalse())
		heals(ctx, db, filler, refused)
		Expect(mem.Exists(log.Name(2))).To(BeTrue())
	})

	It("Should go on with a live writer after a delete of most of its open file, and "+
		"free the space once the log has room", func(ctx SpecContext) {
		var full atomic.Bool
		full.Store(true)
		mem, errs := xfs.NewMem(), &errorLog{}
		db := mustOpenDBOnFS(ctx, logSpaceFS{FS: mem, full: &full}, errs.handler())
		idx, filler := GenerateChannelKey(), GenerateChannelKey()
		// The stamps fill 3 blocks of their file, and the delete takes 2 of them.
		const n, cut = 3 << 13, 2 << 13
		stamps := make([]telem.TimeStamp, n)
		for i := range stamps {
			stamps[i] = telem.TimeStamp(i+1) * telem.SecondTS
		}
		w := MustSucceed(open(ctx, db, idx, 1))
		MustSucceed2(w.Write(ctx, telem.UnaryFrame(idx, telem.NewSeries(stamps)), nil))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Sync(ctx)).To(Succeed())
		files := func() []string {
			GinkgoHelper()
			var out []string
			for _, info := range MustSucceed(mem.List(channelKeyToPath(idx))) {
				if strings.HasSuffix(info.Name(), ".seg") {
					out = append(out, info.Name())
				}
			}
			return out
		}
		old := files()
		Expect(old).To(HaveLen(1))
		refused := fill(ctx, db, filler)
		Eventually(w.SyncDue()).ShouldNot(Receive())
		Expect(db.DeleteTimeRange(
			ctx,
			[]cesium.ChannelKey{idx},
			nil,
			stamps[0].Range(stamps[cut]),
		)).To(Succeed())
		Eventually(w.SyncDue()).Should(Receive())
		Expect(w.Sync(ctx)).To(Succeed())
		Eventually(errs.sent).Should(ContainElement(SatisfyAll(
			MatchError(ContainSubstring("rewrite of segment")),
			MatchError(ContainSubstring("log file is full")),
		)))
		// A later signal can start another pass, whose new file stays until the log
		// refuses its Replace too.
		Eventually(files).Should(Equal(old))

		full.Store(false)
		heals(ctx, db, filler, refused)
		Eventually(files).Should(SatisfyAll(HaveLen(1), Not(Equal(old))))
		Expect(write(ctx, w, idx, n+1)).To(Succeed())
		Expect(w.Close(ctx)).To(Succeed())
		got := make([]telem.TimeStamp, 0, n)
		for _, s := range MustSucceed(db.Read(ctx, telem.TimeRangeMax, idx)).
			Get(idx).Series {
			got = append(got, s.Unmarshal[telem.TimeStamp]()...)
		}
		Expect(got).To(Equal(
			append(slices.Clone(stamps[cut:]), telem.TimeStamp(n+1)*telem.SecondTS),
		))
	})
})
