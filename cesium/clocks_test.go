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
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// clockedSeries is a series of a read, and the clock that timed it.
type clockedSeries struct {
	clock uint32
	tr    telem.TimeRange
	data  []byte
}

var _ = Describe("Reads of a key on two clocks", func() {
	var (
		db      *cesium.DB
		a, b, d cesium.ChannelKey
		writeOn = func(
			ctx SpecContext,
			clock cesium.ChannelKey,
			start telem.TimeStamp,
			values ...int64,
		) {
			GinkgoHelper()
			keys := []cesium.ChannelKey{clock, d}
			stamps := make([]telem.TimeStamp, len(values))
			for i := range values {
				stamps[i] = (start + telem.TimeStamp(i)) * telem.SecondTS
			}
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: keys,
				Clock:    clock,
				Start:    stamps[0],
			}))
			MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
				telem.NewSeriesV(stamps...),
				telem.NewSeriesV(values...),
			}), nil))
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Close()).To(Succeed())
		}
		readAll = func(iter *cesium.Iterator) []clockedSeries {
			GinkgoHelper()
			var got []clockedSeries
			for iter.SeekFirst(); iter.Next(cesium.AutoSpan); {
				for _, s := range iter.Value().Get(d).Series {
					got = append(got, clockedSeries{s.Clock, s.TimeRange, s.Data})
				}
			}
			Expect(iter.Error()).To(Succeed())
			return got
		}
		on = func(clock cesium.ChannelKey, start telem.TimeStamp, values ...int64) clockedSeries {
			return clockedSeries{
				clock: clock,
				tr: (start * telem.SecondTS).Range(
					(start+telem.TimeStamp(len(values)-1))*telem.SecondTS + 1,
				),
				data: telem.NewSeriesV(values...).Data,
			}
		}
	)

	BeforeEach(func(ctx SpecContext) {
		db = mustOpenDBOnFS(ctx, xfs.NewMem(), cesium.WithPointerLog())
		a, b, d = GenerateChannelKey(), GenerateChannelKey(), GenerateChannelKey()
		Expect(db.CreateChannel(
			ctx,
			cesium.Channel{Key: a, IsIndex: true, DataType: telem.TimestampT},
			cesium.Channel{Key: b, IsIndex: true, DataType: telem.TimestampT},
			cesium.Channel{Key: d, Index: a, DataType: telem.Int64T},
		)).To(Succeed())
	})

	It("Should take the stamps of each segment from its clock, with a second load "+
		"at the first seek", func(ctx SpecContext) {
		writeOn(ctx, a, 10, 1, 2)
		writeOn(ctx, b, 20, 3, 4)
		iter := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
			Bounds:   telem.TimeRangeMax,
			Channels: []cesium.ChannelKey{d},
		}))
		Expect(
			readAll(iter),
		).To(Equal([]clockedSeries{on(a, 10, 1, 2), on(b, 20, 3, 4)}))
		Expect(iter.Close()).To(Succeed())
	})

	It("Should load a clock that a key names after the read loaded", func(
		ctx SpecContext,
	) {
		writeOn(ctx, a, 10, 1, 2)
		iter := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
			Bounds:   telem.TimeRangeMax,
			Channels: []cesium.ChannelKey{d},
		}))
		Expect(readAll(iter)).To(Equal([]clockedSeries{on(a, 10, 1, 2)}))
		writeOn(ctx, b, 20, 3, 4)
		Expect(
			readAll(iter),
		).To(Equal([]clockedSeries{on(a, 10, 1, 2), on(b, 20, 3, 4)}))
		writeOn(ctx, a, 30, 5)
		Expect(readAll(iter)).To(Equal([]clockedSeries{
			on(a, 10, 1, 2), on(b, 20, 3, 4), on(a, 30, 5),
		}))
		Expect(iter.Close()).To(Succeed())
	})

	It("Should keep the last Channels of a read when a delete cuts the stamps of its "+
		"second clock", func(ctx SpecContext) {
		writeOn(ctx, a, 10, 1, 2)
		writeOn(ctx, b, 20, 3, 4)
		iter := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
			Bounds:   telem.TimeRangeMax,
			Channels: []cesium.ChannelKey{d},
		}))
		before := readAll(iter)
		Expect(before).To(Equal([]clockedSeries{on(a, 10, 1, 2), on(b, 20, 3, 4)}))
		Expect(db.DeleteTimeRange(
			ctx,
			[]cesium.ChannelKey{b, d},
			(20 * telem.SecondTS).Range(22*telem.SecondTS),
		)).To(Succeed())
		writeOn(ctx, a, 30, 5)
		Expect(readAll(iter)).To(Equal(before))
		Expect(iter.Close()).To(Succeed())
	})
})
