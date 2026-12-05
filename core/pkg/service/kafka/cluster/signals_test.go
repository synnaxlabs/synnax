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
	"encoding/json/v2"
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/kafka/cluster"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	secrettestutil "github.com/synnaxlabs/synnax/pkg/service/secret/testutil"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	"github.com/synnaxlabs/x/net"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Signals", Ordered, func() {
	var (
		env *svctestutil.Signals
		svc *cluster.Service
	)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		env = svctestutil.OpenSignals(ctx)
		secrets := secrettestutil.OpenService(
			ctx,
			env.Node.DB,
			secret.ServiceConfig{EncryptionKey: secretsKey},
		)
		svc = MustOpen(cluster.OpenService(ctx, cluster.ServiceConfig{
			DB:     env.Node.DB,
			Status: env.Status,
			Secret: secrets,
			Certificate: MustOpen(
				certificate.OpenService(ctx, certificate.ServiceConfig{
					DB:      env.Node.DB,
					Secret:  secrets,
					Status:  env.Status,
					Rack:    env.Rack.EmbeddedKey,
					HostKey: 1,
				}),
			),
			Rack:    env.Rack,
			Signals: env.Provider,
		}))
		env.Run()
	})

	It("Should publish cluster sets and deletes", func(ctx SpecContext) {
		sets := env.OpenStreamer(ctx, "sy_kafka_cluster_set")
		deletes := env.OpenStreamer(ctx, "sy_kafka_cluster_delete")
		s := cluster.Cluster{
			Key:       uuid.New(),
			Rack:      env.Rack.EmbeddedKey,
			Name:      "Boiler Cluster",
			Transport: cluster.Transport{Variant: cluster.PlaintextTransport{}},
			Brokers:   []net.Address{{Host: "boiler.example.com"}},
			Auth:      cluster.Auth{Variant: cluster.NoneAuth{}},
		}
		Expect(env.Node.DB.WithTx(ctx, func(tx gorp.Tx) error {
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
		Expect(env.Node.DB.WithTx(ctx, func(tx gorp.Tx) error {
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
		acts := env.OpenStreamer(ctx, "sy_kafka_cluster_action_set")
		Expect(env.Node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return env.Rack.NewWriter(tx).Apply(
				ctx,
				env.Rack.EmbeddedKey,
				rack.NewSetAction(rack.SetPayload{
					Path:  []string{"integrations"},
					Value: []string{cluster.Integration},
				}),
			)
		})).To(Succeed())
		var c cluster.Cluster
		c.SetDefaults()
		c.Rack = env.Rack.EmbeddedKey
		c.Name = "Plant Cluster"
		c.Brokers = []net.Address{{Host: "kafka.example.com"}}
		Expect(env.Node.DB.WithTx(ctx, func(tx gorp.Tx) error {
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
		Expect(env.Node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).WithDispatchKey("dk").Apply(ctx, c.Key, rename)
		})).To(Succeed())
		dispatched := next()
		Expect(dispatched.Key).To(Equal(c.Key))
		Expect(dispatched.DispatchKey).To(Equal("dk"))
		Expect(dispatched.Actions).To(HaveLen(1))
		Expect(dispatched.Actions[0].Set.Path).To(Equal([]string{"name"}))
	})
})
