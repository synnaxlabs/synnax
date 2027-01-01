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
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/cesium/testutil"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// observeHistory subscribes to db's history changes and returns a channel receiving
// them. Sends are non-blocking, since handlers run under the DB's locks.
func observeHistory(db *cesium.DB) <-chan cesium.HistoryChange {
	GinkgoHelper()
	changes := make(chan cesium.HistoryChange, 100)
	DeferCleanup(db.OnHistoryChange(
		func(_ context.Context, c cesium.HistoryChange) {
			select {
			case changes <- c:
			default:
			}
		},
	))
	return changes
}

func historyChange(
	kind cesium.HistoryKind,
	key cesium.ChannelKey,
	start, end telem.TimeStamp,
) cesium.HistoryChange {
	return cesium.HistoryChange{Key: key, TimeRange: start.Range(end), Kind: kind}
}

// historyTag is the key of a context value that a spec reads back in a history
// handler.
type historyTag struct{}

var _ = Describe("History", func() {
	for fsName, openFS := range FileSystems {
		Context("FS:"+fsName, Ordered, func() {
			var db *cesium.DB
			BeforeAll(func(ctx SpecContext) {
				ShouldNotLeakGoroutines()
				db = mustOpenDBOnFS(
					ctx,
					openFS(),
					cesium.WithFileSizeCap(40*telem.Byte),
				)
			})

			// index returns the index channel of key.
			index := func(key cesium.ChannelKey) testutil.Channel {
				return testutil.Channel{
					Key:      key,
					IsIndex:  true,
					DataType: telem.TimestampT,
				}
			}

			openWriter := func(
				ctx context.Context,
				key cesium.ChannelKey,
			) *cesium.Writer {
				GinkgoHelper()
				w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
					Channels: []cesium.ChannelKey{key},
					Clock:    key,
					Start:    10 * telem.SecondTS,
					Types:    testutil.Types(index(key)),
				}))
				DeferCleanup(func() { Expect(w.Close(ctx)).To(Succeed()) })
				return w
			}

			writeAndCommit := func(
				ctx context.Context,
				w *cesium.Writer,
				key cesium.ChannelKey,
				stamps ...telem.TimeStamp,
			) {
				GinkgoHelper()
				mustWrite(ctx, w, telem.UnaryFrame(
					key,
					telem.NewSeriesSecondsTSV(stamps...),
				))
				mustCommit(ctx, w)
			}

			It(
				"Should not signal the first commit of a writer at the end",
				func(ctx SpecContext) {
					key := GenerateChannelKey()
					Expect(writeSeries(
						ctx, db,
						key,
						5*telem.SecondTS,
						telem.NewSeriesSecondsTSV(5, 6),
						index(key),
					)).To(Succeed())
					changes := observeHistory(db)
					w := openWriter(ctx, key)
					writeAndCommit(ctx, w, key, 10, 11)
					Expect(changes).ToNot(Receive())
				},
			)

			It(
				"Should not signal a commit that extends the last domain",
				func(ctx SpecContext) {
					key := GenerateChannelKey()
					w := openWriter(ctx, key)
					writeAndCommit(ctx, w, key, 10, 11)
					changes := observeHistory(db)
					writeAndCommit(ctx, w, key, 12, 13)
					Expect(changes).ToNot(Receive())
				},
			)

			DescribeTable(
				"Should signal the late commits of a writer that reports them",
				func(ctx SpecContext, start telem.TimeStamp, late bool) {
					key := GenerateChannelKey()
					w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
						Channels:           []cesium.ChannelKey{key},
						Clock:              key,
						Start:              start,
						Types:              testutil.Types(index(key)),
						ReportsLateCommits: true,
					}))
					DeferCleanup(func() { Expect(w.Close(ctx)).To(Succeed()) })
					changes := observeHistory(db)
					for i := range telem.TimeSpan(2) {
						mustWrite(ctx, w, telem.UnaryFrame(
							key,
							telem.NewSeriesV(start.Add(i*telem.Second)),
						))
					}
					Expect(changes).ToNot(Receive())
					mustCommit(ctx, w)
					if late {
						Expect(changes).To(Receive(Equal(historyChange(
							cesium.HistoryCommitted,
							key,
							start,
							start.Add(telem.Second)+1,
						))))
					}
					mustCommit(ctx, w)
					Expect(changes).ToNot(Receive())
				},
				Entry("when its first sample is old", 10*telem.SecondTS, true),
				Entry(
					"but not when each sample is new",
					telem.Now().Add(telem.Hour),
					false,
				),
			)

			It(
				"Should signal a domain inserted before existing data",
				func(ctx SpecContext) {
					key := GenerateChannelKey()
					Expect(writeSeries(
						ctx, db,
						key,
						20*telem.SecondTS,
						telem.NewSeriesSecondsTSV(20, 21),
						index(key),
					)).To(Succeed())
					changes := observeHistory(db)
					Expect(writeSeries(
						ctx, db,
						key,
						10*telem.SecondTS,
						telem.NewSeriesSecondsTSV(10, 11),
						index(key),
					)).To(Succeed())
					Expect(changes).To(Receive(Equal(
						historyChange(
							cesium.HistoryAdded,
							key,
							10*telem.SecondTS,
							11*telem.SecondTS+1,
						),
					)))
					Expect(changes).ToNot(Receive())
				},
			)

			It(
				"Should signal a commit on each of its channels that has newer data",
				func(ctx SpecContext) {
					idxKey := GenerateChannelKey()
					dataKey := GenerateChannelKey()
					newKey := GenerateChannelKey()
					types := append(
						withIndex(idxKey, dataKey, telem.Int64T),
						testutil.Channel{
							Key: newKey, Index: idxKey, DataType: telem.Int64T,
						},
					)
					Expect(write(ctx, db, 20*telem.SecondTS, telem.MultiFrame(
						[]cesium.ChannelKey{idxKey, dataKey},
						[]telem.Series{
							telem.NewSeriesSecondsTSV(20, 21),
							telem.NewSeriesV[int64](1, 2),
						},
					), types...)).To(Succeed())
					changes := observeHistory(db)
					Expect(write(ctx, db, 10*telem.SecondTS, telem.MultiFrame(
						[]cesium.ChannelKey{idxKey, dataKey, newKey},
						[]telem.Series{
							telem.NewSeriesSecondsTSV(10, 11),
							telem.NewSeriesV[int64](3, 4),
							telem.NewSeriesV[int64](5, 6),
						},
					), types...)).To(Succeed())
					var first, second cesium.HistoryChange
					Expect(changes).To(Receive(&first))
					Expect(changes).To(Receive(&second))
					Expect([]cesium.HistoryChange{first, second}).To(ConsistOf(
						historyChange(
							cesium.HistoryAdded,
							idxKey,
							10*telem.SecondTS,
							11*telem.SecondTS+1,
						),
						historyChange(
							cesium.HistoryAdded,
							dataKey,
							10*telem.SecondTS,
							11*telem.SecondTS+1,
						),
					))
					Expect(changes).ToNot(Receive())
				},
			)

			It(
				"Should pass the context of the commit and the delete to the handler",
				func(ctx SpecContext) {
					key := GenerateChannelKey()
					for _, start := range []telem.TimeStamp{20, 30} {
						Expect(writeSeries(
							ctx, db,
							key,
							start*telem.SecondTS,
							telem.NewSeriesSecondsTSV(start, start+1),
							index(key),
						)).To(Succeed())
					}
					tags := make(chan any, 10)
					DeferCleanup(db.OnHistoryChange(
						func(hctx context.Context, _ cesium.HistoryChange) {
							tags <- hctx.Value(historyTag{})
						},
					))
					Expect(db.DeleteTimeRange(
						context.WithValue(ctx, historyTag{}, "delete"),
						[]cesium.ChannelKey{key},
						nil,
						(30 * telem.SecondTS).Range(31*telem.SecondTS+1),
					)).To(Succeed())
					Expect(tags).To(Receive(Equal("delete")))
					w := openWriter(ctx, key)
					writeAndCommit(
						context.WithValue(ctx, historyTag{}, "commit"),
						w, key, 10, 11,
					)
					Expect(tags).To(Receive(Equal("commit")))
				},
			)

			It(
				"Should signal each commit to a domain that is not the last",
				func(ctx SpecContext) {
					key := GenerateChannelKey()
					Expect(writeSeries(
						ctx, db,
						key,
						20*telem.SecondTS,
						telem.NewSeriesSecondsTSV(20, 21),
						index(key),
					)).To(Succeed())
					changes := observeHistory(db)
					w := openWriter(ctx, key)
					writeAndCommit(ctx, w, key, 10, 11)
					Expect(changes).To(Receive(Equal(
						historyChange(
							cesium.HistoryAdded,
							key,
							10*telem.SecondTS,
							11*telem.SecondTS+1,
						),
					)))
					writeAndCommit(ctx, w, key, 12, 13)
					Expect(changes).To(Receive(Equal(
						historyChange(
							cesium.HistoryAdded,
							key,
							11*telem.SecondTS+1,
							13*telem.SecondTS+1,
						),
					)))
				},
			)

			It(
				"Should not signal the new domain a file rollover starts",
				func(ctx SpecContext) {
					key := GenerateChannelKey()
					changes := observeHistory(db)
					w := openWriter(ctx, key)
					// Five timestamps fill the 40 byte file, so this commit rolls over.
					writeAndCommit(ctx, w, key, 10, 11, 12, 13, 14)
					writeAndCommit(ctx, w, key, 15, 16)
					writeAndCommit(ctx, w, key, 17, 18)
					Expect(changes).ToNot(Receive())
				},
			)

			It(
				"Should signal a delete on each channel it removes data from",
				func(ctx SpecContext) {
					idxKey := GenerateChannelKey()
					dataKey := GenerateChannelKey()
					Expect(write(ctx, db, 10*telem.SecondTS, telem.MultiFrame(
						[]cesium.ChannelKey{idxKey, dataKey},
						[]telem.Series{
							telem.NewSeriesSecondsTSV(10, 11, 12, 13),
							telem.NewSeriesV[int64](1, 2, 3, 4),
						},
					), withIndex(idxKey, dataKey, telem.Int64T)...)).To(Succeed())
					changes := observeHistory(db)
					tr := (11 * telem.SecondTS).Range(13 * telem.SecondTS)
					Expect(db.DeleteTimeRange(
						ctx,
						[]cesium.ChannelKey{idxKey, dataKey},
						nil, tr,
					)).To(Succeed())
					var first, second cesium.HistoryChange
					Expect(changes).To(Receive(&first))
					Expect(changes).To(Receive(&second))
					Expect([]cesium.HistoryChange{first, second}).To(ConsistOf(
						cesium.HistoryChange{
							Key:       idxKey,
							TimeRange: tr,
							Kind:      cesium.HistoryDeleted,
						},
						cesium.HistoryChange{
							Key:       dataKey,
							TimeRange: tr,
							Kind:      cesium.HistoryDeleted,
						},
					))
				},
			)

			It(
				"Should not signal a delete that removes nothing",
				func(ctx SpecContext) {
					key := GenerateChannelKey()
					Expect(writeSeries(
						ctx, db,
						key,
						10*telem.SecondTS,
						telem.NewSeriesSecondsTSV(10, 11),
						index(key),
					)).To(Succeed())
					changes := observeHistory(db)
					Expect(db.DeleteTimeRange(
						ctx,
						[]cesium.ChannelKey{key},
						nil, (20 * telem.SecondTS).Range(30*telem.SecondTS),
					)).To(Succeed())
					Expect(changes).ToNot(Receive())
				},
			)
		})
	}
})
