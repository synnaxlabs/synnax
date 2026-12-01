// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package icd_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	. "github.com/synnaxlabs/synnax/pkg/service/actions/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/enumeration"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/x/payload"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Enumeration", func() {
	var valve enumeration.Enumeration
	// create creates e in the spec's transaction and returns it with its key.
	create := func(ctx SpecContext, e enumeration.Enumeration) enumeration.Enumeration {
		GinkgoHelper()
		created := []enumeration.Enumeration{e}
		Expect(enums.NewWriter(tx).CreateMany(ctx, created)).To(Succeed())
		return created[0]
	}
	// states returns states that link the enumeration with key and have words for
	// entries.
	states := func(key enumeration.Key, entries ...string) *icd.States {
		words := make([]icd.Word, len(entries))
		for i, e := range entries {
			words[i] = icd.Word{Text: "W" + e, Entry: e}
		}
		return &icd.States{Enumeration: key, Words: words}
	}
	base := icd.JSONBaseField{Name: "v", Scale: 1, Pointer: "/v"}
	// float returns a float field with st.
	float := func(st *icd.States) icd.JSONField {
		return icd.JSONField{
			Variant: icd.FloatJSONField{JSONBaseField: base, States: st},
		}
	}
	// statesOf returns the states of float field i of the first message of ic.
	statesOf := func(ic icd.ICD, i int) *icd.States {
		GinkgoHelper()
		jp, ok := ic.Messages[0].Payload.Variant.(icd.JSONPayload)
		Expect(ok).To(BeTrue())
		f, ok := jp.Fields[i].Variant.(icd.FloatJSONField)
		Expect(ok).To(BeTrue())
		return f.States
	}
	// wordsOf returns the words of float field i of the first message of ic.
	wordsOf := func(ic icd.ICD, i int) []icd.Word {
		GinkgoHelper()
		return statesOf(ic, i).Words
	}
	// plant returns an ICD with one JSON message that holds fields.
	plant := func(fields ...icd.JSONField) icd.ICD {
		return icd.ICD{Name: "Plant", Messages: []icd.Message{jsonMessage(fields...)}}
	}
	// linked returns an ICD with one float field that links the enumeration with key
	// and has words for entries.
	linked := func(key enumeration.Key, entries ...string) icd.ICD {
		return plant(float(states(key, entries...)))
	}
	BeforeEach(func(ctx SpecContext) {
		valve = create(ctx, enumeration.Enumeration{
			Name: "Valve",
			Entries: []enumeration.Entry{
				{Key: "closed", Value: 0, Name: "Closed"},
				{Key: "open", Value: 1, Name: "Open"},
			},
		})
	})

	It("Should store a field whose words name entries of its enumeration", func(
		ctx SpecContext,
	) {
		ic := plant(float(&icd.States{Enumeration: valve.Key, Words: []icd.Word{
			{Text: "SHUT", Entry: "closed"},
			{Text: "OPEN", Entry: "open"},
			{Text: "OPENED", Entry: "open"},
		}}))
		Expect(svc.NewWriter(tx).Create(ctx, &ic)).To(Succeed())
		Expect(retrieveICD(ctx, svc, tx, ic.Key)).To(Equal(ic))
	})

	It("Should refuse a word that names an entry its enumeration lacks", func(
		ctx SpecContext,
	) {
		ic := linked(valve.Key, "closed", "stuck")
		Expect(svc.NewWriter(tx).Create(ctx, &ic)).To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(`messages.0.payload.fields.0.states.words.1.entry: enumeration `+
				`"Valve" has no entry "stuck": validation error`),
		))
	})

	DescribeTable("Should check the words of each kind of JSON field",
		func(ctx SpecContext, field func(*icd.States) icd.JSONField) {
			ok := plant(field(states(valve.Key, "open")))
			Expect(svc.NewWriter(tx).Create(ctx, &ok)).To(Succeed())
			bad := plant(field(states(valve.Key, "stuck")))
			Expect(svc.NewWriter(tx).Create(ctx, &bad)).
				To(MatchError(ContainSubstring(`has no entry "stuck"`)))
		},
		Entry("float", float),
		Entry("integer", func(st *icd.States) icd.JSONField {
			return icd.JSONField{
				Variant: icd.IntegerJSONField{JSONBaseField: base, States: st},
			}
		}),
		Entry("unsigned", func(st *icd.States) icd.JSONField {
			return icd.JSONField{
				Variant: icd.UnsignedJSONField{JSONBaseField: base, States: st},
			}
		}),
		Entry("boolean", func(st *icd.States) icd.JSONField {
			return icd.JSONField{
				Variant: icd.BooleanJSONField{JSONBaseField: base, States: st},
			}
		}),
	)

	It("Should refuse a field that sets both enum_values and states", func(
		ctx SpecContext,
	) {
		ic := plant(icd.JSONField{Variant: icd.FloatJSONField{
			JSONBaseField: base,
			EnumValues:    []payload.FloatEntry{{Label: "OPEN", Value: 1}},
			States:        states(valve.Key, "open"),
		}})
		Expect(svc.NewWriter(tx).Create(ctx, &ic)).To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(
				"messages.0.payload.fields.0.states: must not be set with enum_values",
			),
		))
	})

	It("Should refuse a dispatch that gives two words of a field one text", func(
		ctx SpecContext,
	) {
		ic := linked(valve.Key, "closed")
		Expect(svc.NewWriter(tx).Create(ctx, &ic)).To(Succeed())
		m := ic.Messages[0]
		path := []string{
			"messages", m.Key.String(), "payload", "fields",
			m.Payload.FieldBases()[0].Key.String(), "states", "words",
		}
		Expect(svc.NewWriter(tx).Apply(ctx, ic.Key, icd.NewSetAction(icd.SetPayload{
			Path: path,
			Value: []icd.Word{
				{Text: "SHUT", Entry: "closed"},
				{Text: "SHUT", Entry: "open"},
			},
		}))).To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(
				"messages.0.payload.fields.0.states.words.1.text: must be unique",
			),
		))
	})

	It("Should check the words of every field that links one enumeration", func(
		ctx SpecContext,
	) {
		ic := plant(
			float(states(valve.Key, "open")),
			float(states(valve.Key, "stuck")),
		)
		Expect(svc.NewWriter(tx).Create(ctx, &ic)).To(MatchError(
			`messages.0.payload.fields.1.states.words.0.entry: enumeration ` +
				`"Valve" has no entry "stuck": validation error`,
		))
	})

	It("Should report each word that names a missing entry", func(ctx SpecContext) {
		ic := plant(
			float(states(valve.Key, "stuck")),
			float(states(valve.Key, "open", "jammed")),
		)
		err := svc.NewWriter(tx).Create(ctx, &ic)
		Expect(err).To(MatchError(ContainSubstring(
			`messages.0.payload.fields.0.states.words.0.entry: enumeration ` +
				`"Valve" has no entry "stuck"`,
		)))
		Expect(err).To(MatchError(ContainSubstring(
			`messages.0.payload.fields.1.states.words.1.entry: enumeration ` +
				`"Valve" has no entry "jammed"`,
		)))
	})

	It("Should check each enumeration against only its own fields' words", func(
		ctx SpecContext,
	) {
		pump := create(ctx, enumeration.Enumeration{
			Name:    "Pump",
			Entries: []enumeration.Entry{{Key: "on", Value: 1, Name: "On"}},
		})
		ic := plant(float(states(valve.Key, "open")), float(states(pump.Key, "on")))
		Expect(svc.NewWriter(tx).Create(ctx, &ic)).To(Succeed())
	})

	It("Should refuse a field that links an enumeration that does not exist", func(
		ctx SpecContext,
	) {
		missing := uuid.New()
		ic := linked(missing, "closed")
		Expect(svc.NewWriter(tx).Create(ctx, &ic)).To(MatchError(ContainSubstring(
			"enumeration: enumeration " + missing.String() + " does not exist",
		)))
	})

	It("Should accept an enumeration created earlier in the same transaction", func(
		ctx SpecContext,
	) {
		pump := create(ctx, enumeration.Enumeration{
			Name:    "Pump",
			Entries: []enumeration.Entry{{Key: "on", Value: 1, Name: "On"}},
		})
		ic := linked(pump.Key, "on")
		Expect(svc.NewWriter(tx).Create(ctx, &ic)).To(Succeed())
	})

	It("Should refuse to delete an enumeration that an ICD links", func(
		ctx SpecContext,
	) {
		ic := linked(valve.Key, "open")
		Expect(svc.NewWriter(tx).Create(ctx, &ic)).To(Succeed())
		Expect(enums.NewWriter(tx).Delete(ctx, valve.Key)).To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("cannot delete enumeration")),
		))
	})

	It("Should remove the words of an entry that its enumeration removes", func(
		ctx SpecContext,
	) {
		ic := plant(
			float(states(valve.Key, "closed", "open")),
			float(states(valve.Key, "open")),
		)
		Expect(svc.NewWriter(tx).Create(ctx, &ic)).To(Succeed())
		Expect(enums.NewWriter(tx).Apply(ctx, valve.Key, enumeration.NewSetAction(
			enumeration.SetPayload{Path: []string{"entries"}, Value: valve.Entries[:1]},
		))).To(Succeed())
		stored := retrieveICD(ctx, svc, tx, ic.Key)
		Expect(wordsOf(stored, 0)).
			To(Equal([]icd.Word{{Text: "Wclosed", Entry: "closed"}}))
		Expect(wordsOf(stored, 1)).To(BeEmpty())
	})

	It("Should move a field to the enumeration that replaces its own", func(
		ctx SpecContext,
	) {
		shut := create(ctx, enumeration.Enumeration{
			Name:    "Shut",
			Entries: []enumeration.Entry{{Key: "shut", Value: 0, Name: "Shut"}},
		})
		pump := create(ctx, enumeration.Enumeration{
			Name:    "Pump",
			Entries: []enumeration.Entry{{Key: "on", Value: 1, Name: "On"}},
		})
		ic := plant(
			float(states(valve.Key, "closed", "open")),
			float(states(pump.Key, "on")),
		)
		Expect(svc.NewWriter(tx).Create(ctx, &ic)).To(Succeed())
		Expect(enums.NewWriter(tx).Replace(ctx, valve.Key, shut.Key)).To(Succeed())
		stored := retrieveICD(ctx, svc, tx, ic.Key)
		Expect(*statesOf(stored, 0)).To(Equal(icd.States{
			Enumeration: shut.Key,
			Words:       []icd.Word{{Text: "Wclosed", Entry: "shut"}},
		}))
		Expect(*statesOf(stored, 1)).To(Equal(*states(pump.Key, "on")))
	})

	It("Should send an ICD that a replace rewrites as a create", func(
		ctx SpecContext,
	) {
		db := openDB()
		icds, enumerations := openService(ctx, db, imex.NewService())
		from := enumeration.Enumeration{
			Name:    "Valve",
			Entries: []enumeration.Entry{{Key: "open", Value: 1, Name: "Open"}},
		}
		to := enumeration.Enumeration{
			Name:    "Gate",
			Entries: []enumeration.Entry{{Key: "up", Value: 1, Name: "Up"}},
		}
		var ic icd.ICD
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			created := []enumeration.Enumeration{from, to}
			if err := enumerations.NewWriter(tx).CreateMany(ctx, created); err != nil {
				return err
			}
			from, to = created[0], created[1]
			ic = linked(from.Key, "open")
			return icds.NewWriter(tx).Create(ctx, &ic)
		})).To(Succeed())
		rec := &Recorder[icd.Key, icd.Action]{}
		DeferCleanup(icds.OnAction(rec.Record))
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return enumerations.NewWriter(tx).Replace(ctx, from.Key, to.Key)
		})).To(Succeed())
		rewritten := retrieveICD(ctx, icds, db, ic.Key)
		Expect(*statesOf(rewritten, 0)).To(Equal(icd.States{
			Enumeration: to.Key,
			Words:       []icd.Word{{Text: "Wopen", Entry: "up"}},
		}))
		frames := rec.Snapshot()
		Expect(frames).To(HaveLen(1))
		Expect(frames[0].Key).To(Equal(ic.Key))
		Expect(frames[0].Actions).To(Equal([]icd.Action{
			icd.NewCreateAction(icd.CreatePayload{ICD: rewritten}),
		}))
	})

	It("Should keep the words of an enumeration that keeps its entries", func(
		ctx SpecContext,
	) {
		pump := create(ctx, enumeration.Enumeration{
			Name:    "Pump",
			Entries: []enumeration.Entry{{Key: "on", Value: 1, Name: "On"}},
		})
		ic := plant(float(states(valve.Key, "open")), float(states(pump.Key, "on")))
		Expect(svc.NewWriter(tx).Create(ctx, &ic)).To(Succeed())
		Expect(enums.NewWriter(tx).Apply(ctx, valve.Key, enumeration.NewSetAction(
			enumeration.SetPayload{Path: []string{"entries"}, Value: valve.Entries[:1]},
		))).To(Succeed())
		stored := retrieveICD(ctx, svc, tx, ic.Key)
		Expect(wordsOf(stored, 0)).To(BeEmpty())
		Expect(wordsOf(stored, 1)).To(Equal([]icd.Word{{Text: "Won", Entry: "on"}}))
	})

	Describe("StatesOf", func() {
		DescribeTable("Should return the states of each number and boolean field",
			func(variant func(*icd.States) icd.JSONFieldVariant) {
				st := states(valve.Key, "open")
				f := icd.JSONField{Variant: variant(st)}
				Expect(icd.StatesOf(f)).To(BeIdenticalTo(st))
				Expect(icd.StatesOf(icd.JSONField{Variant: variant(nil)})).To(BeNil())
			},
			Entry("float", func(st *icd.States) icd.JSONFieldVariant {
				return icd.FloatJSONField{JSONBaseField: base, States: st}
			}),
			Entry("integer", func(st *icd.States) icd.JSONFieldVariant {
				return icd.IntegerJSONField{JSONBaseField: base, States: st}
			}),
			Entry("unsigned", func(st *icd.States) icd.JSONFieldVariant {
				return icd.UnsignedJSONField{JSONBaseField: base, States: st}
			}),
			Entry("boolean", func(st *icd.States) icd.JSONFieldVariant {
				return icd.BooleanJSONField{JSONBaseField: base, States: st}
			}),
		)

		It("Should return nil for a field kind that has no states", func() {
			Expect(icd.StatesOf(icd.JSONField{
				Variant: icd.StringJSONField{JSONBaseField: base},
			})).To(BeNil())
		})
	})

	Describe("NumberDefault", func() {
		DescribeTable(
			"Should return the default of a number or boolean field",
			func(variant icd.JSONFieldVariant, expected float64) {
				v, ok := icd.NumberDefault(icd.JSONField{Variant: variant})
				Expect(ok).To(BeTrue())
				Expect(v).To(Equal(expected))
			},
			Entry("float", icd.FloatJSONField{Default: new(payload.Float(0.5))}, 0.5),
			Entry(
				"integer",
				icd.IntegerJSONField{Default: new(payload.Integer(-3))},
				-3.0,
			),
			Entry(
				"unsigned",
				icd.UnsignedJSONField{Default: new(payload.Unsigned(7))},
				7.0,
			),
			Entry("true", icd.BooleanJSONField{Default: new(true)}, 1.0),
			Entry("false", icd.BooleanJSONField{Default: new(false)}, 0.0),
		)

		DescribeTable("Should return false for a field with no number default",
			func(v icd.JSONFieldVariant) {
				_, ok := icd.NumberDefault(icd.JSONField{Variant: v})
				Expect(ok).To(BeFalse())
			},
			Entry("no default", icd.IntegerJSONField{}),
			Entry("a string", icd.StringJSONField{Default: new("auto")}),
		)
	})

	Describe("Worded", func() {
		It("Should report a field with words", func() {
			Expect(icd.Worded(float(states(valve.Key, "open")))).To(BeTrue())
		})

		DescribeTable("Should report a field with no words",
			func(f icd.JSONField) { Expect(icd.Worded(f)).To(BeFalse()) },
			Entry("states with no words", float(&icd.States{})),
			Entry("no states", float(nil)),
			Entry("a field kind that has no states", icd.JSONField{
				Variant: icd.StringJSONField{JSONBaseField: base},
			}),
		)
	})

	Describe("WordValues", func() {
		held := func() map[enumeration.Key]enumeration.Enumeration {
			return map[enumeration.Key]enumeration.Enumeration{valve.Key: valve}
		}

		It("Should return the value of the entry of each word, in word order", func() {
			Expect(icd.WordValues(icd.States{
				Enumeration: valve.Key,
				Words: []icd.Word{
					{Text: "OPEN", Entry: "open"},
					{Text: "SHUT", Entry: "closed"},
					{Text: "OPENED", Entry: "open"},
				},
			}, held())).To(Equal([]float64{1, 0, 1}))
		})

		It("Should return a validation error for an enumeration that is absent",
			func() {
				missing := uuid.New()
				Expect(icd.WordValues(*states(missing, "open"), held())).
					Error().To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(
						"enumeration %s does not exist", missing,
					)),
				))
			},
		)

		It("Should return a validation error for an entry that is absent", func() {
			Expect(icd.WordValues(*states(valve.Key, "open", "stuck"), held())).
				Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(
					ContainSubstring(`enumeration "Valve" has no entry "stuck"`),
				),
			))
		})
	})

	Describe("Enumerations", func() {
		It("Should return each enumeration that a field of the ICDs links, by key",
			func(ctx SpecContext) {
				pump := create(ctx, enumeration.Enumeration{
					Name:    "Pump",
					Entries: []enumeration.Entry{{Key: "on", Value: 1, Name: "On"}},
				})
				found := MustSucceed(svc.Enumerations(
					ctx,
					tx,
					plant(
						float(states(valve.Key, "open")),
						float(states(pump.Key, "on")),
					),
					linked(valve.Key, "closed"),
				))
				Expect(found).To(HaveLen(2))
				Expect(found[valve.Key].Name).To(Equal("Valve"))
				Expect(found[pump.Key].Entries).To(HaveExactElements(
					HaveField("Key", "on"),
				))
			},
		)

		It("Should leave out an enumeration that does not exist", func(
			ctx SpecContext,
		) {
			Expect(svc.Enumerations(ctx, tx, linked(uuid.New(), "open"))).
				To(BeEmpty())
		})

		It("Should return nothing for ICDs whose fields link none", func(
			ctx SpecContext,
		) {
			Expect(svc.Enumerations(ctx, tx, plant(float(nil)))).To(BeEmpty())
		})
	})
})
