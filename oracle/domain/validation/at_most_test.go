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

func atMostDomains(values ...resolution.ExpressionValue) map[string]resolution.Domain {
	return map[string]resolution.Domain{
		"validate": {
			Name: "validate",
			Expressions: resolution.Expressions{{
				Name:   validation.AtMostRule,
				Values: values,
			}},
		},
	}
}

func numberField(name, bound string) resolution.Field {
	f := resolution.Field{Name: name, Type: resolution.TypeRef{Name: "float64"}}
	if bound != "" {
		f.Domains = atMostDomains(ident(bound))
	}
	return f
}

var _ = Describe("AtMost", func() {
	Describe("ParseAtMost", func() {
		It("Should return an empty name when the domains set no rule", func() {
			Expect(MustSucceed(validation.ParseAtMost(nil))).To(BeEmpty())
		})

		It("Should return the name of the bounding field", func() {
			Expect(MustSucceed(validation.ParseAtMost(atMostDomains(
				ident("sample_rate"),
			)))).To(Equal("sample_rate"))
		})

		DescribeTable("Should refuse a malformed rule",
			func(values ...resolution.ExpressionValue) {
				Expect(validation.ParseAtMost(atMostDomains(values...))).Error().
					To(MatchError("must be lte <field>"))
			},
			Entry("no field"),
			Entry("a number", integer(10)),
			Entry("two fields", ident("sample_rate"), ident("stream_rate")),
		)
	})

	Describe("AtMosts and OwnAtMosts", func() {
		var table *resolution.Table
		readRule := validation.AtMost{Field: "stream_rate", Max: "sample_rate"}
		childRule := validation.AtMost{Field: "burst_rate", Max: "sample_rate"}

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
			Expect(validation.AtMosts(get("test.Read"), table)).
				To(Equal([]validation.AtMost{readRule}))
		})

		It("Should return inherited rules first, in field order", func() {
			Expect(validation.AtMosts(get("test.Child"), table)).
				To(Equal([]validation.AtMost{readRule, childRule}))
		})

		It("Should leave out the rules of a struct's parents", func() {
			Expect(validation.OwnAtMosts(get("test.Child"), table)).
				To(Equal([]validation.AtMost{childRule}))
			Expect(validation.OwnAtMosts(get("test.Read"), table)).
				To(Equal([]validation.AtMost{readRule}))
		})

		It("Should return no rules for a type that is not a struct", func() {
			Expect(validation.AtMosts(get("test.Mode"), table)).To(BeEmpty())
			Expect(validation.OwnAtMosts(get("test.Mode"), table)).To(BeEmpty())
		})

		It("Should name the bounding field in the message", func() {
			Expect(readRule.Message()).
				To(Equal("must be less than or equal to the sample rate"))
		})
	})
})
