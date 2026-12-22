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

var _ = Describe("Check: a read that turns at an end of the domains", func() {
	// limit is above the sample count, so it keeps one sample per group, and the
	// average of each group is its sample.
	limit := telem.Reduction{Variant: telem.LimitReduction{
		Aggregation: telem.AggregationAverage,
		PointLimit:  100,
	}}
	for fsName, openFS := range FileSystems {
		Context("FS: "+fsName, func() {
			// write writes values at whole seconds from start through a new writer
			// on the index, and commits them as one domain.
			write := func(
				ctx SpecContext,
				db *cesium.DB,
				index, data cesium.ChannelKey,
				start telem.TimeStamp,
				values ...float64,
			) {
				GinkgoHelper()
				stamps := make([]telem.TimeStamp, len(values))
				for k := range stamps {
					stamps[k] = (start + telem.TimeStamp(k)) * telem.SecondTS
				}
				w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
					Channels: []cesium.ChannelKey{index, data},
					Clock:    index,
					Start:    start * telem.SecondTS,
					Types: testutil.Types(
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
					),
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
			// openDomains opens a database that holds 1 2 3 at 10, 11, and 12 s and 4 5
			// 6 at 20, 21, and 22 s, each in a domain of its own.
			openDomains := func(
				ctx SpecContext,
				opts ...cesium.Option,
			) (*cesium.DB, cesium.ChannelKey, cesium.ChannelKey) {
				GinkgoHelper()
				db := mustOpenDBOnFS(ctx, openFS(), opts...)
				index, data := GenerateChannelKey(), GenerateChannelKey()
				write(ctx, db, index, data, 10, 1, 2, 3)
				write(ctx, db, index, data, 20, 4, 5, 6)
				return db, index, data
			}
			valuesOf := func(it *cesium.Iterator, key cesium.ChannelKey) []float64 {
				GinkgoHelper()
				out := make([]float64, 0, 3)
				for _, s := range it.Value().Get(key).Series {
					out = append(out, s.Unmarshal[float64]()...)
				}
				return out
			}
			configOf := func(
				bounds telem.TimeRange,
				limited bool,
				keys ...cesium.ChannelKey,
			) cesium.IteratorConfig {
				cfg := cesium.IteratorConfig{Channels: keys, Bounds: bounds}
				if limited {
					cfg.Reduction = limit
				}
				return cfg
			}

			DescribeTable(
				"Should read the samples of the domain after the first one after a Prev "+
					"that reads to the start of the first domain",
				func(
					ctx SpecContext,
					start telem.TimeStamp,
					limited bool,
					opts ...cesium.Option,
				) {
					db, _, data := openDomains(ctx, opts...)
					it := MustOpen(db.OpenIterator(configOf(
						telem.TimeRange{Start: start, End: 40 * telem.SecondTS},
						limited,
						data,
					)))
					Expect(it.SeekLast(ctx)).To(BeTrue())
					Expect(it.Prev(ctx, 10*telem.Second)).To(BeTrue())
					Expect(valuesOf(it, data)).To(Equal([]float64{4, 5, 6}))
					By("Reading to the start of the first domain")
					Expect(it.Prev(ctx, 10*telem.Second)).To(BeTrue())
					Expect(valuesOf(it, data)).To(Equal([]float64{1, 2, 3}))
					By("Stepping on to the domain after it")
					Expect(it.Next(ctx, 10*telem.Second)).To(BeTrue())
					Expect(valuesOf(it, data)).To(Equal([]float64{4, 5, 6}))
					Expect(it.Error()).To(Succeed())
				},
				Entry("when the bounds start before the first domain", 0*telem.SecondTS,
					false),
				Entry("when the bounds start at the first domain", 10*telem.SecondTS,
					false),
				Entry("under a limit, when the bounds start before the first domain",
					0*telem.SecondTS, true),
				Entry("under a limit, when the bounds start at the first domain",
					10*telem.SecondTS, true),
				Entry(
					"on the pointer log, when the bounds start before the first domain",
					0*telem.SecondTS,
					false,
					cesium.WithPointerLog(),
				),
				Entry("on the pointer log under a limit, when the bounds start at the "+
					"first domain", 10*telem.SecondTS, true, cesium.WithPointerLog()),
			)

			DescribeTable(
				"Should read both domains on in automatic spans after a Prev that finds "+
					"nothing before the first domain",
				func(ctx SpecContext, limited bool, opts ...cesium.Option) {
					db, _, data := openDomains(ctx, opts...)
					cfg := configOf(
						(10 * telem.SecondTS).Range(40*telem.SecondTS),
						limited,
						data,
					)
					cfg.AutoChunkSize = 3
					it := MustOpen(db.OpenIterator(cfg))
					Expect(it.SeekLast(ctx)).To(BeTrue())
					Expect(it.Prev(ctx, cesium.AutoSpan)).To(BeTrue())
					Expect(valuesOf(it, data)).To(Equal([]float64{4, 5, 6}))
					Expect(it.Prev(ctx, cesium.AutoSpan)).To(BeTrue())
					Expect(valuesOf(it, data)).To(Equal([]float64{1, 2, 3}))
					Expect(it.Prev(ctx, cesium.AutoSpan)).To(BeFalse())
					By("Stepping on from the start of the first domain")
					Expect(it.Next(ctx, cesium.AutoSpan)).To(BeTrue())
					Expect(valuesOf(it, data)).To(Equal([]float64{1, 2, 3}))
					Expect(it.Next(ctx, cesium.AutoSpan)).To(BeTrue())
					Expect(valuesOf(it, data)).To(Equal([]float64{4, 5, 6}))
					Expect(it.Error()).To(Succeed())
				},
				Entry("with no reduction", false),
				Entry("under a limit", true),
				Entry("on the pointer log", false, cesium.WithPointerLog()),
				Entry(
					"on the pointer log under a limit",
					true,
					cesium.WithPointerLog(),
				),
			)

			DescribeTable(
				"Should give the stamps of the domain before the last one after a Next "+
					"that reads past the last domain",
				func(ctx SpecContext, limited bool, opts ...cesium.Option) {
					db, index, data := openDomains(ctx, opts...)
					cfg := configOf(
						(10 * telem.SecondTS).Range(40*telem.SecondTS),
						limited,
						data,
					)
					cfg.Timed = []cesium.ChannelKey{data}
					it := MustOpen(db.OpenIterator(cfg))
					Expect(it.SeekFirst(ctx)).To(BeTrue())
					Expect(it.Next(ctx, 10*telem.Second)).To(BeTrue())
					Expect(it.Next(ctx, 10*telem.Second)).To(BeTrue())
					Expect(it.Next(ctx, 10*telem.Second)).To(BeFalse())
					Expect(it.Prev(ctx, 10*telem.Second)).To(BeTrue())
					Expect(valuesOf(it, data)).To(Equal([]float64{4, 5, 6}))
					Expect(it.Prev(ctx, 10*telem.Second)).To(BeTrue())
					Expect(valuesOf(it, data)).To(Equal([]float64{1, 2, 3}))
					stamps := make([]telem.TimeStamp, 0, 3)
					for _, s := range it.Value().Get(index).Series {
						stamps = append(stamps, s.Unmarshal[telem.TimeStamp]()...)
					}
					Expect(stamps).To(Equal([]telem.TimeStamp{
						10 * telem.SecondTS,
						11 * telem.SecondTS,
						12 * telem.SecondTS,
					}))
					Expect(it.Error()).To(Succeed())
				},
				Entry("with no reduction", false),
				Entry("under a limit", true),
				Entry(
					"on the pointer log under a limit",
					true,
					cesium.WithPointerLog(),
				),
			)

			DescribeTable(
				"Should step back on a channel whose domains end before those of another "+
					"channel in the read",
				func(ctx SpecContext, limited bool, opts ...cesium.Option) {
					db, _, data := openDomains(ctx, opts...)
					index2, data2 := GenerateChannelKey(), GenerateChannelKey()
					// The sample at 10 s starts both channels at the same instant.
					write(ctx, db, index2, data2, 10, 0)
					write(ctx, db, index2, data2, 30, 7, 8, 9)
					it := MustOpen(db.OpenIterator(configOf(
						(10 * telem.SecondTS).Range(40*telem.SecondTS),
						limited,
						data,
						data2,
					)))
					Expect(it.SeekFirst(ctx)).To(BeTrue())
					Expect(it.Next(ctx, 10*telem.Second)).To(BeTrue())
					Expect(valuesOf(it, data)).To(Equal([]float64{1, 2, 3}))
					Expect(valuesOf(it, data2)).To(Equal([]float64{0}))
					Expect(it.Next(ctx, 10*telem.Second)).To(BeTrue())
					Expect(valuesOf(it, data)).To(Equal([]float64{4, 5, 6}))
					Expect(valuesOf(it, data2)).To(BeEmpty())
					By("Reading past the last domain of the first channel")
					Expect(it.Next(ctx, 10*telem.Second)).To(BeTrue())
					Expect(valuesOf(it, data)).To(BeEmpty())
					Expect(valuesOf(it, data2)).To(Equal([]float64{7, 8, 9}))
					By("Stepping back to the last domain of the first channel")
					Expect(it.Prev(ctx, 10*telem.Second)).To(BeTrue())
					Expect(valuesOf(it, data)).To(Equal([]float64{4, 5, 6}))
					Expect(valuesOf(it, data2)).To(BeEmpty())
					Expect(it.Prev(ctx, 10*telem.Second)).To(BeTrue())
					Expect(valuesOf(it, data)).To(Equal([]float64{1, 2, 3}))
					Expect(valuesOf(it, data2)).To(Equal([]float64{0}))
					Expect(it.Error()).To(Succeed())
				},
				Entry("with no reduction", false),
				Entry("under a limit", true),
				Entry("on the pointer log", false, cesium.WithPointerLog()),
				Entry(
					"on the pointer log under a limit",
					true,
					cesium.WithPointerLog(),
				),
			)

			DescribeTable(
				"Should read back from the end of new bounds with no seek",
				func(ctx SpecContext, span telem.TimeSpan, limited bool,
					opts ...cesium.Option,
				) {
					db, _, data := openDomains(ctx, opts...)
					cfg := configOf(
						(10 * telem.SecondTS).Range(40*telem.SecondTS),
						limited,
						data,
					)
					cfg.AutoChunkSize = 3
					it := MustOpen(db.OpenIterator(cfg))
					Expect(it.SeekFirst(ctx)).To(BeTrue())
					Expect(it.Next(ctx, 10*telem.Second)).To(BeTrue())
					Expect(valuesOf(it, data)).To(Equal([]float64{1, 2, 3}))
					it.SetBounds((10 * telem.SecondTS).Range(23 * telem.SecondTS))
					Expect(it.Prev(ctx, span)).To(BeTrue())
					Expect(valuesOf(it, data)).To(Equal([]float64{4, 5, 6}))
					Expect(it.Prev(ctx, span)).To(BeTrue())
					Expect(valuesOf(it, data)).To(Equal([]float64{1, 2, 3}))
					Expect(it.Error()).To(Succeed())
				},
				Entry("in spans of 10 s", 10*telem.Second, false),
				Entry("in spans of 10 s under a limit", 10*telem.Second, true),
				Entry("in automatic spans", cesium.AutoSpan, false),
				Entry("on the pointer log in spans of 10 s under a limit",
					10*telem.Second, true, cesium.WithPointerLog()),
				Entry("on the pointer log in automatic spans", cesium.AutoSpan, false,
					cesium.WithPointerLog()),
			)
		})
	}
})
