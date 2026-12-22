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
	"strconv"
	"sync/atomic"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/cesium/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Check: the time order of the samples of a key", func() {
	var (
		fs        xfs.FS
		failing   *atomic.Bool
		opts      []cesium.Option
		db        *cesium.DB
		stop      func()
		idx, data cesium.ChannelKey
		keys      []cesium.ChannelKey
	)
	// Ginkgo keeps these vars until the suite ends, with the files of the last DB.
	BeforeEach(func() {
		DeferCleanup(func() { fs, opts, failing, db, stop = nil, nil, nil, nil, nil })
	})
	open := func(ctx context.Context) {
		GinkgoHelper()
		d := MustSucceed(
			cesium.Open(
				ctx,
				"",
				append(
					opts,
					cesium.WithFS(fs), heldIdentity(fs),
					cesium.WithLogFileSize(minLogFileSize),
				)...,
			),
		)
		DeferCleanup(func(ctx SpecContext) { Expect(d.Close(ctx)).To(Succeed()) })
		db, stop = d, StartRun(d.Run)
	}
	// setup opens a database on a disk in memory whose segment syncs fail while failing
	// holds, and creates a key of string samples, each with its stamp in milliseconds
	// in digits as its value. Strings make reads use the offset tables of their ranges.
	setup := func(ctx context.Context, options ...cesium.Option) {
		GinkgoHelper()
		failing = &atomic.Bool{}
		fs = takeBackFS{FS: xfs.NewMem(), suffix: ".seg", failing: failing}
		opts = options
		open(ctx)
		idx, data = GenerateChannelKey(), GenerateChannelKey()
		keys = []cesium.ChannelKey{idx, data}
	}
	ms := func(v int64) telem.TimeStamp {
		return telem.TimeStamp(v) * telem.MillisecondTS
	}
	frame := func(values ...int64) cesium.Frame {
		stamps := make([]telem.TimeStamp, len(values))
		strs := make([]string, len(values))
		for i, v := range values {
			stamps[i], strs[i] = ms(v), strconv.FormatInt(v, 10)
		}
		return telem.MultiFrame(keys, []telem.Series{
			telem.NewSeries(stamps),
			telem.NewSeries(strs),
		})
	}
	writer := func(ctx context.Context, start int64) *cesium.Writer {
		GinkgoHelper()
		return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: keys,
			Start:    ms(start),
			Clock:    idx,
			Types: testutil.Types(
				testutil.Channel{Key: idx, IsIndex: true, DataType: telem.TimestampT},
				testutil.Channel{Key: data, Index: idx, DataType: telem.StringT},
			),
		}))
	}
	// values returns the value of each sample of the series of fr.
	values := func(fr cesium.Frame) []int64 {
		GinkgoHelper()
		var got []int64
		for _, s := range fr.Get(data).Series {
			for b := range s.Samples() {
				got = append(got, MustSucceed(strconv.ParseInt(string(b), 10, 64)))
			}
		}
		return got
	}
	read := func(ctx context.Context) []int64 {
		GinkgoHelper()
		return values(MustSucceed(db.Read(ctx, telem.TimeRangeMax, data)))
	}
	// chunk returns the samples of the current value of iter.
	chunk := func(iter *cesium.Iterator) []int64 {
		GinkgoHelper()
		return values(iter.Value())
	}
	// rest returns the samples of each later chunk of iter.
	rest := func(ctx context.Context, iter *cesium.Iterator) []int64 {
		GinkgoHelper()
		var got []int64
		for iter.Next(ctx, cesium.AutoSpan) {
			got = append(got, chunk(iter)...)
		}
		return got
	}
	openIterator := func(ctx context.Context, chunk int64) *cesium.Iterator {
		GinkgoHelper()
		iter := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
			Bounds:        telem.TimeRangeMax,
			Channels:      []cesium.ChannelKey{data},
			AutoChunkSize: chunk,
		}))
		Expect(iter.SeekFirst(ctx)).To(BeTrue())
		return iter
	}

	DescribeTable("Should refuse a commit of a writer past a sample of another writer "+
		"that lies after its last commit, break the writer, and keep the samples of "+
		"the key in time order",
		func(ctx SpecContext, conflict string, options ...cesium.Option) {
			setup(ctx, options...)
			w0 := writer(ctx, 13_500)
			MustSucceed2(w0.Write(ctx, frame(13_500), nil))
			MustSucceed2(w0.Commit(ctx, nil))
			Expect(w0.Close(ctx)).To(Succeed())
			w := writer(ctx, 10_000)
			MustSucceed2(w.Write(ctx, frame(10_000, 11_000, 12_000, 13_000), nil))
			MustSucceed2(w.Commit(ctx, nil))
			first := []int64{10_000, 11_000, 12_000, 13_000, 13_500}
			Expect(read(ctx)).To(Equal(first))
			// An iterator that loads its view before the next commit reads the samples
			// of that view, each once and in order, while the next commit lands.
			iter := openIterator(ctx, 3)
			Expect(iter.Next(ctx, cesium.AutoSpan)).To(BeTrue())
			got := chunk(iter)
			MustSucceed2(w.Write(ctx, frame(14_000, 15_000, 16_000, 17_000), nil))
			refused := SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(conflict)),
			)
			Expect(w.Commit(ctx, nil)).Error().To(refused)
			Expect(w.Write(ctx, frame(18_000), nil)).Error().To(refused)
			Expect(w.Commit(ctx, nil)).Error().To(refused)
			// A read of the whole key runs before the iterator reads on, as a read can
			// grow the offset tables of the ranges that the iterator reads.
			full := read(ctx)
			got = append(got, rest(ctx, iter)...)
			Expect(iter.Close()).To(Succeed())
			Expect(got).To(Equal(first))
			Expect(full).To(Equal(first))
			Expect(w.Close(ctx)).To(refused)
			stop()
			Expect(db.Close(ctx)).To(Succeed())
			open(ctx)
			Expect(read(ctx)).To(Equal(first))
		},
		Entry("on the pointer log", "write conflict", cesium.WithPointerLog()),
		Entry("on the old layout", "overlaps with existing data"),
	)

	DescribeTable("Should read on in time order across a take back with an iterator "+
		"that read the samples taken back",
		func(ctx SpecContext, durable ...int64) {
			setup(ctx, cesium.WithPointerLog())
			want := make([]int64, 0, 2*len(durable))
			for _, start := range durable {
				w := writer(ctx, start)
				MustSucceed2(w.Write(ctx, frame(start, start+1), nil))
				MustSucceed2(w.Commit(ctx, nil))
				Expect(w.Sync(ctx)).To(Succeed())
				Expect(w.Close(ctx)).To(Succeed())
				want = append(want, start, start+1)
			}
			w := writer(ctx, 50)
			MustSucceed2(w.Write(ctx, frame(50, 51), nil))
			MustSucceed2(w.Commit(ctx, nil))
			iter := openIterator(ctx, 2)
			Expect(iter.Next(ctx, cesium.AutoSpan)).To(BeTrue())
			Expect(chunk(iter)).To(Equal([]int64{50, 51}))
			failing.Store(true)
			Expect(w.Sync(ctx)).To(MatchError(errTakeBackSync))
			Expect(rest(ctx, iter)).To(Equal(want))
			Expect(iter.Close()).To(Succeed())
			Expect(read(ctx)).To(Equal(want))
			failing.Store(false)
			Expect(w.Close(ctx)).To(MatchError(errTakeBackSync))
		},
		Entry("with two durable stretches after it", int64(100), int64(300)),
		Entry("with three durable stretches after it",
			int64(100), int64(200), int64(300)),
	)
})
