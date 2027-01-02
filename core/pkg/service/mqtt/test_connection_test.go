// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package mqtt_test

import (
	"context"
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	certtestutil "github.com/synnaxlabs/synnax/pkg/service/certificate/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/driver"
	"github.com/synnaxlabs/synnax/pkg/service/mqtt"
	mqttbroker "github.com/synnaxlabs/synnax/pkg/service/mqtt/broker"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/synnax/pkg/service/secret/grant"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/service/tls"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Connection test", func() {
	var (
		rackKey rack.Key
		factory driver.Factory
	)
	BeforeEach(func(ctx SpecContext) {
		rackKey = createRack(ctx)
		factory = newFactory(64)
	})
	// newDraft returns a broker at port on the local host that is not stored, after
	// each edit.
	newDraft := func(port int, edits ...func(*mqttbroker.Broker)) mqttbroker.Broker {
		b := mqttbroker.Broker{Rack: rackKey}
		b.SetDefaults()
		b.Address.Host, b.Address.Port = "127.0.0.1", new(uint16(port))
		for _, edit := range edits {
			edit(&b)
		}
		return b
	}
	// testWith tests b, with a grant for the secrets with keys when there are any.
	testWith := func(
		ctx context.Context,
		b mqttbroker.Broker,
		keys ...secret.Key,
	) task.Status {
		GinkgoHelper()
		// The scan task checks no broker, so each connection comes from the test.
		t := newTask(ctx, rackKey, mqtt.ScanTaskType, msgpack.EncodedJSON{
			"disabled": true,
		})
		cmd := task.Command{
			Task: t.Key,
			Type: "test_connection",
			Key:  uuid.New().String(),
			Args: msgpack.EncodedJSON{
				"broker": MustSucceed(msgpack.NewEncodedJSON(b)),
			},
		}
		if len(keys) > 0 {
			var g grant.Key
			Expect(db.WithTx(ctx, func(tx gorp.Tx) (err error) {
				g, err = secretSvc.Grant(ctx, tx, grant.Grant{
					Subject: rackKey.ResourceID(), Secrets: keys, Command: cmd,
				})
				return err
			})).To(Succeed())
			cmd.Args = msgpack.EncodedJSON{"grant": g.String()}
		}
		return answer(ctx, boot(ctx, factory, t), t, cmd)
	}
	expectPass := func(stat task.Status) {
		GinkgoHelper()
		Expect(stat.Variant).To(Equal(status.VariantSuccess), "%s", stat)
	}
	expectFailure := func(stat task.Status, message, description string) {
		GinkgoHelper()
		Expect(stat.Variant).To(Equal(status.VariantError))
		Expect(stat.Message).To(Equal(message))
		Expect(stat.Description).To(ContainSubstring(description))
	}
	// startRead starts a task that holds the shared connection of b.
	startRead := func(ctx context.Context, b mqttbroker.Broker) {
		GinkgoHelper()
		ch := createVirtual(ctx, telem.Float64T)
		read := configure(ctx, factory, newTask(
			ctx, rackKey, mqtt.ReadTaskType,
			readConfig(ctx, b, plainEntry("plant/test", field("v", ch, ""))),
		))
		Expect(read.Exec(ctx, task.Command{Type: "start", Key: "start"})).
			To(Succeed())
	}

	It("Should pass for a broker that is not stored, with an ID of its own", func(
		ctx SpecContext,
	) {
		broker := startBroker()
		expectPass(testWith(ctx, newDraft(broker.port)))
		expectPass(testWith(ctx, newDraft(broker.port)))
		ids := broker.connectedIDs()
		Expect(ids).To(HaveLen(2))
		Expect(ids[0]).ToNot(Equal(ids[1]))
	})

	It("Should log in with the client ID of the broker", func(ctx SpecContext) {
		broker := startBroker()
		expectPass(testWith(ctx, newDraft(broker.port, withClientID("line-7"))))
		Expect(broker.connectedIDs()).To(Equal([]string{"line-7"}))
	})

	It("Should log in with the password that the grant holds", func(ctx SpecContext) {
		broker := startBrokerWith(brokerOptions{
			username: "operator", password: "valve-7",
		})
		key := createPassword(ctx, "valve-7")
		draft := newDraft(broker.port, withPassword(key))
		expectPass(testWith(ctx, draft, key))
	})

	It("Should fail for a wrong password", func(ctx SpecContext) {
		broker := startBrokerWith(brokerOptions{
			username: "operator", password: "valve-7",
		})
		key := createPassword(ctx, "wrong")
		draft := newDraft(broker.port, withPassword(key))
		expectFailure(
			testWith(ctx, draft, key),
			"Authentication failed",
			"Check the username and the password.",
		)
	})

	It("Should say that a broker needs a login", func(ctx SpecContext) {
		broker := startBrokerWith(brokerOptions{
			username: "operator", password: "valve-7",
		})
		expectFailure(
			testWith(ctx, newDraft(broker.port)),
			"Broker needs a login",
			"Set the username and the password of the broker.",
		)
	})

	It("Should refuse a password that no grant holds", func(ctx SpecContext) {
		broker := startBroker()
		key := createPassword(ctx, "valve-7")
		stat := testWith(ctx, newDraft(broker.port, withPassword(key)))
		Expect(stat.Variant).To(Equal(status.VariantError))
		Expect(stat.Description).To(ContainSubstring("grant does not hold secret"))
		Expect(broker.connectedIDs()).To(BeEmpty())
	})

	It("Should refuse a client certificate that no grant holds", func(
		ctx SpecContext,
	) {
		certPEM, keyPEM := certtestutil.NewPair()
		client := certificate.Certificate{Variant: certificate.StoredCertificate{
			Base: certificate.Base{Name: uuid.New().String()}, Pem: certPEM,
		}}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return certSvc.NewWriter(tx).Create(ctx, &client, []byte(keyPEM))
		})).To(Succeed())
		stat := testWith(ctx, newDraft(1, func(b *mqttbroker.Broker) {
			b.Transport = tls.Transport{Variant: tls.TLSTransport{TLS: tls.TLS{
				ServerTrust: tls.ServerTrust{
					Variant: tls.SystemRootsServerTrust{},
				},
				ClientCertificate: new(client.Base().Key),
			}}}
		}))
		Expect(stat.Variant).To(Equal(status.VariantError))
		Expect(stat.Description).
			To(ContainSubstring("grant does not hold client certificate"))
	})

	It("Should fail for a server that does not use TLS", func(ctx SpecContext) {
		broker := startBroker()
		draft := newDraft(broker.port, withTLS(tls.SystemRootsServerTrust{}))
		stat := testWith(ctx, draft)
		Expect(stat.Variant).To(Equal(status.VariantError))
		Expect(stat.Message).To(BeElementOf(
			"Server does not use TLS", "TLS handshake failed",
		))
	})

	It("Should fail for an address that does not answer", func(ctx SpecContext) {
		expectFailure(
			testWith(ctx, newDraft(1)), "Failed to reach broker", "127.0.0.1:1",
		)
	})

	It("Should refuse a broker with no host", func(ctx SpecContext) {
		draft := newDraft(1883)
		draft.Address.Host = ""
		expectFailure(
			testWith(ctx, draft), "Invalid broker settings", "address.host",
		)
	})

	It("Should not announce the Core as the host application", func(ctx SpecContext) {
		broker := startBroker()
		broker.collect("spBv1.0/STATE/#")
		expectPass(testWith(ctx, newDraft(broker.port, func(b *mqttbroker.Broker) {
			b.Sparkplug.Mode = mqttbroker.SparkplugMode{
				Variant: mqttbroker.PrimarySparkplugMode{HostID: "synnax"},
			}
		})))
		Expect(broker.connectedIDs()).To(HaveLen(1))
		Expect(broker.connectedWills()).To(BeEmpty())
		Expect(broker.collected()).To(BeEmpty())
	})

	Describe("While a task holds the client ID", func() {
		DescribeTable("Should pass without a login",
			func(ctx SpecContext, draftOf func(mqttbroker.Broker) mqttbroker.Broker) {
				broker := startBroker()
				stored := createBroker(
					ctx, rackKey, broker.port, withClientID("line-7"),
				)
				startRead(ctx, stored)
				Eventually(broker.connectedIDs).Should(Equal([]string{"line-7"}))
				expectPass(testWith(ctx, draftOf(stored)))
				Consistently(broker.connectedIDs, 200*time.Millisecond).
					Should(Equal([]string{"line-7"}))
				Expect(broker.clientCount()).To(Equal(1))
			},
			Entry("for the broker of the task", func(
				b mqttbroker.Broker,
			) mqttbroker.Broker {
				return b
			}),
			Entry("for the broker of the task at another name of its host", func(
				b mqttbroker.Broker,
			) mqttbroker.Broker {
				b.Address.Host = "localhost"
				return b
			}),
			Entry("for a new broker at the same address", func(
				b mqttbroker.Broker,
			) mqttbroker.Broker {
				b.Key = uuid.Nil()
				return b
			}),
		)

		It("Should still fail when the edited address does not answer", func(
			ctx SpecContext,
		) {
			broker := startBroker()
			stored := createBroker(ctx, rackKey, broker.port, withClientID("line-7"))
			startRead(ctx, stored)
			Eventually(broker.clientCount).Should(Equal(1))
			stored.Address.Port = new(uint16(1))
			expectFailure(
				testWith(ctx, stored), "Failed to reach broker", "127.0.0.1:1",
			)
			Expect(broker.clientCount()).To(Equal(1))
		})

		It("Should log in with an edited client ID", func(ctx SpecContext) {
			broker := startBroker()
			stored := createBroker(ctx, rackKey, broker.port, withClientID("line-7"))
			startRead(ctx, stored)
			Eventually(broker.connectedIDs).Should(Equal([]string{"line-7"}))
			withClientID("line-8")(&stored)
			expectPass(testWith(ctx, stored))
			Expect(broker.connectedIDs()).To(Equal([]string{"line-7", "line-8"}))
		})

		It("Should log in to another broker with the same ID", func(ctx SpecContext) {
			first, second := startBroker(), startBroker()
			startRead(
				ctx,
				createBroker(ctx, rackKey, first.port, withClientID("line-7")),
			)
			Eventually(first.clientCount).Should(Equal(1))
			expectPass(testWith(ctx, newDraft(second.port, withClientID("line-7"))))
			Expect(second.connectedIDs()).To(Equal([]string{"line-7"}))
			Expect(first.clientCount()).To(Equal(1))
		})
	})
})
