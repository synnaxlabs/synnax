// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package resolver_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/oracle/plugin/resolver"
	"github.com/synnaxlabs/oracle/resolution"
	. "github.com/synnaxlabs/oracle/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

// analyze resolves source into a table and returns the named type's struct form.
func analyze(
	source, name string,
) (resolution.StructForm, *resolution.Table) {
	GinkgoHelper()
	table := MustGenerateRequest(source, "test", NewMockFileLoader()).Resolutions
	typ := MustBeOk(table.Get("test." + name))
	form, ok := typ.Form.(resolution.StructForm)
	Expect(ok).To(BeTrue(), "%s is not a struct", name)
	return form, table
}

// analyzeUnion resolves source into a table and returns the Chan union's form and one
// of its variants.
func analyzeUnion(
	source, variant string,
) (resolution.UnionForm, resolution.UnionVariant, *resolution.Table) {
	GinkgoHelper()
	table := MustGenerateRequest(source, "test", NewMockFileLoader()).Resolutions
	typ := MustBeOk(table.Get("test.Chan"))
	form, ok := typ.Form.(resolution.UnionForm)
	Expect(ok).To(BeTrue(), "Chan is not a union")
	v, ok := form.Variant(variant)
	Expect(ok).To(BeTrue(), "Chan has no variant %s", variant)
	return form, v, table
}

// fieldNames lists the names of fields, for asserting on what a variant declares.
func fieldNames(fields []resolution.Field) []string {
	names := make([]string, len(fields))
	for i, f := range fields {
		names[i] = f.Name
	}
	return names
}

var _ = Describe("Inheritance", func() {
	Describe("HasDomainOmissions", func() {
		It("Should report a field that drops an inherited domain", func() {
			form := resolution.StructForm{Fields: []resolution.Field{
				{Name: "key", OmittedDomains: []string{"validate"}},
			}}
			Expect(resolver.HasDomainOmissions(form)).To(BeTrue())
		})

		It("Should report false when no field omits a domain", func() {
			form := resolution.StructForm{Fields: []resolution.Field{{Name: "key"}}}
			Expect(resolver.HasDomainOmissions(form)).To(BeFalse())
		})
	})

	Describe("DefaultOnlyOverrides", func() {
		It("Should report a field restated with the same type", func() {
			form, table := analyze(`
				@go output "pkg/test"

				Base struct {
					port string = ""
				}

				Child struct extends Base {
					port string = "AIN0"
				}
			`, "Child")
			Expect(resolver.DefaultOnlyOverrides(form.Extends, form.Fields, table)).
				To(HaveKey("port"))
		})

		It("Should report a typeless override", func() {
			form, table := analyze(`
				@go output "pkg/test"

				Base struct {
					sample_rate float64 = 10
				}

				Child struct extends Base {
					sample_rate = 50
				}
			`, "Child")
			Expect(resolver.DefaultOnlyOverrides(form.Extends, form.Fields, table)).
				To(HaveKey("sample_rate"))
		})

		It("Should not report a field the parents do not declare", func() {
			form, table := analyze(`
				@go output "pkg/test"

				Base struct {
					port string = ""
				}

				Child struct extends Base {
					range float64 = 10
				}
			`, "Child")
			Expect(resolver.DefaultOnlyOverrides(form.Extends, form.Fields, table)).
				To(BeEmpty())
		})

		It("Should not report an override that changes the type", func() {
			form, table := analyze(`
				@go output "pkg/test"

				Base struct {
					port string = ""
				}

				Child struct extends Base {
					port int32 = 4
				}
			`, "Child")
			Expect(resolver.DefaultOnlyOverrides(form.Extends, form.Fields, table)).
				To(BeEmpty())
		})

		It("Should not report an override that changes the element type", func() {
			form, table := analyze(`
				@go output "pkg/test"

				Wide struct {
					name string = ""
				}

				Narrow struct extends Wide {
					extra int32 = 0
				}

				Base struct {
					items Wide[]
				}

				Child struct extends Base {
					items Narrow[]
				}
			`, "Child")
			Expect(resolver.DefaultOnlyOverrides(form.Extends, form.Fields, table)).
				To(BeEmpty())
		})

		It("Should not report an override that changes optionality", func() {
			form, table := analyze(`
				@go output "pkg/test"

				Base struct {
					port string = ""
				}

				Child struct extends Base {
					port string?
				}
			`, "Child")
			Expect(resolver.DefaultOnlyOverrides(form.Extends, form.Fields, table)).
				To(BeEmpty())
		})

		It("Should report overrides against the leftmost parent", func() {
			form, table := analyze(`
				@go output "pkg/test"

				First struct {
					port string = "first"
				}

				Second struct {
					rate float64 = 1
				}

				Child struct extends First, Second {
					port string = "AIN0"
					rate float64 = 50
				}
			`, "Child")
			Expect(resolver.DefaultOnlyOverrides(form.Extends, form.Fields, table)).
				To(SatisfyAll(HaveKey("port"), HaveKey("rate")))
		})
	})

	Describe("CanUseInheritance", func() {
		It("Should be false without parents", func() {
			form, table := analyze(`
				@go output "pkg/test"

				Solo struct {
					port string = ""
				}
			`, "Solo")
			Expect(resolver.CanUseInheritance(form, "go", table)).To(BeFalse())
		})

		It("Should be true for a plain extension", func() {
			form, table := analyze(`
				@go output "pkg/test"

				Base struct {
					port string = ""
				}

				Child struct extends Base {
					range float64 = 10
				}
			`, "Child")
			Expect(resolver.CanUseInheritance(form, "go", table)).To(BeTrue())
		})

		It("Should stay true when a field restates only a default", func() {
			form, table := analyze(`
				@go output "pkg/test"

				Base struct {
					port string = ""
				}

				Child struct extends Base {
					port string = "AIN0"
				}
			`, "Child")
			Expect(resolver.CanUseInheritance(form, "go", table)).To(BeTrue())
		})

		It("Should be false when a field restates an inherited type", func() {
			form, table := analyze(`
				@go output "pkg/test"

				Base struct {
					port string = ""
				}

				Child struct extends Base {
					port int32 = 4
				}
			`, "Child")
			Expect(resolver.CanUseInheritance(form, "go", table)).To(BeFalse())
		})

		It("Should be true when the parents are disjoint", func() {
			form, table := analyze(`
				@go output "pkg/test"

				First struct {
					port string = "first"
				}

				Second struct {
					rate float64 = 1
				}

				Child struct extends First, Second {
					range float64 = 10
				}
			`, "Child")
			Expect(resolver.CanUseInheritance(form, "go", table)).To(BeTrue())
		})

		It("Should be false when a parent is omitted in the language", func() {
			form, table := analyze(`
				@go output "pkg/test"
				@ts output "ts/test"

				Base struct {
					port string = ""
					@ts omit
				}

				Child struct extends Base {
					range float64 = 10
				}
			`, "Child")
			Expect(resolver.CanUseInheritance(form, "ts", table)).To(BeFalse())
			Expect(resolver.CanUseInheritance(form, "go", table)).To(BeTrue())
		})
	})

	Describe("ParentsExist", func() {
		It("Should be true when every parent has an output", func() {
			form, table := analyze(`
				@ts output "ts/test"

				Base struct {
					port string = ""
				}

				Child struct extends Base {
					range float64 = 10
				}
			`, "Child")
			Expect(resolver.ParentsExist(form.Extends, "ts", table)).To(BeTrue())
		})

		It("Should be true for a hand-written parent", func() {
			form, table := analyze(`
				@ts output "ts/test"

				Base struct {
					port string = ""
					@ts hand
				}

				Child struct extends Base {
					range float64 = 10
				}
			`, "Child")
			Expect(resolver.ParentsExist(form.Extends, "ts", table)).To(BeTrue())
		})

		It("Should be false when a parent omits the language", func() {
			form, table := analyze(`
				@ts output "ts/test"

				Base struct {
					port string = ""
					@ts omit
				}

				Child struct extends Base {
					range float64 = 10
				}
			`, "Child")
			Expect(resolver.ParentsExist(form.Extends, "ts", table)).To(BeFalse())
		})

		It("Should be false when a parent has no output in the language", func() {
			form, table := analyze(`
				Base struct {
					port string = ""
					@go output "pkg/test"
				}

				Child struct extends Base {
					range float64 = 10
					@ts output "ts/test"
				}
			`, "Child")
			Expect(resolver.ParentsExist(form.Extends, "ts", table)).To(BeFalse())
		})
	})

	Describe("VariantBases", func() {
		It("Should inherit every base when the variant drops nothing", func() {
			form, v, table := analyzeUnion(`
				@go output "pkg/test"

				Base struct {
					port string = ""
					name string = ""
				}

				Extra struct {
					scale float64 = 1
				}

				Chan union on type extends Base, Extra {
					builtin {
						units string = "c"
					}
				}
			`, "builtin")
			inherited, declared := resolver.VariantBases(form, v, "go", table)
			Expect(inherited).To(HaveLen(2))
			Expect(declared).To(BeEmpty())
		})

		It("Should declare the fields of a base absent from the language", func() {
			form, v, table := analyzeUnion(`
				@go output "pkg/test"
				@cpp output "cpp/test"

				Base struct {
					port string = ""
					@cpp omit
				}

				Chan union on type {
					builtin extends Base {
						units string = "c"
					}
				}
			`, "builtin")
			inherited, declared := resolver.VariantBases(form, v, "cpp", table)
			Expect(inherited).To(BeEmpty())
			Expect(fieldNames(declared)).To(Equal([]string{"port"}))
			inherited, declared = resolver.VariantBases(form, v, "go", table)
			Expect(inherited).To(HaveLen(1))
			Expect(declared).To(BeEmpty())
		})

		It("Should declare the other fields of a base it drops a field from", func() {
			form, v, table := analyzeUnion(`
				@go output "pkg/test"

				Base struct {
					port string = ""
					name string = ""
				}

				Extra struct {
					scale float64 = 1
				}

				Chan union on type extends Base, Extra {
					builtin {
						-port
						units string = "c"
					}
				}
			`, "builtin")
			inherited, declared := resolver.VariantBases(form, v, "go", table)
			Expect(inherited).To(HaveLen(1))
			Expect(inherited[0].Name).To(Equal("test.Extra"))
			Expect(fieldNames(declared)).To(Equal([]string{"name"}))
		})

		It(
			"Should declare the other fields of an aliased base it drops a field from",
			func() {
				form, v, table := analyzeUnion(`
				@go output "pkg/test"

				Base struct {
					port string = ""
					name string = ""
				}

				AliasBase = Base

				Chan union on type extends AliasBase {
					builtin {
						-port
						units string = "c"
					}
				}
			`, "builtin")
				inherited, declared := resolver.VariantBases(form, v, "go", table)
				Expect(inherited).To(BeEmpty())
				Expect(fieldNames(declared)).To(Equal([]string{"name"}))
			},
		)

		It("Should not declare a field an inherited base already supplies", func() {
			form, v, table := analyzeUnion(`
				@go output "pkg/test"

				Common struct {
					name string = ""
				}

				Base struct extends Common {
					port string = ""
				}

				Extra struct extends Common {
					scale float64 = 1
				}

				Chan union on type extends Base {
					builtin extends Extra {
						-port
						units string = "c"
					}
				}
			`, "builtin")
			inherited, declared := resolver.VariantBases(form, v, "go", table)
			Expect(inherited).To(HaveLen(1))
			Expect(fieldNames(declared)).ToNot(ContainElement("name"))
		})

		It("Should apply a flattened generic base's type arguments", func() {
			form, v, table := analyzeUnion(`
				@go output "pkg/test"

				Record struct<T> {
					value T
					@go omit
				}

				Chan union on type {
					ai extends Record<string> {}
				}
			`, "ai")
			inherited, declared := resolver.VariantBases(form, v, "go", table)
			Expect(inherited).To(BeEmpty())
			Expect(declared).To(HaveLen(1))
			Expect(declared[0].Type.Name).To(Equal("string"))
		})

		It("Should not declare a field the variant declares itself", func() {
			form, v, table := analyzeUnion(`
				@go output "pkg/test"

				Base struct {
					port string = ""
					name string = ""
				}

				Chan union on type extends Base {
					builtin {
						-port
						name string = "builtin"
					}
				}
			`, "builtin")
			inherited, declared := resolver.VariantBases(form, v, "go", table)
			Expect(inherited).To(BeEmpty())
			Expect(fieldNames(declared)).ToNot(ContainElement("name"))
		})
	})

	Describe("SharedBase", func() {
		It("Should return the base every variant inherits", func() {
			form, _, table := analyzeUnion(`
				@go output "pkg/test"

				Base struct {
					port string = ""
				}

				Payload struct {
					scale float64 = 1
				}

				Chan union on type extends Base {
					named Payload
					builtin {
						units string = "c"
					}
				}
			`, "builtin")
			base := MustBeOk(resolver.SharedBase(form, "go", table))
			Expect(base.Name).To(Equal("test.Base"))
		})

		It("Should return the base for a variant that adds a base of its own", func() {
			form, _, table := analyzeUnion(`
				@go output "pkg/test"

				Base struct {
					port string = ""
				}

				Extra struct {
					scale float64 = 1
				}

				Chan union on type extends Base {
					builtin extends Extra {}
				}
			`, "builtin")
			base := MustBeOk(resolver.SharedBase(form, "go", table))
			Expect(base.Name).To(Equal("test.Base"))
		})

		It("Should not return a base when a variant drops one of its fields", func() {
			form, _, table := analyzeUnion(`
				@go output "pkg/test"

				Base struct {
					port string = ""
					name string = ""
				}

				Chan union on type extends Base {
					analog {}
					builtin {
						-port
					}
				}
			`, "builtin")
			Expect(resolver.SharedBase(form, "go", table)).To(BeZero())
		})

		It("Should not return a base when the union extends two", func() {
			form, _, table := analyzeUnion(`
				@go output "pkg/test"

				Base struct {
					port string = ""
				}

				Extra struct {
					scale float64 = 1
				}

				Chan union on type extends Base, Extra {
					builtin {}
				}
			`, "builtin")
			Expect(resolver.SharedBase(form, "go", table)).To(BeZero())
		})

		It("Should not return a base absent from the language", func() {
			form, _, table := analyzeUnion(`
				@go output "pkg/test"
				@cpp output "cpp/test"

				Base struct {
					port string = ""
					@cpp omit
				}

				Chan union on type extends Base {
					builtin {}
				}
			`, "builtin")
			Expect(resolver.SharedBase(form, "cpp", table)).To(BeZero())
			base := MustBeOk(resolver.SharedBase(form, "go", table))
			Expect(base.Name).To(Equal("test.Base"))
		})
	})

	Describe("VariantFields", func() {
		const source = `
			@go output "pkg/test"

			Base struct {
				port string = ""
			}

			Gain struct {
				gain float64 = 1
			}

			Chan union on type extends Base {
				builtin {
					units string = "c"
				}
				scaled Gain
			}
		`
		// owned names each field with the type that declares it.
		owned := func(fields []resolver.OwnedField) []string {
			names := make([]string, len(fields))
			for i, f := range fields {
				names[i] = f.Owner.Name + "." + f.Field.Name
			}
			return names
		}

		It("Should list the base fields before an inline payload", func() {
			form, v, table := analyzeUnion(source, "builtin")
			fields := resolver.VariantFields(form, v, "go", table)
			Expect(
				owned(fields),
			).To(Equal([]string{"Base.port", "ChanBuiltinPayload.units"}))
		})

		It("Should list the base fields before a named payload", func() {
			form, v, table := analyzeUnion(source, "scaled")
			fields := resolver.VariantFields(form, v, "go", table)
			Expect(owned(fields)).To(Equal([]string{"Base.port", "Gain.gain"}))
		})

		It(
			"Should list only the base fields for a payload that does not resolve",
			func() {
				form, v, table := analyzeUnion(source, "scaled")
				v.Type = resolution.TypeRef{Name: "test.Missing"}
				fields := resolver.VariantFields(form, v, "go", table)
				Expect(owned(fields)).To(Equal([]string{"Base.port"}))
			},
		)

		Describe("Generic types", func() {
			const generic = `
				@go output "pkg/test"

				Base struct<T> {
					start T
				}

				Gain struct<G> {
					gain G
				}

				Chan union on type extends Base<int64> {
					builtin {
						units string = "c"
					}
					scaled Gain<float32>
				}
			`
			// types names each field with its type.
			types := func(fields []resolver.OwnedField) []string {
				names := make([]string, len(fields))
				for i, f := range fields {
					names[i] = f.Field.Name + " " + f.Field.Type.Name
				}
				return names
			}

			It("Should apply the type arguments of a generic base", func() {
				form, v, table := analyzeUnion(generic, "builtin")
				fields := resolver.VariantFields(form, v, "go", table)
				Expect(types(fields)).To(Equal([]string{"start int64", "units string"}))
			})

			It("Should apply the type arguments of a generic named payload", func() {
				form, v, table := analyzeUnion(generic, "scaled")
				fields := resolver.VariantFields(form, v, "go", table)
				Expect(
					types(fields),
				).To(Equal([]string{"start int64", "gain float32"}))
			})
		})
	})
})
