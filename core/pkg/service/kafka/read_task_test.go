// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package kafka_test

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"math"
	"slices"
	"sync"
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/driver"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/kafka"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/payload"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/hookkv"
	"github.com/synnaxlabs/x/validate"
	"github.com/twmb/franz-go/pkg/kadm"
	"github.com/twmb/franz-go/pkg/kerr"
	"github.com/twmb/franz-go/pkg/kfake"
	"github.com/twmb/franz-go/pkg/kgo"
	"github.com/twmb/franz-go/pkg/kmsg"
)

var _ = Describe("Read task", func() {
	var (
		f        driver.Factory
		producer *kgo.Client
		unixNs   = payload.TimeFormatUnixNs
	)
	BeforeEach(func() {
		f = newFactory()
		producer = newKafkaClient(kgo.AllowAutoTopicCreation())
	})

	// newTopic creates a fresh single-partition topic.
	newTopic := func() string {
		GinkgoHelper()
		topic := uniqueTopic()
		Expect(cluster.CreateTopic(topic, 1, nil)).To(Succeed())
		return topic
	}

	// configure configures a read task, stopping it when the spec ends.
	configure := func(
		ctx context.Context,
		cfg kafka.ReadConfig,
	) (driver.Task, task.Task) {
		GinkgoHelper()
		if cfg.StartOffset == "" {
			cfg.StartOffset = kafka.StartOffsetEarliest
		}
		t := newTask(ctx, kafka.ReadTaskType, cfg)
		dt := MustSucceed(f.ConfigureTask(ctx, t, "cmd-1"))
		DeferCleanup(func(ctx SpecContext) { Expect(dt.Stop(ctx)).To(Succeed()) })
		StartRun(dt.Run)
		return dt, t
	}

	// start starts the task. The first poll can already have replaced the start status
	// with a skip, which keeps the task running.
	start := func(ctx context.Context, dt driver.Task, t task.Task) {
		GinkgoHelper()
		Expect(dt.Exec(ctx, task.Command{Task: t.Key, Type: "start", Key: "cmd-2"})).
			To(Succeed())
		Expect(taskStatus(ctx, t).Details.Running).To(BeTrue())
	}

	// expectStored waits until key holds n samples.
	expectStored := func(ctx context.Context, key channel.Key, n int64) telem.Series {
		GinkgoHelper()
		Eventually(func() int64 { return stored(ctx, key).Len() }).
			WithTimeout(15 * time.Second).Should(Equal(n))
		return stored(ctx, key)
	}

	timestamps := func(s telem.Series) []telem.TimeStamp {
		out := make([]telem.TimeStamp, s.Len())
		for i := range out {
			out[i] = s.ValueAt[telem.TimeStamp](i)
		}
		return out
	}

	floats := func(s telem.Series) []float64 {
		out := make([]float64, s.Len())
		for i := range out {
			out[i] = s.ValueAt[float64](i)
		}
		return out
	}

	// stampedRecords returns the records of a topic that read /ts into index and /v
	// into data.
	stampedRecords := func(
		ctx context.Context,
		index, data channel.Channel,
	) []kafka.ReadRecord {
		GinkgoHelper()
		return single(ctx, stampedMessage("Reading", nil), index, data)
	}

	It("Should write record fields stamped by the record", func(ctx SpecContext) {
		index, data := createIndexed(ctx, telem.Float64T)
		dev := createCluster(ctx, clusterProperties())
		topic := newTopic()
		dt, t := configure(ctx, kafka.ReadConfig{
			Device: new(dev.Key),
			Topics: oneTopic(topic, stampedRecords(ctx, index, data)),
		})
		start(ctx, dt, t)
		produceJSON(ctx, producer, topic, "", map[string]any{"ts": 10e9, "v": 1.5})
		produceJSON(ctx, producer, topic, "", map[string]any{"ts": 11e9, "v": 2.5})
		Expect(floats(expectStored(ctx, data.Key(), 2))).To(Equal([]float64{1.5, 2.5}))
		Expect(timestamps(stored(ctx, index.Key()))).
			To(Equal([]telem.TimeStamp{10 * telem.SecondTS, 11 * telem.SecondTS}))
		Expect(dt.Exec(ctx, task.Command{Task: t.Key, Type: "stop", Key: "cmd-3"})).
			To(Succeed())
		stat := taskStatus(ctx, t)
		Expect(stat.Variant).To(Equal(status.VariantSuccess))
		Expect(stat.Details.Running).To(BeFalse())
		Expect(stat.Details.Cmd).To(Equal("cmd-3"))
	})

	// fieldRecords returns the records of a topic that read the field key of m into
	// data.
	fieldRecords := func(
		ctx context.Context,
		m icd.Message,
		key icd.FieldKey,
		data channel.Channel,
	) []kafka.ReadRecord {
		GinkgoHelper()
		return []kafka.ReadRecord{record("", createICD(ctx, m), icd.ReadMessage{
			Message:  m.Key,
			Bindings: []icd.ReadBinding{{Field: key, Channel: data.Key()}},
		})}
	}

	// produceValue produces one record whose value is value.
	produceValue := func(ctx context.Context, topic string, value []byte) {
		GinkgoHelper()
		rec := &kgo.Record{Topic: topic, Value: value}
		Expect(producer.ProduceSync(ctx, rec).FirstErr()).To(Succeed())
	}

	It("Should write the fields of a text record", func(ctx SpecContext) {
		level := icd.TextField{Variant: icd.DelimitedTextField{
			TextBaseField: icd.TextBaseField{
				BaseField: icd.BaseField{Key: uuid.New(), Name: "level", Scale: 1},
			},
			Position: 1,
		}}
		m := icd.Message{
			Key:  uuid.New(),
			Name: "Line",
			Payload: icd.Payload{Variant: icd.TextPayload{
				Delimiter: ",", Prefix: "L", Fields: []icd.TextField{level},
			}},
		}
		_, data := createIndexed(ctx, telem.Float64T)
		dev := createCluster(ctx, clusterProperties())
		topic := newTopic()
		dt, t := configure(ctx, kafka.ReadConfig{
			Device: new(dev.Key),
			Topics: oneTopic(topic, fieldRecords(ctx, m, level.Base().Key, data)),
		})
		start(ctx, dt, t)
		produceValue(ctx, topic, []byte("L,2.5"))
		Expect(floats(expectStored(ctx, data.Key(), 1))).To(Equal([]float64{2.5}))
	})

	It("Should write the fields of a binary record", func(ctx SpecContext) {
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
		_, data := createIndexed(ctx, telem.Uint16T)
		dev := createCluster(ctx, clusterProperties())
		topic := newTopic()
		dt, t := configure(ctx, kafka.ReadConfig{
			Device: new(dev.Key),
			Topics: oneTopic(topic, fieldRecords(ctx, m, flow.Base().Key, data)),
		})
		start(ctx, dt, t)
		produceValue(ctx, topic, []byte{0x10, 0x01})
		Expect(expectStored(ctx, data.Key(), 1).ValueAt[uint16](0)).
			To(Equal(uint16(272)))
	})

	// unstampedRecords returns the records of a topic that read /v into data and no
	// timestamp.
	unstampedRecords := func(
		ctx context.Context,
		data channel.Channel,
	) []kafka.ReadRecord {
		GinkgoHelper()
		m := jsonMessage("Reading", nil, jsonField("v", "/v", icd.FloatJSONField{}))
		return single(ctx, m, data)
	}

	// produceAt produces a JSON record whose Kafka timestamp is ms milliseconds.
	produceAt := func(ctx context.Context, topic string, ms int64, doc any) {
		GinkgoHelper()
		rec := &kgo.Record{
			Topic:     topic,
			Value:     MustSucceed(json.Marshal(doc)),
			Timestamp: time.UnixMilli(ms),
		}
		Expect(producer.ProduceSync(ctx, rec).FirstErr()).To(Succeed())
	}

	It("Should stamp a group without a timestamp field with the Kafka timestamp",
		func(ctx SpecContext) {
			index, data := createIndexed(ctx, telem.Float64T)
			dev := createCluster(ctx, clusterProperties())
			topic := newTopic()
			dt, t := configure(ctx, kafka.ReadConfig{
				Device: new(dev.Key),
				Topics: oneTopic(topic, unstampedRecords(ctx, data)),
			})
			start(ctx, dt, t)
			produceAt(ctx, topic, 10_000, map[string]any{"v": 1.0})
			produceAt(ctx, topic, 11_000, map[string]any{"v": 2.0})
			Expect(floats(expectStored(ctx, data.Key(), 2))).To(Equal([]float64{1, 2}))
			Expect(timestamps(stored(ctx, index.Key()))).
				To(Equal([]telem.TimeStamp{10 * telem.SecondTS, 11 * telem.SecondTS}))
		},
	)

	It("Should move a record that repeats a Kafka timestamp past the last stamp",
		func(ctx SpecContext) {
			index, data := createIndexed(ctx, telem.Float64T)
			dev := createCluster(ctx, clusterProperties())
			topic := newTopic()
			dt, t := configure(ctx, kafka.ReadConfig{
				Device: new(dev.Key),
				Topics: oneTopic(topic, unstampedRecords(ctx, data)),
			})
			start(ctx, dt, t)
			produceAt(ctx, topic, 10_000, map[string]any{"v": 1.0})
			produceAt(ctx, topic, 10_000, map[string]any{"v": 2.0})
			Expect(floats(expectStored(ctx, data.Key(), 2))).To(Equal([]float64{1, 2}))
			Expect(timestamps(stored(ctx, index.Key()))).
				To(Equal([]telem.TimeStamp{10 * telem.SecondTS, 10*telem.SecondTS + 1}))
			Expect(taskStatus(ctx, t).Variant).To(Equal(status.VariantSuccess))
		},
	)

	It("Should skip a later poll's record stamped by Kafka before the last stamp",
		func(ctx SpecContext) {
			index, data := createIndexed(ctx, telem.Float64T)
			dev := createCluster(ctx, clusterProperties())
			topic := uniqueTopic()
			Expect(cluster.CreateTopic(topic, 2, nil)).To(Succeed())
			partitioned := newKafkaClient(
				kgo.RecordPartitioner(kgo.ManualPartitioner()),
			)
			produce := func(partition int32, ms int64, value float64) {
				GinkgoHelper()
				Expect(partitioned.ProduceSync(ctx, &kgo.Record{
					Topic:     topic,
					Partition: partition,
					Value:     MustSucceed(json.Marshal(map[string]any{"v": value})),
					Timestamp: time.UnixMilli(ms),
				}).FirstErr()).To(Succeed())
			}
			dt, t := configure(ctx, kafka.ReadConfig{
				Device: new(dev.Key),
				Topics: oneTopic(topic, unstampedRecords(ctx, data)),
			})
			start(ctx, dt, t)
			produce(0, 10_000, 1)
			expectStored(ctx, data.Key(), 1)
			produce(1, 9_000, 2)
			Eventually(func() string { return taskStatus(ctx, t).Description }).
				WithTimeout(15 * time.Second).
				Should(ContainSubstring("is not after the last written"))
			produce(1, 10_000, 3)
			Expect(floats(expectStored(ctx, data.Key(), 2))).To(Equal([]float64{1, 3}))
			Expect(timestamps(stored(ctx, index.Key()))).
				To(Equal([]telem.TimeStamp{10 * telem.SecondTS, 10*telem.SecondTS + 1}))
		},
	)

	It("Should silently skip the replay of records stamped by Kafka",
		func(ctx SpecContext) {
			index, data := createIndexed(ctx, telem.Float64T)
			dev := createCluster(ctx, clusterProperties())
			topic := newTopic()
			cfg := kafka.ReadConfig{
				Device: new(dev.Key),
				Topics: oneTopic(topic, unstampedRecords(ctx, data)),
			}
			dt, t := configure(ctx, cfg)
			start(ctx, dt, t)
			produceAt(ctx, topic, 10_000, map[string]any{"v": 1.0})
			produceAt(ctx, topic, 11_000, map[string]any{"v": 2.0})
			expectStored(ctx, data.Key(), 2)
			Expect(dt.Stop(ctx)).To(Succeed())

			cfg.Group = "fresh-" + t.Key.String()
			dt2, t2 := configure(ctx, cfg)
			start(ctx, dt2, t2)
			produceAt(ctx, topic, 12_000, map[string]any{"v": 3.0})
			Expect(floats(expectStored(ctx, data.Key(), 3))).
				To(Equal([]float64{1, 2, 3}))
			Expect(timestamps(stored(ctx, index.Key()))).To(Equal([]telem.TimeStamp{
				10 * telem.SecondTS, 11 * telem.SecondTS, 12 * telem.SecondTS,
			}))
			Expect(taskStatus(ctx, t2).Variant).To(Equal(status.VariantSuccess))
		},
	)

	It("Should write records after the start command's context ends",
		func(ctx SpecContext) {
			index, data := createIndexed(ctx, telem.Float64T)
			dev := createCluster(ctx, clusterProperties())
			topic := newTopic()
			dt, t := configure(ctx, kafka.ReadConfig{
				Device: new(dev.Key),
				Topics: oneTopic(topic, stampedRecords(ctx, index, data)),
			})
			cmdCtx, cancel := context.WithCancel(ctx)
			start(cmdCtx, dt, t)
			cancel()
			produceJSON(ctx, producer, topic, "", map[string]any{"ts": 10e9, "v": 1.0})
			Expect(floats(expectStored(ctx, data.Key(), 1))).To(Equal([]float64{1}))
		},
	)

	It("Should skip a record lacking a field with a warning", func(ctx SpecContext) {
		index, data := createIndexed(ctx, telem.Float64T)
		dev := createCluster(ctx, clusterProperties())
		topic := newTopic()
		dt, t := configure(ctx, kafka.ReadConfig{
			Device: new(dev.Key),
			Topics: oneTopic(topic, stampedRecords(ctx, index, data)),
		})
		produceJSON(ctx, producer, topic, "", map[string]any{"ts": 10e9})
		produceJSON(ctx, producer, topic, "", map[string]any{"ts": 11e9, "v": 2.5})
		start(ctx, dt, t)
		Expect(floats(expectStored(ctx, data.Key(), 1))).To(Equal([]float64{2.5}))
		Expect(timestamps(stored(ctx, index.Key()))).
			To(Equal([]telem.TimeStamp{11 * telem.SecondTS}))
		stat := taskStatus(ctx, t)
		Expect(stat.Variant).To(Equal(status.VariantWarning))
		Expect(stat.Message).To(Equal("Skipped 1 of 2 records"))
		Expect(stat.Description).
			To(Equal("Record value: field v: no value at /v: validation error " +
				"(topic " + topic + ", partition 0, offset 0)."))
		Expect(stat.Details.Running).To(BeTrue())
	})

	It("Should clear the warning one skip hold after the last skipped record",
		func(ctx SpecContext) {
			hold := telem.Second
			f = newFactory(kafka.FactoryConfig{SkipHold: hold})
			index, data := createIndexed(ctx, telem.Float64T)
			dev := createCluster(ctx, clusterProperties())
			topic := newTopic()
			dt, t := configure(ctx, kafka.ReadConfig{
				Device: new(dev.Key),
				Topics: oneTopic(topic, stampedRecords(ctx, index, data)),
			})
			start(ctx, dt, t)
			produced := time.Now()
			produceJSON(ctx, producer, topic, "", map[string]any{"ts": 10e9})
			Eventually(func() status.Variant { return taskStatus(ctx, t).Variant }).
				WithTimeout(15 * time.Second).Should(Equal(status.VariantWarning))
			Eventually(func() status.Variant { return taskStatus(ctx, t).Variant }).
				WithTimeout(15 * time.Second).Should(Equal(status.VariantSuccess))
			Expect(time.Since(produced)).To(BeNumerically(">=", hold.Duration()))
			stat := taskStatus(ctx, t)
			Expect(stat.Message).To(Equal("Started task"))
			Expect(stat.Description).To(BeEmpty())
			Expect(stat.Details.Data).To(BeNil())
			Expect(stat.Details.Running).To(BeTrue())
		},
	)

	// holdWrite holds the first write to fs until release is called or the spec ends.
	// The returned channel closes once that write is held.
	holdWrite := func(fs *FaultyFS) (<-chan struct{}, func()) {
		GinkgoHelper()
		var (
			writing = make(chan struct{})
			resume  = make(chan struct{})
			hold    = sync.OnceFunc(func() {
				GinkgoHelper()
				defer GinkgoRecover()
				close(writing)
				Eventually(resume).WithTimeout(40 * time.Second).Should(BeClosed())
			})
			release = sync.OnceFunc(func() { close(resume) })
		)
		fs.SetOptions(WithBeforeWrite(hold))
		DeferCleanup(func() { fs.SetOptions() })
		DeferCleanup(release)
		return writing, release
	}

	It(
		"Should finish the write in progress when the task stops",
		func(ctx SpecContext) {
			index, data := createIndexed(ctx, telem.Float64T)
			dev := createCluster(ctx, clusterProperties())
			topic := newTopic()
			group := "group-" + topic
			dt, t := configure(ctx, kafka.ReadConfig{
				Device: new(dev.Key),
				Topics: oneTopic(topic, stampedRecords(ctx, index, data)),
				Group:  group,
			})
			start(ctx, dt, t)
			writing, release := holdWrite(faultyFS)
			produceJSON(ctx, producer, topic, "", map[string]any{"ts": 10e9, "v": 2.5})
			Eventually(writing).WithTimeout(15 * time.Second).Should(BeClosed())
			stopped := make(chan error, 1)
			go func() { stopped <- dt.Stop(ctx) }()
			Consistently(
				stopped,
			).WithTimeout(100 * time.Millisecond).
				ShouldNot(Receive())
			release()
			Eventually(stopped).WithTimeout(15 * time.Second).Should(Receive(Succeed()))
			Expect(floats(stored(ctx, data.Key()))).To(Equal([]float64{2.5}))
			res := MustSucceed(kadm.NewClient(producer).
				FetchOffsetsForTopics(ctx, group, topic))
			Expect(MustBeOk(res.Lookup(topic, 0)).At).To(Equal(int64(1)))
		},
	)

	It("Should skip a record stamped at or before the last written timestamp",
		func(ctx SpecContext) {
			index, data := createIndexed(ctx, telem.Float64T)
			dev := createCluster(ctx, clusterProperties())
			topic := newTopic()
			dt, t := configure(ctx, kafka.ReadConfig{
				Device: new(dev.Key),
				Topics: oneTopic(topic, stampedRecords(ctx, index, data)),
			})
			start(ctx, dt, t)
			produceJSON(ctx, producer, topic, "", map[string]any{"ts": 20e9, "v": 1.0})
			expectStored(ctx, data.Key(), 1)
			produceJSON(ctx, producer, topic, "", map[string]any{"ts": 15e9, "v": 2.0})
			Eventually(func() string { return taskStatus(ctx, t).Description }).
				WithTimeout(15 * time.Second).
				Should(ContainSubstring(fmt.Sprintf(
					`is not after the last written %s for message Reading of key "" `+
						"of topic %q",
					20*telem.SecondTS, topic,
				)))
			produceJSON(ctx, producer, topic, "", map[string]any{"ts": 25e9, "v": 3.0})
			Expect(floats(expectStored(ctx, data.Key(), 2))).To(Equal([]float64{1, 3}))
		},
	)

	Describe("A stored channel with no index channel", func() {
		// besides returns a message that reads /ts, /v, and /w, and the records that
		// read them into index, data, and bare.
		besides := func(
			ctx context.Context,
			index, data, bare channel.Channel,
		) []kafka.ReadRecord {
			GinkgoHelper()
			m := jsonMessage("Reading", nil,
				jsonField(
					"ts",
					"/ts",
					icd.TimestampJSONField{TimeFormat: payload.TimeFormatUnixNs},
				),
				jsonField("v", "/v", icd.FloatJSONField{}),
				jsonField("w", "/w", icd.FloatJSONField{}),
			)
			return []kafka.ReadRecord{record("", createICD(ctx, m), icd.ReadMessage{
				Message: m.Key,
				Bindings: []icd.ReadBinding{
					bind(m, 0, index), bind(m, 1, data), bind(m, 2, bare),
				},
			})}
		}

		It("Should store its samples beside a channel with an index channel",
			func(ctx SpecContext) {
				index, data := createIndexed(ctx, telem.Float64T)
				bare := createBare(ctx)
				dev := createCluster(ctx, clusterProperties())
				topic := newTopic()
				dt, t := configure(ctx, kafka.ReadConfig{
					Device: new(dev.Key),
					Topics: oneTopic(topic, besides(ctx, index, data, bare)),
				})
				start(ctx, dt, t)
				value := map[string]any{"ts": 10e9, "v": 1.5, "w": 2.5}
				produceAt(ctx, topic, 20_000, value)
				Expect(floats(expectStored(ctx, data.Key(), 1))).
					To(Equal([]float64{1.5}))
				Expect(floats(expectStored(ctx, bare.Key(), 1))).
					To(Equal([]float64{2.5}))
				Expect(storedTimes(ctx, bare.Key())).
					To(Equal([]telem.TimeStamp{20 * telem.SecondTS}))
				Expect(taskStatus(ctx, t).Variant).To(Equal(status.VariantSuccess))
			},
		)

		It("Should take the time field that writes the index channel",
			func(ctx SpecContext) {
				index, data := createIndexed(ctx, telem.Float64T)
				bare := createBare(ctx)
				records := besides(ctx, index, data, bare)
				rm := &records[0].Messages[0]
				rm.Time = new(rm.Bindings[0].Field)
				dev := createCluster(ctx, clusterProperties())
				topic := newTopic()
				dt, t := configure(ctx, kafka.ReadConfig{
					Device: new(dev.Key), Topics: oneTopic(topic, records),
				})
				start(ctx, dt, t)
				value := func(ts any, w float64) map[string]any {
					return map[string]any{"ts": ts, "v": w, "w": w}
				}
				produceAt(ctx, topic, 20_000, value(10e9, 1))
				expectStored(ctx, bare.Key(), 1)
				produceAt(ctx, topic, 21_000, value(10e9, 2))
				produceAt(ctx, topic, 22_000, value("noon", 3))
				produceAt(ctx, topic, 23_000, value(11e9, 4))
				Expect(floats(expectStored(ctx, bare.Key(), 2))).
					To(Equal([]float64{1, 4}))
				Expect(storedTimes(ctx, bare.Key())).To(Equal([]telem.TimeStamp{
					10 * telem.SecondTS, 11 * telem.SecondTS,
				}))
				Expect(taskStatus(ctx, t).Variant).To(Equal(status.VariantWarning))
			},
		)

		It("Should keep the time of the record and skip its replay on a fresh group",
			func(ctx SpecContext) {
				m := stampedMessage("Reading", nil)
				bare := createBare(ctx)
				rm := icd.ReadMessage{
					Message:  m.Key,
					Time:     new(fieldKey(m, 0)),
					Bindings: []icd.ReadBinding{bind(m, 1, bare)},
				}
				dev := createCluster(ctx, clusterProperties())
				topic := newTopic()
				cfg := kafka.ReadConfig{
					Device: new(dev.Key),
					Topics: oneTopic(topic, []kafka.ReadRecord{
						record("", createICD(ctx, m), rm),
					}),
				}
				dt, t := configure(ctx, cfg)
				start(ctx, dt, t)
				produceJSON(
					ctx,
					producer,
					topic,
					"",
					map[string]any{"ts": 10e9, "v": 1},
				)
				produceJSON(
					ctx,
					producer,
					topic,
					"",
					map[string]any{"ts": 11e9, "v": 2},
				)
				expectStored(ctx, bare.Key(), 2)
				Expect(dt.Stop(ctx)).To(Succeed())

				cfg.Group = "fresh-" + t.Key.String()
				dt2, t2 := configure(ctx, cfg)
				start(ctx, dt2, t2)
				produceJSON(
					ctx,
					producer,
					topic,
					"",
					map[string]any{"ts": 12e9, "v": 3},
				)
				Expect(floats(expectStored(ctx, bare.Key(), 3))).
					To(Equal([]float64{1, 2, 3}))
				Expect(storedTimes(ctx, bare.Key())).To(Equal([]telem.TimeStamp{
					10 * telem.SecondTS, 11 * telem.SecondTS, 12 * telem.SecondTS,
				}))
				Expect(taskStatus(ctx, t2).Variant).To(Equal(status.VariantSuccess))
			},
		)

		It("Should give each selection of a multiplexed record its own time",
			func(ctx SpecContext) {
				byteField := func(
					name string,
					bit uint16,
					mux *icd.FieldKey,
					values ...int32,
				) icd.BinaryField {
					return icd.BinaryField{Variant: icd.UnsignedBinaryField{
						BinaryBaseField: icd.BinaryBaseField{
							BaseField: icd.BaseField{
								Key: uuid.New(), Name: name, Scale: 1,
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
				a := byteField("a", 8, new(mode.Base().Key), 1)
				b := byteField("b", 8, new(mode.Base().Key), 2)
				plain := byteField("plain", 16, nil)
				fields := []icd.BinaryField{mode, a, b, plain}
				m := icd.Message{
					Key:     uuid.New(),
					Name:    "Muxed",
					Payload: icd.Payload{Variant: icd.BinaryPayload{Fields: fields}},
				}
				aCh := createBare(ctx)
				bCh := createBare(ctx)
				plainCh := createBare(ctx)
				rm := icd.ReadMessage{Message: m.Key, Bindings: []icd.ReadBinding{
					{Field: a.Base().Key, Channel: aCh.Key()},
					{Field: b.Base().Key, Channel: bCh.Key()},
					{Field: plain.Base().Key, Channel: plainCh.Key()},
				}}
				dev := createCluster(ctx, clusterProperties())
				topic := newTopic()
				dt, t := configure(ctx, kafka.ReadConfig{
					Device: new(dev.Key),
					Topics: oneTopic(topic, []kafka.ReadRecord{
						record("", createICD(ctx, m), rm),
					}),
				})
				start(ctx, dt, t)
				for i, value := range [][]byte{{1, 5, 50}, {2, 6, 60}, {1, 7, 70}} {
					rec := &kgo.Record{
						Topic:     topic,
						Value:     value,
						Timestamp: time.Unix(int64(10+i), 0),
					}
					Expect(producer.ProduceSync(ctx, rec).FirstErr()).To(Succeed())
				}
				Expect(floats(expectStored(ctx, plainCh.Key(), 3))).
					To(Equal([]float64{50, 60, 70}))
				Expect(floats(stored(ctx, aCh.Key()))).To(Equal([]float64{5, 7}))
				Expect(floats(stored(ctx, bCh.Key()))).To(Equal([]float64{6}))
				Expect(storedTimes(ctx, plainCh.Key())).To(Equal([]telem.TimeStamp{
					10 * telem.SecondTS, 11 * telem.SecondTS, 12 * telem.SecondTS,
				}))
				Expect(storedTimes(ctx, aCh.Key())).To(Equal([]telem.TimeStamp{
					10 * telem.SecondTS, 12 * telem.SecondTS,
				}))
				Expect(storedTimes(ctx, bCh.Key())).
					To(Equal([]telem.TimeStamp{11 * telem.SecondTS}))
				Expect(taskStatus(ctx, t).Variant).To(Equal(status.VariantSuccess))
			},
		)

		It("Should skip a replay that only a later channel of the group holds",
			func(ctx SpecContext) {
				m := jsonMessage("Reading", nil,
					jsonField(
						"ts",
						"/ts",
						icd.TimestampJSONField{TimeFormat: payload.TimeFormatUnixNs},
					),
					jsonField("v", "/v", icd.FloatJSONField{}),
					jsonField("w", "/w", icd.FloatJSONField{}),
				)
				ic := createICD(ctx, m)
				kept := createBare(ctx)
				added := createBare(ctx)
				dev := createCluster(ctx, clusterProperties())
				topic := newTopic()
				config := func(bindings ...icd.ReadBinding) kafka.ReadConfig {
					return kafka.ReadConfig{
						Device: new(dev.Key),
						Topics: oneTopic(topic, []kafka.ReadRecord{
							record("", ic, icd.ReadMessage{
								Message:  m.Key,
								Time:     new(fieldKey(m, 0)),
								Bindings: bindings,
							}),
						}),
					}
				}
				dt, t := configure(ctx, config(bind(m, 1, kept)))
				start(ctx, dt, t)
				value := map[string]any{"ts": 10e9, "v": 1, "w": 10}
				produceJSON(ctx, producer, topic, "", value)
				expectStored(ctx, kept.Key(), 1)
				Expect(dt.Stop(ctx)).To(Succeed())

				cfg := config(bind(m, 2, added), bind(m, 1, kept))
				cfg.Group = "fresh-" + t.Key.String()
				dt2, t2 := configure(ctx, cfg)
				start(ctx, dt2, t2)
				value = map[string]any{"ts": 11e9, "v": 2, "w": 20}
				produceJSON(ctx, producer, topic, "", value)
				Expect(floats(expectStored(ctx, kept.Key(), 2))).
					To(Equal([]float64{1, 2}))
				Expect(floats(expectStored(ctx, added.Key(), 1))).
					To(Equal([]float64{20}))
				Expect(taskStatus(ctx, t2).Variant).To(Equal(status.VariantSuccess))
			},
		)
	})

	It("Should silently skip the replay of stored records on a fresh group",
		func(ctx SpecContext) {
			index, data := createIndexed(ctx, telem.Float64T)
			dev := createCluster(ctx, clusterProperties())
			topic := newTopic()
			cfg := kafka.ReadConfig{
				Device: new(dev.Key),
				Topics: oneTopic(topic, stampedRecords(ctx, index, data)),
			}
			dt, t := configure(ctx, cfg)
			start(ctx, dt, t)
			produceJSON(ctx, producer, topic, "", map[string]any{"ts": 10e9, "v": 1.0})
			produceJSON(ctx, producer, topic, "", map[string]any{"ts": 11e9, "v": 2.0})
			expectStored(ctx, data.Key(), 2)
			Expect(dt.Stop(ctx)).To(Succeed())

			cfg.Group = "fresh-" + t.Key.String()
			dt2, t2 := configure(ctx, cfg)
			start(ctx, dt2, t2)
			produceJSON(ctx, producer, topic, "", map[string]any{"ts": 12e9, "v": 3.0})
			Expect(floats(expectStored(ctx, data.Key(), 3))).
				To(Equal([]float64{1, 2, 3}))
			Expect(taskStatus(ctx, t2).Variant).To(Equal(status.VariantSuccess))
		},
	)

	It("Should resume from the committed offset after a restart",
		func(ctx SpecContext) {
			index, data := createIndexed(ctx, telem.Float64T)
			dev := createCluster(ctx, clusterProperties())
			topic := newTopic()
			dt, t := configure(ctx, kafka.ReadConfig{
				Device: new(dev.Key),
				Topics: oneTopic(topic, stampedRecords(ctx, index, data)),
			})
			start(ctx, dt, t)
			produceJSON(ctx, producer, topic, "", map[string]any{"ts": 10e9, "v": 1.0})
			expectStored(ctx, data.Key(), 1)
			Expect(dt.Stop(ctx)).To(Succeed())
			produceJSON(ctx, producer, topic, "", map[string]any{"ts": 11e9, "v": 2.0})
			start(ctx, dt, t)
			Expect(floats(expectStored(ctx, data.Key(), 2))).To(Equal([]float64{1, 2}))
		},
	)

	// failFetch makes the next fetch of topic fail. A control handles one request, and
	// a consumer another spec left behind can still fetch, so only a fetch of this
	// topic
	// fails. A fetch in a session names no topics, so the control resets the session to
	// make the consumer name them.
	failFetch := func(ctx context.Context, topic string) {
		GinkgoHelper()
		id := topicID(ctx, producer, topic)
		control(
			kmsg.Fetch,
			func(req kmsg.Request) (kmsg.Response, error, bool) {
				fetch, ok := req.(*kmsg.FetchRequest)
				if !ok {
					return nil, errors.Newf("fetch request is a %T", req), true
				}
				if fetch.SessionEpoch > 0 && len(fetch.Topics) == 0 {
					cluster.KeepControl()
					res := kmsg.NewPtrFetchResponse()
					res.Version = fetch.Version
					res.ErrorCode = kerr.FetchSessionIDNotFound.Code
					return res, nil, true
				}
				ours := slices.ContainsFunc(
					fetch.Topics,
					func(rt kmsg.FetchRequestTopic) bool {
						return rt.TopicID == id || rt.Topic == topic
					},
				)
				if !ours {
					return nil, nil, false
				}
				cluster.DropControl()
				res := kmsg.NewPtrFetchResponse()
				res.Version = fetch.Version
				for _, rt := range fetch.Topics {
					st := kmsg.NewFetchResponseTopic()
					st.Topic, st.TopicID = rt.Topic, rt.TopicID
					for _, rp := range rt.Partitions {
						sp := kmsg.NewFetchResponseTopicPartition()
						sp.Partition = rp.Partition
						sp.ErrorCode = kerr.TopicAuthorizationFailed.Code
						st.Partitions = append(st.Partitions, sp)
					}
					res.Topics = append(res.Topics, st)
				}
				return res, nil, true
			},
		)
	}

	// failWrite makes the task's next write fail with a record stamped at the last
	// representable time, which leaves no room for a domain end.
	failWrite := func(ctx context.Context, topic string) {
		GinkgoHelper()
		doc := map[string]any{"ts": int64(math.MaxInt64), "v": 9.0}
		produceJSON(ctx, producer, topic, "", doc)
	}

	// dropRecords removes the records of topic, so a consumer that starts next does not
	// replay one that failed its write.
	dropRecords := func(ctx context.Context, topic string) {
		GinkgoHelper()
		var offsets kadm.Offsets
		offsets.AddOffset(topic, 0, -1, -1)
		res := MustSucceed(kadm.NewClient(producer).DeleteRecords(ctx, offsets))
		Expect(res.Error()).To(Succeed())
	}

	DescribeTable("Should restart a consumer that fails while start is called",
		func(ctx SpecContext, fail func(context.Context, string)) {
			index, data := createIndexed(ctx, telem.Float64T)
			dev := createCluster(ctx, clusterProperties())
			topic := newTopic()
			dt, t := configure(ctx, kafka.ReadConfig{
				Device: new(dev.Key),
				Topics: oneTopic(topic, stampedRecords(ctx, index, data)),
			})
			// Cleanup runs in reverse, so a failed spec opens the gate before the stop
			// waits on the consumer that holds it.
			held, gate := make(chan struct{}), make(chan struct{})
			release := sync.OnceFunc(func() { close(gate) })
			DeferCleanup(release)
			start(ctx, dt, t)
			DeferCleanup(hookedKV.HookKey(
				[]byte(taskStatus(ctx, t).Key),
				hookkv.Hold(held, gate),
			))
			fail(ctx, topic)
			Eventually(held).WithTimeout(15 * time.Second).Should(BeClosed())
			Expect(taskStatus(ctx, t).Message).To(Equal("Started task"))
			dropRecords(ctx, topic)
			started := make(chan error, 1)
			go func() {
				started <- dt.Exec(
					ctx,
					task.Command{Task: t.Key, Type: "start", Key: "cmd-3"},
				)
			}()
			Consistently(started).ShouldNot(Receive())
			release()
			Eventually(started).WithTimeout(15 * time.Second).Should(Receive(BeNil()))
			stat := taskStatus(ctx, t)
			Expect(stat.Variant).To(Equal(status.VariantSuccess))
			Expect(stat.Message).To(Equal("Started task"))
			Expect(stat.Details.Cmd).To(Equal("cmd-3"))
			Expect(stat.Details.Running).To(BeTrue())
			produceJSON(ctx, producer, topic, "", map[string]any{"ts": 30e9, "v": 3.0})
			Expect(floats(expectStored(ctx, data.Key(), 1))).To(Equal([]float64{3}))
		},
		Entry("failed fetch", failFetch),
		Entry("failed write", failWrite),
	)

	DescribeTable("Should release its channels when the consumer fails",
		func(ctx SpecContext, fail func(context.Context, string)) {
			index, data := createIndexed(ctx, telem.Float64T)
			dev := createCluster(ctx, clusterProperties())
			topic := newTopic()
			dt, t := configure(ctx, kafka.ReadConfig{
				Device: new(dev.Key),
				Topics: oneTopic(topic, stampedRecords(ctx, index, data)),
			})
			start(ctx, dt, t)
			fail(ctx, topic)
			Eventually(func() error {
				w, err := framerSvc.OpenWriter(ctx, framer.WriterConfig{
					Keys:              channel.Keys{index.Key(), data.Key()},
					Start:             telem.Now(),
					ErrOnUnauthorized: new(true),
					ControlSubject:    testSubject,
				})
				if err != nil {
					return err
				}
				return w.Close()
			}).WithTimeout(15 * time.Second).Should(Succeed())
			// A failed write releases the channels before the task reports the failure,
			// and a start acknowledges a consumer that has not reported one.
			Eventually(func() bool { return taskStatus(ctx, t).Details.Running }).
				WithTimeout(15 * time.Second).Should(BeFalse())
			dropRecords(ctx, topic)
			start(ctx, dt, t)
		},
		Entry("failed fetch", failFetch),
		Entry("failed write", failWrite),
	)

	DescribeTable("Should consume again when started after the consumer fails",
		func(ctx SpecContext, fail func(context.Context, string)) {
			index, data := createIndexed(ctx, telem.Float64T)
			dev := createCluster(ctx, clusterProperties())
			topic := newTopic()
			dt, t := configure(ctx, kafka.ReadConfig{
				Device: new(dev.Key),
				Topics: oneTopic(topic, stampedRecords(ctx, index, data)),
			})
			start(ctx, dt, t)
			fail(ctx, topic)
			Eventually(func(g Gomega) {
				stat := taskStatus(ctx, t)
				g.Expect(stat.Variant).To(Equal(status.VariantError))
				g.Expect(stat.Message).To(Equal("Failed to run task"))
				g.Expect(stat.Details.Running).To(BeFalse())
			}).WithTimeout(15 * time.Second).Should(Succeed())
			dropRecords(ctx, topic)
			start(ctx, dt, t)
			produceJSON(ctx, producer, topic, "", map[string]any{"ts": 10e9, "v": 1.0})
			Expect(floats(expectStored(ctx, data.Key(), 1))).To(Equal([]float64{1}))
		},
		Entry("failed fetch", failFetch),
		Entry("failed write", failWrite),
	)

	It("Should name the topics of the task when the consumer fails to join its group",
		func(ctx SpecContext) {
			index, data := createIndexed(ctx, telem.Float64T)
			dev := createCluster(ctx, clusterProperties())
			topic := newTopic()
			dt, t := configure(ctx, kafka.ReadConfig{
				Device: new(dev.Key),
				Topics: oneTopic(topic, stampedRecords(ctx, index, data)),
			})
			DeferCleanup(cluster.Fault(kfake.Fault{
				Keys:  []kmsg.Key{kmsg.JoinGroup},
				Group: "kafka-" + t.Key.String(),
				Err:   kerr.GroupAuthorizationFailed,
			}).Remove)
			// The join can fail before the start status is read, so only the failure
			// status is checked.
			cmd := task.Command{Task: t.Key, Type: "start", Key: "cmd-2"}
			Expect(dt.Exec(ctx, cmd)).To(Succeed())
			Eventually(func(g Gomega) {
				stat := taskStatus(ctx, t)
				g.Expect(stat.Message).To(Equal("Failed to run task"))
				g.Expect(stat.Description).To(Equal("consuming " + topic +
					": unable to join group session: GROUP_AUTHORIZATION_FAILED: Not " +
					"authorized to access group: Group authorization failed."))
			}).WithTimeout(15 * time.Second).Should(Succeed())
		},
	)

	DescribeTable("Should keep the error status when stopped after the consumer fails",
		func(ctx SpecContext, fail func(context.Context, string)) {
			index, data := createIndexed(ctx, telem.Float64T)
			dev := createCluster(ctx, clusterProperties())
			topic := newTopic()
			dt, t := configure(ctx, kafka.ReadConfig{
				Device: new(dev.Key),
				Topics: oneTopic(topic, stampedRecords(ctx, index, data)),
			})
			start(ctx, dt, t)
			fail(ctx, topic)
			Eventually(func() string { return taskStatus(ctx, t).Message }).
				WithTimeout(15 * time.Second).Should(Equal("Failed to run task"))
			Expect(dt.Exec(ctx, task.Command{Task: t.Key, Type: "stop", Key: "cmd-3"})).
				To(Succeed())
			stat := taskStatus(ctx, t)
			Expect(stat.Message).To(Equal("Failed to run task"))
			Expect(stat.Variant).To(Equal(status.VariantError))
			Expect(stat.Details.Running).To(BeFalse())
			Expect(stat.Details.Cmd).To(Equal("cmd-3"))
		},
		Entry("failed fetch", failFetch),
		Entry("failed write", failWrite),
	)

	It("Should resume consuming without duplicates when the cluster comes back",
		func(ctx SpecContext) {
			broker := MustSucceed(newFakeCluster(kfake.NumBrokers(1)))
			DeferCleanup(broker.Close)
			addr := broker.ListenAddrs()[0]
			index, data := createIndexed(ctx, telem.Float64T)
			dev := createCluster(ctx, kafka.Properties{Brokers: []string{addr}})
			topic := uniqueTopic()
			Expect(broker.CreateTopic(topic, 1, nil)).To(Succeed())
			dt, t := configure(ctx, kafka.ReadConfig{
				Device: new(dev.Key),
				Topics: oneTopic(topic, unstampedRecords(ctx, data)),
			})
			start(ctx, dt, t)
			produce := func(ms int64, v float64) {
				GinkgoHelper()
				pr := MustSucceed(kgo.NewClient(kgo.SeedBrokers(addr)))
				defer pr.Close()
				Expect(pr.ProduceSync(ctx, &kgo.Record{
					Topic:     topic,
					Value:     MustSucceed(json.Marshal(map[string]any{"v": v})),
					Timestamp: time.UnixMilli(ms),
				}).FirstErr()).To(Succeed())
			}
			// The outage starts before the offset commits, so the rejoined group
			// replays this record.
			produce(10_000, 1)
			expectStored(ctx, data.Key(), 1)
			rejoined := broker.Fault(kfake.Fault{
				Keys:    []kmsg.Key{kmsg.SyncGroup},
				Observe: true,
				Count:   -1,
			})
			restore := cutConnections(broker)
			Eventually(func() string { return taskStatus(ctx, t).Message }).
				WithTimeout(15 * time.Second).
				Should(Equal("Lost connection to cluster"))
			stat := taskStatus(ctx, t)
			Expect(stat.Variant).To(Equal(status.VariantWarning))
			Expect(stat.Details.Running).To(BeTrue())
			restore()
			Eventually(rejoined.Hits).
				WithTimeout(15 * time.Second).Should(BeNumerically(">", 0))
			produce(11_000, 2)
			Expect(floats(expectStored(ctx, data.Key(), 2))).To(Equal([]float64{1, 2}))
			Expect(timestamps(stored(ctx, index.Key()))).To(Equal(
				[]telem.TimeStamp{10 * telem.SecondTS, 11 * telem.SecondTS},
			))
			Eventually(func() string { return taskStatus(ctx, t).Message }).
				Should(Equal("Started task"))
			stat = taskStatus(ctx, t)
			Expect(stat.Variant).To(Equal(status.VariantSuccess))
			Expect(stat.Details.Running).To(BeTrue())
			// The offsets commit on stop, which needs the cluster cleanup closes.
			Expect(dt.Stop(ctx)).To(Succeed())
		},
	)

	It("Should report a record skipped in the first poll after reconnecting",
		func(ctx SpecContext) {
			broker := MustSucceed(newFakeCluster(kfake.NumBrokers(1)))
			DeferCleanup(broker.Close)
			addr := broker.ListenAddrs()[0]
			index, data := createIndexed(ctx, telem.Float64T)
			dev := createCluster(ctx, kafka.Properties{Brokers: []string{addr}})
			topic := uniqueTopic()
			Expect(broker.CreateTopic(topic, 1, nil)).To(Succeed())
			dt, t := configure(ctx, kafka.ReadConfig{
				Device: new(dev.Key),
				Topics: oneTopic(topic, stampedRecords(ctx, index, data)),
			})
			start(ctx, dt, t)
			produce := func(doc map[string]any) {
				GinkgoHelper()
				pr := MustSucceed(kgo.NewClient(kgo.SeedBrokers(addr)))
				defer pr.Close()
				produceJSON(ctx, pr, topic, "", doc)
			}
			produce(map[string]any{"ts": 5e9})
			Eventually(func() string { return taskStatus(ctx, t).Message }).
				WithTimeout(15 * time.Second).Should(Equal("Skipped 1 of 1 record"))
			restore := cutConnections(broker)
			Eventually(func() string { return taskStatus(ctx, t).Message }).
				WithTimeout(15 * time.Second).
				Should(Equal("Lost connection to cluster"))
			restore()
			produce(map[string]any{"ts": 11e9})
			produce(map[string]any{"ts": 12e9, "v": 1.0})
			Expect(floats(expectStored(ctx, data.Key(), 1))).To(Equal([]float64{1}))
			// The rejoined group may replay the first skipped record too.
			stat := taskStatus(ctx, t)
			Expect(stat.Message).To(HavePrefix("Skipped"))
			Expect(stat.Description).
				To(HavePrefix("Record value: field v: no value at /v: validation error " +
					"(topic " + topic + ", partition 0, offset "))
			Expect(stat.Variant).To(Equal(status.VariantWarning))
			Expect(stat.Details.Running).To(BeTrue())
			// The offsets commit on stop, which needs the cluster cleanup closes.
			Expect(dt.Stop(ctx)).To(Succeed())
		},
	)

	It("Should count the records it reads and skips", func(ctx SpecContext) {
		index, data := createIndexed(ctx, telem.Float64T)
		dev := createCluster(ctx, clusterProperties())
		topic := newTopic()
		recs := make([]*kgo.Record, 3)
		for i := range recs {
			recs[i] = &kgo.Record{Topic: topic, Value: []byte(`{"ts": 1}`)}
		}
		Expect(producer.ProduceSync(ctx, recs...).FirstErr()).To(Succeed())
		dt, t := configure(ctx, kafka.ReadConfig{
			Device: new(dev.Key),
			Topics: oneTopic(topic, stampedRecords(ctx, index, data)),
		})
		start(ctx, dt, t)
		Eventually(func() string { return taskStatus(ctx, t).Message }).
			WithTimeout(15 * time.Second).Should(Equal("Skipped 3 of 3 records"))
		stat := taskStatus(ctx, t)
		Expect(stat.Description).
			To(Equal("Record value: field v: no value at /v: validation error " +
				"(topic " + topic + ", partition 0, offset 2)."))
		Expect(stat.Details.Data).To(HaveKeyWithValue("stats", SatisfyAll(
			HaveKeyWithValue("read", BeNumerically("==", 3)),
			HaveKeyWithValue("skipped", BeNumerically("==", 3)),
		)))
	})

	It("Should route keyed records to their groups", func(ctx SpecContext) {
		indexA, dataA := createIndexed(ctx, telem.Float64T)
		indexB, dataB := createIndexed(ctx, telem.Float64T)
		a, b := stampedMessage("A", nil), stampedMessage("B", nil)
		ic := createICD(ctx, a, b)
		dev := createCluster(ctx, clusterProperties())
		topic := newTopic()
		dt, t := configure(ctx, kafka.ReadConfig{
			Device: new(dev.Key),
			Topics: oneTopic(topic, []kafka.ReadRecord{
				record("a", ic, read(a, indexA, dataA)),
				record("b", ic, read(b, indexB, dataB)),
			}),
		})
		start(ctx, dt, t)
		produceJSON(ctx, producer, topic, "a", map[string]any{"ts": 10e9, "v": 1.0})
		produceJSON(ctx, producer, topic, "b", map[string]any{"ts": 10e9, "v": 2.0})
		produceJSON(ctx, producer, topic, "c", map[string]any{"ts": 10e9, "v": 3.0})
		Expect(floats(expectStored(ctx, dataA.Key(), 1))).To(Equal([]float64{1}))
		Expect(floats(expectStored(ctx, dataB.Key(), 1))).To(Equal([]float64{2}))
		Expect(taskStatus(ctx, t).Variant).To(Equal(status.VariantSuccess))
	})

	It("Should answer start with an error when a none start offset has no commit",
		func(ctx SpecContext) {
			index, data := createIndexed(ctx, telem.Float64T)
			dev := createCluster(ctx, clusterProperties())
			t := newTask(ctx, kafka.ReadTaskType, kafka.ReadConfig{
				Device: new(dev.Key),
				Topics: oneTopic(
					newTopic(),
					stampedRecords(ctx, index, data),
				),
				StartOffset: kafka.StartOffsetNone,
			})
			dt := MustSucceed(f.ConfigureTask(ctx, t, "cmd-1"))
			DeferCleanup(func(ctx SpecContext) { Expect(dt.Stop(ctx)).To(Succeed()) })
			StartRun(dt.Run)
			Expect(dt.Exec(ctx, task.Command{
				Task: t.Key, Type: "start", Key: "cmd-2",
			})).To(Succeed())
			stat := taskStatus(ctx, t)
			Expect(stat.Variant).To(Equal(status.VariantError))
			Expect(stat.Description).To(ContainSubstring("no committed offset"))
			Expect(stat.Details.Running).To(BeFalse())
		},
	)

	It("Should return the error from Exec for a start it could not answer",
		func(ctx SpecContext) {
			index, data := createIndexed(ctx, telem.Float64T)
			dev := createCluster(ctx, clusterProperties())
			t := newTask(ctx, kafka.ReadTaskType, kafka.ReadConfig{
				Device: new(dev.Key),
				Topics: oneTopic(
					newTopic(),
					stampedRecords(ctx, index, data),
				),
				StartOffset: kafka.StartOffsetEarliest,
			})
			dt := MustSucceed(f.ConfigureTask(ctx, t, "cmd-1"))
			DeferCleanup(func(ctx SpecContext) { Expect(dt.Stop(ctx)).To(Succeed()) })
			StartRun(dt.Run)
			Expect(dt.Exec(hookkv.WithHook(ctx, refuse), task.Command{
				Task: t.Key, Type: "start", Key: "cmd-2",
			})).To(MatchError(errCommit))
			w := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
				Keys:              channel.Keys{index.Key(), data.Key()},
				Start:             telem.Now(),
				ErrOnUnauthorized: new(true),
				ControlSubject:    testSubject,
			}))
			Expect(w.Close()).To(Succeed())
		},
	)

	It("Should start with a none start offset once the group has a commit",
		func(ctx SpecContext) {
			index, data := createIndexed(ctx, telem.Float64T)
			dev := createCluster(ctx, clusterProperties())
			topic := newTopic()
			cfg := kafka.ReadConfig{
				Device: new(dev.Key),
				Topics: oneTopic(topic, stampedRecords(ctx, index, data)),
				Group:  "group-" + topic,
			}
			dt, t := configure(ctx, cfg)
			start(ctx, dt, t)
			produceJSON(ctx, producer, topic, "", map[string]any{"ts": 10e9, "v": 1.0})
			expectStored(ctx, data.Key(), 1)
			Expect(dt.Stop(ctx)).To(Succeed())

			cfg.StartOffset = kafka.StartOffsetNone
			dt2, t2 := configure(ctx, cfg)
			start(ctx, dt2, t2)
			produceJSON(ctx, producer, topic, "", map[string]any{"ts": 11e9, "v": 2.0})
			Expect(floats(expectStored(ctx, data.Key(), 2))).To(Equal([]float64{1, 2}))
		},
	)

	// stampedTopic returns a topic named name with one record that writes the stamp of
	// each record value to index and its value to data.
	stampedTopic := func(
		ctx context.Context,
		key, name string,
		index, data channel.Channel,
	) kafka.ReadTopic {
		GinkgoHelper()
		records := stampedRecords(ctx, index, data)
		records[0].Key = "r-" + key
		return kafka.ReadTopic{Key: key, Name: name, Records: records}
	}

	It("Should resume each topic from its own committed offset after a restart",
		func(ctx SpecContext) {
			firstIndex, firstData := createIndexed(ctx, telem.Float64T)
			secondIndex, secondData := createIndexed(ctx, telem.Float64T)
			dev := createCluster(ctx, clusterProperties())
			first, second := newTopic(), newTopic()
			dt, t := configure(ctx, kafka.ReadConfig{
				Device: new(dev.Key),
				Topics: []kafka.ReadTopic{
					stampedTopic(ctx, "t1", first, firstIndex, firstData),
					stampedTopic(ctx, "t2", second, secondIndex, secondData),
				},
			})
			start(ctx, dt, t)
			produceJSON(ctx, producer, first, "", map[string]any{"ts": 10e9, "v": 1.0})
			produceJSON(ctx, producer, second, "", map[string]any{"ts": 10e9, "v": 2.0})
			expectStored(ctx, firstData.Key(), 1)
			expectStored(ctx, secondData.Key(), 1)
			Expect(dt.Stop(ctx)).To(Succeed())
			produceJSON(ctx, producer, first, "", map[string]any{"ts": 11e9, "v": 3.0})
			produceJSON(ctx, producer, second, "", map[string]any{"ts": 12e9, "v": 4.0})
			produceJSON(ctx, producer, second, "", map[string]any{"ts": 13e9, "v": 5.0})
			start(ctx, dt, t)
			Expect(floats(expectStored(ctx, firstData.Key(), 2))).
				To(Equal([]float64{1, 3}))
			Expect(floats(expectStored(ctx, secondData.Key(), 3))).
				To(Equal([]float64{2, 4, 5}))
		},
	)

	It(
		"Should fail a none start offset when one topic has no commit",
		func(ctx SpecContext) {
			firstIndex, firstData := createIndexed(ctx, telem.Float64T)
			secondIndex, secondData := createIndexed(ctx, telem.Float64T)
			dev := createCluster(ctx, clusterProperties())
			first, second := newTopic(), newTopic()
			group := "group-" + newTopic()
			committed := stampedTopic(ctx, "t1", first, firstIndex, firstData)
			dt, t := configure(ctx, kafka.ReadConfig{
				Device: new(dev.Key),
				Topics: []kafka.ReadTopic{committed},
				Group:  group,
			})
			start(ctx, dt, t)
			produceJSON(ctx, producer, first, "", map[string]any{"ts": 10e9, "v": 1.0})
			expectStored(ctx, firstData.Key(), 1)
			Expect(dt.Stop(ctx)).To(Succeed())

			t2 := newTask(ctx, kafka.ReadTaskType, kafka.ReadConfig{
				Device: new(dev.Key),
				Topics: []kafka.ReadTopic{
					committed,
					stampedTopic(ctx, "t2", second, secondIndex, secondData),
				},
				Group:       group,
				StartOffset: kafka.StartOffsetNone,
			})
			dt2 := MustSucceed(f.ConfigureTask(ctx, t2, "cmd-1"))
			DeferCleanup(func(ctx SpecContext) { Expect(dt2.Stop(ctx)).To(Succeed()) })
			StartRun(dt2.Run)
			Expect(dt2.Exec(ctx, task.Command{
				Task: t2.Key, Type: "start", Key: "cmd-2",
			})).To(Succeed())
			stat := taskStatus(ctx, t2)
			Expect(stat.Variant).To(Equal(status.VariantError))
			Expect(stat.Description).To(ContainSubstring("no committed offset"))
			Expect(stat.Description).To(ContainSubstring(second))
			Expect(stat.Description).ToNot(ContainSubstring(first))
			Expect(stat.Details.Running).To(BeFalse())
		},
	)

	It("Should skip a record that is not JSON", func(ctx SpecContext) {
		index, data := createIndexed(ctx, telem.Float64T)
		dev := createCluster(ctx, clusterProperties())
		topic := newTopic()
		dt, t := configure(ctx, kafka.ReadConfig{
			Device: new(dev.Key),
			Topics: oneTopic(topic, stampedRecords(ctx, index, data)),
		})
		start(ctx, dt, t)
		rec := &kgo.Record{Topic: topic, Value: []byte("{")}
		Expect(producer.ProduceSync(ctx, rec).FirstErr()).To(Succeed())
		Eventually(func() string { return taskStatus(ctx, t).Description }).
			WithTimeout(15 * time.Second).
			Should(Equal("Record value: jsontext: unexpected EOF after offset 1: " +
				"validation error (topic " + topic + ", partition 0, offset 0)."))
		produceJSON(ctx, producer, topic, "", map[string]any{"ts": 10e9, "v": 1.0})
		Expect(floats(expectStored(ctx, data.Key(), 1))).To(Equal([]float64{1}))
	})

	It("Should skip a record that repeats a field's value", func(ctx SpecContext) {
		index, data := createIndexed(ctx, telem.Float64T)
		dev := createCluster(ctx, clusterProperties())
		topic := newTopic()
		dt, t := configure(ctx, kafka.ReadConfig{
			Device: new(dev.Key),
			Topics: oneTopic(topic, stampedRecords(ctx, index, data)),
		})
		start(ctx, dt, t)
		rec := &kgo.Record{Topic: topic, Value: []byte(`{"ts":10e9,"v":1,"v":2}`)}
		Expect(producer.ProduceSync(ctx, rec).FirstErr()).To(Succeed())
		Eventually(func() string { return taskStatus(ctx, t).Description }).
			WithTimeout(15 * time.Second).
			Should(ContainSubstring("duplicate value at /v"))
		produceJSON(ctx, producer, topic, "", map[string]any{"ts": 11e9, "v": 3.0})
		Expect(floats(expectStored(ctx, data.Key(), 1))).To(Equal([]float64{3}))
	})

	It("Should write one poll's partitions in timestamp order", func(ctx SpecContext) {
		index, data := createIndexed(ctx, telem.Float64T)
		dev := createCluster(ctx, clusterProperties())
		topic := uniqueTopic()
		Expect(cluster.CreateTopic(topic, 2, nil)).To(Succeed())
		partitioned := newKafkaClient(kgo.RecordPartitioner(kgo.ManualPartitioner()))
		record := func(partition int32, stamp, value float64) *kgo.Record {
			GinkgoHelper()
			doc := map[string]any{"ts": stamp, "v": value}
			return &kgo.Record{
				Topic:     topic,
				Partition: partition,
				Value:     MustSucceed(json.Marshal(doc)),
			}
		}
		// Producing before the start puts both partitions in the task's first poll.
		Expect(partitioned.ProduceSync(ctx,
			record(0, 10e9, 1),
			record(0, 12e9, 3),
			record(1, 11e9, 2),
			record(1, 13e9, 4),
		).FirstErr()).To(Succeed())
		// A consumer fetches as soon as one partition's offset loads, so only a fetch
		// of both is served. A response with no session makes the next fetch name them
		// all.
		id := topicID(ctx, producer, topic)
		control(
			kmsg.Fetch,
			func(req kmsg.Request) (kmsg.Response, error, bool) {
				fetch, ok := req.(*kmsg.FetchRequest)
				if !ok {
					return nil, errors.Newf("fetch request is a %T", req), true
				}
				i := slices.IndexFunc(
					fetch.Topics,
					func(rt kmsg.FetchRequestTopic) bool {
						return rt.TopicID == id || rt.Topic == topic
					},
				)
				if i == -1 {
					return nil, nil, false
				}
				if len(fetch.Topics[i].Partitions) == 2 {
					cluster.DropControl()
					return nil, nil, false
				}
				cluster.KeepControl()
				return req.ResponseKind(), nil, true
			},
		)
		dt, t := configure(ctx, kafka.ReadConfig{
			Device: new(dev.Key),
			Topics: oneTopic(topic, stampedRecords(ctx, index, data)),
		})
		start(ctx, dt, t)
		Expect(floats(expectStored(ctx, data.Key(), 4))).
			To(Equal([]float64{1, 2, 3, 4}))
		Expect(timestamps(stored(ctx, index.Key()))).To(Equal([]telem.TimeStamp{
			10 * telem.SecondTS,
			11 * telem.SecondTS,
			12 * telem.SecondTS,
			13 * telem.SecondTS,
		}))
	})

	It("Should read a record that repeats a name no field addresses",
		func(ctx SpecContext) {
			index, data := createIndexed(ctx, telem.Float64T)
			dev := createCluster(ctx, clusterProperties())
			topic := newTopic()
			dt, t := configure(ctx, kafka.ReadConfig{
				Device: new(dev.Key),
				Topics: oneTopic(topic, stampedRecords(ctx, index, data)),
			})
			start(ctx, dt, t)
			rec := &kgo.Record{
				Topic: topic,
				Value: []byte(`{"ts":10e9,"x":1,"x":2,"v":1.5}`),
			}
			Expect(producer.ProduceSync(ctx, rec).FirstErr()).To(Succeed())
			Expect(floats(expectStored(ctx, data.Key(), 1))).To(Equal([]float64{1.5}))
		},
	)

	It("Should resolve array indexes and escaped tokens in pointers",
		func(ctx SpecContext) {
			index, data := createIndexed(ctx, telem.Float64T)
			dev := createCluster(ctx, clusterProperties())
			topic := newTopic()
			m := jsonMessage("Reading", nil,
				jsonField("ts", "/t~1s", icd.TimestampJSONField{TimeFormat: unixNs}),
				jsonField("v", "/vals/1", icd.FloatJSONField{}),
			)
			dt, t := configure(ctx, kafka.ReadConfig{
				Device: new(dev.Key),
				Topics: oneTopic(topic, single(ctx, m, index, data)),
			})
			start(ctx, dt, t)
			produceJSON(ctx, producer, topic, "", map[string]any{
				"t/s": 10e9, "vals": []any{1.0, 2.5},
			})
			Expect(floats(expectStored(ctx, data.Key(), 1))).To(Equal([]float64{2.5}))
			Expect(timestamps(stored(ctx, index.Key()))).
				To(Equal([]telem.TimeStamp{10 * telem.SecondTS}))
		},
	)

	It("Should not read an array index written with a leading zero",
		func(ctx SpecContext) {
			index, data := createIndexed(ctx, telem.Float64T)
			dev := createCluster(ctx, clusterProperties())
			topic := newTopic()
			m := jsonMessage("Reading", nil,
				jsonField("ts", "/ts", icd.TimestampJSONField{TimeFormat: unixNs}),
				jsonField("v", "/vals/01", icd.FloatJSONField{}),
			)
			dt, t := configure(ctx, kafka.ReadConfig{
				Device: new(dev.Key),
				Topics: oneTopic(topic, single(ctx, m, index, data)),
			})
			start(ctx, dt, t)
			produceJSON(ctx, producer, topic, "", map[string]any{
				"ts": 10e9, "vals": []any{1.0, 2.5},
			})
			Eventually(func() string { return taskStatus(ctx, t).Description }).
				WithTimeout(15 * time.Second).
				Should(Equal(
					"Record value: field v: no value at /vals/01: validation error " +
						"(topic " + topic + ", partition 0, offset 0).",
				))
		},
	)

	It("Should store a nested JSON value in a JSON channel", func(ctx SpecContext) {
		index, data := createIndexed(ctx, telem.JSONT)
		dev := createCluster(ctx, clusterProperties())
		topic := newTopic()
		m := jsonMessage("Reading", nil,
			jsonField("ts", "/ts", icd.TimestampJSONField{TimeFormat: unixNs}),
			jsonField("v", "/v", icd.JSONJSONField{}),
		)
		dt, t := configure(ctx, kafka.ReadConfig{
			Device: new(dev.Key),
			Topics: oneTopic(topic, single(ctx, m, index, data)),
		})
		start(ctx, dt, t)
		doc := map[string]any{"mode": "auto", "limits": []any{1, 2.5}}
		produceJSON(ctx, producer, topic, "", map[string]any{"ts": 10e9, "v": doc})
		// Members of a marshaled map come in no fixed order.
		got := jsontext.Value(expectStored(ctx, data.Key(), 1).At(0))
		Expect(got.Canonicalize()).To(Succeed())
		Expect(string(got)).To(Equal(`{"limits":[1,2.5],"mode":"auto"}`))
	})

	Context("Records that convert differently within one poll", func() {
		// startText starts a task that reads /s into a string channel and /v into a
		// float channel on one index, after records are produced, so they share a poll.
		startText := func(
			ctx context.Context,
			records ...*kgo.Record,
		) (data, text channel.Channel) {
			GinkgoHelper()
			var index channel.Channel
			index, data = createIndexed(ctx, telem.Float64T)
			text = channel.Channel{
				Name:       data.Name + "_text",
				DataType:   telem.StringT,
				LocalIndex: index.LocalKey,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).Create(ctx, &text)
			})).To(Succeed())
			m := jsonMessage("Reading", nil,
				jsonField("ts", "/ts", icd.TimestampJSONField{TimeFormat: unixNs}),
				jsonField("s", "/s", icd.StringJSONField{}),
				jsonField("v", "/v", icd.FloatJSONField{}),
			)
			dev := createCluster(ctx, clusterProperties())
			topic := newTopic()
			for _, rec := range records {
				rec.Topic = topic
			}
			Expect(producer.ProduceSync(ctx, records...).FirstErr()).To(Succeed())
			dt, t := configure(ctx, kafka.ReadConfig{
				Device: new(dev.Key),
				Topics: oneTopic(topic, single(ctx, m, index, text, data)),
			})
			start(ctx, dt, t)
			return data, text
		}

		texts := func(s telem.Series) []string {
			var out []string
			for sample := range s.Samples() {
				out = append(out, string(sample))
			}
			return out
		}

		It("Should drop every sample of a record that fails on a later field",
			func(ctx SpecContext) {
				data, text := startText(ctx,
					&kgo.Record{Value: []byte(`{"ts":10e9,"s":"first","v":1}`)},
					&kgo.Record{Value: []byte(`{"ts":11e9,"s":"bad","v":"none"}`)},
					&kgo.Record{Value: []byte(`{"ts":12e9,"s":"last","v":3}`)},
				)
				Expect(
					floats(expectStored(ctx, data.Key(), 2)),
				).To(Equal([]float64{1, 3}))
				Expect(texts(expectStored(ctx, text.Key(), 2))).
					To(Equal([]string{"first", "last"}))
			},
		)

		It("Should reorder samples of varying size by timestamp",
			func(ctx SpecContext) {
				data, text := startText(ctx,
					&kgo.Record{Value: []byte(`{"ts":12e9,"s":"c","v":3}`)},
					&kgo.Record{Value: []byte(`{"ts":10e9,"s":"longest","v":1}`)},
					&kgo.Record{Value: []byte(`{"ts":11e9,"s":"\u00e9\n","v":2}`)},
				)
				Expect(floats(expectStored(ctx, data.Key(), 3))).
					To(Equal([]float64{1, 2, 3}))
				Expect(texts(expectStored(ctx, text.Key(), 3))).
					To(Equal([]string{"longest", "é\n", "c"}))
			},
		)
	})

	It("Should match an object member whose name holds an escape",
		func(ctx SpecContext) {
			index, data := createIndexed(ctx, telem.Float64T)
			dev := createCluster(ctx, clusterProperties())
			topic := newTopic()
			dt, t := configure(ctx, kafka.ReadConfig{
				Device: new(dev.Key),
				Topics: oneTopic(topic, stampedRecords(ctx, index, data)),
			})
			start(ctx, dt, t)
			rec := &kgo.Record{Topic: topic, Value: []byte(`{"ts":10e9,"\u0076":2.5}`)}
			Expect(producer.ProduceSync(ctx, rec).FirstErr()).To(Succeed())
			Expect(floats(expectStored(ctx, data.Key(), 1))).To(Equal([]float64{2.5}))
		},
	)

	It("Should read a value inside another field's value", func(ctx SpecContext) {
		index, data := createIndexed(ctx, telem.JSONT)
		inner := channel.Channel{
			Name:       data.Name + "_inner",
			DataType:   telem.Float64T,
			LocalIndex: index.LocalKey,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return channelSvc.NewWriter(tx).Create(ctx, &inner)
		})).To(Succeed())
		m := jsonMessage("Reading", nil,
			jsonField("ts", "/ts", icd.TimestampJSONField{TimeFormat: unixNs}),
			jsonField("v", "/v", icd.JSONJSONField{}),
			jsonField("inner", "/v/a/b", icd.FloatJSONField{}),
		)
		dev := createCluster(ctx, clusterProperties())
		topic := newTopic()
		dt, t := configure(ctx, kafka.ReadConfig{
			Device: new(dev.Key),
			Topics: oneTopic(topic, single(ctx, m, index, data, inner)),
		})
		start(ctx, dt, t)
		rec := &kgo.Record{
			Topic: topic,
			Value: []byte(`{"ts":10e9,"v": { "a": { "b": 7.5 } } }`),
		}
		Expect(producer.ProduceSync(ctx, rec).FirstErr()).To(Succeed())
		Expect(floats(expectStored(ctx, inner.Key(), 1))).To(Equal([]float64{7.5}))
		Expect(string(expectStored(ctx, data.Key(), 1).At(0))).
			To(Equal(`{"a":{"b":7.5}}`))
	})

	// startTyped starts a task that reads /ts in format, and /v as a field of variant v
	// into a new channel of dt.
	startTyped := func(
		ctx context.Context,
		dt telem.DataType,
		format payload.TimeFormat,
		v icd.JSONFieldVariant,
	) (index, data channel.Channel, t task.Task, topic string) {
		GinkgoHelper()
		index, data = createIndexed(ctx, dt)
		m := jsonMessage("Reading", nil,
			jsonField("ts", "/ts", icd.TimestampJSONField{TimeFormat: format}),
			jsonField("v", "/v", v),
		)
		dev := createCluster(ctx, clusterProperties())
		topic = newTopic()
		var dtask driver.Task
		dtask, t = configure(ctx, kafka.ReadConfig{
			Device: new(dev.Key),
			Topics: oneTopic(topic, single(ctx, m, index, data)),
		})
		start(ctx, dtask, t)
		return index, data, t, topic
	}

	It("Should convert the record value into the data type of the channel",
		func(ctx SpecContext) {
			index, data, _, topic := startTyped(
				ctx,
				telem.Int16T,
				payload.TimeFormatUnixMs,
				icd.IntegerJSONField{},
			)
			produceJSON(
				ctx,
				producer,
				topic,
				"",
				map[string]any{"ts": 10_000, "v": -300},
			)
			Expect(expectStored(ctx, data.Key(), 1).Data).
				To(Equal(telem.NewSeriesV[int16](-300).Data))
			Expect(timestamps(stored(ctx, index.Key()))).
				To(Equal([]telem.TimeStamp{10 * telem.SecondTS}))
		},
	)

	It(
		"Should skip a record whose value the channel cannot hold",
		func(ctx SpecContext) {
			_, _, t, topic := startTyped(
				ctx,
				telem.Uint8T,
				unixNs,
				icd.UnsignedJSONField{},
			)
			produceJSON(ctx, producer, topic, "", map[string]any{"ts": 10e9, "v": 256})
			Eventually(func() string { return taskStatus(ctx, t).Description }).
				WithTimeout(15 * time.Second).
				Should(Equal("Record value: field v: 256 is out of range for uint8: " +
					"validation error (topic " + topic + ", partition 0, offset 0)."))
			stat := taskStatus(ctx, t)
			Expect(stat.Variant).To(Equal(status.VariantWarning))
			Expect(stat.Details.Running).To(BeTrue())
		},
	)

	Context("ICD messages", func() {
		// typed returns the match rule that a record value with /type equal to value
		// meets.
		typed := func(value string) *icd.JSONMatch {
			return &icd.JSONMatch{Variant: icd.StringJSONMatch{
				JSONBaseMatch: icd.JSONBaseMatch{Pointer: "/type"},
				Value:         value,
			}}
		}

		It("Should read each record value as the message whose match rule it meets",
			func(ctx SpecContext) {
				temp := stampedMessage("Temperature", typed("temp"))
				pressure := stampedMessage("Pressure", typed("pressure"))
				ic := createICD(ctx, temp, pressure)
				tempIndex, tempData := createIndexed(ctx, telem.Float64T)
				pressureIndex, pressureData := createIndexed(ctx, telem.Float64T)
				dev := createCluster(ctx, clusterProperties())
				topic := newTopic()
				dt, t := configure(ctx, kafka.ReadConfig{
					Device: new(dev.Key),
					Topics: oneTopic(topic, []kafka.ReadRecord{record("", ic,
						read(temp, tempIndex, tempData),
						read(pressure, pressureIndex, pressureData),
					)}),
				})
				start(ctx, dt, t)
				produceJSON(ctx, producer, topic, "",
					map[string]any{"type": "temp", "ts": 10e9, "v": 21.5})
				produceJSON(ctx, producer, topic, "",
					map[string]any{"type": "pressure", "ts": 10e9, "v": 101.3})
				produceJSON(ctx, producer, topic, "",
					map[string]any{"type": "temp", "ts": 11e9, "v": 22.0})
				Expect(floats(expectStored(ctx, tempData.Key(), 2))).
					To(Equal([]float64{21.5, 22}))
				Expect(floats(expectStored(ctx, pressureData.Key(), 1))).
					To(Equal([]float64{101.3}))
				Expect(timestamps(expectStored(ctx, pressureIndex.Key(), 1))).
					To(Equal([]telem.TimeStamp{10 * telem.SecondTS}))
			},
		)

		It("Should skip a record value that matches no message", func(ctx SpecContext) {
			temp := stampedMessage("Temperature", typed("temp"))
			ic := createICD(ctx, temp)
			index, data := createIndexed(ctx, telem.Float64T)
			dev := createCluster(ctx, clusterProperties())
			topic := newTopic()
			dt, t := configure(ctx, kafka.ReadConfig{
				Device: new(dev.Key),
				Topics: oneTopic(
					topic, []kafka.ReadRecord{record("", ic, read(temp, index, data))},
				),
			})
			start(ctx, dt, t)
			produceJSON(ctx, producer, topic, "",
				map[string]any{"type": "humidity", "ts": 10e9, "v": 40.0})
			produceJSON(ctx, producer, topic, "",
				map[string]any{"type": "temp", "ts": 11e9, "v": 21.5})
			Expect(floats(expectStored(ctx, data.Key(), 1))).To(Equal([]float64{21.5}))
			Eventually(func() string { return taskStatus(ctx, t).Description }).
				Should(ContainSubstring("Record value matches no message"))
		})

		It("Should read every topic and route each record key by its topic",
			func(ctx SpecContext) {
				m := stampedMessage("Reading", nil)
				ic := createICD(ctx, m)
				firstIndex, firstData := createIndexed(ctx, telem.Float64T)
				secondIndex, secondData := createIndexed(ctx, telem.Float64T)
				first, second := newTopic(), newTopic()
				firstRec := record("pump", ic, read(m, firstIndex, firstData))
				secondRec := record("pump", ic, read(m, secondIndex, secondData))
				firstRec.Key, secondRec.Key = "r1", "r2"
				dev := createCluster(ctx, clusterProperties())
				dt, t := configure(ctx, kafka.ReadConfig{
					Device: new(dev.Key),
					Topics: []kafka.ReadTopic{
						{Key: "t1", Name: first, Records: []kafka.ReadRecord{firstRec}},
						{
							Key:     "t2",
							Name:    second,
							Records: []kafka.ReadRecord{secondRec},
						},
					},
				})
				start(ctx, dt, t)
				produceJSON(
					ctx,
					producer,
					first,
					"pump",
					map[string]any{"ts": 10e9, "v": 1.0},
				)
				produceJSON(
					ctx,
					producer,
					second,
					"pump",
					map[string]any{"ts": 10e9, "v": 2.0},
				)
				Expect(floats(expectStored(ctx, firstData.Key(), 1))).
					To(Equal([]float64{1}))
				Expect(floats(expectStored(ctx, secondData.Key(), 1))).
					To(Equal([]float64{2}))
			},
		)

		It("Should not consume a topic whose records are all disabled",
			func(ctx SpecContext) {
				m := stampedMessage("Reading", nil)
				ic := createICD(ctx, m)
				index, data := createIndexed(ctx, telem.Float64T)
				offIndex, offData := createIndexed(ctx, telem.Float64T)
				on, off := newTopic(), newTopic()
				offRec := record("", ic, read(m, offIndex, offData))
				offRec.Key, offRec.Disabled = "r2", true
				onRec := record("", ic, read(m, index, data))
				onRec.Key = "r1"
				dev := createCluster(ctx, clusterProperties())
				dt, t := configure(ctx, kafka.ReadConfig{
					Device: new(dev.Key),
					Topics: []kafka.ReadTopic{
						{Key: "t1", Name: on, Records: []kafka.ReadRecord{onRec}},
						{Key: "t2", Name: off, Records: []kafka.ReadRecord{offRec}},
					},
				})
				start(ctx, dt, t)
				produceJSON(
					ctx,
					producer,
					off,
					"",
					map[string]any{"ts": 10e9, "v": 1.0},
				)
				produceJSON(ctx, producer, on, "", map[string]any{"ts": 10e9, "v": 2.0})
				Expect(floats(expectStored(ctx, data.Key(), 1))).To(Equal([]float64{2}))
				Expect(stored(ctx, offData.Key()).Len()).To(BeZero())
			},
		)

		It("Should read the records of a disabled record key as unclaimed",
			func(ctx SpecContext) {
				m := stampedMessage("Reading", nil)
				ic := createICD(ctx, m)
				keyedIndex, keyedData := createIndexed(ctx, telem.Float64T)
				index, data := createIndexed(ctx, telem.Float64T)
				keyed := record("a", ic, read(m, keyedIndex, keyedData))
				keyed.Disabled = true
				dev := createCluster(ctx, clusterProperties())
				topic := newTopic()
				dt, t := configure(ctx, kafka.ReadConfig{
					Device: new(dev.Key),
					Topics: oneTopic(topic, []kafka.ReadRecord{
						keyed,
						record("", ic, read(m, index, data)),
					}),
				})
				start(ctx, dt, t)
				produceJSON(
					ctx,
					producer,
					topic,
					"a",
					map[string]any{"ts": 10e9, "v": 1.0},
				)
				Expect(floats(expectStored(ctx, data.Key(), 1))).To(Equal([]float64{1}))
				Expect(stored(ctx, keyedData.Key()).Len()).To(BeZero())
			},
		)

		Context("Messages on two index channels", func() {
			// twoIndexes returns a config that reads a message on topic. Its index
			// field /ts stamps temp, and its field /w is level, on a second index
			// channel that takes the Kafka timestamps. The two index channels commit
			// apart, so a spec waits on each.
			twoIndexes := func(ctx context.Context) (
				cfg kafka.ReadConfig,
				topic string,
				stamped, temp, arrived, level channel.Channel,
			) {
				GinkgoHelper()
				m := jsonMessage("Reading", nil,
					jsonField("ts", "/ts", icd.TimestampJSONField{TimeFormat: unixNs}),
					jsonField("v", "/v", icd.FloatJSONField{}),
					jsonField("w", "/w", icd.FloatJSONField{}),
				)
				stamped, temp = createIndexed(ctx, telem.Float64T)
				arrived, level = createIndexed(ctx, telem.Float64T)
				ts := fieldKey(m, 0)
				topic = newTopic()
				rec := record("", createICD(ctx, m), icd.ReadMessage{
					Message: m.Key,
					Time:    &ts,
					Bindings: []icd.ReadBinding{
						bind(m, 0, stamped), bind(m, 1, temp), bind(m, 2, level),
					},
				})
				cfg = kafka.ReadConfig{
					Device: new(createCluster(ctx, clusterProperties()).Key),
					Topics: oneTopic(topic, []kafka.ReadRecord{rec}),
				}
				return cfg, topic, stamped, temp, arrived, level
			}

			It("Should write a record whose channels are on two index channels",
				func(ctx SpecContext) {
					cfg, topic, stamped, temp, arrived, level := twoIndexes(ctx)
					dt, t := configure(ctx, cfg)
					start(ctx, dt, t)
					produceJSON(ctx, producer, topic, "",
						map[string]any{"ts": 10e9, "v": 1.0, "w": 2.0})
					Expect(floats(expectStored(ctx, level.Key(), 1))).
						To(Equal([]float64{2}))
					Expect(floats(expectStored(ctx, temp.Key(), 1))).
						To(Equal([]float64{1}))
					Expect(timestamps(stored(ctx, stamped.Key()))).
						To(Equal([]telem.TimeStamp{10 * telem.SecondTS}))
					Expect(timestamps(stored(ctx, arrived.Key()))).
						To(ConsistOf(BeNumerically(">", 10*telem.SecondTS)))
				},
			)

			It("Should still write the other index channel of a field that does not "+
				"decode",
				func(ctx SpecContext) {
					cfg, topic, _, temp, _, level := twoIndexes(ctx)
					dt, t := configure(ctx, cfg)
					produceJSON(ctx, producer, topic, "",
						map[string]any{"ts": 10e9, "v": "none", "w": 2.0})
					produceJSON(ctx, producer, topic, "",
						map[string]any{"ts": 11e9, "v": 3.0, "w": 4.0})
					start(ctx, dt, t)
					Expect(floats(expectStored(ctx, level.Key(), 2))).
						To(Equal([]float64{2, 4}))
					Expect(floats(expectStored(ctx, temp.Key(), 1))).
						To(Equal([]float64{3}))
					stat := taskStatus(ctx, t)
					Expect(stat.Message).To(Equal("Skipped 1 of 2 records"))
					Expect(stat.Description).To(Equal(
						`Record value: field v: invalid number "none": validation` +
							" error (topic " + topic + ", partition 0, offset 0).",
					))
				},
			)

			It("Should drop only the index channel whose timestamp is not after the "+
				"last",
				func(ctx SpecContext) {
					cfg, topic, _, temp, _, level := twoIndexes(ctx)
					dt, t := configure(ctx, cfg)
					start(ctx, dt, t)
					produceJSON(ctx, producer, topic, "",
						map[string]any{"ts": 10e9, "v": 1.0, "w": 2.0})
					expectStored(ctx, level.Key(), 1)
					produceJSON(ctx, producer, topic, "",
						map[string]any{"ts": 5e9, "v": 3.0, "w": 4.0})
					Expect(floats(expectStored(ctx, level.Key(), 2))).
						To(Equal([]float64{2, 4}))
					Expect(floats(stored(ctx, temp.Key()))).To(Equal([]float64{1}))
					Expect(
						taskStatus(ctx, t).Message,
					).To(Equal("Skipped 1 of 2 records"))
				},
			)

			It("Should count a record that loses both index channels as one skip",
				func(ctx SpecContext) {
					cfg, topic, _, temp, _, level := twoIndexes(ctx)
					dt, t := configure(ctx, cfg)
					start(ctx, dt, t)
					produceJSON(ctx, producer, topic, "",
						map[string]any{"ts": 10e9, "v": 1.0, "w": 2.0})
					expectStored(ctx, level.Key(), 1)
					expectStored(ctx, temp.Key(), 1)
					produceJSON(ctx, producer, topic, "",
						map[string]any{"ts": 5e9, "v": 3.0, "w": "none"})
					Eventually(func() string { return taskStatus(ctx, t).Message }).
						Should(Equal("Skipped 1 of 2 records"))
					Expect(floats(stored(ctx, temp.Key()))).To(Equal([]float64{1}))
					Expect(floats(stored(ctx, level.Key()))).To(Equal([]float64{2}))
				},
			)
		})

		// missingICD is an ICD that the Core does not hold.
		missingICD := icd.ICD{Key: uuid.New()}

		DescribeTable("Should reject an invalid config",
			func(
				ctx SpecContext,
				build func(
					ctx context.Context,
					index, data channel.Channel,
				) []kafka.ReadRecord,
				msg string,
			) {
				index, data := createIndexed(ctx, telem.Float64T)
				dev := createCluster(ctx, clusterProperties())
				cfg := kafka.ReadConfig{
					Device: new(dev.Key),
					Topics: oneTopic("t", build(ctx, index, data)),
				}
				Expect(
					f.ConfigureTask(
						ctx,
						newTask(ctx, kafka.ReadTaskType, cfg),
						"cmd-1",
					),
				).
					Error().
					To(SatisfyAll(
						MatchError(validate.ErrValidation),
						MatchError(ContainSubstring(msg)),
					))
			},
			Entry(
				"no enabled record",
				func(ctx context.Context, index, data channel.Channel) []kafka.ReadRecord {
					m := stampedMessage("Reading", nil)
					r := record("", createICD(ctx, m), read(m, index, data))
					r.Disabled = true
					return []kafka.ReadRecord{r}
				},
				"topics: at least one record must be enabled",
			),
			Entry(
				"a message that is not in its ICD",
				func(ctx context.Context, index, data channel.Channel) []kafka.ReadRecord {
					m := stampedMessage("Reading", nil)
					ic := createICD(ctx, stampedMessage("Other", nil))
					return []kafka.ReadRecord{record("", ic, read(m, index, data))}
				},
				"the ICD Plant does not have the message",
			),
			Entry(
				"an ICD that does not exist",
				func(_ context.Context, index, data channel.Channel) []kafka.ReadRecord {
					m := stampedMessage("Reading", nil)
					return []kafka.ReadRecord{
						record("", missingICD, read(m, index, data)),
					}
				},
				"topics.0.records.0.icd: ICD "+missingICD.Key.String()+" does not exist",
			),
			Entry("a record that reads no messages",
				func(ctx context.Context, _, _ channel.Channel) []kafka.ReadRecord {
					m := stampedMessage("Reading", nil)
					return []kafka.ReadRecord{record("", createICD(ctx, m))}
				},
				`topics.0.records.0: topic "t": reads no messages`,
			),
			Entry("a record with a key that reads no messages",
				func(ctx context.Context, _, _ channel.Channel) []kafka.ReadRecord {
					m := stampedMessage("Reading", nil)
					return []kafka.ReadRecord{record("k", createICD(ctx, m))}
				},
				`topics.0.records.0: topic "t": record key "k": reads no messages`,
			),
			Entry("a binding with no channel",
				func(ctx context.Context, index, _ channel.Channel) []kafka.ReadRecord {
					m := stampedMessage("Reading", nil)
					rm := read(m, index, index)
					rm.Bindings[1] = icd.ReadBinding{
						Field: fieldKey(m, 1), DataType: new(telem.Float64T),
					}
					return []kafka.ReadRecord{record("", createICD(ctx, m), rm)}
				}, "topics.0.records.0.messages.0.bindings.1.channel: field v has no "+
					"channel"),
			Entry("a channel that does not exist",
				func(ctx context.Context, index, _ channel.Channel) []kafka.ReadRecord {
					m := stampedMessage("Reading", nil)
					rm := read(m, index, index)
					rm.Bindings[1].Channel = 999999
					return []kafka.ReadRecord{record("", createICD(ctx, m), rm)}
				}, "topics.0.records.0.messages.0.bindings.1.channel: channel 999999 "+
					"does not exist"),
			Entry("a message that binds no fields",
				func(ctx context.Context, _, _ channel.Channel) []kafka.ReadRecord {
					m := stampedMessage("Reading", nil)
					return []kafka.ReadRecord{record(
						"", createICD(ctx, m), icd.ReadMessage{Message: m.Key},
					)}
				}, "topics.0.records.0.messages.0: the task reads no fields of message "+
					`"Reading"`),
			Entry("a field whose kind does not convert to its channel",
				func(ctx context.Context, _, data channel.Channel) []kafka.ReadRecord {
					m := jsonMessage("Reading", nil,
						jsonField("s", "/s", icd.StringJSONField{}),
					)
					return []kafka.ReadRecord{record("", createICD(ctx, m),
						icd.ReadMessage{
							Message:  m.Key,
							Bindings: []icd.ReadBinding{bind(m, 0, data)},
						},
					)}
				}, "field s of kind string cannot read into channel"),
			Entry(
				"two messages with no match rule",
				func(ctx context.Context, index, data channel.Channel) []kafka.ReadRecord {
					first := stampedMessage("First", nil)
					second := stampedMessage("Second", nil)
					otherIndex, otherData := createIndexed(ctx, telem.Float64T)
					return []kafka.ReadRecord{record("", createICD(ctx, first, second),
						read(first, index, data),
						read(second, otherIndex, otherData),
					)}
				},
				"no match rule",
			),
		)

		It("Should reject two records whose channels share one index",
			func(ctx SpecContext) {
				index, data := createIndexed(ctx, telem.Float64T)
				other := channel.Channel{
					Name:       "other_" + data.Name,
					DataType:   telem.Float64T,
					LocalIndex: index.LocalKey,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Create(ctx, &other)
				})).To(Succeed())
				m := stampedMessage("Reading", nil)
				ic := createICD(ctx, m)
				dev := createCluster(ctx, clusterProperties())
				cfg := kafka.ReadConfig{
					Device: new(dev.Key),
					Topics: oneTopic("t", []kafka.ReadRecord{
						record("a", ic, read(m, index, data)),
						record("b", ic, read(m, index, other)),
					}),
				}
				Expect(
					f.ConfigureTask(
						ctx,
						newTask(ctx, kafka.ReadTaskType, cfg),
						"cmd-1",
					),
				).
					Error().
					To(SatisfyAll(
						MatchError(validate.ErrValidation),
						MatchError(ContainSubstring(fmt.Sprintf(
							"topics.0.records.1.messages.0.bindings.0.channel: "+
								"channel %d is also written by "+
								"topics.0.records.0.messages.0.bindings.0.channel",
							index.Key(),
						))),
					))
			},
		)

		It("Should save two Kafka-stamped records on one index channel, then refuse "+
			"to configure them",
			func(ctx SpecContext) {
				index, data := createIndexed(ctx, telem.Float64T)
				other := channel.Channel{
					Name:       "other_" + data.Name,
					DataType:   telem.Float64T,
					LocalIndex: index.LocalKey,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Create(ctx, &other)
				})).To(Succeed())
				m := stampedMessage("Reading", nil)
				ic := createICD(ctx, m)
				value := func(ch channel.Channel) icd.ReadMessage {
					return icd.ReadMessage{
						Message:  m.Key,
						Bindings: []icd.ReadBinding{bind(m, 1, ch)},
					}
				}
				dev := createCluster(ctx, clusterProperties())
				cfg := kafka.ReadConfig{
					Device: new(dev.Key),
					Topics: oneTopic("t", []kafka.ReadRecord{
						record("a", ic, value(data)),
						record("b", ic, value(other)),
					}),
				}
				t := task.Task{
					Rack:   new(rackSvc.EmbeddedKey),
					Name:   "Plant",
					Type:   kafka.ReadTaskType,
					Config: toJSON(cfg, json.OmitZeroStructFields(true)),
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return taskSvc.NewWriter(tx).Create(ctx, &t)
				})).To(Succeed())
				DeferCleanup(func(ctx SpecContext) {
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return taskSvc.NewWriter(tx).Delete(ctx, t.Key, true)
					})).To(Succeed())
				})
				Expect(f.ConfigureTask(ctx, t, "cmd-1")).Error().To(MatchError(
					ContainSubstring(fmt.Sprintf(
						"topics.0.records.1.messages.0: channel %d is also written by "+
							"topics.0.records.0.messages.0",
						index.Key(),
					)),
				))
			},
		)

		DescribeTable(
			"Should reject invalid topics",
			func(ctx SpecContext, names []string, msg, description string) {
				index, data := createIndexed(ctx, telem.Float64T)
				m := stampedMessage("Reading", nil)
				ic := createICD(ctx, m)
				topics := make([]kafka.ReadTopic, len(names))
				for i, name := range names {
					topics[i] = kafka.ReadTopic{Key: name + "-key", Name: name}
				}
				topics[0].Records = []kafka.ReadRecord{
					record("", ic, read(m, index, data)),
				}
				dev := createCluster(ctx, clusterProperties())
				cfg := kafka.ReadConfig{Device: new(dev.Key), Topics: topics}
				t := newTask(ctx, kafka.ReadTaskType, cfg)
				Expect(f.ConfigureTask(ctx, t, "cmd-1")).
					Error().
					To(SatisfyAll(
						MatchError(validate.ErrValidation),
						MatchError(ContainSubstring(msg)),
					))
				Expect(taskStatus(ctx, t).Description).To(Equal(description))
			},
			Entry(
				"a topic with no name",
				[]string{"t", ""},
				"topics.1.name: a topic has no name",
				"A topic has no name. Change the config, then deploy the task.",
			),
			Entry(
				"a repeated topic",
				[]string{"t", "t"},
				`topic "t": listed more than once`,
				`Topic "t": listed more than once. Change the config, then deploy the `+
					"task.",
			),
		)

		It("Should reject two records claiming one record key", func(ctx SpecContext) {
			index, data := createIndexed(ctx, telem.Float64T)
			otherIndex, otherData := createIndexed(ctx, telem.Float64T)
			m := stampedMessage("Reading", nil)
			ic := createICD(ctx, m)
			dev := createCluster(ctx, clusterProperties())
			first := record("a", ic, read(m, index, data))
			second := record("a", ic, read(m, otherIndex, otherData))
			first.Key, second.Key = "r1", "r2"
			cfg := kafka.ReadConfig{
				Device: new(dev.Key),
				Topics: oneTopic("t", []kafka.ReadRecord{first, second}),
			}
			Expect(
				f.ConfigureTask(ctx, newTask(ctx, kafka.ReadTaskType, cfg), "cmd-1"),
			).
				Error().
				To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(
						ContainSubstring(
							`topic "t": record key "a": claimed by more than one`,
						),
					),
				))
		})
	})
})
