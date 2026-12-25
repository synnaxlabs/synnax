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
	"encoding/json/v2"
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/mqtt/broker"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	secrettestutil "github.com/synnaxlabs/synnax/pkg/service/secret/testutil"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	"github.com/synnaxlabs/x/confluence"
	"github.com/synnaxlabs/x/net"
	"github.com/synnaxlabs/x/telem"
	telemtestutil "github.com/synnaxlabs/x/telem/testutil"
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

	type batch struct {
		Key     uuid.UUID `json:"key"`
		Actions []struct {
			Create struct {
				Broker struct {
					Writes []struct {
						Topic string `json:"topic"`
					} `json:"writes"`
				} `json:"broker"`
			} `json:"create"`
		} `json:"actions"`
	}
	// batchesOf returns the topics of the writes in each batch of the next frame, by
	// broker, in the order of the batches.
	batchesOf := func(
		responses confluence.Outlet[framer.StreamerResponse],
	) map[uuid.UUID][][]string {
		GinkgoHelper()
		var res framer.StreamerResponse
		Eventually(responses.Outlet(), 5*time.Second).Should(Receive(&res))
		found := make(map[uuid.UUID][][]string)
		for sample := range telemtestutil.SeriesAt(res.Frame, 0).Samples() {
			var b batch
			Expect(json.Unmarshal(sample, &b)).To(Succeed())
			Expect(b.Actions).To(HaveLen(1))
			writes := b.Actions[0].Create.Broker.Writes
			topics := make([]string, 0, len(writes))
			for _, w := range writes {
				topics = append(topics, w.Topic)
			}
			found[b.Key] = append(found[b.Key], topics)
		}
		return found
	}
	// create stores two channels, and two brokers that hold the first under the topics
	// a and c, and the second under b. It stores the brokers past their service, which
	// would send them on the action channel.
	create := func(ctx SpecContext) (channel.Keys, []uuid.UUID) {
		GinkgoHelper()
		channels := make([]channel.Channel, 2)
		for i := range channels {
			channels[i] = channel.Channel{
				Name:     channeltestutil.UniqueChannelName(),
				DataType: telem.Float64T,
				Virtual:  true,
			}
		}
		brokers := make([]uuid.UUID, 2)
		Expect(env.Node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			for i := range channels {
				err := env.Channel.NewWriter(tx).Create(ctx, &channels[i])
				if err != nil {
					return err
				}
			}
			for i := range brokers {
				b := newBroker()
				b.Key = uuid.New()
				for j, topic := range []string{"a", "b", "c"} {
					b.Writes = append(b.Writes, broker.Write{
						Variant: broker.MessageWrite{
							Topic:   topic,
							Channel: channels[j%2].Key(),
						},
					})
				}
				err := gorp.NewCreate[uuid.UUID, *broker.Broker]().
					Entry(&b).
					Exec(ctx, tx)
				if err != nil {
					return err
				}
				brokers[i] = b.Key
			}
			return nil
		})).To(Succeed())
		return channel.Keys{channels[0].Key(), channels[1].Key()}, brokers
	}

	It("Check: Should send each broker once when a channel of two goes", func(
		ctx SpecContext,
	) {
		channels, brokers := create(ctx)
		acts := env.OpenStreamer(ctx, "sy_mqtt_broker_action_set")
		Expect(env.Node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return env.Channel.NewWriter(tx).Delete(ctx, channels[0], false)
		})).To(Succeed())
		Expect(batchesOf(acts)).To(Equal(map[uuid.UUID][][]string{
			brokers[0]: {{"b"}},
			brokers[1]: {{"b"}},
		}))
	})

	It("Check: Should send the broker as each delete of one transaction left it", func(
		ctx SpecContext,
	) {
		channels, brokers := create(ctx)
		acts := env.OpenStreamer(ctx, "sy_mqtt_broker_action_set")
		Expect(env.Node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			w := env.Channel.NewWriter(tx)
			if err := w.Delete(ctx, channels[1], false); err != nil {
				return err
			}
			return w.Delete(ctx, channels[0], false)
		})).To(Succeed())
		Expect(batchesOf(acts)).To(Equal(map[uuid.UUID][][]string{
			brokers[0]: {{"a", "c"}, {}},
			brokers[1]: {{"a", "c"}, {}},
		}))
	})
})
