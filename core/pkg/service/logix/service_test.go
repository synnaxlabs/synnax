// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package logix_test

import (
	"context"
	"encoding/json/v2"
	"slices"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role"
	bustestutil "github.com/synnaxlabs/synnax/pkg/service/bus/testutil"
	svcchannel "github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/logix"
	"github.com/synnaxlabs/synnax/pkg/service/logix/controller"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/scale"
	scaletestutil "github.com/synnaxlabs/synnax/pkg/service/scale/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	tasktestutil "github.com/synnaxlabs/synnax/pkg/service/task/testutil"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/net"
	"github.com/synnaxlabs/x/patch"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// openRack opens a rack service whose embedded rack runs Logix.
func openRack(ctx context.Context, statusSvc *status.Service) *rack.Service {
	GinkgoHelper()
	roles := MustOpen(role.OpenService(ctx, role.ServiceConfig{DB: db}))
	racks := MustOpen(rack.OpenService(ctx, rack.ServiceConfig{
		DB:         db,
		HostKey:    node.Identity.HostKey,
		Status:     statusSvc,
		DriverRole: MustSucceed(racktestutil.CreateDriverRole(ctx, db, roles)),
		// No Driver reports for the rack, so a check would overwrite statuses.
		HealthCheckInterval: telem.Hour,
	}))
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return racks.NewWriter(tx).Apply(
			ctx,
			racks.EmbeddedKey,
			rack.NewSetAction(rack.SetPayload{
				Path:  []string{"integrations"},
				Value: []rack.Integration{rack.IntegrationLogix},
			}),
		)
	})).To(Succeed())
	return racks
}

var _ = Describe("Service", func() {
	var (
		svc        *logix.Service
		scales     *scale.Service
		channelSvc *svcchannel.Service
		tasks      *tasktestutil.Tasks
		racks      *rack.Service
	)
	BeforeEach(func(ctx SpecContext) {
		statusSvc := MustOpen(status.OpenService(ctx, status.ServiceConfig{DB: db}))
		groupSvc := channeltestutil.OpenGroups(ctx, db)
		racks = openRack(ctx, statusSvc)
		channelSvc = MustOpen(svcchannel.OpenService(ctx, svcchannel.ServiceConfig{
			Channel: node.Channel,
			TS:      node.Storage.TS,
			Framer:  node.Framer,
			DB:      db,
			HostKey: node.Identity.HostKey,
			Status:  statusSvc,
			Group:   groupSvc,
		}))
		scales = MustOpen(scale.OpenService(ctx, scale.ServiceConfig{DB: db}))
		svc = MustOpen(logix.OpenService(ctx, logix.ServiceConfig{
			DB:      db,
			Status:  statusSvc,
			Rack:    racks,
			Scale:   scales,
			Channel: channelSvc,
		}))
		tasks = MustOpen(tasktestutil.OpenTasks(ctx, tasktestutil.TasksConfig{
			DB:     db,
			Status: statusSvc,
			Rack:   racks,
			Stores: svc.Stores(),
		}))
	})

	Describe("OpenService", func() {
		DescribeTable("Should reject a config missing a required field",
			func(ctx SpecContext, field string) {
				Expect(logix.OpenService(ctx, logix.ServiceConfig{})).Error().
					To(MatchError(ContainSubstring(field + ": must be non-nil")))
			},
			Entry("db", "db"),
			Entry("status", "status"),
			Entry("rack", "rack"),
			Entry("scale", "scale"),
			Entry("channel", "channel"),
		)
	})

	It("Should change the config hash with the scale of an enabled channel", func(
		ctx SpecContext,
	) {
		key := MustSucceed(scaletestutil.Create(ctx, db, scales, ""))
		create := func(ctx context.Context, disabled bool) task.Key {
			GinkgoHelper()
			return MustSucceed(tasks.Create(ctx, svc.Read, msgpack.EncodedJSON{
				"channels": []any{map[string]any{
					"key": "a", "tag": "Pressure", "data_type": "float32",
					"scale":    key,
					"disabled": disabled,
				}},
			}))
		}
		used, unused := create(ctx, false), create(ctx, true)
		before := MustSucceed(svc.Read.Hash(ctx, db, used))
		beforeUnused := MustSucceed(svc.Read.Hash(ctx, db, unused))
		Expect(scaletestutil.Set(ctx, db, scales, key, 250, "curve", "slope")).
			To(Succeed())
		Expect(svc.Read.Hash(ctx, db, used)).ToNot(Equal(before))
		Expect(svc.Read.Hash(ctx, db, unused)).To(Equal(beforeUnused))
	})

	Describe("Stores", func() {
		It("Should expose one store per Logix task type", func() {
			stores := svc.Stores()
			types := make([]string, len(stores))
			for i, s := range stores {
				types[i] = s.Type()
			}
			Expect(types).To(ConsistOf("logix_read", "logix_write", "logix_scan"))
		})
	})

	Describe("Write", func() {
		It("Should store a decoded read config under the given key", func(
			ctx SpecContext,
		) {
			c := controller.Controller{
				Rack:    racks.EmbeddedKey,
				Name:    uuid.New().String(),
				Address: net.Address{Host: "localhost"},
				Path:    "1,0",
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Controllers.NewWriter(tx).Create(ctx, &c)
			})).To(Succeed())
			ch := MustSucceed(channeltestutil.CreateVirtual(ctx, db, channelSvc, 1))[0]
			key := MustSucceed(tasks.Create(ctx, svc.Read, msgpack.EncodedJSON{
				"device":      c.Key.String(),
				"sample_rate": 25,
				"channels": []any{map[string]any{
					"key":     "chan-1",
					"tag":     "Program:Main.Pump.Speed",
					"channel": ch,
				}},
			}))
			data := MustSucceed(svc.Read.Read(ctx, db, key))
			Expect(data["key"]).To(Equal(key.String()))
			Expect(data["device"]).To(Equal(c.Key.String()))
			Expect(data["sample_rate"]).To(BeNumerically("==", 25))
			Expect(data["channels"]).To(HaveExactElements(
				HaveKeyWithValue("tag", "Program:Main.Pump.Speed"),
			))
		})

		It("Should apply read config schema defaults to absent fields", func(
			ctx SpecContext,
		) {
			key := MustSucceed(tasks.Create(ctx, svc.Read, msgpack.EncodedJSON{
				"channels": []any{map[string]any{"key": "chan-1"}},
			}))
			data := MustSucceed(svc.Read.Read(ctx, db, key))
			Expect(data["sample_rate"]).To(BeNumerically("==", 10))
			Expect(data["stream_rate"]).To(BeNumerically("==", 5))
			Expect(data["nan_fill_enabled"]).To(BeFalse())
			Expect(data["channels"]).To(HaveExactElements(SatisfyAll(
				HaveKeyWithValue("tag", ""),
				Not(HaveKey("data_type")),
			)))
		})

		It("Should fit the default stream rate to a lower sample rate", func(
			ctx SpecContext,
		) {
			key := MustSucceed(tasks.Create(ctx, svc.Read, msgpack.EncodedJSON{
				"sample_rate": 2,
			}))
			data := MustSucceed(svc.Read.Read(ctx, db, key))
			Expect(data["stream_rate"]).To(BeNumerically("==", 2))
		})

		It("Should apply write channel schema defaults to absent fields", func(
			ctx SpecContext,
		) {
			key := MustSucceed(tasks.Create(ctx, svc.Write, msgpack.EncodedJSON{
				"channels": []any{map[string]any{"key": "chan-1"}},
			}))
			data := MustSucceed(svc.Write.Read(ctx, db, key))
			Expect(data["channels"]).To(HaveExactElements(SatisfyAll(
				HaveKeyWithValue("tag", ""),
				Not(HaveKey("data_type")),
			)))
		})

		It("Should apply scan config schema defaults to absent fields", func(
			ctx SpecContext,
		) {
			key := MustSucceed(tasks.Create(ctx, svc.Scan, msgpack.EncodedJSON{}))
			data := MustSucceed(svc.Scan.Read(ctx, db, key))
			Expect(data["rate"]).To(BeNumerically("==", 0.2))
		})

		DescribeTable("Should refuse a data type that no tag has",
			func(ctx SpecContext, store func() config.Store, dataType string) {
				Expect(store().Prepare(ctx, db, uuid.New(), "", msgpack.EncodedJSON{
					"channels": []any{map[string]any{
						"key":       "chan-1",
						"data_type": dataType,
					}},
				})).Error().To(MatchError(ContainSubstring("channels.0.data_type")))
			},
			Entry("string read", func() config.Store { return svc.Read }, "string"),
			Entry("time read", func() config.Store { return svc.Read }, "timestamp"),
			Entry("string write", func() config.Store { return svc.Write }, "string"),
		)
	})

	Describe("References", func() {
		It("Should refuse a config that names a channel that does not exist", func(
			ctx SpecContext,
		) {
			Expect(tasks.Create(ctx, svc.Read, msgpack.EncodedJSON{
				"channels": []any{map[string]any{"key": "chan-1", "channel": 4242}},
			})).Error().To(MatchError(
				ContainSubstring("channels.0.channel: channel 4242 does not exist"),
			))
		})

		It("Should refuse a config that names a controller that does not exist", func(
			ctx SpecContext,
		) {
			missing := uuid.New()
			Expect(tasks.Create(ctx, svc.Write, msgpack.EncodedJSON{
				"device": missing.String(),
			})).Error().To(MatchError(SatisfyAll(
				ContainSubstring("device:"),
				ContainSubstring(missing.String()+" does not exist"),
			)))
		})
	})

	It("Should bound the samples that one read holds", func(ctx SpecContext) {
		in := msgpack.EncodedJSON{
			"sample_rate": 1e9,
			"stream_rate": 1,
			"channels": []any{
				map[string]any{"key": "a"},
				map[string]any{"key": "b", "disabled": true},
			},
		}
		var parsed logix.ReadConfig
		Expect(json.Unmarshal(MustSucceed(json.Marshal(in)), &parsed)).To(Succeed())
		Expect(parsed.Validate()).To(MatchError(ContainSubstring(
			"sample_rate: must be at most 100,000,000 times the stream rate",
		)))
		Expect(svc.Read.Prepare(ctx, db, uuid.New(), "", in)).Error().To(MatchError(
			ContainSubstring(
				"sample_rate: must be at most 100,000,000 times the stream rate",
			),
		))
	})

	DescribeTable("Should reject a scan config with an invalid rate",
		func(ctx SpecContext, rate float64, msg string) {
			Expect(svc.Scan.Prepare(ctx, db, uuid.New(), "", msgpack.EncodedJSON{
				"rate": rate,
			})).Error().To(MatchError(ContainSubstring(msg)))
		},
		Entry("zero", 0.0, "rate: must be greater than 0"),
		Entry("above 1 GHz", 2e9, "rate: must be less than or equal to 1e+09"),
	)

	DescribeTable("Should reject a read config with an invalid rate",
		func(ctx SpecContext, sampleRate, streamRate float64, msg string) {
			Expect(svc.Read.Prepare(ctx, db, uuid.New(), "", msgpack.EncodedJSON{
				"sample_rate": sampleRate,
				"stream_rate": streamRate,
			})).Error().To(MatchError(ContainSubstring(msg)))
		},
		Entry("zero sample rate", 0.0, 0.0, "sample_rate: must be greater than 0"),
		Entry("zero stream rate", 10.0, 0.0, "stream_rate: must be greater than 0"),
		Entry(
			"stream rate above the sample rate",
			2.0,
			5.0,
			"stream_rate: must be less than or equal to the sample rate",
		),
	)

	Describe("Points", func() {
		var (
			channels svcchannel.Keys
			plc      controller.Controller
		)
		BeforeEach(func(ctx SpecContext) {
			channels = MustSucceed(
				channeltestutil.CreateVirtual(ctx, db, channelSvc, 2),
			)
			plc = controller.Controller{
				Rack:    racks.EmbeddedKey,
				Name:    uuid.New().String(),
				Address: net.Address{Host: "localhost"},
				Path:    "1,0",
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Controllers.NewWriter(tx).Create(ctx, &plc)
			})).To(Succeed())
		})

		It("Should return the slots of a read task", func(ctx SpecContext) {
			key := MustSucceed(tasks.Create(ctx, svc.Read, msgpack.EncodedJSON{
				"device": plc.Key,
				"channels": []any{
					map[string]any{
						"key": "a", "tag": "program:Main.Speed", "data_type": "boolean",
						"raw": map[string]any{"channel": channels[0]},
					},
					map[string]any{
						"key": "b", "tag": "Level", "name": "tank_level",
						"data_type": "int16", "channel": channels[1], "disabled": true,
					},
				},
			}))
			types := config.SwitchTypes()
			Expect(svc.Read.Slots(ctx, db, key)).To(Equal([]config.Slot{
				{
					Default:      "Main_Speed",
					Entry:        "program:Main.Speed",
					DataType:     telem.BooleanT,
					Accepts:      types,
					Converts:     true,
					Path:         []string{"channels", "a", "channel"},
					Position:     []string{"channels", "0", "channel"},
					NamePosition: []string{"channels", "0", "name"},
					Exclusive:    true,
				},
				{
					Entry:     "the raw reading of program:Main.Speed",
					Path:      []string{"channels", "a", "raw", "channel"},
					Position:  []string{"channels", "0", "raw", "channel"},
					Channel:   channels[0],
					Exclusive: true,
					RawOf:     true,
				},
				{
					Name:         "tank_level",
					Default:      "Level",
					Entry:        "Level",
					DataType:     telem.Int16T,
					Accepts:      types,
					Converts:     true,
					Path:         []string{"channels", "b", "channel"},
					Position:     []string{"channels", "1", "channel"},
					NamePosition: []string{"channels", "1", "name"},
					Channel:      channels[1],
					Disabled:     true,
					Exclusive:    true,
				},
			}))
		})

		DescribeTable("Should take only a float for a tag that is a float",
			func(ctx SpecContext, dataType string, decimals bool) {
				key := MustSucceed(tasks.Create(ctx, svc.Read, msgpack.EncodedJSON{
					"device": plc.Key,
					"channels": []any{map[string]any{
						"key": "a", "tag": "Level", "data_type": dataType,
					}},
				}))
				found := MustSucceed(svc.Read.Slots(ctx, db, key))
				Expect(found).To(HaveLen(1))
				Expect(found[0].DataType).To(Equal(telem.DataType(dataType)))
				Expect(slices.Contains(found[0].Accepts, telem.Int16T)).
					To(Equal(!decimals))
				Expect(found[0].Converts).To(Equal(!decimals))
			},
			Entry("float32", "float32", true),
			Entry("float64", "float64", true),
			Entry("int16", "int16", false),
		)

		DescribeTable("Should give an entry with no type the type of its channel",
			func(
				ctx SpecContext,
				held, expected telem.DataType,
				accepts []telem.DataType,
			) {
				entry := map[string]any{"key": "a", "tag": "Status.0"}
				if held != "" {
					ch := svcchannel.Channel{
						Handle:   channeltestutil.UniqueChannelName(),
						DataType: held,
						Virtual:  true,
					}
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return channelSvc.NewWriter(tx).Create(ctx, &ch)
					})).To(Succeed())
					entry["channel"] = ch.Key()
				}
				key := MustSucceed(tasks.Create(ctx, svc.Read, msgpack.EncodedJSON{
					"device": plc.Key, "channels": []any{entry},
				}))
				found := MustSucceed(svc.Read.Slots(ctx, db, key))
				Expect(found).To(HaveLen(1))
				Expect(found[0].DataType).To(Equal(expected))
				Expect(found[0].Accepts).To(Equal(accepts))
			},
			Entry("boolean", telem.BooleanT, telem.BooleanT, config.SwitchTypes()),
			Entry("int32", telem.Int32T, telem.Int32T, config.SwitchTypes()),
			Entry("float64", telem.Float64T, telem.Float64T, config.FloatTypes()),
			Entry("a type that no tag has", telem.StringT, telem.Float32T,
				config.FloatTypes()),
			Entry("no channel", telem.DataType(""), telem.Float32T,
				config.FloatTypes()),
		)

		DescribeTable("Should take only a float for a tag with a scale", func(
			ctx SpecContext,
			dataType telem.DataType,
		) {
			key := MustSucceed(tasks.Create(ctx, svc.Read, msgpack.EncodedJSON{
				"device": plc.Key,
				"channels": []any{map[string]any{
					"key": "a", "tag": "Level", "data_type": dataType,
					"scale": MustSucceed(scaletestutil.Create(ctx, db, scales, "")),
				}},
			}))
			found := MustSucceed(svc.Read.Slots(ctx, db, key))
			Expect(found).To(HaveLen(1))
			Expect(found[0].DataType).To(Equal(telem.Float64T))
			Expect(found[0].Accepts).To(Equal(config.FloatTypes()))
			Expect(found[0].Converts).To(BeFalse())
		},
			Entry("int16", telem.Int16T),
			Entry("boolean", telem.BooleanT),
		)

		It("Should return the slots of a write task", func(ctx SpecContext) {
			key := MustSucceed(tasks.Create(ctx, svc.Write, msgpack.EncodedJSON{
				"device": plc.Key,
				"channels": []any{map[string]any{
					"key": "a", "tag": "Valves[3].Open", "data_type": "int32",
				}},
			}))
			Expect(svc.Write.Slots(ctx, db, key)).To(Equal([]config.Slot{{
				Default:      "Valves_3__Open_cmd",
				Entry:        "Valves[3].Open",
				DataType:     telem.Int32T,
				Accepts:      config.SwitchTypes(),
				Converts:     true,
				Path:         []string{"channels", "a", "cmd_channel"},
				Position:     []string{"channels", "0", "cmd_channel"},
				NamePosition: []string{"channels", "0", "name"},
				Exclusive:    true,
				Command:      true,
			}}))
		})

		It("Should refuse the slots of a task with no controller", func(
			ctx SpecContext,
		) {
			for _, store := range []config.Store{svc.Read, svc.Write} {
				key := MustSucceed(tasks.Create(ctx, store, msgpack.EncodedJSON{}))
				Expect(store.Slots(ctx, db, key)).Error().
					To(MatchError(ContainSubstring("device: choose a controller")))
			}
		})

		It("Should keep the names of the other entries when one has no tag", func(
			ctx SpecContext,
		) {
			for store, suffix := range map[config.Store]string{
				svc.Read: "", svc.Write: "_cmd",
			} {
				key := MustSucceed(tasks.Create(ctx, store, msgpack.EncodedJSON{
					"device": plc.Key,
					"channels": []any{
						map[string]any{"key": "a"},
						map[string]any{"key": "b", "disabled": true},
						map[string]any{"key": "c", "name": "level"},
						map[string]any{"key": "d", "tag": "Speed"},
					},
				}))
				found := MustSucceed(store.Slots(ctx, db, key))
				Expect(found).To(HaveExactElements(
					HaveField("Default", BeEmpty()),
					HaveField("Default", BeEmpty()),
					HaveField("Name", "level"),
					HaveField("Default", "Speed"+suffix),
				))
				Expect(found[0].NotReady).To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring("channels.0.tag: choose a tag")),
				))
				Expect(found[3].NotReady).ToNot(HaveOccurred())
			}
		})

		DescribeTable("Should return the tag that a task reads or writes each "+
			"channel at",
			func(ctx SpecContext, store func() config.Store, channelField string) {
				key := MustSucceed(tasks.Create(ctx, store(), msgpack.EncodedJSON{
					"device": plc.Key,
					"channels": []any{
						map[string]any{
							"key":        "a",
							"tag":        "Program:Main.Speed",
							channelField: channels[0],
						},
						map[string]any{
							"key":        "b",
							"tag":        "Valves[3].Open",
							channelField: channels[1],
							"disabled":   true,
						},
						map[string]any{"key": "c", "tag": "Level"},
					},
				}))
				id := controller.ResourceID(plc.Key)
				Expect(store().Points(ctx, db, key)).To(Equal([]config.Point{
					{
						Entry:   "a",
						Channel: channels[0],
						Device:  id,
						Address: "Program:Main.Speed",
					},
					{
						Entry:    "b",
						Channel:  channels[1],
						Device:   id,
						Address:  "Valves[3].Open",
						Disabled: true,
					},
					{Entry: "c", Device: id, Address: "Level"},
				}))
			},
			Entry("read", func() config.Store { return svc.Read }, "channel"),
			Entry("write", func() config.Store { return svc.Write }, "cmd_channel"),
		)

		DescribeTable("Should return the edit that moves an entry to another tag",
			func(ctx SpecContext, store func() config.Store) {
				key := MustSucceed(tasks.Create(ctx, store(), msgpack.EncodedJSON{
					"device": plc.Key,
					"channels": []any{
						map[string]any{"key": "a", "tag": "Program:Main.Speed"},
					},
				}))
				at := config.Point{Entry: "a", Address: "Program:Main.Speed"}
				Expect(
					store().Place(ctx, db, key, at),
				).To(HaveField("Edits", BeEmpty()))
				at.Address = "Program:Main.Torque"
				Expect(store().Place(ctx, db, key, at)).
					To(HaveField("Edits", Equal([]patch.Set{{
						Path: []string{"tag"}, Value: at.Address,
					}})))
			},
			Entry("read", func() config.Store { return svc.Read }),
			Entry("write", func() config.Store { return svc.Write }),
		)

		It("Should return the tag of the raw readings of a channel", func(
			ctx SpecContext,
		) {
			key := MustSucceed(tasks.Create(ctx, svc.Read, msgpack.EncodedJSON{
				"device": plc.Key,
				"channels": []any{map[string]any{
					"key":     "a",
					"tag":     "Level",
					"channel": channels[0],
					"raw":     map[string]any{"channel": channels[1]},
				}},
			}))
			id := controller.ResourceID(plc.Key)
			Expect(svc.Read.Points(ctx, db, key)).To(Equal([]config.Point{
				{Entry: "a", Channel: channels[0], Device: id, Address: "Level"},
				{Entry: "a", Channel: channels[1], Device: id, Address: "Level"},
			}))
		})
	})
})

var _ = bustestutil.DescribeDeviceEdits(
	func(ctx context.Context) bustestutil.Devices {
		statusSvc := MustOpen(status.OpenService(ctx, status.ServiceConfig{DB: db}))
		racks := openRack(ctx, statusSvc)
		svc := MustOpen(logix.OpenService(ctx, logix.ServiceConfig{
			DB:     db,
			Status: statusSvc,
			Rack:   racks,
			Scale:  MustOpen(scale.OpenService(ctx, scale.ServiceConfig{DB: db})),
			Channel: channeltestutil.OpenService(
				ctx, node, statusSvc, channeltestutil.OpenGroups(ctx, db),
			),
		}))
		return bustestutil.Devices{
			Services: bustestutil.Services{
				DB:     db,
				Status: statusSvc,
				Rack:   racks,
			},
			Stores: []config.Store{svc.Read, svc.Write},
			Create: func(
				ctx context.Context,
				tx gorp.Tx,
				key uuid.UUID,
				rack rack.Key,
			) error {
				return svc.Controllers.NewWriter(tx).Create(ctx, &controller.Controller{
					Key:     key,
					Rack:    rack,
					Name:    uuid.New().String(),
					Address: net.Address{Host: "localhost"},
					Path:    "1,0",
				})
			},
			Set: func(
				ctx context.Context,
				tx gorp.Tx,
				key uuid.UUID,
				set patch.Set,
			) error {
				act := controller.NewSetAction(controller.SetPayload(set))
				return svc.Controllers.NewWriter(tx).Apply(ctx, key, act)
			},
		}
	},
	patch.Set{Path: []string{"path"}, Value: "1,3"},
)
