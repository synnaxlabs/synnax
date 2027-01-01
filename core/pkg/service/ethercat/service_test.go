// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package ethercat_test

import (
	"encoding/json/v2"
	"slices"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat/slave"
	v1 "github.com/synnaxlabs/synnax/pkg/service/ethercat/versions/v1"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/scale"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	tasktestutil "github.com/synnaxlabs/synnax/pkg/service/task/testutil"
	"github.com/synnaxlabs/x/curve"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/patch"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	"github.com/synnaxlabs/x/validate"
)

// openDeps opens the services that the EtherCAT service needs on db. It also returns
// the config that opens Tasks on the services it opens.
func openDeps(
	ctx SpecContext,
	db *gorp.DB,
) (*device.Service, tasktestutil.TasksConfig) {
	GinkgoHelper()
	MustOpen(label.OpenService(ctx, label.ServiceConfig{
		DB: db,
	}))
	statusSvc := MustOpen(status.OpenService(ctx, status.ServiceConfig{
		DB: db,
	}))
	roleSvc := MustOpen(role.OpenService(ctx, role.ServiceConfig{
		DB: db,
	}))
	rackSvc := MustOpen(rack.OpenService(ctx, rack.ServiceConfig{
		DB:         db,
		HostKey:    1,
		Status:     statusSvc,
		DriverRole: MustSucceed(racktestutil.CreateDriverRole(ctx, db, roleSvc)),
	}))
	devices := MustOpen(device.OpenService(ctx, device.ServiceConfig{
		DB:     db,
		Status: statusSvc,
	}))
	return devices, tasktestutil.TasksConfig{
		DB:     db,
		Status: statusSvc,
		Rack:   rackSvc,
		Device: devices,
	}
}

func pdoEntry(name string, index int) map[string]any {
	return map[string]any{
		"name":       name,
		"index":      index,
		"sub_index":  1,
		"bit_length": 16,
		"data_type":  "int16",
	}
}

func input(name string, index int) map[string]any {
	e := pdoEntry(name, index)
	e["pdo_index"] = 0x1A00
	return e
}

func output(name string, index int) map[string]any {
	e := pdoEntry(name, index)
	e["pdo_index"] = 0x1600
	return e
}

// createLegacySlaves creates, on the embedded rack of cfg, two legacy slave devices
// for the device cutover to move: "slave" with a unique input and output name, and
// "el1008" with eight inputs named "Input", the third in a PDO named "Channel 3".
func createLegacySlaves(ctx SpecContext, cfg tasktestutil.TasksConfig) {
	GinkgoHelper()
	inputs := make([]any, 8)
	for i := range inputs {
		inputs[i] = input("Input", 0x6000+i*0x10)
	}
	third := input("Input", 0x6020)
	third["pdo_name"] = "Channel 3"
	inputs[2] = third
	legacySlave := func(key string, position int, pdos map[string]any) device.Device {
		return device.Device{
			Key:      key,
			Rack:     cfg.Rack.EmbeddedKey,
			Location: "eth0",
			Name:     key,
			Make:     "ethercat",
			Model:    "slave",
			Properties: msgpack.EncodedJSON{
				"network":  "eth0",
				"position": position,
				"serial":   position + 1,
				"pdos":     pdos,
			},
		}
	}
	slaves := []device.Device{
		legacySlave("slave", 0, map[string]any{
			"inputs":  []any{input("Value", 0x6000)},
			"outputs": []any{output("Output", 0x7000)},
		}),
		legacySlave("el1008", 1, map[string]any{"inputs": inputs, "outputs": []any{}}),
	}
	Expect(cfg.DB.WithTx(ctx, func(tx gorp.Tx) error {
		return gorp.WrapWriter[device.Key, *device.Device](tx).
			Set(ctx, lo.ToSlicePtr(slaves)...)
	})).To(Succeed())
}

// typed returns the string form of the key that the device cutover gives the legacy
// key.
func typed(key string) string { return device.TypedKey(key).String() }

var _ = Describe("Service", func() {
	var (
		svc        *ethercat.Service
		devices    *device.Service
		channelSvc *channel.Service
		tasks      *tasktestutil.Tasks
		db         *gorp.DB
		statuses   *status.Service
		scales     *scale.Service
	)
	BeforeEach(func(ctx SpecContext) {
		node := testutil.NewNode(ctx)
		db = node.DB
		scales = MustOpen(scale.OpenService(ctx, scale.ServiceConfig{DB: db}))
		var tasksCfg tasktestutil.TasksConfig
		devices, tasksCfg = openDeps(ctx, node.DB)
		createLegacySlaves(ctx, tasksCfg)
		statuses = tasksCfg.Status
		groupSvc := MustOpen(group.OpenService(ctx, group.ServiceConfig{
			DB:        node.DB,
			NameRules: channeltestutil.NameRules(),
		}))
		channelSvc = MustOpen(channel.OpenService(ctx, channel.ServiceConfig{
			Channel: node.Channel,
			TS:      node.Storage.TS,
			Framer:  node.Framer,
			DB:      node.DB,
			HostKey: node.Identity.HostKey,
			Status:  tasksCfg.Status,
			Group:   groupSvc,
		}))
		svc = MustOpen(ethercat.OpenService(ctx, ethercat.ServiceConfig{
			DB:      node.DB,
			Legacy:  devices,
			Channel: channelSvc,
			Status:  tasksCfg.Status,
			Scale:   scales,
		}))
		tasksCfg.Stores = svc.Stores()
		tasks = MustOpen(tasktestutil.OpenTasks(ctx, tasksCfg))
	})

	Describe("OpenService", func() {
		It("Should reject a config missing the DB", func(ctx SpecContext) {
			Expect(ethercat.OpenService(ctx, ethercat.ServiceConfig{
				Status: statuses,
			})).Error().To(MatchError(ContainSubstring("db: must be non-nil")))
		})

		It("Should reject a config missing the status service", func(
			ctx SpecContext,
		) {
			Expect(ethercat.OpenService(ctx, ethercat.ServiceConfig{
				DB: db,
			})).Error().To(MatchError(ContainSubstring("status: must be non-nil")))
		})

		It("Should address the channels of stored version 1 configs", func(
			ctx SpecContext,
		) {
			db := DeferClose(gorp.Wrap(memkv.New()))
			StartRun(db.Run)
			devices, cfg := openDeps(ctx, db)
			createLegacySlaves(ctx, cfg)
			var read v1.ReadConfig
			read.Key = uuid.New()
			read.Channels = []v1.ReadChannel{
				{Variant: v1.AutomaticReadChannel{
					BaseReadChannel: v1.BaseReadChannel{Key: "a", Device: "slave"},
					PDO:             "Value",
				}},
				{Variant: v1.AutomaticReadChannel{
					BaseReadChannel: v1.BaseReadChannel{Key: "b", Device: "el1008"},
					PDO:             "Input",
				}},
			}
			Expect(gorp.WrapWriter[uuid.UUID, *v1.ReadConfig](db).Set(ctx, &read)).
				To(Succeed())
			var write v1.WriteConfig
			write.Key = uuid.New()
			write.Channels = []v1.WriteChannel{{Variant: v1.AutomaticWriteChannel{
				BaseWriteChannel: v1.BaseWriteChannel{Key: "c", Device: "slave"},
				PDO:              "Output",
			}}}
			Expect(gorp.WrapWriter[uuid.UUID, *v1.WriteConfig](db).Set(ctx, &write)).
				To(Succeed())
			svc := MustOpen(ethercat.OpenService(ctx, ethercat.ServiceConfig{
				DB:     db,
				Legacy: devices,
				Channel: openChannels(
					ctx,
					db,
					cfg.Status,
					channeltestutil.OpenGroups(ctx, db),
				),
				Status: cfg.Status,
				Scale:  MustOpen(scale.OpenService(ctx, scale.ServiceConfig{DB: db})),
			}))
			readData := MustSucceed(svc.Read.Read(ctx, db, read.Key))
			Expect(readData["channels"]).To(Equal([]any{
				map[string]any{
					"type":       "entry",
					"key":        "a",
					"name":       "",
					"disabled":   false,
					"channel":    float64(0),
					"device":     typed("slave"),
					"index":      float64(0x6000),
					"sub_index":  float64(1),
					"data_type":  "int16",
					"calibrated": false,
				},
				map[string]any{
					"type":     "unresolved",
					"key":      "b",
					"name":     "",
					"disabled": false,
					"channel":  float64(0),
					"device":   typed("el1008"),
					"pdo":      "Input",
				},
			}))
			writeData := MustSucceed(svc.Write.Read(ctx, db, write.Key))
			channels, ok := writeData["channels"].([]any)
			Expect(ok).To(BeTrue())
			Expect(channels[0]).To(HaveKeyWithValue("type", "entry"))
			Expect(channels[0]).To(HaveKeyWithValue("index", float64(0x7000)))
			Expect(channels[0]).To(HaveKeyWithValue("stop_value", float64(0)))
		})

		It("Should clear the slave of a stored config whose device did not move", func(
			ctx SpecContext,
		) {
			db := DeferClose(gorp.Wrap(memkv.New()))
			StartRun(db.Run)
			devices, cfg := openDeps(ctx, db)
			var write v1.WriteConfig
			write.Key = uuid.New()
			write.Channels = []v1.WriteChannel{{Variant: v1.AutomaticWriteChannel{
				BaseWriteChannel: v1.BaseWriteChannel{Key: "c", Device: "missing"},
				PDO:              "Output",
			}}}
			Expect(gorp.WrapWriter[uuid.UUID, *v1.WriteConfig](db).Set(ctx, &write)).
				To(Succeed())
			svc := MustOpen(ethercat.OpenService(ctx, ethercat.ServiceConfig{
				DB:     db,
				Legacy: devices,
				Channel: openChannels(
					ctx,
					db,
					cfg.Status,
					channeltestutil.OpenGroups(ctx, db),
				),
				Status: cfg.Status,
				Scale:  MustOpen(scale.OpenService(ctx, scale.ServiceConfig{DB: db})),
			}))
			writeData := MustSucceed(svc.Write.Read(ctx, db, write.Key))
			channels, ok := writeData["channels"].([]any)
			Expect(ok).To(BeTrue())
			Expect(channels[0]).To(HaveKeyWithValue("type", "unresolved"))
			Expect(channels[0]).ToNot(HaveKey("device"))
		})

		It("Should address the channels on a slave a released Python client made", func(
			ctx SpecContext,
		) {
			db := DeferClose(gorp.Wrap(memkv.New()))
			StartRun(db.Run)
			devices, cfg := openDeps(ctx, db)
			// The device a 0.59.2 Python ethercat.Device stored.
			slave := device.Device{
				Key:      "python",
				Rack:     cfg.Rack.EmbeddedKey,
				Location: "eth0:4",
				Name:     "EL3104",
				Make:     "EtherCAT",
				Model:    "Slave",
				Properties: msgpack.EncodedJSON{
					"network":  "eth0",
					"position": 4,
					"name":     "EL3104",
					"enabled":  true,
					"pdos": map[string]any{
						"inputs": []any{map[string]any{
							"name":       "Value",
							"pdo_index":  0x1A00,
							"index":      0x6000,
							"sub_index":  1,
							"bit_length": 16,
							"data_type":  "int16",
						}},
						"outputs": []any{},
					},
				},
			}
			Expect(gorp.NewCreate[device.Key, *device.Device]().
				Entry(&slave).Exec(ctx, db)).To(Succeed())
			var read v1.ReadConfig
			read.Key = uuid.New()
			read.Channels = []v1.ReadChannel{{Variant: v1.AutomaticReadChannel{
				BaseReadChannel: v1.BaseReadChannel{Key: "a", Device: "python"},
				PDO:             "Value",
			}}}
			Expect(gorp.WrapWriter[uuid.UUID, *v1.ReadConfig](db).Set(ctx, &read)).
				To(Succeed())
			svc := MustOpen(ethercat.OpenService(ctx, ethercat.ServiceConfig{
				DB:     db,
				Legacy: devices,
				Channel: openChannels(
					ctx,
					db,
					cfg.Status,
					channeltestutil.OpenGroups(ctx, db),
				),
				Status: cfg.Status,
				Scale:  MustOpen(scale.OpenService(ctx, scale.ServiceConfig{DB: db})),
			}))
			readData := MustSucceed(svc.Read.Read(ctx, db, read.Key))
			channels, ok := readData["channels"].([]any)
			Expect(ok).To(BeTrue())
			Expect(channels[0]).To(HaveKeyWithValue("type", "entry"))
			Expect(channels[0]).To(HaveKeyWithValue("index", float64(0x6000)))
			Expect(channels[0]).To(HaveKeyWithValue("device", typed("python")))
		})
	})

	Describe("Stores", func() {
		It("Should expose one store per EtherCAT task type", func() {
			stores := svc.Stores()
			types := make([]string, len(stores))
			for i, s := range stores {
				types[i] = s.Type()
			}
			Expect(types).To(ConsistOf(
				"ethercat_read",
				"ethercat_write",
				"ethercat_scan",
			))
		})
	})

	Describe("Write", func() {
		readChannels := func(ctx SpecContext, channels ...any) []any {
			GinkgoHelper()
			key := MustSucceed(tasks.Create(ctx, svc.Read, msgpack.EncodedJSON{
				"channels": channels,
			}))
			stored, ok := MustSucceed(svc.Read.Read(ctx, db, key))["channels"].([]any)
			Expect(ok).To(BeTrue())
			return stored
		}

		It("Should bound the samples that one read holds", func(ctx SpecContext) {
			in := msgpack.EncodedJSON{
				"sample_rate": 1e9,
				"stream_rate": 1,
				"channels": []any{
					map[string]any{
						"type":      "entry",
						"key":       "a",
						"index":     0x6000,
						"sub_index": 1,
					},
					map[string]any{
						"type": "entry", "key": "b", "index": 0x6000, "sub_index": 2,
						"disabled": true,
					},
				},
			}
			By("Refusing the config in the generated validation")
			var parsed ethercat.ReadConfig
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
				MustSucceed(svc.Read.Decode(ctx, svc.Read.Format().Version, in)).
					Normalize(ctx, db),
			)
			Expect(current["stream_rate"]).To(BeNumerically("==", 1))
			Expect(svc.Read.Prepare(ctx, db, uuid.New(), "", current)).
				Error().To(MatchError(saveErr.Error()))
			By("Raising the stream rate of an older import, counting enabled channels")
			older := MustSucceed(
				MustSucceed(svc.Read.Decode(ctx, svc.Read.Format().Version-1, in)).
					Normalize(ctx, db),
			)
			Expect(older["stream_rate"]).To(BeNumerically("~", 10, 1e-9))
		})

		It("Should store a decoded read config under the given key", func(
			ctx SpecContext,
		) {
			ch := MustSucceed(channeltestutil.CreateVirtual(ctx, db, channelSvc, 1))[0]
			key := MustSucceed(tasks.Create(ctx, svc.Read, msgpack.EncodedJSON{
				"sample_rate": 25,
				"channels": []any{map[string]any{
					"type":      "entry",
					"key":       "chan-1",
					"device":    typed("slave"),
					"channel":   ch,
					"index":     0x6000,
					"sub_index": 1,
					"data_type": "int16",
				}},
			}))
			data := MustSucceed(svc.Read.Read(ctx, db, key))
			Expect(data["key"]).To(Equal(key.String()))
			Expect(data["sample_rate"]).To(BeNumerically("==", 25))
		})

		It("Should refuse a path edit that sets an empty data type", func(
			ctx SpecContext,
		) {
			ch := MustSucceed(channeltestutil.CreateVirtual(ctx, db, channelSvc, 1))[0]
			key := MustSucceed(tasks.Create(ctx, svc.Read, msgpack.EncodedJSON{
				"channels": []any{map[string]any{
					"type":      "entry",
					"key":       "chan-1",
					"device":    typed("slave"),
					"channel":   ch,
					"index":     0x6000,
					"sub_index": 1,
					"data_type": "int16",
				}},
			}))
			c := MustSucceed(patch.Begin(patch.Set{
				Path:  []string{"config", "channels", "chan-1", "data_type"},
				Value: "",
			})).Next()
			Expect(svc.Read.Edit(ctx, db, key, "", []patch.Cursor{c})).
				Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("data_type")),
			))
		})

		It("Should address an unresolved read channel by its slave's input", func(
			ctx SpecContext,
		) {
			channels := readChannels(ctx, map[string]any{
				"type":   "unresolved",
				"key":    "a",
				"device": typed("slave"),
				"pdo":    "Value",
			})
			Expect(channels[0]).To(HaveKeyWithValue("type", "entry"))
			Expect(channels[0]).To(HaveKeyWithValue("index", float64(0x6000)))
			Expect(channels[0]).To(HaveKeyWithValue("data_type", "int16"))
		})

		It("Should leave a read channel unresolved on a name the slave repeats", func(
			ctx SpecContext,
		) {
			channels := readChannels(ctx, map[string]any{
				"type":   "unresolved",
				"key":    "a",
				"device": typed("el1008"),
				"pdo":    "Input",
			})
			Expect(channels[0]).To(HaveKeyWithValue("type", "unresolved"))
			Expect(channels[0]).To(HaveKeyWithValue("pdo", "Input"))
		})

		It("Should refuse a read channel on a missing slave", func(ctx SpecContext) {
			gone := uuid.New().String()
			Expect(tasks.Create(ctx, svc.Read, msgpack.EncodedJSON{
				"channels": []any{map[string]any{
					"type":   "unresolved",
					"key":    "a",
					"device": gone,
					"pdo":    "Value",
				}},
			})).Error().To(MatchError(SatisfyAll(
				ContainSubstring("channels.0.device"),
				ContainSubstring(gone+" does not exist"),
			)))
		})

		It("Should refuse to delete a slave that a task config uses", func(
			ctx SpecContext,
		) {
			key := device.TypedKey("slave")
			MustSucceed(tasks.Create(ctx, svc.Write, msgpack.EncodedJSON{
				"channels": []any{map[string]any{
					"type":   "unresolved",
					"key":    "c",
					"device": key.String(),
					"pdo":    "Output",
				}},
			}))
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Slaves.NewWriter(tx).Delete(ctx, key)
			})).To(MatchError(validate.ErrValidation))
			Expect(svc.Slaves.NewRetrieve().
				Where(slave.MatchKeys(key)).
				Exists(ctx, db)).To(BeTrue())
		})

		It("Should address an unresolved write channel by its slave's output", func(
			ctx SpecContext,
		) {
			key := MustSucceed(tasks.Create(ctx, svc.Write, msgpack.EncodedJSON{
				"channels": []any{map[string]any{
					"type":   "unresolved",
					"key":    "c",
					"device": typed("slave"),
					"pdo":    "Output",
				}},
			}))
			data := MustSucceed(svc.Write.Read(ctx, db, key))
			channels, ok := data["channels"].([]any)
			Expect(ok).To(BeTrue())
			Expect(channels[0]).To(HaveKeyWithValue("type", "entry"))
			Expect(channels[0]).To(HaveKeyWithValue("index", float64(0x7000)))
		})

		It("Should refuse a write path edit that sets an empty data type", func(
			ctx SpecContext,
		) {
			key := MustSucceed(tasks.Create(ctx, svc.Write, msgpack.EncodedJSON{
				"channels": []any{map[string]any{
					"type":   "unresolved",
					"key":    "c",
					"device": typed("slave"),
					"pdo":    "Output",
				}},
			}))
			c := MustSucceed(patch.Begin(patch.Set{
				Path:  []string{"config", "channels", "c", "data_type"},
				Value: "",
			})).Next()
			Expect(svc.Write.Edit(ctx, db, key, "", []patch.Cursor{c})).
				Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("data_type")),
			))
		})

		It("Should apply read config schema defaults to absent fields", func(
			ctx SpecContext,
		) {
			key := MustSucceed(tasks.Create(ctx, svc.Read, msgpack.EncodedJSON{}))
			data := MustSucceed(svc.Read.Read(ctx, db, key))
			Expect(data["sample_rate"]).To(BeNumerically("==", 10))
			Expect(data["stream_rate"]).To(BeNumerically("==", 5))
		})

		It("Should apply write config schema defaults to absent fields", func(
			ctx SpecContext,
		) {
			key := MustSucceed(tasks.Create(ctx, svc.Write, msgpack.EncodedJSON{}))
			data := MustSucceed(svc.Write.Read(ctx, db, key))
			Expect(data["state_rate"]).To(BeNumerically("==", 25))
			Expect(data["execution_rate"]).To(BeNumerically("==", 1000))
		})

		It("Should apply scan config schema defaults to absent fields", func(
			ctx SpecContext,
		) {
			key := MustSucceed(tasks.Create(ctx, svc.Scan, msgpack.EncodedJSON{}))
			data := MustSucceed(svc.Scan.Read(ctx, db, key))
			Expect(data["rate"]).To(BeNumerically("==", 0.2))
		})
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
			"stream rate above the sample rate",
			2.0,
			5.0,
			"stream_rate: must be less than or equal to the sample rate",
		),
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
			second := map[string]any{"type": "unresolved", "key": "b", "pdo": "Input"}
			second["disabled"] = disabled
			cfg := msgpack.EncodedJSON{
				"sample_rate": 6e7,
				"stream_rate": 1.0,
				"channels": []any{
					map[string]any{"type": "unresolved", "key": "a", "pdo": "Input"},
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

	DescribeTable("Should reject a write config with an invalid state rate",
		func(ctx SpecContext, rate float64, msg string) {
			Expect(svc.Write.Prepare(ctx, db, uuid.New(), "", msgpack.EncodedJSON{
				"state_rate": rate,
			})).Error().To(MatchError(ContainSubstring(msg)))
		},
		Entry("zero", 0.0, "state_rate: must be greater than 0"),
		Entry("negative", -1.0, "state_rate: must be greater than 0"),
		Entry("above 1 GHz", 2e9, "state_rate: must be less than or equal to 1e+09"),
	)

	DescribeTable(
		"Should reject a write config with an invalid execution rate",
		func(ctx SpecContext, rate float64, msg string) {
			Expect(svc.Write.Prepare(ctx, db, uuid.New(), "", msgpack.EncodedJSON{
				"execution_rate": rate,
			})).Error().To(MatchError(ContainSubstring(msg)))
		},
		Entry("zero", 0.0, "execution_rate: must be greater than 0"),
		Entry("negative", -1.0, "execution_rate: must be greater than 0"),
		Entry(
			"above 1 GHz",
			2e9,
			"execution_rate: must be less than or equal to 1e+09",
		),
	)

	DescribeTable("Should bound an imported rate above 1 GHz by its version",
		func(ctx SpecContext, store func() config.Store, field string) {
			s := store()
			in := msgpack.EncodedJSON{field: 1e10}
			By("Refusing an import at the current version as a save refuses it")
			_, saveErr := s.Prepare(ctx, db, uuid.New(), "", in)
			Expect(saveErr).To(MatchError(ContainSubstring(
				field + ": must be less than or equal to 1e+09",
			)))
			current := MustSucceed(MustSucceed(s.Decode(ctx, s.Format().Version, in)).
				Normalize(ctx, db))
			Expect(s.Prepare(ctx, db, uuid.New(), "", current)).
				Error().To(MatchError(saveErr.Error()))
			By("Lowering the rate of an older import to 1 GHz")
			older := MustSucceed(MustSucceed(s.Decode(ctx, s.Format().Version-1, in)).
				Normalize(ctx, db))
			Expect(older[field]).To(BeNumerically("==", 1e9))
		},
		Entry("scan rate", func() config.Store { return svc.Scan }, "rate"),
		Entry(
			"write state rate",
			func() config.Store { return svc.Write },
			"state_rate",
		),
		Entry(
			"write execution rate",
			func() config.Store { return svc.Write },
			"execution_rate",
		),
	)

	Describe("Points", func() {
		var channels channel.Keys
		BeforeEach(func(ctx SpecContext) {
			channels = MustSucceed(
				channeltestutil.CreateVirtual(ctx, db, channelSvc, 4),
			)
		})

		It("Should return the entry that a read task reads each channel from", func(
			ctx SpecContext,
		) {
			key := MustSucceed(tasks.Create(ctx, svc.Read, msgpack.EncodedJSON{
				"channels": []any{
					map[string]any{
						"type":      "entry",
						"key":       "a",
						"index":     0x6000,
						"sub_index": 1,
						"data_type": "int16",
						"device":    typed("slave"),
						"channel":   channels[0],
						"raw":       map[string]any{"channel": channels[3]},
					},
					map[string]any{
						"type":      "entry",
						"key":       "b",
						"index":     0x1A,
						"sub_index": 0x1F,
						"data_type": "int16",
						"device":    typed("el1008"),
						"channel":   channels[1],
						"disabled":  true,
					},
					map[string]any{
						"type":     "unresolved",
						"key":      "c",
						"pdo":      "Input",
						"channel":  channels[2],
						"disabled": true,
					},
					map[string]any{
						"type":      "entry",
						"key":       "d",
						"index":     0x6010,
						"sub_index": 1,
						"data_type": "int16",
					},
				},
			}))
			Expect(svc.Read.Points(ctx, db, key)).To(Equal([]config.Point{
				{
					Entry:   "a",
					Channel: channels[0],
					Device:  slave.ResourceID(device.TypedKey("slave")),
					Address: "0x6000:01",
				},
				{
					Entry:   "a",
					Channel: channels[3],
					Device:  slave.ResourceID(device.TypedKey("slave")),
					Address: "0x6000:01",
				},
				{
					Entry:    "b",
					Channel:  channels[1],
					Device:   slave.ResourceID(device.TypedKey("el1008")),
					Address:  "0x001A:1F",
					Disabled: true,
				},
				{Entry: "c", Channel: channels[2], Address: "Input", Disabled: true},
				{Entry: "d", Address: "0x6010:01"},
			}))
		})

		identify := func(ctx SpecContext, key, identifier string) {
			GinkgoHelper()
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Slaves.NewWriter(tx).Apply(
					ctx, device.TypedKey(key), slave.NewSetAction(slave.SetPayload(
						patch.Set{Path: []string{"identifier"}, Value: identifier},
					)),
				)
			})).To(Succeed())
		}
		entryAt := func(key, dev string, index int) map[string]any {
			return map[string]any{
				"type": "entry", "key": key, "device": typed(dev),
				"index": index, "sub_index": 1, "data_type": "int16",
			}
		}

		DescribeTable("Should take only a float for a PDO entry that is a float",
			func(ctx SpecContext, dataType string, decimals bool) {
				identify(ctx, "slave", "s1")
				entry := entryAt("a", "slave", 0x6000)
				entry["data_type"] = dataType
				key := MustSucceed(tasks.Create(ctx, svc.Read, msgpack.EncodedJSON{
					"channels": []any{entry},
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

		It("Should return the slots of a read task", func(ctx SpecContext) {
			identify(ctx, "slave", "s1")
			identify(ctx, "el1008", "di")
			raw := entryAt("a", "slave", 0x6000)
			raw["raw"] = map[string]any{"channel": channels[0]}
			calibrated := entryAt("c", "slave", 0x6000)
			calibrated["calibrated"] = true
			off := entryAt("e", "slave", 0x6000)
			off["disabled"], off["channel"] = true, channels[1]
			key := MustSucceed(tasks.Create(ctx, svc.Read, msgpack.EncodedJSON{
				"channels": []any{
					raw, entryAt("b", "el1008", 0x6010), calibrated,
					entryAt("d", "slave", 0x6050), off, entryAt("f", "el1008", 0x6020),
				},
			}))
			found := MustSucceed(svc.Read.Slots(ctx, db, key))
			Expect(found).To(HaveLen(7))
			Expect(found[0]).To(Equal(config.Slot{
				Default:      "s1_Value",
				Entry:        "0x6000:01 of slave",
				DataType:     telem.Int16T,
				Accepts:      config.AnalogTypes(),
				Converts:     true,
				Path:         []string{"channels", "a", "channel"},
				Position:     []string{"channels", "0", "channel"},
				NamePosition: []string{"channels", "0", "name"},
				Exclusive:    true,
			}))
			Expect(found[1]).To(Equal(config.Slot{
				Entry:     "the raw reading of 0x6000:01 of slave",
				Path:      []string{"channels", "a", "raw", "channel"},
				Position:  []string{"channels", "0", "raw", "channel"},
				Channel:   channels[0],
				Exclusive: true,
				RawOf:     true,
			}))
			Expect(found[2].Default).To(Equal("di_Input_6010_01"))
			Expect(found[3].DataType).To(Equal(telem.Float64T))
			Expect(found[3].Accepts).To(ConsistOf(telem.Float32T, telem.Float64T))
			Expect(found[3].Converts).To(BeFalse())
			Expect(found[4].Default).To(Equal("s1_6050_01"))
			Expect(found[5].Disabled).To(BeTrue())
			Expect(found[5].Channel).To(Equal(channels[1]))
			Expect(found[6].Default).To(Equal("di_Channel_3_Input"))
		})

		It("Should take only a float for a calibrated input that has a scale", func(
			ctx SpecContext,
		) {
			identify(ctx, "slave", "s1")
			stored := []scale.Scale{{
				Name:  "line",
				Curve: curve.Curve{Variant: curve.LinearCurve{Slope: 2}},
			}}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return scales.NewWriter(tx).CreateMany(ctx, stored)
			})).To(Succeed())
			ch := entryAt("a", "slave", 0x6000)
			ch["calibrated"], ch["scale"] = true, stored[0].Key
			key := MustSucceed(tasks.Create(ctx, svc.Read, msgpack.EncodedJSON{
				"channels": []any{ch},
			}))
			found := MustSucceed(svc.Read.Slots(ctx, db, key))
			Expect(found).To(HaveLen(1))
			Expect(found[0].Default).To(Equal("s1_Value_scaled"))
			Expect(found[0].DataType).To(Equal(telem.Float64T))
			Expect(found[0].Accepts).To(Equal(config.FloatTypes()))
			Expect(found[0].Converts).To(BeFalse())
		})

		It("Should return the slots of a write task", func(ctx SpecContext) {
			identify(ctx, "slave", "s1")
			entry := entryAt("a", "slave", 0x7000)
			entry["cmd_channel_name"] = "engine.vent"
			key := MustSucceed(tasks.Create(ctx, svc.Write, msgpack.EncodedJSON{
				"channels": []any{entry},
			}))
			slot := func(field, name, defaultName string) config.Slot {
				return config.Slot{
					Name:         name,
					Default:      defaultName,
					Entry:        "0x7000:01 of slave",
					DataType:     telem.Int16T,
					Accepts:      config.AnalogTypes(),
					Converts:     true,
					Misfit:       config.MisfitKeep,
					Path:         []string{"channels", "a", field},
					Position:     []string{"channels", "0", field},
					NamePosition: []string{"channels", "0", field + "_name"},
					Command:      field == "cmd_channel",
				}
			}
			Expect(svc.Write.Slots(ctx, db, key)).To(Equal([]config.Slot{
				slot("cmd_channel", "engine.vent", "s1_Output_cmd"),
				slot("state_channel", "", "s1_Output_state"),
			}))
		})

		It("Should accept a boolean channel only for an output of a few bits", func(
			ctx SpecContext,
		) {
			entryOf := func(dt string) map[string]any {
				ch := entryAt("a", "slave", 0x7000)
				ch["data_type"] = dt
				return ch
			}
			accepts := func(store config.Store, dt string) []telem.DataType {
				GinkgoHelper()
				key := MustSucceed(tasks.Create(ctx, store, msgpack.EncodedJSON{
					"channels": []any{entryOf(dt)},
				}))
				return MustSucceed(store.Slots(ctx, db, key))[0].Accepts
			}
			Expect(accepts(svc.Write, "uint8")).To(Equal(config.SwitchTypes()))
			Expect(accepts(svc.Write, "uint16")).To(Equal(config.AnalogTypes()))
			Expect(accepts(svc.Read, "uint8")).To(Equal(config.DigitalTypes()))
		})

		DescribeTable(
			"Should keep the names of the other entries when one is not ready",
			func(ctx SpecContext, ch map[string]any, message string) {
				identify(ctx, "slave", "s1")
				ch["key"] = "a"
				off := entryAt("b", "slave", 0x6000)
				off["disabled"] = true
				key := MustSucceed(tasks.Create(ctx, svc.Read, msgpack.EncodedJSON{
					"channels": []any{ch, off, entryAt("c", "slave", 0x6000)},
				}))
				found := MustSucceed(svc.Read.Slots(ctx, db, key))
				Expect(found).To(HaveLen(3))
				Expect(found[0].Default).To(BeEmpty())
				Expect(found[0].NotReady).To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(message)),
				))
				Expect(found[1].Default).ToNot(BeEmpty())
				Expect(found[2].Default).To(Equal(found[1].Default))
				Expect(found[2].NotReady).ToNot(HaveOccurred())
			},
			Entry("no slave", map[string]any{"type": "entry"},
				"channels.0.device: choose a slave"),
			Entry("no entry", map[string]any{
				"type": "entry", "device": typed("slave"),
			}, "channels.0.index: choose a PDO entry"),
		)

		It(
			"Should give no default name on a slave with no identifier",
			func(
				ctx SpecContext,
			) {
				entryNamed := func(key, name string) map[string]any {
					return map[string]any{
						"type":      "entry",
						"key":       key,
						"name":      name,
						"device":    typed("slave"),
						"index":     0x6000,
						"sub_index": 1,
						"data_type": "int16",
					}
				}
				key := MustSucceed(tasks.Create(ctx, svc.Read, msgpack.EncodedJSON{
					"channels": []any{entryNamed("a", "speed"), entryNamed("b", "")},
				}))
				found := MustSucceed(svc.Read.Slots(ctx, db, key))
				Expect(found).To(HaveLen(2))
				Expect(found[0].Name).To(Equal("speed"))
				Expect(found[1].Name).To(BeEmpty())
				Expect(found).To(HaveEach(HaveField("Default", BeEmpty())))
				Expect(found[1].Unnamed).To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(
						"channels.1.device: configure slave \"slave\" first",
					)),
				))
			},
		)

		It("Should return the entry that a write task drives for the command channel "+
			"and the state channel", func(ctx SpecContext) {
			key := MustSucceed(tasks.Create(ctx, svc.Write, msgpack.EncodedJSON{
				"channels": []any{
					map[string]any{
						"type":          "entry",
						"key":           "a",
						"index":         0x7000,
						"sub_index":     1,
						"data_type":     "int16",
						"device":        typed("slave"),
						"cmd_channel":   channels[0],
						"state_channel": channels[1],
					},
					map[string]any{
						"type":          "unresolved",
						"key":           "b",
						"pdo":           "Output",
						"cmd_channel":   channels[2],
						"state_channel": channels[3],
						"disabled":      true,
					},
				},
			}))
			id := slave.ResourceID(device.TypedKey("slave"))
			Expect(svc.Write.Points(ctx, db, key)).To(Equal([]config.Point{
				{Entry: "a", Channel: channels[0], Device: id, Address: "0x7000:01"},
				{Entry: "a", Channel: channels[1], Device: id, Address: "0x7000:01"},
				{Entry: "b", Channel: channels[2], Address: "Output", Disabled: true},
				{Entry: "b", Channel: channels[3], Address: "Output", Disabled: true},
			}))
		})
	})
})
