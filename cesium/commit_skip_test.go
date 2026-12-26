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
	"github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/x/invariants"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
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
				channels := make([]testutil.Channel, 0, 1+len(data))
				channels = append(channels, testutil.Channel{
					Key:      index,
					IsIndex:  true,
					DataType: telem.TimestampT,
				})
				for i := range data {
					data[i] = GenerateChannelKey()
					channels = append(channels, testutil.Channel{
						Key:      data[i],
						Index:    index,
						DataType: telem.Int64T,
					})
				}
				w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
					Types:    testutil.Types(channels...),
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
				Expect(end).To(Equal(13*telem.SecondTS + 1))
				Expect(MustSucceed(db.Read(ctx, telem.TimeRangeMax, skipped)).Count()).
					To(BeZero())
				for _, k := range data[1:] {
					fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, k))
					Expect(fr.Count()).To(Equal(1), "round %d, channel %d", round, k)
				}
				Expect(w.Close(ctx)).To(Succeed())
			}
		},
	)
})

var _ = Describe("Writer Commit with control after a commit with a skip", func() {
	DescribeTable(
		"Should store the samples of each channel that an earlier commit skipped",
		func(ctx SpecContext, dataAlone bool) {
			db := mustOpenDBOnFS(ctx, xfs.NewMem())
			index := GenerateChannelKey()
			held, other := GenerateChannelKey(), GenerateChannelKey()
			chs := []testutil.Channel{
				{Key: index, IsIndex: true, DataType: telem.TimestampT},
				{Key: held, Index: index, DataType: telem.Int64T},
				{Key: other, Index: index, DataType: telem.Int64T},
			}
			keys := []cesium.ChannelKey{held, other}
			if dataAlone {
				iw := MustOpenContext(db.OpenWriter(ctx, cesium.WriterConfig{
					Types:    testutil.Types(chs...),
					Channels: []cesium.ChannelKey{index},
					Clock:    index,
					Start:    10 * telem.SecondTS,
				}))
				mustWrite(ctx, iw, telem.UnaryFrame(
					index,
					telem.NewSeriesSecondsTSV(10, 11, 12, 13),
				))
				Expect(mustCommit(ctx, iw)).To(Equal(13*telem.SecondTS + 1))
				Expect(iw.Close(ctx)).To(Succeed())
			} else {
				keys = append(keys, index)
			}
			w := MustOpenContext(db.OpenWriter(ctx, cesium.WriterConfig{
				Types:    testutil.Types(chs...),
				Channels: keys,
				Clock:    index,
				Start:    10 * telem.SecondTS,
			}))
			frame := func(first int64) cesium.Frame {
				series := []telem.Series{
					telem.NewSeriesV(first, first+1),
					telem.NewSeriesV(first, first+1),
				}
				if !dataAlone {
					series = append(series, telem.NewSeriesSecondsTSV(
						telem.TimeStamp(9+first),
						telem.TimeStamp(10+first),
					))
				}
				return telem.MultiFrame(keys, series)
			}
			mustWrite(ctx, w, frame(1))
			_, skipped := MustSucceed2(w.Commit(ctx, set.New(other).Contains))
			Expect(skipped).To(BeTrue())
			mustWrite(ctx, w, frame(3))
			_, skipped = MustSucceed2(w.Commit(ctx, set.New(held).Contains))
			Expect(skipped).To(BeTrue())
			Expect(mustCommit(ctx, w)).To(Equal(13*telem.SecondTS + 1))
			for _, key := range []cesium.ChannelKey{held, other} {
				s := MustSucceed(db.Read(ctx, telem.TimeRangeMax, key)).Get(key)
				Expect(DataOf(s)).To(Equal(telem.NewSeriesV[int64](1, 2, 3, 4).Data))
				Expect(TimeRangeOf(s)).
					To(Equal((10 * telem.SecondTS).Range(13*telem.SecondTS + 1)))
			}
		},
		Entry("of a writer of the clock", false),
		Entry("of a writer of data alone", true),
	)

	It(
		"Should ask skip at a commit with no new samples only for the channels whose "+
			"samples a skip held back",
		func(ctx SpecContext) {
			db := mustOpenDBOnFS(ctx, xfs.NewMem())
			index := GenerateChannelKey()
			held, other := GenerateChannelKey(), GenerateChannelKey()
			chs := []testutil.Channel{
				{Key: index, IsIndex: true, DataType: telem.TimestampT},
				{Key: held, Index: index, DataType: telem.Int64T},
				{Key: other, Index: index, DataType: telem.Int64T},
			}
			keys := []cesium.ChannelKey{index, held, other}
			w := MustOpenContext(db.OpenWriter(ctx, cesium.WriterConfig{
				Types:    testutil.Types(chs...),
				Channels: keys,
				Clock:    index,
				Start:    10 * telem.SecondTS,
			}))
			mustWrite(ctx, w, telem.MultiFrame(keys, []telem.Series{
				telem.NewSeriesSecondsTSV(10, 11),
				telem.NewSeriesV[int64](1, 2),
				telem.NewSeriesV[int64](1, 2),
			}))
			end, skipped := MustSucceed2(w.Commit(ctx, set.New(held).Contains))
			Expect(end).To(Equal(11*telem.SecondTS + 1))
			Expect(skipped).To(BeTrue())
			var asked []cesium.ChannelKey
			end, skipped = MustSucceed2(w.Commit(ctx, func(k cesium.ChannelKey) bool {
				asked = append(asked, k)
				return k == other
			}))
			Expect(end).To(Equal(11*telem.SecondTS + 1))
			Expect(skipped).To(BeFalse())
			Expect(asked).To(HaveEach(held))
			for _, key := range []cesium.ChannelKey{held, other} {
				s := MustSucceed(db.Read(ctx, telem.TimeRangeMax, key)).Get(key)
				Expect(DataOf(s)).To(Equal(telem.NewSeriesV[int64](1, 2).Data))
				Expect(TimeRangeOf(s)).
					To(Equal((10 * telem.SecondTS).Range(11*telem.SecondTS + 1)))
			}
		},
	)

	It(
		"Should store the samples of a write that skipped a channel with the samples "+
			"that a commit held back",
		func(ctx SpecContext) {
			db := mustOpenDBOnFS(ctx, xfs.NewMem())
			index, held := GenerateChannelKey(), GenerateChannelKey()
			other, third := GenerateChannelKey(), GenerateChannelKey()
			chs := []testutil.Channel{
				{Key: index, IsIndex: true, DataType: telem.TimestampT},
				{Key: held, Index: index, DataType: telem.Int64T},
				{Key: other, Index: index, DataType: telem.Int64T},
				{Key: third, Index: index, DataType: telem.Int64T},
			}
			keys := []cesium.ChannelKey{index, held, other, third}
			w := MustOpenContext(db.OpenWriter(ctx, cesium.WriterConfig{
				Types:    testutil.Types(chs...),
				Channels: keys,
				Clock:    index,
				Start:    10 * telem.SecondTS,
			}))
			frame := func(first int64) cesium.Frame {
				return telem.MultiFrame(keys, []telem.Series{
					telem.NewSeriesSecondsTSV(
						telem.TimeStamp(9+first),
						telem.TimeStamp(10+first),
					),
					telem.NewSeriesV(first, first+1),
					telem.NewSeriesV(first, first+1),
					telem.NewSeriesV(first, first+1),
				})
			}
			mustWrite(ctx, w, frame(1))
			_, skipped := MustSucceed2(w.Commit(ctx, set.New(held).Contains))
			Expect(skipped).To(BeTrue())
			_, skipped = MustSucceed2(w.Write(ctx, frame(3), set.New(other).Contains))
			Expect(skipped).To(BeTrue())
			Expect(mustCommit(ctx, w)).To(Equal(13*telem.SecondTS + 1))
			_, skipped = MustSucceed2(w.Commit(ctx, set.New(index).Contains))
			Expect(skipped).To(BeFalse())
			end, skipped := MustSucceed2(w.Commit(ctx, set.New(other).Contains))
			Expect(skipped).To(BeFalse())
			Expect(end).To(Equal(13*telem.SecondTS + 1))
			for _, key := range []cesium.ChannelKey{held, third} {
				s := MustSucceed(db.Read(ctx, telem.TimeRangeMax, key)).Get(key)
				Expect(DataOf(s)).To(Equal(telem.NewSeriesV[int64](1, 2, 3, 4).Data))
			}
			s := MustSucceed(db.Read(ctx, telem.TimeRangeMax, other)).Get(other)
			Expect(DataOf(s)).To(Equal(telem.NewSeriesV[int64](1, 2).Data))
			Expect(TimeRangeOf(s)).
				To(Equal((10 * telem.SecondTS).Range(11*telem.SecondTS + 1)))
		},
	)

	It(
		"Should store the samples before a write that skipped every data channel with "+
			"the samples that a commit held back, for a writer of data alone",
		func(ctx SpecContext) {
			db := mustOpenDBOnFS(ctx, xfs.NewMem())
			index := GenerateChannelKey()
			held, other := GenerateChannelKey(), GenerateChannelKey()
			chs := []testutil.Channel{
				{Key: index, IsIndex: true, DataType: telem.TimestampT},
				{Key: held, Index: index, DataType: telem.Int64T},
				{Key: other, Index: index, DataType: telem.Int64T},
			}
			iw := MustOpenContext(db.OpenWriter(ctx, cesium.WriterConfig{
				Types:    testutil.Types(chs...),
				Channels: []cesium.ChannelKey{index},
				Clock:    index,
				Start:    10 * telem.SecondTS,
			}))
			mustWrite(ctx, iw, telem.UnaryFrame(
				index,
				telem.NewSeriesSecondsTSV(10, 11, 12, 13),
			))
			Expect(mustCommit(ctx, iw)).To(Equal(13*telem.SecondTS + 1))
			Expect(iw.Close(ctx)).To(Succeed())
			keys := []cesium.ChannelKey{held, other}
			w := MustOpenContext(db.OpenWriter(ctx, cesium.WriterConfig{
				Types:    testutil.Types(chs...),
				Channels: keys,
				Clock:    index,
				Start:    10 * telem.SecondTS,
			}))
			frame := func(values ...int64) cesium.Frame {
				return telem.MultiFrame(keys, []telem.Series{
					telem.NewSeriesV(values...),
					telem.NewSeriesV(values...),
				})
			}
			mustWrite(ctx, w, frame(1, 2))
			_, skipped := MustSucceed2(w.Commit(ctx, set.New(held).Contains))
			Expect(skipped).To(BeTrue())
			mustWrite(ctx, w, frame(3))
			_, skipped = MustSucceed2(w.Write(ctx, frame(4), set.New(keys...).Contains))
			Expect(skipped).To(BeTrue())
			Expect(mustCommit(ctx, w)).To(Equal(11*telem.SecondTS + 1))
			Expect(mustCommit(ctx, w)).To(Equal(12*telem.SecondTS + 1))
			for _, key := range keys {
				s := MustSucceed(db.Read(ctx, telem.TimeRangeMax, key)).Get(key)
				Expect(DataOf(s)).To(Equal(telem.NewSeriesV[int64](1, 2, 3).Data))
				Expect(TimeRangeOf(s)).
					To(Equal((10 * telem.SecondTS).Range(12*telem.SecondTS + 1)))
			}
		},
	)

	It(
		"Should report the skip at each commit while it holds, and store the samples "+
			"at the first commit with control",
		func(ctx SpecContext) {
			db := mustOpenDBOnFS(ctx, xfs.NewMem())
			index := GenerateChannelKey()
			held, other := GenerateChannelKey(), GenerateChannelKey()
			chs := []testutil.Channel{
				{Key: index, IsIndex: true, DataType: telem.TimestampT},
				{Key: held, Index: index, DataType: telem.Int64T},
				{Key: other, Index: index, DataType: telem.Int64T},
			}
			keys := []cesium.ChannelKey{index, held, other}
			w := MustOpenContext(db.OpenWriter(ctx, cesium.WriterConfig{
				Types:    testutil.Types(chs...),
				Channels: keys,
				Clock:    index,
				Start:    10 * telem.SecondTS,
			}))
			mustWrite(ctx, w, telem.MultiFrame(keys, []telem.Series{
				telem.NewSeriesSecondsTSV(10, 11),
				telem.NewSeriesV[int64](1, 2),
				telem.NewSeriesV[int64](1, 2),
			}))
			for range 3 {
				end, skipped := MustSucceed2(w.Commit(ctx, set.New(held).Contains))
				Expect(end).To(Equal(11*telem.SecondTS + 1))
				Expect(skipped).To(BeTrue())
			}
			Expect(MustSucceed(db.Read(ctx, telem.TimeRangeMax, held)).Get(held).Len()).
				To(BeZero())
			Expect(mustCommit(ctx, w)).To(Equal(11*telem.SecondTS + 1))
			for _, key := range []cesium.ChannelKey{held, other} {
				s := MustSucceed(db.Read(ctx, telem.TimeRangeMax, key)).Get(key)
				Expect(DataOf(s)).To(Equal(telem.NewSeriesV[int64](1, 2).Data))
				Expect(TimeRangeOf(s)).
					To(Equal((10 * telem.SecondTS).Range(11*telem.SecondTS + 1)))
			}
		},
	)

	It(
		"Should store at the next commit each channel that a later write did not "+
			"skip while a skip holds samples back, and the channel that it skipped "+
			"through the stamp of its own last sample",
		func(ctx SpecContext) {
			db := mustOpenDBOnFS(ctx, xfs.NewMem())
			index := GenerateChannelKey()
			held, other := GenerateChannelKey(), GenerateChannelKey()
			chs := []testutil.Channel{
				{Key: index, IsIndex: true, DataType: telem.TimestampT},
				{Key: held, Index: index, DataType: telem.Int64T},
				{Key: other, Index: index, DataType: telem.Int64T},
			}
			keys := []cesium.ChannelKey{index, held, other}
			w := MustOpenContext(db.OpenWriter(ctx, cesium.WriterConfig{
				Types:    testutil.Types(chs...),
				Channels: keys,
				Clock:    index,
				Start:    10 * telem.SecondTS,
			}))
			frame := func(first int64) cesium.Frame {
				return telem.MultiFrame(keys, []telem.Series{
					telem.NewSeriesSecondsTSV(
						telem.TimeStamp(9+first),
						telem.TimeStamp(10+first),
					),
					telem.NewSeriesV(first, first+1),
					telem.NewSeriesV(first, first+1),
				})
			}
			mustWrite(ctx, w, frame(1))
			_, skipped := MustSucceed2(w.Commit(ctx, set.New(held).Contains))
			Expect(skipped).To(BeTrue())
			mustWrite(ctx, w, frame(3))
			_, skipped = MustSucceed2(w.Write(ctx, frame(5), set.New(other).Contains))
			Expect(skipped).To(BeTrue())
			Expect(mustCommit(ctx, w)).To(Equal(15*telem.SecondTS + 1))
			s := MustSucceed(db.Read(ctx, telem.TimeRangeMax, held)).Get(held)
			Expect(DataOf(s)).To(Equal(telem.NewSeriesV[int64](1, 2, 3, 4, 5, 6).Data))
			Expect(TimeRangeOf(s)).
				To(Equal((10 * telem.SecondTS).Range(15*telem.SecondTS + 1)))
			s = MustSucceed(db.Read(ctx, telem.TimeRangeMax, other)).Get(other)
			Expect(DataOf(s)).To(Equal(telem.NewSeriesV[int64](1, 2, 3, 4).Data))
			Expect(TimeRangeOf(s)).
				To(Equal((10 * telem.SecondTS).Range(13*telem.SecondTS + 1)))
		},
	)

	It(
		"Should store the held samples of a channel that a later write skips through "+
			"the stamp of their own last sample, and the other channels through the "+
			"end of the next commit",
		func(ctx SpecContext) {
			db := mustOpenDBOnFS(ctx, xfs.NewMem())
			index := GenerateChannelKey()
			held, other := GenerateChannelKey(), GenerateChannelKey()
			chs := []testutil.Channel{
				{Key: index, IsIndex: true, DataType: telem.TimestampT},
				{Key: held, Index: index, DataType: telem.Int64T},
				{Key: other, Index: index, DataType: telem.Int64T},
			}
			keys := []cesium.ChannelKey{index, held, other}
			w := MustOpenContext(db.OpenWriter(ctx, cesium.WriterConfig{
				Types:    testutil.Types(chs...),
				Channels: keys,
				Clock:    index,
				Start:    10 * telem.SecondTS,
			}))
			frame := func(first int64) cesium.Frame {
				return telem.MultiFrame(keys, []telem.Series{
					telem.NewSeriesSecondsTSV(
						telem.TimeStamp(9+first),
						telem.TimeStamp(10+first),
					),
					telem.NewSeriesV(first, first+1),
					telem.NewSeriesV(first, first+1),
				})
			}
			mustWrite(ctx, w, frame(1))
			_, skipped := MustSucceed2(w.Commit(ctx, set.New(held).Contains))
			Expect(skipped).To(BeTrue())
			_, skipped = MustSucceed2(w.Write(ctx, frame(3), set.New(held).Contains))
			Expect(skipped).To(BeTrue())
			Expect(mustCommit(ctx, w)).To(Equal(13*telem.SecondTS + 1))
			s := MustSucceed(db.Read(ctx, telem.TimeRangeMax, held)).Get(held)
			Expect(DataOf(s)).To(Equal(telem.NewSeriesV[int64](1, 2).Data))
			Expect(TimeRangeOf(s)).
				To(Equal((10 * telem.SecondTS).Range(11*telem.SecondTS + 1)))
			s = MustSucceed(db.Read(ctx, telem.TimeRangeMax, other)).Get(other)
			Expect(DataOf(s)).To(Equal(telem.NewSeriesV[int64](1, 2, 3, 4).Data))
			Expect(TimeRangeOf(s)).
				To(Equal((10 * telem.SecondTS).Range(13*telem.SecondTS + 1)))
		},
	)
})

var _ = Describe("Writer Commit after a write with a skip", func() {
	var (
		db          *cesium.DB
		index, data cesium.ChannelKey
		w           *cesium.Writer
		chs         []testutil.Channel
	)
	BeforeEach(func() {
		DeferCleanup(func() { db, w = nil, nil })
	})
	frameAt := func(second telem.TimeStamp) cesium.Frame {
		return telem.MultiFrame([]cesium.ChannelKey{index, data}, []telem.Series{
			telem.NewSeriesSecondsTSV(second),
			telem.NewSeriesV(int64(second)),
		})
	}
	stamps := func(second telem.TimeStamp) cesium.Frame {
		return telem.UnaryFrame(index, telem.NewSeriesSecondsTSV(second))
	}
	skipIndex := func(k cesium.ChannelKey) bool { return k == index }
	stored := func(ctx SpecContext) int64 {
		GinkgoHelper()
		return MustSucceed(db.Read(ctx, telem.TimeRangeMax, data)).Get(data).Len()
	}
	openIndex := func(ctx SpecContext, start telem.TimeStamp) *cesium.Writer {
		GinkgoHelper()
		return MustOpenContext(db.OpenWriter(ctx, cesium.WriterConfig{
			Types:    testutil.Types(chs...),
			Channels: []cesium.ChannelKey{index},
			Clock:    index,
			Start:    start * telem.SecondTS,
		}))
	}
	BeforeEach(func(ctx SpecContext) {
		db = mustOpenDBOnFS(ctx, xfs.NewMem())
		index, data = GenerateChannelKey(), GenerateChannelKey()
		chs = withIndex(index, data, telem.Int64T)
		w = MustOpenContext(db.OpenWriter(ctx, cesium.WriterConfig{
			Types:    testutil.Types(chs...),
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
		"Should commit nothing in an index only group, then commit its stamps on the "+
			"next commit",
		func(ctx SpecContext) {
			Expect(w.Close(ctx)).To(Succeed())
			iw := openIndex(ctx, 11)
			mustWrite(ctx, iw, stamps(11))
			_, skipped := MustSucceed2(iw.Write(ctx, stamps(12), skipIndex))
			Expect(skipped).To(BeTrue())
			Expect(mustCommit(ctx, iw)).To(Equal(11 * telem.SecondTS))
			Expect(mustCommit(ctx, iw)).To(Equal(11*telem.SecondTS + 1))
		},
	)
})

var _ = Describe("Writer Commit after a write that lands in no channel", func() {
	for fsName, openFS := range FileSystems {
		Context("FS: "+fsName, func() {
			var (
				db    *cesium.DB
				w     *cesium.Writer
				index cesium.ChannelKey
				keys  []cesium.ChannelKey
			)
			BeforeEach(func() {
				DeferCleanup(func() { db, w = nil, nil })
			})
			frame := func(values ...int64) cesium.Frame {
				return telem.MultiFrame(keys, []telem.Series{
					telem.NewSeriesV(values...),
					telem.NewSeriesV(values...),
				})
			}
			// The writer of two data channels opens at 10 s, after a writer of their
			// index commits the stamps 10 s to 13 s. It writes 1 and 2, then writes 3
			// with a skip of both channels.
			BeforeEach(func(ctx SpecContext) {
				db = mustOpenDBOnFS(ctx, openFS())
				index = GenerateChannelKey()
				keys = []cesium.ChannelKey{GenerateChannelKey(), GenerateChannelKey()}
				chs := []testutil.Channel{
					{
						Key:      index,
						IsIndex:  true,
						DataType: telem.TimestampT,
					},
					{Key: keys[0], Index: index, DataType: telem.Int64T},
					{Key: keys[1], Index: index, DataType: telem.Int64T},
				}
				iw := MustOpenContext(db.OpenWriter(ctx, cesium.WriterConfig{
					Types:    testutil.Types(chs...),
					Channels: []cesium.ChannelKey{index},
					Clock:    index,
					Start:    10 * telem.SecondTS,
				}))
				mustWrite(ctx, iw, telem.UnaryFrame(
					index,
					telem.NewSeriesSecondsTSV(10, 11, 12, 13),
				))
				Expect(mustCommit(ctx, iw)).To(Equal(13*telem.SecondTS + 1))
				Expect(iw.Close(ctx)).To(Succeed())
				w = MustOpenContext(db.OpenWriter(ctx, cesium.WriterConfig{
					Types:    testutil.Types(chs...),
					Channels: keys,
					Clock:    index,
					Start:    10 * telem.SecondTS,
				}))
				mustWrite(ctx, w, frame(1, 2))
				_, skipped := MustSucceed2(
					w.Write(ctx, frame(3), set.New(keys...).Contains),
				)
				Expect(skipped).To(BeTrue())
				Expect(mustCommit(ctx, w)).To(Equal(10 * telem.SecondTS))
			})
			It(
				"Should store the samples before the write at the next commit with "+
					"control",
				func(ctx SpecContext) {
					Expect(mustCommit(ctx, w)).To(Equal(11*telem.SecondTS + 1))
					Expect(w.Close(ctx)).To(Succeed())
					for _, key := range keys {
						s := MustSucceed(db.Read(ctx, telem.TimeRangeMax, key)).Get(key)
						Expect(DataOf(s)).To(Equal(telem.NewSeriesV[int64](1, 2).Data))
						Expect(TimeRangeOf(s)).To(Equal(
							(10 * telem.SecondTS).Range(11*telem.SecondTS + 1),
						))
					}
				},
			)
			It(
				"Should report the skip at a commit without control, and close with "+
					"no error",
				func(ctx SpecContext) {
					end, skipped := MustSucceed2(
						w.Commit(ctx, set.New(keys...).Contains),
					)
					Expect(skipped).To(BeTrue())
					Expect(end).To(Equal(10 * telem.SecondTS))
					Expect(w.Close(ctx)).To(Succeed())
					for _, key := range keys {
						s := MustSucceed(db.Read(ctx, telem.TimeRangeMax, key)).Get(key)
						Expect(s.Len()).To(BeZero())
					}
				},
			)
		})
	}
})

var _ = Describe("Writer Commit after a write that skips one channel", func() {
	for fsName, openFS := range FileSystems {
		Context("FS: "+fsName, func() {
			var (
				db   *cesium.DB
				w    *cesium.Writer
				keys []cesium.ChannelKey
			)
			BeforeEach(func() {
				DeferCleanup(func() { db, w = nil, nil })
			})
			frame := func(values ...int64) cesium.Frame {
				return telem.MultiFrame(keys, []telem.Series{
					telem.NewSeriesV(values...),
					telem.NewSeriesV(values...),
				})
			}
			writeSkip := func(
				ctx SpecContext,
				skip func(cesium.ChannelKey) bool,
				values ...int64,
			) {
				GinkgoHelper()
				_, skipped := MustSucceed2(w.Write(ctx, frame(values...), skip))
				Expect(skipped).To(BeTrue())
			}
			// The writer of two data channels opens at 10 s, after a writer of their
			// index commits the stamps 10 s to 14 s, and writes 1 and 2.
			BeforeEach(func(ctx SpecContext) {
				db = mustOpenDBOnFS(ctx, openFS())
				index := GenerateChannelKey()
				keys = []cesium.ChannelKey{GenerateChannelKey(), GenerateChannelKey()}
				chs := []testutil.Channel{
					{
						Key:      index,
						IsIndex:  true,
						DataType: telem.TimestampT,
					},
					{Key: keys[0], Index: index, DataType: telem.Int64T},
					{Key: keys[1], Index: index, DataType: telem.Int64T},
				}
				iw := MustOpenContext(db.OpenWriter(ctx, cesium.WriterConfig{
					Types:    testutil.Types(chs...),
					Channels: []cesium.ChannelKey{index},
					Clock:    index,
					Start:    10 * telem.SecondTS,
				}))
				mustWrite(ctx, iw, telem.UnaryFrame(
					index,
					telem.NewSeriesSecondsTSV(10, 11, 12, 13, 14),
				))
				Expect(mustCommit(ctx, iw)).To(Equal(14*telem.SecondTS + 1))
				Expect(iw.Close(ctx)).To(Succeed())
				w = MustOpenContext(db.OpenWriter(ctx, cesium.WriterConfig{
					Types:    testutil.Types(chs...),
					Channels: keys,
					Clock:    index,
					Start:    10 * telem.SecondTS,
				}))
				mustWrite(ctx, w, frame(1, 2))
			})
			It(
				"Should commit a held channel through its own last stamp when later "+
					"writes skip every channel",
				func(ctx SpecContext) {
					skipBoth := func(cesium.ChannelKey) bool { return true }
					writeSkip(ctx, skipBoth, 3)
					writeSkip(ctx, func(key cesium.ChannelKey) bool {
						return key == keys[1]
					}, 4)
					writeSkip(ctx, skipBoth, 5)
					Expect(mustCommit(ctx, w)).To(Equal(10 * telem.SecondTS))
					Expect(mustCommit(ctx, w)).To(Equal(13*telem.SecondTS + 1))
					Expect(w.Close(ctx)).To(Succeed())
					s := MustSucceed(db.Read(ctx, telem.TimeRangeMax, keys[0])).
						Get(keys[0])
					Expect(DataOf(s)).To(Equal(telem.NewSeriesV[int64](1, 2, 4).Data))
					Expect(s.Series).To(HaveLen(2))
					Expect(s.Series[0].TimeRange).To(Equal(
						(10 * telem.SecondTS).Range(11*telem.SecondTS + 1),
					))
					Expect(s.Series[1].TimeRange).To(Equal(
						(13 * telem.SecondTS).Range(13*telem.SecondTS + 1),
					))
				},
			)
			It(
				"Should commit the channel that a write skipped through the stamp of "+
					"its own last sample at the next commit with control",
				func(ctx SpecContext) {
					writeSkip(ctx, func(key cesium.ChannelKey) bool {
						return key == keys[1]
					}, 3)
					end, refused := MustSucceed2(w.Commit(ctx, nil))
					Expect(refused).To(BeFalse())
					Expect(end).To(Equal(12*telem.SecondTS + 1))
					s := MustSucceed(db.Read(ctx, telem.TimeRangeMax, keys[1])).
						Get(keys[1])
					Expect(DataOf(s)).To(Equal(telem.NewSeriesV[int64](1, 2).Data))
					Expect(TimeRangeOf(s)).
						To(Equal((10 * telem.SecondTS).Range(11*telem.SecondTS + 1)))
					s = MustSucceed(db.Read(ctx, telem.TimeRangeMax, keys[0])).
						Get(keys[0])
					Expect(DataOf(s)).To(Equal(telem.NewSeriesV[int64](1, 2, 3).Data))
					Expect(TimeRangeOf(s)).
						To(Equal((10 * telem.SecondTS).Range(12*telem.SecondTS + 1)))
				},
			)
		})
	}
})

var _ = Describe("Writer Write with a skip", func() {
	var (
		w           *cesium.Writer
		fr          cesium.Frame
		index, data cesium.ChannelKey
		skipAll     = func(cesium.ChannelKey) bool { return true }
	)
	BeforeEach(func() {
		DeferCleanup(func() { w = nil })
	})
	BeforeEach(func(ctx SpecContext) {
		db := mustOpenDBOnFS(ctx, xfs.NewMem())
		index, data = GenerateChannelKey(), GenerateChannelKey()
		chs := withIndex(index, data, telem.Int64T)
		w = MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Types:    testutil.Types(chs...),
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
		Expect(w.Close(ctx)).To(Succeed())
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
			Expect(w.Close(ctx)).To(Succeed())
		},
	)
})

var _ = Describe(
	"Writer Commit with control after a write that skipped a data channel",
	func() {
		for fsName, openFS := range FileSystems {
			Context("FS: "+fsName, func() {
				It(
					"Should commit the data channel through the stamp of its own last "+
						"sample, and the clock through the end of the commit",
					func(ctx SpecContext) {
						db := mustOpenDBOnFS(ctx, openFS())
						index, data := GenerateChannelKey(), GenerateChannelKey()
						chs := withIndex(index, data, telem.Int64T)
						keys := []cesium.ChannelKey{index, data}
						w := MustOpenContext(db.OpenWriter(ctx, cesium.WriterConfig{
							Types:    testutil.Types(chs...),
							Channels: keys,
							Clock:    index,
							Start:    10 * telem.SecondTS,
						}))
						frame := func(s telem.TimeStamp) cesium.Frame {
							return telem.MultiFrame(keys, []telem.Series{
								telem.NewSeriesSecondsTSV(s),
								telem.NewSeriesV(int64(s)),
							})
						}
						mustWrite(ctx, w, frame(10))
						_, skipped := MustSucceed2(
							w.Write(ctx, frame(11), set.New(data).Contains),
						)
						Expect(skipped).To(BeTrue())
						end, refused := MustSucceed2(w.Commit(ctx, nil))
						Expect(refused).To(BeFalse())
						Expect(end).To(Equal(11*telem.SecondTS + 1))
						fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, index, data))
						Expect(fr.Get(index).Series).To(HaveLen(1))
						Expect(fr.Get(index).Series[0].TimeRange.End).
							To(Equal(11*telem.SecondTS + 1))
						Expect(fr.Get(data).Series).To(HaveLen(1))
						Expect(fr.Get(data).Series[0].Unmarshal[int64]()).
							To(Equal([]int64{10}))
						Expect(fr.Get(data).Series[0].TimeRange.End).
							To(Equal(10*telem.SecondTS + 1))
					},
				)
			})
		}
	},
)

var _ = Describe("Writer Commit after a write that skips a data channel", func() {
	var (
		db                 *cesium.DB
		index, data, other cesium.ChannelKey
		chs                []testutil.Channel
	)
	BeforeEach(func() {
		DeferCleanup(func() { db = nil })
	})
	skipData := func(k cesium.ChannelKey) bool { return k == data }
	skipIndex := func(k cesium.ChannelKey) bool { return k == index }
	BeforeEach(func(ctx SpecContext) {
		db = mustOpenDBOnFS(ctx, xfs.NewMem())
		index, data, other = GenerateChannelKey(), GenerateChannelKey(), GenerateChannelKey()
		chs = append(
			withIndex(index, data, telem.Int64T),
			testutil.Channel{Key: other, Index: index, DataType: telem.Int64T},
		)
	})
	// openClock opens a writer of the index and keys at 10 s.
	openClock := func(ctx SpecContext, keys ...cesium.ChannelKey) *cesium.Writer {
		GinkgoHelper()
		return MustOpenContext(db.OpenWriter(ctx, cesium.WriterConfig{
			Types:    testutil.Types(chs...),
			Channels: append([]cesium.ChannelKey{index}, keys...),
			Clock:    index,
			Start:    10 * telem.SecondTS,
		}))
	}
	// openValues opens a writer of the data channel alone at 10 s.
	openValues := func(ctx SpecContext) *cesium.Writer {
		GinkgoHelper()
		return MustOpenContext(db.OpenWriter(ctx, cesium.WriterConfig{
			Types:    testutil.Types(chs...),
			Channels: []cesium.ChannelKey{data},
			Clock:    index,
			Start:    10 * telem.SecondTS,
		}))
	}
	// clockFrame returns a frame of the stamp at second s and the sample s of each of
	// keys.
	clockFrame := func(s telem.TimeStamp, keys ...cesium.ChannelKey) cesium.Frame {
		series := make([]telem.Series, 0, 1+len(keys))
		series = append(series, telem.NewSeriesSecondsTSV(s))
		for range keys {
			series = append(series, telem.NewSeriesV(int64(s)))
		}
		return telem.MultiFrame(append([]cesium.ChannelKey{index}, keys...), series)
	}
	valuesFrame := func(values ...int64) cesium.Frame {
		return telem.UnaryFrame(data, telem.NewSeriesV(values...))
	}
	stored := func(ctx SpecContext, key cesium.ChannelKey) []int64 {
		GinkgoHelper()
		fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, key))
		values := make([]int64, 0, fr.Get(key).Len())
		for _, s := range fr.Get(key).Series {
			values = append(values, s.Unmarshal[int64]()...)
		}
		return values
	}
	stamps := func(ctx SpecContext) []telem.TimeStamp {
		GinkgoHelper()
		fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, index))
		values := make([]telem.TimeStamp, 0, fr.Get(index).Len())
		for _, s := range fr.Get(index).Series {
			values = append(values, s.Unmarshal[telem.TimeStamp]()...)
		}
		return values
	}
	It(
		"Should refuse a commit of an unstored writer for a skipped data channel that "+
			"it wrote in and lacks control of",
		func(ctx SpecContext) {
			clock := MustOpenContext(db.OpenWriter(ctx, cesium.WriterConfig{
				Types:    testutil.Types(chs...),
				Channels: []cesium.ChannelKey{index, data},
				Clock:    index,
				Start:    10 * telem.SecondTS,
				Unstored: true,
			}))
			mustWrite(ctx, clock, clockFrame(10, data))
			_, skipped := MustSucceed2(clock.Write(ctx, clockFrame(11, data), skipData))
			Expect(skipped).To(BeTrue())
			end, refused := MustSucceed2(clock.Commit(ctx, skipData))
			Expect(refused).To(BeTrue())
			Expect(end).To(Equal(11*telem.SecondTS + 1))
		},
	)
	It(
		"Should commit the earlier samples of a writer of data alone at the next "+
			"commit after a write that skipped its data channel",
		func(ctx SpecContext) {
			clock, values := openClock(ctx), openValues(ctx)
			mustWrite(ctx, clock, clockFrame(10))
			mustWrite(ctx, clock, clockFrame(11))
			Expect(mustCommit(ctx, clock)).To(Equal(11*telem.SecondTS + 1))
			Expect(clock.Close(ctx)).To(Succeed())
			mustWrite(ctx, values, valuesFrame(100))
			_, skipped := MustSucceed2(values.Write(ctx, valuesFrame(110), skipData))
			Expect(skipped).To(BeTrue())
			Expect(mustCommit(ctx, values)).To(Equal(10 * telem.SecondTS))
			Expect(stored(ctx, data)).To(BeEmpty())
			Expect(mustCommit(ctx, values)).To(Equal(10*telem.SecondTS + 1))
			Expect(stored(ctx, data)).To(Equal([]int64{100}))
		},
	)
	DescribeTable(
		"Should refuse no commit for a skipped data channel with no uncommitted "+
			"samples of the writer",
		func(ctx SpecContext, before func(SpecContext, *cesium.Writer)) {
			clock := openClock(ctx, data)
			before(ctx, clock)
			_, skipped := MustSucceed2(clock.Write(ctx, clockFrame(11, data), skipData))
			Expect(skipped).To(BeTrue())
			for range 2 {
				end, refused := MustSucceed2(clock.Commit(ctx, skipData))
				Expect(refused).To(BeFalse())
				Expect(end).To(Equal(11*telem.SecondTS + 1))
			}
		},
		Entry("when no write landed in it", func(SpecContext, *cesium.Writer) {}),
		Entry(
			"when a commit stored its samples",
			func(ctx SpecContext, clock *cesium.Writer) {
				GinkgoHelper()
				mustWrite(ctx, clock, clockFrame(10, data))
				Expect(mustCommit(ctx, clock)).To(Equal(10*telem.SecondTS + 1))
			},
		),
	)
	It(
		"Should commit the earlier samples of a skipped data channel at the next commit "+
			"with control, then the samples of a later write that lands in it",
		func(ctx SpecContext) {
			clock := openClock(ctx, data)
			mustWrite(ctx, clock, clockFrame(10, data))
			_, skipped := MustSucceed2(clock.Write(ctx, clockFrame(11, data), skipData))
			Expect(skipped).To(BeTrue())
			Expect(mustCommit(ctx, clock)).To(Equal(11*telem.SecondTS + 1))
			Expect(stamps(ctx)).To(HaveLen(2))
			Expect(stored(ctx, data)).To(Equal([]int64{10}))
			mustWrite(ctx, clock, clockFrame(12, data))
			Expect(mustCommit(ctx, clock)).To(Equal(12*telem.SecondTS + 1))
			Expect(stored(ctx, data)).To(Equal([]int64{10, 12}))
		},
	)
	It(
		"Should keep a skipped data channel held at a commit without control, and "+
			"commit its earlier samples at the next commit with control",
		func(ctx SpecContext) {
			clock := openClock(ctx, data)
			mustWrite(ctx, clock, clockFrame(10, data))
			_, skipped := MustSucceed2(clock.Write(ctx, clockFrame(11, data), skipData))
			Expect(skipped).To(BeTrue())
			end, refused := MustSucceed2(clock.Commit(ctx, skipData))
			Expect(refused).To(BeTrue())
			Expect(end).To(Equal(11*telem.SecondTS + 1))
			Expect(stamps(ctx)).To(HaveLen(2))
			Expect(stored(ctx, data)).To(BeEmpty())
			Expect(mustCommit(ctx, clock)).To(Equal(11*telem.SecondTS + 1))
			fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, data))
			Expect(fr.Get(data).Series).To(HaveLen(1))
			Expect(fr.Get(data).Series[0].Unmarshal[int64]()).To(Equal([]int64{10}))
			Expect(fr.Get(data).Series[0].TimeRange.End).
				To(Equal(10*telem.SecondTS + 1))
		},
	)
	DescribeTable(
		"Should leave a skipped data channel at the first commit that stores the "+
			"stamps",
		func(ctx SpecContext, holdIndex func(SpecContext, *cesium.Writer)) {
			clock := openClock(ctx, data)
			mustWrite(ctx, clock, clockFrame(10, data))
			Expect(mustCommit(ctx, clock)).To(Equal(10*telem.SecondTS + 1))
			_, skipped := MustSucceed2(clock.Write(ctx, clockFrame(11, data), skipData))
			Expect(skipped).To(BeTrue())
			holdIndex(ctx, clock)
			Expect(mustCommit(ctx, clock)).To(Equal(11*telem.SecondTS + 1))
			Expect(stamps(ctx)).To(HaveLen(2))
			fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, data))
			series := fr.Get(data).Series
			Expect(series).To(HaveLen(1))
			Expect(series[0].TimeRange.End).To(Equal(10*telem.SecondTS + 1))
		},
		Entry(
			"after a write that skipped the index",
			func(ctx SpecContext, clock *cesium.Writer) {
				GinkgoHelper()
				_, skipped := MustSucceed2(
					clock.Write(ctx, clockFrame(12, data), skipIndex),
				)
				Expect(skipped).To(BeTrue())
				Expect(mustCommit(ctx, clock)).To(Equal(10*telem.SecondTS + 1))
			},
		),
		Entry(
			"after a commit that skipped the index",
			func(ctx SpecContext, clock *cesium.Writer) {
				GinkgoHelper()
				end, refused := MustSucceed2(clock.Commit(ctx, skipIndex))
				Expect(refused).To(BeTrue())
				Expect(end).To(Equal(10*telem.SecondTS + 1))
			},
		),
	)
	DescribeTable(
		"Should commit the earlier samples of a skipped data channel through their "+
			"own stamp at the next commit with control",
		func(
			ctx SpecContext,
			refuse func(cesium.ChannelKey) bool,
			refusedEnd telem.TimeStamp,
		) {
			clock := openClock(ctx, data)
			mustWrite(ctx, clock, clockFrame(10, data))
			Expect(mustCommit(ctx, clock)).To(Equal(10*telem.SecondTS + 1))
			mustWrite(ctx, clock, clockFrame(11, data))
			_, skipped := MustSucceed2(clock.Write(ctx, clockFrame(12, data), skipData))
			Expect(skipped).To(BeTrue())
			if refuse != nil {
				end, refused := MustSucceed2(clock.Commit(ctx, refuse))
				Expect(refused).To(BeTrue())
				Expect(end).To(Equal(refusedEnd))
				Expect(stored(ctx, data)).To(Equal([]int64{10}))
			}
			Expect(mustCommit(ctx, clock)).To(Equal(12*telem.SecondTS + 1))
			Expect(stamps(ctx)).To(HaveLen(3))
			Expect(stored(ctx, data)).To(Equal([]int64{10, 11}))
			fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, data))
			Expect(fr.Get(data).Series[0].TimeRange.End).
				To(Equal(11*telem.SecondTS + 1))
		},
		Entry("right after the write", nil, telem.TimeStamp(0)),
		Entry("after a commit that skip refused", skipData, 12*telem.SecondTS+1),
		Entry("after a commit that skipped the index", skipIndex, 10*telem.SecondTS+1),
	)
	DescribeTable(
		"Should commit the earlier samples of a skipped data channel through their "+
			"own stamp, and the channel that the write landed in, when the writer "+
			"ends its domain",
		func(ctx SpecContext, before func(SpecContext, *cesium.Writer)) {
			clock := openClock(ctx, data, other)
			mustWrite(ctx, clock, clockFrame(10, data, other))
			_, skipped := MustSucceed2(
				clock.Write(ctx, clockFrame(11, data, other), skipData),
			)
			Expect(skipped).To(BeTrue())
			before(ctx, clock)
			Expect(clock.EndDomain(ctx, nil)).To(BeFalse())
			Expect(stamps(ctx)).To(HaveLen(2))
			Expect(stored(ctx, data)).To(Equal([]int64{10}))
			Expect(stored(ctx, other)).To(Equal([]int64{10, 11}))
			fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, data))
			Expect(fr.Get(data).Series[0].TimeRange.End).
				To(Equal(10*telem.SecondTS + 1))
		},
		Entry("right after the write", func(SpecContext, *cesium.Writer) {}),
		Entry(
			"after a commit",
			func(ctx SpecContext, clock *cesium.Writer) {
				GinkgoHelper()
				Expect(mustCommit(ctx, clock)).To(Equal(11*telem.SecondTS + 1))
			},
		),
		Entry(
			"after an end of domain that skip refused",
			func(ctx SpecContext, clock *cesium.Writer) {
				GinkgoHelper()
				Expect(clock.EndDomain(ctx, skipData)).To(BeTrue())
			},
		),
	)
	DescribeTable(
		"Should keep the domain when skip holds a channel with nothing to commit",
		func(ctx SpecContext, skip func(cesium.ChannelKey) bool) {
			clock := openClock(ctx, data)
			mustWrite(ctx, clock, clockFrame(10, data))
			Expect(mustCommit(ctx, clock)).To(Equal(10*telem.SecondTS + 1))
			Expect(clock.EndDomain(ctx, skip)).To(BeTrue())
			mustWrite(ctx, clock, clockFrame(11, data))
			Expect(mustCommit(ctx, clock)).To(Equal(11*telem.SecondTS + 1))
			fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, index))
			Expect(fr.Get(index).Series).To(HaveLen(1))
		},
		Entry("a data channel", skipData),
		Entry("the index", skipIndex),
	)
	It(
		"Should end the domains of a writer whose writes all skipped its data channel",
		func(ctx SpecContext) {
			clock := openClock(ctx, data)
			_, skipped := MustSucceed2(clock.Write(ctx, clockFrame(10, data), skipData))
			Expect(skipped).To(BeTrue())
			Expect(clock.EndDomain(ctx, nil)).To(BeFalse())
			Expect(stamps(ctx)).To(Equal([]telem.TimeStamp{10 * telem.SecondTS}))
			Expect(stored(ctx, data)).To(BeEmpty())
		},
	)
	It(
		"Should end a skipped data channel at the stamp of its last sample when the "+
			"writer ends its domain, so another writer stores the next sample",
		func(ctx SpecContext) {
			clock := openClock(ctx, data)
			mustWrite(ctx, clock, clockFrame(10, data))
			_, skipped := MustSucceed2(clock.Write(ctx, clockFrame(11, data), skipData))
			Expect(skipped).To(BeTrue())
			Expect(clock.EndDomain(ctx, nil)).To(BeFalse())
			fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, data))
			Expect(fr.Get(data).Series).To(HaveLen(1))
			Expect(fr.Get(data).Series[0].TimeRange.End).
				To(Equal(10*telem.SecondTS + 1))
			Expect(clock.Close(ctx)).To(Succeed())
			values := MustOpenContext(db.OpenWriter(ctx, cesium.WriterConfig{
				Types:    testutil.Types(chs...),
				Channels: []cesium.ChannelKey{data},
				Clock:    index,
				Start:    11 * telem.SecondTS,
			}))
			mustWrite(ctx, values, valuesFrame(11))
			Expect(mustCommit(ctx, values)).To(Equal(11*telem.SecondTS + 1))
			Expect(stored(ctx, data)).To(Equal([]int64{10, 11}))
		},
	)
})
