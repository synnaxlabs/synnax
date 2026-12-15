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
	"github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Empty iterator bounds", func() {
	const s = telem.SecondTS
	empty := func(i *cesium.Iterator) {
		GinkgoHelper()
		for _, span := range []telem.TimeSpan{cesium.AutoSpan, 10 * telem.Second} {
			Expect(i.Prev(span)).To(BeFalse())
			Expect(i.Next(span)).To(BeFalse())
			Expect(i.Valid()).To(BeFalse())
			Expect(i.Value().Empty()).To(BeTrue())
			Expect(i.Error()).To(Succeed())
		}
	}
	check := func(i *cesium.Iterator) {
		GinkgoHelper()
		empty(i)
		Expect(i.SeekLast()).To(BeFalse())
		empty(i)
		Expect(i.SeekFirst()).To(BeFalse())
		empty(i)
		Expect(i.SeekLE(6 * s)).To(BeFalse())
		empty(i)
		Expect(i.SeekGE(s)).To(BeFalse())
		empty(i)
	}
	for _, layout := range []struct {
		name string
		opts []cesium.Option
	}{
		{name: "the old layout"},
		{name: "the pointer log", opts: []cesium.Option{cesium.WithPointerLog()}},
	} {
		Context("on "+layout.name, func() {
			DescribeTable(
				"Should discard a failed seek when the bounds widen",
				func(
					ctx SpecContext,
					start telem.TimeStamp,
					seek func(*cesium.Iterator) bool,
				) {
					db := mustOpenDBOnFS(ctx, fs.NewMem(), layout.opts...)
					createTimed(ctx, db, 12, 10)
					cfg := cesium.IteratorConfig{
						Bounds:    (10 * s).Range(22 * s),
						Channels:  []cesium.ChannelKey{timedData},
						Timed:     []cesium.ChannelKey{timedData},
						Reduction: limitTo(3, telem.AggregationAverage),
					}
					fresh := MustOpen(db.OpenIterator(cfg))
					i := MustOpen(db.OpenIterator(cfg))
					i.SetBounds(start.Range(12 * s))
					Expect(seek(i)).To(BeFalse())
					Expect(i.Error()).To(Succeed())
					i.SetBounds(cfg.Bounds)
					Expect(i.Prev(10 * telem.Second)).To(BeTrue())
					Expect(fresh.Prev(10 * telem.Second)).To(BeTrue())
					Expect(i.Value().Get(timedData).Series).To(Equal(
						fresh.Value().Get(timedData).Series,
					))
					stamps := func(first telem.TimeStamp) {
						GinkgoHelper()
						got := i.Value().Get(timedIdx).Series
						Expect(got).To(HaveLen(1))
						Expect(got[0].Unmarshal[telem.TimeStamp]()).To(Equal(
							[]telem.TimeStamp{first + s/2, 15*s + s/2, 19*s + s/2},
						))
					}
					stamps(11 * s)
					Expect(i.SeekFirst()).To(BeTrue())
					Expect(i.Next(wholeSpan)).To(BeTrue())
					stamps(11 * s)
					Expect(i.SeekGE(12 * s)).To(BeTrue())
					Expect(i.Next(wholeSpan)).To(BeTrue())
					stamps(12 * s)
				},
				Entry("SeekFirst on equal bounds", 12*s, (*cesium.Iterator).SeekFirst),
				Entry(
					"SeekFirst on inverted bounds",
					17*s,
					(*cesium.Iterator).SeekFirst,
				),
				Entry("SeekLast on equal bounds", 12*s, (*cesium.Iterator).SeekLast),
				Entry("SeekLast on inverted bounds", 17*s, (*cesium.Iterator).SeekLast),
			)

			DescribeTable("Should read nothing until the bounds widen", func(
				ctx SpecContext,
				linked, limited bool,
			) {
				opts := append(layout.opts, cesium.WithFileSizeCap(16))
				db := mustOpenDBOnFS(ctx, fs.NewMem(), opts...)
				index, data := GenerateChannelKey(), GenerateChannelKey()
				createWithIndex(ctx, db, index, data, telem.Float64T)
				keys := []cesium.ChannelKey{index, data}
				w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
					Channels: keys, Clock: index, Start: s,
				}))
				for _, first := range []telem.TimeStamp{1, 5} {
					if first == 5 && !linked {
						Expect(w.EndDomain(ctx, nil)).To(BeFalse())
					}
					MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
						telem.NewSeriesV(first*s, (first+1)*s),
						telem.NewSeriesV(float64(first), float64(first+1)),
					}), nil))
					MustSucceed2(w.Commit(ctx, nil))
				}
				Expect(w.Close()).To(Succeed())
				cfg := cesium.IteratorConfig{Channels: keys, Bounds: (5 * s).Range(s)}
				if limited {
					cfg.Reduction = telem.Reduction{Variant: telem.LimitReduction{
						Aggregation: telem.AggregationAverage, PointLimit: 4,
					}}
				}
				i := MustOpen(db.OpenIterator(cfg))
				check(i)
				for _, bounds := range []telem.TimeRange{
					cfg.Bounds, s.Range(s), telem.TimeRangeZero,
				} {
					i.SetBounds(s.Range(2 * s))
					Expect(i.SeekFirst()).To(BeTrue())
					Expect(i.Next(cesium.AutoSpan)).To(BeTrue())
					Expect(i.Value().Get(data).Series).To(ConsistOf(
						MatchSeriesDataV[float64](1),
					))
					i.SetBounds(bounds)
					check(i)
				}
				i.SetBounds((5 * s).Range(6 * s))
				Expect(i.Prev(cesium.AutoSpan)).To(BeTrue())
				Expect(i.Value().Get(data).Series).To(ConsistOf(
					MatchSeriesDataV[float64](5),
				))
			},
				Entry("across linked segments", true, false),
				Entry("across separate stretches", false, false),
				Entry("with a limit across linked segments", true, true),
				Entry("with a limit across separate stretches", false, true),
			)
		})
	}
})
