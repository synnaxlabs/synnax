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
	"github.com/synnaxlabs/synnax/pkg/service/enumeration"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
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
	// linked returns an ICD with one float field that links the enumeration with key
	// and has words for entries.
	linked := func(key enumeration.Key, entries ...string) icd.ICD {
		words := make([]icd.Word, len(entries))
		for i, e := range entries {
			words[i] = icd.Word{Text: "W" + e, Entry: e}
		}
		field := icd.JSONField{Variant: icd.FloatJSONField{
			JSONBaseField: icd.JSONBaseField{Name: "v", Scale: 1, Pointer: "/v"},
			States:        &icd.States{Enumeration: key, Words: words},
		}}
		return icd.ICD{Name: "Plant", Messages: []icd.Message{jsonMessage(field)}}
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
		ic := linked(valve.Key, "closed", "open", "open")
		Expect(svc.NewWriter(tx).Create(ctx, &ic)).To(Succeed())
		Expect(retrieveICD(ctx, svc, tx, ic.Key)).To(Equal(ic))
	})

	It("Should refuse a word that names an entry its enumeration lacks", func(
		ctx SpecContext,
	) {
		ic := linked(valve.Key, "closed", "stuck")
		Expect(svc.NewWriter(tx).Create(ctx, &ic)).To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring(`enumeration "Valve" has no entry "stuck"`)),
		))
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
})
