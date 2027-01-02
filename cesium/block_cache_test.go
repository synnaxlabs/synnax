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
	"strings"
	"sync/atomic"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/segment"
	"github.com/synnaxlabs/cesium/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// countFS counts the reads of the segment files in the directory counted, and with
// creates set, how many it creates. dir is the path of the FS from the root.
type countFS struct {
	xfs.FS
	dir, counted string
	reads        *atomic.Int64
	creates      *atomic.Int64
}

func (f countFS) Open(name string, flag int) (xfs.File, error) {
	file, err := f.FS.Open(name, flag)
	if err != nil || !strings.HasSuffix(name, ".seg") ||
		path.Dir(path.Join(f.dir, name)) != f.counted {
		return file, err
	}
	if f.creates != nil && flag&os.O_CREATE != 0 {
		f.creates.Add(1)
	}
	return countFile{File: file, reads: f.reads}, nil
}

func (f countFS) Sub(name string) (xfs.FS, error) {
	sub, err := f.FS.Sub(name)
	if err != nil {
		return nil, err
	}
	f.FS, f.dir = sub, path.Join(f.dir, name)
	return f, nil
}

type countFile struct {
	xfs.File
	reads *atomic.Int64
}

func (f countFile) ReadAt(p []byte, off int64) (int, error) {
	f.reads.Add(1)
	return f.File.ReadAt(p, off)
}

// cacheIdx and cacheData are the clock and the data channel of a cacheCase.
const cacheIdx, cacheData cesium.ChannelKey = 1, 2

// samplesPerBlock is the number of samples of eight bytes in a block of a segment.
const samplesPerBlock = segment.BlockSize / 8

// cacheCase is a database with read checks, whose samples are one millisecond apart
// from 1s. It counts the reads of the segment files of one channel.
type cacheCase struct {
	db    *cesium.DB
	fs    xfs.FS
	reads *atomic.Int64
}

func newCacheCase(
	ctx context.Context,
	counted cesium.ChannelKey,
	opts ...cesium.Option,
) cacheCase {
	GinkgoHelper()
	reads := &atomic.Int64{}
	fs := countFS{FS: xfs.NewMem(), counted: channelKeyToPath(counted), reads: reads}
	opts = append(opts, cesium.WithReadsChecked())
	return cacheCase{db: mustOpenDBOnFS(ctx, fs, opts...), fs: fs, reads: reads}
}

func (c cacheCase) stamp(sample int) telem.TimeStamp {
	return telem.SecondTS + telem.TimeStamp(sample)*telem.MillisecondTS
}

// write writes the domains [from, to) of per samples each with one writer, which gives
// each domain a pointer. They share one segment while it has room.
func (c cacheCase) write(ctx context.Context, from, to, per int) {
	GinkgoHelper()
	keys := []cesium.ChannelKey{cacheIdx, cacheData}
	w := MustSucceed(c.db.OpenWriter(ctx, cesium.WriterConfig{
		Channels: keys,
		Clock:    cacheIdx,
		Types:    testutil.Types(withIndex(cacheIdx, cacheData, telem.Int64T)...),
		Start:    c.stamp(from * per),
	}))
	for d := from; d < to; d++ {
		stamps, values := make([]telem.TimeStamp, per), make([]int64, per)
		for i := range stamps {
			stamps[i], values[i] = c.stamp(d*per+i), int64(d*per+i)
		}
		MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
			telem.NewSeries(stamps),
			telem.NewSeries(values),
		}), nil))
		MustSucceed(w.EndDomain(ctx, nil))
	}
	Expect(w.Close(ctx)).To(Succeed())
}

// readsOf returns the counted reads that a read of the samples [from, to) made.
func (c cacheCase) readsOf(ctx context.Context, from, to int) int64 {
	GinkgoHelper()
	c.reads.Store(0)
	fr := MustSucceed(c.db.Read(ctx, c.stamp(from).Range(c.stamp(to)), cacheData))
	Expect(fr.Get(cacheData).Len()).To(Equal(int64(to - from)))
	return c.reads.Load()
}

// expectCached checks that the cache holds the blocks of the samples in, and not those
// of the samples out. Each read adds the block of its sample, so no two samples of a
// call may share a block.
func (c cacheCase) expectCached(ctx context.Context, in, out []int) {
	GinkgoHelper()
	for _, i := range in {
		Expect(c.readsOf(ctx, i, i+1)).To(BeZero(), "sample %d", i)
	}
	for _, i := range out {
		Expect(c.readsOf(ctx, i, i+1)).To(BeNumerically(">", 0), "sample %d", i)
	}
}

func (c cacheCase) iterate(chunkSize int64) *cesium.Iterator {
	GinkgoHelper()
	return MustOpen(c.db.OpenIterator(cesium.IteratorConfig{
		Bounds:        telem.TimeRangeMax,
		Channels:      []cesium.ChannelKey{cacheData},
		AutoChunkSize: chunkSize,
	}))
}

var _ = Describe("Block cache", func() {
	It("Should look up the stamps of a second read in the blocks that the first "+
		"checked", func(ctx SpecContext) {
		c := newCacheCase(ctx, cacheIdx)
		// Full blocks of stamps leave no unfinished last block, which a reader always
		// reads from the file.
		c.write(ctx, 0, 1, 12*samplesPerBlock)
		Expect(c.readsOf(ctx, 40_000, 60_000)).To(BeNumerically(">", 0))
		Expect(c.readsOf(ctx, 40_000, 60_000)).To(BeZero())
	})

	It("Should keep the block of a point read, and add one block per scan, its first, "+
		"for a scan over many pointers", func(ctx SpecContext) {
		c := newCacheCase(ctx, cacheData)
		// Full blocks 0 to 3 and an unfinished block 4.
		c.write(ctx, 0, 400, 100)
		// This point read adds block 3.
		c.expectCached(ctx, nil, []int{28_672})
		Expect(c.readsOf(ctx, 0, 20_000)).
			To(Equal(int64(3)), "one read for each of blocks 0 to 2")
		c.expectCached(ctx, []int{28_672, 0}, []int{12_288, 18_000})
	})

	It("Should add no block but its first in a scan forward over many segments",
		func(ctx SpecContext) {
			// Each write fills one segment.
			c := newCacheCase(ctx, cacheData, cesium.WithFileSizeCap(80_000*telem.Byte))
			c.write(ctx, 0, 100, 100)
			c.write(ctx, 100, 200, 100)
			c.write(ctx, 200, 300, 100)
			Expect(segments(c.fs, cacheData)).To(HaveLen(3))
			c.readsOf(ctx, 0, 30_000)
			// Samples 10,000 and 20,000 are each the first of a later segment.
			c.expectCached(ctx, []int{0}, []int{10_000, 20_000})
		})

	It("Should add no block but its first in a scan backward over many domains",
		func(ctx SpecContext) {
			c := newCacheCase(ctx, cacheData)
			c.write(ctx, 0, 400, 100)
			it := c.iterate(100)
			var n int64
			for ok := it.SeekLast(ctx); ok && it.Prev(ctx, cesium.AutoSpan); {
				n += it.Value().Get(cacheData).Len()
			}
			Expect(n).To(Equal(int64(40_000)))
			// The first read of the scan is in block 4. It is unfinished, so the cache
			// never holds it.
			c.expectCached(ctx, nil, []int{12_288, 18_000})
		})

	DescribeTable("Should add no block from a read that starts away from where the "+
		"seek landed",
		// move seeks and reads. Its last read gives the n samples from first, which lie
		// in one block.
		func(
			ctx SpecContext,
			domains, per int,
			chunkSize int64,
			move func(context.Context, cacheCase, *cesium.Iterator) bool,
			first, n int,
		) {
			c := newCacheCase(ctx, cacheData)
			c.write(ctx, 0, domains, per)
			it := c.iterate(chunkSize)
			Expect(move(ctx, c, it)).To(BeTrue())
			values := int64s(it.Value(), cacheData)
			Expect(values).To(HaveLen(n))
			Expect(values[0]).To(Equal(int64(first)))
			c.expectCached(ctx, nil, []int{first + n/2})
		},
		// The seek lands on domain 0, which ends before the read starts.
		Entry("after a step to the next domain", 400, 100, int64(0),
			func(ctx context.Context, c cacheCase, it *cesium.Iterator) bool {
				return it.SeekLE(ctx, c.stamp(99)+500*telem.MicrosecondTS) &&
					it.Next(ctx, 50*telem.Millisecond)
			}, 100, 50),
		// The seek finds domain 200, which starts at the stamp.
		Entry("after a step to the domain before", 400, 100, int64(100),
			func(ctx context.Context, c cacheCase, it *cesium.Iterator) bool {
				return it.SeekGE(ctx, c.stamp(20_000)) && it.Prev(ctx, cesium.AutoSpan)
			}, 19_900, 100),
		Entry("at the second automatic span back in one domain",
			1, 12*samplesPerBlock, int64(samplesPerBlock),
			func(ctx context.Context, _ cacheCase, it *cesium.Iterator) bool {
				return it.SeekLast(ctx) && it.Prev(ctx, cesium.AutoSpan) &&
					it.Prev(ctx, cesium.AutoSpan)
			}, 10*samplesPerBlock, samplesPerBlock),
		Entry("at the second fixed span back in one domain",
			1, 12*samplesPerBlock, int64(0),
			func(ctx context.Context, _ cacheCase, it *cesium.Iterator) bool {
				const span = samplesPerBlock * telem.Millisecond
				return it.SeekLast(ctx) && it.Prev(ctx, span) && it.Prev(ctx, span)
			}, 10*samplesPerBlock, samplesPerBlock),
	)

	DescribeTable("Should add the block of the first read after a seek only from no "+
		"range, or to a range more than one away",
		// The iterator seeks to each of samples and reads it. A seek to a sample before
		// the first fails.
		func(ctx SpecContext, domains, per int, samples, in, out []int) {
			c := newCacheCase(ctx, cacheData)
			c.write(ctx, 0, domains, per)
			it := c.iterate(0)
			for _, i := range samples {
				if i < 0 {
					Expect(it.SeekLE(ctx, c.stamp(i))).To(BeFalse())
					continue
				}
				Expect(it.SeekGE(ctx, c.stamp(i))).To(BeTrue())
				Expect(it.Next(ctx, telem.Millisecond)).To(BeTrue())
				Expect(it.Value().Get(cacheData).Len()).To(Equal(int64(1)))
			}
			c.expectCached(ctx, in, out)
		},
		Entry("from no range", 300, 100, []int{12_300}, []int{12_400}, []int{20_000}),
		Entry("from no range after a failed seek",
			300, 100, []int{-1, 0}, []int{60}, []int{20_000}),
		Entry("to the range of the cursor", 1, 12*samplesPerBlock,
			[]int{0, 5 * samplesPerBlock}, []int{60}, []int{5 * samplesPerBlock}),
		// Domain 81 starts in block 0, and domain 82 starts in block 1.
		Entry("to the range before",
			300, 100, []int{8_200, 8_100}, []int{8_250}, []int{8_150}),
		Entry("to the next range",
			300, 100, []int{8_100, 8_200}, []int{8_150}, []int{8_250}),
		Entry("two ranges away", 300, 100, []int{8_000, 8_200}, []int{8_250}, nil),
		Entry("many ranges away", 300, 100, []int{1_000, 20_000}, []int{20_050}, nil),
	)
})
