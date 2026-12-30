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
	"encoding/json/v2"
	"os"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/arc"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/telem"
)

// flowSeriesPath is the file with the programs of these specs. A C++ spec runs the same
// programs, so that both runtimes give the same results.
const flowSeriesPath = "../testdata/flow_series.json"

type flowSeriesProgram struct {
	Name   string   `json:"name"`
	Source []string `json:"source"`
	// Inputs holds the samples that each step sends to x.
	Inputs [][]float64 `json:"inputs"`
	// Expected holds the samples that each step writes to out.
	Expected [][]string `json:"expected"`
}

type flowSeriesPrograms struct {
	Prelude  []string            `json:"prelude"`
	Programs []flowSeriesProgram `json:"programs"`
}

var _ = Describe("Series in a flow", func() {
	// The tree needs the programs before a spec runs, so an assertion cannot check
	// the read.
	var data flowSeriesPrograms
	file, readErr := os.ReadFile(flowSeriesPath)
	if readErr == nil {
		readErr = json.Unmarshal(file, &data)
	}
	names := strings.NewReplacer("%x%", "x", "%out%", "out")
	prelude := strings.Join(data.Prelude, "\n") + "\n"

	It("Should read the programs", func() {
		Expect(readErr).ToNot(HaveOccurred())
		Expect(data.Programs).ToNot(BeEmpty())
	})

	DescribeTableSubtree(
		"Program",
		func(program flowSeriesProgram) {
			It("Should give each reader whole series", func(ctx SpecContext) {
				h := newFlowHarness(
					ctx,
					prelude+names.Replace(strings.Join(program.Source, "\n")),
					telem.Float64T,
					telem.StringT,
				)
				defer h.Close(ctx)
				Expect(program.Inputs).To(HaveLen(len(program.Expected)))
				for i, input := range program.Inputs {
					h.Step(ctx, 100, telem.NewSeriesV(input...))
					written := []string{}
					if fr, ok := h.Flush(); ok {
						written = append(written, readAll[string](fr, 200)...)
					}
					Expect(written).To(Equal(program.Expected[i]), "step %d", i)
				}
			})
		},
		lo.Map(data.Programs, func(p flowSeriesProgram, _ int) TableEntry {
			return Entry(p.Name, p)
		}),
	)

	DescribeTable(
		"Should refuse a flow that cannot use a series",
		func(ctx SpecContext, source, message string) {
			root := moduleRoot(nil, channelSymbols(map[string]channelDef{
				"x":   {types.F64(), 100},
				"out": {types.F64(), 200},
			}))
			Expect(arc.CompileText(ctx, arc.Text{Raw: `
				import math
				import stable
				func scale() {v f64} f64 { return v * 2.0 }
				` + prelude + source}, root)).
				Error().To(MatchError(ContainSubstring(message)))
		},
		Entry("a function that takes one item", `x -> pair() -> scale() -> out`,
			"upstream value type series f64 does not match func 'scale' trigger "+
				"parameter 'v' type f64\n  note: the function gets the whole series"),
		Entry("a scalar for a function that takes a series", `x -> show()`,
			"upstream value type f64 does not match func 'show' trigger parameter "+
				"'s' type series f64\n  note: the edge gives one value at a time"),
		Entry("a generic function", `x -> pair() -> math.avg() -> out`,
			"upstream value type series f64 does not match func 'math.avg'"),
		Entry("a generic function that holds values",
			`x -> pair() -> stable.for(1s) -> out`,
			"upstream value type series f64 does not match func 'stable.for'"),
		Entry("select", `x -> pair() -> select() -> {true: scale()}`,
			"upstream value type series f64 does not match func 'select'"),
		Entry("another element type", `
			func ints() {s series i32} i32 { return s[0] }
			x -> pair() -> ints()`,
			"upstream value type series f64 does not match func 'ints'"),
		Entry("another unit", `
			func ms() {v f64} series f64 ms { return [1ms] }
			func secs() {s series f64 s} i64 { return len(s) }
			x -> ms() -> secs()`,
			"upstream value type series f64 ms does not match func 'secs'"),
		Entry("a condition of a function", `x -> pair() => show()`,
			"a series f64 cannot be a condition"),
		Entry("a condition of a stage", `
			stage main() { x -> out }
			x -> pair() => main()`, "a series f64 cannot be a condition"),
		Entry("a condition of next", `
			sequence main() {
				stage a { x * [1.0] => next }
				x -> out
			}
			x > 0.0 => main()`, "a series f64 cannot be a condition"),
		Entry("a condition in a routing table", `
			func routed() {v f64} (o series f64) { o = [v] }
			stage main() { x -> out }
			x -> routed() -> {o: main()}`, "a series f64 cannot be a condition"),
		Entry("a channel of another element type", `
			func names() {v f64} series str { return ["a"] }
			x -> names() -> out`,
			"func names output type series str does not match channel out value "+
				"type f64"),
		Entry("a channel of another number type", `
			func small() {v f64} series f32 { return [f32(v)] }
			x -> small() -> out`,
			"func small output type series f32 does not match channel out value "+
				"type f64"),
		Entry("a variable", `
			sequence main() {
				held f64 := 0.0
				x -> pair() -> held
			}
			x > 0.0 => main()`,
			"func pair output type series f64 does not match channel held"),
		Entry("a variable with no type", `
			sequence main() {
				held := 0.0
				x -> pair() -> held
			}
			x > 0.0 => main()`,
			"func pair output type series f64 does not match channel held"),
		Entry("the end of a step", `
			sequence main() {
				x -> pair()
				x -> out
			}
			x > 0.0 => main()`, "a step cannot end with a series f64"),
		Entry("a step that is only a call", `
			func gen() series f64 { return [1.0] }
			sequence main() {
				gen()
				x -> out
			}
			x > 0.0 => main()`, "a step cannot end with a series f64"),
	)

	It("Should write the numbers of a series to a channel", func(ctx SpecContext) {
		h := newFlowHarness(
			ctx, prelude+`x -> pair() -> out`, telem.Float64T, telem.Float64T,
		)
		defer h.Close(ctx)
		h.Step(ctx, 100, telem.NewSeriesV(1.0, 2.0))
		fr, changed := h.Flush()
		Expect(changed).To(BeTrue())
		Expect(readAll[float64](fr, 200)).To(Equal([]float64{1, 1.5, 2, 2.5}))
	})

	It("Should run a flow that ends with a series", func(ctx SpecContext) {
		h := newFlowHarness(ctx, prelude+`x -> pair()`, telem.Float64T, telem.Float64T)
		defer h.Close(ctx)
		h.Step(ctx, 100, telem.NewSeriesV(1.0))
		_, changed := h.Flush()
		Expect(changed).To(BeFalse())
	})
})
