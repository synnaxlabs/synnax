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
	"path"
	"strings"
	"sync/atomic"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/cesium/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// segReadFS counts the reads of the segment files in the directory counted, a path from
// the root. dir is the path of the FS from the root.
type segReadFS struct {
	xfs.FS
	dir, counted string
	reads        *atomic.Int64
}

func (f segReadFS) Open(name string, flag int) (xfs.File, error) {
	file, err := f.FS.Open(name, flag)
	if err != nil || !strings.HasSuffix(name, ".seg") ||
		path.Dir(path.Join(f.dir, name)) != f.counted {
		return file, err
	}
	return segReadFile{File: file, reads: f.reads}, nil
}

func (f segReadFS) Sub(name string) (xfs.FS, error) {
	sub, err := f.FS.Sub(name)
	if err != nil {
		return nil, err
	}
	f.FS, f.dir = sub, path.Join(f.dir, name)
	return f, nil
}

type segReadFile struct {
	xfs.File
	reads *atomic.Int64
}

func (f segReadFile) ReadAt(p []byte, off int64) (int, error) {
	f.reads.Add(1)
	return f.File.ReadAt(p, off)
}

// scanCase is a database on the pointer log with read checks, whose data channel holds
// domains of 100 samples of 800 bytes, one millisecond apart. A segment block of 64 KiB
// holds samples [8192k, 8192(k+1)) of a segment that starts at sample 0.
type scanCase struct {
	db        *cesium.DB
	idx, data cesium.ChannelKey
	reads     *atomic.Int64
}

func newScanCase(ctx context.Context) *scanCase {
	GinkgoHelper()
	c := &scanCase{
		idx:   GenerateChannelKey(),
		data:  GenerateChannelKey(),
		reads: &atomic.Int64{},
	}
	fs := segReadFS{
		FS:      xfs.NewMem(),
		counted: channelKeyToPath(c.data),
		reads:   c.reads,
	}
	c.db = mustOpenDBOnFS(ctx, fs, cesium.WithPointerLog(), cesium.WithReadsChecked())
	return c
}

// stamp returns the timestamp of sample i.
func (c *scanCase) stamp(i int) telem.TimeStamp {
	return telem.SecondTS + telem.TimeStamp(i)*telem.MillisecondTS
}

// session writes the domains [from, to) in one writer, each with its own pointer.
func (c *scanCase) session(ctx context.Context, from, to int) {
	GinkgoHelper()
	const per = 100
	keys := []cesium.ChannelKey{c.idx, c.data}
	w := MustSucceed(c.db.OpenWriter(ctx, cesium.WriterConfig{
		Channels: keys,
		Clock:    c.idx,
		Start:    c.stamp(from * per),
		Types: testutil.Types(
			testutil.Channel{Key: c.idx, IsIndex: true, DataType: telem.TimestampT},
			testutil.Channel{Key: c.data, Index: c.idx, DataType: telem.Int64T},
		),
	}))
	for d := from; d < to; d++ {
		stamps := make([]telem.TimeStamp, per)
		values := make([]int64, per)
		for i := range stamps {
			stamps[i] = c.stamp(d*per + i)
			values[i] = int64(d*per + i)
		}
		MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
			telem.NewSeries(stamps),
			telem.NewSeries(values),
		}), nil))
		MustSucceed(w.EndDomain(ctx, nil))
	}
	Expect(w.Close(ctx)).To(Succeed())
}

// pointReads reads sample i and returns the reads of the data segments that it made.
func (c *scanCase) pointReads(ctx context.Context, i int) int64 {
	GinkgoHelper()
	c.reads.Store(0)
	tr := telem.TimeRange{Start: c.stamp(i), End: c.stamp(i) + 1}
	fr := MustSucceed(c.db.Read(ctx, tr, c.data))
	Expect(fr.Get(c.data).Len()).To(Equal(int64(1)))
	return c.reads.Load()
}

var _ = Describe("Check: a scan adds only its first block to the cache", func() {
	It("Should add no block but its first in a scan backward over many domains",
		func(ctx SpecContext) {
			c := newScanCase(ctx)
			c.session(ctx, 0, 400)
			iter := MustSucceed(c.db.OpenIterator(cesium.IteratorConfig{
				Bounds:        telem.TimeRangeMax,
				Channels:      []cesium.ChannelKey{c.data},
				AutoChunkSize: 100,
			}))
			var n int64
			for ok := iter.SeekLast(ctx); ok && iter.Prev(ctx, cesium.AutoSpan); {
				n += iter.Value().Get(c.data).Len()
			}
			Expect(iter.Close()).To(Succeed())
			Expect(n).To(Equal(int64(40_000)))
			// The first read of the scan is in block 4. Blocks 1 and 2 were never the
			// block of a probe.
			Expect(c.pointReads(ctx, 12_288)).To(BeNumerically(">", 0), "block 1")
			Expect(c.pointReads(ctx, 18_000)).To(BeNumerically(">", 0), "block 2")
		})

	It("Should add no block but its first in a scan forward over many segments",
		func(ctx SpecContext) {
			c := newScanCase(ctx)
			// Each session writes a segment of its own, of 80,000 bytes.
			c.session(ctx, 0, 100)
			c.session(ctx, 100, 200)
			c.session(ctx, 200, 300)
			fr := MustSucceed(c.db.Read(ctx, telem.TimeRangeMax, c.data))
			Expect(fr.Get(c.data).Len()).To(Equal(int64(30_000)))
			// Samples 10,000 and 20,000 are each the first of a later segment.
			Expect(c.pointReads(ctx, 10_000)).To(BeNumerically(">", 0), "segment 2")
			Expect(c.pointReads(ctx, 20_000)).To(BeNumerically(">", 0), "segment 3")
		})
})

var _ = Describe("Check: a seek fills the cache only from no range, or to a range "+
	"more than one away", func() {
	// read seeks iter to sample i of c and reads that sample.
	read := func(ctx context.Context, c *scanCase, iter *cesium.Iterator, i int) {
		GinkgoHelper()
		Expect(iter.SeekGE(ctx, c.stamp(i))).To(BeTrue())
		Expect(iter.Next(ctx, telem.Millisecond)).To(BeTrue())
		Expect(iter.Value().Get(c.data).Len()).To(Equal(int64(1)))
	}
	// open writes the 300 domains of c in one segment, and opens an iterator on its
	// data channel.
	open := func(ctx context.Context) (*scanCase, *cesium.Iterator) {
		GinkgoHelper()
		c := newScanCase(ctx)
		c.session(ctx, 0, 300)
		return c, MustSucceed(c.db.OpenIterator(cesium.IteratorConfig{
			Bounds:   telem.TimeRangeMax,
			Channels: []cesium.ChannelKey{c.data},
		}))
	}

	It("Should fill the block of the first read after a seek from no range",
		func(ctx SpecContext) {
			c, iter := open(ctx)
			read(ctx, c, iter, 12_300)
			Expect(iter.Close()).To(Succeed())
			Expect(c.pointReads(ctx, 12_400)).To(BeZero(), "block 1")
			Expect(c.pointReads(ctx, 20_000)).To(BeNumerically(">", 0), "block 2")
		})

	It("Should fill the block of the first read after a seek more than one range away",
		func(ctx SpecContext) {
			c, iter := open(ctx)
			read(ctx, c, iter, 1_000)
			read(ctx, c, iter, 20_000)
			Expect(iter.Close()).To(Succeed())
			Expect(c.pointReads(ctx, 20_050)).To(BeZero(), "block 2")
		})

	It("Should fill the block of the first read after a seek two ranges away",
		func(ctx SpecContext) {
			c, iter := open(ctx)
			// Domain 80 starts in block 0, and domain 82 starts in block 1.
			read(ctx, c, iter, 8_000)
			read(ctx, c, iter, 8_200)
			Expect(iter.Close()).To(Succeed())
			Expect(c.pointReads(ctx, 8_250)).To(BeZero(), "block 1")
		})

	It("Should fill no block for a read after a seek to the range before",
		func(ctx SpecContext) {
			c, iter := open(ctx)
			// Domain 82 starts in block 1, and domain 81 starts in block 0.
			read(ctx, c, iter, 8_200)
			read(ctx, c, iter, 8_100)
			Expect(iter.Close()).To(Succeed())
			Expect(c.pointReads(ctx, 8_250)).To(BeZero(), "block 1")
			Expect(c.pointReads(ctx, 8_150)).To(BeNumerically(">", 0), "block 0")
		})

	It("Should fill no block for a read after a seek to the next range",
		func(ctx SpecContext) {
			c, iter := open(ctx)
			// Domain 81 starts in block 0, and domain 82 starts in block 1.
			read(ctx, c, iter, 8_100)
			read(ctx, c, iter, 8_200)
			Expect(iter.Close()).To(Succeed())
			Expect(c.pointReads(ctx, 8_150)).To(BeZero(), "block 0")
			Expect(c.pointReads(ctx, 8_250)).To(BeNumerically(">", 0), "block 1")
		})
})
