// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package labjack_test

import (
	"context"
	"encoding/json/v2"
	"maps"
	"math/rand/v2"
	"strings"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/common/hardware"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/labjack"
	"github.com/synnaxlabs/synnax/pkg/service/labjack/device"
	"github.com/synnaxlabs/synnax/pkg/service/labjack/versions"
	v2 "github.com/synnaxlabs/synnax/pkg/service/labjack/versions/v2"
	v3 "github.com/synnaxlabs/synnax/pkg/service/labjack/versions/v3"
	legacy "github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/scale"
	scaletestutil "github.com/synnaxlabs/synnax/pkg/service/scale/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	svctask "github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	tasktestutil "github.com/synnaxlabs/synnax/pkg/service/task/testutil"
	task "github.com/synnaxlabs/synnax/pkg/service/task/versions/v2"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/patch"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Service", func() {
	var (
		svc        *labjack.Service
		channelSvc *channel.Service
		scales     *scale.Service
		tasks      *tasktestutil.Tasks
		dev        device.Device
		// legacyKeys holds the legacy key of each model's device by model name. Each
		// typed device is keyed by legacy.TypedKey of its legacy key, as the cutover
		// keys it.
		legacyKeys map[string]string
	)
	BeforeEach(func(ctx SpecContext) {
		groupSvc := MustOpen(group.OpenService(ctx, group.ServiceConfig{
			DB:        db,
			NameRules: channeltestutil.NameRules(),
		}))
		channelSvc = channeltestutil.OpenService(ctx, node, statusSvc, groupSvc)
		scales = MustOpen(scale.OpenService(ctx, scale.ServiceConfig{DB: db}))
		svc = MustOpen(labjack.OpenService(ctx, labjack.ServiceConfig{
			DB:     db,
			Status: statusSvc,
			Scale:  scales,
		}))
		models := []device.Device{
			{
				Name:  "T4",
				Model: device.ModelT4,
			},
			{
				Name:  "T7",
				Model: device.ModelT7,
			},
			{
				Name:  "T8",
				Model: device.ModelT8,
			},
		}
		legacyKeys = map[string]string{}
		for i := range models {
			model := models[i].Name
			legacyKeys[model] = uuid.New().String()
			models[i].Key = legacy.TypedKey(legacyKeys[model])
			models[i].Name = model + " " + uuid.New().String()
			models[i].Rack = rackSvc.EmbeddedKey
			models[i].Serial = rand.Uint32()
			models[i].Connection = device.ConnectionUSB
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			w := svc.Devices.NewWriter(tx)
			for i := range models {
				if err := w.Create(ctx, &models[i]); err != nil {
					return err
				}
			}
			return nil
		})).To(Succeed())
		tasks = MustOpen(tasktestutil.OpenTasks(ctx, tasktestutil.TasksConfig{
			DB:     db,
			Status: statusSvc,
			Rack:   rackSvc,
			Device: devices,
			Stores: svc.Stores(),
		}))
		dev = device.Device{
			Rack:       rackSvc.EmbeddedKey,
			Name:       "T7 " + uuid.New().String(),
			Serial:     470010001,
			Connection: device.ConnectionUSB,
			Model:      device.ModelT7,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Devices.NewWriter(tx).Create(ctx, &dev)
		})).To(Succeed())
	})

	Describe("OpenService", func() {
		DescribeTable(
			"Should reject a config missing a required field",
			func(ctx SpecContext, field string, unset func(*labjack.ServiceConfig)) {
				cfg := labjack.ServiceConfig{DB: db, Status: statusSvc}
				unset(&cfg)
				Expect(labjack.OpenService(ctx, cfg)).Error().
					To(MatchError(ContainSubstring(field + ": must be non-nil")))
			},
			Entry("db", "db", func(c *labjack.ServiceConfig) { c.DB = nil }),
			Entry(
				"status",
				"status",
				func(c *labjack.ServiceConfig) { c.Status = nil },
			),
			Entry("scale", "scale", func(c *labjack.ServiceConfig) { c.Scale = nil }),
		)

		It("Should reject a legacy service without a channel service", func(
			ctx SpecContext,
		) {
			cfg := labjack.ServiceConfig{
				DB:     db,
				Status: statusSvc,
				Legacy: devices,
			}
			Expect(labjack.OpenService(ctx, cfg)).Error().
				To(MatchError(ContainSubstring("channel: must be set with legacy")))
		})

		It("Should open the device service", func() {
			Expect(svc.Devices).ToNot(BeNil())
		})
	})

	Describe("Scales", func() {
		var pt104 scale.Key
		BeforeEach(func(ctx SpecContext) {
			pt104 = MustSucceed(scaletestutil.Create(ctx, db, scales, "V"))
		})
		set := func(ctx context.Context, value any, path ...string) {
			GinkgoHelper()
			Expect(scaletestutil.Set(ctx, db, scales, pt104, value, path...)).
				To(Succeed())
		}
		analog := func(disabled bool) map[string]any {
			return map[string]any{
				"key": "ai", "type": "analog", "port": "AIN0", "range": 10,
				"scale": pt104, "disabled": disabled,
			}
		}
		thermocouple := func(disabled bool) map[string]any {
			return map[string]any{
				"key": "tc", "type": "thermocouple", "port": "AIN2", "units": "C",
				"scale": pt104, "disabled": disabled,
			}
		}
		create := func(ctx context.Context, chs ...any) task.Key {
			GinkgoHelper()
			return MustSucceed(tasks.Create(ctx, svc.Read, msgpack.EncodedJSON{
				"device": dev.Key.String(), "channels": chs,
			}))
		}

		It("Should change the config hash with the curve that an enabled channel uses",
			func(ctx SpecContext) {
				used, unused := create(ctx, analog(false)), create(ctx, analog(true))
				before := MustSucceed(svc.Read.Hash(ctx, db, used))
				beforeUnused := MustSucceed(svc.Read.Hash(ctx, db, unused))
				set(ctx, "Renamed "+uuid.New().String(), "name")
				Expect(svc.Read.Hash(ctx, db, used)).To(Equal(before))
				set(ctx, 250, "curve", "slope")
				Expect(svc.Read.Hash(ctx, db, used)).ToNot(Equal(before))
				Expect(svc.Read.Hash(ctx, db, unused)).To(Equal(beforeUnused))
			},
		)

		It("Should let a task start whose channels read in the unit of their scale",
			func(ctx SpecContext) {
				key := create(ctx, analog(false), thermocouple(true))
				Expect(svc.Read.Check(ctx, db, key)).To(Succeed())
			},
		)

		It("Should refuse the start of a task that reads in another unit", func(
			ctx SpecContext,
		) {
			tc := thermocouple(false)
			tc["units"] = "K"
			key := create(ctx, tc)
			Expect(svc.Read.Check(ctx, db, key)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("port AIN2 is in K, but its scale")),
			))
			set(ctx, "K", "raw_unit")
			Expect(svc.Read.Check(ctx, db, key)).To(Succeed())
		})

		Describe("Outputs", func() {
			createOutput := func(ctx context.Context, disabled bool) task.Key {
				GinkgoHelper()
				return MustSucceed(tasks.Create(ctx, svc.Write, msgpack.EncodedJSON{
					"device": dev.Key.String(), "channels": []any{map[string]any{
						"key": "ao", "type": "analog", "port": "DAC0",
						"scale": pt104, "disabled": disabled,
					}},
				}))
			}

			It("Should change the config hash with the curve that an enabled channel "+
				"uses", func(ctx SpecContext) {
				used, unused := createOutput(ctx, false), createOutput(ctx, true)
				before := MustSucceed(svc.Write.Hash(ctx, db, used))
				beforeUnused := MustSucceed(svc.Write.Hash(ctx, db, unused))
				set(ctx, 250, "curve", "slope")
				Expect(svc.Write.Hash(ctx, db, used)).ToNot(Equal(before))
				Expect(svc.Write.Hash(ctx, db, unused)).To(Equal(beforeUnused))
			})

			It("Should refuse the start of a task that writes in another unit", func(
				ctx SpecContext,
			) {
				key := createOutput(ctx, false)
				Expect(svc.Write.Check(ctx, db, key)).To(Succeed())
				set(ctx, "K", "raw_unit")
				Expect(svc.Write.Check(ctx, db, key)).To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring("port DAC0 is in V, but its scale")),
				))
			})
		})
	})

	Describe("Replaced devices", func() {
		var next device.Device
		BeforeEach(func(ctx SpecContext) {
			next = device.Device{
				Rack:       dev.Rack,
				Name:       "New " + uuid.New().String(),
				Serial:     rand.Uint32(),
				Connection: device.ConnectionUSB,
				Model:      dev.Model,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Devices.NewWriter(tx).Create(ctx, &next)
			})).To(Succeed())
		})
		replace := func(ctx context.Context) error {
			return db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Devices.NewWriter(tx).Replace(ctx, dev.Key, next.Key)
			})
		}
		hash := func(ctx context.Context, key task.Key) string {
			GinkgoHelper()
			var t svctask.Task
			Expect(tasks.NewRetrieve().
				Where(svctask.MatchKeys(key)).
				Entry(&t).
				Exec(ctx, db)).To(Succeed())
			Expect(t.ConfigHash).ToNot(BeEmpty())
			return t.ConfigHash
		}

		DescribeTable("Should change the config hash of a task only with the hardware "+
			"of its device",
			func(ctx SpecContext, store func() config.Store) {
				key := MustSucceed(tasks.Create(ctx, store(), msgpack.EncodedJSON{
					"device": dev.Key,
				}))
				before := hash(ctx, key)
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.Devices.NewWriter(tx).Apply(ctx, dev.Key,
						device.NewSetAction(device.SetPayload{
							Path:  []string{"name"},
							Value: "Renamed " + uuid.New().String(),
						}))
				})).To(Succeed())
				Expect(hash(ctx, key)).To(Equal(before))
				Expect(replace(ctx)).To(Succeed())
				Expect(hash(ctx, key)).ToNot(Equal(before))
			},
			Entry("read", func() config.Store { return svc.Read }),
			Entry("write", func() config.Store { return svc.Write }),
		)

		It("Should refuse a replacement that a task uses", func(ctx SpecContext) {
			MustSucceed(tasks.Create(ctx, svc.Read, msgpack.EncodedJSON{
				"device": next.Key,
			}))
			_, restricted := errors.AsType[gorp.RestrictError](replace(ctx))
			Expect(restricted).To(BeTrue())
		})
	})

	Describe("Stores", func() {
		It("Should expose one store per LabJack task type", func() {
			stores := svc.Stores()
			types := make([]string, len(stores))
			for i, s := range stores {
				types[i] = s.Type()
			}
			Expect(types).To(ConsistOf(
				"labjack_read",
				"labjack_write",
				"labjack_scan",
			))
		})
	})

	Describe("Slots", func() {
		var stand device.Device
		BeforeEach(func(ctx SpecContext) {
			stand = dev
			stand.Key = uuid.Nil()
			stand.Handle = ""
			stand.Name = "T7 " + uuid.New().String()
			stand.Serial = rand.Uint32()
			stand.Identifier = "stand"
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Devices.NewWriter(tx).Create(ctx, &stand)
			})).To(Succeed())
		})
		slots := func(
			ctx SpecContext,
			store config.Store,
			d device.Device,
			channels ...any,
		) ([]config.Slot, error) {
			GinkgoHelper()
			key := MustSucceed(tasks.Create(ctx, store, msgpack.EncodedJSON{
				"device":   d.Key.String(),
				"channels": channels,
			}))
			return store.Slots(ctx, db, key)
		}

		DescribeTable("Should take only a float for an input with a scale",
			func(
				ctx SpecContext,
				store func() config.Store,
				variant, port string,
			) {
				found := MustSucceed(slots(ctx, store(), stand, map[string]any{
					"type": variant, "key": "a", "port": port,
					"scale": MustSucceed(scaletestutil.Create(ctx, db, scales, "V")),
				}))
				Expect(found).To(HaveLen(1))
				Expect(found[0].DataType).To(Equal(telem.Float64T))
				Expect(found[0].Accepts).To(Equal(config.FloatTypes()))
				Expect(found[0].Converts).To(BeFalse())
			},
			Entry("analog input", func() config.Store { return svc.Read },
				"analog", "AIN0"),
			Entry("thermocouple", func() config.Store { return svc.Read },
				"thermocouple", "AIN0"),
		)

		It(
			"Should make float64 channels for an output with a scale, and take any number",
			func(ctx SpecContext) {
				found := MustSucceed(slots(ctx, svc.Write, stand, map[string]any{
					"type": "analog", "key": "a", "port": "DAC0",
					"scale": MustSucceed(scaletestutil.Create(ctx, db, scales, "V")),
				}))
				Expect(found).To(HaveLen(2))
				for _, s := range found {
					Expect(s.DataType).To(Equal(telem.Float64T))
					Expect(s.Accepts).To(Equal(config.AnalogTypes()))
					Expect(s.Misfit).To(Equal(config.MisfitKeep))
				}
			},
		)

		It("Should return the channel of each input, then its raw readings", func(
			ctx SpecContext,
		) {
			ch := MustSucceed(channeltestutil.CreateVirtual(ctx, db, channelSvc, 1))[0]
			found := MustSucceed(slots(
				ctx, svc.Read, stand,
				map[string]any{
					"type": "analog", "key": "a", "port": "AIN0",
					"raw": map[string]any{"channel": 0},
				},
				map[string]any{
					"type": "digital", "key": "b", "port": "DIO4",
					"name": "valve", "channel": ch, "disabled": true,
				},
			))
			Expect(found).To(HaveLen(3))
			Expect(found[0].Accepts).To(Equal(config.FloatTypes()))
			Expect(found[2].Accepts).
				To(ContainElements(telem.Uint8T, telem.Float32T, telem.Int16T))
			found[0].Accepts, found[2].Accepts = nil, nil
			Expect(found).To(Equal([]config.Slot{
				{
					Default:      "stand_AIN0",
					Entry:        "AIN0",
					DataType:     telem.Float32T,
					Path:         []string{"channels", "a", "channel"},
					Position:     []string{"channels", "0", "channel"},
					NamePosition: []string{"channels", "0", "name"},
					Exclusive:    true,
					Unit:         "V",
				},
				{
					Entry:     "the raw reading of AIN0",
					Path:      []string{"channels", "a", "raw", "channel"},
					Position:  []string{"channels", "0", "raw", "channel"},
					Exclusive: true,
					RawOf:     true,
					Unit:      "V",
				},
				{
					Name:         "valve",
					Default:      "stand_DIO4",
					Entry:        "DIO4",
					DataType:     telem.Uint8T,
					Converts:     true,
					Path:         []string{"channels", "b", "channel"},
					Position:     []string{"channels", "1", "channel"},
					NamePosition: []string{"channels", "1", "name"},
					Channel:      ch,
					Disabled:     true,
					Exclusive:    true,
				},
			}))
		})

		It("Should switch off the raw readings of a disabled input", func(
			ctx SpecContext,
		) {
			input := func(kind, key, port string) map[string]any {
				return map[string]any{
					"type": kind, "key": key, "port": port, "disabled": true,
					"raw": map[string]any{"channel": 0},
				}
			}
			found := MustSucceed(slots(
				ctx, svc.Read, stand,
				input("analog", "a", "AIN0"), input("thermocouple", "b", "AIN2"),
			))
			Expect(found).To(HaveLen(4))
			Expect(found).To(HaveEach(HaveField("Disabled", BeTrue())))
			Expect(found[1].RawOf).To(BeTrue())
			Expect(found[3].RawOf).To(BeTrue())
		})

		It("Should return the command and the state of each output", func(
			ctx SpecContext,
		) {
			found := MustSucceed(slots(
				ctx, svc.Write, stand,
				map[string]any{"type": "digital", "key": "a", "port": "DIO4"},
				map[string]any{
					"type": "analog", "key": "b", "port": "DAC0",
					"cmd_channel_name": "heat", "state_channel_name": "heat_now",
				},
			))
			Expect(found).To(HaveExactElements(
				HaveField("Default", "stand_DIO4_cmd"),
				HaveField("Default", "stand_DIO4_state"),
				SatisfyAll(
					HaveField("Name", "heat"),
					HaveField("Default", "stand_DAC0_cmd"),
				),
				SatisfyAll(
					HaveField(
						"Name",
						"heat_now",
					),
					HaveField("Default", "stand_DAC0_state"),
				),
			))
			Expect(found[0].Path).To(Equal([]string{"channels", "a", "cmd_channel"}))
			Expect(found[1].Path).To(Equal([]string{"channels", "a", "state_channel"}))
			Expect(found[0].NamePosition).
				To(Equal([]string{"channels", "0", "cmd_channel_name"}))
			Expect(found[1].NamePosition).
				To(Equal([]string{"channels", "0", "state_channel_name"}))
			Expect(found[1].Entry).To(Equal("DIO4"))
			Expect(found).To(HaveEach(HaveField("Exclusive", BeTrue())))
			Expect(found).To(HaveExactElements(
				HaveField("Command", BeTrue()),
				HaveField("Command", BeFalse()),
				HaveField("Command", BeTrue()),
				HaveField("Command", BeFalse()),
			))
			Expect(found[0].DataType).To(Equal(telem.Uint8T))
			Expect(found[2].DataType).To(Equal(telem.Float32T))
		})

		It(
			"Should give no default name on a device with no identifier",
			func(
				ctx SpecContext,
			) {
				found := MustSucceed(slots(
					ctx, svc.Read, dev,
					map[string]any{"type": "analog", "key": "a", "port": "AIN0"},
					map[string]any{
						"type": "analog", "key": "b", "port": "AIN2", "name": "tank",
					},
				))
				found = append(found, MustSucceed(slots(
					ctx, svc.Write, dev,
					map[string]any{
						"type": "analog", "key": "a", "port": "DAC0",
						"cmd_channel_name": "heat",
					},
				))...)
				Expect(found).To(HaveLen(4))
				for i, name := range []string{"", "tank", "heat", ""} {
					Expect(found[i].Name).To(Equal(name))
					Expect(found[i].Default).To(BeEmpty())
					Expect(found[i].Unnamed).To(SatisfyAll(
						MatchError(validate.ErrValidation),
						MatchError(ContainSubstring("device: configure device")),
					))
				}
			},
		)

		It("Should refuse a config with no device", func(ctx SpecContext) {
			key := MustSucceed(tasks.Create(ctx, svc.Read, msgpack.EncodedJSON{}))
			Expect(svc.Read.Slots(ctx, db, key)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("device: choose a device")),
			))
		})
	})

	Describe("Write", func() {
		It("Should store a decoded read config under the given key", func(
			ctx SpecContext,
		) {
			ch := MustSucceed(channeltestutil.CreateVirtual(ctx, db, channelSvc, 1))[0]
			key := MustSucceed(tasks.Create(ctx, svc.Read, msgpack.EncodedJSON{
				"device":      dev.Key.String(),
				"sample_rate": 25,
				"channels": []any{map[string]any{
					"type":    "analog",
					"key":     "chan-1",
					"port":    "AIN0",
					"channel": ch,
				}},
			}))
			data := MustSucceed(svc.Read.Read(ctx, db, key))
			Expect(data["key"]).To(Equal(key.String()))
			Expect(data["device"]).To(Equal(dev.Key.String()))
			Expect(data["sample_rate"]).To(BeNumerically("==", 25))
		})

		It("Should apply read config schema defaults to absent fields", func(
			ctx SpecContext,
		) {
			key := MustSucceed(tasks.Create(ctx, svc.Read, msgpack.EncodedJSON{
				"device": dev.Key.String(),
			}))
			data := MustSucceed(svc.Read.Read(ctx, db, key))
			Expect(data["sample_rate"]).To(BeNumerically("==", 10))
			Expect(data["stream_rate"]).To(BeNumerically("==", 5))
		})

		It("Should apply write config schema defaults to absent fields", func(
			ctx SpecContext,
		) {
			key := MustSucceed(tasks.Create(ctx, svc.Write, msgpack.EncodedJSON{
				"device": dev.Key.String(),
			}))
			data := MustSucceed(svc.Write.Read(ctx, db, key))
			Expect(data["state_rate"]).To(BeNumerically("==", 10))
		})

		It("Should apply scan config schema defaults to absent fields", func(
			ctx SpecContext,
		) {
			key := MustSucceed(tasks.Create(ctx, svc.Scan, msgpack.EncodedJSON{}))
			data := MustSucceed(svc.Scan.Read(ctx, db, key))
			Expect(data["rate"]).To(BeNumerically("==", 0.2))
			Expect(data["tcp_scan_multiplier"]).To(BeNumerically("==", 10))
		})

		It("Should return the read validation error for an invalid channel", func(
			ctx SpecContext,
		) {
			Expect(svc.Read.Prepare(ctx, db, uuid.New(), "", msgpack.EncodedJSON{
				"channels": []any{map[string]any{
					"type":              "thermocouple",
					"thermocouple_type": "BOGUS",
				}},
			})).Error().To(MatchError(ContainSubstring("invalid thermocouple_type: BOGUS")))
		})

		It("Should reject a negative channel past AIN127", func(ctx SpecContext) {
			Expect(svc.Read.Prepare(ctx, db, uuid.New(), "", msgpack.EncodedJSON{
				"channels": []any{map[string]any{"type": "analog", "neg_chan": 199}},
			})).Error().To(MatchError(ContainSubstring("neg_chan")))
		})

		DescribeTable(
			"Should reject an analog range that is not positive",
			func(ctx SpecContext, rng float64) {
				Expect(svc.Read.Prepare(ctx, db, uuid.New(), "", msgpack.EncodedJSON{
					"channels": []any{map[string]any{"type": "analog", "range": rng}},
				})).Error().To(MatchError(ContainSubstring("range")))
			},
			Entry("zero", 0.0),
			Entry("negative", -1.0),
		)

		readChannel := func(typ, port string, neg int) msgpack.EncodedJSON {
			return msgpack.EncodedJSON{
				"stream_rate": 10,
				"channels": []any{map[string]any{
					"type": typ, "port": port, "neg_chan": neg,
				}},
			}
		}

		DescribeTable(
			"Should accept the differential pair of a negative channel",
			func(ctx SpecContext, typ, port string, neg int) {
				MustSucceed(svc.Read.Prepare(
					ctx, db, uuid.New(), "", readChannel(typ, port, neg),
				))
			},
			Entry("base pair", "analog", "AIN2", 3),
			Entry("Mux80 pair", "analog", "AIN64", 72),
			Entry("thermocouple pair", "thermocouple", "AIN0", 1),
		)

		DescribeTable(
			"Should reject a negative channel that is not the differential pair",
			func(ctx SpecContext, typ, port string, neg int) {
				Expect(svc.Read.Prepare(
					ctx, db, uuid.New(), "", readChannel(typ, port, neg),
				)).Error().To(MatchError(ContainSubstring("neg_chan")))
			},
			Entry("wrong base pair", "analog", "AIN2", 5),
			Entry("odd base positive", "analog", "AIN3", 4),
			Entry("Mux80 negative half", "analog", "AIN56", 64),
			Entry("past AIN12", "analog", "AIN13", 14),
			Entry("thermocouple wrong pair", "thermocouple", "AIN0", 2),
		)

		It("Should bound the samples that one read holds", func(ctx SpecContext) {
			in := msgpack.EncodedJSON{
				"sample_rate": 1e9,
				"stream_rate": 1,
				"channels": []any{
					map[string]any{
						"type": "analog", "key": "a", "port": "AIN0",
					},
					map[string]any{
						"type": "analog", "key": "b", "port": "AIN1", "disabled": true,
					},
				},
			}
			By("Refusing the config in the generated validation")
			var parsed labjack.ReadConfig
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

		It("Should lower a stored range to the largest range of the model", func(
			ctx SpecContext,
		) {
			out := MustSucceed(MustSucceed(svc.Read.Decode(ctx, v2.Version,
				msgpack.EncodedJSON{
					"device": legacyKeys["T7"],
					"channels": []any{map[string]any{
						"type": "analog", "key": "ai", "port": "AIN0", "range": 20,
					}},
				},
			)).Normalize(ctx, db))
			Expect(out["channels"]).To(ConsistOf(
				HaveKeyWithValue("range", BeNumerically("==", 10)),
			))
		})

		DescribeTable(
			"Should fit an import to the model of its device",
			func(ctx SpecContext, version imex.Version) {
				key := legacyKeys["T8"]
				if version == versions.Latest {
					key = legacy.TypedKey(key).String()
				}
				out := MustSucceed(MustSucceed(svc.Read.Decode(ctx, version,
					msgpack.EncodedJSON{
						"device": key,
						"channels": []any{map[string]any{
							"type": "analog", "key": "ai", "port": "AIN0",
							"range": 10, "neg_chan": 1,
						}},
					},
				)).Normalize(ctx, db))
				Expect(out["channels"]).To(ConsistOf(SatisfyAll(
					HaveKeyWithValue("range", BeNumerically("==", 11)),
					Not(HaveKey("neg_chan")),
				)))
			},
			Entry("a v2 export", v2.Version),
			Entry("a current export", versions.Latest),
		)

		DescribeTable("Should import the outputs that share a command", func(
			ctx SpecContext, version imex.Version, disabled bool, reports int,
		) {
			channels := MustSucceed(
				channeltestutil.CreateVirtual(ctx, db, channelSvc, 3),
			)
			output := func(kind, port string, state channel.Key) map[string]any {
				return map[string]any{
					"type": kind, "key": port, "port": port,
					"cmd_channel": channels[0], "state_channel": state,
				}
			}
			decoded := MustSucceed(svc.Write.Decode(ctx, version, msgpack.EncodedJSON{
				"channels": []any{
					output("analog", "DAC0", channels[1]),
					output("digital", "DIO4", channels[2]),
				},
			}))
			name := "Valves " + uuid.New().String()
			var out msgpack.EncodedJSON
			Expect(db.WithTx(ctx, func(tx gorp.Tx) (err error) {
				out, err = decoded.Import(ctx, tx, name, imex.ImportOptions{
					Allows: func(access.Action, resource.ID) bool { return true },
				})
				return err
			})).To(Succeed())
			Expect(out["channels"]).To(HaveExactElements(
				HaveKeyWithValue("disabled", disabled),
				HaveKeyWithValue("disabled", false),
			))
			var all []status.Status[any]
			Expect(
				statusSvc.NewRetrieve[any]().Entries(&all).Exec(ctx, db),
			).To(Succeed())
			Expect(lo.Filter(all, func(s status.Status[any], _ int) bool {
				return s.Name == name &&
					strings.Contains(s.Description, "disabled: DAC0.")
			})).To(HaveLen(reports))
		},
			Entry("from v0.62", v3.Version, true, 1),
			Entry("from this version", versions.Latest, false, 0),
		)

		DescribeTable(
			"Should drop a thermocouple channel of a T4 on import",
			func(ctx SpecContext, version imex.Version) {
				key := legacyKeys["T4"]
				if version == versions.Latest {
					key = legacy.TypedKey(key).String()
				}
				out := MustSucceed(MustSucceed(svc.Read.Decode(ctx, version,
					msgpack.EncodedJSON{
						"device": key,
						"channels": []any{
							map[string]any{
								"type": "thermocouple", "key": "tc", "port": "AIN0",
							},
							map[string]any{
								"type": "digital", "key": "di", "port": "DIO4",
							},
						},
					},
				)).Normalize(ctx, db))
				Expect(out["channels"]).To(ConsistOf(HaveKeyWithValue("key", "di")))
			},
			Entry("a v2 export", v2.Version),
			Entry("a current export", versions.Latest),
		)

		DescribeTable(
			"Should clear a device that the Core does not hold on import",
			func(ctx SpecContext, version imex.Version) {
				out := MustSucceed(MustSucceed(svc.Read.Decode(ctx, version,
					msgpack.EncodedJSON{
						"device":      uuid.New().String(),
						"stream_rate": 10,
					},
				)).Normalize(ctx, db))
				Expect(out).ToNot(HaveKey("device"))
			},
			Entry("a v2 legacy key", v2.Version),
			Entry("a typed key", versions.Latest),
		)

		DescribeTable(
			"Should fit an import whose device the Core does not hold to a T7",
			func(ctx SpecContext, version imex.Version, rng, expected float64) {
				out := MustSucceed(MustSucceed(svc.Read.Decode(ctx, version,
					msgpack.EncodedJSON{
						"device":      uuid.New().String(),
						"stream_rate": 10,
						"channels": []any{map[string]any{
							"type": "analog", "key": "ai", "port": "AIN0",
							"range": rng,
						}},
					},
				)).Normalize(ctx, db))
				Expect(out).ToNot(HaveKey("device"))
				Expect(out["channels"]).To(ConsistOf(
					HaveKeyWithValue("range", BeNumerically("==", expected)),
				))
			},
			Entry("a v2 export between ranges", v2.Version, 4.5, 10.0),
			Entry("a current export between ranges", versions.Latest, 4.5, 10.0),
			Entry("a current export above the widest range",
				versions.Latest, 11.0, 10.0),
		)

		It("Should keep a device that the Core holds on import", func(
			ctx SpecContext,
		) {
			out := MustSucceed(MustSucceed(svc.Read.Decode(ctx, v2.Version,
				msgpack.EncodedJSON{"device": legacyKeys["T4"], "stream_rate": 10},
			)).Normalize(ctx, db))
			Expect(out["device"]).To(Equal(legacy.TypedKey(legacyKeys["T4"]).String()))
		})

		rangeConfig := func(model string, rng float64) msgpack.EncodedJSON {
			cfg := msgpack.EncodedJSON{
				"stream_rate": 10,
				"channels": []any{map[string]any{
					"type": "analog", "port": "AIN0", "range": rng,
				}},
			}
			if model != "" {
				cfg["device"] = legacy.TypedKey(legacyKeys[model]).String()
			}
			return cfg
		}

		DescribeTable(
			"Should accept an analog range the model of the device covers",
			func(ctx SpecContext, dev string, rng float64) {
				MustSucceed(svc.Read.Prepare(
					ctx, db, uuid.New(), "", rangeConfig(dev, rng),
				))
			},
			Entry("T7 at its largest range", "T7", 10.0),
			Entry("T8 at its largest range", "T8", 11.0),
			Entry("T4, whose ranges are fixed", "T4", 20.0),
			Entry("no device", "", 20.0),
		)

		DescribeTable(
			"Should reject an analog range above the largest range of the model",
			func(ctx SpecContext, dev string, rng float64) {
				Expect(svc.Read.Prepare(
					ctx, db, uuid.New(), "", rangeConfig(dev, rng),
				)).Error().To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring("channels.0.range")),
				))
			},
			Entry("T7", "T7", 10.5),
			Entry("T8", "T8", 12.0),
		)

		It("Should accept a disabled channel whose range is above the largest", func(
			ctx SpecContext,
		) {
			cfg := rangeConfig("T7", 10.5)
			cfg["channels"] = []any{map[string]any{
				"type": "analog", "port": "AIN0", "range": 10.5, "disabled": true,
			}}
			MustSucceed(svc.Read.Prepare(ctx, db, uuid.New(), "", cfg))
		})

		// Two thermocouples at 30,000,000 samples per read: a T7 reads one shared CJC
		// register and fits the bound with three registers, and a T8 reads a CJC
		// register per thermocouple and does not fit with four.
		thermocoupleConfig := func(model string) msgpack.EncodedJSON {
			return msgpack.EncodedJSON{
				"device":      legacy.TypedKey(legacyKeys[model]).String(),
				"sample_rate": 30_000_000,
				"stream_rate": 1,
				"channels": []any{
					map[string]any{"type": "thermocouple", "port": "AIN0"},
					map[string]any{"type": "thermocouple", "port": "AIN1"},
					map[string]any{"type": "analog", "port": "AIN2", "disabled": true},
				},
			}
		}

		It("Should count one CJC register for thermocouples that share it", func(
			ctx SpecContext,
		) {
			MustSucceed(
				svc.Read.Prepare(ctx, db, uuid.New(), "", thermocoupleConfig("T7")),
			)
		})

		It("Should count the CJC register of each thermocouple on a T8", func(
			ctx SpecContext,
		) {
			Expect(svc.Read.Prepare(
				ctx, db, uuid.New(), "", thermocoupleConfig("T8"),
			)).Error().To(MatchError(ContainSubstring(
				"sample_rate: must be at most 100,000,000 times the stream rate",
			)))
		})

		It("Should raise the stream rate of an older import until its registers fit",
			func(ctx SpecContext) {
				in := thermocoupleConfig("T8")
				in["sample_rate"] = 1e9
				older := MustSucceed(
					MustSucceed(svc.Read.Decode(ctx, svc.Read.Format().Version-1, in)).
						Normalize(ctx, db),
				)
				Expect(older["stream_rate"]).To(BeNumerically("~", 40, 1e-6))
				MustSucceed(svc.Read.Prepare(ctx, db, uuid.New(), "", older))
			},
		)

		It("Should lower a stored range above the largest range of the model on open",
			func(ctx SpecContext) {
				fresh := DeferClose(gorp.Wrap(memkv.New()))
				StartRun(fresh.Run)
				freshStatus := MustOpen(status.OpenService(ctx, status.ServiceConfig{
					DB: fresh,
				}))
				roles := MustOpen(role.OpenService(ctx, role.ServiceConfig{DB: fresh}))
				racks := MustOpen(rack.OpenService(ctx, rack.ServiceConfig{
					DB:      fresh,
					HostKey: 1,
					Status:  freshStatus,
					DriverRole: MustSucceed(
						racktestutil.CreateDriverRole(ctx, fresh, roles),
					),
				}))
				freshDevices := MustSucceed(device.OpenService(
					ctx,
					hardware.Config{DB: fresh, Status: freshStatus},
				))
				const t7Legacy, goneLegacy = "470010001", "470010002"
				const t8Legacy, t4Legacy = "470010003", "470010004"
				t7 := device.Device{
					Key:        legacy.TypedKey(t7Legacy),
					Name:       "T7",
					Rack:       racks.EmbeddedKey,
					Serial:     470010001,
					Connection: device.ConnectionUSB,
					Model:      device.ModelT7,
				}
				t8, t4 := t7, t7
				t8.Key, t8.Name, t8.Serial = legacy.TypedKey(t8Legacy), "T8", 470010003
				t8.Model = device.ModelT8
				t4.Key, t4.Name, t4.Serial = legacy.TypedKey(t4Legacy), "T4", 470010004
				t4.Model = device.ModelT4
				Expect(fresh.WithTx(ctx, func(tx gorp.Tx) error {
					w := freshDevices.NewWriter(tx)
					for _, d := range []*device.Device{&t7, &t8, &t4} {
						if err := w.Create(ctx, d); err != nil {
							return err
						}
					}
					return nil
				})).To(Succeed())
				Expect(freshDevices.Close()).To(Succeed())
				analog := v2.ReadChannel{Variant: v2.AnalogReadChannel{
					BaseReadChannel: v2.BaseReadChannel{Key: "ai", Port: "AIN0"},
					Range:           20,
					NegChan:         199,
					Scale:           task.Scale{Variant: task.NoneScale{}},
				}}
				stored := v2.ReadConfig{
					Key:      uuid.New(),
					Device:   t7Legacy,
					Channels: []v2.ReadChannel{analog},
				}
				orphan := v2.ReadConfig{
					Key:      uuid.New(),
					Device:   goneLegacy,
					Channels: []v2.ReadChannel{analog},
				}
				defaultAnalog := analog
				defaultAnalog.Variant = v2.AnalogReadChannel{
					Key: "ai", Port: "AIN0",
					Range:   10,
					NegChan: 1,
					Scale:   task.Scale{Variant: task.NoneScale{}},
				}
				onT8 := v2.ReadConfig{
					Key:      uuid.New(),
					Device:   t8Legacy,
					Channels: []v2.ReadChannel{defaultAnalog},
				}
				onT4 := v2.ReadConfig{
					Key:    uuid.New(),
					Device: t4Legacy,
					Channels: []v2.ReadChannel{
						{Variant: v2.ThermocoupleReadChannel{
							BaseReadChannel: v2.BaseReadChannel{
								Key:  "tc",
								Port: "AIN0",
							},
							NegChan: 199,
							Scale:   task.Scale{Variant: task.NoneScale{}},
						}},
						defaultAnalog,
					},
				}
				Expect(gorp.NewCreate[uuid.UUID, *v2.ReadConfig]().
					Entries(&[]*v2.ReadConfig{&stored, &orphan, &onT8, &onT4}).
					Exec(ctx, fresh)).To(Succeed())
				writeConfig := func(dev string) v2.WriteConfig {
					var cfg v2.WriteConfig
					cfg.Key, cfg.Device, cfg.StateRate = uuid.New(), dev, 10
					return cfg
				}
				storedWrite := writeConfig(t7Legacy)
				orphanWrite := writeConfig(goneLegacy)
				Expect(gorp.NewCreate[uuid.UUID, *v2.WriteConfig]().
					Entries(&[]*v2.WriteConfig{&storedWrite, &orphanWrite}).
					Exec(ctx, fresh)).To(Succeed())
				MustOpen(labjack.OpenService(ctx, labjack.ServiceConfig{
					DB:     fresh,
					Status: freshStatus,
					Scale: MustOpen(
						scale.OpenService(ctx, scale.ServiceConfig{DB: fresh}),
					),
				}))
				retrieve := func(key uuid.UUID) labjack.ReadConfig {
					GinkgoHelper()
					var got labjack.ReadConfig
					Expect(
						gorp.BindValue(gorp.NewRetrieve[uuid.UUID, *labjack.ReadConfig]().
							Where(gorp.MatchKeys[uuid.UUID, *labjack.ReadConfig](key)),
							&got).
							Exec(ctx, fresh),
					).To(Succeed())
					return got
				}
				got := retrieve(stored.Key)
				Expect(got.Device).To(HaveValue(Equal(t7.Key)))
				Expect(got.Channels[0].Variant).To(
					HaveField("Range", BeNumerically("==", 10)),
				)
				By("Fitting a config on a T8 to the ranges of a T8")
				Expect(retrieve(onT8.Key).Channels).To(ConsistOf(HaveField(
					"Variant", SatisfyAll(
						HaveField("Range", BeNumerically("==", 11)),
						HaveField("NegChan", BeNil()),
					),
				)))
				By("Dropping the thermocouple channel of a config on a T4")
				Expect(retrieve(onT4.Key).Channels).To(ConsistOf(
					HaveField("Variant", HaveField("Key", "ai")),
				))
				By("Clearing the device of a config whose device has no typed row")
				Expect(retrieve(orphan.Key).Device).To(BeNil())
				By("Keying and clearing the devices of write configs the same way")
				retrieveWrite := func(key uuid.UUID) labjack.WriteConfig {
					GinkgoHelper()
					var got labjack.WriteConfig
					Expect(
						gorp.BindValue(gorp.NewRetrieve[uuid.UUID, *labjack.WriteConfig]().
							Where(gorp.MatchKeys[uuid.UUID, *labjack.WriteConfig](key)),
							&got).
							Exec(ctx, fresh),
					).To(Succeed())
					return got
				}
				Expect(retrieveWrite(storedWrite.Key).Device).
					To(HaveValue(Equal(t7.Key)))
				Expect(retrieveWrite(orphanWrite.Key).Device).To(BeNil())
			})

		DescribeTable(
			"Should lift a v2 negative channel",
			func(ctx SpecContext, ch map[string]any, expected types.GomegaMatcher) {
				ch["type"], ch["key"] = "analog", "ai"
				out := MustSucceed(MustSucceed(svc.Read.Decode(ctx, v2.Version,
					msgpack.EncodedJSON{"channels": []any{ch}},
				)).Normalize(ctx, db))
				Expect(out["channels"]).To(ConsistOf(expected))
			},
			Entry("ground", map[string]any{"neg_chan": 199}, Not(HaveKey("neg_chan"))),
			Entry("absent", map[string]any{}, Not(HaveKey("neg_chan"))),
			Entry(
				"pair",
				map[string]any{"port": "AIN2", "neg_chan": 3},
				HaveKeyWithValue("neg_chan", BeNumerically("==", 3)),
			),
		)

		DescribeTable(
			"Should reconcile a stored channel that breaks the channel rules",
			func(ctx SpecContext, ch map[string]any, expected types.GomegaMatcher) {
				ch["type"], ch["key"] = "analog", "ai"
				out := MustSucceed(MustSucceed(svc.Read.Decode(ctx, v2.Version,
					msgpack.EncodedJSON{"channels": []any{ch}},
				)).Normalize(ctx, db))
				Expect(out["channels"]).To(ConsistOf(expected))
			},
			Entry(
				"a negative channel that is not the pair",
				map[string]any{"port": "AIN2", "neg_chan": 5},
				HaveKeyWithValue("neg_chan", BeNumerically("==", 3)),
			),
			Entry(
				"a negative channel on a port with no pair",
				map[string]any{"port": "AIN3", "neg_chan": 4},
				Not(HaveKey("neg_chan")),
			),
			Entry(
				"a negative range",
				map[string]any{"range": -1},
				HaveKeyWithValue("range", BeNumerically("==", 10)),
			),
		)

		It("Should map a v2 backlog count of 0 to absent", func(ctx SpecContext) {
			out := MustSucceed(MustSucceed(svc.Read.Decode(ctx, v2.Version,
				msgpack.EncodedJSON{"device_scan_backlog_warn_on_count": 0},
			)).Normalize(ctx, db))
			Expect(out).ToNot(HaveKey("device_scan_backlog_warn_on_count"))
		})

		It("Should give an absent v2 TCP scan multiplier the default", func(
			ctx SpecContext,
		) {
			out := MustSucceed(MustSucceed(svc.Scan.Decode(ctx, v2.Version,
				msgpack.EncodedJSON{},
			)).Normalize(ctx, db))
			Expect(out["tcp_scan_multiplier"]).To(BeNumerically("==", 10))
		})

		It("Should reject a scan backlog count of 0", func(ctx SpecContext) {
			Expect(svc.Read.Prepare(ctx, db, uuid.New(), "", msgpack.EncodedJSON{
				"device_scan_backlog_warn_on_count": 0,
			})).Error().To(MatchError(ContainSubstring(
				"device_scan_backlog_warn_on_count",
			)))
		})
	})
	Describe("Explicit zeros", func() {
		It("Should keep a thermocouple CJC slope of 0", func(ctx SpecContext) {
			key := MustSucceed(tasks.Create(ctx, svc.Read, msgpack.EncodedJSON{
				"device": dev.Key.String(),
				"channels": []any{map[string]any{
					"type":      "thermocouple",
					"key":       "tc",
					"port":      "AIN0",
					"cjc_slope": 0,
				}},
			}))
			data := MustSucceed(svc.Read.Read(ctx, db, key))
			Expect(data["channels"]).To(ConsistOf(
				HaveKeyWithValue("cjc_slope", BeNumerically("==", 0)),
			))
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
		Entry(
			"too many samples per read",
			1e17,
			1.0,
			"sample_rate: must be at most 100,000,000 times the stream rate",
		),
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
	)

	Describe("Points", func() {
		DescribeTable("Should name the input that a cold junction reads",
			func(ctx SpecContext, source string, needs []string) {
				key := MustSucceed(tasks.Create(ctx, svc.Read, msgpack.EncodedJSON{
					"device": dev.Key,
					"channels": []any{map[string]any{
						"key": "a", "type": "thermocouple", "port": "AIN2",
						"channel": MustSucceed(
							channeltestutil.CreateVirtual(ctx, db, channelSvc, 1),
						)[0],
						"cjc_source": source,
					}},
				}))
				points := MustSucceed(svc.Read.Points(ctx, db, key))
				Expect(points).To(HaveLen(1))
				Expect(points[0].Needs).To(Equal(needs))
			},
			Entry("an analog input", "AIN5", []string{"AIN5"}),
			Entry("the sensor of the device", "TEMPERATURE_DEVICE_K", nil),
		)

		DescribeTable("Should give the other name of a digital line",
			func(ctx SpecContext, port string, names []string) {
				key := MustSucceed(tasks.Create(ctx, svc.Read, msgpack.EncodedJSON{
					"device": dev.Key,
					"channels": []any{
						map[string]any{"key": "a", "type": "digital", "port": port},
					},
				}))
				points := MustSucceed(svc.Read.Points(ctx, db, key))
				Expect(points).To(HaveLen(1))
				Expect(points[0].Names).To(Equal(names))
			},
			Entry("the first line", "DIO0", []string{"FIO0"}),
			Entry("the last line before a group", "DIO7", []string{"FIO7"}),
			Entry("the first line of a group", "DIO8", []string{"EIO0"}),
			Entry("a CIO line", "DIO19", []string{"CIO3"}),
			Entry("a MIO line", "DIO22", []string{"MIO2"}),
			Entry("a terminal", "EIO0", []string{"DIO8"}),
			Entry("another port", "AIN2", nil),
			Entry("no line number", "DIO", nil),
		)

		var channels channel.Keys
		BeforeEach(func(ctx SpecContext) {
			channels = MustSucceed(
				channeltestutil.CreateVirtual(ctx, db, channelSvc, 5),
			)
		})

		It("Should return the port that a read task reads each channel from", func(
			ctx SpecContext,
		) {
			key := MustSucceed(tasks.Create(ctx, svc.Read, msgpack.EncodedJSON{
				"device": dev.Key,
				"channels": []any{
					map[string]any{
						"key":     "a",
						"type":    "analog",
						"port":    "AIN0",
						"channel": channels[0],
						"raw":     map[string]any{"channel": channels[3]},
					},
					map[string]any{
						"key":     "b",
						"type":    "thermocouple",
						"port":    "AIN2",
						"channel": channels[1],
						"raw":     map[string]any{"channel": channels[4]},
					},
					map[string]any{
						"key":      "c",
						"type":     "digital",
						"port":     "DIO4",
						"channel":  channels[2],
						"disabled": true,
					},
					map[string]any{"key": "d", "type": "digital", "port": "DIO5"},
				},
			}))
			id := device.ResourceID(dev.Key)
			Expect(svc.Read.Points(ctx, db, key)).To(Equal([]config.Point{
				{Entry: "a", Channel: channels[0], Device: id, Address: "AIN0"},
				{Entry: "a", Channel: channels[3], Device: id, Address: "AIN0"},
				{Entry: "b", Channel: channels[1], Device: id, Address: "AIN2"},
				{Entry: "b", Channel: channels[4], Device: id, Address: "AIN2"},
				{
					Entry: "c", Channel: channels[2], Device: id, Address: "DIO4",
					Names: []string{"FIO4"}, Disabled: true,
				},
				{
					Entry: "d", Device: id, Address: "DIO5",
					Names: []string{"FIO5"},
				},
			}))
		})

		It("Should return the port that a write task drives for the command channel "+
			"and the state channel", func(ctx SpecContext) {
			key := MustSucceed(tasks.Create(ctx, svc.Write, msgpack.EncodedJSON{
				"device": dev.Key,
				"channels": []any{
					map[string]any{
						"key":           "a",
						"type":          "analog",
						"port":          "DAC0",
						"cmd_channel":   channels[0],
						"state_channel": channels[1],
					},
					map[string]any{
						"key":           "b",
						"type":          "digital",
						"port":          "DIO4",
						"cmd_channel":   channels[2],
						"state_channel": channels[3],
						"disabled":      true,
					},
				},
			}))
			id := device.ResourceID(dev.Key)
			Expect(svc.Write.Points(ctx, db, key)).To(Equal([]config.Point{
				{Entry: "a", Channel: channels[0], Device: id, Address: "DAC0"},
				{Entry: "a", Channel: channels[1], Device: id, Address: "DAC0"},
				{
					Entry: "b", Channel: channels[2], Device: id, Address: "DIO4",
					Names: []string{"FIO4"}, Disabled: true,
				},
				{
					Entry: "b", Channel: channels[3], Device: id, Address: "DIO4",
					Names: []string{"FIO4"}, Disabled: true,
				},
			}))
		})

		Describe("Place", func() {
			port := func(value string) patch.Set {
				return patch.Set{Path: []string{"port"}, Value: value}
			}
			read := func(ctx SpecContext) uuid.UUID {
				GinkgoHelper()
				return MustSucceed(tasks.Create(ctx, svc.Read, msgpack.EncodedJSON{
					"device": dev.Key,
					"channels": []any{
						map[string]any{
							"key":  "volts",
							"type": "analog",
							"port": "AIN0",
						},
						map[string]any{
							"key":      "pair",
							"type":     "analog",
							"port":     "AIN2",
							"neg_chan": 3,
						},
						map[string]any{
							"key": "tc", "type": "thermocouple", "port": "AIN4",
							"neg_chan": 5,
						},
						map[string]any{
							"key":  "switch",
							"type": "digital",
							"port": "DIO4",
						},
					},
				}))
			}
			write := func(ctx SpecContext) uuid.UUID {
				GinkgoHelper()
				return MustSucceed(tasks.Create(ctx, svc.Write, msgpack.EncodedJSON{
					"device": dev.Key,
					"channels": []any{
						map[string]any{
							"key":  "volts",
							"type": "analog",
							"port": "DAC0",
						},
						map[string]any{
							"key":  "valve",
							"type": "digital",
							"port": "DIO5",
						},
					},
				}))
			}

			DescribeTable("Should return the edits that move an input",
				func(ctx SpecContext, entry, to string, edits ...patch.Set) {
					Expect(svc.Read.Place(ctx, db, read(ctx), config.Point{
						Entry: entry, Address: to,
					})).To(HaveField("Edits", Equal(edits)))
				},
				Entry("an analog input", "volts", "AIN9", port("AIN9")),
				Entry("a digital input", "switch", "DIO7", port("DIO7")),
				Entry("a number alone", "volts", "9", port("AIN9")),
				Entry("a number alone of a digital input", "switch", "7", port("DIO7")),
				Entry("a number with a zero in front", "volts", "AIN09", port("AIN9")),
				Entry(
					"a differential input, with its pair", "pair", "AIN6", port("AIN6"),
					patch.Set{Path: []string{"neg_chan"}, Value: uint16(7)},
				),
				Entry(
					"a differential thermocouple, with its pair", "tc", "AIN8",
					port("AIN8"),
					patch.Set{Path: []string{"neg_chan"}, Value: uint16(9)},
				),
			)

			on := func(model string) resource.ID {
				return device.ResourceID(legacy.TypedKey(legacyKeys[model]))
			}

			DescribeTable("Should move an input to a port that the model has",
				func(ctx SpecContext, model, entry, to string) {
					Expect(MustSucceed(svc.Read.Place(ctx, db, read(ctx), config.Point{
						Entry: entry, Address: to, Device: on(model),
					})).Edits).To(Or(BeEmpty(), ContainElement(port(to))))
				},
				Entry("the last analog input of a T4", "T4", "volts", "AIN11"),
				Entry("the first digital port of a T4", "T4", "switch", "DIO4"),
				Entry("a port of a T7 on a Mux80", "T7", "volts", "AIN127"),
				Entry("the last digital port of a T7", "T7", "switch", "DIO22"),
				Entry("the last analog input of a T8", "T8", "volts", "AIN7"),
				Entry("a pair of a T7", "T7", "pair", "AIN48"),
				Entry("a thermocouple on a T7", "T7", "tc", "AIN6"),
			)

			DescribeTable("Should refuse an input that the model cannot take",
				func(ctx SpecContext, model, entry, to, message string) {
					Expect(svc.Read.Place(ctx, db, read(ctx), config.Point{
						Entry: entry, Address: to, Device: on(model),
					})).Error().To(SatisfyAll(
						MatchError(validate.ErrValidation),
						MatchError(ContainSubstring(message)),
					))
				},
				Entry("past the analog inputs of a T4", "T4", "volts", "12",
					"a T4 has no port AIN12"),
				Entry("below the digital ports of a T4", "T4", "switch", "DIO0",
					"a T4 has no port DIO0"),
				Entry("between the analog inputs of a T7", "T7", "volts", "AIN20",
					"a T7 has no port AIN20"),
				Entry("past the analog inputs of a T8", "T8", "volts", "AIN8",
					"a T8 has no port AIN8"),
				Entry("a thermocouple on the same port of a T4", "T4", "tc", "AIN4",
					"a T4 reads no thermocouples"),
				Entry("a differential input on a T4", "T4", "pair", "AIN2",
					"a differential input, and a T4 has none"),
			)

			Describe("On a device of another model", func() {
				// place puts an entry of a task on a device of the model from where it
				// is, as when the device becomes one of the model onto.
				place := func(
					ctx SpecContext,
					from, onto, address string,
					entry map[string]any,
				) (config.Fit, error) {
					GinkgoHelper()
					var store config.Store = svc.Read
					if strings.HasPrefix(address, "DAC") {
						store = svc.Write
					}
					e := map[string]any{"key": "a", "port": address}
					maps.Copy(e, entry)
					key := MustSucceed(tasks.Create(ctx, store, msgpack.EncodedJSON{
						"device": on(from).Key, "channels": []any{e},
					}))
					return store.Place(ctx, db, key, config.Point{
						Entry: "a", Address: address, Device: on(onto),
					})
				}
				volts := func(rng float64) map[string]any {
					return map[string]any{"type": "analog", "range": rng}
				}
				const (
					bits     = "coarser readings (12-bit)"
					isolated = "not isolated from the other inputs"
				)
				set := func(field string, value any) patch.Set {
					return patch.Set{Path: []string{field}, Value: value}
				}

				DescribeTable("Should fit an entry and say what it loses",
					func(
						ctx SpecContext,
						from, onto, address string,
						entry map[string]any,
						expected config.Fit,
					) {
						Expect(
							place(ctx, from, onto, address, entry),
						).To(Equal(expected))
					},
					Entry("nothing, from a T7 to a T8", "T7", "T8", "AIN0", volts(10),
						config.Fit{}),
					Entry("nothing, for a digital input", "T8", "T4", "DIO4",
						map[string]any{"type": "digital"}, config.Fit{}),
					Entry("the resolution, on a T4", "T7", "T4", "AIN3", volts(10),
						config.Fit{Notes: []string{bits}}),
					Entry("the range and the isolation of a T8", "T8", "T7", "AIN0",
						volts(11), config.Fit{
							Edits: []patch.Set{set("range", 10.0)},
							Notes: []string{"up to 10 V, not 11 V", isolated},
						}),
					Entry("a T8 range that a T4 has no setting for", "T8", "T4", "AIN0",
						volts(11), config.Fit{
							Notes: []string{"up to 10 V, not 11 V", isolated, bits},
						}),
					Entry("a small range on a low voltage input of a T4",
						"T7", "T4", "AIN5", volts(1), config.Fit{
							Notes: []string{"0 to 2.5 V only", bits},
						}),
					Entry("a large range on a low voltage input, which needs a pick",
						"T7", "T4", "AIN11", volts(10), config.Fit{
							Notes:   []string{"0 to 2.5 V only", bits},
							Confirm: "AIN11 of a T4 reads 0 to 2.5 V",
						}),
					Entry("the pair, which a T8 has on one input", "T7", "T8", "AIN2",
						map[string]any{"type": "analog", "range": 10, "neg_chan": 3},
						config.Fit{
							Edits: []patch.Set{set("neg_chan", nil)},
							Notes: []string{
								"the minus lead goes to the minus terminal of the " +
									"same input",
							},
						}),
					Entry("the span of a T8 output", "T8", "T7", "DAC0",
						map[string]any{"type": "analog"},
						config.Fit{Notes: []string{"0 to 5 V, not 0 to 10 V"}}),
					Entry("nothing, for the output of a T7", "T7", "T4", "DAC0",
						map[string]any{"type": "analog"}, config.Fit{}),
					Entry("nothing, for a thermocouple with the sensor of the device",
						"T7", "T8", "AIN0", map[string]any{
							"type":       "thermocouple",
							"cjc_source": "TEMPERATURE_DEVICE_K",
						}, config.Fit{}),
				)

				DescribeTable("Should refuse an entry that no port can take",
					func(
						ctx SpecContext,
						onto string,
						entry map[string]any,
						message string,
					) {
						Expect(place(ctx, "T7", onto, "AIN0", entry)).Error().
							To(SatisfyAll(
								MatchError(validate.ErrValidation),
								MatchError(config.ErrNoAddress),
								MatchError(ContainSubstring(message)),
							))
					},
					Entry("a thermocouple on a T4", "T4",
						map[string]any{"type": "thermocouple"},
						"a T4 reads no thermocouples"),
					Entry("a differential input on a T4", "T4",
						map[string]any{"type": "analog", "neg_chan": 1},
						"a differential input, and a T4 has none"),
					Entry("a cold junction in the air at a T8", "T8", map[string]any{
						"type": "thermocouple", "cjc_source": "TEMPERATURE_AIR_K",
					}, "a T8 has no air temperature sensor"),
					Entry("a cold junction on a port that a T8 lacks", "T8",
						map[string]any{"type": "thermocouple", "cjc_source": "AIN12"},
						"its cold junction is AIN12, which a T8 does not have"),
				)

				It("Should say that another port could take an entry", func(
					ctx SpecContext,
				) {
					Expect(place(ctx, "T7", "T8", "AIN12", volts(10))).Error().
						To(SatisfyAll(
							MatchError(ContainSubstring("a T8 has no port AIN12")),
							Not(MatchError(config.ErrNoAddress)),
						))
				})
			})

			It("Should refuse an output that the model has no port for", func(
				ctx SpecContext,
			) {
				Expect(svc.Write.Place(ctx, db, write(ctx), config.Point{
					Entry: "volts", Address: "DAC2", Device: on("T7"),
				})).Error().To(MatchError(ContainSubstring("a T7 has no port DAC2")))
			})

			DescribeTable("SameTerminal should return the other port on the terminal",
				func(ctx SpecContext, model, address string, expected ...string) {
					at := config.Point{Device: on(model), Address: address}
					Expect(svc.Read.SameTerminal(ctx, db, at)).
						To(HaveExactElements(expected))
					Expect(svc.Write.SameTerminal(ctx, db, at)).
						To(HaveExactElements(expected))
				},
				Entry("the digital port of an analog input", "T4", "AIN4", "DIO4"),
				Entry("the analog input of a digital port", "T4", "DIO11", "AIN11"),
				Entry("an analog input with its own terminal", "T4", "AIN3"),
				Entry("a digital port with its own terminal", "T4", "DIO12"),
				Entry("an address that is no port", "T4", "AIN"),
				Entry("another model", "T7", "AIN4"),
			)

			DescribeTable("Should return the edit that moves an output",
				func(ctx SpecContext, entry, to string) {
					Expect(svc.Write.Place(ctx, db, write(ctx), config.Point{
						Entry: entry, Address: to,
					})).To(HaveField("Edits", Equal([]patch.Set{port(to)})))
				},
				Entry("an analog output", "volts", "DAC1"),
				Entry("a digital output", "valve", "DIO6"),
			)

			It("Should return no edits for an entry that is already on its port", func(
				ctx SpecContext,
			) {
				for store, key := range map[config.Store]uuid.UUID{
					svc.Read: read(ctx), svc.Write: write(ctx),
				} {
					for _, p := range MustSucceed(store.Points(ctx, db, key)) {
						Expect(
							store.Place(ctx, db, key, p),
						).To(HaveField("Edits", BeEmpty()))
					}
				}
			})

			DescribeTable(
				"Should refuse a port that an input cannot use",
				func(ctx SpecContext, entry, to, message string) {
					Expect(svc.Read.Place(ctx, db, read(ctx), config.Point{
						Entry: entry, Address: to,
					})).Error().To(SatisfyAll(
						MatchError(validate.ErrValidation),
						MatchError(ContainSubstring(message)),
					))
				},
				Entry(
					"an analog input on a digital port",
					"volts",
					"DIO4",
					"AIN ports",
				),
				Entry(
					"a digital input on an analog port",
					"switch",
					"AIN0",
					"DIO ports",
				),
				Entry("a port with no number", "volts", "AIN", "AIN ports"),
				Entry("no port", "volts", "", "AIN ports"),
				Entry(
					"a differential input on a port with no pair", "pair", "AIN1",
					"AIN1 has no differential pair",
				),
			)

			DescribeTable(
				"Should refuse a port that an output cannot use",
				func(ctx SpecContext, entry, to, message string) {
					Expect(svc.Write.Place(ctx, db, write(ctx), config.Point{
						Entry: entry, Address: to,
					})).Error().To(MatchError(ContainSubstring(message)))
				},
				Entry(
					"an analog output on a digital port",
					"volts",
					"DIO5",
					"DAC ports",
				),
				Entry(
					"a digital output on an analog port",
					"valve",
					"DAC0",
					"DIO ports",
				),
			)

			It("Should return an error for an entry that the config lacks", func(
				ctx SpecContext,
			) {
				at := config.Point{Entry: "gone", Address: "AIN9"}
				Expect(svc.Read.Place(ctx, db, read(ctx), at)).Error().
					To(MatchError(query.ErrNotFound))
				Expect(svc.Write.Place(ctx, db, write(ctx), at)).Error().
					To(MatchError(query.ErrNotFound))
			})
		})
	})
})
