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
	"slices"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	fstestutil "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	. "github.com/synnaxlabs/x/testutil"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
)

// crashPair returns a strict crash image of disk, which keeps only its durable state,
// and a lossy one, which also keeps a random part of the rest. key seeds both.
func crashPair(disk *fault.FS, key uint64) (strict, lossy *fault.FS, err error) {
	if strict, err = disk.Crash(fault.CrashConfig{RunKey: key}); err != nil {
		return nil, nil, err
	}
	lossy, err = disk.Crash(fault.CrashConfig{
		RunKey:            key,
		DataSurvivalRate:  0.5,
		TornRate:          0.25,
		EntrySurvivalRate: 0.5,
	})
	return strict, lossy, err
}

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
	strict, lossy, err := crashPair(im.disk, uint64(len(im.list))+1)
	if err != nil {
		im.err = err
		return
	}
	im.list = append(
		im.list,
		rewriteImage{strict: strict, lossy: lossy, wants: im.wants},
	)
}

// watch returns a file system over the disk that takes an image after each change.
func (im *rewriteImages) watch() *fstestutil.Interceptor {
	GinkgoHelper()
	calls := fstestutil.Intercept(im.disk)
	calls.After(fstestutil.Changes, im.take)
	return calls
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
				rate:   unpaced,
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
			fs:    im.watch(),
			clock: timetestutil.NewClock(time.Unix(1_000_000, 0)),
			rate:  unpaced,
		}
		w.open(ctx)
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
