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
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc"
	"github.com/synnaxlabs/arc/stl/channels"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/telem"
)

var _ = Describe("Struct variables below the top level", func() {
	// A key above the count of local symbols is never the ID of a variable.
	const (
		trig uint32 = 1048577
		aPt  uint32 = 1048578
		aOut uint32 = 1048579
		bPt  uint32 = 1048580
		bOut uint32 = 1048581
	)
	resolver := channelSymbols(map[string]channelDef{
		"trig":  {types.U8(), int(trig)},
		"a_pt":  {types.F32(), int(aPt)},
		"a_out": {types.I64(), int(aOut)},
		"b_pt":  {types.F32(), int(bPt)},
		"b_out": {types.I64(), int(bOut)},
	})
	digests := []channels.Digest{
		{Key: trig, DataType: telem.Uint8T},
		{Key: aPt, DataType: telem.Float32T},
		{Key: aOut, DataType: telem.Int64T},
		{Key: bPt, DataType: telem.Float32T},
		{Key: bOut, DataType: telem.Int64T},
	}
	const program = `
struct tank {
    pt    chan f32,
    out   chan i64,
    limit f32,
}

func report(t tank) {
    t.out = i64(t.pt + t.limit)
}

sequence fill(t tank) {
    stage open {
        i64(t.pt + t.limit) -> t.out
    }
}
`
	// run triggers the program with a pressure of 5 and 7 and returns what it wrote.
	run := func(ctx SpecContext, source string) telem.Frame[uint32] {
		GinkgoHelper()
		h := newRuntimeHarness(ctx, program+source, resolver, digests...)
		defer h.Close(ctx)
		h.Ingest(trig, telem.NewSeriesV[uint8](1))
		for i := range 4 {
			h.Ingest(aPt, telem.NewSeriesV[float32](5))
			h.Ingest(bPt, telem.NewSeriesV[float32](7))
			h.Tick(ctx, telem.TimeSpan(i+1)*telem.Millisecond)
			h.channelState.ClearReads()
		}
		out, _ := h.Flush()
		return out
	}

	DescribeTable("Should hold a struct",
		func(ctx SpecContext, source string, want int64) {
			Expect(lastI64(run(ctx, source), aOut)).To(Equal(want))
		},
		Entry("in a function", `
func f() {
    t := tank{pt = a_pt, out = a_out, limit = 300}
    t.out = i64(t.pt + t.limit)
}

trig -> f()
`, int64(305)),
		Entry("in a function that takes the channels", `
func f(pt chan f32, out chan i64) {
    unused := 1
    t := tank{pt = pt, out = out, limit = 300}
    t.out = i64(t.pt + t.limit)
}

trig -> f(pt=a_pt, out=a_out)
`, int64(305)),
		Entry("in a function that aliases a channel", `
func f() {
    pt := a_pt
    t := tank{pt = pt, out = a_out, limit = 300}
    t.out = i64(t.pt + t.limit)
}

trig -> f()
`, int64(305)),
		Entry("in a block of a function", `
func f() {
    before := 10
    if before > 1 {
        t := tank{pt = a_pt, out = a_out, limit = 300}
        after := 20
        t.out = i64(t.pt + t.limit) + i64(before) + i64(after)
    }
}

trig -> f()
`, int64(335)),
		Entry("in an else block of a function", `
func f() {
    if a_pt > 100 {
        a_out = 1
    } else {
        t := tank{pt = a_pt, out = a_out, limit = 300}
        t.out = i64(t.pt + t.limit)
    }
}

trig -> f()
`, int64(305)),
		Entry("in a loop", `
func f() {
    total := i64(0)
    for i := range(3) {
        t := tank{pt = a_pt, out = a_out, limit = 10}
        total = total + i64(t.pt + t.limit)
        t.out = total
    }
}

trig -> f()
`, int64(45)),
		Entry("in a sequence", `
sequence main() {
    t := tank{pt = a_pt, out = a_out, limit = 300}
    stage hold {
        i64(t.pt + t.limit) -> t.out
    }
}

trig => main()
`, int64(305)),
		Entry("in a nested sequence", `
sequence main() {
    sequence inner {
        t := tank{pt = a_pt, out = a_out, limit = 300}
        stage hold {
            i64(t.pt + t.limit) -> t.out
        }
    }
}

trig => main()
`, int64(305)),
		Entry("in a stage of a sequence", `
sequence main() {
    stage hold {
        t := tank{pt = a_pt, out = a_out, limit = 300}
        i64(t.pt + t.limit) -> t.out
    }
}

trig => main()
`, int64(305)),
		Entry("in a top-level stage", `
stage hold() {
    t := tank{pt = a_pt, out = a_out, limit = 300}
    i64(t.pt + t.limit) -> t.out
}

trig => hold()
`, int64(305)),
		Entry("in a stage in a flow", `
trig => stage {
    t := tank{pt = a_pt, out = a_out, limit = 300}
    i64(t.pt + t.limit) -> t.out
}
`, int64(305)),
	)

	DescribeTable("Should pass a struct variable",
		func(ctx SpecContext, source string) {
			Expect(lastI64(run(ctx, source), aOut)).To(Equal(int64(305)))
		},
		Entry("from a function to a function", `
func f() {
    t := tank{pt = a_pt, out = a_out, limit = 300}
    report(t)
}

trig -> f()
`),
		Entry("from a stage to a function", `
stage hold() {
    t := tank{pt = a_pt, out = a_out, limit = 300}
    report(t)
}

trig => hold()
`),
		Entry("from a stage to a function in an expression", `
func level(t tank) f32 {
    return t.pt + t.limit
}

stage hold() {
    t := tank{pt = a_pt, out = a_out, limit = 300}
    i64(level(t)) -> t.out
}

trig => hold()
`),
		Entry("from a stage to a sequence", `
stage hold() {
    t := tank{pt = a_pt, out = a_out, limit = 300}
    fill(t)
}

trig => hold()
`),
		Entry("from a sequence to a copy that it declares", `
sequence main() {
    t := tank{pt = a_pt, out = a_out, limit = 300}
    run_a := fill(t)
}

trig => main()
`),
		Entry("from a sequence to a stage", `
stage watch(t tank) {
    i64(t.pt + t.limit) -> t.out
}

sequence main() {
    t := tank{pt = a_pt, out = a_out, limit = 300}
    watch(t)
}

trig => main()
`),
	)

	DescribeTable("Should take the value of a field in a function",
		func(ctx SpecContext, value string) {
			Expect(lastI64(run(ctx, `
base f32 := 6

func six() f32 {
    return 6
}

func f(input f32) {
    x f32 := 6
    other := tank{pt = b_pt, out = b_out, limit = x}
    t := tank{pt = a_pt, out = a_out, limit = `+value+`}
    x = 100
    t.out = i64(t.pt + t.limit)
}

trig -> f(input=6)
`), aOut)).To(Equal(int64(11)))
		},
		Entry("from a calculation", "2 * 3"),
		Entry("from a local variable", "x"),
		Entry("from a field of another struct", "other.limit"),
		Entry("from a parameter", "input"),
		Entry("from a top-level constant", "base"),
		Entry("from a call", "six()"),
		Entry("from a calculation that reads a channel", "b_pt - 1"),
	)

	DescribeTableSubtree("The value of a field in a stage",
		func(value string) {
			DescribeTable("Should reach",
				func(ctx SpecContext, use string) {
					Expect(lastI64(run(ctx, `
base f32 := 6

func six() f32 {
    return 6
}

stage hold() {
    x f32 := 6
    other := tank{pt = b_pt, out = b_out, limit = x}
    t := tank{pt = a_pt, out = a_out, limit = `+value+`}
    `+use+`
}

trig > 0 => hold()
`), aOut)).To(Equal(int64(11)))
				},
				Entry("a flow", "i64(t.pt + t.limit) -> t.out"),
				Entry("a function", "report(t)"),
				Entry("a sequence", "fill(t)"),
			)
		},
		Entry("from a calculation", "2 * 3"),
		Entry("from a local variable", "x"),
		Entry("from a field of another struct", "other.limit"),
		Entry("from a top-level constant", "base"),
		Entry("from a call", "six()"),
	)

	It("Should take the value of a field in a sequence", func(ctx SpecContext) {
		Expect(lastI64(run(ctx, `
sequence main(start f32) {
    t := tank{pt = a_pt, out = a_out, limit = start * 2}
    stage hold {
        i64(t.pt + t.limit) -> t.out
    }
}

trig > 0 => main(3)
`), aOut)).To(Equal(int64(11)))
	})

	DescribeTableSubtree("A field whose value reads a channel",
		func(value string) {
			// written returns what a stage or a sequence, as head, with body writes
			// when b_pt gets the pressures 1, 2, and 3.
			written := func(ctx SpecContext, head, body string) []int64 {
				GinkgoHelper()
				h := newRuntimeHarness(ctx, program+`
func double() f32 {
    return b_pt * 2
}

func show(pt chan f32, limit f32) {
    a_out = i64(pt + limit)
}

func limit_of(t tank) f32 {
    return t.limit
}

`+head+` hold() {
    p := b_pt * 2
    other := tank{pt = b_pt, out = b_out, limit = `+value+`}
    `+body+`
}

trig > 0 => hold()
`, resolver, digests...)
				defer h.Close(ctx)
				h.Ingest(trig, telem.NewSeriesV[uint8](1))
				for i, pressure := range []float32{1, 2, 3} {
					h.Ingest(aPt, telem.NewSeriesV[float32](5))
					h.Ingest(bPt, telem.NewSeriesV(pressure))
					h.Tick(ctx, telem.TimeSpan(i+1)*telem.Millisecond)
					h.channelState.ClearReads()
				}
				out, _ := h.Flush()
				return readAll[int64](out, aOut)
			}
			const (
				declare = "t := tank{pt = a_pt, out = a_out, limit = "
				flow    = "i64(t.pt + t.limit) -> t.out"
			)

			DescribeTable("Should follow the channel in a stage",
				func(ctx SpecContext, body string) {
					got := written(ctx, "stage", body)
					Expect(got).NotTo(BeEmpty())
					Expect(got[len(got)-1]).To(Equal(int64(11)))
				},
				Entry("in a flow", declare+value+"}\n    "+flow),
				Entry("through another struct", declare+"other.limit}\n    "+flow),
				Entry(
					"through a call that takes the struct",
					declare+value+"}\n    y f32 := limit_of(t)\n    i64(a_pt + y) -> a_out",
				),
			)

			It("Should follow the channel in a function as a plain variable does", func(
				ctx SpecContext,
			) {
				got := written(ctx, "stage", declare+value+"}\n    report(t)")
				Expect(got).To(ContainElement(int64(9)))
				Expect(got).To(Equal(written(
					ctx, "stage", "x f32 := "+value+"\n    show(a_pt, x)",
				)))
			})

			// A step of a sequence runs one time.
			DescribeTable("Should have a value in a sequence",
				func(ctx SpecContext, body string) {
					Expect(written(ctx, "sequence", body)).NotTo(BeEmpty())
				},
				Entry("in a flow", declare+value+"}\n    "+flow),
				Entry("in a function", declare+value+"}\n    report(t)"),
				Entry("through another struct", declare+"other.limit}\n    "+flow),
			)
		},
		Entry("in a calculation", "b_pt * 2"),
		Entry("in a function that it calls", "double()"),
		Entry("in a variable", "p"),
	)

	DescribeTableSubtree("The value of a field at the top level",
		func(value string, want int64) {
			DescribeTable("Should reach",
				func(ctx SpecContext, use string) {
					Expect(lastI64(run(ctx, `
base f32 := 6

func six() f32 {
    return 6
}

top := tank{pt = a_pt, out = a_out, limit = `+value+`}

`+use), aOut)).To(Equal(want))
				},
				Entry("a flow of a stage", "stage hold() {\n"+
					"    i64(top.pt + top.limit) -> top.out\n}\ntrig > 0 => hold()\n"),
				Entry("a function in a stage", "stage hold() {\n    report(top)\n}\n"+
					"trig > 0 => hold()\n"),
			)
		},
		Entry("from a calculation", "2 * 3", int64(11)),
		Entry("from a top-level constant", "base", int64(11)),
		Entry("from a call", "six()", int64(11)),
		Entry("from a calculation that reads a channel", "b_pt * 2", int64(19)),
	)

	DescribeTableSubtree("A value at the top level that reads no channel",
		func(value string) {
			DescribeTable("Should reach a sequence",
				func(ctx SpecContext, use string) {
					Expect(lastI64(run(ctx, `
base f32 := 6

func six() f32 {
    return 6
}

top := tank{pt = a_pt, out = a_out, limit = `+value+`}

`+use), aOut)).To(Equal(int64(11)))
				},
				Entry("in a call of a flow", "trig > 0 => fill(top)\n"),
				Entry("in a named copy", "a_run := fill(top)\ntrig > 0 => a_run\n"),
			)
		},
		Entry("from a calculation", "2 * 3"),
		Entry("from a top-level constant", "base"),
		Entry("from a call", "six()"),
	)

	DescribeTable("Should write a new value to a field in a function",
		func(ctx SpecContext, body string) {
			Expect(lastI64(run(ctx, `
func f() {
    t := tank{pt = a_pt, out = a_out, limit = 1}
    `+body+`
}

trig -> f()
`), aOut)).To(Equal(int64(11)))
		},
		Entry("with =", "t.limit = 6\n    t.out = i64(t.pt + t.limit)"),
		Entry("with an operator", "t.limit += 5\n    t.out = i64(t.pt + t.limit)"),
		Entry("from its old value",
			"t.limit = t.limit * 6\n    t.out = i64(t.pt + t.limit)"),
		Entry("in a nested block",
			"if t.pt > 1 {\n        t.limit = 6\n    }\n"+
				"    t.out = i64(t.pt + t.limit)"),
		Entry("in a loop",
			"for i := range(5) {\n        t.limit = t.limit + 1\n    }\n"+
				"    t.out = i64(t.pt + t.limit)"),
		Entry("before a call takes the struct", "t.limit = 6\n    report(t)"),
	)

	It("Should start a field with its first value in each run of a function", func(
		ctx SpecContext,
	) {
		h := newRuntimeHarness(ctx, program+`
func f() {
    t := tank{pt = a_pt, out = a_out, limit = 1}
    t.limit += 5
    t.out = i64(t.limit)
}

trig -> f()
`, resolver, digests...)
		defer h.Close(ctx)
		h.Step(ctx, trig, telem.NewSeriesV[uint8](1))
		h.Step(ctx, trig, telem.NewSeriesV[uint8](1))
		out, _ := h.Flush()
		Expect(lastI64(out, aOut)).To(Equal(int64(6)))
	})

	DescribeTableSubtree("A new value of a field in a stage",
		func(write string) {
			DescribeTable("Should reach",
				func(ctx SpecContext, use string) {
					Expect(lastI64(run(ctx, `
sequence main() {
    t := tank{pt = a_pt, out = a_out, limit = 1}
    stage first {
        `+write+`
        t.limit > 5 => next
    }
    stage second {
        `+use+`
    }
}

trig > 0 => main()
`), aOut)).To(Equal(int64(11)))
				},
				Entry("a flow", "i64(t.pt + t.limit) -> t.out"),
				Entry("a function", "report(t)"),
			)
		},
		Entry("with =", "t.limit = 6"),
		Entry("with = from a calculation", "t.limit = 2 * 3"),
		Entry("with a flow", "6 -> t.limit"),
		Entry("with a flow from a channel", "b_pt - 1 -> t.limit"),
	)

	DescribeTable("Should start a field at each entry as a plain variable does", func(
		ctx SpecContext, first string,
	) {
		// written enters the first stage two times and returns what it writes.
		written := func(declare, limit string) []int64 {
			GinkgoHelper()
			h := newRuntimeHarness(ctx, program+`
sequence main() {
    stage first {
        x f32 := 2
        `+declare+`
        b_pt -> `+limit+`
        i64(`+limit+`) -> a_out
        a_pt > 5 => second
    }
    stage second {
        a_pt < 5 => first
    }
}

trig > 0 => main()
`, resolver, digests...)
			defer h.Close(ctx)
			h.Step(ctx, trig, telem.NewSeriesV[uint8](1))
			h.Step(ctx, bPt, telem.NewSeriesV[float32](6))
			h.Step(ctx, aPt, telem.NewSeriesV[float32](9))
			h.Step(ctx, aPt, telem.NewSeriesV[float32](1))
			h.Step(ctx, trig, telem.NewSeriesV[uint8](0))
			out, _ := h.Flush()
			return readAll[int64](out, aOut)
		}
		got := written(
			"t := tank{pt = a_pt, out = a_out, limit = "+first+"}",
			"t.limit",
		)
		Expect(got).To(ContainElements(int64(1), int64(6)))
		Expect(got).To(Equal(written("limit f32 := "+first, "limit")))
	},
		Entry("with a constant", "1"),
		Entry("with a calculation", "x - 1"),
	)

	It("Should follow the channel of a new value of a field in a stage", func(
		ctx SpecContext,
	) {
		Expect(lastI64(run(ctx, `
stage hold() {
    t := tank{pt = a_pt, out = a_out, limit = b_pt * 2}
    t.limit = b_pt * 3
    i64(t.pt + t.limit) -> t.out
}

trig > 0 => hold()
`), aOut)).To(Equal(int64(26)))
	})

	It("Should follow the channel of a variable that a typed variable names", func(
		ctx SpecContext,
	) {
		Expect(lastI64(run(ctx, `
stage hold() {
    p := b_pt * 2
    x f32 := p
    i64(a_pt + x) -> a_out
}

trig > 0 => hold()
`), aOut)).To(Equal(int64(19)))
	})

	It("Should follow a channel in a stage of the sequence that has the field", func(
		ctx SpecContext,
	) {
		Expect(lastI64(run(ctx, `
sequence main() {
    t := tank{pt = a_pt, out = a_out, limit = b_pt * 2}
    stage hold {
        i64(t.pt + t.limit) -> t.out
    }
}

trig > 0 => main()
`), aOut)).To(Equal(int64(19)))
	})

	Describe("A new channel for a field", func() {
		// written returns what source writes to a_out and b_out when a_pt gets each
		// pressure in turn. The pressure of b_pt is 7.
		written := func(
			ctx SpecContext,
			source string,
			pressures ...float32,
		) (toA, toB []int64) {
			GinkgoHelper()
			h := newRuntimeHarness(ctx, program+source, resolver, digests...)
			defer h.Close(ctx)
			h.Ingest(trig, telem.NewSeriesV[uint8](1))
			for i, pressure := range pressures {
				h.Ingest(aPt, telem.NewSeriesV(pressure))
				h.Ingest(bPt, telem.NewSeriesV[float32](7))
				h.Tick(ctx, telem.TimeSpan(i+1)*telem.Millisecond)
				h.channelState.ClearReads()
			}
			out, _ := h.Flush()
			return readAll[int64](out, aOut), readAll[int64](out, bOut)
		}

		It("Should write the new channel in a stage", func(ctx SpecContext) {
			toA, toB := written(ctx, `
stage hold() {
    t := tank{pt = a_pt, out = a_out, limit = 1}
    t.out = b_out
    i64(t.pt + t.limit) -> t.out
}

trig > 0 => hold()
`, 5, 5, 5)
			Expect(toA).To(BeEmpty())
			Expect(toB).To(ContainElement(int64(6)))
		})

		It("Should read the new channel in a stage", func(ctx SpecContext) {
			toA, _ := written(ctx, `
stage hold() {
    t := tank{pt = a_pt, out = a_out, limit = 1}
    t.pt = b_pt
    i64(t.pt + t.limit) -> t.out
}

trig > 0 => hold()
`, 5, 5, 5)
			Expect(toA).NotTo(BeEmpty())
			Expect(toA[len(toA)-1]).To(Equal(int64(8)))
		})

		It("Should pass the new channel to a function", func(ctx SpecContext) {
			toA, toB := written(ctx, `
sequence main() {
    t := tank{pt = a_pt, out = a_out, limit = 1}
    stage first {
        t.out = b_out
        t.pt = b_pt
        a_pt > 1 => next
    }
    stage second {
        report(t)
    }
}

trig > 0 => main()
`, 5, 5, 5, 5)
			Expect(toA).To(BeEmpty())
			Expect(toB).To(ContainElement(int64(8)))
		})

		It("Should let a different struct go to a sequence", func(ctx SpecContext) {
			toA, _ := written(ctx, `
sequence main() {
    t := tank{pt = a_pt, out = a_out, limit = 1}
    u := tank{pt = b_pt, out = b_out, limit = 2}
    stage first {
        u.pt = a_pt
        fill(t)
    }
}

trig > 0 => main()
`, 5, 5, 5)
			Expect(toA).To(ContainElement(int64(6)))
		})

		It("Should start with the first channel at each entry as an alias does", func(
			ctx SpecContext,
		) {
			// The stage run enters inner two times. Each entry starts with stage one.
			enter := func(declare, out string) (toA, toB []int64) {
				GinkgoHelper()
				return written(ctx, `
sequence inner() {
    `+declare+`
    stage one {
        i64(a_pt) -> `+out+`
        a_pt > 5 => next
    }
    stage two {
        `+out+` = b_out
        i64(a_pt) -> `+out+`
    }
}

sequence main() {
    stage first {
        inner()
        a_pt > 20 => next
    }
    stage second {
        a_pt < 5 => first
    }
}

trig > 0 => main()
`, 1, 9, 9, 25, 1, 1, 1)
			}
			structA, structB := enter(
				"t := tank{pt = a_pt, out = a_out, limit = 1}", "t.out",
			)
			plainA, plainB := enter("out := a_out", "out")
			Expect(structA).To(Equal(plainA))
			Expect(structB).To(Equal(plainB))
			Expect(structB).To(ContainElement(int64(9)))
			Expect(structA).NotTo(BeEmpty())
			Expect(structA[len(structA)-1]).To(Equal(int64(1)))
		})
	})

	Describe("A new value for a field of a parameter", func() {
		const raise = `
func raise(t tank) f32 {
    t.limit = t.limit + 1
    t.limit += 1
    return t.limit
}
`

		It("Should change only the copy of the function", func(ctx SpecContext) {
			Expect(lastI64(run(ctx, raise+`
func f() {
    t := tank{pt = a_pt, out = a_out, limit = 100}
    first := raise(t)
    second := raise(t)
    t.out = i64(first) * 1000000 + i64(second) * 1000 + i64(t.limit)
}

trig -> f()
`), aOut)).To(Equal(int64(102102100)))
		})

		It("Should go to a function that takes the struct next", func(
			ctx SpecContext,
		) {
			Expect(lastI64(run(ctx, `
func shift(t tank) {
    t.limit += 200
    report(t)
}

func f() {
    shift(tank{pt = a_pt, out = a_out, limit = 100})
}

trig -> f()
`), aOut)).To(Equal(int64(305)))
		})

		DescribeTable("Should start again in each call from a flow",
			func(ctx SpecContext, name, declare, inStage string) {
				h := newRuntimeHarness(ctx, program+declare+`
func shift(t tank) {
    t.limit += 1
    t.out = i64(t.pt + t.limit)
}

stage hold() {
    `+inStage+`
    shift(`+name+`)
    i64(`+name+`.limit) -> b_out
}

trig > 0 => hold()
`, resolver, digests...)
				defer h.Close(ctx)
				h.Step(ctx, trig, telem.NewSeriesV[uint8](1))
				for range 3 {
					h.Step(ctx, aPt, telem.NewSeriesV[float32](5))
				}
				out, _ := h.Flush()
				Expect(lastI64(out, aOut)).To(Equal(int64(106)))
				Expect(lastI64(out, bOut)).To(Equal(int64(100)))
			},
			Entry("with a struct of the top level",
				"top", "\ntop := tank{pt = a_pt, out = a_out, limit = 100}\n", ""),
			Entry("with a struct of the stage",
				"t", "", "t := tank{pt = a_pt, out = a_out, limit = 100}"),
		)
	})

	It("Should make a value of the struct that a module exports", func(
		ctx SpecContext,
	) {
		h := newModuleRuntimeHarness(ctx, `
import lib

func f() {
    t := lib.tank{pt = a_pt, limit = 300}
    a_out = i64(t.pt + t.limit)
}

trig -> f()
`, map[string]string{
			"lib": "export struct tank {\n    pt chan f32,\n    limit f32,\n}",
		}, resolver, digests...)
		defer h.Close(ctx)
		h.Ingest(aPt, telem.NewSeriesV[float32](5))
		h.Step(ctx, trig, telem.NewSeriesV[uint8](1))
		out, _ := h.Flush()
		Expect(lastI64(out, aOut)).To(Equal(int64(305)))
	})

	It("Should keep the structs of two scopes with one name apart", func(
		ctx SpecContext,
	) {
		out := run(ctx, `
func f() {
    if a_pt > 1 {
        t := tank{pt = a_pt, out = a_out, limit = 300}
        t.out = i64(t.pt + t.limit)
    }
    if b_pt > 1 {
        t := tank{pt = b_pt, out = b_out, limit = 400}
        t.out = i64(t.pt + t.limit)
    }
}

trig -> f()
`)
		Expect(lastI64(out, aOut)).To(Equal(int64(305)))
		Expect(lastI64(out, bOut)).To(Equal(int64(407)))
	})

	It("Should keep the structs of two stages with one name apart", func(
		ctx SpecContext,
	) {
		out := run(ctx, `
sequence main() {
    stage first {
        t := tank{pt = a_pt, out = a_out, limit = 300}
        i64(t.pt + t.limit) -> t.out
        t.pt > 1 => next
    }
    stage second {
        t := tank{pt = b_pt, out = b_out, limit = 400}
        i64(t.pt + t.limit) -> t.out
    }
}

trig => main()
`)
		Expect(lastI64(out, aOut)).To(Equal(int64(305)))
		Expect(lastI64(out, bOut)).To(Equal(int64(407)))
	})

	It("Should run a function of a stage again on a new sample of its channel", func(
		ctx SpecContext,
	) {
		h := newRuntimeHarness(ctx, program+`
stage hold() {
    t := tank{pt = a_pt, out = a_out, limit = 300}
    report(t)
}

trig => hold()
`, resolver, digests...)
		defer h.Close(ctx)
		h.Ingest(trig, telem.NewSeriesV[uint8](1))
		for i, pressure := range []float32{5, 5, 9, 9} {
			h.Ingest(aPt, telem.NewSeriesV(pressure))
			h.Tick(ctx, telem.TimeSpan(i+1)*telem.Millisecond)
			h.channelState.ClearReads()
		}
		out, _ := h.Flush()
		Expect(lastI64(out, aOut)).To(Equal(int64(309)))
	})

	It("Should let a field read a channel that has the name of the variable", func(
		ctx SpecContext,
	) {
		out := run(ctx, `
func f() {
    a_pt := tank{pt = a_pt, out = a_out, limit = 300}
    a_pt.out = i64(a_pt.pt + a_pt.limit)
}

trig -> f()
`)
		Expect(lastI64(out, aOut)).To(Equal(int64(305)))
	})

	It("Should let a plain variable alias a channel of the same name", func(
		ctx SpecContext,
	) {
		out := run(ctx, `
func f() {
    first := 1
    a_pt := a_pt
    a_out = i64(a_pt) + i64(first)
}

trig -> f()
`)
		Expect(lastI64(out, aOut)).To(Equal(int64(6)))
	})

	DescribeTable("Should reject",
		func(ctx SpecContext, source, want string) {
			root := moduleRoot(nil, resolver)
			Expect(arc.CompileText(ctx, arc.Text{Raw: program + source}, root)).
				Error().To(MatchError(ContainSubstring(want)))
		},
		Entry(
			"a use after the block that declares the variable",
			"func f() {\n    if a_pt > 1 {\n"+
				"        t := tank{pt = a_pt, out = a_out, limit = 1}\n    }\n"+
				"    t.out = 1\n}",
			"t.out does not exist",
		),
		Entry(
			"a use before the declaration",
			"func f() {\n    t.out = 1\n"+
				"    t := tank{pt = a_pt, out = a_out, limit = 1}\n}",
			"t.out does not exist",
		),
		Entry(
			"a name of an enclosing scope",
			"func f() {\n    t := 1\n    if a_pt > 1 {\n"+
				"        t := tank{pt = a_pt, out = a_out, limit = 1}\n    }\n}",
			"name t conflicts with existing variable",
		),
		Entry(
			"a name of a top-level struct variable below it",
			"func f() {\n    t := 1\n}\n"+
				"t := tank{pt = a_pt, out = a_out, limit = 1}",
			"name t conflicts with existing variable",
		),
		Entry(
			"a declaration after a step of a stage",
			"stage hold() {\n    1 -> a_out\n"+
				"    t := tank{pt = a_pt, out = a_out, limit = 1}\n}",
			"declare 't' at the top of the stage",
		),
		Entry(
			"a function that reads a computed field of a top-level struct",
			"t := tank{pt = a_pt, out = a_out, limit = 2 * 3}\n"+
				"func f() {\n    a_out = i64(t.limit)\n}",
			"cannot read 't.limit': its initializer is not a compile-time constant",
		),
		Entry(
			"a function that passes a top-level struct with a computed field",
			"t := tank{pt = a_pt, out = a_out, limit = 2 * 3}\n"+
				"func f() {\n    report(t)\n}",
			"cannot read 't.limit': its initializer is not a compile-time constant",
		),
		Entry(
			"a top-level struct whose field reads a channel as the argument of a sequence",
			"top := tank{pt = a_pt, out = a_out, limit = b_pt * 2}\n"+
				"trig > 0 => fill(top)",
			"argument for parameter 't.limit' of sequence 'fill' cannot read a channel",
		),
		Entry(
			"a struct whose field reads a channel as the argument of a sequence",
			"stage hold() {\n    t := tank{pt = a_pt, out = a_out, limit = b_pt * 2}\n"+
				"    fill(t)\n}\ntrig => hold()",
			"argument for parameter 't.limit' of sequence 'fill' cannot read a channel",
		),
		Entry(
			"a struct that gets a new channel as the argument of a sequence",
			"sequence main() {\n    t := tank{pt = a_pt, out = a_out, limit = 1}\n"+
				"    stage first {\n        fill(t)\n        a_pt > 1 => next\n    }\n"+
				"    stage second {\n        t.out = b_out\n    }\n}\n"+
				"trig => main()",
			"argument for parameter 't.out' of sequence 'fill' is not fixed at "+
				"compile time",
		),
	)
})
