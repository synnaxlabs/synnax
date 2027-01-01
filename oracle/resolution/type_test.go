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

// tableAdder returns a function that adds a type with name and form to table, in the
// namespace t.
func tableAdder(table *resolution.Table) func(name string, form resolution.TypeForm) {
	return func(name string, form resolution.TypeForm) {
		GinkgoHelper()
		Expect(table.Add(resolution.Type{
			Name:          name,
			QualifiedName: "t." + name,
			Namespace:     "t",
			Form:          form,
		})).To(Succeed())
	}
}

var _ = Describe("MustForm", func() {
	typ := resolution.Type{
		QualifiedName: "rack.Rack",
		Form:          resolution.StructForm{IsRecursive: true},
	}

	It("Should return the form when it has the requested type", func() {
		Expect(resolution.MustForm[resolution.StructForm](typ).IsRecursive).
			To(BeTrue())
	})

	It("Should panic with the type name when the form has another type", func() {
		Expect(func() { resolution.MustForm[resolution.EnumForm](typ) }).
			To(PanicWith(ContainSubstring("rack.Rack is a resolution.StructForm")))
	})
})

var _ = Describe("RetrieveKey", func() {
	withKey := func(name string) resolution.Type {
		return resolution.Type{
			Namespace: "rack",
			Domains: map[string]resolution.Domain{"retrieve": {
				Name: "retrieve",
				Expressions: resolution.Expressions{{
					Name: "key",
					Values: []resolution.ExpressionValue{{
						Kind:        resolution.ValueKindString,
						StringValue: name,
					}},
				}},
			}},
		}
	}

	It("Should return false for a type with no @retrieve key", func() {
		_, ok := resolution.RetrieveKey(resolution.Type{Namespace: "rack"})
		Expect(ok).To(BeFalse())
	})

	It("Should qualify an unqualified name with the type's namespace", func() {
		Expect(MustBeOK(resolution.RetrieveKey(withKey("Key")))).
			To(Equal(resolution.TypeRef{Name: "rack.Key"}))
	})

	It("Should keep a qualified name as written", func() {
		Expect(MustBeOK(resolution.RetrieveKey(withKey("channel.Key")))).
			To(Equal(resolution.TypeRef{Name: "channel.Key"}))
	})
})

var _ = Describe("RemovedMembers", func() {
	str := func(v string) resolution.ExpressionValue {
		return resolution.ExpressionValue{
			Kind:        resolution.ValueKindString,
			StringValue: v,
		}
	}
	expr := func(name string, keys ...string) resolution.Expression {
		values := make([]resolution.ExpressionValue, len(keys))
		for i, k := range keys {
			values[i] = str(k)
		}
		return resolution.Expression{Name: name, Values: values}
	}

	It("Should map each removed member to its migration keys", func() {
		Expect(resolution.RemovedMembers(resolution.Type{
			Domains: map[string]resolution.Domain{"removed": {
				Name: "removed",
				Expressions: resolution.Expressions{
					expr("write", "a", "b"),
					expr("exec", "c"),
				},
			}},
		})).To(Equal(map[string][]string{"write": {"a", "b"}, "exec": {"c"}}))
	})

	It("Should return nil for a type that removes no member", func() {
		Expect(resolution.RemovedMembers(resolution.Type{})).To(BeNil())
	})
})

var _ = Describe("RetrieveNoun", func() {
	withNoun := func(values ...resolution.ExpressionValue) resolution.Type {
		return resolution.Type{
			Domains: map[string]resolution.Domain{"retrieve": {
				Name: "retrieve",
				Expressions: resolution.Expressions{
					{Name: "noun", Values: values},
				},
			}},
		}
	}

	It("Should return the declared noun", func() {
		Expect(MustBeOK(resolution.RetrieveNoun(withNoun(resolution.ExpressionValue{
			Kind:        resolution.ValueKindString,
			StringValue: "named color",
		})))).To(Equal("named color"))
	})

	It("Should return false for a type with no @retrieve noun", func() {
		_, ok := resolution.RetrieveNoun(resolution.Type{})
		Expect(ok).To(BeFalse())
	})

	It("Should return false for a noun with no value", func() {
		_, ok := resolution.RetrieveNoun(withNoun())
		Expect(ok).To(BeFalse())
	})
})

var _ = Describe("InFilterRequest", func() {
	var table *resolution.Table
	BeforeEach(func() {
		table = resolution.NewTable()
		add := func(namespace, name string, filter *resolution.Filter) {
			GinkgoHelper()
			Expect(table.Add(resolution.Type{
				Name:          name,
				QualifiedName: namespace + "." + name,
				Namespace:     namespace,
				Form:          resolution.StructForm{},
				Filter:        filter,
			})).To(Succeed())
		}
		add("t", "Thing", nil)
		add("t", "Where", &resolution.Filter{
			Target:   resolution.TypeRef{Name: "t.Thing"},
			Request:  "t.RetrieveRequest",
			Response: "t.RetrieveResponse",
		})
		add("t", "RetrieveRequest", nil)
		add("t", "RetrieveResponse", nil)
		add(resolution.FilterNamespace, "Set", nil)
	})

	DescribeTable("Should report whether a type is part of a filter request",
		func(name string, in bool) {
			typ := MustBeOK(table.Get(name))
			Expect(resolution.InFilterRequest(typ, table)).To(Equal(in))
		},
		Entry("a filter", "t.Where", true),
		Entry("the request derived from a filter", "t.RetrieveRequest", true),
		Entry("an operator type", resolution.OperatorSet, true),
		Entry("the response derived from a filter", "t.RetrieveResponse", false),
		Entry("a plain struct", "t.Thing", false),
	)
})

var _ = Describe("IsHandle", func() {
	DescribeTable("Should follow a type to handle.Text",
		func(name string, expected bool) {
			ref := func(name string) resolution.TypeRef {
				return resolution.TypeRef{Name: name}
			}
			table := resolution.NewTable()
			for _, typ := range []resolution.Type{
				{
					Name: "Text", Namespace: "handle", QualifiedName: "handle.Text",
					Form: resolution.DistinctForm{Base: ref("string")},
				},
				{
					Name: "Handle", Namespace: "handle", QualifiedName: "handle.Handle",
					Form: resolution.DistinctForm{Base: ref("handle.Text")},
				},
				{
					Name: "Handle", Namespace: "t", QualifiedName: "t.Handle",
					Form: resolution.AliasForm{Target: ref("handle.Handle")},
				},
				{
					Name: "Text", Namespace: "t", QualifiedName: "t.Text",
					Form: resolution.DistinctForm{Base: ref("string")},
				},
				{
					Name: "Thing", Namespace: "t", QualifiedName: "t.Thing",
					Form: resolution.StructForm{},
				},
			} {
				Expect(table.Add(typ)).To(Succeed())
			}
			Expect(resolution.IsHandle(ref(name), table)).To(Equal(expected))
		},
		Entry("the type itself", "handle.Text", true),
		Entry("a type over it", "handle.Handle", true),
		Entry("an alias of a type over it", "t.Handle", true),
		Entry("another text type", "t.Text", false),
		Entry("a string", "string", false),
		Entry("a struct", "t.Thing", false),
		Entry("an unknown type", "t.Unknown", false),
	)
})

var _ = Describe("OperatorMembers", func() {
	DescribeTable(
		"Should return the members of an operator type",
		func(op string, members []string) {
			Expect(MustBeOK(resolution.OperatorMembers(op))).To(Equal(members))
		},
		Entry("a set", resolution.OperatorSet, []string{"eq", "in"}),
		Entry(
			"a string",
			resolution.OperatorString,
			[]string{
				"eq",
				"in",
				"contains",
				"starts_with",
				"regex",
				"case_insensitive",
			},
		),
	)

	It("Should return false for a type that is not an operator", func() {
		_, ok := resolution.OperatorMembers("filter.Thing")
		Expect(ok).To(BeFalse())
	})
})

var _ = Describe("CollectionKind", func() {
	var table *resolution.Table
	ref := func(name string) resolution.TypeRef { return resolution.TypeRef{Name: name} }
	param := func(tp *resolution.TypeParam) resolution.TypeRef {
		return resolution.TypeRef{Name: "T", TypeParam: tp}
	}

	BeforeEach(func() {
		table = resolution.NewTable()
		add := tableAdder(table)
		add("DistinctArray", resolution.DistinctForm{Base: ref("Array")})
		add("AliasMap", resolution.AliasForm{Target: ref("Map")})
		add("AliasArray", resolution.AliasForm{Target: ref("Array")})
		add("AliasToAlias", resolution.AliasForm{Target: ref("t.AliasArray")})
		add("DistinctOverAlias", resolution.DistinctForm{Base: ref("t.AliasArray")})
		add("DistinctScalar", resolution.DistinctForm{Base: ref("uuid")})
		add("User", resolution.StructForm{})
		add("Color", resolution.EnumForm{Values: []resolution.EnumValue{}})
		add("CycleA", resolution.AliasForm{Target: ref("t.CycleB")})
		add("CycleB", resolution.AliasForm{Target: ref("t.CycleA")})
		add("SelfDistinct", resolution.DistinctForm{Base: ref("t.SelfDistinct")})
	})

	DescribeTable(
		"reports whether ref resolves to a collection",
		func(makeRef func() resolution.TypeRef, wantKind string, wantOK bool) {
			kind, ok := resolution.CollectionKind(makeRef(), table)
			Expect(ok).To(Equal(wantOK))
			Expect(kind).To(Equal(wantKind))
		},
		Entry(
			"direct Array",
			func() resolution.TypeRef { return ref("Array") },
			"Array",
			true,
		),
		Entry(
			"direct Map",
			func() resolution.TypeRef { return ref("Map") },
			"Map",
			true,
		),
		Entry(
			"direct record",
			func() resolution.TypeRef { return ref("record") },
			"record",
			true,
		),
		Entry(
			"distinct over Array",
			func() resolution.TypeRef { return ref("t.DistinctArray") },
			"Array",
			true,
		),
		Entry(
			"alias to Map",
			func() resolution.TypeRef { return ref("t.AliasMap") },
			"Map",
			true,
		),
		Entry(
			"alias chain to Array",
			func() resolution.TypeRef { return ref("t.AliasToAlias") },
			"Array",
			true,
		),
		Entry(
			"distinct over alias to Array",
			func() resolution.TypeRef { return ref("t.DistinctOverAlias") },
			"Array",
			true,
		),
		Entry("type param constrained to Array",
			func() resolution.TypeRef {
				c := ref("Array")
				return param(&resolution.TypeParam{Constraint: &c})
			}, "Array", true),
		Entry("type param defaulting to Map",
			func() resolution.TypeRef {
				d := ref("Map")
				return param(&resolution.TypeParam{Default: &d})
			}, "Map", true),
		Entry("type param prefers constraint over default",
			func() resolution.TypeRef {
				c, d := ref("Array"), ref("record")
				return param(&resolution.TypeParam{Constraint: &c, Default: &d})
			}, "Array", true),
		Entry(
			"primitive",
			func() resolution.TypeRef { return ref("string") },
			"",
			false,
		),
		Entry(
			"distinct over scalar",
			func() resolution.TypeRef { return ref("t.DistinctScalar") },
			"",
			false,
		),
		Entry("struct", func() resolution.TypeRef { return ref("t.User") }, "", false),
		Entry("enum", func() resolution.TypeRef { return ref("t.Color") }, "", false),
		Entry(
			"bare type param",
			func() resolution.TypeRef { return param(&resolution.TypeParam{}) },
			"",
			false,
		),
		Entry(
			"unresolved name",
			func() resolution.TypeRef { return ref("t.Missing") },
			"",
			false,
		),
		Entry(
			"cyclic alias chain",
			func() resolution.TypeRef { return ref("t.CycleA") },
			"",
			false,
		),
		Entry(
			"self-referential distinct",
			func() resolution.TypeRef { return ref("t.SelfDistinct") },
			"",
			false,
		),
	)
})

var _ = Describe("ArrayElement", func() {
	var table *resolution.Table
	ref := func(name string, args ...resolution.TypeRef) resolution.TypeRef {
		return resolution.TypeRef{Name: name, TypeArgs: args}
	}

	BeforeEach(func() {
		table = resolution.NewTable()
		add := tableAdder(table)
		add("Levels", resolution.AliasForm{Target: ref("Array", ref("t.Level"))})
		add("Distinct", resolution.DistinctForm{Base: ref("Array", ref("int32"))})
		add("Count", resolution.AliasForm{Target: ref("int32")})
	})

	DescribeTable("Should return the element type of an array",
		func(in resolution.TypeRef, want string) {
			Expect(MustBeOK(resolution.ArrayElement(in, table)).Name).To(Equal(want))
		},
		Entry("an array", ref("Array", ref("string")), "string"),
		Entry("an alias of an array", ref("t.Levels"), "t.Level"),
		Entry("a distinct array", ref("t.Distinct"), "int32"),
	)

	DescribeTable("Should return false when the type is not an array",
		func(in resolution.TypeRef) {
			_, ok := resolution.ArrayElement(in, table)
			Expect(ok).To(BeFalse())
		},
		Entry("a primitive", ref("int32")),
		Entry("an alias of a primitive", ref("t.Count")),
		Entry("a map", ref("Map", ref("string"), ref("string"))),
	)
})

var _ = Describe("ArraySize", func() {
	var table *resolution.Table
	sized := func(n int64) resolution.TypeRef {
		return resolution.TypeRef{Name: "Array", ArraySize: &n}
	}
	ref := func(name string) resolution.TypeRef { return resolution.TypeRef{Name: name} }
	param := func(tp *resolution.TypeParam) resolution.TypeRef {
		return resolution.TypeRef{Name: "T", TypeParam: tp}
	}

	BeforeEach(func() {
		table = resolution.NewTable()
		add := tableAdder(table)
		add("Pair", resolution.AliasForm{Target: sized(2)})
		add("Quad", resolution.DistinctForm{Base: sized(4)})
		add("QuadAlias", resolution.AliasForm{Target: ref("t.Quad")})
		add("List", resolution.AliasForm{Target: ref("Array")})
		add("CycleA", resolution.AliasForm{Target: ref("t.CycleB")})
		add("CycleB", resolution.AliasForm{Target: ref("t.CycleA")})
		def := sized(2)
		tp := resolution.TypeParam{Name: "T", Default: &def}
		tpRef := resolution.TypeRef{TypeParam: &tp}
		add("Wrap", resolution.AliasForm{
			Target:     tpRef,
			TypeParams: []resolution.TypeParam{tp},
		})
		add("Fixed", resolution.DistinctForm{
			Base:       tpRef,
			TypeParams: []resolution.TypeParam{tp},
		})
	})

	DescribeTable(
		"Should return the size of a fixed-size array",
		func(makeRef func() resolution.TypeRef, want int64) {
			Expect(MustBeOK(resolution.ArraySize(makeRef(), table))).To(Equal(want))
		},
		Entry("direct", func() resolution.TypeRef { return sized(3) }, int64(3)),
		Entry("alias", func() resolution.TypeRef { return ref("t.Pair") }, int64(2)),
		Entry("distinct", func() resolution.TypeRef { return ref("t.Quad") }, int64(4)),
		Entry(
			"alias of a distinct",
			func() resolution.TypeRef { return ref("t.QuadAlias") },
			int64(4),
		),
		Entry("type param constraint", func() resolution.TypeRef {
			c := sized(2)
			return param(&resolution.TypeParam{Constraint: &c})
		}, int64(2)),
		Entry("type param default", func() resolution.TypeRef {
			d := ref("t.Pair")
			return param(&resolution.TypeParam{Default: &d})
		}, int64(2)),
		Entry("generic alias with a type argument", func() resolution.TypeRef {
			return resolution.TypeRef{
				Name:     "t.Wrap",
				TypeArgs: []resolution.TypeRef{sized(3)},
			}
		}, int64(3)),
		Entry("generic alias with its default", func() resolution.TypeRef {
			return ref("t.Wrap")
		}, int64(2)),
		Entry("generic distinct with a type argument", func() resolution.TypeRef {
			return resolution.TypeRef{
				Name:     "t.Fixed",
				TypeArgs: []resolution.TypeRef{sized(3)},
			}
		}, int64(3)),
		Entry("generic distinct with its default", func() resolution.TypeRef {
			return ref("t.Fixed")
		}, int64(2)),
	)

	generic := func(name string, arg resolution.TypeRef) resolution.TypeRef {
		return resolution.TypeRef{Name: name, TypeArgs: []resolution.TypeRef{arg}}
	}

	DescribeTable(
		"Should apply the type arguments of a generic alias or distinct type",
		func(makeRef func() resolution.TypeRef, wantKind string, wantSize int64) {
			kind, ok := resolution.CollectionKind(makeRef(), table)
			Expect(ok).To(Equal(wantKind != ""))
			Expect(kind).To(Equal(wantKind))
			size, ok := resolution.ArraySize(makeRef(), table)
			Expect(ok).To(Equal(wantSize != 0))
			Expect(size).To(Equal(wantSize))
		},
		Entry("alias of a string", func() resolution.TypeRef {
			return generic("t.Wrap", ref("string"))
		}, "", int64(0)),
		Entry("alias of a map", func() resolution.TypeRef {
			return generic("t.Wrap", ref("Map"))
		}, "Map", int64(0)),
		Entry("distinct over a string", func() resolution.TypeRef {
			return generic("t.Fixed", ref("string"))
		}, "", int64(0)),
		Entry("nested aliases", func() resolution.TypeRef {
			return generic("t.Wrap", generic("t.Wrap", sized(3)))
		}, "Array", int64(3)),
	)

	DescribeTable(
		"Should return false for a type that is not a fixed-size array",
		func(makeRef func() resolution.TypeRef) {
			_, ok := resolution.ArraySize(makeRef(), table)
			Expect(ok).To(BeFalse())
		},
		Entry("dynamic array", func() resolution.TypeRef { return ref("Array") }),
		Entry("alias of a dynamic array", func() resolution.TypeRef {
			return ref("t.List")
		}),
		Entry("primitive", func() resolution.TypeRef { return ref("string") }),
		Entry("unresolved name", func() resolution.TypeRef { return ref("t.Missing") }),
		Entry("bare type param", func() resolution.TypeRef {
			return param(&resolution.TypeParam{})
		}),
		Entry("cyclic alias chain", func() resolution.TypeRef {
			return ref("t.CycleA")
		}),
	)
})

var _ = Describe("Collection", func() {
	var table *resolution.Table
	ref := func(name string, args ...resolution.TypeRef) resolution.TypeRef {
		return resolution.TypeRef{Name: name, TypeArgs: args}
	}
	tp := resolution.TypeParam{Name: "T"}
	tpRef := resolution.TypeRef{TypeParam: &tp}

	BeforeEach(func() {
		table = resolution.NewTable()
		add := tableAdder(table)
		params := []resolution.TypeParam{tp}
		add("Pair", resolution.StructForm{})
		add("Wrap", resolution.AliasForm{Target: tpRef, TypeParams: params})
		add("Fixed", resolution.DistinctForm{Base: tpRef, TypeParams: params})
		add("Grow", resolution.AliasForm{
			Target:     ref("t.Grow", ref("t.Grow", tpRef)),
			TypeParams: params,
		})
		add("Double", resolution.AliasForm{
			Target:     ref("t.Double", ref("Map", tpRef, tpRef)),
			TypeParams: params,
		})
	})

	It("Should return the collection with its type arguments applied", func() {
		collection := MustBeOK(resolution.Collection(
			ref("t.Wrap", ref("Array", ref("t.Pair"))),
			table,
		))
		Expect(collection.Name).To(Equal("Array"))
		Expect(collection.TypeArgs).To(Equal([]resolution.TypeRef{ref("t.Pair")}))
	})

	It("Should apply the type arguments of a generic distinct type", func() {
		collection := MustBeOK(resolution.Collection(
			ref("t.Fixed", ref("Map", ref("string"), ref("t.Pair"))),
			table,
		))
		Expect(collection.Name).To(Equal("Map"))
		Expect(collection.TypeArgs[1]).To(Equal(ref("t.Pair")))
	})

	It("Should return false for a self-expanding alias", func() {
		_, ok := resolution.Collection(ref("t.Grow", ref("string")), table)
		Expect(ok).To(BeFalse())
	})

	It("Should return false for an alias that doubles at each step", func() {
		_, ok := resolution.Collection(ref("t.Double", ref("string")), table)
		Expect(ok).To(BeFalse())
	})
})

var _ = Describe("Dealias", func() {
	var table *resolution.Table
	ref := func(name string, args ...resolution.TypeRef) resolution.TypeRef {
		return resolution.TypeRef{Name: name, TypeArgs: args}
	}
	tp := resolution.TypeParam{Name: "T"}

	BeforeEach(func() {
		table = resolution.NewTable()
		add := tableAdder(table)
		add("User", resolution.StructForm{})
		add("Box", resolution.StructForm{TypeParams: []resolution.TypeParam{tp}})
		add("AliasUser", resolution.AliasForm{Target: ref("t.User")})
		add("AliasToAlias", resolution.AliasForm{Target: ref("t.AliasUser")})
		add("AliasUUID", resolution.AliasForm{Target: ref("uuid")})
		add("BoxOfUUID", resolution.AliasForm{Target: ref("t.Box", ref("uuid"))})
		add("AliasBox", resolution.AliasForm{
			Target:     ref("t.Box", resolution.TypeRef{TypeParam: &tp}),
			TypeParams: []resolution.TypeParam{tp},
		})
		add("DistinctUser", resolution.DistinctForm{Base: ref("t.User")})
		add("AliasDistinct", resolution.AliasForm{Target: ref("t.DistinctUser")})
		add("AliasMissing", resolution.AliasForm{Target: ref("t.Missing")})
		add("CycleA", resolution.AliasForm{Target: ref("t.CycleB")})
		add("CycleB", resolution.AliasForm{Target: ref("t.CycleA")})
	})

	DescribeTable(
		"Should follow alias declarations to the type they stand for",
		func(in, wantRef resolution.TypeRef) {
			typ, out, ok := resolution.Dealias(in, table)
			Expect(ok).To(BeTrue())
			Expect(out).To(Equal(wantRef))
			Expect(typ.QualifiedName).To(Equal(wantRef.Name))
		},
		Entry("a struct", ref("t.User"), ref("t.User")),
		Entry("an alias of a struct", ref("t.AliasUser"), ref("t.User")),
		Entry("an alias chain", ref("t.AliasToAlias"), ref("t.User")),
		Entry("an alias of a primitive", ref("t.AliasUUID"), ref("uuid")),
		Entry(
			"an alias that fixes a type argument",
			ref("t.BoxOfUUID"),
			ref("t.Box", ref("uuid")),
		),
		Entry(
			"a generic alias, carrying its type argument to the target",
			ref("t.AliasBox", ref("string")),
			ref("t.Box", ref("string")),
		),
		Entry(
			"an alias of a distinct type, stopping at the distinct type",
			ref("t.AliasDistinct"),
			ref("t.DistinctUser"),
		),
	)

	DescribeTable(
		"Should report a reference it cannot follow",
		func(in resolution.TypeRef) {
			_, _, ok := resolution.Dealias(in, table)
			Expect(ok).To(BeFalse())
		},
		Entry("an unresolved name", ref("t.Missing")),
		Entry("an alias of an unresolved name", ref("t.AliasMissing")),
		Entry("a cyclic alias chain", ref("t.CycleA")),
		Entry("a bare type parameter", resolution.TypeRef{TypeParam: &tp}),
	)

	DescribeTable(
		"Should report a distinct type through its aliases",
		func(in resolution.TypeRef, want bool) {
			Expect(resolution.IsDistinct(in, table)).To(Equal(want))
		},
		Entry("a distinct type", ref("t.DistinctUser"), true),
		Entry("an alias of a distinct type", ref("t.AliasDistinct"), true),
		Entry("a struct", ref("t.User"), false),
		Entry("a primitive", ref("uuid"), false),
		Entry("an alias of a primitive", ref("t.AliasUUID"), false),
		Entry("an unresolved name", ref("t.Missing"), false),
	)
})

var _ = Describe("Unified fields through aliases", func() {
	var table *resolution.Table
	ref := func(name string) resolution.TypeRef {
		return resolution.TypeRef{Name: name}
	}
	field := func(name string) resolution.Field {
		return resolution.Field{Name: name, Type: ref("string")}
	}
	names := func(fields []resolution.Field) []string {
		out := make([]string, len(fields))
		for i, f := range fields {
			out[i] = f.Name
		}
		return out
	}

	BeforeEach(func() {
		table = resolution.NewTable()
		add := tableAdder(table)
		add("Base", resolution.StructForm{
			Fields: []resolution.Field{field("label"), field("hidden")},
		})
		add("AliasBase", resolution.AliasForm{Target: ref("t.Base")})
		add("Payload", resolution.StructForm{
			Fields: []resolution.Field{field("on")},
		})
		add("AliasPayload", resolution.AliasForm{Target: ref("t.Payload")})
		add("Panel", resolution.StructForm{
			Extends: []resolution.TypeRef{ref("t.AliasBase")},
			Fields:  []resolution.Field{field("width")},
		})
	})

	It("Should inherit the fields of a base named through an alias", func() {
		Expect(names(resolution.UnifiedFields(table.MustGet("t.Panel"), table))).To(
			Equal([]string{"label", "hidden", "width"}),
		)
	})

	It("Should flatten a variant and a union base named through aliases", func() {
		union := resolution.Type{
			Name:          "Node",
			QualifiedName: "t.Node",
			Namespace:     "t",
			Form: resolution.UnionForm{
				Discriminator: "variant",
				Extends:       []resolution.TypeRef{ref("t.AliasBase")},
			},
		}
		variant := resolution.UnionVariant{Name: "valve", Type: ref("t.AliasPayload")}
		Expect(names(resolution.UnifiedVariantFields(union, variant, table))).To(
			Equal([]string{"label", "hidden", "on"}),
		)
	})
	It("Should fill in the type arguments of a generic base and variant", func() {
		param := resolution.TypeRef{TypeParam: &resolution.TypeParam{Name: "T"}}
		generic := func(name, fieldName string) {
			GinkgoHelper()
			Expect(table.Add(resolution.Type{
				Name:          name,
				QualifiedName: "t." + name,
				Namespace:     "t",
				Form: resolution.StructForm{
					TypeParams: []resolution.TypeParam{{Name: "T"}},
					Fields: []resolution.Field{
						{Name: fieldName, Type: param},
					},
				},
			})).To(Succeed())
		}
		generic("Head", "head")
		generic("Body", "body")
		union := resolution.Type{
			Name:          "Node",
			QualifiedName: "t.Node",
			Namespace:     "t",
			Form: resolution.UnionForm{
				Discriminator: "variant",
				Extends: []resolution.TypeRef{{
					Name: "t.Head", TypeArgs: []resolution.TypeRef{ref("uint8")},
				}},
			},
		}
		variant := resolution.UnionVariant{Name: "valve", Type: resolution.TypeRef{
			Name: "t.Body", TypeArgs: []resolution.TypeRef{ref("string")},
		}}
		fields := resolution.UnifiedVariantFields(union, variant, table)
		Expect(fields).To(HaveLen(2))
		Expect(fields[0].Type).To(Equal(ref("uint8")))
		Expect(fields[1].Type).To(Equal(ref("string")))
	})
})

var _ = Describe("InheritedFields", func() {
	var table *resolution.Table
	ref := func(name string, args ...resolution.TypeRef) resolution.TypeRef {
		return resolution.TypeRef{Name: name, TypeArgs: args}
	}
	field := func(name string) resolution.Field {
		return resolution.Field{Name: name, Type: ref("string")}
	}
	tp := resolution.TypeParam{Name: "T"}

	BeforeEach(func() {
		table = resolution.NewTable()
		add := tableAdder(table)
		add("Root", resolution.StructForm{Fields: []resolution.Field{field("key")}})
		add("Middle", resolution.StructForm{
			Extends: []resolution.TypeRef{ref("t.Root")},
			Fields:  []resolution.Field{field("port")},
		})
		add("Other", resolution.StructForm{
			Fields: []resolution.Field{
				{Name: "port", Type: ref("int32")},
				field("scale"),
			},
		})
		add("Box", resolution.StructForm{
			TypeParams: []resolution.TypeParam{tp},
			Fields: []resolution.Field{
				{Name: "value", Type: resolution.TypeRef{Name: "T", TypeParam: &tp}},
			},
		})
		add("AliasMiddle", resolution.AliasForm{Target: ref("t.Middle")})
		add("AliasBox", resolution.AliasForm{
			Target:     ref("t.Box", resolution.TypeRef{Name: "T", TypeParam: &tp}),
			TypeParams: []resolution.TypeParam{tp},
		})
	})

	It("Should return the fields of every ancestor", func() {
		Expect(
			resolution.InheritedFields([]resolution.TypeRef{ref("t.Middle")}, table),
		).
			To(SatisfyAll(HaveKey("key"), HaveKey("port"), HaveLen(2)))
	})

	It("Should keep the leftmost parent's field on a name collision", func() {
		inherited := resolution.InheritedFields(
			[]resolution.TypeRef{ref("t.Middle"), ref("t.Other")}, table,
		)
		Expect(inherited).To(HaveLen(3))
		Expect(inherited["port"].Type.Name).To(Equal("string"))
	})

	It("Should substitute a generic parent's type arguments", func() {
		inherited := resolution.InheritedFields(
			[]resolution.TypeRef{ref("t.Box", ref("uuid"))}, table,
		)
		Expect(inherited["value"].Type.Name).To(Equal("uuid"))
	})

	It("Should return the fields of a parent named through an alias", func() {
		Expect(resolution.InheritedFields(
			[]resolution.TypeRef{ref("t.AliasMiddle")}, table,
		)).To(SatisfyAll(HaveKey("key"), HaveKey("port")))
	})

	It("Should substitute a type argument passed through a generic alias", func() {
		inherited := resolution.InheritedFields(
			[]resolution.TypeRef{ref("t.AliasBox", ref("uuid"))}, table,
		)
		Expect(inherited["value"].Type.Name).To(Equal("uuid"))
	})

	It("Should return no fields without parents", func() {
		Expect(resolution.InheritedFields(nil, table)).To(BeEmpty())
	})
})

var _ = Describe("TypeArgMap", func() {
	params := []resolution.TypeParam{{Name: "K"}, {Name: "V"}}

	DescribeTable("Should map each parameter to the argument at its position",
		func(args []resolution.TypeRef, expected map[string]resolution.TypeRef) {
			Expect(resolution.TypeArgMap(params, args)).To(Equal(expected))
		},
		Entry("one argument per parameter",
			[]resolution.TypeRef{{Name: "string"}, {Name: "uuid"}},
			map[string]resolution.TypeRef{"K": {Name: "string"}, "V": {Name: "uuid"}},
		),
		Entry("a missing argument",
			[]resolution.TypeRef{{Name: "string"}},
			map[string]resolution.TypeRef{"K": {Name: "string"}},
		),
		Entry("no arguments", nil, map[string]resolution.TypeRef{}),
	)

	It("Should give a missing argument its parameter's default", func() {
		params := []resolution.TypeParam{
			{Name: "K"},
			{Name: "V", Default: &resolution.TypeRef{
				Name: "Pair", TypeArgs: []resolution.TypeRef{{
					TypeParam: &resolution.TypeParam{Name: "K"},
				}},
			}},
		}
		Expect(resolution.TypeArgMap(
			params, []resolution.TypeRef{{Name: "string"}},
		)).To(Equal(map[string]resolution.TypeRef{
			"K": {Name: "string"},
			"V": {Name: "Pair", TypeArgs: []resolution.TypeRef{{Name: "string"}}},
		}))
	})
})

var _ = Describe("MergeOverrideField", func() {
	doc := func(value string) resolution.Domain {
		return resolution.Domain{
			Name: "doc",
			Expressions: resolution.Expressions{{
				Name:   "value",
				Values: []resolution.ExpressionValue{{StringValue: value}},
			}},
		}
	}
	marshal := resolution.Domain{
		Name:        "go",
		Expressions: resolution.Expressions{{Name: "marshal"}},
	}
	parent := resolution.Field{
		Name:     "x",
		Type:     resolution.TypeRef{Name: "int32"},
		Optional: true,
		Default:  &resolution.ExpressionValue{IntValue: 4},
		Domains:  map[string]resolution.Domain{"doc": doc("parent"), "go": marshal},
	}

	It("Should inherit the type, optionality, and default of a typeless child", func() {
		merged := resolution.MergeOverrideField(parent, resolution.Field{Name: "x"})
		Expect(merged.Type.Name).To(Equal("int32"))
		Expect(merged.Optional).To(BeTrue())
		Expect(merged.Default).To(Equal(&resolution.ExpressionValue{IntValue: 4}))
	})

	It("Should keep the optional marker and default of a typeless child", func() {
		merged := resolution.MergeOverrideField(
			resolution.Field{Name: "x", Type: resolution.TypeRef{Name: "int32"}},
			resolution.Field{
				Name:     "x",
				Optional: true,
				Default:  &resolution.ExpressionValue{IntValue: 7},
			},
		)
		Expect(merged.Optional).To(BeTrue())
		Expect(merged.Default).To(Equal(&resolution.ExpressionValue{IntValue: 7}))
	})

	It("Should keep the type, optionality, and default of a typed child", func() {
		merged := resolution.MergeOverrideField(parent, resolution.Field{
			Name: "x",
			Type: resolution.TypeRef{Name: "int64"},
		})
		Expect(merged.Type.Name).To(Equal("int64"))
		Expect(merged.Optional).To(BeFalse())
		Expect(merged.Default).To(BeNil())
	})

	It("Should merge domains, with the child's expressions winning", func() {
		merged := resolution.MergeOverrideField(parent, resolution.Field{
			Name:    "x",
			Domains: map[string]resolution.Domain{"doc": doc("child")},
		})
		Expect(merged.Domains).To(HaveLen(2))
		Expect(merged.Domains["doc"]).To(Equal(doc("child")))
		Expect(merged.Domains["go"]).To(Equal(marshal))
	})

	It("Should drop the domains the child removes", func() {
		merged := resolution.MergeOverrideField(parent, resolution.Field{
			Name:           "x",
			OmittedDomains: []string{"doc"},
		})
		Expect(merged.Domains).To(HaveKey("go"))
		Expect(merged.Domains).ToNot(HaveKey("doc"))
	})
})

var _ = Describe("Type.Actions", func() {
	rename := resolution.Action{Name: "Rename"}
	It("Should return the actions of a struct", func() {
		typ := resolution.Type{Form: resolution.StructForm{
			Actions: []resolution.Action{rename},
		}}
		Expect(typ.Actions()).To(Equal([]resolution.Action{rename}))
	})
	It("Should return the actions of a union", func() {
		typ := resolution.Type{Form: resolution.UnionForm{
			Actions: []resolution.Action{rename},
		}}
		Expect(typ.Actions()).To(Equal([]resolution.Action{rename}))
	})
	It("Should return no actions for any other form", func() {
		Expect(resolution.Type{Form: resolution.EnumForm{}}.Actions()).To(BeEmpty())
	})
})

var _ = Describe("Action.IsAlias", func() {
	DescribeTable(
		"Should report whether the action uses an existing struct as its payload",
		func(action resolution.Action, alias bool) {
			Expect(action.IsAlias()).To(Equal(alias))
		},
		Entry("an alias of a struct", resolution.Action{
			Name:  "Set",
			Alias: resolution.TypeRef{Name: "patch.Set"},
		}, true),
		Entry("an action with its own payload", resolution.Action{
			Name: "SetUsername",
			Fields: []resolution.Field{{
				Name: "username",
				Type: resolution.TypeRef{Name: "string"},
			}},
		}, false),
		Entry("an action with no payload", resolution.Action{Name: "Clear"}, false),
	)
})

var _ = Describe("EnumForm", func() {
	intEnum := func(values ...int64) resolution.EnumForm {
		form := resolution.EnumForm{IsIntEnum: true}
		for i, v := range values {
			form.Values = append(form.Values, resolution.EnumValue{
				Name:  string(rune('a' + i)),
				Value: v,
			})
		}
		return form
	}

	DescribeTable("IntBase",
		func(values []int64, base string) {
			Expect(intEnum(values...).IntBase()).To(Equal(base))
		},
		Entry("no members", []int64{}, "uint8"),
		Entry("uint8 maximum", []int64{0, 255}, "uint8"),
		Entry("past uint8", []int64{0, 256}, "uint16"),
		Entry("uint16 maximum", []int64{65535}, "uint16"),
		Entry("baud rates", []int64{1200, 19200, 230400}, "uint32"),
		Entry("past uint32", []int64{4294967296}, "uint64"),
		Entry("int8 range", []int64{-128, 127}, "int8"),
		Entry("negative past int8", []int64{-1, 128}, "int16"),
		Entry("negative past int16", []int64{-32769, 0}, "int32"),
		Entry("negative past int32", []int64{-1, 2147483648}, "int64"),
	)

	Describe("ZeroMember", func() {
		It("Should return the member of value 0 wherever it sits", func() {
			v := MustBeOK(intEnum(2, 0, 1).ZeroMember())
			Expect(v.Name).To(Equal("b"))
		})
		It("Should return false when no member is 0", func() {
			_, ok := intEnum(1200, 19200).ZeroMember()
			Expect(ok).To(BeFalse())
		})
		It("Should return false for a string enum", func() {
			form := resolution.EnumForm{
				Values: []resolution.EnumValue{{Name: "a", Value: "a"}},
			}
			_, ok := form.ZeroMember()
			Expect(ok).To(BeFalse())
		})
	})

	Describe("Narrows", func() {
		It("Should report true when the enum names a superset", func() {
			form := resolution.EnumForm{Superset: resolution.TypeRef{Name: "x.Base"}}
			Expect(form.Narrows()).To(BeTrue())
		})
		It("Should report false when the enum names no superset", func() {
			Expect(intEnum(0, 1).Narrows()).To(BeFalse())
		})
	})
})

var _ = Describe("DropsUnknown", func() {
	drop := resolution.Type{Domains: map[string]resolution.Domain{"unknown": {
		Name:        "unknown",
		Expressions: resolution.Expressions{{Name: "drop"}},
	}}}

	It("Should report an enum with @unknown drop", func() {
		Expect(resolution.DropsUnknown(drop)).To(BeTrue())
	})

	It("Should not report a type with no @unknown domain", func() {
		Expect(resolution.DropsUnknown(resolution.Type{})).To(BeFalse())
	})
})

var _ = Describe("DropUnknownElem", func() {
	var table *resolution.Table
	BeforeEach(func() {
		table = resolution.NewTable()
		add := tableAdder(table)
		add("Plain", resolution.EnumForm{})
		Expect(table.Add(resolution.Type{
			Name:          "Tag",
			QualifiedName: "t.Tag",
			Namespace:     "t",
			Form:          resolution.EnumForm{},
			Domains: map[string]resolution.Domain{"unknown": {
				Name:        "unknown",
				Expressions: resolution.Expressions{{Name: "drop"}},
			}},
		})).To(Succeed())
		add("Alias", resolution.AliasForm{Target: resolution.TypeRef{Name: "t.Tag"}})
	})
	list := func(elem string) resolution.TypeRef {
		return resolution.TypeRef{
			Name:     "Array",
			TypeArgs: []resolution.TypeRef{{Name: elem}},
		}
	}

	It("Should return the enum of a list of it", func() {
		Expect(MustBeOK(resolution.DropUnknownElem(list("t.Tag"), table)).Name).
			To(Equal("Tag"))
	})

	It("Should return the enum through an alias of the element", func() {
		Expect(MustBeOK(resolution.DropUnknownElem(list("t.Alias"), table)).Name).
			To(Equal("Tag"))
	})

	It("Should not report a list of an enum that keeps unknown values", func() {
		_, ok := resolution.DropUnknownElem(list("t.Plain"), table)
		Expect(ok).To(BeFalse())
	})

	It("Should not report a fixed-size list", func() {
		ref := list("t.Tag")
		ref.ArraySize = new(int64(2))
		_, ok := resolution.DropUnknownElem(ref, table)
		Expect(ok).To(BeFalse())
	})

	It("Should not report a single value", func() {
		_, ok := resolution.DropUnknownElem(resolution.TypeRef{Name: "t.Tag"}, table)
		Expect(ok).To(BeFalse())
	})
})
