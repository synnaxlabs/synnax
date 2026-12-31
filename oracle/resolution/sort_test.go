// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package resolution_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/oracle/resolution"
	. "github.com/synnaxlabs/x/testutil"
)

// sorted returns a field of type ref marked `@index sorted`, naming each of subs.
func sorted(name string, ref resolution.TypeRef, subs ...string) resolution.Field {
	expr := resolution.Expression{Name: "sorted"}
	for _, sub := range subs {
		expr.Values = append(expr.Values, resolution.ExpressionValue{
			Kind:       resolution.ValueKindIdent,
			IdentValue: sub,
		})
	}
	return resolution.Field{
		Name: name,
		Type: ref,
		Domains: map[string]resolution.Domain{
			"index": {Name: "index", Expressions: resolution.Expressions{expr}},
		},
	}
}

// ranked returns a field, level, that orders by the given members of its enum, then by
// then.
func ranked(
	ref resolution.TypeRef, then string, members ...string,
) resolution.Field {
	f := sorted("level", ref, members...)
	dom := f.Domains["index"]
	dom.Expressions = append(dom.Expressions, resolution.Expression{
		Name: "then",
		Values: []resolution.ExpressionValue{
			{Kind: resolution.ValueKindIdent, IdentValue: then},
		},
	})
	f.Domains["index"] = dom
	return f
}

// fallback returns f with an `@index fallback` mark that names the given fields.
func fallback(f resolution.Field, names ...string) resolution.Field {
	expr := resolution.Expression{Name: "fallback"}
	for _, name := range names {
		expr.Values = append(expr.Values, resolution.ExpressionValue{
			Kind:       resolution.ValueKindIdent,
			IdentValue: name,
		})
	}
	dom := f.Domains["index"]
	dom.Name = "index"
	dom.Expressions = append(dom.Expressions, expr)
	f.Domains = map[string]resolution.Domain{"index": dom}
	return f
}

var _ = Describe("Sorts", func() {
	var table *resolution.Table
	BeforeEach(func() {
		table = resolution.NewTable()
		Expect(table.Add(resolution.Type{
			Name:          "Span",
			QualifiedName: "test.Span",
			Namespace:     "test",
			Form: resolution.StructForm{Fields: []resolution.Field{
				{Name: "start", Type: resolution.TypeRef{Name: "int64"}},
				{Name: "end", Type: resolution.TypeRef{Name: "int64"}},
				{Name: "label", Type: resolution.TypeRef{Name: "string"}},
			}},
		})).To(Succeed())
		Expect(table.Add(resolution.Type{
			Name:          "Level",
			QualifiedName: "test.Level",
			Namespace:     "test",
			Form: resolution.EnumForm{Values: []resolution.EnumValue{
				{Name: "low", Value: "low"},
				{Name: "high", Value: "high"},
			}},
		})).To(Succeed())
		Expect(table.Add(resolution.Type{
			Name:          "Code",
			QualifiedName: "test.Code",
			Namespace:     "test",
			Form: resolution.EnumForm{IsIntEnum: true, Values: []resolution.EnumValue{
				{Name: "ok", Value: int64(0)},
			}},
		})).To(Succeed())
	})

	Describe("Enum members", func() {
		var (
			name  = sorted("name", resolution.TypeRef{Name: "string"})
			level = resolution.TypeRef{Name: "test.Level"}
		)

		It("Should rank the members in the order of the mark", func() {
			sorts := MustSucceed(resolution.Sorts([]resolution.Field{
				ranked(level, "name", "high", "low"), name,
			}, table))
			Expect(sorts).To(HaveLen(2))
			Expect(sorts[0].Name).To(Equal("level"))
			Expect(sorts[0].Type).To(Equal(level))
			Expect(sorts[0].Textual).To(BeFalse())
			Expect(sorts[0].Rank).To(HaveExactElements(
				HaveField("Name", "high"), HaveField("Name", "low"),
			))
			Expect(sorts[0].Then).To(HaveValue(Equal(sorts[1])))
		})

		DescribeTable("Should read the enum of a type parameter",
			func(param resolution.TypeParam) {
				sorts := MustSucceed(resolution.Sorts([]resolution.Field{
					ranked(resolution.TypeRef{Name: "L", TypeParam: &param},
						"name", "high", "low",
					),
					name,
				}, table))
				Expect(sorts[0].Type).To(Equal(level))
				Expect(sorts[0].Rank).To(HaveLen(2))
			},
			Entry(
				"from its default", resolution.TypeParam{Name: "L", Default: &level},
			),
			Entry(
				"from its constraint",
				resolution.TypeParam{Name: "L", Constraint: &level},
			),
		)

		DescribeTable("Should reject a mark",
			func(field, then resolution.Field, message string) {
				Expect(resolution.Sorts([]resolution.Field{field, then}, table)).
					Error().To(MatchError(message))
			},
			Entry("that leaves out a member",
				ranked(level, "name", "high"),
				name,
				"level: a sorted enum must be required and list each member once",
			),
			Entry("that repeats a member",
				ranked(level, "name", "high", "high"),
				name,
				"level: a sorted enum must be required and list each member once",
			),
			Entry("that repeats a member beside all of them",
				ranked(level, "name", "high", "low", "high"),
				name,
				"level: a sorted enum must be required and list each member once",
			),
			Entry("that names no member",
				ranked(level, "name", "high", "mid"),
				name,
				"level: a sorted enum must be required and list each member once",
			),
			Entry("on an optional enum",
				func() resolution.Field {
					f := ranked(level, "name", "high", "low")
					f.Optional = true
					return f
				}(),
				name,
				"level: a sorted enum must be required and list each member once",
			),
			Entry(
				"with no field to order ties by",
				sorted("level", level, "high", "low"),
				name,
				"level: a sorted enum needs @index then with an @index sorted text field",
			),
			Entry(
				"whose then field does not exist",
				ranked(level, "title", "high", "low"),
				name,
				"level: a sorted enum needs @index then with an @index sorted text field",
			),
			Entry(
				"whose then field is not sorted",
				ranked(level, "name", "high", "low"),
				resolution.Field{
					Name: "name", Type: resolution.TypeRef{Name: "string"},
				},
				"level: a sorted enum needs @index then with an @index sorted text field",
			),
			Entry(
				"whose then field is not text",
				ranked(level, "count", "high", "low"),
				sorted("count", resolution.TypeRef{Name: "int32"}),
				"level: a sorted enum needs @index then with an @index sorted text field",
			),
			Entry("on an integer enum",
				sorted("code", resolution.TypeRef{Name: "test.Code"}),
				name,
				"code: only a string or a number can be sorted",
			),
		)
	})

	Describe("Fallbacks", func() {
		var (
			text   = resolution.TypeRef{Name: "string"}
			name   = sorted("name", text)
			handle = resolution.Field{Name: "handle", Type: text}
		)

		It("Should hold the text field that the mark names", func() {
			sorts := MustSucceed(resolution.Sorts(
				[]resolution.Field{handle, fallback(name, "handle")}, table,
			))
			Expect(sorts).To(HaveLen(1))
			Expect(sorts[0].Name).To(Equal("name"))
			Expect(sorts[0].Fallback).To(HaveValue(Equal(handle)))
		})

		DescribeTable("Should reject a mark",
			func(field, other resolution.Field) {
				Expect(resolution.Sorts([]resolution.Field{field, other}, table)).
					Error().To(MatchError(
					field.Name + ": @index fallback needs @index sorted on a text " +
						"field and the name of another required text field",
				))
			},
			Entry("on a field that is not sorted",
				fallback(resolution.Field{Name: "name", Type: text}, "handle"), handle,
			),
			Entry("on a number",
				fallback(sorted("count", resolution.TypeRef{Name: "int32"}), "handle"),
				handle,
			),
			Entry("that names no field", fallback(name), handle),
			Entry("that names two fields", fallback(name, "handle", "name"), handle),
			Entry("that names itself", fallback(name, "name"), handle),
			Entry("that names an unknown field", fallback(name, "title"), handle),
			Entry("that names an optional field",
				fallback(name, "handle"),
				resolution.Field{Name: "handle", Type: text, Optional: true},
			),
			Entry("that names a number",
				fallback(name, "handle"),
				resolution.Field{
					Name: "handle", Type: resolution.TypeRef{Name: "int32"},
				},
			),
		)
	})

	It("Should return a sort for each marked field, in field order", func() {
		sorts := MustSucceed(resolution.Sorts([]resolution.Field{
			sorted("name", resolution.TypeRef{Name: "string"}),
			{Name: "count", Type: resolution.TypeRef{Name: "int32"}},
			sorted("span", resolution.TypeRef{Name: "test.Span"}, "start"),
		}, table))
		Expect(sorts).To(HaveLen(2))
		Expect(sorts[0].Name).To(Equal("name"))
		Expect(sorts[0].Textual).To(BeTrue())
		Expect(sorts[0].Leaf().Name).To(Equal("name"))
		Expect(sorts[1].Name).To(Equal("span_start"))
		Expect(sorts[1].Textual).To(BeFalse())
		Expect(sorts[1].Type).To(Equal(resolution.TypeRef{Name: "int64"}))
		Expect(sorts[1].Leaf().Name).To(Equal("start"))
		Expect(sorts[1].Path).To(HaveLen(2))
	})

	It("Should return a sort for each sub-field that a mark names", func() {
		sorts := MustSucceed(resolution.Sorts([]resolution.Field{
			sorted("span", resolution.TypeRef{Name: "test.Span"}, "start", "label"),
		}, table))
		Expect(sorts).To(HaveLen(2))
		Expect(sorts[0].Name).To(Equal("span_start"))
		Expect(sorts[0].Textual).To(BeFalse())
		Expect(sorts[1].Name).To(Equal("span_label"))
		Expect(sorts[1].Textual).To(BeTrue())
		Expect(sorts[1].Leaf().Name).To(Equal("label"))
	})

	It("Should sort a sub-field of a generic struct by its type argument", func() {
		param := resolution.TypeParam{Name: "T"}
		Expect(table.Add(resolution.Type{
			Name:          "Bounds",
			QualifiedName: "test.Bounds",
			Namespace:     "test",
			Form: resolution.StructForm{
				TypeParams: []resolution.TypeParam{param},
				Fields: []resolution.Field{
					{Name: "lower", Type: resolution.TypeRef{TypeParam: &param}},
				},
			},
		})).To(Succeed())
		sorts := MustSucceed(resolution.Sorts([]resolution.Field{
			sorted("bounds", resolution.TypeRef{
				Name:     "test.Bounds",
				TypeArgs: []resolution.TypeRef{{Name: "int64"}},
			}, "lower"),
		}, table))
		Expect(sorts).To(HaveLen(1))
		Expect(sorts[0].Type).To(Equal(resolution.TypeRef{Name: "int64"}))
	})

	It("Should prefer a type argument over the type parameter's default", func() {
		param := resolution.TypeParam{
			Name:    "T",
			Default: &resolution.TypeRef{Name: "float64"},
		}
		Expect(table.Add(resolution.Type{
			Name:          "Bounds",
			QualifiedName: "test.Bounds",
			Namespace:     "test",
			Form: resolution.StructForm{
				TypeParams: []resolution.TypeParam{param},
				Fields: []resolution.Field{
					{Name: "lower", Type: resolution.TypeRef{TypeParam: &param}},
				},
			},
		})).To(Succeed())
		sorts := MustSucceed(resolution.Sorts([]resolution.Field{
			sorted("bounds", resolution.TypeRef{
				Name:     "test.Bounds",
				TypeArgs: []resolution.TypeRef{{Name: "int64"}},
			}, "lower"),
			sorted("default_bounds", resolution.TypeRef{Name: "test.Bounds"}, "lower"),
		}, table))
		Expect(sorts).To(HaveLen(2))
		Expect(sorts[0].Type).To(Equal(resolution.TypeRef{Name: "int64"}))
		Expect(sorts[1].Type).To(Equal(resolution.TypeRef{Name: "float64"}))
	})

	It("Should return no sorts for unmarked fields", func() {
		Expect(resolution.Sorts([]resolution.Field{
			{Name: "count", Type: resolution.TypeRef{Name: "int32"}},
		}, table)).To(BeEmpty())
	})

	DescribeTable("Should reject a mark",
		func(field resolution.Field, message string) {
			Expect(resolution.Sorts([]resolution.Field{field}, table)).
				Error().To(MatchError(message))
		},
		Entry(
			"on an optional field",
			func() resolution.Field {
				f := sorted("name", resolution.TypeRef{Name: "string"})
				f.Optional = true
				return f
			}(),
			"name: an optional field cannot be sorted",
		),
		Entry(
			"that names a sub-field of an optional field",
			func() resolution.Field {
				f := sorted("span", resolution.TypeRef{Name: "test.Span"}, "start")
				f.Optional = true
				return f
			}(),
			"span.start: an optional field cannot be sorted",
		),
		Entry(
			"on a value that is not a string or a number",
			sorted("flag", resolution.TypeRef{Name: "bool"}),
			"flag: only a string or a number can be sorted",
		),
		Entry(
			"that names a sub-field of a value that is not a struct",
			sorted("name", resolution.TypeRef{Name: "string"}, "start"),
			"name: @index sorted start needs a struct",
		),
		Entry(
			"that names no sub-field",
			sorted("span", resolution.TypeRef{Name: "test.Span"}, "start", "stop"),
			"span: Span has no field stop",
		),
		Entry(
			"that shares its field with a lookup mark",
			func() resolution.Field {
				f := sorted("name", resolution.TypeRef{Name: "string"})
				dom := f.Domains["index"]
				dom.Expressions = append(dom.Expressions, resolution.Expression{
					Name: "lookup",
				})
				f.Domains["index"] = dom
				return f
			}(),
			"name: a sorted index answers exact matches, so drop @index lookup",
		),
	)
})
