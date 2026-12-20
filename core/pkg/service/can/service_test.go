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
	"strconv"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	bustestutil "github.com/synnaxlabs/synnax/pkg/service/bus/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/can"
	canbus "github.com/synnaxlabs/synnax/pkg/service/can/bus"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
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
	return &icd.Identifier{Variant: icd.CANIdentifier{
		ID:        id,
		Fd:        fd,
		Transport: icd.Transport{Variant: icd.FrameTransport{}},
	}}
}

// multiFrameID returns a CAN identifier of an extended frame with id, whose message
// crosses the bus by transport.
func multiFrameID(id uint32, transport icd.TransportVariant) *icd.Identifier {
	return &icd.Identifier{Variant: icd.CANIdentifier{
		ID:        id,
		Extended:  true,
		Transport: icd.Transport{Variant: transport},
	}}
}

var _ = Describe("Service", func() {
	var (
		svc   *can.Service
		tasks *tasktestutil.Tasks
		// engine holds Speed (0x100), Torque (a CAN FD frame, 0x101), and Plain (no
		// CAN identifier). body holds Door (0x100) and Window (0x200). vessel holds
		// Faults (a J1939 message) and Position (an NMEA 2000 fast packet).
		engine, body, vessel  icd.ICD
		speed, torque, plain  icd.Message
		door, window          icd.Message
		faults, position      icd.Message
		classic, fd, listener canbus.Key
		// commands are the command channels that the targets of a write config bind,
		// in order.
		commands []channel.Key
	)

	// createBus creates b on the embedded rack under the name name, and returns its
	// key.
	createBus := func(ctx context.Context, name string, b canbus.Bus) canbus.Key {
		GinkgoHelper()
		b.Name = name
		b.Rack = services.Rack.EmbeddedKey
		b.Adapter = canbus.Adapter{Variant: canbus.SocketcanAdapter{Interface: "can0"}}
		b.Bitrate = 500000
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Buses.NewWriter(tx).Create(ctx, &b)
		})).To(Succeed())
		return b.Key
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
			Status:  statusSvc,
		}))
		tasks = MustOpen(tasktestutil.OpenTasks(ctx, tasktestutil.TasksConfig{
			DB:     db,
			Status: statusSvc,
			Rack:   services.Rack,
			Stores: svc.Stores(),
		}))
		speed = canMessage("Speed", canID(0x100, false))
		torque = canMessage("Torque", canID(0x101, true))
		plain = canMessage("Plain", nil)
		door = canMessage("Door", canID(0x100, false))
		window = canMessage("Window", canID(0x200, false))
		faults = canMessage("Faults", multiFrameID(0x18FECA00, icd.J1939Transport{}))
		position = canMessage(
			"Position",
			multiFrameID(0x0DF80500, icd.FastPacketTransport{}),
		)
		engine = createICD(ctx, "Engine", speed, torque, plain)
		body = createICD(ctx, "Body", door, window)
		vessel = createICD(ctx, "Vessel", faults, position)
		classic = createBus(ctx, "Bus", canbus.Bus{})
		fd = createBus(ctx, "FD bus", canbus.Bus{Fd: &canbus.FD{DataBitrate: 2000000}})
		listener = createBus(ctx, "Listener", canbus.Bus{ListenOnly: true})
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

	// polled returns an entry of Speed that sends a request of each of frames, which
	// hold the fields of a frame request that are not their defaults.
	polled := func(frames ...map[string]any) map[string]any {
		e := entry(engine, speed)
		e["key"] = "polled"
		e["requests"] = lo.Map(frames, func(f map[string]any, i int) any {
			return lo.Assign(
				map[string]any{
					"key":  strconv.Itoa(i),
					"type": "frame",
					"id":   0x7DF,
					"data": []byte{2, 1, 12},
				},
				f,
			)
		})
		return e
	}

	// readConfig returns a read config of dev with entries.
	readConfig := func(dev canbus.Key, entries ...any) msgpack.EncodedJSON {
		return msgpack.EncodedJSON{"device": dev, "entries": entries}
	}

	// writeConfig returns a write config of dev with a target of each of msgs of ic,
	// which sends the value of the message from the command channel of its position.
	writeConfig := func(
		dev canbus.Key,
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

	// setBus edits the bus of key so that the value at path is value.
	setBus := func(ctx context.Context, key canbus.Key, value any, path ...string) {
		GinkgoHelper()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Buses.NewWriter(tx).Apply(ctx, key, canbus.NewSetAction(
				canbus.SetPayload{Path: path, Value: value},
			))
		})).To(Succeed())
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

	It("Should store the configs of CAN read, write, and scan tasks", func() {
		Expect(svc.Read.Type()).To(Equal("can_read"))
		Expect(svc.Write.Type()).To(Equal("can_write"))
		Expect(svc.Scan.Type()).To(Equal("can_scan"))
		Expect(svc.Stores()).To(HaveExactElements(svc.Read, svc.Write, svc.Scan))
	})

	It("Should reference the bus and the ICDs of each config", func() {
		Expect(db.References("can_bus")).To(ContainElements(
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

		It("Should save J1939 messages and fast packets", func(ctx SpecContext) {
			MustSucceed(tasks.Create(ctx, svc.Read, readConfig(
				classic, entry(vessel, faults, position),
			)))
		})

		It("Should skip a disabled entry", func(ctx SpecContext) {
			disabled := entry(engine, plain)
			disabled["disabled"] = true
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
			Entry("that reads a CAN FD message on a device with no CAN FD",
				func() msgpack.EncodedJSON {
					return readConfig(classic, entry(engine, torque))
				}, "entries.0.messages.0.message: message Torque of ICD Engine is a "+
					"CAN FD frame, but CAN bus Bus has no CAN FD"),
			Entry("that reads two messages of one CAN ID",
				func() msgpack.EncodedJSON {
					return readConfig(classic, entry(engine, speed), entry(body, door))
				}, "entries.1.messages.0.message: message Door of ICD Body matches "+
					"the same CAN ID 0x100 as message Speed of ICD Engine, so the task "+
					"cannot tell their frames apart"),
			Entry("that sends a request on a listen-only bus",
				func() msgpack.EncodedJSON {
					return readConfig(listener, polled(nil))
				}, "device: CAN bus Listener is listen-only, so a read task cannot "+
					"send requests on it"),
			Entry("with a request whose ID is past 11 bits",
				func() msgpack.EncodedJSON {
					return readConfig(classic, polled(map[string]any{"id": 0x800}))
				}, "entries.0.requests.0.id: CAN ID 0x800 exceeds 0x7FF, the maximum "+
					"standard ID"),
			Entry("with a request whose ID is past 29 bits",
				func() msgpack.EncodedJSON {
					return readConfig(classic, polled(nil, map[string]any{
						"id": 0x20000000, "extended": true,
					}))
				}, "entries.0.requests.1.id: CAN ID 0x20000000 exceeds 0x1FFFFFFF, "+
					"the maximum extended ID"),
			Entry("with a request that switches bitrates without CAN FD",
				func() msgpack.EncodedJSON {
					return readConfig(fd, polled(map[string]any{
						"bitrate_switched": true,
					}))
				}, "entries.0.requests.0.bitrate_switched: only a CAN FD frame can "+
					"switch bitrates"),
			Entry("with a CAN FD request on a bus with no CAN FD",
				func() msgpack.EncodedJSON {
					return readConfig(classic, polled(map[string]any{"fd": true}))
				}, "entries.0.requests.0.fd: the request is a CAN FD frame, but CAN "+
					"bus Bus has no CAN FD"),
			Entry("with a request of more bytes than a classic frame holds",
				func() msgpack.EncodedJSON {
					return readConfig(fd, polled(map[string]any{
						"data": make([]byte, 9),
					}))
				}, "entries.0.requests.0.data: a classic CAN frame holds at most 8 "+
					"bytes, not 9"),
			Entry("with a CAN FD request of a length between two of CAN FD",
				func() msgpack.EncodedJSON {
					return readConfig(fd, polled(map[string]any{
						"fd": true, "data": make([]byte, 33),
					}))
				}, "entries.0.requests.0.data: no CAN FD frame holds exactly 33 bytes, "+
					"so send 48"),
			Entry("with a CAN FD request of more bytes than a CAN FD frame holds",
				func() msgpack.EncodedJSON {
					return readConfig(fd, polled(map[string]any{
						"fd": true, "data": make([]byte, 65),
					}))
				}, "entries.0.requests.0.data: a CAN FD frame holds at most 64 bytes, "+
					"not 65"),
		)

		It("Should save requests with the largest ID and data of each kind of frame",
			func(ctx SpecContext) {
				key := MustSucceed(tasks.Create(ctx, svc.Read, readConfig(fd, polled(
					map[string]any{"id": 0x7FF, "data": make([]byte, 8)},
					map[string]any{"id": 0x1FFFFFFF, "extended": true},
					map[string]any{
						"fd": true, "bitrate_switched": true, "data": make([]byte, 64),
					},
				))))
				Expect(MustSucceed(svc.Read.Read(ctx, db, key))["entries"]).
					To(HaveExactElements(HaveKeyWithValue("requests", HaveLen(3))))
			})

		It("Should skip the requests of a disabled entry", func(ctx SpecContext) {
			disabled := polled(map[string]any{"id": 0x800})
			disabled["disabled"] = true
			MustSucceed(tasks.Create(ctx, svc.Read, readConfig(listener, disabled)))
		})

		Describe("After an edit keeps the bus from sending a request", func() {
			It("Should report the problem on the task status, and accept a save that "+
				"keeps it", func(ctx SpecContext) {
				key := MustSucceed(tasks.Create(
					ctx, svc.Read, readConfig(classic, polled(nil)),
				))
				setBus(ctx, classic, true, "listen_only")
				st := taskStatus(ctx, key)
				Expect(st.Variant).To(Equal(status.VariantError))
				Expect(st.Description).To(ContainSubstring(
					"CAN bus Bus is listen-only, so a read task cannot send requests " +
						"on it",
				))
				MustSucceed2(svc.Read.Edit(ctx, db, key, "", setList(
					"entries", polled(nil), entry(body, window),
				)))
			})

			It("Should refuse a save that adds another CAN FD request to a bus that "+
				"lost CAN FD", func(ctx SpecContext) {
				request := map[string]any{"fd": true}
				key := MustSucceed(tasks.Create(
					ctx, svc.Read, readConfig(fd, polled(request)),
				))
				setBus(ctx, fd, nil, "fd")
				Expect(taskStatus(ctx, key).Description).To(ContainSubstring(
					"The request is a CAN FD frame, but CAN bus FD bus has no CAN FD",
				))
				MustSucceed2(svc.Read.Edit(ctx, db, key, "", setList(
					"entries", polled(request, nil),
				)))
				Expect(svc.Read.Edit(ctx, db, key, "", setList(
					"entries", polled(request, nil, request),
				))).Error().To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(
						"entries.0.requests.2.fd: the request is a CAN FD frame",
					)),
				))
			})
		})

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

		It("Should drop the binding of a field that an ICD edit removes", func(
			ctx SpecContext,
		) {
			payload, ok := speed.Payload.Variant.(icd.BinaryPayload)
			value := MustBeOk(payload, ok).Fields[0].Base().Key
			bound := entry(engine)
			bound["messages"] = []any{
				map[string]any{
					"message": speed.Key,
					"bindings": []any{
						map[string]any{"field": value, "channel": commands[0]},
					},
				},
			}
			key := MustSucceed(tasks.Create(ctx, svc.Read, readConfig(classic, bound)))
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return icdSvc.NewWriter(tx).Apply(ctx, engine.Key, icd.NewRemoveAction(
					icd.RemovePayload{
						Path: []string{
							"messages", speed.Key.String(), "payload", "fields",
						},
						Key: value.String(),
					},
				))
			})).To(Succeed())
			Expect(MustSucceed(svc.Read.Read(ctx, db, key))["entries"]).
				To(HaveExactElements(HaveKeyWithValue(
					"messages",
					HaveExactElements(HaveKeyWithValue("bindings", BeEmpty())),
				)))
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
							"Message Speed of ICD Engine is a CAN FD frame, but CAN bus Bus has " +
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
								"a CAN FD frame, but CAN bus Bus has no CAN FD",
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

	It(
		"Should hash the config of a task whose bus does not exist",
		func(ctx SpecContext) {
			cfg := can.ReadConfig{Device: new(uuid.New())}
			cfg.SetKey(uuid.New())
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return gorp.WrapWriter[uuid.UUID, *can.ReadConfig](tx).Set(ctx, &cfg)
			})).To(Succeed())
			Expect(MustSucceed(svc.Read.Hash(ctx, db, cfg.GorpKey()))).ToNot(BeEmpty())
		},
	)

	It(
		"Should report a task that no longer fits its bus after an edit to the bus",
		func(
			ctx SpecContext,
		) {
			key := MustSucceed(tasks.Create(
				ctx, svc.Write, writeConfig(classic, engine, speed),
			))
			setBus(ctx, classic, true, "listen_only")
			st := taskStatus(ctx, key)
			Expect(st.Variant).To(Equal(status.VariantError))
			Expect(st.Message).To(Equal("Task cannot start"))
			Expect(st.Description).To(ContainSubstring("CAN bus Bus is listen-only"))
			setBus(ctx, classic, false, "listen_only")
			Expect(taskStatus(ctx, key).Variant).ToNot(Equal(status.VariantError))
		},
	)

	It("Should refuse to delete a bus that a task uses", func(ctx SpecContext) {
		MustSucceed(
			tasks.Create(ctx, svc.Read, readConfig(classic, entry(engine, speed))),
		)
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Buses.NewWriter(tx).Delete(ctx, classic)
		})).To(MatchError(ContainSubstring("references it through device")))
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
								"CAN FD frame, but CAN bus Bus has no CAN FD",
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
			Entry("of a listen-only bus", func() msgpack.EncodedJSON {
				return writeConfig(listener, engine, speed)
			}, "device: CAN bus Listener is listen-only, so a write task cannot send "+
				"on it"),
			Entry("that sends a CAN FD message on a device with no CAN FD",
				func() msgpack.EncodedJSON {
					return writeConfig(classic, engine, torque)
				}, "targets.0.message.message: message Torque of ICD Engine is a "+
					"CAN FD frame, but CAN bus Bus has no CAN FD"),
			Entry("that sends a J1939 message", func() msgpack.EncodedJSON {
				return writeConfig(classic, vessel, faults)
			}, "targets.0.message.message: message Faults of ICD Vessel is a J1939 "+
				"message, but a CAN write task sends only messages of one frame"),
			Entry("that sends a fast packet", func() msgpack.EncodedJSON {
				return writeConfig(classic, vessel, position)
			}, "targets.0.message.message: message Position of ICD Vessel is an NMEA "+
				"2000 fast packet, but a CAN write task sends only messages of one "+
				"frame"),
		)
	})
})

var _ = bustestutil.DescribeDeviceEdits(
	func(ctx context.Context) bustestutil.Devices {
		svc := MustOpen(can.OpenService(ctx, can.ServiceConfig{
			DB:      services.DB,
			Channel: services.Channel,
			ICD:     services.ICD,
			Status:  services.Status,
		}))
		return bustestutil.Devices{
			Services: services,
			Stores:   []config.Store{svc.Read, svc.Write},
			Create: func(
				ctx context.Context,
				tx gorp.Tx,
				key uuid.UUID,
				rack rack.Key,
			) error {
				d := canbus.Bus{
					Key:  key,
					Rack: rack,
					Name: "Bus",
					Adapter: canbus.Adapter{
						Variant: canbus.SocketcanAdapter{Interface: "can0"},
					},
					Bitrate: 500000,
				}
				return svc.Buses.NewWriter(tx).Create(ctx, &d)
			},
			Set: func(
				ctx context.Context,
				tx gorp.Tx,
				key uuid.UUID,
				set patch.Set,
			) error {
				act := canbus.NewSetAction(canbus.SetPayload(set))
				return svc.Buses.NewWriter(tx).Apply(ctx, key, act)
			},
		}
	},
	patch.Set{Path: []string{"bitrate"}, Value: 1000000},
)
