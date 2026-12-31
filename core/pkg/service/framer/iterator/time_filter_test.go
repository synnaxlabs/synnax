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
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/framer/iterator"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Time filter", func() {
	It(
		"Should read no time beside an untimed channel that no timed channel needs",
		func(
			ctx SpecContext,
		) {
			node := testutil.NewNode(ctx)
			iteratorSvc, channelSvc, _ := openServices(ctx, node)
			timed := &channel.Channel{
				Handle:     "filter_timed",
				DataType: telem.Float32T,
			}
			untimed := &channel.Channel{
				Handle:     "filter_untimed",
				DataType: telem.Float32T,
			}
			for _, ch := range []*channel.Channel{timed, untimed} {
				channeltestutil.Create(ctx, node.DB, channelSvc, ch)
			}
			// The timed channel holds samples at 1 to 3 seconds, and the untimed one at
			// 10 to 12 seconds. The last one is in both sessions, so they share a
			// clock.
			beside := &channel.Channel{
				Handle:     "filter_beside",
				DataType: telem.Float32T,
			}
			channeltestutil.Create(ctx, node.DB, channelSvc, beside)
			write := func(data channel.Key, first telem.TimeStamp) channel.Key {
				GinkgoHelper()
				samples := telem.NewSeriesV[float32](1, 2, 3)
				return writeSamples(
					ctx,
					node,
					channel.Keys{beside.Key(), data},
					telem.NewSeriesSecondsTSV(first, first+1, first+2),
					samples,
					samples,
				)
			}
			clock := write(timed.Key(), 1)
			Expect(write(untimed.Key(), 10)).To(Equal(clock))
			iter := MustSucceed(iteratorSvc.Open(ctx, iterator.Config{
				Keys:        channel.Keys{timed.Key(), untimed.Key()},
				UntimedKeys: channel.Keys{untimed.Key()},
				Bounds: telem.TimeRange{
					Start: 10 * telem.SecondTS,
					End:   telem.TimeStampMax,
				},
			}))
			Expect(iter.SeekFirst()).To(BeTrue())
			Expect(iter.Next(iterator.AutoSpan)).To(BeTrue())
			Expect(iter.Value().KeysSlice()).To(Equal([]channel.Key{untimed.Key()}))
			Expect(iter.Close()).To(Succeed())
		},
	)
})
