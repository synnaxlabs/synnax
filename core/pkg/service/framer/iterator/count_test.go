// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package iterator_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	calctestutil "github.com/synnaxlabs/synnax/pkg/service/calculation/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/framer/iterator"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// Each spec reads 2 samples of each channel in a step, as a read does whose steps
// storage cuts to its limit of bytes.
var _ = Describe("Reads of a count of samples", Ordered, func() {
	var (
		iteratorSvc                *iterator.Service
		dense, sparse, other, calc channel.Key
	)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		node := testutil.NewNode(ctx)
		svc, channelSvc, calcSvc := openServices(ctx, node)
		iteratorSvc = svc
		create := func(name string, seconds ...float64) channel.Key {
			GinkgoHelper()
			ch := channel.Channel{Handle: name, DataType: telem.Float32T}
			channeltestutil.Create(ctx, node.DB, channelSvc, &ch)
			samples := make([]float32, len(seconds))
			for i, s := range seconds {
				samples[i] = float32(s)
			}
			writeSamples(
				ctx,
				node,
				channel.Keys{ch.Key()},
				telem.NewSeries(stampsAt(seconds...)),
				telem.NewSeries(samples),
			)
			return ch.Key()
		}
		dense = create("count_dense", span(1, 7)...)
		sparse = create("count_sparse", 4)
		other = create("count_other", span(1, 7)...)
		// The calculation fails on sample 4, which only a later step reaches.
		calc = MustSucceed(calctestutil.Creator{
			DB: node.DB, Channel: channelSvc, Calculation: calcSvc,
		}.Create(ctx, calctestutil.Calculation{
			Handle:     "count_calc",
			Expression: "return f32(12 / (i64(count_dense) - 4))",
		})).Key()
	})

	DescribeTable("Should step until each stored channel has its count",
		func(
			ctx SpecContext,
			n int64,
			newest bool,
			expDense, expSparse, expOther, expCalc []float32,
		) {
			keys := channel.Keys{dense, sparse, other, calc}
			iter := MustSucceed(iteratorSvc.Open(ctx, iterator.Config{
				Keys:      keys,
				Bounds:    telem.TimeRangeMax,
				ChunkSize: 2,
			}))
			read := iter.ReadOldest
			if newest {
				read = iter.ReadNewest
			}
			got := make(map[channel.Key][]float32)
			for _, fr := range read(n, keys, channel.Keys{dense, sparse}) {
				for _, key := range keys {
					for _, s := range fr.Get(key).Series {
						got[key] = append(got[key], s.Unmarshal[float32]()...)
					}
				}
			}
			Expect(iter.Close()).To(Succeed())
			Expect(got).To(Equal(map[channel.Key][]float32{
				dense: expDense, sparse: expSparse, other: expOther, calc: expCalc,
			}))
		},
		Entry("the newest, in one step", int64(2), true,
			[]float32{6, 7}, []float32{4}, []float32{6, 7}, []float32{6, 4}),
		Entry("the newest, cutting the last step", int64(5), true,
			[]float32{3, 4, 5, 6, 7}, []float32{4}, []float32{6, 7}, []float32{6, 4}),
		Entry("the newest, of more than exist", int64(20), true,
			[]float32{1, 2, 3, 4, 5, 6, 7}, []float32{4}, []float32{6, 7},
			[]float32{6, 4}),
		Entry("the oldest, in one step", int64(2), false,
			[]float32{1, 2}, []float32{4}, []float32{1, 2}, []float32{-4, -6}),
		Entry("the oldest, cutting the last step", int64(5), false,
			[]float32{1, 2, 3, 4, 5}, []float32{4}, []float32{1, 2},
			[]float32{-4, -6}),
		Entry("the oldest, of more than exist", int64(20), false,
			[]float32{1, 2, 3, 4, 5, 6, 7}, []float32{4}, []float32{1, 2},
			[]float32{-4, -6}),
	)

	It("Should return no frame when no channel has a sample", func(ctx SpecContext) {
		keys := channel.Keys{dense}
		iter := MustSucceed(iteratorSvc.Open(ctx, iterator.Config{
			Keys:      keys,
			Bounds:    telem.NewRangeSeconds(50, 60),
			ChunkSize: 2,
		}))
		Expect(iter.ReadNewest(2, keys, keys)).To(BeEmpty())
		Expect(iter.ReadOldest(2, keys, keys)).To(BeEmpty())
		Expect(iter.Close()).To(Succeed())
	})
})
