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
	// wants are the values that the image may hold.
	wants [][]float64
}

// rewriteImages takes a strict and a lossy crash image of disk after each call that
// changes it, while it expects values.
type rewriteImages struct {
	mu    sync.Mutex
	disk  *fault.FS
	wants [][]float64
	list  []rewriteImage
	err   error
}

// expect takes images from now on, each of which holds one of wants. With no wants, it
// stops.
func (im *rewriteImages) expect(wants ...[]float64) {
	im.mu.Lock()
	defer im.mu.Unlock()
	im.wants = wants
}

func (im *rewriteImages) take() {
	im.mu.Lock()
	defer im.mu.Unlock()
	if len(im.wants) == 0 || im.err != nil {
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
		rewriteImage{strict: strict, lossy: lossy, wants: im.wants},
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

// check opens each image, and expects it to hold one of its wants, also once every
// rewrite ended, with the data segment files that segments gives for those values.
func (im *rewriteImages) check(
	ctx context.Context,
	segments func(values []float64) int,
) {
	GinkgoHelper()
	im.mu.Lock()
	defer im.mu.Unlock()
	Expect(im.err).ToNot(HaveOccurred())
	Expect(len(im.list)).To(BeNumerically(">", 20))
	for i, image := range im.list {
		for _, disk := range []*fault.FS{image.strict, image.lossy} {
			By(fmt.Sprintf("image %d, lossy %v", i, disk == image.lossy))
			r := &waitDB{
				disk:   disk,
				fs:     disk,
				clock:  timetestutil.NewClock(time.Unix(1_000_000, 0)),
				rate:   rewriteFast,
				nudges: 100,
			}
			r.open(ctx)
			got := r.read(ctx)
			Expect(slices.ContainsFunc(image.wants, func(want []float64) bool {
				return slices.Equal(got, want)
			})).To(BeTrue(), "%d samples", len(got))
			r.drain(ctx)
			Expect(r.read(ctx)).To(Equal(got))
			Expect(waitSegments(r.files())).To(Equal(segments(got)))
			Expect(r.errors()).To(BeEmpty())
			r.close(ctx)
		}
		im.list[i] = rewriteImage{}
	}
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
		cut, whole := waitValues(all, waitCut1), waitValues(all)
		im.expect(cut, whole)
		Expect(w.db.DeleteTimeRange(
			ctx,
			[]cesium.ChannelKey{waitData},
			nil,
			waitCut1,
		)).To(Succeed())
		im.expect(cut)
		w.drain(ctx)
		im.expect()
		Expect(w.read(ctx)).To(Equal(cut))
		files := w.files()
		Expect(waitSegments(files)).To(Equal(3))
		Expect(files).ToNot(Equal(before), "the rewrite of the cut segment")
		w.close(ctx)
		im.check(ctx, func([]float64) int { return 3 })
	})
})
