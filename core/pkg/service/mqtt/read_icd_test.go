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
	"fmt"
	"strconv"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/driver"
	"github.com/synnaxlabs/synnax/pkg/service/enumeration"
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
	"github.com/synnaxlabs/x/validate"
)

// jsonField returns a JSON field of an ICD message.
func jsonField(name, pointer string, v icd.JSONFieldVariant) icd.JSONField {
	base := icd.JSONBaseField{Key: uuid.New(), Name: name, Scale: 1, Pointer: pointer}
	f := icd.JSONField{Variant: v}
	f.SetBase(base)
	return f
}

func jsonMessage(
	name string,
	match *icd.JSONMatch,
	fields ...icd.JSONField,
) icd.Message {
	return icd.Message{
		Key:  uuid.New(),
		Name: name,
		Payload: icd.Payload{
			Variant: icd.JSONPayload{Match: match, Fields: fields},
		},
	}
}

func createICD(ctx context.Context, messages ...icd.Message) icd.ICD {
	GinkgoHelper()
	ic := icd.ICD{Name: "Plant", Messages: messages}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return icdSvc.NewWriter(tx).Create(ctx, &ic)
	})).To(Succeed())
	return ic
}

// word is a word of a field and the value of its entry.
type word struct {
	text  string
	value float64
}

// createStates creates an enumeration with an entry for each of words, and returns
// states that link it with words in order.
func createStates(ctx context.Context, words ...word) icd.States {
	GinkgoHelper()
	en := []enumeration.Enumeration{{Name: "States"}}
	st := icd.States{Words: make([]icd.Word, len(words))}
	for i, w := range words {
		key := strconv.Itoa(i)
		en[0].Entries = append(
			en[0].Entries,
			enumeration.Entry{Key: key, Value: w.value, Name: w.text},
		)
		st.Words[i] = icd.Word{Text: w.text, Entry: key}
	}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return enumerationSvc.NewWriter(tx).CreateMany(ctx, en)
	})).To(Succeed())
	st.Enumeration = en[0].Key
	return st
}

// jsonFields returns the fields of m, which must have a JSON payload.
func jsonFields(m icd.Message) []icd.JSONField {
	GinkgoHelper()
	p, ok := m.Payload.Variant.(icd.JSONPayload)
	Expect(ok).To(BeTrue())
	return p.Fields
}

func fieldKey(m icd.Message, i int) icd.FieldKey {
	GinkgoHelper()
	return jsonFields(m)[i].Base().Key
}

// binding returns the config that writes field i of m to ch.
func binding(m icd.Message, i int, ch channel.Channel) map[string]any {
	return map[string]any{"field": fieldKey(m, i), "channel": ch.Key()}
}

// icdEntry returns the config of a plain read entry that reads messages of ic.
func icdEntry(topic string, ic icd.ICD, messages ...map[string]any) map[string]any {
	list := make([]any, len(messages))
	for i, m := range messages {
		list[i] = m
	}
	return map[string]any{
		"key":      topic,
		"type":     "plain",
		"topic":    topic,
		"icd":      ic.Key,
		"messages": list,
	}
}

// readMessage returns the config that reads m through bindings.
func readMessage(m icd.Message, bindings ...map[string]any) map[string]any {
	list := make([]any, len(bindings))
	for i, b := range bindings {
		list[i] = b
	}
	return map[string]any{"message": m.Key, "bindings": list}
}

// lineMessage returns a text message whose lines are L and then the float field level.
func lineMessage() (icd.Message, icd.FieldKey) {
	level := icd.TextField{Variant: icd.DelimitedTextField{
		TextBaseField: icd.TextBaseField{
			BaseField: icd.BaseField{Key: uuid.New(), Name: "level", Scale: 1},
		},
		Position: 1,
	}}
	return icd.Message{
		Key:  uuid.New(),
		Name: "Line",
		Payload: icd.Payload{Variant: icd.TextPayload{
			Delimiter: ",", Prefix: "L", Fields: []icd.TextField{level},
		}},
	}, level.Base().Key
}

// fieldBinding returns the config that writes the field key to ch.
func fieldBinding(key icd.FieldKey, ch channel.Channel) map[string]any {
	return map[string]any{"field": key, "channel": ch.Key()}
}

var _ = Describe("Read task ICD messages", func() {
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

	start := func(ctx context.Context, cfg msgpack.EncodedJSON) task.Task {
		GinkgoHelper()
		t := newTask(ctx, rackKey, mqtt.ReadTaskType, cfg)
		configured := configure(ctx, factory, t)
		Expect(configured.Exec(ctx, task.Command{Type: "start", Key: "start"})).
			To(Succeed())
		Eventually(broker.subscriptions).Should(BeNumerically(">", 0))
		return t
	}

	It("Should write the fields of a message with its arrival time",
		func(ctx SpecContext) {
			m := jsonMessage("Status", nil,
				jsonField("temp", "/temp", icd.FloatJSONField{}),
				jsonField("state", "/state", icd.StringJSONField{}),
			)
			ic := createICD(ctx, m)
			idx, data := createIndexed(ctx, telem.Float64T, telem.StringT)
			before := telem.Now()
			t := start(ctx, readConfig(ctx, dev, icdEntry(
				"plant/status", ic,
				readMessage(m, binding(m, 0, data[0]), binding(m, 1, data[1])),
			)))
			broker.publish("plant/status", `{"temp":21.5,"state":"run"}`, false)
			Eventually(func() int64 { return stored(ctx, data[0]).Len() }).
				Should(BeEquivalentTo(1))
			Expect(stored(ctx, data[0])).
				To(MatchSeriesData(telem.NewSeriesV(21.5)))
			Expect(stored(ctx, data[1])).
				To(MatchSeriesData(telem.NewSeriesV("run")))
			stamp := stored(ctx, idx).ValueAt[telem.TimeStamp](0)
			Expect(stamp).To(BeNumerically(">=", before))
			Expect(taskStatus(ctx, t).Variant).To(Equal(status.VariantSuccess))
		},
	)

	It("Should read each document as the message whose match rule it meets",
		func(ctx SpecContext) {
			statusMsg := jsonMessage(
				"Status",
				&icd.JSONMatch{
					Variant: icd.StringJSONMatch{Pointer: "/type", Value: "s"},
				},
				jsonField("ts", "/ts", icd.TimestampJSONField{
					TimeFormat: payload.TimeFormatUnixSec,
				}),
				jsonField("temp", "/temp", icd.FloatJSONField{}),
			)
			event := jsonMessage(
				"Event",
				&icd.JSONMatch{
					Variant: icd.StringJSONMatch{Pointer: "/type", Value: "e"},
				},
				jsonField("ts", "/ts", icd.TimestampJSONField{
					TimeFormat: payload.TimeFormatUnixSec,
				}),
				jsonField("code", "/code", icd.FloatJSONField{}),
			)
			ic := createICD(ctx, statusMsg, event)
			statusIdx, statusData := createIndexed(ctx, telem.Float64T)
			eventIdx, eventData := createIndexed(ctx, telem.Float64T)
			statusTime, eventTime := fieldKey(statusMsg, 0), fieldKey(event, 0)
			statusRead := readMessage(
				statusMsg,
				binding(statusMsg, 0, statusIdx),
				binding(statusMsg, 1, statusData[0]),
			)
			statusRead["time"] = statusTime
			eventRead := readMessage(
				event, binding(event, 0, eventIdx), binding(event, 1, eventData[0]),
			)
			eventRead["time"] = eventTime
			start(
				ctx,
				readConfig(ctx, dev, icdEntry("plant/all", ic, statusRead, eventRead)),
			)
			broker.publish("plant/all", `{"type":"s","ts":1,"temp":20}`, false)
			broker.publish("plant/all", `{"type":"e","ts":2,"code":7}`, false)
			Eventually(func() int64 { return stored(ctx, eventData[0]).Len() }).
				Should(BeEquivalentTo(1))
			Expect(stored(ctx, statusData[0])).
				To(MatchSeriesData(telem.NewSeriesV(20.0)))
			Expect(stored(ctx, eventData[0])).
				To(MatchSeriesData(telem.NewSeriesV(7.0)))
			Expect(stored(ctx, statusIdx)).
				To(MatchSeriesData(telem.NewSeriesV(telem.SecondTS)))
			Expect(stored(ctx, eventIdx)).
				To(MatchSeriesData(telem.NewSeriesV(2 * telem.SecondTS)))
		},
	)

	It("Should write the messages of one topic on their own indexes in one frame",
		func(ctx SpecContext) {
			factory = newFactory(1024)
			match := func(value string) *icd.JSONMatch {
				return &icd.JSONMatch{
					Variant: icd.StringJSONMatch{Pointer: "/type", Value: value},
				}
			}
			statusMsg := jsonMessage(
				"Status", match("s"), jsonField("temp", "/v", icd.FloatJSONField{}),
			)
			event := jsonMessage(
				"Event", match("e"), jsonField("code", "/v", icd.FloatJSONField{}),
			)
			ic := createICD(ctx, statusMsg, event)
			statusIdx, statusData := createIndexed(ctx, telem.Float64T)
			eventIdx, eventData := createIndexed(ctx, telem.Float64T)
			streamer := stream(
				ctx,
				channel.Keys{statusData[0].Key(), eventData[0].Key()},
			)
			t := start(ctx, readConfig(ctx, dev, icdEntry(
				"plant/all", ic,
				readMessage(statusMsg, binding(statusMsg, 0, statusData[0])),
				readMessage(event, binding(event, 0, eventData[0])),
			)))
			const documents = 200
			for i := range documents {
				broker.publish(
					"plant/all",
					fmt.Sprintf(`{"type":%q,"v":%d}`, []string{"s", "e"}[i%2], i),
					false,
				)
			}
			var samples, mixed int
			for samples < documents {
				fr := streamer.receive()
				statusLen := fr.Get(statusData[0].Key()).Len()
				eventLen := fr.Get(eventData[0].Key()).Len()
				if statusLen > 0 && eventLen > 0 {
					mixed++
				}
				samples += int(statusLen + eventLen)
			}
			Expect(mixed).To(BeNumerically(">", 0))
			for _, ch := range []channel.Channel{
				statusIdx, statusData[0], eventIdx, eventData[0],
			} {
				Expect(stored(ctx, ch).Len()).To(BeEquivalentTo(documents / 2))
			}
			Expect(taskStatus(ctx, t).Variant).To(Equal(status.VariantSuccess))
		},
	)

	// twoIndexes returns a message whose time field ts stamps temp, and whose field
	// level is on a second index channel, and the config that reads it on plant/status.
	twoIndexes := func(ctx context.Context) (
		cfg msgpack.EncodedJSON,
		stamped, temp, arrived, level channel.Channel,
	) {
		GinkgoHelper()
		m := jsonMessage("Status", nil,
			jsonField("ts", "/ts", icd.TimestampJSONField{
				TimeFormat: payload.TimeFormatUnixSec,
			}),
			jsonField("temp", "/temp", icd.FloatJSONField{}),
			jsonField("level", "/level", icd.FloatJSONField{}),
		)
		ic := createICD(ctx, m)
		stamped, temps := createIndexed(ctx, telem.Float64T)
		arrived, levels := createIndexed(ctx, telem.Float64T)
		read := readMessage(
			m,
			binding(m, 0, stamped),
			binding(m, 1, temps[0]),
			binding(m, 2, levels[0]),
		)
		read["time"] = fieldKey(m, 0)
		cfg = readConfig(ctx, dev, icdEntry("plant/status", ic, read))
		return cfg, stamped, temps[0], arrived, levels[0]
	}

	It("Should write a message whose channels are on two index channels",
		func(ctx SpecContext) {
			cfg, stamped, temp, arrived, level := twoIndexes(ctx)
			before := telem.Now()
			start(ctx, cfg)
			broker.publish("plant/status", `{"ts":1,"temp":20,"level":2.5}`, false)
			Eventually(func() int64 { return stored(ctx, level).Len() }).
				Should(BeEquivalentTo(1))
			// The two index channels commit apart.
			Eventually(func() int64 { return stored(ctx, temp).Len() }).
				Should(BeEquivalentTo(1))
			Expect(stored(ctx, temp)).To(MatchSeriesData(telem.NewSeriesV(20.0)))
			Expect(stored(ctx, stamped)).
				To(MatchSeriesData(telem.NewSeriesV(telem.SecondTS)))
			Expect(stored(ctx, level)).To(MatchSeriesData(telem.NewSeriesV(2.5)))
			Expect(stored(ctx, arrived).ValueAt[telem.TimeStamp](0)).
				To(BeNumerically(">=", before))
		},
	)

	It("Should stamp both index channels with a time field that writes no channel",
		func(ctx SpecContext) {
			m := jsonMessage("Status", nil,
				jsonField("ts", "/ts", icd.TimestampJSONField{
					TimeFormat: payload.TimeFormatUnixSec,
				}),
				jsonField("temp", "/temp", icd.FloatJSONField{}),
				jsonField("level", "/level", icd.FloatJSONField{}),
			)
			ic := createICD(ctx, m)
			first, temps := createIndexed(ctx, telem.Float64T)
			second, levels := createIndexed(ctx, telem.Float64T)
			read := readMessage(m, binding(m, 1, temps[0]), binding(m, 2, levels[0]))
			read["time"] = fieldKey(m, 0)
			start(ctx, readConfig(ctx, dev, icdEntry("plant/status", ic, read)))
			broker.publish("plant/status", `{"ts":1,"temp":20,"level":2.5}`, false)
			for _, idx := range []channel.Channel{first, second} {
				Eventually(func() int64 { return stored(ctx, idx).Len() }).
					Should(BeEquivalentTo(1))
				Expect(stored(ctx, idx)).
					To(MatchSeriesData(telem.NewSeriesV(telem.SecondTS)))
			}
		},
	)

	It("Should use a field's default when a document has no value",
		func(ctx SpecContext) {
			fallback := payload.Float(-1)
			m := jsonMessage("Status", nil,
				jsonField("temp", "/temp", icd.FloatJSONField{Default: &fallback}),
			)
			ic := createICD(ctx, m)
			_, data := createIndexed(ctx, telem.Float64T)
			start(ctx, readConfig(ctx, dev, icdEntry(
				"plant/status", ic, readMessage(m, binding(m, 0, data[0])),
			)))
			broker.publish("plant/status", `{}`, false)
			Eventually(func() int64 { return stored(ctx, data[0]).Len() }).
				Should(BeEquivalentTo(1))
			Expect(stored(ctx, data[0])).
				To(MatchSeriesData(telem.NewSeriesV(-1.0)))
		},
	)

	It("Should write the fields of a text message", func(ctx SpecContext) {
		m, level := lineMessage()
		ic := createICD(ctx, m)
		_, data := createIndexed(ctx, telem.Float64T)
		start(ctx, readConfig(ctx, dev, icdEntry(
			"plant/line", ic, readMessage(m, fieldBinding(level, data[0])),
		)))
		broker.publish("plant/line", "L,2.5", false)
		Eventually(func() int64 { return stored(ctx, data[0]).Len() }).
			Should(BeEquivalentTo(1))
		Expect(stored(ctx, data[0])).To(MatchSeriesData(telem.NewSeriesV(2.5)))
	})

	It("Should write the fields of a binary message", func(ctx SpecContext) {
		flow := icd.BinaryField{Variant: icd.UnsignedBinaryField{
			BinaryBaseField: icd.BinaryBaseField{
				BaseField: icd.BaseField{Key: uuid.New(), Name: "flow", Scale: 1},
				BitLength: 16,
				ByteOrder: icd.ByteOrderLittleEndian,
			},
		}}
		m := icd.Message{
			Key:  uuid.New(),
			Name: "Frame",
			Payload: icd.Payload{Variant: icd.BinaryPayload{
				Fields: []icd.BinaryField{flow},
			}},
		}
		ic := createICD(ctx, m)
		_, data := createIndexed(ctx, telem.Uint16T)
		start(ctx, readConfig(ctx, dev, icdEntry(
			"plant/frame", ic, readMessage(m, fieldBinding(flow.Base().Key, data[0])),
		)))
		broker.publish("plant/frame", "\x10\x01", false)
		Eventually(func() int64 { return stored(ctx, data[0]).Len() }).
			Should(BeEquivalentTo(1))
		Expect(stored(ctx, data[0])).
			To(MatchSeriesData(telem.NewSeriesV[uint16](272)))
	})

	Describe("Rejected messages", func() {
		warned := func(ctx context.Context, t task.Task, description string) {
			GinkgoHelper()
			Eventually(func(g Gomega) {
				stat := taskStatus(ctx, t)
				g.Expect(stat.Variant).To(Equal(status.VariantWarning))
				g.Expect(stat.Message).To(Equal("Skipped 1 of 1 message"))
				g.Expect(stat.Description).To(Equal(description))
				g.Expect(stat.Details.Running).To(BeTrue())
			}).Should(Succeed())
		}

		It("Should warn and write nothing for a document that matches no message",
			func(ctx SpecContext) {
				m := jsonMessage(
					"Status",
					&icd.JSONMatch{
						Variant: icd.StringJSONMatch{Pointer: "/type", Value: "s"},
					},
					jsonField("temp", "/temp", icd.FloatJSONField{}),
				)
				ic := createICD(ctx, m)
				_, data := createIndexed(ctx, telem.Float64T)
				t := start(ctx, readConfig(ctx, dev, icdEntry(
					"plant/status", ic, readMessage(m, binding(m, 0, data[0])),
				)))
				broker.publish("plant/status", `{"type":"e","temp":1}`, false)
				warned(ctx, t,
					"Message on topic plant/status: the payload matches no message",
				)
				broker.publish("plant/status", `{"type":"s","temp":2}`, false)
				Eventually(func() int64 { return stored(ctx, data[0]).Len() }).
					Should(BeEquivalentTo(1))
				Expect(stored(ctx, data[0])).
					To(MatchSeriesData(telem.NewSeriesV(2.0)))
			},
		)

		It("Should still write the other index channel of a field that does not decode",
			func(ctx SpecContext) {
				cfg, stamped, temp, arrived, level := twoIndexes(ctx)
				t := start(ctx, cfg)
				broker.publish(
					"plant/status", `{"ts":1,"temp":"hot","level":2.5}`, false,
				)
				Eventually(func() int64 { return stored(ctx, level).Len() }).
					Should(BeEquivalentTo(1))
				warned(ctx, t, "Message on topic plant/status: field temp: "+
					`invalid number "hot": validation error`,
				)
				Expect(stored(ctx, level)).
					To(MatchSeriesData(telem.NewSeriesV(2.5)))
				Expect(stored(ctx, arrived).Len()).To(BeEquivalentTo(1))
				Expect(stored(ctx, temp).Len()).To(BeZero())
				Expect(stored(ctx, stamped).Len()).To(BeZero())
			},
		)

		It("Should write nothing of a message whose timestamp is not after the last",
			func(ctx SpecContext) {
				cfg, stamped, temp, arrived, level := twoIndexes(ctx)
				t := start(ctx, cfg)
				// A QoS 1 redelivery repeats the message.
				broker.publish("plant/status", `{"ts":2,"temp":20,"level":2.5}`, false)
				broker.publish("plant/status", `{"ts":2,"temp":20,"level":2.5}`, false)
				Eventually(func(g Gomega) {
					stat := taskStatus(ctx, t)
					g.Expect(stat.Message).To(Equal("Skipped 1 of 2 messages"))
					g.Expect(stat.Description).To(Equal(
						"Message on topic plant/status: its timestamp is not after " +
							"the last one written",
					))
				}).Should(Succeed())
				// The writer stores in order, so a repeat would land before this one.
				broker.publish("plant/status", `{"ts":3,"temp":21,"level":3.5}`, false)
				Eventually(func(g Gomega) {
					g.Expect(stored(ctx, level)).
						To(MatchSeriesData(telem.NewSeriesV(2.5, 3.5)))
				}).Should(Succeed())
				Eventually(func(g Gomega) {
					g.Expect(stored(ctx, temp)).
						To(MatchSeriesData(telem.NewSeriesV(20.0, 21.0)))
				}).Should(Succeed())
				Eventually(func(g Gomega) {
					g.Expect(stored(ctx, stamped)).To(MatchSeriesData(
						telem.NewSeriesV(2*telem.SecondTS, 3*telem.SecondTS),
					))
				}).Should(Succeed())
				Eventually(func() int64 { return stored(ctx, arrived).Len() }).
					Should(BeEquivalentTo(2))
			},
		)

		It("Should name a text field that does not decode", func(ctx SpecContext) {
			m, level := lineMessage()
			ic := createICD(ctx, m)
			_, data := createIndexed(ctx, telem.Float64T)
			t := start(ctx, readConfig(ctx, dev, icdEntry(
				"plant/line", ic, readMessage(m, fieldBinding(level, data[0])),
			)))
			broker.publish("plant/line", "L,high", false)
			warned(ctx, t, "Message on topic plant/line: field level: "+
				`invalid number "high": validation error`,
			)
			Expect(stored(ctx, data[0]).Len()).To(BeZero())
		})

		It("Should warn and write nothing for a value that does not decode",
			func(ctx SpecContext) {
				m := jsonMessage("Status", nil,
					jsonField("temp", "/temp", icd.FloatJSONField{}),
				)
				ic := createICD(ctx, m)
				_, data := createIndexed(ctx, telem.Float64T)
				t := start(ctx, readConfig(ctx, dev, icdEntry(
					"plant/status", ic, readMessage(m, binding(m, 0, data[0])),
				)))
				broker.publish("plant/status", `{"temp":"hot"}`, false)
				warned(ctx, t, "Message on topic plant/status: field temp: "+
					`invalid number "hot": validation error`,
				)
				Expect(stored(ctx, data[0]).Len()).To(BeZero())
			},
		)
	})

	Describe("Configure", func() {
		configureErr := func(ctx context.Context, cfg msgpack.EncodedJSON) error {
			t := newTask(ctx, rackKey, mqtt.ReadTaskType, cfg)
			_, err := factory.ConfigureTask(ctx, t, "configure")
			return err
		}

		// format is an ICD of a Status message with a timestamp and two floats and an
		// Event message with one float, and channels on three indexes to bind them to.
		type format struct {
			m, n       icd.Message
			ic         icd.ICD
			idx, other channel.Channel
			data       []channel.Channel
		}

		createFormat := func(ctx context.Context) format {
			m := jsonMessage("Status", nil,
				jsonField("ts", "/ts", icd.TimestampJSONField{
					TimeFormat: payload.TimeFormatUnixSec,
				}),
				jsonField("temp", "/temp", icd.FloatJSONField{}),
				jsonField("pressure", "/pressure", icd.FloatJSONField{}),
			)
			n := jsonMessage(
				"Event",
				&icd.JSONMatch{
					Variant: icd.StringJSONMatch{Pointer: "/type", Value: "event"},
				},
				jsonField("code", "/code", icd.FloatJSONField{}),
			)
			idx, data := createIndexed(ctx, telem.Float64T, telem.Float64T)
			_, other := createIndexed(ctx, telem.Float64T)
			return format{
				m:     m,
				n:     n,
				ic:    createICD(ctx, m, n),
				idx:   idx,
				other: other[0],
				data:  data,
			}
		}

		type entries = func(f format) []map[string]any

		// status reads the message of f on plant/status.
		status := func(f format, read map[string]any) []map[string]any {
			return []map[string]any{icdEntry("plant/status", f.ic, read)}
		}

		DescribeTable("Should reject an invalid entry",
			func(ctx SpecContext, build entries, msg string) {
				cfg := readConfig(ctx, dev, build(createFormat(ctx))...)
				Expect(configureErr(ctx, cfg)).To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(msg)),
				))
			},
			Entry("a topic with a wildcard", func(f format) []map[string]any {
				read := readMessage(f.m, binding(f.m, 1, f.data[0]))
				return []map[string]any{icdEntry("plant/+", f.ic, read)}
			}, "must not hold the wildcards + or #"),
			Entry("a topic that reads no message", func(f format) []map[string]any {
				return []map[string]any{icdEntry("plant/status", f.ic)}
			}, `entries.0: topic "plant/status": reads no messages`),
			Entry("a message that the ICD lacks", func(f format) []map[string]any {
				other := jsonMessage(
					"Other", nil, jsonField("v", "/v", icd.FloatJSONField{}),
				)
				return status(f, readMessage(other, binding(other, 0, f.data[0])))
			}, `topic "plant/status": the ICD Plant does not have the message`),
			Entry("a message that binds no field", func(f format) []map[string]any {
				return status(f, readMessage(f.m))
			}, `entries.0.messages.0: the task reads no fields of message "Status"`),
			Entry("a channel that does not exist", func(f format) []map[string]any {
				missing := map[string]any{"field": fieldKey(f.m, 1), "channel": 1 << 30}
				return status(f, readMessage(f.m, missing))
			}, "entries.0.messages.0.bindings.0.channel: channel 1073741824 does not "+
				"exist"),
			Entry("only disabled entries", func(f format) []map[string]any {
				list := status(f, readMessage(f.m, binding(f.m, 1, f.data[0])))
				list[0]["disabled"] = true
				return list
			}, "the task has no enabled entries"),
			Entry("a topic read twice", func(f format) []map[string]any {
				second := icdEntry(
					"plant/status", f.ic, readMessage(f.m, binding(f.m, 2, f.other)),
				)
				second["key"] = "second"
				return append(
					status(f, readMessage(f.m, binding(f.m, 1, f.data[0]))), second,
				)
			}, "topic plant/status appears more than once"),
		)

		It("Should reject two topics on one channel", func(ctx SpecContext) {
			f := createFormat(ctx)
			read := readMessage(f.m, binding(f.m, 1, f.data[0]))
			cfg := readConfig(
				ctx, dev,
				icdEntry("plant/a", f.ic, read), icdEntry("plant/b", f.ic, read),
			)
			Expect(configureErr(ctx, cfg)).To(MatchError(ContainSubstring(fmt.Sprintf(
				"entries.1.messages.0.bindings.0.channel: channel %d is also written "+
					"by entries.0.messages.0.bindings.0.channel",
				f.data[0].Key(),
			))))
		})

		It("Should save two messages on one index, then refuse to configure them",
			func(ctx SpecContext) {
				f := createFormat(ctx)
				t := task.Task{
					Name: "Plant",
					Type: mqtt.ReadTaskType,
					Rack: new(rackKey),
					Config: readConfig(ctx, dev, icdEntry(
						"plant/status", f.ic,
						readMessage(f.m, binding(f.m, 1, f.data[0])),
						readMessage(f.n, binding(f.n, 0, f.data[1])),
					)),
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return taskSvc.NewWriter(tx).Create(ctx, &t)
				})).To(Succeed())
				DeferCleanup(func(ctx SpecContext) {
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return taskSvc.NewWriter(tx).Delete(ctx, t.Key, true)
					})).To(Succeed())
				})
				Expect(
					factory.ConfigureTask(ctx, t, "configure"),
				).Error().
					To(MatchError(
						ContainSubstring(fmt.Sprintf(
							"entries.0.messages.1: channel %d is also written by "+
								"entries.0.messages.0",
							f.idx.Key(),
						)),
					))
			},
		)

		It("Should reject an ICD that does not exist", func(ctx SpecContext) {
			m := jsonMessage("Status", nil, jsonField("t", "/t", icd.FloatJSONField{}))
			_, data := createIndexed(ctx, telem.Float64T)
			missing := icd.ICD{Key: uuid.New()}
			entry := icdEntry(
				"plant/status", missing, readMessage(m, binding(m, 0, data[0])),
			)
			Expect(configureErr(ctx, readConfig(ctx, dev, entry))).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(
					"entries.0.icd: ICD %s does not exist", missing.Key,
				)),
			))
		})

		It("Should reject a field whose kind does not convert to its channel",
			func(ctx SpecContext) {
				m := jsonMessage("Status", nil,
					jsonField("state", "/state", icd.StringJSONField{}),
				)
				ic := createICD(ctx, m)
				_, data := createIndexed(ctx, telem.Float64T)
				entry := icdEntry(
					"plant/status", ic, readMessage(m, binding(m, 0, data[0])),
				)
				Expect(configureErr(ctx, readConfig(ctx, dev, entry))).To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(fmt.Sprintf(
						"field state of kind string cannot read into channel %s of "+
							"data type float64",
						data[0].Name,
					))),
				))
			},
		)
	})
})
