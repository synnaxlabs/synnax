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
	"context"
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
	"github.com/synnaxlabs/synnax/pkg/service/framer/iterator"
	framertestutil "github.com/synnaxlabs/synnax/pkg/service/framer/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/framer/writer"
	confluencetestutil "github.com/synnaxlabs/x/confluence/testutil"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

// Each spec makes a channel read a calculation that read it before. The service can
// hold the old reads of that calculation, and with them a cycle that no stored
// calculation has.
var _ = Describe("Check: a channel that reads its old reader", Ordered, func() {
	var (
		dist       testutil.Node
		channelSvc *channel.Service
		calcSvc    *calcsvc.Service
		graph      *calcgraph.Graph
		svc        *calculation.Service
	)

	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		dist = testutil.NewNode(ctx)
		svcs := framertestutil.OpenServices(ctx, dist)
		channelSvc, calcSvc, graph = svcs.Channel, svcs.Calculation, svcs.ChannelGraph
		writerSvc := MustSucceed(writer.NewService(writer.ServiceConfig{
			DB:      dist.DB,
			Framer:  dist.Framer,
			Channel: channelSvc,
		}))
		iteratorSvc := MustSucceed(iterator.NewService(iterator.ServiceConfig{
			DB:          dist.DB,
			Framer:      dist.Framer,
			Channel:     channelSvc,
			Calculation: calcSvc,
		}))
		svc = MustOpen(calculation.OpenService(ctx, calculation.ServiceConfig{
			DB:           dist.DB,
			Framer:       dist.Framer,
			Writer:       writerSvc,
			Iterator:     iteratorSvc,
			Channel:      channelSvc,
			Calculation:  calcSvc,
			ChannelGraph: graph,
		}))
		StartRun(svc.Run)
	})

	create := func(ctx context.Context) channel.Channel {
		GinkgoHelper()
		ch := channel.Channel{
			Name:     UniqueChannelName(),
			DataType: telem.Int64T,
			Virtual:  true,
		}
		Expect(dist.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return channelSvc.NewWriter(tx).Create(ctx, &ch)
		})).To(Succeed())
		return ch
	}
	// calculate makes expression write ch.
	calculate := func(
		ctx context.Context,
		tx gorp.Tx,
		ch channel.Channel,
		expression string,
		args ...any,
	) error {
		expression = fmt.Sprintf(expression, args...)
		stored, err := calcSvc.Outputs(ctx, tx, ch.Key())
		if err != nil {
			return err
		}
		w := calcSvc.NewWriter(tx)
		if c, ok := stored[ch.Key()]; ok {
			_, err = w.Apply(ctx, c.Key, calcsvc.NewSetExpressionAction(
				calcsvc.SetExpressionPayload{Expression: expression},
			))
			return err
		}
		return w.Create(
			ctx,
			&calcsvc.Calculation{Output: ch.Key(), Expression: expression},
		)
	}
	save := func(ctx context.Context, ch channel.Channel, expr string, args ...any) {
		GinkgoHelper()
		Expect(dist.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return calculate(ctx, tx, ch, expr, args...)
		})).To(Succeed())
	}
	// settle returns once the service has handled each change before the call. The
	// first change can share its batch with them, and the second one cannot.
	settle := func(ctx context.Context) {
		GinkgoHelper()
		for range 2 {
			var (
				ch = channel.Channel{
					Name:     UniqueChannelName(),
					DataType: telem.Int64T,
				}
				seen = make(chan struct{})
			)
			ch.Virtual = true
			disconnect := graph.Observe().OnChange(func(
				_ context.Context,
				changes calcgraph.Changes,
			) {
				for c := range changes {
					if c.Value.Name == ch.Name {
						close(seen)
					}
				}
			})
			Expect(dist.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).Create(ctx, &ch)
			})).To(Succeed())
			Eventually(seen).Should(BeClosed())
			disconnect()
		}
	}
	request := func(ctx context.Context, ch channel.Channel) {
		GinkgoHelper()
		rm := svc.OpenRequestManager()
		Expect(rm.Set(ctx, channel.Keys{ch.Key()})).To(Succeed())
		DeferCleanup(func() { Expect(rm.Close()).To(Succeed()) })
	}
	// expectOutput waits until a write of 1 to in gives want on out.
	expectOutput := func(ctx context.Context, in, out channel.Channel, want int64) {
		GinkgoHelper()
		w := MustSucceed(dist.Framer.OpenWriter(ctx, framer.WriterConfig{
			Start:          telem.Now(),
			Keys:           channel.Keys{in.Key()},
			ControlSubject: testSubject,
		}))
		// A writer that stays open keeps control of in from the next call.
		defer func() { Expect(w.Close()).To(Succeed()) }()
		s := MustSucceed(dist.Framer.NewStreamer(framer.StreamerConfig{
			Keys:        channel.Keys{out.Key()},
			SendOpenAck: new(true),
		}))
		sCtx, cancel := signal.Isolated()
		DeferCleanup(cancel)
		_, outlet := confluencetestutil.Attach(s, 1)
		s.Flow(sCtx)
		Eventually(outlet.Outlet()).Should(Receive())
		Eventually(func(g Gomega) {
			g.Expect(w.Write(frame.NewUnary(in.Key(), telem.NewSeriesV[int64](1)))).
				To(BeTrue())
			var res framer.StreamerResponse
			g.Eventually(outlet.Outlet(), 200*time.Millisecond).Should(Receive(&res))
			g.Expect(res.Frame.Get(out.Key()).Series[0]).To(MatchSeriesDataV(want))
		}, 5*time.Second, 10*time.Millisecond).Should(Succeed())
	}

	DescribeTable("Should calculate after another calculation stops to compile",
		func(ctx SpecContext, stop func(context.Context, channel.Channel)) {
			r, other, source := create(ctx), create(ctx), create(ctx)
			a, beside, top := create(ctx), create(ctx), create(ctx)
			save(ctx, beside, "return %s + %s", r.Name, other.Name)
			save(ctx, a, "return %s * 2", r.Name)
			request(ctx, beside)
			request(ctx, a)
			settle(ctx)
			stop(ctx, other)
			settle(ctx)
			save(ctx, a, "return %s * 2", source.Name)
			settle(ctx)
			save(ctx, r, "return %s * 2", a.Name)
			settle(ctx)
			save(ctx, top, "return %s + 1", r.Name)
			request(ctx, top)
			expectOutput(ctx, source, top, 5)
		},
		Entry("since its input was deleted", func(
			ctx context.Context,
			other channel.Channel,
		) {
			Expect(dist.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).Delete(ctx, other.Key(), false)
			})).To(Succeed())
		}),
		Entry("since its input became text", func(
			ctx context.Context,
			other channel.Channel,
		) {
			save(ctx, other, `return "text"`)
		}),
	)

	It(
		"Should calculate after one commit turns the reads round",
		func(ctx SpecContext) {
			// The service handles the changes of a commit in random order.
			for range 12 {
				r, source, a, top := create(ctx), create(ctx), create(ctx), create(ctx)
				save(ctx, a, "return %s * 2", r.Name)
				save(ctx, top, "return %s + 1", r.Name)
				request(ctx, a)
				request(ctx, top)
				settle(ctx)
				Expect(dist.DB.WithTx(ctx, func(tx gorp.Tx) error {
					if err := calculate(
						ctx, tx, a, "return %s * 2", source.Name,
					); err != nil {
						return err
					}
					if err := calculate(
						ctx,
						tx,
						r,
						"return %s * 2",
						a.Name,
					); err != nil {
						return err
					}
					return calculate(ctx, tx, top, "return %s + 2", r.Name)
				})).To(Succeed())
				settle(ctx)
				expectOutput(ctx, source, top, 6)
			}
		},
	)

	It("Should take an edit that a reader refused once the reader compiles again",
		func(ctx SpecContext) {
			source, low, high := create(ctx), create(ctx), create(ctx)
			save(ctx, low, "return %s * 2", source.Name)
			save(ctx, high, "return %s", low.Name)
			request(ctx, high)
			settle(ctx)
			expectOutput(ctx, source, high, 2)
			// high writes int64 and cannot return the float64 that low now writes.
			save(ctx, low, "return f64(%s) * 3.0", source.Name)
			settle(ctx)
			save(ctx, high, "return i64(%s) + 1", low.Name)
			settle(ctx)
			expectOutput(ctx, source, high, 4)
		},
	)
})
