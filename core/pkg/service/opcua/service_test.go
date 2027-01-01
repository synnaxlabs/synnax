// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package opcua_test

import (
	"context"
	"encoding/json/v2"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/opcua"
	"github.com/synnaxlabs/synnax/pkg/service/opcua/server"
	"github.com/synnaxlabs/synnax/pkg/service/opcua/versions"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/scale"
	scaletestutil "github.com/synnaxlabs/synnax/pkg/service/scale/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	secrettestutil "github.com/synnaxlabs/synnax/pkg/service/secret/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	tasktestutil "github.com/synnaxlabs/synnax/pkg/service/task/testutil"
	"github.com/synnaxlabs/x/curve"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/patch"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Service", func() {
	var (
		svc        *opcua.Service
		scales     *scale.Service
		channelSvc *channel.Service
		racks      *rack.Service
		tasks      *tasktestutil.Tasks
	)
	BeforeEach(func(ctx SpecContext) {
		statusSvc := MustOpen(status.OpenService(ctx, status.ServiceConfig{
			DB: db,
		}))
		groupSvc := channeltestutil.OpenGroups(ctx, db)
		channelSvc = channeltestutil.OpenService(ctx, node, statusSvc, groupSvc)
		secrets := secrettestutil.OpenService(
			ctx,
			db,
			secret.ServiceConfig{EncryptionKey: secretsKey},
		)
		scales = MustOpen(scale.OpenService(ctx, scale.ServiceConfig{DB: db}))
		svc = MustOpen(opcua.OpenService(ctx, opcua.ServiceConfig{
			DB:      db,
			Status:  statusSvc,
			Secret:  secrets,
			Channel: channelSvc,
			Certificate: MustOpen(
				certificate.OpenService(ctx, certificate.ServiceConfig{
					DB:      db,
					Secret:  secrets,
					Status:  statusSvc,
					Rack:    1,
					HostKey: node.Identity.HostKey,
				}),
			),
			Scale: scales,
		}))
		roles := MustOpen(role.OpenService(ctx, role.ServiceConfig{DB: db}))
		racks = MustOpen(rack.OpenService(ctx, rack.ServiceConfig{
			DB:         db,
			HostKey:    node.Identity.HostKey,
			Status:     statusSvc,
			DriverRole: MustSucceed(racktestutil.CreateDriverRole(ctx, db, roles)),
			// No Driver reports for the rack, so a check would overwrite statuses.
			HealthCheckInterval: telem.Hour,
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
				Expect(opcua.OpenService(ctx, opcua.ServiceConfig{})).Error().
					To(MatchError(ContainSubstring(field + ": must be non-nil")))
			},
			Entry("db", "db"),
			Entry("status", "status"),
			Entry("secret", "secret"),
			Entry("certificate", "certificate"),
			Entry("channel", "channel"),
			Entry("scale", "scale"),
		)
	})

	DescribeTable(
		"Should fit the default of an absent rate to the rate that is set",
		func(ctx SpecContext, in msgpack.EncodedJSON, sample, stream telem.Rate) {
			By("Decoding JSON")
			var fromJSON opcua.ReadConfig
			Expect(json.Unmarshal(MustSucceed(json.Marshal(in)), &fromJSON)).
				To(Succeed())
			Expect(fromJSON.SampleRate).To(Equal(sample))
			Expect(fromJSON.StreamRate).To(Equal(stream))
			By("Decoding msgpack")
			var fromMsgpack opcua.ReadConfig
			Expect(msgpack.Unmarshal(MustSucceed(msgpack.Marshal(in)), &fromMsgpack)).
				To(Succeed())
			Expect(fromMsgpack.SampleRate).To(Equal(sample))
			Expect(fromMsgpack.StreamRate).To(Equal(stream))
			By("Storing both rates on a save")
			key := MustSucceed(tasks.Create(ctx, svc.Read, in))
			data := MustSucceed(svc.Read.Read(ctx, db, key))
			Expect(data["sample_rate"]).To(BeNumerically("==", float64(sample)))
			Expect(data["stream_rate"]).To(BeNumerically("==", float64(stream)))
		},
		Entry("neither rate", msgpack.EncodedJSON{}, telem.Rate(50), telem.Rate(25)),
		Entry(
			"sample rate below the default stream rate",
			msgpack.EncodedJSON{"sample_rate": 2},
			telem.Rate(2),
			telem.Rate(2),
		),
		Entry(
			"sample rate above the default stream rate",
			msgpack.EncodedJSON{"sample_rate": 100},
			telem.Rate(100),
			telem.Rate(25),
		),
		Entry(
			"stream rate above the default sample rate",
			msgpack.EncodedJSON{"stream_rate": 80},
			telem.Rate(80),
			telem.Rate(80),
		),
		Entry(
			"equal rates",
			msgpack.EncodedJSON{"sample_rate": 2, "stream_rate": 2},
			telem.Rate(2),
			telem.Rate(2),
		),
	)

	Describe("A stream rate above the sample rate", func() {
		const message = "stream_rate: must be less than or equal to the sample rate"
		pair := msgpack.EncodedJSON{"sample_rate": 2, "stream_rate": 25}
		set := func(field string, value any) []patch.Cursor {
			GinkgoHelper()
			return []patch.Cursor{MustSucceed(patch.Begin(patch.Set{
				Path: []string{"config", field}, Value: value,
			})).Next()}
		}

		It("Should not pass a create", func(ctx SpecContext) {
			Expect(svc.Read.Prepare(ctx, db, uuid.New(), "", pair)).Error().
				To(And(MatchError(validate.ErrValidation), MatchError(message)))
		})

		It("Should not pass an edit of one rate", func(ctx SpecContext) {
			key := MustSucceed(tasks.Create(ctx, svc.Read, msgpack.EncodedJSON{}))
			Expect(svc.Read.Edit(ctx, db, key, "", set("sample_rate", 2.0))).Error().
				To(MatchError(message))
		})

		It("Should not pass an import", func(ctx SpecContext) {
			decoded := MustSucceed(svc.Read.Decode(ctx, versions.Latest, pair))
			data := MustSucceed(decoded.Import(ctx, db, "", imex.ImportOptions{}))
			Expect(svc.Read.Prepare(ctx, db, uuid.New(), "", data)).Error().
				To(MatchError(message))
		})

		It("Should name only a rate that is out of its own bounds", func(
			ctx SpecContext,
		) {
			Expect(svc.Read.Prepare(ctx, db, uuid.New(), "", msgpack.EncodedJSON{
				"stream_rate": 2e9,
			})).Error().To(MatchError(
				"stream_rate: must be less than or equal to 1e+09",
			))
		})

		It("Should pass under array sampling, which has no stream rate", func(
			ctx SpecContext,
		) {
			key := MustSucceed(tasks.Create(ctx, svc.Read, msgpack.EncodedJSON{
				"sample_rate": 2,
				"stream_rate": 25,
				"sampling":    msgpack.EncodedJSON{"type": "array", "size": 2},
			}))
			data := MustSucceed(svc.Read.Read(ctx, db, key))
			Expect(data["stream_rate"]).To(BeNumerically("==", 25))
		})

		It("Should convert, open, and accept a fix from an older Core", func(
			ctx SpecContext,
		) {
			key := MustSucceed(tasks.Create(ctx, svc.Read, msgpack.EncodedJSON{}))
			rec := MustSucceed(svc.Read.Convert(ctx, db, key, "", pair))
			Expect(rec.Write(ctx, db)).To(Succeed())
			data := MustSucceed(svc.Read.Read(ctx, db, key))
			Expect(data["sample_rate"]).To(BeNumerically("==", 2))
			Expect(data["stream_rate"]).To(BeNumerically("==", 25))
			fixed, _ := MustSucceed2(
				svc.Read.Edit(ctx, db, key, "", set("stream_rate", 1.0)),
			)
			Expect(MustSucceed(fixed.Data())["stream_rate"]).
				To(BeNumerically("==", 1))
		})

		It("Should fit the default that a removal of a rate leaves", func(
			ctx SpecContext,
		) {
			key := MustSucceed(tasks.Create(ctx, svc.Read, msgpack.EncodedJSON{
				"sample_rate": 2, "stream_rate": 1,
			}))
			edited, _ := MustSucceed2(
				svc.Read.Edit(ctx, db, key, "", set("stream_rate", nil)),
			)
			Expect(MustSucceed(edited.Data())["stream_rate"]).
				To(BeNumerically("==", 2))
		})
	})

	It("Should change the config hash with the scale of an enabled channel", func(
		ctx SpecContext,
	) {
		key := MustSucceed(scaletestutil.Create(ctx, db, scales, ""))
		create := func(ctx context.Context, disabled bool) task.Key {
			GinkgoHelper()
			return MustSucceed(tasks.Create(ctx, svc.Read, msgpack.EncodedJSON{
				"channels": []any{map[string]any{
					"key": "a", "node_id": "ns=2;i=1", "data_type": "float32",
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

	It("Should bound the samples that one read holds", func(ctx SpecContext) {
		in := msgpack.EncodedJSON{
			"sample_rate": 1e9,
			"stream_rate": 1,
			"channels": []any{
				map[string]any{"key": "a", "node_id": "ns=2;i=1"},
				map[string]any{"key": "b", "node_id": "ns=2;i=2", "disabled": true},
			},
		}
		By("Refusing the config in the generated validation")
		var parsed opcua.ReadConfig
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

	Describe("Normalize", func() {
		DescribeTable("Should lift an unversioned read config to array sampling",
			func(ctx SpecContext, in msgpack.EncodedJSON, size int) {
				out := MustSucceed(
					MustSucceed(svc.Read.Decode(ctx, 0, in)).Normalize(ctx, db),
				)
				Expect(out["sampling"]).To(And(
					HaveKeyWithValue("type", "array"),
					HaveKeyWithValue("size", BeNumerically("==", size)),
				))
			},
			Entry("a present array sampling",
				msgpack.EncodedJSON{
					"array_mode": false,
					"sampling":   map[string]any{"type": "array", "size": 24},
				},
				24,
			),
			Entry("a present array sampling below the minimum size",
				msgpack.EncodedJSON{
					"sampling": map[string]any{"type": "array", "size": 0},
				},
				1,
			),
			Entry("a present array sampling with a negative size",
				msgpack.EncodedJSON{
					"sampling": map[string]any{"type": "array", "size": -4},
				},
				1,
			),
			Entry("the flat array fields",
				msgpack.EncodedJSON{"arrayMode": true, "arraySize": 24},
				24,
			),
			Entry("the flat array fields below the minimum size",
				msgpack.EncodedJSON{"arrayMode": true, "arraySize": -4},
				1,
			),
		)

		It("Should reject an unversioned read config with an unknown sampling", func(
			ctx SpecContext,
		) {
			Expect(svc.Read.Decode(ctx, 0, msgpack.EncodedJSON{
				"sampling": map[string]any{"type": "burst"},
			})).Error().To(MatchError(validate.ErrValidation))
		})
	})

	Describe("Stores", func() {
		It("Should expose one store per OPC UA task type", func() {
			stores := svc.Stores()
			types := make([]string, len(stores))
			for i, s := range stores {
				types[i] = s.Type()
			}
			Expect(types).To(ConsistOf(
				"opc_read",
				"opc_write",
				"opc_scan",
			))
		})
	})

	Describe("Write", func() {
		It("Should store a decoded read config under the given key", func(
			ctx SpecContext,
		) {
			var conn server.Connection
			conn.SetDefaults()
			conn.Endpoint = "opc.tcp://localhost:4840"
			srv := server.Server{
				Rack:       racks.EmbeddedKey,
				Name:       "Pump PLC",
				Connection: conn,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Servers.NewWriter(tx).Create(ctx, &srv)
			})).To(Succeed())
			ch := MustSucceed(channeltestutil.CreateVirtual(ctx, db, channelSvc, 1))[0]
			key := MustSucceed(tasks.Create(ctx, svc.Read, msgpack.EncodedJSON{
				"device":      srv.Key.String(),
				"sample_rate": 25,
				"channels": []any{map[string]any{
					"key":     "chan-1",
					"node_id": "NS=2;I=8",
					"channel": ch,
				}},
			}))
			data := MustSucceed(svc.Read.Read(ctx, db, key))
			Expect(data["key"]).To(Equal(key.String()))
			Expect(data["device"]).To(Equal(srv.Key.String()))
			Expect(data["sample_rate"]).To(BeNumerically("==", 25))
		})

		It("Should apply read config schema defaults to absent fields", func(
			ctx SpecContext,
		) {
			key := MustSucceed(tasks.Create(ctx, svc.Read, msgpack.EncodedJSON{}))
			data := MustSucceed(svc.Read.Read(ctx, db, key))
			Expect(data["sample_rate"]).To(BeNumerically("==", 50))
			Expect(data["stream_rate"]).To(BeNumerically("==", 25))
			Expect(data["sampling"]).To(Equal(map[string]any{"type": "unary"}))
		})

		It("Should apply write channel schema defaults to absent fields", func(
			ctx SpecContext,
		) {
			key := MustSucceed(tasks.Create(ctx, svc.Write, msgpack.EncodedJSON{
				"channels": []any{map[string]any{"key": "chan-1"}},
			}))
			data := MustSucceed(svc.Write.Read(ctx, db, key))
			Expect(data["channels"]).To(HaveExactElements(SatisfyAll(
				HaveKeyWithValue("node_name", ""),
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
			second := map[string]any{"key": "b", "node_id": "NS=2;I=2"}
			second["disabled"] = disabled
			cfg := msgpack.EncodedJSON{
				"sample_rate": 6e7,
				"stream_rate": 1.0,
				"channels": []any{
					map[string]any{"key": "a", "node_id": "NS=2;I=1"},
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

	It("Should accept a zero stream rate under array sampling", func(ctx SpecContext) {
		Expect(svc.Read.Prepare(ctx, db, uuid.New(), "", msgpack.EncodedJSON{
			"sample_rate": 10,
			"stream_rate": 0,
			"sampling":    map[string]any{"type": "array", "size": 1},
		})).Error().ToNot(HaveOccurred())
	})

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
			ctx, svc.Scan.Format().Version, in,
		)).Normalize(ctx, db))
		Expect(svc.Scan.Prepare(ctx, db, uuid.New(), "", current)).
			Error().To(MatchError(saveErr.Error()))
		By("Lowering the rate of an older import to 1 GHz")
		older := MustSucceed(MustSucceed(svc.Scan.Decode(
			ctx, svc.Scan.Format().Version-1, in,
		)).Normalize(ctx, db))
		Expect(older["rate"]).To(BeNumerically("==", 1e9))
	})

	Describe("Points", func() {
		var (
			channels channel.Keys
			srv      server.Server
		)
		BeforeEach(func(ctx SpecContext) {
			channels = MustSucceed(
				channeltestutil.CreateVirtual(ctx, db, channelSvc, 2),
			)
			var conn server.Connection
			conn.SetDefaults()
			conn.Endpoint = "opc.tcp://localhost:4840"
			srv = server.Server{
				Rack:       racks.EmbeddedKey,
				Name:       uuid.New().String(),
				Connection: conn,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Servers.NewWriter(tx).Create(ctx, &srv)
			})).To(Succeed())
		})

		slots := func(
			ctx SpecContext,
			store config.Store,
			cfg msgpack.EncodedJSON,
		) ([]config.Slot, error) {
			GinkgoHelper()
			key := MustSucceed(tasks.Create(ctx, store, cfg))
			return store.Slots(ctx, db, key)
		}

		It("Should return the slots of a read task", func(ctx SpecContext) {
			factors := []scale.Scale{{
				Name:  uuid.New().String(),
				Curve: curve.Curve{Variant: curve.LinearCurve{Slope: 2}},
			}}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return scales.NewWriter(tx).CreateMany(ctx, factors)
			})).To(Succeed())
			found := MustSucceed(slots(ctx, svc.Read, msgpack.EncodedJSON{
				"device": srv.Key,
				"channels": []any{
					map[string]any{
						"key": "a", "node_id": "NS=2;S=T", "node_name": "Pump temp",
						"data_type": "int16", "scale": factors[0].Key,
						"raw": map[string]any{"channel": 0},
					},
					map[string]any{
						"key":       "b",
						"node_id":   "NS=2;S=T",
						"field":     "On",
						"node_name": "Pump",
						"name":      "pump_on",
						"data_type": "uint8",
						"disabled":  true,
						"channel":   channels[0],
					},
				},
			}))
			Expect(found).To(HaveLen(3))
			Expect(found[0].Accepts).To(Equal(config.FloatTypes()))
			Expect(found[2].Accepts).To(Equal(config.SwitchTypes()))
			found[0].Accepts, found[2].Accepts = nil, nil
			Expect(found).To(Equal([]config.Slot{
				{
					Default:      "Pump_temp",
					Entry:        "Pump temp (NS=2;S=T)",
					DataType:     telem.Float64T,
					Path:         []string{"channels", "a", "channel"},
					Position:     []string{"channels", "0", "channel"},
					NamePosition: []string{"channels", "0", "name"},
					Exclusive:    true,
					Scale:        &factors[0].Key,
				},
				{
					Entry:     "the raw reading of Pump temp (NS=2;S=T)",
					Path:      []string{"channels", "a", "raw", "channel"},
					Position:  []string{"channels", "0", "raw", "channel"},
					Exclusive: true,
					RawOf:     true,
					Scale:     &factors[0].Key,
				},
				{
					Name:         "pump_on",
					Default:      "Pump",
					Entry:        "On of Pump (NS=2;S=T)",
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

		It("Should return the slots of a write task", func(ctx SpecContext) {
			found := MustSucceed(slots(ctx, svc.Write, msgpack.EncodedJSON{
				"device": srv.Key,
				"channels": []any{map[string]any{
					"key": "a", "node_id": "NS=2;S=V", "node_name": "2nd valve",
					"data_type": "string",
				}},
			}))
			Expect(found).To(Equal([]config.Slot{{
				Default:      "_2nd_valve_cmd",
				Entry:        "2nd valve (NS=2;S=V)",
				DataType:     telem.StringT,
				Accepts:      []telem.DataType{telem.StringT},
				Misfit:       config.MisfitKeep,
				Exclusive:    true,
				Command:      true,
				Path:         []string{"channels", "a", "cmd_channel"},
				Position:     []string{"channels", "0", "cmd_channel"},
				NamePosition: []string{"channels", "0", "name"},
			}}))
		})

		read := func() config.Store { return svc.Read }
		write := func() config.Store { return svc.Write }
		const noType telem.DataType = ""

		// Each case is an entry of type stored with a channel of type held, or with no
		// channel when held is empty.
		DescribeTable("Should give an entry with no type the type of its channel",
			func(
				ctx SpecContext,
				store func() config.Store,
				stored, held, expected telem.DataType,
				accepts []telem.DataType,
			) {
				ch := map[string]any{"key": "a", "node_id": "NS=2;S=V", "name": "valve"}
				if stored != "" {
					ch["data_type"] = stored
				}
				if held != "" {
					c := channel.Channel{
						Name:     channeltestutil.UniqueChannelName(),
						DataType: held,
						Virtual:  true,
					}
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return channelSvc.NewWriter(tx).Create(ctx, &c)
					})).To(Succeed())
					ch["channel"], ch["cmd_channel"] = c.Key(), c.Key()
				}
				found := MustSucceed(slots(ctx, store(), msgpack.EncodedJSON{
					"device": srv.Key, "channels": []any{ch},
				}))
				Expect(found).To(HaveLen(1))
				Expect(found[0].DataType).To(Equal(expected))
				Expect(found[0].Accepts).To(Equal(accepts))
			},
			Entry("a read of a boolean", read, noType, telem.BooleanT, telem.BooleanT,
				config.SwitchTypes()),
			Entry("a read of an integer", read, noType, telem.Int16T, telem.Int16T,
				config.AnalogTypes()),
			Entry("a read of a float", read, noType, telem.Float64T, telem.Float64T,
				config.FloatTypes()),
			Entry("a read of a string", read, noType, telem.StringT, telem.StringT,
				[]telem.DataType{telem.StringT}),
			Entry("a read of JSON", read, noType, telem.JSONT, telem.JSONT,
				[]telem.DataType{telem.JSONT}),
			Entry("a read with no channel", read, noType, noType, telem.Float32T,
				config.FloatTypes()),
			Entry("a write of a boolean", write, noType, telem.BooleanT, telem.BooleanT,
				config.SwitchTypes()),
			Entry("a write with no channel", write, noType, noType, telem.Float32T,
				config.AnalogTypes()),
			Entry("a float node on an integer channel", read, telem.Float32T,
				telem.Int16T, telem.Float32T, config.FloatTypes()),
			Entry("an integer node on a float channel", read, telem.Int16T,
				telem.Float64T, telem.Int16T, config.AnalogTypes()),
			Entry("a float command on an integer channel", write, telem.Float32T,
				telem.Int16T, telem.Float32T, config.AnalogTypes()),
		)

		It("Should ask for a name when an entry and its node have none", func(
			ctx SpecContext,
		) {
			for _, store := range []config.Store{svc.Read, svc.Write} {
				found := MustSucceed(slots(ctx, store, msgpack.EncodedJSON{
					"device": srv.Key,
					"channels": []any{map[string]any{
						"key": "a", "node_id": "NS=2;S=V", "data_type": "float32",
					}},
				}))
				Expect(found).To(HaveLen(1))
				Expect(found[0].Default).To(BeEmpty())
				Expect(found[0].Unnamed).To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(
						`channels.0.name: enter a name for the channel of node "NS=2;S=V"`,
					)),
				))
			}
		})

		It("Should refuse the slots of a task with no server", func(ctx SpecContext) {
			for _, store := range []config.Store{svc.Read, svc.Write} {
				Expect(slots(ctx, store, msgpack.EncodedJSON{})).Error().
					To(MatchError(ContainSubstring("device: choose a server")))
			}
		})

		DescribeTable("Should return the node that a task reads or writes each "+
			"channel at",
			func(ctx SpecContext, store func() config.Store, channelField string) {
				key := MustSucceed(tasks.Create(ctx, store(), msgpack.EncodedJSON{
					"device": srv.Key,
					"channels": []any{
						map[string]any{
							"key":        "a",
							"node_id":    "NS=2;I=8",
							channelField: channels[0],
						},
						map[string]any{
							"key":        "b",
							"node_id":    "NS=2;S=Valve",
							channelField: channels[1],
							"disabled":   true,
						},
						map[string]any{"key": "c", "node_id": "NS=2;I=9"},
					},
				}))
				id := server.ResourceID(srv.Key)
				Expect(store().Points(ctx, db, key)).To(Equal([]config.Point{
					{Entry: "a", Channel: channels[0], Device: id, Address: "NS=2;I=8"},
					{
						Entry:    "b",
						Channel:  channels[1],
						Device:   id,
						Address:  "NS=2;S=Valve",
						Disabled: true,
					},
					{Entry: "c", Device: id, Address: "NS=2;I=9"},
				}))
			},
			Entry("read", func() config.Store { return svc.Read }, "channel"),
			Entry("write", func() config.Store { return svc.Write }, "cmd_channel"),
		)

		DescribeTable("Should return the edit that moves an entry to another node",
			func(ctx SpecContext, store func() config.Store) {
				key := MustSucceed(tasks.Create(ctx, store(), msgpack.EncodedJSON{
					"device": srv.Key,
					"channels": []any{
						map[string]any{"key": "a", "node_id": "NS=2;I=8"},
					},
				}))
				at := config.Point{Entry: "a", Address: "NS=2;I=8"}
				Expect(
					store().Place(ctx, db, key, at),
				).To(HaveField("Edits", BeEmpty()))
				at.Address = "NS=3;I=1"
				Expect(store().Place(ctx, db, key, at)).
					To(HaveField("Edits", Equal([]patch.Set{{
						Path: []string{"node_id"}, Value: at.Address,
					}})))
			},
			Entry("read", func() config.Store { return svc.Read }),
			Entry("write", func() config.Store { return svc.Write }),
		)

		It("Should return the node of the raw readings of a channel", func(
			ctx SpecContext,
		) {
			key := MustSucceed(tasks.Create(ctx, svc.Read, msgpack.EncodedJSON{
				"device": srv.Key,
				"channels": []any{map[string]any{
					"key":     "a",
					"node_id": "NS=2;I=8",
					"channel": channels[0],
					"raw":     map[string]any{"channel": channels[1]},
				}},
			}))
			id := server.ResourceID(srv.Key)
			Expect(svc.Read.Points(ctx, db, key)).To(Equal([]config.Point{
				{Entry: "a", Channel: channels[0], Device: id, Address: "NS=2;I=8"},
				{Entry: "a", Channel: channels[1], Device: id, Address: "NS=2;I=8"},
			}))
		})
	})
})
