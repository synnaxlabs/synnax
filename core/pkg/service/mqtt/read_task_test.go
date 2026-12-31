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
	"fmt"
	"maps"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
	"uuid"

	paho "github.com/eclipse/paho.mqtt.golang"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	. "github.com/synnaxlabs/alamos/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/driver"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/mqtt"
	mqttbroker "github.com/synnaxlabs/synnax/pkg/service/mqtt/broker"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/payload"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap/zapcore"
)

// field returns the config of one read field, of the kind that ch takes.
func field(key string, ch channel.Channel, pointer string) map[string]any {
	GinkgoHelper()
	return map[string]any{
		"type":    string(MustBeOK(payload.KindOf(ch.DataType))),
		"key":     key,
		"name":    key,
		"channel": ch.Key(),
		"pointer": pointer,
	}
}

// plainEntry returns the config of one plain read entry.
func plainEntry(topic string, fields ...map[string]any) map[string]any {
	list := make([]any, len(fields))
	for i, f := range fields {
		list[i] = f
	}
	return map[string]any{
		"key":    topic,
		"type":   "plain",
		"topic":  topic,
		"fields": list,
	}
}

// timeField returns the config of the field "ts", a time in format that writes no
// channel.
func timeField(format string) map[string]any {
	return map[string]any{
		"type":        string(payload.KindTimestamp),
		"key":         "time",
		"name":        "time",
		"pointer":     "/ts",
		"time_format": format,
	}
}

// timedEntry returns the config of a plain read entry that takes the time of a message
// from its "ts" field, in seconds, and reads fields.
func timedEntry(topic string, fields ...map[string]any) map[string]any {
	entry := plainEntry(
		topic, append([]map[string]any{timeField("unix_sec")}, fields...)...,
	)
	entry["time"] = "time"
	return entry
}

// readConfig returns the config of a read task on dev. A plain entry that holds fields,
// as plainEntry builds it, reads them as the one message of a new ICD.
func readConfig(
	ctx context.Context,
	dev mqttbroker.Broker,
	entries ...map[string]any,
) msgpack.EncodedJSON {
	GinkgoHelper()
	list := make([]any, len(entries))
	for i, e := range entries {
		if _, ok := e["fields"]; ok {
			e = messageEntry(ctx, e)
		}
		list[i] = e
	}
	return msgpack.EncodedJSON{"device": dev.Key, "entries": list}
}

// messageEntry returns entry, as plainEntry builds it, with its fields moved into the
// one message of a new ICD. A field that is disabled or has no channel gets no
// binding.
func messageEntry(ctx context.Context, entry map[string]any) map[string]any {
	GinkgoHelper()
	specs, ok := entry["fields"].([]any)
	Expect(ok).To(BeTrue())
	var (
		fields   = make([]icd.JSONField, len(specs))
		keys     = make(map[string]icd.FieldKey, len(specs))
		bindings = make([]any, 0, len(specs))
	)
	for i, s := range specs {
		spec, ok := s.(map[string]any)
		Expect(ok).To(BeTrue())
		specKey, ok := spec["key"].(string)
		Expect(ok).To(BeTrue())
		key := uuid.New()
		keys[specKey] = key
		f := map[string]any{"key": key, "scale": 1}
		for _, option := range []string{
			"type", "name", "pointer", "states", "time_format",
		} {
			if v, ok := spec[option]; ok {
				f[option] = v
			}
		}
		if v, ok := spec["fill"]; ok {
			f["default"] = v
		}
		Expect(json.Unmarshal(MustSucceed(json.Marshal(f)), &fields[i])).To(Succeed())
		ch, bound := spec["channel"]
		if disabled, ok := spec["disabled"].(bool); bound && (!ok || !disabled) {
			bindings = append(bindings, map[string]any{"field": key, "channel": ch})
		}
	}
	topic, ok := entry["topic"].(string)
	Expect(ok).To(BeTrue())
	m := jsonMessage(
		lo.CoalesceOrEmpty(topic, "Untitled"),
		nil,
		fields...,
	)
	read := map[string]any{"message": m.Key, "bindings": bindings}
	if time, ok := entry["time"].(string); ok && time != "" {
		key, ok := keys[time]
		if !ok {
			key = uuid.New()
		}
		read["time"] = key
	}
	moved := maps.Clone(entry)
	delete(moved, "fields")
	delete(moved, "time")
	moved["icd"] = createICD(ctx, m).Key
	moved["messages"] = []any{read}
	return moved
}

// burstClient publishes a burst of messages to topic as it subscribes to topic, and
// returns from the subscribe once its handler has heard the whole burst. A read task
// reads nothing before its subscribe returns, so the whole burst reaches its queue
// first.
type burstClient struct {
	paho.Client
	broker *testBroker
	topic  string
	burst  int
	// heard counts the messages of topic that the handler has delivered.
	heard atomic.Int64
}

// newBurstFactory returns a factory whose read tasks queue one message, and whose
// clients publish burst messages to topic as they subscribe to it.
func newBurstFactory(b *testBroker, topic string, burst int) driver.Factory {
	GinkgoHelper()
	return runFactory(mqtt.FactoryConfig{
		Brokers:     mqttSvc.Brokers,
		Secret:      secretSvc,
		Certificate: certSvc,
		Channel:     channelSvc,
		Framer:      framerSvc,
		DB:          db, Status: statusSvc, ICD: icdSvc,
		QueueSize:         1,
		ReconnectInterval: testReconnectInterval,
		NewClient: func(opts *paho.ClientOptions) paho.Client {
			c := &burstClient{broker: b, topic: topic, burst: burst}
			deliver := opts.DefaultPublishHandler
			opts.SetDefaultPublishHandler(func(client paho.Client, m paho.Message) {
				deliver(client, m)
				if m.Topic() == topic {
					c.heard.Add(1)
				}
			})
			c.Client = paho.NewClient(opts)
			return c
		},
	})
}

// Subscribe implements paho.Client. It asserts with an offset, not GinkgoHelper: its
// caller is the read task, so the helper would move a failure into connection.go.
func (c *burstClient) Subscribe(
	topic string,
	qos byte,
	callback paho.MessageHandler,
) paho.Token {
	token := c.Client.Subscribe(topic, qos, callback)
	if topic != c.topic {
		return token
	}
	EventuallyWithOffset(0, token.Done()).Should(BeClosed())
	ExpectWithOffset(0, token.Error()).To(Succeed())
	for i := range c.burst {
		c.broker.publish(topic, strconv.Itoa(i), false)
	}
	EventuallyWithOffset(0, c.heard.Load).Should(BeEquivalentTo(c.burst))
	return token
}

var _ = Describe("Read task", func() {
	var (
		broker  *testBroker
		rackKey rack.Key
		dev     mqttbroker.Broker
		factory driver.Factory
	)

	BeforeEach(func(ctx SpecContext) {
		broker = startBroker()
		rackKey = createRack(ctx)
		dev = createBroker(ctx, rackKey, broker.port)
		factory = newFactory(64)
	})

	// run configures and starts t, and waits for its subscriptions. Each run forgets
	// the timestamps of earlier runs.
	run := func(ctx context.Context, t task.Task) driver.Task {
		GinkgoHelper()
		configured := configure(ctx, factory, t)
		Expect(configured.Exec(ctx, task.Command{Type: "start", Key: "start"})).
			To(Succeed())
		Eventually(broker.subscriptions).Should(BeNumerically(">", 0))
		return configured
	}

	// start configures and starts a new read task, and waits for its subscriptions.
	start := func(ctx context.Context, cfg msgpack.EncodedJSON) task.Task {
		GinkgoHelper()
		t := newTask(ctx, rackKey, mqtt.ReadTaskType, cfg)
		run(ctx, t)
		return t
	}

	Describe("Payload conversion", func() {
		It("Should write the fields of a JSON payload with its arrival time",
			func(ctx SpecContext) {
				data := createChannels(ctx, telem.Float64T, telem.Int32T)
				before := telem.Now()
				t := start(ctx, readConfig(ctx, dev, plainEntry(
					"plant/line1",
					field("temperature", data[0], "/temperature"),
					field("count", data[1], "/stats/count"),
				)))
				broker.publish(
					"plant/line1", `{"temperature":23.5,"stats":{"count":7}}`, false,
				)
				Eventually(func() int64 { return stored(ctx, data[0]).Len() }).
					Should(BeEquivalentTo(1))
				Expect(stored(ctx, data[0])).
					To(MatchSeriesData(telem.NewSeriesV(23.5)))
				Expect(stored(ctx, data[1])).
					To(MatchSeriesData(telem.NewSeriesV[int32](7)))
				times := storedTimes(ctx, data[0])
				Expect(times).To(HaveExactElements(And(
					BeNumerically(">=", before), BeNumerically("<=", telem.Now()),
				)))
				Expect(storedTimes(ctx, data[1])).To(Equal(times))
				Expect(taskStatus(ctx, t).Variant).To(Equal(status.VariantSuccess))
			},
		)

		It("Should control its channels as the task", func(ctx SpecContext) {
			data := createChannels(ctx, telem.Float64T)
			t := start(ctx, readConfig(ctx, dev, plainEntry(
				"plant/line1", field("temperature", data[0], "/temperature"),
			)))
			Eventually(framerSvc.ControlStates).Should(ContainElement(SatisfyAll(
				HaveField("Resource", data[0].Key()),
				HaveField("Subject.Name", t.Name),
				HaveField("Subject.Source", framer.SubjectReference(t.ResourceID())),
			)))
		})

		It("Should take the time from the time field, which can write a channel too",
			func(ctx SpecContext) {
				data := createChannels(ctx, telem.Float64T, telem.TimestampT)
				time := field("time", data[1], "/ts")
				time["time_format"] = "unix_ms"
				entry := plainEntry(
					"plant/line2", time, field("pressure", data[0], "/pressure"),
				)
				entry["time"] = "time"
				start(ctx, readConfig(ctx, dev, entry))
				broker.publish("plant/line2", `{"ts":1000,"pressure":1.5}`, false)
				broker.publish("plant/line2", `{"ts":2000,"pressure":2.5}`, false)
				Eventually(func() int64 { return stored(ctx, data[0]).Len() }).
					Should(BeEquivalentTo(2))
				Expect(stored(ctx, data[0])).
					To(MatchSeriesData(telem.NewSeriesV(1.5, 2.5)))
				Expect(stored(ctx, data[1])).
					To(MatchSeriesData(telem.NewSeriesSecondsTSV(1, 2)))
				for _, ch := range data {
					Expect(storedTimes(ctx, ch)).To(Equal([]telem.TimeStamp{
						telem.SecondTS, 2 * telem.SecondTS,
					}))
				}
			},
		)

		It("Should take a bare scalar and a bare word as the whole payload",
			func(ctx SpecContext) {
				number := createChannels(ctx, telem.Float32T)
				state := createChannels(ctx, telem.Uint8T)
				label := field("state", state[0], "")
				label["states"] = createStates(ctx, word{"ON", 1}, word{"OFF", 0})
				start(ctx, readConfig(
					ctx, dev,
					plainEntry("sensors/level", field("level", number[0], "")),
					plainEntry("pumps/1/state", label),
				))
				broker.publish("sensors/level", "23.4", false)
				broker.publish("pumps/1/state", "ON", false)
				Eventually(func() int64 { return stored(ctx, state[0]).Len() }).
					Should(BeEquivalentTo(1))
				Eventually(func() int64 { return stored(ctx, number[0]).Len() }).
					Should(BeEquivalentTo(1))
				Expect(stored(ctx, number[0])).
					To(MatchSeriesData(telem.NewSeriesV[float32](23.4)))
				Expect(stored(ctx, state[0])).
					To(MatchSeriesData(telem.NewSeriesV[uint8](1)))
			},
		)

		It("Should write the fill of a field whose value is absent",
			func(ctx SpecContext) {
				data := createChannels(ctx, telem.Float64T, telem.Int32T)
				count := field("count", data[1], "/count")
				count["fill"] = "-1"
				start(ctx, readConfig(ctx, dev, plainEntry(
					"plant/fill", field("v", data[0], "/v"), count,
				)))
				broker.publish("plant/fill", `{"v": 1}`, false)
				broker.publish("plant/fill", `{"v": 2, "count": null}`, false)
				broker.publish("plant/fill", `{"v": 3, "count": ""}`, false)
				broker.publish("plant/fill", `{"v": 4, "count": 5}`, false)
				Eventually(func() int64 { return stored(ctx, data[1]).Len() }).
					Should(BeEquivalentTo(4))
				Expect(stored(ctx, data[1])).
					To(MatchSeriesData(telem.NewSeriesV[int32](-1, -1, -1, 5)))
			},
		)

		It("Should store a string, and a JSON value as the payload spells it",
			func(ctx SpecContext) {
				data := createChannels(ctx, telem.StringT, telem.JSONT)
				start(ctx, readConfig(ctx, dev, plainEntry(
					"plant/line9",
					field("s", data[0], "/s"),
					field("j", data[1], "/j"),
				)))
				payload := `{"s":"a\nb","j":{ "z": 1.0, "a": [] }}`
				broker.publish("plant/line9", payload, false)
				Eventually(func() int64 { return stored(ctx, data[1]).Len() }).
					Should(BeEquivalentTo(1))
				Expect(string(stored(ctx, data[0]).At(0))).To(Equal("a\nb"))
				Expect(string(stored(ctx, data[1]).At(0))).To(Equal(`{"z":1.0,"a":[]}`))
			},
		)

		It("Should store null and an empty string on JSON, and empty bytes",
			func(ctx SpecContext) {
				data := createChannels(ctx, telem.JSONT, telem.BytesT)
				start(ctx, readConfig(ctx, dev, plainEntry(
					"plant/line11",
					field("j", data[0], "/j"),
					field("b", data[1], "/b"),
				)))
				broker.publish("plant/line11", `{"j":null,"b":""}`, false)
				broker.publish("plant/line11", `{"j":"","b":""}`, false)
				Eventually(func() int64 { return stored(ctx, data[0]).Len() }).
					Should(BeEquivalentTo(2))
				Expect(string(stored(ctx, data[0]).At(0))).To(Equal("null"))
				Expect(string(stored(ctx, data[0]).At(1))).To(Equal(`""`))
				Expect(stored(ctx, data[1]).At(0)).To(BeEmpty())
			},
		)

		It("Should store bytes from base64", func(ctx SpecContext) {
			data := createChannels(ctx, telem.BytesT)
			start(ctx, readConfig(ctx, dev, plainEntry(
				"plant/line10", field("b", data[0], "/b"),
			)))
			broker.publish("plant/line10", `{"b":"AP8/"}`, false)
			Eventually(func() int64 { return stored(ctx, data[0]).Len() }).
				Should(BeEquivalentTo(1))
			Expect(stored(ctx, data[0]).At(0)).To(Equal([]byte{0x00, 0xff, 0x3f}))
		})

		It("Should stream and not store when data saving is disabled",
			func(ctx SpecContext) {
				data := createChannels(ctx, telem.Float64T)
				cfg := readConfig(ctx, dev, plainEntry(
					"plant/line3", field("temperature", data[0], ""),
				))
				cfg["data_saving_disabled"] = true
				streamer := stream(ctx, channel.Keys{data[0].Key()})
				t := start(ctx, cfg)
				broker.publish("plant/line3", "5", false)
				Expect(streamer.receive().Get(data[0].Key()).Series).
					To(HaveExactElements(MatchSeriesData(telem.NewSeriesV(5.0))))
				broker.publish("plant/line3", "not a number", false)
				Eventually(func() status.Variant { return taskStatus(ctx, t).Variant }).
					Should(Equal(status.VariantWarning))
				Expect(stored(ctx, data[0]).Len()).To(BeZero())
			},
		)
	})

	Describe("Rejected messages", func() {
		It("Should warn and write nothing for a payload that lacks a field",
			func(ctx SpecContext) {
				data := createChannels(ctx, telem.Float64T, telem.Float64T)
				t := start(ctx, readConfig(ctx, dev, plainEntry(
					"plant/line4",
					field("a", data[0], "/a"),
					field("b", data[1], "/b"),
				)))
				broker.publish("plant/line4", `{"a":1}`, false)
				Eventually(func(g Gomega) {
					stat := taskStatus(ctx, t)
					g.Expect(stat.Variant).To(Equal(status.VariantWarning))
					g.Expect(stat.Message).To(Equal("Skipped 1 of 1 message"))
					g.Expect(stat.Description).To(Equal(
						"Message on topic plant/line4: field b: no value at /b",
					))
					g.Expect(stat.Details.Data).To(HaveKeyWithValue("stats", SatisfyAll(
						HaveKeyWithValue("read", BeNumerically("==", 1)),
						HaveKeyWithValue("skipped", BeNumerically("==", 1)),
					)))
					g.Expect(stat.Details.Running).To(BeTrue())
				}).Should(Succeed())
				broker.publish("plant/line4", `{"a":1,"b":2}`, false)
				Eventually(func() int64 { return stored(ctx, data[1]).Len() }).
					Should(BeEquivalentTo(1))
				Expect(stored(ctx, data[0]).Len()).To(BeEquivalentTo(1))
			},
		)

		It("Should clear the warning of a skipped message after the skip hold",
			func(ctx SpecContext) {
				factory = newShortHoldFactory()
				data := createChannels(ctx, telem.Float64T)
				t := start(ctx, readConfig(ctx, dev, plainEntry(
					"plant/hold", field("v", data[0], "/v"),
				)))
				broker.publish("plant/hold", `{}`, false)
				Eventually(func() status.Variant { return taskStatus(ctx, t).Variant }).
					Should(Equal(status.VariantWarning))
				broker.publish("plant/hold", `{"v":1}`, false)
				Eventually(func() int64 { return stored(ctx, data[0]).Len() }).
					Should(BeEquivalentTo(1))
				Eventually(func() status.Variant { return taskStatus(ctx, t).Variant }).
					WithTimeout(4 * shortSkipHold).
					Should(Equal(status.VariantSuccess))
			},
		)

		DescribeTable("Should warn and write nothing for a value that does not convert",
			func(ctx SpecContext, dt telem.DataType, payload, message string) {
				data := createChannels(ctx, dt)
				t := start(ctx, readConfig(ctx, dev, plainEntry(
					"plant/convert", field("v", data[0], "/v"),
				)))
				broker.publish("plant/convert", payload, false)
				Eventually(func(g Gomega) {
					stat := taskStatus(ctx, t)
					g.Expect(stat.Variant).To(Equal(status.VariantWarning))
					g.Expect(stat.Description).To(SatisfyAll(
						HavePrefix("Message on topic plant/convert: "),
						ContainSubstring(message),
					))
				}).Should(Succeed())
				Expect(stored(ctx, data[0]).Len()).To(BeZero())
			},
			Entry("a string that holds no number into a number channel", telem.Float64T,
				`{"v":"x"}`, `field v: invalid number "x"`),
			Entry("a repeated member at a field", telem.Float64T, `{"v":1,"v":2}`,
				"duplicate value at /v"),
			Entry("a payload that is not UTF-8", telem.StringT, "\xff",
				`invalid character '\xff' at start of value`),
			Entry("text that is not base64 into a bytes channel", telem.BytesT,
				`{"v":"a*b="}`, "field v: not canonical base64"),
		)

		It("Should reject a timestamp that is not after the last one written",
			func(ctx SpecContext) {
				data := createChannels(ctx, telem.Float64T)
				entry := timedEntry("plant/line5", field("v", data[0], "/v"))
				t := start(ctx, readConfig(ctx, dev, entry))
				broker.publish("plant/line5", `{"ts":10,"v":1}`, false)
				broker.publish("plant/line5", `{"ts":10,"v":2}`, false)
				broker.publish("plant/line5", `{"ts":11,"v":3}`, false)
				Eventually(func() int64 { return stored(ctx, data[0]).Len() }).
					Should(BeEquivalentTo(2))
				Expect(stored(ctx, data[0])).
					To(MatchSeriesData(telem.NewSeriesV[float64](1, 3)))
				Expect(storedTimes(ctx, data[0])).To(Equal([]telem.TimeStamp{
					10 * telem.SecondTS, 11 * telem.SecondTS,
				}))
				Expect(taskStatus(ctx, t).Description).
					To(ContainSubstring(
						"its timestamp is not after the last one written",
					))
			},
		)

		It("Should drop the retained message when the entry ignores it",
			func(ctx SpecContext) {
				data := createChannels(ctx, telem.Float64T)
				broker.publish("plant/line6", "1", true)
				entry := plainEntry("plant/line6", field("v", data[0], ""))
				entry["retained_ignored"] = true
				start(ctx, readConfig(ctx, dev, entry))
				broker.publish("plant/line6", "2", false)
				Eventually(func() int64 { return stored(ctx, data[0]).Len() }).
					Should(BeEquivalentTo(1))
				Expect(stored(ctx, data[0])).
					To(MatchSeriesData(telem.NewSeriesV[float64](2)))
			},
		)

		It("Should skip a retained message that the stored data holds, with no warning",
			func(ctx SpecContext) {
				data := createChannels(ctx, telem.Float64T)
				entry := timedEntry("plant/line7", field("v", data[0], "/v"))
				t := newTask(
					ctx,
					rackKey,
					mqtt.ReadTaskType,
					readConfig(ctx, dev, entry),
				)
				first := run(ctx, t)
				broker.publish("plant/line7", `{"ts":10,"v":1}`, false)
				broker.publish("plant/line7", `{"ts":20,"v":2}`, true)
				Eventually(func() int64 { return stored(ctx, data[0]).Len() }).
					Should(BeEquivalentTo(2))
				Expect(first.Exec(ctx, task.Command{Type: "stop", Key: "stop"})).
					To(Succeed())
				run(ctx, t)
				broker.publish("plant/line7", `{"ts":30,"v":3}`, false)
				Eventually(func() int64 { return stored(ctx, data[0]).Len() }).
					Should(BeEquivalentTo(3))
				Expect(stored(ctx, data[0])).
					To(MatchSeriesData(telem.NewSeriesV[float64](1, 2, 3)))
				Expect(storedTimes(ctx, data[0])).To(Equal([]telem.TimeStamp{
					10 * telem.SecondTS, 20 * telem.SecondTS, 30 * telem.SecondTS,
				}))
				stat := taskStatus(ctx, t)
				Expect(stat.Variant).To(Equal(status.VariantSuccess))
				Expect(stat.Details.Running).To(BeTrue())
			},
		)

		It("Should give every channel the time field, and skip a time that does not "+
			"decode or repeats",
			func(ctx SpecContext) {
				data := createChannels(ctx, telem.Float64T, telem.Float64T)
				t := start(ctx, readConfig(ctx, dev, timedEntry(
					"plant/two",
					field("v", data[0], "/v"),
					field("w", data[1], "/w"),
				)))
				broker.publish("plant/two", `{"ts":10,"v":1,"w":5}`, false)
				broker.publish("plant/two", `{"ts":10,"v":2,"w":6}`, false)
				broker.publish("plant/two", `{"ts":"noon","v":3,"w":7}`, false)
				broker.publish("plant/two", `{"ts":11,"v":4,"w":8}`, false)
				Eventually(func() int64 { return stored(ctx, data[1]).Len() }).
					Should(BeEquivalentTo(2))
				Expect(stored(ctx, data[0])).
					To(MatchSeriesData(telem.NewSeriesV[float64](1, 4)))
				Expect(stored(ctx, data[1])).
					To(MatchSeriesData(telem.NewSeriesV[float64](5, 8)))
				for _, ch := range data {
					Expect(storedTimes(ctx, ch)).To(Equal([]telem.TimeStamp{
						10 * telem.SecondTS, 11 * telem.SecondTS,
					}))
				}
				Expect(taskStatus(ctx, t).Variant).To(Equal(status.VariantWarning))
			},
		)

		It("Should skip a retained message that only a later channel of a message "+
			"holds",
			func(ctx SpecContext) {
				data := createChannels(ctx, telem.Float64T, telem.Float64T)
				kept, added := data[0], data[1]
				stamp := createVirtual(ctx, telem.TimestampT)
				config := func(fields ...map[string]any) msgpack.EncodedJSON {
					GinkgoHelper()
					time := field("time", stamp, "/ts")
					time["time_format"] = "unix_sec"
					entry := plainEntry(
						"plant/line10", append([]map[string]any{time}, fields...)...,
					)
					entry["time"] = "time"
					return readConfig(ctx, dev, entry)
				}
				first := run(ctx, newTask(
					ctx, rackKey, mqtt.ReadTaskType, config(field("v", kept, "/v")),
				))
				broker.publish("plant/line10", `{"ts":20,"v":1,"w":10}`, true)
				Eventually(func() int64 { return stored(ctx, kept).Len() }).
					Should(BeEquivalentTo(1))
				Expect(first.Exec(ctx, task.Command{Type: "stop", Key: "stop"})).
					To(Succeed())
				t := start(
					ctx, config(field("w", added, "/w"), field("v", kept, "/v")),
				)
				broker.publish("plant/line10", `{"ts":30,"v":2,"w":20}`, false)
				Eventually(func() int64 { return stored(ctx, added).Len() }).
					Should(BeEquivalentTo(1))
				Expect(stored(ctx, kept)).
					To(MatchSeriesData(telem.NewSeriesV[float64](1, 2)))
				Expect(stored(ctx, added)).To(MatchSeriesData(telem.NewSeriesV(20.0)))
				Expect(taskStatus(ctx, t).Variant).To(Equal(status.VariantSuccess))
			},
		)

		It("Should skip a retained message that the stored data holds when another "+
			"topic has none",
			func(ctx SpecContext) {
				data := createChannels(ctx, telem.Float64T, telem.Float64T)
				t := newTask(ctx, rackKey, mqtt.ReadTaskType, readConfig(
					ctx, dev,
					timedEntry("plant/line8", field("v", data[0], "/v")),
					timedEntry("plant/line9", field("v", data[1], "/v")),
				))
				first := run(ctx, t)
				broker.publish("plant/line8", `{"ts":10,"v":1}`, false)
				broker.publish("plant/line8", `{"ts":20,"v":2}`, true)
				Eventually(func() int64 { return stored(ctx, data[0]).Len() }).
					Should(BeEquivalentTo(2))
				Expect(first.Exec(ctx, task.Command{Type: "stop", Key: "stop"})).
					To(Succeed())
				run(ctx, t)
				broker.publish("plant/line8", `{"ts":30,"v":3}`, false)
				Eventually(func() int64 { return stored(ctx, data[0]).Len() }).
					Should(BeEquivalentTo(3))
				Expect(stored(ctx, data[0])).
					To(MatchSeriesData(telem.NewSeriesV[float64](1, 2, 3)))
				Expect(taskStatus(ctx, t).Variant).To(Equal(status.VariantSuccess))
			},
		)
	})

	Describe("Batching", func() {
		It("Should write the messages that wait on the queue in one frame",
			func(ctx SpecContext) {
				const topics = 50
				var (
					channels = make([]channel.Channel, topics)
					keys     = make(channel.Keys, topics)
					entries  = make([]map[string]any, topics)
				)
				for i := range topics {
					channels[i] = createVirtual(ctx, telem.Int64T)
					keys[i] = channels[i].Key()
					topic := "plant/batch/" + strconv.Itoa(i)
					entries[i] = plainEntry(topic, field("v", channels[i], ""))
					broker.publish(topic, strconv.Itoa(i), true)
				}
				streamer := stream(ctx, keys)
				start(ctx, readConfig(ctx, dev, entries...))
				var frames, samples int
				for samples < topics {
					for series := range streamer.receive().Series() {
						samples += int(series.Len())
					}
					frames++
				}
				Expect(samples).To(Equal(topics))
				Expect(frames).To(BeNumerically("<", topics/2))
			},
		)
	})

	Describe("Overload", func() {
		It("Should drop the oldest messages of a full queue and warn",
			func(ctx SpecContext) {
				const burst = 500
				factory = newBurstFactory(broker, "plant/burst", burst)
				data := createChannels(ctx, telem.Int64T)
				t := start(ctx, readConfig(ctx, dev, plainEntry(
					"plant/burst", field("v", data[0], ""),
				)))
				Eventually(func(g Gomega) {
					stat := taskStatus(ctx, t)
					g.Expect(stat.Variant).To(Equal(status.VariantWarning))
					g.Expect(stat.Message).To(Equal("Failed to read some data"))
					g.Expect(stat.Description).To(Equal(
						"messages arrive faster than the task can write them, and " +
							"the oldest are dropped",
					))
					g.Expect(stat.Details.Running).To(BeTrue())
				}).Should(Succeed())
				// The whole burst reached the queue before the first read, so only the
				// newest message survives.
				Eventually(func() telem.Series { return stored(ctx, data[0]) }).
					Should(MatchSeriesData(telem.NewSeriesV[int64](burst - 1)))
			},
		)
	})

	Describe("Connection", func() {
		It("Should start and stop tasks of two brokers at the same time",
			func(ctx SpecContext) {
				other := startBroker()
				otherDev := createBroker(ctx, rackKey, other.port)
				ch := createVirtual(ctx, telem.Float64T)
				tasks := []driver.Task{
					configure(
						ctx,
						factory,
						newTask(ctx, rackKey, mqtt.ReadTaskType, readConfig(
							ctx, dev, plainEntry("plant/a", field("v", ch, "")),
						)),
					),
					configure(
						ctx,
						factory,
						newTask(ctx, rackKey, mqtt.ReadTaskType, readConfig(
							ctx, otherDev, plainEntry("plant/b", field("v", ch, "")),
						)),
					),
				}
				var wg sync.WaitGroup
				for _, t := range tasks {
					wg.Go(func() {
						defer GinkgoRecover()
						for range 5 {
							Expect(
								t.Exec(ctx, task.Command{Type: "start", Key: "start"}),
							).
								To(Succeed())
							Expect(
								t.Exec(ctx, task.Command{Type: "stop", Key: "stop"}),
							).
								To(Succeed())
						}
					})
				}
				wg.Wait()
				Eventually(broker.clientCount).Should(BeZero())
				Eventually(other.clientCount).Should(BeZero())
			},
		)

		It("Should share one connection between the tasks of a broker",
			func(ctx SpecContext) {
				a := createChannels(ctx, telem.Float64T)
				b := createChannels(ctx, telem.Float64T)
				start(
					ctx,
					readConfig(ctx, dev, plainEntry("shared/a", field("a", a[0], ""))),
				)
				start(
					ctx,
					readConfig(ctx, dev, plainEntry("shared/b", field("b", b[0], ""))),
				)
				Eventually(broker.subscriptions).
					Should(Equal(2))
				Expect(broker.clientCount()).To(Equal(1))
				broker.publish("shared/a", "1", false)
				broker.publish("shared/b", "2", false)
				Eventually(func() int64 { return stored(ctx, a[0]).Len() }).
					Should(BeEquivalentTo(1))
				Eventually(func() int64 { return stored(ctx, b[0]).Len() }).
					Should(BeEquivalentTo(1))
			},
		)

		It("Should warn while the broker is down and read again when it returns",
			func(ctx SpecContext) {
				data := createChannels(ctx, telem.Float64T)
				t := start(ctx, readConfig(ctx, dev, plainEntry(
					"plant/line7", field("v", data[0], ""),
				)))
				broker.refusing.Store(true)
				broker.dropClients()
				Eventually(func(g Gomega) {
					stat := taskStatus(ctx, t)
					g.Expect(stat.Variant).To(Equal(status.VariantWarning))
					g.Expect(stat.Message).To(Equal("Failed to read data"))
					g.Expect(stat.Description).To(Equal("broker is not connected"))
					g.Expect(stat.Details.Running).To(BeTrue())
				}, 5*time.Second).Should(Succeed())
				broker.refusing.Store(false)
				Eventually(
					func() status.Variant { return taskStatus(ctx, t).Variant },
					10*time.Second,
				).
					Should(Equal(status.VariantSuccess))
				Eventually(
					broker.subscriptions,
					5*time.Second,
				).
					Should(Equal(1))
				broker.publish("plant/line7", "9", false)
				Eventually(func() int64 { return stored(ctx, data[0]).Len() }).
					Should(BeEquivalentTo(1))
			},
		)

		It(
			"Should start with a warning when the broker is down",
			func(ctx SpecContext) {
				data := createChannels(ctx, telem.Float64T)
				broker.refusing.Store(true)
				t := newTask(
					ctx,
					rackKey,
					mqtt.ReadTaskType,
					readConfig(ctx, dev, plainEntry(
						"plant/line8", field("v", data[0], ""),
					)),
				)
				configured := configure(ctx, factory, t)
				Expect(configured.Exec(ctx, task.Command{Type: "start", Key: "start"})).
					To(Succeed())
				Eventually(func(g Gomega) {
					stat := taskStatus(ctx, t)
					g.Expect(stat.Variant).To(Equal(status.VariantWarning))
					g.Expect(stat.Message).To(Equal("Failed to read data"))
					g.Expect(stat.Description).To(Equal("broker is not connected"))
					g.Expect(stat.Details.Running).To(BeTrue())
				}).Should(Succeed())
				broker.refusing.Store(false)
				Eventually(
					func() status.Variant { return taskStatus(ctx, t).Variant },
					10*time.Second,
				).
					Should(Equal(status.VariantSuccess))
				Eventually(
					broker.subscriptions,
					5*time.Second,
				).
					Should(Equal(1))
				broker.publish("plant/line8", "4", false)
				Eventually(func() int64 { return stored(ctx, data[0]).Len() }).
					Should(BeEquivalentTo(1))
			},
		)

		// expectReads checks that t runs and reads topic into ch.
		expectReads := func(
			ctx context.Context,
			t task.Task,
			topic string,
			ch channel.Channel,
		) {
			GinkgoHelper()
			Expect(taskStatus(ctx, t).Details.Running).To(BeTrue())
			Eventually(broker.subscriptions).Should(Equal(1))
			broker.publish(topic, "5", false)
			// A task that saw the connection down waits 1 s before it reads again.
			Eventually(func() int64 { return stored(ctx, ch).Len() }, 5*time.Second).
				Should(BeEquivalentTo(1))
		}

		DescribeTable(
			"Should start when the connection closes under its subscribe",
			func(ctx SpecContext, queued bool, closeConn func(context.Context)) {
				data := createChannels(ctx, telem.Float64T)
				held := newHeldCall(subscribeLine, queued)
				t := newTask(
					ctx,
					rackKey,
					mqtt.ReadTaskType,
					readConfig(ctx, dev, plainEntry(
						"plant/line10", field("v", data[0], ""),
					)),
				)
				configured := configure(ctx, held.factory(), t)
				started := make(chan error, 1)
				go func() {
					started <- configured.Exec(
						ctx, task.Command{Type: "start", Key: "start"},
					)
				}()
				held.closeUnder(func() {
					closeConn(ctx)
					// The next client connects once the old one is gone.
					Eventually(broker.connectedIDs).Should(HaveLen(2))
				})
				Eventually(started).Should(Receive(BeNil()))
				expectReads(ctx, t, "plant/line10", data[0])
				// The client blocks a queued subscribe for its write timeout.
				Eventually(held.returned, 2*heldCallTimeout).Should(BeClosed())
			},
			Entry("for an edit of the broker", false, func(ctx context.Context) {
				editBroker(ctx, dev, "client_id", "line-10")
			}),
			Entry("for a dropped connection", false, func(context.Context) {
				broker.dropClients()
			}),
			Entry(
				"for an edit that blocks the client",
				true,
				func(ctx context.Context) {
					editBroker(ctx, dev, "client_id", "line-10")
				},
			),
			Entry("for a drop that blocks the client", true, func(context.Context) {
				broker.dropClients()
			}),
		)

		DescribeTable(
			"Should stop when the connection closes under its unsubscribe",
			func(ctx SpecContext, queued bool, closeConn func(context.Context)) {
				data := createChannels(ctx, telem.Float64T, telem.Float64T)
				held := newHeldCall(unsubscribeLine, queued)
				ins, logs := ObservedInstrumentation(zapcore.WarnLevel)
				held.ins = ins
				factory = held.factory()
				kept := start(ctx, readConfig(ctx, dev, plainEntry(
					"plant/kept", field("v", data[0], ""),
				)))
				stopping := run(ctx, newTask(
					ctx,
					rackKey,
					mqtt.ReadTaskType,
					readConfig(ctx, dev, plainEntry(
						"plant/stopped", field("v", data[1], ""),
					)),
				))
				stopped := make(chan error, 1)
				go func() {
					stopped <- stopping.Exec(
						ctx, task.Command{Type: "stop", Key: "stop"},
					)
				}()
				held.closeUnder(func() {
					closeConn(ctx)
					// The next client connects while the old one still blocks.
					Eventually(broker.connectedIDs).Should(HaveLen(2))
				})
				Eventually(stopped).Should(Receive(BeNil()))
				expectReads(ctx, kept, "plant/kept", data[0])
				Expect(logs.FilterMessage("failed to unsubscribe").All()).To(BeEmpty())
				// The client blocks a queued unsubscribe for its write timeout.
				Eventually(held.returned, 2*heldCallTimeout).Should(BeClosed())
			},
			Entry("for an edit of the broker", false, func(ctx context.Context) {
				editBroker(ctx, dev, "client_id", "line-13")
			}),
			Entry("for a dropped connection", false, func(context.Context) {
				broker.dropClients()
			}),
			Entry(
				"for an edit that blocks the client",
				true,
				func(ctx context.Context) {
					editBroker(ctx, dev, "client_id", "line-13")
				},
			),
			Entry("for a drop that blocks the client", true, func(context.Context) {
				broker.dropClients()
			}),
		)

		It("Should start when the network breaks as it writes the subscribe",
			func(ctx SpecContext) {
				data := createChannels(ctx, telem.Float64T)
				t := newTask(
					ctx,
					rackKey,
					mqtt.ReadTaskType,
					readConfig(ctx, dev, plainEntry(
						"plant/line11", field("v", data[0], ""),
					)),
				)
				configured := configure(ctx, brokenSubscribeFactory(), t)
				Expect(configured.Exec(ctx, task.Command{Type: "start", Key: "start"})).
					To(Succeed())
				expectReads(ctx, t, "plant/line11", data[0])
			},
		)

		It("Should fail to start at once when the client refuses a topic",
			func(ctx SpecContext) {
				ch := createVirtual(ctx, telem.Float64T)
				t := newTask(
					ctx,
					rackKey,
					mqtt.ReadTaskType,
					readConfig(ctx, dev, plainEntry(
						"plant/\x00", field("v", ch, ""),
					)),
				)
				configured := configure(ctx, factory, t)
				started := make(chan error, 1)
				go func() {
					started <- configured.Exec(
						ctx, task.Command{Type: "start", Key: "start"},
					)
				}()
				Eventually(started).Should(Receive(BeNil()))
				stat := taskStatus(ctx, t)
				Expect(stat.Message).To(Equal("Failed to start task"))
				Expect(stat.Description).To(ContainSubstring("null character"))
			},
		)

		DescribeTable(
			"Should fail to start when the broker does not answer a subscribe",
			func(
				ctx SpecContext,
				operationTimeout, startTimeout time.Duration,
				description string,
			) {
				stall := &subscribeStall{operationTimeout: operationTimeout}
				ch := createVirtual(ctx, telem.Float64T)
				t := newTask(
					ctx,
					rackKey,
					mqtt.ReadTaskType,
					readConfig(ctx, dev, plainEntry(
						"plant/line12", field("v", ch, ""),
					)),
				)
				configured := configure(ctx, stall.factory(), t)
				startCtx, cancel := context.WithTimeout(ctx, startTimeout)
				defer cancel()
				Expect(configured.Exec(
					startCtx, task.Command{Type: "start", Key: "start"},
				)).To(Succeed())
				stat := taskStatus(ctx, t)
				Expect(stat.Message).To(Equal("Failed to start task"))
				Expect(stat.Description).To(ContainSubstring(description))
			},
			Entry(
				"until the timeout",
				200*time.Millisecond, time.Minute, "timed out waiting for the broker",
			),
			Entry(
				"until the start is cancelled",
				time.Minute, 200*time.Millisecond, "context deadline exceeded",
			),
		)

		It("Should fail to start when the broker refuses a topic",
			func(ctx SpecContext) {
				data := createChannels(ctx, telem.Float64T)
				broker.refuseTopics("plant/denied")
				t := newTask(
					ctx,
					rackKey,
					mqtt.ReadTaskType,
					readConfig(ctx, dev, plainEntry(
						"plant/denied", field("v", data[0], ""),
					)),
				)
				configured := configure(ctx, factory, t)
				Expect(configured.Exec(ctx, task.Command{Type: "start", Key: "start"})).
					To(Succeed())
				stat := taskStatus(ctx, t)
				Expect(stat.Variant).To(Equal(status.VariantError))
				Expect(stat.Message).To(Equal("Failed to start task"))
				Expect(stat.Description).To(ContainSubstring(
					"the broker refused the subscription to plant/denied",
				))
				Expect(stat.Details.Cmd).To(Equal("start"))
			},
		)

		It("Should warn when the broker refuses a topic after it reconnects",
			func(ctx SpecContext) {
				data := createChannels(ctx, telem.Float64T)
				t := start(ctx, readConfig(ctx, dev, plainEntry(
					"plant/line9", field("v", data[0], ""),
				)))
				broker.refuseTopics("plant/line9")
				broker.dropClients()
				Eventually(func(g Gomega) {
					stat := taskStatus(ctx, t)
					g.Expect(stat.Variant).To(Equal(status.VariantWarning))
					g.Expect(stat.Message).To(Equal("Failed to read data"))
					g.Expect(stat.Description).To(Equal(
						"the broker refused the subscription to plant/line9",
					))
					g.Expect(stat.Details.Running).To(BeTrue())
				}, 10*time.Second).Should(Succeed())
			},
		)
	})

	Describe("Configuration errors", func() {
		expectRejected := func(
			ctx context.Context,
			cfg msgpack.EncodedJSON,
			message string,
		) {
			GinkgoHelper()
			t := newTask(ctx, rackKey, mqtt.ReadTaskType, cfg)
			Expect(factory.ConfigureTask(ctx, t, "cmd-1")).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(message)),
			))
			stat := taskStatus(ctx, t)
			Expect(stat.Variant).To(Equal(status.VariantError))
			Expect(stat.Message).To(Equal("Failed to configure task"))
			Expect(stat.Description).To(containSubstringFold(message))
			Expect(stat.Details.Cmd).To(Equal("cmd-1"))
		}

		DescribeTable(
			"Should reject a config that is not valid",
			func(
				ctx SpecContext,
				build func(ctx context.Context) (msgpack.EncodedJSON, string),
			) {
				cfg, message := build(ctx)
				expectRejected(ctx, cfg, message)
			},
			Entry("no broker", func(context.Context) (msgpack.EncodedJSON, string) {
				return msgpack.EncodedJSON{}, "a broker is required"
			}),
			Entry("a broker that does not exist",
				func(context.Context) (msgpack.EncodedJSON, string) {
					missing := uuid.New()
					return msgpack.EncodedJSON{"device": missing},
						"device: broker " + missing.String() + " does not exist"
				},
			),
			Entry("a broker on another rack",
				func(ctx context.Context) (msgpack.EncodedJSON, string) {
					other := createBroker(ctx, createRack(ctx), 0)
					return msgpack.EncodedJSON{"device": other.Key},
						"device: broker " + other.Name + " is on another rack"
				},
			),
			Entry("no enabled entries",
				func(ctx context.Context) (msgpack.EncodedJSON, string) {
					data := createChannels(ctx, telem.Float64T)
					entry := plainEntry("plant/x", field("v", data[0], ""))
					entry["disabled"] = true
					return readConfig(ctx, dev, entry),
						"the task has no enabled entries"
				},
			),
			Entry("a null entry", func(context.Context) (msgpack.EncodedJSON, string) {
				return msgpack.EncodedJSON{"device": dev.Key, "entries": []any{nil}},
					"the entry is null"
			}),
			Entry("a topic with a wildcard",
				func(ctx context.Context) (msgpack.EncodedJSON, string) {
					data := createChannels(ctx, telem.Float64T)
					return readConfig(
						ctx, dev, plainEntry("plant/+/temp", field("v", data[0], "")),
					), "topic plant/+/temp: must not hold the wildcards + or #"
				},
			),
			Entry("an unknown QoS",
				func(ctx context.Context) (msgpack.EncodedJSON, string) {
					data := createChannels(ctx, telem.Float64T)
					entry := plainEntry("plant/x", field("v", data[0], ""))
					entry["qos"] = "bogus"
					return readConfig(ctx, dev, entry), `unknown QoS "bogus"`
				},
			),
			Entry("a topic that appears two times",
				func(ctx context.Context) (msgpack.EncodedJSON, string) {
					a := createChannels(ctx, telem.Float64T)
					b := createChannels(ctx, telem.Float64T)
					return readConfig(
						ctx, dev,
						plainEntry("plant/x", field("a", a[0], "/a")),
						plainEntry("plant/x", field("b", b[0], "/b")),
					), "topic plant/x appears more than once"
				},
			),
			Entry("a channel that does not exist",
				func(ctx context.Context) (msgpack.EncodedJSON, string) {
					missing := map[string]any{
						"type":    "float",
						"key":     "v",
						"name":    "v",
						"channel": 4000000,
						"pointer": "",
					}
					return readConfig(ctx, dev, plainEntry("plant/x", missing)),
						"channel 4000000 does not exist"
				},
			),
			Entry("an entry value that does not fit the channel",
				func(ctx context.Context) (msgpack.EncodedJSON, string) {
					data := createChannels(ctx, telem.Int8T)
					f := field("v", data[0], "")
					f["states"] = createStates(ctx, word{"BIG", 200})
					return readConfig(ctx, dev, plainEntry("plant/x", f)),
						`field v: enum label "BIG": 200 is out of range for int8`
				},
			),
			Entry("a kind that the channel does not take",
				func(ctx context.Context) (msgpack.EncodedJSON, string) {
					data := createChannels(ctx, telem.Int8T)
					f := field("v", data[0], "")
					f["type"] = "float"
					return readConfig(ctx, dev, plainEntry("plant/x", f)),
						fmt.Sprintf(
							"field v of kind float cannot read into channel %s of "+
								"data type int8",
							data[0].Handle,
						)
				},
			),
			Entry("two topics that write to one channel",
				func(ctx context.Context) (msgpack.EncodedJSON, string) {
					data := createChannels(ctx, telem.Float64T)
					return readConfig(
							ctx, dev,
							plainEntry("plant/x", field("v", data[0], "")),
							plainEntry("plant/y", field("v", data[0], "")),
						), fmt.Sprintf(
							`field v of message plant/x (topic "plant/x") and field v `+
								`of message plant/y (topic "plant/y") both use `+
								"channel %s. Give each its own channel",
							data[0].Handle,
						)
				},
			),
			Entry("a time field that does not exist",
				func(ctx context.Context) (msgpack.EncodedJSON, string) {
					data := createChannels(ctx, telem.Float64T)
					entry := plainEntry("plant/x", field("v", data[0], "/v"))
					entry["time"] = "time"
					return readConfig(ctx, dev, entry),
						"does not exist in message plant/x"
				},
			),
			Entry("two fields on one channel",
				func(ctx context.Context) (msgpack.EncodedJSON, string) {
					data := createChannels(ctx, telem.Float64T)
					return readConfig(ctx, dev, plainEntry(
							"plant/x",
							field("v", data[0], "/v"),
							field("again", data[0], "/v"),
						)), fmt.Sprintf(
							`field v of message plant/x (topic "plant/x") and field `+
								`again of message plant/x (topic "plant/x") both use `+
								"channel %s. Give each its own channel",
							data[0].Handle,
						)
				},
			),
			Entry("an invalid JSON Pointer",
				func(ctx context.Context) (msgpack.EncodedJSON, string) {
					data := createChannels(ctx, telem.Float64T)
					return readConfig(
						ctx,
						dev,
						plainEntry("plant/x", field("v", data[0], "no-slash")),
					), `field v: json pointer "no-slash" must be empty or start with "/"`
				},
			),
		)

		It("Should not handle a task type of another integration",
			func(ctx SpecContext) {
				t := newTask(ctx, rackKey, "opc_read", msgpack.EncodedJSON{})
				Expect(factory.ConfigureTask(ctx, t, "cmd-1")).Error().
					To(MatchError(driver.ErrTaskNotHandled))
			},
		)
	})

	Describe("Auto start", func() {
		It("Should start a task that is configured to start", func(ctx SpecContext) {
			data := createChannels(ctx, telem.Float64T)
			cfg := readConfig(
				ctx,
				dev,
				plainEntry("plant/auto", field("v", data[0], "")),
			)
			cfg["auto_start"] = true
			t := newTask(ctx, rackKey, mqtt.ReadTaskType, cfg)
			configured := MustSucceed(factory.ConfigureTask(ctx, t, driver.NoCommand))
			DeferCleanup(
				func(ctx SpecContext) { Expect(configured.Stop(ctx)).To(Succeed()) },
			)
			StartRun(configured.Run)
			Expect(taskStatus(ctx, t).Details.Running).To(BeTrue())
		})

		It("Should leave the start to the start command of a deploy", func(
			ctx SpecContext,
		) {
			data := createChannels(ctx, telem.Float64T)
			cfg := readConfig(
				ctx,
				dev,
				plainEntry("plant/auto", field("v", data[0], "")),
			)
			cfg["auto_start"] = true
			t := newTask(ctx, rackKey, mqtt.ReadTaskType, cfg)
			configure(ctx, factory, t)
			Expect(taskStatus(ctx, t).Details.Running).To(BeFalse())
		})

		It("Should report a task that fails to start at boot",
			func(ctx SpecContext) {
				data := createChannels(ctx, telem.Float64T)
				broker.refuseTopics("plant/denied")
				cfg := readConfig(
					ctx,
					dev,
					plainEntry("plant/denied", field("v", data[0], "")),
				)
				cfg["auto_start"] = true
				t := newTask(ctx, rackKey, mqtt.ReadTaskType, cfg)
				Expect(factory.ConfigureTask(ctx, t, driver.NoCommand)).Error().To(
					MatchError(
						ContainSubstring("refused the subscription to plant/denied"),
					),
				)
				stat := taskStatus(ctx, t)
				Expect(stat.Variant).To(Equal(status.VariantError))
				Expect(stat.Message).To(Equal("Failed to start task"))
				Expect(stat.Details.Running).To(BeFalse())
			},
		)
	})
})
