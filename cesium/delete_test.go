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
	"math"
	"os"
	"path"
	"runtime"
	"strings"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/channel"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// holdRootSyncFS holds each sync of the root directory of the file system that it wraps
// with h, so the removal of a deleted channel holds after it removes the files.
type holdRootSyncFS struct {
	fs.FS
	h *syncHold
}

func (f holdRootSyncFS) Sub(name string) (fs.FS, error) {
	sub, err := f.FS.Sub(name)
	if err != nil || path.Clean(name) != "." {
		return sub, err
	}
	return holdRootSyncFS{FS: sub, h: f.h}, nil
}

func (f holdRootSyncFS) SyncDir(name string) error {
	if path.Clean(name) == "." {
		f.h.wait()
	}
	return f.FS.SyncDir(name)
}

var _ = Describe("Delete", func() {
	for fsName, openFS := range FileSystems {
		Context("FS: "+fsName, func() {
			// Each spec opens its own DB, and Close waits for each removal, so no
			// removal outlives its spec. A spec checks that a removal ended only after
			// closeDB. Once armed, hold holds each sync of the root until closeDB. A
			// create syncs the root, so a spec arms hold after its creates.
			var (
				db      *cesium.DB
				fs      holdRootSyncFS
				hold    *syncHold
				closeDB func()
			)
			BeforeEach(func(ctx SpecContext) {
				hold = &syncHold{
					held:    make(chan struct{}),
					release: make(chan struct{}),
				}
				fs = holdRootSyncFS{FS: openFS(), h: hold}
				db = DeferCloseContext(openDBOnFS(ctx, fs))
				stop := StartRun(db.Run)
				release := sync.OnceFunc(func() { close(hold.release) })
				DeferCleanup(release)
				closeDB = func() {
					GinkgoHelper()
					release()
					stop()
					Expect(db.Close(ctx)).To(Succeed())
				}
			})
			Describe("Delete Channel", func() {
				var (
					uChannelKey = GenerateChannelKey()
					uChannel    = cesium.Channel{
						Key:      uChannelKey,
						IsIndex:  true,
						DataType: telem.TimestampT,
					}
				)
				Describe("Error paths", func() {
					Specify(
						"Deleting a nonexistent channel should be idempotent",
						func() {
							Expect(db.Delete([]cesium.ChannelKey{999})).To(Succeed())
						},
					)
					Specify(
						"Deleting a time range with a canceled context",
						func(ctx SpecContext) {
							key := GenerateChannelKey()
							Expect(db.CreateChannel(ctx, cesium.Channel{
								Key:      key,
								IsIndex:  true,
								DataType: telem.TimestampT,
							})).To(Succeed())
							Expect(write(ctx, db, 10*telem.SecondTS, telem.MultiFrame(
								[]cesium.ChannelKey{key},
								[]telem.Series{telem.NewSeriesSecondsTSV(10, 11, 12)},
							))).To(Succeed())
							canceled, cancel := context.WithCancel(ctx)
							cancel()
							Expect(db.DeleteTimeRange(
								canceled,
								[]cesium.ChannelKey{key},
								nil,
								telem.TimeRangeMax,
							)).To(MatchError(context.Canceled))
							fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, key))
							Expect(fr.Get(key).Len()).To(Equal(int64(3)))
						},
					)
					Specify("Deleting a channel with db closed", func(ctx SpecContext) {
						sub := MustSucceed(fs.Sub("closed-fs"))
						key := cesium.ChannelKey(1)
						subDB := openDBOnFS(ctx, sub)
						Expect(
							subDB.CreateChannel(
								ctx,
								cesium.Channel{
									Key:      key,
									IsIndex:  true,
									DataType: telem.TimestampT,
								},
							),
						).To(Succeed())
						Expect(subDB.Close(ctx)).To(Succeed())

						Expect(
							subDB.Delete([]cesium.ChannelKey{key}),
						).To(MatchError(cesium.ErrDBClosed))

						Expect(fs.Remove("closed-fs")).To(Succeed())
					})
					Describe("Deleting a channel that is being written to", func() {
						Specify("Unary Channel", func(ctx SpecContext) {
							Expect(db.CreateChannel(ctx, uChannel)).To(Succeed())
							w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
								Channels: []cesium.ChannelKey{uChannelKey},
								Clock:    uChannelKey,
								Start:    10 * telem.SecondTS,
							}))
							Expect(db.Delete([]cesium.ChannelKey{uChannelKey})).
								To(Succeed())
							Expect(db.OpenWriter(ctx, cesium.WriterConfig{
								Channels: []cesium.ChannelKey{uChannelKey},
								Clock:    uChannelKey,
								Start:    20 * telem.SecondTS,
							})).Error().To(MatchError(cesium.ErrChannelNotFound))
							mustWrite(ctx, w, telem.UnaryFrame(
								uChannelKey,
								telem.NewSeriesSecondsTSV(10, 11),
							))
							mustCommit(ctx, w)
							Expect(fs.Exists(channelKeyToPath(uChannelKey))).
								To(BeTrue())
							Expect(w.Close(ctx)).To(Succeed())
							closeDB()
							Expect(fs.Exists(channelKeyToPath(uChannelKey))).
								To(BeFalse())
						})
						Specify(
							"Two writers on a unary channel",
							func(ctx SpecContext) {
								Expect(db.CreateChannel(ctx, uChannel)).To(Succeed())
								cfg := cesium.WriterConfig{
									Start:    10 * telem.SecondTS,
									Channels: []cesium.ChannelKey{uChannelKey},
									Clock:    uChannelKey,
								}
								w1 := MustSucceed(db.OpenWriter(ctx, cfg))
								w2 := MustSucceed(db.OpenWriter(ctx, cfg))
								Expect(db.Delete([]cesium.ChannelKey{uChannelKey})).
									To(Succeed())
								Expect(w1.Close(ctx)).To(Succeed())
								Expect(fs.Exists(channelKeyToPath(uChannelKey))).
									To(BeTrue())
								Expect(w2.Close(ctx)).To(Succeed())
								closeDB()
								Expect(fs.Exists(channelKeyToPath(uChannelKey))).
									To(BeFalse())
							},
						)
					})
					Describe("Deleting a channel that is being read from", func() {
						iterate := func() *cesium.Iterator {
							GinkgoHelper()
							return MustSucceed(db.OpenIterator(cesium.IteratorConfig{
								Bounds:   telem.TimeRangeMax,
								Channels: []cesium.ChannelKey{uChannelKey},
							}))
						}
						Specify("Unary Channel", func(ctx SpecContext) {
							Expect(db.CreateChannel(ctx, uChannel)).To(Succeed())
							Expect(writeSeries(
								ctx, db,
								uChannelKey,
								10*telem.SecondTS,
								telem.NewSeriesSecondsTSV(10, 11, 12),
							)).To(Succeed())
							i := iterate()
							Expect(db.Delete([]cesium.ChannelKey{uChannelKey})).
								To(Succeed())
							Expect(i.SeekFirst(ctx)).To(BeTrue())
							Expect(i.Next(ctx, cesium.AutoSpan)).To(BeTrue())
							Expect(i.Value().Get(uChannelKey).Len()).
								To(BeEquivalentTo(3))
							Expect(fs.Exists(channelKeyToPath(uChannelKey))).
								To(BeTrue())
							Expect(i.Close()).To(Succeed())
							closeDB()
							Expect(fs.Exists(channelKeyToPath(uChannelKey))).
								To(BeFalse())
						})
						Specify(
							"Unary Channel double reader",
							func(ctx SpecContext) {
								Expect(db.CreateChannel(ctx, uChannel)).To(Succeed())
								i, i2 := iterate(), iterate()
								Expect(db.Delete([]cesium.ChannelKey{uChannelKey})).
									To(Succeed())
								Expect(i.Close()).To(Succeed())
								Expect(fs.Exists(channelKeyToPath(uChannelKey))).
									To(BeTrue())
								Expect(i2.Close()).To(Succeed())
								closeDB()
								Expect(fs.Exists(channelKeyToPath(uChannelKey))).
									To(BeFalse())
							},
						)
					})
					Specify(
						"Deleting an index channel that another channel relies on",
						func(ctx SpecContext) {
							var (
								dependent = GenerateChannelKey()
								dependee  = GenerateChannelKey()
							)
							createWithIndex(ctx, db, dependent, dependee, telem.Int64T)
							Expect(write(ctx, db, 10*telem.SecondTS, telem.MultiFrame(
								[]cesium.ChannelKey{dependent, dependee},
								[]telem.Series{
									telem.NewSeriesSecondsTSV(10, 11, 12),
									telem.NewSeriesV[int64](1, 2, 3),
								},
							))).To(Succeed())

							hold.armed.Store(true)
							By("Deleting the index")
							Expect(db.Delete([]cesium.ChannelKey{dependent})).
								To(Succeed())
							Expect(db.RetrieveChannel(ctx, dependent)).Error().
								To(MatchError(cesium.ErrChannelNotFound))
							Expect(fs.Exists(channelKeyToPath(dependent))).
								To(BeTrue())
							fr := MustSucceed(
								db.Read(ctx, telem.TimeRangeMax, dependee),
							)
							Expect(fr.Get(dependee).Series[0]).
								To(MatchSeriesDataV[int64](1, 2, 3))

							By("Deleting the channel that relies on it")
							Expect(db.Delete([]cesium.ChannelKey{dependee})).
								To(Succeed())
							closeDB()
							Expect(hold.held).To(BeClosed())
							Expect(fs.Exists(channelKeyToPath(dependee))).To(BeFalse())
							Expect(fs.Exists(channelKeyToPath(dependent))).To(BeFalse())
						},
					)
				})
				Describe(
					"Deleting Index Channel when other channels depend on it",
					func() {
						It(
							"Should not allow such deletion when another channel is indexed by it on the same time range",
							func(ctx SpecContext) {
								By(
									"Creating an indexed channel and a channel indexed by it",
								)
								var (
									indexChannelKey = GenerateChannelKey()
									dataChannelKey  = GenerateChannelKey()
								)
								createWithIndex(
									ctx,
									db,
									indexChannelKey,
									dataChannelKey,
									telem.Int64T,
								)
								w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
									Channels: []cesium.ChannelKey{
										dataChannelKey,
										indexChannelKey,
									},
									Start: 10 * telem.SecondTS,
									Clock: indexChannelKey,
								}))

								By("Writing data to the channel")
								mustWrite(ctx, w, telem.MultiFrame(
									[]cesium.ChannelKey{
										dataChannelKey,
										indexChannelKey,
									},
									[]telem.Series{
										telem.NewSeriesV[int64](100, 101, 102),
										telem.NewSeriesSecondsTSV(10, 11, 12),
									},
								))
								mustCommit(ctx, w)
								Expect(w.Close(ctx)).To(Succeed())

								// Before deletion:
								// 10 11 12 13 14 15 16 17 18 19
								//  0  1  2  3  4  5  6  7  8  9

								By("Deleting channel data")
								Expect(db.DeleteTimeRange(
									ctx,
									[]cesium.ChannelKey{indexChannelKey},
									nil,
									telem.TimeRange{
										Start: 12 * telem.SecondTS,
										End:   17 * telem.SecondTS,
									},
								)).To(MatchError(ContainSubstring(
									"channel <%d>: depends on the index",
									dataChannelKey,
								)))
							},
						)
					},
				)
				Describe("Happy paths", func() {
					var key cesium.ChannelKey
					BeforeEach(func() { key = GenerateChannelKey() })

					It(
						"Should delete an index unary channel WITHOUT OPENING WRITERS ON IT",
						func(ctx SpecContext) {
							By("Creating a channel")
							Expect(db.CreateChannel(
								ctx,
								cesium.Channel{
									Key:      key,
									IsIndex:  true,
									DataType: telem.TimestampT,
								},
							)).To(Succeed())

							By("Deleting the channel")
							Expect(db.Delete([]cesium.ChannelKey{key})).To(Succeed())
						},
					)

					It("Should delete an index unary channel", func(ctx SpecContext) {
						By("Creating a channel")
						Expect(db.CreateChannel(
							ctx,
							cesium.Channel{
								Key:      key,
								IsIndex:  true,
								DataType: telem.TimestampT,
							},
						)).To(Succeed())
						Expect(
							writeSeries(
								ctx, db,
								key,
								10*telem.SecondTS,
								telem.NewSeriesSecondsTSV(10, 11, 12, 13),
							),
						).To(Succeed())
						Expect(fs.Exists(channelKeyToPath(key))).To(BeTrue())

						By("Deleting the channel")
						hold.armed.Store(true)
						Expect(db.Delete([]cesium.ChannelKey{key})).To(Succeed())

						Expect(
							db.RetrieveChannel(ctx, key),
						).Error().
							To(MatchError(cesium.ErrChannelNotFound))

						By("Creating a channel of the same key once the DB reopens")
						closeDB()
						Expect(fs.Exists(channelKeyToPath(key))).To(BeFalse())
						reopened := mustOpenDBOnFS(ctx, fs)
						Expect(reopened.CreateChannel(ctx, cesium.Channel{
							Key:      key,
							IsIndex:  true,
							DataType: telem.TimestampT,
						})).To(Succeed())
						ch := MustSucceed(reopened.RetrieveChannel(ctx, key))
						Expect(ch.Key).To(Equal(key))
						Expect(fs.Exists(channelKeyToPath(key))).To(BeTrue())
					})
					It("Should delete a unary channel", func(ctx SpecContext) {
						Expect(db.CreateChannel(
							ctx,
							cesium.Channel{
								Key:      key,
								IsIndex:  true,
								DataType: telem.TimestampT,
							},
						)).To(Succeed())
						Expect(
							writeSeries(
								ctx, db,
								key,
								10*telem.SecondTS,
								telem.NewSeriesSecondsTSV(10, 11, 12, 13),
							),
						).To(Succeed())
						Expect(fs.Exists(channelKeyToPath(key))).To(BeTrue())
						hold.armed.Store(true)
						Expect(db.Delete([]cesium.ChannelKey{key})).To(Succeed())
						Expect(
							db.RetrieveChannel(ctx, key),
						).Error().
							To(MatchError(cesium.ErrChannelNotFound))

						closeDB()
						Expect(fs.Exists(channelKeyToPath(key))).To(BeFalse())
						reopened := mustOpenDBOnFS(ctx, fs)
						Expect(reopened.CreateChannel(ctx, cesium.Channel{
							Key:      key,
							IsIndex:  true,
							DataType: telem.TimestampT,
						})).To(Succeed())
						ch := MustSucceed(reopened.RetrieveChannel(ctx, key))
						Expect(ch.Key).To(Equal(key))
						Expect(fs.Exists(channelKeyToPath(key))).To(BeTrue())
					})
				})
			})

			Describe("Delete Channels", func() {
				var (
					index1   = GenerateChannelKey()
					data1    = GenerateChannelKey()
					index2   = GenerateChannelKey()
					data2    = GenerateChannelKey()
					data3    = GenerateChannelKey()
					index3   = GenerateChannelKey()
					channels = []cesium.Channel{
						{
							Key:      index1,
							IsIndex:  true,
							DataType: telem.TimestampT,
							Index:    index1,
						},
						{Key: data1, DataType: telem.Int64T, Index: index1},
						{
							Key:      index2,
							IsIndex:  true,
							DataType: telem.TimestampT,
							Index:    index2,
						},
						{
							Key:      data2,
							DataType: telem.Int64T,
							Index:    index2,
						},
						{
							Key:      data3,
							DataType: telem.Int64T,
							Index:    index2,
						},
						{
							Key:      index3,
							IsIndex:  true,
							Index:    index3,
							DataType: telem.TimestampT,
						},
					}
				)
				BeforeEach(func(ctx SpecContext) {
					Expect(db.CreateChannel(ctx, channels...)).To(Succeed())
					hold.armed.Store(true)
				})
				Describe("Happy paths", func() {
					It("Should be idempotent", func() {
						Expect(
							db.Delete([]cesium.ChannelKey{index1, data1}),
						).To(Succeed())
						Expect(
							db.Delete([]cesium.ChannelKey{index1, data1}),
						).To(Succeed())
						Expect(
							db.Delete([]cesium.ChannelKey{index1, data1}),
						).To(Succeed())
					})
					DescribeTable(
						"Deleting permutations of channels",
						func(ctx SpecContext, chs ...channel.Key) {
							Expect(db.Delete(chs)).To(Succeed())
							for _, c := range chs {
								Expect(
									db.RetrieveChannel(ctx, c),
								).Error().
									To(MatchError(cesium.ErrChannelNotFound))
							}
							closeDB()
							for _, c := range chs {
								Expect(fs.Exists(channelKeyToPath(c))).To(BeFalse())
							}
						},
						Entry("1 index 1 data", index1, data1),
						Entry("1 data", data1),
						Entry("2 data", data1, data2),
						Entry("1 index, 2 data", index2, data2, data3),
						Entry("data and unrelated index", data1, data2, index3),
						Entry("a repeated key", data1, data1),
						Entry(
							"all",
							data1,
							data2,
							data3,
							index1,
							index2,
							index3,
						),
					)
				})
				Describe("Error paths", func() {
					Specify("Deleting a channel with db closed", func(ctx SpecContext) {
						sub := MustSucceed(fs.Sub("closed-fs"))
						key := cesium.ChannelKey(1)
						subDB := openDBOnFS(ctx, sub)
						Expect(
							subDB.CreateChannel(
								ctx,
								cesium.Channel{
									Key:      key,
									IsIndex:  true,
									DataType: telem.TimestampT,
								},
							),
						).To(Succeed())
						Expect(subDB.Close(ctx)).To(Succeed())

						Expect(
							subDB.Delete([]cesium.ChannelKey{key}),
						).To(MatchError(cesium.ErrDBClosed))

						Expect(fs.Remove("closed-fs")).To(Succeed())
					})
				})
				Describe("Deletion with open channels", func() {
					BeforeEach(func(ctx SpecContext) {
						Expect(write(ctx, db, 10*telem.SecondTS, telem.MultiFrame(
							[]cesium.ChannelKey{index2, data2, data3},
							[]telem.Series{
								telem.NewSeriesSecondsTSV(10, 11, 12),
								telem.NewSeriesV[int64](1, 2, 3),
								telem.NewSeriesV[int64](4, 5, 6),
							},
						))).To(Succeed())
					})
					exists := func(key cesium.ChannelKey) bool {
						GinkgoHelper()
						return MustSucceed(fs.Exists(channelKeyToPath(key)))
					}
					It(
						"Should keep the files of a deleted channel until its writer "+
							"closes",
						func(ctx SpecContext) {
							w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
								Start:    20 * telem.SecondTS,
								Channels: []cesium.ChannelKey{data3},
								Clock:    index2,
							}))
							Expect(db.Delete([]cesium.ChannelKey{data2, data3})).
								To(Succeed())
							Eventually(exists).
								WithArguments(data2).
								WithTimeout(10 * time.Second).
								Should(BeFalse())
							Expect(exists(data3)).To(BeTrue())
							Expect(db.RetrieveChannel(ctx, data3)).Error().
								To(MatchError(cesium.ErrChannelNotFound))
							Expect(w.Close(ctx)).To(Succeed())
							closeDB()
							Expect(exists(data3)).To(BeFalse())
						},
					)
					It(
						"Should keep an index while an open writer of its data writes "+
							"through it",
						func(ctx SpecContext) {
							idx := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
								Start:    20 * telem.SecondTS,
								Channels: []cesium.ChannelKey{index2},
								Clock:    index2,
							}))
							mustWrite(ctx, idx, telem.UnaryFrame(
								index2,
								telem.NewSeriesSecondsTSV(20, 21, 22, 23),
							))
							mustCommit(ctx, idx)
							Expect(idx.Close(ctx)).To(Succeed())
							w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
								Start:    20 * telem.SecondTS,
								Channels: []cesium.ChannelKey{data3},
								Clock:    index2,
							}))
							mustWrite(ctx, w, telem.UnaryFrame(
								data3,
								telem.NewSeriesV[int64](7, 8),
							))
							mustCommit(ctx, w)
							Expect(db.Delete(
								[]cesium.ChannelKey{index2, data2, data3},
							)).To(Succeed())
							Eventually(exists).
								WithArguments(data2).
								WithTimeout(10 * time.Second).
								Should(BeFalse())
							Expect(exists(index2)).To(BeTrue())
							mustWrite(ctx, w, telem.UnaryFrame(
								data3,
								telem.NewSeriesV[int64](9, 10),
							))
							mustCommit(ctx, w)
							Expect(w.Close(ctx)).To(Succeed())
							closeDB()
							Expect(exists(data2)).To(BeFalse())
							Expect(exists(data3)).To(BeFalse())
							Expect(exists(index2)).To(BeFalse())
						},
					)
					It(
						"Should keep the files of an index that a channel outside the "+
							"delete names",
						func(ctx SpecContext) {
							Expect(db.Delete([]cesium.ChannelKey{data2, index2})).
								To(Succeed())
							Expect(db.RetrieveChannel(ctx, index2)).Error().
								To(MatchError(cesium.ErrChannelNotFound))
							fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, data3))
							Expect(fr.Get(data3).Series[0]).
								To(MatchSeriesDataV[int64](4, 5, 6))
							closeDB()
							Expect(exists(data2)).To(BeFalse())
							Expect(exists(index2)).To(BeTrue())
						},
					)
				})
			})

			DescribeTableSubtree("Delete chunks", Ordered, func(pointerLog bool) {
				var db *cesium.DB
				BeforeAll(func(ctx SpecContext) {
					ShouldNotLeakGoroutines()
					db = mustOpenDBOnFS(ctx, openFS(), layout(pointerLog)...)
				})
				// leftEnd is the end of the part of a series before a delete from
				// start, whose last stamp is last.
				leftEnd := func(last, start telem.TimeStamp) telem.TimeStamp {
					if pointerLog {
						return last + 1
					}
					return start
				}
				var (
					basic1      = GenerateChannelKey()
					basic1Index = GenerateChannelKey()
					basic2Index = GenerateChannelKey()
					basic3Index = GenerateChannelKey()
					basic3      = GenerateChannelKey()
				)
				Describe("Error paths", func() {
					It(
						"Should return an error for deleting a non-existent channel",
						func(ctx SpecContext) {
							Expect(
								db.DeleteTimeRange(
									ctx,
									[]cesium.ChannelKey{GenerateChannelKey()},
									nil,
									telem.TimeRangeMax,
								),
							).To(MatchError(channel.ErrNotFound))
						},
					)
				})

				// The pointer log refuses a repeated stamp at the write.
				if !pointerLog {
					DescribeTable(
						"Should delete a run of repeated timestamps as one",
						func(ctx SpecContext, tr telem.TimeRange, expected []int64) {
							idx, data := GenerateChannelKey(), GenerateChannelKey()
							createWithIndex(ctx, db, idx, data, telem.Int64T)
							Expect(write(ctx, db, telem.SecondTS, telem.MultiFrame(
								[]cesium.ChannelKey{idx, data},
								[]telem.Series{
									telem.NewSeriesSecondsTSV(1, 2, 2, 2, 3),
									telem.NewSeriesV[int64](10, 20, 30, 40, 50),
								},
							))).To(Succeed())
							Expect(db.DeleteTimeRange(
								ctx,
								[]cesium.ChannelKey{data},
								nil,
								tr,
							)).To(Succeed())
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
				}

				Describe("Simple Index-based channel", func() {
					It("Should delete chunks of a channel", func(ctx SpecContext) {
						By("Creating an indexed channel")
						createWithIndex(ctx, db, basic1Index, basic1, telem.Int64T)
						w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
							Channels: []cesium.ChannelKey{basic1, basic1Index},
							Clock:    basic1Index,
							Start:    10 * telem.SecondTS,
						}))

						By("Writing data to the channel")
						mustWrite(ctx, w, telem.MultiFrame(
							[]cesium.ChannelKey{basic1, basic1Index},
							[]telem.Series{
								telem.NewSeriesV[int64](0, 1, 2, 3, 4, 5, 6, 7, 8, 9),
								telem.NewSeriesSecondsTSV(
									10,
									11,
									12,
									13,
									14,
									15,
									16,
									17,
									18,
									19,
								),
							},
						))
						mustCommit(ctx, w)
						Expect(w.Close(ctx)).To(Succeed())

						// Before deletion:
						// 10 11 12 13 14 15 16 17 18 19
						//  0  1  2  3  4  5  6  7  8  9

						By("Deleting channel data")
						Expect(
							db.DeleteTimeRange(
								ctx,
								[]cesium.ChannelKey{basic1},
								nil,
								telem.TimeRange{
									Start: 12 * telem.SecondTS,
									End:   17 * telem.SecondTS,
								},
							),
						).To(Succeed())

						// After deletion:
						// 10 11 12 13 14 15 16 17 18 19
						//  0  1                 7  8  9

						frame := MustSucceed(
							db.Read(
								ctx,
								telem.TimeRange{
									Start: 10 * telem.SecondTS,
									End:   20 * telem.SecondTS,
								},
								basic1,
							),
						)
						Expect(frame.Count()).To(Equal(2))
						Expect(
							SeriesAt(frame, 0).TimeRange.End,
						).To(Equal(leftEnd(11*telem.SecondTS, 12*telem.SecondTS)))

						series0Data := SeriesAt(frame, 0).Unmarshal[int64]()
						Expect(series0Data).To(ContainElement(int64(0)))
						Expect(series0Data).To(ContainElement(int64(1)))
						Expect(series0Data).ToNot(ContainElement(int64(2)))

						Expect(
							SeriesAt(frame, 1).TimeRange.Start,
						).To(Equal(17 * telem.SecondTS))
						series1Data := SeriesAt(frame, 1).Unmarshal[int64]()

						Expect(series1Data).ToNot(ContainElement(int64(6)))
						Expect(series1Data).To(ContainElement(int64(7)))
						Expect(series1Data).To(ContainElement(int64(8)))
						Expect(series1Data).To(ContainElement(int64(9)))
					})
				})

				Describe("Deleting simple index channel", func() {
					It(
						"Should Delete chunks off the index channel",
						func(ctx SpecContext) {
							By("Creating an indexed channel")
							Expect(db.CreateChannel(
								ctx,
								cesium.Channel{
									Key:      basic2Index,
									IsIndex:  true,
									DataType: telem.TimestampT,
								},
							)).To(Succeed())
							w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
								Channels: []cesium.ChannelKey{basic2Index},
								Clock:    basic2Index,
								Start:    10 * telem.SecondTS,
							}))

							By("Writing data to the channel")
							mustWrite(ctx, w, telem.MultiFrame(
								[]cesium.ChannelKey{basic2Index},
								[]telem.Series{
									telem.NewSeriesSecondsTSV(
										10,
										11,
										12,
										13,
										14,
										15,
										16,
										17,
										18,
										19,
									),
								},
							))
							mustCommit(ctx, w)
							Expect(w.Close(ctx)).To(Succeed())

							// Before deletion:
							// 10 11 12 13 14 15 16 17 18 19
							//  0  1  2  3  4  5  6  7  8  9

							By("Deleting channel data")
							Expect(
								db.DeleteTimeRange(
									ctx,
									[]cesium.ChannelKey{basic2Index},
									nil,
									telem.TimeRange{
										Start: 12 * telem.SecondTS,
										End:   17 * telem.SecondTS,
									},
								),
							).To(Succeed())

							// After deletion:
							// 10 11                17 18 19

							frame := MustSucceed(
								db.Read(
									ctx,
									telem.TimeRange{
										Start: 10 * telem.SecondTS,
										End:   20 * telem.SecondTS,
									},
									basic2Index,
								),
							)
							Expect(frame.Count()).To(Equal(2))

							series0Data := SeriesAt(frame, 0).Unmarshal[telem.TimeStamp]()
							Expect(series0Data).To(ContainElement(10 * telem.SecondTS))
							Expect(series0Data).To(ContainElement(11 * telem.SecondTS))
							Expect(
								series0Data,
							).ToNot(ContainElement(12 * telem.SecondTS))

							Expect(
								SeriesAt(frame, 1).TimeRange.Start,
							).To(Equal(17 * telem.SecondTS))
							series1Data := SeriesAt(frame, 1).Unmarshal[telem.TimeStamp]()

							Expect(
								series1Data,
							).ToNot(ContainElement(16 * telem.SecondTS))
							Expect(series1Data).To(ContainElement(17 * telem.SecondTS))
							Expect(series1Data).To(ContainElement(18 * telem.SecondTS))
							Expect(series1Data).To(ContainElement(19 * telem.SecondTS))
						},
					)
				})

				Describe(
					"Deleting Index Channel when other channels depend on it",
					func() {
						It(
							"Should not allow such deletion when another channel is indexed by it on the same time range",
							func(ctx SpecContext) {
								By(
									"Creating an indexed channel and a channel indexed by it",
								)
								createWithIndex(
									ctx,
									db,
									basic3Index,
									basic3,
									telem.Int64T,
								)
								w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
									Channels: []cesium.ChannelKey{basic3, basic3Index},
									Clock:    basic3Index,
									Start:    10 * telem.SecondTS,
								}))

								By("Writing data to the channel")
								mustWrite(ctx, w, telem.MultiFrame(
									[]cesium.ChannelKey{basic3, basic3Index},
									[]telem.Series{
										telem.NewSeriesV[int64](100, 101, 102),
										telem.NewSeriesSecondsTSV(10, 11, 12),
									},
								))
								mustCommit(ctx, w)
								Expect(w.Close(ctx)).To(Succeed())

								// Before deletion:
								// 10 11 12 13 14 15 16 17 18 19
								//  0  1  2  3  4  5  6  7  8  9

								By("Deleting channel data")
								Expect(db.DeleteTimeRange(
									ctx,
									[]cesium.ChannelKey{basic3Index},
									nil,
									telem.TimeRange{
										Start: 12 * telem.SecondTS,
										End:   17 * telem.SecondTS,
									},
								)).To(MatchError(ContainSubstring(
									"channel <%d>: depends on the index",
									basic3,
								)))
							},
						)
					},
				)

				Describe("Delete chunks in multiple channels", func() {
					var (
						index1 = GenerateChannelKey()
						basic1 = GenerateChannelKey()
						basic2 = GenerateChannelKey()
					)
					Describe("Happy paths", func() {
						Specify("Indexed channels", func(ctx SpecContext) {
							By("Creating channels")
							Expect(db.CreateChannel(
								ctx,
								cesium.Channel{
									Key:      index1,
									DataType: telem.TimestampT,
									IsIndex:  true,
								},
								cesium.Channel{
									Key:      basic1,
									DataType: telem.Int64T,
									Index:    index1,
								},
								cesium.Channel{
									Key:      basic2,
									DataType: telem.Int64T,
									Index:    index1,
								},
							)).To(Succeed())
							w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
								Channels: []cesium.ChannelKey{index1, basic1, basic2},
								Clock:    index1,
								Start:    10 * telem.SecondTS,
							}))

							By("Writing data to the channel")
							mustWrite(ctx, w, telem.MultiFrame(
								[]cesium.ChannelKey{index1, basic1, basic2},
								[]telem.Series{
									telem.NewSeriesSecondsTSV(10, 11, 12, 13, 14),
									telem.NewSeriesV[int64](100, 101, 102, 103, 104),
									telem.NewSeriesV[int64](100, 101, 102, 103, 104),
								},
							))
							mustCommit(ctx, w)
							Expect(w.Close(ctx)).To(Succeed())

							By("Deleting channel data")
							Expect(
								db.DeleteTimeRange(
									ctx,
									[]cesium.ChannelKey{index1, basic1, basic2},
									nil,
									telem.TimeRange{
										Start: 12 * telem.SecondTS,
										End:   14 * telem.SecondTS,
									},
								),
							).To(Succeed())

							frame := MustSucceed(
								db.Read(
									ctx,
									telem.TimeRange{
										Start: 10 * telem.SecondTS,
										End:   19 * telem.SecondTS,
									},
									basic1,
									basic2,
								),
							)
							basic1S := frame.Get(basic1)
							Expect(basic1S.Series).To(HaveLen(2))
							Expect(
								basic1S.Series[0].TimeRange.End,
							).To(Equal(leftEnd(11*telem.SecondTS, 12*telem.SecondTS)))
							Expect(
								basic1S.Series[0].Data,
							).To(Equal(telem.NewSeriesV[int64](100, 101).Data))
							Expect(
								basic1S.Series[1].TimeRange.Start,
							).To(Equal(14 * telem.SecondTS))
							Expect(
								basic1S.Series[1].Data,
							).To(Equal(telem.NewSeriesV[int64](104).Data))

							Expect(
								db.DeleteTimeRange(
									ctx,
									[]cesium.ChannelKey{index1, basic1, basic2},
									nil,
									telem.TimeRange{
										Start: 11 * telem.SecondTS,
										End:   20 * telem.SecondTS,
									},
								),
							).To(Succeed())

							frame = MustSucceed(
								db.Read(
									ctx,
									telem.TimeRange{
										Start: 10 * telem.SecondTS,
										End:   19 * telem.SecondTS,
									},
									basic1,
									basic2,
								),
							)
							basic1S = frame.Get(basic1)
							Expect(basic1S.Series).To(HaveLen(1))
							Expect(
								basic1S.TimeRange().End,
							).To(Equal(leftEnd(10*telem.SecondTS, 11*telem.SecondTS)))
							Expect(
								basic1S.Data(),
							).To(Equal(telem.NewSeriesV[int64](100).Data))

							By("Asserting that writes are still successful")
							w = MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
								Channels: []cesium.ChannelKey{index1, basic1, basic2},
								Clock:    index1,
								Start:    11 * telem.SecondTS,
							}))
							mustWrite(ctx, w, telem.MultiFrame(
								[]cesium.ChannelKey{index1, basic1, basic2},
								[]telem.Series{
									telem.NewSeriesSecondsTSV(11, 12, 13, 14),
									telem.NewSeriesV[int64](101, 102, 103, 104),
									telem.NewSeriesV[int64](101, 102, 103, 104),
								},
							))
							mustCommit(ctx, w)
							Expect(w.Close(ctx)).To(Succeed())

							Expect(w.Close(ctx)).To(Succeed())
							frame = MustSucceed(
								db.Read(
									ctx,
									telem.TimeRange{
										Start: 10 * telem.SecondTS,
										End:   19 * telem.SecondTS,
									},
									basic1,
									basic2,
								),
							)
							basic1S = frame.Get(basic1)
							Expect(basic1S.Series).To(HaveLen(2))
							Expect(
								basic1S.Series[0].TimeRange.End,
							).To(Equal(leftEnd(10*telem.SecondTS, 11*telem.SecondTS)))
							Expect(
								basic1S.Series[0].Data,
							).To(Equal(telem.NewSeriesV[int64](100).Data))
							Expect(
								basic1S.Series[1].TimeRange.Start,
							).To(Equal(11 * telem.SecondTS))
							Expect(
								basic1S.Series[1].Data,
							).To(Equal(telem.NewSeriesV[int64](101, 102, 103, 104).Data))
						})
					})
				})
				Describe("Error paths", func() {
					var (
						data     cesium.ChannelKey
						index    cesium.ChannelKey
						channels []cesium.Channel
					)
					BeforeEach(func(ctx SpecContext) {
						data = GenerateChannelKey()
						index = GenerateChannelKey()
						channels = []cesium.Channel{
							{
								Key:      index,
								IsIndex:  true,
								DataType: telem.TimestampT,
							},
							{
								Key:      data,
								Index:    index,
								DataType: telem.Int64T,
							},
						}

						Expect(db.CreateChannel(ctx, channels...)).To(Succeed())
					})
					It(
						"Should return ChannelNotFound when a channel does not exist",
						func(ctx SpecContext) {
							Expect(
								db.DeleteTimeRange(
									ctx,
									[]cesium.ChannelKey{math.MaxUint32 - 10},
									nil,
									telem.TimeRangeMax,
								),
							).To(MatchError(cesium.ErrChannelNotFound))
						},
					)
					It(
						"Should not delete any data when one channel does not exist",
						func(ctx SpecContext) {
							Expect(write(ctx, db, 0, telem.MultiFrame(
								[]channel.Key{data, index},
								[]telem.Series{
									telem.NewSeriesV[int64](0, 1, 2, 3),
									telem.NewSeriesSecondsTSV(0, 1, 2, 3),
								},
							))).To(Succeed())
							Expect(
								db.DeleteTimeRange(
									ctx,
									[]cesium.ChannelKey{
										data,
										index,
										math.MaxUint32 - 10,
									},
									nil,
									(1 * telem.SecondTS).Range(2*telem.SecondTS),
								),
							).To(MatchError(cesium.ErrChannelNotFound))
							f := MustSucceed(
								db.Read(ctx, telem.TimeRangeMax, data, index),
							)
							Expect(f.Get(data).Series).To(HaveLen(1))
						},
					)
					It(
						"Should not allow deletion of any channel while there is a writer that could write over it",
						func(ctx SpecContext) {
							Expect(write(ctx, db, 10*telem.SecondTS, telem.MultiFrame(
								[]cesium.ChannelKey{index, data},
								[]telem.Series{
									telem.NewSeriesSecondsTSV(10, 11, 12, 13),
									telem.NewSeriesV[int64](10, 11, 12, 13),
								},
							))).To(Succeed())
							w := MustSucceed(
								db.OpenWriter(
									ctx,
									cesium.WriterConfig{
										Channels: []cesium.ChannelKey{index, data},
										Clock:    index,
										Start:    9 * telem.SecondTS,
									},
								),
							)

							Expect(db.DeleteTimeRange(
								ctx,
								[]cesium.ChannelKey{data},
								nil,
								(8 * telem.SecondTS).Range(11*telem.SecondTS),
							)).To(matchHeld(
								data,
								(9 * telem.SecondTS).Range(11*telem.SecondTS),
							))

							By("Closing the writer and asserting we can now delete")
							Expect(w.Close(ctx)).To(Succeed())
							Expect(
								db.DeleteTimeRange(
									ctx,
									[]cesium.ChannelKey{data},
									nil,
									(8 * telem.SecondTS).Range(11*telem.SecondTS),
								),
							).To(Succeed())
							f := MustSucceed(db.Read(ctx, telem.TimeRangeMax, data))

							Expect(
								SeriesAt(f, 0).TimeRange,
							).To(Equal((11 * telem.SecondTS).Range(13*telem.SecondTS + 1)))
							Expect(
								SeriesAt(f, 0).Data,
							).To(Equal(telem.NewSeriesV[int64](11, 12, 13).Data))
						},
					)
					It(
						"Should delete normally if there is an open iterator on the channel",
						func(ctx SpecContext) {
							Expect(write(ctx, db, 10*telem.SecondTS, telem.MultiFrame(
								[]cesium.ChannelKey{index, data},
								[]telem.Series{
									telem.NewSeriesSecondsTSV(10, 11, 12, 13),
									telem.NewSeriesV[int64](10, 11, 12, 13),
								},
							))).To(Succeed())
							i := MustSucceed(
								db.OpenIterator(
									cesium.IteratorConfig{
										Bounds:   telem.TimeRangeMax,
										Channels: []cesium.ChannelKey{data},
									},
								),
							)

							Expect(i.SeekFirst(ctx)).To(BeTrue())
							Expect(i.Next(ctx, 10*telem.Second)).To(BeTrue())
							Expect(
								SeriesAt(i.Value(), 0).Data,
							).To(Equal(telem.NewSeriesV[int64](10, 11, 12, 13).Data))

							Expect(
								db.DeleteTimeRange(
									ctx,
									[]cesium.ChannelKey{data},
									nil,
									(8 * telem.SecondTS).Range(11*telem.SecondTS),
								),
							).To(Succeed())
							Expect(i.SeekFirst(ctx)).To(BeTrue())
							Expect(i.Next(ctx, 10*telem.Second)).To(BeTrue())
							Expect(
								SeriesAt(i.Value(), 0).Data,
							).To(Equal(telem.NewSeriesV[int64](11, 12, 13).Data))

							Expect(i.Close()).To(Succeed())
						},
					)
					It(
						"Should not allow deletion of an index channel when there is a data channel depending on an index channel and has data for it",
						func(ctx SpecContext) {
							Expect(write(ctx, db, 10*telem.SecondTS, telem.MultiFrame(
								[]cesium.ChannelKey{index, data},
								[]telem.Series{
									telem.NewSeriesSecondsTSV(10, 11, 12, 13),
									telem.NewSeriesV[int64](10, 11, 12, 13),
								},
							))).To(Succeed())

							Expect(db.DeleteTimeRange(
								ctx,
								[]cesium.ChannelKey{index},
								nil,
								(8 * telem.SecondTS).Range(11*telem.SecondTS),
							)).To(MatchError(fmt.Sprintf(
								"channel %v: cannot delete the index on the time "+
									"range %v: channel %v: depends on the index",
								channels[0],
								(8 * telem.SecondTS).Range(11*telem.SecondTS),
								channels[1],
							)))
						},
					)
					It(
						"Should not allow deletion of an index channel when there is a data channel with a writer open before the time range",
						func(ctx SpecContext) {
							Expect(
								writeSeries(
									ctx, db,
									index,
									10*telem.SecondTS,
									telem.NewSeriesSecondsTSV(10, 11, 12, 13),
								),
							).To(Succeed())
							w := MustSucceed(
								db.OpenWriter(
									ctx,
									cesium.WriterConfig{
										Channels: []cesium.ChannelKey{index, data},
										Clock:    index,
										Start:    9 * telem.SecondTS,
									},
								),
							)

							refusal := MatchError(fmt.Sprintf(
								"channel %v: cannot delete the index on the time "+
									"range %v: channel %v: depends on the index",
								channels[0],
								(8 * telem.SecondTS).Range(10*telem.SecondTS),
								channels[1],
							))
							if pointerLog {
								// A writer of the data writes its clock, so it claims
								// the index.
								refusal = matchHeld(
									index,
									(9 * telem.SecondTS).Range(10*telem.SecondTS),
								)
							}
							Expect(db.DeleteTimeRange(
								ctx,
								[]cesium.ChannelKey{index},
								nil,
								(8 * telem.SecondTS).Range(10*telem.SecondTS),
							)).To(refusal)

							Expect(
								db.DeleteTimeRange(
									ctx,
									[]cesium.ChannelKey{index},
									nil,
									(8 * telem.SecondTS).Range(9*telem.SecondTS),
								),
							).To(Succeed())
							Expect(w.Close(ctx)).To(Succeed())
						},
					)
					It(
						"Should not allow deletion when there are multiple channels and one of them fails",
						func(ctx SpecContext) {
							data2 := GenerateChannelKey()
							data3 := GenerateChannelKey()
							newChannels := []cesium.Channel{
								{
									Key:      data2,
									Index:    index,
									DataType: telem.Int64T,
								},
								{
									Key:      data3,
									Index:    index,
									DataType: telem.Int64T,
								},
							}

							Expect(db.CreateChannel(ctx, newChannels...)).To(Succeed())

							Expect(write(ctx, db, 10*telem.SecondTS, telem.MultiFrame(
								[]cesium.ChannelKey{index, data, data2, data3},
								[]telem.Series{
									telem.NewSeriesSecondsTSV(10, 11, 12, 13, 14),
									telem.NewSeriesV[int64](100, 101, 102, 103, 104),
									telem.NewSeriesV[int64](100, 101, 102, 103, 104),
									telem.NewSeriesV[int64](100, 101, 102, 103, 104),
								},
							),
							)).To(Succeed())

							Expect(db.DeleteTimeRange(
								ctx,
								[]cesium.ChannelKey{data, data2, index},
								nil,
								(11 * telem.SecondTS).Range(14*telem.SecondTS),
							)).To(MatchError(fmt.Sprintf(
								"channel %v: cannot delete the index on the time "+
									"range %v: channel %v: depends on the index",
								channels[0],
								(11 * telem.SecondTS).Range(14*telem.SecondTS),
								newChannels[1],
							)))
							By("Leaving the data channels untouched")
							f := MustSucceed(
								db.Read(ctx, telem.TimeRangeMax, data, data2),
							)
							Expect(f.Get(data).Series[0]).To(MatchSeriesData(
								telem.NewSeriesV[int64](100, 101, 102, 103, 104),
							))
							Expect(f.Get(data2).Series[0]).To(MatchSeriesData(
								telem.NewSeriesV[int64](100, 101, 102, 103, 104),
							))
						},
					)
					It(
						"Should delete nothing when a writer controls a later channel",
						func(ctx SpecContext) {
							data2 := GenerateChannelKey()
							Expect(db.CreateChannel(ctx, cesium.Channel{
								Key:      data2,
								Index:    index,
								DataType: telem.Int64T,
							})).To(Succeed())
							Expect(write(ctx, db, 10*telem.SecondTS, telem.MultiFrame(
								[]cesium.ChannelKey{index, data, data2},
								[]telem.Series{
									telem.NewSeriesSecondsTSV(10, 11, 12, 13, 14),
									telem.NewSeriesV[int64](100, 101, 102, 103, 104),
									telem.NewSeriesV[int64](200, 201, 202, 203, 204),
								},
							))).To(Succeed())
							w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
								Channels: []cesium.ChannelKey{index, data2},
								Clock:    index,
								Start:    15 * telem.SecondTS,
							}))
							Expect(db.DeleteTimeRange(
								ctx,
								[]cesium.ChannelKey{data, data2},
								nil,
								(11 * telem.SecondTS).Range(16*telem.SecondTS),
							)).To(matchHeld(
								data2,
								(15 * telem.SecondTS).Range(16*telem.SecondTS),
							))
							Expect(w.Close(ctx)).To(Succeed())
							f := MustSucceed(db.Read(ctx, telem.TimeRangeMax, data))
							Expect(f.Get(data).Series[0]).To(MatchSeriesData(
								telem.NewSeriesV[int64](100, 101, 102, 103, 104),
							))
						},
					)
					It(
						"Should delete nothing when a later index channel fails the check",
						func(ctx SpecContext) {
							index2 := GenerateChannelKey()
							data2 := GenerateChannelKey()
							data3 := GenerateChannelKey()
							newChannels := []cesium.Channel{
								{
									Key:      index2,
									IsIndex:  true,
									DataType: telem.TimestampT,
								},
								{
									Key:      data2,
									Index:    index2,
									DataType: telem.Int64T,
								},
								{
									Key:      data3,
									Index:    index2,
									DataType: telem.Int64T,
								},
							}
							Expect(db.CreateChannel(ctx, newChannels...)).To(Succeed())
							Expect(write(ctx, db, 10*telem.SecondTS, telem.MultiFrame(
								[]cesium.ChannelKey{index, data},
								[]telem.Series{
									telem.NewSeriesSecondsTSV(10, 11, 12, 13, 14),
									telem.NewSeriesV[int64](100, 101, 102, 103, 104),
								},
							))).To(Succeed())
							Expect(write(ctx, db, 10*telem.SecondTS, telem.MultiFrame(
								[]cesium.ChannelKey{index2, data2, data3},
								[]telem.Series{
									telem.NewSeriesSecondsTSV(10, 11, 12, 13, 14),
									telem.NewSeriesV[int64](200, 201, 202, 203, 204),
									telem.NewSeriesV[int64](300, 301, 302, 303, 304),
								},
							))).To(Succeed())

							Expect(db.DeleteTimeRange(
								ctx,
								[]cesium.ChannelKey{data, index, data2, index2},
								nil,
								(11 * telem.SecondTS).Range(14*telem.SecondTS),
							)).To(MatchError(fmt.Sprintf(
								"channel %v: cannot delete the index on the time "+
									"range %v: channel %v: depends on the index",
								newChannels[0],
								(11 * telem.SecondTS).Range(14*telem.SecondTS),
								newChannels[2],
							)))
							By("Leaving the first index group untouched")
							f := MustSucceed(
								db.Read(ctx, telem.TimeRangeMax, index, data, data2),
							)
							Expect(f.Get(index).Series[0]).To(MatchSeriesData(
								telem.NewSeriesSecondsTSV(10, 11, 12, 13, 14),
							))
							Expect(f.Get(data).Series[0]).To(MatchSeriesData(
								telem.NewSeriesV[int64](100, 101, 102, 103, 104),
							))
							Expect(f.Get(data2).Series[0]).To(MatchSeriesData(
								telem.NewSeriesV[int64](200, 201, 202, 203, 204),
							))
						},
					)
				})
			},
				Entry("on the old layout", false),
				Entry("on the pointer log layout", true),
			)
		})
	}
})

var _ = Describe("Background removal", func() {
	var (
		fsys *FaultyFS
		db   *cesium.DB
		key  cesium.ChannelKey
		errs chan error
	)
	// reopen opens db on fsys. Each spec closes db itself to wait for its removals, so
	// db does not run.
	reopen := func(ctx SpecContext) {
		GinkgoHelper()
		db = DeferCloseContext(openDBOnFS(
			ctx,
			fsys,
			cesium.WithErrorHandler(func(err error) { errs <- err }),
		))
	}
	BeforeEach(func(ctx SpecContext) {
		fsys = WrapFaultyFS(FileSystems["memFS"]())
		errs = make(chan error, 10)
		reopen(ctx)
		key = GenerateChannelKey()
		Expect(db.CreateChannel(ctx, cesium.Channel{
			Key:      key,
			IsIndex:  true,
			DataType: telem.TimestampT,
		})).To(Succeed())
	})

	// closeWaiting is true once Close waits for a wait group, which it does only after
	// it marks the DB closed.
	closeWaiting := func() bool {
		buf := make([]byte, 1<<20)
		buf = buf[:runtime.Stack(buf, true)]
		for g := range strings.SplitSeq(string(buf), "\n\n") {
			lines := strings.Split(g, "\n")
			for i := 1; i+2 < len(lines); i++ {
				if strings.HasPrefix(lines[i], "sync.(*WaitGroup).Wait(") &&
					strings.Contains(lines[i+2], "cesium.(*DB).Close(") {
					return true
				}
			}
		}
		return false
	}
	holdRemoval := func() (removing chan struct{}, release func()) {
		removing, held := make(chan struct{}), make(chan struct{})
		release = sync.OnceFunc(func() { close(held) })
		DeferCleanup(release)
		fsys.SetOptions(WithBeforeRemove(sync.OnceFunc(func() {
			close(removing)
			<-held
		})))
		return removing, release
	}

	It(
		"Should return while the removal runs and make Close wait for it",
		func(ctx SpecContext) {
			removing, release := holdRemoval()
			Expect(db.Delete([]cesium.ChannelKey{key})).To(Succeed())
			Eventually(removing).Should(BeClosed())
			Expect(fsys.Exists(channelKeyToPath(key))).To(BeTrue())
			closed := make(chan error, 1)
			go func() { closed <- db.Close(ctx) }()
			Consistently(closed).ShouldNot(Receive())
			release()
			Eventually(closed).Should(Receive(BeNil()))
			Expect(fsys.Exists(channelKeyToPath(key))).To(BeFalse())
		},
	)

	It("Should wait in Close for a removal after the ctx of Close ends", func(
		ctx SpecContext,
	) {
		removing, release := holdRemoval()
		Expect(db.Delete([]cesium.ChannelKey{key})).To(Succeed())
		Eventually(removing).Should(BeClosed())
		ended, cancel := context.WithCancel(ctx)
		cancel()
		closed := make(chan error, 1)
		go func() { closed <- db.Close(ended) }()
		Consistently(closed).ShouldNot(Receive())
		release()
		Eventually(closed).Should(Receive(BeNil()))
		Expect(fsys.Exists(channelKeyToPath(key))).To(BeFalse())
	})

	It("Should serve Metrics while Close waits for a removal", func(ctx SpecContext) {
		removing, release := holdRemoval()
		Expect(db.Delete([]cesium.ChannelKey{key})).To(Succeed())
		Eventually(removing).Should(BeClosed())
		closed := make(chan error, 1)
		go func() { closed <- db.Close(ctx) }()
		Eventually(func() error {
			_, err := db.RetrieveChannel(ctx, key)
			return err
		}).Should(MatchError(cesium.ErrDBClosed))
		metrics := make(chan cesium.Metrics, 1)
		go func() { metrics <- db.Metrics() }()
		Eventually(metrics).Should(Receive())
		Consistently(closed).ShouldNot(Receive())
		release()
		Eventually(closed).Should(Receive(Succeed()))
	})

	It("Should leave the data after a failed removal and remove it on Open", func(
		ctx SpecContext,
	) {
		fsys.SetOptions(WithFailRemove())
		Expect(db.Delete([]cesium.ChannelKey{key})).To(Succeed())
		Eventually(errs).Should(Receive(SatisfyAll(
			MatchError(ErrFault),
			beMarked(cesium.ErrRemoveFailed),
			MatchError(ContainSubstring(
				"failed to remove the files of a deleted channel",
			)),
		)))
		Expect(db.Close(ctx)).To(Succeed())
		Expect(fsys.Exists(channelKeyToPath(key))).To(BeTrue())
		fsys.SetOptions()
		reopen(ctx)
		Expect(db.RetrieveChannel(ctx, key)).Error().
			To(MatchError(cesium.ErrChannelNotFound))
		Expect(db.Close(ctx)).To(Succeed())
		Expect(fsys.Exists(channelKeyToPath(key))).To(BeFalse())
	})

	It("Should remove a directory that an older Core renamed for removal", func(
		ctx SpecContext,
	) {
		Expect(db.Close(ctx)).To(Succeed())
		renamed := MustSucceed(fsys.Sub(channelKeyToPath(key) + "-DELETE-123"))
		Expect(MustSucceed(renamed.Open("meta.json", os.O_CREATE)).Close()).
			To(Succeed())
		reopen(ctx)
		MustSucceed(db.RetrieveChannel(ctx, key))
		Expect(db.Close(ctx)).To(Succeed())
		Expect(fsys.Exists(channelKeyToPath(key) + "-DELETE-123")).To(BeFalse())
	})

	It("Should drop nothing when its intent fails, and refuse each later delete "+
		"until a restart", func(ctx SpecContext) {
		fsys.SetOptions(WithFailWriteAt("delete-intents"))
		Expect(db.Delete([]cesium.ChannelKey{key})).To(SatisfyAll(
			MatchError(ErrFault),
			MatchError(ContainSubstring("no delete can run until a restart")),
		))
		fsys.SetOptions()
		MustSucceed(db.RetrieveChannel(ctx, key))
		Expect(db.Delete([]cesium.ChannelKey{key})).To(MatchError(ErrFault))
		MustSucceed(db.RetrieveChannel(ctx, key))
		Expect(db.Close(ctx)).To(Succeed())
		reopen(ctx)
		Expect(db.Delete([]cesium.ChannelKey{key})).To(Succeed())
		Expect(db.RetrieveChannel(ctx, key)).Error().
			To(MatchError(cesium.ErrChannelNotFound))
		Expect(db.Close(ctx)).To(Succeed())
		Expect(fsys.Exists(channelKeyToPath(key))).To(BeFalse())
	})

	Describe("An index that a kept data channel names", func() {
		var data cesium.ChannelKey
		BeforeEach(func(ctx SpecContext) {
			data = GenerateChannelKey()
			Expect(db.CreateChannel(ctx, cesium.Channel{
				Key:      data,
				Index:    key,
				DataType: telem.Int64T,
			})).To(Succeed())
			Expect(write(ctx, db, 10*telem.SecondTS, telem.MultiFrame(
				[]cesium.ChannelKey{key, data},
				[]telem.Series{
					telem.NewSeriesSecondsTSV(10, 11, 12),
					telem.NewSeriesV[int64](1, 2, 3),
				},
			))).To(Succeed())
		})
		It("Should keep the files of the index through a Close, and remove them once "+
			"the data channel goes", func(ctx SpecContext) {
			Expect(db.Delete([]cesium.ChannelKey{key})).To(Succeed())
			Expect(db.Close(ctx)).To(Succeed())
			Expect(fsys.Exists(channelKeyToPath(key))).To(BeTrue())
			reopen(ctx)
			Expect(db.RetrieveChannel(ctx, key)).Error().
				To(MatchError(cesium.ErrChannelNotFound))
			fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, data))
			Expect(fr.Get(data).Series[0]).To(MatchSeriesDataV[int64](1, 2, 3))
			Expect(fsys.Exists(channelKeyToPath(key))).To(BeTrue())
			Expect(db.Delete([]cesium.ChannelKey{data})).To(Succeed())
			Expect(db.Close(ctx)).To(Succeed())
			Expect(fsys.Exists(channelKeyToPath(key))).To(BeFalse())
			Expect(fsys.Exists(channelKeyToPath(data))).To(BeFalse())
		})

		It("Should remove an index deleted with its data channel when Close starts "+
			"before the data channel's removal ends", func(ctx SpecContext) {
			removing, release := holdRemoval()
			Expect(db.Delete([]cesium.ChannelKey{key, data})).To(Succeed())
			Eventually(removing).Should(BeClosed())
			closed := make(chan error, 1)
			go func() { closed <- db.Close(ctx) }()
			// Close is not safe to call with another DB method, so the spec reads the
			// stacks to see Close wait for the removal.
			Eventually(closeWaiting).Should(BeTrue())
			release()
			Eventually(closed).Should(Receive(Succeed()))
			for _, k := range []cesium.ChannelKey{key, data} {
				Expect(fsys.Exists(channelKeyToPath(k))).To(BeFalse())
			}
		})

		It("Should keep the index of a data channel whose removal fails", func(
			ctx SpecContext,
		) {
			other := GenerateChannelKey()
			Expect(db.CreateChannel(ctx, cesium.Channel{
				Key:      other,
				Index:    key,
				DataType: telem.Int64T,
			})).To(Succeed())
			fsys.SetOptions(
				WithFailRemove(path.Join(channelKeyToPath(data), "meta.json")),
			)
			Expect(db.Delete([]cesium.ChannelKey{key, data, other})).To(Succeed())
			Eventually(errs).Should(Receive(MatchError(ErrFault)))
			// The data files go before the metadata.
			Expect(entryNames(fsys, channelKeyToPath(data))).To(ConsistOf("meta.json"))
			Eventually(fsys.Exists).
				WithArguments(channelKeyToPath(other)).
				WithTimeout(10 * time.Second).
				Should(BeFalse())
			fsys.SetOptions()
			Expect(db.Close(ctx)).To(Succeed())
			Expect(fsys.Exists(channelKeyToPath(key))).To(BeTrue())
			Expect(fsys.Exists(channelKeyToPath(data))).To(BeTrue())
			reopen(ctx)
			for _, k := range []cesium.ChannelKey{key, data, other} {
				Expect(db.RetrieveChannel(ctx, k)).Error().
					To(MatchError(cesium.ErrChannelNotFound))
			}
			Expect(db.Close(ctx)).To(Succeed())
			for _, k := range []cesium.ChannelKey{key, data, other} {
				Expect(fsys.Exists(channelKeyToPath(k))).To(BeFalse())
			}
		})
	})

	It("Should refuse a create on a key whose delete has not finished", func(
		ctx SpecContext,
	) {
		removing, release := holdRemoval()
		Expect(db.Delete([]cesium.ChannelKey{key})).To(Succeed())
		Eventually(removing).Should(BeClosed())
		create := func() error {
			return db.CreateChannel(ctx, cesium.Channel{
				Key:      key,
				IsIndex:  true,
				DataType: telem.TimestampT,
			})
		}
		Expect(create()).To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("its delete has not finished")),
		))
		release()
		Eventually(create).WithTimeout(10 * time.Second).Should(Succeed())
		Expect(db.Close(ctx)).To(Succeed())
	})

	It(
		"Should refuse a Close while a deleted channel is open, and keep its files",
		func(
			ctx SpecContext,
		) {
			i := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
				Bounds:   telem.TimeRangeMax,
				Channels: []cesium.ChannelKey{key},
			}))
			Expect(db.Delete([]cesium.ChannelKey{key})).To(Succeed())
			Expect(db.Close(ctx)).To(MatchError(cesium.ErrOpen))
			Expect(i.Close()).To(Succeed())
			Expect(db.Close(ctx)).To(Succeed())
			Expect(fsys.Exists(channelKeyToPath(key))).To(BeTrue())
			reopen(ctx)
			Expect(db.RetrieveChannel(ctx, key)).Error().
				To(MatchError(cesium.ErrChannelNotFound))
			Expect(db.Close(ctx)).To(Succeed())
			Expect(fsys.Exists(channelKeyToPath(key))).To(BeFalse())
		},
	)

	It("Should delete a channel whose files fail to close", func(ctx SpecContext) {
		fsys.SetOptions(WithFailClose("index.domain"))
		Expect(db.Delete([]cesium.ChannelKey{key})).To(Succeed())
		fsys.SetOptions()
		Expect(db.RetrieveChannel(ctx, key)).Error().
			To(MatchError(cesium.ErrChannelNotFound))
		Eventually(fsys.Exists).
			WithArguments(channelKeyToPath(key)).
			WithTimeout(10 * time.Second).
			Should(BeFalse())
		Expect(db.Delete([]cesium.ChannelKey{key})).To(Succeed())
	})

	It("Should not delete a channel once the DB is closed", func(ctx SpecContext) {
		Expect(db.Close(ctx)).To(Succeed())
		Expect(db.Delete([]cesium.ChannelKey{key})).To(MatchError(cesium.ErrDBClosed))
	})
})
