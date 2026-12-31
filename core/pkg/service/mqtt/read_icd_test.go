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
	"slices"
	"strconv"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/driver"
	"github.com/synnaxlabs/synnax/pkg/service/enumeration"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	icdtestutil "github.com/synnaxlabs/synnax/pkg/service/icd/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/mqtt"
	mqttbroker "github.com/synnaxlabs/synnax/pkg/service/mqtt/broker"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	scaletestutil "github.com/synnaxlabs/synnax/pkg/service/scale/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/payload"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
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
	ic := icd.ICD{Name: uuid.New().String(), Messages: messages}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return icdtestutil.Create(ctx, tx, icdSvc, &ic)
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
	en := []enumeration.Enumeration{{Name: uuid.New().String()}}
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

	It("Should scale a field, and warn of what its channel does not hold",
		func(ctx SpecContext) {
			m := jsonMessage("Status", nil,
				jsonField("temp", "/temp", icd.FloatJSONField{}),
				jsonField("level", "/level", icd.FloatJSONField{}),
			)
			ic := createICD(ctx, m)
			data := createChannels(ctx, telem.Float64T, telem.Int8T)
			// The scale has a slope of 125.
			key := MustSucceed(scaletestutil.Create(ctx, db, icdSvc.Scales(), ""))
			scaled := func(i int) map[string]any {
				b := binding(m, i, data[i])
				b["scale"] = key
				return b
			}
			t := start(ctx, readConfig(ctx, dev, icdEntry(
				"plant/status", ic, readMessage(m, scaled(0), scaled(1)),
			)))
			expectWarning := func(message string) {
				GinkgoHelper()
				Eventually(func() task.Status { return taskStatus(ctx, t) }).Should(And(
					HaveField("Variant", status.VariantWarning),
					HaveField("Message", Equal(message)),
					HaveField("Description", ContainSubstring(
						"channel %s (int8)", data[1].Name,
					)),
				))
			}
			expectWarning("Scaled values lose their fraction")
			broker.publish("plant/status", `{"temp":0.5,"level":0.5}`, false)
			Eventually(func() int64 { return stored(ctx, data[1]).Len() }).
				Should(BeEquivalentTo(1))
			broker.publish("plant/status", `{"temp":2,"level":2}`, false)
			Eventually(func() telem.Series { return stored(ctx, data[0]) }).
				Should(MatchSeriesData(telem.NewSeriesV(62.5, 250)))
			Eventually(func() telem.Series { return stored(ctx, data[1]) }).
				Should(MatchSeriesData(telem.NewSeriesV[int8](62, 127)))
			expectWarning("Scaled values do not fit")
		},
	)

	It("Should write the fields of a message with its arrival time",
		func(ctx SpecContext) {
			m := jsonMessage("Status", nil,
				jsonField("temp", "/temp", icd.FloatJSONField{}),
				jsonField("state", "/state", icd.StringJSONField{}),
			)
			ic := createICD(ctx, m)
			data := createChannels(ctx, telem.Float64T, telem.StringT)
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
			Expect(storedTimes(ctx, data[0])).
				To(HaveExactElements(BeNumerically(">=", before)))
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
			data := createChannels(ctx, telem.Float64T, telem.Float64T)
			temp, code := data[0], data[1]
			statusRead := readMessage(statusMsg, binding(statusMsg, 1, temp))
			statusRead["time"] = fieldKey(statusMsg, 0)
			eventRead := readMessage(event, binding(event, 1, code))
			eventRead["time"] = fieldKey(event, 0)
			start(
				ctx,
				readConfig(ctx, dev, icdEntry("plant/all", ic, statusRead, eventRead)),
			)
			broker.publish("plant/all", `{"type":"s","ts":1,"temp":20}`, false)
			broker.publish("plant/all", `{"type":"e","ts":2,"code":7}`, false)
			Eventually(func() int64 { return stored(ctx, code).Len() }).
				Should(BeEquivalentTo(1))
			// The times of the two messages commit apart.
			Eventually(func() int64 { return stored(ctx, temp).Len() }).
				Should(BeEquivalentTo(1))
			Expect(stored(ctx, temp)).To(MatchSeriesData(telem.NewSeriesV(20.0)))
			Expect(stored(ctx, code)).To(MatchSeriesData(telem.NewSeriesV(7.0)))
			Expect(storedTimes(ctx, temp)).
				To(Equal([]telem.TimeStamp{telem.SecondTS}))
			Expect(storedTimes(ctx, code)).
				To(Equal([]telem.TimeStamp{2 * telem.SecondTS}))
		},
	)

	It("Should write the messages of one topic with their own times in one frame",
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
			data := createChannels(ctx, telem.Float64T, telem.Float64T)
			temp, code := data[0], data[1]
			streamer := stream(ctx, channel.KeysFromChannels(data))
			t := start(ctx, readConfig(ctx, dev, icdEntry(
				"plant/all", ic,
				readMessage(statusMsg, binding(statusMsg, 0, temp)),
				readMessage(event, binding(event, 0, code)),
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
				statusLen := fr.Get(temp.Key()).Len()
				eventLen := fr.Get(code.Key()).Len()
				if statusLen > 0 && eventLen > 0 {
					mixed++
				}
				samples += int(statusLen + eventLen)
			}
			Expect(mixed).To(BeNumerically(">", 0))
			for _, ch := range data {
				Eventually(func() int64 { return stored(ctx, ch).Len() }).
					Should(BeEquivalentTo(documents / 2))
				Expect(storedTimes(ctx, ch)).To(HaveLen(documents / 2))
			}
			Expect(taskStatus(ctx, t).Variant).To(Equal(status.VariantSuccess))
		},
	)

	// muxedMessage returns a binary message whose first byte is a multiplexor. It gives
	// the second byte to a when it is 1 and to b when it is 2. The third byte is plain.
	// muxedMessage also returns the config that reads the message on plant/muxed.
	muxedMessage := func(ctx context.Context) (
		cfg msgpack.EncodedJSON,
		a, b, plain channel.Channel,
	) {
		GinkgoHelper()
		byteField := func(
			name string,
			bit uint16,
			mux *icd.FieldKey,
			values ...int32,
		) icd.BinaryField {
			return icd.BinaryField{Variant: icd.UnsignedBinaryField{
				BinaryBaseField: icd.BinaryBaseField{
					BaseField: icd.BaseField{
						Key:   uuid.New(),
						Name:  name,
						Scale: 1,
					},
					StartBit:        bit,
					BitLength:       8,
					ByteOrder:       icd.ByteOrderLittleEndian,
					Multiplexor:     mux,
					MultiplexValues: values,
				},
			}}
		}
		mode := byteField("mode", 0, nil)
		aField := byteField("a", 8, new(mode.Base().Key), 1)
		bField := byteField("b", 8, new(mode.Base().Key), 2)
		plainField := byteField("plain", 16, nil)
		m := icd.Message{
			Key:  uuid.New(),
			Name: "Muxed",
			Payload: icd.Payload{Variant: icd.BinaryPayload{
				Fields: []icd.BinaryField{mode, aField, bField, plainField},
			}},
		}
		data := createChannels(ctx, telem.Uint8T, telem.Uint8T, telem.Uint8T)
		cfg = readConfig(
			ctx,
			dev,
			icdEntry("plant/muxed", createICD(ctx, m), readMessage(
				m,
				fieldBinding(aField.Base().Key, data[0]),
				fieldBinding(bField.Base().Key, data[1]),
				fieldBinding(plainField.Base().Key, data[2]),
			)),
		)
		return cfg, data[0], data[1], data[2]
	}

	It("Should give the fields of each multiplexor value their own times",
		func(ctx SpecContext) {
			cfg, a, b, plain := muxedMessage(ctx)
			t := start(ctx, cfg)
			broker.publish("plant/muxed", "\x01\x05\x32", false)
			broker.publish("plant/muxed", "\x02\x06\x3c", false)
			broker.publish("plant/muxed", "\x01\x07\x46", false)
			expectStored := func(ch channel.Channel, values ...uint8) {
				GinkgoHelper()
				Eventually(func() telem.Series { return stored(ctx, ch) }).
					Should(MatchSeriesData(telem.NewSeriesV(values...)))
			}
			expectStored(a, 5, 7)
			expectStored(b, 6)
			expectStored(plain, 50, 60, 70)
			times := storedTimes(ctx, plain)
			Expect(times).To(HaveLen(3))
			Expect(storedTimes(ctx, a)).
				To(Equal([]telem.TimeStamp{times[0], times[2]}))
			Expect(storedTimes(ctx, b)).To(Equal([]telem.TimeStamp{times[1]}))
			Expect(taskStatus(ctx, t).Variant).To(Equal(status.VariantSuccess))
		},
	)

	It("Should give every channel of a message a time field that writes no channel",
		func(ctx SpecContext) {
			m := jsonMessage("Status", nil,
				jsonField("ts", "/ts", icd.TimestampJSONField{
					TimeFormat: payload.TimeFormatUnixSec,
				}),
				jsonField("temp", "/temp", icd.FloatJSONField{}),
				jsonField("level", "/level", icd.FloatJSONField{}),
			)
			ic := createICD(ctx, m)
			data := createChannels(ctx, telem.Float64T, telem.Float64T)
			read := readMessage(m, binding(m, 1, data[0]), binding(m, 2, data[1]))
			read["time"] = fieldKey(m, 0)
			start(ctx, readConfig(ctx, dev, icdEntry("plant/status", ic, read)))
			broker.publish("plant/status", `{"ts":1,"temp":20,"level":2.5}`, false)
			for i, value := range []float64{20, 2.5} {
				Eventually(func() telem.Series { return stored(ctx, data[i]) }).
					Should(MatchSeriesData(telem.NewSeriesV(value)))
				Expect(storedTimes(ctx, data[i])).
					To(Equal([]telem.TimeStamp{telem.SecondTS}))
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
			data := createChannels(ctx, telem.Float64T)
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
		data := createChannels(ctx, telem.Float64T)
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
		data := createChannels(ctx, telem.Uint16T)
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
				data := createChannels(ctx, telem.Float64T)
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

		It("Should still write the fields of a multiplexor value when another field "+
			"does not decode",
			func(ctx SpecContext) {
				cfg, a, b, plain := muxedMessage(ctx)
				t := start(ctx, cfg)
				broker.publish("plant/muxed", "\x01\x05", false)
				Eventually(func() telem.Series { return stored(ctx, a) }).
					Should(MatchSeriesData(telem.NewSeriesV[uint8](5)))
				warned(ctx, t, "Message on topic plant/muxed: field plain: the "+
					"payload has 2 bytes and the field needs 3",
				)
				Expect(storedTimes(ctx, a)).To(HaveLen(1))
				Expect(stored(ctx, b).Len()).To(BeZero())
				Expect(stored(ctx, plain).Len()).To(BeZero())
			},
		)

		It("Should write nothing of a message whose timestamp is not after the last",
			func(ctx SpecContext) {
				m := jsonMessage("Status", nil,
					jsonField("ts", "/ts", icd.TimestampJSONField{
						TimeFormat: payload.TimeFormatUnixSec,
					}),
					jsonField("temp", "/temp", icd.FloatJSONField{}),
					jsonField("level", "/level", icd.FloatJSONField{}),
				)
				ic := createICD(ctx, m)
				temp := createChannels(ctx, telem.Float64T)[0]
				// A virtual channel has no time of its own to compare.
				level := createVirtual(ctx, telem.Float64T)
				read := readMessage(m, binding(m, 1, temp), binding(m, 2, level))
				read["time"] = fieldKey(m, 0)
				streamer := stream(ctx, channel.Keys{level.Key()})
				t := start(
					ctx, readConfig(ctx, dev, icdEntry("plant/status", ic, read)),
				)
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
				// The task writes in order, so a repeat would land before this one.
				broker.publish("plant/status", `{"ts":3,"temp":21,"level":3.5}`, false)
				Eventually(func() telem.Series { return stored(ctx, temp) }).
					Should(MatchSeriesData(telem.NewSeriesV(20.0, 21.0)))
				Expect(storedTimes(ctx, temp)).To(Equal([]telem.TimeStamp{
					2 * telem.SecondTS, 3 * telem.SecondTS,
				}))
				var levels []float64
				for !slices.Contains(levels, 3.5) {
					for _, s := range streamer.receive().Get(level.Key()).Series {
						levels = append(levels, s.Unmarshal[float64]()...)
					}
				}
				Expect(levels).To(Equal([]float64{2.5, 3.5}))
			},
		)

		It("Should name a text field that does not decode", func(ctx SpecContext) {
			m, level := lineMessage()
			ic := createICD(ctx, m)
			data := createChannels(ctx, telem.Float64T)
			t := start(ctx, readConfig(ctx, dev, icdEntry(
				"plant/line", ic, readMessage(m, fieldBinding(level, data[0])),
			)))
			broker.publish("plant/line", "L,high", false)
			warned(ctx, t, "Message on topic plant/line: field level: "+
				`invalid number "high"`,
			)
			Expect(stored(ctx, data[0]).Len()).To(BeZero())
		})

		It("Should skip the invalid values of a field that skips them with no warning",
			func(ctx SpecContext) {
				m := jsonMessage("Status", nil,
					jsonField("temp", "/temp", icd.FloatJSONField{}),
					jsonField("level", "/level", icd.FloatJSONField{}),
				)
				ic := createICD(ctx, m)
				data := createChannels(ctx, telem.Float64T, telem.Float64T)
				skipping := binding(m, 0, data[0])
				skipping["invalid_skipped"] = true
				t := start(ctx, readConfig(ctx, dev, icdEntry(
					"plant/status",
					ic,
					readMessage(m, skipping, binding(m, 1, data[1])),
				)))
				described := func(description string) {
					GinkgoHelper()
					Eventually(func(g Gomega) {
						stat := taskStatus(ctx, t)
						g.Expect(stat.Variant).To(Equal(status.VariantSuccess))
						g.Expect(stat.Description).To(Equal(description))
					}).Should(Succeed())
				}
				broker.publish("plant/status", `{"temp":null,"level":1}`, false)
				described("Waiting for the first valid value of temp (plant/status).")
				Eventually(func() telem.Series { return stored(ctx, data[1]) }).
					Should(MatchSeriesData(telem.NewSeriesV(1.0)))
				Expect(stored(ctx, data[0]).Len()).To(BeZero())
				broker.publish("plant/status", `{"temp":20,"level":2}`, false)
				described("")
				Eventually(func() telem.Series { return stored(ctx, data[0]) }).
					Should(MatchSeriesData(telem.NewSeriesV(20.0)))
			},
		)

		It("Should name the skipped fields anew in each run", func(ctx SpecContext) {
			data := createChannels(ctx, telem.Float64T, telem.Float64T)
			skippingEntry := func(topic string, ch channel.Channel) map[string]any {
				m := jsonMessage("Status", nil,
					jsonField("temp", "/temp", icd.FloatJSONField{}),
				)
				b := binding(m, 0, ch)
				b["invalid_skipped"] = true
				return icdEntry(topic, createICD(ctx, m), readMessage(m, b))
			}
			t := newTask(ctx, rackKey, mqtt.ReadTaskType, readConfig(
				ctx,
				dev,
				skippingEntry("plant/oven", data[0]),
				skippingEntry("plant/kiln", data[1]),
			))
			configured := configure(ctx, factory, t)
			exec := func(command string, subscriptions int) {
				GinkgoHelper()
				Expect(configured.Exec(ctx, task.Command{
					Type: command, Key: command,
				})).To(Succeed())
				Eventually(broker.subscriptions).Should(Equal(subscriptions))
			}
			described := func(topic string) {
				GinkgoHelper()
				Eventually(func() string { return taskStatus(ctx, t).Description }).
					Should(Equal(
						"Waiting for the first valid value of temp (" + topic + ").",
					))
			}
			exec("start", 2)
			broker.publish("plant/oven", `{"temp":20}`, false)
			Eventually(func() int64 { return stored(ctx, data[0]).Len() }).
				Should(BeEquivalentTo(1))
			broker.publish("plant/kiln", `{"temp":null}`, false)
			described("plant/kiln")
			exec("stop", 0)
			exec("start", 2)
			broker.publish("plant/oven", `{"temp":null}`, false)
			described("plant/oven")
		})

		It("Should warn and write nothing for a value that does not decode",
			func(ctx SpecContext) {
				m := jsonMessage("Status", nil,
					jsonField("temp", "/temp", icd.FloatJSONField{}),
				)
				ic := createICD(ctx, m)
				data := createChannels(ctx, telem.Float64T)
				t := start(ctx, readConfig(ctx, dev, icdEntry(
					"plant/status", ic, readMessage(m, binding(m, 0, data[0])),
				)))
				broker.publish("plant/status", `{"temp":"hot"}`, false)
				warned(ctx, t, "Message on topic plant/status: field temp: "+
					`invalid number "hot"`,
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

		// format is an ICD of a Status message with a timestamp and two floats, and two
		// channels to bind the floats to.
		type format struct {
			m    icd.Message
			ic   icd.ICD
			data []channel.Channel
		}

		createFormat := func(ctx context.Context) format {
			m := jsonMessage("Status", nil,
				jsonField("ts", "/ts", icd.TimestampJSONField{
					TimeFormat: payload.TimeFormatUnixSec,
				}),
				jsonField("temp", "/temp", icd.FloatJSONField{}),
				jsonField("pressure", "/pressure", icd.FloatJSONField{}),
			)
			return format{
				m:    m,
				ic:   createICD(ctx, m),
				data: createChannels(ctx, telem.Float64T, telem.Float64T),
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
			}, "does not have the message"),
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
					"plant/status", f.ic, readMessage(f.m, binding(f.m, 2, f.data[1])),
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
				"entries.1.messages.0.bindings.0.channel: field temp of message "+
					"Status (topic \"plant/a\") and field temp of message Status "+
					"(topic \"plant/b\") both use channel %s. Give each its own channel.",
				f.data[0].Name,
			))))
		})

		It("Should reject an ICD that does not exist", func(ctx SpecContext) {
			m := jsonMessage("Status", nil, jsonField("t", "/t", icd.FloatJSONField{}))
			data := createChannels(ctx, telem.Float64T)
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
				data := createChannels(ctx, telem.Float64T)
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
