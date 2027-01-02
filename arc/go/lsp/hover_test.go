// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package lsp_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/lsp"
	. "github.com/synnaxlabs/arc/lsp/testutil"
	"github.com/synnaxlabs/arc/symbol"
	. "github.com/synnaxlabs/arc/symbol/testutil"
	"github.com/synnaxlabs/arc/types"
	. "github.com/synnaxlabs/x/lsp/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
)

var _ = Describe("Hover", func() {
	var (
		server *lsp.Server
		uri    uri.URI
	)

	BeforeEach(func() {
		server, uri = SetupTestServer()
	})

	It(
		"Should hover a call of a built-in func that a channel shares a name with",
		func(ctx SpecContext) {
			server, uri = SetupTestServer(lsp.Config{
				NewRoot: func() *symbol.Symbol {
					return NewRoot(StaticResolver{{
						Name: "len",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.I64()),
						ID:   44,
					}})
				},
			})
			OpenArcDocument(server, ctx, uri, "func test() {s str} i64 {\n"+
				"    return len(s)\n"+
				"}")
			hover := Hover(server, ctx, uri, 1, 11)
			Expect(hover).ToNot(BeNil())
			Expect(HoverContents(hover)).To(SatisfyAll(
				HavePrefix("#### len\n##### Function"),
				ContainSubstring("func len(input unknown) i64"),
				Not(ContainSubstring("chan")),
			))
		},
	)

	DescribeTable(
		"keyword hover",
		func(ctx SpecContext, content string, char uint32, expectedTitle, expectedSubstring string) {
			OpenArcDocument(server, ctx, uri, content)
			hover := Hover(server, ctx, uri, 0, char)
			Expect(hover).ToNot(BeNil())
			Expect(HoverContents(hover)).To(ContainSubstring("#### " + expectedTitle))
			if expectedSubstring != "" {
				Expect(HoverContents(hover)).To(ContainSubstring(expectedSubstring))
			}
		},
		Entry(
			"func",
			"func add() {x i32, y i32} i32 {\n    return x + y\n}",
			uint32(2),
			"func",
			"Declares a function",
		),
		Entry(
			"stage",
			"sequence main() { stage first {} }",
			uint32(18),
			"stage",
			"within a sequence",
		),
		Entry("if", "if x > 10 { return 1 }", uint32(1), "if", "Conditional"),
		Entry("return", "return 42", uint32(3), "return", ""),
		Entry(
			"sequence",
			"sequence main() { stage first {} }",
			uint32(4),
			"sequence",
			"state machine",
		),
		Entry(
			"authority",
			"authority 200",
			uint32(4),
			"authority",
			"control authority",
		),
	)

	It("Should show nothing for a unit with the name of a function", func(
		ctx SpecContext,
	) {
		OpenArcDocument(server, ctx, uri, "x f64 min := 3")
		Expect(Hover(server, ctx, uri, 0, 7)).To(BeNil())
	})

	DescribeTable("type hover with range",
		func(ctx SpecContext, content string, char uint32, expectedType string) {
			OpenArcDocument(server, ctx, uri, content)
			hover := Hover(server, ctx, uri, 0, char)
			Expect(hover).ToNot(BeNil())
			Expect(HoverContents(hover)).To(ContainSubstring("#### " + expectedType))
			Expect(HoverContents(hover)).To(ContainSubstring("Range:"))
		},
		Entry("i8", "x i8 := 127", uint32(2), "i8"),
		Entry("i16", "y i16 := 32767", uint32(2), "i16"),
		Entry("i32", "z i32 := 2147483647", uint32(2), "i32"),
		Entry("i64", "a i64 := 9223372036854775807", uint32(2), "i64"),
		Entry("u8", "b u8 := 255", uint32(2), "u8"),
		Entry("u16", "c u16 := 65535", uint32(2), "u16"),
		Entry("u32", "d u32 := 4294967295", uint32(2), "u32"),
		Entry("u64", "e u64 := 18446744073709551615", uint32(2), "u64"),
	)

	DescribeTable(
		"type hover",
		func(ctx SpecContext, content string, line, char uint32, expectedType, expectedSubstring string) {
			OpenArcDocument(server, ctx, uri, content)
			hover := Hover(server, ctx, uri, line, char)
			Expect(hover).ToNot(BeNil())
			Expect(HoverContents(hover)).To(ContainSubstring("#### " + expectedType))
			Expect(HoverContents(hover)).To(ContainSubstring(expectedSubstring))
		},
		Entry(
			"f32",
			"x f32 := 3.14",
			uint32(0),
			uint32(2),
			"f32",
			"32-bit floating point",
		),
		Entry(
			"f64",
			"x f32 := 3.14\ny f64 := 2.71828",
			uint32(1),
			uint32(2),
			"f64",
			"64-bit floating point",
		),
		Entry(
			"str",
			"s str := \"tank\"",
			uint32(0),
			uint32(2),
			"str",
			"UTF-8",
		),
		Entry(
			"series",
			"data series f64 := [1.0, 2.0, 3.0]",
			uint32(0),
			uint32(7),
			"series",
			"Homogeneous array",
		),
		Entry(
			"chan",
			"ch chan f64",
			uint32(0),
			uint32(4),
			"chan",
			"Bidirectional channel",
		),
	)

	Describe("Built-in Functions", func() {
		It("should provide hover for 'len' function", func(ctx SpecContext) {
			content := "length := len(data)"
			OpenArcDocument(server, ctx, uri, content)

			hover := MustSucceed(server.Hover(ctx, &protocol.HoverParams{
				TextDocument: protocol.TextDocumentIdentifier{
					URI: uri,
				},
				Position: protocol.Position{Line: 0, Character: 11},
			}))

			Expect(hover).ToNot(BeNil())
			Expect(HoverContents(hover)).To(ContainSubstring("#### len"))
			Expect(HoverContents(hover)).To(ContainSubstring("length of a series"))
		})

		It("should provide hover for 'set_authority' function", func(ctx SpecContext) {
			content := "set_authority(value=255)"
			OpenArcDocument(server, ctx, uri, content)

			hover := MustSucceed(server.Hover(ctx, &protocol.HoverParams{
				TextDocument: protocol.TextDocumentIdentifier{URI: uri},
				Position:     protocol.Position{Line: 0, Character: 5},
			}))

			Expect(hover).ToNot(BeNil())
			Expect(HoverContents(hover)).To(ContainSubstring("#### set_authority"))
			Expect(HoverContents(hover)).To(ContainSubstring("control.set_authority"))
		})

		It(
			"should provide hover for 'control.set_authority' function",
			func(ctx SpecContext) {
				content := "import control\n\ntrig -> control.set_authority(value=255)"
				OpenArcDocument(server, ctx, uri, content)

				hover := MustSucceed(server.Hover(ctx, &protocol.HoverParams{
					TextDocument: protocol.TextDocumentIdentifier{
						URI: uri,
					},
					Position: protocol.Position{
						Line:      2,
						Character: 20,
					},
				}))

				Expect(hover).ToNot(BeNil())
				Expect(
					HoverContents(hover),
				).To(ContainSubstring("#### control.set_authority"))
				Expect(HoverContents(hover)).To(ContainSubstring("control authority"))
			},
		)

		It("should provide hover for 'math.is_nan'", func(ctx SpecContext) {
			content := "import math\n\nfunc f() {x f64} bool {\n    return math.is_nan(x)\n}"
			OpenArcDocument(server, ctx, uri, content)

			hover := MustSucceed(server.Hover(ctx, &protocol.HoverParams{
				TextDocument: protocol.TextDocumentIdentifier{URI: uri},
				Position:     protocol.Position{Line: 3, Character: 18},
			}))

			Expect(hover).ToNot(BeNil())
			Expect(HoverContents(hover)).To(ContainSubstring("#### math.is_nan"))
			Expect(
				HoverContents(hover),
			).To(ContainSubstring("true if a float value is NaN"))
		})

		It("should provide hover for 'math.abs'", func(ctx SpecContext) {
			content := "import math\n\nfunc f() {x f64} f64 {\n    return math.abs(x)\n}"
			OpenArcDocument(server, ctx, uri, content)

			hover := MustSucceed(server.Hover(ctx, &protocol.HoverParams{
				TextDocument: protocol.TextDocumentIdentifier{URI: uri},
				Position:     protocol.Position{Line: 3, Character: 18},
			}))

			Expect(hover).ToNot(BeNil())
			Expect(HoverContents(hover)).To(ContainSubstring("#### math.abs"))
			Expect(
				HoverContents(hover),
			).To(ContainSubstring("absolute value of a number"))
		})

		It("should provide hover for the 'math.inf' constant", func(ctx SpecContext) {
			content := "import math\n\nfunc f() {x f64} bool {\n    return x < math.inf\n}"
			OpenArcDocument(server, ctx, uri, content)

			hover := MustSucceed(server.Hover(ctx, &protocol.HoverParams{
				TextDocument: protocol.TextDocumentIdentifier{URI: uri},
				Position:     protocol.Position{Line: 3, Character: 22},
			}))

			Expect(hover).ToNot(BeNil())
			Expect(HoverContents(hover)).To(ContainSubstring("#### math.inf"))
			Expect(HoverContents(hover)).To(ContainSubstring("Constant"))
			Expect(HoverContents(hover)).To(ContainSubstring("positive infinity"))
		})

		It("should provide hover for 'math.avg' function", func(ctx SpecContext) {
			content := "import math\n\nsensor -> math.avg() -> output"
			OpenArcDocument(server, ctx, uri, content)

			hover := MustSucceed(server.Hover(ctx, &protocol.HoverParams{
				TextDocument: protocol.TextDocumentIdentifier{URI: uri},
				Position:     protocol.Position{Line: 2, Character: 16},
			}))

			Expect(hover).ToNot(BeNil())
			Expect(HoverContents(hover)).To(ContainSubstring("#### math.avg"))
			Expect(HoverContents(hover)).To(
				ContainSubstring(
					"func avg(duration i64 ns, count i64, reset bool) {input numeric} numeric",
				),
			)
			Expect(HoverContents(hover)).To(ContainSubstring("running average"))
		})

		It("should provide hover for 'select' function", func(ctx SpecContext) {
			content := "flag -> select() -> output"
			OpenArcDocument(server, ctx, uri, content)

			hover := MustSucceed(server.Hover(ctx, &protocol.HoverParams{
				TextDocument: protocol.TextDocumentIdentifier{URI: uri},
				Position:     protocol.Position{Line: 0, Character: 11},
			}))

			Expect(hover).ToNot(BeNil())
			Expect(HoverContents(hover)).To(ContainSubstring("#### select"))
			Expect(HoverContents(hover)).To(
				ContainSubstring("Routes each boolean input"),
			)
		})

		It("should provide hover for 'stable.for' function", func(ctx SpecContext) {
			content := "import stable\n\nsensor -> stable.for(duration=5s) -> output"
			OpenArcDocument(server, ctx, uri, content)

			hover := MustSucceed(server.Hover(ctx, &protocol.HoverParams{
				TextDocument: protocol.TextDocumentIdentifier{URI: uri},
				Position:     protocol.Position{Line: 2, Character: 18},
			}))

			Expect(hover).ToNot(BeNil())
			Expect(HoverContents(hover)).To(ContainSubstring("#### stable.for"))
			Expect(HoverContents(hover)).To(ContainSubstring("stays stable"))
		})

		It("should provide hover for 'time.now' function", func(ctx SpecContext) {
			content := "import time\n\nfunc test() i64 {\n    return time.now()\n}"
			OpenArcDocument(server, ctx, uri, content)

			hover := MustSucceed(server.Hover(ctx, &protocol.HoverParams{
				TextDocument: protocol.TextDocumentIdentifier{
					URI: uri,
				},
				Position: protocol.Position{Line: 3, Character: 17},
			}))

			Expect(hover).ToNot(BeNil())
			Expect(HoverContents(hover)).To(ContainSubstring("#### time.now"))
			Expect(HoverContents(hover)).To(ContainSubstring("current timestamp"))
		})

		It(
			"should provide deprecation hover for bare 'now' function",
			func(ctx SpecContext) {
				content := "t := now()"
				OpenArcDocument(server, ctx, uri, content)

				hover := MustSucceed(server.Hover(ctx, &protocol.HoverParams{
					TextDocument: protocol.TextDocumentIdentifier{
						URI: uri,
					},
					Position: protocol.Position{Line: 0, Character: 6},
				}))

				Expect(hover).ToNot(BeNil())
				Expect(HoverContents(hover)).To(ContainSubstring("deprecated"))
				Expect(HoverContents(hover)).To(ContainSubstring("time.now"))
			},
		)

		It("should provide hover for 'time.interval' function", func(ctx SpecContext) {
			content := "import time\n\ntime.interval(period=100ms) -> output"
			OpenArcDocument(server, ctx, uri, content)

			hover := MustSucceed(server.Hover(ctx, &protocol.HoverParams{
				TextDocument: protocol.TextDocumentIdentifier{
					URI: uri,
				},
				Position: protocol.Position{
					Line:      2,
					Character: 7,
				},
			}))

			Expect(hover).ToNot(BeNil())
			Expect(HoverContents(hover)).To(ContainSubstring("#### time.interval"))
			Expect(HoverContents(hover)).To(ContainSubstring("Fires repeatedly"))
		})

		It(
			"should provide deprecation hover for bare 'interval' function",
			func(ctx SpecContext) {
				content := "interval(period=100ms)"
				OpenArcDocument(server, ctx, uri, content)

				hover := MustSucceed(server.Hover(ctx, &protocol.HoverParams{
					TextDocument: protocol.TextDocumentIdentifier{
						URI: uri,
					},
					Position: protocol.Position{
						Line:      0,
						Character: 2,
					},
				}))

				Expect(hover).ToNot(BeNil())
				Expect(HoverContents(hover)).To(ContainSubstring("deprecated"))
				Expect(HoverContents(hover)).To(ContainSubstring("time.interval"))
			},
		)

		It("should provide hover for 'time.wait' function", func(ctx SpecContext) {
			content := "import time\n\ntime.wait(duration=500ms) -> output"
			OpenArcDocument(server, ctx, uri, content)

			hover := MustSucceed(server.Hover(ctx, &protocol.HoverParams{
				TextDocument: protocol.TextDocumentIdentifier{
					URI: uri,
				},
				Position: protocol.Position{
					Line:      2,
					Character: 7,
				},
			}))

			Expect(hover).ToNot(BeNil())
			Expect(HoverContents(hover)).To(ContainSubstring("#### time.wait"))
			Expect(HoverContents(hover)).To(ContainSubstring("Fires once"))
		})

		It(
			"should provide deprecation hover for bare 'wait' function",
			func(ctx SpecContext) {
				content := "wait(duration=500ms)"
				OpenArcDocument(server, ctx, uri, content)

				hover := MustSucceed(server.Hover(ctx, &protocol.HoverParams{
					TextDocument: protocol.TextDocumentIdentifier{
						URI: uri,
					},
					Position: protocol.Position{Line: 0, Character: 2},
				}))

				Expect(hover).ToNot(BeNil())
				Expect(HoverContents(hover)).To(ContainSubstring("deprecated"))
				Expect(HoverContents(hover)).To(ContainSubstring("time.wait"))
			},
		)
	})

	Describe("User-Defined Symbols", func() {
		It("should provide hover for user-defined functions", func(ctx SpecContext) {
			content := `func add() {x i32, y i32} i32 {
    return x + y
}

func main() {
    result := add(1, 2)
}`
			OpenArcDocument(server, ctx, uri, content)

			// Hover over 'add' in the function call
			hover := MustSucceed(server.Hover(ctx, &protocol.HoverParams{
				TextDocument: protocol.TextDocumentIdentifier{
					URI: uri,
				},
				Position: protocol.Position{
					Line:      5,
					Character: 15,
				},
			}))

			Expect(hover).ToNot(BeNil())
			Expect(HoverContents(hover)).To(ContainSubstring("#### add"))
			Expect(HoverContents(hover)).To(ContainSubstring("func add"))
			Expect(HoverContents(hover)).To(ContainSubstring("x i32"))
			Expect(HoverContents(hover)).To(ContainSubstring("y i32"))
			Expect(HoverContents(hover)).To(ContainSubstring("i32"))
		})

		It("should provide hover for user-defined functions", func(ctx SpecContext) {
			content := `func max() {value f32} f32 {
    max_val $= value
    if (value > max_val) {
        max_val = value
    }
    return max_val
}`
			OpenArcDocument(server, ctx, uri, content)

			// Hover over 'max' in the function declaration
			hover := MustSucceed(server.Hover(ctx, &protocol.HoverParams{
				TextDocument: protocol.TextDocumentIdentifier{
					URI: uri,
				},
				Position: protocol.Position{Line: 0, Character: 6},
			}))

			Expect(hover).ToNot(BeNil())
			Expect(HoverContents(hover)).To(ContainSubstring("#### max"))
			Expect(HoverContents(hover)).To(
				ContainSubstring("func max() {value f32} f32"),
			)
		})

		It("should provide hover for stages with input", func(ctx SpecContext) {
			content := `func threshold(
    limit f64
) {value f64} u8 {
    if (value > limit) {
        return u8(1)
    }
    return u8(0)
}`
			OpenArcDocument(server, ctx, uri, content)

			// Hover over 'threshold' in the function declaration
			hover := MustSucceed(server.Hover(ctx, &protocol.HoverParams{
				TextDocument: protocol.TextDocumentIdentifier{
					URI: uri,
				},
				Position: protocol.Position{
					Line:      0,
					Character: 8,
				},
			}))

			Expect(hover).ToNot(BeNil())
			Expect(HoverContents(hover)).To(ContainSubstring("#### threshold"))
			Expect(HoverContents(hover)).To(
				ContainSubstring("func threshold(limit f64) {value f64} u8"),
			)
		})

		It("should provide hover for variables", func(ctx SpecContext) {
			content := `func test() {
    x i32 := 42
    y := x + 10
}
`
			OpenArcDocument(server, ctx, uri, content)

			// Hover over 'x' in the expression
			hover := MustSucceed(server.Hover(ctx, &protocol.HoverParams{
				TextDocument: protocol.TextDocumentIdentifier{
					URI: uri,
				},
				Position: protocol.Position{Line: 2, Character: 9},
			}))

			Expect(hover).ToNot(BeNil())
			Expect(HoverContents(hover)).To(ContainSubstring("#### x"))
			Expect(HoverContents(hover)).To(ContainSubstring("Variable"))
			Expect(HoverContents(hover)).To(ContainSubstring("i32"))
		})

		It("should provide hover for stateful variables", func(ctx SpecContext) {
			content := `func counter() u32 {
    count u32 $= 0
    count = count + 1
    return count
}
`
			OpenArcDocument(server, ctx, uri, content)

			// Hover over 'count' on line 2
			hover := MustSucceed(server.Hover(ctx, &protocol.HoverParams{
				TextDocument: protocol.TextDocumentIdentifier{
					URI: uri,
				},
				Position: protocol.Position{
					Line:      2,
					Character: 5,
				},
			}))

			Expect(hover).ToNot(BeNil())
			Expect(HoverContents(hover)).To(ContainSubstring("#### count"))
			Expect(HoverContents(hover)).To(ContainSubstring("Stateful Variable"))
			Expect(
				HoverContents(hover),
			).To(ContainSubstring("Persists across executions"))
		})

		It(
			"should provide hover for a channel read/write alias",
			func(ctx SpecContext) {
				server, uri = SetupTestServer(lsp.Config{
					NewRoot: func() *symbol.Symbol {
						return NewRoot(nil, symbol.Symbol{
							Name: "sensorData", Type: types.Chan(types.F64()),
							Kind: symbol.KindChannel,
						})
					},
				})
				OpenArcDocument(server, ctx, uri, "cpu := sensorData\n")

				hover := MustSucceed(server.Hover(ctx, &protocol.HoverParams{
					TextDocument: protocol.TextDocumentIdentifier{
						URI: uri,
					},
					Position: protocol.Position{Line: 0, Character: 1},
				}))

				Expect(hover).ToNot(BeNil())
				Expect(HoverContents(hover)).To(ContainSubstring("#### cpu"))
				Expect(HoverContents(hover)).To(ContainSubstring("chan read/write f64"))
			},
		)

		It("should provide hover for a reactive variable", func(ctx SpecContext) {
			server, uri = SetupTestServer(lsp.Config{
				NewRoot: func() *symbol.Symbol {
					return NewRoot(nil, symbol.Symbol{
						Name: "sensorData", Type: types.Chan(types.F64()),
						Kind: symbol.KindChannel,
					})
				},
			})
			OpenArcDocument(server, ctx, uri, "rate := sensorData + 1.0\n")

			hover := MustSucceed(server.Hover(ctx, &protocol.HoverParams{
				TextDocument: protocol.TextDocumentIdentifier{
					URI: uri,
				},
				Position: protocol.Position{Line: 0, Character: 1},
			}))

			Expect(hover).ToNot(BeNil())
			Expect(HoverContents(hover)).To(ContainSubstring("#### rate"))
			Expect(HoverContents(hover)).To(ContainSubstring("chan read f64"))
		})

		It("should provide hover for function parameters", func(ctx SpecContext) {
			content := `func multiply() {x f64, y f64} f64 {
    return x * y
}
`
			OpenArcDocument(server, ctx, uri, content)

			// Hover over 'x' parameter in function body
			hover := MustSucceed(server.Hover(ctx, &protocol.HoverParams{
				TextDocument: protocol.TextDocumentIdentifier{
					URI: uri,
				},
				Position: protocol.Position{Line: 1, Character: 11},
			}))

			Expect(hover).ToNot(BeNil())
			Expect(HoverContents(hover)).To(ContainSubstring("#### x"))
			Expect(HoverContents(hover)).To(ContainSubstring("Input Parameter"))
			Expect(HoverContents(hover)).To(ContainSubstring("f64"))
		})

		It("should provide hover for sequence declarations", func(ctx SpecContext) {
			content := `sequence main() {
    stage first {}
    stage second {}
}`
			OpenArcDocument(server, ctx, uri, content)

			// Hover over 'main' sequence name
			hover := MustSucceed(server.Hover(ctx, &protocol.HoverParams{
				TextDocument: protocol.TextDocumentIdentifier{
					URI: uri,
				},
				Position: protocol.Position{
					Line:      0,
					Character: 10,
				},
			}))

			Expect(hover).ToNot(BeNil())
			Expect(HoverContents(hover)).To(ContainSubstring("#### main"))
			Expect(HoverContents(hover)).To(ContainSubstring("Sequence"))
			Expect(HoverContents(hover)).To(ContainSubstring("first"))
			Expect(HoverContents(hover)).To(ContainSubstring("second"))
		})

		It(
			"should provide hover for stage declarations within sequence",
			func(ctx SpecContext) {
				content := `sequence main() {
    stage first {}
}`
				OpenArcDocument(server, ctx, uri, content)

				hover := MustSucceed(server.Hover(ctx, &protocol.HoverParams{
					TextDocument: protocol.TextDocumentIdentifier{URI: uri},
					Position:     protocol.Position{Line: 1, Character: 11},
				}))

				Expect(hover).ToNot(BeNil())
				Expect(HoverContents(hover)).To(ContainSubstring("#### first"))
				Expect(HoverContents(hover)).To(ContainSubstring("Stage"))
			},
		)

		It("should include single-line doc comment in hover", func(ctx SpecContext) {
			content := `// Adds two numbers together
func add() {x i32, y i32} i32 {
    return x + y
}`
			OpenArcDocument(server, ctx, uri, content)

			hover := MustSucceed(server.Hover(ctx, &protocol.HoverParams{
				TextDocument: protocol.TextDocumentIdentifier{URI: uri},
				Position:     protocol.Position{Line: 1, Character: 6},
			}))

			Expect(hover).ToNot(BeNil())
			Expect(HoverContents(hover)).To(ContainSubstring("#### add"))
			Expect(
				HoverContents(hover),
			).To(ContainSubstring("Adds two numbers together"))
		})

		It("should include multi-line doc comment in hover", func(ctx SpecContext) {
			content := `/* Computes the maximum of two values */
func max() {a i32, b i32} i32 {
    if a > b { return a }
    return b
}`
			OpenArcDocument(server, ctx, uri, content)

			hover := MustSucceed(server.Hover(ctx, &protocol.HoverParams{
				TextDocument: protocol.TextDocumentIdentifier{URI: uri},
				Position:     protocol.Position{Line: 1, Character: 6},
			}))

			Expect(hover).ToNot(BeNil())
			Expect(HoverContents(hover)).To(ContainSubstring("#### max"))
			Expect(
				HoverContents(hover),
			).To(ContainSubstring("Computes the maximum of two values"))
		})

		It(
			"should include multiple consecutive single-line comments in hover",
			func(ctx SpecContext) {
				content := `// Threshold function
// Returns 1 if value exceeds limit, 0 otherwise
func threshold() {value f64} u8 {
    return u8(0)
}`
				OpenArcDocument(server, ctx, uri, content)

				hover := MustSucceed(server.Hover(ctx, &protocol.HoverParams{
					TextDocument: protocol.TextDocumentIdentifier{URI: uri},
					Position:     protocol.Position{Line: 2, Character: 6},
				}))

				Expect(hover).ToNot(BeNil())
				Expect(HoverContents(hover)).To(ContainSubstring("Threshold function"))
				Expect(
					HoverContents(hover),
				).To(ContainSubstring("Returns 1 if value exceeds limit"))
			},
		)

		It(
			"should not include comment separated by code from symbol",
			func(ctx SpecContext) {
				content := `// Comment for helper
func helper() i32 {
    return 0
}

func add() {a i32, b i32} i32 {
    return a + b
}`
				OpenArcDocument(server, ctx, uri, content)

				hover := MustSucceed(server.Hover(ctx, &protocol.HoverParams{
					TextDocument: protocol.TextDocumentIdentifier{URI: uri},
					Position:     protocol.Position{Line: 5, Character: 6},
				}))

				Expect(hover).ToNot(BeNil())
				Expect(HoverContents(hover)).To(ContainSubstring("#### add"))
				Expect(
					HoverContents(hover),
				).ToNot(ContainSubstring("Comment for helper"))
			},
		)

		It(
			"should not include a comment that ends the line of code above the symbol",
			func(ctx SpecContext) {
				content := `limit := 10 // Upper bound for the check
func add() {a i32, b i32} i32 {
    return a + b
}`
				OpenArcDocument(server, ctx, uri, content)

				hover := MustSucceed(server.Hover(ctx, &protocol.HoverParams{
					TextDocument: protocol.TextDocumentIdentifier{URI: uri},
					Position:     protocol.Position{Line: 1, Character: 6},
				}))

				Expect(hover).ToNot(BeNil())
				Expect(HoverContents(hover)).To(ContainSubstring("#### add"))
				Expect(
					HoverContents(hover),
				).ToNot(ContainSubstring("Upper bound"))
			},
		)

		It(
			"should not include a comment that follows another comment on a line of code",
			func(ctx SpecContext) {
				content := `limit := 10 /* i32 */ // Upper bound for the check
func add() {a i32, b i32} i32 {
    return a + b
}`
				OpenArcDocument(server, ctx, uri, content)

				hover := MustSucceed(server.Hover(ctx, &protocol.HoverParams{
					TextDocument: protocol.TextDocumentIdentifier{URI: uri},
					Position:     protocol.Position{Line: 1, Character: 6},
				}))

				Expect(hover).ToNot(BeNil())
				Expect(HoverContents(hover)).To(ContainSubstring("#### add"))
				Expect(
					HoverContents(hover),
				).ToNot(ContainSubstring("Upper bound"))
			},
		)

		It(
			"should include a doc comment on its own line below a trailing comment",
			func(ctx SpecContext) {
				content := `limit := 10 // Upper bound for the check
// Adds two numbers
func add() {a i32, b i32} i32 {
    return a + b
}`
				OpenArcDocument(server, ctx, uri, content)

				hover := MustSucceed(server.Hover(ctx, &protocol.HoverParams{
					TextDocument: protocol.TextDocumentIdentifier{URI: uri},
					Position:     protocol.Position{Line: 2, Character: 6},
				}))

				Expect(hover).ToNot(BeNil())
				Expect(HoverContents(hover)).To(ContainSubstring("Adds two numbers"))
				Expect(
					HoverContents(hover),
				).ToNot(ContainSubstring("Upper bound"))
			},
		)

		DescribeTable(
			"should not include the doc comment above a symbol that code comes before",
			func(ctx SpecContext, content string, line, char uint32, title string) {
				OpenArcDocument(server, ctx, uri, content)
				hover := Hover(server, ctx, uri, line, char)
				Expect(hover).ToNot(BeNil())
				Expect(HoverContents(hover)).To(SatisfyAll(
					ContainSubstring(title),
					Not(ContainSubstring("Adds two numbers")),
				))
			},
			Entry(
				"a parameter of a function",
				"// Adds two numbers\nfunc add() {x i32, y i32} i32 {\n"+
					"    return x + y\n}",
				uint32(1), uint32(13), "#### x",
			),
			Entry(
				"a variable on the line of its function",
				"// Adds two numbers\nfunc add() i64 { x := 1\n    return x\n}",
				uint32(1), uint32(17), "#### x",
			),
		)
	})

	DescribeTable("kind label hover",
		func(
			ctx SpecContext,
			content string,
			line, char uint32,
			expectedTitle, expectedKind string,
		) {
			OpenArcDocument(server, ctx, uri, content)
			hover := Hover(server, ctx, uri, line, char)
			Expect(hover).ToNot(BeNil())
			Expect(HoverContents(hover)).To(ContainSubstring("#### " + expectedTitle))
			Expect(HoverContents(hover)).To(ContainSubstring(expectedKind))
		},
		Entry("function",
			"func foo() i32 { return 0 }\n",
			uint32(0), uint32(5),
			"foo", "Node"),
		Entry("variable",
			"func test() {\n    x i32 := 42\n    y := x + 10\n}\n",
			uint32(2), uint32(9),
			"x", "Variable"),
		Entry(
			"stateful variable",
			"func counter() u32 {\n    count u32 $= 0\n    count = count + 1\n    return count\n}\n",
			uint32(2),
			uint32(5),
			"count",
			"Stateful Variable",
		),
		Entry("trigger parameter",
			"func multiply() {x f64, y f64} f64 {\n    return x * y\n}\n",
			uint32(1), uint32(11),
			"x", "Input Parameter"),
		Entry("output parameter",
			"func compute() result f64 {\n    result = 1.0\n}\n",
			uint32(1), uint32(4),
			"result", "Output Parameter"),
		Entry("input parameter",
			"func compute(k f64) f64 {\n    return k\n}\n",
			uint32(1), uint32(11),
			"k", "Input Parameter"),
		Entry("module alias",
			"import time\n\nfunc test() {\n    time.now()\n}\n",
			uint32(3), uint32(5),
			"time", "Module"),
		Entry("sequence",
			"sequence main() {\n    stage first {}\n}\n",
			uint32(0), uint32(10),
			"main", "Sequence"),
		Entry("stage",
			"sequence main() {\n    stage first {}\n}\n",
			uint32(1), uint32(11),
			"first", "Stage"),
		Entry("top-level stage",
			"stage hold() {}\n",
			uint32(0), uint32(7),
			"hold", "Stage"),
		Entry("sequence with no parameters",
			"sequence main() {\n    stage first {}\n}\n",
			uint32(0), uint32(10),
			"main", "sequence main()"),
		Entry("stage with no parameters",
			"stage hold() {}\n",
			uint32(0), uint32(7),
			"hold", "stage hold()"),
		Entry("sequence with parameters",
			"sequence main(x f32, y chan f32) {\n    stage first {}\n}\n",
			uint32(0), uint32(10),
			"main", "sequence main(x f32, y chan f32)"),
		Entry("stage with parameters",
			"stage hold(out chan f32, value f32 = 2) {\n    value -> out\n}\n",
			uint32(0), uint32(7),
			"hold", "stage hold(out chan f32, value f32)"),
		Entry(
			"call of a sequence with parameters",
			"sequence main(x f32) {\n    stage first {}\n}\nsequence other() {\n    stage a {\n        true => main(1)\n    }\n}\n",
			uint32(5),
			uint32(17),
			"main",
			"sequence main(x f32)",
		),
		Entry("sequence parameter",
			"sequence main(x f32) {\n    stage first {\n        x -> out\n    }\n}\n",
			uint32(2), uint32(8),
			"x", "Input Parameter"),
	)

	It("Should show no parentheses for a stage in a sequence", func(ctx SpecContext) {
		OpenArcDocument(server, ctx, uri, "sequence main() {\n    stage first {}\n}\n")
		Expect(HoverContents(Hover(server, ctx, uri, 1, 11))).
			ToNot(ContainSubstring("first("))
	})

	DescribeTable(
		"operator hover",
		func(ctx SpecContext, content string, char uint32, expectedOp, expectedSubstring string) {
			OpenArcDocument(server, ctx, uri, content)
			hover := Hover(server, ctx, uri, 0, char)
			Expect(hover).ToNot(BeNil())
			Expect(HoverContents(hover)).To(ContainSubstring(expectedOp))
			if expectedSubstring != "" {
				Expect(HoverContents(hover)).To(ContainSubstring(expectedSubstring))
			}
		},
		Entry(":=", "x := 42", uint32(2), ":=", "Declares and initializes"),
		Entry("$=", "count $= 0", uint32(6), "$=", "stateful"),
		Entry("=>", "if ready => next_stage", uint32(9), "=>", "Transitions"),
		Entry("->", "value -> channel", uint32(6), "->", "channel"),
		Entry("==", "x == y", uint32(2), "==", ""),
		Entry("!=", "x != y", uint32(2), "!=", ""),
		Entry("<=", "x <= y", uint32(2), "<=", ""),
		Entry(">=", "x >= y", uint32(2), ">=", ""),
		Entry("+=", "x += 5", uint32(2), "+=", ""),
		Entry("-=", "x -= 5", uint32(2), "-=", ""),
		Entry("*=", "x *= 5", uint32(2), "*=", ""),
		Entry("/=", "x /= 5", uint32(2), "/=", ""),
		Entry("%=", "x %= 5", uint32(2), "%=", ""),
		Entry("!= after a non-ASCII character", `"°" != y`, uint32(4), "!=", ""),
	)

	Describe("Edge Cases", func() {
		It("should return nil for unknown words", func(ctx SpecContext) {
			OpenArcDocument(server, ctx, uri, "unknown_identifier")
			Expect(Hover(server, ctx, uri, 0, 5)).To(BeNil())
		})

		It("should return nil for position out of bounds", func(ctx SpecContext) {
			OpenArcDocument(server, ctx, uri, "func test() {}")
			Expect(Hover(server, ctx, uri, 10, 0)).To(BeNil())
		})

		It("should return nil for closed document", func(ctx SpecContext) {
			hover := Hover(server, ctx, "file:///nonexistent.arc", 0, 0)
			Expect(hover).To(BeNil())
		})

		It("should handle hovering at end of word", func(ctx SpecContext) {
			OpenArcDocument(server, ctx, uri, "func")
			hover := Hover(server, ctx, uri, 0, 3)
			Expect(hover).ToNot(BeNil())
			Expect(HoverContents(hover)).To(ContainSubstring("#### func"))
		})

		It("should handle hovering at start of word", func(ctx SpecContext) {
			OpenArcDocument(server, ctx, uri, "func")
			hover := Hover(server, ctx, uri, 0, 0)
			Expect(hover).ToNot(BeNil())
			Expect(HoverContents(hover)).To(ContainSubstring("#### func"))
		})

		It("should handle empty lines", func(ctx SpecContext) {
			OpenArcDocument(server, ctx, uri, "\n\nfunc test() {}")
			Expect(Hover(server, ctx, uri, 0, 0)).To(BeNil())
		})

		DescribeTable(
			"should return nil in a comment or the text of a string",
			func(ctx SpecContext, content string, line, char uint32) {
				OpenArcDocument(server, ctx, uri, content)
				Expect(Hover(server, ctx, uri, line, char)).To(BeNil())
			},
			Entry(
				"a keyword in a comment",
				"// func\nfunc f() {}",
				uint32(0),
				uint32(4),
			),
			Entry(
				"a keyword at the end of a comment",
				"// func\nfunc f() {}",
				uint32(0),
				uint32(7),
			),
			Entry(
				"a keyword in a comment over lines",
				"/* a\n   if */\nfunc f() {}",
				uint32(1), uint32(4),
			),
			Entry(
				"a variable in a string",
				"func f() {\n    x := 1\n    s := \"x\"\n}",
				uint32(2), uint32(10),
			),
			Entry(
				"an operator in a string",
				"func f() {\n    s := \"a >= b\"\n}",
				uint32(1), uint32(13),
			),
			Entry(
				"a variable in the text of a format string",
				"func f() {\n    x := 1\n    s := f\"{x} x\"\n}",
				uint32(2), uint32(15),
			),
		)

		It("should hover a variable in a placeholder of a format string",
			func(ctx SpecContext) {
				OpenArcDocument(
					server, ctx, uri, "func f() {\n    x := 1\n    s := f\"{x} x\"\n}",
				)
				hover := Hover(server, ctx, uri, 2, 12)
				Expect(hover).ToNot(BeNil())
				Expect(HoverContents(hover)).To(ContainSubstring("#### x"))
			},
		)

		It("should hover a variable just after its name in a placeholder",
			func(ctx SpecContext) {
				OpenArcDocument(
					server, ctx, uri, "func f() {\n    x := 1\n    s := f\"{x} x\"\n}",
				)
				hover := Hover(server, ctx, uri, 2, 13)
				Expect(hover).ToNot(BeNil())
				Expect(HoverContents(hover)).To(ContainSubstring("#### x"))
			},
		)
	})

	Describe("GlobalResolver", func() {
		It(
			"should provide hover for global variables from GlobalResolver",
			func(ctx SpecContext) {
				server, _ = SetupTestServer(lsp.Config{NewRoot: func() *symbol.Symbol {
					return NewRoot(nil, symbol.Symbol{
						Name: "myGlobal",
						Type: types.I32(),
						Kind: symbol.KindVariable,
					})
				}})

				OpenArcDocument(
					server,
					ctx,
					uri,
					"func test() i32 {\n    return myGlobal\n}",
				)
				hover := Hover(server, ctx, uri, 1, 12)
				Expect(hover).ToNot(BeNil())
				Expect(HoverContents(hover)).To(ContainSubstring("myGlobal"))
				Expect(HoverContents(hover)).To(ContainSubstring("i32"))
			},
		)

		It("Should show an output in the unit of its input", func(ctx SpecContext) {
			constraint := types.NumericConstraint()
			input := types.Variable("T", &constraint)
			server, _ = SetupTestServer(lsp.Config{NewRoot: func() *symbol.Symbol {
				return NewRoot(nil, symbol.Symbol{
					Name: "smooth",
					Kind: symbol.KindFunction,
					Exec: symbol.ExecFlow,
					Type: types.Function(types.FunctionProperties{
						Inputs: types.Params{{Name: "input", Type: input}},
						Outputs: types.Params{{
							Name: "output", Type: types.WithUnitOf(types.F64(), input),
						}},
					}),
					Trigger: symbol.TriggerInput("input"),
				})
			}})
			OpenArcDocument(server, ctx, uri, "sensor -> smooth() -> output")
			Expect(HoverContents(Hover(server, ctx, uri, 0, 12))).To(ContainSubstring(
				"func smooth() {input numeric} f64 in the unit of the input",
			))
		})

		Describe("Dashed names", func() {
			newServer := func() *lsp.Server {
				GinkgoHelper()
				server, _ := SetupTestServer(lsp.Config{
					NewRoot: func() *symbol.Symbol {
						return NewRoot(
							nil,
							symbol.Symbol{
								Name: "ox-pt-1",
								Type: types.I32(),
								Kind: symbol.KindVariable,
							},
							symbol.Symbol{
								Name: "pt",
								Type: types.I32(),
								Kind: symbol.KindVariable,
							},
							symbol.Symbol{
								Name: "ms",
								Type: types.I32(),
								Kind: symbol.KindVariable,
							},
						)
					},
				})
				return server
			}

			It(
				"should read a name with a dash as a subtraction",
				func(ctx SpecContext) {
					server = newServer()
					OpenArcDocument(
						server,
						ctx,
						uri,
						"func test() i32 {\n    return ox-pt-1\n}",
					)
					hover := Hover(server, ctx, uri, 1, 15)
					Expect(hover).ToNot(BeNil())
					Expect(HoverContents(hover)).To(ContainSubstring("pt"))
					Expect(HoverContents(hover)).ToNot(ContainSubstring("ox-pt-1"))
				},
			)

			DescribeTable(
				"should split where the lexer splits",
				func(ctx SpecContext, expr string, char uint32) {
					server = newServer()
					OpenArcDocument(
						server,
						ctx,
						uri,
						"func test() i32 {\n    return "+expr+"\n}",
					)
					hover := Hover(server, ctx, uri, 1, char)
					Expect(hover).ToNot(BeNil())
					Expect(HoverContents(hover)).To(HavePrefix("#### pt\n"))
				},
				Entry("after an integer", "1-pt", uint32(14)),
				Entry("after a float", "1.5-pt", uint32(16)),
				Entry("before an arrow", "pt->ox-pt-1", uint32(11)),
				Entry("before a minus-assign", "pt-=1", uint32(11)),
				Entry("after a leading dash", "-pt", uint32(13)),
				Entry("before a spaced minus", "pt - 1", uint32(11)),
			)

			DescribeTable(
				"should not resolve a unit suffix as a symbol",
				func(ctx SpecContext, expr string, char uint32) {
					server = newServer()
					OpenArcDocument(
						server,
						ctx,
						uri,
						"func test() i32 {\n    return "+expr+"\n}",
					)
					Expect(Hover(server, ctx, uri, 1, char)).To(BeNil())
				},
				Entry("a time unit", "3min", uint32(13)),
				Entry("a short time unit", "10ms", uint32(14)),
				Entry("an unknown unit", "12pt", uint32(14)),
			)
		})
	})

	Describe("Qualified Module Identifiers", func() {
		It("Should provide hover for qualified module function", func(ctx SpecContext) {
			server, _ = SetupTestServer(lsp.Config{
				NewRoot: func() *symbol.Symbol {
					return NewRoot(nil)
				},
			})

			content := "import time\n\nfunc test() i64 {\n    return time.now()\n}"
			OpenArcDocument(server, ctx, uri, content)
			hover := Hover(server, ctx, uri, 3, 14)
			Expect(hover).ToNot(BeNil())
			Expect(HoverContents(hover)).To(ContainSubstring("now"))
		})

		It("Should not provide hover for invalid module prefix", func(ctx SpecContext) {
			server, _ = SetupTestServer(lsp.Config{
				NewRoot: func() *symbol.Symbol {
					return NewRoot(nil)
				},
			})

			content := "func test() {\n    fake.nonexistent()\n}"
			OpenArcDocument(server, ctx, uri, content)
			hover := Hover(server, ctx, uri, 1, 10)
			Expect(hover).To(BeNil())
		})

		It(
			"Should not provide hover for a member of an unimported module",
			func(ctx SpecContext) {
				// `time` is not imported, so `time.now` is an undefined reference
				// to the analyzer. Hover must not render docs as if it were valid.
				content := "func test() i64 {\n    return time.now()\n}"
				OpenArcDocument(server, ctx, uri, content)
				hover := Hover(server, ctx, uri, 1, 17) // n|ow
				Expect(hover).To(BeNil())
			},
		)

		It(
			"Should take a user module member's doc from the module, not the document",
			func(ctx SpecContext) {
				sources := map[string]string{
					"lib.m": "\n\n// returns one\nexport func f() i64 {\n    return 1\n}",
				}
				server, _ = SetupTestServer(lsp.Config{
					NewRoot: func() *symbol.Symbol { return NewModuleRoot(sources) },
				})
				content := "import lib.m\n\n// unrelated note\n\n" +
					"interval(period=100ms) -> m.f()"
				OpenArcDocument(server, ctx, uri, content)
				hover := Hover(server, ctx, uri, 4, 28) // m.|f
				Expect(hover).ToNot(BeNil())
				Expect(HoverContents(hover)).To(ContainSubstring("returns one"))
				Expect(HoverContents(hover)).ToNot(ContainSubstring("unrelated note"))
			},
		)

		It(
			"Should list only the exported members of a user module",
			func(ctx SpecContext) {
				sources := map[string]string{
					"lib": "export func fa() {}\nfunc fb() {}",
				}
				server, _ = SetupTestServer(lsp.Config{
					NewRoot: func() *symbol.Symbol { return NewModuleRoot(sources) },
				})
				content := "import (lib)\n\nfunc test() {\n    lib.fa()\n}"
				OpenArcDocument(server, ctx, uri, content)
				hover := Hover(server, ctx, uri, 3, 5) // l|ib
				Expect(hover).ToNot(BeNil())
				Expect(HoverContents(hover)).To(ContainSubstring("Members: `fa`"))
				Expect(HoverContents(hover)).ToNot(ContainSubstring("`fb`"))
			},
		)

		It(
			"Should not provide hover for a member of a non-module head",
			func(ctx SpecContext) {
				content := "func b() {}\n\nfunc test() {\n    a := 1\n    a.b()\n}"
				OpenArcDocument(server, ctx, uri, content)
				Expect(Hover(server, ctx, uri, 4, 6)).To(BeNil())
			},
		)

		It(
			"Should provide hover for a member of an imported module",
			func(ctx SpecContext) {
				content := "import time\n\nfunc test() i64 {\n    return time.now()\n}"
				OpenArcDocument(server, ctx, uri, content)
				hover := Hover(server, ctx, uri, 3, 17) // n|ow
				Expect(hover).ToNot(BeNil())
				Expect(HoverContents(hover)).To(ContainSubstring("#### time.now"))
			},
		)
	})

	Describe("SemanticTokens", func() {
		DescribeTable(
			"Keywords",
			func(ctx SpecContext, content string, expectedType uint32) {
				OpenArcDocument(server, ctx, uri, content)
				tokens := SemanticTokens(server, ctx, uri)
				Expect(tokens).ToNot(BeNil())
				Expect(len(tokens.Data)).To(BeNumerically(">=", 5))
				Expect(tokens.Data[3]).To(Equal(expectedType))
			},
			Entry("func", "func test() {}", uint32(lsp.SemanticTokenTypeKeyword)),
			Entry("if", "if x {}", uint32(lsp.SemanticTokenTypeKeyword)),
			Entry("else", "else {}", uint32(lsp.SemanticTokenTypeKeyword)),
			Entry("return", "return 1", uint32(lsp.SemanticTokenTypeKeyword)),
			Entry(
				"sequence",
				"sequence main() {}",
				uint32(lsp.SemanticTokenTypeKeyword),
			),
			Entry("stage", "stage first() {}", uint32(lsp.SemanticTokenTypeKeyword)),
			Entry("next", "next foo", uint32(lsp.SemanticTokenTypeKeyword)),
			Entry("for", "for i {}", uint32(lsp.SemanticTokenTypeKeyword)),
			Entry("break", "break", uint32(lsp.SemanticTokenTypeKeyword)),
			Entry("continue", "continue", uint32(lsp.SemanticTokenTypeKeyword)),
		)

		DescribeTable("Types",
			func(ctx SpecContext, content string, expectedType uint32) {
				OpenArcDocument(server, ctx, uri, content)
				tokens := SemanticTokens(server, ctx, uri)
				Expect(tokens).ToNot(BeNil())
				Expect(len(tokens.Data)).To(BeNumerically(">=", 10))
				Expect(tokens.Data[8]).To(Equal(expectedType))
			},
			Entry("i8", "x i8", uint32(lsp.SemanticTokenTypeType)),
			Entry("i16", "x i16", uint32(lsp.SemanticTokenTypeType)),
			Entry("i32", "x i32", uint32(lsp.SemanticTokenTypeType)),
			Entry("i64", "x i64", uint32(lsp.SemanticTokenTypeType)),
			Entry("u8", "x u8", uint32(lsp.SemanticTokenTypeType)),
			Entry("u16", "x u16", uint32(lsp.SemanticTokenTypeType)),
			Entry("u32", "x u32", uint32(lsp.SemanticTokenTypeType)),
			Entry("u64", "x u64", uint32(lsp.SemanticTokenTypeType)),
			Entry("f32", "x f32", uint32(lsp.SemanticTokenTypeType)),
			Entry("f64", "x f64", uint32(lsp.SemanticTokenTypeType)),
			Entry("str", "x str", uint32(lsp.SemanticTokenTypeType)),
			Entry("series", "x series", uint32(lsp.SemanticTokenTypeType)),
			Entry("chan", "x chan", uint32(lsp.SemanticTokenTypeType)),
		)

		DescribeTable(
			"Operators",
			func(ctx SpecContext, content string, expectedType uint32) {
				OpenArcDocument(server, ctx, uri, content)
				tokens := SemanticTokens(server, ctx, uri)
				Expect(tokens).ToNot(BeNil())
				Expect(len(tokens.Data)).To(BeNumerically(">=", 5))
				found := false
				for i := 3; i < len(tokens.Data); i += 5 {
					if tokens.Data[i] == expectedType {
						found = true
						break
					}
				}
				Expect(
					found,
				).To(BeTrue(), "expected token type %d not found", expectedType)
			},
			Entry("declare :=", "x := 1", uint32(lsp.SemanticTokenTypeOperator)),
			Entry("state declare $=", "x $= 1", uint32(lsp.SemanticTokenTypeOperator)),
			Entry("assign =", "x = 1", uint32(lsp.SemanticTokenTypeOperator)),
			Entry("arrow ->", "x -> y", uint32(lsp.SemanticTokenTypeEdgeContinuous)),
			Entry(
				"transition =>",
				"x => y",
				uint32(lsp.SemanticTokenTypeEdgeConditional),
			),
			Entry("plus +", "x + y", uint32(lsp.SemanticTokenTypeOperator)),
			Entry("minus -", "x - y", uint32(lsp.SemanticTokenTypeOperator)),
			Entry("star *", "x * y", uint32(lsp.SemanticTokenTypeOperator)),
			Entry("slash /", "x / y", uint32(lsp.SemanticTokenTypeOperator)),
			Entry("percent %", "x % y", uint32(lsp.SemanticTokenTypeOperator)),
			Entry("power ^", "x ^ y", uint32(lsp.SemanticTokenTypeOperator)),
			Entry("eq ==", "x == y", uint32(lsp.SemanticTokenTypeOperator)),
			Entry("neq !=", "x != y", uint32(lsp.SemanticTokenTypeOperator)),
			Entry("lt <", "x < y", uint32(lsp.SemanticTokenTypeOperator)),
			Entry("gt >", "x > y", uint32(lsp.SemanticTokenTypeOperator)),
			Entry("leq <=", "x <= y", uint32(lsp.SemanticTokenTypeOperator)),
			Entry("geq >=", "x >= y", uint32(lsp.SemanticTokenTypeOperator)),
			Entry("and", "x and y", uint32(lsp.SemanticTokenTypeKeyword)),
			Entry("or", "x or y", uint32(lsp.SemanticTokenTypeKeyword)),
		)

		DescribeTable(
			"Single token types",
			func(ctx SpecContext, content string, expectedType uint32) {
				OpenArcDocument(server, ctx, uri, content)
				tokens := SemanticTokens(server, ctx, uri)
				Expect(tokens).ToNot(BeNil())
				Expect(len(tokens.Data)).To(BeNumerically(">=", 5))
				Expect(tokens.Data[3]).To(Equal(expectedType))
			},
			Entry("not keyword", "not x", uint32(lsp.SemanticTokenTypeKeyword)),
			Entry("variable", "myVariable", uint32(lsp.SemanticTokenTypeVariable)),
			Entry(
				"string literal",
				`"hello world"`,
				uint32(lsp.SemanticTokenTypeString),
			),
			Entry("integer", "42", uint32(lsp.SemanticTokenTypeNumber)),
			Entry("float", "3.14", uint32(lsp.SemanticTokenTypeNumber)),
			Entry("float starting with dot", ".5", uint32(lsp.SemanticTokenTypeNumber)),
			Entry(
				"single-line comment",
				"// comment",
				uint32(lsp.SemanticTokenTypeComment),
			),
			Entry(
				"multi-line comment",
				"/* comment */",
				uint32(lsp.SemanticTokenTypeComment),
			),
		)

		It("should tokenize function names as function type", func(ctx SpecContext) {
			OpenArcDocument(server, ctx, uri, "func myFunc() {}")
			tokens := SemanticTokens(server, ctx, uri)
			Expect(tokens).ToNot(BeNil())
			Expect(len(tokens.Data)).To(BeNumerically(">=", 10))
			Expect(tokens.Data[3]).To(Equal(uint32(lsp.SemanticTokenTypeKeyword)))
			Expect(tokens.Data[8]).To(Equal(uint32(lsp.SemanticTokenTypeFunction)))
		})

		It("should tokenize input parameters as input type", func(ctx SpecContext) {
			OpenArcDocument(server, ctx, uri, "func myFunc() {x f32} {}")
			tokens := SemanticTokens(server, ctx, uri)
			Expect(tokens).ToNot(BeNil())
			foundInput := false
			for i := 3; i < len(tokens.Data); i += 5 {
				if tokens.Data[i] == uint32(lsp.SemanticTokenTypeInput) {
					foundInput = true
					break
				}
			}
			Expect(foundInput).To(BeTrue())
		})

		It("should tokenize sequence names as sequence type", func(ctx SpecContext) {
			OpenArcDocument(server, ctx, uri, "sequence main() { stage init {} }")
			tokens := SemanticTokens(server, ctx, uri)
			Expect(tokens).ToNot(BeNil())
			Expect(len(tokens.Data)).To(BeNumerically(">=", 10))
			Expect(tokens.Data[3]).To(Equal(uint32(lsp.SemanticTokenTypeKeyword)))
			Expect(tokens.Data[8]).To(Equal(tokenTypeSequence))
		})

		It("should tokenize stage names as stage type", func(ctx SpecContext) {
			OpenArcDocument(server, ctx, uri, "sequence main() { stage init {} }")
			tokens := SemanticTokens(server, ctx, uri)
			Expect(tokens).ToNot(BeNil())
			stageKeywordIdx := -1
			for i := 0; i < len(tokens.Data)-5; i += 5 {
				if tokens.Data[i+3] == uint32(lsp.SemanticTokenTypeKeyword) {
					if i >= 10 {
						stageKeywordIdx = i
						break
					}
				}
			}
			Expect(stageKeywordIdx).ToNot(Equal(-1))
			Expect(tokens.Data[stageKeywordIdx+8]).To(Equal(tokenTypeStage))
		})

		It(
			"should tokenize stateful variables as statefulVariable type",
			func(ctx SpecContext) {
				OpenArcDocument(
					server,
					ctx,
					uri,
					"func counter() u32 {\n    count u32 $= 0\n    return count\n}",
				)
				tokens := SemanticTokens(server, ctx, uri)
				Expect(tokens).ToNot(BeNil())
				foundStateful := false
				for i := 3; i < len(tokens.Data); i += 5 {
					if tokens.Data[i] == uint32(lsp.SemanticTokenTypeStatefulVariable) {
						foundStateful = true
						break
					}
				}
				Expect(foundStateful).To(BeTrue())
			},
		)

		It("should tokenize channel variables as channel type", func(ctx SpecContext) {
			server, _ = SetupTestServer(lsp.Config{NewRoot: func() *symbol.Symbol {
				return NewRoot(nil, symbol.Symbol{
					Name: "sensorData",
					Type: types.Chan(types.F64()),
					Kind: symbol.KindChannel,
				})
			}})

			OpenArcDocument(server, ctx, uri, "func test() { x := sensorData }")
			tokens := SemanticTokens(server, ctx, uri)
			Expect(tokens).ToNot(BeNil())
			foundChannel := false
			for i := 3; i < len(tokens.Data); i += 5 {
				if tokens.Data[i] == uint32(lsp.SemanticTokenTypeChannel) {
					foundChannel = true
					break
				}
			}
			Expect(foundChannel).To(BeTrue())
		})

		It(
			"should tokenize module prefix as variable in qualified calls",
			func(ctx SpecContext) {
				OpenArcDocument(server, ctx, uri, "time.interval(period=100ms)")
				tokens := SemanticTokens(server, ctx, uri)
				Expect(tokens).ToNot(BeNil())
				Expect(len(tokens.Data)).To(BeNumerically(">=", 5))
				Expect(tokens.Data[3]).To(Equal(uint32(lsp.SemanticTokenTypeVariable)))
			},
		)

		It(
			"should tokenize member name as function in qualified calls",
			func(ctx SpecContext) {
				OpenArcDocument(
					server,
					ctx,
					uri,
					"import time\n\ntime.interval(period=100ms) -> output",
				)
				tokens := SemanticTokens(server, ctx, uri)
				Expect(tokens).ToNot(BeNil())
				foundFunction := false
				for i := 3; i < len(tokens.Data); i += 5 {
					if tokens.Data[i] == uint32(lsp.SemanticTokenTypeFunction) {
						foundFunction = true
						break
					}
				}
				Expect(foundFunction).To(BeTrue())
			},
		)

		It(
			"should tokenize keyword normally when not a module prefix",
			func(ctx SpecContext) {
				OpenArcDocument(server, ctx, uri, "authority 200")
				tokens := SemanticTokens(server, ctx, uri)
				Expect(tokens).ToNot(BeNil())
				Expect(len(tokens.Data)).To(BeNumerically(">=", 5))
				Expect(tokens.Data[3]).To(Equal(uint32(lsp.SemanticTokenTypeKeyword)))
			},
		)
	})
})
