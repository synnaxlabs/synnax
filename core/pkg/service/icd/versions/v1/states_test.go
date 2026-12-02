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
	"context"
	"encoding/hex"
	"io/fs"
	"math"
	"os"
	"strconv"
	"strings"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/enumeration"
	enumerationv0 "github.com/synnaxlabs/synnax/pkg/service/enumeration/versions/v0"
	v0 "github.com/synnaxlabs/synnax/pkg/service/icd/versions/v0"
	v1 "github.com/synnaxlabs/synnax/pkg/service/icd/versions/v1"
	"github.com/synnaxlabs/x/encoding/orc"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/payload"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

type interned struct {
	name    string
	entries []enumerationv0.Entry
}

// change is one change that InternStates notes.
type change struct{ path, change string }

func jsonBaseOf(name string) v0.JSONBaseField {
	return v0.JSONBaseField{
		Key: uuid.New(), Name: name, Scale: 1,
		Pointer: "/" + name,
	}
}

func scaled(name string, scale, offset float64) v0.JSONBaseField {
	b := jsonBaseOf(name)
	b.Scale, b.Offset = scale, offset
	return b
}

// plantOf returns an ICD named Plant with one JSON message of fields.
func plantOf(fields ...v0.JSONFieldVariant) v0.ICD {
	return v0.ICD{
		Key:  uuid.New(),
		Name: "Plant",
		Messages: []v0.Message{{
			Key:  uuid.New(),
			Name: "status",
			Payload: v0.Payload{Variant: v0.JSONPayload{
				Fields: lo.Map(fields, func(f v0.JSONFieldVariant, _ int) v0.JSONField {
					return v0.JSONField{Variant: f}
				}),
			}},
		}},
	}
}

// fieldsOf returns the fields of the JSON message i of ic.
func fieldsOf(ic v1.ICD, i int) []v1.JSONField {
	GinkgoHelper()
	p, ok := ic.Messages[i].Payload.Variant.(v1.JSONPayload)
	return MustBeOk(p, ok).Fields
}

func entry(value float64, name string) enumerationv0.Entry {
	return enumerationv0.Entry{Value: value, Name: name}
}

// keyless returns entries with no keys, as a match for interned entries, whose keys are
// new.
func keyless(entries []enumerationv0.Entry) []enumerationv0.Entry {
	return lo.Map(entries, func(e enumerationv0.Entry, _ int) enumerationv0.Entry {
		e.Key = ""
		return e
	})
}

var _ = Describe("InternStates", func() {
	var (
		calls []interned
		// refusal is the error that the intern returns, or nil to record the call.
		refusal error
		notes   []change
	)
	BeforeEach(func() { calls, refusal, notes = nil, nil, nil })
	// intern records each call and returns an enumeration that keys each entry by its
	// value, as an interner that shares an earlier enumeration does.
	intern := func(
		_ context.Context,
		name string,
		entries []enumerationv0.Entry,
	) (enumerationv0.Enumeration, error) {
		if refusal != nil {
			return enumerationv0.Enumeration{}, refusal
		}
		calls = append(calls, interned{name: name, entries: keyless(entries)})
		return enumerationv0.Enumeration{
			Key:  uuid.New(),
			Name: name,
			Entries: lo.Map(
				entries,
				func(e enumerationv0.Entry, _ int) enumerationv0.Entry {
					e.Key = strconv.FormatFloat(e.Value, 'g', -1, 64)
					return e
				},
			),
		}, nil
	}
	lift := func(ctx SpecContext, old v0.ICD) (v1.ICD, error) {
		GinkgoHelper()
		ic := MustSucceed(v1.MigrateICD(ctx, old))
		err := v1.InternStates(ctx, &ic, old, nil, intern, func(path, c string) {
			notes = append(notes, change{path, c})
		})
		return ic, err
	}
	liftField := func(ctx SpecContext, f v0.JSONFieldVariant) v1.JSONFieldVariant {
		GinkgoHelper()
		ic := MustSucceed(lift(ctx, plantOf(f)))
		return fieldsOf(ic, 0)[0].Variant
	}

	It(
		"Should give each value one entry, named by its first label",
		func(ctx SpecContext) {
			f := liftField(ctx, v0.FloatJSONField{
				JSONBaseField: jsonBaseOf("temp"),
				EnumValues: []payload.FloatEntry{
					{Label: "LOW", Value: 1.5},
					{Label: "HIGH", Value: 2.5},
					{Label: "LO", Value: 1.5},
				},
			})
			Expect(calls).To(Equal([]interned{{
				name:    "Plant: temp",
				entries: []enumerationv0.Entry{entry(1.5, "LOW"), entry(2.5, "HIGH")},
			}}))
			lifted, ok := f.(v1.FloatJSONField)
			Expect(ok).To(BeTrue())
			Expect(lifted.EnumValues).To(BeEmpty())
			Expect(lifted.States).To(Equal(&v1.States{
				Enumeration: lifted.States.Enumeration,
				Words: []v1.Word{
					{Text: "LOW", Entry: "1.5"},
					{Text: "HIGH", Entry: "2.5"},
					{Text: "LO", Entry: "1.5"},
				},
			}))
			Expect(notes).To(BeEmpty())
		},
	)

	DescribeTable("Should make an entry of each value of a number or boolean field",
		func(ctx SpecContext, f v0.JSONFieldVariant, want []enumerationv0.Entry) {
			liftField(ctx, f)
			Expect(calls).To(HaveLen(1))
			Expect(calls[0].entries).To(Equal(want))
		},
		Entry("integer", v0.IntegerJSONField{
			JSONBaseField: jsonBaseOf("mode"),
			EnumValues: []payload.IntegerEntry{
				{Label: "OFF", Value: -1},
				{Label: "MAX", Value: 1 << 53},
			},
		}, []enumerationv0.Entry{entry(-1, "OFF"), entry(1<<53, "MAX")}),
		Entry("unsigned", v0.UnsignedJSONField{
			JSONBaseField: jsonBaseOf("level"),
			EnumValues:    []payload.UnsignedEntry{{Label: "FULL", Value: 100}},
		}, []enumerationv0.Entry{entry(100, "FULL")}),
		Entry("boolean", v0.BooleanJSONField{
			JSONBaseField: jsonBaseOf("on"),
			EnumValues: []payload.BooleanEntry{
				{Label: "NO", Value: false},
				{Label: "YES", Value: true},
				{Label: "Y", Value: true},
			},
		}, []enumerationv0.Entry{entry(0, "NO"), entry(1, "YES")}),
	)

	DescribeTable("Should drop a label whose value no entry holds, and note it",
		func(ctx SpecContext, f v0.JSONFieldVariant, note string) {
			liftField(ctx, f)
			Expect(calls).To(HaveLen(1))
			Expect(calls[0].entries).To(Equal([]enumerationv0.Entry{entry(0, "OK")}))
			Expect(notes).To(Equal([]change{{"messages.0.payload.fields.0", note}}))
		},
		Entry("a NaN float", v0.FloatJSONField{
			JSONBaseField: jsonBaseOf("temp"),
			EnumValues: []payload.FloatEntry{
				{Label: "OK", Value: 0},
				{Label: "BAD", Value: payload.Float(math.NaN())},
			},
		}, `enum label "BAD" was dropped: its value NaN is not finite`),
		Entry("an infinite float", v0.FloatJSONField{
			JSONBaseField: jsonBaseOf("temp"),
			EnumValues: []payload.FloatEntry{
				{Label: "OK", Value: 0},
				{Label: "HOT", Value: payload.Float(math.Inf(1))},
			},
		}, `enum label "HOT" was dropped: its value +Inf is not finite`),
		Entry("an integer past 2^53", v0.IntegerJSONField{
			JSONBaseField: jsonBaseOf("mode"),
			EnumValues: []payload.IntegerEntry{
				{Label: "OK", Value: 0},
				{Label: "BIG", Value: 1<<53 + 1},
			},
		}, `enum label "BIG" was dropped: its value 9007199254740993 is past 2^53`),
		Entry("an integer below -2^53", v0.IntegerJSONField{
			JSONBaseField: jsonBaseOf("mode"),
			EnumValues: []payload.IntegerEntry{
				{Label: "OK", Value: 0},
				{Label: "LOW", Value: -(1<<53 + 1)},
			},
		}, `enum label "LOW" was dropped: its value -9007199254740993 is past 2^53`),
		Entry("an unsigned past 2^53", v0.UnsignedJSONField{
			JSONBaseField: jsonBaseOf("level"),
			EnumValues: []payload.UnsignedEntry{
				{Label: "OK", Value: 0},
				{Label: "BIG", Value: math.MaxUint64},
			},
		}, `enum label "BIG" was dropped: its value 18446744073709551615 is past 2^53`),
	)

	It("Should drop a repeated label and note it", func(ctx SpecContext) {
		f := liftField(ctx, v0.IntegerJSONField{
			JSONBaseField: jsonBaseOf("mode"),
			EnumValues: []payload.IntegerEntry{
				{Label: "OFF", Value: 0},
				{Label: "OFF", Value: 2},
			},
		})
		Expect(calls[0].entries).To(Equal([]enumerationv0.Entry{entry(0, "OFF")}))
		lifted, ok := f.(v1.IntegerJSONField)
		Expect(ok).To(BeTrue())
		Expect(lifted.States.Words).To(Equal([]v1.Word{{Text: "OFF", Entry: "0"}}))
		Expect(notes).To(Equal([]change{{
			"messages.0.payload.fields.0",
			`enum label "OFF" was dropped: it repeats an earlier label`,
		}}))
	})

	It(
		"Should note a field at the path of its message in paths",
		func(ctx SpecContext) {
			old := plantOf(
				v0.FloatJSONField{JSONBaseField: jsonBaseOf("temp")},
				v0.FloatJSONField{
					JSONBaseField: jsonBaseOf("mode"),
					EnumValues: []payload.FloatEntry{
						{Label: "ON", Value: 1},
						{Label: "BAD", Value: payload.Float(math.NaN())},
					},
				},
			)
			ic := MustSucceed(v1.MigrateICD(ctx, old))
			Expect(v1.InternStates(
				ctx,
				&ic,
				old,
				[]string{"endpoints.3"},
				intern,
				func(path, c string) { notes = append(notes, change{path, c}) },
			)).To(Succeed())
			Expect(notes).To(Equal([]change{{
				"endpoints.3.fields.1",
				`enum label "BAD" was dropped: its value NaN is not finite`,
			}}))
		},
	)

	DescribeTable("Should give no states and no enum values to a field with no entries",
		func(ctx SpecContext, values []payload.FloatEntry) {
			f := liftField(ctx, v0.FloatJSONField{
				JSONBaseField: jsonBaseOf("temp"),
				EnumValues:    values,
			})
			Expect(calls).To(BeEmpty())
			lifted, ok := f.(v1.FloatJSONField)
			Expect(ok).To(BeTrue())
			Expect(lifted.States).To(BeNil())
			Expect(lifted.EnumValues).To(BeEmpty())
		},
		Entry("an empty map", []payload.FloatEntry{}),
		Entry("a map whose values all drop", []payload.FloatEntry{
			{Label: "BAD", Value: payload.Float(math.NaN())},
		}),
	)

	It("Should keep the enum values of a string field", func(ctx SpecContext) {
		values := []payload.StringEntry{{Label: "OPEN", Value: "open"}}
		base := jsonBaseOf("state")
		f := liftField(ctx, v0.StringJSONField{JSONBaseField: base, EnumValues: values})
		Expect(calls).To(BeEmpty())
		Expect(f).To(Equal(v1.StringJSONField{JSONBaseField: base, EnumValues: values}))
	})

	Describe("Default", func() {
		It("Should scale the default of an integer field with words when it fits",
			func(ctx SpecContext) {
				f := liftField(ctx, v0.IntegerJSONField{
					JSONBaseField: scaled("count", 2, 1),
					EnumValues:    []payload.IntegerEntry{{Label: "MAX", Value: 10}},
					Default:       new(payload.Integer(3)),
				})
				lifted, ok := f.(v1.IntegerJSONField)
				Expect(ok).To(BeTrue())
				Expect(lifted.Default).To(Equal(new(payload.Integer(7))))
				Expect(notes).To(BeEmpty())
			})

		It("Should drop and note the default of an integer field whose scaled value "+
			"is a fraction", func(ctx SpecContext) {
			f := liftField(ctx, v0.IntegerJSONField{
				JSONBaseField: scaled("ratio", 0.5, 0),
				EnumValues:    []payload.IntegerEntry{{Label: "HALF", Value: 1}},
				Default:       new(payload.Integer(3)),
			})
			lifted, ok := f.(v1.IntegerJSONField)
			Expect(ok).To(BeTrue())
			Expect(lifted.Default).To(BeNil())
			Expect(notes).To(Equal([]change{{
				"messages.0.payload.fields.0",
				"default 3 was dropped: its scaled value 1.5 does not fit the field",
			}}))
		})

		DescribeTable(
			"Should scale the default of a boolean field with words",
			func(
				ctx SpecContext,
				scale, offset float64,
				want *bool,
				dropped []change,
			) {
				f := liftField(ctx, v0.BooleanJSONField{
					JSONBaseField: scaled("valve", scale, offset),
					EnumValues:    []payload.BooleanEntry{{Label: "OPEN", Value: true}},
					Default:       new(true),
				})
				lifted, ok := f.(v1.BooleanJSONField)
				Expect(ok).To(BeTrue())
				Expect(lifted.Default).To(Equal(want))
				Expect(notes).To(Equal(dropped))
			},
			Entry("to false", -1.0, 1.0, new(false), []change(nil)),
			Entry("to true", 1.0, 0.0, new(true), []change(nil)),
			Entry(
				"and drop it when it is not 0 or 1",
				2.0,
				0.0,
				(*bool)(nil),
				[]change{
					{
						"messages.0.payload.fields.0",
						"default true was dropped: its scaled value 2 does not fit the field",
					},
				},
			),
		)

		It(
			"Should scale the default of a float field with words",
			func(ctx SpecContext) {
				f := liftField(ctx, v0.FloatJSONField{
					JSONBaseField: scaled("pressure", 0.5, -10),
					EnumValues:    []payload.FloatEntry{{Label: "VENT", Value: 0}},
					Default:       new(payload.Float(4)),
				})
				lifted, ok := f.(v1.FloatJSONField)
				Expect(ok).To(BeTrue())
				Expect(lifted.Default).To(Equal(new(payload.Float(-8))))
			},
		)

		It("Should keep the NaN default of a scaled float field with words",
			func(ctx SpecContext) {
				f := liftField(ctx, v0.FloatJSONField{
					JSONBaseField: scaled("pressure", 0.5, -10),
					EnumValues:    []payload.FloatEntry{{Label: "VENT", Value: 0}},
					Default:       new(payload.Float(math.NaN())),
				})
				lifted, ok := f.(v1.FloatJSONField)
				Expect(ok).To(BeTrue())
				Expect(lifted.Default).ToNot(BeNil())
				Expect(math.IsNaN(float64(*lifted.Default))).To(BeTrue())
				Expect(notes).To(BeEmpty())
			})

		It(
			"Should drop the default of an unsigned field whose scaled value is negative",
			func(ctx SpecContext) {
				f := liftField(ctx, v0.UnsignedJSONField{
					JSONBaseField: scaled("level", 1, -5),
					EnumValues:    []payload.UnsignedEntry{{Label: "FULL", Value: 100}},
					Default:       new(payload.Unsigned(3)),
				})
				lifted, ok := f.(v1.UnsignedJSONField)
				Expect(ok).To(BeTrue())
				Expect(lifted.Default).To(BeNil())
				Expect(notes).To(Equal([]change{{
					"messages.0.payload.fields.0",
					"default 3 was dropped: its scaled value -2 does not fit the field",
				}}))
			},
		)

		It("Should keep the default of a scaled field with no words",
			func(ctx SpecContext) {
				f := liftField(ctx, v0.IntegerJSONField{
					JSONBaseField: scaled("count", 2, 1),
					EnumValues: []payload.IntegerEntry{
						{Label: "BIG", Value: 1<<53 + 1},
					},
					Default: new(payload.Integer(3)),
				})
				lifted, ok := f.(v1.IntegerJSONField)
				Expect(ok).To(BeTrue())
				Expect(lifted.States).To(BeNil())
				Expect(lifted.Default).To(Equal(new(payload.Integer(3))))
			})
	})

	It("Should fail with the ICD key and the field key when the intern fails",
		func(ctx SpecContext) {
			refusal = errors.New("no room")
			old := plantOf(v0.FloatJSONField{
				JSONBaseField: jsonBaseOf("temp"),
				EnumValues:    []payload.FloatEntry{{Label: "LOW", Value: 1}},
			})
			p, ok := old.Messages[0].Payload.Variant.(v0.JSONPayload)
			field := MustBeOk(p, ok).Fields[0]
			ic := MustSucceed(v1.MigrateICD(ctx, old))
			Expect(v1.InternStates(ctx, &ic, old, nil, intern, nil)).To(SatisfyAll(
				MatchError(refusal),
				MatchError(
					"ICD "+old.Key.String()+" field "+field.Base().Key.String()+
						": no room",
				),
			))
		})

	It("Should fail when the ICD and its v0 shape differ in messages",
		func(ctx SpecContext) {
			ic := v1.ICD{Messages: []v1.Message{{Key: uuid.New()}}}
			Expect(v1.InternStates(ctx, &ic, v0.ICD{}, nil, intern, nil)).
				To(MatchError("ICD has 1 messages, but its v0 shape has 0"))
		})

	It("Should fail when a message and its v0 shape differ in fields",
		func(ctx SpecContext) {
			old := plantOf(v0.FloatJSONField{JSONBaseField: jsonBaseOf("temp")})
			ic := MustSucceed(v1.MigrateICD(ctx, plantOf()))
			Expect(v1.InternStates(ctx, &ic, old, nil, intern, nil)).To(MatchError(
				"message " + old.Messages[0].Key.String() + " differs from its v0 shape",
			))
		})

	It(
		"Should fail when a field and its v0 shape differ in kind",
		func(ctx SpecContext) {
			old := plantOf(v0.FloatJSONField{
				JSONBaseField: jsonBaseOf("temp"),
				EnumValues:    []payload.FloatEntry{{Label: "LOW", Value: 1}},
			})
			ic := MustSucceed(v1.MigrateICD(ctx, plantOf(v0.StringJSONField{
				JSONBaseField: jsonBaseOf("temp"),
			})))
			p, ok := old.Messages[0].Payload.Variant.(v0.JSONPayload)
			field := MustBeOk(p, ok).Fields[0]
			Expect(v1.InternStates(ctx, &ic, old, nil, intern, nil)).To(MatchError(
				"ICD " + ic.Key.String() + " field " + field.Base().Key.String() +
					": field is string, but its v0 shape is float",
			))
		},
	)
})

// loadReleased returns the ICD that a core/v0.62.0 Core stored in the named file.
func loadReleased(name string) v0.ICD {
	GinkgoHelper()
	raw := MustSucceed(fs.ReadFile(os.DirFS("../../testdata/released/v0.62.0"), name))
	b := MustSucceed(hex.DecodeString(strings.ReplaceAll(string(raw), "\n", "")))
	var ic v0.ICD
	Expect(orc.Codec.Decode(b, &ic)).To(Succeed())
	return ic
}

var _ = Describe("Migrated states", func() {
	var db *gorp.DB
	BeforeEach(func(ctx SpecContext) {
		db = DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[v0.Key, v0.ICD]{DB: db}))
	})
	create := func(ctx SpecContext, ic v0.ICD) {
		GinkgoHelper()
		Expect(gorp.NewCreate[v0.Key, v0.ICD]().Entry(&ic).Exec(ctx, db)).
			To(Succeed())
	}
	retrieve := func(ctx SpecContext, key v1.Key) v1.ICD {
		GinkgoHelper()
		var ic v1.ICD
		Expect(gorp.NewRetrieve[v1.Key, v1.ICD]().
			Where(gorp.MatchKeys[v1.Key, v1.ICD](key)).
			Entry(&ic).Exec(ctx, db)).To(Succeed())
		return ic
	}
	field := func(ic v1.ICD, name string) v1.JSONField {
		GinkgoHelper()
		f, ok := lo.Find(fieldsOf(ic, 0), func(f v1.JSONField) bool {
			return f.Base().Name == name
		})
		return MustBeOk(f, ok)
	}
	enumerationOf := func(
		ctx SpecContext,
		enums *enumeration.Service,
		st *v1.States,
	) enumeration.Enumeration {
		GinkgoHelper()
		Expect(st).ToNot(BeNil())
		var e enumeration.Enumeration
		Expect(enums.NewRetrieve().
			Where(enumeration.MatchKeys(st.Enumeration)).
			Entry(&e).Exec(ctx, db)).To(Succeed())
		return e
	}
	// words returns each word of st with the value of its entry in e.
	words := func(st *v1.States, e enumeration.Enumeration) map[string]float64 {
		GinkgoHelper()
		values := lo.SliceToMap(
			e.Entries,
			func(en enumeration.Entry) (string, float64) {
				return en.Key, en.Value
			},
		)
		out := make(map[string]float64, len(st.Words))
		for _, w := range st.Words {
			v, ok := values[w.Entry]
			out[w.Text] = MustBeOk(v, ok)
		}
		return out
	}
	names := func(e enumeration.Enumeration) []string {
		return lo.Map(e.Entries, func(en enumeration.Entry, _ int) string {
			return en.Name
		})
	}

	It("Should give the fields of an ICD that 0.62.0 stored enumerations",
		func(ctx SpecContext) {
			stored := loadReleased("plant_a.hex")
			create(ctx, stored)
			core, logs := observer.New(zapcore.WarnLevel)
			logger := MustSucceed(alamos.NewLogger(alamos.LoggerConfig{
				ZapLogger: zap.New(core),
			}))
			enums := migrate(ctx, db, alamos.New("test", alamos.WithLogger(logger)))
			ic := retrieve(ctx, stored.Key)

			temp := variantOf[v1.FloatJSONField](field(ic, "temp"))
			e := enumerationOf(ctx, enums, temp.States)
			Expect(e.Name).To(Equal("Plant A: temp"))
			Expect(names(e)).To(Equal([]string{"LOW", "HIGH"}))
			Expect(words(temp.States, e)).To(Equal(map[string]float64{
				"LOW": 1.5, "HIGH": 2.5, "LO": 1.5,
			}))
			Expect(temp.EnumValues).To(BeEmpty())

			mode := variantOf[v1.IntegerJSONField](field(ic, "mode"))
			e = enumerationOf(ctx, enums, mode.States)
			Expect(
				words(mode.States, e),
			).To(Equal(map[string]float64{"OFF": 0, "ON": 1}))
			Expect(mode.Default).To(Equal(new(payload.Integer(1))))

			level := variantOf[v1.UnsignedJSONField](field(ic, "level"))
			e = enumerationOf(ctx, enums, level.States)
			Expect(words(level.States, e)).To(Equal(map[string]float64{
				"EMPTY": 0, "FULL": 100,
			}))

			on := variantOf[v1.BooleanJSONField](field(ic, "on"))
			e = enumerationOf(ctx, enums, on.States)
			Expect(names(e)).To(Equal([]string{"YES", "NO"}))
			Expect(words(on.States, e)).To(Equal(map[string]float64{
				"YES": 1, "NO": 0, "Y": 1,
			}))
			Expect(on.Default).To(Equal(new(true)))

			count := variantOf[v1.IntegerJSONField](field(ic, "count"))
			Expect(count.Default).To(Equal(new(payload.Integer(7))))
			ratio := variantOf[v1.IntegerJSONField](field(ic, "ratio"))
			Expect(ratio.Default).To(BeNil())
			pressure := variantOf[v1.FloatJSONField](field(ic, "pressure"))
			Expect(pressure.Default).To(Equal(new(payload.Float(-8))))
			valve := variantOf[v1.BooleanJSONField](field(ic, "valve"))
			Expect(valve.States).ToNot(BeNil())
			Expect(valve.Default).To(BeNil())

			state := variantOf[v1.StringJSONField](field(ic, "state"))
			Expect(state.EnumValues).To(Equal([]payload.StringEntry{
				{Label: "OPEN", Value: "open"},
				{Label: "SHUT", Value: "closed"},
			}))

			changed := lo.Map(
				logs.FilterMessage("changed an ICD field to states").All(),
				func(e observer.LoggedEntry, _ int) string {
					Expect(
						e.ContextMap(),
					).To(HaveKeyWithValue("icd", stored.Key.String()))
					change, ok := e.ContextMap()["change"].(string)
					return MustBeOk(change, ok)
				},
			)
			Expect(changed).To(ConsistOf(
				`enum label "BAD" was dropped: its value NaN is not finite`,
				`enum label "OFF" was dropped: it repeats an earlier label`,
				`enum label "BIG" was dropped: its value 9007199254740993 is past 2^53`,
				"default 3 was dropped: its scaled value 1.5 does not fit the field",
				"default true was dropped: its scaled value 2 does not fit the field",
			))
		})

	It("Should share one enumeration between equal maps in two ICDs",
		func(ctx SpecContext) {
			a, b := loadReleased("plant_a.hex"), loadReleased("plant_b.hex")
			create(ctx, a)
			create(ctx, b)
			enums := migrate(ctx, db, alamos.Instrumentation{})
			tempA := variantOf[v1.FloatJSONField](field(retrieve(ctx, a.Key), "temp"))
			tempB := variantOf[v1.FloatJSONField](field(retrieve(ctx, b.Key), "temp"))
			Expect(tempB.States.Enumeration).To(Equal(tempA.States.Enumeration))
			Expect(tempB.States.Words).To(Equal(tempA.States.Words))
			Expect(enumerationOf(ctx, enums, tempA.States).Name).
				To(Equal("Plant A: temp"))
		})
})
