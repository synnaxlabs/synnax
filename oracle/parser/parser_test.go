// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package parser_test

import (
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/oracle/parser"
	. "github.com/synnaxlabs/x/testutil"
	"go.lsp.dev/protocol"
)

func asStructFull(structDef parser.IStructDefContext) *parser.StructFullContext {
	GinkgoHelper()
	full, ok := structDef.(*parser.StructFullContext)
	Expect(ok).To(BeTrue())
	return full
}

func asTypeRefNormal(typeRef parser.ITypeRefContext) *parser.TypeRefNormalContext {
	GinkgoHelper()
	normal, ok := typeRef.(*parser.TypeRefNormalContext)
	Expect(ok).To(BeTrue())
	return normal
}

var _ = Describe("Parser", func() {
	Describe("Schema Parsing", func() {
		It("Should parse an empty schema", func() {
			schema := MustSucceed(parser.Parse(``))
			Expect(schema).NotTo(BeNil())
			Expect(schema.AllDefinition()).To(BeEmpty())
			Expect(schema.AllImportStmt()).To(BeEmpty())
		})

		It("Should parse a schema with comments only", func() {
			schema := MustSucceed(parser.Parse(`
				// This is a comment
				/* This is a
				   multi-line comment */
			`))
			Expect(schema).NotTo(BeNil())
		})
	})

	Describe("Import Statements", func() {
		It("Should parse a single import", func() {
			schema := MustSucceed(parser.Parse(`import "schema/core/label"`))
			Expect(schema.AllImportStmt()).To(HaveLen(1))
			Expect(
				schema.ImportStmt(0).STRING_LIT().GetText(),
			).To(Equal(`"schema/core/label"`))
		})

		It("Should parse multiple imports", func() {
			schema := MustSucceed(parser.Parse(`
				import "schema/core/label"
				import "schema/core/channel"
				import "schema/visualization/schematic"
			`))
			Expect(schema.AllImportStmt()).To(HaveLen(3))
		})
	})

	Describe("File-Level Domains", func() {
		It("Should parse a file-level domain with string output", func() {
			schema := MustSucceed(parser.Parse(`@ts output "client/ts/src/rack"`))
			Expect(schema.AllFileDomain()).To(HaveLen(1))
			fd := schema.FileDomain(0)
			Expect(fd.IDENT().GetText()).To(Equal("ts"))
			content := fd.DomainContent()
			Expect(content).NotTo(BeNil())
			// Single expression (not a block)
			expr := content.Expression()
			Expect(expr).NotTo(BeNil())
			Expect(expr.IDENT().GetText()).To(Equal("output"))
		})

		It("Should parse multiple file-level domains", func() {
			schema := MustSucceed(parser.Parse(`
				@ts output "client/ts/src/rack"
				@py output "client/py/synnax/rack"
			`))
			Expect(schema.AllFileDomain()).To(HaveLen(2))
		})
	})

	Describe("Struct Definitions", func() {
		It("Should parse a simple struct with no fields", func() {
			schema := MustSucceed(parser.Parse(`Empty struct {}`))
			Expect(schema.AllDefinition()).To(HaveLen(1))
			structDef := asStructFull(schema.Definition(0).StructDef())
			Expect(structDef).NotTo(BeNil())
			Expect(structDef.IDENT().GetText()).To(Equal("Empty"))
		})

		It("Should parse a struct with simple fields", func() {
			schema := MustSucceed(parser.Parse(`
				Range struct {
					key uuid
					name string
					description string?
				}
			`))
			structDef := asStructFull(schema.Definition(0).StructDef())
			fields := structDef.StructBody().AllFieldDef()
			Expect(fields).To(HaveLen(3))

			Expect(fields[0].IDENT().GetText()).To(Equal("key"))
			tr0 := asTypeRefNormal(fields[0].TypeRef())
			Expect(tr0.QualifiedIdent().IDENT(0).GetText()).To(Equal("uuid"))
			Expect(tr0.TypeModifiers()).To(BeNil())

			Expect(fields[1].IDENT().GetText()).To(Equal("name"))
			tr1 := asTypeRefNormal(fields[1].TypeRef())
			Expect(tr1.QualifiedIdent().IDENT(0).GetText()).To(Equal("string"))

			Expect(fields[2].IDENT().GetText()).To(Equal("description"))
			tr2 := asTypeRefNormal(fields[2].TypeRef())
			Expect(tr2.TypeModifiers()).NotTo(BeNil())
			Expect(tr2.TypeModifiers().QUESTION()).NotTo(BeNil())
		})

		It("Should parse array type fields", func() {
			schema := MustSucceed(parser.Parse(`
				Range struct {
					labels uuid[]
					tags string[]?
				}
			`))
			structDef := asStructFull(schema.Definition(0).StructDef())
			fields := structDef.StructBody().AllFieldDef()
			Expect(fields).To(HaveLen(2))

			tr0 := asTypeRefNormal(fields[0].TypeRef())
			Expect(tr0.ArrayModifier()).NotTo(BeNil())
			Expect(tr0.TypeModifiers()).To(BeNil())

			tr1 := asTypeRefNormal(fields[1].TypeRef())
			Expect(tr1.ArrayModifier()).NotTo(BeNil())
			Expect(tr1.TypeModifiers()).NotTo(BeNil())
			Expect(tr1.TypeModifiers().QUESTION()).NotTo(BeNil())
		})

		It("Should parse qualified type references", func() {
			schema := MustSucceed(parser.Parse(`
				Range struct {
					channel channel.Channel
					labels label.Label[]
				}
			`))
			structDef := asStructFull(schema.Definition(0).StructDef())
			fields := structDef.StructBody().AllFieldDef()

			tr0 := asTypeRefNormal(fields[0].TypeRef())
			qualIdent := tr0.QualifiedIdent()
			Expect(qualIdent.IDENT(0).GetText()).To(Equal("channel"))
			Expect(qualIdent.IDENT(1).GetText()).To(Equal("Channel"))

			tr1 := asTypeRefNormal(fields[1].TypeRef())
			qualIdent2 := tr1.QualifiedIdent()
			Expect(qualIdent2.IDENT(0).GetText()).To(Equal("label"))
			Expect(qualIdent2.IDENT(1).GetText()).To(Equal("Label"))
			Expect(tr1.ArrayModifier()).NotTo(BeNil())
		})

		It("Should parse map type fields", func() {
			schema := MustSucceed(parser.Parse(`
				Config struct {
					settings map<string, string>
					counts map<string, uint32>?
				}
			`))
			structDef := asStructFull(schema.Definition(0).StructDef())
			fields := structDef.StructBody().AllFieldDef()
			Expect(fields).To(HaveLen(2))

			tr0, ok := fields[0].TypeRef().(*parser.TypeRefMapContext)
			Expect(ok).To(BeTrue())
			mapType := tr0.MapType()
			Expect(mapType).NotTo(BeNil())
			typeRefs := mapType.AllTypeRef()
			Expect(typeRefs).To(HaveLen(2))
			keyType := asTypeRefNormal(typeRefs[0])
			Expect(keyType.QualifiedIdent().IDENT(0).GetText()).To(Equal("string"))
			valueType := asTypeRefNormal(typeRefs[1])
			Expect(valueType.QualifiedIdent().IDENT(0).GetText()).To(Equal("string"))

			tr1, ok := fields[1].TypeRef().(*parser.TypeRefMapContext)
			Expect(ok).To(BeTrue())
			Expect(tr1.TypeModifiers()).NotTo(BeNil())
			Expect(tr1.TypeModifiers().QUESTION()).NotTo(BeNil())
		})
	})

	Describe("Action Definitions", func() {
		It("Should parse an action with no extends clause", func() {
			schema := MustSucceed(parser.Parse(`
				Schematic struct {
					key uuid

					action Rename {
						name string
					}
				}
			`))
			structDef := asStructFull(schema.Definition(0).StructDef())
			actions := structDef.StructBody().AllActionDef()
			Expect(actions).To(HaveLen(1))
			Expect(actions[0].IDENT().GetText()).To(Equal("Rename"))
			Expect(actions[0].EXTENDS()).To(BeNil())
		})

		It("Should parse an action that extends a single struct", func() {
			schema := MustSucceed(parser.Parse(`
				Schematic struct {
					key uuid

					action Rename extends Named {
						extra string
					}
				}
			`))
			structDef := asStructFull(schema.Definition(0).StructDef())
			action := structDef.StructBody().AllActionDef()[0]
			Expect(action.EXTENDS()).NotTo(BeNil())
			refs := action.TypeRefList().AllTypeRef()
			Expect(refs).To(HaveLen(1))
			Expect(
				asTypeRefNormal(refs[0]).QualifiedIdent().IDENT(0).GetText(),
			).To(Equal("Named"))
		})

		It("Should parse an action that extends multiple structs", func() {
			schema := MustSucceed(parser.Parse(`
				Schematic struct {
					key uuid

					action Combine extends A, B {}
				}
			`))
			structDef := asStructFull(schema.Definition(0).StructDef())
			action := structDef.StructBody().AllActionDef()[0]
			refs := action.TypeRefList().AllTypeRef()
			Expect(refs).To(HaveLen(2))
			Expect(
				asTypeRefNormal(refs[0]).QualifiedIdent().IDENT(0).GetText(),
			).To(Equal("A"))
			Expect(
				asTypeRefNormal(refs[1]).QualifiedIdent().IDENT(0).GetText(),
			).To(Equal("B"))
		})

		It("Should parse an action that aliases a struct", func() {
			schema := MustSucceed(parser.Parse(`
				Schematic struct {
					key uuid

					action Set = patch.Set

					action Rename {
						name string
					}
				}
			`))
			structDef := asStructFull(schema.Definition(0).StructDef())
			actions := structDef.StructBody().AllActionDef()
			Expect(actions).To(HaveLen(2))
			Expect(actions[0].IDENT().GetText()).To(Equal("Set"))
			Expect(actions[0].ActionBody()).To(BeNil())
			qi := asTypeRefNormal(actions[0].TypeRef()).QualifiedIdent()
			Expect(qi.IDENT(0).GetText()).To(Equal("patch"))
			Expect(qi.IDENT(1).GetText()).To(Equal("Set"))
			Expect(actions[1].TypeRef()).To(BeNil())
		})

		It("Should parse the doc body of an action alias", func() {
			schema := MustSucceed(parser.Parse(`
				Schematic struct {
					action Set = patch.Set {
						@doc value "sets a value."
					}
				}
			`))
			structDef := asStructFull(schema.Definition(0).StructDef())
			action := structDef.StructBody().ActionDef(0)
			Expect(action.TypeRef().GetText()).To(Equal("patch.Set"))
			domains := action.AliasBody().AllDomain()
			Expect(domains).To(HaveLen(1))
			Expect(domains[0].IDENT().GetText()).To(Equal("doc"))
			Expect(domains[0].DomainContent().GetText()).
				To(Equal(`value"sets a value."`))
		})

		It("Should reject a field in the body of an action alias", func() {
			_, diag := parser.Parse(`
				Schematic struct {
					action Set = patch.Set {
						name string
					}
				}
			`)
			Expect(diag).To(MatchError(ContainSubstring(
				"extraneous input 'name' expecting {'}', '@', NEWLINE}",
			)))
			Expect(diag.Ok()).To(BeFalse())
		})

		It("Should parse actions in a union body beside its variants", func() {
			schema := MustSucceed(parser.Parse(`
				Shape union on type {
					circle {
						radius float64
					}
					square Square

					action Rename {
						name string
					}

					action Move extends Offset {}
				}
			`))
			body := schema.Definition(0).UnionDef().UnionBody()
			Expect(body.AllUnionVariant()).To(HaveLen(2))
			actions := body.AllActionDef()
			Expect(actions).To(HaveLen(2))
			Expect(actions[0].IDENT().GetText()).To(Equal("Rename"))
			Expect(actions[1].IDENT().GetText()).To(Equal("Move"))
			Expect(actions[1].EXTENDS()).NotTo(BeNil())
		})

		It("Should parse a union action with only domains as an action", func() {
			schema := MustSucceed(parser.Parse(`
				Shape union on type {
					circle {}

					action Reset {
						@doc value "resets the shape."
					}
				}
			`))
			body := schema.Definition(0).UnionDef().UnionBody()
			Expect(body.AllUnionVariant()).To(HaveLen(1))
			actions := body.AllActionDef()
			Expect(actions).To(HaveLen(1))
			Expect(actions[0].IDENT().GetText()).To(Equal("Reset"))
		})
	})

	Describe("Inline Field Domains", func() {
		It("Should parse a field with an inline domain", func() {
			schema := MustSucceed(parser.Parse(`
				Range struct {
					key uuid @key
				}
			`))
			structDef := asStructFull(schema.Definition(0).StructDef())
			field := structDef.StructBody().FieldDef(0)
			inlineDomains := field.AllInlineDomain()
			Expect(inlineDomains).To(HaveLen(1))
			Expect(inlineDomains[0].IDENT().GetText()).To(Equal("key"))
			Expect(inlineDomains[0].DomainContent()).To(BeNil())
		})

		It("Should parse a field with inline domain with value", func() {
			schema := MustSucceed(parser.Parse(`
				Range struct {
					name string @validate required
				}
			`))
			structDef := asStructFull(schema.Definition(0).StructDef())
			field := structDef.StructBody().FieldDef(0)
			inlineDomains := field.AllInlineDomain()
			Expect(inlineDomains).To(HaveLen(1))
			Expect(inlineDomains[0].IDENT().GetText()).To(Equal("validate"))
			content := inlineDomains[0].DomainContent()
			Expect(content).NotTo(BeNil())
			// Single expression (not a block)
			expr := content.Expression()
			Expect(expr).NotTo(BeNil())
			Expect(expr.IDENT().GetText()).To(Equal("required"))
		})

		It("Should parse a field with multiple inline domains", func() {
			schema := MustSucceed(parser.Parse(`
				Range struct {
					name string @validate required @query eq
				}
			`))
			structDef := asStructFull(schema.Definition(0).StructDef())
			field := structDef.StructBody().FieldDef(0)
			inlineDomains := field.AllInlineDomain()
			Expect(inlineDomains).To(HaveLen(2))
			Expect(inlineDomains[0].IDENT().GetText()).To(Equal("validate"))
			Expect(inlineDomains[1].IDENT().GetText()).To(Equal("query"))
		})

		It("Should parse an inline domain with a block", func() {
			schema := MustSucceed(parser.Parse(`
				Range struct {
					name string @validate {
						required
						max_length 255
						min_length 1
					}
				}
			`))
			structDef := asStructFull(schema.Definition(0).StructDef())
			field := structDef.StructBody().FieldDef(0)
			inlineDomains := field.AllInlineDomain()
			Expect(inlineDomains).To(HaveLen(1))

			content := inlineDomains[0].DomainContent()
			Expect(content).NotTo(BeNil())
			block := content.DomainBlock()
			Expect(block).NotTo(BeNil())
			exprs := block.AllExpression()
			Expect(exprs).To(HaveLen(3))

			Expect(exprs[0].IDENT().GetText()).To(Equal("required"))
			Expect(exprs[0].AllExpressionValue()).To(BeEmpty())

			Expect(exprs[1].IDENT().GetText()).To(Equal("max_length"))
			Expect(exprs[1].ExpressionValue(0).INT_LIT().GetText()).To(Equal("255"))

			Expect(exprs[2].IDENT().GetText()).To(Equal("min_length"))
			Expect(exprs[2].ExpressionValue(0).INT_LIT().GetText()).To(Equal("1"))
		})

		It("Should parse domain expressions with string literals", func() {
			schema := MustSucceed(parser.Parse(`
				User struct {
					name string @validate {
						default "untitled"
						pattern "[a-z]+"
					}
				}
			`))
			structDef := asStructFull(schema.Definition(0).StructDef())
			field := structDef.StructBody().FieldDef(0)
			content := field.InlineDomain(0).DomainContent()
			block := content.DomainBlock()
			exprs := block.AllExpression()

			Expect(exprs[0].IDENT().GetText()).To(Equal("default"))
			Expect(
				exprs[0].ExpressionValue(0).STRING_LIT().GetText(),
			).To(Equal(`"untitled"`))

			Expect(exprs[1].IDENT().GetText()).To(Equal("pattern"))
			Expect(
				exprs[1].ExpressionValue(0).STRING_LIT().GetText(),
			).To(Equal(`"[a-z]+"`))
		})

		It("Should parse domain expressions with identifier values", func() {
			schema := MustSucceed(parser.Parse(`
				Range struct {
					labels uuid[] @relation {
						target label.Label
						cardinality many_to_many
					}
				}
			`))
			structDef := asStructFull(schema.Definition(0).StructDef())
			field := structDef.StructBody().FieldDef(0)
			content := field.InlineDomain(0).DomainContent()
			block := content.DomainBlock()
			exprs := block.AllExpression()

			Expect(exprs[0].IDENT().GetText()).To(Equal("target"))

			Expect(exprs[1].IDENT().GetText()).To(Equal("cardinality"))
			qualIdent := exprs[1].ExpressionValue(0).QualifiedIdent()
			Expect(qualIdent.IDENT(0).GetText()).To(Equal("many_to_many"))
		})

		It("Should parse domain expressions with triple-quoted strings", func() {
			schema := MustSucceed(parser.Parse(`
				Range struct {
					name string @doc value """
						This is a multi-line
						documentation string.
					"""
				}
			`))
			structDef := asStructFull(schema.Definition(0).StructDef())
			field := structDef.StructBody().FieldDef(0)
			inlineDomains := field.AllInlineDomain()
			Expect(inlineDomains).To(HaveLen(1))
			Expect(inlineDomains[0].IDENT().GetText()).To(Equal("doc"))
			content := inlineDomains[0].DomainContent()
			Expect(content).NotTo(BeNil())
			expr := content.Expression()
			Expect(expr).NotTo(BeNil())
			Expect(expr.IDENT().GetText()).To(Equal("value"))
			Expect(expr.ExpressionValue(0).TRIPLE_STRING_LIT()).NotTo(BeNil())
		})

		It("Should parse a simple triple-quoted string", func() {
			schema := MustSucceed(parser.Parse(`
				Test struct {
					@doc value """Hello, world!"""
				}
			`))
			structDef := asStructFull(schema.Definition(0).StructDef())
			domains := structDef.StructBody().AllDomain()
			Expect(domains).To(HaveLen(1))
			Expect(domains[0].IDENT().GetText()).To(Equal("doc"))
			content := domains[0].DomainContent()
			Expect(content).NotTo(BeNil())
			expr := content.Expression()
			Expect(expr).NotTo(BeNil())
			val := expr.ExpressionValue(0)
			Expect(val.TRIPLE_STRING_LIT()).NotTo(BeNil())
			Expect(val.TRIPLE_STRING_LIT().GetText()).To(Equal(`"""Hello, world!"""`))
		})
	})

	Describe("Field Body Domains", func() {
		It("Should parse a field with a body containing domains", func() {
			schema := MustSucceed(parser.Parse(`
				Range struct {
					name string {
						@validate {
							required
						}
						@query eq
					}
				}
			`))
			structDef := asStructFull(schema.Definition(0).StructDef())
			field := structDef.StructBody().FieldDef(0)
			fieldBody := field.FieldBody()
			Expect(fieldBody).NotTo(BeNil())
			domains := fieldBody.AllDomain()
			Expect(domains).To(HaveLen(2))
			Expect(domains[0].IDENT().GetText()).To(Equal("validate"))
			Expect(domains[1].IDENT().GetText()).To(Equal("query"))
		})
	})

	Describe("Struct-Level Domains", func() {
		It("Should parse struct-level domains", func() {
			schema := MustSucceed(parser.Parse(`
				Range struct {
					key uuid
					name string

					@index {
						composite name created_at sorted
						unique name workspace
					}
				}
			`))
			structDef := asStructFull(schema.Definition(0).StructDef())
			structBody := structDef.StructBody()

			// Should have 2 fields and 1 domain
			Expect(structBody.AllFieldDef()).To(HaveLen(2))
			Expect(structBody.AllDomain()).To(HaveLen(1))

			domain := structBody.Domain(0)
			Expect(domain.IDENT().GetText()).To(Equal("index"))
			Expect(domain.DomainContent().DomainBlock().AllExpression()).To(HaveLen(2))
		})
	})

	Describe("Enum Definitions", func() {
		It("Should parse an enum with integer values", func() {
			schema := MustSucceed(parser.Parse(`
				TaskState enum {
					pending = 0
					running = 1
					completed = 2
					failed = 3
				}
			`))
			Expect(schema.AllDefinition()).To(HaveLen(1))
			enumDef := schema.Definition(0).EnumDef()
			Expect(enumDef).NotTo(BeNil())
			Expect(enumDef.IDENT(0).GetText()).To(Equal("TaskState"))

			values := enumDef.EnumBody().AllEnumValue()
			Expect(values).To(HaveLen(4))
			Expect(values[0].VariantName().GetText()).To(Equal("pending"))
			Expect(values[0].INT_LIT().GetText()).To(Equal("0"))
			Expect(values[3].VariantName().GetText()).To(Equal("failed"))
			Expect(values[3].INT_LIT().GetText()).To(Equal("3"))
		})

		It("Should parse an enum with string values", func() {
			schema := MustSucceed(parser.Parse(`
				DataType enum {
					float32 = "float32"
					float64 = "float64"
					int32 = "int32"
				}
			`))
			enumDef := schema.Definition(0).EnumDef()
			values := enumDef.EnumBody().AllEnumValue()
			Expect(values).To(HaveLen(3))
			Expect(values[0].VariantName().GetText()).To(Equal("float32"))
			Expect(values[0].STRING_LIT().GetText()).To(Equal(`"float32"`))
		})

		It("Should parse an enum value with a body block containing domains", func() {
			schema := MustSucceed(parser.Parse(`
				TaskState enum {
					pending = 0 {
						@doc description "The task is waiting to be executed"
					}
					running = 1 {
						@doc description "The task is currently being executed"
					}
					completed = 2
				}
			`))
			enumDef := schema.Definition(0).EnumDef()
			values := enumDef.EnumBody().AllEnumValue()
			Expect(values).To(HaveLen(3))

			// First value has a body with a domain
			Expect(values[0].VariantName().GetText()).To(Equal("pending"))
			Expect(values[0].EnumValueBody()).NotTo(BeNil())
			domains0 := values[0].EnumValueBody().AllDomain()
			Expect(domains0).To(HaveLen(1))
			Expect(domains0[0].IDENT().GetText()).To(Equal("doc"))

			// Second value also has a body
			Expect(values[1].VariantName().GetText()).To(Equal("running"))
			domains1 := values[1].EnumValueBody().AllDomain()
			Expect(domains1).To(HaveLen(1))
			Expect(domains1[0].IDENT().GetText()).To(Equal("doc"))

			// Third value has no body
			Expect(values[2].VariantName().GetText()).To(Equal("completed"))
			Expect(values[2].EnumValueBody()).To(BeNil())
		})

		DescribeTable("Should parse a member that has a keyword as its name",
			func(name string) {
				schema := MustSucceed(parser.Parse(
					"Kind enum {\n    first = 0\n    " + name + " = 1\n}",
				))
				values := schema.Definition(0).EnumDef().EnumBody().AllEnumValue()
				Expect(values).To(HaveLen(2))
				Expect(values[1].VariantName().GetText()).To(Equal(name))
				Expect(values[1].INT_LIT().GetText()).To(Equal("1"))
			},
			Entry("struct", "struct"),
			Entry("enum", "enum"),
			Entry("map", "map"),
			Entry("union", "union"),
			Entry("extends", "extends"),
			Entry("import", "import"),
		)
	})

	Describe("Duration Defaults", func() {
		DescribeTable("Should lex a duration literal as one token",
			func(lit string) {
				schema := MustSucceed(parser.Parse(
					"Cfg struct {\n    t telem.TimeSpan = " + lit + "\n}",
				))
				structDef := asStructFull(schema.Definition(0).StructDef())
				def := structDef.StructBody().FieldDef(0).FieldDefault()
				Expect(def.DURATION_LIT().GetText()).To(Equal(lit))
			},
			Entry("one unit", "5s"),
			Entry("a two-letter unit", "250ms"),
			Entry("a fraction", "1.5us"),
			Entry("a compound", "1h2m3s4ms5us6ns"),
			Entry("a negative", "-2m"),
		)

		It("Should lex a number with no unit as an integer", func() {
			schema := MustSucceed(parser.Parse("Cfg struct {\n    t int64 = 5\n}"))
			structDef := asStructFull(schema.Definition(0).StructDef())
			def := structDef.StructBody().FieldDef(0).FieldDefault()
			Expect(def.DURATION_LIT()).To(BeNil())
			Expect(def.ExpressionValue().INT_LIT().GetText()).To(Equal("5"))
		})
	})

	Describe("Rate Defaults", func() {
		DescribeTable("Should lex a rate literal as one token",
			func(lit string) {
				schema := MustSucceed(parser.Parse(
					"Cfg struct {\n    r telem.Rate = " + lit + "\n}",
				))
				structDef := asStructFull(schema.Definition(0).StructDef())
				def := structDef.StructBody().FieldDef(0).FieldDefault()
				Expect(def.RATE_LIT().GetText()).To(Equal(lit))
			},
			Entry("hertz", "25Hz"),
			Entry("kilohertz", "1kHz"),
			Entry("megahertz", "2MHz"),
			Entry("a fraction", "0.2Hz"),
		)

		It("Should lex a rate rule value as one token", func() {
			schema := MustSucceed(parser.Parse(
				"Cfg struct {\n    r telem.Rate { @validate max 50kHz }\n}",
			))
			structDef := asStructFull(schema.Definition(0).StructDef())
			field := structDef.StructBody().FieldDef(0)
			expr := field.FieldBody().AllDomain()[0].DomainContent().Expression()
			Expect(expr.RATE_LIT(0).GetText()).To(Equal("50kHz"))
		})
	})

	Describe("Struct Aliases", func() {
		It("Should parse a simple struct alias", func() {
			schema := MustSucceed(parser.Parse(`Status = status.Status<Details>`))
			Expect(schema.AllDefinition()).To(HaveLen(1))
			structDef := schema.Definition(0).StructDef()
			alias, ok := structDef.(*parser.StructAliasContext)
			Expect(ok).To(BeTrue())
			Expect(alias.IDENT().GetText()).To(Equal("Status"))
		})
	})

	Describe("Complete Schema", func() {
		It("Should parse a complete schema with new syntax", func() {
			schema := MustSucceed(parser.Parse(`
				import "schema/core/label"

				@ts output "client/ts/src/range"

				Range struct {
					key uuid @key

					name string @validate {
						required
						max_length 255
					}

					labels uuid[] @relation {
						target label.Label
						cardinality many_to_many
					}

					time_range time_range @validate required

					created_at timestamp @validate {
						default now
						immutable
					}

					parent uuid? @relation {
						target Range
						self
					}

					@resource type "range"
				}
			`))
			Expect(schema.AllImportStmt()).To(HaveLen(1))
			Expect(schema.AllFileDomain()).To(HaveLen(1))
			Expect(schema.AllDefinition()).To(HaveLen(1))

			structDef := asStructFull(schema.Definition(0).StructDef())
			Expect(structDef.IDENT().GetText()).To(Equal("Range"))
			Expect(structDef.StructBody().AllFieldDef()).To(HaveLen(6))
			Expect(structDef.StructBody().AllDomain()).To(HaveLen(1))
		})
	})

	Describe("Error Handling", func() {
		It("Should report syntax errors", func() {
			_, diag := parser.Parse(`struct { }`) // name should be before struct
			Expect(diag).To(MatchError(ContainSubstring("mismatched input 'struct'")))
			Expect(diag.Ok()).To(BeFalse())
		})

		It("Should report errors for missing braces", func() {
			_, diag := parser.Parse(`Range struct key uuid`)
			Expect(diag).To(MatchError(ContainSubstring("mismatched input 'key'")))
			Expect(diag.Ok()).To(BeFalse())
		})

		It("Should report errors for an enum value without a literal", func() {
			_, diag := parser.Parse(`
				State enum {
					pending =
				}
			`)
			Expect(
				diag,
			).To(MatchError(ContainSubstring("missing {STRING_LIT, INT_LIT}")))
			Expect(diag.Ok()).To(BeFalse())
		})

		It("Should parse an enum that omits members of another enum", func() {
			schema := MustSucceed(parser.Parse(`
				DataType enum of telem.DataType omit {
					json
					bytes
				}
			`))
			enumDef := schema.Definition(0).EnumDef()
			Expect(enumDef.IDENT(2).GetText()).To(Equal("omit"))
			Expect(enumDef.EnumBody().AllEnumValue()).To(HaveLen(2))
		})

		It("Should parse an enum that narrows another enum", func() {
			schema := MustSucceed(parser.Parse(`
				DataType enum of telem.DataType {
					int16
					float32 { @doc value "is a 32-bit float." }
				}
			`))
			enumDef := schema.Definition(0).EnumDef()
			Expect(enumDef.IDENT(1).GetText()).To(Equal("of"))
			Expect(enumDef.TypeRef().GetText()).To(Equal("telem.DataType"))
			values := enumDef.EnumBody().AllEnumValue()
			Expect(values).To(HaveLen(2))
			Expect(values[0].EQUALS()).To(BeNil())
			domains := values[1].EnumValueBody().AllDomain()
			Expect(domains).To(HaveLen(1))
			Expect(domains[0].IDENT().GetText()).To(Equal("doc"))
		})

		It("Should parse an enum that extends other enums", func() {
			MustSucceed(parser.Parse(`
				AxisKey enum extends XAxisKey, YAxisKey {}
			`))
		})
	})

	Describe("Limits", func() {
		arrays := func(depth int) string {
			return "Rows const Row = " +
				strings.Repeat("[", depth) + strings.Repeat("]", depth)
		}
		maps := func(depth int) string {
			return "Rows " +
				strings.Repeat("map<string, ", depth) + "x" + strings.Repeat(">", depth)
		}
		structs := func(depth int) string {
			return "Rows const Row = [" + strings.Repeat("{a = ", depth-1) + "1" +
				strings.Repeat("}", depth-1) + "]"
		}

		DescribeTable("Should parse 100 open brackets and refuse 101", func(
			nested func(depth int) string,
		) {
			MustSucceed(parser.Parse(nested(100)))
			Expect(parser.Parse(nested(101))).Error().To(MatchError(
				ContainSubstring("nesting is deeper than the limit of 100"),
			))
		},
			Entry("arrays", arrays),
			Entry("maps", maps),
			Entry("structs", structs),
		)

		It("Should refuse brackets that never close at the first one too deep", func() {
			_, diags := parser.Parse("\n" + strings.Repeat("{", 1<<16))
			Expect(*diags).To(HaveExactElements(HaveField("Range", protocol.Range{
				Start: protocol.Position{Line: 1, Character: 100},
				End:   protocol.Position{Line: 1, Character: 101},
			})))
		})

		DescribeTable("Should refuse a deep nest with stray closers", func(
			unit string,
		) {
			source := "Rows const Row = " + strings.Repeat(unit, 1_000)
			Expect(parser.Parse(source)).Error().To(MatchError(
				ContainSubstring("nesting is deeper than the limit of 100"),
			))
		},
			Entry("an array and an angle bracket", "[>"),
			Entry("an array and a brace", "[}"),
			Entry("a struct and a bracket", "{a = ]"),
		)

		It("Should stop when error recovery nests maps that closed", func() {
			Expect(parser.Parse("Rows " + strings.Repeat("map<>", 1_000))).Error().
				To(MatchError(
					ContainSubstring("nesting is deeper than the limit of 100"),
				))
		})

		It("Should not count brackets that closed", func() {
			MustSucceed(parser.Parse(strings.Repeat("A struct {}\n", 200)))
		})

		It("Should parse source of 1 MiB and refuse one byte more", func() {
			MustSucceed(parser.Parse(strings.Repeat(" ", 1<<20)))
			Expect(parser.Parse(strings.Repeat(" ", 1<<20+1))).Error().
				To(MatchError(ContainSubstring("more than the limit of 1048576")))
		})
	})
})
