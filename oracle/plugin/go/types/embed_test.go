// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package types_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/oracle/plugin/go/types"
	"github.com/synnaxlabs/oracle/plugin/resolver"
	"github.com/synnaxlabs/oracle/resolution"
	. "github.com/synnaxlabs/oracle/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("CanEmbed", func() {
	// childForm resolves source and returns the form of its Child struct.
	childForm := func(
		source string,
	) (resolution.StructForm, *resolution.Table) {
		GinkgoHelper()
		table := MustGenerateRequest(source, "test", NewMockFileLoader()).
			Resolutions
		form, ok := MustBeOK(table.Get("test.Child")).Form.(resolution.StructForm)
		Expect(ok).To(BeTrue(), "Child is not a struct")
		return form, table
	}

	DescribeTable("Should report whether the parents can be embedded",
		func(source string, expected bool) {
			form, table := childForm(source)
			Expect(types.CanEmbed(form, table)).To(Equal(expected))
		},
		Entry("no parents", `
			@go output "core/test"

			Child struct {
				c string
			}
		`, false),
		Entry("disjoint parents", `
			@go output "core/test"

			A struct {
				a string
			}

			B struct {
				b string
			}

			Child struct extends A, B {
				c string
			}
		`, true),
		Entry("an omitted field", `
			@go output "core/test"

			A struct {
				a string
				drop string
			}

			Child struct extends A {
				-drop
			}
		`, false),
		Entry("a field that drops an inherited domain", `
			@go output "core/test"

			A struct {
				a string @validate required
			}

			Child struct extends A {
				a -@validate
			}
		`, false),
		Entry("a field that restates an inherited type", `
			@go output "core/test"

			A struct {
				a string
			}

			Child struct extends A {
				a string?
			}
		`, false),
		Entry("a parent whose embed name a sibling parent's field shadows", `
			@go output "core/test"

			Base struct {
				x string
			}

			A struct extends Base {
				aa string
			}

			B struct {
				base string
			}

			Child struct extends A, B {
				c string
			}
		`, false),
		Entry("an aliased parent whose embed name a sibling parent's field shadows", `
			@go output "core/test"

			Base struct {
				x string
			}

			A struct extends Base {
				aa string
			}

			AliasA = A

			B struct {
				base string
			}

			Child struct extends AliasA, B {
				c string
			}
		`, false),
		Entry("a flattened parent promoting a name another parent embeds", `
			@go output "core/test"

			Base struct {
				middle string
				drop   string
			}

			A struct extends Base {
				-drop
			}

			Middle struct {
				m string
			}

			B struct extends Middle {
				b string
			}

			Child struct extends A, B {
				c string
			}
		`, false),
	)
})

var _ = Describe("FieldSelector", func() {
	const schema = `
		@go output "core/test"

		Meta struct { m string }
		Other struct { meta string }
		First struct extends Meta { f string }
		Second struct extends Other { s string }
		Plain struct extends Other { c string }
		Sibling struct extends Meta, Other { c string }
		Self struct { self string }
		Owner struct extends Self { c string }
		Deep struct extends First, Second { c string }
		Flat struct extends Meta, Other {
			-m
		}
		Names = string[]
	`

	DescribeTable("Should reach a field of a struct",
		func(name, field, selector string, path ...string) {
			table := MustGenerateRequest(
				schema,
				"test",
				NewMockFileLoader(),
			).Resolutions
			typ := MustBeOK(table.Get("test." + name))
			f := MustBeOK(lo.Find(
				resolution.UnifiedFields(typ, table),
				func(f resolution.Field) bool { return f.Name == field },
			))
			Expect(types.FieldSelector(typ, f, table)).To(Equal(selector))
			Expect(types.EmbedPath(typ, field, table)).To(HaveExactElements(path))
		},
		Entry("that it declares", "Sibling", "c", "C"),
		Entry("that no parent hides", "Plain", "meta", "Meta", "Other"),
		Entry("that a sibling parent hides", "Sibling", "meta", "Other.Meta", "Other"),
		Entry("that its own parent hides", "Owner", "self", "Self.Self", "Self"),
		Entry(
			"that the parent of a sibling hides",
			"Deep", "meta", "Second.Other.Meta", "Second", "Other",
		),
		Entry("of a flattened parent", "Flat", "meta", "Meta"),
	)

	It("Should give no path for a type that is not a struct", func() {
		table := MustGenerateRequest(schema, "test", NewMockFileLoader()).Resolutions
		names := MustBeOK(table.Get("test.Names"))
		Expect(types.EmbedPath(names, "meta", table)).To(BeEmpty())
	})
})

var _ = Describe("VariantPath", func() {
	DescribeTable("Should name the types that a variant reaches a field through",
		func(variant int, field string, path ...string) {
			table := MustGenerateRequest(`
				@go output "core/test"

				Root struct { root string }
				Base struct extends Root { base string }
				Payload struct extends Root2 { size int32 }
				Root2 struct { depth int32 }
				Shape union on type extends Base {
					named Payload
					inline { radius int32 }
				}
			`, "test", NewMockFileLoader()).Resolutions
			form := resolution.MustForm[resolution.UnionForm](
				MustBeOK(table.Get("test.Shape")),
			)
			Expect(types.VariantPath(form, form.Variants[variant], field, table)).
				To(HaveExactElements(path))
		},
		Entry("a base field of a named payload", 0, "base", "Base"),
		Entry("a field of the parent of a base", 0, "root", "Base", "Root"),
		Entry("a field of a named payload", 0, "size", "Payload"),
		Entry("a field of the parent of a payload", 0, "depth", "Payload", "Root2"),
		Entry("a base field of an inline payload", 1, "base", "Base"),
		Entry("a field that an inline payload declares", 1, "radius"),
	)

	It("Should reach a base field of a variant whose payload does not resolve", func() {
		table := MustGenerateRequest(`
			@go output "core/test"

			Base struct { base string }
		`, "test", NewMockFileLoader()).Resolutions
		form := resolution.UnionForm{
			Extends: []resolution.TypeRef{{Name: "test.Base"}, {Name: "test.Missing"}},
		}
		variant := resolution.UnionVariant{
			Type: resolution.TypeRef{Name: "test.Missing"},
		}
		Expect(types.VariantPath(form, variant, "base", table)).
			To(Equal([]string{"Base"}))
		Expect(types.VariantPath(form, variant, "other", table)).To(BeEmpty())
	})
})

var _ = Describe("VariantSelector", func() {
	DescribeTable("Should reach a field of a variant",
		func(variant int, field, selector string) {
			table := MustGenerateRequest(`
				@go output "core/test"

				Name struct { name string }
				Base struct extends Name { base string key string }
				Channel struct { channel string size int32 }
				Shape union on type extends Base {
					named Channel
					inline { radius int32 }
					dropped {
						-key
						radius int32
					}
				}
			`, "test", NewMockFileLoader()).Resolutions
			form := resolution.MustForm[resolution.UnionForm](
				MustBeOK(table.Get("test.Shape")),
			)
			v := form.Variants[variant]
			f := MustBeOK(lo.Find(
				resolver.VariantFields(form, v, "go", table),
				func(f resolver.OwnedField) bool { return f.Field.Name == field },
			)).Field
			Expect(types.VariantSelector(form, v, f, table)).To(Equal(selector))
		},
		Entry("that nothing hides", 0, "size", "Size"),
		Entry("that the payload hides", 0, "channel", "Channel.Channel"),
		Entry("that the base hides", 0, "base", "Base.Base"),
		Entry("that the parent of the base hides", 0, "name", "Base.Name.Name"),
		Entry("that the base of an inline variant hides", 1, "name", "Base.Name.Name"),
		Entry("that an inline variant declares", 1, "radius", "Radius"),
		Entry("of a flattened base", 2, "name", "Name"),
	)
})
