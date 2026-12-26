// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package validation_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/oracle/domain/validation"
	"github.com/synnaxlabs/oracle/resolution"
	. "github.com/synnaxlabs/x/testutil"
)

func clampDomains(values ...resolution.ExpressionValue) map[string]resolution.Domain {
	return map[string]resolution.Domain{
		"validate": {
			Name: "validate",
			Expressions: resolution.Expressions{{
				Name:   validation.ClampMaxRule,
				Values: values,
			}},
		},
	}
}

func numberField(name, clampTo string) resolution.Field {
	f := resolution.Field{Name: name, Type: resolution.TypeRef{Name: "float64"}}
	if clampTo != "" {
		f.Domains = clampDomains(ident(clampTo))
	}
	return f
}

var _ = Describe("Clamp", func() {
	Describe("ParseClampMax", func() {
		It("Should return an empty name when the domains set no rule", func() {
			Expect(MustSucceed(validation.ParseClampMax(nil))).To(BeEmpty())
		})

		It("Should return the name of the bounding field", func() {
			Expect(MustSucceed(validation.ParseClampMax(clampDomains(
				ident("sample_rate"),
			)))).To(Equal("sample_rate"))
		})

		DescribeTable("Should refuse a malformed rule",
			func(values ...resolution.ExpressionValue) {
				Expect(validation.ParseClampMax(clampDomains(values...))).Error().
					To(MatchError("must be clamp_max <field>"))
			},
			Entry("no field"),
			Entry("a number", integer(10)),
			Entry("two fields", ident("sample_rate"), ident("stream_rate")),
		)
	})

	Describe("Clamps and ParentClamps", func() {
		var table *resolution.Table
		readClamp := validation.Clamp{Field: "stream_rate", Max: "sample_rate"}
		childClamp := validation.Clamp{Field: "burst_rate", Max: "sample_rate"}

		BeforeEach(func() {
			table = resolution.NewTable()
			Expect(table.Add(resolution.Type{
				Name:          "Read",
				Namespace:     "test",
				QualifiedName: "test.Read",
				Form: resolution.StructForm{Fields: []resolution.Field{
					numberField("sample_rate", ""),
					numberField("stream_rate", "sample_rate"),
				}},
			})).To(Succeed())
			Expect(table.Add(resolution.Type{
				Name:          "Child",
				Namespace:     "test",
				QualifiedName: "test.Child",
				Form: resolution.StructForm{
					Extends: []resolution.TypeRef{{Name: "test.Read"}},
					Fields: []resolution.Field{
						numberField("burst_rate", "sample_rate"),
					},
				},
			})).To(Succeed())
			Expect(table.Add(resolution.Type{
				Name:          "Mode",
				Namespace:     "test",
				QualifiedName: "test.Mode",
				Form: resolution.EnumForm{
					Values: []resolution.EnumValue{{Name: "fast", Value: "Fast"}},
				},
			})).To(Succeed())
		})

		get := func(name string) resolution.Type {
			GinkgoHelper()
			return MustBeOK(table.Get(name))
		}

		It("Should return the rules of a struct's own fields", func() {
			Expect(validation.Clamps(get("test.Read"), table)).
				To(Equal([]validation.Clamp{readClamp}))
		})

		It("Should return inherited rules first, in field order", func() {
			Expect(validation.Clamps(get("test.Child"), table)).
				To(Equal([]validation.Clamp{readClamp, childClamp}))
		})

		It("Should return only the rules of a struct's parents", func() {
			parents := validation.ParentClamps(get("test.Child"), table)
			Expect(parents.Slice()).To(ConsistOf(readClamp))
		})

		It("Should return no parent rules for a struct without parents", func() {
			Expect(validation.ParentClamps(get("test.Read"), table)).To(BeEmpty())
		})

		It("Should return no rules for a type that is not a struct", func() {
			Expect(validation.Clamps(get("test.Mode"), table)).To(BeEmpty())
			Expect(validation.ParentClamps(get("test.Mode"), table)).To(BeEmpty())
		})
	})
})
