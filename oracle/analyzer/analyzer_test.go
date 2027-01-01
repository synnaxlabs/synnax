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
	"slices"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/oracle/analyzer"
	"github.com/synnaxlabs/oracle/domain/doc"
	"github.com/synnaxlabs/oracle/domain/omit"
	"github.com/synnaxlabs/oracle/domain/validation"
	"github.com/synnaxlabs/oracle/resolution"
	. "github.com/synnaxlabs/oracle/testutil"
	"github.com/synnaxlabs/x/diagnostics"
	. "github.com/synnaxlabs/x/diagnostics/testutil"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/testutil"
	"go.lsp.dev/protocol"
)

func findField(fields []resolution.Field, name string) resolution.Field {
	GinkgoHelper()
	for _, f := range fields {
		if f.Name == name {
			return f
		}
	}
	Fail("field not found: " + name)
	return resolution.Field{}
}

func domainExprNames(d resolution.Domain) []string {
	names := make([]string, len(d.Expressions))
	for i, e := range d.Expressions {
		names[i] = e.Name
	}
	return names
}

var _ = Describe("Analyzer", func() {
	var loader *MockFileLoader

	BeforeEach(func() {
		loader = NewMockFileLoader()
	})

	It(
		"Should remove the shared indent and outer blank lines of a triple string",
		func() {
			source := `
User struct {
    key uint32

    @doc value """
        names a person.

        It holds:
            an indented line.
    """
}
`
			table, diag := Analyze(source, "test", loader)
			Expect(diag).To(HaveNoDiagnostics())
			user := MustBeOK(table.Get("test.User"))
			Expect(doc.Get(user.Domains)).To(Equal(
				"names a person.\n\nIt holds:\n    an indented line.",
			))
		},
	)

	Describe("Qualified type references", func() {
		It("Should reject a namespace the file does not import", func() {
			source := `
				@go output "out"
				Key uuid
				Entry struct {
					channel channel.Key
				}
			`
			_, diag := Analyze(source, "test", loader)
			Expect(diag.Ok()).To(BeFalse())
			Expect(diag.String()).To(ContainSubstring("unresolved type: channel.Key"))
		})

		It("Should reject a name that a loaded import does not hold", func() {
			loader.Files["schemas/x/color"] = `
				Gradient struct {
					stops int32
				}
			`
			source := `
				import "schemas/x/color"
				@go output "out"
				Entry struct {
					stroke color.Color
				}
			`
			_, diag := Analyze(source, "test", loader)
			Expect(diag.Ok()).To(BeFalse())
			Expect(diag.String()).To(ContainSubstring("unresolved type: color.Color"))
		})

		It("Should not bind a filter name to a local type", func() {
			source := `
				@go output "out"
				Key uuid
				Entry struct {
					key filter.Key
				}
			`
			table, diag := Analyze(source, "test", loader)
			Expect(diag.Flat()).To(ConsistOf(SatisfyAll(
				HaveField("Severity", protocol.DiagnosticSeverityWarning),
				HaveField("Message", "unresolved type: filter.Key"),
			)))
			entry := MustBeOK(table.Get("test.Entry"))
			form, ok := entry.Form.(resolution.StructForm)
			Expect(ok).To(BeTrue())
			field := form.Fields[0]
			Expect(field.Type.Name).To(Equal("filter.Key"))
		})

		It("Should keep a warning for an import with no loaded types", func() {
			loader.Files["schemas/x/color"] = ""
			source := `
				import "schemas/x/color"
				@go output "out"
				Entry struct {
					stroke color.Color
				}
			`
			_, diag := Analyze(source, "test", loader)
			Expect(diag.Flat()).To(ConsistOf(SatisfyAll(
				HaveField("Severity", protocol.DiagnosticSeverityWarning),
				HaveField("Message", "unresolved type: color.Color"),
			)))
		})
	})

	Describe("Unqualified type references", func() {
		It("Should reject a name that only another namespace holds", func() {
			loader.Files["schemas/x/color"] = `
				Color struct {
					hex string
				}
			`
			source := `
				import "schemas/x/color"
				@go output "out"
				Entry struct {
					stroke color.Color
					fill Color
				}
			`
			_, diag := Analyze(source, "test", loader)
			Expect(diag.Ok()).To(BeFalse())
			Expect(diag.String()).To(ContainSubstring("unresolved type: Color"))
		})

		It("Should not report a typeless override in a variant", func() {
			source := `
				@go output "out"
				Range struct {
					min_val float64
				}
				Channel union on type {
					counter extends Range {
						min_val = 2
					}
				}
			`
			_, diag := Analyze(source, "test", loader)
			Expect(diag).To(HaveNoDiagnostics())
			Expect(diag.String()).ToNot(ContainSubstring("unresolved type"))
		})
	})

	Describe("Version references", func() {
		It("Should warn on a version the table does not seed", func() {
			_, diag := Analyze("Key = v0.Key\n", "test", loader)
			Expect(diag.Flat()).To(ConsistOf(SatisfyAll(
				HaveField("Severity", protocol.DiagnosticSeverityWarning),
				HaveField("Message", "unresolved type: v0.Key"),
			)))
		})

		It("Should reject a name a seeded version does not hold", func() {
			_, diag := Analyze("Key = v0.Key\n", "v1", loader)
			Expect(diag.Ok()).To(BeFalse())
			Expect(diag.String()).To(ContainSubstring("unresolved type: v0.Key"))
		})
	})

	It("Should not bind a qualified built-in name", func() {
		source := `
			@go output "out"
			Entry struct {
				name missing.string
			}
		`
		_, diag := Analyze(source, "test", loader)
		Expect(diag.Ok()).To(BeFalse())
		Expect(diag.String()).To(ContainSubstring("unresolved type: missing.string"))
	})

	Describe("Repeated field domain expressions", func() {
		DescribeTable(
			"Should reject an expression that a field declares twice",
			func(field string) {
				source := `
					Entry struct {
						` + field + `
					}
				`
				_, diag := Analyze(source, "test", loader)
				Expect(diag.Ok()).To(BeFalse())
				Expect(diag.String()).To(ContainSubstring(
					"field value declares @validate max twice",
				))
			},
			Entry("on two lines", `value int32 {
				@validate max 10
				@validate max 20
			}`),
			Entry("inline and on a line", `value int32 @validate max 10 {
				@validate max 20
			}`),
			Entry("in one block", `value int32 {
				@validate {
					max 10
					max 20
				}
			}`),
		)

		It("Should merge different expressions on two lines", func() {
			source := `
				Entry struct {
					value int32 {
						@validate min 1
						@validate max 20
					}
				}
			`
			table, diag := Analyze(source, "test", loader)
			Expect(diag).To(HaveNoDiagnostics())
			entry := MustBeOK(table.Get("test.Entry"))
			form, ok := entry.Form.(resolution.StructForm)
			Expect(ok).To(BeTrue())
			field := MustBeOK(form.Field("value"))
			Expect(field.Domains["validate"].Expressions).To(HaveExactElements(
				HaveField("Name", "min"),
				HaveField("Name", "max"),
			))
		})

		It("Should merge different expressions on two lines of an enum member", func() {
			source := `
				State enum {
					pending = 0 {
						@doc description "Waiting"
						@doc example "queued"
					}
				}
			`
			table, diag := Analyze(source, "test", loader)
			Expect(diag).To(HaveNoDiagnostics())
			form, ok := table.MustGet("test.State").Form.(resolution.EnumForm)
			Expect(ok).To(BeTrue())
			Expect(form.Values[0].Domains["doc"].Expressions).To(HaveExactElements(
				HaveField("Name", "description"),
				HaveField("Name", "example"),
			))
		})

		It("Should merge different expressions on two lines of a variant", func() {
			source := `
				Valve struct {
					open bool
				}
				Node union on variant {
					valve Valve {
						@go output "a"
						@go name "B"
					}
				}
			`
			table, diag := Analyze(source, "test", loader)
			Expect(diag).To(HaveNoDiagnostics())
			form, ok := table.MustGet("test.Node").Form.(resolution.UnionForm)
			Expect(ok).To(BeTrue())
			valve := MustBeOK(form.Variant("valve"))
			Expect(valve.Domains["go"].Expressions).To(HaveExactElements(
				HaveField("Name", "output"),
				HaveField("Name", "name"),
			))
		})

		DescribeTable("Should keep a unique rule for each key",
			func(items string) {
				source := `
					Item struct {
						channel uint32
						key     uint32
					}
					Entry struct {
						` + items + `
					}
				`
				table, diag := Analyze(source, "test", loader)
				Expect(diag).To(HaveNoDiagnostics())
				entry := MustBeOK(table.Get("test.Entry"))
				form, ok := entry.Form.(resolution.StructForm)
				Expect(ok).To(BeTrue())
				field := MustBeOK(form.Field("items"))
				Expect(validation.Parse(field.Domains["validate"]).Unique).
					To(HaveExactElements("channel", "key"))
			},
			Entry("on two lines", `items Item[] {
				@validate unique channel
				@validate unique key
			}`),
			Entry("in one block", `items Item[] {
				@validate {
					unique channel
					unique key
				}
			}`),
		)

		It("Should reject a unique rule that a field declares twice", func() {
			source := `
				Item struct { channel uint32 }
				Entry struct {
					items Item[] {
						@validate unique channel
						@validate unique channel
					}
				}
			`
			_, diag := Analyze(source, "test", loader)
			Expect(diag.Ok()).To(BeFalse())
			Expect(diag.String()).To(ContainSubstring(
				"field items declares @validate unique channel twice",
			))
		})
	})

	Describe("Retired version tag", func() {
		It("Should reject a file-level @go version", func() {
			source := `
				@go output "out"
				@go version 0
				Entry struct {
					value int32
				}
			`
			_, diag := Analyze(source, "test", loader)
			Expect(diag.Ok()).To(BeFalse())
			Expect(diag.String()).To(ContainSubstring("retired @go version tag"))
		})

		It("Should reject a struct-level @go version", func() {
			source := `
				@go output "out"
				Entry struct {
					value int32
					@go version 0
				}
			`
			_, diag := Analyze(source, "test", loader)
			Expect(diag.Ok()).To(BeFalse())
			Expect(diag.String()).To(ContainSubstring("retired @go version tag"))
		})
	})

	Describe("Version file rules", func() {
		analyzeAt := func(
			source, filePath, namespace string,
		) *diagnostics.Files {
			return analyzer.AnalyzeSeeded(
				source, filePath, namespace, loader, resolution.NewTable(),
			)
		}

		It("Should count a referenced version-file pin import as used", func() {
			loader.Add("schemas/x/versions/spatial/v0", "XLocation = string\n")
			diag := analyzeAt(`
import "schemas/x/versions/spatial/v0"

Insert struct {
	side spatial.XLocation
}
`,
				"schemas/x/versions/crdt/v0.oracle", "crdt")
			Expect(diag).To(HaveNoDiagnostics())
		})

		It(
			"Should allow a versioned resource's live schema from a version file",
			func() {
				loader.Add("schemas/x/telem", "TimeStamp = int64\n")
				loader.Add("schemas/x/versions/telem/v0", "TimeStamp = int64\n")
				diag := analyzeAt(`
import "schemas/x/telem"

Entry struct {
	created telem.TimeStamp
}
`,
					"schemas/synnax/versions/channel/v0.oracle", "v0")
				Expect(diag).To(HaveNoDiagnostics())
			},
		)

		It(
			"Should allow an unversioned resource's live schema from a version file",
			func() {
				loader.Add("schemas/arc/program", "Program struct {\n\twasm bytes\n}\n")
				diag := analyzeAt(`
import "schemas/arc/program"

Entry struct {
	compiled program.Program
}
`,
					"schemas/synnax/versions/arc/v0.oracle", "v0")
				Expect(diag).To(HaveNoDiagnostics())
			},
		)

		It("Should allow a version file to import version files", func() {
			loader.Add("schemas/x/versions/telem/v0", "TimeStamp = int64\n")
			diag := analyzeAt(`
import "schemas/x/versions/telem/v0"

Entry struct {
	created telem.TimeStamp
}
`,
				"schemas/synnax/versions/channel/v0.oracle", "v0")
			Expect(diag).To(HaveNoDiagnostics())
		})

		It("Should reject a live schema importing another resource's versions", func() {
			loader.Add("schemas/x/versions/telem/v0", "TimeStamp = int64\n")
			diag := analyzeAt(`
import "schemas/x/versions/telem/v0"

Entry struct {
	created telem.TimeStamp
}
`,
				"schemas/synnax/channel.oracle", "channel")
			Expect(diag.Ok()).To(BeFalse())
			Expect(diag.String()).To(ContainSubstring(
				"may only import its own resource's version files",
			))
		})

		It("Should allow a live schema to import its own versions", func() {
			loader.Add("schemas/synnax/versions/channel/v0", "Key = uuid\n")
			diag := analyzeAt(`
import "schemas/synnax/versions/channel/v0"

Entry struct {
	key channel.Key
}
`,
				"schemas/synnax/channel.oracle", "channel")
			Expect(diag).To(HaveNoDiagnostics())
		})

		It("Should reject an action declared in a version file", func() {
			diag := analyzeAt(`
Entry struct {
	key uuid @key

	action Rename {
		name string
	}

	@go marshal
}
`,
				"schemas/synnax/versions/channel/v0.oracle", "v0")
			Expect(diag.Ok()).To(BeFalse())
			Expect(diag.String()).To(ContainSubstring(
				"actions are live-owned",
			))
		})

		It("Should reject a constant declared in a version file", func() {
			diag := analyzeAt(`
Names const string[] = ["a"]
`,
				"schemas/synnax/versions/channel/v0.oracle", "v0")
			Expect(diag.Ok()).To(BeFalse())
			Expect(diag.String()).To(ContainSubstring(
				`declare "Names" in the live schema, not a version file`,
			))
		})

		It("Should reject an action declared in a union in a version file", func() {
			diag := analyzeAt(`
Entry union on type {
	a {}

	action Rename {
		name string
	}

	@go marshal
}
`,
				"schemas/synnax/versions/channel/v0.oracle", "v0")
			Expect(diag.Ok()).To(BeFalse())
			Expect(diag.String()).To(ContainSubstring(
				"actions are live-owned",
			))
		})

		It("Should accept an action declared in a live schema", func() {
			diag := analyzeAt(`
Entry struct {
	key uuid @key

	action Rename {
		name string
	}

	@go marshal
}
`,
				"schemas/synnax/channel.oracle", "channel")
			Expect(diag).To(HaveNoDiagnostics())
		})

		It("Should accept marshal tags in a version file", func() {
			diag := analyzeAt(`
Entry struct {
	key uuid @key
	cached string {
		@go marshal omit
	}

	@go marshal
}
`,
				"schemas/synnax/versions/channel/v0.oracle", "v0")
			Expect(diag).To(HaveNoDiagnostics())
		})

		It("Should accept marshal tags in a live schema", func() {
			// The live file carries version-owned marshal tags as emitted
			// content; the versions gate, not the analyzer, holds them equal
			// to chain resolution.
			diag := analyzeAt(`
@go output "out"

Entry struct {
	key uuid @key
	cached string {
		@go marshal omit
	}

	@go marshal
}
`,
				"schemas/synnax/channel.oracle", "channel")
			Expect(diag).To(HaveNoDiagnostics())
		})

		Describe("Redeclaring types over aliases", func() {
			var table *resolution.Table

			BeforeEach(func() {
				table = resolution.NewTable()
				diag := analyzer.AnalyzeSeeded(`
Size enum {
	small = "small"
	large = "large"
}

Method enum {
	password = "password"
}

Labeled struct {
	label  string
	hidden bool
}

Valve struct extends Labeled {
	open bool
}

Credentials struct {
	username string
}

Edge union on variant {
	pipe Labeled
}
`,
					"schemas/synnax/versions/widget/v0.oracle", "v0", loader, table,
				)
				Expect(diag).To(HaveNoDiagnostics())
			})

			analyzeV1 := func(decls string) *diagnostics.Files {
				return analyzer.AnalyzeSeeded(`
Size = v0.Size

Method = v0.Method

Labeled = v0.Labeled

Valve = v0.Valve

Credentials = v0.Credentials

Edge = v0.Edge
`+decls,
					"schemas/synnax/versions/widget/v1.oracle", "v1", loader, table,
				)
			}

			fieldNames := func(fields []resolution.Field) []string {
				names := make([]string, len(fields))
				for i, f := range fields {
					names[i] = f.Name
				}
				return names
			}

			It("Should accept aliased variants, bases, enums, and defaults", func() {
				diag := analyzeV1(`
Wide enum extends Size {
	huge = "huge"
}

Panel struct extends Labeled {
	size Size = large
	hidden?
}

Node union on variant {
	valve Valve
	tank extends Labeled {
		-hidden
		size Size = small
	}
}

Element union on variant extends Node, Edge {}

Shape union on kind extends Labeled {
	circle Credentials
}

Proof union on method Method {
	password Credentials
}
`)
				Expect(diag).To(HaveNoDiagnostics())
				panel := table.MustGet("v1.Panel")
				Expect(fieldNames(resolution.UnifiedFields(panel, table))).To(
					Equal([]string{"label", "size", "hidden"}),
				)
				Expect(findField(
					resolution.UnifiedFields(panel, table), "hidden",
				).Type.Name).To(Equal("bool"))
				node := table.MustGet("v1.Node")
				form, ok := node.Form.(resolution.UnionForm)
				Expect(ok).To(BeTrue())
				valve := MustBeOK(form.Variant("valve"))
				Expect(fieldNames(resolution.UnifiedVariantFields(node, valve, table))).
					To(Equal([]string{"label", "hidden", "open"}))
				tank := MustBeOK(form.Variant("tank"))
				Expect(fieldNames(resolution.UnifiedVariantFields(node, tank, table))).
					To(Equal([]string{"label", "size"}))
				element, ok := table.MustGet("v1.Element").Form.(resolution.UnionForm)
				Expect(ok).To(BeTrue())
				Expect(element.Variants).To(HaveLen(3))
				Expect(
					MustBeOK(element.Variant("pipe")).Type.Name,
				).To(Equal("v0.Labeled"))
				shape := table.MustGet("v1.Shape")
				shapeForm, ok := shape.Form.(resolution.UnionForm)
				Expect(ok).To(BeTrue())
				circle := MustBeOK(shapeForm.Variant("circle"))
				Expect(
					fieldNames(resolution.UnifiedVariantFields(shape, circle, table)),
				).
					To(Equal([]string{"label", "hidden", "username"}))
			})

			DescribeTable("Should run kind checks through aliases",
				func(decls, message string) {
					diag := analyzeV1(decls)
					Expect(diag.Ok()).To(BeFalse())
					Expect(diag.String()).To(ContainSubstring(message))
				},
				Entry("a union default whose aliased payload has a required field", `
Panel struct {
	edge Edge = pipe
}
`, `defaults to union variant "pipe", whose field "label" is required`),
				Entry("a variant omitting a field it does not inherit", `
Node union on variant {
	tank extends Labeled {
		-open
	}
}
`, `cannot omit field "open", which the variant does not inherit`),
				Entry("an enum extending an aliased struct", `
Wide enum extends Labeled {}
`, "which is not an enum"),
				Entry("a struct extending an aliased enum", `
Panel struct extends Size {}
`, "extends non-struct type"),
				Entry("a union variant naming an aliased enum", `
Node union on variant {
	size Size
}
`, "must reference a struct type"),
			)
		})
	})

	Describe("ImEx marker", func() {
		It("Should accept a bare @go imex", func() {
			source := `
				@go output "out"
				Entry struct {
					value int32
					@go imex
				}
			`
			_, diag := Analyze(source, "test", loader)
			Expect(diag).To(HaveNoDiagnostics())
		})

		It("Should accept @go imex body", func() {
			source := `
				@go output "out"
				Entry struct {
					value int32
					@go imex body
				}
			`
			_, diag := Analyze(source, "test", loader)
			Expect(diag).To(HaveNoDiagnostics())
		})

		It("Should accept @go imex hand", func() {
			source := `
				@go output "out"
				Entry struct {
					value int32
					@go imex hand
				}
			`
			_, diag := Analyze(source, "test", loader)
			Expect(diag).To(HaveNoDiagnostics())
		})

		It("Should accept @go imex schema", func() {
			source := `
				@go output "out"
				Entry struct {
					value int32
					@go imex schema
				}
			`
			_, diag := Analyze(source, "test", loader)
			Expect(diag).To(HaveNoDiagnostics())
		})

		It("Should accept @go imex prepare", func() {
			source := `
				@go output "out"
				Entry struct {
					value int32
					@go imex prepare
				}
			`
			_, diag := Analyze(source, "test", loader)
			Expect(diag).To(HaveNoDiagnostics())
		})

		It("Should error when @go imex carries an unknown argument", func() {
			source := `
				@go output "out"
				Entry struct {
					value int32
					@go imex bodies
				}
			`
			_, diag := Analyze(source, "test", loader)
			Expect(diag.Ok()).To(BeFalse())
			Expect(diag.String()).To(ContainSubstring(
				"malformed @go imex; the marker takes no argument, body, hand, " +
					"prepare, or schema",
			))
		})

		It("Should error when @go imex carries arguments", func() {
			source := `
				@go output "out"
				Entry struct {
					value int32
					@go imex 2
				}
			`
			_, diag := Analyze(source, "test", loader)
			Expect(diag.Ok()).To(BeFalse())
			Expect(diag.String()).To(ContainSubstring("malformed @go imex"))
		})

		It("Should accept @go migrate decodes", func() {
			source := `
				@go output "out"
				Entry struct {
					value int32
					@go migrate decodes
				}
			`
			_, diag := Analyze(source, "test", loader)
			Expect(diag).To(HaveNoDiagnostics())
		})

		DescribeTable("Should error when @go migrate carries other arguments",
			func(marker string) {
				source := `
					@go output "out"
					Entry struct {
						value int32
						@go migrate ` + marker + `
					}
				`
				_, diag := Analyze(source, "test", loader)
				Expect(diag.Ok()).To(BeFalse())
				Expect(diag.String()).To(ContainSubstring(
					"malformed @go migrate; the marker takes no argument or decodes",
				))
			},
			Entry("an unknown argument", "decode"),
			Entry("a second argument", "decodes 2"),
		)

		It("Should error when @go imex is declared file-level", func() {
			source := `
				@go output "out"
				@go imex
				Entry struct {
					value int32
				}
			`
			_, diag := Analyze(source, "test", loader)
			Expect(diag.Ok()).To(BeFalse())
			Expect(diag.String()).To(ContainSubstring("declare it per type"))
		})
	})

	Describe("Domain omission", func() {
		It(
			"Should error when a generating type references an omitted type",
			func() {
				source := `
				@go output "out"
				Inner struct {
					value int32
					@go omit
				}
				Entry struct {
					inner Inner
				}
			`
				_, diag := Analyze(source, "test", loader)
				Expect(diag.Ok()).To(BeFalse())
				Expect(diag.String()).To(ContainSubstring("omitted in go"))
			},
		)

		DescribeTable(
			"Should omit an inline variant payload where its union omits",
			func(unionDomains string) {
				source := `
				@go output "out"
				Entry struct { value int32 }
				Aggregation enum {
					min_max = 0
					@go omit
				}
				Reduction union on variant {
					limit { aggregation Aggregation }
					` + unionDomains + `
				}
			`
				table, diag := Analyze(source, "test", loader)
				Expect(diag).To(HaveNoDiagnostics())
				payload := table.MustGet("test.ReductionLimitPayload")
				Expect(omit.IsType(payload, "go")).To(BeTrue())
			},
			Entry("alone", "@go omit"),
			Entry("followed by another go domain", "@go omit\n@go marshal"),
		)

		DescribeTable(
			"Should keep an inline variant payload that its union does not omit",
			func(variantDomains string) {
				source := `
				@go output "out"
				Aggregation enum {
					min_max = 0
					@go omit
				}
				Reduction union on variant {
					limit {
						aggregation Aggregation
						` + variantDomains + `
					}
				}
			`
				_, diag := Analyze(source, "test", loader)
				Expect(diag.String()).To(ContainSubstring(
					"test.ReductionLimitPayload generates for go but field " +
						"aggregation references test.Aggregation, which is omitted in go",
				))
			},
			Entry("no variant domains", ""),
			Entry("a variant omit", "@go omit"),
		)

		It("Should allow references to hand-written types", func() {
			source := `
				@go output "out"
				Inner struct {
					value int32
					@go hand
				}
				Entry struct {
					inner Inner
				}
			`
			_, diag := Analyze(source, "test", loader)
			Expect(diag).To(HaveNoDiagnostics())
		})

		It(
			"Should reject a reference to a type with no output in the language",
			func() {
				loader.Add("schemas/x/notation", `
				@ts output "ts/notation"
				Notation enum {
					standard = "standard"
				}
			`)
				source := `
				import "schemas/x/notation"
				@py output "py/out"
				Entry struct {
					notation notation.Notation
				}
			`
				_, diag := Analyze(source, "test", loader)
				Expect(diag.String()).To(ContainSubstring(
					"test.Entry generates for py but field notation references " +
						"notation.Notation, which has no py output",
				))
			},
		)

		It(
			"Should reject an alias of a type with no output in the language",
			func() {
				loader.Add("schemas/x/notation", `
				@ts output "ts/notation"
				Notation enum {
					standard = "standard"
				}
			`)
				source := `
				import "schemas/x/notation"
				@py output "py/out"
				Mode = notation.Notation
			`
				_, diag := Analyze(source, "test", loader)
				Expect(diag.String()).To(ContainSubstring(
					"test.Mode generates for py but its alias target references " +
						"notation.Notation, which has no py output",
				))
			},
		)

		It(
			"Should allow a struct to extend a parent omitted in its language",
			func() {
				source := `
				@go output "out"
				@ts output "ts/out"
				Record struct {
					key    uint32
					secret string
					@ts omit
				}
				Shape struct extends Record {
					-secret
				}
			`
				_, diag := Analyze(source, "test", loader)
				Expect(diag).To(HaveNoDiagnostics())
			},
		)

		It(
			"Should allow a struct to extend a parent with no output in its language",
			func() {
				source := `
				Record struct {
					key uint32
					@go output "out"
				}
				Shape struct extends Record {
					@py output "py/out"
				}
			`
				_, diag := Analyze(source, "test", loader)
				Expect(diag).To(HaveNoDiagnostics())
			},
		)

		It(
			"Should reject an inherited field whose type is omitted in the language",
			func() {
				source := `
				@go output "out"
				@ts output "ts/out"
				Hash struct {
					value string
					@ts omit
				}
				Record struct {
					key  uint32
					hash Hash
					@ts omit
				}
				Shape struct extends Record {}
			`
				_, diag := Analyze(source, "test", loader)
				Expect(diag.String()).To(ContainSubstring(
					"test.Shape generates for ts but field hash references " +
						"test.Hash, which is omitted in ts",
				))
			},
		)

		It(
			"Should allow removing an inherited field whose type is omitted",
			func() {
				source := `
				@go output "out"
				@ts output "ts/out"
				Hash struct {
					value string
					@ts omit
				}
				Record struct {
					key  uint32
					hash Hash
					@ts omit
				}
				Shape struct extends Record {
					-hash
				}
			`
				_, diag := Analyze(source, "test", loader)
				Expect(diag).To(HaveNoDiagnostics())
			},
		)

		It(
			"Should allow an enum placed beside a same-file struct's output",
			func() {
				source := `
				Mode enum {
					fast = "fast"
				}
				Entry struct {
					mode Mode
					@py output "py/out"
				}
			`
				_, diag := Analyze(source, "test", loader)
				Expect(diag).To(HaveNoDiagnostics())
			},
		)

		It(
			"Should allow a reference to a version-file type",
			func() {
				loader.Add("schemas/x/versions/color/v0", "Color = string\n")
				source := `
				import "schemas/x/versions/color/v0"
				@go output "out"
				Label struct {
					color color.Color
				}
			`
				diag := analyzer.AnalyzeSeeded(
					source,
					"schemas/synnax/versions/label/v0.oracle",
					"label",
					loader,
					resolution.NewTable(),
				)
				Expect(diag).To(HaveNoDiagnostics())
			},
		)

		It(
			"Should error when every type omits a declared output",
			func() {
				source := `
				@go output "out"
				@ts output "ts/out"
				Entry struct {
					value int32
					@ts omit
				}
			`
				_, diag := Analyze(source, "test", loader)
				Expect(diag.Ok()).To(BeFalse())
				Expect(diag.String()).To(ContainSubstring("remove the @ts output"))
			},
		)

		It(
			"Should keep an output alive through a hand-written type",
			func() {
				source := `
				@go output "out"
				@ts output "ts/out"
				Entry struct {
					value int32
					@ts hand
				}
			`
				_, diag := Analyze(source, "test", loader)
				Expect(diag).To(HaveNoDiagnostics())
			},
		)

		It(
			"Should error when only omitted types declare actions",
			func() {
				source := `
				@go output "out"
				@ts output "ts/out"
				Entry union on type {
					a {}

					action Rename {
						name string
					}

					@go omit
					@ts omit
				}
			`
				_, diag := Analyze(source, "test", loader)
				Expect(diag.Ok()).To(BeFalse())
				Expect(diag.String()).To(ContainSubstring("remove the @go output"))
				Expect(diag.String()).To(ContainSubstring("remove the @ts output"))
			},
		)

		It("Should accept a field omitted in some of its languages", func() {
			source := `
				@go output "out"
				@py output "py/out"
				@ts output "ts/out"
				Session struct {
					key  uuid { @key }
					hash bytes {
						@go wire omit
						@py omit
						@ts omit
					}
				}
			`
			table, diag := Analyze(source, "test", loader)
			Expect(diag).To(HaveNoDiagnostics())
			form, ok := table.MustGet("test.Session").Form.(resolution.StructForm)
			Expect(ok).To(BeTrue())
			hash := MustBeOK(form.Field("hash"))
			Expect(omit.IsField(hash, "ts")).To(BeTrue())
			Expect(omit.IsField(hash, "py")).To(BeTrue())
			Expect(omit.IsField(hash, "go")).To(BeFalse())
		})

		It("Should accept an override of a field its parent omits", func() {
			source := `
				@go output "out"
				@ts output "ts/out"
				Parent struct {
					value int32 { @ts omit }
				}
				Child struct extends Parent {
					value?
				}
			`
			_, diag := Analyze(source, "test", loader)
			Expect(diag).To(HaveNoDiagnostics())
		})

		It("Should accept a field omitted from an exported file", func() {
			source := `
				@go output "out"
				Entry struct {
					key   uuid { @key }
					value int32 { @go imex omit }
				}
			`
			_, diag := Analyze(source, "test", loader)
			Expect(diag).To(HaveNoDiagnostics())
		})

		DescribeTable(
			"Should reject an illegal field-level omit",
			func(source, msg string) {
				_, diag := Analyze(source, "test", loader)
				Expect(diag.Ok()).To(BeFalse())
				Expect(diag.String()).To(ContainSubstring(msg))
			},
			Entry("a field omitted in go", `
				@go output "out"
				Entry struct {
					key   uuid { @key }
					value int32 { @go omit }
				}
			`, "test.Entry.value omits go; use @go marshal omit or @go wire omit"),
			Entry("a key field omitted in a language", `
				@go output "out"
				@ts output "ts/out"
				Entry struct {
					key uuid {
						@key
						@ts omit
					}
				}
			`, "test.Entry.key is a key and cannot omit ts"),
			Entry("a key field omitted from the wire", `
				@go output "out"
				Entry struct {
					key uuid {
						@key
						@go wire omit
					}
				}
			`, "test.Entry.key is a key and cannot carry @go wire omit"),
			Entry("a key field omitted from an exported file", `
				@go output "out"
				Entry struct {
					key uuid {
						@key
						@go imex omit
					}
				}
			`, "test.Entry.key is a key and cannot carry @go imex omit"),
			Entry("an unknown @go imex value on a field", `
				@go output "out"
				Entry struct {
					value int32 { @go imex body }
				}
			`, "test.Entry.value has a malformed @go imex; the only value on a field"),
			Entry("a bare @go imex on a field", `
				@go output "out"
				Entry struct {
					value int32 { @go imex }
				}
			`, "test.Entry.value has a malformed @go imex; the only value on a field"),
			Entry("a malformed @go imex on a field of a union variant", `
				@go output "out"
				Entry union on type {
					info {
						value int32 { @go imex keep }
					}
				}
			`, "value has a malformed @go imex; the only value on a field"),
			Entry("an unknown @go wire value", `
				@go output "out"
				Entry struct {
					value int32 { @go wire keep }
				}
			`, "test.Entry.value has @go wire keep; the only value is omit"),
			Entry("a field omitted in a language its type does not generate in", `
				@go output "out"
				Entry struct {
					value int32 { @py omit }
				}
			`, "test.Entry.value omits py, but test.Entry does not generate in py"),
			Entry("a key field omitted in pb", `
				@go output "out"
				@pb
				Entry struct {
					key uuid {
						@key
						@pb omit
					}
				}
			`, "test.Entry.key is a key and cannot omit pb"),
			Entry("a field omitted in pb without a pb message", `
				@go output "out"
				Entry struct {
					value int32 { @pb omit }
				}
			`, "test.Entry.value omits pb, but test.Entry does not generate in pb"),
			Entry("an override omitting a language its parent field keeps", `
				@go output "out"
				@ts output "ts/out"
				Parent struct {
					value int32
				}
				Child struct extends Parent {
					value int32 { @ts omit }
				}
			`, "test.Child.value overrides an inherited field and cannot omit ts"),
			Entry("a field omitted in every language its type generates in", `
				@py output "py/out"
				@ts output "ts/out"
				Entry struct {
					key   uuid { @key }
					value int32 {
						@py omit
						@ts omit
					}
				}
			`, "test.Entry.value is omitted in every language test.Entry generates in"),
		)
	})

	Describe("Rule ranges", func() {
		DescribeTable(
			"Should reject rules that no value can satisfy",
			func(source, want string) {
				_, diag := Analyze(source, "test", loader)
				Expect(diag.Ok()).To(BeFalse())
				Expect(diag.String()).To(ContainSubstring(want))
			},
			Entry("a field min above its type's max", `
				Decimal = float64 { @validate max 1 }
				Entry struct {
					value Decimal { @validate min 2 }
				}
			`, "test.Entry.value has rules that no value can satisfy"),
			Entry("a field gt equal to its type's max", `
				Decimal = float64 { @validate max 1 }
				Entry struct {
					value Decimal { @validate gt 1 }
				}
			`, "test.Entry.value has rules that no value can satisfy"),
			Entry("a field min_length above its type's max_length", `
				Name = string { @validate max_length 4 }
				Entry struct {
					value Name { @validate min_length 5 }
				}
			`, "test.Entry.value has rules that no value can satisfy"),
			Entry("a type min above its target's max", `
				Decimal = float64 { @validate max 1 }
				Big = Decimal { @validate min 2 }
			`, "test.Big has rules that no value can satisfy"),
			Entry("an integer min above an integer max past float precision", `
				Entry struct {
					value int64 {
						@validate min 9007199254740993
						@validate max 9007199254740992
					}
				}
			`, "test.Entry.value has rules that no value can satisfy"),
		)

		It("Should report an unsatisfiable type only once", func() {
			_, diag := Analyze(`
				Decimal = float64 { @validate max 1 }
				Big = Decimal { @validate min 2 }
				Bigger = Big
				Entry struct {
					value Big
					other Big { @validate max 0.5 }
				}
			`, "test", loader)
			Expect(diag.Ok()).To(BeFalse())
			Expect(diag.String()).To(ContainSubstring("test.Big has rules"))
			Expect(diag.String()).ToNot(ContainSubstring("test.Bigger"))
			Expect(diag.String()).ToNot(ContainSubstring("test.Entry"))
		})

		DescribeTable(
			"Should reject a length rule on a type that is not a string",
			func(source, want string) {
				_, diag := Analyze(source, "test", loader)
				Expect(diag.Ok()).To(BeFalse())
				Expect(diag.String()).To(ContainSubstring(want))
			},
			Entry("an alias of uuid", `
				Key = uuid { @validate max_length 5 }
			`, "test.Key has a length rule, but its type is not a string"),
			Entry("a distinct number", `
				Count int32 { @validate min_length 1 }
			`, "test.Count has a length rule, but its type is not a string"),
		)

		DescribeTable(
			"Should reject a required rule on a collection that is not a T[] field",
			func(source, want string) {
				_, diag := Analyze(source, "test", loader)
				Expect(diag.Ok()).To(BeFalse())
				Expect(diag.String()).To(ContainSubstring(want))
			},
			Entry("a fixed-size array field", `
				Entry struct {
					values uint8[4] { @validate required }
				}
			`, "test.Entry.values has a required rule, but only a T[] field"),
			Entry("a map field", `
				Entry struct {
					values map<string, int32> { @validate required }
				}
			`, "test.Entry.values has a required rule, but only a T[] field"),
			Entry("a field of an array alias", `
				Names = string[]
				Entry struct {
					names Names { @validate required }
				}
			`, "test.Entry.names has a required rule, but only a T[] field"),
			Entry("an array alias", `
				Names = string[] { @validate required }
			`, "test.Names has a required rule, but only a T[] field"),
			Entry("a list field with a default", `
				Entry struct {
					names string[] = [] { @validate required }
				}
			`, "test.Entry.names has a required rule, but it has a default"),
			Entry("a restated required list with a default", `
				Parent struct {
					names string[] { @validate required }
				}
				Entry struct extends Parent {
					names = ["a"]
				}
			`, "test.Entry.names has a required rule, but it has a default"),
			Entry("a required rule on a restated list with a default", `
				Parent struct {
					names string[] = ["a"]
				}
				Entry struct extends Parent {
					names { @validate required }
				}
			`, "test.Entry.names has a required rule, but it has a default"),
		)

		It("Should accept a required rule on a list field", func() {
			_, diag := Analyze(`
				Entry struct {
					names string[] { @validate required }
					tags string[]? { @validate required }
				}
			`, "test", loader)
			Expect(diag).To(HaveNoDiagnostics())
		})

		It(
			"Should accept a finite rule on a type parameter with a float default",
			func() {
				_, diag := Analyze(`
				Range struct<T extends numeric = float64> {
					lower T { @validate finite }
				}
			`, "test", loader)
				Expect(diag).To(HaveNoDiagnostics())
			},
		)

		DescribeTable(
			"Should reject a restated field that loosens a parent rule",
			func(typ, rule, own string) {
				_, diag := Analyze(`
					Base struct {
						value `+typ+` { `+rule+` }
					}
					Child struct extends Base {
						value `+typ+` { `+own+` }
					}
				`, "test", loader)
				Expect(diag.Ok()).To(BeFalse())
				Expect(diag.String()).To(ContainSubstring(
					"test.Child.value restates the",
				))
			},
			Entry("min", "int32", "@validate min 5", "@validate min 1"),
			Entry("gt", "int32", "@validate gt 5", "@validate gt 1"),
			Entry("max", "int32", "@validate max 5", "@validate max 9"),
			Entry(
				"multiple_of",
				"int32",
				"@validate multiple_of 4",
				"@validate multiple_of 6",
			),
			Entry(
				"min_length",
				"string",
				"@validate min_length 4",
				"@validate min_length 2",
			),
			Entry(
				"max_bytes",
				"string",
				"@validate max_bytes 4",
				"@validate max_bytes 8",
			),
			Entry(
				"pattern",
				"string",
				`@validate pattern "^a$"`,
				`@validate pattern "^b$"`,
			),
		)

		It("Should reject a union variant that loosens a base rule", func() {
			_, diag := Analyze(`
				Base struct {
					name string { @validate max_length 4 }
				}
				Choice union on type extends Base {
					first {
						name string { @validate max_length 8 }
					}
				}
			`, "test", loader)
			Expect(diag.Ok()).To(BeFalse())
			Expect(diag.String()).To(ContainSubstring("max_length rule of its parent"))
		})

		It(
			"Should accept a restated field that tightens or keeps a parent rule",
			func() {
				_, diag := Analyze(`
				Base struct {
					value int32 { @validate min 1 }
					step  int32 { @validate multiple_of 2 }
					name  string { @validate required }
				}
				Child struct extends Base {
					value int32 { @validate min 5 }
					step  int32 { @validate multiple_of 4 }
					name  string { @validate required }
				}
			`, "test", loader)
				Expect(diag).To(HaveNoDiagnostics())
			},
		)

		DescribeTable(
			"Should reject a finite rule on a type that is not a float",
			func(source, want string) {
				_, diag := Analyze(source, "test", loader)
				Expect(diag.Ok()).To(BeFalse())
				Expect(diag.String()).To(ContainSubstring(want))
			},
			Entry("an integer field", `
				Entry struct {
					value int32 { @validate finite }
				}
			`, "test.Entry.value has a finite rule, but its type is not a float"),
			Entry("a string field", `
				Entry struct {
					value string { @validate finite }
				}
			`, "test.Entry.value has a finite rule, but its type is not a float"),
			Entry("a distinct integer", `
				Count int32 { @validate finite }
			`, "test.Count has a finite rule, but its type is not a float"),
			Entry("a type parameter with an integer default", `
				Range struct<T extends numeric = int32> {
					lower T { @validate finite }
				}
			`, "test.Range.lower has a finite rule, but its type is not a float"),
		)

		DescribeTable(
			"Should reject a misplaced non_nil or required rule on a UUID",
			func(source, want string) {
				_, diag := Analyze(source, "test", loader)
				Expect(diag.Ok()).To(BeFalse())
				Expect(diag.String()).To(ContainSubstring(want))
			},
			Entry("non_nil on a string field", `
				Entry struct {
					value string { @validate non_nil }
				}
			`, "test.Entry.value has a non_nil rule, but its type is not a UUID"),
			Entry("non_nil on a UUID type", `
				Key uuid { @validate non_nil }
			`, "test.Key has a non_nil rule, which only a field can have"),
			Entry("required on an optional UUID field", `
				Entry struct {
					owner uuid? { @validate required }
				}
			`, "test.Entry.owner is an optional UUID with a required rule"),
		)

		It("Should accept a non_nil rule on a UUID field", func() {
			_, diag := Analyze(`
				Key uuid
				Entry struct {
					owner uuid? { @validate non_nil }
					key   Key? { @validate non_nil }
				}
			`, "test", loader)
			Expect(diag).To(HaveNoDiagnostics())
		})

		DescribeTable(
			"Should reject a max_bytes rule on a type that is not a string",
			func(source, want string) {
				_, diag := Analyze(source, "test", loader)
				Expect(diag.Ok()).To(BeFalse())
				Expect(diag.String()).To(ContainSubstring(want))
			},
			Entry("an integer field", `
				Entry struct {
					value int32 { @validate max_bytes 4 }
				}
			`, "test.Entry.value has a max_bytes rule, but its type is not a string"),
			Entry("a list of strings", `
				Entry struct {
					values string[] { @validate max_bytes 4 }
				}
			`, "test.Entry.values has a max_bytes rule, but its type is not a string"),
			Entry("a distinct integer", `
				Count int32 { @validate max_bytes 4 }
			`, "test.Count has a max_bytes rule, but its type is not a string"),
		)

		It("Should accept a max_bytes rule on a string", func() {
			_, diag := Analyze(`
				Name string { @validate max_bytes 8 }
				Entry struct {
					node string { @validate max_bytes 4096 }
					name Name
				}
			`, "test", loader)
			Expect(diag).To(HaveNoDiagnostics())
		})

		DescribeTable(
			"Should reject a unique rule that cannot apply",
			func(source, want string) {
				_, diag := Analyze(source, "test", loader)
				Expect(diag.Ok()).To(BeFalse())
				Expect(diag.String()).To(ContainSubstring(want))
			},
			Entry("on a type", `
				Names string[] { @validate unique name }
			`, "test.Names has a unique rule, but only a T[] field can have one"),
			Entry("on a field that is not a list", `
				Item struct { channel uint32 }
				Entry struct {
					item Item { @validate unique channel }
				}
			`, "test.Entry.item has a unique rule, but only a T[] field can have one"),
			Entry("on a list of strings", `
				Entry struct {
					names string[] { @validate unique name }
				}
			`, "test.Entry.names has a unique rule, but its items are not structs"),
			Entry("with an unknown key", `
				Item struct { channel uint32 }
				Entry struct {
					items Item[] { @validate unique index }
				}
			`, "test.Entry.items has a unique rule, but test.Item has no field index"),
			Entry("with an unknown second key", `
				Item struct { channel uint32 }
				Entry struct {
					items Item[] {
						@validate unique channel
						@validate unique key
					}
				}
			`, "test.Entry.items has a unique rule, but test.Item has no field key"),
			Entry("with a key path", `
				Item struct { channel uint32 }
				Entry struct {
					items Item[] { @validate unique item.channel }
				}
			`, "test.Entry.items has a unique rule, but its key must name one field"),
			Entry("with an optional key", `
				Item struct { channel uint32? }
				Entry struct {
					items Item[] { @validate unique channel }
				}
			`, "its key channel is not a required scalar field"),
			Entry("with a list key", `
				Item struct { channels uint32[] }
				Entry struct {
					items Item[] { @validate unique channels }
				}
			`, "its key channels is not a required scalar field"),
		)

		DescribeTable(
			"Should accept a portable pattern",
			func(pattern string) {
				_, diag := Analyze(`
					Device struct {
						host string { @validate pattern "`+pattern+`" }
					}
				`, "test", loader)
				Expect(diag).To(HaveNoDiagnostics())
			},
			Entry("with a non-capturing group", `^(?:[a-z0-9-]+[.])*[a-z]+$`),
			Entry("with an escaped parenthesis before a ?", `^\\(?[0-9]{3}\\)?$`),
			Entry("with (? in a class", `^[(?]+$`),
			Entry("with an escaped backslash before d", `^\\\\d$`),
			Entry("with counted repeats", `^[a-z]{2}[0-9]{1,}[a-f]{1,4}$`),
			Entry("with braces in a class", `^[{}a-z]+$`),
			Entry("with an escaped brace", `^\\{[a-z]+\\}$`),
		)

		It("Should accept a portable pattern on an action payload field", func() {
			_, diag := Analyze(`
				Device struct {
					key uint32
					action Rename {
						host string { @validate pattern "^[a-z0-9-]+$" }
					}
				}
			`, "test", loader)
			Expect(diag).To(HaveNoDiagnostics())
		})

		It("Should accept a unique rule on a scalar field of the items", func() {
			_, diag := Analyze(`
				Mode enum { a = "a" }
				Item struct {
					channel uint32
					node string
					mode Mode
				}
				Entry struct {
					by_channel Item[] { @validate unique channel }
					by_node Item[]? { @validate unique node }
					by_mode Item[] { @validate unique mode }
				}
			`, "test", loader)
			Expect(diag).To(HaveNoDiagnostics())
		})

		DescribeTable(
			"Should reject an lt rule",
			func(source, want string) {
				_, diag := Analyze(source, "test", loader)
				Expect(diag.Ok()).To(BeFalse())
				Expect(diag.String()).To(ContainSubstring(want))
			},
			Entry("on a type", `
				Count int32 { @go validate lt max }
			`, "test.Count has a @go validate rule, but only a struct field can have one"),
			Entry("on a struct", `
				Range struct {
					min float64
					max float64

					@go validate lt max
				}
			`, "test.Range has a @go validate rule, but only a struct field can have one"),
			Entry("with a pattern in C++", `
				Device struct {
					name string { @cpp validate pattern "^a$" }
				}
			`, "name has a @cpp validate rule, but only lt <field> is supported"),
			Entry("for C++ naming a field the struct does not have", `
				Range struct {
					min float64 { @cpp validate lt max }
				}
			`, "test.Range.min is less than max, but test.Range has no field max"),
			Entry("naming a field the struct does not have", `
				Range struct {
					min float64 { @go validate lt max }
				}
			`, "test.Range.min is less than max, but test.Range has no field max"),
			Entry("on a string", `
				Range struct {
					min string { @go validate lt max }
					max string
				}
			`, "test.Range.min is less than max, but both must be required numbers"),
			Entry("naming an optional field", `
				Range struct {
					min float64 { @go validate lt max }
					max float64?
				}
			`, "test.Range.min is less than max, but both must be required numbers"),
			Entry("in a generic struct", `
				Range struct<T> {
					min float64 { @go validate lt max }
					max float64
					value T
				}
			`, "test.Range.min has an lt rule, but test.Range is generic"),
			Entry("inherited by a generic struct", `
				Range struct {
					min float64 { @go validate lt max }
					max float64
				}
				Holder struct<T> extends Range {
					value T
				}
			`, "test.Holder.min has an lt rule, but test.Holder is generic"),
			Entry("comparing two number types", `
				Range struct {
					min int32 { @go validate lt max }
					max float64
				}
			`, "test.Range.min is less than max, but the two have different types"),
			Entry("comparing a distinct type with its base", `
				Key uint32
				Range struct {
					min Key { @go validate lt max }
					max uint32
				}
			`, "test.Range.min is less than max, but the two have different types"),
			Entry("comparing a field with itself", `
				Range struct {
					min float64 { @go validate lt min }
				}
			`, "test.Range.min is less than min, but a field cannot be less than itself"),
			Entry("in a child that omits the compared field", `
				Range struct {
					min float64 { @go validate lt max }
					max float64
				}
				Holder struct extends Range {
					-max
				}
			`, "test.Holder.min is less than max, but test.Holder has no field max"),
			Entry("in a child that retypes the compared field", `
				Range struct {
					min float64 { @go validate lt max }
					max float64
				}
				Holder struct extends Range {
					max int32
				}
			`, "test.Holder.min is less than max, but the two have different types"),
			Entry("in a variant that omits the compared field", `
				Range struct {
					min float64 { @go validate lt max }
					max float64
				}
				Shape union on kind {
					ranged extends Range {
						-max
					}
				}
			`, "min is less than max, but"),
			Entry("that is not lt", `
				Range struct {
					min float64 { @go validate max 3 }
				}
			`, "test.Range.min has a @go validate rule, but only lt <field> and"),
			Entry("with a portable pattern that is not a regex", `
				Device struct {
					name string { @validate pattern "^(a$" }
				}
			`, "test.Device.name has a pattern rule that is not valid"),
			Entry("with both a portable and a Go pattern", `
				Device struct {
					name string {
						@validate pattern "^a$"
						@go validate pattern "^b$"
					}
				}
			`, "test.Device.name has both a @validate and a @go validate pattern rule"),
			Entry("with a Go pattern that hides the pattern of its type", `
				Host = string { @validate pattern "^h" }
				Device struct {
					host Host { @go validate pattern "^x" }
				}
			`, "test.Device.host has both a @validate and a @go validate pattern rule"),
			Entry("with a portable pattern that its type's Go pattern hides", `
				Pointer = string { @go validate pattern "^/" }
				Device struct {
					pointer Pointer { @validate pattern "^/a$" }
				}
			`, "test.Device.pointer has both a @validate and a @go validate pattern rule"),
			Entry("with a portable pattern on a type whose base sets a Go one", `
				Pointer = string { @go validate pattern "^/" }
				Strict = Pointer { @validate pattern "^/a$" }
			`, "test.Strict has both a @validate and a @go validate pattern rule"),
			Entry("with a Go pattern on a type whose base sets a portable one", `
				Host = string { @validate pattern "^h" }
				Strict = Host { @go validate pattern "^x" }
			`, "test.Strict has both a @validate and a @go validate pattern rule"),
			Entry("with a Go pattern on a type whose base sets one", `
				Pointer = string { @go validate pattern "^/" }
				Strict = Pointer { @go validate pattern "^/a" }
			`, "test.Strict has a pattern rule, but its type already sets one"),
			Entry("with a portable pattern in RE2-only syntax", `
				Device struct {
					name string { @validate pattern "(?i)^a$" }
				}
			`, "test.Device.name has a pattern rule with (?i, which Go, JavaScript"),
			Entry("with a portable pattern with a dot", `
				Device struct {
					name string { @validate pattern "^a.b$" }
				}
			`, "test.Device.name has a pattern rule with ., which Go, JavaScript"),
			Entry("with a portable pattern with a negated class", `
				Device struct {
					name string { @validate pattern "^[^/]+$" }
				}
			`, "test.Device.name has a pattern rule with [^, which Go, JavaScript"),
			Entry("with a portable pattern with non-ASCII text", `
				Device struct {
					name string { @validate pattern "^é+$" }
				}
			`, "test.Device.name has a pattern rule with é, which Go, JavaScript"),
			Entry("with a portable pattern with a negated class in an action", `
				Device struct {
					key uint32
					action Rename {
						name string { @validate pattern "^[^/]+$" }
					}
				}
			`, "test.Device.Rename.name has a pattern rule with [^, which Go"),
			Entry(
				"with a portable pattern with a Unicode class in an action with a base",
				`
				Named struct {
					name string
				}
				Device struct {
					key uint32
					action Rename extends Named {
						label string { @validate pattern "^\\p{L}+$" }
					}
				}
			`,
				"test.Device.Rename.label has a pattern rule with \\p, which Go",
			),
			Entry("with a portable pattern with non-ASCII text in a union action", `
				Shape union on kind {
					a {}
					action Rename {
						name string { @validate pattern "^é+$" }
					}
				}
			`, "test.Shape.Rename.name has a pattern rule with é, which Go"),
			Entry("with a portable pattern with a POSIX class", `
				Device struct {
					name string { @validate pattern "^[[:alpha:]]+$" }
				}
			`, "test.Device.name has a pattern rule with [:, which Go, JavaScript"),
			Entry("with a portable pattern with a collating element", `
				Device struct {
					name string { @validate pattern "^[[.a-z]+$" }
				}
			`, "test.Device.name has a pattern rule with [., which Go, JavaScript"),
			Entry("with a portable pattern with an equivalence class", `
				Device struct {
					name string { @validate pattern "^[[=a=]]+$" }
				}
			`, "test.Device.name has a pattern rule with [=, which Go, JavaScript"),
			Entry("with a portable pattern with a Unicode class in a class", `
				Device struct {
					name string { @validate pattern "^[a\\s]+$" }
				}
			`, "test.Device.name has a pattern rule with \\s, which Go, JavaScript"),
			Entry("with a portable pattern with a named group", `
				Device struct {
					name string { @validate pattern "^(?P<n>a)$" }
				}
			`, "test.Device.name has a pattern rule with (?P, which Go, JavaScript"),
			Entry("with a portable pattern with a Unicode class", `
				Device struct {
					name string { @validate pattern "^\\d+$" }
				}
			`, "test.Device.name has a pattern rule with \\d, which Go, JavaScript"),
			Entry("with a portable pattern with a literal brace", `
				Device struct {
					name string { @validate pattern "^{[a-z]+}$" }
				}
			`, "test.Device.name has a pattern rule with {, which Go, JavaScript"),
			Entry("with a portable pattern with a repeat with no lower bound", `
				Device struct {
					name string { @validate pattern "^a{,3}$" }
				}
			`, "test.Device.name has a pattern rule with {, which Go, JavaScript"),
			Entry("with a portable pattern with a lone closing brace", `
				Device struct {
					name string { @validate pattern "^a{2}}$" }
				}
			`, "test.Device.name has a pattern rule with }, which Go, JavaScript"),
			Entry("with a portable pattern with a bell escape", `
				Device struct {
					name string { @validate pattern "^\\a$" }
				}
			`, "test.Device.name has a pattern rule with \\a, which Go, JavaScript"),
			Entry("with a portable pattern with a word-boundary escape", `
				Device struct {
					name string { @validate pattern "^\\<[a-z]+$" }
				}
			`, "test.Device.name has a pattern rule with \\<, which Go, JavaScript"),
			Entry("with a portable pattern with a hex escape", `
				Device struct {
					name string { @validate pattern "^[a-z\\xE0-\\xFF]+$" }
				}
			`, "test.Device.name has a pattern rule with \\x, which Go, JavaScript"),
			Entry("with a portable pattern with an octal escape", `
				Device struct {
					name string { @validate pattern "^\\351$" }
				}
			`, "test.Device.name has a pattern rule with \\3, which Go, JavaScript"),
			Entry("with a portable pattern with an escaped dash outside a class", `
				Device struct {
					name string { @validate pattern "^a\\-b$" }
				}
			`, "test.Device.name has a pattern rule with \\-, which Go, JavaScript"),
			Entry("with a portable pattern with an escaped hash", `
				Device struct {
					name string { @validate pattern "^\\#$" }
				}
			`, "test.Device.name has a pattern rule with \\#, which Go, JavaScript"),
			Entry("with a portable pattern with a lone closing bracket", `
				Device struct {
					name string { @validate pattern "^a]$" }
				}
			`, "test.Device.name has a pattern rule with ], which Go, JavaScript"),
			Entry("with a portable pattern with a class in a class", `
				Device struct {
					name string { @validate pattern "^[a[b]]$" }
				}
			`, "test.Device.name has a pattern rule with [, which Go, JavaScript"),
			Entry("with a portable pattern with a class intersection", `
				Device struct {
					name string { @validate pattern "^[a&&b]$" }
				}
			`, "test.Device.name has a pattern rule with &&, which Go, JavaScript"),
			Entry("with a portable pattern with a class difference", `
				Device struct {
					name string { @validate pattern "^[!--]$" }
				}
			`, "test.Device.name has a pattern rule with --, which Go, JavaScript"),
			Entry("with a portable pattern with a symmetric class difference", `
				Device struct {
					name string { @validate pattern "^[a~~b]$" }
				}
			`, "test.Device.name has a pattern rule with ~~, which Go, JavaScript"),
			Entry("with a portable pattern with a repeated anchor", `
				Device struct {
					name string { @validate pattern "^*a$" }
				}
			`, "test.Device.name has a pattern rule with *, which Go, JavaScript"),
			Entry("with a portable pattern on a number", `
				Range struct {
					min float64 { @validate pattern "^a$" }
				}
			`, "test.Range.min has a pattern rule, but only a string can"),
			Entry("with a portable pattern on a uuid", `
				Device struct {
					key uuid { @validate pattern "^a$" }
				}
			`, "test.Device.key has a pattern rule, but only a string can"),
			Entry("with an empty portable pattern", `
				Device struct {
					name string { @validate pattern "" }
				}
			`, "test.Device.name has a pattern rule, but it takes a"),
			Entry("with a portable pattern that is not a string", `
				Device struct {
					name string { @validate pattern foo }
				}
			`, "test.Device.name has a pattern rule, but it takes a"),
			Entry("with a portable pattern on a number alias", `
				Count = int32 { @validate pattern "^1" }
			`, "test.Count has a pattern rule, but only a string can"),
			Entry("with a pattern on a number", `
				Range struct {
					min float64 { @go validate pattern "^a$" }
				}
			`, "test.Range.min has a pattern rule, but only a string can"),
			Entry("with a pattern that is not a regex", `
				Device struct {
					name string { @go validate pattern "^(a$" }
				}
			`, "test.Device.name has a pattern rule that is not valid"),
			Entry("with a pattern that is not a string", `
				Device struct {
					name string { @go validate pattern foo }
				}
			`, "test.Device.name has a pattern rule, but it takes a"),
			Entry("with an empty pattern", `
				Device struct {
					name string { @go validate pattern "" }
				}
			`, "test.Device.name has a pattern rule, but it takes a"),
			Entry("with a message that is not a string", `
				Device struct {
					name string { @go validate pattern "^a$" 5 }
				}
			`, "test.Device.name has a pattern rule, but it takes a"),
			Entry("with a pattern in a generic struct", `
				Device struct<T> {
					name string { @go validate pattern "^a$" }
					value T
				}
			`, "test.Device.name has a pattern rule, but test.Device is generic"),
			Entry("with a pattern from its list item type in a generic struct", `
				Name = string { @go validate pattern "^a$" }
				Device struct<T> {
					names Name[]
					value T
				}
			`, "test.Device.names has a pattern rule from its type, but test.Device is generic"),
			Entry("with a pattern from its map value type in a generic struct", `
				Name = string { @go validate pattern "^a$" }
				Device struct<T> {
					names map<string, Name>
					value T
				}
			`, "test.Device.names has a pattern rule from its type, but test.Device is generic"),
			Entry("with a pattern from its type in a generic struct", `
				Name = string { @go validate pattern "^a$" }
				Device struct<T> {
					name Name
					value T
				}
			`, "test.Device.name has a pattern rule from its type, but test.Device is"),
		)

		DescribeTable(
			"Should accept an lt rule",
			func(source string) {
				_, diag := Analyze(source, "test", loader)
				Expect(diag).To(HaveNoDiagnostics())
			},
			Entry("naming a field of the struct", `
				Range struct {
					min float64 { @go validate lt max "min must be below max" }
					max float64
				}
			`),
			Entry("with a pattern on a string", `
				Device struct {
					name string { @go validate pattern "^$|^[a-z]+$" "lowercase only" }
				}
			`),
			Entry("naming an inherited field", `
				Upper struct {
					max int32
				}
				Range struct extends Upper {
					min int32 { @go validate lt max }
				}
			`),
			Entry("comparing aliases of one type", `
				Bound = float64
				Range struct {
					min Bound { @go validate lt max }
					max float64
				}
			`),
			Entry("in a generic struct whose type parameters have defaults", `
				Range struct<T extends numeric = float64> {
					lower T { @go validate lt upper }
					upper T
				}
			`),
			Entry("for each language", `
				Range struct {
					min float64 {
						@ts validate lt max
						@py validate lt max
						@cpp validate lt max
					}
					max float64
				}
			`),
		)

		DescribeTable(
			"Should accept a finite rule on a float",
			func(source string) {
				_, diag := Analyze(source, "test", loader)
				Expect(diag).To(HaveNoDiagnostics())
			},
			Entry("a float32 field", `
				Entry struct {
					value float32 { @validate finite }
				}
			`),
			Entry("a field of a distinct float", `
				Rate float64
				Entry struct {
					value Rate { @validate finite }
				}
			`),
			Entry("an alias of a float", `
				Decimal = float64 { @validate finite }
			`),
		)

		DescribeTable(
			"Should accept rules that a value can satisfy",
			func(source string) {
				_, diag := Analyze(source, "test", loader)
				Expect(diag).To(HaveNoDiagnostics())
			},
			Entry("a field min equal to its type's max", `
				Decimal = float64 { @validate max 1 }
				Entry struct {
					value Decimal { @validate min 1 }
				}
			`),
			Entry("a field min_length equal to its type's max_length", `
				Name = string { @validate max_length 4 }
				Entry struct {
					value Name { @validate min_length 4 }
				}
			`),
			Entry("a length rule on a string alias", `
				Name = string { @validate max_length 4 }
			`),
			Entry("an integer gt below an integer max past float precision", `
				Entry struct {
					value int64 {
						@validate gt 9223372036854775806
						@validate max 9223372036854775807
					}
				}
			`),
		)
	})

	Describe("Pattern rules", func() {
		DescribeTable(
			"Should reject a second pattern on a value",
			func(source, want string) {
				_, diag := Analyze(source, "test", loader)
				Expect(diag.Ok()).To(BeFalse())
				Expect(diag.String()).To(ContainSubstring(want))
			},
			Entry("on a field whose type sets one", `
				Name = string { @validate pattern "^[a-z]+$" }
				Entry struct {
					value Name { @validate pattern "^[a-c]+$" }
				}
			`, "test.Entry.value has a pattern rule, but its type already sets one"),
			Entry("on an override of an inherited field whose type sets one", `
				Name = string { @validate pattern "^[a-z]+$" }
				Parent struct {
					value Name
				}
				Entry struct extends Parent {
					value { @validate pattern "^[a-c]+$" }
				}
			`, "test.Entry.value has a pattern rule, but its type already sets one"),
			Entry("on a field inherited from a generic parent", `
				Name = string { @validate pattern "^[a-z]+$" }
				Parent struct<T> {
					value T { @validate pattern "^a" }
				}
				Entry struct extends Parent<Name> {}
			`, "test.Entry.value has a pattern rule, but its type already sets one"),
			Entry("on a type whose target sets one", `
				Name = string { @validate pattern "^[a-z]+$" }
				Short = Name { @validate pattern "^[a-c]+$" }
			`, "test.Short has a pattern rule, but its type already sets one"),
			Entry("on a field whose type sets a Go one", `
				Pointer = string { @go validate pattern "^/" }
				Entry struct {
					value Pointer { @go validate pattern "^/a" }
				}
			`, "test.Entry.value has a pattern rule, but its type already sets one"),
			Entry("on a type whose target sets a Go one", `
				Pointer = string { @go validate pattern "^/" }
				Short Pointer { @go validate pattern "^/a" }
			`, "test.Short has a pattern rule, but its type already sets one"),
			Entry("on a Go type that is not a string", `
				Count = int32 { @go validate pattern "^1" }
			`, "test.Count has a pattern rule, but only a string can"),
			Entry("on a Go type with a regex that is not valid", `
				Pointer = string { @go validate pattern "^(a" }
			`, "test.Pointer has a pattern rule that is not valid"),
		)

		It("Should report an inherited pattern conflict once", func() {
			_, diag := Analyze(`
				Name = string { @validate pattern "^[a-z]+$" }
				Parent struct {
					value Name { @validate pattern "^a" }
				}
				Entry struct extends Parent {}
			`, "test", loader)
			Expect(diag.Ok()).To(BeFalse())
			Expect(
				diag.String(),
			).To(ContainSubstring("test.Parent.value has a pattern rule"))
			Expect(diag.String()).ToNot(ContainSubstring("test.Entry.value"))
		})

		DescribeTable(
			"Should accept one pattern on a value",
			func(source string) {
				_, diag := Analyze(source, "test", loader)
				Expect(diag).To(HaveNoDiagnostics())
			},
			Entry("on a field whose type sets none", `
				Name = string
				Entry struct {
					value Name { @validate pattern "^[a-c]+$" }
				}
			`),
			Entry("on a type that a field uses", `
				Name = string { @validate pattern "^[a-z]+$" }
				Entry struct {
					value Name { @validate max_length 8 }
				}
			`),
			Entry("on an alias that a field uses for Go", `
				Pointer = string { @go validate pattern "^/" "starts with /" }
				Entry struct {
					value Pointer
				}
			`),
			Entry("on a distinct type that a field uses for Go", `
				Pointer string { @go validate pattern "^/" }
				Entry struct {
					value Pointer?
				}
			`),
		)

		for _, lang := range []string{"ts", "py"} {
			DescribeTable(
				"Should accept a @"+lang+" pattern",
				func(source string) {
					_, diag := Analyze(
						strings.ReplaceAll(source, "LANG", lang),
						"test",
						loader,
					)
					Expect(diag).To(HaveNoDiagnostics())
				},
				Entry("with Unicode classes and a format character", `
					User struct {
						username string {
							@LANG validate pattern "^(?:[^\\p{Z}\\p{Cc}\\p{Cf}\\p{Co}]|[\u200C\u200D])+$" "no spaces"
						}
					}
				`),
				Entry("with a negated Unicode class", `
					User struct { name string { @LANG validate pattern "^\\P{Lu}+$" } }
				`),
				Entry("with non-ASCII text and a negated class", `
					User struct { name string { @LANG validate pattern "^é[^/]*$" } }
				`),
				Entry("with lazy repeats and escapes", `
					User struct {
						name string {
							@LANG validate pattern "^\\(a+?[a-z\\-]{2,8}?\\)$"
						}
					}
				`),
				Entry("on an alias that a field uses", `
					Name = string { @LANG validate pattern "^\\p{L}+$" }
					User struct { name Name }
				`),
				Entry("with a dash at either end of a class with class escapes", `
					User struct {
						name string {
							@LANG validate pattern "^[-\\p{L}][\\p{L}\\p{N}_-]*$"
						}
					}
				`),
			)

			DescribeTable(
				"Should reject a @"+lang+" pattern",
				func(pattern, want string) {
					_, diag := Analyze(`
						User struct {
							name string { @`+lang+` validate pattern "`+pattern+`" }
						}
					`, "test", loader)
					Expect(diag.Ok()).To(BeFalse())
					Expect(diag.String()).To(ContainSubstring(
						"test.User.name has a pattern rule with " + want +
							", which Go, JavaScript, and Rust",
					))
				},
				Entry("with a dot", `^a.b$`, "."),
				Entry("with a digit class", `^\\d+$`, `\d`),
				Entry("with a space class", `^[a\\s]+$`, `\s`),
				Entry("with a hex escape", `^\\x{200C}$`, `\x`),
				Entry("with a punctuation escape", `^\\#$`, `\#`),
				Entry("with a dash escape outside a class", `^a\\-b$`, `\-`),
				Entry("with a property without braces", `^\\pL$`, `\p`),
				Entry("with a script property", `^\\p{Greek}$`, `\p`),
				Entry("with the C category", `^\\p{C}$`, `\p`),
				Entry("with a class in a class", `^[a[b]]$`, "["),
				Entry("with a POSIX class", `^[[:alpha:]]$`, "[:"),
				Entry("with a class intersection", `^[a&&b]$`, "&&"),
				Entry("with a class difference", `^[!--]$`, "--"),
				Entry("with a symmetric class difference", `^[a~~b]$`, "~~"),
				Entry("with a flag", `(?i)^a$`, "(?i"),
				Entry("with a repeated anchor", `^*a$`, "*"),
				Entry("with a lone closing bracket", `^a]$`, "]"),
				Entry("with a negated empty class", `^[^]a]$`, "[^]"),
				Entry("with a repeat with no lower bound", `^a{,3}$`, "{"),
				Entry("with a dash after a class escape", `^[\\p{L}-z]$`, "-z]"),
				Entry("with a dash between class escapes", `^[\\p{L}-\\p{N}]$`, `-\p`),
			)
		}

		DescribeTable(
			"Should reject a conflicting @ts or @py pattern",
			func(source, want string) {
				_, diag := Analyze(source, "test", loader)
				Expect(diag.Ok()).To(BeFalse())
				Expect(diag.String()).To(ContainSubstring(want))
			},
			Entry("with a portable pattern on the same field", `
				User struct {
					name string {
						@validate pattern "^a$"
						@ts validate pattern "^b$"
					}
				}
			`, "test.User.name has both a @validate and a @ts validate pattern rule"),
			Entry("with a portable pattern on its type", `
				Name = string { @validate pattern "^a$" }
				User struct { name Name { @py validate pattern "^b$" } }
			`, "test.User.name has both a @validate and a @py validate pattern rule"),
			Entry("with a pattern of the same language on its type", `
				Name = string { @py validate pattern "^a" }
				User struct { name Name { @py validate pattern "^ab" } }
			`, "test.User.name has a pattern rule, but its type already sets one"),
			Entry("on a number", `
				User struct { age int32 { @ts validate pattern "^1" } }
			`, "test.User.age has a pattern rule, but only a string can"),
			Entry("on a hand-written TypeScript type", `
				Name string {
					@ts hand
					@ts include "out/name"
					@ts validate pattern "^a"
				}
			`, "test.Name has a @ts pattern rule, but its schema is hand-written"),
			Entry("on a field of a hand-written TypeScript type", `
				Name string {
					@ts hand
					@ts include "out/name"
				}
				User struct { name Name { @ts validate pattern "^a" } }
			`, "test.User.name has a @ts pattern rule, but its schema is hand-written"),
			Entry("in a generic struct", `
				User struct<T> {
					name string { @py validate pattern "^a$" }
					value T
				}
			`, "test.User.name has a pattern rule, but test.User is generic"),
		)

		It("Should accept a pattern for each language on one field", func() {
			_, diag := Analyze(`
				User struct {
					name string {
						@go validate pattern "^[^\\p{Z}]+$"
						@ts validate pattern "^[^\\p{Z}]+$"
						@py validate pattern "^[^\\p{Z}]+$"
					}
				}
			`, "test", loader)
			Expect(diag).To(HaveNoDiagnostics())
		})

		Describe("References", func() {
			typePattern := func(table *resolution.Table, name string) string {
				return *validation.TypeRules(
					[]resolution.Type{table.MustGet(name)},
				).Pattern
			}

			It(
				"Should expand a reference into the unanchored pattern as a group",
				func() {
					table, diag := Analyze(`
					Digit = string { @validate pattern "^[0-9]$" }
					Code = string { @validate pattern "^{Digit}{2,3}$" }
				`, "test", loader)
					Expect(diag).To(HaveNoDiagnostics())
					Expect(
						typePattern(table, "test.Code"),
					).To(Equal("^(?:[0-9]){2,3}$"))
				},
			)

			It("Should expand a reference declared later in the file", func() {
				table, diag := Analyze(`
					Host = string { @validate pattern "^([a-z]+|{IP})$" }
					IP = string { @validate pattern "^[0-9.]+$" }
				`, "test", loader)
				Expect(diag).To(HaveNoDiagnostics())
				Expect(typePattern(table, "test.Host")).To(
					Equal("^([a-z]+|(?:[0-9.]+))$"),
				)
			})

			It("Should expand references through other references", func() {
				table, diag := Analyze(`
					A = string { @validate pattern "^a$" }
					B = string { @validate pattern "^{A}b$" }
					C = string { @validate pattern "^{B}c$" }
				`, "test", loader)
				Expect(diag).To(HaveNoDiagnostics())
				Expect(typePattern(table, "test.C")).To(Equal("^(?:(?:a)b)c$"))
			})

			It("Should take the pattern of an alias target", func() {
				table, diag := Analyze(`
					Lower = string { @validate pattern "^[a-z]+$" }
					Name = Lower { @validate max_length 8 }
					Pair = string { @validate pattern "^{Name}={Name}$" }
				`, "test", loader)
				Expect(diag).To(HaveNoDiagnostics())
				Expect(typePattern(table, "test.Pair")).To(
					Equal("^(?:[a-z]+)=(?:[a-z]+)$"),
				)
			})

			It("Should expand references in field and @go pattern rules", func() {
				table, diag := Analyze(`
					Lower = string { @validate pattern "^[a-z]+$" }
					Entry struct {
						a string { @validate pattern "^{Lower}!$" }
						b string { @go validate pattern "^{Lower}?$" }
					}
				`, "test", loader)
				Expect(diag).To(HaveNoDiagnostics())
				form, ok := table.MustGet("test.Entry").Form.(resolution.StructForm)
				Expect(ok).To(BeTrue())
				fields := form.Fields
				Expect(*validation.Parse(
					findField(fields, "a").Domains["validate"],
				).Pattern).To(Equal("^(?:[a-z]+)!$"))
				Expect(
					validation.Matches(findField(fields, "b").Domains, "go").Pattern,
				).
					To(Equal("^(?:[a-z]+)?$"))
			})

			It("Should expand references in action field pattern rules", func() {
				table, diag := Analyze(`
					Lower = string { @validate pattern "^[a-z]+$" }
					Entry struct {
						key uuid @key
						action Rename {
							name string { @validate pattern "^{Lower}!$" }
						}
					}
				`, "test", loader)
				Expect(diag).To(HaveNoDiagnostics())
				form, ok := table.MustGet("test.Entry").Form.(resolution.StructForm)
				Expect(ok).To(BeTrue())
				Expect(*validation.Parse(
					findField(form.Actions[0].Fields, "name").Domains["validate"],
				).Pattern).To(Equal("^(?:[a-z]+)!$"))
			})

			It("Should keep repeats, escaped braces, and an escaped final $", func() {
				table, diag := Analyze(`
					Cost = string { @validate pattern "^[0-9]+\\$$" }
					Entry = string { @validate pattern "^\\{x\\}{Cost}{1,2}$" }
				`, "test", loader)
				Expect(diag).To(HaveNoDiagnostics())
				Expect(typePattern(table, "test.Entry")).To(
					Equal(`^\{x\}(?:[0-9]+\$){1,2}$`),
				)
			})

			It("Should not expand escapes with braces or character classes", func() {
				table, diag := Analyze(`
					A = string { @validate pattern "^a$" }
					Entry struct {
						value string { @go validate pattern "^\\p{Greek}[{A}]\\d{A}$" }
					}
				`, "test", loader)
				Expect(diag).To(HaveNoDiagnostics())
				form, ok := table.MustGet("test.Entry").Form.(resolution.StructForm)
				Expect(ok).To(BeTrue())
				Expect(validation.Matches(form.Fields[0].Domains, "go").Pattern).
					To(Equal(`^\p{Greek}[{A}]\d(?:a)$`))
			})

			DescribeTable(
				"Should reject a reference to a pattern that is not one anchored match",
				func(pattern string) {
					_, diag := Analyze(`
						A = string { @validate pattern "`+pattern+`" }
						B = string { @validate pattern "^x{A}$" }
					`, "test", loader)
					Expect(diag.Ok()).To(BeFalse())
					Expect(diag.String()).To(ContainSubstring(
						"test.B has a pattern that references A, " +
							"whose pattern is not one ^...$ match",
					))
				},
				Entry("anchored at the start only", "^a"),
				Entry("not anchored", "a"),
				Entry("anchored per branch", "^$|^a$"),
				Entry("a top-level alternation", "^a|b$"),
			)

			DescribeTable(
				"Should reject a reference that does not name a pattern in the file",
				func(source, want string) {
					_, diag := Analyze(source, "test", loader)
					Expect(diag.Ok()).To(BeFalse())
					Expect(diag.String()).To(ContainSubstring(want))
				},
				Entry("an undeclared name", `
					Code = string { @validate pattern "^{Digit}$" }
				`, "test.Code has a pattern that references Digit, "+
					"which this file does not declare"),
				Entry("a type with no pattern", `
					Digit = string { @validate max_length 1 }
					Code = string { @validate pattern "^{Digit}$" }
				`, "test.Code has a pattern that references Digit, which has no pattern"),
				Entry("a cycle", `
					A = string { @validate pattern "^{B}$" }
					B = string { @validate pattern "^{A}$" }
				`, "has a pattern that references itself"),
			)
		})
	})

	Describe("Length rules", func() {
		DescribeTable(
			"Should reject a length rule that a list cannot have",
			func(field, want string) {
				_, diag := Analyze(
					"Entry struct {\n"+field+"\n}", "test", loader,
				)
				Expect(diag.Ok()).To(BeFalse())
				Expect(diag.String()).To(ContainSubstring(want))
			},
			Entry("a max_length", `value string[] { @validate max_length 64 }`,
				"test.Entry.value has a max_length rule, which a list cannot have"),
			Entry("a min_length below 1", `value float64[] { @validate min_length 0 }`,
				"test.Entry.value has a min_length rule below 1"),
			Entry("a min_length with a default",
				`value float64[] = [] { @validate min_length 2 }`,
				"test.Entry.value has a min_length rule and a default"),
		)

		It("Should accept a min_length rule on a list", func() {
			table, diag := Analyze(`
				Entry struct {
					value bytes[] { @validate min_length 2 }
				}
			`, "test", loader)
			Expect(diag).To(HaveNoDiagnostics())
			entry := MustBeOK(table.Get("test.Entry"))
			form := resolution.MustForm[resolution.StructForm](entry)
			field := MustBeOK(form.Field("value"))
			Expect(validation.NonEmpty(field)).To(BeTrue())
		})

		DescribeTable(
			"Should reject an increasing rule that cannot apply",
			func(source, want string) {
				_, diag := Analyze(source, "test", loader)
				Expect(diag.Ok()).To(BeFalse())
				Expect(diag.String()).To(ContainSubstring(want))
			},
			Entry("on a field that is not a list", `
				Entry struct { value float64 { @validate increasing } }
			`, "test.Entry.value has an increasing rule, but only a T[] field"),
			Entry("on a list of strings", `
				Entry struct { names string[] { @validate increasing } }
			`, "its items are not numbers, so it must name a field of the item"),
			Entry("with an unknown key", `
				Point struct { x float64 }
				Entry struct { points Point[] { @validate increasing y } }
			`, "test.Point has no field y"),
			Entry("with a key that is not a number", `
				Point struct { name string }
				Entry struct { points Point[] { @validate increasing name } }
			`, "its key name is not a required number field"),
			Entry("with an optional key", `
				Point struct { x float64? }
				Entry struct { points Point[] { @validate increasing x } }
			`, "its key x is not a required number field"),
			Entry("with a key that TypeScript hand-writes", `
				Stamp int64 { @ts hand }
				Point struct { at Stamp }
				Entry struct { points Point[] { @validate increasing at } }
			`, "its key at has a hand-written TypeScript type"),
			Entry("on items that TypeScript hand-writes", `
				Stamp int64 { @ts hand }
				Entry struct { stamps Stamp[] { @validate increasing } }
			`, "its items are a hand-written TypeScript type"),
		)

		It("Should accept an increasing rule on numbers and on a number key", func() {
			_, diag := Analyze(`
				Point struct { x float64 }
				Entry struct {
					coeffs float64[] { @validate increasing }
					points Point[] { @validate increasing x }
				}
			`, "test", loader)
			Expect(diag).To(HaveNoDiagnostics())
		})

		It(
			"Should accept a max_samples_per_read rule on struct and union items",
			func() {
				table, diag := Analyze(`
				Base struct {
					disabled bool = false
					port     uint16
				}
				Chan union on type extends Base {
					a {}
					b { -port }
				}
				Item struct { enabled bool }
				Config struct {
					sample_rate float64
					stream_rate float64
					channels    Chan[]
					items       Item[]

					@validate max_samples_per_read 100 sample_rate stream_rate channels unless disabled
				}
				Other struct {
					sample_rate float64
					stream_rate float64
					items       Item[]

					@validate max_samples_per_read 100 sample_rate stream_rate items if enabled
				}
			`, "test", loader)
				Expect(diag).To(HaveNoDiagnostics())
				config := MustBeOK(table.Get("test.Config"))
				Expect(validation.SamplesPerReadOf(config)).To(Equal(
					&validation.SamplesPerRead{
						Max:        100,
						SampleRate: "sample_rate",
						StreamRate: "stream_rate",
						Items:      "channels",
						Flag:       "disabled",
					},
				))
				other := MustBeOK(table.Get("test.Other"))
				Expect(validation.SamplesPerReadOf(other).Counted).To(BeTrue())
			},
		)

		DescribeTable(
			"Should reject a max_samples_per_read rule that cannot apply",
			func(source, want string) {
				_, diag := Analyze(source, "test", loader)
				Expect(diag.Ok()).To(BeFalse())
				Expect(diag.String()).To(ContainSubstring(want))
			},
			Entry("on a field", `
				Entry struct {
					rate float64 { @validate max_samples_per_read 1 a b c }
				}
			`, "test.Entry.rate has a max_samples_per_read rule, but only a struct"),
			Entry("on a type that is not a struct", `
				Rate float64 { @validate max_samples_per_read 1 a b c }
			`, "test.Rate has a max_samples_per_read rule, but only a struct"),
			Entry("with too few values", `
				Entry struct {
					items float64[]
					@validate max_samples_per_read 1 a b
				}
			`, "must be max_samples_per_read <max>"),
			Entry("with a max that is not positive", `
				Entry struct {
					items float64[]
					@validate max_samples_per_read 0 a b items
				}
			`, "its max must be a positive integer"),
			Entry("with a word other than if or unless", `
				Entry struct {
					items float64[]
					@validate max_samples_per_read 1 a b items when on
				}
			`, "must be max_samples_per_read <max>"),
			Entry("with an unknown rate", `
				Entry struct {
					sample_rate float64
					items       float64[]
					@validate max_samples_per_read 1 sample_rate stream_rate items
				}
			`, "test.Entry has no field stream_rate"),
			Entry("with a rate that is not a number", `
				Entry struct {
					sample_rate float64
					stream_rate string
					items       float64[]
					@validate max_samples_per_read 1 sample_rate stream_rate items
				}
			`, "its rate stream_rate is not a required number field"),
			Entry("with an optional rate", `
				Entry struct {
					sample_rate float64?
					stream_rate float64
					items       float64[]
					@validate max_samples_per_read 1 sample_rate stream_rate items
				}
			`, "its rate sample_rate is not a required number field"),
			Entry("with items that are not a list", `
				Entry struct {
					sample_rate float64
					stream_rate float64
					items       float64
					@validate max_samples_per_read 1 sample_rate stream_rate items
				}
			`, "its items items are not a required T[] field"),
			Entry("with a flag on items that are not structs", `
				Entry struct {
					sample_rate float64
					stream_rate float64
					items       float64[]
					@validate max_samples_per_read 1 sample_rate stream_rate items if on
				}
			`, "the items of items are not structs or unions"),
			Entry("with a flag that the items lack", `
				Item struct { on bool }
				Entry struct {
					sample_rate float64
					stream_rate float64
					items       Item[]
					@validate max_samples_per_read 1 sample_rate stream_rate items if off
				}
			`, "test.Item does not give each item a required bool field off"),
			Entry("with a flag that is not a bool", `
				Item struct { on string }
				Entry struct {
					sample_rate float64
					stream_rate float64
					items       Item[]
					@validate max_samples_per_read 1 sample_rate stream_rate items if on
				}
			`, "test.Item does not give each item a required bool field on"),
			Entry("with a flag that one union variant lacks", `
				Chan union on type {
					a { on bool }
					b { port uint16 }
				}
				Entry struct {
					sample_rate float64
					stream_rate float64
					items       Chan[]
					@validate max_samples_per_read 1 sample_rate stream_rate items if on
				}
			`, "test.Chan does not give each item a required bool field on"),
		)

		It(
			"Should give an lte rule to the structs that extend its struct",
			func() {
				table, diag := Analyze(`
				Base struct {
					sample_rate float64 = 10
					stream_rate float64 = 5 { @validate lte sample_rate }
				}
				Child struct extends Base {
					sample_rate float64 = 50
					stream_rate float64 = 25
				}
			`, "test", loader)
				Expect(diag.Ok()).To(BeTrue(), diag.String())
				want := []validation.AtMost{{Field: "stream_rate", Max: "sample_rate"}}
				Expect(validation.AtMosts(MustBeOK(table.Get("test.Base")), table)).
					To(Equal(want))
				Expect(validation.AtMosts(MustBeOK(table.Get("test.Child")), table)).
					To(Equal(want))
			},
		)

		DescribeTable(
			"Should reject an lte rule that cannot apply",
			func(source, want string) {
				_, diag := Analyze(source, "test", loader)
				Expect(diag.Ok()).To(BeFalse())
				Expect(diag.String()).To(ContainSubstring(want))
			},
			Entry("on a struct", `
				Entry struct {
					a float64
					@validate lte a
				}
			`, "test.Entry has an lte rule, but only a struct field can have one"),
			Entry("with no field", `
				Entry struct {
					a float64 { @validate lte }
				}
			`, "test.Entry.a has an lte rule, but must be lte <field>"),
			Entry("with an unknown field", `
				Entry struct {
					a float64 { @validate lte b }
				}
			`, "test.Entry.a has an lte rule, but test.Entry has no field b"),
			Entry("with the field itself", `
				Entry struct {
					a float64 { @validate lte a }
				}
			`, "but a field cannot bound itself"),
			Entry("with an optional field", `
				Entry struct {
					a float64 { @validate lte b }
					b float64?
				}
			`, "but both fields must be required numbers"),
			Entry("with a field that is not a number", `
				Entry struct {
					a float64 { @validate lte b }
					b string
				}
			`, "but both fields must be required numbers"),
			Entry("with fields of different types", `
				Entry struct {
					a float64 { @validate lte b }
					b float32
				}
			`, "but the two fields have different types"),
			Entry("with integers", `
				Entry struct {
					a int32 = 1 { @validate lte b }
					b int32 = 2
				}
			`, "but both fields must be floating-point numbers"),
			Entry("with a field that has no default", `
				Entry struct {
					a float64 = 1 { @validate lte b }
					b float64
				}
			`, "but both fields must have a default"),
			Entry("in a struct that drops the bound", `
				Base struct {
					a float64 = 1 { @validate lte b }
					b float64 = 2
				}
				Entry struct extends Base { -b }
			`, "test.Entry.a has an lte rule, but test.Entry has no field b"),
		)

		DescribeTable(
			"Should reject a length rule on a field that is not a string or bytes",
			func(source string) {
				_, diag := Analyze(source, "test", loader)
				Expect(diag.Ok()).To(BeFalse())
				Expect(diag.String()).To(ContainSubstring(
					"test.Entry.value has a length rule, " +
						"but its type is not a string, bytes, or a list",
				))
			},
			Entry("a uuid with max_length", `
				Entry struct {
					value uuid { @validate max_length 64 }
				}
			`),
			Entry("a uuid with min_length 1", `
				Entry struct {
					value uuid { @validate min_length 1 }
				}
			`),
			Entry("a number", `
				Entry struct {
					value int32 { @validate min_length 2 }
				}
			`),
			Entry("an alias of uuid", `
				Key = uuid
				Entry struct {
					value Key { @validate max_length 64 }
				}
			`),
			Entry("an override of an inherited uuid field", `
				Parent struct {
					value uuid
				}
				Entry struct extends Parent {
					value? { @validate max_length 64 }
				}
			`),
		)

		It(
			"Should reject a max_length rule on bytes in a type that generates Go",
			func() {
				_, diag := Analyze(`
				@go output "core/pkg/service/x"

				Entry struct {
					value bytes { @validate max_length 64 }
				}
			`, "test", loader)
				Expect(diag.Ok()).To(BeFalse())
				Expect(diag.String()).To(ContainSubstring(
					"test.Entry.value has a max_length rule on bytes, which Go does not check",
				))
			},
		)

		DescribeTable(
			"Should accept a length rule on a string or bytes field",
			func(source string) {
				_, diag := Analyze(source, "test", loader)
				Expect(diag).To(HaveNoDiagnostics())
			},
			Entry("a string", `
				Entry struct {
					value string {
						@validate {
							min_length 1
							max_length 64
						}
					}
				}
			`),
			Entry("an alias of string", `
				Name = string
				Entry struct {
					value Name { @validate max_length 64 }
				}
			`),
			Entry("bytes", `
				Entry struct {
					value bytes {
						@validate {
							min_length 1
							max_length 64
						}
					}
				}
			`),
			Entry("an alias of bytes", `
				Data = bytes
				Entry struct {
					value Data { @validate min_length 1 }
				}
			`),
			Entry("an override of an inherited string field", `
				Parent struct {
					value string
				}
				Entry struct extends Parent {
					value? { @validate max_length 64 }
				}
			`),
		)
	})

	Describe("Action payload rules", func() {
		DescribeTable(
			"Should reject a rule on an action payload field that cannot apply",
			func(fields, want string) {
				_, diag := Analyze(`
					Item struct { name string }
					Decimal = float64 { @validate max 1 }
					Device struct {
						key uint32
						action Set {
							`+fields+`
						}
					}
				`, "test", loader)
				Expect(diag.Ok()).To(BeFalse())
				Expect(diag.String()).To(ContainSubstring(want))
			},
			Entry("a length rule on a number", `value int32 { @validate max_length 4 }`,
				"test.Device.Set.value has a length rule, but its type is not"),
			Entry("a required rule on a fixed-size array",
				`values uint8[4] { @validate required }`,
				"test.Device.Set.values has a required rule, but only a T[] field"),
			Entry("a finite rule on an integer", `value int32 { @validate finite }`,
				"test.Device.Set.value has a finite rule, but its type is not a float"),
			Entry("a max_bytes rule on an integer",
				`value int32 { @validate max_bytes 4 }`,
				"test.Device.Set.value has a max_bytes rule, but its type is not"),
			Entry("a unique rule on a field that is not a list",
				`item Item { @validate unique name }`,
				"test.Device.Set.item has a unique rule, but only a T[] field"),
			Entry("an increasing rule on a field that is not a list",
				`value float64 { @validate increasing }`,
				"test.Device.Set.value has an increasing rule, but only a T[] field"),
			Entry("a multiple_of rule on a float",
				`value float64 { @validate multiple_of 2 }`,
				"test.Device.Set.value has a multiple_of rule, but its type is a"),
			Entry("a duration on an integer", `value int64 { @validate min 1s }`,
				"test.Device.Set.value has a min rule of 1s, but its type is not"),
			Entry("a pattern rule on a number",
				`value float64 { @validate pattern "^a$" }`,
				"test.Device.Set.value has a pattern rule, but only a string can"),
			Entry("an lt rule naming no field", `min float64 { @go validate lt max }`,
				"test.Device.Set.min is less than max, but test.Device.Set has no"),
			Entry("a min above the max of its type",
				`value Decimal { @validate min 2 }`,
				"test.Device.Set.value has rules that no value can satisfy"),
			Entry("a non_nil rule on an integer", `value int32 { @validate non_nil }`,
				"test.Device.Set.value has a non_nil rule, but its type is not a UUID"),
			Entry("a required rule on an optional UUID",
				`owner uuid? { @validate required }`,
				"test.Device.Set.owner is an optional UUID with a required rule"),
		)

		It("Should reject an action field that loosens a rule of its base", func() {
			_, diag := Analyze(`
				Base struct { value int32 { @validate max 4 } }
				Device struct {
					key uint32
					action Set extends Base {
						value int32 { @validate max 8 }
					}
				}
			`, "test", loader)
			Expect(diag.Ok()).To(BeFalse())
			Expect(diag.String()).To(ContainSubstring(
				"test.Device.Set.value restates the max rule of its parent",
			))
		})

		It("Should report a problem of a base field only on the base", func() {
			_, diag := Analyze(`
				Named struct { name string { @validate pattern "^[^/]+$" } }
				Device struct {
					key uint32
					action Rename extends Named {}
				}
			`, "test", loader)
			Expect(diag.Ok()).To(BeFalse())
			Expect(diag.String()).To(ContainSubstring("test.Named.name has a pattern"))
			Expect(diag.String()).ToNot(ContainSubstring("test.Device.Rename"))
		})

		It("Should report a problem of an aliased struct only on the struct", func() {
			_, diag := Analyze(`
				Named struct { name string { @validate pattern "^[^/]+$" } }
				Device struct {
					key uint32
					action Rename = Named
				}
			`, "test", loader)
			Expect(diag.Ok()).To(BeFalse())
			Expect(diag.String()).To(ContainSubstring("test.Named.name has a pattern"))
			Expect(diag.String()).ToNot(ContainSubstring("test.Device.Rename"))
		})

		It("Should report a type-level rule only on the type", func() {
			_, diag := Analyze(`
				Device struct {
					key uint32
					@go validate lt key
					action Rename { name string }
				}
			`, "test", loader)
			Expect(diag.Ok()).To(BeFalse())
			Expect(diag.String()).To(ContainSubstring("test.Device has a @go validate"))
			Expect(diag.String()).ToNot(ContainSubstring("test.Device.Rename"))
		})

		It("Should accept rules that apply to the action payload fields", func() {
			_, diag := Analyze(`
				Item struct { name string }
				Device struct {
					key uint32
					action Set {
						name string { @validate min_length 1 max_bytes 64 }
						items Item[] { @validate required unique name }
						rate float64 { @validate finite }
						count int32 { @validate multiple_of 2 }
						min float64 { @go validate lt max }
						max float64
					}
				}
			`, "test", loader)
			Expect(diag).To(HaveNoDiagnostics())
		})
	})

	Describe("Number literals", func() {
		hugeFloat := "1" + strings.Repeat("0", 400) + ".0"
		DescribeTable("Should reject a literal that does not fit in 64 bits",
			func(source, message string) {
				_, diag := Analyze(source, "test", loader)
				Expect(diag.Ok()).To(BeFalse())
				Expect(diag.String()).To(ContainSubstring(message))
			},
			Entry("an array size", `
				Entry struct {
					data uint8[99999999999999999999]
				}
			`, "integer 99999999999999999999 does not fit in an int64"),
			Entry("an enum value", `
				Size enum {
					large = 99999999999999999999
				}
			`, "integer 99999999999999999999 does not fit in an int64"),
			Entry("an integer default", `
				Entry struct {
					count int64 = 99999999999999999999
				}
			`, "integer 99999999999999999999 does not fit in an int64"),
			Entry("a float default", `
				Entry struct {
					ratio float64 = `+hugeFloat+`
				}
			`, "number "+hugeFloat+" does not fit in a float64"),
		)

		DescribeTable("Should reject a negative fixed array size",
			func(source string) {
				_, diag := Analyze(source, "test", loader)
				Expect(diag.Ok()).To(BeFalse())
				Expect(diag.String()).To(ContainSubstring(
					"array size -1 is negative",
				))
			},
			Entry("a field", "Item struct {\n\tcoords float64[-1]\n}"),
			Entry("an alias", "Pair = uint8[-1]"),
			Entry("a type argument", "Item struct {\n\tm map<string, uint8[-1]>\n}"),
		)
	})

	Describe("Imports", func() {
		It("Should error on an unused import", func() {
			loader.Add("schemas/dep", `
				Inner struct { value int32 }
			`)
			source := `
				import "schemas/dep"
				Entry struct {
					name string
				}
			`
			_, diag := Analyze(source, "test", loader)
			Expect(diag.Ok()).To(BeFalse())
			Expect(diag.String()).To(ContainSubstring(`unused import "schemas/dep"`))
		})

		It("Should not error when an import is referenced", func() {
			loader.Add("schemas/dep", `
				Inner struct { value int32 }
			`)
			source := `
				import "schemas/dep"
				Entry struct {
					inner dep.Inner
				}
			`
			_, diag := Analyze(source, "test", loader)
			Expect(diag).To(HaveNoDiagnostics())
		})

		It(
			"Should flag a stale import hiding behind a used same-name namespace",
			func() {
				loader.Add("schemas/x/text", `
				Level enum {
					h1 = "h1"
				}
			`)
				loader.Add("schemas/arc/text", `
				Document struct { raw string }
			`)
				source := `
				import "schemas/arc/text"
				import "schemas/x/text"
				Entry struct {
					level text.Level
				}
			`
				_, diag := Analyze(source, "test", loader)
				Expect(diag.Ok()).To(BeFalse())
				Expect(diag.String()).To(ContainSubstring(
					`unused import "schemas/arc/text"`,
				))
				Expect(diag.String()).ToNot(ContainSubstring(
					`unused import "schemas/x/text"`,
				))
			},
		)

		It("Should accept two same-namespace imports when both are used", func() {
			loader.Add("schemas/x/text", `
				Level enum {
					h1 = "h1"
				}
			`)
			loader.Add("schemas/arc/text", `
				Document struct { raw string }
			`)
			source := `
				import "schemas/arc/text"
				import "schemas/x/text"
				Entry struct {
					level text.Level
					doc   text.Document
				}
			`
			_, diag := Analyze(source, "test", loader)
			Expect(diag).To(HaveNoDiagnostics())
		})
	})

	Describe("Single source", func() {
		It("Should analyze a simple struct", func() {
			source := `
				Range struct {
					key uuid @key
					name string
				}
			`
			table, diag := Analyze(source, "ranger", loader)
			Expect(diag).To(HaveNoDiagnostics())
			Expect(table).NotTo(BeNil())
			Expect(table.StructTypes()).To(HaveLen(1))

			rangeType := table.MustGet("ranger.Range")
			Expect(rangeType.Name).To(Equal("Range"))
			Expect(rangeType.Namespace).To(Equal("ranger"))

			form, ok := rangeType.Form.(resolution.StructForm)
			Expect(ok).To(BeTrue())
			Expect(form.Fields).To(HaveLen(2))

			keyField := MustBeOK(form.Field("key"))
			Expect(keyField.Type.Name).To(Equal("uuid"))
			Expect(resolution.IsPrimitive(keyField.Type.Name)).To(BeTrue())
			Expect(keyField.Domains).To(HaveKey("key"))

			nameField := MustBeOK(form.Field("name"))
			Expect(nameField.Type.Name).To(Equal("string"))
			Expect(resolution.IsPrimitive(nameField.Type.Name)).To(BeTrue())
		})

		It("Should analyze an enum", func() {
			source := `
				TaskState enum {
					pending = 0
					running = 1
					completed = 2
					failed = 3
				}
			`
			table, diag := Analyze(source, "task", loader)
			Expect(diag).To(HaveNoDiagnostics())
			Expect(table.EnumTypes()).To(HaveLen(1))

			taskStateType := table.MustGet("task.TaskState")
			Expect(taskStateType.Name).To(Equal("TaskState"))

			form, ok := taskStateType.Form.(resolution.EnumForm)
			Expect(ok).To(BeTrue())
			Expect(form.IsIntEnum).To(BeTrue())
			Expect(form.Values).To(HaveLen(4))
			Expect(form.Values[0].Name).To(Equal("pending"))
			Expect(form.Values[0].IntValue()).To(Equal(int64(0)))
		})

		It("Should analyze a string enum", func() {
			source := `
				DataType enum {
					float32 = "float32"
					float64 = "float64"
					int32 = "int32"
				}
			`
			table, diag := Analyze(source, "telem", loader)
			Expect(diag).To(HaveNoDiagnostics())

			dataTypeType := table.MustGet("telem.DataType")
			form, ok := dataTypeType.Form.(resolution.EnumForm)
			Expect(ok).To(BeTrue())
			Expect(form.IsIntEnum).To(BeFalse())
			Expect(form.Values[0].StringValue()).To(Equal("float32"))
		})

		DescribeTable("Should reject an enum that mixes integer and string members",
			func(source, msg string) {
				_, diag := Analyze(source, "e", loader)
				Expect(diag.Ok()).To(BeFalse())
				Expect(diag.Error()).To(ContainSubstring(msg))
			},
			Entry("a string member after an integer one", `
				Mode enum {
					a = 1
					b = "b"
				}
			`, `enum Mode: member b is a string, but member a is an integer`),
			Entry("an integer member after a string one", `
				Mode enum {
					a = "a"
					b = 1
				}
			`, `enum Mode: member b is an integer, but member a is a string`),
			Entry("a mixed member in an extending enum", `
				Base enum { a = "a" }
				More enum extends Base {
					b = "b"
					c = 2
				}
			`, `enum More: member c is an integer, but member b is a string`),
		)

		It("Should collect a member that has a keyword as its name", func() {
			table, diag := Analyze(`
				Kind enum {
					chan = 1
					struct = 2 {
						@doc value "is a struct."
					}
				}
			`, "e", loader)
			Expect(diag.Ok()).To(BeTrue(), diag.Error())
			form, ok := table.MustGet("e.Kind").Form.(resolution.EnumForm)
			Expect(ok).To(BeTrue())
			Expect(form.Values).To(HaveLen(2))
			Expect(form.Values[1].Name).To(Equal("struct"))
			Expect(form.Values[1].IntValue()).To(BeEquivalentTo(2))
			Expect(form.Values[1].Domains).To(HaveKey("doc"))
		})

		It("Should name a keyword member in a mixed kind error", func() {
			_, diag := Analyze(`
				Kind enum {
					chan = 1
					struct = "struct"
				}
			`, "e", loader)
			Expect(diag.Ok()).To(BeFalse())
			Expect(diag.Error()).To(ContainSubstring(
				"enum Kind: member struct is a string, but member chan is an integer",
			))
		})

		It("Should collect enum value domains", func() {
			source := `
				TaskState enum {
					pending = 0 {
						@doc description "The task is waiting to be executed"
					}
					running = 1 {
						@doc description "The task is currently being executed"
						@deprecated reason "Use active instead"
					}
					completed = 2
				}
			`
			table, diag := Analyze(source, "task", loader)
			Expect(diag).To(HaveNoDiagnostics())

			taskStateType := table.MustGet("task.TaskState")
			form, ok := taskStateType.Form.(resolution.EnumForm)
			Expect(ok).To(BeTrue())
			Expect(form.Values).To(HaveLen(3))

			// First value has a doc domain
			Expect(form.Values[0].Name).To(Equal("pending"))
			Expect(form.Values[0].Domains).To(HaveLen(1))
			Expect(form.Values[0].Domains).To(HaveKey("doc"))
			docDomain := form.Values[0].Domains["doc"]
			Expect(docDomain.Expressions).To(HaveLen(1))
			Expect(docDomain.Expressions[0].Name).To(Equal("description"))
			Expect(
				docDomain.Expressions[0].Values[0].StringValue,
			).To(Equal("The task is waiting to be executed"))

			// Second value has two domains
			Expect(form.Values[1].Name).To(Equal("running"))
			Expect(form.Values[1].Domains).To(HaveLen(2))
			Expect(form.Values[1].Domains).To(HaveKey("doc"))
			Expect(form.Values[1].Domains).To(HaveKey("deprecated"))

			// Third value has no domains
			Expect(form.Values[2].Name).To(Equal("completed"))
			Expect(form.Values[2].Domains).To(BeEmpty())
		})

		It(
			"Should analyze an extending enum as the union of its parents",
			func() {
				source := `
				XAxisKey enum {
					x1 = "x1"
					x2 = "x2"
				}

				YAxisKey enum {
					y1 = "y1"
					y2 = "y2"
				}

				AxisKey enum extends XAxisKey, YAxisKey {}
			`
				table, diag := Analyze(source, "lineplot", loader)
				Expect(diag).To(HaveNoDiagnostics())

				axis := table.MustGet("lineplot.AxisKey")
				form, ok := axis.Form.(resolution.EnumForm)
				Expect(ok).To(BeTrue())
				Expect(form.Extends).To(HaveLen(2))
				Expect(form.IsIntEnum).To(BeFalse())
				Expect(form.Values).To(HaveLen(4))
				names := make([]string, len(form.Values))
				for i, v := range form.Values {
					names[i] = v.Name
				}
				Expect(names).To(Equal([]string{"x1", "x2", "y1", "y2"}))
				Expect(form.Values[2].StringValue()).To(Equal("y1"))
			},
		)

		It("Should let an extending enum add its own members", func() {
			source := `
				Base enum {
					a = "a"
				}

				More enum extends Base {
					b = "b"
				}
			`
			table, diag := Analyze(source, "x", loader)
			Expect(diag).To(HaveNoDiagnostics())
			form, ok := table.MustGet("x.More").Form.(resolution.EnumForm)
			Expect(ok).To(BeTrue())
			Expect(form.Values).To(HaveLen(2))
			Expect(form.Values[0].Name).To(Equal("a"))
			Expect(form.Values[1].Name).To(Equal("b"))
			Expect(form.Declared).To(HaveLen(1))
			Expect(form.Declared[0].Name).To(Equal("b"))
		})

		It("Should inherit the int kind from int parent enums", func() {
			source := `
				Low  enum { low  = 0 }
				High enum { high = 1 }

				Priority enum extends Low, High {}
			`
			table, diag := Analyze(source, "task", loader)
			Expect(diag).To(HaveNoDiagnostics())
			form, ok := table.MustGet("task.Priority").Form.(resolution.EnumForm)
			Expect(ok).To(BeTrue())
			Expect(form.IsIntEnum).To(BeTrue())
			Expect(form.Values[1].IntValue()).To(Equal(int64(1)))
		})

		It("Should reject extending a non-enum type", func() {
			source := `
				Thing struct { name string }

				Bad enum extends Thing {}
			`
			_, diag := Analyze(source, "x", loader)
			Expect(diag.Ok()).To(BeFalse())
			Expect(diag.Error()).To(ContainSubstring("which is not an enum"))
		})

		It("Should reject extending an unknown enum", func() {
			source := `
				Bad enum extends Nonexistent {}
			`
			_, diag := Analyze(source, "x", loader)
			Expect(diag.Ok()).To(BeFalse())
			Expect(diag.Error()).To(ContainSubstring("extends unknown enum"))
		})

		It("Should reject mixing string and int parent kinds", func() {
			source := `
				Strs enum { a = "a" }
				Ints enum { b = 0 }

				Mixed enum extends Strs, Ints {}
			`
			_, diag := Analyze(source, "x", loader)
			Expect(diag.Ok()).To(BeFalse())
			Expect(diag.Error()).To(ContainSubstring("mixed integer and string"))
		})

		It(
			"Should reject parents that contribute conflicting member values",
			func() {
				source := `
				A enum { shared = "one" }
				B enum { shared = "two" }

				C enum extends A, B {}
			`
				_, diag := Analyze(source, "x", loader)
				Expect(diag.Ok()).To(BeFalse())
				Expect(diag.Error()).To(ContainSubstring("conflicting values"))
			},
		)

		It("Should reject an enum that extends itself", func() {
			source := `
				A enum extends A {}
			`
			_, diag := Analyze(source, "x", loader)
			Expect(diag.Ok()).To(BeFalse())
			Expect(diag.Error()).To(ContainSubstring("derives from itself"))
		})

		It("Should reject a cyclic extends chain", func() {
			source := `
				A enum extends B {}
				B enum extends A {}
			`
			_, diag := Analyze(source, "x", loader)
			Expect(diag.Ok()).To(BeFalse())
			Expect(diag.Error()).To(ContainSubstring("derives from itself"))
		})

		It(
			"Should accept a diamond where two parents share a common ancestor",
			func() {
				source := `
				Base enum { b = "b" }
				Left  enum extends Base { l = "l" }
				Right enum extends Base { r = "r" }

				Diamond enum extends Left, Right {}
			`
				table, diag := Analyze(source, "x", loader)
				Expect(diag).To(HaveNoDiagnostics())
				form, ok := table.MustGet("x.Diamond").Form.(resolution.EnumForm)
				Expect(ok).To(BeTrue())
				names := make([]string, len(form.Values))
				for i, v := range form.Values {
					names[i] = v.Name
				}
				// Base contributed once through each branch but is de-duplicated.
				Expect(names).To(Equal([]string{"b", "l", "r"}))
			},
		)

		It("Should expand a multi-level extends chain", func() {
			source := `
				C enum { c = "c" }
				B enum extends C { b = "b" }
				A enum extends B { a = "a" }
			`
			table, diag := Analyze(source, "x", loader)
			Expect(diag).To(HaveNoDiagnostics())
			form, ok := table.MustGet("x.A").Form.(resolution.EnumForm)
			Expect(ok).To(BeTrue())
			names := make([]string, len(form.Values))
			for i, v := range form.Values {
				names[i] = v.Name
			}
			Expect(names).To(Equal([]string{"c", "b", "a"}))
		})

		It(
			"Should extend enums imported from another namespace",
			func() {
				source := `
				import "schemas/spatial"

				AxisKey enum extends spatial.XAxisKey, spatial.YAxisKey {}
			`
				loader.Add("schemas/spatial", `
				XAxisKey enum {
					x1 = "x1"
					x2 = "x2"
				}
				YAxisKey enum {
					y1 = "y1"
					y2 = "y2"
				}
			`)
				table, diag := Analyze(source, "lineplot", loader)
				Expect(diag).To(HaveNoDiagnostics())
				form, ok := table.MustGet("lineplot.AxisKey").Form.(resolution.EnumForm)
				Expect(ok).To(BeTrue())
				Expect(form.Values).To(HaveLen(4))
				Expect(form.Values[0].Name).To(Equal("x1"))
				Expect(form.Values[3].StringValue()).To(Equal("y2"))
			},
		)

		Describe("Narrowing enums", func() {
			names := func(form resolution.EnumForm) []string {
				GinkgoHelper()
				out := make([]string, len(form.Values))
				for i, v := range form.Values {
					out[i] = v.Name
				}
				return out
			}

			It("Should keep the named members of an imported enum", func() {
				loader.Add("schemas/telem", `
				DataType enum {
					float64 = "float64" {
						@doc value "is a 64-bit float."
					}
					int16   = "int16" {
						@doc value "is a signed 16-bit integer."
					}
					json    = "json"
				}
			`)
				source := `
				import "schemas/telem"

				DataType enum of telem.DataType {
					int16
					float64 {
						@doc value "is a 64-bit float in four registers."
					}
				}
			`
				table, diag := Analyze(source, "modbus", loader)
				Expect(diag).To(HaveNoDiagnostics())
				form, ok := table.MustGet("modbus.DataType").Form.(resolution.EnumForm)
				Expect(ok).To(BeTrue())
				Expect(form.Narrows()).To(BeTrue())
				Expect(form.Superset.Name).To(Equal("telem.DataType"))
				Expect(form.IsIntEnum).To(BeFalse())
				Expect(names(form)).To(Equal([]string{"int16", "float64"}))
				Expect(form.Values[0].StringValue()).To(Equal("int16"))
				Expect(
					form.Values[0].Domains["doc"].Expressions[0].Values[0].StringValue,
				).
					To(Equal("is a signed 16-bit integer."))
				Expect(
					form.Values[1].Domains["doc"].Expressions[0].Values[0].StringValue,
				).
					To(Equal("is a 64-bit float in four registers."))
				Expect(form.Declared).To(HaveLen(2))
				Expect(form.Declared[0].Value).To(BeNil())
				superset, ok := table.MustGet("telem.DataType").Form.(resolution.EnumForm)
				Expect(ok).To(BeTrue())
				Expect(superset.Values[1].Domains["doc"].Expressions[0].Values[0].
					StringValue).To(Equal("is a signed 16-bit integer."))
				Expect(superset.Values[0].Domains["doc"].Expressions[0].Values[0].
					StringValue).To(Equal("is a 64-bit float."))
			})

			It("Should take the int kind and values of the superset", func() {
				source := `
				Rate enum {
					slow = 1
					fast = 2
					max  = 3
				}

				Supported enum of Rate {
					fast
				}
			`
				table, diag := Analyze(source, "x", loader)
				Expect(diag).To(HaveNoDiagnostics())
				form, ok := table.MustGet("x.Supported").Form.(resolution.EnumForm)
				Expect(ok).To(BeTrue())
				Expect(form.IsIntEnum).To(BeTrue())
				Expect(form.Values).To(HaveLen(1))
				Expect(form.Values[0].IntValue()).To(Equal(int64(2)))
			})

			It("Should narrow an extending enum and a narrowing enum", func() {
				source := `
				A enum { a = "a" }
				B enum extends A { b = "b" }
				Narrow enum of B {
					a
					b
				}
				Narrower enum of Narrow {
					b
				}
			`
				table, diag := Analyze(source, "x", loader)
				Expect(diag).To(HaveNoDiagnostics())
				narrow, ok := table.MustGet("x.Narrow").Form.(resolution.EnumForm)
				Expect(ok).To(BeTrue())
				Expect(names(narrow)).To(Equal([]string{"a", "b"}))
				narrower, ok := table.MustGet("x.Narrower").Form.(resolution.EnumForm)
				Expect(ok).To(BeTrue())
				Expect(names(narrower)).To(Equal([]string{"b"}))
				Expect(narrower.Values[0].StringValue()).To(Equal("b"))
			})

			It(
				"Should keep every superset member that an exclusion does not name",
				func() {
					source := `
				Base enum {
					a = "a" {
						@doc value "is a."
					}
					b = "b"
					c = "c"
				}
				Kept enum of Base omit {
					b
				}
			`
					table, diag := Analyze(source, "x", loader)
					Expect(diag).To(HaveNoDiagnostics())
					form, ok := table.MustGet("x.Kept").Form.(resolution.EnumForm)
					Expect(ok).To(BeTrue())
					Expect(form.Exclusion).To(BeTrue())
					Expect(names(form)).To(Equal([]string{"a", "c"}))
					Expect(
						form.Values[0].Domains["doc"].Expressions[0].Values[0].StringValue,
					).
						To(Equal("is a."))
					Expect(form.Declared).To(HaveLen(1))
				},
			)

			It("Should derive from an exclusion through its kept members", func() {
				loader.Add("schemas/base", `
				Base enum {
					a = "a"
					b = "b"
					c = "c"
				}
				Kept enum of Base omit {
					b
				}
			`)
				source := `
				import "schemas/base"

				Narrower enum of base.Kept {
					a
				}
				Wider enum extends base.Kept {}
			`
				table, diag := Analyze(source, "x", loader)
				Expect(diag).To(HaveNoDiagnostics())
				narrower, ok := table.MustGet("x.Narrower").Form.(resolution.EnumForm)
				Expect(ok).To(BeTrue())
				Expect(names(narrower)).To(Equal([]string{"a"}))
				wider, ok := table.MustGet("x.Wider").Form.(resolution.EnumForm)
				Expect(ok).To(BeTrue())
				Expect(names(wider)).To(Equal([]string{"a", "c"}))
			})

			DescribeTable("Should reject a malformed narrowing enum",
				func(source, message string) {
					_, diag := Analyze(source, "x", loader)
					Expect(diag.Ok()).To(BeFalse())
					Expect(diag.Error()).To(ContainSubstring(message))
				},
				Entry("a member the superset lacks", `
				Base enum { a = "a" }
				Sub enum of Base { b }
			`, "names b, which is not a member of x.Base"),
				Entry("a repeated member", `
				Base enum { a = "a" }
				Sub enum of Base {
					a
					a
				}
			`, "names member a twice"),
				Entry("no members", `
				Base enum { a = "a" }
				Sub enum of Base {}
			`, "narrows x.Base to no members"),
				Entry("a member with its own value", `
				Base enum { a = "a" }
				Sub enum of Base { a = "a" }
			`, "member a takes its value from the narrowed enum"),
				Entry("a bare member in a plain enum", `
				Plain enum { a }
			`, "member a needs a value"),
				Entry("a superset that is not an enum", `
				Thing struct { name string }
				Sub enum of Thing { name }
			`, "narrows x.Thing, which is not an enum"),
				Entry("an unknown superset", `
				Sub enum of Missing { a }
			`, "narrows unknown enum"),
				Entry("a keyword other than of", `
				Base enum { a = "a" }
				Sub enum from Base { a }
			`, "expected 'of' before the enum it narrows"),
				Entry("a superset that is not a plain reference", `
				Base enum { a = "a" }
				Sub enum of Base[] { a }
			`, "must be a plain enum reference"),
				Entry("narrowing and extending at once", `
				Base enum { a = "a" }
				Sub enum of Base extends Base { a }
			`, "cannot both narrow and extend"),
				Entry("a cyclic narrowing chain", `
				A enum of B { a }
				B enum of A { a }
			`, "derives from itself"),
				Entry("an omitted member the superset lacks", `
				Base enum { a = "a" }
				Sub enum of Base omit { b }
			`, "names b, which is not a member of x.Base"),
				Entry("a member omitted twice", `
				Base enum {
					a = "a"
					b = "b"
				}
				Sub enum of Base omit {
					a
					a
				}
			`, "names member a twice"),
				Entry("an exclusion of every member", `
				Base enum { a = "a" }
				Sub enum of Base omit { a }
			`, "narrows x.Base to no members"),
				Entry("an omitted member with domains", `
				Base enum {
					a = "a"
					b = "b"
				}
				Sub enum of Base omit {
					a { @doc value "is a." }
				}
			`, "omitted member a takes no domains"),
				Entry("a mode other than omit", `
				Base enum { a = "a" }
				Sub enum of Base keep { a }
			`, "expected 'omit' or a body"),
			)
		})

		It("Should collect field domains", func() {
			source := `
				User struct {
					name string {
						@validate {
							required
							max_length 255
							min_length 1
						}
						@query {
							eq
							contains
						}
					}
				}
			`
			table, diag := Analyze(source, "user", loader)
			Expect(diag).To(HaveNoDiagnostics())

			userType := table.MustGet("user.User")
			form, ok := userType.Form.(resolution.StructForm)
			Expect(ok).To(BeTrue())
			nameField := MustBeOK(form.Field("name"))
			Expect(nameField.Domains).To(HaveLen(2))
			Expect(nameField.Domains).To(HaveKey("validate"))
			Expect(nameField.Domains).To(HaveKey("query"))

			// Check validate domain expressions
			validateDomain := nameField.Domains["validate"]
			Expect(validateDomain.Expressions).To(HaveLen(3))
			Expect(validateDomain.Expressions[0].Name).To(Equal("required"))
			Expect(validateDomain.Expressions[0].Values).To(BeEmpty())
			Expect(validateDomain.Expressions[1].Name).To(Equal("max_length"))
			Expect(validateDomain.Expressions[1].Values).To(HaveLen(1))
			Expect(
				validateDomain.Expressions[1].Values[0].Kind,
			).To(Equal(resolution.ValueKindInt))
			Expect(
				validateDomain.Expressions[1].Values[0].IntValue,
			).To(Equal(int64(255)))
		})

		It("Should collect struct-level domains", func() {
			source := `
				Range struct {
					key uuid
					name string

					@index {
						composite name created_at sorted
					}
				}
			`
			table, diag := Analyze(source, "ranger", loader)
			Expect(diag).To(HaveNoDiagnostics())

			rangeType := table.MustGet("ranger.Range")
			Expect(rangeType.Domains).To(HaveLen(1))
			Expect(rangeType.Domains).To(HaveKey("index"))

			indexDomain := rangeType.Domains["index"]
			Expect(indexDomain.Expressions).To(HaveLen(1))
			Expect(indexDomain.Expressions[0].Name).To(Equal("composite"))
		})

		It("Should handle array types", func() {
			source := `
				Range struct {
					labels uuid[]
					tags string[]?
				}
			`
			table, diag := Analyze(source, "ranger", loader)
			Expect(diag).To(HaveNoDiagnostics())

			rangeType := table.MustGet("ranger.Range")
			form, ok := rangeType.Form.(resolution.StructForm)
			Expect(ok).To(BeTrue())

			labelsField, _ := form.Field("labels")
			Expect(labelsField.Type.Name).To(Equal("Array"))
			Expect(labelsField.Type.TypeArgs).To(HaveLen(1))
			Expect(labelsField.Type.TypeArgs[0].Name).To(Equal("uuid"))
			Expect(labelsField.Optional).To(BeFalse())

			tagsField, _ := form.Field("tags")
			Expect(tagsField.Type.Name).To(Equal("Array"))
			Expect(tagsField.Optional).To(BeTrue())
		})

		It("Should handle optional types", func() {
			source := `
				Range struct {
					parent uuid?
				}
			`
			table, diag := Analyze(source, "ranger", loader)
			Expect(diag).To(HaveNoDiagnostics())

			rangeType := table.MustGet("ranger.Range")
			form, ok := rangeType.Form.(resolution.StructForm)
			Expect(ok).To(BeTrue())
			parentField, _ := form.Field("parent")
			Expect(parentField.Optional).To(BeTrue())
			Expect(parentField.Type.Name).To(Equal("uuid"))
		})
	})

	Describe("Import Resolution", func() {
		It("Should resolve imports", func() {
			loader.Files["schema/core/label"] = `
				Label struct {
					key uuid @id
					name string
				}
			`

			source := `
				import "schema/core/label"

				Range struct {
					key uuid @id
					labels label.Label[]
				}
			`
			table, diag := Analyze(source, "ranger", loader)
			Expect(diag).To(HaveNoDiagnostics())

			// Both structs should be in the table
			Expect(table.StructTypes()).To(HaveLen(2))
			MustBeOK(table.Get("ranger.Range"))
			MustBeOK(table.Get("label.Label"))
		})

		It("Should detect circular imports", func() {
			loader.Files["schema/core/a"] = `
				import "schema/core/b"
				A struct { b b.B? }
			`
			loader.Files["schema/core/b"] = `
				import "schema/core/a"
				B struct { a a.A? }
			`

			source := `
				import "schema/core/a"
				C struct { a a.A? }
			`
			table, diag := Analyze(source, "main", loader)
			// Should not error - circular imports are handled by tracking
			Expect(diag).To(HaveNoDiagnostics())
			Expect(table.StructTypes()).To(HaveLen(3))
		})

		It("Should report missing imports", func() {
			source := `
				import "schema/core/nonexistent"
				Range struct {}
			`
			table, diag := Analyze(source, "ranger", loader)
			Expect(
				diag,
			).To(MatchError(ContainSubstring("failed to import schema/core")))
			Expect(diag.Ok()).To(BeFalse())
			Expect(table).To(BeNil())
		})
	})

	Describe("Type Resolution", func() {
		It("Should resolve primitive types", func() {
			source := `
				import "schemas/telem"

				Test struct {
					a uuid
					b string
					c int32
					d float64
					e bool
					f telem.timestamp
					g telem.timespan
					h telem.time_range
					i record
					j bytes
				}
			`
			loader.Add("schemas/telem", `
				timestamp uint64
				timespan int64
				time_range struct {
					start timestamp
					end timestamp
				}
			`)
			table, diag := Analyze(source, "test", loader)
			Expect(diag).To(HaveNoDiagnostics())

			testType := table.MustGet("test.Test")
			form, ok := testType.Form.(resolution.StructForm)
			Expect(ok).To(BeTrue())
			primitiveFields := []string{"a", "b", "c", "d", "e", "i", "j"}
			for _, field := range form.Fields {
				if slices.Contains(primitiveFields, field.Name) {
					Expect(resolution.IsPrimitive(field.Type.Name)).To(BeTrue())
				}
			}
		})

		It("Should resolve struct references in same namespace", func() {
			source := `
				Position struct {
					x float64
					y float64
				}

				Viewport struct {
					position Position
					zoom float64
				}
			`
			table, diag := Analyze(source, "viz", loader)
			Expect(diag).To(HaveNoDiagnostics())

			viewportType := table.MustGet("viz.Viewport")
			form, ok := viewportType.Form.(resolution.StructForm)
			Expect(ok).To(BeTrue())
			positionField, _ := form.Field("position")
			Expect(positionField.Type.Name).To(Equal("viz.Position"))

			// Verify it resolves to a struct
			resolved := MustBeOK(positionField.Type.Resolve(table))
			_, isStruct := resolved.Form.(resolution.StructForm)
			Expect(isStruct).To(BeTrue())
		})

		It("Should resolve qualified struct references", func() {
			loader.Files["schema/core/label"] = `
				Label struct {
					key uuid
					name string
				}
			`

			source := `
				import "schema/core/label"

				Range struct {
					labels label.Label[]
				}
			`
			table, diag := Analyze(source, "ranger", loader)
			Expect(diag).To(HaveNoDiagnostics())

			rangeType := table.MustGet("ranger.Range")
			form, ok := rangeType.Form.(resolution.StructForm)
			Expect(ok).To(BeTrue())
			labelsField, _ := form.Field("labels")
			Expect(labelsField.Type.Name).To(Equal("Array"))
			Expect(labelsField.Type.TypeArgs[0].Name).To(Equal("label.Label"))

			// Verify it resolves to a struct
			resolved := MustBeOK(labelsField.Type.TypeArgs[0].Resolve(table))
			resolvedForm, isStruct := resolved.Form.(resolution.StructForm)
			Expect(isStruct).To(BeTrue())
			Expect(resolvedForm.Fields).To(HaveLen(2))
		})

		It("Should resolve enum references", func() {
			source := `
				TaskState enum {
					pending = 0
					running = 1
				}

				Task struct {
					state TaskState
				}
			`
			table, diag := Analyze(source, "task", loader)
			Expect(diag).To(HaveNoDiagnostics())

			taskType := table.MustGet("task.Task")
			form, ok := taskType.Form.(resolution.StructForm)
			Expect(ok).To(BeTrue())
			stateField, _ := form.Field("state")
			Expect(stateField.Type.Name).To(Equal("task.TaskState"))

			// Verify it resolves to an enum
			resolved := MustBeOK(stateField.Type.Resolve(table))
			_, isEnum := resolved.Form.(resolution.EnumForm)
			Expect(isEnum).To(BeTrue())
		})
	})

	Describe("Error Handling", func() {
		DescribeTable("Should reject a name that a declaration body repeats",
			func(source, msg string) {
				table, diag := Analyze(source, "test", loader)
				Expect(diag).To(MatchError(ContainSubstring(msg)))
				Expect(table).To(BeNil())
			},
			Entry("a struct field", `
				Entry struct {
					value int32
					value string
				}
			`, `struct Entry declares field "value" twice`),
			Entry("a struct action", `
				Entry struct {
					value int32
					action Set { value int32 }
					action Set { other int32 }
				}
			`, `struct Entry declares action "Set" twice`),
			Entry("an action field", `
				Entry struct {
					value int32
					action Set {
						value int32
						value string
					}
				}
			`, `struct Entry action Set declares field "value" twice`),
			Entry("a union action", `
				Shape union on type {
					circle { radius float64 }
					action Grow { by float64 }
					action Grow { to float64 }
				}
			`, `union Shape declares action "Grow" twice`),
			Entry("an inline variant field", `
				Shape union on type {
					circle {
						radius float64
						radius int32
					}
				}
			`, `union Shape variant "circle" declares field "radius" twice`),
			Entry("an integer enum member", `
				State enum {
					a = 0
					a = 1
				}
			`, `enum State declares member "a" twice`),
			Entry("a string enum member", `
				State enum {
					a = "x"
					a = "y"
				}
			`, `enum State declares member "a" twice`),
		)

		It("Should report duplicate struct definitions", func() {
			source := `
				Range struct {}
				Range struct {}
			`
			table, diag := Analyze(source, "ranger", loader)
			Expect(
				diag,
			).To(MatchError(ContainSubstring("duplicate type definition")))
			Expect(diag.Ok()).To(BeFalse())
			Expect(table).To(BeNil())
		})

		It("Should report duplicate enum definitions", func() {
			source := `
				State enum {
					a = 0
				}
				State enum {
					b = 0
				}
			`
			table, diag := Analyze(source, "test", loader)
			Expect(
				diag,
			).To(MatchError(ContainSubstring("duplicate type definition: test.State")))
			Expect(diag.Ok()).To(BeFalse())
			Expect(table).To(BeNil())
		})
	})

	Describe("File-level Domain Merging", func() {
		It(
			"Should merge multiple file-level domains with the same name",
			func() {
				source := `
				@pb output "core/pkg/api/grpc/v1"
				@pb package "api.v1"

				User struct {
					key uuid @key
					name string
				}
			`
				table, diag := Analyze(source, "user", loader)
				Expect(diag).To(HaveNoDiagnostics())

				userType := table.MustGet("user.User")
				Expect(userType.Domains).To(HaveKey("pb"))

				pbDomain := userType.Domains["pb"]
				Expect(pbDomain.Expressions).To(HaveLen(2))

				// Both output and package expressions should be present
				outputExpr := MustBeOK(pbDomain.Expressions.Find("output"))
				Expect(
					outputExpr.Values[0].StringValue,
				).To(Equal("core/pkg/api/grpc/v1"))

				packageExpr := MustBeOK(pbDomain.Expressions.Find("package"))
				Expect(packageExpr.Values[0].StringValue).To(Equal("api.v1"))
			},
		)

		It(
			"Should merge file-level domains with struct-level domains",
			func() {
				source := `
				@go output "core/pkg/service/user"

				User struct {
					key uuid @key
					name string

					@go hand
				}
			`
				table, diag := Analyze(source, "user", loader)
				Expect(diag).To(HaveNoDiagnostics())

				userType := table.MustGet("user.User")
				Expect(userType.Domains).To(HaveKey("go"))

				goDomain := userType.Domains["go"]
				Expect(goDomain.Expressions).To(HaveLen(2))

				// Both file-level output and struct-level omit should be present
				outputExpr := MustBeOK(goDomain.Expressions.Find("output"))
				Expect(
					outputExpr.Values[0].StringValue,
				).To(Equal("core/pkg/service/user"))

				MustBeOK(goDomain.Expressions.Find("hand"))
			},
		)

		It(
			"Should let struct-level domain override file-level domain expression",
			func() {
				source := `
				@ts output "client/ts/src/default"

				User struct {
					key uuid @key
					@ts output "client/ts/src/user"
				}

				Admin struct {
					key uuid @key
				}
			`
				table, diag := Analyze(source, "user", loader)
				Expect(diag).To(HaveNoDiagnostics())

				// User should have overridden output
				userType := table.MustGet("user.User")
				userTSDomain := userType.Domains["ts"]
				userOutput, _ := userTSDomain.Expressions.Find("output")
				Expect(userOutput.Values[0].StringValue).To(Equal("client/ts/src/user"))

				// Admin should have file-level output
				adminType := table.MustGet("user.Admin")
				adminTSDomain := adminType.Domains["ts"]
				adminOutput, _ := adminTSDomain.Expressions.Find("output")
				Expect(
					adminOutput.Values[0].StringValue,
				).To(Equal("client/ts/src/default"))
			},
		)
	})

	Describe("Struct Extension", func() {
		It("Should parse basic struct extension", func() {
			source := `
				Parent struct {
					name string
					age int32
				}

				Child struct extends Parent {
					email string
				}
			`
			table, diag := Analyze(source, "test", loader)
			Expect(diag).To(HaveNoDiagnostics())
			Expect(table.StructTypes()).To(HaveLen(2))

			childType := table.MustGet("test.Child")
			form, ok := childType.Form.(resolution.StructForm)
			Expect(ok).To(BeTrue())
			Expect(form.Extends).To(HaveLen(1))
			Expect(form.Extends[0].Name).To(Equal("test.Parent"))

			// Child should have its own field
			Expect(form.Fields).To(HaveLen(1))
			Expect(form.Fields[0].Name).To(Equal("email"))

			// UnifiedFields should include inherited fields
			allFields := resolution.UnifiedFields(childType, table)
			Expect(allFields).To(HaveLen(3))
			fieldNames := []string{
				allFields[0].Name,
				allFields[1].Name,
				allFields[2].Name,
			}
			Expect(fieldNames).To(ContainElements("name", "age", "email"))
		})

		It("Should parse field omission with -fieldName syntax", func() {
			source := `
				Parent struct {
					name string
					age int32
					status string
				}

				Child struct extends Parent {
					-age
					email string
				}
			`
			table, diag := Analyze(source, "test", loader)
			Expect(diag).To(HaveNoDiagnostics())

			childType := table.MustGet("test.Child")
			form, ok := childType.Form.(resolution.StructForm)
			Expect(ok).To(BeTrue())
			Expect(form.OmittedFields).To(HaveLen(1))
			Expect(form.OmittedFields[0]).To(Equal("age"))

			// UnifiedFields should NOT include omitted field
			allFields := resolution.UnifiedFields(childType, table)
			Expect(allFields).To(HaveLen(3))
			fieldNames := make([]string, len(allFields))
			for i, f := range allFields {
				fieldNames[i] = f.Name
			}
			Expect(fieldNames).To(ContainElements("name", "status", "email"))
			Expect(fieldNames).NotTo(ContainElement("age"))
		})

		It("Should handle field override in child struct", func() {
			source := `
				Parent struct {
					name string
					age int32
				}

				Child struct extends Parent {
					name string?
				}
			`
			table, diag := Analyze(source, "test", loader)
			Expect(diag).To(HaveNoDiagnostics())

			childType := table.MustGet("test.Child")
			form, ok := childType.Form.(resolution.StructForm)
			Expect(ok).To(BeTrue())
			// Child has its own name field that overrides parent
			Expect(form.Fields).To(HaveLen(1))
			Expect(form.Fields[0].Name).To(Equal("name"))
			Expect(form.Fields[0].Optional).To(BeTrue())

			// UnifiedFields should have child's version of name
			allFields := resolution.UnifiedFields(childType, table)
			Expect(allFields).To(HaveLen(2))

			var nameField *resolution.Field
			for i := range allFields {
				if allFields[i].Name == "name" {
					nameField = &allFields[i]
					break
				}
			}
			Expect(nameField).NotTo(BeNil())
			Expect(nameField.Optional).To(BeTrue())
		})

		It(
			"Should inherit type and optionality when an override omits its type",
			func() {
				source := `
				Parent struct {
					name string?
					age  int32 = 18
				}

				Child struct extends Parent {
					age = 21
				}
			`
				table, diag := Analyze(source, "test", loader)
				Expect(diag).To(HaveNoDiagnostics())

				child := table.MustGet("test.Child")
				fields := resolution.UnifiedFields(child, table)
				age := findField(fields, "age")
				Expect(age.Type.Name).To(Equal("int32"))
				Expect(age.Default).NotTo(BeNil())
				Expect(age.Default.IntValue).To(Equal(int64(21)))
			},
		)

		It(
			"Should inherit the parent default when an override omits it",
			func() {
				source := `
				Parent struct {
					count int32 = 5
				}

				Child struct extends Parent {
					count @validate required
				}
			`
				table, diag := Analyze(source, "test", loader)
				Expect(diag).To(HaveNoDiagnostics())

				child := table.MustGet("test.Child")
				fields := resolution.UnifiedFields(child, table)
				count := findField(fields, "count")
				Expect(count.Type.Name).To(Equal("int32"))
				Expect(count.Default).NotTo(BeNil())
				Expect(count.Default.IntValue).To(Equal(int64(5)))
				Expect(count.Domains).To(HaveKey("validate"))
			},
		)

		It(
			"Should merge a domain added by a partial override with inherited domains",
			func() {
				source := `
				Parent struct {
					name string @validate { min_length 1 }
				}

				Child struct extends Parent {
					name @validate required
				}
			`
				table, diag := Analyze(source, "test", loader)
				Expect(diag).To(HaveNoDiagnostics())

				child := table.MustGet("test.Child")
				fields := resolution.UnifiedFields(child, table)
				name := findField(fields, "name")
				Expect(name.Type.Name).To(Equal("string"))
				Expect(
					domainExprNames(name.Domains["validate"]),
				).To(Equal([]string{"min_length", "required"}))
			},
		)

		It(
			"Should inherit the parent's domains on a bare typeless override",
			func() {
				source := `
				Key uint32

				Parent struct {
					key Key {
						@doc value "is the unique identifier for the resource."
					}
				}

				Child struct extends Parent {
					key?
				}
			`
				table, diag := Analyze(source, "test", loader)
				Expect(diag).To(HaveNoDiagnostics())

				child := table.MustGet("test.Child")
				form, ok := child.Form.(resolution.StructForm)
				Expect(ok).To(BeTrue())
				key := findField(form.Fields, "key")
				Expect(key.Domains).To(HaveKey("doc"))
				doc := MustBeOK(key.Domains["doc"].Expressions.Find("value"))
				Expect(
					doc.Values[0].StringValue,
				).To(Equal("is the unique identifier for the resource."))
			},
		)

		It(
			"Should let a typeless override's own domain win over the inherited one",
			func() {
				source := `
				Key uint32

				Parent struct {
					key Key {
						@doc value "is the unique identifier for the resource."
					}
				}

				Child struct extends Parent {
					key? {
						@doc value "is an optional key; one is assigned if omitted."
					}
				}
			`
				table, diag := Analyze(source, "test", loader)
				Expect(diag).To(HaveNoDiagnostics())

				child := table.MustGet("test.Child")
				form, ok := child.Form.(resolution.StructForm)
				Expect(ok).To(BeTrue())
				key := findField(form.Fields, "key")
				doc := MustBeOK(key.Domains["doc"].Expressions.Find("value"))
				Expect(
					doc.Values[0].StringValue,
				).To(Equal("is an optional key; one is assigned if omitted."))
			},
		)

		It("Should remove an inherited domain with -@domain", func() {
			source := `
				Parent struct {
					name string @validate required
				}

				Child struct extends Parent {
					name -@validate
				}
			`
			table, diag := Analyze(source, "test", loader)
			Expect(diag).To(HaveNoDiagnostics())

			child := table.MustGet("test.Child")
			fields := resolution.UnifiedFields(child, table)
			name := findField(fields, "name")
			Expect(name.Type.Name).To(Equal("string"))
			Expect(name.Domains).NotTo(HaveKey("validate"))
		})

		DescribeTable(
			"Should resolve optionality on a typeless override",
			func(parentField, childField, field, wantType string, wantOptional bool) {
				source := "Key uint32\n\nParent struct {\n  " + parentField +
					"\n}\n\nChild struct extends Parent {\n  " + childField + "\n}\n"
				table, diag := Analyze(source, "test", loader)
				Expect(diag).To(HaveNoDiagnostics())
				f := findField(
					resolution.UnifiedFields(table.MustGet("test.Child"), table),
					field,
				)
				Expect(f.Type.Name).To(Equal(wantType))
				Expect(f.Optional).To(Equal(wantOptional))
			},
			Entry("? makes a required field optional",
				"key Key", "key?", "key", "test.Key", true),
			Entry("? makes a required array field optional",
				"items string[]", "items?", "items", "Array", true),
			Entry("restating the type makes an optional field required",
				"name string?", "name string", "name", "string", false),
		)

		DescribeTable(
			"Should reject the removed ?? optionality marker as a syntax error",
			func(source string) {
				_, diag := Analyze(source, "test", loader)
				Expect(diag.Ok()).To(BeFalse())
			},
			Entry("?? on a typed field",
				"S struct {\n  note string??\n}\n"),
			Entry(
				"?? on a typeless override",
				"Parent struct {\n  note string\n}\n\nChild struct extends Parent {\n  note??\n}\n",
			),
		)

		DescribeTable("Should reject partial-override syntax that cannot resolve",
			func(source, wantErr string) {
				_, diag := Analyze(source, "test", loader)
				Expect(diag.Ok()).To(BeFalse())
				Expect(diag.Error()).To(ContainSubstring(wantErr))
			},
			Entry("a typeless field overriding no parent field", `
				Parent struct {
					name string
				}

				Child struct extends Parent {
					age = 21
				}
			`, "declares no type"),
			Entry("a typeless field in a struct that extends nothing", `
				Plain struct {
					name = "x"
				}
			`, "declares no type"),
			Entry("a -@domain removal overriding no parent field", `
				Parent struct {
					name string
				}

				Child struct extends Parent {
					age int32 -@validate
				}
			`, "removes a domain with -@"),
			Entry("a typeless field in an action", `
				Counter struct {
					key uuid

					action SetValue {
						value
					}
				}
			`, "must declare a type"),
		)

		It("Should extend generic struct with type arguments", func() {
			source := `
				Status struct<D extends record> {
					variant int32
					data D
				}

				Details struct {
					message string
				}

				RackStatus struct extends Status<Details> {
					timestamp int64
				}
			`
			table, diag := Analyze(source, "test", loader)
			Expect(diag).To(HaveNoDiagnostics())

			rackStatusType := table.MustGet("test.RackStatus")
			form, ok := rackStatusType.Form.(resolution.StructForm)
			Expect(ok).To(BeTrue())
			Expect(form.Extends).To(HaveLen(1))
			Expect(form.Extends[0].TypeArgs).To(HaveLen(1))
			Expect(form.Extends[0].TypeArgs[0].Name).To(Equal("test.Details"))

			// UnifiedFields should substitute type parameters
			allFields := resolution.UnifiedFields(rackStatusType, table)
			Expect(allFields).To(HaveLen(3))

			var dataField *resolution.Field
			for i := range allFields {
				if allFields[i].Name == "data" {
					dataField = &allFields[i]
					break
				}
			}
			Expect(dataField).NotTo(BeNil())
			Expect(dataField.Type.Name).To(Equal("test.Details"))
		})

		It("Should handle multi-level inheritance", func() {
			source := `
				GrandParent struct {
					a string
				}

				Parent struct extends GrandParent {
					b string
				}

				Child struct extends Parent {
					c string
				}
			`
			table, diag := Analyze(source, "test", loader)
			Expect(diag).To(HaveNoDiagnostics())

			childType := table.MustGet("test.Child")
			// UnifiedFields should include fields from all ancestors
			allFields := resolution.UnifiedFields(childType, table)
			Expect(allFields).To(HaveLen(3))
			fieldNames := []string{
				allFields[0].Name,
				allFields[1].Name,
				allFields[2].Name,
			}
			Expect(fieldNames).To(ContainElements("a", "b", "c"))
		})

		It("Should extend struct from imported file", func() {
			loader.Files["schema/core/base"] = `
				Base struct {
					key uuid @id
					name string
				}
			`

			source := `
				import "schema/core/base"

				Extended struct extends base.Base {
					description string
				}
			`
			table, diag := Analyze(source, "test", loader)
			Expect(diag).To(HaveNoDiagnostics())

			extendedType := table.MustGet("test.Extended")
			form, ok := extendedType.Form.(resolution.StructForm)
			Expect(ok).To(BeTrue())
			Expect(form.Extends).To(HaveLen(1))
			Expect(form.Extends[0].Name).To(Equal("base.Base"))

			allFields := resolution.UnifiedFields(extendedType, table)
			Expect(allFields).To(HaveLen(3))
		})

		It("Should detect circular inheritance", func() {
			source := `
				A struct extends B {
					a string
				}

				B struct extends A {
					b string
				}
			`
			table, diag := Analyze(source, "test", loader)
			Expect(diag.Ok()).To(BeFalse())
			Expect(table).To(BeNil())
		})

		It("Should detect self-extension", func() {
			source := `
				Self struct extends Self {
					a string
				}
			`
			table, diag := Analyze(source, "test", loader)
			Expect(table).To(BeNil())
			flat := diag.Flat()
			Expect(flat.Errors()).To(HaveExactElements(
				HaveField("Message", "struct Self cannot extend itself"),
			))
		})

		It("Should report circular inheritance under a union", func() {
			source := `
				A struct extends B {
					a string
				}
				B struct extends A {
					b string
				}
				U union on variant extends A {
					x {}
				}
			`
			_, diag := Analyze(source, "test", loader)
			Expect(diag.Ok()).To(BeFalse())
			Expect(diag.Error()).To(ContainSubstring(
				"circular inheritance detected: struct A",
			))
		})

		DescribeTable(
			"Should report circular inheritance in an imported struct",
			func(source string) {
				loader.Add("schemas/cycle", `
					A struct extends B {
						a string
					}
					B struct extends A {
						b string
					}
				`)
				_, diag := Analyze(source, "test", loader)
				Expect(diag.Ok()).To(BeFalse())
				Expect(diag.Error()).To(ContainSubstring(
					"circular inheritance detected: struct A",
				))
			},
			Entry("as a union base", `
				import "schemas/cycle"

				U union on variant extends cycle.A {
					x {}
				}
			`),
			Entry("as a variant payload", `
				import "schemas/cycle"

				U union on variant {
					x cycle.A
				}
			`),
			Entry("as an action base", `
				import "schemas/cycle"

				Schematic struct {
					key uuid

					action Rename extends cycle.A {}
				}
			`),
		)

		It("Should error on non-existent parent struct", func() {
			source := `
				Child struct extends NonExistent {
					a string
				}
			`
			table, diag := Analyze(source, "test", loader)
			Expect(diag.Ok()).To(BeFalse())
			Expect(table).To(BeNil())
		})

		It("Should error on omitting non-existent field", func() {
			source := `
				Parent struct {
					name string
				}

				Child struct extends Parent {
					-nonexistent
				}
			`
			table, diag := Analyze(source, "test", loader)
			Expect(diag.Ok()).To(BeFalse())
			Expect(table).To(BeNil())
		})

		It("Should inherit parent field domains on override", func() {
			source := `
				Parent struct {
					key uuid @id
					name string @validate required
				}

				Child struct extends Parent {
					key uuid?
				}
			`
			table, diag := Analyze(source, "test", loader)
			Expect(diag).To(HaveNoDiagnostics())

			childType := table.MustGet("test.Child")
			allFields := resolution.UnifiedFields(childType, table)

			var keyField *resolution.Field
			for i := range allFields {
				if allFields[i].Name == "key" {
					keyField = &allFields[i]
					break
				}
			}
			Expect(keyField).NotTo(BeNil())
			Expect(keyField.Optional).To(BeTrue())     // Child's type
			Expect(keyField.Domains).To(HaveKey("id")) // Parent's domain inherited
		})

		It("Should allow child to override parent domain", func() {
			source := `
				Parent struct {
					name string {
						@validate {
							min_length 1
							max_length 100
						}
					}
				}

				Child struct extends Parent {
					name string {
						@validate {
							min_length 5
							max_length 50
						}
					}
				}
			`
			table, diag := Analyze(source, "test", loader)
			Expect(diag).To(HaveNoDiagnostics())

			childType := table.MustGet("test.Child")
			allFields := resolution.UnifiedFields(childType, table)

			var nameField *resolution.Field
			for i := range allFields {
				if allFields[i].Name == "name" {
					nameField = &allFields[i]
					break
				}
			}
			Expect(nameField).NotTo(BeNil())
			Expect(nameField.Domains).To(HaveKey("validate"))
			validateDomain := nameField.Domains["validate"]
			Expect(validateDomain.Expressions).To(HaveLen(2))
			minLengthExpr, _ := validateDomain.Expressions.Find("min_length")
			Expect(minLengthExpr.Values[0].IntValue).To(Equal(int64(5)))
		})

		It(
			"Should merge domains from parent when child adds new domain",
			func() {
				source := `
				Parent struct {
					key uuid @id
				}

				Child struct extends Parent {
					key uuid? @validate non_nil
				}
			`
				table, diag := Analyze(source, "test", loader)
				Expect(diag).To(HaveNoDiagnostics())

				childType := table.MustGet("test.Child")
				allFields := resolution.UnifiedFields(childType, table)

				var keyField *resolution.Field
				for i := range allFields {
					if allFields[i].Name == "key" {
						keyField = &allFields[i]
						break
					}
				}
				Expect(keyField).NotTo(BeNil())
				Expect(keyField.Optional).To(BeTrue())
				Expect(
					keyField.Domains,
				).To(HaveKey("id"))
				// Inherited from parent
				Expect(keyField.Domains).To(HaveKey("validate")) // Added by child
			},
		)

		It(
			"Should merge expressions within same domain from parent and child",
			func() {
				source := `
				Parent struct {
					name string @validate min_length 1
				}

				Child struct extends Parent {
					name string @validate max_length 100
				}
			`
				table, diag := Analyze(source, "test", loader)
				Expect(diag).To(HaveNoDiagnostics())

				childType := table.MustGet("test.Child")
				allFields := resolution.UnifiedFields(childType, table)

				var nameField *resolution.Field
				for i := range allFields {
					if allFields[i].Name == "name" {
						nameField = &allFields[i]
						break
					}
				}
				Expect(nameField).NotTo(BeNil())
				validateDomain := nameField.Domains["validate"]
				Expect(
					validateDomain.Expressions,
				).To(HaveLen(2))
				// Both min_length and max_length
				exprMap := make(map[string]*resolution.Expression)
				for i := range validateDomain.Expressions {
					expr := &validateDomain.Expressions[i]
					exprMap[expr.Name] = expr
				}
				Expect(exprMap).To(HaveKey("min_length")) // From parent
				Expect(exprMap).To(HaveKey("max_length")) // From child
				Expect(exprMap["min_length"].Values[0].IntValue).To(Equal(int64(1)))
				Expect(exprMap["max_length"].Values[0].IntValue).To(Equal(int64(100)))
			},
		)

		// Multiple inheritance tests
		It(
			"Should parse multiple extends with comma-separated parents",
			func() {
				source := `
				A struct { a string }
				B struct { b string }
				C struct extends A, B { c string }
			`
				table, diag := Analyze(source, "test", loader)
				Expect(diag).To(HaveNoDiagnostics())

				cType := table.MustGet("test.C")
				form, ok := cType.Form.(resolution.StructForm)
				Expect(ok).To(BeTrue())
				Expect(form.Extends).To(HaveLen(2))
				Expect(form.Extends[0].Name).To(Equal("test.A"))
				Expect(form.Extends[1].Name).To(Equal("test.B"))

				allFields := resolution.UnifiedFields(cType, table)
				Expect(allFields).To(HaveLen(3))
				fieldNames := []string{
					allFields[0].Name,
					allFields[1].Name,
					allFields[2].Name,
				}
				Expect(fieldNames).To(ContainElements("a", "b", "c"))
			},
		)

		It(
			"Should reject parents that declare the same field",
			func() {
				source := `
				A struct { shared int32 }
				B struct { shared string }
				C struct extends A, B { }
			`
				_, diag := Analyze(source, "test", loader)
				Expect(diag.Ok()).To(BeFalse())
				Expect(diag.Error()).To(ContainSubstring(
					`struct C inherits field "shared" from both A and B`,
				))
			},
		)

		It(
			"Should accept parents that share a field the child omits",
			func() {
				source := `
				A struct { shared int32 }
				B struct { shared string }
				C struct extends A, B {
					-shared
					c bool
				}
			`
				table, diag := Analyze(source, "test", loader)
				Expect(diag).To(HaveNoDiagnostics())

				allFields := resolution.UnifiedFields(table.MustGet("test.C"), table)
				Expect(allFields).To(HaveLen(1))
				Expect(allFields[0].Name).To(Equal("c"))
			},
		)

		It("Should reject diamond inheritance", func() {
			source := `
				Base struct { base string }
				Left struct extends Base { left string }
				Right struct extends Base { right string }
				Diamond struct extends Left, Right { }
			`
			_, diag := Analyze(source, "test", loader)
			Expect(diag.Ok()).To(BeFalse())
			Expect(diag.Error()).To(ContainSubstring(
				`struct Diamond inherits field "base" from both Left and Right`,
			))
		})

		It(
			"Should accept a diamond over a struct that extends another",
			func() {
				source := `
				Root struct {}
				Mid struct extends Root {}
				Left struct extends Mid { l string }
				Right struct extends Mid { r string }
				Diamond struct extends Left, Right {}
			`
				_, diag := Analyze(source, "test", loader)
				Expect(diag).To(HaveNoDiagnostics())
			},
		)

		It(
			"Should detect circular inheritance with multiple parents",
			func() {
				source := `
				A struct extends C { a string }
				B struct { b string }
				C struct extends A, B { c string }
			`
				_, diag := Analyze(source, "test", loader)
				Expect(diag.Ok()).To(BeFalse())
			},
		)

		It(
			"Should handle type parameters with multiple extends",
			func() {
				source := `
				Generic1 struct<T> { value1 T }
				Generic2 struct<U> { value2 U }
				Combined struct<V> extends Generic1<V>, Generic2<string> {
					combined V
				}
			`
				table, diag := Analyze(source, "test", loader)
				Expect(diag).To(HaveNoDiagnostics())

				cType := table.MustGet("test.Combined")
				allFields := resolution.UnifiedFields(cType, table)
				Expect(allFields).To(HaveLen(3))
			},
		)

		It("Should allow omitting fields from any parent", func() {
			source := `
				A struct {
					a string
					shared string
				}
				B struct { b string }
				C struct extends A, B {
					-shared
					c string
				}
			`
			table, diag := Analyze(source, "test", loader)
			Expect(diag).To(HaveNoDiagnostics())

			cType := table.MustGet("test.C")
			allFields := resolution.UnifiedFields(cType, table)
			fieldNames := make([]string, len(allFields))
			for i, f := range allFields {
				fieldNames[i] = f.Name
			}
			Expect(fieldNames).NotTo(ContainElement("shared"))
			Expect(fieldNames).To(ContainElements("a", "b", "c"))
		})

		It("Should error when omitting field not in any parent", func() {
			source := `
				A struct { a string }
				B struct { b string }
				C struct extends A, B {
					-nonexistent
				}
			`
			_, diag := Analyze(source, "test", loader)
			Expect(diag.Ok()).To(BeFalse())
		})
	})

	Describe("Action Extension", func() {
		findAction := func(table *resolution.Table, qname, name string) resolution.Action {
			GinkgoHelper()
			form, ok := table.MustGet(qname).Form.(resolution.StructForm)
			Expect(ok).To(BeTrue())
			for _, a := range form.Actions {
				if a.Name == name {
					return a
				}
			}
			Fail("action not found: " + name)
			return resolution.Action{}
		}

		It(
			"Should flatten an extended struct's fields into the action payload",
			func() {
				source := `
				Named struct {
					name string
				}

				Schematic struct {
					key uuid

					action Rename extends Named {
						@doc value "renames the schematic"
					}
				}
			`
				table, diag := Analyze(source, "test", loader)
				Expect(diag).To(HaveNoDiagnostics())
				action := findAction(table, "test.Schematic", "Rename")
				Expect(action.Fields).To(HaveLen(1))
				Expect(action.Fields[0].Name).To(Equal("name"))
				Expect(action.Fields[0].Type.Name).To(Equal("string"))
			},
		)

		It(
			"Should prepend inherited fields before the action's own fields",
			func() {
				source := `
				NodeRef struct {
					key      string
					position int32
				}

				Schematic struct {
					id uuid

					action SetNodePosition extends NodeRef {
						animate int32
					}
				}
			`
				table, diag := Analyze(source, "test", loader)
				Expect(diag).To(HaveNoDiagnostics())
				action := findAction(table, "test.Schematic", "SetNodePosition")
				names := make([]string, len(action.Fields))
				for i, f := range action.Fields {
					names[i] = f.Name
				}
				Expect(names).To(Equal([]string{"key", "position", "animate"}))
			},
		)

		It(
			"Should let an action's own field override an inherited field",
			func() {
				source := `
				Base struct {
					value int32
				}

				Container struct {
					key uuid

					action SetValue extends Base {
						value string
					}
				}
			`
				table, diag := Analyze(source, "test", loader)
				Expect(diag).To(HaveNoDiagnostics())
				action := findAction(table, "test.Container", "SetValue")
				Expect(action.Fields).To(HaveLen(1))
				Expect(findField(action.Fields, "value").Type.Name).To(Equal("string"))
			},
		)

		It(
			"Should flatten fields from multiple extended structs",
			func() {
				source := `
				A struct {
					a string
				}
				B struct {
					b string
				}

				Container struct {
					key uuid

					action Combine extends A, B {}
				}
			`
				table, diag := Analyze(source, "test", loader)
				Expect(diag).To(HaveNoDiagnostics())
				action := findAction(table, "test.Container", "Combine")
				names := make([]string, len(action.Fields))
				for i, f := range action.Fields {
					names[i] = f.Name
				}
				Expect(names).To(Equal([]string{"a", "b"}))
			},
		)

		It(
			"Should reject extended structs that declare the same field",
			func() {
				source := `
				A struct {
					a string
				}
				B struct {
					a int32
				}

				Container struct {
					key uuid

					action Combine extends A, B {}
				}
			`
				_, diag := Analyze(source, "test", loader)
				Expect(diag.Ok()).To(BeFalse())
				Expect(diag.Error()).To(ContainSubstring(
					`action Combine inherits field "a" from both A and B`,
				))
			},
		)

		It(
			"Should inherit transitively through the extended struct's own parents",
			func() {
				source := `
				GrandParent struct { a string }
				Parent struct extends GrandParent { b string }

				Container struct {
					key uuid

					action Apply extends Parent {
						c string
					}
				}
			`
				table, diag := Analyze(source, "test", loader)
				Expect(diag).To(HaveNoDiagnostics())
				action := findAction(table, "test.Container", "Apply")
				names := make([]string, len(action.Fields))
				for i, f := range action.Fields {
					names[i] = f.Name
				}
				Expect(names).To(Equal([]string{"a", "b", "c"}))
			},
		)

		It(
			"Should substitute type arguments when extending a generic struct",
			func() {
				source := `
				Box struct<T extends record> {
					data T
				}

				Details struct {
					message string
				}

				Container struct {
					key uuid

					action Load extends Box<Details> {}
				}
			`
				table, diag := Analyze(source, "test", loader)
				Expect(diag).To(HaveNoDiagnostics())
				action := findAction(table, "test.Container", "Load")
				Expect(action.Fields).To(HaveLen(1))
				Expect(action.Fields[0].Name).To(Equal("data"))
				Expect(action.Fields[0].Type.Name).To(Equal("test.Details"))
			},
		)

		It(
			"Should substitute a defaulted type parameter of an extended struct",
			func() {
				source := `
				Box struct<T = string> {
					data T
				}

				Container struct {
					key uuid

					action Load extends Box {}
				}
			`
				table, diag := Analyze(source, "test", loader)
				Expect(diag).To(HaveNoDiagnostics())
				action := findAction(table, "test.Container", "Load")
				Expect(action.Fields).To(HaveLen(1))
				Expect(action.Fields[0].Type.IsTypeParam()).To(BeFalse())
				Expect(action.Fields[0].Type.Name).To(Equal("string"))
			},
		)

		It(
			"Should error when an action extends an unresolved type",
			func() {
				source := `
				Container struct {
					key uuid

					action Apply extends Missing {}
				}
			`
				_, diag := Analyze(source, "test", loader)
				Expect(diag.Ok()).To(BeFalse())
				Expect(diag.Error()).To(ContainSubstring("extends unresolved type"))
			},
		)

		It(
			"Should error when an action extends a non-struct type",
			func() {
				source := `
				Color enum {
					red = 0
					green = 1
				}

				Container struct {
					key uuid

					action Apply extends Color {}
				}
			`
				_, diag := Analyze(source, "test", loader)
				Expect(diag.Ok()).To(BeFalse())
				Expect(diag.Error()).To(ContainSubstring("extends non-struct type"))
			},
		)

		It(
			"Should error when extending a generic struct without type arguments",
			func() {
				source := `
				Box struct<T extends record> {
					data T
				}

				Container struct {
					key uuid

					action Load extends Box {}
				}
			`
				_, diag := Analyze(source, "test", loader)
				Expect(diag.Ok()).To(BeFalse())
				Expect(diag.Error()).To(ContainSubstring("type arguments"))
			},
		)

		Context("aliased payloads", func() {
			It(
				"Should resolve the aliased struct and take its doc",
				func() {
					source := `
					Set struct {
						path string[]

						@doc value "replaces the value at a path."
					}

					Container struct {
						key uuid

						action Set = Set
					}
				`
					table, diag := Analyze(source, "test", loader)
					Expect(diag).To(HaveNoDiagnostics())
					action := findAction(table, "test.Container", "Set")
					Expect(action.IsAlias()).To(BeTrue())
					Expect(action.Alias.Name).To(Equal("test.Set"))
					Expect(action.Fields).To(BeEmpty())
					Expect(doc.Get(action.Domains)).
						To(Equal("replaces the value at a path."))
				},
			)

			It(
				"Should keep an alias's own doc in place of its struct's doc",
				func() {
					source := `
					Set struct {
						path string[]

						@doc value "replaces the value at a path."
					}

					Container struct {
						key uuid

						action Set = Set {
							@doc value "replaces the value at a path in the cells."
						}
					}
				`
					table, diag := Analyze(source, "test", loader)
					Expect(diag).To(HaveNoDiagnostics())
					action := findAction(table, "test.Container", "Set")
					Expect(action.Alias.Name).To(Equal("test.Set"))
					Expect(doc.Get(action.Domains)).
						To(Equal("replaces the value at a path in the cells."))
					set := MustBeOK(table.Get("test.Set"))
					Expect(doc.Get(set.Domains)).
						To(Equal("replaces the value at a path."))
				},
			)

			It("Should reject an alias of a type that is not a struct", func() {
				source := `
					Color enum {
						red = 0
					}

					Container struct {
						key uuid

						action Paint = Color
					}
				`
				_, diag := Analyze(source, "test", loader)
				Expect(diag.Ok()).To(BeFalse())
				Expect(diag.Error()).To(ContainSubstring(
					"action Paint of Container must alias a struct, got test.Color",
				))
			})

			It("Should reject an alias of a generic struct", func() {
				source := `
					Box struct<T = string> {
						data T
					}

					Container struct {
						key uuid

						action Load = Box
					}
				`
				_, diag := Analyze(source, "test", loader)
				Expect(diag.Ok()).To(BeFalse())
				Expect(diag.Error()).To(ContainSubstring(
					"action Load of Container cannot alias generic struct test.Box, " +
						"because an alias takes no type arguments",
				))
			})

			It(
				"Should reject an alias of a struct alias with bound type arguments",
				func() {
					source := `
					Box struct<T> {
						data T
					}

					StringBox = Box<string>

					Container struct {
						key uuid

						action Load = StringBox
					}
				`
					_, diag := Analyze(source, "test", loader)
					Expect(diag.Ok()).To(BeFalse())
					Expect(diag.Error()).To(ContainSubstring(
						"action Load of Container cannot alias generic struct test.Box",
					))
				},
			)

			It("Should reject an alias of an array", func() {
				source := `
					Set struct {
						path string[]
					}

					Container struct {
						key uuid

						action Set = Set[]
					}
				`
				_, diag := Analyze(source, "test", loader)
				Expect(diag.Ok()).To(BeFalse())
				Expect(diag.Error()).To(ContainSubstring(
					`action Set: the alias target must be a plain struct reference, ` +
						`got "Set[]"`,
				))
			})

			It("Should reject two actions that alias the same struct", func() {
				source := `
					Set struct {
						path string[]
					}

					Container struct {
						key uuid

						action Set = Set

						action Replace = Set
					}
				`
				_, diag := Analyze(source, "test", loader)
				Expect(diag.Ok()).To(BeFalse())
				Expect(diag.Error()).To(ContainSubstring(
					"actions Set and Replace of Container both alias test.Set",
				))
			})
		})
	})

	Describe("Union Actions", func() {
		It("Should collect and resolve the actions of a union", func() {
			source := `
				Base struct {
					key uuid
				}

				Point struct {
					x float64
				}

				Shape union on type extends Base {
					circle {
						radius float64
					}
					square {}

					action Rename {
						name string
					}

					action Place {
						at Point
					}
				}
			`
			table, diag := Analyze(source, "test", loader)
			Expect(diag).To(HaveNoDiagnostics())
			actions := table.MustGet("test.Shape").Actions()
			Expect(actions).To(HaveLen(2))
			Expect(actions[0].Name).To(Equal("Rename"))
			Expect(actions[1].Name).To(Equal("Place"))
			Expect(actions[1].Fields[0].Type.Name).To(Equal("test.Point"))
		})

		It(
			"Should flatten an extended struct's fields into a union action",
			func() {
				source := `
				Named struct {
					name string
				}

				Shape union on type {
					circle {}

					action Rename extends Named {
						extra int32
					}
				}
			`
				table, diag := Analyze(source, "test", loader)
				Expect(diag).To(HaveNoDiagnostics())
				action := table.MustGet("test.Shape").Actions()[0]
				names := make([]string, len(action.Fields))
				for i, f := range action.Fields {
					names[i] = f.Name
				}
				Expect(names).To(Equal([]string{"name", "extra"}))
			},
		)

		It(
			"Should error when a union action extends a non-struct type",
			func() {
				source := `
				Kind enum {
					a = "a"
				}

				Shape union on type {
					circle {}

					action Apply extends Kind {}
				}
			`
				_, diag := Analyze(source, "test", loader)
				Expect(diag.Ok()).To(BeFalse())
				Expect(diag.Error()).To(ContainSubstring("extends non-struct type"))
			},
		)

		It(
			"Should point an action in an inline variant to the union body",
			func() {
				source := `
				Shape union on type {
					circle {
						action Grow {
							by float64
						}
					}
				}
			`
				_, diag := Analyze(source, "test", loader)
				Expect(diag.Ok()).To(BeFalse())
				Expect(diag.Error()).To(ContainSubstring(
					"declare actions in the union body",
				))
			},
		)
	})

	Describe("TypeDef", func() {
		It("Should analyze a distinct type (primitive alias)", func() {
			// Grammar: IDENT qualifiedIdent (no 'type' keyword or '=')
			source := `
				ChannelKey uint32
			`
			table, diag := Analyze(source, "channel", loader)
			Expect(diag).To(HaveNoDiagnostics())

			channelKeyType := table.MustGet("channel.ChannelKey")
			form, ok := channelKeyType.Form.(resolution.DistinctForm)
			Expect(ok).To(BeTrue())
			Expect(form.Base.Name).To(Equal("uint32"))
		})

		It("Should analyze a struct alias", func() {
			source := `
				Position struct {
					x float64
					y float64
				}

				Point = Position
			`
			table, diag := Analyze(source, "geo", loader)
			Expect(diag).To(HaveNoDiagnostics())

			pointType := table.MustGet("geo.Point")
			form, ok := pointType.Form.(resolution.AliasForm)
			Expect(ok).To(BeTrue())
			Expect(form.Target.Name).To(Equal("geo.Position"))
		})

		It("Should analyze an array type definition", func() {
			source := `
				Param struct {
					name string
					value record?
				}

				Params Param[]
			`
			table, diag := Analyze(source, "ir", loader)
			Expect(diag).To(HaveNoDiagnostics())

			paramsType := table.MustGet("ir.Params")
			form, ok := paramsType.Form.(resolution.DistinctForm)
			Expect(ok).To(BeTrue())
			Expect(form.Base.Name).To(Equal("Array"))
			Expect(form.Base.TypeArgs).To(HaveLen(1))
			Expect(form.Base.TypeArgs[0].Name).To(Equal("ir.Param"))
		})

		It("Should analyze an alias to an array type", func() {
			source := `
				Stratum = string[]
			`
			table, diag := Analyze(source, "ir", loader)
			Expect(diag).To(HaveNoDiagnostics())

			stratumType := table.MustGet("ir.Stratum")
			form, ok := stratumType.Form.(resolution.AliasForm)
			Expect(ok).To(BeTrue())
			// The target should be Array with type arg string
			Expect(form.Target.Name).To(Equal("Array"))
			Expect(form.Target.TypeArgs).To(HaveLen(1))
			Expect(form.Target.TypeArgs[0].Name).To(Equal("string"))
		})
	})

	Describe("Generics", func() {
		It("Should parse generic struct with type parameter", func() {
			source := `
				Container struct<T> {
					value T
				}
			`
			table, diag := Analyze(source, "test", loader)
			Expect(diag).To(HaveNoDiagnostics())

			containerType := table.MustGet("test.Container")
			form, ok := containerType.Form.(resolution.StructForm)
			Expect(ok).To(BeTrue())
			Expect(form.IsGeneric()).To(BeTrue())
			Expect(form.TypeParams).To(HaveLen(1))
			Expect(form.TypeParams[0].Name).To(Equal("T"))

			valueField, _ := form.Field("value")
			Expect(valueField.Type.IsTypeParam()).To(BeTrue())
			Expect(valueField.Type.TypeParam.Name).To(Equal("T"))
		})

		It(
			"Should parse generic struct with constrained type parameter",
			func() {
				source := `
				NumberContainer struct<T extends int32> {
					value T
				}
			`
				table, diag := Analyze(source, "test", loader)
				Expect(diag).To(HaveNoDiagnostics())

				containerType := table.MustGet("test.NumberContainer")
				form, ok := containerType.Form.(resolution.StructForm)
				Expect(ok).To(BeTrue())
				Expect(form.TypeParams[0].Constraint).NotTo(BeNil())
				Expect(form.TypeParams[0].Constraint.Name).To(Equal("int32"))
			},
		)

		It(
			"Should resolve comparable constraint without warnings",
			func() {
				source := `
				State struct<R extends comparable> {
					resource R
					name string
				}
			`
				table, diag := Analyze(source, "test", loader)
				Expect(diag).To(HaveNoDiagnostics())

				stateType := table.MustGet("test.State")
				form, ok := stateType.Form.(resolution.StructForm)
				Expect(ok).To(BeTrue())
				Expect(form.TypeParams[0].Constraint).NotTo(BeNil())
				Expect(form.TypeParams[0].Constraint.Name).To(Equal("comparable"))
			},
		)

		It(
			"Should resolve numeric constraint with numeric default without warnings",
			func() {
				source := `
				Bounds struct<T extends numeric = float64> {
					lower T
					upper T
				}
			`
				table, diag := Analyze(source, "test", loader)
				Expect(diag).To(HaveNoDiagnostics())

				boundsType := table.MustGet("test.Bounds")
				form, ok := boundsType.Form.(resolution.StructForm)
				Expect(ok).To(BeTrue())
				Expect(form.TypeParams[0].Constraint).NotTo(BeNil())
				Expect(form.TypeParams[0].Constraint.Name).To(Equal("numeric"))
				Expect(form.TypeParams[0].Default).NotTo(BeNil())
				Expect(form.TypeParams[0].Default.Name).To(Equal("float64"))
			},
		)

		It("Should resolve the default of an alias type parameter", func() {
			source := `
				Bar struct {
					x int32
				}
				Box struct<T> {
					value T
				}
				Holder<T = Bar> = Box<T>
			`
			table, diag := Analyze(source, "test", loader)
			Expect(diag).To(HaveNoDiagnostics())
			form, ok := table.MustGet("test.Holder").Form.(resolution.AliasForm)
			Expect(ok).To(BeTrue())
			Expect(form.TypeParams[0].Default.Name).To(Equal("test.Bar"))
		})

		It(
			"Should reject an alias type parameter default that does not resolve",
			func() {
				source := `
				Box struct<T> {
					value T
				}
				Holder<T = Missing> = Box<T>
			`
				_, diag := Analyze(source, "test", loader)
				Expect(diag.String()).To(ContainSubstring("unresolved type: Missing"))
			},
		)

		It("Should reject numeric constraint without a default", func() {
			source := `
				Bounds struct<T extends numeric> {
					lower T
					upper T
				}
			`
			_, diag := Analyze(source, "test", loader)
			Expect(diag.Ok()).To(BeFalse())
			Expect(diag.String()).To(ContainSubstring("requires a default"))
		})

		It(
			"Should reject numeric constraint with non-numeric default",
			func() {
				source := `
				Bounds struct<T extends numeric = string> {
					lower T
					upper T
				}
			`
				_, diag := Analyze(source, "test", loader)
				Expect(diag.Ok()).To(BeFalse())
				Expect(diag.String()).To(ContainSubstring("non-numeric default"))
			},
		)

		DescribeTable(
			"Should reject a required type parameter after an omittable one",
			func(params string) {
				source := `Pair struct<` + params + `> {
					a A
					b B
				}`
				_, diag := Analyze(source, "test", loader)
				Expect(diag.Ok()).To(BeFalse())
				Expect(diag.String()).To(ContainSubstring(
					"required type parameter B of Pair cannot follow optional or " +
						"defaulted type parameter A",
				))
			},
			Entry("optional", "A?, B"),
			Entry("defaulted", "A = string, B"),
		)

		It(
			"Should accept omittable type parameters after required ones",
			func() {
				source := `Pair struct<A, B?> {
					a A
					b B
				}`
				_, diag := Analyze(source, "test", loader)
				Expect(diag).To(HaveNoDiagnostics())
			},
		)

		It(
			"Should parse generic struct with default type parameter",
			func() {
				source := `
				Container struct<T = string> {
					value T
				}
			`
				table, diag := Analyze(source, "test", loader)
				Expect(diag).To(HaveNoDiagnostics())

				containerType := table.MustGet("test.Container")
				form, ok := containerType.Form.(resolution.StructForm)
				Expect(ok).To(BeTrue())
				Expect(form.TypeParams[0].Default).NotTo(BeNil())
				Expect(form.TypeParams[0].Default.Name).To(Equal("string"))
			},
		)

		DescribeTable(
			"Should bind an omitted optional type argument to nil",
			func(ref string, want []string) {
				source := `
				Box struct<T?> {
					value T?
				}
				Pair struct<A?, B?> {
					a A?
					b B?
				}
				Task struct<T?, C = string> {
					value  T?
					config C
				}
				Crate<T?> = Box<T>

				Wrapper struct {
					value ` + ref + `
				}
			`
				table, diag := Analyze(source, "test", loader)
				Expect(diag).To(HaveNoDiagnostics())
				form, ok := table.MustGet("test.Wrapper").Form.(resolution.StructForm)
				Expect(ok).To(BeTrue())
				typeArgs := findField(form.Fields, "value").Type.TypeArgs
				got := make([]string, len(typeArgs))
				for i, arg := range typeArgs {
					got[i] = arg.Name
				}
				Expect(got).To(Equal(want))
			},
			Entry("a bare struct", "Box", []string{"nil"}),
			Entry("a bound struct", "Box<string>", []string{"string"}),
			Entry("a partly bound struct", "Pair<string>", []string{"string", "nil"}),
			Entry(
				"a struct whose later parameter has a default",
				"Task",
				[]string{"nil"},
			),
			Entry("a bare alias", "Crate", []string{"nil"}),
		)

		It("Should parse struct with generic field type", func() {
			source := `
				Container struct<T> {
					value T
				}

				Wrapper struct {
					container Container<string>
				}
			`
			table, diag := Analyze(source, "test", loader)
			Expect(diag).To(HaveNoDiagnostics())

			wrapperType := table.MustGet("test.Wrapper")
			form, ok := wrapperType.Form.(resolution.StructForm)
			Expect(ok).To(BeTrue())
			containerField, _ := form.Field("container")
			Expect(containerField.Type.Name).To(Equal("test.Container"))
			Expect(containerField.Type.TypeArgs).To(HaveLen(1))
			Expect(containerField.Type.TypeArgs[0].Name).To(Equal("string"))
		})

		It(
			"Should preserve type params on fields with constraints and defaults",
			func() {
				source := `
				Task struct<
					Type extends string = string,
					Config extends record = record
				> {
					name   string
					type   Type
					config Config
				}
			`
				table, diag := Analyze(source, "test", loader)
				Expect(diag).To(HaveNoDiagnostics())

				taskType := table.MustGet("test.Task")
				form, ok := taskType.Form.(resolution.StructForm)
				Expect(ok).To(BeTrue())

				// Verify type params are set up correctly
				Expect(form.IsGeneric()).To(BeTrue())
				Expect(form.TypeParams).To(HaveLen(2))
				Expect(form.TypeParams[0].Name).To(Equal("Type"))
				Expect(form.TypeParams[0].Constraint).NotTo(BeNil())
				Expect(form.TypeParams[0].Constraint.Name).To(Equal("string"))
				Expect(form.TypeParams[0].Default).NotTo(BeNil())
				Expect(form.TypeParams[0].Default.Name).To(Equal("string"))

				// Verify 'name' field is NOT a type param
				nameField := MustBeOK(form.Field("name"))
				Expect(nameField.Type.IsTypeParam()).To(BeFalse())
				Expect(nameField.Type.Name).To(Equal("string"))

				// Verify 'type' field IS a type param reference
				typeField := MustBeOK(form.Field("type"))
				Expect(
					typeField.Type.IsTypeParam(),
				).To(BeTrue(), "type field should be a type param")
				Expect(
					typeField.Type.TypeParam,
				).NotTo(BeNil(), "type field TypeParam should not be nil")
				Expect(typeField.Type.TypeParam.Name).To(Equal("Type"))
				Expect(typeField.Type.TypeParam.Constraint).NotTo(BeNil())
				Expect(typeField.Type.TypeParam.Constraint.Name).To(Equal("string"))

				// Verify 'config' field IS a type param reference
				configField := MustBeOK(form.Field("config"))
				Expect(
					configField.Type.IsTypeParam(),
				).To(BeTrue(), "config field should be a type param")
				Expect(
					configField.Type.TypeParam,
				).NotTo(BeNil(), "config field TypeParam should not be nil")
				Expect(configField.Type.TypeParam.Name).To(Equal("Config"))
				Expect(configField.Type.TypeParam.Constraint).NotTo(BeNil())
				Expect(configField.Type.TypeParam.Constraint.Name).To(Equal("record"))
			},
		)

		It(
			"Should preserve type params in UnifiedFields for generic structs",
			func() {
				source := `
				Task struct<
					Type extends string = string,
					Config extends record = record
				> {
					name   string
					type   Type
					config Config
				}
			`
				table, diag := Analyze(source, "test", loader)
				Expect(diag).To(HaveNoDiagnostics())

				taskType := table.MustGet("test.Task")

				// Test UnifiedFields - this is what the TS plugin uses
				unifiedFields := resolution.UnifiedFields(taskType, table)
				Expect(unifiedFields).To(HaveLen(3))

				// Find the type field in unified fields
				var typeField, configField resolution.Field
				for _, f := range unifiedFields {
					if f.Name == "type" {
						typeField = f
					}
					if f.Name == "config" {
						configField = f
					}
				}

				// Verify 'type' field preserves TypeParam through UnifiedFields
				Expect(
					typeField.Type.IsTypeParam(),
				).To(BeTrue(), "type field should be a type param after UnifiedFields")
				Expect(
					typeField.Type.TypeParam,
				).NotTo(BeNil(), "type field TypeParam should not be nil after UnifiedFields")
				Expect(typeField.Type.TypeParam.Name).To(Equal("Type"))

				// Verify 'config' field preserves TypeParam through UnifiedFields
				Expect(
					configField.Type.IsTypeParam(),
				).To(BeTrue(), "config field should be a type param after UnifiedFields")
				Expect(
					configField.Type.TypeParam,
				).NotTo(BeNil(), "config field TypeParam should not be nil after UnifiedFields")
				Expect(configField.Type.TypeParam.Name).To(Equal("Config"))
			},
		)
	})

	Describe("Map Types", func() {
		It("Should parse map type", func() {
			source := `
				Config struct {
					settings Map<string, record>
				}
			`
			table, diag := Analyze(source, "test", loader)
			Expect(diag).To(HaveNoDiagnostics())

			configType := table.MustGet("test.Config")
			form, ok := configType.Form.(resolution.StructForm)
			Expect(ok).To(BeTrue())
			settingsField, _ := form.Field("settings")
			Expect(settingsField.Type.Name).To(Equal("Map"))
			Expect(settingsField.Type.TypeArgs).To(HaveLen(2))
			Expect(settingsField.Type.TypeArgs[0].Name).To(Equal("string"))
			Expect(settingsField.Type.TypeArgs[1].Name).To(Equal("record"))
		})

		It(
			"Should keep an array inside a map or a type argument",
			func() {
				source := `
				Box struct<T> {
					value T
				}

				Config struct {
					ports  map<string, uint16[]>
					pairs  map<string, uint8[2]>
					boxed  Box<string[]>
				}
			`
				table, diag := Analyze(source, "test", loader)
				Expect(diag).To(HaveNoDiagnostics())
				form, ok := table.MustGet("test.Config").Form.(resolution.StructForm)
				Expect(ok).To(BeTrue())

				ports, _ := form.Field("ports")
				Expect(ports.Type.TypeArgs[1].Name).To(Equal("Array"))
				Expect(ports.Type.TypeArgs[1].ArraySize).To(BeNil())
				Expect(ports.Type.TypeArgs[1].TypeArgs[0].Name).To(Equal("uint16"))

				pairs, _ := form.Field("pairs")
				Expect(pairs.Type.TypeArgs[1].Name).To(Equal("Array"))
				Expect(
					pairs.Type.TypeArgs[1].ArraySize,
				).To(HaveValue(BeEquivalentTo(2)))

				boxed, _ := form.Field("boxed")
				Expect(boxed.Type.TypeArgs[0].Name).To(Equal("Array"))
				Expect(boxed.Type.TypeArgs[0].TypeArgs[0].Name).To(Equal("string"))
			},
		)

		It(
			"Should keep an array on a type parameter constraint and default",
			func() {
				source := `
				Box struct<T extends uint16[], U = uint8[2]> {
					a T
					b U
				}
			`
				table, diag := Analyze(source, "test", loader)
				Expect(diag).To(HaveNoDiagnostics())
				form, ok := table.MustGet("test.Box").Form.(resolution.StructForm)
				Expect(ok).To(BeTrue())
				Expect(form.TypeParams).To(HaveLen(2))
				constraint := form.TypeParams[0].Constraint
				Expect(constraint.Name).To(Equal("Array"))
				Expect(constraint.TypeArgs[0].Name).To(Equal("uint16"))
				def := form.TypeParams[1].Default
				Expect(def.Name).To(Equal("Array"))
				Expect(def.ArraySize).To(HaveValue(BeEquivalentTo(2)))
			},
		)

		It("Should reject an array as a union variant", func() {
			source := `
				Line struct {
					a string
				}

				Shape union on kind {
					lines Line[]
				}
			`
			_, diag := Analyze(source, "test", loader)
			Expect(diag.Ok()).To(BeFalse())
			Expect(diag.String()).To(ContainSubstring(
				`union Shape variant "lines" must reference a struct type`,
			))
		})

		DescribeTable(
			"Should reject an optional type argument",
			func(fieldType, arg string) {
				source := `
				Box struct<T> {
					value T
				}

				Config struct {
					value ` + fieldType + `
				}
			`
				_, diag := Analyze(source, "test", loader)
				Expect(diag.Ok()).To(BeFalse())
				Expect(diag.String()).To(ContainSubstring(
					"type argument " + arg + " cannot be optional",
				))
			},
			Entry("map value", "map<string, uint8[]?>", "uint8[]?"),
			Entry("map key", "map<string?, uint8>", "string?"),
			Entry(
				"nested map",
				"map<string, map<string, int32>?>",
				"map<string,int32>?",
			),
			Entry("generic argument", "Box<string?>", "string?"),
			Entry("argument in a map", "map<string, Box<int32?>>", "int32?"),
		)

		DescribeTable(
			"Should reject an explicit type argument for a defaulted type parameter",
			func(decl string) {
				source := `
				Box struct<T = uint8[2]> {
					value T
				}

				Pair struct<K, V = string> {
					key   K
					value V
				}

				` + decl
				_, diag := Analyze(source, "test", loader)
				Expect(diag.Ok()).To(BeFalse())
				Expect(diag.String()).To(ContainSubstring(
					"cannot take a type argument for defaulted type parameter",
				))
			},
			Entry("field", "Config struct {\n\tvalue Box<uint8[3]>\n}"),
			Entry(
				"argument equal to the default",
				"Config struct {\n\tvalue Box<uint8[2]>\n}",
			),
			Entry("second parameter", "Config struct {\n\tvalue Pair<int32, int64>\n}"),
			Entry("nested argument", "Config struct {\n\tvalue Box<uint8[3]>[]\n}"),
			Entry("alias", "Wide = Box<uint8[3]>"),
			Entry("extends", "Wide struct extends Box<uint8[3]> {}"),
			Entry(
				"pass-through of a parameter without a default",
				"Wrap struct<U> {\n\tbox Box<U>\n}",
			),
			Entry(
				"pass-through of a parameter with another default",
				"Wrap struct<U = uint8[3]> {\n\tbox Box<U>\n}",
			),
		)

		DescribeTable(
			"Should allow a pass-through of a parameter with the same default",
			func(def string) {
				source := `
				Details struct<Data? = ` + def + `> {
					data Data
				}

				Status<Data? = ` + def + `> = Details<Data>

				Info struct {
					name string
				}
			`
				_, diag := Analyze(source, "test", loader)
				Expect(diag).To(HaveNoDiagnostics())
			},
			Entry("primitive", "record"),
			Entry("struct declared later", "Info"),
			Entry("fixed-size array", "uint8[2]"),
		)

		It("Should allow an omitted argument for a defaulted type parameter", func() {
			source := `
				Pair struct<K, V = string> {
					key   K
					value V
				}

				Config struct {
					value Pair<int32>
				}
			`
			_, diag := Analyze(source, "test", loader)
			Expect(diag).To(HaveNoDiagnostics())
		})

		DescribeTable(
			"Should reject an optional marker outside a field",
			func(decl, message string) {
				source := `
				Base struct {
					name string
				}

				Box struct<T> {
					value T
				}

				Kind enum {
					a = "a"
				}

				` + decl
				_, diag := Analyze(source, "test", loader)
				Expect(diag.Ok()).To(BeFalse())
				Expect(diag.String()).To(ContainSubstring(
					message + " cannot be optional: only a field can be absent",
				))
			},
			Entry(
				"struct extends",
				"Child struct extends Base? {\n}",
				"extended type Base?",
			),
			Entry("alias target", "Alias = Base?", "alias target Base?"),
			Entry(
				"type parameter constraint",
				"Wrap struct<T extends Base?> {\n value T\n}",
				"type parameter constraint Base?",
			),
			Entry(
				"type parameter default",
				"Wrap struct<T = Base?> {\n value T\n}",
				"type parameter default Base?",
			),
			Entry("base type", "Key uint32?", "base type uint32?"),
			Entry(
				"named variant type",
				"Shape union on type {\n base Base?\n}",
				"variant type Base?",
			),
			Entry(
				"union extends",
				"Shape union on type extends Base? {\n base Base\n}",
				"extended type Base?",
			),
			Entry(
				"inline variant extends",
				"Shape union on type {\n base extends Base? {}\n}",
				"extended type Base?",
			),
			Entry(
				"enum extends",
				"More enum extends Kind? {\n b = \"b\"\n}",
				"extended type Kind?",
			),
			Entry(
				"action extends",
				"Thing struct {\n action Rename extends Base? {}\n}",
				"extended type Base?",
			),
		)

		It("Should keep an optional marker on a field", func() {
			source := `
				Box struct<T> {
					value T
				}

				Config struct {
					name   string?
					box    Box<string>?
					lookup map<string, int32>?
				}
			`
			table, diag := Analyze(source, "test", loader)
			Expect(diag).To(HaveNoDiagnostics())
			form, ok := table.MustGet("test.Config").Form.(resolution.StructForm)
			Expect(ok).To(BeTrue())
			for _, name := range []string{"name", "box", "lookup"} {
				field := MustBeOK(form.Field(name))
				Expect(field.Optional).To(BeTrue(), name)
			}
		})
	})

	Describe("Recursive Types", func() {
		It("Should detect recursive struct", func() {
			source := `
				Node struct {
					value string
					children Node[]
				}
			`
			table, diag := Analyze(source, "test", loader)
			Expect(diag).To(HaveNoDiagnostics())

			nodeType := table.MustGet("test.Node")
			form, ok := nodeType.Form.(resolution.StructForm)
			Expect(ok).To(BeTrue())
			Expect(form.IsRecursive).To(BeTrue())
		})

		It("Should detect non-recursive struct", func() {
			source := `
				Simple struct {
					value string
					count int32
				}
			`
			table, diag := Analyze(source, "test", loader)
			Expect(diag).To(HaveNoDiagnostics())

			simpleType := table.MustGet("test.Simple")
			form, ok := simpleType.Form.(resolution.StructForm)
			Expect(ok).To(BeTrue())
			Expect(form.IsRecursive).To(BeFalse())
		})

		It(
			"Should detect mutual recursion through struct fields",
			func() {
				source := `
				A struct {
					b B?
				}
				B struct {
					a A?
				}
			`
				table, diag := Analyze(source, "test", loader)
				Expect(diag).To(HaveNoDiagnostics())

				aForm, ok := table.MustGet("test.A").Form.(resolution.StructForm)
				Expect(ok).To(BeTrue())
				bForm, ok := table.MustGet("test.B").Form.(resolution.StructForm)
				Expect(ok).To(BeTrue())
				Expect(aForm.IsRecursive).To(BeTrue())
				Expect(bForm.IsRecursive).To(BeTrue())
			},
		)

		It(
			"Should detect mutual recursion through a distinct array wrapper",
			func() {
				source := `
				A struct {
					bs Bs
				}
				B struct {
					a A?
				}
				Bs B[]
			`
				table, diag := Analyze(source, "test", loader)
				Expect(diag).To(HaveNoDiagnostics())

				aForm, ok := table.MustGet("test.A").Form.(resolution.StructForm)
				Expect(ok).To(BeTrue())
				bForm, ok := table.MustGet("test.B").Form.(resolution.StructForm)
				Expect(ok).To(BeTrue())
				Expect(aForm.IsRecursive).To(BeTrue())
				Expect(bForm.IsRecursive).To(BeTrue())
			},
		)

		It(
			"Should detect mutual recursion through an alias wrapper",
			func() {
				source := `
				A struct {
					bs Bs
				}
				B struct {
					a A?
				}
				Bs = B[]
			`
				table, diag := Analyze(source, "test", loader)
				Expect(diag).To(HaveNoDiagnostics())

				aForm, ok := table.MustGet("test.A").Form.(resolution.StructForm)
				Expect(ok).To(BeTrue())
				bForm, ok := table.MustGet("test.B").Form.(resolution.StructForm)
				Expect(ok).To(BeTrue())
				Expect(aForm.IsRecursive).To(BeTrue())
				Expect(bForm.IsRecursive).To(BeTrue())
			},
		)

		It(
			"Should detect mutual recursion through a distinct struct wrapper",
			func() {
				source := `
				A struct {
					b BWrap?
				}
				B struct {
					a A?
				}
				BWrap B
			`
				table, diag := Analyze(source, "test", loader)
				Expect(diag).To(HaveNoDiagnostics())

				aForm, ok := table.MustGet("test.A").Form.(resolution.StructForm)
				Expect(ok).To(BeTrue())
				bForm, ok := table.MustGet("test.B").Form.(resolution.StructForm)
				Expect(ok).To(BeTrue())
				Expect(aForm.IsRecursive).To(BeTrue())
				Expect(bForm.IsRecursive).To(BeTrue())
			},
		)
	})

	Describe("Field Defaults", func() {
		defaultOf := func(fieldDecl string) *resolution.ExpressionValue {
			GinkgoHelper()
			source := "Mode enum {\n\texclusive = \"Exclusive\"\n}\n\n" +
				"Item struct {\n\t" + fieldDecl + "\n}\n"
			table, diag := Analyze(source, "test", loader)
			Expect(diag).To(HaveNoDiagnostics())
			form, ok := table.MustGet("test.Item").Form.(resolution.StructForm)
			Expect(ok).To(BeTrue())
			Expect(form.Fields).To(HaveLen(1))
			return form.Fields[0].Default
		}

		DescribeTable(
			"Should populate Field.Default from an inline = value",
			func(fieldDecl string, expected resolution.ExpressionValue) {
				def := defaultOf(fieldDecl)
				Expect(def).NotTo(BeNil())
				Expect(*def).To(Equal(expected))
			},
			Entry("int", "count int32 = 5",
				resolution.ExpressionValue{Kind: resolution.ValueKindInt, IntValue: 5}),
			Entry(
				"float",
				"ratio float64 = 1.5",
				resolution.ExpressionValue{
					Kind:       resolution.ValueKindFloat,
					FloatValue: 1.5,
				},
			),
			Entry(
				"string",
				"name string = \"untitled\"",
				resolution.ExpressionValue{
					Kind:        resolution.ValueKindString,
					StringValue: "untitled",
				},
			),
			Entry(
				"bool",
				"active bool = false",
				resolution.ExpressionValue{
					Kind:      resolution.ValueKindBool,
					BoolValue: false,
				},
			),
			Entry(
				"ident",
				"key string = create",
				resolution.ExpressionValue{
					Kind:       resolution.ValueKindIdent,
					IdentValue: "create",
				},
			),
			Entry(
				"qualified ident",
				"mode Mode = test.ModeExclusive",
				resolution.ExpressionValue{
					Kind:       resolution.ValueKindIdent,
					IdentValue: "test.ModeExclusive",
				},
			),
		)

		It(
			"Should reject a field that is both optional and defaulted",
			func() {
				source := "Item struct {\n\tname string? = \"\"\n}\n"
				_, diag := Analyze(source, "test", loader)
				Expect(diag.Error()).To(ContainSubstring("both nullable"))
			},
		)

		It(
			"Should leave Default nil when no default is declared",
			func() {
				Expect(defaultOf("count int32")).To(BeNil())
			},
		)

		It("Should accept a default alongside a field body", func() {
			def := defaultOf(
				"count int32 = 7 {\n\t\t@doc value \"is a counter.\"\n\t}",
			)
			Expect(def).NotTo(BeNil())
			Expect(def.Kind).To(Equal(resolution.ValueKindInt))
			Expect(def.IntValue).To(Equal(int64(7)))
		})

		It("Should collect an empty array default", func() {
			def := defaultOf("vals float64[] = []")
			Expect(def).NotTo(BeNil())
			Expect(def.Kind).To(Equal(resolution.ValueKindArray))
			Expect(def.Elements).To(BeEmpty())
		})

		It(
			"Should collect a populated array default with element values",
			func() {
				def := defaultOf("vals float64[] = [1.5, 2.5]")
				Expect(def).NotTo(BeNil())
				Expect(def.Kind).To(Equal(resolution.ValueKindArray))
				Expect(def.Elements).To(HaveLen(2))
				Expect(
					def.Elements[0],
				).To(Equal(resolution.ExpressionValue{Kind: resolution.ValueKindFloat, FloatValue: 1.5}))
				Expect(
					def.Elements[1],
				).To(Equal(resolution.ExpressionValue{Kind: resolution.ValueKindFloat, FloatValue: 2.5}))
			},
		)

		It(
			"Should accept a fixed-size array default of the array's size",
			func() {
				def := defaultOf("coords float64[3] = [1.5, 2.5, 3.5]")
				Expect(def.Elements).To(HaveLen(3))
			},
		)

		DescribeTable(
			"Should reject a fixed-size array default of another size",
			func(decl, msg string) {
				source := "Pair = uint8[2]\n\n" +
					"Point struct {\n\tcoords float64[3]\n}\n\n" +
					decl + "\n"
				_, diag := Analyze(source, "test", loader)
				Expect(diag.Ok()).To(BeFalse())
				Expect(diag.String()).To(ContainSubstring(msg))
			},
			Entry(
				"fewer elements",
				"Item struct {\n\tcoords float64[3] = [1.5]\n}",
				`default of field "coords" in "Item" has an array of 1 elements, `+
					"but its type holds exactly 3",
			),
			Entry(
				"no elements",
				"Item struct {\n\tcoords float64[3] = []\n}",
				"has an array of 0 elements, but its type holds exactly 3",
			),
			Entry(
				"an alias",
				"Item struct {\n\tpair Pair = [1, 2, 3]\n}",
				"has an array of 3 elements, but its type holds exactly 2",
			),
			Entry(
				"an array element",
				"Item struct {\n\tpairs Pair[] = [[1, 2], [1]]\n}",
				"has an array of 1 elements, but its type holds exactly 2",
			),
			Entry(
				"a struct field",
				"Item struct {\n\tpoint Point = { coords = [1.5] }\n}",
				"has an array of 1 elements, but its type holds exactly 3",
			),
			Entry(
				"a type parameter",
				"Item struct<T extends uint8[2]> {\n\tvalue T = [1]\n}",
				"has an array of 1 elements, but its type holds exactly 2",
			),
			Entry(
				"an element of a type parameter",
				"Item struct<T extends Pair[]> {\n\tvalue T = [[1]]\n}",
				"has an array of 1 elements, but its type holds exactly 2",
			),
			Entry(
				"a field of a generic struct",
				"Box struct<T> {\n\tv T\n}\n\n"+
					"Item struct {\n\tb Box<uint8[2]> = { v = [1] }\n}",
				"has an array of 1 elements, but its type holds exactly 2",
			),
			Entry(
				"a field of a generic struct at its default",
				"Box struct<T = uint8[2]> {\n\tv T\n}\n\n"+
					"Item struct {\n\tb Box = { v = [1] }\n}",
				"has an array of 1 elements, but its type holds exactly 2",
			),
			Entry(
				"a field of a union variant",
				"Shape union on kind {\n\tline {\n\t\tends Pair\n\t}\n}\n\n"+
					"Item struct {\n\tshape Shape = { kind = \"line\", ends = [1] }\n}",
				"has an array of 1 elements, but its type holds exactly 2",
			),
			Entry(
				"a generic alias with a type argument",
				"Wrap<T> = T\n\nItem struct {\n\tw Wrap<uint8[3]> = [1, 2]\n}",
				"has an array of 2 elements, but its type holds exactly 3",
			),
			Entry(
				"a generic distinct type with a type argument",
				"Fixed<T> T\n\nItem struct {\n\tf Fixed<uint8[3]> = [1, 2]\n}",
				"has an array of 2 elements, but its type holds exactly 3",
			),
			Entry(
				"an element of a generic distinct type",
				"Fixed<T> T\n\nItem struct {\n\tf Fixed<Pair[]> = [[1]]\n}",
				"has an array of 1 elements, but its type holds exactly 2",
			),
			Entry(
				"a generic alias at its default",
				"Wrap<T = uint8[2]> = T\n\nItem struct {\n\tw Wrap = [1, 2, 3]\n}",
				"has an array of 3 elements, but its type holds exactly 2",
			),
		)

		DescribeTable(
			"Should reject a literal that does not fit its type",
			func(decl, msg string) {
				source := "Kind enum {\n\tforce = \"force\"\n}\n\n" +
					"Unit struct {\n\tsymbol string\n\tkind Kind\n" +
					"\tfactor float64 = 1\n\talias string?\n}\n\n" + decl + "\n"
				_, diag := Analyze(source, "test", loader)
				Expect(diag.Ok()).To(BeFalse())
				Expect(diag.String()).To(ContainSubstring(msg))
			},
			Entry(
				"a field the struct does not declare",
				"Item struct {\n\tu Unit = { symbol = \"N\", kind = force, ratio = 2 }\n}",
				`default of field "u" in "Item" sets "ratio", which Unit does not declare`,
			),
			Entry(
				"a field set twice",
				"Item struct {\n"+
					"\tu Unit = { symbol = \"N\", symbol = \"n\", kind = force }\n}",
				`default of field "u" in "Item" sets "symbol" of Unit twice`,
			),
			Entry(
				"a missing field with no default",
				"Item struct {\n\tu Unit = { symbol = \"N\" }\n}",
				`default of field "u" in "Item" leaves out "kind", which Unit requires`,
			),
			Entry(
				"a field in an array element",
				"Item struct {\n"+
					"\tu Unit[] = [{ symbol = \"N\", kind = force, ratio = 2 }]\n}",
				`sets "ratio", which Unit does not declare`,
			),
			Entry(
				"a field of a union variant",
				"Shape union on kind {\n\tline {\n\t\tlength float64\n\t}\n}\n\n"+
					"Item struct {\n"+
					"\ts Shape = { kind = \"line\", length = 1, width = 2 }\n}",
				`sets "width", which Shape does not declare`,
			),
			Entry(
				"a union variant that does not exist",
				"Shape union on kind {\n\tline {\n\t\tlength float64\n\t}\n}\n\n"+
					"Item struct {\n\ts Shape = { kind = \"arc\", length = 1 }\n}",
				`names no variant of Shape in "kind"`,
			),
			Entry(
				"an unknown enum member",
				"Item struct {\n\tu Unit = { symbol = \"N\", kind = mass }\n}",
				`has the name mass for "kind", whose type is Kind`,
			),
			Entry(
				"text for a number",
				"Item struct {\n"+
					"\tu Unit = { symbol = \"N\", kind = force, factor = \"2\" }\n}",
				`has the text "2" for "factor", whose type is float64`,
			),
			Entry(
				"a number for text",
				"Item struct {\n\tu Unit = { symbol = 2, kind = force }\n}",
				`has the number 2 for "symbol", whose type is string`,
			),
			Entry(
				"a fraction for a whole number",
				"Step struct {\n\tcount uint8\n}\n\n"+
					"Item struct {\n\ts Step = { count = 1.5 }\n}",
				`has the number 1.5 for "count", whose type is uint8`,
			),
			Entry(
				"a whole fraction for an integer",
				"Step struct {\n\tcount uint8\n}\n"+
					"Item struct {\n\ts Step = { count = 1.0 }\n}",
				`has the number 1.0 for "count", whose type is uint8`,
			),
			Entry(
				"a number for a text type argument",
				"Box struct<T> {\n\tvalue T\n}\n\n"+
					"Item struct {\n\tb Box<string> = { value = 1 }\n}",
				`has the number 1 for "value", whose type is string`,
			),
			Entry(
				"an array for a struct",
				"Item struct {\n\tu Unit = [1]\n}",
				`has an array for "u", whose type is Unit`,
			),
			Entry(
				"a struct for an array",
				"Item struct {\n\tu Unit[] = { symbol = \"N\", kind = force }\n}",
				`has a struct for "u", whose type is an array`,
			),
			Entry(
				"a number for an array",
				"Path struct {\n\tpoints float64[]\n}\n\n"+
					"Item struct {\n\tp Path = { points = 1 }\n}",
				`has the number 1 for "points", whose type is an array`,
			),
			Entry(
				"an array for a map",
				"Item struct {\n\tm map<string, int32> = [1]\n}",
				`has an array for "m", whose type is a map`,
			),
			Entry(
				"a number other than 0 for a uuid",
				"Item struct {\n\tkeys uuid[] = [1]\n}",
				`has the number 1 for "keys", whose type is uuid`,
			),
			Entry(
				"a union with no discriminator",
				"Shape union on kind {\n\tline {\n\t\tlength float64\n\t}\n}\n\n"+
					"Item struct {\n\ts Shape = { length = 1 }\n}",
				`names no variant of Shape in "kind"`,
			),
			Entry(
				"a missing field of a union variant",
				"Shape union on kind {\n\tline {\n\t\tlength float64\n\t}\n}\n\n"+
					"Item struct {\n\ts Shape = { kind = \"line\" }\n}",
				`leaves out "length", which Shape requires`,
			),
			Entry(
				"a missing field of a union variant named alone",
				"Shape union on kind {\n\tline {\n\t\tlength float64\n\t}\n}\n\n"+
					"Item struct {\n\ts Shape[] = [line]\n}",
				`leaves out "length", which Shape requires`,
			),
			Entry(
				"a value that fits only the union base's type of a restated field",
				"Base struct {\n\tsize string\n}\n\n"+
					"Shape union on kind extends Base {\n"+
					"\tline {\n\t\tsize float64\n\t}\n}\n\n"+
					"Item struct {\n\ts Shape = { kind = \"line\", size = \"1\" }\n}",
				`has the text "1" for "size", whose type is float64`,
			),
		)

		DescribeTable(
			"Should accept a literal that fits its type",
			func(decl string) {
				source := "Kind enum {\n\tforce = \"force\"\n}\n\n" +
					"Unit struct {\n\tsymbol string\n\tkind Kind\n" +
					"\tfactor float64 = 1\n\talias string?\n}\n\n" + decl + "\n"
				_, diag := Analyze(source, "test", loader)
				Expect(diag).To(HaveNoDiagnostics())
			},
			Entry(
				"without the optional and defaulted fields",
				"Item struct {\n\tu Unit = { symbol = \"N\", kind = force }\n}",
			),
			Entry(
				"with every field, and a whole number for a fraction",
				"Item struct {\n"+
					"\tu Unit = { symbol = \"N\", kind = force, factor = 2, alias = \"n\" }\n}",
			),
			Entry(
				"for the empty value of a struct with required fields",
				"Item struct {\n\tu Unit = {}\n}",
			),
			Entry(
				"for a type argument",
				"Box struct<T> {\n\tvalue T\n}\n\n"+
					"Item struct {\n\tb Box<string> = { value = \"a\" }\n}",
			),
			Entry(
				"for an enum member by its generated name",
				"Item struct {\n\tu Unit = { symbol = \"N\", kind = KindForce }\n}",
			),
			Entry(
				"for a union variant",
				"Shape union on kind {\n\tline {\n\t\tlength float64\n\t}\n}\n\n"+
					"Item struct {\n\ts Shape = { kind = \"line\", length = 1 }\n}",
			),
			Entry(
				"without a base field that the union variant restates with a default",
				"Base struct {\n\tname string\n}\n\n"+
					"Shape union on kind extends Base {\n"+
					"\tline {\n\t\tname string = \"a\"\n\t\tlength float64\n\t}\n}\n\n"+
					"Item struct {\n\ts Shape = { kind = \"line\", length = 1 }\n}",
			),
			Entry(
				"for a union variant named alone",
				"Shape union on kind {\n\tnone {}\n}\n\n"+
					"Item struct {\n\ts Shape[] = [none]\n}",
			),
			Entry("for the zero uuid", "Item struct {\n\tkeys uuid[] = [0]\n}"),
			Entry(
				"for the entries of a map and a record",
				"Item struct {\n\tm map<string, int32> = { a = 1 }\n"+
					"\tr record = { a = [1] }\n}",
			),
		)

		DescribeTable(
			"Should check a generic type against its type argument",
			func(source string) {
				_, diag := Analyze(source, "test", loader)
				Expect(diag).To(HaveNoDiagnostics())
			},
			Entry(
				"a struct",
				"Box struct<T> {\n\tv T\n}\n\n"+
					"Item struct {\n\tb Box<uint8[3]> = { v = [1, 2, 3] }\n}\n",
			),
			Entry(
				"a distinct type",
				"Fixed<T> T\n\nItem struct {\n\tf Fixed<uint8[3]> = [1, 2, 3]\n}\n",
			),
			Entry(
				"an alias",
				"Wrap<T> = T\n\nItem struct {\n\tw Wrap<uint8[3]> = [1, 2, 3]\n}\n",
			),
		)
	})

	Describe("Identifier Defaults", func() {
		const unionSource = `ChanPayload struct {
    port int32
}

SafePayload struct {
    port int32 = 0
}

CJC union on source {
    built_in {}
    const_val {
        val float64 = 0
    }
    chan ChanPayload
    safe SafePayload
}

Mode enum {
    fast = "Fast"
}

`
		analyze := func(fieldDecl string) *diagnostics.Files {
			GinkgoHelper()
			source := unionSource + "Item struct {\n\t" + fieldDecl + "\n}\n"
			_, diag := Analyze(source, "test", loader)
			return diag
		}

		DescribeTable(
			"Should accept an identifier default the generators can emit",
			func(fieldDecl string) {
				Expect(analyze(fieldDecl)).To(HaveNoDiagnostics())
			},
			Entry("enum member", "mode Mode = fast"),
			Entry("union variant", "cjc CJC = built_in"),
			Entry("union variant, prefixed", "cjc CJC = CJCBuiltIn"),
			Entry("create sentinel", "key string = create"),
			Entry("now sentinel", "at int64 = now"),
		)

		DescribeTable(
			"Should reject an identifier default that names nothing",
			func(fieldDecl string) {
				Expect(analyze(fieldDecl).Error()).To(ContainSubstring(
					"names neither a member of its enum type nor a variant of its union type",
				))
			},
			Entry("misspelled enum member", "mode Mode = fest"),
			Entry("misspelled union variant", "cjc CJC = buit_in"),
			Entry("variant of another union", "mode Mode = built_in"),
		)

		It(
			"Should reject a union default whose named payload cannot be constructed",
			func() {
				Expect(analyze("cjc CJC = chan").Error()).To(SatisfyAll(
					ContainSubstring("defaults to union variant \"chan\""),
					ContainSubstring(
						"whose field \"port\" is required and has no default",
					),
				))
			},
		)

		DescribeTable(
			"Should check the fields a union's bases add to the variant",
			func(base, union, want string) {
				source := "Base struct {\n\t" + base + "\n}\n\n" + union +
					"\n\nItem struct {\n\tshape Shape = line\n}\n"
				_, diag := Analyze(source, "test", loader)
				if want == "" {
					Expect(diag).To(HaveNoDiagnostics())
				} else {
					Expect(diag.Error()).To(ContainSubstring(want))
				}
			},
			Entry(
				"rejecting a required base field",
				"name string",
				"Shape union on kind extends Base {\n\tline {}\n}",
				`defaults to union variant "line", whose field "name" is required`,
			),
			Entry(
				"accepting a base field the variant restates with a default",
				"name string",
				"Shape union on kind extends Base {\n\tline {\n\t\tname string = \"a\"\n\t}\n}",
				"",
			),
			Entry(
				"accepting a base field the variant drops",
				"name string",
				"Shape union on kind extends Base {\n\tline {\n\t\t-name\n\t}\n}",
				"",
			),
			Entry(
				"rejecting a defaulted base field the variant restates as required",
				`name string = "x"`,
				"Shape union on kind extends Base {\n\tline {\n\t\tname string\n\t}\n}",
				`defaults to union variant "line", whose field "name" is required`,
			),
			Entry(
				"rejecting an optional base field the variant restates as required",
				"name? string",
				"Shape union on kind extends Base {\n\tline {\n\t\tname string\n\t}\n}",
				`defaults to union variant "line", whose field "name" is required`,
			),
		)

		DescribeTable(
			"Should accept a union default whose variant fields are all defaulted",
			func(fieldDecl string) {
				Expect(analyze(fieldDecl)).To(HaveNoDiagnostics())
			},
			Entry("inline variant", "cjc CJC = const_val"),
			Entry("named payload", "cjc CJC = safe"),
			Entry("empty inline variant", "cjc CJC = built_in"),
		)
	})

	Describe("Union Definitions", func() {
		It(
			"Should allow 'on' as a field name since it is not a reserved keyword",
			func() {
				source := `
				Handle struct { node string }
				Transition struct {
					on     Handle
					target string
				}

				LinearParams struct { slope float64 }
				NoneParams struct {}
				Scale union on type {
					linear LinearParams
					none   NoneParams
				}
			`
				table, diag := Analyze(source, "arc", loader)
				Expect(diag).To(HaveNoDiagnostics())
				tr := table.MustGet("arc.Transition")
				form, ok := tr.Form.(resolution.StructForm)
				Expect(ok).To(BeTrue())
				names := make([]string, len(form.Fields))
				for i, f := range form.Fields {
					names[i] = f.Name
				}
				Expect(names).To(ContainElement("on"))
				scale := table.MustGet("arc.Scale")
				scaleForm, ok := scale.Form.(resolution.UnionForm)
				Expect(ok).To(BeTrue())
				Expect(scaleForm.Discriminator).To(Equal("type"))
			},
		)

		It(
			"Should collect a simple union with primitive-only variants",
			func() {
				source := `
				LinearParams struct {
					slope float64
					yIntercept float64
				}
				MapParams struct {
					preScaledMin float64
					scaledMin float64
				}
				NoneParams struct {}

				Scale union on type {
					linear LinearParams
					map    MapParams
					none   NoneParams
				}
			`
				table, diag := Analyze(source, "ni", loader)
				Expect(diag).To(HaveNoDiagnostics())
				Expect(table.UnionTypes()).To(HaveLen(1))

				scale := table.MustGet("ni.Scale")
				Expect(scale.Name).To(Equal("Scale"))
				form, ok := scale.Form.(resolution.UnionForm)
				Expect(ok).To(BeTrue())
				Expect(form.Discriminator).To(Equal("type"))
				Expect(form.Variants).To(HaveLen(3))
				Expect(form.Extends).To(BeEmpty())

				Expect(form.Variants[0].Name).To(Equal("linear"))
				Expect(form.Variants[0].Type.Name).To(Equal("ni.LinearParams"))
				Expect(form.Variants[1].Name).To(Equal("map"))
				Expect(form.Variants[2].Name).To(Equal("none"))
			},
		)

		It(
			"Should expand a union extending other unions into their variant union",
			func() {
				source := `
				TankConfig struct { width float64 }
				PipeConfig struct { length float64 }

				NodeConfig union on variant {
					tank TankConfig
				}

				EdgeConfig union on variant {
					pipe PipeConfig
				}

				ElementConfig union on variant extends NodeConfig, EdgeConfig {}
			`
				table, diag := Analyze(source, "schematic", loader)
				Expect(diag).To(HaveNoDiagnostics())

				el := table.MustGet("schematic.ElementConfig")
				form, ok := el.Form.(resolution.UnionForm)
				Expect(ok).To(BeTrue())
				Expect(form.Extends).To(BeEmpty())
				Expect(form.Variants).To(HaveLen(2))
				Expect(form.Variants[0].Name).To(Equal("tank"))
				Expect(form.Variants[0].Type.Name).To(Equal("schematic.TankConfig"))
				Expect(form.Variants[1].Name).To(Equal("pipe"))

				node := table.MustGet("schematic.NodeConfig")
				nodeForm, ok := node.Form.(resolution.UnionForm)
				Expect(ok).To(BeTrue())
				Expect(nodeForm.Variants).To(HaveLen(1))
			},
		)

		It(
			"Should allow an extending union to declare additional variants",
			func() {
				source := `
				TankConfig struct {}
				GroupConfig struct {}

				NodeConfig union on variant {
					tank TankConfig
				}

				ElementConfig union on variant extends NodeConfig {
					group GroupConfig
				}
			`
				table, diag := Analyze(source, "schematic", loader)
				Expect(diag).To(HaveNoDiagnostics())
				form, ok := table.MustGet("schematic.ElementConfig").
					Form.(resolution.UnionForm)
				Expect(ok).To(BeTrue())
				Expect(form.Variants).To(HaveLen(2))
				Expect(form.Variants[1].Name).To(Equal("group"))
				Expect(form.Included).To(HaveLen(1))
				Expect(form.Included[0].Name).To(Equal("schematic.NodeConfig"))
				Expect(form.Declared).To(HaveLen(1))
				Expect(form.Declared[0].Name).To(Equal("group"))
			},
		)

		It(
			"Should flatten variants inherited from a union in an imported schema",
			func() {
				loader.Add("schemas/common", `
				TankConfig struct {}

				NodeConfig union on variant {
					tank TankConfig
				}
			`)
				source := `
				import "schemas/common"

				GroupConfig struct {}

				ElementConfig union on variant extends common.NodeConfig {
					group GroupConfig
				}
			`
				table, diag := Analyze(source, "schematic", loader)
				Expect(diag).To(HaveNoDiagnostics())
				form, ok := table.MustGet("schematic.ElementConfig").
					Form.(resolution.UnionForm)
				Expect(ok).To(BeTrue())
				Expect(form.Variants).To(HaveLen(2))
				Expect(form.Variants[0].Name).To(Equal("tank"))
				Expect(form.Variants[0].Type.Name).To(Equal("common.TankConfig"))
				Expect(form.Variants[1].Name).To(Equal("group"))
			},
		)

		It(
			"Should synthesize suppressed payload types for inline variants",
			func() {
				source := `
				TabBase struct { key string }
				Labeled struct { label string }

				Tab union on variant extends TabBase {
					resource {
						resource string
					}
					view extends Labeled {
						type string
						args string?

						@doc value "is an inline view tab."
					}
					empty {}
				}
			`
				table, diag := Analyze(source, "panel", loader)
				Expect(diag).To(HaveNoDiagnostics())

				form, ok := table.MustGet("panel.Tab").Form.(resolution.UnionForm)
				Expect(ok).To(BeTrue())
				Expect(form.Variants).To(HaveLen(3))
				Expect(form.Variants[0].Inline).To(BeTrue())
				Expect(form.Variants[1].Inline).To(BeTrue())
				Expect(form.Variants[1].Domains).To(HaveKey("doc"))

				view := table.MustGet("panel.TabViewPayload")
				Expect(view.Synthetic).To(BeTrue())
				viewForm, ok := view.Form.(resolution.StructForm)
				Expect(ok).To(BeTrue())
				Expect(viewForm.Extends).To(HaveLen(1))
				Expect(viewForm.Fields).To(HaveLen(2))
				Expect(viewForm.Fields[0].Name).To(Equal("type"))

				fields := resolution.UnifiedVariantFields(
					table.MustGet("panel.Tab"), form.Variants[1], table,
				)
				names := make([]string, len(fields))
				for i, f := range fields {
					names[i] = f.Name
				}
				Expect(names).To(Equal([]string{"key", "label", "type", "args"}))

				empty := table.MustGet("panel.TabEmptyPayload")
				Expect(empty.Synthetic).To(BeTrue())
				emptyForm, ok := empty.Form.(resolution.StructForm)
				Expect(ok).To(BeTrue())
				Expect(emptyForm.Fields).To(BeEmpty())
				Expect(table.StructTypes()).NotTo(ContainElement(
					HaveField("QualifiedName", "panel.TabViewPayload"),
				))
			},
		)

		It(
			"Should reject extended unions with conflicting variant payloads",
			func() {
				source := `
				TankConfig struct {}
				OtherConfig struct {}

				A union on variant {
					tank TankConfig
				}

				B union on variant {
					tank OtherConfig
				}

				ElementConfig union on variant extends A, B {}
			`
				_, diag := Analyze(source, "schematic", loader)
				Expect(diag.Ok()).To(BeFalse())
				Expect(diag.Error()).To(
					ContainSubstring(
						"conflicting payload types from schematic.B (schematic.TankConfig vs schematic.OtherConfig)",
					),
				)
			},
		)

		It(
			"Should reject extending unions with a different discriminator",
			func() {
				source := `
				TankConfig struct {}

				A union on kind {
					tank TankConfig
				}

				ElementConfig union on variant extends A {}
			`
				_, diag := Analyze(source, "schematic", loader)
				Expect(diag.Ok()).To(BeFalse())
				Expect(diag.Error()).To(ContainSubstring("different discriminator"))
			},
		)

		It(
			"Should reject mixing struct and union bases in extends",
			func() {
				source := `
				Base struct { key string }
				TankConfig struct {}

				A union on variant {
					tank TankConfig
				}

				ElementConfig union on variant extends A, Base {}
			`
				_, diag := Analyze(source, "schematic", loader)
				Expect(diag.Ok()).To(BeFalse())
				Expect(
					diag.Error(),
				).To(ContainSubstring("cannot mix struct and union bases"))
			},
		)

		It("Should reject cyclic union extends chains", func() {
			source := `
				TankConfig struct {}

				A union on variant extends B {
					tank TankConfig
				}

				B union on variant extends A {}
			`
			_, diag := Analyze(source, "schematic", loader)
			Expect(diag.Ok()).To(BeFalse())
			Expect(diag.Error()).To(ContainSubstring("cyclic extends chain"))
		})

		It(
			"Should collect a union with extends (shared base struct)",
			func() {
				source := `
				BaseAIChannel struct {
					port    int32
					enabled bool
					name    string
				}

				AIVoltageFields struct {
					terminalConfig string
					minVal         float64
					maxVal         float64
				}

				AIAccelFields struct {
					sensitivity float64
				}

				AIChannel union on type extends BaseAIChannel {
					ai_voltage AIVoltageFields
					ai_accel   AIAccelFields
				}
			`
				table, diag := Analyze(source, "ni", loader)
				Expect(diag).To(HaveNoDiagnostics())

				ch := table.MustGet("ni.AIChannel")
				form, ok := ch.Form.(resolution.UnionForm)
				Expect(ok).To(BeTrue())
				Expect(form.Extends).To(HaveLen(1))
				Expect(form.Extends[0].Name).To(Equal("ni.BaseAIChannel"))

				voltageFields := resolution.UnifiedVariantFields(
					ch,
					form.Variants[0],
					table,
				)
				fieldNames := make([]string, len(voltageFields))
				for i, f := range voltageFields {
					fieldNames[i] = f.Name
				}
				Expect(fieldNames).To(Equal([]string{
					"port", "enabled", "name",
					"terminalConfig", "minVal", "maxVal",
				}))
			},
		)

		It(
			"Should resolve a union base struct from an imported schema",
			func() {
				loader.Add("schemas/common", `
				BaseChan struct {
					port    int32
					enabled bool
				}
			`)
				source := `
				import "schemas/common"

				VoltageFields struct { minVal float64 }

				AIChannel union on type extends common.BaseChan {
					ai_voltage VoltageFields
				}
			`
				table, diag := Analyze(source, "ni", loader)
				Expect(diag).To(HaveNoDiagnostics())

				ch := table.MustGet("ni.AIChannel")
				form, ok := ch.Form.(resolution.UnionForm)
				Expect(ok).To(BeTrue())
				Expect(form.Extends).To(HaveLen(1))
				Expect(form.Extends[0].Name).To(Equal("common.BaseChan"))

				fields := resolution.UnifiedVariantFields(ch, form.Variants[0], table)
				fieldNames := make([]string, len(fields))
				for i, f := range fields {
					fieldNames[i] = f.Name
				}
				Expect(fieldNames).To(Equal([]string{"port", "enabled", "minVal"}))
			},
		)

		It("Should collect per-variant domains", func() {
			source := `
				LinearParams struct {}
				MapParams struct {}

				Scale union on type {
					linear LinearParams {
						@doc value "linear scaling"
					}
					map MapParams {
						@doc value "piecewise linear map"
					}
				}
			`
			table, diag := Analyze(source, "ni", loader)
			Expect(diag).To(HaveNoDiagnostics())

			form, ok := table.MustGet("ni.Scale").Form.(resolution.UnionForm)
			Expect(ok).To(BeTrue())
			Expect(form.Variants[0].Domains).To(HaveKey("doc"))
			Expect(form.Variants[1].Domains).To(HaveKey("doc"))

			linearDoc := form.Variants[0].Domains["doc"]
			Expect(linearDoc.Expressions).To(HaveLen(1))
			Expect(linearDoc.Expressions[0].Name).To(Equal("value"))
			Expect(
				linearDoc.Expressions[0].Values[0].StringValue,
			).To(Equal("linear scaling"))
		})

		It("Should collect union-level domains", func() {
			source := `
				LinearParams struct {}
				MapParams struct {}

				Scale union on type {
					linear LinearParams
					map MapParams
					@doc value "controls how raw values are transformed"
				}
			`
			table, diag := Analyze(source, "ni", loader)
			Expect(diag).To(HaveNoDiagnostics())

			scale := table.MustGet("ni.Scale")
			Expect(scale.Domains).To(HaveKey("doc"))
		})

		It(
			"Should support mixin composition in variant structs",
			func() {
				source := `
				Terminal struct {
					terminalConfig string
				}
				MinMaxVal struct {
					minVal float64
					maxVal float64
				}

				AIVoltageFields struct extends Terminal, MinMaxVal {
					customScale string
				}

				Empty struct {}

				AIChannel union on type {
					ai_voltage AIVoltageFields
					empty      Empty
				}
			`
				table, diag := Analyze(source, "ni", loader)
				Expect(diag).To(HaveNoDiagnostics())

				ch := table.MustGet("ni.AIChannel")
				form, ok := ch.Form.(resolution.UnionForm)
				Expect(ok).To(BeTrue())
				fields := resolution.UnifiedVariantFields(ch, form.Variants[0], table)
				names := make([]string, len(fields))
				for i, f := range fields {
					names[i] = f.Name
				}
				Expect(names).To(Equal([]string{
					"terminalConfig", "minVal", "maxVal", "customScale",
				}))
			},
		)

		It(
			"Should support nested unions (variant field typed as a union)",
			func() {
				source := `
				LinearParams struct { slope float64 }
				NoneParams   struct {}

				Scale union on type {
					linear LinearParams
					none   NoneParams
				}

				AIVoltageFields struct {
					customScale Scale
				}

				Empty struct {}

				AIChannel union on type {
					ai_voltage AIVoltageFields
					empty      Empty
				}
			`
				table, diag := Analyze(source, "ni", loader)
				Expect(diag).To(HaveNoDiagnostics())

				ch := table.MustGet("ni.AIChannel")
				form, ok := ch.Form.(resolution.UnionForm)
				Expect(ok).To(BeTrue())
				voltageFields := resolution.UnifiedVariantFields(
					ch,
					form.Variants[0],
					table,
				)
				Expect(voltageFields).To(HaveLen(1))
				Expect(voltageFields[0].Name).To(Equal("customScale"))
				Expect(voltageFields[0].Type.Name).To(Equal("ni.Scale"))
			},
		)

		It("Should error on duplicate variant values", func() {
			source := `
				A struct {}
				B struct {}

				Bad union on type {
					same A
					same B
				}
			`
			_, diag := Analyze(source, "test", loader)
			Expect(diag.Ok()).To(BeFalse())
			Expect(diag.Error()).To(ContainSubstring(`duplicate variant value "same"`))
		})

		It(
			"Should error when a variant's generated type name collides with an existing type",
			func() {
				source := `
				LinearScale struct { slope float64 }

				Scale union on type {
					linear LinearScale
				}
			`
				_, diag := Analyze(source, "test", loader)
				Expect(diag.Ok()).To(BeFalse())
				Expect(
					diag.Error(),
				).To(ContainSubstring(`generated variant type name LinearScale collides with an existing type`))
			},
		)

		It(
			"Should error when a variant value collides with the discriminator field name",
			func() {
				source := `
				A struct {}
				B struct {}

				Bad union on type {
					type A
					linear B
				}
			`
				_, diag := Analyze(source, "test", loader)
				Expect(diag.Ok()).To(BeFalse())
				Expect(
					diag.Error(),
				).To(ContainSubstring(`variant value "type" that collides with the discriminator field name`))
			},
		)

		It(
			"Should error when a base struct declares a field named variant",
			func() {
				source := `
				Base struct { variant string }
				A struct {}

				Bad union on type extends Base {
					linear A
				}
			`
				_, diag := Analyze(source, "test", loader)
				Expect(diag.Ok()).To(BeFalse())
				Expect(
					diag.Error(),
				).To(ContainSubstring(`declares a field named "variant"`))
			},
		)

		It(
			"Should error when a variant references an unresolved type",
			func() {
				source := `
				Foo union on type {
					a MissingStruct
				}
			`
				_, diag := Analyze(source, "test", loader)
				Expect(diag.Ok()).To(BeFalse())
				Expect(diag.Error()).To(
					ContainSubstring(
						`union Foo variant "a" references unresolved type: MissingStruct`,
					),
				)
			},
		)

		It(
			"Should error when a variant references a non-struct type",
			func() {
				source := `
				Color enum {
					red = "red"
				}

				Foo union on type {
					a Color
				}
			`
				_, diag := Analyze(source, "test", loader)
				Expect(diag.Ok()).To(BeFalse())
				Expect(diag.Error()).To(
					ContainSubstring(
						`union Foo variant "a" must reference a struct type, got: test.Color`,
					),
				)
			},
		)

		It(
			"Should error when base structs declare the same field",
			func() {
				source := `
				Ident struct { name string }
				Audited struct { name string }

				A struct {}

				Foo union on type extends Ident, Audited {
					a A
				}
			`
				_, diag := Analyze(source, "test", loader)
				Expect(diag.Ok()).To(BeFalse())
				Expect(diag.Error()).To(ContainSubstring(
					`union Foo inherits field "name" from both Ident and Audited`,
				))
			},
		)

		It(
			"Should error when extends targets an unresolved type",
			func() {
				source := `
				A struct {}

				Foo union on type extends Missing {
					a A
				}
			`
				_, diag := Analyze(source, "test", loader)
				Expect(diag.Ok()).To(BeFalse())
				Expect(
					diag.Error(),
				).To(ContainSubstring("union Foo extends unresolved type"))
			},
		)

		It(
			"Should error when extends targets a non-struct type",
			func() {
				source := `
				Color enum {
					red = "red"
				}

				A struct {}

				Foo union on type extends Color {
					a A
				}
			`
				_, diag := Analyze(source, "test", loader)
				Expect(diag.Ok()).To(BeFalse())
				Expect(diag.Error()).To(
					ContainSubstring(
						"union Foo extends non-struct type at position 1: Color",
					),
				)
			},
		)

		It(
			"Should error when extending a union that itself extends structs",
			func() {
				source := `
				Base struct {
					name string
				}

				TankConfig struct {}

				A union on variant extends Base {
					tank TankConfig
				}

				ElementConfig union on variant extends A {}
			`
				_, diag := Analyze(source, "test", loader)
				Expect(diag.Ok()).To(BeFalse())
				Expect(diag.Error()).To(
					ContainSubstring(
						"union test.ElementConfig cannot extend union test.A, which extends base structs",
					),
				)
			},
		)

		It("Should error on empty union", func() {
			source := `
				Empty union on type {}
			`
			_, diag := Analyze(source, "test", loader)
			Expect(diag.Ok()).To(BeFalse())
			Expect(diag.Error()).To(ContainSubstring("union Empty has no variants"))
		})

		It(
			"Should error when a variant struct declares the discriminator field",
			func() {
				source := `
				BadVariant struct {
					kind string
					payload int32
				}
				Other struct {}

				Bad union on kind {
					bad   BadVariant
					other Other
				}
			`
				_, diag := Analyze(source, "test", loader)
				Expect(diag.Ok()).To(BeFalse())
				Expect(
					diag.Error(),
				).To(ContainSubstring(`variant "bad" (test.BadVariant) declares the discriminator field "kind"`))
			},
		)

		It(
			"Should error when a base struct declares the discriminator field",
			func() {
				source := `
				BadBase struct {
					type string
					port int32
				}
				A struct {}
				B struct {}

				Bad union on type extends BadBase {
					a A
					b B
				}
			`
				_, diag := Analyze(source, "test", loader)
				Expect(diag.Ok()).To(BeFalse())
				Expect(
					diag.Error(),
				).To(ContainSubstring(`base struct declares the discriminator field "type"`))
			},
		)

		It(
			"Should error when a named variant declares a field of a base struct",
			func() {
				source := `
				Base struct {
					port int32
				}
				A struct {
					port string
				}

				Bad union on type extends Base {
					a A
				}
			`
				_, diag := Analyze(source, "test", loader)
				Expect(diag.Ok()).To(BeFalse())
				Expect(diag.Error()).To(ContainSubstring(
					`variant "a" (test.A) declares field "port", which a base of the ` +
						`union also declares`,
				))
			},
		)

		It(
			"Should allow a named variant that extends a base struct of the union",
			func() {
				source := `
				Base struct {
					port int32
				}
				A struct extends Base {
					extra string
				}

				Good union on type extends Base {
					a A
				}
			`
				_, diag := Analyze(source, "test", loader)
				Expect(diag).To(HaveNoDiagnostics())
			},
		)

		It(
			"Should error when an inline variant inherits a base field from a mixin",
			func() {
				source := `
				Base struct {
					port int32
				}
				Mixin struct {
					port string
				}

				Bad union on type extends Base {
					a extends Mixin {
						extra string
					}
				}
			`
				_, diag := Analyze(source, "test", loader)
				Expect(diag.Ok()).To(BeFalse())
				Expect(diag.Error()).To(ContainSubstring(
					`declares field "port", which a base of the union also declares`,
				))
			},
		)

		It(
			"Should allow an inline variant to override a base field that a mixin also declares",
			func() {
				source := `
				Base struct {
					port int32
				}
				Mixin struct {
					port string
				}

				Good union on type extends Base {
					a extends Mixin {
						port int32 = 8080
					}
				}
			`
				_, diag := Analyze(source, "test", loader)
				Expect(diag).To(HaveNoDiagnostics())
			},
		)

		It(
			"Should allow an inline variant to override a field of a base struct",
			func() {
				source := `
				Base struct {
					port int32
				}

				Good union on type extends Base {
					a {
						port int32 = 8080
					}
				}
			`
				_, diag := Analyze(source, "test", loader)
				Expect(diag).To(HaveNoDiagnostics())
			},
		)

		It(
			"Should error when a variant references a non-struct type",
			func() {
				source := `
				Color enum {
					red   = "red"
					green = "green"
				}
				A struct {}

				Bad union on type {
					a     A
					color Color
				}
			`
				_, diag := Analyze(source, "test", loader)
				Expect(diag.Ok()).To(BeFalse())
				Expect(
					diag.Error(),
				).To(ContainSubstring(`variant "color" must reference a struct type`))
			},
		)

		It(
			"Should error when extends targets a non-struct type",
			func() {
				source := `
				Color enum {
					red   = "red"
					green = "green"
				}
				A struct {}
				B struct {}

				Bad union on type extends Color {
					a A
					b B
				}
			`
				_, diag := Analyze(source, "test", loader)
				Expect(diag.Ok()).To(BeFalse())
				Expect(diag.Error()).To(ContainSubstring("extends non-struct type"))
			},
		)

		It(
			"Should error on duplicate type definition for a union name",
			func() {
				source := `
				A struct {}
				Foo struct {}
				Foo union on type {
					a A
				}
			`
				_, diag := Analyze(source, "test", loader)
				Expect(diag.Ok()).To(BeFalse())
				Expect(diag.Error()).To(ContainSubstring("duplicate type definition"))
			},
		)

		It(
			"Should sort unions topologically after their variant and base types",
			func() {
				source := `
				BaseAIChannel struct { port int32 }
				AIVoltageFields struct { minVal float64 }
				AIAccelFields struct { sensitivity float64 }

				AIChannel union on type extends BaseAIChannel {
					ai_voltage AIVoltageFields
					ai_accel   AIAccelFields
				}
			`
				table, diag := Analyze(source, "ni", loader)
				Expect(diag).To(HaveNoDiagnostics())

				all := table.TypesInNamespace("ni")
				sorted := table.TopologicalSort(all)
				indexOf := func(qname string) int {
					for i, t := range sorted {
						if t.QualifiedName == qname {
							return i
						}
					}
					return -1
				}
				Expect(
					indexOf("ni.BaseAIChannel"),
				).To(BeNumerically("<", indexOf("ni.AIChannel")))
				Expect(
					indexOf("ni.AIVoltageFields"),
				).To(BeNumerically("<", indexOf("ni.AIChannel")))
				Expect(
					indexOf("ni.AIAccelFields"),
				).To(BeNumerically("<", indexOf("ni.AIChannel")))
			},
		)

		It("Should support unions extending multiple bases", func() {
			source := `
				Ident struct {
					key string
				}
				Audited struct {
					createdAt int64
					updatedAt int64
				}

				A struct {
					aField string
				}
				B struct {
					bField string
				}

				Mixed union on type extends Ident, Audited {
					a A
					b B
				}
			`
			table, diag := Analyze(source, "test", loader)
			Expect(diag).To(HaveNoDiagnostics())

			mixed := table.MustGet("test.Mixed")
			form, ok := mixed.Form.(resolution.UnionForm)
			Expect(ok).To(BeTrue())
			Expect(form.Extends).To(HaveLen(2))

			aFields := resolution.UnifiedVariantFields(mixed, form.Variants[0], table)
			names := make([]string, len(aFields))
			for i, f := range aFields {
				names[i] = f.Name
			}
			Expect(names).To(Equal([]string{"key", "createdAt", "updatedAt", "aField"}))
		})

		Describe("Variant Field Omission", func() {
			variantFieldNames := func(
				table *resolution.Table, union, variant string,
			) []string {
				GinkgoHelper()
				typ := table.MustGet(union)
				form, ok := typ.Form.(resolution.UnionForm)
				Expect(ok).To(BeTrue())
				i := slices.IndexFunc(
					form.Variants,
					func(v resolution.UnionVariant) bool { return v.Name == variant },
				)
				Expect(i).To(BeNumerically(">=", 0))
				fields := resolution.UnifiedVariantFields(typ, form.Variants[i], table)
				names := make([]string, len(fields))
				for i, f := range fields {
					names[i] = f.Name
				}
				return names
			}

			It("Should let a variant omit a union base field", func() {
				source := `
					Base struct {
						name string
						port uint8
					}

					Chan union on type extends Base {
						wired { gain float32 }
						builtin {
							-port
							units string
						}
					}
				`
				table, diag := Analyze(source, "test", loader)
				Expect(diag).To(HaveNoDiagnostics())
				Expect(variantFieldNames(table, "test.Chan", "wired")).
					To(Equal([]string{"name", "port", "gain"}))
				Expect(variantFieldNames(table, "test.Chan", "builtin")).
					To(Equal([]string{"name", "units"}))
			})

			It("Should let a variant omit its own base field", func() {
				source := `
					Mixin struct {
						min float32
						max float32
					}

					Chan union on type {
						a extends Mixin {
							-max
						}
					}
				`
				table, diag := Analyze(source, "test", loader)
				Expect(diag).To(HaveNoDiagnostics())
				Expect(variantFieldNames(table, "test.Chan", "a")).
					To(Equal([]string{"min"}))
			})

			It("Should error on omitting an uninherited field", func() {
				source := `
					Base struct { name string }

					Chan union on type extends Base {
						a {
							-port
						}
					}
				`
				_, diag := Analyze(source, "test", loader)
				Expect(diag.Ok()).To(BeFalse())
				Expect(diag.String()).To(ContainSubstring(
					`union Chan variant "a": cannot omit field "port", which the variant does not inherit`,
				))
			})

			It("Should error when omitting the discriminator", func() {
				source := `
					Chan union on type {
						a {
							-type
						}
					}
				`
				_, diag := Analyze(source, "test", loader)
				Expect(diag.Ok()).To(BeFalse())
				Expect(diag.String()).To(ContainSubstring(
					`union Chan variant "a": cannot omit the discriminator field "type", which is owned by the union`,
				))
			})
		})

		It(
			"UnifiedVariantFields should return nil for a non-union type",
			func() {
				source := `
				Foo struct { x int32 }
			`
				table, diag := Analyze(source, "test", loader)
				Expect(diag).To(HaveNoDiagnostics())

				foo := table.MustGet("test.Foo")
				fakeVariant := resolution.UnionVariant{
					Name: "x",
					Type: resolution.TypeRef{Name: "test.Foo"},
				}
				Expect(
					resolution.UnifiedVariantFields(foo, fakeVariant, table),
				).To(BeNil())
			},
		)
	})

	Describe("Struct Defaults", func() {
		structDefaultOf := func(source string) *resolution.ExpressionValue {
			GinkgoHelper()
			table, diag := Analyze(source, "test", loader)
			Expect(diag).To(HaveNoDiagnostics())
			form, ok := table.MustGet("test.Outer").Form.(resolution.StructForm)
			Expect(ok).To(BeTrue())
			return form.Fields[0].Default
		}

		It("Should collect an empty struct default", func() {
			def := structDefaultOf("Point struct {\n\tx int32\n\ty int32\n}\n" +
				"Outer struct {\n\tp Point = {}\n}\n")
			Expect(def).NotTo(BeNil())
			Expect(def.Kind).To(Equal(resolution.ValueKindStruct))
			Expect(def.Fields).To(BeEmpty())
		})

		It(
			"Should collect a populated struct default with field values",
			func() {
				def := structDefaultOf("Point struct {\n\tx int32\n\ty int32\n}\n" +
					"Outer struct {\n\tp Point = { x = 1, y = 2 }\n}\n")
				Expect(def).NotTo(BeNil())
				Expect(def.Kind).To(Equal(resolution.ValueKindStruct))
				Expect(def.Fields).To(HaveLen(2))
				Expect(def.Fields[0]).To(Equal(resolution.StructFieldValue{
					Name: "x",
					Value: resolution.ExpressionValue{
						Kind:     resolution.ValueKindInt,
						IntValue: 1,
					},
				}))
				Expect(def.Fields[1]).To(Equal(resolution.StructFieldValue{
					Name: "y",
					Value: resolution.ExpressionValue{
						Kind:     resolution.ValueKindInt,
						IntValue: 2,
					},
				}))
			},
		)

		It("Should collect nested struct and array values", func() {
			def := structDefaultOf("Inner struct {\n\ttags string[]\n}\n" +
				"Mid struct {\n\tinner Inner\n}\n" +
				"Outer struct {\n\tm Mid = { inner = { tags = [\"a\", \"b\"] } }\n}\n")
			Expect(def).NotTo(BeNil())
			Expect(def.Kind).To(Equal(resolution.ValueKindStruct))
			Expect(def.Fields).To(HaveLen(1))
			inner := def.Fields[0].Value
			Expect(inner.Kind).To(Equal(resolution.ValueKindStruct))
			Expect(inner.Fields).To(HaveLen(1))
			tags := inner.Fields[0].Value
			Expect(tags.Kind).To(Equal(resolution.ValueKindArray))
			Expect(tags.Elements).To(HaveLen(2))
			Expect(tags.Elements[0].StringValue).To(Equal("a"))
			Expect(tags.Elements[1].StringValue).To(Equal("b"))
		})
	})
})

var _ = Describe("Analyze", func() {
	var loader *MockFileLoader

	BeforeEach(func() { loader = NewMockFileLoader() })

	It("Should analyze multiple files into one table", func() {
		loader.Add("label", `
			Label struct {
				key uuid @key
				name string
			}
		`).Add("ranger", `
			Range struct {
				key uuid @key
				name string
			}
		`)
		table, diag := analyzer.Analyze([]string{"label", "ranger"}, loader, nil)
		Expect(diag).To(HaveNoDiagnostics())
		Expect(table.MustGet("label.Label").Name).To(Equal("Label"))
		Expect(table.MustGet("ranger.Range").Name).To(Equal("Range"))
	})

	Describe("Rules", func() {
		BeforeEach(func() {
			loader.Add("label", `
				Source = string {
					@validate pattern "^[a-z]+$"
				}

				Name = string

				Label struct {
					key uuid @key
					tag string {
						@validate pattern "^{Name}-x$"
					}
				}
			`).Add("ranger", `
				import "label"

				Range struct {
					key   uuid @key
					label label.Name
				}
			`)
		})

		It("Should apply rules to each file before its patterns expand", func() {
			var files []string
			table, diag := analyzer.Analyze(
				[]string{"ranger"},
				loader,
				func(t *resolution.Table, file string, _ *diagnostics.Files) error {
					files = append(files, file)
					if file != "label.oracle" {
						return nil
					}
					for i := range t.Types {
						if t.Types[i].QualifiedName == "label.Name" {
							t.Types[i].Domains = t.MustGet("label.Source").Domains
						}
					}
					return nil
				},
			)
			Expect(diag).To(HaveNoDiagnostics())
			Expect(files).To(Equal([]string{"label.oracle", "ranger.oracle"}))
			form, ok := table.MustGet("label.Label").Form.(resolution.StructForm)
			Expect(ok).To(BeTrue())
			tag := findField(form.Fields, "tag")
			Expect(*validation.Parse(tag.Domains["validate"]).Pattern).
				To(Equal("^(?:[a-z]+)-x$"))
		})

		It("Should report an error from the rules under the file", func() {
			_, diag := analyzer.Analyze(
				[]string{"ranger"},
				loader,
				func(*resolution.Table, string, *diagnostics.Files) error {
					return errors.New("rules failed")
				},
			)
			Expect(diag.Ok()).To(BeFalse())
			Expect(diag.String()).To(ContainSubstring("rules failed"))
		})
	})

	It("Should analyze a file only once when listed twice", func() {
		loader.Add("label", `
			Label struct {
				key uuid @key
			}
		`)
		table, diag := analyzer.Analyze([]string{"label", "label.oracle"}, loader, nil)
		Expect(diag).To(HaveNoDiagnostics())
		Expect(table.MustGet("label.Label").Name).To(Equal("Label"))
	})

	It("Should derive filter types once across two schemas of one namespace", func() {
		AddFilterSchema(loader)
		loader.Add("schemas/x/color", `
			Color struct {
				r uint8
			}
		`).Add("schemas/synnax/color", `
			import "schemas/x/color"
			import "schemas/x/filter"

			Key = uuid

			Named struct {
				key   Key { @key }
				light color.Color
			}

			Where filter Named {
				key
			}
		`)
		table, diag := analyzer.Analyze([]string{"schemas/synnax/color"}, loader, nil)
		Expect(diag).To(HaveNoDiagnostics())
		Expect(table.MustGet("color.RetrieveRequest").FilePath).
			To(Equal("schemas/synnax/color.oracle"))
	})

	It("Should report a load failure under the requested file", func() {
		Expect(analyzer.Analyze([]string{"missing"}, loader, nil)).Error().
			To(MatchError(ContainSubstring("failed to load file")))
	})

	It("Should report parse errors under the loaded file path", func() {
		loader.Add("broken", "Label struct {{{{")
		table, diag := analyzer.Analyze([]string{"broken"}, loader, nil)
		Expect(table).To(BeNil())
		Expect(diag.Ok()).To(BeFalse())
		var files []string
		diag.Each(func(file string, _ diagnostics.Diagnostic) {
			files = append(files, file)
		})
		Expect(files).To(ContainElement("broken.oracle"))
	})
})

var _ = Describe("Enum values", func() {
	var loader *MockFileLoader
	BeforeEach(func() { loader = NewMockFileLoader() })
	It("Should refuse two members with one value", func() {
		_, diag := Analyze("Size enum {\none = 1\nuno = 1\n}", "test", loader)
		Expect(diag.Error()).To(ContainSubstring(
			"enum Size members one and uno have the same value 1",
		))
	})

	DescribeTable("Should refuse two string members with one value",
		func(source, message string) {
			table, diag := Analyze(source, "test", loader)
			Expect(diag).To(MatchError(ContainSubstring(message)))
			Expect(table).To(BeNil())
		},
		Entry("in one enum", `
			Mode enum {
				read = "r"
				view = "r"
			}
		`, `enum Mode members read and view have the same value "r"`),
		Entry("from two extended enums", `
			Read enum { read = "r" }
			View enum { view = "r" }
			Mode enum extends Read, View {}
		`, `enum Mode members read and view have the same value "r"`),
	)

	DescribeTable("Should accept values of any width and sign",
		func(members string) {
			_, diag := Analyze("Size enum {\n"+members+"\n}", "test", loader)
			Expect(diag).To(HaveNoDiagnostics())
		},
		Entry("0 and 255 with gaps between members", "low = 0\nmid = 4\nhigh = 255"),
		Entry("a value over 255", "low = 0\nhigh = 230400"),
		Entry("a negative value", "low = -1\nhigh = 1"),
	)
})

var _ = Describe("Union enum discriminator", func() {
	var loader *MockFileLoader
	BeforeEach(func() { loader = NewMockFileLoader() })
	const prelude = `
		Method enum {
			password = "password"
			api_key  = "api_key"
		}
		Credentials struct { username string }
		APIKey struct { key string }
	`
	It("Should borrow a declared enum as the discriminator", func() {
		source := prelude + `
			Proof union on method Method {
				password Credentials
				api_key  APIKey
			}
		`
		table, diag := Analyze(source, "test", loader)
		Expect(diag).To(HaveNoDiagnostics())
		form, ok := table.MustGet("test.Proof").Form.(resolution.UnionForm)
		Expect(ok).To(BeTrue())
		Expect(form.Discriminator).To(Equal("method"))
		Expect(form.BorrowsEnum()).To(BeTrue())
		Expect(form.Enum.Name).To(Equal("test.Method"))
	})
	It("Should leave the enum unset when none is named", func() {
		source := prelude + `
			Proof union on method {
				password Credentials
				api_key  APIKey
			}
		`
		table, diag := Analyze(source, "test", loader)
		Expect(diag).To(HaveNoDiagnostics())
		form, ok := table.MustGet("test.Proof").Form.(resolution.UnionForm)
		Expect(ok).To(BeTrue())
		Expect(form.BorrowsEnum()).
			To(BeFalse())
	})
	DescribeTable("Should reject a borrowed enum that does not fit",
		func(union, message string) {
			_, diag := Analyze(prelude+union, "test", loader)
			Expect(diag.Ok()).To(BeFalse())
			Expect(diag.Error()).To(ContainSubstring(message))
		},
		Entry("variant without a member", `
			Proof union on method Method {
				password Credentials
				api_key  APIKey
				oidc     Credentials
			}
		`, `union Proof declares variant "oidc", which enum Method has no member for`),
		Entry("member without a variant", `
			Proof union on method Method {
				password Credentials
			}
		`, `enum Method member "api_key" has no variant in union Proof`),
		Entry("a struct instead of an enum", `
			Proof union on method Credentials {
				password Credentials
				api_key  APIKey
			}
		`, "union Proof borrows Credentials as its discriminator, which is not an enum"),
		Entry("an unresolved type", `
			Proof union on method Missing {
				password Credentials
				api_key  APIKey
			}
		`, "union Proof borrows unresolved type"),
		Entry("an int enum", `
			Level enum {
				password = 1
				api_key  = 2
			}
			Proof union on method Level {
				password Credentials
				api_key  APIKey
			}
		`, "union Proof borrows int enum Level as its discriminator"),
		Entry("an array of the enum", `
			Proof union on method Method[] {
				password Credentials
				api_key  APIKey
			}
		`, "union Proof: the discriminator type must be a plain enum reference"),
		Entry("an optional enum", `
			Proof union on method Method? {
				password Credentials
				api_key  APIKey
			}
		`, "union Proof: the discriminator type must be a plain enum reference"),
		Entry("a map", `
			Proof union on method map<string, Method> {
				password Credentials
				api_key  APIKey
			}
		`, "union Proof: the discriminator type must be a plain enum reference"),
	)
	It("Should reject an enum omitted in a language the union generates in", func() {
		source := `
			@ts output "out"
			Method enum {
				password = "password"
				@ts omit
			}
			Credentials struct { username string }
			Proof union on method Method {
				password Credentials
			}
		`
		_, diag := Analyze(source, "test", loader)
		Expect(diag.String()).To(ContainSubstring(
			"test.Proof generates for ts but its discriminator enum references " +
				"test.Method, which is omitted in ts",
		))
	})
	DescribeTable(
		"Should reject a variant type omitted in a language the union generates in",
		func(lang string) {
			source := `
				@` + lang + ` output "out"
				Credentials struct {
					username string
					@` + lang + ` omit
				}
				Proof union on method {
					password Credentials
				}
			`
			_, diag := Analyze(source, "test", loader)
			Expect(diag.String()).To(ContainSubstring(
				"test.Proof generates for " + lang + " but variant password " +
					"references test.Credentials, which is omitted in " + lang,
			))
		},
		Entry("Go", "go"),
		Entry("TypeScript", "ts"),
		Entry("Python", "py"),
		Entry("C++", "cpp"),
	)
	Describe("Imported enum and variant bases", func() {
		BeforeEach(func() {
			loader.Add("schemas/x/payload", `
				Kind enum {
					float = "float"
					json  = "json"
				}
				FloatRead struct {
					fill float64?
				}
			`)
		})
		It("Should borrow an imported enum and extend imported variant bases", func() {
			source := `
				import "schemas/x/payload"
				Base struct { key string }
				ReadField union on type payload.Kind extends Base {
					float extends payload.FloatRead {}
					json {}
				}
			`
			table, diag := Analyze(source, "test", loader)
			Expect(diag).To(HaveNoDiagnostics())
			field := table.MustGet("test.ReadField")
			form, ok := field.Form.(resolution.UnionForm)
			Expect(ok).To(BeTrue())
			Expect(form.BorrowsEnum()).To(BeTrue())
			Expect(form.Enum.Name).To(Equal("payload.Kind"))
			float := MustBeOK(form.Variant("float"))
			fields := resolution.UnifiedVariantFields(field, float, table)
			names := make([]string, len(fields))
			for i, f := range fields {
				names[i] = f.Name
			}
			Expect(names).To(Equal([]string{"key", "fill"}))
		})
		It("Should reject a variant the imported enum has no member for", func() {
			source := `
				import "schemas/x/payload"
				ReadField union on type payload.Kind {
					float extends payload.FloatRead {}
					json {}
					bytes {}
				}
			`
			_, diag := Analyze(source, "test", loader)
			Expect(diag.Ok()).To(BeFalse())
			Expect(diag.Error()).To(ContainSubstring(
				`union ReadField declares variant "bytes", which enum Kind has no member`,
			))
		})
	})
})

var _ = Describe("Removed enum members", func() {
	var loader *MockFileLoader
	BeforeEach(func() { loader = NewMockFileLoader() })
	analyze := func(source string) *diagnostics.Files {
		GinkgoHelper()
		_, diag := Analyze(source, "test", loader)
		return diag
	}

	It("Should accept a removed member that names a migration key", func() {
		diag := analyze(`Mode enum {
    read = "read"

    @removed write "v1_drop_write_modes"
}`)
		Expect(diag).To(HaveNoDiagnostics())
	})

	It("Should refuse a removed member that the enum still declares", func() {
		Expect(analyze(`Mode enum {
    read  = "read"
    write = "write"

    @removed write "v1_drop_write_modes"
}`).Error()).To(ContainSubstring(
			"enum Mode removes member write, but still declares it",
		))
	})

	DescribeTable("Should refuse a removed member with no migration key",
		func(expr string) {
			Expect(analyze("Mode enum {\n    read = \"read\"\n\n    " + expr + "\n}").
				Error()).To(ContainSubstring(
				"enum Mode removes member write, but names no migration key",
			))
		},
		Entry("no value", "@removed write"),
		Entry("an empty key", `@removed write ""`),
		Entry("a key that is not a string", "@removed write 1"),
	)

	It("Should refuse a union that borrows an enum with @removed", func() {
		Expect(analyze(`Mode enum {
    read = "read"

    @removed write "v1_drop_write_modes"
}

Read struct {
    path string
}

Op union on mode Mode {
    read Read
}`).Error()).To(ContainSubstring(
			"union Op borrows enum Mode, which has @removed",
		))
	})

	DescribeTable("Should check whether an imex type reaches an enum with @removed",
		func(field, marker string, ok bool) {
			diag := analyze(`Mode enum {
    read = "read"

    @removed write "v1_drop_write_modes"
}

Access struct {
    mode Mode
}

Doc struct {
    key  uuid
    ` + field + `

    @go imex ` + marker + `
}`)
			if ok {
				Expect(diag).To(HaveNoDiagnostics())
				return
			}
			Expect(diag.Error()).To(ContainSubstring(
				"Doc has @go imex and reaches enum test.Mode, which has @removed",
			))
		},
		Entry("a direct field", "mode Mode", "", false),
		Entry("a nested struct", "access Access", "", false),
		Entry("an array", "modes Mode[]", "", false),
		Entry("a hand-written export", "mode Mode", "hand", false),
		Entry("an omit field", "mode Mode { @go marshal omit }", "", true),
		Entry("only a generated schema", "mode Mode", "schema", true),
	)

	It("Should refuse @removed on a type that is not an enum", func() {
		Expect(analyze(`Mode struct {
    read string

    @removed write "v1_drop_write_modes"
}`).Error()).To(ContainSubstring(
			"Mode has @removed, but only an enum can remove a member",
		))
	})
})

var _ = Describe("Enums that drop unknown values", func() {
	var loader *MockFileLoader
	BeforeEach(func() { loader = NewMockFileLoader() })
	analyze := func(source string) *diagnostics.Files {
		GinkgoHelper()
		_, diag := Analyze(source, "test", loader)
		return diag
	}
	const tag = `Tag enum {
    a = "a"

    @unknown drop
}
`

	It("Should accept a list of the enum", func() {
		diag := analyze(tag + `
Doc struct {
    tags Tag[] = []
}`)
		Expect(diag).To(HaveNoDiagnostics())
	})

	DescribeTable("Should refuse a field that holds the enum outside a list",
		func(fieldType string) {
			Expect(analyze(tag + "\nDoc struct {\n    tag " + fieldType + "\n}").
				Error()).To(ContainSubstring(
				"field tag of Doc holds enum Tag, which has @unknown drop",
			))
		},
		Entry("a single value", "Tag"),
		Entry("an optional value", "Tag?"),
		Entry("a map key", "map<Tag, string>"),
		Entry("a fixed-size list", "Tag[2]"),
	)

	It("Should accept the enum in a filter operator", func() {
		AddFilterSchema(loader)
		diag := analyze(`import "schemas/x/filter"

` + tag + `
Doc struct {
    key  uuid { @key }
    tags Tag[]
}

Where filter Doc {
    tags
}`)
		Expect(diag).To(HaveNoDiagnostics())
	})

	DescribeTable("Should refuse the enum in a nested single-value position",
		func(decls, fieldType string) {
			Expect(analyze(tag + decls + "\nDoc struct {\n    tag " + fieldType +
				"\n}").Error()).To(ContainSubstring(
				"field tag of Doc holds enum Tag, which has @unknown drop",
			))
		},
		Entry("a generic argument", "\nBox struct<T> {\n    v T\n}\n", "Box<Tag>"),
		Entry("a generic argument that the struct holds in a list",
			"\nBag struct<T> {\n    items T[]?\n}\n", "Bag<Tag>"),
		Entry("a nested map", "", "map<string, Tag[2]>"),
		Entry("an alias of a fixed-size list", "\nPair = Tag[2]\n", "Pair"),
		Entry("an alias of a list", "\nTags = Tag[]\n", "Tags"),
		Entry("a distinct type", "\nLabel Tag\n", "Label"),
	)

	DescribeTable(
		"Should refuse a type that takes its shape from a type over the enum",
		func(decl, name string) {
			Expect(analyze(tag + `
Box struct<T> {
    v T
}

` + decl).Error()).To(ContainSubstring(
				name + " takes its shape from a type that holds enum Tag",
			))
		},
		Entry(
			"a struct base",
			"Doc struct extends Box<Tag> {\n    name string\n}",
			"Doc",
		),
		Entry("a union base", `A struct {
    x string
}

U union on kind extends Box<Tag> {
    a A
}`, "U"),
		Entry("a union variant", "U union on kind {\n    a Box<Tag>\n}", "U"),
	)

	DescribeTable("Should refuse a malformed @unknown domain",
		func(source, message string) {
			Expect(analyze(source).Error()).To(ContainSubstring(message))
		},
		Entry("an int enum", "Tag enum {\n    a = 1\n\n    @unknown drop\n}",
			"only a string enum can drop unknown values"),
		Entry("another expression", "Tag enum {\n    a = \"a\"\n\n    @unknown keep\n}",
			"whose one form is @unknown drop"),
		Entry("a value", "Tag enum {\n    a = \"a\"\n\n    @unknown drop 1\n}",
			"whose one form is @unknown drop"),
	)

	DescribeTable("Should refuse a @validate rule on a list of the enum",
		func(rule string) {
			Expect(
				analyze(tag + "\nDoc struct {\n    tags Tag[] {\n        @validate " +
					rule + "\n    }\n}").Error(),
			).To(ContainSubstring(
				"field tags of Doc is a list of enum Tag, which has @unknown drop; " +
					"it cannot have @validate rules",
			))
		},
		Entry("required", "required"),
		Entry("min_length", "min_length 1"),
		Entry("max_length", "max_length 2"),
	)

	It("Should refuse a union that borrows the enum", func() {
		Expect(analyze(tag + `
A struct {
    x string
}

U union on tag Tag {
    a A
}`).Error()).To(ContainSubstring("union U borrows enum Tag, which has @unknown drop"))
	})
})
