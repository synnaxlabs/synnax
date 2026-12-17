// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package arc_test

import (
	"encoding/binary"
	"slices"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/arc"
	"github.com/synnaxlabs/arc/ir"
	programpb "github.com/synnaxlabs/arc/program/pb"
	"github.com/synnaxlabs/arc/stl"
	"github.com/synnaxlabs/arc/stl/channels"
	"github.com/synnaxlabs/arc/symbol"
	. "github.com/synnaxlabs/arc/symbol/testutil"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Dashed names keep -> intact", func() {
	root := func() *symbol.Symbol {
		r := symbol.NewRoot(nil, stl.NewSymbols())
		syms := []symbol.Symbol{
			{
				Name: "ox_pt_1",
				Kind: symbol.KindChannel,
				Type: types.Chan(types.F32()),
				ID:   1,
			},
			{
				Name: "ox_pt_doubled",
				Kind: symbol.KindChannel,
				Type: types.Chan(types.F32()),
				ID:   2,
			},
			{
				Name: "ox-pt-1",
				Kind: symbol.KindChannel,
				Type: types.Chan(types.F32()),
				ID:   3,
			},
			{
				Name: "ox-pt-doubled",
				Kind: symbol.KindChannel,
				Type: types.Chan(types.F32()),
				ID:   4,
			},
		}
		for i := range syms {
			r.Parent.AddChild(&syms[i])
		}
		return r
	}
	It("resolves routing whether or not -> is spaced", func(ctx SpecContext) {
		fn := "func calc() {val f32} f32 { return val * 2 }\n"
		opt := arc.WithAllowDashedNames(true)
		MustSucceed(
			arc.CompileText(
				ctx,
				arc.Text{Raw: fn + "ox_pt_1 -> calc() -> ox_pt_doubled"},
				root(),
				opt,
			),
		)
		MustSucceed(
			arc.CompileText(
				ctx,
				arc.Text{Raw: fn + "ox_pt_1->calc()->ox_pt_doubled"},
				root(),
				opt,
			),
		)
	})

	It("resolves channel names containing dashes", func(ctx SpecContext) {
		fn := "func calc() {val f32} f32 { return val * 2 }\n"
		MustSucceed(arc.CompileText(
			ctx,
			arc.Text{Raw: fn + "ox-pt-1 -> calc() -> ox-pt-doubled"},
			root(),
			arc.WithAllowDashedNames(true),
		))
	})

	It(
		"keeps spaced subtraction working alongside dashed names",
		func(ctx SpecContext) {
			fn := "func calc() {val f32} f32 { return val - 1.0 }\n"
			MustSucceed(arc.CompileText(
				ctx,
				arc.Text{Raw: fn + "ox-pt-1 -> calc() -> ox-pt-doubled"},
				root(),
				arc.WithAllowDashedNames(true),
			))
		},
	)

	It("keeps subtract-assign working alongside dashed names", func(ctx SpecContext) {
		fn := "func calc() {val f32} f32 {\n\tx f32 := val\n\tx -= 1.0\n\treturn x\n}\n"
		MustSucceed(arc.CompileText(
			ctx,
			arc.Text{Raw: fn + "ox-pt-1 -> calc() -> ox-pt-doubled"},
			root(),
			arc.WithAllowDashedNames(true),
		))
	})
})

var _ = Describe("Arc", func() {
	compile := func(ctx SpecContext, code string, channels ...symbol.Symbol) arc.Program {
		GinkgoHelper()
		t := arc.Text{Raw: code}
		Expect(t.Raw).ToNot(BeEmpty())
		root := symbol.NewRoot(nil, stl.NewSymbols())
		for i := range channels {
			s := channels[i]
			root.Parent.AddChild(&s)
		}
		return MustSucceed(arc.CompileText(ctx, t, root))
	}

	findNodeByType := func(nodes ir.Nodes, nodeType string) ir.Node {
		GinkgoHelper()
		for _, n := range nodes {
			if n.Type == nodeType {
				return n
			}
		}
		Fail("node with type " + nodeType + " not found")
		return ir.Node{}
	}

	// findTopLevelScope returns the scope keyed key, or the first copy of the stage or
	// sequence named key. Fails the spec if the program holds neither.
	findTopLevelScope := func(prog arc.Program, key string) ir.Scope {
		GinkgoHelper()
		var find func(s ir.Scope) *ir.Scope
		find = func(s ir.Scope) *ir.Scope {
			for _, m := range slices.Concat(slices.Concat(s.Strata...), s.Steps) {
				if m.Scope == nil {
					continue
				}
				if m.Scope.Key == key || strings.HasPrefix(m.Scope.Key, "$"+key+"_") {
					return m.Scope
				}
				if found := find(*m.Scope); found != nil {
					return found
				}
			}
			return nil
		}
		if found := find(prog.Root); found != nil {
			return *found
		}
		Fail("expected scope '" + key + "'")
		return ir.Scope{}
	}

	// findMember returns the member with the given key in a scope's
	// Steps (sequential) or its Strata (parallel).
	findMember := func(scope ir.Scope, key string) ir.Member {
		GinkgoHelper()
		for _, m := range scope.Steps {
			if m.Key() == key {
				return m
			}
		}
		for _, stratum := range scope.Strata {
			for _, m := range stratum {
				if m.Key() == key {
					return m
				}
			}
		}
		Fail("expected member '" + key + "' in scope '" + scope.Key + "'")
		return ir.Member{}
	}

	// scopeNodeRefs collects every leaf-node key reachable within a scope
	// (across all strata and direct steps).
	scopeNodeRefs := func(scope ir.Scope) []string {
		var keys []string
		var walk func(s ir.Scope)
		walk = func(s ir.Scope) {
			for _, stratum := range s.Strata {
				for _, m := range stratum {
					if m.NodeKey != nil {
						keys = append(keys, *m.NodeKey)
					} else if m.Scope != nil {
						walk(*m.Scope)
					}
				}
			}
			for _, m := range s.Steps {
				if m.NodeKey != nil {
					keys = append(keys, *m.NodeKey)
				} else if m.Scope != nil {
					walk(*m.Scope)
				}
			}
		}
		walk(scope)
		return keys
	}

	// nextMember returns the member following key in a sequential scope's
	// Steps slice, or ok=false if key is the last or not found.
	nextMember := func(scope ir.Scope, key string) (ir.Member, bool) {
		for i, m := range scope.Steps {
			if m.Key() == key {
				if i+1 < len(scope.Steps) {
					return scope.Steps[i+1], true
				}
				return ir.Member{}, false
			}
		}
		return ir.Member{}, false
	}

	// isStageMember reports whether the member wraps a parallel scope.
	isStageMember := func(m ir.Member) bool {
		return m.Scope != nil && m.Scope.Mode == ir.ScopeModeParallel
	}

	// isFlowMember reports whether the member wraps a parallel scope that
	// came from an anonymous flow step. Under the current analyzer both
	// stage and flow steps lower to PARALLEL+GATED scopes; flow steps are
	// identified by a synthesized "step_N" key.
	isFlowMember := func(m ir.Member) bool {
		return m.Scope != nil &&
			m.Scope.Mode == ir.ScopeModeParallel &&
			strings.HasPrefix(m.Key(), "step_")
	}

	_ = nextMember
	_ = isStageMember
	_ = isFlowMember
	_ = scopeNodeRefs
	_ = findMember
	_ = findTopLevelScope

	It("Should compile a basic calculated channel", func(ctx SpecContext) {
		mod := compile(ctx,
			`func calc() {val f32} f32 {
    return val * 2
}

ox_pt_1 -> calc() -> ox_pt_doubled`,
			symbol.Symbol{
				Name: "ox_pt_1",
				Kind: symbol.KindChannel,
				Type: types.Chan(types.F32()),
				ID:   1,
			},
			symbol.Symbol{
				Name: "ox_pt_doubled",
				Kind: symbol.KindChannel,
				Type: types.Chan(types.F32()),
				ID:   2,
			})

		Expect(mod.Functions).To(HaveLen(1))
		calcFunc := MustBeOk(mod.Functions.Find("calc"))
		Expect(calcFunc.Key).To(Equal("calc"))
		Expect(calcFunc.Inputs).To(HaveLen(1))
		valParam := MustBeOk(calcFunc.Inputs.Get("val"))
		Expect(valParam.Type.Kind).To(Equal(types.KindF32))
		Expect(calcFunc.Outputs).To(HaveLen(1))
		outputParam := MustBeOk(calcFunc.Outputs.Get("output"))
		Expect(outputParam.Type.Kind).To(Equal(types.KindF32))

		Expect(mod.Nodes).To(HaveLen(3))

		onNode := findNodeByType(mod.Nodes, "on")
		Expect(onNode.Channels.Read).To(HaveKey(uint32(1)))
		Expect(onNode.Outputs).To(HaveLen(1))
		Expect(onNode.Outputs.Has("output")).To(BeTrue())

		calcNode := findNodeByType(mod.Nodes, "calc")
		Expect(calcNode.Inputs).To(HaveLen(1))
		Expect(calcNode.Inputs.Has("val")).To(BeTrue())
		Expect(calcNode.Outputs).To(HaveLen(1))
		Expect(calcNode.Outputs.Has("output")).To(BeTrue())

		writeNode := findNodeByType(mod.Nodes, "write")
		Expect(writeNode.Channels.Write).To(HaveKey(uint32(2)))
		Expect(writeNode.Inputs).To(HaveLen(2))

		Expect(mod.Edges).To(HaveLen(2))

		edge1 := MustBeOk(
			mod.Edges.FindByTarget(ir.Handle{Node: calcNode.Key, Param: "val"}),
		)
		Expect(edge1.Source.Node).To(Equal(onNode.Key))
		Expect(edge1.Source.Param).To(Equal("output"))
		Expect(edge1.Kind).To(Equal(ir.EdgeKindContinuous))

		edge2 := MustBeOk(lo.Find(mod.Edges, func(e ir.Edge) bool {
			return e.Source == ir.Handle{Node: calcNode.Key, Param: "output"}
		}))
		Expect(edge2.Target.Node).To(Equal(writeNode.Key))
		Expect(edge2.Kind).To(Equal(ir.EdgeKindContinuous))

		// Root strata reflect the linear dependency chain: on → calc → write.
		Expect(mod.Root.Strata).To(HaveLen(3))
		stratumKeys := func(stratum ir.Members) []string {
			keys := make([]string, 0, len(stratum))
			for _, m := range stratum {
				keys = append(keys, m.Key())
			}
			return keys
		}
		Expect(stratumKeys(mod.Root.Strata[0])).To(ContainElement(onNode.Key))
		Expect(stratumKeys(mod.Root.Strata[1])).To(ContainElement(calcNode.Key))
		Expect(stratumKeys(mod.Root.Strata[2])).To(ContainElement(writeNode.Key))
	})

	It("Should compile a one-stage sequence", func(ctx SpecContext) {
		mod := compile(ctx,
			`sequence seg() {
    stage init {
        1 -> output
    }
}
inline stage {
    inline seg()
}`,
			symbol.Symbol{
				Name: "output",
				Kind: symbol.KindChannel,
				Type: types.Chan(types.F32()),
				ID:   1,
			})

		seg := findTopLevelScope(mod, "seg")
		Expect(seg.Mode).To(Equal(ir.ScopeModeSequential))
		Expect(seg.Steps).To(HaveLen(1))
		Expect(seg.Steps[0].Key()).To(Equal("init"))

		init := findMember(seg, "init")
		Expect(init.Scope).ToNot(BeNil())
		Expect(scopeNodeRefs(*init.Scope)).To(HaveLen(2))

		// Only constant + write nodes exist; no synthesized stage_entry
		// under the new IR.
		Expect(mod.Nodes).To(HaveLen(2))
		constNode := findNodeByType(mod.Nodes, "constant")
		Expect(constNode.Inputs).To(HaveLen(1))

		writeNode := findNodeByType(mod.Nodes, "write")
		Expect(writeNode.Channels.Write).To(HaveKey(uint32(1)))

		Expect(mod.Edges).To(HaveLen(1))
		edge := MustBeOk(
			mod.Edges.FindByTarget(ir.Handle{Node: writeNode.Key, Param: "input"}),
		)
		Expect(edge.Source.Node).To(Equal(constNode.Key))
		Expect(edge.Kind).To(Equal(ir.EdgeKindContinuous))

		Expect(init.Scope.Strata).To(HaveLen(2))
		stratumKeys := func(stratum ir.Members) []string {
			out := make([]string, 0, len(stratum))
			for _, m := range stratum {
				out = append(out, m.Key())
			}
			return out
		}
		Expect(stratumKeys(init.Scope.Strata[0])).To(ContainElement(constNode.Key))
		Expect(stratumKeys(init.Scope.Strata[1])).To(ContainElement(writeNode.Key))
	})

	It("Should compile a WASM-only call at the head of a flow", func(ctx SpecContext) {
		mod := compile(ctx, `len(label) -> count`,
			symbol.Symbol{
				Name: "label",
				Kind: symbol.KindChannel,
				Type: types.Chan(types.String()),
				ID:   1,
			},
			symbol.Symbol{
				Name: "count",
				Kind: symbol.KindChannel,
				Type: types.Chan(types.I64()),
				ID:   2,
			},
		)
		node := findNodeByType(mod.Nodes, "expression_0")
		Expect(node.Outputs[0].Type).To(Equal(types.I64()))
		Expect(mod.WASM).ToNot(BeEmpty())
	})

	DescribeTable(
		"Should call a built-in function when a channel has its name",
		func(ctx SpecContext, source string) {
			resolver := StaticResolver{
				{
					Name: "label",
					Kind: symbol.KindChannel,
					Type: types.Chan(types.String()),
					ID:   1,
				},
				{
					Name: "count",
					Kind: symbol.KindChannel,
					Type: types.Chan(types.I64()),
					ID:   2,
				},
				{
					Name: "cmd",
					Kind: symbol.KindChannel,
					Type: types.Chan(types.U8()),
					ID:   3,
				},
				{
					Name: "len",
					Kind: symbol.KindChannel,
					Type: types.Chan(types.F32()),
					ID:   4,
				},
				{
					Name: "set_authority",
					Kind: symbol.KindChannel,
					Type: types.Chan(types.F32()),
					ID:   5,
				},
			}
			root := symbol.NewRoot(resolver, stl.NewSymbols())
			MustSucceed(arc.CompileText(ctx, arc.Text{Raw: source}, root))
		},
		Entry("in a flow expression", `len(label) -> count`),
		Entry(
			"in a func body",
			"func size() {s str} i64 { return len(s) }\nlabel -> size() -> count",
		),
		Entry("as a flow node", `cmd -> set_authority(value=200, channel=cmd)`),
	)

	It("Should compile a three stage sequence", func(ctx SpecContext) {
		mod := compile(ctx, `
start_seq_cmd => main()

sequence main() {
    stage press {
        1 -> press_vlv_cmd
        press_pt > 50 => next
    }
    stage stop {
        0 -> press_vlv_cmd
    }
}
`, symbol.Symbol{
			Name: "press_vlv_cmd",
			Kind: symbol.KindChannel,
			Type: types.Chan(types.U8()),
			ID:   1,
		},
			symbol.Symbol{
				Name: "vent_vlv_cmd",
				Kind: symbol.KindChannel,
				Type: types.Chan(types.U8()),
				ID:   4,
			},
			symbol.Symbol{
				Name: "press_pt",
				Kind: symbol.KindChannel,
				Type: types.Chan(types.F32()),
				ID:   2,
			},
			symbol.Symbol{
				Name: "start_seq_cmd",
				Kind: symbol.KindChannel,
				Type: types.Chan(types.U8()),
				ID:   3,
			})

		main := findTopLevelScope(mod, "main")
		Expect(main.Steps).To(HaveLen(2))

		press := findMember(main, "press")
		Expect(press.Scope).ToNot(BeNil())
		Expect(scopeNodeRefs(*press.Scope)).ToNot(BeEmpty())

		stop := findMember(main, "stop")
		Expect(stop.Scope).ToNot(BeNil())
		Expect(scopeNodeRefs(*stop.Scope)).ToNot(BeEmpty())

		nextAfterPress, ok := nextMember(main, "press")
		Expect(ok).To(BeTrue())
		Expect(nextAfterPress.Key()).To(Equal("stop"))

		_, ok = nextMember(main, "stop")
		Expect(ok).To(BeFalse())

		// press → stop transition comes from `press_pt > 50 => next`.
		Expect(main.Transitions).To(HaveLen(1))

		continuousEdges := lo.Filter(mod.Edges, func(e ir.Edge, _ int) bool {
			return e.Kind == ir.EdgeKindContinuous
		})
		Expect(continuousEdges).To(HaveLen(3))
	})

	It("Should correctly generate strata for a loop", func(ctx SpecContext) {
		mod := compile(ctx, `
		start_seq_cmd => main()

		func expr() {in f32} bool {
		    return in > 2
		}

		func expr2() {in f32} bool {
		    return in < 0.3
		}

		sequence main() {
		    stage press {
		        1 -> press_vlv_cmd
		        press_pt -> expr() => next
		    }
		    stage vent {
		        1 -> vent_vlv_cmd
		        0 -> press_vlv_cmd
		        press_pt -> expr2() => press
		    }
		}`,
			symbol.Symbol{
				Name: "press_vlv_cmd",
				Kind: symbol.KindChannel,
				Type: types.Chan(types.U8()),
				ID:   1,
			},
			symbol.Symbol{
				Name: "vent_vlv_cmd",
				Kind: symbol.KindChannel,
				Type: types.Chan(types.U8()),
				ID:   4,
			},
			symbol.Symbol{
				Name: "press_pt",
				Kind: symbol.KindChannel,
				Type: types.Chan(types.F32()),
				ID:   2,
			},
			symbol.Symbol{
				Name: "start_seq_cmd",
				Kind: symbol.KindChannel,
				Type: types.Chan(types.U8()),
				ID:   3,
			})

		Expect(mod.Functions).To(HaveLen(2))
		MustBeOk(mod.Functions.Find("expr"))
		MustBeOk(mod.Functions.Find("expr2"))

		main := findTopLevelScope(mod, "main")
		Expect(main.Steps).To(HaveLen(2))

		press := findMember(main, "press")
		Expect(press.Scope).ToNot(BeNil())
		Expect(press.Scope.Strata).ToNot(BeEmpty())

		vent := findMember(main, "vent")
		Expect(vent.Scope).ToNot(BeNil())
		Expect(vent.Scope.Strata).ToNot(BeEmpty())

		nextAfterPress, ok := nextMember(main, "press")
		Expect(ok).To(BeTrue())
		Expect(nextAfterPress.Key()).To(Equal("vent"))

		_, ok = nextMember(main, "vent")
		Expect(ok).To(BeFalse())

		// Two => transitions: press→next and vent→press.
		Expect(main.Transitions).To(HaveLen(2))
	})

	It("Should correctly compile a node with a unit literal", func(ctx SpecContext) {
		mod := compile(ctx, `
			sequence main() {
			    stage initial {
			        wait(duration=5s) => next
			    }
			    stage end {}
			}
			inline stage {
			    inline main()
			}`)
		// The wait node is the only IR node. Stages and entries are not nodes.
		Expect(mod.Nodes).To(HaveLen(1))
		Expect(mod.Nodes[0].Type).To(Equal("wait"))
	})

	It(
		"Should generate typed state imports for stateful variables",
		func(ctx SpecContext) {
			// Regression test: stateful variables must produce typed WASM imports like
			// "state::load_i64", not bare "state::load". This mirrors the exact program
			// used in the C++
			// NodeTest.StatefulVariablesAreIsolatedBetweenNodeInstances.
			channels := []symbol.Symbol{
				{
					Name: "trigger",
					Kind: symbol.KindChannel,
					Type: types.Chan(types.I64()),
					ID:   1,
				},
				{
					Name: "output_a",
					Kind: symbol.KindChannel,
					Type: types.Chan(types.I64()),
					ID:   2,
				},
				{
					Name: "output_b",
					Kind: symbol.KindChannel,
					Type: types.Chan(types.I64()),
					ID:   3,
				},
			}

			mod := compile(ctx, `
func counter() {trigger i64} i64 {
    count i64 $= 0
    count = count + 1
    return count
}
trigger -> counter() -> output_a
trigger -> counter() -> output_b
`, channels...)

			Expect(mod.WASM).ToNot(BeEmpty())

			imports := parseWASMImports(mod.WASM)
			Expect(imports).ToNot(BeEmpty())

			for _, imp := range imports {
				if imp.module == "stateful" {
					// Every state import must have a type suffix (e.g., load_i64,
					// store_i64)
					Expect(imp.name).ToNot(Equal("load"),
						"state::load should be state::load_i64 (missing type suffix)")
					Expect(imp.name).ToNot(Equal("store"),
						"state::store should be state::store_i64 (missing type suffix)")
					Expect(
						strings.HasPrefix(imp.name, "load_") ||
							strings.HasPrefix(imp.name, "store_"),
					).To(BeTrue(), "unexpected state import: %s", imp.name)
				}
			}
		},
	)

	It(
		"Should return a compile error when '=>' feeds a routing table",
		func(ctx SpecContext) {
			root := symbol.NewRoot(nil, stl.NewSymbols())
			flag := symbol.Symbol{
				Name: "flag",
				Kind: symbol.KindChannel,
				Type: types.Chan(types.Bool()),
				ID:   1,
			}
			vlvCmd := symbol.Symbol{
				Name: "vlv_cmd",
				Kind: symbol.KindChannel,
				Type: types.Chan(types.Bool()),
				ID:   2,
			}
			root.Parent.AddChild(&flag)
			root.Parent.AddChild(&vlvCmd)
			t := arc.Text{Raw: `
flag -> select() => {
    true: true -> vlv_cmd,
    false: false -> vlv_cmd
}
`}
			Expect(arc.CompileText(ctx, t, root)).Error().To(
				MatchError(
					ContainSubstring(
						"[E5006]: invalid flow operator: '=>' cannot feed a routing table",
					),
				),
			)
		},
	)

	Describe("Stageless Sequences", func() {
		It(
			"Should compile a stageless sequence with two writes",
			func(ctx SpecContext) {
				mod := compile(
					ctx,
					`
start_cmd => main()

sequence main() {
    1 -> valve_a
    1 -> valve_b
}
`,
					symbol.Symbol{
						Name: "start_cmd",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.U8()),
						ID:   1,
					},
					symbol.Symbol{
						Name: "valve_a",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F64()),
						ID:   2,
					},
					symbol.Symbol{
						Name: "valve_b",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F64()),
						ID:   3,
					},
				)

				main := findTopLevelScope(mod, "main")
				Expect(main.Mode).To(Equal(ir.ScopeModeSequential))
				Expect(main.Steps).To(HaveLen(2))
				Expect(isFlowMember(main.Steps[0])).To(BeTrue())
				Expect(isFlowMember(main.Steps[1])).To(BeTrue())
				// Auto-wired transitions connect the flow steps.
				Expect(main.Transitions).To(HaveLen(2))
			},
		)

		It(
			"Should compile a stageless sequence with a function node",
			func(ctx SpecContext) {
				mod := compile(
					ctx,
					`
start_cmd => main()

sequence main() {
    1 -> valve_cmd
    wait(duration=2s)
    0 -> valve_cmd
}
`,
					symbol.Symbol{
						Name: "start_cmd",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.U8()),
						ID:   1,
					},
					symbol.Symbol{
						Name: "valve_cmd",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F64()),
						ID:   2,
					},
				)

				main := findTopLevelScope(mod, "main")
				Expect(main.Steps).To(HaveLen(3))
				Expect(isFlowMember(main.Steps[0])).To(BeTrue())
				Expect(isFlowMember(main.Steps[1])).To(BeTrue())
				Expect(isFlowMember(main.Steps[2])).To(BeTrue())
			},
		)

		It("Should compile a mixed stage and flow sequence", func(ctx SpecContext) {
			mod := compile(
				ctx,
				`
start_cmd => main()

sequence main() {
    stage press {
        1 -> press_cmd
        press_pt > 50 => next
    }
    0 -> press_cmd
    1 -> vent_cmd
}
`,
				symbol.Symbol{
					Name: "start_cmd",
					Kind: symbol.KindChannel,
					Type: types.Chan(types.U8()),
					ID:   1,
				},
				symbol.Symbol{
					Name: "press_cmd",
					Kind: symbol.KindChannel,
					Type: types.Chan(types.F64()),
					ID:   2,
				},
				symbol.Symbol{
					Name: "press_pt",
					Kind: symbol.KindChannel,
					Type: types.Chan(types.F64()),
					ID:   3,
				},
				symbol.Symbol{
					Name: "vent_cmd",
					Kind: symbol.KindChannel,
					Type: types.Chan(types.F64()),
					ID:   4,
				},
			)

			main := findTopLevelScope(mod, "main")
			Expect(main.Steps).To(HaveLen(3))
			Expect(main.Steps[0].Key()).To(Equal("press"))
			Expect(isStageMember(main.Steps[0])).To(BeTrue())
			Expect(isFlowMember(main.Steps[1])).To(BeTrue())
			Expect(isFlowMember(main.Steps[2])).To(BeTrue())
			Expect(main.Transitions).To(HaveLen(3))
		})
	})

	Describe("Top-Level Stages", func() {
		It(
			"Should compile a copy of a top-level stage as a parallel scope",
			func(ctx SpecContext) {
				mod := compile(
					ctx,
					`
start_cmd => abort()

stage abort() {
    0 -> all_valves
    1 -> vent_cmd
}
`,
					symbol.Symbol{
						Name: "start_cmd",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.U8()),
						ID:   1,
					},
					symbol.Symbol{
						Name: "all_valves",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F64()),
						ID:   2,
					},
					symbol.Symbol{
						Name: "vent_cmd",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F64()),
						ID:   3,
					},
				)

				abort := findTopLevelScope(mod, "abort")
				Expect(abort.Mode).To(Equal(ir.ScopeModeParallel))
				Expect(abort.Key).To(Equal("$abort_0"))
				Expect(scopeNodeRefs(abort)).ToNot(BeEmpty())
			},
		)

		It(
			"Should run an inline copy of a top-level stage inside the stage that holds it",
			func(ctx SpecContext) {
				mod := compile(
					ctx,
					`
start_cmd => main()

sequence main() {
    stage fire {
        1 -> engine_cmd
        abort_btn => inline abort()
    }
}

stage abort() {
    0 -> engine_cmd
    1 -> vent_cmd
}
`,
					symbol.Symbol{
						Name: "start_cmd",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.U8()),
						ID:   1,
					},
					symbol.Symbol{
						Name: "engine_cmd",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F64()),
						ID:   2,
					},
					symbol.Symbol{
						Name: "abort_btn",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.U8()),
						ID:   3,
					},
					symbol.Symbol{
						Name: "vent_cmd",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F64()),
						ID:   4,
					},
				)

				main := findTopLevelScope(mod, "main")
				Expect(main.Transitions).To(BeEmpty())
				abort := findMember(*findMember(main, "fire").Scope, "$abort_0").Scope
				Expect(abort.Mode).To(Equal(ir.ScopeModeParallel))
				Expect(abort.Activations).To(HaveLen(1))
			},
		)

		It(
			"Should leave a sequence for a copy of the top-level stage that a line names",
			func(ctx SpecContext) {
				mod := compile(
					ctx,
					`
start_cmd => main()

sequence main() {
    stage fire {
        1 -> engine_cmd
        abort_btn => abort()
    }
}

stage abort() {
    0 -> engine_cmd
    1 -> vent_cmd
}
`,
					symbol.Symbol{
						Name: "start_cmd",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.U8()),
						ID:   1,
					},
					symbol.Symbol{
						Name: "engine_cmd",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F64()),
						ID:   2,
					},
					symbol.Symbol{
						Name: "abort_btn",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.U8()),
						ID:   3,
					},
					symbol.Symbol{
						Name: "vent_cmd",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F64()),
						ID:   4,
					},
				)

				run := findTopLevelScope(mod, "run")
				Expect(run.Mode).To(Equal(ir.ScopeModeSequential))
				Expect(run.Activations).To(HaveLen(1))
				Expect(run.Steps).To(HaveLen(2))
				Expect(run.Steps[0].Key()).To(Equal("$main_0"))
				Expect(run.Steps[1].Key()).To(Equal("$abort_0"))
				Expect(run.Transitions).To(ConsistOf(
					HaveField("Target.Variant", Equal(ir.StepTarget{Key: "$abort_0"})),
					HaveField("Target.Variant", Equal(ir.StepTarget{Key: "$main_0"})),
				))
				Expect(run.Steps[0].Scope.Transitions).To(BeEmpty())
			},
		)
	})

	Describe("Proto Round-Trip", func() {
		It(
			"Should round-trip a flow step program through proto",
			func(ctx SpecContext) {
				mod := compile(
					ctx,
					`
start_cmd => main()

sequence main() {
    1 -> valve_cmd
    wait(duration=2s)
    0 -> valve_cmd
}
`,
					symbol.Symbol{
						Name: "start_cmd",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.U8()),
						ID:   1,
					},
					symbol.Symbol{
						Name: "valve_cmd",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F64()),
						ID:   2,
					},
				)

				main := findTopLevelScope(mod, "main")
				Expect(main.Steps).To(HaveLen(3))

				pb := MustSucceed(programpb.ProgramToPB(mod))
				reconstructed := MustSucceed(programpb.ProgramFromPB(pb))

				rMain := findTopLevelScope(reconstructed, "main")
				Expect(rMain.Steps).To(HaveLen(3))
				Expect(isFlowMember(rMain.Steps[0])).To(BeTrue())
				Expect(isFlowMember(rMain.Steps[1])).To(BeTrue())
				Expect(isFlowMember(rMain.Steps[2])).To(BeTrue())
				Expect(reconstructed.Root.Strata).ToNot(BeEmpty())
			},
		)

		It(
			"Should round-trip a mixed stage and flow program through proto",
			func(ctx SpecContext) {
				mod := compile(
					ctx,
					`
start_cmd => main()

sequence main() {
    stage press {
        1 -> press_cmd
        press_pt > 50 => next
    }
    0 -> press_cmd
    1 -> vent_cmd
}
`,
					symbol.Symbol{
						Name: "start_cmd",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.U8()),
						ID:   1,
					},
					symbol.Symbol{
						Name: "press_cmd",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F64()),
						ID:   2,
					},
					symbol.Symbol{
						Name: "press_pt",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F64()),
						ID:   3,
					},
					symbol.Symbol{
						Name: "vent_cmd",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F64()),
						ID:   4,
					},
				)

				pb := MustSucceed(programpb.ProgramToPB(mod))
				reconstructed := MustSucceed(programpb.ProgramFromPB(pb))

				rMain := findTopLevelScope(reconstructed, "main")
				Expect(rMain.Steps).To(HaveLen(3))
				Expect(isStageMember(rMain.Steps[0])).To(BeTrue())
				Expect(rMain.Steps[0].Key()).To(Equal("press"))
				Expect(isFlowMember(rMain.Steps[1])).To(BeTrue())
				Expect(isFlowMember(rMain.Steps[2])).To(BeTrue())
			},
		)

		It(
			"Should round-trip a top-level stage program through proto",
			func(ctx SpecContext) {
				mod := compile(
					ctx,
					`
start_cmd => abort()

stage abort() {
    0 -> all_valves
    1 -> vent_cmd
}
`,
					symbol.Symbol{
						Name: "start_cmd",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.U8()),
						ID:   1,
					},
					symbol.Symbol{
						Name: "all_valves",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F64()),
						ID:   2,
					},
					symbol.Symbol{
						Name: "vent_cmd",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F64()),
						ID:   3,
					},
				)

				pb := MustSucceed(programpb.ProgramToPB(mod))
				reconstructed := MustSucceed(programpb.ProgramFromPB(pb))

				rAbort := findTopLevelScope(reconstructed, "abort")
				Expect(rAbort.Mode).To(Equal(ir.ScopeModeParallel))
				Expect(scopeNodeRefs(rAbort)).ToNot(BeEmpty())
			},
		)
	})
})

// wasmImport represents a parsed WASM import entry.
type wasmImport struct {
	module string
	name   string
}

// parseWASMImports extracts import entries from raw WASM bytecode.
func parseWASMImports(wasm []byte) []wasmImport {
	if len(wasm) < 8 {
		return nil
	}
	// Skip magic (4 bytes) + version (4 bytes)
	pos := 8
	for pos < len(wasm) {
		sectionID := wasm[pos]
		pos++
		sectionSize, n := binary.Uvarint(wasm[pos:])
		pos += n
		if sectionID != 0x02 {
			// Not the import section — skip
			pos += int(sectionSize)
			continue
		}
		// Parse import section
		sectionEnd := pos + int(sectionSize)
		count, n := binary.Uvarint(wasm[pos:])
		pos += n
		var imports []wasmImport
		for i := 0; i < int(count) && pos < sectionEnd; i++ {
			modLen, n := binary.Uvarint(wasm[pos:])
			pos += n
			modName := string(wasm[pos : pos+int(modLen)])
			pos += int(modLen)
			nameLen, n := binary.Uvarint(wasm[pos:])
			pos += n
			funcName := string(wasm[pos : pos+int(nameLen)])
			pos += int(nameLen)
			// Skip import kind (1 byte) + type index (LEB128)
			pos++ // kind
			_, n = binary.Uvarint(wasm[pos:])
			pos += n
			imports = append(imports, wasmImport{module: modName, name: funcName})
		}
		return imports
	}
	return nil
}

var _ = DescribeTable(
	"bool() conversion rejection",
	func(ctx SpecContext, source string) {
		root := symbol.NewRoot(nil, stl.NewSymbols())
		Expect(
			arc.CompileText(ctx, arc.Text{Raw: source}, root),
		).Error().To(MatchError(
			ContainSubstring("boolean conversions are not supported"),
		))
	},
	Entry("integer literal", `func f() { x := bool(1) }`),
	Entry("float literal", `func f() { x := bool(1.23) }`),
	Entry("bool literal", `func f() { x := bool(true) }`),
	Entry("typed numeric", `func f() {
		y f64 := 1.5
		x := bool(y)
	}`),
	Entry("nested in str()", `func f() { x := str(bool(1)) }`),
)

var _ = DescribeTable(
	"non-positive timer span rejection",
	func(ctx SpecContext, source, message string) {
		root := symbol.NewRoot(nil, stl.NewSymbols())
		out := symbol.Symbol{
			Name: "out",
			Kind: symbol.KindChannel,
			Type: types.Chan(types.U8()),
			ID:   1,
		}
		root.Parent.AddChild(&out)
		Expect(
			arc.CompileText(ctx, arc.Text{Raw: source}, root),
		).Error().To(MatchError(ContainSubstring(message)))
	},
	Entry(
		"zero interval period",
		"import time\n\ntime.interval(period=0ms) -> out",
		"[E3005]: invalid argument value: period must be positive, got 0s",
	),
	Entry(
		"negative interval period",
		"import time\n\ntime.interval(period=-1s) -> out",
		"period must be positive, got",
	),
	Entry(
		"zero interval period via bare alias",
		`interval(period=0ms) -> out`,
		"period must be positive, got 0s",
	),
	Entry(
		"zero wait duration",
		"import time\n\ntime.wait(duration=0ms) -> out",
		"duration must be positive, got 0s",
	),
	Entry(
		"zero interval rate",
		"import time\n\ntime.interval(period=0hz) -> out",
		"[E3005]: invalid argument value: period must be positive, got 0s",
	),
	Entry(
		"negative interval rate",
		"import time\n\ntime.interval(period=-5hz) -> out",
		"period must be positive, got",
	),
	Entry(
		"interval rate with a period that rounds to zero",
		"import time\n\ntime.interval(period=3GHz) -> out",
		"period must be positive, got 0s",
	),
)

var _ = Describe("moving_avg window arguments", func() {
	compile := func(ctx SpecContext, source string) error {
		root := symbol.NewRoot(nil, stl.NewSymbols())
		root.Parent.AddChild(
			&symbol.Symbol{
				Name: "sensor",
				Kind: symbol.KindChannel,
				Type: types.Chan(types.F64()),
				ID:   1,
			},
			&symbol.Symbol{
				Name: "out",
				Kind: symbol.KindChannel,
				Type: types.Chan(types.F64()),
				ID:   2,
			},
		)
		_, err := arc.CompileText(ctx, arc.Text{Raw: source}, root)
		return err
	}
	DescribeTable("Should accept exactly one window",
		func(ctx SpecContext, args string) {
			Expect(compile(
				ctx, "import math\n\nsensor -> math.moving_avg("+args+") -> out",
			)).To(Succeed())
		},
		Entry("count", "count=10"),
		Entry("duration", "duration=5s"),
		Entry("positional duration", "5s"),
	)
	DescribeTable("Should reject a call without exactly one positive window",
		func(ctx SpecContext, args, message string) {
			Expect(compile(
				ctx, "import math\n\nsensor -> math.moving_avg("+args+") -> out",
			)).To(MatchError(ContainSubstring(message)))
		},
		Entry("neither", "", "moving_avg needs a count or a duration"),
		Entry(
			"both",
			"count=10, duration=5s",
			"moving_avg takes a count or a duration, not both",
		),
		Entry("a zero count", "count=0", "count must be positive"),
		Entry("a negative duration", "duration=-1s", "duration must be positive"),
	)
})

var _ = DescribeTable(
	"a rate for a time span input",
	func(ctx SpecContext, source string) {
		root := symbol.NewRoot(nil, stl.NewSymbols())
		root.Parent.AddChild(
			&symbol.Symbol{
				Name: "sensor",
				Kind: symbol.KindChannel,
				Type: types.Chan(types.U8()),
				ID:   1,
			},
			&symbol.Symbol{
				Name: "out",
				Kind: symbol.KindChannel,
				Type: types.Chan(types.U8()),
				ID:   2,
			},
		)
		Expect(arc.CompileText(ctx, arc.Text{Raw: source}, root)).
			Error().ToNot(HaveOccurred())
	},
	Entry("an interval", "import time\n\ntime.interval(period=10hz) -> out"),
	Entry("an interval via bare alias", `interval(period=10hz) -> out`),
	Entry("an interval in kilohertz",
		"import time\n\ntime.interval(period=1khz) -> out"),
	Entry("an interval from a cast of a channel",
		"import time\n\ntime.interval(period=i64 hz(sensor)) -> out"),
	Entry(
		"a wait from a cast",
		"import time\n\ntime.wait(duration=i64 ns(10hz)) -> out",
	),
	Entry("a wait from a variable that is a time span",
		"import time\n\nd i64 ns := 10hz\ntime.wait(duration=d) -> out"),
	Entry("a stable window from a cast",
		"import stable\n\nsensor -> stable.for(i64 ns(10hz)) -> out"),
	Entry("a variable in a function",
		"func f() i64 ns {\nd i64 ns := 10hz\nreturn d\n}"),
)

var _ = DescribeTable(
	"a rate as an argument of a function that is not an interval",
	func(ctx SpecContext, source, message string) {
		root := symbol.NewRoot(nil, stl.NewSymbols())
		root.Parent.AddChild(
			&symbol.Symbol{
				Name: "sensor",
				Kind: symbol.KindChannel,
				Type: types.Chan(types.U8()),
				ID:   1,
			},
			&symbol.Symbol{
				Name: "out",
				Kind: symbol.KindChannel,
				Type: types.Chan(types.U8()),
				ID:   2,
			},
		)
		Expect(arc.CompileText(ctx, arc.Text{Raw: source}, root)).Error().
			To(MatchError(ContainSubstring("incompatible dimensions: " + message)))
	},
	Entry("a wait", "import time\n\ntime.wait(duration=10hz) -> out",
		"cannot write hz to parameter 'duration' of 'time.wait' (ns)"),
	Entry("a wait via bare alias", `wait(10hz) -> out`,
		"cannot write hz to parameter 'duration' of 'wait' (ns)"),
	Entry("a stable window", "import stable\n\nsensor -> stable.for(10hz) -> out",
		"cannot write hz to parameter 'duration' of 'stable.for' (ns)"),
	Entry("a window average",
		"import math\n\nsensor -> math.avg(duration=10hz) -> out",
		"cannot write hz to parameter 'duration' of 'math.avg' (ns)"),
	Entry("a function",
		"func hold(t i64 ns) i64 ns {\nreturn t\n}\n"+
			"func f() i64 ns {\nreturn hold(10hz)\n}",
		"cannot write hz to parameter 't' of 'hold' (ns)"),
)

// Boolean expression pipelines: an expression that yields bool (comparison or
// logical) flows straight into a bool channel.
var _ = Describe("Bool expression pipelines end-to-end runtime", func() {
	It("Should write a >= comparison result to a bool channel", func(ctx SpecContext) {
		resolver := channelSymbols(map[string]channelDef{
			"x":   {types.F32(), 100},
			"out": {types.Bool(), 200},
		})
		h := newRuntimeHarness(ctx, `x >= 10 -> out`, resolver,
			channels.Digest{Key: 100, DataType: telem.Float32T},
			channels.Digest{Key: 200, DataType: telem.BooleanT},
		)
		defer h.Close(ctx)

		h.Step(ctx, 100, telem.NewSeriesV[float32](15))
		out, changed := h.Flush()
		Expect(changed).To(BeTrue())
		Expect(
			out.Get(200).Series[0].Unmarshal[bool](),
		).To(Equal([]bool{true}))

		h.Ingest(100, telem.NewSeriesV[float32](5))
		h.Tick(ctx, 2*telem.Millisecond)
		h.channelState.ClearReads()
		out2, _ := h.Flush()
		Expect(
			out2.Get(200).Series[0].Unmarshal[bool](),
		).To(Equal([]bool{false}))
	})

	It(
		"Should write a < comparison of two channels to a bool channel",
		func(ctx SpecContext) {
			resolver := channelSymbols(map[string]channelDef{
				"a":   {types.F32(), 100},
				"b":   {types.F32(), 200},
				"out": {types.Bool(), 300},
			})
			h := newRuntimeHarness(ctx, `a < b -> out`, resolver,
				channels.Digest{Key: 100, DataType: telem.Float32T},
				channels.Digest{Key: 200, DataType: telem.Float32T},
				channels.Digest{Key: 300, DataType: telem.BooleanT},
			)
			defer h.Close(ctx)

			h.Ingest(100, telem.NewSeriesV[float32](1))
			h.Step(ctx, 200, telem.NewSeriesV[float32](2))
			out, changed := h.Flush()
			Expect(changed).To(BeTrue())
			Expect(
				out.Get(300).Series[0].Unmarshal[bool](),
			).To(Equal([]bool{true}))

			h.Ingest(100, telem.NewSeriesV[float32](5))
			h.Ingest(200, telem.NewSeriesV[float32](2))
			h.Tick(ctx, 2*telem.Millisecond)
			h.channelState.ClearReads()
			out2, _ := h.Flush()
			Expect(
				out2.Get(300).Series[0].Unmarshal[bool](),
			).To(Equal([]bool{false}))
		},
	)

	It("Should write an and logical result to a bool channel", func(ctx SpecContext) {
		resolver := channelSymbols(map[string]channelDef{
			"a":   {types.Bool(), 100},
			"b":   {types.Bool(), 200},
			"out": {types.Bool(), 300},
		})
		h := newRuntimeHarness(ctx, `a and b -> out`, resolver,
			channels.Digest{Key: 100, DataType: telem.BooleanT},
			channels.Digest{Key: 200, DataType: telem.BooleanT},
			channels.Digest{Key: 300, DataType: telem.BooleanT},
		)
		defer h.Close(ctx)

		h.Ingest(100, telem.NewSeriesV(true))
		h.Step(ctx, 200, telem.NewSeriesV(true))
		out, changed := h.Flush()
		Expect(changed).To(BeTrue())
		Expect(
			out.Get(300).Series[0].Unmarshal[bool](),
		).To(Equal([]bool{true}))

		h.Ingest(100, telem.NewSeriesV(true))
		h.Ingest(200, telem.NewSeriesV(false))
		h.Tick(ctx, 2*telem.Millisecond)
		h.channelState.ClearReads()
		out2, _ := h.Flush()
		Expect(
			out2.Get(300).Series[0].Unmarshal[bool](),
		).To(Equal([]bool{false}))
	})
})

var _ = Describe("Cycle stamps end-to-end runtime", func() {
	It(
		"Should resume the clock above stamps forwarded into an index",
		func(ctx SpecContext) {
			resolver := channelSymbols(map[string]channelDef{
				"x":   {types.F32(), 100},
				"out": {types.F32(), 200},
			})
			h := newRuntimeHarness(ctx, `x -> out`, resolver,
				channels.Digest{Key: 100, DataType: telem.Float32T},
				channels.Digest{Key: 199, DataType: telem.TimestampT},
				channels.Digest{Key: 200, DataType: telem.Float32T, Index: 199},
			)
			defer h.Close(ctx)
			stepped := 10 * telem.SecondTS
			h.clock.Source = func() telem.TimeStamp { return stepped }

			h.Step(ctx, 100, telem.NewSeriesV[float32](1, 2, 3))
			out, changed := h.Flush()
			Expect(changed).To(BeTrue())
			Expect(
				out.Get(199).Series[0].Unmarshal[telem.TimeStamp](),
			).To(Equal([]telem.TimeStamp{stepped, stepped + 1, stepped + 2}))

			h.Tick(ctx, 2*telem.Millisecond)
			Expect(h.cycleNow).To(Equal(stepped + 3))
		},
	)
})

var _ = Describe("Source limits", func() {
	root := func() *symbol.Symbol { return symbol.NewRoot(nil, stl.NewSymbols()) }
	It("Should return a diagnostic for nesting past the parser limit", func(
		ctx SpecContext,
	) {
		n := 1_000
		src := "func f() f64 { return " + strings.Repeat("(", n) + "1.0" +
			strings.Repeat(")", n) + " }"
		Expect(arc.CompileText(ctx, arc.Text{Raw: src}, root())).Error().
			To(MatchError(ContainSubstring("nesting is deeper than the parser allows")))
	})
})

var _ = Describe("Sequences with parameters", func() {
	root := func() *symbol.Symbol {
		r := symbol.NewRoot(nil, stl.NewSymbols())
		for i, name := range []string{"start", "tank_pt", "valve_cmd"} {
			r.Parent.AddChild(&symbol.Symbol{
				Name: name,
				Kind: symbol.KindChannel,
				Type: types.Chan(types.F32()),
				ID:   i + 1,
			})
		}
		return r
	}

	It("Should compile a declaration that no flow calls", func(ctx SpecContext) {
		MustSucceed(arc.CompileText(ctx, arc.Text{Raw: `
			sequence main(limit f32, sensor chan f32, out chan f32) {
				high := limit * 2
				stage press {
					1 -> out
					sensor > high => next
				}
				stage vent {
					sensor + limit -> out
				}
			}
		`}, root()))
	})
})
