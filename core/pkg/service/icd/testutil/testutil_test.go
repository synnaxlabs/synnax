// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package testutil_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/enumeration"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/icd/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/scale"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("ExpectStates", func() {
	var (
		db           *gorp.DB
		enumerations *enumeration.Service
		made         enumeration.Enumeration
	)
	BeforeEach(func(ctx SpecContext) {
		db = DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		enumerations = MustOpen(enumeration.OpenService(
			ctx,
			enumeration.ServiceConfig{DB: db},
		))
		created := []enumeration.Enumeration{{
			Name: "Plant: mode",
			Entries: []enumeration.Entry{
				{Key: "a", Value: 1, Name: "idle"},
				{Key: "b", Value: 2, Name: "running"},
			},
		}}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return enumerations.NewWriter(tx).CreateMany(ctx, created)
		})).To(Succeed())
		made = created[0]
	})
	var (
		idle    = enumeration.Entry{Value: 1, Name: "idle"}
		running = enumeration.Entry{Value: 2, Name: "running"}
		missing = uuid.New()
	)
	// mode returns a field named mode whose states link key with words, or that has no
	// states when key is nil.
	mode := func(key uuid.UUID, words ...icd.Word) icd.JSONField {
		f := icd.FloatJSONField{Name: "mode"}
		if key != uuid.Nil() {
			f.States = &icd.States{Enumeration: key, Words: words}
		}
		return icd.JSONField{Variant: f}
	}
	words := []icd.Word{{Text: "idle", Entry: "a"}, {Text: "running", Entry: "b"}}

	It("Should pass for a field with a word for each entry of its enumeration",
		func(ctx SpecContext) {
			testutil.ExpectStates(
				ctx, db, enumerations, mode(made.Key, words...), "Plant: mode",
				idle, running,
			)
		},
	)

	DescribeTable("Should fail",
		func(
			ctx SpecContext,
			field func() icd.JSONField,
			name string,
			entries []enumeration.Entry,
			failure string,
		) {
			Expect(InterceptGomegaFailure(func() {
				testutil.ExpectStates(ctx, db, enumerations, field(), name, entries...)
			})).To(MatchError(ContainSubstring(failure)))
		},
		Entry(
			"for a field with no states",
			func() icd.JSONField { return mode(uuid.Nil()) },
			"Plant: mode",
			[]enumeration.Entry{idle, running},
			"field mode has no states",
		),
		Entry(
			"for an enumeration that does not exist",
			func() icd.JSONField { return mode(missing, words...) },
			"Plant: mode",
			[]enumeration.Entry{idle, running},
			"Enumerations with keys ["+missing.String()+"] not found",
		),
		Entry(
			"for an enumeration with another name",
			func() icd.JSONField { return mode(made.Key, words...) },
			"Plant: state",
			[]enumeration.Entry{idle, running},
			"Expected\n    <string>: Plant: mode\nto equal\n    <string>: Plant: state",
		),
		Entry(
			"for an enumeration with other entries",
			func() icd.JSONField { return mode(made.Key, words...) },
			"Plant: mode",
			[]enumeration.Entry{running, idle},
			"to equal\n    <[]v0.Entry | len:2, cap:2>: [\n        "+
				`{Key: "", Value: 2, Name: "running", Abnormal: false, Color: nil},`,
		),
		Entry(
			"for a word that links another entry",
			func() icd.JSONField {
				return mode(made.Key, icd.Word{Text: "idle", Entry: "b"}, words[1])
			},
			"Plant: mode",
			[]enumeration.Entry{idle, running},
			"Expected\n    <[]v1.Word | len:2, cap:2>: [\n        "+
				`{Text: "idle", Entry: "b"},`,
		),
	)
})

var _ = Describe("Create", func() {
	var (
		db   *gorp.DB
		icds *icd.Service
	)
	BeforeEach(func(ctx SpecContext) {
		db = DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		enumerations := MustOpen(enumeration.OpenService(
			ctx,
			enumeration.ServiceConfig{DB: db},
		))
		icds = MustOpen(icd.OpenService(ctx, icd.ServiceConfig{
			DB:          db,
			ImEx:        imex.NewService(),
			Enumeration: enumerations,
			Scale:       MustOpen(scale.OpenService(ctx, scale.ServiceConfig{DB: db})),
		}))
	})
	create := func(ctx SpecContext, ic *icd.ICD) error {
		return db.WithTx(ctx, func(tx gorp.Tx) error {
			return testutil.Create(ctx, tx, icds, ic)
		})
	}
	name := func(ctx SpecContext, key icd.Key) string {
		GinkgoHelper()
		var ic icd.ICD
		Expect(icds.NewRetrieve().
			Where(icd.MatchKeys(key)).
			Entry(&ic).
			Exec(ctx, db)).To(Succeed())
		return ic.Name
	}

	It("Should take the name of an older ICD", func(ctx SpecContext) {
		old, other := icd.ICD{Name: "Plant"}, icd.ICD{Name: "Tank"}
		Expect(create(ctx, &old)).To(Succeed())
		Expect(create(ctx, &other)).To(Succeed())
		ic := icd.ICD{Name: "Plant"}
		Expect(create(ctx, &ic)).To(Succeed())
		Expect(name(ctx, ic.Key)).To(Equal("Plant"))
		Expect(name(ctx, old.Key)).ToNot(Equal("Plant"))
		Expect(name(ctx, other.Key)).To(Equal("Tank"))
	})

	It("Should return the error of a create that the Core refuses", func(
		ctx SpecContext,
	) {
		Expect(create(ctx, &icd.ICD{})).To(MatchError(validate.ErrValidation))
	})
})

var _ = Describe("KeepAt", func() {
	broken := errors.Wrap(validate.ErrValidation, "value is broken")
	DescribeTable("Should go on past an error only at a path under its prefix",
		func(err error, kept bool) {
			Expect(testutil.KeepAt("targets.0.")(err)).To(Equal(kept))
		},
		Entry(
			"a path under the prefix",
			validate.PathError{
				Err:  broken,
				Path: []string{"targets", "0", "key"},
			},
			true,
		),
		Entry("the path of the prefix",
			validate.PathError{Err: broken, Path: []string{"targets", "0"}}, true),
		Entry("a path that shares the text of the prefix",
			validate.PathError{Err: broken, Path: []string{"targets", "01"}}, false),
		Entry("an error with no path", broken, false),
	)
})
