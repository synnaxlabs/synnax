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
	"slices"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/enumeration"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	icdtestutil "github.com/synnaxlabs/synnax/pkg/service/icd/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/kafka"
	kcluster "github.com/synnaxlabs/synnax/pkg/service/kafka/cluster"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/scale"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	secrettestutil "github.com/synnaxlabs/synnax/pkg/service/secret/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	tasktestutil "github.com/synnaxlabs/synnax/pkg/service/task/testutil"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/net"
	"github.com/synnaxlabs/x/patch"
	"github.com/synnaxlabs/x/payload"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// binding returns the config that writes field i of m to ch.
func binding(m icd.Message, i int, ch channel.Channel) map[string]any {
	return map[string]any{"field": fieldKey(m, i), "channel": ch.Key()}
}

// readMessage returns the config that reads m through bindings.
func readMessage(m icd.Message, bindings ...map[string]any) map[string]any {
	list := make([]any, len(bindings))
	for i, b := range bindings {
		list[i] = b
	}
	return map[string]any{"message": m.Key, "bindings": list}
}

// icdRecord returns the config of a record with recordKey that reads messages of ic.
func icdRecord(
	recordKey string,
	ic icd.ICD,
	messages ...map[string]any,
) map[string]any {
	list := make([]any, len(messages))
	for i, m := range messages {
		list[i] = m
	}
	return map[string]any{
		"key":        "r-" + recordKey,
		"record_key": recordKey,
		"icd":        ic.Key,
		"messages":   list,
	}
}

var _ = Describe("Service", func() {
	var (
		db           *gorp.DB
		node         testutil.Node
		channels     *channel.Service
		enumerations *enumeration.Service
		icds         *icd.Service
		svc          *kafka.Service
		tasks        *tasktestutil.Tasks
		statuses     *status.Service
		racks        *rack.Service
	)
	BeforeEach(func(ctx SpecContext) {
		// The suite's Core holds a kafka service and a task service of its own.
		node = testutil.NewNode(ctx)
		db = node.DB
		MustOpen(label.OpenService(ctx, label.ServiceConfig{DB: db}))
		statuses = MustOpen(status.OpenService(ctx, status.ServiceConfig{DB: db}))
		groups := MustOpen(group.OpenService(ctx, group.ServiceConfig{
			DB:        db,
			NameRules: NameRules(),
		}))
		channels = OpenService(ctx, node, statuses, groups)
		enumerations = MustOpen(enumeration.OpenService(
			ctx,
			enumeration.ServiceConfig{DB: db},
		))
		icds = MustOpen(icd.OpenService(ctx, icd.ServiceConfig{
			DB:          db,
			ImEx:        imex.NewService(),
			Enumeration: enumerations,
			Scale:       MustOpen(scale.OpenService(ctx, scale.ServiceConfig{DB: db})),
		}))
		roles := MustOpen(role.OpenService(ctx, role.ServiceConfig{DB: db}))
		racks = MustOpen(rack.OpenService(ctx, rack.ServiceConfig{
			DB:         db,
			HostKey:    node.Identity.HostKey,
			Status:     statuses,
			DriverRole: MustSucceed(racktestutil.CreateDriverRole(ctx, db, roles)),
		}))
		secrets := secrettestutil.OpenService(
			ctx,
			db,
			secret.ServiceConfig{EncryptionKey: secret.NewEncryptionKey()},
		)
		svc = MustOpen(kafka.OpenService(ctx, kafka.ServiceConfig{
			DB:          db,
			Channel:     channels,
			ICD:         icds,
			Enumeration: enumerations,
			Status:      statuses,
			Secret:      secrets,
			Certificate: MustOpen(
				certificate.OpenService(ctx, certificate.ServiceConfig{
					DB:      db,
					Secret:  secrets,
					Status:  statuses,
					Rack:    racks.EmbeddedKey,
					HostKey: 1,
				}),
			),
			Rack: racks,
		}))
		tasks = MustOpen(tasktestutil.OpenTasks(ctx, tasktestutil.TasksConfig{
			DB:     db,
			Status: statuses,
			Rack:   racks,
			Stores: svc.Stores(),
		}))
	})

	// taskStatus returns the status of the task with the given key.
	taskStatus := func(ctx context.Context, key task.Key) task.Status {
		GinkgoHelper()
		var st task.Status
		Expect(statuses.NewRetrieve[task.StatusDetails]().
			Where(status.MatchOwners[task.StatusDetails](task.ResourceID(key))).
			Entry(&st).
			Exec(ctx, db)).To(Succeed())
		return st
	}

	// setList returns the cursors of a save that sets the list at path of a config to
	// the list at path of cfg.
	setList := func(path string, cfg msgpack.EncodedJSON) []patch.Cursor {
		GinkgoHelper()
		return []patch.Cursor{MustSucceed(patch.Begin(patch.Set{
			Path: []string{"config", path}, Value: cfg[path],
		})).Next()}
	}

	// removeMessage removes the message with key from ic.
	removeMessage := func(ctx context.Context, ic icd.ICD, key icd.Key) {
		GinkgoHelper()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return icds.NewWriter(tx).Apply(ctx, ic.Key, icd.NewRemoveAction(
				icd.RemovePayload{Path: []string{"messages"}, Key: key.String()},
			))
		})).To(Succeed())
	}

	Describe("OpenService", func() {
		DescribeTable("Should reject a config missing a required field",
			func(ctx SpecContext, field string) {
				Expect(kafka.OpenService(ctx, kafka.ServiceConfig{})).Error().
					To(MatchError(ContainSubstring(field + ": must be non-nil")))
			},
			Entry("db", "db"),
			Entry("channel", "channel"),
			Entry("ICD", "icd"),
			Entry("enumeration", "enumeration"),
			Entry("status", "status"),
			Entry("secret", "secret"),
			Entry("certificate", "certificate"),
			Entry("rack", "rack"),
		)
	})

	Describe("Stores", func() {
		It("Should expose one store per Kafka task type", func() {
			stores := svc.Stores()
			types := make([]string, len(stores))
			for i, s := range stores {
				types[i] = s.Type()
			}
			Expect(types).To(ConsistOf(
				kafka.ReadTaskType,
				kafka.WriteTaskType,
				kafka.ScanTaskType,
			))
		})
	})

	Describe("Normalize", func() {
		DescribeTable(
			"Should import a config at versions 0 and 1 and reject a later version",
			func(ctx SpecContext, store func(*kafka.Service) config.Store) {
				s := store(svc)
				Expect(s.Version()).To(BeEquivalentTo(1))
				MustSucceed(
					MustSucceed(
						s.Decode(ctx, 0, msgpack.EncodedJSON{}),
					).Normalize(ctx, db),
				)
				MustSucceed(
					MustSucceed(
						s.Decode(ctx, 1, msgpack.EncodedJSON{}),
					).Normalize(ctx, db),
				)
				newer := " version 2 is newer than this Core supports (latest: 1)"
				Expect(s.Decode(ctx, 2, msgpack.EncodedJSON{})).Error().
					To(MatchError(ContainSubstring(s.Type() + newer)))
			},
			Entry("read", func(s *kafka.Service) config.Store { return s.Read }),
			Entry("write", func(s *kafka.Service) config.Store { return s.Write }),
			Entry("scan", func(s *kafka.Service) config.Store { return s.Scan }),
		)
	})

	Describe("Write", func() {
		It("Should name a new channel after the cluster, the topic, and the record key",
			func(ctx SpecContext) {
				c := createCluster(ctx, kafka.Properties{
					Brokers: []string{"127.0.0.1:9092"},
				})
				m := jsonMessage("Status", nil,
					jsonField("temp", "/temp", icd.FloatJSONField{}))
				ic := createICD(ctx, m)
				keyed := func(key string) map[string]any {
					return map[string]any{
						"record_key": key,
						"icd":        ic.Key,
						"messages": []any{map[string]any{
							"message": m.Key,
							"bindings": []any{
								map[string]any{"field": fieldKey(m, 0)},
							},
						}},
					}
				}
				key := MustSucceed(tasks.Create(ctx, svc.Read, msgpack.EncodedJSON{
					"device": c.Key,
					"topics": []any{
						map[string]any{
							"name":    "press.line",
							"records": []any{keyed(""), keyed("left")},
						},
					},
				}))
				prefix := channel.EscapeName(c.Name)
				Expect(svc.Read.Slots(ctx, db, key)).To(HaveExactElements(
					HaveField("Name", prefix+"_press_line_temp"),
					HaveField("Name", prefix+"_press_line_left_temp"),
				))
			})

		It("Should store a read topic and record with their schema defaults", func(
			ctx SpecContext,
		) {
			ic := icd.ICD{Name: "Plant"}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return icdtestutil.Create(ctx, tx, icds, &ic)
			})).To(Succeed())
			key := MustSucceed(tasks.Create(ctx, svc.Read, msgpack.EncodedJSON{
				"topics": []any{map[string]any{
					"key":     "t-1",
					"name":    "telemetry",
					"records": []any{map[string]any{"key": "r-1", "icd": ic.Key}},
				}},
			}))
			data := MustSucceed(svc.Read.Read(ctx, db, key))
			Expect(data["key"]).To(Equal(key.String()))
			Expect(data).ToNot(HaveKey("device"))
			Expect(data["start_offset"]).To(Equal("latest"))
			Expect(data).ToNot(HaveKey("inline"))
			Expect(data["topics"]).To(HaveExactElements(SatisfyAll(
				HaveKeyWithValue("key", "t-1"),
				HaveKeyWithValue("name", "telemetry"),
				HaveKeyWithValue("records", HaveExactElements(SatisfyAll(
					HaveKeyWithValue("record_key", ""),
					HaveKeyWithValue("disabled", false),
					HaveKeyWithValue("icd", ic.Key.String()),
					HaveKeyWithValue("messages", BeEmpty()),
				))),
			)))
		})

		It("Should drop the record shape and channels of a config from before ICDs",
			func(ctx SpecContext) {
				key := MustSucceed(tasks.Create(ctx, svc.Write, msgpack.EncodedJSON{
					"topic":      "plant",
					"record_key": "channel_name",
					"record":     map[string]any{"channel_pointer": "/name"},
					"channels":   []any{map[string]any{"key": "ch-1"}},
				}))
				data := MustSucceed(svc.Write.Read(ctx, db, key))
				Expect(data).To(SatisfyAll(
					Not(HaveKey("topic")),
					Not(HaveKey("record_key")),
					Not(HaveKey("record")),
					Not(HaveKey("channels")),
					Not(HaveKey("inline")),
				))
			},
		)

		It("Should apply scan config schema defaults to absent fields", func(
			ctx SpecContext,
		) {
			key := MustSucceed(tasks.Create(ctx, svc.Scan, msgpack.EncodedJSON{}))
			data := MustSucceed(svc.Scan.Read(ctx, db, key))
			Expect(data["rate"]).To(BeNumerically("==", 0.2))
		})

		It("Should return the read validation error for an invalid start offset",
			func(ctx SpecContext) {
				Expect(svc.Read.Prepare(ctx, db, uuid.New(), "", msgpack.EncodedJSON{
					"start_offset": "bogus",
				})).Error().To(MatchError(ContainSubstring("invalid start_offset: bogus")))
			},
		)
	})

	Describe("Read config", func() {
		// createChannel creates a stored channel of dt.
		createChannel := func(
			ctx context.Context,
			dt telem.DataType,
		) channel.Channel {
			GinkgoHelper()
			ch := channel.Channel{
				Name:     UniqueChannelName(),
				DataType: dt,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channels.NewWriter(tx).Create(ctx, &ch)
			})).To(Succeed())
			return ch
		}

		// format is an ICD with a Status message of a timestamp, a float, a string, and
		// a bytes field at the root, a Stamped message of a timestamp with a default,
		// and channels to bind them to.
		type format struct {
			ic           icd.ICD
			m, stamped   icd.Message
			value, stamp channel.Channel
		}

		createFormat := func(ctx context.Context) format {
			GinkgoHelper()
			m := jsonMessage("Status", nil,
				jsonField("ts", "/ts", icd.TimestampJSONField{
					TimeFormat: payload.TimeFormatUnixSec,
				}),
				jsonField("temp", "/temp", icd.FloatJSONField{}),
				jsonField("state", "/state", icd.StringJSONField{}),
				jsonField("raw", "", icd.BytesJSONField{}),
			)
			stamp := telem.SecondTS
			stamped := jsonMessage("Stamped", nil, jsonField(
				"ts", "/ts", icd.TimestampJSONField{
					TimeFormat: payload.TimeFormatUnixSec,
					Default: &icd.TimestampDefault{
						Variant: icd.ConstantTimestampDefault{Value: stamp},
					},
				},
			))
			ic := icd.ICD{Name: "Plant", Messages: []icd.Message{m, stamped}}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return icdtestutil.Create(ctx, tx, icds, &ic)
			})).To(Succeed())
			return format{
				ic:      ic,
				m:       m,
				stamped: stamped,
				value:   createChannel(ctx, telem.Float64T),
				stamp:   createChannel(ctx, telem.TimestampT),
			}
		}

		readConfigOf := func(records ...map[string]any) msgpack.EncodedJSON {
			list := make([]any, len(records))
			for i, r := range records {
				list[i] = r
			}
			return msgpack.EncodedJSON{"topics": []any{map[string]any{
				"key":     "t-1",
				"name":    "plant",
				"records": list,
			}}}
		}

		prepare := func(ctx context.Context, cfg msgpack.EncodedJSON) error {
			_, err := svc.Read.Prepare(ctx, db, uuid.New(), "Pump", cfg)
			return err
		}

		It("Should accept a binding with no channel and the data type of a new one",
			func(ctx SpecContext) {
				f := createFormat(ctx)
				Expect(prepare(ctx, readConfigOf(icdRecord(
					"", f.ic, readMessage(f.m, map[string]any{
						"field": fieldKey(f.m, 1), "data_type": "float32",
					}),
				)))).To(Succeed())
			},
		)

		It("Should skip the checks of a disabled record", func(ctx SpecContext) {
			f := createFormat(ctx)
			rec := icdRecord("", f.ic, readMessage(f.m, binding(f.m, 2, f.value)))
			rec["disabled"] = true
			Expect(prepare(ctx, readConfigOf(rec))).To(Succeed())
		})

		DescribeTable(
			"Should name a record of a topic with no name, whose message the ICD "+
				"lacks, by its record key alone",
			func(ctx SpecContext, recordKey, expected string) {
				f := createFormat(ctx)
				other := jsonMessage(
					"Other",
					nil,
					jsonField("v", "/v", icd.FloatJSONField{}),
				)
				rec := icdRecord(
					recordKey,
					f.ic,
					readMessage(other, binding(other, 0, f.value)),
				)
				Expect(prepare(ctx, msgpack.EncodedJSON{"topics": []any{
					map[string]any{"key": "t-1", "name": "", "records": []any{rec}},
				}})).Error().To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(HavePrefix(
						"topics.0.records.0.messages.0.message: "+expected,
					)),
				))
			},
			Entry("no record key", "", "the ICD Plant does not have the message"),
			Entry("a record key", "k",
				`record key "k": the ICD Plant does not have the message`),
		)

		DescribeTable(
			"Should reject a record with the path of the problem",
			func(
				ctx SpecContext,
				build func(f format) []map[string]any,
				path string,
				msg string,
			) {
				err := prepare(ctx, readConfigOf(build(createFormat(ctx))...))
				Expect(err).To(MatchError(validate.ErrValidation))
				Expect(err).To(MatchError(HavePrefix(path + ": ")))
				Expect(err).To(MatchError(ContainSubstring(msg)))
			},
			Entry("a message that the ICD lacks", func(f format) []map[string]any {
				other := jsonMessage(
					"Other",
					nil,
					jsonField("v", "/v", icd.FloatJSONField{}),
				)
				read := readMessage(other, binding(other, 0, f.value))
				return []map[string]any{icdRecord("", f.ic, read)}
			}, "topics.0.records.0.messages.0.message",
				`topic "plant": the ICD Plant does not have the message`),
			Entry("a message that the ICD lacks, in a record with a key",
				func(f format) []map[string]any {
					other := jsonMessage(
						"Other",
						nil,
						jsonField("v", "/v", icd.FloatJSONField{}),
					)
					read := readMessage(other, binding(other, 0, f.value))
					return []map[string]any{icdRecord("k", f.ic, read)}
				},
				"topics.0.records.0.messages.0.message",
				`topic "plant": record key "k": the ICD Plant does not have the `+
					"message",
			),
			Entry("a field that the message lacks", func(f format) []map[string]any {
				read := readMessage(f.m, map[string]any{
					"field": uuid.New(), "channel": f.value.Key(),
				})
				return []map[string]any{icdRecord("", f.ic, read)}
			},
				"topics.0.records.0.messages.0.bindings.0.field",
				"does not exist in message Status",
			),
			Entry("a bytes field at the root", func(f format) []map[string]any {
				read := readMessage(f.m, map[string]any{"field": fieldKey(f.m, 3)})
				return []map[string]any{icdRecord("", f.ic, read)}
			}, "topics.0.records.0.messages.0.bindings.0.field",
				"bytes field raw requires a JSON pointer"),
			Entry("a data type that the field kind does not suit",
				func(f format) []map[string]any {
					read := readMessage(f.m, map[string]any{
						"field": fieldKey(f.m, 2), "data_type": "float64",
					})
					return []map[string]any{icdRecord("", f.ic, read)}
				},
				"topics.0.records.0.messages.0.bindings.0.data_type",
				"field state of kind string cannot read into data type float64",
			),
			Entry("a channel that the field kind does not convert to",
				func(f format) []map[string]any {
					read := readMessage(f.m, binding(f.m, 2, f.value))
					return []map[string]any{icdRecord("", f.ic, read)}
				},
				"topics.0.records.0.messages.0.bindings.0.channel",
				"field state of kind string cannot read into channel",
			),
			Entry("a time field that is not a timestamp",
				func(f format) []map[string]any {
					read := readMessage(f.m, binding(f.m, 1, f.value))
					read["time"] = fieldKey(f.m, 1)
					return []map[string]any{icdRecord("", f.ic, read)}
				},
				"topics.0.records.0.messages.0.time",
				"the time field temp must be a timestamp field",
			),
			Entry(
				"a time field with a constant default",
				func(f format) []map[string]any {
					read := readMessage(f.stamped, binding(f.stamped, 0, f.stamp))
					read["time"] = fieldKey(f.stamped, 0)
					return []map[string]any{icdRecord("", f.ic, read)}
				},
				"topics.0.records.0.messages.0.time",
				"the time field ts cannot take a constant default",
			),
			Entry("a time field that names no field", func(f format) []map[string]any {
				read := readMessage(f.m, binding(f.m, 1, f.value))
				read["time"] = uuid.New()
				return []map[string]any{icdRecord("", f.ic, read)}
			}, "topics.0.records.0.messages.0.time", "does not exist in message Status"),
			Entry("a channel that two records write", func(f format) []map[string]any {
				return []map[string]any{
					icdRecord("a", f.ic, readMessage(f.m, binding(f.m, 1, f.value))),
					icdRecord("b", f.ic, readMessage(f.m, binding(f.m, 1, f.value))),
				}
			}, "topics.0.records.1.messages.0.bindings.0.channel",
				`field temp of message Status (topic "plant": record key "a") and `+
					`field temp of message Status (topic "plant": record key "b") `+
					"both use channel "),
		)

		Describe("A save after an ICD edit removes the message of a record", func() {
			var (
				f      format
				key    task.Key
				stored map[string]any
			)
			BeforeEach(func(ctx SpecContext) {
				f = createFormat(ctx)
				stored = icdRecord(
					"plant",
					f.ic,
					readMessage(f.m, binding(f.m, 1, f.value)),
				)
				key = MustSucceed(tasks.Create(ctx, svc.Read, readConfigOf(stored)))
				removeMessage(ctx, f.ic, f.m.Key)
			})

			It("Should accept the record that the edit broke", func(ctx SpecContext) {
				stored["record_key"] = "tank"
				MustSucceed2(svc.Read.Edit(
					ctx, db, key, "", setList("topics", readConfigOf(stored)),
				))
			})

			It("Should refuse a new record with the same break", func(ctx SpecContext) {
				added := icdRecord(
					"tank",
					f.ic,
					readMessage(f.m, binding(f.m, 1, f.value)),
				)
				Expect(svc.Read.Edit(
					ctx, db, key, "", setList("topics", readConfigOf(stored, added)),
				)).Error().To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(
						ContainSubstring(`topics.0.records.1.messages.0.message: `+
							`topic "plant": record key "tank": the ICD Plant does not `+
							`have the message`),
					),
				))
			})
		})

		Describe("Config hash", func() {
			var (
				f   format
				key task.Key
			)
			hash := func(ctx context.Context) string {
				GinkgoHelper()
				var t task.Task
				Expect(tasks.NewRetrieve().
					Where(task.MatchKeys(key)).
					Entry(&t).
					Exec(ctx, db)).To(Succeed())
				return t.ConfigHash
			}
			set := func(ctx context.Context, path []string, value any) {
				GinkgoHelper()
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return icds.NewWriter(tx).Apply(ctx, f.ic.Key, icd.NewSetAction(
						icd.SetPayload{Path: path, Value: value},
					))
				})).To(Succeed())
			}
			// pointerPath is the path of the pointer of field i of m.
			pointerPath := func(m icd.Message, i int) []string {
				return []string{
					"messages", m.Key.String(),
					"payload", "fields", fieldKey(m, i).String(),
					"pointer",
				}
			}
			BeforeEach(func(ctx SpecContext) {
				f = createFormat(ctx)
				key = MustSucceed(tasks.Create(ctx, svc.Read, readConfigOf(icdRecord(
					"", f.ic, readMessage(f.m, binding(f.m, 1, f.value)),
				))))
			})

			It("Should change when the format of a message the task reads changes",
				func(ctx SpecContext) {
					before := hash(ctx)
					set(ctx, pointerPath(f.m, 1), "/temperature")
					Expect(hash(ctx)).ToNot(Equal(before))
				},
			)

			It("Should change when the data type of a channel the task binds changes",
				func(ctx SpecContext) {
					before := hash(ctx)
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						_, err := channels.NewWriter(tx).Apply(
							ctx,
							f.value.Key(),
							channel.NewSetAction(channel.SetPayload{
								Path:  []string{"data_type"},
								Value: telem.Float32T,
							}),
						)
						return err
					})).To(Succeed())
					Expect(hash(ctx)).ToNot(Equal(before))
				},
			)

			It("Should not change when a channel the task binds is renamed",
				func(ctx SpecContext) {
					before := hash(ctx)
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return channels.NewWriter(tx).Rename(
							ctx,
							f.value.Key(),
							UniqueChannelName(),
							false,
						)
					})).To(Succeed())
					Expect(hash(ctx)).To(Equal(before))
				},
			)

			Describe("Enumeration", func() {
				var (
					valve  enumeration.Enumeration
					linked string
				)
				// setEntries sets the entries of valve.
				setEntries := func(ctx context.Context, entries ...enumeration.Entry) {
					GinkgoHelper()
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return enumerations.NewWriter(tx).Apply(
							ctx,
							valve.Key,
							enumeration.NewSetAction(enumeration.SetPayload{
								Path:  []string{"entries"},
								Value: entries,
							}),
						)
					})).To(Succeed())
				}
				BeforeEach(func(ctx SpecContext) {
					created := []enumeration.Enumeration{{
						Name: uuid.New().String(),
						Entries: []enumeration.Entry{
							{Key: "closed", Value: 0, Name: "Closed"},
							{Key: "open", Value: 1, Name: "Open"},
						},
					}}
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return enumerations.NewWriter(tx).CreateMany(ctx, created)
					})).To(Succeed())
					valve = created[0]
					statesPath := pointerPath(f.m, 1)
					statesPath[len(statesPath)-1] = "states"
					set(ctx, statesPath, icd.States{
						Enumeration: valve.Key,
						Words:       []icd.Word{{Text: "OPEN", Entry: "open"}},
					})
					linked = hash(ctx)
				})

				It("Should change when the value of an entry that a read field names "+
					"changes, and not when its name changes", func(ctx SpecContext) {
					setEntries(
						ctx,
						enumeration.Entry{Key: "closed", Value: 0, Name: "Shut"},
						enumeration.Entry{Key: "open", Value: 1, Name: "Opened"},
					)
					Expect(hash(ctx)).To(Equal(linked))
					setEntries(
						ctx,
						enumeration.Entry{Key: "closed", Value: 0, Name: "Shut"},
						enumeration.Entry{Key: "open", Value: 2, Name: "Opened"},
					)
					Expect(hash(ctx)).ToNot(Equal(linked))
				})

				It("Should change when an entry that a read field names is removed",
					func(ctx SpecContext) {
						setEntries(
							ctx,
							enumeration.Entry{Key: "closed", Value: 0, Name: "Closed"},
						)
						Expect(hash(ctx)).ToNot(Equal(linked))
					},
				)
			})

			It("Should drop the binding of a removed field from the records of each "+
				"topic", func(ctx SpecContext) {
				// topic returns a topic whose one record binds temp and state.
				topic := func(name string) map[string]any {
					return map[string]any{
						"key":  "t-" + name,
						"name": name,
						"records": []any{icdRecord(name, f.ic, readMessage(
							f.m,
							binding(f.m, 1, createChannel(ctx, telem.Float64T)),
							binding(f.m, 2, createChannel(ctx, telem.StringT)),
						))},
					}
				}
				both := MustSucceed(tasks.Create(ctx, svc.Read, msgpack.EncodedJSON{
					"topics": []any{topic("a"), topic("b")},
				}))
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return icds.NewWriter(tx).Apply(ctx, f.ic.Key, icd.NewRemoveAction(
						icd.RemovePayload{
							Path: []string{
								"messages", f.m.Key.String(), "payload", "fields",
							},
							Key: fieldKey(f.m, 2).String(),
						},
					))
				})).To(Succeed())
				onlyTemp := HaveKeyWithValue("records", HaveExactElements(
					HaveKeyWithValue("messages", HaveExactElements(HaveKeyWithValue(
						"bindings", HaveExactElements(
							HaveKeyWithValue("field", fieldKey(f.m, 1).String()),
						),
					))),
				))
				Expect(MustSucceed(svc.Read.Read(ctx, db, both))["topics"]).
					To(HaveExactElements(onlyTemp, onlyTemp))
			})

			DescribeTable(
				"Should keep a record that an ICD edit breaks and report it on "+
					"the task status",
				func(ctx SpecContext, edit func() icd.Action, expected string) {
					act := edit()
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return icds.NewWriter(tx).Apply(ctx, f.ic.Key, act)
					})).To(Succeed())
					Expect(
						MustSucceed(svc.Read.Read(ctx, db, key))["topics"],
					).To(HaveLen(1))
					st := taskStatus(ctx, key)
					Expect(st.Variant).To(Equal(status.VariantError))
					Expect(st.Description).To(ContainSubstring(expected))
				},
				Entry("removing the field that it binds", func() icd.Action {
					return icd.NewRemoveAction(icd.RemovePayload{
						Path: []string{
							"messages",
							f.m.Key.String(),
							"payload",
							"fields",
						},
						Key: fieldKey(f.m, 1).String(),
					})
				}, `The task reads no fields of message "Status". Change the config, `+
					"then deploy the task."),
				Entry("removing the message that it reads", func() icd.Action {
					return icd.NewRemoveAction(icd.RemovePayload{
						Path: []string{"messages"}, Key: f.m.Key.String(),
					})
				}, `Topic "plant": the ICD Plant does not have the message. Change `+
					"the config, then deploy the task."),
			)

			It("Should not change when the name of the ICD changes", func(
				ctx SpecContext,
			) {
				before := hash(ctx)
				set(ctx, []string{"name"}, "Line")
				Expect(hash(ctx)).To(Equal(before))
			})

			It("Should not change when a message the task does not read changes",
				func(ctx SpecContext) {
					before := hash(ctx)
					set(ctx, pointerPath(f.stamped, 0), "/time")
					Expect(hash(ctx)).To(Equal(before))
				},
			)
		})

		Describe("Import", func() {
			// v0 is a v0 read config with one record that reads its time field and a
			// field into channels, and holds a disabled field. The field has enums as
			// its enum values.
			v0 := func(
				at, value channel.Channel,
				enums ...payload.EnumEntry,
			) msgpack.EncodedJSON {
				return msgpack.EncodedJSON{
					"topic":        "plant",
					"start_offset": "earliest",
					"records": []any{map[string]any{
						"key":        "record-1",
						"record_key": "pump",
						"index":      "time",
						"fields": []any{
							map[string]any{
								"key":         "time",
								"name":        "Time",
								"channel":     at.Key(),
								"pointer":     "/ts",
								"data_type":   "timestamp",
								"time_format": "unix_sec",
							},
							map[string]any{
								"key":         "level",
								"channel":     value.Key(),
								"pointer":     "/level",
								"data_type":   "float64",
								"enum_values": enums,
							},
							map[string]any{
								"key":       "spare",
								"name":      "Spare",
								"pointer":   "/spare",
								"data_type": "int16",
								"disabled":  true,
							},
						},
					}},
				}
			}

			It("Should move the fields of a v0 config into an ICD named after its task",
				func(ctx SpecContext) {
					at := createChannel(ctx, telem.TimestampT)
					value := createChannel(ctx, telem.Float32T)
					data := MustSucceed(
						MustSucceed(
							svc.Read.Decode(ctx, 0, v0(at, value)),
						).Normalize(ctx, db),
					)
					key := MustSucceed(tasks.Create(ctx, svc.Read, data))
					stored := MustSucceed(svc.Read.Read(ctx, db, key))
					Expect(stored).ToNot(HaveKey("inline"))
					var cfg kafka.ReadConfig
					Expect(stored.Unmarshal(&cfg)).To(Succeed())
					Expect(cfg.StartOffset).To(Equal(kafka.StartOffsetEarliest))
					Expect(cfg.Topics).To(HaveLen(1))
					Expect(cfg.Topics[0].Name).To(Equal("plant"))
					Expect(cfg.Topics[0].Records).To(HaveLen(1))
					rec := cfg.Topics[0].Records[0]
					Expect(rec.Key).To(Equal("record-1"))
					Expect(rec.RecordKey).To(Equal("pump"))
					var ic icd.ICD
					Expect(icds.NewRetrieve().
						Where(icd.MatchKeys(rec.ICD)).
						Entry(&ic).
						Exec(ctx, db)).To(Succeed())
					Expect(ic.Name).To(Equal(MustSucceed(tasks.Name(ctx, key))))
					Expect(ic.Messages).To(HaveLen(1))
					m := ic.Messages[0]
					Expect(m.Name).To(Equal("pump"))
					fields := jsonFields(m)
					names := make([]string, 0, len(fields))
					kinds := make([]payload.Kind, 0, len(fields))
					for _, f := range fields {
						names = append(names, f.Base().Name)
						kinds = append(kinds, f.Type())
					}
					Expect(names).To(Equal([]string{"Time", "level", "Spare"}))
					Expect(kinds).To(Equal([]payload.Kind{
						payload.KindTimestamp, payload.KindFloat, payload.KindInteger,
					}))
					stamp := fieldKey(m, 0)
					Expect(rec.Messages).To(Equal([]icd.ReadMessage{{
						Message: m.Key,
						Time:    &stamp,
						Bindings: []icd.ReadBinding{
							{Field: fieldKey(m, 1), Channel: value.Key()},
						},
						DisabledBindings: []icd.ReadBinding{},
					}}))
				},
			)

			It("Should give a field of a v0 config with enum values states of an "+
				"enumeration it creates", func(ctx SpecContext) {
				at := createChannel(ctx, telem.TimestampT)
				value := createChannel(ctx, telem.Float32T)
				data := MustSucceed(MustSucceed(svc.Read.Decode(ctx, 0, v0(
					at,
					value,
					payload.EnumEntry{Label: "LOW", Value: 1},
					payload.EnumEntry{Label: "HIGH", Value: 2},
				))).Normalize(ctx, db))
				key := MustSucceed(tasks.Create(ctx, svc.Read, data))
				var cfg kafka.ReadConfig
				Expect(MustSucceed(svc.Read.Read(ctx, db, key)).Unmarshal(&cfg)).
					To(Succeed())
				var ic icd.ICD
				Expect(icds.NewRetrieve().
					Where(icd.MatchKeys(cfg.Topics[0].Records[0].ICD)).
					Entry(&ic).
					Exec(ctx, db)).To(Succeed())
				icdtestutil.ExpectStates(
					ctx,
					db,
					enumerations,
					jsonFields(ic.Messages[0])[1],
					ic.Name+": level",
					enumeration.Entry{Value: 1, Name: "LOW"},
					enumeration.Entry{Value: 2, Name: "HIGH"},
				)
			})

			It("Should refuse deleting the channel of a moved field and list the task "+
				"as its write use", func(ctx SpecContext) {
				at := createChannel(ctx, telem.TimestampT)
				value := createChannel(ctx, telem.Float32T)
				data := MustSucceed(
					MustSucceed(
						svc.Read.Decode(ctx, 0, v0(at, value)),
					).Normalize(ctx, db),
				)
				key := MustSucceed(tasks.Create(ctx, svc.Read, data))
				holder := gorp.NewTarget("kafka_read_config", key)
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return channels.NewWriter(tx).Delete(ctx, value.Key(), false)
				})).To(MatchError(gorp.RestrictError{
					Target:    gorp.NewTarget("channel", value.Key()),
					Holder:    holder,
					Reference: "topics.records.messages.bindings.channel",
				}))
				Expect(channels.Uses(ctx, db, []channel.Key{value.Key()})).
					To(HaveExactElements(HaveExactElements(channel.Use{
						Holder:    holder,
						Direction: channel.DirectionWrite,
					})))
			})

			It("Should leave a v0 config with no record without an ICD",
				func(ctx SpecContext) {
					data := MustSucceed(MustSucceed(svc.Read.Decode(
						ctx, 0, msgpack.EncodedJSON{"topic": "plant"},
					)).Normalize(ctx, db))
					MustSucceed(tasks.Create(ctx, svc.Read, data))
					var found []icd.ICD
					Expect(icds.NewRetrieve().Entries(&found).Exec(ctx, db)).
						To(Succeed())
					Expect(found).To(BeEmpty())
				},
			)
		})
	})

	Describe("Write config", func() {
		var (
			setpoint icd.Message
			ic       icd.ICD
			value    channel.Channel
		)
		BeforeEach(func(ctx SpecContext) {
			setpoint = jsonMessage("Setpoint", nil,
				jsonField("value", "/value", icd.FloatJSONField{}),
				jsonField("mode", "/mode", icd.StringJSONField{Default: new("auto")}),
			)
			ic = icd.ICD{Name: "Plant", Messages: []icd.Message{setpoint}}
			value = channel.Channel{
				Name:     UniqueChannelName(),
				DataType: telem.Float64T,
				Virtual:  true,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				if err := icdtestutil.Create(ctx, tx, icds, &ic); err != nil {
					return err
				}
				return channels.NewWriter(tx).Create(ctx, &value)
			})).To(Succeed())
		})

		// config returns cfg as a stored config, with each zero field absent.
		config := func(cfg kafka.WriteConfig) msgpack.EncodedJSON {
			GinkgoHelper()
			return toJSON(cfg, json.OmitZeroStructFields(true))
		}

		prepare := func(ctx context.Context, cfg kafka.WriteConfig) error {
			_, err := svc.Write.Prepare(ctx, db, uuid.New(), "Pump", config(cfg))
			return err
		}

		It("Should save a target of a message with no fields and report it on the "+
			"task status", func(ctx SpecContext) {
			ping := jsonMessage("Ping", nil)
			pings := icd.ICD{Name: "Pings", Messages: []icd.Message{ping}}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return icdtestutil.Create(ctx, tx, icds, &pings)
			})).To(Succeed())
			key := MustSucceed(tasks.Create(ctx, svc.Write, config(kafka.WriteConfig{
				Targets: []kafka.WriteTarget{writeTarget("plant", pings, ping)},
			})))
			Expect(MustSucceed(svc.Write.Read(ctx, db, key))["targets"]).To(HaveLen(1))
			st := taskStatus(ctx, key)
			Expect(st.Variant).To(Equal(status.VariantError))
			Expect(st.Message).To(Equal("Task cannot start"))
			Expect(st.Description).To(Equal(
				`Message "Ping" has no fields. Change the config, then deploy the task.`,
			))
		})

		It("Should accept a target whose message builds from its ICD and channels",
			func(ctx SpecContext) {
				Expect(prepare(ctx, kafka.WriteConfig{Targets: []kafka.WriteTarget{
					writeTarget("plant", ic, setpoint, command(setpoint, 0, value)),
				}})).To(Succeed())
			},
		)

		It("Should save an enabled target with no topic", func(ctx SpecContext) {
			Expect(prepare(ctx, kafka.WriteConfig{Targets: []kafka.WriteTarget{
				writeTarget("", ic, setpoint, command(setpoint, 0, value)),
			}})).To(Succeed())
		})

		It("Should name the target and binding of a channel that does not exist",
			func(ctx SpecContext) {
				pair := jsonMessage("Pair", nil,
					jsonField("a", "/a", icd.FloatJSONField{}),
					jsonField("b", "/b", icd.FloatJSONField{}),
				)
				pairs := icd.ICD{Name: "Pairs", Messages: []icd.Message{pair}}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return icdtestutil.Create(ctx, tx, icds, &pairs)
				})).To(Succeed())
				missing := icd.WriteBinding{Variant: icd.ChannelWriteBinding{
					Field:   fieldKey(pair, 1),
					Channel: 999999999,
				}}
				Expect(tasks.Create(ctx, svc.Write, config(kafka.WriteConfig{
					Targets: []kafka.WriteTarget{
						writeTarget("plant", ic, setpoint, command(setpoint, 0, value)),
						writeTarget(
							"pairs",
							pairs,
							pair,
							command(pair, 0, value),
							missing,
						),
					},
				}))).Error().To(And(
					MatchError(validate.ErrValidation),
					MatchError(
						"config.targets.1.message.bindings.1.channel: channel 999999999 "+
							"does not exist: validation error",
					),
				))
			},
		)

		It("Should skip the checks of a disabled target", func(ctx SpecContext) {
			wt := writeTarget("", ic, setpoint, command(setpoint, 1, value))
			wt.Disabled = true
			Expect(prepare(ctx, kafka.WriteConfig{Targets: []kafka.WriteTarget{wt}})).
				To(Succeed())
		})

		DescribeTable("Should reject a config with the path of the problem",
			func(ctx SpecContext, build func() kafka.WriteConfig, expected string) {
				err := prepare(ctx, build())
				Expect(err).To(MatchError(validate.ErrValidation))
				Expect(err).To(MatchError(ContainSubstring(expected)))
			},
			Entry("a message that does not build", func() kafka.WriteConfig {
				return kafka.WriteConfig{Targets: []kafka.WriteTarget{writeTarget(
					"plant", ic, setpoint,
					command(setpoint, 0, value), command(setpoint, 1, value),
				)}}
			}, "targets.0.message.bindings.1: message Setpoint: field mode: cannot "+
				"write float64 channels to string fields"),
			Entry("a message that the ICD lacks, in a target with no topic",
				func() kafka.WriteConfig {
					other := jsonMessage(
						"Other",
						nil,
						jsonField("v", "/v", icd.FloatJSONField{}),
					)
					return kafka.WriteConfig{Targets: []kafka.WriteTarget{writeTarget(
						"", ic, other, command(other, 0, value),
					)}}
				},
				"targets.0.message.message: the ICD Plant does not have the message",
			),
		)

		Describe("Import", func() {
			// v0 is a v0 write config with one channel, whose enum values are enums.
			v0 := func(enums ...payload.EnumEntry) msgpack.EncodedJSON {
				return msgpack.EncodedJSON{
					"topic":      "plant",
					"record_key": "channel_name",
					"record": map[string]any{
						"value_pointer":   "/value",
						"channel_pointer": "/channel",
						"time_format":     "unix_ms",
						"fields":          []any{},
					},
					"channels": []any{map[string]any{
						"key":         "c1",
						"channel":     value.Key(),
						"json_type":   "number",
						"enum_values": enums,
					}},
				}
			}

			It(
				"Should move the channels of a v0 config into an ICD named after its task",
				func(ctx SpecContext) {
					data := MustSucceed(
						MustSucceed(svc.Write.Decode(ctx, 0, v0())).Normalize(ctx, db),
					)
					key := MustSucceed(tasks.Create(ctx, svc.Write, data))
					stored := MustSucceed(svc.Write.Read(ctx, db, key))
					Expect(stored).ToNot(HaveKey("inline"))
					Expect(stored).ToNot(HaveKey("channels"))
					var cfg kafka.WriteConfig
					Expect(stored.Unmarshal(&cfg)).To(Succeed())
					Expect(cfg.Targets).To(HaveLen(1))
					t := cfg.Targets[0]
					Expect(t.Key).To(Equal("c1"))
					Expect(t.Topic).To(Equal("plant"))
					Expect(t.RecordKey).To(Equal(value.Name))
					var created icd.ICD
					Expect(icds.NewRetrieve().
						Where(icd.MatchKeys(t.ICD)).
						Entry(&created).
						Exec(ctx, db)).To(Succeed())
					Expect(created.Name).To(Equal(MustSucceed(tasks.Name(ctx, key))))
					Expect(created.Messages).To(HaveLen(1))
					m := created.Messages[0]
					Expect(m.Name).To(Equal(value.Name))
					fields := jsonFields(m)
					Expect(fields).To(HaveLen(2))
					Expect(fields[0].Type()).To(Equal(payload.KindFloat))
					Expect(fields[1].Variant).To(Equal(icd.StringJSONField{
						JSONBaseField: fields[1].Base(),
					}))
					Expect(t.Message).To(Equal(icd.WriteMessage{
						Message: m.Key,
						Bindings: []icd.WriteBinding{
							{Variant: icd.ChannelWriteBinding{
								Field:   fieldKey(m, 0),
								Channel: value.Key(),
							}},
							{Variant: icd.ValueWriteBinding{
								Field: fieldKey(m, 1),
								Value: icd.WriteValue{
									Variant: icd.StringWriteValue{Value: value.Name},
								},
							}},
						},
						DisabledBindings: []icd.WriteBinding{},
					}))
				},
			)

			It("Should give a channel of a v0 config with enum values states of an "+
				"enumeration it creates", func(ctx SpecContext) {
				data := MustSucceed(MustSucceed(svc.Write.Decode(ctx, 0, v0(
					payload.EnumEntry{Label: "OPEN", Value: 1},
					payload.EnumEntry{Label: "SHUT", Value: 0},
				))).Normalize(ctx, db))
				key := MustSucceed(tasks.Create(ctx, svc.Write, data))
				var cfg kafka.WriteConfig
				Expect(MustSucceed(svc.Write.Read(ctx, db, key)).Unmarshal(&cfg)).
					To(Succeed())
				var created icd.ICD
				Expect(icds.NewRetrieve().
					Where(icd.MatchKeys(cfg.Targets[0].ICD)).
					Entry(&created).
					Exec(ctx, db)).To(Succeed())
				icdtestutil.ExpectStates(
					ctx,
					db,
					enumerations,
					jsonFields(created.Messages[0])[0],
					created.Name+": value",
					enumeration.Entry{Value: 1, Name: "OPEN"},
					enumeration.Entry{Value: 0, Name: "SHUT"},
				)
			})
		})

		Describe("A save after an ICD edit removes the message of a target", func() {
			var (
				key    task.Key
				stored kafka.WriteTarget
			)
			BeforeEach(func(ctx SpecContext) {
				stored = writeTarget("plant", ic, setpoint, command(setpoint, 0, value))
				key = MustSucceed(tasks.Create(ctx, svc.Write, config(kafka.WriteConfig{
					Targets: []kafka.WriteTarget{stored},
				})))
				removeMessage(ctx, ic, setpoint.Key)
			})

			It("Should accept the target that the edit broke", func(ctx SpecContext) {
				stored.Topic = "tank"
				MustSucceed2(svc.Write.Edit(ctx, db, key, "", setList(
					"targets",
					config(kafka.WriteConfig{Targets: []kafka.WriteTarget{stored}}),
				)))
			})

			It("Should refuse a new target with the same break", func(ctx SpecContext) {
				added := writeTarget("tank", ic, setpoint, command(setpoint, 0, value))
				Expect(svc.Write.Edit(ctx, db, key, "", setList(
					"targets",
					config(
						kafka.WriteConfig{Targets: []kafka.WriteTarget{stored, added}},
					),
				))).Error().To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring("targets.1.message.message: target "+
						"tank: the ICD Plant does not have the message")),
				))
			})
		})

		Describe("Config hash", func() {
			var key task.Key
			hash := func(ctx context.Context) string {
				GinkgoHelper()
				var t task.Task
				Expect(tasks.NewRetrieve().
					Where(task.MatchKeys(key)).
					Entry(&t).
					Exec(ctx, db)).To(Succeed())
				return t.ConfigHash
			}
			BeforeEach(func(ctx SpecContext) {
				key = MustSucceed(tasks.Create(ctx, svc.Write, config(kafka.WriteConfig{
					Targets: []kafka.WriteTarget{
						writeTarget("plant", ic, setpoint, command(setpoint, 0, value)),
					},
				})))
			})

			It("Should change when the format of a message that a target sends changes",
				func(ctx SpecContext) {
					before := hash(ctx)
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return icds.NewWriter(tx).Apply(ctx, ic.Key, icd.NewSetAction(
							icd.SetPayload{
								Path: []string{
									"messages", setpoint.Key.String(),
									"payload", "fields", fieldKey(setpoint, 0).String(),
									"pointer",
								},
								Value: "/setpoint",
							},
						))
					})).To(Succeed())
					Expect(hash(ctx)).ToNot(Equal(before))
				},
			)

			It("Should change when the data type of a command channel changes",
				func(ctx SpecContext) {
					before := hash(ctx)
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						_, err := channels.NewWriter(tx).Apply(
							ctx,
							value.Key(),
							channel.NewSetAction(channel.SetPayload{
								Path:  []string{"data_type"},
								Value: telem.Int32T,
							}),
						)
						return err
					})).To(Succeed())
					Expect(hash(ctx)).ToNot(Equal(before))
				},
			)

			It(
				"Should report an ICD edit that adds a field with no default to the message "+
					"of a target on the task status",
				func(ctx SpecContext) {
					p, ok := setpoint.Payload.Variant.(icd.JSONPayload)
					Expect(ok).To(BeTrue())
					unit := jsonField("unit", "/unit", icd.StringJSONField{})
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return icds.NewWriter(tx).
							Apply(ctx, ic.Key, icd.NewSetAction(icd.SetPayload{
								Path: []string{
									"messages",
									setpoint.Key.String(),
									"payload",
									"fields",
								},
								Value: append(slices.Clone(p.Fields), unit),
							}))
					})).To(Succeed())
					st := taskStatus(ctx, key)
					Expect(st.Variant).To(Equal(status.VariantError))
					Expect(st.Description).To(ContainSubstring(
						"Message Setpoint: field unit: needs a channel or a default. " +
							"Change the config, then deploy the task.",
					))
				},
			)

			It("Should drop the binding of a field that an ICD edit removes from a "+
				"target", func(ctx SpecContext) {
				mode := icd.WriteBinding{Variant: icd.ValueWriteBinding{
					Field: fieldKey(setpoint, 1),
					Value: icd.WriteValue{
						Variant: icd.StringWriteValue{Value: "manual"},
					},
				}}
				sent := MustSucceed(
					tasks.Create(ctx, svc.Write, config(kafka.WriteConfig{
						Targets: []kafka.WriteTarget{writeTarget(
							"plant", ic, setpoint, command(setpoint, 0, value), mode,
						)},
					})),
				)
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return icds.NewWriter(tx).Apply(ctx, ic.Key, icd.NewRemoveAction(
						icd.RemovePayload{
							Path: []string{
								"messages", setpoint.Key.String(), "payload", "fields",
							},
							Key: fieldKey(setpoint, 1).String(),
						},
					))
				})).To(Succeed())
				Expect(MustSucceed(svc.Write.Read(ctx, db, sent))["targets"]).
					To(HaveExactElements(HaveKeyWithValue(
						"message",
						HaveKeyWithValue("bindings", HaveExactElements(
							HaveKeyWithValue("field", fieldKey(setpoint, 0).String()),
						)),
					)))
				Expect(taskStatus(ctx, sent).Variant).ToNot(Equal(status.VariantError))
			})

			It(
				"Should keep a target whose message an ICD edit removes and report it on "+
					"the task status",
				func(ctx SpecContext) {
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return icds.NewWriter(tx).
							Apply(ctx, ic.Key, icd.NewRemoveAction(
								icd.RemovePayload{
									Path: []string{"messages"},
									Key:  setpoint.Key.String(),
								},
							))
					})).To(Succeed())
					Expect(
						MustSucceed(svc.Write.Read(ctx, db, key))["targets"],
					).To(HaveLen(1))
					st := taskStatus(ctx, key)
					Expect(st.Variant).To(Equal(status.VariantError))
					Expect(st.Description).To(ContainSubstring(
						"Target plant: the ICD Plant does not have the message. " +
							"Change the config, then deploy the task.",
					))
				},
			)
		})
	})

	DescribeTable("Should reject a scan config whose rate the Driver cannot run",
		func(ctx SpecContext, rate float64, msg string) {
			Expect(svc.Scan.Prepare(ctx, db, uuid.New(), "", msgpack.EncodedJSON{
				"rate": rate,
			})).Error().To(MatchError(ContainSubstring(msg)))
		},
		Entry("zero", 0.0, "rate: must be greater than 0"),
		Entry("negative", -1.0, "rate: must be greater than 0"),
		Entry(
			"above 1 GHz",
			1e12,
			"rate: must be less than or equal to 1e+09",
		),
	)

	It("Should bound an imported scan rate above 1 GHz by its version", func(
		ctx SpecContext,
	) {
		in := msgpack.EncodedJSON{"rate": 1e10}
		By("Refusing an import at the current version as a save refuses it")
		_, saveErr := svc.Scan.Prepare(ctx, db, uuid.New(), "", in)
		Expect(saveErr).To(MatchError(ContainSubstring(
			"rate: must be less than or equal to 1e+09",
		)))
		current := MustSucceed(MustSucceed(svc.Scan.Decode(
			ctx, svc.Scan.Version(), in,
		)).Normalize(ctx, db))
		Expect(svc.Scan.Prepare(ctx, db, uuid.New(), "", current)).
			Error().To(MatchError(saveErr.Error()))
		By("Lowering the rate of an older import to 1 GHz")
		older := MustSucceed(MustSucceed(svc.Scan.Decode(
			ctx, svc.Scan.Version()-1, in,
		)).Normalize(ctx, db))
		Expect(older["rate"]).To(BeNumerically("==", 1e9))
	})

	Describe("Points", func() {
		var (
			cl  kcluster.Cluster
			ic  icd.ICD
			m   icd.Message
			chs []channel.Channel
		)
		BeforeEach(func(ctx SpecContext) {
			m = jsonMessage("Reading", nil,
				jsonField("level", "/level", icd.FloatJSONField{}),
				jsonField("mode", "/mode", icd.StringJSONField{}),
			)
			ic = icd.ICD{Name: uuid.New().String(), Messages: []icd.Message{m}}
			chs = lo.Times(2, func(int) channel.Channel {
				return channel.Channel{
					Name:     UniqueChannelName(),
					DataType: telem.Float64T,
					Virtual:  true,
				}
			})
			r := rack.Rack{
				Name:         "Kafka",
				Integrations: []rack.Integration{kcluster.Integration},
			}
			cl = kcluster.Cluster{
				Name:    "Plant",
				Brokers: []net.Address{{Host: "127.0.0.1"}},
			}
			cl.SetDefaults()
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				if err := icds.NewWriter(tx).Create(ctx, &ic); err != nil {
					return err
				}
				if err := channels.NewWriter(tx).CreateMany(ctx, &chs); err != nil {
					return err
				}
				if err := racks.NewWriter(tx).Create(ctx, &r); err != nil {
					return err
				}
				cl.Rack = r.Key
				return svc.Clusters.NewWriter(tx).Create(ctx, &cl)
			})).To(Succeed())
		})

		It("Should return the topic that a read task reads each channel from", func(
			ctx SpecContext,
		) {
			skipped := icdRecord("backup", ic, readMessage(m, binding(m, 0, chs[1])))
			skipped["disabled"] = true
			key := MustSucceed(tasks.Create(ctx, svc.Read, msgpack.EncodedJSON{
				"device": cl.Key,
				"topics": []any{
					map[string]any{
						"key":  "a",
						"name": "tank",
						"records": []any{
							icdRecord(
								"main",
								ic,
								readMessage(m, binding(m, 0, chs[0])),
							),
							skipped,
						},
					},
					map[string]any{
						"key":  "b",
						"name": "pump",
						"records": []any{
							icdRecord("", ic, readMessage(m, binding(m, 0, chs[1]))),
						},
					},
				},
			}))
			id := kcluster.ResourceID(cl.Key)
			Expect(svc.Read.Points(ctx, db, key)).To(Equal([]config.Point{
				{Channel: chs[0].Key(), Device: id, Address: "tank"},
				{Channel: chs[1].Key(), Device: id, Address: "tank", Disabled: true},
				{Channel: chs[1].Key(), Device: id, Address: "pump"},
			}))
		})

		It("Should return the topic that a write task writes each channel to, and "+
			"nothing for a value", func(ctx SpecContext) {
			mode := icd.WriteBinding{Variant: icd.ValueWriteBinding{
				WriteBaseBinding: icd.WriteBaseBinding{Field: fieldKey(m, 1)},
				Value: icd.WriteValue{
					Variant: icd.StringWriteValue{Value: "auto"},
				},
			}}
			skipped := writeTarget("valve", ic, m, command(m, 0, chs[1]), mode)
			skipped.Disabled = true
			key := MustSucceed(tasks.Create(ctx, svc.Write, toJSON(
				kafka.WriteConfig{
					Device: &cl.Key,
					Targets: []kafka.WriteTarget{
						writeTarget("pump", ic, m, command(m, 0, chs[0]), mode),
						skipped,
					},
				},
				json.OmitZeroStructFields(true),
			)))
			id := kcluster.ResourceID(cl.Key)
			Expect(svc.Write.Points(ctx, db, key)).To(Equal([]config.Point{
				{Channel: chs[0].Key(), Device: id, Address: "pump"},
				{Channel: chs[1].Key(), Device: id, Address: "valve", Disabled: true},
			}))
		})
	})
})
