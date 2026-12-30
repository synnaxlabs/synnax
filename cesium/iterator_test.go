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
	"slices"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	. "github.com/synnaxlabs/alamos/testutil"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

var _ = Describe("Iterator index lookups", func() {
	tr := (100 * telem.SecondTS).Range(900 * telem.SecondTS)
	// open writes 1000 stamps a second apart to an index, and zeros to four data
	// channels on it. It returns the keys with the index first.
	open := func(ctx SpecContext) (*cesium.DB, *Recorder, []cesium.ChannelKey) {
		GinkgoHelper()
		rec := NewRecorder(fs.NewMem())
		db := mustOpenDBOnFS(ctx, rec)
		idxKey := GenerateChannelKey()
		chs := make([]testutil.Channel, 0, 5)
		chs = append(chs, testutil.Channel{
			Key:      idxKey,
			IsIndex:  true,
			DataType: telem.TimestampT,
		})
		stamps := make([]telem.TimeStamp, 1000)
		for i := range stamps {
			stamps[i] = telem.TimeStamp(i) * telem.SecondTS
		}
		keys := append(make([]cesium.ChannelKey, 0, 5), idxKey)
		series := append(make([]telem.Series, 0, 5), telem.NewSeries(stamps))
		for range 4 {
			key := GenerateChannelKey()
			chs = append(chs, testutil.Channel{
				Key:      key,
				Index:    idxKey,
				DataType: telem.Float32T,
			})
			keys = append(keys, key)
			series = append(series, telem.NewSeries(make([]float32, len(stamps))))
		}
		Expect(write(ctx, db, 0, telem.MultiFrame(keys, series), chs...)).To(Succeed())
		return db, rec, keys
	}
	// Index probes are the only 8-byte reads, since data reads span many samples.
	probes := func(rec *Recorder) int {
		return rec.Count(MatchOp(OpReadAt), MatchLength(8))
	}

	// A read finds the first sample of each data pointer by its alignment, so it reads
	// no stamp to find where a pointer starts.
	It("Should read the index once for every channel on it", func(ctx SpecContext) {
		db, rec, keys := open(ctx)
		indexReads := func(keys ...cesium.ChannelKey) int {
			GinkgoHelper()
			rec.Reset()
			fr := MustSucceed(db.Read(ctx, tr, keys...))
			Expect(fr.Count()).To(Equal(len(keys)))
			return probes(rec)
		}
		Expect(indexReads(keys[1])).To(Equal(30))
		Expect(indexReads(keys[1:]...)).To(Equal(30))
	})

	It("Should read the index once for a seek and the read after it", func(
		ctx SpecContext,
	) {
		db, rec, keys := open(ctx)
		iter := MustOpen(db.OpenIterator(cesium.IteratorConfig{
			Channels: keys[1:],
			Bounds:   tr,
		}))
		rec.Reset()
		Expect(iter.SeekFirst(ctx)).To(BeTrue())
		Expect(iter.Next(ctx, cesium.AutoSpan)).To(BeTrue())
		Expect(probes(rec)).To(Equal(20))
	})

	It("Should see an index rewritten between commands", func(ctx SpecContext) {
		db := mustOpenDBOnFS(ctx, fs.NewMem())
		idxKey, dataKey := GenerateChannelKey(), GenerateChannelKey()
		chs := []testutil.Channel{
			{Key: idxKey, IsIndex: true, DataType: telem.TimestampT},
			{Key: dataKey, Index: idxKey, DataType: telem.Int64T},
		}
		// write fills [0s, 9s] with a sample every step, so each write has the same
		// domain bounds but a different sample count.
		write := func(step telem.TimeSpan) {
			GinkgoHelper()
			var (
				stamps []telem.TimeStamp
				values []int64
			)
			for ts := telem.TimeStamp(0); ts <= 9*telem.SecondTS; ts += telem.TimeStamp(step) {
				stamps = append(stamps, ts)
				values = append(values, int64(ts))
			}
			Expect(write(ctx, db, 0, telem.MultiFrame(
				[]cesium.ChannelKey{idxKey, dataKey},
				[]telem.Series{telem.NewSeries(stamps), telem.NewSeries(values)},
			), chs...)).To(Succeed())
		}
		write(telem.Second)
		i := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
			Channels:      []cesium.ChannelKey{dataKey},
			Bounds:        telem.TimeRangeMax,
			AutoChunkSize: 2,
		}))
		DeferClose(i)
		read := func() telem.Series {
			GinkgoHelper()
			Expect(i.SeekGE(ctx, 7*telem.SecondTS)).To(BeTrue())
			Expect(i.Next(ctx, cesium.AutoSpan)).To(BeTrue())
			return SeriesAt(i.Value(), 0)
		}
		Expect(read()).To(MatchSeriesDataV[int64](
			int64(7*telem.SecondTS),
			int64(8*telem.SecondTS),
		))
		Expect(db.DeleteTimeRange(
			ctx,
			[]cesium.ChannelKey{idxKey, dataKey},
			nil,
			telem.TimeRangeMax,
		)).To(Succeed())
		write(telem.Second / 2)
		Expect(read()).To(MatchSeriesDataV[int64](
			int64(7*telem.SecondTS),
			int64(7*telem.SecondTS+telem.SecondTS/2),
		))
		Expect(i.SeekGE(ctx, 7*telem.SecondTS)).To(BeTrue())
		Expect(db.DeleteTimeRange(
			ctx,
			[]cesium.ChannelKey{idxKey, dataKey},
			nil,
			telem.TimeRangeMax,
		)).To(Succeed())
		write(telem.Second / 4)
		Expect(i.Next(ctx, telem.Second)).To(BeTrue())
		Expect(SeriesAt(i.Value(), 0)).To(MatchSeriesDataV[int64](
			int64(7*telem.SecondTS),
			int64(7*telem.SecondTS+telem.SecondTS/4),
			int64(7*telem.SecondTS+telem.SecondTS/2),
			int64(7*telem.SecondTS+3*telem.SecondTS/4),
		))
	})
})

var _ = Describe("Iterator read failures", func() {
	var (
		db             *cesium.DB
		mem            *fs.MemFS
		logs           *observer.ObservedLogs
		idx, good, bad cesium.ChannelKey
		badSegment     string
	)
	// removeSegment removes the one segment file of key, and returns its name.
	removeSegment := func(key cesium.ChannelKey) string {
		GinkgoHelper()
		dir := channelKeyToPath(key)
		var names []string
		for _, info := range MustSucceed(mem.List(dir)) {
			if strings.HasSuffix(info.Name(), ".seg") {
				names = append(names, dir+"/"+info.Name())
			}
		}
		Expect(names).To(HaveLen(1))
		Expect(mem.Remove(names[0])).To(Succeed())
		return names[0]
	}
	BeforeEach(func(ctx SpecContext) {
		mem = fs.NewMem()
		ins, observed := ObservedInstrumentation(zapcore.ErrorLevel)
		logs = observed
		db = mustOpenDBOnFS(ctx, mem, cesium.WithInstrumentation(ins))
		idx = GenerateChannelKey()
		good, bad = GenerateChannelKey(), GenerateChannelKey()
		chs := []testutil.Channel{
			{
				Key: idx, IsIndex: true, DataType: telem.TimestampT,
			},
			{Key: good, Index: idx, DataType: telem.Int64T},
			{Key: bad, Index: idx, DataType: telem.Int64T},
		}
		Expect(write(ctx, db, 10*telem.SecondTS, telem.MultiFrame(
			[]cesium.ChannelKey{idx, good, bad},
			[]telem.Series{
				telem.NewSeriesSecondsTSV(10, 11, 12),
				telem.NewSeriesV[int64](1, 2, 3),
				telem.NewSeriesV[int64](4, 5, 6),
			},
		), chs...)).To(Succeed())
		badSegment = removeSegment(bad)
	})
	DescribeTable("Should read the other channels when the read of one fails, and "+
		"log the failure once until a seek",
		func(ctx SpecContext, span telem.TimeSpan) {
			i := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
				Channels: []cesium.ChannelKey{good, bad},
				Bounds:   telem.TimeRangeMax,
			}))
			gone := "open " + badSegment + ": file does not exist"
			failures := func() []observer.LoggedEntry {
				return logs.FilterMessage("read of a channel failed").All()
			}
			Expect(i.SeekFirst(ctx)).To(BeTrue())
			Expect(i.Next(ctx, span)).To(BeTrue())
			Expect(i.Value().Get(bad).Series).To(BeEmpty())
			Expect(i.Value().Get(good).Series).To(HaveLen(1))
			Expect(i.Value().Get(good).Series[0]).To(MatchSeriesDataV[int64](1, 2, 3))
			Expect(failures()).To(HaveLen(1))
			fields := failures()[0].ContextMap()
			Expect(fields).To(HaveKeyWithValue(
				"channel",
				ContainSubstring(channelKeyToPath(bad)),
			))
			Expect(fields).To(HaveKeyWithValue("time_range", ContainSubstring(
				"1970-01-01T00:00:10Z",
			)))
			Expect(fields).To(HaveKeyWithValue("error", ContainSubstring(gone)))
			Expect(i.Next(ctx, span)).To(BeFalse())
			Expect(failures()).To(HaveLen(1))
			Expect(i.SeekFirst(ctx)).To(BeTrue())
			Expect(i.Next(ctx, span)).To(BeTrue())
			Expect(failures()).To(HaveLen(2))
			Expect(i.Close()).To(MatchError(ContainSubstring(gone)))
		},
		Entry("of an automatic span", cesium.AutoSpan),
		Entry("of a fixed span", 10*telem.Second),
	)
	It(
		"Should log the failed index lookup of a seek once for each channel",
		func(ctx SpecContext) {
			idxSegment := removeSegment(idx)
			i := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
				Channels: []cesium.ChannelKey{good, bad},
				Bounds:   telem.TimeRangeMax,
			}))
			gone := "open " + idxSegment + ": file does not exist"
			failures := func() []observer.LoggedEntry {
				return logs.FilterMessage("read of a channel failed").All()
			}
			Expect(i.SeekGE(ctx, 11*telem.SecondTS)).To(BeFalse())
			Expect(failures()).To(HaveLen(2))
			Expect(i.Next(ctx, cesium.AutoSpan)).To(BeFalse())
			Expect(failures()).To(HaveLen(2))
			Expect(i.Close()).To(MatchError(ContainSubstring(gone)))
		},
	)
})

var _ = Describe("Reads from the view", func() {
	const s = telem.SecondTS
	// open writes the domains 10 to 12 s, 20 to 22 s, 30 to 32 s, and 40 to 42 s, each
	// sample valued by its second, and opens an iterator on them with bounds 5 to 40 s,
	// so the last domain starts at the end of the bounds. A limit reads the average of
	// each domain.
	open := func(ctx SpecContext, limited bool) (*cesium.Iterator, cesium.ChannelKey) {
		GinkgoHelper()
		db := mustOpenDBOnFS(ctx, fs.NewMem())
		index, data := GenerateChannelKey(), GenerateChannelKey()
		chs := []testutil.Channel{
			{Key: index, IsIndex: true, DataType: telem.TimestampT},
			{Key: data, Index: index, DataType: telem.Float64T},
		}
		for _, start := range []telem.TimeStamp{10, 20, 30, 40} {
			Expect(write(ctx, db, start*s, telem.MultiFrame(
				[]cesium.ChannelKey{index, data},
				[]telem.Series{
					telem.NewSeriesV(start*s, (start+1)*s, (start+2)*s),
					telem.NewSeriesV(
						float64(start),
						float64(start+1),
						float64(start+2),
					),
				},
			), chs...)).To(Succeed())
		}
		cfg := cesium.IteratorConfig{
			Channels:      []cesium.ChannelKey{data},
			Bounds:        (5 * s).Range(40 * s),
			AutoChunkSize: 2,
		}
		if limited {
			cfg.Reduction = telem.Reduction{Variant: telem.LimitReduction{
				Aggregation: telem.AggregationAverage,
				PointLimit:  4,
			}}
		}
		return MustOpen(db.OpenIterator(cfg)), data
	}
	// read steps the iterator in one direction until a step reads nothing, and returns
	// the values it read in time order.
	read := func(
		ctx context.Context,
		i *cesium.Iterator,
		data cesium.ChannelKey,
		span telem.TimeSpan,
		prev bool,
	) []float64 {
		GinkgoHelper()
		var chunks [][]float64
		step := func() bool {
			if prev {
				return i.Prev(ctx, span)
			}
			return i.Next(ctx, span)
		}
		for step() {
			series := i.Value().Get(data)
			chunk := make([]float64, 0, series.Len())
			for _, sr := range series.Series {
				chunk = append(chunk, sr.Unmarshal[float64]()...)
			}
			chunks = append(chunks, chunk)
		}
		if prev {
			slices.Reverse(chunks)
		}
		values := []float64{}
		for _, chunk := range chunks {
			values = append(values, chunk...)
		}
		return values
	}
	pastEnd := func(ctx context.Context, i *cesium.Iterator) {
		GinkgoHelper()
		Expect(i.SeekFirst(ctx)).To(BeTrue())
		steps := 0
		for i.Next(ctx, cesium.AutoSpan) {
			steps++
		}
		Expect(steps).To(BeNumerically(">", 0))
	}
	pastStart := func(ctx context.Context, i *cesium.Iterator) {
		GinkgoHelper()
		Expect(i.SeekLast(ctx)).To(BeTrue())
		steps := 0
		for i.Prev(ctx, cesium.AutoSpan) {
			steps++
		}
		Expect(steps).To(BeNumerically(">", 0))
	}
	moves := []struct {
		name  string
		move  func(context.Context, *cesium.Iterator)
		prev  bool
		empty bool
	}{
		{name: "Prev after a Next past the end", move: pastEnd, prev: true},
		{name: "Next after a Prev past the start", move: pastStart},
		{
			name: "Prev after a Next past the end and SetBounds",
			move: func(ctx context.Context, i *cesium.Iterator) {
				GinkgoHelper()
				pastEnd(ctx, i)
				i.SetBounds((5 * s).Range(40 * s))
			},
			prev: true,
		},
		{
			name: "Prev after a Prev past the start and SetBounds",
			move: func(ctx context.Context, i *cesium.Iterator) {
				GinkgoHelper()
				pastStart(ctx, i)
				i.SetBounds((5 * s).Range(40 * s))
			},
			prev: true,
		},
		{
			name: "Next after a Next past the end and SetBounds",
			move: func(ctx context.Context, i *cesium.Iterator) {
				GinkgoHelper()
				pastEnd(ctx, i)
				i.SetBounds((5 * s).Range(40 * s))
			},
			empty: true,
		},
		{
			name: "Prev after a Next past the end and a SeekGE that finds nothing",
			move: func(ctx context.Context, i *cesium.Iterator) {
				GinkgoHelper()
				pastEnd(ctx, i)
				Expect(i.SeekGE(ctx, 35*s)).To(BeFalse())
			},
			prev: true,
		},
		{
			name: "Next after a Prev past the start and a SeekLE that finds nothing",
			move: func(ctx context.Context, i *cesium.Iterator) {
				GinkgoHelper()
				pastStart(ctx, i)
				Expect(i.SeekLE(ctx, 7*s)).To(BeFalse())
			},
		},
		{
			name: "Next after a SeekGE that finds nothing",
			move: func(ctx context.Context, i *cesium.Iterator) {
				GinkgoHelper()
				Expect(i.SeekGE(ctx, 35*s)).To(BeFalse())
			},
			empty: true,
		},
	}
	spans := []struct {
		name string
		span telem.TimeSpan
	}{
		{name: "an automatic span", span: cesium.AutoSpan},
		{name: "a 10 s span", span: 10 * telem.Second},
	}
	entries := make([]TableEntry, 0, len(moves)*2*len(spans))
	for _, m := range moves {
		for _, limited := range []bool{false, true} {
			for _, sp := range spans {
				expected := []float64{10, 11, 12, 20, 21, 22, 30, 31, 32}
				switch {
				case m.empty:
					expected = []float64{}
				case limited:
					expected = []float64{11, 21, 31}
				}
				name := m.name + ", in " + sp.name
				if limited {
					name += " under a point limit"
				}
				entries = append(entries, Entry(
					name,
					m.move,
					m.prev,
					limited,
					sp.span,
					expected,
				))
			}
		}
	}
	DescribeTable("Should read from the view as a 10 s span does", func(
		ctx SpecContext,
		move func(context.Context, *cesium.Iterator),
		prev bool,
		limited bool,
		span telem.TimeSpan,
		expected []float64,
	) {
		i, data := open(ctx, limited)
		move(ctx, i)
		Expect(i.Valid()).To(BeFalse())
		Expect(read(ctx, i, data, span, prev)).To(Equal(expected))
	}, entries)
})

var _ = Describe("Reads that a commit races", func() {
	const s = telem.SecondTS
	var (
		db          *cesium.DB
		index, data cesium.ChannelKey
	)
	BeforeEach(func(ctx SpecContext) {
		// A chunk of a read in one call holds three samples.
		db = mustOpenDBOnFS(ctx, fs.NewMem(), cesium.WithChunkSize(3))
		index, data = GenerateChannelKey(), GenerateChannelKey()
	})
	// seconds returns the seconds from first up to end.
	seconds := func(first, end int64) []int64 {
		out := make([]int64, 0, end-first)
		for sec := first; sec < end; sec++ {
			out = append(out, sec)
		}
		return out
	}
	open := func(ctx context.Context, start int64) *cesium.Writer {
		GinkgoHelper()
		return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Types: map[cesium.ChannelKey]telem.DataType{
				index: telem.TimestampT,
				data:  telem.Int64T,
			},
			Channels: []cesium.ChannelKey{index, data},
			Clock:    index,
			Start:    telem.TimeStamp(start) * s,
		}))
	}
	// commit writes the stamps of the seconds from first up to end to w, with each
	// second as the value of data, and commits them.
	commit := func(ctx context.Context, w *cesium.Writer, first, end int64) {
		GinkgoHelper()
		values := seconds(first, end)
		stamps := make([]telem.TimeStamp, len(values))
		for n, sec := range values {
			stamps[n] = telem.TimeStamp(sec)
		}
		mustWrite(ctx, w, telem.MultiFrame(
			[]cesium.ChannelKey{index, data},
			[]telem.Series{
				telem.NewSeriesSecondsTSV(stamps...),
				telem.NewSeries(values),
			},
		))
		MustSucceed2(w.Commit(ctx, nil))
	}
	// write writes and commits the seconds from first up to end with a writer of its
	// own.
	write := func(ctx context.Context, first, end int64) {
		GinkgoHelper()
		w := open(ctx, first)
		commit(ctx, w, first, end)
		Expect(w.Close(ctx)).To(Succeed())
	}
	// read reads the 40 s from the first sample in one call, or back from the last one
	// when back is true. It runs at after its first chunk, and returns the values of
	// data that it read in time order.
	read := func(ctx context.Context, back bool, at func()) []int64 {
		GinkgoHelper()
		i := MustOpen(db.OpenIterator(cesium.IteratorConfig{
			Bounds:   telem.TimeRangeMax,
			Channels: []cesium.ChannelKey{data},
		}))
		var (
			out   []int64
			first = true
		)
		emit := func(fr cesium.Frame) error {
			for _, se := range fr.Get(data).Series {
				out = append(out, se.Unmarshal[int64]()...)
			}
			if first {
				first = false
				at()
			}
			return nil
		}
		if back {
			Expect(i.SeekLast(ctx)).To(BeTrue())
			Expect(i.PrevChunks(ctx, 40*telem.Second, emit)).To(BeTrue())
			slices.Sort(out)
			return out
		}
		Expect(i.SeekFirst(ctx)).To(BeTrue())
		Expect(i.NextChunks(ctx, 40*telem.Second, emit)).To(BeTrue())
		return out
	}

	It("Should read the samples that another writer commits after the read "+
		"during a call", func(ctx SpecContext) {
		write(ctx, 10, 20)
		Expect(read(ctx, false, func() { write(ctx, 20, 30) })).
			To(Equal(seconds(10, 30)))
	})

	It("Should read the samples that the writer of the last range commits "+
		"during a call", func(ctx SpecContext) {
		w := open(ctx, 10)
		commit(ctx, w, 10, 20)
		Expect(read(ctx, false, func() { commit(ctx, w, 20, 30) })).
			To(Equal(seconds(10, 30)))
		Expect(w.Close(ctx)).To(Succeed())
	})

	It("Should read the samples that another writer commits into a gap before "+
		"a later range during a call", func(ctx SpecContext) {
		write(ctx, 10, 20)
		write(ctx, 40, 50)
		Expect(read(ctx, false, func() { write(ctx, 20, 30) })).
			To(Equal(append(seconds(10, 30), seconds(40, 50)...)))
	})

	It("Should read the samples that the writer of a range before a gap "+
		"commits during a call", func(ctx SpecContext) {
		write(ctx, 40, 50)
		w := open(ctx, 10)
		commit(ctx, w, 10, 20)
		Expect(read(ctx, false, func() { commit(ctx, w, 20, 30) })).
			To(Equal(append(seconds(10, 30), seconds(40, 50)...)))
		Expect(w.Close(ctx)).To(Succeed())
	})

	It("Should read the samples that another writer commits into a gap after "+
		"an earlier range during a backward call", func(ctx SpecContext) {
		write(ctx, 10, 20)
		write(ctx, 40, 50)
		Expect(read(ctx, true, func() { write(ctx, 20, 30) })).
			To(Equal(append(seconds(10, 30), seconds(40, 50)...)))
	})
})
