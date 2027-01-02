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
	"maps"
	"math/rand/v2"
	"path"
	"slices"
	"sync"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/cesium/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
)

// segmentRoom is the disk space that segment files share.
type segmentRoom struct {
	mu sync.Mutex
	// left is the bytes that the files can still take.
	left int64
	// sizes holds the size of each file.
	sizes map[string]int64
	// onRefused is called at each write that failed.
	onRefused func()
}

func (r *segmentRoom) set(left int64, onRefused func()) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.left, r.onRefused = left, onRefused
}

// take takes the bytes that a write of name up to end adds from the room. It returns
// false when they do not fit.
func (r *segmentRoom) take(name string, end int64) bool {
	r.mu.Lock()
	grow := max(end-r.sizes[name], 0)
	if grow <= r.left {
		defer r.mu.Unlock()
		r.left -= grow
		r.sizes[name] += grow
		return true
	}
	onRefused := r.onRefused
	r.mu.Unlock()
	onRefused()
	return false
}

// give gives the bytes of the removed file name back.
func (r *segmentRoom) give(name string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.left += r.sizes[name]
	delete(r.sizes, name)
}

// gave reports whether the room has the space of the removed file name back.
func (r *segmentRoom) gave(name string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	_, holds := r.sizes[name]
	return !holds
}

// limit makes each write of a segment file on disk past the room fail with ErrDiskFull.
// The removal of a file gives its space back.
func (r *segmentRoom) limit(disk *Interceptor) {
	GinkgoHelper()
	disk.Add(at(".seg", OpWriteAt), func(c *Call, next func() error) error {
		if !r.take(c.Path, c.Offset+int64(len(c.Data))) {
			return ErrDiskFull
		}
		return next()
	})
	disk.Add(segmentRemove, func(c *Call, next func() error) error {
		if err := next(); err != nil {
			return err
		}
		r.give(c.Path)
		return nil
	})
}

var _ = Describe("Deletes that free less than a copy needs", func() {
	// block samples of int64 fill a block of a segment, whose file then takes copySize
	// bytes.
	const block, copySize = 1 << 13, 65_540
	var (
		disk         *Interceptor
		room         *segmentRoom
		errs         *errorLog
		db           *cesium.DB
		idx          cesium.ChannelKey
		large, small cesium.ChannelKey
	)
	BeforeEach(func(ctx SpecContext) {
		disk, errs = Intercept(xfs.NewMem()), &errorLog{}
		room = &segmentRoom{left: 1 << 30, sizes: make(map[string]int64)}
		room.limit(disk)
		db = mustOpenDBOnFS(
			ctx,
			disk,
			errs.handler(),
			// With no room to encode, only the deletes copy a file.
			cesium.WithRewriteRoom(func() telem.Size { return 0 }),
		)
		idx, large, small = GenerateChannelKey(), GenerateChannelKey(),
			GenerateChannelKey()
	})
	// write writes n samples to key from second first on.
	write := func(ctx context.Context, key cesium.ChannelKey, first, n int) {
		GinkgoHelper()
		keys := []cesium.ChannelKey{idx, key}
		stamps, values := make([]telem.TimeStamp, n), make([]int64, n)
		// No method shrinks random values, so each copy is raw.
		r := rand.New(rand.NewPCG(uint64(first), uint64(n)))
		for i := range n {
			stamps[i] = telem.TimeStamp(first+i) * telem.SecondTS
			values[i] = int64(r.Uint64())
		}
		Expect(commitOn(
			ctx, db, idx, stamps[0],
			testutil.Types(withIndex(idx, key, telem.Int64T)...),
			telem.MultiFrame(
				keys,
				[]telem.Series{telem.NewSeries(stamps), telem.NewSeries(values)},
			),
		)).To(Succeed())
	}
	// files returns the size of each segment file of key.
	files := func(key cesium.ChannelKey) map[string]int64 {
		GinkgoHelper()
		return segmentFiles(disk, key)
	}
	// file returns the name in room of the one segment file of key.
	file := func(key cesium.ChannelKey) string {
		GinkgoHelper()
		names := slices.Collect(maps.Keys(files(key)))
		Expect(names).To(HaveLen(1))
		return path.Join(channelKeyToPath(key), names[0])
	}
	// remove deletes the samples of keys from second first up to second end.
	remove := func(ctx context.Context, first, end int, keys ...cesium.ChannelKey) {
		GinkgoHelper()
		tr := (telem.TimeStamp(first) * telem.SecondTS).
			Range(telem.TimeStamp(end) * telem.SecondTS)
		Expect(db.DeleteTimeRange(ctx, keys, nil, tr)).To(Succeed())
	}
	noRoom := MatchError(ErrDiskFull)

	It("Should copy the smallest file first, and the next one once the disk has the "+
		"space of the first", func(ctx SpecContext) {
		write(ctx, large, 1, 4*block)
		write(ctx, small, 8*block, 3*block)
		// Only the copy of small fits. The copy of large then finds no space, as the
		// old file of small stays until the release.
		room.set(copySize+10_000, func() {})
		held := disk.Hold(removeOf(file(small)))
		// The range holds the last block of large and the first 2 blocks of small.
		remove(ctx, 3*block+1, 10*block, large, small)
		// The pass hands its error over at its end.
		Eventually(errs.sent).ShouldNot(BeEmpty())
		Eventually(held.Held).Should(BeClosed())
		held.Release()
		Eventually(func() map[string]int64 { return files(small) }).
			Should(ConsistOf(int64(copySize)))
		Eventually(func() map[string]int64 { return files(large) }).
			Should(ConsistOf(int64(3 * copySize)))
		Expect(errs.sent()).To(HaveEach(noRoom))
	})

	It("Should copy a file again when the space comes after its copy found none, but "+
		"before the pass ends", func(ctx SpecContext) {
		write(ctx, large, 1, 4*block)
		write(ctx, small, 8*block, 3*block)
		// The copy of large fits once the room has the space of small back. The removal
		// of that file starts before the copy, which it would wait for otherwise.
		old := file(small)
		held := disk.Hold(removeOf(old))
		room.set(10_000, func() {
			defer GinkgoRecover()
			held.Release()
			Eventually(func() bool { return room.gave(old) }).Should(BeTrue())
		})
		remove(ctx, 8*block, 11*block, small)
		Eventually(held.Held).Should(BeClosed())
		remove(ctx, 3*block+1, 4*block+1, large)
		Eventually(func() map[string]int64 { return files(large) }).
			Should(ConsistOf(int64(3 * copySize)))
		Expect(errs.sent()).To(HaveExactElements(noRoom))
	})
})
