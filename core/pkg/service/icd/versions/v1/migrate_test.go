// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v1_test

import (
	"encoding/json/v2"
	"io/fs"
	"math"
	"os"
	"strings"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/enumeration"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	v0 "github.com/synnaxlabs/synnax/pkg/service/icd/versions/v0"
	v1 "github.com/synnaxlabs/synnax/pkg/service/icd/versions/v1"
	"github.com/synnaxlabs/x/payload"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

// v0Fixtures holds the valid Check fixtures as v0 wrote them.
var v0Fixtures = os.DirFS("testdata/v0")

func v0FixtureEntries() []TableEntry {
	GinkgoHelper()
	paths := MustSucceed(fs.Glob(v0Fixtures, "*.json"))
	return lo.Map(paths, func(path string, _ int) TableEntry {
		return Entry(strings.TrimSuffix(path, ".json"), path)
	})
}

func v0Binary(kind payload.Kind) v0.BinaryField {
	return v0.BinaryField{
		Key:             uuid.New(),
		Name:            "speed",
		Scale:           1,
		StartBit:        4,
		BitLength:       16,
		ByteOrder:       v0.ByteOrderBigEndian,
		Kind:            kind,
		Multiplexor:     new(uuid.New()),
		MultiplexValues: []int32{2},
	}
}

func v1BinaryBase(old v0.BinaryField) v1.BinaryBaseField {
	return v1.BinaryBaseField{
		BaseField:       old.BaseField,
		StartBit:        old.StartBit,
		BitLength:       old.BitLength,
		ByteOrder:       old.ByteOrder,
		Multiplexor:     old.Multiplexor,
		MultiplexValues: old.MultiplexValues,
	}
}

func binaryMessage(fields ...v0.BinaryField) v0.Message {
	return v0.Message{
		Key:  uuid.New(),
		Name: "status",
		Payload: v0.Payload{Variant: v0.BinaryPayload{
			Length: new(uint16(4)),
			Fields: fields,
		}},
	}
}

var jsonBase = v0.JSONBaseField{
	Key:     uuid.New(),
	Name:    "value",
	Scale:   1,
	Pointer: "/value",
}

// migrate opens the v1 table on db, which runs the v0 to v1 migration through ins with
// the interner of a real enumeration service.
func migrate(
	ctx SpecContext,
	db *gorp.DB,
	ins alamos.Instrumentation,
) *enumeration.Service {
	GinkgoHelper()
	enums := MustOpen(enumeration.OpenService(ctx, enumeration.ServiceConfig{DB: db}))
	MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[v1.Key, *v1.ICD]{
		DB: db,
		Migrations: []gorp.Migration{v1.NewMigration(v1.MigrationConfig{
			Intern: func(tx gorp.Tx) v1.Intern {
				return enums.NewWriter(tx).NewInterner().Intern
			},
		})},
		Instrumentation: ins,
	}))
	return enums
}

var _ = Describe("NewMigration", func() {
	It("Should lift each stored ICD", func(ctx SpecContext) {
		db := DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[v0.Key, *v0.ICD]{DB: db}))
		field := v0Binary(payload.KindUnsigned)
		old := v0.ICD{
			Key:      uuid.New(),
			Name:     "engine",
			Messages: []v0.Message{binaryMessage(field)},
		}
		Expect(gorp.NewCreate[v0.Key, *v0.ICD]().Entry(&old).Exec(ctx, db)).
			To(Succeed())
		migrate(ctx, db, alamos.Instrumentation{})
		var got v1.ICD
		Expect(gorp.BindValue(gorp.NewRetrieve[v1.Key, *v1.ICD]().
			Where(gorp.MatchKeys[v1.Key, *v1.ICD](old.Key)),
			&got).Exec(ctx, db)).To(Succeed())
		Expect(got).To(Equal(v1.ICD{
			Key:  old.Key,
			Name: "engine",
			Messages: []v1.Message{{
				Key:  old.Messages[0].Key,
				Name: "status",
				Payload: v1.Payload{Variant: v1.BinaryPayload{
					Length: new(uint16(4)),
					Fields: []v1.BinaryField{{Variant: v1.UnsignedBinaryField{
						BinaryBaseField: v1BinaryBase(field),
					}}},
				}},
			}},
		}))
	})

	It("Should lift the value of a stored field identifier", func(ctx SpecContext) {
		db := DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[v0.Key, *v0.ICD]{DB: db}))
		field := v0Binary(payload.KindInteger)
		m := binaryMessage(field)
		m.Payload.Variant = v0.BinaryPayload{
			Length: new(uint16(4)),
			Identifier: &v0.Identifier{Variant: v0.FieldIdentifier{
				Field: field.Key,
				Value: -3,
			}},
			Fields: []v0.BinaryField{field},
		}
		old := v0.ICD{Key: uuid.New(), Name: "engine", Messages: []v0.Message{m}}
		Expect(gorp.NewCreate[v0.Key, *v0.ICD]().Entry(&old).Exec(ctx, db)).
			To(Succeed())
		migrate(ctx, db, alamos.Instrumentation{})
		var got v1.ICD
		Expect(gorp.BindValue(gorp.NewRetrieve[v1.Key, *v1.ICD]().
			Where(gorp.MatchKeys[v1.Key, *v1.ICD](old.Key)),
			&got).Exec(ctx, db)).To(Succeed())
		Expect(got.Messages[0].Payload).To(Equal(v1.Payload{
			Variant: v1.BinaryPayload{
				Length: new(uint16(4)),
				Identifier: &v1.Identifier{Variant: v1.FieldIdentifier{
					Field: field.Key,
					Value: v1.RawValue{Variant: v1.IntegerRawValue{Value: -3}},
				}},
				Fields: []v1.BinaryField{{Variant: v1.IntegerBinaryField{
					BinaryBaseField: v1BinaryBase(field),
				}}},
			},
		}))
	})

	DescribeTable(
		"Should lift a stored binary field that is not a number to unsigned and log it",
		func(ctx SpecContext, kind payload.Kind, bitLength uint8) {
			db := DeferClose(gorp.Wrap(memkv.New()))
			StartRun(db.Run)
			MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[v0.Key, *v0.ICD]{DB: db}))
			field := v0Binary(kind)
			field.BitLength = bitLength
			old := v0.ICD{
				Key:      uuid.New(),
				Name:     "engine",
				Messages: []v0.Message{binaryMessage(field)},
			}
			Expect(gorp.NewCreate[v0.Key, *v0.ICD]().Entry(&old).Exec(ctx, db)).
				To(Succeed())
			core, logs := observer.New(zapcore.WarnLevel)
			logger := MustSucceed(alamos.NewLogger(alamos.LoggerConfig{
				ZapLogger: zap.New(core),
			}))
			migrate(ctx, db, alamos.New("test", alamos.WithLogger(logger)))
			var got v1.ICD
			Expect(gorp.BindValue(gorp.NewRetrieve[v1.Key, *v1.ICD]().
				Where(gorp.MatchKeys[v1.Key, *v1.ICD](old.Key)),
				&got).Exec(ctx, db)).To(Succeed())
			Expect(got.Messages[0].Payload).To(Equal(v1.Payload{
				Variant: v1.BinaryPayload{
					Length: new(uint16(4)),
					Fields: []v1.BinaryField{{Variant: v1.UnsignedBinaryField{
						BinaryBaseField: v1BinaryBase(field),
					}}},
				},
			}))
			lifted := logs.FilterMessage(
				"lifted a binary field that is not a number to unsigned",
			).All()
			Expect(lifted).To(HaveLen(1))
			Expect(lifted[0].ContextMap()).To(And(
				HaveKeyWithValue("icd", old.Key.String()),
				HaveKeyWithValue("message", old.Messages[0].Key.String()),
				HaveKeyWithValue("field", field.Key.String()),
				HaveKeyWithValue("kind", string(kind)),
			))
		},
		Entry("a boolean flag", payload.KindBoolean, uint8(1)),
		Entry("a string", payload.KindString, uint8(16)),
	)
})

var _ = Describe("MigrateICD", func() {
	It("Should keep the key, the name, and each message", func(ctx SpecContext) {
		old := v0.ICD{
			Key:      uuid.New(),
			Name:     "engine",
			Messages: []v0.Message{{Key: uuid.New(), Name: "status"}},
		}
		Expect(MustSucceed(v1.MigrateICD(ctx, old))).To(Equal(v1.ICD{
			Key:      old.Key,
			Name:     "engine",
			Messages: []v1.Message{{Key: old.Messages[0].Key, Name: "status"}},
		}))
	})

	DescribeTable(
		"Should lift a valid v0 fixture to an ICD that passes Check",
		func(ctx SpecContext, path string) {
			var f struct {
				ICD v0.ICD `json:"icd"`
			}
			Expect(json.Unmarshal(MustSucceed(fs.ReadFile(v0Fixtures, path)), &f)).
				To(Succeed())
			Expect(icd.Check(MustSucceed(v1.MigrateICD(ctx, f.ICD)), nil)).To(BeEmpty())
		},
		v0FixtureEntries(),
	)
})

var _ = Describe("MigrateMessage", func() {
	It("Should keep each part and give no cycle time", func(ctx SpecContext) {
		old := v0.Message{
			Key:  uuid.New(),
			Name: "status",
			Payload: v0.Payload{Variant: v0.TextPayload{
				Delimiter: ",",
				Fields:    []v0.TextField{},
			}},
		}
		Expect(MustSucceed(v1.MigrateMessage(ctx, old))).To(Equal(v1.Message{
			Key:  old.Key,
			Name: "status",
			Payload: v1.Payload{Variant: v1.TextPayload{
				Delimiter: ",",
				Fields:    []v1.TextField{},
			}},
		}))
	})

	DescribeTable(
		"Should lift a binary field to the variant of its number kind, or else to unsigned",
		func(ctx SpecContext, kind payload.Kind, want v1.BinaryField) {
			field := v0Binary(kind)
			want.SetBase(v1BinaryBase(field))
			got := MustSucceed(v1.MigrateMessage(ctx, binaryMessage(field)))
			Expect(got.Payload).To(Equal(v1.Payload{Variant: v1.BinaryPayload{
				Length: new(uint16(4)),
				Fields: []v1.BinaryField{want},
			}}))
		},
		Entry("float", payload.KindFloat, v1.BinaryField{
			Variant: v1.FloatBinaryField{},
		}),
		Entry("integer", payload.KindInteger, v1.BinaryField{
			Variant: v1.IntegerBinaryField{},
		}),
		Entry("unsigned", payload.KindUnsigned, v1.BinaryField{
			Variant: v1.UnsignedBinaryField{},
		}),
		Entry("string", payload.KindString, v1.BinaryField{
			Variant: v1.UnsignedBinaryField{},
		}),
		Entry("boolean", payload.KindBoolean, v1.BinaryField{
			Variant: v1.UnsignedBinaryField{},
		}),
		Entry("timestamp", payload.KindTimestamp, v1.BinaryField{
			Variant: v1.UnsignedBinaryField{},
		}),
		Entry("JSON", payload.KindJSON, v1.BinaryField{
			Variant: v1.UnsignedBinaryField{},
		}),
		Entry("UUID", payload.KindUUID, v1.BinaryField{
			Variant: v1.UnsignedBinaryField{},
		}),
		Entry("bytes", payload.KindBytes, v1.BinaryField{
			Variant: v1.UnsignedBinaryField{},
		}),
	)
})

var _ = Describe("MigrateIdentifier", func() {
	DescribeTable(
		"Should make the value of a field identifier the same signed integer",
		func(ctx SpecContext, value int32) {
			field := uuid.New()
			old := v0.Identifier{
				Variant: v0.FieldIdentifier{Field: field, Value: value},
			}
			Expect(MustSucceed(v1.MigrateIdentifier(ctx, old))).To(Equal(v1.Identifier{
				Variant: v1.FieldIdentifier{
					Field: field,
					Value: v1.RawValue{
						Variant: v1.IntegerRawValue{Value: payload.Integer(value)},
					},
				},
			}))
		},
		Entry("the lowest int32", int32(math.MinInt32)),
		Entry("zero", int32(0)),
		Entry("the highest int32", int32(math.MaxInt32)),
	)

	It(
		"Should keep each part of a CAN identifier and give it the frame transport",
		func(ctx SpecContext) {
			old := v0.Identifier{Variant: v0.CANIdentifier{
				ID:              0x18FEF100,
				Extended:        true,
				Fd:              true,
				BitrateSwitched: true,
				Mask:            new(uint32(0x1FFFFF00)),
			}}
			Expect(MustSucceed(v1.MigrateIdentifier(ctx, old))).To(Equal(v1.Identifier{
				Variant: v1.CANIdentifier{
					ID:              0x18FEF100,
					Extended:        true,
					Fd:              true,
					BitrateSwitched: true,
					Mask:            new(uint32(0x1FFFFF00)),
					Transport:       v1.Transport{Variant: v1.FrameTransport{}},
				},
			}))
		},
	)
})

var _ = Describe("MigrateTextField", func() {
	It("Should keep the base of a text field, with no default", func(ctx SpecContext) {
		base := v0.BaseField{Key: uuid.New(), Name: "temp", Scale: 2, Units: "C"}
		old := v0.TextField{Variant: v0.TaggedTextField{BaseField: base, Tag: "T="}}
		Expect(MustSucceed(v1.MigrateTextField(ctx, old))).To(Equal(v1.TextField{
			Variant: v1.TaggedTextField{
				TextBaseField: v1.TextBaseField{BaseField: base},
				Tag:           "T=",
			},
		}))
	})
})

var _ = Describe("MigrateJSONMatch", func() {
	It("Should keep the pointer and the value of a rule", func(ctx SpecContext) {
		old := v0.JSONMatch{Variant: v0.StringJSONMatch{
			JSONBaseMatch: v0.JSONBaseMatch{Pointer: "/type"},
			Value:         "status",
		}}
		Expect(MustSucceed(v1.MigrateJSONMatch(ctx, old))).To(Equal(v1.JSONMatch{
			Variant: v1.StringJSONMatch{
				JSONBaseMatch: v1.JSONBaseMatch{Pointer: "/type"},
				Value:         "status",
			},
		}))
	})
})

var _ = Describe("MigrateJSONField", func() {
	It("Should make a timestamp default a constant default", func(ctx SpecContext) {
		old := v0.JSONField{Variant: v0.TimestampJSONField{
			JSONBaseField: jsonBase,
			TimeFormat:    payload.TimeFormatUnixMs,
			Default:       new(telem.TimeStamp(5)),
		}}
		Expect(MustSucceed(v1.MigrateJSONField(ctx, old))).To(Equal(v1.JSONField{
			Variant: v1.TimestampJSONField{
				JSONBaseField: jsonBase,
				TimeFormat:    payload.TimeFormatUnixMs,
				Default: &v1.TimestampDefault{
					Variant: v1.ConstantTimestampDefault{Value: 5},
				},
			},
		}))
	})

	It("Should give a timestamp field with no default none", func(ctx SpecContext) {
		old := v0.JSONField{Variant: v0.TimestampJSONField{
			JSONBaseField: jsonBase,
			TimeFormat:    payload.TimeFormatUnixMs,
		}}
		Expect(MustSucceed(v1.MigrateJSONField(ctx, old))).To(Equal(v1.JSONField{
			Variant: v1.TimestampJSONField{
				JSONBaseField: jsonBase,
				TimeFormat:    payload.TimeFormatUnixMs,
			},
		}))
	})

	DescribeTable(
		"Should give a field of a new default none",
		func(ctx SpecContext, old v0.JSONField, want v1.JSONField) {
			Expect(MustSucceed(v1.MigrateJSONField(ctx, old))).To(Equal(want))
		},
		Entry("json",
			v0.JSONField{Variant: v0.JSONJSONField{JSONBaseField: jsonBase}},
			v1.JSONField{Variant: v1.JSONJSONField{JSONBaseField: jsonBase}},
		),
		Entry("uuid",
			v0.JSONField{Variant: v0.UUIDJSONField{JSONBaseField: jsonBase}},
			v1.JSONField{Variant: v1.UUIDJSONField{JSONBaseField: jsonBase}},
		),
		Entry("bytes",
			v0.JSONField{Variant: v0.BytesJSONField{JSONBaseField: jsonBase}},
			v1.JSONField{Variant: v1.BytesJSONField{JSONBaseField: jsonBase}},
		),
	)
})

var _ = Describe("LiftReadMessage", func() {
	It("Should bind no channel to the field of a removed channel", func(
		ctx SpecContext,
	) {
		old := v0.ReadMessage{
			Message: uuid.New(),
			Bindings: []v0.ReadBinding{
				{Field: uuid.New(), Channel: 3},
				{Field: uuid.New(), Channel: 4},
				{Field: uuid.New(), Channel: 5},
			},
		}
		m := MustSucceed(v1.LiftReadMessage(ctx, old, nil, map[channel.Key]v0.Channel{
			3: {DataType: telem.TimestampT, Index: true, IndexKey: 3, Removed: true},
			4: {DataType: telem.Float32T, IndexKey: 3},
		}))
		Expect(m.Message).To(Equal(old.Message))
		Expect(m.Bindings).To(Equal([]v1.ReadBinding{
			{Field: old.Bindings[0].Field},
			{Field: old.Bindings[1].Field, Channel: 4},
			{Field: old.Bindings[2].Field, Channel: 5},
		}))
		Expect(old.Bindings[0].Channel).To(Equal(channel.Key(3)))
	})

	It("Should make the field of a removed channel the time field", func(
		ctx SpecContext,
	) {
		index, value := uuid.New(), uuid.New()
		m := MustSucceed(v1.LiftReadMessage(ctx, v0.ReadMessage{
			Message: uuid.New(),
			Index:   &index,
			Bindings: []v0.ReadBinding{
				{Field: index, Channel: 3}, {Field: value, Channel: 4},
			},
		}, nil, map[channel.Key]v0.Channel{3: {Removed: true}}))
		Expect(m.Time).To(HaveValue(Equal(index)))
		Expect(m.Bindings).To(Equal([]v1.ReadBinding{{Field: value, Channel: 4}}))
	})

	DescribeTable(
		"Should keep the bindings of the disabled fields, with no binding for",
		func(ctx SpecContext, gone v0.Channel) {
			value, spare, index := uuid.New(), uuid.New(), uuid.New()
			m := MustSucceed(v1.LiftReadMessage(ctx, v0.ReadMessage{
				Message:  uuid.New(),
				Bindings: []v0.ReadBinding{{Field: value, Channel: 4}},
			}, []v0.ReadBinding{
				{Field: spare, Channel: 5}, {Field: index, Channel: 3},
			}, map[channel.Key]v0.Channel{3: gone}))
			Expect(m.Bindings).To(Equal([]v1.ReadBinding{{Field: value, Channel: 4}}))
			Expect(m.DisabledBindings).To(Equal([]v1.ReadBinding{
				{Field: spare, Channel: 5},
			}))
		},
		Entry("a removed channel", v0.Channel{Removed: true}),
		Entry("an index channel", v0.Channel{Index: true, IndexKey: 3}),
	)
})

var _ = Describe("MigrateReadMessage", func() {
	It("Should keep each part and drop an empty binding data type", func(
		ctx SpecContext,
	) {
		old := v0.ReadMessage{
			Message: uuid.New(),
			Bindings: []v0.ReadBinding{
				{Field: uuid.New(), Channel: 3},
				{Field: uuid.New(), Channel: 4, DataType: telem.Int32T},
			},
		}
		m := MustSucceed(v1.MigrateReadMessage(ctx, old))
		Expect(m.Message).To(Equal(old.Message))
		Expect(m.Time).To(BeNil())
		Expect(m.Bindings).To(Equal([]v1.ReadBinding{
			{Field: old.Bindings[0].Field, Channel: 3},
			{Field: old.Bindings[1].Field, Channel: 4, DataType: new(telem.Int32T)},
		}))
	})

	DescribeTable("Should make the index field the time field with no binding, beside "+
		"another binding", func(ctx SpecContext, index, value channel.Key) {
		old := v0.ReadMessage{
			Message: uuid.New(),
			Index:   new(uuid.New()),
		}
		old.Bindings = []v0.ReadBinding{
			{Field: uuid.New(), Channel: value},
			{Field: *old.Index, Channel: index},
		}
		m := MustSucceed(v1.MigrateReadMessage(ctx, old))
		Expect(m.Time).To(Equal(old.Index))
		Expect(m.Bindings).To(Equal([]v1.ReadBinding{
			{Field: old.Bindings[0].Field, Channel: value},
		}))
	},
		Entry("on an index channel", channel.Key(3), channel.Key(4)),
		Entry("with no channel", channel.Key(0), channel.Key(4)),
		Entry("with no channel for either", channel.Key(0), channel.Key(0)),
	)

	It("Should keep the binding of an index field that is the only one", func(
		ctx SpecContext,
	) {
		index := uuid.New()
		m := MustSucceed(v1.MigrateReadMessage(ctx, v0.ReadMessage{
			Message:  uuid.New(),
			Index:    &index,
			Bindings: []v0.ReadBinding{{Field: index}},
		}))
		Expect(m.Time).To(HaveValue(Equal(index)))
		Expect(m.Bindings).To(Equal([]v1.ReadBinding{{Field: index}}))
	})
})
