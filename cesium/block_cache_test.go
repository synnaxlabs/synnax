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
	"strconv"
	"strings"
	"sync/atomic"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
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

// openCounted opens a database on the pointer log with read checks, with idx as an
// index channel and data as a data channel of it. It counts in reads the reads of the
// segment files of counted.
func openCounted(
	ctx context.Context,
	idx, data, counted cesium.ChannelKey,
	reads *atomic.Int64,
) *cesium.DB {
	GinkgoHelper()
	dir := strconv.FormatUint(uint64(counted), 10)
	fs := countFS{FS: xfs.NewMem(), counted: dir, reads: reads}
	db := MustOpenContext(cesium.Open(
		ctx,
		"",
		cesium.WithFS(fs),
		cesium.WithPointerLog(),
		cesium.WithLogFileSize(minLogFileSize),
		cesium.WithReadsChecked(),
		cesium.WithLogFileSize(minLogFileSize),
	))
	StartRun(db.Run)
	createWithIndex(ctx, db, idx, data, telem.Int64T)
	return db
}

// writeDomains writes domains of per samples each to idx and data, with stamps 1ms
// apart from 1s, and returns the stamps.
func writeDomains(
	ctx context.Context,
	db *cesium.DB,
	idx, data cesium.ChannelKey,
	domains, per int,
) []telem.TimeStamp {
	GinkgoHelper()
	stamps := make([]telem.TimeStamp, domains*per)
	values := make([]int64, domains*per)
	for i := range stamps {
		stamps[i] = telem.SecondTS + telem.TimeStamp(i)*telem.MillisecondTS
		values[i] = int64(i)
	}
	keys := []cesium.ChannelKey{idx, data}
	w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
		Channels: keys,
		Clock:    idx,
		Start:    stamps[0],
	}))
	for d := range domains {
		lo, hi := d*per, (d+1)*per
		MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
			telem.NewSeries(stamps[lo:hi]),
			telem.NewSeries(values[lo:hi]),
		}), nil))
		MustSucceed(w.EndDomain(ctx, nil))
	}
	Expect(w.Close(ctx)).To(Succeed())
	return stamps
}

// pointRead reads the sample of data at stamp, and returns the reads of the counted
// segment files that it made.
func pointRead(
	ctx context.Context,
	db *cesium.DB,
	data cesium.ChannelKey,
	reads *atomic.Int64,
	stamp telem.TimeStamp,
) int64 {
	GinkgoHelper()
	reads.Store(0)
	fr := MustSucceed(db.Read(ctx, stamp.Range(stamp+1), data))
	Expect(fr.Get(data).Len()).To(Equal(int64(1)))
	return reads.Load()
}

var _ = Describe("Block cache", func() {
	It("Should look up the stamps of a second read in the blocks that the first "+
		"checked", func(ctx SpecContext) {
		idx, data := GenerateChannelKey(), GenerateChannelKey()
		reads := &atomic.Int64{}
		db := openCounted(ctx, idx, data, idx, reads)
		// Twelve full blocks of stamps leave no unfinished last block, which a reader
		// always reads from the file.
		const count = 12 * 8_192
		stamps := make([]telem.TimeStamp, count)
		values := make([]int64, count)
		for i := range count {
			stamps[i] = telem.SecondTS + telem.TimeStamp(i)*telem.MillisecondTS
			values[i] = int64(i)
		}
		keys := []cesium.ChannelKey{idx, data}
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
		Expect(w.Close(ctx)).To(Succeed())
		tr := telem.TimeRange{Start: stamps[40_000], End: stamps[60_000]}
		read := func() {
			GinkgoHelper()
			fr := MustSucceed(db.Read(ctx, tr, data))
			Expect(fr.Get(data).Len()).To(Equal(int64(20_000)))
		}
		read()
		Expect(reads.Load()).To(BeNumerically(">", 0))
		reads.Store(0)
		read()
		Expect(reads.Load()).To(BeZero())
	})

	It("Should keep the block of a point read, and add one block per scan, its first, "+
		"for a scan over many pointers", func(ctx SpecContext) {
		idx, data := GenerateChannelKey(), GenerateChannelKey()
		reads := &atomic.Int64{}
		db := openCounted(ctx, idx, data, data, reads)
		// 400 domains of 100 samples give the data channel 400 pointers of 800 bytes in
		// one segment: full blocks 0 to 3 and an unfinished block 4.
		stamps := writeDomains(ctx, db, idx, data, 400, 100)
		// readSample returns the reads of the data segment that the read of sample i
		// made. Samples 0, 12_288, 18_000, and 28_672 lie in blocks 0, 1, 2, and 3.
		readSample := func(i int) int64 {
			GinkgoHelper()
			return pointRead(ctx, db, data, reads, stamps[i])
		}
		Expect(readSample(28_672)).To(BeNumerically(">", 0))
		reads.Store(0)
		tr := telem.TimeRange{Start: stamps[0], End: stamps[20_000]}
		fr := MustSucceed(db.Read(ctx, tr, data))
		Expect(fr.Get(data).Len()).To(Equal(int64(20_000)))
		Expect(reads.Load()).To(Equal(int64(3)), "one read for each of blocks 0 to 2")
		Expect(readSample(28_672)).To(BeZero(), "the block of the point read stays")
		Expect(readSample(0)).To(BeZero(), "the first read of the scan is a probe")
		Expect(readSample(12_288)).To(BeNumerically(">", 0), "the scan did not add it")
		Expect(readSample(18_000)).To(BeNumerically(">", 0), "the scan did not add it")
	})

	It("Should add no block from the first read after a step", func(ctx SpecContext) {
		idx, data := GenerateChannelKey(), GenerateChannelKey()
		reads := &atomic.Int64{}
		db := openCounted(ctx, idx, data, data, reads)
		// Domains 0 and 1 lie in full block 0. The seek lands on domain 0, which ends
		// before the read starts, so the read steps to domain 1 first.
		stamps := writeDomains(ctx, db, idx, data, 400, 100)
		it := MustOpen(db.OpenIterator(cesium.IteratorConfig{
			Bounds:   telem.TimeRangeMax,
			Channels: []cesium.ChannelKey{data},
		}))
		Expect(it.SeekLE(ctx, stamps[99]+500*telem.MicrosecondTS)).To(BeTrue())
		Expect(it.Next(ctx, 50*telem.Millisecond)).To(BeTrue())
		Expect(it.Value().Get(data).Len()).To(Equal(int64(50)))
		Expect(pointRead(ctx, db, data, reads, stamps[120])).To(BeNumerically(">", 0))
	})

	It("Should add no block from a later read of the range that a seek found",
		func(ctx SpecContext) {
			idx, data := GenerateChannelKey(), GenerateChannelKey()
			reads := &atomic.Int64{}
			db := openCounted(ctx, idx, data, data, reads)
			// One domain of twelve full blocks, which each Prev reads one block of.
			const per = 8_192
			stamps := writeDomains(ctx, db, idx, data, 1, 12*per)
			it := MustOpen(db.OpenIterator(cesium.IteratorConfig{
				Bounds:        telem.TimeRangeMax,
				Channels:      []cesium.ChannelKey{data},
				AutoChunkSize: per,
			}))
			Expect(it.SeekLast(ctx)).To(BeTrue())
			Expect(it.Prev(ctx, cesium.AutoSpan)).To(BeTrue())
			Expect(it.Prev(ctx, cesium.AutoSpan)).To(BeTrue())
			Expect(it.Value().Get(data).Len()).To(Equal(int64(per)))
			Expect(pointRead(ctx, db, data, reads, stamps[10*per])).
				To(BeNumerically(">", 0))
		})

	It("Should add no block from a backward read that steps back from where a seek "+
		"landed", func(ctx SpecContext) {
		idx, data := GenerateChannelKey(), GenerateChannelKey()
		reads := &atomic.Int64{}
		db := openCounted(ctx, idx, data, data, reads)
		stamps := writeDomains(ctx, db, idx, data, 400, 100)
		it := MustOpen(db.OpenIterator(cesium.IteratorConfig{
			Bounds:        telem.TimeRangeMax,
			Channels:      []cesium.ChannelKey{data},
			AutoChunkSize: 100,
		}))
		// The seek finds domain 200, which starts at the stamp, so the read steps back
		// to domain 199 before it reads.
		Expect(it.SeekGE(ctx, stamps[200*100])).To(BeTrue())
		Expect(it.Prev(ctx, cesium.AutoSpan)).To(BeTrue())
		Expect(it.Value().Get(data).TimeRange().Start).To(Equal(stamps[199*100]))
		Expect(pointRead(ctx, db, data, reads, stamps[199*100+50])).
			To(BeNumerically(">", 0))
	})

	Describe("A seek", func() {
		var (
			db     *cesium.DB
			data   cesium.ChannelKey
			reads  *atomic.Int64
			stamps []telem.TimeStamp
			it     *cesium.Iterator
		)
		BeforeEach(func() {
			DeferCleanup(func() { db, reads, it = nil, nil, nil })
		})
		BeforeEach(func() { DeferCleanup(func() { db, it = nil, nil }) })
		// open writes domains of per samples, and opens an iterator over them.
		open := func(ctx SpecContext, domains, per int) {
			GinkgoHelper()
			var idx cesium.ChannelKey
			idx, data = GenerateChannelKey(), GenerateChannelKey()
			reads = &atomic.Int64{}
			db = openCounted(ctx, idx, data, data, reads)
			stamps = writeDomains(ctx, db, idx, data, domains, per)
			it = MustOpen(db.OpenIterator(cesium.IteratorConfig{
				Bounds:   telem.TimeRangeMax,
				Channels: []cesium.ChannelKey{data},
			}))
		}
		// next reads span from the view of it, and expects n samples.
		next := func(ctx context.Context, span telem.TimeSpan, n int64) {
			GinkgoHelper()
			Expect(it.Next(ctx, span)).To(BeTrue())
			Expect(it.Value().Get(data).Len()).To(Equal(n))
		}

		It("Should add no block from the second step of a backward scan with a span",
			func(ctx SpecContext) {
				// One domain of twelve full blocks, which each Prev reads one block of.
				const per = 8_192
				open(ctx, 1, 12*per)
				Expect(it.SeekLast(ctx)).To(BeTrue())
				Expect(it.Prev(ctx, per*telem.Millisecond)).To(BeTrue())
				Expect(it.Prev(ctx, per*telem.Millisecond)).To(BeTrue())
				Expect(it.Value().Get(data).Len()).To(Equal(int64(per)))
				Expect(pointRead(ctx, db, data, reads, stamps[10*per])).
					To(BeNumerically(">", 0))
			})

		It("Should add the block of the first read after a seek to a range two or "+
			"more positions away", func(ctx SpecContext) {
			// 400 domains of 100 samples in full blocks 0 to 3. Domain 286 lies in
			// block 3.
			open(ctx, 400, 100)
			Expect(it.SeekGE(ctx, stamps[0])).To(BeTrue())
			next(ctx, 50*telem.Millisecond, 50)
			Expect(it.SeekGE(ctx, stamps[28_600])).To(BeTrue())
			next(ctx, 50*telem.Millisecond, 50)
			Expect(pointRead(ctx, db, data, reads, stamps[28_672])).To(BeZero())
		})

		It("Should add the block of the first read after a seek from no range",
			func(ctx SpecContext) {
				open(ctx, 400, 100)
				Expect(it.SeekLE(ctx, stamps[0]-1)).To(BeFalse())
				Expect(it.SeekGE(ctx, stamps[0])).To(BeTrue())
				next(ctx, 50*telem.Millisecond, 50)
				Expect(pointRead(ctx, db, data, reads, stamps[60])).To(BeZero())
			})

		It("Should add no block from a read after a seek to the range of the cursor",
			func(ctx SpecContext) {
				// One domain of twelve full blocks.
				const per = 8_192
				open(ctx, 1, 12*per)
				Expect(it.SeekGE(ctx, stamps[0])).To(BeTrue())
				next(ctx, per*telem.Millisecond, per)
				Expect(it.SeekGE(ctx, stamps[5*per])).To(BeTrue())
				next(ctx, per*telem.Millisecond, per)
				Expect(pointRead(ctx, db, data, reads, stamps[5*per])).
					To(BeNumerically(">", 0))
			})
	})
})
