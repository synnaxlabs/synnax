// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package framer_test

import (
	"fmt"
	"slices"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	calctestutil "github.com/synnaxlabs/synnax/pkg/service/calculation/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/x/confluence"
	confluencetestutil "github.com/synnaxlabs/x/confluence/testutil"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Cost of a group change", func() {
	DescribeTable("open and close one more calculation", func(ctx SpecContext, open int) {
		var (
			n       = testutil.NewNode(ctx)
			cfg     = newFramerConfig(ctx, n)
			svc     = MustOpen(framer.OpenService(ctx, cfg))
			creator = calctestutil.Creator{
				DB: n.DB, Channel: cfg.Channel, Calculation: cfg.Calculation,
			}
			create = func(ch channel.Channel) channel.Channel {
				GinkgoHelper()
				Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
					return cfg.Channel.NewWriter(tx).Create(ctx, &ch)
				})).To(Succeed())
				return ch
			}
		)
		StartRun(svc.Run)
		index := create(channel.Channel{
			Name: "cost_time", DataType: telem.TimestampT, IsIndex: true,
		})
		create(channel.Channel{
			Name: "cost_input", DataType: telem.Float32T, LocalIndex: index.LocalKey,
		})
		keys := make(channel.Keys, open+1)
		for i := range keys {
			keys[i] = MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Name:       fmt.Sprintf("cost_%d", i),
				Expression: fmt.Sprintf("return cost_input * %d", i+2),
			})).Key()
		}
		stream := func(keys ...channel.Key) func() {
			GinkgoHelper()
			s := MustSucceed(svc.NewStreamer(ctx, framer.StreamerConfig{
				Keys: keys, SendOpenAck: true,
			}))
			sCtx, cancel := signal.Isolated()
			inlet, outlet := confluencetestutil.Attach(s)
			s.Flow(sCtx, confluence.CloseOutputInletsOnExit())
			Eventually(outlet.Outlet(), "60s").Should(Receive())
			return func() {
				GinkgoHelper()
				inlet.Close()
				confluence.Drain(outlet)
				Expect(sCtx.Wait()).To(Succeed())
				cancel()
			}
		}
		closeAll := stream(keys[:open]...)
		times := make([]time.Duration, 15)
		for i := range times {
			start := time.Now()
			closeOne := stream(keys[open])
			times[i] = time.Since(start)
			closeOne()
			// The release of the calculation changes the group again.
			time.Sleep(500 * time.Millisecond)
		}
		closeAll()
		slices.Sort(times)
		fmt.Printf("\nCOST open=%d min=%s median=%s max=%s\n",
			open, times[0], times[len(times)/2], times[len(times)-1])
	},
		Entry("with 10 open", 10),
		Entry("with 200 open", 200),
		Entry("with 1000 open", 1000),
	)
})
