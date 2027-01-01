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
	"encoding/json/v2"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/driver"
	"github.com/synnaxlabs/synnax/pkg/service/mqtt"
	mqttbroker "github.com/synnaxlabs/synnax/pkg/service/mqtt/broker"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
)

const stateTopic = "spBv1.0/STATE/synnax"

// hostState is the payload of one STATE message.
type hostState struct {
	Online bool `json:"online"`
	// Timestamp is in milliseconds.
	Timestamp int64 `json:"timestamp"`
}

func parseHostState(payload string) hostState {
	GinkgoHelper()
	Expect(payload).To(MatchRegexp(`^\{"online":(true|false),"timestamp":\d+\}$`))
	var s hostState
	Expect(json.Unmarshal([]byte(payload), &s)).To(Succeed())
	return s
}

func newTimedFactory(rebirthInterval, birthGrace time.Duration) driver.Factory {
	GinkgoHelper()
	return runFactory(mqtt.FactoryConfig{
		Brokers:     mqttSvc.Brokers,
		Secret:      secretSvc,
		Certificate: certSvc,
		Channel:     channelSvc,
		Framer:      framerSvc,
		DB:          db, Status: statusSvc, ICD: icdSvc,
		RebirthInterval:   rebirthInterval,
		BirthGrace:        birthGrace,
		ReconnectInterval: testReconnectInterval,
	})
}

var _ = Describe("Sparkplug B host session", func() {
	var (
		broker  *testBroker
		rackKey rack.Key
		factory driver.Factory
	)

	BeforeEach(func(ctx SpecContext) {
		broker = startBroker()
		rackKey = createRack(ctx)
		factory = newTimedFactory(testRebirthInterval, testBirthGrace)
	})

	// run configures and starts a read task.
	run := func(ctx context.Context, cfg msgpack.EncodedJSON) (driver.Task, task.Task) {
		GinkgoHelper()
		t := newTask(ctx, rackKey, mqtt.ReadTaskType, cfg)
		configured := configure(ctx, factory, t)
		Expect(configured.Exec(ctx, task.Command{Type: "start", Key: "start"})).
			To(Succeed())
		return configured, t
	}

	Describe("STATE message", func() {
		primary := func(hostID string) func(*mqttbroker.Broker) {
			return func(b *mqttbroker.Broker) {
				b.Sparkplug.Mode.Variant = mqttbroker.PrimarySparkplugMode{
					HostID: hostID,
				}
			}
		}

		// retainedState returns the STATE message that the broker retains.
		retainedState := func() hostState {
			GinkgoHelper()
			retained := broker.retained(stateTopic)
			Expect(retained).To(HaveLen(1))
			return parseHostState(retained[0])
		}

		It("Should retain an online message while a task runs and an offline one after",
			func(ctx SpecContext) {
				dev := createBroker(ctx, rackKey, broker.port, primary("synnax"))
				data := createChannels(ctx, telem.Float64T)
				before := int64(telem.Now() / telem.MillisecondTS)
				configured, _ := run(ctx, readConfig(
					ctx, dev, plainEntry("plant/state", field("v", data[0], "")),
				))
				Eventually(func(g Gomega) {
					g.Expect(broker.retained(stateTopic)).To(HaveLen(1))
				}).Should(Succeed())
				online := retainedState()
				Expect(online.Online).To(BeTrue())
				Expect(online.Timestamp).To(And(
					BeNumerically(">=", before),
					BeNumerically("<=", int64(telem.Now()/telem.MillisecondTS)),
				))
				Expect(configured.Stop(ctx)).To(Succeed())
				offline := retainedState()
				Expect(offline.Online).To(BeFalse())
				Expect(offline.Timestamp).To(BeNumerically(">=", online.Timestamp))
				Eventually(broker.clientCount).Should(BeZero())
				// A clean stop sends no last will over the offline message.
				Expect(retainedState()).To(Equal(offline))
			},
		)

		It("Should stop while the client blocks the offline message",
			func(ctx SpecContext) {
				stall := newPublishStall(true)
				factory = stall.factory()
				dev := createBroker(ctx, rackKey, broker.port, primary("synnax"))
				data := createChannels(ctx, telem.Float64T)
				configured, _ := run(ctx, readConfig(
					ctx, dev, plainEntry("plant/state", field("v", data[0], "")),
				))
				DeferCleanup(stall.release)
				Eventually(func() []string { return broker.retained(stateTopic) }).
					Should(HaveLen(1))
				stall.armed.Store(true)
				stopped := make(chan error, 1)
				go func() { stopped <- configured.Stop(ctx) }()
				Eventually(stopped, 5*time.Second).Should(Receive(BeNil()))
				// The last will carries the message that the client blocked.
				Eventually(func() bool { return retainedState().Online }).
					Should(BeFalse())
				Expect(stall.stalled.Load()).To(BeTrue())
				Expect(publishWatchers()).To(BeNumerically(">", 0))
			},
		)

		It("Should publish no STATE message with no host ID", func(ctx SpecContext) {
			dev := createBroker(ctx, rackKey, broker.port)
			data := createChannels(ctx, telem.Float64T)
			configured, _ := run(ctx, readConfig(
				ctx, dev, plainEntry("plant/state", field("v", data[0], "")),
			))
			Eventually(broker.subscriptions).Should(Equal(1))
			Expect(broker.retained("spBv1.0/STATE/+")).To(BeEmpty())
			Expect(configured.Stop(ctx)).To(Succeed())
			Eventually(broker.clientCount).Should(BeZero())
			Expect(broker.retained("spBv1.0/STATE/+")).To(BeEmpty())
		})

		It("Should leave an offline last will and come back online after a drop",
			func(ctx SpecContext) {
				broker.collect(stateTopic)
				states := func() []hostState {
					GinkgoHelper()
					collected := broker.collected()
					out := make([]hostState, len(collected))
					for i, m := range collected {
						out[i] = parseHostState(m.payload)
					}
					return out
				}
				dev := createBroker(ctx, rackKey, broker.port, primary("synnax"))
				data := createChannels(ctx, telem.Float64T)
				_, t := run(ctx, readConfig(
					ctx, dev, plainEntry("plant/state", field("v", data[0], "")),
				))
				Eventually(states).Should(HaveLen(1))
				broker.dropClients()
				Eventually(states, 10*time.Second).Should(HaveLen(3))
				got := states()
				Expect(got[0].Online).To(BeTrue())
				// The last will carries the timestamp of the online message.
				Expect(got[1]).To(Equal(hostState{Timestamp: got[0].Timestamp}))
				Expect(got[2].Online).To(BeTrue())
				Expect(got[2].Timestamp).To(BeNumerically(">", got[0].Timestamp))
				Expect(retainedState()).To(Equal(got[2]))
				Eventually(func() status.Variant { return taskStatus(ctx, t).Variant }).
					Should(Equal(status.VariantSuccess))
				broker.publish("plant/state", "6", false)
				Eventually(func() int64 { return stored(ctx, data[0]).Len() }).
					Should(BeEquivalentTo(1))
			},
		)
	})

	Describe("Rebirth requests", func() {
		var (
			dev  mqttbroker.Broker
			node *testEdgeNode
		)

		BeforeEach(func(ctx SpecContext) {
			dev = createBroker(ctx, rackKey, broker.port)
			node = startEdgeNode(broker, "plant", "line1")
		})

		It("Should share one connection and ask for a birth for each new task",
			func(ctx SpecContext) {
				a := createChannels(ctx, telem.Float64T)
				b := createChannels(ctx, telem.Float64T)
				node.setTags(
					"",
					tagValue{
						name:      "temperature",
						alias:     1,
						value:     1.5,
						timestamp: 1700000000000,
					},
					tagValue{
						name:      "pressure",
						alias:     2,
						value:     2.5,
						timestamp: 1700000000000,
					},
				)
				_, first := run(ctx, readConfig(
					ctx, dev, tagEntry("plant", "line1", "", "temperature", a[0]),
				))
				Eventually(func() int64 { return stored(ctx, a[0]).Len() }).
					Should(BeEquivalentTo(1))
				Expect(node.births()).To(Equal(1))
				_, second := run(ctx, readConfig(
					ctx, dev, tagEntry("plant", "line1", "", "pressure", b[0]),
				))
				Eventually(node.births).Should(Equal(2))
				Expect(broker.clientCount()).To(Equal(1))
				node.data(
					"",
					tagValue{alias: 1, value: 3.5, timestamp: 1700000001000},
					tagValue{alias: 2, value: 4.5, timestamp: 1700000001000},
				)
				Eventually(func() int64 { return stored(ctx, a[0]).Len() }).
					Should(BeEquivalentTo(2))
				Eventually(func() int64 { return stored(ctx, b[0]).Len() }).
					Should(BeEquivalentTo(2))
				Expect(stored(ctx, a[0])).
					To(MatchSeriesData(telem.NewSeriesV(1.5, 3.5)))
				Expect(stored(ctx, b[0])).
					To(MatchSeriesData(telem.NewSeriesV(2.5, 4.5)))
				Expect(taskStatus(ctx, first).Variant).To(Equal(status.VariantSuccess))
				Expect(taskStatus(ctx, second).Variant).To(Equal(status.VariantSuccess))
				Expect(node.births()).To(Equal(2))
			},
		)

		It("Should hold a rebirth request until the rebirth interval has passed",
			func(ctx SpecContext) {
				// The second task must start inside the interval that follows the first
				// request, after a start and a write, which take hundreds of
				// milliseconds on a loaded runner.
				factory = newTimedFactory(time.Second, 2*time.Second)
				a := createChannels(ctx, telem.Float64T)
				b := createChannels(ctx, telem.Float64T)
				node.setTags("", tagValue{
					name: "temperature", alias: 1, value: 1.5, timestamp: 1700000000000,
				})
				first := configure(ctx, factory, newTask(
					ctx, rackKey, mqtt.ReadTaskType, readConfig(
						ctx, dev, tagEntry("plant", "line1", "", "temperature", a[0]),
					),
				))
				secondTask := newTask(ctx, rackKey, mqtt.ReadTaskType, readConfig(
					ctx, dev, tagEntry("plant", "line1", "", "temperature", b[0]),
				))
				second := configure(ctx, factory, secondTask)
				Expect(first.Exec(ctx, task.Command{Type: "start", Key: "start"})).
					To(Succeed())
				// A birth that the host handles after the second request answers it.
				Eventually(func() int64 { return stored(ctx, a[0]).Len() }).
					Should(BeEquivalentTo(1))
				Expect(node.births()).To(Equal(1))
				Expect(second.Exec(ctx, task.Command{Type: "start", Key: "start"})).
					To(Succeed())
				Consistently(
					node.births,
					150*time.Millisecond,
					10*time.Millisecond,
				).Should(Equal(1))
				Eventually(node.births, 3*time.Second).Should(Equal(2))
				requests := node.rebirthRequests()
				Expect(requests).To(HaveLen(2))
				sent := func(c command) uint64 { return c.payload.GetTimestamp() }
				Expect(sent(requests[1]) - sent(requests[0])).
					To(BeNumerically(">=", 950))
				Eventually(func() int64 { return stored(ctx, b[0]).Len() }).
					Should(BeEquivalentTo(1))
				// The held request is no missing birth.
				Expect(taskStatus(ctx, secondTask).Variant).
					To(Equal(status.VariantSuccess))
			},
		)

		It("Should ask a born node for a rebirth on data of a device with no birth",
			func(ctx SpecContext) {
				data := createChannels(ctx, telem.Float64T)
				node.setTags("", tagValue{
					name: "uptime", alias: 1, value: 1.0, timestamp: 1700000000000,
				})
				run(ctx, readConfig(
					ctx,
					dev,
					tagEntry("plant", "line1", "boiler", "temperature", data[0]),
				))
				Eventually(node.births).Should(Equal(1))
				// The device comes online without a DBIRTH that the host saw.
				node.setTags("boiler", tagValue{
					name: "temperature", alias: 2, value: 1.5, timestamp: 1700000001000,
				})
				node.data("boiler", tagValue{
					alias: 2, value: 2.5, timestamp: 1700000002000,
				})
				Eventually(node.births, 2*time.Second).Should(Equal(2))
				Eventually(func() int64 { return stored(ctx, data[0]).Len() }).
					Should(BeEquivalentTo(1))
				Expect(stored(ctx, data[0])).
					To(MatchSeriesData(telem.NewSeriesV(2.5)))
			},
		)

		It("Should ask for a rebirth again after the broker returns",
			func(ctx SpecContext) {
				data := createChannels(ctx, telem.Float64T)
				node.setTags("", tagValue{
					name: "temperature", alias: 1, value: 1.0, timestamp: 1700000000000,
				})
				_, t := run(ctx, readConfig(
					ctx, dev, tagEntry("plant", "line1", "", "temperature", data[0]),
				))
				Eventually(func() int64 { return stored(ctx, data[0]).Len() }).
					Should(BeEquivalentTo(1))
				births, requests := node.births(), len(node.rebirthRequests())
				broker.refusing.Store(true)
				broker.dropClients()
				Eventually(func(g Gomega) {
					stat := taskStatus(ctx, t)
					g.Expect(stat.Variant).To(Equal(status.VariantWarning))
					g.Expect(stat.Message).To(Equal("Failed to read data"))
					g.Expect(stat.Description).To(Equal("Broker is not connected."))
				}, 5*time.Second).Should(Succeed())
				node.setTags("", tagValue{
					name: "temperature", alias: 1, value: 2.0, timestamp: 1700000001000,
				})
				broker.refusing.Store(false)
				Eventually(node.births, 10*time.Second).Should(Equal(births + 1))
				Expect(node.rebirthRequests()).To(HaveLen(requests + 1))
				Eventually(func() int64 { return stored(ctx, data[0]).Len() }).
					Should(BeEquivalentTo(2))
				Expect(stored(ctx, data[0])).
					To(MatchSeriesData(telem.NewSeriesV(1.0, 2.0)))
				Eventually(func() status.Variant { return taskStatus(ctx, t).Variant }).
					Should(Equal(status.VariantSuccess))
			},
		)

		It("Should keep an edge node online that is born again after a drop",
			func(ctx SpecContext) {
				data := createChannels(ctx, telem.Float64T)
				node.setTags("", tagValue{
					name: "temperature", alias: 1, value: 1.0, timestamp: 1700000000000,
				})
				_, t := run(ctx, readConfig(
					ctx, dev, tagEntry("plant", "line1", "", "temperature", data[0]),
				))
				Eventually(node.births).Should(Equal(1))
				broker.dropClients()
				Eventually(node.births, 10*time.Second).Should(Equal(2))
				variant := func() status.Variant { return taskStatus(ctx, t).Variant }
				Eventually(variant).Should(Equal(status.VariantSuccess))
				Consistently(variant, 2*testBirthGrace).
					Should(Equal(status.VariantSuccess))
			},
		)

		It("Should follow an edge node again after its last task stopped",
			func(ctx SpecContext) {
				plain := createChannels(ctx, telem.Float64T)
				a := createChannels(ctx, telem.Float64T)
				b := createChannels(ctx, telem.Float64T)
				// A plain task keeps the connection open while no task follows the edge
				// node.
				run(ctx, readConfig(
					ctx, dev, plainEntry("plant/keeper", field("v", plain[0], "")),
				))
				node.setTags("", tagValue{
					name: "temperature", alias: 1, value: 1.0, timestamp: 1700000000000,
				})
				first, _ := run(ctx, readConfig(
					ctx, dev, tagEntry("plant", "line1", "", "temperature", a[0]),
				))
				Eventually(func() int64 { return stored(ctx, a[0]).Len() }).
					Should(BeEquivalentTo(1))
				Expect(first.Stop(ctx)).To(Succeed())
				Expect(broker.clientCount()).To(Equal(1))
				node.setTags("", tagValue{
					name: "temperature", alias: 1, value: 2.0, timestamp: 1700000001000,
				})
				_, second := run(ctx, readConfig(
					ctx, dev, tagEntry("plant", "line1", "", "temperature", b[0]),
				))
				Eventually(node.births).Should(Equal(2))
				Eventually(func() int64 { return stored(ctx, b[0]).Len() }).
					Should(BeEquivalentTo(1))
				Expect(stored(ctx, b[0])).
					To(MatchSeriesData(telem.NewSeriesV(2.0)))
				node.data("", tagValue{alias: 1, value: 3.0, timestamp: 1700000002000})
				Eventually(func() int64 { return stored(ctx, b[0]).Len() }).
					Should(BeEquivalentTo(2))
				Expect(stored(ctx, a[0]).Len()).To(BeEquivalentTo(1))
				Expect(taskStatus(ctx, second).Variant).To(Equal(status.VariantSuccess))
				Expect(broker.clientCount()).To(Equal(1))
			},
		)
	})

	Describe("Entries", func() {
		It("Should write a plain entry and a Sparkplug B entry of one task",
			func(ctx SpecContext) {
				dev := createBroker(ctx, rackKey, broker.port)
				node := startEdgeNode(broker, "plant", "line1")
				plain := createChannels(ctx, telem.Float64T)
				tag := createChannels(ctx, telem.Float64T)
				node.setTags("", tagValue{
					name:      "temperature",
					alias:     1,
					value:     23.5,
					timestamp: 1700000000000,
				})
				_, t := run(ctx, readConfig(
					ctx, dev,
					plainEntry("plant/mixed", field("v", plain[0], "")),
					tagEntry("plant", "line1", "", "temperature", tag[0]),
				))
				Eventually(func() int64 { return stored(ctx, tag[0]).Len() }).
					Should(BeEquivalentTo(1))
				broker.publish("plant/mixed", "7", false)
				Eventually(func() int64 { return stored(ctx, plain[0]).Len() }).
					Should(BeEquivalentTo(1))
				Expect(stored(ctx, tag[0])).
					To(MatchSeriesData(telem.NewSeriesV(23.5)))
				Expect(stored(ctx, plain[0])).
					To(MatchSeriesData(telem.NewSeriesV(7.0)))
				Expect(broker.clientCount()).To(Equal(1))
				Expect(taskStatus(ctx, t).Variant).To(Equal(status.VariantSuccess))
			},
		)
	})

	Describe("OpenFactory", func() {
		DescribeTable("Should reject timing that is not valid",
			func(rebirthInterval, birthGrace time.Duration, message string) {
				Expect(mqtt.OpenFactory(mqtt.FactoryConfig{
					Brokers:     mqttSvc.Brokers,
					Secret:      secretSvc,
					Certificate: certSvc,
					Channel:     channelSvc,
					Framer:      framerSvc,
					DB:          db, Status: statusSvc, ICD: icdSvc,
					RebirthInterval: rebirthInterval,
					BirthGrace:      birthGrace,
				})).Error().To(MatchError(ContainSubstring(message)))
			},
			Entry("a birth grace equal to the rebirth interval",
				time.Second, time.Second,
				"birth_grace: must be longer than rebirth_interval",
			),
			Entry("a birth grace shorter than the rebirth interval",
				2*time.Second, time.Second,
				"birth_grace: must be longer than rebirth_interval",
			),
			Entry("a rebirth interval longer than the default birth grace",
				time.Minute, time.Duration(0),
				"birth_grace: must be longer than rebirth_interval",
			),
			Entry("a negative rebirth interval",
				-time.Second, time.Duration(0), "rebirth_interval: must be positive",
			),
		)
	})
})
