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
	"fmt"
	"slices"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/cesium/testutil/oldlayout"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Delete", func() {
	const (
		index1 cesium.ChannelKey = iota + 1
		data1
		index2
		data2
		data3
		data4
		index3
		// index4, data5, and data6 hold no samples. data6 is on index3.
		index4
		data5
		data6
		// free is an index that no writer uses, so its files go in the first removal
		// after its Delete. A removal takes its keys in rising order, so free is the
		// highest: once its files went, the removal has passed each other key. index2
		// is below its data keys, so its turn has come once the files of data2 went.
		free
	)
	stored := []cesium.ChannelKey{
		index1, data1, index2, data2, data3, data4, index3, free,
	}
	channels := slices.Concat(
		withIndex(index1, data1, telem.Int64T),
		withIndex(index2, data2, telem.Int64T),
		withIndex(index3, data6, telem.Int64T),
		withIndex(index4, data5, telem.Int64T),
		[]testutil.Channel{
			{Key: data3, Index: index2, DataType: telem.Int64T},
			{Key: data4, Index: index2, DataType: telem.Int64T},
			{Key: free, IsIndex: true, DataType: telem.TimestampT},
		},
	)
	isIndex := func(key cesium.ChannelKey) bool {
		return slices.ContainsFunc(channels, func(ch testutil.Channel) bool {
			return ch.Key == key && ch.IsIndex
		})
	}
	span := func(start, end telem.TimeStamp) telem.TimeRange {
		return (start * telem.SecondTS).Range(end * telem.SecondTS)
	}
	// frame returns a sample of each of keys at each second from start up to end. A
	// data sample is 100 times its key plus its second.
	frame := func(start, end int64, keys ...cesium.ChannelKey) cesium.Frame {
		return telem.MultiFrame(keys, lo.Map(
			keys,
			func(key cesium.ChannelKey, _ int) telem.Series {
				seconds := lo.RangeFrom(start, int(end-start))
				if isIndex(key) {
					return telem.NewSeries(lo.Map(
						seconds,
						func(s int64, _ int) telem.TimeStamp {
							return telem.TimeStamp(s) * telem.SecondTS
						},
					))
				}
				return telem.NewSeries(lo.Map(seconds, func(s int64, _ int) int64 {
					return int64(key)*100 + s
				}))
			},
		))
	}
	// read returns the seconds of the samples of key, by series. It checks that the
	// time range of each series goes from its first sample to its last.
	read := func(
		ctx context.Context,
		db *cesium.DB,
		key cesium.ChannelKey,
	) [][]int64 {
		GinkgoHelper()
		series := MustSucceed(db.Read(ctx, telem.TimeRangeMax, key)).Get(key).Series
		out := make([][]int64, 0, len(series))
		for _, s := range series {
			var seconds []int64
			if isIndex(key) {
				for _, t := range s.Unmarshal[telem.TimeStamp]() {
					Expect(t % telem.SecondTS).To(BeZero())
					seconds = append(seconds, int64(t/telem.SecondTS))
				}
			} else {
				for _, v := range s.Unmarshal[int64]() {
					seconds = append(seconds, v-int64(key)*100)
				}
			}
			Expect(seconds).ToNot(BeEmpty())
			first, last := seconds[0], seconds[len(seconds)-1]
			Expect(s.TimeRange).To(Equal(telem.TimeRange{
				Start: telem.TimeStamp(first) * telem.SecondTS,
				End:   telem.TimeStamp(last)*telem.SecondTS + 1,
			}))
			out = append(out, seconds)
		}
		return out
	}
	// whole is what read returns for a stored key that no delete cut.
	whole := [][]int64{{10, 11, 12, 13, 14, 15, 16}}
	exists := func(fs xfs.FS, key cesium.ChannelKey) bool {
		GinkgoHelper()
		return MustSucceed(fs.Exists(channelKeyToPath(key)))
	}
	// expectGone waits for Run to remove the files of each of keys.
	expectGone := func(fs xfs.FS, keys ...cesium.ChannelKey) {
		GinkgoHelper()
		for _, key := range keys {
			Eventually(exists).
				WithArguments(fs, key).
				WithTimeout(10 * time.Second).
				Should(BeFalse())
		}
	}
	// live returns the keys that db lists and that no Delete took.
	live := func(db *cesium.DB) []cesium.ChannelKey {
		GinkgoHelper()
		return lo.FilterMap(
			MustSucceed(db.Keys()),
			func(k cesium.StoredKey, _ int) (cesium.ChannelKey, bool) {
				return k.Key, !k.Deleted
			},
		)
	}

	for fsName, openFS := range FileSystems {
		Context("FS: "+fsName, func() {
			var (
				db      *cesium.DB
				fs      xfs.FS
				closeDB func()
				changes []cesium.HistoryChange
			)
			BeforeEach(func() {
				DeferCleanup(func() { db, fs, closeDB = nil, nil, nil })
			})
			BeforeEach(func(ctx SpecContext) {
				fs, changes = openFS(), nil
				db = DeferCloseContext(openDBOnFS(ctx, fs))
				db.OnHistoryChange(func(_ context.Context, c cesium.HistoryChange) {
					changes = append(changes, c)
				})
				stop := StartRun(db.Run)
				closeDB = func() {
					GinkgoHelper()
					stop()
					Expect(db.Close(ctx)).To(Succeed())
				}
				Expect(write(
					ctx, db, 10*telem.SecondTS, frame(10, 17, stored...), channels...,
				)).To(Succeed())
			})

			Describe("Channels", func() {
				DescribeTable(
					"Should remove each key of the call",
					func(keys ...cesium.ChannelKey) {
						Expect(db.Delete(keys)).To(Succeed())
						Expect(live(db)).To(ConsistOf(lo.Without(stored, keys...)))
						expectGone(fs, keys...)
					},
					Entry("a data key", data1),
					Entry("an index and its data key", index1, data1),
					Entry("an index and its data keys", index2, data2, data3, data4),
					Entry(
						"data of two indexes and a third index",
						data1,
						data2,
						index3,
					),
					Entry("a key twice", data1, data1),
					Entry(
						"each key",
						data1, data2, data3, data4, index1, index2, index3, free,
					),
				)

				It("Should do nothing for a key that is not stored", func() {
					Expect(db.Delete([]cesium.ChannelKey{data5})).To(Succeed())
					for range 3 {
						Expect(db.Delete([]cesium.ChannelKey{index1, data1})).
							To(Succeed())
					}
					Expect(live(db)).To(ConsistOf(lo.Without(stored, index1, data1)))
				})

				It("Should store a deleted key again after a reopen", func(
					ctx SpecContext,
				) {
					Expect(db.Delete([]cesium.ChannelKey{index3})).To(Succeed())
					expectGone(fs, index3)
					closeDB()
					reopened := mustOpenDBOnFS(ctx, fs)
					Expect(live(reopened)).ToNot(ContainElement(index3))
					Expect(write(
						ctx, reopened, 20*telem.SecondTS, frame(20, 22, index3),
						channels...,
					)).To(Succeed())
					Expect(live(reopened)).To(ContainElement(index3))
					Expect(exists(fs, index3)).To(BeTrue())
					Expect(read(ctx, reopened, index3)).To(Equal([][]int64{{20, 21}}))
				})

				It("Should keep an index until no channel names it", func(
					ctx SpecContext,
				) {
					Expect(db.Delete([]cesium.ChannelKey{data2, index2})).To(Succeed())
					expectGone(fs, data2)
					Expect(db.Delete([]cesium.ChannelKey{free})).To(Succeed())
					expectGone(fs, free)
					Expect(exists(fs, index2)).To(BeTrue())
					Expect(live(db)).ToNot(ContainElement(index2))
					Expect(read(ctx, db, data3)).To(Equal(whole))
					Expect(db.Delete([]cesium.ChannelKey{data3, data4})).To(Succeed())
					expectGone(fs, data3, data4, index2)
				})

				DescribeTable(
					"Should keep the files of a deleted channel until its "+
						"writer closes, and let that writer go on",
					func(
						ctx SpecContext,
						written bool,
						keys, held []cesium.ChannelKey,
					) {
						w := openFrom(ctx, db, keys[0], 20, channels, keys...)
						if written {
							mustWrite(ctx, w, frame(20, 22, keys...))
							mustCommit(ctx, w)
						}
						// A key gets its directory at its first write.
						hadFiles := lo.Filter(
							held,
							func(k cesium.ChannelKey, _ int) bool {
								return exists(fs, k)
							},
						)
						Expect(db.Delete(append([]cesium.ChannelKey{free}, held...))).
							To(Succeed())
						expectGone(fs, free)
						for _, key := range hadFiles {
							Expect(exists(fs, key)).To(BeTrue(), "files of key %d", key)
						}
						Expect(live(db)).ToNot(ContainElement(BeElementOf(held)))
						Expect(db.OpenWriter(ctx, cesium.WriterConfig{
							Channels: held,
							Types:    testutil.Types(channels...),
							Clock:    keys[0],
							Start:    30 * telem.SecondTS,
						})).Error().To(MatchError(cesium.ErrChannelNotFound))
						Expect(db.Read(ctx, telem.TimeRangeMax, held...)).Error().
							To(MatchError(cesium.ErrChannelNotFound))
						mustWrite(ctx, w, frame(22, 24, keys...))
						mustCommit(ctx, w)
						for _, key := range held {
							Expect(exists(fs, key)).To(BeTrue(), "files of key %d", key)
						}
						Expect(w.Close(ctx)).To(Succeed())
						expectGone(fs, held...)
						// Keys lists a deleted key until its removal ends, after its
						// directory goes.
						left := lo.Without(stored, append(held, free)...)
						Eventually(db.Keys).Should(HaveLen(len(left)))
						Expect(live(db)).To(ConsistOf(left))
						image := xfs.NewMem()
						Expect(xfs.CopyDir(fs, image, "")).To(Succeed())
						reopened := mustOpenDBOnFS(ctx, image)
						Expect(reopened.Keys()).To(HaveLen(len(left)))
						Expect(live(reopened)).To(ConsistOf(left))
						for _, key := range lo.Without(keys, held...) {
							Expect(slices.Concat(read(ctx, db, key)...)).To(Equal(
								[]int64{10, 11, 12, 13, 14, 15, 16, 20, 21, 22, 23},
							))
						}
					},
					Entry(
						"a data key that it wrote",
						true,
						[]cesium.ChannelKey{index1, data1},
						[]cesium.ChannelKey{data1},
					),
					Entry(
						"an index that it has not written",
						false,
						[]cesium.ChannelKey{index3},
						[]cesium.ChannelKey{index3},
					),
					Entry(
						"an index and its data that hold no samples yet",
						false,
						[]cesium.ChannelKey{index4, data5},
						[]cesium.ChannelKey{index4, data5},
					),
				)

				It("Should keep an index while a writer of its data writes through it",
					func(ctx SpecContext) {
						Expect(write(
							ctx, db, 20*telem.SecondTS, frame(20, 24, index2),
							channels...,
						)).To(Succeed())
						w := openFrom(ctx, db, index2, 20, channels, data3)
						mustWrite(ctx, w, frame(20, 22, data3))
						mustCommit(ctx, w)
						Expect(db.Delete(
							[]cesium.ChannelKey{index2, data2, data3, data4},
						)).To(Succeed())
						expectGone(fs, data2)
						Expect(exists(fs, index2)).To(BeTrue())
						mustWrite(ctx, w, frame(22, 24, data3))
						mustCommit(ctx, w)
						Expect(w.Close(ctx)).To(Succeed())
						expectGone(fs, data3, index2)
					})
			})

			Describe("Time ranges", func() {
				DescribeTable(
					"Should take exactly its range from each key of the call, "+
						"also after a reopen",
					func(ctx SpecContext, keys ...cesium.ChannelKey) {
						Expect(db.DeleteTimeRange(ctx, keys, nil, span(12, 15))).
							To(Succeed())
						cut := lo.Intersect(stored, keys)
						Expect(changes).To(ConsistOf(lo.Map(
							cut,
							func(key cesium.ChannelKey, _ int) cesium.HistoryChange {
								return cesium.HistoryChange{
									Key:       key,
									TimeRange: span(12, 15),
									Kind:      cesium.HistoryDeleted,
								}
							},
						)))
						expectCut := func(db *cesium.DB) {
							GinkgoHelper()
							for _, key := range stored {
								want := whole
								if slices.Contains(cut, key) {
									want = [][]int64{{10, 11}, {15, 16}}
								}
								Expect(read(ctx, db, key)).
									To(Equal(want), "key %d", key)
							}
						}
						expectCut(db)
						closeDB()
						expectCut(mustOpenDBOnFS(ctx, fs))
					},
					Entry("a data key", data1),
					Entry("an index with no data key", index3),
					Entry("an index and its data keys", index2, data2, data3, data4),
					Entry("a key that holds no samples first", data5, index1, data1),
				)

				It("Should delete over an earlier delete, and store in the freed range",
					func(ctx SpecContext) {
						keys := []cesium.ChannelKey{index2, data2, data3, data4}
						Expect(db.DeleteTimeRange(ctx, keys, nil, span(12, 14))).
							To(Succeed())
						Expect(db.DeleteTimeRange(ctx, keys, nil, span(11, 20))).
							To(Succeed())
						for _, key := range keys {
							Expect(read(ctx, db, key)).To(Equal([][]int64{{10}}))
						}
						Expect(write(
							ctx, db, 11*telem.SecondTS, frame(11, 15, keys...),
							channels...,
						)).To(Succeed())
						for _, key := range keys {
							Expect(read(ctx, db, key)).
								To(Equal([][]int64{{10}, {11, 12, 13, 14}}))
						}
					})

				DescribeTable(
					"Should refuse to take the stamps of samples outside the "+
						"call, and take nothing",
					func(
						ctx SpecContext,
						tr telem.TimeRange,
						index, dependent cesium.ChannelKey,
						keys ...cesium.ChannelKey,
					) {
						Expect(db.DeleteTimeRange(ctx, keys, nil, tr)).
							To(MatchError(fmt.Sprintf(
								"channel <%d>: cannot delete the timestamps in the "+
									"time range %v: channel <%d>: needs these "+
									"timestamps",
								index, tr, dependent,
							)))
						for _, key := range stored {
							Expect(read(ctx, db, key)).To(Equal(whole), "key %d", key)
						}
						Expect(changes).To(BeEmpty())
					},
					Entry(
						"in a range that starts before the data",
						span(8, 11), index1, data1,
						index1,
					),
					Entry(
						"in a range that ends after the data",
						span(12, 20), index1, data1,
						index1,
					),
					Entry(
						"after a data key of another index",
						span(11, 14), index1, data1,
						data2, index1,
					),
					Entry(
						"of two of three data keys",
						span(11, 14), index2, data4,
						data2, data3, index2,
					),
					Entry(
						"in the second of two groups",
						span(11, 14), index2, data4,
						data1, index1, data2, data3, index2,
					),
				)

				It(
					"Should take nothing with a canceled context",
					func(ctx SpecContext) {
						canceled, cancel := context.WithCancel(ctx)
						cancel()
						Expect(db.DeleteTimeRange(
							canceled,
							[]cesium.ChannelKey{index3},
							nil,
							telem.TimeRangeMax,
						)).To(MatchError(context.Canceled))
						Expect(read(ctx, db, index3)).To(Equal(whole))
					},
				)

				DescribeTable(
					"Should take data that an open writer could write over",
					func(
						ctx SpecContext,
						key cesium.ChannelKey,
						writerKeys ...cesium.ChannelKey,
					) {
						w := openFrom(
							ctx, db, writerKeys[0], 9, channels, writerKeys...,
						)
						Expect(db.DeleteTimeRange(
							ctx, []cesium.ChannelKey{key}, nil, span(8, 11),
						)).To(Succeed())
						left := [][]int64{{11, 12, 13, 14, 15, 16}}
						Expect(read(ctx, db, key)).To(Equal(left))
						Expect(w.Close(ctx)).To(Succeed())
						Expect(read(ctx, db, key)).To(Equal(left))
					},
					Entry("a data key", data1, index1, data1),
					Entry("an index whose data key holds none", index3, index3, data6),
				)

				It("Should keep the newest sample of the key that a writer records",
					func(ctx SpecContext) {
						w := openFrom(ctx, db, index2, 17, channels, index2, data3)
						Expect(db.DeleteTimeRange(
							ctx, []cesium.ChannelKey{data2, data3}, nil, span(11, 18),
						)).To(Succeed())
						Expect(w.Close(ctx)).To(Succeed())
						Expect(read(ctx, db, data2)).To(Equal([][]int64{{10}}))
						Expect(read(ctx, db, data3)).To(Equal([][]int64{{10}, {16}}))
					})
			})
		})
	}

	DescribeTable(
		"Should remove the files of a deleted channel at the next Open after "+
			"a crash before its writer closes, and keep the samples of its index",
		func(ctx SpecContext, crash fault.CrashConfig) {
			disk := MustSucceed(fault.New(fault.Config{}))
			db := mustOpenDBOnFS(ctx, disk)
			Expect(write(ctx, db, telem.SecondTS, frame(1, 2, free), channels...)).
				To(Succeed())
			w := openFrom(ctx, db, index1, 10, channels, index1, data1)
			mustWrite(ctx, w, frame(10, 12, index1, data1))
			mustCommit(ctx, w)
			Expect(w.Sync(ctx)).To(Succeed())
			Expect(db.Delete([]cesium.ChannelKey{data1, free})).To(Succeed())
			expectGone(disk, free)
			Expect(exists(disk, data1)).To(BeTrue())
			image := MustSucceed(disk.Crash(crash))
			Expect(w.Close(ctx)).To(Succeed())
			reopened := mustOpenDBOnFS(ctx, image)
			Expect(live(reopened)).ToNot(ContainElement(data1))
			expectGone(image, data1)
			Eventually(reopened.Keys).Should(ConsistOf(HaveField("Key", index1)))
			Expect(read(ctx, reopened, index1)).To(Equal([][]int64{{10, 11}}))
		},
		Entry("that keeps nothing unsynced", fault.CrashConfig{}),
		Entry(
			"that keeps all of it",
			fault.CrashConfig{EntrySurvivalRate: 1, DataSurvivalRate: 1},
		),
	)
})

var _ = Describe("Delete on a converted old root", func() {
	DescribeTable(
		"Should delete a run of repeated timestamps as one",
		func(ctx SpecContext, tr telem.TimeRange, expected []int64) {
			mem := xfs.NewMem()
			idx, data := GenerateChannelKey(), GenerateChannelKey()
			key := func(ch oldlayout.Channel, s telem.Series) oldlayout.Key {
				return oldlayout.Key{
					Channel: ch,
					Counter: 1,
					Files:   map[uint16][]byte{1: s.Data},
					Pointers: []oldlayout.Pointer{{
						TimeRange: telem.SecondTS.Range(3*telem.SecondTS + 1),
						File:      1,
						Size:      uint32(len(s.Data)),
					}},
				}
			}
			Expect(oldlayout.Write(
				mem,
				key(oldlayout.Channel{
					DataType: telem.TimestampT,
					Key:      idx,
					Index:    idx,
					IsIndex:  true,
					Version:  3,
				}, telem.NewSeriesSecondsTSV(1, 2, 2, 2, 3)),
				key(oldlayout.Channel{
					DataType: telem.Int64T,
					Key:      data,
					Index:    idx,
					Version:  3,
				}, telem.NewSeriesV[int64](10, 20, 30, 40, 50)),
			)).To(Succeed())
			db := mustOpenDBOnFS(ctx, mem)
			Expect(db.DeleteTimeRange(ctx, []cesium.ChannelKey{data}, nil, tr)).
				To(Succeed())
			f := MustSucceed(db.Read(ctx, telem.TimeRangeMax, data))
			got := make([]int64, 0, f.Len())
			for _, s := range f.RawSeries() {
				got = append(got, s.Unmarshal[int64]()...)
			}
			Expect(got).To(Equal(expected))
		},
		Entry(
			"starting at the run",
			(2*telem.SecondTS).Range(3*telem.SecondTS),
			[]int64{10, 50},
		),
		Entry(
			"ending at the run",
			(1*telem.SecondTS).Range(2*telem.SecondTS),
			[]int64{20, 30, 40, 50},
		),
	)
})
