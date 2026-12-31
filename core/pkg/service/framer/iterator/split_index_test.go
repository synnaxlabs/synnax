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
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer/iterator"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe(
	"Samples that v0.62 stored over an index written in two writes",
	Ordered,
	func() {
		var (
			node        testutil.Node
			iteratorSvc *iterator.Service
			channelSvc  *channel.Service
		)
		BeforeAll(func(ctx SpecContext) {
			ShouldNotLeakGoroutines()
			node = testutil.NewNode(ctx)
			iteratorSvc, channelSvc, _ = openServices(ctx, node)
		})

		It("Should read every sample of data written in one write over an index "+
			"written in two", func(ctx SpecContext) {
			index, data := createIndexedPair(ctx, node, channelSvc, "split_index")
			write := func(ch channel.Channel, start float64, samples telem.Series) {
				GinkgoHelper()
				storeOnIndex(
					ctx,
					node,
					index,
					secs(start),
					[]channel.Channel{ch},
					samples,
				)
			}
			write(index, 1, telem.NewSeries(stampsAt(span(1, 5)...)))
			write(index, 6, telem.NewSeries(stampsAt(span(6, 10)...)))
			write(data, 1, telem.NewSeriesV[float32](1, 2, 3, 4, 5, 6, 7, 8, 9, 10))

			readAll := func(keys ...channel.Key) int64 {
				GinkgoHelper()
				iter := MustSucceed(iteratorSvc.Open(ctx, iterator.Config{
					Keys:   keys,
					Bounds: telem.TimeRangeMax,
				}))
				counts := make(map[channel.Key]int64)
				Expect(iter.SeekFirst()).To(BeTrue())
				for iter.Next(iterator.AutoSpan) {
					for _, key := range keys {
						for _, s := range iter.Value().Get(key).Series {
							counts[key] += s.Len()
						}
					}
				}
				Expect(iter.Close()).To(Succeed())
				return counts[data.Key()]
			}
			alone := readAll(data.Key())
			both := readAll(data.Key(), index.Key())
			Expect(alone).To(BeEquivalentTo(10))
			Expect(both).To(BeEquivalentTo(10))
		})
	},
)
