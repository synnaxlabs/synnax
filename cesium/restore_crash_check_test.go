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
	"path"
	"strings"
	"sync"
	"sync/atomic"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	. "github.com/synnaxlabs/alamos/testutil"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/meta"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// restoreCrashes are the crashes that each step of a restore takes. Each keeps every
// write to a file it keeps, so no metadata file is torn: one keeps nothing that is not
// durable, one keeps all of it, and unordered and ordered entries each keep a part.
var restoreCrashes = func() []fault.CrashConfig {
	const keys = 6
	cfgs := make([]fault.CrashConfig, 0, 2+2*keys)
	cfgs = append(
		cfgs,
		fault.CrashConfig{},
		fault.CrashConfig{EntrySurvivalRate: 1, DataSurvivalRate: 1},
	)
	for key := range uint64(keys) {
		cfgs = append(
			cfgs,
			fault.CrashConfig{RunKey: key, EntrySurvivalRate: 0.5, DataSurvivalRate: 1},
			fault.CrashConfig{
				RunKey:            key,
				EntrySurvivalRate: 0.5,
				EntriesOrdered:    true,
				DataSurvivalRate:  1,
			},
		)
	}
	return cfgs
}()

// restoreImage holds two copies of a crash image of a disk at one step of a restore.
type restoreImage struct {
	// open is the copy for an open, and again is the copy for a restore run again.
	open, again *fault.FS
	step        string
	// returned is true when the restore returned before the step.
	returned bool
}

// stepImager takes a crash image of disk for each of restoreCrashes after each change
// to it while armed.
type stepImager struct {
	disk     *fault.FS
	err      error
	images   []restoreImage
	mu       sync.Mutex
	armed    atomic.Bool
	returned atomic.Bool
}

func (m *stepImager) take(step string) {
	if !m.armed.Load() {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for i, cfg := range restoreCrashes {
		open, err := m.disk.Crash(cfg)
		if err != nil {
			m.err = errors.Join(m.err, err)
			continue
		}
		again, err := m.disk.Crash(cfg)
		if err != nil {
			m.err = errors.Join(m.err, err)
			continue
		}
		m.images = append(m.images, restoreImage{
			open:     open,
			again:    again,
			step:     fmt.Sprintf("%s, crash %d", step, i),
			returned: m.returned.Load(),
		})
	}
}

// stepFS calls its imager after each change to the disk, in each directory.
type stepFS struct {
	xfs.FS
	m   *stepImager
	dir string
}

func (f stepFS) Sub(name string) (xfs.FS, error) {
	sub, err := f.FS.Sub(name)
	f.m.take("make of " + path.Join(f.dir, name))
	if err != nil {
		return nil, err
	}
	return stepFS{FS: sub, m: f.m, dir: path.Join(f.dir, name)}, nil
}

func (f stepFS) Open(name string, flag int) (xfs.File, error) {
	full := path.Join(f.dir, name)
	file, err := f.FS.Open(name, flag)
	f.m.take("open of " + full)
	if err != nil {
		return nil, err
	}
	return stepFile{File: file, m: f.m, name: full}, nil
}

func (f stepFS) Remove(name string) error {
	err := f.FS.Remove(name)
	f.m.take("remove of " + path.Join(f.dir, name))
	return err
}

func (f stepFS) Rename(from, to string) error {
	err := f.FS.Rename(from, to)
	f.m.take("rename of " + path.Join(f.dir, from))
	return err
}

func (f stepFS) SyncDir(name string) error {
	err := f.FS.SyncDir(name)
	f.m.take("sync of the directory " + path.Join(f.dir, name))
	return err
}

type stepFile struct {
	xfs.File
	m    *stepImager
	name string
}

func (f stepFile) Write(p []byte) (int, error) {
	n, err := f.File.Write(p)
	f.m.take("write of " + f.name)
	return n, err
}

func (f stepFile) WriteAt(p []byte, off int64) (int, error) {
	n, err := f.File.WriteAt(p, off)
	f.m.take("write of " + f.name)
	return n, err
}

func (f stepFile) Truncate(size int64) error {
	err := f.File.Truncate(size)
	f.m.take("truncate of " + f.name)
	return err
}

func (f stepFile) Sync() error {
	err := f.File.Sync()
	f.m.take("sync of " + f.name)
	return err
}

var _ = Describe("Restore crashes", func() {
	var (
		disk                    *fault.FS
		backup                  xfs.FS
		kept, deleted, orphaned cesium.ChannelKey
		m                       *stepImager
	)
	// Ginkgo keeps these vars until the suite ends, with the files of the last DB.
	BeforeEach(func() { DeferCleanup(func() { disk, backup, m = nil, nil, nil }) })
	createIndex := func(ctx SpecContext, db *cesium.DB, key cesium.ChannelKey) {
		GinkgoHelper()
		Expect(db.CreateChannel(ctx, cesium.Channel{
			Key:      key,
			IsIndex:  true,
			DataType: telem.TimestampT,
		})).To(Succeed())
		Expect(commitFrame(ctx, db, telem.SecondTS, telem.UnaryFrame(
			key,
			telem.NewSeriesSecondsTSV(1, 2, 3),
		))).To(Succeed())
	}
	samples := func(ctx SpecContext, db *cesium.DB, key cesium.ChannelKey) int64 {
		GinkgoHelper()
		return MustSucceed(db.Read(ctx, telem.TimeRangeMax, key)).Get(key).Len()
	}
	// restoredDir reports whether fs holds the directory of key with its metadata file
	// and no data file, as a restore leaves it.
	restoredDir := func(fs xfs.FS, key cesium.ChannelKey) bool {
		infos, err := fs.List(channelKeyToPath(key))
		return err == nil && len(infos) == 1 && infos[0].Name() == meta.File
	}
	// openImage opens a DB on image, and expects no error and no background error.
	openImage := func(ctx SpecContext, img restoreImage, image *fault.FS) *cesium.DB {
		GinkgoHelper()
		var (
			mu     sync.Mutex
			failed []error
		)
		db, err := cesium.Open(
			ctx,
			"",
			cesium.WithFS(image),
			cesium.WithInstrumentation(PanicLogger()),
			cesium.WithErrorHandler(func(err error) {
				// A restore writes the metadata of the deleted channel with no sync, so
				// a crash can leave its directory with no metadata, which Open skips.
				if errors.Is(err, cesium.ErrMetaInvalid) && strings.Contains(
					err.Error(),
					fmt.Sprintf("channel <%d>", deleted),
				) {
					return
				}
				mu.Lock()
				defer mu.Unlock()
				failed = append(failed, err)
			}),
		)
		Expect(err).ToNot(HaveOccurred(), "crash at the %s", img.step)
		DeferCleanup(func() {
			mu.Lock()
			defer mu.Unlock()
			Expect(failed).To(BeEmpty(), "crash at the %s: %v", img.step, failed)
		})
		return db
	}
	// expectOpen opens the image of a crash after RestoreMeta returned, twice. The
	// deleted channel is back with no data, or absent when its metadata never reached
	// the disk, and an open never drops a restored channel.
	expectOpen := func(ctx SpecContext, img restoreImage) {
		GinkgoHelper()
		restored := restoredDir(img.open, deleted)
		for range 2 {
			db := openImage(ctx, img, img.open)
			Expect(samples(ctx, db, kept)).To(Equal(int64(3)), img.step)
			_, err := db.RetrieveChannel(ctx, deleted)
			if restored {
				Expect(err).ToNot(
					HaveOccurred(),
					"the open dropped the restored channel after a crash at the %s",
					img.step,
				)
			}
			if err == nil {
				Expect(samples(ctx, db, deleted)).To(
					BeZero(),
					"the deleted channel kept its data after a crash at the %s",
					img.step,
				)
			}
			if _, err = db.RetrieveChannel(ctx, orphaned); err == nil {
				Expect(samples(ctx, db, orphaned)).To(Equal(int64(3)), img.step)
			}
			Expect(db.Close(ctx)).To(Succeed())
		}
	}
	// expectAgain runs RestoreMeta again on the image of a crash, as an undo that a
	// crash cut short does, and expects the deleted channel back with no data.
	expectAgain := func(ctx SpecContext, img restoreImage) {
		GinkgoHelper()
		Expect(cesium.RestoreMeta(ctx, img.again, backup, "orphans")).
			To(Succeed(), "crash at the %s", img.step)
		for range 2 {
			db := openImage(ctx, img, img.again)
			Expect(samples(ctx, db, kept)).To(Equal(int64(3)), img.step)
			_, err := db.RetrieveChannel(ctx, deleted)
			Expect(err).ToNot(
				HaveOccurred(),
				"a restore run again lost the deleted channel after a crash at the %s",
				img.step,
			)
			Expect(samples(ctx, db, deleted)).To(BeZero(), img.step)
			Expect(db.RetrieveChannel(ctx, orphaned)).Error().
				To(MatchError(cesium.ErrChannelNotFound), img.step)
			Expect(db.Close(ctx)).To(Succeed())
		}
	}
	// The disk holds kept and deleted, which backup knows, and orphaned, which it does
	// not. A Close while an iterator held deleted left its delete live.
	BeforeEach(func(ctx SpecContext) {
		disk = MustSucceed(fault.New(fault.Config{}))
		kept, deleted, orphaned =
			GenerateChannelKey(), GenerateChannelKey(), GenerateChannelKey()
		db := openDBOnFS(ctx, disk)
		stop := GoRun(ctx, db.Run)
		createIndex(ctx, db, kept)
		createIndex(ctx, db, deleted)
		Expect(stop()).To(Succeed())
		Expect(db.Close(ctx)).To(Succeed())
		backup = xfs.NewMem()
		for _, file := range MustSucceed(cesium.MetaFiles(disk)) {
			dir := MustSucceed(backup.Sub(path.Dir(file)))
			data := MustSucceed(xfs.ReadFile(disk, file))
			Expect(xfs.WriteFile(dir, path.Base(file), data)).To(Succeed())
		}
		db = openDBOnFS(ctx, disk)
		stop = GoRun(ctx, db.Run)
		createIndex(ctx, db, orphaned)
		iter := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
			Bounds:   telem.TimeRangeMax,
			Channels: []cesium.ChannelKey{deleted},
		}))
		Expect(db.Delete([]cesium.ChannelKey{deleted})).To(Succeed())
		Expect(stop()).To(Succeed())
		Expect(db.Close(ctx)).To(MatchError(cesium.ErrOpen))
		Expect(iter.Close()).To(Succeed())
		Expect(db.Close(ctx)).To(Succeed())
		disk.Writeback()
		m = &stepImager{disk: disk}
		m.armed.Store(true)
	})

	It("Should give back the deleted channel empty with no delete, or keep the "+
		"state before the restore, after a crash at any step of RestoreMeta",
		func(ctx SpecContext) {
			Expect(cesium.RestoreMeta(ctx, stepFS{FS: disk, m: m}, backup, "orphans")).
				To(Succeed())
			m.returned.Store(true)
			m.take("return of RestoreMeta")
			Expect(m.err).ToNot(HaveOccurred())
			Expect(m.images).ToNot(BeEmpty())
			for _, img := range m.images {
				// A crash before RestoreMeta returns leaves the mark of an undo that
				// did not finish, so the next start refuses until the undo runs again.
				if img.returned {
					expectOpen(ctx, img)
				}
				expectAgain(ctx, img)
			}
		})

	It("Should load each channel of a cleared delete whole, or keep the delete, after "+
		"a crash at any step of ClearDeletes", func(ctx SpecContext) {
		Expect(cesium.ClearDeletes(stepFS{FS: disk, m: m})).To(Succeed())
		m.returned.Store(true)
		m.take("return of ClearDeletes")
		Expect(m.err).ToNot(HaveOccurred())
		Expect(m.images).ToNot(BeEmpty())
		for _, img := range m.images {
			db := openImage(ctx, img, img.open)
			Expect(samples(ctx, db, kept)).To(Equal(int64(3)), img.step)
			Expect(samples(ctx, db, orphaned)).To(Equal(int64(3)), img.step)
			_, err := db.RetrieveChannel(ctx, deleted)
			if err == nil {
				Expect(samples(ctx, db, deleted)).To(Equal(int64(3)), img.step)
			} else {
				Expect(err).To(MatchError(cesium.ErrChannelNotFound), img.step)
				Expect(img.returned).To(
					BeFalse(),
					"the open dropped a cleared channel after a crash at the %s",
					img.step,
				)
			}
			Expect(db.Close(ctx)).To(Succeed())
		}
	})
})
