// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package unary_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	. "github.com/synnaxlabs/alamos/testutil"
	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/cesium/internal/unary"
	"github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Empty iterator bounds", func() {
	It("Should keep the view at End when Start exceeds End", func(ctx SpecContext) {
		db := MustOpen(unary.Open(ctx, unary.Config{
			FS: fs.NewMem(),
			Channel: channel.Channel{
				Key: 1, Index: 1, IsIndex: true, DataType: telem.TimestampT,
			},
			Instrumentation: PanicLogger(),
		}))
		i := MustOpen(db.OpenIterator(unary.IteratorConfig{
			Bounds: telem.TimeStampMax.Range(-2),
		}))
		Expect(i.Bounds()).To(Equal(telem.TimeStamp(-2).Range(-2)))
		Expect(i.View()).To(Equal(i.Bounds()))
		i.SetBounds(telem.TimeStamp(9).Range(4))
		Expect(i.Bounds()).To(Equal(telem.TimeStamp(4).Range(4)))
		Expect(i.View()).To(Equal(i.Bounds()))
	})
})

var _ = Describe("Iterator at an edge of its bounds", func() {
	var db *unary.DB
	BeforeEach(func(ctx SpecContext) {
		mem := fs.NewMem()
		indexDB := MustOpen(unary.Open(ctx, unary.Config{
			FS: MustSucceed(mem.Sub("index")),
			Channel: channel.Channel{
				Key: 1, Index: 1, IsIndex: true, DataType: telem.TimestampT,
			},
			Instrumentation: PanicLogger(),
		}))
		db = MustOpen(unary.Open(ctx, unary.Config{
			FS:              MustSucceed(mem.Sub("data")),
			Channel:         channel.Channel{Key: 2, Index: 1, DataType: telem.Int64T},
			Instrumentation: PanicLogger(),
		}))
		db.SetIndex(indexDB.Index())
		Expect(testutil.WriteUnary(
			ctx,
			indexDB,
			10*telem.SecondTS,
			telem.NewSeriesSecondsTSV(10, 11, 12),
		)).To(Succeed())
		Expect(testutil.WriteUnary(
			ctx,
			db,
			10*telem.SecondTS,
			telem.NewSeriesV[int64](1, 2, 3),
		)).To(Succeed())
		Expect(testutil.WriteUnary(
			ctx,
			indexDB,
			20*telem.SecondTS,
			telem.NewSeriesSecondsTSV(20, 21, 22),
		)).To(Succeed())
		Expect(testutil.WriteUnary(
			ctx,
			db,
			20*telem.SecondTS,
			telem.NewSeriesV[int64](4, 5, 6),
		)).To(Succeed())
	})

	bounds := telem.TimeRange{Start: 10 * telem.SecondTS, End: 22*telem.SecondTS + 1}

	values := func(i *unary.Iterator) []int64 {
		GinkgoHelper()
		var v []int64
		for s := range i.Value().Series() {
			v = append(v, s.Unmarshal[int64]()...)
		}
		return v
	}

	It("Should read the first domain after a Prev at the start", func(
		ctx SpecContext,
	) {
		i := MustOpen(db.OpenIterator(unary.IteratorConfig{Bounds: bounds}))
		Expect(i.SeekFirst(ctx)).To(BeTrue())
		Expect(i.Next(ctx, 11*telem.Second)).To(BeTrue())
		Expect(values(i)).To(Equal([]int64{1, 2, 3, 4}))
		Expect(i.Prev(ctx, unary.AutoSpan)).To(BeFalse())
		Expect(i.Next(ctx, 20*telem.Second)).To(BeTrue())
		Expect(values(i)).To(Equal([]int64{1, 2, 3, 4, 5, 6}))
	})

	It("Should read the last domain after a Next at the end", func(
		ctx SpecContext,
	) {
		i := MustOpen(db.OpenIterator(unary.IteratorConfig{Bounds: bounds}))
		Expect(i.SeekLast(ctx)).To(BeTrue())
		Expect(i.Prev(ctx, 11*telem.Second)).To(BeTrue())
		Expect(values(i)).To(Equal([]int64{3, 4, 5, 6}))
		Expect(i.Next(ctx, unary.AutoSpan)).To(BeFalse())
		Expect(i.Prev(ctx, 20*telem.Second)).To(BeTrue())
		Expect(values(i)).To(Equal([]int64{1, 2, 3, 4, 5, 6}))
	})
})
