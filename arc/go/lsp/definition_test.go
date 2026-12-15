// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package lsp_test

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/lsp"
	. "github.com/synnaxlabs/arc/lsp/testutil"
	"github.com/synnaxlabs/arc/symbol"
	. "github.com/synnaxlabs/arc/symbol/testutil"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/lsp/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
)

// newModuleURI returns a ModuleURI that ends the URI of a module with its import path,
// or that fails with err.
func newModuleURI(err error) func(context.Context, string) (uri.URI, error) {
	return func(_ context.Context, path string) (uri.URI, error) {
		if err != nil {
			return "", err
		}
		return uri.URI("arc://module/" + path), nil
	}
}

var _ = Describe("Definition", func() {
	var (
		server *lsp.Server
		uri    uri.URI
	)

	BeforeEach(func() {
		server = MustSucceed(lsp.New(lsp.Config{NewRoot: func() *symbol.Symbol {
			return NewRoot(nil)
		}}))
		server.SetClient(&MockClient{})
		uri = "file:///test.arc"
	})

	Describe("Function Definitions", func() {
		It("should jump to function definition from call site", func(ctx SpecContext) {
			content := `func add() {x i32, y i32} i32 {
    return x + y
}

func main() {
    result := add(1, 2)
}`
			OpenArcDocument(server, ctx, uri, content)

			// Click on 'add' in the function call
			locations := Definition(server, ctx, uri, 5, 15) // add|(1, 2)

			Expect(locations).To(HaveLen(1))
			Expect(locations[0].URI).To(Equal(uri))
			Expect(
				locations[0].Range.Start.Line,
			).To(Equal(uint32(0)))
			// Line 0: func add
			// Column should be at "func" keyword or function name
		})

		It("should give the range of the function name", func(ctx SpecContext) {
			OpenArcDocument(server, ctx, uri, `func add() {x i32} i32 {
    return x
}

func main() {
    result := add(1)
}`)
			locations := Definition(server, ctx, uri, 5, 15)
			Expect(locations).To(HaveLen(1))
			Expect(locations[0].Range.Start.Line).To(Equal(uint32(0)))
			Expect(locations[0].Range.Start.Character).To(Equal(uint32(5)))
			Expect(locations[0].Range.End.Character).To(Equal(uint32(8)))
		})

		It(
			"should jump to function definition when hovering over declaration",
			func(ctx SpecContext) {
				content := `func multiply() {x f64, y f64} f64 {
    return x * y
}`
				OpenArcDocument(server, ctx, uri, content)

				// Click on 'multiply' in the declaration itself
				locations := Definition(server, ctx, uri, 0, 7) // func m|ultiply

				Expect(locations).To(HaveLen(1))
				Expect(locations[0].URI).To(Equal(uri))
				Expect(locations[0].Range.Start.Line).To(Equal(uint32(0)))
			},
		)
	})

	Describe("Stage Definitions", func() {
		It("should jump to stage definition", func(ctx SpecContext) {
			content := `func max() {value f32} f32 {
    max_val $= value
    if (value > max_val) {
        max_val = value
    }
    return max_val
}`
			OpenArcDocument(server, ctx, uri, content)

			// Click on 'max' in the declaration
			locations := Definition(server, ctx, uri, 0, 6) // func m|ax

			Expect(locations).To(HaveLen(1))
			Expect(locations[0].URI).To(Equal(uri))
			Expect(locations[0].Range.Start.Line).To(Equal(uint32(0)))
		})
	})

	Describe("Sequence and stage definitions", func() {
		It("should give the range of the sequence name", func(ctx SpecContext) {
			OpenArcDocument(server, ctx, uri, "sequence main {\n"+
				"    stage first {}\n"+
				"}\n"+
				"1 => main")
			locations := Definition(server, ctx, uri, 3, 7) // 1 => m|ain
			Expect(locations).To(HaveLen(1))
			Expect(locations[0].Range.Start.Line).To(Equal(uint32(0)))
			Expect(locations[0].Range.Start.Character).To(Equal(uint32(9)))
			Expect(locations[0].Range.End.Character).To(Equal(uint32(13)))
		})

		It("should give the range of the stage name", func(ctx SpecContext) {
			OpenArcDocument(server, ctx, uri, "sequence main {\n"+
				"    stage first {\n"+
				"        1 => second\n"+
				"    }\n"+
				"    stage second {}\n"+
				"}")
			locations := Definition(server, ctx, uri, 2, 15) // => s|econd
			Expect(locations).To(HaveLen(1))
			Expect(locations[0].Range.Start.Line).To(Equal(uint32(4)))
			Expect(locations[0].Range.Start.Character).To(Equal(uint32(10)))
			Expect(locations[0].Range.End.Character).To(Equal(uint32(16)))
		})
	})

	Describe("Variable Definitions", func() {
		It("should jump to variable declaration from usage", func(ctx SpecContext) {
			content := `func test() {
    x i32 := 42
    y := x + 10
}`
			OpenArcDocument(server, ctx, uri, content)

			// Click on 'x' in the expression
			locations := Definition(server, ctx, uri, 2, 9) // x| + 10

			Expect(locations).To(HaveLen(1))
			Expect(locations[0].URI).To(Equal(uri))
			Expect(
				locations[0].Range.Start.Line,
			).To(Equal(uint32(1)))
			// Line 1: x i32 := 42
		})

		It("should jump to stateful variable declaration", func(ctx SpecContext) {
			content := `func counter() u32 {
    count u32 $= 0
    count = count + 1
    return count
}`
			OpenArcDocument(server, ctx, uri, content)

			// Click on 'count' in the assignment
			locations := Definition(server, ctx, uri, 2, 5) // count| = count + 1

			Expect(locations).To(HaveLen(1))
			Expect(locations[0].URI).To(Equal(uri))
			Expect(
				locations[0].Range.Start.Line,
			).To(Equal(uint32(1)))
			// Line 1: count u32 $= 0
		})

		It(
			"should give the range of the element variable of a for clause",
			func(ctx SpecContext) {
				OpenArcDocument(server, ctx, uri, "func test() {\n"+
					"    for i, e := [1.5, 2.5] {\n"+
					"        y := e\n"+
					"    }\n"+
					"}")
				locations := Definition(server, ctx, uri, 2, 13) // y := e|
				Expect(locations).To(HaveLen(1))
				Expect(locations[0].Range.Start.Line).To(Equal(uint32(1)))
				Expect(locations[0].Range.Start.Character).To(Equal(uint32(11)))
				Expect(locations[0].Range.End.Character).To(Equal(uint32(12)))
			},
		)

		It("should jump to a dashed variable declaration", func(ctx SpecContext) {
			server = MustSucceed(lsp.New(lsp.Config{
				NewRoot:          func() *symbol.Symbol { return NewRoot(nil) },
				AllowDashedNames: true,
			}))
			server.SetClient(&MockClient{})
			OpenArcDocument(server, ctx, uri, "func test() {\n"+
				"    ox-pt-1 f64 := 1.0\n"+
				"    y := ox-pt-1 + 1.0\n"+
				"}")
			locations := Definition(server, ctx, uri, 2, 13)
			Expect(locations).To(HaveLen(1))
			Expect(locations[0].Range.Start.Line).To(Equal(uint32(1)))
		})
	})

	Describe("Parameter Definitions", func() {
		It(
			"should jump to parameter declaration from function body",
			func(ctx SpecContext) {
				content := `func multiply() {x f64, y f64} f64 {
    return x * y
}`
				OpenArcDocument(server, ctx, uri, content)

				// Click on 'x' in the return statement
				locations := Definition(server, ctx, uri, 1, 11) // x| * y

				Expect(locations).To(HaveLen(1))
				Expect(locations[0].URI).To(Equal(uri))
				Expect(
					locations[0].Range.Start.Line,
				).To(Equal(uint32(0)))
				// Line 0: func multiply(x f64, y f64)
			},
		)
	})

	Describe("Edge Cases", func() {
		It("should return nil for keywords", func(ctx SpecContext) {
			content := `func test() {
    return 42
}`
			OpenArcDocument(server, ctx, uri, content)

			// Click on 'return' keyword - keywords don't have definitions
			locations := Definition(server, ctx, uri, 1, 5) // ret|urn
			Expect(locations).To(BeNil())
		})

		It("should return nil for undefined symbols", func(ctx SpecContext) {
			content := `func test() {
    x := undefined_symbol
}`
			OpenArcDocument(server, ctx, uri, content)

			// Click on 'undefined_symbol' - undefined symbols should return nil
			locations := Definition(server, ctx, uri, 1, 13) // undefined_symbol|
			Expect(locations).To(BeNil())
		})

		It("should return nil when document not found", func(ctx SpecContext) {
			locations := Definition(server, ctx, "file:///nonexistent.arc", 0, 0)
			Expect(locations).To(BeNil())
		})

		It("should return nil for empty word", func(ctx SpecContext) {
			content := `func test() {

}`
			OpenArcDocument(server, ctx, uri, content)

			// Click on empty line
			locations := Definition(server, ctx, uri, 1, 0) // Empty line
			Expect(locations).To(BeNil())
		})
	})

	Describe("GlobalResolver", func() {
		It(
			"should return nil for global variables attached to the ambient (no AST)",
			func(ctx SpecContext) {
				server = MustSucceed(lsp.New(lsp.Config{NewRoot: func() *symbol.Symbol {
					return NewRoot(nil, symbol.Symbol{
						Name: "myGlobal",
						Type: types.I32(),
						Kind: symbol.KindVariable,
					})
				}}))
				server.SetClient(&MockClient{})

				content := "func test() i32 {\n    return myGlobal\n}"
				OpenArcDocument(server, ctx, uri, content)

				// Try to jump to definition of myGlobal - GlobalResolver symbols have
				// no AST
				locations := Definition(server, ctx, uri, 1, 12) // myGl|obal
				Expect(locations).To(BeNil())
			},
		)
	})

	Describe("User modules", func() {
		It(
			"should not jump into the module's text for a member at the top level",
			func(ctx SpecContext) {
				// The flow sits on lines that f spans in the module's own text.
				sources := map[string]string{
					"lib.m": "\n\n\nexport func f() i64 {\n\n\n\n\n    return 1\n}",
				}
				server = MustSucceed(lsp.New(lsp.Config{NewRoot: func() *symbol.Symbol {
					return NewModuleRoot(sources)
				}}))
				server.SetClient(&MockClient{})
				content := "import lib.m\n\n\n\n\ninterval(period=100ms) -> m.f()"
				OpenArcDocument(server, ctx, uri, content)
				Expect(Definition(server, ctx, uri, 5, 28)).To(BeNil()) // m.|f
				locations := Definition(server, ctx, uri, 5, 26)        // |m.f
				Expect(locations).To(HaveLen(1))
				Expect(locations[0].Range.Start.Line).To(Equal(uint32(0)))
			},
		)

		It(
			"should give the range of a module name that is a keyword",
			func(ctx SpecContext) {
				sources := map[string]string{
					"authority": "export func f() i64 {\n    return 1\n}",
				}
				server = MustSucceed(lsp.New(lsp.Config{NewRoot: func() *symbol.Symbol {
					return NewModuleRoot(sources)
				}}))
				server.SetClient(&MockClient{})
				content := "import authority\n\ninterval(period=100ms) -> authority.f()"
				OpenArcDocument(server, ctx, uri, content)
				locations := Definition(server, ctx, uri, 2, 27) // a|uthority.f
				Expect(locations).To(HaveLen(1))
				Expect(locations[0].Range.Start.Line).To(Equal(uint32(0)))
				Expect(locations[0].Range.Start.Character).To(Equal(uint32(7)))
				Expect(locations[0].Range.End.Character).To(Equal(uint32(16)))
			},
		)

		Context("With a ModuleURI", func() {
			const (
				module = `export func f() i64 {
    return 1
}
export stage hold {}
export sequence fill {
    stage open {}
}
`
				content = `import lib.m
import time
time.interval(period=100ms) => m.hold
time.interval(period=100ms) => m.fill
time.interval(period=100ms) -> m.f()
`
			)
			var client *MockClient
			BeforeEach(func() {
				server, uri, client = SetupTestServerWithClient(lsp.Config{
					NewRoot: func() *symbol.Symbol {
						return NewModuleRoot(map[string]string{"lib.m": module})
					},
					ModuleURI: newModuleURI(nil),
				})
			})

			It("should publish no diagnostic", func(ctx SpecContext) {
				OpenArcDocument(server, ctx, uri, content)
				Expect(client.Diagnostics()).To(BeEmpty())
			})

			DescribeTable("should go to the declaration in the text of the module",
				func(
					ctx SpecContext,
					content string,
					line, char, wantLine, wantChar, length uint32,
				) {
					OpenArcDocument(server, ctx, uri, content)
					Expect(Definition(server, ctx, uri, line, char)).
						To(Equal([]protocol.Location{{
							URI: "arc://module/lib.m",
							Range: protocol.Range{
								Start: protocol.Position{
									Line: wantLine, Character: wantChar,
								},
								End: protocol.Position{
									Line: wantLine, Character: wantChar + length,
								},
							},
						}}))
				},
				Entry("of a function", content,
					uint32(4), uint32(33), uint32(0), uint32(12), uint32(1)),
				Entry("of a stage", content,
					uint32(2), uint32(34), uint32(3), uint32(13), uint32(4)),
				Entry("of a sequence", content,
					uint32(3), uint32(34), uint32(4), uint32(16), uint32(4)),
				Entry("through an alias",
					"import lib.m as lm\nimport time\n"+
						"time.interval(period=100ms) -> lm.f()\n",
					uint32(2), uint32(34), uint32(0), uint32(12), uint32(1)),
			)

			DescribeTable("should go to the start of the module from its import",
				func(ctx SpecContext, content string, line, char uint32) {
					OpenArcDocument(server, ctx, uri, content)
					Expect(Definition(server, ctx, uri, line, char)).
						To(Equal([]protocol.Location{{URI: "arc://module/lib.m"}}))
				},
				Entry("on the first segment", "import lib.m\n", uint32(0), uint32(8)),
				Entry("on the last segment", "import lib.m\n", uint32(0), uint32(11)),
				Entry("in a block",
					"import (\n    time\n    lib.m\n)\n", uint32(2), uint32(5)),
				Entry("on the path before an alias",
					"import lib.m as lm\n", uint32(0), uint32(9)),
				Entry("on the alias", "import lib.m as lm\n", uint32(0), uint32(17)),
			)

			DescribeTable("should not leave the document from an import",
				func(ctx SpecContext, content string, char uint32) {
					OpenArcDocument(server, ctx, uri, content)
					for _, l := range Definition(server, ctx, uri, 0, char) {
						Expect(l.URI).To(Equal(uri))
					}
				},
				Entry("of the standard library", "import math\n", uint32(8)),
				Entry("of a module that does not exist", "import nope\n", uint32(8)),
				Entry("on the keyword", "import lib.m\n", uint32(2)),
			)

			It("should go to the import for the name of the module", func(
				ctx SpecContext,
			) {
				OpenArcDocument(server, ctx, uri, content)
				locations := Definition(server, ctx, uri, 4, 31)
				Expect(locations).To(HaveLen(1))
				Expect(locations[0].URI).To(Equal(uri))
				Expect(locations[0].Range.Start.Line).To(Equal(uint32(0)))
			})

			It("should give no location for a member of the standard library", func(
				ctx SpecContext,
			) {
				OpenArcDocument(server, ctx, uri,
					"import math\n\nfunc g() {x f64} f64 {\n    return math.abs(x)\n}")
				Expect(Definition(server, ctx, uri, 3, 17)).To(BeNil())
			})

			It("should not rename a name from the module", func(ctx SpecContext) {
				OpenArcDocument(server, ctx, uri, content)
				Expect(server.PrepareRename(ctx, &protocol.PrepareRenameParams{
					TextDocument: protocol.TextDocumentIdentifier{URI: uri},
					Position:     protocol.Position{Line: 4, Character: 33},
				})).To(BeNil())
			})
		})

		Context("With a struct of a module", func() {
			const (
				module = `export struct tank {
    limit f32,
    low f32,
}
export tank_a := tank{limit = 300, low = 10}
`
				content = `import lib.m
func over(t m.tank) f32 {
    return t.limit
}
local := m.tank{limit = 5, low = 1}
func a() f32 {
    return local.low
}
func b() f32 {
    return m.tank_a.low
}
`
			)
			newRoot := func() *symbol.Symbol {
				return NewModuleRoot(map[string]string{"lib.m": module})
			}

			Context("With a ModuleURI", func() {
				var client *MockClient
				BeforeEach(func(ctx SpecContext) {
					server, uri, client = SetupTestServerWithClient(lsp.Config{
						NewRoot: newRoot, ModuleURI: newModuleURI(nil),
					})
					OpenArcDocument(server, ctx, uri, content)
				})

				It("should publish no diagnostic", func() {
					Expect(client.Diagnostics()).To(BeEmpty())
				})

				DescribeTable("should go to the field in the text of the module",
					func(ctx SpecContext, line, char, wantLine, length uint32) {
						Expect(Definition(server, ctx, uri, line, char)).
							To(Equal([]protocol.Location{{
								URI: "arc://module/lib.m",
								Range: protocol.Range{
									Start: protocol.Position{
										Line: wantLine, Character: 4,
									},
									End: protocol.Position{
										Line: wantLine, Character: 4 + length,
									},
								},
							}}))
					},
					Entry("from a field name in a struct value",
						uint32(4), uint32(17), uint32(1), uint32(5)),
					Entry("from a field of a struct parameter",
						uint32(2), uint32(14), uint32(1), uint32(5)),
					Entry("from a field of a struct variable",
						uint32(6), uint32(18), uint32(2), uint32(3)),
					Entry("from a field of a variable that the module exports",
						uint32(9), uint32(21), uint32(2), uint32(3)),
				)
			})

			DescribeTable("should give no location for a field with no ModuleURI",
				func(ctx SpecContext, line, char uint32) {
					server, uri = SetupTestServer(lsp.Config{NewRoot: newRoot})
					OpenArcDocument(server, ctx, uri, content)
					Expect(Definition(server, ctx, uri, line, char)).To(BeEmpty())
				},
				Entry("from a field name in a struct value", uint32(4), uint32(17)),
				Entry("from a field of a struct variable", uint32(6), uint32(18)),
			)

			It("should return the error of the ModuleURI for a field", func(
				ctx SpecContext,
			) {
				errNoModule := errors.New("no module")
				server, uri = SetupTestServer(lsp.Config{
					NewRoot: newRoot, ModuleURI: newModuleURI(errNoModule),
				})
				OpenArcDocument(server, ctx, uri, content)
				Expect(server.Definition(ctx, &protocol.DefinitionParams{
					TextDocument: protocol.TextDocumentIdentifier{URI: uri},
					Position:     protocol.Position{Line: 6, Character: 18},
				})).Error().To(MatchError(errNoModule))
			})
		})

		It("should return the error of the ModuleURI", func(ctx SpecContext) {
			errNoModule := errors.New("no module")
			server, uri = SetupTestServer(lsp.Config{
				NewRoot: func() *symbol.Symbol {
					return NewModuleRoot(map[string]string{
						"lib.m": "export func f() i64 {\n    return 1\n}",
					})
				},
				ModuleURI: newModuleURI(errNoModule),
			})
			OpenArcDocument(server, ctx, uri,
				"import lib.m\ninterval(period=100ms) -> m.f()")
			Expect(server.Definition(ctx, &protocol.DefinitionParams{
				TextDocument: protocol.TextDocumentIdentifier{URI: uri},
				Position:     protocol.Position{Line: 1, Character: 28},
			})).Error().To(MatchError(errNoModule))
		})
	})
})
