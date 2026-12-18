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
	"slices"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
)

// rewriteFast is a rate at which a rewrite of a few segments never waits.
const rewriteFast telem.Size = 1 << 55

type rewriteImage struct {
	strict, lossy *fault.FS
	// acked is true for an image taken after the delete returned.
	acked bool
}

// rewriteImages takes a strict and a lossy crash image of disk after each call that
// changes it, while armed.
type rewriteImages struct {
	mu    sync.Mutex
	disk  *fault.FS
	armed bool
	acked bool
	list  []rewriteImage
	err   error
}

func (im *rewriteImages) set(armed, acked bool) {
	im.mu.Lock()
	defer im.mu.Unlock()
	im.armed, im.acked = armed, acked
}

func (im *rewriteImages) take() {
	im.mu.Lock()
	defer im.mu.Unlock()
	if !im.armed || im.err != nil {
		return
	}
	key := uint64(len(im.list)) + 1
	strict, err := im.disk.Crash(fault.CrashConfig{RunKey: key})
	if err != nil {
		im.err = err
		return
	}
	lossy, err := im.disk.Crash(fault.CrashConfig{
		RunKey:            key,
		DataSurvivalRate:  0.5,
		TornRate:          0.25,
		EntrySurvivalRate: 0.5,
	})
	if err != nil {
		im.err = err
		return
	}
	im.list = append(
		im.list,
		rewriteImage{strict: strict, lossy: lossy, acked: im.acked},
	)
}

type rewriteFS struct {
	xfs.FS
	im *rewriteImages
}

func (f *rewriteFS) Open(name string, flag int) (xfs.File, error) {
	h, err := f.FS.Open(name, flag)
	if flag&os.O_CREATE != 0 {
		f.im.take()
	}
	if err != nil {
		return h, err
	}
	return &rewriteFile{File: h, im: f.im}, nil
}

func (f *rewriteFS) Sub(name string) (xfs.FS, error) {
	sub, err := f.FS.Sub(name)
	if err != nil {
		return sub, err
	}
	f.im.take()
	return &rewriteFS{FS: sub, im: f.im}, nil
}

func (f *rewriteFS) Remove(name string) error {
	err := f.FS.Remove(name)
	f.im.take()
	return err
}

func (f *rewriteFS) Rename(oldPath, newPath string) error {
	err := f.FS.Rename(oldPath, newPath)
	f.im.take()
	return err
}

func (f *rewriteFS) SyncDir(name string) error {
	err := f.FS.SyncDir(name)
	f.im.take()
	return err
}

type rewriteFile struct {
	xfs.File
	im *rewriteImages
}

func (f *rewriteFile) Write(p []byte) (int, error) {
	n, err := f.File.Write(p)
	f.im.take()
	return n, err
}

func (f *rewriteFile) WriteAt(p []byte, off int64) (int, error) {
	n, err := f.File.WriteAt(p, off)
	f.im.take()
	return n, err
}

func (f *rewriteFile) Truncate(size int64) error {
	err := f.File.Truncate(size)
	f.im.take()
	return err
}

func (f *rewriteFile) Sync() error {
	err := f.File.Sync()
	f.im.take()
	return err
}

var _ = Describe("Check: a crash at each disk call of a rewrite", func() {
	It("Should open each image with the samples that the delete left, or all of "+
		"them before it returned, and rewrite the segment again with no file left "+
		"over", func(ctx SpecContext) {
		disk := MustSucceed(fault.New(fault.Config{}))
		im := &rewriteImages{disk: disk}
		w := &waitDB{
			disk:  disk,
			fs:    &rewriteFS{FS: disk, im: im},
			clock: timetestutil.NewClock(time.Unix(1_000_000, 0)),
			rate:  rewriteFast,
		}
		w.open(ctx)
		Expect(w.db.CreateChannel(
			ctx,
			cesium.Channel{Key: waitIndex, IsIndex: true, DataType: telem.TimestampT},
			cesium.Channel{Key: waitData, Index: waitIndex, DataType: telem.Float64T},
			cesium.Channel{Key: waitNudge, IsIndex: true, DataType: telem.TimestampT},
		)).To(Succeed())
		all := []int{0, 1, 2}
		w.write(ctx, all...)
		w.switchHead(ctx)
		before := w.files()
		im.set(true, false)
		Expect(w.db.DeleteTimeRange(
			ctx,
			[]cesium.ChannelKey{waitData},
			waitCut1,
		)).To(Succeed())
		im.set(true, true)
		w.drain(ctx)
		im.set(false, true)
		cut, whole := waitValues(all, waitCut1), waitValues(all)
		Expect(w.read(ctx)).To(Equal(cut))
		files := w.files()
		Expect(waitSegments(files)).To(Equal(3))
		Expect(files).ToNot(Equal(before), "the rewrite of the cut segment")
		w.close(ctx)
		im.mu.Lock()
		defer im.mu.Unlock()
		Expect(im.err).ToNot(HaveOccurred())
		Expect(len(im.list)).To(BeNumerically(">", 20))
		for i := range im.list {
			for _, lossy := range []bool{false, true} {
				image := im.list[i].strict
				if lossy {
					image = im.list[i].lossy
				}
				By(fmt.Sprintf("image %d, lossy %v, delete returned %v",
					i, lossy, im.list[i].acked))
				r := &waitDB{
					disk:   image,
					fs:     image,
					clock:  timetestutil.NewClock(time.Unix(1_000_000, 0)),
					rate:   rewriteFast,
					nudges: 100,
				}
				r.open(ctx)
				got := r.read(ctx)
				wants := [][]float64{cut}
				if !im.list[i].acked {
					wants = append(wants, whole)
				}
				Expect(slices.ContainsFunc(wants, func(want []float64) bool {
					return slices.Equal(got, want)
				})).To(BeTrue(), "%d samples", len(got))
				r.drain(ctx)
				Expect(r.read(ctx)).To(Equal(got))
				Expect(waitSegments(r.files())).To(Equal(3))
				Expect(r.errors()).To(BeEmpty())
				r.close(ctx)
			}
			im.list[i] = rewriteImage{}
		}
	})
})
