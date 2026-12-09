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
	"encoding/json/v2"
	"fmt"
	"strconv"
	"strings"
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/driver"
	"github.com/synnaxlabs/synnax/pkg/service/kafka"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	xjson "github.com/synnaxlabs/x/json"
	"github.com/synnaxlabs/x/payload"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/twmb/franz-go/pkg/kerr"
	"github.com/twmb/franz-go/pkg/kfake"
	"github.com/twmb/franz-go/pkg/kgo"
	"github.com/twmb/franz-go/pkg/kmsg"
)

// browsedTopic is one topic of the data that answers a browse.
type browsedTopic struct {
	Name       string          `json:"name"`
	Partitions int             `json:"partitions"`
	Records    int64           `json:"records"`
	Compacted  bool            `json:"compacted"`
	Rate       float64         `json:"rate"`
	Newest     telem.TimeStamp `json:"newest"`
	Format     payload.Format  `json:"format"`
	Readable   bool            `json:"readable"`
	Error      string          `json:"error"`
}

// sampledTopic is one topic of the data that answers a sample.
type sampledTopic struct {
	Topic   string `json:"topic"`
	Records []struct {
		Partition int32               `json:"partition"`
		Offset    int64               `json:"offset"`
		Time      telem.TimeStamp     `json:"time"`
		Key       string              `json:"key"`
		Headers   []map[string]string `json:"headers"`
		Format    payload.Format      `json:"format"`
		Payload   string              `json:"payload"`
		Truncated bool                `json:"truncated"`
	} `json:"records"`
	Shapes  []xjson.Shape `json:"shapes"`
	Error   string        `json:"error"`
	Missing bool          `json:"missing"`
}

var _ = Describe("Discover", func() {
	var (
		dt driver.Task
		t  task.Task
	)

	BeforeEach(func(ctx SpecContext) {
		t = newTask(ctx, kafka.ScanTaskType, map[string]any{"disabled": true})
		dt = MustSucceed(newFactory().ConfigureTask(ctx, t, driver.NoCommand))
		DeferCleanup(func() { Expect(dt.Stop()).To(Succeed()) })
		StartRun(dt.Run)
	})

	// useShortTimeouts runs the scan task again on a factory from
	// newShortTimeoutFactory.
	useShortTimeouts := func(ctx SpecContext) {
		GinkgoHelper()
		Expect(dt.Stop()).To(Succeed())
		dt = MustSucceed(
			newShortTimeoutFactory().ConfigureTask(ctx, t, driver.NoCommand),
		)
		StartRun(dt.Run)
	}

	// command runs a command of typ with args, decodes the data that answers it into
	// res, and returns the status that answers it. The scan task is not running, so it
	// has no status until the answer.
	command := func(ctx context.Context, typ string, args, res any) task.Status {
		GinkgoHelper()
		key := uuid.New().String()
		Expect(dt.Exec(ctx, task.Command{
			Task: t.Key, Type: typ, Key: key, Args: toJSON(args),
		})).To(Succeed())
		var stat task.Status
		Eventually(func(g Gomega) {
			stat = retrieveTaskStatus(ctx, g, t)
			g.Expect(stat.Details.Cmd).To(Equal(key))
		}).WithTimeout(15 * time.Second).Should(Succeed())
		if stat.Variant == status.VariantSuccess {
			Expect(stat.Details.Data.Unmarshal(res)).To(Succeed())
		}
		return stat
	}

	// expectAnswered checks that stat answers a command that succeeded. It checks the
	// description first, so a failed command shows why it failed.
	expectAnswered := func(stat task.Status) {
		GinkgoHelper()
		Expect(stat.Description).To(BeEmpty())
		Expect(stat.Message).To(Equal("Command executed successfully"))
		Expect(stat.Variant).To(Equal(status.VariantSuccess))
	}

	// deadSeedFirst returns the brokers of the suite cluster after a seed broker that
	// does not answer. No network routes 192.0.2.1, a documentation address.
	deadSeedFirst := func() []string {
		return append([]string{"192.0.2.1:9092"}, cluster.ListenAddrs()...)
	}

	// expectUnreachable checks that stat answers a command to a cluster whose only seed
	// broker, at addr, does not answer.
	expectUnreachable := func(stat task.Status, addr string) {
		GinkgoHelper()
		Expect(stat.Variant).To(Equal(status.VariantError))
		Expect(stat.Message).To(Equal("Failed to reach broker"))
		Expect(stat.Description).To(And(
			HavePrefix("Could not reach "+addr+": "),
			HaveSuffix(" Check the address and port of each broker, and that the "+
				"network of the Core can reach them."),
		))
	}

	// createUncertified creates a cluster device whose CA certificate is not PEM, so
	// its settings cannot open a client.
	createUncertified := func(ctx context.Context) device.Device {
		GinkgoHelper()
		return createDevice(ctx, kafka.Properties{
			Brokers:       cluster.ListenAddrs(),
			Secure:        true,
			CaCertificate: "not a certificate",
		})
	}

	// expectInvalidSettings checks that stat answers a command to a device that
	// createUncertified created.
	expectInvalidSettings := func(stat task.Status) {
		GinkgoHelper()
		Expect(stat.Variant).To(Equal(status.VariantError))
		Expect(stat.Message).To(Equal("Invalid cluster settings"))
		Expect(stat.Description).To(Equal("The CA certificate holds no " +
			"PEM-encoded certificate. Edit the cluster settings."))
	}

	// newMuteCluster starts a cluster that takes connections but answers no metadata
	// request, as a broker behind the wrong listener does.
	newMuteCluster := func() *kfake.Cluster {
		GinkgoHelper()
		c := MustSucceed(kfake.NewCluster(kfake.NumBrokers(1)))
		DeferCleanup(c.Close)
		c.ControlKey(
			int16(kmsg.Metadata),
			func(kmsg.Request) (kmsg.Response, error, bool) {
				c.KeepControl()
				return nil, nil, true
			},
		)
		return c
	}

	// expectMute checks that stat answers a command to a cluster that answers no
	// metadata request.
	expectMute := func(stat task.Status) {
		GinkgoHelper()
		Expect(stat.Variant).To(Equal(status.VariantError))
		Expect(stat.Message).To(Equal("Broker did not answer"))
		Expect(stat.Description).To(Equal("The broker did not answer within 1s. " +
			"Check that the TLS and SASL settings match the listener of the broker."))
	}

	DescribeTable("Should say that authentication failed with a wrong password",
		func(ctx SpecContext, typ string, variant kafka.SASLVariant) {
			c := MustSucceed(kfake.NewCluster(
				kfake.NumBrokers(1),
				kfake.EnableSASL(),
				kfake.Superuser("PLAIN", "plain-user", "plain-pass"),
				kfake.Superuser("SCRAM-SHA-256", "scram256-user", "scram256-pass"),
			))
			DeferCleanup(c.Close)
			dev := createDevice(ctx, kafka.Properties{
				Brokers: c.ListenAddrs(),
				Sasl:    kafka.SASL{Variant: variant},
			})
			stat := command(ctx, typ, map[string]any{
				"device": dev.Key,
				"topics": []string{"plant"},
			}, nil)
			Expect(stat.Variant).To(Equal(status.VariantError))
			Expect(stat.Message).To(Equal("Authentication failed"))
			Expect(stat.Description).To(HaveSuffix(
				". Check the username, the password, and the SASL mechanism.",
			))
		},
		Entry("browse with plain", "browse",
			kafka.PlainSASL{Username: "plain-user", Password: "wrong"},
		),
		// The broker closes the connection on a failed SCRAM exchange.
		Entry("browse with SCRAM-SHA-256", "browse",
			kafka.ScramSha256SASL{Username: "scram256-user", Password: "wrong"},
		),
		Entry("sample with plain", "sample",
			kafka.PlainSASL{Username: "plain-user", Password: "wrong"},
		),
	)

	Describe("Browse", func() {
		// browse returns the topics of the cluster of props.
		browse := func(ctx context.Context, props kafka.Properties) []browsedTopic {
			GinkgoHelper()
			var res struct {
				Topics []browsedTopic `json:"topics"`
			}
			dev := createDevice(ctx, props)
			stat := command(ctx, "browse", map[string]any{"device": dev.Key}, &res)
			expectAnswered(stat)
			return res.Topics
		}

		// named returns the topic of topics named name.
		named := func(topics []browsedTopic, name string) browsedTopic {
			GinkgoHelper()
			for _, t := range topics {
				if t.Name == name {
					return t
				}
			}
			Fail("no topic named " + name)
			return browsedTopic{}
		}

		It("Should browse a cluster with a seed broker that does not answer",
			func(ctx SpecContext) {
				topic := uniqueTopic()
				Expect(cluster.CreateTopic(topic, 1, nil)).To(Succeed())
				produceJSON(ctx, newKafkaClient(), topic, "", map[string]int{"v": 1})
				topics := browse(ctx, kafka.Properties{Brokers: deadSeedFirst()})
				browsed := named(topics, topic)
				Expect(browsed.Error).To(BeEmpty())
				Expect(browsed.Newest).ToNot(BeZero())
			},
		)

		It("Should describe each topic", func(ctx SpecContext) {
			jsonTopic, srTopic, emptyTopic := uniqueTopic(), uniqueTopic(), uniqueTopic()
			Expect(cluster.CreateTopic(jsonTopic, 2, nil)).To(Succeed())
			Expect(cluster.CreateTopic(srTopic, 1, nil)).To(Succeed())
			Expect(cluster.CreateTopic(
				emptyTopic, 1, map[string]string{"cleanup.policy": "compact"},
			)).To(Succeed())
			cl := newKafkaClient()
			before := telem.Now()
			for i := range 3 {
				produceJSON(ctx, cl, jsonTopic, strconv.Itoa(i), map[string]int{"v": i})
			}
			Expect(cl.ProduceSync(ctx, &kgo.Record{
				Topic: srTopic,
				Value: []byte{0, 0, 0, 0, 7, 2, 4},
			}).FirstErr()).To(Succeed())
			topics := browse(ctx, clusterProperties())

			j := named(topics, jsonTopic)
			Expect(j.Partitions).To(Equal(2))
			Expect(j.Records).To(Equal(int64(3)))
			Expect(j.Rate).To(BeNumerically("~", 3.0/60, 1e-9))
			Expect(j.Format).To(Equal(payload.FormatJSON))
			Expect(j.Readable).To(BeTrue())
			Expect(
				j.Newest,
			).To(BeNumerically(">=", before-telem.TimeStamp(telem.Millisecond)))
			Expect(named(topics, srTopic).Format).
				To(Equal(payload.Format("schema_registry")))
			empty := named(topics, emptyTopic)
			Expect(empty.Records).To(BeZero())
			Expect(empty.Format).To(BeEmpty())
			Expect(empty.Compacted).To(BeTrue())
		})

		It("Should describe the newest record of a topic written in transactions",
			func(ctx SpecContext) {
				topic := uniqueTopic()
				Expect(cluster.CreateTopic(topic, 1, nil)).To(Succeed())
				produceInTransaction(ctx, topic, 1)
				t := named(browse(ctx, clusterProperties()), topic)
				Expect(t.Format).To(Equal(payload.FormatJSON))
				Expect(t.Newest).ToNot(BeZero())
			},
		)

		It("Should report a topic whose newest record does not arrive in time",
			func(ctx SpecContext) {
				useShortTimeouts(ctx)
				topic := uniqueTopic()
				slow := newSlowCluster(ctx, topic)
				t := named(
					browse(ctx, kafka.Properties{Brokers: slow.ListenAddrs()}),
					topic,
				)
				Expect(t.Records).To(Equal(int64(1)))
				Expect(t.Format).To(BeEmpty())
				Expect(t.Error).
					To(Equal("The cluster did not send every record within 1.5s."))
			},
		)

		It("Should report a topic whose offsets the cluster cannot list",
			func(ctx SpecContext) {
				topic := uniqueTopic()
				c := newLeaderlessCluster(ctx, topic)
				t := named(
					browse(ctx, kafka.Properties{Brokers: c.ListenAddrs()}),
					topic,
				)
				Expect(t.Records).To(BeZero())
				Expect(t.Format).To(BeEmpty())
				Expect(t.Error).To(Equal(kerr.LeaderNotAvailable.Error()))
			},
		)

		It("Should read the newest record of more than 1,000 partitions",
			func(ctx SpecContext) {
				wide := MustSucceed(kfake.NewCluster(
					kfake.NumBrokers(1),
					kfake.SeedTopics(1000, "a"),
					kfake.SeedTopics(1, "b"),
				))
				DeferCleanup(wide.Close)
				cl := newKafkaClient(
					kgo.SeedBrokers(wide.ListenAddrs()...),
					kgo.RecordPartitioner(kgo.ManualPartitioner()),
				)
				records := make([]*kgo.Record, 0, 1001)
				for p := range int32(1000) {
					records = append(
						records,
						&kgo.Record{Topic: "a", Partition: p, Value: []byte("1")},
					)
				}
				records = append(records, &kgo.Record{Topic: "b", Value: []byte("1")})
				Expect(cl.ProduceSync(ctx, records...).FirstErr()).To(Succeed())
				topics := browse(ctx, kafka.Properties{Brokers: wide.ListenAddrs()})
				Expect(named(topics, "b").Format).To(Equal(payload.FormatJSON))
				Expect(named(topics, "b").Error).To(BeEmpty())
			},
		)

		It("Should mark a topic that the user cannot read", func(ctx SpecContext) {
			readable, hidden := uniqueTopic(), uniqueTopic()
			aclCluster := MustSucceed(kfake.NewCluster(
				kfake.NumBrokers(1),
				kfake.EnableSASL(),
				kfake.EnableACLs(),
				kfake.SeedTopics(1, readable, hidden),
				kfake.User("PLAIN", "reader", "pass",
					kfake.ACL{
						Resource:  kmsg.ACLResourceTypeTopic,
						Name:      readable,
						Pattern:   kmsg.ACLResourcePatternTypeLiteral,
						Operation: kmsg.ACLOperationRead,
						Allow:     true,
					},
					kfake.ACL{
						Resource:  kmsg.ACLResourceTypeTopic,
						Name:      readable,
						Pattern:   kmsg.ACLResourcePatternTypeLiteral,
						Operation: kmsg.ACLOperationDescribe,
						Allow:     true,
					},
					kfake.ACL{
						Resource:  kmsg.ACLResourceTypeTopic,
						Name:      hidden,
						Pattern:   kmsg.ACLResourcePatternTypeLiteral,
						Operation: kmsg.ACLOperationDescribe,
						Allow:     true,
					},
				),
			))
			DeferCleanup(aclCluster.Close)
			topics := browse(ctx, kafka.Properties{
				Brokers: aclCluster.ListenAddrs(),
				Sasl: kafka.SASL{
					Variant: kafka.PlainSASL{Username: "reader", Password: "pass"},
				},
			})
			Expect(named(topics, readable).Readable).To(BeTrue())
			Expect(named(topics, hidden).Readable).To(BeFalse())
		})

		It("Should report a device that does not exist", func(ctx SpecContext) {
			stat := command(ctx, "browse", map[string]any{"device": "missing"}, nil)
			Expect(stat.Variant).To(Equal(status.VariantError))
			Expect(stat.Description).To(HavePrefix("retrieving device missing: "))
		})

		It("Should name the broker of a cluster that it cannot reach",
			func(ctx SpecContext) {
				addr := closedAddress()
				dev := createDevice(ctx, kafka.Properties{Brokers: []string{addr}})
				stat := command(ctx, "browse", map[string]any{"device": dev.Key}, nil)
				expectUnreachable(stat, addr)
			},
		)

		It("Should report settings that cannot open a client", func(ctx SpecContext) {
			dev := createUncertified(ctx)
			stat := command(ctx, "browse", map[string]any{"device": dev.Key}, nil)
			expectInvalidSettings(stat)
		})

		It("Should say that the broker did not answer", func(ctx SpecContext) {
			useShortTimeouts(ctx)
			dev := createDevice(
				ctx,
				kafka.Properties{Brokers: newMuteCluster().ListenAddrs()},
			)
			expectMute(command(ctx, "browse", map[string]any{"device": dev.Key}, nil))
		})
	})

	Describe("Sample", func() {
		// sampleWith samples the suite's cluster with args and returns the data that
		// answers it.
		sampleWith := func(ctx context.Context, args map[string]any) ([]sampledTopic, bool) {
			GinkgoHelper()
			var res struct {
				Topics    []sampledTopic `json:"topics"`
				Truncated bool           `json:"truncated"`
			}
			args["device"] = createDevice(ctx, clusterProperties()).Key
			expectAnswered(command(ctx, "sample", args, &res))
			return res.Topics, res.Truncated
		}

		// sample samples topics of the suite's cluster and returns the data that
		// answers it.
		sample := func(
			ctx context.Context,
			topics []string,
			count int,
		) ([]sampledTopic, bool) {
			GinkgoHelper()
			return sampleWith(ctx, map[string]any{"topics": topics, "count": count})
		}

		// sampleNewest samples the newest count records of topic.
		sampleNewest := func(
			ctx context.Context,
			topic string,
			count int,
		) (sampledTopic, bool) {
			GinkgoHelper()
			samples, truncated := sampleWith(ctx, map[string]any{
				"topics": []string{topic},
				"count":  count,
				"newest": true,
			})
			return samples[0], truncated
		}

		// offsetsOf returns the offset of each record of t.
		offsetsOf := func(t sampledTopic) []int64 {
			offsets := make([]int64, len(t.Records))
			for i, r := range t.Records {
				offsets[i] = r.Offset
			}
			return offsets
		}

		It("Should sample a cluster with a seed broker that does not answer",
			func(ctx SpecContext) {
				topic := uniqueTopic()
				Expect(cluster.CreateTopic(topic, 1, nil)).To(Succeed())
				produceJSON(ctx, newKafkaClient(), topic, "", map[string]int{"v": 1})
				var res struct {
					Topics []sampledTopic `json:"topics"`
				}
				dev := createDevice(ctx, kafka.Properties{Brokers: deadSeedFirst()})
				expectAnswered(command(ctx, "sample", map[string]any{
					"device": dev.Key,
					"topics": []string{topic},
				}, &res))
				Expect(res.Topics[0].Error).To(BeEmpty())
				Expect(res.Topics[0].Records).To(HaveLen(1))
			},
		)

		It("Should infer one shape for each set of keys", func(ctx SpecContext) {
			topic := uniqueTopic()
			Expect(cluster.CreateTopic(topic, 1, nil)).To(Succeed())
			cl := newKafkaClient()
			base := time.Now().UnixMilli()
			for i := range 2 {
				ts := base + int64(i)
				produceJSON(
					ctx,
					cl,
					topic,
					"tank-1",
					map[string]int64{"ts": ts, "psi": 1},
				)
				produceJSON(
					ctx,
					cl,
					topic,
					"pump-1",
					map[string]int64{"ts": ts, "rpm": 2},
				)
				produceJSON(
					ctx,
					cl,
					topic,
					"tank-2",
					map[string]int64{"ts": ts, "psi": 3},
				)
			}
			Expect(cl.ProduceSync(ctx, &kgo.Record{
				Topic:   topic,
				Key:     []byte("tank-1"),
				Value:   fmt.Appendf(nil, `{"ts":%d,"psi":4}`, base+2),
				Headers: []kgo.RecordHeader{{Key: "source", Value: []byte("rig")}},
			}).FirstErr()).To(Succeed())
			samples, truncated := sample(ctx, []string{topic}, 0)
			Expect(truncated).To(BeFalse())
			Expect(samples).To(HaveLen(1))
			Expect(samples[0].Error).To(BeEmpty())
			Expect(samples[0].Records).To(HaveLen(7))
			last := samples[0].Records[6]
			Expect(last.Offset).To(Equal(int64(6)))
			Expect(last.Key).To(Equal("tank-1"))
			Expect(last.Format).To(Equal(payload.FormatJSON))
			Expect(last.Payload).To(Equal(fmt.Sprintf(`{"ts":%d,"psi":4}`, base+2)))
			Expect(last.Headers).
				To(Equal([]map[string]string{{"key": "source", "value": "rig"}}))
			shapes := samples[0].Shapes
			Expect(shapes).To(HaveLen(2))
			Expect(shapes[0].Sources).To(Equal([]string{"tank-1", "tank-2"}))
			Expect(shapes[0].Index).To(HaveValue(Equal("/ts")))
			Expect(shapes[1].Sources).To(Equal([]string{"pump-1"}))
		})

		It("Should give the format and payload of each sampled record",
			func(ctx SpecContext) {
				topic := uniqueTopic()
				Expect(cluster.CreateTopic(topic, 1, nil)).To(Succeed())
				values := [][]byte{
					[]byte(`{"v":1}`),
					[]byte("open"),
					{0xff, 0x01},
					{0, 0, 0, 0, 7, 2, 4},
				}
				recs := make([]*kgo.Record, len(values))
				for i, v := range values {
					recs[i] = &kgo.Record{Topic: topic, Value: v}
				}
				Expect(newKafkaClient().ProduceSync(ctx, recs...).FirstErr()).
					To(Succeed())
				samples, _ := sample(ctx, []string{topic}, 0)
				Expect(samples[0].Records).To(HaveLen(len(values)))
				formats := make([]payload.Format, len(values))
				payloads := make([]string, len(values))
				for i, r := range samples[0].Records {
					formats[i], payloads[i] = r.Format, r.Payload
				}
				Expect(formats).To(Equal([]payload.Format{
					payload.FormatJSON,
					payload.FormatText,
					payload.FormatBinary,
					"schema_registry",
				}))
				Expect(payloads).
					To(Equal([]string{`{"v":1}`, "open", "ff01", "00000000070204"}))
			},
		)

		It("Should mark a record value that the sample cuts as truncated",
			func(ctx SpecContext) {
				topic := uniqueTopic()
				Expect(cluster.CreateTopic(topic, 1, nil)).To(Succeed())
				long := strings.Repeat("x", 17<<10)
				Expect(newKafkaClient().ProduceSync(
					ctx,
					&kgo.Record{Topic: topic, Value: []byte(long)},
					&kgo.Record{Topic: topic, Value: []byte("open")},
				).FirstErr()).To(Succeed())
				samples, _ := sample(ctx, []string{topic}, 0)
				Expect(samples[0].Records).To(HaveExactElements(
					SatisfyAll(
						HaveField("Payload", long[:16<<10]),
						HaveField("Truncated", BeTrue()),
					),
					SatisfyAll(
						HaveField("Payload", "open"),
						HaveField("Truncated", BeFalse()),
					),
				))
			},
		)

		DescribeTable("Should read windows spread back in time",
			func(ctx SpecContext, count int, expected []int64) {
				topic := uniqueTopic()
				Expect(cluster.CreateTopic(topic, 1, nil)).To(Succeed())
				cl := newKafkaClient()
				for i := range 50 {
					produceJSON(ctx, cl, topic, "", map[string]int{"v": i})
				}
				samples, _ := sample(ctx, []string{topic}, count)
				Expect(offsetsOf(samples[0])).To(Equal(expected))
			},
			Entry("a count of one", 1, []int64{49}),
			Entry("a count that splits evenly", 9,
				[]int64{0, 1, 2, 23, 24, 25, 47, 48, 49}),
			Entry("a count that does not split evenly", 10,
				[]int64{0, 1, 2, 3, 24, 25, 26, 47, 48, 49}),
		)

		Describe("Newest", func() {
			It("Should read only the newest records of a partition, newest first",
				func(ctx SpecContext) {
					topic := uniqueTopic()
					Expect(cluster.CreateTopic(topic, 1, nil)).To(Succeed())
					cl := newKafkaClient()
					for i := range 50 {
						produceJSON(ctx, cl, topic, "", map[string]int{"v": i})
					}
					t, truncated := sampleNewest(ctx, topic, 10)
					Expect(truncated).To(BeTrue())
					Expect(offsetsOf(t)).
						To(Equal([]int64{49, 48, 47, 46, 45, 44, 43, 42, 41, 40}))
				},
			)

			It("Should keep the newest records in an answer that does not fit",
				func(ctx SpecContext) {
					topic := uniqueTopic()
					Expect(cluster.CreateTopic(topic, 1, nil)).To(Succeed())
					cl := newKafkaClient()
					pad := strings.Repeat("x", 15<<10)
					for i := range 80 {
						produceJSON(
							ctx,
							cl,
							topic,
							"",
							map[string]any{"v": i, "pad": pad},
						)
					}
					t, truncated := sampleNewest(ctx, topic, 80)
					Expect(truncated).To(BeTrue())
					offsets := offsetsOf(t)
					Expect(len(offsets)).To(BeNumerically("<", 80))
					for i, offset := range offsets {
						Expect(offset).To(Equal(int64(79 - i)))
					}
				},
			)

			It("Should list the records of every partition newest first",
				func(ctx SpecContext) {
					topic := uniqueTopic()
					Expect(cluster.CreateTopic(topic, 2, nil)).To(Succeed())
					cl := newKafkaClient(kgo.RecordPartitioner(kgo.ManualPartitioner()))
					base := time.Now().Add(-time.Minute)
					for i := range 6 {
						Expect(cl.ProduceSync(ctx, &kgo.Record{
							Topic:     topic,
							Partition: int32(i % 2),
							Timestamp: base.Add(time.Duration(i) * time.Second),
							Value:     fmt.Appendf(nil, `{"v":%d}`, i),
						}).FirstErr()).To(Succeed())
					}
					t, _ := sampleNewest(ctx, topic, 6)
					placed := make([][2]int64, len(t.Records))
					for i, r := range t.Records {
						placed[i] = [2]int64{int64(r.Partition), r.Offset}
					}
					Expect(placed).To(Equal([][2]int64{
						{1, 2}, {0, 2}, {1, 1}, {0, 1}, {1, 0}, {0, 0},
					}))
				},
			)

			It("Should read each partition when the count is below the partitions",
				func(ctx SpecContext) {
					topic := uniqueTopic()
					Expect(cluster.CreateTopic(topic, 3, nil)).To(Succeed())
					cl := newKafkaClient(kgo.RecordPartitioner(kgo.ManualPartitioner()))
					base := time.Now().Add(-time.Minute)
					for i := range 6 {
						Expect(cl.ProduceSync(ctx, &kgo.Record{
							Topic:     topic,
							Partition: int32(i % 3),
							Timestamp: base.Add(time.Duration(i) * time.Second),
							Value:     fmt.Appendf(nil, `{"v":%d}`, i),
						}).FirstErr()).To(Succeed())
					}
					t, truncated := sampleNewest(ctx, topic, 2)
					Expect(truncated).To(BeTrue())
					placed := make([][2]int64, len(t.Records))
					for i, r := range t.Records {
						placed[i] = [2]int64{int64(r.Partition), r.Offset}
					}
					Expect(placed).To(Equal([][2]int64{{2, 1}, {1, 1}}))
					Expect(t.Shapes[0].Count).To(Equal(uint32(2)))
				},
			)

			// produceTo writes count records to each partition of topic.
			produceTo := func(ctx context.Context, topic string, counts ...int) {
				GinkgoHelper()
				partitions := int32(len(counts))
				Expect(cluster.CreateTopic(topic, partitions, nil)).To(Succeed())
				cl := newKafkaClient(kgo.RecordPartitioner(kgo.ManualPartitioner()))
				for p, count := range counts {
					for i := range count {
						Expect(cl.ProduceSync(ctx, &kgo.Record{
							Topic:     topic,
							Partition: int32(p),
							Value:     fmt.Appendf(nil, `{"v":%d}`, i),
						}).FirstErr()).To(Succeed())
					}
				}
			}

			It("Should mark a sample that reads part of a long partition as truncated",
				func(ctx SpecContext) {
					topic := uniqueTopic()
					produceTo(ctx, topic, 2, 10, 10)
					t, truncated := sampleNewest(ctx, topic, 9)
					Expect(truncated).To(BeTrue())
					Expect(t.Records).To(HaveLen(8))
				},
			)

			It("Should not mark a sample that reads each partition to its start",
				func(ctx SpecContext) {
					topic := uniqueTopic()
					produceTo(ctx, topic, 3, 3)
					t, truncated := sampleNewest(ctx, topic, 10)
					Expect(truncated).To(BeFalse())
					Expect(t.Records).To(HaveLen(6))
				},
			)

			It("Should leave out each record older than one that does not fit",
				func(ctx SpecContext) {
					topic := uniqueTopic()
					Expect(cluster.CreateTopic(topic, 1, nil)).To(Succeed())
					cl := newKafkaClient()
					for i := range 10 {
						produceJSON(ctx, cl, topic, "", map[string]int{"v": i})
					}
					key := []byte(strings.Repeat("k", 400<<10))
					for i := range 2 {
						Expect(cl.ProduceSync(ctx, &kgo.Record{
							Topic: topic,
							Key:   key,
							Value: fmt.Appendf(nil, `{"v":%d}`, 10+i),
						}).FirstErr()).To(Succeed())
					}
					t, truncated := sampleNewest(ctx, topic, 12)
					Expect(truncated).To(BeTrue())
					Expect(offsetsOf(t)).To(Equal([]int64{11}))
				},
			)

			It("Should hold the newest records at 16 MiB of keys, values, and headers",
				func(ctx SpecContext) {
					topic := uniqueTopic()
					Expect(cluster.CreateTopic(topic, 1, nil)).To(Succeed())
					cl := newKafkaClient()
					pad := strings.Repeat("x", 300<<10)
					for i := range 20 {
						Expect(cl.ProduceSync(ctx, &kgo.Record{
							Topic: topic,
							Key:   []byte(pad),
							Value: fmt.Appendf(nil, `{"v":%d,"pad":%q}`, i, pad),
							Headers: []kgo.RecordHeader{
								{Key: "pad", Value: []byte(pad)},
							},
						}).FirstErr()).To(Succeed())
					}
					t, truncated := sampleNewest(ctx, topic, 20)
					Expect(truncated).To(BeTrue())
					Expect(t.Shapes).To(HaveLen(1))
					Expect(t.Shapes[0].Count).To(Equal(uint32(18)))
					Expect(offsetsOf(t)).To(Equal([]int64{19}))
				},
			)

			It("Should hold no record older than one over 16 MiB",
				func(ctx SpecContext) {
					topic := uniqueTopic()
					Expect(cluster.CreateTopic(topic, 2, map[string]string{
						"max.message.bytes": strconv.Itoa(32 << 20),
					})).To(Succeed())
					cl := newKafkaClient(
						kgo.RecordPartitioner(kgo.ManualPartitioner()),
						kgo.ProducerBatchMaxBytes(32<<20),
					)
					base := time.Now().Add(-time.Minute)
					huge := strings.Repeat("x", 17<<20)
					for i := range 6 {
						value := fmt.Appendf(nil, `{"v":%d}`, i)
						if i == 4 {
							value = fmt.Appendf(nil, `{"huge":%q}`, huge)
						}
						Expect(cl.ProduceSync(ctx, &kgo.Record{
							Topic:     topic,
							Partition: int32(i % 2),
							Timestamp: base.Add(time.Duration(i) * time.Second),
							Value:     value,
						}).FirstErr()).To(Succeed())
					}
					t, truncated := sampleNewest(ctx, topic, 10)
					Expect(truncated).To(BeTrue())
					Expect(t.Records).To(HaveLen(1))
					Expect(t.Records[0].Partition).To(Equal(int32(1)))
					Expect(t.Records[0].Offset).To(Equal(int64(2)))
				},
			)

			It("Should hold no record older than one it drops at 16 MiB",
				func(ctx SpecContext) {
					topic := uniqueTopic()
					Expect(cluster.CreateTopic(topic, 2, nil)).To(Succeed())
					cl := newKafkaClient(kgo.RecordPartitioner(kgo.ManualPartitioner()))
					base := time.Now().Add(-time.Minute)
					big := strings.Repeat("x", 900<<10)
					for i := range 40 {
						value := fmt.Appendf(nil, `{"v":%d}`, i)
						if i%2 == 0 {
							value = fmt.Appendf(nil, `{"big":%q}`, big)
						}
						Expect(cl.ProduceSync(ctx, &kgo.Record{
							Topic:     topic,
							Partition: int32(i % 2),
							Timestamp: base.Add(time.Duration(i) * time.Second),
							Value:     value,
						}).FirstErr()).To(Succeed())
					}
					t, truncated := sampleNewest(ctx, topic, 40)
					Expect(truncated).To(BeTrue())
					held := map[int32]int{}
					for _, r := range t.Records {
						held[r.Partition]++
					}
					Expect(held).To(Equal(map[int32]int{0: 18, 1: 19}))
					Expect(t.Records[0].Partition).To(Equal(int32(1)))
					Expect(t.Records[0].Offset).To(Equal(int64(19)))
				},
			)

			It(
				"Should drop records past 16 MiB from the topic that holds the most bytes",
				func(ctx SpecContext) {
					large, small := uniqueTopic(), uniqueTopic()
					Expect(cluster.CreateTopic(large, 1, nil)).To(Succeed())
					Expect(cluster.CreateTopic(small, 1, nil)).To(Succeed())
					cl := newKafkaClient()
					big := strings.Repeat("x", 900<<10)
					for range 30 {
						Expect(cl.ProduceSync(ctx, &kgo.Record{
							Topic: large,
							Value: fmt.Appendf(nil, `{"big":%q}`, big),
						}).FirstErr()).To(Succeed())
					}
					for i := range 10 {
						Expect(cl.ProduceSync(ctx, &kgo.Record{
							Topic: small,
							Value: fmt.Appendf(nil, `{"v":%d}`, i),
						}).FirstErr()).To(Succeed())
					}
					samples, truncated := sampleWith(ctx, map[string]any{
						"topics": []string{large, small},
						"count":  40,
						"newest": true,
					})
					Expect(truncated).To(BeTrue())
					newest := make([]int64, 18)
					for i := range newest {
						newest[i] = int64(29 - i)
					}
					Expect(offsetsOf(samples[0])).To(Equal(newest))
					Expect(offsetsOf(samples[1])).To(Equal([]int64{
						9, 8, 7, 6, 5, 4, 3, 2, 1, 0,
					}))
				},
			)
		})

		It("Should not wait for the fetch timeout on a topic written in transactions",
			func(ctx SpecContext) {
				topic := uniqueTopic()
				Expect(cluster.CreateTopic(topic, 1, nil)).To(Succeed())
				produceInTransaction(ctx, topic, 2)
				start := time.Now()
				samples, _ := sample(ctx, []string{topic}, 0)
				Expect(time.Since(start)).To(BeNumerically("<", 3*time.Second))
				Expect(samples[0].Records).To(HaveLen(2))
			},
		)

		It("Should stop holding records at 16 MiB of keys, values, and headers",
			func(ctx SpecContext) {
				topic := uniqueTopic()
				Expect(cluster.CreateTopic(topic, 1, nil)).To(Succeed())
				cl := newKafkaClient()
				pad := strings.Repeat("x", 300<<10)
				for i := range 20 {
					value := MustSucceed(
						json.Marshal(map[string]any{"v": i, "pad": pad}),
					)
					rec := &kgo.Record{
						Topic:   topic,
						Key:     []byte(pad),
						Value:   value,
						Headers: []kgo.RecordHeader{{Key: "pad", Value: []byte(pad)}},
					}
					Expect(cl.ProduceSync(ctx, rec).FirstErr()).To(Succeed())
				}
				samples, truncated := sample(ctx, []string{topic}, 20)
				Expect(truncated).To(BeTrue())
				Expect(samples[0].Shapes).To(HaveLen(1))
				Expect(samples[0].Shapes[0].Count).To(BeEquivalentTo(18))
			},
		)

		It("Should report a topic whose offsets the cluster cannot list",
			func(ctx SpecContext) {
				topic := uniqueTopic()
				c := newLeaderlessCluster(ctx, topic)
				var res struct {
					Topics []sampledTopic `json:"topics"`
				}
				dev := createDevice(ctx, kafka.Properties{Brokers: c.ListenAddrs()})
				stat := command(ctx, "sample", map[string]any{
					"device": dev.Key,
					"topics": []string{topic},
				}, &res)
				expectAnswered(stat)
				Expect(res.Topics[0].Records).To(BeEmpty())
				Expect(res.Topics[0].Error).To(Equal(kerr.LeaderNotAvailable.Error()))
			},
		)

		It("Should report a topic whose records do not arrive in time",
			func(ctx SpecContext) {
				useShortTimeouts(ctx)
				topic := uniqueTopic()
				slow := newSlowCluster(ctx, topic)
				var res struct {
					Topics []sampledTopic `json:"topics"`
				}
				dev := createDevice(ctx, kafka.Properties{Brokers: slow.ListenAddrs()})
				stat := command(ctx, "sample", map[string]any{
					"device": dev.Key,
					"topics": []string{topic},
				}, &res)
				expectAnswered(stat)
				Expect(res.Topics[0].Records).To(BeEmpty())
				Expect(res.Topics[0].Error).
					To(Equal("The cluster did not send every record within 1.5s."))
			},
		)

		It("Should reject a sample with no topics", func(ctx SpecContext) {
			stat := command(ctx, "sample", map[string]any{
				"device": createDevice(ctx, clusterProperties()).Key,
			}, &struct{}{})
			Expect(stat.Variant).To(Equal(status.VariantError))
			Expect(
				stat.Description,
			).To(Equal("topics: must be non-empty: validation error"))
		})

		It("Should name the broker of a cluster that it cannot reach",
			func(ctx SpecContext) {
				addr := closedAddress()
				dev := createDevice(ctx, kafka.Properties{Brokers: []string{addr}})
				stat := command(ctx, "sample", map[string]any{
					"device": dev.Key,
					"topics": []string{"plant"},
				}, nil)
				expectUnreachable(stat, addr)
			},
		)

		It("Should report settings that cannot open a client", func(ctx SpecContext) {
			stat := command(ctx, "sample", map[string]any{
				"device": createUncertified(ctx).Key,
				"topics": []string{"plant"},
			}, nil)
			expectInvalidSettings(stat)
		})

		It("Should say that the broker did not answer", func(ctx SpecContext) {
			useShortTimeouts(ctx)
			dev := createDevice(
				ctx,
				kafka.Properties{Brokers: newMuteCluster().ListenAddrs()},
			)
			expectMute(command(ctx, "sample", map[string]any{
				"device": dev.Key,
				"topics": []string{"plant"},
			}, nil))
		})

		It("Should reject a sample that repeats a topic", func(ctx SpecContext) {
			topic := uniqueTopic()
			Expect(cluster.CreateTopic(topic, 1, nil)).To(Succeed())
			stat := command(ctx, "sample", map[string]any{
				"device": createDevice(ctx, clusterProperties()).Key,
				"topics": []string{topic, topic},
			}, &struct{}{})
			Expect(stat.Variant).To(Equal(status.VariantError))
			Expect(stat.Description).
				To(Equal(fmt.Sprintf("topics: must not repeat %q: validation error", topic)))
		})

		It("Should report a topic that does not exist and read the rest",
			func(ctx SpecContext) {
				topic := uniqueTopic()
				Expect(cluster.CreateTopic(topic, 1, nil)).To(Succeed())
				produceJSON(ctx, newKafkaClient(), topic, "", map[string]int{"v": 1})
				samples, _ := sample(ctx, []string{"missing-" + topic, topic}, 0)
				Expect(samples[0].Error).To(Equal("The topic does not exist."))
				Expect(samples[0].Missing).To(BeTrue())
				Expect(samples[1].Records).To(HaveLen(1))
				Expect(samples[1].Missing).To(BeFalse())
			},
		)

		It("Should infer shapes from records that do not fit in the answer",
			func(ctx SpecContext) {
				topic := uniqueTopic()
				Expect(cluster.CreateTopic(topic, 1, nil)).To(Succeed())
				cl := newKafkaClient()
				pad := strings.Repeat("x", 15<<10)
				for i := range 80 {
					produceJSON(ctx, cl, topic, "", map[string]any{"v": i, "pad": pad})
				}
				samples, truncated := sample(ctx, []string{topic}, 80)
				Expect(truncated).To(BeTrue())
				Expect(len(samples[0].Records)).To(BeNumerically("<", 80))
				Expect(samples[0].Shapes).To(HaveLen(1))
				Expect(samples[0].Shapes[0].Count).To(BeEquivalentTo(80))
			},
		)
	})
})
