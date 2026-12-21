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
	"github.com/synnaxlabs/cesium/testutil"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: a Prev after a Next that reads to the end of the last domain",
	func() {
		// limit is above the sample count, so it keeps one sample per group, and the
		// average of each group is its sample.
		limit := telem.Reduction{Variant: telem.LimitReduction{
			Aggregation: telem.AggregationAverage,
			PointLimit:  100,
		}}
		for fsName, openFS := range FileSystems {
			Context("FS: "+fsName, func() {
				// openDomains opens a database that holds 1 2 3 at 10, 11, and 12 s and
				// 4 5 6 at 20, 21, and 22 s, each in a domain of its own, and returns
				// it with the key of the data channel.
				openDomains := func(
					ctx SpecContext,
					opts ...cesium.Option,
				) (*cesium.DB, cesium.ChannelKey) {
					GinkgoHelper()
					db := mustOpenDBOnFS(ctx, openFS(), opts...)
					index, data := GenerateChannelKey(), GenerateChannelKey()
					types := testutil.Types(
						testutil.Channel{
							Key:      index,
							IsIndex:  true,
							DataType: telem.TimestampT,
						},
						testutil.Channel{
							Key:      data,
							Index:    index,
							DataType: telem.Float64T,
						},
					)
					for _, start := range []telem.TimeStamp{10, 20} {
						values := []float64{1, 2, 3}
						if start == 20 {
							values = []float64{4, 5, 6}
						}
						stamps := make([]telem.TimeStamp, len(values))
						for k := range stamps {
							stamps[k] = (start + telem.TimeStamp(k)) * telem.SecondTS
						}
						w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
							Channels: []cesium.ChannelKey{index, data},
							Clock:    index,
							Start:    start * telem.SecondTS,
							Types:    types,
						}))
						MustSucceed2(w.Write(ctx, telem.MultiFrame(
							[]cesium.ChannelKey{index, data},
							[]telem.Series{
								telem.NewSeriesV(stamps...),
								telem.NewSeriesV(values...),
							},
						), nil))
						MustSucceed2(w.Commit(ctx, nil))
						Expect(w.Close(ctx)).To(Succeed())
					}
					return db, data
				}
				valuesOf := func(it *cesium.Iterator, data cesium.ChannelKey) []float64 {
					GinkgoHelper()
					out := make([]float64, 0, 3)
					for _, s := range it.Value().Get(data).Series {
						out = append(out, s.Unmarshal[float64]()...)
					}
					return out
				}

				DescribeTable(
					"Should read the samples of the domain before the last one",
					func(
						ctx SpecContext,
						end telem.TimeStamp,
						limited bool,
						opts ...cesium.Option,
					) {
						db, data := openDomains(ctx, opts...)
						cfg := cesium.IteratorConfig{
							Channels: []cesium.ChannelKey{data},
							Bounds: telem.TimeRange{
								Start: 10 * telem.SecondTS,
								End:   end,
							},
						}
						if limited {
							cfg.Reduction = limit
						}
						it := MustOpen(db.OpenIterator(cfg))
						Expect(it.SeekFirst(ctx)).To(BeTrue())
						Expect(it.Next(ctx, 10*telem.Second)).To(BeTrue())
						Expect(valuesOf(it, data)).To(Equal([]float64{1, 2, 3}))
						By("Reading to the end of the last domain")
						Expect(it.Next(ctx, 10*telem.Second)).To(BeTrue())
						Expect(valuesOf(it, data)).To(Equal([]float64{4, 5, 6}))
						By("Stepping back to the domain before it")
						Expect(it.Prev(ctx, 10*telem.Second)).To(BeTrue())
						Expect(valuesOf(it, data)).To(Equal([]float64{1, 2, 3}))
						Expect(it.Error()).To(Succeed())
					},
					Entry(
						"when the bounds end past the last domain",
						40*telem.SecondTS,
						false,
					),
					Entry(
						"when the bounds end at the end of the last domain",
						22*telem.SecondTS+1,
						false,
					),
					Entry(
						"on the pointer log, when the bounds end past the last domain",
						40*telem.SecondTS,
						false,
						cesium.WithPointerLog(),
					),
					Entry(
						"on the pointer log, when the bounds end at the end of the last "+
							"domain",
						22*telem.SecondTS+1,
						false,
						cesium.WithPointerLog(),
					),
					Entry(
						"under a limit, when the bounds end past the last domain",
						40*telem.SecondTS,
						true,
					),
					Entry(
						"under a limit, when the bounds end at the end of the last "+
							"domain",
						22*telem.SecondTS+1,
						true,
					),
					Entry(
						"on the pointer log under a limit, when the bounds end past the "+
							"last domain",
						40*telem.SecondTS,
						true,
						cesium.WithPointerLog(),
					),
					Entry(
						"on the pointer log under a limit, when the bounds end at the "+
							"end of the last domain",
						22*telem.SecondTS+1,
						true,
						cesium.WithPointerLog(),
					),
				)

				DescribeTable(
					"Should read both domains back in automatic spans after a Next "+
						"that finds nothing past the last domain",
					func(ctx SpecContext, limited bool, opts ...cesium.Option) {
						db, data := openDomains(ctx, opts...)
						cfg := cesium.IteratorConfig{
							Channels: []cesium.ChannelKey{data},
							Bounds: telem.TimeRange{
								Start: 10 * telem.SecondTS,
								End:   40 * telem.SecondTS,
							},
							AutoChunkSize: 3,
						}
						if limited {
							cfg.Reduction = limit
						}
						it := MustOpen(db.OpenIterator(cfg))
						Expect(it.SeekFirst(ctx)).To(BeTrue())
						Expect(it.Next(ctx, cesium.AutoSpan)).To(BeTrue())
						Expect(valuesOf(it, data)).To(Equal([]float64{1, 2, 3}))
						Expect(it.Next(ctx, cesium.AutoSpan)).To(BeTrue())
						Expect(valuesOf(it, data)).To(Equal([]float64{4, 5, 6}))
						By("Stepping past the last domain")
						Expect(it.Next(ctx, cesium.AutoSpan)).To(BeFalse())
						By("Stepping back through both domains")
						Expect(it.Prev(ctx, cesium.AutoSpan)).To(BeTrue())
						Expect(valuesOf(it, data)).To(Equal([]float64{4, 5, 6}))
						Expect(it.Prev(ctx, cesium.AutoSpan)).To(BeTrue())
						Expect(valuesOf(it, data)).To(Equal([]float64{1, 2, 3}))
						Expect(it.Error()).To(Succeed())
					},
					Entry("with no reduction", false),
					Entry("on the pointer log", false, cesium.WithPointerLog()),
					Entry("under a limit", true),
					Entry(
						"on the pointer log under a limit",
						true,
						cesium.WithPointerLog(),
					),
				)
			})
		}
	},
)
