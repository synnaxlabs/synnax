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
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: a Prev after a Next that reads to the end of the last domain",
	func() {
		for fsName, openFS := range FileSystems {
			Context("FS: "+fsName, func() {
				DescribeTable(
					"Should read the samples of the domain before the last one",
					func(
						ctx SpecContext,
						end telem.TimeStamp,
						limited bool,
						opts ...cesium.Option,
					) {
						db := mustOpenDBOnFS(ctx, openFS(), opts...)
						index, data := GenerateChannelKey(), GenerateChannelKey()
						createWithIndex(ctx, db, index, data, telem.Float64T)
						// writeDomain writes values at one sample per second from
						// start, in a domain of its own.
						writeDomain := func(start telem.TimeStamp, values ...float64) {
							GinkgoHelper()
							stamps := make([]telem.TimeStamp, len(values))
							for k := range stamps {
								stamps[k] = start + telem.TimeStamp(k)*telem.SecondTS
							}
							w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
								Channels: []cesium.ChannelKey{index, data},
								Clock:    index,
								Start:    start,
							}))
							MustSucceed2(w.Write(ctx, telem.MultiFrame(
								[]cesium.ChannelKey{index, data},
								[]telem.Series{
									telem.NewSeriesV(stamps...),
									telem.NewSeriesV(values...),
								},
							), nil))
							MustSucceed2(w.Commit(ctx, nil))
							Expect(w.Close()).To(Succeed())
						}
						writeDomain(10*telem.SecondTS, 1, 2, 3)
						writeDomain(20*telem.SecondTS, 4, 5, 6)
						cfg := cesium.IteratorConfig{
							Channels: []cesium.ChannelKey{data},
							Bounds: telem.TimeRange{
								Start: 10 * telem.SecondTS,
								End:   end,
							},
						}
						if limited {
							// A limit above the sample count keeps one sample per
							// group, so the average of each group is its sample.
							cfg.Reduction = telem.Reduction{
								Variant: telem.LimitReduction{
									Aggregation: telem.AggregationAverage,
									PointLimit:  100,
								},
							}
						}
						it := MustOpen(db.OpenIterator(cfg))
						values := func() []float64 {
							GinkgoHelper()
							out := make([]float64, 0, 3)
							for _, s := range it.Value().Get(data).Series {
								out = append(out, s.Unmarshal[float64]()...)
							}
							return out
						}
						Expect(it.SeekFirst()).To(BeTrue())
						Expect(it.Next(10 * telem.Second)).To(BeTrue())
						Expect(values()).To(Equal([]float64{1, 2, 3}))
						By("Reading to the end of the last domain")
						Expect(it.Next(10 * telem.Second)).To(BeTrue())
						Expect(values()).To(Equal([]float64{4, 5, 6}))
						By("Stepping back to the domain before it")
						Expect(it.Prev(10 * telem.Second)).To(BeTrue())
						Expect(values()).To(Equal([]float64{1, 2, 3}))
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
			})
		}
	},
)
