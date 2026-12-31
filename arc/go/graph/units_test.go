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
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc"
	"github.com/synnaxlabs/arc/analyzer/units"
	"github.com/synnaxlabs/arc/graph"
	"github.com/synnaxlabs/arc/symbol"
	. "github.com/synnaxlabs/arc/symbol/testutil"
	"github.com/synnaxlabs/arc/types"
)

var _ = Describe("Units of channels", func() {
	channelIn := func(name, unit string, id int) symbol.Symbol {
		return symbol.Symbol{
			Name: name,
			Kind: symbol.KindChannel,
			Type: types.Chan(units.In(types.F64(), unit)),
			ID:   id,
		}
	}
	compile := func(ctx SpecContext, g graph.Graph) error {
		_, err := arc.CompileGraph(ctx, g, NewRoot(StaticResolver{
			channelIn("p_psi", "psi", 1),
			channelIn("p_bar", "bar", 2),
			channelIn("temp", "°C", 3),
			channelIn("out", "", 4),
			channelIn("out_psi", "psi", 5),
			{
				Name: "above",
				Kind: symbol.KindChannel,
				Type: types.Chan(types.Bool()),
				ID:   6,
			},
		}))
		return err
	}
	read := func(key string, ch int) nodeSpec {
		return nodeSpec{key: key, typ: "on", cfg: map[string]any{"channel": ch}}
	}
	write := func(key string, ch int) nodeSpec {
		return nodeSpec{key: key, typ: "write", cfg: map[string]any{"channel": ch}}
	}
	through := func(from int, typ string, cfg map[string]any, to int) graph.Graph {
		return flow(
			[]graph.Edge{
				edge("a", "output", "b", "input"),
				edge("b", "output", "c", "input"),
			},
			read("a", from), nodeSpec{key: "b", typ: typ, cfg: cfg}, write("c", to),
		)
	}
	compare := func(lhs, rhs int) graph.Graph {
		return flow(
			[]graph.Edge{
				edge("a", "output", "c", "a"),
				edge("b", "output", "c", "b"),
				edge("c", "output", "d", "input"),
			},
			read(
				"a",
				lhs,
			),
			read("b", rhs),
			nodeSpec{key: "c", typ: "gt"},
			write("d", 6),
		)
	}
	direct := func(from, to int) graph.Graph {
		return flow(
			[]graph.Edge{
				edge("a", "output", "b", "input"),
			},
			read("a", from),
			write("b", to),
		)
	}

	DescribeTable(
		"Should compile",
		func(ctx SpecContext, g graph.Graph) { Expect(compile(ctx, g)).To(Succeed()) },
		Entry("a comparison with a number", flow(
			[]graph.Edge{
				edge("a", "output", "b", "a"), edge("b", "output", "c", "input"),
			},
			read("a", 1),
			nodeSpec{key: "b", typ: "gt", cfg: map[string]any{"b": 50.0}},
			write("c", 6),
		)),
		Entry("a comparison with a constant", flow(
			[]graph.Edge{
				edge("a", "output", "c", "a"),
				edge("b", "output", "c", "b"),
				edge("c", "output", "d", "input"),
			},
			read("a", 1),
			nodeSpec{key: "b", typ: "constant", cfg: map[string]any{"value": 50.0}},
			nodeSpec{key: "c", typ: "gt"},
			write("d", 6),
		)),
		Entry("a comparison in one unit", compare(1, 5)),
		Entry("a comparison with a channel with no unit", compare(1, 4)),
		Entry("a write in the same unit", direct(1, 5)),
		Entry("a write to a channel with no unit", direct(1, 4)),
		Entry("a write from a channel with no unit", direct(4, 5)),
		Entry("an average in the same unit", through(1, "math.avg", nil, 5)),
		Entry(
			"an average of a unit that Arc cannot convert",
			through(3, "math.avg", nil, 4),
		),
	)

	DescribeTable("Should refuse",
		func(ctx SpecContext, g graph.Graph, message string) {
			Expect(compile(ctx, g)).To(MatchError(ContainSubstring(message)))
		},
		Entry("a comparison in two units", compare(1, 2),
			"f64 bar is not compatible with f64 psi in edge from "+
				"'on' output 'output' to 'gt' input 'b'"),
		Entry("a write in another unit", direct(1, 2),
			"f64 psi is not compatible with f64 bar in edge from "+
				"'on' output 'output' to 'write' input 'input'"),
		Entry("a write in a unit of another kind", direct(3, 5),
			"f64 °C is not compatible with f64 psi in edge from "+
				"'on' output 'output' to 'write' input 'input'"),
	)
})
