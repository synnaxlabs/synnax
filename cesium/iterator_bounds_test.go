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
	"github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Empty iterator bounds", func() {
	const s = telem.SecondTS
	empty := func(ctx context.Context, i *cesium.Iterator, span telem.TimeSpan) {
		GinkgoHelper()
		Expect(i.Prev(ctx, span)).To(BeFalse())
		Expect(i.Next(ctx, span)).To(BeFalse())
		Expect(i.Valid()).To(BeFalse())
		Expect(i.Value().Empty()).To(BeTrue())
		Expect(i.Error()).To(Succeed())
	}
	check := func(ctx context.Context, i *cesium.Iterator, span telem.TimeSpan) {
		GinkgoHelper()
		Expect(i.Valid()).To(BeFalse())
		Expect(i.Value().Empty()).To(BeTrue())
		empty(ctx, i, span)
		Expect(i.SeekLast(ctx)).To(BeFalse())
		empty(ctx, i, span)
		Expect(i.SeekFirst(ctx)).To(BeFalse())
		empty(ctx, i, span)
		Expect(i.SeekLE(ctx, 6*s)).To(BeFalse())
		empty(ctx, i, span)
		Expect(i.SeekGE(ctx, s)).To(BeFalse())
		empty(ctx, i, span)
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
					seek func(*cesium.Iterator, context.Context) bool,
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
					Expect(seek(i, ctx)).To(BeFalse())
					Expect(i.Error()).To(Succeed())
					i.SetBounds(cfg.Bounds)
					Expect(i.Prev(ctx, 10*telem.Second)).To(BeTrue())
					Expect(fresh.Prev(ctx, 10*telem.Second)).To(BeTrue())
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
					Expect(i.SeekFirst(ctx)).To(BeTrue())
					Expect(i.Next(ctx, wholeSpan)).To(BeTrue())
					stamps(11 * s)
					Expect(i.SeekGE(ctx, 12*s)).To(BeTrue())
					Expect(i.Next(ctx, wholeSpan)).To(BeTrue())
					stamps(12 * s)
					i.SetBounds(cfg.Bounds)
					Expect(i.Prev(ctx, 10*telem.Second)).To(BeTrue())
					stamps(11 * s)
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

			entries := make([]TableEntry, 0, 24)
			for _, b := range []struct {
				name string
				tr   telem.TimeRange
			}{
				{"inverted bounds", (5 * s).Range(s)},
				{"equal bounds", s.Range(s)},
				{"zero bounds", telem.TimeRangeZero},
			} {
				for _, sp := range []struct {
					name string
					span telem.TimeSpan
				}{
					{"an automatic span", cesium.AutoSpan},
					{"a fixed span", 10 * telem.Second},
				} {
					name := b.name + " and " + sp.name
					entries = append(entries,
						Entry(name+", linked", b.tr, sp.span, true, false),
						Entry(name+", separate", b.tr, sp.span, false, false),
						Entry(name+", linked, limit", b.tr, sp.span, true, true),
						Entry(name+", separate, limit", b.tr, sp.span, false, true),
					)
				}
			}
			DescribeTable("Should read nothing until the bounds widen", func(
				ctx SpecContext,
				bounds telem.TimeRange,
				span telem.TimeSpan,
				linked, limited bool,
			) {
				opts := append(layout.opts, cesium.WithFileSizeCap(16))
				db := mustOpenDBOnFS(ctx, fs.NewMem(), opts...)
				index, data := GenerateChannelKey(), GenerateChannelKey()
				keys := []cesium.ChannelKey{index, data}
				w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
					Channels: keys,
					Clock:    index,
					Start:    s,
					Types:    testutil.Types(withIndex(index, data, telem.Float64T)...),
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
				Expect(w.Close(ctx)).To(Succeed())
				cfg := cesium.IteratorConfig{Channels: keys, Bounds: bounds}
				if limited {
					cfg.Reduction = limitTo(4, telem.AggregationAverage)
				}
				i := MustOpen(db.OpenIterator(cfg))
				check(ctx, i, span)
				i.SetBounds(s.Range(2 * s))
				Expect(i.SeekFirst(ctx)).To(BeTrue())
				Expect(i.Next(ctx, cesium.AutoSpan)).To(BeTrue())
				Expect(i.Value().Get(data).Series).To(ConsistOf(
					MatchSeriesDataV[float64](1),
				))
				i.SetBounds(bounds)
				check(ctx, i, span)
				i.SetBounds((5 * s).Range(6 * s))
				Expect(i.Prev(ctx, cesium.AutoSpan)).To(BeTrue())
				Expect(i.Value().Get(data).Series).To(ConsistOf(
					MatchSeriesDataV[float64](5),
				))
			}, entries)
		})
	}
})
