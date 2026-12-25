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
	"path"
	"slices"
	"strings"
	"sync"
	"syscall"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/cesium/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// segmentRoom is the disk space that segment files share.
type segmentRoom struct {
	mu sync.Mutex
	// left is the bytes that the files can still take.
	left int64
	// sizes holds the size of each file.
	sizes map[string]int64
	// held is the name of the file whose removal waits for the end of released.
	held     string
	released chan struct{}
	// onRefused is called at each write that failed.
	onRefused func()
}

func (r *segmentRoom) set(left int64, held string, onRefused func()) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.left, r.held, r.onRefused = left, held, onRefused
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

// segmentRoomFS fails each write of a segment file past its room with ENOSPC. The
// removal of a file gives its space back.
type segmentRoomFS struct {
	xfs.FS
	dir  string
	room *segmentRoom
}

func (f segmentRoomFS) Sub(name string) (xfs.FS, error) {
	sub, err := f.FS.Sub(name)
	if err != nil {
		return nil, err
	}
	return segmentRoomFS{FS: sub, dir: path.Join(f.dir, name), room: f.room}, nil
}

func (f segmentRoomFS) Open(name string, flag int) (xfs.File, error) {
	file, err := f.FS.Open(name, flag)
	if err != nil || path.Ext(name) != ".seg" {
		return file, err
	}
	return segmentRoomFile{File: file, name: path.Join(f.dir, name), room: f.room}, nil
}

func (f segmentRoomFS) Remove(name string) error {
	full := path.Join(f.dir, name)
	f.room.mu.Lock()
	held := full == f.room.held
	f.room.mu.Unlock()
	if held {
		<-f.room.released
	}
	if err := f.FS.Remove(name); err != nil {
		return err
	}
	f.room.give(full)
	return nil
}

type segmentRoomFile struct {
	xfs.File
	name string
	room *segmentRoom
}

func (f segmentRoomFile) WriteAt(p []byte, off int64) (int, error) {
	if !f.room.take(f.name, off+int64(len(p))) {
		return 0, syscall.ENOSPC
	}
	return f.File.WriteAt(p, off)
}

var _ = Describe("Deletes that free less than a copy needs", func() {
	// block samples of int64 fill a block of a segment, whose file then takes copySize
	// bytes.
	const block, copySize = 1 << 13, 65_540
	var (
		mem          xfs.FS
		room         *segmentRoom
		errs         *errorLog
		db           *cesium.DB
		idx          cesium.ChannelKey
		large, small cesium.ChannelKey
	)
	BeforeEach(func(ctx SpecContext) {
		mem, errs = xfs.NewMem(), &errorLog{}
		room = &segmentRoom{
			left:     1 << 30,
			sizes:    make(map[string]int64),
			released: make(chan struct{}),
		}
		db = mustOpenDBOnFS(ctx, segmentRoomFS{FS: mem, room: room}, errs.handler())
		idx, large, small = GenerateChannelKey(), GenerateChannelKey(),
			GenerateChannelKey()
	})
	// write writes n samples to key from second first on.
	write := func(ctx context.Context, key cesium.ChannelKey, first, n int) {
		GinkgoHelper()
		keys := []cesium.ChannelKey{idx, key}
		stamps, values := make([]telem.TimeStamp, n), make([]int64, n)
		for i := range n {
			stamps[i] = telem.TimeStamp(first+i) * telem.SecondTS
			values[i] = int64(first + i)
		}
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: keys,
			Types: testutil.Types(
				testutil.Channel{Key: idx, IsIndex: true, DataType: telem.TimestampT},
				testutil.Channel{Key: key, Index: idx, DataType: telem.Int64T},
			),
			Clock: idx,
			Start: stamps[0],
		}))
		MustSucceed2(w.Write(ctx, telem.MultiFrame(
			keys,
			[]telem.Series{telem.NewSeries(stamps), telem.NewSeries(values)},
		), nil))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close(ctx)).To(Succeed())
	}
	remove := func(ctx context.Context, key cesium.ChannelKey, first, n int) {
		GinkgoHelper()
		Expect(db.DeleteTimeRange(
			ctx,
			[]cesium.ChannelKey{key},
			nil,
			(telem.TimeStamp(first) * telem.SecondTS).
				Range(telem.TimeStamp(first+n)*telem.SecondTS),
		)).To(Succeed())
	}
	// files returns the size of each segment file of key.
	files := func(key cesium.ChannelKey) map[string]int64 {
		GinkgoHelper()
		out := make(map[string]int64)
		for _, info := range MustSucceed(mem.List(channelKeyToPath(key))) {
			if strings.HasSuffix(info.Name(), ".seg") {
				out[info.Name()] = info.Size()
			}
		}
		return out
	}
	noRoom := MatchError(syscall.ENOSPC)

	DescribeTable(
		"Should copy the smallest file first, and the next one once the disk "+
			"has the space of the first",
		func(ctx SpecContext, inPass bool) {
			write(ctx, large, 1, 4*block)
			write(ctx, small, 8*block, 3*block)
			var old string
			for name := range files(small) {
				old = path.Join(channelKeyToPath(small), name)
			}
			release := sync.OnceFunc(func() { close(room.released) })
			DeferCleanup(release)
			var (
				starved = make(chan int, 1)
				starve  = sync.OnceFunc(func() { starved <- len(errs.sent()) })
				before  int
			)
			// Only the copy of small fits. The copy of large then finds no space, as
			// the
			// old file of small stays until release.
			room.set(copySize+10_000, old, func() {
				if !slices.Contains(
					slices.Collect(maps.Values(files(small))),
					copySize,
				) {
					return
				}
				starve()
				if inPass {
					release()
				}
			})
			remove(ctx, large, 1, block)
			Eventually(errs.sent).ShouldNot(BeEmpty())
			remove(ctx, small, 8*block, 2*block)
			Eventually(starved).Should(Receive(&before))
			if !inPass {
				// The pass hands its error over at its end.
				Eventually(func() int { return len(errs.sent()) }).
					Should(BeNumerically(">", before))
				release()
			}
			Eventually(func() map[string]int64 { return files(small) }).
				Should(ConsistOf(int64(copySize)))
			Eventually(func() map[string]int64 { return files(large) }).
				Should(ConsistOf(int64(3 * copySize)))
			Expect(errs.sent()).To(HaveEach(noRoom))
		},
		Entry("after the pass that found none", false),
		Entry("at the end of the pass that found none", true),
	)
})
