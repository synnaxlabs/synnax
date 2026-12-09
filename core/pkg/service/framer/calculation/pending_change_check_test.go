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
	"github.com/synnaxlabs/x/confluence"
	confluencetestutil "github.com/synnaxlabs/x/confluence/testutil"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Requests on a dependency across one commit", Ordered, func() {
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

	virtual := func() channel.Channel {
		return channel.Channel{
			Name:     UniqueChannelName(),
			DataType: telem.Int64T,
			Virtual:  true,
		}
	}
	createAll := func(ctx SpecContext, chs ...*channel.Channel) {
		GinkgoHelper()
		Expect(dist.DB.WithTx(ctx, func(tx gorp.Tx) error {
			w := channelSvc.NewWriter(tx)
			for _, ch := range chs {
				if err := w.Create(ctx, ch); err != nil {
					return err
				}
			}
			return nil
		})).To(Succeed())
	}
	type stream struct {
		w   *framer.Writer
		out confluence.Outlet[framer.StreamerResponse]
	}
	open := func(ctx SpecContext, base channel.Channel, keys ...channel.Key) stream {
		GinkgoHelper()
		sCtx, cancel := signal.Isolated()
		DeferCleanup(cancel)
		w := MustSucceed(dist.Framer.OpenWriter(ctx, framer.WriterConfig{
			ControlSubject: testSubject,
			Start:          1 * telem.SecondTS,
			Keys:           channel.Keys{base.Key()},
		}))
		DeferCleanup(func() { Expect(w.Close()).To(Succeed()) })
		streamer := MustSucceed(dist.Framer.NewStreamer(framer.StreamerConfig{
			Keys:        keys,
			SendOpenAck: new(true),
		}))
		_, out := confluencetestutil.Attach(streamer, 1)
		streamer.Flow(sCtx)
		Eventually(out.Outlet()).Should(Receive())
		return stream{w: w, out: out}
	}
	streams := func(s stream, base channel.Channel, key channel.Key, in, want int64) {
		GinkgoHelper()
		Eventually(func(g Gomega) {
			g.Expect(s.w.Write(frame.NewUnary(base.Key(), telem.NewSeriesV(in)))).
				To(BeTrue())
			var res framer.StreamerResponse
			g.Eventually(s.out.Outlet(), 200*time.Millisecond).Should(Receive(&res))
			series := res.Frame.Get(key).Series
			g.Expect(series).ToNot(BeEmpty())
			g.Expect(series[0]).To(MatchSeriesDataV(want))
		}, 5*time.Second, 10*time.Millisecond).Should(Succeed())
	}

	It("Should start waiting requests when one commit renames x and creates x and its "+
		"readers", func(ctx SpecContext) {
		// With 31 readers, a reader of x comes before x in the batch in 31 of 32 runs.
		const readerCount = 31
		base, x := virtual(), virtual()
		readers := make([]channel.Channel, readerCount)
		all := make([]*channel.Channel, 0, 2+len(readers))
		all = append(all, &base, &x)
		for i := range readers {
			readers[i] = virtual()
			all = append(all, &readers[i])
		}
		createAll(ctx, all...)
		readerRequests := c.OpenRequestManager()
		Expect(readerRequests.Set(ctx, channel.KeysFromChannels(readers))).To(Succeed())
		rm := c.OpenRequestManager()
		Expect(rm.Set(ctx, channel.Keys{x.Key()})).To(Succeed())
		DeferCleanup(func() { Expect(rm.Close()).To(Succeed()) })
		s := open(ctx, base, x.Key())
		renamed := UniqueChannelName()
		Expect(dist.DB.WithTx(ctx, func(tx gorp.Tx) error {
			if err := channelSvc.NewWriter(tx).
				Rename(ctx, x.Key(), renamed, false); err != nil {
				return err
			}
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
					Expression: fmt.Sprintf("return %s + %d", renamed, i),
				}); err != nil {
					return err
				}
			}
			return nil
		})).To(Succeed())
		streams(s, base, x.Key(), 3, 6)
		Expect(readerRequests.Close()).To(Succeed())
		streams(s, base, x.Key(), 5, 10)
	})

	It("Should calculate new definitions when one commit deletes and creates x and "+
		"its reader", func(ctx SpecContext) {
		base, x, y := virtual(), virtual(), virtual()
		createAll(ctx, &base, &x, &y)
		xCalc := &calcsvc.Calculation{
			Output:     x.Key(),
			Expression: fmt.Sprintf("return %s * 2", base.Name),
		}
		yCalc := &calcsvc.Calculation{
			Output:     y.Key(),
			Expression: fmt.Sprintf("return %s + 1", x.Name),
		}
		Expect(dist.DB.WithTx(ctx, func(tx gorp.Tx) error {
			cw := calcSvc.NewWriter(tx)
			if err := cw.Create(ctx, xCalc); err != nil {
				return err
			}
			return cw.Create(ctx, yCalc)
		})).To(Succeed())
		readers := c.OpenRequestManager()
		Expect(readers.Set(ctx, channel.Keys{y.Key()})).To(Succeed())
		rm := c.OpenRequestManager()
		Expect(rm.Set(ctx, channel.Keys{x.Key()})).To(Succeed())
		DeferCleanup(func() { Expect(rm.Close()).To(Succeed()) })
		sx := open(ctx, base, x.Key())
		streams(sx, base, x.Key(), 3, 6)
		Expect(dist.DB.WithTx(ctx, func(tx gorp.Tx) error {
			cw := calcSvc.NewWriter(tx)
			if err := cw.Delete(ctx, xCalc.Key, yCalc.Key); err != nil {
				return err
			}
			if err := cw.Create(ctx, &calcsvc.Calculation{
				Output:     x.Key(),
				Expression: fmt.Sprintf("return %s * 3", base.Name),
			}); err != nil {
				return err
			}
			return cw.Create(ctx, &calcsvc.Calculation{
				Output:     y.Key(),
				Expression: fmt.Sprintf("return %s + 7", x.Name),
			})
		})).To(Succeed())
		streams(sx, base, x.Key(), 3, 9)
		Expect(readers.Close()).To(Succeed())
		streams(sx, base, x.Key(), 5, 15)
	})

	It("Should keep a reader of x calculating after the started request on x "+
		"closes", func(ctx SpecContext) {
		const readerCount = 31
		base, x := virtual(), virtual()
		readers := make([]channel.Channel, readerCount)
		all := make([]*channel.Channel, 0, 2+len(readers))
		all = append(all, &base, &x)
		for i := range readers {
			readers[i] = virtual()
			all = append(all, &readers[i])
		}
		createAll(ctx, all...)
		readerRequests := c.OpenRequestManager()
		Expect(readerRequests.Set(ctx, channel.KeysFromChannels(readers))).To(Succeed())
		DeferCleanup(func() { Expect(readerRequests.Close()).To(Succeed()) })
		rm := c.OpenRequestManager()
		Expect(rm.Set(ctx, channel.Keys{x.Key()})).To(Succeed())
		s := open(ctx, base, readers[0].Key())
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
					Expression: fmt.Sprintf("return %s + %d", x.Name, 100*i),
				}); err != nil {
					return err
				}
			}
			return nil
		})).To(Succeed())
		streams(s, base, readers[0].Key(), 3, 6)
		Expect(rm.Close()).To(Succeed())
		streams(s, base, readers[0].Key(), 5, 10)
	})
	It("Should start a rejected request on x once a commit fixes the calculation of "+
		"x", func(ctx SpecContext) {
		base, x := virtual(), virtual()
		createAll(ctx, &base, &x)
		xCalc := &calcsvc.Calculation{
			Output:     x.Key(),
			Expression: fmt.Sprintf("return %s * 2", base.Name),
		}
		Expect(dist.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return calcSvc.NewWriter(tx).Create(ctx, xCalc)
		})).To(Succeed())
		// The stored text of x names base, so a compile after the rename fails.
		renamed := UniqueChannelName()
		Expect(dist.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return channelSvc.NewWriter(tx).Rename(ctx, base.Key(), renamed, false)
		})).To(Succeed())
		rm := c.OpenRequestManager()
		Expect(rm.Set(ctx, channel.Keys{x.Key()})).To(Succeed())
		DeferCleanup(func() { Expect(rm.Close()).To(Succeed()) })
		s := open(ctx, base, x.Key())
		Expect(dist.DB.WithTx(ctx, func(tx gorp.Tx) error {
			cw := calcSvc.NewWriter(tx)
			if err := cw.Delete(ctx, xCalc.Key); err != nil {
				return err
			}
			return cw.Create(ctx, &calcsvc.Calculation{
				Output:     x.Key(),
				Expression: fmt.Sprintf("return %s * 3", renamed),
			})
		})).To(Succeed())
		streams(s, base, x.Key(), 3, 9)
	})
})
