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
	"bytes"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"math"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/driver"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/kafka"
	kcluster "github.com/synnaxlabs/synnax/pkg/service/kafka/cluster"
	"github.com/synnaxlabs/synnax/pkg/service/scale"
	scaletestutil "github.com/synnaxlabs/synnax/pkg/service/scale/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/payload"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/hookkv"
	"github.com/synnaxlabs/x/validate"
	"github.com/twmb/franz-go/pkg/kadm"
	"github.com/twmb/franz-go/pkg/kerr"
	"github.com/twmb/franz-go/pkg/kfake"
	"github.com/twmb/franz-go/pkg/kgo"
	"github.com/twmb/franz-go/pkg/kmsg"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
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
		slots ...task.ChannelSlot,
	) (driver.Task, task.Task) {
		GinkgoHelper()
		if cfg.StartOffset == "" {
			cfg.StartOffset = kafka.StartOffsetEarliest
		}
		t := newTask(ctx, kafka.ReadTaskType, cfg)
		t.ChannelSlots = slots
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

	// stampedRecords returns the records of a topic that read /v into data at the time
	// in /ts.
	stampedRecords := func(
		ctx context.Context,
		data channel.Channel,
	) []kafka.ReadRecord {
		GinkgoHelper()
		return single(ctx, stampedMessage("Reading", nil), data)
	}

	It("Should write record fields stamped by the record", func(ctx SpecContext) {
		data := createChannel(ctx, telem.Float64T)
		dev := createCluster(ctx, clusterProperties())
		topic := newTopic()
		dt, t := configure(ctx, kafka.ReadConfig{
			Device: new(dev.Key),
			Topics: oneTopic(topic, stampedRecords(ctx, data)),
		})
		start(ctx, dt, t)
		produceJSON(ctx, producer, topic, "", map[string]any{"ts": 10e9, "v": 1.5})
		produceJSON(ctx, producer, topic, "", map[string]any{"ts": 11e9, "v": 2.5})
		Expect(floats(expectStored(ctx, data.Key(), 2))).To(Equal([]float64{1.5, 2.5}))
		Expect(storedTimes(ctx, data.Key())).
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

	It("Should control its channels as the task", func(ctx SpecContext) {
		data := createChannel(ctx, telem.Float64T)
		dev := createCluster(ctx, clusterProperties())
		dt, t := configure(ctx, kafka.ReadConfig{
			Device: new(dev.Key),
			Topics: oneTopic(newTopic(), stampedRecords(ctx, data)),
		})
		start(ctx, dt, t)
		Eventually(framerSvc.ControlStates).Should(ContainElement(SatisfyAll(
			HaveField("Resource", data.Key()),
			HaveField("Subject.Name", t.Name),
			HaveField("Subject.Source", framer.SubjectReference(t.ResourceID())),
		)))
	})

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
		data := createChannel(ctx, telem.Float64T)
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
		data := createChannel(ctx, telem.Uint16T)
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

	// scaledRecords returns stampedRecords that scale /v with a slope of 125.
	scaledRecords := func(
		ctx context.Context,
		data channel.Channel,
	) []kafka.ReadRecord {
		GinkgoHelper()
		records := stampedRecords(ctx, data)
		records[0].Messages[0].Bindings[0].Scale = new(
			MustSucceed(scaletestutil.Create(ctx, db, icdSvc.Scales(), "")),
		)
		return records
	}

	It("Should save the raw readings of a field with a scale", func(ctx SpecContext) {
		data, raw := createChannel(
			ctx,
			telem.Float64T,
		), createChannel(
			ctx,
			telem.Float64T,
		)
		records := scaledRecords(ctx, data)
		records[0].Messages[0].Bindings[0].Raw = &scale.RawReadings{Channel: raw.Key()}
		dev := createCluster(ctx, clusterProperties())
		topic := newTopic()
		dt, t := configure(ctx, kafka.ReadConfig{
			Device: new(dev.Key), Topics: oneTopic(topic, records),
		})
		start(ctx, dt, t)
		produceJSON(ctx, producer, topic, "", map[string]any{"ts": 10e9, "v": 0.5})
		produceJSON(ctx, producer, topic, "", map[string]any{"ts": 11e9, "v": 2})
		Expect(expectStored(ctx, data.Key(), 2)).
			To(MatchSeriesData(telem.NewSeriesV(62.5, 250.0)))
		Expect(expectStored(ctx, raw.Key(), 2)).
			To(MatchSeriesData(telem.NewSeriesV(0.5, 2.0)))
	})

	It("Should scale a field, and warn of what its channel does not hold", func(
		ctx SpecContext,
	) {
		data := createChannel(ctx, telem.Int8T)
		dev := createCluster(ctx, clusterProperties())
		topic := newTopic()
		dt, t := configure(ctx, kafka.ReadConfig{
			Device: new(dev.Key), Topics: oneTopic(topic, scaledRecords(ctx, data)),
		})
		expectWarning := func(message string) {
			GinkgoHelper()
			Eventually(func() task.Status { return taskStatus(ctx, t) }).
				WithTimeout(15 * time.Second).Should(And(
				HaveField("Variant", status.VariantWarning),
				HaveField("Message", Equal(message)),
				HaveField("Description", ContainSubstring(
					"channel %s (int8)", data.Name,
				)),
			))
		}
		start(ctx, dt, t)
		expectWarning("Scaled values lose their fraction")
		produceJSON(ctx, producer, topic, "", map[string]any{"ts": 10e9, "v": 0.5})
		produceJSON(ctx, producer, topic, "", map[string]any{"ts": 11e9, "v": 2})
		Expect(expectStored(ctx, data.Key(), 2)).
			To(MatchSeriesData(telem.NewSeriesV[int8](62, 127)))
		expectWarning("Scaled values do not fit")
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
			data := createChannel(ctx, telem.Float64T)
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
			Expect(storedTimes(ctx, data.Key())).
				To(Equal([]telem.TimeStamp{10 * telem.SecondTS, 11 * telem.SecondTS}))
		},
	)

	It("Should move a record that repeats a Kafka timestamp past the last stamp",
		func(ctx SpecContext) {
			data := createChannel(ctx, telem.Float64T)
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
			Expect(storedTimes(ctx, data.Key())).
				To(Equal([]telem.TimeStamp{10 * telem.SecondTS, 10*telem.SecondTS + 1}))
			Expect(taskStatus(ctx, t).Variant).To(Equal(status.VariantSuccess))
		},
	)

	It("Should skip a later poll's record stamped by Kafka before the last stamp",
		func(ctx SpecContext) {
			data := createChannel(ctx, telem.Float64T)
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
			Expect(storedTimes(ctx, data.Key())).
				To(Equal([]telem.TimeStamp{10 * telem.SecondTS, 10*telem.SecondTS + 1}))
		},
	)

	It("Should silently skip the replay of records stamped by Kafka",
		func(ctx SpecContext) {
			data := createChannel(ctx, telem.Float64T)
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
			Expect(storedTimes(ctx, data.Key())).To(Equal([]telem.TimeStamp{
				10 * telem.SecondTS, 11 * telem.SecondTS, 12 * telem.SecondTS,
			}))
			Expect(taskStatus(ctx, t2).Variant).To(Equal(status.VariantSuccess))
		},
	)

	It("Should skip the invalid values of a field that skips them with no warning",
		func(ctx SpecContext) {
			data := createChannel(ctx, telem.Float64T)
			dev := createCluster(ctx, clusterProperties())
			topic := newTopic()
			records := unstampedRecords(ctx, data)
			records[0].Messages[0].Bindings[0].InvalidSkipped = true
			dt, t := configure(ctx, kafka.ReadConfig{
				Device: new(dev.Key), Topics: oneTopic(topic, records),
			})
			start(ctx, dt, t)
			described := func(description string) {
				GinkgoHelper()
				Eventually(func() task.Status { return taskStatus(ctx, t) }).
					WithTimeout(15 * time.Second).Should(And(
					HaveField("Variant", status.VariantSuccess),
					HaveField("Description", description),
				))
			}
			produceAt(ctx, topic, 10_000, map[string]any{"v": nil})
			described("Waiting for the first valid value of v (" + topic + ").")
			produceAt(ctx, topic, 11_000, map[string]any{"v": 2.0})
			Expect(floats(expectStored(ctx, data.Key(), 1))).To(Equal([]float64{2}))
			described("")
		},
	)

	It("Should name the skipped fields of each record key, anew in each run",
		func(ctx SpecContext) {
			pump := createChannel(ctx, telem.Float64T)
			valve := createChannel(ctx, telem.Float64T)
			dev := createCluster(ctx, clusterProperties())
			topic := newTopic()
			record := func(key string, ch channel.Channel) kafka.ReadRecord {
				rec := unstampedRecords(ctx, ch)[0]
				rec.Key, rec.RecordKey = "r-"+key, key
				rec.Messages[0].Bindings[0].InvalidSkipped = true
				return rec
			}
			records := []kafka.ReadRecord{record("pump", pump), record("valve", valve)}
			dt, t := configure(ctx, kafka.ReadConfig{
				Device: new(dev.Key), Topics: oneTopic(topic, records),
			})
			const waiting = "Waiting for the first valid value of "
			from := func(key string) string {
				return "v (" + topic + ", key " + key + ")"
			}
			described := func(description string) {
				GinkgoHelper()
				Eventually(func() string { return taskStatus(ctx, t).Description }).
					WithTimeout(15 * time.Second).Should(Equal(description))
			}
			produce := func(key string, v any) {
				GinkgoHelper()
				produceJSON(ctx, producer, topic, key, map[string]any{"v": v})
			}
			start(ctx, dt, t)
			produce("pump", 1.0)
			expectStored(ctx, pump.Key(), 1)
			produce("valve", nil)
			described(waiting + from("valve") + ".")
			Expect(dt.Exec(ctx, task.Command{Task: t.Key, Type: "stop", Key: "cmd-3"})).
				To(Succeed())
			start(ctx, dt, t)
			produce("pump", nil)
			described(waiting + from("pump") + ".")
			produce("valve", nil)
			described(waiting + from("pump") + " and " + from("valve") + ".")
		},
	)

	It("Should write records after the start command's context ends",
		func(ctx SpecContext) {
			data := createChannel(ctx, telem.Float64T)
			dev := createCluster(ctx, clusterProperties())
			topic := newTopic()
			dt, t := configure(ctx, kafka.ReadConfig{
				Device: new(dev.Key),
				Topics: oneTopic(topic, stampedRecords(ctx, data)),
			})
			cmdCtx, cancel := context.WithCancel(ctx)
			start(cmdCtx, dt, t)
			cancel()
			produceJSON(ctx, producer, topic, "", map[string]any{"ts": 10e9, "v": 1.0})
			Expect(floats(expectStored(ctx, data.Key(), 1))).To(Equal([]float64{1}))
		},
	)

	It("Should skip a record lacking a field with a warning", func(ctx SpecContext) {
		data := createChannel(ctx, telem.Float64T)
		dev := createCluster(ctx, clusterProperties())
		topic := newTopic()
		dt, t := configure(ctx, kafka.ReadConfig{
			Device: new(dev.Key),
			Topics: oneTopic(topic, stampedRecords(ctx, data)),
		})
		produceJSON(ctx, producer, topic, "", map[string]any{"ts": 10e9})
		produceJSON(ctx, producer, topic, "", map[string]any{"ts": 11e9, "v": 2.5})
		start(ctx, dt, t)
		Expect(floats(expectStored(ctx, data.Key(), 1))).To(Equal([]float64{2.5}))
		Expect(storedTimes(ctx, data.Key())).
			To(Equal([]telem.TimeStamp{11 * telem.SecondTS}))
		stat := taskStatus(ctx, t)
		Expect(stat.Variant).To(Equal(status.VariantWarning))
		Expect(stat.Message).To(Equal("Skipped 1 of 2 records"))
		Expect(stat.Description).
			To(Equal("Record value: field v: no value at /v " +
				"(topic " + topic + ", partition 0, offset 0)."))
		Expect(stat.Details.Running).To(BeTrue())
	})

	It("Should clear the warning one skip hold after the last skipped record",
		func(ctx SpecContext) {
			hold := telem.Second
			f = newFactory(kafka.FactoryConfig{SkipHold: hold})
			data := createChannel(ctx, telem.Float64T)
			dev := createCluster(ctx, clusterProperties())
			topic := newTopic()
			dt, t := configure(ctx, kafka.ReadConfig{
				Device: new(dev.Key),
				Topics: oneTopic(topic, stampedRecords(ctx, data)),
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

	// holdWrite holds the first write of samples of key until release is called or the
	// spec ends. The returned channel closes once that write is held. Other writes
	// pass, since Cesium also writes its log after a writer opens.
	holdWrite := func(key channel.Key) (<-chan struct{}, func()) {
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
		faultyFS.SetOptions(WithBeforeWrite(func(name string) {
			if strings.HasPrefix(name, key.String()+"/") &&
				strings.HasSuffix(name, ".seg") {
				hold()
			}
		}))
		DeferCleanup(func() { faultyFS.SetOptions() })
		DeferCleanup(release)
		return writing, release
	}

	Describe("A full disk", func() {
		setFull := func(full bool) {
			GinkgoHelper()
			disk.full.Store(full)
			Eventually(layer.DiskFull).WithTimeout(15 * time.Second).
				Should(Equal(full))
		}
		BeforeEach(func() { DeferCleanup(setFull, false) })

		// record returns a record of topic with the given partition and key, stamped
		// second and with that value.
		record := func(topic string, partition int32, key string, second int) *kgo.Record {
			GinkgoHelper()
			return &kgo.Record{
				Topic:     topic,
				Partition: partition,
				Key:       []byte(key),
				Timestamp: time.Unix(int64(second), 0),
				Value: MustSucceed(json.Marshal(map[string]any{
					"ts": float64(second) * 1e9, "v": float64(second),
				})),
			}
		}
		// produce sends recs to the partitions that they name.
		produce := func(ctx context.Context, recs ...*kgo.Record) {
			GinkgoHelper()
			cl := newKafkaClient(
				kgo.RecordPartitioner(kgo.ManualPartitioner()),
				kgo.ProducerBatchCompression(kgo.NoCompression()),
			)
			Expect(cl.ProduceSync(ctx, recs...).FirstErr()).To(Succeed())
		}
		expectStreamed := func(
			streamed <-chan framer.StreamerResponse,
			key channel.Key,
			second int,
		) {
			GinkgoHelper()
			var res framer.StreamerResponse
			Eventually(streamed).WithTimeout(15 * time.Second).Should(Receive(&res))
			Expect(floats(res.Frame.Get(key).Series[0])).
				To(Equal([]float64{float64(second)}))
		}
		// commit returns the committed offset of a partition, with its metadata.
		commit := func(
			ctx context.Context,
			group, topic string,
			partition int32,
		) func(Gomega) kadm.Offset {
			return func(g Gomega) kadm.Offset {
				res, err := kadm.NewClient(producer).
					FetchOffsetsForTopics(ctx, group, topic)
				g.Expect(err).ToNot(HaveOccurred())
				o, ok := res.Lookup(topic, partition)
				g.Expect(ok).To(BeTrue())
				return o.Offset
			}
		}
		haveCommit := func(at int64, gap string) OmegaMatcher {
			return And(HaveField("At", at), HaveField("Metadata", gap))
		}
		// haveCommitOnly matches a commit that names no gap. The client then writes
		// metadata of its own.
		haveCommitOnly := func(at int64) OmegaMatcher {
			return And(
				HaveField("At", at),
				HaveField("Metadata", Not(HavePrefix("synnax"))),
			)
		}
		stopTask := func(ctx context.Context, dt driver.Task, t task.Task) {
			GinkgoHelper()
			Expect(dt.Exec(ctx, task.Command{Task: t.Key, Type: "stop", Key: "cmd-3"})).
				To(Succeed())
		}

		// reading is a task that reads topic into data.
		type reading struct {
			driver.Task
			task     task.Task
			topic    string
			group    string
			cluster  kcluster.Key
			data     channel.Channel
			streamed <-chan framer.StreamerResponse
		}
		openWith := func(
			ctx context.Context,
			partitions int32,
			records func(context.Context, channel.Channel) []kafka.ReadRecord,
			slots ...task.ChannelSlot,
		) reading {
			GinkgoHelper()
			r := reading{data: createChannel(ctx, telem.Float64T), topic: uniqueTopic()}
			Expect(cluster.CreateTopic(r.topic, partitions, nil)).To(Succeed())
			r.group = "group-" + r.topic
			dev := createCluster(ctx, clusterProperties())
			r.cluster = dev.Key
			for i := range slots {
				slots[i].Channel = new(r.data.Key())
			}
			r.Task, r.task = configure(ctx, kafka.ReadConfig{
				Device: new(dev.Key),
				Topics: oneTopic(r.topic, records(ctx, r.data)),
				Group:  r.group,
			}, slots...)
			r.streamed = openStreamer(ctx, r.data.Key())
			return r
		}
		open := func(ctx context.Context, partitions int32) reading {
			GinkgoHelper()
			return openWith(ctx, partitions, stampedRecords)
		}
		// send produces a record for each of seconds, and waits until the task streams
		// it.
		send := func(ctx context.Context, r reading, seconds ...int) {
			GinkgoHelper()
			for _, second := range seconds {
				produce(ctx, record(r.topic, 0, "", second))
				expectStreamed(r.streamed, r.data.Key(), second)
			}
		}
		// openGap starts the task of r, fills the disk after a stored record, and
		// streams two records that it does not store.
		openGap := func(ctx context.Context, r reading) {
			GinkgoHelper()
			start(ctx, r.Task, r.task)
			send(ctx, r, 10)
			setFull(true)
			send(ctx, r, 11, 12)
		}
		expectValues := func(ctx context.Context, r reading, values ...float64) {
			GinkgoHelper()
			Expect(floats(expectStored(ctx, r.data.Key(), int64(len(values))))).
				To(Equal(values))
		}

		It("Should stream the records, and store them once it has room", func(
			ctx SpecContext,
		) {
			r := open(ctx, 1)
			openGap(ctx, r)
			Eventually(commit(ctx, r.group, r.topic, 0)).
				WithTimeout(15 * time.Second).
				Should(haveCommit(3, "synnax1:1-3"))
			setFull(false)
			send(ctx, r, 13)
			expectValues(ctx, r, 10, 11, 12, 13)
			Expect(storedTimes(ctx, r.data.Key())).To(Equal([]telem.TimeStamp{
				10 * telem.SecondTS, 11 * telem.SecondTS,
				12 * telem.SecondTS, 13 * telem.SecondTS,
			}))
			Eventually(commit(ctx, r.group, r.topic, 0)).
				WithTimeout(15 * time.Second).Should(haveCommitOnly(4))
			send(ctx, r, 14)
			expectValues(ctx, r, 10, 11, 12, 13, 14)
			Expect(taskStatus(ctx, r.task).Message).To(Equal("Started task"))
			Expect(taskStatus(ctx, r.task).Details.Running).To(BeTrue())
		})

		It("Should fail only the task when the fill of its gaps panics", func(
			ctx SpecContext,
		) {
			// Only the fill writes this log line, once its commit fails.
			panicked := make(chan struct{})
			core, _ := observer.New(zap.WarnLevel)
			logger := MustSucceed(alamos.NewLogger(alamos.LoggerConfig{
				ZapLogger: zap.New(core, zap.Hooks(func(e zapcore.Entry) error {
					if e.Message == "failed to commit that a gap closed" {
						close(panicked)
						panic("logger broke")
					}
					return nil
				})),
			}))
			f = newFactory(kafka.FactoryConfig{
				Instrumentation: alamos.New("test", alamos.WithLogger(logger)),
			})
			r := open(ctx, 1)
			openGap(ctx, r)
			// The fill commits the committed offsets again, so it needs one commit.
			Eventually(commit(ctx, r.group, r.topic, 0)).
				WithTimeout(15 * time.Second).
				Should(haveCommit(3, "synnax1:1-3"))
			var refused atomic.Bool
			refused.Store(true)
			cluster.ControlKey(
				int16(kmsg.OffsetCommit),
				func(req kmsg.Request) (kmsg.Response, error, bool) {
					if !refused.Load() {
						cluster.DropControl()
						return nil, nil, false
					}
					commit, ok := req.(*kmsg.OffsetCommitRequest)
					if !ok || commit.Group != r.group {
						return nil, nil, false
					}
					cluster.KeepControl()
					return nil, errCommit, true
				},
			)
			DeferCleanup(func() { refused.Store(false) })
			setFull(false)
			send(ctx, r, 13)
			Eventually(panicked).WithTimeout(15 * time.Second).Should(BeClosed())
			refused.Store(false)
			send(ctx, r, 14)
			stopTask(ctx, r.Task, r.task)
			stat := taskStatus(ctx, r.task)
			Expect(stat.Variant).To(Equal(status.VariantError))
			Expect(stat.Message).To(Equal("Failed to stop task"))
			Expect(stat.Description).To(ContainSubstring("task panicked: logger broke"))
		})

		It("Should scale the records that it streams and the ones it stores later",
			func(ctx SpecContext) {
				r := openWith(ctx, 1, scaledRecords)
				start(ctx, r.Task, r.task)
				sendScaled := func(second int) {
					GinkgoHelper()
					produce(ctx, record(r.topic, 0, "", second))
					expectStreamed(r.streamed, r.data.Key(), 125*second)
				}
				sendScaled(10)
				setFull(true)
				sendScaled(11)
				sendScaled(12)
				setFull(false)
				sendScaled(13)
				expectValues(ctx, r, 1250, 1375, 1500, 1625)
			},
		)

		DescribeTable("Should write every record in one unit",
			func(ctx SpecContext, slot task.ChannelSlot) {
				r := openWith(ctx, 1, stampedRecords, slot)
				apply := func(act channel.Action) {
					GinkgoHelper()
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						_, err := channelSvc.NewWriter(tx).Apply(ctx, r.data.Key(), act)
						return err
					})).To(Succeed())
				}
				apply(channel.NewLabelUnitAction(channel.LabelUnitPayload{Unit: "bar"}))
				start(ctx, r.Task, r.task)
				apply(channel.NewSetUnitAction(channel.SetUnitPayload{Unit: "kPa"}))
				// The stream keeps the unit that it started with.
				send(ctx, r, 10)
				setFull(true)
				send(ctx, r, 11, 12)
				setFull(false)
				send(ctx, r, 13)
				expectValues(ctx, r, 1000, 1100, 1200, 1300)
			},
			Entry("Should keep the unit that the task states",
				task.ChannelSlot{Unit: "bar"}),
			Entry("Should keep the unit that the channel had at the start",
				task.ChannelSlot{UnitKey: new(channel.UnlabeledUnit)}),
		)

		It("Should store the records after a restart on the full disk", func(
			ctx SpecContext,
		) {
			r := open(ctx, 1)
			openGap(ctx, r)
			stopTask(ctx, r.Task, r.task)
			Expect(commit(ctx, r.group, r.topic, 0)(Default)).
				To(haveCommit(3, "synnax1:1-3"))
			start(ctx, r.Task, r.task)
			// A fill that failed for another reason would warn by then.
			Consistently(r.streamed).WithTimeout(2500 * time.Millisecond).
				ShouldNot(Receive())
			Expect(taskStatus(ctx, r.task).Message).To(Equal("Started task"))
			Expect(commit(ctx, r.group, r.topic, 0)(Default)).
				To(haveCommit(3, "synnax1:1-3"))
			setFull(false)
			expectValues(ctx, r, 10, 11, 12)
			Eventually(commit(ctx, r.group, r.topic, 0)).
				WithTimeout(15 * time.Second).Should(haveCommitOnly(3))
			send(ctx, r, 13)
			expectValues(ctx, r, 10, 11, 12, 13)
		})

		It("Should store the records that came out of time order", func(
			ctx SpecContext,
		) {
			r := open(ctx, 1)
			start(ctx, r.Task, r.task)
			send(ctx, r, 10)
			setFull(true)
			produce(ctx, record(r.topic, 0, "", 12), record(r.topic, 0, "", 11))
			Eventually(commit(ctx, r.group, r.topic, 0)).
				WithTimeout(15 * time.Second).
				Should(haveCommit(3, "synnax1:1-3"))
			setFull(false)
			produce(ctx, record(r.topic, 0, "", 13))
			expectValues(ctx, r, 10, 11, 12, 13)
		})

		It("Should skip a new record from before the records that it stores", func(
			ctx SpecContext,
		) {
			r := open(ctx, 1)
			openGap(ctx, r)
			stopTask(ctx, r.Task, r.task)
			setFull(false)
			writing, release := holdWrite(r.data.Key())
			start(ctx, r.Task, r.task)
			Eventually(writing).WithTimeout(15 * time.Second).Should(BeClosed())
			produce(ctx, record(r.topic, 0, "", 11), record(r.topic, 0, "", 13))
			release()
			expectStreamed(r.streamed, r.data.Key(), 13)
			expectValues(ctx, r, 10, 11, 12, 13)
			Expect(taskStatus(ctx, r.task).Details.Running).To(BeTrue())
		})

		// pad gives each of recs 900 kB, so that a fill needs more than one fetch.
		pad := func(recs []*kgo.Record) {
			padding := bytes.Repeat([]byte(" "), 900_000)
			for _, rec := range recs {
				rec.Value = append(rec.Value, padding...)
			}
		}
		seconds := func(from, end int) (values []float64) {
			for second := from; second < end; second++ {
				values = append(values, float64(second))
			}
			return values
		}
		// openLongGap leaves a stopped task with a gap of 11 MB, from second 11 to 34,
		// which a fill reads in fetches of a few records. The Kafka timestamps start at
		// second 11, one every step. The records of late go before the last one.
		openLongGap := func(
			ctx context.Context,
			r reading,
			step time.Duration,
			late ...*kgo.Record,
		) {
			GinkgoHelper()
			start(ctx, r.Task, r.task)
			send(ctx, r, 10)
			setFull(true)
			recs := make([]*kgo.Record, 24)
			for i := range recs {
				recs[i] = record(r.topic, 0, "", 11+i)
				recs[i].Timestamp = time.Unix(11, 0).Add(time.Duration(i) * step)
				if i%2 == 0 {
					pad(recs[i : i+1])
				}
			}
			produce(ctx, slices.Insert(recs, len(recs)-1, late...)...)
			Eventually(func() float64 {
				var last float64
				for {
					select {
					case res := <-r.streamed:
						for _, s := range res.Frame.Get(r.data.Key()).Series {
							last = s.ValueAt[float64](-1)
						}
					default:
						return last
					}
				}
			}).WithTimeout(15 * time.Second).Should(BeEquivalentTo(34))
			stopTask(ctx, r.Task, r.task)
			setFull(false)
		}

		// stopInFill starts the task of r, and stops it in the first write of a fill.
		stopInFill := func(ctx context.Context, r reading) {
			GinkgoHelper()
			writing, release := holdWrite(r.data.Key())
			start(ctx, r.Task, r.task)
			Eventually(writing).WithTimeout(15 * time.Second).Should(BeClosed())
			stopped := make(chan error, 1)
			go func() { stopped <- r.Stop(ctx) }()
			Consistently(stopped).WithTimeout(100 * time.Millisecond).
				ShouldNot(Receive())
			release()
			Eventually(stopped).WithTimeout(15 * time.Second).Should(Receive(Succeed()))
		}

		It("Should store all records of one Kafka timestamp when it stops", func(
			ctx SpecContext,
		) {
			r := openWith(ctx, 1, unstampedRecords)
			openLongGap(ctx, r, 0)
			stopInFill(ctx, r)
			start(ctx, r.Task, r.task)
			expectValues(ctx, r, seconds(10, 35)...)
			Expect(storedTimes(ctx, r.data.Key())[1:3]).To(Equal([]telem.TimeStamp{
				11 * telem.SecondTS, 11*telem.SecondTS + 1,
			}))
		})

		It("Should go on with the records after a stop in the middle", func(
			ctx SpecContext,
		) {
			r := open(ctx, 1)
			openLongGap(ctx, r, time.Second)
			stopInFill(ctx, r)
			Expect(stored(ctx, r.data.Key()).Len()).
				To(And(BeNumerically(">", 1), BeNumerically("<", 25)))
			start(ctx, r.Task, r.task)
			expectValues(ctx, r, seconds(10, 35)...)
			Eventually(commit(ctx, r.group, r.topic, 0)).
				WithTimeout(15 * time.Second).Should(haveCommitOnly(25))
		})

		It("Should store the records around other data of their time", func(
			ctx SpecContext,
		) {
			r := open(ctx, 1)
			openLongGap(ctx, r, time.Second)
			want := seconds(10, 35)
			w := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
				Keys:           channel.Keys{r.data.Key()},
				Start:          11 * telem.SecondTS,
				ControlSubject: testSubject,
			}))
			// Each sample gets a stretch of its own, which holds no time around it.
			for _, second := range seconds(11, 34) {
				between := second + 0.5
				at := []telem.TimeStamp{
					telem.TimeStamp(between * float64(telem.SecondTS)),
				}
				fr := timed(w, r.data, at, telem.NewSeriesV(between))
				Expect(w.Write(fr)).To(BeTrue())
				Expect(w.EndDomain(channel.Keys{w.Clocks()[r.data.Key()]})).To(BeTrue())
				want = append(want, between)
			}
			Expect(w.Close()).To(Succeed())
			slices.Sort(want)
			start(ctx, r.Task, r.task)
			expectValues(ctx, r, want...)
		})

		It("Should go on with the records when the disk fills in the middle", func(
			ctx SpecContext,
		) {
			r := open(ctx, 1)
			openLongGap(ctx, r, time.Second)
			writing, release := holdWrite(r.data.Key())
			start(ctx, r.Task, r.task)
			Eventually(writing).WithTimeout(15 * time.Second).Should(BeClosed())
			setFull(true)
			release()
			Consistently(func() int64 { return stored(ctx, r.data.Key()).Len() }).
				WithTimeout(500 * time.Millisecond).Should(BeNumerically("<", 25))
			setFull(false)
			expectValues(ctx, r, seconds(10, 35)...)
			Expect(taskStatus(ctx, r.task).Details.Running).To(BeTrue())
		})

		It("Should store the records of a message that ended at the next start", func(
			ctx SpecContext,
		) {
			topic := newTopic()
			dev := createCluster(ctx, clusterProperties())
			a := createChannel(ctx, telem.Float64T)
			b := createChannel(ctx, telem.Float64T)
			recs := make([]kafka.ReadRecord, 0, 2)
			for key, ch := range map[string]channel.Channel{"a": a, "b": b} {
				rec := stampedRecords(ctx, ch)[0]
				rec.RecordKey = key
				recs = append(recs, rec)
			}
			dt, t := configure(ctx, kafka.ReadConfig{
				Device: new(dev.Key), Topics: oneTopic(topic, recs),
			})
			start(ctx, dt, t)
			streamA := openStreamer(ctx, a.Key())
			streamB := openStreamer(ctx, b.Key())
			produce(ctx, record(topic, 0, "a", 10), record(topic, 0, "b", 10))
			expectStored(ctx, a.Key(), 1)
			expectStored(ctx, b.Key(), 1)
			expectStreamed(streamA, a.Key(), 10)
			expectStreamed(streamB, b.Key(), 10)
			setFull(true)
			produce(ctx, record(topic, 0, "a", 11), record(topic, 0, "b", 11))
			expectStreamed(streamA, a.Key(), 11)
			expectStreamed(streamB, b.Key(), 11)
			setFull(false)
			produce(ctx, record(topic, 0, "b", 13))
			Expect(floats(expectStored(ctx, b.Key(), 3))).
				To(Equal([]float64{10, 11, 13}))
			// The records of a wait. A fill that failed on them would warn by then.
			Consistently(func() string { return taskStatus(ctx, t).Message }).
				WithTimeout(2500 * time.Millisecond).Should(Equal("Started task"))
			Expect(floats(stored(ctx, a.Key()))).To(Equal([]float64{10}))
			stopTask(ctx, dt, t)
			setFull(true)
			start(ctx, dt, t)
			// The live writer then holds the time of b alone.
			produce(ctx, record(topic, 0, "b", 14))
			expectStreamed(streamB, b.Key(), 13)
			expectStreamed(streamB, b.Key(), 14)
			setFull(false)
			Expect(floats(expectStored(ctx, a.Key(), 2))).To(Equal([]float64{10, 11}))
			Expect(floats(stored(ctx, b.Key()))).To(Equal([]float64{10, 11, 13}))
		})

		It("Should store the records of two partitions of one message in order", func(
			ctx SpecContext,
		) {
			r := open(ctx, 2)
			start(ctx, r.Task, r.task)
			send(ctx, r, 10)
			setFull(true)
			// A fill reads the records of partition 1 in one fetch, and those of
			// partition 0 in one fetch each.
			for second := 11; second < 19; second++ {
				rec := record(r.topic, int32(second%2), "", second)
				if rec.Partition == 0 {
					pad([]*kgo.Record{rec})
				}
				produce(ctx, rec)
				expectStreamed(r.streamed, r.data.Key(), second)
			}
			setFull(false)
			produce(ctx, record(r.topic, 1, "", 19))
			expectValues(ctx, r, seconds(10, 20)...)
		})

		// failGroup answers each request of key for the group of r with err, until the
		// returned function runs or the spec ends.
		failGroup := func(r reading, key kmsg.Key, err *kerr.Error) (stop func()) {
			fault := cluster.Fault(kfake.Fault{
				Keys: []kmsg.Key{key}, Group: r.group, Err: err, Count: -1,
			})
			DeferCleanup(fault.Remove)
			return fault.Remove
		}

		// openMoved streams the records 11 and 12 of two partitions on the full disk,
		// and moves the partition id to another member, which runs until leave.
		openMoved := func(ctx context.Context, r reading) (id int32, leave func()) {
			GinkgoHelper()
			setFull(true)
			produce(ctx, record(r.topic, 0, "", 11))
			expectStreamed(r.streamed, r.data.Key(), 11)
			produce(ctx, record(r.topic, 1, "", 12))
			expectStreamed(r.streamed, r.data.Key(), 12)
			moved := make(chan int32, 2)
			other := MustSucceed(kgo.NewClient(
				kgo.SeedBrokers(cluster.ListenAddrs()...),
				kgo.ConsumerGroup(r.group),
				kgo.ConsumeTopics(r.topic),
				kgo.DisableAutoCommit(),
				kgo.OnPartitionsAssigned(
					func(_ context.Context, _ *kgo.Client, added map[string][]int32) {
						for _, id := range added[r.topic] {
							moved <- id
						}
					},
				),
			))
			DeferCleanup(other.Close)
			Eventually(moved).WithTimeout(15 * time.Second).Should(Receive(&id))
			return id, other.Close
		}

		It("Should store the records of a partition that moved and came back", func(
			ctx SpecContext,
		) {
			r := open(ctx, 2)
			start(ctx, r.Task, r.task)
			send(ctx, r, 10)
			id, leave := openMoved(ctx, r)
			at := []int64{2, 1}[id]
			Expect(commit(ctx, r.group, r.topic, id)(Default)).
				To(haveCommit(at, fmt.Sprintf("synnax1:%d-%d", at-1, at)))
			setFull(false)
			produce(ctx, record(r.topic, 1-id, "", 13))
			expectValues(ctx, r, 10, 11, 12, 13)
			leave()
			produce(ctx, record(r.topic, id, "", 14))
			expectValues(ctx, r, 10, 11, 12, 13, 14)
			Eventually(commit(ctx, r.group, r.topic, id)).
				WithTimeout(15 * time.Second).Should(haveCommitOnly(at + 1))
			Expect(taskStatus(ctx, r.task).Details.Running).To(BeTrue())
		})

		It("Should store the records of a partition that moved with no commit", func(
			ctx SpecContext,
		) {
			r := open(ctx, 2)
			start(ctx, r.Task, r.task)
			send(ctx, r, 10)
			allowCommits := failGroup(r, kmsg.OffsetCommit, kerr.NetworkException)
			id, leave := openMoved(ctx, r)
			Expect(commit(ctx, r.group, r.topic, id)(Default)).
				To(HaveField("Metadata", Not(HavePrefix("synnax"))))
			allowCommits()
			leave()
			produce(ctx, record(r.topic, id, "", 13))
			expectStreamed(r.streamed, r.data.Key(), 13)
			setFull(false)
			produce(ctx, record(r.topic, id, "", 14))
			expectValues(ctx, r, 10, 11, 12, 13, 14)
		})

		It("Should store the records of a group session lost before a commit", func(
			ctx SpecContext,
		) {
			r := open(ctx, 1)
			start(ctx, r.Task, r.task)
			send(ctx, r, 10)
			Eventually(commit(ctx, r.group, r.topic, 0)).
				WithTimeout(15 * time.Second).Should(haveCommitOnly(1))
			allowCommits := failGroup(r, kmsg.OffsetCommit, kerr.NetworkException)
			setFull(true)
			send(ctx, r, 11, 12)
			allowHeartbeats := failGroup(r, kmsg.Heartbeat, kerr.NetworkException)
			Eventually(func() string { return taskStatus(ctx, r.task).Message }).
				WithTimeout(15 * time.Second).
				Should(Equal("Lost connection to cluster"))
			allowHeartbeats()
			allowCommits()
			Eventually(commit(ctx, r.group, r.topic, 0)).
				WithTimeout(15 * time.Second).
				Should(haveCommit(3, "synnax1:1-3"))
			setFull(false)
			send(ctx, r, 13)
			expectValues(ctx, r, 10, 11, 12, 13)
		})

		It("Should warn while it cannot read the password of the cluster", func(
			ctx SpecContext,
		) {
			r := open(ctx, 1)
			openGap(ctx, r)
			password := secret.Secret{Variant: secret.FileSecret{
				Base:     secret.Base{Name: uuid.New().String()},
				Filename: "password.txt",
				Rack:     rackSvc.EmbeddedKey,
			}}
			setAuth := func(auth kcluster.Auth) {
				GinkgoHelper()
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return kafkaSvc.Clusters.NewWriter(tx).Apply(
						ctx,
						r.cluster,
						kcluster.NewSetAction(kcluster.SetPayload{
							Path:  []string{"auth"},
							Value: auth,
						}),
					)
				})).To(Succeed())
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return secretSvc.NewWriter(tx).Create(ctx, &password, nil)
			})).To(Succeed())
			setAuth(kcluster.Auth{Variant: kcluster.PlainAuth{
				Credentials: kcluster.Credentials{
					Username: "admin",
					Password: password.Base().Key,
				},
			}})
			setFull(false)
			// The task fills the gap once it stores a record again.
			send(ctx, r, 13)
			current := func() task.Status { return taskStatus(ctx, r.task) }
			Eventually(current).WithTimeout(15 * time.Second).Should(And(
				HaveField("Variant", status.VariantWarning),
				HaveField(
					"Message", "Failed to save records from the time of the full disk",
				),
				HaveField("Description", fmt.Sprintf(
					"secret %q is a file, so rack %d reads it from its own secrets "+
						"folder. The task tries again.",
					password.Base().Name,
					rackSvc.EmbeddedKey,
				)),
			))
			setAuth(kcluster.Auth{Variant: kcluster.NoneAuth{}})
			expectValues(ctx, r, 10, 11, 12, 13)
		})

		It("Should warn while it cannot save the records", func(ctx SpecContext) {
			r := open(ctx, 1)
			openGap(ctx, r)
			stopTask(ctx, r.Task, r.task)
			var refuse atomic.Bool
			refuse.Store(true)
			control(
				kmsg.ListOffsets,
				func(req kmsg.Request) (kmsg.Response, error, bool) {
					cluster.KeepControl()
					list, ok := req.(*kmsg.ListOffsetsRequest)
					if !ok {
						return nil, errors.Newf("list request is a %T", req), true
					}
					if !refuse.Load() || !slices.ContainsFunc(
						list.Topics,
						func(rt kmsg.ListOffsetsRequestTopic) bool {
							return rt.Topic == r.topic
						},
					) {
						return nil, nil, false
					}
					part := kmsg.NewListOffsetsResponseTopicPartition()
					part.ErrorCode = kerr.UnknownServerError.Code
					topic := kmsg.NewListOffsetsResponseTopic()
					topic.Topic, topic.Partitions = r.topic, append(
						topic.Partitions, part,
					)
					res := kmsg.NewPtrListOffsetsResponse()
					res.Version, res.Topics = list.Version, append(res.Topics, topic)
					return res, nil, true
				},
			)
			setFull(false)
			start(ctx, r.Task, r.task)
			current := func() task.Status { return taskStatus(ctx, r.task) }
			Eventually(current).WithTimeout(15 * time.Second).Should(And(
				HaveField("Variant", status.VariantWarning),
				HaveField(
					"Message", "Failed to save records from the time of the full disk",
				),
				HaveField("Description", And(
					ContainSubstring("listing the oldest record of "+r.topic+"/0"),
					HaveSuffix(". The task tries again."),
				)),
				HaveField("Details.Running", true),
			))
			send(ctx, r, 13)
			refuse.Store(false)
			expectValues(ctx, r, 10, 11, 12, 13)
			Eventually(current).WithTimeout(15 * time.Second).
				Should(HaveField("Message", "Started task"))
		})

		// deleteBefore deletes the records of r from before the offset before.
		deleteBefore := func(ctx context.Context, r reading, before int64) {
			GinkgoHelper()
			var offsets kadm.Offsets
			offsets.AddOffset(r.topic, 0, before, -1)
			res := MustSucceed(kadm.NewClient(producer).DeleteRecords(ctx, offsets))
			Expect(res.Error()).To(Succeed())
		}

		DescribeTable(
			"Should report the records that are out of time order",
			func(ctx SpecContext, before int64, message, deleted string) {
				r := open(ctx, 1)
				late := record(r.topic, 0, "", 33)
				late.Value = []byte(`{"ts": 12500000000, "v": 12.5}`)
				openLongGap(ctx, r, time.Second, late)
				deleteBefore(ctx, r, before)
				start(ctx, r.Task, r.task)
				// The first record is at offset 0, and is stored.
				values := slices.Insert(seconds(10+int(before), 35), 0, 10)
				expectValues(ctx, r, values...)
				Eventually(func() task.Status { return taskStatus(ctx, r.task) }).
					WithTimeout(15 * time.Second).
					Should(And(
						HaveField("Variant", status.VariantWarning),
						HaveField("Message", message),
						HaveField(
							"Description",
							deleted+"The task did not save up to 1 records that are "+
								"out of time order. It can have reported some of them "+
								"before.",
						),
						HaveField("Details.Running", true),
					))
			},
			Entry(
				"alone",
				int64(1),
				"Skipped records from the time of the full disk",
				"",
			),
			Entry("beside deleted ones", int64(2),
				"Lost records from the time of the full disk",
				"Kafka deleted up to 1 records before the task could save them. "+
					"To keep records longer, raise the retention time of the topic. ",
			),
		)

		DescribeTable("Should report the records that Kafka deleted first",
			func(ctx SpecContext, before int64, lost int, values ...float64) {
				r := open(ctx, 1)
				openGap(ctx, r)
				stopTask(ctx, r.Task, r.task)
				deleteBefore(ctx, r, before)
				setFull(false)
				start(ctx, r.Task, r.task)
				expectValues(ctx, r, values...)
				Eventually(func() task.Status { return taskStatus(ctx, r.task) }).
					WithTimeout(15 * time.Second).
					Should(And(
						HaveField("Variant", status.VariantWarning),
						HaveField(
							"Message", "Lost records from the time of the full disk",
						),
						HaveField("Description", ContainSubstring(
							"Kafka deleted up to %d records", lost,
						)),
						HaveField("Details.Running", true),
					))
				Eventually(commit(ctx, r.group, r.topic, 0)).
					WithTimeout(15 * time.Second).Should(haveCommitOnly(3))
			},
			Entry("some of them", int64(2), 1, 10., 12.),
			Entry("all of them", int64(3), 2, 10.),
		)

		DescribeTable("Should store nothing for the metadata of another commit",
			func(ctx SpecContext, metadata string) {
				r := open(ctx, 1)
				produce(ctx, record(r.topic, 0, "", 10), record(r.topic, 0, "", 11))
				offsets := make(kadm.Offsets)
				offsets.Add(kadm.Offset{
					Topic: r.topic, At: 1, LeaderEpoch: -1, Metadata: metadata,
				})
				Expect(kadm.NewClient(producer).
					CommitAllOffsets(ctx, r.group, offsets)).To(Succeed())
				start(ctx, r.Task, r.task)
				expectStreamed(r.streamed, r.data.Key(), 11)
				stopTask(ctx, r.Task, r.task)
				Expect(floats(stored(ctx, r.data.Key()))).To(Equal([]float64{11}))
				Expect(commit(ctx, r.group, r.topic, 0)(Default)).
					To(haveCommitOnly(2))
			},
			Entry("none", ""),
			Entry("text of another program", "0-1"),
			Entry("another form", "synnax2:0-1"),
			Entry("no end", "synnax1:0"),
			Entry("a start that is no number", "synnax1:a-1"),
			Entry("an end that is no number", "synnax1:0-b"),
			Entry("a negative start", "synnax1:-1-1"),
			Entry("no record", "synnax1:1-1"),
		)

		It("Should keep its gap as it is when the task saves no data", func(
			ctx SpecContext,
		) {
			data := createChannel(ctx, telem.Float64T)
			dev := createCluster(ctx, clusterProperties())
			topic := newTopic()
			produce(ctx, record(topic, 0, "", 9))
			offsets := make(kadm.Offsets)
			offsets.Add(kadm.Offset{
				Topic: topic, At: 1, LeaderEpoch: -1, Metadata: "synnax1:0-1",
			})
			Expect(kadm.NewClient(producer).
				CommitAllOffsets(ctx, "group-"+topic, offsets)).To(Succeed())
			dt, t := configure(ctx, kafka.ReadConfig{
				Device:             new(dev.Key),
				Topics:             oneTopic(topic, stampedRecords(ctx, data)),
				Group:              "group-" + topic,
				DataSavingDisabled: true,
			})
			start(ctx, dt, t)
			streamed := openStreamer(ctx, data.Key())
			setFull(true)
			produce(ctx, record(topic, 0, "", 10))
			expectStreamed(streamed, data.Key(), 10)
			stopTask(ctx, dt, t)
			Expect(commit(ctx, "group-"+topic, topic, 0)(Default)).
				To(haveCommit(2, "synnax1:0-1"))
		})
	})

	It(
		"Should finish the write in progress when the task stops",
		func(ctx SpecContext) {
			data := createChannel(ctx, telem.Float64T)
			dev := createCluster(ctx, clusterProperties())
			topic := newTopic()
			group := "group-" + topic
			dt, t := configure(ctx, kafka.ReadConfig{
				Device: new(dev.Key),
				Topics: oneTopic(topic, stampedRecords(ctx, data)),
				Group:  group,
			})
			start(ctx, dt, t)
			writing, release := holdWrite(data.Key())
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
			Expect(MustBeOK(res.Lookup(topic, 0)).At).To(Equal(int64(1)))
		},
	)

	It("Should skip a record stamped at or before the last written timestamp",
		func(ctx SpecContext) {
			data := createChannel(ctx, telem.Float64T)
			dev := createCluster(ctx, clusterProperties())
			topic := newTopic()
			dt, t := configure(ctx, kafka.ReadConfig{
				Device: new(dev.Key),
				Topics: oneTopic(topic, stampedRecords(ctx, data)),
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

	Describe("The time of a message", func() {
		// stampAndValues returns a message that reads /ts, /v, and /w, and the records
		// that read them into at, v, and w.
		stampAndValues := func(
			ctx context.Context,
			at, v, w channel.Channel,
		) []kafka.ReadRecord {
			GinkgoHelper()
			m := jsonMessage("Reading", nil,
				jsonField("ts", "/ts", icd.TimestampJSONField{TimeFormat: unixNs}),
				jsonField("v", "/v", icd.FloatJSONField{}),
				jsonField("w", "/w", icd.FloatJSONField{}),
			)
			return []kafka.ReadRecord{record("", createICD(ctx, m), icd.ReadMessage{
				Message: m.Key,
				Bindings: []icd.ReadBinding{
					bind(m, 0, at),
					bind(m, 1, v),
					bind(m, 2, w),
				},
			})}
		}

		It("Should store a timestamp field that is not the time field as data",
			func(ctx SpecContext) {
				at := createChannel(ctx, telem.TimestampT)
				v := createChannel(ctx, telem.Float64T)
				w := createChannel(ctx, telem.Float64T)
				dev := createCluster(ctx, clusterProperties())
				topic := newTopic()
				dt, t := configure(ctx, kafka.ReadConfig{
					Device: new(dev.Key),
					Topics: oneTopic(topic, stampAndValues(ctx, at, v, w)),
				})
				start(ctx, dt, t)
				value := map[string]any{"ts": 10e9, "v": 1.5, "w": 2.5}
				produceAt(ctx, topic, 20_000, value)
				Expect(timestamps(expectStored(ctx, at.Key(), 1))).
					To(Equal([]telem.TimeStamp{10 * telem.SecondTS}))
				Expect(floats(expectStored(ctx, v.Key(), 1))).To(Equal([]float64{1.5}))
				Expect(floats(expectStored(ctx, w.Key(), 1))).To(Equal([]float64{2.5}))
				for _, ch := range []channel.Channel{at, v, w} {
					Expect(storedTimes(ctx, ch.Key())).
						To(Equal([]telem.TimeStamp{20 * telem.SecondTS}))
				}
				Expect(taskStatus(ctx, t).Variant).To(Equal(status.VariantSuccess))
			},
		)

		It("Should give every channel the time field, which can write a channel too",
			func(ctx SpecContext) {
				at := createChannel(ctx, telem.TimestampT)
				v := createChannel(ctx, telem.Float64T)
				w := createChannel(ctx, telem.Float64T)
				records := stampAndValues(ctx, at, v, w)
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
				expectStored(ctx, w.Key(), 1)
				produceAt(ctx, topic, 21_000, value(10e9, 2))
				produceAt(ctx, topic, 22_000, value("noon", 3))
				produceAt(ctx, topic, 23_000, value(11e9, 4))
				times := []telem.TimeStamp{10 * telem.SecondTS, 11 * telem.SecondTS}
				for _, ch := range []channel.Channel{v, w} {
					Expect(floats(expectStored(ctx, ch.Key(), 2))).
						To(Equal([]float64{1, 4}))
					Expect(storedTimes(ctx, ch.Key())).To(Equal(times))
				}
				Expect(timestamps(expectStored(ctx, at.Key(), 2))).To(Equal(times))
				Expect(storedTimes(ctx, at.Key())).To(Equal(times))
				Expect(taskStatus(ctx, t).Variant).To(Equal(status.VariantWarning))
			},
		)

		Describe("Fields that different multiplexor values select", func() {
			var (
				topic       string
				a, b, plain channel.Channel
				dt          driver.Task
				t           task.Task
			)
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
			// The first byte of a record value is the multiplexor. It gives the second
			// byte to a when it is 1 and to b when it is 2. The third byte is plain.
			BeforeEach(func(ctx SpecContext) {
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
				a = createChannel(ctx, telem.Float64T)
				b = createChannel(ctx, telem.Float64T)
				plain = createChannel(ctx, telem.Float64T)
				rm := icd.ReadMessage{Message: m.Key, Bindings: []icd.ReadBinding{
					{Field: aField.Base().Key, Channel: a.Key()},
					{Field: bField.Base().Key, Channel: b.Key()},
					{Field: plainField.Base().Key, Channel: plain.Key()},
				}}
				dev := createCluster(ctx, clusterProperties())
				topic = newTopic()
				dt, t = configure(ctx, kafka.ReadConfig{
					Device: new(dev.Key),
					Topics: oneTopic(topic, []kafka.ReadRecord{
						record("", createICD(ctx, m), rm),
					}),
				})
			})

			// produce produces one record of value, whose Kafka timestamp is sec
			// seconds.
			produce := func(ctx context.Context, sec int64, value ...byte) {
				GinkgoHelper()
				rec := &kgo.Record{
					Topic: topic, Value: value, Timestamp: time.Unix(sec, 0),
				}
				Expect(producer.ProduceSync(ctx, rec).FirstErr()).To(Succeed())
			}

			It("Should give each selection its own time", func(ctx SpecContext) {
				start(ctx, dt, t)
				produce(ctx, 10, 1, 5, 50)
				produce(ctx, 11, 2, 6, 60)
				produce(ctx, 12, 1, 7, 70)
				Expect(floats(expectStored(ctx, plain.Key(), 3))).
					To(Equal([]float64{50, 60, 70}))
				Expect(floats(expectStored(ctx, a.Key(), 2))).
					To(Equal([]float64{5, 7}))
				Expect(floats(expectStored(ctx, b.Key(), 1))).To(Equal([]float64{6}))
				Expect(storedTimes(ctx, plain.Key())).To(Equal([]telem.TimeStamp{
					10 * telem.SecondTS, 11 * telem.SecondTS, 12 * telem.SecondTS,
				}))
				Expect(storedTimes(ctx, a.Key())).To(Equal([]telem.TimeStamp{
					10 * telem.SecondTS, 12 * telem.SecondTS,
				}))
				Expect(storedTimes(ctx, b.Key())).
					To(Equal([]telem.TimeStamp{11 * telem.SecondTS}))
				Expect(taskStatus(ctx, t).Variant).To(Equal(status.VariantSuccess))
			})

			It("Should still write a selection when a field of another does not decode",
				func(ctx SpecContext) {
					// Producing before the start puts both records in the first poll.
					produce(ctx, 10, 1, 5)
					produce(ctx, 11, 1, 6, 60)
					start(ctx, dt, t)
					Expect(floats(expectStored(ctx, a.Key(), 2))).
						To(Equal([]float64{5, 6}))
					Expect(floats(expectStored(ctx, plain.Key(), 1))).
						To(Equal([]float64{60}))
					Expect(storedTimes(ctx, plain.Key())).
						To(Equal([]telem.TimeStamp{11 * telem.SecondTS}))
					stat := taskStatus(ctx, t)
					Expect(stat.Message).To(Equal("Skipped 1 of 2 records"))
					Expect(stat.Description).To(Equal(
						"Record value: field plain: the payload has 2 bytes and the " +
							"field needs 3 (topic " + topic +
							", partition 0, offset 0).",
					))
				},
			)

			It("Should drop only the selection whose time is not after its last",
				func(ctx SpecContext) {
					start(ctx, dt, t)
					produce(ctx, 10, 1, 5, 50)
					produce(ctx, 20, 2, 6, 60)
					expectStored(ctx, plain.Key(), 2)
					produce(ctx, 15, 1, 7, 70)
					Expect(floats(expectStored(ctx, a.Key(), 2))).
						To(Equal([]float64{5, 7}))
					Expect(storedTimes(ctx, a.Key())).To(Equal([]telem.TimeStamp{
						10 * telem.SecondTS, 15 * telem.SecondTS,
					}))
					Expect(floats(stored(ctx, plain.Key()))).
						To(Equal([]float64{50, 60}))
					Expect(taskStatus(ctx, t).Message).
						To(Equal("Skipped 1 of 3 records"))
				},
			)

			It("Should count a record that loses two selections as one skip",
				func(ctx SpecContext) {
					start(ctx, dt, t)
					produce(ctx, 10, 1, 5, 50)
					expectStored(ctx, a.Key(), 1)
					expectStored(ctx, plain.Key(), 1)
					produce(ctx, 5, 1, 7, 70)
					Eventually(func() string { return taskStatus(ctx, t).Message }).
						WithTimeout(15 * time.Second).
						Should(Equal("Skipped 1 of 2 records"))
					Expect(floats(stored(ctx, a.Key()))).To(Equal([]float64{5}))
					Expect(floats(stored(ctx, plain.Key()))).To(Equal([]float64{50}))
				},
			)
		})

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
				kept := createChannel(ctx, telem.Float64T)
				added := createChannel(ctx, telem.Float64T)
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
			data := createChannel(ctx, telem.Float64T)
			dev := createCluster(ctx, clusterProperties())
			topic := newTopic()
			cfg := kafka.ReadConfig{
				Device: new(dev.Key),
				Topics: oneTopic(topic, stampedRecords(ctx, data)),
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
			Expect(storedTimes(ctx, data.Key())).To(Equal([]telem.TimeStamp{
				10 * telem.SecondTS, 11 * telem.SecondTS, 12 * telem.SecondTS,
			}))
			Expect(taskStatus(ctx, t2).Variant).To(Equal(status.VariantSuccess))
		},
	)

	It("Should resume from the committed offset after a restart",
		func(ctx SpecContext) {
			data := createChannel(ctx, telem.Float64T)
			dev := createCluster(ctx, clusterProperties())
			topic := newTopic()
			dt, t := configure(ctx, kafka.ReadConfig{
				Device: new(dev.Key),
				Topics: oneTopic(topic, stampedRecords(ctx, data)),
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
			data := createChannel(ctx, telem.Float64T)
			dev := createCluster(ctx, clusterProperties())
			topic := newTopic()
			dt, t := configure(ctx, kafka.ReadConfig{
				Device: new(dev.Key),
				Topics: oneTopic(topic, stampedRecords(ctx, data)),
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
			data := createChannel(ctx, telem.Float64T)
			dev := createCluster(ctx, clusterProperties())
			topic := newTopic()
			dt, t := configure(ctx, kafka.ReadConfig{
				Device: new(dev.Key),
				Topics: oneTopic(topic, stampedRecords(ctx, data)),
			})
			start(ctx, dt, t)
			fail(ctx, topic)
			Eventually(func() error {
				w, err := framerSvc.OpenWriter(ctx, framer.WriterConfig{
					Keys:              channel.Keys{data.Key()},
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
			data := createChannel(ctx, telem.Float64T)
			dev := createCluster(ctx, clusterProperties())
			topic := newTopic()
			dt, t := configure(ctx, kafka.ReadConfig{
				Device: new(dev.Key),
				Topics: oneTopic(topic, stampedRecords(ctx, data)),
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
			data := createChannel(ctx, telem.Float64T)
			dev := createCluster(ctx, clusterProperties())
			topic := newTopic()
			dt, t := configure(ctx, kafka.ReadConfig{
				Device: new(dev.Key),
				Topics: oneTopic(topic, stampedRecords(ctx, data)),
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
			data := createChannel(ctx, telem.Float64T)
			dev := createCluster(ctx, clusterProperties())
			topic := newTopic()
			dt, t := configure(ctx, kafka.ReadConfig{
				Device: new(dev.Key),
				Topics: oneTopic(topic, stampedRecords(ctx, data)),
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

	It("Should report a lost connection while the group has no coordinator",
		func(ctx SpecContext) {
			data := createChannel(ctx, telem.Float64T)
			dev := createCluster(ctx, clusterProperties())
			topic := newTopic()
			dt, t := configure(ctx, kafka.ReadConfig{
				Device: new(dev.Key),
				Topics: oneTopic(topic, stampedRecords(ctx, data)),
			})
			start(ctx, dt, t)
			produceJSON(ctx, producer, topic, "", map[string]any{"ts": 10e9, "v": 1.0})
			expectStored(ctx, data.Key(), 1)
			fault := cluster.Fault(kfake.Fault{
				Keys:  []kmsg.Key{kmsg.Heartbeat, kmsg.JoinGroup},
				Group: "kafka-" + t.Key.String(),
				Err:   kerr.CoordinatorNotAvailable,
				Count: -1,
			})
			DeferCleanup(fault.Remove)
			Eventually(func() string { return taskStatus(ctx, t).Message }).
				WithTimeout(15 * time.Second).
				Should(Equal("Lost connection to cluster"))
			stat := taskStatus(ctx, t)
			Expect(stat.Variant).To(Equal(status.VariantWarning))
			Expect(stat.Details.Running).To(BeTrue())
			fault.Remove()
			produceJSON(ctx, producer, topic, "", map[string]any{"ts": 11e9, "v": 2.0})
			Expect(floats(expectStored(ctx, data.Key(), 2))).To(Equal([]float64{1, 2}))
			Eventually(func() string { return taskStatus(ctx, t).Message }).
				Should(Equal("Started task"))
		},
	)

	It("Should stop while the cluster is lost", func(ctx SpecContext) {
		broker := MustSucceed(newFakeCluster(kfake.NumBrokers(1)))
		DeferCleanup(broker.Close)
		data := createChannel(ctx, telem.Float64T)
		dev := createCluster(ctx, kafka.Properties{Brokers: broker.ListenAddrs()})
		topic := uniqueTopic()
		Expect(broker.CreateTopic(topic, 1, nil)).To(Succeed())
		dt, t := configure(ctx, kafka.ReadConfig{
			Device: new(dev.Key),
			Topics: oneTopic(topic, stampedRecords(ctx, data)),
		})
		joined := broker.Fault(kfake.Fault{
			Keys:    []kmsg.Key{kmsg.SyncGroup},
			Observe: true,
			Count:   -1,
		})
		start(ctx, dt, t)
		// The client reports a lost cluster only once its group session starts.
		Eventually(joined.Hits).
			WithTimeout(15 * time.Second).Should(BeNumerically(">", 0))
		cutConnections(broker)
		Eventually(func() string { return taskStatus(ctx, t).Message }).
			WithTimeout(15 * time.Second).
			Should(Equal("Lost connection to cluster"))
		stopped := make(chan error, 1)
		go func() {
			stopped <- dt.Exec(
				ctx, task.Command{Task: t.Key, Type: "stop", Key: "cmd-3"},
			)
		}()
		Eventually(stopped).WithTimeout(15 * time.Second).Should(Receive(BeNil()))
		Expect(taskStatus(ctx, t).Details.Running).To(BeFalse())
	})

	It("Should resume consuming without duplicates when the cluster comes back",
		func(ctx SpecContext) {
			broker := MustSucceed(newFakeCluster(kfake.NumBrokers(1)))
			DeferCleanup(broker.Close)
			addr := broker.ListenAddrs()[0]
			data := createChannel(ctx, telem.Float64T)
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
			Expect(storedTimes(ctx, data.Key())).To(Equal(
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
			data := createChannel(ctx, telem.Float64T)
			dev := createCluster(ctx, kafka.Properties{Brokers: []string{addr}})
			topic := uniqueTopic()
			Expect(broker.CreateTopic(topic, 1, nil)).To(Succeed())
			dt, t := configure(ctx, kafka.ReadConfig{
				Device: new(dev.Key),
				Topics: oneTopic(topic, stampedRecords(ctx, data)),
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
				To(HavePrefix("Record value: field v: no value at /v " +
					"(topic " + topic + ", partition 0, offset "))
			Expect(stat.Variant).To(Equal(status.VariantWarning))
			Expect(stat.Details.Running).To(BeTrue())
			// The offsets commit on stop, which needs the cluster cleanup closes.
			Expect(dt.Stop(ctx)).To(Succeed())
		},
	)

	It("Should count the records it reads and skips", func(ctx SpecContext) {
		data := createChannel(ctx, telem.Float64T)
		dev := createCluster(ctx, clusterProperties())
		topic := newTopic()
		recs := make([]*kgo.Record, 3)
		for i := range recs {
			recs[i] = &kgo.Record{Topic: topic, Value: []byte(`{"ts": 1}`)}
		}
		Expect(producer.ProduceSync(ctx, recs...).FirstErr()).To(Succeed())
		dt, t := configure(ctx, kafka.ReadConfig{
			Device: new(dev.Key),
			Topics: oneTopic(topic, stampedRecords(ctx, data)),
		})
		start(ctx, dt, t)
		Eventually(func() string { return taskStatus(ctx, t).Message }).
			WithTimeout(15 * time.Second).Should(Equal("Skipped 3 of 3 records"))
		stat := taskStatus(ctx, t)
		Expect(stat.Description).
			To(Equal("Record value: field v: no value at /v " +
				"(topic " + topic + ", partition 0, offset 2)."))
		Expect(stat.Details.Data).To(HaveKeyWithValue("stats", SatisfyAll(
			HaveKeyWithValue("read", BeNumerically("==", 3)),
			HaveKeyWithValue("skipped", BeNumerically("==", 3)),
		)))
	})

	It("Should route keyed records to their groups", func(ctx SpecContext) {
		dataA := createChannel(ctx, telem.Float64T)
		dataB := createChannel(ctx, telem.Float64T)
		a, b := stampedMessage("A", nil), stampedMessage("B", nil)
		ic := createICD(ctx, a, b)
		dev := createCluster(ctx, clusterProperties())
		topic := newTopic()
		dt, t := configure(ctx, kafka.ReadConfig{
			Device: new(dev.Key),
			Topics: oneTopic(topic, []kafka.ReadRecord{
				record("a", ic, read(a, dataA)),
				record("b", ic, read(b, dataB)),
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
			data := createChannel(ctx, telem.Float64T)
			dev := createCluster(ctx, clusterProperties())
			t := newTask(ctx, kafka.ReadTaskType, kafka.ReadConfig{
				Device: new(dev.Key),
				Topics: oneTopic(
					newTopic(),
					stampedRecords(ctx, data),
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
			data := createChannel(ctx, telem.Float64T)
			dev := createCluster(ctx, clusterProperties())
			t := newTask(ctx, kafka.ReadTaskType, kafka.ReadConfig{
				Device: new(dev.Key),
				Topics: oneTopic(
					newTopic(),
					stampedRecords(ctx, data),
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
				Keys:              channel.Keys{data.Key()},
				Start:             telem.Now(),
				ErrOnUnauthorized: new(true),
				ControlSubject:    testSubject,
			}))
			Expect(w.Close()).To(Succeed())
		},
	)

	It("Should start with a none start offset once the group has a commit",
		func(ctx SpecContext) {
			data := createChannel(ctx, telem.Float64T)
			dev := createCluster(ctx, clusterProperties())
			topic := newTopic()
			cfg := kafka.ReadConfig{
				Device: new(dev.Key),
				Topics: oneTopic(topic, stampedRecords(ctx, data)),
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

	// stampedTopic returns a topic named name with one record that writes the value of
	// each record value to data, at the stamp of the record value.
	stampedTopic := func(
		ctx context.Context,
		key, name string,
		data channel.Channel,
	) kafka.ReadTopic {
		GinkgoHelper()
		records := stampedRecords(ctx, data)
		records[0].Key = "r-" + key
		return kafka.ReadTopic{Key: key, Name: name, Records: records}
	}

	It("Should resume each topic from its own committed offset after a restart",
		func(ctx SpecContext) {
			firstData := createChannel(ctx, telem.Float64T)
			secondData := createChannel(ctx, telem.Float64T)
			dev := createCluster(ctx, clusterProperties())
			first, second := newTopic(), newTopic()
			dt, t := configure(ctx, kafka.ReadConfig{
				Device: new(dev.Key),
				Topics: []kafka.ReadTopic{
					stampedTopic(ctx, "t1", first, firstData),
					stampedTopic(ctx, "t2", second, secondData),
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
			firstData := createChannel(ctx, telem.Float64T)
			secondData := createChannel(ctx, telem.Float64T)
			dev := createCluster(ctx, clusterProperties())
			first, second := newTopic(), newTopic()
			group := "group-" + newTopic()
			committed := stampedTopic(ctx, "t1", first, firstData)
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
					stampedTopic(ctx, "t2", second, secondData),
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
		data := createChannel(ctx, telem.Float64T)
		dev := createCluster(ctx, clusterProperties())
		topic := newTopic()
		dt, t := configure(ctx, kafka.ReadConfig{
			Device: new(dev.Key),
			Topics: oneTopic(topic, stampedRecords(ctx, data)),
		})
		start(ctx, dt, t)
		rec := &kgo.Record{Topic: topic, Value: []byte("{")}
		Expect(producer.ProduceSync(ctx, rec).FirstErr()).To(Succeed())
		Eventually(func() string { return taskStatus(ctx, t).Description }).
			WithTimeout(15 * time.Second).
			Should(Equal("Record value: jsontext: unexpected EOF after offset 1 " +
				"(topic " + topic + ", partition 0, offset 0)."))
		produceJSON(ctx, producer, topic, "", map[string]any{"ts": 10e9, "v": 1.0})
		Expect(floats(expectStored(ctx, data.Key(), 1))).To(Equal([]float64{1}))
	})

	It("Should skip a record that repeats a field's value", func(ctx SpecContext) {
		data := createChannel(ctx, telem.Float64T)
		dev := createCluster(ctx, clusterProperties())
		topic := newTopic()
		dt, t := configure(ctx, kafka.ReadConfig{
			Device: new(dev.Key),
			Topics: oneTopic(topic, stampedRecords(ctx, data)),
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
		data := createChannel(ctx, telem.Float64T)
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
			Topics: oneTopic(topic, stampedRecords(ctx, data)),
		})
		start(ctx, dt, t)
		Expect(floats(expectStored(ctx, data.Key(), 4))).
			To(Equal([]float64{1, 2, 3, 4}))
		Expect(storedTimes(ctx, data.Key())).To(Equal([]telem.TimeStamp{
			10 * telem.SecondTS,
			11 * telem.SecondTS,
			12 * telem.SecondTS,
			13 * telem.SecondTS,
		}))
	})

	It("Should read a record that repeats a name no field addresses",
		func(ctx SpecContext) {
			data := createChannel(ctx, telem.Float64T)
			dev := createCluster(ctx, clusterProperties())
			topic := newTopic()
			dt, t := configure(ctx, kafka.ReadConfig{
				Device: new(dev.Key),
				Topics: oneTopic(topic, stampedRecords(ctx, data)),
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
			data := createChannel(ctx, telem.Float64T)
			dev := createCluster(ctx, clusterProperties())
			topic := newTopic()
			m := jsonMessage("Reading", nil,
				jsonField("ts", "/t~1s", icd.TimestampJSONField{TimeFormat: unixNs}),
				jsonField("v", "/vals/1", icd.FloatJSONField{}),
			)
			dt, t := configure(ctx, kafka.ReadConfig{
				Device: new(dev.Key),
				Topics: oneTopic(topic, single(ctx, m, data)),
			})
			start(ctx, dt, t)
			produceJSON(ctx, producer, topic, "", map[string]any{
				"t/s": 10e9, "vals": []any{1.0, 2.5},
			})
			Expect(floats(expectStored(ctx, data.Key(), 1))).To(Equal([]float64{2.5}))
			Expect(storedTimes(ctx, data.Key())).
				To(Equal([]telem.TimeStamp{10 * telem.SecondTS}))
		},
	)

	It("Should not read an array index written with a leading zero",
		func(ctx SpecContext) {
			data := createChannel(ctx, telem.Float64T)
			dev := createCluster(ctx, clusterProperties())
			topic := newTopic()
			m := jsonMessage("Reading", nil,
				jsonField("ts", "/ts", icd.TimestampJSONField{TimeFormat: unixNs}),
				jsonField("v", "/vals/01", icd.FloatJSONField{}),
			)
			dt, t := configure(ctx, kafka.ReadConfig{
				Device: new(dev.Key),
				Topics: oneTopic(topic, single(ctx, m, data)),
			})
			start(ctx, dt, t)
			produceJSON(ctx, producer, topic, "", map[string]any{
				"ts": 10e9, "vals": []any{1.0, 2.5},
			})
			Eventually(func() string { return taskStatus(ctx, t).Description }).
				WithTimeout(15 * time.Second).
				Should(Equal(
					"Record value: field v: no value at /vals/01 " +
						"(topic " + topic + ", partition 0, offset 0).",
				))
		},
	)

	It("Should store a nested JSON value in a JSON channel", func(ctx SpecContext) {
		data := createChannel(ctx, telem.JSONT)
		dev := createCluster(ctx, clusterProperties())
		topic := newTopic()
		m := jsonMessage("Reading", nil,
			jsonField("ts", "/ts", icd.TimestampJSONField{TimeFormat: unixNs}),
			jsonField("v", "/v", icd.JSONJSONField{}),
		)
		dt, t := configure(ctx, kafka.ReadConfig{
			Device: new(dev.Key),
			Topics: oneTopic(topic, single(ctx, m, data)),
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
		// float channel, after records are produced, so they share a poll.
		startText := func(
			ctx context.Context,
			records ...*kgo.Record,
		) (data, text channel.Channel) {
			GinkgoHelper()
			data = createChannel(ctx, telem.Float64T)
			text = createChannel(ctx, telem.StringT)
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
				Topics: oneTopic(topic, single(ctx, m, text, data)),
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
			data := createChannel(ctx, telem.Float64T)
			dev := createCluster(ctx, clusterProperties())
			topic := newTopic()
			dt, t := configure(ctx, kafka.ReadConfig{
				Device: new(dev.Key),
				Topics: oneTopic(topic, stampedRecords(ctx, data)),
			})
			start(ctx, dt, t)
			rec := &kgo.Record{Topic: topic, Value: []byte(`{"ts":10e9,"\u0076":2.5}`)}
			Expect(producer.ProduceSync(ctx, rec).FirstErr()).To(Succeed())
			Expect(floats(expectStored(ctx, data.Key(), 1))).To(Equal([]float64{2.5}))
		},
	)

	It("Should read a value inside another field's value", func(ctx SpecContext) {
		data := createChannel(ctx, telem.JSONT)
		inner := createChannel(ctx, telem.Float64T)
		m := jsonMessage("Reading", nil,
			jsonField("ts", "/ts", icd.TimestampJSONField{TimeFormat: unixNs}),
			jsonField("v", "/v", icd.JSONJSONField{}),
			jsonField("inner", "/v/a/b", icd.FloatJSONField{}),
		)
		dev := createCluster(ctx, clusterProperties())
		topic := newTopic()
		dt, t := configure(ctx, kafka.ReadConfig{
			Device: new(dev.Key),
			Topics: oneTopic(topic, single(ctx, m, data, inner)),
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
	) (data channel.Channel, t task.Task, topic string) {
		GinkgoHelper()
		data = createChannel(ctx, dt)
		m := jsonMessage("Reading", nil,
			jsonField("ts", "/ts", icd.TimestampJSONField{TimeFormat: format}),
			jsonField("v", "/v", v),
		)
		dev := createCluster(ctx, clusterProperties())
		topic = newTopic()
		var dtask driver.Task
		dtask, t = configure(ctx, kafka.ReadConfig{
			Device: new(dev.Key),
			Topics: oneTopic(topic, single(ctx, m, data)),
		})
		start(ctx, dtask, t)
		return data, t, topic
	}

	It("Should convert the record value into the data type of the channel",
		func(ctx SpecContext) {
			data, _, topic := startTyped(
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
			Expect(storedTimes(ctx, data.Key())).
				To(Equal([]telem.TimeStamp{10 * telem.SecondTS}))
		},
	)

	It(
		"Should skip a record whose value the channel cannot hold",
		func(ctx SpecContext) {
			_, t, topic := startTyped(
				ctx,
				telem.Uint8T,
				unixNs,
				icd.UnsignedJSONField{},
			)
			produceJSON(ctx, producer, topic, "", map[string]any{"ts": 10e9, "v": 256})
			Eventually(func() string { return taskStatus(ctx, t).Description }).
				WithTimeout(15 * time.Second).
				Should(Equal("Record value: field v: 256 is out of range for uint8 " +
					"(topic " + topic + ", partition 0, offset 0)."))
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
				tempData := createChannel(ctx, telem.Float64T)
				pressureData := createChannel(ctx, telem.Float64T)
				dev := createCluster(ctx, clusterProperties())
				topic := newTopic()
				dt, t := configure(ctx, kafka.ReadConfig{
					Device: new(dev.Key),
					Topics: oneTopic(topic, []kafka.ReadRecord{record("", ic,
						read(temp, tempData),
						read(pressure, pressureData),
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
				Expect(storedTimes(ctx, pressureData.Key())).
					To(Equal([]telem.TimeStamp{10 * telem.SecondTS}))
			},
		)

		It("Should skip a record value that matches no message", func(ctx SpecContext) {
			temp := stampedMessage("Temperature", typed("temp"))
			ic := createICD(ctx, temp)
			data := createChannel(ctx, telem.Float64T)
			dev := createCluster(ctx, clusterProperties())
			topic := newTopic()
			dt, t := configure(ctx, kafka.ReadConfig{
				Device: new(dev.Key),
				Topics: oneTopic(
					topic, []kafka.ReadRecord{record("", ic, read(temp, data))},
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
				firstData := createChannel(ctx, telem.Float64T)
				secondData := createChannel(ctx, telem.Float64T)
				first, second := newTopic(), newTopic()
				firstRec := record("pump", ic, read(m, firstData))
				secondRec := record("pump", ic, read(m, secondData))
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
				data := createChannel(ctx, telem.Float64T)
				offData := createChannel(ctx, telem.Float64T)
				on, off := newTopic(), newTopic()
				offRec := record("", ic, read(m, offData))
				offRec.Key, offRec.Disabled = "r2", true
				onRec := record("", ic, read(m, data))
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
				keyedData := createChannel(ctx, telem.Float64T)
				data := createChannel(ctx, telem.Float64T)
				keyed := record("a", ic, read(m, keyedData))
				keyed.Disabled = true
				dev := createCluster(ctx, clusterProperties())
				topic := newTopic()
				dt, t := configure(ctx, kafka.ReadConfig{
					Device: new(dev.Key),
					Topics: oneTopic(topic, []kafka.ReadRecord{
						keyed,
						record("", ic, read(m, data)),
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

		// missingICD is an ICD that the Core does not hold.
		missingICD := icd.ICD{Key: uuid.New()}

		DescribeTable("Should reject an invalid config",
			func(
				ctx SpecContext,
				build func(
					ctx context.Context,
					data channel.Channel,
				) []kafka.ReadRecord,
				msg string,
			) {
				data := createChannel(ctx, telem.Float64T)
				dev := createCluster(ctx, clusterProperties())
				cfg := kafka.ReadConfig{
					Device: new(dev.Key),
					Topics: oneTopic("t", build(ctx, data)),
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
				func(ctx context.Context, data channel.Channel) []kafka.ReadRecord {
					m := stampedMessage("Reading", nil)
					r := record("", createICD(ctx, m), read(m, data))
					r.Disabled = true
					return []kafka.ReadRecord{r}
				},
				"topics: at least one record must be enabled",
			),
			Entry(
				"a message that is not in its ICD",
				func(ctx context.Context, data channel.Channel) []kafka.ReadRecord {
					m := stampedMessage("Reading", nil)
					ic := createICD(ctx, stampedMessage("Other", nil))
					return []kafka.ReadRecord{record("", ic, read(m, data))}
				},
				"does not have the message",
			),
			Entry(
				"an ICD that does not exist",
				func(_ context.Context, data channel.Channel) []kafka.ReadRecord {
					m := stampedMessage("Reading", nil)
					return []kafka.ReadRecord{
						record("", missingICD, read(m, data)),
					}
				},
				"topics.0.records.0.icd: ICD "+missingICD.Key.String()+" does not exist",
			),
			Entry("a record that reads no messages",
				func(ctx context.Context, _ channel.Channel) []kafka.ReadRecord {
					m := stampedMessage("Reading", nil)
					return []kafka.ReadRecord{record("", createICD(ctx, m))}
				},
				`topics.0.records.0: topic "t": reads no messages`,
			),
			Entry("a record with a key that reads no messages",
				func(ctx context.Context, _ channel.Channel) []kafka.ReadRecord {
					m := stampedMessage("Reading", nil)
					return []kafka.ReadRecord{record("k", createICD(ctx, m))}
				},
				`topics.0.records.0: topic "t": record key "k": reads no messages`,
			),
			Entry("a binding with no channel",
				func(ctx context.Context, data channel.Channel) []kafka.ReadRecord {
					m := stampedMessage("Reading", nil)
					rm := read(m, data)
					rm.Bindings[0] = icd.ReadBinding{
						Field: fieldKey(m, 1), DataType: new(telem.Float64T),
					}
					return []kafka.ReadRecord{record("", createICD(ctx, m), rm)}
				}, "topics.0.records.0.messages.0.bindings.0.channel: field v has no "+
					"channel"),
			Entry("a channel that does not exist",
				func(ctx context.Context, data channel.Channel) []kafka.ReadRecord {
					m := stampedMessage("Reading", nil)
					rm := read(m, data)
					rm.Bindings[0].Channel = 999999
					return []kafka.ReadRecord{record("", createICD(ctx, m), rm)}
				}, "topics.0.records.0.messages.0.bindings.0.channel: channel 999999 "+
					"does not exist"),
			Entry("a message that binds no fields",
				func(ctx context.Context, _ channel.Channel) []kafka.ReadRecord {
					m := stampedMessage("Reading", nil)
					return []kafka.ReadRecord{record(
						"", createICD(ctx, m), icd.ReadMessage{Message: m.Key},
					)}
				}, "topics.0.records.0.messages.0: the task reads no fields of message "+
					`"Reading"`),
			Entry("a field whose kind does not convert to its channel",
				func(ctx context.Context, data channel.Channel) []kafka.ReadRecord {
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
				func(ctx context.Context, data channel.Channel) []kafka.ReadRecord {
					first := stampedMessage("First", nil)
					second := stampedMessage("Second", nil)
					otherData := createChannel(ctx, telem.Float64T)
					return []kafka.ReadRecord{record("", createICD(ctx, first, second),
						read(first, data),
						read(second, otherData),
					)}
				},
				"no match rule",
			),
		)

		DescribeTable("Should stream the values of all that write one virtual channel",
			func(ctx SpecContext, records func(
				ic icd.ICD, m icd.Message, ch channel.Channel,
			) []kafka.ReadRecord,
			) {
				live := channel.Channel{
					Name:     "live_" + uuid.New().String()[:8],
					DataType: telem.Float64T,
					Virtual:  true,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Create(ctx, &live)
				})).To(Succeed())
				m := jsonMessage("Reading", nil,
					jsonField("v", "/v", icd.FloatJSONField{}),
					jsonField("w", "/w", icd.FloatJSONField{}),
				)
				ic := createICD(ctx, m)
				dev := createCluster(ctx, clusterProperties())
				topic := newTopic()
				dt, t := configure(ctx, kafka.ReadConfig{
					Device: new(dev.Key),
					Topics: oneTopic(topic, records(ic, m, live)),
				})
				streamed := openStreamer(ctx, live.Key())
				start(ctx, dt, t)
				Expect(producer.ProduceSync(ctx,
					&kgo.Record{
						Topic: topic, Key: []byte("a"), Value: []byte(`{"v":1,"w":2}`),
					},
					&kgo.Record{
						Topic: topic, Key: []byte("b"), Value: []byte(`{"v":3,"w":4}`),
					},
				).FirstErr()).To(Succeed())
				var values []float64
				Eventually(func(g Gomega) {
					var res framer.StreamerResponse
					g.Expect(streamed).To(Receive(&res))
					for _, s := range res.Frame.Get(live.Key()).Series {
						values = append(values, floats(s)...)
					}
					g.Expect(values).To(ConsistOf(1.0, 2.0, 3.0, 4.0))
				}).WithTimeout(15 * time.Second).Should(Succeed())
			},
			Entry("two record keys", func(
				ic icd.ICD, m icd.Message, ch channel.Channel,
			) []kafka.ReadRecord {
				return []kafka.ReadRecord{
					record("a", ic, read(m, ch, ch)), record("b", ic, read(m, ch, ch)),
				}
			}),
			Entry("two fields of one record", func(
				ic icd.ICD, m icd.Message, ch channel.Channel,
			) []kafka.ReadRecord {
				return []kafka.ReadRecord{record("", ic, read(m, ch, ch))}
			}),
		)

		It("Should reject two records that write one channel", func(ctx SpecContext) {
			data := createChannel(ctx, telem.Float64T)
			m := stampedMessage("Reading", nil)
			ic := createICD(ctx, m)
			dev := createCluster(ctx, clusterProperties())
			cfg := kafka.ReadConfig{
				Device: new(dev.Key),
				Topics: oneTopic("t", []kafka.ReadRecord{
					record("a", ic, read(m, data)),
					record("b", ic, read(m, data)),
				}),
			}
			Expect(
				f.ConfigureTask(ctx, newTask(ctx, kafka.ReadTaskType, cfg), "cmd-1"),
			).
				Error().
				To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(fmt.Sprintf(
						"topics.0.records.1.messages.0.bindings.0.channel: "+
							`field v of message Reading (topic "t": record key "a") `+
							`and field v of message Reading (topic "t": record key `+
							`"b") both use channel %s. Give each its own channel.`,
						data.Name,
					))),
				))
		})

		DescribeTable(
			"Should reject invalid topics",
			func(ctx SpecContext, names []string, msg, description string) {
				data := createChannel(ctx, telem.Float64T)
				m := stampedMessage("Reading", nil)
				ic := createICD(ctx, m)
				topics := make([]kafka.ReadTopic, len(names))
				for i, name := range names {
					topics[i] = kafka.ReadTopic{Key: name + "-key", Name: name}
				}
				topics[0].Records = []kafka.ReadRecord{
					record("", ic, read(m, data)),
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
			data := createChannel(ctx, telem.Float64T)
			otherData := createChannel(ctx, telem.Float64T)
			m := stampedMessage("Reading", nil)
			ic := createICD(ctx, m)
			dev := createCluster(ctx, clusterProperties())
			first := record("a", ic, read(m, data))
			second := record("a", ic, read(m, otherData))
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
