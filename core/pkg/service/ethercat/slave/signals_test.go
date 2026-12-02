// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package slave_test

import (
	"context"
	"encoding/json/v2"
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role"
	calcgraph "github.com/synnaxlabs/synnax/pkg/service/calculation/graph"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat/master"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat/slave"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/signals"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/confluence"
	confluencetestutil "github.com/synnaxlabs/x/confluence/testutil"
	"github.com/synnaxlabs/x/signal"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Signals", Ordered, func() {
	var (
		node       testutil.Node
		channelSvc *channel.Service
		framerSvc  *framer.Service
		rackSvc    *rack.Service
		masters    *master.Service
		svc        *slave.Service
	)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		node = testutil.NewNode(ctx)
		MustOpen(group.OpenService(
			ctx,
			group.ServiceConfig{DB: node.DB, NameRules: channeltestutil.NameRules()},
		))
		MustOpen(label.OpenService(ctx, label.ServiceConfig{DB: node.DB}))
		stat := MustOpen(status.OpenService(ctx, status.ServiceConfig{DB: node.DB}))
		roleSvc := MustOpen(role.OpenService(ctx, role.ServiceConfig{DB: node.DB}))
		rackSvc = MustOpen(rack.OpenService(ctx, rack.ServiceConfig{
			DB:      node.DB,
			HostKey: node.Identity.HostKey,
			Status:  stat,
			DriverRole: MustSucceed(
				racktestutil.CreateDriverRole(ctx, node.DB, roleSvc),
			),
		}))
		channelSvc = MustOpen(channel.OpenService(ctx, channel.ServiceConfig{
			Channel: node.Channel,
			TS:      node.Storage.TS,
			Framer:  node.Framer,
			DB:      node.DB,
			HostKey: node.Identity.HostKey,
			Status:  stat,
		}))
		graph := MustOpen(calcgraph.Open(ctx, calcgraph.Config{
			DB:      node.DB,
			Channel: channelSvc,
			Status:  stat,
		}))
		framerSvc = MustOpen(framer.OpenService(ctx, framer.ServiceConfig{
			DB:           node.DB,
			Framer:       node.Framer,
			Channel:      channelSvc,
			ChannelGraph: graph,
		}))
		sigs := MustSucceed(signals.New(signals.Config{
			DB:      node.DB,
			Channel: channelSvc,
			Framer:  node.Framer,
		}))
		masters = MustOpen(master.OpenService(ctx, master.ServiceConfig{
			DB:     node.DB,
			Status: stat,
		}))
		svc = MustOpen(slave.OpenService(ctx, slave.ServiceConfig{
			DB:      node.DB,
			Status:  stat,
			Signals: sigs,
		}))
		StartRun(sigs.Run)
	})

	openStreamer := func(
		ctx context.Context,
		name string,
	) confluence.Outlet[framer.StreamerResponse] {
		GinkgoHelper()
		var ch channel.Channel
		Expect(channelSvc.NewRetrieve().
			Where(channel.MatchNames(name)).
			Entry(&ch).
			Exec(ctx, node.DB)).To(Succeed())
		streamer := MustSucceed(framerSvc.NewStreamer(ctx, framer.StreamerConfig{
			Keys:        channel.Keys{ch.Key()},
			SendOpenAck: true,
		}))
		requests, responses := confluencetestutil.Attach(streamer, 2)
		sCtx, cancel := signal.WithCancel(ctx)
		shutdown := signal.NewHardShutdown(sCtx, cancel)
		streamer.Flow(sCtx, confluence.CloseOutputInletsOnExit())
		DeferCleanup(func() {
			requests.Close()
			confluence.Drain(responses)
			Expect(shutdown.Close()).To(Succeed())
		})
		Eventually(responses.Outlet(), 5*time.Second).Should(Receive())
		return responses
	}

	create := func(ctx context.Context) slave.Slave {
		GinkgoHelper()
		m := master.Master{
			Rack:      rackSvc.EmbeddedKey,
			Name:      "Bus",
			Interface: "e" + uuid.New().String()[:8],
		}
		s := slave.Slave{
			Rack:        rackSvc.EmbeddedKey,
			Name:        "EL3102",
			Serial:      1001,
			VendorID:    2,
			ProductCode: 0x0C1E3052,
		}
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			if err := masters.NewWriter(tx).Create(ctx, &m); err != nil {
				return err
			}
			s.Master = m.Key
			return svc.NewWriter(tx).Create(ctx, &s)
		})).To(Succeed())
		DeferCleanup(func(ctx SpecContext) {
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return masters.NewWriter(tx).Delete(ctx, m.Key)
			})).To(Succeed())
		})
		return s
	}
	type scopedFrame struct {
		Key         uuid.UUID `json:"key"`
		DispatchKey string    `json:"dispatch_key"`
		Actions     []struct {
			Type string `json:"type"`
			Set  struct {
				Path  []string `json:"path"`
				Value any      `json:"value"`
			} `json:"set"`
		} `json:"actions"`
	}
	receive := func(acts confluence.Outlet[framer.StreamerResponse]) scopedFrame {
		GinkgoHelper()
		var res framer.StreamerResponse
		Eventually(acts.Outlet(), 5*time.Second).Should(Receive(&res))
		var scoped scopedFrame
		for sample := range res.Frame.SeriesAt(0).Samples() {
			Expect(json.Unmarshal(sample, &scoped)).To(Succeed())
		}
		return scoped
	}

	It("Should publish create and dispatched actions with their dispatch key", func(
		ctx SpecContext,
	) {
		acts := openStreamer(ctx, "sy_ethercat_slave_action_set")
		s := create(ctx)
		created := receive(acts)
		Expect(created.Key).To(Equal(s.Key))
		Expect(created.Actions).To(HaveLen(1))
		Expect(created.Actions[0].Type).To(Equal("create"))
		apply := func(name string) error {
			return node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).WithDispatchKey("dk-1").Apply(
					ctx,
					s.Key,
					slave.NewSetAction(slave.SetPayload{
						Path:  []string{"name"},
						Value: name,
					}),
				)
			})
		}
		Expect(apply("")).To(MatchError(ContainSubstring("name")))
		Consistently(acts.Outlet(), 500*time.Millisecond).ShouldNot(Receive())
		Expect(apply("Renamed")).To(Succeed())
		applied := receive(acts)
		Expect(applied.Key).To(Equal(s.Key))
		Expect(applied.DispatchKey).To(Equal("dk-1"))
	})

	It("Should publish a group update as set actions", func(ctx SpecContext) {
		// The create publishes asynchronously, so the streamer opens first and reads
		// it before the update.
		acts := openStreamer(ctx, "sy_ethercat_slave_action_set")
		s := create(ctx)
		Expect(receive(acts).Actions[0].Type).To(Equal("create"))
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).ApplyUpdate(ctx, s.Key, slave.Update{
				Variant: slave.ConfigurationUpdate{
					Configuration: slave.Configuration{Name: "Inlet"},
				},
			})
		})).To(Succeed())
		applied := receive(acts)
		Expect(applied.Key).To(Equal(s.Key))
		Expect(applied.Actions).To(HaveLen(9))
		for _, a := range applied.Actions {
			Expect(a.Type).To(Equal("set"))
			if a.Set.Path[0] == "read_bindings" {
				Expect(a.Set.Value).To(Equal([]any{}))
			}
		}
	})
})
