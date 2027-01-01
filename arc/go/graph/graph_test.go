// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package graph_test

import (
	"maps"
	"testing"

	"github.com/antlr4-go/antlr/v4"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/arc"
	"github.com/synnaxlabs/arc/analyzer/codes"
	"github.com/synnaxlabs/arc/graph"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/stl"
	"github.com/synnaxlabs/arc/symbol"
	. "github.com/synnaxlabs/arc/symbol/testutil"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/diagnostics"
	. "github.com/synnaxlabs/x/diagnostics/testutil"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// nodeSpec describes a graph node together with its function type and inputs
// parameter values, which now live in the graph's Inputs map rather than on the node.
type nodeSpec struct {
	key string
	typ string
	cfg map[string]any
}

// buildNodes converts node specs into the graph's Nodes slice plus the Inputs map,
// keying each input by node key and storing the function type under "type".
func buildNodes(specs ...nodeSpec) (graph.Nodes, map[string]msgpack.EncodedJSON) {
	nodes := make(graph.Nodes, len(specs))
	inputs := make(map[string]msgpack.EncodedJSON, len(specs))
	for i, s := range specs {
		nodes[i] = graph.Node{Key: s.key}
		cfg := msgpack.EncodedJSON{"type": s.typ}
		maps.Copy(cfg, s.cfg)
		inputs[s.key] = cfg
	}
	return nodes, inputs
}

const boolHint = "note: hint: compare the value to get a bool, such as value != 0"

var _ = Describe("Graph", func() {
	Describe("ChannelKey", func() {
		DescribeTable("Should read a number as a channel key",
			func(v any, want uint32) {
				k := MustBeOK(graph.ChannelKey(v))
				Expect(k).To(Equal(want))
			},
			Entry("a decoded JSON number", float64(12), uint32(12)),
			Entry("an integer", int64(5), uint32(5)),
			Entry("the zero key", float64(0), uint32(0)),
		)

		DescribeTable("Should read no channel key from a value that is no key",
			func(v any) {
				_, ok := graph.ChannelKey(v)
				Expect(ok).To(BeFalse())
			},
			Entry("a digit string", "12"),
			Entry("a negative number", float64(-3)),
			Entry("a fraction", 1.5),
			Entry("a number past uint32", float64(4294967296)),
			Entry("a bool", true),
		)

		It("Should allocate only the parse destination to read a decoded JSON number",
			func() {
				v := any(float64(12))
				Expect(testing.AllocsPerRun(100, func() { graph.ChannelKey(v) })).
					To(Equal(1.0))
			},
		)
	})

	Describe("Parse", func() {
		It("Should correctly parse a single stage", func() {
			g := graph.Graph{
				Functions: []ir.Function{
					{
						Key: "add",
						Inputs: types.Params{
							{Name: "a", Type: types.I64()},
							{Name: "b", Type: types.I64()},
						},
						Outputs: types.Params{
							{Name: ir.DefaultOutputParam, Type: types.I64()},
						},
						Body: ir.Body{Raw: `{
							return a + b
						}`},
					},
				},
			}
			parsed := MustSucceed(graph.Parse(g))
			block, ok := parsed.Functions[0].Body.AST.(parser.IBlockContext)
			Expect(ok).To(BeTrue())
			ret := block.Statement(0).ReturnStatement()
			Expect(ret.Expression().GetText()).To(Equal("a+b"))
			Expect(g.Functions[0].Body.AST).To(BeNil())
		})

		It("Should correctly parse a single function", func() {
			g := graph.Graph{
				Functions: []ir.Function{
					{
						Key: "add",
						Inputs: types.Params{
							{Name: "a", Type: types.I64()},
							{Name: "b", Type: types.I64()},
						},
						Outputs: types.Params{
							{Name: ir.DefaultOutputParam, Type: types.I64()},
						},
						Body: ir.Body{Raw: `{
							return a + b
						}`},
					},
				},
			}
			g = MustSucceed(graph.Parse(g))
			Expect(g.Functions[0].Body.AST).ToNot(BeNil())
		})
	})

	Describe("Analyze", func() {
		It("Should correctly analyze a single function", func(ctx SpecContext) {
			g := graph.Graph{
				Functions: []ir.Function{
					{
						Key: "add",
						Inputs: types.Params{
							{Name: "a", Type: types.I64()},
							{Name: "b", Type: types.I64()},
						},
						Outputs: types.Params{
							{Name: ir.DefaultOutputParam, Type: types.I64()},
						},
						Body: ir.Body{Raw: `{
							return a + b
						}`},
					},
				},
			}
			g = MustSucceed(graph.Parse(g))
			inter, diagnostics := graph.Analyze(ctx, g, NewGraphRoot(nil))
			Expect(diagnostics).To(HaveNoDiagnostics())
			Expect(inter.Functions).To(HaveLen(1))
			funcScope := MustSucceed(inter.Symbols.Resolve(ctx, "add"))
			Expect(funcScope.Children()).To(HaveLen(4))
			params := funcScope.FilterChildrenByKind(symbol.KindInput)
			Expect(params).To(HaveLen(2))
			Expect(params[0].Name).To(Equal("a"))
			Expect(params[0].Type).To(Equal(types.I64()))
			Expect(params[1].Name).To(Equal("b"))
			Expect(params[1].Type).To(Equal(types.I64()))
		})

		DescribeTable("constant errors in a function body",
			func(ctx SpecContext, body string, code diagnostics.ErrorCode) {
				g := MustSucceed(graph.Parse(graph.Graph{
					Functions: []ir.Function{{Key: "f", Body: ir.Body{Raw: body}}},
				}))
				_, diags := graph.Analyze(ctx, g, NewGraphRoot(nil))
				Expect(*diags).To(HaveLen(1), diags.String())
				Expect((*diags)[0].Code).To(Equal(code))
			},
			Entry("overflow", "{\n x i8 := 100 + 100\n}", codes.ConstantOverflow.Code),
			Entry("negation of an unsigned series",
				"{\n s series u8 := [1]\n x := -s\n}", codes.InvalidOperand.Code),
			Entry("negation of an unsigned series literal",
				"{\n s series u8 := -[0, 1]\n}", codes.InvalidOperand.Code),
			Entry("division by zero", "{\n x := 1 / 0\n}", codes.DivisionByZero.Code),
		)

		It("Should resolve a node type to its function when a channel has its name",
			func(ctx SpecContext) {
				nodes, inputs := buildNodes(
					nodeSpec{key: "src", typ: "on", cfg: map[string]any{"channel": 1}},
					nodeSpec{
						key: "dst",
						typ: "write",
						cfg: map[string]any{"channel": 2},
					},
				)
				g := MustSucceed(graph.Parse(arc.Graph{
					Nodes:  nodes,
					Inputs: inputs,
					Edges: graph.Edges{{
						Source: ir.Handle{Node: "src", Param: ir.DefaultOutputParam},
						Target: ir.Handle{Node: "dst", Param: ir.DefaultInputParam},
					}},
				}))
				channels := StaticResolver{
					{
						Name: "on",
						Type: types.Chan(types.F32()),
						Kind: symbol.KindChannel,
						ID:   1,
					},
					{
						Name: "write",
						Type: types.Chan(types.F32()),
						Kind: symbol.KindChannel,
						ID:   2,
					},
				}
				inter, diagnostics := graph.Analyze(ctx, g, NewGraphRoot(channels))
				Expect(diagnostics).To(HaveNoDiagnostics())
				Expect(inter.Nodes).To(HaveLen(2))
			},
		)

		DescribeTable("Should name a channel that Arc has no type for at its node",
			func(ctx SpecContext, onKey, writeKey int) {
				nodes, inputs := buildNodes(
					nodeSpec{
						key: "src",
						typ: "on",
						cfg: map[string]any{"channel": onKey},
					},
					nodeSpec{
						key: "dst",
						typ: "write",
						cfg: map[string]any{"channel": writeKey},
					},
				)
				g := MustSucceed(graph.Parse(arc.Graph{
					Nodes:  nodes,
					Inputs: inputs,
					Edges: graph.Edges{{
						Source: ir.Handle{Node: "src", Param: ir.DefaultOutputParam},
						Target: ir.Handle{Node: "dst", Param: ir.DefaultInputParam},
					}},
				}))
				channels := StaticResolver{
					{
						Name: "frame",
						Type: types.Chan(types.FromTelem(telem.BytesT)),
						Kind: symbol.KindChannel,
						ID:   1,
					},
					{
						Name: "level",
						Type: types.Chan(types.F32()),
						Kind: symbol.KindChannel,
						ID:   2,
					},
				}
				_, diags := graph.Analyze(ctx, g, NewGraphRoot(channels))
				Expect(*diags).To(HaveLen(1), diags.String())
				Expect((*diags)[0].Code).To(Equal(codes.UnsupportedChannel.Code))
				Expect((*diags)[0].Message).To(ContainSubstring("channel 'frame'"))
			},
			Entry("an on node", 1, 2),
			Entry("a write node", 2, 1),
		)

		It("Should accept a set_authority node on a channel that Arc has no type for",
			func(ctx SpecContext) {
				nodes, inputs := buildNodes(nodeSpec{
					key: "set_auth",
					typ: "control.set_authority",
					cfg: map[string]any{"value": 200, "channel": 1},
				})
				g := MustSucceed(graph.Parse(arc.Graph{Nodes: nodes, Inputs: inputs}))
				channels := StaticResolver{{
					Name: "frame",
					Type: types.Chan(types.FromTelem(telem.BytesT)),
					Kind: symbol.KindChannel,
					ID:   1,
				}}
				inter, diags := graph.Analyze(ctx, g, NewGraphRoot(channels))
				Expect(diags).To(HaveNoDiagnostics())
				Expect(inter.Nodes).To(ConsistOf(
					HaveField("Channels.Write", HaveKey(uint32(1))),
				))
			},
		)

		It("Should correctly analyze a complete program", func(ctx SpecContext) {
			nodes, inputs := buildNodes(
				nodeSpec{key: "first", typ: "on", cfg: map[string]any{"channel": 12}},
				nodeSpec{key: "printer", typ: "printer"},
			)
			g := arc.Graph{
				Functions: []ir.Function{
					{
						Key: "on",
						Inputs: types.Params{
							{Name: "channel", Type: types.Chan(types.F32())},
						},
						Outputs: types.Params{
							{Name: ir.DefaultOutputParam, Type: types.F32()},
						},
					},
					{
						Key: "printer",
						Inputs: types.Params{
							{Name: ir.DefaultInputParam, Type: types.F32()},
						},
					},
				},
				Nodes:  nodes,
				Inputs: inputs,
				Edges: graph.Edges{
					{
						Source: ir.Handle{Node: "first", Param: ir.DefaultOutputParam},
						Target: ir.Handle{
							Node:  "printer",
							Param: ir.DefaultInputParam,
						},
					},
				},
			}
			root := symbol.NewRoot(nil, stl.NewSymbols())
			root.Parent.AddChild(&symbol.Symbol{
				Name: "ox_pt_1",
				Type: types.Chan(types.F32()),
				Kind: symbol.KindChannel,
				ID:   12,
			})
			symbol.AutoImportModules(root)
			g = MustSucceed(graph.Parse(g))
			inter, diagnostics := graph.Analyze(ctx, g, root)
			Expect(diagnostics).To(HaveNoDiagnostics())
			Expect(inter.Functions).To(HaveLen(2))
			Expect(inter.Nodes).To(HaveLen(2))
			Expect(inter.Edges).To(HaveLen(1))

			firstNode := inter.Nodes[0]
			Expect(firstNode.Key).To(Equal("first"))
			Expect(firstNode.Type).To(Equal("on"))
			Expect(firstNode.Inputs).To(HaveLen(1))
			Expect(firstNode.Channels.Read).To(HaveLen(1))
		})

		It(
			"Should reject a channel parameter that is not a channel key",
			func(ctx SpecContext) {
				nodes, inputs := buildNodes(
					nodeSpec{
						key: "first",
						typ: "on",
						cfg: map[string]any{"channel": "dog"},
					},
				)
				g := arc.Graph{
					Functions: []ir.Function{
						{
							Key: "on",
							Inputs: types.Params{
								{Name: "channel", Type: types.Chan(types.F32())},
							},
							Outputs: types.Params{
								{Name: ir.DefaultOutputParam, Type: types.F32()},
							},
						},
					},
					Nodes:  nodes,
					Inputs: inputs,
				}
				root := symbol.NewRoot(nil, stl.NewSymbols())
				symbol.AutoImportModules(root)
				g = MustSucceed(graph.Parse(g))
				_, diagnostics := graph.Analyze(ctx, g, root)
				Expect(diagnostics.Ok()).To(BeFalse())
				Expect(diagnostics.String()).To(ContainSubstring(
					"node 'first' parameter 'channel' is not a channel key",
				))
			},
		)

		It("Should type the same call in two bodies apart", func(ctx SpecContext) {
			check := func(key string, t types.Type) ir.Function {
				return ir.Function{
					Key:    key,
					Inputs: types.Params{{Name: "value", Type: t}},
					Outputs: types.Params{
						{Name: ir.DefaultOutputParam, Type: types.Bool()},
					},
					Body: ir.Body{Raw: `{ return math.is_nan(value) }`},
				}
			}
			g := MustSucceed(graph.Parse(arc.Graph{Functions: []ir.Function{
				check("check_f32", types.F32()),
				check("check_f64", types.F64()),
			}}))
			root := symbol.NewRoot(nil, stl.NewSymbols())
			symbol.AutoImportModules(root)
			_, diagnostics := graph.Analyze(ctx, g, root)
			Expect(diagnostics).To(HaveNoDiagnostics())
		})

		It("Should warn of a known value that does not fit in its unit", func(
			ctx SpecContext,
		) {
			body := func(key, raw string) ir.Function {
				return ir.Function{Key: key, Body: ir.Body{Raw: raw}}
			}
			g := MustSucceed(graph.Parse(arc.Graph{Functions: []ir.Function{
				body("fits", "{\ny i8 min := 2\nx i8 s := y\n}"),
				body("overflows", "{\ny i8 min := 3\nx i8 s := y\n}"),
				body("element", "{\nx series i8 s := [2min + 2min]\n}"),
			}}))
			root := symbol.NewRoot(nil, stl.NewSymbols())
			symbol.AutoImportModules(root)
			_, diags := graph.Analyze(ctx, g, root)
			Expect(diags.Ok()).To(BeTrue())
			Expect(*diags).To(ConsistOf(
				HaveField("Message",
					"unit precision loss: 3 min is 180 s, which overflows i8"),
				HaveField("Message",
					"unit precision loss: 4 min is 240 s, which overflows i8"),
			))
		})

		It("Should type the same constant in two bodies apart", func(ctx SpecContext) {
			limit := func(key string, t types.Type) ir.Function {
				return ir.Function{
					Key:    key,
					Inputs: types.Params{{Name: "value", Type: t}},
					Outputs: types.Params{
						{Name: ir.DefaultOutputParam, Type: types.Bool()},
					},
					Body: ir.Body{Raw: `{ return value < math.inf }`},
				}
			}
			g := MustSucceed(graph.Parse(arc.Graph{Functions: []ir.Function{
				limit("limit_f32", types.F32()),
				limit("limit_f64", types.F64()),
			}}))
			root := symbol.NewRoot(nil, stl.NewSymbols())
			symbol.AutoImportModules(root)
			_, diagnostics := graph.Analyze(ctx, g, root)
			Expect(diagnostics).To(HaveNoDiagnostics())
		})

		DescribeTable("Should reject a node that is not a flow function",
			func(ctx SpecContext, nodeType string) {
				nodes, inputs := buildNodes(nodeSpec{key: "n", typ: nodeType})
				g := arc.Graph{Nodes: nodes, Inputs: inputs}
				root := symbol.NewRoot(nil, stl.NewSymbols())
				symbol.AutoImportModules(root)
				_, diagnostics := graph.Analyze(ctx, g, root)
				Expect(diagnostics.Ok()).To(BeFalse())
				Expect(diagnostics.String()).To(ContainSubstring("not a flow function"))
			},
			Entry("constant", "math.nan"),
			Entry("WASM-only function", "math.is_nan"),
			Entry("module", "math"),
		)

		DescribeTable("Should keep type variables of separate bodies apart",
			func(
				ctx SpecContext,
				firstType, secondType types.Type,
				firstBody, secondBody string,
			) {
				function := func(key string, typ types.Type, body string) ir.Function {
					return ir.Function{
						Key:     key,
						Inputs:  types.Params{{Name: "x", Type: typ}},
						Outputs: types.Params{{Name: ir.DefaultOutputParam, Type: typ}},
						Body:    ir.Body{Raw: body},
					}
				}
				g := MustSucceed(graph.Parse(graph.Graph{Functions: []ir.Function{
					function("first", firstType, firstBody),
					function("second", secondType, secondBody),
				}}))
				inter, diagnostics := graph.Analyze(ctx, g, NewGraphRoot(nil))
				Expect(diagnostics).To(HaveNoDiagnostics())
				within := func(node, ancestor antlr.Tree) bool {
					for ; node != nil; node = node.GetParent() {
						if node == ancestor {
							return true
						}
					}
					return false
				}
				inIndex := func(node antlr.Tree) bool {
					for ; node != nil; node = node.GetParent() {
						if _, ok := node.(parser.IIndexOrSliceContext); ok {
							return true
						}
					}
					return false
				}
				for node, typ := range inter.TypeMap {
					if _, ok := node.(parser.ILiteralContext); !ok || inIndex(node) {
						continue
					}
					expected := secondType
					if within(node, g.Functions[0].Body.AST) {
						expected = firstType
					}
					Expect(typ.Unwrap().Kind).To(Equal(expected.Kind), node.GetText())
				}
			},
			Entry("series element literal",
				types.F32(), types.F64(),
				"{ y series f32 := [1.5]\nreturn x }",
				"{ y series f64 := [1.5]\nreturn x }",
			),
			Entry("float literal in two float widths",
				types.F32(), types.F64(),
				"{ return x + 1.5 }", "{ return x + 1.5 }",
			),
			Entry("integer literal in two integer widths",
				types.I32(), types.I64(),
				"{ return x + 1 }", "{ return x + 1 }",
			),
			Entry("integer literal in an integer and a float",
				types.I32(), types.F64(),
				"{ return x + 1 }", "{ return x + 1 }",
			),
			Entry("float literal and integer literal",
				types.F32(), types.I32(),
				"{ return x + 1.5 }", "{ return x + 1 }",
			),
			Entry("returned literal",
				types.F32(), types.F64(),
				"{ return 1.5 }", "{ return 1.5 }",
			),
			Entry("declared literal",
				types.F32(), types.F64(),
				"{ y f32 := 1.5\nreturn x + y }", "{ y f64 := 1.5\nreturn x + y }",
			),
			Entry("stateful literal",
				types.F32(), types.F64(),
				"{ y f32 $= 1.5\nreturn x + y }", "{ y f64 $= 1.5\nreturn x + y }",
			),
			Entry("compared literal",
				types.F32(), types.F64(),
				"{ if x > 1.5 { return x }\nreturn x }",
				"{ if x > 1.5 { return x }\nreturn x }",
			),
			Entry("empty series",
				types.F32(), types.F64(),
				"{ y := []\ny[0] = x\nreturn x }", "{ y := []\ny[0] = x\nreturn x }",
			),
		)

		Describe("Polymorphic Stages", func() {
			It(
				"Should correctly infer types for polymorphic stages from F32 inputs",
				func(ctx SpecContext) {
					constraint := types.NumericConstraint()
					nodes, inputs := buildNodes(
						nodeSpec{key: "source1", typ: "f32_source"},
						nodeSpec{key: "source2", typ: "f32_source"},
						nodeSpec{key: "adder", typ: "polymorphic_add"},
					)
					g := graph.Graph{
						Functions: []ir.Function{
							{
								Key: "polymorphic_add",
								Inputs: types.Params{
									{Name: "a", Type: types.Variable("T", &constraint)},
									{Name: "b", Type: types.Variable("T", &constraint)},
								},
								Outputs: types.Params{
									{
										Name: ir.DefaultOutputParam,
										Type: types.Variable("T", &constraint),
									},
								},
							},
							{
								Key: "f32_source",
								Outputs: types.Params{
									{Name: ir.DefaultOutputParam, Type: types.F32()},
								},
							},
						},
						Nodes:  nodes,
						Inputs: inputs,
						Edges: graph.Edges{
							{
								Source: ir.Handle{
									Node:  "source1",
									Param: ir.DefaultOutputParam,
								},
								Target: ir.Handle{Node: "adder", Param: "a"},
							},
							{
								Source: ir.Handle{
									Node:  "source2",
									Param: ir.DefaultOutputParam,
								},
								Target: ir.Handle{Node: "adder", Param: "b"},
							},
						},
					}
					g = MustSucceed(graph.Parse(g))
					inter, diagnostics := graph.Analyze(ctx, g, NewGraphRoot(nil))
					Expect(diagnostics).To(HaveNoDiagnostics())

					// The fact that analysis succeeded without errors indicates
					// that the type variables were successfully unified with F32
					Expect(inter.Functions).To(HaveLen(2))
					Expect(inter.Nodes).To(HaveLen(3))
					Expect(inter.Edges).To(HaveLen(2))

					// Check that each node instance has concrete resolved types The
					// func definition remains polymorphic, but each node gets concrete
					// types
					adderNode, _ := lo.Find(
						inter.Nodes,
						func(n ir.Node) bool { return n.Key == "adder" },
					)

					// The adder node should have concrete F32 types resolved from edges
					aParam := MustBeOK(adderNode.Inputs.Get("a"))
					Expect(aParam.Type).To(Equal(types.F32()))

					bParam := MustBeOK(adderNode.Inputs.Get("b"))
					Expect(bParam.Type).To(Equal(types.F32()))

					// Return type should also be concrete
					returnParam := MustBeOK(
						adderNode.Outputs.Get(ir.DefaultOutputParam),
					)
					Expect(returnParam.Type).To(Equal(types.F32()))
				},
			)

			It(
				"Should correctly infer types for polymorphic stages from I64 inputs",
				func(ctx SpecContext) {
					constraint := types.NumericConstraint()
					nodes, inputs := buildNodes(
						nodeSpec{key: "int_source1", typ: "i64_source"},
						nodeSpec{key: "int_source2", typ: "i64_source"},
						nodeSpec{key: "multiplier", typ: "polymorphic_multiply"},
					)
					g := graph.Graph{
						Functions: []ir.Function{
							{
								Key: "polymorphic_multiply",
								Inputs: types.Params{
									{Name: "x", Type: types.Variable("T", &constraint)},
									{Name: "y", Type: types.Variable("T", &constraint)},
								},
								Outputs: types.Params{
									{
										Name: ir.DefaultOutputParam,
										Type: types.Variable("T", &constraint),
									},
								},
							},
							{
								Key: "i64_source",
								Outputs: types.Params{
									{Name: ir.DefaultOutputParam, Type: types.I64()},
								},
							},
						},
						Nodes:  nodes,
						Inputs: inputs,
						Edges: graph.Edges{
							{
								Source: ir.Handle{
									Node:  "int_source1",
									Param: ir.DefaultOutputParam,
								},
								Target: ir.Handle{Node: "multiplier", Param: "x"},
							},
							{
								Source: ir.Handle{
									Node:  "int_source2",
									Param: ir.DefaultOutputParam,
								},
								Target: ir.Handle{Node: "multiplier", Param: "y"},
							},
						},
					}
					g = MustSucceed(graph.Parse(g))
					inter, diagnostics := graph.Analyze(ctx, g, NewGraphRoot(nil))
					Expect(diagnostics).To(HaveNoDiagnostics())

					// Check that the multiplier node instance has concrete resolved
					// types
					multiplierNode, _ := lo.Find(
						inter.Nodes,
						func(n ir.Node) bool { return n.Key == "multiplier" },
					)

					xParam := MustBeOK(multiplierNode.Inputs.Get("x"))
					Expect(xParam.Type).To(Equal(types.I64()))

					yParam := MustBeOK(multiplierNode.Inputs.Get("y"))
					Expect(yParam.Type).To(Equal(types.I64()))

					returnParam := MustBeOK(
						multiplierNode.Outputs.Get(ir.DefaultOutputParam),
					)
					Expect(returnParam.Type).To(Equal(types.I64()))
				},
			)

			It("Should handle chained polymorphic stages", func(ctx SpecContext) {
				constraint := types.NumericConstraint()
				nodes, inputs := buildNodes(
					nodeSpec{key: "src1", typ: "f64_source"},
					nodeSpec{key: "src2", typ: "f64_source"},
					nodeSpec{key: "add1", typ: "poly_add"},
					nodeSpec{key: "scale1", typ: "poly_scale"},
					nodeSpec{key: "scale2", typ: "poly_scale"},
				)
				g := graph.Graph{
					Functions: []ir.Function{
						{
							Key: "poly_add",
							Inputs: types.Params{
								{Name: "a", Type: types.Variable("T", &constraint)},
								{Name: "b", Type: types.Variable("T", &constraint)},
							},
							Outputs: types.Params{
								{
									Name: ir.DefaultOutputParam,
									Type: types.Variable("T", &constraint),
								},
							},
						},
						{
							Key: "poly_scale",
							Inputs: types.Params{
								{
									Name: ir.DefaultInputParam,
									Type: types.Variable("U", &constraint),
								},
							},
							Outputs: types.Params{
								{
									Name: ir.DefaultOutputParam,
									Type: types.Variable("U", &constraint),
								},
							},
						},
						{
							Key: "f64_source",
							Outputs: types.Params{
								{Name: ir.DefaultOutputParam, Type: types.F64()},
							},
						},
					},
					Nodes:  nodes,
					Inputs: inputs,
					Edges: graph.Edges{
						{
							Source: ir.Handle{
								Node:  "src1",
								Param: ir.DefaultOutputParam,
							},
							Target: ir.Handle{Node: "add1", Param: "a"},
						},
						{
							Source: ir.Handle{
								Node:  "src2",
								Param: ir.DefaultOutputParam,
							},
							Target: ir.Handle{Node: "add1", Param: "b"},
						},
						{
							Source: ir.Handle{
								Node:  "add1",
								Param: ir.DefaultOutputParam,
							},
							Target: ir.Handle{
								Node:  "scale1",
								Param: ir.DefaultInputParam,
							},
						},
						{
							Source: ir.Handle{
								Node:  "add1",
								Param: ir.DefaultOutputParam,
							},
							Target: ir.Handle{
								Node:  "scale2",
								Param: ir.DefaultInputParam,
							},
						},
					},
				}
				g = MustSucceed(graph.Parse(g))
				inter, diagnostics := graph.Analyze(ctx, g, NewGraphRoot(nil))
				Expect(diagnostics).To(HaveNoDiagnostics())

				// Both node instances should have concrete F64 types
				add1Node, _ := lo.Find(
					inter.Nodes,
					func(n ir.Node) bool { return n.Key == "add1" },
				)
				addReturnParam := MustBeOK(add1Node.Outputs.Get(ir.DefaultOutputParam))
				Expect(addReturnParam.Type).To(Equal(types.F64()))

				scale1Node, _ := lo.Find(
					inter.Nodes,
					func(n ir.Node) bool { return n.Key == "scale1" },
				)
				inputParam := MustBeOK(scale1Node.Inputs.Get(ir.DefaultInputParam))
				Expect(inputParam.Type).To(Equal(types.F64()))
			})

			It(
				"Should detect type mismatches in polymorphic edge connections",
				func(ctx SpecContext) {
					constraint := types.NumericConstraint()
					nodes, inputs := buildNodes(
						nodeSpec{key: "float_src", typ: "f32_source"},
						nodeSpec{key: "int_src", typ: "i64_source"},
						nodeSpec{key: "adder", typ: "poly_add"},
					)
					g := graph.Graph{
						Functions: []ir.Function{
							{
								Key: "f32_source",
								Outputs: types.Params{
									{Name: ir.DefaultOutputParam, Type: types.F32()},
								},
							},
							{
								Key: "i64_source",
								Outputs: types.Params{
									{Name: ir.DefaultOutputParam, Type: types.I64()},
								},
							},
							{
								Key: "poly_add",
								Inputs: types.Params{
									{Name: "a", Type: types.Variable("T", &constraint)},
									{Name: "b", Type: types.Variable("T", &constraint)},
								},
								Outputs: types.Params{
									{
										Name: ir.DefaultOutputParam,
										Type: types.Variable("T", &constraint),
									},
								},
							},
						},
						Nodes:  nodes,
						Inputs: inputs,
						Edges: graph.Edges{
							{
								Source: ir.Handle{
									Node:  "float_src",
									Param: ir.DefaultOutputParam,
								},
								Target: ir.Handle{Node: "adder", Param: "a"},
							},
							{
								Source: ir.Handle{
									Node:  "int_src",
									Param: ir.DefaultOutputParam,
								},
								Target: ir.Handle{Node: "adder", Param: "b"},
							},
						},
					}
					g = MustSucceed(graph.Parse(g))
					_, diagnostics := graph.Analyze(ctx, g, NewGraphRoot(nil))
					// This should fail because poly_add expects both parameters to be
					// the same type T
					Expect(diagnostics.Ok()).To(BeFalse())
					Expect(
						diagnostics.String(),
					).To(ContainSubstring("is not compatible with"))
				},
			)

			It(
				"Should detect non-numeric type mismatches with polymorphic stages",
				func(ctx SpecContext) {
					constraint := types.NumericConstraint()
					nodes, inputs := buildNodes(
						nodeSpec{key: "str_src", typ: "string_source"},
						nodeSpec{key: "numeric_stage", typ: "poly_numeric"},
					)
					g := graph.Graph{
						Functions: []ir.Function{
							{
								Key: "string_source",
								Outputs: types.Params{
									{Name: ir.DefaultOutputParam, Type: types.String()},
								},
							},
							{
								Key: "poly_numeric",
								Inputs: types.Params{
									{
										Name: "value",
										Type: types.Variable("T", &constraint),
									},
								},
								Outputs: types.Params{
									{
										Name: ir.DefaultOutputParam,
										Type: types.Variable("T", &constraint),
									},
								},
							},
						},
						Nodes:  nodes,
						Inputs: inputs,
						Edges: graph.Edges{
							{
								Source: ir.Handle{
									Node:  "str_src",
									Param: ir.DefaultOutputParam,
								},
								Target: ir.Handle{
									Node:  "numeric_stage",
									Param: "value",
								},
							},
						},
					}
					g = MustSucceed(graph.Parse(g))
					_, diagnostics := graph.Analyze(ctx, g, NewGraphRoot(nil))
					// This should fail because string doesn't satisfy NumericConstraint
					Expect(diagnostics.Ok()).To(BeFalse())
					Expect(
						diagnostics.String(),
					).To(ContainSubstring("is not compatible with"))
				},
			)

			DescribeTable(
				"Should describe a mismatched edge into select",
				func(ctx SpecContext, t types.Type, note OmegaMatcher) {
					nodes, inputs := buildNodes(
						nodeSpec{
							key: "on",
							typ: "on",
							cfg: map[string]any{"channel": 100},
						},
						nodeSpec{key: "sel", typ: "select"},
					)
					g := arc.Graph{
						Nodes:  nodes,
						Inputs: inputs,
						Edges: graph.Edges{
							{
								Source: ir.Handle{
									Node:  "on",
									Param: ir.DefaultOutputParam,
								},
								Target: ir.Handle{
									Node:  "sel",
									Param: ir.DefaultOutputParam,
								},
							},
						},
					}
					resolver := []symbol.Symbol{{
						Name: "my_ch",
						Type: types.Chan(t),
						Kind: symbol.KindChannel,
						ID:   100,
					}}
					g = MustSucceed(graph.Parse(g))
					_, diagnostics := graph.Analyze(
						ctx, g, NewGraphRoot(nil, resolver...),
					)
					Expect(diagnostics.Ok()).To(BeFalse())
					Expect(
						diagnostics.String(),
					).To(HavePrefix("error [E2001]: type mismatch"))
					Expect(diagnostics.String()).To(ContainSubstring(
						"type mismatch: " + t.String() + " is not compatible with bool " +
							"in edge from 'on' output 'output' to 'select' input 'output'",
					))
					Expect(diagnostics.String()).To(note)
				},
				Entry("f32", types.F32(), ContainSubstring(boolHint)),
				Entry("f64", types.F64(), ContainSubstring(boolHint)),
				Entry("u8", types.U8(), ContainSubstring(boolHint)),
				Entry("i32", types.I32(), ContainSubstring(boolHint)),
				Entry("str", types.String(), Not(ContainSubstring("note:"))),
			)

			It("Should handle missing edge connections", func(ctx SpecContext) {
				nodes, inputs := buildNodes(
					nodeSpec{key: "src", typ: "source"},
					nodeSpec{key: "snk", typ: "sink"},
				)
				g := graph.Graph{
					Functions: []ir.Function{
						{
							Key: "source",
							Outputs: types.Params{
								{Name: ir.DefaultOutputParam, Type: types.F32()},
							},
						},
						{
							Key: "sink",
							Inputs: types.Params{
								{Name: ir.DefaultInputParam, Type: types.F32()},
							},
						},
					},
					Nodes:  nodes,
					Inputs: inputs,
					Edges: graph.Edges{{
						Source: ir.Handle{
							Node:  "src",
							Param: ir.DefaultOutputParam,
						},
						Target: ir.Handle{
							Node:  "nonexistent",
							Param: ir.DefaultOutputParam,
						},
					}},
				}
				g = MustSucceed(graph.Parse(g))
				_, diagnostics := graph.Analyze(ctx, g, NewGraphRoot(nil))
				Expect(diagnostics.Ok()).To(BeFalse())
				Expect(
					diagnostics.String(),
				).To(ContainSubstring("edge target node 'nonexistent' not found"))
			})

			It(
				"Should reject a node type qualified by a non-module head",
				func(ctx SpecContext) {
					nodes, inputs := buildNodes(
						nodeSpec{key: "n", typ: "source.sink"},
					)
					g := MustSucceed(graph.Parse(graph.Graph{
						Functions: []ir.Function{
							{Key: "source"},
							{
								Key: "sink",
								Inputs: types.Params{
									{Name: ir.DefaultInputParam, Type: types.F32()},
								},
							},
						},
						Nodes:  nodes,
						Inputs: inputs,
					}))
					_, diagnostics := graph.Analyze(ctx, g, NewGraphRoot(nil))
					Expect(
						diagnostics.String(),
					).To(ContainSubstring("undefined symbol: source.sink"))
				},
			)

			It(
				"Should handle invalid parameter references in edges",
				func(ctx SpecContext) {
					nodes, inputs := buildNodes(
						nodeSpec{key: "src", typ: "source"},
						nodeSpec{key: "snk", typ: "sink"},
					)
					g := graph.Graph{
						Functions: []ir.Function{
							{
								Key: "source",
								Outputs: types.Params{
									{Name: ir.DefaultOutputParam, Type: types.F32()},
								},
							},
							{
								Key: "sink",
								Inputs: types.Params{
									{Name: ir.DefaultInputParam, Type: types.F32()},
								},
							},
						},
						Nodes:  nodes,
						Inputs: inputs,
						Edges: graph.Edges{
							{Source: ir.Handle{
								Node:  "src",
								Param: ir.DefaultOutputParam,
							}, Target: ir.Handle{
								Node:  "snk",
								Param: "invalid_param",
							}},
						},
					}
					g = MustSucceed(graph.Parse(g))
					_, diagnostics := graph.Analyze(ctx, g, NewGraphRoot(nil))
					Expect(diagnostics.Ok()).To(BeFalse())
					Expect(
						diagnostics.String(),
					).To(ContainSubstring("missing required input 'input'"))
				},
			)

			It(
				"Should handle concrete type mismatches in edges",
				func(ctx SpecContext) {
					nodes, inputs := buildNodes(
						nodeSpec{key: "str_src", typ: "string_source"},
						nodeSpec{key: "num_snk", typ: "number_sink"},
					)
					g := graph.Graph{
						Functions: []ir.Function{
							{
								Key: "string_source",
								Outputs: types.Params{
									{Name: ir.DefaultOutputParam, Type: types.String()},
								},
							},
							{
								Key: "number_sink",
								Inputs: types.Params{
									{Name: "value", Type: types.F32()},
								},
							},
						},
						Nodes:  nodes,
						Inputs: inputs,
						Edges: graph.Edges{
							{
								Source: ir.Handle{
									Node:  "str_src",
									Param: ir.DefaultOutputParam,
								},
								Target: ir.Handle{Node: "num_snk", Param: "value"},
							},
						},
					}
					g = MustSucceed(graph.Parse(g))
					_, diagnostics := graph.Analyze(ctx, g, NewGraphRoot(nil))
					Expect(diagnostics.Ok()).To(BeFalse())
					Expect(diagnostics.String()).To(ContainSubstring("type mismatch"))
				},
			)
		})

		Describe("Integration", func() {
			It(
				"Should parse and analyze a complete alarm system graph",
				func(ctx SpecContext) {
					nodes, inputs := buildNodes(
						nodeSpec{
							key: "on",
							typ: "on",
							cfg: map[string]any{"channel": 12},
						},
						nodeSpec{
							key: "constant",
							typ: "constant",
							cfg: map[string]any{"value": 10},
						},
						nodeSpec{key: "ge", typ: "ge"},
						nodeSpec{
							key: "stable_for",
							typ: "stable_for",
							cfg: map[string]any{
								"duration": int(telem.Millisecond * 1),
							},
						},
						nodeSpec{key: "select", typ: "select"},
						nodeSpec{
							key: "status_success",
							typ: "status.set",
							cfg: map[string]any{
								"key_or_name": "ox_alarm",
								"message":     "OX Pressure Nominal",
								"variant":     "success",
							},
						},
						nodeSpec{
							key: "status_error",
							typ: "status.set",
							cfg: map[string]any{
								"key_or_name": "ox_alarm",
								"message":     "OX Pressure Alarm",
								"variant":     "error",
							},
						},
					)
					g := arc.Graph{
						Nodes:  nodes,
						Inputs: inputs,
						Edges: graph.Edges{
							{
								Source: ir.Handle{
									Node:  "on",
									Param: ir.DefaultOutputParam,
								},
								Target: ir.Handle{Node: "ge", Param: "a"},
							},
							{
								Source: ir.Handle{
									Node:  "constant",
									Param: ir.DefaultOutputParam,
								},
								Target: ir.Handle{Node: "ge", Param: "b"},
							},
							{
								Source: ir.Handle{
									Node:  "ge",
									Param: ir.DefaultOutputParam,
								},
								Target: ir.Handle{
									Node:  "stable_for",
									Param: ir.DefaultInputParam,
								},
							},
							{
								Source: ir.Handle{
									Node:  "stable_for",
									Param: ir.DefaultOutputParam,
								},
								Target: ir.Handle{
									Node:  "select",
									Param: ir.DefaultInputParam,
								},
							},
							// status_success/error fulfilled by input; no edges needed.
						},
					}

					// First, define the func signatures that this graph expects
					// Using polymorphic types for constant, ge, and stable_for
					// Each func gets its own type variables

					constraint := types.NumericConstraint()
					functions := []ir.Function{
						{
							Key: "on",
							Inputs: types.Params{
								{Name: "channel", Type: types.U32()},
							},
							Outputs: types.Params{
								{Name: ir.DefaultOutputParam, Type: types.F64()},
							}, // Returns sensor reading
						},
						{
							Key: "constant",
							Inputs: types.Params{
								{Name: "value", Type: types.Variable("A", &constraint)},
							},
							Outputs: types.Params{
								{
									Name: ir.DefaultOutputParam,
									Type: types.Variable("A", &constraint),
								},
							},
						},
						{
							Key: "ge",
							Inputs: types.Params{
								{Name: "a", Type: types.Variable("B", &constraint)},
								{Name: "b", Type: types.Variable("B", &constraint)},
							},
							Outputs: types.Params{
								{Name: ir.DefaultOutputParam, Type: types.U8()},
							},
						},
						{
							Key: "stable_for",
							Inputs: types.Params{
								{Name: "duration", Type: types.TimeSpan()},
								{
									Name: ir.DefaultInputParam,
									Type: types.Variable("C", nil),
								},
							},
							Outputs: types.Params{
								{
									Name: ir.DefaultOutputParam,
									Type: types.Variable("C", nil),
								},
							},
						},
						{
							Key: "select",
							Inputs: types.Params{
								{Name: ir.DefaultInputParam, Type: types.U8()},
							},
							Outputs: types.Params{
								{Name: "false", Type: types.U8()},
								{Name: "true", Type: types.U8()},
							},
						},
						{
							Key: "status.set",
							Inputs: types.Params{
								{Name: "key_or_name", Type: types.String(), Value: ""},
								{Name: "message", Type: types.String(), Value: ""},
								{Name: "variant", Type: types.String(), Value: ""},
							},
							Outputs: types.Params{
								{Name: ir.DefaultOutputParam, Type: types.String()},
							},
						},
					}

					// Convert arc.Graph to graph.Graph
					graphWithFunctions := graph.Graph{
						Functions: functions,
						Nodes:     g.Nodes,
						Inputs:    g.Inputs,
						Edges:     g.Edges,
					}

					// Parse the graph
					parsed := MustSucceed(graph.Parse(graphWithFunctions))

					// The graph should have been parsed successfully
					Expect(parsed.Nodes).To(HaveLen(7))
					Expect(parsed.Edges).To(HaveLen(4))

					// Analyze the graph
					inter, diagnostics := graph.Analyze(ctx, parsed, NewGraphRoot(nil))

					// The analysis should succeed
					Expect(diagnostics).To(HaveNoDiagnostics())

					// Verify the graph structure
					Expect(inter.Nodes).To(HaveLen(7))

					// Verify specific nodes exist and have correct types
					onNode := MustSucceed(inter.Symbols.Resolve(ctx, "on"))
					Expect(onNode.Type.Kind).To(Equal(types.KindFunction))

					// Verify the edges create the correct flow
					// on -> ge.a, constant -> ge.b
					// ge -> stable_for
					// stable_for -> select
					// status_success and status_error are fulfilled by input, not
					// edges.
					Expect(inter.Edges).To(HaveLen(4))

					// Verify inputs were parsed correctly
					Expect(parsed.Inputs["constant"]).To(HaveKeyWithValue("value", 10))
					Expect(
						parsed.Inputs["stable_for"],
					).To(HaveKeyWithValue("duration", int(telem.Millisecond)))

					// Verify polymorphic node instances have concrete resolved types
					// func definitions stay polymorphic, but each node instance gets
					// concrete types

					// The constant node should have concrete F64 type
					// (since it connects to "ge" which receives F64 from "on")
					constantIRNode, _ := lo.Find(
						inter.Nodes,
						func(n ir.Node) bool { return n.Key == "constant" },
					)
					constantReturnType := MustBeOK(
						constantIRNode.Outputs.Get(ir.DefaultOutputParam),
					)
					Expect(constantReturnType.Type).To(Equal(types.F64()))

					// The ge node should have concrete F64 parameters
					// (since it receives F64 inputs from "on" and "constant")
					geIRNode, _ := lo.Find(
						inter.Nodes,
						func(n ir.Node) bool { return n.Key == "ge" },
					)
					aParam := MustBeOK(geIRNode.Inputs.Get("a"))
					Expect(aParam.Type).To(Equal(types.F64()))
					bParam := MustBeOK(geIRNode.Inputs.Get("b"))
					Expect(bParam.Type).To(Equal(types.F64()))

					// The stable_for node should have concrete U8 types
					// (since it receives U8 from "ge" comparison result)
					stableIRNode, _ := lo.Find(
						inter.Nodes,
						func(n ir.Node) bool { return n.Key == "stable_for" },
					)
					inputParam := MustBeOK(
						stableIRNode.Inputs.Get(ir.DefaultInputParam),
					)
					Expect(inputParam.Type).To(Equal(types.U8()))
					stableReturnParam := MustBeOK(
						stableIRNode.Outputs.Get(ir.DefaultOutputParam),
					)
					Expect(stableReturnParam.Type).To(Equal(types.U8()))
				},
			)
		})

		It(
			"Should analyze set_authority with a non-uint8 channel",
			func(ctx SpecContext) {
				nodes, inputs := buildNodes(
					nodeSpec{
						key: "on",
						typ: "on",
						cfg: map[string]any{"channel": 10057},
					},
					nodeSpec{key: "set_auth", typ: "set_authority", cfg: map[string]any{
						"value":   200,
						"channel": 10057,
					}},
				)
				g := arc.Graph{
					Functions: []ir.Function{
						{
							Key: "on",
							Inputs: types.Params{
								{Name: "channel", Type: types.Chan(types.F64())},
							},
							Outputs: types.Params{
								{Name: ir.DefaultOutputParam, Type: types.F64()},
							},
						},
					},
					Nodes:  nodes,
					Inputs: inputs,
				}
				resolver := []symbol.Symbol{{
					Name: "f64_sensor",
					Type: types.WriteChan(types.F64()),
					Kind: symbol.KindChannel,
					ID:   10057,
				}}
				g = MustSucceed(graph.Parse(g))
				_, diagnostics := graph.Analyze(ctx, g, NewGraphRoot(nil, resolver...))
				Expect(diagnostics).To(HaveNoDiagnostics())
			},
		)

		It(
			"Should analyze control.set_authority with a non-uint8 channel",
			func(ctx SpecContext) {
				nodes, inputs := buildNodes(
					nodeSpec{
						key: "on",
						typ: "on",
						cfg: map[string]any{"channel": 10057},
					},
					nodeSpec{
						key: "set_auth",
						typ: "control.set_authority",
						cfg: map[string]any{
							"value":   200,
							"channel": 10057,
						},
					},
				)
				g := arc.Graph{
					Functions: []ir.Function{
						{
							Key: "on",
							Inputs: types.Params{
								{Name: "channel", Type: types.Chan(types.F64())},
							},
							Outputs: types.Params{
								{Name: ir.DefaultOutputParam, Type: types.F64()},
							},
						},
					},
					Nodes:  nodes,
					Inputs: inputs,
				}
				resolver := []symbol.Symbol{{
					Name: "f64_sensor",
					Type: types.WriteChan(types.F64()),
					Kind: symbol.KindChannel,
					ID:   10057,
				}}
				g = MustSucceed(graph.Parse(g))
				_, diagnostics := graph.Analyze(ctx, g, NewGraphRoot(nil, resolver...))
				Expect(diagnostics).To(HaveNoDiagnostics())
			},
		)

		It("Should reject set_authority with a read channel", func(ctx SpecContext) {
			nodes, inputs := buildNodes(
				nodeSpec{key: "set_auth", typ: "set_authority", cfg: map[string]any{
					"value":   200,
					"channel": 10058,
				}},
			)
			g := arc.Graph{
				Nodes:  nodes,
				Inputs: inputs,
			}
			resolver := []symbol.Symbol{{
				Name: "f64_sensor",
				Type: types.ReadChan(types.F64()),
				Kind: symbol.KindChannel,
				ID:   10058,
			}}
			g = MustSucceed(graph.Parse(g))
			_, diagnostics := graph.Analyze(ctx, g, NewGraphRoot(nil, resolver...))
			Expect(diagnostics.Ok()).To(BeFalse())
		})

		Describe("Edge Validation", func() {
			Describe("Type Matching", func() {
				It("Should validate series type matching", func(ctx SpecContext) {
					nodes, inputs := buildNodes(
						nodeSpec{key: "src", typ: "series_f32_source"},
						nodeSpec{key: "snk_mismatch", typ: "series_i64_sink"},
					)
					g := graph.Graph{
						Functions: []ir.Function{
							{
								Key: "series_f32_source",
								Outputs: types.Params{
									{
										Name: ir.DefaultOutputParam,
										Type: types.Series(types.F32()),
									},
								},
							},
							{
								Key: "series_i64_sink",
								Inputs: types.Params{
									{
										Name: ir.DefaultInputParam,
										Type: types.Series(types.I64()),
									},
								},
							},
						},
						Nodes:  nodes,
						Inputs: inputs,
						Edges: graph.Edges{
							{
								Source: ir.Handle{
									Node:  "src",
									Param: ir.DefaultOutputParam,
								},
								Target: ir.Handle{
									Node:  "snk_mismatch",
									Param: ir.DefaultInputParam,
								},
							},
						},
					}
					g = MustSucceed(graph.Parse(g))
					_, diagnostics := graph.Analyze(ctx, g, NewGraphRoot(nil))
					Expect(diagnostics.Ok()).To(BeFalse())
					Expect(diagnostics.String()).To(ContainSubstring("type mismatch"))
				})

				It(
					"Should succeed when all required inputs are connected",
					func(ctx SpecContext) {
						nodes, inputs := buildNodes(
							nodeSpec{key: "src1", typ: "source"},
							nodeSpec{key: "src2", typ: "source"},
							nodeSpec{key: "dual", typ: "dual_input"},
						)
						g := graph.Graph{
							Functions: []ir.Function{
								{
									Key: "source",
									Outputs: types.Params{
										{
											Name: ir.DefaultOutputParam,
											Type: types.F32(),
										},
									},
								},
								{
									Key: "dual_input",
									Inputs: types.Params{
										{Name: "a", Type: types.F32()},
										{Name: "b", Type: types.F32()},
									},
									Outputs: types.Params{
										{
											Name: ir.DefaultOutputParam,
											Type: types.F32(),
										},
									},
								},
							},
							Nodes:  nodes,
							Inputs: inputs,
							Edges: graph.Edges{
								{
									Source: ir.Handle{
										Node:  "src1",
										Param: ir.DefaultOutputParam,
									},
									Target: ir.Handle{Node: "dual", Param: "a"},
								},
								{
									Source: ir.Handle{
										Node:  "src2",
										Param: ir.DefaultOutputParam,
									},
									Target: ir.Handle{Node: "dual", Param: "b"},
								},
							},
						}
						g = MustSucceed(graph.Parse(g))
						inter, diagnostics := graph.Analyze(ctx, g, NewGraphRoot(nil))
						Expect(diagnostics).To(HaveNoDiagnostics())
						Expect(inter.Edges).To(HaveLen(2))
					},
				)

				It(
					"Should allow nodes with no inputs to exist without edges",
					func(ctx SpecContext) {
						nodes, inputs := buildNodes(
							nodeSpec{key: "src1", typ: "source_only"},
							nodeSpec{key: "src2", typ: "source_only"},
						)
						g := graph.Graph{
							Functions: []ir.Function{
								{
									Key: "source_only",
									Outputs: types.Params{
										{
											Name: ir.DefaultOutputParam,
											Type: types.F32(),
										},
									},
								},
							},
							Nodes:  nodes,
							Inputs: inputs,
							Edges:  graph.Edges{},
						}
						g = MustSucceed(graph.Parse(g))
						inter, diagnostics := graph.Analyze(ctx, g, NewGraphRoot(nil))
						Expect(diagnostics).To(HaveNoDiagnostics())
						Expect(inter.Nodes).To(HaveLen(2))
					},
				)
			})

			Describe("Missing Required Edges", func() {
				It(
					"Should return an error when a graph is missing a required edge",
					func(ctx SpecContext) {
						nodes, inputs := buildNodes(
							nodeSpec{key: "src1", typ: "source"},
							nodeSpec{key: "add1", typ: "add"},
						)
						g := graph.Graph{
							Functions: []ir.Function{
								{
									Key: "source",
									Outputs: types.Params{
										{
											Name: ir.DefaultOutputParam,
											Type: types.F32(),
										},
									},
								},
								{
									Key: "add",
									Inputs: types.Params{
										{Name: ir.LHSInputParam, Type: types.F32()},
										{Name: ir.RHSInputParam, Type: types.F32()},
									},
								},
							},
							Nodes:  nodes,
							Inputs: inputs,
							Edges: graph.Edges{
								{
									Source: ir.Handle{
										Node:  "src1",
										Param: ir.DefaultOutputParam,
									},
									Target: ir.Handle{
										Node:  "add1",
										Param: ir.LHSInputParam,
									},
								},
							},
						}
						g = MustSucceed(graph.Parse(g))
						_, diagnostics := graph.Analyze(ctx, g, NewGraphRoot(nil))
						Expect(diagnostics.Ok()).To(BeFalse(), diagnostics.String())
						Expect(
							diagnostics,
						).To(MatchError(ContainSubstring("missing required input 'b'")))
					},
				)

				It(
					"Should not return an error when the edge is optional",
					func(ctx SpecContext) {
						nodes, inputs := buildNodes(
							nodeSpec{key: "src1", typ: "source"},
							nodeSpec{key: "add1", typ: "add"},
						)
						g := graph.Graph{
							Functions: []ir.Function{
								{
									Key: "source",
									Outputs: types.Params{
										{
											Name: ir.DefaultOutputParam,
											Type: types.F32(),
										},
									},
								},
								{
									Key: "add",
									Inputs: types.Params{
										{Name: ir.LHSInputParam, Type: types.F32()},
										{
											Name:  ir.RHSInputParam,
											Type:  types.F32(),
											Value: 1,
										},
									},
								},
							},
							Nodes:  nodes,
							Inputs: inputs,
							Edges: graph.Edges{
								{
									Source: ir.Handle{
										Node:  "src1",
										Param: ir.DefaultOutputParam,
									},
									Target: ir.Handle{
										Node:  "add1",
										Param: ir.LHSInputParam,
									},
								},
							},
						}
						g = MustSucceed(graph.Parse(g))
						_, diagnostics := graph.Analyze(ctx, g, NewGraphRoot(nil))
						Expect(diagnostics).To(HaveNoDiagnostics())
					},
				)
			})
		})

		Describe("Duplicate Edge Targets", func() {
			It(
				"Should error when multiple edges target the same input parameter",
				func(ctx SpecContext) {
					nodes, inputs := buildNodes(
						nodeSpec{key: "src1", typ: "source"},
						nodeSpec{key: "src2", typ: "source"},
						nodeSpec{key: "proc", typ: "processor"},
					)
					g := graph.Graph{
						Functions: []ir.Function{
							{
								Key: "source",
								Outputs: types.Params{
									{Name: ir.DefaultOutputParam, Type: types.F32()},
								},
							},
							{
								Key: "processor",
								Inputs: types.Params{
									{Name: "input", Type: types.F32()},
								},
								Outputs: types.Params{
									{Name: ir.DefaultOutputParam, Type: types.F32()},
								},
							},
						},
						Nodes:  nodes,
						Inputs: inputs,
						Edges: graph.Edges{
							{
								Source: ir.Handle{
									Node:  "src1",
									Param: ir.DefaultOutputParam,
								},
								Target: ir.Handle{Node: "proc", Param: "input"},
							},
							{
								Source: ir.Handle{
									Node:  "src2",
									Param: ir.DefaultOutputParam,
								},
								Target: ir.Handle{Node: "proc", Param: "input"},
							},
						},
					}
					g = MustSucceed(graph.Parse(g))
					_, diagnostics := graph.Analyze(ctx, g, NewGraphRoot(nil))
					Expect(diagnostics.Ok()).To(BeFalse())
					Expect(diagnostics.String()).To(ContainSubstring("multiple edges"))
				},
			)

			It(
				"Should allow multiple edges from the same source parameter",
				func(ctx SpecContext) {
					nodes, inputs := buildNodes(
						nodeSpec{key: "src", typ: "source"},
						nodeSpec{key: "snk1", typ: "sink"},
						nodeSpec{key: "snk2", typ: "sink"},
					)
					g := graph.Graph{
						Functions: []ir.Function{
							{
								Key: "source",
								Outputs: types.Params{
									{Name: ir.DefaultOutputParam, Type: types.F32()},
								},
							},
							{
								Key: "sink",
								Inputs: types.Params{
									{Name: "input", Type: types.F32()},
								},
							},
						},
						Nodes:  nodes,
						Inputs: inputs,
						Edges: graph.Edges{
							{
								Source: ir.Handle{
									Node:  "src",
									Param: ir.DefaultOutputParam,
								},
								Target: ir.Handle{Node: "snk1", Param: "input"},
							},
							{
								Source: ir.Handle{
									Node:  "src",
									Param: ir.DefaultOutputParam,
								},
								Target: ir.Handle{Node: "snk2", Param: "input"},
							},
						},
					}
					g = MustSucceed(graph.Parse(g))
					inter, diagnostics := graph.Analyze(ctx, g, NewGraphRoot(nil))
					Expect(diagnostics).To(HaveNoDiagnostics())
					Expect(inter.Edges).To(HaveLen(2))
				},
			)
		})

		Describe("Malformed Node Input", func() {
			DescribeTable(
				"Should report a clear diagnostic instead of failing to resolve an empty type",
				func(ctx SpecContext, cfg msgpack.EncodedJSON, expected string) {
					g := graph.Graph{
						Nodes:  graph.Nodes{{Key: "n1"}},
						Inputs: map[string]msgpack.EncodedJSON{"n1": cfg},
					}
					g = MustSucceed(graph.Parse(g))
					_, diagnostics := graph.Analyze(ctx, g, NewGraphRoot(nil))
					Expect(diagnostics.Ok()).To(BeFalse(), diagnostics.String())
					Expect(diagnostics.String()).To(ContainSubstring(expected))
				},
				Entry("missing type key",
					msgpack.EncodedJSON{"channel": 12},
					"node 'n1' is missing its function type"),
				Entry("nil input entry",
					msgpack.EncodedJSON(nil),
					"node 'n1' is missing its function type"),
				Entry("non-string type",
					msgpack.EncodedJSON{"type": 42},
					"node 'n1' function type must be a string, got int"),
			)
		})
	})

	Describe("Qualified Module Names", func() {
		It("Should analyze bare select", func(ctx SpecContext) {
			nodes, inputs := buildNodes(
				nodeSpec{key: "on", typ: "on", cfg: map[string]any{"channel": 100}},
				nodeSpec{key: "sel", typ: "select"},
			)
			g := arc.Graph{
				Functions: []ir.Function{
					{
						Key: "on",
						Inputs: types.Params{
							{Name: "channel", Type: types.Chan(types.U8())},
						},
						Outputs: types.Params{
							{Name: ir.DefaultOutputParam, Type: types.Bool()},
						},
					},
				},
				Nodes:  nodes,
				Inputs: inputs,
				Edges: graph.Edges{
					{
						Source: ir.Handle{Node: "on", Param: ir.DefaultOutputParam},
						Target: ir.Handle{Node: "sel", Param: ir.DefaultOutputParam},
					},
				},
			}
			resolver := []symbol.Symbol{{
				Name: "flag",
				Type: types.Chan(types.U8()),
				Kind: symbol.KindChannel,
				ID:   100,
			}}
			g = MustSucceed(graph.Parse(g))
			inter, diagnostics := graph.Analyze(ctx, g, NewGraphRoot(nil, resolver...))
			Expect(diagnostics).To(HaveNoDiagnostics())
			Expect(inter.Nodes).To(HaveLen(2))
		})

		It("Should analyze stable.for with qualified name", func(ctx SpecContext) {
			nodes, inputs := buildNodes(
				nodeSpec{key: "on", typ: "on", cfg: map[string]any{"channel": 100}},
				nodeSpec{key: "sf", typ: "stable.for", cfg: map[string]any{
					"duration": int(telem.Millisecond),
				}},
			)
			g := arc.Graph{
				Functions: []ir.Function{
					{
						Key: "on",
						Inputs: types.Params{
							{Name: "channel", Type: types.Chan(types.U8())},
						},
						Outputs: types.Params{
							{Name: ir.DefaultOutputParam, Type: types.U8()},
						},
					},
				},
				Nodes:  nodes,
				Inputs: inputs,
				Edges: graph.Edges{
					{
						Source: ir.Handle{Node: "on", Param: ir.DefaultOutputParam},
						Target: ir.Handle{Node: "sf", Param: ir.DefaultInputParam},
					},
				},
			}
			resolver := []symbol.Symbol{{
				Name: "sensor",
				Type: types.Chan(types.U8()),
				Kind: symbol.KindChannel,
				ID:   100,
			}}
			g = MustSucceed(graph.Parse(g))
			inter, diagnostics := graph.Analyze(ctx, g, NewGraphRoot(nil, resolver...))
			Expect(diagnostics).To(HaveNoDiagnostics())
			Expect(inter.Nodes).To(HaveLen(2))
		})
		It("Should analyze status.set with qualified name", func(ctx SpecContext) {
			nodes, inputs := buildNodes(
				nodeSpec{key: "on", typ: "on", cfg: map[string]any{"channel": 100}},
				nodeSpec{key: "ss", typ: "status.set", cfg: map[string]any{
					"key_or_name": "ox_alarm",
					"message":     "Overpressure",
					"variant":     "error",
				}},
			)
			g := arc.Graph{
				Functions: []ir.Function{
					{
						Key: "on",
						Inputs: types.Params{
							{Name: "channel", Type: types.Chan(types.U8())},
						},
						Outputs: types.Params{
							{Name: ir.DefaultOutputParam, Type: types.U8()},
						},
					},
				},
				Nodes:  nodes,
				Inputs: inputs,
				Edges: graph.Edges{
					{
						Source: ir.Handle{Node: "on", Param: ir.DefaultOutputParam},
						Target: ir.Handle{Node: "ss", Param: ir.DefaultOutputParam},
					},
				},
			}
			statusFnType := types.Function(types.FunctionProperties{
				Inputs: types.Params{
					{Name: "key_or_name", Type: types.String()},
					{Name: "message", Type: types.String()},
					{Name: "variant", Type: types.String()},
				},
			})
			statusModule := &symbol.Symbol{Name: "status", Kind: symbol.KindModule}
			statusModule.AddChild(&symbol.Symbol{
				Name: "set",
				Kind: symbol.KindFunction,
				Exec: symbol.ExecFlow,
				Type: statusFnType,
			})
			channels := []symbol.Symbol{
				{
					Name: "sensor",
					Type: types.Chan(types.U8()),
					Kind: symbol.KindChannel,
					ID:   100,
				},
			}
			root := symbol.NewRoot(nil, stl.NewSymbols())
			for i := range channels {
				s := channels[i]
				root.Parent.AddChild(&s)
			}
			symbol.AutoImportModules(root)
			root.Parent.AddChild(statusModule)
			root.AddChild(&symbol.Symbol{
				Name:   "status",
				Kind:   symbol.KindModuleAlias,
				Target: statusModule,
				Parent: root,
			})
			g = MustSucceed(graph.Parse(g))
			inter, diagnostics := graph.Analyze(ctx, g, root)
			Expect(diagnostics).To(HaveNoDiagnostics())
			Expect(inter.Nodes).To(HaveLen(2))
		})
	})
})
