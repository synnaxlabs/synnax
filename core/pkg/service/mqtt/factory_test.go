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
	"sync/atomic"
	"time"

	paho "github.com/eclipse/paho.mqtt.golang"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/driver"
	"github.com/synnaxlabs/synnax/pkg/service/mqtt"
	mqttbroker "github.com/synnaxlabs/synnax/pkg/service/mqtt/broker"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Factory", func() {
	Describe("OpenFactory", func() {
		It("Should reject a configuration with no broker service", func() {
			Expect(mqtt.OpenFactory(mqtt.FactoryConfig{
				Secret:      secretSvc,
				Certificate: certSvc,
				Channel:     channelSvc,
				Framer:      framerSvc,
				DB:          db, Status: statusSvc, ICD: icdSvc,
			})).Error().To(MatchError("brokers: must be non-nil"))
		})

		It("Should default the operation timeout to 10 seconds", func() {
			Expect(mqtt.DefaultFactoryConfig.OperationTimeout).
				To(Equal(10 * time.Second))
		})

		It("Should default the reconnect interval to 1 second", func() {
			Expect(mqtt.DefaultFactoryConfig.ReconnectInterval).To(Equal(time.Second))
		})

		It("Should reject a negative reconnect interval", func() {
			Expect(mqtt.OpenFactory(mqtt.FactoryConfig{
				Brokers:     mqttSvc.Brokers,
				Secret:      secretSvc,
				Certificate: certSvc,
				Channel:     channelSvc,
				Framer:      framerSvc,
				DB:          db, Status: statusSvc, ICD: icdSvc,
				ReconnectInterval: -time.Second,
			})).Error().To(MatchError(ContainSubstring(
				"reconnect_interval: must be positive",
			)))
		})

		It("Should reject a reconnect interval above the cap of the backoff", func() {
			Expect(mqtt.OpenFactory(mqtt.FactoryConfig{
				Brokers:     mqttSvc.Brokers,
				Secret:      secretSvc,
				Certificate: certSvc,
				Channel:     channelSvc,
				Framer:      framerSvc,
				DB:          db, Status: statusSvc, ICD: icdSvc,
				ReconnectInterval: time.Minute,
			})).Error().To(MatchError(ContainSubstring(
				"reconnect_interval: must be at most 30s",
			)))
		})

		It("Should reject a negative operation timeout", func() {
			Expect(mqtt.OpenFactory(mqtt.FactoryConfig{
				Brokers:     mqttSvc.Brokers,
				Secret:      secretSvc,
				Certificate: certSvc,
				Channel:     channelSvc,
				Framer:      framerSvc,
				DB:          db, Status: statusSvc, ICD: icdSvc,
				OperationTimeout: -time.Second,
			})).Error().To(MatchError(ContainSubstring(
				"operation_timeout: must be positive",
			)))
		})

		It("Should reject a configuration with no ICD service", func() {
			Expect(mqtt.OpenFactory(mqtt.FactoryConfig{
				Brokers:     mqttSvc.Brokers,
				Secret:      secretSvc,
				Certificate: certSvc,
				Channel:     channelSvc,
				Framer:      framerSvc,
				DB:          db, Status: statusSvc,
			})).Error().To(MatchError("icd: must be non-nil"))
		})

		It("Should default the skip hold to driver.SkipHold", func() {
			Expect(mqtt.DefaultFactoryConfig.SkipHold).To(Equal(driver.SkipHold))
		})

		It("Should reject a negative skip hold", func() {
			Expect(mqtt.OpenFactory(mqtt.FactoryConfig{
				Brokers:     mqttSvc.Brokers,
				Secret:      secretSvc,
				Certificate: certSvc,
				Channel:     channelSvc,
				Framer:      framerSvc,
				DB:          db, Status: statusSvc, ICD: icdSvc,
				SkipHold: -time.Second,
			})).Error().To(MatchError(ContainSubstring("skip_hold")))
		})
	})

	Describe("Close", func() {
		It("Should stop following the edits of brokers", func() {
			f := MustSucceed(mqtt.OpenFactory(mqtt.FactoryConfig{
				Brokers:     mqttSvc.Brokers,
				Secret:      secretSvc,
				Certificate: certSvc,
				Channel:     channelSvc,
				Framer:      framerSvc,
				DB:          db, Status: statusSvc, ICD: icdSvc,
			}))
			Expect(f.Close()).To(Succeed())
		})
	})

	Describe("Run", func() {
		var (
			broker       *testBroker
			rackKey      rack.Key
			factory      *mqtt.Factory
			disconnected atomic.Int32
		)

		BeforeEach(func(ctx SpecContext) {
			broker = startBroker()
			rackKey = createRack(ctx)
			disconnected.Store(0)
			factory = MustOpen(mqtt.OpenFactory(mqtt.FactoryConfig{
				Brokers:     mqttSvc.Brokers,
				Secret:      secretSvc,
				Certificate: certSvc,
				Channel:     channelSvc,
				Framer:      framerSvc,
				DB:          db, Status: statusSvc, ICD: icdSvc,
				ReconnectInterval: testReconnectInterval,
				NewClient: func(opts *paho.ClientOptions) paho.Client {
					return &countingClient{
						Client:       paho.NewClient(opts),
						disconnected: &disconnected,
					}
				},
			}))
		})

		// configureRead configures a read task on dev.
		configureRead := func(ctx context.Context, dev mqttbroker.Broker) driver.Task {
			GinkgoHelper()
			ch := createVirtual(ctx, telem.Float64T)
			return configure(ctx, factory, newTask(
				ctx, rackKey, mqtt.ReadTaskType,
				readConfig(ctx, dev, plainEntry("plant/run", field("v", ch, ""))),
			))
		}

		// startRead starts read in a goroutine, and returns the channel of its error.
		startRead := func(ctx context.Context, read driver.Task) <-chan error {
			started := make(chan error, 1)
			go func() {
				started <- read.Exec(ctx, task.Command{Type: "start", Key: "start"})
			}()
			return started
		}

		It("Should connect a task that starts before Run once Run starts",
			func(ctx SpecContext) {
				dev := createBroker(ctx, rackKey, broker.port)
				started := startRead(ctx, configureRead(ctx, dev))
				Consistently(started, 200*time.Millisecond).ShouldNot(Receive())
				Expect(broker.clientCount()).To(BeZero())
				StartRun(factory.Run)
				Eventually(started).Should(Receive(BeNil()))
				Eventually(broker.subscriptions).Should(Equal(1))
			},
		)

		It("Should connect a task that starts while Run runs", func(ctx SpecContext) {
			StartRun(factory.Run)
			dev := createBroker(ctx, rackKey, broker.port)
			started := startRead(ctx, configureRead(ctx, dev))
			Eventually(started).Should(Receive(BeNil()))
			Eventually(broker.subscriptions).Should(Equal(1))
		})

		It(
			"Should apply an edit made before Run when Run starts",
			func(ctx SpecContext) {
				dev := createBroker(ctx, rackKey, broker.port)
				started := startRead(ctx, configureRead(ctx, dev))
				Consistently(started, 100*time.Millisecond).ShouldNot(Receive())
				editBroker(ctx, dev, "client_id", "line-9")
				StartRun(factory.Run)
				Eventually(started).Should(Receive(BeNil()))
				Eventually(broker.connectedIDs).Should(ContainElement("line-9"))
				// The old settings may connect for a moment before Run applies the
				// edit, and the broker may serve that connection after the new one.
				Eventually(broker.listener.connCount).Should(Equal(1))
				Consistently(broker.liveIDs, 200*time.Millisecond).
					Should(Equal([]string{"line-9"}))
				Expect(len(broker.connectedIDs())).To(BeNumerically("<=", 2))
			},
		)

		It("Should move the connection to the new settings of an edit while Run runs",
			func(ctx SpecContext) {
				StartRun(factory.Run)
				moved := startBroker()
				dev := createBroker(ctx, rackKey, broker.port)
				Eventually(startRead(ctx, configureRead(ctx, dev))).
					Should(Receive(BeNil()))
				Eventually(broker.clientCount).Should(Equal(1))
				movePort(ctx, dev, moved.port)
				Eventually(moved.subscriptions).Should(Equal(1))
				Eventually(broker.clientCount).Should(BeZero())
			},
		)

		// startPrimary starts a read task on a broker with Synnax as its primary host,
		// and waits for the online STATE.
		startPrimary := func(ctx context.Context) driver.Task {
			GinkgoHelper()
			dev := createBroker(ctx, rackKey, broker.port, func(b *mqttbroker.Broker) {
				b.Sparkplug.Mode.Variant = mqttbroker.PrimarySparkplugMode{
					HostID: "synnax",
				}
			})
			read := configureRead(ctx, dev)
			Eventually(startRead(ctx, read)).Should(Receive(BeNil()))
			Eventually(func(g Gomega) {
				g.Expect(broker.retained(stateTopic)).To(HaveLen(1))
				g.Expect(parseHostState(broker.retained(stateTopic)[0]).Online).
					To(BeTrue())
			}).Should(Succeed())
			return read
		}

		// expectOffline checks that the client published the offline STATE and left.
		expectOffline := func() {
			GinkgoHelper()
			Expect(disconnected.Load()).To(BeEquivalentTo(1))
			retained := broker.retained(stateTopic)
			Expect(retained).To(HaveLen(1))
			Expect(parseHostState(retained[0]).Online).To(BeFalse())
			Eventually(broker.clientCount).Should(BeZero())
		}

		It("Should publish the offline STATE and wait for the disconnect on a release",
			func(ctx SpecContext) {
				StartRun(factory.Run)
				read := startPrimary(ctx)
				Expect(read.Stop(ctx)).To(Succeed())
				expectOffline()
			},
		)

		It("Should publish the offline STATE when Run ends before the task stops",
			func(ctx SpecContext) {
				stop := StartRun(factory.Run)
				startPrimary(ctx)
				stop()
				expectOffline()
			},
		)

		It("Should release a connection that Run never started", func(ctx SpecContext) {
			dev := createBroker(ctx, rackKey, broker.port)
			startCtx, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
			defer cancel()
			ch := createVirtual(ctx, telem.Float64T)
			t := newTask(ctx, rackKey, mqtt.ReadTaskType, readConfig(
				ctx, dev, plainEntry("plant/run", field("v", ch, "")),
			))
			Eventually(startRead(startCtx, configure(ctx, factory, t))).
				Should(Receive(BeNil()))
			Expect(taskStatus(ctx, t).Message).To(Equal("Failed to start task"))
			StartRun(factory.Run)
			Consistently(broker.clientCount, 200*time.Millisecond).Should(BeZero())
			Expect(disconnected.Load()).To(BeZero())
		})

		It("Should let a task start when Close ends a factory that never ran",
			func(ctx SpecContext) {
				dev := createBroker(ctx, rackKey, broker.port)
				started := startRead(ctx, configureRead(ctx, dev))
				Consistently(started, 100*time.Millisecond).ShouldNot(Receive())
				Expect(factory.Close()).To(Succeed())
				Eventually(started).Should(Receive(BeNil()))
				Consistently(broker.clientCount, 100*time.Millisecond).Should(BeZero())
			},
		)

		It("Should end on Close and wait for each connection", func(ctx SpecContext) {
			errs := make(chan error, 1)
			go func() { errs <- factory.Run(ctx) }()
			dev := createBroker(ctx, rackKey, broker.port)
			Eventually(startRead(ctx, configureRead(ctx, dev))).Should(Receive(BeNil()))
			Eventually(broker.clientCount).Should(Equal(1))
			Expect(factory.Close()).To(Succeed())
			Eventually(errs).Should(Receive(BeNil()))
			Expect(disconnected.Load()).To(BeEquivalentTo(1))
		})

		It("Should return an error from a Run after Close", func(ctx SpecContext) {
			Expect(factory.Close()).To(Succeed())
			Expect(factory.Run(ctx)).To(MatchError(ContainSubstring("after close")))
		})

		It("Should return an error from a second Run", func(ctx SpecContext) {
			StartRun(factory.Run)
			Expect(factory.Run(ctx)).To(MatchError(ContainSubstring("twice")))
		})

		It(
			"Should stop a connect that the broker never answers",
			func(ctx SpecContext) {
				stop := StartRun(factory.Run)
				dev := createBroker(ctx, rackKey, startSilentServer())
				started := startRead(ctx, configureRead(ctx, dev))
				Consistently(started, 200*time.Millisecond).ShouldNot(Receive())
				stopped := make(chan struct{})
				go func() {
					defer close(stopped)
					stop()
				}()
				// The connect waits up to the 10 s operation timeout unless the stop
				// closes its network connection.
				Eventually(stopped, 2*time.Second).Should(BeClosed())
				Eventually(started).Should(Receive())
			},
		)

		It("Should stop each connection when its ctx ends", func(ctx SpecContext) {
			stop := StartRun(factory.Run)
			dev := createBroker(ctx, rackKey, broker.port)
			Eventually(startRead(ctx, configureRead(ctx, dev))).Should(Receive(BeNil()))
			Eventually(broker.clientCount).Should(Equal(1))
			stop()
			Expect(disconnected.Load()).To(BeEquivalentTo(1))
			Eventually(broker.clientCount).Should(BeZero())
		})
	})
})

// countingClient counts the disconnects of its client.
type countingClient struct {
	paho.Client
	disconnected *atomic.Int32
}

func (c *countingClient) Disconnect(quiesce uint) {
	c.Client.Disconnect(quiesce)
	c.disconnected.Add(1)
}
