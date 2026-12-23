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
	"strconv"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// A late key is a key of a read that held no segment when the read opened.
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

	// The writer makes the segments of a frame key by key, in the order of the frame.
	// The gate holds it after the first segment, so the state holds one key only.
	DescribeTable(
		"Should show a key and its index together when the read takes its keys between "+
			"their first segments",
		func(ctx SpecContext, indexFirst, seek bool) {
			files := newOpGateFS(xfs.NewMem())
			db = mustOpenDBOnFS(ctx, files)
			w := open(ctx, 10, idx, data)
			frame := func(second telem.TimeStamp) cesium.Frame {
				keys := []cesium.ChannelKey{data, idx}
				series := []telem.Series{
					telem.NewSeriesV(int64(second)),
					telem.NewSeriesSecondsTSV(second),
				}
				if indexFirst {
					slices.Reverse(keys)
					slices.Reverse(series)
				}
				return telem.MultiFrame(keys, series)
			}
			files.arm("create", ".seg")
			written := make(chan struct{})
			go func() {
				defer GinkgoRecover()
				defer close(written)
				MustSucceed2(w.Write(ctx, frame(10), nil))
			}()
			Eventually(files.waiting).Should(Receive())
			iter := read(idx, data)
			// The open puts the view at the end of the bounds.
			step := iter.Prev
			if seek {
				Expect(iter.SeekFirst(ctx)).To(BeFalse())
				step = iter.Next
			}
			close(files.release)
			Eventually(written).Should(BeClosed())
			MustSucceed2(w.Commit(ctx, nil))
			step(ctx, telem.TimeSpanMax)
			Expect(iter.Error()).To(Succeed())
			Expect(iter.Value().Get(data).Len()).
				To(Equal(iter.Value().Get(idx).Len()))
			Expect(iter.SeekFirst(ctx)).To(BeTrue())
			Expect(iter.Next(ctx, telem.TimeSpanMax)).To(BeTrue())
			Expect(iter.Value().Get(idx).Len()).To(BeEquivalentTo(1))
			Expect(valuesOf(iter, data)).To(Equal([]int64{10}))
			Expect(w.Close(ctx)).To(Succeed())
		},
		Entry("at a seek, with the data first", false, true),
		Entry("at a seek, with the index first", true, true),
		Entry("at the open, with the data first", false, false),
		Entry("at the open, with the index first", true, false),
	)

	It("Should read a key from its first commit when its index held a sample at the "+
		"open", func(ctx SpecContext) {
		store(ctx, 10, idx)
		w := open(ctx, 30, idx, data)
		MustSucceed2(w.Write(ctx, telem.MultiFrame(
			[]cesium.ChannelKey{idx, data},
			[]telem.Series{
				telem.NewSeriesSecondsTSV(30, 31),
				telem.NewSeriesV[int64](30, 31),
			},
		), nil))
		iter := read(data, idx)
		Expect(iter.SeekFirst(ctx)).To(BeTrue())
		MustSucceed2(w.Commit(ctx, nil))
		Expect(iter.Next(ctx, telem.TimeSpanMax)).To(BeTrue())
		Expect(iter.Value().Get(idx).Len()).To(BeEquivalentTo(4))
		Expect(valuesOf(iter, data)).To(Equal([]int64{30, 31}))
		Expect(w.Close(ctx)).To(Succeed())
	})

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
