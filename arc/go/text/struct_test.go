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
	"maps"
	"slices"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/symbol"
	. "github.com/synnaxlabs/arc/symbol/testutil"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/arc/types"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Structs", func() {
	channel := func(name string, t types.Type, id int) symbol.Symbol {
		return symbol.Symbol{
			Name: name, Kind: symbol.KindChannel, Type: types.Chan(t), ID: id,
		}
	}
	// A key above the count of local symbols is never the ID of a parameter.
	channels := []symbol.Symbol{
		channel("trig", types.Bool(), 1048577),
		channel("a_pt", types.F32(), 1048578),
		channel("a_out", types.I64(), 1048579),
		channel("a_level", types.F32(), 1048580),
		channel("b_out", types.I64(), 1048581),
	}
	const tank = `
struct tank {
    pt    chan f32,
    out   chan i64,
    limit f32,
}
`
	// channelsOf returns the type and the channels of each node, in order.
	channelsOf := func(prog ir.IR) []string {
		nodes := make([]string, 0, len(prog.Nodes))
		for _, n := range prog.Nodes {
			// The name of an expression has a number that depends on the program.
			nodeType, _, _ := strings.Cut(n.Type, "_")
			nodes = append(nodes, fmt.Sprintf(
				"%s read=%v write=%v",
				nodeType,
				slices.Sorted(maps.Keys(n.Channels.Read)),
				slices.Sorted(maps.Keys(n.Channels.Write)),
			))
		}
		slices.Sort(nodes)
		return nodes
	}
	sameNodes := func(ctx SpecContext, plain, withStruct string) {
		GinkgoHelper()
		want := channelsOf(mustAnalyze(ctx, plain, channels...))
		Expect(want).ToNot(BeEmpty())
		Expect(channelsOf(mustAnalyze(ctx, tank+withStruct, channels...))).
			To(Equal(want))
	}

	It("Should give the nodes of a flow with one variable for each field", func(
		ctx SpecContext,
	) {
		sameNodes(ctx, `
limit f32 := 300

i64(a_pt + limit) -> a_out
`, `
tank_a := tank{pt = a_pt, out = a_out, limit = 300}

i64(tank_a.pt + tank_a.limit) -> tank_a.out
`)
	})

	It("Should give the nodes of a stage with one variable for each field", func(
		ctx SpecContext,
	) {
		sameNodes(ctx, `
stage hold() {
    limit f32 := 300
    i64(a_pt + limit) -> a_out
}

trig => hold()
`, `
stage hold() {
    t := tank{pt = a_pt, out = a_out, limit = 300}
    i64(t.pt + t.limit) -> t.out
}

trig => hold()
`)
	})

	It("Should give the nodes of a sequence with one variable for each field", func(
		ctx SpecContext,
	) {
		sameNodes(ctx, `
sequence fill() {
    limit f32 := 300
    stage open {
        i64(a_pt + limit) -> a_out
    }
}

trig => fill()
`, `
sequence fill() {
    t := tank{pt = a_pt, out = a_out, limit = 300}
    stage open {
        i64(t.pt + t.limit) -> t.out
    }
}

trig => fill()
`)
	})

	DescribeTable(
		"Should give the nodes of a sequence with one parameter for each field",
		func(ctx SpecContext, start string) {
			sameNodes(ctx, `
sequence fill(pt chan f32, out chan i64, limit f32) {
    stage open {
        i64(pt + limit) -> out
    }
}

a_run := fill(a_pt, a_out, 300)

trig => a_run
`, `
tank_a := tank{pt = a_pt, out = a_out, limit = 300}

sequence fill(t tank) {
    stage open {
        i64(t.pt + t.limit) -> t.out
    }
}
`+start)
		},
		Entry(
			"a struct value",
			"a_run := fill(tank{pt = a_pt, out = a_out, limit = 300})\ntrig => a_run",
		),
		Entry("a struct variable", "a_run := fill(tank_a)\ntrig => a_run"),
		Entry("a struct variable by name", "a_run := fill(t = tank_a)\ntrig => a_run"),
		Entry("a struct variable in a flow", "trig => fill(tank_a)"),
	)

	It("Should give the nodes of a stage with one parameter for each field", func(
		ctx SpecContext,
	) {
		sameNodes(ctx, `
stage hold(pt chan f32, out chan i64, limit f32) {
    i64(pt + limit) -> out
}

trig => hold(a_pt, a_out, 300)
`, `
tank_a := tank{pt = a_pt, out = a_out, limit = 300}

stage hold(t tank) {
    i64(t.pt + t.limit) -> t.out
}

trig => hold(tank_a)
`)
	})

	DescribeTable(
		"Should give the nodes of a function in a flow with one parameter for each field",
		func(ctx SpecContext, call string) {
			sameNodes(ctx, `
func level(pt chan f32, limit f32) f32 {
    return pt + limit
}

trig -> level(a_pt, 300) -> a_level
`, `
tank_a := tank{pt = a_pt, out = a_out, limit = 300}

func level(t tank) f32 {
    return t.pt + t.limit
}

trig -> `+call+` -> a_level
`)
		},
		Entry("a struct variable", "level(tank_a)"),
		Entry("a struct variable by name", "level(t = tank_a)"),
		Entry("a struct value", "level(tank{pt = a_pt, out = a_out, limit = 300})"),
	)

	DescribeTable(
		"Should give the nodes of a function in a stage with one parameter for each field",
		func(ctx SpecContext, body string) {
			sameNodes(ctx, `
func report(pt chan f32, out chan i64, limit f32) {
    out = i64(pt + limit)
}

sequence fill(pt chan f32, out chan i64, limit f32) {
    stage open {
        report(pt, out, limit)
    }
}

a_run := fill(a_pt, a_out, 300)

trig => a_run
`, `
tank_a := tank{pt = a_pt, out = a_out, limit = 300}

func report(t tank) {
    t.out = i64(t.pt + t.limit)
}
`+body)
		},
		Entry("a struct that the stage passes on", `
sequence fill(t tank) {
    stage open {
        report(t)
    }
}

a_run := fill(tank_a)

trig => a_run
`),
		Entry("a struct variable", `
sequence fill() {
    stage open {
        report(tank_a)
    }
}

trig => fill()
`),
		Entry("a struct variable in parentheses", `
sequence fill() {
    stage open {
        report((tank_a))
    }
}

trig => fill()
`),
		Entry("a struct value", `
sequence fill() {
    stage open {
        report(tank{pt = a_pt, out = a_out, limit = 300})
    }
}

trig => fill()
`),
	)

	DescribeTable("Should reject a struct variable as the argument of a sequence",
		func(ctx SpecContext, source, want string) {
			parsed := MustSucceed(text.Parse(text.Text{Raw: tank + `
sequence fill(t tank) {
    stage open {
        i64(t.pt + t.limit) -> t.out
    }
}
` + source}))
			_, diagnostics := text.Analyze(ctx, parsed, NewRoot(nil, channels...))
			Expect(diagnostics.Errors()).To(HaveLen(1), diagnostics.String())
			Expect(diagnostics.Errors()[0].Message).To(ContainSubstring(want))
		},
		Entry("a value field that reads a channel", `
stage hold() {
    t := tank{pt = a_pt, out = a_out, limit = a_level * 2}
    fill(t)
}

trig => hold()
`, "argument for parameter 't.limit' of sequence 'fill' cannot read a channel"),
		Entry("a channel field that gets another channel", `
sequence main() {
    t := tank{pt = a_pt, out = a_out, limit = 1}
    stage first {
        fill(t)
        a_pt > 1 => next
    }
    stage second {
        t.out = b_out
    }
}

trig => main()
`, "argument for parameter 't.out' of sequence 'fill' is not fixed at compile time"),
	)
})
