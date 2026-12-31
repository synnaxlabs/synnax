// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package analyzer_test

import (
	"fmt"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/oracle/analyzer"
	"github.com/synnaxlabs/oracle/domain/omit"
	"github.com/synnaxlabs/oracle/resolution"
	. "github.com/synnaxlabs/oracle/testutil"
	. "github.com/synnaxlabs/x/diagnostics/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

func fieldTypes(form resolution.StructForm) map[string]resolution.TypeRef {
	return lo.SliceToMap(
		form.Fields,
		func(f resolution.Field) (string, resolution.TypeRef) {
			return f.Name, f.Type
		},
	)
}

func fieldNames(form resolution.StructForm) []string {
	return lo.Map(form.Fields, func(f resolution.Field, _ int) string { return f.Name })
}

var _ = Describe("Filter definitions", func() {
	var loader *MockFileLoader

	BeforeEach(func() {
		loader = NewMockFileLoader()
		AddFilterSchema(loader)
	})

	Describe("Expansion", func() {
		const source = `
			import "schemas/x/filter"

			Key = uuid
			Kind enum {
				a = "a"
				b = "b"
			}
			Span struct {
				start int64
			}
			OwnerKey uint32 {
				@key
			}
			Thing struct {
				key    Key      { @key }
				name   string
				active bool
				count  int32
				owner  OwnerKey
				kind   Kind
				tags   string[]
				span   Span
			}
			Where filter Thing {
				key
				name
				overlaps Span {
					@doc value "matches things whose span overlaps the given span."
				}
				active
				count
				owner
				kind
				tags
			}
		`

		It("Should expand the tree fields and lines in declared order", func() {
			table, diag := Analyze(source, "test", loader)
			Expect(diag).To(HaveNoDiagnostics())
			form, ok := table.MustGet("test.Where").Form.(resolution.StructForm)
			Expect(ok).To(BeTrue())
			Expect(fieldNames(form)).To(Equal([]string{
				"and", "or", "not", "key", "name", "overlaps", "active", "count",
				"owner", "kind", "tags",
			}))
			Expect(lo.EveryBy(form.Fields, func(f resolution.Field) bool {
				return f.Optional
			})).To(BeTrue())
		})

		It("Should pick each bare line's operator from its field type", func() {
			table, diag := Analyze(source, "test", loader)
			Expect(diag).To(HaveNoDiagnostics())
			form, ok := table.MustGet("test.Where").Form.(resolution.StructForm)
			Expect(ok).To(BeTrue())
			types := fieldTypes(form)
			Expect(types["and"]).To(Equal(resolution.TypeRef{
				Name:     "Array",
				TypeArgs: []resolution.TypeRef{{Name: "test.Where"}},
			}))
			Expect(types["not"]).To(Equal(resolution.TypeRef{Name: "test.Where"}))
			Expect(types["key"]).To(Equal(resolution.TypeRef{
				Name:     "filter.Set",
				TypeArgs: []resolution.TypeRef{{Name: "test.Key"}},
			}))
			Expect(types["name"]).To(Equal(resolution.TypeRef{Name: "filter.String"}))
			Expect(types["overlaps"]).To(Equal(resolution.TypeRef{Name: "test.Span"}))
			Expect(types["active"]).To(Equal(resolution.TypeRef{Name: "filter.Bool"}))
			Expect(types["count"]).To(Equal(resolution.TypeRef{
				Name:     "filter.Ordered",
				TypeArgs: []resolution.TypeRef{{Name: "int32"}},
			}))
			Expect(types["owner"]).To(Equal(resolution.TypeRef{
				Name:     "filter.Set",
				TypeArgs: []resolution.TypeRef{{Name: "test.OwnerKey"}},
			}))
			Expect(types["kind"]).To(Equal(resolution.TypeRef{
				Name:     "filter.Set",
				TypeArgs: []resolution.TypeRef{{Name: "test.Kind"}},
			}))
			Expect(types["tags"]).To(Equal(resolution.TypeRef{
				Name:     "filter.Contains",
				TypeArgs: []resolution.TypeRef{{Name: "string"}},
			}))
		})

		It("Should pick a bare line's operator from an optional field's type", func() {
			table, diag := Analyze(`
				import "schemas/x/filter"
				Thing struct {
					key    uuid    { @key }
					serial string?
					count  int32?
				}
				Where filter Thing {
					serial
					count
				}
			`, "test", loader)
			Expect(diag).To(HaveNoDiagnostics())
			form, ok := table.MustGet("test.Where").Form.(resolution.StructForm)
			Expect(ok).To(BeTrue())
			types := fieldTypes(form)
			Expect(types["serial"]).To(Equal(resolution.TypeRef{Name: "filter.String"}))
			Expect(types["count"]).To(Equal(resolution.TypeRef{
				Name:     "filter.Ordered",
				TypeArgs: []resolution.TypeRef{{Name: "int32"}},
			}))
		})

		It("Should record the target and lines", func() {
			table, diag := Analyze(source, "test", loader)
			Expect(diag).To(HaveNoDiagnostics())
			where := table.MustGet("test.Where")
			Expect(where.Filter).ToNot(BeNil())
			Expect(
				where.Filter.Target,
			).To(Equal(resolution.TypeRef{Name: "test.Thing"}))
			line := func(name string) resolution.Field {
				GinkgoHelper()
				return MustBeOK(lo.Find(
					where.Filter.Lines,
					func(l resolution.Field) bool { return l.Name == name },
				))
			}
			overlaps := line("overlaps")
			Expect(overlaps.HasType()).To(BeTrue())
			Expect(overlaps.Type).To(Equal(resolution.TypeRef{Name: "test.Span"}))
			Expect(line("name").HasType()).To(BeFalse())
			Expect(where.Filter.Request).To(Equal("test.RetrieveRequest"))
			Expect(where.Filter.Response).To(Equal("test.RetrieveResponse"))
		})

		It("Should keep a line's doc and give a bare line one", func() {
			table, diag := Analyze(source, "test", loader)
			Expect(diag).To(HaveNoDiagnostics())
			form, ok := table.MustGet("test.Where").Form.(resolution.StructForm)
			Expect(ok).To(BeTrue())
			doc := func(name string) string {
				GinkgoHelper()
				f := MustBeOK(form.Field(name))
				return f.Domains["doc"].Expressions[0].Values[0].StringValue
			}
			Expect(doc("overlaps")).To(Equal(
				"matches things whose span overlaps the given span.",
			))
			Expect(doc("name")).To(Equal("selects by name."))
			Expect(doc("and")).To(Equal("matches when every child matches."))
		})

		It("Should mark the expanded struct recursive", func() {
			table, diag := Analyze(source, "test", loader)
			Expect(diag).To(HaveNoDiagnostics())
			form, ok := table.MustGet("test.Where").Form.(resolution.StructForm)
			Expect(ok).To(BeTrue())
			Expect(form.IsRecursive).To(BeTrue())
		})

		It("Should expand over the base fields of a union", func() {
			table, diag := Analyze(`
				import "schemas/x/filter"

				Base struct {
					key  uuid { @key }
					name string
				}
				Thing union on variant extends Base {
					a {}
					b {}
				}
				Where filter Thing {
					key
					name
				}
			`, "test", loader)
			Expect(diag).To(HaveNoDiagnostics())
			form, ok := table.MustGet("test.Where").Form.(resolution.StructForm)
			Expect(ok).To(BeTrue())
			types := fieldTypes(form)
			Expect(types["name"]).To(Equal(resolution.TypeRef{Name: "filter.String"}))
		})

		It("Should type the tag line of a union by its borrowed enum", func() {
			table, diag := Analyze(`
				import "schemas/x/filter"

				Kind enum {
					a = "a"
					b = "b"
				}
				Base struct {
					key uuid { @key }
				}
				Thing union on kind Kind extends Base {
					a {}
					b {}
				}
				Where filter Thing {
					kind
				}
			`, "test", loader)
			Expect(diag).To(HaveNoDiagnostics())
			form, ok := table.MustGet("test.Where").Form.(resolution.StructForm)
			Expect(ok).To(BeTrue())
			types := fieldTypes(form)
			Expect(types["kind"]).To(Equal(resolution.TypeRef{
				Name:     "filter.Set",
				TypeArgs: []resolution.TypeRef{{Name: "test.Kind"}},
			}))
		})

		It("Should reject the tag line of a union with an unnamed enum", func() {
			_, diag := Analyze(`
				import "schemas/x/filter"

				Base struct {
					key uuid { @key }
				}
				Thing union on kind extends Base {
					a {}
				}
				Where filter Thing {
					kind
				}
			`, "test", loader)
			Expect(diag.String()).To(ContainSubstring(
				"filter Where: Thing takes its kind from an unnamed enum; declare an " +
					"enum and borrow it with `union on kind <Enum>`",
			))
		})

		It("Should accept a bare line over an array of enums", func() {
			table, diag := Analyze(`
				import "schemas/x/filter"

				Kind enum {
					a = "a"
				}
				Thing struct {
					key   uuid { @key }
					kinds Kind[]
				}
				Where filter Thing {
					kinds
				}
			`, "test", loader)
			Expect(diag).To(HaveNoDiagnostics())
			form, ok := table.MustGet("test.Where").Form.(resolution.StructForm)
			Expect(ok).To(BeTrue())
			types := fieldTypes(form)
			Expect(types["kinds"]).To(Equal(resolution.TypeRef{
				Name:     "filter.Contains",
				TypeArgs: []resolution.TypeRef{{Name: "test.Kind"}},
			}))
		})

		It("Should type a bare line by its type parameter's default", func() {
			table, diag := Analyze(`
				import "schemas/x/filter"

				Kind enum {
					a = "a"
				}
				Thing struct<D?, K extends Kind = Kind> {
					key     uuid { @key }
					kind    K
					details D
				}
				Where filter Thing {
					kind
				}
			`, "test", loader)
			Expect(diag).To(HaveNoDiagnostics())
			form, ok := table.MustGet("test.Where").Form.(resolution.StructForm)
			Expect(ok).To(BeTrue())
			types := fieldTypes(form)
			Expect(types["kind"]).To(Equal(resolution.TypeRef{
				Name:     "filter.Set",
				TypeArgs: []resolution.TypeRef{{Name: "test.Kind"}},
			}))
		})

		It("Should type a key line by a computed retrieve key", func() {
			table, diag := Analyze(`
				import "schemas/x/filter"

				Key uint32
				Thing struct {
					name string

					@retrieve key "Key"
				}
				Where filter Thing {
					key
				}
			`, "test", loader)
			Expect(diag).To(HaveNoDiagnostics())
			form, ok := table.MustGet("test.Where").Form.(resolution.StructForm)
			Expect(ok).To(BeTrue())
			types := fieldTypes(form)
			Expect(types["key"]).To(Equal(resolution.TypeRef{
				Name:     "filter.Set",
				TypeArgs: []resolution.TypeRef{{Name: "test.Key"}},
			}))
		})

		It("Should count the filter import as used by a filter", func() {
			_, diag := Analyze(`
				import "schemas/x/filter"

				Thing struct {
					key  uuid { @key }
				}
				Where filter Thing {
					key
				}
			`, "test", loader)
			Expect(diag).To(HaveNoDiagnostics())
		})

		It("Should not need the filter import for typed lines only", func() {
			_, diag := Analyze(`
				Thing struct {
					key uuid { @key }
				}
				Where filter Thing {
					labels uuid[]
				}
			`, "test", loader)
			Expect(diag).To(HaveNoDiagnostics())
		})
	})

	Describe("Errors", func() {
		DescribeTable("Should reject an invalid definition",
			func(body, message string) {
				_, diag := Analyze(`
					import "schemas/x/filter"

					Span struct {
						start int64
					}
					Attributes = map<string, string>
					Thing struct<D> {
						key     uuid { @key }
						name    string
						color   string?
						span    Span
						details D
						spans   Span[]
						values  Attributes[]
						fixed   int32[4]
					}
					Other enum {
						a = "a"
					}
				`+body, "test", loader)
				Expect(diag.Ok()).To(BeFalse())
				Expect(diag.String()).To(ContainSubstring(message))
			},
			Entry("a keyword other than filter",
				"Where filters Thing {\n key\n}",
				`Where: expected 'filter' before the target, got "filters"`),
			Entry("a line naming no field",
				"Where filter Thing {\n missing\n}",
				"filter Where: Thing has no field missing; give the line a type"),
			Entry("an optional line",
				"Where filter Thing {\n name?\n}",
				"filter Where: line name is always optional; remove the ?"),
			Entry("a line with a default",
				"Where filter Thing {\n flag bool = true\n}",
				"filter Where: line flag cannot have a default"),
			Entry("a line that removes a domain",
				"Where filter Thing {\n name -@doc\n}",
				"filter Where: line name cannot remove domains"),
			Entry("a filter not named Where",
				"Selection filter Thing {\n key\n}",
				"filter Selection: a filter must be named Where"),
			Entry("a reserved line",
				"Where filter Thing {\n and\n}",
				`filter Where: "and" is reserved for the tree`),
			Entry("a duplicate line",
				"Where filter Thing {\n name\n name\n}",
				`filter Where: duplicate line "name"`),
			Entry("a bare line over a field without operators",
				"Where filter Thing {\n span\n}",
				"filter Where: Thing.span has no operators for its type"),
			Entry("a bare line over an array of structs",
				"Where filter Thing {\n spans\n}",
				"filter Where: Thing.spans has elements that cannot be compared"),
			Entry("a bare line over an array of maps",
				"Where filter Thing {\n values\n}",
				"filter Where: Thing.values has elements that cannot be compared"),
			Entry(
				"a bare line over a fixed-size array",
				"Where filter Thing {\n fixed\n}",
				"filter Where: Thing.fixed is a fixed-size array, which bare lines do not",
			),
			Entry("a bare line over a field typed by a parameter without a default",
				"Where filter Thing {\n details\n}",
				"filter Where: Thing.details has the type parameter D, which has no "+
					"default"),
			Entry("a target that is not a struct or a union",
				"Where filter Other {\n key\n}",
				"filter Where: the target Other must be a struct or a union"),
			Entry("an unknown target",
				"Where filter Missing {\n key\n}",
				"filter Where: unknown target Missing"),
			Entry("a generic target reference",
				"Where filter Thing<string> {\n key\n}",
				"filter Where: the target must be a plain type reference"),
			Entry("two filters in one schema",
				"Where filter Thing {\n key\n}\nWhere filter Thing {\n key\n}",
				"duplicate type definition: test.Where"),
		)

		DescribeTable("Should reject a type-level @key outside a distinct type",
			func(declaration string) {
				_, diag := Analyze(declaration, "test", loader)
				Expect(diag.String()).To(ContainSubstring(
					"test.Key has @key, which marks only a distinct type such as " +
						"Key uint32",
				))
			},
			Entry("an alias", "Key = uuid {\n @key\n}"),
			Entry("a struct", "Key struct {\n value uuid\n @key\n}"),
			Entry("an enum", "Key enum {\n a = \"a\"\n @key\n}"),
		)

		It("Should reject bare lines without the filter import", func() {
			_, diag := Analyze(`
				Thing struct {
					key uuid { @key }
				}
				Where filter Thing {
					key
				}
			`, "test", loader)
			Expect(diag.Ok()).To(BeFalse())
			Expect(diag.String()).To(ContainSubstring(
				"filter Where: bare lines need an import of the filter schema",
			))
		})

		It("Should reject a target in another schema", func() {
			loader.Add("schemas/dep", "Thing struct {\n key uuid { @key }\n}\n")
			_, diag := Analyze(`
				import "schemas/dep"
				import "schemas/x/filter"

				Where filter dep.Thing {
					key
				}
			`, "test", loader)
			Expect(diag.Ok()).To(BeFalse())
			Expect(diag.String()).To(ContainSubstring(
				"filter Where: the target dep.Thing must be declared in the same schema",
			))
		})
	})

	Describe("Retrieve request", func() {
		It("Should add a bool retrieve option for each @request expression", func() {
			table, diag := Analyze(`
				import "schemas/x/filter"

				@go output "out"

				Thing struct {
					key  uuid   { @key }
					name string { @filter }
				}
				Where filter Thing {
					key
					name
					@request strict "refuses each name that several things hold."
				}
			`, "test", loader)
			Expect(diag).To(HaveNoDiagnostics())
			form, ok := table.MustGet("test.RetrieveRequest").Form.(resolution.StructForm)
			Expect(ok).To(BeTrue())
			option := MustBeOK(lo.Find(form.Fields, func(f resolution.Field) bool {
				return f.Name == "strict"
			}))
			Expect(option.Type.Name).To(Equal("bool"))
			Expect(option.Default).ToNot(BeNil())
			Expect(option.Default.Kind).To(Equal(resolution.ValueKindBool))
			Expect(option.Default.BoolValue).To(BeFalse())
		})

		It("Should add an optional option of the type that @request names", func() {
			table, diag := Analyze(`
				import "schemas/x/filter"

				@go output "out"

				OwnerKey uuid { @key }
				Thing struct {
					key uuid { @key }
				}
				Where filter Thing {
					key
					@request owner OwnerKey "is the owner to read the things of."
				}
			`, "test", loader)
			Expect(diag).To(HaveNoDiagnostics())
			form, ok := table.MustGet("test.RetrieveRequest").Form.(resolution.StructForm)
			Expect(ok).To(BeTrue())
			option := MustBeOK(lo.Find(form.Fields, func(f resolution.Field) bool {
				return f.Name == "owner"
			}))
			Expect(option.Type.Name).To(Equal("test.OwnerKey"))
			Expect(option.Optional).To(BeTrue())
			Expect(option.Default).To(BeNil())
			Expect(option.Domains["doc"].Expressions[0].Values[0].StringValue).
				To(Equal("is the owner to read the things of."))
		})

		DescribeTable("Should refuse a malformed @request expression",
			func(request, message string) {
				_, diag := Analyze(`
				import "schemas/x/filter"

				@go output "out"

				Thing struct {
					key uuid { @key }
				}
				Where filter Thing {
					key
					`+request+`
				}
			`, "test", loader)
				Expect(diag.String()).To(ContainSubstring("filter Where: " + message))
			},
			Entry(
				"with no doc string",
				"@request strict",
				"@request strict takes an optional type and one doc string",
			),
			Entry(
				"with a type and no doc string",
				"@request owner uuid",
				"@request owner takes an optional type and one doc string",
			),
			Entry(
				"with two doc strings",
				`@request owner "a." "b."`,
				"@request owner takes an optional type and one doc string",
			),
			Entry(
				"with a type that does not exist",
				`@request owner Missing "a."`,
				"@request owner names the unknown type Missing",
			),
		)

		It("Should omit an include flag where its field is omitted", func() {
			table, diag := Analyze(`
				import "schemas/x/filter"

				@go output "out"
				@cpp output "out"

				Label struct {
					key uuid { @key }
				}
				Thing struct {
					key    uuid     { @key }
					labels Label[]? {
						@include
						@cpp omit
						@go marshal omit
					}
				}
				Where filter Thing {
					key
				}
			`, "test", loader)
			Expect(diag).To(HaveNoDiagnostics())
			form, ok := table.MustGet("test.RetrieveRequest").Form.(resolution.StructForm)
			Expect(ok).To(BeTrue())
			flag := MustBeOK(lo.Find(form.Fields, func(f resolution.Field) bool {
				return f.Name == "include_labels"
			}))
			Expect(omit.IsField(flag, "cpp")).To(BeTrue())
			Expect(omit.IsField(flag, "go")).To(BeFalse())
		})

		It("Should derive the request and response", func() {
			table, diag := Analyze(`
				import "schemas/x/filter"

				@go output "out"

				Label struct {
					key uuid { @key }
				}
				Thing struct {
					key    uuid     { @key }
					name   string   { @search }
					labels Label[]? { @include }
				}
				Where filter Thing {
					key
				}
			`, "test", loader)
			Expect(diag).To(HaveNoDiagnostics())
			req := table.MustGet("test.RetrieveRequest")
			form, ok := req.Form.(resolution.StructForm)
			Expect(ok).To(BeTrue())
			Expect(fieldNames(form)).To(Equal([]string{
				"where", "search_term", "after", "limit", "include_labels",
			}))
			types := fieldTypes(form)
			Expect(types["where"]).To(Equal(resolution.TypeRef{Name: "test.Where"}))
			Expect(types["limit"]).To(Equal(resolution.TypeRef{Name: "uint32"}))
			Expect(types["after"]).To(Equal(resolution.TypeRef{Name: "test.Cursor"}))
			Expect(types["include_labels"]).To(Equal(resolution.TypeRef{Name: "bool"}))
			optional := lo.FilterMap(
				form.Fields,
				func(f resolution.Field, _ int) (string, bool) { return f.Name, f.Optional },
			)
			Expect(optional).To(Equal([]string{"where", "after", "limit"}))
			defaults := lo.SliceToMap(
				lo.Filter(form.Fields, func(f resolution.Field, _ int) bool {
					return f.Default != nil
				}),
				func(f resolution.Field) (string, resolution.ExpressionValue) {
					return f.Name, *f.Default
				},
			)
			Expect(defaults).To(Equal(map[string]resolution.ExpressionValue{
				"search_term":    {Kind: resolution.ValueKindString},
				"include_labels": {Kind: resolution.ValueKindBool},
			}))
			Expect(req.Domains).To(HaveKey("go"))
			res, ok := table.MustGet("test.RetrieveResponse").
				Form.(resolution.StructForm)
			Expect(ok).To(BeTrue())
			Expect(fieldTypes(res)).To(Equal(map[string]resolution.TypeRef{
				"things": {
					Name:     "Array",
					TypeArgs: []resolution.TypeRef{{Name: "test.Thing"}},
				},
				"seq": {Name: "uint64"},
			}))
			Expect(res.Fields[0].Optional).To(BeFalse())
			Expect(res.Fields[1].Name).To(Equal("seq"))
			Expect(*res.Fields[1].Default).To(Equal(
				resolution.ExpressionValue{Kind: resolution.ValueKindInt},
			))
			ts := res.Fields[1].Domains["ts"].Expressions
			Expect(ts[0].Name).To(Equal("type"))
			Expect(ts[0].Values[0].StringValue).To(Equal("number"))
		})

		It(
			"Should derive an include flag from a union variant field",
			func() {
				table, diag := Analyze(`
				import "schemas/x/filter"

				Base struct {
					key uuid { @key }
				}
				Kind enum {
					a = "a"
					b = "b"
				}
				Thing union on kind Kind extends Base {
					a {
						program string? { @include }
					}
					b {}
				}
				Where filter Thing {
					key
				}
			`, "test", loader)
				Expect(diag).To(HaveNoDiagnostics())
				req, ok := table.MustGet("test.RetrieveRequest").
					Form.(resolution.StructForm)
				Expect(ok).To(BeTrue())
				Expect(fieldNames(req)).To(Equal([]string{
					"where", "after", "limit", "include_program",
				}))
			},
		)

		It(
			"Should derive one include flag for a field in many variants",
			func() {
				table, diag := Analyze(`
				import "schemas/x/filter"

				Base struct {
					key uuid { @key }
				}
				Kind enum {
					a = "a"
					b = "b"
				}
				Thing union on kind Kind extends Base {
					a {
						program string? { @include }
					}
					b {
						program string? { @include }
					}
				}
				Where filter Thing {
					key
				}
			`, "test", loader)
				Expect(diag).To(HaveNoDiagnostics())
				req, ok := table.MustGet("test.RetrieveRequest").
					Form.(resolution.StructForm)
				Expect(ok).To(BeTrue())
				Expect(fieldNames(req)).To(Equal([]string{
					"where", "after", "limit", "include_program",
				}))
			},
		)

		DescribeTable(
			"Should omit the derived types wherever the filter is omitted",
			func(
				name string,
			) {
				table, diag := Analyze(`
				import "schemas/x/filter"

				@go output "out"
				@cpp output "out"

				Thing struct {
					key uuid { @key }
				}
				Where filter Thing {
					key

					@cpp omit
				}
			`, "test", loader)
				Expect(diag).To(HaveNoDiagnostics())
				typ := table.MustGet("test." + name)
				MustBeOK(typ.Domains["cpp"].Expressions.Find("omit"))
				_, omitted := typ.Domains["go"].Expressions.Find("omit")
				Expect(omitted).To(BeFalse())
			},
			Entry("the request", "RetrieveRequest"),
			Entry("the response", "RetrieveResponse"),
		)

		It("Should leave out search_term when no field has @search", func() {
			table, diag := Analyze(`
				import "schemas/x/filter"

				Thing struct {
					key uuid { @key }
				}
				Where filter Thing {
					key
				}
			`, "test", loader)
			Expect(diag).To(HaveNoDiagnostics())
			form, ok := table.MustGet("test.RetrieveRequest").
				Form.(resolution.StructForm)
			Expect(ok).To(BeTrue())
			Expect(fieldNames(form)).To(Equal([]string{"where", "after", "limit"}))
		})

		It("Should derive an order from sorted fields", func() {
			table, diag := Analyze(`
				import "schemas/x/filter"

				Span struct {
					start int64
					end   int64
				}
				Thing struct {
					key  uuid   { @key }
					name string { @index sorted }
					span Span   { @index sorted start }
				}
				Where filter Thing {
					key
				}
			`, "test", loader)
			Expect(diag).To(HaveNoDiagnostics())
			form, ok := table.MustGet("test.RetrieveRequest").
				Form.(resolution.StructForm)
			Expect(ok).To(BeTrue())
			Expect(fieldNames(form)).
				To(Equal([]string{"where", "order", "after", "limit"}))
			field, ok := table.MustGet("test.OrderField").Form.(resolution.EnumForm)
			Expect(ok).To(BeTrue())
			Expect(lo.Map(field.Values, func(v resolution.EnumValue, _ int) string {
				return v.StringValue()
			})).To(Equal([]string{"name", "span_start"}))
			order, ok := table.MustGet("test.Order").Form.(resolution.StructForm)
			Expect(ok).To(BeTrue())
			Expect(fieldNames(order)).To(Equal([]string{"field", "descending"}))
			cursor, ok := table.MustGet("test.Cursor").Form.(resolution.StructForm)
			Expect(ok).To(BeTrue())
			Expect(fieldNames(cursor)).To(Equal([]string{"key", "name", "span_start"}))
			start := lo.Must(cursor.Field("span_start"))
			Expect(start.Optional).To(BeTrue())
			Expect(start.Type.Name).To(Equal("int64"))
		})

		It("Should sort by a field of a union's generic base", func() {
			table, diag := Analyze(`
				import "schemas/x/filter"

				Base struct<T> {
					start T
				}
				A struct {
					x int32
				}
				Span union on type extends Base<int64> {
					a A
				}
				Thing struct {
					key  uuid { @key }
					span Span { @index sorted start }
				}
				Where filter Thing {
					key
				}
			`, "test", loader)
			Expect(diag).To(HaveNoDiagnostics())
			cursor, ok := table.MustGet("test.Cursor").Form.(resolution.StructForm)
			Expect(ok).To(BeTrue())
			Expect(lo.Must(cursor.Field("span_start")).Type.Name).To(Equal("int64"))
		})

		It("Should hold an enum and its tie field in the cursor", func() {
			table, diag := Analyze(`
				import "schemas/x/filter"

				Level enum {
					low  = "low"
					high = "high"
				}
				Thing struct<L extends Level = Level> {
					key   uuid   { @key }
					level L      {
						@index {
							sorted high low
							then name
						}
					}
					name  string { @index sorted }
				}
				Where filter Thing {
					key
				}
			`, "test", loader)
			Expect(diag).To(HaveNoDiagnostics())
			cursor, ok := table.MustGet("test.Cursor").Form.(resolution.StructForm)
			Expect(ok).To(BeTrue())
			Expect(fieldNames(cursor)).To(Equal([]string{"key", "level", "name"}))
			Expect(lo.Must(cursor.Field("level")).Type.Name).To(Equal("test.Level"))
			field, ok := table.MustGet("test.OrderField").Form.(resolution.EnumForm)
			Expect(ok).To(BeTrue())
			Expect(field.Values).To(HaveLen(2))
			doc := MustBeOK(field.Values[0].Domains["doc"].Expressions.Find("value"))
			Expect(doc.Values[0].StringValue).
				To(Equal("sorts the things by level (high, low), then by name."))
		})

		It("Should describe the fallback of an empty text", func() {
			table, diag := Analyze(`
				import "schemas/x/filter"

				Thing struct {
					key    uuid   { @key }
					handle string
					name   string = "" {
						@index {
							sorted
							fallback handle
						}
					}
				}
				Where filter Thing {
					key
				}
			`, "test", loader)
			Expect(diag).To(HaveNoDiagnostics())
			cursor, ok := table.MustGet("test.Cursor").Form.(resolution.StructForm)
			Expect(ok).To(BeTrue())
			Expect(fieldNames(cursor)).To(Equal([]string{"key", "name"}))
			name := MustBeOK(cursor.Field("name"))
			doc := MustBeOK(name.Domains["doc"].Expressions.Find("value"))
			Expect(doc.Values[0].StringValue).To(Equal(
				"is the name of the thing at the position, or its handle where that is " +
					"empty, when the order sorts by it.",
			))
			field, ok := table.MustGet("test.OrderField").Form.(resolution.EnumForm)
			Expect(ok).To(BeTrue())
			Expect(field.Values).To(HaveLen(1))
			doc = MustBeOK(field.Values[0].Domains["doc"].Expressions.Find("value"))
			Expect(doc.Values[0].StringValue).
				To(Equal("sorts the things by name, or by handle where that is empty."))
		})

		It("Should derive no order without sorted fields", func() {
			table, diag := Analyze(`
				import "schemas/x/filter"

				Thing struct {
					key uuid { @key }
				}
				Where filter Thing {
					key
				}
			`, "test", loader)
			Expect(diag).To(HaveNoDiagnostics())
			_, hasOrder := table.Get("test.Order")
			Expect(hasOrder).To(BeFalse())
			cursor, ok := table.MustGet("test.Cursor").Form.(resolution.StructForm)
			Expect(ok).To(BeTrue())
			Expect(fieldNames(cursor)).To(Equal([]string{"key"}))
		})

		It("Should derive no cursor for a target with no key", func() {
			table, diag := Analyze(`
				import "schemas/x/filter"

				Thing struct {
					name string
				}
				Where filter Thing {
					name
				}
			`, "test", loader)
			Expect(diag).To(HaveNoDiagnostics())
			form, ok := table.MustGet("test.RetrieveRequest").
				Form.(resolution.StructForm)
			Expect(ok).To(BeTrue())
			Expect(fieldNames(form)).To(Equal([]string{"where", "limit"}))
		})

		DescribeTable("Should reject a sort mark",
			func(fields, message string) {
				_, diag := Analyze(`
					import "schemas/x/filter"

					Span struct {
						start int64
					}
					Thing struct {
						`+fields+`
					}
					Where filter Thing {
						name
					}
				`, "test", loader)
				Expect(diag.Ok()).To(BeFalse())
				Expect(diag.String()).To(ContainSubstring(message))
			},
			Entry(
				"with no key to order ties by",
				"name string { @index sorted }",
				"has sorted fields but no key to order ties by",
			),
			Entry(
				"that names no sub-field",
				"key uuid { @key }\n name string\n span Span { @index sorted end }",
				"span: Span has no field end",
			),
			Entry(
				"on an optional field",
				"key uuid { @key }\n name string? { @index sorted }",
				"name: an optional field cannot be sorted",
			),
			Entry(
				"on a value that is not a string or a number",
				"key uuid { @key }\n name string\n flag bool { @index sorted }",
				"flag: only a string or a number can be sorted",
			),
			Entry(
				"on the key, which the cursor already holds",
				"key string { @key @index sorted }\n name string",
				"sorts by key, which the cursor holds as its key",
			),
		)

		It("Should hold a generic target over any", func() {
			table, diag := Analyze(`
				import "schemas/x/filter"

				Kind enum {
					a = "a"
				}
				Thing struct<D?, K extends Kind = Kind> {
					key     uuid { @key }
					details D
					kind    K
				}
				Where filter Thing {
					key
				}
			`, "test", loader)
			Expect(diag).To(HaveNoDiagnostics())
			res, ok := table.MustGet("test.RetrieveResponse").
				Form.(resolution.StructForm)
			Expect(ok).To(BeTrue())
			Expect(fieldTypes(res)["things"]).To(Equal(resolution.TypeRef{
				Name: "Array",
				TypeArgs: []resolution.TypeRef{{
					Name:     "test.Thing",
					TypeArgs: []resolution.TypeRef{{Name: "any"}},
				}},
			}))
		})

		DescribeTable(
			"Should hold a generic @response type over any",
			func(param string) {
				table, diag := Analyze(fmt.Sprintf(`
				import "schemas/x/filter"

				Thing struct {
					key uuid { @key }
				}
				Wire struct<%s> {
					key     uuid
					details D
				}
				Where filter Thing {
					key

					@response type Wire
				}
			`, param), "test", loader)
				Expect(diag).To(HaveNoDiagnostics())
				res, ok := table.MustGet("test.RetrieveResponse").
					Form.(resolution.StructForm)
				Expect(ok).To(BeTrue())
				Expect(fieldTypes(res)["things"]).To(Equal(resolution.TypeRef{
					Name: "Array",
					TypeArgs: []resolution.TypeRef{{
						Name:     "test.Wire",
						TypeArgs: []resolution.TypeRef{{Name: "any"}},
					}},
				}))
			},
			Entry("with a required parameter", "D"),
			Entry("with an optional parameter", "D?"),
		)

		It("Should take the response type and its outputs from @response", func() {
			table, diag := Analyze(`
				import "schemas/x/filter"

				@go output "service"

				Thing struct {
					key uuid { @key }
				}
				Wire struct {
					key uuid

					@go output "api"
				}
				Where filter Thing {
					key

					@response type Wire
				}
			`, "test", loader)
			Expect(diag).To(HaveNoDiagnostics())
			res := table.MustGet("test.RetrieveResponse")
			form, ok := res.Form.(resolution.StructForm)
			Expect(ok).To(BeTrue())
			Expect(fieldTypes(form)["things"]).To(Equal(
				resolution.TypeRef{
					Name:     "Array",
					TypeArgs: []resolution.TypeRef{{Name: "test.Wire"}},
				},
			))
			output := MustBeOK(res.Domains["go"].Expressions.Find("output"))
			Expect(output.Values[0].StringValue).To(Equal("api"))
			req := table.MustGet("test.RetrieveRequest")
			output = MustBeOK(req.Domains["go"].Expressions.Find("output"))
			Expect(output.Values[0].StringValue).To(Equal("service"))
		})

		It("Should name the response and its docs by a @retrieve noun", func() {
			table, diag := Analyze(`
				import "schemas/x/filter"

				Named struct {
					key uuid { @key }

					@retrieve noun "color"
				}
				Where filter Named {
					key
				}
			`, "test", loader)
			Expect(diag).To(HaveNoDiagnostics())
			doc := func(name string) string {
				GinkgoHelper()
				typ := table.MustGet("test." + name)
				return typ.Domains["doc"].Expressions[0].Values[0].StringValue
			}
			res, ok := table.MustGet("test.RetrieveResponse").
				Form.(resolution.StructForm)
			Expect(ok).To(BeTrue())
			Expect(fieldNames(res)).To(Equal([]string{"colors", "seq"}))
			Expect(doc("RetrieveResponse")).To(Equal(
				"holds the colors a RetrieveRequest selects.",
			))
			Expect(doc("Cursor")).To(Equal(
				"is a position in an order of colors: the sort value and the key of a " +
					"color.",
			))
		})

		It("Should join the words of a noun in the response field", func() {
			table, diag := Analyze(`
				import "schemas/x/filter"

				Named struct {
					key uuid { @key }

					@retrieve noun "named color"
				}
				Where filter Named {
					key
				}
			`, "test", loader)
			Expect(diag).To(HaveNoDiagnostics())
			res, ok := table.MustGet("test.RetrieveResponse").
				Form.(resolution.StructForm)
			Expect(ok).To(BeTrue())
			Expect(fieldNames(res)).To(Equal([]string{"named_colors", "seq"}))
		})

		DescribeTable("Should reject a @retrieve noun that is not lowercase words",
			func(source string) {
				_, diag := Analyze(source, "test", loader)
				Expect(diag.Ok()).To(BeFalse())
				Expect(diag.String()).To(ContainSubstring(
					"@retrieve noun takes one string of lowercase words",
				))
			},
			Entry("an uppercase letter", `
				Named struct {
					key uuid { @key }
					@retrieve noun "Color"
				}
			`),
			Entry("two spaces between words", `
				Named struct {
					key uuid { @key }
					@retrieve noun "named  color"
				}
			`),
			Entry("an identifier", `
				Named struct {
					key uuid { @key }
					@retrieve noun color
				}
			`),
			Entry("no value", `
				Named struct {
					key uuid { @key }
					@retrieve noun
				}
			`),
			Entry("a union", `
				Thing union on variant {
					a {}
					b {}
					@retrieve noun thing
				}
			`),
		)

		It("Should place the request and response at the request output", func() {
			table, diag := Analyze(`
				import "schemas/x/filter"

				@go output "service"

				Thing struct {
					key uuid { @key }
				}
				Where filter Thing {
					key

					@go request_output "api"
				}
			`, "test", loader)
			Expect(diag).To(HaveNoDiagnostics())
			goOutput := func(name string) string {
				GinkgoHelper()
				typ := table.MustGet("test." + name)
				expr := MustBeOK(typ.Domains["go"].Expressions.Find("output"))
				return expr.Values[0].StringValue
			}
			Expect(goOutput("RetrieveRequest")).To(Equal("api"))
			Expect(goOutput("RetrieveResponse")).To(Equal("api"))
			Expect(goOutput("Where")).To(Equal("service"))
		})

		It("Should take the include fields from the @response type", func() {
			table, diag := Analyze(`
				import "schemas/x/filter"

				Thing struct {
					key uuid { @key }
				}
				Wire struct {
					key    uuid
					status string? { @include }
				}
				Where filter Thing {
					key

					@response type Wire
				}
			`, "test", loader)
			Expect(diag).To(HaveNoDiagnostics())
			req, ok := table.MustGet("test.RetrieveRequest").
				Form.(resolution.StructForm)
			Expect(ok).To(BeTrue())
			Expect(fieldNames(req)).To(Equal([]string{
				"where", "after", "limit", "include_status",
			}))
		})

		It("Should reject a @response type without fields", func() {
			_, diag := Analyze(`
				import "schemas/x/filter"

				Kind enum {
					a = "a"
				}
				Thing struct {
					key uuid { @key }
				}
				Where filter Thing {
					key

					@response type Kind
				}
			`, "test", loader)
			Expect(diag.String()).To(ContainSubstring(
				"filter Where: the response type test.Kind must be a struct or a union",
			))
		})

		DescribeTable("Should reject an invalid @response",
			func(response, message string) {
				_, diag := Analyze(`
					import "schemas/x/filter"

					Thing struct {
						key uuid { @key }
					}
					Where filter Thing {
						key

						`+response+`
					}
				`, "test", loader)
				Expect(diag.Ok()).To(BeFalse())
				Expect(diag.String()).To(ContainSubstring(message))
			},
			Entry("without a type", "@response",
				"filter Where: @response takes `type <Type>`"),
			Entry("with an unknown type", "@response type Missing",
				"filter Where: unknown response type Missing"),
		)

		DescribeTable("Should reject an invalid @go request_output",
			func(output string) {
				_, diag := Analyze(`
					import "schemas/x/filter"

					Thing struct {
						key uuid { @key }
					}
					Where filter Thing {
						key

						`+output+`
					}
				`, "test", loader)
				Expect(diag.String()).To(ContainSubstring(
					"filter Where: @go request_output takes one path",
				))
			},
			Entry("without a path", "@go request_output"),
			Entry("with an identifier", "@go request_output api"),
			Entry("with two paths", `@go request_output "a" "b"`),
		)

		It(
			"Should reject @go match on a line that takes an operator",
			func() {
				_, diag := Analyze(`
				import "schemas/x/filter"

				Thing struct {
					key  uuid   { @key }
					name string
				}
				Where filter Thing {
					name { @go match MatchName }
				}
			`, "test", loader)
				Expect(diag.String()).To(ContainSubstring(
					"filter Where: line name takes an operator, so it cannot carry @go match",
				))
			},
		)

		DescribeTable("Should reject a line with the name of a retrieve option",
			func(line, field string) {
				_, diag := Analyze(`
					import "schemas/x/filter"

					Thing struct {
						key    uuid     { @key }
						labels string[]? { @include }
					}
					Where filter Thing {
						`+line+`
					}
				`, "test", loader)
				Expect(diag.Ok()).To(BeFalse())
				Expect(diag.String()).To(ContainSubstring(
					"filter Where: " + field + " is reserved for retrieve",
				))
			},
			Entry("where", "where bool", `"where"`),
			Entry("limit", "limit uint32", `"limit"`),
			Entry("one", "one bool", `"one"`),
			Entry("an include field", "include_labels bool", `"include_labels"`),
			Entry("a camelCase include field", "includeLabels bool", `"includeLabels"`),
		)

		It("Should reject a derived name the schema already declares", func() {
			_, diag := Analyze(`
				import "schemas/x/filter"

				Thing struct {
					key uuid { @key }
				}
				RetrieveRequest struct {
					keys uuid[]
				}
				Where filter Thing {
					key
				}
			`, "test", loader)
			Expect(diag.Ok()).To(BeFalse())
			Expect(diag.String()).To(ContainSubstring(
				"filter Where: Where derives test.RetrieveRequest, which the schema " +
					"already declares",
			))
		})

		It("Should not derive a request in a version file", func() {
			table := resolution.NewTable()
			diag := analyzer.AnalyzeSeeded(`
import "schemas/x/filter"

Thing struct {
	key uuid {
		@key
	}
}

Where filter Thing {
	key
}
`, "schemas/synnax/versions/thing/v0.oracle", "v0", loader, table)
			Expect(diag).To(HaveNoDiagnostics())
			MustBeOK(table.Get("v0.Where"))
			_, ok := table.Get("v0.RetrieveRequest")
			Expect(ok).To(BeFalse())
		})
	})
})
