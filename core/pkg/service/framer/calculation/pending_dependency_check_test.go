// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package calculation_test

import (
	"fmt"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	calcsvc "github.com/synnaxlabs/synnax/pkg/service/calculation"
	calcgraph "github.com/synnaxlabs/synnax/pkg/service/calculation/graph"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/framer/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/framer/writer"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	confluencetestutil "github.com/synnaxlabs/x/confluence/testutil"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Requests that wait on a dependency", Ordered, func() {
	var (
		dist       testutil.Node
		channelSvc *channel.Service
		calcSvc    *calcsvc.Service
		c          *calculation.Service
	)

	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		dist = testutil.NewNode(ctx)
		MustOpen(label.OpenService(ctx, label.ServiceConfig{DB: dist.DB}))
		statusSvc := MustOpen(status.OpenService(ctx, status.ServiceConfig{
			DB: dist.DB,
		}))
		groups := MustOpen(group.OpenService(ctx, group.ServiceConfig{
			DB:        dist.DB,
			NameRules: NameRules(),
		}))
		channelSvc = MustOpen(channel.OpenService(ctx, channel.ServiceConfig{
			Channel: dist.Channel,
			TS:      dist.Storage.TS,
			Framer:  dist.Framer,
			DB:      dist.DB,
			HostKey: dist.Identity.HostKey,
			Status:  statusSvc,
			Group:   groups,
		}))
		calcSvc = MustOpen(calcsvc.OpenService(ctx, calcsvc.ServiceConfig{
			DB:      dist.DB,
			Channel: channelSvc,
			Framer:  dist.Framer,
			Status:  statusSvc,
		}))
		writerSvc := MustSucceed(writer.NewService(writer.ServiceConfig{
			DB:      dist.DB,
			Framer:  dist.Framer,
			Channel: channelSvc,
		}))
		channelGraph := MustOpen(calcgraph.Open(ctx, calcgraph.Config{
			DB:          dist.DB,
			Calculation: calcSvc,
			Channel:     channelSvc,
			Status:      statusSvc,
			Group:       groups,
		}))
		c = MustOpen(calculation.OpenService(ctx, calculation.ServiceConfig{
			DB:           dist.DB,
			Framer:       dist.Framer,
			Writer:       writerSvc,
			Channel:      channelSvc,
			Calculation:  calcSvc,
			ChannelGraph: channelGraph,
		}))
		StartRun(c.Run)
	})

	It(
		"Should start a waiting request on a channel when one commit creates its "+
			"calculation and calculations that read it",
		func(ctx SpecContext) {
			virtual := func() channel.Channel {
				return channel.Channel{
					Name:     UniqueChannelName(),
					DataType: telem.Int64T,
					Virtual:  true,
				}
			}
			// The graph orders a batch by map iteration, so the defect needs a reader
			// of x before x in the batch. With 31 readers, x comes first in 1 of 32
			// runs.
			const readerCount = 31
			base, x := virtual(), virtual()
			readers := make([]channel.Channel, readerCount)
			for i := range readers {
				readers[i] = virtual()
			}
			Expect(dist.DB.WithTx(ctx, func(tx gorp.Tx) error {
				w := channelSvc.NewWriter(tx)
				if err := w.Create(ctx, &base); err != nil {
					return err
				}
				if err := w.Create(ctx, &x); err != nil {
					return err
				}
				for i := range readers {
					if err := w.Create(ctx, &readers[i]); err != nil {
						return err
					}
				}
				return nil
			})).To(Succeed())
			// Requests on x and its readers wait, since no calculation writes them.
			readerRequests := c.OpenRequestManager()
			Expect(readerRequests.Set(ctx, channel.KeysFromChannels(readers))).
				To(Succeed())
			rm := c.OpenRequestManager()
			Expect(rm.Set(ctx, channel.Keys{x.Key()})).To(Succeed())
			DeferCleanup(func() { Expect(rm.Close()).To(Succeed()) })
			sCtx, cancel := signal.Isolated()
			DeferCleanup(cancel)
			w := MustSucceed(dist.Framer.OpenWriter(ctx, framer.WriterConfig{
				ControlSubject: testSubject,
				Start:          1 * telem.SecondTS,
				Keys:           channel.Keys{base.Key()},
			}))
			DeferCleanup(func() { Expect(w.Close()).To(Succeed()) })
			streamer := MustSucceed(dist.Framer.NewStreamer(framer.StreamerConfig{
				Keys:        channel.Keys{x.Key()},
				SendOpenAck: new(true),
			}))
			_, sOutlet := confluencetestutil.Attach(streamer, 1)
			streamer.Flow(sCtx)
			Eventually(sOutlet.Outlet()).Should(Receive())
			Expect(dist.DB.WithTx(ctx, func(tx gorp.Tx) error {
				cw := calcSvc.NewWriter(tx)
				if err := cw.Create(ctx, &calcsvc.Calculation{
					Output:     x.Key(),
					Expression: fmt.Sprintf("return %s * 2", base.Name),
				}); err != nil {
					return err
				}
				for i, r := range readers {
					if err := cw.Create(ctx, &calcsvc.Calculation{
						Output:     r.Key(),
						Expression: fmt.Sprintf("return %s + %d", x.Name, i),
					}); err != nil {
						return err
					}
				}
				return nil
			})).To(Succeed())
			streams := func(in, out int64) {
				GinkgoHelper()
				Eventually(func(g Gomega) {
					g.Expect(
						w.Write(frame.NewUnary(base.Key(), telem.NewSeriesV(in))),
					).To(BeTrue())
					var res framer.StreamerResponse
					g.Eventually(sOutlet.Outlet(), 200*time.Millisecond).
						Should(Receive(&res))
					g.Expect(res.Frame.Get(x.Key()).Series[0]).
						To(MatchSeriesDataV(out))
				}, 5*time.Second, 10*time.Millisecond).Should(Succeed())
			}
			streams(3, 6)
			// With the readers' requests closed, only the request on x keeps it
			// calculated.
			Expect(readerRequests.Close()).To(Succeed())
			streams(5, 10)
		},
	)
})
