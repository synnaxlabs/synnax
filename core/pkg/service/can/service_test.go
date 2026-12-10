// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package can_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/can"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	tasktestutil "github.com/synnaxlabs/synnax/pkg/service/task/testutil"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/patch"
	"github.com/synnaxlabs/x/payload"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// canMessage returns a message of one byte with a default, matched by id when it is
// not nil.
func canMessage(name string, id *icd.Identifier) icd.Message {
	return icd.Message{
		Key:  uuid.New(),
		Name: name,
		Payload: icd.Payload{Variant: icd.BinaryPayload{
			Identifier: id,
			Fields: []icd.BinaryField{{Variant: icd.UnsignedBinaryField{
				BinaryBaseField: icd.BinaryBaseField{
					BaseField: icd.BaseField{Key: uuid.New(), Name: "value", Scale: 1},
					BitLength: 8,
					ByteOrder: icd.ByteOrderLittleEndian,
				},
				Default: new(payload.Unsigned(0)),
			}}},
		}},
	}
}

// canID returns a CAN identifier of a standard frame with id, a CAN FD frame when fd
// is true.
func canID(id uint32, fd bool) *icd.Identifier {
	return &icd.Identifier{Variant: icd.CANIdentifier{ID: id, Fd: fd}}
}

var _ = Describe("Service", func() {
	var (
		svc   *can.Service
		tasks *tasktestutil.Tasks
		// engine holds Speed (0x100), Torque (a CAN FD frame, 0x101), and Plain (no
		// CAN identifier). body holds Door (0x100) and Window (0x200).
		engine, body                icd.ICD
		speed, torque, plain        icd.Message
		door, window                icd.Message
		classic, fd, listener, port device.Key
		// commands are the command channels that the targets of a write config bind,
		// in order.
		commands []channel.Key
	)

	// createDevice creates a device of the make deviceMake with props and returns its
	// key.
	createDevice := func(
		ctx context.Context,
		name, deviceMake string,
		props msgpack.EncodedJSON,
	) device.Key {
		GinkgoHelper()
		dev := device.Device{
			Key:        uuid.New().String(),
			Name:       name,
			Make:       deviceMake,
			Model:      deviceMake,
			Location:   "can0",
			Rack:       rackSvc.EmbeddedKey,
			Properties: props,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return deviceSvc.NewWriter(tx).Create(ctx, &dev)
		})).To(Succeed())
		return dev.Key
	}

	// createICD creates an ICD named name that holds msgs, and returns it.
	createICD := func(ctx context.Context, name string, msgs ...icd.Message) icd.ICD {
		GinkgoHelper()
		ic := icd.ICD{Name: name, Messages: msgs}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return icdSvc.NewWriter(tx).Create(ctx, &ic)
		})).To(Succeed())
		return ic
	}

	BeforeEach(func(ctx SpecContext) {
		svc = MustOpen(can.OpenService(ctx, can.ServiceConfig{
			DB:      db,
			Channel: channelSvc,
			ICD:     icdSvc,
			Device:  deviceSvc,
			Status:  statusSvc,
		}))
		tasks = MustOpen(tasktestutil.OpenTasks(ctx, tasktestutil.TasksConfig{
			DB:     db,
			Status: statusSvc,
			Rack:   rackSvc,
			Device: deviceSvc,
			Stores: svc.Stores(),
		}))
		speed = canMessage("Speed", canID(0x100, false))
		torque = canMessage("Torque", canID(0x101, true))
		plain = canMessage("Plain", nil)
		door = canMessage("Door", canID(0x100, false))
		window = canMessage("Window", canID(0x200, false))
		engine = createICD(ctx, "Engine", speed, torque, plain)
		body = createICD(ctx, "Body", door, window)
		bus := msgpack.EncodedJSON{"port": "can0", "bitrate": 500000}
		classic = createDevice(ctx, "Bus", can.Make, bus)
		fd = createDevice(ctx, "FD bus", can.Make, msgpack.EncodedJSON{
			"port": "can0", "bitrate": 500000, "fd": map[string]any{
				"data_bitrate": 2000000,
			},
		})
		listener = createDevice(ctx, "Listener", can.Make, msgpack.EncodedJSON{
			"port": "can0", "bitrate": 500000, "listen_only": true,
		})
		port = createDevice(ctx, "Port", "serial", msgpack.EncodedJSON{})
		commands = lo.Times(2, func(int) channel.Key {
			ch := channel.Channel{
				Name:     channeltestutil.UniqueChannelName(),
				DataType: telem.Uint8T,
				Virtual:  true,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).Create(ctx, &ch)
			})).To(Succeed())
			return ch.Key()
		})
	})

	// entry returns a read entry of the messages msgs of ic.
	entry := func(ic icd.ICD, msgs ...icd.Message) map[string]any {
		return map[string]any{
			"icd": ic.Key,
			"messages": lo.Map(msgs, func(m icd.Message, _ int) any {
				return map[string]any{"message": m.Key}
			}),
		}
	}

	// readConfig returns a read config of dev with entries.
	readConfig := func(dev device.Key, entries ...any) msgpack.EncodedJSON {
		return msgpack.EncodedJSON{"device": dev, "entries": entries}
	}

	// writeConfig returns a write config of dev with a target of each of msgs of ic,
	// which sends the value of the message from the command channel of its position.
	writeConfig := func(
		dev device.Key,
		ic icd.ICD,
		msgs ...icd.Message,
	) msgpack.EncodedJSON {
		return msgpack.EncodedJSON{
			"device": dev,
			"targets": lo.Map(msgs, func(m icd.Message, i int) any {
				payload, ok := m.Payload.Variant.(icd.BinaryPayload)
				value := MustBeOk(payload, ok).Fields[0]
				return map[string]any{
					"icd": ic.Key,
					"message": map[string]any{
						"message": m.Key,
						"bindings": []any{map[string]any{
							"type":    "channel",
							"field":   value.Base().Key,
							"channel": commands[i],
						}},
					},
				}
			}),
		}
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

	// setList returns the cursors of a save that sets the list at path of a config to
	// value.
	setList := func(path string, value ...any) []patch.Cursor {
		GinkgoHelper()
		return []patch.Cursor{MustSucceed(patch.Begin(patch.Set{
			Path: []string{"config", path}, Value: value,
		})).Next()}
	}

	// makeSpeedFD edits the ICD Engine so that Speed is a CAN FD frame.
	makeSpeedFD := func(ctx context.Context) {
		GinkgoHelper()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return icdSvc.NewWriter(tx).Apply(ctx, engine.Key, icd.NewSetAction(
				icd.SetPayload{
					Path: []string{
						"messages", speed.Key.String(), "payload", "identifier",
					},
					Value: map[string]any{"type": "can", "id": 0x100, "fd": true},
				},
			))
		})).To(Succeed())
	}

	It("Should store the configs of CAN read and write tasks", func() {
		Expect(svc.Read.Type()).To(Equal("can_read"))
		Expect(svc.Write.Type()).To(Equal("can_write"))
		Expect(svc.Stores()).To(HaveExactElements(svc.Read, svc.Write))
	})

	It("Should reference the device and the ICDs of each config", func() {
		Expect(db.References("device")).To(ContainElements(
			HaveField("ID", gorp.ReferenceID{Table: "can_read_config", Name: "device"}),
			HaveField(
				"ID",
				gorp.ReferenceID{Table: "can_write_config", Name: "device"},
			),
		))
		Expect(db.References("icd")).To(ContainElements(
			HaveField("ID", gorp.ReferenceID{
				Table: "can_read_config", Name: "entries.icd",
			}),
			HaveField("ID", gorp.ReferenceID{
				Table: "can_write_config", Name: "targets.icd",
			}),
		))
	})

	Describe("Read", func() {
		It("Should save classic and CAN FD messages of several ICDs on a CAN FD "+
			"device", func(ctx SpecContext) {
			key := MustSucceed(tasks.Create(ctx, svc.Read, readConfig(
				fd, entry(engine, speed, torque), entry(body, window),
			)))
			Expect(MustSucceed(svc.Read.Read(ctx, db, key))["entries"]).To(HaveLen(2))
		})

		It("Should skip a disabled entry", func(ctx SpecContext) {
			disabled := entry(engine, plain)
			disabled["disabled"] = true
			disabled["poll"] = map[string]any{"query": "AQ==", "rate": 5}
			MustSucceed(tasks.Create(ctx, svc.Read, readConfig(
				classic, entry(engine, speed), disabled,
			)))
		})

		DescribeTable("Should refuse a config", func(
			ctx SpecContext,
			config func() msgpack.EncodedJSON,
			expected string,
		) {
			Expect(svc.Read.Prepare(ctx, db, uuid.New(), "Engine", config())).
				Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(expected),
			))
		},
			Entry("that polls the device", func() msgpack.EncodedJSON {
				e := entry(engine, speed)
				e["poll"] = map[string]any{"query": "AQ==", "rate": 5}
				return readConfig(classic, e)
			}, "entries.0.poll: a CAN device sends frames on its own, so remove the "+
				"poll"),
			Entry("that reads a CAN FD message on a device with no CAN FD",
				func() msgpack.EncodedJSON {
					return readConfig(classic, entry(engine, torque))
				}, "entries.0.messages.0.message: message Torque of ICD Engine is a "+
					"CAN FD frame, but device Bus has no CAN FD"),
			Entry("that reads two messages of one CAN ID",
				func() msgpack.EncodedJSON {
					return readConfig(classic, entry(engine, speed), entry(body, door))
				}, "entries.1.messages.0.message: message Door of ICD Body matches "+
					"the same CAN ID 0x100 as message Speed of ICD Engine, so the task "+
					"cannot tell their frames apart"),
			Entry("of a device of another make", func() msgpack.EncodedJSON {
				return readConfig(port, entry(engine, speed))
			}, "device: device Port has the make serial, not can"),
		)

		It("Should save a message with no CAN identifier and report on the task "+
			"status that the task cannot start", func(ctx SpecContext) {
			bound := entry(engine)
			bound["messages"] = lo.Map(
				[]icd.Message{speed, plain},
				func(m icd.Message, i int) any {
					payload, ok := m.Payload.Variant.(icd.BinaryPayload)
					return map[string]any{
						"message": m.Key,
						"bindings": []any{map[string]any{
							"field":   MustBeOk(payload, ok).Fields[0].Base().Key,
							"channel": commands[i],
						}},
					}
				},
			)
			key := MustSucceed(tasks.Create(ctx, svc.Read, readConfig(classic, bound)))
			Expect(MustSucceed(svc.Read.Read(ctx, db, key))["entries"]).To(HaveLen(1))
			st := taskStatus(ctx, key)
			Expect(st.Variant).To(Equal(status.VariantError))
			Expect(st.Message).To(Equal("Task cannot start"))
			Expect(st.Description).To(ContainSubstring(
				"Message Plain of ICD Engine has no CAN identifier. Change the config, " +
					"then deploy the task.",
			))
		})

		// keyedEntry returns the entry of the messages msgs of ic under key, so that a
		// save meets the same entry.
		keyedEntry := func(key string, ic icd.ICD, msgs ...icd.Message) map[string]any {
			e := entry(ic, msgs...)
			e["key"] = key
			return e
		}

		Describe(
			"After an ICD edit makes a message a CAN FD frame on a device with no "+
				"CAN FD",
			func() {
				var key task.Key
				BeforeEach(func(ctx SpecContext) {
					key = MustSucceed(tasks.Create(ctx, svc.Read, readConfig(
						classic, keyedEntry("engine", engine, speed),
					)))
					makeSpeedFD(ctx)
				})

				It(
					"Should report the problem on the task status",
					func(ctx SpecContext) {
						st := taskStatus(ctx, key)
						Expect(st.Variant).To(Equal(status.VariantError))
						Expect(st.Description).To(ContainSubstring(
							"Message Speed of ICD Engine is a CAN FD frame, but device Bus has " +
								"no CAN FD",
						))
					},
				)

				It(
					"Should accept a save that keeps the problem",
					func(ctx SpecContext) {
						MustSucceed2(svc.Read.Edit(ctx, db, key, "", setList(
							"entries",
							keyedEntry("engine", engine, speed),
							entry(body, window),
						)))
					},
				)

				It("Should refuse a save that reads another CAN FD message", func(
					ctx SpecContext,
				) {
					Expect(svc.Read.Edit(ctx, db, key, "", setList(
						"entries", keyedEntry("engine", engine, speed, torque),
					))).Error().To(SatisfyAll(
						MatchError(validate.ErrValidation),
						MatchError(ContainSubstring(
							"entries.0.messages.1.message: message Torque of ICD Engine is "+
								"a CAN FD frame, but device Bus has no CAN FD",
						)),
					))
				})
			},
		)

		Describe("After an ICD edit gives two messages one CAN ID", func() {
			var (
				key     task.Key
				gearbox icd.ICD
				gear    icd.Message
			)
			BeforeEach(func(ctx SpecContext) {
				gear = canMessage("Gear", canID(0x300, false))
				gearbox = createICD(ctx, "Gearbox", gear)
				key = MustSucceed(tasks.Create(ctx, svc.Read, readConfig(
					classic,
					keyedEntry("engine", engine, speed),
					keyedEntry("gearbox", gearbox, gear),
				)))
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return icdSvc.NewWriter(tx).
						Apply(ctx, gearbox.Key, icd.NewSetAction(
							icd.SetPayload{
								Path: []string{
									"messages",
									gear.Key.String(),
									"payload",
									"identifier",
								},
								Value: map[string]any{"type": "can", "id": 0x100},
							},
						))
				})).To(Succeed())
			})

			It("Should accept a save that keeps the problem", func(ctx SpecContext) {
				MustSucceed2(svc.Read.Edit(ctx, db, key, "", nil))
			})

			It("Should refuse a save that reads another message of the CAN ID", func(
				ctx SpecContext,
			) {
				Expect(svc.Read.Edit(ctx, db, key, "", setList(
					"entries",
					keyedEntry("engine", engine, speed),
					keyedEntry("gearbox", gearbox, gear),
					keyedEntry("body", body, door),
				))).Error().To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(
						"entries.2.messages.0.message: message Door of ICD Body matches "+
							"the same CAN ID 0x100 as message Speed of ICD Engine",
					)),
				))
			})
		})

		It("Should keep the hash when the framing of the ICD changes", func(
			ctx SpecContext,
		) {
			key := MustSucceed(tasks.Create(ctx, svc.Read, readConfig(
				classic, entry(engine, speed),
			)))
			before := MustSucceed(svc.Read.Hash(ctx, db, key))
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return icdSvc.NewWriter(tx).Apply(ctx, engine.Key, icd.NewSetAction(
					icd.SetPayload{
						Path:  []string{"framing"},
						Value: map[string]any{"type": "slip"},
					},
				))
			})).To(Succeed())
			Expect(svc.Read.Hash(ctx, db, key)).To(Equal(before))
		})
	})

	Describe("Write", func() {
		It("Should save classic and CAN FD messages on a CAN FD device", func(
			ctx SpecContext,
		) {
			key := MustSucceed(tasks.Create(
				ctx, svc.Write, writeConfig(fd, engine, speed, torque),
			))
			Expect(MustSucceed(svc.Write.Read(ctx, db, key))["targets"]).To(HaveLen(2))
		})

		It("Should save a message with no CAN identifier and report on the task "+
			"status that the task cannot start", func(ctx SpecContext) {
			key := MustSucceed(tasks.Create(
				ctx, svc.Write, writeConfig(classic, engine, speed, plain),
			))
			Expect(MustSucceed(svc.Write.Read(ctx, db, key))["targets"]).To(HaveLen(2))
			st := taskStatus(ctx, key)
			Expect(st.Variant).To(Equal(status.VariantError))
			Expect(st.Message).To(Equal("Task cannot start"))
			Expect(st.Description).To(ContainSubstring(
				"Message Plain of ICD Engine has no CAN identifier. Change the config, " +
					"then deploy the task.",
			))
		})

		Describe(
			"After an ICD edit makes a message a CAN FD frame on a device with no "+
				"CAN FD",
			func() {
				var key task.Key
				// targets returns the targets of a write config of msgs of Engine on
				// Bus.
				targets := func(msgs ...icd.Message) []any {
					GinkgoHelper()
					t, ok := writeConfig(classic, engine, msgs...)["targets"].([]any)
					return MustBeOk(t, ok)
				}
				BeforeEach(func(ctx SpecContext) {
					key = MustSucceed(tasks.Create(
						ctx, svc.Write, writeConfig(classic, engine, speed),
					))
					makeSpeedFD(ctx)
				})

				It(
					"Should accept a save that keeps the problem",
					func(ctx SpecContext) {
						t, ok := targets(speed)[0].(map[string]any)
						MustBeOk(t, ok)["period"] = 100 * telem.Millisecond
						MustSucceed2(
							svc.Write.Edit(ctx, db, key, "", setList("targets", t)),
						)
					},
				)

				It("Should refuse a save that sends another CAN FD message", func(
					ctx SpecContext,
				) {
					Expect(svc.Write.Edit(ctx, db, key, "", setList(
						"targets", targets(speed, torque)...,
					))).Error().To(SatisfyAll(
						MatchError(validate.ErrValidation),
						MatchError(ContainSubstring(
							"targets.1.message.message: message Torque of ICD Engine is a "+
								"CAN FD frame, but device Bus has no CAN FD",
						)),
					))
				})
			},
		)

		DescribeTable("Should refuse a config", func(
			ctx SpecContext,
			config func() msgpack.EncodedJSON,
			expected string,
		) {
			Expect(svc.Write.Prepare(ctx, db, uuid.New(), "Engine", config())).
				Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(expected),
			))
		},
			Entry("of a listen-only device", func() msgpack.EncodedJSON {
				return writeConfig(listener, engine, speed)
			}, "device: device Listener is listen-only, so a write task cannot send "+
				"on it"),
			Entry("that sends a CAN FD message on a device with no CAN FD",
				func() msgpack.EncodedJSON {
					return writeConfig(classic, engine, torque)
				}, "targets.0.message.message: message Torque of ICD Engine is a "+
					"CAN FD frame, but device Bus has no CAN FD"),
			Entry("of a device of another make", func() msgpack.EncodedJSON {
				return writeConfig(port, engine, speed)
			}, "device: device Port has the make serial, not can"),
		)
	})
})
