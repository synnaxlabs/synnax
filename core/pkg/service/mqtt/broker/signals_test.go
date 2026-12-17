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
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	"github.com/synnaxlabs/synnax/pkg/service/mqtt/broker"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	secrettestutil "github.com/synnaxlabs/synnax/pkg/service/secret/testutil"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/tls"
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
	})

	It("Should publish broker sets and deletes", func(ctx SpecContext) {
		sets := env.OpenStreamer(ctx, "sy_mqtt_broker_set")
		deletes := env.OpenStreamer(ctx, "sy_mqtt_broker_delete")
		s := broker.Broker{
			Key:       uuid.New(),
			Rack:      env.Rack.EmbeddedKey,
			Name:      "Boiler PLC",
			Transport: tls.Transport{Variant: tls.PlaintextTransport{}},
			Address:   net.Address{Host: "boiler.example.com"},
			Auth:      broker.Auth{Variant: broker.NoneAuth{}},
			Sparkplug: broker.Sparkplug{
				Mode: broker.SparkplugMode{Variant: broker.PassiveSparkplugMode{}},
			},
		}
		Expect(env.Node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return gorp.NewCreate[broker.Key, *broker.Broker]().Entry(&s).Exec(ctx, tx)
		})).To(Succeed())
		Expect(svctestutil.ReceiveSetKey(sets)).To(Equal(s.Key))
		Expect(env.Node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return gorp.NewDelete[broker.Key, *broker.Broker]().
				Where(gorp.MatchKeys[broker.Key, *broker.Broker](s.Key)).
				Exec(ctx, tx)
		})).To(Succeed())
		Expect(svctestutil.ReceiveDeletedKeys(deletes)).
			To(ContainElement(s.Key))
	})

	It("Should broadcast the create action and each dispatch", func(ctx SpecContext) {
		acts := env.OpenStreamer(ctx, "sy_mqtt_broker_action_set")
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
		var b broker.Broker
		b.SetDefaults()
		b.Rack = env.Rack.EmbeddedKey
		b.Name = "Plant Broker"
		b.Address = net.Address{Host: "mqtt.example.com"}
		Expect(env.Node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &b)
		})).To(Succeed())
		next := func() actions.Scoped[broker.Key, broker.Action] {
			GinkgoHelper()
			return svctestutil.ReceiveJSON[actions.Scoped[broker.Key, broker.Action]](
				acts,
			)
		}
		created := next()
		Expect(created.Key).To(Equal(b.Key))
		Expect(created.Actions).To(HaveLen(1))
		Expect(created.Actions[0].Create.Broker.Name).To(Equal("Plant Broker"))
		rename := broker.NewSetAction(broker.SetPayload{
			Path:  []string{"name"},
			Value: "Mixer Broker",
		})
		Expect(env.Node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).WithDispatchKey("dk").Apply(ctx, b.Key, rename)
		})).To(Succeed())
		dispatched := next()
		Expect(dispatched.Key).To(Equal(b.Key))
		Expect(dispatched.DispatchKey).To(Equal("dk"))
		Expect(dispatched.Actions).To(HaveLen(1))
		Expect(dispatched.Actions[0].Set.Path).To(Equal([]string{"name"}))
	})
})
