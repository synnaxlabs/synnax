// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package text_test

import (
	"fmt"
	"slices"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/arc/analyzer/codes"
	"github.com/synnaxlabs/arc/analyzer/testutil"
	"github.com/synnaxlabs/arc/compiler"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/stl"
	"github.com/synnaxlabs/arc/symbol"
	. "github.com/synnaxlabs/arc/symbol/testutil"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/arc/types"
	xdiagnostics "github.com/synnaxlabs/x/diagnostics"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"go.lsp.dev/protocol"
)

// findNodeByKey finds a node by key and asserts it exists.
func findNodeByKey(nodes ir.Nodes, key string) ir.Node {
	node, found := nodes.Find(key)
	ExpectWithOffset(1, found).To(BeTrue(), "expected node '%s' to exist", key)
	return node
}

// findNodeByType finds the first node by type and asserts it exists.
func findNodeByType(nodes ir.Nodes, nodeType string) ir.Node {
	GinkgoHelper()
	for _, n := range nodes {
		if n.Type == nodeType {
			return n
		}
	}
	Fail("expected node with type '" + nodeType + "' to exist")
	return ir.Node{}
}

// findEdgeBySourceParam finds an edge by source parameter name.
func findEdgeBySourceParam(edges []ir.Edge, param string) ir.Edge {
	GinkgoHelper()
	for _, e := range edges {
		if e.Source.Param == param {
			return e
		}
	}
	Fail("expected edge with source param '" + param + "' to exist")
	return ir.Edge{}
}

// countNodesByType counts nodes of a specific type.
func countNodesByType(nodes ir.Nodes, nodeType string) int {
	count := 0
	for _, n := range nodes {
		if n.Type == nodeType {
			count++
		}
	}
	return count
}

// runMain is a stage that runs the stage or sequence main from the start.
const runMain = "\ninline stage {\ninline main\n}"

// findTopLevelScope returns the scope keyed key, or the first copy of the stage or
// sequence named key. Fails the spec if the program holds neither.
func findTopLevelScope(prog ir.IR, key string) ir.Scope {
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
	Fail("expected scope '" + key + "' to exist")
	return ir.Scope{}
}

// findMember returns the first direct member of a scope with the matching key.
// Searches both Steps (sequential scopes) and Strata (parallel scopes).
// Fails the spec if no such member exists.
func findMember(scope ir.Scope, key string) ir.Member {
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
// (across all strata and steps). Used to assert that a set of synthesized
// node keys belongs to a particular scope.
func scopeNodeRefs(scope ir.Scope) []string {
	var keys []string
	for _, stratum := range scope.Strata {
		for _, m := range stratum {
			if m.NodeKey != nil {
				keys = append(keys, *m.NodeKey)
			}
		}
	}
	for _, m := range scope.Steps {
		if m.NodeKey != nil {
			keys = append(keys, *m.NodeKey)
		}
	}
	return keys
}

// applyFix returns source with the edits of fix.
func applyFix(source string, fix xdiagnostics.Fix) string {
	offset := func(p protocol.Position) int {
		lines := strings.SplitAfter(source, "\n")
		return len(strings.Join(lines[:p.Line], "")) + int(p.Character)
	}
	edits := slices.Clone(fix.Edits)
	slices.SortFunc(edits, func(a, b protocol.TextEdit) int {
		return offset(b.Range.Start) - offset(a.Range.Start)
	})
	applied := source
	for _, edit := range edits {
		applied = applied[:offset(edit.Range.Start)] + edit.NewText +
			applied[offset(edit.Range.End):]
	}
	return applied
}

var _ = Describe("Text", func() {
	Describe("Variables", func() {
		varResolver := []symbol.Symbol{
			{
				Name: "count_ch",
				Kind: symbol.KindChannel,
				Type: types.Chan(types.I64()),
				ID:   901,
			},
			{
				Name: "out_ch",
				Kind: symbol.KindChannel,
				Type: types.Chan(types.I64()),
				ID:   902,
			},
			{
				Name: "flag_ch",
				Kind: symbol.KindChannel,
				Type: types.Chan(types.U8()),
				ID:   903,
			},
			{
				Name: "sink_ch",
				Kind: symbol.KindChannel,
				Type: types.Chan(types.I64()),
				ID:   904,
			},
		}
		analyzeText := func(
			ctx SpecContext,
			source string,
		) (ir.IR, *xdiagnostics.Diagnostics) {
			GinkgoHelper()
			return text.Analyze(
				ctx,
				MustSucceed(text.Parse(text.Text{Raw: source})),
				NewRoot(nil, varResolver...),
			)
		}
		// expectFixes applies each fix of the one diagnostic of code in source, and
		// expects fixed with no diagnostics.
		expectFixes := func(
			ctx SpecContext,
			source string,
			code xdiagnostics.ErrorCode,
			fixed []string,
		) xdiagnostics.Diagnostic {
			GinkgoHelper()
			_, diagnostics := analyzeText(ctx, source)
			found := lo.Filter(
				*diagnostics,
				func(d xdiagnostics.Diagnostic, _ int) bool { return d.Code == code },
			)
			Expect(found).To(HaveLen(1), diagnostics.String())
			Expect(found[0].Fixes).To(HaveLen(len(fixed)))
			for i, fix := range found[0].Fixes {
				applied := applyFix(source, fix)
				Expect(applied).To(Equal(fixed[i]))
				_, after := analyzeText(ctx, applied)
				Expect(*after).To(BeEmpty())
			}
			return found[0]
		}

		variableNodes := func(inter ir.IR) []ir.Node {
			var out []ir.Node
			for _, n := range inter.Nodes {
				if n.Type == "variable" || n.Type == "stateful_variable" {
					out = append(out, n)
				}
			}
			return out
		}
		hasEdge := func(inter ir.IR, src, tgt string) bool {
			for _, e := range inter.Edges {
				if e.Source.Node == src && e.Target.Node == tgt {
					return true
				}
			}
			return false
		}
		nodeReading := func(inter ir.IR, key uint32) string {
			for _, n := range inter.Nodes {
				if _, ok := n.Channels.Read[key]; ok {
					return n.Key
				}
			}
			return ""
		}
		nodeWriting := func(inter ir.IR, key uint32) string {
			for _, n := range inter.Nodes {
				if _, ok := n.Channels.Write[key]; ok {
					return n.Key
				}
			}
			return ""
		}

		It(
			"Should lower a written variable to a node wired between channel reads and writes",
			func(ctx SpecContext) {
				source := `
			sequence main {
				counter i64 := 0
				stage s1 {
					count_ch -> counter
					counter -> out_ch
				}
			}
			inline stage {
			    inline main
			}`
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				inter, diagnostics := text.Analyze(
					ctx,
					parsedText,
					NewRoot(nil, varResolver...),
				)
				Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())
				vars := variableNodes(inter)
				Expect(vars).To(HaveLen(1))
				counter := vars[0]
				Expect(counter.Inputs[0].Value).To(Equal(int64(0)))
				onKey := nodeReading(inter, 901)
				writeKey := nodeWriting(inter, 902)
				Expect(onKey).ToNot(BeEmpty(), "expected an on-node reading count_ch")
				Expect(
					writeKey,
				).ToNot(BeEmpty(), "expected a write-node writing out_ch")
				Expect(hasEdge(inter, onKey, counter.Key)).To(BeTrue(),
					"the channel read must feed the variable node")
				Expect(hasEdge(inter, counter.Key, writeKey)).To(BeTrue(),
					"the variable node must feed the channel write")
			},
		)

		It(
			"Should reject a flow write to a channel-read variable",
			func(ctx SpecContext) {
				source := `
			sequence main {
				r i64 := count_ch + 1
				stage s1 {
					count_ch -> r
				}
			}
			inline stage {
			    inline main
			}`
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				_, diagnostics := text.Analyze(
					ctx,
					parsedText,
					NewRoot(nil, varResolver...),
				)
				Expect(diagnostics.Ok()).To(BeFalse())
				Expect(
					diagnostics.String(),
				).To(ContainSubstring("channel-read variable"))
			},
		)

		It(
			"Should inline a never-reassigned constant flow read as a constant node",
			func(ctx SpecContext) {
				source := `
			sequence main {
				k i64 := 5
				stage s1 {
					k -> out_ch
				}
			}
			inline stage {
			    inline main
			}`
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				inter, diagnostics := text.Analyze(
					ctx,
					parsedText,
					NewRoot(nil, varResolver...),
				)
				Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())
				Expect(variableNodes(inter)).To(BeEmpty())
				writeKey := nodeWriting(inter, 902)
				Expect(writeKey).ToNot(BeEmpty())
				constKey := ""
				for _, n := range inter.Nodes {
					if n.Type == "constant" && len(n.Inputs) > 0 &&
						n.Inputs[0].Value == int64(5) {
						constKey = n.Key
					}
				}
				Expect(
					constKey,
				).ToNot(BeEmpty(), "expected a constant node initialized with 5")
				Expect(hasEdge(inter, constKey, writeKey)).To(BeTrue())
			},
		)

		It(
			"Should reject a top-level stateful variable declaration",
			func(ctx SpecContext) {
				source := `total i64 $= 0`
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				_, diagnostics := text.Analyze(
					ctx,
					parsedText,
					NewRoot(nil, varResolver...),
				)
				Expect(diagnostics.Ok()).To(BeFalse())
				Expect(diagnostics.String()).To(ContainSubstring(
					"stateful variables cannot be declared at the top level",
				))
			},
		)

		It("Should reject a flow write to a top-level variable", func(ctx SpecContext) {
			source := `
			k i64 := 5
			sequence main {
				stage s1 {
					count_ch -> k
				}
			}
			inline stage {
			    inline main
			}`
			parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
			_, diagnostics := text.Analyze(
				ctx,
				parsedText,
				NewRoot(nil, varResolver...),
			)
			Expect(diagnostics.Ok()).To(BeFalse())
			Expect(diagnostics.String()).To(
				ContainSubstring("cannot reassign top-level variable"),
			)
		})

		It(
			"Should lower a written stateful variable to a stateful_variable node",
			func(ctx SpecContext) {
				source := `
			sequence main {
				total i64 $= 0
				stage s1 {
					count_ch -> total
				}
			}
			inline stage {
			    inline main
			}`
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				inter, diagnostics := text.Analyze(
					ctx,
					parsedText,
					NewRoot(nil, varResolver...),
				)
				Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())
				vars := variableNodes(inter)
				Expect(vars).To(HaveLen(1))
				Expect(vars[0].Type).To(Equal("stateful_variable"))
			},
		)

		It(
			"Should bind a derivation's trigger read to the alias's register",
			func(ctx SpecContext) {
				source := `
			sequence main {
				p := count_ch
				r i64 := p + 1
				stage s1 {
					p = out_ch
				}
			}
			inline stage {
			    inline main
			}`
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				inter, diagnostics := text.Analyze(
					ctx,
					parsedText,
					NewRoot(nil, varResolver...),
				)
				Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())
				found := false
				for _, e := range inter.Edges {
					if e.Target.Param == "channel" &&
						strings.HasPrefix(e.Source.Node, "bind_p") {
						found = true
					}
				}
				Expect(found).To(BeTrue(),
					"expected the alias register to feed a read node's channel param")
			},
		)

		It(
			"Should accept a channel alias as a chained flow head",
			func(ctx SpecContext) {
				resolver := append([]symbol.Symbol{
					{
						Name: "sensor_f",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F64()),
						ID:   905,
					},
					{
						Name: "out_f",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F64()),
						ID:   906,
					},
				}, varResolver...)
				source := `import math
			cpu := sensor_f
			cpu -> math.avg() -> out_f`
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				inter, diagnostics := text.Analyze(
					ctx,
					parsedText,
					NewRoot(nil, resolver...),
				)
				Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())
				Expect(nodeReading(inter, 905)).ToNot(BeEmpty(),
					"expected an on-node reading the aliased channel")
				Expect(nodeWriting(inter, 906)).ToNot(BeEmpty())
			},
		)

		It(
			"Should route a chained flow's head read through the alias register",
			func(ctx SpecContext) {
				resolver := append([]symbol.Symbol{
					{
						Name: "sensor_f",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F64()),
						ID:   905,
					},
					{
						Name: "backup_f",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F64()),
						ID:   906,
					},
					{
						Name: "out_f",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F64()),
						ID:   907,
					},
				}, varResolver...)
				source := `import math
			sequence main {
				p := sensor_f
				stage s1 {
					p -> math.avg() -> out_f
				}
				stage s2 {
					p = backup_f
				}
			}
			inline stage {
			    inline main
			}`
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				inter, diagnostics := text.Analyze(
					ctx,
					parsedText,
					NewRoot(nil, resolver...),
				)
				Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())
				found := false
				for _, e := range inter.Edges {
					if e.Target.Param == "channel" &&
						strings.HasPrefix(e.Source.Node, "bind_p") {
						found = true
					}
				}
				Expect(found).To(BeTrue(),
					"expected the chained head read to bind to the alias register")
			},
		)

		DescribeTable("Should convert a variable to the unit of the input",
			func(ctx SpecContext, declaration string, expected telem.TimeSpan) {
				source := declaration + "\ncount_ch -> wait(duration=d) -> flag_ch"
				inter, diagnostics := analyzeText(ctx, source)
				Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())
				duration := MustBeOk(
					findNodeByKey(inter.Nodes, "wait_0").Inputs.Get("duration"),
				)
				Expect(duration.Type).To(Equal(types.TimeSpan()))
				Expect(duration.Value).To(Equal(expected))
			},
			Entry("inferred seconds", `d := 5s`, 5*telem.Second),
			Entry("inferred milliseconds", `d := 500ms`, 500*telem.Millisecond),
			Entry("typed milliseconds from seconds", `d i64 ms := 5s`, 5*telem.Second),
			Entry("typed nanoseconds", `d i64 ns := 5s`, 5*telem.Second),
			Entry("negated", `d := -5s`, -5*telem.Second),
			Entry("a rate into a typed time span",
				`d i64 ms := 10hz`, 100*telem.Millisecond),
		)

		DescribeTable("Should give the period of an interval the period of a rate",
			func(ctx SpecContext, declaration, rate string, expected telem.TimeSpan) {
				source := declaration + "\ncount_ch -> interval(period=" + rate +
					") -> flag_ch"
				inter, diagnostics := analyzeText(ctx, source)
				Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())
				period := MustBeOk(
					findNodeByKey(inter.Nodes, "interval_0").Inputs.Get("period"),
				)
				Expect(period.Type).To(Equal(types.TimeSpan()))
				Expect(period.Value).To(Equal(expected))
			},
			Entry("a literal in hertz", "", `10hz`, 100*telem.Millisecond),
			Entry("a literal in kilohertz", "", `1khz`, telem.Millisecond),
			Entry("a literal with a period that rounds",
				"", `60hz`, telem.TimeSpan(16666667)),
			Entry("a variable in hertz", `r := 10hz`, "r", 100*telem.Millisecond),
			Entry("a variable in kilohertz", `r := 1khz`, "r", telem.Millisecond),
			Entry("a variable with a period that rounds",
				`r := 60hz`, "r", telem.TimeSpan(16666667)),
			Entry("a typed variable", `r i64 khz := 2`, "r", 500*telem.Microsecond),
		)

		DescribeTable("Should reject a rate as an argument of another function",
			func(ctx SpecContext, source, message string) {
				_, diagnostics := analyzeText(ctx, source)
				Expect(diagnostics.Ok()).To(BeFalse())
				Expect(diagnostics.String()).To(ContainSubstring(message))
			},
			Entry("a literal for a wait",
				"count_ch -> wait(duration=10hz) -> flag_ch",
				"incompatible dimensions: cannot write hz to parameter 'duration' "+
					"of 'wait' (ns)"),
			Entry("a variable for a wait",
				"r := 10hz\ncount_ch -> wait(duration=r) -> flag_ch",
				"incompatible dimensions: cannot write hz to parameter 'duration' "+
					"of 'wait' (ns)"),
			Entry("a reassigned variable for a wait",
				"sequence main {\nr := 10hz\nstage s1 {\nr = 20hz\n"+
					"count_ch -> wait(duration=r) -> flag_ch\n}\n}",
				"incompatible dimensions: cannot write hz to parameter 'duration' "+
					"of 'wait' (ns)"),
			Entry("a calculation for a wait",
				"count_ch -> wait(duration=25hz+25hz) -> flag_ch",
				"incompatible dimensions: cannot write hz to parameter 'duration' "+
					"of 'wait' (ns)"),
			Entry("a literal for a function in a flow",
				"func hold(x i64 ns) i64 ns {\nreturn x\n}\n"+
					"count_ch -> hold(x=10hz) -> sink_ch",
				"incompatible dimensions: cannot write hz to parameter 'x' of 'hold' "+
					"(ns)"),
			Entry("a variable for a function in a flow",
				"r := 10hz\nfunc hold(x i64 ns) i64 ns {\nreturn x\n}\n"+
					"count_ch -> hold(x=r) -> sink_ch",
				"incompatible dimensions: cannot write hz to parameter 'x' of 'hold' "+
					"(ns)"),
			Entry("a literal for a function in a function",
				"func hold(x i64 ns) i64 ns {\nreturn x\n}\n"+
					"func f() i64 ns {\nreturn hold(10hz)\n}",
				"incompatible dimensions: cannot write hz to parameter 'x' of 'hold' "+
					"(ns)"),
		)

		DescribeTable("Should take a rate that a cast converts as an argument",
			func(ctx SpecContext, source string) {
				_, diagnostics := analyzeText(ctx, source)
				Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())
			},
			Entry("a literal for a wait",
				"count_ch -> wait(duration=i64 ns(10hz)) -> flag_ch"),
			Entry("a variable for a wait",
				"r := 10hz\ncount_ch -> wait(duration=i64 ns(r)) -> flag_ch"),
			Entry("a variable for a function in a function",
				"func hold(x i64 ns) i64 ns {\nreturn x\n}\n"+
					"func f(r i64 hz) i64 ns {\nreturn hold(i64 ns(r))\n}"),
		)

		DescribeTable(
			"Should convert a literal to the unit of the variable it is written to",
			func(ctx SpecContext, declaration, write string, expected any) {
				source := "sequence main {\n" + declaration + "\nstage s1 {\n" + write +
					" -> d\n}\n}" + runMain
				inter, diagnostics := analyzeText(ctx, source)
				Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())
				value := MustBeOk(
					findNodeByKey(inter.Nodes, "const_0").Inputs.Get("value"),
				)
				Expect(value.Value).To(Equal(expected))
				register := MustBeOk(
					findNodeByKey(
						inter.Nodes,
						"var_d_0",
					).Outputs.Get(
						ir.DefaultOutputParam,
					),
				)
				Expect(register.Type.Unit.Name).To(Equal(value.Type.Unit.Name))
			},
			Entry("seconds into minutes", `d := 1min`, `120s`, telem.TimeSpan(2)),
			Entry("minutes into seconds", `d := 30s`, `2min`, telem.TimeSpan(120)),
			Entry("the same unit", `d := 1min`, `2min`, telem.TimeSpan(2)),
			Entry("a typed variable", `d i64 min := 1min`, `120s`, telem.TimeSpan(2)),
			Entry("no unit on the literal", `d := 1min`, `5`, telem.TimeSpan(5)),
			Entry("a pressure", `d := 1.0bar`, `200.0kPa`, 2.0),
		)

		DescribeTable(
			"Should convert a variable written to a variable of another unit",
			func(ctx SpecContext, declarations, write, from, to string) {
				source := "sequence main {\n" + declarations + "\nstage s1 {\n" + write +
					"\ncount_ch -> f\"{d} {other}\" -> msg_ch\n}\n}" + runMain
				resolver := append([]symbol.Symbol{{
					Name: "msg_ch",
					Kind: symbol.KindChannel,
					Type: types.Chan(types.String()),
					ID:   950,
				}}, varResolver...)
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				inter, diagnostics := text.Analyze(
					ctx,
					parsedText,
					NewRoot(nil, resolver...),
				)
				Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())
				scale := findNodeByKey(inter.Nodes, "scale_0")
				Expect(scale.Type).To(Equal(compiler.ScaleSyntheticPrefix + "scale_0"))
				Expect(scale.Inputs[0].Type.Unit.Name).To(Equal(from))
				Expect(scale.Outputs[0].Type.Unit.Name).To(Equal(to))
				fn := MustBeOk(inter.Functions.Find(scale.Type))
				Expect(fn.Inputs).To(Equal(scale.Inputs))
				Expect(fn.Outputs).To(Equal(scale.Outputs))
				register := findNodeByKey(inter.Nodes, "var_d_0")
				Expect(register.Outputs[0].Type.Unit.Name).To(Equal(to))
				Expect(hasEdge(inter, "scale_0", "var_d_0")).To(BeTrue())
			},
			Entry("a flow", "d := 1min\nother := 120s", `other -> d`, "s", "min"),
			Entry("typed variables",
				"d i64 ms := 1s\nother i64 min := 2min", `other -> d`, "min", "ms"),
			Entry(
				"floats",
				"d := 1.0bar\nother := 250.0kPa",
				`other -> d`,
				"kPa",
				"bar",
			),
			Entry("a reassigned source",
				"d := 1min\nother := 120s", "180s -> other\nother -> d", "s", "min"),
		)

		DescribeTable("Should warn when a converted write truncates an integer",
			func(ctx SpecContext, declarations, write string, warns bool) {
				source := "sequence main {\n" + declarations + "\nstage s1 {\n" + write +
					"\n}\n}"
				_, diagnostics := analyzeText(ctx, source)
				Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())
				truncates := ContainSubstring("truncates an integer toward zero")
				if warns {
					Expect(diagnostics.String()).To(truncates)
				} else {
					Expect(diagnostics.String()).ToNot(truncates)
				}
			},
			Entry("an assignment to a larger unit",
				"d := 1min\nother := 120s", `d = other`, true),
			Entry("a flow to a smaller unit",
				"d := 1min\nother := 120s", `d -> other`, false),
			Entry("an assignment to a smaller unit",
				"d := 1min\nother := 120s", `other = d`, false),
			Entry("a float", "d := 1.0bar\nother := 250.0kPa", `other -> d`, false),
			Entry("a float assigned to an untyped integer",
				"d := 1min\nother := 90.0s", `d = other`, false),
			Entry("a literal", "d := 1min", `120s -> d`, false),
			Entry("an assigned literal that leaves a remainder",
				"d := 1min", `d = 90s`, true),
			Entry("an assigned literal far under one of the larger unit",
				"d := 1min", `d = 1ns`, true),
			Entry("a flow of a literal far under one of the larger unit",
				"d := 1min", `1ns -> d`, true),
			Entry("a declared literal far under one of the larger unit",
				"d i64 min := 1ns", `d -> sink_ch`, true),
		)

		DescribeTable("Should warn when a value truncates an integer on its way",
			func(ctx SpecContext, source string, warnings int) {
				_, diagnostics := analyzeText(ctx, source)
				Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())
				Expect(lo.Filter(
					*diagnostics,
					func(d xdiagnostics.Diagnostic, _ int) bool {
						return d.Code == codes.UnitPrecisionLoss.Code
					},
				)).To(HaveLen(warnings), diagnostics.String())
			},
			Entry("an argument in a function",
				"func g(m i64 min) i64 min {\nreturn m\n}\n"+
					"func f(x i64 s) i64 min {\nreturn g(x)\n}", 1),
			Entry("a literal with no remainder in a function",
				"func f() i64 min {\ny i64 min := 120s\nreturn y\n}", 0),
			Entry("a float in a function",
				"func f(x f64 s) f64 min {\nreturn x\n}", 0),
			Entry("a smaller unit in a function",
				"func f(x i64 min) i64 s {\nreturn x\n}", 0),
			Entry("a literal with a remainder as an input",
				"func hold(x i64 min) i64 min {\nreturn x\n}\n"+
					"count_ch -> hold(x=90s) -> sink_ch", 1),
			Entry("a constant with a remainder as an input",
				"d := 1500us\nfunc hold(x i64 ms) i64 ms {\nreturn x\n}\n"+
					"count_ch -> hold(x=d) -> sink_ch", 1),
			Entry("a typed declaration at the top level", "d i64 s := 1500ms", 1),
			Entry(
				"a typed declaration in a sequence",
				"sequence main {\nd i64 s := 1500ms\nstage s1 {\nd -> count_ch\n}\n}",
				1,
			),
			Entry(
				"a typed declaration that an input reads",
				"import time\nd i64 s := 1500ms\ncount_ch -> time.wait(d) -> flag_ch",
				1,
			),
			Entry("a calculation as an input",
				"d := 90s\nfunc hold(x i64 min) i64 min {\nreturn x\n}\n"+
					"count_ch -> hold(x=d * 2) -> sink_ch", 1),
			Entry("a rate with a period that rounds to 0 in a function",
				"func f() i64 s {\ny i64 s := 10hz\nreturn y\n}", 1),
			Entry("a rate with a period that rounds in a function",
				"func f() i64 ms {\ny i64 ms := 60hz\nreturn y\n}", 0),
			Entry("a rate variable in a function",
				"func f(r i64 hz) i64 s {\nreturn r\n}", 0),
			Entry("a rate with a period that rounds to 0 at the top level",
				"d i64 s := 10hz", 1),
			Entry("a smaller unit by a factor that is not whole",
				"func f(x i64 psi) i64 Pa {\nreturn x\n}", 1),
			Entry("a literal by a factor that is not whole",
				"func f() i64 Pa {\ny i64 Pa := 5psi\nreturn y\n}", 1),
			Entry("a calculation by a factor that is not whole",
				"func f(x i64 psi, y i64 Pa) i64 Pa {\nreturn x + y\n}", 1),
			Entry("a calculation by a whole factor",
				"func f(x i64 s, y i64 ms) i64 ms {\nreturn x + y\n}", 0),
			Entry(
				"a series element in a function",
				"func f(x i64 s) i64 min {\nys := [1min]\nys[0] = x\nreturn ys[0]\n}",
				1,
			),
		)

		DescribeTable("Should fix a write that truncates an integer",
			func(ctx SpecContext, source string, fixed ...string) {
				found := expectFixes(ctx, source, codes.UnitPrecisionLoss.Code, fixed)
				Expect(found.Notes).To(HaveLen(len(fixed)))
			},
			Entry("a declaration",
				"func f() {\nd i64 min := 90s\n}",
				"func f() {\nd f64 min := 90s\n}",
				"func f() {\nd i64 s := 90s\n}"),
			Entry("a stateful declaration",
				"func f() {\nd i64 min $= 90s\n}",
				"func f() {\nd f64 min $= 90s\n}",
				"func f() {\nd i64 s $= 90s\n}"),
			Entry("a rate with a period that rounds to 0",
				"func f() {\nd i64 s := 10hz\n}",
				"func f() {\nd f64 s := 10hz\n}"),
			Entry("a declaration of another integer type",
				"func f() {\nd i32 min := 90s\n}",
				"func f() {\nd f64 min := 90s\n}",
				"func f() {\nd i32 s := 90s\n}"),
			Entry("an assignment of a literal",
				"func f() {\nd i64 min := 0min\nd = 90s\n}",
				"func f() {\nd f64 min := 0min\nd = 90s\n}",
				"func f() {\nd i64 s := 0s\nd = 90s\n}"),
			Entry("an assignment of a variable",
				"func f(x i64 s) {\nd i64 min := 0min\nd = x\n}",
				"func f(x i64 s) {\nd f64 min := 0min\nd = f64 s(x)\n}",
				"func f(x i64 s) {\nd i64 s := 0s\nd = x\n}"),
			Entry("an assignment to a variable with no declared type",
				"func f(x i64 s) {\nd := 5min\nd = x\n}",
				"func f(x i64 s) {\nd f64 min := 5min\nd = f64 s(x)\n}",
				"func f(x i64 s) {\nd := 300s\nd = x\n}"),
			Entry("a compound assignment of a calculation",
				"func f(x i64 s) {\nd i64 min := 0\nd += x * 2\n}",
				"func f(x i64 s) {\nd f64 min := 0\nd += f64 s(x * 2)\n}",
				"func f(x i64 s) {\nd i64 s := 0\nd += x * 2\n}"),
			Entry("an assignment to a variable declared from a number with no unit",
				"func f(x i64 s) {\nd i64 min := 5\nd = x\n}",
				"func f(x i64 s) {\nd f64 min := 5\nd = f64 s(x)\n}",
				"func f(x i64 s) {\nd i64 s := 300\nd = x\n}"),
			Entry("an assignment to a variable that is not whole in the other unit",
				"func f(x i64 Pa) {\nd i64 psi := 5psi\nd = x\n}",
				"func f(x i64 Pa) {\nd f64 psi := 5psi\nd = f64 Pa(x)\n}"),
			Entry("a flow of a variable",
				"sequence main {\nd := 1min\nspan := 90s\nstage s1 {\nspan -> d\n}\n}",
				"sequence main {\nd f64 min := 1min\nspan := 90s\n"+
					"stage s1 {\nf64 s(span) -> d\n}\n}",
				"sequence main {\nd := 60s\nspan := 90s\nstage s1 {\nspan -> d\n}\n}"),
			Entry("a flow of a calculation",
				"sequence main {\nd := 1min\nspan := 90s\n"+
					"stage s1 {\nspan * 60 -> d\n}\n}",
				"sequence main {\nd f64 min := 1min\nspan := 90s\n"+
					"stage s1 {\nf64 s(span * 60) -> d\n}\n}",
				"sequence main {\nd := 60s\nspan := 90s\n"+
					"stage s1 {\nspan * 60 -> d\n}\n}"),
			Entry("a flow of a literal",
				"sequence main {\nd $= 1min\nstage s1 {\n90s -> d\n}\n}",
				"sequence main {\nd f64 min $= 1min\nstage s1 {\n90s -> d\n}\n}",
				"sequence main {\nd $= 60s\nstage s1 {\n90s -> d\n}\n}"),
			Entry("a declaration from a variable",
				"func f(x i64 s) {\nd i64 min := x\n}"),
			Entry("an assignment to a variable declared from a variable",
				"func f(x i64 s, y i64 min) {\nd i64 min := y\nd = x\n}"),
			Entry("a result of a function",
				"func f(x i64 s) i64 min {\nreturn x\n}"),
			Entry("a series declaration",
				"func f() {\nys series i64 s := [1500ms]\n}"),
		)

		DescribeTable(
			"Should warn when a cast with no unit removes a unit that converts",
			func(ctx SpecContext, source string, warnings int) {
				_, diagnostics := analyzeText(ctx, source)
				Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())
				Expect(lo.Filter(
					*diagnostics,
					func(d xdiagnostics.Diagnostic, _ int) bool {
						return d.Code == codes.UnitDropped.Code
					},
				)).To(HaveLen(warnings), diagnostics.String())
			},
			Entry(
				"a declaration in a function",
				"func f() {\nd i64 ms := i64(5s)\n}",
				1,
			),
			Entry(
				"a declaration in a sequence",
				"sequence main {\nd i64 ms := i64(5s)\nstage s1 {\nd -> count_ch\n}\n}",
				1,
			),
			Entry("an assignment of a variable",
				"func f(x i64 s) {\nd i64 ms := 0ms\nd = i64(x)\n}", 1),
			Entry("an assignment in a stage",
				"sequence main {\nd i64 ms := 0ms\nstage s1 {\nd = i64(5s)\n}\n}", 1),
			Entry("a result", "func f(x i64 s) i64 ms {\nreturn i64(x)\n}", 1),
			Entry("an argument",
				"func g(m i64 ms) {\n}\nfunc f(x i64 s) {\ng(i64(x))\n}", 1),
			Entry("an input", "import time\nsequence main {\nt := 5s\nstage s1 {\n"+
				"count_ch -> time.wait(i64(t)) -> flag_ch\n}\n}", 1),
			Entry("the same unit", "func f() {\nd i64 s := i64(5s)\n}", 0),
			Entry("another dimension", "func f() {\nd i64 psi := i64(5s)\n}", 0),
			Entry("a target with no unit", "func f() {\nd i64 := i64(5s)\n}", 0),
			Entry("a cast with a unit", "func f() {\nd i64 ms := i64 s(5)\n}", 0),
		)

		It(
			"Should give a number divided by a unit value no unit",
			func(ctx SpecContext) {
				_, diagnostics := analyzeText(
					ctx,
					"func f(t i64 s) i64 {\nreturn 10 / t\n}",
				)
				Expect(*diagnostics).To(BeEmpty(), diagnostics.String())
			},
		)

		DescribeTable("Should check a compound product or quotient as its calculation",
			func(ctx SpecContext, declaration, op, message string) {
				for _, write := range []string{"x " + op + "= t", "x = x " + op + " t"} {
					_, diagnostics := analyzeText(ctx, "func f(t i64 s) {\nx "+
						declaration+"\n"+write+"\n}")
					if message == "" {
						Expect(*diagnostics).To(BeEmpty(), diagnostics.String())
						continue
					}
					Expect(diagnostics.String()).To(ContainSubstring(message))
				}
			},
			Entry("a number divided by a unit value", `i64 := 10`, "/", ""),
			Entry("a number times a unit value", `i64 := 10`, "*",
				"'x' has no unit and cannot take a value in s"),
			Entry("two units of one dimension", `i64 min := 4min`, "*", ""),
			Entry("two units of two dimensions", `i64 psi := 4psi`, "/", ""),
		)

		notWhole := "a series of i64 in psi does not convert to Pa, " +
			"use a float series or the same unit"
		DescribeTable(
			"Should check an integer series that meets a value in a smaller unit",
			func(ctx SpecContext, body, message string) {
				_, diagnostics := analyzeText(ctx, "func f() {\n"+body+"\n}")
				if message == "" {
					Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())
					return
				}
				Expect(diagnostics.String()).To(ContainSubstring(message))
			},
			Entry("a sum by a factor that is not whole",
				"xs := [5psi]\nys := xs + 1Pa", notWhole),
			Entry("a product by a factor that is not whole",
				"xs := [5psi]\nys := xs * 1Pa", notWhole),
			Entry("a comparison by a factor that is not whole",
				"xs := [5psi]\nbs := xs > 1Pa", notWhole),
			Entry("a compound product by a factor that is not whole",
				"xs := [5psi]\nxs *= 1Pa", notWhole),
			Entry("a series by a factor that is not whole",
				"xs := [5psi]\nps := [5Pa]\nys := xs + ps", notWhole),
			Entry("a 32-bit series by a factor that does not fit",
				"xs series i32 min := [5min]\nys := xs + 1ns",
				"a series of i32 in min does not convert to ns"),
			Entry("a compound sum, which converts the value",
				"xs := [5psi]\nxs += 1Pa", ""),
			Entry("a series in the smaller unit", "ps := [5Pa]\nys := ps + 1psi", ""),
			Entry("a float series", "xs := [5.0psi]\nys := xs + 1.0Pa", ""),
			Entry("a whole factor", "xs := [5min]\nys := xs + 1s", ""),
		)

		DescribeTable("Should fix a cast that removes a unit",
			func(ctx SpecContext, source string, fixed ...string) {
				expectFixes(ctx, source, codes.UnitDropped.Code, fixed)
			},
			Entry("a literal",
				"func f() {\nd i64 ms := i64(5s)\n}",
				"func f() {\nd i64 ms := 5s\n}",
				"func f() {\nd i64 ms := 5ms\n}"),
			Entry("a float literal into an integer",
				"func f() {\nd i64 ms := i64(1.5s)\n}",
				"func f() {\nd i64 ms := i64 ms(1.5s)\n}"),
			Entry("a variable",
				"func f(x i64 s) {\nd i64 ms := 0ms\nd = i64(x)\n}",
				"func f(x i64 s) {\nd i64 ms := 0ms\nd = i64 ms(x)\n}"),
		)

		DescribeTable("Should reject a value with a unit for a name with no unit",
			func(ctx SpecContext, source, message string, fixed ...string) {
				found := expectFixes(ctx, source, codes.UnitMissing.Code, fixed)
				Expect(found.Message).To(Equal("missing unit: " + message))
			},
			Entry("an assignment",
				"import time\nsequence main {\nlast $= 0\n"+
					"stage s1 {\nlast = time.now()\n}\n}",
				"'last' has no unit and cannot take a value in ns",
				"import time\nsequence main {\nlast i64 ns $= 0\n"+
					"stage s1 {\nlast = time.now()\n}\n}",
				"import time\nsequence main {\nlast $= 0\n"+
					"stage s1 {\nlast = i64(time.now())\n}\n}"),
			Entry(
				"an assignment after a read",
				"import time\nsequence main {\nlast $= 0\nq i64 ns := 0\nstage s1 {\n"+
					"q = last + 5\nlast = time.now()\n}\n}",
				"'last' has no unit and cannot take a value in ns",
				"import time\nsequence main {\nlast i64 ns $= 0\nq i64 ns := 0\nstage s1 {\n"+
					"q = last + 5\nlast = time.now()\n}\n}",
				"import time\nsequence main {\nlast $= 0\nq i64 ns := 0\nstage s1 {\n"+
					"q = last + 5\nlast = i64(time.now())\n}\n}",
			),
			Entry("a flow of a literal",
				"sequence main {\nlast i64 := 0\nstage s1 {\n5s -> last\n}\n}",
				"'last' has no unit and cannot take a value in s",
				"sequence main {\nlast i64 s := 0\nstage s1 {\n5s -> last\n}\n}",
				"sequence main {\nlast i64 := 0\nstage s1 {\ni64(5s) -> last\n}\n}"),
			Entry("a flow of a variable",
				"sequence main {\nlast i64 := 0\nspan := 5s\n"+
					"stage s1 {\nspan -> last\n}\n}",
				"'last' has no unit and cannot take a value in s",
				"sequence main {\nlast i64 s := 0\nspan := 5s\n"+
					"stage s1 {\nspan -> last\n}\n}",
				"sequence main {\nlast i64 := 0\nspan := 5s\n"+
					"stage s1 {\ni64(span) -> last\n}\n}"),
			Entry("an assignment in a function",
				"import time\nfunc f() {\nlast := 0\nlast = time.now()\n}",
				"'last' has no unit and cannot take a value in ns",
				"import time\nfunc f() {\nlast i64 ns := 0\nlast = time.now()\n}",
				"import time\nfunc f() {\nlast := 0\nlast = i64(time.now())\n}"),
			Entry("a compound assignment",
				"func f() {\ntotal i64 := 0\ntotal += 5ms\n}",
				"'total' has no unit and cannot take a value in ms",
				"func f() {\ntotal i64 ms := 0\ntotal += 5ms\n}",
				"func f() {\ntotal i64 := 0\ntotal += i64(5ms)\n}"),
			Entry("a result",
				"func f() {d i64 ns} i64 {\nreturn d\n}",
				"the result of 'f' has no unit and cannot take a value in ns",
				"func f() {d i64 ns} i64 ns {\nreturn d\n}",
				"func f() {d i64 ns} i64 {\nreturn i64(d)\n}"),
			Entry("a parameter",
				"import time\nfunc f(start i64) i64 {\nreturn i64(start)\n}\n"+
					"func g() i64 {\nreturn f(time.now())\n}",
				"parameter 'start' of 'f' has no unit and cannot take a value in ns",
				"import time\nfunc f(start i64 ns) i64 {\nreturn i64(start)\n}\n"+
					"func g() i64 {\nreturn f(time.now())\n}",
				"import time\nfunc f(start i64) i64 {\nreturn i64(start)\n}\n"+
					"func g() i64 {\nreturn f(i64(time.now()))\n}"),
			Entry("a parameter of a flow call",
				"d := 5s\nfunc f(x i64) i64 {\nreturn i64(x)\n}\n"+
					"count_ch -> f(x=d) -> sink_ch",
				"parameter 'x' of 'f' has no unit and cannot take a value in s",
				"d := 5s\nfunc f(x i64 s) i64 {\nreturn i64(x)\n}\n"+
					"count_ch -> f(x=d) -> sink_ch",
				"d := 5s\nfunc f(x i64) i64 {\nreturn i64(x)\n}\n"+
					"count_ch -> f(x=i64(d)) -> sink_ch"),
			Entry("a parameter in braces",
				"func f() {x i64} i64 {\nreturn i64(x)\n}\n"+
					"func g(t i64 s) i64 {\nreturn f(t)\n}",
				"parameter 'x' of 'f' has no unit and cannot take a value in s",
				"func f() {x i64 s} i64 {\nreturn i64(x)\n}\n"+
					"func g(t i64 s) i64 {\nreturn f(t)\n}",
				"func f() {x i64} i64 {\nreturn i64(x)\n}\n"+
					"func g(t i64 s) i64 {\nreturn f(i64(t))\n}"),
			Entry(
				"a series element",
				"func f(x i64 ms) i64 {\nys := [1, 2]\nys[0] = x\nreturn ys[0]\n}",
				"'ys' has no unit and cannot take a value in ms",
				"func f(x i64 ms) i64 {\nys := [1, 2]\nys[0] = i64(x)\nreturn ys[0]\n}",
			),
		)

		DescribeTable("Should accept a value with a unit where the unit has a place",
			func(ctx SpecContext, source string) {
				_, diagnostics := analyzeText(ctx, source)
				Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())
			},
			Entry("a declaration, which takes the unit",
				"import time\nfunc f() i64 ns {\nstart i64 := time.now()\n"+
					"start = time.now()\nreturn start\n}"),
			Entry("a cast, which drops the unit",
				"import time\nfunc f(start i64) i64 {\nreturn start\n}\n"+
					"func g() i64 {\nreturn f(i64(time.now()))\n}"),
			Entry("a channel with no unit",
				"sequence main {\nstage s1 {\n5s -> count_ch\n}\n}"),
		)

		DescribeTable("Should reject a series written to a series in another unit",
			func(ctx SpecContext, source, message string) {
				_, diagnostics := analyzeText(ctx, source)
				Expect(diagnostics.Errors()).To(HaveLen(1), diagnostics.String())
				Expect(diagnostics.Errors()[0].Message).
					To(Equal("type mismatch: " + message))
			},
			Entry("an assignment",
				"func f() i64 ms {\nxs := [1s, 2s]\nys := [1ms, 2ms]\nys = xs\n"+
					"return ys[0]\n}",
				"'ys' is a series in ms and cannot take a series in s"),
			Entry("a declaration",
				"func f() i64 ms {\nxs := [1s, 2s]\nys series i64 ms := xs\n"+
					"return ys[0]\n}",
				"'ys' is a series in ms and cannot take a series in s"),
			Entry("a result",
				"func f() series i64 ms {\nxs := [1s, 2s]\nreturn xs\n}",
				"the result of 'f' is a series in ms and cannot take a series in s"),
			Entry("an argument",
				"func g(v series i64 ms) i64 ms {\nreturn v[0]\n}\n"+
					"func f() i64 ms {\nxs := [1s, 2s]\nreturn g(xs)\n}",
				"parameter 'v' of 'g' is a series in ms and cannot take a series in s"),
			Entry("a compound assignment",
				"func f() i64 ms {\nxs := [1s]\nys := [1ms]\nys += xs\nreturn ys[0]\n}",
				"'ys' is a series in ms and cannot take a series in s"),
		)

		DescribeTable("Should give one error",
			func(ctx SpecContext, source, message string) {
				_, diagnostics := analyzeText(ctx, source)
				Expect(diagnostics.Errors()).To(HaveLen(1), diagnostics.String())
				Expect(diagnostics.Errors()[0].Message).To(ContainSubstring(message))
			},
			Entry("series elements of different dimensions",
				"func f() i64 s {\nxs := [1s, 5psi]\nreturn xs[0]\n}",
				"series element 2 has incompatible type"),
			Entry("a value with a unit declared as a string",
				"func f() i64 {\nx str := 5ms\nreturn 0\n}",
				"integer is not compatible with str"),
		)

		DescribeTable(
			"Should reject a write between untyped variables of different kinds",
			func(ctx SpecContext, write, message string) {
				source := "sequence main {\na := 5s\nb := 0.5ms\nstage s1 {\n" + write +
					"\n}\n}"
				_, diagnostics := analyzeText(ctx, source)
				Expect(*diagnostics).To(HaveLen(1), diagnostics.String())
				Expect((*diagnostics)[0].Message).To(Equal("type mismatch: " + message))
			},
			Entry("an integer to a float", `a -> b`,
				"a value type integer does not match channel b value type float"),
			Entry("a float to an integer", `b -> a`,
				"b value type float does not match channel a value type integer"),
		)

		DescribeTable("Should accept a calculation with variables in another unit",
			func(ctx SpecContext, statement string) {
				source := "import time\nsequence main {\nd := 1min\nt := 120s\n" +
					"u f64 ms $= 5.0s\nc := t + t\nstage s1 {\n" + statement + "\n}\n}"
				_, diagnostics := analyzeText(ctx, source)
				Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())
			},
			Entry("an input", `count_ch -> time.wait(t * 2) -> flag_ch`),
			Entry("an input with two variables",
				`count_ch -> time.wait(t * i64(u)) -> flag_ch`),
			Entry("a flow into a variable",
				"t * 60 -> d\ncount_ch -> time.wait(1s) -> flag_ch"),
			Entry("an assignment",
				"d = t * 60\ncount_ch -> time.wait(1s) -> flag_ch"),
			Entry("a variable that is set from a calculation",
				`count_ch -> time.wait(c * 2) -> flag_ch`),
			Entry("a typed declaration",
				"x i64 ns := t + t\ncount_ch -> time.wait(x) -> flag_ch"),
			Entry("a variable that is set from a cast",
				"x := i64 ms(5s)\ncount_ch -> time.wait(x) -> flag_ch"),
		)

		It("Should accept a variable that is not finite as an input in another unit",
			func(ctx SpecContext) {
				_, diagnostics := analyzeText(ctx, "import math\nx f64 s := math.inf\n"+
					"func hold(v f64 ms) i64 {\nreturn 1\n}\n"+
					"count_ch -> hold(v=x) -> out_ch")
				Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())
			})

		DescribeTable("Should accept a calculation in the unit of its target",
			func(ctx SpecContext, statement string) {
				source := "import time\nsequence main {\nd := 1min\nn i64 ns := 5s\n" +
					"stage s1 {\n" + statement + "\n}\n}"
				_, diagnostics := analyzeText(ctx, source)
				Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())
			},
			Entry("literals", `count_ch -> time.wait(10ms + 10ms) -> flag_ch`),
			Entry("a variable in the unit of the input",
				`count_ch -> time.wait(n * 2) -> flag_ch`),
			Entry("a variable in the unit of the variable written",
				"d * 2 -> d\ncount_ch -> time.wait(n) -> flag_ch"),
		)

		DescribeTable(
			"Should warn when an input truncates a reassigned integer variable",
			func(ctx SpecContext, unit, body string, warns bool) {
				source := "func hold(x i64 " + unit + ") i64 " + unit +
					" {\nreturn x\n}\n" +
					"sequence main {\nd i64 s := 120s\nstage s1 {\n" + body + "\n}\n}"
				_, diagnostics := analyzeText(ctx, source)
				Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())
				found := lo.Filter(
					*diagnostics,
					func(d xdiagnostics.Diagnostic, _ int) bool {
						return d.Code == codes.UnitPrecisionLoss.Code
					},
				)
				if !warns {
					Expect(found).To(BeEmpty())
					return
				}
				Expect(found).To(HaveLen(1), diagnostics.String())
			},
			Entry("a write before the call", "min",
				"d = 100s\ncount_ch -> hold(x=d) -> sink_ch", true),
			Entry("a write after the call", "min",
				"count_ch -> hold(x=d) -> sink_ch\nd = 100s", true),
			Entry("an input in a smaller unit", "ms",
				"d = 100s\ncount_ch -> hold(x=d) -> sink_ch", false),
			Entry("a variable that is set one time", "min",
				"count_ch -> hold(x=d) -> sink_ch", false),
		)

		DescribeTable("Should not convert a write that needs no conversion",
			func(ctx SpecContext, declarations, write string) {
				source := "sequence main {\n" + declarations + "\nstage s1 {\n" + write +
					"\n}\n}"
				inter, diagnostics := analyzeText(ctx, source)
				Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())
				for _, n := range inter.Nodes {
					Expect(n.Type).ToNot(HavePrefix(compiler.ScaleSyntheticPrefix))
				}
			},
			Entry("the same unit", "d := 1min\nother := 2min", `other -> d`),
			Entry("no unit on the source", "d := 1min\nother := 2", `other -> d`),
			Entry("a channel", "d := 1min", `count_ch -> d`),
		)

		DescribeTable("Should reject a value that does not convert to its target",
			func(ctx SpecContext, source, message string) {
				_, diagnostics := analyzeText(ctx, source)
				Expect(diagnostics.Ok()).To(BeFalse())
				Expect(diagnostics.String()).To(ContainSubstring(message))
			},
			Entry(
				"a flow of another dimension",
				"sequence main {\nd := 1min\nother := 100psi\nstage s1 {\nother -> d\n}\n}",
				"incompatible dimensions: cannot write psi to 'd' (min)",
			),
			Entry(
				"an assignment of another dimension",
				"sequence main {\nd := 1min\nother := 100psi\nstage s1 {\nd = other\n}\n}",
				"incompatible dimensions: cannot write psi to 'd' (min)",
			),
			Entry("a literal of another dimension",
				"sequence main {\nd := 1min\nstage s1 {\n5psi -> d\n}\n}",
				"incompatible"),
			Entry("a float into an integer",
				"sequence main {\nd := 5\nstage s1 {\n2.5 -> d\n}\n}",
				"does not match"),
			Entry("an input of another dimension",
				"p := 100psi\ncount_ch -> wait(duration=p) -> flag_ch",
				"incompatible dimensions: cannot write psi to parameter 'duration' "+
					"of 'wait' (ns)"),
			Entry("an input of another kind",
				"d := 5s\nfunc hold(x f64 ns) f64 {\nreturn x\n}\n"+
					"count_ch -> hold(x=d) -> flag_ch",
				"expected f64, got i64"),
			Entry("a float rate for an integer time span",
				"r := 0.5hz\ncount_ch -> interval(period=r) -> flag_ch",
				"expected i64, got f64"),
			Entry("a literal float rate for an integer time span",
				"count_ch -> interval(period=0.5hz) -> flag_ch",
				"float is not compatible with i64 ns"),
			Entry("a time span for a rate",
				"d := 5s\nfunc pace(x i64 hz) i64 hz {\nreturn x\n}\n"+
					"count_ch -> pace(x=d) -> sink_ch",
				"incompatible dimensions: cannot write s to parameter 'x' of 'pace' "+
					"(hz)"),
		)

		It("Should convert a reassigned variable on its way into a function", func(
			ctx SpecContext,
		) {
			source := `
			func hold(x i64 ns) i64 ns {
			    return x
			}
			sequence main {
			    d := 5s
			    stage s1 {
			        d = 6s
			        count_ch -> hold(x=d) -> sink_ch
			    }
			}
			inline stage {
			    inline main
			}`
			inter, diagnostics := analyzeText(ctx, source)
			Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())
			scale := findNodeByKey(inter.Nodes, "scale_0")
			Expect(scale.Type).To(Equal(compiler.ScaleSyntheticPrefix + "scale_0"))
			Expect(scale.Inputs[0].Type).To(Equal(
				types.VarRef(MustBeOk(
					findNodeByKey(
						inter.Nodes,
						"var_d_0",
					).Outputs.Get(
						ir.DefaultOutputParam,
					),
				).Type, "var_d_0"),
			))
			x := MustBeOk(findNodeByKey(inter.Nodes, "hold_0").Inputs.Get("x"))
			Expect(x.Type).To(Equal(types.VarRef(types.TimeSpan(), "scale_0")))
			Expect(x.Value).To(Equal(5 * telem.Second))
			Expect(hasEdge(inter, nodeReading(inter, 901), "scale_0")).To(BeTrue(),
				"the trigger must fire the conversion")
		})

		It("Should stamp both units on a reassigned variable of another unit", func(
			ctx SpecContext,
		) {
			source := `
			sequence main {
			    d := 5s
			    stage s1 {
			        d = 6s
			        count_ch -> wait(duration=d) -> flag_ch
			    }
			}
			inline stage {
			    inline main
			}`
			inter, diagnostics := analyzeText(ctx, source)
			Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())
			duration := MustBeOk(
				findNodeByKey(inter.Nodes, "wait_0").Inputs.Get("duration"),
			)
			Expect(duration.Type.Kind).To(Equal(types.KindVarRef))
			Expect(duration.Type.Unit.Name).To(Equal("ns"))
			Expect(duration.Type.Elem.Unit.Name).To(Equal("s"))
			up, down := types.InputScale(duration.Type)
			Expect(up).To(Equal(1e9))
			Expect(down).To(Equal(1e-9))
			Expect(duration.Value).To(Equal(5 * telem.Second))
		})

		It("Should stamp both units on a reassigned rate", func(ctx SpecContext) {
			source := `
			sequence main {
			    r := 10hz
			    stage s1 {
			        r = 20hz
			        count_ch -> interval(period=r) -> flag_ch
			    }
			}
			inline stage {
			    inline main
			}`
			inter, diagnostics := analyzeText(ctx, source)
			Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())
			period := MustBeOk(
				findNodeByKey(inter.Nodes, "interval_0").Inputs.Get("period"),
			)
			Expect(period.Type.Kind).To(Equal(types.KindVarRef))
			Expect(period.Type.Unit.Name).To(Equal("ns"))
			Expect(period.Type.Elem.Unit.Name).To(Equal("hz"))
			Expect(types.InputPeriod(period.Type)).To(Equal(1e9))
			Expect(period.Value).To(Equal(100 * telem.Millisecond))
		})

		It("Should give a computed rate the unit of the input", func(ctx SpecContext) {
			source := `count_ch -> interval(period=25hz+25hz) -> flag_ch`
			inter, diagnostics := analyzeText(ctx, source)
			Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())
			period := MustBeOk(
				findNodeByKey(inter.Nodes, "interval_0").Inputs.Get("period"),
			)
			arg := findNodeByKey(inter.Nodes, period.Type.Name)
			Expect(arg.Type).To(HavePrefix("expression_"))
			Expect(arg.Outputs[0].Type).To(Equal(types.TimeSpan()))
		})

		It("Should sample a computed config input per fire", func(ctx SpecContext) {
			source := `count_ch -> wait(duration=1s+1s) -> flag_ch`
			parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
			inter, diagnostics := text.Analyze(
				ctx,
				parsedText,
				NewRoot(nil, varResolver...),
			)
			Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())
			duration := MustBeOk(
				findNodeByKey(inter.Nodes, "wait_0").Inputs.Get("duration"),
			)
			Expect(duration.Type.Kind).To(Equal(types.KindVarRef))
			arg := findNodeByKey(inter.Nodes, duration.Type.Name)
			Expect(arg.Type).To(HavePrefix("expression_"))
			Expect(hasEdge(inter, nodeReading(inter, 901), arg.Key)).To(BeTrue(),
				"the trigger must fire the computed input")
		})

		It(
			"Should stamp a var ref input for a reassigned variable",
			func(ctx SpecContext) {
				resolver := append([]symbol.Symbol{
					{
						Name: "out_str",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.String()),
						ID:   908,
					},
				}, varResolver...)
				source := `
			func stamp(tag str) {n u8} str {
				return tag
			}
			sequence main {
				fp str := "init"
				stage s1 {
					1 -> stamp(tag="seed") -> fp
					flag_ch -> stamp(tag=fp) -> out_str
				}
			}
			inline stage {
			    inline main
			}`
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				inter, diagnostics := text.Analyze(
					ctx,
					parsedText,
					NewRoot(nil, resolver...),
				)
				Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())
				vars := variableNodes(inter)
				Expect(vars).To(HaveLen(1))
				var ref types.Param
				refNode := ""
				for _, n := range inter.Nodes {
					if p, ok := n.Inputs.Get(
						"tag",
					); ok &&
						p.Type.Kind == types.KindVarRef {
						ref = p
						refNode = n.Key
					}
				}
				Expect(refNode).ToNot(BeEmpty(), "expected a var-ref tag input")
				Expect(ref.Type.Name).To(Equal(vars[0].Key))
				Expect(ref.Type.Elem.Kind).To(Equal(types.KindString))
				Expect(ref.Value).To(Equal("init"))
				for _, e := range inter.Edges {
					Expect(e.Target.Node == refNode && e.Target.Param == "tag").To(
						BeFalse(), "a var-bound input must not be edge-fed",
					)
				}
			},
		)

		It(
			"Should accept a reassigned variable as a native's input value",
			func(ctx SpecContext) {
				resolver := append([]symbol.Symbol{
					{
						Name: "span_ch",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.TimeSpan()),
						ID:   909,
					},
					{
						Name: "done_ch",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.U8()),
						ID:   910,
					},
				}, varResolver...)
				source := `
			sequence main {
				d := 1ns
				stage s1 {
					span_ch -> d
					flag_ch -> wait(duration=d) -> done_ch
				}
			}
			inline stage {
			    inline main
			}`
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				inter, diagnostics := text.Analyze(
					ctx,
					parsedText,
					NewRoot(nil, resolver...),
				)
				Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())
				vars := variableNodes(inter)
				Expect(vars).To(HaveLen(1))
				found := false
				for _, n := range inter.Nodes {
					if p, ok := n.Inputs.Get(
						"duration",
					); ok &&
						p.Type.Kind == types.KindVarRef {
						Expect(p.Type.Name).To(Equal(vars[0].Key))
						found = true
					}
				}
				Expect(found).To(BeTrue(), "expected a var-ref duration input")
			},
		)

		It(
			"Should inline a never-reassigned nested variable input value",
			func(ctx SpecContext) {
				resolver := append([]symbol.Symbol{
					{
						Name: "out_str",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.String()),
						ID:   908,
					},
				}, varResolver...)
				source := `
			func stamp(tag str) {n u8} str {
				return tag
			}
			sequence main {
				k str := "abc"
				stage s1 {
					flag_ch -> stamp(tag=k) -> out_str
				}
			}
			inline stage {
			    inline main
			}`
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				inter, diagnostics := text.Analyze(
					ctx,
					parsedText,
					NewRoot(nil, resolver...),
				)
				Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())
				Expect(variableNodes(inter)).To(BeEmpty())
				found := false
				for _, n := range inter.Nodes {
					if p, ok := n.Inputs.Get("tag"); ok && p.Value == "abc" {
						Expect(p.Type.Kind).To(Equal(types.KindString))
						found = true
					}
				}
				Expect(found).To(BeTrue(), "expected the initial inlined as a literal")
			},
		)

		It(
			"Should stamp a var ref input for a stateful variable",
			func(ctx SpecContext) {
				source := `
			func my_func(tag i64) {n u8} i64 {
				return tag
			}
			sequence main {
				acc i64 $= 5
				stage s1 {
					count_ch -> acc
					flag_ch -> my_func(tag=acc) -> out_ch
				}
			}
			inline stage {
			    inline main
			}`
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				inter, diagnostics := text.Analyze(
					ctx,
					parsedText,
					NewRoot(nil, varResolver...),
				)
				Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())
				vars := variableNodes(inter)
				Expect(vars).To(HaveLen(1))
				Expect(vars[0].Type).To(Equal("stateful_variable"))
				found := false
				for _, n := range inter.Nodes {
					if p, ok := n.Inputs.Get(
						"tag",
					); ok &&
						p.Type.Kind == types.KindVarRef {
						Expect(p.Type.Name).To(Equal(vars[0].Key))
						Expect(p.Type.Elem.Kind).To(Equal(types.KindI64))
						Expect(p.Value).To(BeEquivalentTo(5))
						found = true
					}
				}
				Expect(found).To(BeTrue(), "expected a var-ref tag input")
			},
		)

		It(
			"Should accept a stateful variable as a native's input value",
			func(ctx SpecContext) {
				resolver := append([]symbol.Symbol{
					{
						Name: "span_ch",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.TimeSpan()),
						ID:   909,
					},
					{
						Name: "done_ch",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.U8()),
						ID:   910,
					},
				}, varResolver...)
				source := `
			sequence main {
				d $= 1ns
				stage s1 {
					span_ch -> d
					flag_ch -> wait(duration=d) -> done_ch
				}
			}
			inline stage {
			    inline main
			}`
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				inter, diagnostics := text.Analyze(
					ctx,
					parsedText,
					NewRoot(nil, resolver...),
				)
				Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())
				vars := variableNodes(inter)
				Expect(vars).To(HaveLen(1))
				Expect(vars[0].Type).To(Equal("stateful_variable"))
				found := false
				for _, n := range inter.Nodes {
					if p, ok := n.Inputs.Get(
						"duration",
					); ok &&
						p.Type.Kind == types.KindVarRef {
						Expect(p.Type.Name).To(Equal(vars[0].Key))
						found = true
					}
				}
				Expect(found).To(BeTrue(), "expected a var-ref duration input")
			},
		)

		It(
			"Should inline a never-written stateful variable input value",
			func(ctx SpecContext) {
				source := `
			func my_func(tag i64) {n u8} i64 {
				return tag
			}
			sequence main {
				acc i64 $= 7
				stage s1 {
					flag_ch -> my_func(tag=acc) -> out_ch
				}
			}
			inline stage {
			    inline main
			}`
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				inter, diagnostics := text.Analyze(
					ctx,
					parsedText,
					NewRoot(nil, varResolver...),
				)
				Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())
				Expect(variableNodes(inter)).To(BeEmpty())
				found := false
				for _, n := range inter.Nodes {
					if p, ok := n.Inputs.Get("tag"); ok && p.Value != nil {
						Expect(p.Value).To(BeEquivalentTo(7))
						Expect(p.Type.Kind).To(Equal(types.KindI64))
						found = true
					}
				}
				Expect(found).To(BeTrue(), "expected the initial inlined as a literal")
			},
		)

		It("Should inline a folded cast-of-literal initializer", func(ctx SpecContext) {
			resolver := append([]symbol.Symbol{
				{
					Name: "done_ch",
					Kind: symbol.KindChannel,
					Type: types.Chan(types.U8()),
					ID:   910,
				},
			}, varResolver...)
			source := `
			sequence main {
				d := i64 ns(1s)
				stage s1 {
					flag_ch -> wait(duration=d) -> done_ch
				}
			}
			inline stage {
			    inline main
			}`
			parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
			inter, diagnostics := text.Analyze(
				ctx,
				parsedText,
				NewRoot(nil, resolver...),
			)
			Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())
			Expect(variableNodes(inter)).To(BeEmpty())
			found := false
			for _, n := range inter.Nodes {
				if p, ok := n.Inputs.Get("duration"); ok && p.Value != nil {
					Expect(p.Value).To(BeEquivalentTo(telem.Second))
					Expect(p.Type.Kind).ToNot(Equal(types.KindVarRef))
					found = true
				}
			}
			Expect(found).To(BeTrue(), "expected the folded initial inlined")
		})

		It(
			"Should stamp the folded cast initializer on a var ref",
			func(ctx SpecContext) {
				resolver := append([]symbol.Symbol{
					{
						Name: "span_ch",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.TimeSpan()),
						ID:   909,
					},
					{
						Name: "done_ch",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.U8()),
						ID:   910,
					},
				}, varResolver...)
				source := `
			sequence main {
				d := i64 ns(1s)
				stage s1 {
					span_ch -> d
					flag_ch -> wait(duration=d) -> done_ch
				}
			}
			inline stage {
			    inline main
			}`
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				inter, diagnostics := text.Analyze(
					ctx,
					parsedText,
					NewRoot(nil, resolver...),
				)
				Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())
				vars := variableNodes(inter)
				Expect(vars).To(HaveLen(1))
				found := false
				for _, n := range inter.Nodes {
					if p, ok := n.Inputs.Get(
						"duration",
					); ok &&
						p.Type.Kind == types.KindVarRef {
						Expect(p.Type.Name).To(Equal(vars[0].Key))
						Expect(p.Value).To(BeEquivalentTo(telem.Second))
						found = true
					}
				}
				Expect(found).To(BeTrue(), "expected a var-ref duration input")
			},
		)

		It("Should inline a folded plain-cast initializer", func(ctx SpecContext) {
			source := `
			func my_func(tag i64) {n u8} i64 {
				return tag
			}
			sequence main {
				k := i64(5)
				stage s1 {
					flag_ch -> my_func(tag=k) -> out_ch
				}
			}
			inline stage {
			    inline main
			}`
			parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
			inter, diagnostics := text.Analyze(
				ctx,
				parsedText,
				NewRoot(nil, varResolver...),
			)
			Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())
			Expect(variableNodes(inter)).To(BeEmpty())
			found := false
			for _, n := range inter.Nodes {
				if p, ok := n.Inputs.Get("tag"); ok && p.Value != nil {
					Expect(p.Value).To(BeEquivalentTo(5))
					found = true
				}
			}
			Expect(found).To(BeTrue(), "expected the folded initial inlined")
		})

		It(
			"Should bind a cast of a variable initializer as a var ref input",
			func(ctx SpecContext) {
				source := `
			func my_func(tag i64) {n u8} i64 {
				return tag
			}
			sequence main {
				a := 1
				k := i64(a)
				stage s1 {
					flag_ch -> my_func(tag=k) -> out_ch
				}
			}
			inline stage {
			    inline main
			}`
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				inter, diagnostics := text.Analyze(
					ctx,
					parsedText,
					NewRoot(nil, varResolver...),
				)
				Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())
				tag := MustBeOk(
					findNodeByKey(inter.Nodes, "my_func_0").Inputs.Get("tag"),
				)
				Expect(tag.Type.Kind).To(Equal(types.KindVarRef))
				Expect(tag.Type.Name).To(Equal("var_k_0"))
				Expect(tag.Value).To(Equal(int64(0)))
			},
		)

		It(
			"Should bind a reactive variable input as a var ref to its deref",
			func(ctx SpecContext) {
				source := `
			func my_func(tag i64) {n u8} i64 {
				return tag
			}
			sequence main {
				r := count_ch + 1
				stage s1 {
					flag_ch -> my_func(tag=r) -> out_ch
				}
			}
			inline stage {
			    inline main
			}`
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				inter, diagnostics := text.Analyze(
					ctx,
					parsedText,
					NewRoot(nil, varResolver...),
				)
				Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())
				tag := MustBeOk(
					findNodeByKey(inter.Nodes, "my_func_0").Inputs.Get("tag"),
				)
				Expect(tag.Type.Kind).To(Equal(types.KindVarRef))
				Expect(tag.Type.Name).To(Equal("var_r_0"))
				Expect(tag.Type.Elem.Kind).To(Equal(types.KindI64))
			},
		)

		It(
			"Should reject a reactive variable as a channel input value",
			func(ctx SpecContext) {
				source := `
			func reader(channel chan i64) i64 {
				return channel
			}
			sequence main {
				r := count_ch + 1
				stage s1 {
					reader(channel=r) -> out_ch
				}
			}
			inline stage {
			    inline main
			}`
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				_, diagnostics := text.Analyze(
					ctx,
					parsedText,
					NewRoot(nil, varResolver...),
				)
				Expect(diagnostics.Ok()).To(BeFalse())
				Expect(diagnostics.String()).To(ContainSubstring("must be a channel"))
			},
		)

		It(
			"Should bind a reactive variable input of a native as a var ref",
			func(ctx SpecContext) {
				resolver := append([]symbol.Symbol{
					{
						Name: "span_ch",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.TimeSpan()),
						ID:   909,
					},
					{
						Name: "done_ch",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.U8()),
						ID:   910,
					},
				}, varResolver...)
				source := `
			sequence main {
				r := span_ch + 1ns
				stage s1 {
					flag_ch -> wait(duration=r) -> done_ch
				}
			}
			inline stage {
			    inline main
			}`
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				inter, diagnostics := text.Analyze(
					ctx,
					parsedText,
					NewRoot(nil, resolver...),
				)
				Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())
				duration := MustBeOk(
					findNodeByKey(inter.Nodes, "wait_0").Inputs.Get("duration"),
				)
				Expect(duration.Type.Kind).To(Equal(types.KindVarRef))
				Expect(duration.Type.Name).To(Equal("var_r_0"))
			},
		)

		Describe("Mid-chain variable reads", func() {
			// liveReads returns the constant nodes whose value input references a
			// variable node, i.e. triggered live reads.
			liveReads := func(inter ir.IR) []ir.Node {
				var out []ir.Node
				for _, n := range inter.Nodes {
					if n.Type != "constant" {
						continue
					}
					if p, ok := n.Inputs.Get("value"); ok &&
						p.Type.Kind == types.KindVarRef {
						out = append(out, n)
					}
				}
				return out
			}
			noEmptyEdgeTargets := func(inter ir.IR) {
				GinkgoHelper()
				for _, e := range inter.Edges {
					Expect(e.Target.Node).ToNot(BeEmpty(),
						"an edge must never target an empty node key")
					Expect(e.Source.Node).ToNot(BeEmpty(),
						"an edge must never leave an empty node key")
				}
			}

			It(
				"Should lower a mid-chain read of a flow-written string variable to a live read",
				func(ctx SpecContext) {
					resolver := append([]symbol.Symbol{
						{
							Name: "str_ch",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.String()),
							ID:   906,
						},
						{
							Name: "out_str",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.String()),
							ID:   907,
						},
					}, varResolver...)
					source := `
				sequence main {
					t := "hello"
					stage s1 {
						str_ch -> t
						flag_ch -> t -> out_str
					}
				}
				inline stage {
				    inline main
				}`
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					inter, diagnostics := text.Analyze(
						ctx,
						parsedText,
						NewRoot(nil, resolver...),
					)
					Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())
					noEmptyEdgeTargets(inter)
					vars := variableNodes(inter)
					Expect(vars).To(HaveLen(1))
					reads := liveReads(inter)
					Expect(reads).To(HaveLen(1))
					p := MustBeOk(reads[0].Inputs.Get("value"))
					Expect(p.Type.Name).To(Equal(vars[0].Key))
					Expect(p.Type.Elem.Kind).To(Equal(types.KindString))
					Expect(p.Value).To(Equal("hello"))
					flagRead := nodeReading(inter, 903)
					strWrite := nodeWriting(inter, 907)
					Expect(hasEdge(inter, flagRead, reads[0].Key)).To(BeTrue(),
						"the trigger must feed the live read")
					Expect(hasEdge(inter, reads[0].Key, strWrite)).To(BeTrue(),
						"the live read must feed the channel write")
					strRead := nodeReading(inter, 906)
					Expect(hasEdge(inter, strRead, vars[0].Key)).To(BeTrue(),
						"the flow write must still feed the register")
				},
			)

			It(
				"Should lower a mid-chain read of an assignment-written variable to a live read",
				func(ctx SpecContext) {
					source := `
				sequence main {
					k i64 := 5
					stage s1 {
						flag_ch -> k -> out_ch
					}
					stage s2 {
						k = 9
					}
				}
				inline stage {
				    inline main
				}`
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					inter, diagnostics := text.Analyze(
						ctx,
						parsedText,
						NewRoot(nil, varResolver...),
					)
					Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())
					noEmptyEdgeTargets(inter)
					vars := variableNodes(inter)
					Expect(vars).To(HaveLen(1))
					reads := liveReads(inter)
					Expect(reads).To(HaveLen(1))
					p := MustBeOk(reads[0].Inputs.Get("value"))
					Expect(p.Type.Name).To(Equal(vars[0].Key))
					Expect(p.Type.Elem.Kind).To(Equal(types.KindI64))
					Expect(p.Value).To(BeEquivalentTo(5))
					Expect(hasEdge(inter, nodeReading(inter, 903), reads[0].Key)).
						To(BeTrue())
					Expect(hasEdge(inter, reads[0].Key, nodeWriting(inter, 902))).
						To(BeTrue())
				},
			)

			It(
				"Should keep a chain-head read wired straight off the register",
				func(ctx SpecContext) {
					source := `
				sequence main {
					k i64 := 5
					stage s1 {
						count_ch -> k
						k -> out_ch
					}
				}
				inline stage {
				    inline main
				}`
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					inter, diagnostics := text.Analyze(
						ctx,
						parsedText,
						NewRoot(nil, varResolver...),
					)
					Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())
					noEmptyEdgeTargets(inter)
					vars := variableNodes(inter)
					Expect(vars).To(HaveLen(1))
					Expect(liveReads(inter)).To(BeEmpty(),
						"a head read must not synthesize a live-read node")
					Expect(hasEdge(inter, vars[0].Key, nodeWriting(inter, 902))).
						To(BeTrue(), "the register must feed the write directly")
				},
			)

			It(
				"Should register-back a mid-chain read with no other write site",
				func(ctx SpecContext) {
					resolver := append([]symbol.Symbol{
						{
							Name: "out_str",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.String()),
							ID:   907,
						},
					}, varResolver...)
					source := `
				sequence main {
					t := "hello"
					stage s1 {
						flag_ch -> t -> out_str
					}
				}
				inline stage {
				    inline main
				}`
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					inter, diagnostics := text.Analyze(
						ctx,
						parsedText,
						NewRoot(nil, resolver...),
					)
					Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())
					noEmptyEdgeTargets(inter)
					vars := variableNodes(inter)
					Expect(vars).To(HaveLen(1))
					reads := liveReads(inter)
					Expect(reads).To(HaveLen(1))
					p := MustBeOk(reads[0].Inputs.Get("value"))
					Expect(p.Type.Name).To(Equal(vars[0].Key))
					Expect(p.Value).To(Equal("hello"))
					Expect(hasEdge(inter, nodeReading(inter, 903), reads[0].Key)).
						To(BeTrue())
					Expect(hasEdge(inter, reads[0].Key, nodeWriting(inter, 907))).
						To(BeTrue())
				},
			)

			It("Should synthesize one live read per use site", func(ctx SpecContext) {
				source := `
				sequence main {
					k i64 := 5
					stage s1 {
						count_ch -> k
						flag_ch -> k -> out_ch
						flag_ch -> k -> sink_ch
					}
				}
				inline stage {
				    inline main
				}`
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				inter, diagnostics := text.Analyze(
					ctx,
					parsedText,
					NewRoot(nil, varResolver...),
				)
				Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())
				noEmptyEdgeTargets(inter)
				vars := variableNodes(inter)
				Expect(vars).To(HaveLen(1))
				reads := liveReads(inter)
				Expect(reads).To(HaveLen(2))
				Expect(reads[0].Key).ToNot(Equal(reads[1].Key))
				for _, r := range reads {
					p := MustBeOk(r.Inputs.Get("value"))
					Expect(p.Type.Name).To(Equal(vars[0].Key))
				}
			})

			It(
				"Should lower a mid-chain read of a stateful variable to a live read",
				func(ctx SpecContext) {
					source := `
				sequence main {
					acc i64 $= 7
					stage s1 {
						count_ch -> acc
						flag_ch -> acc -> out_ch
					}
				}
				inline stage {
				    inline main
				}`
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					inter, diagnostics := text.Analyze(
						ctx,
						parsedText,
						NewRoot(nil, varResolver...),
					)
					Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())
					noEmptyEdgeTargets(inter)
					vars := variableNodes(inter)
					Expect(vars).To(HaveLen(1))
					Expect(vars[0].Type).To(Equal("stateful_variable"))
					reads := liveReads(inter)
					Expect(reads).To(HaveLen(1))
					p := MustBeOk(reads[0].Inputs.Get("value"))
					Expect(p.Type.Name).To(Equal(vars[0].Key))
					Expect(p.Value).To(BeEquivalentTo(7))
				},
			)

			It(
				"Should feed a downstream function from a mid-chain live read",
				func(ctx SpecContext) {
					source := `
				func double() {n i64} i64 {
					return n * 2
				}
				sequence main {
					k i64 := 5
					stage s1 {
						count_ch -> k
						flag_ch -> k -> double() -> out_ch
					}
				}
				inline stage {
				    inline main
				}`
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					inter, diagnostics := text.Analyze(
						ctx,
						parsedText,
						NewRoot(nil, varResolver...),
					)
					Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())
					noEmptyEdgeTargets(inter)
					reads := liveReads(inter)
					Expect(reads).To(HaveLen(1))
					fnKey := ""
					for _, n := range inter.Nodes {
						if n.Type == "double" {
							fnKey = n.Key
						}
					}
					Expect(fnKey).ToNot(BeEmpty(), "expected a double() node")
					Expect(hasEdge(inter, reads[0].Key, fnKey)).To(BeTrue(),
						"the live read must feed the function")
				},
			)
		})

		Describe("Triggered expression variable reads", func() {
			exprResolver := append([]symbol.Symbol{
				{
					Name: "msg_ch",
					Kind: symbol.KindChannel,
					Type: types.Chan(types.String()),
					ID:   908,
				},
				{
					Name: "sensor_f",
					Kind: symbol.KindChannel,
					Type: types.Chan(types.F64()),
					ID:   909,
				},
				{
					Name: "backup_f",
					Kind: symbol.KindChannel,
					Type: types.Chan(types.F64()),
					ID:   910,
				},
			}, varResolver...)

			findExpression := func(inter ir.IR) (ir.Node, bool) {
				for _, n := range inter.Nodes {
					if strings.HasPrefix(n.Type, "expression_") {
						return n, true
					}
				}
				return ir.Node{}, false
			}
			edgeInto := func(inter ir.IR, node, param string) bool {
				for _, e := range inter.Edges {
					if e.Target.Node == node && e.Target.Param == param {
						return true
					}
				}
				return false
			}
			analyze := func(ctx SpecContext, source string) ir.IR {
				GinkgoHelper()
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				inter, diagnostics := text.Analyze(
					ctx,
					parsedText,
					NewRoot(nil, exprResolver...),
				)
				Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())
				return inter
			}

			It(
				"Should bind a triggered format-string read of a reassigned variable as a var ref",
				func(ctx SpecContext) {
					inter := analyze(ctx, `
				sequence main {
					k i64 := 5
					stage s1 {
						flag_ch -> f"v={k}" -> msg_ch
					}
					stage s2 {
						k = 9
					}
				}
				inline stage {
				    inline main
				}`)
					vars := variableNodes(inter)
					Expect(vars).To(HaveLen(1))
					fmtNode := MustBeOk(findExpression(inter))
					p := MustBeOk(fmtNode.Inputs.Get("k"))
					Expect(p.Type.Kind).To(Equal(types.KindVarRef))
					Expect(p.Type.Name).To(Equal(vars[0].Key))
					Expect(p.Type.Elem.Kind).To(Equal(types.KindI64))
					Expect(edgeInto(inter, fmtNode.Key, "k")).To(BeFalse(),
						"a var ref param must not be edge-fed")
					Expect(
						hasEdge(inter, nodeReading(inter, 903), fmtNode.Key),
					).To(BeTrue(),
						"the trigger must feed the format node")
				},
			)

			It(
				"Should bind a triggered expression read of a reassigned variable as a var ref",
				func(ctx SpecContext) {
					inter := analyze(ctx, `
				sequence main {
					k i64 := 5
					stage s1 {
						flag_ch -> str(k) -> msg_ch
					}
					stage s2 {
						k = 9
					}
				}
				inline stage {
				    inline main
				}`)
					vars := variableNodes(inter)
					Expect(vars).To(HaveLen(1))
					exprNode := MustBeOk(findExpression(inter))
					p := MustBeOk(exprNode.Inputs.Get("k"))
					Expect(p.Type.Kind).To(Equal(types.KindVarRef))
					Expect(p.Type.Name).To(Equal(vars[0].Key))
					Expect(edgeInto(inter, exprNode.Key, "k")).To(BeFalse(),
						"a var ref param must not be edge-fed")
				},
			)

			It(
				"Should leave the synthesized function's params unstamped",
				func(ctx SpecContext) {
					inter := analyze(ctx, `
				sequence main {
					k i64 := 5
					stage s1 {
						flag_ch -> f"v={k}" -> msg_ch
					}
					stage s2 {
						k = 9
					}
				}
				inline stage {
				    inline main
				}`)
					synth := lo.Filter(
						inter.Functions,
						func(f ir.Function, _ int) bool {
							return strings.HasPrefix(
								f.Key,
								"expression_",
							)
						},
					)
					Expect(synth).To(HaveLen(1))
					fp := MustBeOk(synth[0].Inputs.Get("k"))
					Expect(fp.Type.Kind).To(Equal(types.KindI64),
						"the function param must keep the value type")
				},
			)

			It(
				"Should keep a chain-head format string fed from the register",
				func(ctx SpecContext) {
					inter := analyze(ctx, `
				sequence main {
					k i64 := 5
					stage s1 {
						f"v={k}" -> msg_ch
					}
					stage s2 {
						k = 9
					}
				}
				inline stage {
				    inline main
				}`)
					vars := variableNodes(inter)
					Expect(vars).To(HaveLen(1))
					fmtNode := MustBeOk(findExpression(inter))
					p := MustBeOk(fmtNode.Inputs.Get("k"))
					Expect(p.Type.Kind).To(Equal(types.KindI64))
					Expect(edgeInto(inter, fmtNode.Key, "k")).To(BeTrue(),
						"a head read must stay edge-fed so writes fire it")
					Expect(hasEdge(inter, vars[0].Key, fmtNode.Key)).To(BeTrue())
				},
			)

			It(
				"Should bind a triggered read of a stateful variable as a var ref",
				func(ctx SpecContext) {
					inter := analyze(ctx, `
				sequence main {
					acc i64 $= 7
					stage s1 {
						count_ch -> acc
						flag_ch -> f"a={acc}" -> msg_ch
					}
				}
				inline stage {
				    inline main
				}`)
					vars := variableNodes(inter)
					Expect(vars).To(HaveLen(1))
					Expect(vars[0].Type).To(Equal("stateful_variable"))
					fmtNode := MustBeOk(findExpression(inter))
					p := MustBeOk(fmtNode.Inputs.Get("acc"))
					Expect(p.Type.Kind).To(Equal(types.KindVarRef))
					Expect(p.Type.Name).To(Equal(vars[0].Key))
				},
			)

			It(
				"Should keep a triggered read of a reactive variable edge-fed",
				func(ctx SpecContext) {
					inter := analyze(ctx, `
				sequence main {
					r := count_ch + 1
					stage s1 {
						flag_ch -> f"r={r}" -> msg_ch
					}
				}
				inline stage {
				    inline main
				}`)
					vars := variableNodes(inter)
					Expect(vars).To(HaveLen(1))
					fmtNode := MustBeOk(findExpression(inter))
					p := MustBeOk(fmtNode.Inputs.Get("r"))
					Expect(p.Type.Kind).ToNot(Equal(types.KindVarRef))
					Expect(edgeInto(inter, fmtNode.Key, "r")).To(BeTrue(),
						"a reactive read must stay edge-fed")
					Expect(hasEdge(inter, vars[0].Key, fmtNode.Key)).To(BeTrue())
				},
			)

			It(
				"Should keep a triggered read of a rebound alias edge-fed",
				func(ctx SpecContext) {
					inter := analyze(ctx, `
				sequence main {
					src := sensor_f
					stage s1 {
						flag_ch -> f"v={src}" -> msg_ch
					}
					stage s2 {
						src = backup_f
					}
				}
				inline stage {
				    inline main
				}`)
					fmtNode := MustBeOk(findExpression(inter))
					p := MustBeOk(fmtNode.Inputs.Get("src"))
					Expect(p.Type.Kind).To(Equal(types.KindF64))
					Expect(edgeInto(inter, fmtNode.Key, "src")).To(BeTrue(),
						"an alias read must stay edge-fed through its read node")
				},
			)

			It(
				"Should stamp every variable in a multi-placeholder format string",
				func(ctx SpecContext) {
					inter := analyze(ctx, `
				sequence main {
					a i64 := 1
					b i64 := 2
					stage s1 {
						flag_ch -> f"{a}-{b}" -> msg_ch
					}
					stage s2 {
						a = 3
						b = 4
					}
				}
				inline stage {
				    inline main
				}`)
					vars := variableNodes(inter)
					Expect(vars).To(HaveLen(2))
					fmtNode := MustBeOk(findExpression(inter))
					pa := MustBeOk(fmtNode.Inputs.Get("a"))
					pb := MustBeOk(fmtNode.Inputs.Get("b"))
					Expect(pa.Type.Kind).To(Equal(types.KindVarRef))
					Expect(pb.Type.Kind).To(Equal(types.KindVarRef))
					Expect(pa.Type.Name).ToNot(Equal(pb.Type.Name))
					Expect(edgeInto(inter, fmtNode.Key, "a")).To(BeFalse())
					Expect(edgeInto(inter, fmtNode.Key, "b")).To(BeFalse())
				},
			)

			It(
				"Should mix a var ref with a channel placeholder",
				func(ctx SpecContext) {
					inter := analyze(ctx, `
				sequence main {
					k i64 := 5
					stage s1 {
						flag_ch -> f"v={k} c={count_ch}" -> msg_ch
					}
					stage s2 {
						k = 9
					}
				}
				inline stage {
				    inline main
				}`)
					fmtNode := MustBeOk(findExpression(inter))
					p := MustBeOk(fmtNode.Inputs.Get("k"))
					Expect(p.Type.Kind).To(Equal(types.KindVarRef))
					Expect(edgeInto(inter, fmtNode.Key, "k")).To(BeFalse())
					Expect(fmtNode.Channels.Read).To(HaveKey(uint32(901)))
				},
			)

			It(
				"Should stamp a self-incrementing expression and keep its feeder edge",
				func(ctx SpecContext) {
					inter := analyze(ctx, `
				sequence main {
					stage s1 {
						counter i64 := 0
						1 => counter + 1 => counter
					}
				}
				inline stage {
				    inline main
				}`)
					vars := variableNodes(inter)
					Expect(vars).To(HaveLen(1))
					exprNode := MustBeOk(findExpression(inter))
					p := MustBeOk(exprNode.Inputs.Get("counter"))
					Expect(p.Type.Kind).To(Equal(types.KindVarRef))
					Expect(p.Type.Name).To(Equal(vars[0].Key))
					Expect(hasEdge(inter, exprNode.Key, vars[0].Key)).To(BeTrue(),
						"the increment must still feed the register")
				},
			)

			It(
				"Should not lift a never-reassigned variable placeholder",
				func(ctx SpecContext) {
					inter := analyze(ctx, `
				sequence main {
					k i64 := 5
					stage s1 {
						flag_ch -> f"v={k}" -> msg_ch
					}
				}
				inline stage {
				    inline main
				}`)
					Expect(variableNodes(inter)).To(BeEmpty())
					fmtNode := MustBeOk(findExpression(inter))
					_, ok := fmtNode.Inputs.Get("k")
					Expect(ok).To(BeFalse(), "a folded read must not become a param")
				},
			)
		})

		It(
			"Should bind a reassigned reactive variable input as a var ref",
			func(ctx SpecContext) {
				source := `
			func my_func(tag i64) {n u8} i64 {
				return tag
			}
			sequence main {
				r := count_ch + 1
				stage s1 {
					r = count_ch * 2
					flag_ch -> my_func(tag=r) -> out_ch
				}
			}
			inline stage {
			    inline main
			}`
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				inter, diagnostics := text.Analyze(
					ctx,
					parsedText,
					NewRoot(nil, varResolver...),
				)
				Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())
				tag := MustBeOk(
					findNodeByKey(inter.Nodes, "my_func_0").Inputs.Get("tag"),
				)
				Expect(tag.Type.Kind).To(Equal(types.KindVarRef))
				Expect(tag.Type.Name).To(Equal("var_r_0"))
			},
		)

		It(
			"Should reject a reassigned reactive variable as a channel input value",
			func(ctx SpecContext) {
				source := `
			func reader(channel chan i64) i64 {
				return channel
			}
			sequence main {
				r := count_ch + 1
				stage s1 {
					r = count_ch * 2
					reader(channel=r) -> out_ch
				}
			}
			inline stage {
			    inline main
			}`
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				_, diagnostics := text.Analyze(
					ctx,
					parsedText,
					NewRoot(nil, varResolver...),
				)
				Expect(diagnostics.Ok()).To(BeFalse())
				Expect(diagnostics.String()).To(ContainSubstring("must be a channel"))
			},
		)

		It(
			"Should lower an input expression to a node fired by the call's trigger",
			func(ctx SpecContext) {
				source := `
			func my_func(tag i64) {n u8} i64 {
				return tag
			}
			sequence main {
				r := count_ch + 1
				stage s1 {
					flag_ch -> my_func(tag=r + 1) -> out_ch
				}
			}
			inline stage {
			    inline main
			}`
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				inter, diagnostics := text.Analyze(
					ctx,
					parsedText,
					NewRoot(nil, varResolver...),
				)
				Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())
				tag := MustBeOk(
					findNodeByKey(inter.Nodes, "my_func_0").Inputs.Get("tag"),
				)
				Expect(tag.Type.Kind).To(Equal(types.KindVarRef))
				arg := findNodeByKey(inter.Nodes, tag.Type.Name)
				Expect(arg.Type).To(HavePrefix("expression_"))
				Expect(hasEdge(inter, nodeReading(inter, 903), arg.Key)).To(BeTrue(),
					"the trigger must fire the computed input")
				Expect(hasEdge(inter, "var_r_0", arg.Key)).To(BeTrue(),
					"the reactive read inside the input must follow its deref")
			},
		)

		It(
			"Should reject a write-channel alias as an input value",
			func(ctx SpecContext) {
				resolver := append([]symbol.Symbol{
					{
						Name: "cmd_ch",
						Kind: symbol.KindChannel,
						Type: types.WriteChan(types.I64()),
						ID:   905,
					},
				}, varResolver...)
				source := `
			func my_func(tag i64) {n u8} i64 {
				return tag
			}
			sequence main {
				w := cmd_ch
				stage s1 {
					flag_ch -> my_func(tag=w) -> out_ch
				}
			}
			inline stage {
			    inline main
			}`
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				_, diagnostics := text.Analyze(
					ctx,
					parsedText,
					NewRoot(nil, resolver...),
				)
				Expect(diagnostics.Ok()).To(BeFalse())
				Expect(diagnostics.String()).To(ContainSubstring("cannot be a channel"))
			},
		)

		It(
			"Should resolve a channel alias to its source channel as a channel input value",
			func(ctx SpecContext) {
				source := `
			func reader(channel chan i64) i64 {
				return channel
			}
			sequence main {
				a := count_ch
				stage s1 {
					reader(channel=a) -> out_ch
				}
			}
			inline stage {
			    inline main
			}`
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				inter, diagnostics := text.Analyze(
					ctx,
					parsedText,
					NewRoot(nil, varResolver...),
				)
				Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())
				found := false
				for _, n := range inter.Nodes {
					for _, p := range n.Inputs {
						Expect(p.Type.Kind).ToNot(Equal(types.KindVarRef),
							"an alias must not stamp a var ref")
					}
					for _, name := range n.Channels.Read {
						if name == "a" {
							found = true
						}
					}
				}
				Expect(
					found,
				).To(BeTrue(), "expected the alias registered as a read channel")
			},
		)

		It(
			"Should resolve a write-channel alias as a channel input value",
			func(ctx SpecContext) {
				resolver := append([]symbol.Symbol{
					{
						Name: "cmd_ch",
						Kind: symbol.KindChannel,
						Type: types.WriteChan(types.I64()),
						ID:   905,
					},
				}, varResolver...)
				source := `
			func writer(channel chan i64) {value i64} {
				channel = value
			}
			sequence main {
				w := cmd_ch
				stage s1 {
					count_ch -> writer(channel=w)
				}
			}
			inline stage {
			    inline main
			}`
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				inter, diagnostics := text.Analyze(
					ctx,
					parsedText,
					NewRoot(nil, resolver...),
				)
				Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())
				found := false
				for _, n := range inter.Nodes {
					for _, name := range n.Channels.Write {
						if name == "w" {
							found = true
						}
					}
				}
				Expect(
					found,
				).To(BeTrue(), "expected the alias registered as a write channel")
			},
		)

		It(
			"Should accept a rebound channel alias as a channel input value",
			func(ctx SpecContext) {
				source := `
			func reader(channel chan i64) i64 {
				return channel
			}
			sequence main {
				a := count_ch
				stage s1 {
					a = sink_ch
					reader(channel=a) -> out_ch
				}
			}
			inline stage {
			    inline main
			}`
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				_, diagnostics := text.Analyze(
					ctx,
					parsedText,
					NewRoot(nil, varResolver...),
				)
				Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())
			},
		)

		It(
			"Should register declared and rebound channels for a rebound alias chan input",
			func(ctx SpecContext) {
				source := `
			func reader(channel chan i64) i64 {
				return channel
			}
			sequence main {
				a := count_ch
				stage s1 {
					reader(channel=a) -> out_ch
				}
				stage s2 {
					a = sink_ch
				}
			}
			inline stage {
			    inline main
			}`
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				inter, diagnostics := text.Analyze(
					ctx,
					parsedText,
					NewRoot(nil, varResolver...),
				)
				Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())
				n := findNodeByType(inter.Nodes, "reader")
				Expect(n.Channels.Read).To(HaveKey(uint32(901)),
					"declared binding must stay a read candidate")
				Expect(n.Channels.Read).To(HaveKey(uint32(904)),
					"rebound binding must be a read candidate")
			},
		)

		It(
			"Should register declared and rebound channels for a rebound alias chan write input",
			func(ctx SpecContext) {
				resolver := append([]symbol.Symbol{
					{
						Name: "cmd_ch",
						Kind: symbol.KindChannel,
						Type: types.WriteChan(types.I64()),
						ID:   905,
					},
					{
						Name: "cmd2_ch",
						Kind: symbol.KindChannel,
						Type: types.WriteChan(types.I64()),
						ID:   906,
					},
				}, varResolver...)
				source := `
			func writer(channel chan i64) {value i64} {
				channel = value
			}
			sequence main {
				w := cmd_ch
				stage s1 {
					count_ch -> writer(channel=w)
				}
				stage s2 {
					w = cmd2_ch
				}
			}
			inline stage {
			    inline main
			}`
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				inter, diagnostics := text.Analyze(
					ctx,
					parsedText,
					NewRoot(nil, resolver...),
				)
				Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())
				n := findNodeByType(inter.Nodes, "writer")
				Expect(n.Channels.Write).To(HaveKey(uint32(905)),
					"declared binding must stay a write candidate")
				Expect(n.Channels.Write).To(HaveKey(uint32(906)),
					"rebound binding must be a write candidate")
			},
		)

		It(
			"Should reject a literal variable as a channel input value",
			func(ctx SpecContext) {
				source := `
			func reader(channel chan i64) i64 {
				return channel
			}
			sequence main {
				d := 5
				stage s1 {
					reader(channel=d) -> out_ch
				}
			}
			inline stage {
			    inline main
			}`
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				_, diagnostics := text.Analyze(
					ctx,
					parsedText,
					NewRoot(nil, varResolver...),
				)
				Expect(diagnostics.Ok()).To(BeFalse())
				Expect(diagnostics.String()).To(ContainSubstring("type mismatch"))
			},
		)

		It(
			"Should reject a stateful variable as a channel input value",
			func(ctx SpecContext) {
				source := `
			func reader(channel chan i64) i64 {
				return channel
			}
			sequence main {
				d i64 $= 5
				stage s1 {
					reader(channel=d) -> out_ch
				}
			}
			inline stage {
			    inline main
			}`
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				_, diagnostics := text.Analyze(
					ctx,
					parsedText,
					NewRoot(nil, varResolver...),
				)
				Expect(diagnostics.Ok()).To(BeFalse())
				Expect(diagnostics.String()).To(ContainSubstring("type mismatch"))
			},
		)

		It("Should reject a channel alias as an input value", func(ctx SpecContext) {
			source := `
			func my_func(tag i64) {n u8} i64 {
				return tag
			}
			sequence main {
				p := count_ch
				stage s1 {
					flag_ch -> my_func(tag=p) -> out_ch
				}
			}
			inline stage {
			    inline main
			}`
			parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
			_, diagnostics := text.Analyze(
				ctx,
				parsedText,
				NewRoot(nil, varResolver...),
			)
			Expect(diagnostics.Ok()).To(BeFalse())
			Expect(diagnostics.String()).To(ContainSubstring("cannot be a channel"))
		})

		DescribeTable(
			"Should lower a flow on a variable with a computed initializer",
			func(ctx SpecContext, source string) {
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				inter, diagnostics := text.Analyze(
					ctx,
					parsedText,
					NewRoot(nil, varResolver...),
				)
				Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())
				Expect(inter.Nodes).ToNot(BeEmpty())
			},
			Entry("top-level source", "y := 1 + 2\ny -> out_ch"),
			Entry("stage source",
				"sequence main {\nstage a {\ny := 1 + 2\ny -> out_ch\n}\n}"+runMain),
			Entry("stage sink",
				"sequence main {\nstage a {\ny := 1 + 2\ncount_ch -> y\n}\n}"+runMain),
			Entry("derived from a reactive variable",
				"sequence main {\na i64 := count_ch + 1\ny i64 := a + 2\n"+
					"stage s {\ny -> sink_ch\n}\n}"+runMain),
			Entry("written and read in a sequence",
				"sequence main {\ny := 1 + 2\nstage a {\ncount_ch -> y\n"+
					"y -> out_ch\n}\n}"+runMain),
		)

		DescribeTable("Should lower reactive re-expression and alias rebind",
			func(ctx SpecContext, source string) {
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				inter, diagnostics := text.Analyze(
					ctx,
					parsedText,
					NewRoot(nil, varResolver...),
				)
				Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())
				Expect(inter.Nodes).ToNot(BeEmpty())
			},
			Entry("reactive variable reassigned to a new expression", `
				sequence main {
					r i64 := count_ch + 1
					stage s1 {
						r = count_ch + 2
					}
				}
				inline stage {
				    inline main
				}`),
			Entry("channel read/write alias rebound to another channel", `
				sequence main {
					p := count_ch
					stage s1 {
						count_ch > 0 => s2
					}
					stage s2 {
						p = out_ch
					}
				}
				inline stage {
				    inline main
				}`),
			Entry("alias drives a flow after rebind", `
				sequence main {
					p := count_ch
					stage s1 {
						p -> sink_ch
					}
				}
				inline stage {
				    inline main
				}`),
			Entry("reactive variable reassigned across two stages", `
				sequence main {
					r i64 := count_ch + 1
					stage s1 {
						count_ch > 5 => s2
						r = count_ch + 2
					}
					stage s2 {
						r = count_ch + 3
					}
				}
				inline stage {
				    inline main
				}`),
			Entry("alias rebound in two stages", `
				sequence main {
					p := count_ch
					stage s1 {
						count_ch > 0 => s2
						p = out_ch
					}
					stage s2 {
						p = sink_ch
					}
				}
				inline stage {
				    inline main
				}`),
			Entry("reactive variable feeds a flow and is reassigned", `
				sequence main {
					r i64 := count_ch + 1
					stage s1 {
						r -> out_ch
						r = count_ch + 2
					}
				}
				inline stage {
				    inline main
				}`),
			Entry("alias is written by a flow", `
				sequence main {
					p := count_ch
					stage s1 {
						out_ch -> p
					}
				}
				inline stage {
				    inline main
				}`),
			Entry("alias written by a flow then rebound", `
				sequence main {
					p := count_ch
					stage s1 {
						out_ch -> p
						count_ch > 0 => s2
					}
					stage s2 {
						p = sink_ch
					}
				}
				inline stage {
				    inline main
				}`),
			Entry("value variable written then read in a flow", `
				sequence main {
					v i64 := 0
					stage s1 {
						count_ch -> v
						v -> out_ch
					}
				}
				inline stage {
				    inline main
				}`),
			Entry("reactive variable reassigned across three stages", `
				sequence main {
					r i64 := count_ch + 1
					stage s1 {
						count_ch > 1 => s2
						r = count_ch + 2
					}
					stage s2 {
						count_ch > 2 => s3
						r = count_ch + 3
					}
					stage s3 {
						r = count_ch + 4
					}
				}
				inline stage {
				    inline main
				}`),
			Entry("alias read in a transition then written", `
				sequence main {
					p := count_ch
					stage s1 {
						p > 0 => s2
						out_ch -> p
					}
					stage s2 {
					}
				}
				inline stage {
				    inline main
				}`),
			Entry("value variable initialized then reassigned to a literal", `
				sequence main {
					level i64 := 5
					stage s1 {
						count_ch > 0 => s2
					}
					stage s2 {
						level = 10
					}
				}
				inline stage {
				    inline main
				}`),
			Entry("value variable copied from another value variable", `
				sequence main {
					v i64 := 0
					w i64 := 0
					stage s1 {
						count_ch -> v
						w = v
					}
				}
				inline stage {
				    inline main
				}`),
			Entry("alias read in an expression in a later stage", `
				sequence main {
					p := count_ch
					stage s1 {
						count_ch > 0 => s2
					}
					stage s2 {
						p + 1 -> out_ch
					}
				}
				inline stage {
				    inline main
				}`),
			Entry("reactive variable copied to a value variable", `
				sequence main {
					r i64 := count_ch + 1
					m i64 := 0
					stage s1 {
						m = r
					}
				}
				inline stage {
				    inline main
				}`),
		)

		It("Should lower a format-string flow node", func(ctx SpecContext) {
			res := []symbol.Symbol{
				{
					Name: "count_ch",
					Kind: symbol.KindChannel,
					Type: types.Chan(types.I64()),
					ID:   901,
				},
				{
					Name: "msg_ch",
					Kind: symbol.KindChannel,
					Type: types.Chan(types.String()),
					ID:   906,
				},
			}
			source := `
			sequence main {
				stage s1 {
					f"count={count_ch}" -> msg_ch
				}
			}
			inline stage {
			    inline main
			}`
			parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
			_, diagnostics := text.Analyze(ctx, parsedText, NewRoot(nil, res...))
			Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())
		})

		DescribeTable("Should initialize a variable node with its literal value",
			func(ctx SpecContext, decl string, expected any) {
				// A never-reassigned variable lowers to no node; reassign with
				// the same literal so the register exists.
				lit := strings.SplitN(decl, ":= ", 2)[1]
				source := "sequence main {\n" + decl + "\na = " + lit + "\n}" + runMain
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				inter, diagnostics := text.Analyze(
					ctx,
					parsedText,
					NewRoot(nil, varResolver...),
				)
				Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())
				vars := variableNodes(inter)
				Expect(vars).To(HaveLen(1))
				Expect(vars[0].Inputs[0].Value).To(Equal(expected))
			},
			Entry("i8", `a i8 := -5`, int8(-5)),
			Entry("i16", `a i16 := -5`, int16(-5)),
			Entry("i32", `a i32 := -5`, int32(-5)),
			Entry("i64", `a i64 := -5`, int64(-5)),
			Entry("f32", `a f32 := -2.5`, float32(-2.5)),
			Entry("f64", `a f64 := -2.5`, float64(-2.5)),
			Entry("i8 type minimum", `a i8 := -128`, int8(-128)),
		)

		It("Should reject a write to a channel-read variable", func(ctx SpecContext) {
			source := `
			sequence main {
				r := count_ch + 1
				count_ch -> r
			}
			inline stage {
			    inline main
			}`
			parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
			_, diagnostics := text.Analyze(
				ctx,
				parsedText,
				NewRoot(nil, varResolver...),
			)
			Expect(diagnostics.Ok()).To(BeFalse(), diagnostics.String())
			Expect(diagnostics.String()).To(ContainSubstring(
				"cannot write to channel-read variable r",
			))
		})

		It(
			"Should lower a literal reassignment to a feeder into the variable node",
			func(ctx SpecContext) {
				source := `
			sequence main {
				msg := "hello"
				msg = "world"
			}
			inline stage {
			    inline main
			}`
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				inter, diagnostics := text.Analyze(
					ctx,
					parsedText,
					NewRoot(nil, varResolver...),
				)
				Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())
				var msg *ir.Node
				for _, n := range variableNodes(inter) {
					if n.Inputs[0].Value == "hello" {
						msg = &n
					}
				}
				Expect(
					msg,
				).ToNot(BeNil(), "expected msg's register initialized with its literal")
				fed := false
				for _, e := range inter.Edges {
					if e.Target.Node == msg.Key {
						fed = true
					}
				}
				Expect(
					fed,
				).To(BeTrue(), "expected the reassignment to feed the variable node")
			},
		)

		It(
			"Should fold a re-expressed variable's derivations into one dispatcher",
			func(ctx SpecContext) {
				source := `
			sequence main {
				r := count_ch + 1
				r = count_ch + 2
			}
			inline stage {
			    inline main
			}`
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				inter, diagnostics := text.Analyze(
					ctx,
					parsedText,
					NewRoot(nil, varResolver...),
				)
				Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())
				vars := variableNodes(inter)
				// r's deref and its sel register.
				Expect(vars).To(HaveLen(2))
				var deref, bind ir.Node
				for _, n := range vars {
					if _, ok := n.Inputs.Get("sel"); ok {
						deref = n
					} else {
						bind = n
					}
				}
				Expect(deref.Inputs[0].Name).To(Equal("value"))
				Expect(bind.Inputs[0].Value).To(Equal(uint32(0)),
					"the sel register holds the declared derivation's index")
				var disp ir.Node
				for _, n := range inter.Nodes {
					if strings.HasPrefix(n.Type, ir.DispatcherSyntheticPrefix) {
						disp = n
					}
				}
				Expect(disp.Key).ToNot(BeEmpty(), "expected a dispatcher node")
				fn := MustBeOk(inter.Functions.Find(disp.Type))
				branches := strings.Split(fn.Body.Raw, ",")
				Expect(
					branches,
				).To(HaveLen(2), "the dispatcher must fold both derivations")
				for _, key := range branches {
					MustBeOk(inter.Functions.Find(key))
				}
				Expect(inter.Functions).To(HaveLen(3),
					"two branch synths and the dispatcher, no duplicates")
				Expect(hasEdge(inter, bind.Key, disp.Key)).To(BeTrue(),
					"the sel register must drive the dispatcher")
				Expect(hasEdge(inter, disp.Key, deref.Key)).To(BeTrue(),
					"the dispatcher must feed the deref")
				Expect(hasEdge(inter, bind.Key, deref.Key)).To(BeTrue(),
					"the sel register must mark the deref's re-points")
				feeders := 0
				trigFed := false
				for _, e := range inter.Edges {
					if e.Target.Node == deref.Key && e.Source.Node != bind.Key {
						feeders++
					}
					if e.Target.Node == disp.Key && e.Target.Param == "$t0" {
						trigFed = true
					}
				}
				Expect(
					feeders,
				).To(Equal(1), "the dispatcher is the deref's only feeder")
				Expect(trigFed).To(BeTrue(), "count_ch must trigger the dispatcher")
			},
		)

		It(
			"initializes the literal register and leaves the derivation reader edge-fed",
			func(ctx SpecContext) {
				source := `
			sequence main {
				k := 5
				r := count_ch + 1
				k = 6
				r = count_ch + 2
			}
			inline stage {
			    inline main
			}`
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				inter, diagnostics := text.Analyze(
					ctx,
					parsedText,
					NewRoot(nil, varResolver...),
				)
				Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())
				// k's register, r's derivation reader, and r's sel register. k needs
				// a reassignment to lower to a register at all.
				vars := variableNodes(inter)
				Expect(vars).To(HaveLen(3))
				literalValues, valueless := 0, 0
				for _, n := range vars {
					switch n.Inputs[0].Value {
					case int64(5):
						literalValues++
					case nil:
						valueless++
					}
				}
				Expect(
					literalValues,
				).To(Equal(1), "only k's register carries a literal value")
				Expect(
					valueless,
				).To(Equal(1), "r's derivation reader is edge-fed, carrying no value")
			},
		)

		It(
			"Should register both channels as rebind candidates on the alias read",
			func(ctx SpecContext) {
				source := `
			sequence main {
				a := count_ch
				a = out_ch
				a -> sink_ch
			}
			inline stage {
			    inline main
			}`
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				inter, diagnostics := text.Analyze(
					ctx,
					parsedText,
					NewRoot(nil, varResolver...),
				)
				Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())
				// Every channel the alias can point at is opened up front; the bind
				// register selects between them at runtime.
				var readNode ir.Node
				for _, n := range inter.Nodes {
					if _, ok := n.Channels.Read[901]; ok {
						readNode = n
					}
				}
				Expect(readNode.Key).ToNot(BeEmpty(),
					"the alias read must register the declared channel")
				Expect(readNode.Channels.Read).To(HaveKey(uint32(902)),
					"the rebound channel must be a read candidate too")
				bound := false
				for _, n := range variableNodes(inter) {
					if n.Inputs[0].Value == uint32(901) {
						bound = true
					}
				}
				Expect(bound).To(BeTrue(),
					"the bind register holds the declared channel key")
			},
		)

		It(
			"Should type an integer literal by the channel alias it writes to",
			func(ctx SpecContext) {
				source := `
			sequence s {
				vlv := flag_ch
				1 -> vlv
			}
			count_ch == 1 => s`
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				inter, diagnostics := text.Analyze(
					ctx,
					parsedText,
					NewRoot(nil, varResolver...),
				)
				Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())
				constant := findNodeByType(inter.Nodes, "constant")
				Expect(constant.Outputs[0].Type).To(Equal(types.U8()))
				Expect(constant.Inputs[0].Value).To(Equal(uint8(1)))
				write := findNodeByType(inter.Nodes, "write")
				Expect(write.Channels.Write).To(HaveKeyWithValue(uint32(903), "vlv"))
			},
		)

		It(
			"Should reject rebinding an alias to a nonexistent channel",
			func(ctx SpecContext) {
				source := `
			sequence main {
				a := count_ch
				a = missing_ch
			}
			inline stage {
			    inline main
			}`
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				_, diagnostics := text.Analyze(
					ctx,
					parsedText,
					NewRoot(nil, varResolver...),
				)
				Expect(diagnostics.Ok()).To(BeFalse(), diagnostics.String())
				Expect(diagnostics.String()).To(ContainSubstring(
					"use '<value> -> a' to write to 'a'",
				))
			},
		)

		It(
			"Should reject rebinding an alias to a non-channel value",
			func(ctx SpecContext) {
				source := `
			sequence main {
				a := count_ch
				k := 5
				a = k
			}
			inline stage {
			    inline main
			}`
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				_, diagnostics := text.Analyze(
					ctx,
					parsedText,
					NewRoot(nil, varResolver...),
				)
				Expect(diagnostics.Ok()).To(BeFalse(), diagnostics.String())
				Expect(diagnostics.String()).To(ContainSubstring(
					"use '<value> -> a' to write to 'a'",
				))
			},
		)

		It(
			"Should reject rebinding an alias to a channel of a different type",
			func(ctx SpecContext) {
				source := `
			sequence main {
				a := count_ch
				a = flag_ch
			}
			inline stage {
			    inline main
			}`
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				_, diagnostics := text.Analyze(
					ctx,
					parsedText,
					NewRoot(nil, varResolver...),
				)
				Expect(diagnostics.Ok()).To(BeFalse(), diagnostics.String())
				Expect(
					diagnostics.String(),
				).To(ContainSubstring("type mismatch: cannot rebind 'a'"))
			},
		)

		It(
			"Should reject reassigning a variable at the top level",
			func(ctx SpecContext) {
				source := `
			a := count_ch
			a = out_ch`
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				_, diagnostics := text.Analyze(
					ctx,
					parsedText,
					NewRoot(nil, varResolver...),
				)
				Expect(diagnostics.Ok()).To(BeFalse(), diagnostics.String())
				Expect(diagnostics.String()).To(ContainSubstring(
					"cannot reassign top-level variable 'a'",
				))
			},
		)

		It(
			"Should write through a top-level alias from a function",
			func(ctx SpecContext) {
				source := `
			a := out_ch
			func f() i64 {
				a = 1
				a = count_ch
				return 1
			}
			count_ch -> f()`
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				inter, diagnostics := text.Analyze(
					ctx,
					parsedText,
					NewRoot(nil, varResolver...),
				)
				Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())
				f := MustBeOk(inter.Functions.Find("f"))
				Expect(f.Channels.Write).To(HaveKey(uint32(902)))
				Expect(f.Channels.Read).To(HaveKey(uint32(901)))
			},
		)

		It("Should reject assigning a channel at the top level", func(ctx SpecContext) {
			parsedText := MustSucceed(text.Parse(text.Text{Raw: "count_ch = 1"}))
			_, diagnostics := text.Analyze(
				ctx,
				parsedText,
				NewRoot(nil, varResolver...),
			)
			Expect(diagnostics.String()).To(ContainSubstring(
				"use '<value> -> count_ch' to write to 'count_ch'",
			))
		})

		It("Should reject compound reassignment of a variable", func(ctx SpecContext) {
			source := `
			sequence main {
				c i64 := 0
				c += 1
			}
			inline stage {
			    inline main
			}`
			parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
			_, diagnostics := text.Analyze(
				ctx,
				parsedText,
				NewRoot(nil, varResolver...),
			)
			Expect(diagnostics.Ok()).To(BeFalse(), diagnostics.String())
			Expect(diagnostics.String()).To(ContainSubstring(
				"compound assignment to a variable is not supported",
			))
		})

		It(
			"Should reject redeclaring a variable in the same scope",
			func(ctx SpecContext) {
				source := `
			sequence main {
				c i64 := 0
				c i64 := 1
			}
			inline stage {
			    inline main
			}`
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				_, diagnostics := text.Analyze(
					ctx,
					parsedText,
					NewRoot(nil, varResolver...),
				)
				Expect(diagnostics.Ok()).To(BeFalse(), diagnostics.String())
				Expect(diagnostics.String()).To(ContainSubstring(
					"name c conflicts with existing variable",
				))
			},
		)

		It(
			"Should reject reassigning a variable with an incompatible value type",
			func(ctx SpecContext) {
				source := `
			sequence main {
				c i64 := 0
				c = "hello"
			}
			inline stage {
			    inline main
			}`
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				_, diagnostics := text.Analyze(
					ctx,
					parsedText,
					NewRoot(nil, varResolver...),
				)
				Expect(diagnostics.Ok()).To(BeFalse(), diagnostics.String())
				Expect(diagnostics.String()).To(ContainSubstring(
					"cannot assign str to 'c' (type i64)",
				))
			},
		)

		It(
			"Should reject reading a variable outside its declaring scope",
			func(ctx SpecContext) {
				source := `
			sequence main {
				stage s1 {
					x i64 := 0
				}
				stage s2 {
					x -> out_ch
				}
			}
			inline stage {
			    inline main
			}`
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				_, diagnostics := text.Analyze(
					ctx,
					parsedText,
					NewRoot(nil, varResolver...),
				)
				Expect(diagnostics.Ok()).To(BeFalse(), diagnostics.String())
				Expect(diagnostics.String()).To(ContainSubstring("undefined symbol: x"))
			},
		)

		It(
			"Should reject a qualified read whose head is a variable",
			func(ctx SpecContext) {
				source := `
			func f() f64 {
				a := 1.0
				b := 2.0
				return a.b
			}`
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				_, diagnostics := text.Analyze(ctx, parsedText, NewRoot(nil))
				Expect(diagnostics.Ok()).To(BeFalse(), diagnostics.String())
				Expect(diagnostics.String()).To(ContainSubstring("a.b does not exist"))
			},
		)

		It(
			"Should reject assigning a channel read/write to a stateful variable",
			func(ctx SpecContext) {
				source := `
			sequence main {
				c i64 $= count_ch
			}
			inline stage {
			    inline main
			}`
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				_, diagnostics := text.Analyze(
					ctx,
					parsedText,
					NewRoot(nil, varResolver...),
				)
				Expect(diagnostics.Ok()).To(BeFalse(), diagnostics.String())
				Expect(diagnostics.String()).To(ContainSubstring(
					"channels and channel-read expressions cannot be assigned to stateful variables",
				))
			},
		)

		It(
			"Should reject assigning a reactive expression to a stateful variable",
			func(ctx SpecContext) {
				source := `
			sequence main {
				c i64 $= count_ch + 1
			}
			inline stage {
			    inline main
			}`
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				_, diagnostics := text.Analyze(
					ctx,
					parsedText,
					NewRoot(nil, varResolver...),
				)
				Expect(diagnostics.Ok()).To(BeFalse(), diagnostics.String())
				Expect(diagnostics.String()).To(ContainSubstring(
					"channels and channel-read expressions cannot be assigned to stateful variables",
				))
			},
		)

		It(
			"Should reject a stateful initializer whose later-declared callee reads a channel",
			func(ctx SpecContext) {
				source := `
			sequence main {
				c i64 $= readRaw()
			}
			func readRaw() {} i64 {
				return count_ch
			}
			inline stage {
			    inline main
			}`
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				_, diagnostics := text.Analyze(
					ctx,
					parsedText,
					NewRoot(nil, varResolver...),
				)
				Expect(diagnostics.Ok()).To(BeFalse(), diagnostics.String())
				Expect(diagnostics.String()).To(ContainSubstring(
					"channels and channel-read expressions cannot be assigned to stateful variables",
				))
			},
		)

		It(
			"Should accept a stateful initializer that reads a top-level variable",
			func(ctx SpecContext) {
				source := `
			x := 2 + 3
			sequence main {
				y i64 $= x + 1
				stage s1 {
					y -> out_ch
				}
			}
			inline stage {
			    inline main
			}`
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				_, diagnostics := text.Analyze(
					ctx,
					parsedText,
					NewRoot(nil, varResolver...),
				)
				Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())
			},
		)

		It(
			"Should lower a computed stateful initializer as an entry node into f0",
			func(ctx SpecContext) {
				source := `
			sequence main {
				c i64 $= 2 + 3
				stage s1 {
					c -> out_ch
				}
			}
			flag_ch => main`
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				inter, diagnostics := text.Analyze(
					ctx,
					parsedText,
					NewRoot(nil, varResolver...),
				)
				Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())
				register := findNodeByType(inter.Nodes, "stateful_variable")
				Expect(register.Inputs).To(HaveLen(1), "the initializer feeds f0")
				var init ir.Node
				for _, e := range inter.Edges {
					if e.Target.Node == register.Key && e.Target.Param == "f0" {
						init = findNodeByKey(inter.Nodes, e.Source.Node)
					}
				}
				Expect(init.Type).To(HavePrefix("expression_"))
				Expect(init.IsOnceNode(inter.Nodes, inter.Edges)).To(BeTrue(),
					"a stateful initializer fires on the first entry only")
				Expect(scopeNodeRefs(inter.Root)).ToNot(ContainElement(init.Key))
				refs := scopeNodeRefs(findTopLevelScope(inter, "main"))
				Expect(refs).To(Equal([]string{init.Key, register.Key}))
			},
		)

		It(
			"Should reject initializing a ':=' variable from a stateful variable",
			func(ctx SpecContext) {
				source := `
			sequence main {
				s i64 $= 0
				y := s
			}
			inline stage {
			    inline main
			}`
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				_, diagnostics := text.Analyze(
					ctx,
					parsedText,
					NewRoot(nil, varResolver...),
				)
				Expect(diagnostics.Ok()).To(BeFalse(), diagnostics.String())
				Expect(diagnostics.String()).To(ContainSubstring(
					"stateful variables cannot be assigned to ':=' variables",
				))
			},
		)

		It(
			"Should assign distinct keys to variables in sibling sequences",
			func(ctx SpecContext) {
				source := `
			sequence a {
				x i64 := 0
				stage s1 {
					count_ch -> x
				}
			}
			sequence b {
				y i64 := 0
				stage s1 {
					count_ch -> y
				}
			}
			inline stage {
			    inline a
			    inline b
			}`
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				inter, diagnostics := text.Analyze(
					ctx,
					parsedText,
					NewRoot(nil, varResolver...),
				)
				Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())
				vars := variableNodes(inter)
				Expect(vars).To(HaveLen(2))
				Expect(vars[0].Key).ToNot(Equal(vars[1].Key))
			},
		)

		It(
			"Should compile a variable read inside a transition condition",
			func(ctx SpecContext) {
				source := `
			sequence main {
				counter i64 := 0
				stage s1 {
					count_ch -> counter
					counter > 5 => s2
				}
				stage s2 {
				}
			}
			inline stage {
			    inline main
			}`
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				inter, diagnostics := text.Analyze(
					ctx,
					parsedText,
					NewRoot(nil, varResolver...),
				)
				Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())
				prog := MustSucceed(compiler.Compile(ctx, inter))
				Expect(prog.WASM).ToNot(BeEmpty())
			},
		)

		It(
			"Should lower a stage-local variable to a node wired between channel reads and writes",
			func(ctx SpecContext) {
				source := `
			sequence main {
				stage s1 {
					counter i64 := 0
					count_ch -> counter
					counter -> out_ch
				}
			}
			inline stage {
			    inline main
			}`
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				inter, diagnostics := text.Analyze(
					ctx,
					parsedText,
					NewRoot(nil, varResolver...),
				)
				Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())
				vars := variableNodes(inter)
				Expect(vars).To(HaveLen(1))
				counter := vars[0]
				Expect(counter.Inputs[0].Value).To(Equal(int64(0)))
				onKey := nodeReading(inter, 901)
				writeKey := nodeWriting(inter, 902)
				Expect(onKey).ToNot(BeEmpty(), "expected an on-node reading count_ch")
				Expect(
					writeKey,
				).ToNot(BeEmpty(), "expected a write-node writing out_ch")
				Expect(hasEdge(inter, onKey, counter.Key)).To(BeTrue(),
					"the channel read must feed the variable node")
				Expect(hasEdge(inter, counter.Key, writeKey)).To(BeTrue(),
					"the variable node must feed the channel write")
			},
		)

		It(
			"Should assign distinct keys to stage-local variables in sibling stages",
			func(ctx SpecContext) {
				source := `
			sequence main {
				stage s1 {
					x i64 := 0
					count_ch -> x
				}
				stage s2 {
					y i64 := 0
					count_ch -> y
				}
			}
			inline stage {
			    inline main
			}`
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				inter, diagnostics := text.Analyze(
					ctx,
					parsedText,
					NewRoot(nil, varResolver...),
				)
				Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())
				vars := variableNodes(inter)
				Expect(vars).To(HaveLen(2))
				Expect(vars[0].Key).ToNot(Equal(vars[1].Key))
			},
		)
	})

	Describe("Parse", func() {
		It("Should correctly parse a text-based arc program", func() {
			source := `
			func add() {a i64, b i64} i64 {
			    return a + b
			}

			func adder() {a i64, b i64} i64 {
			    return add(a, b)
			}

			func print() {}

			adder() -> print()`
			parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
			Expect(parsedText.AST).ToNot(BeNil())
		})
	})

	Describe("Analyze", func() {
		It("Should correctly analyze a text-based arc program", func(ctx SpecContext) {
			resolver := []symbol.Symbol{
				{
					Name: "in",
					Kind: symbol.KindChannel,
					Type: types.Chan(types.I64()),
					ID:   100,
				},
			}
			source := `
			func add() {a i64, b i64} i64 {
			    return a + b
			}

			func adder() {a i64} i64 {
			    return a
			}

			func print() {}

			in -> adder() -> print()`
			parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
			Expect(parsedText.AST).ToNot(BeNil())
			inter, diagnostics := text.Analyze(
				ctx,
				parsedText,
				NewRoot(nil, resolver...),
			)
			Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())
			Expect(inter.Functions).To(HaveLen(3))
			Expect(inter.Nodes).To(HaveLen(3))
			Expect(inter.Edges).To(HaveLen(2))

			f := inter.Functions[0]
			Expect(f.Key).To(Equal("add"))
			Expect(f.Inputs).To(HaveLen(2))
			Expect(f.Inputs[0].Type).To(Equal(types.I64()))
			Expect(f.Inputs[1].Type).To(Equal(types.I64()))

			s := inter.Functions[1]
			Expect(s.Key).To(Equal("adder"))
			Expect(s.Inputs).To(HaveLen(1))
			Expect(s.Inputs[0].Type).To(Equal(types.I64()))

			n1 := findNodeByKey(inter.Nodes, "adder_0")
			Expect(n1.Type).To(Equal("adder"))
			Expect(n1.Inputs).To(HaveLen(1))
			Expect(n1.Inputs[0].Name).To(Equal("a"))
			Expect(n1.Channels.Read).ToNot(BeNil())
			Expect(n1.Channels.Read).To(BeEmpty())
			Expect(n1.Channels.Write).ToNot(BeNil())
			Expect(n1.Channels.Write).To(BeEmpty())
		})

		Context("Channel Flow Analysis", func() {
			It("Should analyze flow with channel identifier", func(ctx SpecContext) {
				resolver := []symbol.Symbol{
					{
						Name: "sensor",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.I32()),
						ID:   10042,
					},
				}
				source := `
				func print() {}

				sensor -> print()`
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				inter, diagnostics := text.Analyze(
					ctx,
					parsedText,
					NewRoot(nil, resolver...),
				)
				Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())

				Expect(inter.Nodes).To(HaveLen(2))
				Expect(inter.Edges).To(HaveLen(1))

				channelNode := findNodeByKey(inter.Nodes, "on_sensor_0")
				Expect(channelNode.Type).To(Equal("on"))
				Expect(channelNode.Inputs).To(HaveLen(1))
				Expect(channelNode.Inputs[0].Name).To(Equal("channel"))
				Expect(channelNode.Inputs[0].Type).To(Equal(types.Chan(types.I32())))
				Expect(channelNode.Channels.Read).To(HaveKey(uint32(10042)))

				printNode := findNodeByKey(inter.Nodes, "print_0")
				Expect(printNode.Type).To(Equal("print"))

				edge := inter.Edges[0]
				Expect(edge.Source.Node).To(Equal("on_sensor_0"))
				Expect(edge.Target.Node).To(Equal(printNode.Key))
			})

			It("Should report error for unresolved channel", func(ctx SpecContext) {
				source := `
				func print() {}

				unknown_channel -> print()`
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				_, diagnostics := text.Analyze(ctx, parsedText, NewRoot(nil))
				Expect(diagnostics.Ok()).To(BeFalse())
				Expect(diagnostics.String()).To(ContainSubstring("unknown_channel"))
			})
		})

		Context("Expression Flow Analysis", func() {
			It("Should analyze flow with expression nodes", func(ctx SpecContext) {
				source := `
				func add() {a i64, b i64} i64 {
				    return a + b
				}

				func print() {}

				(add(1, 2)) -> print()`
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				inter, diagnostics := text.Analyze(ctx, parsedText, NewRoot(nil))
				Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())

				Expect(inter.Nodes).To(HaveLen(2))
				Expect(inter.Edges).To(HaveLen(1))

				exprNode := inter.Nodes[0]
				Expect(exprNode.Key).ToNot(BeEmpty())
				Expect(exprNode.Type).ToNot(BeEmpty())

				printNode := findNodeByKey(inter.Nodes, "print_0")
				Expect(printNode.Type).To(Equal("print"))

				edge := inter.Edges[0]
				Expect(edge.Target.Node).To(Equal(printNode.Key))
			})

			DescribeTable(
				"Literal constant generation",
				func(ctx SpecContext, source string, chans []symbol.Symbol, expectConstant bool, expectedType types.Type) {
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					root := symbol.NewRoot(nil, stl.NewSymbols())
					for i := range chans {
						s := chans[i]
						root.Parent.AddChild(&s)
					}
					inter, diagnostics := text.Analyze(ctx, parsedText, root)
					Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())

					constantCount := countNodesByType(inter.Nodes, "constant")
					if expectConstant {
						Expect(
							constantCount,
						).To(Equal(1), "expected exactly one constant node")
						constantNode := findNodeByType(inter.Nodes, "constant")
						Expect(constantNode.Inputs).To(HaveLen(1))
						Expect(constantNode.Inputs[0].Name).To(Equal("value"))
						Expect(constantNode.Inputs[0].Type).To(Equal(expectedType))
					} else {
						Expect(
							constantCount,
						).To(Equal(0), "expected no constant nodes for complex expressions")
					}
				},
				Entry("integer literal",
					`1 -> output`,
					[]symbol.Symbol{
						{
							Name: "output",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.F32()),
							ID:   10001,
						},
					},
					true, types.F32(),
				),
				Entry("float literal",
					`3.14 -> output`,
					[]symbol.Symbol{
						{
							Name: "output",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.F64()),
							ID:   10002,
						},
					},
					true, types.F64(),
				),
				Entry("string literal",
					`"hello" -> output`,
					[]symbol.Symbol{
						{
							Name: "output",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.String()),
							ID:   10004,
						},
					},
					true, types.String(),
				),
				Entry("multi-line string literal",
					"`hello\nworld` -> output",
					[]symbol.Symbol{
						{
							Name: "output",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.String()),
							ID:   10005,
						},
					},
					true, types.String(),
				),
				Entry("raw string literal",
					`r"C:\path" -> output`,
					[]symbol.Symbol{
						{
							Name: "output",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.String()),
							ID:   10006,
						},
					},
					true, types.String(),
				),
				Entry("raw multi-line string literal",
					"r`line1\\n\nline2` -> output",
					[]symbol.Symbol{
						{
							Name: "output",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.String()),
							ID:   10007,
						},
					},
					true, types.String(),
				),
				Entry("complex expression (should not generate constant)",
					`1 + 2 -> output`,
					[]symbol.Symbol{
						{
							Name: "output",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.I64()),
							ID:   10003,
						},
					},
					false, types.Type{}, // Type ignored when expectConstant is false
				),
			)

			It(
				"Should reject a negative constant that is out of range for its target",
				func(ctx SpecContext) {
					parsedText := MustSucceed(
						text.Parse(text.Text{Raw: `-5 -> output`}),
					)
					root := symbol.NewRoot(nil, stl.NewSymbols())
					root.Parent.AddChild(&symbol.Symbol{
						Name: "output",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.U8()),
						ID:   10098,
					})
					_, diagnostics := text.Analyze(ctx, parsedText, root)
					Expect(diagnostics.Ok()).To(BeFalse(), diagnostics.String())
					Expect(
						diagnostics.String(),
					).To(ContainSubstring("constant overflow: -5 overflows u8"))
				},
			)
		})

		Context("Input Values", func() {
			It("Should extract named input values", func(ctx SpecContext) {
				source := `
				func processor(threshold i64, scale f64) i64 {
				    return threshold
				}

				func print() {}

				processor(threshold=100, scale=2.5) -> print()`
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				inter, diagnostics := text.Analyze(ctx, parsedText, NewRoot(nil))
				Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())

				Expect(inter.Nodes).To(HaveLen(2))
				node := findNodeByKey(inter.Nodes, "processor_0")
				Expect(node.Type).To(Equal("processor"))
				Expect(node.Inputs).To(HaveLen(2))
				Expect(node.Inputs[0].Name).To(Equal("threshold"))
				Expect(node.Inputs[0].Type).To(Equal(types.I64()))
				Expect(node.Inputs[0].Value).To(Equal(int64(100)))
				Expect(node.Inputs[1].Name).To(Equal("scale"))
				Expect(node.Inputs[1].Type).To(Equal(types.F64()))
				Expect(node.Inputs[1].Value).To(Equal(2.5))
			})

			It(
				"Should handle simple input with multiple values",
				func(ctx SpecContext) {
					source := `
				func calculator(a i64, b i64, c i64) i64 {
				    return a + b + c
				}

				func print() {}

				calculator(a=10, b=20, c=30) -> print()`
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					inter, diagnostics := text.Analyze(ctx, parsedText, NewRoot(nil))
					Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())

					node := findNodeByKey(inter.Nodes, "calculator_0")
					Expect(node.Type).To(Equal("calculator"))
					Expect(node.Inputs).To(HaveLen(3))

					inputValues := map[string]int64{
						"a": 10, "b": 20, "c": 30,
					}
					for i, cfg := range node.Inputs {
						Expect(cfg.Type).To(Equal(types.I64()))
						Expect(
							cfg.Value,
						).To(Equal(inputValues[cfg.Name]), "input[%d] '%s' value mismatch", i, cfg.Name)
					}
				},
			)

			It("Should handle negated integer input value", func(ctx SpecContext) {
				source := `
				func processor(
					threshold i64
				) i64 {
					return threshold
				}

				func print() {
				}

				processor(threshold=-100) -> print()
				`
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				inter, diagnostics := text.Analyze(ctx, parsedText, NewRoot(nil))
				Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())

				node := findNodeByKey(inter.Nodes, "processor_0")
				Expect(node.Inputs).To(HaveLen(1))
				Expect(node.Inputs[0].Name).To(Equal("threshold"))
				Expect(node.Inputs[0].Value).To(Equal(int64(-100)))
			})

			It(
				"Should handle a type-minimum input value whose magnitude overflows the target",
				func(ctx SpecContext) {
					source := `
				func processor(
					threshold i8
				) i8 {
					return threshold
				}

				func print() {
				}

				processor(threshold=-128) -> print()
				`
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					inter, diagnostics := text.Analyze(ctx, parsedText, NewRoot(nil))
					Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())

					node := findNodeByKey(inter.Nodes, "processor_0")
					Expect(node.Inputs).To(HaveLen(1))
					Expect(node.Inputs[0].Name).To(Equal("threshold"))
					Expect(node.Inputs[0].Value).To(Equal(int8(-128)))
				},
			)

			It("Should handle negated float input value", func(ctx SpecContext) {
				source := `
				func scaler(
					factor f64
				) f64 {
					return factor
				}

				func print() {
				}

				scaler(factor=-2.5) -> print()
				`
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				inter, diagnostics := text.Analyze(ctx, parsedText, NewRoot(nil))
				Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())

				node := findNodeByKey(inter.Nodes, "scaler_0")
				Expect(node.Inputs).To(HaveLen(1))
				Expect(node.Inputs[0].Name).To(Equal("factor"))
				Expect(node.Inputs[0].Value).To(Equal(-2.5))
			})

			It("Should handle negated time unit input value", func(ctx SpecContext) {
				source := `
				time_trigger -> delay(span=-3h) -> wait_out
				`
				resolver := []symbol.Symbol{
					{
						Name: "time_trigger",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.U8()),
						ID:   10042,
					},
					{
						Name: "wait_out",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.U8()),
						ID:   10043,
					},
					{
						Name: "delay",
						Kind: symbol.KindFunction,
						Exec: symbol.ExecFlow,
						Type: types.Function(types.FunctionProperties{
							Outputs: types.Params{
								{Name: ir.DefaultOutputParam, Type: types.U8()},
							},
							Inputs: types.Params{
								{Name: "span", Type: types.TimeSpan()},
							},
						}),
						Trigger: symbol.TriggerOnly,
					},
				}
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				inter, diagnostics := text.Analyze(
					ctx,
					parsedText,
					NewRoot(nil, resolver...),
				)
				Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())

				delayNode := findNodeByType(inter.Nodes, "delay")
				Expect(delayNode).ToNot(BeNil())
				Expect(delayNode.Inputs).To(HaveLen(1))
				Expect(delayNode.Inputs[0].Name).To(Equal("span"))
				threeHoursNanos := int64(3*60*60) * int64(telem.Second)
				Expect(
					delayNode.Inputs[0].Value,
				).To(Equal(telem.TimeSpan(-threeHoursNanos)))
			})

			It(
				"Should resolve channel name to channel ID in input parameter",
				func(ctx SpecContext) {
					resolver := []symbol.Symbol{
						{
							Name: "temp_sensor",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.F64()),
							ID:   10042,
						},
					}
					source := `
				func reader(channel chan f64) f64 {
				    return channel
				}

				func display() {value f64} {}

				reader(channel=temp_sensor) -> display()`
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					inter, diagnostics := text.Analyze(
						ctx,
						parsedText,
						NewRoot(nil, resolver...),
					)
					Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())

					readerNode := findNodeByKey(inter.Nodes, "reader_0")
					Expect(readerNode.Inputs).To(HaveLen(1))
					Expect(readerNode.Inputs[0].Name).To(Equal("channel"))
					Expect(readerNode.Inputs[0].Type).To(Equal(types.Chan(types.F64())))
					Expect(readerNode.Inputs[0].Value).To(Equal(uint32(10042)))
					Expect(readerNode.Channels.Read).To(HaveKey(uint32(10042)))
				},
			)

			It(
				"Should resolve a positional channel input to its channel key",
				func(ctx SpecContext) {
					resolver := []symbol.Symbol{
						{
							Name: "temp_sensor",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.F64()),
							ID:   10042,
						},
					}
					source := `
				func reader(channel chan f64) f64 {
				    return channel
				}

				func display() {value f64} {}

				reader(temp_sensor) -> display()`
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					inter, diagnostics := text.Analyze(
						ctx,
						parsedText,
						NewRoot(nil, resolver...),
					)
					Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())

					readerNode := findNodeByKey(inter.Nodes, "reader_0")
					Expect(readerNode.Inputs[0].Value).To(Equal(uint32(10042)))
					Expect(readerNode.Channels.Read).To(Equal(
						map[uint32]string{10042: "temp_sensor"},
					))
				},
			)

			It(
				"Should produce diagnostic error when channel input type mismatches",
				func(ctx SpecContext) {
					resolver := []symbol.Symbol{
						{
							Name: "temp_sensor",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.I32()),
							ID:   10043,
						},
					}
					source := `
				func reader(channel chan f64) f64 {
				    return channel
				}

				func display() {value f64} {}

				reader(channel=temp_sensor) -> display()`
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					_, diagnostics := text.Analyze(
						ctx,
						parsedText,
						NewRoot(nil, resolver...),
					)
					Expect(diagnostics.Ok()).To(BeFalse())
					diagStr := diagnostics.String()
					Expect(diagStr).To(ContainSubstring("type mismatch"))
					Expect(diagStr).To(ContainSubstring("channel"))
					Expect(diagStr).To(ContainSubstring("expected f64"))
					Expect(diagStr).To(ContainSubstring("got i32"))
				},
			)

			It(
				"Should produce diagnostic error when channel name is not found in resolver",
				func(ctx SpecContext) {
					resolver := []symbol.Symbol{}
					source := `
				func reader(channel chan f64) f64 {
				    return channel
				}

				func display() {value f64} {}

				reader(channel=unknown_sensor) -> display()`
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					_, diagnostics := text.Analyze(
						ctx,
						parsedText,
						NewRoot(nil, resolver...),
					)
					Expect(diagnostics.Ok()).To(BeFalse())
					diagStr := diagnostics.String()
					Expect(diagStr).To(ContainSubstring("undefined symbol"))
					Expect(diagStr).To(ContainSubstring("unknown_sensor"))
				},
			)

			It(
				"Should reject read channel for input param requiring write channel",
				func(ctx SpecContext) {
					resolver := []symbol.Symbol{
						{
							Name: "read_sensor",
							Kind: symbol.KindChannel,
							Type: types.ReadChan(types.F64()),
							ID:   10056,
						},
					}
					source := `
				func source() u8 {
				    return 1
				}

				source() -> set_authority(value=200, channel=read_sensor)`
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					_, diagnostics := text.Analyze(
						ctx,
						parsedText,
						NewRoot(nil, resolver...),
					)
					Expect(diagnostics.Ok()).To(BeFalse())
				},
			)

			It(
				"Should reject read channel for qualified control.set_authority input param",
				func(ctx SpecContext) {
					resolver := []symbol.Symbol{
						{
							Name: "read_sensor",
							Kind: symbol.KindChannel,
							Type: types.ReadChan(types.F64()),
							ID:   10056,
						},
					}
					source := `
				func source() u8 {
					return 1
				}

				source() -> control.set_authority(value=200, channel=read_sensor)
				`
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					_, diagnostics := text.Analyze(
						ctx,
						parsedText,
						NewRoot(nil, resolver...),
					)
					Expect(diagnostics.Ok()).To(BeFalse())
				},
			)

			It(
				"Should emit deprecation warning for deprecated bare function name",
				func(ctx SpecContext) {
					resolver := []symbol.Symbol{
						{
							Name: "write_ch",
							Kind: symbol.KindChannel,
							Type: types.WriteChan(types.U8()),
							ID:   10060,
						},
					}
					source := `
				func source() u8 {
					return 1
				}

				source() -> set_authority(value=200, channel=write_ch)
				`
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					_, diags := text.Analyze(ctx, parsedText, NewRoot(nil, resolver...))
					Expect(diags.Ok()).To(BeTrue())
					Expect(testutil.Warnings(diags)).To(HaveLen(1))
					Expect(
						testutil.Warnings(diags)[0].Message,
					).To(ContainSubstring("deprecated"))
					Expect(
						testutil.Warnings(diags)[0].Message,
					).To(ContainSubstring("control.set_authority"))
				},
			)

			It(
				"Should not emit deprecation warning for qualified function name",
				func(ctx SpecContext) {
					resolver := []symbol.Symbol{
						{
							Name: "write_ch",
							Kind: symbol.KindChannel,
							Type: types.WriteChan(types.U8()),
							ID:   10060,
						},
					}
					source := `
				import control
				func source() u8 {
					return 1
				}

				source() -> control.set_authority(value=200, channel=write_ch)
				`
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					_, diags := text.Analyze(ctx, parsedText, NewRoot(nil, resolver...))
					Expect(diags.Ok()).To(BeTrue())
					Expect(testutil.Warnings(diags)).To(BeEmpty())
				},
			)

			It("Should emit deprecation warning for bare avg", func(ctx SpecContext) {
				resolver := []symbol.Symbol{
					{
						Name: "sensor",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F64()),
						ID:   100,
					},
					{
						Name: "output",
						Kind: symbol.KindChannel,
						Type: types.WriteChan(types.F64()),
						ID:   200,
					},
				}
				source := `sensor -> avg() -> output`
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				_, diags := text.Analyze(ctx, parsedText, NewRoot(nil, resolver...))
				Expect(diags.Ok()).To(BeTrue())
				Expect(testutil.Warnings(diags)).To(HaveLen(1))
				Expect(
					testutil.Warnings(diags)[0].Message,
				).To(ContainSubstring("deprecated"))
				Expect(
					testutil.Warnings(diags)[0].Message,
				).To(ContainSubstring("math.avg"))
			})

			It(
				"Should not emit deprecation warning for qualified math.avg",
				func(ctx SpecContext) {
					resolver := []symbol.Symbol{
						{
							Name: "sensor",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.F64()),
							ID:   100,
						},
						{
							Name: "output",
							Kind: symbol.KindChannel,
							Type: types.WriteChan(types.F64()),
							ID:   200,
						},
					}
					source := `import math
sensor -> math.avg() -> output`
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					_, diags := text.Analyze(ctx, parsedText, NewRoot(nil, resolver...))
					Expect(diags.Ok()).To(BeTrue())
					Expect(testutil.Warnings(diags)).To(BeEmpty())
				},
			)

			It(
				"Should not emit deprecation warning for bare select",
				func(ctx SpecContext) {
					resolver := []symbol.Symbol{
						{
							Name: "flag",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.Bool()),
							ID:   100,
						},
						{
							Name: "output",
							Kind: symbol.KindChannel,
							Type: types.WriteChan(types.U8()),
							ID:   200,
						},
					}
					source := `flag -> select() -> output`
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					_, diags := text.Analyze(ctx, parsedText, NewRoot(nil, resolver...))
					Expect(diags.Ok()).To(BeTrue())
					Expect(testutil.Warnings(diags)).To(BeEmpty())
				},
			)

			It("Should not resolve qualified selector.select", func(ctx SpecContext) {
				resolver := []symbol.Symbol{
					{
						Name: "flag",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.Bool()),
						ID:   100,
					},
					{
						Name: "output",
						Kind: symbol.KindChannel,
						Type: types.WriteChan(types.U8()),
						ID:   200,
					},
				}
				source := `flag -> selector.select() -> output`
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				_, diags := text.Analyze(ctx, parsedText, NewRoot(nil, resolver...))
				Expect(diags.Ok()).To(BeFalse())
			})

			It(
				"Should reject a flow node whose required input is never connected",
				func(ctx SpecContext) {
					resolver := []symbol.Symbol{
						{
							Name: "trigger",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.U8()),
							ID:   100,
						},
						{
							Name: "log",
							Kind: symbol.KindChannel,
							Type: types.WriteChan(types.String()),
							ID:   200,
						},
					}
					// The juxtaposition `(1 > 0) select()` never wires the comparison
					// into select's selector, leaving select's required bool input with
					// no source. Previously this compiled and panicked at runtime when
					// the node state tried to materialize a series from a nil value.
					source := `trigger -> (1 > 0) select() -> { true: "hello" + "!" -> log,}`
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					_, diags := text.Analyze(ctx, parsedText, NewRoot(nil, resolver...))
					Expect(diags.Ok()).To(BeFalse())
					Expect(
						diags.String(),
					).To(ContainSubstring("missing required argument"))
				},
			)

			It(
				"Should emit deprecation warning for bare stable_for",
				func(ctx SpecContext) {
					resolver := []symbol.Symbol{
						{
							Name: "sensor",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.U8()),
							ID:   100,
						},
						{
							Name: "output",
							Kind: symbol.KindChannel,
							Type: types.WriteChan(types.U8()),
							ID:   200,
						},
					}
					source := `sensor -> stable_for(duration=1s) -> output`
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					_, diags := text.Analyze(ctx, parsedText, NewRoot(nil, resolver...))
					Expect(diags.Ok()).To(BeTrue())
					Expect(testutil.Warnings(diags)).To(HaveLen(1))
					Expect(
						testutil.Warnings(diags)[0].Message,
					).To(ContainSubstring("deprecated"))
					Expect(
						testutil.Warnings(diags)[0].Message,
					).To(ContainSubstring("stable.for"))
				},
			)

			It(
				"Should not emit deprecation warning for qualified stable.for",
				func(ctx SpecContext) {
					resolver := []symbol.Symbol{
						{
							Name: "sensor",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.U8()),
							ID:   100,
						},
						{
							Name: "output",
							Kind: symbol.KindChannel,
							Type: types.WriteChan(types.U8()),
							ID:   200,
						},
					}
					source := `import stable
sensor -> stable.for(duration=1s) -> output`
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					_, diags := text.Analyze(ctx, parsedText, NewRoot(nil, resolver...))
					Expect(diags.Ok()).To(BeTrue())
					Expect(testutil.Warnings(diags)).To(BeEmpty())
				},
			)

			It(
				"Should reject a variable-length stable.for input",
				func(ctx SpecContext) {
					resolver := []symbol.Symbol{
						{
							Name: "sensor",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.String()),
							ID:   100,
						},
						{
							Name: "output",
							Kind: symbol.KindChannel,
							Type: types.WriteChan(types.String()),
							ID:   200,
						},
					}
					source := `import stable
sensor -> stable.for(duration=1s) -> output`
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					_, diags := text.Analyze(ctx, parsedText, NewRoot(nil, resolver...))
					Expect(diags.Ok()).To(BeFalse())
					Expect(diags.String()).To(
						ContainSubstring("must be a numeric or bool type"),
					)
				},
			)

			It(
				"Should emit deprecation warning for bare set_status",
				func(ctx SpecContext) {
					statusFnType := types.Function(types.FunctionProperties{
						Inputs: types.Params{
							{Name: "status_key", Type: types.String()},
							{Name: "variant", Type: types.String()},
							{Name: "message", Type: types.String()},
						},
					})
					statusModule := &symbol.Symbol{
						Name: "status",
						Kind: symbol.KindModule,
					}
					statusModule.AddChild(&symbol.Symbol{
						Name: "set",
						Kind: symbol.KindFunction,
						Exec: symbol.ExecFlow,
						Type: statusFnType,
					})
					statusResolver := []symbol.Symbol{
						{
							Name:       "set_status",
							Kind:       symbol.KindFunction,
							Exec:       symbol.ExecFlow,
							Deprecated: statusModule.FindChild("set"),
							Type:       statusFnType,
						},
						{
							Name: "sensor",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.U8()),
							ID:   100,
						},
					}
					source := `sensor -> set_status(status_key="alarm", variant="error", message="Bad")`
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					_, diags := text.Analyze(
						ctx,
						parsedText,
						NewRoot(nil, statusResolver...),
					)
					Expect(diags.Ok()).To(BeTrue())
					Expect(testutil.Warnings(diags)).To(HaveLen(1))
					Expect(
						testutil.Warnings(diags)[0].Message,
					).To(ContainSubstring("deprecated"))
					Expect(
						testutil.Warnings(diags)[0].Message,
					).To(ContainSubstring("status.set"))
				},
			)

			It(
				"Should not emit deprecation warning for qualified status.set",
				func(ctx SpecContext) {
					statusFnType := types.Function(types.FunctionProperties{
						Inputs: types.Params{
							{Name: "status_key", Type: types.String()},
							{Name: "variant", Type: types.String()},
							{Name: "message", Type: types.String()},
						},
					})
					statusModule := &symbol.Symbol{
						Name: "status",
						Kind: symbol.KindModule,
					}
					statusModule.AddChild(&symbol.Symbol{
						Name: "set",
						Kind: symbol.KindFunction,
						Exec: symbol.ExecFlow,
						Type: statusFnType,
					})
					root := NewRoot(nil, symbol.Symbol{
						Name: "sensor",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.U8()),
						ID:   100,
					})
					// Attach the status module to the ambient prelude so import
					// resolves.
					root.Parent.AddChild(statusModule)
					source := `import status
sensor -> status.set(status_key="alarm", variant="error", message="Bad")`
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					_, diags := text.Analyze(ctx, parsedText, root)
					Expect(diags.Ok()).To(BeTrue(), diags.String())
					Expect(testutil.Warnings(diags)).To(BeEmpty())
				},
			)

			It(
				"Should emit deprecation warning for bare derivative",
				func(ctx SpecContext) {
					resolver := []symbol.Symbol{
						{
							Name: "sensor",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.F64()),
							ID:   100,
						},
						{
							Name: "output",
							Kind: symbol.KindChannel,
							Type: types.WriteChan(types.F64()),
							ID:   200,
						},
					}
					source := `sensor -> derivative() -> output`
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					_, diags := text.Analyze(ctx, parsedText, NewRoot(nil, resolver...))
					Expect(diags.Ok()).To(BeTrue())
					Expect(testutil.Warnings(diags)).To(HaveLen(1))
					Expect(
						testutil.Warnings(diags)[0].Message,
					).To(ContainSubstring("deprecated"))
					Expect(
						testutil.Warnings(diags)[0].Message,
					).To(ContainSubstring("math.derivative"))
				},
			)

			It(
				"Should emit deprecation warning for bare interval",
				func(ctx SpecContext) {
					resolver := []symbol.Symbol{
						{
							Name: "output",
							Kind: symbol.KindChannel,
							Type: types.WriteChan(types.U8()),
							ID:   200,
						},
					}
					source := `interval(period=100ms) -> output`
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					_, diags := text.Analyze(ctx, parsedText, NewRoot(nil, resolver...))
					Expect(diags.Ok()).To(BeTrue())
					Expect(testutil.Warnings(diags)).To(HaveLen(1))
					Expect(
						testutil.Warnings(diags)[0].Message,
					).To(ContainSubstring("deprecated"))
					Expect(
						testutil.Warnings(diags)[0].Message,
					).To(ContainSubstring("time.interval"))
				},
			)

			It(
				"Should not emit deprecation warning for qualified time.interval",
				func(ctx SpecContext) {
					resolver := []symbol.Symbol{
						{
							Name: "output",
							Kind: symbol.KindChannel,
							Type: types.WriteChan(types.U8()),
							ID:   200,
						},
					}
					source := `import time
time.interval(period=100ms) -> output`
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					_, diags := text.Analyze(ctx, parsedText, NewRoot(nil, resolver...))
					Expect(diags.Ok()).To(BeTrue())
					Expect(testutil.Warnings(diags)).To(BeEmpty())
				},
			)

			It("Should emit deprecation warning for bare wait", func(ctx SpecContext) {
				resolver := []symbol.Symbol{
					{
						Name: "output",
						Kind: symbol.KindChannel,
						Type: types.WriteChan(types.U8()),
						ID:   200,
					},
				}
				source := `wait(duration=500ms) -> output`
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				_, diags := text.Analyze(ctx, parsedText, NewRoot(nil, resolver...))
				Expect(diags.Ok()).To(BeTrue())
				Expect(testutil.Warnings(diags)).To(HaveLen(1))
				Expect(
					testutil.Warnings(diags)[0].Message,
				).To(ContainSubstring("deprecated"))
				Expect(
					testutil.Warnings(diags)[0].Message,
				).To(ContainSubstring("time.wait"))
			})

			It(
				"Should not emit deprecation warning for qualified time.wait",
				func(ctx SpecContext) {
					resolver := []symbol.Symbol{
						{
							Name: "output",
							Kind: symbol.KindChannel,
							Type: types.WriteChan(types.U8()),
							ID:   200,
						},
					}
					source := `import time
time.wait(duration=500ms) -> output`
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					_, diags := text.Analyze(ctx, parsedText, NewRoot(nil, resolver...))
					Expect(diags.Ok()).To(BeTrue())
					Expect(testutil.Warnings(diags)).To(BeEmpty())
				},
			)

			It(
				"Should resolve channel name for write operations and add to Channels.Write",
				func(ctx SpecContext) {
					resolver := []symbol.Symbol{
						{
							Name: "output_channel",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.F64()),
							ID:   10055,
						},
					}
					source := `
				func writer(channel chan f64) {value f64} {
				    channel = value
				}

				func source() f64 {
				    return 1.0
				}

				source() -> writer(channel=output_channel)`
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					inter, diagnostics := text.Analyze(
						ctx,
						parsedText,
						NewRoot(nil, resolver...),
					)
					Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())

					writerNode := findNodeByKey(inter.Nodes, "writer_0")
					Expect(writerNode.Inputs).To(HaveLen(2))
					Expect(writerNode.Inputs[0].Name).To(Equal("channel"))
					Expect(writerNode.Inputs[0].Type).To(Equal(types.Chan(types.F64())))
					Expect(writerNode.Inputs[0].Value).To(Equal(uint32(10055)))
					Expect(writerNode.Channels.Write).To(HaveKey(uint32(10055)))
					Expect(writerNode.Channels.Read).NotTo(HaveKey(uint32(10055)))
				},
			)

			It(
				"Should register separate write channels when function with channel input is used multiple times",
				func(ctx SpecContext) {
					resolver := []symbol.Symbol{
						{
							Name: "toggle_1",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.U8()),
							ID:   10011,
						},
						{
							Name: "toggle_2",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.U8()),
							ID:   10012,
						},
						{
							Name: "counter_1",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.F32()),
							ID:   10013,
						},
						{
							Name: "counter_2",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.F32()),
							ID:   10014,
						},
					}
					source := `
				func count_rising(counter chan f32) {input u8} {
				    prev $= input
				    if input != 0 and prev == 0 {
				        counter = counter + 1.0
				    }
				    prev = input
				}

				toggle_1 -> count_rising(counter=counter_1)
				toggle_2 -> count_rising(counter=counter_2)`
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					inter, diagnostics := text.Analyze(
						ctx,
						parsedText,
						NewRoot(nil, resolver...),
					)
					Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())

					// Find the two count_rising nodes
					node1 := findNodeByKey(inter.Nodes, "count_rising_0")
					node2 := findNodeByKey(inter.Nodes, "count_rising_1")

					// Each node should have its own write channel
					Expect(
						node1.Channels.Write,
					).To(HaveKey(uint32(10013)), "first node should write to counter_1")
					Expect(
						node2.Channels.Write,
					).To(HaveKey(uint32(10014)), "second node should write to counter_2")

					Expect(
						node1.Channels.Read,
					).To(HaveKey(uint32(10013)), "first node should read from counter_1")
					Expect(
						node2.Channels.Read,
					).To(HaveKey(uint32(10014)), "second node should read from counter_2")
				},
			)

			It(
				"Should not add stateful variable to write channels when initialized from global channel",
				func(ctx SpecContext) {
					resolver := []symbol.Symbol{
						{
							Name: "toggle_1",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.U8()),
							ID:   10101,
						},
						{
							Name: "counter_1",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.F32()),
							ID:   10102,
						},
					}
					source := `
				func count_rising() {input u8} {
				    counter $= counter_1
				    prev $= input
				    if input != 0 and prev == 0 {
				        counter = counter + 1.0
				    }
				    prev = input
				}

				toggle_1 -> count_rising()`
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					inter, diagnostics := text.Analyze(
						ctx,
						parsedText,
						NewRoot(nil, resolver...),
					)
					Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())

					// Find the count_rising node
					node := findNodeByKey(inter.Nodes, "count_rising_0")

					// counter_1 should be in Read (stateful var is initialized from
					// channel value)
					Expect(
						node.Channels.Read,
					).To(HaveKey(uint32(10102)), "should read from counter_1")
					// Write channels should be empty - we write to a stateful variable,
					// not a channel
					Expect(
						node.Channels.Write,
					).To(BeEmpty(), "should not have any write channels")
				},
			)

			It(
				"Should resolve read-only input param channel in Channels.Read",
				func(ctx SpecContext) {
					resolver := []symbol.Symbol{
						{
							Name: "do_0_state",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.Bool()),
							ID:   10201,
						},
						{
							Name: "do_0_counter",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.F32()),
							ID:   10202,
						},
						{
							Name: "do_0_counter_max",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.F32()),
							ID:   10203,
						},
					}
					source := `
				func count_rising_test(counter_ch chan f32, max_ch chan f32) {input bool} {
				    prev $= input
				    counter f32 $= 0
				    read_val := max_ch + f32(0.0)

				    if counter < read_val {
				        counter = read_val
				    }

				    if input and not prev {
				        counter = counter + 1.0
				    }

				    counter_ch = counter
				    prev = input
				}

				do_0_state -> count_rising_test(counter_ch=do_0_counter, max_ch=do_0_counter_max)`
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					inter, diagnostics := text.Analyze(
						ctx,
						parsedText,
						NewRoot(nil, resolver...),
					)
					Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())

					node := findNodeByKey(inter.Nodes, "count_rising_test_0")
					Expect(
						node.Channels.Write,
					).To(HaveKey(uint32(10202)), "should write to do_0_counter")
					Expect(
						node.Channels.Read,
					).To(HaveKey(uint32(10203)), "should read from do_0_counter_max")
					Expect(node.Inputs).To(HaveLen(3))
					Expect(node.Inputs[0].Value).To(Equal(uint32(10202)))
					Expect(node.Inputs[1].Value).To(Equal(uint32(10203)))
				},
			)

			It(
				"Should handle input values using global constants",
				func(ctx SpecContext) {
					source := `
				A := 10
				B := 20
				C := 30

				func calculator(a i64, b i64, c i64) i64 {
				    return a + b + c
				}

				func print() {}

				calculator(a=A, b=B, c=C) -> print()`
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					inter, diagnostics := text.Analyze(ctx, parsedText, NewRoot(nil))
					Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())

					node := findNodeByKey(inter.Nodes, "calculator_0")
					Expect(node.Type).To(Equal("calculator"))
					Expect(node.Inputs).To(HaveLen(3))

					inputValues := map[string]int64{
						"a": 10, "b": 20, "c": 30,
					}
					for i, cfg := range node.Inputs {
						Expect(cfg.Type).To(Equal(types.I64()))
						Expect(
							cfg.Value,
						).To(Equal(inputValues[cfg.Name]), "input[%d] '%s' value mismatch", i, cfg.Name)
					}
				},
			)

			It("Should handle f64 global constants in input", func(ctx SpecContext) {
				source := `
				SCALE := 2.5
				OFFSET := 0.1

				func transform(scale f64, offset f64) {x f64} f64 {
				    return x * scale + offset
				}

				func sink() {}

				0.0 -> transform(scale=SCALE, offset=OFFSET) -> sink()`
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				inter, diagnostics := text.Analyze(ctx, parsedText, NewRoot(nil))
				Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())

				node := findNodeByKey(inter.Nodes, "transform_0")
				Expect(node.Inputs).To(HaveLen(3))

				inputValues := map[string]float64{
					"scale": 2.5, "offset": 0.1,
				}
				for _, cfg := range node.Inputs {
					if cfg.Value == nil {
						continue
					}
					Expect(cfg.Type).To(Equal(types.F64()))
					Expect(cfg.Value).To(Equal(inputValues[cfg.Name]))
				}
			})

			It(
				"Should handle mixed literal and constant input values",
				func(ctx SpecContext) {
					source := `
				THRESHOLD := 100

				func filter(threshold i64, enabled i64) {x i64} i64 {
				    return x
				}

				func sink() {}

				0 -> filter(threshold=THRESHOLD, enabled=1) -> sink()`
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					inter, diagnostics := text.Analyze(ctx, parsedText, NewRoot(nil))
					Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())

					node := findNodeByKey(inter.Nodes, "filter_0")
					Expect(node.Inputs).To(HaveLen(3))

					for _, cfg := range node.Inputs {
						switch cfg.Name {
						case "threshold":
							Expect(cfg.Value).To(Equal(int64(100)))
						case "enabled":
							Expect(cfg.Value).To(Equal(int64(1)))
						}
					}
				},
			)

			It("Should handle typed global constants in input", func(ctx SpecContext) {
				source := `
				MAX_VALUE i32 := 255

				func clamp(max i32) {x i32} i32 {
				    return x
				}

				func sink() {}

				i32(0) -> clamp(max=MAX_VALUE) -> sink()`
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				inter, diagnostics := text.Analyze(ctx, parsedText, NewRoot(nil))
				Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())

				node := findNodeByKey(inter.Nodes, "clamp_0")
				Expect(node.Inputs).To(HaveLen(2))
				Expect(node.Inputs[0].Name).To(Equal("max"))
				Expect(node.Inputs[0].Type).To(Equal(types.I32()))
				Expect(node.Inputs[0].Value).To(Equal(int32(255)))
			})

			It(
				"Should resolve anonymous input values by position into IR nodes",
				func(ctx SpecContext) {
					source := `
				func transform(scale f64, offset f64) {x f64} f64 {
				    return x * scale + offset
				}

				func sink() {}

				0.0 -> transform(2.5, 0.1) -> sink()`
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					inter, diagnostics := text.Analyze(ctx, parsedText, NewRoot(nil))
					Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())

					node := findNodeByKey(inter.Nodes, "transform_0")
					Expect(node.Inputs).To(HaveLen(3))
					Expect(node.Inputs[0].Name).To(Equal("scale"))
					Expect(node.Inputs[0].Value).To(Equal(2.5))
					Expect(node.Inputs[1].Name).To(Equal("offset"))
					Expect(node.Inputs[1].Value).To(Equal(0.1))
				},
			)

			It(
				"Should resolve partial anonymous input with defaults into IR nodes",
				func(ctx SpecContext) {
					source := `
				func controller(setpoint f64, gain f64 = 1.0) {x f64} f64 {
				    return x
				}

				func sink() {}

				0.0 -> controller(100.0) -> sink()`
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					inter, diagnostics := text.Analyze(ctx, parsedText, NewRoot(nil))
					Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())

					node := findNodeByKey(inter.Nodes, "controller_0")
					Expect(node.Inputs).To(HaveLen(3))
					Expect(node.Inputs[0].Name).To(Equal("setpoint"))
					Expect(node.Inputs[0].Value).To(Equal(100.0))
					Expect(node.Inputs[1].Name).To(Equal("gain"))
					Expect(node.Inputs[1].Value).To(Equal(1.0))
				},
			)

			It(
				"Should resolve channel identifier as anonymous input into IR",
				func(ctx SpecContext) {
					resolver := []symbol.Symbol{
						{
							Name: "sensor_chan",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.F64()),
							ID:   10001,
						},
					}
					source := `
				func controller(sensor chan f64, setpoint f64) {
				    v := sensor
				}

				sensor_chan -> controller(sensor_chan, 100.0)`
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					inter, diagnostics := text.Analyze(
						ctx,
						parsedText,
						NewRoot(nil, resolver...),
					)
					Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())

					node := findNodeByKey(inter.Nodes, "controller_0")
					Expect(node.Inputs).To(HaveLen(2))
					Expect(node.Inputs[0].Name).To(Equal("sensor"))
					Expect(node.Inputs[1].Name).To(Equal("setpoint"))
					Expect(node.Inputs[1].Value).To(Equal(100.0))
				},
			)
		})

		Context("Edge Parameter Validation", func() {
			It(
				"Should create edges with parameters that exist in node definitions",
				func(ctx SpecContext) {
					resolver := []symbol.Symbol{
						{
							Name: "sensor",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.I64()),
							ID:   10001,
						},
					}
					source := `
				func filter() {data i64} i64 {
				    return data
				}

				func transform() {value i64} i64 {
				    return value * 2
				}

				sensor -> filter() -> transform()`
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					inter, diagnostics := text.Analyze(
						ctx,
						parsedText,
						NewRoot(nil, resolver...),
					)
					Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())

					Expect(inter.Nodes).To(HaveLen(3))
					Expect(inter.Edges).To(HaveLen(2))

					// Verify Edge 0: sensor -> filter
					edge0 := inter.Edges[0]
					srcNode0 := findNodeByKey(inter.Nodes, edge0.Source.Node)
					tgtNode0 := findNodeByKey(inter.Nodes, edge0.Target.Node)

					Expect(srcNode0.Key).To(Equal("on_sensor_0"))
					Expect(edge0.Source.Param).To(Equal("output"))
					Expect(srcNode0.Outputs.Has(edge0.Source.Param)).To(BeTrue())

					Expect(tgtNode0.Key).To(Equal("filter_0"))
					Expect(edge0.Target.Param).To(Equal("data"))
					Expect(tgtNode0.Inputs.Has(edge0.Target.Param)).To(BeTrue())

					// Verify Edge 1: filter -> transform
					edge1 := inter.Edges[1]
					srcNode1 := findNodeByKey(inter.Nodes, edge1.Source.Node)
					tgtNode1 := findNodeByKey(inter.Nodes, edge1.Target.Node)

					Expect(srcNode1.Key).To(Equal("filter_0"))
					Expect(edge1.Source.Param).To(Equal("output"))
					Expect(srcNode1.Outputs.Has(edge1.Source.Param)).To(BeTrue())

					Expect(tgtNode1.Key).To(Equal("transform_0"))
					Expect(edge1.Target.Param).To(Equal("value"))
					Expect(tgtNode1.Inputs.Has(edge1.Target.Param)).To(BeTrue())
				},
			)

			It(
				"Should handle functions with custom input parameter names",
				func(ctx SpecContext) {
					source := `
				func generator() i64 {
				    return 42
				}

				func processor() {inputValue i64} i64 {
				    return inputValue * 2
				}

				generator() -> processor()`
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					inter, diagnostics := text.Analyze(ctx, parsedText, NewRoot(nil))
					Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())

					Expect(inter.Edges).To(HaveLen(1))
					edge := inter.Edges[0]
					srcNode := findNodeByKey(inter.Nodes, edge.Source.Node)
					tgtNode := findNodeByKey(inter.Nodes, edge.Target.Node)

					Expect(edge.Source.Param).To(Equal("output"))
					Expect(srcNode.Outputs.Has("output")).To(BeTrue())

					Expect(edge.Target.Param).To(Equal("inputValue"))
					Expect(tgtNode.Inputs.Has("inputValue")).To(BeTrue())
				},
			)

			It("Should verify channel node outputs are defined", func(ctx SpecContext) {
				resolver := []symbol.Symbol{
					{
						Name: "temp",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F64()),
						ID:   10044,
					},
				}
				source := `
				func display() {value f64} {}

				temp -> display()`
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				inter, diagnostics := text.Analyze(
					ctx,
					parsedText,
					NewRoot(nil, resolver...),
				)
				Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())

				channelNode := findNodeByKey(inter.Nodes, "on_temp_0")
				Expect(channelNode.Outputs).To(HaveLen(1))
				Expect(channelNode.Outputs[0].Name).To(Equal("output"))
				Expect(channelNode.Outputs[0].Type).To(Equal(types.F64()))

				edge := inter.Edges[0]
				Expect(edge.Source.Param).To(Equal("output"))
				Expect(channelNode.Outputs.Has(edge.Source.Param)).To(BeTrue())
			})

			It(
				"Should reject a multi-input function used as a bare flow node",
				func(ctx SpecContext) {
					// A flow node receives a single value from its upstream, so a
					// function with more than one required input cannot have all of
					// its inputs sourced in flow form. The unconnected inputs are
					// reported as diagnostics rather than producing IR that panics
					// at runtime when materializing a series from a nil value.
					source := `
				func add() {a i64, b i64} i64 {
				    return a + b
				}

				func print() {value i64} {}

				add() -> print()`
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					_, diagnostics := text.Analyze(ctx, parsedText, NewRoot(nil))
					Expect(diagnostics.Ok()).To(BeFalse())
					Expect(diagnostics.String()).To(SatisfyAll(
						ContainSubstring("missing required argument: parameter 'a'"),
						ContainSubstring("missing required argument: parameter 'b'"),
					))
				},
			)
		})

		Context("Output Routing Tables", func() {
			It(
				"Should analyze simple output routing with multiple targets",
				func(ctx SpecContext) {
					resolver := []symbol.Symbol{
						{
							Name: "signal",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.F64()),
							ID:   10101,
						},
					}
					source := `
				func demux(threshold f64) {value f64} (high f64, low f64) {
				    if (value > threshold) {
				        high = value
				    } else {
				        low = value
				    }
				}

				func alarm() {value f64} {}

				func logger() {value f64} {}

				signal -> demux(threshold=100.0) -> {
				    high: 1.0 -> alarm(),
				    low: 1.0 -> logger()
				}`
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					inter, diagnostics := text.Analyze(
						ctx,
						parsedText,
						NewRoot(nil, resolver...),
					)
					Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())

					Expect(inter.Nodes).To(HaveLen(6))
					Expect(inter.Edges).To(HaveLen(5))

					demuxNode := findNodeByKey(inter.Nodes, "demux_0")
					alarmNode := findNodeByKey(inter.Nodes, "alarm_0")
					loggerNode := findNodeByKey(inter.Nodes, "logger_0")

					Expect(demuxNode.Outputs).To(HaveLen(2))
					Expect(demuxNode.Outputs.Has("high")).To(BeTrue())
					Expect(demuxNode.Outputs.Has("low")).To(BeTrue())

					// The routed output only gates the entry's constant; the
					// constant's own value feeds the target func.
					highEdge := findEdgeBySourceParam(inter.Edges, "high")
					Expect(highEdge.Source.Node).To(Equal("demux_0"))
					highConst := findNodeByKey(inter.Nodes, highEdge.Target.Node)
					Expect(highConst.Type).To(Equal("constant"))
					alarmIn := MustBeOk(inter.Edges.FindByTarget(
						ir.Handle{Node: alarmNode.Key, Param: "value"},
					))
					Expect(alarmIn.Source).To(Equal(
						ir.Handle{Node: highConst.Key, Param: ir.DefaultOutputParam},
					))

					lowEdge := findEdgeBySourceParam(inter.Edges, "low")
					Expect(lowEdge.Source.Node).To(Equal("demux_0"))
					lowConst := findNodeByKey(inter.Nodes, lowEdge.Target.Node)
					Expect(lowConst.Type).To(Equal("constant"))
					loggerIn := MustBeOk(inter.Edges.FindByTarget(
						ir.Handle{Node: loggerNode.Key, Param: "value"},
					))
					Expect(loggerIn.Source).To(Equal(
						ir.Handle{Node: lowConst.Key, Param: ir.DefaultOutputParam},
					))
				},
			)

			It(
				"Should apply the entry param mapping to the entry's final node",
				func(ctx SpecContext) {
					resolver := []symbol.Symbol{
						{
							Name: "signal",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.F64()),
							ID:   10105,
						},
					}
					source := `
				func demux(threshold f64) {value f64} (high f64, low f64) {
				    if (value > threshold) {
				        high = value
				    } else {
				        low = value
				    }
				}

				func doubler() {b f64} f64 {
				    return b * 2.0
				}

				func mix() {a f64, b f64} {}

				signal -> demux(threshold=100.0) -> {
				    high: 1.0 -> doubler(): b
				} -> mix()`
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					_, diagnostics := text.Analyze(
						ctx,
						parsedText,
						NewRoot(nil, resolver...),
					)
					// The entry mapping resolves onto doubler's input 'b'. The text
					// pipeline does not yet wire the func after the routing table, so
					// whole-graph validation reports mix's inputs as unconnected.
					Expect(diagnostics.Ok()).To(BeFalse())
					Expect(diagnostics.String()).To(
						ContainSubstring("missing required input 'a'"),
					)
				},
			)

			It(
				"Should apply the entry param mapping to a call with a computed input",
				func(ctx SpecContext) {
					resolver := []symbol.Symbol{
						{
							Name: "signal",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.F64()),
							ID:   10107,
						},
					}
					source := `
				func one() f64 {
				    return 1.0
				}

				func scale(k f64) {a f64 = 0.0, b f64 = 0.0} f64 {
				    return b * k
				}

				func mix() {b f64 = 0.0} {}

				signal > 1.0 -> select() -> {
				    true: 1.0 -> scale(k=one()): b
				} -> mix()`
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					inter, diagnostics := text.Analyze(
						ctx,
						parsedText,
						NewRoot(nil, resolver...),
					)
					Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())
					k := MustBeOk(findNodeByKey(inter.Nodes, "scale_0").Inputs.Get("k"))
					Expect(k.Type.Kind).To(Equal(types.KindVarRef))
					constKey := findNodeByType(inter.Nodes, "constant").Key
					call := MustBeOk(inter.Edges.FindByTarget(
						ir.Handle{Node: "scale_0", Param: "b"},
					))
					Expect(call.Source.Node).To(Equal(constKey))
					arg := MustBeOk(inter.Edges.FindByTarget(
						ir.Handle{Node: k.Type.Name, Param: ir.DefaultInputParam},
					))
					Expect(arg.Source.Node).To(Equal(constKey))
				},
			)

			It(
				"Should reject an explicit target param the func does not have",
				func(ctx SpecContext) {
					resolver := []symbol.Symbol{
						{
							Name: "signal",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.F64()),
							ID:   10106,
						},
					}
					source := `
				func demux(threshold f64) {value f64} (high f64, low f64) {
				    if (value > threshold) {
				        high = value
				    } else {
				        low = value
				    }
				}

				func doubler() {v f64} f64 {
				    return v * 2.0
				}

				func mix() {a f64, b f64} {}

				signal -> demux(threshold=100.0) -> {
				    high: doubler(): nosuch
				} -> mix()`
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					_, diagnostics := text.Analyze(
						ctx,
						parsedText,
						NewRoot(nil, resolver...),
					)
					Expect(diagnostics.Ok()).To(BeFalse())
					Expect(diagnostics.String()).To(
						ContainSubstring("does not have parameter 'nosuch'"),
					)
				},
			)

			It("Should handle routing with chained processing", func(ctx SpecContext) {
				resolver := []symbol.Symbol{
					{
						Name: "signal",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F64()),
						ID:   10102,
					},
				}
				source := `
				func demux(threshold f64) {value f64} (high f64, low f64) {
				    if (value > threshold) {
				        high = value
				    } else {
				        low = value
				    }
				}

				func amplify() {signal f64} f64 {
				    return signal * 2
				}

				func display() {value f64} {}

				signal -> demux(threshold=100.0) -> {
				    high: 1.0 -> amplify() -> display()
				}`
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				inter, diagnostics := text.Analyze(
					ctx,
					parsedText,
					NewRoot(nil, resolver...),
				)
				Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())

				Expect(inter.Nodes).To(HaveLen(5))
				Expect(inter.Edges).To(HaveLen(4))

				// The routed output gates the entry's constant, which feeds
				// amplify.
				highEdge := findEdgeBySourceParam(inter.Edges, "high")
				Expect(highEdge.Source.Node).To(Equal("demux_0"))
				highConst := findNodeByKey(inter.Nodes, highEdge.Target.Node)
				Expect(highConst.Type).To(Equal("constant"))

				constToAmplify := MustBeOk(inter.Edges.FindByTarget(
					ir.Handle{Node: "amplify_0", Param: "signal"},
				))
				Expect(constToAmplify.Source.Node).To(Equal(highConst.Key))

				var amplifyToDisplay ir.Edge
				for _, e := range inter.Edges {
					if e.Source.Node == "amplify_0" {
						amplifyToDisplay = e
					}
				}
				Expect(amplifyToDisplay.Target.Node).To(Equal("display_0"))
			})

			It(
				"Should generate a conditional edge for a => chained case body",
				func(ctx SpecContext) {
					resolver := []symbol.Symbol{
						{
							Name: "signal",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.F64()),
							ID:   10102,
						},
					}
					source := `
				func demux(threshold f64) {value f64} (high f64, low f64) {
				    if (value > threshold) {
				        high = value
				    } else {
				        low = value
				    }
				}

				func amplify() {signal f64} f64 {
				    return signal * 2
				}

				func display() {value f64} {}

				signal -> demux(threshold=100.0) -> {
				    high: 1.0 -> amplify() => display()
				}`
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					inter, diagnostics := text.Analyze(
						ctx,
						parsedText,
						NewRoot(nil, resolver...),
					)
					Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())

					// The routed output gates the entry's constant continuously...
					Expect(findEdgeBySourceParam(inter.Edges, "high").Kind).
						To(Equal(ir.EdgeKindContinuous))

					// ...while the => between amplify and display is conditional.
					var amplifyToDisplay ir.Edge
					for _, e := range inter.Edges {
						if e.Source.Node == "amplify_0" {
							amplifyToDisplay = e
						}
					}
					Expect(amplifyToDisplay.Target.Node).To(Equal("display_0"))
					Expect(amplifyToDisplay.Kind).To(Equal(ir.EdgeKindConditional))
				},
			)

			It(
				"Should assign per-edge kinds in a case body mixing -> and =>",
				func(ctx SpecContext) {
					resolver := []symbol.Symbol{
						{
							Name: "signal",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.F64()),
							ID:   10103,
						},
					}
					source := `
				func demux(threshold f64) {value f64} (high f64, low f64) {
				    if (value > threshold) {
				        high = value
				    } else {
				        low = value
				    }
				}

				func filter() {value f64} f64 { return value }
				func amplify() {value f64} f64 { return value * 2 }
				func sink() {value f64} {}

				signal -> demux(threshold=100.0) -> {
				    high: 1.0 -> filter() -> amplify() => sink()
				}`
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					inter, diagnostics := text.Analyze(
						ctx,
						parsedText,
						NewRoot(nil, resolver...),
					)
					Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())

					edgeFrom := func(node string) ir.Edge {
						for _, e := range inter.Edges {
							if e.Source.Node == node {
								return e
							}
						}
						return ir.Edge{}
					}

					// high gates the entry's constant: continuous.
					Expect(findEdgeBySourceParam(inter.Edges, "high").Kind).
						To(Equal(ir.EdgeKindContinuous))
					// filter -> amplify: continuous.
					Expect(edgeFrom("filter_0").Target.Node).To(Equal("amplify_0"))
					Expect(edgeFrom("filter_0").Kind).To(Equal(ir.EdgeKindContinuous))
					// amplify => sink: conditional.
					Expect(edgeFrom("amplify_0").Target.Node).To(Equal("sink_0"))
					Expect(edgeFrom("amplify_0").Kind).To(Equal(ir.EdgeKindConditional))
				},
			)

			It(
				"Should not create phantom output edges for void functions in routing branches",
				func(ctx SpecContext) {
					resolver := []symbol.Symbol{
						{
							Name: "counter",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.U32()),
							ID:   10301,
						},
						{
							Name: "signal",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.F64()),
							ID:   10302,
						},
					}
					source := `
				func demux(threshold f64) {value f64} (high f64, low f64) {
				    if (value > threshold) {
				        high = value
				    } else {
				        low = value
				    }
				}

				func mark(ch chan u32) {
				    ch = 1
				}

				signal -> demux(threshold=100.0) -> {
				    high: inline stage { mark(ch=counter) }
				}`
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					inter, diagnostics := text.Analyze(
						ctx,
						parsedText,
						NewRoot(nil, resolver...),
					)
					Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())

					outputSet := make(set.Set[ir.Handle])
					for _, n := range inter.Nodes {
						for _, p := range n.Outputs {
							outputSet.Add(ir.Handle{Node: n.Key, Param: p.Name})
						}
					}
					for _, edge := range inter.Edges {
						Expect(outputSet).To(HaveKey(edge.Source),
							"edge source %v references a non-existent node output", edge.Source)
					}
				},
			)

			It(
				"Should report error for non-existent output parameter",
				func(ctx SpecContext) {
					source := `
				func simple() (bob i64) {
				    bob = 42
				}

				func display() {value i64} {}

				simple() -> {
				    nonexistent: display()
				}`
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					_, diagnostics := text.Analyze(ctx, parsedText, NewRoot(nil))
					Expect(diagnostics.Ok()).To(BeFalse())
					Expect(diagnostics.String()).To(ContainSubstring("nonexistent"))
				},
			)

			It("Should reject a bare routing entry target", func(ctx SpecContext) {
				resolver := []symbol.Symbol{
					{
						Name: "flag",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.Bool()),
						ID:   10107,
					},
					{
						Name: "vlv_cmd",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.Bool()),
						ID:   10108,
					},
				}
				source := `
				flag -> select() -> {
				    false: vlv_cmd
				}`
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				_, diagnostics := text.Analyze(
					ctx,
					parsedText,
					NewRoot(nil, resolver...),
				)
				Expect(diagnostics.Ok()).To(BeFalse())
				Expect(diagnostics.String()).To(
					ContainSubstring("must be a full statement"),
				)
			})

			It(
				"Should gate a select branch transition on the entry's constant",
				func(ctx SpecContext) {
					resolver := []symbol.Symbol{
						{
							Name: "flag",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.Bool()),
							ID:   10109,
						},
					}
					source := `
				sequence alarm {
				    stage active {}
				}

				flag -> select() -> {
				    true: true => alarm
				}`
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					inter, diagnostics := text.Analyze(
						ctx,
						parsedText,
						NewRoot(nil, resolver...),
					)
					Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())

					selectNode := findNodeByType(inter.Nodes, "select")
					trueEdge := findEdgeBySourceParam(inter.Edges, "true")
					Expect(trueEdge.Source.Node).To(Equal(selectNode.Key))
					gate := findNodeByKey(inter.Nodes, trueEdge.Target.Node)
					Expect(gate.Type).To(Equal("constant"))

					alarm := findTopLevelScope(inter, "alarm")
					Expect(alarm.Activations).To(HaveLen(1))
					Expect(alarm.Activations[0].On.Node).To(Equal(gate.Key))
					Expect(
						alarm.Activations[0].On.Param,
					).To(Equal(ir.DefaultOutputParam))
				},
			)

			DescribeTable(
				"Should report a non-bool func feeding select at the select node",
				func(ctx SpecContext, op, retType, retValue string) {
					resolver := []symbol.Symbol{
						{
							Name: "log",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.String()),
							ID:   10110,
						},
					}
					source := `
				func is_ready() ` + retType + ` {
				    return ` + retValue + `
				}

				is_ready() ` + op + ` select() -> {
				    true: "ready" -> log,
				    false: "not ready" -> log,
				}`
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					_, diagnostics := text.Analyze(
						ctx,
						parsedText,
						NewRoot(nil, resolver...),
					)
					errs := diagnostics.Errors()
					Expect(errs).To(HaveLen(1))
					Expect(errs[0].Message).To(ContainSubstring(
						"upstream value type " + retType +
							" does not match func 'select'",
					))
					line := strings.Split(source, "\n")[errs[0].Range.Start.Line]
					Expect(int(errs[0].Range.Start.Character)).To(
						Equal(strings.Index(line, "select()")),
					)
				},
				Entry("u8 via ->", "->", "u8", "1"),
				Entry("u16", "->", "u16", "1"),
				Entry("u32", "->", "u32", "1"),
				Entry("u64", "->", "u64", "1"),
				Entry("i8", "->", "i8", "1"),
				Entry("i16", "->", "i16", "1"),
				Entry("i32", "->", "i32", "1"),
				Entry("i64", "->", "i64", "1"),
				Entry("str", "->", "str", `"yes"`),
			)

			It("Should accept a bool func feeding select", func(ctx SpecContext) {
				resolver := []symbol.Symbol{
					{
						Name: "log",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.String()),
						ID:   10110,
					},
				}
				source := `
				func is_ready() bool {
				    return true
				}

				is_ready() -> select() -> {
				    true: "ready" -> log,
				    false: "not ready" -> log,
				}`
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				_, diagnostics := text.Analyze(
					ctx,
					parsedText,
					NewRoot(nil, resolver...),
				)
				Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())
			})

			It(
				"Should accept a matching func wire when the routing table is downstream",
				func(ctx SpecContext) {
					resolver := []symbol.Symbol{
						{
							Name: "log_f",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.F64()),
							ID:   10111,
						},
					}
					source := `
				func reading() f64 {
				    return 1.0
				}

				func demux(threshold f64) {value f64} (high f64, low f64) {
				    if (value > threshold) {
				        high = value
				    } else {
				        low = value
				    }
				}

				reading() -> demux(threshold=100.0) -> {
				    high: 1.0 -> log_f,
				    low: 2.0 -> log_f
				}`
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					_, diagnostics := text.Analyze(
						ctx,
						parsedText,
						NewRoot(nil, resolver...),
					)
					Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())
				},
			)
		})

		Context("Stratification", func() {
			It("Should calculate strata for simple flow chain", func(ctx SpecContext) {
				resolver := []symbol.Symbol{
					{
						Name: "sensor",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.I64()),
						ID:   10001,
					},
				}
				source := `
				func filter() {data i64} i64 {
				    return data
				}

				func transform() {value i64} i64 {
				    return value * 2
				}

				sensor -> filter() => transform()`
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				inter, diagnostics := text.Analyze(
					ctx,
					parsedText,
					NewRoot(nil, resolver...),
				)
				Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())

				Expect(inter.Root.Strata).To(HaveLen(3))
				Expect(inter.Root.Strata[0][0].Key()).To(Equal("on_sensor_0"))
				Expect(inter.Root.Strata[1][0].Key()).To(Equal("filter_0"))
				Expect(inter.Root.Strata[2][0].Key()).To(Equal("transform_0"))
			})

			It(
				"Should calculate strata for output routing tables",
				func(ctx SpecContext) {
					resolver := []symbol.Symbol{
						{
							Name: "signal",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.F64()),
							ID:   10103,
						},
					}
					source := `
				func demux(threshold f64) {value f64} (high f64, low f64) {
				    if (value > threshold) {
				        high = value
				    } else {
				        low = value
				    }
				}

				func alarm() {value f64} {}

				func logger() {value f64} {}

				signal => demux(threshold=100.0) -> {
				    high: 1.0 -> alarm(),
				    low: 1.0 -> logger()
				}`
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					inter, diagnostics := text.Analyze(
						ctx,
						parsedText,
						NewRoot(nil, resolver...),
					)
					Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())

					Expect(inter.Root.Strata).To(HaveLen(4))
					Expect(inter.Root.Strata[0][0].Key()).To(Equal("on_signal_0"))
					Expect(inter.Root.Strata[1][0].Key()).To(Equal("demux_0"))
					// Stratum 2 holds the per-entry constants that gate the
					// targets in stratum 3.
					for _, m := range inter.Root.Strata[2] {
						Expect(
							findNodeByKey(inter.Nodes, m.Key()).Type,
						).To(Equal("constant"))
					}
					keys := lo.Map(
						inter.Root.Strata[3],
						func(m ir.Member, _ int) string {
							return m.Key()
						},
					)
					Expect(keys).To(ContainElements("alarm_0", "logger_0"))
				},
			)
		})

		Context("Channel Sink Detection", func() {
			It(
				"Should create write node for channel at end of flow",
				func(ctx SpecContext) {
					resolver := []symbol.Symbol{
						{
							Name: "input_chan",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.F32()),
							ID:   10021,
						},
						{
							Name: "output_chan",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.F32()),
							ID:   10022,
						},
					}
					source := `
				func double() {x f32} f32 {
				    return x * 2
				}

				input_chan -> double() -> output_chan`
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					inter, diagnostics := text.Analyze(
						ctx,
						parsedText,
						NewRoot(nil, resolver...),
					)
					Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())

					Expect(inter.Nodes).To(HaveLen(3))

					inputNode := inter.Nodes[0]
					Expect(inputNode.Type).To(Equal("on"))
					Expect(inputNode.Channels.Read).To(HaveKey(uint32(10021)))
					Expect(inputNode.Outputs).To(HaveLen(1))

					outputNode := inter.Nodes[2]
					Expect(outputNode.Type).To(Equal("write"))
					Expect(outputNode.Channels.Write).To(HaveKey(uint32(10022)))
					Expect(outputNode.Inputs).To(HaveLen(2))
					Expect(outputNode.Inputs[0].Name).To(Equal("input"))
					Expect(outputNode.Outputs).To(HaveLen(1))
					Expect(outputNode.Outputs[0].Type).To(Equal(types.U8()))
				},
			)

			It("Should handle channel-to-channel flow", func(ctx SpecContext) {
				resolver := []symbol.Symbol{
					{
						Name: "chan1",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.I32()),
						ID:   10031,
					},
					{
						Name: "chan2",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.I32()),
						ID:   10032,
					},
				}
				source := `chan1 -> chan2`
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				inter, diagnostics := text.Analyze(
					ctx,
					parsedText,
					NewRoot(nil, resolver...),
				)
				Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())

				Expect(inter.Nodes).To(HaveLen(2))
				Expect(inter.Nodes[0].Type).To(Equal("on"))
				Expect(inter.Nodes[0].Channels.Read).To(HaveKey(uint32(10031)))
				Expect(inter.Nodes[1].Type).To(Equal("write"))
				Expect(inter.Nodes[1].Channels.Write).To(HaveKey(uint32(10032)))
			})

			It("Should handle channel sinks in routing tables", func(ctx SpecContext) {
				resolver := []symbol.Symbol{
					{
						Name: "high_chan",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F64()),
						ID:   10041,
					},
					{
						Name: "low_chan",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F64()),
						ID:   10045,
					},
					{
						Name: "signal",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F64()),
						ID:   10046,
					},
				}
				source := `
				func demux(threshold f64) {value f64} (high f64, low f64) {
				    if (value > threshold) {
				        high = value
				    } else {
				        low = value
				    }
				}

				signal -> demux(threshold=100.0) -> {
				    high: 1.0 -> high_chan,
				    low: 1.0 -> low_chan
				}`
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				inter, diagnostics := text.Analyze(
					ctx,
					parsedText,
					NewRoot(nil, resolver...),
				)
				Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())

				Expect(inter.Nodes).To(HaveLen(6))

				writeCount := countNodesByType(inter.Nodes, "write")
				Expect(writeCount).To(Equal(2))

				for _, node := range inter.Nodes {
					if node.Type == "write" {
						Expect(node.Inputs).To(HaveLen(2))
					}
				}
			})
		})

		Context("Single Node Flow Validation", func() {
			DescribeTable("Should reject single-node flows at parse time",
				func(source, expectedError string) {
					_, diagnostics := text.Parse(text.Text{Raw: source})
					Expect(diagnostics).To(MatchError(ContainSubstring(expectedError)))
					Expect(diagnostics.Ok()).To(BeFalse())
				},
				Entry("single function node", `
					func print() {}

					print()`, "no viable alternative at input 'print'"),
				Entry(
					"single channel identifier",
					`sensor`,
					"no viable alternative at input 'sensor'",
				),
			)
		})

		Context("Sequence Targeting", func() {
			It(
				"Should connect one-shot edge to sequence's first stage entry node",
				func(ctx SpecContext) {
					resolver := []symbol.Symbol{
						{
							Name: "trigger",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.U8()),
							ID:   10051,
						},
					}
					source := `
				sequence main {
				    stage run {}
				}

				trigger => main`
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					inter, diagnostics := text.Analyze(
						ctx,
						parsedText,
						NewRoot(nil, resolver...),
					)
					Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())

					// The channel read is the only node; the scope activation is
					// stamped directly on main's Scope (no synthesized entry
					// node, no edge).
					Expect(inter.Nodes).To(HaveLen(1))
					triggerNode := findNodeByKey(inter.Nodes, "on_trigger_0")
					Expect(triggerNode.Type).To(Equal("on"))

					// Sequence activation: trigger.output fires main's gated
					// scope.
					main := findTopLevelScope(inter, "main")
					Expect(main.Mode).To(Equal(ir.ScopeModeSequential))
					Expect(main.Liveness).To(Equal(ir.LivenessGated))
					Expect(main.Activations).To(HaveLen(1))
					Expect(main.Activations[0].On.Node).To(Equal("on_trigger_0"))
					Expect(
						main.Activations[0].On.Param,
					).To(Equal(ir.DefaultOutputParam))

					// No dataflow edges and no write node for the sequence name.
					Expect(inter.Edges).To(BeEmpty())
					for _, node := range inter.Nodes {
						Expect(node.Key).ToNot(HavePrefix("write_main"))
					}
				},
			)

			It(
				"Should handle sequence with multiple stages - activates first stage",
				func(ctx SpecContext) {
					resolver := []symbol.Symbol{
						{
							Name: "trigger",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.U8()),
							ID:   10051,
						},
					}
					source := `
				sequence main {
				    stage first {}
				    stage second {}
				}

				trigger => main`
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					inter, diagnostics := text.Analyze(
						ctx,
						parsedText,
						NewRoot(nil, resolver...),
					)
					Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())

					// Only the trigger read exists; stages are Scope members,
					// not IR nodes.
					Expect(inter.Nodes).To(HaveLen(1))
					Expect(inter.Edges).To(BeEmpty())

					main := findTopLevelScope(inter, "main")
					Expect(main.Steps).To(HaveLen(2))
					Expect(main.Steps[0].Key()).To(Equal("first"))
					Expect(main.Activations).To(HaveLen(1))
					Expect(main.Activations[0].On.Node).To(Equal("on_trigger_0"))
				},
			)

			It(
				"Should error when targeting empty sequence (no stages)",
				func(ctx SpecContext) {
					resolver := []symbol.Symbol{
						{
							Name: "trigger",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.U8()),
							ID:   10051,
						},
					}
					source := `
				sequence empty {}

				trigger => empty`
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					_, diagnostics := text.Analyze(
						ctx,
						parsedText,
						NewRoot(nil, resolver...),
					)
					Expect(diagnostics.Ok()).To(BeFalse())
					Expect(diagnostics.String()).To(ContainSubstring("no steps"))
				},
			)

			It(
				"Should emit an anonymous stage case body as a gated synth nested in its enclosing scope with Activation bound",
				func(ctx SpecContext) {
					resolver := []symbol.Symbol{
						{
							Name: "trigger",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.U8()),
							ID:   30001,
						},
						{
							Name: "ch_a",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.U8()),
							ID:   30002,
						},
						{
							Name: "log",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.String()),
							ID:   30003,
						},
					}
					source := `
				func gate() {value u8} (yes u8, no u8) {
				    if (value > 0) {
				        yes = 1
				    } else {
				        no = 1
				    }
				}

				sequence main {
				    stage hold {
				        trigger -> gate() -> {
				            yes: inline stage {
				                1 -> ch_a
				                "fired" -> log
				            }
				        }
				    }
				}
				inline stage {
				    inline main
				}`
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					inter, diagnostics := text.Analyze(
						ctx,
						parsedText,
						NewRoot(nil, resolver...),
					)
					Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())

					main := findTopLevelScope(inter, "main")
					hold := findMember(main, "hold").Scope
					synth := findMember(*hold, "$main_0.__inline_0").Scope
					Expect(synth.Liveness).To(Equal(ir.LivenessGated))
					Expect(synth.Activations).To(HaveLen(1))
					Expect(synth.Activations[0].On.Param).To(Equal("yes"))
				},
			)

			It(
				"Should emit an anonymous sequence case body as a sequential synth nested in its enclosing scope",
				func(ctx SpecContext) {
					resolver := []symbol.Symbol{
						{
							Name: "trigger",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.U8()),
							ID:   30011,
						},
						{
							Name: "ch_a",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.U8()),
							ID:   30012,
						},
						{
							Name: "ch_b",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.U8()),
							ID:   30013,
						},
					}
					source := `
				func gate() {value u8} (yes u8, no u8) {
				    if (value > 0) {
				        yes = 1
				    } else {
				        no = 1
				    }
				}

				sequence main {
				    stage hold {
				        trigger -> gate() -> {
				            yes: inline sequence {
				                1 -> ch_a
				                2 -> ch_b
				            }
				        }
				    }
				}
				inline stage {
				    inline main
				}`
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					inter, diagnostics := text.Analyze(
						ctx,
						parsedText,
						NewRoot(nil, resolver...),
					)
					Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())

					main := findTopLevelScope(inter, "main")
					hold := findMember(main, "hold").Scope
					synth := findMember(*hold, "$main_0.__inline_0").Scope
					Expect(synth.Mode).To(Equal(ir.ScopeModeSequential))
					Expect(synth.Steps).To(HaveLen(2))
				},
			)

			It(
				"Should emit two distinct synths for two anonymous case bodies in the same table",
				func(ctx SpecContext) {
					resolver := []symbol.Symbol{
						{
							Name: "trigger",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.U8()),
							ID:   30021,
						},
						{
							Name: "yes_ch",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.U8()),
							ID:   30022,
						},
						{
							Name: "no_ch",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.U8()),
							ID:   30023,
						},
					}
					source := `
				func gate() {value u8} (yes u8, no u8) {
				    if (value > 0) {
				        yes = 1
				    } else {
				        no = 1
				    }
				}

				sequence main {
				    stage hold {
				        trigger -> gate() -> {
				            yes: inline stage { 1 -> yes_ch },
				            no: inline stage { 1 -> no_ch }
				        }
				    }
				}
				inline stage {
				    inline main
				}`
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					inter, diagnostics := text.Analyze(
						ctx,
						parsedText,
						NewRoot(nil, resolver...),
					)
					Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())

					main := findTopLevelScope(inter, "main")
					hold := findMember(main, "hold").Scope
					yesBody := findMember(*hold, "$main_0.__inline_0").Scope
					noBody := findMember(*hold, "$main_0.__inline_1").Scope
					params := []string{
						yesBody.Activations[0].On.Param,
						noBody.Activations[0].On.Param,
					}
					Expect(params).To(ConsistOf("yes", "no"))
				},
			)

			It(
				"Should emit only one synth when one entry is anonymous and another is a chain",
				func(ctx SpecContext) {
					resolver := []symbol.Symbol{
						{
							Name: "trigger",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.U8()),
							ID:   30031,
						},
						{
							Name: "log",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.String()),
							ID:   30032,
						},
					}
					source := `
				func gate() {value u8} (yes u8, no u8) {
				    if (value > 0) {
				        yes = 1
				    } else {
				        no = 1
				    }
				}

				sequence main {
				    stage hold {
				        trigger -> gate() -> {
				            yes: inline stage { "yes_anonymous" -> log },
				            no: "no_chain" -> log
				        }
				    }
				}
				inline stage {
				    inline main
				}`
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					inter, diagnostics := text.Analyze(
						ctx,
						parsedText,
						NewRoot(nil, resolver...),
					)
					Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())

					main := findTopLevelScope(inter, "main")
					hold := findMember(main, "hold").Scope
					synth := findMember(*hold, "$main_0.__inline_0").Scope
					Expect(synth.Activations[0].On.Param).To(Equal("yes"))
					anonymousCount := 0
					for _, stratum := range hold.Strata {
						for _, m := range stratum {
							if m.Scope != nil &&
								strings.Contains(m.Scope.Key, ir.AnonymousPrefix) {
								anonymousCount++
							}
						}
					}
					Expect(anonymousCount).To(Equal(1))
				},
			)

			It(
				"Should not wrap a top-level stage with anonymous routing in a synthetic Sequential scope",
				func(ctx SpecContext) {
					resolver := []symbol.Symbol{
						{
							Name: "flag",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.Bool()),
							ID:   11020,
						},
						{
							Name: "log_str",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.String()),
							ID:   11021,
						},
					}
					source := `
				stage main {
				    flag -> select() -> {
				        true: inline stage { "true_branch" -> log_str },
				        false: inline stage { "false_branch" -> log_str }
				    }
				}
				inline stage {
				    inline main
				}`
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					inter, diagnostics := text.Analyze(
						ctx,
						parsedText,
						NewRoot(nil, resolver...),
					)
					Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())

					main := findTopLevelScope(inter, "main")
					Expect(main.Mode).To(Equal(ir.ScopeModeParallel))
					Expect(main.Steps).To(BeEmpty())
					Expect(
						findMember(main, "$main_0.__inline_0").Scope.Activations,
					).To(HaveLen(1))
					Expect(
						findMember(main, "$main_0.__inline_1").Scope.Activations,
					).To(HaveLen(1))
				},
			)

			It(
				"Should not emit a duplicate transition when anonymous routing sits directly in a sequence body",
				func(ctx SpecContext) {
					resolver := []symbol.Symbol{
						{
							Name: "trigger",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.U8()),
							ID:   30061,
						},
						{
							Name: "ch_a",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.U8()),
							ID:   30062,
						},
					}
					source := `
				func gate() {value u8} (yes u8, no u8) {
				    if (value > 0) {
				        yes = 1
				    } else {
				        no = 1
				    }
				}

				sequence main {
				    trigger -> gate() -> {
				        yes: inline stage { 1 -> ch_a }
				    }
				}
				inline stage {
				    inline main
				}`
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					inter, diagnostics := text.Analyze(
						ctx,
						parsedText,
						NewRoot(nil, resolver...),
					)
					Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())

					main := findTopLevelScope(inter, "main")
					perHandle := map[ir.Handle]int{}
					for _, t := range main.Transitions {
						perHandle[t.On]++
					}
					for h, n := range perHandle {
						Expect(n).To(Equal(1),
							"handle %+v must carry exactly one transition, found %d", h, n)
					}
				},
			)

			It(
				"Should not auto-advance the enclosing sequence when anonymous routing fires",
				func(ctx SpecContext) {
					resolver := []symbol.Symbol{
						{
							Name: "flag",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.Bool()),
							ID:   30071,
						},
						{
							Name: "anonymous_out",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.U8()),
							ID:   30072,
						},
						{
							Name: "second_out",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.U8()),
							ID:   30073,
						},
					}
					source := `
				sequence main {
				    stage first {
				        flag -> select() -> {
				            true: inline stage { 1 -> anonymous_out }
				        }
				    }
				    stage second {
				        1 -> second_out
				    }
				}
				inline stage {
				    inline main
				}`
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					inter, diagnostics := text.Analyze(
						ctx,
						parsedText,
						NewRoot(nil, resolver...),
					)
					Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())

					main := findTopLevelScope(inter, "main")
					for _, t := range main.Transitions {
						if strings.HasPrefix(t.On.Node, "select") {
							Fail(
								"anonymous routing must not register a transition on main; " +
									"completion of select must not auto-advance to 'second'",
							)
						}
					}
				},
			)

			It(
				"Should preserve activation on a named top-level stage with an anonymous case body",
				func(ctx SpecContext) {
					resolver := []symbol.Symbol{
						{
							Name: "trigger",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.U8()),
							ID:   11025,
						},
						{
							Name: "flag",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.Bool()),
							ID:   11026,
						},
						{
							Name: "log_str",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.String()),
							ID:   11027,
						},
					}
					source := `
				trigger => main

				stage main {
				    flag -> select() -> {
				        true: inline stage { "true_branch" -> log_str },
				        false: inline stage { "false_branch" -> log_str }
				    }
				}`
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					inter, diagnostics := text.Analyze(
						ctx,
						parsedText,
						NewRoot(nil, resolver...),
					)
					Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())

					main := findTopLevelScope(inter, "main")
					Expect(main.Activations).To(HaveLen(1),
						"named top-level stage must keep its trigger activation")
					Expect(main.Liveness).To(Equal(ir.LivenessGated))
				},
			)

			It(
				"Should emit an anonymous stage flow target as a gated synth root sibling with Activation bound",
				func(ctx SpecContext) {
					resolver := []symbol.Symbol{
						{
							Name: "trigger",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.U8()),
							ID:   31001,
						},
						{
							Name: "ch_a",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.U8()),
							ID:   31002,
						},
						{
							Name: "log",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.String()),
							ID:   31003,
						},
					}
					source := `
				trigger => inline stage {
				    1 -> ch_a
				    "fired" -> log
				}`
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					inter, diagnostics := text.Analyze(
						ctx,
						parsedText,
						NewRoot(nil, resolver...),
					)
					Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())

					var synth *ir.Scope
					for _, stratum := range inter.Root.Strata {
						for _, m := range stratum {
							if m.Scope != nil &&
								strings.HasPrefix(m.Scope.Key, "__inline_") {
								synth = m.Scope
							}
						}
					}
					Expect(synth).ToNot(BeNil(),
						"anonymous flow target must surface as a root-level synth sibling")
					Expect(synth.Liveness).To(Equal(ir.LivenessGated),
						"synth anonymous must be gated by its activation handle")
					Expect(synth.Activations).To(HaveLen(1),
						"synth anonymous must have an Activation handle bound")
					Expect(synth.Activations[0].On.Node).ToNot(BeEmpty(),
						"activation must fire on the upstream source's output node")
				},
			)

			It(
				"Should emit an anonymous sequence flow target as a sequential synth sibling",
				func(ctx SpecContext) {
					resolver := []symbol.Symbol{
						{
							Name: "trigger",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.U8()),
							ID:   31011,
						},
						{
							Name: "ch_a",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.U8()),
							ID:   31012,
						},
						{
							Name: "ch_b",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.U8()),
							ID:   31013,
						},
					}
					source := `
				trigger => inline sequence {
				    1 -> ch_a
				    2 -> ch_b
				}`
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					inter, diagnostics := text.Analyze(
						ctx,
						parsedText,
						NewRoot(nil, resolver...),
					)
					Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())

					var synth *ir.Scope
					for _, stratum := range inter.Root.Strata {
						for _, m := range stratum {
							if m.Scope != nil &&
								strings.HasPrefix(m.Scope.Key, "__inline_") {
								synth = m.Scope
							}
						}
					}
					Expect(synth).ToNot(BeNil())
					Expect(synth.Mode).To(Equal(ir.ScopeModeSequential))
					Expect(synth.Steps).To(HaveLen(2),
						"anonymous sequence with 2 flow statements must expose 2 sequential steps")
				},
			)

			It(
				"Should emit two distinct synth siblings for two anonymous flow targets in the same scope",
				func(ctx SpecContext) {
					resolver := []symbol.Symbol{
						{
							Name: "trigger",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.U8()),
							ID:   31021,
						},
						{
							Name: "other",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.U8()),
							ID:   31022,
						},
						{
							Name: "yes_ch",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.U8()),
							ID:   31023,
						},
						{
							Name: "no_ch",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.U8()),
							ID:   31024,
						},
					}
					source := `
				trigger => inline stage { 1 -> yes_ch }
				other => inline stage { 1 -> no_ch }`
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					inter, diagnostics := text.Analyze(
						ctx,
						parsedText,
						NewRoot(nil, resolver...),
					)
					Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())

					var synths []*ir.Scope
					for _, stratum := range inter.Root.Strata {
						for _, m := range stratum {
							if m.Scope != nil &&
								strings.HasPrefix(m.Scope.Key, "__inline_") {
								synths = append(synths, m.Scope)
							}
						}
					}
					Expect(synths).To(HaveLen(2),
						"each anonymous flow target must produce a distinct synth sibling")
					Expect(synths[0].Key).ToNot(Equal(synths[1].Key))
					Expect(synths[0].Activations).To(HaveLen(1))
					Expect(synths[1].Activations).To(HaveLen(1))
					Expect(
						synths[0].Activations[0].On.Node,
					).ToNot(Equal(synths[1].Activations[0].On.Node),
						"each synth must be gated by its own source's output")
				},
			)

			It(
				"Should emit only one synth sibling when one flow statement is anonymous and another is a plain chain",
				func(ctx SpecContext) {
					resolver := []symbol.Symbol{
						{
							Name: "trigger",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.U8()),
							ID:   31031,
						},
						{
							Name: "sink",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.U8()),
							ID:   31032,
						},
						{
							Name: "log",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.String()),
							ID:   31033,
						},
					}
					source := `
				trigger => inline stage { "yes_anonymous" -> log }
				trigger -> sink`
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					inter, diagnostics := text.Analyze(
						ctx,
						parsedText,
						NewRoot(nil, resolver...),
					)
					Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())

					var synths []*ir.Scope
					for _, stratum := range inter.Root.Strata {
						for _, m := range stratum {
							if m.Scope != nil &&
								strings.HasPrefix(m.Scope.Key, "__inline_") {
								synths = append(synths, m.Scope)
							}
						}
					}
					Expect(synths).To(HaveLen(1),
						"only the anonymous flow target must produce a synth sibling")
					Expect(synths[0].Activations).To(HaveLen(1))
				},
			)

			It(
				"Should not wrap a top-level stage with anonymous flow targets in a synthetic Sequential scope",
				func(ctx SpecContext) {
					resolver := []symbol.Symbol{
						{
							Name: "flag",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.Bool()),
							ID:   31041,
						},
						{
							Name: "other",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.U8()),
							ID:   31042,
						},
						{
							Name: "log_str",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.String()),
							ID:   31043,
						},
					}
					source := `
				stage main {
				    flag => inline stage { "true_branch" -> log_str }
				    other => inline stage { "false_branch" -> log_str }
				}
				inline stage {
				    inline main
				}`
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					inter, diagnostics := text.Analyze(
						ctx,
						parsedText,
						NewRoot(nil, resolver...),
					)
					Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())

					main := findTopLevelScope(inter, "main")
					Expect(main.Mode).To(Equal(ir.ScopeModeParallel))
					Expect(main.Steps).To(BeEmpty())
					Expect(
						findMember(main, "$main_0.__inline_0").Scope.Activations,
					).To(HaveLen(1))
					Expect(
						findMember(main, "$main_0.__inline_1").Scope.Activations,
					).To(HaveLen(1))
				},
			)

			It(
				"Should not emit a duplicate transition when an anonymous flow target sits directly in a sequence body",
				func(ctx SpecContext) {
					resolver := []symbol.Symbol{
						{
							Name: "trigger",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.U8()),
							ID:   31051,
						},
						{
							Name: "ch_a",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.U8()),
							ID:   31052,
						},
					}
					source := `
				sequence main {
				    trigger => inline stage { 1 -> ch_a }
				}
				inline stage {
				    inline main
				}`
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					inter, diagnostics := text.Analyze(
						ctx,
						parsedText,
						NewRoot(nil, resolver...),
					)
					Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())

					main := findTopLevelScope(inter, "main")
					perHandle := map[ir.Handle]int{}
					for _, t := range main.Transitions {
						perHandle[t.On]++
					}
					for h, n := range perHandle {
						Expect(n).To(Equal(1),
							"handle %+v must carry exactly one transition, found %d", h, n)
					}
				},
			)

			It(
				"Should not auto-advance the enclosing sequence when an anonymous flow target fires",
				func(ctx SpecContext) {
					resolver := []symbol.Symbol{
						{
							Name: "flag",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.Bool()),
							ID:   31061,
						},
						{
							Name: "anonymous_out",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.U8()),
							ID:   31062,
						},
						{
							Name: "second_out",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.U8()),
							ID:   31063,
						},
					}
					source := `
				sequence main {
				    stage first {
				        flag => inline stage { 1 -> anonymous_out }
				    }
				    stage second {
				        1 -> second_out
				    }
				}
				inline stage {
				    inline main
				}`
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					inter, diagnostics := text.Analyze(
						ctx,
						parsedText,
						NewRoot(nil, resolver...),
					)
					Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())

					main := findTopLevelScope(inter, "main")
					Expect(main.Transitions).To(BeEmpty(),
						"anonymous flow target completion must not register a transition on main; "+
							"'second' must not auto-advance")
				},
			)

			It(
				"Should preserve activation on a named top-level stage with an anonymous flow target",
				func(ctx SpecContext) {
					resolver := []symbol.Symbol{
						{
							Name: "trigger",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.U8()),
							ID:   31071,
						},
						{
							Name: "flag",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.Bool()),
							ID:   31072,
						},
						{
							Name: "log_str",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.String()),
							ID:   31073,
						},
					}
					source := `
				trigger => main

				stage main {
				    flag => inline stage { "true_branch" -> log_str }
				}`
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					inter, diagnostics := text.Analyze(
						ctx,
						parsedText,
						NewRoot(nil, resolver...),
					)
					Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())

					main := findTopLevelScope(inter, "main")
					Expect(main.Activations).To(HaveLen(1),
						"named top-level stage must keep its trigger activation")
					Expect(main.Liveness).To(Equal(ir.LivenessGated))
				},
			)

			It(
				"Should emit a distinct gated synth for each body when anonymous flow targets are nested",
				func(ctx SpecContext) {
					resolver := []symbol.Symbol{
						{
							Name: "trigger",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.U8()),
							ID:   31081,
						},
						{
							Name: "inner_ch",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.U8()),
							ID:   31082,
						},
					}
					source := `
				trigger => inline stage {
				    1 => inline stage { 1 -> inner_ch }
				}`
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					inter, diagnostics := text.Analyze(
						ctx,
						parsedText,
						NewRoot(nil, resolver...),
					)
					Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())

					outer := findMember(inter.Root, "__inline_0").Scope
					inner := findMember(*outer, "__inline_1").Scope
					for _, s := range []*ir.Scope{outer, inner} {
						Expect(s.Liveness).To(Equal(ir.LivenessGated))
						Expect(s.Activations).To(HaveLen(1))
					}
				},
			)

			DescribeTable("Should end a body that a flow starts on `next`",
				func(ctx SpecContext, line string) {
					resolver := []symbol.Symbol{
						{
							Name: "flag",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.Bool()),
							ID:   30081,
						},
						{
							Name: "second_out",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.U8()),
							ID:   30082,
						},
					}
					source := `
				sequence main {
				    stage first {
				        ` + line + `
				    }
				    stage second {
				        1 -> second_out
				    }
				}` + runMain
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					inter, diagnostics := text.Analyze(
						ctx,
						parsedText,
						NewRoot(nil, resolver...),
					)
					Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())

					main := findTopLevelScope(inter, "main")
					Expect(main.Transitions).To(BeEmpty())
					first := findMember(main, "first").Scope
					body := findMember(*first, "$main_0.__inline_0").Scope
					Expect(body.Transitions).To(HaveLen(1))
					Expect(
						body.Transitions[0].Target.Variant,
					).To(Equal(ir.ExitTarget{}))
				},
				Entry("a stage in a routing table", `flag -> select() -> {
				            true: inline stage {
				                flag => next
				            }
				        }`),
				Entry("a sequence in a routing table", `flag -> select() -> {
				            true: inline sequence {
				                flag => next
				            }
				        }`),
				Entry("a stage in a flow", `flag => inline stage {
				            flag => next
				        }`),
				Entry("a sequence in a flow", `flag => inline sequence {
				            flag => next
				        }`),
			)

			It(
				"Should handle sequence in routing table as sink",
				func(ctx SpecContext) {
					resolver := []symbol.Symbol{
						{
							Name: "high_chan",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.F64()),
							ID:   10071,
						},
						{
							Name: "signal",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.F64()),
							ID:   10072,
						},
					}
					source := `
				sequence alarm {
				    stage active {}
				}

				func demux(threshold f64) {value f64} (high u8, low f64) {
				    if (value > threshold) {
				        high = 1
				    } else {
				        low = value
				    }
				}

				signal -> demux(threshold=100.0) -> {
				    high: true => alarm,
				    low: 1.0 -> high_chan
				}`
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					inter, diagnostics := text.Analyze(
						ctx,
						parsedText,
						NewRoot(nil, resolver...),
					)
					Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())

					// on node for signal + demux node + a constant per entry +
					// write node for the `low` branch. The `high` branch's
					// constant gates alarm's scope activation.
					Expect(inter.Nodes).To(HaveLen(5))

					demuxNode := findNodeByType(inter.Nodes, "demux")
					writeNode := findNodeByType(inter.Nodes, "write")
					Expect(writeNode.Channels.Write).To(HaveKey(uint32(10071)))

					Expect(inter.Edges).To(HaveLen(4))
					highEdge := findEdgeBySourceParam(inter.Edges, "high")
					Expect(highEdge.Source.Node).To(Equal(demuxNode.Key))
					highConst := findNodeByKey(inter.Nodes, highEdge.Target.Node)
					Expect(highConst.Type).To(Equal("constant"))

					alarm := findTopLevelScope(inter, "alarm")
					Expect(alarm.Activations).To(HaveLen(1))
					Expect(alarm.Activations[0].On.Node).To(Equal(highConst.Key))
					Expect(
						alarm.Activations[0].On.Param,
					).To(Equal(ir.DefaultOutputParam))
				},
			)
			DescribeTable(
				"Should record the arrow kind on every start and transition",
				func(ctx SpecContext, arrow string, kind ir.EdgeKind) {
					resolver := []symbol.Symbol{{
						Name: "cmd",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.U8()),
						ID:   10060,
					}}
					source := strings.ReplaceAll(`
				sequence main {
				    stage a {
				        cmd == 1 ARROW b
				        cmd == 2 ARROW abort
				    }
				    stage b {}
				}
				sequence abort {
				    stage hold {}
				}
				cmd == 3 ARROW main`, "ARROW", arrow)
					parsed := MustSucceed(text.Parse(text.Text{Raw: source}))
					inter, diagnostics := text.Analyze(
						ctx,
						parsed,
						NewRoot(nil, resolver...),
					)
					Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())
					run := findTopLevelScope(inter, "run")
					Expect(run.Activations).To(HaveLen(1))
					Expect(run.Activations[0].Kind).To(Equal(kind))
					Expect(run.Transitions).To(HaveLen(2))
					Expect(run.Transitions[0].Kind).To(Equal(kind))
					main := findTopLevelScope(inter, "main")
					Expect(main.Transitions).To(HaveLen(1))
					Expect(main.Transitions[0].Kind).To(Equal(kind))
				},
				Entry("=>", "=>", ir.EdgeKindConditional),
			)
		})

		Context("Direct Stage Targeting", func() {
			It(
				"Should emit a member-key transition when targeting a sibling stage",
				func(ctx SpecContext) {
					resolver := []symbol.Symbol{
						{
							Name: "input",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.F32()),
							ID:   10081,
						},
					}
					source := `
				sequence main {
				    stage first {
				        input > 10 => second
				    }
				    stage second {}
				}
				inline stage {
				    inline main
				}`
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					inter, diagnostics := text.Analyze(
						ctx,
						parsedText,
						NewRoot(nil, resolver...),
					)
					Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())

					// The `=> second` edge becomes a Transition on main whose
					// on-handle fires from the comparison node.
					main := findTopLevelScope(inter, "main")
					Expect(main.Transitions).To(HaveLen(1))
					t := main.Transitions[0]
					Expect(t.Target.Variant).To(Equal(ir.StepTarget{Key: "second"}))
					Expect(t.On.Node).To(HavePrefix("expression_"))
				},
			)
		})

		Context("Cross-scope Transitions", func() {
			// These tests assert the IR shape produced when `=> X` resolves
			// to a frame further up the shell stack than the innermost
			// enclosing sequence. The resolver must (1) place the transition
			// on the correct owning frame, (2) suppress the redundant
			// auto-wire that would otherwise clear markedFlags before the
			// outer frame's evaluator sees it, and (3) preserve the
			// root-level activation path for top-level targets.

			It(
				"Places => X on the enclosing sequence's frame when X is two levels up through a stage and a nested sequence",
				func(ctx SpecContext) {
					resolver := []symbol.Symbol{
						{
							Name: "trigger",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.U8()),
							ID:   20001,
						},
						{
							Name: "ch",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.U8()),
							ID:   20002,
						},
					}
					source := `
				sequence main {
				    stage first {
				        inline sequence {
				            trigger => second
				        }
				    }
				    stage second {
				        1 -> ch
				    }
				}
				inline stage {
				    inline main
				}`
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					inter, diagnostics := text.Analyze(
						ctx,
						parsedText,
						NewRoot(nil, resolver...),
					)
					Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())

					// The transition must live on `main` (the frame whose
					// memberKeys contain `second`), not on the anonymous nested
					// sequence inside `first`.
					main := findTopLevelScope(inter, "main")
					Expect(main.Transitions).To(HaveLen(1),
						"=> second must be placed on main's frame")
					t := main.Transitions[0]
					Expect(t.Target.Variant).To(Equal(ir.StepTarget{Key: "second"}))
					Expect(t.On.Node).To(HavePrefix("on_trigger"))

					// The nested sequence inside first must NOT carry an exit
					// transition on the same handle — otherwise its evaluator
					// would clear markedFlags before main's evaluator sees it.
					first := findMember(main, "first").Scope
					Expect(first).ToNot(BeNil())
					nestedSeqMember := first.Strata[0][0]
					Expect(nestedSeqMember.Scope).ToNot(BeNil())
					Expect(nestedSeqMember.Scope.Transitions).To(BeEmpty(),
						"the inner nested sequence must not auto-wire an exit transition when the flow ends in an explicit cross-level => target")
				},
			)

			It(
				"Prefers the innermost sequence's member when the name exists at multiple levels",
				func(ctx SpecContext) {
					resolver := []symbol.Symbol{
						{
							Name: "trigger",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.U8()),
							ID:   20003,
						},
						{
							Name: "ch",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.U8()),
							ID:   20004,
						},
					}
					source := `
				sequence outer {
				    sequence inner {
				        stage a {
				            trigger => target
				        }
				        stage target {
				            1 -> ch
				        }
				    }
				    sequence target {
				        1 -> ch
				    }
				}
				inline stage {
				    inline outer
				}`
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					inter, diagnostics := text.Analyze(
						ctx,
						parsedText,
						NewRoot(nil, resolver...),
					)
					Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())

					// The jump must land on `inner` (innermost sibling that
					// owns `target`), not on `outer`. outer carries only the
					// completion exit of its terminal `sequence target` step.
					outer := findTopLevelScope(inter, "outer")
					Expect(outer.Transitions).To(HaveLen(1),
						"outer must carry only its terminal step's completion exit")
					Expect(
						outer.Transitions[0].Target.Variant,
					).To(Equal(ir.ExitTarget{}),
						"outer's transition must be an exit, not the shadowed jump")

					inner := findMember(outer, "inner").Scope
					Expect(inner).ToNot(BeNil())
					Expect(inner.Transitions).To(HaveLen(1),
						"inner must carry the transition because its target shadows outer's")
					t := inner.Transitions[0]
					Expect(t.Target.Variant).To(Equal(ir.StepTarget{Key: "target"}))
				},
			)

			It(
				"Emits exactly one transition per flow step that ends in an explicit => X (no auto-wire duplicate)",
				func(ctx SpecContext) {
					// Regression guard: before the auto-wire-suppression fix,
					// analyzeSequence would emit a terminal exit transition on
					// the innermost frame in addition to the explicit cross-
					// level transition. That clobbered the outer transition's
					// markedFlags. The IR should have a single transition for
					// this flow step.
					resolver := []symbol.Symbol{
						{
							Name: "trigger",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.U8()),
							ID:   20005,
						},
						{
							Name: "ch",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.U8()),
							ID:   20006,
						},
					}
					source := `
				sequence main {
				    stage first {
				        inline sequence {
				            trigger => second
				        }
				    }
				    stage second {
				        1 -> ch
				    }
				}
				inline stage {
				    inline main
				}`
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					inter, diagnostics := text.Analyze(
						ctx,
						parsedText,
						NewRoot(nil, resolver...),
					)
					Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())

					// Count transitions across main's frame and the inner anon
					// sequence's frame — the total must be 1.
					main := findTopLevelScope(inter, "main")
					first := findMember(main, "first").Scope
					inner := first.Strata[0][0].Scope
					total := len(main.Transitions) + len(inner.Transitions)
					Expect(total).To(Equal(1),
						"a single explicit => X must produce exactly one transition across all frames")
				},
			)

			It(
				"Should place a copy of a named sequence in the step that starts it",
				func(ctx SpecContext) {
					resolver := []symbol.Symbol{
						{
							Name: "trigger",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.U8()),
							ID:   20007,
						},
						{
							Name: "ch",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.U8()),
							ID:   20008,
						},
					}
					source := `
				sequence main {
				    trigger => inline other
				}
				sequence other {
				    1 -> ch
				}
				inline stage {
				    inline main
				}`
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					inter, diagnostics := text.Analyze(
						ctx,
						parsedText,
						NewRoot(nil, resolver...),
					)
					Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())

					main := findTopLevelScope(inter, "main")
					other := findMember(
						*findMember(main, "step_0").Scope,
						"$other_0",
					).Scope
					Expect(other.Activations).To(HaveLen(1))
					Expect(other.Activations[0].On.Node).To(HavePrefix("on_trigger"))
					Expect(main.Transitions).To(HaveLen(1))
					Expect(
						main.Transitions[0].Target.Variant,
					).To(Equal(ir.ExitTarget{}))
				},
			)
		})

		Context("Nested sequence completion", func() {
			It(
				"Wires a completed mid-sequence nested step to the parent's next member",
				func(ctx SpecContext) {
					resolver := []symbol.Symbol{
						{
							Name: "a",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.U8()),
							ID:   20101,
						},
					}
					source := `
				sequence main {
				    sequence first {
				        1 -> a
				    }
				    stage after {}
				}
				inline stage {
				    inline main
				}`
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					inter, diagnostics := text.Analyze(
						ctx,
						parsedText,
						NewRoot(nil, resolver...),
					)
					Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())

					main := findTopLevelScope(inter, "main")
					Expect(main.Transitions).To(HaveLen(1),
						"the parent must own the nested step's completion transition")
					t := main.Transitions[0]
					Expect(t.Target.Variant).To(Equal(ir.StepTarget{Key: "after"}))
					Expect(t.On.Node).To(HavePrefix("write_a"))

					first := findMember(main, "first").Scope
					Expect(first).ToNot(BeNil())
					Expect(first.Transitions).To(BeEmpty(),
						"the nested step must not consume its own completion mark")
				},
			)

			It(
				"Exits the parent when its terminal nested step completes",
				func(ctx SpecContext) {
					resolver := []symbol.Symbol{
						{
							Name: "a",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.U8()),
							ID:   20102,
						},
						{
							Name: "b",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.U8()),
							ID:   20103,
						},
					}
					source := `
				sequence main {
				    1 -> a
				    sequence tail {
				        1 -> b
				    }
				}
				inline stage {
				    inline main
				}`
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					inter, diagnostics := text.Analyze(
						ctx,
						parsedText,
						NewRoot(nil, resolver...),
					)
					Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())

					main := findTopLevelScope(inter, "main")
					Expect(main.Transitions).To(HaveLen(2))
					Expect(
						main.Transitions[0].Target.Variant,
					).To(Equal(ir.StepTarget{Key: "tail"}))
					Expect(
						main.Transitions[1].Target.Variant,
					).To(Equal(ir.ExitTarget{}),
						"the terminal nested step's completion must exit the parent")
					Expect(main.Transitions[1].On.Node).To(HavePrefix("write_b"))

					tail := findMember(main, "tail").Scope
					Expect(tail).ToNot(BeNil())
					Expect(tail.Transitions).To(BeEmpty())
				},
			)

			It(
				"Escalates completion to the outermost frame with a next member",
				func(ctx SpecContext) {
					resolver := []symbol.Symbol{
						{
							Name: "a",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.U8()),
							ID:   20104,
						},
					}
					source := `
				sequence main {
				    sequence mid {
				        sequence deep {
				            1 -> a
				        }
				    }
				    stage after {}
				}
				inline stage {
				    inline main
				}`
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					inter, diagnostics := text.Analyze(
						ctx,
						parsedText,
						NewRoot(nil, resolver...),
					)
					Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())

					main := findTopLevelScope(inter, "main")
					Expect(main.Transitions).To(HaveLen(1),
						"only the outermost frame with a next member gets the transition")
					t := main.Transitions[0]
					Expect(t.Target.Variant).To(Equal(ir.StepTarget{Key: "after"}))
					Expect(t.On.Node).To(HavePrefix("write_a"))

					mid := findMember(main, "mid").Scope
					Expect(mid).ToNot(BeNil())
					Expect(mid.Transitions).To(BeEmpty())
					deep := findMember(*mid, "deep").Scope
					Expect(deep).ToNot(BeNil())
					Expect(deep.Transitions).To(BeEmpty())
				},
			)

			It(
				"Keeps a stage-declared sequence's exit on its own frame",
				func(ctx SpecContext) {
					resolver := []symbol.Symbol{
						{
							Name: "a",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.U8()),
							ID:   20105,
						},
					}
					source := `
				sequence main {
				    stage holder {
				        sequence sub {
				            1 -> a
				        }
				    }
				}
				inline stage {
				    inline main
				}`
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					inter, diagnostics := text.Analyze(
						ctx,
						parsedText,
						NewRoot(nil, resolver...),
					)
					Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())

					main := findTopLevelScope(inter, "main")
					Expect(main.Transitions).To(BeEmpty(),
						"a sequence in a stage body must not escalate to the stage's parent")
					holder := findMember(main, "holder").Scope
					Expect(holder).ToNot(BeNil())
					subMember := holder.Strata[0][0]
					Expect(subMember.Scope).ToNot(BeNil())
					Expect(subMember.Scope.Transitions).To(HaveLen(1))
					Expect(
						subMember.Scope.Transitions[0].Target.Variant,
					).To(Equal(ir.ExitTarget{}),
						"the in-stage sequence keeps its own exit")
				},
			)

			It(
				"Skips the completion wire when the nested terminal ends in an explicit =>",
				func(ctx SpecContext) {
					resolver := []symbol.Symbol{
						{
							Name: "trigger",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.U8()),
							ID:   20106,
						},
						{
							Name: "a",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.U8()),
							ID:   20107,
						},
						{
							Name: "b",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.U8()),
							ID:   20108,
						},
					}
					source := `
				sequence main {
				    sequence inner {
				        1 -> a
				        trigger => skip
				    }
				    stage skip {
				        1 -> b
				    }
				}
				inline stage {
				    inline main
				}`
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					inter, diagnostics := text.Analyze(
						ctx,
						parsedText,
						NewRoot(nil, resolver...),
					)
					Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())

					main := findTopLevelScope(inter, "main")
					Expect(main.Transitions).To(HaveLen(1),
						"the explicit => must be main's only transition, no completion duplicate")
					t := main.Transitions[0]
					Expect(t.Target.Variant).To(Equal(ir.StepTarget{Key: "skip"}))
					Expect(t.On.Node).To(HavePrefix("on_trigger"))

					inner := findMember(main, "inner").Scope
					Expect(inner).ToNot(BeNil())
					Expect(inner.Transitions).To(HaveLen(1),
						"inner keeps only its internal step advance")
					Expect(
						inner.Transitions[0].Target.Variant,
					).To(Equal(ir.StepTarget{Key: "step_1"}))
				},
			)
		})

		Context("Step completion without outputs", func() {
			const funcs = `
				func notify(msg str) {} {
				    out = msg
				}

				func produce() {} u8 {
				    return 1
				}

				func sink() {v u8} {}
`
			analyze := func(ctx SpecContext, program string) ir.IR {
				GinkgoHelper()
				resolver := []symbol.Symbol{
					{
						Name: "out",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.String()),
						ID:   20201,
					},
					{
						Name: "sensor",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.U8()),
						ID:   20202,
					},
				}
				parsedText := MustSucceed(text.Parse(text.Text{Raw: program}))
				inter, diagnostics := text.Analyze(
					ctx,
					parsedText,
					NewRoot(nil, resolver...),
				)
				Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())
				return inter
			}
			stepNode := func(inter ir.IR, scope ir.Scope, key string) ir.Node {
				GinkgoHelper()
				refs := scopeNodeRefs(*findMember(scope, key).Scope)
				Expect(refs).To(HaveLen(1))
				return findNodeByKey(inter.Nodes, refs[0])
			}

			DescribeTable(
				"Wires the step advance from the last node's output shape",
				func(
					ctx SpecContext,
					step string,
					nodeType string,
					param string,
					kind ir.EdgeKind,
				) {
					inter := analyze(ctx, funcs+`
				sequence main {
				    `+step+`
				    stage after {}
				}`+runMain)
					main := findTopLevelScope(inter, "main")
					Expect(main.Transitions).To(HaveLen(1))
					t := main.Transitions[0]
					Expect(
						t.On.Node,
					).To(Equal(findNodeByType(inter.Nodes, nodeType).Key))
					Expect(t.On.Param).To(Equal(param))
					Expect(t.Kind).To(Equal(kind))
					Expect(t.Target.Variant).To(Equal(ir.StepTarget{Key: "after"}))
				},
				Entry(
					"a single invocation without outputs",
					`notify("one")`,
					"notify",
					ir.DoneParam,
					ir.EdgeKindContinuous,
				),
				Entry(
					"a flow ending in a node without outputs",
					`sensor -> sink()`,
					"sink",
					ir.DoneParam,
					ir.EdgeKindContinuous,
				),
				Entry(
					"a single invocation with outputs",
					`produce()`,
					"produce",
					ir.DefaultOutputParam,
					ir.EdgeKindConditional,
				),
			)

			It(
				"Exits the sequence when its terminal node has no outputs",
				func(ctx SpecContext) {
					inter := analyze(ctx, funcs+`
				sequence main {
				    produce()
				    notify("done")
				}
				inline stage {
				    inline main
				}`)
					main := findTopLevelScope(inter, "main")
					Expect(main.Transitions).To(HaveLen(2))
					t := main.Transitions[1]
					Expect(
						t.On.Node,
					).To(Equal(findNodeByType(inter.Nodes, "notify").Key))
					Expect(t.On.Param).To(Equal(ir.DoneParam))
					Expect(t.Kind).To(Equal(ir.EdgeKindContinuous))
					Expect(t.Target.Variant).To(Equal(ir.ExitTarget{}))
				},
			)

			It(
				"Escalates a nested terminal step without outputs to the parent",
				func(ctx SpecContext) {
					inter := analyze(ctx, funcs+`
				sequence main {
				    sequence first {
				        notify("one")
				    }
				    stage after {}
				}
				inline stage {
				    inline main
				}`)
					main := findTopLevelScope(inter, "main")
					Expect(main.Transitions).To(HaveLen(1))
					t := main.Transitions[0]
					Expect(
						t.On.Node,
					).To(Equal(findNodeByType(inter.Nodes, "notify").Key))
					Expect(t.On.Param).To(Equal(ir.DoneParam))
					Expect(t.Kind).To(Equal(ir.EdgeKindContinuous))
					Expect(t.Target.Variant).To(Equal(ir.StepTarget{Key: "after"}))
					first := findMember(main, "first").Scope
					Expect(first).ToNot(BeNil())
					Expect(first.Transitions).To(BeEmpty())
				},
			)

			It(
				"Keeps a stage-declared sequence's exit without outputs on its own frame",
				func(ctx SpecContext) {
					inter := analyze(ctx, funcs+`
				sequence main {
				    stage holder {
				        sequence sub {
				            notify("one")
				        }
				    }
				}
				inline stage {
				    inline main
				}`)
					main := findTopLevelScope(inter, "main")
					Expect(main.Transitions).To(BeEmpty())
					holder := findMember(main, "holder").Scope
					Expect(holder).ToNot(BeNil())
					sub := holder.Strata[0][0].Scope
					Expect(sub).ToNot(BeNil())
					Expect(sub.Transitions).To(HaveLen(1))
					t := sub.Transitions[0]
					Expect(
						t.On.Node,
					).To(Equal(findNodeByType(inter.Nodes, "notify").Key))
					Expect(t.On.Param).To(Equal(ir.DoneParam))
					Expect(t.Kind).To(Equal(ir.EdgeKindContinuous))
					Expect(t.Target.Variant).To(Equal(ir.ExitTarget{}))
				},
			)

			It(
				"Alternates done and output transitions through a wait",
				func(ctx SpecContext) {
					inter := analyze(ctx, "import time\n"+funcs+`
				sequence main {
				    notify("one")
				    time.wait(1s)
				    notify("two")
				}

				true => main`)
					main := findTopLevelScope(inter, "main")
					Expect(main.Transitions).To(HaveLen(3))
					first := stepNode(inter, main, "step_0")
					wait := stepNode(inter, main, "step_1")
					second := stepNode(inter, main, "step_2")
					Expect(main.Transitions[0]).To(Equal(ir.Transition{
						On:     ir.Handle{Node: first.Key, Param: ir.DoneParam},
						Kind:   ir.EdgeKindContinuous,
						Target: ir.Target{Variant: ir.StepTarget{Key: "step_1"}},
					}))
					Expect(main.Transitions[1]).To(Equal(ir.Transition{
						On:     ir.Handle{Node: wait.Key, Param: wait.Outputs[0].Name},
						Kind:   ir.EdgeKindConditional,
						Target: ir.Target{Variant: ir.StepTarget{Key: "step_2"}},
					}))
					Expect(main.Transitions[2]).To(Equal(ir.Transition{
						On:     ir.Handle{Node: second.Key, Param: ir.DoneParam},
						Kind:   ir.EdgeKindContinuous,
						Target: ir.Target{Variant: ir.ExitTarget{}},
					}))
				},
			)
		})

		Context("Top-level anonymous scopes", func() {
			It(
				"Should compile an anonymous top-level stage and produce a root member with an auto-generated key",
				func(ctx SpecContext) {
					resolver := []symbol.Symbol{
						{
							Name: "ch",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.U8()),
							ID:   11001,
						},
					}
					source := `
				inline stage {
				    1 -> ch
				}`
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					inter, diagnostics := text.Analyze(
						ctx,
						parsedText,
						NewRoot(nil, resolver...),
					)
					Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())
					Expect(inter.Root.Strata).To(HaveLen(1))
					var scopeMembers []ir.Member
					for _, m := range inter.Root.Strata[0] {
						if m.Scope != nil {
							scopeMembers = append(scopeMembers, m)
						}
					}
					Expect(scopeMembers).To(HaveLen(1))
					s := scopeMembers[0].Scope
					Expect(s.Key).To(HavePrefix("stage_"))
					Expect(s.Liveness).To(Equal(ir.LivenessAlways))
					Expect(s.Activations).To(BeEmpty())
				},
			)

			It(
				"Should compile an anonymous top-level sequence and produce a root member with an auto-generated key",
				func(ctx SpecContext) {
					resolver := []symbol.Symbol{
						{
							Name: "ch",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.U8()),
							ID:   11002,
						},
					}
					source := `
				inline sequence {
				    1 -> ch
				}`
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					inter, diagnostics := text.Analyze(
						ctx,
						parsedText,
						NewRoot(nil, resolver...),
					)
					Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())
					Expect(inter.Root.Strata).To(HaveLen(1))
					var scopeMembers []ir.Member
					for _, m := range inter.Root.Strata[0] {
						if m.Scope != nil {
							scopeMembers = append(scopeMembers, m)
						}
					}
					Expect(scopeMembers).To(HaveLen(1))
					s := scopeMembers[0].Scope
					Expect(s.Key).To(HavePrefix("seq_"))
					Expect(s.Liveness).To(Equal(ir.LivenessAlways))
					Expect(s.Activations).To(BeEmpty())
				},
			)

			DescribeTable(
				"Should add nothing to the program for a named body that no line uses",
				func(ctx SpecContext, source string) {
					resolver := []symbol.Symbol{
						{
							Name: "ch",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.U8()),
							ID:   11010,
						},
					}
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					inter, diagnostics := text.Analyze(
						ctx,
						parsedText,
						NewRoot(nil, resolver...),
					)
					Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())
					Expect(inter.Root.Strata).To(BeEmpty())
					Expect(inter.Nodes).To(BeEmpty())
				},
				Entry("a sequence", `
				sequence main {
				    stage s {
				        1 -> ch
				    }
				}`),
				Entry("a stage", `
				stage main {
				    1 -> ch
				}`),
			)

			It(
				"Should compile a copy of a named sequence as LivenessGated with an activation when `trigger => name` starts it",
				func(ctx SpecContext) {
					resolver := []symbol.Symbol{
						{
							Name: "trigger",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.U8()),
							ID:   11012,
						},
						{
							Name: "ch",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.U8()),
							ID:   11013,
						},
					}
					source := `
				trigger => main

				sequence main {
				    stage s {
				        1 -> ch
				    }
				}`
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					inter, diagnostics := text.Analyze(
						ctx,
						parsedText,
						NewRoot(nil, resolver...),
					)
					Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())
					main := findTopLevelScope(inter, "main")
					Expect(main.Liveness).To(Equal(ir.LivenessGated))
					Expect(main.Activations).To(HaveLen(1))
				},
			)

			It(
				"Should compile each named step inside a copy as LivenessGated",
				func(ctx SpecContext) {
					resolver := []symbol.Symbol{
						{
							Name: "ch",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.U8()),
							ID:   11014,
						},
					}
					source := `
				sequence outer {
				    stage s {
				        sequence inner {
				            stage t {
				                1 -> ch
				            }
				        }
				    }
				}
				inline stage {
				    inline outer
				}`
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					inter, diagnostics := text.Analyze(
						ctx,
						parsedText,
						NewRoot(nil, resolver...),
					)
					Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())
					outer := findTopLevelScope(inter, "outer")
					Expect(outer.Liveness).To(Equal(ir.LivenessAlways))
					Expect(outer.Steps).To(HaveLen(1))
					stageS := outer.Steps[0].Scope
					Expect(stageS).ToNot(BeNil())
					Expect(stageS.Key).To(Equal("s"))
					Expect(stageS.Liveness).To(Equal(ir.LivenessGated))
					var inner *ir.Scope
					for _, stratum := range stageS.Strata {
						for _, mem := range stratum {
							if mem.Scope != nil && mem.Scope.Key == "inner" {
								inner = mem.Scope
							}
						}
					}
					Expect(inner).ToNot(BeNil())
					Expect(inner.Liveness).To(Equal(ir.LivenessAlways))
					Expect(inner.Steps).To(HaveLen(1))
					stageT := inner.Steps[0].Scope
					Expect(stageT).ToNot(BeNil())
					Expect(stageT.Key).To(Equal("t"))
					Expect(stageT.Liveness).To(Equal(ir.LivenessGated))
				},
			)

			It(
				"Should compile anonymous nested scopes as LivenessAlways at every depth",
				func(ctx SpecContext) {
					resolver := []symbol.Symbol{
						{
							Name: "ch",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.U8()),
							ID:   11015,
						},
					}
					source := `
				inline sequence {
				    inline stage {
				        inline sequence {
				            inline stage {
				                1 -> ch
				            }
				        }
				    }
				}`
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					inter, diagnostics := text.Analyze(
						ctx,
						parsedText,
						NewRoot(nil, resolver...),
					)
					Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())
					var outer *ir.Scope
					for _, stratum := range inter.Root.Strata {
						for _, m := range stratum {
							if m.Scope != nil &&
								strings.HasPrefix(m.Scope.Key, "seq_") {
								outer = m.Scope
							}
						}
					}
					Expect(outer).ToNot(BeNil())
					Expect(outer.Liveness).To(Equal(ir.LivenessAlways))
					Expect(outer.Steps).To(HaveLen(1))
					stageA := outer.Steps[0].Scope
					Expect(stageA).ToNot(BeNil())
					Expect(stageA.Liveness).To(Equal(ir.LivenessAlways))
					var innerSeq *ir.Scope
					for _, stratum := range stageA.Strata {
						for _, mem := range stratum {
							if mem.Scope != nil {
								innerSeq = mem.Scope
							}
						}
					}
					Expect(innerSeq).ToNot(BeNil())
					Expect(innerSeq.Liveness).To(Equal(ir.LivenessAlways))
					Expect(innerSeq.Steps).To(HaveLen(1))
					stageB := innerSeq.Steps[0].Scope
					Expect(stageB).ToNot(BeNil())
					Expect(stageB.Liveness).To(Equal(ir.LivenessAlways))
				},
			)

			It(
				"Should compile mixed named/anonymous nesting per the uniform rule",
				func(ctx SpecContext) {
					resolver := []symbol.Symbol{
						{
							Name: "ch",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.U8()),
							ID:   11016,
						},
					}
					source := `
				sequence main {
				    stage first {
				        inline sequence {
				            inline stage {
				                1 -> ch
				            }
				        }
				    }
				}
				inline stage {
				    inline main
				}`
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					inter, diagnostics := text.Analyze(
						ctx,
						parsedText,
						NewRoot(nil, resolver...),
					)
					Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())
					main := findTopLevelScope(inter, "main")
					Expect(main.Liveness).To(Equal(ir.LivenessAlways))
					Expect(main.Steps).To(HaveLen(1))
					first := main.Steps[0].Scope
					Expect(first).ToNot(BeNil())
					Expect(first.Key).To(Equal("first"))
					Expect(first.Liveness).To(Equal(ir.LivenessGated))
					var anonSeq *ir.Scope
					for _, stratum := range first.Strata {
						for _, mem := range stratum {
							if mem.Scope != nil &&
								strings.HasPrefix(mem.Scope.Key, "seq_") {
								anonSeq = mem.Scope
							}
						}
					}
					Expect(anonSeq).ToNot(BeNil())
					Expect(anonSeq.Liveness).To(Equal(ir.LivenessAlways))
					Expect(anonSeq.Steps).To(HaveLen(1))
					anonStage := anonSeq.Steps[0].Scope
					Expect(anonStage).ToNot(BeNil())
					Expect(anonStage.Liveness).To(Equal(ir.LivenessAlways))
				},
			)
		})

		Context("next keyword", func() {
			It(
				"Should emit a member-key transition targeting the following stage",
				func(ctx SpecContext) {
					source := `
				sequence main {
				    stage first {
				        1 -> output
				        input > 10 => next
				    }
				    stage second {
				        0 -> output
				    }
				}
				inline stage {
				    inline main
				}`
					resolver := []symbol.Symbol{
						{
							Name: "input",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.F32()),
							ID:   10091,
						},
						{
							Name: "output",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.U8()),
							ID:   10092,
						},
					}
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					inter, diag := text.Analyze(
						ctx,
						parsedText,
						NewRoot(nil, resolver...),
					)
					Expect(diag.Ok()).To(BeTrue(), diag.String())

					main := findTopLevelScope(inter, "main")
					nextT, ok := lo.Find(main.Transitions, func(t ir.Transition) bool {
						return t.Target.Variant == (ir.StepTarget{Key: "second"})
					})
					Expect(ok).To(BeTrue(), "expected a transition targeting 'second'")
					Expect(nextT.On.Node).To(HavePrefix("expression_"))
				},
			)

			DescribeTable(
				"Should record what `next` ends",
				func(ctx SpecContext, source, holder string, target ir.TargetVariant) {
					resolver := []symbol.Symbol{
						{
							Name: "input",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.F32()),
							ID:   10091,
						},
					}
					parsedText := MustSucceed(
						text.Parse(text.Text{Raw: source + runMain}),
					)
					inter, diag := text.Analyze(
						ctx,
						parsedText,
						NewRoot(nil, resolver...),
					)
					Expect(diag.Ok()).To(BeTrue(), diag.String())
					// holders maps the key of each scope with a transition to its
					// transitions.
					holders := map[string][]ir.Transition{}
					var walk func(s ir.Scope)
					walk = func(s ir.Scope) {
						if len(s.Transitions) > 0 {
							holders[s.Key] = s.Transitions
						}
						for _, m := range slices.Concat(slices.Concat(s.Strata...), s.Steps) {
							if m.Scope != nil {
								walk(*m.Scope)
							}
						}
					}
					walk(inter.Root)
					Expect(holders).To(HaveLen(1))
					for key, transitions := range holders {
						Expect(key).To(HavePrefix(holder))
						Expect(transitions).To(HaveLen(1))
						Expect(transitions[0].Target.Variant).To(Equal(target))
					}
				},
				Entry("the last stage of a sequence, which completes the sequence", `
				sequence main {
				    stage only {
				        input > 10 => next
				    }
				}`, "$main_0", ir.ExitTarget{}),
				Entry("a stage of a sequence, which moves to the next stage", `
				sequence main {
				    stage first {
				        input > 10 => next
				    }
				    stage second {}
				}`, "$main_0", ir.StepTarget{Key: "second"}),
				Entry("a stage that is not a step, which ends the stage", `
				stage main {
				    input > 10 => next
				}`, "$main_0", ir.ExitTarget{}),
				Entry("a stage in a stage, which ends the inner stage", `
				stage main {
				    inline stage {
				        input > 10 => next
				    }
				}`, "stage_", ir.ExitTarget{}),
				Entry(
					"the last stage of a nested sequence, which moves its parent on",
					`
				sequence main {
				    sequence inner {
				        stage only {
				            input > 10 => next
				        }
				    }
				    stage after {}
				}`,
					"$main_0",
					ir.StepTarget{Key: "after"},
				),
				Entry(
					"the last stage of a sequence in a stage, which ends the sequence",
					`
				sequence main {
				    stage outer {
				        sequence inner {
				            stage only {
				                input > 10 => next
				            }
				        }
				    }
				}`,
					"inner",
					ir.ExitTarget{},
				),
				Entry("the last stage of a sequence in an anonymous stage", `
				sequence main {
				    stage first {
				        input > 10 => inline stage {
				            sequence inner {
				                stage only {
				                    input > 10 => next
				                }
				            }
				        }
				    }
				}`, "inner", ir.ExitTarget{}),
			)

			DescribeTable(
				"next keyword error cases",
				func(ctx SpecContext, source string, chans []symbol.Symbol, expectedError string) {
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					root := symbol.NewRoot(nil, stl.NewSymbols())
					for i := range chans {
						s := chans[i]
						root.Parent.AddChild(&s)
					}
					_, diag := text.Analyze(ctx, parsedText, root)
					Expect(diag).To(MatchError(ContainSubstring(expectedError)))
					Expect(diag.Ok()).To(BeFalse())
				},
				Entry(
					"next as the first node of a flow",
					`
					sequence main {
					    stage first {
					        next -> output
					    }
					    stage second {
					    }
					}
					inline stage {
					    inline main
					}`,
					[]symbol.Symbol{
						{
							Name: "output",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.F32()),
							ID:   10082,
						},
					},
					"[E5005]: invalid transition target: transition target requires a source",
				),
				Entry(
					"next outside a stage or sequence",
					`input > 10 => next`,
					[]symbol.Symbol{
						{
							Name: "input",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.F32()),
							ID:   10081,
						},
					},
					"[E5005]: invalid transition target: 'next' used outside of a stage or sequence",
				),
				Entry(
					"a func that reads a top-level series",
					"data := [1.0, 2.0]\nfunc f() f64 {\n    return data[0]\n}",
					[]symbol.Symbol{},
					"1:0 error [E2006]: not a constant: variable 'data' of type series f64 cannot have "+
						"a computed initializer",
				),
				Entry(
					"a func with no output before a channel",
					"func sink() {v f32} {\n}\ninput -> sink() -> input",
					[]symbol.Symbol{
						{
							Name: "input",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.F32()),
							ID:   10081,
						},
					},
					"[E5004]: invalid flow connection: function 'sink' has no output to connect in flow chain",
				),
			)
		})

		Context("Implicit Call Triggers", func() {
			resolver := []symbol.Symbol{
				{
					Name: "start",
					Kind: symbol.KindChannel,
					Type: types.Chan(types.U8()),
					ID:   10160,
				},
				{
					Name: "sensor",
					Kind: symbol.KindChannel,
					Type: types.Chan(types.F32()),
					ID:   10161,
				},
				{
					Name: "out",
					Kind: symbol.KindChannel,
					Type: types.Chan(types.F32()),
					ID:   10162,
				},
			}
			analyze := func(ctx SpecContext, fn, call string) ir.IR {
				GinkgoHelper()
				source := fn + `
				sequence main {
					stage run {
						` + call + `
					}
				}
				start => main`
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				inter, diagnostics := text.Analyze(
					ctx,
					parsedText,
					NewRoot(nil, resolver...),
				)
				Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())
				return inter
			}

			DescribeTable(
				"Should activate a head call on each channel it reads",
				func(ctx SpecContext, fn, call string) {
					inter := analyze(ctx, fn, call)
					trigger := findNodeByKey(inter.Nodes, "on_sensor_0")
					Expect(trigger.Channels.Read).To(Equal(
						map[uint32]string{10161: "sensor"},
					))
					Expect(inter.Edges).To(ContainElement(ir.Edge{
						Source: ir.Handle{
							Node:  "on_sensor_0",
							Param: ir.DefaultOutputParam,
						},
						Target: ir.Handle{Node: "check_0", Param: "$trigger"},
						Kind:   ir.EdgeKindContinuous,
					}))
				},
				Entry(
					"in its body",
					`func check() f32 { return sensor }`,
					`check() -> out`,
				),
				Entry(
					"in a function its body calls",
					`func read() f32 { return sensor }
				func check() f32 { return read() }`,
					`check() -> out`,
				),
				Entry(
					"through a named channel input",
					`func check(x chan f32) f32 { return x }`,
					`check(x=sensor) -> out`,
				),
				Entry(
					"through a positional channel input",
					`func check(gain f32, x chan f32) f32 { return x * gain }`,
					`check(2.0, sensor) -> out`,
				),
				Entry(
					"as a bare call",
					`func check() { out = sensor }`,
					`check()`,
				),
				Entry(
					"without feeding its declared trigger",
					`func check() {x f32 = 1.0} f32 { return x + sensor }`,
					`check() -> out`,
				),
			)

			DescribeTable(
				"Should not feed a parameter named input",
				func(ctx SpecContext, fn, call string) {
					inter := analyze(ctx, fn, call)
					Expect(inter.Edges).To(ContainElement(
						HaveField("Target.Node", "check_0"),
					))
					Expect(inter.Edges).ToNot(ContainElement(HaveField(
						"Target",
						ir.Handle{Node: "check_0", Param: "input"},
					)))
				},
				Entry(
					"first of two, with no trigger",
					`func check(input f32, b f32) f32 { return input + b + sensor }`,
					`check(5.0, 6.0) -> out`,
				),
				Entry(
					"middle of three, with no trigger",
					`func check(a f32, input f32, b f32) f32 {
					return a + input + b + sensor
				}`,
					`check(4.0, 5.0, 6.0) -> out`,
				),
				Entry(
					"last of two, on a bare call",
					`func check(a f32, input f32) { out = a + input + sensor }`,
					`check(4.0, 5.0)`,
				),
				Entry(
					"a channel between two literals, with no trigger",
					`func check(a f32, input chan f32, b f32) f32 {
					return a + input + b
				}`,
					`check(4.0, sensor, 6.0) -> out`,
				),
				Entry(
					"a declared trigger with a default, with no trigger",
					`func check(b f32) {input f32 = 5.0} f32 {
					return input + b + sensor
				}`,
					`check(6.0) -> out`,
				),
				Entry(
					"middle of three, with a -> trigger",
					`func check(a f32, input f32, b f32) f32 { return a + input + b }`,
					`sensor -> check(4.0, 5.0, 6.0) -> out`,
				),
				Entry(
					"middle of three, with a => trigger",
					`func check(a f32, input f32, b f32) f32 { return a + input + b }`,
					`sensor => check(4.0, 5.0, 6.0) -> out`,
				),
				Entry(
					"a channel after a literal, with a -> trigger",
					`func check(a f32, input chan f32) f32 { return a + input }`,
					`start -> check(4.0, sensor) -> out`,
				),
			)

			DescribeTable(
				"Should not activate a head call that reads no channel",
				func(ctx SpecContext, fn, call string) {
					inter := analyze(ctx, fn, call)
					Expect(countNodesByType(inter.Nodes, "on")).To(Equal(1))
					Expect(findNodeByType(inter.Nodes, "on").Channels.Read).To(Equal(
						map[uint32]string{10160: "start"},
					))
				},
				Entry(
					"a channel input it only writes",
					`func set(x chan f32) { x = 1.0 }`,
					`set(out)`,
				),
				Entry(
					"a built-in function with a channel input",
					"import control\n",
					`control.set_authority(value=220, channel=out)`,
				),
			)
		})

		Context("Implicit Expression Triggers", func() {
			It(
				"Should inject implicit trigger for expression as first flow node",
				func(ctx SpecContext) {
					resolver := []symbol.Symbol{
						{
							Name: "sensor",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.F32()),
							ID:   10142,
						},
					}
					source := `
				func alarm() {value bool} {}

				sensor > 20 => alarm()`
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					inter, diagnostics := text.Analyze(
						ctx,
						parsedText,
						NewRoot(nil, resolver...),
					)
					Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())

					Expect(inter.Nodes).To(HaveLen(3))

					triggerNode := findNodeByKey(inter.Nodes, "on_sensor_0")
					Expect(triggerNode.Type).To(Equal("on"))
					Expect(triggerNode.Channels.Read).To(HaveKey(uint32(10142)))

					exprNode := inter.Nodes[1]
					Expect(exprNode.Type).To(HavePrefix("expression_"))
					Expect(exprNode.Channels.Read).To(HaveKey(uint32(10142)))

					Expect(inter.Edges).To(HaveLen(2))

					edge0 := inter.Edges[0]
					Expect(edge0.Source.Node).To(Equal("on_sensor_0"))
					Expect(edge0.Target.Node).To(Equal(exprNode.Key))
					Expect(edge0.Kind).To(Equal(ir.EdgeKindContinuous))

					// Second edge: expression -> alarm (Conditional from =>)
					edge1 := inter.Edges[1]
					Expect(edge1.Source.Node).To(Equal(exprNode.Key))
					Expect(edge1.Target.Node).To(Equal("alarm_0"))
					Expect(edge1.Kind).To(Equal(ir.EdgeKindConditional))
				},
			)

			It(
				"Should not suppress a trigger when the flow writes a different channel",
				func(ctx SpecContext) {
					resolver := []symbol.Symbol{
						{
							Name: "a",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.F32()),
							ID:   10191,
						},
						{
							Name: "b",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.F32()),
							ID:   10192,
						},
					}
					parsedText := MustSucceed(text.Parse(text.Text{Raw: `a + 1 => b`}))
					inter, diagnostics := text.Analyze(
						ctx,
						parsedText,
						NewRoot(nil, resolver...),
					)
					Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())

					Expect(countNodesByType(inter.Nodes, "constant")).To(Equal(0),
						"a non-self-writing flow keeps its channel trigger and needs no pulse")
					Expect(countNodesByType(inter.Nodes, "on")).To(Equal(1))

					triggerNode := findNodeByType(inter.Nodes, "on")
					Expect(triggerNode.Channels.Read).To(HaveKey(uint32(10191)))
				},
			)

			It(
				"Should inject multiple triggers for multi-channel expression",
				func(ctx SpecContext) {
					resolver := []symbol.Symbol{
						{
							Name: "temp",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.F32()),
							ID:   10151,
						},
						{
							Name: "pressure",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.F32()),
							ID:   10152,
						},
					}
					source := `
				func alarm() {value bool} {}

				temp + pressure > 100 => alarm()`
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					inter, diagnostics := text.Analyze(
						ctx,
						parsedText,
						NewRoot(nil, resolver...),
					)
					Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())

					Expect(inter.Nodes).To(HaveLen(4))

					triggerCount := countNodesByType(inter.Nodes, "on")
					Expect(triggerCount).To(Equal(2))

					var exprNode ir.Node
					for _, n := range inter.Nodes {
						if n.Type != "on" && n.Type != "alarm" {
							exprNode = n
							break
						}
					}
					Expect(exprNode.Channels.Read).To(HaveLen(2))
					Expect(exprNode.Channels.Read).To(HaveKey(uint32(10151)))
					Expect(exprNode.Channels.Read).To(HaveKey(uint32(10152)))

					Expect(inter.Edges).To(HaveLen(3))

					exprEdgeCount := 0
					for _, edge := range inter.Edges {
						if edge.Target.Node == exprNode.Key {
							exprEdgeCount++
							Expect(edge.Kind).To(Equal(ir.EdgeKindContinuous))
						}
					}
					Expect(exprEdgeCount).To(Equal(2))
				},
			)

			It(
				"Should not inject trigger for constant expressions",
				func(ctx SpecContext) {
					resolver := []symbol.Symbol{
						{
							Name: "output",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.I64()),
							ID:   10161,
						},
					}
					source := `1 + 2 -> output`
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					inter, diagnostics := text.Analyze(
						ctx,
						parsedText,
						NewRoot(nil, resolver...),
					)
					Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())

					Expect(inter.Nodes).To(HaveLen(2))

					triggerCount := countNodesByType(inter.Nodes, "on")
					Expect(triggerCount).To(Equal(0))
				},
			)

			It(
				"Should not inject trigger when expression is not first node",
				func(ctx SpecContext) {
					resolver := []symbol.Symbol{
						{
							Name: "sensor",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.F32()),
							ID:   10142,
						},
					}
					source := `
				func alarm() {value bool} {}

				sensor -> sensor > 20 => alarm()`
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					inter, diagnostics := text.Analyze(
						ctx,
						parsedText,
						NewRoot(nil, resolver...),
					)
					Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())

					Expect(inter.Nodes).To(HaveLen(3))

					triggerCount := countNodesByType(inter.Nodes, "on")
					Expect(triggerCount).To(Equal(1))

					Expect(inter.Edges).To(HaveLen(2))
				},
			)

			It(
				"Should inject trigger for expression in sequence stage",
				func(ctx SpecContext) {
					resolver := []symbol.Symbol{
						{
							Name: "sensor",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.F32()),
							ID:   10142,
						},
					}
					source := `
				sequence main {
				    stage monitoring {
				        sensor > 100 => next
				    }
				    stage alarm {}
				}
				inline stage {
				    inline main
				}`
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					inter, diagnostics := text.Analyze(
						ctx,
						parsedText,
						NewRoot(nil, resolver...),
					)
					Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())

					triggerCount := countNodesByType(inter.Nodes, "on")
					Expect(triggerCount).To(Equal(1))

					triggerNode := findNodeByType(inter.Nodes, "on")
					Expect(triggerNode.Channels.Read).To(HaveKey(uint32(10142)))
				},
			)
		})

		Context("Interval One-Shot Edge Generation", func() {
			It(
				"Should generate one-shot edge for interval triggering function",
				func(ctx SpecContext) {
					resolver := []symbol.Symbol{
						{
							Name: "interval",
							Kind: symbol.KindFunction,
							Type: types.Function(types.FunctionProperties{
								Inputs: types.Params{
									{Name: "period", Type: types.TimeSpan()},
								},
								Outputs: types.Params{
									{Name: "output", Type: types.U8()},
								},
							}),
						},
					}
					source := `
				func press() {}

				interval(period=50ms) => press()`
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					inter, diagnostics := text.Analyze(
						ctx,
						parsedText,
						NewRoot(nil, resolver...),
					)
					Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())

					Expect(inter.Nodes).To(HaveLen(2))

					intervalNode := findNodeByType(inter.Nodes, "interval")
					Expect(intervalNode.Inputs).To(HaveLen(1))
					Expect(intervalNode.Inputs[0].Name).To(Equal("period"))

					Expect(inter.Edges).To(HaveLen(1))
					edge := inter.Edges[0]
					Expect(edge.Source.Node).To(Equal(intervalNode.Key))
					Expect(edge.Source.Param).To(Equal("output"))
					Expect(edge.Target.Node).To(Equal("press_0"))
					Expect(edge.Kind).To(Equal(ir.EdgeKindConditional))
				},
			)

			It(
				"Should generate continuous edge for interval with -> operator",
				func(ctx SpecContext) {
					resolver := []symbol.Symbol{
						{
							Name: "interval",
							Kind: symbol.KindFunction,
							Type: types.Function(types.FunctionProperties{
								Inputs: types.Params{
									{Name: "period", Type: types.TimeSpan()},
								},
								Outputs: types.Params{
									{Name: "output", Type: types.U8()},
								},
							}),
						},
					}
					source := `
				func handler() {}

				interval(period=50ms) -> handler()`
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					inter, diagnostics := text.Analyze(
						ctx,
						parsedText,
						NewRoot(nil, resolver...),
					)
					Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())

					Expect(inter.Edges).To(HaveLen(1))
					edge := inter.Edges[0]
					Expect(edge.Kind).To(Equal(ir.EdgeKindContinuous))
				},
			)
		})

		Context("Entry Node Classification", func() {
			It(
				"Should lower a config-only call in a stage to an entry node",
				func(ctx SpecContext) {
					resolver := []symbol.Symbol{
						{
							Name: "out",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.String()),
							ID:   10171,
						},
					}
					source := `
				func f(v str) {
				    out = v
				}

				sequence main {
				    stage start {
				        f("x")
				    }
				}
				inline stage {
				    inline main
				}`
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					inter, diagnostics := text.Analyze(
						ctx,
						parsedText,
						NewRoot(nil, resolver...),
					)
					Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())

					callNode := findNodeByType(inter.Nodes, "f")
					for _, edge := range inter.Edges {
						Expect(edge.Target.Node).ToNot(Equal(callNode.Key))
					}
					Expect(callNode.IsEntryNode(inter.Edges)).To(BeTrue())
				},
			)

			It(
				"Should keep a constant-triggered call off the entry set",
				func(ctx SpecContext) {
					resolver := []symbol.Symbol{
						{
							Name: "out",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.String()),
							ID:   10172,
						},
					}
					source := `
				func f(v str) {
				    out = v
				}

				true => f("x")`
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					inter, diagnostics := text.Analyze(
						ctx,
						parsedText,
						NewRoot(nil, resolver...),
					)
					Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())

					constNode := findNodeByType(inter.Nodes, "constant")
					callNode := findNodeByType(inter.Nodes, "f")
					Expect(inter.Edges).To(HaveLen(1))
					edge := inter.Edges[0]
					Expect(edge.Source.Node).To(Equal(constNode.Key))
					Expect(edge.Target.Node).To(Equal(callNode.Key))
					Expect(edge.Kind).To(Equal(ir.EdgeKindConditional))
					Expect(callNode.IsEntryNode(inter.Edges)).To(BeFalse())
				},
			)
		})
	})

	Describe("Synthesized Format-String Functions", func() {
		It(
			"Registers an expression function for a flow-form format string with a single placeholder",
			func(ctx SpecContext) {
				resolver := []symbol.Symbol{
					{
						Name: "sensor",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F32()),
						ID:   100,
					},
					{
						Name: "log",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.String()),
						ID:   101,
					},
				}
				source := `sensor -> f"v={sensor}" -> log`
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				inter, diagnostics := text.Analyze(
					ctx,
					parsedText,
					NewRoot(nil, resolver...),
				)
				Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())

				synth := lo.Filter(inter.Functions, func(f ir.Function, _ int) bool {
					return strings.HasPrefix(f.Key, "expression_")
				})
				Expect(synth).To(HaveLen(1))
				f := synth[0]
				Expect(f.Body.Raw).To(Equal(`f"v={sensor}"`))
				Expect(f.Inputs).To(BeEmpty())
				Expect(f.Inputs).To(BeEmpty())
				Expect(f.Outputs).To(HaveLen(1))
				Expect(f.Outputs[0].Type).To(Equal(types.String()))
				Expect(f.Channels.Read).To(HaveKeyWithValue(uint32(100), "sensor"))
				Expect(f.Channels.Write).To(BeEmpty())

				synthNode := findNodeByType(inter.Nodes, f.Key)
				Expect(
					synthNode.Channels.Read,
				).To(HaveKeyWithValue(uint32(100), "sensor"))
			},
		)

		It(
			"Registers an expression function whose Channels.Read covers every placeholder channel",
			func(ctx SpecContext) {
				resolver := []symbol.Symbol{
					{
						Name: "sensor",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F32()),
						ID:   100,
					},
					{
						Name: "t",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.I32()),
						ID:   102,
					},
					{
						Name: "log",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.String()),
						ID:   101,
					},
				}
				source := `sensor -> f"v={sensor} t={t}" -> log`
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				inter, diagnostics := text.Analyze(
					ctx,
					parsedText,
					NewRoot(nil, resolver...),
				)
				Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())

				synth := lo.Filter(inter.Functions, func(f ir.Function, _ int) bool {
					return strings.HasPrefix(f.Key, "expression_")
				})
				Expect(synth).To(HaveLen(1))
				f := synth[0]
				Expect(f.Body.Raw).To(Equal(`f"v={sensor} t={t}"`))
				Expect(f.Channels.Read).To(HaveKeyWithValue(uint32(100), "sensor"))
				Expect(f.Channels.Read).To(HaveKeyWithValue(uint32(102), "t"))
			},
		)

		It(
			"Records the aliased channel key for a placeholder that reads a channel read/write",
			func(ctx SpecContext) {
				resolver := []symbol.Symbol{
					{
						Name: "sensor",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F32()),
						ID:   100,
					},
					{
						Name: "log",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.String()),
						ID:   101,
					},
				}
				source := "cpu := sensor\nsensor -> " + `f"v={cpu}"` + " -> log"
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				inter, diagnostics := text.Analyze(
					ctx,
					parsedText,
					NewRoot(nil, resolver...),
				)
				Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())

				synth := lo.Filter(inter.Functions, func(f ir.Function, _ int) bool {
					return strings.HasPrefix(f.Key, "expression_")
				})
				Expect(synth).To(HaveLen(1))
				Expect(synth[0].Channels.Read).To(HaveKey(uint32(100)))
			},
		)

		It(
			"Does not synthesize a function for a literal format string with no placeholders",
			func(ctx SpecContext) {
				resolver := []symbol.Symbol{
					{
						Name: "trig",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.U8()),
						ID:   100,
					},
					{
						Name: "log",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.String()),
						ID:   101,
					},
				}
				source := `trig -> f"static" -> log`
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				inter, diagnostics := text.Analyze(
					ctx,
					parsedText,
					NewRoot(nil, resolver...),
				)
				Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())

				for _, f := range inter.Functions {
					Expect(
						strings.HasPrefix(f.Key, "expression_"),
					).To(BeFalse(),
						"unexpected synthetic %q for placeholder-free literal", f.Key)
				}
			},
		)

		It(
			"Registers an expression function for an rf-prefixed multi-line format string preserving backslashes across newlines",
			func(ctx SpecContext) {
				resolver := []symbol.Symbol{
					{
						Name: "sensor",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F32()),
						ID:   100,
					},
					{
						Name: "t",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.I32()),
						ID:   102,
					},
					{
						Name: "log",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.String()),
						ID:   101,
					},
				}
				source := "sensor -> rf`path\\to: {sensor}\nt={t}` -> log"
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				inter, diagnostics := text.Analyze(
					ctx,
					parsedText,
					NewRoot(nil, resolver...),
				)
				Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())

				synth := lo.Filter(inter.Functions, func(f ir.Function, _ int) bool {
					return strings.HasPrefix(f.Key, "expression_")
				})
				Expect(synth).To(HaveLen(1))
				f := synth[0]
				Expect(f.Body.Raw).To(Equal("rf`path\\to: {sensor}\nt={t}`"))
				Expect(f.Channels.Read).To(HaveKeyWithValue(uint32(100), "sensor"))
				Expect(f.Channels.Read).To(HaveKeyWithValue(uint32(102), "t"))
			},
		)

		It(
			"Registers an expression function for an rf-prefixed format string preserving backslashes",
			func(ctx SpecContext) {
				resolver := []symbol.Symbol{
					{
						Name: "sensor",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F32()),
						ID:   100,
					},
					{
						Name: "log",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.String()),
						ID:   101,
					},
				}
				source := `sensor -> rf"path\to: {sensor}" -> log`
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				inter, diagnostics := text.Analyze(
					ctx,
					parsedText,
					NewRoot(nil, resolver...),
				)
				Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())

				synth := lo.Filter(inter.Functions, func(f ir.Function, _ int) bool {
					return strings.HasPrefix(f.Key, "expression_")
				})
				Expect(synth).To(HaveLen(1))
				f := synth[0]
				Expect(f.Body.Raw).To(Equal(`rf"path\to: {sensor}"`))
				Expect(f.Channels.Read).To(HaveKeyWithValue(uint32(100), "sensor"))
			},
		)

		It(
			"Registers an expression function for a multi-line format string with placeholders across newlines",
			func(ctx SpecContext) {
				resolver := []symbol.Symbol{
					{
						Name: "sensor",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F32()),
						ID:   100,
					},
					{
						Name: "t",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.I32()),
						ID:   102,
					},
					{
						Name: "log",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.String()),
						ID:   101,
					},
				}
				source := "sensor -> f`v={sensor}\nt={t}` -> log"
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				inter, diagnostics := text.Analyze(
					ctx,
					parsedText,
					NewRoot(nil, resolver...),
				)
				Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())

				synth := lo.Filter(inter.Functions, func(f ir.Function, _ int) bool {
					return strings.HasPrefix(f.Key, "expression_")
				})
				Expect(synth).To(HaveLen(1))
				f := synth[0]
				Expect(f.Body.Raw).To(Equal("f`v={sensor}\nt={t}`"))
				Expect(f.Channels.Read).To(HaveKeyWithValue(uint32(100), "sensor"))
				Expect(f.Channels.Read).To(HaveKeyWithValue(uint32(102), "t"))
			},
		)

		It(
			"Surfaces analyzer diagnostics for an invalid format spec at this layer",
			func(ctx SpecContext) {
				resolver := []symbol.Symbol{
					{
						Name: "sensor",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F32()),
						ID:   100,
					},
					{
						Name: "log",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.String()),
						ID:   101,
					},
				}
				source := `sensor -> f"v={sensor:d}" -> log`
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				_, diagnostics := text.Analyze(
					ctx,
					parsedText,
					NewRoot(nil, resolver...),
				)
				Expect(diagnostics.Ok()).To(BeFalse(),
					"expected an analyzer diagnostic for :d on a float channel")
				Expect(diagnostics.String()).To(ContainSubstring("invalid format spec"))
			},
		)
	})

	Describe("Unit Dimensional Analysis", func() {
		DescribeTable(
			"dimension compatibility",
			func(ctx SpecContext, source string, expectOk bool, expectedErrorContains string) {
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				_, diag := text.Analyze(ctx, parsedText, NewRoot(nil))
				if expectOk {
					Expect(diag.Ok()).To(BeTrue(), diag.String())
				} else {
					Expect(diag.Ok()).To(BeFalse())
					Expect(diag.String()).To(ContainSubstring(expectedErrorContains))
				}
			},
			Entry("error when adding incompatible dimensions",
				`func bad() f64 {
    return 5psi + 3s
}`,
				false, "incompatible dimensions:",
			),
			Entry("allow adding same dimensions",
				`func good() f64 psi {
    return 100psi + 50psi
}`,
				true, "",
			),
			Entry("allow multiplying different dimensions",
				`func velocity() f64 {
    return 100m / 10s
}`,
				true, "",
			),
		)
	})

	Describe("Single Invocations in Stages", func() {
		It(
			"Should compile standalone function invocation to IR node",
			func(ctx SpecContext) {
				source := `
			func setup() {}

			sequence main {
			    stage start {
			        setup()
			    }
			}
			inline stage {
			    inline main
			}`
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				inter, diagnostics := text.Analyze(ctx, parsedText, NewRoot(nil))
				Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())

				setupNode := findNodeByType(inter.Nodes, "setup")
				Expect(setupNode.Inputs).To(BeEmpty())

				main := findTopLevelScope(inter, "main")
				start := findMember(main, "start")
				Expect(start.Scope).ToNot(BeNil())
				Expect(scopeNodeRefs(*start.Scope)).To(ContainElement(setupNode.Key))
			},
		)

		It("Should compile standalone expression to IR node", func(ctx SpecContext) {
			source := `
			sequence main {
			    stage start {
			        1 + 2
			    }
			}
			inline stage {
			    inline main
			}`
			parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
			inter, diagnostics := text.Analyze(ctx, parsedText, NewRoot(nil))
			Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())

			exprNodes := lo.Filter(inter.Nodes, func(n ir.Node, _ int) bool {
				return strings.HasPrefix(n.Type, "expression_")
			})
			Expect(exprNodes).To(HaveLen(1))
			exprNode := exprNodes[0]
			Expect(exprNode.Outputs).To(HaveLen(1))
			Expect(exprNode.Outputs[0].Type.Kind).To(Equal(types.KindI64))

			main := findTopLevelScope(inter, "main")
			start := findMember(main, "start")
			Expect(start.Scope).ToNot(BeNil())
			Expect(scopeNodeRefs(*start.Scope)).To(ContainElement(exprNode.Key))
		})

		It(
			"Should reject void functions mid-chain in flow statements",
			func(ctx SpecContext) {
				resolver := []symbol.Symbol{
					{
						Name: "counter",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.U32()),
						ID:   10201,
					},
					{
						Name: "trigger",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.U8()),
						ID:   10202,
					},
				}
				source := `
			func increment(ch chan u32) {
			    ch = ch + 1
			}

			sequence main {
			    stage first {
			        trigger => increment(ch=counter) => next
			    }
			    stage second {}
			}
			inline stage {
			    inline main
			}`
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				_, diagnostics := text.Analyze(
					ctx,
					parsedText,
					NewRoot(nil, resolver...),
				)
				Expect(diagnostics.Ok()).To(BeFalse())
				Expect(diagnostics.String()).To(ContainSubstring("has no output"))
			},
		)

		It(
			"Should place a single-invocation step's node in its stage's first phase",
			func(ctx SpecContext) {
				source := `
			func initialize() u8 {
			    return 1
			}

			sequence main {
			    stage start {
			        initialize()
			    }
			}
			inline stage {
			    inline main
			}`
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				inter, diagnostics := text.Analyze(ctx, parsedText, NewRoot(nil))
				Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())

				initNode := findNodeByType(inter.Nodes, "initialize")
				Expect(initNode.Inputs).To(BeEmpty())

				main := findTopLevelScope(inter, "main")
				start := findMember(main, "start")
				Expect(start.Scope).ToNot(BeNil())
				Expect(start.Scope.Mode).To(Equal(ir.ScopeModeParallel))
				Expect(start.Scope.Strata).ToNot(BeEmpty())
				Expect(scopeNodeRefs(*start.Scope)).To(ContainElement(initNode.Key))
			},
		)
	})

	Describe("Authority Analysis", func() {
		It(
			"Should include authority input in IR with simple form",
			func(ctx SpecContext) {
				resolver := []symbol.Symbol{
					{
						Name: "valve",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F64()),
						ID:   100,
					},
				}
				source := `
			authority 200

			func a() f64 {
			    return 0.0
			}
			a() -> valve`
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				inter, diagnostics := text.Analyze(
					ctx,
					parsedText,
					NewRoot(nil, resolver...),
				)
				Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())
				Expect(inter.Authorities.Default).ToNot(BeNil())
				Expect(*inter.Authorities.Default).To(Equal(uint8(200)))
			},
		)

		It("Should include per-channel authority overrides", func(ctx SpecContext) {
			resolver := []symbol.Symbol{
				{
					Name: "valve",
					Kind: symbol.KindChannel,
					Type: types.Chan(types.F64()),
					ID:   100,
				},
				{
					Name: "vent",
					Kind: symbol.KindChannel,
					Type: types.Chan(types.F64()),
					ID:   200,
				},
			}
			source := `
			authority (
			    200
			    valve 100
			    vent 150
			)

			func a() f64 {
			    return 0.0
			}
			a() -> valve`
			parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
			inter, diagnostics := text.Analyze(
				ctx,
				parsedText,
				NewRoot(nil, resolver...),
			)
			Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())
			Expect(inter.Authorities.Default).ToNot(BeNil())
			Expect(*inter.Authorities.Default).To(Equal(uint8(200)))
			Expect(inter.Authorities.Channels).To(HaveLen(2))
			Expect(inter.Authorities.Channels[100]).To(Equal(uint8(100)))
			Expect(inter.Authorities.Channels[200]).To(Equal(uint8(150)))
		})

		It("Should report error for authority after function", func(ctx SpecContext) {
			source := `
			func a() {}
			authority 200
			func b() {}
			a() -> b()`
			parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
			_, diagnostics := text.Analyze(ctx, parsedText, NewRoot(nil))
			Expect(diagnostics.Ok()).To(BeFalse())
			Expect(diagnostics.String()).To(ContainSubstring("before"))
		})
	})

	Describe("Computed initializers", func() {
		resolver := []symbol.Symbol{
			{
				Name: "trig",
				Kind: symbol.KindChannel,
				Type: types.Chan(types.U8()),
				ID:   100,
			},
			{
				Name: "log_ch",
				Kind: symbol.KindChannel,
				Type: types.Chan(types.String()),
				ID:   101,
			},
			{
				Name: "out",
				Kind: symbol.KindChannel,
				Type: types.Chan(types.I64()),
				ID:   102,
			},
			{
				Name: "flag",
				Kind: symbol.KindChannel,
				Type: types.Chan(types.Bool()),
				ID:   103,
			},
		}
		analyze := func(ctx SpecContext, source string) ir.IR {
			GinkgoHelper()
			parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
			inter, diagnostics := text.Analyze(
				ctx,
				parsedText,
				NewRoot(nil, resolver...),
			)
			Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())
			return inter
		}
		// initOf returns the node whose output feeds register's first feeder.
		initOf := func(inter ir.IR, register ir.Node) ir.Node {
			GinkgoHelper()
			for _, e := range inter.Edges {
				if e.Target.Node == register.Key && e.Target.Param == "f1" {
					return findNodeByKey(inter.Nodes, e.Source.Node)
				}
			}
			Fail("expected an initializer edge into " + register.Key)
			return ir.Node{}
		}
		edgeInto := func(inter ir.IR, node, param string) bool {
			for _, e := range inter.Edges {
				if e.Target.Node == node && e.Target.Param == param {
					return true
				}
			}
			return false
		}
		// orderOf returns the positions of the given keys within refs.
		orderOf := func(refs []string, keys ...string) []int {
			out := make([]int, len(keys))
			for i, key := range keys {
				out[i] = slices.Index(refs, key)
			}
			return out
		}

		It(
			"Should lower a top-level initializer as an entry node before its register",
			func(ctx SpecContext) {
				inter := analyze(ctx, `
			x := 1 + 2
			trig -> f"{x}" -> log_ch`)
				register := findNodeByType(inter.Nodes, "variable")
				f0 := MustBeOk(register.Inputs.Get("f0"))
				Expect(f0.Value).To(Equal(int64(0)))
				Expect(edgeInto(inter, register.Key, "f0")).To(BeFalse(),
					"the initial param must stay unedged so reset restores it")
				init := initOf(inter, register)
				Expect(init.Type).To(HavePrefix("expression_"))
				Expect(init.Inputs).To(BeEmpty())
				order := orderOf(scopeNodeRefs(inter.Root), init.Key, register.Key)
				Expect(order[0]).To(BeNumerically(">=", 0))
				Expect(order[0]).To(BeNumerically("<", order[1]))
				fmtNode := MustBeOk(lo.Find(inter.Nodes, func(n ir.Node) bool {
					return strings.HasPrefix(n.Type, "expression_") && n.Key != init.Key
				}))
				p := MustBeOk(fmtNode.Inputs.Get("x"))
				Expect(p.Type.Kind).To(Equal(types.KindVarRef))
				Expect(p.Type.Name).To(Equal(register.Key))
			},
		)

		It(
			"Should place a sequence initializer before its register in the strata",
			func(ctx SpecContext) {
				inter := analyze(ctx, `
			sequence main {
				k := 1 + 2
				k -> out
			}
			trig => main`)
				register := findNodeByType(inter.Nodes, "variable")
				init := initOf(inter, register)
				main := findTopLevelScope(inter, "main")
				Expect(main.Strata).To(HaveLen(1))
				Expect(scopeNodeRefs(main)).To(Equal([]string{init.Key, register.Key}))
			},
		)

		It(
			"Should place a stage initializer before its register",
			func(ctx SpecContext) {
				inter := analyze(ctx, `
			sequence main {
				stage s1 {
					k := 1 + 2
					k -> out
				}
			}
			trig => main`)
				register := findNodeByType(inter.Nodes, "variable")
				init := initOf(inter, register)
				s1 := findMember(findTopLevelScope(inter, "main"), "s1")
				refs := scopeNodeRefs(*s1.Scope)
				Expect(refs[:2]).To(Equal([]string{init.Key, register.Key}))
			},
		)

		It(
			"Should sample an earlier computed variable inside a later initializer",
			func(ctx SpecContext) {
				inter := analyze(ctx, `
			sequence main {
				x := 1 + 2
				y := x + 1
				y -> out
			}
			trig => main`)
				xReg := findNodeByKey(inter.Nodes, "var_x_0")
				yReg := findNodeByKey(inter.Nodes, "var_y_0")
				yInit := initOf(inter, yReg)
				p := MustBeOk(yInit.Inputs.Get("x"))
				Expect(p.Type.Kind).To(Equal(types.KindVarRef))
				Expect(p.Type.Name).To(Equal(xReg.Key))
				Expect(edgeInto(inter, yInit.Key, "x")).To(BeFalse(),
					"a sampled read must not wake the initializer")
			},
		)

		It(
			"Should lower a computed call input as a node fired by the trigger",
			func(ctx SpecContext) {
				inter := analyze(ctx, `
			import time
			func f(t i64 ns) {n u8} i64 ns {
				return t
			}
			trig -> f(time.now()) -> out`)
				call := findNodeByKey(inter.Nodes, "f_0")
				t := MustBeOk(call.Inputs.Get("t"))
				Expect(t.Type.Kind).To(Equal(types.KindVarRef))
				Expect(t.Value).To(Equal(int64(0)))
				arg := findNodeByKey(inter.Nodes, t.Type.Name)
				Expect(arg.Type).To(HavePrefix("expression_"))
				Expect(edgeInto(inter, arg.Key, ir.DefaultInputParam)).To(BeTrue(),
					"the trigger must fire the computed input")
				order := orderOf(scopeNodeRefs(inter.Root), arg.Key, call.Key)
				Expect(order[0]).To(BeNumerically(">=", 0))
				Expect(order[0]).To(BeNumerically("<", order[1]),
					"the input must run before the call in a pass")
			},
		)

		It(
			"Should lower a routed call's computed input as a node fired by the branch",
			func(ctx SpecContext) {
				inter := analyze(ctx, `
			import time
			func f(t i64 ns) {} i64 ns {
				return t
			}
			flag -> select() -> {
				true: f(time.now()) -> out
			}`)
				call := findNodeByKey(inter.Nodes, "f_0")
				t := MustBeOk(call.Inputs.Get("t"))
				Expect(t.Type.Kind).To(Equal(types.KindVarRef))
				arg := findNodeByKey(inter.Nodes, t.Type.Name)
				Expect(arg.Type).To(HavePrefix("expression_"))
				Expect(edgeInto(inter, arg.Key, ir.DefaultInputParam)).To(BeTrue(),
					"the branch must fire the computed input")
			},
		)

		It(
			"Should lower a copy of a computed variable as a computed initializer",
			func(ctx SpecContext) {
				inter := analyze(ctx, `
			import time
			x := time.now()
			y := x
			trig -> f"{y}" -> log_ch`)
				yReg := findNodeByKey(inter.Nodes, "var_y_0")
				init := initOf(inter, yReg)
				Expect(init.Type).To(HavePrefix("expression_"))
				p := MustBeOk(init.Inputs.Get("x"))
				Expect(p.Type.Kind).To(Equal(types.KindVarRef))
				Expect(p.Type.Name).To(Equal("var_x_0"))
			},
		)

		It(
			"Should stamp a var ref with the typed zero on a triggered read",
			func(ctx SpecContext) {
				inter := analyze(ctx, `
			sequence main {
				k := 1 + 2
				stage s1 {
					trig -> k -> out
				}
			}
			trig => main`)
				register := findNodeByType(inter.Nodes, "variable")
				read := findNodeByKey(inter.Nodes, "read_k_0")
				p := MustBeOk(read.Inputs.Get("value"))
				Expect(p.Type.Kind).To(Equal(types.KindVarRef))
				Expect(p.Type.Name).To(Equal(register.Key))
				Expect(p.Value).To(Equal(int64(0)))
			},
		)
	})

	Describe("Compile", func() {
		It("Should compile a simple arc program to WebAssembly", func(ctx SpecContext) {
			resolver := []symbol.Symbol{
				{
					Name: "in",
					Kind: symbol.KindChannel,
					Type: types.Chan(types.I64()),
					ID:   100,
				},
			}
			source := `
			func adder() {a i64} i64 {
			    return a
			}

			func print() {}

			in -> adder() -> print()`
			parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
			ir, diagnostics := text.Analyze(ctx, parsedText, NewRoot(nil, resolver...))
			Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())

			module := MustSucceed(compiler.Compile(ctx, ir))
			Expect(module.WASM).ToNot(BeEmpty())
		})

		It(
			"Should compile a read of a computed top-level initializer",
			func(ctx SpecContext) {
				resolver := []symbol.Symbol{
					{
						Name: "trig",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.U8()),
						ID:   100,
					},
					{
						Name: "log_ch",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.String()),
						ID:   101,
					},
				}
				source := `
			x := 1 + 2
			trig -> f"{x}" -> log_ch`
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				ir, diagnostics := text.Analyze(
					ctx,
					parsedText,
					NewRoot(nil, resolver...),
				)
				Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())
				module := MustSucceed(compiler.Compile(ctx, ir))
				Expect(module.WASM).ToNot(BeEmpty())
			},
		)

		It(
			"Should reject a function body reading a variable whose initializer is not a constant",
			func(ctx SpecContext) {
				resolver := []symbol.Symbol{
					{
						Name: "trig",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.U8()),
						ID:   100,
					},
					{
						Name: "out",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.I64()),
						ID:   102,
					},
				}
				source := `
			k := 1 + 2
			func rd() {n u8} i64 { return k }
			trig -> rd() -> out`
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				_, diagnostics := text.Analyze(
					ctx,
					parsedText,
					NewRoot(nil, resolver...),
				)
				Expect(diagnostics.String()).To(ContainSubstring(
					"3:33 error [E2006]: not a constant: cannot read 'k': its initializer is not a " +
						"compile-time constant",
				))
			},
		)

		It(
			"Should fold a never-reassigned top-level variable into a function body",
			func(ctx SpecContext) {
				resolver := []symbol.Symbol{
					{
						Name: "trig",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.U8()),
						ID:   100,
					},
					{
						Name: "out",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.I64()),
						ID:   102,
					},
				}
				source := `
			k i64 := 5
			func rd() {n u8} i64 { return k }
			trig -> rd() -> out`
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				ir, diagnostics := text.Analyze(
					ctx,
					parsedText,
					NewRoot(nil, resolver...),
				)
				Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())
				module := MustSucceed(compiler.Compile(ctx, ir))
				Expect(module.WASM).ToNot(BeEmpty())
			},
		)

		It(
			"Should compile a function-only program with no flow statement",
			func(ctx SpecContext) {
				// A function declaration compiles and exports to WASM on its own,
				// without being referenced by a flow node. This includes multi-input
				// functions, which cannot be expressed as a runnable flow node at all
				// (a flow node receives a single upstream value). Callers that invoke
				// the exported function directly (e.g. the C++ runtime test harness)
				// rely on this instead of scaffolding an unconnected flow node.
				source := `func pow_ff() {base f64, exp f64} f64 { return base ^ exp }`
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				ir, diagnostics := text.Analyze(ctx, parsedText, NewRoot(nil))
				Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())

				module := MustSucceed(compiler.Compile(ctx, ir))
				Expect(module.WASM).ToNot(BeEmpty())
			},
		)

		It(
			"Should compile function with channel input param assigned to intermediate variable",
			func(ctx SpecContext) {
				// This is the exact user pattern that was failing:
				// sp := set_point (where set_point is a chan f32 input param)
				resolver := []symbol.Symbol{
					{
						Name: "virt_1",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F32()),
						ID:   10025,
					},
					{
						Name: "alarm_out",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.U8()),
						ID:   10026,
					},
				}
				source := `
			func tolerance_alarm(
			    tolerance_upper f32,
			    tolerance_lower f32,
			    set_point chan f32,
			    samples i64,
			) {value f32} u8 {
			    count i64 $= 0
			    sp := set_point

			    if value >= (sp + tolerance_upper) {
			        count = count + 1
			    } else if value <= (sp - tolerance_lower) {
			        count = count + 1
			    } else {
			        count = 0
			    }

			    if count >= samples {
			        return 1
			    }
			    return 0
			}

			virt_1 -> tolerance_alarm(
			    tolerance_upper = 200.0,
			    tolerance_lower = 0.0,
			    set_point = virt_1,
			    samples = 10
			) -> alarm_out`
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				ir, diagnostics := text.Analyze(
					ctx,
					parsedText,
					NewRoot(nil, resolver...),
				)
				Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())
				Expect(ir.Nodes).To(HaveLen(3))
				Expect(ir.Nodes[1].Channels.Read).To(HaveLen(1))
				Expect(ir.Nodes[1].Channels.Read).To(HaveKey(uint32(10025)))

				module := MustSucceed(compiler.Compile(ctx, ir))
				Expect(module.WASM).ToNot(BeEmpty())
			},
		)

		It(
			"Should compile function with channel input param assigned to intermediate variable and written to",
			func(ctx SpecContext) {
				// Test that writing to an intermediate variable correctly tracks the
				// channel:
				//
				// out := output (input param with channel type)
				// out = value * 2.0 (write to channel through intermediate variable)
				resolver := []symbol.Symbol{
					{
						Name: "input_ch",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F32()),
						ID:   10100,
					},
					{
						Name: "write_target",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F32()),
						ID:   10200,
					},
					{
						Name: "sink_ch",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.U8()),
						ID:   10300,
					},
				}
				source := `
			func writer(output chan f32) {value f32} u8 {
			    out := output
			    out = value * 2.0
			    return 0
			}

			input_ch -> writer(output=write_target) -> sink_ch`
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				ir, diagnostics := text.Analyze(
					ctx,
					parsedText,
					NewRoot(nil, resolver...),
				)
				Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())
				Expect(ir.Nodes).To(HaveLen(3))

				// The writer function node should have write_target (200) in
				// Channels.Write NOT the intermediate variable's ID
				writerNode := ir.Nodes[1]
				Expect(writerNode.Type).To(Equal("writer"))
				Expect(writerNode.Channels.Write).To(HaveLen(1))
				Expect(writerNode.Channels.Write).To(HaveKey(uint32(10200)))

				module := MustSucceed(compiler.Compile(ctx, ir))
				Expect(module.WASM).ToNot(BeEmpty())
			},
		)

		It(
			"Should compile function with global channel assigned to intermediate variable and written to",
			func(ctx SpecContext) {
				// Test that writing through an alias of a global channel correctly
				// tracks the channel
				//
				// out := output (global channel)
				// out = value * 3.0 (write to channel through alias)
				resolver := []symbol.Symbol{
					{
						Name: "input_ch",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F32()),
						ID:   10110,
					},
					{
						Name: "output_ch",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F32()),
						ID:   10210,
					},
					{
						Name: "sink_ch",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.U8()),
						ID:   10310,
					},
				}
				source := `
			func writer() {value f32} u8 {
			    out := output_ch
			    out = value * 3.0
			    return 0
			}

			input_ch -> writer() -> sink_ch`
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				ir, diagnostics := text.Analyze(
					ctx,
					parsedText,
					NewRoot(nil, resolver...),
				)
				Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())
				Expect(ir.Nodes).To(HaveLen(3))

				writerNode := ir.Nodes[1]
				Expect(writerNode.Type).To(Equal("writer"))
				Expect(writerNode.Channels.Write).To(HaveLen(1))
				Expect(writerNode.Channels.Write).To(HaveKey(uint32(10210)))

				module := MustSucceed(compiler.Compile(ctx, ir))
				Expect(module.WASM).ToNot(BeEmpty())
			},
		)
	})

	Describe("ExecContext", func() {
		It(
			"Should lower a WASM-only call in a flow as an expression node",
			func(ctx SpecContext) {
				resolver := []symbol.Symbol{
					{
						Name: "label",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.String()),
						ID:   10042,
					},
					{
						Name: "count",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.I64()),
						ID:   10043,
					},
				}
				source := `len(label) -> count`
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				inter, diagnostics := text.Analyze(
					ctx,
					parsedText,
					NewRoot(nil, resolver...),
				)
				Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())
				Expect(inter.Nodes).To(HaveLen(3))
				exprNode := findNodeByType(inter.Nodes, "expression_0")
				Expect(exprNode.Outputs[0].Type).To(Equal(types.I64()))
				Expect(
					exprNode.Channels.Read,
				).To(HaveKeyWithValue(uint32(10042), "label"))
				Expect(inter.Functions).To(HaveLen(1))
				Expect(inter.Functions[0].Key).To(Equal("expression_0"))
				Expect(inter.Functions[0].Body.AST).To(
					BeAssignableToTypeOf(&parser.FunctionContext{}),
				)
			},
		)

		DescribeTable(
			"Should lower math.abs at the head of a flow as an expression node",
			func(ctx SpecContext, source string, reads map[uint32]string) {
				resolver := []symbol.Symbol{
					{
						Name: "ch_a",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F32()),
						ID:   10050,
					},
					{
						Name: "ch_b",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F32()),
						ID:   10051,
					},
					{
						Name: "sink",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F32()),
						ID:   10052,
					},
				}
				parsedText := MustSucceed(
					text.Parse(text.Text{Raw: "import math\n" + source}),
				)
				inter, diagnostics := text.Analyze(
					ctx,
					parsedText,
					NewRoot(nil, resolver...),
				)
				Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())
				exprNode := findNodeByType(inter.Nodes, "expression_0")
				Expect(exprNode.Outputs[0].Type).To(Equal(types.F32()))
				Expect(exprNode.Channels.Read).To(Equal(reads))
			},
			Entry("a channel",
				"math.abs(ch_a) -> sink",
				map[uint32]string{10050: "ch_a"}),
			Entry("a channel expression",
				"math.abs(ch_a + ch_b) -> sink",
				map[uint32]string{10050: "ch_a", 10051: "ch_b"}),
		)

		It(
			"Should lower time.format with a nested call as an expression node",
			func(ctx SpecContext) {
				resolver := []symbol.Symbol{
					{
						Name: "start_cmd",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.U8()),
						ID:   10044,
					},
					{
						Name: "msg_ch",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.String()),
						ID:   10045,
					},
				}
				source := `
				import time
				start_cmd -> time.format(time.now()) -> msg_ch`
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				inter, diagnostics := text.Analyze(
					ctx,
					parsedText,
					NewRoot(nil, resolver...),
				)
				Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())
				exprNode := findNodeByType(inter.Nodes, "expression_0")
				Expect(exprNode.Inputs).To(BeEmpty())
				Expect(exprNode.Outputs[0].Type).To(Equal(types.String()))
				Expect(inter.Functions).To(HaveLen(1))
				Expect(inter.Functions[0].Key).To(Equal("expression_0"))
				module := MustSucceed(compiler.Compile(ctx, inter))
				Expect(module.WASM).ToNot(BeEmpty())
			},
		)

		It(
			"Should lower time.format with a format as an expression node",
			func(ctx SpecContext) {
				resolver := []symbol.Symbol{
					{
						Name: "start_cmd",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.U8()),
						ID:   10044,
					},
					{
						Name: "msg_ch",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.String()),
						ID:   10045,
					},
				}
				source := `
				import time
				start_cmd -> time.format(time.now(), "%H:%M:%S") -> msg_ch`
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				inter, diagnostics := text.Analyze(
					ctx,
					parsedText,
					NewRoot(nil, resolver...),
				)
				Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())
				exprNode := findNodeByType(inter.Nodes, "expression_0")
				Expect(exprNode.Inputs).To(BeEmpty())
				Expect(exprNode.Outputs[0].Type).To(Equal(types.String()))
				module := MustSucceed(compiler.Compile(ctx, inter))
				Expect(module.WASM).ToNot(BeEmpty())
			},
		)

		It("Should allow a flow function in a flow statement", func(ctx SpecContext) {
			resolver := []symbol.Symbol{
				{
					Name: "sensor",
					Kind: symbol.KindChannel,
					Type: types.Chan(types.I32()),
					ID:   10042,
				},
			}
			source := `
			func print() {
			}

			sensor -> print()
			`
			parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
			_, diagnostics := text.Analyze(ctx, parsedText, NewRoot(nil, resolver...))
			Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())
		})

		It(
			"Should allow an ExecBoth user function in a flow statement",
			func(ctx SpecContext) {
				resolver := []symbol.Symbol{
					{
						Name: "sensor",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.I32()),
						ID:   10042,
					},
				}
				source := `
			func handler() {
			}

			sensor -> handler()
			`
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				_, diagnostics := text.Analyze(
					ctx,
					parsedText,
					NewRoot(nil, resolver...),
				)
				Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())
			},
		)

		It(
			"Should allow a flow-only STL function in a flow statement",
			func(ctx SpecContext) {
				resolver := []symbol.Symbol{
					{
						Name: "sensor",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.U8()),
						ID:   10042,
					},
				}
				source := `
			func print() {
			}

			interval(100ms) -> print()
			`
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				_, diagnostics := text.Analyze(
					ctx,
					parsedText,
					NewRoot(nil, resolver...),
				)
				Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())
			},
		)

		It(
			"Should allow an ExecBoth STL function (time.now) in a flow statement",
			func(ctx SpecContext) {
				resolver := []symbol.Symbol{
					{
						Name: "sensor",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.U8()),
						ID:   10042,
					},
					{
						Name: "ts_out",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.TimeStamp()),
						ID:   10043,
					},
				}
				source := `
			import time
			interval(100ms) -> time.now() -> ts_out
			`
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				_, diagnostics := text.Analyze(
					ctx,
					parsedText,
					NewRoot(nil, resolver...),
				)
				Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())
			},
		)

		It(
			"Should omit inputs on an STL ExecBoth node whose upstream is a trigger",
			func(ctx SpecContext) {
				bothType := types.Function(types.FunctionProperties{
					Inputs: types.Params{
						{Name: "key_or_name", Type: types.String()},
						{Name: "message", Type: types.String()},
						{Name: "variant", Type: types.String()},
					},
				})
				mod := &symbol.Symbol{Name: "stub", Kind: symbol.KindModule}
				mod.AddChild(&symbol.Symbol{
					Name: "both",
					Kind: symbol.KindFunction,
					Exec: symbol.ExecBoth,
					Type: bothType,
				})
				root := NewRoot(nil, symbol.Symbol{
					Name: "sensor",
					Kind: symbol.KindChannel,
					Type: types.Chan(types.U8()),
					ID:   100,
				})
				root.Parent.AddChild(mod)
				source := `import stub
sensor -> stub.both(key_or_name="x", message="y", variant="info")`
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				inter, diags := text.Analyze(ctx, parsedText, root)
				Expect(diags.Ok()).To(BeTrue(), diags.String())
				n := findNodeByType(inter.Nodes, "stub.both")
				Expect(n.Inputs).To(HaveLen(3))
			},
		)

		It(
			"Should keep inputs on a user-defined function in a flow statement",
			func(ctx SpecContext) {
				resolver := []symbol.Symbol{
					{
						Name: "sensor",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.U8()),
						ID:   100,
					},
				}
				source := `
			func handler() {x u8} {
			}
			sensor -> handler()
			`
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				inter, diags := text.Analyze(ctx, parsedText, NewRoot(nil, resolver...))
				Expect(diags.Ok()).To(BeTrue(), diags.String())
				n := findNodeByType(inter.Nodes, "handler")
				Expect(n.Inputs).To(HaveLen(1))
				Expect(n.Inputs[0].Name).To(Equal("x"))
			},
		)

		It(
			"Should keep inputs on an ExecFlow STL node in a flow statement",
			func(ctx SpecContext) {
				sinkType := types.Function(types.FunctionProperties{
					Inputs: types.Params{{Name: "value", Type: types.U8()}},
				})
				mod := &symbol.Symbol{Name: "stub", Kind: symbol.KindModule}
				mod.AddChild(&symbol.Symbol{
					Name:    "sink",
					Kind:    symbol.KindFunction,
					Exec:    symbol.ExecFlow,
					Type:    sinkType,
					Trigger: symbol.TriggerInput("value"),
				})
				root := NewRoot(nil, symbol.Symbol{
					Name: "sensor",
					Kind: symbol.KindChannel,
					Type: types.Chan(types.U8()),
					ID:   100,
				})
				root.Parent.AddChild(mod)
				source := `import stub
sensor -> stub.sink()`
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				inter, diags := text.Analyze(ctx, parsedText, root)
				Expect(diags.Ok()).To(BeTrue(), diags.String())
				n := findNodeByType(inter.Nodes, "stub.sink")
				Expect(n.Inputs).To(HaveLen(1))
				Expect(n.Inputs[0].Name).To(Equal("value"))
			},
		)

		It(
			"Should allow time.now() to write into a plain i64 channel",
			func(ctx SpecContext) {
				resolver := []symbol.Symbol{
					{
						Name: "int_out",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.I64()),
						ID:   10044,
					},
				}
				source := `
			import time
			interval(100ms) -> time.now() -> int_out
			`
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				_, diagnostics := text.Analyze(
					ctx,
					parsedText,
					NewRoot(nil, resolver...),
				)
				Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())
			},
		)

		It(
			"Should reject a flow-only function called in a func body at analysis time",
			func(ctx SpecContext) {
				resolver := []symbol.Symbol{
					{
						Name: "sensor",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.U8()),
						ID:   10042,
					},
				}
				source := `
			func test() {
				interval()
			}

			sensor -> test()
			`
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				_, diagnostics := text.Analyze(
					ctx,
					parsedText,
					NewRoot(nil, resolver...),
				)
				Expect(diagnostics.Ok()).To(BeFalse())
				Expect(
					diagnostics.Errors()[0].Message,
				).To(ContainSubstring("cannot be called inside a func block"))
			},
		)
	})
})

var _ = Describe("Module constants in node params", func() {
	It(
		"Should store a constant function input as its encoded value",
		func(ctx SpecContext) {
			root := symbol.NewRoot(nil, append(stl.NewSymbols(), &symbol.Symbol{
				Name: "x",
				Kind: symbol.KindChannel,
				Type: types.Chan(types.F64()),
				ID:   1,
			}))
			inter, diags := text.Analyze(ctx, MustSucceed(text.Parse(text.Text{Raw: `
		import math
		func f(a f64) {v f64} f64 {
			return a
		}
		x -> f(a=-math.inf)`})), root)
			Expect(diags.Ok()).To(BeTrue(), diags.String())
			var values []any
			for _, n := range inter.Nodes {
				if n.Type == "f" {
					values = append(values, MustBeOk(n.Inputs.Get("a")).Value)
				}
			}
			Expect(values).To(Equal([]any{"-Infinity"}))
		},
	)
})

var _ = Describe("Sequences and stages with parameters", func() {
	resolver := []symbol.Symbol{
		{
			Name: "start",
			Kind: symbol.KindChannel,
			Type: types.Chan(types.U8()),
			ID:   101,
		},
		{
			Name: "pressure",
			Kind: symbol.KindChannel,
			Type: types.Chan(types.F64()),
			ID:   102,
		},
		{
			Name: "valve",
			Kind: symbol.KindChannel,
			Type: types.Chan(types.F64()),
			ID:   103,
		},
		{
			Name: "valve_b",
			Kind: symbol.KindChannel,
			Type: types.Chan(types.F64()),
			ID:   104,
		},
		{
			Name: "label",
			Kind: symbol.KindChannel,
			Type: types.Chan(types.String()),
			ID:   105,
		},
		{
			Name: "tank_pt",
			Kind: symbol.KindChannel,
			Type: types.Chan(types.F64()),
			ID:   106,
		},
		{
			Name: "abort_cmd",
			Kind: symbol.KindChannel,
			Type: types.Chan(types.U8()),
			ID:   107,
		},
		{
			Name: "vent_vlv_cmd",
			Kind: symbol.KindChannel,
			Type: types.Chan(types.U8()),
			ID:   108,
		},
	}
	const declaration = `
		sequence main(limit f64, out chan f64) {
			stage press {
				1.0 -> out
				pressure > limit => next
			}
			stage vent {
				0.0 -> out
			}
		}
	`
	// faulty is a declaration with an error that only the lowering reports.
	const (
		faulty = `
		func scale(k f64) {v f64} f64 {
			return v * k
		}
		sequence main(src chan f64, out chan f64) {
			stage run {
				pressure -> scale(k=src) -> out
			}
		}
	`
		faultyMessage = "input value for 'k' cannot be a channel"
	)
	analyze := func(ctx SpecContext, source string) ir.IR {
		GinkgoHelper()
		parsed := MustSucceed(text.Parse(text.Text{Raw: source}))
		inter, diagnostics := text.Analyze(ctx, parsed, NewRoot(nil, resolver...))
		Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())
		return inter
	}
	// nodesOf returns the nodes of inter that scope holds, at any depth.
	var nodesOf func(inter ir.IR, scope ir.Scope) []ir.Node
	nodesOf = func(inter ir.IR, scope ir.Scope) []ir.Node {
		var nodes []ir.Node
		members := slices.Concat(slices.Concat(scope.Strata...), scope.Steps)
		for _, m := range members {
			if m.Scope != nil {
				nodes = append(nodes, nodesOf(inter, *m.Scope)...)
				continue
			}
			nodes = append(nodes, findNodeByKey(inter.Nodes, *m.NodeKey))
		}
		return nodes
	}
	keysOf := func(inter ir.IR, scope ir.Scope) []string {
		return lo.Map(nodesOf(inter, scope), func(n ir.Node, _ int) string {
			return n.Key
		})
	}

	DescribeTable(
		"Should report a body that runs in place with no inline, with the fix",
		func(ctx SpecContext, source, message, fixed string) {
			parsed := MustSucceed(text.Parse(text.Text{Raw: source}))
			_, diagnostics := text.Analyze(ctx, parsed, NewRoot(nil, resolver...))
			found := lo.Filter(
				*diagnostics,
				func(d xdiagnostics.Diagnostic, _ int) bool {
					return d.Code == codes.InlineRequired.Code
				},
			)
			Expect(found).To(HaveLen(1), diagnostics.String())
			d := found[0]
			Expect(d.Message).To(Equal("missing inline: " + message))
			Expect(d.Fixes).To(HaveLen(1))
			Expect(d.Fixes[0].Title).To(Equal("Add inline"))
			Expect(applyFix(source, d.Fixes[0])).To(Equal(fixed))
			analyze(ctx, fixed)
		},
		Entry("an anonymous stage after an arrow",
			"start => stage {\n1.0 -> valve\n}",
			"an anonymous stage needs inline",
			"start => inline stage {\n1.0 -> valve\n}"),
		Entry("an anonymous sequence after an arrow",
			"start => sequence {\n1.0 -> valve\n}",
			"an anonymous sequence needs inline",
			"start => inline sequence {\n1.0 -> valve\n}"),
		Entry("an anonymous stage that is a step",
			"sequence outer {\n    stage {\n1.0 -> valve\n}\n}\nstart => outer",
			"an anonymous stage needs inline",
			"sequence outer {\n    inline stage {\n1.0 -> valve\n}\n}\nstart => outer"),
		Entry("an anonymous sequence in a stage",
			"stage outer {\n    sequence {\n1.0 -> valve\n}\n}\nstart => outer",
			"an anonymous sequence needs inline",
			"stage outer {\n    inline sequence {\n1.0 -> valve\n}\n}\nstart => outer"),
		Entry("an anonymous stage at the top level",
			"stage {\n1.0 -> valve\n}",
			"an anonymous stage needs inline",
			"inline stage {\n1.0 -> valve\n}"),
		Entry(
			"an anonymous stage in a routing table entry",
			"start == 1 -> select() -> {\n    true: stage {\n1.0 -> valve\n}\n}",
			"an anonymous stage needs inline",
			"start == 1 -> select() -> {\n    true: inline stage {\n1.0 -> valve\n}\n}",
		),
		Entry(
			"the name of a stage with no arrow",
			"stage plain {\n1.0 -> valve\n}\nstage outer {\n    plain\n}\nstart => outer",
			"'plain' needs a trigger or inline",
			"stage plain {\n1.0 -> valve\n}\nstage outer {\n    inline plain\n}\n"+
				"start => outer",
		),
		Entry("a call with no arrow",
			declaration+"sequence outer {\n    main(50.0, valve)\n}\nstart => outer",
			"'main' needs a trigger or inline",
			declaration+"sequence outer {\n    inline main(50.0, valve)\n}\n"+
				"start => outer"),
		Entry("a call that takes a step of the sequence that holds it",
			"stage watch(target stage) {\n    tank_pt > 500 => target\n}\n\n"+
				"sequence main {\n    stage press {\n"+
				"        abort_cmd => watch(vent)\n    }\n"+
				"    stage vent {\n        1 -> vent_vlv_cmd\n    }\n}\n"+
				"start => main",
			"'watch' needs inline to take the step 'vent'",
			"stage watch(target stage) {\n    tank_pt > 500 => target\n}\n\n"+
				"sequence main {\n    stage press {\n"+
				"        abort_cmd => inline watch(vent)\n    }\n"+
				"    stage vent {\n        1 -> vent_vlv_cmd\n    }\n}\n"+
				"start => main"),
		Entry("a call that takes a step through a parameter",
			"stage watch(target stage) {\n    tank_pt > 500 => target\n}\n"+
				"stage outer(t stage) {\n    abort_cmd => watch(t)\n}\n"+
				"sequence main {\n    stage press {\n"+
				"        inline outer(vent)\n    }\n"+
				"    stage vent {\n        1 -> vent_vlv_cmd\n    }\n}\n"+
				"start => main",
			"'watch' needs inline to take the step 'vent'",
			"stage watch(target stage) {\n    tank_pt > 500 => target\n}\n"+
				"stage outer(t stage) {\n    abort_cmd => inline watch(t)\n}\n"+
				"sequence main {\n    stage press {\n"+
				"        inline outer(vent)\n    }\n"+
				"    stage vent {\n        1 -> vent_vlv_cmd\n    }\n}\n"+
				"start => main"),
	)

	DescribeTable("Should not ask for inline",
		func(ctx SpecContext, source string) {
			parsed := MustSucceed(text.Parse(text.Text{Raw: source}))
			_, diagnostics := text.Analyze(ctx, parsed, NewRoot(nil, resolver...))
			for _, d := range *diagnostics {
				Expect(d.Code).ToNot(Equal(codes.InlineRequired.Code), d.Message)
			}
		},
		Entry("on a named stage that a sequence declares",
			"sequence outer {\nstage press {\n1.0 -> valve\n}\n}\nstart => outer"),
		Entry("on a named sequence that a stage declares",
			"stage outer {\nsequence fill {\n1.0 -> valve\n}\n}\nstart => outer"),
		Entry("on a name after an arrow",
			"stage plain {\n1.0 -> valve\n}\nstart => plain"),
		Entry("on an export with no name", "export sequence {\n1.0 -> valve\n}"),
		Entry("on a stage with parameters and no name",
			"start => stage(limit f64) {\n1.0 -> valve\n}"),
	)

	DescribeTable("Should fix an empty parameter list",
		func(ctx SpecContext, parens string) {
			for _, body := range []string{
				"sequence main%s {\nstage press {\n1.0 -> valve\n}\n}\nstart => main",
				"stage main%s {\n1.0 -> valve\n}\nstart => main",
				"sequence outer {\nstage main%s {\n1.0 -> valve\n}\n}\nstart => outer",
			} {
				source, fixed := fmt.Sprintf(body, parens), fmt.Sprintf(body, "")
				parsed := MustSucceed(text.Parse(text.Text{Raw: source}))
				_, diagnostics := text.Analyze(ctx, parsed, NewRoot(nil, resolver...))
				found := lo.Filter(
					*diagnostics,
					func(d xdiagnostics.Diagnostic, _ int) bool {
						return d.Code == codes.BodyDeclaration.Code
					},
				)
				Expect(found).To(HaveLen(1), source)
				Expect(found[0].Message).To(Equal(
					"invalid stage or sequence declaration: " +
						"a parameter list cannot be empty",
				))
				Expect(found[0].Notes).To(HaveLen(1))
				Expect(found[0].Notes[0].Message).
					To(Equal("add a parameter or remove the parentheses"))
				Expect(found[0].Fixes).To(HaveLen(1))
				Expect(
					found[0].Fixes[0].Title,
				).To(Equal("Remove the empty parentheses"))
				Expect(applyFix(source, found[0].Fixes[0])).To(Equal(fixed))
				analyze(ctx, fixed)
			}
		},
		Entry("with nothing in the parentheses", "()"),
		Entry("with a space in the parentheses", "( )"),
		Entry("with spaces in the parentheses", "(    )"),
		Entry("with tabs in the parentheses", "(\t\t)"),
		Entry("with a new line in the parentheses", "(\n)"),
		Entry("with spaces and a new line in the parentheses", "(    \n  )"),
		Entry("with a space before the parentheses", " ()"),
		Entry("with spaces before and in the parentheses", "   (    )"),
		Entry("with a tab before the parentheses", "\t()"),
	)

	It("Should lower nothing at the declaration", func(ctx SpecContext) {
		parsed := MustSucceed(text.Parse(text.Text{Raw: `
			sequence main(limit f64, out chan f64) {
				high := limit * 2.0
				stage press {
					1.0 -> out
					pressure > high => next
				}
				stage vent {
					0.0 -> out
				}
			}
			stage hold(out chan f64) {
				0.0 -> out
			}
		`}))
		inter, diagnostics := text.Analyze(ctx, parsed, NewRoot(nil, resolver...))
		Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())
		Expect(inter.Nodes).To(BeEmpty())
		Expect(inter.Edges).To(BeEmpty())
		Expect(inter.Root.Strata).To(BeEmpty())
	})

	It("Should lower nothing at a declaration with a stage or sequence parameter", func(
		ctx SpecContext,
	) {
		inter := analyze(ctx, `
			stage watch(target stage, run sequence) {
				1.0 -> valve
			}
			sequence main(limit f64, target stage, run sequence) {
				stage press {
					pressure > limit => next
				}
				stage vent {
					0.0 -> valve
				}
			}
		`)
		Expect(inter.Nodes).To(BeEmpty())
		Expect(inter.Edges).To(BeEmpty())
		Expect(inter.Root.Strata).To(BeEmpty())
	})

	DescribeTable("Should report an error in a declaration one time",
		func(ctx SpecContext, source, message string) {
			parsed := MustSucceed(text.Parse(text.Text{Raw: source}))
			_, diagnostics := text.Analyze(ctx, parsed, NewRoot(nil, resolver...))
			Expect(diagnostics.Errors()).To(HaveLen(1), diagnostics.String())
			Expect(diagnostics.Errors()[0].Message).To(Equal(message))
		},
		Entry("with no call of a sequence", faulty, faultyMessage),
		Entry("with no call of a stage", `
			func scale(k f64) {v f64} f64 {
				return v * k
			}
			stage hold(src chan f64, out chan f64) {
				pressure -> scale(k=src) -> out
			}
		`, faultyMessage),
		Entry("with no call, for a target with no steps", `
			sequence empty {}
			sequence main(out chan f64) {
				stage run {
					0.0 -> out
					pressure > 5.0 => empty
				}
			}
		`, "empty sequence: sequence 'empty' has no steps"),
		Entry("with no use of a sequence with no parameters", `
			sequence empty {}
			sequence main {
				stage run {
					pressure > 5.0 => empty
				}
			}
		`, "empty sequence: sequence 'empty' has no steps"),
		Entry("with a call after the declaration", faulty+`
			start => main(valve, valve_b)
		`, faultyMessage),
		Entry("with a call before the declaration", `
			start => main(valve, valve_b)
		`+faulty, faultyMessage),
		Entry("with two calls", faulty+`
			start => main(valve, valve_b)
			start => main(valve_b, valve)
		`, faultyMessage),
	)

	It("Should add nothing to the program for a declaration with no call", func(
		ctx SpecContext,
	) {
		program := declaration + `
			start => main(50.0, valve)
		`
		alone := analyze(ctx, program)
		beside := analyze(ctx, program+`
			sequence watch(limit f64, out chan f64, id i64) {
				stage armed {
					f"id {id}" -> label
					pressure > limit => inline stage {
						1.0 -> out
					}
				}
			}
		`)
		keys := func(inter ir.IR) []string {
			return lo.Map(inter.Nodes, func(n ir.Node, _ int) string { return n.Key })
		}
		Expect(keys(beside)).To(Equal(keys(alone)))
		Expect(beside.Edges).To(Equal(alone.Edges))
		Expect(beside.Root).To(Equal(alone.Root))
	})

	It("Should record the channels of a declaration with no call on its symbol", func(
		ctx SpecContext,
	) {
		inter := analyze(ctx, declaration)
		main := MustSucceed(inter.Symbols.Resolve(ctx, "main"))
		Expect(main.Channels.Read).To(HaveKey(uint32(102)))
		Expect(main.Channels.Write).ToNot(HaveKey(uint32(103)))
		out := MustBeOk(lo.Find(main.Children(), func(s *symbol.Symbol) bool {
			return s.Name == "out"
		}))
		Expect(main.Channels.Write).To(HaveKey(uint32(out.ID)))
	})

	It("Should lower one copy for a use of a sequence with no parameters", func(
		ctx SpecContext,
	) {
		parsed := MustSucceed(text.Parse(text.Text{Raw: `
			sequence main(out chan f64) {
				stage vent {
					0.0 -> out
				}
			}
			sequence plain {
				stage vent {
					0.0 -> valve
				}
			}
			start => plain
		`}))
		inter, diagnostics := text.Analyze(ctx, parsed, NewRoot(nil, resolver...))
		Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())
		var keys []string
		for _, stratum := range inter.Root.Strata {
			for _, m := range stratum {
				if m.Scope != nil {
					keys = append(keys, m.Scope.Key)
				}
			}
		}
		Expect(keys).To(Equal([]string{"$plain_0"}))
		Expect(findTopLevelScope(inter, "plain").Activations).To(HaveLen(1))
	})

	It("Should lower each call to its own root scope", func(ctx SpecContext) {
		inter := analyze(ctx, declaration+`
			start => main(50.0, valve)
			start => main(80.0, valve_b)
		`)
		first := findTopLevelScope(inter, "$main_0")
		second := findTopLevelScope(inter, "$main_1")
		Expect(first.Mode).To(Equal(ir.ScopeModeSequential))
		Expect(first.Liveness).To(Equal(ir.LivenessGated))
		Expect(first.Activations).To(HaveLen(1))
		Expect(second.Activations).To(HaveLen(1))
		Expect(first.Activations[0].On).ToNot(Equal(second.Activations[0].On))
		Expect(keysOf(inter, first)).ToNot(BeEmpty())
		for _, key := range keysOf(inter, second) {
			Expect(keysOf(inter, first)).ToNot(ContainElement(key))
		}
	})

	DescribeTable("Should lower a declared copy of a body to one scope no flow starts",
		func(ctx SpecContext, source string, mode ir.ScopeMode) {
			scope := findTopLevelScope(analyze(ctx, source), "a")
			Expect(scope.Mode).To(Equal(mode))
			Expect(scope.Liveness).To(Equal(ir.LivenessGated))
			Expect(scope.Activations).To(BeEmpty())
		},
		Entry("a call of a sequence", declaration+`
			a := main(50.0, valve)
		`, ir.ScopeModeSequential),
		Entry("the name of a sequence", `
			sequence plain {
				stage vent {
					0.0 -> valve
				}
			}
			a := plain
		`, ir.ScopeModeSequential),
		Entry("a call of a stage", `
			stage vent(out chan f64) {
				0.0 -> out
			}
			a := vent(valve)
		`, ir.ScopeModeParallel),
		Entry("the name of a stage", `
			stage vent {
				0.0 -> valve
			}
			a := vent
		`, ir.ScopeModeParallel),
	)

	It("Should start the copy of a body that a variable names from each flow", func(
		ctx SpecContext,
	) {
		inter := analyze(ctx, declaration+`
			a := main(50.0, valve)
			start => a
			pressure > 80.0 => a
		`)
		scope := findTopLevelScope(inter, "a")
		Expect(scope.Liveness).To(Equal(ir.LivenessGated))
		Expect(scope.Activations).To(HaveLen(2))
		Expect(scope.Activations[0].On).ToNot(Equal(scope.Activations[1].On))
		scopes := lo.Filter(
			slices.Concat(inter.Root.Strata...),
			func(m ir.Member, _ int) bool { return m.Scope != nil },
		)
		Expect(scopes).To(HaveLen(1))
	})

	DescribeTable(
		"Should lower the copy of a body outside the body that declares the variable",
		func(ctx SpecContext, holder string) {
			inter := analyze(ctx, declaration+holder+`
				start => holder
			`)
			labels := lo.FilterMap(
				slices.Concat(inter.Root.Strata...),
				func(m ir.Member, _ int) (string, bool) {
					if m.Scope == nil {
						return "", false
					}
					return m.Scope.Label, true
				},
			)
			Expect(labels).To(ConsistOf("holder", "main"))
		},
		Entry("a stage", `
			stage holder {
				a := main(50.0, valve)
				pressure > 80.0 => a
			}
		`),
		Entry("a sequence", `
			sequence holder {
				a := main(50.0, valve)
				stage idle {
					pressure > 80.0 => a
				}
			}
		`),
	)

	It("Should start the copy of a body from a flow before the declaration", func(
		ctx SpecContext,
	) {
		inter := analyze(ctx, declaration+`
			start => holder
			a := main(50.0, valve)
			stage holder {
				pressure > 80.0 => a
			}
		`)
		Expect(findTopLevelScope(inter, "a").Activations).To(HaveLen(1))
	})

	It("Should start a variable from the body of a variable before it", func(
		ctx SpecContext,
	) {
		inter := analyze(ctx, declaration+`
			x := holder
			a := main(50.0, valve)
			sequence holder {
				stage idle {
					pressure > 80.0 => a
				}
			}
			start => x
		`)
		Expect(findTopLevelScope(inter, "a").Activations).To(HaveLen(1))
	})

	DescribeTable(
		"Should start the copy of a body again from its own variable as a step",
		func(ctx SpecContext, target, holder, step string) {
			scope := findTopLevelScope(analyze(ctx, declaration+`
				a := cycle
				sequence cycle {
					stage idle {
						pressure > 80.0 => `+target+`
					}
				}
				start => a
			`), holder)
			Expect(scope.Activations).To(HaveLen(1))
			Expect(scope.Transitions).To(HaveLen(1))
			Expect(
				scope.Transitions[0].Target.Variant,
			).To(Equal(ir.StepTarget{Key: step}))
		},
		Entry("at the top", "a", "run", "$a_0"),
		Entry("at a stage", "a.idle", "a", "idle"),
	)

	It(
		"Should give each variable of one name that two stages declare its own scope",
		func(
			ctx SpecContext,
		) {
			inter := analyze(ctx, declaration+`
			sequence holder {
				stage one {
					a := main(50.0, valve)
					pressure > 80.0 => a
				}
				stage two {
					a := main(60.0, valve)
					pressure > 90.0 => a
				}
			}
			start => holder
		`)
			copies := lo.Filter(
				slices.Concat(inter.Root.Strata...),
				func(m ir.Member, _ int) bool {
					return m.Scope != nil && strings.HasPrefix(m.Scope.Label, "main[")
				},
			)
			Expect(copies).To(HaveLen(2))
			Expect(copies[0].Scope.Label).To(Equal("main[holder.one.a]"))
			Expect(copies[1].Scope.Label).To(Equal("main[holder.two.a]"))
			Expect(copies[0].Scope.Key).ToNot(Equal(copies[1].Scope.Key))
			Expect(copies[0].Scope.Activations).To(HaveLen(1))
			Expect(copies[1].Scope.Activations).To(HaveLen(1))
		},
	)

	DescribeTable("Should start a new copy of a sequence at the stage after inline",
		func(ctx SpecContext, lines, holder string, start []string) {
			top := findTopLevelScope(analyze(ctx, declaration+`
				a := main(50.0, valve)
			`+lines), holder)
			copies := lo.FilterMap(
				slices.Concat(append(top.Strata, top.Steps)...),
				func(m ir.Member, _ int) (ir.Scope, bool) {
					if m.Scope == nil || m.Scope.Label != "main" {
						return ir.Scope{}, false
					}
					return *m.Scope, true
				},
			)
			Expect(copies).To(HaveLen(1))
			Expect(copies[0].Start).To(Equal(start))
			Expect(copies[0].Steps).To(HaveLen(2))
		},
		Entry("in a stage", `
			stage holder {
				inline a.vent
			}
			start => holder
		`, "holder", []string{"vent"}),
		Entry("as a step of a sequence", `
			sequence holder {
				inline a.vent
			}
			start => holder
		`, "holder", []string{"vent"}),
		Entry("with no member", `
			stage holder {
				inline a
			}
			start => holder
		`, "holder", nil),
	)

	DescribeTable("Should start the copy of a body at the member that a flow names",
		func(ctx SpecContext, source string, path ...string) {
			scope := findTopLevelScope(analyze(ctx, source), "a")
			Expect(scope.Activations).To(HaveLen(1))
			Expect(scope.Activations[0].Path).To(Equal(path))
		},
		Entry("a stage of a sequence", declaration+`
			a := main(50.0, valve)
			start => a.vent
		`, "vent"),
		Entry("a stage two sequences down", `
			sequence outer {
				sequence phase {
					stage hold {
						1.0 -> valve
					}
				}
			}
			a := outer
			start => a.phase.hold
		`, "phase", "hold"),
	)

	DescribeTable(
		"Should bind a flow only to the copy of a variable with the name of a body",
		func(ctx SpecContext, source string, bound int) {
			var count func(s ir.Scope) int
			count = func(s ir.Scope) int {
				n := min(len(s.Activations), 1)
				for _, m := range slices.Concat(slices.Concat(s.Strata...), s.Steps) {
					if m.Scope != nil {
						n += count(*m.Scope)
					}
				}
				return n
			}
			Expect(count(analyze(ctx, source).Root)).To(Equal(bound))
		},
		Entry("a stage of its own body", `
			sequence pressurize {
				stage press {
					1.0 -> valve
					pressure > 10.0 => next
				}
				stage vent {
					0.0 -> valve
				}
			}
			vent := pressurize
			start => vent
		`, 1),
		Entry("a sequence in a stage", `
			sequence purge_seq {
				stage open {
					1.0 -> valve
				}
			}
			stage station {
				sequence purge {
					stage open {
						0.0 -> valve
						pressure > 10.0 => next
					}
				}
			}
			purge := purge_seq
			start => station
			pressure > 80.0 => purge
		`, 2),
		Entry("a sequence that is a step of a sequence", `
			sequence purge_seq {
				stage open {
					1.0 -> valve
				}
			}
			sequence run {
				stage first {
					pressure > 10.0 => next
				}
				sequence purge {
					stage open {
						0.0 -> valve
					}
				}
			}
			purge := purge_seq
			start => run
			pressure > 80.0 => purge
		`, 2),
	)

	It("Should put the copy of a body first in the path when it has an exit", func(
		ctx SpecContext,
	) {
		inter := analyze(ctx, `
			stage abort {
				0.0 -> valve
			}
			sequence run {
				stage press {
					1.0 -> valve
					pressure > 80.0 => abort
				}
				stage vent {
					0.0 -> valve
				}
			}
			a := run
			start => a.vent
		`)
		top := MustBeOk(lo.Find(
			slices.Concat(inter.Root.Strata...),
			func(m ir.Member) bool {
				return m.Scope != nil && len(m.Scope.Activations) > 0
			},
		)).Scope
		Expect(top.Steps[0].Scope.Key).To(Equal("$a_0"))
		Expect(top.Activations).To(HaveLen(1))
		Expect(top.Activations[0].Path).To(Equal([]string{"$a_0", "vent"}))
	})

	It("Should leave the body of a flow that starts at a member", func(
		ctx SpecContext,
	) {
		inter := analyze(ctx, declaration+`
			a := main(50.0, valve)
			stage holder {
				start => a.vent
			}
			pressure > 80.0 => holder
		`)
		started := findTopLevelScope(inter, "a")
		left := findTopLevelScope(inter, "holder")
		Expect(started.Activations).To(HaveLen(1))
		Expect(started.Activations[0].Path).To(Equal([]string{"vent"}))
		Expect(left.Transitions).To(HaveLen(1))
		Expect(left.Transitions[0].On).To(Equal(started.Activations[0].On))
		Expect(left.Transitions[0].Target.Variant).To(Equal(ir.ExitTarget{}))
	})

	Describe("The flows of a stage that a variable names a copy of", func() {
		const monitor = `
			stage monitor {
				level := 0.0
				pressure -> valve
				stage watch {
					pressure -> level
				}
			}
		`
		split := func(scope ir.Scope) (nodes []string, scopes []ir.Scope) {
			for _, m := range slices.Concat(scope.Strata...) {
				if m.Scope != nil {
					scopes = append(scopes, *m.Scope)
					continue
				}
				nodes = append(nodes, *m.NodeKey)
			}
			return nodes, scopes
		}

		It("Should hold them in one scope next to the named members", func(
			ctx SpecContext,
		) {
			inter := analyze(ctx, monitor+`
				a := monitor
			`)
			nodes, scopes := split(findTopLevelScope(inter, "a"))
			Expect(nodes).To(ConsistOf(HavePrefix("var_level")))
			Expect(scopes).To(ConsistOf(
				And(
					HaveField("Key", "watch"),
					HaveField("Liveness", ir.LivenessAlways),
				),
				And(
					HaveField("Key", HavePrefix("$flows")),
					HaveField("Mode", ir.ScopeModeParallel),
					HaveField("Liveness", ir.LivenessAlways),
				),
			))
			flows, _ := split(MustBeOk(lo.Find(scopes, func(s ir.Scope) bool {
				return strings.HasPrefix(s.Key, "$flows")
			})))
			Expect(flows).To(HaveLen(2))
		})

		It("Should hold them in no scope for an inline copy", func(ctx SpecContext) {
			inter := analyze(ctx, monitor+`
				a := monitor
				stage holder {
					inline a
				}
				start => holder
			`)
			_, held := split(findTopLevelScope(inter, "holder"))
			Expect(held).To(HaveLen(1))
			Expect(held[0].Key).To(HavePrefix("$monitor"))
			Expect(held[0].Start).To(BeNil())
			_, scopes := split(held[0])
			Expect(scopes).ToNot(ContainElement(HaveField("Key", HavePrefix("$flows"))))
		})

		DescribeTable("Should keep them in a stage that needs no scope for them",
			func(ctx SpecContext, source, key string) {
				nodes, scopes := split(findTopLevelScope(analyze(ctx, source), key))
				Expect(len(nodes)).To(BeNumerically(">", 1))
				Expect(scopes).ToNot(ContainElement(
					HaveField("Key", HavePrefix("$flows")),
				))
			},
			Entry("a stage with no named member", `
				stage plain {
					pressure -> valve
				}
				a := plain
			`, "a"),
			Entry("a stage that a line starts", monitor+`
				start => monitor
			`, "monitor"),
		)
	})

	DescribeTable("Should leave the body of a flow that starts by a variable",
		func(ctx SpecContext, holder string) {
			inter := analyze(ctx, declaration+`
				a := main(50.0, valve)
			`+holder+`
				pressure > 80.0 => holder
			`)
			started := findTopLevelScope(inter, "a")
			left := findTopLevelScope(inter, "holder")
			Expect(started.Activations).To(HaveLen(1))
			Expect(left.Transitions).To(HaveLen(1))
			Expect(left.Transitions[0].On).To(Equal(started.Activations[0].On))
			Expect(left.Transitions[0].Target.Variant).To(Equal(ir.ExitTarget{}))
		},
		Entry("a stage", `
			stage holder {
				start => a
			}
		`),
		Entry("a stage of a sequence", `
			sequence holder {
				stage idle {
					start => a
				}
			}
		`),
	)

	It("Should report a variable that names a sequence of its own body", func(
		ctx SpecContext,
	) {
		parsed := MustSucceed(text.Parse(text.Text{Raw: `
			sequence main {
				s := inner
				sequence inner {
					1.0 -> valve
				}
			}
		`}))
		_, diagnostics := text.Analyze(ctx, parsed, NewRoot(nil, resolver...))
		Expect(*diagnostics).To(HaveLen(1), diagnostics.String())
		Expect((*diagnostics)[0].Message).To(Equal(
			"not a constant: variable 's' of type sequence cannot have a computed " +
				"initializer",
		))
	})

	It("Should bind each argument in the nodes of a declared copy of a body", func(
		ctx SpecContext,
	) {
		inter := analyze(ctx, declaration+`
			a := main(50.0, valve)
			b := main(80.0, valve_b)
		`)
		bound := func(key string) (limits []any, written []uint32) {
			for _, n := range nodesOf(inter, findTopLevelScope(inter, key)) {
				if p, ok := n.Inputs.Get("limit"); ok {
					limits = append(limits, p.Value)
				}
				for channel := range n.Channels.Write {
					written = append(written, channel)
				}
			}
			return limits, written
		}
		limits, written := bound("a")
		Expect(limits).To(Equal([]any{50.0}))
		Expect(written).To(Equal([]uint32{103, 103}))
		limits, written = bound("b")
		Expect(limits).To(Equal([]any{80.0}))
		Expect(written).To(Equal([]uint32{104, 104}))
	})

	It("Should bind each argument in the nodes of its instance", func(ctx SpecContext) {
		inter := analyze(ctx, declaration+`
			start => main(50.0, valve)
			start => main(80.0, valve_b)
		`)
		bound := func(key string) (limits []any, written []uint32) {
			for _, n := range nodesOf(inter, findTopLevelScope(inter, key)) {
				if p, ok := n.Inputs.Get("limit"); ok {
					limits = append(limits, p.Value)
				}
				for channel := range n.Channels.Write {
					written = append(written, channel)
				}
			}
			return limits, written
		}
		limits, written := bound("$main_0")
		Expect(limits).To(Equal([]any{50.0}))
		Expect(written).To(Equal([]uint32{103, 103}))
		limits, written = bound("$main_1")
		Expect(limits).To(Equal([]any{80.0}))
		Expect(written).To(Equal([]uint32{104, 104}))
	})

	It("Should share one compiled expression between the instances", func(
		ctx SpecContext,
	) {
		inter := analyze(ctx, declaration+`
			start => main(50.0, valve)
			start => main(80.0, valve_b)
		`)
		expression := func(key string) string {
			for _, n := range nodesOf(inter, findTopLevelScope(inter, key)) {
				if _, ok := n.Inputs.Get("limit"); ok {
					return n.Type
				}
			}
			return ""
		}
		Expect(expression("$main_0")).To(HavePrefix("expression_"))
		Expect(expression("$main_1")).To(Equal(expression("$main_0")))
	})

	It("Should replace the slot of a channel parameter with its channel", func(
		ctx SpecContext,
	) {
		inter := analyze(ctx, `
			sequence scale(src chan f64, out chan f64) {
				stage run {
					src * 2.0 -> out
				}
			}
			start => scale(pressure, valve)
		`)
		var reads []map[uint32]string
		for _, n := range nodesOf(inter, findTopLevelScope(inter, "$scale_0")) {
			if p, ok := n.Inputs.Get("src"); ok {
				Expect(p.Value).To(Equal(uint32(102)))
				reads = append(reads, n.Channels.Read)
			}
		}
		Expect(reads).To(Equal([]map[uint32]string{{102: "pressure"}}))
		for _, n := range inter.Nodes {
			for channel := range n.Channels.Read {
				Expect(channel).To(BeNumerically(">", 100), "%s reads a slot", n.Key)
			}
		}
	})

	// caller starts main with argument from a sequence that writes its variable local.
	caller := func(argument string) string {
		return declaration + `
			sequence outer {
				local := 5.0
				stage idle {
					7.0 -> local
					start => main(` + argument + `, valve)
				}
			}
			start => outer
		`
	}
	// limitType returns the type of the limit input in the first instance of main.
	limitType := func(inter ir.IR) types.Type {
		GinkgoHelper()
		for _, n := range nodesOf(inter, findTopLevelScope(inter, "$main_0")) {
			if p, ok := n.Inputs.Get("limit"); ok {
				return p.Type
			}
		}
		Fail("expected a node of $main_0 to read limit")
		return types.Type{}
	}
	feeds := func(source, target, param string) ir.Edge {
		return ir.Edge{
			Source: ir.Handle{Node: source, Param: ir.DefaultOutputParam},
			Target: ir.Handle{Node: target, Param: param},
			Kind:   ir.EdgeKindContinuous,
		}
	}

	It("Should read a variable argument from the node of the variable", func(
		ctx SpecContext,
	) {
		inter := analyze(ctx, caller("local"))
		Expect(limitType(inter)).To(Equal(types.VarRef(types.F64(), "var_local_0")))
		_, found := inter.Nodes.Find("var_limit_0")
		Expect(found).To(BeFalse())
	})

	It("Should lower an expression argument to a node that writes a variable", func(
		ctx SpecContext,
	) {
		inter := analyze(ctx, caller("local * 2.0"))
		Expect(findNodeByKey(inter.Nodes, "var_limit_0").Type).To(Equal("variable"))
		Expect(limitType(inter)).To(Equal(types.VarRef(types.F64(), "var_limit_0")))
		var writers []ir.Node
		for _, e := range inter.Edges {
			if e.Target.Node == "var_limit_0" {
				writers = append(writers, findNodeByKey(inter.Nodes, e.Source.Node))
			}
		}
		Expect(writers).To(HaveLen(1))
		Expect(writers[0].Type).To(HavePrefix("expression_"))
		Expect(inter.Edges).To(ContainElement(
			feeds("var_local_0", writers[0].Key, "local"),
		))
		var root []string
		for _, m := range slices.Concat(inter.Root.Strata...) {
			if m.NodeKey != nil {
				root = append(root, *m.NodeKey)
			}
		}
		Expect(root).To(ContainElements("var_limit_0", writers[0].Key))
	})

	DescribeTable("Should reject a value argument that reads a channel",
		func(ctx SpecContext, source string) {
			parsed := MustSucceed(text.Parse(text.Text{Raw: declaration + source}))
			_, diagnostics := text.Analyze(ctx, parsed, NewRoot(nil, resolver...))
			Expect(diagnostics.Errors()).To(HaveLen(1), diagnostics.String())
			d := diagnostics.Errors()[0]
			Expect(d.Message).To(Equal("invalid argument value: argument for " +
				"parameter 'limit' of sequence 'main' cannot read a channel"))
			Expect(d.Notes).To(HaveLen(1))
			Expect(d.Notes[0].Message).To(Equal("pass the channel to a chan parameter"))
		},
		Entry("an expression", `start => main(pressure * 2.0, valve)`),
		Entry("a channel-read variable", `
			double := pressure * 2.0
			start => main(double, valve)
		`),
		Entry("an expression over a channel-read variable", `
			double := pressure * 2.0
			start => main(double + 1.0, valve)
		`),
		Entry("a call of a function that reads a channel", `
			start => main(read() * 2.0, valve)
			func read() f64 {
				return pressure
			}
		`),
		Entry("a channel parameter of the caller", `
			sequence outer(src chan f64) {
				stage idle {
					start => main(src * 2.0, valve)
				}
			}
		`),
		Entry("a call of a function with a channel as its argument", `
			start => main(double(pressure), valve)
			func double(x f64) f64 {
				return x * 2.0
			}
		`),
		Entry("an expression for an inline copy", `
			stage holder {
				inline main(pressure * 2.0, valve)
			}
			start => holder
		`),
		Entry("a channel-read variable for an inline copy", `
			stage holder {
				double := pressure * 2.0
				inline main(double, valve)
			}
			start => holder
		`),
		Entry("a call of a function with a channel for an inline copy", `
			stage holder {
				inline main(double(pressure), valve)
			}
			start => holder
			func double(x f64) f64 {
				return x * 2.0
			}
		`),
	)

	It("Should reject an expression argument for a series parameter", func(
		ctx SpecContext,
	) {
		parsed := MustSucceed(text.Parse(text.Text{Raw: `
			func build() series f64 {
				return [1.0, 2.0]
			}
			sequence take(values series f64) {
				stage run {
					1.0 -> valve
				}
			}
			start => take(build())
		`}))
		_, diagnostics := text.Analyze(ctx, parsed, NewRoot(nil, resolver...))
		Expect(diagnostics.Errors()).To(HaveLen(1), diagnostics.String())
		Expect(diagnostics.Errors()[0].Message).To(Equal(
			"not a constant: parameter 'values' of type series f64 takes only a constant",
		))
	})

	// bodies returns take declared as a stage and as a sequence of one stage.
	bodies := func(params, body string) []string {
		return []string{
			"stage take(" + params + ") {\n" + body + "\n}\n",
			"sequence take(" + params + ") {\nstage run {\n" + body + "\n}\n}\n",
		}
	}

	DescribeTable("Should pass a channel parameter to control.set_authority",
		func(ctx SpecContext, call string, named bool) {
			for _, take := range bodies("out chan f64", call+"\n1.0 -> out") {
				inter := analyze(ctx, "import control\n"+take+`
					start => take(valve)
					start => take(valve_b)
				`)
				target := func(key string) (channels []any, written []map[uint32]string) {
					for _, n := range nodesOf(inter, findTopLevelScope(inter, key)) {
						if !strings.HasSuffix(n.Type, "set_authority") {
							continue
						}
						channels = append(
							channels,
							MustBeOk(n.Inputs.Get("channel")).Value,
						)
						written = append(written, n.Channels.Write)
					}
					return channels, written
				}
				channels, written := target("$take_0")
				Expect(channels).To(Equal([]any{uint32(103)}), take)
				first := written
				channels, written = target("$take_1")
				Expect(channels).To(Equal([]any{uint32(104)}), take)
				if named {
					Expect(first).To(Equal([]map[uint32]string{{103: "valve"}}), take)
					Expect(
						written,
					).To(Equal([]map[uint32]string{{104: "valve_b"}}), take)
				}
			}
		},
		Entry("as a step", "control.set_authority(value=220, channel=out)", true),
		Entry(
			"after a trigger",
			"start -> control.set_authority(value=220, channel=out)",
			true,
		),
		Entry("by position", "start -> control.set_authority(220, out)", false),
	)

	It("Should bind each authority and each channel of control.set_authority", func(
		ctx SpecContext,
	) {
		for _, take := range bodies("high u8, low u8, first chan f64, second chan f64", `
			control.set_authority(value=high, channel=first)
			control.set_authority(value=low, channel=second)
			control.set_authority(value=low)
			1.0 -> first
			1.0 -> second
		`) {
			inter := analyze(ctx, "import control\n"+take+`
				start => take(220, 90, valve, valve_b)
				start => take(240, 80, valve_b, valve)
			`)
			// bound returns the authority and the channel of each call in the instance.
			bound := func(key string) (calls [][2]float64) {
				for _, n := range nodesOf(inter, findTopLevelScope(inter, key)) {
					if !strings.HasSuffix(n.Type, "set_authority") {
						continue
					}
					channel := MustBeOk(n.Inputs.Get("channel"))
					value := MustBeOk(n.Inputs.Get("value"))
					calls = append(calls, [2]float64{
						telem.CastNumeric[float64](value.Value),
						telem.CastNumeric[float64](channel.Value),
					})
				}
				return calls
			}
			Expect(bound("$take_0")).To(ConsistOf(
				[2]float64{220, 103}, [2]float64{90, 104}, [2]float64{90, 0},
			), take)
			Expect(bound("$take_1")).To(ConsistOf(
				[2]float64{240, 104}, [2]float64{80, 103}, [2]float64{80, 0},
			), take)
		}
	})

	DescribeTable(
		"Should keep each argument in the dispatcher of a reassigned variable",
		func(ctx SpecContext, declaration string) {
			inter := analyze(ctx, declaration+`
				start => scale(pressure, 3.0, valve)
				start => scale(pressure, 5.0, valve_b)
			`)
			var gains, sources []float64
			for _, n := range inter.Nodes {
				if !strings.HasPrefix(n.Type, ir.DispatcherSyntheticPrefix) {
					continue
				}
				gains = append(gains,
					telem.CastNumeric[float64](MustBeOk(n.Inputs.Get("gain")).Value))
				sources = append(sources,
					telem.CastNumeric[float64](MustBeOk(n.Inputs.Get("src")).Value))
				Expect(n.Channels.Read).To(HaveKey(uint32(102)))
			}
			Expect(gains).To(ConsistOf(3.0, 5.0))
			Expect(sources).To(Equal([]float64{102, 102}))
		},
		Entry("of a sequence", `
			sequence scale(src chan f64, gain f64, out chan f64) {
				x := src * gain
				stage first {
					x -> out
					start => next
				}
				stage second {
					x = src * gain * 2.0
					x -> out
				}
			}
		`),
		Entry("of a stage", `
			stage scale(src chan f64, gain f64, out chan f64) {
				x := src * gain
				x = src * gain * 2.0
				x -> out
			}
		`),
	)

	DescribeTable("Should compile a reassigned variable in a declaration with no call",
		func(ctx SpecContext, declaration string) {
			inter := analyze(ctx, declaration)
			Expect(inter.Nodes).To(BeEmpty())
		},
		Entry("of a sequence", `
			sequence scale(src chan f64, gain f64, out chan f64) {
				x := src * gain
				stage first {
					x = src * gain * 2.0
					x -> out
				}
			}
		`),
		Entry("of a stage", `
			stage scale(src chan f64, gain f64, out chan f64) {
				x := src * gain
				x = src * gain * 2.0
				x -> out
			}
		`),
	)

	DescribeTable("Should reject a change to a variable declared outside the body",
		func(ctx SpecContext, outer, statement, message string) {
			for _, take := range bodies("out chan f64", statement) {
				parsed := MustSucceed(text.Parse(text.Text{Raw: outer + "\n" + take + `
					start => take(valve)
				`}))
				_, diagnostics := text.Analyze(ctx, parsed, NewRoot(nil, resolver...))
				Expect(diagnostics.Errors()).To(HaveLen(1), take+diagnostics.String())
				Expect(diagnostics.Errors()[0].Message).To(Equal(message), take)
			}
		},
		Entry("a reassign of a variable that reads a channel",
			"y := pressure * 2.0",
			"y = pressure * 5.0\ny -> out",
			"invalid assignment: cannot reassign top-level variable 'y'",
		),
		Entry("a rebind of a channel alias",
			"y := valve_b",
			"y = valve\n1.0 -> y",
			"invalid assignment: cannot reassign top-level variable 'y'",
		),
		Entry("a write to a variable that reads a channel",
			"y := pressure * 2.0",
			"pressure * 5.0 -> y\ny -> out",
			"read-only write: cannot write to channel-read variable y; it is read-only",
		),
		Entry("a write to a constant",
			"k f64 := 1.0",
			"2.0 -> k\nk -> out",
			"invalid assignment: cannot reassign top-level variable 'k'",
		),
	)

	// waits returns the duration, in nanoseconds, of each time.wait in the instance.
	waits := func(inter ir.IR, key string) []float64 {
		var durations []float64
		for _, n := range nodesOf(inter, findTopLevelScope(inter, key)) {
			if p, ok := n.Inputs.Get("duration"); ok {
				durations = append(durations, telem.CastNumeric[float64](p.Value))
			}
		}
		return durations
	}

	DescribeTable("Should convert a parameter to the unit of a function input",
		func(ctx SpecContext, params, wait, calls string, first, second float64) {
			for _, take := range bodies(params, wait+" => done") {
				inter := analyze(ctx, "import time\nstage done {\n}\n"+take+calls)
				Expect(waits(inter, "$take_0")).To(Equal([]float64{first}), take)
				Expect(waits(inter, "$take_1")).To(Equal([]float64{second}), take)
			}
		},
		Entry("from milliseconds", "d i64 ms", "time.wait(duration=d)", `
			start => take(2s)
			start => take(500ms)
		`, 2e9, 5e8),
		Entry("from seconds", "d i64 s", "time.wait(duration=d)", `
			start => take(3s)
			start => take(2min)
		`, 3e9, 1.2e11),
		Entry("from nanoseconds", "d i64 ns", "time.wait(duration=d)", `
			start => take(2s)
			start => take(500ms)
		`, 2e9, 5e8),
		Entry("by position", "d i64 ms", "time.wait(d)", `
			start => take(2s)
			start => take(500ms)
		`, 2e9, 5e8),
		Entry("from a default", "d i64 ms = 250ms", "time.wait(duration=d)", `
			start => take()
			start => take(d=2s)
		`, 2.5e8, 2e9),
		Entry("from a top-level constant", "d i64 ms", "time.wait(duration=d)", `
			hold_time i64 s := 2s
			start => take(hold_time)
			start => take(500ms)
		`, 2e9, 5e8),
	)

	It("Should warn one time when an argument loses precision in its parameter", func(
		ctx SpecContext,
	) {
		for _, take := range bodies("d i64 s", "time.wait(duration=d) => done") {
			parsed := MustSucceed(text.Parse(text.Text{
				Raw: "import time\nstage done {\n}\n" + take + "start == 1 => take(2500ms)",
			}))
			inter, diagnostics := text.Analyze(ctx, parsed, NewRoot(nil, resolver...))
			Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())
			warnings := testutil.Warnings(diagnostics)
			Expect(warnings).To(HaveLen(1), take+diagnostics.String())
			Expect(warnings[0].Message).To(Equal(
				"unit precision loss: unit conversion from ms to s truncates an integer " +
					"toward zero",
			))
			Expect(waits(inter, "$take_0")).To(Equal([]float64{2e9}), take)
		}
	})

	It("Should warn when a parameter loses precision in a function input", func(
		ctx SpecContext,
	) {
		for _, take := range bodies("d i64 ms, out chan f64", "start -> pass(x=d) -> out") {
			parsed := MustSucceed(text.Parse(text.Text{Raw: `
				func pass(x i64 s) {t u8} f64 {
					return 1.0
				}
			` + take + "start == 1 => take(2500ms, valve)"}))
			inter, diagnostics := text.Analyze(ctx, parsed, NewRoot(nil, resolver...))
			Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())
			warnings := testutil.Warnings(diagnostics)
			Expect(warnings).To(HaveLen(1), take+diagnostics.String())
			Expect(warnings[0].Message).To(Equal(
				"unit precision loss: unit conversion from ms to s truncates an integer " +
					"toward zero",
			))
			var seconds []float64
			for _, n := range nodesOf(inter, findTopLevelScope(inter, "$take_0")) {
				if p, ok := n.Inputs.Get("x"); ok {
					seconds = append(seconds, telem.CastNumeric[float64](p.Value))
				}
			}
			Expect(seconds).To(Equal([]float64{2}), take)
		}
	})

	// places returns a program that uses a named body in each place, and where its copy
	// is.
	places := func() []TableEntry {
		uses := []struct{ name, use, key string }{
			{"a call", "main(50.0, valve)", "$main_0"},
			{"a name", "plain", "$plain_0"},
		}
		entries := make([]TableEntry, 0, 5*len(uses))
		for _, u := range uses {
			inline := "inline " + u.use
			entries = append(entries,
				Entry(u.name+" in a flow of a stage",
					"stage holder {\nstart => "+inline+"\n}\nstart => holder",
					[]string{"$holder_0", u.key}, ir.LivenessGated, 1),
				Entry(u.name+" as an item of a stage",
					"stage holder {\n"+inline+"\n}\nstart => holder",
					[]string{"$holder_0", u.key}, ir.LivenessAlways, 0),
				Entry(u.name+" as a step of a sequence",
					"sequence holder {\n"+inline+"\n}\nstart => holder",
					[]string{"$holder_0", "step_0"}, ir.LivenessGated, 0),
				Entry(u.name+" in a flow that is a step of a sequence",
					"sequence holder {\nstart => "+inline+"\n}\nstart => holder",
					[]string{"$holder_0", "step_0", u.key}, ir.LivenessGated, 1),
				Entry(u.name+" in a flow at the top level",
					"start => "+u.use,
					[]string{u.key}, ir.LivenessGated, 1),
			)
		}
		return entries
	}

	// back is an abort that goes back to main, and the line that starts main.
	const back = `
		sequence abort(x f64) {
			stage hold {
				pressure > x => next
				start => main
			}
			stage over {
				0.0 -> valve
			}
		}
		start => main
	`

	DescribeTable("Should lower a loop with an argument that changes at run time",
		func(ctx SpecContext, source string) {
			analyze(ctx, source)
		},
		Entry("an expression over a variable of the body", `
			sequence main {
				limit := 5.0
				stage run {
					pressure > 1.0 => abort(limit * 2.0)
				}
			}
		`+back),
		Entry("a variable that the body computes", `
			sequence main {
				limit := 2.0 * 3.0
				stage run {
					pressure > 1.0 => abort(limit)
				}
			}
		`+back),
		Entry("a variable that a flow writes", `
			sequence main {
				limit $= 5.0
				stage run {
					pressure -> limit
					pressure > 1.0 => abort(limit)
				}
			}
		`+back),
		Entry("an expression over a top-level variable", `
			top := 2.0 * 3.0
			sequence main {
				stage run {
					pressure > 1.0 => abort(top * 2.0)
				}
			}
		`+back),
		Entry("two lines that go back", `
			sequence main {
				limit := 5.0
				stage run {
					pressure > 1.0 => abort(limit * 2.0)
				}
			}
			sequence abort(x f64) {
				stage hold {
					pressure > x => main
					start => main
				}
			}
			start => main
		`),
		Entry("a top-level variable on the way back", `
			top := 2.0 * 3.0
			sequence fill(target f64) {
				stage open {
					pressure > target => drain(target * 0.5)
				}
			}
			sequence drain(target f64) {
				stage open {
					pressure < target => fill(top)
				}
			}
			start => fill(top)
		`),
	)

	DescribeTable("Should reject a line that needs a new copy with no end",
		func(ctx SpecContext, source, message string) {
			parsed := MustSucceed(text.Parse(text.Text{Raw: source}))
			_, diagnostics := text.Analyze(ctx, parsed, NewRoot(nil, resolver...))
			Expect(diagnostics.Errors()).To(HaveLen(1), diagnostics.String())
			Expect(diagnostics.Errors()[0].Message).To(Equal(message))
		},
		Entry("a sequence that starts itself", `
			sequence double(n f64) {
				stage run {
					pressure > n => double(n * 2.0)
				}
			}
			start => double(1.0)
		`, "circular function call: sequence 'double' cannot start itself with a "+
			"different argument"),
		Entry("two sequences that start each other", `
			sequence fill(n f64) {
				stage run {
					pressure > n => drain(n * 2.0)
				}
			}
			sequence drain(n f64) {
				stage run {
					pressure < n => fill(n * 2.0)
				}
			}
			start => fill(1.0)
		`, "circular function call: sequence 'drain' cannot start itself with a "+
			"different argument"),
		Entry("a variable of a stage that goes back to its declaration", `
			stage fill {
				out := drain
				pressure > 1.0 => out
			}
			stage drain {
				pressure < 1.0 => fill
			}
			start => fill
		`, "circular function call: variable 'out' cannot name stage 'drain', which "+
			"goes back to this declaration"),
		Entry("a variable of a sequence that goes back through a stage", `
			sequence fill {
				stage open {
					out := drain
					pressure > 1.0 => out
				}
			}
			sequence drain {
				stage close {
					pressure < 1.0 => rest
				}
			}
			stage rest {
				start => fill
			}
			start => fill
		`, "circular function call: variable 'out' cannot name sequence 'drain', "+
			"which goes back to this declaration"),
		Entry("a variable that goes back through a second variable", `
			stage fill {
				out := drain
				pressure > 1.0 => out
			}
			stage drain {
				back := rest
				pressure < 1.0 => back
			}
			stage rest {
				start => fill
			}
			start => fill
		`, "circular function call: variable 'out' cannot name stage 'drain', which "+
			"goes back to this declaration"),
	)

	DescribeTable("Should place a copy in the scope that holds its use",
		func(
			ctx SpecContext,
			source string,
			path []string,
			liveness ir.Liveness,
			activations int,
		) {
			inter := analyze(ctx, declaration+`
			sequence plain {
				stage vent {
					0.0 -> valve
				}
			}
			`+source)
			scope := inter.Root
			for _, key := range path {
				// The use does not end the scope that holds it.
				Expect(scope.Transitions).To(BeEmpty())
				scope = *findMember(scope, key).Scope
			}
			Expect(scope.Liveness).To(Equal(liveness))
			Expect(scope.Activations).To(HaveLen(activations))
		},
		places(),
	)

	DescribeTable("Should start the body of a line again from each stage it exits to",
		func(ctx SpecContext, source, start string, counts []int) {
			inter := analyze(ctx, source+"\n"+start)
			run := findTopLevelScope(inter, "run")
			first := run.Steps[0].Scope
			restarts := func(scope ir.Scope) []string {
				return lo.Filter(keysOf(inter, scope), func(key string, _ int) bool {
					return strings.HasPrefix(key, "restart")
				})
			}
			Expect(restarts(*first)).To(BeEmpty())
			var keys []string
			for i, count := range counts {
				in := restarts(*run.Steps[i+1].Scope)
				Expect(in).To(HaveLen(count))
				keys = append(keys, in...)
			}
			Expect(run.Activations).ToNot(BeEmpty())
			for _, key := range keys {
				Expect(inter.Edges.GetInputs(key)).To(ConsistOf(lo.Map(
					run.Activations,
					func(a ir.Activation, _ int) ir.Edge {
						return ir.Edge{
							Source: a.On,
							Target: ir.Handle{Node: key, Param: ir.DefaultInputParam},
							Kind:   a.Kind,
						}
					},
				)))
				Expect(run.Transitions).To(ContainElement(ir.Transition{
					On:     ir.Handle{Node: key, Param: ir.DefaultOutputParam},
					Kind:   ir.EdgeKindContinuous,
					Target: ir.Target{Variant: ir.StepTarget{Key: first.Key}},
				}))
			}
		},
		Entry("a stage", `
			stage first {
				pressure > 10.0 => abort
			}
			stage abort {
				0.0 -> valve
			}`, "start => first", []int{1}),
		Entry("each stage of a sequence", `
			stage first {
				pressure > 10.0 => abort
			}
			sequence abort {
				stage vent {
					0.0 -> valve
					pressure < 1.0 => next
				}
				stage hold {
					1.0 -> valve_b
				}
			}`, "start => first", []int{2}),
		Entry("no copy of the body of the line", `
			stage first {
				pressure > 10.0 => abort
			}
			stage abort {
				pressure < 1.0 => first
			}`, "start => first", []int{0, 1}),
		Entry("a variable that two lines start", `
			stage first {
				pressure > 10.0 => abort
			}
			stage abort {
				0.0 -> valve
			}`, "a := first\nstart => a\npressure > 100.0 => a", []int{1}),
	)

	It("Should key an anonymous body by its instance", func(ctx SpecContext) {
		inter := analyze(ctx, `
			sequence watch(limit f64, out chan f64) {
				stage armed {
					pressure > limit => inline stage {
						1.0 -> out
					}
				}
			}
			start => watch(50.0, valve)
			start => watch(80.0, valve_b)
		`)
		anonymous := func(key string) ir.Scope {
			armed := findMember(findTopLevelScope(inter, key), "armed").Scope
			for _, stratum := range armed.Strata {
				for _, m := range stratum {
					if m.Scope != nil {
						return *m.Scope
					}
				}
			}
			return ir.Scope{}
		}
		Expect(
			anonymous("$watch_0").Key,
		).To(HavePrefix("$watch_0." + ir.AnonymousPrefix))
		Expect(
			anonymous("$watch_1").Key,
		).To(HavePrefix("$watch_1." + ir.AnonymousPrefix))
		Expect(anonymous("$watch_0").Activations).To(HaveLen(1))
		Expect(anonymous("$watch_1").Activations).To(HaveLen(1))
	})

	Describe("A stage or sequence as a parameter", func() {
		const watch = `
			stage watch(target stage) {
				tank_pt > 500 => target
			}
			stage monitor(run sequence) {
				tank_pt > 500 => run
			}
		`
		// copiesOf returns each scope in inter whose key has the prefix, at any depth.
		copiesOf := func(inter ir.IR, prefix string) []ir.Scope {
			var (
				found []ir.Scope
				walk  func(s ir.Scope)
			)
			walk = func(s ir.Scope) {
				for _, m := range slices.Concat(slices.Concat(s.Strata...), s.Steps) {
					if m.Scope == nil {
						continue
					}
					if strings.HasPrefix(m.Scope.Key, prefix) {
						found = append(found, *m.Scope)
					}
					walk(*m.Scope)
				}
			}
			walk(inter.Root)
			return found
		}

		DescribeTable("Should go to the step that an inline call passes",
			func(ctx SpecContext, callee, source string) {
				inter := analyze(ctx, watch+source)
				holder := findTopLevelScope(inter, "main")
				Expect(holder.Transitions).To(HaveLen(1))
				Expect(holder.Transitions[0].Target.Variant).To(
					Equal(ir.StepTarget{Key: "vent"}),
				)
				copies := copiesOf(inter, "$"+callee+"_")
				Expect(copies).To(HaveLen(1))
				Expect(copies[0].Transitions).To(BeEmpty())
				Expect(keysOf(inter, copies[0])).To(
					ContainElement(holder.Transitions[0].On.Node),
				)
			},
			Entry("a step of the sequence that holds the call", "watch", `
				sequence main {
					stage press {
						inline watch(vent)
					}
					stage vent {
						0.0 -> valve
					}
				}
				start => main
			`),
			Entry("a step that is a sequence, for a sequence parameter", "monitor", `
				sequence main {
					stage press {
						inline monitor(vent)
					}
					sequence vent {
						stage open {
							0.0 -> valve
						}
					}
				}
				start => main
			`),
			Entry("a step that a parameter passes on", "watch", `
				stage outer(t stage) {
					inline watch(t)
				}
				sequence main {
					stage press {
						inline outer(vent)
					}
					stage vent {
						0.0 -> valve
					}
				}
				start => main
			`),
			Entry("a step of a sequence two levels up", "watch", `
				sequence main {
					sequence press {
						stage hold {
							inline watch(vent)
						}
					}
					stage vent {
						0.0 -> valve
					}
				}
				start => main
			`),
		)

		It("Should go to the step of each inline call", func(ctx SpecContext) {
			inter := analyze(ctx, watch+`
				sequence main {
					stage press {
						inline watch(vent)
					}
					stage vent {
						inline watch(press)
					}
				}
				start => main
			`)
			targets := lo.Map(
				findTopLevelScope(inter, "main").Transitions,
				func(t ir.Transition, _ int) any { return t.Target.Variant },
			)
			Expect(targets).To(ConsistOf(
				ir.StepTarget{Key: "vent"}, ir.StepTarget{Key: "press"},
			))
		})

		DescribeTable("Should report a step that a call cannot take",
			func(ctx SpecContext, source, at string) {
				source = watch + source
				parsed := MustSucceed(text.Parse(text.Text{Raw: source}))
				_, diagnostics := text.Analyze(ctx, parsed, NewRoot(nil, resolver...))
				errs := diagnostics.Errors()
				Expect(errs).To(HaveLen(1), diagnostics.String())
				Expect(errs[0].Code).To(Equal(codes.TransitionTarget.Code))
				Expect(errs[0].Message).To(Equal(
					"invalid transition target: a step can be passed only to an " +
						"inline call",
				))
				start := errs[0].Range.Start
				line := strings.Split(source, "\n")[start.Line]
				Expect(line[start.Character:]).To(HavePrefix(at))
			},
			Entry("the call that a variable names", `
				sequence main {
					stage press {
						a := watch(vent)
						abort_cmd => a
					}
					stage vent {
						0.0 -> valve
					}
				}
				start => main
			`, "vent)"),
			Entry("the call that a variable names, through a parameter", `
				stage outer(t stage) {
					a := watch(t)
					abort_cmd => a
				}
				sequence main {
					stage press {
						inline outer(vent)
					}
					stage vent {
						0.0 -> valve
					}
				}
				start => main
			`, "t)"),
		)

		const hotfire = `
			stage high_level_monitor(hf sequence) {
				pressure > 80.0 => hf.s1
				pressure > 90.0 => hf.s2
			}
			sequence hotfire {
				stage s1 {
					1.0 -> valve
				}
				stage s2 {
					0.0 -> valve
				}
			}
		`

		It("Should give the call one copy of a sequence that it passes by name", func(
			ctx SpecContext,
		) {
			inter := analyze(ctx, hotfire+`start => high_level_monitor(hotfire)`)
			owned := findTopLevelScope(inter, "hf")
			Expect(owned.Activations).To(HaveLen(2))
			Expect(owned.Activations[0].Path).To(Equal([]string{"s1"}))
			Expect(owned.Activations[1].Path).To(Equal([]string{"s2"}))
			Expect(owned.Liveness).To(Equal(ir.LivenessGated))
			Expect(copiesOf(inter, "$hf_")).To(HaveLen(1))
			holder := findTopLevelScope(inter, "high_level_monitor")
			Expect(holder.Transitions).To(HaveLen(2))
			for i, t := range holder.Transitions {
				Expect(t.Target.Variant).To(Equal(ir.ExitTarget{}))
				Expect(t.On).To(Equal(owned.Activations[i].On))
			}
		})

		It("Should give each call its own copy", func(ctx SpecContext) {
			inter := analyze(ctx, hotfire+`
				start => high_level_monitor(hotfire)
				abort_cmd => high_level_monitor(hotfire)
			`)
			Expect(copiesOf(inter, "$hf_")).To(HaveLen(2))
			Expect(findTopLevelScope(inter, "$hf_0").Activations).To(HaveLen(2))
			Expect(findTopLevelScope(inter, "$hf_1").Activations).To(HaveLen(2))
		})

		It("Should start the variable that a call passes", func(ctx SpecContext) {
			inter := analyze(ctx, hotfire+`
				x := hotfire
				start => high_level_monitor(x)
			`)
			Expect(copiesOf(inter, "$hf_")).To(BeEmpty())
			started := findTopLevelScope(inter, "x")
			Expect(started.Activations).To(HaveLen(2))
			Expect(started.Activations[0].Path).To(Equal([]string{"s1"}))
			Expect(
				findTopLevelScope(inter, "high_level_monitor").Transitions,
			).To(HaveLen(2))
		})

		It("Should start a member of a variable that a call passes", func(
			ctx SpecContext,
		) {
			inter := analyze(ctx, watch+hotfire+`
				x := hotfire
				start => watch(x.s2)
			`)
			started := findTopLevelScope(inter, "x")
			Expect(started.Activations).To(HaveLen(1))
			Expect(started.Activations[0].Path).To(Equal([]string{"s2"}))
		})

		It("Should start the whole copy for the name of the parameter", func(
			ctx SpecContext,
		) {
			inter := analyze(
				ctx,
				watch+declaration+`start => monitor(main(50.0, valve))`,
			)
			owned := findTopLevelScope(inter, "run")
			Expect(owned.Activations).To(HaveLen(1))
			Expect(owned.Activations[0].Path).To(BeEmpty())
			written := lo.FlatMap(
				nodesOf(inter, owned),
				func(n ir.Node, _ int) []uint32 {
					return lo.Keys(n.Channels.Write)
				},
			)
			Expect(written).To(ContainElement(uint32(103)))
		})

		It("Should give a parameter that a call passes on the same copy", func(
			ctx SpecContext,
		) {
			inter := analyze(ctx, hotfire+`
				stage outer(run sequence) {
					inline high_level_monitor(run)
				}
				start => outer(hotfire)
			`)
			Expect(copiesOf(inter, "$hotfire_")).To(BeEmpty())
			Expect(findTopLevelScope(inter, "run").Activations).To(HaveLen(2))
			Expect(findTopLevelScope(inter, "outer").Transitions).To(HaveLen(2))
		})

		DescribeTable("Should run a new copy in place for the parameter after inline",
			func(ctx SpecContext, line string, start ...string) {
				inter := analyze(ctx, hotfire+`
					stage again(run sequence) {
						`+line+`
					}
					start => again(hotfire)
				`)
				holder := findTopLevelScope(inter, "again")
				inPlace := copiesOf(ir.IR{Root: holder}, "$hotfire_")
				Expect(inPlace).To(HaveLen(1))
				Expect(inPlace[0].Start).To(HaveExactElements(start))
				Expect(copiesOf(inter, "$run_")).To(BeEmpty())
			},
			Entry("the parameter", `inline run`),
			Entry("a member of the parameter", `inline run.s2`, "s2"),
		)

		It("Should make no copy for a call when no line starts the parameter", func(
			ctx SpecContext,
		) {
			inter := analyze(ctx, hotfire+`
				stage again(run sequence) {
					inline run
				}
				stage outer(seq sequence) {
					inline again(seq)
				}
				start => outer(hotfire)
			`)
			Expect(copiesOf(inter, "$seq_")).To(BeEmpty())
			Expect(copiesOf(inter, "$hotfire_")).To(HaveLen(1))
		})

		It("Should allow a stage that runs its parameter in place at two depths", func(
			ctx SpecContext,
		) {
			inter := analyze(ctx, `
				stage wrap(p stage) {
					inline p
				}
				stage leaf {
					1.0 -> valve
				}
				stage mid {
					inline wrap(leaf)
				}
				start => wrap(mid)
			`)
			Expect(copiesOf(inter, "$p_")).To(BeEmpty())
			mid := copiesOf(inter, "$mid_")
			Expect(mid).To(HaveLen(1))
			inner := copiesOf(ir.IR{Root: mid[0]}, "$wrap_")
			Expect(inner).To(HaveLen(1))
			Expect(copiesOf(ir.IR{Root: inner[0]}, "$leaf_")).To(HaveLen(1))
		})

		It("Should allow a body in place to exit to a call that runs it again", func(
			ctx SpecContext,
		) {
			inter := analyze(ctx, `
				x := again
				stage wrap(p stage) {
					inline p
				}
				stage again {
					1.0 -> valve
					abort_cmd => wrap(x)
				}
				start => wrap(x)
			`)
			Expect(copiesOf(inter, "$again_")).To(HaveLen(3))
		})

		It("Should allow a variable of a parameter in a stage at two depths", func(
			ctx SpecContext,
		) {
			inter := analyze(ctx, `
				stage wrap(p stage) {
					y := hold(p)
					abort_cmd => y
				}
				stage hold(q stage) {
					inline q
				}
				stage mid {
					inline wrap(leaf)
				}
				stage leaf {
					1.0 -> valve
				}
				start => wrap(mid)
			`)
			Expect(copiesOf(inter, "$y_")).To(HaveLen(2))
		})

		DescribeTable(
			"Should report what only a call shows, at the argument",
			func(ctx SpecContext, source, code, message, at string) {
				parsed := MustSucceed(text.Parse(text.Text{Raw: source}))
				_, diagnostics := text.Analyze(ctx, parsed, NewRoot(nil, resolver...))
				errs := diagnostics.Errors()
				Expect(errs).To(HaveLen(1), diagnostics.String())
				Expect(string(errs[0].Code)).To(Equal(code))
				Expect(errs[0].Message).To(Equal(message))
				start := errs[0].Range.Start
				line := strings.Split(source, "\n")[start.Line]
				Expect(line[start.Character:]).To(HavePrefix(at))
			},
			Entry("a member that the sequence does not have", hotfire+`
				stage bad(hf sequence) {
					start => hf.nope
				}
				abort_cmd => bad(hotfire)
			`, "E4011", "hotfire.nope does not exist", "hotfire)"),
			Entry("a member that the body of a variable does not have", hotfire+`
				stage bad(hf sequence) {
					start => hf.nope
				}
				x := hotfire
				abort_cmd => bad(x)
			`, "E4011", "x.nope does not exist", "x)"),
			Entry("a member of a step", `
				stage bad(t stage) {
					start => t.m
				}
				sequence main {
					stage press {
						inline bad(vent)
					}
					stage vent {
						0.0 -> valve
					}
				}
				abort_cmd => main
			`, "E4011", "vent.m does not exist", "vent)"),
			Entry("a step after inline", `
				stage bad(t stage) {
					inline t
				}
				sequence main {
					stage press {
						inline bad(vent)
					}
					stage vent {
						0.0 -> valve
					}
				}
				abort_cmd => main
			`, "E5005", "invalid transition target: cannot inline 'vent', which is "+
				"not declared at the top level or in a module", "vent)"),
			Entry("a stage that passes itself", watch+`
				stage loop {
					inline watch(loop)
				}
				start => loop
			`, "E3011", "circular function call: stage 'loop' cannot hold an inline "+
				"copy of itself", "loop)"),
			Entry(
				"a sequence that a call owns and that exits back to the call",
				hotfire+`
				sequence run {
					stage s1 {
						abort_cmd => safe
					}
				}
				stage safe {
					start => high_level_monitor(run)
				}
				start => safe
			`,
				"E3011",
				"circular function call: sequence 'run' cannot hold an inline "+
					"copy of itself",
				"run)",
			),
			Entry("a stage that runs in place the variable that names it", `
				x := c
				stage wrap(p stage) {
					inline p
				}
				stage c {
					inline wrap(x)
				}
				start => x
			`, "E3011", "circular function call: stage 'c' cannot hold an inline copy "+
				"of itself", "x)"),
			Entry("two variables whose stages run each other through a parameter", `
				xc := c
				xd := d
				stage wrap(p stage) {
					y := hold(p)
					abort_cmd => y
				}
				stage hold(q stage) {
					inline q
				}
				stage c {
					inline wrap(xd)
				}
				stage d {
					inline wrap(xc)
				}
				start => wrap(xc)
			`, "E3011", "circular function call: variable 'y' cannot name stage 'hold', "+
				"which goes back to this declaration", "y := hold(p)"),
			Entry("two stages that exit to each other with a new copy each time", `
				stage leaf {
					1.0 -> valve
				}
				stage b(p stage) {
					start => d(leaf)
				}
				stage d(q stage) {
					abort_cmd => b(leaf)
				}
				start => b(leaf)
			`, "E3011", "circular function call: stage 'd' cannot start itself with a "+
				"different argument", "d(leaf)"),
		)
	})
})
