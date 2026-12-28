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
	"strconv"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	fstestutil "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

// A late key is a key of a read that held no sample when the read opened.
var _ = Describe("Late keys of a read", func() {
	var (
		db        *cesium.DB
		gate      *readGateFS
		idx, data cesium.ChannelKey
	)
	BeforeEach(func(ctx SpecContext) {
		gate = newReadGateFS(xfs.NewMem())
		db = mustOpenDBOnFS(ctx, gate)
		idx, data = GenerateChannelKey(), GenerateChannelKey()
	})

	// open opens a writer of clock and values, the int64 keys that it times.
	open := func(
		ctx context.Context,
		start telem.TimeStamp,
		clock cesium.ChannelKey,
		values ...cesium.ChannelKey,
	) *cesium.Writer {
		GinkgoHelper()
		types := map[cesium.ChannelKey]telem.DataType{clock: telem.TimestampT}
		for _, key := range values {
			types[key] = telem.Int64T
		}
		return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: append([]cesium.ChannelKey{clock}, values...),
			Types:    types,
			Clock:    clock,
			Start:    start * telem.SecondTS,
		}))
	}
	// commit commits a sample at start and one a second later, whose values are their
	// seconds.
	commit := func(
		ctx context.Context,
		w *cesium.Writer,
		start telem.TimeStamp,
		clock cesium.ChannelKey,
		values ...cesium.ChannelKey,
	) {
		GinkgoHelper()
		keys := append([]cesium.ChannelKey{clock}, values...)
		series := make([]telem.Series, len(keys))
		series[0] = telem.NewSeriesSecondsTSV(start, start+1)
		for i := range values {
			series[i+1] = telem.NewSeriesV(int64(start), int64(start+1))
		}
		MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, series), nil))
		MustSucceed2(w.Commit(ctx, nil))
	}
	// store commits two samples from start with a writer of its own.
	store := func(
		ctx context.Context,
		start telem.TimeStamp,
		clock cesium.ChannelKey,
		values ...cesium.ChannelKey,
	) {
		GinkgoHelper()
		w := open(ctx, start, clock, values...)
		commit(ctx, w, start, clock, values...)
		Expect(w.Close(ctx)).To(Succeed())
	}
	read := func(keys ...cesium.ChannelKey) *cesium.Iterator {
		GinkgoHelper()
		return DeferClose(MustSucceed(db.OpenIterator(cesium.IteratorConfig{
			Channels: keys,
			Bounds:   telem.TimeRangeMax,
		})))
	}
	// valuesOf returns the samples of the int64 key in the frame of iter.
	valuesOf := func(iter *cesium.Iterator, key cesium.ChannelKey) []int64 {
		GinkgoHelper()
		got := iter.Value().Get(key)
		values := make([]int64, 0, got.Len())
		for _, s := range got.Series {
			values = append(values, s.Unmarshal[int64]()...)
		}
		return values
	}

	// The writer commits between the reads of the two keys in one step, so a step that
	// loads the state for each key gives the data more samples than its index.
	DescribeTable(
		"Should read a late key and its index from one state",
		func(ctx SpecContext, arrange func(ctx context.Context) *cesium.Iterator) {
			iter := arrange(ctx)
			w := open(ctx, 30, idx, data)
			commit(ctx, w, 30, idx, data)
			Expect(iter.SeekGE(ctx, 30*telem.SecondTS)).To(BeTrue())
			gate.arm(strconv.FormatUint(uint64(idx), 10) + "/")
			moved := make(chan bool, 1)
			go func() {
				defer GinkgoRecover()
				moved <- iter.Next(ctx, cesium.AutoSpan)
			}()
			Eventually(gate.g.entered).Should(BeClosed())
			commit(ctx, w, 32, idx, data)
			close(gate.g.release)
			Eventually(moved).Should(Receive(BeTrue()))
			Expect(iter.Value().Get(idx).Len()).To(BeEquivalentTo(2))
			Expect(valuesOf(iter, data)).To(Equal([]int64{30, 31}))
			Expect(w.Close(ctx)).To(Succeed())
		},
		Entry(
			"when both come late together",
			func(ctx context.Context) *cesium.Iterator {
				iter := read(idx, data)
				store(ctx, 10, idx, data)
				return iter
			},
		),
		Entry("when the index was there at the open", func(
			ctx context.Context,
		) *cesium.Iterator {
			store(ctx, 10, idx)
			return read(idx, data)
		}),
		Entry("when the index came late before it", func(
			ctx context.Context,
		) *cesium.Iterator {
			iter := read(idx, data)
			store(ctx, 10, idx)
			Expect(iter.SeekFirst(ctx)).To(BeTrue())
			Expect(iter.Next(ctx, cesium.AutoSpan)).To(BeTrue())
			return iter
		}),
	)

	It(
		"Should keep the stamps of a key with samples on two clocks when a late key joins "+
			"its newest clock",
		func(ctx SpecContext) {
			old, late := GenerateChannelKey(), GenerateChannelKey()
			store(ctx, 10, old, data)
			store(ctx, 20, idx, data)
			iter := read(data, late)
			Expect(iter.SeekFirst(ctx)).To(BeTrue())
			Expect(iter.Next(ctx, cesium.AutoSpan)).To(BeTrue())
			store(ctx, 30, idx, late)
			// The edges of the spans cut the samples of each clock, so each step looks
			// stamps up on it. The seek puts the view of late at its first sample.
			Expect(iter.SeekGE(ctx, 11*telem.SecondTS)).To(BeTrue())
			Expect(iter.Next(ctx, 9*telem.Second+1)).To(BeTrue())
			Expect(valuesOf(iter, data)).To(Equal([]int64{11, 20}))
			Expect(valuesOf(iter, late)).To(Equal([]int64{30, 31}))
			Expect(iter.Next(ctx, telem.TimeSpanMax)).To(BeTrue())
			Expect(valuesOf(iter, data)).To(Equal([]int64{21}))
		},
	)

	// seekInFirstWrite seeks iter while w writes fr, when the first key of fr has its
	// new segment and the second has none yet. It then ends the write and commits it.
	seekInFirstWrite := func(
		ctx context.Context,
		disk *fstestutil.Interceptor,
		w *cesium.Writer,
		fr cesium.Frame,
		iter *cesium.Iterator,
	) {
		GinkgoHelper()
		gate := disk.Hold(nth(1, func(c *fstestutil.Call) bool {
			return c.Op == fstestutil.OpOpen && c.Flag&os.O_CREATE != 0 &&
				strings.HasSuffix(c.Path, ".seg")
		}))
		written := make(chan error, 1)
		go func() {
			_, _, err := w.Write(ctx, fr, nil)
			written <- err
		}()
		Eventually(gate.Held).Should(BeClosed())
		Expect(iter.SeekFirst(ctx)).To(BeTrue())
		gate.Release()
		Eventually(written).Should(Receive(Succeed()))
		MustSucceed2(w.Commit(ctx, nil))
	}

	// openHooked sets db to a new DB that calls the function at the returned pointer
	// once, when a read takes a late key.
	openHooked := func(ctx context.Context) *func() {
		GinkgoHelper()
		var onTake func()
		core, _ := observer.New(zapcore.DebugLevel)
		logger := MustSucceed(alamos.NewLogger(alamos.LoggerConfig{
			ZapLogger: zap.New(core, zap.Hooks(func(e zapcore.Entry) error {
				// Other goroutines log too, and only the read may touch onTake.
				if e.Message == "a read takes a late key" && onTake != nil {
					f := onTake
					onTake = nil
					f()
				}
				return nil
			})),
		}))
		db = mustOpenDBOnFS(ctx, xfs.NewMem(), cesium.WithInstrumentation(
			alamos.New("late", alamos.WithLogger(logger)),
		))
		return &onTake
	}

	// The read takes its late keys in order and logs each one. The hook commits the
	// first samples of idx and data after the read looked at idx and before it looks at
	// data.
	DescribeTable("Should take a late key and its index together or not at all",
		func(
			ctx SpecContext,
			step func(context.Context, *cesium.Iterator),
			move func(*cesium.Iterator, context.Context, telem.TimeSpan) bool,
		) {
			onTake := openHooked(ctx)
			otherIdx, other := GenerateChannelKey(), GenerateChannelKey()
			iter := read(idx, other, data)
			store(ctx, 10, otherIdx, other)
			w := open(ctx, 10, idx, data)
			committed := false
			*onTake = func() {
				defer GinkgoRecover()
				commit(ctx, w, 10, idx, data)
				committed = true
			}
			step(ctx, iter)
			Expect(committed).To(BeTrue())
			Expect(move(iter, ctx, telem.TimeSpanMax)).To(BeTrue())
			Expect(valuesOf(iter, other)).To(Equal([]int64{10, 11}))
			Expect(iter.Value().Get(data).Len()).To(Equal(iter.Value().Get(idx).Len()))
			Expect(iter.SeekFirst(ctx)).To(BeTrue())
			Expect(iter.Next(ctx, telem.TimeSpanMax)).To(BeTrue())
			Expect(iter.Value().Get(idx).Len()).To(BeEquivalentTo(2))
			Expect(valuesOf(iter, data)).To(Equal([]int64{10, 11}))
			Expect(w.Close(ctx)).To(Succeed())
		},
		Entry("in a seek", func(ctx context.Context, iter *cesium.Iterator) {
			Expect(iter.SeekFirst(ctx)).To(BeTrue())
		}, (*cesium.Iterator).Next),
		Entry("in new bounds", func(ctx context.Context, iter *cesium.Iterator) {
			iter.SetBounds(telem.TimeRange{Start: 1, End: 100 * telem.SecondTS})
		}, (*cesium.Iterator).Prev),
	)

	// The read holds idx since its open, and data is late. The hook commits samples of
	// both after the read looked for data, so a second look at idx alone would place
	// the read after stamps whose data it does not hold.
	DescribeTable("Should read a late key with the new samples of an index that the "+
		"read holds",
		func(ctx SpecContext, step func(context.Context, *cesium.Iterator)) {
			onTake := openHooked(ctx)
			store(ctx, 10, idx)
			otherIdx, other := GenerateChannelKey(), GenerateChannelKey()
			iter := read(idx, other, data)
			store(ctx, 10, otherIdx, other)
			w := open(ctx, 30, idx, data)
			committed := false
			*onTake = func() {
				defer GinkgoRecover()
				commit(ctx, w, 30, idx, data)
				committed = true
			}
			step(ctx, iter)
			Expect(committed).To(BeTrue())
			Expect(iter.Prev(ctx, telem.TimeSpanMax)).To(BeTrue())
			Expect(iter.Value().Get(idx).Len()).To(BeEquivalentTo(4))
			Expect(valuesOf(iter, data)).To(Equal([]int64{30, 31}))
			Expect(valuesOf(iter, other)).To(Equal([]int64{10, 11}))
			Expect(w.Close(ctx)).To(Succeed())
		},
		Entry("in a seek", func(ctx context.Context, iter *cesium.Iterator) {
			Expect(iter.SeekLast(ctx)).To(BeTrue())
		}),
		Entry("in new bounds", func(_ context.Context, iter *cesium.Iterator) {
			iter.SetBounds(telem.TimeRange{Start: 1, End: 100 * telem.SecondTS})
		}),
	)

	DescribeTable("Should take a late key and its index together when a seek comes "+
		"between the segments of their first write",
		func(ctx SpecContext, frame func() telem.Frame[cesium.ChannelKey]) {
			disk := fstestutil.Intercept(xfs.NewMem())
			db = mustOpenDBOnFS(ctx, disk)
			otherIdx, other := GenerateChannelKey(), GenerateChannelKey()
			store(ctx, 10, otherIdx, other)
			iter := read(idx, data, other)
			w := open(ctx, 10, idx, data)
			seekInFirstWrite(ctx, disk, w, frame(), iter)
			Expect(iter.Next(ctx, telem.TimeSpanMax)).To(BeTrue())
			Expect(valuesOf(iter, other)).To(Equal([]int64{10, 11}))
			Expect(iter.Value().Get(data).Len()).To(Equal(iter.Value().Get(idx).Len()))
			Expect(iter.SeekFirst(ctx)).To(BeTrue())
			Expect(iter.Next(ctx, telem.TimeSpanMax)).To(BeTrue())
			Expect(iter.Value().Get(idx).Len()).To(BeEquivalentTo(2))
			Expect(valuesOf(iter, data)).To(Equal([]int64{10, 11}))
			Expect(w.Close(ctx)).To(Succeed())
		},
		Entry("with the index first", func() telem.Frame[cesium.ChannelKey] {
			return telem.MultiFrame([]cesium.ChannelKey{idx, data}, []telem.Series{
				telem.NewSeriesSecondsTSV(10, 11), telem.NewSeriesV[int64](10, 11),
			})
		}),
		Entry("with the data first", func() telem.Frame[cesium.ChannelKey] {
			return telem.MultiFrame([]cesium.ChannelKey{data, idx}, []telem.Series{
				telem.NewSeriesV[int64](10, 11), telem.NewSeriesSecondsTSV(10, 11),
			})
		}),
	)

	It("Should take a key and its index of a part together when a seek after the part "+
		"comes between their new segments", func(ctx SpecContext) {
		r := createPartRoot(ctx)
		r.close(ctx)
		disk := fstestutil.Intercept(r.disk)
		r.FS = disk
		// The reopen drops the Reads of both keys, whose samples only the part holds.
		r.open(ctx)
		db = r.db
		iter := DeferClose(MustSucceed(db.OpenIterator(cesium.IteratorConfig{
			Channels: []cesium.ChannelKey{1, 2, 3},
			Bounds: telem.TimeRange{
				Start: 15 * telem.SecondTS,
				End:   telem.TimeStampMax,
			},
		})))
		w := open(ctx, 20, 1, 2)
		seekInFirstWrite(ctx, disk, w, telem.MultiFrame(
			[]cesium.ChannelKey{1, 2},
			[]telem.Series{
				telem.NewSeriesSecondsTSV(20, 21), telem.NewSeriesV[int64](20, 21),
			},
		), iter)
		Expect(iter.Next(ctx, telem.TimeSpanMax)).To(BeTrue())
		Expect(iter.Value().Get(2).Len()).To(Equal(iter.Value().Get(1).Len()))
		Expect(iter.SeekFirst(ctx)).To(BeTrue())
		Expect(iter.Next(ctx, telem.TimeSpanMax)).To(BeTrue())
		Expect(iter.Value().Get(1).Len()).To(BeEquivalentTo(2))
		Expect(valuesOf(iter, 2)).To(Equal([]int64{20, 21}))
		Expect(w.Close(ctx)).To(Succeed())
	})

	It("Should read a late key whose only sample is at the first stamp", func(
		ctx SpecContext,
	) {
		iter := read(idx, data)
		w := open(ctx, 0, idx, data)
		MustSucceed2(w.Write(ctx, telem.MultiFrame(
			[]cesium.ChannelKey{idx, data},
			[]telem.Series{telem.NewSeriesSecondsTSV(0), telem.NewSeriesV[int64](7)},
		), nil))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(iter.SeekFirst(ctx)).To(BeTrue())
		Expect(iter.Next(ctx, telem.TimeSpanMax)).To(BeTrue())
		Expect(iter.Value().Get(idx).Len()).To(BeEquivalentTo(1))
		Expect(valuesOf(iter, data)).To(Equal([]int64{7}))
		Expect(w.Close(ctx)).To(Succeed())
	})

	It("Should read each late key in a read on more clocks than its open scans", func(
		ctx SpecContext,
	) {
		clocks := make([]cesium.ChannelKey, 10)
		for i := range clocks {
			clocks[i] = GenerateChannelKey()
			store(ctx, 10, clocks[i])
		}
		first, second := GenerateChannelKey(), GenerateChannelKey()
		iter := read(
			append([]cesium.ChannelKey{data, idx, first, second}, clocks...)...,
		)
		store(ctx, 20, clocks[9], data)
		store(ctx, 20, idx, first)
		Expect(iter.SeekFirst(ctx)).To(BeTrue())
		store(ctx, 30, idx, second)
		Expect(iter.SeekFirst(ctx)).To(BeTrue())
		Expect(iter.Next(ctx, telem.TimeSpanMax)).To(BeTrue())
		Expect(valuesOf(iter, data)).To(Equal([]int64{20, 21}))
		Expect(valuesOf(iter, first)).To(Equal([]int64{20, 21}))
		Expect(valuesOf(iter, second)).To(Equal([]int64{30, 31}))
		Expect(iter.Value().Get(idx).Len()).To(BeEquivalentTo(4))
		for _, clock := range clocks[:9] {
			Expect(iter.Value().Get(clock).Len()).To(BeEquivalentTo(2))
		}
	})

	// A text of 96 bytes takes 100, so a chunk of 248 bytes holds two texts of one key,
	// or one of each of two keys.
	DescribeTable(
		"Should cut the texts of each late key to the bytes beside a key that "+
			"stays pending",
		func(ctx SpecContext, span telem.TimeSpan) {
			db = mustOpenDBOnFS(ctx, xfs.NewMem(), cesium.WithChunkSize(31))
			storeTexts := func(start telem.TimeStamp, key cesium.ChannelKey) {
				GinkgoHelper()
				clock := GenerateChannelKey()
				text := strings.Repeat("a", 96)
				Expect(write(ctx, db, start*telem.SecondTS, telem.MultiFrame(
					[]cesium.ChannelKey{clock, key},
					[]telem.Series{
						telem.NewSeriesSecondsTSV(start, start+1, start+2, start+3),
						telem.NewSeriesV(text, text, text, text),
					},
				), withIndex(clock, key, telem.StringT)...)).To(Succeed())
			}
			never, first, second := GenerateChannelKey(), GenerateChannelKey(),
				GenerateChannelKey()
			store(ctx, 10, idx, data)
			iter := read(never, second, data, first)
			// chunks returns the samples of each key in each chunk that holds some.
			chunks := func() map[cesium.ChannelKey][]int64 {
				GinkgoHelper()
				counts := make(map[cesium.ChannelKey][]int64)
				Expect(iter.SeekFirst(ctx)).To(BeTrue())
				for MustSucceed(iter.NextChunks(ctx, span, func(fr cesium.Frame) error {
					for _, key := range []cesium.ChannelKey{never, first, second, data} {
						if n := fr.Get(key).Len(); n > 0 {
							counts[key] = append(counts[key], n)
						}
					}
					return nil
				})) {
				}
				return counts
			}
			Expect(chunks()).To(Equal(map[cesium.ChannelKey][]int64{data: {2}}))
			storeTexts(20, first)
			Expect(chunks()).To(Equal(map[cesium.ChannelKey][]int64{
				data: {2}, first: {2, 2},
			}))
			storeTexts(30, second)
			Expect(chunks()).To(Equal(map[cesium.ChannelKey][]int64{
				data: {2}, first: {1, 1, 1, 1}, second: {1, 1, 1, 1},
			}))
		},
		Entry("in an auto span", cesium.AutoSpan),
		Entry("in a fixed span", telem.TimeSpanMax),
	)

	It("Should read a key of a part that the first seek could not read from the next "+
		"seek, with no write between them", func(ctx SpecContext) {
		r := createPartRoot(ctx)
		held := cesium.ChannelKey(4)
		Expect(write(ctx, r.db, 20*telem.SecondTS, telem.MultiFrame(
			[]cesium.ChannelKey{1, held},
			[]telem.Series{
				telem.NewSeriesSecondsTSV(20, 21),
				telem.NewSeriesV[int64](20, 21),
			},
		), withIndex(1, held, telem.Int64T)...)).To(Succeed())
		// The reopen drops the Reads of channel 2, whose samples only the part holds.
		r.reopen(ctx)
		iter := DeferClose(MustSucceed(r.db.OpenIterator(cesium.IteratorConfig{
			Channels: []cesium.ChannelKey{held, 2},
			Bounds:   telem.TimeRangeMax,
		})))
		// Both tries to read channel 2 fail, and then the stamps of its clock load.
		r.failReads(partFile, 2)
		Expect(iter.SeekFirst(ctx)).To(BeTrue())
		Expect(iter.Error()).To(MatchError(errPartRead))
		Expect(r.readsLeft()).To(BeZero())
		Expect(iter.SeekFirst(ctx)).To(BeTrue())
		Expect(iter.Error()).To(Succeed())
		Expect(iter.Next(ctx, cesium.AutoSpan)).To(BeTrue())
		Expect(valuesOf(iter, held)).To(Equal([]int64{20, 21}))
		Expect(valuesOf(iter, 2)).To(Equal([]int64{10, 11, 12}))
	})
})
