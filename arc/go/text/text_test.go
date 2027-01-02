// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package text_test

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/arc/analyzer/codes"
	"github.com/synnaxlabs/arc/analyzer/testutil"
	"github.com/synnaxlabs/arc/analyzer/units"
	"github.com/synnaxlabs/arc/compiler"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/stl"
	"github.com/synnaxlabs/arc/symbol"
	. "github.com/synnaxlabs/arc/symbol/testutil"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/arc/types"
	xdiagnostics "github.com/synnaxlabs/x/diagnostics"
	. "github.com/synnaxlabs/x/diagnostics/testutil"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"go.lsp.dev/protocol"
)

// mustAnalyze parses and analyzes source with the standard library and extras in scope,
// and expects no diagnostics.
func mustAnalyze(ctx context.Context, source string, extras ...symbol.Symbol) ir.IR {
	GinkgoHelper()
	parsed := MustSucceed(text.Parse(text.Text{Raw: source}))
	inter, diagnostics := text.Analyze(ctx, parsed, NewRoot(nil, extras...))
	Expect(diagnostics).To(HaveNoDiagnostics())
	return inter
}

// mustFailAnalyze parses and analyzes source like mustAnalyze, and expects
// diagnostics.
func mustFailAnalyze(
	ctx context.Context,
	source string,
	extras ...symbol.Symbol,
) *xdiagnostics.Diagnostics {
	GinkgoHelper()
	parsed := MustSucceed(text.Parse(text.Text{Raw: source}))
	_, diagnostics := text.Analyze(ctx, parsed, NewRoot(nil, extras...))
	Expect(diagnostics.Ok()).To(BeFalse(), diagnostics.String())
	return diagnostics
}

// analyzeWarnings parses and analyzes source like mustAnalyze, and returns its
// warnings.
func analyzeWarnings(
	ctx context.Context,
	source string,
	extras ...symbol.Symbol,
) []xdiagnostics.Diagnostic {
	GinkgoHelper()
	parsed := MustSucceed(text.Parse(text.Text{Raw: source}))
	_, diagnostics := text.Analyze(ctx, parsed, NewRoot(nil, extras...))
	Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())
	return testutil.Warnings(diagnostics)
}

// expectDeprecated analyzes source like mustAnalyze, and expects one deprecation
// warning that names the replacement.
func expectDeprecated(
	ctx context.Context,
	source string,
	replacement string,
	extras ...symbol.Symbol,
) {
	GinkgoHelper()
	warnings := analyzeWarnings(ctx, source, extras...)
	Expect(warnings).To(HaveLen(1))
	Expect(warnings[0].Message).To(And(
		ContainSubstring("deprecated"),
		ContainSubstring(replacement),
	))
}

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
const runMain = "\nstage {\nmain()\n}"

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
	DescribeTable("Should reject a number where the text needs a channel",
		func(ctx SpecContext, source, message string) {
			channel := func(name string, id int) symbol.Symbol {
				return symbol.Symbol{
					Name: name,
					Kind: symbol.KindChannel,
					Type: types.Chan(types.F64()),
					ID:   id,
				}
			}
			_, diagnostics := text.Analyze(
				ctx,
				MustSucceed(text.Parse(text.Text{Raw: `
					struct rig { pt chan f64 }
					func set(c chan f64) { c = 5.0 }
					func fill(r rig) { r.pt = 5.0 }
					` + source})),
				NewRoot(nil, channel("in", 100), channel("out", 200)),
			)
			Expect(*diagnostics).To(HaveLen(1), diagnostics.String())
			d := (*diagnostics)[0]
			Expect(d.Message).To(ContainSubstring(message))
			Expect(d.Notes).To(ContainElement(
				HaveField("Message", codes.ChannelNameNote),
			))
			Expect(d.Range.Start.Line).To(BeNumerically(">=", 4))
		},
		Entry("a flow argument", `in -> set(100)`,
			"argument for parameter 'c' of func 'set' must be a channel"),
		Entry("a named flow argument", `in -> set(c=100)`,
			"argument for parameter 'c' of func 'set' must be a channel"),
		Entry("a float flow argument", `in -> set(1.0)`,
			"argument for parameter 'c' of func 'set' must be a channel"),
		Entry("a flow argument that names a variable of a number", `x := 100
			in -> set(x)`,
			"argument for parameter 'c' of func 'set' must be a channel"),
		Entry("an argument in a function", `func f() { set(100) }
			in -> f()`,
			"argument for parameter 'c' of func 'set' must be a channel"),
		Entry("a struct field", `in -> fill(rig{pt=100})`,
			"field 'pt' of struct 'rig' must be a channel"),
	)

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
				Expect(after).To(HaveNoDiagnostics())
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
			sequence main() {
				counter i64 := 0
				stage s1 {
					count_ch -> counter
					counter -> out_ch
				}
			}
			stage {
			    main()
			}`
				inter := mustAnalyze(ctx, source, varResolver...)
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
			sequence main() {
				r i64 := count_ch + 1
				stage s1 {
					count_ch -> r
				}
			}
			stage {
			    main()
			}`
				diagnostics := mustFailAnalyze(ctx, source, varResolver...)
				Expect(
					diagnostics.String(),
				).To(ContainSubstring("channel-read variable"))
			},
		)

		It(
			"Should inline a never-reassigned constant flow read as a constant node",
			func(ctx SpecContext) {
				source := `
			sequence main() {
				k i64 := 5
				stage s1 {
					k -> out_ch
				}
			}
			stage {
			    main()
			}`
				inter := mustAnalyze(ctx, source, varResolver...)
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
				diagnostics := mustFailAnalyze(ctx, source, varResolver...)
				Expect(diagnostics.String()).To(ContainSubstring(
					"stateful variables cannot be declared at the top level",
				))
			},
		)

		It("Should reject a flow write to a top-level variable", func(ctx SpecContext) {
			source := `
			k i64 := 5
			sequence main() {
				stage s1 {
					count_ch -> k
				}
			}
			stage {
			    main()
			}`
			diagnostics := mustFailAnalyze(ctx, source, varResolver...)
			Expect(diagnostics.String()).To(
				ContainSubstring("cannot reassign top-level variable"),
			)
		})

		It(
			"Should lower a written stateful variable to a stateful_variable node",
			func(ctx SpecContext) {
				source := `
			sequence main() {
				total i64 $= 0
				stage s1 {
					count_ch -> total
				}
			}
			stage {
			    main()
			}`
				inter := mustAnalyze(ctx, source, varResolver...)
				vars := variableNodes(inter)
				Expect(vars).To(HaveLen(1))
				Expect(vars[0].Type).To(Equal("stateful_variable"))
			},
		)

		It(
			"Should bind a derivation's trigger read to the alias's register",
			func(ctx SpecContext) {
				source := `
			sequence main() {
				p := count_ch
				r i64 := p + 1
				stage s1 {
					p = out_ch
				}
			}
			stage {
			    main()
			}`
				inter := mustAnalyze(ctx, source, varResolver...)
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
				inter := mustAnalyze(ctx, source, resolver...)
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
			sequence main() {
				p := sensor_f
				stage s1 {
					p -> math.avg() -> out_f
				}
				stage s2 {
					p = backup_f
				}
			}
			stage {
			    main()
			}`
				inter := mustAnalyze(ctx, source, resolver...)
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
				source := "import time\n" + declaration +
					"\ncount_ch -> time.wait(duration=d) -> flag_ch"
				inter, diagnostics := analyzeText(ctx, source)
				Expect(diagnostics).To(HaveNoDiagnostics())
				duration := MustBeOK(
					findNodeByKey(inter.Nodes, "time.wait_0").Inputs.Get("duration"),
				)
				Expect(duration.Type).To(Equal(types.TimeSpan()))
				Expect(duration.Value).To(Equal(expected))
			},
			Entry("inferred seconds", `d := 5s`, 5*telem.Second),
			Entry("inferred milliseconds", `d := 500ms`, 500*telem.Millisecond),
			Entry("typed milliseconds from seconds", `d i64 ms := 5s`, 5*telem.Second),
			Entry("typed nanoseconds", `d i64 ns := 5s`, 5*telem.Second),
			Entry("negated", `d := -5s`, -5*telem.Second),
			Entry("double negated", `d := --5s`, 5*telem.Second),
			Entry("a rate into a typed time span",
				`d i64 ms := 10hz`, 100*telem.Millisecond),
			Entry("an integer above 2^53",
				`d := 9007199254740993us`, telem.TimeSpan(9007199254740993000)),
			Entry("a cast of an integer above 2^53",
				`d i64 ns := i64 us(9007199254740993)`,
				telem.TimeSpan(9007199254740993000)),
		)

		DescribeTable("Should give the period of an interval the period of a rate",
			func(ctx SpecContext, declaration, rate string, expected telem.TimeSpan) {
				source := "import time\n" + declaration +
					"\ncount_ch -> time.interval(period=" + rate + ") -> flag_ch"
				inter, diagnostics := analyzeText(ctx, source)
				Expect(diagnostics).To(HaveNoDiagnostics())
				period := MustBeOK(
					findNodeByKey(inter.Nodes, "time.interval_0").Inputs.Get("period"),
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

		DescribeTable(
			"Should give the period of an interval the period of a rate parameter",
			func(ctx SpecContext, argument string, expected telem.TimeSpan) {
				source := "import time\nv := 10hz\n" +
					"stage s(r i64 hz) {\n" +
					"count_ch -> time.interval(period=r) -> flag_ch\n}\n" +
					"true => s(r=" + argument + ")"
				inter, diagnostics := analyzeText(ctx, source)
				Expect(diagnostics).To(HaveNoDiagnostics())
				period := MustBeOK(
					findNodeByKey(inter.Nodes, "time.interval_0").Inputs.Get("period"),
				)
				Expect(period.Type).To(Equal(types.TimeSpan()))
				Expect(period.Value).To(Equal(expected))
			},
			Entry("a literal", "10hz", 100*telem.Millisecond),
			Entry("a literal in kilohertz", "1khz", telem.Millisecond),
			Entry("a variable", "v", 100*telem.Millisecond),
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
				"sequence main() {\nr := 10hz\nstage s1 {\nr = 20hz\n"+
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
				Expect(diagnostics).To(HaveNoDiagnostics())
			},
			Entry("a literal for a wait",
				"import time\ncount_ch -> time.wait(duration=i64 ns(10hz)) -> flag_ch"),
			Entry("a variable for a wait",
				"import time\nr := 10hz\n"+
					"count_ch -> time.wait(duration=i64 ns(r)) -> flag_ch"),
			Entry("a variable for a function in a function",
				"func hold(x i64 ns) i64 ns {\nreturn x\n}\n"+
					"func f(r i64 hz) i64 ns {\nreturn hold(i64 ns(r))\n}"),
		)

		var (
			minutes = units.In(types.I64(), "min")
			seconds = units.In(types.I64(), "s")
			bar     = units.In(types.F64(), "bar")
		)

		DescribeTable(
			"Should convert a literal to the unit of the variable it is written to",
			func(
				ctx SpecContext,
				declaration, write string,
				expected any,
				literal, variable types.Type,
			) {
				source := "sequence main() {\n" + declaration + "\nstage s1 {\n" + write +
					" -> d\n}\n}" + runMain
				inter, diagnostics := analyzeText(ctx, source)
				Expect(diagnostics).To(HaveNoDiagnostics())
				value := MustBeOK(
					findNodeByKey(inter.Nodes, "const_0").Inputs.Get("value"),
				)
				Expect(value.Value).To(Equal(expected))
				Expect(value.Type).To(Equal(literal))
				register := MustBeOK(
					findNodeByKey(
						inter.Nodes,
						"var_d_0",
					).Outputs.Get(
						ir.DefaultOutputParam,
					),
				)
				Expect(register.Type).To(Equal(variable))
			},
			Entry("seconds into minutes",
				`d := 1min`, `120s`, telem.TimeSpan(2), minutes, minutes),
			Entry("minutes into seconds",
				`d := 30s`, `2min`, telem.TimeSpan(120), seconds, seconds),
			Entry("the same unit",
				`d := 1min`, `2min`, telem.TimeSpan(2), minutes, minutes),
			Entry("a typed variable",
				`d i64 min := 1min`, `120s`, telem.TimeSpan(2), minutes, minutes),
			Entry("no unit on the literal",
				`d := 1min`, `5`, int64(5), types.I64(), minutes),
			Entry("a pressure", `d := 1.0bar`, `200.0kPa`, 2.0, bar, bar),
		)

		DescribeTable(
			"Should convert a variable written to a variable of another unit",
			func(ctx SpecContext, declarations, write, from, to string, truncates bool) {
				source := "sequence main() {\n" + declarations + "\nstage s1 {\n" + write +
					"\ncount_ch -> f\"{d} {other}\" -> msg_ch\n}\n}" + runMain
				resolver := append([]symbol.Symbol{{
					Name: "msg_ch",
					Kind: symbol.KindChannel,
					Type: types.Chan(types.String()),
					ID:   950,
				}}, varResolver...)
				parsed := MustSucceed(text.Parse(text.Text{Raw: source}))
				inter, diagnostics := text.Analyze(
					ctx,
					parsed,
					NewRoot(nil, resolver...),
				)
				if truncates {
					Expect(*diagnostics).To(ConsistOf(
						HaveField("Code", codes.UnitPrecisionLoss.Code),
					))
				} else {
					Expect(diagnostics).To(HaveNoDiagnostics())
				}
				scale := findNodeByKey(inter.Nodes, "scale_0")
				Expect(scale.Type).To(Equal(compiler.ScaleSyntheticPrefix + "scale_0"))
				Expect(scale.Inputs[0].Type.Unit.Name).To(Equal(from))
				Expect(scale.Outputs[0].Type.Unit.Name).To(Equal(to))
				fn := MustBeOK(inter.Functions.Find(scale.Type))
				Expect(fn.Inputs).To(Equal(scale.Inputs))
				Expect(fn.Outputs).To(Equal(scale.Outputs))
				register := findNodeByKey(inter.Nodes, "var_d_0")
				Expect(register.Outputs[0].Type.Unit.Name).To(Equal(to))
				Expect(hasEdge(inter, "scale_0", "var_d_0")).To(BeTrue())
			},
			Entry("a flow into a larger unit",
				"d := 1min\nother := 120s", `other -> d`, "s", "min", true),
			Entry("a flow into a smaller unit",
				"d := 60s\nother := 2min", `other -> d`, "min", "s", false),
			Entry(
				"typed variables",
				"d i64 ms := 1s\nother i64 min := 2min",
				`other -> d`,
				"min",
				"ms",
				false,
			),
			Entry(
				"floats",
				"d := 1.0bar\nother := 250.0kPa",
				`other -> d`,
				"kPa",
				"bar",
				false,
			),
			Entry(
				"a reassigned source",
				"d := 1min\nother := 120s",
				"180s -> other\nother -> d",
				"s",
				"min",
				true,
			),
		)

		It(
			"Should convert a routed value written to a variable of another unit",
			func(ctx SpecContext) {
				inter := mustAnalyze(ctx, `
			func split() {v i64} (hi i64 s, lo i64) {
			    hi = v
			    lo = v
			}
			sequence main() {
			    d i64 ms := 0
			    stage s1 {
			        count_ch -> split() -> { hi: d }
			    }
			}`+runMain, varResolver...)
				scale := findNodeByKey(inter.Nodes, "scale_0")
				Expect(scale.Inputs[0].Type.Unit.Name).To(Equal("s"))
				Expect(scale.Outputs[0].Type.Unit.Name).To(Equal("ms"))
				Expect(hasEdge(inter, "split_0", "scale_0")).To(BeTrue())
				Expect(hasEdge(inter, "scale_0", "var_d_0")).To(BeTrue())
			},
		)

		It(
			"Should convert from the unit of the last node in a routed chain",
			func(ctx SpecContext) {
				inter := mustAnalyze(ctx, `
			func split() {v i64} (hi i64 s, lo i64) {
			    hi = v
			    lo = v
			}
			func to_min() {x i64 s} i64 min {
			    return i64 min(x)
			}
			sequence main() {
			    d i64 ms := 0
			    stage s1 {
			        count_ch -> split() -> { hi: to_min() -> d }
			    }
			}`+runMain, varResolver...)
				scale := findNodeByKey(inter.Nodes, "scale_0")
				Expect(scale.Inputs[0].Type.Unit.Name).To(Equal("min"))
				Expect(scale.Outputs[0].Type.Unit.Name).To(Equal("ms"))
				Expect(hasEdge(inter, "split_0", "to_min_0")).To(BeTrue())
				Expect(hasEdge(inter, "to_min_0", "scale_0")).To(BeTrue())
				Expect(hasEdge(inter, "scale_0", "var_d_0")).To(BeTrue())
			},
		)

		DescribeTable("Should warn when a converted write truncates an integer",
			func(ctx SpecContext, declarations, write string, warns bool) {
				source := "sequence main() {\n" + declarations + "\nstage s1 {\n" + write +
					"\n}\n}"
				_, diagnostics := analyzeText(ctx, source)
				if !warns {
					Expect(diagnostics).To(HaveNoDiagnostics())
					return
				}
				Expect(*diagnostics).To(ConsistOf(
					HaveField("Code", codes.UnitPrecisionLoss.Code),
				))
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
				loss := HaveField("Code", codes.UnitPrecisionLoss.Code)
				Expect(*diagnostics).To(ConsistOf(lo.RepeatBy(
					warnings,
					func(int) any { return loss },
				)))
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
				"sequence main() {\nd i64 s := 1500ms\nstage s1 {\nd -> count_ch\n}\n}",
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
			Entry("a rate parameter with a period that rounds to 0",
				"import time\nstage s(r i64 hz) {\n"+
					"count_ch -> time.interval(period=r) -> flag_ch\n}\n"+
					"true => s(r=3000mhz)", 1),
			Entry(
				"a rate variable with a period that rounds to 0",
				"import time\nv := 3000mhz\ncount_ch -> time.interval(period=v) -> flag_ch",
				1,
			),
			Entry("a rate variable bound to a parameter with a period that rounds to 0",
				"import time\nv := 3000mhz\nstage s(r i64 hz) {\n"+
					"count_ch -> time.interval(period=r) -> flag_ch\n}\n"+
					"true => s(r=v)", 1),
			Entry("a parameter that truncates an integer",
				"func hold(x i64 s) i64 s {\nreturn x\n}\n"+
					"stage s(d i64 ms) {\ncount_ch -> hold(x=d) -> sink_ch\n}\n"+
					"true => s(d=1500ms)", 1),
			Entry("a smaller unit by a factor that is not whole",
				"func f(x i64 psi) i64 Pa {\nreturn x\n}", 1),
			Entry("a literal by a factor that is not whole",
				"func f() i64 Pa {\ny i64 Pa := 5psi\nreturn y\n}", 1),
			Entry("a calculation by a factor that is not whole",
				"func f(x i64 psi, y i64 Pa) i64 Pa {\nreturn x + y\n}", 1),
			Entry("a calculation by a whole factor",
				"func f(x i64 s, y i64 ms) i64 ms {\nreturn x + y\n}", 0),
			Entry("a comparison of two temperatures, which keeps the fraction",
				"func f(x i32 degC, y i32 K) bool {\nreturn x > y\n}", 0),
			Entry("a product with units that cancel to less than 1",
				"func f(x i64 hz, y i64 ms) i64 {\nreturn x * y\n}", 1),
			Entry("a compound product with units that cancel to less than 1",
				"func f(x i64 hz, y i64 ms) i64 hz {\nz := x\nz *= y\nreturn z\n}", 1),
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
			Entry("an assignment to a variable in another temperature",
				"func f(x i32 degC) {\nd i32 degF := 32\nd = x\n}",
				"func f(x i32 degC) {\nd f64 degF := 32\nd = f64 degC(x)\n}",
				"func f(x i32 degC) {\nd i32 degC := 0\nd = x\n}"),
			Entry("a declaration far under one of the larger unit",
				"func f() {\nd i64 min := 1ns\n}",
				"func f() {\nd f64 min := 1ns\n}",
				"func f() {\nd i64 ns := 1ns\n}"),
			Entry("a 32-bit declaration far under one of the larger unit",
				"func f() {\nx i32 K := 6pK\n}",
				"func f() {\nx f64 K := 6pK\n}",
				"func f() {\nx i32 pK := 6pK\n}"),
			Entry("an assignment of a literal far under one of the larger unit",
				"func f() {\nd i64 min := 0min\nd = 1ns\n}",
				"func f() {\nd f64 min := 0min\nd = 1ns\n}",
				"func f() {\nd i64 ns := 0ns\nd = 1ns\n}"),
			Entry("a variable that moves to a unit that no literal can hold",
				"func f(x i64 mm/s) {\nv i64 m/s := 5\nv = x\n}",
				"func f(x i64 mm/s) {\nv f64 m/s := 5\nv = f64 mm/s(x)\n}",
				"func f(x i64 mm/s) {\nv i64 mm/s := 5000\nv = x\n}"),
			Entry("a literal that moves to a unit that no literal can hold",
				"func f(x i64 mm/s) {\nv i64 kph := 36kph\nv = x\n}",
				"func f(x i64 mm/s) {\nv f64 kph := 36kph\nv = f64 mm/s(x)\n}"),
			Entry(
				"a flow of a variable",
				"sequence main() {\nd := 1min\nspan := 90s\nstage s1 {\nspan -> d\n}\n}",
				"sequence main() {\nd f64 min := 1min\nspan := 90s\n"+
					"stage s1 {\nf64 s(span) -> d\n}\n}",
				"sequence main() {\nd := 60s\nspan := 90s\nstage s1 {\nspan -> d\n}\n}",
			),
			Entry("a flow of a calculation",
				"sequence main() {\nd := 1min\nspan := 90s\n"+
					"stage s1 {\nspan * 60 -> d\n}\n}",
				"sequence main() {\nd f64 min := 1min\nspan := 90s\n"+
					"stage s1 {\nf64 s(span * 60) -> d\n}\n}",
				"sequence main() {\nd := 60s\nspan := 90s\n"+
					"stage s1 {\nspan * 60 -> d\n}\n}"),
			Entry("a flow of a literal",
				"sequence main() {\nd $= 1min\nstage s1 {\n90s -> d\n}\n}",
				"sequence main() {\nd f64 min $= 1min\nstage s1 {\n90s -> d\n}\n}",
				"sequence main() {\nd $= 60s\nstage s1 {\n90s -> d\n}\n}"),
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
				Expect(*diagnostics).To(ConsistOf(lo.RepeatBy(
					warnings,
					func(int) any { return HaveField("Code", codes.UnitDropped.Code) },
				)))
			},
			Entry(
				"a declaration in a function",
				"func f() {\nd i64 ms := i64(5s)\n}",
				1,
			),
			Entry(
				"a declaration in a sequence",
				"sequence main() {\nd i64 ms := i64(5s)\nstage s1 {\nd -> count_ch\n}\n}",
				1,
			),
			Entry("an assignment of a variable",
				"func f(x i64 s) {\nd i64 ms := 0ms\nd = i64(x)\n}", 1),
			Entry("an assignment in a stage",
				"sequence main() {\nd i64 ms := 0ms\nstage s1 {\nd = i64(5s)\n}\n}", 1),
			Entry("a result", "func f(x i64 s) i64 ms {\nreturn i64(x)\n}", 1),
			Entry("an argument",
				"func g(m i64 ms) {\n}\nfunc f(x i64 s) {\ng(i64(x))\n}", 1),
			Entry("an input", "import time\nsequence main() {\nt := 5s\nstage s1 {\n"+
				"count_ch -> time.wait(i64(t)) -> flag_ch\n}\n}", 1),
			Entry("the same unit", "func f() {\nd i64 s := i64(5s)\n}", 0),
			Entry("another dimension", "func f() {\nd i64 psi := i64(5s)\n}", 0),
			Entry("a target with no unit", "func f() {\nd i64 := i64(5s)\n}", 0),
			Entry("a cast with a unit", "func f() {\nd i64 ms := i64 s(5)\n}", 0),
		)

		It(
			"Should give a number divided by a unit value one over the unit",
			func(ctx SpecContext) {
				_, diagnostics := analyzeText(
					ctx,
					"func f(t i64 s) i64 hz {\nreturn 10 / t\n}",
				)
				Expect(diagnostics).To(HaveNoDiagnostics())
			},
		)

		DescribeTable("Should check a compound product or quotient as its calculation",
			func(ctx SpecContext, declaration, op, message string) {
				for _, write := range []string{"x " + op + "= t", "x = x " + op + " t"} {
					_, diagnostics := analyzeText(ctx, "func f(t i64 s) {\nx "+
						declaration+"\n"+write+"\n}")
					if message == "" {
						Expect(diagnostics).To(HaveNoDiagnostics())
						continue
					}
					Expect(diagnostics.String()).To(ContainSubstring(message))
				}
			},
			Entry("a number divided by a unit value", `i64 := 10`, "/",
				"'x' has no unit and cannot take a value in 1/s"),
			Entry("a number times a unit value", `i64 := 10`, "*",
				"'x' has no unit and cannot take a value in s"),
			Entry("two units of one dimension", `i64 min := 4min`, "*",
				"cannot write s² to 'x' (min)"),
			Entry("two units of two dimensions", `i64 psi := 4psi`, "/",
				"cannot write psi/s to 'x' (psi)"),
			Entry("a series and a unit value", `series i64 psi := [4psi]`, "*",
				"cannot write psi·s to 'x' (psi)"),
		)

		DescribeTable(
			"Should warn when the conversion of an integer series truncates it",
			func(ctx SpecContext, body string, warnings int) {
				_, diagnostics := analyzeText(ctx, "func f() {\n"+body+"\n}")
				Expect(diagnostics.Errors()).To(BeEmpty(), diagnostics.String())
				Expect(*diagnostics).To(HaveLen(warnings), diagnostics.String())
				for _, d := range *diagnostics {
					Expect(d.Code).To(Equal(codes.UnitPrecisionLoss.Code))
				}
			},
			Entry("a sum by a factor that is not whole",
				"xs := [5psi]\nys := xs + 1Pa", 1),
			Entry("a product by a factor that is not whole",
				"xs := [5psi]\nys := xs * 1Pa", 1),
			Entry("a comparison by a factor that is not whole",
				"xs := [5psi]\nbs := xs > 1Pa", 1),
			Entry("a compound product by a factor that is not whole",
				"xs := [5psi]\nxs *= 50pct", 1),
			Entry("a series by a factor that is not whole",
				"xs := [5psi]\nps := [5Pa]\nys := xs + ps", 1),
			Entry("a write to a larger unit",
				"xs := [1500ms]\nys series i64 s := xs", 1),
			Entry("a 32-bit series by a factor that does not fit",
				"xs series i32 min := [5min]\nys := xs + 1ns", 0),
			Entry("a float series", "xs := [5.0psi]\nys := xs + 1.0Pa", 0),
			Entry("a whole factor", "xs := [5min]\nys := xs + 1s", 0),
		)

		It("Should warn when a series in the smaller unit meets a value by a factor "+
			"that is not whole", func(ctx SpecContext) {
			_, diagnostics := analyzeText(
				ctx,
				"func f() {\nps := [5Pa]\nys := ps + 1psi\n}",
			)
			Expect(*diagnostics).To(ConsistOf(
				HaveField("Code", codes.UnitPrecisionLoss.Code),
			))
		})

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
			Entry("a float literal into a float",
				"func f() {\nd f64 ms := f64(1.5s)\n}",
				"func f() {\nd f64 ms := 1.5s\n}",
				"func f() {\nd f64 ms := 1.5ms\n}"),
			Entry("a rate for a time span",
				"func f(x i64 hz) {\nd i64 ms := 0ms\nd = i64(x)\n}",
				"func f(x i64 hz) {\nd i64 ms := 0ms\nd = i64 ms(x)\n}"),
			Entry("a literal for a unit that no literal can hold",
				"func f() {\nv f64 m/s := f64(5mph)\n}",
				"func f() {\nv f64 m/s := 5mph\n}"),
		)

		DescribeTable("Should reject a value with a unit for a name with no unit",
			func(ctx SpecContext, source, message string, fixed ...string) {
				found := expectFixes(ctx, source, codes.UnitMissing.Code, fixed)
				Expect(found.Message).To(Equal("missing unit: " + message))
			},
			Entry("an assignment",
				"import time\nsequence main() {\nlast $= 0\n"+
					"stage s1 {\nlast = time.now()\n}\n}",
				"'last' has no unit and cannot take a value in ns",
				"import time\nsequence main() {\nlast i64 ns $= 0\n"+
					"stage s1 {\nlast = time.now()\n}\n}",
				"import time\nsequence main() {\nlast $= 0\n"+
					"stage s1 {\nlast = i64(time.now())\n}\n}"),
			Entry(
				"an assignment after a read",
				"import time\nsequence main() {\nlast $= 0\nq i64 ns := 0\nstage s1 {\n"+
					"q = last + 5\nlast = time.now()\n}\n}",
				"'last' has no unit and cannot take a value in ns",
				"import time\nsequence main() {\nlast i64 ns $= 0\nq i64 ns := 0\nstage s1 {\n"+
					"q = last + 5\nlast = time.now()\n}\n}",
				"import time\nsequence main() {\nlast $= 0\nq i64 ns := 0\nstage s1 {\n"+
					"q = last + 5\nlast = i64(time.now())\n}\n}",
			),
			Entry("a flow of a literal",
				"sequence main() {\nlast i64 := 0\nstage s1 {\n5s -> last\n}\n}",
				"'last' has no unit and cannot take a value in s",
				"sequence main() {\nlast i64 s := 0\nstage s1 {\n5s -> last\n}\n}",
				"sequence main() {\nlast i64 := 0\nstage s1 {\ni64(5s) -> last\n}\n}"),
			Entry(
				"a flow to a variable with no type",
				"sequence main() {\nlast := 0.0\nstage s1 {\n5.0psi -> last\n}\n}",
				"'last' has no unit and cannot take a value in psi",
				"sequence main() {\nlast f64 psi := 0.0\nstage s1 {\n5.0psi -> last\n}\n}",
				"sequence main() {\nlast := 0.0\nstage s1 {\nf64(5.0psi) -> last\n}\n}",
			),
			Entry("a flow of a variable",
				"sequence main() {\nlast i64 := 0\nspan := 5s\n"+
					"stage s1 {\nspan -> last\n}\n}",
				"'last' has no unit and cannot take a value in s",
				"sequence main() {\nlast i64 s := 0\nspan := 5s\n"+
					"stage s1 {\nspan -> last\n}\n}",
				"sequence main() {\nlast i64 := 0\nspan := 5s\n"+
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
			Entry("a series",
				"func f() {\nps := [0.0]\nps = [2.0V] * 3.0A\n}",
				"'ps' has no unit and cannot take a value in W",
				"func f() {\nps series f64 W := [0.0]\nps = [2.0V] * 3.0A\n}"),
			Entry("a variable declared from a variable",
				"func f(x i64 s, y i64) {\nd i64 := y\nd = x\n}",
				"'d' has no unit and cannot take a value in s",
				"func f(x i64 s, y i64) {\nd i64 := y\nd = i64(x)\n}"),
			Entry("a result in a quotient",
				"func f(d f64 m, t f64 s) f64 {\nreturn d / t\n}",
				"the result of 'f' has no unit and cannot take a value in m/s",
				"func f(d f64 m, t f64 s) f64 m/s {\nreturn d / t\n}",
				"func f(d f64 m, t f64 s) f64 {\nreturn f64(d / t)\n}"),
			Entry("a result that no type can hold",
				"func f(p f64 psi) f64 {\nreturn 1 / p\n}",
				"the result of 'f' has no unit and cannot take a value in 1/psi",
				"func f(p f64 psi) f64 {\nreturn f64(1 / p)\n}"),
		)

		DescribeTable("Should accept a value with a unit where the unit has a place",
			func(ctx SpecContext, source string) {
				_, diagnostics := analyzeText(ctx, source)
				Expect(diagnostics).To(HaveNoDiagnostics())
			},
			Entry("a declaration, which takes the unit",
				"import time\nfunc f() i64 ns {\nstart i64 := time.now()\n"+
					"start = time.now()\nreturn start\n}"),
			Entry("a cast, which drops the unit",
				"import time\nfunc f(start i64) i64 {\nreturn start\n}\n"+
					"func g() i64 {\nreturn f(i64(time.now()))\n}"),
			Entry("a channel with no unit",
				"sequence main() {\nstage s1 {\n5s -> count_ch\n}\n}"),
		)

		DescribeTable(
			"Should reject a rate for a series of time spans",
			func(ctx SpecContext, body, target string) {
				_, diagnostics := analyzeText(ctx,
					"func f() series i64 ms {\nr := 10hz\nxs := [10hz]\n"+
						"ys series i64 ms $= [1ms]\n"+body+"\n}")
				Expect(diagnostics.Errors()).To(HaveLen(1), diagnostics.String())
				Expect(diagnostics.Errors()[0].Message).To(Equal(
					"incompatible dimensions: cannot write hz to " + target + " (ms)",
				))
			},
			Entry(
				"a declared literal",
				"zs series i64 ms := [10hz]\nreturn zs",
				"'zs'",
			),
			Entry("a declared variable", "zs series i64 ms := xs\nreturn zs", "'zs'"),
			Entry(
				"a stateful literal",
				"zs series i64 ms $= [10hz]\nreturn zs",
				"'zs'",
			),
			Entry("an assigned literal", "ys = [10hz]\nreturn ys", "'ys'"),
			Entry("an assigned variable", "ys = xs\nreturn ys", "'ys'"),
			Entry("an added literal", "ys += [10hz]\nreturn ys", "'ys'"),
			Entry("a subtracted variable", "ys -= xs\nreturn ys", "'ys'"),
			Entry("a number that each element adds", "ys += r\nreturn ys", "'ys'"),
			Entry("a returned literal", "return [10hz]", "the result of 'f'"),
			Entry("a negated returned literal", "return -[10hz]", "the result of 'f'"),
			Entry("a returned variable", "return xs", "the result of 'f'"),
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
				source := "sequence main() {\na := 5s\nb := 0.5ms\nstage s1 {\n" + write +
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
				source := "import time\nsequence main() {\nd := 1ms\nt := 120s\n" +
					"u f64 ms $= 5.0s\nc := t + t\nstage s1 {\n" + statement + "\n}\n}"
				_, diagnostics := analyzeText(ctx, source)
				Expect(diagnostics).To(HaveNoDiagnostics())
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
				Expect(diagnostics).To(HaveNoDiagnostics())
			})

		DescribeTable("Should accept a calculation in the unit of its target",
			func(ctx SpecContext, statement string) {
				source := "import time\nsequence main() {\nd := 1min\nn i64 ns := 5s\n" +
					"stage s1 {\n" + statement + "\n}\n}"
				_, diagnostics := analyzeText(ctx, source)
				Expect(diagnostics).To(HaveNoDiagnostics())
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
					"sequence main() {\nd i64 s := 120s\nstage s1 {\n" + body + "\n}\n}"
				_, diagnostics := analyzeText(ctx, source)
				if !warns {
					Expect(diagnostics).To(HaveNoDiagnostics())
					return
				}
				Expect(*diagnostics).To(ConsistOf(
					HaveField("Code", codes.UnitPrecisionLoss.Code),
				))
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
				source := "sequence main() {\n" + declarations + "\nstage s1 {\n" + write +
					"\n}\n}"
				inter, diagnostics := analyzeText(ctx, source)
				Expect(diagnostics).To(HaveNoDiagnostics())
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
				"sequence main() {\nd := 1min\nother := 100psi\nstage s1 {\nother -> d\n}\n}",
				"incompatible dimensions: cannot write psi to 'd' (min)",
			),
			Entry(
				"an assignment of another dimension",
				"sequence main() {\nd := 1min\nother := 100psi\nstage s1 {\nd = other\n}\n}",
				"incompatible dimensions: cannot write psi to 'd' (min)",
			),
			Entry("a literal of another dimension",
				"sequence main() {\nd := 1min\nstage s1 {\n5psi -> d\n}\n}",
				"incompatible"),
			Entry("a float into an integer",
				"sequence main() {\nd := 5\nstage s1 {\n2.5 -> d\n}\n}",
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
			sequence main() {
			    d := 5s
			    stage s1 {
			        d = 6s
			        count_ch -> hold(x=d) -> sink_ch
			    }
			}
			stage {
			    main()
			}`
			inter, diagnostics := analyzeText(ctx, source)
			Expect(diagnostics).To(HaveNoDiagnostics())
			scale := findNodeByKey(inter.Nodes, "scale_0")
			Expect(scale.Type).To(Equal(compiler.ScaleSyntheticPrefix + "scale_0"))
			Expect(scale.Inputs[0].Type).To(Equal(
				types.VarRef(MustBeOK(
					findNodeByKey(
						inter.Nodes,
						"var_d_0",
					).Outputs.Get(
						ir.DefaultOutputParam,
					),
				).Type, "var_d_0"),
			))
			x := MustBeOK(findNodeByKey(inter.Nodes, "hold_0").Inputs.Get("x"))
			Expect(x.Type).To(Equal(types.VarRef(types.TimeSpan(), "scale_0")))
			Expect(x.Value).To(Equal(5 * telem.Second))
			Expect(hasEdge(inter, nodeReading(inter, 901), "scale_0")).To(BeTrue(),
				"the trigger must fire the conversion")
		})

		It("Should stamp both units on a reassigned variable of another unit", func(
			ctx SpecContext,
		) {
			source := `
			import time
			sequence main() {
			    d := 5s
			    stage s1 {
			        d = 6s
			        count_ch -> time.wait(duration=d) -> flag_ch
			    }
			}
			stage {
			    main()
			}`
			inter, diagnostics := analyzeText(ctx, source)
			Expect(diagnostics).To(HaveNoDiagnostics())
			duration := MustBeOK(
				findNodeByKey(inter.Nodes, "time.wait_0").Inputs.Get("duration"),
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
			import time
			sequence main() {
			    r := 10hz
			    stage s1 {
			        r = 20hz
			        count_ch -> time.interval(period=r) -> flag_ch
			    }
			}
			stage {
			    main()
			}`
			inter, diagnostics := analyzeText(ctx, source)
			Expect(diagnostics).To(HaveNoDiagnostics())
			period := MustBeOK(
				findNodeByKey(inter.Nodes, "time.interval_0").Inputs.Get("period"),
			)
			Expect(period.Type.Kind).To(Equal(types.KindVarRef))
			Expect(period.Type.Unit.Name).To(Equal("ns"))
			Expect(period.Type.Elem.Unit.Name).To(Equal("hz"))
			Expect(types.InputPeriod(period.Type)).To(Equal(1e9))
			Expect(period.Value).To(Equal(100 * telem.Millisecond))
		})

		It("Should give a computed rate the unit of the input", func(ctx SpecContext) {
			source := "import time\n" +
				"count_ch -> time.interval(period=25hz+25hz) -> flag_ch"
			inter, diagnostics := analyzeText(ctx, source)
			Expect(diagnostics).To(HaveNoDiagnostics())
			period := MustBeOK(
				findNodeByKey(inter.Nodes, "time.interval_0").Inputs.Get("period"),
			)
			arg := findNodeByKey(inter.Nodes, period.Type.Name)
			Expect(arg.Type).To(HavePrefix("expression_"))
			Expect(arg.Outputs[0].Type).To(Equal(types.TimeSpan()))
		})

		It("Should sample a computed config input per fire", func(ctx SpecContext) {
			source := "import time\ncount_ch -> time.wait(duration=1s+1s) -> flag_ch"
			inter := mustAnalyze(ctx, source, varResolver...)
			duration := MustBeOK(
				findNodeByKey(inter.Nodes, "time.wait_0").Inputs.Get("duration"),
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
			sequence main() {
				fp str := "init"
				stage s1 {
					1 -> stamp(tag="seed") -> fp
					flag_ch -> stamp(tag=fp) -> out_str
				}
			}
			stage {
			    main()
			}`
				inter := mustAnalyze(ctx, source, resolver...)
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
			import time
			sequence main() {
				d := 1ns
				stage s1 {
					span_ch -> d
					flag_ch -> time.wait(duration=d) -> done_ch
				}
			}
			stage {
			    main()
			}`
				inter := mustAnalyze(ctx, source, resolver...)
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
			sequence main() {
				k str := "abc"
				stage s1 {
					flag_ch -> stamp(tag=k) -> out_str
				}
			}
			stage {
			    main()
			}`
				inter := mustAnalyze(ctx, source, resolver...)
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
			sequence main() {
				acc i64 $= 5
				stage s1 {
					count_ch -> acc
					flag_ch -> my_func(tag=acc) -> out_ch
				}
			}
			stage {
			    main()
			}`
				inter := mustAnalyze(ctx, source, varResolver...)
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
			import time
			sequence main() {
				d $= 1ns
				stage s1 {
					span_ch -> d
					flag_ch -> time.wait(duration=d) -> done_ch
				}
			}
			stage {
			    main()
			}`
				inter := mustAnalyze(ctx, source, resolver...)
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
			sequence main() {
				acc i64 $= 7
				stage s1 {
					flag_ch -> my_func(tag=acc) -> out_ch
				}
			}
			stage {
			    main()
			}`
				inter := mustAnalyze(ctx, source, varResolver...)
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
			import time
			sequence main() {
				d := i64 ns(1s)
				stage s1 {
					flag_ch -> time.wait(duration=d) -> done_ch
				}
			}
			stage {
			    main()
			}`
			inter := mustAnalyze(ctx, source, resolver...)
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
			import time
			sequence main() {
				d := i64 ns(1s)
				stage s1 {
					span_ch -> d
					flag_ch -> time.wait(duration=d) -> done_ch
				}
			}
			stage {
			    main()
			}`
				inter := mustAnalyze(ctx, source, resolver...)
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

		It("Should inline a folded plain()-cast initializer", func(ctx SpecContext) {
			source := `
			func my_func(tag i64) {n u8} i64 {
				return tag
			}
			sequence main() {
				k := i64(5)
				stage s1 {
					flag_ch -> my_func(tag=k) -> out_ch
				}
			}
			stage {
			    main()
			}`
			inter := mustAnalyze(ctx, source, varResolver...)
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
			sequence main() {
				a := 1
				k := i64(a)
				stage s1 {
					flag_ch -> my_func(tag=k) -> out_ch
				}
			}
			stage {
			    main()
			}`
				inter := mustAnalyze(ctx, source, varResolver...)
				tag := MustBeOK(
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
			sequence main() {
				r := count_ch + 1
				stage s1 {
					flag_ch -> my_func(tag=r) -> out_ch
				}
			}
			stage {
			    main()
			}`
				inter := mustAnalyze(ctx, source, varResolver...)
				tag := MustBeOK(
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
			sequence main() {
				r := count_ch + 1
				stage s1 {
					reader(channel=r) -> out_ch
				}
			}
			stage {
			    main()
			}`
				diagnostics := mustFailAnalyze(ctx, source, varResolver...)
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
			import time
			sequence main() {
				r := span_ch + 1ns
				stage s1 {
					flag_ch -> time.wait(duration=r) -> done_ch
				}
			}
			stage {
			    main()
			}`
				inter := mustAnalyze(ctx, source, resolver...)
				duration := MustBeOK(
					findNodeByKey(inter.Nodes, "time.wait_0").Inputs.Get("duration"),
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
				sequence main() {
					t := "hello"
					stage s1 {
						str_ch -> t
						flag_ch -> t -> out_str
					}
				}
				stage {
				    main()
				}`
					inter := mustAnalyze(ctx, source, resolver...)
					noEmptyEdgeTargets(inter)
					vars := variableNodes(inter)
					Expect(vars).To(HaveLen(1))
					reads := liveReads(inter)
					Expect(reads).To(HaveLen(1))
					p := MustBeOK(reads[0].Inputs.Get("value"))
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
				sequence main() {
					k i64 := 5
					stage s1 {
						flag_ch -> k -> out_ch
					}
					stage s2 {
						k = 9
					}
				}
				stage {
				    main()
				}`
					inter := mustAnalyze(ctx, source, varResolver...)
					noEmptyEdgeTargets(inter)
					vars := variableNodes(inter)
					Expect(vars).To(HaveLen(1))
					reads := liveReads(inter)
					Expect(reads).To(HaveLen(1))
					p := MustBeOK(reads[0].Inputs.Get("value"))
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
				sequence main() {
					k i64 := 5
					stage s1 {
						count_ch -> k
						k -> out_ch
					}
				}
				stage {
				    main()
				}`
					inter := mustAnalyze(ctx, source, varResolver...)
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
				sequence main() {
					t := "hello"
					stage s1 {
						flag_ch -> t -> out_str
					}
				}
				stage {
				    main()
				}`
					inter := mustAnalyze(ctx, source, resolver...)
					noEmptyEdgeTargets(inter)
					vars := variableNodes(inter)
					Expect(vars).To(HaveLen(1))
					reads := liveReads(inter)
					Expect(reads).To(HaveLen(1))
					p := MustBeOK(reads[0].Inputs.Get("value"))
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
				sequence main() {
					k i64 := 5
					stage s1 {
						count_ch -> k
						flag_ch -> k -> out_ch
						flag_ch -> k -> sink_ch
					}
				}
				stage {
				    main()
				}`
				inter := mustAnalyze(ctx, source, varResolver...)
				noEmptyEdgeTargets(inter)
				vars := variableNodes(inter)
				Expect(vars).To(HaveLen(1))
				reads := liveReads(inter)
				Expect(reads).To(HaveLen(2))
				Expect(reads[0].Key).ToNot(Equal(reads[1].Key))
				for _, r := range reads {
					p := MustBeOK(r.Inputs.Get("value"))
					Expect(p.Type.Name).To(Equal(vars[0].Key))
				}
			})

			It(
				"Should lower a mid-chain read of a stateful variable to a live read",
				func(ctx SpecContext) {
					source := `
				sequence main() {
					acc i64 $= 7
					stage s1 {
						count_ch -> acc
						flag_ch -> acc -> out_ch
					}
				}
				stage {
				    main()
				}`
					inter := mustAnalyze(ctx, source, varResolver...)
					noEmptyEdgeTargets(inter)
					vars := variableNodes(inter)
					Expect(vars).To(HaveLen(1))
					Expect(vars[0].Type).To(Equal("stateful_variable"))
					reads := liveReads(inter)
					Expect(reads).To(HaveLen(1))
					p := MustBeOK(reads[0].Inputs.Get("value"))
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
				sequence main() {
					k i64 := 5
					stage s1 {
						count_ch -> k
						flag_ch -> k -> double() -> out_ch
					}
				}
				stage {
				    main()
				}`
					inter := mustAnalyze(ctx, source, varResolver...)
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
				inter := mustAnalyze(ctx, source, exprResolver...)
				return inter
			}

			It(
				"Should bind a triggered format-string read of a reassigned variable as a var ref",
				func(ctx SpecContext) {
					inter := analyze(ctx, `
				sequence main() {
					k i64 := 5
					stage s1 {
						flag_ch -> f"v={k}" -> msg_ch
					}
					stage s2 {
						k = 9
					}
				}
				stage {
				    main()
				}`)
					vars := variableNodes(inter)
					Expect(vars).To(HaveLen(1))
					fmtNode := MustBeOK(findExpression(inter))
					p := MustBeOK(fmtNode.Inputs.Get("k"))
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
				sequence main() {
					k i64 := 5
					stage s1 {
						flag_ch -> str(k) -> msg_ch
					}
					stage s2 {
						k = 9
					}
				}
				stage {
				    main()
				}`)
					vars := variableNodes(inter)
					Expect(vars).To(HaveLen(1))
					exprNode := MustBeOK(findExpression(inter))
					p := MustBeOK(exprNode.Inputs.Get("k"))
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
				sequence main() {
					k i64 := 5
					stage s1 {
						flag_ch -> f"v={k}" -> msg_ch
					}
					stage s2 {
						k = 9
					}
				}
				stage {
				    main()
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
					fp := MustBeOK(synth[0].Inputs.Get("k"))
					Expect(fp.Type.Kind).To(Equal(types.KindI64),
						"the function param must keep the value type")
				},
			)

			It(
				"Should keep a chain-head format string fed from the register",
				func(ctx SpecContext) {
					inter := analyze(ctx, `
				sequence main() {
					k i64 := 5
					stage s1 {
						f"v={k}" -> msg_ch
					}
					stage s2 {
						k = 9
					}
				}
				stage {
				    main()
				}`)
					vars := variableNodes(inter)
					Expect(vars).To(HaveLen(1))
					fmtNode := MustBeOK(findExpression(inter))
					p := MustBeOK(fmtNode.Inputs.Get("k"))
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
				sequence main() {
					acc i64 $= 7
					stage s1 {
						count_ch -> acc
						flag_ch -> f"a={acc}" -> msg_ch
					}
				}
				stage {
				    main()
				}`)
					vars := variableNodes(inter)
					Expect(vars).To(HaveLen(1))
					Expect(vars[0].Type).To(Equal("stateful_variable"))
					fmtNode := MustBeOK(findExpression(inter))
					p := MustBeOK(fmtNode.Inputs.Get("acc"))
					Expect(p.Type.Kind).To(Equal(types.KindVarRef))
					Expect(p.Type.Name).To(Equal(vars[0].Key))
				},
			)

			It(
				"Should keep a triggered read of a reactive variable edge-fed",
				func(ctx SpecContext) {
					inter := analyze(ctx, `
				sequence main() {
					r := count_ch + 1
					stage s1 {
						flag_ch -> f"r={r}" -> msg_ch
					}
				}
				stage {
				    main()
				}`)
					vars := variableNodes(inter)
					Expect(vars).To(HaveLen(1))
					fmtNode := MustBeOK(findExpression(inter))
					p := MustBeOK(fmtNode.Inputs.Get("r"))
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
				sequence main() {
					src := sensor_f
					stage s1 {
						flag_ch -> f"v={src}" -> msg_ch
					}
					stage s2 {
						src = backup_f
					}
				}
				stage {
				    main()
				}`)
					fmtNode := MustBeOK(findExpression(inter))
					p := MustBeOK(fmtNode.Inputs.Get("src"))
					Expect(p.Type.Kind).To(Equal(types.KindF64))
					Expect(edgeInto(inter, fmtNode.Key, "src")).To(BeTrue(),
						"an alias read must stay edge-fed through its read node")
				},
			)

			It(
				"Should stamp every variable in a multi-placeholder format string",
				func(ctx SpecContext) {
					inter := analyze(ctx, `
				sequence main() {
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
				stage {
				    main()
				}`)
					vars := variableNodes(inter)
					Expect(vars).To(HaveLen(2))
					fmtNode := MustBeOK(findExpression(inter))
					pa := MustBeOK(fmtNode.Inputs.Get("a"))
					pb := MustBeOK(fmtNode.Inputs.Get("b"))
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
				sequence main() {
					k i64 := 5
					stage s1 {
						flag_ch -> f"v={k} c={count_ch}" -> msg_ch
					}
					stage s2 {
						k = 9
					}
				}
				stage {
				    main()
				}`)
					fmtNode := MustBeOK(findExpression(inter))
					p := MustBeOK(fmtNode.Inputs.Get("k"))
					Expect(p.Type.Kind).To(Equal(types.KindVarRef))
					Expect(edgeInto(inter, fmtNode.Key, "k")).To(BeFalse())
					Expect(fmtNode.Channels.Read).To(HaveKey(uint32(901)))
				},
			)

			It(
				"Should stamp a self-incrementing expression and keep its feeder edge",
				func(ctx SpecContext) {
					inter := analyze(ctx, `
				sequence main() {
					stage s1 {
						counter i64 := 0
						1 -> counter + 1 -> counter
					}
				}
				stage {
				    main()
				}`)
					vars := variableNodes(inter)
					Expect(vars).To(HaveLen(1))
					exprNode := MustBeOK(findExpression(inter))
					p := MustBeOK(exprNode.Inputs.Get("counter"))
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
				sequence main() {
					k i64 := 5
					stage s1 {
						flag_ch -> f"v={k}" -> msg_ch
					}
				}
				stage {
				    main()
				}`)
					Expect(variableNodes(inter)).To(BeEmpty())
					fmtNode := MustBeOK(findExpression(inter))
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
			sequence main() {
				r := count_ch + 1
				stage s1 {
					r = count_ch * 2
					flag_ch -> my_func(tag=r) -> out_ch
				}
			}
			stage {
			    main()
			}`
				inter := mustAnalyze(ctx, source, varResolver...)
				tag := MustBeOK(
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
			sequence main() {
				r := count_ch + 1
				stage s1 {
					r = count_ch * 2
					reader(channel=r) -> out_ch
				}
			}
			stage {
			    main()
			}`
				diagnostics := mustFailAnalyze(ctx, source, varResolver...)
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
			sequence main() {
				r := count_ch + 1
				stage s1 {
					flag_ch -> my_func(tag=r + 1) -> out_ch
				}
			}
			stage {
			    main()
			}`
				inter := mustAnalyze(ctx, source, varResolver...)
				tag := MustBeOK(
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
			"Should sample a write-channel alias that gives the value of an input",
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
			sequence main() {
				w := cmd_ch
				stage s1 {
					flag_ch -> my_func(tag=w) -> out_ch
				}
			}
			stage {
			    main()
			}`
				inter := mustAnalyze(ctx, source, resolver...)
				tag := MustBeOK(
					findNodeByKey(inter.Nodes, "my_func_0").Inputs.Get("tag"),
				)
				Expect(tag.Type.Kind).To(Equal(types.KindVarRef))
			},
		)

		It(
			"Should resolve a channel alias to its source channel as a channel input value",
			func(ctx SpecContext) {
				source := `
			func reader(channel chan i64) i64 {
				return channel
			}
			sequence main() {
				a := count_ch
				stage s1 {
					reader(channel=a) -> out_ch
				}
			}
			stage {
			    main()
			}`
				inter := mustAnalyze(ctx, source, varResolver...)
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
			sequence main() {
				w := cmd_ch
				stage s1 {
					count_ch -> writer(channel=w)
				}
			}
			stage {
			    main()
			}`
				inter := mustAnalyze(ctx, source, resolver...)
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
			sequence main() {
				a := count_ch
				stage s1 {
					a = sink_ch
					reader(channel=a) -> out_ch
				}
			}
			stage {
			    main()
			}`
				mustAnalyze(ctx, source, varResolver...)
			},
		)

		It(
			"Should register declared and rebound channels for a rebound alias chan input",
			func(ctx SpecContext) {
				source := `
			func reader(channel chan i64) i64 {
				return channel
			}
			sequence main() {
				a := count_ch
				stage s1 {
					reader(channel=a) -> out_ch
				}
				stage s2 {
					a = sink_ch
				}
			}
			stage {
			    main()
			}`
				inter := mustAnalyze(ctx, source, varResolver...)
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
			sequence main() {
				w := cmd_ch
				stage s1 {
					count_ch -> writer(channel=w)
				}
				stage s2 {
					w = cmd2_ch
				}
			}
			stage {
			    main()
			}`
				inter := mustAnalyze(ctx, source, resolver...)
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
			sequence main() {
				d := 5
				stage s1 {
					reader(channel=d) -> out_ch
				}
			}
			stage {
			    main()
			}`
				diagnostics := mustFailAnalyze(ctx, source, varResolver...)
				Expect(diagnostics.String()).To(ContainSubstring("channel expected"))
			},
		)

		It(
			"Should reject a stateful variable as a channel input value",
			func(ctx SpecContext) {
				source := `
			func reader(channel chan i64) i64 {
				return channel
			}
			sequence main() {
				d i64 $= 5
				stage s1 {
					reader(channel=d) -> out_ch
				}
			}
			stage {
			    main()
			}`
				diagnostics := mustFailAnalyze(ctx, source, varResolver...)
				Expect(diagnostics.String()).To(ContainSubstring("channel expected"))
			},
		)

		It("Should sample a channel that gives the value of an input", func(
			ctx SpecContext,
		) {
			source := `
			func half(x i64) i64 {
				return x / 2
			}
			half(count_ch) -> out_ch`
			inter := mustAnalyze(ctx, source, varResolver...)
			x := MustBeOK(findNodeByKey(inter.Nodes, "half_0").Inputs.Get("x"))
			Expect(x.Type.Kind).To(Equal(types.KindVarRef))
			arg := findNodeByKey(inter.Nodes, x.Type.Name)
			Expect(arg.Type).To(HavePrefix("expression_"))
			reader := nodeReading(inter, 901)
			Expect(hasEdge(inter, reader, "half_0")).To(BeTrue(),
				"the channel must fire the function")
			Expect(hasEdge(inter, reader, arg.Key)).To(BeTrue(),
				"the channel must fire the read of its value")
		})

		It("Should sample a channel after a trigger as the value of an input", func(
			ctx SpecContext,
		) {
			source := `
			func my_func(tag i64) {n u8} i64 {
				return tag
			}
			flag_ch -> my_func(count_ch) -> out_ch`
			inter := mustAnalyze(ctx, source, varResolver...)
			tag := MustBeOK(findNodeByKey(inter.Nodes, "my_func_0").Inputs.Get("tag"))
			Expect(tag.Type.Kind).To(Equal(types.KindVarRef))
			arg := findNodeByKey(inter.Nodes, tag.Type.Name)
			Expect(hasEdge(inter, nodeReading(inter, 903), arg.Key)).To(BeTrue(),
				"the trigger must fire the read of the channel")
		})

		DescribeTable("Should read a call that starts a flow as its expression",
			func(ctx SpecContext, fn, call string) {
				bare := mustAnalyze(ctx, fn+call+" -> out_ch", varResolver...)
				wrapped := mustAnalyze(ctx, fn+"("+call+") -> out_ch", varResolver...)
				Expect(bare.Nodes).To(Equal(wrapped.Nodes))
				Expect(bare.Edges).To(Equal(wrapped.Edges))
			},
			Entry("of a func with triggers only",
				"func sum() {a i64, b i64} i64 {\nreturn a + b\n}\n",
				"sum(count_ch, sink_ch)"),
			Entry("of a func with an input and a trigger",
				"func scale(k i64) {v i64} i64 {\nreturn v * k\n}\n",
				"scale(2, count_ch)"),
			Entry("of a builtin", "", "len(str(count_ch))"),
		)

		It("Should keep the first trigger for the node before a call", func(
			ctx SpecContext,
		) {
			source := `
			func sum() {a i64, b i64} i64 {
				return a + b
			}
			flag_ch -> sum(count_ch, sink_ch) -> out_ch`
			parsed := MustSucceed(text.Parse(text.Text{Raw: source}))
			_, diagnostics := text.Analyze(ctx, parsed, NewRoot(nil, varResolver...))
			Expect(diagnostics.String()).To(ContainSubstring("too many arguments"))
		})

		It("Should sample a channel alias that gives the value of an input", func(
			ctx SpecContext,
		) {
			source := `
			func my_func(tag i64) {n u8} i64 {
				return tag
			}
			sequence main() {
				p := count_ch
				stage s1 {
					flag_ch -> my_func(tag=p) -> out_ch
				}
			}
			stage {
			    main()
			}`
			inter := mustAnalyze(ctx, source, varResolver...)
			tag := MustBeOK(findNodeByKey(inter.Nodes, "my_func_0").Inputs.Get("tag"))
			Expect(tag.Type.Kind).To(Equal(types.KindVarRef))
		})

		DescribeTable(
			"Should lower a flow on a variable with a computed initializer",
			func(ctx SpecContext, source string) {
				inter := mustAnalyze(ctx, source, varResolver...)
				Expect(inter.Nodes).ToNot(BeEmpty())
			},
			Entry("top-level source", "y := 1 + 2\ny -> out_ch"),
			Entry("stage source",
				"sequence main() {\nstage a {\ny := 1 + 2\ny -> out_ch\n}\n}"+runMain),
			Entry(
				"stage sink",
				"sequence main() {\nstage a {\ny := 1 + 2\ncount_ch -> y\n}\n}"+runMain,
			),
			Entry("derived from a reactive variable",
				"sequence main() {\na i64 := count_ch + 1\ny i64 := a + 2\n"+
					"stage s {\ny -> sink_ch\n}\n}"+runMain),
			Entry("written and read in a sequence",
				"sequence main() {\ny := 1 + 2\nstage a {\ncount_ch -> y\n"+
					"y -> out_ch\n}\n}"+runMain),
		)

		DescribeTable("Should lower reactive re-expression and alias rebind",
			func(ctx SpecContext, source string) {
				inter := mustAnalyze(ctx, source, varResolver...)
				Expect(inter.Nodes).ToNot(BeEmpty())
			},
			Entry("reactive variable reassigned to a new expression", `
				sequence main() {
					r i64 := count_ch + 1
					stage s1 {
						r = count_ch + 2
					}
				}
				stage {
				    main()
				}`),
			Entry("channel read/write alias rebound to another channel", `
				sequence main() {
					p := count_ch
					stage s1 {
						count_ch > 0 => s2
					}
					stage s2 {
						p = out_ch
					}
				}
				stage {
				    main()
				}`),
			Entry("alias drives a flow after rebind", `
				sequence main() {
					p := count_ch
					stage s1 {
						p -> sink_ch
					}
				}
				stage {
				    main()
				}`),
			Entry("reactive variable reassigned across two stages", `
				sequence main() {
					r i64 := count_ch + 1
					stage s1 {
						count_ch > 5 => s2
						r = count_ch + 2
					}
					stage s2 {
						r = count_ch + 3
					}
				}
				stage {
				    main()
				}`),
			Entry("alias rebound in two stages", `
				sequence main() {
					p := count_ch
					stage s1 {
						count_ch > 0 => s2
						p = out_ch
					}
					stage s2 {
						p = sink_ch
					}
				}
				stage {
				    main()
				}`),
			Entry("reactive variable feeds a flow and is reassigned", `
				sequence main() {
					r i64 := count_ch + 1
					stage s1 {
						r -> out_ch
						r = count_ch + 2
					}
				}
				stage {
				    main()
				}`),
			Entry("alias is written by a flow", `
				sequence main() {
					p := count_ch
					stage s1 {
						out_ch -> p
					}
				}
				stage {
				    main()
				}`),
			Entry("alias written by a flow then rebound", `
				sequence main() {
					p := count_ch
					stage s1 {
						out_ch -> p
						count_ch > 0 => s2
					}
					stage s2 {
						p = sink_ch
					}
				}
				stage {
				    main()
				}`),
			Entry("value variable written then read in a flow", `
				sequence main() {
					v i64 := 0
					stage s1 {
						count_ch -> v
						v -> out_ch
					}
				}
				stage {
				    main()
				}`),
			Entry("reactive variable reassigned across three stages", `
				sequence main() {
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
				stage {
				    main()
				}`),
			Entry("alias read in a transition then written", `
				sequence main() {
					p := count_ch
					stage s1 {
						p > 0 => s2
						out_ch -> p
					}
					stage s2 {
					}
				}
				stage {
				    main()
				}`),
			Entry("value variable initialized then reassigned to a literal", `
				sequence main() {
					level i64 := 5
					stage s1 {
						count_ch > 0 => s2
					}
					stage s2 {
						level = 10
					}
				}
				stage {
				    main()
				}`),
			Entry("value variable copied from another value variable", `
				sequence main() {
					v i64 := 0
					w i64 := 0
					stage s1 {
						count_ch -> v
						w = v
					}
				}
				stage {
				    main()
				}`),
			Entry("alias read in an expression in a later stage", `
				sequence main() {
					p := count_ch
					stage s1 {
						count_ch > 0 => s2
					}
					stage s2 {
						p + 1 -> out_ch
					}
				}
				stage {
				    main()
				}`),
			Entry("reactive variable copied to a value variable", `
				sequence main() {
					r i64 := count_ch + 1
					m i64 := 0
					stage s1 {
						m = r
					}
				}
				stage {
				    main()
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
			sequence main() {
				stage s1 {
					f"count={count_ch}" -> msg_ch
				}
			}
			stage {
			    main()
			}`
			mustAnalyze(ctx, source, res...)
		})

		DescribeTable("Should initialize a variable node with its literal value",
			func(ctx SpecContext, decl string, expected any) {
				// A never-reassigned variable lowers to no node; reassign with
				// the same literal so the register exists.
				lit := strings.SplitN(decl, ":= ", 2)[1]
				source := "sequence main() {\n" + decl + "\na = " + lit + "\n}" + runMain
				inter := mustAnalyze(ctx, source, varResolver...)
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
			sequence main() {
				r := count_ch + 1
				count_ch -> r
			}
			stage {
			    main()
			}`
			diagnostics := mustFailAnalyze(ctx, source, varResolver...)
			Expect(diagnostics.String()).To(ContainSubstring(
				"cannot write to channel-read variable r",
			))
		})

		It(
			"Should lower a literal reassignment to a feeder into the variable node",
			func(ctx SpecContext) {
				source := `
			sequence main() {
				msg := "hello"
				msg = "world"
			}
			stage {
			    main()
			}`
				inter := mustAnalyze(ctx, source, varResolver...)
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
			sequence main() {
				r := count_ch + 1
				r = count_ch + 2
			}
			stage {
			    main()
			}`
				inter := mustAnalyze(ctx, source, varResolver...)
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
				fn := MustBeOK(inter.Functions.Find(disp.Type))
				branches := strings.Split(fn.Body.Raw, ",")
				Expect(
					branches,
				).To(HaveLen(2), "the dispatcher must fold both derivations")
				for _, key := range branches {
					MustBeOK(inter.Functions.Find(key))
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
			sequence main() {
				k := 5
				r := count_ch + 1
				k = 6
				r = count_ch + 2
			}
			stage {
			    main()
			}`
				inter := mustAnalyze(ctx, source, varResolver...)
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
			sequence main() {
				a := count_ch
				a = out_ch
				a -> sink_ch
			}
			stage {
			    main()
			}`
				inter := mustAnalyze(ctx, source, varResolver...)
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
			sequence s() {
				vlv := flag_ch
				1 -> vlv
			}
			count_ch == 1 => s()`
				inter := mustAnalyze(ctx, source, varResolver...)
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
			sequence main() {
				a := count_ch
				a = missing_ch
			}
			stage {
			    main()
			}`
				diagnostics := mustFailAnalyze(ctx, source, varResolver...)
				Expect(diagnostics.String()).To(ContainSubstring(
					"use '<value> -> a' to write to 'a'",
				))
			},
		)

		It(
			"Should reject rebinding an alias to a non-channel value",
			func(ctx SpecContext) {
				source := `
			sequence main() {
				a := count_ch
				k := 5
				a = k
			}
			stage {
			    main()
			}`
				diagnostics := mustFailAnalyze(ctx, source, varResolver...)
				Expect(diagnostics.String()).To(ContainSubstring(
					"use '<value> -> a' to write to 'a'",
				))
			},
		)

		It(
			"Should reject rebinding an alias to a channel of a different type",
			func(ctx SpecContext) {
				source := `
			sequence main() {
				a := count_ch
				a = flag_ch
			}
			stage {
			    main()
			}`
				diagnostics := mustFailAnalyze(ctx, source, varResolver...)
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
				diagnostics := mustFailAnalyze(ctx, source, varResolver...)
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
				inter := mustAnalyze(ctx, source, varResolver...)
				f := MustBeOK(inter.Functions.Find("f"))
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
			sequence main() {
				c i64 := 0
				c += 1
			}
			stage {
			    main()
			}`
			diagnostics := mustFailAnalyze(ctx, source, varResolver...)
			Expect(diagnostics.String()).To(ContainSubstring(
				"compound assignment to a variable is not supported",
			))
		})

		It(
			"Should reject redeclaring a variable in the same scope",
			func(ctx SpecContext) {
				source := `
			sequence main() {
				c i64 := 0
				c i64 := 1
			}
			stage {
			    main()
			}`
				diagnostics := mustFailAnalyze(ctx, source, varResolver...)
				Expect(diagnostics.String()).To(ContainSubstring(
					"name c conflicts with existing variable",
				))
			},
		)

		It(
			"Should reject reassigning a variable with an incompatible value type",
			func(ctx SpecContext) {
				source := `
			sequence main() {
				c i64 := 0
				c = "hello"
			}
			stage {
			    main()
			}`
				diagnostics := mustFailAnalyze(ctx, source, varResolver...)
				Expect(diagnostics.String()).To(ContainSubstring(
					"cannot assign str to 'c' (type i64)",
				))
			},
		)

		It(
			"Should reject reading a variable outside its declaring scope",
			func(ctx SpecContext) {
				source := `
			sequence main() {
				stage s1 {
					x i64 := 0
				}
				stage s2 {
					x -> out_ch
				}
			}
			stage {
			    main()
			}`
				diagnostics := mustFailAnalyze(ctx, source, varResolver...)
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
				diagnostics := mustFailAnalyze(ctx, source)
				Expect(
					diagnostics.String(),
				).To(ContainSubstring("channel a.b does not exist"))
			},
		)

		It(
			"Should reject assigning a channel read/write to a stateful variable",
			func(ctx SpecContext) {
				source := `
			sequence main() {
				c i64 $= count_ch
			}
			stage {
			    main()
			}`
				diagnostics := mustFailAnalyze(ctx, source, varResolver...)
				Expect(diagnostics.String()).To(ContainSubstring(
					"channels and channel-read expressions cannot be assigned to stateful variables",
				))
			},
		)

		It(
			"Should reject assigning a reactive expression to a stateful variable",
			func(ctx SpecContext) {
				source := `
			sequence main() {
				c i64 $= count_ch + 1
			}
			stage {
			    main()
			}`
				diagnostics := mustFailAnalyze(ctx, source, varResolver...)
				Expect(diagnostics.String()).To(ContainSubstring(
					"channels and channel-read expressions cannot be assigned to stateful variables",
				))
			},
		)

		It(
			"Should reject a stateful initializer whose later-declared callee reads a channel",
			func(ctx SpecContext) {
				source := `
			sequence main() {
				c i64 $= readRaw()
			}
			func readRaw() {} i64 {
				return count_ch
			}
			stage {
			    main()
			}`
				diagnostics := mustFailAnalyze(ctx, source, varResolver...)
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
			sequence main() {
				y i64 $= x + 1
				stage s1 {
					y -> out_ch
				}
			}
			stage {
			    main()
			}`
				mustAnalyze(ctx, source, varResolver...)
			},
		)

		It(
			"Should lower a computed stateful initializer as an entry node into f0",
			func(ctx SpecContext) {
				source := `
			sequence main() {
				c i64 $= 2 + 3
				stage s1 {
					c -> out_ch
				}
			}
			flag_ch != 0 => main()`
				inter := mustAnalyze(ctx, source, varResolver...)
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
			sequence main() {
				s i64 $= 0
				y := s
			}
			stage {
			    main()
			}`
				diagnostics := mustFailAnalyze(ctx, source, varResolver...)
				Expect(diagnostics.String()).To(ContainSubstring(
					"stateful variables cannot be assigned to ':=' variables",
				))
			},
		)

		It(
			"Should assign distinct keys to variables in sibling sequences",
			func(ctx SpecContext) {
				source := `
			sequence a() {
				x i64 := 0
				stage s1 {
					count_ch -> x
				}
			}
			sequence b() {
				y i64 := 0
				stage s1 {
					count_ch -> y
				}
			}
			stage {
			    a()
			    b()
			}`
				inter := mustAnalyze(ctx, source, varResolver...)
				vars := variableNodes(inter)
				Expect(vars).To(HaveLen(2))
				Expect(vars[0].Key).ToNot(Equal(vars[1].Key))
			},
		)

		It(
			"Should compile a variable read inside a transition condition",
			func(ctx SpecContext) {
				source := `
			sequence main() {
				counter i64 := 0
				stage s1 {
					count_ch -> counter
					counter > 5 => s2
				}
				stage s2 {
				}
			}
			stage {
			    main()
			}`
				inter := mustAnalyze(ctx, source, varResolver...)
				prog := MustSucceed(compiler.Compile(ctx, inter))
				Expect(prog.WASM).ToNot(BeEmpty())
			},
		)

		It(
			"Should lower a stage-local variable to a node wired between channel reads and writes",
			func(ctx SpecContext) {
				source := `
			sequence main() {
				stage s1 {
					counter i64 := 0
					count_ch -> counter
					counter -> out_ch
				}
			}
			stage {
			    main()
			}`
				inter := mustAnalyze(ctx, source, varResolver...)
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
			sequence main() {
				stage s1 {
					x i64 := 0
					count_ch -> x
				}
				stage s2 {
					y i64 := 0
					count_ch -> y
				}
			}
			stage {
			    main()
			}`
				inter := mustAnalyze(ctx, source, varResolver...)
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
			Expect(parsedText.AST.AllTopLevelItem()).To(HaveLen(4))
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
			Expect(diagnostics).To(HaveNoDiagnostics())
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
				inter := mustAnalyze(ctx, source, resolver...)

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
				diagnostics := mustFailAnalyze(ctx, source)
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
				inter := mustAnalyze(ctx, source)

				Expect(inter.Nodes).To(HaveLen(2))
				Expect(inter.Edges).To(HaveLen(1))

				exprNode := inter.Nodes[0]
				Expect(exprNode.Key).To(Equal("expression_0_0"))
				Expect(exprNode.Type).To(Equal("expression_0"))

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
					Expect(diagnostics).To(HaveNoDiagnostics())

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
			DescribeTable("Should reject a number for a series or string input",
				func(ctx SpecContext, source, target string) {
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					_, diagnostics := text.Analyze(
						ctx, parsedText, symbol.NewRoot(nil, stl.NewSymbols()),
					)
					Expect(diagnostics.Ok()).To(BeFalse(), diagnostics.String())
					Expect(diagnostics.String()).To(SatisfyAll(
						ContainSubstring("type mismatch"),
						ContainSubstring("integer"),
						ContainSubstring(target),
					))
				},
				Entry("an argument", `
				func count(s series i64) i64 { return len(s) }
				func print() {}
				count(s=5) -> print()`, "series i64"),
				Entry("a negated argument", `
				func count(s series i64) i64 { return len(s) }
				func print() {}
				count(s=-5) -> print()`, "series i64"),
				Entry("a default", `
				func count(s series i64 = 5) i64 { return len(s) }
				func print() {}
				count() -> print()`, "series i64"),
				Entry("an argument of a stage", `
				stage count(s series i64) {}
				interval(1s) => count(5)`, "series i64"),
				Entry("an argument of a sequence", `
				sequence count(s series i64) {
					stage first {}
				}
				interval(1s) => count(5)`, "series i64"),
				Entry("a string argument", `
				func count(s str) i64 { return len(s) }
				func print() {}
				count(s=5) -> print()`, "str"),
				Entry("a string argument of a stage", `
				stage count(s str) {}
				interval(1s) => count(5)`, "str"),
			)

			DescribeTable("Should reject a number as a bool default",
				func(ctx SpecContext, source, message string) {
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					_, diagnostics := text.Analyze(
						ctx, parsedText, symbol.NewRoot(nil, stl.NewSymbols()),
					)
					Expect(diagnostics.String()).To(ContainSubstring(message))
				},
				Entry("a func in a flow", `
				func check(e bool = 1) bool { return e }
				func print() {}
				check() -> print()`, "cannot assign integer to bool"),
				Entry("a stage", `
				stage hold(e bool = -0.5) {}
				interval(1s) => hold()`, "cannot assign float to bool"),
				Entry("a sequence", `
				sequence hold(e bool = 5ms) {
					stage first {}
				}
				interval(1s) => hold()`, "cannot assign integer to bool"),
			)

			DescribeTable("Should accept a bool literal as a bool default",
				func(ctx SpecContext, source string) {
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					_, diagnostics := text.Analyze(
						ctx, parsedText, symbol.NewRoot(nil, stl.NewSymbols()),
					)
					Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())
				},
				Entry("true in a func", `
				func check(e bool = true) bool { return e }
				func print() {}
				check() -> print()`),
				Entry("false in a stage", `
				stage hold(e bool = false) {}
				interval(1s) => hold()`),
				Entry("true in a sequence", `
				sequence hold(e bool = true) {
					stage first {}
				}
				interval(1s) => hold()`),
			)

			It("Should extract named input values", func(ctx SpecContext) {
				source := `
				func processor(threshold i64, scale f64) i64 {
				    return threshold
				}

				func print() {}

				processor(threshold=100, scale=2.5) -> print()`
				inter := mustAnalyze(ctx, source)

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
					inter := mustAnalyze(ctx, source)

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
				inter := mustAnalyze(ctx, source)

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
					inter := mustAnalyze(ctx, source)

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
				inter := mustAnalyze(ctx, source)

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
				inter := mustAnalyze(ctx, source, resolver...)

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
					inter := mustAnalyze(ctx, source, resolver...)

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
					inter := mustAnalyze(ctx, source, resolver...)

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
					diagnostics := mustFailAnalyze(ctx, source, resolver...)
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
					diagnostics := mustFailAnalyze(ctx, source, resolver...)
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
					expectDeprecated(ctx, source, "control.set_authority", resolver...)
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
					Expect(analyzeWarnings(ctx, source, resolver...)).To(BeEmpty())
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
				expectDeprecated(ctx, source, "math.avg", resolver...)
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
					Expect(analyzeWarnings(ctx, source, resolver...)).To(BeEmpty())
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
					Expect(analyzeWarnings(ctx, source, resolver...)).To(BeEmpty())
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
					// A comparison on the line above `select()` is not wired into
					// select's selector, so select's required bool input has no source.
					// Previously this compiled and panicked at runtime when the node
					// state tried to materialize a series from a nil value.
					source := "trigger -> (1 > 0)\n" +
						`select() -> { true: "hello" + "!" -> log,}`
					diags := mustFailAnalyze(ctx, source, resolver...)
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
					expectDeprecated(ctx, source, "stable.for", resolver...)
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
					Expect(analyzeWarnings(ctx, source, resolver...)).To(BeEmpty())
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
					diags := mustFailAnalyze(ctx, source, resolver...)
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
					expectDeprecated(ctx, source, "status.set", statusResolver...)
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
					Expect(diags).To(HaveNoDiagnostics())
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
					expectDeprecated(ctx, source, "math.derivative", resolver...)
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
					expectDeprecated(ctx, source, "time.interval", resolver...)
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
					Expect(analyzeWarnings(ctx, source, resolver...)).To(BeEmpty())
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
				expectDeprecated(ctx, source, "time.wait", resolver...)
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
					Expect(analyzeWarnings(ctx, source, resolver...)).To(BeEmpty())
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
					inter := mustAnalyze(ctx, source, resolver...)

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
					inter := mustAnalyze(ctx, source, resolver...)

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
					inter := mustAnalyze(ctx, source, resolver...)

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
					inter := mustAnalyze(ctx, source, resolver...)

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
					inter := mustAnalyze(ctx, source)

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
				inter := mustAnalyze(ctx, source)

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
					inter := mustAnalyze(ctx, source)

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
				inter := mustAnalyze(ctx, source)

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
					Expect(diagnostics).To(HaveNoDiagnostics())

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
					Expect(diagnostics).To(HaveNoDiagnostics())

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
					inter := mustAnalyze(ctx, source, resolver...)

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
					inter := mustAnalyze(ctx, source, resolver...)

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
					Expect(diagnostics).To(HaveNoDiagnostics())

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
				inter := mustAnalyze(ctx, source, resolver...)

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
				    high: alarm(),
				    low: logger()
				}`
					inter := mustAnalyze(ctx, source, resolver...)

					Expect(inter.Nodes).To(HaveLen(4))
					Expect(inter.Edges).To(HaveLen(3))

					demuxNode := findNodeByKey(inter.Nodes, "demux_0")
					alarmNode := findNodeByKey(inter.Nodes, "alarm_0")
					loggerNode := findNodeByKey(inter.Nodes, "logger_0")

					Expect(demuxNode.Outputs).To(HaveLen(2))
					Expect(demuxNode.Outputs.Has("high")).To(BeTrue())
					Expect(demuxNode.Outputs.Has("low")).To(BeTrue())

					highEdge := findEdgeBySourceParam(inter.Edges, "high")
					Expect(highEdge.Source.Node).To(Equal("demux_0"))
					Expect(highEdge.Target.Node).To(Equal(alarmNode.Key))
					Expect(highEdge.Target.Param).To(Equal("value"))

					lowEdge := findEdgeBySourceParam(inter.Edges, "low")
					Expect(lowEdge.Source.Node).To(Equal("demux_0"))
					Expect(lowEdge.Target.Node).To(Equal(loggerNode.Key))
					Expect(lowEdge.Target.Param).To(Equal("value"))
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
					inter := mustAnalyze(ctx, source, resolver...)
					k := MustBeOK(findNodeByKey(inter.Nodes, "scale_0").Inputs.Get("k"))
					Expect(k.Type.Kind).To(Equal(types.KindVarRef))
					constKey := findNodeByType(inter.Nodes, "constant").Key
					call := MustBeOK(inter.Edges.FindByTarget(
						ir.Handle{Node: "scale_0", Param: "b"},
					))
					Expect(call.Source.Node).To(Equal(constKey))
					arg := MustBeOK(inter.Edges.FindByTarget(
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
				    high: doubler(): missing
				} -> mix()`
					diagnostics := mustFailAnalyze(ctx, source, resolver...)
					Expect(diagnostics.String()).To(
						ContainSubstring("does not have parameter 'missing'"),
					)
				},
			)

			It(
				"Should reject a target param that the last func of the entry does not have",
				func(ctx SpecContext) {
					resolver := []symbol.Symbol{
						{
							Name: "signal",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.F64()),
							ID:   10108,
						},
					}
					source := `
				func demux() {value f64} (high f64, low f64) {
				    high = value
				    low = value
				}

				func doubler() {v f64 = 0.0} f64 {
				    return v * 2.0
				}

				func mix() {a f64} {}

				signal -> demux() -> {
				    high: doubler(): a
				} -> mix()`
					diagnostics := mustFailAnalyze(ctx, source, resolver...)
					Expect(diagnostics.String()).To(
						ContainSubstring("node 'doubler_0' does not have input 'a'"),
					)
				},
			)

			It(
				"Should reject a write to a channel-read variable before a target param",
				func(ctx SpecContext) {
					resolver := []symbol.Symbol{
						{
							Name: "signal",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.F64()),
							ID:   10109,
						},
						{
							Name: "sensor",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.F64()),
							ID:   10110,
						},
					}
					source := `
				rv := sensor * 2.0

				func demux() {value f64} (high f64, low f64) {
				    high = value
				    low = value
				}

				func mix() {a f64} {}

				signal -> demux() -> {
				    high: rv: a
				} -> mix()`
					diagnostics := mustFailAnalyze(ctx, source, resolver...)
					Expect(diagnostics.String()).To(
						ContainSubstring("cannot write to channel-read variable 'rv'"),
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
				    high: amplify() -> display()
				}`
				inter := mustAnalyze(ctx, source, resolver...)

				Expect(inter.Nodes).To(HaveLen(4))
				Expect(inter.Edges).To(HaveLen(3))

				demuxToAmplify := findEdgeBySourceParam(inter.Edges, "high")
				Expect(demuxToAmplify.Source.Node).To(Equal("demux_0"))
				Expect(demuxToAmplify.Target.Node).To(Equal("amplify_0"))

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
				    high: amplify() => display()
				}`
					inter := mustAnalyze(ctx, source, resolver...)

					// The routed output feeds the first node continuously...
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
				    high: filter() -> amplify() => sink()
				}`
					inter := mustAnalyze(ctx, source, resolver...)

					edgeFrom := func(node string) ir.Edge {
						for _, e := range inter.Edges {
							if e.Source.Node == node {
								return e
							}
						}
						return ir.Edge{}
					}

					// high -> filter: routed feed, continuous.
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
				    high: stage { mark(ch=counter) }
				}`
					inter := mustAnalyze(ctx, source, resolver...)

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

			It(
				"Should feed the routed output into a bare channel",
				func(ctx SpecContext) {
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
							Type: types.Chan(types.U8()),
							ID:   10108,
						},
					}
					source := `
				flag -> select() -> {
				    false: vlv_cmd
				}`
					inter := mustAnalyze(ctx, source, resolver...)

					selectNode := findNodeByType(inter.Nodes, "select")
					falseEdge := findEdgeBySourceParam(inter.Edges, "false")
					Expect(falseEdge.Source.Node).To(Equal(selectNode.Key))
					Expect(falseEdge.Kind).To(Equal(ir.EdgeKindContinuous))
					Expect(
						findNodeByKey(inter.Nodes, falseEdge.Target.Node).Type,
					).To(Equal("write"))
				},
			)

			DescribeTable(
				"Should give a func the type of the variable that heads its branch",
				func(ctx SpecContext, value string, t types.Type) {
					resolver := []symbol.Symbol{
						{
							Name: "flag",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.Bool()),
							ID:   10110,
						},
						{
							Name: "out",
							Kind: symbol.KindChannel,
							Type: types.Chan(t),
							ID:   10111,
						},
					}
					source := `
				x := ` + value + `
				func g() {v ` + t.String() + `} ` + t.String() + ` {
				    return v
				}

				flag -> select() -> {
				    true: x -> g() -> out
				}`
					inter := mustAnalyze(ctx, source, resolver...)
					g := findNodeByType(inter.Nodes, "g")
					Expect(g.Inputs[0].Type).To(Equal(t))
				},
				Entry("an integer", "1", types.U8()),
				Entry("a float", "1.5", types.F32()),
			)

			It(
				"Should start a bare sequence only on a true routed output",
				func(ctx SpecContext) {
					resolver := []symbol.Symbol{
						{
							Name: "flag",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.Bool()),
							ID:   10107,
						},
					}
					source := `
				sequence alarm() {
				    stage active {}
				}

				flag -> select() -> {
				    true: alarm()
				}`
					inter := mustAnalyze(ctx, source, resolver...)

					selectNode := findNodeByType(inter.Nodes, "select")
					alarm := findTopLevelScope(inter, "alarm")
					Expect(alarm.Activations).To(HaveLen(1))
					Expect(alarm.Activations[0].On).To(Equal(
						ir.Handle{Node: selectNode.Key, Param: "true"},
					))
					Expect(alarm.Activations[0].Kind).To(Equal(ir.EdgeKindConditional))
				},
			)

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
				sequence alarm() {
				    stage active {}
				}

				flag -> select() -> {
				    true: true => alarm()
				}`
					inter := mustAnalyze(ctx, source, resolver...)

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
				Expect(diagnostics).To(HaveNoDiagnostics())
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
					Expect(diagnostics).To(HaveNoDiagnostics())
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
				inter := mustAnalyze(ctx, source, resolver...)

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

				signal -> demux(threshold=100.0) -> {
				    high: alarm(),
				    low: logger()
				}`
					inter := mustAnalyze(ctx, source, resolver...)

					Expect(inter.Root.Strata).To(HaveLen(3))
					Expect(inter.Root.Strata[0][0].Key()).To(Equal("on_signal_0"))
					Expect(inter.Root.Strata[1][0].Key()).To(Equal("demux_0"))
					keys := lo.Map(
						inter.Root.Strata[2],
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
					inter := mustAnalyze(ctx, source, resolver...)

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
				inter := mustAnalyze(ctx, source, resolver...)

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
				    high: high_chan,
				    low: low_chan
				}`
				inter := mustAnalyze(ctx, source, resolver...)

				Expect(inter.Nodes).To(HaveLen(4))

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
							Type: types.Chan(types.Bool()),
							ID:   10051,
						},
					}
					source := `
				sequence main() {
				    stage run {}
				}

				trigger => main()`
					inter := mustAnalyze(ctx, source, resolver...)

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
							Type: types.Chan(types.Bool()),
							ID:   10051,
						},
					}
					source := `
				sequence main() {
				    stage first {}
				    stage second {}
				}

				trigger => main()`
					inter := mustAnalyze(ctx, source, resolver...)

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
				sequence empty() {}

				trigger => empty()`
					diagnostics := mustFailAnalyze(ctx, source, resolver...)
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

				sequence main() {
				    stage hold {
				        trigger -> gate() -> {
				            yes: stage {
				                1 -> ch_a
				                "fired" -> log
				            }
				        }
				    }
				}
				stage {
				    main()
				}`
					inter := mustAnalyze(ctx, source, resolver...)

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

				sequence main() {
				    stage hold {
				        trigger -> gate() -> {
				            yes: sequence {
				                1 -> ch_a
				                2 -> ch_b
				            }
				        }
				    }
				}
				stage {
				    main()
				}`
					inter := mustAnalyze(ctx, source, resolver...)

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

				sequence main() {
				    stage hold {
				        trigger -> gate() -> {
				            yes: stage { 1 -> yes_ch },
				            no: stage { 1 -> no_ch }
				        }
				    }
				}
				stage {
				    main()
				}`
					inter := mustAnalyze(ctx, source, resolver...)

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

				sequence main() {
				    stage hold {
				        trigger -> gate() -> {
				            yes: stage { "yes_anonymous" -> log },
				            no: "no_chain" -> log
				        }
				    }
				}
				stage {
				    main()
				}`
					inter := mustAnalyze(ctx, source, resolver...)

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
				stage main() {
				    flag -> select() -> {
				        true: stage { "true_branch" -> log_str },
				        false: stage { "false_branch" -> log_str }
				    }
				}
				stage {
				    main()
				}`
					inter := mustAnalyze(ctx, source, resolver...)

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

				sequence main() {
				    trigger -> gate() -> {
				        yes: stage { 1 -> ch_a }
				    }
				}
				stage {
				    main()
				}`
					inter := mustAnalyze(ctx, source, resolver...)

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
				sequence main() {
				    stage first {
				        flag -> select() -> {
				            true: stage { 1 -> anonymous_out }
				        }
				    }
				    stage second {
				        1 -> second_out
				    }
				}
				stage {
				    main()
				}`
					inter := mustAnalyze(ctx, source, resolver...)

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
							Type: types.Chan(types.Bool()),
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
				trigger => main()

				stage main() {
				    flag -> select() -> {
				        true: stage { "true_branch" -> log_str },
				        false: stage { "false_branch" -> log_str }
				    }
				}`
					inter := mustAnalyze(ctx, source, resolver...)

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
							Type: types.Chan(types.Bool()),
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
				trigger => stage {
				    1 -> ch_a
				    "fired" -> log
				}`
					inter := mustAnalyze(ctx, source, resolver...)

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
							Type: types.Chan(types.Bool()),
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
				trigger => sequence {
				    1 -> ch_a
				    2 -> ch_b
				}`
					inter := mustAnalyze(ctx, source, resolver...)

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
							Type: types.Chan(types.Bool()),
							ID:   31021,
						},
						{
							Name: "other",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.Bool()),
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
				trigger => stage { 1 -> yes_ch }
				other => stage { 1 -> no_ch }`
					inter := mustAnalyze(ctx, source, resolver...)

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
				"Should emit only one synth sibling when one flow statement is anonymous and another is a plain() chain",
				func(ctx SpecContext) {
					resolver := []symbol.Symbol{
						{
							Name: "trigger",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.Bool()),
							ID:   31031,
						},
						{
							Name: "sink",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.Bool()),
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
				trigger => stage { "yes_anonymous" -> log }
				trigger -> sink`
					inter := mustAnalyze(ctx, source, resolver...)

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
							Type: types.Chan(types.Bool()),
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
				stage main() {
				    flag => stage { "true_branch" -> log_str }
				    other => stage { "false_branch" -> log_str }
				}
				stage {
				    main()
				}`
					inter := mustAnalyze(ctx, source, resolver...)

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
							Type: types.Chan(types.Bool()),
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
				sequence main() {
				    trigger => stage { 1 -> ch_a }
				}
				stage {
				    main()
				}`
					inter := mustAnalyze(ctx, source, resolver...)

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
				sequence main() {
				    stage first {
				        flag => stage { 1 -> anonymous_out }
				    }
				    stage second {
				        1 -> second_out
				    }
				}
				stage {
				    main()
				}`
					inter := mustAnalyze(ctx, source, resolver...)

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
							Type: types.Chan(types.Bool()),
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
				trigger => main()

				stage main() {
				    flag => stage { "true_branch" -> log_str }
				}`
					inter := mustAnalyze(ctx, source, resolver...)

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
							Type: types.Chan(types.Bool()),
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
				trigger => stage {
				    true => stage { 1 -> inner_ch }
				}`
					inter := mustAnalyze(ctx, source, resolver...)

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
				sequence main() {
				    stage first {
				        ` + line + `
				    }
				    stage second {
				        1 -> second_out
				    }
				}` + runMain
					inter := mustAnalyze(ctx, source, resolver...)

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
				            true: stage {
				                flag => next
				            }
				        }`),
				Entry("a sequence in a routing table", `flag -> select() -> {
				            true: sequence {
				                flag => next
				            }
				        }`),
				Entry("a stage in a flow", `flag => stage {
				            flag => next
				        }`),
				Entry("a sequence in a flow", `flag => sequence {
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
				sequence alarm() {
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
				    high: alarm(),
				    low: high_chan
				}`
					inter := mustAnalyze(ctx, source, resolver...)

					// on node for signal + demux node + write node for the `low`
					// branch. The `high` branch is an activation of alarm.
					Expect(inter.Nodes).To(HaveLen(3))

					demuxNode := findNodeByType(inter.Nodes, "demux")
					writeNode := findNodeByType(inter.Nodes, "write")
					Expect(writeNode.Channels.Write).To(HaveKey(uint32(10071)))

					Expect(inter.Edges).To(HaveLen(2))

					alarm := findTopLevelScope(inter, "alarm")
					Expect(alarm.Activations).To(HaveLen(1))
					Expect(alarm.Activations[0].On).To(Equal(
						ir.Handle{Node: demuxNode.Key, Param: "high"},
					))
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
				sequence main() {
				    stage a {
				        cmd == 1 ARROW b
				    }
				    stage b {}
				}
				cmd == 3 ARROW main()`, "ARROW", arrow)
					parsed := MustSucceed(text.Parse(text.Text{Raw: source}))
					inter, diagnostics := text.Analyze(
						ctx,
						parsed,
						NewRoot(nil, resolver...),
					)
					Expect(diagnostics).To(HaveNoDiagnostics())
					main := findTopLevelScope(inter, "main")
					Expect(main.Activations).To(HaveLen(1))
					Expect(main.Activations[0].Kind).To(Equal(kind))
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
				sequence main() {
				    stage first {
				        input > 10 => second
				    }
				    stage second {}
				}
				stage {
				    main()
				}`
					inter := mustAnalyze(ctx, source, resolver...)

					// The `=> second` edge becomes a Transition on main whose
					// on-handle fires from the comparison node.
					main := findTopLevelScope(inter, "main")
					Expect(main.Transitions).To(HaveLen(1))
					t := main.Transitions[0]
					Expect(t.Target.Variant).To(Equal(ir.StepTarget{Key: "second"}))
					Expect(t.On.Node).To(HavePrefix("expression_"))
				},
			)

			It(
				"Should target a stage named like the key of a step with no name",
				func(ctx SpecContext) {
					resolver := []symbol.Symbol{
						{
							Name: "input",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.U8()),
							ID:   10082,
						},
					}
					inter := mustAnalyze(ctx, `
				sequence main() {
				    stage step_1 {
				        input == 1 => next
				    }
				    1 -> input
				    stage last {
				        input == 2 => step_1
				    }
				}`+runMain, resolver...)
					main := findTopLevelScope(inter, "main")
					keys := lo.Map(main.Steps, func(m ir.Member, _ int) string {
						return m.Key()
					})
					Expect(keys).To(HaveLen(3))
					Expect(lo.Uniq(keys)).To(Equal(keys))
					back := main.Transitions[len(main.Transitions)-1]
					Expect(back.Target.Variant).To(Equal(ir.StepTarget{Key: keys[0]}))
				},
			)

			It(
				"Should give a step with no name a key apart from a step variable's copy",
				func(ctx SpecContext) {
					resolver := []symbol.Symbol{
						{
							Name: "input",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.U8()),
							ID:   10082,
						},
					}
					inter := mustAnalyze(ctx, `
				sequence first() {
				    stage s {
				        1 -> input
				    }
				}
				sequence main() {
				    input == 1 => next
				    stage step_0 {
				        input == 2 => next
				    }
				    step := first()
				}`+runMain, resolver...)
					main := findTopLevelScope(inter, "main")
					keys := lo.Map(main.Steps, func(m ir.Member, _ int) string {
						return m.Key()
					})
					Expect(keys).To(HaveLen(3))
					Expect(lo.Uniq(keys)).To(Equal(keys))
					Expect(main.Transitions).To(ContainElement(HaveField(
						"Target.Variant",
						Equal(ir.StepTarget{Key: keys[2]}),
					)))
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
							Type: types.Chan(types.Bool()),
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
				sequence main() {
				    stage first {
				        sequence {
				            trigger => second
				        }
				    }
				    stage second {
				        1 -> ch
				    }
				}
				stage {
				    main()
				}`
					inter := mustAnalyze(ctx, source, resolver...)

					// The transition must live on `main` (the frame whose
					// memberKeys contain `second`), not on the anonymous nested
					// sequence inside `first`.
					main := findTopLevelScope(inter, "main")
					Expect(main.Transitions).To(HaveLen(1),
						"=> second() must be placed on main's frame")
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
							Type: types.Chan(types.Bool()),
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
				sequence outer() {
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
				stage {
				    outer()
				}`
					inter := mustAnalyze(ctx, source, resolver...)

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
				"Targets an outer stage named like the key of an inner step with no name",
				func(ctx SpecContext) {
					resolver := []symbol.Symbol{
						{
							Name: "trigger",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.U8()),
							ID:   20009,
						},
						{
							Name: "ch",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.U8()),
							ID:   20010,
						},
					}
					inter := mustAnalyze(ctx, `
				sequence main() {
				    stage step_1 {
				        trigger == 1 => next
				    }
				    sequence inner {
				        stage a {
				            trigger == 2 => next
				        }
				        1 -> ch
				        stage b {
				            trigger == 3 => step_1
				        }
				    }
				}`+runMain, resolver...)
					main := findTopLevelScope(inter, "main")
					Expect(main.Transitions).To(ContainElement(
						HaveField(
							"Target.Variant",
							Equal(ir.StepTarget{Key: "step_1"}),
						),
					))
					inner := findMember(main, "inner").Scope
					Expect(inner).ToNot(BeNil())
					Expect(inner.Transitions).To(HaveLen(2),
						"inner must carry only a's => next and the flow's completion")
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
							Type: types.Chan(types.Bool()),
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
				sequence main() {
				    stage first {
				        sequence {
				            trigger => second
				        }
				    }
				    stage second {
				        1 -> ch
				    }
				}
				stage {
				    main()
				}`
					inter := mustAnalyze(ctx, source, resolver...)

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
				sequence main() {
				    sequence first {
				        1 -> a
				    }
				    stage after {}
				}
				stage {
				    main()
				}`
					inter := mustAnalyze(ctx, source, resolver...)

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
				sequence main() {
				    1 -> a
				    sequence tail {
				        1 -> b
				    }
				}
				stage {
				    main()
				}`
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					inter, diagnostics := text.Analyze(
						ctx,
						parsedText,
						NewRoot(nil, resolver...),
					)
					Expect(diagnostics).To(HaveNoDiagnostics())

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
				sequence main() {
				    sequence mid {
				        sequence deep {
				            1 -> a
				        }
				    }
				    stage after {}
				}
				stage {
				    main()
				}`
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					inter, diagnostics := text.Analyze(
						ctx,
						parsedText,
						NewRoot(nil, resolver...),
					)
					Expect(diagnostics).To(HaveNoDiagnostics())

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
				sequence main() {
				    stage holder {
				        sequence sub {
				            1 -> a
				        }
				    }
				}
				stage {
				    main()
				}`
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					inter, diagnostics := text.Analyze(
						ctx,
						parsedText,
						NewRoot(nil, resolver...),
					)
					Expect(diagnostics).To(HaveNoDiagnostics())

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
							Type: types.Chan(types.Bool()),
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
				sequence main() {
				    sequence inner {
				        1 -> a
				        trigger => skip
				    }
				    stage skip {
				        1 -> b
				    }
				}
				stage {
				    main()
				}`
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					inter, diagnostics := text.Analyze(
						ctx,
						parsedText,
						NewRoot(nil, resolver...),
					)
					Expect(diagnostics).To(HaveNoDiagnostics())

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
				Expect(diagnostics).To(HaveNoDiagnostics())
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
				sequence main() {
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
				sequence main() {
				    produce()
				    notify("done")
				}
				stage {
				    main()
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
				sequence main() {
				    sequence first {
				        notify("one")
				    }
				    stage after {}
				}
				stage {
				    main()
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
				sequence main() {
				    stage holder {
				        sequence sub {
				            notify("one")
				        }
				    }
				}
				stage {
				    main()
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
				sequence main() {
				    notify("one")
				    time.wait(1s)
				    notify("two")
				}

				true => main()`)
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
				stage {
				    1 -> ch
				}`
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					inter, diagnostics := text.Analyze(
						ctx,
						parsedText,
						NewRoot(nil, resolver...),
					)
					Expect(diagnostics).To(HaveNoDiagnostics())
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
				sequence {
				    1 -> ch
				}`
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					inter, diagnostics := text.Analyze(
						ctx,
						parsedText,
						NewRoot(nil, resolver...),
					)
					Expect(diagnostics).To(HaveNoDiagnostics())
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
					Expect(diagnostics).To(HaveNoDiagnostics())
					Expect(inter.Root.Strata).To(BeEmpty())
					Expect(inter.Nodes).To(BeEmpty())
				},
				Entry("a sequence", `
				sequence main() {
				    stage s {
				        1 -> ch
				    }
				}`),
				Entry("a stage", `
				stage main() {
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
							Type: types.Chan(types.Bool()),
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
				trigger => main()

				sequence main() {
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
					Expect(diagnostics).To(HaveNoDiagnostics())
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
				sequence outer() {
				    stage s {
				        sequence inner {
				            stage t {
				                1 -> ch
				            }
				        }
				    }
				}
				stage {
				    outer()
				}`
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					inter, diagnostics := text.Analyze(
						ctx,
						parsedText,
						NewRoot(nil, resolver...),
					)
					Expect(diagnostics).To(HaveNoDiagnostics())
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
				sequence {
				    stage {
				        sequence {
				            stage {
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
					Expect(diagnostics).To(HaveNoDiagnostics())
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
				sequence main() {
				    stage first {
				        sequence {
				            stage {
				                1 -> ch
				            }
				        }
				    }
				}
				stage {
				    main()
				}`
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					inter, diagnostics := text.Analyze(
						ctx,
						parsedText,
						NewRoot(nil, resolver...),
					)
					Expect(diagnostics).To(HaveNoDiagnostics())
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
				sequence main() {
				    stage first {
				        1 -> output
				        input > 10 => next
				    }
				    stage second {
				        0 -> output
				    }
				}
				stage {
				    main()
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
					Expect(diag).To(HaveNoDiagnostics())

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
					Expect(diag).To(HaveNoDiagnostics())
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
				sequence main() {
				    stage only {
				        input > 10 => next
				    }
				}`, "$main_0", ir.ExitTarget{}),
				Entry("a stage of a sequence, which moves to the next stage", `
				sequence main() {
				    stage first {
				        input > 10 => next
				    }
				    stage second {}
				}`, "$main_0", ir.StepTarget{Key: "second"}),
				Entry("a stage that is not a step, which ends the stage", `
				stage main() {
				    input > 10 => next
				}`, "$main_0", ir.ExitTarget{}),
				Entry("a stage in a stage, which ends the inner stage", `
				stage main() {
				    stage {
				        input > 10 => next
				    }
				}`, "stage_", ir.ExitTarget{}),
				Entry(
					"the last stage of a nested sequence, which moves its parent on",
					`
				sequence main() {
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
				sequence main() {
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
				sequence main() {
				    stage first {
				        input > 10 => stage {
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
					sequence main() {
					    stage first {
					        next -> output
					    }
					    stage second {
					    }
					}
					stage {
					    main()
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
					"a go to a stage that a stage declares",
					`stage main() {
					    stage vent {
					        1 -> output
					    }
					    input > 10 => vent
					}
					input > 20 => main()`,
					[]symbol.Symbol{
						{
							Name: "input",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.F32()),
							ID:   10081,
						},
						{
							Name: "output",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.F32()),
							ID:   10082,
						},
					},
					"[E5005]: invalid transition target: 'vent' is not a step of an enclosing "+
						"sequence",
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
				Entry(
					"a func with no output in a step of a sequence",
					"func sink() {v f32} {\n}\nsequence main() {\n    input -> sink() -> input\n}",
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

		DescribeTable(
			"Should take a node that gives a series",
			func(ctx SpecContext, source string) {
				source = `
			func gen() series f64 {
				return [1.0, 2.0]
			}
			func pair() {v f64} series f64 {
				return [v, v]
			}
			func names() {v f64} series str {
				return ["a"]
			}
			func named() {v f64} (o series f64) {
				o = [v]
			}
			func pick(s series f64) {v f64} f64 {
				return s[0]
			}
			func size() {s series f64} i64 {
				return len(s)
			}
			` + source
				parsed := MustSucceed(text.Parse(text.Text{Raw: source}))
				_, diagnostics := text.Analyze(ctx, parsed, NewRoot(nil, symbol.Symbol{
					Name: "input",
					Kind: symbol.KindChannel,
					Type: types.Chan(types.F64()),
					ID:   10081,
				}))
				Expect(diagnostics.Errors()).To(BeEmpty(), diagnostics.String())
			},
			Entry("in the middle of a flow", "input -> pair() -> size()"),
			Entry("at the end of a flow", "input -> pair()"),
			Entry("at the start of a flow", "gen() -> size()"),
			Entry("with a str element", "input -> names()"),
			Entry("with a named output", "input -> named()"),
			Entry("as an expression", "input * [1.0, 2.0] -> size()"),
			Entry("as an argument", "input -> pick(gen())"),
			Entry("as an argument that an expression computes",
				"input -> pick(s=[1.0, 2.0] * 2.0)"),
			Entry("in a routing table",
				"input > 1.0 -> select() -> {true: gen()}"),
			Entry("in a stage", "stage main() {\n input -> pair()\n}"),
		)

		Context("Implicit Call Triggers", func() {
			resolver := []symbol.Symbol{
				{
					Name: "start",
					Kind: symbol.KindChannel,
					Type: types.Chan(types.Bool()),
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
				sequence main() {
					stage run {
						` + call + `
					}
				}
				start => main()`
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				inter, diagnostics := text.Analyze(
					ctx,
					parsedText,
					NewRoot(nil, resolver...),
				)
				Expect(diagnostics).To(HaveNoDiagnostics())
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
					`sensor > 0 => check(4.0, 5.0, 6.0) -> out`,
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
					Expect(diagnostics).To(HaveNoDiagnostics())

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
					parsedText := MustSucceed(text.Parse(text.Text{Raw: `a + 1 -> b`}))
					inter, diagnostics := text.Analyze(
						ctx,
						parsedText,
						NewRoot(nil, resolver...),
					)
					Expect(diagnostics).To(HaveNoDiagnostics())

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
					Expect(diagnostics).To(HaveNoDiagnostics())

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
					Expect(diagnostics).To(HaveNoDiagnostics())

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
					Expect(diagnostics).To(HaveNoDiagnostics())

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
				sequence main() {
				    stage monitoring {
				        sensor > 100 => next
				    }
				    stage alarm {}
				}
				stage {
				    main()
				}`
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					inter, diagnostics := text.Analyze(
						ctx,
						parsedText,
						NewRoot(nil, resolver...),
					)
					Expect(diagnostics).To(HaveNoDiagnostics())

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
					source := `
				import time

				func press() {}

				time.interval(period=50ms) => press()`
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					inter, diagnostics := text.Analyze(
						ctx,
						parsedText,
						NewRoot(nil),
					)
					Expect(diagnostics).To(HaveNoDiagnostics())

					Expect(inter.Nodes).To(HaveLen(2))

					intervalNode := findNodeByType(inter.Nodes, "time.interval")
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
					source := `
				import time

				func handler() {}

				time.interval(period=50ms) -> handler()`
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					inter, diagnostics := text.Analyze(
						ctx,
						parsedText,
						NewRoot(nil),
					)
					Expect(diagnostics).To(HaveNoDiagnostics())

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

				sequence main() {
				    stage start {
				        f("x")
				    }
				}
				stage {
				    main()
				}`
					parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
					inter, diagnostics := text.Analyze(
						ctx,
						parsedText,
						NewRoot(nil, resolver...),
					)
					Expect(diagnostics).To(HaveNoDiagnostics())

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
					Expect(diagnostics).To(HaveNoDiagnostics())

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
				Expect(diagnostics).To(HaveNoDiagnostics())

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
				Expect(diagnostics).To(HaveNoDiagnostics())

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
				Expect(diagnostics).To(HaveNoDiagnostics())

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
				Expect(diagnostics).To(HaveNoDiagnostics())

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
				Expect(diagnostics).To(HaveNoDiagnostics())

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
				Expect(diagnostics).To(HaveNoDiagnostics())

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
				Expect(diagnostics).To(HaveNoDiagnostics())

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
					Expect(diag).To(HaveNoDiagnostics())
				} else {
					Expect(diag.Ok()).To(BeFalse())
					Expect(diag.String()).To(ContainSubstring(expectedErrorContains))
				}
			},
			Entry("error when adding incompatible dimensions",
				`func bad() f64 {
    return 5psi + 3s
}`,
				false, "incompatible dimensions: psi vs s",
			),
			Entry("allow adding same dimensions",
				`func good() f64 psi {
    return 100psi + 50psi
}`,
				true, "",
			),
			Entry("allow multiplying different dimensions",
				`func velocity() f64 kph {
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

			sequence main() {
			    stage start {
			        setup()
			    }
			}
			stage {
			    main()
			}`
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				inter, diagnostics := text.Analyze(ctx, parsedText, NewRoot(nil))
				Expect(diagnostics).To(HaveNoDiagnostics())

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
			sequence main() {
			    stage start {
			        1 + 2
			    }
			}
			stage {
			    main()
			}`
			parsedText := MustSucceed(text.Parse(
				text.Text{Raw: source}, parser.Config{FreeLines: true},
			))
			inter, diagnostics := text.Analyze(ctx, parsedText, NewRoot(nil))
			Expect(diagnostics).To(HaveNoDiagnostics())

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

			sequence main() {
			    stage first {
			        trigger => increment(ch=counter) => next
			    }
			    stage second {}
			}
			stage {
			    main()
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

			sequence main() {
			    stage start {
			        initialize()
			    }
			}
			stage {
			    main()
			}`
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				inter, diagnostics := text.Analyze(ctx, parsedText, NewRoot(nil))
				Expect(diagnostics).To(HaveNoDiagnostics())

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
				Expect(diagnostics).To(HaveNoDiagnostics())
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
			Expect(diagnostics).To(HaveNoDiagnostics())
			Expect(inter.Authorities.Default).ToNot(BeNil())
			Expect(*inter.Authorities.Default).To(Equal(uint8(200)))
			Expect(inter.Authorities.Channels).To(HaveLen(2))
			Expect(inter.Authorities.Channels[100]).To(Equal(uint8(100)))
			Expect(inter.Authorities.Channels[200]).To(Equal(uint8(150)))
		})

		It(
			"Should give the authority of an alias to its channel",
			func(ctx SpecContext) {
				resolver := []symbol.Symbol{{
					Name: "valve",
					Kind: symbol.KindChannel,
					Type: types.Chan(types.F64()),
					ID:   100,
				}}
				source := `
			authority (
			    cmd 150
			)

			cmd := valve

			func a() f64 {
			    return 0.0
			}
			a() -> cmd`
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				inter, diagnostics := text.Analyze(
					ctx,
					parsedText,
					NewRoot(nil, resolver...),
				)
				Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())
				Expect(inter.Authorities.Channels).To(Equal(map[uint32]uint8{100: 150}))
			},
		)

		It(
			"Should report a channel and its alias as duplicates",
			func(ctx SpecContext) {
				resolver := []symbol.Symbol{{
					Name: "valve",
					Kind: symbol.KindChannel,
					Type: types.Chan(types.F64()),
					ID:   100,
				}}
				source := `
			authority (
			    valve 100
			    cmd 150
			)

			cmd := valve`
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				_, diagnostics := text.Analyze(
					ctx,
					parsedText,
					NewRoot(nil, resolver...),
				)
				Expect(
					diagnostics.String(),
				).To(ContainSubstring(
					"duplicate authority: 'cmd' is the same channel as 'valve'",
				))
			},
		)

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
				Type: types.Chan(types.Bool()),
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
			Expect(diagnostics).To(HaveNoDiagnostics())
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
				f0 := MustBeOK(register.Inputs.Get("f0"))
				Expect(f0.Value).To(Equal(int64(0)))
				Expect(edgeInto(inter, register.Key, "f0")).To(BeFalse(),
					"the initial param must have no edge so reset restores it")
				init := initOf(inter, register)
				Expect(init.Type).To(HavePrefix("expression_"))
				Expect(init.Inputs).To(BeEmpty())
				order := orderOf(scopeNodeRefs(inter.Root), init.Key, register.Key)
				Expect(order[0]).To(BeNumerically(">=", 0))
				Expect(order[0]).To(BeNumerically("<", order[1]))
				fmtNode := MustBeOK(lo.Find(inter.Nodes, func(n ir.Node) bool {
					return strings.HasPrefix(n.Type, "expression_") && n.Key != init.Key
				}))
				p := MustBeOK(fmtNode.Inputs.Get("x"))
				Expect(p.Type.Kind).To(Equal(types.KindVarRef))
				Expect(p.Type.Name).To(Equal(register.Key))
			},
		)

		It(
			"Should place a sequence initializer before its register in the strata",
			func(ctx SpecContext) {
				inter := analyze(ctx, `
			sequence main() {
				k := 1 + 2
				k -> out
			}
			trig => main()`)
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
			sequence main() {
				stage s1 {
					k := 1 + 2
					k -> out
				}
			}
			trig => main()`)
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
			sequence main() {
				x := 1 + 2
				y := x + 1
				y -> out
			}
			trig => main()`)
				xReg := findNodeByKey(inter.Nodes, "var_x_0")
				yReg := findNodeByKey(inter.Nodes, "var_y_0")
				yInit := initOf(inter, yReg)
				p := MustBeOK(yInit.Inputs.Get("x"))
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
			func f(t i64 ns) {n bool} i64 ns {
				return t
			}
			trig -> f(time.now()) -> out`)
				call := findNodeByKey(inter.Nodes, "f_0")
				t := MustBeOK(call.Inputs.Get("t"))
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
				t := MustBeOK(call.Inputs.Get("t"))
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
				p := MustBeOK(init.Inputs.Get("x"))
				Expect(p.Type.Kind).To(Equal(types.KindVarRef))
				Expect(p.Type.Name).To(Equal("var_x_0"))
			},
		)

		It(
			"Should stamp a var ref with the typed zero on a triggered read",
			func(ctx SpecContext) {
				inter := analyze(ctx, `
			sequence main() {
				k := 1 + 2
				stage s1 {
					trig -> k -> out
				}
			}
			trig => main()`)
				register := findNodeByType(inter.Nodes, "variable")
				read := findNodeByKey(inter.Nodes, "read_k_0")
				p := MustBeOK(read.Inputs.Get("value"))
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
			Expect(diagnostics).To(HaveNoDiagnostics())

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
				Expect(diagnostics).To(HaveNoDiagnostics())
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
				Expect(diagnostics).To(HaveNoDiagnostics())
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
				Expect(diagnostics).To(HaveNoDiagnostics())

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
				Expect(diagnostics).To(HaveNoDiagnostics())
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
				Expect(diagnostics).To(HaveNoDiagnostics())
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
				Expect(diagnostics).To(HaveNoDiagnostics())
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
				Expect(diagnostics).To(HaveNoDiagnostics())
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
				Expect(diagnostics).To(HaveNoDiagnostics())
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
				Expect(diagnostics).To(HaveNoDiagnostics())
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
				Expect(diagnostics).To(HaveNoDiagnostics())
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
			Expect(diagnostics).To(HaveNoDiagnostics())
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
				Expect(diagnostics).To(HaveNoDiagnostics())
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
			import time
			func print() {
			}

			time.interval(100ms) -> print()
			`
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				_, diagnostics := text.Analyze(
					ctx,
					parsedText,
					NewRoot(nil, resolver...),
				)
				Expect(diagnostics).To(HaveNoDiagnostics())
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
			time.interval(100ms) -> time.now() -> ts_out
			`
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				_, diagnostics := text.Analyze(
					ctx,
					parsedText,
					NewRoot(nil, resolver...),
				)
				Expect(diagnostics).To(HaveNoDiagnostics())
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
				Expect(diags).To(HaveNoDiagnostics())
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
				Expect(diags).To(HaveNoDiagnostics())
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
				Expect(diags).To(HaveNoDiagnostics())
				n := findNodeByType(inter.Nodes, "stub.sink")
				Expect(n.Inputs).To(HaveLen(1))
				Expect(n.Inputs[0].Name).To(Equal("value"))
			},
		)

		It(
			"Should allow time.now() to write into a plain() i64 channel",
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
			time.interval(100ms) -> time.now() -> int_out
			`
				parsedText := MustSucceed(text.Parse(text.Text{Raw: source}))
				_, diagnostics := text.Analyze(
					ctx,
					parsedText,
					NewRoot(nil, resolver...),
				)
				Expect(diagnostics).To(HaveNoDiagnostics())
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
			Expect(diags).To(HaveNoDiagnostics())
			var values []any
			for _, n := range inter.Nodes {
				if n.Type == "f" {
					values = append(values, MustBeOK(n.Inputs.Get("a")).Value)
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
			Type: types.Chan(types.Bool()),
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
			Type: types.Chan(types.Bool()),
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
				pressure -> scale(k=nope) -> out
			}
		}
	`
		faultyMessage = "undefined symbol: nope"
	)
	analyze := func(ctx SpecContext, source string) ir.IR {
		GinkgoHelper()
		parsed := MustSucceed(text.Parse(text.Text{Raw: source}))
		inter, diagnostics := text.Analyze(ctx, parsed, NewRoot(nil, resolver...))
		Expect(diagnostics).To(HaveNoDiagnostics())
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

	emptyLists := func() []TableEntry {
		return []TableEntry{
			Entry("with nothing in the parentheses", "()"),
			Entry("with a space in the parentheses", "( )"),
			Entry("with spaces in the parentheses", "(    )"),
			Entry("with tabs in the parentheses", "(\t\t)"),
			Entry("with a new line in the parentheses", "(\n)"),
			Entry("with spaces and a new line in the parentheses", "(    \n  )"),
			Entry("with a space before the parentheses", " ()"),
			Entry("with spaces before and in the parentheses", "   (    )"),
			Entry("with a tab before the parentheses", "\t()"),
		}
	}

	DescribeTable("Should accept an empty parameter list at the top level",
		func(ctx SpecContext, parens string) {
			for _, body := range []string{
				"sequence main%s {\nstage press {\n1.0 -> valve\n}\n}\nstart => main()",
				"stage main%s {\n1.0 -> valve\n}\nstart => main()",
			} {
				analyze(ctx, fmt.Sprintf(body, parens))
			}
		},
		emptyLists(),
	)

	DescribeTable("Should fix an empty parameter list on a stage in a sequence",
		func(ctx SpecContext, parens string) {
			body := "sequence outer() {\nstage main%s {\n1.0 -> valve\n}\n}\n" +
				"start => outer()"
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
					"sequence members cannot declare parameters",
			))
			Expect(found[0].Notes).To(BeEmpty())
			Expect(found[0].Fixes).To(HaveLen(1))
			Expect(found[0].Fixes[0].Title).To(Equal("Remove the parentheses"))
			Expect(applyFix(source, found[0].Fixes[0])).To(Equal(fixed))
			analyze(ctx, fixed)
		},
		emptyLists(),
	)

	DescribeTable("Should fix a top-level declaration with no parentheses",
		func(ctx SpecContext, kind, source, fixed string) {
			parsed := MustSucceed(text.Parse(text.Text{Raw: source}))
			_, diagnostics := text.Analyze(ctx, parsed, NewRoot(nil, resolver...))
			errs := diagnostics.Errors()
			Expect(errs).To(HaveLen(1), diagnostics.String())
			d := errs[0]
			Expect(d.Message).To(Equal(
				"invalid stage or sequence declaration: a top-level " + kind +
					" needs parentheses after its name",
			))
			Expect(d.Notes).To(HaveLen(1))
			Expect(d.Notes[0].Message).To(Equal("write main()"))
			Expect(d.Fixes).To(HaveLen(1))
			Expect(d.Fixes[0].Title).To(Equal("Add the parentheses"))
			Expect(applyFix(source, d.Fixes[0])).To(Equal(fixed))
			analyze(ctx, fixed)
		},
		Entry("a sequence", "sequence",
			"sequence main {\nstage press {\n1.0 -> valve\n}\n}\nstart => main()",
			"sequence main() {\nstage press {\n1.0 -> valve\n}\n}\nstart => main()"),
		Entry("a stage", "stage",
			"stage main {\n1.0 -> valve\n}\nstart => main()",
			"stage main() {\n1.0 -> valve\n}\nstart => main()"),
		Entry("a stage with a space before the brace", "stage",
			"stage main   {\n1.0 -> valve\n}\nstart => main()",
			"stage main()   {\n1.0 -> valve\n}\nstart => main()"),
	)

	DescribeTable("Should fix the name of a top-level stage with no parentheses",
		func(ctx SpecContext, source, fixed string) {
			const hold = "stage hold() {\n1.0 -> valve\n}\n"
			parsed := MustSucceed(text.Parse(text.Text{Raw: hold + source}))
			_, diagnostics := text.Analyze(ctx, parsed, NewRoot(nil, resolver...))
			errs := diagnostics.Errors()
			Expect(errs).To(HaveLen(1), diagnostics.String())
			d := errs[0]
			Expect(d.Message).To(Equal(
				"invalid transition target: hold needs parentheses",
			))
			Expect(d.Notes).To(HaveLen(1))
			Expect(d.Notes[0].Message).To(Equal("use hold()"))
			Expect(d.Fixes).To(HaveLen(1))
			Expect(d.Fixes[0].Title).To(Equal("Add the parentheses"))
			Expect(applyFix(hold+source, d.Fixes[0])).To(Equal(hold + fixed))
			analyze(ctx, hold+fixed)
		},
		Entry("after a trigger", "start => hold", "start => hold()"),
		Entry("alone on a line",
			"stage outer() {\nhold\n}\nstart => outer()",
			"stage outer() {\nhold()\n}\nstart => outer()"),
		Entry("in the declaration of a variable",
			"a := hold\nstart => a", "a := hold()\nstart => a"),
	)

	DescribeTable("Should remove the parentheses of a member with a fix",
		func(ctx SpecContext, body, params, message string) {
			source, fixed := fmt.Sprintf(body, params), fmt.Sprintf(body, "")
			parsed := MustSucceed(text.Parse(text.Text{Raw: source}))
			_, diagnostics := text.Analyze(ctx, parsed, NewRoot(nil, resolver...))
			errs := diagnostics.Errors()
			Expect(errs).To(HaveLen(1), diagnostics.String())
			d := errs[0]
			Expect(d.Code).To(Equal(codes.BodyDeclaration.Code))
			Expect(d.Message).To(HaveSuffix(": " + message))
			Expect(d.Fixes).To(HaveLen(1))
			Expect(d.Fixes[0].Title).To(Equal("Remove the parentheses"))
			Expect(applyFix(source, d.Fixes[0])).To(Equal(fixed))
			analyze(ctx, fixed)
		},
		Entry(
			"a stage in a sequence",
			"sequence outer() {\nstage main%s {\n1.0 -> valve\n}\n}\nstart => outer()",
			"(limit f64)",
			"sequence members cannot declare parameters",
		),
		Entry(
			"a sequence in a stage",
			"stage outer() {\nsequence main%s {\n1.0 -> valve\n}\n}\nstart => outer()",
			"(limit f64)",
			"stage members cannot declare parameters",
		),
		Entry(
			"a stage in a flow",
			"start => stage%s {\n1.0 -> valve\n}",
			"(limit f64)",
			"a stage in a flow cannot declare parameters",
		),
		Entry(
			"a sequence in a stage, with empty parentheses",
			"stage outer() {\nsequence main%s {\n1.0 -> valve\n}\n}\nstart => outer()",
			"()",
			"stage members cannot declare parameters",
		),
		Entry(
			"a stage in a flow, with empty parentheses",
			"start => stage%s {\n1.0 -> valve\n}",
			"()",
			"a stage in a flow cannot declare parameters",
		),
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
		Expect(diagnostics).To(HaveNoDiagnostics())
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
				pressure -> scale(k=nope) -> out
			}
		`, faultyMessage),
		Entry("with no call, for a target with no steps", `
			sequence empty() {}
			sequence main(out chan f64) {
				e := empty()
				stage run {
					0.0 -> out
					pressure > 5.0 => e
				}
			}
		`, "empty sequence: sequence 'empty' has no steps"),
		Entry("with no use of a sequence with no parameters", `
			sequence empty() {}
			sequence main() {
				e := empty()
				stage run {
					pressure > 5.0 => e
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
					pressure > limit => stage {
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
		out := MustBeOK(lo.Find(main.Children(), func(s *symbol.Symbol) bool {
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
			sequence plain() {
				stage vent {
					0.0 -> valve
				}
			}
			start => plain()
		`}))
		inter, diagnostics := text.Analyze(ctx, parsed, NewRoot(nil, resolver...))
		Expect(diagnostics).To(HaveNoDiagnostics())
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
			sequence plain() {
				stage vent {
					0.0 -> valve
				}
			}
			a := plain()
		`, ir.ScopeModeSequential),
		Entry("a call of a stage", `
			stage vent(out chan f64) {
				0.0 -> out
			}
			a := vent(valve)
		`, ir.ScopeModeParallel),
		Entry("the name of a stage", `
			stage vent() {
				0.0 -> valve
			}
			a := vent()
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

	// topLabels returns the label of each top-level scope of inter.
	topLabels := func(inter ir.IR) []string {
		return lo.FilterMap(
			slices.Concat(inter.Root.Strata...),
			func(m ir.Member, _ int) (string, bool) {
				if m.Scope == nil {
					return "", false
				}
				return m.Scope.Label, true
			},
		)
	}

	It("Should hold the copy of a call after a trigger in the stage", func(
		ctx SpecContext,
	) {
		inter := analyze(ctx, declaration+`
			stage holder() {
				pressure > 80.0 => main(50.0, valve)
			}
			start => holder()
		`)
		Expect(topLabels(inter)).To(ConsistOf("holder"))
		holder := findTopLevelScope(inter, "holder")
		Expect(holder.Transitions).To(BeEmpty())
		copies := lo.Filter(
			slices.Concat(holder.Strata...),
			func(m ir.Member, _ int) bool { return m.Scope != nil },
		)
		Expect(copies).To(HaveLen(1))
		Expect(copies[0].Scope.Key).To(Equal("$main_0"))
		Expect(copies[0].Scope.Liveness).To(Equal(ir.LivenessGated))
		Expect(copies[0].Scope.Activations).To(HaveLen(1))
	})

	It(
		"Should hold the copy of the body of a variable of a sequence at its line",
		func(ctx SpecContext) {
			inter := analyze(ctx, declaration+`
				sequence holder() {
					stage idle {
						pressure > 80.0 => a
					}
					a := main(50.0, valve)
					stage done {
					}
				}
				start => holder()
			`)
			Expect(topLabels(inter)).To(ConsistOf("holder"))
			holder := findTopLevelScope(inter, "holder")
			Expect(lo.Map(holder.Steps, func(m ir.Member, _ int) string {
				return m.Scope.Key
			})).To(Equal([]string{"idle", "$a_0", "done"}))
			Expect(holder.Steps[1].Scope.Activations).To(BeEmpty())
			Expect(holder.Transitions).To(HaveLen(1))
			Expect(holder.Transitions[0].Target.Variant).To(
				Equal(ir.StepTarget{Key: "$a_0"}),
			)
		},
	)

	It("Should start a sequence that holds only a variable at the copy of its body",
		func(ctx SpecContext) {
			inter := analyze(ctx, declaration+`
				sequence holder() {
					a := main(50.0, valve)
				}
				start => holder()
			`)
			holder := findTopLevelScope(inter, "holder")
			Expect(holder.Steps).To(HaveLen(1))
			Expect(holder.Steps[0].Scope.Key).To(Equal("$a_0"))
			Expect(holder.Transitions).To(BeEmpty())
		},
	)

	DescribeTable("Should make a stage that takes a call and the copy of the call "+
		"the steps of one sequence",
		func(ctx SpecContext, source string) {
			inter := analyze(ctx, declaration+source+`
				pressure > 80.0 => watch(main(50.0, valve))
			`)
			Expect(topLabels(inter)).To(ConsistOf("watch"))
			holder := findTopLevelScope(inter, "watch")
			Expect(holder.Mode).To(Equal(ir.ScopeModeSequential))
			Expect(holder.Liveness).To(Equal(ir.LivenessGated))
			Expect(holder.Activations).To(HaveLen(1))
			Expect(holder.Steps).To(HaveLen(2))
			stage, call := holder.Steps[0].Scope, holder.Steps[1].Scope
			Expect(stage.Mode).To(Equal(ir.ScopeModeParallel))
			Expect(stage.Label).To(BeEmpty())
			Expect(stage.Transitions).To(BeEmpty())
			Expect(call.Key).To(Equal("$run_0"))
			Expect(call.Label).To(Equal("main"))
			Expect(call.Activations).To(BeEmpty())
			Expect(holder.Transitions).To(HaveLen(1))
			Expect(holder.Transitions[0].Target.Variant).To(
				Equal(ir.StepTarget{Key: "$run_0"}),
			)
			Expect(keysOf(inter, *stage)).To(
				ContainElement(holder.Transitions[0].On.Node),
			)
		},
		Entry("with a go to in the stage", `
			stage watch(run sequence) {
				start => run
			}
		`),
		Entry("with a go to in a call that the stage passes the parameter to", `
			stage inner(body sequence) {
				start => body
			}
			stage watch(run sequence) {
				inner(run)
			}
		`),
	)

	It("Should start the sequence of a stage that takes a call at a step of the call",
		func(ctx SpecContext) {
			inter := analyze(ctx, declaration+`
				stage watch(run sequence) {
					start => run.vent
				}
				pressure > 80.0 => watch(main(50.0, valve))
			`)
			holder := findTopLevelScope(inter, "watch")
			Expect(holder.Transitions).To(BeEmpty())
			Expect(holder.Activations).To(ConsistOf(
				HaveField("Path", BeEmpty()),
				HaveField("Path", Equal([]string{"$run_0", "vent"})),
			))
		},
	)

	It("Should hold the sequence of a stage that takes a call in the stage that "+
		"makes the call", func(ctx SpecContext) {
		inter := analyze(ctx, declaration+`
			stage watch(run sequence) {
				start => run
			}
			sequence outer() {
				stage first {
					watch(main(50.0, valve))
				}
			}
			pressure > 80.0 => outer()
		`)
		outer := findTopLevelScope(inter, "outer")
		Expect(outer.Transitions).To(BeEmpty())
		holders := lo.Filter(
			slices.Concat(findMember(outer, "first").Scope.Strata...),
			func(m ir.Member, _ int) bool { return m.Scope != nil },
		)
		Expect(holders).To(HaveLen(1))
		Expect(holders[0].Scope.Mode).To(Equal(ir.ScopeModeSequential))
		Expect(holders[0].Scope.Liveness).To(Equal(ir.LivenessAlways))
		Expect(holders[0].Scope.Steps).To(HaveLen(2))
		Expect(holders[0].Scope.Transitions).To(HaveLen(1))
		Expect(holders[0].Scope.Transitions[0].Target.Variant).To(
			Equal(ir.StepTarget{Key: "$run_0"}),
		)
	})

	It("Should make the copy of a call that is an argument a step of the sequence "+
		"that takes it", func(ctx SpecContext) {
		inter := analyze(ctx, declaration+`
			sequence holder(run sequence) {
				stage idle {
					start => run
				}
			}
			pressure > 80.0 => holder(main(50.0, valve))
		`)
		holder := findTopLevelScope(inter, "holder")
		Expect(lo.Map(holder.Steps, func(m ir.Member, _ int) string {
			return m.Scope.Key
		})).To(Equal([]string{"idle", "$run_0"}))
		Expect(holder.Transitions).To(HaveLen(1))
		Expect(holder.Transitions[0].Target.Variant).To(
			Equal(ir.StepTarget{Key: "$run_0"}),
		)
	})

	It("Should lower a second name for a parameter as the parameter", func(
		ctx SpecContext,
	) {
		lower := func(name string) ir.IR {
			GinkgoHelper()
			parsed := MustSucceed(text.Parse(text.Text{Raw: declaration + `
				stage watch(run sequence) {
					r := run
					start => ` + name + `
					pressure > 90.0 => ` + name + `.vent
				}
				a := main(50.0, valve)
				pressure > 80.0 => watch(a)
			`}))
			inter, diagnostics := text.Analyze(ctx, parsed, NewRoot(nil, resolver...))
			Expect(*diagnostics).To(ConsistOf(
				HaveField("Code", codes.StageHandler.Code),
			))
			return inter
		}
		second, first := lower("r"), lower("run")
		Expect(second.Root).To(Equal(first.Root))
		Expect(second.Nodes).To(Equal(first.Nodes))
		Expect(second.Edges).To(Equal(first.Edges))
	})

	It(
		"Should give each variable of one name that two sequences declare its own "+
			"scope",
		func(
			ctx SpecContext,
		) {
			inter := analyze(ctx, declaration+`
			sequence holder() {
				sequence one {
					a := main(50.0, valve)
				}
				sequence two {
					a := main(60.0, valve)
				}
			}
			start => holder()
		`)
			Expect(topLabels(inter)).To(ConsistOf("holder"))
			var copies ir.Members
			for _, step := range findTopLevelScope(inter, "holder").Steps {
				copies = append(copies, step.Scope.Steps...)
			}
			Expect(copies).To(HaveLen(2))
			Expect(copies[0].Scope.Label).To(Equal("main"))
			Expect(copies[1].Scope.Label).To(Equal("main"))
			Expect(copies[0].Scope.Key).ToNot(Equal(copies[1].Scope.Key))
		},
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
			sequence outer() {
				sequence phase {
					stage hold {
						1.0 -> valve
					}
				}
			}
			a := outer()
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
			sequence pressurize() {
				stage press {
					1.0 -> valve
					pressure > 10.0 => next
				}
				stage vent {
					0.0 -> valve
				}
			}
			vent := pressurize()
			start => vent
		`, 1),
		Entry("a sequence in a stage", `
			sequence purge_seq() {
				stage open {
					1.0 -> valve
				}
			}
			stage station() {
				sequence purge {
					stage open {
						0.0 -> valve
						pressure > 10.0 => next
					}
				}
			}
			purge := purge_seq()
			start => station()
			pressure > 80.0 => purge
		`, 2),
		Entry("a sequence that is a step of a sequence", `
			sequence purge_seq() {
				stage open {
					1.0 -> valve
				}
			}
			sequence run() {
				stage first {
					pressure > 10.0 => next
				}
				sequence purge {
					stage open {
						0.0 -> valve
					}
				}
			}
			purge := purge_seq()
			start => run()
			pressure > 80.0 => purge
		`, 2),
	)

	It("Should keep the flows of a stage of a variable as members of the stage", func(
		ctx SpecContext,
	) {
		inter := analyze(ctx, `
			stage monitor() {
				level := 0.0
				pressure -> valve
				stage watch {
					pressure -> level
				}
			}
			a := monitor()
		`)
		var (
			nodes  []string
			scopes []ir.Scope
		)
		for _, m := range slices.Concat(findTopLevelScope(inter, "a").Strata...) {
			if m.Scope != nil {
				scopes = append(scopes, *m.Scope)
				continue
			}
			nodes = append(nodes, *m.NodeKey)
		}
		Expect(len(nodes)).To(BeNumerically(">", 1))
		Expect(scopes).To(ConsistOf(And(
			HaveField("Key", "watch"),
			HaveField("Liveness", ir.LivenessAlways),
		)))
	})

	It("Should report a variable that names a sequence of its own body", func(
		ctx SpecContext,
	) {
		parsed := MustSucceed(text.Parse(text.Text{Raw: `
			sequence main() {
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
			sequence outer() {
				local := 5.0
				a := main(` + argument + `, valve)
				stage idle {
					7.0 -> local
					start => a
				}
			}
			start => outer()
		`
	}
	// limitWriter returns the node that writes the limit parameter of the copy a.
	limitWriter := func(inter ir.IR) ir.Node {
		GinkgoHelper()
		var limit types.Type
		for _, n := range nodesOf(inter, findTopLevelScope(inter, "a")) {
			if p, ok := n.Inputs.Get("limit"); ok {
				limit = p.Type
			}
		}
		Expect(limit).To(Equal(types.VarRef(types.F64(), "var_limit_0")))
		var writers []ir.Node
		for _, e := range inter.Edges {
			if e.Target.Node == "var_limit_0" {
				writers = append(writers, findNodeByKey(inter.Nodes, e.Source.Node))
			}
		}
		Expect(writers).To(HaveLen(1))
		return writers[0]
	}

	DescribeTable("Should set a parameter from its argument when the copy starts",
		func(ctx SpecContext, argument, writer string) {
			inter := analyze(ctx, caller(argument))
			w := limitWriter(inter)
			Expect(w.Type).To(HavePrefix(writer))
			Expect(
				keysOf(inter, findTopLevelScope(inter, "a")),
			).To(ContainElement(w.Key))
		},
		Entry("a variable", "local", "constant"),
		Entry("an expression over a variable", "local * 2.0", "expression_"),
	)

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
				a := main(src * 2.0, valve)
				stage idle {
					start => a
				}
			}
		`),
		Entry("a call of a function with a channel as its argument", `
			start => main(double(pressure), valve)
			func double(x f64) f64 {
				return x * 2.0
			}
		`),
		Entry("an expression for a copy in place", `
			stage holder() {
				main(pressure * 2.0, valve)
			}
			start => holder()
		`),
		Entry("a channel-read variable for a copy in place", `
			stage holder() {
				double := pressure * 2.0
				main(double, valve)
			}
			start => holder()
		`),
		Entry("a call of a function with a channel for a copy in place", `
			stage holder() {
				main(double(pressure), valve)
			}
			start => holder()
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
					GinkgoHelper()
					for _, n := range nodesOf(inter, findTopLevelScope(inter, key)) {
						if !strings.HasSuffix(n.Type, "set_authority") {
							continue
						}
						channels = append(
							channels,
							MustBeOK(n.Inputs.Get("channel")).Value,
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
			"u8(start) -> control.set_authority(value=220, channel=out)",
			true,
		),
		Entry("by position", "u8(start) -> control.set_authority(220, out)", false),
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
				GinkgoHelper()
				for _, n := range nodesOf(inter, findTopLevelScope(inter, key)) {
					if !strings.HasSuffix(n.Type, "set_authority") {
						continue
					}
					channel := MustBeOK(n.Inputs.Get("channel"))
					value := MustBeOK(n.Inputs.Get("value"))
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
					telem.CastNumeric[float64](MustBeOK(n.Inputs.Get("gain")).Value))
				sources = append(sources,
					telem.CastNumeric[float64](MustBeOK(n.Inputs.Get("src")).Value))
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
			for _, take := range bodies(params, wait+" => next") {
				inter := analyze(ctx, "import time\n"+take+calls)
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

	DescribeTable("Should keep each digit of an integer above 2^53 in a parameter",
		func(ctx SpecContext, params, calls string) {
			for _, take := range bodies(params, "time.wait(duration=d) => next") {
				inter := analyze(ctx, "import time\n"+take+calls)
				var durations []any
				for _, n := range nodesOf(inter, findTopLevelScope(inter, "$take_0")) {
					if p, ok := n.Inputs.Get("duration"); ok {
						durations = append(durations, p.Value)
					}
				}
				Expect(durations).To(
					Equal([]any{telem.TimeSpan(9007199254740993000)}),
					take,
				)
			}
		},
		Entry("from a parameter in microseconds",
			"d i64 us", "start => take(9007199254740993us)"),
		Entry("from a top-level constant in microseconds", "d i64 ns", `
			hold_time i64 us := 9007199254740993us
			start => take(hold_time)
		`),
	)

	It("Should warn one time when an argument loses precision in its parameter", func(
		ctx SpecContext,
	) {
		for _, take := range bodies("d i64 s", "time.wait(duration=d) => next") {
			parsed := MustSucceed(text.Parse(text.Text{
				Raw: "import time\n" + take + "start => take(2500ms)",
			}))
			inter, diagnostics := text.Analyze(ctx, parsed, NewRoot(nil, resolver...))
			Expect(*diagnostics).To(ConsistOf(
				HaveField("Code", codes.UnitPrecisionLoss.Code),
			), take)
			Expect((*diagnostics)[0].Message).To(Equal(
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
				func pass(x i64 s) {t bool} f64 {
					return 1.0
				}
			` + take + "start => take(2500ms, valve)"}))
			inter, diagnostics := text.Analyze(ctx, parsed, NewRoot(nil, resolver...))
			Expect(*diagnostics).To(ConsistOf(
				HaveField("Code", codes.UnitPrecisionLoss.Code),
			), take)
			Expect((*diagnostics)[0].Message).To(Equal(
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
			{"a name", "plain()", "$plain_0"},
		}
		entries := make([]TableEntry, 0, 3*len(uses))
		for _, u := range uses {
			entries = append(entries,
				Entry(u.name+" as an item of a stage",
					"stage holder() {\n"+u.use+"\n}\nstart => holder()",
					[]string{"$holder_0", u.key}, ir.LivenessAlways, 0),
				Entry(u.name+" as a step of a sequence",
					"sequence holder() {\n"+u.use+"\n}\nstart => holder()",
					[]string{"$holder_0", "step_0"}, ir.LivenessGated, 0),
				Entry(u.name+" in a flow at the top level",
					"start => "+u.use,
					[]string{u.key}, ir.LivenessGated, 1),
			)
		}
		return entries
	}

	DescribeTable("Should place a copy in the scope that holds its use",
		func(
			ctx SpecContext,
			source string,
			path []string,
			liveness ir.Liveness,
			activations int,
		) {
			inter := analyze(ctx, declaration+`
			sequence plain() {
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

	It("Should key an anonymous body by its instance", func(ctx SpecContext) {
		inter := analyze(ctx, `
			sequence watch(limit f64, out chan f64) {
				stage armed {
					pressure > limit => stage {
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

	Describe("A parameter in the body that a variable declares", func() {
		const callees = `
			func double(x f64) f64 {
				return x * 2.0
			}
			stage set(value f64, out chan f64) {
				value -> out
			}
			stage open() {
				1.0 -> valve_b
			}
		`
		// inEachBody returns an entry for each kind of body that can hold line.
		inEachBody := func(description, line string, args ...any) []TableEntry {
			return lo.Map([][2]string{
				{"a stage", "w := stage {\n%s\n}"},
				{"a sequence", "w := sequence {\nstage s {\n%s\n}\n}"},
				{"a body in a body", "w := sequence {\nv := stage {\n%s\n}\n}"},
			}, func(body [2]string, _ int) TableEntry {
				return Entry(
					description+" in "+body[0],
					append([]any{fmt.Sprintf(body[1], line)}, args...)...,
				)
			})
		}
		// inputsOf returns the value of input on each node that scope holds.
		inputsOf := func(inter ir.IR, scope ir.Scope, input string) []any {
			return lo.FilterMap(
				nodesOf(inter, scope),
				func(n ir.Node, _ int) (any, bool) {
					param, ok := n.Inputs.Get(input)
					return param.Value, ok
				},
			)
		}

		DescribeTable("Should use the channel of each call",
			func(ctx SpecContext, body string) {
				inter := analyze(ctx, callees+`
					sequence m(c chan f64) {
						`+body+`
					}
					start => m(valve)
					abort_cmd => m(tank_pt)
				`)
				for key, channel := range map[string]map[uint32]string{
					"$m_0": {103: "valve"},
					"$m_1": {106: "tank_pt"},
				} {
					scope := findTopLevelScope(inter, key)
					Expect(inputsOf(inter, scope, "channel")).
						To(ContainElement(BeKeyOf(channel)))
					used := types.NewChannels()
					for _, n := range nodesOf(inter, scope) {
						maps.Copy(used.Read, n.Channels.Read)
						maps.Copy(used.Write, n.Channels.Write)
					}
					delete(used.Write, 104)
					Expect(lo.Assign(used.Read, used.Write)).To(Equal(channel))
				}
			},
			inEachBody("a write", "5.0 -> c"),
			inEachBody("a read", "c -> valve_b"),
			inEachBody("a read in an expression", "c + 1.0 -> valve_b"),
			inEachBody("an argument of a call", "set(5.0, c)"),
		)

		DescribeTable("Should use the value of each call",
			func(ctx SpecContext, body, input string) {
				inter := analyze(ctx, callees+`
					sequence m(l f64) {
						`+body+`
					}
					start => m(3.0)
					abort_cmd => m(4.0)
				`)
				for key, value := range map[string]float64{"$m_0": 3, "$m_1": 4} {
					scope := findTopLevelScope(inter, key)
					Expect(inputsOf(inter, scope, input)).To(Equal([]any{value}))
					Expect(inputsOf(inter, scope, "channel")).
						To(Equal([]any{uint32(103)}))
					for _, n := range nodesOf(inter, scope) {
						Expect(n.Channels.Read).To(BeEmpty())
					}
				}
			},
			inEachBody("a read", "l -> valve", "value"),
			inEachBody("an expression", "l + 0.0 -> valve", "l"),
			inEachBody("an argument of a function", "double(l) -> valve", "x"),
			inEachBody("an argument of a call", "set(l, valve)", "value"),
		)

		DescribeTable("Should go to the stage that the call passes",
			func(ctx SpecContext, body string) {
				inter := analyze(ctx, callees+`
					sequence m(t stage) {
						`+body+`
					}
					sequence main() {
						e := stage {
							1.0 -> valve
						}
						stage run {
							m(e)
						}
					}
					start => main()
					abort_cmd => m(open())
				`)
				for key, target := range map[string]string{
					"$main_0": "$e_0", "$m_1": "$t_0",
				} {
					holder := findTopLevelScope(inter, key)
					Expect(holder.Transitions).To(HaveLen(1))
					Expect(holder.Transitions[0].Target.Variant).
						To(Equal(ir.StepTarget{Key: target}))
					Expect(keysOf(inter, holder)).
						To(ContainElement(holder.Transitions[0].On.Node))
				}
			},
			inEachBody("a go to", "tank_pt > 500 => t"),
		)
	})

	DescribeTable("Should use the arguments of each call of a stage that takes itself",
		func(ctx SpecContext, line, call string) {
			inter := analyze(ctx, `
				stage hold(value f64, t stage) {
					`+line+` -> valve
					tank_pt > 500 => t
				}
				stage open() {
					1.0 -> valve_b
				}
				sequence main() {
					x f64 := 1.0
					stage change {
						x = 2.0
					}
					stage run {
						`+call+`
					}
				}
				start => main()
			`)
			sources := lo.FilterMap(
				inter.Edges,
				func(e ir.Edge, _ int) (ir.Node, bool) {
					target := findNodeByKey(inter.Nodes, e.Target.Node)
					channel, ok := target.Inputs.Get("channel")
					return findNodeByKey(inter.Nodes, e.Source.Node), ok &&
						target.Type == "write" && channel.Value == uint32(103)
				},
			)
			held := lo.CountBy(sources, func(n ir.Node) bool {
				return MustBeOK(lo.First(n.Inputs)).Value == 7.0
			})
			Expect(sources).To(HaveLen(2))
			Expect(held).To(Equal(1))
		},
		Entry("a constant in a variable", "value", "hold(x, hold(7.0, open()))"),
		Entry("a variable in a constant", "value + 0.0",
			"hold(7.0, hold(x, open()))"),
	)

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

		DescribeTable("Should go to the step that a call passes",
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
				sequence main() {
					stage press {
						watch(vent)
					}
					stage vent {
						0.0 -> valve
					}
				}
				start => main()
			`),
			Entry("a step that is a sequence, for a sequence parameter", "monitor", `
				sequence main() {
					stage press {
						monitor(vent)
					}
					sequence vent {
						stage open {
							0.0 -> valve
						}
					}
				}
				start => main()
			`),
			Entry("a step that a parameter passes on", "watch", `
				stage outer(t stage) {
					watch(t)
				}
				sequence main() {
					stage press {
						outer(vent)
					}
					stage vent {
						0.0 -> valve
					}
				}
				start => main()
			`),
			Entry("a step of a sequence two levels up", "watch", `
				sequence main() {
					sequence press {
						stage hold {
							watch(vent)
						}
					}
					stage vent {
						0.0 -> valve
					}
				}
				start => main()
			`),
			Entry("a step that a call after a trigger takes", "watch", `
				sequence main() {
					stage press {
						abort_cmd => watch(vent)
					}
					stage vent {
						0.0 -> valve
					}
				}
				start => main()
			`),
			Entry("a step that a parameter passes to a call after a trigger", "watch", `
				stage outer(t stage) {
					abort_cmd => watch(t)
				}
				sequence main() {
					stage press {
						outer(vent)
					}
					stage vent {
						0.0 -> valve
					}
				}
				start => main()
			`),
		)

		It("Should go to the step of each call", func(ctx SpecContext) {
			inter := analyze(ctx, watch+`
				sequence main() {
					stage press {
						watch(vent)
					}
					stage vent {
						watch(press)
					}
				}
				start => main()
			`)
			targets := lo.Map(
				findTopLevelScope(inter, "main").Transitions,
				func(t ir.Transition, _ int) any { return t.Target.Variant },
			)
			Expect(targets).To(ConsistOf(
				ir.StepTarget{Key: "vent"}, ir.StepTarget{Key: "press"},
			))
		})

		const hotfire = `
			stage high_level_monitor(hf sequence) {
				pressure > 80.0 => hf.s1
				pressure > 90.0 => hf.s2
			}
			sequence hotfire() {
				stage s1 {
					1.0 -> valve
				}
				stage s2 {
					0.0 -> valve
				}
			}
		`

		It("Should start the variable that a call passes", func(ctx SpecContext) {
			inter := analyze(ctx, hotfire+`
				x := hotfire()
				start => high_level_monitor(x)
			`)
			Expect(copiesOf(inter, "$hf_")).To(BeEmpty())
			started := findTopLevelScope(inter, "x")
			Expect(started.Activations).To(HaveLen(2))
			Expect(started.Activations[0].Path).To(Equal([]string{"s1"}))
		})

		DescribeTable(
			"Should end the top-level stage or sequence that goes to a variable "+
				"through a parameter",
			func(ctx SpecContext, source, holder, variable, path string) {
				inter := analyze(ctx, watch+hotfire+declaration+source)
				ended := findTopLevelScope(inter, holder)
				Expect(ended.Transitions).To(HaveLen(1))
				Expect(ended.Transitions[0].Target.Variant).To(Equal(ir.ExitTarget{}))
				started := findTopLevelScope(inter, variable)
				Expect(started.Transitions).ToNot(
					ContainElement(HaveField("Target.Variant", ir.ExitTarget{})),
				)
				Expect(started.Activations).To(HaveLen(1))
				Expect(started.Activations[0].On).To(Equal(ended.Transitions[0].On))
				Expect(strings.Join(started.Activations[0].Path, ".")).To(Equal(path))
			},
			Entry("with no step after the parameter", `
				m := main(50.0, valve)
				start => monitor(m)
			`, "monitor", "m", ""),
			Entry("with a step after the parameter", `
				stage skip(hf sequence) {
					tank_pt > 500 => hf.s2
				}
				x := hotfire()
				start => skip(x)
			`, "skip", "x", "s2"),
			Entry("from a call in a stage of a sequence", `
				sequence outer(run sequence) {
					stage idle {
						monitor(run)
					}
					stage done {
					}
				}
				m := main(50.0, valve)
				start => outer(m)
			`, "outer", "m", ""),
			Entry("from the copy of a variable", `
				m := main(50.0, valve)
				w := monitor(m)
				start => w
			`, "w", "m", ""),
		)

		It("Should start a member of a variable that a call passes", func(
			ctx SpecContext,
		) {
			inter := analyze(ctx, watch+hotfire+`
				x := hotfire()
				start => watch(x.s2)
			`)
			started := findTopLevelScope(inter, "x")
			Expect(started.Activations).To(HaveLen(1))
			Expect(started.Activations[0].Path).To(Equal([]string{"s2"}))
		})

		It("Should start the whole copy for the name of the parameter", func(
			ctx SpecContext,
		) {
			inter := analyze(ctx, watch+declaration+`
				m := main(50.0, valve)
				start => monitor(m)
			`)
			started := findTopLevelScope(inter, "m")
			Expect(started.Activations).To(HaveLen(1))
			Expect(started.Activations[0].Path).To(BeEmpty())
			written := lo.FlatMap(
				nodesOf(inter, started),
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
					high_level_monitor(run)
				}
				x := hotfire()
				start => outer(x)
			`)
			Expect(copiesOf(inter, "$hotfire_")).To(BeEmpty())
			Expect(findTopLevelScope(inter, "x").Activations).To(HaveLen(2))
			Expect(findTopLevelScope(inter, "outer").Transitions).To(HaveExactElements(
				HaveField("Target.Variant", ir.ExitTarget{}),
				HaveField("Target.Variant", ir.ExitTarget{}),
			))
			passed := copiesOf(inter, "$high_level_monitor_")
			Expect(passed).To(HaveLen(1))
			Expect(passed[0].Transitions).To(BeEmpty())
		})

		It("Should allow a call that takes a parameter in a stage at two depths", func(
			ctx SpecContext,
		) {
			inter := analyze(ctx, `
				stage wrap(p stage) {
					abort_cmd => hold(p)
				}
				stage hold(q stage) {
					start => q
				}
				stage leaf() {
					1.0 -> valve
				}
				l := leaf()
				stage mid() {
					wrap(l)
				}
				m := mid()
				start => wrap(m)
			`)
			// The copy of mid that m names holds a second wrap, with its own hold.
			Expect(copiesOf(inter, "$wrap_")).To(HaveLen(2))
			Expect(copiesOf(inter, "$hold_")).To(HaveLen(2))
			Expect(copiesOf(inter, "$m_")).To(HaveLen(1))
			Expect(copiesOf(inter, "$l_")).To(HaveLen(1))
		})

		DescribeTable(
			"Should report a label alone on a line",
			func(ctx SpecContext, source, message string, line int) {
				// The declaration takes the first five lines of each program.
				source = "sequence fill() {\n    stage open {\n        1.0 -> valve\n" +
					"    }\n}\n" + source
				parsed := MustSucceed(text.Parse(text.Text{Raw: source}))
				_, diagnostics := text.Analyze(ctx, parsed, NewRoot(nil, resolver...))
				errs := diagnostics.Errors()
				Expect(errs).To(HaveLen(1), diagnostics.String())
				Expect(
					errs[0].Code,
				).To(Equal(codes.TransitionTarget.Code), diagnostics.String())
				Expect(
					errs[0].Message,
				).To(Equal("invalid transition target: " + message))
				Expect(errs[0].Range.Start.Line + 1).To(BeEquivalentTo(line))
			},
			Entry("a variable of a sequence", `sequence outer() {
				a := fill()
				stage wait {
					start => next
				}
				a
			}
			start => outer()`, "'a' already runs at line 7", 11),
			Entry("a second name of a variable", `sequence outer() {
				b := a
				a := fill()
				b
			}
			start => outer()`, "'b' already runs at line 8", 9),
			Entry("a step of a variable", `sequence outer() {
				a := fill()
				a.open
			}
			start => outer()`, "'a.open' already runs in 'a'", 8),
			Entry("a parameter of a sequence", `sequence outer(last sequence) {
				last
			}`, "'last' is a label and runs nothing alone on a line", 7),
			Entry("a parameter of a stage", `stage outer(body stage) {
				body
			}`, "'body' is a label and runs nothing alone on a line", 7),
		)

		const mixed = `
			sequence mixed() {
				stage hold {
					1.0 -> valve
				}
				sequence run {
					stage a {
						0.0 -> valve
					}
				}
			}
			stage watch(target stage) {
				tank_pt > 500 => target
			}
			stage follow(seq sequence) {
				start => seq
			}
		`

		It("Should pass on a member that fits the parameter", func(ctx SpecContext) {
			analyze(ctx, mixed+`
				stage good(hf sequence) {
					watch(hf.hold)
					start => follow(hf.run)
				}
				x := mixed()
				abort_cmd => good(x)
			`)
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
			Entry("a member that the body of a variable does not have", hotfire+`
				stage bad(hf sequence) {
					start => hf.nope
				}
				x := hotfire()
				abort_cmd => bad(x)
			`, "E4011", "channel x.nope does not exist", "x)"),
			Entry("a member inside a stage of the body of a variable", `
				sequence deep() {
					stage hold {
						1.0 -> valve
						stage watch {
							0.0 -> valve
						}
					}
				}
				stage bad(hf sequence) {
					start => hf.hold.watch
				}
				x := deep()
				abort_cmd => bad(x)
			`, "E5019", "partial start of a stage: 'x.hold.watch' is inside the "+
				"stage 'hold'", "x)"),
			Entry("a member of the stage of a variable", `
				stage top() {
					1.0 -> valve
					stage inner {
						0.0 -> valve
					}
				}
				stage bad(t stage) {
					start => t.inner
				}
				x := top()
				abort_cmd => bad(x)
			`, "E5019", "partial start of a stage: 'x.inner' is inside the stage "+
				"'top'", "x)"),
			Entry("a sequence that a parameter passes on to a stage parameter", mixed+`
				stage bad(hf sequence) {
					watch(hf.run)
				}
				x := mixed()
				abort_cmd => bad(x)
			`, "E3005", "invalid argument value: argument 'x.run' for parameter "+
				"'target' of stage 'watch' must be a stage", "x)"),
			Entry("a sequence that a parameter passes on after an arrow", mixed+`
				stage bad(hf sequence) {
					start => watch(hf.run)
				}
				x := mixed()
				abort_cmd => bad(x)
			`, "E3005", "invalid argument value: argument 'x.run' for parameter "+
				"'target' of stage 'watch' must be a stage", "x)"),
			Entry("a stage that a parameter passes on to a sequence parameter", mixed+`
				stage bad(hf sequence) {
					follow(hf.hold)
				}
				x := mixed()
				abort_cmd => bad(x)
			`, "E3005", "invalid argument value: argument 'x.hold' for parameter "+
				"'seq' of stage 'follow' must be a sequence", "x)"),
			Entry("a member of a step", `
				stage bad(t stage) {
					start => t.m
				}
				sequence main() {
					stage press {
						bad(vent)
					}
					stage vent {
						0.0 -> valve
					}
				}
				abort_cmd => main()
			`, "E4011", "channel vent.m does not exist", "vent)"),
			Entry("a stage that goes to the variable that names it", `
				x := c()
				stage wrap(p stage) {
					start => p
				}
				stage c() {
					wrap(x)
				}
				start => x
			`, "E5005", "invalid transition target: a line inside the copy of 'x' "+
				"cannot go to 'x'", "x)"),
		)
	})
})

var _ = Describe("Series conditions", func() {
	DescribeTable("Should refuse a series as a condition",
		func(ctx SpecContext, source, message string) {
			channel := func(name string, id int) symbol.Symbol {
				return symbol.Symbol{
					Name: name,
					Kind: symbol.KindChannel,
					Type: types.Chan(types.F64()),
					ID:   id,
				}
			}
			Expect(mustFailAnalyze(ctx, `
func pair() {v f64} series f64 { return [v, v] }
func show() {s series f64} i64 { return len(s) }
`+source, channel("x", 1), channel("out", 2)).String()).
				To(ContainSubstring(message))
		},
		Entry("before a function", `x -> pair() => show()`,
			"a series f64 cannot be a condition"),
		Entry("before a stage", `
stage main() { x -> out }
x -> pair() => main()`, "a series f64 cannot be a condition"),
		Entry("before next", `
sequence main() {
	stage a { x * [1.0] => next }
	x -> out
}
x > 0.0 => main()`, "a series f64 cannot be a condition"),
		Entry("before a stage in a routing table", `
func routed() {v f64} (o series f64) { o = [v] }
stage main() { x -> out }
x -> routed() -> {o: main()}`, "a series f64 cannot be a condition"),
		Entry("before a function in a routing table", `
func routed() {v f64} (o f64) { o = v }
x -> routed() -> {o: pair() => show()}`, "a series f64 cannot be a condition"),
		Entry("at the end of a step", `
sequence main() {
	x -> pair()
	x -> out
}
x > 0.0 => main()`, "a step cannot end with a series f64"),
		Entry("in a step that is only a call", `
func gen() series f64 { return [1.0] }
sequence main() {
	gen()
	x -> out
}
x > 0.0 => main()`, "a step cannot end with a series f64"),
	)
})

var _ = Describe("Series writes", func() {
	DescribeTable("Should give the write of a channel the whole series",
		func(ctx SpecContext, source string) {
			prog := mustAnalyze(ctx, source,
				symbol.Symbol{
					Name: "x",
					Kind: symbol.KindChannel,
					Type: types.Chan(types.F64()),
					ID:   1,
				},
				symbol.Symbol{
					Name: "out",
					Kind: symbol.KindChannel,
					Type: types.Chan(types.F64()),
					ID:   2,
				},
			)
			write := findNodeByType(prog.Nodes, "write")
			Expect(write.Inputs[0].Type).To(Equal(types.Series(types.F64())))
		},
		Entry("at the end of a flow", `
func pair() {v f64} series f64 { return [v, v] }
x -> pair() -> out`),
		Entry("in a routing table", `
func routed() {v f64} (o series f64) { o = [v] }
x -> routed() -> {o: out}`),
	)
})
