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
	"strconv"
	"strings"
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/node"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/driver"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/kafka"
	kcluster "github.com/synnaxlabs/synnax/pkg/service/kafka/cluster"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/payload"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
	"github.com/twmb/franz-go/pkg/kfake"
	"github.com/twmb/franz-go/pkg/kmsg"
)

var _ = Describe("Write task with targets", func() {
	var (
		f        driver.Factory
		setpoint icd.Message
		ic       icd.ICD
	)
	BeforeEach(func(ctx SpecContext) {
		f = newFactory()
		setpoint = jsonMessage(
			"Setpoint", nil, jsonField("value", "/value", icd.FloatJSONField{}),
		)
		ic = createICD(ctx, setpoint)
	})

	// start configures and starts a task of cfg, and stops it when the spec ends.
	start := func(ctx context.Context, cfg kafka.WriteConfig) task.Task {
		GinkgoHelper()
		t := newTask(ctx, kafka.WriteTaskType, cfg)
		dt := MustSucceed(f.ConfigureTask(ctx, t, "cmd-1"))
		DeferCleanup(func(ctx SpecContext) { Expect(dt.Stop(ctx)).To(Succeed()) })
		StartRun(dt.Run)
		Expect(dt.Exec(ctx, task.Command{Task: t.Key, Type: "start", Key: "cmd-2"})).
			To(Succeed())
		stat := taskStatus(ctx, t)
		Expect(stat.Variant).To(Equal(status.VariantSuccess))
		Expect(stat.Details.Running).To(BeTrue())
		return t
	}

	// createVirtual creates a virtual float64 channel.
	createVirtual := func(ctx context.Context) channel.Channel {
		GinkgoHelper()
		ch := channel.Channel{
			Name:     "cmd_" + uuid.New().String()[:8],
			DataType: telem.Float64T,
			Virtual:  true,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return channelSvc.NewWriter(tx).Create(ctx, &ch)
		})).To(Succeed())
		return ch
	}

	// write writes s to the channel with key alone, in a writer that starts at start.
	write := func(
		ctx context.Context,
		key channel.Key,
		start telem.TimeStamp,
		s telem.Series,
	) {
		GinkgoHelper()
		w := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
			Keys:           channel.Keys{key},
			Start:          start,
			ControlSubject: testSubject,
		}))
		Expect(MustSucceed(w.Write(frame.NewUnary(key, s)))).To(BeTrue())
		Expect(w.Close()).To(Succeed())
	}

	// createFree creates a free index and a free float64 channel on it, as a
	// calculation or an Arc program writes them.
	createFree := func(ctx context.Context) (index, data channel.Channel) {
		GinkgoHelper()
		suffix := uuid.New().String()[:8]
		index = channel.Channel{
			Name:        "free_idx_" + suffix,
			DataType:    telem.TimestampT,
			IsIndex:     true,
			Virtual:     true,
			Leaseholder: node.KeyFree,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return channelSvc.NewWriter(tx).Create(ctx, &index)
		})).To(Succeed())
		data = channel.Channel{
			Name:        "free_" + suffix,
			DataType:    telem.Float64T,
			LocalIndex:  index.LocalKey,
			Virtual:     true,
			Leaseholder: node.KeyFree,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return channelSvc.NewWriter(tx).Create(ctx, &data)
		})).To(Succeed())
		return index, data
	}

	// writeSeries writes the series of keys in one frame, in a writer that starts at
	// start.
	writeSeries := func(
		ctx context.Context,
		start telem.TimeStamp,
		keys []channel.Key,
		series []telem.Series,
	) {
		GinkgoHelper()
		w := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
			Keys:           channel.Keys(keys).Unique(),
			Start:          start,
			ControlSubject: testSubject,
		}))
		Expect(MustSucceed(w.Write(frame.NewMulti(keys, series)))).To(BeTrue())
		Expect(w.Close()).To(Succeed())
	}

	It("Should produce the payload of each command with the time of its index",
		func(ctx SpecContext) {
			index, data := createIndexed(ctx, telem.Float64T)
			dev := createCluster(ctx, clusterProperties())
			topic := uniqueTopic()
			wt := writeTarget(topic, ic, setpoint, command(setpoint, 0, data))
			wt.RecordKey = "pump"
			start(ctx, kafka.WriteConfig{
				Device:  new(dev.Key),
				Targets: []kafka.WriteTarget{wt},
			})
			stamp := telem.TimeStamp(10 * telem.Second)
			writeFrame(ctx, index, data,
				[]telem.TimeStamp{stamp, stamp + telem.SecondTS},
				telem.NewSeriesV(1.5, 2.5),
			)
			recs := consume(ctx, topic, 2)
			Expect(decode(recs[0])).To(Equal(map[string]any{"value": 1.5}))
			Expect(decode(recs[1])).To(Equal(map[string]any{"value": 2.5}))
			Expect(string(recs[0].Key)).To(Equal("pump"))
			// Kafka record timestamps carry millisecond precision.
			Expect(recs[0].Timestamp.UnixMilli()).To(Equal(int64(10_000)))
			Expect(recs[1].Timestamp.UnixMilli()).To(Equal(int64(11_000)))
		},
	)

	It(
		"Should give the record of a virtual channel the time it was produced and no key",
		func(ctx SpecContext) {
			ch := createVirtual(ctx)
			dev := createCluster(ctx, clusterProperties())
			topic := uniqueTopic()
			start(ctx, kafka.WriteConfig{
				Device: new(dev.Key),
				Targets: []kafka.WriteTarget{
					writeTarget(topic, ic, setpoint, command(setpoint, 0, ch)),
				},
			})
			before := time.Now().Truncate(time.Millisecond)
			write(ctx, ch.Key(), telem.Now(), telem.NewSeriesV(3.0))
			recs := consume(ctx, topic, 1)
			Expect(decode(recs[0])).To(Equal(map[string]any{"value": 3.0}))
			Expect(recs[0].Key).To(BeNil())
			Expect(recs[0].Timestamp).To(BeTemporally(">=", before))
			Expect(recs[0].Timestamp).To(BeTemporally("<=", time.Now()))
		},
	)

	It("Should give the record of a virtual timestamp command the time it was produced",
		func(ctx SpecContext) {
			ch := channel.Channel{
				Name:     "cmd_" + uuid.New().String()[:8],
				DataType: telem.TimestampT,
				Virtual:  true,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).Create(ctx, &ch)
			})).To(Succeed())
			at := jsonMessage("At", nil, jsonField("at", "/at",
				icd.TimestampJSONField{TimeFormat: payload.TimeFormatUnixNs},
			))
			atICD := createICD(ctx, at)
			dev := createCluster(ctx, clusterProperties())
			topic := uniqueTopic()
			start(ctx, kafka.WriteConfig{
				Device: new(dev.Key),
				Targets: []kafka.WriteTarget{
					writeTarget(topic, atICD, at, command(at, 0, ch)),
				},
			})
			before := time.Now().Truncate(time.Millisecond)
			write(ctx, ch.Key(), telem.Now(), telem.NewSeriesSecondsTSV(5))
			recs := consume(ctx, topic, 1)
			Expect(recs[0].Timestamp).To(BeTemporally(">=", before))
			Expect(recs[0].Timestamp).To(BeTemporally("<=", time.Now()))
		},
	)

	It("Should skip a disabled target", func(ctx SpecContext) {
		ch := createVirtual(ctx)
		dev := createCluster(ctx, clusterProperties())
		topic := uniqueTopic()
		disabled := writeTarget(uniqueTopic(), icd.ICD{Key: uuid.New()}, setpoint)
		disabled.Disabled = true
		start(ctx, kafka.WriteConfig{
			Device: new(dev.Key),
			Targets: []kafka.WriteTarget{
				disabled,
				writeTarget(topic, ic, setpoint, command(setpoint, 0, ch)),
			},
		})
		write(ctx, ch.Key(), telem.Now(), telem.NewSeriesV(4.0))
		Expect(decode(consume(ctx, topic, 1)[0])).
			To(Equal(map[string]any{"value": 4.0}))
	})

	DescribeTable("Should refuse a task with no enabled target",
		func(ctx SpecContext, cfg func(context.Context, kcluster.Key) any) {
			dev := createCluster(ctx, clusterProperties())
			t := newTask(ctx, kafka.WriteTaskType, cfg(ctx, dev.Key))
			Expect(f.ConfigureTask(ctx, t, "cmd-1")).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(
					"targets: the task has no enabled targets",
				),
			))
		},
		Entry("a config from before ICDs, which has channels and no targets",
			func(ctx context.Context, dev kcluster.Key) any {
				return map[string]any{
					"device":     dev,
					"topic":      uniqueTopic(),
					"record_key": "channel_name",
					"channels": []any{map[string]any{
						"key":     "c1",
						"channel": createVirtual(ctx).Key(),
					}},
				}
			},
		),
		Entry("a disabled target", func(ctx context.Context, dev kcluster.Key) any {
			ch := createVirtual(ctx)
			wt := writeTarget(uniqueTopic(), ic, setpoint, command(setpoint, 0, ch))
			wt.Disabled = true
			return kafka.WriteConfig{Device: &dev, Targets: []kafka.WriteTarget{wt}}
		}),
		Entry("no targets", func(_ context.Context, dev kcluster.Key) any {
			return kafka.WriteConfig{Device: &dev, Targets: []kafka.WriteTarget{}}
		}),
	)

	// named returns the text of the error for topic, a topic name that Kafka does not
	// accept.
	named := func(topic string) string {
		return "topic " + strconv.Quote(topic) +
			" must be 1 to 249 letters, digits, periods, underscores, or hyphens"
	}

	DescribeTable(
		"Should refuse an enabled target whose topic Kafka does not accept",
		func(ctx SpecContext, topic, problem string) {
			ch := createVirtual(ctx)
			dev := createCluster(ctx, clusterProperties())
			t := newTask(ctx, kafka.WriteTaskType, kafka.WriteConfig{
				Device: new(dev.Key),
				Targets: []kafka.WriteTarget{
					writeTarget(uniqueTopic(), ic, setpoint, command(setpoint, 0, ch)),
					writeTarget(topic, ic, setpoint, command(setpoint, 0, ch)),
				},
			})
			Expect(f.ConfigureTask(ctx, t, "cmd-1")).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError("targets.1.topic: "+problem),
			))
		},
		Entry("no topic", "", "the topic is empty"),
		Entry("a space", "plant pumps", named("plant pumps")),
		Entry("a character that Kafka forbids", "plant/pumps", named("plant/pumps")),
		Entry("a letter that is not ASCII", "plänt", named("plänt")),
		Entry(
			"250 characters",
			strings.Repeat("a", 250),
			named(strings.Repeat("a", 250)),
		),
		Entry("one period", ".", `the topic cannot be "." or ".."`),
		Entry("two periods", "..", `the topic cannot be "." or ".."`),
	)

	It(
		"Should refuse an enabled target whose ICD does not exist",
		func(ctx SpecContext) {
			ch := createVirtual(ctx)
			dev := createCluster(ctx, clusterProperties())
			missing := icd.ICD{Key: uuid.New()}
			t := newTask(ctx, kafka.WriteTaskType, kafka.WriteConfig{
				Device: new(dev.Key),
				Targets: []kafka.WriteTarget{
					writeTarget(uniqueTopic(), ic, setpoint, command(setpoint, 0, ch)),
					writeTarget(
						uniqueTopic(),
						missing,
						setpoint,
						command(setpoint, 0, ch),
					),
				},
			})
			Expect(f.ConfigureTask(ctx, t, "cmd-1")).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("icd: ICD %s does not exist", missing.Key)),
			))
		},
	)

	It("Should send to a 249-character topic with each kind of allowed character",
		func(ctx SpecContext) {
			ch := createVirtual(ctx)
			dev := createCluster(ctx, clusterProperties())
			topic := uniqueTopic() + "._-"
			topic += strings.Repeat("A9", (249-len(topic))/2)
			Expect(topic).To(HaveLen(249))
			start(ctx, kafka.WriteConfig{
				Device: new(dev.Key),
				Targets: []kafka.WriteTarget{
					writeTarget(topic, ic, setpoint, command(setpoint, 0, ch)),
				},
			})
			write(ctx, ch.Key(), telem.Now(), telem.NewSeriesV(4.0))
			Expect(decode(consume(ctx, topic, 1)[0])).
				To(Equal(map[string]any{"value": 4.0}))
		},
	)

	It("Should drop a command that arrives without its time", func(ctx SpecContext) {
		index, data := createIndexed(ctx, telem.Float64T)
		dev := createCluster(ctx, clusterProperties())
		topic := uniqueTopic()
		t := start(ctx, kafka.WriteConfig{
			Device: new(dev.Key),
			Targets: []kafka.WriteTarget{
				writeTarget(topic, ic, setpoint, command(setpoint, 0, data)),
			},
		})
		stamp := telem.TimeStamp(20 * telem.Second)
		clock := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
			Keys:           channel.Keys{index.Key()},
			Start:          stamp,
			ControlSubject: testSubject,
			// The stamp must be visible before the commands arrive, or both commands
			// go past the stamps.
			Sync: new(true),
		}))
		Expect(MustSucceed(clock.Write(frame.NewUnary(
			index.Key(),
			telem.NewSeries([]telem.TimeStamp{stamp}),
		)))).To(BeTrue())
		// The second command goes past the stamps of the open writer of the index, so
		// it arrives with no stamp.
		commands := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
			Keys:           channel.Keys{data.Key()},
			Start:          stamp,
			ControlSubject: testSubject,
		}))
		Expect(MustSucceed(commands.Write(frame.NewUnary(
			data.Key(),
			telem.NewSeriesV(1.5, 2.5),
		)))).To(BeTrue())
		recs := consume(ctx, topic, 1)
		Expect(decode(recs[0])).To(Equal(map[string]any{"value": 1.5}))
		Expect(recs[0].Timestamp.UnixMilli()).To(Equal(int64(20_000)))
		Eventually(func(g Gomega) {
			stat := taskStatus(ctx, t)
			g.Expect(stat.Variant).To(Equal(status.VariantWarning))
			g.Expect(stat.Message).To(Equal("Skipped 1 of 2 commands"))
			g.Expect(stat.Description).To(Equal(
				"Command for target " + topic + ": the command arrived without its time",
			))
		}).Should(Succeed())
		Expect(MustSucceed(clock.Write(frame.NewUnary(
			index.Key(),
			telem.NewSeries([]telem.TimeStamp{stamp + telem.SecondTS}),
		)))).To(BeTrue())
		Expect(clock.Close()).To(Succeed())
		Expect(commands.Close()).To(Succeed())
	})

	It("Should drop a command that arrives before the stamps of its index",
		func(ctx SpecContext) {
			index, data := createIndexed(ctx, telem.Float64T)
			dev := createCluster(ctx, clusterProperties())
			topic := uniqueTopic()
			t := start(ctx, kafka.WriteConfig{
				Device: new(dev.Key),
				Targets: []kafka.WriteTarget{
					writeTarget(topic, ic, setpoint, command(setpoint, 0, data)),
				},
			})
			stamp := telem.TimeStamp(20 * telem.Second)
			clock := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
				Keys:           channel.Keys{index.Key()},
				Start:          stamp,
				ControlSubject: testSubject,
				Sync:           new(true),
			}))
			commands := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
				Keys:           channel.Keys{data.Key()},
				Start:          stamp,
				ControlSubject: testSubject,
				Sync:           new(true),
			}))
			Expect(MustSucceed(commands.Write(frame.NewUnary(
				data.Key(),
				telem.NewSeriesV(1.5),
			)))).To(BeTrue())
			Eventually(func(g Gomega) {
				stat := taskStatus(ctx, t)
				g.Expect(stat.Variant).To(Equal(status.VariantWarning))
				g.Expect(stat.Message).To(Equal("Skipped 1 of 1 command"))
				g.Expect(stat.Description).To(Equal(
					"Command for target " + topic +
						": the command arrived without its time",
				))
			}).Should(Succeed())
			// The stamp streams to the task after the command, and sends nothing.
			Expect(MustSucceed(clock.Write(frame.NewUnary(
				index.Key(),
				telem.NewSeries([]telem.TimeStamp{stamp}),
			)))).To(BeTrue())
			Expect(clock.Close()).To(Succeed())
			Expect(commands.Close()).To(Succeed())
			later := stamp + telem.SecondTS
			writeFrame(
				ctx,
				index,
				data,
				[]telem.TimeStamp{later},
				telem.NewSeriesV(3.5),
			)
			recs := consume(ctx, topic, 1)
			Expect(decode(recs[0])).To(Equal(map[string]any{"value": 3.5}))
			Expect(recs[0].Timestamp.UnixMilli()).To(Equal(int64(21_000)))
		},
	)

	It("Should give each of two series of commands in one frame its own time",
		func(ctx SpecContext) {
			index, data := createFree(ctx)
			dev := createCluster(ctx, clusterProperties())
			topic := uniqueTopic()
			start(ctx, kafka.WriteConfig{
				Device: new(dev.Key),
				Targets: []kafka.WriteTarget{
					writeTarget(topic, ic, setpoint, command(setpoint, 0, data)),
				},
			})
			writeSeries(ctx, telem.SecondTS,
				[]channel.Key{index.Key(), data.Key(), index.Key(), data.Key()},
				[]telem.Series{
					telem.NewSeriesSecondsTSV(30),
					telem.NewSeriesV(1.5),
					telem.NewSeriesSecondsTSV(40),
					telem.NewSeriesV(2.5),
				},
			)
			recs := consume(ctx, topic, 2)
			Expect(decode(recs[0])).To(Equal(map[string]any{"value": 1.5}))
			Expect(decode(recs[1])).To(Equal(map[string]any{"value": 2.5}))
			Expect(recs[0].Timestamp.UnixMilli()).To(Equal(int64(30_000)))
			Expect(recs[1].Timestamp.UnixMilli()).To(Equal(int64(40_000)))
		},
	)

	It("Should send the commands that have a time and skip the rest",
		func(ctx SpecContext) {
			index, data := createFree(ctx)
			dev := createCluster(ctx, clusterProperties())
			topic := uniqueTopic()
			t := start(ctx, kafka.WriteConfig{
				Device: new(dev.Key),
				Targets: []kafka.WriteTarget{
					writeTarget(topic, ic, setpoint, command(setpoint, 0, data)),
				},
			})
			writeSeries(ctx, telem.SecondTS,
				[]channel.Key{index.Key(), data.Key()},
				[]telem.Series{
					telem.NewSeriesSecondsTSV(50, 51),
					telem.NewSeriesV(1.5, 2.5, 3.5),
				},
			)
			recs := consume(ctx, topic, 2)
			Expect(decode(recs[0])).To(Equal(map[string]any{"value": 1.5}))
			Expect(decode(recs[1])).To(Equal(map[string]any{"value": 2.5}))
			Expect(recs[0].Timestamp.UnixMilli()).To(Equal(int64(50_000)))
			Expect(recs[1].Timestamp.UnixMilli()).To(Equal(int64(51_000)))
			Eventually(func(g Gomega) {
				stat := taskStatus(ctx, t)
				g.Expect(stat.Variant).To(Equal(status.VariantWarning))
				g.Expect(stat.Message).To(Equal("Skipped 1 of 3 commands"))
				g.Expect(stat.Description).To(Equal(
					"Command for target " + topic +
						": the command arrived without its time",
				))
			}).Should(Succeed())
		},
	)

	It("Should send each command in the type it had at the start after a type change",
		func(ctx SpecContext) {
			ch := channel.Channel{
				Name:     "cmd_" + uuid.New().String()[:8],
				DataType: telem.Int32T,
				Virtual:  true,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).Create(ctx, &ch)
			})).To(Succeed())
			dev := createCluster(ctx, clusterProperties())
			topic := uniqueTopic()
			t := start(ctx, kafka.WriteConfig{
				Device: new(dev.Key),
				Targets: []kafka.WriteTarget{
					writeTarget(topic, ic, setpoint, command(setpoint, 0, ch)),
				},
			})
			old := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
				Keys:           channel.Keys{ch.Key()},
				Start:          telem.Now(),
				ControlSubject: testSubject,
			}))
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).
					ChangeDataType(ctx, ch.Key(), telem.Float64T)
			})).To(Succeed())
			Expect(MustSucceed(old.Write(
				frame.NewUnary(ch.Key(), telem.NewSeriesV[int32](5)),
			))).To(BeTrue())
			Expect(old.Close()).To(Succeed())
			write(ctx, ch.Key(), telem.Now(), telem.NewSeriesV(7.0, 2.5))
			recs := consume(ctx, topic, 2)
			Expect(decode(recs[0])).To(Equal(map[string]any{"value": 5.0}))
			Expect(decode(recs[1])).To(Equal(map[string]any{"value": 7.0}))
			Eventually(func(g Gomega) {
				stat := taskStatus(ctx, t)
				g.Expect(stat.Variant).To(Equal(status.VariantWarning))
				g.Expect(stat.Message).To(Equal("Skipped 1 of 3 commands"))
				g.Expect(stat.Description).To(HavePrefix(
					"Command for target " + topic + ": channel " + ch.Name + ": ",
				))
				g.Expect(stat.Details.Running).To(BeTrue())
			}).Should(Succeed())
		},
	)

	It("Should warn and keep running when the cluster does not take a record",
		func(ctx SpecContext) {
			lost := MustSucceed(newFakeCluster(
				kfake.NumBrokers(1),
				kfake.AllowAutoTopicCreation(),
			))
			DeferCleanup(lost.Close)
			lost.ControlKey(
				kmsg.Produce.Int16(),
				func(kmsg.Request) (kmsg.Response, error, bool) {
					lost.KeepControl()
					return nil, errors.New("cluster lost"), true
				},
			)
			f = newFactory(kafka.FactoryConfig{
				PingTimeout:    200 * telem.Millisecond,
				MetadataMinAge: 100 * telem.Millisecond,
			})
			ch := createVirtual(ctx)
			dev := createCluster(ctx, kafka.Properties{Brokers: lost.ListenAddrs()})
			topic := uniqueTopic()
			t := start(ctx, kafka.WriteConfig{
				Device: new(dev.Key),
				Targets: []kafka.WriteTarget{
					writeTarget(topic, ic, setpoint, command(setpoint, 0, ch)),
				},
			})
			write(ctx, ch.Key(), telem.Now(), telem.NewSeriesV(5.0))
			Eventually(func(g Gomega) {
				stat := taskStatus(ctx, t)
				g.Expect(stat.Variant).To(Equal(status.VariantWarning))
				g.Expect(stat.Message).To(Equal("Failed to write data"))
				g.Expect(stat.Description).
					To(HavePrefix("producing to topic " + topic + ": "))
				g.Expect(stat.Details.Running).To(BeTrue())
			}).WithTimeout(15 * time.Second).Should(Succeed())
		},
	)
})
