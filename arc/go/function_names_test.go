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
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/stl"
	"github.com/synnaxlabs/arc/stl/channels"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/telem"
)

// runtimeNameEntries returns an entry for each name that a runtime uses and that a
// program can declare.
func runtimeNameEntries() []TableEntry {
	names := []string{
		"variable", "stateful_variable", "memory", "set", "create", "end",
	}
	for _, sym := range stl.NewSymbols() {
		switch sym.Name {
		case "and", "or", "not", "select", "len":
			// No declaration can take a keyword or the name of a built-in function.
		default:
			if sym.Kind == symbol.KindFunction {
				names = append(names, sym.Name)
			}
		}
	}
	entries := make([]TableEntry, len(names))
	for i, name := range names {
		entries[i] = Entry(name, name)
	}
	return entries
}

var _ = Describe("Declarations with a name that the runtimes use", func() {
	resolver := channelSymbols(map[string]channelDef{
		"x": {types.F64(), 100},
		"a": {types.F64(), 200},
		"b": {types.F64(), 201},
		"c": {types.F64(), 202},
	})
	// run sends 3 to x and returns the values written to a, b, and c.
	run := func(ctx SpecContext, source, name string) [][]float64 {
		GinkgoHelper()
		h := newRuntimeHarness(ctx, strings.ReplaceAll(source, "NAME", name), resolver,
			channels.Digest{Key: 200, DataType: telem.Float64T},
			channels.Digest{Key: 201, DataType: telem.Float64T},
			channels.Digest{Key: 202, DataType: telem.Float64T},
		)
		defer h.Close(ctx)
		h.Step(ctx, 100, telem.NewSeriesV(3.0))
		out, _ := h.Flush()
		return [][]float64{
			readAll[float64](out, 200),
			readAll[float64](out, 201),
			readAll[float64](out, 202),
		}
	}

	DescribeTable("Should run a function in a flow, in a function, and by built-ins",
		func(ctx SpecContext, name string) {
			Expect(run(ctx, `
			func NAME() {v f64} f64 {
				return v * 2
			}
			func outer() {v f64} f64 {
				return NAME(v) + 1
			}
			sequence main() {
				n f64 := 0.0
				total f64 $= 0.0
				stage s {
					5.0 -> n
					2.0 -> total
					n + total + 2.0 -> c
				}
			}
			x -> NAME() -> a
			x -> outer() -> b
			x => main()
			`, name)).To(HaveExactElements(
				Equal([]float64{6}),
				Equal([]float64{7}),
				ContainElement(9.0),
			))
		},
		runtimeNameEntries(),
	)

	DescribeTable("Should run a function with the name of a generated function",
		func(ctx SpecContext, name string) {
			Expect(run(ctx, `
			func NAME() {v f64} f64 {
				return v * 2
			}
			x -> NAME() -> a
			x + 1.0 -> b
			x * 3.0 -> c
			`, name)).To(Equal([][]float64{{6}, {4}, {9}}))
		},
		Entry("expression_0", "expression_0"),
		Entry("expression_1", "expression_1"),
		Entry("expression_2", "expression_2"),
		Entry("constant_0", "constant_0"),
	)

	DescribeTable("Should run a stage",
		func(ctx SpecContext, name string) {
			Expect(run(ctx, `
			stage NAME() {
				7.0 -> a
				x + 1.0 -> b
			}
			x => NAME()
			`, name)[0]).To(Equal([]float64{7}))
		},
		runtimeNameEntries(),
	)

	DescribeTable("Should run a sequence with a stage of the name in it",
		func(ctx SpecContext, name string) {
			Expect(run(ctx, `
			sequence NAME() {
				stage first {
					7.0 -> a
					true => next
				}
				stage last {
					8.0 -> b
				}
			}
			sequence main() {
				stage NAME_step {
					true => next
				}
				9.0 -> c
			}
			x => NAME()
			x => main()
			`, name)).To(Equal([][]float64{{7}, {8}, {9}}))
		},
		runtimeNameEntries(),
	)

	DescribeTable("Should run a program with a struct",
		func(ctx SpecContext, name string) {
			Expect(run(ctx, `
			struct NAME {
				gain f64
			}
			func scale(s NAME) {v f64} f64 {
				return v * s.gain
			}
			x -> scale(NAME{gain = 2.0}) -> a
			`, name)[0]).To(Equal([]float64{6}))
		},
		runtimeNameEntries(),
	)
})
