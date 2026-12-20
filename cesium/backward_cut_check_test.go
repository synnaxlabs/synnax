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
	"github.com/synnaxlabs/cesium/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe(
	"Check: a backward reduced read across two domains of one index",
	func() {
		DescribeTable(
			"Should end a full backward chunk at a domain that does not hold "+
				"its cut group",
			func(ctx SpecContext, opts ...cesium.Option) {
				db := MustSucceed(cesium.Open(
					ctx,
					"",
					append([]cesium.Option{
						cesium.WithFS(xfs.NewMem()),
						cesium.WithLogFileSize(minLogFileSize),
					}, opts...)...,
				))
				stop := StartRun(db.Run)
				DeferCleanup(func(ctx SpecContext) {
					stop()
					Expect(db.Close(ctx)).To(Succeed())
				})
				idx, data := cesium.ChannelKey(1), cesium.ChannelKey(2)
				keys := []cesium.ChannelKey{idx, data}
				types := testutil.Types(
					testutil.Channel{
						Key:      idx,
						IsIndex:  true,
						DataType: telem.TimestampT,
					},
					testutil.Channel{Key: data, Index: idx, DataType: telem.Float64T},
				)
				// write writes ten samples from start in a writer of its own, so each
				// call makes a domain of its own.
				write := func(ctx context.Context, start int, first float64) {
					GinkgoHelper()
					stamps := make([]telem.TimeStamp, 10)
					values := make([]float64, 10)
					for j := range stamps {
						stamps[j] = telem.TimeStamp(start + j)
						values[j] = first + float64(j)
					}
					w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
						Channels: keys,
						Clock:    idx,
						Start:    telem.TimeStamp(start),
						Types:    types,
					}))
					MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
						telem.NewSeries(stamps),
						telem.NewSeries(values),
					}), nil))
					MustSucceed2(w.Commit(ctx, nil))
					Expect(w.Close(ctx)).To(Succeed())
				}
				write(ctx, 10, 0)
				write(ctx, 30, 100)
				// The delete keeps the index, so the data of the second domain starts
				// at the third sample of its first group.
				Expect(
					db.DeleteTimeRange(
						ctx,
						[]cesium.ChannelKey{data},
						nil,
						telem.TimeRange{
							Start: 30,
							End:   32,
						},
					),
				).To(Succeed())
				iter := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
					Bounds:        telem.TimeRange{Start: 10, End: 40},
					Channels:      []cesium.ChannelKey{data},
					AutoChunkSize: 3,
					Reduction: telem.Reduction{Variant: telem.LimitReduction{
						Aggregation: telem.AggregationAverage,
						PointLimit:  5,
					}},
				}))
				DeferCleanup(func() { Expect(iter.Close()).To(Succeed()) })
				values := func() []float64 {
					GinkgoHelper()
					read := iter.Value().Get(data)
					out := make([]float64, 0, read.Len())
					for _, s := range read.Series {
						out = append(out, s.Unmarshal[float64]()...)
					}
					return out
				}
				// Each group holds four samples and averages to one point, and each
				// chunk holds three points. The first chunk fills on the second domain
				// with its first group cut, so it moves to the first domain to finish
				// that group.
				Expect(iter.SeekLast(ctx)).To(BeTrue())
				Expect(iter.Prev(ctx, cesium.AutoSpan)).To(BeTrue())
				Expect(values()).To(Equal([]float64{102.5, 105.5, 108.5}))
				Expect(iter.Prev(ctx, cesium.AutoSpan)).To(BeTrue())
				Expect(values()).To(Equal([]float64{1.5, 5.5, 8.5}))
				Expect(iter.Prev(ctx, cesium.AutoSpan)).To(BeFalse())
				Expect(iter.Error()).To(Succeed())
			},
			Entry("in the domain layout"),
			Entry("in the pointer log", cesium.WithPointerLog()),
		)
	},
)
