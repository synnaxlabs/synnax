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

// countFS counts the reads of the segment files in the directory counted. dir is the
// path of the FS from the root.
type countFS struct {
	xfs.FS
	dir, counted string
	reads        *atomic.Int64
}

func (f countFS) Open(name string, flag int) (xfs.File, error) {
	file, err := f.FS.Open(name, flag)
	if err != nil || !strings.HasSuffix(name, ".seg") ||
		path.Dir(path.Join(f.dir, name)) != f.counted {
		return file, err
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
	db := MustOpen(cesium.Open(
		ctx,
		"",
		cesium.WithFS(fs),
		cesium.WithPointerLog(),
		cesium.WithReadsChecked(),
	))
	StartRun(db.Run)
	Expect(db.CreateChannel(
		ctx,
		cesium.Channel{Key: idx, IsIndex: true, DataType: telem.TimestampT},
		cesium.Channel{Key: data, Index: idx, DataType: telem.Int64T},
	)).To(Succeed())
	return db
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
		Expect(w.Close()).To(Succeed())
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
		const domains, per = 400, 100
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
		Expect(w.Close()).To(Succeed())
		// pointRead reads sample i and returns the reads of the data segment that it
		// made. Samples 0, 12_288, 18_000, and 28_672 lie in blocks 0, 1, 2, and 3.
		pointRead := func(i int) int64 {
			GinkgoHelper()
			reads.Store(0)
			tr := telem.TimeRange{Start: stamps[i], End: stamps[i] + 1}
			fr := MustSucceed(db.Read(ctx, tr, data))
			Expect(fr.Get(data).Len()).To(Equal(int64(1)))
			return reads.Load()
		}
		Expect(pointRead(28_672)).To(BeNumerically(">", 0))
		reads.Store(0)
		tr := telem.TimeRange{Start: stamps[0], End: stamps[20_000]}
		fr := MustSucceed(db.Read(ctx, tr, data))
		Expect(fr.Get(data).Len()).To(Equal(int64(20_000)))
		Expect(reads.Load()).To(Equal(int64(3)), "one read for each of blocks 0 to 2")
		Expect(pointRead(28_672)).To(BeZero(), "the block of the point read stays")
		Expect(pointRead(0)).To(BeZero(), "the first read of the scan is a probe")
		Expect(pointRead(12_288)).To(BeNumerically(">", 0), "the scan did not add it")
		Expect(pointRead(18_000)).To(BeNumerically(">", 0), "the scan did not add it")
	})
})
