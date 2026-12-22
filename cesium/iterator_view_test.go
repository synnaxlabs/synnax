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

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("A read on several clocks", func() {
	const (
		x = cesium.ChannelKey(1)
		y = cesium.ChannelKey(2)
		z = cesium.ChannelKey(3)
		a = cesium.ChannelKey(11)
		b = cesium.ChannelKey(12)
		c = cesium.ChannelKey(13)
	)
	var db *cesium.DB
	// open opens a database whose chunks hold size samples over the channels of a read.
	open := func(ctx context.Context, size int64) {
		GinkgoHelper()
		db = mustOpenDBOnFS(
			ctx,
			xfs.NewMem(),
			cesium.WithPointerLog(),
			cesium.WithChunkSize(size),
		)
	}
	// store writes n samples from the second start to each of keys, on clock. The value
	// of a sample is its second.
	store := func(
		ctx context.Context,
		start, n int64,
		clock cesium.ChannelKey,
		keys ...cesium.ChannelKey,
	) {
		GinkgoHelper()
		seconds := make([]telem.TimeStamp, n)
		values := make([]int64, n)
		for i := range values {
			values[i] = start + int64(i)
			seconds[i] = telem.TimeStamp(values[i])
		}
		types := map[cesium.ChannelKey]telem.DataType{clock: telem.TimestampT}
		series := make([]telem.Series, 1, len(keys)+1)
		series[0] = telem.NewSeriesSecondsTSV(seconds...)
		for _, key := range keys {
			types[key] = telem.Int64T
			series = append(series, telem.NewSeriesV(values...))
		}
		all := append([]cesium.ChannelKey{clock}, keys...)
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: all,
			Types:    types,
			Clock:    clock,
			Start:    seconds[0] * telem.SecondTS,
		}))
		MustSucceed2(w.Write(ctx, telem.MultiFrame(all, series), nil))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close(ctx)).To(Succeed())
	}
	cut := func(ctx context.Context, start, end int64, keys ...cesium.ChannelKey) {
		GinkgoHelper()
		Expect(db.DeleteTimeRange(
			ctx,
			keys,
			nil,
			(telem.TimeStamp(start) * telem.SecondTS).Range(
				telem.TimeStamp(end)*telem.SecondTS,
			),
		)).To(Succeed())
	}
	seconds := func(start, end int64) []int64 {
		out := make([]int64, 0, end-start)
		for v := start; v < end; v++ {
			out = append(out, v)
		}
		return out
	}
	// chunks reads all of keys in one call, with between after the first chunk, and
	// returns the values of each key and the number of chunks. Each sample must have
	// its own stamp in its chunk.
	chunks := func(
		ctx context.Context,
		between func(),
		keys ...cesium.ChannelKey,
	) (map[cesium.ChannelKey][]int64, int) {
		GinkgoHelper()
		iter := DeferClose(MustSucceed(db.OpenIterator(cesium.IteratorConfig{
			Channels: keys,
			Timed:    keys,
			Bounds:   (10 * telem.SecondTS).Range(100 * telem.SecondTS),
		})))
		Expect(iter.SeekFirst(ctx)).To(BeTrue())
		n, out := 0, make(map[cesium.ChannelKey][]int64, len(keys))
		Expect(iter.NextChunks(ctx, telem.TimeSpanMax, func(fr cesium.Frame) error {
			defer GinkgoRecover()
			stamps := make(map[telem.Alignment][]int64)
			for key, s := range fr.Entries() {
				if s.DataType != telem.TimestampT {
					out[key] = append(out[key], s.Unmarshal[int64]()...)
					continue
				}
				for i, v := range s.Unmarshal[int64]() {
					at := s.Alignment.AddSamples(uint32(i))
					stamps[at] = append(stamps[at], v)
				}
			}
			for key, s := range fr.Entries() {
				if s.DataType == telem.TimestampT {
					continue
				}
				for i, v := range s.Unmarshal[int64]() {
					Expect(stamps[s.Alignment.AddSamples(uint32(i))]).To(
						ContainElement(v*int64(telem.Second)),
						"the stamp of sample %d of key %d", v, key,
					)
				}
			}
			if n++; n == 1 && between != nil {
				between()
			}
			return nil
		})).To(BeTrue())
		Expect(iter.Error()).To(Succeed())
		return out, n
	}

	It("Should read on the samples of a clock after a delete cuts another clock", func(
		ctx SpecContext,
	) {
		open(ctx, 6)
		store(ctx, 10, 10, x, a)
		store(ctx, 10, 10, y, b)
		got, _ := chunks(ctx, func() {
			cut(ctx, 13, 16, y, b)
			store(ctx, 20, 10, x, a)
			store(ctx, 20, 10, y, b)
		}, a, b)
		Expect(got).To(Equal(map[cesium.ChannelKey][]int64{
			a: seconds(10, 30),
			b: seconds(10, 20),
		}))
	})

	It("Should read one state of two channels on a clock when a delete cuts another "+
		"clock of one of them", func(ctx SpecContext) {
		open(ctx, 9)
		store(ctx, 10, 10, x, a, c)
		store(ctx, 20, 10, y, a, b)
		got, _ := chunks(ctx, func() {
			cut(ctx, 23, 26, y, a, b)
			store(ctx, 40, 5, x, a, c)
		}, a, b, c)
		Expect(got).To(Equal(map[cesium.ChannelKey][]int64{
			a: seconds(10, 30),
			b: seconds(20, 30),
			c: seconds(10, 20),
		}))
	})

	It("Should keep the last load of a channel that moves to a clock which a delete "+
		"then cuts", func(ctx SpecContext) {
		open(ctx, 6)
		store(ctx, 10, 10, x, a)
		store(ctx, 10, 10, y, b)
		got, _ := chunks(ctx, func() {
			store(ctx, 20, 5, y, a, b)
			cut(ctx, 21, 23, y, a, b)
		}, a, b)
		Expect(got).To(Equal(map[cesium.ChannelKey][]int64{
			a: seconds(10, 20),
			b: seconds(10, 20),
		}))
	})

	It("Should read two channels that move to one clock with its stamps", func(
		ctx SpecContext,
	) {
		open(ctx, 6)
		store(ctx, 10, 10, x, a)
		store(ctx, 10, 10, y, b)
		got, _ := chunks(ctx, func() { store(ctx, 20, 5, z, a, b) }, a, b)
		Expect(got).To(Equal(map[cesium.ChannelKey][]int64{
			a: seconds(10, 25),
			b: seconds(10, 25),
		}))
	})

	It("Should share the size of a chunk between the clocks of each channel", func(
		ctx SpecContext,
	) {
		open(ctx, 30)
		keys := make([]cesium.ChannelKey, 10)
		for i := range keys {
			keys[i] = cesium.ChannelKey(100 + i)
			store(ctx, 10, 12, cesium.ChannelKey(200+i), keys[i])
		}
		got, n := chunks(ctx, nil, keys...)
		Expect(n).To(Equal(4))
		for _, key := range keys {
			Expect(got[key]).To(Equal(seconds(10, 22)))
		}
	})
})
