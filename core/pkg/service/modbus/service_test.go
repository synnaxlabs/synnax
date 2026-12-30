// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package modbus_test

import (
	"context"
	"encoding/json/v2"
	"maps"
	"slices"
	"strings"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role"
	bustestutil "github.com/synnaxlabs/synnax/pkg/service/bus/testutil"
	svcchannel "github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/common/hardware"
	legacydevice "github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	"github.com/synnaxlabs/synnax/pkg/service/modbus"
	"github.com/synnaxlabs/synnax/pkg/service/modbus/server"
	modbustestutil "github.com/synnaxlabs/synnax/pkg/service/modbus/testutil"
	v1 "github.com/synnaxlabs/synnax/pkg/service/modbus/versions/v1"
	v3 "github.com/synnaxlabs/synnax/pkg/service/modbus/versions/v3"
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
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	"github.com/synnaxlabs/x/validate"
)

// register returns a holding register read channel carrying the given extra fields.
func register(fields map[string]any) map[string]any {
	ch := map[string]any{"type": "holding_register", "key": "chan-1", "address": 2}
	maps.Copy(ch, fields)
	return ch
}

// channel returns the only channel of a normalized or stored config.
func channel(cfg msgpack.EncodedJSON) map[string]any {
	GinkgoHelper()
	chs, ok := cfg["channels"].([]any)
	Expect(ok).To(BeTrue())
	Expect(chs).To(HaveLen(1))
	ch, ok := chs[0].(map[string]any)
	Expect(ok).To(BeTrue())
	return ch
}

func openRack(
	ctx context.Context,
	db *gorp.DB,
	statusSvc *status.Service,
) *rack.Service {
	GinkgoHelper()
	roles := MustOpen(role.OpenService(ctx, role.ServiceConfig{DB: db}))
	return MustOpen(rack.OpenService(ctx, rack.ServiceConfig{
		DB:         db,
		HostKey:    node.Identity.HostKey,
		Status:     statusSvc,
		DriverRole: MustSucceed(racktestutil.CreateDriverRole(ctx, db, roles)),
		// No Driver reports for the rack, so a check would overwrite statuses.
		HealthCheckInterval: telem.Hour,
	}))
}

// createServer creates a Modbus server under key on rack rk and returns its key. A zero
// key gets a new one.
func createServer(
	ctx SpecContext,
	db *gorp.DB,
	servers *server.Service,
	key server.Key,
	rk rack.Key,
) server.Key {
	GinkgoHelper()
	srv := server.Server{
		Key:  key,
		Rack: rk,
		Name: uuid.New().String(),
		Connection: server.Connection{Variant: server.TCPConnection{
			Timeout: telem.Second,
			Address: net.Address{Host: "localhost"},
			UnitID:  1,
		}},
	}
	srv.RequestPolicy.SetDefaults()
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return servers.NewWriter(tx).Create(ctx, &srv)
	})).To(Succeed())
	return srv.Key
}

var _ = Describe("Service", func() {
	var (
		svc        *modbus.Service
		scales     *scale.Service
		channelSvc *svcchannel.Service
		tasks      *tasktestutil.Tasks
		racks      *rack.Service
	)
	BeforeEach(func(ctx SpecContext) {
		statusSvc := MustOpen(status.OpenService(ctx, status.ServiceConfig{
			DB: db,
		}))
		groupSvc := channeltestutil.OpenGroups(ctx, db)
		racks = openRack(ctx, db, statusSvc)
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
		svc = MustOpen(modbus.OpenService(ctx, modbus.ServiceConfig{
			DB:     db,
			Status: statusSvc,
			Scale:  scales,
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
				Expect(modbus.OpenService(ctx, modbus.ServiceConfig{})).Error().
					To(MatchError(ContainSubstring(field + ": must be non-nil")))
			},
			Entry("db", "db"),
			Entry("status", "status"),
			Entry("scale", "scale"),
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
					"key": "a", "type": "holding_register", "address": 2,
					"data_type": "uint16",
					"scale":     key,
					"disabled":  disabled,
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
		It("Should expose one store per Modbus task type", func() {
			stores := svc.Stores()
			types := make([]string, len(stores))
			for i, s := range stores {
				types[i] = s.Type()
			}
			Expect(types).To(ConsistOf(
				"modbus_read",
				"modbus_write",
				"modbus_scan",
			))
		})
	})

	Describe("Write", func() {
		It("Should store a decoded read config under the given key", func(
			ctx SpecContext,
		) {
			srv := createServer(ctx, db, svc.Servers, uuid.UUID{}, racks.EmbeddedKey)
			ch := MustSucceed(channeltestutil.CreateVirtual(ctx, db, channelSvc, 1))[0]
			key := MustSucceed(tasks.Create(ctx, svc.Read, msgpack.EncodedJSON{
				"device":      srv.String(),
				"sample_rate": 25,
				"channels": []any{map[string]any{
					"type":    "coil",
					"key":     "chan-1",
					"address": 3,
					"channel": ch,
				}},
			}))
			data := MustSucceed(svc.Read.Read(ctx, db, key))
			Expect(data["key"]).To(Equal(key.String()))
			Expect(data["device"]).To(Equal(srv.String()))
			Expect(data["sample_rate"]).To(BeNumerically("==", 25))
		})

		It("Should apply read config schema defaults to absent fields", func(
			ctx SpecContext,
		) {
			key := MustSucceed(tasks.Create(ctx, svc.Read, msgpack.EncodedJSON{}))
			data := MustSucceed(svc.Read.Read(ctx, db, key))
			Expect(data["sample_rate"]).To(BeNumerically("==", 10))
			Expect(data["stream_rate"]).To(BeNumerically("==", 5))
		})

		It("Should apply write channel schema defaults to absent fields", func(
			ctx SpecContext,
		) {
			key := MustSucceed(tasks.Create(ctx, svc.Write, msgpack.EncodedJSON{
				"channels": []any{map[string]any{
					"type": "holding_register",
					"key":  "chan-1",
				}},
			}))
			data := MustSucceed(svc.Write.Read(ctx, db, key))
			Expect(data["channels"]).To(HaveExactElements(
				HaveKeyWithValue("data_type", "uint16"),
			))
		})

		It("Should apply scan config schema defaults to absent fields", func(
			ctx SpecContext,
		) {
			key := MustSucceed(tasks.Create(ctx, svc.Scan, msgpack.EncodedJSON{}))
			data := MustSucceed(svc.Scan.Read(ctx, db, key))
			Expect(data["rate"]).To(BeNumerically("==", 0.2))
		})

		DescribeTable(
			"Should reject a register bit past 15",
			func(
				ctx SpecContext,
				store func() config.Store,
				channelType string,
			) {
				key := uuid.New()
				write := func(bit int) error {
					_, err := store().Prepare(ctx, db, key, "", msgpack.EncodedJSON{
						"channels": []any{map[string]any{
							"type":    channelType,
							"key":     "chan-1",
							"address": 4,
							"bit":     bit,
						}},
					})
					return err
				}
				Expect(write(15)).To(Succeed())
				Expect(write(16)).To(MatchError(ContainSubstring(
					"channels.0.bit: must be less than or equal to 15",
				)))
			},
			Entry(
				"holding register bit read",
				func() config.Store { return svc.Read },
				"holding_register_bit",
			),
			Entry(
				"input register bit read",
				func() config.Store { return svc.Read },
				"input_register_bit",
			),
			Entry(
				"holding register bit write",
				func() config.Store { return svc.Write },
				"holding_register_bit",
			),
		)

		DescribeTable("Should refuse a register value the Driver cannot read",
			func(
				ctx SpecContext,
				store func() config.Store,
				channelType string,
				dataType string,
				msg string,
			) {
				Expect(store().Prepare(ctx, db, uuid.New(), "", msgpack.EncodedJSON{
					"channels": []any{map[string]any{
						"type":          channelType,
						"key":           "chan-1",
						"data_type":     dataType,
						"string_length": 4,
					}},
				})).Error().To(MatchError(
					HaveSuffix("channels.0.data_type: " + msg),
				))
			},
			Entry(
				"0.60 holding register string read",
				func() config.Store { return svc.Read },
				"holding_register",
				"string",
				"must be a numeric data type, not string; read a string with a "+
					"register string channel",
			),
			Entry(
				"0.60 input register string read",
				func() config.Store { return svc.Read },
				"input_register",
				"string",
				"must be a numeric data type, not string; read a string with a "+
					"register string channel",
			),
			Entry(
				"holding register string write",
				func() config.Store { return svc.Write },
				"holding_register",
				"string",
				"must be a numeric data type, not string",
			),
			Entry(
				"timestamp read",
				func() config.Store { return svc.Read },
				"input_register",
				"timestamp",
				"must be a numeric data type, not timestamp",
			),
		)

		DescribeTable("Should accept every numeric register value type",
			func(ctx SpecContext, store func() config.Store, dataType string) {
				MustSucceed(
					store().Prepare(ctx, db, uuid.New(), "", msgpack.EncodedJSON{
						"channels": []any{
							register(map[string]any{"data_type": dataType}),
						},
					}),
				)
			},
			Entry("int8 read", func() config.Store { return svc.Read }, "int8"),
			Entry("uint8 read", func() config.Store { return svc.Read }, "uint8"),
			Entry("int16 read", func() config.Store { return svc.Read }, "int16"),
			Entry("uint16 read", func() config.Store { return svc.Read }, "uint16"),
			Entry("int32 read", func() config.Store { return svc.Read }, "int32"),
			Entry("uint32 read", func() config.Store { return svc.Read }, "uint32"),
			Entry("int64 read", func() config.Store { return svc.Read }, "int64"),
			Entry("uint64 read", func() config.Store { return svc.Read }, "uint64"),
			Entry("float32 read", func() config.Store { return svc.Read }, "float32"),
			Entry("float64 read", func() config.Store { return svc.Read }, "float64"),
			Entry("int8 write", func() config.Store { return svc.Write }, "int8"),
			Entry("uint8 write", func() config.Store { return svc.Write }, "uint8"),
			Entry("int16 write", func() config.Store { return svc.Write }, "int16"),
			Entry("uint16 write", func() config.Store { return svc.Write }, "uint16"),
			Entry("int32 write", func() config.Store { return svc.Write }, "int32"),
			Entry("uint32 write", func() config.Store { return svc.Write }, "uint32"),
			Entry("int64 write", func() config.Store { return svc.Write }, "int64"),
			Entry("uint64 write", func() config.Store { return svc.Write }, "uint64"),
			Entry("float32 write", func() config.Store { return svc.Write }, "float32"),
			Entry("float64 write", func() config.Store { return svc.Write }, "float64"),
		)
	})

	Describe("Byte and word order", func() {
		It("Should export read and write configs above the v1 shape's version", func() {
			Expect(svc.Read.Version()).To(BeNumerically(">", v1.Version))
			Expect(svc.Write.Version()).To(BeNumerically(">", v1.Version))
		})

		It("Should store a channel with no override without swap fields", func(
			ctx SpecContext,
		) {
			key := MustSucceed(tasks.Create(ctx, svc.Read, msgpack.EncodedJSON{
				"channels": []any{register(nil)},
			}))
			ch := channel(MustSucceed(svc.Read.Read(ctx, db, key)))
			Expect(ch).ToNot(HaveKey("bytes_swapped"))
			Expect(ch).ToNot(HaveKey("words_swapped"))
		})

		It("Should keep an explicit override, false included", func(ctx SpecContext) {
			key := MustSucceed(tasks.Create(ctx, svc.Write, msgpack.EncodedJSON{
				"channels": []any{register(map[string]any{
					"bytes_swapped": false,
					"words_swapped": true,
				})},
			}))
			ch := channel(MustSucceed(svc.Write.Read(ctx, db, key)))
			Expect(ch).To(HaveKeyWithValue("bytes_swapped", false))
			Expect(ch).To(HaveKeyWithValue("words_swapped", true))
		})

		DescribeTable(
			"Should make a v1 false follow the device and keep a v1 true",
			func(ctx SpecContext, store func() config.Store) {
				ch := channel(MustSucceed(MustSucceed(store().Decode(ctx,
					v1.Version,
					msgpack.EncodedJSON{"channels": []any{register(map[string]any{
						"bytes_swapped": false,
						"words_swapped": true,
					})}},
				)).Normalize(ctx, db)))
				Expect(ch).ToNot(HaveKey("bytes_swapped"))
				Expect(ch).To(HaveKeyWithValue("words_swapped", true))
			},
			Entry("read", func() config.Store { return svc.Read }),
			Entry("write", func() config.Store { return svc.Write }),
		)

		It("Should make a released Console's swap_bytes false follow the device", func(
			ctx SpecContext,
		) {
			ch := channel(
				MustSucceed(MustSucceed(svc.Read.Decode(ctx, 0, msgpack.EncodedJSON{
					"channels": []any{map[string]any{
						"type":       "holding_register_input",
						"key":        "chan-1",
						"swap_bytes": false,
						"swap_words": true,
					}},
				})).Normalize(ctx, db)),
			)
			Expect(ch).To(HaveKeyWithValue("type", "holding_register"))
			Expect(ch).ToNot(HaveKey("bytes_swapped"))
			Expect(ch).To(HaveKeyWithValue("words_swapped", true))
		})

		It("Should migrate a stored v1 record when the service opens", func(
			ctx SpecContext,
		) {
			stored := DeferClose(gorp.Wrap(memkv.New()))
			StartRun(stored.Run)
			MustSucceed(gorp.OpenTable(
				ctx, gorp.TableConfig[uuid.UUID, *v1.ReadConfig]{DB: stored},
			))
			key := uuid.New()
			old := v1.ReadConfig{Channels: []v1.ReadChannel{
				{Variant: v1.HoldingRegisterReadChannel{
					BaseReadChannel: v1.BaseReadChannel{Key: "a"},
					RegisterValue:   v1.RegisterValue{DataType: "float32"},
				}},
				{Variant: v1.InputRegisterReadChannel{
					BaseReadChannel: v1.BaseReadChannel{Key: "b"},
					RegisterValue: v1.RegisterValue{
						DataType:     "float32",
						BytesSwapped: true,
					},
				}},
			}}
			old.SetKey(key)
			Expect(gorp.NewCreate[uuid.UUID, *v1.ReadConfig]().
				Entry(&old).Exec(ctx, stored)).To(Succeed())
			migrated := MustOpen(modbus.OpenService(ctx, modbus.ServiceConfig{
				DB: stored,
				Status: MustOpen(
					status.OpenService(ctx, status.ServiceConfig{DB: stored}),
				),
				Scale: MustOpen(
					scale.OpenService(ctx, scale.ServiceConfig{DB: stored}),
				),
			}))
			data := MustSucceed(migrated.Read.Read(ctx, stored, key))
			chs, ok := data["channels"].([]any)
			Expect(ok).To(BeTrue())
			Expect(chs).To(HaveLen(2))
			Expect(chs[0]).ToNot(HaveKey("bytes_swapped"))
			Expect(chs[0]).ToNot(HaveKey("words_swapped"))
			Expect(chs[1]).To(HaveKeyWithValue("bytes_swapped", true))
			Expect(chs[1]).ToNot(HaveKey("words_swapped"))
		})
	})
	Describe("References", func() {
		It("Should refuse a config that names a channel that does not exist", func(
			ctx SpecContext,
		) {
			Expect(tasks.Create(ctx, svc.Read, msgpack.EncodedJSON{
				"channels": []any{map[string]any{
					"type":    "coil",
					"key":     "chan-1",
					"channel": 4242,
				}},
			})).Error().To(MatchError(
				ContainSubstring("channels.0.channel: channel 4242 does not exist"),
			))
		})

		It("Should refuse a config that names a server that does not exist", func(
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

		It("Should bound the samples that one read holds", func(ctx SpecContext) {
			in := msgpack.EncodedJSON{
				"sample_rate": 1e9,
				"stream_rate": 1,
				"channels": []any{
					map[string]any{"type": "coil", "key": "a"},
					map[string]any{"type": "coil", "key": "b", "disabled": true},
				},
			}
			By("Refusing the config in the generated validation")
			var parsed modbus.ReadConfig
			Expect(json.Unmarshal(MustSucceed(json.Marshal(in)), &parsed)).To(Succeed())
			Expect(parsed.Validate()).To(MatchError(ContainSubstring(
				"sample_rate: must be at most 100,000,000 times the stream rate",
			)))
			parsed.StreamRate = 10
			if err := parsed.Validate(); err != nil {
				Expect(err.Error()).ToNot(ContainSubstring("sample_rate"))
			}
			By("Refusing an import at the current version as a save refuses it")
			_, saveErr := svc.Read.Prepare(ctx, db, uuid.New(), "", in)
			Expect(saveErr).To(MatchError(ContainSubstring(
				"sample_rate: must be at most 100,000,000 times the stream rate",
			)))
			current := MustSucceed(
				MustSucceed(svc.Read.Decode(ctx, svc.Read.Version(), in)).
					Normalize(ctx, db),
			)
			Expect(current["stream_rate"]).To(BeNumerically("==", 1))
			Expect(svc.Read.Prepare(ctx, db, uuid.New(), "", current)).
				Error().To(MatchError(saveErr.Error()))
			By("Raising the stream rate of an older import, counting enabled channels")
			older := MustSucceed(
				MustSucceed(svc.Read.Decode(ctx, svc.Read.Version()-1, in)).
					Normalize(ctx, db),
			)
			Expect(older["stream_rate"]).To(BeNumerically("~", 10, 1e-9))
		})

		It("Should drop the channels and servers that do not exist on normalize", func(
			ctx SpecContext,
		) {
			ch := MustSucceed(channeltestutil.CreateVirtual(ctx, db, channelSvc, 1))[0]
			out := MustSucceed(MustSucceed(svc.Read.Decode(ctx, svc.Read.Version(),
				msgpack.EncodedJSON{
					"device": uuid.New().String(),
					"channels": []any{
						map[string]any{"type": "coil", "key": "a", "channel": ch},
						map[string]any{"type": "coil", "key": "b", "channel": 4244},
					},
				},
			)).Normalize(ctx, db))
			Expect(out).NotTo(HaveKey("device"))
			Expect(out["channels"]).To(HaveExactElements(
				SatisfyAll(
					HaveKeyWithValue("key", "a"),
					HaveKeyWithValue("channel", BeEquivalentTo(ch)),
				),
				SatisfyAll(
					HaveKeyWithValue("key", "b"),
					HaveKeyWithValue("channel", BeEquivalentTo(0)),
				),
			))
		})

		It(
			"Should reset the stored channels and servers that do not exist on open",
			func(
				ctx SpecContext,
			) {
				stored := testutil.NewNode(ctx)
				statusSvc := MustOpen(status.OpenService(ctx, status.ServiceConfig{
					DB: stored.DB,
				}))
				groupSvc := channeltestutil.OpenGroups(ctx, stored.DB)
				channelSvc := MustOpen(svcchannel.OpenService(
					ctx,
					svcchannel.ServiceConfig{
						Channel: stored.Channel,
						TS:      stored.Storage.TS,
						Framer:  stored.Framer,
						DB:      stored.DB,
						HostKey: stored.Identity.HostKey,
						Status:  statusSvc,
						Group:   groupSvc,
					},
				))
				ch := MustSucceed(
					channeltestutil.CreateVirtual(ctx, stored.DB, channelSvc, 1),
				)[0]
				servers := MustSucceed(server.OpenService(ctx, hardware.Config{
					DB:     stored.DB,
					Status: statusSvc,
				}))
				kept := createServer(
					ctx,
					stored.DB,
					servers,
					legacydevice.TypedKey("kept"),
					openRack(ctx, stored.DB, statusSvc).EmbeddedKey,
				)
				Expect(servers.Close()).To(Succeed())
				// A released Core stored v3 configs that name legacy devices.
				key := uuid.New()
				read := v3.ReadConfig{
					Key:    key,
					Device: "gone",
					Channels: []v3.ReadChannel{
						{Variant: v3.CoilReadChannel{
							BaseReadChannel: v3.BaseReadChannel{
								Key:     "a",
								Channel: 9,
							},
						}},
						{Variant: v3.CoilReadChannel{
							BaseReadChannel: v3.BaseReadChannel{
								Key:     "b",
								Channel: ch,
							},
						}},
					},
				}
				var write v3.WriteConfig
				write.Key, write.Device = key, "kept"
				Expect(gorp.NewCreate[uuid.UUID, *v3.ReadConfig]().
					Entry(&read).Exec(ctx, stored.DB)).To(Succeed())
				Expect(gorp.NewCreate[uuid.UUID, *v3.WriteConfig]().
					Entry(&write).Exec(ctx, stored.DB)).To(Succeed())
				opened := MustOpen(
					modbus.OpenService(ctx, modbus.ServiceConfig{
						DB:     stored.DB,
						Status: statusSvc,
						Scale: MustOpen(
							scale.OpenService(ctx, scale.ServiceConfig{DB: stored.DB}),
						),
					}),
				)
				data := MustSucceed(opened.Read.Read(ctx, stored.DB, key))
				Expect(data).NotTo(HaveKey("device"))
				Expect(data["channels"]).To(HaveExactElements(
					HaveKeyWithValue("channel", BeEquivalentTo(0)),
					HaveKeyWithValue("channel", BeEquivalentTo(ch)),
				))
				Expect(MustSucceed(opened.Write.Read(ctx, stored.DB, key))).
					To(HaveKeyWithValue("device", kept.String()))
			},
		)
	})

	DescribeTable("Should reject a scan config with an invalid rate",
		func(ctx SpecContext, rate float64, msg string) {
			Expect(svc.Scan.Prepare(ctx, db, uuid.New(), "", msgpack.EncodedJSON{
				"rate": rate,
			})).Error().To(MatchError(ContainSubstring(msg)))
		},
		Entry("zero", 0.0, "rate: must be greater than 0"),
		Entry("negative", -1.0, "rate: must be greater than 0"),
		Entry("above 1 GHz", 2e9, "rate: must be less than or equal to 1e+09"),
	)

	DescribeTable(
		"Should reject a read config with an invalid rate",
		func(ctx SpecContext, sampleRate, streamRate float64, msg string) {
			Expect(svc.Read.Prepare(ctx, db, uuid.New(), "", msgpack.EncodedJSON{
				"sample_rate": sampleRate,
				"stream_rate": streamRate,
			})).Error().To(MatchError(ContainSubstring(msg)))
		},
		Entry("zero sample rate", 0.0, 0.0, "sample_rate: must be greater than 0"),
		Entry(
			"negative sample rate",
			-1.0,
			-2.0,
			"sample_rate: must be greater than 0",
		),
		Entry("zero stream rate", 10.0, 0.0, "stream_rate: must be greater than 0"),
		Entry(
			"negative stream rate",
			10.0,
			-1.0,
			"stream_rate: must be greater than or equal to 0",
		),
		Entry(
			"stream rate above 1 GHz",
			10.0,
			2e9,
			"stream_rate: must be less than or equal to 1e+09",
		),
	)

	DescribeTable("Should leave disabled channels out of the read-size bound",
		func(ctx SpecContext, disabled bool) {
			second := register(map[string]any{"key": "b", "address": 1})
			second["disabled"] = disabled
			cfg := msgpack.EncodedJSON{
				"sample_rate": 6e7,
				"stream_rate": 1.0,
				"channels": []any{
					register(map[string]any{"key": "a", "address": 0}),
					second,
				},
			}
			if disabled {
				MustSucceed(svc.Read.Prepare(ctx, db, uuid.New(), "", cfg))
				return
			}
			Expect(svc.Read.Prepare(ctx, db, uuid.New(), "", cfg)).
				Error().To(MatchError(ContainSubstring(
				"sample_rate: must be at most 100,000,000 times the stream rate",
			)))
		},
		Entry("an enabled channel", false),
		Entry("a disabled channel", true),
	)

	// The Console saves each field edit, so a draft can hold a stream rate above its
	// sample rate. The Driver refuses it on start.
	It("Should store a read config whose stream rate is above its sample rate",
		func(ctx SpecContext) {
			Expect(svc.Read.Prepare(ctx, db, uuid.New(), "", msgpack.EncodedJSON{
				"sample_rate": 10.0,
				"stream_rate": 20.0,
			})).Error().ToNot(HaveOccurred())
		},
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
			channels svcchannel.Keys
			srv      server.Key
		)
		BeforeEach(func(ctx SpecContext) {
			channels = MustSucceed(
				channeltestutil.CreateVirtual(ctx, db, channelSvc, 2),
			)
			srv = createServer(ctx, db, svc.Servers, uuid.UUID{}, racks.EmbeddedKey)
		})

		It("Should return the slots of a read task", func(ctx SpecContext) {
			key := MustSucceed(tasks.Create(ctx, svc.Read, msgpack.EncodedJSON{
				"device": srv,
				"channels": []any{
					map[string]any{
						"type": "input_register", "key": "a", "address": 3,
						"data_type": "uint16", "raw": map[string]any{"channel": 0},
					},
					map[string]any{
						"type": "coil", "key": "b", "address": 4, "name": "pump_on",
						"channel": channels[0], "disabled": true,
					},
				},
			}))
			found := MustSucceed(svc.Read.Slots(ctx, db, key))
			Expect(found).To(HaveLen(3))
			var s server.Server
			Expect(svc.Servers.NewRetrieve().
				Where(server.MatchKeys(srv)).
				Entry(&s).
				Exec(ctx, db)).To(Succeed())
			entry := "Input register 3 of " + s.Name
			Expect(found[0].Name).To(HaveSuffix("_register_input_3_u16"))
			Expect(found[0].Accepts).ToNot(ContainElement(telem.Uint8T))
			Expect(found[2].Accepts).To(ContainElement(telem.Uint8T))
			found[0].Name, found[0].Accepts, found[2].Accepts = "", nil, nil
			Expect(found).To(Equal([]config.Slot{
				{
					Entry:        entry,
					DataType:     telem.Uint16T,
					Converts:     true,
					Path:         []string{"channels", "a", "channel"},
					Position:     []string{"channels", "0", "channel"},
					NamePosition: []string{"channels", "0", "name"},
					Exclusive:    true,
				},
				{
					Entry:     "the raw reading of " + entry,
					Path:      []string{"channels", "a", "raw", "channel"},
					Position:  []string{"channels", "0", "raw", "channel"},
					Exclusive: true,
					RawOf:     true,
				},
				{
					Name:         "pump_on",
					Entry:        "Coil 4 of " + s.Name,
					DataType:     telem.Uint8T,
					Converts:     true,
					Path:         []string{"channels", "b", "channel"},
					Position:     []string{"channels", "1", "channel"},
					NamePosition: []string{"channels", "1", "name"},
					Channel:      channels[0],
					Disabled:     true,
					Exclusive:    true,
				},
			}))
		})

		DescribeTable("Should take only a float for a register with a scale",
			func(ctx SpecContext, variant string) {
				slope := MustSucceed(scaletestutil.Create(ctx, db, scales, ""))
				key := MustSucceed(tasks.Create(ctx, svc.Read, msgpack.EncodedJSON{
					"device": srv,
					"channels": []any{map[string]any{
						"type": variant, "key": "a", "address": 3,
						"data_type": "int16", "scale": slope,
					}},
				}))
				found := MustSucceed(svc.Read.Slots(ctx, db, key))
				Expect(found).To(HaveLen(1))
				Expect(found[0].DataType).To(Equal(telem.Float64T))
				Expect(found[0].Accepts).To(Equal(config.FloatTypes()))
				Expect(found[0].Converts).To(BeFalse())
			},
			Entry("holding", "holding_register"),
			Entry("input", "input_register"),
		)

		DescribeTable("Should accept a boolean channel only for an output of one bit",
			func(
				ctx SpecContext,
				store func() config.Store,
				ch map[string]any,
				accepts bool,
			) {
				ch["key"], ch["address"] = "a", 7
				key := MustSucceed(tasks.Create(ctx, store(), msgpack.EncodedJSON{
					"device": srv, "channels": []any{ch},
				}))
				found := MustSucceed(store().Slots(ctx, db, key))
				Expect(slices.Contains(found[0].Accepts, telem.BooleanT)).
					To(Equal(accepts))
			},
			Entry("coil output", func() config.Store { return svc.Write },
				map[string]any{"type": "coil"}, true),
			Entry("bit output", func() config.Store { return svc.Write },
				map[string]any{"type": "holding_register_bit", "bit": 5}, true),
			Entry("register output", func() config.Store { return svc.Write },
				map[string]any{"type": "holding_register", "data_type": "uint8"},
				false),
			Entry("coil input", func() config.Store { return svc.Read },
				map[string]any{"type": "coil"}, false),
		)

		DescribeTable("Should take only a float for a register that is a float",
			func(ctx SpecContext, dataType string, decimals bool) {
				key := MustSucceed(tasks.Create(ctx, svc.Read, msgpack.EncodedJSON{
					"device": srv,
					"channels": []any{map[string]any{
						"type": "input_register", "key": "a", "address": 3,
						"data_type": dataType,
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

		DescribeTable("Should name the channel of a new entry",
			func(
				ctx SpecContext,
				store func() config.Store,
				ch map[string]any,
				name string,
				dataType telem.DataType,
			) {
				ch["key"], ch["address"] = "a", 7
				key := MustSucceed(tasks.Create(ctx, store(), msgpack.EncodedJSON{
					"device": srv, "channels": []any{ch},
				}))
				found := MustSucceed(store().Slots(ctx, db, key))
				Expect(found).To(HaveLen(1))
				Expect(found[0].Name).To(HaveSuffix("_" + name))
				Expect(found[0].DataType).To(Equal(dataType))
				Expect(found[0].Accepts).To(ContainElement(dataType))
				Expect(found[0].Converts).To(Equal(
					dataType != telem.StringT && dataType != telem.Float32T,
				))
				misfit := config.MisfitChange
				if strings.HasSuffix(name, "_cmd") {
					misfit = config.MisfitKeep
				}
				Expect(found[0].Misfit).To(Equal(misfit))
			},
			Entry("discrete input", func() config.Store { return svc.Read },
				map[string]any{"type": "discrete_input"},
				"discrete_input_7", telem.Uint8T),
			Entry("holding register", func() config.Store { return svc.Read },
				map[string]any{"type": "holding_register", "data_type": "float32"},
				"holding_register_input_7_f32", telem.Float32T),
			Entry("string", func() config.Store { return svc.Read },
				map[string]any{"type": "input_register_string", "length": 4},
				"register_input_7_str", telem.StringT),
			Entry("bit", func() config.Store { return svc.Read },
				map[string]any{"type": "holding_register_bit", "bit": 5},
				"holding_register_bit_input_7_5", telem.Uint8T),
			Entry("coil output", func() config.Store { return svc.Write },
				map[string]any{"type": "coil"},
				"coil_output_7_cmd", telem.Uint8T),
			Entry("register output", func() config.Store { return svc.Write },
				map[string]any{"type": "holding_register", "data_type": "int32"},
				"holding_register_output_7_i32_cmd", telem.Int32T),
			Entry("bit output", func() config.Store { return svc.Write },
				map[string]any{"type": "holding_register_bit", "bit": 5},
				"holding_register_bit_output_7_5_cmd", telem.Uint8T),
		)

		It("Should refuse the slots of a task with no server", func(ctx SpecContext) {
			for _, store := range []config.Store{svc.Read, svc.Write} {
				key := MustSucceed(tasks.Create(ctx, store, msgpack.EncodedJSON{}))
				Expect(store.Slots(ctx, db, key)).Error().
					To(MatchError(ContainSubstring("device: choose a server")))
			}
		})

		DescribeTable("Should return the address that a task reads or writes a "+
			"channel at",
			func(
				ctx SpecContext,
				store func() config.Store,
				ch map[string]any,
				address string,
			) {
				ch["address"] = 5
				enabled := maps.Clone(ch)
				enabled["key"], enabled["channel"] = "a", channels[0]
				disabled := maps.Clone(ch)
				disabled["key"], disabled["channel"] = "b", channels[1]
				disabled["disabled"] = true
				ch["key"] = "c"
				key := MustSucceed(tasks.Create(ctx, store(), msgpack.EncodedJSON{
					"device":   srv,
					"channels": []any{enabled, disabled, ch},
				}))
				id := server.ResourceID(srv)
				Expect(store().Points(ctx, db, key)).To(Equal([]config.Point{
					{Entry: "a", Channel: channels[0], Device: id, Address: address},
					{
						Entry:    "b",
						Channel:  channels[1],
						Device:   id,
						Address:  address,
						Disabled: true,
					},
					{Entry: "c", Device: id, Address: address},
				}))
			},
			Entry(
				"coil read",
				func() config.Store { return svc.Read },
				map[string]any{"type": "coil"},
				"Coil 5",
			),
			Entry(
				"discrete input read",
				func() config.Store { return svc.Read },
				map[string]any{"type": "discrete_input"},
				"Discrete input 5",
			),
			Entry(
				"holding register read",
				func() config.Store { return svc.Read },
				map[string]any{"type": "holding_register"},
				"Holding register 5",
			),
			Entry(
				"input register read",
				func() config.Store { return svc.Read },
				map[string]any{"type": "input_register"},
				"Input register 5",
			),
			Entry(
				"holding register string read",
				func() config.Store { return svc.Read },
				map[string]any{"type": "holding_register_string", "length": 4},
				"Holding register 5",
			),
			Entry(
				"input register string read",
				func() config.Store { return svc.Read },
				map[string]any{"type": "input_register_string", "length": 4},
				"Input register 5",
			),
			Entry(
				"holding register bit read",
				func() config.Store { return svc.Read },
				map[string]any{"type": "holding_register_bit", "bit": 3},
				"Holding register 5, bit 3",
			),
			Entry(
				"input register bit read",
				func() config.Store { return svc.Read },
				map[string]any{"type": "input_register_bit", "bit": 3},
				"Input register 5, bit 3",
			),
			Entry(
				"coil write",
				func() config.Store { return svc.Write },
				map[string]any{"type": "coil"},
				"Coil 5",
			),
			Entry(
				"holding register write",
				func() config.Store { return svc.Write },
				map[string]any{"type": "holding_register"},
				"Holding register 5",
			),
			Entry(
				"holding register bit write",
				func() config.Store { return svc.Write },
				map[string]any{"type": "holding_register_bit", "bit": 3},
				"Holding register 5, bit 3",
			),
		)

		Describe("Place", func() {
			place := func(
				ctx SpecContext,
				store config.Store,
				ch map[string]any,
				to string,
			) ([]patch.Set, error) {
				GinkgoHelper()
				ch = maps.Clone(ch)
				ch["key"], ch["address"] = "a", 5
				key := MustSucceed(tasks.Create(ctx, store, msgpack.EncodedJSON{
					"device": srv, "channels": []any{ch},
				}))
				at := config.Point{Entry: "a", Address: to}
				fit, err := store.Place(ctx, db, key, at)
				return fit.Edits, err
			}
			set := func(field string, value any) patch.Set {
				return patch.Set{Path: []string{field}, Value: value}
			}

			It("Should let one output use an address, and any inputs", func() {
				Expect(svc.Write.Sharing()).To(Equal(config.NotShared))
				Expect(svc.Read.Sharing()).To(Equal(config.Shared))
			})

			DescribeTable("Should return the edits that move an entry",
				func(
					ctx SpecContext,
					store func() config.Store,
					ch map[string]any,
					to string,
					edits ...patch.Set,
				) {
					Expect(place(ctx, store(), ch, to)).To(Equal(edits))
				},
				Entry(
					"a coil input",
					func() config.Store { return svc.Read },
					map[string]any{
						"type": "coil",
					},
					"Coil 9",
					set("address", uint16(9)),
				),
				Entry("a register input", func() config.Store { return svc.Read },
					map[string]any{"type": "input_register"}, "Input register 65535",
					set("address", uint16(65535))),
				Entry("a bit of the same register",
					func() config.Store { return svc.Read },
					map[string]any{"type": "holding_register_bit", "bit": 3},
					"Holding register 5, bit 15", set("bit", uint8(15))),
				Entry("a bit of another register",
					func() config.Store { return svc.Write },
					map[string]any{"type": "holding_register_bit", "bit": 3},
					"Holding register 6, bit 0",
					set("address", uint16(6)), set("bit", uint8(0))),
				Entry("a register output", func() config.Store { return svc.Write },
					map[string]any{"type": "holding_register"}, "Holding register 0",
					set("address", uint16(0))),
				Entry("a number alone", func() config.Store { return svc.Read },
					map[string]any{"type": "coil"}, "7", set("address", uint16(7))),
				Entry("a number alone, which keeps the bit",
					func() config.Store { return svc.Read },
					map[string]any{"type": "holding_register_bit", "bit": 3}, "6",
					set("address", uint16(6))),
			)

			It("Should return no edits for an entry that is already there", func(
				ctx SpecContext,
			) {
				Expect(place(ctx, svc.Read, map[string]any{"type": "coil"}, "Coil 5")).
					To(BeEmpty())
			})

			DescribeTable(
				"Should refuse an address that the entry cannot use",
				func(ctx SpecContext, ch map[string]any, to string) {
					Expect(place(ctx, svc.Read, ch, to)).Error().To(SatisfyAll(
						MatchError(validate.ErrValidation),
						MatchError(ContainSubstring("it has an address such as")),
					))
				},
				Entry(
					"another kind",
					map[string]any{"type": "coil"},
					"Input register 5",
				),
				Entry("no number", map[string]any{"type": "coil"}, "Coil"),
				Entry("nothing", map[string]any{"type": "coil"}, ""),
				Entry("a number that is too large", map[string]any{"type": "coil"},
					"Coil 65536"),
				Entry("a bit of a whole register",
					map[string]any{"type": "holding_register"},
					"Holding register 5, bit 1"),
				Entry(
					"a whole register for a bit",
					map[string]any{
						"type": "holding_register_bit",
					},
					"Holding register 6",
				),
				Entry("a bit past the last one",
					map[string]any{"type": "holding_register_bit"},
					"Holding register 5, bit 16"),
			)

			It("Should return an error for an entry that the config lacks", func(
				ctx SpecContext,
			) {
				for _, store := range []config.Store{svc.Read, svc.Write} {
					key := MustSucceed(tasks.Create(ctx, store, msgpack.EncodedJSON{}))
					Expect(
						store.Place(ctx, db, key, config.Point{Entry: "gone"}),
					).Error().
						To(MatchError(query.ErrNotFound))
				}
			})
		})

		DescribeTable("Should return the address of the raw readings of a register",
			func(ctx SpecContext, registerType, address string) {
				key := MustSucceed(tasks.Create(ctx, svc.Read, msgpack.EncodedJSON{
					"device": srv,
					"channels": []any{map[string]any{
						"key":     "a",
						"type":    registerType,
						"address": 5,
						"channel": channels[0],
						"raw":     map[string]any{"channel": channels[1]},
					}},
				}))
				id := server.ResourceID(srv)
				Expect(svc.Read.Points(ctx, db, key)).To(Equal([]config.Point{
					{Entry: "a", Channel: channels[0], Device: id, Address: address},
					{Entry: "a", Channel: channels[1], Device: id, Address: address},
				}))
			},
			Entry("holding register", "holding_register", "Holding register 5"),
			Entry("input register", "input_register", "Input register 5"),
		)
	})
})

var _ = bustestutil.DescribeDeviceEdits(
	func(ctx context.Context) bustestutil.Devices {
		statusSvc := MustOpen(status.OpenService(ctx, status.ServiceConfig{DB: db}))
		svc := MustOpen(modbus.OpenService(ctx, modbus.ServiceConfig{
			DB:     db,
			Status: statusSvc,
			Scale:  MustOpen(scale.OpenService(ctx, scale.ServiceConfig{DB: db})),
		}))
		return bustestutil.Devices{
			Services: bustestutil.Services{
				DB:     db,
				Status: statusSvc,
				Rack:   openRack(ctx, db, statusSvc),
			},
			Stores: []config.Store{svc.Read, svc.Write},
			Create: func(
				ctx context.Context,
				tx gorp.Tx,
				key uuid.UUID,
				rack rack.Key,
			) error {
				srv := modbustestutil.NewServer(rack)
				srv.Key = key
				return svc.Servers.NewWriter(tx).Create(ctx, &srv)
			},
			Set: func(
				ctx context.Context,
				tx gorp.Tx,
				key uuid.UUID,
				set patch.Set,
			) error {
				act := server.NewSetAction(server.SetPayload(set))
				return svc.Servers.NewWriter(tx).Apply(ctx, key, act)
			},
		}
	},
	patch.Set{Path: []string{"connection", "address", "host"}, Value: "10.0.0.6"},
)
