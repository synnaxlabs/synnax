// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package broker_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/mqtt/broker"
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
		svc *broker.Service
	)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		env = svctestutil.OpenSignals(ctx)
		secrets := secrettestutil.OpenService(
			ctx,
			env.Node.DB,
			secret.ServiceConfig{EncryptionKey: secretsKey},
		)
		svc = MustOpen(broker.OpenService(ctx, broker.ServiceConfig{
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
					Value: []string{broker.Integration},
				}),
			)
		})).To(Succeed())
	})

	newBroker := func() broker.Broker {
		var b broker.Broker
		b.SetDefaults()
		b.Rack = env.Rack.EmbeddedKey
		b.Name = "Plant Broker"
		b.Address = net.Address{Host: "mqtt.example.com"}
		return b
	}

	svctestutil.ItPublishesEntries(
		"broker",
		func() svctestutil.Entries[broker.Broker, broker.Action, broker.Writer] {
			return svctestutil.Entries[broker.Broker, broker.Action, broker.Writer]{
				Signals:   env,
				Channel:   "sy_mqtt_broker",
				NewWriter: svc.NewWriter,
				New:       newBroker,
				SetName: func(name string) broker.Action {
					return broker.NewSetAction(
						broker.SetPayload{Path: []string{"name"}, Value: name},
					)
				},
			}
		},
	)

	It("Should publish a create when a channel that a broker holds is deleted", func(
		ctx SpecContext,
	) {
		svctestutil.ExpectCreateOnChannelDelete(
			ctx,
			env,
			"sy_mqtt_broker_action_set",
			func(ch channel.Key) *broker.Broker {
				b := newBroker()
				b.Key = uuid.New()
				b.Writes = []broker.Write{{Variant: broker.MessageWrite{Channel: ch}}}
				return &b
			},
		)
	})
})
