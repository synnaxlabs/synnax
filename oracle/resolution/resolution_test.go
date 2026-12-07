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
	"github.com/samber/lo"
	"github.com/synnaxlabs/oracle/resolution"
)

var _ = Describe("Table", func() {
	var table *resolution.Table

	BeforeEach(func() {
		table = resolution.NewTable()
	})

	Describe("Built-in Types", func() {
		DescribeTable("registers primitive types",
			func(name string) {
				typ, ok := table.Get(name)
				Expect(ok).To(BeTrue(), "primitive %s should be registered", name)
				_, isPrimitive := typ.Form.(resolution.PrimitiveForm)
				Expect(isPrimitive).To(BeTrue(), "%s should be PrimitiveForm", name)
			},
			Entry("int8", "int8"),
			Entry("int16", "int16"),
			Entry("int32", "int32"),
			Entry("int64", "int64"),
			Entry("uint8", "uint8"),
			Entry("uint12", "uint12"),
			Entry("uint16", "uint16"),
			Entry("uint20", "uint20"),
			Entry("uint32", "uint32"),
			Entry("uint64", "uint64"),
			Entry("float32", "float32"),
			Entry("float64", "float64"),
			Entry("bool", "bool"),
			Entry("string", "string"),
			Entry("uuid", "uuid"),
			Entry("record", "record"),
			Entry("bytes", "bytes"),
			Entry("any", "any"),
		)

		It("registers Array generic builtin with arity 1", func() {
			typ, ok := table.Get("Array")
			Expect(ok).To(BeTrue())
			form, isBuiltinGeneric := typ.Form.(resolution.BuiltinGenericForm)
			Expect(isBuiltinGeneric).To(BeTrue())
			Expect(form.Name).To(Equal("Array"))
			Expect(form.Arity).To(Equal(1))
		})

		It("registers Map generic builtin with arity 2", func() {
			typ, ok := table.Get("Map")
			Expect(ok).To(BeTrue())
			form, isBuiltinGeneric := typ.Form.(resolution.BuiltinGenericForm)
			Expect(isBuiltinGeneric).To(BeTrue())
			Expect(form.Name).To(Equal("Map"))
			Expect(form.Arity).To(Equal(2))
		})
	})

	Describe("Add", func() {
		It("adds new type successfully", func() {
			typ := resolution.Type{
				Name:          "User",
				QualifiedName: "auth.User",
				Namespace:     "auth",
				Form:          resolution.StructForm{Fields: []resolution.Field{}},
			}
			Expect(table.Add(typ)).To(Succeed())

			retrieved, ok := table.Get("auth.User")
			Expect(ok).To(BeTrue())
			Expect(retrieved.Name).To(Equal("User"))
			Expect(retrieved.Namespace).To(Equal("auth"))
		})

		It("rejects duplicate qualified names", func() {
			typ := resolution.Type{
				Name:          "User",
				QualifiedName: "auth.User",
				Namespace:     "auth",
				Form:          resolution.StructForm{},
			}
			Expect(table.Add(typ)).To(Succeed())
			Expect(table.Add(typ)).
				Error().To(MatchError(ContainSubstring("duplicate type")))
		})
	})

	Describe("Get", func() {
		It("returns false for non-existent type", func() {
			_, ok := table.Get("nonexistent.Type")
			Expect(ok).To(BeFalse())
		})
	})

	Describe("MustGet", func() {
		It("panics for non-existent type", func() {
			Expect(func() {
				table.MustGet("nonexistent.Type")
			}).To(Panic())
		})

		It("returns type when it exists", func() {
			Expect(table.Add(resolution.Type{
				Name:          "User",
				QualifiedName: "auth.User",
				Form:          resolution.StructForm{},
			})).To(Succeed())
			typ := table.MustGet("auth.User")
			Expect(typ.Name).To(Equal("User"))
		})
	})

	Describe("Lookup", func() {
		BeforeEach(func() {
			Expect(table.Add(resolution.Type{
				Name:          "User",
				QualifiedName: "auth.User",
				Namespace:     "auth",
				Form:          resolution.StructForm{},
			})).To(Succeed())
		})

		It("finds type by qualified namespace.name", func() {
			typ, ok := table.Lookup("auth", "User")
			Expect(ok).To(BeTrue())
			Expect(typ.QualifiedName).To(Equal("auth.User"))
		})

		It("falls back to unqualified search for primitives", func() {
			typ, ok := table.Lookup("auth", "string")
			Expect(ok).To(BeTrue())
			Expect(typ.Name).To(Equal("string"))
		})

		It("returns false for non-existent types", func() {
			_, ok := table.Lookup("auth", "NonExistent")
			Expect(ok).To(BeFalse())
		})

		It("does not bind a type that another namespace declares", func() {
			_, ok := table.Lookup("billing", "User")
			Expect(ok).To(BeFalse())
		})

		It("follows a redirect to its target", func() {
			table.Redirect("v1.User", "auth.User")
			typ, ok := table.Lookup("v1", "User")
			Expect(ok).To(BeTrue())
			Expect(typ.QualifiedName).To(Equal("auth.User"))
		})
	})

	Describe("Type Filters", func() {
		BeforeEach(func() {
			Expect(table.Add(resolution.Type{
				Name: "User", QualifiedName: "auth.User", Namespace: "auth",
				Form: resolution.StructForm{},
			})).To(Succeed())
			Expect(table.Add(resolution.Type{
				Name: "Status", QualifiedName: "auth.Status", Namespace: "auth",
				Form: resolution.EnumForm{Values: []resolution.EnumValue{}},
			})).To(Succeed())
			Expect(table.Add(resolution.Type{
				Name: "UserID", QualifiedName: "auth.UserID", Namespace: "auth",
				Form: resolution.DistinctForm{Base: resolution.TypeRef{Name: "uuid"}},
			})).To(Succeed())
			Expect(table.Add(resolution.Type{
				Name:          "StringAlias",
				QualifiedName: "auth.StringAlias",
				Namespace:     "auth",
				Form: resolution.AliasForm{
					Target: resolution.TypeRef{Name: "string"},
				},
			})).To(Succeed())
			Expect(table.Add(resolution.Type{
				Name: "Other", QualifiedName: "other.Other", Namespace: "other",
				Form: resolution.StructForm{},
			})).To(Succeed())
		})

		It("filters struct types", func() {
			structs := table.StructTypes()
			Expect(structs).To(HaveLen(2))
			names := []string{structs[0].Name, structs[1].Name}
			Expect(names).To(ContainElements("User", "Other"))
		})

		It("filters enum types", func() {
			enums := table.EnumTypes()
			Expect(enums).To(HaveLen(1))
			Expect(enums[0].Name).To(Equal("Status"))
		})

		It("filters distinct types", func() {
			distincts := table.DistinctTypes()
			Expect(distincts).To(HaveLen(1))
			Expect(distincts[0].Name).To(Equal("UserID"))
		})

		It("filters alias types", func() {
			aliases := table.AliasTypes()
			Expect(aliases).To(HaveLen(1))
			Expect(aliases[0].Name).To(Equal("StringAlias"))
		})

		It("filters types by namespace", func() {
			types := table.TypesInNamespace("auth")
			Expect(types).To(HaveLen(4))
		})

		It("filters types with specific domain", func() {
			Expect(table.Add(resolution.Type{
				Name: "WithGo", QualifiedName: "pkg.WithGo", Namespace: "pkg",
				Form:    resolution.StructForm{},
				Domains: map[string]resolution.Domain{"go": {}},
			})).To(Succeed())
			types := table.TypesWithDomain("go")
			Expect(types).To(HaveLen(1))
			Expect(types[0].Name).To(Equal("WithGo"))
		})
	})

	Describe("Imports", func() {
		It("marks and checks imported paths", func() {
			Expect(table.IsImported("github.com/foo/bar")).To(BeFalse())
			table.MarkImported("github.com/foo/bar")
			Expect(table.IsImported("github.com/foo/bar")).To(BeTrue())
			Expect(table.IsImported("github.com/baz/qux")).To(BeFalse())
		})
	})

	Describe("TopologicalSort", func() {
		It("returns empty slice unchanged", func() {
			sorted := table.TopologicalSort([]resolution.Type{})
			Expect(sorted).To(BeEmpty())
		})

		It("returns single element unchanged", func() {
			types := []resolution.Type{
				{Name: "A", QualifiedName: "ns.A", Form: resolution.StructForm{}},
			}
			sorted := table.TopologicalSort(types)
			Expect(sorted).To(HaveLen(1))
			Expect(sorted[0].Name).To(Equal("A"))
		})

		It("preserves original order when no dependencies", func() {
			types := []resolution.Type{
				{Name: "A", QualifiedName: "ns.A", Form: resolution.StructForm{}},
				{Name: "B", QualifiedName: "ns.B", Form: resolution.StructForm{}},
				{Name: "C", QualifiedName: "ns.C", Form: resolution.StructForm{}},
			}
			sorted := table.TopologicalSort(types)
			Expect(sorted).To(HaveLen(3))
			Expect(sorted[0].Name).To(Equal("A"))
			Expect(sorted[1].Name).To(Equal("B"))
			Expect(sorted[2].Name).To(Equal("C"))
		})

		It("places dependencies before dependents", func() {
			base := resolution.Type{
				Name: "Base", QualifiedName: "ns.Base", Namespace: "ns",
				Form: resolution.StructForm{},
			}
			derived := resolution.Type{
				Name: "Derived", QualifiedName: "ns.Derived", Namespace: "ns",
				Form: resolution.StructForm{
					Fields: []resolution.Field{
						{Name: "base", Type: resolution.TypeRef{Name: "ns.Base"}},
					},
				},
			}
			Expect(table.Add(base)).To(Succeed())
			Expect(table.Add(derived)).To(Succeed())

			// Pass in reverse order - Derived first, then Base
			types := []resolution.Type{
				table.MustGet("ns.Derived"),
				table.MustGet("ns.Base"),
			}
			sorted := table.TopologicalSort(types)
			Expect(sorted[0].Name).To(Equal("Base"))
			Expect(sorted[1].Name).To(Equal("Derived"))
		})

		It("places the types of inherited fields before the child", func() {
			key := resolution.Type{
				Name: "Key", QualifiedName: "ns.Key", Namespace: "ns",
				Form: resolution.AliasForm{Target: resolution.TypeRef{Name: "uuid"}},
			}
			parent := resolution.Type{
				Name: "Parent", QualifiedName: "ns.Parent", Namespace: "ns",
				Form: resolution.StructForm{
					Fields: []resolution.Field{
						{Name: "key", Type: resolution.TypeRef{Name: "ns.Key"}},
					},
				},
			}
			child := resolution.Type{
				Name: "Child", QualifiedName: "ns.Child", Namespace: "ns",
				Form: resolution.StructForm{
					Extends: []resolution.TypeRef{{Name: "ns.Parent"}},
				},
			}
			Expect(table.Add(key)).To(Succeed())
			Expect(table.Add(parent)).To(Succeed())
			Expect(table.Add(child)).To(Succeed())

			sorted := table.TopologicalSort([]resolution.Type{
				table.MustGet("ns.Child"),
				table.MustGet("ns.Key"),
			})
			Expect(sorted[0].Name).To(Equal("Key"))
			Expect(sorted[1].Name).To(Equal("Child"))
		})

		It("handles transitive dependencies", func() {
			a := resolution.Type{
				Name: "A", QualifiedName: "ns.A", Namespace: "ns",
				Form: resolution.StructForm{},
			}
			b := resolution.Type{
				Name: "B", QualifiedName: "ns.B", Namespace: "ns",
				Form: resolution.StructForm{
					Fields: []resolution.Field{
						{Type: resolution.TypeRef{Name: "ns.A"}},
					},
				},
			}
			c := resolution.Type{
				Name: "C", QualifiedName: "ns.C", Namespace: "ns",
				Form: resolution.StructForm{
					Fields: []resolution.Field{
						{Type: resolution.TypeRef{Name: "ns.B"}},
					},
				},
			}
			Expect(table.Add(a)).To(Succeed())
			Expect(table.Add(b)).To(Succeed())
			Expect(table.Add(c)).To(Succeed())

			types := []resolution.Type{
				table.MustGet("ns.C"),
				table.MustGet("ns.A"),
				table.MustGet("ns.B"),
			}
			sorted := table.TopologicalSort(types)
			// A must come before B, B must come before C
			var aIdx, bIdx, cIdx int
			for i, t := range sorted {
				switch t.Name {
				case "A":
					aIdx = i
				case "B":
					bIdx = i
				case "C":
					cIdx = i
				}
			}
			Expect(aIdx).To(BeNumerically("<", bIdx))
			Expect(bIdx).To(BeNumerically("<", cIdx))
		})

		It("handles cyclic dependencies gracefully", func() {
			a := resolution.Type{
				Name: "A", QualifiedName: "ns.A", Namespace: "ns",
				Form: resolution.StructForm{
					Fields: []resolution.Field{
						{Type: resolution.TypeRef{Name: "ns.B"}},
					},
				},
			}
			b := resolution.Type{
				Name: "B", QualifiedName: "ns.B", Namespace: "ns",
				Form: resolution.StructForm{
					Fields: []resolution.Field{
						{Type: resolution.TypeRef{Name: "ns.A"}},
					},
				},
			}
			Expect(table.Add(a)).To(Succeed())
			Expect(table.Add(b)).To(Succeed())

			types := []resolution.Type{table.MustGet("ns.A"), table.MustGet("ns.B")}
			sorted := table.TopologicalSort(types)
			// Both types should be present despite the cycle
			Expect(sorted).To(HaveLen(2))
			names := []string{sorted[0].Name, sorted[1].Name}
			Expect(names).To(ContainElements("A", "B"))
		})

		It("handles alias dependencies", func() {
			base := resolution.Type{
				Name: "Base", QualifiedName: "ns.Base", Namespace: "ns",
				Form: resolution.StructForm{},
			}
			alias := resolution.Type{
				Name: "BaseAlias", QualifiedName: "ns.BaseAlias", Namespace: "ns",
				Form: resolution.AliasForm{Target: resolution.TypeRef{Name: "ns.Base"}},
			}
			Expect(table.Add(base)).To(Succeed())
			Expect(table.Add(alias)).To(Succeed())

			types := []resolution.Type{
				table.MustGet("ns.BaseAlias"),
				table.MustGet("ns.Base"),
			}
			sorted := table.TopologicalSort(types)
			Expect(sorted[0].Name).To(Equal("Base"))
			Expect(sorted[1].Name).To(Equal("BaseAlias"))
		})

		It("handles distinct dependencies", func() {
			base := resolution.Type{
				Name: "Base", QualifiedName: "ns.Base", Namespace: "ns",
				Form: resolution.StructForm{},
			}
			distinct := resolution.Type{
				Name:          "BaseDistinct",
				QualifiedName: "ns.BaseDistinct",
				Namespace:     "ns",
				Form: resolution.DistinctForm{
					Base: resolution.TypeRef{Name: "ns.Base"},
				},
			}
			Expect(table.Add(base)).To(Succeed())
			Expect(table.Add(distinct)).To(Succeed())

			types := []resolution.Type{
				table.MustGet("ns.BaseDistinct"),
				table.MustGet("ns.Base"),
			}
			sorted := table.TopologicalSort(types)
			Expect(sorted[0].Name).To(Equal("Base"))
			Expect(sorted[1].Name).To(Equal("BaseDistinct"))
		})

		It("handles narrowed enum dependencies", func() {
			base := resolution.Type{
				Name: "Base", QualifiedName: "ns.Base", Namespace: "ns",
				Form: resolution.EnumForm{},
			}
			subset := resolution.Type{
				Name: "Subset", QualifiedName: "ns.Subset", Namespace: "ns",
				Form: resolution.EnumForm{
					Superset: resolution.TypeRef{Name: "ns.Base"},
				},
			}
			Expect(table.Add(base)).To(Succeed())
			Expect(table.Add(subset)).To(Succeed())

			sorted := table.TopologicalSort([]resolution.Type{
				table.MustGet("ns.Subset"),
				table.MustGet("ns.Base"),
			})
			Expect(sorted[0].Name).To(Equal("Base"))
			Expect(sorted[1].Name).To(Equal("Subset"))
		})

		It("handles extends dependencies", func() {
			parent := resolution.Type{
				Name: "Parent", QualifiedName: "ns.Parent", Namespace: "ns",
				Form: resolution.StructForm{
					Fields: []resolution.Field{
						{Name: "id", Type: resolution.TypeRef{Name: "uuid"}},
					},
				},
			}
			child := resolution.Type{
				Name: "Child", QualifiedName: "ns.Child", Namespace: "ns",
				Form: resolution.StructForm{
					Extends: []resolution.TypeRef{{Name: "ns.Parent"}},
					Fields: []resolution.Field{
						{Name: "name", Type: resolution.TypeRef{Name: "string"}},
					},
				},
			}
			Expect(table.Add(parent)).To(Succeed())
			Expect(table.Add(child)).To(Succeed())

			types := []resolution.Type{
				table.MustGet("ns.Child"),
				table.MustGet("ns.Parent"),
			}
			sorted := table.TopologicalSort(types)
			Expect(sorted[0].Name).To(Equal("Parent"))
			Expect(sorted[1].Name).To(Equal("Child"))
		})

		It(
			"places a mixin extended by an inline union variant before the union",
			func() {
				mixin := resolution.Type{
					Name: "Mixin", QualifiedName: "ns.Mixin", Namespace: "ns",
					Form: resolution.StructForm{
						Fields: []resolution.Field{
							{Name: "shared", Type: resolution.TypeRef{Name: "string"}},
						},
					},
				}
				payload := resolution.Type{
					Name:          "UAVariantPayload",
					QualifiedName: "ns.UAVariantPayload",
					Namespace:     "ns",
					Synthetic:     true,
					Form: resolution.StructForm{
						Extends: []resolution.TypeRef{{Name: "ns.Mixin"}},
						Fields: []resolution.Field{
							{Name: "extra", Type: resolution.TypeRef{Name: "int32"}},
						},
					},
				}
				union := resolution.Type{
					Name: "U", QualifiedName: "ns.U", Namespace: "ns",
					Form: resolution.UnionForm{
						Discriminator: "type",
						Variants: []resolution.UnionVariant{
							{
								Name:   "a",
								Type:   resolution.TypeRef{Name: "ns.UAVariantPayload"},
								Inline: true,
							},
						},
					},
				}
				Expect(table.Add(mixin)).To(Succeed())
				Expect(table.Add(payload)).To(Succeed())
				Expect(table.Add(union)).To(Succeed())

				types := []resolution.Type{
					table.MustGet("ns.U"),
					table.MustGet("ns.Mixin"),
				}
				sorted := table.TopologicalSort(types)
				var mixinIdx, unionIdx int
				for i, t := range sorted {
					switch t.Name {
					case "Mixin":
						mixinIdx = i
					case "U":
						unionIdx = i
					}
				}
				Expect(mixinIdx).To(BeNumerically("<", unionIdx))
			},
		)
	})
})

var _ = Describe("Type Forms", func() {
	Describe("StructForm", func() {
		It("finds field by name", func() {
			form := resolution.StructForm{
				Fields: []resolution.Field{
					{Name: "id", Type: resolution.TypeRef{Name: "uuid"}},
					{Name: "name", Type: resolution.TypeRef{Name: "string"}},
					{Name: "age", Type: resolution.TypeRef{Name: "int32"}},
				},
			}
			field, ok := form.Field("name")
			Expect(ok).To(BeTrue())
			Expect(field.Name).To(Equal("name"))
			Expect(field.Type.Name).To(Equal("string"))
		})

		It("returns false for non-existent field", func() {
			form := resolution.StructForm{
				Fields: []resolution.Field{{Name: "id"}},
			}
			_, ok := form.Field("nonexistent")
			Expect(ok).To(BeFalse())
		})

		It("detects generic structs", func() {
			form := resolution.StructForm{
				TypeParams: []resolution.TypeParam{{Name: "T"}},
			}
			Expect(form.IsGeneric()).To(BeTrue())
		})

		It("detects non-generic structs", func() {
			form := resolution.StructForm{}
			Expect(form.IsGeneric()).To(BeFalse())
		})
	})

	Describe("AliasForm", func() {
		It("detects generic aliases", func() {
			form := resolution.AliasForm{
				TypeParams: []resolution.TypeParam{{Name: "T"}},
				Target: resolution.TypeRef{
					Name:     "Array",
					TypeArgs: []resolution.TypeRef{{Name: "T"}},
				},
			}
			Expect(form.IsGeneric()).To(BeTrue())
		})
	})

	Describe("TypeParams", func() {
		params := []resolution.TypeParam{{Name: "T"}}
		DescribeTable(
			"Should return the type parameters a form declares",
			func(form resolution.TypeForm, expected []resolution.TypeParam) {
				Expect(resolution.TypeParams(form)).To(Equal(expected))
			},
			Entry("a struct", resolution.StructForm{TypeParams: params}, params),
			Entry("an alias", resolution.AliasForm{TypeParams: params}, params),
			Entry(
				"a distinct type",
				resolution.DistinctForm{TypeParams: params},
				params,
			),
			Entry("an enum", resolution.EnumForm{}, nil),
		)
	})

	Describe("NonDefaultedTypeParams", func() {
		It("returns empty slice for empty input", func() {
			Expect(resolution.NonDefaultedTypeParams(nil)).To(BeEmpty())
			Expect(
				resolution.NonDefaultedTypeParams([]resolution.TypeParam{}),
			).To(BeEmpty())
		})

		It("returns all params when none have a default", func() {
			tps := []resolution.TypeParam{
				{Name: "T"},
				{Name: "U", Constraint: &resolution.TypeRef{Name: "Comparable"}},
			}
			result := resolution.NonDefaultedTypeParams(tps)
			Expect(result).To(HaveLen(2))
			Expect(result[0].Name).To(Equal("T"))
			Expect(result[1].Name).To(Equal("U"))
		})

		It("filters out defaulted params", func() {
			variantRef := resolution.TypeRef{Name: "Variant"}
			tps := []resolution.TypeParam{
				{Name: "Details"},
				{Name: "V", Default: &variantRef},
			}
			result := resolution.NonDefaultedTypeParams(tps)
			Expect(result).To(HaveLen(1))
			Expect(result[0].Name).To(Equal("Details"))
		})

		It("preserves order of non-defaulted params", func() {
			def := resolution.TypeRef{Name: "Default"}
			tps := []resolution.TypeParam{
				{Name: "A", Default: &def},
				{Name: "B"},
				{Name: "C", Default: &def},
				{Name: "D"},
				{Name: "E"},
			}
			result := resolution.NonDefaultedTypeParams(tps)
			Expect(result).To(HaveLen(3))
			Expect(result[0].Name).To(Equal("B"))
			Expect(result[1].Name).To(Equal("D"))
			Expect(result[2].Name).To(Equal("E"))
		})

		It("returns empty slice when every param has a default", func() {
			def := resolution.TypeRef{Name: "Default"}
			tps := []resolution.TypeParam{
				{Name: "A", Default: &def},
				{Name: "B", Default: &def},
			}
			Expect(resolution.NonDefaultedTypeParams(tps)).To(BeEmpty())
		})

		It("does not mutate its input", func() {
			def := resolution.TypeRef{Name: "Default"}
			tps := []resolution.TypeParam{
				{Name: "A", Default: &def},
				{Name: "B"},
			}
			_ = resolution.NonDefaultedTypeParams(tps)
			Expect(tps).To(HaveLen(2))
			Expect(tps[0].Name).To(Equal("A"))
			Expect(tps[0].HasDefault()).To(BeTrue())
		})
	})

	Describe("TypeRef", func() {
		It("detects type parameters", func() {
			ref := resolution.TypeRef{
				TypeParam: &resolution.TypeParam{Name: "T"},
			}
			Expect(ref.IsTypeParam()).To(BeTrue())
		})

		It("detects non-type-parameters", func() {
			ref := resolution.TypeRef{Name: "string"}
			Expect(ref.IsTypeParam()).To(BeFalse())
		})

		It("resolves type from table", func() {
			table := resolution.NewTable()
			Expect(table.Add(resolution.Type{
				Name:          "User",
				QualifiedName: "auth.User",
				Form:          resolution.StructForm{},
			})).To(Succeed())

			ref := resolution.TypeRef{Name: "auth.User"}
			typ, ok := ref.Resolve(table)
			Expect(ok).To(BeTrue())
			Expect(typ.Name).To(Equal("User"))
		})

		It("returns false when type not found", func() {
			table := resolution.NewTable()
			ref := resolution.TypeRef{Name: "nonexistent.Type"}
			_, ok := ref.Resolve(table)
			Expect(ok).To(BeFalse())
		})
	})

	Describe("TypeParam", func() {
		It("detects default value presence", func() {
			withDefault := resolution.TypeParam{
				Name:    "T",
				Default: &resolution.TypeRef{Name: "string"},
			}
			Expect(withDefault.HasDefault()).To(BeTrue())

			withoutDefault := resolution.TypeParam{Name: "T"}
			Expect(withoutDefault.HasDefault()).To(BeFalse())
		})
	})

	Describe("EnumValue", func() {
		It("extracts string value", func() {
			val := resolution.EnumValue{Name: "ACTIVE", Value: "active"}
			Expect(val.StringValue()).To(Equal("active"))
		})

		It("returns empty string for non-string value", func() {
			val := resolution.EnumValue{Name: "ONE", Value: int64(1)}
			Expect(val.StringValue()).To(Equal(""))
		})

		It("extracts int value", func() {
			val := resolution.EnumValue{Name: "ONE", Value: int64(42)}
			Expect(val.IntValue()).To(Equal(int64(42)))
		})

		It("returns zero for non-int value", func() {
			val := resolution.EnumValue{Name: "ACTIVE", Value: "active"}
			Expect(val.IntValue()).To(Equal(int64(0)))
		})
	})
})

var _ = Describe("Domain", func() {
	Describe("Merge", func() {
		It("merges expressions from parent and child", func() {
			parent := resolution.Domain{
				Name: "validation",
				Expressions: resolution.Expressions{
					{Name: "required"},
					{Name: "min", Values: []resolution.ExpressionValue{{IntValue: 0}}},
				},
			}
			child := resolution.Domain{
				Name: "validation",
				Expressions: resolution.Expressions{
					{Name: "min", Values: []resolution.ExpressionValue{{IntValue: 5}}},
					{
						Name:   "max",
						Values: []resolution.ExpressionValue{{IntValue: 100}},
					},
				},
			}
			merged := child.Merge(parent)
			Expect(merged.Name).To(Equal("validation"))
			Expect(merged.Expressions).To(HaveLen(3))
		})

		It("child expressions override parent", func() {
			parent := resolution.Domain{
				Name: "go",
				Expressions: resolution.Expressions{
					{
						Name:   "output",
						Values: []resolution.ExpressionValue{{StringValue: "old/path"}},
					},
				},
			}
			child := resolution.Domain{
				Name: "go",
				Expressions: resolution.Expressions{
					{
						Name:   "output",
						Values: []resolution.ExpressionValue{{StringValue: "new/path"}},
					},
				},
			}
			merged := child.Merge(parent)
			expr, ok := merged.Expressions.Find("output")
			Expect(ok).To(BeTrue())
			Expect(expr.Values[0].StringValue).To(Equal("new/path"))
		})

		It("keeps one unique rule for each key", func() {
			unique := func(key string) resolution.Expression {
				return resolution.Expression{
					Name:   "unique",
					Values: []resolution.ExpressionValue{{IdentValue: key}},
				}
			}
			parent := resolution.Domain{
				Name:        "validate",
				Expressions: resolution.Expressions{unique("channel"), unique("key")},
			}
			child := resolution.Domain{
				Name:        "validate",
				Expressions: resolution.Expressions{unique("key"), unique("name")},
			}
			Expect(child.Merge(parent).Expressions).To(Equal(resolution.Expressions{
				unique("channel"),
				unique("key"),
				unique("name"),
			}))
		})
	})

	Describe("Expression.Identity", func() {
		It("is the name of a rule that is not unique", func() {
			expr := resolution.Expression{
				Name:   "min",
				Values: []resolution.ExpressionValue{{IntValue: 5}},
			}
			Expect(expr.Identity()).To(Equal("min"))
		})

		It("is the name and key of a unique rule", func() {
			expr := resolution.Expression{
				Name:   "unique",
				Values: []resolution.ExpressionValue{{IdentValue: "key"}},
			}
			Expect(expr.Identity()).To(Equal("unique key"))
		})
	})

	Describe("Expressions.Find", func() {
		It("finds expression by name", func() {
			exprs := resolution.Expressions{
				{Name: "required"},
				{
					Name:   "default",
					Values: []resolution.ExpressionValue{{StringValue: "test"}},
				},
				{
					Name:   "min_length",
					Values: []resolution.ExpressionValue{{IntValue: 5}},
				},
			}
			expr, ok := exprs.Find("default")
			Expect(ok).To(BeTrue())
			Expect(expr.Values[0].StringValue).To(Equal("test"))
		})

		It("returns false for non-existent expression", func() {
			exprs := resolution.Expressions{{Name: "required"}}
			_, ok := exprs.Find("nonexistent")
			Expect(ok).To(BeFalse())
		})
	})
})

var _ = Describe("Primitive Helpers", func() {
	DescribeTable("IsPrimitive",
		func(name string, expected bool) {
			Expect(resolution.IsPrimitive(name)).To(Equal(expected))
		},
		Entry("string", "string", true),
		Entry("uuid", "uuid", true),
		Entry("int32", "int32", true),
		Entry("float64", "float64", true),
		Entry("bool", "bool", true),
		Entry("record", "record", true),
		Entry("bytes", "bytes", true),
		Entry("nil", "nil", true),
		Entry("User", "User", false),
		Entry("Array", "Array", false),
	)

	DescribeTable("IsConstraint",
		func(name string, expected bool) {
			Expect(resolution.IsConstraint(name)).To(Equal(expected))
		},
		Entry("comparable", "comparable", true),
		Entry("numeric", "numeric", true),
		Entry("string is not a constraint", "string", false),
		Entry("unknown is not a constraint", "Unknown", false),
		Entry("empty string", "", false),
	)

	DescribeTable("IsStringPrimitive",
		func(name string, expected bool) {
			Expect(resolution.IsStringPrimitive(name)).To(Equal(expected))
		},
		Entry("string", "string", true),
		Entry("uuid", "uuid", true),
		Entry("int32", "int32", false),
	)

	DescribeTable("IsNumberPrimitive",
		func(name string, expected bool) {
			Expect(resolution.IsNumberPrimitive(name)).To(Equal(expected))
		},
		Entry("int8", "int8", true),
		Entry("uint64", "uint64", true),
		Entry("float32", "float32", true),
		Entry("string", "string", false),
	)
})

var _ = Describe("UnifiedFields", func() {
	var table *resolution.Table

	BeforeEach(func() {
		table = resolution.NewTable()
	})

	It("returns fields directly for struct without extends", func() {
		typ := resolution.Type{
			Name:          "Simple",
			QualifiedName: "ns.Simple",
			Form: resolution.StructForm{
				Fields: []resolution.Field{
					{Name: "id", Type: resolution.TypeRef{Name: "uuid"}},
					{Name: "name", Type: resolution.TypeRef{Name: "string"}},
				},
			},
		}
		fields := resolution.UnifiedFields(typ, table)
		Expect(fields).To(HaveLen(2))
		Expect(fields[0].Name).To(Equal("id"))
		Expect(fields[1].Name).To(Equal("name"))
	})

	It("returns nil for non-struct types", func() {
		typ := resolution.Type{
			Name:          "Status",
			QualifiedName: "ns.Status",
			Form:          resolution.EnumForm{},
		}
		fields := resolution.UnifiedFields(typ, table)
		Expect(fields).To(BeNil())
	})

	It("includes parent fields", func() {
		parent := resolution.Type{
			Name:          "Parent",
			QualifiedName: "ns.Parent",
			Namespace:     "ns",
			Form: resolution.StructForm{
				Fields: []resolution.Field{
					{Name: "id", Type: resolution.TypeRef{Name: "uuid"}},
				},
			},
		}
		child := resolution.Type{
			Name:          "Child",
			QualifiedName: "ns.Child",
			Namespace:     "ns",
			Form: resolution.StructForm{
				Extends: []resolution.TypeRef{{Name: "ns.Parent"}},
				Fields: []resolution.Field{
					{Name: "name", Type: resolution.TypeRef{Name: "string"}},
				},
			},
		}
		Expect(table.Add(parent)).To(Succeed())
		Expect(table.Add(child)).To(Succeed())

		fields := resolution.UnifiedFields(child, table)
		Expect(fields).To(HaveLen(2))
		names := []string{fields[0].Name, fields[1].Name}
		Expect(names).To(ContainElements("id", "name"))
	})

	It("child fields override parent fields", func() {
		parent := resolution.Type{
			Name:          "Parent",
			QualifiedName: "ns.Parent",
			Namespace:     "ns",
			Form: resolution.StructForm{
				Fields: []resolution.Field{
					{Name: "name", Type: resolution.TypeRef{Name: "string"}},
				},
			},
		}
		child := resolution.Type{
			Name:          "Child",
			QualifiedName: "ns.Child",
			Namespace:     "ns",
			Form: resolution.StructForm{
				Extends: []resolution.TypeRef{{Name: "ns.Parent"}},
				Fields: []resolution.Field{
					{
						Name: "name",
						Type: resolution.TypeRef{Name: "uuid"},
					}, // override with different type
				},
			},
		}
		Expect(table.Add(parent)).To(Succeed())
		Expect(table.Add(child)).To(Succeed())

		fields := resolution.UnifiedFields(child, table)
		Expect(fields).To(HaveLen(1))
		Expect(fields[0].Name).To(Equal("name"))
		Expect(fields[0].Type.Name).To(Equal("uuid"))
	})

	It("respects omitted fields from parent", func() {
		parent := resolution.Type{
			Name:          "Parent",
			QualifiedName: "ns.Parent",
			Namespace:     "ns",
			Form: resolution.StructForm{
				Fields: []resolution.Field{
					{Name: "id", Type: resolution.TypeRef{Name: "uuid"}},
					{Name: "internal", Type: resolution.TypeRef{Name: "string"}},
				},
			},
		}
		child := resolution.Type{
			Name:          "Child",
			QualifiedName: "ns.Child",
			Namespace:     "ns",
			Form: resolution.StructForm{
				Extends:       []resolution.TypeRef{{Name: "ns.Parent"}},
				OmittedFields: []string{"internal"},
				Fields: []resolution.Field{
					{Name: "name", Type: resolution.TypeRef{Name: "string"}},
				},
			},
		}
		Expect(table.Add(parent)).To(Succeed())
		Expect(table.Add(child)).To(Succeed())

		fields := resolution.UnifiedFields(child, table)
		names := make([]string, len(fields))
		for i, f := range fields {
			names[i] = f.Name
		}
		Expect(names).To(ContainElements("id", "name"))
		Expect(names).NotTo(ContainElement("internal"))
	})
})

var _ = Describe("SubstituteTypeRef", func() {
	It("substitutes type parameter with concrete type", func() {
		ref := resolution.TypeRef{
			TypeParam: &resolution.TypeParam{Name: "T"},
		}
		typeArgMap := map[string]resolution.TypeRef{
			"T": {Name: "string"},
		}
		result := resolution.SubstituteTypeRef(ref, typeArgMap)
		Expect(result.Name).To(Equal("string"))
		Expect(result.IsTypeParam()).To(BeFalse())
	})

	It("returns original ref when type param not in map", func() {
		ref := resolution.TypeRef{
			TypeParam: &resolution.TypeParam{Name: "U"},
		}
		typeArgMap := map[string]resolution.TypeRef{
			"T": {Name: "string"},
		}
		result := resolution.SubstituteTypeRef(ref, typeArgMap)
		Expect(result.IsTypeParam()).To(BeTrue())
		Expect(result.TypeParam.Name).To(Equal("U"))
	})

	It("returns non-type-param refs unchanged when no type args", func() {
		ref := resolution.TypeRef{Name: "string"}
		result := resolution.SubstituteTypeRef(ref, map[string]resolution.TypeRef{})
		Expect(result.Name).To(Equal("string"))
	})

	It("recursively substitutes type args", func() {
		ref := resolution.TypeRef{
			Name: "Array",
			TypeArgs: []resolution.TypeRef{
				{TypeParam: &resolution.TypeParam{Name: "T"}},
			},
		}
		typeArgMap := map[string]resolution.TypeRef{
			"T": {Name: "int32"},
		}
		result := resolution.SubstituteTypeRef(ref, typeArgMap)
		Expect(result.Name).To(Equal("Array"))
		Expect(result.TypeArgs).To(HaveLen(1))
		Expect(result.TypeArgs[0].Name).To(Equal("int32"))
	})

	It("handles nested generic substitution", func() {
		// Map<K, Array<V>>
		ref := resolution.TypeRef{
			Name: "Map",
			TypeArgs: []resolution.TypeRef{
				{TypeParam: &resolution.TypeParam{Name: "K"}},
				{
					Name: "Array",
					TypeArgs: []resolution.TypeRef{
						{TypeParam: &resolution.TypeParam{Name: "V"}},
					},
				},
			},
		}
		typeArgMap := map[string]resolution.TypeRef{
			"K": {Name: "string"},
			"V": {Name: "uuid"},
		}
		result := resolution.SubstituteTypeRef(ref, typeArgMap)
		Expect(result.Name).To(Equal("Map"))
		Expect(result.TypeArgs[0].Name).To(Equal("string"))
		Expect(result.TypeArgs[1].Name).To(Equal("Array"))
		Expect(result.TypeArgs[1].TypeArgs[0].Name).To(Equal("uuid"))
	})
})

var _ = Describe("RefersTo", func() {
	const target = "ns.Target"

	var table *resolution.Table

	BeforeEach(func() {
		table = resolution.NewTable()
		Expect(table.Add(resolution.Type{
			Name:          "Target",
			QualifiedName: target,
			Namespace:     "ns",
			Form:          resolution.StructForm{},
		})).To(Succeed())
	})

	It("returns true on a direct name match", func() {
		ref := resolution.TypeRef{Name: target}
		Expect(resolution.RefersTo(ref, target, table)).To(BeTrue())
	})

	It("returns true when the match is nested in a type argument", func() {
		ref := resolution.TypeRef{
			Name:     "Array",
			TypeArgs: []resolution.TypeRef{{Name: target}},
		}
		Expect(resolution.RefersTo(ref, target, table)).To(BeTrue())
	})

	It("returns true when the match is deep in nested type arguments", func() {
		ref := resolution.TypeRef{
			Name: "Map",
			TypeArgs: []resolution.TypeRef{
				{Name: "string"},
				{Name: "Array", TypeArgs: []resolution.TypeRef{{Name: target}}},
			},
		}
		Expect(resolution.RefersTo(ref, target, table)).To(BeTrue())
	})

	It("returns true when the match is reachable through a struct field", func() {
		Expect(table.Add(resolution.Type{
			Name: "HasTarget", QualifiedName: "ns.HasTarget", Namespace: "ns",
			Form: resolution.StructForm{
				Fields: []resolution.Field{
					{Name: "t", Type: resolution.TypeRef{Name: target}},
				},
			},
		})).To(Succeed())
		ref := resolution.TypeRef{Name: "ns.HasTarget"}
		Expect(resolution.RefersTo(ref, target, table)).To(BeTrue())
	})

	It(
		"returns true when the match is reachable through a struct extends base",
		func() {
			Expect(table.Add(resolution.Type{
				Name: "Base", QualifiedName: "ns.Base", Namespace: "ns",
				Form: resolution.StructForm{
					Fields: []resolution.Field{
						{Name: "t", Type: resolution.TypeRef{Name: target}},
					},
				},
			})).To(Succeed())
			Expect(table.Add(resolution.Type{
				Name: "Child", QualifiedName: "ns.Child", Namespace: "ns",
				Form: resolution.StructForm{
					Extends: []resolution.TypeRef{{Name: "ns.Base"}},
				},
			})).To(Succeed())
			ref := resolution.TypeRef{Name: "ns.Child"}
			Expect(resolution.RefersTo(ref, target, table)).To(BeTrue())
		},
	)

	It(
		"returns true when the match is reachable through a union variant payload",
		func() {
			Expect(table.Add(resolution.Type{
				Name: "Payload", QualifiedName: "ns.Payload", Namespace: "ns",
				Form: resolution.StructForm{
					Fields: []resolution.Field{
						{Name: "t", Type: resolution.TypeRef{Name: target}},
					},
				},
			})).To(Succeed())
			Expect(table.Add(resolution.Type{
				Name: "Union", QualifiedName: "ns.Union", Namespace: "ns",
				Form: resolution.UnionForm{
					Discriminator: "variant",
					Variants: []resolution.UnionVariant{
						{Name: "payload", Type: resolution.TypeRef{Name: "ns.Payload"}},
					},
				},
			})).To(Succeed())
			ref := resolution.TypeRef{Name: "ns.Union"}
			Expect(resolution.RefersTo(ref, target, table)).To(BeTrue())
		},
	)

	It("returns true when the match is reachable through a union extends base", func() {
		Expect(table.Add(resolution.Type{
			Name: "UnionBase", QualifiedName: "ns.UnionBase", Namespace: "ns",
			Form: resolution.StructForm{
				Fields: []resolution.Field{
					{Name: "t", Type: resolution.TypeRef{Name: target}},
				},
			},
		})).To(Succeed())
		Expect(table.Add(resolution.Type{
			Name: "Union", QualifiedName: "ns.Union", Namespace: "ns",
			Form: resolution.UnionForm{
				Discriminator: "variant",
				Extends:       []resolution.TypeRef{{Name: "ns.UnionBase"}},
			},
		})).To(Succeed())
		ref := resolution.TypeRef{Name: "ns.Union"}
		Expect(resolution.RefersTo(ref, target, table)).To(BeTrue())
	})

	It("returns false when a union references only unrelated payloads", func() {
		Expect(table.Add(resolution.Type{
			Name: "Other", QualifiedName: "ns.Other", Namespace: "ns",
			Form: resolution.StructForm{
				Fields: []resolution.Field{
					{Name: "x", Type: resolution.TypeRef{Name: "int32"}},
				},
			},
		})).To(Succeed())
		Expect(table.Add(resolution.Type{
			Name: "Union", QualifiedName: "ns.Union", Namespace: "ns",
			Form: resolution.UnionForm{
				Discriminator: "variant",
				Variants: []resolution.UnionVariant{
					{Name: "other", Type: resolution.TypeRef{Name: "ns.Other"}},
				},
			},
		})).To(Succeed())
		ref := resolution.TypeRef{Name: "ns.Union"}
		Expect(resolution.RefersTo(ref, target, table)).To(BeFalse())
	})

	It("returns true when the match is reachable through an alias target", func() {
		Expect(table.Add(resolution.Type{
			Name: "AliasToTarget", QualifiedName: "ns.AliasToTarget", Namespace: "ns",
			Form: resolution.AliasForm{Target: resolution.TypeRef{Name: target}},
		})).To(Succeed())
		ref := resolution.TypeRef{Name: "ns.AliasToTarget"}
		Expect(resolution.RefersTo(ref, target, table)).To(BeTrue())
	})

	It("returns true when the match is reachable through a distinct base", func() {
		Expect(table.Add(resolution.Type{
			Name:          "DistinctFromTarget",
			QualifiedName: "ns.DistinctFromTarget",
			Namespace:     "ns",
			Form: resolution.DistinctForm{
				Base: resolution.TypeRef{Name: target},
			},
		})).To(Succeed())
		ref := resolution.TypeRef{Name: "ns.DistinctFromTarget"}
		Expect(resolution.RefersTo(ref, target, table)).To(BeTrue())
	})

	It("returns false when the ref name is absent from the table", func() {
		ref := resolution.TypeRef{Name: "ns.Ghost"}
		Expect(resolution.RefersTo(ref, target, table)).To(BeFalse())
	})

	It("returns false when the struct references only unrelated types", func() {
		Expect(table.Add(resolution.Type{
			Name: "Unrelated", QualifiedName: "ns.Unrelated", Namespace: "ns",
			Form: resolution.StructForm{
				Fields: []resolution.Field{
					{Name: "x", Type: resolution.TypeRef{Name: "int32"}},
				},
			},
		})).To(Succeed())
		ref := resolution.TypeRef{Name: "ns.Unrelated"}
		Expect(resolution.RefersTo(ref, target, table)).To(BeFalse())
	})

	It("terminates on a cycle that does not involve the target", func() {
		Expect(table.Add(resolution.Type{
			Name: "CycleA", QualifiedName: "ns.CycleA", Namespace: "ns",
			Form: resolution.StructForm{
				Fields: []resolution.Field{
					{Name: "b", Type: resolution.TypeRef{Name: "ns.CycleB"}},
				},
			},
		})).To(Succeed())
		Expect(table.Add(resolution.Type{
			Name: "CycleB", QualifiedName: "ns.CycleB", Namespace: "ns",
			Form: resolution.StructForm{
				Fields: []resolution.Field{
					{Name: "a", Type: resolution.TypeRef{Name: "ns.CycleA"}},
				},
			},
		})).To(Succeed())
		ref := resolution.TypeRef{Name: "ns.CycleA"}
		Expect(resolution.RefersTo(ref, target, table)).To(BeFalse())
	})

	It("detects the target even when reached via a cycle", func() {
		Expect(table.Add(resolution.Type{
			Name: "A", QualifiedName: "ns.A", Namespace: "ns",
			Form: resolution.StructForm{
				Fields: []resolution.Field{
					{Name: "b", Type: resolution.TypeRef{Name: "ns.B"}},
					{Name: "t", Type: resolution.TypeRef{Name: target}},
				},
			},
		})).To(Succeed())
		Expect(table.Add(resolution.Type{
			Name: "B", QualifiedName: "ns.B", Namespace: "ns",
			Form: resolution.StructForm{
				Fields: []resolution.Field{
					{Name: "a", Type: resolution.TypeRef{Name: "ns.A"}},
				},
			},
		})).To(Succeed())
		ref := resolution.TypeRef{Name: "ns.B"}
		Expect(resolution.RefersTo(ref, target, table)).To(BeTrue())
	})
})

var _ = Describe("PrimitiveBase", func() {
	var table *resolution.Table
	BeforeEach(func() {
		table = resolution.NewTable()
		Expect(table.Add(resolution.Type{
			Name: "Key", QualifiedName: "rack.Key", Namespace: "rack",
			Form: resolution.DistinctForm{Base: resolution.TypeRef{Name: "uint32"}},
		})).To(Succeed())
		Expect(table.Add(resolution.Type{
			Name: "Name", QualifiedName: "ns.Name", Namespace: "ns",
			Form: resolution.AliasForm{Target: resolution.TypeRef{Name: "string"}},
		})).To(Succeed())
		Expect(table.Add(resolution.Type{
			Name: "Outer", QualifiedName: "ns.Outer", Namespace: "ns",
			Form: resolution.DistinctForm{Base: resolution.TypeRef{Name: "rack.Key"}},
		})).To(Succeed())
		Expect(table.Add(resolution.Type{
			Name: "Box", QualifiedName: "ns.Box", Namespace: "ns",
			Form: resolution.StructForm{},
		})).To(Succeed())
	})

	It("returns a primitive name directly", func() {
		Expect(
			resolution.PrimitiveBase(resolution.TypeRef{Name: "uint32"}, table),
		).To(Equal("uint32"))
	})
	It("unwraps a distinct type to its primitive base", func() {
		Expect(
			resolution.PrimitiveBase(resolution.TypeRef{Name: "rack.Key"}, table),
		).To(Equal("uint32"))
	})
	It("unwraps an alias to its primitive base", func() {
		Expect(
			resolution.PrimitiveBase(resolution.TypeRef{Name: "ns.Name"}, table),
		).To(Equal("string"))
	})
	It("follows a chain of distinct types", func() {
		Expect(
			resolution.PrimitiveBase(resolution.TypeRef{Name: "ns.Outer"}, table),
		).To(Equal("uint32"))
	})
	It("returns empty for a struct type", func() {
		Expect(
			resolution.PrimitiveBase(resolution.TypeRef{Name: "ns.Box"}, table),
		).To(Equal(""))
	})
	It("returns empty for an unresolved reference", func() {
		Expect(
			resolution.PrimitiveBase(resolution.TypeRef{Name: "ns.Missing"}, table),
		).To(Equal(""))
	})
	It("resolves a type parameter through its default", func() {
		param := resolution.TypeParam{
			Name:       "T",
			Constraint: &resolution.TypeRef{Name: "numeric"},
			Default:    &resolution.TypeRef{Name: "float64"},
		}
		Expect(
			resolution.PrimitiveBase(resolution.TypeRef{TypeParam: &param}, table),
		).To(Equal("float64"))
	})
	It("resolves a type parameter without a default through its constraint", func() {
		param := resolution.TypeParam{
			Name:       "T",
			Constraint: &resolution.TypeRef{Name: "ns.Name"},
		}
		Expect(
			resolution.PrimitiveBase(resolution.TypeRef{TypeParam: &param}, table),
		).To(Equal("string"))
	})
})

var _ = Describe("SameValue", func() {
	It("Should ignore how a duration literal spelled a value", func() {
		a := resolution.ExpressionValue{
			Kind: resolution.ValueKindInt, IntValue: 90e9, UnitLiteral: "1m30s",
		}
		b := resolution.ExpressionValue{Kind: resolution.ValueKindInt, IntValue: 90e9}
		Expect(resolution.SameValue(&a, &b)).To(BeTrue())
	})

	It("Should compare the values", func() {
		a := resolution.ExpressionValue{Kind: resolution.ValueKindInt, IntValue: 1}
		b := resolution.ExpressionValue{Kind: resolution.ValueKindInt, IntValue: 2}
		Expect(resolution.SameValue(&a, &b)).To(BeFalse())
	})

	It("Should equal a nil value only to another nil value", func() {
		a := resolution.ExpressionValue{Kind: resolution.ValueKindInt}
		Expect(resolution.SameValue(nil, nil)).To(BeTrue())
		Expect(resolution.SameValue(&a, nil)).To(BeFalse())
	})
})

var _ = Describe("OwnedFields", func() {
	It("Should keep declared and substituted generic fields only", func() {
		table := resolution.NewTable()
		param := resolution.TypeParam{Name: "T"}
		parent := resolution.Type{
			Name:          "Tagged",
			QualifiedName: "ns.Tagged",
			Namespace:     "ns",
			Form: resolution.StructForm{
				TypeParams: []resolution.TypeParam{param},
				Fields: []resolution.Field{
					{Name: "value", Type: resolution.TypeRef{TypeParam: &param}},
					{Name: "kind", Type: resolution.TypeRef{Name: "string"}},
					{Name: "id", Type: resolution.TypeRef{Name: "string"}},
				},
			},
		}
		childForm := resolution.StructForm{
			Extends: []resolution.TypeRef{{
				Name:     "ns.Tagged",
				TypeArgs: []resolution.TypeRef{{Name: "string"}},
			}},
			Fields: []resolution.Field{
				{Name: "name", Type: resolution.TypeRef{Name: "string"}},
				{Name: "id", Type: resolution.TypeRef{Name: "uuid"}},
			},
		}
		child := resolution.Type{
			Name:          "Device",
			QualifiedName: "ns.Device",
			Namespace:     "ns",
			Form:          childForm,
		}
		Expect(table.Add(parent)).To(Succeed())
		Expect(table.Add(child)).To(Succeed())
		names := lo.Map(
			resolution.OwnedFields(child, childForm, table),
			func(f resolution.Field, _ int) string { return f.Name },
		)
		Expect(names).To(ConsistOf("value", "id", "name"))
	})
})
