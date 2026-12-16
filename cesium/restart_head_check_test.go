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
	"math/rand/v2"
	"os"
	"path"
	"sync"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/checkpoint"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// restartCrashes are the crashes that each step takes: one that keeps nothing that is
// not durable, one that keeps all of it, and unordered and ordered entries that each
// keep a part. Each image holds a copy of up to three logs of minLogFileSize.
var restartCrashes = createCrashes[:4]

// maxRestartImages bounds the crash images that a restartImager holds.
const maxRestartImages = 64 * 4

var errRestartImages = errors.New("too many crash images")

// restartImager takes a crash image of disk for each of restartCrashes after each
// change to it while armed, and stops at maxRestartImages.
type restartImager struct {
	disk   *fault.FS
	err    error
	images []createImage
	mu     sync.Mutex
	armed  atomic.Bool
}

func (m *restartImager) take(step string) {
	if !m.armed.Load() {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.images)+len(restartCrashes) > maxRestartImages {
		m.err = errors.Wrap(errRestartImages, step)
		return
	}
	for i, cfg := range restartCrashes {
		image, err := m.disk.Crash(cfg)
		if err != nil {
			m.err = errors.Join(m.err, err)
			continue
		}
		m.images = append(m.images, createImage{
			disk: image,
			step: fmt.Sprintf("%s, crash %d", step, i),
		})
	}
}

// restartImageFS calls its imager after each change to the disk, in each directory. An
// open that neither creates nor truncates is no change.
type restartImageFS struct {
	xfs.FS
	m   *restartImager
	dir string
}

func (f restartImageFS) Sub(name string) (xfs.FS, error) {
	sub, err := f.FS.Sub(name)
	f.m.take("make of " + path.Join(f.dir, name))
	if err != nil {
		return nil, err
	}
	return restartImageFS{FS: sub, m: f.m, dir: path.Join(f.dir, name)}, nil
}

func (f restartImageFS) Open(name string, flag int) (xfs.File, error) {
	full := path.Join(f.dir, name)
	file, err := f.FS.Open(name, flag)
	if flag&(os.O_CREATE|os.O_TRUNC) != 0 {
		f.m.take("open of " + full)
	}
	if err != nil {
		return nil, err
	}
	return restartImageFile{File: file, m: f.m, name: full}, nil
}

func (f restartImageFS) Remove(name string) error {
	err := f.FS.Remove(name)
	f.m.take("remove of " + path.Join(f.dir, name))
	return err
}

func (f restartImageFS) Rename(from, to string) error {
	err := f.FS.Rename(from, to)
	f.m.take("rename of " + path.Join(f.dir, from))
	return err
}

func (f restartImageFS) SyncDir(name string) error {
	err := f.FS.SyncDir(name)
	f.m.take("sync of the directory " + path.Join(f.dir, name))
	return err
}

type restartImageFile struct {
	xfs.File
	m    *restartImager
	name string
}

func (f restartImageFile) Write(p []byte) (int, error) {
	n, err := f.File.Write(p)
	f.m.take("write of " + f.name)
	return n, err
}

func (f restartImageFile) WriteAt(p []byte, off int64) (int, error) {
	n, err := f.File.WriteAt(p, off)
	f.m.take("write of " + f.name)
	return n, err
}

func (f restartImageFile) Truncate(size int64) error {
	err := f.File.Truncate(size)
	f.m.take("truncate of " + f.name)
	return err
}

func (f restartImageFile) Sync() error {
	err := f.File.Sync()
	f.m.take("sync of " + f.name)
	return err
}

var _ = Describe("Check: a crash in an open that logs its Restart in the next log",
	func() {
		const (
			size  = minLogFileSize
			clock = cesium.ChannelKey(1)
		)
		open := func(ctx context.Context, fs xfs.FS) (*cesium.DB, error) {
			return cesium.Open(
				ctx,
				"",
				cesium.WithFS(fs),
				cesium.WithPointerLog(),
				cesium.WithRandom(rand.NewPCG(1, 2)),
				cesium.WithLogFileSize(telem.Size(size)),
			)
		}
		It("Should open twice from each crash image, and keep each synced sample",
			SpecTimeout(10*time.Minute),
			func(ctx SpecContext) {
				disk := MustSucceed(fault.New(fault.Config{}))
				end := &atomic.Int64{}
				db := MustSucceed(open(ctx, noNextLogFS{FS: disk, end: end}))
				// The open fills log 1 with zeros.
				end.Store(0)
				stop := GoRun(ctx, db.Run)
				w, commit := openClock(ctx, db, clock)
				var synced int64
				for end.Load() <= size/4*3+32*log.BlockSize {
					synced++
					Expect(commit(telem.TimeStamp(synced))).To(Succeed())
				}
				Expect(w.Close(ctx)).To(Succeed())
				image := MustSucceed(disk.Crash(fault.CrashConfig{}))
				Expect(errors.Join(stop(), db.Close(ctx))).To(Succeed())
				Expect(log.Prepare(image, 2, size)).To(Succeed())
				m := &restartImager{disk: image}
				m.armed.Store(true)
				db = MustSucceed(open(ctx, restartImageFS{FS: image, m: m}))
				stop = GoRun(ctx, db.Run)
				Eventually(func() error {
					_, _, err := checkpoint.Read(image, 2)
					return err
				}).WithTimeout(time.Minute).Should(Succeed())
				Expect(errors.Join(stop(), db.Close(ctx))).To(Succeed())
				m.armed.Store(false)
				Expect(m.err).ToNot(HaveOccurred())
				Expect(len(m.images)).To(BeNumerically(">", len(restartCrashes)))
				for _, img := range m.images {
					for range 2 {
						got, err := open(ctx, img.disk)
						Expect(err).ToNot(HaveOccurred(), img.step)
						fr := MustSucceed(got.Read(ctx, telem.TimeRangeMax, clock))
						Expect(fr.Len()).To(BeEquivalentTo(synced), img.step)
						Expect(errors.Join(GoRun(ctx, got.Run)(), got.Close(ctx))).
							To(Succeed(), img.step)
					}
				}
			})
	})
