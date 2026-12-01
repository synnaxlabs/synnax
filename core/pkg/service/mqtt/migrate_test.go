// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package mqtt_test

import (
	"context"
	"encoding/json/v2"
	"math"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/enumeration"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/mqtt"
	v1 "github.com/synnaxlabs/synnax/pkg/service/mqtt/versions/v1"
	v3 "github.com/synnaxlabs/synnax/pkg/service/mqtt/versions/v3"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	secrettestutil "github.com/synnaxlabs/synnax/pkg/service/secret/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	taskv3 "github.com/synnaxlabs/synnax/pkg/service/task/versions/v3"
	"github.com/synnaxlabs/x/payload"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

var _ = Describe("ReadMigration", func() {
	It(
		"Should give a read field with enum values states of an enumeration it creates, "+
			"and log each change at the path of the field in its config",
		func(ctx SpecContext) {
			node := testutil.NewNode(ctx)
			db := node.DB
			old := v1.ReadConfig{
				Key: uuid.New(),
				Entries: []v1.ReadEntry{{Variant: v1.PlainReadEntry{
					BaseReadEntry: v1.BaseReadEntry{Key: "e1"},
					Topic:         "plant/tank",
					Fields: []v1.ReadField{{
						Key:      "f1",
						Name:     "level",
						Pointer:  "/level",
						DataType: telem.Float64T,
						EnumValues: []payload.EnumEntry{
							{Label: "LOW", Value: 1},
							{Label: "HIGH", Value: 2},
							{Label: "BAD", Value: math.NaN()},
						},
					}},
				}}},
			}
			Expect(gorp.WrapWriter[uuid.UUID, v1.ReadConfig](db).Set(ctx, old)).
				To(Succeed())
			Expect(gorp.WrapWriter[taskv3.Key, taskv3.Task](db).Set(ctx, taskv3.Task{
				Key:  old.Key,
				Name: "Tank",
				Type: "mqtt_read",
			})).To(Succeed())
			MustOpen(label.OpenService(ctx, label.ServiceConfig{DB: db}))
			statuses := MustOpen(status.OpenService(ctx, status.ServiceConfig{DB: db}))
			enumerations := MustOpen(enumeration.OpenService(
				ctx,
				enumeration.ServiceConfig{DB: db},
			))
			icds := MustOpen(icd.OpenService(ctx, icd.ServiceConfig{
				DB:          db,
				ImEx:        imex.NewService(),
				Enumeration: enumerations,
			}))
			roles := MustOpen(role.OpenService(ctx, role.ServiceConfig{DB: db}))
			racks := MustOpen(rack.OpenService(ctx, rack.ServiceConfig{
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
			core, logs := observer.New(zapcore.WarnLevel)
			MustOpen(mqtt.OpenService(ctx, mqtt.ServiceConfig{
				Instrumentation: alamos.New("test", alamos.WithLogger(MustSucceed(
					alamos.NewLogger(alamos.LoggerConfig{ZapLogger: zap.New(core)}),
				))),
				DB: db,
				Channel: MustOpen(channel.OpenService(ctx, channel.ServiceConfig{
					Channel: node.Channel,
					TS:      node.Storage.TS,
					DB:      db,
					HostKey: node.Identity.HostKey,
					Status:  statuses,
				})),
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
			var cfg mqtt.ReadConfig
			Expect(gorp.NewRetrieve[uuid.UUID, mqtt.ReadConfig]().
				Where(gorp.MatchKeys[uuid.UUID, mqtt.ReadConfig](old.Key)).
				Entry(&cfg).
				Exec(ctx, db)).To(Succeed())
			plain, ok := cfg.Entries[0].Variant.(mqtt.PlainReadEntry)
			Expect(ok).To(BeTrue())
			var ic icd.ICD
			Expect(icds.NewRetrieve().
				Where(icd.MatchKeys(plain.ICD)).
				Entry(&ic).
				Exec(ctx, db)).To(Succeed())
			level := ic.Messages[0].Payload.Variant.(icd.JSONPayload).Fields[0]
			st := icd.StatesOf(level)
			Expect(st).ToNot(BeNil())
			var made enumeration.Enumeration
			Expect(enumerations.NewRetrieve().
				Where(enumeration.MatchKeys(st.Enumeration)).
				Entry(&made).
				Exec(ctx, db)).To(Succeed())
			Expect(made.Name).To(Equal("Tank: level"))
			Expect(made.Entries).To(HaveExactElements(
				SatisfyAll(HaveField("Value", 1.0), HaveField("Name", "LOW")),
				SatisfyAll(HaveField("Value", 2.0), HaveField("Name", "HIGH")),
			))
			Expect(st.Words).To(Equal([]icd.Word{
				{Text: "LOW", Entry: made.Entries[0].Key},
				{Text: "HIGH", Entry: made.Entries[1].Key},
			}))
			logged := logs.FilterField(zap.String(
				"change",
				`enum label "BAD" was dropped: its value NaN is not finite`,
			)).All()
			Expect(logged).To(HaveLen(1))
			Expect(logged[0].ContextMap()).To(HaveKeyWithValue(
				"field",
				"entries.0.fields.0",
			))
		},
	)
})

var _ = Describe("ICDMigration", func() {
	var (
		// names holds the task names that the lookup returns.
		names map[uuid.UUID]string
		// asked holds the keys of each lookup call.
		asked  [][]uuid.UUID
		lookup config.TaskNames
	)
	BeforeEach(func() {
		names, asked = map[uuid.UUID]string{}, nil
		lookup = func(
			_ context.Context,
			_ gorp.Tx,
			keys []uuid.UUID,
		) (map[uuid.UUID]string, error) {
			asked = append(asked, keys)
			return names, nil
		}
	})

	// stage stores a config that the task named name owns, with its plain target staged
	// as v3.WriteMigration stages it. Its channel has enums as its enum values.
	stage := func(ctx SpecContext, name string, enums ...payload.EnumEntry) uuid.UUID {
		GinkgoHelper()
		key := uuid.New()
		Expect(gorp.WrapWriter[uuid.UUID, mqtt.WriteConfig](db).Set(
			ctx,
			mqtt.WriteConfig{Key: key, Targets: []mqtt.WriteTarget{}},
		)).To(Succeed())
		b := MustSucceed(json.Marshal(v3.InlineWrite{
			Targets: []v3.InlineTarget{{
				Key:   "plant/valve/set",
				Topic: "plant/valve/set",
				Qos:   v3.QoSAtLeastOnce,
				Channel: v3.ChannelField{
					Pointer:    "/value",
					JSONType:   payload.JSONTypeNumber,
					DataType:   telem.Float64T,
					EnumValues: enums,
				},
			}},
		}))
		Expect(db.Set(ctx, v3.StagedTargetsKVKey(key), b)).To(Succeed())
		names[key] = name
		return key
	}
	run := func(ctx SpecContext) error {
		return db.WithTx(ctx, func(tx gorp.Tx) error {
			return mqttSvc.ICDMigration(lookup).Run(ctx, tx, alamos.Instrumentation{})
		})
	}
	read := func(ctx SpecContext, key uuid.UUID) mqtt.WriteConfig {
		GinkgoHelper()
		var cfg mqtt.WriteConfig
		Expect(gorp.NewRetrieve[uuid.UUID, mqtt.WriteConfig]().
			Where(gorp.MatchKeys[uuid.UUID, mqtt.WriteConfig](key)).
			Entry(&cfg).
			Exec(ctx, db)).To(Succeed())
		return cfg
	}

	It("Should move the staged targets of each config into an ICD named after its task",
		func(ctx SpecContext) {
			key := stage(ctx, "Valves")
			Expect(run(ctx)).To(Succeed())
			Expect(asked).To(Equal([][]uuid.UUID{{key}}))
			Expect(db.Get(v3.StagedTargetsKVKey(key))).Error().
				To(MatchError(query.ErrNotFound))
			cfg := read(ctx, key)
			Expect(cfg.Inline).To(BeNil())
			Expect(cfg.Targets).To(HaveLen(1))
			plain, ok := cfg.Targets[0].Variant.(mqtt.PlainWriteTarget)
			Expect(ok).To(BeTrue())
			Expect(plain.Topic).To(Equal("plant/valve/set"))
			var ic icd.ICD
			Expect(icdSvc.NewRetrieve().
				Where(icd.MatchKeys(plain.ICD)).
				Entry(&ic).
				Exec(ctx, db)).To(Succeed())
			Expect(ic.Name).To(Equal("Valves"))
			Expect(ic.Messages).To(HaveLen(1))
			Expect(ic.Messages[0].Name).To(Equal("plant/valve/set"))
		},
	)

	It("Should give a staged channel with enum values states", func(ctx SpecContext) {
		key := stage(
			ctx,
			"Valves",
			payload.EnumEntry{Label: "OPEN", Value: 1},
			payload.EnumEntry{Label: "SHUT", Value: 0},
		)
		Expect(run(ctx)).To(Succeed())
		plain, ok := read(ctx, key).Targets[0].Variant.(mqtt.PlainWriteTarget)
		Expect(ok).To(BeTrue())
		var ic icd.ICD
		Expect(icdSvc.NewRetrieve().
			Where(icd.MatchKeys(plain.ICD)).
			Entry(&ic).
			Exec(ctx, db)).To(Succeed())
		st := icd.StatesOf(ic.Messages[0].Payload.Variant.(icd.JSONPayload).Fields[0])
		Expect(st).ToNot(BeNil())
		var made enumeration.Enumeration
		Expect(enumerationSvc.NewRetrieve().
			Where(enumeration.MatchKeys(st.Enumeration)).
			Entry(&made).
			Exec(ctx, db)).To(Succeed())
		Expect(made.Name).To(Equal("Valves: value"))
		Expect(st.Words).To(Equal([]icd.Word{
			{Text: "OPEN", Entry: made.Entries[0].Key},
			{Text: "SHUT", Entry: made.Entries[1].Key},
		}))
	})
})
