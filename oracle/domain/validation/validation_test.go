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
)

var _ = Describe("Parse", func() {
	It("should parse required expression", func() {
		domain := resolution.Domain{
			Expressions: []resolution.Expression{{Name: "required"}},
		}
		rules := validation.Parse(domain)
		Expect(rules.Required).To(BeTrue())
	})

	It("should parse finite expression", func() {
		domain := resolution.Domain{
			Expressions: []resolution.Expression{{Name: "finite"}},
		}
		rules := validation.Parse(domain)
		Expect(rules.Finite).To(BeTrue())
		Expect(validation.IsEmpty(rules)).To(BeFalse())
	})

	It("should parse non_nil expression", func() {
		domain := resolution.Domain{
			Expressions: []resolution.Expression{{Name: "non_nil"}},
		}
		rules := validation.Parse(domain)
		Expect(rules.NonNil).To(BeTrue())
		Expect(validation.IsEmpty(rules)).To(BeFalse())
	})

	It("should parse skip expression", func() {
		domain := resolution.Domain{
			Expressions: []resolution.Expression{{Name: "skip"}},
		}
		rules := validation.Parse(domain)
		Expect(rules.Skip).To(BeTrue())
	})

	It("should parse min_length expression", func() {
		domain := resolution.Domain{
			Expressions: []resolution.Expression{{
				Name:   "min_length",
				Values: []resolution.ExpressionValue{{IntValue: 5}},
			}},
		}
		rules := validation.Parse(domain)
		Expect(rules.MinLength).NotTo(BeNil())
		Expect(*rules.MinLength).To(Equal(int64(5)))
	})

	It("should parse max_length expression", func() {
		domain := resolution.Domain{
			Expressions: []resolution.Expression{{
				Name:   "max_length",
				Values: []resolution.ExpressionValue{{IntValue: 100}},
			}},
		}
		rules := validation.Parse(domain)
		Expect(rules.MaxLength).NotTo(BeNil())
		Expect(*rules.MaxLength).To(Equal(int64(100)))
	})

	It("should parse the max_bytes, unique, and multiple_of expressions", func() {
		domain := resolution.Domain{Expressions: []resolution.Expression{
			{Name: "max_bytes", Values: []resolution.ExpressionValue{{IntValue: 4096}}},
			{Name: "unique", Values: []resolution.ExpressionValue{{
				Kind:       resolution.ValueKindIdent,
				IdentValue: "channel",
			}}},
			{Name: "unique", Values: []resolution.ExpressionValue{{
				Kind:       resolution.ValueKindIdent,
				IdentValue: "key",
			}}},
			{Name: "multiple_of", Values: []resolution.ExpressionValue{{
				Kind:        resolution.ValueKindInt,
				IntValue:    1_000_000_000,
				UnitLiteral: "1s",
			}}},
		}}
		rules := validation.Parse(domain)
		Expect(*rules.MaxBytes).To(Equal(int64(4096)))
		Expect(rules.Unique).To(Equal([]string{"channel", "key"}))
		Expect(rules.MultipleOf.Int).To(Equal(int64(1_000_000_000)))
		Expect(rules.MultipleOf.IsInt).To(BeTrue())
	})

	It("should parse a bare and a keyed increasing expression", func() {
		bare := validation.Parse(resolution.Domain{Expressions: []resolution.Expression{
			{Name: "increasing"},
		}})
		Expect(*bare.Increasing).To(BeEmpty())
		keyed := validation.Parse(
			resolution.Domain{Expressions: []resolution.Expression{
				{Name: "increasing", Values: []resolution.ExpressionValue{{
					Kind:       resolution.ValueKindIdent,
					IdentValue: "x",
				}}},
			}},
		)
		Expect(*keyed.Increasing).To(Equal("x"))
	})

	It("should parse min expression with int", func() {
		domain := resolution.Domain{
			Expressions: []resolution.Expression{
				{
					Name: "min",
					Values: []resolution.ExpressionValue{
						{Kind: resolution.ValueKindInt, IntValue: 10},
					},
				},
			},
		}
		rules := validation.Parse(domain)
		Expect(rules.Min).NotTo(BeNil())
		Expect(rules.Min.IsInt).To(BeTrue())
		Expect(rules.Min.Int).To(Equal(int64(10)))
	})

	It("should parse gt expression with int", func() {
		domain := resolution.Domain{
			Expressions: []resolution.Expression{{
				Name: "gt",
				Values: []resolution.ExpressionValue{
					{Kind: resolution.ValueKindInt, IntValue: 0},
				},
			}},
		}
		rules := validation.Parse(domain)
		Expect(rules.GT).NotTo(BeNil())
		Expect(rules.GT.IsInt).To(BeTrue())
		Expect(rules.GT.Int).To(Equal(int64(0)))
		Expect(rules.Min).To(BeNil())
		Expect(validation.IsEmpty(rules)).To(BeFalse())
	})

	It("should parse gt expression with float", func() {
		domain := resolution.Domain{
			Expressions: []resolution.Expression{{
				Name: "gt",
				Values: []resolution.ExpressionValue{
					{Kind: resolution.ValueKindFloat, FloatValue: 0.5},
				},
			}},
		}
		rules := validation.Parse(domain)
		Expect(rules.GT).NotTo(BeNil())
		Expect(rules.GT.IsInt).To(BeFalse())
		Expect(rules.GT.Float).To(Equal(0.5))
	})

	It("should parse min expression with float", func() {
		domain := resolution.Domain{
			Expressions: []resolution.Expression{
				{
					Name: "min",
					Values: []resolution.ExpressionValue{
						{Kind: resolution.ValueKindFloat, FloatValue: 1.5},
					},
				},
			},
		}
		rules := validation.Parse(domain)
		Expect(rules.Min).NotTo(BeNil())
		Expect(rules.Min.IsInt).To(BeFalse())
		Expect(rules.Min.Float).To(Equal(1.5))
	})

	It("should parse max expression", func() {
		domain := resolution.Domain{
			Expressions: []resolution.Expression{
				{
					Name: "max",
					Values: []resolution.ExpressionValue{
						{Kind: resolution.ValueKindInt, IntValue: 100},
					},
				},
			},
		}
		rules := validation.Parse(domain)
		Expect(rules.Max).NotTo(BeNil())
		Expect(rules.Max.Int).To(Equal(int64(100)))
	})

	It("should parse multiple expressions", func() {
		domain := resolution.Domain{
			Expressions: []resolution.Expression{
				{Name: "required"},
				{
					Name:   "min_length",
					Values: []resolution.ExpressionValue{{IntValue: 1}},
				},
				{
					Name:   "max_length",
					Values: []resolution.ExpressionValue{{IntValue: 50}},
				},
			},
		}
		rules := validation.Parse(domain)
		Expect(rules.Required).To(BeTrue())
		Expect(*rules.MinLength).To(Equal(int64(1)))
		Expect(*rules.MaxLength).To(Equal(int64(50)))
	})

	It("should parse pattern expression without message", func() {
		domain := resolution.Domain{
			Expressions: []resolution.Expression{
				{
					Name: "pattern",
					Values: []resolution.ExpressionValue{
						{
							Kind:        resolution.ValueKindString,
							StringValue: "^[a-zA-Z_][a-zA-Z0-9_]*$",
						},
					},
				},
			},
		}
		rules := validation.Parse(domain)
		Expect(rules.Pattern).NotTo(BeNil())
		Expect(*rules.Pattern).To(Equal("^[a-zA-Z_][a-zA-Z0-9_]*$"))
		Expect(rules.PatternMessage).To(BeNil())
	})

	It("should parse pattern expression with message", func() {
		domain := resolution.Domain{
			Expressions: []resolution.Expression{{
				Name: "pattern",
				Values: []resolution.ExpressionValue{
					{
						Kind:        resolution.ValueKindString,
						StringValue: "^[a-zA-Z_][a-zA-Z0-9_]*$",
					},
					{
						Kind:        resolution.ValueKindString,
						StringValue: "Name must be a valid identifier",
					},
				},
			}},
		}
		rules := validation.Parse(domain)
		Expect(rules.Pattern).NotTo(BeNil())
		Expect(*rules.Pattern).To(Equal("^[a-zA-Z_][a-zA-Z0-9_]*$"))
		Expect(rules.PatternMessage).NotTo(BeNil())
		Expect(*rules.PatternMessage).To(Equal("Name must be a valid identifier"))
	})
})

var _ = Describe("NonEmpty", func() {
	required := map[string]resolution.Domain{
		"validate": {Expressions: []resolution.Expression{{Name: "required"}}},
	}
	size := int64(3)
	list := resolution.TypeRef{
		Name:     "Array",
		TypeArgs: []resolution.TypeRef{{Name: "string"}},
	}
	DescribeTable(
		"should report whether a field must hold at least one element",
		func(field resolution.Field, want bool) {
			Expect(validation.NonEmpty(field)).To(Equal(want))
		},
		Entry("a required list", resolution.Field{Type: list, Domains: required}, true),
		Entry("a list without a rule", resolution.Field{Type: list}, false),
		Entry(
			"a list with a positive min_length",
			resolution.Field{Type: list, Domains: map[string]resolution.Domain{
				"validate": {Expressions: []resolution.Expression{{
					Name:   "min_length",
					Values: []resolution.ExpressionValue{{IntValue: 2}},
				}}},
			}},
			true,
		),
		Entry(
			"an optional list",
			resolution.Field{Type: list, Optional: true, Domains: required},
			false,
		),
		Entry(
			"a fixed-size array",
			resolution.Field{
				Type:    resolution.TypeRef{Name: "Array", ArraySize: &size},
				Domains: required,
			},
			false,
		),
		Entry(
			"a string",
			resolution.Field{
				Type:    resolution.TypeRef{Name: "string"},
				Domains: required,
			},
			false,
		),
	)
})

var _ = Describe("IsList", func() {
	size := int64(3)
	DescribeTable(
		"should report whether a type is written as T[]",
		func(ref resolution.TypeRef, want bool) {
			Expect(validation.IsList(ref)).To(Equal(want))
		},
		Entry("a T[]", resolution.TypeRef{Name: "Array"}, true),
		Entry(
			"a fixed-size array",
			resolution.TypeRef{Name: "Array", ArraySize: &size},
			false,
		),
		Entry("a map", resolution.TypeRef{Name: "Map"}, false),
		Entry("a named type", resolution.TypeRef{Name: "test.Names"}, false),
	)
})

var _ = Describe("LessThan", func() {
	ident := func(name string) resolution.ExpressionValue {
		return resolution.ExpressionValue{
			Kind:       resolution.ValueKindIdent,
			IdentValue: name,
		}
	}

	It("should read the field to compare against", func() {
		domains := map[string]resolution.Domain{
			"go": rule("validate", ident("lt"), ident("max_val")),
		}
		Expect(validation.LessThan(domains, "go")).To(Equal(
			&validation.Comparison{Field: "max_val"},
		))
	})

	It("should read a message", func() {
		message := resolution.ExpressionValue{
			Kind:        resolution.ValueKindString,
			StringValue: "Minimum must be less than maximum",
		}
		domains := map[string]resolution.Domain{
			"go": rule("validate", ident("lt"), ident("max_val"), message),
		}
		Expect(validation.LessThan(domains, "go")).To(Equal(&validation.Comparison{
			Field:   "max_val",
			Message: "Minimum must be less than maximum",
		}))
	})

	It("should only read the rule of the given language", func() {
		domains := map[string]resolution.Domain{
			"go": rule("validate", ident("lt"), ident("max_val")),
		}
		Expect(validation.LessThan(domains, "ts")).To(BeNil())
	})
})

var _ = Describe("Matches", func() {
	str := func(v string) resolution.ExpressionValue {
		return resolution.ExpressionValue{
			Kind:        resolution.ValueKindString,
			StringValue: v,
		}
	}
	pattern := resolution.ExpressionValue{
		Kind:       resolution.ValueKindIdent,
		IdentValue: "pattern",
	}

	It("should read the pattern and the message", func() {
		domains := map[string]resolution.Domain{
			"go": rule("validate", pattern, str("^[a-z]+$"), str("lowercase only")),
		}
		Expect(validation.Matches(domains, "go")).To(Equal(&validation.Match{
			Pattern: "^[a-z]+$",
			Message: "lowercase only",
		}))
	})

	It("should only read the rule of the given language", func() {
		domains := map[string]resolution.Domain{
			"go": rule("validate", pattern, str("^[a-z]+$")),
		}
		Expect(validation.Matches(domains, "ts")).To(BeNil())
	})
})

var _ = Describe("IsEmpty", func() {
	It("should return true for nil", func() {
		Expect(validation.IsEmpty(nil)).To(BeTrue())
	})

	It("should return true for empty rules", func() {
		Expect(validation.IsEmpty(&validation.Rules{})).To(BeTrue())
	})

	It("should return false when required is set", func() {
		Expect(validation.IsEmpty(&validation.Rules{Required: true})).To(BeFalse())
	})

	It("should return false when a byte bound, a unique key, or a step is set", func() {
		Expect(validation.IsEmpty(parse("max_bytes", intValue(4)))).To(BeFalse())
		Expect(validation.IsEmpty(parse("unique", resolution.ExpressionValue{
			Kind:       resolution.ValueKindIdent,
			IdentValue: "channel",
		}))).To(BeFalse())
		Expect(validation.IsEmpty(parse("multiple_of", intValue(5)))).To(BeFalse())
	})

	It("should return false when only an increasing rule is set", func() {
		Expect(validation.IsEmpty(&validation.Rules{Increasing: new("")})).To(BeFalse())
	})

	It("should return false when any field is set", func() {
		minLen := int64(1)
		Expect(validation.IsEmpty(&validation.Rules{MinLength: &minLen})).To(BeFalse())
	})

	It("should return false when pattern is set", func() {
		pattern := "^[a-z]+$"
		Expect(validation.IsEmpty(&validation.Rules{Pattern: &pattern})).To(BeFalse())
	})
})

func rule(name string, values ...resolution.ExpressionValue) resolution.Domain {
	return resolution.Domain{
		Expressions: []resolution.Expression{{Name: name, Values: values}},
	}
}

func intValue(v int64) resolution.ExpressionValue {
	return resolution.ExpressionValue{Kind: resolution.ValueKindInt, IntValue: v}
}

func floatValue(v float64) resolution.ExpressionValue {
	return resolution.ExpressionValue{Kind: resolution.ValueKindFloat, FloatValue: v}
}

func parse(name string, values ...resolution.ExpressionValue) *validation.Rules {
	return validation.Parse(rule(name, values...))
}

// newChainTable returns a table holding Rate (distinct over float64, min 0), Hz (alias
// of Rate, max 100), and a cycle between Loop and Back.
func newChainTable() *resolution.Table {
	GinkgoHelper()
	table := resolution.NewTable()
	types := []resolution.Type{
		{
			Name:          "Rate",
			QualifiedName: "Rate",
			Form: resolution.DistinctForm{
				Base: resolution.TypeRef{Name: "float64"},
			},
			Domains: map[string]resolution.Domain{
				"validate": rule("min", intValue(0)),
			},
		},
		{
			Name:          "Hz",
			QualifiedName: "Hz",
			Form: resolution.AliasForm{
				Target: resolution.TypeRef{Name: "Rate"},
			},
			Domains: map[string]resolution.Domain{
				"validate": rule("max", intValue(100)),
			},
		},
		{
			Name:          "Loop",
			QualifiedName: "Loop",
			Form: resolution.AliasForm{
				Target: resolution.TypeRef{Name: "Back"},
			},
		},
		{
			Name:          "Back",
			QualifiedName: "Back",
			Form: resolution.AliasForm{
				Target: resolution.TypeRef{Name: "Loop"},
			},
		},
	}
	for _, t := range types {
		Expect(table.Add(t)).To(Succeed())
	}
	return table
}

func names(types []resolution.Type) []string {
	out := make([]string, len(types))
	for i, t := range types {
		out[i] = t.Name
	}
	return out
}

var _ = Describe("TypeChain", func() {
	It("should follow aliases and distinct bases to a primitive", func() {
		chain := validation.TypeChain(resolution.TypeRef{Name: "Hz"}, newChainTable())
		Expect(names(chain)).To(Equal([]string{"Hz", "Rate"}))
	})

	It("should return nothing for a primitive", func() {
		chain := validation.TypeChain(
			resolution.TypeRef{Name: "float64"},
			newChainTable(),
		)
		Expect(chain).To(BeEmpty())
	})

	It("should return nothing for a type parameter", func() {
		ref := resolution.TypeRef{TypeParam: &resolution.TypeParam{Name: "T"}}
		Expect(validation.TypeChain(ref, newChainTable())).To(BeEmpty())
	})

	It("should stop at a cycle", func() {
		chain := validation.TypeChain(resolution.TypeRef{Name: "Loop"}, newChainTable())
		Expect(names(chain)).To(Equal([]string{"Loop", "Back"}))
	})
})

var _ = Describe("TypeRules", func() {
	It("should merge the rules of every type", func() {
		table := newChainTable()
		rules := validation.TypeRules(
			validation.TypeChain(resolution.TypeRef{Name: "Hz"}, table),
		)
		Expect(rules.Min.Int).To(Equal(int64(0)))
		Expect(rules.Max.Int).To(Equal(int64(100)))
	})

	It("should never skip", func() {
		skipped := resolution.Type{
			Domains: map[string]resolution.Domain{"validate": rule("skip")},
		}
		Expect(validation.TypeRules([]resolution.Type{skipped}).Skip).To(BeFalse())
	})
})

var _ = Describe("Merge", func() {
	It("should keep the lower byte bound", func() {
		merged := validation.Merge(
			parse("max_bytes", intValue(8)),
			parse("max_bytes", intValue(4)),
		)
		Expect(*merged.MaxBytes).To(Equal(int64(4)))
	})

	It("should keep the unique keys of both sides once each", func() {
		ident := func(name string) resolution.ExpressionValue {
			return resolution.ExpressionValue{
				Kind:       resolution.ValueKindIdent,
				IdentValue: name,
			}
		}
		channel := parse("unique", ident("channel"))
		key := parse("unique", ident("key"))
		Expect(validation.Merge(channel, &validation.Rules{}).Unique).
			To(Equal([]string{"channel"}))
		Expect(validation.Merge(key, channel).Unique).
			To(Equal([]string{"channel", "key"}))
		Expect(validation.Merge(channel, channel).Unique).
			To(Equal([]string{"channel"}))
	})

	It("should keep an increasing rule from either side", func() {
		x := &validation.Rules{Increasing: new("x")}
		Expect(*validation.Merge(&validation.Rules{}, x).Increasing).To(Equal("x"))
		Expect(*validation.Merge(x, &validation.Rules{}).Increasing).To(Equal("x"))
	})

	It("should keep a multiple_of step from either side", func() {
		Expect(validation.Merge(parse("multiple_of", intValue(5)), &validation.Rules{}).
			MultipleOf.Int).To(Equal(int64(5)))
		Expect(validation.Merge(&validation.Rules{}, parse("multiple_of", intValue(5))).
			MultipleOf.Int).To(Equal(int64(5)))
	})

	It("should keep the higher lower bound", func() {
		merged := validation.Merge(parse("min", intValue(1)), parse("min", intValue(3)))
		Expect(merged.Min.Int).To(Equal(int64(3)))
	})

	It("should keep the lower upper bound across int and float values", func() {
		merged := validation.Merge(
			parse("max", intValue(1)),
			parse("max", floatValue(0.5)),
		)
		Expect(merged.Max.Float).To(Equal(0.5))
		Expect(merged.Max.IsInt).To(BeFalse())
	})

	It("should keep the first of two equal bounds", func() {
		merged := validation.Merge(
			parse("max", intValue(1)),
			parse("max", floatValue(1)),
		)
		Expect(merged.Max.IsInt).To(BeTrue())
	})

	It("should keep the tighter length bounds", func() {
		merged := validation.Merge(
			validation.Merge(
				parse("min_length", intValue(2)),
				parse("max_length", intValue(10)),
			),
			validation.Merge(
				parse("min_length", intValue(4)),
				parse("max_length", intValue(20)),
			),
		)
		Expect(*merged.MinLength).To(Equal(int64(4)))
		Expect(*merged.MaxLength).To(Equal(int64(10)))
	})

	It("should drop a min that a gt implies", func() {
		merged := validation.Merge(parse("min", intValue(0)), parse("gt", intValue(0)))
		Expect(merged.Min).To(BeNil())
		Expect(merged.GT.Int).To(Equal(int64(0)))
	})

	It("should drop a gt that a min implies", func() {
		merged := validation.Merge(parse("min", intValue(5)), parse("gt", intValue(0)))
		Expect(merged.GT).To(BeNil())
		Expect(merged.Min.Int).To(Equal(int64(5)))
	})

	It("should keep required from either side", func() {
		merged := validation.Merge(&validation.Rules{}, parse("required"))
		Expect(merged.Required).To(BeTrue())
	})

	It("should keep finite from either side", func() {
		Expect(validation.Merge(parse("finite"), &validation.Rules{}).Finite).
			To(BeTrue())
		Expect(validation.Merge(&validation.Rules{}, parse("finite")).Finite).
			To(BeTrue())
	})

	It("should keep non_nil from either side", func() {
		Expect(validation.Merge(parse("non_nil"), &validation.Rules{}).NonNil).
			To(BeTrue())
		Expect(validation.Merge(&validation.Rules{}, parse("non_nil")).NonNil).
			To(BeTrue())
	})

	It("should take a pattern from the side that sets one", func() {
		merged := validation.Merge(&validation.Rules{}, parse(
			"pattern",
			resolution.ExpressionValue{StringValue: "^[a-z]+$"},
		))
		Expect(*merged.Pattern).To(Equal("^[a-z]+$"))
	})
})

var _ = Describe("FieldRules", func() {
	It("should merge the field's rules with its type chain's rules", func() {
		field := resolution.Field{
			Type: resolution.TypeRef{Name: "Hz"},
			Domains: map[string]resolution.Domain{
				"validate": rule("max", intValue(50)),
			},
		}
		rules := validation.FieldRules(field, newChainTable())
		Expect(rules.Min.Int).To(Equal(int64(0)))
		Expect(rules.Max.Int).To(Equal(int64(50)))
	})

	It("should skip only when the field skips", func() {
		field := resolution.Field{
			Type:    resolution.TypeRef{Name: "Hz"},
			Domains: map[string]resolution.Domain{"validate": rule("skip")},
		}
		Expect(validation.FieldRules(field, newChainTable()).Skip).To(BeTrue())
	})
})

var _ = Describe("Number", func() {
	It("should compare integers past float precision exactly", func() {
		big := validation.Number{Int: 9007199254740993, IsInt: true}
		same := validation.Number{Int: 9007199254740993, IsInt: true}
		less := validation.Number{Int: 9007199254740992, IsInt: true}
		Expect(big.Compare(less)).To(Equal(1))
		Expect(less.Compare(big)).To(Equal(-1))
		Expect(big.Compare(same)).To(Equal(0))
	})

	It("should compare an integer with a float", func() {
		one := validation.Number{Int: 1, IsInt: true}
		Expect(one.Compare(validation.Number{Float: 0.5})).To(Equal(1))
	})
})

var _ = Describe("FieldMatches", func() {
	pattern := resolution.ExpressionValue{
		Kind:       resolution.ValueKindIdent,
		IdentValue: "pattern",
	}
	str := func(v string) resolution.ExpressionValue {
		return resolution.ExpressionValue{
			Kind:        resolution.ValueKindString,
			StringValue: v,
		}
	}
	newTable := func() *resolution.Table {
		GinkgoHelper()
		table := resolution.NewTable()
		Expect(table.Add(resolution.Type{
			Name:          "Pointer",
			QualifiedName: "Pointer",
			Form: resolution.AliasForm{
				Target: resolution.TypeRef{Name: "string"},
			},
			Domains: map[string]resolution.Domain{
				"go": rule("validate", pattern, str("^/"), str("starts with /")),
			},
		})).To(Succeed())
		Expect(table.Add(resolution.Type{
			Name:          "Path",
			QualifiedName: "Path",
			Form: resolution.AliasForm{
				Target: resolution.TypeRef{Name: "Pointer"},
			},
		})).To(Succeed())
		return table
	}

	It("should read the rule of the field", func() {
		field := resolution.Field{
			Type: resolution.TypeRef{Name: "Pointer"},
			Domains: map[string]resolution.Domain{
				"go": rule("validate", pattern, str("^a")),
			},
		}
		Expect(validation.FieldMatches(field, newTable(), "go")).To(Equal(
			&validation.Match{Pattern: "^a"},
		))
	})

	It("should read the rule of the type chain", func() {
		field := resolution.Field{Type: resolution.TypeRef{Name: "Path"}}
		Expect(validation.FieldMatches(field, newTable(), "go")).To(Equal(
			&validation.Match{Pattern: "^/", Message: "starts with /"},
		))
	})

	It("should return nil when neither sets a rule", func() {
		field := resolution.Field{Type: resolution.TypeRef{Name: "string"}}
		Expect(validation.FieldMatches(field, newTable(), "go")).To(BeNil())
	})

	It("should only read the rule of the given language", func() {
		field := resolution.Field{Type: resolution.TypeRef{Name: "Pointer"}}
		Expect(validation.FieldMatches(field, newTable(), "ts")).To(BeNil())
	})
})

var _ = Describe("TypeMatches", func() {
	pattern := resolution.ExpressionValue{
		Kind:       resolution.ValueKindIdent,
		IdentValue: "pattern",
	}
	str := func(v string) resolution.ExpressionValue {
		return resolution.ExpressionValue{
			Kind:        resolution.ValueKindString,
			StringValue: v,
		}
	}
	withRule := func(lang, regex string) resolution.Type {
		return resolution.Type{Domains: map[string]resolution.Domain{
			lang: rule("validate", pattern, str(regex)),
		}}
	}

	It("should return the first rule in the chain", func() {
		chain := []resolution.Type{{}, withRule("go", "^a"), withRule("go", "^b")}
		Expect(validation.TypeMatches(chain, "go")).To(Equal(
			&validation.Match{Pattern: "^a"},
		))
	})

	It("should return nil for an empty chain", func() {
		Expect(validation.TypeMatches(nil, "go")).To(BeNil())
	})

	It("should only read the rule of the given language", func() {
		chain := []resolution.Type{withRule("ts", "^a")}
		Expect(validation.TypeMatches(chain, "go")).To(BeNil())
	})
})

var _ = Describe("Language rules", func() {
	pattern := resolution.ExpressionValue{
		Kind:       resolution.ValueKindIdent,
		IdentValue: "pattern",
	}
	str := func(v string) resolution.ExpressionValue {
		return resolution.ExpressionValue{
			Kind:        resolution.ValueKindString,
			StringValue: v,
		}
	}
	newTable := func() *resolution.Table {
		GinkgoHelper()
		table := resolution.NewTable()
		Expect(table.Add(resolution.Type{
			Name:          "Name",
			QualifiedName: "Name",
			Form: resolution.AliasForm{
				Target: resolution.TypeRef{Name: "string"},
			},
			Domains: map[string]resolution.Domain{
				"validate": rule("max_length", intValue(8)),
				"ts":       rule("validate", pattern, str("^ts"), str("ts only")),
			},
		})).To(Succeed())
		return table
	}

	Describe("WithMatch", func() {
		It("should replace the pattern and its message", func() {
			rules := &validation.Rules{
				Pattern:        new("^a"),
				PatternMessage: new("a only"),
			}
			out := validation.WithMatch(rules, &validation.Match{Pattern: "^b"})
			Expect(*out.Pattern).To(Equal("^b"))
			Expect(out.PatternMessage).To(BeNil())
			Expect(*rules.Pattern).To(Equal("^a"))
		})

		It("should return the rules when there is no match", func() {
			rules := &validation.Rules{Pattern: new("^a")}
			Expect(validation.WithMatch(rules, nil)).To(BeIdenticalTo(rules))
		})
	})

	Describe("LangFieldRules", func() {
		It("should use the field's pattern for the language", func() {
			field := resolution.Field{
				Type: resolution.TypeRef{Name: "Name"},
				Domains: map[string]resolution.Domain{
					"py": rule("validate", pattern, str("^py")),
				},
			}
			rules := validation.LangFieldRules(field, newTable(), "py")
			Expect(*rules.Pattern).To(Equal("^py"))
			Expect(*rules.MaxLength).To(Equal(int64(8)))
		})

		It("should use the pattern of the type chain for the language", func() {
			field := resolution.Field{Type: resolution.TypeRef{Name: "Name"}}
			rules := validation.LangFieldRules(field, newTable(), "ts")
			Expect(*rules.Pattern).To(Equal("^ts"))
			Expect(*rules.PatternMessage).To(Equal("ts only"))
			Expect(validation.LangFieldRules(field, newTable(), "py").Pattern).
				To(BeNil())
		})
	})

	Describe("LangTypeRules", func() {
		It("should use the first pattern of the chain for the language", func() {
			chain := validation.TypeChain(resolution.TypeRef{Name: "Name"}, newTable())
			Expect(*validation.LangTypeRules(chain, "ts").Pattern).To(Equal("^ts"))
			Expect(validation.LangTypeRules(chain, "go").Pattern).To(BeNil())
		})

		It("should read the pattern of a base below the first type", func() {
			chain := []resolution.Type{
				{Domains: map[string]resolution.Domain{}},
				{Domains: map[string]resolution.Domain{
					"ts": rule("validate", pattern, str("^base")),
				}},
			}
			Expect(*validation.LangTypeRules(chain, "ts").Pattern).To(Equal("^base"))
		})
	})
})
