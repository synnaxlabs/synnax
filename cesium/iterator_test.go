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
	"strings"
	"sync/atomic"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	. "github.com/synnaxlabs/alamos/testutil"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/channel"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/cesium/testutil/oldlayout"
	xerrors "github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

var _ = Describe("Iterator Behavior", func() {
	for fsName, openFS := range FileSystems {
		Context("FS: "+fsName, Ordered, func() {
			var (
				db *cesium.DB
				fs fs.FS
			)
			BeforeAll(func(ctx SpecContext) {
				ShouldNotLeakGoroutines()
				fs = openFS()
				db = mustOpenDBOnFS(ctx, fs)
			})

			Describe("Accuracy", func() {
				var (
					data1Key, index1Key, data2Key, index2Key cesium.ChannelKey
					data1, index1, data2, index2             testutil.Channel
					i                                        *cesium.Iterator
				)
				BeforeAll(func(ctx SpecContext) {
					ShouldNotLeakGoroutines()
					data1Key, index1Key, data2Key, index2Key = GenerateChannelKey(),
						GenerateChannelKey(), GenerateChannelKey(), GenerateChannelKey()
					index1 = testutil.Channel{
						Key:      index1Key,
						IsIndex:  true,
						DataType: telem.TimestampT,
					}
					data1 = testutil.Channel{
						Key:      data1Key,
						Index:    index1Key,
						DataType: telem.Uint16T,
					}
					index2 = testutil.Channel{
						Key:      index2Key,
						IsIndex:  true,
						DataType: telem.TimestampT,
					}
					data2 = testutil.Channel{
						Key:      data2Key,
						Index:    index2Key,
						DataType: telem.Uint16T,
					}

					Expect(write(ctx, db, 0, telem.MultiFrame(
						[]cesium.ChannelKey{index1Key, data1Key},
						[]telem.Series{
							telem.NewSeriesSecondsTSV(0, 1, 2),
							telem.NewSeriesV[uint16](10, 11, 12),
						},
					), index1, data1, index2, data2)).To(Succeed())
					Expect(write(ctx, db, 10*telem.SecondTS, telem.MultiFrame(
						[]cesium.ChannelKey{index1Key, data1Key},
						[]telem.Series{
							telem.NewSeriesSecondsTSV(10, 12, 15),
							telem.NewSeriesV[uint16](20, 22, 25),
						},
					), index1, data1, index2, data2)).To(Succeed())
					Expect(write(ctx, db, 4*telem.SecondTS, telem.MultiFrame(
						[]cesium.ChannelKey{index1Key, data1Key},
						[]telem.Series{
							telem.NewSeriesSecondsTSV(4, 7, 9),
							telem.NewSeriesV[uint16](14, 17, 19),
						},
					), index1, data1, index2, data2)).To(Succeed())
					Expect(write(ctx, db, 2*telem.SecondTS, telem.MultiFrame(
						[]cesium.ChannelKey{index2Key, data2Key},
						[]telem.Series{
							telem.NewSeriesSecondsTSV(2, 3, 6, 8),
							telem.NewSeriesV[uint16](2, 3, 6, 8),
						},
					), index1, data1, index2, data2)).To(Succeed())
					Expect(write(ctx, db, 11*telem.SecondTS, telem.MultiFrame(
						[]cesium.ChannelKey{index2Key, data2Key},
						[]telem.Series{
							telem.NewSeriesSecondsTSV(11, 12, 13, 15),
							telem.NewSeriesV[uint16](11, 12, 13, 15),
						},
					), index1, data1, index2, data2)).To(Succeed())

					// Index1: 0  1  2 / _  4  _  _  7  _  9  /  10  _  12   _   _  15
					// Data1: 10 11 12 / _ 14  _  _ 17  _ 19  /  20  _  22   _   _  25
					// Index2: _  _  2   3  _  _  6  _  8  /  _  _  11  12  13   _  15
					// Data2:  _  _  2   3  _  _  6  _  8  /  _  _  11  12  13   _  15
				})

				Context("Basic", func() {
					It(
						"Should stamp each series with the clock of its channel",
						func(ctx SpecContext) {
							i := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
								Bounds:   telem.TimeRangeMax,
								Channels: []cesium.ChannelKey{index1Key, data1Key},
							}))
							Expect(i.SeekFirst(ctx)).To(BeTrue())
							Expect(i.Next(ctx, telem.TimeSpanMax)).To(BeTrue())
							f := i.Value()
							for _, key := range []cesium.ChannelKey{index1Key, data1Key} {
								for _, s := range f.Get(key).Series {
									Expect(s.Clock).To(Equal(index1Key))
								}
							}
							Expect(i.Close()).To(Succeed())
						},
					)
					Specify("SeekLast", func(ctx SpecContext) {
						i := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
							Bounds:   telem.TimeRangeMax,
							Channels: []cesium.ChannelKey{data1Key, data2Key},
						}))
						Expect(i.SeekLast(ctx)).To(BeTrue())
						Expect(i.Prev(ctx, 5*telem.Second)).To(BeTrue())
						f := i.Value()
						Expect(f.Count()).To(Equal(2))
						Expect(
							f.Get(data1Key).Series[0],
						).To(MatchSeriesDataV[uint16](22, 25))
						Expect(
							f.Get(data2Key).Series[0],
						).To(MatchSeriesDataV[uint16](11, 12, 13, 15))
						Expect(i.Close()).To(Succeed())
					})
					DescribeTable(
						"Should keep the data of a Prev through a later call of",
						func(ctx SpecContext, call func(*cesium.Iterator)) {
							i := MustOpen(db.OpenIterator(cesium.IteratorConfig{
								Bounds:   telem.TimeRangeMax,
								Channels: []cesium.ChannelKey{data1Key, data2Key},
							}))
							Expect(i.SeekLast(ctx)).To(BeTrue())
							Expect(i.Prev(ctx, 5*telem.Second)).To(BeTrue())
							call(i)
							f := i.Value()
							Expect(f.Count()).To(Equal(2))
							Expect(
								f.Get(data1Key).Series[0],
							).To(MatchSeriesDataV[uint16](22, 25))
							Expect(
								f.Get(data2Key).Series[0],
							).To(MatchSeriesDataV[uint16](11, 12, 13, 15))
						},
						Entry("Valid", func(i *cesium.Iterator) {
							Expect(i.Valid()).To(BeTrue())
						}),
						Entry("Error", func(i *cesium.Iterator) {
							Expect(i.Error()).To(Succeed())
						}),
					)
					Specify("SeekLE", func(ctx SpecContext) {
						i := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
							Bounds:   telem.TimeRangeMax,
							Channels: []cesium.ChannelKey{data1Key, data2Key},
						}))
						Expect(i.SeekLE(ctx, 4*telem.SecondTS)).To(BeTrue())
						Expect(i.Next(ctx, 6*telem.Second)).To(BeTrue())
						f := i.Value()
						Expect(f.Count()).To(Equal(2))
						Expect(
							f.Get(data1Key).Series[0],
						).To(MatchSeriesDataV[uint16](14, 17, 19))
						Expect(
							f.Get(data2Key).Series[0],
						).To(MatchSeriesDataV[uint16](6, 8))
						Expect(i.Close()).To(Succeed())
					})

					Specify("SeekGE", func(ctx SpecContext) {
						i := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
							Bounds:   telem.TimeRangeMax,
							Channels: []cesium.ChannelKey{data1Key, data2Key},
						}))
						Expect(i.SeekGE(ctx, 9*telem.SecondTS)).To(BeTrue())
						Expect(i.Next(ctx, 3*telem.Second)).To(BeTrue())
						f := i.Value()
						Expect(
							f.Get(data1Key).Series[0],
						).To(MatchSeriesData(telem.NewSeriesV[uint16](19)))
						Expect(
							f.Get(data1Key).Series[1],
						).To(MatchSeriesData(telem.NewSeriesV[uint16](20)))
						Expect(
							f.Get(data2Key).Series[0],
						).To(MatchSeriesData(telem.NewSeriesV[uint16](11, 12, 13)))
						Expect(i.Close()).To(Succeed())
					})

					Specify("SetBounds & Error", func(ctx SpecContext) {
						i := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
							Bounds:   telem.TimeRangeMax,
							Channels: []cesium.ChannelKey{data1Key, data2Key},
						}))
						Expect(i.SeekGE(ctx, 12*telem.SecondTS)).To(BeTrue())
						Expect(i.Next(ctx, 3*telem.Second)).To(BeTrue())
						i.SetBounds((6 * telem.SecondTS).Range(9 * telem.SecondTS))
						Expect(i.Valid()).To(BeFalse())
						Expect(i.Error()).To(Succeed())
						Expect(i.Close()).To(Succeed())
						Expect(i.SeekFirst(ctx)).To(BeFalse())
						Expect(i.Error()).To(MatchError(ContainSubstring("closed")))
					})
				})

				Specify("With bound", func(ctx SpecContext) {
					i = MustSucceed(db.OpenIterator(cesium.IteratorConfig{
						Bounds:   (1 * telem.SecondTS).Range(13 * telem.SecondTS),
						Channels: []cesium.ChannelKey{data1Key, data2Key},
					}))
					Expect(i.SeekFirst(ctx)).To(BeTrue())
					Expect(i.Next(ctx, 4*telem.Second)).To(BeTrue())
					f := i.Value()
					Expect(f.Count()).To(Equal(3))
					series1 := f.Get(data1Key)
					Expect(series1.Series).To(HaveLen(2))
					Expect(
						f.Get(data1Key).Series[0],
					).To(MatchSeriesDataV[uint16](11, 12))
					Expect(
						f.Get(data1Key).Series[0].TimeRange,
					).To(Equal((1 * telem.SecondTS).Range(2*telem.SecondTS + 1)))
					Expect(
						f.Get(data1Key).Series[1],
					).To(MatchSeriesDataV[uint16](14))
					Expect(
						f.Get(data1Key).Series[1].TimeRange,
					).To(Equal((4 * telem.SecondTS).Range(5 * telem.SecondTS)))
					Expect(
						f.Get(data2Key).Series[0],
					).To(MatchSeriesDataV[uint16](2, 3))
					Expect(
						TimeRangeOf(f.Get(data2Key)),
					).To(Equal((2 * telem.SecondTS).Range(6 * telem.SecondTS)))

					Expect(i.Next(ctx, 20*telem.Second)).To(BeTrue())
					f = i.Value()
					Expect(f.Count()).To(Equal(4))
					Expect(
						f.Get(data1Key).Series[0],
					).To(MatchSeriesDataV[uint16](17, 19))
					Expect(
						f.Get(data1Key).Series[0].TimeRange,
					).To(Equal((5 * telem.SecondTS).Range(9*telem.SecondTS + 1)))
					Expect(
						f.Get(data1Key).Series[1],
					).To(MatchSeriesDataV[uint16](20, 22))
					Expect(
						f.Get(data1Key).Series[1].TimeRange,
					).To(Equal((10 * telem.SecondTS).Range(13 * telem.SecondTS)))

					Expect(
						f.Get(data2Key).Series[0],
					).To(MatchSeriesDataV[uint16](6, 8))
					Expect(
						f.Get(data2Key).Series[0].TimeRange,
					).To(Equal((6 * telem.SecondTS).Range(8*telem.SecondTS + 1)))
					Expect(
						f.Get(data2Key).Series[1],
					).To(MatchSeriesDataV[uint16](11, 12))
					Expect(
						f.Get(data2Key).Series[1].TimeRange,
					).To(Equal((11 * telem.SecondTS).Range(13 * telem.SecondTS)))

					Expect(i.Next(ctx, 1*telem.Second)).To(BeFalse())

					Expect(i.Prev(ctx, 20*telem.Second)).To(BeTrue())
					f = i.Value()
					Expect(f.Count()).To(Equal(5))
					Expect(
						f.Get(data1Key).Series[0],
					).To(MatchSeriesDataV[uint16](11, 12))
					Expect(
						f.Get(data1Key).Series[1],
					).To(MatchSeriesDataV[uint16](14, 17, 19))
					Expect(
						f.Get(data1Key).Series[2],
					).To(MatchSeriesDataV[uint16](20, 22))
					Expect(
						f.Get(data2Key).Series[0],
					).To(MatchSeriesDataV[uint16](2, 3, 6, 8))
					Expect(
						f.Get(data2Key).Series[1],
					).To(MatchSeriesDataV[uint16](11, 12))
					Expect(i.Close()).To(Succeed())
				})

				Specify("No bound", func(ctx SpecContext) {
					i = MustSucceed(db.OpenIterator(cesium.IteratorConfig{
						Bounds:   telem.TimeRangeMax,
						Channels: []cesium.ChannelKey{data1Key, data2Key},
					}))
					Expect(i.SeekFirst(ctx)).To(BeTrue())
					Expect(i.Next(ctx, 4*telem.Second)).To(BeTrue())
					f := i.Value()
					Expect(f.Count()).To(Equal(2))
					Expect(
						f.Get(data1Key).Series[0],
					).To(MatchSeriesDataV[uint16](10, 11, 12))
					Expect(
						f.Get(data1Key).Series[0].TimeRange,
					).To(Equal((0 * telem.SecondTS).Range(2*telem.SecondTS + 1)))
					Expect(
						f.Get(data2Key).Series[0],
					).To(MatchSeriesDataV[uint16](2, 3))
					Expect(
						f.Get(data2Key).Series[0].TimeRange,
					).To(Equal((2 * telem.SecondTS).Range(6 * telem.SecondTS)))

					Expect(i.Next(ctx, 20*telem.Second)).To(BeTrue())
					f = i.Value()
					Expect(f.Count()).To(Equal(4))
					Expect(
						f.Get(data1Key).Series[0],
					).To(MatchSeriesDataV[uint16](14, 17, 19))
					Expect(
						f.Get(data1Key).Series[0].TimeRange,
					).To(Equal((4 * telem.SecondTS).Range(9*telem.SecondTS + 1)))
					Expect(
						f.Get(data1Key).Series[1],
					).To(MatchSeriesDataV[uint16](20, 22, 25))
					Expect(
						f.Get(data1Key).Series[1].TimeRange,
					).To(Equal((10 * telem.SecondTS).Range(15*telem.SecondTS + 1)))
					Expect(
						f.Get(data2Key).Series[0],
					).To(MatchSeriesDataV[uint16](6, 8))
					Expect(
						f.Get(data2Key).Series[0].TimeRange,
					).To(Equal((6 * telem.SecondTS).Range(8*telem.SecondTS + 1)))
					Expect(
						f.Get(data2Key).Series[1],
					).To(MatchSeriesDataV[uint16](11, 12, 13, 15))
					Expect(
						f.Get(data2Key).Series[1].TimeRange,
					).To(Equal((11 * telem.SecondTS).Range(15*telem.SecondTS + 1)))

					Expect(i.Next(ctx, 1*telem.Second)).To(BeFalse())
					Expect(i.Close()).To(Succeed())
				})

				Specify("Auto-Span", func(ctx SpecContext) {
					// Index1: [ 0  1  2 / _  4]  _  _  [7  _  9 / 10  _  12]  _  _  15
					// Data1:  [10 11 12 / _ 14]  _  _ [17  _ 19 / 20  _  22]  _  _  25
					// Index2: _  _ [2  3  _  _  6  _  8]  _  /  _  [11  12  13  _]  15
					// Data2:  _  _ [2  3  _  _  6  _  8]  _  /  _  [11  12  13  _]  15
					i = MustSucceed(db.OpenIterator(cesium.IteratorConfig{
						Bounds:        telem.TimeRangeMax,
						Channels:      []cesium.ChannelKey{data1Key, data2Key},
						AutoChunkSize: 4,
					}))
					Expect(i.SeekFirst(ctx)).To(BeTrue())
					Expect(i.Next(ctx, cesium.AutoSpan)).To(BeTrue())
					f := i.Value()
					Expect(f.Count()).To(Equal(3))
					Expect(
						f.Get(data1Key).Series[0],
					).To(MatchSeriesDataV[uint16](10, 11, 12))
					Expect(
						f.Get(data1Key).Series[1],
					).To(MatchSeriesDataV[uint16](14))
					Expect(
						f.Get(data2Key).Series[0],
					).To(MatchSeriesDataV[uint16](2, 3, 6, 8))

					Expect(i.Next(ctx, cesium.AutoSpan)).To(BeTrue())
					f = i.Value()
					Expect(f.Count()).To(Equal(3))
					Expect(
						f.Get(data1Key).Series[0],
					).To(MatchSeriesDataV[uint16](17, 19))
					Expect(
						f.Get(data1Key).Series[1],
					).To(MatchSeriesDataV[uint16](20, 22))
					Expect(
						f.Get(data2Key).Series[0],
					).To(MatchSeriesDataV[uint16](11, 12, 13, 15))

					Expect(i.Next(ctx, cesium.AutoSpan)).To(BeTrue())
					f = i.Value()
					Expect(f.Count()).To(Equal(1))
					Expect(
						f.Get(data1Key).Series[0],
					).To(MatchSeriesDataV[uint16](25))
					Expect(i.Close()).To(Succeed())
				})
			})

			Describe("Alignment", func() {
				var idxKey, dataKey cesium.ChannelKey
				// A writer opens its domain at the requested start, which is normally
				// earlier than the first sample it goes on to write.
				BeforeAll(func(ctx SpecContext) {
					ShouldNotLeakGoroutines()
					idxKey, dataKey = GenerateChannelKey(), GenerateChannelKey()
					types := map[cesium.ChannelKey]telem.DataType{
						idxKey:  telem.TimestampT,
						dataKey: telem.Int64T,
					}
					w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
						Types:    types,
						Channels: []cesium.ChannelKey{idxKey, dataKey},
						Clock:    idxKey,
						Start:    1 * telem.SecondTS,
					}))
					mustWrite(ctx, w, telem.MultiFrame(
						[]cesium.ChannelKey{idxKey, dataKey},
						[]telem.Series{
							telem.NewSeriesSecondsTSV(4, 6, 8, 10, 12),
							telem.NewSeriesV[int64](0, 1, 2, 3, 4),
						},
					))
					mustCommit(ctx, w)
					Expect(w.Close(ctx)).To(Succeed())
				})

				DescribeTable(
					"should align an auto-span read with the samples it returns",
					func(
						ctx SpecContext,
						start telem.TimeStamp,
						expected []int64,
						alignment uint32,
					) {
						i := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
							Bounds:        start.Range(telem.TimeStampMax),
							Channels:      []cesium.ChannelKey{dataKey},
							AutoChunkSize: 10,
						}))
						Expect(i.SeekFirst(ctx)).To(BeTrue())
						Expect(i.Next(ctx, cesium.AutoSpan)).To(BeTrue())
						s := SeriesAt(i.Value(), 0)
						Expect(s).To(MatchSeriesData(telem.NewSeries(expected)))
						all := MustSucceed(db.Read(ctx, telem.TimeRangeMax, dataKey))
						Expect(s.Alignment).
							To(Equal(SeriesAt(all, 0).Alignment.AddSamples(alignment)))
						Expect(i.Close()).To(Succeed())
					},
					Entry(
						"start on a sample",
						8*telem.SecondTS,
						[]int64{2, 3, 4},
						uint32(2),
					),
					// A start between two samples must skip the earlier one rather than
					// return it under the later one's alignment.
					Entry(
						"start between samples",
						8*telem.SecondTS+1,
						[]int64{3, 4},
						uint32(3),
					),
					Entry(
						"start before every sample",
						telem.SecondTS,
						[]int64{0, 1, 2, 3, 4},
						uint32(0),
					),
				)

				// A start between two samples makes every chunk end land between two
				// samples as well, which is where a chunk can repeat or drop one. An
				// end that lands on a sample must leave that sample out.
				DescribeTable(
					"should return every sample once across auto-span chunks",
					func(ctx SpecContext,
						bounds telem.TimeRange,
						chunk int64,
						expected []int64,
					) {
						i := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
							Bounds:        bounds,
							Channels:      []cesium.ChannelKey{dataKey},
							AutoChunkSize: chunk,
						}))
						Expect(i.SeekFirst(ctx)).To(BeTrue())
						var got []int64
						for i.Next(ctx, cesium.AutoSpan) {
							for _, s := range i.Value().RawSeries() {
								got = append(
									got,
									s.Unmarshal[int64]()...,
								)
							}
						}
						Expect(i.Close()).To(Succeed())
						Expect(got).To(Equal(expected))
					},
					Entry(
						"one sample per chunk",
						(4*telem.SecondTS+1).Range(telem.TimeStampMax),
						int64(1),
						[]int64{1, 2, 3, 4},
					),
					Entry(
						"two samples per chunk",
						(4*telem.SecondTS+1).Range(telem.TimeStampMax),
						int64(2),
						[]int64{1, 2, 3, 4},
					),
					Entry(
						"three samples per chunk",
						(4*telem.SecondTS+1).Range(telem.TimeStampMax),
						int64(3),
						[]int64{1, 2, 3, 4},
					),
					Entry(
						"chunk reaching the upper bound",
						telem.SecondTS.Range(8*telem.SecondTS),
						int64(3),
						[]int64{0, 1},
					),
				)

				// Each value equals the index of the sample holding it, so a chunk is
				// aligned correctly when its alignment equals its first value.
				DescribeTable(
					"should align a backward auto-span read with the samples it returns",
					func(ctx SpecContext,
						bounds telem.TimeRange,
						chunk int64,
						expected []int64,
					) {
						i := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
							Bounds:        bounds,
							Channels:      []cesium.ChannelKey{dataKey},
							AutoChunkSize: chunk,
						}))
						all := MustSucceed(db.Read(ctx, telem.TimeRangeMax, dataKey))
						base := SeriesAt(all, 0).Alignment
						Expect(i.SeekLast(ctx)).To(BeTrue())
						var got []int64
						// Chunks arrive newest first, so each one goes in front of the
						// ones already read.
						for i.Prev(ctx, cesium.AutoSpan) {
							var batch []int64
							for _, s := range i.Value().RawSeries() {
								vals := s.Unmarshal[int64]()
								Expect(s.Alignment).
									To(Equal(base.AddSamples(uint32(vals[0]))))
								batch = append(batch, vals...)
							}
							got = append(batch, got...)
						}
						Expect(i.Close()).To(Succeed())
						Expect(got).To(Equal(expected))
					},
					Entry(
						"chunk smaller than the domain",
						telem.SecondTS.Range(telem.TimeStampMax),
						int64(2),
						[]int64{0, 1, 2, 3, 4},
					),
					Entry(
						"chunk larger than the domain",
						telem.SecondTS.Range(telem.TimeStampMax),
						int64(10),
						[]int64{0, 1, 2, 3, 4},
					),
					// A chunk start between two samples is where the same sample can
					// reach two chunks.
					Entry(
						"chunk boundary between samples",
						telem.SecondTS.Range(10*telem.SecondTS),
						int64(1),
						[]int64{0, 1, 2},
					),
					Entry(
						"chunk reaching the lower bound",
						(4*telem.SecondTS+1).Range(telem.TimeStampMax),
						int64(2),
						[]int64{1, 2, 3, 4},
					),
				)

				// Both directions close a chunk on a sample: forward on the first
				// sample it leaves out, backward on the first sample it holds. The
				// chunks then tile the data without a gap or an overlap.
				DescribeTable(
					"should close every chunk on a sample",
					func(ctx SpecContext, fwd bool, expected []telem.TimeRange) {
						i := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
							Bounds:        telem.SecondTS.Range(telem.TimeStampMax),
							Channels:      []cesium.ChannelKey{dataKey},
							AutoChunkSize: 2,
						}))
						var got []telem.TimeRange
						if fwd {
							Expect(i.SeekFirst(ctx)).To(BeTrue())
							for i.Next(ctx, cesium.AutoSpan) {
								got = append(got, SeriesAt(i.Value(), 0).TimeRange)
							}
						} else {
							Expect(i.SeekLast(ctx)).To(BeTrue())
							for i.Prev(ctx, cesium.AutoSpan) {
								got = append(
									[]telem.TimeRange{
										SeriesAt(i.Value(), 0).TimeRange,
									},
									got...,
								)
							}
						}
						// An exhausted auto-span read is not a failure.
						Expect(i.Error()).To(Succeed())
						Expect(i.Close()).To(Succeed())
						Expect(got).To(Equal(expected))
					},
					Entry("forward", true, []telem.TimeRange{
						(4 * telem.SecondTS).Range(8 * telem.SecondTS),
						(8 * telem.SecondTS).Range(12 * telem.SecondTS),
						(12 * telem.SecondTS).Range(12*telem.SecondTS + 1),
					}),
					Entry("backward", false, []telem.TimeRange{
						(4 * telem.SecondTS).Range(6 * telem.SecondTS),
						(6 * telem.SecondTS).Range(10 * telem.SecondTS),
						(10 * telem.SecondTS).Range(12*telem.SecondTS + 1),
					}),
				)
			})

			// A chunk that runs out of samples before it is full must stop at the next
			// domain rather than consume it, or the samples it holds are lost.
			Describe("Auto-span across a domain gap", func() {
				var idxKey, dataKey cesium.ChannelKey
				BeforeAll(func(ctx SpecContext) {
					ShouldNotLeakGoroutines()
					idxKey, dataKey = GenerateChannelKey(), GenerateChannelKey()
					types := map[cesium.ChannelKey]telem.DataType{
						idxKey:  telem.TimestampT,
						dataKey: telem.Int64T,
					}
					write := func(start telem.TimeStamp, ts, vals telem.Series) {
						GinkgoHelper()
						w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
							Types:    types,
							Channels: []cesium.ChannelKey{idxKey, dataKey},
							Clock:    idxKey,
							Start:    start,
						}))
						mustWrite(ctx, w, telem.MultiFrame(
							[]cesium.ChannelKey{idxKey, dataKey},
							[]telem.Series{ts, vals},
						))
						mustCommit(ctx, w)
						Expect(w.Close(ctx)).To(Succeed())
					}
					write(
						telem.SecondTS,
						telem.NewSeriesSecondsTSV(4, 6, 8, 10, 12),
						telem.NewSeriesV[int64](0, 1, 2, 3, 4),
					)
					write(
						30*telem.SecondTS,
						telem.NewSeriesSecondsTSV(30, 32, 34),
						telem.NewSeriesV[int64](5, 6, 7),
					)
					write(
						50*telem.SecondTS,
						telem.NewSeriesSecondsTSV(52),
						telem.NewSeriesV[int64](8),
					)
				})

				DescribeTable(
					"should read every sample after the gap",
					func(ctx SpecContext,
						start telem.TimeStamp,
						chunk int64,
						expected []int64,
					) {
						i := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
							Bounds:        start.Range(60 * telem.SecondTS),
							Channels:      []cesium.ChannelKey{dataKey},
							AutoChunkSize: chunk,
						}))
						Expect(i.SeekFirst(ctx)).To(BeTrue())
						var got []int64
						for i.Next(ctx, cesium.AutoSpan) {
							for _, s := range i.Value().RawSeries() {
								got = append(got, s.Unmarshal[int64]()...)
							}
						}
						Expect(i.Close()).To(Succeed())
						Expect(got).To(Equal(expected))
					},
					Entry(
						"chunk smaller than the gap",
						10*telem.SecondTS+1,
						int64(2),
						[]int64{4, 5, 6, 7, 8},
					),
					Entry(
						"chunk spanning the gap",
						8*telem.SecondTS+1,
						int64(3),
						[]int64{3, 4, 5, 6, 7, 8},
					),
				)

				// Reading backwards, a chunk that reaches past the start of a domain
				// must stop there instead of consuming the one before it.
				DescribeTable(
					"should read every sample before the gap",
					func(ctx SpecContext,
						start telem.TimeStamp,
						chunk int64,
						expected []int64,
					) {
						i := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
							Bounds:        start.Range(60 * telem.SecondTS),
							Channels:      []cesium.ChannelKey{dataKey},
							AutoChunkSize: chunk,
						}))
						Expect(i.SeekLast(ctx)).To(BeTrue())
						var got []int64
						// Chunks arrive newest first, so each one goes in front of the
						// ones already read.
						for i.Prev(ctx, cesium.AutoSpan) {
							frame := i.Value()
							batch := make([]int64, 0, frame.Len())
							for _, s := range frame.RawSeries() {
								batch = append(
									batch,
									s.Unmarshal[int64]()...,
								)
							}
							got = append(batch, got...)
						}
						Expect(i.Close()).To(Succeed())
						Expect(got).To(Equal(expected))
					},
					Entry(
						"chunk smaller than the gap",
						10*telem.SecondTS+1,
						int64(2),
						[]int64{4, 5, 6, 7, 8},
					),
					Entry(
						"chunk spanning the gap",
						8*telem.SecondTS+1,
						int64(3),
						[]int64{3, 4, 5, 6, 7, 8},
					),
					Entry(
						"chunk wider than every domain",
						telem.SecondTS,
						int64(9),
						[]int64{0, 1, 2, 3, 4, 5, 6, 7, 8},
					),
				)
			})

			// Chunk ends land between samples here too, but the read must also carry
			// its count across the gap between the two domains.
			Describe("Auto-span chunks inside a domain", func() {
				var dataKey cesium.ChannelKey
				BeforeAll(func(ctx SpecContext) {
					ShouldNotLeakGoroutines()
					idxKey := GenerateChannelKey()
					dataKey = GenerateChannelKey()
					types := map[cesium.ChannelKey]telem.DataType{
						idxKey:  telem.TimestampT,
						dataKey: telem.Int64T,
					}
					write := func(start telem.TimeStamp, ts, vals telem.Series) {
						GinkgoHelper()
						w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
							Types:    types,
							Channels: []cesium.ChannelKey{idxKey, dataKey},
							Clock:    idxKey,
							Start:    start,
						}))
						mustWrite(ctx, w, telem.MultiFrame(
							[]cesium.ChannelKey{idxKey, dataKey},
							[]telem.Series{ts, vals},
						))
						mustCommit(ctx, w)
						Expect(w.Close(ctx)).To(Succeed())
					}
					write(
						telem.SecondTS,
						telem.NewSeriesSecondsTSV(4, 6, 8, 10, 12, 14, 16),
						telem.NewSeriesV[int64](0, 1, 2, 3, 4, 5, 6),
					)
					write(
						100*telem.SecondTS,
						telem.NewSeriesSecondsTSV(100, 102),
						telem.NewSeriesV[int64](7, 8),
					)
				})

				DescribeTable(
					"should return every sample once across two domains",
					func(ctx SpecContext, chunk int64) {
						i := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
							Bounds: (4*telem.SecondTS + 1).
								Range(200 * telem.SecondTS),
							Channels:      []cesium.ChannelKey{dataKey},
							AutoChunkSize: chunk,
						}))
						Expect(i.SeekFirst(ctx)).To(BeTrue())
						var got []int64
						for i.Next(ctx, cesium.AutoSpan) {
							for _, s := range i.Value().RawSeries() {
								got = append(
									got,
									s.Unmarshal[int64]()...,
								)
							}
						}
						Expect(i.Close()).To(Succeed())
						Expect(got).To(Equal([]int64{1, 2, 3, 4, 5, 6, 7, 8}))
					},
					Entry("one sample per chunk", int64(1)),
					Entry("three samples per chunk", int64(3)),
					Entry("a chunk wider than the first domain", int64(8)),
				)
			})

			Describe("Variable Channels", func() {
				var (
					varIdxKey  cesium.ChannelKey
					varDataKey cesium.ChannelKey
				)
				BeforeAll(func(ctx SpecContext) {
					ShouldNotLeakGoroutines()
					varIdxKey = GenerateChannelKey()
					varDataKey = GenerateChannelKey()
					chs := []testutil.Channel{
						{Key: varIdxKey, IsIndex: true, DataType: telem.TimestampT},
						{Key: varDataKey, Index: varIdxKey, DataType: telem.StringT},
					}
					Expect(write(ctx, db, 100*telem.SecondTS, telem.MultiFrame(
						[]cesium.ChannelKey{varIdxKey, varDataKey},
						[]telem.Series{
							telem.NewSeriesSecondsTSV(
								100,
								101,
								102,
								103,
								104,
								105,
								106,
								107,
								108,
								109,
							),
							telem.NewSeriesV(
								"s0",
								"s1",
								"s2",
								"s3",
								"s4",
								"s5",
								"s6",
								"s7",
								"s8",
								"s9",
							),
						},
					), chs...)).To(Succeed())
				})
				It("Should iterate forward through all data", func(ctx SpecContext) {
					i := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
						Bounds:   (100 * telem.SecondTS).Range(110 * telem.SecondTS),
						Channels: []cesium.ChannelKey{varDataKey},
					}))
					Expect(i.SeekFirst(ctx)).To(BeTrue())
					Expect(i.Next(ctx, telem.TimeSpanMax)).To(BeTrue())
					Expect(
						i.Value().Get(varDataKey).Series[0].Len(),
					).To(Equal(int64(10)))
					Expect(i.Close()).To(Succeed())
				})
				It("Should iterate backward through all data", func(ctx SpecContext) {
					i := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
						Bounds:   (100 * telem.SecondTS).Range(110 * telem.SecondTS),
						Channels: []cesium.ChannelKey{varDataKey},
					}))
					Expect(i.SeekLast(ctx)).To(BeTrue())
					Expect(i.Prev(ctx, telem.TimeSpanMax)).To(BeTrue())
					Expect(
						i.Value().Get(varDataKey).Series[0].Len(),
					).To(Equal(int64(10)))
					Expect(i.Close()).To(Succeed())
				})
				It("Should read a sub-range of data", func(ctx SpecContext) {
					i := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
						Bounds:   (102 * telem.SecondTS).Range(106 * telem.SecondTS),
						Channels: []cesium.ChannelKey{varDataKey},
					}))
					Expect(i.SeekFirst(ctx)).To(BeTrue())
					Expect(i.Next(ctx, telem.TimeSpanMax)).To(BeTrue())
					Expect(
						i.Value().Get(varDataKey).Series[0].Unmarshal[string](),
					).To(
						Equal([]string{"s2", "s3", "s4", "s5"}),
					)
					Expect(i.Close()).To(Succeed())
				})
				It("Should SeekGE to a specific timestamp", func(ctx SpecContext) {
					i := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
						Bounds:   (100 * telem.SecondTS).Range(110 * telem.SecondTS),
						Channels: []cesium.ChannelKey{varDataKey},
					}))
					Expect(i.SeekGE(ctx, 105*telem.SecondTS)).To(BeTrue())
					Expect(i.Next(ctx, 3*telem.Second)).To(BeTrue())
					Expect(
						i.Value().Get(varDataKey).Series[0].Unmarshal[string](),
					).To(
						Equal([]string{"s5", "s6", "s7"}),
					)
					Expect(i.Close()).To(Succeed())
				})
				It("Should iterate alongside fixed channels", func(ctx SpecContext) {
					var (
						mixIdx   = GenerateChannelKey()
						fixedKey = GenerateChannelKey()
						varKey   = GenerateChannelKey()
					)
					chs := []testutil.Channel{
						{
							Key:      mixIdx,
							IsIndex:  true,
							DataType: telem.TimestampT,
						},
						{
							Key:      fixedKey,
							Index:    mixIdx,
							DataType: telem.Int64T,
						},
						{
							Key:      varKey,
							Index:    mixIdx,
							DataType: telem.StringT,
						},
					}
					Expect(write(ctx, db, 200*telem.SecondTS, telem.MultiFrame(
						[]cesium.ChannelKey{mixIdx, fixedKey, varKey},
						[]telem.Series{
							telem.NewSeriesSecondsTSV(
								200,
								201,
								202,
								203,
								204,
								205,
								206,
								207,
								208,
								209,
							),
							telem.NewSeriesV[int64](0, 1, 2, 3, 4, 5, 6, 7, 8, 9),
							telem.NewSeriesV(
								"s0",
								"s1",
								"s2",
								"s3",
								"s4",
								"s5",
								"s6",
								"s7",
								"s8",
								"s9",
							),
						},
					), chs...)).To(Succeed())
					i := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
						Bounds:   (203 * telem.SecondTS).Range(207 * telem.SecondTS),
						Channels: []cesium.ChannelKey{varKey, fixedKey},
					}))
					Expect(i.SeekFirst(ctx)).To(BeTrue())
					Expect(i.Next(ctx, telem.TimeSpanMax)).To(BeTrue())
					f := i.Value()
					Expect(f.Get(varKey).Series[0].Unmarshal[string]()).To(
						Equal([]string{"s3", "s4", "s5", "s6"}),
					)
					Expect(f.Get(fixedKey).Series[0].Unmarshal[int64]()).To(
						Equal([]int64{3, 4, 5, 6}),
					)
					Expect(i.Close()).To(Succeed())
				})
			})

			Describe("Chunks", func() {
				var (
					idxA, dataA, idxB, dataB cesium.ChannelKey
					opened                   int
				)
				// open opens an empty DB with opts in a new directory of fs.
				open := func(ctx SpecContext, opts ...cesium.Option) *cesium.DB {
					GinkgoHelper()
					opened++
					sub := MustSucceed(fs.Sub("chunks_" + strconv.Itoa(opened)))
					return mustOpenDBOnFS(ctx, sub, opts...)
				}
				// openOld opens a DB with opts on a new directory of fs that holds an
				// old
				// root: an index with stamps, and a data channel on it with samples.
				// Only an old root holds equal stamps, as the pointer log refuses them
				// in a write and keeps them in a conversion.
				openOld := func(
					ctx SpecContext,
					stamps, samples telem.Series,
					opts ...cesium.Option,
				) (*cesium.DB, cesium.ChannelKey, cesium.ChannelKey) {
					GinkgoHelper()
					opened++
					sub := MustSucceed(fs.Sub("chunks_" + strconv.Itoa(opened)))
					idx, data := GenerateChannelKey(), GenerateChannelKey()
					tr := telem.TimeRange{
						Start: stamps.ValueAt[telem.TimeStamp](0),
						End:   stamps.ValueAt[telem.TimeStamp](int(stamps.Len())-1) + 1,
					}
					Expect(oldlayout.Write(
						sub,
						oldKey(oldlayout.Channel{
							Key:      idx,
							Index:    idx,
							IsIndex:  true,
							DataType: telem.TimestampT,
						}, tr, stamps),
						oldKey(oldlayout.Channel{
							Key:      data,
							Index:    idx,
							DataType: samples.DataType,
						}, tr, samples),
					)).To(Succeed())
					return mustOpenDBOnFS(ctx, sub, opts...), idx, data
				}
				// openAB opens a DB with opts that holds two indexes with a data
				// channel on each.
				openAB := func(ctx SpecContext, opts ...cesium.Option) *cesium.DB {
					GinkgoHelper()
					pdb := open(ctx, opts...)
					idxA, dataA = GenerateChannelKey(), GenerateChannelKey()
					idxB, dataB = GenerateChannelKey(), GenerateChannelKey()
					chs := []testutil.Channel{
						{
							Key:      idxA,
							IsIndex:  true,
							DataType: telem.TimestampT,
						},
						{
							Key:      dataA,
							Index:    idxA,
							DataType: telem.Int64T,
						},
						{
							Key:      idxB,
							IsIndex:  true,
							DataType: telem.TimestampT,
						},
						{
							Key:      dataB,
							Index:    idxB,
							DataType: telem.Int64T,
						},
					}
					Expect(write(ctx, pdb, telem.SecondTS, telem.MultiFrame(
						[]cesium.ChannelKey{idxA, dataA},
						[]telem.Series{
							telem.NewSeriesSecondsTSV(1, 2, 3, 4, 5, 6),
							telem.NewSeriesV[int64](10, 20, 30, 40, 50, 60),
						},
					), chs...)).To(Succeed())
					Expect(write(ctx, pdb, 2*telem.SecondTS, telem.MultiFrame(
						[]cesium.ChannelKey{idxB, dataB},
						[]telem.Series{
							telem.NewSeriesSecondsTSV(2, 4, 6),
							telem.NewSeriesV[int64](100, 200, 300),
						},
					), chs...)).To(Succeed())
					return pdb
				}

				// chunks runs seek, then a Next of 10 seconds, or a Prev when prev is
				// true, and returns the samples of the data channels in each chunk of
				// the read.
				chunks := func(
					ctx context.Context,
					pdb *cesium.DB,
					cfg cesium.IteratorConfig,
					seek func(*cesium.Iterator, context.Context) bool,
					prev bool,
					data ...cesium.ChannelKey,
				) [][]int64 {
					GinkgoHelper()
					it := MustSucceed(pdb.OpenIterator(cfg))
					Expect(seek(it, ctx)).To(BeTrue())
					// maxChunks ends a read that never moves on. No spec has as many
					// samples.
					const maxChunks = 100
					var chunks [][]int64
					emit := func(fr cesium.Frame) error {
						var chunk []int64
						for key, series := range fr.Entries() {
							if slices.Contains(data, key) {
								chunk = append(chunk, series.Unmarshal[int64]()...)
							}
						}
						if len(chunks) == maxChunks {
							return xerrors.Newf(
								"the read sent over %d chunks",
								maxChunks,
							)
						}
						chunks = append(chunks, chunk)
						return nil
					}
					read := it.NextChunks
					if prev {
						read = it.PrevChunks
					}
					Expect(read(ctx, 10*telem.Second, emit)).To(BeTrue())
					Expect(it.Close()).To(Succeed())
					return chunks
				}

				DescribeTable(
					"Should send a fixed span as one response per chunk of at most "+
						"the chunk size, summed over the channels, in time order",
					func(
						ctx SpecContext,
						seek func(*cesium.Iterator, context.Context) bool,
						prev bool,
					) {
						pdb := openAB(ctx, cesium.WithChunkSize(8))
						Expect(chunks(
							ctx,
							pdb,
							cesium.IteratorConfig{
								Bounds: telem.TimeRangeMax,
								Channels: []cesium.ChannelKey{
									idxA,
									dataA,
									idxB,
									dataB,
								},
							},
							seek,
							prev,
							dataA,
							dataB,
						)).To(Equal([][]int64{
							{10, 20, 100},
							{30, 40, 200},
							{50, 60, 300},
						}))
					},
					Entry(
						"Next",
						(*cesium.Iterator).SeekFirst,
						false,
					),
					Entry(
						"Prev",
						(*cesium.Iterator).SeekLast,
						true,
					),
				)

				DescribeTable(
					"Should return false and the error of emit, and emit nothing after it",
					func(
						ctx SpecContext,
						seek func(*cesium.Iterator, context.Context) bool,
						prev bool,
						span telem.TimeSpan,
					) {
						pdb := openAB(ctx, cesium.WithChunkSize(8))
						it := MustSucceed(pdb.OpenIterator(cesium.IteratorConfig{
							Bounds: telem.TimeRangeMax,
							Channels: []cesium.ChannelKey{
								idxA,
								dataA,
								idxB,
								dataB,
							},
						}))
						Expect(seek(it, ctx)).To(BeTrue())
						errEmit := xerrors.New("emit failed")
						emitted := 0
						read := it.NextChunks
						if prev {
							read = it.PrevChunks
						}
						ok, err := read(ctx, span, func(cesium.Frame) error {
							emitted++
							return errEmit
						})
						Expect(ok).To(BeFalse())
						Expect(err).To(MatchError(errEmit))
						Expect(emitted).To(Equal(1))
						Expect(it.Close()).To(Succeed())
					},
					Entry(
						"Next of a fixed span",
						(*cesium.Iterator).SeekFirst,
						false,
						10*telem.Second,
					),
					Entry(
						"Prev of a fixed span",
						(*cesium.Iterator).SeekLast,
						true,
						10*telem.Second,
					),
					Entry(
						"Next of AutoSpan",
						(*cesium.Iterator).SeekFirst,
						false,
						cesium.AutoSpan,
					),
					Entry(
						"Prev of AutoSpan",
						(*cesium.Iterator).SeekLast,
						true,
						cesium.AutoSpan,
					),
				)

				DescribeTable(
					"Should split a strided fixed span into chunks that keep the samples "+
						"of one read",
					func(
						ctx SpecContext,
						seek func(*cesium.Iterator, context.Context) bool,
						prev bool,
					) {
						read := func(opts ...cesium.Option) [][]int64 {
							GinkgoHelper()
							pdb := openAB(ctx, opts...)
							cfg := cesium.IteratorConfig{
								Bounds:   telem.TimeRangeMax,
								Channels: []cesium.ChannelKey{idxA, dataA},
								Reduction: telem.Reduction{
									Variant: telem.StrideReduction{Factor: 2},
								},
							}
							return chunks(
								ctx,
								pdb,
								cfg,
								seek,
								prev,
								dataA,
							)
						}
						Expect(read()).To(Equal([][]int64{{10, 30, 50}}))
						Expect(read(cesium.WithChunkSize(4))).
							To(Equal([][]int64{{10}, {30}, {50}}))
					},
					Entry(
						"Next",
						(*cesium.Iterator).SeekFirst,
						false,
					),
					Entry(
						"Prev",
						(*cesium.Iterator).SeekLast,
						true,
					),
				)

				DescribeTable(
					"Should end each chunk after a run of equal timestamps",
					func(
						ctx SpecContext,
						seek func(*cesium.Iterator, context.Context) bool,
						prev bool,
					) {
						pdb, idx, data := openOld(
							ctx,
							telem.NewSeriesSecondsTSV(1, 2, 2, 2, 3),
							telem.NewSeriesV[int64](10, 20, 30, 40, 50),
							cesium.WithChunkSize(2),
						)
						read := chunks(
							ctx,
							pdb,
							cesium.IteratorConfig{
								Bounds:   telem.TimeRangeMax,
								Channels: []cesium.ChannelKey{idx, data},
							},
							seek,
							prev,
							data,
						)
						Expect(slices.Concat(read...)).
							To(Equal([]int64{10, 20, 30, 40, 50}))
					},
					Entry(
						"Next",
						(*cesium.Iterator).SeekFirst,
						false,
					),
					Entry(
						"Prev",
						(*cesium.Iterator).SeekLast,
						true,
					),
				)

				DescribeTable(
					"Should keep reading a channel after a chunk that holds none of "+
						"its samples",
					func(
						ctx SpecContext,
						seek func(*cesium.Iterator, context.Context) bool,
						prev bool,
					) {
						pdb := openAB(ctx, cesium.WithChunkSize(4))
						cfg := cesium.IteratorConfig{
							Bounds:   telem.TimeRangeMax,
							Channels: []cesium.ChannelKey{idxA, dataA, idxB, dataB},
						}
						read := func(data cesium.ChannelKey) []int64 {
							GinkgoHelper()
							return slices.Concat(
								chunks(
									ctx,
									pdb,
									cfg,
									seek,
									prev,
									data,
								)...,
							)
						}
						Expect(read(dataA)).To(Equal([]int64{10, 20, 30, 40, 50, 60}))
						Expect(read(dataB)).To(Equal([]int64{100, 200, 300}))
					},
					Entry(
						"Next",
						(*cesium.Iterator).SeekFirst,
						false,
					),
					Entry(
						"Prev",
						(*cesium.Iterator).SeekLast,
						true,
					),
				)

				It("Should read every sample at a repeated timestamp", func(
					ctx SpecContext,
				) {
					pdb, _, data := openOld(
						ctx,
						telem.NewSeriesSecondsTSV(1, 2, 2, 2, 3),
						telem.NewSeriesV[int64](10, 20, 30, 40, 50),
					)
					f := MustSucceed(pdb.Read(
						ctx,
						(2 * telem.SecondTS).Range(3*telem.SecondTS),
						data,
					))
					Expect(SeriesAt(f, 0)).To(MatchSeriesData(
						telem.NewSeriesV[int64](20, 30, 40),
					))
				})

				It("Should end a read before a repeated timestamp", func(
					ctx SpecContext,
				) {
					pdb, _, data := openOld(
						ctx,
						telem.NewSeriesSecondsTSV(1, 2, 2, 2, 3),
						telem.NewSeriesV[int64](10, 20, 30, 40, 50),
					)
					f := MustSucceed(pdb.Read(
						ctx,
						(1 * telem.SecondTS).Range(2*telem.SecondTS),
						data,
					))
					Expect(SeriesAt(f, 0)).To(MatchSeriesData(
						telem.NewSeriesV[int64](10),
					))
				})

				DescribeTable(
					"Should read a repeated timestamp once across auto-span chunks",
					func(ctx SpecContext, chunk int64, backward bool) {
						pdb, _, data := openOld(
							ctx,
							telem.NewSeriesSecondsTSV(1, 2, 2, 2, 3),
							telem.NewSeriesV[int64](10, 20, 30, 40, 50),
						)
						i := MustSucceed(pdb.OpenIterator(cesium.IteratorConfig{
							Bounds:        telem.TimeRangeMax,
							Channels:      []cesium.ChannelKey{data},
							AutoChunkSize: chunk,
						}))
						var got []int64
						if backward {
							Expect(i.SeekLast(ctx)).To(BeTrue())
							for i.Prev(ctx, cesium.AutoSpan) {
								batch := make([]int64, 0, i.Value().Len())
								for _, s := range i.Value().RawSeries() {
									batch = append(batch, s.Unmarshal[int64]()...)
								}
								got = append(batch, got...)
								Expect(len(got)).To(BeNumerically("<=", 5))
							}
						} else {
							Expect(i.SeekFirst(ctx)).To(BeTrue())
							for i.Next(ctx, cesium.AutoSpan) {
								for _, s := range i.Value().RawSeries() {
									got = append(got, s.Unmarshal[int64]()...)
								}
								Expect(len(got)).To(BeNumerically("<=", 5))
							}
						}
						Expect(i.Close()).To(Succeed())
						Expect(got).To(Equal([]int64{10, 20, 30, 40, 50}))
					},
					Entry("Next, one sample per chunk", int64(1), false),
					Entry("Next, two samples per chunk", int64(2), false),
					Entry("Next, three samples per chunk", int64(3), false),
					Entry("Prev, one sample per chunk", int64(1), true),
					Entry("Prev, two samples per chunk", int64(2), true),
					Entry("Prev, three samples per chunk", int64(3), true),
				)

				DescribeTable(
					"Should cut a chunk to its bytes, and not in a run of equal timestamps",
					func(ctx SpecContext, span telem.TimeSpan, backward bool) {
						// Each sample takes 10 bytes with its length, so 24 bytes hold
						// two.
						all := []string{
							"1aaaaa",
							"2aaaaa",
							"3aaaaa",
							"4aaaaa",
							"5aaaaa",
						}
						pdb, _, data := openOld(
							ctx,
							telem.NewSeriesSecondsTSV(1, 2, 2, 2, 3),
							telem.NewSeriesV(all...),
							cesium.WithChunkSize(3),
						)
						i := MustOpen(pdb.OpenIterator(cesium.IteratorConfig{
							Bounds:   (1 * telem.SecondTS).Range(4 * telem.SecondTS),
							Channels: []cesium.ChannelKey{data},
						}))
						seek, move := i.SeekFirst, i.NextChunks
						if backward {
							seek, move = i.SeekLast, i.PrevChunks
						}
						Expect(seek(ctx)).To(BeTrue())
						var got [][]string
						emit := func(fr cesium.Frame) error {
							chunk := make([]string, 0, len(all))
							for _, s := range fr.RawSeries() {
								chunk = append(chunk, s.Unmarshal[string]()...)
							}
							if len(chunk) > 0 {
								got = append(got, chunk)
							}
							return nil
						}
						for MustSucceed(move(ctx, span, emit)) {
							Expect(len(got)).To(BeNumerically("<=", 5))
						}
						if backward && span == cesium.AutoSpan {
							slices.Reverse(got)
						}
						Expect(slices.Concat(got...)).To(Equal(all))
						Expect(got).To(ContainElement(ContainElements(all[1:4])))
						Expect(len(got)).To(BeNumerically(">", 1))
					},
					Entry("Next, auto span", cesium.AutoSpan, false),
					Entry("Prev, auto span", cesium.AutoSpan, true),
					Entry("Next, fixed span", telem.TimeSpanMax, false),
					Entry("Prev, fixed span", telem.TimeSpanMax, true),
				)

				DescribeTable(
					"Should keep a reduced group whole when a run crosses its edge",
					func(ctx SpecContext, backward bool) {
						pdb, _, data := openOld(
							ctx,
							telem.NewSeriesSecondsTSV(1, 2, 3, 4, 4, 5, 6, 7),
							telem.NewSeriesV[float64](0, 1, 2, 3, 4, 5, 6, 7),
						)
						i := MustSucceed(pdb.OpenIterator(cesium.IteratorConfig{
							Bounds:        telem.TimeRangeMax,
							Channels:      []cesium.ChannelKey{data},
							AutoChunkSize: 1,
							Reduction: telem.Reduction{Variant: telem.LimitReduction{
								Aggregation: telem.AggregationAverage,
								PointLimit:  4,
							}},
						}))
						var got []float64
						if backward {
							Expect(i.SeekLast(ctx)).To(BeTrue())
							for i.Prev(ctx, cesium.AutoSpan) {
								batch := make([]float64, 0, i.Value().Len())
								for _, s := range i.Value().RawSeries() {
									batch = append(batch, s.Unmarshal[float64]()...)
								}
								got = append(batch, got...)
								Expect(len(got)).To(BeNumerically("<=", 4))
							}
						} else {
							Expect(i.SeekFirst(ctx)).To(BeTrue())
							for i.Next(ctx, cesium.AutoSpan) {
								for _, s := range i.Value().RawSeries() {
									got = append(got, s.Unmarshal[float64]()...)
								}
								Expect(len(got)).To(BeNumerically("<=", 4))
							}
						}
						Expect(i.Close()).To(Succeed())
						Expect(got).To(Equal([]float64{0.5, 2.5, 4.5, 6.5}))
					},
					Entry("Next", false),
					Entry("Prev", true),
				)

				It("Should continue from a chunked Prev across domains", func(
					ctx SpecContext,
				) {
					pdb := open(ctx, cesium.WithChunkSize(2))
					idx, data := GenerateChannelKey(), GenerateChannelKey()
					chs := []testutil.Channel{
						{
							Key:      idx,
							IsIndex:  true,
							DataType: telem.TimestampT,
						},
						{
							Key:      data,
							Index:    idx,
							DataType: telem.Int64T,
						},
					}
					Expect(write(ctx, pdb, telem.SecondTS, telem.MultiFrame(
						[]cesium.ChannelKey{idx, data},
						[]telem.Series{
							telem.NewSeriesSecondsTSV(1, 2, 3),
							telem.NewSeriesV[int64](1, 2, 3),
						},
					), chs...)).To(Succeed())
					Expect(write(ctx, pdb, 10*telem.SecondTS, telem.MultiFrame(
						[]cesium.ChannelKey{idx, data},
						[]telem.Series{
							telem.NewSeriesSecondsTSV(10, 11, 12),
							telem.NewSeriesV[int64](10, 11, 12),
						},
					), chs...)).To(Succeed())
					i := MustSucceed(pdb.OpenIterator(cesium.IteratorConfig{
						Bounds:        telem.TimeRangeMax,
						Channels:      []cesium.ChannelKey{idx, data},
						AutoChunkSize: 1,
					}))
					values := func() []int64 {
						GinkgoHelper()
						series := i.Value().Get(data)
						out := make([]int64, 0, series.Len())
						for _, s := range series.Series {
							out = append(out, s.Unmarshal[int64]()...)
						}
						return out
					}
					Expect(i.SeekLast(ctx)).To(BeTrue())
					Expect(i.Prev(ctx, 5*telem.Second)).To(BeTrue())
					Expect(values()).To(Equal([]int64{10, 11, 12}))
					Expect(i.Prev(ctx, 10*telem.Second)).To(BeTrue())
					Expect(values()).To(Equal([]int64{1, 2, 3}))
					Expect(i.Next(ctx, 4*telem.Second)).To(BeTrue())
					Expect(values()).To(Equal([]int64{10, 11}))
					Expect(i.Prev(ctx, cesium.AutoSpan)).To(BeTrue())
					Expect(values()).To(Equal([]int64{3}))
					Expect(i.Close()).To(Succeed())
				})

				It("Should keep the view start of a chunked Next", func(
					ctx SpecContext,
				) {
					pdb := openAB(ctx, cesium.WithChunkSize(4))
					i := MustSucceed(pdb.OpenIterator(cesium.IteratorConfig{
						Bounds:   telem.TimeRangeMax,
						Channels: []cesium.ChannelKey{idxA, dataA},
					}))
					Expect(i.SeekFirst(ctx)).To(BeTrue())
					Expect(i.Next(ctx, 10*telem.Second)).To(BeTrue())
					Expect(i.Value().Get(dataA).Series).To(HaveLen(3))
					Expect(i.Prev(ctx, 5*telem.Second)).To(BeFalse())
					Expect(i.Close()).To(Succeed())
				})

				It(
					"Should return false for a fixed span with no channels",
					func(ctx SpecContext) {
						i := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
							Bounds: telem.TimeRangeMax,
						}))
						Expect(i.Next(ctx, 10*telem.Second)).To(BeFalse())
						Expect(i.Close()).To(Succeed())
					},
				)
			})

			Describe("Downsampling", func() {
				It("Should keep every n-th sample of each channel", func(
					ctx SpecContext,
				) {
					idxKey, dataKey := GenerateChannelKey(), GenerateChannelKey()
					chs := []testutil.Channel{
						{Key: idxKey, IsIndex: true, DataType: telem.TimestampT},
						{Key: dataKey, Index: idxKey, DataType: telem.Int64T},
					}
					Expect(write(ctx, db, telem.SecondTS, telem.MultiFrame(
						[]cesium.ChannelKey{idxKey, dataKey},
						[]telem.Series{
							telem.NewSeriesSecondsTSV(1, 2, 3, 4, 5, 6),
							telem.NewSeriesV[int64](10, 20, 30, 40, 50, 60),
						},
					), chs...)).To(Succeed())
					i := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
						Bounds:   telem.TimeRangeMax,
						Channels: []cesium.ChannelKey{idxKey, dataKey},
						Reduction: telem.Reduction{
							Variant: telem.StrideReduction{Factor: 3},
						},
					}))
					Expect(i.SeekFirst(ctx)).To(BeTrue())
					Expect(i.Next(ctx, 10*telem.Second)).To(BeTrue())
					f := i.Value()
					Expect(
						f.Get(idxKey).Series[0].Unmarshal[telem.TimeStamp](),
					).To(Equal([]telem.TimeStamp{telem.SecondTS, 4 * telem.SecondTS}))
					Expect(f.Get(dataKey).Series[0].Unmarshal[int64]()).To(
						Equal([]int64{10, 40}),
					)
					Expect(i.Close()).To(Succeed())
				})

				It(
					"Should reduce the channels of each index over that index's groups",
					func(
						ctx SpecContext,
					) {
						fastIdx, fastData := GenerateChannelKey(), GenerateChannelKey()
						slowIdx, slowData := GenerateChannelKey(), GenerateChannelKey()
						chs := []testutil.Channel{
							{
								Key:      fastIdx,
								IsIndex:  true,
								DataType: telem.TimestampT,
							},
							{
								Key:      fastData,
								Index:    fastIdx,
								DataType: telem.Float32T,
							},
							{
								Key:      slowIdx,
								IsIndex:  true,
								DataType: telem.TimestampT,
							},
							{
								Key:      slowData,
								Index:    slowIdx,
								DataType: telem.Float32T,
							},
						}
						// Both indexes span the same 100 seconds, at 100 and 20
						// samples.
						write := func(
							idx, data cesium.ChannelKey,
							count int,
							step telem.TimeSpan,
						) {
							GinkgoHelper()
							stamps := make([]telem.TimeStamp, count)
							values := make([]float32, count)
							for j := range count {
								stamps[j] = telem.SecondTS.Add(telem.TimeSpan(j) * step)
								values[j] = float32(j)
							}
							Expect(write(ctx, db, telem.SecondTS, telem.MultiFrame(
								[]cesium.ChannelKey{idx, data},
								[]telem.Series{
									telem.NewSeries(stamps),
									telem.NewSeries(values),
								},
							), chs...)).To(Succeed())
						}
						write(fastIdx, fastData, 100, telem.Second)
						write(slowIdx, slowData, 20, 5*telem.Second)
						i := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
							Bounds: telem.TimeRangeMax,
							Channels: []cesium.ChannelKey{
								fastIdx,
								fastData,
								slowIdx,
								slowData,
							},
							Reduction: telem.Reduction{Variant: telem.LimitReduction{
								Aggregation: telem.AggregationMinMax,
								PointLimit:  10,
							}},
						}))
						Expect(i.SeekFirst(ctx)).To(BeTrue())
						Expect(i.Next(ctx, cesium.AutoSpan)).To(BeTrue())
						f := i.Value()
						fast, slow := f.Get(fastData).Series[0], f.Get(slowData).Series[0]
						Expect(fast.Unmarshal[float32]()).To(HaveLen(10))
						Expect(fast.AlignmentMultiple).To(Equal(uint32(10)))
						Expect(slow.Unmarshal[float32]()).To(HaveLen(10))
						Expect(slow.AlignmentMultiple).To(Equal(uint32(2)))
						Expect(f.Get(fastIdx).Series[0].AlignmentBounds()).
							To(Equal(fast.AlignmentBounds()))
						Expect(f.Get(slowIdx).Series[0].AlignmentBounds()).
							To(Equal(slow.AlignmentBounds()))
						Expect(i.Close()).To(Succeed())
					},
				)
			})

			Describe("Open", func() {
				It("Should reject a negative auto chunk size", func(ctx SpecContext) {
					key := GenerateChannelKey()
					Expect(db.OpenIterator(cesium.IteratorConfig{
						Bounds:        telem.TimeRangeMax,
						Channels:      []cesium.ChannelKey{key},
						AutoChunkSize: -1,
					})).Error().To(
						MatchError(
							ContainSubstring("auto_chunk_size: must be positive"),
						),
					)
				})
			})

			Describe("Close", func() {
				It(
					"Should not allow operations on a closed iterator",
					func(ctx SpecContext) {
						key := GenerateChannelKey()
						i := MustSucceed(
							db.OpenIterator(
								cesium.IteratorConfig{
									Bounds:   telem.TimeRangeMax,
									Channels: []channel.Key{key},
								},
							),
						)
						Expect(i.Close()).To(Succeed())
						Expect(i.Valid()).To(BeFalse())
						Expect(i.SeekFirst(ctx)).To(BeFalse())
						Expect(i.Valid()).To(BeFalse())
						Expect(i.Error()).To(MatchError(cesium.ErrIteratorClosed))
						Expect(i.Close()).To(Succeed())
					},
				)

				DescribeTable(
					"Should end a chunked read whose caller closes the iterator",
					func(ctx SpecContext, size int64, moved bool, expected error) {
						chunked := mustOpenDBOnFS(
							ctx,
							openFS(),
							cesium.WithChunkSize(size),
						)
						key := GenerateChannelKey()
						Expect(writeSeries(
							ctx, chunked,
							key,
							10*telem.SecondTS,
							telem.NewSeriesSecondsTSV(10, 11, 12, 13),
							testutil.Channel{
								Key: key, IsIndex: true, DataType: telem.TimestampT,
							},
						)).To(Succeed())
						i := MustOpen(chunked.OpenIterator(cesium.IteratorConfig{
							Bounds:   telem.TimeRangeMax,
							Channels: []cesium.ChannelKey{key},
						}))
						Expect(i.SeekFirst(ctx)).To(BeTrue())
						emitted := 0
						ok, err := i.NextChunks(
							ctx, 10*telem.Second,
							func(cesium.Frame) error {
								emitted++
								return i.Close()
							},
						)
						Expect(ok).To(Equal(moved))
						if expected == nil {
							Expect(err).ToNot(HaveOccurred())
						} else {
							Expect(err).To(MatchError(expected))
						}
						Expect(emitted).To(Equal(1))
						Expect(i.Error()).To(MatchError(cesium.ErrIteratorClosed))
					},
					Entry(
						"before its last chunk",
						int64(2),
						false,
						cesium.ErrIteratorClosed,
					),
					Entry("in its last chunk", int64(100), true, nil),
				)

				It("Should close cleanly after a read of a channel with no data", func(
					ctx SpecContext,
				) {
					indexKey, dataKey := GenerateChannelKey(), GenerateChannelKey()
					chs := []testutil.Channel{
						{Key: indexKey, DataType: telem.TimestampT, IsIndex: true},
						{Key: dataKey, DataType: telem.Int64T, Index: indexKey},
					}
					Expect(write(ctx, db, 10*telem.SecondTS, telem.MultiFrame(
						[]cesium.ChannelKey{indexKey},
						[]telem.Series{telem.NewSeriesSecondsTSV(10, 11, 12)},
					), chs...)).To(Succeed())
					for _, keys := range [][]cesium.ChannelKey{
						{dataKey},
						{indexKey, dataKey},
					} {
						i := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
							Bounds:   telem.TimeRangeMax,
							Channels: keys,
						}))
						i.SeekFirst(ctx)
						for i.Next(ctx, cesium.AutoSpan) {
						}
						i.SeekLast(ctx)
						for i.Prev(ctx, cesium.AutoSpan) {
						}
						i.SeekFirst(ctx)
						for i.Next(ctx, telem.Second) {
						}
						Expect(i.Close()).To(Succeed())
					}
				})

				It(
					"Should read a data channel after Run refuses a Close",
					func(ctx SpecContext) {
						faulty := WrapFaultyFS(MustSucceed(fs.Sub("refused-close")))
						refusing := openDBOnFS(ctx, faulty)
						stop := StartRun(refusing.Run)
						indexKey, dataKey := GenerateChannelKey(), GenerateChannelKey()
						chs := []testutil.Channel{
							{
								Key:      indexKey,
								DataType: telem.TimestampT,
								IsIndex:  true,
							},
							{
								Key:      dataKey,
								DataType: telem.Int64T,
								Index:    indexKey,
							},
						}
						Expect(write(ctx, refusing, 10*telem.SecondTS, telem.MultiFrame(
							[]cesium.ChannelKey{indexKey, dataKey},
							[]telem.Series{
								telem.NewSeriesSecondsTSV(10, 11, 12),
								telem.NewSeriesV[int64](1, 2, 3),
							},
						), chs...)).To(Succeed())
						i := MustSucceed(refusing.OpenIterator(cesium.IteratorConfig{
							Bounds:   telem.TimeRangeMax,
							Channels: []cesium.ChannelKey{dataKey},
						}))
						Expect(refusing.Close(ctx)).To(MatchError(cesium.ErrOpen))
						Expect(i.SeekFirst(ctx)).To(BeTrue())
						Expect(i.Next(ctx, cesium.AutoSpan)).To(BeTrue())
						Expect(
							i.Value().Get(dataKey).Series[0],
						).To(MatchSeriesDataV[int64](1, 2, 3))
						Expect(i.Close()).To(Succeed())
						stop()
						Expect(refusing.Close(ctx)).To(Succeed())
						Expect(faulty.OpenFiles()).To(BeZero())
					},
				)

				It(
					"Should let the index of a data channel close after a failed open",
					func(ctx SpecContext) {
						sub := MustSucceed(fs.Sub("failed-open"))
						closing := openDBOnFS(ctx, sub)
						var (
							indexKey = GenerateChannelKey()
							dataKey  = GenerateChannelKey()
						)
						Expect(closing.OpenIterator(cesium.IteratorConfig{
							Bounds:        telem.TimeRangeMax,
							Channels:      []cesium.ChannelKey{dataKey, indexKey},
							AutoChunkSize: -1,
						})).Error().To(MatchError(validate.ErrValidation))
						Expect(closing.Close(ctx)).To(Succeed())
					},
				)

				// openFaulty writes five samples to an index and a data channel through
				// a fault-injecting file system and returns the keys of both.
				openFaulty := func(
					ctx SpecContext,
					opts ...cesium.Option,
				) (*FaultyFS, *cesium.DB, []cesium.ChannelKey) {
					GinkgoHelper()
					var (
						faulty   = WrapFaultyFS(openFS())
						faultyDB = mustOpenDBOnFS(ctx, faulty, opts...)
						indexKey = GenerateChannelKey()
						dataKey  = GenerateChannelKey()
					)
					chs := []testutil.Channel{
						{
							Key:      indexKey,
							DataType: telem.TimestampT,
							IsIndex:  true,
						},
						{
							Key:      dataKey,
							DataType: telem.Int64T,
							Index:    indexKey,
						},
					}
					Expect(write(ctx, faultyDB, 10*telem.SecondTS, telem.MultiFrame(
						[]cesium.ChannelKey{indexKey, dataKey},
						[]telem.Series{
							telem.NewSeriesSecondsTSV(10, 11, 12, 13, 14),
							telem.NewSeriesV[int64](0, 1, 2, 3, 4),
						},
					), chs...)).To(Succeed())
					return faulty, faultyDB, []cesium.ChannelKey{indexKey, dataKey}
				}

				It("Should return the read error that stopped the iterator", func(
					ctx SpecContext,
				) {
					faulty, faultyDB, keys := openFaulty(ctx)
					i := MustSucceed(faultyDB.OpenIterator(cesium.IteratorConfig{
						Bounds:   telem.TimeRangeMax,
						Channels: keys,
					}))
					Expect(i.SeekFirst(ctx)).To(BeTrue())
					faulty.SetOptions(WithFailReadAt())
					Expect(i.Next(ctx, cesium.AutoSpan)).To(BeFalse())
					Expect(i.Error()).To(MatchError(ErrFault))
					Expect(i.Close()).To(MatchError(ErrFault))
					Expect(i.Close()).To(Succeed())
				})

				It("Should return no read error from a chunked read, and return it "+
					"on Close", func(ctx SpecContext) {
					faulty, faultyDB, keys := openFaulty(ctx)
					i := MustSucceed(faultyDB.OpenIterator(cesium.IteratorConfig{
						Bounds:   telem.TimeRangeMax,
						Channels: keys,
					}))
					Expect(i.SeekFirst(ctx)).To(BeTrue())
					faulty.SetOptions(WithFailReadAt())
					emitted := 0
					Expect(i.NextChunks(ctx, 10*telem.Second, func(cesium.Frame) error {
						emitted++
						return nil
					})).To(BeFalse())
					Expect(emitted).To(BeZero())
					Expect(i.Close()).To(MatchError(ErrFault))
				})

				It("Should return no read error from a chunked Prev, and return it "+
					"on Close", func(ctx SpecContext) {
					faulty, faultyDB, keys := openFaulty(ctx)
					i := MustSucceed(faultyDB.OpenIterator(cesium.IteratorConfig{
						Bounds:   telem.TimeRangeMax,
						Channels: keys,
					}))
					Expect(i.SeekLast(ctx)).To(BeTrue())
					faulty.SetOptions(WithFailReadAt())
					emitted := 0
					Expect(i.PrevChunks(ctx, 10*telem.Second, func(cesium.Frame) error {
						emitted++
						return nil
					})).To(BeFalse())
					Expect(emitted).To(BeZero())
					Expect(i.Close()).To(MatchError(ErrFault))
				})

				DescribeTable("Should fail a chunked read whose index lookup fails "+
					"after its first chunk with an error of the channel that looked "+
					"it up", func(ctx SpecContext, read []int) {
					faulty, faultyDB, keys := openFaulty(ctx, cesium.WithChunkSize(4))
					channels := make([]cesium.ChannelKey, len(read))
					for j, k := range read {
						channels[j] = keys[k]
					}
					i := MustSucceed(faultyDB.OpenIterator(cesium.IteratorConfig{
						Bounds:   telem.TimeRangeMax,
						Channels: channels,
					}))
					Expect(i.SeekFirst(ctx)).To(BeTrue())
					emitted := 0
					ok, err := i.NextChunks(
						ctx,
						10*telem.Second,
						func(cesium.Frame) error {
							emitted++
							faulty.SetOptions(WithFailReadAt())
							return nil
						},
					)
					Expect(ok).To(BeFalse())
					Expect(err).To(MatchError(ErrFault))
					Expect(MustBeOK(xerrors.AsType[cesium.ChannelError](err)).Key).
						To(Equal(channels[0]))
					Expect(emitted).To(Equal(1))
					faulty.SetOptions()
					emit := func(cesium.Frame) error {
						emitted++
						return nil
					}
					Expect(i.NextChunks(ctx, 10*telem.Second, emit)).Error().
						To(MatchError(ErrFault))
					Expect(i.Next(ctx, 10*telem.Second)).To(BeFalse())
					Expect(emitted).To(Equal(1))
					Expect(i.Error()).To(MatchError(ErrFault))
					// The full text shows that Close gives the error once.
					Expect(i.Close()).To(MatchError(err.Error()))
					Expect(i.NextChunks(ctx, 10*telem.Second, emit)).Error().
						To(MatchError(cesium.ErrIteratorClosed))
				},
					Entry("an index and its data channel", []int{0, 1}),
					Entry("a data channel alone", []int{1}),
				)

				DescribeTable("Should clear the error of a failed chunked read", func(
					ctx SpecContext, move func(context.Context, *cesium.Iterator),
				) {
					faulty, faultyDB, keys := openFaulty(ctx, cesium.WithChunkSize(4))
					i := MustSucceed(faultyDB.OpenIterator(cesium.IteratorConfig{
						Bounds:   telem.TimeRangeMax,
						Channels: keys,
					}))
					Expect(i.SeekFirst(ctx)).To(BeTrue())
					Expect(i.NextChunks(
						ctx,
						10*telem.Second,
						func(cesium.Frame) error {
							faulty.SetOptions(WithFailReadAt())
							return nil
						},
					)).Error().To(MatchError(ErrFault))
					faulty.SetOptions()
					Expect(i.Error()).To(MatchError(ErrFault))
					move(ctx, i)
					Expect(i.Error()).To(Succeed())
					Expect(i.Close()).To(Succeed())
				},
					Entry("on a seek", func(ctx context.Context, i *cesium.Iterator) {
						Expect(i.SeekFirst(ctx)).To(BeTrue())
					}),
					Entry("on SetBounds", func(_ context.Context, i *cesium.Iterator) {
						i.SetBounds(telem.TimeRangeMax)
					}),
				)

				It("Should read a channel whose read failed no more until a seek", func(
					ctx SpecContext,
				) {
					var reads atomic.Int64
					faulty := WrapFaultyFS(openFS())
					countedDB := mustOpenDBOnFS(
						ctx,
						readCountFS{FS: faulty, reads: &reads},
					)
					key := GenerateChannelKey()
					Expect(writeSeries(
						ctx, countedDB,
						key,
						10*telem.SecondTS,
						telem.NewSeriesSecondsTSV(10, 11, 12),
						testutil.Channel{
							Key:      key,
							IsIndex:  true,
							DataType: telem.TimestampT,
						},
					)).To(Succeed())
					i := MustSucceed(countedDB.OpenIterator(cesium.IteratorConfig{
						Bounds:   telem.TimeRangeMax,
						Channels: []cesium.ChannelKey{key},
					}))
					Expect(i.SeekFirst(ctx)).To(BeTrue())
					faulty.SetOptions(WithFailReadAt())
					Expect(i.Next(ctx, telem.Second)).To(BeFalse())
					failed := reads.Load()
					Expect(i.Next(ctx, telem.Second)).To(BeFalse())
					Expect(reads.Load()).To(Equal(failed))
					faulty.SetOptions()
					Expect(i.SeekFirst(ctx)).To(BeTrue())
					Expect(i.Next(ctx, cesium.AutoSpan)).To(BeTrue())
					Expect(i.Close()).To(Succeed())
				})

				It("Should close cleanly once a seek clears the read error", func(
					ctx SpecContext,
				) {
					faulty, faultyDB, keys := openFaulty(ctx)
					i := MustSucceed(faultyDB.OpenIterator(cesium.IteratorConfig{
						Bounds:   telem.TimeRangeMax,
						Channels: keys,
					}))
					Expect(i.SeekFirst(ctx)).To(BeTrue())
					faulty.SetOptions(WithFailReadAt())
					Expect(i.Next(ctx, cesium.AutoSpan)).To(BeFalse())
					faulty.SetOptions()
					Expect(i.SeekFirst(ctx)).To(BeTrue())
					Expect(i.Next(ctx, cesium.AutoSpan)).To(BeTrue())
					Expect(i.Close()).To(Succeed())
				})

				It("Should return a read error from Read", func(ctx SpecContext) {
					faulty, faultyDB, keys := openFaulty(ctx)
					faulty.SetOptions(WithFailReadAt())
					Expect(faultyDB.Read(ctx, telem.TimeRangeMax, keys...)).Error().
						To(MatchError(ErrFault))
				})

				It(
					"Should not allow opening an iterator on a closed db",
					func(ctx SpecContext) {
						sub := MustSucceed(fs.Sub("closed-fs"))
						key := cesium.ChannelKey(1)
						subDB := openDBOnFS(ctx, sub)
						Expect(subDB.Close(ctx)).To(Succeed())
						Expect(subDB.OpenIterator(
							cesium.IteratorConfig{
								Bounds:   telem.TimeRangeMax,
								Channels: []cesium.ChannelKey{key},
							},
						)).Error().To(MatchError(cesium.ErrDBClosed))

						Expect(fs.Remove("closed-fs")).To(Succeed())
					},
				)

				It("Should not allow reading from a closed db", func(ctx SpecContext) {
					sub := MustSucceed(fs.Sub("closed-fs"))
					key := cesium.ChannelKey(1)
					subDB := openDBOnFS(ctx, sub)
					Expect(subDB.Close(ctx)).To(Succeed())
					Expect(
						subDB.Read(ctx, telem.TimeRangeMax, key),
					).Error().
						To(MatchError(cesium.ErrDBClosed))

					Expect(fs.Remove("closed-fs")).To(Succeed())
				})
			})
		})
	}
})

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

// readCountFS counts the reads of the files that it opens.
type readCountFS struct {
	fs.FS
	reads *atomic.Int64
}

func (f readCountFS) Sub(name string) (fs.FS, error) {
	sub, err := f.FS.Sub(name)
	if err != nil {
		return nil, err
	}
	return readCountFS{FS: sub, reads: f.reads}, nil
}

func (f readCountFS) Open(name string, flag int) (fs.File, error) {
	file, err := f.FS.Open(name, flag)
	if err != nil {
		return nil, err
	}
	return readCountFile{File: file, reads: f.reads}, nil
}

type readCountFile struct {
	fs.File
	reads *atomic.Int64
}

func (f readCountFile) ReadAt(p []byte, off int64) (int, error) {
	f.reads.Add(1)
	return f.File.ReadAt(p, off)
}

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
