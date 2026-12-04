// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package serial_test

import (
	"context"
	"fmt"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/serial"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	tasktestutil "github.com/synnaxlabs/synnax/pkg/service/task/testutil"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/payload"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// binaryField returns an unsigned binary field of one byte at byte start, with
// fallback as its default.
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

var _ = Describe("Service", func() {
	var (
		svc   *serial.Service
		tasks *tasktestutil.Tasks
		// ic holds a Reading message of a level and a Command message of a valve and a
		// unit with a default.
		ic                    icd.ICD
		reading, command      icd.Message
		levelField, unitField icd.BinaryField
		valveField            icd.BinaryField
		level, valve          channel.Channel
	)
	BeforeEach(func(ctx SpecContext) {
		svc = MustOpen(serial.OpenService(ctx, serial.ServiceConfig{
			DB:      db,
			Channel: channelSvc,
			ICD:     icdSvc,
			Status:  statusSvc,
		}))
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
		idx := createChannel(ctx, telem.TimestampT, channel.Channel{})
		level = createChannel(ctx, telem.Float64T, idx)
		valve = createChannel(ctx, telem.Uint8T, idx)
	})

	// apply applies act to the ICD and returns the error of the write.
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

	// remove returns the action that removes the entry with key from the list at path.
	remove := func(key string, path ...string) icd.Action {
		return icd.NewRemoveAction(icd.RemovePayload{Path: path, Key: key})
	}

	// taskStatus returns the status of the task with the given key.
	taskStatus := func(ctx context.Context, key task.Key) task.Status {
		GinkgoHelper()
		var st task.Status
		Expect(statusSvc.NewRetrieve[task.StatusDetails]().
			Where(status.MatchOwners[task.StatusDetails](task.ResourceID(key))).
			Entry(&st).
			Exec(ctx, db)).To(Succeed())
		return st
	}

	Describe("Read", func() {
		// entry returns an entry that reads the level of reading into the level
		// channel, with poll when it is not nil.
		entry := func(poll map[string]any) map[string]any {
			e := map[string]any{
				"icd": ic.Key,
				"messages": []any{map[string]any{
					"message": reading.Key,
					"bindings": []any{map[string]any{
						"field": levelField.Base().Key, "channel": level.Key(),
					}},
				}},
			}
			if poll != nil {
				e["poll"] = poll
			}
			return e
		}

		It("Should save an entry that polls a binary message of its ICD", func(
			ctx SpecContext,
		) {
			key := MustSucceed(tasks.Create(ctx, svc.Read, msgpack.EncodedJSON{
				"entries": []any{entry(map[string]any{"query": "AQ==", "rate": 5})},
			}))
			data := MustSucceed(svc.Read.Read(ctx, db, key))
			Expect(data["entries"]).To(HaveExactElements(SatisfyAll(
				HaveKeyWithValue("icd", ic.Key.String()),
				HaveKeyWithValue("poll", SatisfyAll(
					HaveKeyWithValue("query", "AQ=="),
					HaveKeyWithValue("rate", BeEquivalentTo(5)),
				)),
			)))
		})

		It("Should change the hash when a message that an entry reads changes", func(
			ctx SpecContext,
		) {
			key := MustSucceed(tasks.Create(ctx, svc.Read, msgpack.EncodedJSON{
				"entries": []any{entry(nil)},
			}))
			before := MustSucceed(svc.Read.Hash(ctx, db, key))
			set(ctx, []string{
				"messages", reading.Key.String(),
				"payload", "fields", levelField.Base().Key.String(),
				"start_bit",
			}, 8)
			Expect(svc.Read.Hash(ctx, db, key)).ToNot(Equal(before))
		})

		DescribeTable("Should keep an entry that an ICD edit breaks and report it on "+
			"the task status",
			func(ctx SpecContext, act func() icd.Action, expected string) {
				key := MustSucceed(tasks.Create(ctx, svc.Read, msgpack.EncodedJSON{
					"entries": []any{entry(nil)},
				}))
				Expect(apply(ctx, act())).To(Succeed())
				Expect(MustSucceed(svc.Read.Read(ctx, db, key))["entries"]).
					To(HaveLen(1))
				st := taskStatus(ctx, key)
				Expect(st.Variant).To(Equal(status.VariantError))
				Expect(st.Description).To(ContainSubstring(expected))
			},
			Entry("removing the field that it binds", func() icd.Action {
				return remove(
					levelField.Base().Key.String(),
					"messages", reading.Key.String(), "payload", "fields",
				)
			}, "entries.0.messages.0: binds no fields"),
			Entry("removing the message that it reads", func() icd.Action {
				return remove(reading.Key.String(), "messages")
			}, "entries.0.messages.0.message: message "),
		)

		It("Should decode an entry that a save refuses", func(ctx SpecContext) {
			e := entry(nil)
			gone := uuid.New()
			e["messages"] = []any{map[string]any{"message": gone}}
			data := MustSucceed(MustSucceed(svc.Read.Decode(
				ctx, svc.Read.Version(), msgpack.EncodedJSON{"entries": []any{e}},
			)).Normalize(ctx, db))
			Expect(data["entries"]).To(HaveExactElements(HaveKeyWithValue(
				"messages",
				HaveExactElements(HaveKeyWithValue("message", gone.String())),
			)))
			Expect(svc.Read.Prepare(ctx, db, uuid.New(), "Pump", data)).Error().
				To(MatchError(ContainSubstring(
					"entries.0.messages.0.message: message " + gone.String() +
						" does not exist in ICD Pump",
				)))
		})

		It("Should refuse two entries that write one index channel", func(
			ctx SpecContext,
		) {
			other := entry(nil)
			other["messages"] = []any{map[string]any{
				"message": reading.Key,
				"bindings": []any{map[string]any{
					"field": levelField.Base().Key, "channel": valve.Key(),
				}},
			}}
			Expect(svc.Read.Prepare(ctx, db, uuid.New(), "Pump", msgpack.EncodedJSON{
				"entries": []any{entry(nil), other},
			})).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(fmt.Sprintf(
					"entries.1.messages.0: channel %d is also written by "+
						"entries.0.messages.0",
					level.Index(),
				)),
			))
		})

		It("Should refuse enabling an entry of another format than the other enabled "+
			"entries", func(ctx SpecContext) {
			valueKey := uuid.New()
			line := icd.Message{
				Key:  uuid.New(),
				Name: "Line",
				Payload: icd.Payload{Variant: icd.TextPayload{
					Delimiter: ",",
					Fields: []icd.TextField{{Variant: icd.DelimitedTextField{
						TextBaseField: icd.TextBaseField{BaseField: icd.BaseField{
							Key: valueKey, Name: "value", Scale: 1,
						}},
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
			value := createChannel(
				ctx,
				telem.Float64T,
				createChannel(ctx, telem.TimestampT, channel.Channel{}),
			)
			config := func(disabled bool) msgpack.EncodedJSON {
				return msgpack.EncodedJSON{"entries": []any{entry(nil), map[string]any{
					"icd":      lines.Key,
					"disabled": disabled,
					"messages": []any{map[string]any{
						"message": line.Key,
						"bindings": []any{map[string]any{
							"field": valueKey, "channel": value.Key(),
						}},
					}},
				}}}
			}
			Expect(svc.Read.Prepare(ctx, db, uuid.New(), "Pump", config(true))).
				Error().ToNot(HaveOccurred())
			Expect(svc.Read.Prepare(ctx, db, uuid.New(), "Pump", config(false))).
				Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(
					"entries.1.messages.0.message: messages Reading of ICD Pump "+
						"and Line of ICD Lines have different formats",
				),
			))
		})

		DescribeTable("Should refuse an entry at the path of the problem",
			func(ctx SpecContext, e func() map[string]any, expected string) {
				Expect(svc.Read.Prepare(
					ctx, db, uuid.New(), "Pump", msgpack.EncodedJSON{
						"entries": []any{e()},
					},
				)).Error().To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(expected),
				))
			},
			Entry("a poll with an empty query",
				func() map[string]any {
					return entry(map[string]any{"query": "", "rate": 1})
				},
				"entries.0.poll.query: must be at least 1 bytes long",
			),
			Entry("a poll with no rate",
				func() map[string]any {
					return entry(map[string]any{"query": "AQ==", "rate": 0})
				},
				"entries.0.poll.rate: must be greater than 0",
			),
			Entry("a poll above 1 GHz",
				func() map[string]any {
					return entry(map[string]any{"query": "AQ==", "rate": 2e9})
				},
				"entries.0.poll.rate: must be less than or equal to 1e+09",
			),
			Entry("a binding to a field that the message lacks",
				func() map[string]any {
					e := entry(nil)
					e["messages"] = []any{map[string]any{
						"message": reading.Key,
						"bindings": []any{map[string]any{
							"field": missing, "channel": level.Key(),
						}},
					}}
					return e
				},
				"entries.0.messages.0.bindings.0.field: field "+missing.String()+
					" does not exist in message Reading",
			),
		)
	})

	Describe("Write", func() {
		// target returns a target that sends command with the valve field bound to
		// the valve channel, then each of bindings, and period when it is not nil.
		target := func(period any, bindings ...any) map[string]any {
			t := map[string]any{
				"icd": ic.Key,
				"message": map[string]any{
					"message": command.Key,
					"bindings": append([]any{map[string]any{
						"type":    "channel",
						"field":   valveField.Base().Key,
						"channel": valve.Key(),
					}}, bindings...),
				},
			}
			if period != nil {
				t["period"] = period
			}
			return t
		}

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
			st := taskStatus(ctx, key)
			Expect(st.Variant).To(Equal(status.VariantError))
			Expect(st.Description).To(ContainSubstring("binds no channels"))
		})

		It("Should keep a target whose message an ICD edit removes and report it on "+
			"the task status", func(ctx SpecContext) {
			key := MustSucceed(tasks.Create(ctx, svc.Write, msgpack.EncodedJSON{
				"targets": []any{target(nil)},
			}))
			Expect(apply(ctx, remove(command.Key.String(), "messages"))).To(Succeed())
			Expect(MustSucceed(svc.Write.Read(ctx, db, key))["targets"]).
				To(HaveLen(1))
			st := taskStatus(ctx, key)
			Expect(st.Variant).To(Equal(status.VariantError))
			Expect(st.Description).To(ContainSubstring(
				"targets.0.message: message " + command.Key.String() +
					" does not exist in ICD",
			))
		})

		It("Should report an ICD edit that adds a field with no default on the "+
			"task status", func(ctx SpecContext) {
			key := MustSucceed(tasks.Create(ctx, svc.Write, msgpack.EncodedJSON{
				"targets": []any{target(nil)},
			}))
			Expect(apply(ctx, icd.NewSetAction(icd.SetPayload{
				Path: []string{"messages", command.Key.String(), "payload", "fields"},
				Value: []icd.BinaryField{
					valveField, unitField, binaryField("mode", 2, nil),
				},
			}))).To(Succeed())
			st := taskStatus(ctx, key)
			Expect(st.Variant).To(Equal(status.VariantError))
			Expect(st.Message).To(Equal("Task cannot start"))
			Expect(st.Description).To(ContainSubstring(
				"targets.0.message: message Command: field mode: needs a channel or a default",
			))
		})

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
			Entry("a field with two bindings",
				func() map[string]any {
					return target(nil, map[string]any{
						"type":    "channel",
						"field":   valveField.Base().Key,
						"channel": valve.Key(),
					})
				},
				"targets.0.message: message Command: field valve has more than one "+
					"binding: validation error",
			),
		)
	})
})
