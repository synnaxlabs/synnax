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
	"math"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// totalSize returns the sum of the sizes of the files under dir of fs.
func totalSize(fs xfs.FS, dir string) int64 {
	GinkgoHelper()
	var n int64
	for _, info := range MustSucceed(fs.List(dir)) {
		if info.IsDir() {
			n += totalSize(fs, dir+"/"+info.Name())
			continue
		}
		n += info.Size()
	}
	return n
}

var _ = Describe("Check: a chunk read across a delete of another range and a "+
	"garbage collection", func() {
	for fsName, makeFS := range FileSystems {
		Context("FS: "+fsName, func() {
			// Only the old layout keeps versions of an index for a read. The pointer
			// log
			// reads a view of the log, and its files do not shrink at a collection.
			It("Should give each sample of a domain that no delete touched, with no "+
				"error, when a delete of an earlier range and a garbage collection run "+
				"during a chunk read of the domain",
				func(ctx SpecContext) {
					fs := makeFS()
					// The cap puts each domain in its own file, so that a collection
					// can remove the file of the deleted domain.
					db := mustOpenDBOnFS(
						ctx,
						fs,
						cesium.WithGCConfig(cesium.GCConfig{
							MaxGoroutine: 10,
							TryInterval:  10 * telem.Millisecond.Duration(),
							Threshold:    math.SmallestNonzeroFloat32,
						}),
						cesium.WithFileSizeCap(40*telem.Byte),
					)
					idx, a := GenerateChannelKey(), GenerateChannelKey()
					keys := []cesium.ChannelKey{idx, a}
					createWithIndex(ctx, db, idx, a, telem.Int64T)
					// write writes the seconds from first to last as one domain, each
					// with its second as its value.
					write := func(first, last int64) {
						GinkgoHelper()
						var (
							stamps []telem.TimeStamp
							values []int64
						)
						for s := first; s <= last; s++ {
							stamps = append(stamps, telem.TimeStamp(s)*telem.SecondTS)
							values = append(values, s)
						}
						w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
							Channels: keys,
							Clock:    idx,
							Start:    stamps[0],
						}))
						MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
							telem.NewSeries(stamps),
							telem.NewSeries(values),
						}), nil))
						MustSucceed2(w.Commit(ctx, nil))
						Expect(w.Close()).To(Succeed())
					}
					write(1, 5)
					write(10, 19)
					iter := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
						Bounds:        (10 * telem.SecondTS).Range(20 * telem.SecondTS),
						Channels:      []cesium.ChannelKey{a},
						AutoChunkSize: 4,
					}))
					DeferCleanup(func() { Expect(iter.Close()).To(Succeed()) })
					read := func() []int64 {
						series := iter.Value().Get(a)
						out := make([]int64, 0, series.Len())
						for _, s := range series.Series {
							out = append(out, s.Unmarshal[int64]()...)
						}
						return out
					}
					Expect(iter.SeekFirst()).To(BeTrue())
					Expect(iter.Next(cesium.AutoSpan)).To(BeTrue())
					Expect(read()).To(Equal([]int64{10, 11, 12, 13}))
					Expect(db.DeleteTimeRange(
						ctx,
						keys,
						(1 * telem.SecondTS).Range(6*telem.SecondTS),
					)).To(Succeed())
					// A garbage collection of the index removes the stamps of the
					// delete
					// from its files.
					dir := channelKeyToPath(idx)
					deleted := totalSize(fs, dir)
					Eventually(func() int64 { return totalSize(fs, dir) }).
						WithTimeout(10 * time.Second).
						Should(BeNumerically("<", deleted))
					// The bound makes a read that does not end fail instead of hang.
					var after []int64
					for n := 0; n < 20 && iter.Next(cesium.AutoSpan); n++ {
						after = append(after, read()...)
					}
					Expect(iter.Error()).To(Succeed())
					Expect(after).To(Equal([]int64{14, 15, 16, 17, 18, 19}))
				},
			)
		})
	}
})
