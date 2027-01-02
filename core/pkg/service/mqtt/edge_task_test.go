// Copyright 2027 Synnax Labs, Inc.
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
	"math"
	"slices"
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	calctestutil "github.com/synnaxlabs/synnax/pkg/service/calculation/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/driver"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/mqtt"
	mqttbroker "github.com/synnaxlabs/synnax/pkg/service/mqtt/broker"
	"github.com/synnaxlabs/synnax/pkg/service/mqtt/sparkplug"
	"github.com/synnaxlabs/synnax/pkg/service/mqtt/sparkplug/pb"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/service/tls"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// edgeTag returns the config of one tag of an edge node task.
func edgeTag(name string, ch channel.Channel, tagType string) map[string]any {
	return map[string]any{
		"key":      name,
		"name":     name,
		"channel":  ch.Key(),
		"tag_type": tagType,
	}
}

// edgeConfig returns the config of an edge node task for plant/line1 whose commands
// write with authority 200.
func edgeConfig(dev mqttbroker.Broker, tags ...map[string]any) msgpack.EncodedJSON {
	list := make([]any, len(tags))
	for i, t := range tags {
		list[i] = t
	}
	return msgpack.EncodedJSON{
		"device":    dev.Key,
		"group":     "plant",
		"edge_node": "line1",
		"authority": 200,
		"tags":      list,
	}
}

func millis(ts telem.TimeStamp) uint64 { return uint64(ts / telem.MillisecondTS) }

var _ = Describe("Edge task", func() {
	var (
		broker  *testBroker
		rackKey rack.Key
		dev     mqttbroker.Broker
		factory driver.Factory
		host    *testHost
	)

	BeforeEach(func(ctx SpecContext) {
		broker = startBroker()
		rackKey = createRack(ctx)
		dev = createBroker(ctx, rackKey, broker.port)
		factory = newFactory(64)
		host = startHost(broker)
	})

	// start configures and starts an edge task, and waits for its birth.
	start := func(
		ctx context.Context,
		cfg msgpack.EncodedJSON,
		slots ...task.ChannelSlot,
	) (driver.Task, task.Task) {
		GinkgoHelper()
		t := newTask(ctx, rackKey, mqtt.EdgeTaskType, cfg)
		t.ChannelSlots = slots
		configured := configure(ctx, factory, t)
		Expect(configured.Exec(ctx, task.Command{Type: "start", Key: "start"})).
			To(Succeed())
		Eventually(host.births).Should(HaveLen(1))
		return configured, t
	}

	// nextStamp returns the first of samples timestamps one millisecond apart, after
	// every sample written so far. A coarse platform clock repeats values, and Cesium
	// takes only data that comes after what it holds.
	var lastStamp telem.TimeStamp
	nextStamp := func(samples int64) telem.TimeStamp {
		stamp := telem.Now()
		if stamp <= lastStamp {
			stamp = lastStamp + 1
		}
		lastStamp = stamp + telem.TimeStamp(samples-1)*telem.MillisecondTS
		return stamp
	}

	// stream writes series on ch, with times when ch is stored, until check passes,
	// because a streamer misses the frames written before it connects. Each attempt
	// writes at a later time, and check receives the timestamp of the first sample of
	// every attempt so far, because the NDATA of an attempt can arrive after its check
	// ran.
	stream := func(
		ctx context.Context,
		ch channel.Channel,
		series telem.Series,
		check func(g Gomega, written []telem.TimeStamp),
	) {
		GinkgoHelper()
		w := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
			Keys:           channel.Keys{ch.Key()},
			Start:          nextStamp(1),
			ControlSubject: testSubject,
		}))
		defer func() { Expect(w.Close()).To(Succeed()) }()
		var written []telem.TimeStamp
		Eventually(func(g Gomega) {
			stamp := nextStamp(series.Len())
			fr := frame.NewUnary(ch.Key(), series)
			if !ch.Virtual {
				stamps := make([]telem.TimeStamp, series.Len())
				for i := range stamps {
					stamps[i] = stamp + telem.TimeStamp(i)*telem.MillisecondTS
				}
				fr = fr.Append(w.Clocks()[ch.Key()], telem.NewSeriesV(stamps...))
			}
			g.Expect(w.Write(fr)).To(BeTrue())
			written = append(written, stamp)
			check(g, written)
		}).Should(Succeed())
	}

	// streamValue writes series on ch until the host sees an NDATA with it. For a
	// stored channel it returns the timestamp of the attempt that the host saw.
	streamValue := func(
		ctx context.Context,
		ch channel.Channel,
		series telem.Series,
	) telem.TimeStamp {
		GinkgoHelper()
		if ch.Virtual {
			before := len(host.data())
			stream(ctx, ch, series, func(g Gomega, _ []telem.TimeStamp) {
				g.Expect(len(host.data())).To(BeNumerically(">", before))
			})
			return 0
		}
		var seen, last telem.TimeStamp
		stream(ctx, ch, series, func(g Gomega, written []telem.TimeStamp) {
			last = written[len(written)-1]
			for _, stamp := range written {
				if len(host.dataAt(stamp)) > 0 {
					seen = stamp
					return
				}
			}
			g.Expect(written).To(BeEmpty(), "no NDATA for a written stamp yet")
		})
		// A spec may drop the connection next, which fails a publish still in flight.
		Eventually(func() []hostMessage { return host.dataAt(last) }).
			ShouldNot(BeEmpty())
		return seen
	}

	expectSequential := func(seqs []uint64) {
		GinkgoHelper()
		for i, seq := range seqs {
			Expect(seq).To(Equal(uint64(i)))
		}
	}

	expectStatus := func(
		ctx context.Context,
		t task.Task,
		variant status.Variant,
		description string,
	) {
		GinkgoHelper()
		Eventually(func(g Gomega) {
			stat := taskStatus(ctx, t)
			g.Expect(stat.Variant).To(Equal(variant))
			g.Expect(stat.Description).To(ContainSubstring(description))
			g.Expect(stat.Details.Running).To(BeTrue())
		}, 10*time.Second).Should(Succeed())
	}

	DescribeTable("Should report a drop that strands a publish in the client",
		func(ctx SpecContext, blocks bool) {
			stall := newPublishStall(blocks)
			factory = stall.factory()
			ch := createVirtual(ctx, telem.Float64T)
			_, t := start(ctx, edgeConfig(dev, edgeTag("temp", ch, "double")))
			DeferCleanup(stall.release)
			stall.armed.Store(true)
			stream(
				ctx,
				ch,
				telem.NewSeriesV(1.5),
				func(g Gomega, _ []telem.TimeStamp) {
					g.Expect(stall.stalled.Load()).To(BeTrue())
				},
			)
			// The broker refuses the reconnect, so the warning holds until the check.
			broker.refusing.Store(true)
			broker.dropClients()
			Eventually(func(g Gomega) {
				stat := taskStatus(ctx, t)
				g.Expect(stat.Variant).To(Equal(status.VariantWarning))
				g.Expect(stat.Description).To(ContainSubstring("not connected"))
				g.Expect(stat.Details.Running).To(BeTrue())
			}, 3*time.Second).Should(Succeed())
			broker.refusing.Store(false)
			stall.release()
			Eventually(host.births, 10*time.Second).Should(HaveLen(2))
			expectStatus(ctx, t, status.VariantSuccess, "")
		},
		Entry("with a token that never completes", false),
		Entry("with a call that blocks", true),
	)

	Describe("Leaving the broker while the client blocks a publish", func() {
		var (
			stall      *publishStall
			ch         channel.Channel
			configured driver.Task
		)

		BeforeEach(func(ctx SpecContext) {
			stall = newPublishStall(true)
			factory = stall.factory()
			ch = createVirtual(ctx, telem.Float64T)
			configured, _ = start(ctx, edgeConfig(dev, edgeTag("temp", ch, "double")))
			DeferCleanup(stall.release)
			stall.armed.Store(true)
		})

		// The next publish is the NDEATH unless a spec blocks an NDATA first.
		blockData := func(ctx context.Context) {
			GinkgoHelper()
			stream(ctx, ch, telem.NewSeriesV(1.5), func(
				g Gomega, _ []telem.TimeStamp,
			) {
				g.Expect(stall.stalled.Load()).To(BeTrue())
			})
		}
		// The writer waits for its turn behind a blocked NBIRTH.
		blockBirth := func(ctx context.Context) {
			GinkgoHelper()
			host.sendRebirth()
			Eventually(stall.stalled.Load).Should(BeTrue())
			w := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
				Keys:           channel.Keys{ch.Key()},
				Start:          nextStamp(1),
				ControlSubject: testSubject,
			}))
			Expect(w.Write(frame.NewUnary(ch.Key(), telem.NewSeriesV(1.5)))).
				To(BeTrue())
			Expect(w.Close()).To(Succeed())
		}
		blockDeath := func(context.Context) {}

		DescribeTable("Should connect again for an edit of the broker",
			func(ctx SpecContext, block func(context.Context)) {
				block(ctx)
				editBroker(ctx, dev, "keep_alive", 20*telem.Second)
				Eventually(host.births, 5*time.Second).Should(HaveLen(2))
				Eventually(host.deaths).Should(HaveLen(1))
				Expect(stall.stalled.Load()).To(BeTrue())
				Expect(publishWatchers()).To(BeNumerically(">", 0))
			},
			Entry("under an NDATA", blockData),
			Entry("under an NBIRTH", blockBirth),
			Entry("under the NDEATH", blockDeath),
		)

		DescribeTable("Should stop",
			func(ctx SpecContext, block func(context.Context)) {
				block(ctx)
				stopped := make(chan error, 1)
				go func() { stopped <- configured.Stop(ctx) }()
				Eventually(stopped, 5*time.Second).Should(Receive(BeNil()))
				Eventually(host.deaths).Should(HaveLen(1))
				Expect(stall.stalled.Load()).To(BeTrue())
				Expect(publishWatchers()).To(BeNumerically(">", 0))
			},
			Entry("under an NDATA", blockData),
			Entry("under an NBIRTH", blockBirth),
			Entry("under the NDEATH", blockDeath),
		)
	})

	It("Should release a publish that the broker never answers",
		func(ctx SpecContext) {
			stall := newPublishStall(false)
			// The publish watcher must outlive the stream call below, which ends after
			// the stall.
			stall.operationTimeout = 3 * time.Second
			factory = stall.factory()
			ch := createVirtual(ctx, telem.Float64T)
			start(ctx, edgeConfig(dev, edgeTag("temp", ch, "double")))
			DeferCleanup(stall.release)
			stall.armed.Store(true)
			stream(
				ctx,
				ch,
				telem.NewSeriesV(1.5),
				func(g Gomega, _ []telem.TimeStamp) {
					g.Expect(stall.stalled.Load()).To(BeTrue())
				},
			)
			Expect(publishWatchers()).To(BeNumerically(">", 0))
			// Twice the timeout: a session with the default 10 s timeout fails it.
			Eventually(publishWatchers, 6*time.Second).Should(BeZero())
		},
		SpecTimeout(30*time.Second),
	)

	It("Should stop its session when the context of Factory.Run ends",
		func(ctx SpecContext) {
			f := MustOpen(mqtt.OpenFactory(factoryConfig(64)))
			stopRun := StartRun(f.Run)
			factory = f
			ch := createVirtual(ctx, telem.Float64T)
			start(ctx, edgeConfig(dev, edgeTag("temp", ch, "double")))
			connected := broker.clientCount()
			stopRun()
			Eventually(broker.clientCount).Should(Equal(connected - 1))
		},
	)

	It("Should connect a task that starts before Factory.Run once Run starts",
		func(ctx SpecContext) {
			f := MustOpen(mqtt.OpenFactory(factoryConfig(64)))
			t := newTask(ctx, rackKey, mqtt.EdgeTaskType, edgeConfig(
				dev,
				edgeTag("temp", createVirtual(ctx, telem.Float64T), "double"),
			))
			configured := configure(ctx, f, t)
			started := make(chan error, 1)
			go func() {
				started <- configured.Exec(ctx, task.Command{Type: "start", Key: "start"})
			}()
			Consistently(started, 200*time.Millisecond).ShouldNot(Receive())
			Expect(host.births()).To(BeEmpty())
			StartRun(f.Run)
			Eventually(started).Should(Receive(BeNil()))
			Eventually(host.births).Should(HaveLen(1))
		},
	)

	It("Should fail to start after Factory.Run returns", func(ctx SpecContext) {
		f := MustOpen(mqtt.OpenFactory(factoryConfig(64)))
		StartRun(f.Run)()
		t := newTask(ctx, rackKey, mqtt.EdgeTaskType, edgeConfig(
			dev,
			edgeTag("temp", createVirtual(ctx, telem.Float64T), "double"),
		))
		configured := configure(ctx, f, t)
		Expect(configured.Exec(ctx, task.Command{Type: "start", Key: "start"})).
			To(Succeed())
		stat := taskStatus(ctx, t)
		Expect(stat.Variant).To(Equal(status.VariantError))
		Expect(stat.Message).To(Equal("Failed to start task"))
		Expect(stat.Description).To(ContainSubstring("the MQTT factory has stopped"))
	})

	Describe("Birth", func() {
		It("Should publish an NBIRTH on start that declares every tag",
			func(ctx SpecContext) {
				data := createChannels(ctx, telem.Float64T)
				count := createVirtual(ctx, telem.Int32T)
				before := millis(telem.Now())
				_, t := start(ctx, edgeConfig(dev,
					edgeTag("temp", data[0], "double"),
					edgeTag("count", count, "int32"),
				))
				after := millis(telem.Now())
				birth := host.births()[0]
				Expect(birth.topic).To(Equal("spBv1.0/plant/NBIRTH/line1"))
				Expect(birth.qos).To(BeZero())
				Expect(birth.retained).To(BeFalse())
				Expect(birth.payload.Seq).To(HaveValue(Equal(uint64(0))))
				Expect(birth.payload.GetTimestamp()).To(And(
					BeNumerically(">=", before), BeNumerically("<=", after),
				))
				Expect(birth.payload.Metrics).To(HaveLen(4))
				bdSeq := birth.payload.Metrics[0]
				Expect(bdSeq.GetName()).To(Equal(sparkplug.BdSeqMetric))
				Expect(bdSeq.GetDatatype()).To(BeEquivalentTo(sparkplug.Int64))
				Expect(bdSeq.GetValue()).To(Equal(
					&pb.Payload_Metric_LongValue{LongValue: 0},
				))
				rebirth := birth.payload.Metrics[1]
				Expect(rebirth.GetName()).To(Equal(sparkplug.RebirthMetric))
				Expect(rebirth.GetDatatype()).To(BeEquivalentTo(sparkplug.Boolean))
				Expect(rebirth.GetValue()).To(Equal(
					&pb.Payload_Metric_BooleanValue{BooleanValue: false},
				))
				temp := birth.payload.Metrics[2]
				Expect(temp.GetName()).To(Equal("temp"))
				Expect(temp.Alias).To(HaveValue(Equal(uint64(1))))
				Expect(temp.GetDatatype()).To(BeEquivalentTo(sparkplug.Double))
				Expect(temp.GetIsNull()).To(BeTrue())
				Expect(temp.GetValue()).To(BeNil())
				countMetric := birth.payload.Metrics[3]
				Expect(countMetric.GetName()).To(Equal("count"))
				Expect(countMetric.Alias).To(HaveValue(Equal(uint64(2))))
				Expect(countMetric.GetDatatype()).To(BeEquivalentTo(sparkplug.Int32))
				Expect(countMetric.GetIsNull()).To(BeTrue())
				// The edge node listens for commands on its own client.
				Expect(broker.clientCount()).To(Equal(1))
				Expect(broker.subscriptions()).To(Equal(1))
				stat := taskStatus(ctx, t)
				Expect(stat.Variant).To(Equal(status.VariantSuccess))
				Expect(stat.Details.Running).To(BeTrue())
			},
		)

		It("Should skip a disabled tag and alias the enabled ones in order",
			func(ctx SpecContext) {
				ch := createVirtual(ctx, telem.Float64T)
				disabled := edgeTag("off", ch, "double")
				disabled["disabled"] = true
				start(ctx, edgeConfig(dev,
					disabled, edgeTag("a", ch, "double"), edgeTag("b", ch, "double"),
				))
				birth := host.births()[0]
				Expect(birth.payload.Metrics).To(HaveLen(4))
				Expect(birth.payload.Metrics[2].GetName()).To(Equal("a"))
				Expect(birth.payload.Metrics[2].Alias).To(HaveValue(Equal(uint64(1))))
				Expect(birth.payload.Metrics[3].GetName()).To(Equal("b"))
				Expect(birth.payload.Metrics[3].Alias).To(HaveValue(Equal(uint64(2))))
			},
		)

		It("Should publish the birth again with the last values on a rebirth request",
			func(ctx SpecContext) {
				data := createChannels(ctx, telem.Float64T)
				count := createVirtual(ctx, telem.Int32T)
				start(ctx, edgeConfig(dev,
					edgeTag("temp", data[0], "double"),
					edgeTag("count", count, "int32"),
				))
				streamValue(ctx, data[0], telem.NewSeriesV(21.5))
				host.sendRebirth()
				Eventually(host.births).Should(HaveLen(2))
				birth := host.births()[1]
				Expect(birth.payload.Seq).To(HaveValue(Equal(uint64(0))))
				Expect(birth.bdSeq()).To(Equal(uint64(0)))
				Expect(birth.metric(sparkplug.RebirthMetric).GetBooleanValue()).
					To(BeFalse())
				temp := birth.metric("temp")
				Expect(temp.Alias).To(HaveValue(Equal(uint64(1))))
				Expect(temp.GetIsNull()).To(BeFalse())
				Expect(temp.GetValue()).To(Equal(
					&pb.Payload_Metric_DoubleValue{DoubleValue: 21.5},
				))
				// The value keeps its time.
				messages := host.data()
				published := make([]uint64, len(messages))
				for i, m := range messages {
					published[i] = m.payload.Metrics[0].GetTimestamp()
				}
				Expect(temp.GetTimestamp()).To(BeElementOf(published))
				Expect(birth.metric("count").GetIsNull()).To(BeTrue())
				// The rebirth starts the sequence again.
				streamValue(ctx, data[0], telem.NewSeriesV(22.5))
				// A retried write can publish one more NDATA between the two reads.
				Eventually(func(g Gomega) {
					g.Expect(host.sequence()).To(HaveLen(len(host.data()) + 2))
				}).Should(Succeed())
				seqs := host.sequence()
				expectSequential(seqs[slices.Index(seqs[1:], 0)+1:])
			},
		)
	})

	Describe("Data", func() {
		It("Should publish the samples of a frame as one NDATA with their times",
			func(ctx SpecContext) {
				data := createChannels(ctx, telem.Float64T)
				start(ctx, edgeConfig(dev, edgeTag("temp", data[0], "double")))
				stamp := streamValue(ctx, data[0], telem.NewSeriesV(1.5, 2.5))
				m := host.dataAt(stamp)[0]
				Expect(m.topic).To(Equal("spBv1.0/plant/NDATA/line1"))
				Expect(m.qos).To(BeZero())
				Expect(m.retained).To(BeFalse())
				Expect(m.payload.GetTimestamp()).To(BeNumerically(">=", millis(stamp)))
				Expect(m.payload.Metrics).To(HaveLen(2))
				for i, expected := range []float64{1.5, 2.5} {
					pm := m.payload.Metrics[i]
					Expect(pm.Name).To(BeNil())
					Expect(pm.Alias).To(HaveValue(Equal(uint64(1))))
					Expect(pm.GetDatatype()).To(BeEquivalentTo(sparkplug.Double))
					Expect(pm.GetValue()).To(Equal(
						&pb.Payload_Metric_DoubleValue{DoubleValue: expected},
					))
					Expect(pm.GetTimestamp()).To(Equal(millis(stamp) + uint64(i)))
				}
				expectSequential(host.sequence())
			},
		)

		It("Should publish the time of a calculation at the stamps that it holds", func(
			ctx SpecContext,
		) {
			data := createChannels(ctx, telem.Float64T)
			creator := calctestutil.Creator{
				DB:          db,
				Channel:     channelSvc,
				Calculation: calcSvc,
			}
			value := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Handle:     UniqueChannelName(),
				Expression: "return " + data[0].Handle + " * 2",
			}))
			valueTime := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Handle:     UniqueChannelName(),
				Expression: "return time.of(" + value.Handle + ")",
			}))
			start(ctx, edgeConfig(dev, edgeTag("temp_f_time", valueTime, "date_time")))
			stamp := streamValue(ctx, data[0], telem.NewSeriesV(1.5, 2.5))
			metrics := host.dataAt(stamp)[0].payload.Metrics
			Expect(metrics).To(HaveLen(2))
			for i, pm := range metrics {
				Expect(pm.GetDatatype()).To(BeEquivalentTo(sparkplug.DateTime))
				Expect(pm.GetLongValue()).To(Equal(millis(stamp) + uint64(i)))
				Expect(pm.GetTimestamp()).To(Equal(millis(stamp) + uint64(i)))
			}
		})

		It("Should stamp a tag whose series is shorter than its times with the first "+
			"of them", func(ctx SpecContext) {
			data := createFree(ctx, telem.Float64T, telem.Float64T)
			start(ctx, edgeConfig(
				dev,
				edgeTag("long", data[0], "double"),
				edgeTag("short", data[1], "double"),
			))
			write := openCalculation(ctx, channel.KeysFromChannels(data))
			var written []telem.TimeStamp
			seen := func() (hostMessage, telem.TimeStamp, bool) {
				for _, stamp := range written {
					if m := host.dataAt(stamp); len(m) > 0 {
						return m[0], stamp, true
					}
				}
				return hostMessage{}, 0, false
			}
			Eventually(func(g Gomega) {
				stamp := nextStamp(3)
				write(
					g,
					telem.NewSeriesV(
						stamp,
						stamp+telem.MillisecondTS,
						stamp+2*telem.MillisecondTS,
					),
					telem.NewSeriesV(1.5, 2.5, 3.5),
					telem.NewSeriesV(4.5, 5.5),
				)
				written = append(written, stamp)
				_, _, ok := seen()
				g.Expect(ok).To(BeTrue())
			}).Should(Succeed())
			m, stamp, _ := seen()
			type sample struct {
				value float64
				time  uint64
			}
			samples := make([]sample, len(m.payload.Metrics))
			for i, pm := range m.payload.Metrics {
				samples[i] = sample{value: pm.GetDoubleValue(), time: pm.GetTimestamp()}
			}
			first := millis(stamp)
			Expect(samples).To(ConsistOf(
				sample{1.5, first},
				sample{2.5, first + 1},
				sample{3.5, first + 2},
				sample{4.5, first},
				sample{5.5, first + 1},
			))
		})

		It("Should stamp each sample of a tag whose series is longer than its times "+
			"with the publish time", func(ctx SpecContext) {
			data := createFree(ctx, telem.Float64T)
			start(ctx, edgeConfig(dev, edgeTag("temp", data[0], "double")))
			write := openCalculation(ctx, channel.KeysFromChannels(data))
			before := millis(telem.Now())
			Eventually(func(g Gomega) {
				write(
					g,
					telem.NewSeriesSecondsTSV(50, 51),
					telem.NewSeriesV(1.5, 2.5, 3.5),
				)
				g.Expect(host.data()).ToNot(BeEmpty())
			}).Should(Succeed())
			m := host.data()[0]
			Expect(m.payload.Metrics).To(HaveLen(3))
			for i, expected := range []float64{1.5, 2.5, 3.5} {
				pm := m.payload.Metrics[i]
				Expect(pm.GetDoubleValue()).To(Equal(expected))
				Expect(pm.GetTimestamp()).To(SatisfyAll(
					BeNumerically(">=", before),
					Equal(m.payload.GetTimestamp()),
				))
			}
		})

		It("Should count the sequence up across NDATA messages", func(ctx SpecContext) {
			data := createChannels(ctx, telem.Float64T)
			start(ctx, edgeConfig(dev, edgeTag("temp", data[0], "double")))
			for _, v := range []float64{1, 2, 3} {
				streamValue(ctx, data[0], telem.NewSeriesV(v))
			}
			seqs := host.sequence()
			Expect(len(seqs)).To(BeNumerically(">=", 4))
			expectSequential(seqs)
		})

		It("Should stamp the samples of a virtual channel with the publish time",
			func(ctx SpecContext) {
				ch := createVirtual(ctx, telem.Float64T)
				start(ctx, edgeConfig(dev, edgeTag("temp", ch, "double")))
				before := millis(telem.Now())
				streamValue(ctx, ch, telem.NewSeriesV(4.5))
				after := millis(telem.Now())
				m := host.data()[0]
				Expect(m.payload.Metrics).To(HaveLen(1))
				Expect(m.payload.Metrics[0].GetValue()).To(Equal(
					&pb.Payload_Metric_DoubleValue{DoubleValue: 4.5},
				))
				Expect(m.payload.Metrics[0].GetTimestamp()).To(And(
					BeNumerically(">=", before), BeNumerically("<=", after),
				))
				Expect(m.payload.Metrics[0].GetTimestamp()).
					To(Equal(m.payload.GetTimestamp()))
			},
		)

		It("Should leave out a sample that does not fit its tag and keep the rest",
			func(ctx SpecContext) {
				ch := createVirtual(ctx, telem.Float64T)
				_, t := start(ctx, edgeConfig(dev, edgeTag("count", ch, "int32")))
				streamValue(ctx, ch, telem.NewSeriesV(2.0, 1.5))
				m := host.data()[0]
				Expect(m.payload.Metrics).To(HaveLen(1))
				Expect(m.payload.Metrics[0].GetValue()).To(Equal(
					&pb.Payload_Metric_IntValue{IntValue: 2},
				))
				Eventually(func(g Gomega) {
					stat := taskStatus(ctx, t)
					g.Expect(stat.Variant).To(Equal(status.VariantWarning))
					g.Expect(stat.Message).To(Equal("Failed to write data"))
					g.Expect(stat.Description).To(Equal(
						"tag count: 1.5 as Int32: value does not fit the data type",
					))
				}).Should(Succeed())
				// The birth carries the last value that fit.
				host.sendRebirth()
				Eventually(host.births).Should(HaveLen(2))
				Expect(host.births()[1].metric("count").GetValue()).To(Equal(
					&pb.Payload_Metric_IntValue{IntValue: 2},
				))
			},
		)

		It("Should publish each sample as the type of its tag after a type change",
			func(ctx SpecContext) {
				ch := createVirtual(ctx, telem.Int32T)
				_, t := start(ctx, edgeConfig(dev, edgeTag("count", ch, "int32")))
				values := func() []any {
					var out []any
					for _, m := range host.data() {
						for _, metric := range m.payload.Metrics {
							out = append(out, metric.GetValue())
						}
					}
					return out
				}
				five := &pb.Payload_Metric_IntValue{IntValue: 5}
				seven := &pb.Payload_Metric_IntValue{IntValue: 7}
				old := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
					Keys:           channel.Keys{ch.Key()},
					Start:          nextStamp(1),
					ControlSubject: testSubject,
				}))
				changeDataType(ctx, ch, telem.Float64T)
				Eventually(func(g Gomega) {
					g.Expect(old.Write(
						frame.NewUnary(ch.Key(), telem.NewSeriesV[int32](5)),
					)).To(BeTrue())
					g.Expect(values()).To(ContainElement(five))
				}).Should(Succeed())
				Expect(old.Close()).To(Succeed())
				stream(ctx, ch, telem.NewSeriesV(7.0, 2.5),
					func(g Gomega, _ []telem.TimeStamp) {
						g.Expect(values()).To(ContainElement(seven))
						stat := taskStatus(ctx, t)
						g.Expect(stat.Variant).To(Equal(status.VariantWarning))
						g.Expect(stat.Message).To(Equal("Failed to write data"))
						g.Expect(stat.Description).To(Equal(
							"tag count: 2.5 as Int32: value does not fit the data type",
						))
					},
				)
				Expect(values()).To(HaveEach(Or(Equal(five), Equal(seven))))
			},
		)

		It(
			"Should publish no NDATA when no sample fits its tag",
			func(ctx SpecContext) {
				ch := createVirtual(ctx, telem.Float64T)
				_, t := start(ctx, edgeConfig(dev, edgeTag("count", ch, "int32")))
				stream(
					ctx,
					ch,
					telem.NewSeriesV(1.5),
					func(g Gomega, _ []telem.TimeStamp) {
						stat := taskStatus(ctx, t)
						g.Expect(stat.Variant).To(Equal(status.VariantWarning))
						g.Expect(stat.Description).To(Equal(
							"tag count: 1.5 as Int32: value does not fit the data type",
						))
					},
				)
				Expect(host.data()).To(BeEmpty())
			},
		)

		DescribeTable("Should encode a sample as the Sparkplug B data type of its tag",
			func(
				ctx SpecContext,
				series telem.Series,
				tagType string,
				dataType sparkplug.DataType,
				value types.GomegaMatcher,
			) {
				ch := createVirtual(ctx, series.DataType)
				start(ctx, edgeConfig(dev, edgeTag("tag", ch, tagType)))
				Expect(host.births()[0].metric("tag").GetDatatype()).
					To(BeEquivalentTo(dataType))
				streamValue(ctx, ch, series)
				m := host.data()[0].metricByAlias(1)
				Expect(m.GetDatatype()).To(BeEquivalentTo(dataType))
				Expect(m.GetValue()).To(value)
			},
			Entry("float64 as double",
				telem.NewSeriesV(2.5), "double", sparkplug.Double,
				Equal(&pb.Payload_Metric_DoubleValue{DoubleValue: 2.5}),
			),
			// A negative value goes out as the two's complement of its 32 bits.
			Entry("int32 as int32",
				telem.NewSeriesV[int32](-5), "int32", sparkplug.Int32,
				Equal(&pb.Payload_Metric_IntValue{IntValue: 4294967291}),
			),
			Entry("uint8 as boolean",
				telem.NewSeriesV[uint8](1), "boolean", sparkplug.Boolean,
				Equal(&pb.Payload_Metric_BooleanValue{BooleanValue: true}),
			),
			Entry("string as string",
				telem.NewSeriesV("auto"), "string", sparkplug.String,
				Equal(&pb.Payload_Metric_StringValue{StringValue: "auto"}),
			),
			Entry("timestamp as date_time in milliseconds",
				telem.NewSeriesV(1700000000123*telem.MillisecondTS),
				"date_time", sparkplug.DateTime,
				Equal(&pb.Payload_Metric_LongValue{LongValue: 1700000000123}),
			),
			Entry("a NaN float64 as double",
				telem.NewSeriesV(math.NaN()), "double", sparkplug.Double,
				HaveField("DoubleValue", Satisfy(math.IsNaN)),
			),
			Entry("+Inf float64 as double",
				telem.NewSeriesV(math.Inf(1)), "double", sparkplug.Double,
				Equal(&pb.Payload_Metric_DoubleValue{DoubleValue: math.Inf(1)}),
			),
			Entry("-Inf float64 as double",
				telem.NewSeriesV(math.Inf(-1)), "double", sparkplug.Double,
				Equal(&pb.Payload_Metric_DoubleValue{DoubleValue: math.Inf(-1)}),
			),
			Entry("a NaN float32 as float",
				telem.NewSeriesV(float32(math.NaN())), "float", sparkplug.Float,
				HaveField("FloatValue", Satisfy(func(f float32) bool {
					return math.IsNaN(float64(f))
				})),
			),
			Entry("+Inf float32 as float",
				telem.NewSeriesV(float32(math.Inf(1))), "float", sparkplug.Float,
				Equal(&pb.Payload_Metric_FloatValue{FloatValue: float32(math.Inf(1))}),
			),
			Entry("-Inf float64 as float",
				telem.NewSeriesV(math.Inf(-1)), "float", sparkplug.Float,
				Equal(&pb.Payload_Metric_FloatValue{FloatValue: float32(math.Inf(-1))}),
			),
		)

		It("Should publish every tag of one channel", func(ctx SpecContext) {
			ch := createVirtual(ctx, telem.Float64T)
			start(ctx, edgeConfig(dev,
				edgeTag("celsius", ch, "double"), edgeTag("rounded", ch, "int32"),
			))
			streamValue(ctx, ch, telem.NewSeriesV(3.0))
			m := host.data()[0]
			Expect(m.payload.Metrics).To(HaveLen(2))
			Expect(m.metricByAlias(1).GetValue()).To(Equal(
				&pb.Payload_Metric_DoubleValue{DoubleValue: 3},
			))
			Expect(m.metricByAlias(2).GetValue()).To(Equal(
				&pb.Payload_Metric_IntValue{IntValue: 3},
			))
		})
	})

	Describe("Commands", func() {
		// commandTag returns the config of a setpoint tag that takes commands on cmd.
		commandTag := func(ch, cmd channel.Channel) map[string]any {
			tag := edgeTag("setpoint", ch, "double")
			tag["command"] = map[string]any{"type": "channel", "channel": cmd.Key()}
			return tag
		}

		It("Should write a command by name to the command channel at its arrival time",
			func(ctx SpecContext) {
				cmdData := createChannels(ctx, telem.Float64T)
				start(ctx, edgeConfig(dev, commandTag(
					createVirtual(ctx, telem.Float64T), cmdData[0],
				)))
				before := telem.Now()
				host.sendCommand(commandMetric("setpoint", 0, 2.5))
				Eventually(func() int64 { return stored(ctx, cmdData[0]).Len() }).
					Should(BeEquivalentTo(1))
				after := telem.Now()
				Expect(stored(ctx, cmdData[0])).
					To(MatchSeriesData(telem.NewSeriesV(2.5)))
				Expect(storedTimes(ctx, cmdData[0])).To(HaveExactElements(And(
					BeNumerically(">=", before), BeNumerically("<=", after),
				)))
			},
		)

		It(
			"Should write the values of one command to their command channels at one time",
			func(ctx SpecContext) {
				cmds := createChannels(ctx, telem.Float64T, telem.Float64T)
				pressure := edgeTag(
					"pressure", createVirtual(ctx, telem.Float64T), "double",
				)
				pressure["command"] = map[string]any{
					"type": "channel", "channel": cmds[1].Key(),
				}
				start(ctx, edgeConfig(dev,
					commandTag(createVirtual(ctx, telem.Float64T), cmds[0]), pressure,
				))
				before := telem.Now()
				host.sendCommand(
					commandMetric("setpoint", 0, 2.5),
					commandMetric("pressure", 0, 3.5),
				)
				Eventually(func() int64 { return stored(ctx, cmds[0]).Len() }).
					Should(BeEquivalentTo(1))
				Expect(stored(ctx, cmds[0])).To(MatchSeriesData(telem.NewSeriesV(2.5)))
				Expect(stored(ctx, cmds[1])).To(MatchSeriesData(telem.NewSeriesV(3.5)))
				times := storedTimes(ctx, cmds[0])
				Expect(times).To(HaveExactElements(And(
					BeNumerically(">=", before), BeNumerically("<=", telem.Now()),
				)))
				Expect(storedTimes(ctx, cmds[1])).To(Equal(times))
			},
		)

		It("Should write each command that arrives within one step of the clock",
			func(ctx SpecContext) {
				stamp := telem.Now()
				factory = runFactory(mqtt.FactoryConfig{
					Brokers:     mqttSvc.Brokers,
					Secret:      secretSvc,
					Certificate: certSvc,
					Channel:     channelSvc,
					Framer:      framerSvc,
					DB:          db,
					Status:      statusSvc,
					ICD:         icdSvc,
					Now:         func() telem.TimeStamp { return stamp },
				})
				cmdData := createChannels(ctx, telem.Float64T)
				start(ctx, edgeConfig(dev, commandTag(
					createVirtual(ctx, telem.Float64T), cmdData[0],
				)))
				host.sendCommand(commandMetric("setpoint", 0, 1.0))
				host.sendCommand(commandMetric("setpoint", 0, 2.0))
				Eventually(func() telem.Series { return stored(ctx, cmdData[0]) }).
					Should(MatchSeriesData(telem.NewSeriesV(1.0, 2.0)))
			},
		)

		It("Should write the commands that it holds when the connection drops",
			func(ctx SpecContext) {
				cmdData := createChannels(ctx, telem.Float64T)
				_, t := start(ctx, edgeConfig(dev, commandTag(
					createVirtual(ctx, telem.Float64T), cmdData[0],
				)))
				values := make([]float64, 16)
				for i := range values {
					values[i] = float64(i)
					host.sendCommand(commandMetric("setpoint", 0, values[i]))
				}
				// The client takes messages in order, so the second birth comes after
				// it took every command.
				host.sendRebirth()
				Eventually(host.births).Should(HaveLen(2))
				// No reconnect follows, so a held command is written now or never.
				broker.stop()
				Eventually(func() telem.Series { return stored(ctx, cmdData[0]) }).
					Should(MatchSeriesData(telem.NewSeriesV(values...)))
				// A stop that comes before the task sees the drop publishes an NDEATH
				// on the dropped connection, which can hold the stop for the write
				// timeout of the client.
				expectStatus(ctx, t, status.VariantWarning, "broker is not connected")
			},
		)

		It("Should fail to start when the broker refuses its commands",
			func(ctx SpecContext) {
				broker.refuseTopics("spBv1.0/plant/NCMD/line1")
				t := newTask(ctx, rackKey, mqtt.EdgeTaskType, edgeConfig(
					dev,
					edgeTag("temp", createVirtual(ctx, telem.Float64T), "double"),
				))
				configured := configure(ctx, factory, t)
				startCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
				defer cancel()
				Expect(configured.Exec(
					startCtx,
					task.Command{Type: "start", Key: "start"},
				)).To(Succeed())
				stat := taskStatus(ctx, t)
				Expect(stat.Variant).To(Equal(status.VariantError))
				Expect(stat.Message).To(Equal("Failed to start task"))
				Expect(stat.Description).To(ContainSubstring(
					"the broker refused the subscription to spBv1.0/plant/NCMD/line1",
				))
			},
		)

		It("Should warn when the broker refuses its commands after it reconnects",
			func(ctx SpecContext) {
				_, t := start(ctx, edgeConfig(
					dev,
					edgeTag("temp", createVirtual(ctx, telem.Float64T), "double"),
				))
				broker.refuseTopics("spBv1.0/plant/NCMD/line1")
				broker.dropClients()
				Eventually(func(g Gomega) {
					stat := taskStatus(ctx, t)
					g.Expect(stat.Variant).To(Equal(status.VariantWarning))
					g.Expect(stat.Message).To(Equal("Failed to write data"))
					g.Expect(stat.Description).To(Equal("the broker refused the " +
						"subscription to spBv1.0/plant/NCMD/line1"))
					g.Expect(stat.Details.Running).To(BeTrue())
				}, 10*time.Second).Should(Succeed())
			},
		)

		It("Should write a command by alias to the command channel",
			func(ctx SpecContext) {
				cmdData := createChannels(ctx, telem.Float64T)
				start(ctx, edgeConfig(
					dev,
					edgeTag("temp", createVirtual(ctx, telem.Float64T), "double"),
					commandTag(
						createVirtual(ctx, telem.Float64T),
						cmdData[0],
					),
				))
				host.sendCommand(commandMetric("", 2, 3.5))
				Eventually(func() int64 { return stored(ctx, cmdData[0]).Len() }).
					Should(BeEquivalentTo(1))
				Expect(stored(ctx, cmdData[0])).
					To(MatchSeriesData(telem.NewSeriesV(3.5)))
			},
		)

		It("Should write nothing for a tag that has no command channel",
			func(ctx SpecContext) {
				cmdData := createChannels(ctx, telem.Float64T)
				_, t := start(ctx, edgeConfig(
					dev,
					edgeTag("temp", createVirtual(ctx, telem.Float64T), "double"),
					commandTag(
						createVirtual(ctx, telem.Float64T),
						cmdData[0],
					),
				))
				host.sendCommand(
					commandMetric("temp", 0, 9.0),
					commandMetric("setpoint", 0, 1.5),
				)
				Eventually(func() int64 { return stored(ctx, cmdData[0]).Len() }).
					Should(BeEquivalentTo(1))
				Expect(stored(ctx, cmdData[0])).
					To(MatchSeriesData(telem.NewSeriesV(1.5)))
				Consistently(func() status.Variant {
					return taskStatus(ctx, t).Variant
				}, 200*time.Millisecond).Should(Equal(status.VariantSuccess))
			},
		)

		DescribeTable("Should convert a command value to the type of the channel",
			func(
				ctx SpecContext,
				dt telem.DataType,
				value any,
				expected telem.Series,
			) {
				cmdData := createChannels(ctx, dt)
				start(ctx, edgeConfig(dev, commandTag(
					createVirtual(ctx, telem.Float64T), cmdData[0],
				)))
				host.sendCommand(commandMetric("setpoint", 0, value))
				Eventually(func() int64 { return stored(ctx, cmdData[0]).Len() }).
					Should(BeEquivalentTo(1))
				Expect(stored(ctx, cmdData[0])).To(MatchSeriesData(expected))
			},
			Entry("a double into an int32 channel",
				telem.Int32T, 7.0, telem.NewSeriesV[int32](7),
			),
			Entry("a boolean into a uint8 channel",
				telem.Uint8T, true, telem.NewSeriesV[uint8](1),
			),
			Entry("an int32 into a float64 channel",
				telem.Float64T, int32(-3), telem.NewSeriesV(-3.0),
			),
			Entry("a NaN into a float64 channel",
				telem.Float64T, nan, telem.NewSeriesV(nan),
			),
			Entry("+Inf into a float32 channel",
				telem.Float32T, math.Inf(1), telem.NewSeriesV(float32(math.Inf(1))),
			),
			Entry("-Inf into a float64 channel",
				telem.Float64T, math.Inf(-1), telem.NewSeriesV(math.Inf(-1)),
			),
		)

		It("Should write a command in the unit that its channel had at the start",
			func(ctx SpecContext) {
				ch := channel.Channel{
					Handle:   UniqueChannelName(),
					DataType: telem.Float64T,
					Units:    map[channel.UnitKey]string{channel.UnlabeledUnit: "kPa"},
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Create(ctx, &ch)
				})).To(Succeed())
				start(
					ctx,
					edgeConfig(dev, commandTag(createVirtual(ctx, telem.Float64T), ch)),
					task.ChannelSlot{Channel: new(ch.Key()), UnitKey: new(ch.Unit)},
				)
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					_, err := channelSvc.NewWriter(tx).Apply(ctx, ch.Key(),
						channel.NewSetUnitAction(channel.SetUnitPayload{Unit: "bar"}),
					)
					return err
				})).To(Succeed())
				host.sendCommand(commandMetric("setpoint", 0, 150.0))
				Eventually(func() int64 { return stored(ctx, ch).Len() }).
					Should(BeEquivalentTo(1))
				Expect(stored(ctx, ch)).To(MatchSeriesData(telem.NewSeriesV(1.5)))
			},
		)

		It("Should not write a command value that the channel cannot take",
			func(ctx SpecContext) {
				cmdData := createChannels(ctx, telem.Float64T)
				start(ctx, edgeConfig(dev, commandTag(
					createVirtual(ctx, telem.Float64T), cmdData[0],
				)))
				host.sendCommand(commandMetric("setpoint", 0, "2.5"))
				host.sendCommand(commandMetric("setpoint", 0, 4.0))
				Eventually(func() int64 { return stored(ctx, cmdData[0]).Len() }).
					Should(BeEquivalentTo(1))
				Expect(stored(ctx, cmdData[0])).
					To(MatchSeriesData(telem.NewSeriesV(4.0)))
			},
		)

		It("Should control its command channels as the task", func(ctx SpecContext) {
			cmdData := createChannels(ctx, telem.Float64T)
			_, t := start(ctx, edgeConfig(dev, commandTag(
				createVirtual(ctx, telem.Float64T), cmdData[0],
			)))
			// The writer of a command closes at once, so its control state is brief.
			subjects := make(chan control.Subject, 10)
			DeferCleanup(framerSvc.OnControlUpdate(
				func(_ context.Context, u framer.ControlUpdate) {
					for _, t := range u.Transfers {
						if t.To != nil && t.To.Resource == cmdData[0].Key() {
							subjects <- t.To.Subject
						}
					}
				},
			))
			host.sendCommand(commandMetric("setpoint", 0, 1.5))
			Eventually(subjects).Should(Receive(And(
				HaveField("Name", t.Name),
				HaveField("Source", framer.SubjectReference(t.ResourceID())),
			)))
		})

		It("Should write with the authority of the config", func(ctx SpecContext) {
			cmdData := createChannels(ctx, telem.Float64T)
			keys := channel.Keys{cmdData[0].Key()}
			_, t := start(ctx, edgeConfig(dev, commandTag(
				createVirtual(ctx, telem.Float64T), cmdData[0],
			)))
			lower := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
				Keys:           keys,
				Start:          telem.Now(),
				Authorities:    []control.Authority{199},
				ControlSubject: testSubject,
			}))
			DeferCleanup(func() { Expect(lower.Close()).To(Succeed()) })
			host.sendCommand(commandMetric("setpoint", 0, 1.5))
			Eventually(func() int64 { return stored(ctx, cmdData[0]).Len() }).
				Should(BeEquivalentTo(1))
			equal := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
				Keys:           keys,
				Start:          telem.Now(),
				Authorities:    []control.Authority{200},
				ControlSubject: testSubject,
			}))
			DeferCleanup(func() { Expect(equal.Close()).To(Succeed()) })
			host.sendCommand(commandMetric("setpoint", 0, 2.5))
			expectStatus(ctx, t, status.VariantWarning, "unauthorized")
			Expect(stored(ctx, cmdData[0])).
				To(MatchSeriesData(telem.NewSeriesV(1.5)))
		})

		It("Should warn on a command that a higher authority blocks and clear the "+
			"warning on the next command that is written",
			func(ctx SpecContext) {
				cmdData := createChannels(ctx, telem.Float64T)
				_, t := start(ctx, edgeConfig(dev, commandTag(
					createVirtual(ctx, telem.Float64T), cmdData[0],
				)))
				holder := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
					Keys:           channel.Keys{cmdData[0].Key()},
					Start:          telem.Now(),
					Authorities:    []control.Authority{control.AuthorityAbsolute},
					ControlSubject: testSubject,
				}))
				host.sendCommand(commandMetric("setpoint", 0, 2.5))
				expectStatus(ctx, t, status.VariantWarning, "unauthorized")
				Expect(stored(ctx, cmdData[0]).Len()).To(BeZero())
				Expect(holder.Close()).To(Succeed())
				host.sendCommand(commandMetric("setpoint", 0, 3.5))
				Eventually(func() int64 { return stored(ctx, cmdData[0]).Len() }).
					Should(BeEquivalentTo(1))
				Expect(stored(ctx, cmdData[0])).
					To(MatchSeriesData(telem.NewSeriesV(3.5)))
				expectStatus(ctx, t, status.VariantSuccess, "")
			},
		)

		It("Should name the channel of a command that a higher authority blocks",
			func(ctx SpecContext) {
				cmdData := createChannels(ctx, telem.Float64T)
				_, t := start(ctx, edgeConfig(dev, commandTag(
					createVirtual(ctx, telem.Float64T), cmdData[0],
				)))
				holder := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
					ControlSubject: testSubject,
					Keys:           channel.Keys{cmdData[0].Key()},
					Start:          telem.Now(),
					Authorities:    []control.Authority{control.AuthorityAbsolute},
				}))
				DeferCleanup(func() { Expect(holder.Close()).To(Succeed()) })
				host.sendCommand(commandMetric("setpoint", 0, 2.5))
				Eventually(func(g Gomega) {
					stat := taskStatus(ctx, t)
					g.Expect(stat.Variant).To(Equal(status.VariantWarning))
					g.Expect(stat.Description).To(SatisfyAll(
						ContainSubstring("channel %q: ", cmdData[0].Handle),
						ContainSubstring("unauthorized"),
						Not(ContainSubstring("channel <")),
					))
				}, 10*time.Second).Should(Succeed())
			},
		)
	})

	Describe("Session", func() {
		It("Should connect again at the reconnect interval of the factory",
			func(ctx SpecContext) {
				data := createChannels(ctx, telem.Float64T)
				start(ctx, edgeConfig(dev, edgeTag("temp", data[0], "double")))
				broker.refusing.Store(true)
				broker.dropClients()
				Eventually(broker.refused.Load, 2*time.Second).
					Should(BeNumerically(">=", 3))
			},
		)

		It("Should publish an NDEATH with the bdSeq of the session on a clean stop",
			func(ctx SpecContext) {
				ch := createVirtual(ctx, telem.Float64T)
				configured, _ := start(
					ctx,
					edgeConfig(dev, edgeTag("temp", ch, "double")),
				)
				Expect(configured.Stop(ctx)).To(Succeed())
				Eventually(host.deaths).Should(HaveLen(1))
				death := host.deaths()[0]
				Expect(death.topic).To(Equal("spBv1.0/plant/NDEATH/line1"))
				Expect(death.qos).To(Equal(byte(1)))
				Expect(death.retained).To(BeFalse())
				Expect(death.payload.Seq).To(BeNil())
				Expect(death.payload.Metrics).To(HaveLen(1))
				Expect(death.payload.Metrics[0].GetDatatype()).
					To(BeEquivalentTo(sparkplug.Int64))
				Expect(death.bdSeq()).To(Equal(host.births()[0].bdSeq()))
				Eventually(broker.clientCount).Should(BeZero())
				// A clean stop leaves no last will behind.
				Consistently(host.deaths, 200*time.Millisecond).Should(HaveLen(1))
			},
		)

		It("Should leave an NDEATH as the will and be born again after a drop",
			func(ctx SpecContext) {
				data := createChannels(ctx, telem.Float64T)
				_, t := start(ctx, edgeConfig(dev, edgeTag("temp", data[0], "double")))
				streamValue(ctx, data[0], telem.NewSeriesV(1.5))
				broker.refusing.Store(true)
				broker.dropClients()
				Eventually(host.deaths).Should(HaveLen(1))
				death := host.deaths()[0]
				Expect(death.qos).To(Equal(byte(1)))
				Expect(death.retained).To(BeFalse())
				Expect(death.bdSeq()).To(Equal(uint64(0)))
				expectStatus(ctx, t, status.VariantWarning, "broker is not connected")
				broker.refusing.Store(false)
				Eventually(host.births, 10*time.Second).Should(HaveLen(2))
				birth := host.births()[1]
				Expect(birth.bdSeq()).To(Equal(uint64(1)))
				Expect(birth.payload.Seq).To(HaveValue(Equal(uint64(0))))
				// The new session is born with the last values.
				Expect(birth.metric("temp").GetValue()).To(Equal(
					&pb.Payload_Metric_DoubleValue{DoubleValue: 1.5},
				))
				expectStatus(ctx, t, status.VariantSuccess, "")
				stamp := streamValue(ctx, data[0], telem.NewSeriesV(2.5))
				Expect(
					host.dataAt(stamp)[0].payload.Seq,
				).To(HaveValue(Equal(uint64(1))))
				Expect(broker.clientCount()).To(Equal(1))
			},
		)

		It("Should start while the broker is down and be born once it is up",
			func(ctx SpecContext) {
				ch := createVirtual(ctx, telem.Float64T)
				broker.refusing.Store(true)
				t := newTask(ctx, rackKey, mqtt.EdgeTaskType, edgeConfig(
					dev, edgeTag("temp", ch, "double"),
				))
				configured := configure(ctx, factory, t)
				Expect(configured.Exec(ctx, task.Command{Type: "start", Key: "start"})).
					To(Succeed())
				Expect(taskStatus(ctx, t).Details.Running).To(BeTrue())
				broker.refusing.Store(false)
				Eventually(host.births, 10*time.Second).Should(HaveLen(1))
				Expect(host.births()[0].bdSeq()).To(Equal(uint64(0)))
				expectStatus(ctx, t, status.VariantSuccess, "")
			},
		)

		It("Should warn while the broker is down at start", func(ctx SpecContext) {
			ch := createVirtual(ctx, telem.Float64T)
			broker.refusing.Store(true)
			t := newTask(ctx, rackKey, mqtt.EdgeTaskType, edgeConfig(
				dev, edgeTag("temp", ch, "double"),
			))
			configured := configure(ctx, factory, t)
			Expect(configured.Exec(ctx, task.Command{Type: "start", Key: "start"})).
				To(Succeed())
			expectStatus(ctx, t, status.VariantWarning, "broker is not connected")
			broker.refusing.Store(false)
			Eventually(host.births, 10*time.Second).Should(HaveLen(1))
			expectStatus(ctx, t, status.VariantSuccess, "")
		})

		It("Should move to the broker of an edit with a death on the old one",
			func(ctx SpecContext) {
				ch := createVirtual(ctx, telem.Float64T)
				start(ctx, edgeConfig(dev, edgeTag("temp", ch, "double")))
				moved := startBroker()
				movedHost := startHost(moved)
				movePort(ctx, dev, moved.port)
				Eventually(host.deaths).Should(HaveLen(1))
				Expect(host.deaths()[0].bdSeq()).To(Equal(uint64(0)))
				Eventually(movedHost.births, 10*time.Second).Should(HaveLen(1))
				Expect(movedHost.births()[0].bdSeq()).To(Equal(uint64(1)))
				Eventually(broker.clientCount).Should(BeZero())
			},
		)

		It("Should start when an edit of the broker lands while its session starts",
			func(ctx SpecContext) {
				stall := &subscribeStall{}
				factory = stall.factory()
				moved := startBroker()
				movedHost := startHost(moved)
				t := newTask(ctx, rackKey, mqtt.EdgeTaskType, edgeConfig(
					dev,
					edgeTag("temp", createVirtual(ctx, telem.Float64T), "double"),
				))
				configured := configure(ctx, factory, t)
				started := make(chan error, 1)
				go func() {
					defer GinkgoRecover()
					started <- configured.Exec(
						ctx, task.Command{Type: "start", Key: "start"},
					)
				}()
				Eventually(stall.stalled.Load).Should(BeTrue())
				movePort(ctx, dev, moved.port)
				Eventually(started, 10*time.Second).Should(Receive(Succeed()))
				stat := taskStatus(ctx, t)
				Expect(stat.Variant).ToNot(Equal(status.VariantError), stat.Description)
				Expect(stat.Details.Running).To(BeTrue())
				Eventually(movedHost.births, 10*time.Second).Should(HaveLen(1))
			},
		)

		It("Should reconnect with a death when its password secret changes",
			func(ctx SpecContext) {
				broker = startBrokerWith(brokerOptions{
					username: "operator", password: "valve-7",
				})
				host = startHost(broker)
				key := createPassword(ctx, "valve-7")
				dev = createBroker(
					ctx, rackKey, broker.port, withPassword(key),
				)
				start(ctx, edgeConfig(
					dev, edgeTag("temp", createVirtual(ctx, telem.Float64T), "double"),
				))
				replacePassword(ctx, key, "wrong")
				Eventually(host.deaths).Should(HaveLen(1))
				Eventually(broker.clientCount).Should(BeZero())
				Consistently(host.births, 300*time.Millisecond).Should(HaveLen(1))
			},
		)

		It("Should reconnect with a death when its CA is replaced",
			func(ctx SpecContext) {
				tlsCfg, caFile := createCerts()
				_, otherCA := createCerts()
				broker = startBrokerWith(brokerOptions{tls: tlsCfg})
				host = startHost(broker)
				ca := createCA(ctx, caFile)
				dev = createBroker(
					ctx,
					rackKey,
					broker.port,
					withTLS(tls.CertificateAuthorityServerTrust{Certificate: ca}),
				)
				start(ctx, edgeConfig(
					dev, edgeTag("temp", createVirtual(ctx, telem.Float64T), "double"),
				))
				replaceCA(ctx, ca, otherCA)
				Eventually(host.deaths).Should(HaveLen(1))
				Eventually(broker.clientCount).Should(BeZero())
			},
		)

		It("Should keep its session through a change to another secret",
			func(ctx SpecContext) {
				start(ctx, edgeConfig(
					dev, edgeTag("temp", createVirtual(ctx, telem.Float64T), "double"),
				))
				replacePassword(ctx, createPassword(ctx, "a"), "b")
				Consistently(host.deaths, 300*time.Millisecond).Should(BeEmpty())
				Expect(broker.clientCount()).To(Equal(1))
			},
		)

		It("Should start with the settings of an edit after its configure",
			func(ctx SpecContext) {
				moved := startBroker()
				movedHost := startHost(moved)
				t := newTask(ctx, rackKey, mqtt.EdgeTaskType, edgeConfig(
					dev, edgeTag("temp", createVirtual(ctx, telem.Float64T), "double"),
				))
				configured := configure(ctx, factory, t)
				movePort(ctx, dev, moved.port)
				Expect(configured.Exec(ctx, task.Command{Type: "start", Key: "start"})).
					To(Succeed())
				Eventually(movedHost.births).Should(HaveLen(1))
				Expect(host.births()).To(BeEmpty())
			},
		)

		DescribeTable("Should keep its session through an edit",
			func(ctx SpecContext, edit func(context.Context)) {
				ch := createVirtual(ctx, telem.Float64T)
				start(ctx, edgeConfig(dev, edgeTag("temp", ch, "double")))
				edit(ctx)
				Consistently(host.deaths, 300*time.Millisecond).Should(BeEmpty())
				Expect(host.births()).To(HaveLen(1))
			},
			Entry("that leaves its settings the same", func(ctx context.Context) {
				movePort(ctx, dev, broker.port)
			}),
			Entry("of its name", func(ctx context.Context) {
				editBroker(ctx, dev, "name", "Renamed Broker")
			}),
		)

		It("Should start and stop many times without a leak", func(ctx SpecContext) {
			ch := createVirtual(ctx, telem.Float64T)
			t := newTask(ctx, rackKey, mqtt.EdgeTaskType, edgeConfig(
				dev, edgeTag("temp", ch, "double"),
			))
			configured := configure(ctx, factory, t)
			for i := 1; i <= 3; i++ {
				Expect(configured.Exec(ctx, task.Command{Type: "start", Key: "start"})).
					To(Succeed())
				Eventually(host.births).Should(HaveLen(i))
				Expect(configured.Exec(ctx, task.Command{Type: "stop", Key: "stop"})).
					To(Succeed())
				Eventually(host.deaths).Should(HaveLen(i))
				Eventually(broker.clientCount).Should(BeZero())
			}
			births, deaths := host.births(), host.deaths()
			for i := range 3 {
				Expect(deaths[i].bdSeq()).To(Equal(births[i].bdSeq()))
				Expect(births[i].payload.Seq).To(HaveValue(Equal(uint64(0))))
			}
			Expect(taskStatus(ctx, t).Details.Running).To(BeFalse())
		})
	})

	Describe("Configuration errors", func() {
		// valid returns the config of a task with one double tag on a new channel.
		valid := func(ctx context.Context) msgpack.EncodedJSON {
			GinkgoHelper()
			return edgeConfig(
				dev, edgeTag("temp", createVirtual(ctx, telem.Float64T), "double"),
			)
		}

		expectRejected := func(
			ctx context.Context,
			cfg msgpack.EncodedJSON,
			message string,
		) {
			GinkgoHelper()
			t := newTask(ctx, rackKey, mqtt.EdgeTaskType, cfg)
			Expect(factory.ConfigureTask(ctx, t, "configure")).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(message)),
			))
			stat := taskStatus(ctx, t)
			Expect(stat.Variant).To(Equal(status.VariantError))
			Expect(stat.Message).To(Equal("Failed to configure task"))
			Expect(stat.Description).To(containSubstringFold(message))
			Expect(stat.Description).ToNot(ContainSubstring(".: "))
			Expect(stat.Details.Cmd).To(Equal("configure"))
			Expect(broker.clientCount()).To(BeZero())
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
			Entry("no broker", func(ctx context.Context) (msgpack.EncodedJSON, string) {
				cfg := valid(ctx)
				delete(cfg, "device")
				return cfg, "device: a broker is required"
			}),
			Entry("a broker that does not exist",
				func(ctx context.Context) (msgpack.EncodedJSON, string) {
					missing := uuid.New()
					cfg := valid(ctx)
					cfg["device"] = missing
					return cfg, "device: broker " + missing.String() + " does not exist"
				},
			),
			Entry("a broker on another rack",
				func(ctx context.Context) (msgpack.EncodedJSON, string) {
					cfg := valid(ctx)
					other := createBroker(ctx, createRack(ctx), broker.port)
					cfg["device"] = other.Key
					return cfg, "device: broker " + other.Name + " is on another rack"
				},
			),
			Entry("no group", func(ctx context.Context) (msgpack.EncodedJSON, string) {
				cfg := valid(ctx)
				cfg["group"] = ""
				return cfg, "the group ID is empty"
			}),
			Entry(
				"no edge node",
				func(ctx context.Context) (msgpack.EncodedJSON, string) {
					cfg := valid(ctx)
					cfg["edge_node"] = ""
					return cfg, "the edge node ID is empty"
				},
			),
			Entry("a group with a topic separator",
				func(ctx context.Context) (msgpack.EncodedJSON, string) {
					cfg := valid(ctx)
					cfg["group"] = "plant/a"
					return cfg, "group ID plant/a must not hold /, +, or #"
				},
			),
			Entry("an edge node with a wildcard",
				func(ctx context.Context) (msgpack.EncodedJSON, string) {
					cfg := valid(ctx)
					cfg["edge_node"] = "line+1"
					return cfg, "edge node ID line+1 must not hold /, +, or #"
				},
			),
			Entry("no tags", func(context.Context) (msgpack.EncodedJSON, string) {
				return edgeConfig(dev), "the task has no enabled tags"
			}),
			Entry("only disabled tags",
				func(ctx context.Context) (msgpack.EncodedJSON, string) {
					tag := edgeTag("temp", createVirtual(ctx, telem.Float64T), "double")
					tag["disabled"] = true
					return edgeConfig(dev, tag), "the task has no enabled tags"
				},
			),
			Entry("a tag with no name",
				func(ctx context.Context) (msgpack.EncodedJSON, string) {
					ch := createVirtual(ctx, telem.Float64T)
					return edgeConfig(
						dev,
						edgeTag("", ch, "double"),
					), "the tag name is empty"
				},
			),
			Entry("a channel that does not exist",
				func(context.Context) (msgpack.EncodedJSON, string) {
					tag := edgeTag("temp", channel.Channel{}, "double")
					tag["channel"] = 999999
					return edgeConfig(
						dev,
						tag,
					), "tag temp: channel 999999 does not exist"
				},
			),
			Entry("a Sparkplug B data type it does not know",
				func(ctx context.Context) (msgpack.EncodedJSON, string) {
					ch := createVirtual(ctx, telem.Float64T)
					return edgeConfig(dev, edgeTag("temp", ch, "float128")),
						"tag temp: unknown Sparkplug B data type float128"
				},
			),
			Entry("a string channel as double",
				func(ctx context.Context) (msgpack.EncodedJSON, string) {
					ch := createVirtual(ctx, telem.StringT)
					return edgeConfig(dev, edgeTag("temp", ch, "double")),
						"tag temp: channel " + ch.Handle +
							" of type string cannot be sent as Double"
				},
			),
			Entry("a float64 channel as string",
				func(ctx context.Context) (msgpack.EncodedJSON, string) {
					ch := createVirtual(ctx, telem.Float64T)
					return edgeConfig(dev, edgeTag("temp", ch, "string")),
						"tag temp: channel " + ch.Handle +
							" of type float64 cannot be sent as String"
				},
			),
			Entry("a timestamp channel as int64",
				func(ctx context.Context) (msgpack.EncodedJSON, string) {
					ch := createVirtual(ctx, telem.TimestampT)
					return edgeConfig(dev, edgeTag("temp", ch, "int64")),
						"tag temp: channel " + ch.Handle +
							" of type timestamp cannot be sent as Int64"
				},
			),
			Entry("a tag name that appears two times",
				func(ctx context.Context) (msgpack.EncodedJSON, string) {
					ch := createVirtual(ctx, telem.Float64T)
					again := edgeTag("temp", ch, "double")
					again["key"] = "again"
					return edgeConfig(dev, edgeTag("temp", ch, "double"), again),
						"tag temp appears more than once"
				},
			),
			Entry("a tag named bdSeq",
				func(ctx context.Context) (msgpack.EncodedJSON, string) {
					ch := createVirtual(ctx, telem.Float64T)
					return edgeConfig(dev, edgeTag("bdSeq", ch, "double")),
						"tag bdSeq: Sparkplug B reserves the name"
				},
			),
			Entry("a tag named Node Control/Rebirth",
				func(ctx context.Context) (msgpack.EncodedJSON, string) {
					ch := createVirtual(ctx, telem.Float64T)
					tag := edgeTag("Node Control/Rebirth", ch, "double")
					return edgeConfig(dev, tag),
						"tag Node Control/Rebirth: Sparkplug B reserves the name"
				},
			),
			Entry("two tags that write to the same command channel",
				func(ctx context.Context) (msgpack.EncodedJSON, string) {
					ch := createVirtual(ctx, telem.Float64T)
					cmd := createVirtual(ctx, telem.Float64T)
					temp := edgeTag("temp", ch, "double")
					temp["command"] = map[string]any{
						"type":    "channel",
						"channel": cmd.Key(),
					}
					flow := edgeTag("flow", ch, "double")
					flow["command"] = map[string]any{
						"type":    "channel",
						"channel": cmd.Key(),
					}
					return edgeConfig(dev, temp, flow), fmt.Sprintf(
						"tag temp and tag flow write to the same command "+
							"channel %d",
						cmd.Key(),
					)
				},
			),
			Entry("a command channel that does not exist",
				func(ctx context.Context) (msgpack.EncodedJSON, string) {
					tag := edgeTag("temp", createVirtual(ctx, telem.Float64T), "double")
					tag["command"] = map[string]any{
						"type":    "channel",
						"channel": 999999,
					}
					return edgeConfig(dev, tag),
						"tag temp: command channel 999999 does not exist"
				},
			),
			Entry("a command channel that is named but not created",
				func(ctx context.Context) (msgpack.EncodedJSON, string) {
					tag := edgeTag("temp", createVirtual(ctx, telem.Float64T), "double")
					tag["command"] = map[string]any{
						"type": "create",
						"name": "temp_cmd",
					}
					return edgeConfig(dev, tag),
						"tag temp: command channel temp_cmd does not exist. " +
							"Create it, then set its key."
				},
			),
			Entry("a command channel of a type that the tag does not fit",
				func(ctx context.Context) (msgpack.EncodedJSON, string) {
					cmd := createVirtual(ctx, telem.StringT)
					tag := edgeTag("temp", createVirtual(ctx, telem.Float64T), "double")
					tag["command"] = map[string]any{
						"type":    "channel",
						"channel": cmd.Key(),
					}
					return edgeConfig(dev, tag),
						"tag temp: command channel " + cmd.Handle +
							" of type string cannot take values of Double"
				},
			),
			Entry("a json channel as string",
				func(ctx context.Context) (msgpack.EncodedJSON, string) {
					ch := createVirtual(ctx, telem.JSONT)
					return edgeConfig(dev, edgeTag("temp", ch, "string")),
						"tag temp: channel " + ch.Handle +
							" of type json cannot be sent as String"
				},
			),
		)
	})
})
