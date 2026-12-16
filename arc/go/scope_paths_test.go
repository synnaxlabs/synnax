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
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/stl/channels"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/telem"
)

var _ = Describe("Scope paths", func() {
	const source = `
	sequence main() {
	    stage first {
	        go_cmd == 1 => next
	    }
	    stage second {
	        go_cmd == 2 => next
	    }
	    1 -> out
	}
	start_cmd => main()`

	var (
		h       *runtimeHarness
		reports [][][]string
	)

	BeforeEach(func(ctx SpecContext) {
		h = newRuntimeHarness(ctx, source, channelSymbols(map[string]channelDef{
			"start_cmd": {types.U8(), 100},
			"go_cmd":    {types.U8(), 101},
			"out":       {types.U8(), 102},
		}),
			channels.Digest{Key: 100, DataType: telem.Uint8T},
			channels.Digest{Key: 101, DataType: telem.Uint8T},
			channels.Digest{Key: 102, DataType: telem.Uint8T},
		)
		reports = nil
		h.scheduler.SetScopeHandler(func(_ context.Context, paths [][]string) {
			reports = append(reports, paths)
		})
		DeferCleanup(h.Close)
	})

	tick := func(ctx SpecContext) {
		h.Tick(ctx, telem.Millisecond)
		h.channelState.ClearReads()
	}

	push := func(ctx SpecContext, key uint32, v uint8) {
		h.Ingest(key, telem.NewSeriesV(v))
		tick(ctx)
	}

	It(
		"Should report no paths on the first cycle of an idle program",
		func(ctx SpecContext) {
			tick(ctx)
			Expect(reports).To(Equal([][][]string{nil}))
		},
	)

	It(
		"Should report each start, stage change, and end of a sequence",
		func(ctx SpecContext) {
			tick(ctx)
			push(ctx, 100, 1)
			push(ctx, 101, 1)
			push(ctx, 101, 2)
			Expect(reports).To(Equal([][][]string{
				nil,
				{{"main", "first"}},
				{{"main", "second"}},
				nil,
			}))
		},
	)

	It("Should not report a cycle that changes no path", func(ctx SpecContext) {
		tick(ctx)
		push(ctx, 100, 1)
		for range 5 {
			tick(ctx)
		}
		push(ctx, 101, 0)
		push(ctx, 100, 1)
		Expect(reports).To(HaveLen(2))
	})

	It("Should not report a program with no top-level scope", func(ctx SpecContext) {
		flow := newRuntimeHarness(ctx, "start_cmd -> out", channelSymbols(
			map[string]channelDef{
				"start_cmd": {types.U8(), 100},
				"out":       {types.U8(), 102},
			},
		),
			channels.Digest{Key: 100, DataType: telem.Uint8T},
			channels.Digest{Key: 102, DataType: telem.Uint8T},
		)
		DeferCleanup(flow.Close)
		called := false
		flow.scheduler.SetScopeHandler(func(context.Context, [][]string) {
			called = true
		})
		flow.Tick(ctx, telem.Millisecond)
		Expect(called).To(BeFalse())
	})

	// write is a value that a spec writes to the channel a, b, or go.
	type write struct {
		key   uint32
		value uint8
	}
	const a, b, g uint32 = 100, 101, 102

	DescribeTable(
		"Should report the label of each copy",
		func(ctx SpecContext, source string, writes []write, expected [][][]string) {
			copies := newRuntimeHarness(ctx, source, channelSymbols(
				map[string]channelDef{
					"a":  {types.U8(), int(a)},
					"b":  {types.U8(), int(b)},
					"go": {types.U8(), int(g)},
				},
			),
				channels.Digest{Key: a, DataType: telem.Uint8T},
				channels.Digest{Key: b, DataType: telem.Uint8T},
				channels.Digest{Key: g, DataType: telem.Uint8T},
			)
			DeferCleanup(copies.Close)
			var got [][][]string
			copies.scheduler.SetScopeHandler(func(_ context.Context, p [][]string) {
				got = append(got, p)
			})
			for _, w := range writes {
				copies.Ingest(w.key, telem.NewSeriesV(w.value))
				copies.Tick(ctx, telem.Millisecond)
				copies.channelState.ClearReads()
			}
			Expect(got).To(Equal(expected))
		},
		Entry("one line with no number", `sequence main() {
    stage first {
        go == 1 => next
    }
    stage second {
        go == 2 => next
    }
}
a == 1 => main()`,
			[]write{{a, 1}, {g, 1}},
			[][][]string{{{"main", "first"}}, {{"main", "second"}}},
		),
		Entry("two lines with the line of each", `sequence main() {
    stage first {
        go == 1 => next
    }
    stage second {
        go == 2 => next
    }
}
a == 1 => main()
b == 1 => main()`,
			[]write{{a, 1}, {b, 1}, {g, 1}},
			[][][]string{
				{{"main[9]", "first"}},
				{{"main[9]", "first"}, {"main[10]", "first"}},
				{{"main[9]", "second"}, {"main[10]", "second"}},
			},
		),
		Entry("one variable with no name", `sequence main() {
    stage first {
        go == 1 => next
    }
    stage second {
        go == 2 => next
    }
}
x := main()
a == 1 => x`,
			[]write{{a, 1}, {g, 1}},
			[][][]string{{{"main", "first"}}, {{"main", "second"}}},
		),
		Entry("a variable that declares its sequence with the name of the variable",
			`main := sequence {
    stage first {
        go == 1 => next
    }
    stage second {
        go == 2 => next
    }
}
a == 1 => main`,
			[]write{{a, 1}, {g, 1}},
			[][][]string{{{"main", "first"}}, {{"main", "second"}}},
		),
		Entry("two variables that declare a stage with the name of each",
			`x := stage {
    go == 1 => next
}
y := stage {
    go == 2 => next
}
a == 1 => x
b == 1 => y`,
			[]write{{a, 1}, {b, 1}},
			[][][]string{{{"x"}}, {{"x"}, {"y"}}},
		),
		Entry("a line that starts at a stage", `sequence main() {
    stage first {
        go == 1 => next
    }
    stage second {
        go == 2 => next
    }
}
a == 1 => main().second`,
			[]write{{a, 1}},
			[][][]string{{{"main", "second"}}},
		),
		Entry("two variables with the name of each", `sequence main() {
    stage first {
        go == 1 => next
    }
    stage second {
        go == 2 => next
    }
}
x := main()
y := main()
a == 1 => x
b == 1 => y`,
			[]write{{a, 1}, {b, 1}, {g, 1}},
			[][][]string{
				{{"main[x]", "first"}},
				{{"main[x]", "first"}, {"main[y]", "first"}},
				{{"main[x]", "second"}, {"main[y]", "second"}},
			},
		),
		Entry("a variable with its name and a line with its line", `sequence main() {
    stage first {
        go == 1 => next
    }
    stage second {
        go == 2 => next
    }
}
x := main()
a == 1 => x
b == 1 => main()`,
			[]write{{a, 1}, {b, 1}, {g, 1}},
			[][][]string{
				{{"main[x]", "first"}},
				{{"main[x]", "first"}, {"main[11]", "first"}},
				{{"main[x]", "second"}, {"main[11]", "second"}},
			},
		),
		Entry("a variable that starts at a stage", `sequence main() {
    stage first {
        go == 1 => next
    }
    stage second {
        go == 2 => next
    }
}
x := main()
a == 1 => x.second
b == 1 => x.first`,
			[]write{{a, 1}, {b, 1}, {g, 1}},
			[][][]string{
				{{"main", "second"}},
				{{"main", "first"}},
				{{"main", "second"}},
			},
		),
		Entry("a variable that a stage declares, under the stage", `sequence main() {
    stage first {
        go == 1 => next
    }
    stage second {
        go == 2 => next
    }
}
stage arm() {
    x := main()
    b == 1 => x
}
a == 1 => arm()`,
			[]write{{a, 1}, {b, 1}, {g, 1}},
			[][][]string{
				{{"arm"}},
				{{"arm", "main", "first"}},
				{{"arm", "main", "second"}},
			},
		),
		Entry("two variables of one body in a stage with the name of each",
			`sequence main() {
    stage first {
        go == 1 => next
    }
    stage second {
        go == 2 => next
    }
}
stage arm() {
    x := main()
    y := main()
    b == 1 => x
    b == 2 => y
}
a == 1 => arm()`,
			[]write{{a, 1}, {b, 1}, {b, 2}},
			[][][]string{
				{{"arm"}},
				{{"arm", "main[x]", "first"}},
				{{"arm", "main[x]", "first"}, {"arm", "main[y]", "first"}},
			},
		),
		Entry("a variable that a sequence declares, as a step", `sequence main() {
    stage first {
        go == 1 => next
    }
    stage second {
        go == 2 => next
    }
}
sequence holder() {
    x := main()
    stage idle {
        b == 1 => x
    }
    x
}
a == 1 => holder()`,
			[]write{{a, 1}, {b, 1}, {g, 1}},
			[][][]string{
				{{"holder", "idle"}},
				{{"holder", "main", "first"}},
				{{"holder", "main", "second"}},
			},
		),
		Entry("a variable that a stage declares, next to a top-level variable",
			`sequence main() {
    stage first {
        go == 1 => next
    }
    stage second {
        go == 2 => next
    }
}
y := main()
stage arm() {
    x := main()
    b == 1 => x
}
a == 1 => arm()
a == 1 => y`,
			[]write{{a, 1}, {b, 1}, {g, 1}},
			[][][]string{
				{{"main", "first"}, {"arm"}},
				{{"main", "first"}, {"arm", "main", "first"}},
				{{"main", "second"}, {"arm", "main", "second"}},
			},
		),
		Entry("a variable in each of two copies of a stage with the line of each",
			`sequence main() {
    stage first {
        go == 1 => next
    }
    stage second {
        go == 2 => next
    }
}
stage arm(t chan u8) {
    x := main()
    t == 1 => x
}
a == 1 => arm(b)
a == 1 => arm(go)`,
			[]write{{a, 1}, {b, 1}, {g, 1}},
			[][][]string{
				{{"arm[13]"}, {"arm[14]"}},
				{{"arm[13]", "main", "first"}, {"arm[14]"}},
				{{"arm[13]", "main", "second"}, {"arm[14]", "main", "first"}},
			},
		),
		Entry("a variable in each of two copies of a stage with the variable of each",
			`sequence main() {
    stage first {
        go == 1 => next
    }
    stage second {
        go == 2 => next
    }
}
stage arm(t chan u8) {
    x := main()
    t == 1 => x
}
y := arm(b)
z := arm(go)
a == 1 => y
a == 1 => z`,
			[]write{{a, 1}, {b, 1}, {g, 1}},
			[][][]string{
				{{"arm[y]"}, {"arm[z]"}},
				{{"arm[y]", "main", "first"}, {"arm[z]"}},
				{{"arm[y]", "main", "second"}, {"arm[z]", "main", "first"}},
			},
		),
		Entry("a variable of one name in each of two stages, under its stage",
			`sequence main() {
    stage first {
        go == 1 => next
    }
    stage second {
        go == 2 => next
    }
}
stage arm() {
    x := main()
    b == 1 => x
}
stage disarm() {
    x := main()
    b == 1 => x
}
a == 1 => arm()
a == 1 => disarm()`,
			[]write{{a, 1}, {b, 1}},
			[][][]string{
				{{"arm"}, {"disarm"}},
				{{"arm", "main", "first"}, {"disarm", "main", "first"}},
			},
		),
		Entry(
			"a variable of one name in each of two stages of a sequence, under its stage",
			`sequence main() {
    stage first {
        go == 1 => next
    }
    stage second {
        go == 2 => next
    }
}
sequence holder() {
    stage one {
        x := main()
        b == 1 => x
        b == 2 => next
    }
    stage two {
        x := main()
        b == 3 => x
    }
}
a == 1 => holder()`,
			[]write{{a, 1}, {b, 2}, {b, 3}},
			[][][]string{
				{{"holder", "one"}},
				{{"holder", "two"}},
				{{"holder", "two", "main", "first"}},
			},
		),
		Entry("a variable that a call passes", `sequence main() {
    stage first {
        go == 1 => next
    }
    stage second {
        go == 2 => next
    }
}
y := main()
stage monitor(hf sequence) {
    b == 1 => hf
}
a == 1 => monitor(y)`,
			[]write{{a, 1}, {b, 1}, {g, 1}},
			[][][]string{
				{{"monitor"}},
				{{"monitor"}, {"main", "first"}},
				{{"monitor"}, {"main", "second"}},
			},
		),
		Entry("a copy as a step", `stage watch() {
    go == 1 => next
}
sequence main() {
    watch()
    stage last {
        go == 2 => next
    }
}
a == 1 => main()`,
			[]write{{a, 1}, {g, 1}},
			[][][]string{{{"main", "watch"}}, {{"main", "last"}}},
		),
		Entry(
			"a step of a body that a variable also names, with its line",
			`stage vent() {
}
sequence main() {
    abort := vent()
    stage hold {
        b == 1 => abort
        go == 1 => next
    }
    vent()
}
a == 1 => main()`,
			[]write{{a, 1}, {g, 1}},
			[][][]string{{{"main", "hold"}}, {{"main", "vent[9]"}}},
		),
		Entry("a variable of a body that is also a step, with its name", `stage vent() {
}
sequence main() {
    abort := vent()
    stage hold {
        b == 1 => abort
        go == 1 => next
    }
    vent()
}
a == 1 => main()`,
			[]write{{a, 1}, {b, 1}},
			[][][]string{{{"main", "hold"}}, {{"main", "vent[abort]"}}},
		),
		Entry("two calls of one body as steps, with the line of each",
			`sequence fill(n u8) {
    stage open {
        go == n => next
    }
}
sequence main() {
    fill(1)
    fill(2)
}
a == 1 => main()`,
			[]write{{a, 1}, {g, 1}},
			[][][]string{{{"main", "fill[7]", "open"}}, {{"main", "fill[8]", "open"}}},
		),
		Entry("two variables of one body as steps, with the name of each",
			`sequence fill(n u8) {
    stage open {
        go == n => next
    }
}
sequence main() {
    x := fill(1)
    y := fill(2)
    x
    y
}
a == 1 => main()`,
			[]write{{a, 1}, {g, 1}},
			[][][]string{{{"main", "fill[x]", "open"}}, {{"main", "fill[y]", "open"}}},
		),
		Entry("a name alone on a line as a step", `stage watch() {
    go == 1 => next
}
sequence main() {
    watch()
    stage last {
        go == 2 => next
    }
}
a == 1 => main()`,
			[]write{{a, 1}, {g, 1}},
			[][][]string{{{"main", "watch"}}, {{"main", "last"}}},
		),
		Entry("a variable at its place as a step", `sequence main() {
    stage first {
        go == 1 => next
    }
    stage second {
        go == 2 => next
    }
}
sequence holder() {
    x := main()
    stage idle {
        b == 1 => next
    }
    x
}
a == 1 => holder()`,
			[]write{{a, 1}, {b, 1}, {g, 1}},
			[][][]string{
				{{"holder", "idle"}},
				{{"holder", "main", "first"}},
				{{"holder", "main", "second"}},
			},
		),
		Entry("what a parameter names at its place as a step", `sequence main() {
    stage first {
        go == 1 => next
    }
    stage second {
        go == 2 => next
    }
}
sequence holder(last sequence) {
    stage idle {
        b == 1 => next
    }
    last
}
x := main()
a == 1 => holder(x)`,
			[]write{{a, 1}, {b, 1}, {g, 1}},
			[][][]string{
				{{"holder", "idle"}},
				{{"holder", "main", "first"}},
				{{"holder", "main", "second"}},
			},
		),
	)

	DescribeTable(
		"Should report the label of a copy that a module declares",
		func(ctx SpecContext, source string, writes []write, expected [][][]string) {
			copies := newModuleRuntimeHarness(
				ctx,
				"import lib\n"+source,
				map[string]string{"lib": `
export sequence fill() {
    stage first {
        go == 1 => next
    }
    stage second {
        go == 2 => next
    }
}
export x := fill()
`},
				channelSymbols(map[string]channelDef{
					"a":  {types.U8(), int(a)},
					"b":  {types.U8(), int(b)},
					"go": {types.U8(), int(g)},
				}),
				channels.Digest{Key: a, DataType: telem.Uint8T},
				channels.Digest{Key: b, DataType: telem.Uint8T},
				channels.Digest{Key: g, DataType: telem.Uint8T},
			)
			DeferCleanup(copies.Close)
			var got [][][]string
			copies.scheduler.SetScopeHandler(func(_ context.Context, p [][]string) {
				got = append(got, p)
			})
			for _, w := range writes {
				copies.Ingest(w.key, telem.NewSeriesV(w.value))
				copies.Tick(ctx, telem.Millisecond)
				copies.channelState.ClearReads()
			}
			Expect(got).To(Equal(expected))
		},
		Entry("with no name when it is the only copy", "a == 1 => lib.x",
			[]write{{a, 1}, {g, 1}},
			[][][]string{{{"lib.fill", "first"}}, {{"lib.fill", "second"}}},
		),
		Entry("with the name of the module and the variable", `y := lib.fill()
a == 1 => lib.x
b == 1 => y`,
			[]write{{a, 1}, {b, 1}},
			[][][]string{
				{{"lib.fill[lib.x]", "first"}},
				{{"lib.fill[y]", "first"}, {"lib.fill[lib.x]", "first"}},
			},
		),
		Entry(
			"after a start at a stage, next to a line with its line",
			`a == 1 => lib.x.second
b == 1 => lib.fill()`,
			[]write{{a, 1}, {b, 1}},
			[][][]string{
				{{"lib.fill[lib.x]", "second"}},
				{{"lib.fill[3]", "first"}, {"lib.fill[lib.x]", "second"}},
			},
		),
	)
})
