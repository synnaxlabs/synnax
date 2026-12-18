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
	"strconv"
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

// maxRestartImages bounds the crash images that a restartImager checks.
const maxRestartImages = 64 * 4

var errRestartImages = errors.New("too many crash images")

// restartImager takes a crash image of disk for each of restartCrashes after each
// change to it while armed, and checks each image before it takes the next, so that
// one image at a time is in memory. It keeps the first failure in err, and stops at
// maxRestartImages. check runs on the goroutines of the DB on disk, so it returns its
// failure instead of asserting.
type restartImager struct {
	disk  *fault.FS
	check func(image *fault.FS, step string) error
	err   error
	mu    sync.Mutex
	armed atomic.Bool
	// checked counts the images that passed check, held the images in memory, and
	// maxHeld the most that were in memory at once.
	checked, held, maxHeld int
}

func (m *restartImager) take(step string) {
	if !m.armed.Load() {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.err != nil {
		return
	}
	if m.checked+len(restartCrashes) > maxRestartImages {
		m.err = errors.Wrap(errRestartImages, step)
		return
	}
	for i, cfg := range restartCrashes {
		image, err := m.disk.Crash(cfg)
		if err != nil {
			m.err = err
			return
		}
		m.held++
		m.maxHeld = max(m.maxHeld, m.held)
		err = m.check(image, fmt.Sprintf("%s, crash %d", step, i))
		m.held--
		if err != nil {
			m.err = err
			return
		}
		m.checked++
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
		// shorten cuts the one segment file of clock in fs, so that none of its blocks
		// passes its check.
		shorten := func(fs xfs.FS) {
			GinkgoHelper()
			dir := MustSucceed(fs.Sub(strconv.Itoa(int(clock))))
			names := filesEnding(fs, clock, ".seg")
			Expect(names).To(HaveLen(1))
			f := MustSucceed(dir.Open(names[0], os.O_RDWR))
			Expect(f.Truncate(MustSucceed(f.Stat()).Size() / 2)).To(Succeed())
			Expect(f.Sync()).To(Succeed())
			Expect(f.Close()).To(Succeed())
		}
		// fill writes linked plain marks in log 1 of fs up to its end.
		fill := func(fs xfs.FS) {
			GinkgoHelper()
			b := MustSucceed(xfs.ReadFile(fs, log.Name(1)))
			id := MustBeOk(log.HeaderDB(b))
			var last log.Frame
			at := int64(log.FramesStart)
			for off := log.NextMagic(b, 0, at); off >= 0; off = log.NextMagic(b, 0, at) {
				last = MustSucceed(log.DecodeFrame(b[off:], id, 1, uint64(off)))
				at = off + int64(last.Size())
			}
			mark := log.Frame{
				Sequence: last.Sequence + uint64(last.Count), PrevCRC: last.CRC,
			}
			at = (at + log.BlockSize - 1) &^ (log.BlockSize - 1)
			for ; at < size; at += log.BlockSize {
				copy(b[at:], mark.Append(nil, id, 1, uint64(at)))
				mark.PrevCRC = mark.CRC
			}
			f := MustSucceed(fs.Open(log.Name(1), os.O_RDWR))
			MustSucceed(f.WriteAt(b, 0))
			Expect(f.Sync()).To(Succeed())
			Expect(f.Close()).To(Succeed())
		}
		DescribeTable(
			"Should open twice from each crash image, and read the same samples",
			func(ctx SpecContext, short, full bool) {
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
				want := synced
				if short {
					shorten(image)
					want = 0
				}
				if full {
					fill(image)
				} else {
					Expect(log.Prepare(image, 2, size)).To(Succeed())
				}
				m := &restartImager{
					disk: image,
					check: func(img *fault.FS, step string) error {
						for range 2 {
							if err := openRestartImage(
								ctx,
								open,
								img,
								clock,
								want,
							); err != nil {
								return errors.Wrap(err, step)
							}
						}
						return nil
					},
				}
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
				Expect(m.checked).To(BeNumerically(">", len(restartCrashes)))
				Expect(m.maxHeld).To(Equal(1))
			},
			Entry("with whole segments and a whole next log",
				SpecTimeout(10*time.Minute), false, false),
			Entry("with a short segment and a whole next log",
				SpecTimeout(10*time.Minute), true, false),
			Entry("with whole segments, a full log, and no next log",
				SpecTimeout(10*time.Minute), false, true),
			Entry("with a short segment, a full log, and no next log",
				SpecTimeout(10*time.Minute), true, true),
		)
	})

// openRestartImage opens a DB on image, reads clock, runs the DB until it settles, and
// closes it. It returns an error when a step fails or the read holds other than want
// samples. It calls no Gomega assertion, because a restartImager calls it on the
// goroutines of another DB.
func openRestartImage(
	ctx context.Context,
	open func(context.Context, xfs.FS) (*cesium.DB, error),
	image *fault.FS,
	clock cesium.ChannelKey,
	want int64,
) (err error) {
	db, err := open(ctx, image)
	if err != nil {
		return err
	}
	fr, err := db.Read(ctx, telem.TimeRangeMax, clock)
	if err == nil && fr.Len() != want {
		err = errors.Newf("read %d samples, want %d", fr.Len(), want)
	}
	// GoRun panics when ctx ends before the run settles.
	defer func() {
		if r := recover(); r != nil {
			err = errors.Join(err, errors.Newf("%v", r), db.Close(ctx))
		}
	}()
	return errors.Join(err, GoRun(ctx, db.Run)(), db.Close(ctx))
}
