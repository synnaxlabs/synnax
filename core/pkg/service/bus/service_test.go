// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package bus_test

import (
	"context"
	"fmt"
	"maps"
	"strconv"
	"strings"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/bus"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	icdv0 "github.com/synnaxlabs/synnax/pkg/service/icd/versions/v0"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	tasktestutil "github.com/synnaxlabs/synnax/pkg/service/task/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/tcp"
	"github.com/synnaxlabs/synnax/pkg/service/tcp/server"
	tcpversions "github.com/synnaxlabs/synnax/pkg/service/tcp/versions"
	"github.com/synnaxlabs/x/content"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/encoding/orc"
	"github.com/synnaxlabs/x/patch"
	"github.com/synnaxlabs/x/payload"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// channels holds the channels that the configs of a spec bind, by key.
type channels map[channel.Key]icdv0.Channel

// add adds a channel of data type dt to c, indexed by idx, or an index channel when idx
// is 0, and returns its key.
func (c channels) add(dt telem.DataType, idx channel.Key) channel.Key {
	key := channel.Key(len(c) + 1)
	isIndex := idx == 0
	if isIndex {
		idx = key
	}
	c[key] = icdv0.Channel{
		Name:     "channel_" + strconv.Itoa(int(key)),
		DataType: dt,
		Index:    isIndex,
		IndexKey: idx,
	}
	return key
}

// lookup returns the channels of c among keys, as an icdv0.Channels does.
func (c channels) lookup(
	_ context.Context,
	_ gorp.Snapshot,
	keys []channel.Key,
) (map[channel.Key]icdv0.Channel, error) {
	return lo.PickByKeys(c, keys), nil
}

// binaryField returns an unsigned binary field of one byte at byte start, with fallback
// as its default.
func binaryField(
	name string,
	start uint16,
	fallback *payload.Unsigned,
) icd.BinaryField {
	return icd.BinaryField{Variant: icd.UnsignedBinaryField{
		BinaryBaseField: icd.BinaryBaseField{
			BaseField: icd.BaseField{Key: uuid.New(), Name: name, Scale: 1},
			StartBit:  start * 8,
			BitLength: 8,
			ByteOrder: icd.ByteOrderLittleEndian,
		},
		Default: fallback,
	}}
}

// missing is the key of a field that no message holds.
var missing = uuid.New()

// plc is the key of a device that no record holds, which the make test does not check.
var plc = uuid.New()

// icdReference returns a reference from a config of type C to the ICDs that icds
// returns, as the generated references of a make do.
func icdReference[C gorp.Entry[uuid.UUID]](
	name string,
	icds func(c C) []icd.Key,
) gorp.Reference[uuid.UUID, C] {
	return gorp.NewKeyReference(gorp.KeyReferenceConfig[uuid.UUID, C, icd.Key]{
		Name:     name,
		Table:    "icd",
		OnDelete: gorp.Restrict,
		Kind:     gorp.Use,
		Targets:  icds,
	})
}

// device is a record that a task of the make test connects to.
type device struct {
	Key  uuid.UUID
	Port uint16
}

func (d device) GorpKey() uuid.UUID { return d.Key }

func (d device) EncodeOrc(w *orc.Writer) error {
	w.Write(d.Key[:])
	w.Uint16(d.Port)
	return nil
}

func (d *device) DecodeOrc(r *orc.Reader) (err error) {
	if _, err = r.Read(d.Key[:]); err != nil {
		return err
	}
	d.Port, err = r.Uint16()
	return err
}

// deviceReference returns a reference from a config of type C to the device with the
// key that keyOf returns, as the generated references of a make do.
func deviceReference[C gorp.Entry[uuid.UUID]](
	keyOf func(c C) *uuid.UUID,
) gorp.Reference[uuid.UUID, C] {
	return gorp.NewKeyReference(gorp.KeyReferenceConfig[uuid.UUID, C, uuid.UUID]{
		Name:     "device",
		Table:    "test_device",
		OnDelete: gorp.Restrict,
		Kind:     gorp.Use,
		Targets: func(c C) []uuid.UUID {
			if key := keyOf(c); key != nil {
				return []uuid.UUID{*key}
			}
			return nil
		},
	})
}

// testConfig configures a service with the stored config types of TCP tasks.
type testConfig = bus.ServiceConfig[tcp.ReadConfig, tcp.WriteConfig, *tcp.ReadConfig, *tcp.WriteConfig]

type testService = bus.Service[tcp.ReadConfig, tcp.WriteConfig, *tcp.ReadConfig, *tcp.WriteConfig]

// newTestConfig returns a config that opens a service of the tasks of the make test,
// which binds the channels of chs.
func newTestConfig(chs channels) testConfig {
	return testConfig{
		DB:          db,
		Channels:    chs.lookup,
		ICD:         icdSvc,
		Make:        "test",
		ReadLadder:  tcpversions.ReadConfigLadder,
		WriteLadder: tcpversions.WriteConfigLadder,
		ReadReferences: []gorp.Reference[uuid.UUID, *tcp.ReadConfig]{icdReference(
			"entries.icd",
			func(c *tcp.ReadConfig) []icd.Key {
				return lo.Map(c.Entries, func(e bus.ReadEntry, _ int) icd.Key {
					return e.ICD
				})
			},
		)},
		WriteReferences: []gorp.Reference[uuid.UUID, *tcp.WriteConfig]{icdReference(
			"targets.icd",
			func(c *tcp.WriteConfig) []icd.Key {
				return lo.Map(c.Targets, func(t bus.WriteTarget, _ int) icd.Key {
					return t.ICD
				})
			},
		)},
		Entries:     func(c *tcp.ReadConfig) []bus.ReadEntry { return c.Entries },
		Targets:     func(c *tcp.WriteConfig) []bus.WriteTarget { return c.Targets },
		ReadDevice:  func(c *tcp.ReadConfig) *uuid.UUID { return c.Device },
		WriteDevice: func(c *tcp.WriteConfig) *uuid.UUID { return c.Device },
		DeviceID:    server.ResourceID,
		DeviceName: func(
			context.Context,
			gorp.Snapshot,
			uuid.UUID,
		) (string, error) {
			return "Main PLC", nil
		},
		HashDevice: func(
			context.Context,
			gorp.Snapshot,
			*content.Hash,
			*uuid.UUID,
		) error {
			return nil
		},
		DeviceTables: []string{"tcp_server"},
	}
}

var _ = Describe("ServiceConfig", func() {
	It("Should accept a config with every required field", func() {
		Expect(newTestConfig(channels{}).Validate()).To(Succeed())
	})

	DescribeTable("Should refuse a config without a required field",
		func(unset func(*testConfig), expected string) {
			cfg := newTestConfig(channels{})
			unset(&cfg)
			Expect(cfg.Validate()).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(expected),
			))
		},
		Entry("db", func(c *testConfig) {
			c.DB = nil
		}, "db: must be non-nil"),
		Entry("channels", func(c *testConfig) {
			c.Channels = nil
		}, "channels: must be non-nil"),
		Entry("icd", func(c *testConfig) {
			c.ICD = nil
		}, "icd: must be non-nil"),
		Entry("make", func(c *testConfig) {
			c.Make = ""
		}, "make: required"),
		Entry("read ladder", func(c *testConfig) {
			c.ReadLadder.Decode = nil
		}, "read_ladder.decode: must be non-nil"),
		Entry("write ladder", func(c *testConfig) {
			c.WriteLadder.Decode = nil
		}, "write_ladder.decode: must be non-nil"),
		Entry("read references", func(c *testConfig) {
			c.ReadReferences = nil
		}, "read_references: must be non-empty"),
		Entry("write references", func(c *testConfig) {
			c.WriteReferences = nil
		}, "write_references: must be non-empty"),
		Entry("entries", func(c *testConfig) {
			c.Entries = nil
		}, "entries: must be non-nil"),
		Entry("targets", func(c *testConfig) {
			c.Targets = nil
		}, "targets: must be non-nil"),
		Entry("read device", func(c *testConfig) {
			c.ReadDevice = nil
		}, "read_device: must be non-nil"),
		Entry("write device", func(c *testConfig) {
			c.WriteDevice = nil
		}, "write_device: must be non-nil"),
		Entry("device id", func(c *testConfig) {
			c.DeviceID = nil
		}, "device_id: must be non-nil"),
		Entry("hash device", func(c *testConfig) {
			c.HashDevice = nil
		}, "hash_device: must be non-nil"),
		Entry("device name", func(c *testConfig) {
			c.DeviceName = nil
		}, "device_name: must be non-nil"),
		Entry("device tables", func(c *testConfig) {
			c.DeviceTables = nil
		}, "device_tables: must be non-empty"),
	)
})

func taskStatus(
	ctx context.Context,
	statuses *status.Service,
	key task.Key,
) task.Status {
	GinkgoHelper()
	var st task.Status
	Expect(statuses.NewRetrieve[task.StatusDetails]().
		Where(status.MatchOwners[task.StatusDetails](task.ResourceID(key))).
		Entry(&st).
		Exec(ctx, db)).To(Succeed())
	return st
}

var _ = Describe("Service", func() {
	var (
		svc       *bus.Service[tcp.ReadConfig, tcp.WriteConfig, *tcp.ReadConfig, *tcp.WriteConfig]
		statusSvc *status.Service
		tasks     *tasktestutil.Tasks
		chs       channels
		// ic holds a Reading message of a level and a Command message of a valve and a
		// unit with a default.
		ic                    icd.ICD
		reading, command      icd.Message
		levelField, unitField icd.BinaryField
		valveField            icd.BinaryField
		level, valve          channel.Key
	)
	BeforeEach(func(ctx SpecContext) {
		chs = channels{}
		svc = MustOpen(bus.OpenService(ctx, newTestConfig(chs)))
		statusSvc = MustOpen(status.OpenService(ctx, status.ServiceConfig{DB: db}))
		tasks = MustOpen(tasktestutil.OpenTasks(ctx, tasktestutil.TasksConfig{
			DB:     db,
			Status: statusSvc,
			Stores: svc.Stores(),
		}))
		levelField = binaryField("level", 0, nil)
		valveField = binaryField("valve", 0, nil)
		unitField = binaryField("unit", 1, new(payload.Unsigned(1)))
		reading = icd.Message{
			Key:  uuid.New(),
			Name: "Reading",
			Payload: icd.Payload{Variant: icd.BinaryPayload{
				Fields: []icd.BinaryField{levelField},
			}},
		}
		command = icd.Message{
			Key:  uuid.New(),
			Name: "Command",
			Payload: icd.Payload{Variant: icd.BinaryPayload{
				Fields: []icd.BinaryField{valveField, unitField},
			}},
		}
		ic = icd.ICD{
			Name:     "Pump",
			Messages: []icd.Message{reading, command},
			Framing:  &icd.Framing{Variant: icd.CobsFraming{}},
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return icdSvc.NewWriter(tx).Create(ctx, &ic)
		})).To(Succeed())
		idx := chs.add(telem.TimestampT, 0)
		level = chs.add(telem.Float64T, idx)
		valve = chs.add(telem.Uint8T, idx)
	})

	apply := func(ctx context.Context, act icd.Action) error {
		return db.WithTx(ctx, func(tx gorp.Tx) error {
			return icdSvc.NewWriter(tx).Apply(ctx, ic.Key, act)
		})
	}

	// set applies value at path of the ICD.
	set := func(ctx context.Context, path []string, value any) {
		GinkgoHelper()
		Expect(apply(ctx, icd.NewSetAction(
			icd.SetPayload{Path: path, Value: value},
		))).To(Succeed())
	}

	remove := func(key string, path ...string) icd.Action {
		return icd.NewRemoveAction(icd.RemovePayload{Path: path, Key: key})
	}

	// setList returns the cursors of a save that sets the list at path of a config to
	// value.
	setList := func(path string, value ...any) []patch.Cursor {
		GinkgoHelper()
		return []patch.Cursor{MustSucceed(patch.Begin(patch.Set{
			Path: []string{"config", path}, Value: value,
		})).Next()}
	}

	It("Should store the configs of the read and write tasks of its make", func() {
		Expect(svc.Read.Type()).To(Equal("test_read"))
		Expect(svc.Write.Type()).To(Equal("test_write"))
		Expect(svc.Stores()).To(HaveExactElements(svc.Read, svc.Write))
	})

	Describe("Read", func() {
		// entry returns an entry that reads the level of reading into the level
		// channel, and sends each of requests.
		entry := func(requests ...any) map[string]any {
			e := map[string]any{
				"icd": ic.Key,
				"messages": []any{map[string]any{
					"message": reading.Key,
					"bindings": []any{map[string]any{
						"field": levelField.Base().Key, "channel": level,
					}},
				}},
			}
			if len(requests) > 0 {
				e["requests"] = requests
			}
			return e
		}
		// valued returns the binding that gives field f the unsigned value v.
		valued := func(f icd.BinaryField, v uint64) map[string]any {
			return map[string]any{
				"type":  "value",
				"field": f.Base().Key,
				"value": map[string]any{"type": "unsigned", "value": v},
			}
		}
		// sends returns the write message of m with bindings.
		sends := func(m icd.Message, bindings ...any) map[string]any {
			return map[string]any{"message": m.Key, "bindings": bindings}
		}
		// request returns a request that sends wm at rate.
		request := func(wm map[string]any, rate any) map[string]any {
			return map[string]any{"key": "query", "message": wm, "rate": rate}
		}

		It("Should name a new channel after the device, the entry, and the field", func(
			ctx SpecContext,
		) {
			key := MustSucceed(tasks.Create(ctx, svc.Read, msgpack.EncodedJSON{
				"device": plc,
				"entries": []any{
					map[string]any{"icd": ic.Key},
					map[string]any{"icd": ic.Key, "messages": []any{
						map[string]any{
							"message": reading.Key,
							"bindings": []any{
								map[string]any{"field": levelField.Base().Key},
							},
						},
					}},
				},
			}))
			Expect(svc.Read.Slots(ctx, db, key)).To(
				HaveExactElements(HaveField("Default", "Main_PLC_2_level")),
			)
		})

		It("Should save an entry that sends a request of a message of its ICD", func(
			ctx SpecContext,
		) {
			key := MustSucceed(tasks.Create(ctx, svc.Read, msgpack.EncodedJSON{
				"entries": []any{entry(
					request(sends(command, valued(valveField, 2)), 5),
				)},
			}))
			data := MustSucceed(svc.Read.Read(ctx, db, key))
			Expect(data["entries"]).To(HaveExactElements(SatisfyAll(
				HaveKeyWithValue("icd", ic.Key.String()),
				HaveKeyWithValue("requests", HaveExactElements(SatisfyAll(
					HaveKeyWithValue("rate", BeEquivalentTo(5)),
					HaveKeyWithValue("message", HaveKeyWithValue(
						"message",
						command.Key.String(),
					)),
				))),
			)))
		})

		It("Should save an entry that sends a start request", func(ctx SpecContext) {
			e := entry()
			e["start_request"] = sends(command, valued(valveField, 2))
			key := MustSucceed(tasks.Create(ctx, svc.Read, msgpack.EncodedJSON{
				"entries": []any{e},
			}))
			Expect(MustSucceed(svc.Read.Read(ctx, db, key))["entries"]).To(
				HaveExactElements(HaveKeyWithValue("start_request", HaveKeyWithValue(
					"message",
					command.Key.String(),
				))),
			)
		})

		Describe("A request", func() {
			var key task.Key
			BeforeEach(func(ctx SpecContext) {
				key = MustSucceed(tasks.Create(ctx, svc.Read, msgpack.EncodedJSON{
					"entries": []any{entry(request(sends(
						command,
						valued(valveField, 2),
						valued(unitField, 3),
					), 5))},
				}))
			})

			It("Should change the hash when the message that it sends changes", func(
				ctx SpecContext,
			) {
				before := MustSucceed(svc.Read.Hash(ctx, db, key))
				set(ctx, []string{
					"messages", command.Key.String(),
					"payload", "fields", unitField.Base().Key.String(),
					"start_bit",
				}, 16)
				Expect(svc.Read.Hash(ctx, db, key)).ToNot(Equal(before))
			})

			It("Should change the hash when the replies of its message change", func(
				ctx SpecContext,
			) {
				before := MustSucceed(svc.Read.Hash(ctx, db, key))
				set(ctx, []string{"messages", command.Key.String(), "replies"},
					[]string{reading.Key.String()})
				Expect(svc.Read.Hash(ctx, db, key)).ToNot(Equal(before))
			})

			It("Should change the hash when the reply time of its message changes",
				func(ctx SpecContext) {
					before := MustSucceed(svc.Read.Hash(ctx, db, key))
					set(ctx, []string{"messages", command.Key.String(), "reply_time"},
						int64(50*telem.Millisecond))
					Expect(svc.Read.Hash(ctx, db, key)).ToNot(Equal(before))
				},
			)

			It("Should drop the value of a field that an ICD edit removes", func(
				ctx SpecContext,
			) {
				Expect(apply(ctx, remove(
					unitField.Base().Key.String(),
					"messages", command.Key.String(), "payload", "fields",
				))).To(Succeed())
				Expect(MustSucceed(svc.Read.Read(ctx, db, key))["entries"]).To(
					HaveExactElements(HaveKeyWithValue("requests", HaveExactElements(
						HaveKeyWithValue("message", HaveKeyWithValue(
							"bindings",
							HaveExactElements(HaveKeyWithValue(
								"field",
								valveField.Base().Key.String(),
							)),
						)),
					))),
				)
			})
		})

		Describe("Messages with no identifier", func() {
			var (
				status icd.Message
				code   channel.Key
			)
			BeforeEach(func(ctx SpecContext) {
				code = chs.add(telem.Uint8T, chs.add(telem.TimestampT, 0))
				status = icd.Message{
					Key:  uuid.New(),
					Name: "Status",
					Payload: icd.Payload{Variant: icd.BinaryPayload{
						Fields: []icd.BinaryField{binaryField("code", 0, nil)},
					}},
				}
				set(ctx, []string{"messages"}, []icd.Message{reading, command, status})
			})
			// reads returns an entry that reads reading and status, and sends each
			// of requests.
			reads := func(requests ...any) map[string]any {
				GinkgoHelper()
				e := entry(requests...)
				messages, ok := e["messages"].([]any)
				Expect(ok).To(BeTrue())
				e["messages"] = append(messages, map[string]any{
					"message": status.Key,
					"bindings": []any{map[string]any{
						"field":   status.Payload.FieldBases()[0].Key,
						"channel": code,
					}},
				})
				return e
			}
			// answers sets the replies of command to replies.
			answers := func(ctx context.Context, replies ...icd.Message) {
				GinkgoHelper()
				set(
					ctx,
					[]string{"messages", command.Key.String(), "replies"},
					lo.Map(replies, func(m icd.Message, _ int) string {
						return m.Key.String()
					}),
				)
			}
			// start saves e as the entry of a task, and checks the task as it does
			// before the task starts.
			start := func(ctx context.Context, e map[string]any) error {
				GinkgoHelper()
				key := MustSucceed(tasks.Create(ctx, svc.Read, msgpack.EncodedJSON{
					"entries": []any{e},
				}))
				return svc.Read.Check(ctx, db, key)
			}
			query := func() map[string]any {
				return request(sends(command, valued(valveField, 1)), 1)
			}

			It("Should refuse to start two that no request names as its reply", func(
				ctx SpecContext,
			) {
				Expect(start(ctx, reads())).To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError("entries.0.messages.0.message: messages Reading and "+
						"Status both have no identifier, and no request names Reading "+
						"as its reply"),
				))
			})

			It("Should refuse to start one that no request names as its reply", func(
				ctx SpecContext,
			) {
				answers(ctx, reading)
				Expect(start(ctx, reads(query()))).To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError("entries.0.messages.1.message: messages Reading and "+
						"Status both have no identifier, and no request names Status "+
						"as its reply"),
				))
			})

			It("Should refuse to start a request that names two as its replies", func(
				ctx SpecContext,
			) {
				answers(ctx, reading, status)
				Expect(start(ctx, reads(query()))).To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError("entries.0.requests.0.message.message: replies Reading "+
						"and Status of message Command both have no identifier, so the "+
						"task cannot tell them apart"),
				))
			})

			It("Should accept one that no request names when it is the only one",
				func(ctx SpecContext) {
					Expect(start(ctx, entry())).To(Succeed())
				},
			)
		})

		It("Should change the hash when a message that an entry reads changes", func(
			ctx SpecContext,
		) {
			key := MustSucceed(tasks.Create(ctx, svc.Read, msgpack.EncodedJSON{
				"entries": []any{entry()},
			}))
			before := MustSucceed(svc.Read.Hash(ctx, db, key))
			set(ctx, []string{
				"messages", reading.Key.String(),
				"payload", "fields", levelField.Base().Key.String(),
				"start_bit",
			}, 8)
			Expect(svc.Read.Hash(ctx, db, key)).ToNot(Equal(before))
		})

		DescribeTable(
			"Should keep an entry that an ICD edit breaks and report it on the task "+
				"status",
			func(ctx SpecContext, act func() icd.Action, expected string) {
				key := MustSucceed(tasks.Create(ctx, svc.Read, msgpack.EncodedJSON{
					"entries": []any{entry()},
				}))
				Expect(apply(ctx, act())).To(Succeed())
				Expect(MustSucceed(svc.Read.Read(ctx, db, key))["entries"]).
					To(HaveLen(1))
				st := taskStatus(ctx, statusSvc, key)
				Expect(st.Variant).To(Equal(status.VariantError))
				Expect(st.Description).To(ContainSubstring(expected))
			},
			Entry("removing the field that it binds", func() icd.Action {
				return remove(
					levelField.Base().Key.String(),
					"messages", reading.Key.String(), "payload", "fields",
				)
			}, `Message "Reading" has no fields. Change the config, then deploy the task.`),
			Entry("removing the message that it reads", func() icd.Action {
				return remove(reading.Key.String(), "messages")
			}, "The ICD Pump does not have the message. Change the config, then "+
				"deploy the task."),
		)

		Describe("A save after an ICD edit removes the message of an entry", func() {
			var (
				key    task.Key
				stored map[string]any
			)
			BeforeEach(func(ctx SpecContext) {
				stored = entry()
				stored["key"] = "pump"
				key = MustSucceed(tasks.Create(ctx, svc.Read, msgpack.EncodedJSON{
					"entries": []any{stored},
				}))
				Expect(apply(ctx, remove(reading.Key.String(), "messages"))).
					To(Succeed())
			})

			It("Should accept the entry that the edit broke", func(ctx SpecContext) {
				stored["requests"] = []any{
					request(sends(command, valued(valveField, 2)), 5),
				}
				MustSucceed2(
					svc.Read.Edit(ctx, db, key, "", setList("entries", stored)),
				)
			})

			It("Should refuse a new entry with the same break", func(ctx SpecContext) {
				added := entry()
				added["key"] = "tank"
				Expect(svc.Read.Edit(
					ctx, db, key, "", setList("entries", stored, added),
				)).Error().To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(
						ContainSubstring("entries.1.messages.0.message: the ICD Pump "+
							"does not have the message"),
					),
				))
			})

			It("Should refuse a new entry that writes the channel of the entry that "+
				"the edit broke", func(ctx SpecContext) {
				added := map[string]any{
					"key": "tank",
					"icd": ic.Key,
					"messages": []any{map[string]any{
						"message": command.Key,
						"bindings": []any{map[string]any{
							"field": valveField.Base().Key, "channel": level,
						}},
					}},
				}
				Expect(svc.Read.Edit(
					ctx, db, key, "", setList("entries", stored, added),
				)).Error().To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(fmt.Sprintf(
						"entries.1.messages.0.bindings.0.channel: a field of a message "+
							"that the ICD Pump does not have and field valve of message "+
							"Command both use channel channel_%d. Give each its own "+
							"channel.",
						level,
					)),
				))
			})
		})

		It("Should decode an entry that a save refuses", func(ctx SpecContext) {
			e := entry()
			gone := uuid.New()
			e["messages"] = []any{map[string]any{"message": gone}}
			data := MustSucceed(MustSucceed(svc.Read.Decode(
				ctx,
				svc.Read.Format().Version,
				msgpack.EncodedJSON{"entries": []any{e}},
			)).Normalize(ctx, db))
			Expect(data["entries"]).To(HaveExactElements(HaveKeyWithValue(
				"messages",
				HaveExactElements(HaveKeyWithValue("message", gone.String())),
			)))
			Expect(svc.Read.Prepare(ctx, db, uuid.New(), "Pump", data)).Error().
				To(MatchError(ContainSubstring(
					"entries.0.messages.0.message: the ICD Pump does not have the " +
						"message",
				)))
		})

		It("Should refuse two entries that write one channel", func(ctx SpecContext) {
			other := entry()
			other["messages"] = []any{map[string]any{
				"message": command.Key,
				"bindings": []any{map[string]any{
					"field": valveField.Base().Key, "channel": level,
				}},
			}}
			Expect(svc.Read.Prepare(ctx, db, uuid.New(), "Pump", msgpack.EncodedJSON{
				"entries": []any{entry(), other},
			})).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(fmt.Sprintf(
					"entries.1.messages.0.bindings.0.channel: field level of message "+
						"Reading and field valve of message Command both use channel "+
						"channel_%d. Give each its own channel.",
					level,
				)),
			))
		})

		It("Should refuse enabling an entry of another format than the other "+
			"enabled entries", func(ctx SpecContext) {
			valueKey := uuid.New()
			line := icd.Message{
				Key:  uuid.New(),
				Name: "Line",
				Payload: icd.Payload{Variant: icd.TextPayload{
					Delimiter: ",",
					Fields: []icd.TextField{{Variant: icd.DelimitedTextField{
						TextBaseField: icd.TextBaseField{
							BaseField: icd.BaseField{
								Key: valueKey, Name: "value", Scale: 1,
							},
						},
					}}},
				}},
			}
			lines := icd.ICD{
				Name:     "Lines",
				Messages: []icd.Message{line},
				Framing:  &icd.Framing{Variant: icd.CobsFraming{}},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return icdSvc.NewWriter(tx).Create(ctx, &lines)
			})).To(Succeed())
			value := chs.add(telem.Float64T, chs.add(telem.TimestampT, 0))
			config := func(disabled bool) msgpack.EncodedJSON {
				return msgpack.EncodedJSON{
					"entries": []any{entry(), map[string]any{
						"icd":      lines.Key,
						"disabled": disabled,
						"messages": []any{map[string]any{
							"message": line.Key,
							"bindings": []any{map[string]any{
								"field": valueKey, "channel": value,
							}},
						}},
					}},
				}
			}
			MustSucceed(svc.Read.Prepare(ctx, db, uuid.New(), "Pump", config(true)))
			Expect(svc.Read.Prepare(ctx, db, uuid.New(), "Pump", config(false))).
				Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(
					"entries.1.messages.0.message: messages Reading of ICD Pump and "+
						"Line of ICD Lines have different formats",
				),
			))
		})

		// unbound returns an entry that binds the level channel to a field that reading
		// lacks.
		unbound := func(disabled bool) map[string]any {
			e := entry()
			e["disabled"] = disabled
			e["messages"] = []any{map[string]any{
				"message": reading.Key,
				"bindings": []any{map[string]any{
					"field": missing, "channel": level,
				}},
			}}
			return e
		}

		It("Should skip a disabled entry and keep the path of each other entry",
			func(ctx SpecContext) {
				Expect(svc.Read.Prepare(
					ctx, db, uuid.New(), "Pump", msgpack.EncodedJSON{
						"entries": []any{unbound(true), unbound(false)},
					},
				)).Error().To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError("entries.1.messages.0.bindings.0.field: field "+
						missing.String()+" does not exist in message Reading"),
				))
			},
		)

		DescribeTable("Should refuse an entry at the path of the problem",
			func(ctx SpecContext, e func() map[string]any, expected string) {
				if strings.Contains(expected, "%s") {
					expected = fmt.Sprintf(expected, valveField.Base().Key)
				}
				Expect(svc.Read.Prepare(
					ctx, db, uuid.New(), "Pump", msgpack.EncodedJSON{
						"entries": []any{e()},
					},
				)).Error().To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(expected),
				))
			},
			Entry("a request with no rate",
				func() map[string]any {
					return entry(request(sends(command, valued(valveField, 1)), 0))
				},
				"entries.0.requests.0.rate: must be greater than 0",
			),
			Entry("a request above 1 GHz",
				func() map[string]any {
					return entry(request(sends(command, valued(valveField, 1)), 2e9))
				},
				"entries.0.requests.0.rate: must be less than or equal to 1e+09",
			),
			Entry("a request of a message that the ICD lacks",
				func() map[string]any {
					return entry(request(map[string]any{"message": missing}, 1))
				},
				"entries.0.requests.0.message.message: the ICD Pump does not have "+
					"the message",
			),
			Entry("a request that puts a field on a channel",
				func() map[string]any {
					return entry(request(sends(command, map[string]any{
						"type":    "channel",
						"field":   valveField.Base().Key,
						"channel": valve,
					}), 1))
				},
				"entries.0.requests.0.message.bindings.0: field valve of a request "+
					"takes a value, not a channel",
			),
			Entry("a start request that leaves a field with no value",
				func() map[string]any {
					e := entry()
					e["start_request"] = sends(command)
					return e
				},
				"entries.0.start_request.bindings.%s: message Command: field valve "+
					"needs a value or a default",
			),
			Entry("a binding to a field that the message lacks",
				func() map[string]any { return unbound(false) },
				"entries.0.messages.0.bindings.0.field: field "+missing.String()+
					" does not exist in message Reading",
			),
		)
	})

	Describe("Write", func() {
		// target returns a target that sends command with the valve field bound to the
		// valve channel, then each of bindings, and period when it is not nil.
		target := func(period any, bindings ...any) map[string]any {
			t := map[string]any{
				"icd": ic.Key,
				"message": map[string]any{
					"message": command.Key,
					"bindings": append([]any{map[string]any{
						"type":    "channel",
						"field":   valveField.Base().Key,
						"channel": valve,
					}}, bindings...),
				},
			}
			if period != nil {
				t["period"] = period
			}
			return t
		}

		It(
			"Should name a new channel after the device, the target, and the field",
			func(
				ctx SpecContext,
			) {
				key := MustSucceed(tasks.Create(ctx, svc.Write, msgpack.EncodedJSON{
					"device": plc, "targets": []any{target(nil), target(nil)},
				}))
				Expect(svc.Write.Slots(ctx, db, key)).To(HaveExactElements(
					HaveField("Default", "Main_PLC_1_valve_cmd"),
					HaveField("Default", "Main_PLC_2_valve_cmd"),
				))
			},
		)

		It("Should save a target of a message with no fields and report it on the "+
			"task status", func(ctx SpecContext) {
			ping := icd.Message{
				Key:     uuid.New(),
				Name:    "Ping",
				Payload: icd.Payload{Variant: icd.BinaryPayload{}},
			}
			pings := icd.ICD{
				Name:     "Pings",
				Messages: []icd.Message{ping},
				Framing:  &icd.Framing{Variant: icd.CobsFraming{}},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return icdSvc.NewWriter(tx).Create(ctx, &pings)
			})).To(Succeed())
			key := MustSucceed(tasks.Create(ctx, svc.Write, msgpack.EncodedJSON{
				"targets": []any{map[string]any{
					"icd":     pings.Key,
					"message": map[string]any{"message": ping.Key, "bindings": []any{}},
				}},
			}))
			Expect(MustSucceed(svc.Write.Read(ctx, db, key))["targets"]).To(HaveLen(1))
			st := taskStatus(ctx, statusSvc, key)
			Expect(st.Variant).To(Equal(status.VariantError))
			Expect(st.Message).To(Equal("Task cannot start"))
			Expect(st.Description).To(ContainSubstring(
				`Message "Ping" has no fields. Change the config, then deploy the task.`,
			))
		})

		Describe("A save that moves a target to a message with fields and binds none",
			func() {
				var key task.Key
				BeforeEach(func(ctx SpecContext) {
					draft := icd.Message{
						Key:     uuid.New(),
						Name:    "Draft",
						Payload: icd.Payload{Variant: icd.BinaryPayload{}},
					}
					set(
						ctx,
						[]string{"messages"},
						[]icd.Message{reading, command, draft},
					)
					key = MustSucceed(tasks.Create(ctx, svc.Write, msgpack.EncodedJSON{
						"targets": []any{map[string]any{
							"key": "pump",
							"icd": ic.Key,
							"message": map[string]any{
								"message": draft.Key, "bindings": []any{},
							},
						}},
					}))
					Expect(apply(ctx, remove(draft.Key.String(), "messages"))).
						To(Succeed())
					rec, _ := MustSucceed2(svc.Write.Edit(
						ctx, db, key, "", setList("targets", map[string]any{
							"key": "pump",
							"icd": ic.Key,
							"message": map[string]any{
								"message": command.Key, "bindings": []any{},
							},
						}),
					))
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return rec.Write(ctx, tx)
					})).To(Succeed())
				})

				It("Should save the target", func(ctx SpecContext) {
					Expect(MustSucceed(svc.Write.Read(ctx, db, key))["targets"]).
						To(HaveExactElements(HaveKeyWithValue(
							"message",
							HaveKeyWithValue("message", command.Key.String()),
						)))
				})

				It("Should refuse to start the task", func(ctx SpecContext) {
					Expect(svc.Write.Check(ctx, db, key)).To(SatisfyAll(
						MatchError(validate.ErrValidation),
						MatchError(`targets.0.message: message "Command" has no `+
							"field on a channel"),
					))
				})
			},
		)

		It("Should save a target that sends a binary message on a period", func(
			ctx SpecContext,
		) {
			key := MustSucceed(tasks.Create(ctx, svc.Write, msgpack.EncodedJSON{
				"targets": []any{target(100 * telem.Millisecond)},
			}))
			data := MustSucceed(svc.Write.Read(ctx, db, key))
			Expect(data["targets"]).To(HaveExactElements(SatisfyAll(
				HaveKeyWithValue("icd", ic.Key.String()),
				HaveKeyWithValue("period", "100000000"),
			)))
		})

		It("Should change the hash when the message of a target changes", func(
			ctx SpecContext,
		) {
			key := MustSucceed(tasks.Create(ctx, svc.Write, msgpack.EncodedJSON{
				"targets": []any{target(nil)},
			}))
			before := MustSucceed(svc.Write.Hash(ctx, db, key))
			set(ctx, []string{
				"messages", command.Key.String(),
				"payload", "fields", unitField.Base().Key.String(),
				"start_bit",
			}, 16)
			Expect(svc.Write.Hash(ctx, db, key)).ToNot(Equal(before))
		})

		It("Should change the hash when the framing of the ICD changes", func(
			ctx SpecContext,
		) {
			key := MustSucceed(tasks.Create(ctx, svc.Write, msgpack.EncodedJSON{
				"targets": []any{target(nil)},
			}))
			before := MustSucceed(svc.Write.Hash(ctx, db, key))
			set(ctx, []string{"framing"}, map[string]any{"type": "slip"})
			Expect(svc.Write.Hash(ctx, db, key)).ToNot(Equal(before))
		})

		It("Should drop the binding of a field that an ICD edit removes from a "+
			"target", func(ctx SpecContext) {
			key := MustSucceed(tasks.Create(ctx, svc.Write, msgpack.EncodedJSON{
				"targets": []any{target(nil)},
			}))
			Expect(apply(ctx, remove(
				valveField.Base().Key.String(),
				"messages", command.Key.String(), "payload", "fields",
			))).To(Succeed())
			Expect(MustSucceed(svc.Write.Read(ctx, db, key))["targets"]).
				To(HaveExactElements(HaveKeyWithValue(
					"message", HaveKeyWithValue("bindings", BeEmpty()),
				)))
			st := taskStatus(ctx, statusSvc, key)
			Expect(st.Variant).To(Equal(status.VariantError))
			Expect(st.Description).To(Equal(`Message "Command" has no field on a ` +
				"channel. Change the config, then deploy the task."))
		})

		Describe("A save after an ICD edit removes the only field on a channel",
			func() {
				var key task.Key
				BeforeEach(func(ctx SpecContext) {
					stored := target(nil)
					stored["key"] = "pump"
					key = MustSucceed(tasks.Create(ctx, svc.Write, msgpack.EncodedJSON{
						"targets": []any{stored},
					}))
					Expect(apply(ctx, remove(
						valveField.Base().Key.String(),
						"messages", command.Key.String(), "payload", "fields",
					))).To(Succeed())
				})

				// unit returns the target that the edit left, with the unit field bound
				// to binding.
				unit := func(binding map[string]any) map[string]any {
					b := map[string]any{"field": unitField.Base().Key}
					maps.Copy(b, binding)
					return map[string]any{
						"key": "pump",
						"icd": ic.Key,
						"message": map[string]any{
							"message":  command.Key,
							"bindings": []any{b},
						},
					}
				}
				fixed := map[string]any{
					"type":  "value",
					"value": map[string]any{"type": "unsigned", "value": 3},
				}

				It("Should accept a save that keeps the break", func(ctx SpecContext) {
					t := target(nil)
					t["key"] = "pump"
					t["period"] = 100 * telem.Millisecond
					MustSucceed2(
						svc.Write.Edit(ctx, db, key, "", setList("targets", t)),
					)
				})

				It("Should accept a save that gives another field a fixed value",
					func(ctx SpecContext) {
						MustSucceed2(svc.Write.Edit(
							ctx, db, key, "", setList("targets", unit(fixed)),
						))
					},
				)

				It("Should refuse the break again once a save binds a channel",
					func(ctx SpecContext) {
						rec, _ := MustSucceed2(svc.Write.Edit(
							ctx, db, key, "", setList("targets", unit(map[string]any{
								"type": "channel", "channel": valve,
							})),
						))
						Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
							return rec.Write(ctx, tx)
						})).To(Succeed())
						Expect(svc.Write.Edit(
							ctx, db, key, "", setList("targets", unit(fixed)),
						)).Error().To(SatisfyAll(
							MatchError(validate.ErrValidation),
							MatchError(ContainSubstring("targets.0.message.message: "+
								`message "Command" has no field on a channel`)),
						))
					},
				)
			},
		)

		It("Should keep a target whose message an ICD edit removes and report it "+
			"on the task status", func(ctx SpecContext) {
			key := MustSucceed(tasks.Create(ctx, svc.Write, msgpack.EncodedJSON{
				"targets": []any{target(nil)},
			}))
			Expect(apply(ctx, remove(command.Key.String(), "messages"))).
				To(Succeed())
			Expect(MustSucceed(svc.Write.Read(ctx, db, key))["targets"]).
				To(HaveLen(1))
			st := taskStatus(ctx, statusSvc, key)
			Expect(st.Variant).To(Equal(status.VariantError))
			Expect(st.Description).To(ContainSubstring(
				"The ICD Pump does not have the message. Change the config, then " +
					"deploy the task.",
			))
		})

		It("Should report an ICD edit that adds a field with no default on the "+
			"task status", func(ctx SpecContext) {
			key := MustSucceed(tasks.Create(ctx, svc.Write, msgpack.EncodedJSON{
				"targets": []any{target(nil)},
			}))
			mode := binaryField("mode", 2, nil)
			Expect(apply(ctx, icd.NewSetAction(icd.SetPayload{
				Path: []string{
					"messages",
					command.Key.String(),
					"payload",
					"fields",
				},
				Value: []icd.BinaryField{valveField, unitField, mode},
			}))).To(Succeed())
			st := taskStatus(ctx, statusSvc, key)
			Expect(st.Variant).To(Equal(status.VariantError))
			Expect(st.Message).To(Equal("Task cannot start"))
			Expect(st.Description).To(ContainSubstring(
				"Message Command: field mode: needs a channel or a default. Change " +
					"the config, then deploy the task.",
			))
		})

		Describe("A save after an ICD edit adds a field with no default", func() {
			var (
				key    task.Key
				stored map[string]any
				mode   icd.BinaryField
			)
			BeforeEach(func(ctx SpecContext) {
				stored = target(nil)
				stored["key"] = "pump"
				key = MustSucceed(tasks.Create(ctx, svc.Write, msgpack.EncodedJSON{
					"targets": []any{stored},
				}))
				mode = binaryField("mode", 2, nil)
				set(ctx, []string{
					"messages", command.Key.String(), "payload", "fields",
				}, []icd.BinaryField{valveField, unitField, mode})
			})

			It("Should accept the target that the edit broke", func(ctx SpecContext) {
				stored["period"] = 100 * telem.Millisecond
				MustSucceed2(
					svc.Write.Edit(ctx, db, key, "", setList("targets", stored)),
				)
			})

			It("Should refuse a new target with the same break", func(ctx SpecContext) {
				added := target(nil)
				added["key"] = "valve"
				Expect(svc.Write.Edit(
					ctx, db, key, "", setList("targets", stored, added),
				)).Error().To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring("targets.1.message.bindings."+
						mode.Base().Key.String()+": message Command: field mode: "+
						"needs a channel or a default")),
				))
			})
		})

		It("Should skip a disabled target and keep the path of each other target",
			func(ctx SpecContext) {
				gone := uuid.New()
				lost := func(disabled bool) map[string]any {
					t := target(nil)
					t["disabled"] = disabled
					t["message"] = map[string]any{"message": gone}
					return t
				}
				Expect(svc.Write.Prepare(
					ctx, db, uuid.New(), "Pump", msgpack.EncodedJSON{
						"targets": []any{lost(true), lost(false)},
					},
				)).Error().To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(
						"targets.1.message.message: the ICD Pump does not have the "+
							"message",
					),
				))
			},
		)

		DescribeTable("Should refuse a target at the path of the problem",
			func(ctx SpecContext, t func() map[string]any, expected string) {
				Expect(svc.Write.Prepare(
					ctx, db, uuid.New(), "Pump", msgpack.EncodedJSON{
						"targets": []any{t()},
					},
				)).Error().To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(expected),
				))
			},
			Entry("a period of zero",
				func() map[string]any { return target(0) },
				"targets.0.period: must be greater than 0s",
			),
			Entry(
				"a field with two bindings",
				func() map[string]any {
					return target(nil, map[string]any{
						"type":    "channel",
						"field":   valveField.Base().Key,
						"channel": valve,
					})
				},
				"targets.0.message.bindings.1: message Command: field valve has more "+
					"than one binding: validation error",
			),
		)
	})

	Describe("Points", func() {
		DescribeTable("Should return the device for each channel that a read task "+
			"writes",
			func(ctx SpecContext, device *uuid.UUID, id resource.ID) {
				entry := func(disabled bool, ch channel.Key) map[string]any {
					return map[string]any{
						"icd":      ic.Key,
						"disabled": disabled,
						"messages": []any{map[string]any{
							"message": reading.Key,
							"bindings": []any{map[string]any{
								"field": levelField.Base().Key, "channel": ch,
							}},
						}},
					}
				}
				key := MustSucceed(tasks.Create(ctx, svc.Read, msgpack.EncodedJSON{
					"device":  device,
					"entries": []any{entry(false, level), entry(true, valve)},
				}))
				Expect(svc.Read.Points(ctx, db, key)).To(Equal([]config.Point{
					{Channel: level, Device: id},
					{Channel: valve, Device: id, Disabled: true},
				}))
			},
			Entry("on a device", new(plc), server.ResourceID(plc)),
			Entry("on no device", nil, resource.ID{}),
		)

		It("Should return the device for each channel that a write task sends, and "+
			"nothing for a value", func(ctx SpecContext) {
			target := func(disabled bool) map[string]any {
				return map[string]any{
					"icd":      ic.Key,
					"disabled": disabled,
					"message": map[string]any{
						"message": command.Key,
						"bindings": []any{
							map[string]any{
								"type":    "channel",
								"field":   valveField.Base().Key,
								"channel": valve,
							},
							map[string]any{
								"type":  "value",
								"field": unitField.Base().Key,
								"value": map[string]any{"type": "unsigned", "value": 2},
							},
						},
					},
				}
			}
			key := MustSucceed(tasks.Create(ctx, svc.Write, msgpack.EncodedJSON{
				"device":  plc,
				"targets": []any{target(false), target(true)},
			}))
			id := server.ResourceID(plc)
			Expect(svc.Write.Points(ctx, db, key)).To(Equal([]config.Point{
				{Channel: valve, Device: id},
				{Channel: valve, Device: id, Disabled: true},
			}))
		})
	})
})

var _ = Describe("Hooks", func() {
	var (
		statusSvc    *status.Service
		chs          channels
		ic           icd.ICD
		reading      icd.Message
		levelField   icd.BinaryField
		level, valve channel.Key
	)
	BeforeEach(func(ctx SpecContext) {
		chs = channels{}
		statusSvc = MustOpen(status.OpenService(ctx, status.ServiceConfig{DB: db}))
		levelField = binaryField("level", 0, nil)
		reading = icd.Message{
			Key:  uuid.New(),
			Name: "Reading",
			Payload: icd.Payload{Variant: icd.BinaryPayload{
				Fields: []icd.BinaryField{levelField},
			}},
		}
		ic = icd.ICD{
			Name:     "Pump",
			Messages: []icd.Message{reading},
			Framing:  &icd.Framing{Variant: icd.CobsFraming{}},
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return icdSvc.NewWriter(tx).Create(ctx, &ic)
		})).To(Succeed())
		idx := chs.add(telem.TimestampT, 0)
		level = chs.add(telem.Float64T, idx)
		valve = chs.add(telem.Uint8T, idx)
	})

	// open opens a service of the test make, with the hooks that edit sets, and the
	// tasks that store its configs.
	open := func(
		ctx context.Context,
		edit func(*testConfig),
	) (*testService, *tasktestutil.Tasks) {
		GinkgoHelper()
		cfg := newTestConfig(chs)
		edit(&cfg)
		svc := MustOpen(bus.OpenService(ctx, cfg))
		return svc, MustOpen(tasktestutil.OpenTasks(ctx, tasktestutil.TasksConfig{
			DB:     db,
			Status: statusSvc,
			Stores: svc.Stores(),
		}))
	}

	// readConfig returns a config that reads the level of reading, or of field when it
	// is not nil.
	readConfig := func(field *uuid.UUID) msgpack.EncodedJSON {
		key := levelField.Base().Key
		if field != nil {
			key = *field
		}
		return msgpack.EncodedJSON{"entries": []any{map[string]any{
			"icd": ic.Key,
			"messages": []any{map[string]any{
				"message": reading.Key,
				"bindings": []any{map[string]any{
					"field": key, "channel": level,
				}},
			}},
		}}}
	}

	// writeConfig returns a config that sends reading with its level from the valve
	// channel.
	writeConfig := func() msgpack.EncodedJSON {
		return msgpack.EncodedJSON{"targets": []any{map[string]any{
			"icd": ic.Key,
			"message": map[string]any{
				"message": reading.Key,
				"bindings": []any{map[string]any{
					"type": "channel", "field": levelField.Base().Key, "channel": valve,
				}},
			},
		}}}
	}

	// refused is the error of a hook that refuses a config.
	refused := validate.PathedError(validate.Errorf("the make refuses it"), "device")

	It("Should refuse a read config that CheckRead refuses", func(ctx SpecContext) {
		var checked *tcp.ReadConfig
		svc, _ := open(ctx, func(c *testConfig) {
			c.CheckRead = func(
				_ context.Context,
				_ gorp.Snapshot,
				cfg *tcp.ReadConfig,
				_ config.Keep,
			) error {
				checked = cfg
				return refused
			}
		})
		Expect(svc.Read.Prepare(ctx, db, uuid.New(), "Pump", readConfig(nil))).
			Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError("device: the make refuses it"),
		))
		Expect(checked.Entries).To(HaveLen(1))
	})

	It("Should refuse a write config that CheckWrite refuses", func(ctx SpecContext) {
		var checked *tcp.WriteConfig
		svc, _ := open(ctx, func(c *testConfig) {
			c.CheckWrite = func(
				_ context.Context,
				_ gorp.Snapshot,
				cfg *tcp.WriteConfig,
				_ config.Keep,
			) error {
				checked = cfg
				return refused
			}
		})
		Expect(svc.Write.Prepare(ctx, db, uuid.New(), "Pump", writeConfig())).
			Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError("device: the make refuses it"),
		))
		Expect(checked.Targets).To(HaveLen(1))
	})

	It("Should not run CheckRead on a config that the ICD check refuses", func(
		ctx SpecContext,
	) {
		calls := 0
		svc, _ := open(ctx, func(c *testConfig) {
			c.CheckRead = func(
				context.Context,
				gorp.Snapshot,
				*tcp.ReadConfig,
				config.Keep,
			) error {
				calls++
				return nil
			}
		})
		Expect(svc.Read.Prepare(ctx, db, uuid.New(), "Pump", readConfig(&missing))).
			Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("entries.0.messages.0.bindings.0.field")),
		))
		Expect(calls).To(BeZero())
	})

	Describe("A read config that CheckRead refuses after an ICD edit", func() {
		var (
			svc   *bus.Service[tcp.ReadConfig, tcp.WriteConfig, *tcp.ReadConfig, *tcp.WriteConfig]
			tasks *tasktestutil.Tasks
			key   task.Key
		)
		BeforeEach(func(ctx SpecContext) {
			svc, tasks = open(ctx, func(c *testConfig) {
				c.CheckRead = func(
					ctx context.Context,
					snap gorp.Snapshot,
					_ *tcp.ReadConfig,
					keep config.Keep,
				) error {
					var got icd.ICD
					if err := icdSvc.NewRetrieve().
						Where(icd.MatchKeys(ic.Key)).
						Entry(&got).
						Exec(ctx, snap); err != nil {
						return err
					}
					if got.Messages[0].Name != "Stale" ||
						(keep != nil && keep(refused)) {
						return nil
					}
					return refused
				}
			})
			key = MustSucceed(tasks.Create(ctx, svc.Read, readConfig(nil)))
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return icdSvc.NewWriter(tx).Apply(ctx, ic.Key, icd.NewSetAction(
					icd.SetPayload{
						Path:  []string{"messages", reading.Key.String(), "name"},
						Value: "Stale",
					},
				))
			})).To(Succeed())
		})

		It("Should report it on the task status", func(ctx SpecContext) {
			st := taskStatus(ctx, statusSvc, key)
			Expect(st.Variant).To(Equal(status.VariantError))
			Expect(st.Description).To(ContainSubstring(
				"The make refuses it. Change the config, then deploy the task.",
			))
		})

		It("Should accept a save that keeps the refused path", func(ctx SpecContext) {
			MustSucceed2(svc.Read.Edit(ctx, db, key, "", nil))
		})
	})

	It("Should save a read config that CheckReadStart refuses and report it on the "+
		"task status", func(ctx SpecContext) {
		svc, tasks := open(ctx, func(c *testConfig) {
			c.CheckReadStart = func(
				context.Context,
				gorp.Snapshot,
				*tcp.ReadConfig,
			) error {
				return refused
			}
		})
		key := MustSucceed(tasks.Create(ctx, svc.Read, readConfig(nil)))
		Expect(
			svc.Read.Check(ctx, db, key),
		).To(MatchError("device: the make refuses it"))
		st := taskStatus(ctx, statusSvc, key)
		Expect(st.Message).To(Equal("Task cannot start"))
		Expect(st.Description).To(ContainSubstring(
			"The make refuses it. Change the config, then deploy the task.",
		))
	})

	It("Should save a write config that CheckWriteStart refuses and report it on the "+
		"task status", func(ctx SpecContext) {
		svc, tasks := open(ctx, func(c *testConfig) {
			c.CheckWriteStart = func(
				context.Context,
				gorp.Snapshot,
				*tcp.WriteConfig,
			) error {
				return refused
			}
		})
		key := MustSucceed(tasks.Create(ctx, svc.Write, writeConfig()))
		Expect(
			svc.Write.Check(ctx, db, key),
		).To(MatchError("device: the make refuses it"))
		st := taskStatus(ctx, statusSvc, key)
		Expect(st.Message).To(Equal("Task cannot start"))
		Expect(st.Description).To(ContainSubstring(
			"The make refuses it. Change the config, then deploy the task.",
		))
	})

	DescribeTable(
		"Should put what HashDevice writes for the device of a task in its config hash",
		func(ctx SpecContext, storeOf func(svc *testService) config.Store) {
			devices := MustOpen(
				gorp.OpenTable(ctx, gorp.TableConfig[uuid.UUID, *device]{
					DB:   db,
					Name: "test_device",
				}),
			)
			dev := device{Key: uuid.New(), Port: 502}
			set := func() {
				GinkgoHelper()
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return devices.NewCreate().Entry(&dev).Exec(ctx, tx)
				})).To(Succeed())
			}
			set()
			svc, tasks := open(ctx, func(c *testConfig) {
				c.ReadReferences = append(c.ReadReferences, deviceReference(
					func(c *tcp.ReadConfig) *uuid.UUID { return c.Device },
				))
				c.WriteReferences = append(c.WriteReferences, deviceReference(
					func(c *tcp.WriteConfig) *uuid.UUID { return c.Device },
				))
				c.HashDevice = func(
					ctx context.Context,
					snap gorp.Snapshot,
					h *content.Hash,
					key *uuid.UUID,
				) error {
					_, err := devices.HashEntry(ctx, snap, h, key, func(*device) {})
					return err
				}
				c.DeviceTables = []string{"test_device"}
			})
			store := storeOf(svc)
			key := MustSucceed(
				tasks.Create(ctx, store, msgpack.EncodedJSON{"device": dev.Key}),
			)
			before := MustSucceed(store.Hash(ctx, db, key))
			dev.Port = 503
			set()
			Expect(store.Hash(ctx, db, key)).ToNot(Equal(before))
		},
		Entry("read", func(svc *testService) config.Store { return svc.Read }),
		Entry("write", func(svc *testService) config.Store { return svc.Write }),
	)

	Describe("Unframed", func() {
		setFraming := func(ctx context.Context) {
			GinkgoHelper()
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return icdSvc.NewWriter(tx).Apply(ctx, ic.Key, icd.NewSetAction(
					icd.SetPayload{
						Path:  []string{"framing"},
						Value: map[string]any{"type": "slip"},
					},
				))
			})).To(Succeed())
		}

		It("Should keep the hash of a read task when the framing of the ICD changes",
			func(ctx SpecContext) {
				svc, tasks := open(ctx, func(c *testConfig) { c.Unframed = true })
				key := MustSucceed(tasks.Create(ctx, svc.Read, readConfig(nil)))
				before := MustSucceed(svc.Read.Hash(ctx, db, key))
				setFraming(ctx)
				Expect(svc.Read.Hash(ctx, db, key)).To(Equal(before))
			})

		It("Should keep the hash of a write task when the framing of the ICD changes",
			func(ctx SpecContext) {
				svc, tasks := open(ctx, func(c *testConfig) { c.Unframed = true })
				key := MustSucceed(tasks.Create(ctx, svc.Write, writeConfig()))
				before := MustSucceed(svc.Write.Hash(ctx, db, key))
				setFraming(ctx)
				Expect(svc.Write.Hash(ctx, db, key)).To(Equal(before))
			})

		It("Should save two entries that read one message, since no stream joins them",
			func(ctx SpecContext) {
				svc, _ := open(ctx, func(c *testConfig) { c.Unframed = true })
				other := chs.add(telem.Float64T, chs.add(telem.TimestampT, 0))
				second := map[string]any{
					"icd": ic.Key,
					"messages": []any{map[string]any{
						"message": reading.Key,
						"bindings": []any{map[string]any{
							"field": levelField.Base().Key, "channel": other,
						}},
					}},
				}
				entries, ok := readConfig(nil)["entries"].([]any)
				Expect(ok).To(BeTrue())
				MustSucceed(svc.Read.Prepare(
					ctx, db, uuid.New(), "Pump",
					msgpack.EncodedJSON{"entries": append(entries, second)},
				))
			})
	})
})
