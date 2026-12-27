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
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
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
	})

	newCluster := func() cluster.Cluster {
		var c cluster.Cluster
		c.SetDefaults()
		c.Rack = env.Rack.EmbeddedKey
		c.Name = "Plant Cluster"
		c.Brokers = []net.Address{{Host: "kafka.example.com"}}
		return c
	}

	svctestutil.ItPublishesEntries(
		"cluster",
		func() svctestutil.Entries[cluster.Cluster, cluster.Action, cluster.Writer] {
			return svctestutil.Entries[cluster.Cluster, cluster.Action, cluster.Writer]{
				Signals:   env,
				Channel:   "sy_kafka_cluster",
				NewWriter: svc.NewWriter,
				New:       newCluster,
				SetName: func(name string) cluster.Action {
					return cluster.NewSetAction(
						cluster.SetPayload{Path: []string{"name"}, Value: name},
					)
				},
			}
		},
	)

	It("Should publish a create when a channel that a cluster holds is deleted", func(
		ctx SpecContext,
	) {
		svctestutil.ExpectCreateOnChannelDelete(
			ctx,
			env,
			"sy_kafka_cluster_action_set",
			func(ch channel.Key) *cluster.Cluster {
				c := newCluster()
				c.Key = uuid.New()
				c.Reads = []cluster.Read{{Topic: "plant/temp", Channel: ch}}
				return &c
			},
		)
	})
})
