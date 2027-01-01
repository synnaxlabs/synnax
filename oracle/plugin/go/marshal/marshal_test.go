// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package marshal_test

import (
	"go/ast"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"strings"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/oracle/plugin/go/marshal"
	"github.com/synnaxlabs/oracle/resolution"
	. "github.com/synnaxlabs/oracle/testutil"
	"github.com/synnaxlabs/x/encoding/orc"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/testutil"
)

func TestGoMarshal(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Plugin Go Marshal Suite", SuiteConfig())
}

// unversionedOptions disables the versions/vN requirement for specs that exercise codec
// mechanics on ad-hoc unversioned schemas.
func unversionedOptions() marshal.Options {
	opts := marshal.DefaultOptions()
	opts.RequireVersioned = false
	return opts
}

// typeCheck type-checks the generated codec together with the declarations it attaches
// methods to.
func typeCheck(generated, declarations string) error {
	GinkgoHelper()
	fset := token.NewFileSet()
	gen := MustSucceed(parser.ParseFile(fset, "codec.gen.go", generated, 0))
	decl := MustSucceed(parser.ParseFile(fset, "types.gen.go", declarations, 0))
	cfg := types.Config{Importer: importer.ForCompiler(fset, "source", nil)}
	_, err := cfg.Check("test", fset, []*ast.File{gen, decl}, nil)
	return err
}

var _ = Describe("Go Marshal Plugin", func() {
	var (
		loader        *MockFileLoader
		marshalPlugin *marshal.Plugin
	)

	BeforeEach(func() {
		loader = NewMockFileLoader()
		marshalPlugin = marshal.New(unversionedOptions())
	})

	Describe("Generate", func() {
		Context("simple struct with string and int fields", func() {
			It("Should generate EncodeOrc/DecodeOrc methods", func() {
				source := `
					@go output "core/pkg/test"
					@go marshal
					@pb

					Test struct {
						name string
						age int32
					}
				`
				resp := MustGenerate(source, "test", loader, marshalPlugin)
				ExpectContent(resp, "codec.gen.go").
					ToContain(
						"package test",
						"w.String(t.Name)",
						"w.Int32(int32(t.Age))",
						"func (t Test) EncodeOrc(w *orc.Writer",
						"func (t *Test) DecodeOrc(r *orc.Reader",
					)
			})
		})

		Context("explicit tagging", func() {
			It("Should reject a field referencing an untagged struct", func() {
				source := `
					@go output "core/pkg/test"
					@pb

					Inner struct {
						value int32
					}

					Outer struct {
						inner Inner

						@go marshal
					}
				`
				req := MustGenerateRequest(source, "test", loader)
				Expect(marshalPlugin.Generate(req)).Error().To(MatchError(
					ContainSubstring("references Inner, which has no @go marshal"),
				))
			})

			It("Should reject an untagged struct reached through an array", func() {
				source := `
					@go output "core/pkg/test"
					@pb

					Item struct {
						value int32
					}

					List struct {
						items Item[]

						@go marshal
					}
				`
				req := MustGenerateRequest(source, "test", loader)
				Expect(marshalPlugin.Generate(req)).Error().To(MatchError(
					ContainSubstring("references Item, which has no @go marshal"),
				))
			})

			It("Should accept a referenced type tagged @go marshal hand", func() {
				source := `
					@go output "core/pkg/test"
					@pb

					Inner struct {
						value int32

						@go marshal hand
					}

					Outer struct {
						inner Inner

						@go marshal
					}
				`
				resp := MustGenerate(source, "test", loader, marshalPlugin)
				ExpectContent(resp, "codec.gen.go").
					ToContain("func (o Outer) EncodeOrc").
					ToContain("o.Inner.EncodeOrc(w)").
					ToNotContain("func (i Inner) EncodeOrc")
			})

			It("Should not walk the type arguments of a generic reference", func() {
				source := `
					@go output "core/pkg/test"
					@pb

					Details struct {
						reason string
					}

					Wrapper struct<D> {
						details D

						@go marshal
					}

					Holder struct {
						wrapped Wrapper<Details>

						@go marshal
					}
				`
				resp := MustGenerate(source, "test", loader, marshalPlugin)
				ExpectContent(resp, "codec.gen.go").
					ToContain("func (h Holder) EncodeOrc")
			})

			It("Should generate a codec for a tagged union", func() {
				source := `
					@go output "core/pkg/test"
					@pb

					Circle struct {
						radius float64

						@go marshal
					}

					Shape union on variant {
						circle Circle

						@go marshal
					}
				`
				resp := MustGenerate(source, "test", loader, marshalPlugin)
				ExpectContent(resp, "codec.gen.go").
					ToContain("func (s Shape) EncodeOrc")
			})

			It("Should reject a union whose base does not resolve", func() {
				source := `
					@go output "core/pkg/test"
					@pb

					Circle struct {
						radius float64

						@go marshal
					}

					Shape union on variant {
						circle Circle

						@go marshal
					}
				`
				req := MustGenerateRequest(source, "test", loader)
				table := req.Resolutions
				for i, t := range table.Types {
					form, ok := t.Form.(resolution.UnionForm)
					if !ok {
						continue
					}
					form.Extends = []resolution.TypeRef{{Name: "test.Missing"}}
					table.Types[i].Form = form
				}
				Expect(marshalPlugin.Generate(req)).Error().To(MatchError(
					ContainSubstring("union Shape: unresolved base test.Missing"),
				))
			})

			It("Should reject a union variant referencing an untagged struct", func() {
				source := `
					@go output "core/pkg/test"
					@pb

					Circle struct {
						radius float64
					}

					Shape union on variant {
						circle Circle

						@go marshal
					}
				`
				req := MustGenerateRequest(source, "test", loader)
				Expect(marshalPlugin.Generate(req)).Error().To(MatchError(
					ContainSubstring("references Circle, which has no @go marshal"),
				))
			})
		})

		Context("nested struct (same package delegation)", func() {
			It("Should delegate to nested struct EncodeOrc/DecodeOrc methods", func() {
				source := `
					@go output "core/pkg/test"
					@go marshal
					@pb

					Inner struct {
						type string
						key string

						@go hand
					}

					Outer struct {
						from Inner
						name string
					}
				`
				resp := MustGenerate(source, "test", loader, marshalPlugin)
				ExpectContent(resp, "codec.gen.go").
					ToContain(
						"o.From.EncodeOrc(w)",
						"o.From.DecodeOrc(r)",
						"o.Name",
					)
			})
		})

		Context("optional field", func() {
			It("Should drop unknown values of an enum list on decode", func() {
				source := `
					@go output "core/pkg/test"

					Tag enum {
						a = "a"

						@unknown drop
					}

					Test struct {
						tags Tag[]

						@go marshal
					}
				`
				resp := MustGenerate(source, "test", loader, marshalPlugin)
				ExpectContent(resp, "codec.gen.go").ToContain(
					"w.String(string(t.Tags[i]))",
					"t.Tags = slices.DeleteFunc(t.Tags, func(v Tag) bool { return !v.IsValid() })",
				)
			})

			It("Should generate presence flag for pointer-based optional", func() {
				source := `
					@go output "core/pkg/test"
					@go marshal
					@pb

					Test struct {
						name string
						description string?
					}
				`
				resp := MustGenerate(source, "test", loader, marshalPlugin)
				ExpectContent(resp, "codec.gen.go").
					ToContain("if t.Description != nil {")
			})

			It("Should decode optional string into a non-shadowing temp var", func() {
				source := `
					@go output "core/pkg/test"
					@go marshal
					@pb

					Test struct {
						name        string
						description string?
					}
				`
				resp := MustGenerate(source, "test", loader, marshalPlugin)
				content := ExpectContent(resp, "codec.gen.go")
				content.ToContain("var hv string")
				content.ToContain("t.Description = &hv")
			})

			It(
				"Should compile a optional string-based enum without shadowing the outer pointer target",
				func() {
					// Regression: the decode template for a string-based enum
					// emitted "{ v, err := r.String(); v = TickType(v) }" which
					// shadows the outer "var v TickType" declared by the hard-
					// optional wrapper, breaks compilation, and leaves the outer v
					// at its zero value. The fix renames the wrapper's outer var so
					// the inner short-declaration cannot collide.
					source := `
					@go output "core/pkg/test"
					@go marshal
					@pb

					TickType enum {
						linear = "linear"
						time   = "time"
					}

					Axis struct {
						label string
						type  TickType?
					}
				`
					resp := MustGenerate(source, "test", loader, marshalPlugin)
					content := ExpectContent(resp, "codec.gen.go")
					content.ToContain("var hv TickType")
					content.ToContain("hv = TickType(rawV)")
					content.ToContain("a.Type = &hv")
					content.ToNotContain("var v TickType")
				},
			)

			It(
				"Should compile a optional integer-based enum without shadowing the outer pointer target",
				func() {
					// Same regression class as the string case but exercising the
					// integer leaf decoder, which uses the same shared inner var
					// name and would have collided the same way under a hard-
					// optional wrapper.
					source := `
					@go output "core/pkg/test"
					@go marshal
					@pb

					Level enum {
						low    = 0
						medium = 1
						high   = 2
					}

					Item struct {
						name  string
						level Level?
					}
				`
					resp := MustGenerate(source, "test", loader, marshalPlugin)
					content := ExpectContent(resp, "codec.gen.go")
					content.ToContain("var hv Level")
					content.ToContain("iv.Level = &hv")
					content.ToContain("hv = Level(rawV)")
					content.ToNotContain("var v Level")
				},
			)
		})

		Context("generic type argument used only in a json_only field", func() {
			It("Should not generate a codec for the argument type", func() {
				source := `
					@go output "core/pkg/test"
					@pb

					Details struct {
						count int32
					}

					Wrapper struct<D?> {
						name string
						details D {
							@go marshal json_only
						}

						@go marshal
					}

					Holder struct {
						wrapped Wrapper<Details>

						@go marshal
					}
				`
				resp := MustGenerate(source, "test", loader, marshalPlugin)
				ExpectContent(resp, "codec.gen.go").
					ToContain("Holder) EncodeOrc", "Wrapper[").
					ToNotContain("Details) EncodeOrc", "Details) DecodeOrc")
			})
		})

		Context("struct type referenced only by an omitted field", func() {
			It("Should not generate a codec for the omitted field's type", func() {
				source := `
					@go output "core/pkg/test"
					@pb

					Payload struct {
						data string
					}

					Record struct {
						name string
						payload Payload? {
							@go marshal omit
						}

						@go marshal
					}
				`
				resp := MustGenerate(source, "test", loader, marshalPlugin)
				ExpectContent(resp, "codec.gen.go").
					ToContain("Record) EncodeOrc").
					ToNotContain("Payload) EncodeOrc", "Payload) DecodeOrc")
			})
		})

		Context("generic struct with nil type arg via alias", func() {
			It(
				"Should skip nil-typed fields and resolve defaulted type params",
				func() {
					source := `
					@go output "core/pkg/test"
					@go marshal
					@pb

					Variant enum {
						info    = "info"
						warning = "warning"
						error   = "error"
					}

					Status struct<Details?, V extends Variant = Variant> {
						key     string
						variant V
						details Details?
					}

					MyStatus = Status<nil>

					Test struct {
						name   string
						status MyStatus?
					}
				`
					resp := MustGenerate(source, "test", loader, marshalPlugin)
					ExpectContent(resp, "codec.gen.go").
						ToContain("func (t Test) EncodeOrc(w *orc.Writer")
				},
			)
		})

		Context(
			"defaulted type param should encode as concrete type, not JSON fallback",
			func() {
				It(
					"Should encode a defaulted enum type param as a string, not via JSON marshal",
					func() {
						source := `
					@go output "core/pkg/test"
					@go marshal
					@pb

					Variant enum {
						info    = "info"
						warning = "warning"
						error   = "error"
					}

					Status struct<Details?, V extends Variant = Variant> {
						key     string
						variant V
						details Details?
					}
				`
						resp := MustGenerate(source, "test", loader, marshalPlugin)
						content := ExpectContent(resp, "codec.gen.go")
						content.ToContain(
							"w.String(string(s.Variant))",
						)
						content.ToNotContain(
							"json.Marshal(s.Variant)",
						)
					},
				)
			},
		)

		Context("extending enum as a struct field", func() {
			It(
				"Should encode/decode an extending enum field as a plain string enum",
				func() {
					source := `
					@go output "core/pkg/test"
					@go marshal
					@pb

					XAxisKey enum {
						x1 = "x1"
						x2 = "x2"
					}

					YAxisKey enum {
						y1 = "y1"
						y2 = "y2"
					}

					AxisKey enum extends XAxisKey, YAxisKey {}

					Plot struct {
						axis_key AxisKey
					}
				`
					resp := MustGenerate(source, "test", loader, marshalPlugin)
					content := ExpectContent(resp, "codec.gen.go")
					content.ToContain("w.String(string(p.AxisKey))")
					content.ToContain("p.AxisKey = AxisKey(rawV)")
				},
			)
		})

		Context("non-optional array alias field", func() {
			It("Should handle a type alias that wraps an array", func() {
				source := `
					@go output "core/pkg/test"
					@go marshal
					@pb

					Node struct {
						key  string
						type string

						@go hand
					}

					Nodes = Node[]

					Graph struct {
						nodes Nodes
					}
				`
				resp := MustGenerate(source, "test", loader, marshalPlugin)
				ExpectContent(resp, "codec.gen.go").
					ToContain("func (g Graph) EncodeOrc(w *orc.Writer")
			})
		})

		Context("nested array alias (alias to alias of array)", func() {
			It("Should handle Strata = Stratum[] where Stratum = string[]", func() {
				source := `
					@go output "core/pkg/test"
					@go marshal
					@pb

					Stratum = string[]

					Strata = Stratum[]

					Test struct {
						name   string
						strata Strata?
					}
				`
				resp := MustGenerate(source, "test", loader, marshalPlugin)
				ExpectContent(resp, "codec.gen.go").
					ToContain("func (t Test) EncodeOrc(w *orc.Writer")
			})
		})

		Context("array of a distinct array type", func() {
			It("Should allocate and build slices of the distinct type", func() {
				source := `
					@go output "core/pkg/test"
					@go marshal
					@pb

					Stratum string[]

					Test struct {
						strata Stratum[]
					}
				`
				resp := MustGenerate(source, "test", loader, marshalPlugin)
				ExpectContent(resp, "codec.gen.go").
					ToContain("t.Strata = make([]Stratum, n)")
				ExpectContent(resp, "codec_gen_test.go").
					ToContain(`Strata: []test.Stratum{[]string{"test_1"}}`)
			})
		})

		Context("generic struct with concrete type arg via alias", func() {
			It("Should inline the concrete type arg struct fields", func() {
				source := `
					@go output "core/pkg/test"
					@go marshal
					@pb

					Wrapper struct<T?> {
						key   string
						value T?
					}

					Details struct {
						reason string

						@go hand
					}

					MyWrapper = Wrapper<Details>

					Test struct {
						name    string
						wrapper MyWrapper?
					}
				`
				resp := MustGenerate(source, "test", loader, marshalPlugin)
				ExpectContent(resp, "codec.gen.go").
					ToContain("func (t Test) EncodeOrc(w *orc.Writer")
			})
		})

		Context("generic struct instances", func() {
			It(
				"Should instantiate a generic struct in each container",
				func() {
					source := `
					@go output "core/pkg/test"
					@go marshal

					Valve struct {
						open bool
					}

					Box struct<T> {
						item T
					}

					Panel struct {
						boxes  Box<Valve>[]
						byName map<string, Box<Valve>>
						spare  Box<Valve>?
						deep   Box<Box<Valve>>
					}
				`
					resp := MustGenerate(source, "test", loader, marshalPlugin)
					ExpectContent(resp, "codec.gen.go").ToContain(
						"p.Boxes = make([]Box[Valve], n)",
						"p.ByName = make(map[string]Box[Valve], n)",
						"var val Box[Valve]",
						"var hv Box[Valve]",
					)
					ExpectContent(resp, "codec_gen_test.go").ToContain(
						"Boxes: []test.Box[test.Valve]{test.Box[test.Valve]{",
						"Spare: new(test.Box[test.Valve]{",
						"Deep: test.Box[test.Box[test.Valve]]{",
					)
				},
			)
		})

		Context("generic struct with an omitted optional type arg", func() {
			It(
				"Should instantiate the omitted type arg as struct{}",
				func() {
					source := `
					@go output "core/pkg/test"
					@go marshal

					Bin struct<T?> {
						item T?
					}

					Panel struct {
						bare Bin
						none Bin<nil>
					}
				`
					resp := MustGenerate(source, "test", loader, marshalPlugin)
					ExpectContent(resp, "codec.gen.go").ToContain(
						"if err := p.Bare.EncodeOrc(w); err != nil { return err }",
						"if err := p.None.EncodeOrc(w); err != nil { return err }",
					)
					ExpectContent(resp, "codec_gen_test.go").ToContain(
						"Bare: test.Bin[struct{}]{}",
						"None: test.Bin[struct{}]{}",
					)
				},
			)
		})

		Context("array field nil preservation", func() {
			It("Should generate a presence bit before the array length", func() {
				source := `
					@go output "core/pkg/test"
					@go marshal
					@pb

					Test struct {
						name  string
						items string[]
					}
				`
				resp := MustGenerate(source, "test", loader, marshalPlugin)
				ExpectContent(resp, "codec.gen.go").
					ToContain(
						"w.Bool(t.Items != nil)",
						"if t.Items != nil {",
						"present, err := r.Bool()",
						"if present {",
					)
			})
		})

		Context("fixed-size array fields", func() {
			const source = `
				@go output "core/pkg/test"
				@go marshal

				Quad = float64[4]

				Test struct {
					quad  float64[4]
					names string[2]?
					quads Quad[]
				}
			`

			It("Should generate a codec that compiles", func() {
				resp := MustGenerate(source, "test", loader, marshalPlugin)
				Expect(typeCheck(
					MustContentOf(resp, "codec.gen.go"),
					`package test

type Quad = [4]float64

type Test struct {
	Quad  [4]float64
	Names *[2]string
	Quads []Quad
}
`,
				)).To(Succeed())
			})

			It("Should write no length or presence bit for a fixed-size array", func() {
				resp := MustGenerate(source, "test", loader, marshalPlugin)
				ExpectContent(resp, "codec.gen.go").
					ToContain("for i := range t.Quad {").
					ToNotContain("len(t.Quad)", "t.Quad != nil")
			})

			It("Should build fixed-size array test values", func() {
				resp := MustGenerate(source, "test", loader, marshalPlugin)
				ExpectContent(resp, "codec_gen_test.go").
					ToContain("Quad: [4]float64{", "new([2]string{").
					ToNotContain("Quad: []float64", "[]string")
			})
		})

		Context("fixed-size array of unions", func() {
			It("Should give every element of a test value a variant", func() {
				resp := MustGenerate(`
					@go output "core/pkg/test"
					@go marshal

					Circle struct { r float64 }

					Shape union on type {
						circle Circle
					}

					Test struct {
						pair Shape[2]
					}
				`, "test", loader, marshalPlugin)
				content := MustContentOf(resp, "codec_gen_test.go")
				Expect(content).ToNot(ContainSubstring("[2]test.Shape{}"))
				Expect(content).To(MatchRegexp(
					`Pair: \[2\]test\.Shape\{test\.Shape\{Variant: [^\n]*\}, ` +
						`test\.Shape\{Variant: `,
				))
			})

			It(
				"Should write out a fixed-size array of structs that hold a union",
				func() {
					resp := MustGenerate(`
					@go output "core/pkg/test"
					@go marshal

					Circle struct { r float64 }

					Shape union on type {
						circle Circle
					}

					Holder struct { s Shape }

					Test struct {
						holders Holder[2]
					}
				`, "test", loader, marshalPlugin)
					content := MustContentOf(resp, "codec_gen_test.go")
					Expect(content).ToNot(ContainSubstring("[2]test.Holder{}"))
					Expect(content).To(MatchRegexp(
						`Holders: \[2\]test\.Holder\{\s*test\.Holder\{\s*S: [^\n]*` +
							`(\n\s*\},)?\s*test\.Holder\{\s*S: `,
					))
				},
			)

			It(
				"Should write out a fixed-size array of generic structs of a union",
				func() {
					resp := MustGenerate(`
					@go output "core/pkg/test"
					@go marshal

					Circle struct { r float64 }

					Shape union on type {
						circle Circle
					}

					Box struct<T> { value T }

					Test struct {
						boxes Box<Shape>[2]
					}
				`, "test", loader, marshalPlugin)
					content := MustContentOf(resp, "codec_gen_test.go")
					Expect(content).ToNot(ContainSubstring("[2]test.Box[test.Shape]{}"))
					Expect(content).To(MatchRegexp(
						`Boxes: \[2\]test\.Box\[test\.Shape\]\{\s*` +
							`test\.Box\[test\.Shape\]\{\s*Value: [^\n]*` +
							`(\n\s*\},)?\s*test\.Box\[test\.Shape\]\{\s*Value: `,
					))
				},
			)

			It(
				"Should write out an array of structs that hold an array of unions",
				func() {
					resp := MustGenerate(`
					@go output "core/pkg/test"
					@go marshal

					Circle struct { r float64 }

					Shape union on type {
						circle Circle
					}

					Holder struct { pair Shape[2] }

					Test struct {
						holders Holder[2]
					}
				`, "test", loader, marshalPlugin)
					content := MustContentOf(resp, "codec_gen_test.go")
					Expect(content).ToNot(ContainSubstring("[2]test.Holder{}"))
					Expect(content).To(MatchRegexp(
						`Holders: \[2\]test\.Holder\{\s*` +
							`test\.Holder\{\s*Pair: \[2\]test\.Shape\{[^\n]*\},\s*(\},\s*)?` +
							`test\.Holder\{\s*Pair: \[2\]test\.Shape\{`,
					))
				},
			)

			DescribeTable(
				"Should keep one element of a fixed-size array whose zero value encodes",
				func(item string) {
					resp := MustGenerate(`
						@go output "core/pkg/test"
						@go marshal

						Circle struct { r float64 }

						Shape union on type {
							circle Circle
						}

						Box struct<T?> { value T }

						`+item+`

						Test struct {
							items Item[2]
						}
					`, "test", loader, marshalPlugin)
					content := MustContentOf(resp, "codec_gen_test.go")
					Expect(content).To(ContainSubstring("Items: [2]test.Item{}"))
					Expect(content).To(MatchRegexp(
						`Items: \[2\]test\.Item\{\s*test\.Item\{`,
					))
					Expect(content).ToNot(MatchRegexp(`\},\s*test\.Item\{`))
				},
				Entry("an optional union", "Item struct { s Shape? }"),
				Entry("an empty array of unions", "Item struct { none Shape[0] }"),
				Entry("a struct twice", "Item struct { a Circle b Circle }"),
				Entry("an omitted type argument", "Item struct { a int32 b Box }"),
			)

			It("Should keep one element of a fixed-size array of numbers", func() {
				resp := MustGenerate(`
					@go output "core/pkg/test"
					@go marshal

					Test struct {
						big float64[64]
					}
				`, "test", loader, marshalPlugin)
				content := MustContentOf(resp, "codec_gen_test.go")
				Expect(content).To(MatchRegexp(`Big: \[64\]float64\{[^,}]+\}`))
				Expect(content).To(ContainSubstring("Big: [64]float64{}"))
			})
		})

		Context("test values cut at the nesting limit", func() {
			const source = `
				@go output "core/pkg/test"
				@go marshal

				Circle struct { r float64 }

				Shape union on type {
					circle Circle
				}

				Node struct {
					s        Shape
					next     Node?
					children Node[]
					byName   map<string, Node>
				}

				A struct { b B }
				B struct { c C }
				C struct { d D }
				D struct { s Shape }

				Test struct {
					n Node
					a A
				}
			`

			It("Should hold no element that repeats a type holding a union", func() {
				resp := MustGenerate(source, "test", loader, marshalPlugin)
				content := MustContentOf(resp, "codec_gen_test.go")
				Expect(content).ToNot(MatchRegexp(`[^\]]test\.Node\{\}`))
				Expect(content).To(ContainSubstring("Children: []test.Node{}"))
				Expect(content).To(ContainSubstring("map[string]test.Node{}"))
			})

			It(
				"Should leave out an optional value that repeats a union holder below it",
				func() {
					resp := MustGenerate(`
						@go output "core/pkg/test"
						@go marshal

						Circle struct { r float64 }

						Shape union on type {
							circle Circle
						}

						Node struct {
							s    Shape
							wrap Wrap?
						}

						Wrap struct { node Node }

						Test struct { n Node }
					`, "test", loader, marshalPlugin)
					content := MustContentOf(resp, "codec_gen_test.go")
					Expect(content).ToNot(MatchRegexp(`[^\]]test\.Node\{\}`))
				},
			)

			It(
				"Should cut a recursive union to a variant whose payload encodes",
				func() {
					resp := MustGenerate(`
					@go output "core/pkg/test"
					@go marshal

					Expr union on type {
						add {
							l Expr
							r Expr
						}
						lit { v float64 }
					}

					Test struct { e Expr }
				`, "test", loader, marshalPlugin)
					content := MustContentOf(resp, "codec_gen_test.go")
					Expect(content).ToNot(ContainSubstring("Variant: test.AddExpr{}"))
					Expect(content).To(ContainSubstring("Variant: test.LitExpr{}"))
				},
			)

			It(
				"Should populate a deep union whose every variant holds a union",
				func() {
					resp := MustGenerate(`
					@go output "core/pkg/test"
					@go marshal

					Solid struct { c float64 }

					Fill union on type {
						solid Solid
					}

					Circle struct { fill Fill }

					Shape union on type {
						circle Circle
					}

					A struct { b B }
					B struct { c C }
					C struct { d D }
					D struct { s Shape }

					Test struct { a A }
				`, "test", loader, marshalPlugin)
					content := MustContentOf(resp, "codec_gen_test.go")
					Expect(
						content,
					).ToNot(ContainSubstring("Variant: test.CircleShape{}"))
					Expect(content).ToNot(ContainSubstring("test.Circle{}"))
					Expect(content).To(
						MatchRegexp(`Fill: test\.Fill\{Variant: test\.SolidFill\{`),
					)
				},
			)

			It(
				"Should build a variant that cuts no union holder when a struct recurses through a union",
				func() {
					resp := MustGenerate(`
					@go output "core/pkg/test"
					@go marshal

					Circle struct { r float64 }

					Shape union on type {
						circle Circle
					}

					Leaf struct { v float64 }

					Child union on type {
						node { n Node }
						leaf Leaf
					}

					Node struct {
						s        Shape
						children Child[]
						opt      Child?
					}

					Test struct { n Node }
				`, "test", loader, marshalPlugin)
					content := MustContentOf(resp, "codec_gen_test.go")
					Expect(content).ToNot(MatchRegexp(`[^\]]test\.Node\{\}`))
					Expect(content).To(ContainSubstring("test.LeafChild{"))
				},
			)

			It(
				"Should build a variant that does not repeat a union with no encoding cut",
				func() {
					resp := MustGenerate(`
					@go output "core/pkg/test"
					@go marshal

					Circle struct { r float64 }

					Shape union on type {
						circle Circle
					}

					Expr union on type {
						add {
							l Expr
							r Expr
						}
						lit { s Shape }
					}

					Test struct { e Expr }
				`, "test", loader, marshalPlugin)
					content := MustContentOf(resp, "codec_gen_test.go")
					Expect(content).ToNot(ContainSubstring("test.AddExpr{}"))
					Expect(content).To(ContainSubstring("test.LitExpr{"))
				},
			)

			It("Should give a deep struct that holds a union a variant", func() {
				resp := MustGenerate(source, "test", loader, marshalPlugin)
				content := MustContentOf(resp, "codec_gen_test.go")
				Expect(content).ToNot(ContainSubstring("test.D{}"))
				Expect(content).To(MatchRegexp(`test\.D\{S: test\.Shape\{Variant: `))
			})
		})

		Context("uint12 and uint20 fields", func() {
			const source = `
				@go output "core/pkg/test"
				@go marshal

				Test struct {
					small  uint12
					large  uint20?
					smalls uint12[]
				}
			`

			It("Should generate a codec that compiles", func() {
				resp := MustGenerate(source, "test", loader, marshalPlugin)
				Expect(typeCheck(
					MustContentOf(resp, "codec.gen.go"),
					`package test

import "github.com/synnaxlabs/x/types"

type Test struct {
	Small  types.Uint12
	Large  *types.Uint20
	Smalls []types.Uint12
}
`,
				)).To(Succeed())
			})

			It("Should build test values of the declared types", func() {
				resp := MustGenerate(source, "test", loader, marshalPlugin)
				ExpectContent(resp, "codec_gen_test.go").
					ToContain("new(types.Uint20(", "[]types.Uint12{").
					ToNotContain("uint32(", "[]uint16")
			})
		})

		Context("zero-size array fields", func() {
			It("Should build only empty test values for a zero-size array", func() {
				resp := MustGenerate(`
					@go output "core/pkg/test"
					@go marshal

					Test struct {
						none float64[0]
					}
				`, "test", loader, marshalPlugin)
				content := MustContentOf(resp, "codec_gen_test.go")
				Expect(content).To(ContainSubstring("None: [0]float64{}"))
				Expect(content).NotTo(MatchRegexp(`\[0\]float64\{[^}]`))
			})
		})

		Context("nested optional fields", func() {
			It(
				"Should generate a codec that compiles for an optional inside an optional",
				func() {
					source := `
					@go output "core/pkg/test"
					@go marshal

					Inner struct<T = int32> {
						val T
						opt int32?
					}

					Outer struct {
						inner Inner?
					}
				`
					resp := MustGenerate(source, "test", loader, marshalPlugin)
					Expect(typeCheck(
						MustContentOf(resp, "codec.gen.go"),
						`package test

type Inner struct {
	Val int32
	Opt *int32
}

type Outer struct {
	Inner *Inner
}
`,
					)).To(Succeed())
				},
			)
		})

		Context("lists and maps of a defaulted type param", func() {
			It("Should generate a codec that compiles", func() {
				resp := MustGenerate(`
					@go output "core/pkg/test"
					@go marshal

					Span struct<T extends numeric = int64> {
						start  T
						marks  T[]
						byName map<string, T>
						pair   T[2]?
					}
				`, "test", loader, marshalPlugin)
				Expect(typeCheck(
					MustContentOf(resp, "codec.gen.go"),
					`package test

type Span struct {
	Start  int64
	Marks  []int64
	ByName map[string]int64
	Pair   *[2]int64
}
`,
				)).To(Succeed())
			})

			It("Should encode the default beside a param with no default", func() {
				resp := MustGenerate(`
					@go output "core/pkg/test"
					@go marshal

					Span struct<T?, N extends numeric = int64> {
						value  T?
						marks  N[]
						byName map<string, N>
						pair   N[2]
					}
				`, "test", loader, marshalPlugin)
				codec := MustContentOf(resp, "codec.gen.go")
				Expect(typeCheck(codec, `package test

type Span[T any] struct {
	Value  *T
	Marks  []int64
	ByName map[string]int64
	Pair   [2]int64
}
`)).To(Succeed())
				Expect(codec).To(ContainSubstring("w.Int64(int64(s.Marks[i]))"))
				Expect(codec).To(ContainSubstring("w.Int64(int64(val))"))
				Expect(codec).To(ContainSubstring("w.Int64(int64(s.Pair[i]))"))
				// Only the value of T goes as JSON.
				Expect(codec).To(ContainSubstring("json.Marshal(s.Value)"))
				Expect(codec).ToNot(MatchRegexp(`json\.Marshal\((val|s\.[MP])`))
				Expect(codec).ToNot(ContainSubstring("orc.SelfEncoder"))
			})
		})

		Context("map field nil preservation", func() {
			It("Should generate a codec that compiles for a map of maps", func() {
				source := `
					@go output "core/pkg/test"
					@go marshal
					@pb

					Test struct {
						nested map<string, map<string, int32>>
					}
				`
				resp := MustGenerate(source, "test", loader, marshalPlugin)
				Expect(typeCheck(
					MustContentOf(resp, "codec.gen.go"),
					`package test

type Test struct {
	Nested map[string]map[string]int32
}
`,
				)).To(Succeed())
			})

			It(
				"Should dispatch union map values through the wrapper codec",
				func() {
					source := `
					@go output "core/pkg/test"
					@go marshal
					@pb

					TankConfig struct { width float64 }

					ElementConfig union on variant {
						tank TankConfig
					}

					Test struct {
						configs map<string, ElementConfig>
					}
				`
					resp := MustGenerate(source, "test", loader, marshalPlugin)
					ExpectContent(resp, "codec.gen.go").
						ToContain(
							"if err := val.EncodeOrc(w); err != nil { return err }",
							"if err = val.DecodeOrc(r); err != nil { return err }",
						).
						ToNotContain("json.Marshal(val)")
				},
			)

			It("Should generate a presence bit before the map length", func() {
				source := `
					@go output "core/pkg/test"
					@go marshal
					@pb

					Test struct {
						name   string
						labels map<string, string>
					}
				`
				resp := MustGenerate(source, "test", loader, marshalPlugin)
				ExpectContent(resp, "codec.gen.go").
					ToContain(
						"w.Bool(t.Labels != nil)",
						"if t.Labels != nil {",
						"present, err := r.Bool()",
						"if present {",
					)
			})
		})

		Context("bytes field nil preservation", func() {
			It("Should generate a presence bit before the byte slice length", func() {
				source := `
					@go output "core/pkg/test"
					@go marshal
					@pb

					Test struct {
						name string
						data bytes
					}
				`
				resp := MustGenerate(source, "test", loader, marshalPlugin)
				ExpectContent(resp, "codec.gen.go").
					ToContain(
						"w.Bool(t.Data != nil)",
						"if t.Data != nil {",
						"present, err := r.Bool()",
						"if present {",
					)
			})
		})

		Context("marshal omit on a field", func() {
			It("Should exclude the field from encoding and decoding", func() {
				source := `
					@go output "core/pkg/test"
					@go marshal
					@pb

					Test struct {
						name string
						data record? {
							@go marshal omit
						}
					}
				`
				resp := MustGenerate(source, "test", loader, marshalPlugin)
				content := ExpectContent(resp, "codec.gen.go")
				content.ToContain("t.Name")
				content.ToNotContain("Data")
			})
		})

		Context("array of a type param", func() {
			It("Should encode each element through the type param codec", func() {
				source := `
				@go output "core/pkg/test"
				@go marshal

				Set struct<T> {
					in T[]?
				}
			`
				resp := MustGenerate(source, "test", loader, marshalPlugin)
				ExpectContent(resp, "codec.gen.go").ToContain(
					"s.In = make([]T, n)",
					"if m, ok := any(s.In[j]).(orc.SelfEncoder); ok {",
					"if m, ok := any(&s.In[j]).(orc.SelfDecoder); ok {",
				)
			})
		})

		Context("optional type param field", func() {
			It("Should encode and decode the pointer as JSON", func() {
				resp := MustGenerate(`
					@go output "core/pkg/test"
					@go marshal

					Set struct<T> {
						eq T?
						one T
					}
				`, "test", loader, marshalPlugin)
				ExpectContent(resp, "codec.gen.go").
					ToContain(
						"json.Marshal(s.Eq)",
						"json.Unmarshal(b, &s.Eq)",
						"if m, ok := any(s.One).(orc.SelfEncoder); ok {",
					).
					ToNotContain(
						"any(s.Eq).(orc.SelfEncoder)",
						"any(&s.Eq).(orc.SelfDecoder)",
					)
			})
		})

		Context("map of a type param", func() {
			It("Should generate a codec that compiles", func() {
				resp := MustGenerate(`
					@go output "core/pkg/test"
					@go marshal

					Index struct<K extends comparable, V> {
						byName map<string, V>
						byKey  map<K, string>
					}
				`, "test", loader, marshalPlugin)
				Expect(typeCheck(
					MustContentOf(resp, "codec.gen.go"),
					`package test

type Index[K comparable, V any] struct {
	ByName map[string]V
	ByKey  map[K]string
}
`,
				)).To(Succeed())
			})
		})

		Context("marshal json_only on a type param field", func() {
			It(
				"Should always use JSON encoding without SelfEncoder/SelfDecoder type assertions",
				func() {
					source := `
					@go output "core/pkg/test"
					@go marshal
					@pb

					Status struct<Details?> {
						key     string
						details Details? {
							@go marshal json_only
						}
					}
				`
					resp := MustGenerate(source, "test", loader, marshalPlugin)
					content := ExpectContent(resp, "codec.gen.go")
					content.ToContain(
						"json.Marshal(s.Details)",
						"json.Unmarshal(b, &s.Details)",
					)
					content.ToNotContain(
						"orc.SelfEncoder",
						"orc.SelfDecoder",
					)
				},
			)
		})

		Context("optional array field", func() {
			It(
				"Should generate a single presence bit without a redundant inner nil check",
				func() {
					source := `
					@go output "core/pkg/test"
					@go marshal
					@pb

					Test struct {
						name  string
						items string[]?
					}
				`
					resp := MustGenerate(source, "test", loader, marshalPlugin)
					content := ExpectContent(resp, "codec.gen.go")
					content.ToContain(
						"if t.Items != nil {",
						"w.Bool(true)",
						"w.Uint32(uint32(len(t.Items)))",
					)
					content.ToNotContain(
						"w.Bool(t.Items != nil)",
					)
				},
			)
		})

		Context("optional map field", func() {
			It(
				"Should generate a single presence bit without a redundant inner nil check",
				func() {
					source := `
					@go output "core/pkg/test"
					@go marshal
					@pb

					Test struct {
						name   string
						labels map<string, string>?
					}
				`
					resp := MustGenerate(source, "test", loader, marshalPlugin)
					content := ExpectContent(resp, "codec.gen.go")
					content.ToContain(
						"if t.Labels != nil {",
						"w.Bool(true)",
						"w.Uint32(uint32(len(t.Labels)))",
					)
					content.ToNotContain(
						"w.Bool(t.Labels != nil)",
					)
				},
			)
		})

		Context("distinct bool field", func() {
			It("Should convert the value to and from bool", func() {
				source := `
					@go output "core/pkg/test"
					@go marshal
					@pb

					Flag bool

					Test struct {
						name    string
						enabled Flag
						armed   Flag?
					}
				`
				resp := MustGenerate(source, "test", loader, marshalPlugin)
				ExpectContent(resp, "codec.gen.go").ToContain(
					"w.Bool(bool(t.Enabled))",
					"rawV, err := r.Bool(); if err != nil { return err }; "+
						"t.Enabled = Flag(rawV)",
					"w.Bool(bool(*t.Armed))",
				)
			})
		})

		Context("distinct record field", func() {
			It("Should hold a distinct value in every generated test value",
				func() {
					source := `
					@go output "core/pkg/test"
					@go marshal
					@pb

					Doc record

					Test struct {
						name  string
						doc   Doc
						draft Doc?
					}
				`
					resp := MustGenerate(source, "test", loader, marshalPlugin)
					ExpectContent(resp, "codec_gen_test.go").ToContain(
						"Doc: test.Doc(msgpack.EncodedJSON{}),",
						"Draft: test.Doc(msgpack.EncodedJSON{}),",
					)
				},
			)
		})

		Context("optional bytes field", func() {
			It(
				"Should write a single presence bit without an inner nil check",
				func() {
					source := `
					@go output "core/pkg/test"
					@go marshal
					@pb

					Test struct {
						name string
						data bytes?
					}
				`
					resp := MustGenerate(source, "test", loader, marshalPlugin)
					content := ExpectContent(resp, "codec.gen.go")
					content.ToContain(
						"if t.Data != nil {",
						"w.WriteWithLen(t.Data)",
						"t.Data, err = r.ReadWithLen(); if err != nil { return err }",
					)
					content.ToNotContain("w.Bool(t.Data != nil)", "&hv")
				},
			)

			It("Should keep the presence bit of each element of an optional array",
				func() {
					source := `
					@go output "core/pkg/test"
					@go marshal
					@pb

					Test struct {
						name  string
						blobs bytes[]?
					}
				`
					resp := MustGenerate(source, "test", loader, marshalPlugin)
					content := ExpectContent(resp, "codec.gen.go")
					content.ToContain("w.Bool(t.Blobs[j] != nil)")
				},
			)
		})

		Context("optional struct-array field", func() {
			It("Should encode the slice in place without a pointer deref", func() {
				source := `
					@go output "core/pkg/test"
					@go marshal
					@pb

					Inner struct {
						name string
						@go hand
					}

					Test struct {
						name  string
						items Inner[]?
					}
				`
				resp := MustGenerate(source, "test", loader, marshalPlugin)
				content := ExpectContent(resp, "codec.gen.go")
				content.ToContain(
					"if t.Items != nil {",
					"w.Bool(true)",
					"w.Uint32(uint32(len(t.Items)))",
				)
				content.ToNotContain(
					"(*t.Items)",
				)
			})
		})

		Context("marshal flex on a distinct scalar type", func() {
			It("Should generate DecodeMsgpack and UnmarshalJSONFrom methods", func() {
				source := `
					@go output "core/pkg/test"
					@pb

					Key uint64 {
						@go marshal flex
					}

					Inner struct {
						task Key
						@go marshal
					}
				`
				resp := MustGenerate(source, "test", loader, marshalPlugin)
				content := ExpectContent(resp, "codec.gen.go")
				content.ToContain(
					"func (kv *Key) DecodeMsgpack(dec *msgpack.Decoder) error",
					"xmsgpack.UnmarshalUint64",
					"func (kv *Key) UnmarshalJSONFrom(dec *jsontext.Decoder) error",
					"xjson.UnmarshalStringUint64From",
				)
			})

			It("Should generate uint32 helpers for uint32 base types", func() {
				source := `
					@go output "core/pkg/test"
					@pb

					Key uint32 {
						@go marshal flex
					}

					Inner struct {
						rack Key
						@go marshal
					}
				`
				resp := MustGenerate(source, "test", loader, marshalPlugin)
				content := ExpectContent(resp, "codec.gen.go")
				content.ToContain(
					"func (kv *Key) DecodeMsgpack(dec *msgpack.Decoder) error",
					"xmsgpack.UnmarshalUint32",
					"func (kv *Key) UnmarshalJSONFrom(dec *jsontext.Decoder) error",
					"xjson.UnmarshalStringUint32From",
				)
			})
		})

		Context("recursive struct (self-referencing optional fields)", func() {
			It("Should handle recursive type via delegation", func() {
				source := `
					@go output "core/pkg/test"
					@go marshal
					@pb

					Type struct {
						name string
						elem Type?
					}

					Container struct {
						key  string
						type Type
					}
				`
				resp := MustGenerate(source, "test", loader, marshalPlugin)
				ExpectContent(resp, "codec.gen.go").
					ToContain(
						"func (c Container) EncodeOrc(w *orc.Writer",
						"c.Type.EncodeOrc(w)",
						"c.Type.DecodeOrc(r)",
					)
			})
		})

		Context("deterministic output ordering", func() {
			It("Should order codec methods alphabetically by qualified name", func() {
				source := `
					@go output "core/pkg/test"
					@go marshal
					@pb

					Zebra struct {
						name string
					}

					Alpha struct {
						key string
					}

					Middle struct {
						id    uint64
						zebra Zebra
						alpha Alpha
					}
				`
				resp := MustGenerate(source, "test", loader, marshalPlugin)
				ExpectContent(resp, "codec.gen.go").
					ToPreserveOrder(
						"Alpha) EncodeOrc",
						"Alpha) DecodeOrc",
						"Middle) EncodeOrc",
						"Middle) DecodeOrc",
						"Zebra) EncodeOrc",
						"Zebra) DecodeOrc",
					)
			})

			It(
				"Should emit the uuid import exactly once when uuid-typed fields are present",
				func() {
					// Regression: the test fixture generator both set NeedsUUID (which
					// the template renders as a hardcoded `"uuid"` line) and registered
					// the same import under ExtraImports with an explicit "uuid" alias,
					// producing two import lines for the same path and breaking the
					// generated test file with a "uuid redeclared" compile error.
					source := `
					@go output "core/pkg/test"
					@go marshal
					@pb

					Entry struct {
						key  uuid
						name string
					}
				`
					resp := MustGenerate(source, "test", loader, marshalPlugin)
					content := ExpectContent(resp, "codec_gen_test.go")
					content.ToContain(`"uuid"`)
					content.ToNotContain(`uuid "uuid"`)
				},
			)

			It(
				"Should order test Describe blocks alphabetically by qualified name",
				func() {
					source := `
					@go output "core/pkg/test"
					@go marshal
					@pb

					Zebra struct {
						name string
					}

					Alpha struct {
						key string
					}

					Middle struct {
						id    uint64
						zebra Zebra
						alpha Alpha
					}
				`
					resp := MustGenerate(source, "test", loader, marshalPlugin)
					ExpectContent(resp, "codec_gen_test.go").
						ToPreserveOrder(
							`Describe("Alpha"`,
							`Describe("Middle"`,
							`Describe("Zebra"`,
						)
				},
			)

			It("Should order flex codec methods alphabetically", func() {
				source := `
					@go output "core/pkg/test"
					@pb

					Zulu uint64 {
						@go marshal flex
					}

					Bravo uint32 {
						@go marshal flex
					}

					Inner struct {
						task Zulu
						tag  Bravo
						@go marshal
					}
				`
				resp := MustGenerate(source, "test", loader, marshalPlugin)
				ExpectContent(resp, "codec.gen.go").
					ToPreserveOrder(
						"Bravo) DecodeMsgpack",
						"Bravo) UnmarshalJSON",
						"Zulu) DecodeMsgpack",
						"Zulu) UnmarshalJSON",
					)
			})

			It("Should order extra imports alphabetically", func() {
				source := `
					@go output "core/pkg/test"
					@pb

					Key uint64 {
						@go marshal flex
					}

					Inner struct {
						task Key
						@go marshal
					}
				`
				resp := MustGenerate(source, "test", loader, marshalPlugin)
				ExpectContent(resp, "codec.gen.go").
					ToPreserveOrder(
						`"github.com/synnaxlabs/x/encoding/json"`,
						`"github.com/synnaxlabs/x/encoding/msgpack"`,
						`"github.com/vmihailenco/msgpack/v5"`,
					)
			})
		})

		Context("field that restates an inherited default", func() {
			It("Should key the test literal with the promoted parent field", func() {
				source := `
					@go output "core/pkg/test"
					@go marshal
					@pb

					Base struct {
						port string = ""
					}

					Child struct extends Base {
						port string = "AIN0"
						name string = ""
					}
				`
				resp := MustGenerate(source, "test", loader, marshalPlugin)
				gen := MustContentOf(resp, "codec_gen_test.go")
				// Child has no port member of its own, so the literal reaches Base.Port
				// through the promoted field key.
				Expect(gen).
					To(ContainSubstring(`test.Child{Port: "test_1", Name: "test_2"}`))
				Expect(gen).ToNot(ContainSubstring("Base: "))
			})
		})

		Context("parent name a sibling parent's field shadows", func() {
			It("Should keep the shadowing parent inside its wrapper", func() {
				source := `
					@go output "core/pkg/test"
					@go marshal
					@pb

					Meta struct {
						m string
					}

					Other struct {
						meta string
					}

					Child struct extends Meta, Other {
						c string
					}
				`
				resp := MustGenerate(source, "test", loader, marshalPlugin)
				gen := MustContentOf(resp, "codec_gen_test.go")
				// A top-level Meta key would set the embedded Meta struct, so Other
				// cannot promote its meta field alongside Meta's own M.
				Expect(gen).To(ContainSubstring(`M: "test_1"`))
				Expect(gen).To(ContainSubstring(`Other: test.Other{Meta: "test_2"}`))
			})
		})
	})
})

var _ = Describe("Receiver Names", func() {
	DescribeTable(
		"should generate a codec that compiles when the receiver matches a name the body uses",
		func(schema, declarations string) {
			source := "@go output \"core/pkg/test\"\n@go marshal\n@pb\n" + schema
			resp := MustGenerate(
				source, "test", NewMockFileLoader(), marshal.New(unversionedOptions()),
			)
			Expect(typeCheck(
				MustContentOf(resp, "codec.gen.go"),
				"package test\n\n"+declarations,
			)).To(Succeed())
		},
		Entry(
			"an optional value temporary",
			"HighVoltage struct { level float64? }",
			"type HighVoltage struct{ Level *float64 }",
		),
		Entry(
			"a map key",
			"KeyEntryYear struct { labels map<string, string> }",
			"type KeyEntryYear struct{ Labels map[string]string }",
		),
		Entry(
			"a map value",
			"ValueAccumulatorList struct { labels map<string, string> }",
			"type ValueAccumulatorList struct{ Labels map[string]string }",
		),
		Entry(
			"the presence bit",
			"PeakRateEstimateSampleEntryNumberTotal struct { level float64? }",
			"type PeakRateEstimateSampleEntryNumberTotal struct{ Level *float64 }",
		),
		Entry(
			"the orc package",
			"OrderedReadChain struct { children OrderedReadChain[] }",
			"type OrderedReadChain struct{ Children []OrderedReadChain }",
		),
		Entry(
			"a Go keyword",
			"GraphOverlay struct { name string }",
			"type GraphOverlay struct{ Name string }",
		),
		Entry(
			"a Go builtin",
			"LabelEntryName struct { labels string[] }",
			"type LabelEntryName struct{ Labels []string }",
		),
		Entry(
			"the json package",
			"JustSomeOtherNode struct { data any }",
			"type JustSomeOtherNode struct{ Data any }",
		),
	)

	It("Should not name a flex receiver after the decoder parameter", func() {
		source := `
			@go output "core/pkg/test"

			DataEntryCount uint64 { @go marshal flex }
		`
		resp := MustGenerate(
			source, "test", NewMockFileLoader(), marshal.New(unversionedOptions()),
		)
		ExpectContent(resp, "codec.gen.go").
			ToContain(
				"func (decv *DataEntryCount) DecodeMsgpack(dec *msgpack.Decoder) error",
			).
			ToNotContain("func (dec *DataEntryCount)")
	})

	It("Should not name a receiver after the uuid package", func() {
		source := `
			@go output "core/pkg/test"
			@go marshal
			@pb
			UserUnitIndexDescriptor struct { ids uuid[] }
		`
		resp := MustGenerate(
			source, "test", NewMockFileLoader(), marshal.New(unversionedOptions()),
		)
		ExpectContent(resp, "codec.gen.go").
			ToContain("func (uuidv UserUnitIndexDescriptor) EncodeOrc").
			ToContain("make([]uuid.UUID")
	})

	It("Should not name a union receiver after the errors package", func() {
		source := `
			@go output "core/pkg/test"
			@pb
			Circle struct {
				radius float64
				@go marshal
			}
			EventRouteRuleOutputRuleSet union on variant {
				circle Circle
				@go marshal
			}
		`
		resp := MustGenerate(
			source, "test", NewMockFileLoader(), marshal.New(unversionedOptions()),
		)
		ExpectContent(resp, "codec.gen.go").
			ToContain("func (errorsv EventRouteRuleOutputRuleSet) EncodeOrc").
			ToContain("errors.Newf(")
	})

	Describe("Imported packages", func() {
		var loader *MockFileLoader
		BeforeEach(func() {
			loader = NewMockFileLoader()
			loader.Add("schemas/ir", `
				@go output "arc/go/ir"
				@go marshal
				Node struct { name string }
			`)
		})

		It("Should not name a struct receiver after an imported package", func() {
			source := `
				import "schemas/ir"

				@go output "core/pkg/test"
				@go marshal
				@pb
				InputRef struct { nodes ir.Node[] }
			`
			resp := MustGenerate(
				source, "test", loader, marshal.New(unversionedOptions()),
			)
			ExpectContent(resp, "core/pkg/test/codec.gen.go").
				ToContain("func (irv InputRef) EncodeOrc").
				ToContain("make([]ir.Node, ")
		})

		It("Should not name a generic receiver after an imported package", func() {
			source := `
				import "schemas/ir"

				@go output "core/pkg/test"
				@go marshal
				@pb
				InputRef struct<T?> {
					value T?
					nodes ir.Node[]
				}
			`
			resp := MustGenerate(
				source, "test", loader, marshal.New(unversionedOptions()),
			)
			ExpectContent(resp, "core/pkg/test/codec.gen.go").
				ToContain("func (irv InputRef[T]) EncodeOrc").
				ToContain("make([]ir.Node, ")
		})

		It("Should not name a union receiver after an imported package", func() {
			source := `
				import "schemas/ir"

				@go output "core/pkg/test"
				@go marshal
				@pb
				InputRoute union on variant {
					graph { nodes ir.Node[] }
				}
			`
			resp := MustGenerate(
				source, "test", loader, marshal.New(unversionedOptions()),
			)
			ExpectContent(resp, "core/pkg/test/codec.gen.go").
				ToContain("func (irv InputRoute) EncodeOrc").
				ToContain("make([]ir.Node, ")
		})
	})
})

var _ = Describe("Union Codecs", func() {
	var (
		loader        *MockFileLoader
		marshalPlugin *marshal.Plugin
	)

	BeforeEach(func() {
		loader = NewMockFileLoader()
		marshalPlugin = marshal.New(unversionedOptions())
	})

	It(
		"Should generate a binary wrapper codec with base and payload delegation",
		func() {
			source := `
			@go output "core/pkg/test"
			@go marshal
			@pb

			BaseElement struct { key string }
			TankConfig struct { width float64 }
			ValveConfig struct {}

			ElementConfig union on variant extends BaseElement {
				tank  TankConfig
				valve ValveConfig
			}

			Test struct {
				config ElementConfig
			}
		`
			resp := MustGenerate(source, "test", loader, marshalPlugin)
			ExpectContent(resp, "codec.gen.go").
				ToContain(
					"func (ec ElementConfig) EncodeOrc(w *orc.Writer) error {",
					"switch v := ec.Variant.(type) {",
					"case TankElementConfig:",
					`w.String("tank")`,
					"if err := v.BaseElement.EncodeOrc(w); err != nil { return err }",
					"if err := v.TankConfig.EncodeOrc(w); err != nil { return err }",
					"case ValveElementConfig:",
					`w.String("valve")`,
					`return errors.Newf("ElementConfig: nil or unknown variant %T", ec.Variant)`,
					"func (ec *ElementConfig) DecodeOrc(r *orc.Reader) error {",
					"tag, err := r.StringBytes()",
					"switch string(tag) {",
					`case "tank":`,
					"var v TankElementConfig",
					"if err := v.BaseElement.DecodeOrc(r); err != nil { return err }",
					"if err := v.TankConfig.DecodeOrc(r); err != nil { return err }",
					"ec.Variant = v",
					`return errors.Newf("ElementConfig: unknown variant %q", tag)`,
					"if err := t.Config.EncodeOrc(w); err != nil { return err }",
					`"github.com/synnaxlabs/x/errors"`,
				).
				ToNotContain("json.Marshal")
		},
	)

	It(
		"Should generate codecs for structs reachable only through a union",
		func() {
			source := `
			@go output "core/pkg/test"
			@go marshal
			@pb

			TankConfig struct { width float64 }

			ElementConfig union on variant {
				tank TankConfig
			}

			Test struct {
				config ElementConfig
			}
		`
			resp := MustGenerate(source, "test", loader, marshalPlugin)
			ExpectContent(resp, "codec.gen.go").
				ToContain(
					"func (tc TankConfig) EncodeOrc(w *orc.Writer) error {",
					"w.Float64(float64(tc.Width))",
				)
		},
	)

	It(
		"Should not bind the variant of a union whose variants carry no payload",
		func() {
			source := `
			@go output "core/pkg/test"
			@go marshal

			Transport union on type {
				plaintext {}
				tls {}
			}

			Test struct {
				transport Transport
			}
		`
			resp := MustGenerate(source, "test", loader, marshalPlugin)
			ExpectContent(resp, "codec.gen.go").
				ToBeValidGoSource().
				ToContain("switch t.Variant.(type) {").
				ToNotContain("switch v := t.Variant.(type) {")
		},
	)

	It(
		"Should not bind the variant when an inline field is left out of the codec",
		func() {
			source := `
			@go output "core/pkg/test"
			@go marshal

			Transport union on type {
				plaintext {}
				tls {
					cert string {
						@go marshal omit
					}
				}
			}

			Test struct {
				transport Transport
			}
		`
			resp := MustGenerate(source, "test", loader, marshalPlugin)
			ExpectContent(resp, "codec.gen.go").
				ToContain("switch t.Variant.(type) {").
				ToNotContain("switch v := t.Variant.(type) {")
		},
	)

	It(
		"Should generate round-trip, benchmark, and fuzz harnesses covering every variant",
		func() {
			source := `
			@go output "core/pkg/test"
			@go marshal
			@pb

			BaseElement struct { key string }
			TankConfig struct { width float64 }
			ValveConfig struct { open bool }

			ElementConfig union on variant extends BaseElement {
				tank  TankConfig
				valve ValveConfig
			}

			Test struct {
				config ElementConfig
			}
		`
			resp := MustGenerate(source, "test", loader, marshalPlugin)
			ExpectContent(resp, "codec_gen_test.go").
				ToBeValidGoSource().
				ToContain(
					`Describe("ElementConfig"`,
					`Entry("tank variant"`,
					`Entry("valve variant"`,
					"test.TankElementConfig{",
					"test.ValveElementConfig{",
					"BaseElement: fullyPopulatedBaseElement",
					"func BenchmarkEncodeDecodeElementConfig(b *testing.B) {",
					"func FuzzDecodeElementConfig(f *testing.F) {",
				)
		},
	)

	It(
		"Should encode inline variant fields directly in the union codec",
		func() {
			source := `
			@go output "core/pkg/test"
			@go marshal
			@pb

			TabBase struct { key string }

			Tab union on variant extends TabBase {
				view {
					type string
				}
				empty {}
			}

			Test struct {
				tab Tab
			}
		`
			resp := MustGenerate(source, "test", loader, marshalPlugin)
			content := ExpectContent(resp, "codec.gen.go")
			content.ToBeValidGoSource()
			content.ToContain(
				`case ViewTab:`,
				"if err := v.TabBase.EncodeOrc(w); err != nil { return err }",
				"w.String(v.Type)",
				"if err := v.TabBase.DecodeOrc(r); err != nil { return err }",
				"v.Type, err = r.String()",
			)
			content.ToNotContain("TabViewPayload")
			ExpectContent(resp, "codec_gen_test.go").
				ToBeValidGoSource().
				ToContain(
					`Entry("view variant"`,
					`Entry("empty variant"`,
					"TabBase: fullyPopulatedTabBase",
					"Type:",
				)
		},
	)

	It(
		"Should inline a base a variant omits a field from",
		func() {
			source := `
			@go output "core/pkg/test"
			@go marshal

			BaseAIChan struct {
				port uint8
				enabled bool
			}

			AIChannel union on type extends BaseAIChan {
				ai_voltage { minVal float64 }
				ai_temp_builtin {
					-port
					units string
				}
			}

			Test struct {
				chan AIChannel
			}
		`
			resp := MustGenerate(source, "test", loader, marshalPlugin)
			content := ExpectContent(resp, "codec.gen.go")
			content.ToBeValidGoSource()
			content.ToContain(
				"case AITempBuiltinChannel:",
				"w.Bool(v.Enabled)",
				"v.Enabled, err = r.Bool()",
			)
			ExpectContent(resp, "codec_gen_test.go").
				ToBeValidGoSource().
				ToContain("Enabled:")
		},
	)

	It(
		"Should encode a variant's restated base default only once",
		func() {
			source := `
			@go output "core/pkg/test"
			@go marshal
			@pb

			TabBase struct { port string = "" }

			Tab union on variant extends TabBase {
				view {
					port string = "AIN0"
				}
			}

			Test struct {
				tab Tab
			}
		`
			resp := MustGenerate(source, "test", loader, marshalPlugin)
			content := ExpectContent(resp, "codec.gen.go")
			content.ToBeValidGoSource()
			content.ToContain(
				"if err := v.TabBase.EncodeOrc(w); err != nil { return err }",
			)
			// The base already carries port; writing it again would corrupt the
			// field order every reader depends on.
			content.ToNotContain("w.String(v.Port)")
			gen := MustContentOf(resp, "codec_gen_test.go")
			// Every TabBase literal sets port once; the variant never sets it
			// again, since it declares no port member of its own.
			Expect(strings.Count(gen, "Port:")).
				To(Equal(strings.Count(gen, "TabBase{")))
		},
	)

	It(
		"Should share fully populated fixtures between union entries and type tables",
		func() {
			source := `
			@go output "core/pkg/test"
			@go marshal
			@pb

			TankConfig struct { width float64 }

			ElementConfig union on variant {
				tank       TankConfig
				other_tank TankConfig
			}

			Test struct {
				config ElementConfig
			}
		`
			resp := MustGenerate(source, "test", loader, marshalPlugin)
			ExpectContent(resp, "codec_gen_test.go").
				ToBeValidGoSource().
				ToContain(
					"fullyPopulatedTankConfig = test.TankConfig{",
					"TankConfig: fullyPopulatedTankConfig",
					`Entry("fully populated", fullyPopulatedTankConfig)`,
				).
				ToNotContain("TankConfig: test.TankConfig{Width: 1.5}")
		},
	)
})

var _ = Describe("Recursive Codecs", func() {
	var (
		loader        *MockFileLoader
		marshalPlugin *marshal.Plugin
	)

	BeforeEach(func() {
		loader = NewMockFileLoader()
		marshalPlugin = marshal.New(unversionedOptions())
	})

	It(
		"Should guard a recursive struct's decode with a depth limit",
		func() {
			source := `
			@go output "core/pkg/test"
			@go marshal
			@pb

			Node struct {
				name     string
				children Node[]
			}
		`
			resp := MustGenerate(source, "test", loader, marshalPlugin)
			ExpectContent(resp, "codec.gen.go").
				ToBeValidGoSource().
				ToContain(
					`func (nv *Node) DecodeOrc(r *orc.Reader) error {
	if err := r.PushDepth(orc.MaxDecodeDepth); err != nil {
		return err
	}
	defer r.PopDepth()`,
				).
				ToNotContain("EncodeOrc(w *orc.Writer) error {\n\tif err := r.PushDepth")
		},
	)

	It(
		"Should populate one nested level of a recursive struct in test fixtures",
		func() {
			source := `
			@go output "core/pkg/test"
			@go marshal

			Node struct {
				name     string
				children Node[]
			}
		`
			resp := MustGenerate(source, "test", loader, marshalPlugin)
			ExpectContent(resp, "codec_gen_test.go").
				ToContain(`Children: []test.Node{test.Node{Name: "test_3", ` +
					`Children: []test.Node{test.Node{}}}}`)
		},
	)

	It(
		"Should guard a recursive union and its cycle members with a depth limit",
		func() {
			source := `
			@go output "core/pkg/test"
			@go marshal
			@pb

			LeafConfig struct { name string }
			GroupConfig struct { children ElementConfig[] }

			ElementConfig union on variant {
				leaf  LeafConfig
				group GroupConfig
			}
		`
			resp := MustGenerate(source, "test", loader, marshalPlugin)
			ExpectContent(resp, "codec.gen.go").
				ToBeValidGoSource().
				ToContain(
					`func (ec *ElementConfig) DecodeOrc(r *orc.Reader) error {
	if err := r.PushDepth(orc.MaxDecodeDepth); err != nil {
		return err
	}
	defer r.PopDepth()
	tag, err := r.StringBytes()`,
					`func (gc *GroupConfig) DecodeOrc(r *orc.Reader) error {
	if err := r.PushDepth(orc.MaxDecodeDepth); err != nil {
		return err
	}
	defer r.PopDepth()`,
					`func (lc *LeafConfig) DecodeOrc(r *orc.Reader) error {
	var err error`,
				)
		},
	)

	It("Should not guard non-recursive decodes", func() {
		source := `
			@go output "core/pkg/test"
			@go marshal
			@pb

			TankConfig struct { width float64 }

			ElementConfig union on variant {
				tank TankConfig
			}

			Test struct {
				config ElementConfig
			}
		`
		resp := MustGenerate(source, "test", loader, marshalPlugin)
		ExpectContent(resp, "codec.gen.go").ToNotContain("PushDepth")
	})
})

var _ = Describe("Version-Laid-Out Packages", func() {
	var (
		loader        *MockFileLoader
		marshalPlugin *marshal.Plugin
	)

	BeforeEach(func() {
		loader = NewMockFileLoader()
		marshalPlugin = marshal.New(unversionedOptions())
	})

	It("Should emit the codec and its test into versions/vN", func() {
		source := `
			@go output "out/versions/v3"
			@pb

			Entry struct {
				key uuid @key
				name string
				@go marshal
			}
		`
		resp := MustGenerate(source, "test", loader, marshalPlugin)
		ExpectContent(resp, "out/versions/v3/codec.gen.go").
			ToBeValidGoSource().
			ToContain(
				"package v3",
				"func (e Entry) EncodeOrc(w *orc.Writer",
			)
		ExpectContent(resp, "out/versions/v3/codec_gen_test.go").
			ToBeValidGoSource().
			ToContain("package v3_test")
	})

	It("Should pin the stored name of each @go entry type", func() {
		source := `
			@go output "out/versions/v3"
			@pb

			Entry struct {
				key uuid @key
				@go entry
				@go marshal
			}

			Named struct {
				key uuid @key
				@go entry "named_table"
				@go marshal
			}

			Value struct {
				name string
				@go marshal
			}
		`
		resp := MustGenerate(source, "test", loader, marshalPlugin)
		gen := MustContentOf(resp, "out/versions/v3/codec_gen_test.go")
		Expect(gen).To(ContainSubstring(`"github.com/synnaxlabs/x/types"`))
		Expect(gen).To(ContainSubstring(
			`Expect(types.Name[v3.Entry]()).To(Equal("Entry"))`,
		))
		Expect(gen).To(ContainSubstring(
			`Expect(types.Name[*v3.Entry]()).To(Equal("Entry"))`,
		))
		Expect(gen).To(ContainSubstring(
			`Expect(types.Name[v3.Named]()).To(Equal("named_table"))`,
		))
		Expect(gen).To(ContainSubstring(
			`Expect(types.Name[*v3.Named]()).To(Equal("named_table"))`,
		))
		Expect(gen).ToNot(ContainSubstring("types.Name[v3.Value]"))
		Expect(gen).ToNot(ContainSubstring("types.Name[*v3.Value]"))
	})

	It("Should import x/types once for a @go entry with a uint12 field", func() {
		resp := MustGenerate(`
			@go output "out/versions/v3"

			Entry struct {
				key uuid @key
				small uint12?
				@go entry
				@go marshal
			}
		`, "test", loader, marshalPlugin)
		gen := MustContentOf(resp, "out/versions/v3/codec_gen_test.go")
		Expect(strings.Count(gen, `"github.com/synnaxlabs/x/types"`)).To(Equal(1))
		Expect(gen).To(ContainSubstring("new(types.Uint12("))
		Expect(gen).To(ContainSubstring(`Expect(types.Name[v3.Entry]())`))
	})

	It("Should pin the stored name of a generic @go entry type", func() {
		source := `
			@go output "out/versions/v3"
			@pb

			Entry struct<D> {
				key uuid @key
				details D
				@go entry "entries"
				@go marshal
			}
		`
		resp := MustGenerate(source, "test", loader, marshalPlugin)
		gen := MustContentOf(resp, "out/versions/v3/codec_gen_test.go")
		Expect(gen).To(MatchRegexp(
			`Expect\(types\.Name\[v3\.Entry\[\w+\]\]\(\)\)\.To\(Equal\("entries"\)\)`,
		))
		Expect(gen).To(MatchRegexp(
			`Expect\(types\.Name\[\*v3\.Entry\[\w+\]\]\(\)\)\.To\(Equal\("entries"\)\)`,
		))
	})

	It("Should pin the stored name of a union @go entry type", func() {
		source := `
			@go output "out/versions/v3"
			@pb

			Base struct {
				key uuid @key
				@go marshal
			}
			File struct {
				path string
				@go marshal
			}
			Inline struct {
				body string
				@go marshal
			}

			Source union on kind extends Base {
				file   File
				inline Inline
				@go entry "sources"
				@go marshal
			}
		`
		resp := MustGenerate(source, "test", loader, marshalPlugin)
		gen := MustContentOf(resp, "out/versions/v3/codec_gen_test.go")
		Expect(gen).To(
			ContainSubstring(`Expect(types.Name[v3.Source]()).To(Equal("sources"))`),
		)
		Expect(gen).To(
			ContainSubstring(`Expect(types.Name[*v3.Source]()).To(Equal("sources"))`),
		)
	})

	It("Should alias the types import when another import is named types", func() {
		loader.Add("schemas/types", `
			@go output "out/types"

			Kind struct {
				name string
				@go marshal
			}
		`)
		source := `
			import "schemas/types"

			@go output "out/versions/v3"
			@pb

			Entry struct {
				key uuid @key
				kind types.Kind
				@go entry
				@go marshal
			}
		`
		resp := MustGenerate(source, "test", loader, marshalPlugin)
		gen := MustContentOf(resp, "out/versions/v3/codec_gen_test.go")
		Expect(gen).To(ContainSubstring(`xtypes "github.com/synnaxlabs/x/types"`))
		Expect(gen).To(ContainSubstring(
			`Expect(xtypes.Name[v3.Entry]()).To(Equal("Entry"))`,
		))
	})

	It("Should not import types when no type is a @go entry", func() {
		source := `
			@go output "out/versions/v3"
			@pb

			Value struct {
				name string
				@go marshal
			}
		`
		resp := MustGenerate(source, "test", loader, marshalPlugin)
		Expect(MustContentOf(resp, "out/versions/v3/codec_gen_test.go")).
			ToNot(ContainSubstring(`"github.com/synnaxlabs/x/types"`))
	})

	It("Should reject a generic @go entry with no table name", func() {
		source := `
			@go output "out/versions/v3"
			@pb

			Entry struct<D> {
				key uuid @key
				details D
				@go entry
				@go marshal
			}
		`
		req := MustGenerateRequest(source, "test", loader)
		Expect(marshalPlugin.Generate(req)).Error().To(MatchError(
			ContainSubstring("generic @go entry Entry needs a table name"),
		))
	})

	It("Should leave non-versioned packages at the package root", func() {
		source := `
			@go output "core/pkg/test"
			@go marshal
			@pb

			Test struct {
				key uuid @key
				name string
			}
		`
		resp := MustGenerate(source, "test", loader, marshalPlugin)
		Expect(resp.Files[0].Path).To(Equal("core/pkg/test/codec.gen.go"))
		ExpectContent(resp, "core/pkg/test/codec.gen.go").
			ToContain("package test").
			ToNotContain("types/v")
	})
})

// The rt* fixtures mirror the exact shape the generator emits for a
// discriminated union wrapper codec (binary discriminator tag followed by the
// variant's base and payload codecs), locking the runtime semantics the
// substring tests above cannot: round-trip equality, the nil-variant encode
// error, and the unknown-tag decode error.
type rtBase struct{ Key string }

func (b rtBase) EncodeOrc(w *orc.Writer) error {
	w.String(b.Key)
	return nil
}

func (b *rtBase) DecodeOrc(r *orc.Reader) error {
	var err error
	if b.Key, err = r.String(); err != nil {
		return err
	}
	return nil
}

type rtTank struct{ Width float64 }

func (t rtTank) EncodeOrc(w *orc.Writer) error {
	w.Float64(t.Width)
	return nil
}

func (t *rtTank) DecodeOrc(r *orc.Reader) error {
	var err error
	if t.Width, err = r.Float64(); err != nil {
		return err
	}
	return nil
}

type rtValve struct{ Open bool }

func (v rtValve) EncodeOrc(w *orc.Writer) error {
	w.Bool(v.Open)
	return nil
}

func (v *rtValve) DecodeOrc(r *orc.Reader) error {
	var err error
	if v.Open, err = r.Bool(); err != nil {
		return err
	}
	return nil
}

type rtConfigVariant interface{ isRTConfigVariant() }

type rtConfigTank struct {
	rtBase
	rtTank
}

func (rtConfigTank) isRTConfigVariant() {}

type rtConfigValve struct {
	rtBase
	rtValve
}

func (rtConfigValve) isRTConfigVariant() {}

type rtConfig struct{ Variant rtConfigVariant }

func (c rtConfig) EncodeOrc(w *orc.Writer) error {
	switch v := c.Variant.(type) {
	case rtConfigTank:
		w.String("tank")
		if err := v.rtBase.EncodeOrc(w); err != nil {
			return err
		}
		if err := v.rtTank.EncodeOrc(w); err != nil {
			return err
		}
	case rtConfigValve:
		w.String("valve")
		if err := v.rtBase.EncodeOrc(w); err != nil {
			return err
		}
		if err := v.rtValve.EncodeOrc(w); err != nil {
			return err
		}
	default:
		return errors.Newf("rtConfig: nil or unknown variant %T", c.Variant)
	}
	return nil
}

func (c *rtConfig) DecodeOrc(r *orc.Reader) error {
	tag, err := r.StringBytes()
	if err != nil {
		return err
	}
	switch string(tag) {
	case "tank":
		var v rtConfigTank
		if err := v.rtBase.DecodeOrc(r); err != nil {
			return err
		}
		if err := v.rtTank.DecodeOrc(r); err != nil {
			return err
		}
		c.Variant = v
	case "valve":
		var v rtConfigValve
		if err := v.rtBase.DecodeOrc(r); err != nil {
			return err
		}
		if err := v.rtValve.DecodeOrc(r); err != nil {
			return err
		}
		c.Variant = v
	default:
		return errors.Newf("rtConfig: unknown variant %q", tag)
	}
	return nil
}

var _ = Describe("Union Codec Round Trip", func() {
	DescribeTable("should round-trip each variant through the orc wire form",
		func(in rtConfig) {
			w := orc.NewWriter(0)
			Expect(in.EncodeOrc(w)).To(Succeed())
			r := orc.NewReader(nil)
			r.ResetBytes(w.Bytes())
			var out rtConfig
			Expect(out.DecodeOrc(r)).To(Succeed())
			Expect(out).To(Equal(in))
		},
		Entry("tank variant", rtConfig{Variant: rtConfigTank{
			rtBase{Key: "t1"}, rtTank{Width: 1.5},
		}}),
		Entry("valve variant", rtConfig{Variant: rtConfigValve{
			rtBase{Key: "v1"}, rtValve{Open: true},
		}}),
	)

	It("Should reject encoding a nil variant", func() {
		w := orc.NewWriter(0)
		Expect(
			rtConfig{}.EncodeOrc(w),
		).To(MatchError(ContainSubstring("nil or unknown variant")))
	})

	It("Should reject decoding an unknown discriminator tag", func() {
		w := orc.NewWriter(0)
		w.String("bogus")
		r := orc.NewReader(nil)
		r.ResetBytes(w.Bytes())
		var out rtConfig
		Expect(
			out.DecodeOrc(r),
		).To(MatchError(ContainSubstring(`unknown variant "bogus"`)))
	})
})

// rtNode mirrors the depth guard the generator emits for recursive types,
// locking the runtime semantics: input nested past orc.MaxDecodeDepth fails
// with ErrRecursionDepth instead of growing the stack without bound.
type rtNode struct{ Children []rtNode }

func (n rtNode) EncodeOrc(w *orc.Writer) error {
	w.Uint32(uint32(len(n.Children)))
	for _, c := range n.Children {
		if err := c.EncodeOrc(w); err != nil {
			return err
		}
	}
	return nil
}

func (n *rtNode) DecodeOrc(r *orc.Reader) error {
	if err := r.PushDepth(orc.MaxDecodeDepth); err != nil {
		return err
	}
	defer r.PopDepth()
	count, err := r.CollectionLen()
	if err != nil || count == 0 {
		return err
	}
	n.Children = make([]rtNode, count)
	for i := range n.Children {
		if err := n.Children[i].DecodeOrc(r); err != nil {
			return err
		}
	}
	return nil
}

var _ = Describe("Recursive Codec Depth Guard", func() {
	It("Should round-trip nesting within the depth limit", func() {
		in := rtNode{Children: []rtNode{{Children: []rtNode{{}}}, {}}}
		w := orc.NewWriter(0)
		Expect(in.EncodeOrc(w)).To(Succeed())
		r := orc.NewReader(nil)
		r.ResetBytes(w.Bytes())
		var out rtNode
		Expect(out.DecodeOrc(r)).To(Succeed())
		Expect(out).To(Equal(in))
	})

	It("Should reject input nested past the depth limit", func() {
		w := orc.NewWriter(0)
		for range orc.MaxDecodeDepth {
			w.Uint32(1)
		}
		w.Uint32(0)
		r := orc.NewReader(nil)
		r.ResetBytes(w.Bytes())
		var out rtNode
		Expect(out.DecodeOrc(r)).To(MatchError(orc.ErrRecursionDepth))
	})
})

var _ = Describe("Same-Named Entries Across Namespaces", func() {
	It("Should emit each entry's codec at its own path", func() {
		loader := NewMockFileLoader()
		loader.Add("schemas/panel", `
			@go output "core/pkg/service/panel"
			View struct {
				name string
			}
		`)
		source := `
			import "schemas/panel"

			@go output "core/pkg/service/view"
			Key = uuid
			View struct {
				key  Key {@key}
				name string
				@go marshal
			}
			Linked struct { view panel.View }
		`
		resp := MustGenerate(source, "view", loader,
			marshal.New(unversionedOptions()))
		ExpectContent(resp, "core/pkg/service/view/codec.gen.go").
			ToContain("View) EncodeOrc")
	})
})

var _ = Describe("Versioned codec requirement", func() {
	It(
		"Should reject a marshaled type outside a versions/vN package",
		func() {
			loader := NewMockFileLoader()
			source := `
			@go output "core/pkg/service/thing"
			Key = uuid
			Thing struct {
				key  Key {@key}
				name string
				@go marshal
			}
		`
			req := MustGenerateRequest(source, "thing", loader)
			Expect(marshal.New(marshal.DefaultOptions()).Generate(req)).
				Error().To(MatchError(ContainSubstring("must be versioned")))
		},
	)

	It(
		"Should accept a marshaled type in a versions/vN package",
		func() {
			loader := NewMockFileLoader()
			source := `
			@go output "core/pkg/service/thing/versions/v2"
			Thing struct {
				key  uuid @key
				name string
				@go marshal
			}
		`
			resp := MustGenerate(source, "thing", loader,
				marshal.New(marshal.DefaultOptions()))
			ExpectContent(resp, "core/pkg/service/thing/versions/v2/codec.gen.go").
				ToContain("Thing) EncodeOrc")
		},
	)
})

var _ = ShouldNotLeakGoroutinesPerSpec()
