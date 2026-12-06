// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package cluster_test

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
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	calcgraph "github.com/synnaxlabs/synnax/pkg/service/calculation/graph"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/kafka/cluster"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	secrettestutil "github.com/synnaxlabs/synnax/pkg/service/secret/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/signals"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/confluence"
	confluencetestutil "github.com/synnaxlabs/x/confluence/testutil"
	"github.com/synnaxlabs/x/net"
	"github.com/synnaxlabs/x/signal"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Signals", Ordered, func() {
	var (
		node       testutil.Node
		channelSvc *channel.Service
		framerSvc  *framer.Service
		rackSvc    *rack.Service
		svc        *cluster.Service
	)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		node = testutil.NewNode(ctx)
		groups := MustOpen(group.OpenService(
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
			Group:   groups,
		}))
		calcSvc := MustOpen(calculation.OpenService(ctx, calculation.ServiceConfig{
			DB:      node.DB,
			Channel: channelSvc,
		}))
		graph := MustOpen(calcgraph.Open(ctx, calcgraph.Config{
			DB:          node.DB,
			Calculation: calcSvc,
			Channel:     channelSvc,
			Status:      stat,
			Group:       groups,
		}))
		framerSvc = MustOpen(framer.OpenService(ctx, framer.ServiceConfig{
			DB:           node.DB,
			Framer:       node.Framer,
			Channel:      channelSvc,
			Calculation:  calcSvc,
			ChannelGraph: graph,
		}))
		sigs := MustSucceed(signals.New(signals.Config{
			DB:      node.DB,
			Channel: channelSvc,
			Framer:  node.Framer,
		}))
		secrets := secrettestutil.OpenService(
			ctx,
			node.DB,
			secret.ServiceConfig{EncryptionKey: secretsKey},
		)
		svc = MustOpen(cluster.OpenService(ctx, cluster.ServiceConfig{
			DB:     node.DB,
			Status: stat,
			Secret: secrets,
			Certificate: MustOpen(
				certificate.OpenService(ctx, certificate.ServiceConfig{
					DB:      node.DB,
					Secret:  secrets,
					Status:  stat,
					Rack:    rackSvc.EmbeddedKey,
					HostKey: 1,
				}),
			),
			Rack:    rackSvc,
			Signals: sigs,
		}))
		StartRun(sigs.Run)
		Eventually(sigs.Ready()).Should(BeClosed())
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

	It("Should publish cluster sets and deletes", func(ctx SpecContext) {
		sets := openStreamer(ctx, "sy_kafka_cluster_set")
		deletes := openStreamer(ctx, "sy_kafka_cluster_delete")
		s := cluster.Cluster{
			Key:       uuid.New(),
			Rack:      rackSvc.EmbeddedKey,
			Name:      "Boiler Cluster",
			Transport: cluster.Transport{Variant: cluster.PlaintextTransport{}},
			Brokers:   []net.Address{{Host: "boiler.example.com"}},
			Auth:      cluster.Auth{Variant: cluster.NoneAuth{}},
		}
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return gorp.NewCreate[cluster.Key, cluster.Cluster]().Entry(&s).
				Exec(ctx, tx)
		})).To(Succeed())
		var res framer.StreamerResponse
		Eventually(sets.Outlet(), 5*time.Second).Should(Receive(&res))
		var written struct {
			Key uuid.UUID `json:"key"`
		}
		for sample := range res.Frame.SeriesAt(0).Samples() {
			Expect(json.Unmarshal(sample, &written)).To(Succeed())
		}
		Expect(written.Key).To(Equal(s.Key))
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return gorp.NewDelete[cluster.Key, cluster.Cluster]().
				Where(gorp.MatchKeys[cluster.Key, cluster.Cluster](s.Key)).
				Exec(ctx, tx)
		})).To(Succeed())
		Eventually(deletes.Outlet(), 5*time.Second).Should(Receive(&res))
		var removed []uuid.UUID
		for sample := range res.Frame.SeriesAt(0).Samples() {
			removed = append(removed, uuid.UUID(sample))
		}
		Expect(removed).To(ContainElement(s.Key))
	})

	It("Should broadcast the create action and each dispatch", func(ctx SpecContext) {
		acts := openStreamer(ctx, "sy_kafka_cluster_action_set")
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return rackSvc.NewWriter(tx).Apply(
				ctx,
				rackSvc.EmbeddedKey,
				rack.NewSetAction(rack.SetPayload{
					Path:  []string{"integrations"},
					Value: []string{cluster.Integration},
				}),
			)
		})).To(Succeed())
		var c cluster.Cluster
		c.SetDefaults()
		c.Rack = rackSvc.EmbeddedKey
		c.Name = "Plant Cluster"
		c.Brokers = []net.Address{{Host: "kafka.example.com"}}
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &c)
		})).To(Succeed())
		next := func() actions.Scoped[cluster.Key, cluster.Action] {
			GinkgoHelper()
			var res framer.StreamerResponse
			Eventually(acts.Outlet(), 5*time.Second).Should(Receive(&res))
			var scoped actions.Scoped[cluster.Key, cluster.Action]
			for sample := range res.Frame.SeriesAt(0).Samples() {
				Expect(json.Unmarshal(sample, &scoped)).To(Succeed())
			}
			return scoped
		}
		created := next()
		Expect(created.Key).To(Equal(c.Key))
		Expect(created.Actions).To(HaveLen(1))
		Expect(created.Actions[0].Create.Cluster.Name).To(Equal("Plant Cluster"))
		rename := cluster.NewSetAction(cluster.SetPayload{
			Path:  []string{"name"},
			Value: "Mixer Cluster",
		})
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).WithDispatchKey("dk").Apply(ctx, c.Key, rename)
		})).To(Succeed())
		dispatched := next()
		Expect(dispatched.Key).To(Equal(c.Key))
		Expect(dispatched.DispatchKey).To(Equal("dk"))
		Expect(dispatched.Actions).To(HaveLen(1))
		Expect(dispatched.Actions[0].Set.Path).To(Equal([]string{"name"}))
	})
})
