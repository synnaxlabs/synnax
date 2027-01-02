// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package timegroup_test

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc"
	"github.com/synnaxlabs/arc/analyzer/timegroup"
	"github.com/synnaxlabs/arc/analyzer/units"
	"github.com/synnaxlabs/arc/graph"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/stl"
	"github.com/synnaxlabs/arc/symbol"
	. "github.com/synnaxlabs/arc/symbol/testutil"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/arc/types"
	. "github.com/synnaxlabs/x/diagnostics/testutil"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/testutil"
)

func channel(name string, key int, t types.Type) symbol.Symbol {
	return symbol.Symbol{
		Name: name,
		Kind: symbol.KindChannel,
		Type: types.Chan(t),
		ID:   key,
	}
}

var (
	psi, _   = units.Resolve("psi")
	channels = StaticResolver{
		channel("a", 1, types.F32()),
		channel("b", 2, types.F32()),
		channel("c", 3, types.F32()),
		channel("x", 4, types.F32()),
		channel("d", 5, types.F32()),
		channel("e", 6, types.U8()),
		channel("label", 7, types.String()),
		channel("p", 8, types.WithUnit(types.F64(), psi)),
		channel("open", 9, types.Bool()),
		channel("shut", 10, types.Bool()),
		channel("q", 11, units.In(types.F64(), "bar")),
	}
)

// modules holds the source of each module that the specs import, by path.
var modules = map[string]string{
	"m": "export func w() {\n    a = 1\n}\n",
}

func newRoot() *symbol.Symbol {
	loader := text.NewLoader(text.LoaderConfig{
		Source: func(_ context.Context, path string) (text.Module, error) {
			src, ok := modules[path]
			if !ok {
				return text.Module{}, errors.Wrapf(symbol.ErrModuleNotFound, "%q", path)
			}
			return text.Module{Text: text.Text{Raw: src}, Channels: channels}, nil
		},
		Ambient: stl.NewSymbols,
	})
	return symbol.NewRoot(channels, stl.NewSymbols(), symbol.WithModules(loader))
}

func analyze(ctx context.Context, src string) ir.IR {
	GinkgoHelper()
	t, diag := text.Parse(text.Text{Raw: src})
	Expect(diag).To(HaveNoDiagnostics())
	prog, diag := text.Analyze(ctx, t, newRoot())
	Expect(diag).To(HaveNoDiagnostics())
	return prog
}

func group(keys ...uint32) ir.TimeGroup { return ir.TimeGroup{Channels: keys} }

var _ = Describe("Time groups", func() {
	DescribeTable("Should merge the channels that a program always writes together",
		func(ctx SpecContext, src string, want []ir.TimeGroup) {
			Expect(analyze(ctx, src).TimeGroups).To(Equal(want))
		},
		Entry("two writes in a body", `
func f() {
    a = 1
    b = 2
}
x -> f()
`, []ir.TimeGroup{group(1, 2)}),
		Entry("writes in descending order of key", `
func f() {
    d = 3
    b = 2
    a = 1
}
x -> f()
`, []ir.TimeGroup{group(1, 2, 5)}),
		Entry("two groups in ascending order of their first channel", `
func f() {
    e = 1
    d = 1
}
func g() {
    b = 1
    a = 1
}
x -> f()
x -> g()
`, []ir.TimeGroup{group(1, 2), group(5, 6)}),
		Entry("right sides from the list that cannot trap", `
func f() {v f32} {
    t f32 := 2.0
    a = f32(t) * 2.0 + v - 1.0
    b = -v
    e = u8(v > t)
}
x -> f()
`, []ir.TimeGroup{group(1, 2, 6)}),
		Entry("an input set where the function is instantiated", `
func f(k f32) {v f32} {
    a = 1
    b = k
}
x -> f(k=2.0)
`, []ir.TimeGroup{group(1, 2)}),
		Entry("a division before the first write", `
func f() {v f32} {
    a = v / 2.0
    b = 2
}
x -> f()
`, []ir.TimeGroup{group(1, 2)}),
		Entry("a value with the unit of its channel", `
func f() {
    a = 1
    p = 6.9psi
}
x -> f()
`, []ir.TimeGroup{group(1, 8)}),
		Entry("a number with no unit in a channel with one", `
func f() {
    a = 1
    p = 7
}
x -> f()
`, []ir.TimeGroup{group(1, 8)}),
		Entry("a product with no unit in a channel with one", `
func f() {
    a = 1
    p = 2 * 3
}
x -> f()
`, []ir.TimeGroup{group(1, 8)}),
		Entry("one function under two flows", `
func f() {
    a = 1
    b = 2
}
x -> f()
c -> f()
`, []ir.TimeGroup{group(1, 2)}),
		Entry("a body in a stage", `
func f() {
    a = 1
    b = 2
}
stage s() {
    x -> f()
}
x > 1.0 => s()
`, []ir.TimeGroup{group(1, 2)}),
		Entry("the sinks of one output port", `
v := x * 2.0
v -> a
v -> b
`, []ir.TimeGroup{group(1, 2)}),
		Entry("the sinks of one port written by explicit nodes", `
v := x * 2.0
v -> write(channel=b)
v -> write(channel=a)
`, []ir.TimeGroup{group(1, 2)}),
		Entry("the sinks of a number with no unit in channels with different units", `
sequence main() {
    v := 1.0
    stage s {
        f64(x) -> v
        v -> p
        v -> q
    }
}
x > 1.0 => main()
`, []ir.TimeGroup{group(8, 11)}),
	)

	DescribeTable("Should keep apart the channels that a program can write alone",
		func(ctx SpecContext, src string) {
			Expect(analyze(ctx, src).TimeGroups).To(BeNil())
		},
		Entry("rule 1: writes in two statement lists", `
func f() {v f32} {
    a = 1
    if v > 0.0 {
        b = 2
    }
}
x -> f()
`),
		Entry("rule 1: a channel written twice in a segment", `
func f() {
    a = 1
    b = 2
    a = 3
}
x -> f()
`),
		Entry("rule 1: a value that needs a conversion", `
func f() {
    a = 1
    p = 6.9kPa
}
x -> f()
`),
		Entry("rule 2: a division", `
func f() {v f32} {
    a = 1
    b = 2.0 / v
}
x -> f()
`),
		Entry("rule 2: a modulo", `
func f() {v i32} {
    a = 1
    b = f32(5 % v)
}
i32(x) -> f()
`),
		Entry("rule 2: an exponent", `
func f() {v f32} {
    a = 1
    b = v ^ 2.0
}
x -> f()
`),
		Entry("rule 2: a logical not", `
func f() {v f32} {
    a = 1
    e = u8(not (v > 1.0))
}
x -> f()
`),
		Entry("rule 2: a channel read", `
func f() {
    a = 1
    b = x
}
x -> f()
`),
		Entry("rule 2: an index into a series", `
func f() {
    s := [1.0, 2.0]
    a = 1
    b = f32(s[0])
}
x -> f()
`),
		Entry("rule 2: a call", `
func h() f32 {
    return 1.0
}
func f() {
    a = 1
    b = h()
}
x -> f()
`),
		Entry("rule 2: text", `
func f() {
    a = 1
    label = "on"
}
x -> f()
`),
		Entry("rule 3: a return", `
func f() {v f32} {
    a = 1
    if v > 0.0 {
        return
    }
    b = 2
}
x -> f()
`),
		Entry("rule 3: a loop", `
func f() {
    a = 1
    for {
        break
    }
    b = 2
}
x -> f()
`),
		Entry("rule 4: another body that writes one channel", `
func f() {
    a = 1
    b = 2
}
func g() {
    a = 3
}
x -> f()
x -> g()
`),
		Entry("rule 4: a branch of the same body that writes one channel", `
func f() {v f32} {
    a = 1
    b = 2
    if v > 0.0 {
        a = 3
    }
}
x -> f()
`),
		Entry("rule 4: a flow that writes one channel", `
func f() {
    a = 1
    b = 2
}
x -> f()
x -> a
`),
		Entry("rule 4: a module that writes one channel", `
import m

func f() {
    a = 1
    b = 2
}
x -> f()
x -> m.w()
`),
		Entry("rule 5: a conditional edge", `
v := x > 2.0
v -> open
v => shut
`),
		Entry("rule 5: sinks in two scopes", `
v := x * 2.0
v -> a
stage s() {
    v -> b
}
x > 1.0 => s()
`),
		Entry("rule 5: another node that writes a channel of the port", `
v := x * 2.0
v -> a
v -> b
x -> a
`),
		Entry("rule 5: a port that gives a series", `
func pair() {v f32} series f32 {
    return [v, v]
}
y := x * [1.0, 2.0]
y -> a
y -> b
x -> pair() -> c
`),
		Entry("rule 5: a series and a value from it", `
func pair() {v f32} series f32 {
    return [v, v]
}
func first() {s series f32} f32 {
    return s[0]
}
x -> pair() -> a
x -> pair() -> first() -> b
`),
		Entry("rule 5: a port with one sink", `
v := x * 2.0
v -> a
`),
		Entry("rule 6: a channel written through a parameter", `
func g(ch chan f32) {
    ch = 1
    b = 2
}
x -> g(a)
`),
		Entry("rule 6: a flow into a channel parameter", `
stage s(w chan f32) {
    v := x * 2.0
    v -> w
    v -> b
}
x > 1.0 => s(a)
`),
		Entry("rule 6: a channel written through an alias", `
c2 := a
v := x * 2.0
v -> c2
v -> b
`),
	)

	Describe("The place of the sinks of a port", func() {
		// The text lowers each flow step into a scope of its own and puts a source
		// after its sinks, so these specs move the members of a compiled program.
		var prog ir.IR
		JustBeforeEach(func(ctx SpecContext) {
			prog = analyze(ctx, "v := x * 2.0\nv -> a\nv -> b")
			Expect(prog.TimeGroups).To(Equal([]ir.TimeGroup{group(1, 2)}))
		})

		member := func(key string) ir.Member { return ir.Member{NodeKey: &key} }

		It("Should keep apart sinks that are steps", func(ctx SpecContext) {
			prog.Root.Steps = ir.Members{member("write_a_0"), member("write_b_0")}
			prog.Root.Strata = []ir.Members{
				{member("var_v_0"), member("on_x_0")},
				{member("expression_1_0")},
			}
			Expect(timegroup.Analyze(ctx, prog, nil)).To(BeNil())
		})

		It("Should keep apart sinks with their source between them", func(
			ctx SpecContext,
		) {
			prog.Root.Strata = []ir.Members{
				{
					member("write_a_0"),
					member("var_v_0"),
					member("write_b_0"),
					member("on_x_0"),
				},
				{member("expression_1_0")},
			}
			Expect(timegroup.Analyze(ctx, prog, nil)).To(BeNil())
		})
	})

	It("Should give a graph no groups", func(ctx SpecContext) {
		g := graph.Graph{
			Nodes: graph.Nodes{{Key: "on"}, {Key: "wa"}, {Key: "wb"}},
			Edges: []graph.Edge{
				{
					Source: ir.Handle{Node: "on", Param: ir.DefaultOutputParam},
					Target: ir.Handle{Node: "wa", Param: ir.DefaultInputParam},
					Kind:   ir.EdgeKindContinuous,
				},
				{
					Source: ir.Handle{Node: "on", Param: ir.DefaultOutputParam},
					Target: ir.Handle{Node: "wb", Param: ir.DefaultInputParam},
					Kind:   ir.EdgeKindContinuous,
				},
			},
			Inputs: map[string]msgpack.EncodedJSON{
				"on": {"type": "on", "channel": 4},
				"wa": {"type": "write", "channel": 1},
				"wb": {"type": "write", "channel": 2},
			},
		}
		prog := MustSucceed(arc.CompileGraph(ctx, g, NewRoot(channels)))
		Expect(prog.TimeGroups).To(BeNil())
	})

	It("Should give a module no groups", func(ctx SpecContext) {
		t, diag := text.Parse(text.Text{Raw: "func f() {\n    a = 1\n    b = 2\n}\n"})
		Expect(diag).To(HaveNoDiagnostics())
		prog, diag := text.AnalyzeModule(ctx, t, newRoot())
		Expect(diag).To(HaveNoDiagnostics())
		Expect(prog.TimeGroups).To(BeNil())
	})
})
