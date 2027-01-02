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
	"math"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/driver"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/mqtt"
	mqttbroker "github.com/synnaxlabs/synnax/pkg/service/mqtt/broker"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	scaletestutil "github.com/synnaxlabs/synnax/pkg/service/scale/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// tagEntry returns the config of one Sparkplug B read entry.
func tagEntry(group, edgeNode, dev, tag string, ch channel.Channel) map[string]any {
	return map[string]any{
		"key":       group + "/" + edgeNode + "/" + dev + "/" + tag,
		"type":      "sparkplug",
		"group":     group,
		"edge_node": edgeNode,
		"device":    dev,
		"tag":       tag,
		"channel":   ch.Key(),
	}
}

// saving returns entry with its raw readings saved to ch.
func saving(entry map[string]any, ch channel.Channel) map[string]any {
	entry["raw"] = map[string]any{"channel": ch.Key()}
	return entry
}

const (
	testRebirthInterval = 50 * time.Millisecond
	testBirthGrace      = 300 * time.Millisecond
	// testOfflineTimeout bounds the wait for an offline warning after a birth grace.
	// The default of one second is too short for a slow Windows runner.
	testOfflineTimeout = 5 * time.Second
)

var _ = Describe("Sparkplug B read entries", func() {
	var (
		broker  *testBroker
		rackKey rack.Key
		dev     mqttbroker.Broker
		factory driver.Factory
		node    *testEdgeNode
	)

	BeforeEach(func(ctx SpecContext) {
		broker = startBroker()
		rackKey = createRack(ctx)
		dev = createBroker(ctx, rackKey, broker.port)
		factory = runFactory(mqtt.FactoryConfig{
			Brokers:     mqttSvc.Brokers,
			Secret:      secretSvc,
			Certificate: certSvc,
			Channel:     channelSvc,
			Framer:      framerSvc,
			DB:          db, Status: statusSvc, ICD: icdSvc,
			RebirthInterval:   testRebirthInterval,
			BirthGrace:        testBirthGrace,
			ReconnectInterval: testReconnectInterval,
		})
		node = startEdgeNode(broker, "plant", "line1")
	})

	// start configures and starts a read task, and waits for the birth that answers
	// its rebirth request.
	start := func(
		ctx context.Context,
		cfg msgpack.EncodedJSON,
		slots ...task.ChannelSlot,
	) task.Task {
		GinkgoHelper()
		t := newTask(ctx, rackKey, mqtt.ReadTaskType, cfg)
		t.ChannelSlots = slots
		configured := configure(ctx, factory, t)
		before := node.births()
		Expect(configured.Exec(ctx, task.Command{Type: "start", Key: "start"})).
			To(Succeed())
		Eventually(node.births).Should(BeNumerically(">", before))
		return t
	}

	Describe("Values", func() {
		It("Should ask for a rebirth and write the values of the birth",
			func(ctx SpecContext) {
				data := createChannels(ctx, telem.Float64T)
				node.setTags("", tagValue{
					name:      "temperature",
					alias:     1,
					value:     23.5,
					timestamp: 1700000000000,
				})
				t := start(ctx, readConfig(
					ctx, dev, tagEntry("plant", "line1", "", "temperature", data[0]),
				))
				Eventually(func() int64 { return stored(ctx, data[0]).Len() }).
					Should(BeEquivalentTo(1))
				Expect(stored(ctx, data[0])).
					To(MatchSeriesData(telem.NewSeriesV(23.5)))
				Expect(storedTimes(ctx, data[0])).
					To(Equal([]telem.TimeStamp{1700000000 * telem.SecondTS}))
				Expect(taskStatus(ctx, t).Variant).To(Equal(status.VariantSuccess))
			},
		)

		It("Should resolve the alias of a data message", func(ctx SpecContext) {
			data := createChannels(ctx, telem.Float64T)
			node.setTags("", tagValue{
				name: "temperature", alias: 7, value: 1.0, timestamp: 1700000000000,
			})
			start(ctx, readConfig(
				ctx, dev, tagEntry("plant", "line1", "", "temperature", data[0]),
			))
			node.data("", tagValue{alias: 7, value: 2.0, timestamp: 1700000001000})
			node.data("", tagValue{alias: 7, value: 3.0, timestamp: 1700000002000})
			Eventually(func() int64 { return stored(ctx, data[0]).Len() }).
				Should(BeEquivalentTo(3))
			Expect(stored(ctx, data[0])).
				To(MatchSeriesData(telem.NewSeriesV(1.0, 2.0, 3.0)))
		})

		It("Should give each tag of one message its own time", func(ctx SpecContext) {
			first := createChannels(ctx, telem.Float64T)
			second := createChannels(ctx, telem.Int32T)
			node.setTags(
				"",
				tagValue{name: "a", alias: 1, value: 1.0, timestamp: 1700000000000},
				tagValue{
					name:      "b",
					alias:     2,
					value:     int32(-4),
					timestamp: 1700000000500,
				},
			)
			start(ctx, readConfig(
				ctx, dev,
				tagEntry("plant", "line1", "", "a", first[0]),
				tagEntry("plant", "line1", "", "b", second[0]),
			))
			// Each time commits on its own, so the two channels can fill in any order.
			Eventually(func(g Gomega) {
				g.Expect(stored(ctx, first[0])).
					To(MatchSeriesData(telem.NewSeriesV(1.0)))
				g.Expect(stored(ctx, second[0])).
					To(MatchSeriesData(telem.NewSeriesV[int32](-4)))
			}).Should(Succeed())
			Expect(storedTimes(ctx, first[0])).
				To(Equal([]telem.TimeStamp{1700000000000 * telem.MillisecondTS}))
			Expect(storedTimes(ctx, second[0])).
				To(Equal([]telem.TimeStamp{1700000000500 * telem.MillisecondTS}))
		})

		It("Should read the tags of a device", func(ctx SpecContext) {
			data := createChannels(ctx, telem.Uint8T)
			node.setTags("pump", tagValue{
				name: "running", alias: 3, value: false, timestamp: 1700000000000,
			})
			start(ctx, readConfig(
				ctx, dev, tagEntry("plant", "line1", "pump", "running", data[0]),
			))
			node.data("pump", tagValue{alias: 3, value: true, timestamp: 1700000001000})
			Eventually(func() int64 { return stored(ctx, data[0]).Len() }).
				Should(BeEquivalentTo(2))
			Expect(stored(ctx, data[0])).
				To(MatchSeriesData(telem.NewSeriesV[uint8](0, 1)))
		})

		It("Should write a string tag to a virtual channel", func(ctx SpecContext) {
			ch := createVirtual(ctx, telem.StringT)
			node.setTags("", tagValue{name: "mode", alias: 1, value: "auto"})
			t := start(ctx, readConfig(
				ctx, dev, tagEntry("plant", "line1", "", "mode", ch),
			))
			Consistently(func() status.Variant {
				return taskStatus(ctx, t).Variant
			}, 200*time.Millisecond).Should(Equal(status.VariantSuccess))
		})

		It("Should skip a birth value that the task already wrote",
			func(ctx SpecContext) {
				data := createChannels(ctx, telem.Float64T)
				node.setTags("", tagValue{
					name: "temperature", alias: 1, value: 5.0, timestamp: 1700000000000,
				})
				t := start(ctx, readConfig(
					ctx, dev, tagEntry("plant", "line1", "", "temperature", data[0]),
				))
				Eventually(func() int64 { return stored(ctx, data[0]).Len() }).
					Should(BeEquivalentTo(1))
				before := node.births()
				node.birth()
				Expect(node.births()).To(Equal(before + 1))
				Consistently(func() status.Variant {
					return taskStatus(ctx, t).Variant
				}, 200*time.Millisecond).Should(Equal(status.VariantSuccess))
				Expect(storedTimes(ctx, data[0])).
					To(Equal([]telem.TimeStamp{1700000000 * telem.SecondTS}))
			},
		)
	})

	Describe("Historical values", func() {
		const (
			baseMillis = 1700000000000
			timeout    = 5 * time.Second
		)
		// live returns a value of the temperature tag, value seconds after baseMillis.
		live := func(value float64) tagValue {
			return tagValue{
				name:      "temperature",
				alias:     1,
				value:     value,
				timestamp: baseMillis + uint64(value)*1000,
			}
		}
		past := func(value float64) tagValue {
			v := live(value)
			v.historical = true
			return v
		}
		expectStored := func(ctx context.Context, ch channel.Channel, values ...float64) {
			GinkgoHelper()
			Eventually(func() telem.Series { return stored(ctx, ch) }, timeout).
				Should(MatchSeriesData(telem.NewSeriesV(values...)))
		}
		expectWarning := func(ctx context.Context, t task.Task, description any) {
			GinkgoHelper()
			Eventually(func() task.Status { return taskStatus(ctx, t) }, timeout).
				Should(And(
					HaveField("Variant", status.VariantWarning),
					HaveField("Message", Equal("Failed to read some data")),
					HaveField("Description", description),
				))
		}
		// startTemperature starts a read task that has stored the value 1.
		startTemperature := func(ctx context.Context) (channel.Channel, task.Task) {
			GinkgoHelper()
			data := createChannels(ctx, telem.Float64T)
			node.setTags("", live(1))
			t := start(ctx, readConfig(
				ctx, dev, tagEntry("plant", "line1", "", "temperature", data[0]),
			))
			expectStored(ctx, data[0], 1)
			return data[0], t
		}
		// restartable starts a read task, like startTemperature, and returns a function
		// that runs a command on the task.
		restartable := func(
			ctx context.Context,
		) (channel.Channel, func(command string)) {
			GinkgoHelper()
			data := createChannels(ctx, telem.Float64T)
			node.setTags("", live(1))
			configured := configure(ctx, factory, newTask(
				ctx,
				rackKey,
				mqtt.ReadTaskType,
				readConfig(
					ctx,
					dev,
					tagEntry("plant", "line1", "", "temperature", data[0]),
				),
			))
			exec := func(command string) {
				GinkgoHelper()
				before := node.births()
				Expect(configured.Exec(ctx, task.Command{
					Type: command, Key: command,
				})).To(Succeed())
				if command == "start" {
					Eventually(node.births).Should(BeNumerically(">", before))
				}
			}
			exec("start")
			expectStored(ctx, data[0], 1)
			return data[0], exec
		}

		It("Should write the values that an edge node stored through an outage",
			func(ctx SpecContext) {
				data := createChannels(ctx, telem.Float64T)
				node.setTags("", live(1))
				t := start(ctx, readConfig(
					ctx, dev, tagEntry("plant", "line1", "", "temperature", data[0]),
				))
				expectStored(ctx, data[0], 1)
				node.death()
				node.setTags("", live(4))
				node.birth()
				node.data("", past(2), past(3))
				expectStored(ctx, data[0], 1, 2, 3, 4)
				stamp := func(seconds telem.TimeStamp) telem.TimeStamp {
					return baseMillis*telem.MillisecondTS + seconds*telem.SecondTS
				}
				Expect(storedTimes(ctx, data[0])).To(Equal([]telem.TimeStamp{
					stamp(1), stamp(2), stamp(3), stamp(4),
				}))
				Expect(taskStatus(ctx, t).Variant).To(Equal(status.VariantSuccess))
			},
		)

		It("Should scale the live and the stored values of a tag", func(
			ctx SpecContext,
		) {
			data := createChannels(ctx, telem.Float64T)
			// The scale has a slope of 125.
			key := MustSucceed(scaletestutil.Create(ctx, db, icdSvc.Scales(), ""))
			entry := tagEntry("plant", "line1", "", "temperature", data[0])
			entry["scale"] = key
			node.setTags("", live(1))
			t := start(ctx, readConfig(ctx, dev, entry))
			expectStored(ctx, data[0], 125)
			node.death()
			node.setTags("", live(4))
			node.birth()
			node.data("", past(2), past(3))
			expectStored(ctx, data[0], 125, 250, 375, 500)
			Expect(taskStatus(ctx, t).Variant).To(Equal(status.VariantSuccess))
		})

		DescribeTable("Should write the live and the stored values in one unit",
			func(ctx SpecContext, stated string) {
				data := createChannels(ctx, telem.Float64T)[0]
				setUnit := func(unit string) channel.UnitKey {
					GinkgoHelper()
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						_, err := channelSvc.NewWriter(tx).Apply(
							ctx,
							data.Key(),
							channel.NewSetUnitAction(
								channel.SetUnitPayload{Unit: unit},
							),
						)
						return err
					})).To(Succeed())
					var ch channel.Channel
					Expect(channelSvc.NewRetrieve().
						Where(channel.MatchKeys(data.Key())).
						Entry(&ch).
						Exec(ctx, db)).To(Succeed())
					return ch.Unit
				}
				unitKey := setUnit("bar")
				node.setTags("", live(1))
				start(
					ctx,
					readConfig(
						ctx, dev, tagEntry("plant", "line1", "", "temperature", data),
					),
					task.ChannelSlot{
						Channel: new(data.Key()), Unit: stated, UnitKey: &unitKey,
					},
				)
				expectStored(ctx, data, 1)
				setUnit("kPa")
				expectStored(ctx, data, 100)
				node.death()
				node.setTags("", live(4))
				node.birth()
				node.data("", past(2), past(3))
				expectStored(ctx, data, 100, 200, 300, 400)
			},
			Entry("Should keep the unit that the task states", "bar"),
			Entry("Should keep the unit that the channel had at the start", ""),
		)

		It("Should save the raw readings of the live and the stored values", func(
			ctx SpecContext,
		) {
			chs := createChannels(ctx, telem.Float64T, telem.Float64T)
			data, raw := chs[0], chs[1]
			entry := saving(tagEntry("plant", "line1", "", "temperature", data), raw)
			// The scale has a slope of 125.
			entry["scale"] = MustSucceed(
				scaletestutil.Create(ctx, db, icdSvc.Scales(), ""),
			)
			node.setTags("", live(1))
			t := start(ctx, readConfig(ctx, dev, entry))
			expectStored(ctx, raw, 1)
			node.death()
			node.setTags("", live(4))
			node.birth()
			node.data("", past(2), past(3))
			expectStored(ctx, data, 125, 250, 375, 500)
			expectStored(ctx, raw, 1, 2, 3, 4)
			Expect(storedTimes(ctx, raw)).To(Equal(storedTimes(ctx, data)))
			Expect(taskStatus(ctx, t).Variant).To(Equal(status.VariantSuccess))
		})

		It("Should fill an outage of several tags",
			func(ctx SpecContext) {
				chs := createChannels(
					ctx, telem.Float64T, telem.Float64T, telem.Float64T,
				)
				names := []string{"temperature", "pressure", "flow"}
				entries := make([]map[string]any, len(chs))
				for i, ch := range chs {
					entries[i] = tagEntry("plant", "line1", "", names[i], ch)
				}
				values := func(of func(float64) tagValue, value float64) []tagValue {
					tags := make([]tagValue, len(names))
					for i, name := range names {
						tags[i] = of(value)
						tags[i].name, tags[i].alias = name, uint64(i+1)
					}
					return tags
				}
				node.setTags("", values(live, 1)...)
				t := start(ctx, readConfig(ctx, dev, entries...))
				for _, ch := range chs {
					expectStored(ctx, ch, 1)
				}
				node.death()
				node.setTags("", values(live, 4)...)
				node.birth()
				node.data("", values(past, 2)...)
				node.data("", values(past, 3)...)
				for _, ch := range chs {
					expectStored(ctx, ch, 1, 2, 3, 4)
				}
				Expect(taskStatus(ctx, t).Variant).To(Equal(status.VariantSuccess))
			},
		)

		It("Should fill an outage whose death never arrived", func(ctx SpecContext) {
			data, _ := startTemperature(ctx)
			node.setTags("", live(4))
			node.reconnect()
			node.data("", past(2))
			expectStored(ctx, data, 1, 2, 4)
		})

		It("Should keep the live values that follow a new session",
			func(ctx SpecContext) {
				data, _ := startTemperature(ctx)
				node.death()
				node.setTags("", live(4))
				node.birth()
				node.data("", live(5))
				node.data("", past(2))
				node.data("", live(6))
				expectStored(ctx, data, 1, 2, 4, 5, 6)
			},
		)

		It("Should reject a value inside stored data", func(ctx SpecContext) {
			data, t := startTemperature(ctx)
			node.data("", live(3))
			expectStored(ctx, data, 1, 3)
			node.data("", past(2))
			expectWarning(ctx, t, Equal(
				"Rejected a historical value of tag plant/line1/temperature: "+
					"its timestamp is not inside an outage.",
			))
			Expect(stored(ctx, data)).
				To(MatchSeriesData(telem.NewSeriesV(1.0, 3.0)))
		})

		It("Should not take a rebirth as an outage", func(ctx SpecContext) {
			data, t := startTemperature(ctx)
			node.birth()
			node.data("", past(2))
			expectWarning(ctx, t, Equal(
				"Rejected a historical value of tag plant/line1/temperature: "+
					"its timestamp is not inside an outage.",
			))
			Expect(stored(ctx, data)).To(MatchSeriesData(telem.NewSeriesV(1.0)))
		})

		It("Should write a burst in time order and write each timestamp once",
			func(ctx SpecContext) {
				data, _ := startTemperature(ctx)
				node.death()
				node.setTags("", live(5))
				node.birth()
				node.data("", past(3), past(2))
				node.data("", past(2), past(4))
				expectStored(ctx, data, 1, 2, 3, 4, 5)
			},
		)

		It("Should take an edge node that sends values twice", func(ctx SpecContext) {
			data, t := startTemperature(ctx)
			node.death()
			node.setTags("", live(5))
			node.birth()
			node.data("", past(2), past(3))
			expectStored(ctx, data, 1, 2, 3, 5)
			node.data("", past(3), past(4))
			expectStored(ctx, data, 1, 2, 3, 4, 5)
			expectWarning(ctx, t, Equal(
				"Rejected a historical value of tag plant/line1/temperature: "+
					"its timestamp is not inside an outage.",
			))
		})

		It("Should fill the time around values that it wrote", func(ctx SpecContext) {
			data, t := startTemperature(ctx)
			node.death()
			node.setTags("", live(9))
			node.birth()
			node.data("", past(5))
			expectStored(ctx, data, 1, 5, 9)
			node.data("", past(2))
			expectStored(ctx, data, 1, 2, 5, 9)
			node.data("", past(7))
			expectStored(ctx, data, 1, 2, 5, 7, 9)
			Expect(taskStatus(ctx, t).Variant).To(Equal(status.VariantSuccess))
		})

		It("Should fill each outage of an edge node", func(ctx SpecContext) {
			data, _ := startTemperature(ctx)
			node.death()
			node.setTags("", live(3))
			node.birth()
			expectStored(ctx, data, 1, 3)
			node.death()
			node.setTags("", live(5))
			node.birth()
			expectStored(ctx, data, 1, 3, 5)
			node.data("", past(2), past(4))
			expectStored(ctx, data, 1, 2, 3, 4, 5)
		})

		It("Should fill the outage of a device, and leave its edge node's domains",
			func(ctx SpecContext) {
				data := createChannels(ctx, telem.Float64T)
				speed := func(value float64) tagValue {
					v := live(value)
					v.name = "speed"
					return v
				}
				node.setTags("", live(1))
				node.setTags("pump", speed(1))
				start(ctx, readConfig(
					ctx, dev, tagEntry("plant", "line1", "pump", "speed", data[0]),
				))
				expectStored(ctx, data[0], 1)
				node.deviceDeath("pump")
				node.setTags("pump", speed(4))
				node.birth()
				past := speed(2)
				past.historical = true
				node.data("pump", past)
				expectStored(ctx, data[0], 1, 2, 4)
			},
		)

		It("Should write stored values before the session of a restarted task",
			func(ctx SpecContext) {
				data, exec := restartable(ctx)
				exec("stop")
				node.setTags("", live(4))
				exec("start")
				node.data("", past(2), past(3))
				expectStored(ctx, data, 1, 2, 3, 4)
			},
		)

		It("Should write values that wait for a live value when the task stops",
			func(ctx SpecContext) {
				data, exec := restartable(ctx)
				exec("stop")
				exec("start")
				node.data("", past(2))
				Consistently(
					func() int64 { return stored(ctx, data).Len() },
					time.Second,
				).
					Should(BeEquivalentTo(1))
				exec("stop")
				expectStored(ctx, data, 1, 2)
			},
		)

		// heldWrite runs a factory under stopRun, and has a read task of it hold the
		// value 2 for an open outage, under the claim of another writer. It returns the
		// channel of the value, the writer, and a function that stops the task in a
		// goroutine and returns the channel that closes when the stop returns.
		heldWrite := func(ctx context.Context) (
			data channel.Channel,
			w *framer.Writer,
			stopRun func(),
			stopTask func() <-chan struct{},
		) {
			GinkgoHelper()
			cfg := factoryConfig(mqtt.DefaultFactoryConfig.QueueSize)
			cfg.RebirthInterval = testRebirthInterval
			cfg.BirthGrace = testBirthGrace
			f := MustOpen(mqtt.OpenFactory(cfg))
			stopRun = StartRun(f.Run)
			factory = f
			data, exec := restartable(ctx)
			exec("stop")
			exec("start")
			w = MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
				Keys:           channel.Keys{data.Key()},
				Start:          baseMillis*telem.MillisecondTS + 2*telem.SecondTS,
				Mode:           framer.WriterModePersistOnly,
				ControlSubject: testSubject,
			}))
			node.data("", past(2))
			Consistently(
				func() int64 { return stored(ctx, data).Len() },
				time.Second,
			).
				Should(BeEquivalentTo(1))
			stopTask = func() <-chan struct{} {
				stopped := make(chan struct{})
				go func() {
					defer GinkgoRecover()
					defer close(stopped)
					exec("stop")
				}()
				return stopped
			}
			return data, w, stopRun, stopTask
		}

		It("Should finish a write in progress after the task stops",
			func(ctx SpecContext) {
				data, w, _, stopTask := heldWrite(ctx)
				stopped := stopTask()
				Consistently(stopped, 200*time.Millisecond).ShouldNot(BeClosed())
				Expect(w.Close()).To(Succeed())
				Eventually(stopped).Should(BeClosed())
				expectStored(ctx, data, 1, 2)
			},
		)

		It("Should end a write in progress when Factory.Run ends, and wait for it",
			func(ctx SpecContext) {
				data, w, stopRun, stopTask := heldWrite(ctx)
				defer func() { Expect(w.Close()).To(Succeed()) }()
				stopped := stopTask()
				Consistently(stopped, 200*time.Millisecond).ShouldNot(BeClosed())
				stopRun()
				Eventually(stopped).Should(BeClosed())
				Expect(stored(ctx, data).Len()).To(BeEquivalentTo(1))
			},
		)

		It("Should drop the waiting values of a task that stops after Factory.Run "+
			"returns",
			func(ctx SpecContext) {
				cfg := factoryConfig(mqtt.DefaultFactoryConfig.QueueSize)
				cfg.RebirthInterval = testRebirthInterval
				cfg.BirthGrace = testBirthGrace
				f := MustOpen(mqtt.OpenFactory(cfg))
				stopRun := StartRun(f.Run)
				data := createChannels(ctx, telem.Float64T)
				node.setTags("", live(1))
				t := newTask(ctx, rackKey, mqtt.ReadTaskType, readConfig(
					ctx, dev, tagEntry("plant", "line1", "", "temperature", data[0]),
				))
				configured := configure(ctx, f, t)
				exec := func(command string) {
					GinkgoHelper()
					Expect(configured.Exec(ctx, task.Command{
						Type: command, Key: command,
					})).To(Succeed())
				}
				before := node.births()
				exec("start")
				Eventually(node.births).Should(BeNumerically(">", before))
				expectStored(ctx, data[0], 1)
				exec("stop")
				before = node.births()
				exec("start")
				Eventually(node.births).Should(BeNumerically(">", before))
				node.data("", past(2))
				Consistently(
					func() int64 { return stored(ctx, data[0]).Len() },
					time.Second,
				).
					Should(BeEquivalentTo(1))
				stopRun()
				exec("stop")
				Expect(stored(ctx, data[0]).Len()).To(BeEquivalentTo(1))
				Eventually(func() task.Status { return taskStatus(ctx, t) }).
					Should(HaveField("Description", ContainSubstring(
						"Dropped historical values",
					)))
			},
		)

		It("Should reject a value at or after the live value that ends its outage",
			func(ctx SpecContext) {
				data, exec := restartable(ctx)
				exec("stop")
				exec("start")
				node.data("", past(5), past(2))
				node.data("", live(4))
				expectStored(ctx, data, 1, 2, 4)
			},
		)

		It("Should warn when a write fails, and keep reading", func(ctx SpecContext) {
			data := createChannels(ctx, telem.Float64T)
			node.setTags("", live(1))
			t := start(ctx, readConfig(
				ctx, dev, tagEntry("plant", "line1", "", "temperature", data[0]),
			))
			expectStored(ctx, data[0], 1)
			node.death()
			node.setTags("", live(4))
			node.birth()
			expectStored(ctx, data[0], 1, 4)
			at := baseMillis*telem.MillisecondTS + 2*telem.SecondTS
			w := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
				Keys:           channel.Keys{data[0].Key()},
				Start:          at,
				Mode:           framer.WriterModePersistOnly,
				ControlSubject: testSubject,
			}))
			Expect(w.Write(frame.NewMulti(
				channel.Keys{w.Clocks()[data[0].Key()], data[0].Key()},
				[]telem.Series{telem.NewSeriesV(at), telem.NewSeriesV(9.0)},
			))).To(BeTrue())
			Expect(w.Close()).To(Succeed())
			node.data("", past(2))
			expectWarning(ctx, t, And(
				ContainSubstring(
					"Failed to write historical values of tag plant/line1/temperature",
				),
				ContainSubstring("overlaps with existing data"),
			))
			node.data("", live(5))
			expectStored(ctx, data[0], 1, 9, 4, 5)
		})

		It("Should write a value into the outage of a writer that waits for its clock",
			func(ctx SpecContext) {
				data := createChannels(ctx, telem.Float64T)
				node.setTags("", live(1))
				start(ctx, readConfig(
					ctx, dev, tagEntry("plant", "line1", "", "temperature", data[0]),
				))
				expectStored(ctx, data[0], 1)
				node.death()
				node.setTags("", live(4))
				node.birth()
				expectStored(ctx, data[0], 1, 4)
				w := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
					Keys:           channel.Keys{data[0].Key()},
					Start:          baseMillis*telem.MillisecondTS + 2*telem.SecondTS,
					ControlSubject: testSubject,
				}))
				// The writer waits for its clock, so it claims no time there.
				defer func() { Expect(w.Close()).To(Succeed()) }()
				node.data("", past(3))
				expectStored(ctx, data[0], 1, 3, 4)
			})

		It("Should write a value once a writer leaves its outage",
			func(ctx SpecContext) {
				data := createChannels(ctx, telem.Float64T)
				node.setTags("", live(1))
				t := start(ctx, readConfig(
					ctx, dev, tagEntry("plant", "line1", "", "temperature", data[0]),
				))
				expectStored(ctx, data[0], 1)
				node.death()
				node.setTags("", live(4))
				node.birth()
				expectStored(ctx, data[0], 1, 4)
				w := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
					Keys:           channel.Keys{data[0].Key()},
					Start:          baseMillis*telem.MillisecondTS + 2*telem.SecondTS,
					Mode:           framer.WriterModePersistOnly,
					ControlSubject: testSubject,
				}))
				node.data("", past(2))
				Consistently(
					func() int64 { return stored(ctx, data[0]).Len() },
					time.Second,
				).
					Should(BeEquivalentTo(2))
				Expect(w.Close()).To(Succeed())
				expectStored(ctx, data[0], 1, 2, 4)
				Expect(taskStatus(ctx, t).Variant).To(Equal(status.VariantSuccess))
			},
		)

		// expectDropped starts a task with cfg, and sends a value that it has nowhere
		// to store.
		expectDropped := func(ctx context.Context, cfg msgpack.EncodedJSON) {
			GinkgoHelper()
			node.setTags("", live(1))
			t := start(ctx, cfg)
			node.data("", past(0))
			Consistently(func() status.Variant {
				return taskStatus(ctx, t).Variant
			}, 200*time.Millisecond).Should(Equal(status.VariantSuccess))
		}

		It("Should drop a value of a task that saves no data, with no warning",
			func(ctx SpecContext) {
				data := createChannels(ctx, telem.Float64T)
				cfg := readConfig(
					ctx, dev, tagEntry("plant", "line1", "", "temperature", data[0]),
				)
				cfg["data_saving_disabled"] = true
				expectDropped(ctx, cfg)
				Expect(stored(ctx, data[0]).Len()).To(BeZero())
			},
		)

		It("Should drop a value of a virtual channel, with no warning",
			func(ctx SpecContext) {
				ch := createVirtual(ctx, telem.Float64T)
				expectDropped(ctx, readConfig(
					ctx, dev, tagEntry("plant", "line1", "", "temperature", ch),
				))
			},
		)
	})

	Describe("Session state", func() {
		It(
			"Should ask for a rebirth after a gap in the sequence",
			func(ctx SpecContext) {
				data := createChannels(ctx, telem.Float64T)
				node.setTags("", tagValue{
					name: "temperature", alias: 1, value: 1.0, timestamp: 1700000000000,
				})
				start(ctx, readConfig(
					ctx, dev, tagEntry("plant", "line1", "", "temperature", data[0]),
				))
				before := node.births()
				node.skipSeq()
				node.data("", tagValue{alias: 1, value: 2.0, timestamp: 1700000001000})
				Eventually(node.births).Should(Equal(before + 1))
				// The birth that follows carries the value of the dropped message.
				Eventually(func() int64 { return stored(ctx, data[0]).Len() }).
					Should(BeEquivalentTo(2))
				Expect(stored(ctx, data[0])).
					To(MatchSeriesData(telem.NewSeriesV(1.0, 2.0)))
			},
		)

		DescribeTable("Should warn about an edge node that gives no birth after a "+
			"sequence gap",
			func(ctx SpecContext, device string) {
				data := createChannels(ctx, telem.Float64T)
				node.setTags(device, tagValue{
					name: "temperature", alias: 1, value: 1.0, timestamp: 1700000000000,
				})
				t := start(ctx, readConfig(
					ctx,
					dev,
					tagEntry("plant", "line1", device, "temperature", data[0]),
				))
				Eventually(func() int64 { return stored(ctx, data[0]).Len() }).
					Should(BeEquivalentTo(1))
				node.setSilent(true)
				node.skipSeq()
				node.data(device, tagValue{
					alias: 1, value: 2.0, timestamp: 1700000001000,
				})
				Eventually(func() task.Status { return taskStatus(ctx, t) }).
					WithTimeout(testOfflineTimeout).
					Should(And(
						HaveField("Variant", status.VariantWarning),
						HaveField("Message", Equal("Failed to read some data")),
						HaveField(
							"Description",
							Equal("Edge node plant/line1 is offline."),
						),
					))
			},
			Entry("in a message of the edge node", ""),
			Entry("in a message of a device", "pump"),
		)

		It("Should warn while an edge node is dead", func(ctx SpecContext) {
			data := createChannels(ctx, telem.Float64T)
			node.setTags("", tagValue{
				name: "temperature", alias: 1, value: 1.0, timestamp: 1700000000000,
			})
			t := start(ctx, readConfig(
				ctx, dev, tagEntry("plant", "line1", "", "temperature", data[0]),
			))
			node.death()
			Eventually(func() task.Status { return taskStatus(ctx, t) }).Should(And(
				HaveField("Variant", status.VariantWarning),
				HaveField("Message", Equal("Failed to read some data")),
				HaveField(
					"Description",
					ContainSubstring("Edge node plant/line1 is offline"),
				),
			))
			node.birth()
			Eventually(func() status.Variant { return taskStatus(ctx, t).Variant }).
				Should(Equal(status.VariantSuccess))
		})

		It("Should warn while a device is dead", func(ctx SpecContext) {
			data := createChannels(ctx, telem.Float64T)
			node.setTags("pump", tagValue{
				name: "speed", alias: 1, value: 1.0, timestamp: 1700000000000,
			})
			t := start(ctx, readConfig(
				ctx, dev, tagEntry("plant", "line1", "pump", "speed", data[0]),
			))
			node.deviceDeath("pump")
			Eventually(func() task.Status { return taskStatus(ctx, t) }).Should(And(
				HaveField("Variant", status.VariantWarning),
				HaveField("Message", Equal("Failed to read some data")),
				HaveField(
					"Description",
					ContainSubstring("Device plant/line1/pump is offline"),
				),
			))
			node.birth()
			Eventually(func() status.Variant { return taskStatus(ctx, t).Variant }).
				Should(Equal(status.VariantSuccess))
		})

		It("Should warn about an edge node that gives no birth", func(ctx SpecContext) {
			data := createChannels(ctx, telem.Float64T)
			node.setSilent(true)
			t := newTask(ctx, rackKey, mqtt.ReadTaskType, readConfig(
				ctx, dev, tagEntry("plant", "line1", "", "temperature", data[0]),
			))
			configured := configure(ctx, factory, t)
			Expect(configured.Exec(ctx, task.Command{Type: "start", Key: "start"})).
				To(Succeed())
			Eventually(func() task.Status { return taskStatus(ctx, t) }).
				WithTimeout(testOfflineTimeout).
				Should(And(
					HaveField("Variant", status.VariantWarning),
					HaveField("Message", Equal("Failed to read some data")),
					HaveField(
						"Description",
						ContainSubstring("Edge node plant/line1 is offline"),
					),
				))
		})

		It("Should warn about a device that gives no birth", func(ctx SpecContext) {
			data := createChannels(ctx, telem.Float64T)
			t := start(ctx, readConfig(
				ctx, dev, tagEntry("plant", "line1", "pump", "speed", data[0]),
			))
			Eventually(func() task.Status { return taskStatus(ctx, t) }).
				WithTimeout(testOfflineTimeout).
				Should(And(
					HaveField("Variant", status.VariantWarning),
					HaveField("Message", Equal("Failed to read some data")),
					HaveField(
						"Description",
						Equal("Device plant/line1/pump is offline."),
					),
				))
		})

		It("Should warn about a device that gives no birth after its edge node is "+
			"born again",
			func(ctx SpecContext) {
				data := createChannels(ctx, telem.Float64T)
				node.setTags("pump", tagValue{
					name: "speed", alias: 1, value: 1.0, timestamp: 1700000000000,
				})
				t := start(ctx, readConfig(
					ctx, dev, tagEntry("plant", "line1", "pump", "speed", data[0]),
				))
				Eventually(func() int64 { return stored(ctx, data[0]).Len() }).
					Should(BeEquivalentTo(1))
				node.removeDevice("pump")
				node.death()
				node.birth()
				Eventually(func() task.Status { return taskStatus(ctx, t) }).
					WithTimeout(testOfflineTimeout).
					Should(And(
						HaveField("Variant", status.VariantWarning),
						HaveField("Message", Equal("Failed to read some data")),
						HaveField(
							"Description",
							Equal("Device plant/line1/pump is offline."),
						),
					))
			},
		)

		It("Should warn about a tag that the birth does not declare",
			func(ctx SpecContext) {
				data := createChannels(ctx, telem.Float64T)
				node.setTags("", tagValue{name: "other", alias: 1, value: 1.0})
				t := start(ctx, readConfig(
					ctx, dev, tagEntry("plant", "line1", "", "temperature", data[0]),
				))
				Eventually(func() task.Status { return taskStatus(ctx, t) }).Should(And(
					HaveField("Variant", status.VariantWarning),
					HaveField("Message", Equal("Failed to read some data")),
					HaveField("Description", ContainSubstring(
						"Tag plant/line1/temperature is not in the birth of its edge "+
							"node plant/line1",
					)),
				))
			},
		)

		DescribeTable("Should write a NaN or an infinity of a double tag",
			func(ctx SpecContext, value float64, expected telem.Series) {
				data := createChannels(ctx, expected.DataType)
				node.setTags("", tagValue{
					name:      "temperature",
					alias:     1,
					value:     value,
					timestamp: 1700000000000,
				})
				start(ctx, readConfig(
					ctx, dev, tagEntry("plant", "line1", "", "temperature", data[0]),
				))
				Eventually(func() int64 { return stored(ctx, data[0]).Len() }).
					Should(BeEquivalentTo(1))
				Expect(stored(ctx, data[0])).To(MatchSeriesData(expected))
			},
			Entry("NaN into float64", nan, telem.NewSeriesV(nan)),
			Entry("+Inf into float64", math.Inf(1), telem.NewSeriesV(math.Inf(1))),
			Entry("-Inf into float64", math.Inf(-1), telem.NewSeriesV(math.Inf(-1))),
			Entry("NaN into float32", nan, telem.NewSeriesV(float32(nan))),
			Entry("+Inf into float32",
				math.Inf(1), telem.NewSeriesV(float32(math.Inf(1))),
			),
			Entry("-Inf into float32",
				math.Inf(-1), telem.NewSeriesV(float32(math.Inf(-1))),
			),
		)

		It("Should warn about scaled values that do not fit their channel", func(
			ctx SpecContext,
		) {
			data := createChannels(ctx, telem.Int8T)
			key := MustSucceed(scaletestutil.Create(ctx, db, icdSvc.Scales(), ""))
			entry := tagEntry("plant", "line1", "", "temperature", data[0])
			entry["scale"] = key
			node.setTags("", tagValue{name: "temperature", alias: 1, value: 2.0})
			t := start(ctx, readConfig(ctx, dev, entry))
			Eventually(func() telem.Series { return stored(ctx, data[0]) }).
				Should(MatchSeriesData(telem.NewSeriesV[int8](127)))
			Eventually(func() task.Status { return taskStatus(ctx, t) }).Should(And(
				HaveField("Variant", status.VariantWarning),
				HaveField("Message", Equal("Scaled values do not fit")),
			))
		})

		It("Should stream raw readings to a virtual channel", func(ctx SpecContext) {
			data := createChannels(ctx, telem.Float64T)
			raw := createVirtual(ctx, telem.Float64T)
			frames := stream(ctx, channel.Keys{raw.Key()})
			node.setTags("", tagValue{name: "temperature", alias: 1, value: 1.0})
			start(ctx, readConfig(ctx, dev, saving(
				tagEntry("plant", "line1", "", "temperature", data[0]), raw,
			)))
			got := frames.receive().Get(raw.Key()).Series
			Expect(got).To(HaveLen(1))
			Expect(got[0]).To(MatchSeriesData(telem.NewSeriesV(1.0)))
		})

		It("Should reject a value whose raw reading does not fit its channel", func(
			ctx SpecContext,
		) {
			chs := createChannels(ctx, telem.Float64T, telem.Int8T)
			node.setTags("", tagValue{name: "temperature", alias: 1, value: 300.0})
			t := start(ctx, readConfig(ctx, dev, saving(
				tagEntry("plant", "line1", "", "temperature", chs[0]), chs[1],
			)))
			Eventually(func() task.Status { return taskStatus(ctx, t) }).Should(And(
				HaveField("Variant", status.VariantWarning),
				HaveField("Message", Equal("Failed to read some data")),
				HaveField("Description", ContainSubstring(
					"Rejected a raw reading of tag plant/line1/temperature",
				)),
			))
			Expect(stored(ctx, chs[0]).Len()).To(BeZero())
		})

		It("Should warn about a value that does not fit its channel",
			func(ctx SpecContext) {
				data := createChannels(ctx, telem.Float64T)
				node.setTags("", tagValue{name: "mode", alias: 1, value: "auto"})
				t := start(ctx, readConfig(
					ctx, dev, tagEntry("plant", "line1", "", "mode", data[0]),
				))
				Eventually(func() task.Status { return taskStatus(ctx, t) }).Should(And(
					HaveField("Variant", status.VariantWarning),
					HaveField("Message", Equal("Failed to read some data")),
					HaveField("Description", ContainSubstring(
						"Rejected a value of tag plant/line1/mode",
					)),
				))
			},
		)
	})

	Describe("Configuration errors", func() {
		DescribeTable(
			"Should reject a config that is not valid",
			func(
				ctx SpecContext,
				build func(ctx context.Context) (msgpack.EncodedJSON, string),
			) {
				cfg, message := build(ctx)
				t := newTask(ctx, rackKey, mqtt.ReadTaskType, cfg)
				Expect(factory.ConfigureTask(ctx, t, "configure")).
					Error().To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(message)),
				))
			},
			Entry("an entry with no edge node",
				func(ctx context.Context) (msgpack.EncodedJSON, string) {
					data := createChannels(ctx, telem.Float64T)
					return readConfig(
						ctx, dev, tagEntry("plant", "", "", "temperature", data[0]),
					), "the edge node ID is empty"
				},
			),
			Entry("a group with a topic separator",
				func(ctx context.Context) (msgpack.EncodedJSON, string) {
					data := createChannels(ctx, telem.Float64T)
					return readConfig(
						ctx,
						dev,
						tagEntry("plant/a", "line1", "", "temperature", data[0]),
					), "group ID plant/a must not hold /, +, or #"
				},
			),
			Entry("an entry with no tag",
				func(ctx context.Context) (msgpack.EncodedJSON, string) {
					data := createChannels(ctx, telem.Float64T)
					return readConfig(
							ctx,
							dev,
							tagEntry("plant", "line1", "", "", data[0]),
						),
						"the tag name is empty"
				},
			),
			Entry("a tag that appears two times",
				func(ctx context.Context) (msgpack.EncodedJSON, string) {
					first := createChannels(ctx, telem.Float64T)
					second := createChannels(ctx, telem.Float64T)
					entry := tagEntry("plant", "line1", "", "temperature", second[0])
					entry["key"] = "again"
					return readConfig(
						ctx, dev,
						tagEntry("plant", "line1", "", "temperature", first[0]),
						entry,
					), "tag plant/line1/temperature appears more than once"
				},
			),
			Entry("a json channel as the channel of a tag",
				func(ctx context.Context) (msgpack.EncodedJSON, string) {
					ch := createVirtual(ctx, telem.JSONT)
					return readConfig(
							ctx,
							dev,
							tagEntry("plant", "line1", "", "doc", ch),
						),
						"entries.0.channel: channel " + ch.Name +
							" of data type json cannot take the values of a tag"
				},
			),
			Entry("a channel that does not exist",
				func(ctx context.Context) (msgpack.EncodedJSON, string) {
					entry := tagEntry(
						"plant", "line1", "", "temperature", channel.Channel{},
					)
					entry["channel"] = 999999
					return readConfig(ctx, dev, entry),
						"entries.0.channel: channel 999999 does not exist"
				},
			),
		)
	})
})
