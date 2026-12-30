// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package kafka_test

import (
	"context"
	"encoding/json/v2"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	. "github.com/synnaxlabs/alamos/testutil"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/enumeration"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	icdtestutil "github.com/synnaxlabs/synnax/pkg/service/icd/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/kafka"
	v1 "github.com/synnaxlabs/synnax/pkg/service/kafka/versions/v1"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	"github.com/synnaxlabs/x/payload"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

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

	// stageRecords stores a config that the task named name owns, with records staged
	// as v1.ReadMigration stages them.
	stageRecords := func(
		ctx SpecContext,
		name string,
		records ...v1.InlineRecord,
	) uuid.UUID {
		GinkgoHelper()
		key := uuid.New()
		Expect(gorp.WrapWriter[uuid.UUID, *kafka.ReadConfig](db).Set(
			ctx,
			&kafka.ReadConfig{Key: key, Topics: []kafka.ReadTopic{{
				Key:     "t1",
				Name:    "plant",
				Records: []kafka.ReadRecord{},
			}}},
		)).To(Succeed())
		b := MustSucceed(json.Marshal(v1.InlineRead{Topic: "plant", Records: records}))
		Expect(db.Set(ctx, v1.StagedRecordsKVKey(key), b)).To(Succeed())
		names[key] = name
		return key
	}
	// stage stages one record whose field has enums as its enum values.
	stage := func(ctx SpecContext, name string, enums ...payload.EnumEntry) uuid.UUID {
		GinkgoHelper()
		return stageRecords(ctx, name, v1.InlineRecord{
			Key:       "r1",
			RecordKey: "pump",
			Fields: []v1.ReadField{{
				Key:        "level",
				Name:       "level",
				Pointer:    "/level",
				DataType:   telem.Float64T,
				EnumValues: enums,
			}},
		})
	}
	run := func(ctx SpecContext) error {
		return db.WithTx(ctx, func(tx gorp.Tx) error {
			return kafkaSvc.ICDMigration(lookup).Run(ctx, tx, alamos.Instrumentation{})
		})
	}
	read := func(ctx SpecContext, key uuid.UUID) kafka.ReadConfig {
		GinkgoHelper()
		var cfg kafka.ReadConfig
		Expect(gorp.BindValue(gorp.NewRetrieve[uuid.UUID, *kafka.ReadConfig]().
			Where(gorp.MatchKeys[uuid.UUID, *kafka.ReadConfig](key)), &cfg).
			Exec(ctx, db)).To(Succeed())
		return cfg
	}

	It("Should move the staged records of each config into an ICD named after its task",
		func(ctx SpecContext) {
			name := uuid.New().String()
			key := stage(ctx, name)
			Expect(run(ctx)).To(Succeed())
			Expect(asked).To(Equal([][]uuid.UUID{{key}}))
			Expect(db.Get(v1.StagedRecordsKVKey(key))).Error().
				To(MatchError(query.ErrNotFound))
			cfg := read(ctx, key)
			Expect(cfg.Inline).To(BeNil())
			Expect(cfg.Topics).To(HaveLen(1))
			records := cfg.Topics[0].Records
			Expect(records).To(HaveLen(1))
			Expect(records[0].RecordKey).To(Equal("pump"))
			var ic icd.ICD
			Expect(icdSvc.NewRetrieve().
				Where(icd.MatchKeys(records[0].ICD)).
				Entry(&ic).
				Exec(ctx, db)).To(Succeed())
			Expect(ic.Name).To(Equal(name))
			Expect(ic.Messages).To(HaveLen(1))
			Expect(ic.Messages[0].Name).To(Equal("pump"))
		},
	)

	It("Should give a staged field with enum values states", func(ctx SpecContext) {
		key := stage(
			ctx,
			"Tank",
			payload.EnumEntry{Label: "LOW", Value: 1},
			payload.EnumEntry{Label: "HIGH", Value: 2},
		)
		Expect(run(ctx)).To(Succeed())
		var ic icd.ICD
		Expect(icdSvc.NewRetrieve().
			Where(icd.MatchKeys(read(ctx, key).Topics[0].Records[0].ICD)).
			Entry(&ic).
			Exec(ctx, db)).To(Succeed())
		p, ok := ic.Messages[0].Payload.Variant.(icd.JSONPayload)
		level := MustBeOK(p, ok).Fields[0]
		icdtestutil.ExpectStates(
			ctx,
			db,
			enumerationSvc,
			level,
			"Tank: level",
			enumeration.Entry{Value: 1, Name: "LOW"},
			enumeration.Entry{Value: 2, Name: "HIGH"},
		)
	})

	Describe("Disabled fields", func() {
		var on, off channel.Channel
		BeforeEach(func(ctx SpecContext) {
			on = createChannel(ctx, telem.Float64T)
			off = createChannel(ctx, telem.Float64T)
		})
		field := func(pointer string, ch channel.Key, disabled bool) v1.ReadField {
			return v1.ReadField{
				Key:      pointer,
				Name:     pointer,
				Pointer:  pointer,
				DataType: telem.Float64T,
				Channel:  ch,
				Disabled: disabled,
			}
		}
		channelsOf := func(bindings []icd.ReadBinding) []channel.Key {
			return lo.Map(bindings, func(b icd.ReadBinding, _ int) channel.Key {
				return b.Channel
			})
		}
		// lift moves records into an ICD, and returns the records of the config.
		lift := func(ctx SpecContext, records ...v1.InlineRecord) []kafka.ReadRecord {
			GinkgoHelper()
			key := stageRecords(ctx, uuid.New().String(), records...)
			Expect(run(ctx)).To(Succeed())
			return read(ctx, key).Topics[0].Records
		}

		It("Should keep the channel of a disabled field beside an enabled one", func(
			ctx SpecContext,
		) {
			rm := lift(ctx, v1.InlineRecord{Key: "r1", Fields: []v1.ReadField{
				field("/on", on.Key(), false), field("/off", off.Key(), true),
			}})[0].Messages[0]
			Expect(channelsOf(rm.Bindings)).To(Equal([]channel.Key{on.Key()}))
			Expect(channelsOf(rm.DisabledBindings)).To(Equal([]channel.Key{off.Key()}))
		})

		It("Should keep the channel of the only field of a record, which it disables",
			func(ctx SpecContext) {
				records := lift(
					ctx,
					v1.InlineRecord{Key: "r1", Fields: []v1.ReadField{
						field("/on", on.Key(), false),
					}},
					v1.InlineRecord{
						Key:       "r2",
						RecordKey: "pump",
						Fields:    []v1.ReadField{field("/off", off.Key(), true)},
					},
				)
				Expect(records[0].Disabled).To(BeFalse())
				Expect(records[1].Disabled).To(BeTrue())
				rm := records[1].Messages[0]
				Expect(rm.Bindings).To(BeEmpty())
				Expect(channelsOf(rm.DisabledBindings)).
					To(Equal([]channel.Key{off.Key()}))
			},
		)

		It("Should drop a channel that does not exist", func(ctx SpecContext) {
			rm := lift(ctx, v1.InlineRecord{Key: "r1", Fields: []v1.ReadField{
				field("/on", on.Key(), false), field("/gone", 999999, true),
			}})[0].Messages[0]
			Expect(channelsOf(rm.Bindings)).To(Equal([]channel.Key{on.Key()}))
			Expect(rm.DisabledBindings).To(BeEmpty())
		})
	})
})

var _ = Describe("WriteICDMigration", func() {
	var (
		// names holds the task names that the lookup returns.
		names map[uuid.UUID]string
		// asked holds the keys of each lookup call.
		asked  [][]uuid.UUID
		lookup config.TaskNames
		ins    alamos.Instrumentation
		// logs holds the warnings that the migration logs.
		logs *observer.ObservedLogs
	)
	BeforeEach(func() {
		names, asked = map[uuid.UUID]string{}, nil
		ins, logs = ObservedInstrumentation(zapcore.WarnLevel)
		lookup = func(
			_ context.Context,
			_ gorp.Tx,
			keys []uuid.UUID,
		) (map[uuid.UUID]string, error) {
			asked = append(asked, keys)
			return names, nil
		}
	})

	// stage stores a config that the task named name owns, with one channel that does
	// not exist, staged as v1.WriteMigration stages it. The channel has enums as its
	// enum values.
	stage := func(ctx SpecContext, name string, enums ...payload.EnumEntry) uuid.UUID {
		GinkgoHelper()
		key := uuid.New()
		Expect(gorp.WrapWriter[uuid.UUID, *kafka.WriteConfig](db).Set(
			ctx,
			&kafka.WriteConfig{Key: key, Targets: []kafka.WriteTarget{}},
		)).To(Succeed())
		b := MustSucceed(json.Marshal(v1.InlineWrite{
			Topic:     "plant",
			RecordKey: v1.RecordKeyChannelName,
			Record: v1.Record{
				ValuePointer:     "/value",
				TimestampPointer: new("/time"),
				TimeFormat:       payload.TimeFormatUnixMs,
			},
			Channels: []v1.WriteChannel{{
				Key:        "c1",
				Channel:    7,
				JSONType:   payload.JSONTypeNumber,
				EnumValues: enums,
			}},
		}))
		Expect(db.Set(ctx, v1.StagedChannelsKVKey(key), b)).To(Succeed())
		names[key] = name
		return key
	}
	run := func(ctx SpecContext) error {
		return db.WithTx(ctx, func(tx gorp.Tx) error {
			return kafkaSvc.WriteICDMigration(lookup).Run(ctx, tx, ins)
		})
	}
	read := func(ctx SpecContext, key uuid.UUID) kafka.WriteConfig {
		GinkgoHelper()
		var cfg kafka.WriteConfig
		Expect(gorp.BindValue(gorp.NewRetrieve[uuid.UUID, *kafka.WriteConfig]().
			Where(gorp.MatchKeys[uuid.UUID, *kafka.WriteConfig](key)), &cfg).
			Exec(ctx, db)).To(Succeed())
		return cfg
	}

	It("Should move the staged channels of each config into targets of an ICD",
		func(ctx SpecContext) {
			name := uuid.New().String()
			key := stage(ctx, name)
			Expect(run(ctx)).To(Succeed())
			Expect(asked).To(Equal([][]uuid.UUID{{key}}))
			Expect(db.Get(v1.StagedChannelsKVKey(key))).Error().
				To(MatchError(query.ErrNotFound))
			cfg := read(ctx, key)
			Expect(cfg.Inline).To(BeNil())
			Expect(cfg.Targets).To(HaveLen(1))
			t := cfg.Targets[0]
			Expect(t.Topic).To(Equal("plant"))
			var ic icd.ICD
			Expect(icdSvc.NewRetrieve().
				Where(icd.MatchKeys(t.ICD)).
				Entry(&ic).
				Exec(ctx, db)).To(Succeed())
			Expect(ic.Name).To(Equal(name))
			Expect(ic.Messages).To(HaveLen(1))
			Expect(t.Message.Message).To(Equal(ic.Messages[0].Key))
			Expect(logs.FilterMessage("changed a Kafka task field to v1").All()).To(
				HaveExactElements(WithTransform(
					func(e observer.LoggedEntry) map[string]any { return e.ContextMap() },
					SatisfyAll(
						HaveKeyWithValue("config", key.String()),
						HaveKeyWithValue("field", "record.timestamp_pointer"),
						HaveKeyWithValue(
							"change",
							"the field sends the time of the write, not the time of "+
								"the sample",
						),
					),
				)),
			)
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
		var ic icd.ICD
		Expect(icdSvc.NewRetrieve().
			Where(icd.MatchKeys(read(ctx, key).Targets[0].ICD)).
			Entry(&ic).
			Exec(ctx, db)).To(Succeed())
		p, ok := ic.Messages[0].Payload.Variant.(icd.JSONPayload)
		value := MustBeOK(p, ok).Fields[0]
		icdtestutil.ExpectStates(
			ctx,
			db,
			enumerationSvc,
			value,
			"Valves: value",
			enumeration.Entry{Value: 1, Name: "OPEN"},
			enumeration.Entry{Value: 0, Name: "SHUT"},
		)
	})
})
