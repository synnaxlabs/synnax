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
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/x/invariants"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Writer Commit with a skip", func() {
	It(
		"Should commit every data channel that skip does not name",
		func(ctx SpecContext) {
			db := mustOpenDBOnFS(ctx, xfs.NewMem())
			// Each round has a new group, so the order of its data channels is new.
			for round := range 4 {
				index := GenerateChannelKey()
				data := make([]cesium.ChannelKey, 8)
				channels := make([]cesium.Channel, 0, 1+len(data))
				channels = append(channels, cesium.Channel{
					Key:      index,
					IsIndex:  true,
					DataType: telem.TimestampT,
				})
				for i := range data {
					data[i] = GenerateChannelKey()
					channels = append(channels, cesium.Channel{
						Key:      data[i],
						Index:    index,
						DataType: telem.Int64T,
					})
				}
				Expect(db.CreateChannel(ctx, channels...)).To(Succeed())
				w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
					Channels: append([]cesium.ChannelKey{index}, data...),
					Start:    10 * telem.SecondTS,
					Clock:    index,
				}))
				series := make([]telem.Series, 0, 1+len(data))
				series = append(series, telem.NewSeriesSecondsTSV(10, 11, 12, 13))
				for range data {
					series = append(series, telem.NewSeriesV[int64](1, 2, 3, 4))
				}
				mustWrite(ctx, w, telem.MultiFrame(
					append([]cesium.ChannelKey{index}, data...),
					series,
				))

				skipped := data[0]
				end, refused := MustSucceed2(w.Commit(
					ctx,
					func(k cesium.ChannelKey) bool { return k == skipped },
				))
				Expect(refused).To(BeTrue())
				Expect(end).To(BeZero())
				Expect(MustSucceed(db.Read(ctx, telem.TimeRangeMax, skipped)).Count()).
					To(BeZero())
				for _, k := range data[1:] {
					fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, k))
					Expect(fr.Count()).To(Equal(1), "round %d, channel %d", round, k)
				}
				Expect(w.Close()).To(Succeed())
			}
		},
	)
})

var _ = Describe("Writer Commit of named indexes", func() {
	It(
		"Should commit only when it names the clock of the writer, or names no index",
		func(ctx SpecContext) {
			db := mustOpenDBOnFS(ctx, xfs.NewMem())
			var (
				idx   = GenerateChannelKey()
				data  = GenerateChannelKey()
				other = GenerateChannelKey()
			)
			Expect(db.CreateChannel(
				ctx,
				cesium.Channel{Key: idx, IsIndex: true, DataType: telem.TimestampT},
				cesium.Channel{Key: data, Index: idx, DataType: telem.Int64T},
				cesium.Channel{Key: other, IsIndex: true, DataType: telem.TimestampT},
			)).To(Succeed())
			keys := []cesium.ChannelKey{idx, data}
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: keys,
				Clock:    idx,
				Start:    10 * telem.SecondTS,
			}))
			frame := func(seconds ...telem.TimeStamp) cesium.Frame {
				values := make([]int64, len(seconds))
				for i, s := range seconds {
					values[i] = int64(s)
				}
				return telem.MultiFrame(keys, []telem.Series{
					telem.NewSeriesSecondsTSV(seconds...),
					telem.NewSeriesV(values...),
				})
			}
			visible := func() int64 {
				GinkgoHelper()
				return MustSucceed(
					db.Read(ctx, telem.TimeRangeMax, data),
				).Get(data).
					Len()
			}
			mustWrite(ctx, w, frame(10, 11))
			end, skipped := MustSucceed2(w.Commit(ctx, nil, other))
			Expect(skipped).To(BeFalse())
			Expect(end).To(Equal(telem.TimeStampMin))
			Expect(visible()).To(BeZero())
			Expect(w.Commit(ctx, nil, idx)).To(Equal(11*telem.SecondTS + 1))
			Expect(visible()).To(Equal(int64(2)))
			mustWrite(ctx, w, frame(12))
			Expect(w.Commit(ctx, nil)).To(Equal(12*telem.SecondTS + 1))
			Expect(visible()).To(Equal(int64(3)))
			Expect(w.Close()).To(Succeed())
		},
	)
})

var _ = Describe("Writer Commit after a write with a skip", func() {
	var (
		db          *cesium.DB
		index, data cesium.ChannelKey
		w           *cesium.Writer
	)
	frameAt := func(second telem.TimeStamp) cesium.Frame {
		return telem.MultiFrame([]cesium.ChannelKey{index, data}, []telem.Series{
			telem.NewSeriesSecondsTSV(second),
			telem.NewSeriesV(int64(second)),
		})
	}
	skipIndex := func(k cesium.ChannelKey) bool { return k == index }
	stored := func(ctx SpecContext) int64 {
		GinkgoHelper()
		return MustSucceed(db.Read(ctx, telem.TimeRangeMax, data)).Get(data).Len()
	}
	BeforeEach(func(ctx SpecContext) {
		db = mustOpenDBOnFS(ctx, xfs.NewMem())
		index, data = GenerateChannelKey(), GenerateChannelKey()
		Expect(db.CreateChannel(
			ctx,
			cesium.Channel{Key: index, IsIndex: true, DataType: telem.TimestampT},
			cesium.Channel{Key: data, Index: index, DataType: telem.Int64T},
		)).To(Succeed())
		w = MustOpen(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: []cesium.ChannelKey{index, data},
			Clock:    index,
			Start:    10 * telem.SecondTS,
		}))
		mustWrite(ctx, w, frameAt(10))
		Expect(mustCommit(ctx, w)).To(Equal(10*telem.SecondTS + 1))
	})
	It(
		"Should commit nothing, then commit the samples on the next commit",
		func(ctx SpecContext) {
			mustWrite(ctx, w, frameAt(11))
			_, skipped := MustSucceed2(w.Write(ctx, frameAt(12), skipIndex))
			Expect(skipped).To(BeTrue())
			Expect(mustCommit(ctx, w)).To(Equal(10*telem.SecondTS + 1))
			Expect(stored(ctx)).To(Equal(int64(1)))
			Expect(mustCommit(ctx, w)).To(Equal(11*telem.SecondTS + 1))
			Expect(stored(ctx)).To(Equal(int64(2)))
		},
	)
	It("Should commit at once when a later write lands", func(ctx SpecContext) {
		_, skipped := MustSucceed2(w.Write(ctx, frameAt(11), skipIndex))
		Expect(skipped).To(BeTrue())
		mustWrite(ctx, w, frameAt(12))
		Expect(mustCommit(ctx, w)).To(Equal(12*telem.SecondTS + 1))
		Expect(stored(ctx)).To(Equal(int64(2)))
	})
	It(
		"Should leave the held samples that another writer committed with later "+
			"samples",
		func(ctx SpecContext) {
			mustWrite(ctx, w, frameAt(11))
			_, skipped := MustSucceed2(w.Write(ctx, frameAt(12), skipIndex))
			Expect(skipped).To(BeTrue())
			other := MustOpen(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: []cesium.ChannelKey{index, data},
				Clock:    index,
				Start:    13 * telem.SecondTS,
			}))
			mustWrite(ctx, other, frameAt(13))
			Expect(mustCommit(ctx, other)).To(Equal(13*telem.SecondTS + 1))
			Expect(stored(ctx)).To(Equal(int64(3)))
			Expect(mustCommit(ctx, w)).To(Equal(10*telem.SecondTS + 1))
			Expect(mustCommit(ctx, w)).To(Equal(10*telem.SecondTS + 1))
			mustWrite(ctx, w, frameAt(14))
			Expect(mustCommit(ctx, w)).To(Equal(14*telem.SecondTS + 1))
			Expect(stored(ctx)).To(Equal(int64(4)))
		},
	)
	It(
		"Should answer the last commit end for the held stamps of an index only group "+
			"that another writer committed",
		func(ctx SpecContext) {
			stamps := func(second telem.TimeStamp) cesium.Frame {
				return telem.UnaryFrame(index, telem.NewSeriesSecondsTSV(second))
			}
			iw := MustOpen(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: []cesium.ChannelKey{index},
				Clock:    index,
				Start:    11 * telem.SecondTS,
			}))
			mustWrite(ctx, iw, stamps(11))
			_, skipped := MustSucceed2(iw.Write(ctx, stamps(12), skipIndex))
			Expect(skipped).To(BeTrue())
			mustWrite(ctx, w, frameAt(13))
			Expect(mustCommit(ctx, w)).To(Equal(13*telem.SecondTS + 1))
			Expect(mustCommit(ctx, iw)).To(Equal(11 * telem.SecondTS))
			Expect(mustCommit(ctx, iw)).To(Equal(11 * telem.SecondTS))
			mustWrite(ctx, iw, stamps(14))
			Expect(mustCommit(ctx, iw)).To(Equal(14*telem.SecondTS + 1))
		},
	)
})

var _ = Describe("Writer Write with a skip", func() {
	var (
		w           *cesium.Writer
		fr          cesium.Frame
		index, data cesium.ChannelKey
		skipAll     = func(cesium.ChannelKey) bool { return true }
	)
	BeforeEach(func(ctx SpecContext) {
		db := mustOpenDBOnFS(ctx, xfs.NewMem())
		index, data = GenerateChannelKey(), GenerateChannelKey()
		Expect(db.CreateChannel(
			ctx,
			cesium.Channel{
				Key:      index,
				IsIndex:  true,
				DataType: telem.TimestampT,
			},
			cesium.Channel{
				Key:      data,
				Index:    index,
				DataType: telem.Int64T,
			},
		)).To(Succeed())
		w = MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: []cesium.ChannelKey{index, data},
			Clock:    index,
			Start:    10 * telem.SecondTS,
		}))
		fr = telem.MultiFrame([]cesium.ChannelKey{index, data}, []telem.Series{
			telem.NewSeriesSecondsTSV(10, 11),
			telem.NewSeriesV[int64](1, 2),
		})
	})
	It("Should allocate nothing for a write that skips every channel", func(
		ctx SpecContext,
	) {
		var (
			skipped bool
			err     error
		)
		allocs := testing.AllocsPerRun(100, func() {
			_, skipped, err = w.Write(ctx, fr, skipAll)
		})
		Expect(err).ToNot(HaveOccurred())
		Expect(skipped).To(BeTrue())
		// A test build reads the ID of the goroutine that runs skip from a stack trace
		// on the heap, once for each call.
		want := 0.0
		if invariants.Enabled {
			want = 1
		}
		Expect(allocs).To(Equal(want))
		Expect(w.Close()).To(Succeed())
	})
	It(
		"Should skip no channel of a write after a write that skipped every channel",
		func(
			ctx SpecContext,
		) {
			_, skipped := MustSucceed2(w.Write(ctx, fr, skipAll))
			Expect(skipped).To(BeTrue())
			written, skipped := MustSucceed2(w.Write(ctx, fr, nil))
			Expect(skipped).To(BeFalse())
			Expect(written.KeysSlice()).To(ConsistOf(index, data))
			Expect(w.Close()).To(Succeed())
		},
	)
})
