// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package service_test

import (
	"math/rand/v2"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/kafka/cluster"
	"github.com/synnaxlabs/synnax/pkg/service/labjack/device"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/scale"
	scaletestutil "github.com/synnaxlabs/synnax/pkg/service/scale/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	svclayer "github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/synnax/pkg/service/udp/socket"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/net"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe(
	"The deploy of a config that does not fit its records",
	Ordered,
	ContinueOnFailure,
	func() {
		var (
			layer *service.Layer
			db    *gorp.DB
			stand rack.Rack
		)
		BeforeAll(func(ctx SpecContext) {
			ShouldNotLeakGoroutines()
			node := testutil.NewNode(ctx)
			db = node.DB
			layer = MustOpenContext(svclayer.Open(ctx, node))
			stand = rack.Rack{Name: "Stand", Integrations: []rack.Integration{
				rack.IntegrationKafka, rack.IntegrationLabjack, rack.IntegrationUDP,
			}}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return layer.Rack.NewWriter(tx).Create(ctx, &stand)
			})).To(Succeed())
		})

		// store stores a task on a device of the stand, with the status of a task that
		// runs.
		store := func(ctx SpecContext, taskType string, cfg msgpack.EncodedJSON) task.Task {
			GinkgoHelper()
			t := task.Task{
				Name:   uuid.New().String(),
				Rack:   new(stand.Key),
				Type:   taskType,
				Config: cfg,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				if err := layer.Task.NewWriter(tx).Create(ctx, &t); err != nil {
					return err
				}
				return layer.Status.NewWriter(tx).Set(ctx, &task.Status{
					Owner:   new(t.ResourceID()),
					Name:    t.Name,
					Variant: status.VariantSuccess,
					Message: "Task running",
					Time:    telem.Now(),
					Details: task.StatusDetails{Running: true},
				})
			})).To(Succeed())
			return t
		}
		deploy := func(ctx SpecContext, key task.Key) error {
			return db.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := layer.TaskProvision.NewWriter(tx).Apply(ctx, key)
				return err
			})
		}
		// state is what a deploy that is refused must leave as it is.
		type state struct {
			config      msgpack.EncodedJSON
			status      status.Status[task.StatusDetails]
			description string
		}
		retrieve := func(ctx SpecContext, key task.Key) (s state) {
			GinkgoHelper()
			var t task.Task
			Expect(layer.Task.NewRetrieve().
				Where(task.MatchKeys(key)).
				Entry(&t).
				Exec(ctx, db)).To(Succeed())
			Expect(layer.Status.NewRetrieve[task.StatusDetails]().
				Where(status.MatchOwners[task.StatusDetails](t.ResourceID())).
				Entry(&s.status).
				Exec(ctx, db)).To(Succeed())
			s.config, s.description = t.Config, s.status.Description
			return s
		}

		DescribeTable(
			"Should refuse it, make no channel, and leave the task as it runs",
			func(
				ctx SpecContext,
				taskType string,
				create func(ctx SpecContext, tx gorp.Tx) (uuid.UUID, error),
				entries func(entry map[string]any) (string, []any),
				path string,
			) {
				field := func(name string, v icd.JSONFieldVariant) icd.JSONField {
					f := icd.JSONField{Variant: v}
					f.SetBase(icd.JSONBaseField{
						Key: uuid.New(), Name: name, Scale: 1, Pointer: "/" + name,
					})
					return f
				}
				temp := field("temp", icd.FloatJSONField{})
				mode := field("mode", icd.FloatJSONField{})
				key := uuid.New()
				ic := icd.ICD{Key: key, Name: key.String(), Messages: []icd.Message{{
					Key:  uuid.New(),
					Name: "Status",
					Payload: icd.Payload{Variant: icd.JSONPayload{
						Fields: []icd.JSONField{temp, mode},
					}},
				}}}
				through := MustSucceed(
					scaletestutil.Create(ctx, db, layer.Scale, ""),
				)
				var dev uuid.UUID
				Expect(db.WithTx(ctx, func(tx gorp.Tx) (err error) {
					if err = layer.ICD.NewWriter(tx).Create(ctx, &ic); err != nil {
						return err
					}
					dev, err = create(ctx, tx)
					return err
				})).To(Succeed())
				name, list := entries(map[string]any{
					"key": "entry",
					"icd": ic.Key,
					"messages": []any{map[string]any{
						"message": ic.Messages[0].Key,
						"bindings": []any{
							map[string]any{"field": temp.Base().Key},
							map[string]any{
								"field": mode.Base().Key, "scale": through,
							},
						},
					}},
				})
				t := store(
					ctx,
					taskType,
					msgpack.EncodedJSON{"device": dev, name: list},
				)
				// The field of the stored task becomes a text, which takes no scale.
				base := mode.Base()
				mode.Variant = icd.StringJSONField{JSONBaseField: base}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return layer.ICD.NewWriter(tx).Apply(ctx, ic.Key, icd.NewSetAction(
						icd.SetPayload{
							Path: []string{
								"messages", ic.Messages[0].Key.String(), "payload",
							},
							Value: icd.Payload{Variant: icd.JSONPayload{
								Fields: []icd.JSONField{temp, mode},
							}},
						},
					))
				})).To(Succeed())
				before := retrieve(ctx, t.Key)
				channels := MustSucceed(layer.Channel.NewRetrieve().Count(ctx, db))
				Expect(deploy(ctx, t.Key)).To(MatchError(And(
					HavePrefix(path),
					ContainSubstring("field mode of kind string cannot take a scale"),
				)))
				Expect(layer.Channel.NewRetrieve().Count(ctx, db)).To(Equal(channels))
				Expect(retrieve(ctx, t.Key)).To(Equal(before))
			},
			Entry("a task that the Core runs", "kafka_read",
				func(ctx SpecContext, tx gorp.Tx) (uuid.UUID, error) {
					c := cluster.Cluster{
						Name:    "Plant 1",
						Rack:    stand.Key,
						Brokers: []net.Address{{Host: "kafka.example.com"}},
					}
					c.SetDefaults()
					err := layer.Kafka.Clusters.NewWriter(tx).Create(ctx, &c)
					return c.Key, err
				},
				func(entry map[string]any) (string, []any) {
					return "topics", []any{map[string]any{
						"key": "topic", "name": "oven", "records": []any{entry},
					}}
				},
				"config.topics.0.records.0.messages.0.bindings.1.channel: ",
			),
			Entry("a bus task, which the Driver runs", "udp_read",
				func(ctx SpecContext, tx gorp.Tx) (uuid.UUID, error) {
					s := socket.Socket{
						Name:  "Sensor",
						Rack:  stand.Key,
						Local: net.BindAddress{Port: new(uint16(4000))},
					}
					err := layer.UDP.Sockets.NewWriter(tx).Create(ctx, &s)
					return s.Key, err
				},
				func(entry map[string]any) (string, []any) {
					return "entries", []any{entry}
				},
				"config.entries.0.messages.0.bindings.1.channel: ",
			),
		)

		Describe("A scale of another unit, with which the task starts", func() {
			var millivolts scale.Key
			BeforeEach(func(ctx SpecContext) {
				millivolts = MustSucceed(
					scaletestutil.Create(ctx, db, layer.Scale, "mV"),
				)
			})

			It("Should deploy a LabJack task", func(ctx SpecContext) {
				dev := device.Device{
					Name:       "T7",
					Identifier: "stand1",
					Rack:       stand.Key,
					Serial:     rand.Uint32(),
					Connection: device.ConnectionUSB,
					Model:      device.ModelT7,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return layer.LabJack.Devices.NewWriter(tx).Create(ctx, &dev)
				})).To(Succeed())
				t := store(ctx, "labjack_read", msgpack.EncodedJSON{
					"device": dev.Key,
					"channels": []any{map[string]any{
						"key": "ai", "type": "analog", "port": "AIN0", "range": 10,
						"scale": millivolts,
					}},
				})
				Expect(deploy(ctx, t.Key)).To(Succeed())
				Expect(retrieve(ctx, t.Key).description).
					To(ContainSubstring("Port AIN0 is in V, but its scale"))
			})

			It("Should deploy a task that reads messages", func(ctx SpecContext) {
				temp := icd.JSONField{Variant: icd.FloatJSONField{
					JSONBaseField: icd.JSONBaseField{
						Key: uuid.New(), Name: "temp", Scale: 1, Units: "V",
						Pointer: "/temp",
					},
				}}
				ic := icd.ICD{Key: uuid.New(), Name: "Oven", Messages: []icd.Message{{
					Key:  uuid.New(),
					Name: "Reading",
					Payload: icd.Payload{Variant: icd.JSONPayload{
						Fields: []icd.JSONField{temp},
					}},
				}}}
				s := socket.Socket{
					Name:  "Oven sensor",
					Rack:  stand.Key,
					Local: net.BindAddress{Port: new(uint16(4001))},
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					if err := layer.ICD.NewWriter(tx).Create(ctx, &ic); err != nil {
						return err
					}
					return layer.UDP.Sockets.NewWriter(tx).Create(ctx, &s)
				})).To(Succeed())
				t := store(ctx, "udp_read", msgpack.EncodedJSON{
					"device": s.Key,
					"entries": []any{map[string]any{
						"key": "entry",
						"icd": ic.Key,
						"messages": []any{map[string]any{
							"message": ic.Messages[0].Key,
							"bindings": []any{map[string]any{
								"field": temp.Base().Key, "scale": millivolts,
							}},
						}},
					}},
				})
				Expect(deploy(ctx, t.Key)).To(Succeed())
				Expect(retrieve(ctx, t.Key).description).
					To(ContainSubstring(
						`Field temp of message "Reading" is in V, but its scale`,
					))
			})
		})
	},
)
