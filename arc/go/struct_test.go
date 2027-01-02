// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package arc_test

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/arc"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/stl/channels"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Structs", func() {
	const (
		trig uint32 = 100
		aPt  uint32 = 101
		aOut uint32 = 102
		bPt  uint32 = 103
		bOut uint32 = 104
	)
	resolver, digests := tankChannels(trig, aPt, aOut, bPt, bOut)
	// settle runs the program until it has nothing more to do and returns what it
	// wrote.
	settle := func(ctx SpecContext, h *runtimeHarness) telem.Frame[uint32] {
		GinkgoHelper()
		for i := range 3 {
			h.Tick(ctx, telem.TimeSpan(i+1)*telem.Millisecond)
			h.channelState.ClearReads()
		}
		out, _ := h.Flush()
		return out
	}

	It("Should read and write the channels and the value of each struct variable", func(
		ctx SpecContext,
	) {
		h := newRuntimeHarness(ctx, tankStruct+`
tank_a := tank{pt = a_pt, out = a_out, limit = 300}
tank_b := tank{pt = b_pt, out = b_out, limit = 50}

i64(tank_a.pt + tank_a.limit) -> tank_a.out
i64(tank_b.pt + tank_b.limit) -> tank_b.out
`, resolver, digests...)
		defer h.Close(ctx)
		h.Ingest(aPt, telem.NewSeriesV[float32](5))
		h.Ingest(bPt, telem.NewSeriesV[float32](7))
		out := settle(ctx, h)
		Expect(lastI64(out, aOut)).To(Equal(int64(305)))
		Expect(lastI64(out, bOut)).To(Equal(int64(57)))
	})

	It("Should use a field of a top-level struct variable in a stage", func(
		ctx SpecContext,
	) {
		h := newRuntimeHarness(ctx, tankStruct+`
tank_a := tank{pt = a_pt, out = a_out, limit = 300}

sequence main() {
    stage hold {
        i64(tank_a.limit) -> tank_a.out
    }
}

trig => main()
`, resolver, digests...)
		defer h.Close(ctx)
		h.Ingest(trig, telem.NewSeriesV[uint8](1))
		Expect(lastI64(settle(ctx, h), aOut)).To(Equal(int64(300)))
	})

	It("Should give the nodes of the same program with no struct", func(
		ctx SpecContext,
	) {
		withStruct := compileWithModules(ctx, tankStruct+`
tank_a := tank{pt = a_pt, out = a_out, limit = 300}

i64(tank_a.pt + tank_a.limit) -> tank_a.out
`, nil, resolver)
		plain := compileWithModules(ctx, `
limit f32 := 300

i64(a_pt + limit) -> a_out
`, nil, resolver)
		Expect(channelsOf(withStruct)).To(Equal(channelsOf(plain)))
		Expect(channelsOf(withStruct)).ToNot(BeEmpty())
	})

	Describe("Modules", func() {
		It("Should make a value of the struct that a module exports", func(
			ctx SpecContext,
		) {
			h := newModuleRuntimeHarness(ctx, `
import lib

tank_a := lib.tank{pt = a_pt, out = a_out, limit = 300}

i64(tank_a.pt + tank_a.limit) -> tank_a.out
`, map[string]string{"lib": "export " + tankStruct[1:]}, resolver, digests...)
			defer h.Close(ctx)
			h.Ingest(aPt, telem.NewSeriesV[float32](5))
			Expect(lastI64(settle(ctx, h), aOut)).To(Equal(int64(305)))
		})

		It("Should use the fields of the struct variable that a module exports", func(
			ctx SpecContext,
		) {
			h := newModuleRuntimeHarness(ctx, `
import cfg

i64(cfg.tank_a.pt + cfg.tank_a.limit) -> a_out
`, map[string]string{"cfg": tankStruct + `
export tank_a := tank{pt = a_pt, out = a_out, limit = 300}
`}, resolver, digests...)
			defer h.Close(ctx)
			h.Ingest(aPt, telem.NewSeriesV[float32](5))
			Expect(lastI64(settle(ctx, h), aOut)).To(Equal(int64(305)))
		})

		DescribeTable("Should reject",
			func(ctx SpecContext, source, module, want string) {
				root := moduleRoot(map[string]string{"lib": module}, resolver)
				Expect(arc.CompileText(ctx, arc.Text{Raw: source}, root)).Error().
					To(MatchError(ContainSubstring(want)))
			},
			Entry(
				"a struct that the module does not export",
				"import lib\n\ntank_a := lib.tank{pt = a_pt, out = a_out, limit = 1}",
				tankStruct,
				"not exported: 'tank'",
			),
			Entry(
				"a field of a struct variable that the module does not export",
				"import lib\n\nlib.tank_a.pt -> a_out",
				tankStruct+"tank_a := tank{pt = a_pt, out = a_out, limit = 1}",
				"not exported: 'tank_a.pt'",
			),
			Entry(
				"a write to a field of the struct variable of a module",
				"import lib\n\ni64(trig) -> lib.tank_a.out",
				tankStruct+"export tank_a := tank{pt = a_pt, out = a_out, limit = 1}",
				"cannot write to 'lib.tank_a.out'",
			),
			Entry(
				"an assignment to a field of the struct variable of a module",
				"import lib\n\nfunc f() {\n    lib.tank_a.out = 1\n}",
				tankStruct+"export tank_a := tank{pt = a_pt, out = a_out, limit = 1}",
				"cannot assign to module member 'lib.tank_a.out'",
			),
			Entry(
				"an assignment to a value field of the struct variable of a module",
				"import lib\n\nfunc f() {\n    lib.tank_a.limit = 1\n}",
				tankStruct+"export tank_a := tank{pt = a_pt, out = a_out, limit = 1}",
				"cannot assign to module member 'lib.tank_a.limit'",
			),
			Entry(
				"a name that is no field of the struct variable of a module",
				"import lib\n\nlib.tank_a.size -> a_out",
				tankStruct+"export tank_a := tank{pt = a_pt, out = a_out, limit = 1}",
				"struct 'tank' has no field 'size'",
			),
		)
	})
})

var _ = Describe("Struct parameters", func() {
	// A key above the count of local symbols is never the ID of a parameter.
	const (
		trig uint32 = 1048577
		aPt  uint32 = 1048578
		aOut uint32 = 1048579
		bPt  uint32 = 1048580
		bOut uint32 = 1048581
	)
	resolver, digests := tankChannels(trig, aPt, aOut, bPt, bOut)
	// run starts the program with a pressure for each tank and returns what it wrote.
	run := func(ctx SpecContext, source string) telem.Frame[uint32] {
		GinkgoHelper()
		h := newRuntimeHarness(ctx, tankStruct+source, resolver, digests...)
		defer h.Close(ctx)
		h.Ingest(trig, telem.NewSeriesV[uint8](1))
		// A copy reads the pressure when it starts and each time that it changes.
		for i := range 3 {
			h.Ingest(aPt, telem.NewSeriesV[float32](5))
			h.Ingest(bPt, telem.NewSeriesV[float32](7))
			h.Tick(ctx, telem.TimeSpan(i+1)*telem.Millisecond)
			h.channelState.ClearReads()
		}
		out, _ := h.Flush()
		return out
	}

	It("Should give each copy of a sequence the fields of its struct", func(
		ctx SpecContext,
	) {
		out := run(ctx, `
tank_a := tank{pt = a_pt, out = a_out, limit = 300}

sequence fill(t tank) {
    stage open {
        i64(t.pt + t.limit) -> t.out
    }
}

a_run := fill(tank_a)
b_run := fill(tank{pt = b_pt, out = b_out, limit = 400})

trig => a_run
trig => b_run
`)
		Expect(lastI64(out, aOut)).To(Equal(int64(305)))
		Expect(lastI64(out, bOut)).To(Equal(int64(407)))
	})

	It("Should give a function the fields of the struct that a stage passes on", func(
		ctx SpecContext,
	) {
		out := run(ctx, `
tank_a := tank{pt = a_pt, out = a_out, limit = 300}

func report(t tank) {
    t.out = i64(t.pt + t.limit)
}

sequence fill(t tank) {
    stage open {
        report(t)
    }
}

a_run := fill(tank_a)
b_run := fill(tank{pt = b_pt, out = b_out, limit = 400})

trig => a_run
trig => b_run
`)
		Expect(lastI64(out, aOut)).To(Equal(int64(305)))
		Expect(lastI64(out, bOut)).To(Equal(int64(407)))
	})

	DescribeTable("Should take a value that is no constant in a struct value",
		func(ctx SpecContext, source string, want int64) {
			out := run(ctx, `
func report(t tank) {
    t.out = i64(t.pt + t.limit)
}
`+source+`
trig => a_run
`)
			Expect(lastI64(out, aOut)).To(Equal(want))
		},
		Entry("a calculation", `
sequence fill(t tank) {
    stage open {
        report(tank{pt = t.pt, out = t.out, limit = 2 * 150})
    }
}

a_run := fill(tank{pt = a_pt, out = a_out, limit = 1})
`, int64(305)),
		Entry("a field of a struct parameter", `
sequence fill(t tank) {
    stage open {
        report(tank{pt = t.pt, out = t.out, limit = t.limit})
    }
}

a_run := fill(tank{pt = a_pt, out = a_out, limit = 300})
`, int64(305)),
		Entry("a calculation with a field of a struct parameter", `
sequence fill(t tank) {
    stage open {
        report(tank{pt = t.pt, out = t.out, limit = t.limit + 50})
    }
}

a_run := fill(tank{pt = a_pt, out = a_out, limit = 300})
`, int64(355)),
		Entry("a value parameter", `
sequence fill(max f32) {
    stage open {
        report(tank{pt = a_pt, out = a_out, limit = max})
    }
}

a_run := fill(300)
`, int64(305)),
		Entry("a top-level variable", `
base f32 := 300

sequence fill(t tank) {
    stage open {
        report(tank{pt = t.pt, out = t.out, limit = base})
    }
}

a_run := fill(tank{pt = a_pt, out = a_out, limit = 1})
`, int64(305)),
		Entry("a calculation in the call of a sequence", `
sequence fill(t tank) {
    stage open {
        report(t)
    }
}

a_run := fill(tank{pt = a_pt, out = a_out, limit = 2 * 150})
`, int64(305)),
		Entry("a calculation in a function", `
func double(t tank) {
    report(tank{pt = t.pt, out = t.out, limit = t.limit * 2})
}

sequence fill(t tank) {
    stage open {
        double(t)
    }
}

a_run := fill(tank{pt = a_pt, out = a_out, limit = 150})
`, int64(305)),
	)

	DescribeTable(
		"Should run a function of a stage again on a new sample of its channel",
		func(ctx SpecContext, source string) {
			h := newRuntimeHarness(ctx, tankStruct+source, resolver, digests...)
			defer h.Close(ctx)
			h.Ingest(trig, telem.NewSeriesV[uint8](1))
			for i, pressure := range []float32{5, 5, 9, 9} {
				h.Ingest(aPt, telem.NewSeriesV(pressure))
				h.Tick(ctx, telem.TimeSpan(i+1)*telem.Millisecond)
				h.channelState.ClearReads()
			}
			out, _ := h.Flush()
			Expect(lastI64(out, aOut)).To(Equal(int64(309)))
		},
		Entry("a chan parameter", `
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
`),
		Entry("a chan parameter that a function passes on", `
func write(out chan i64, value f32) {
    out = i64(value)
}

func report(pt chan f32, out chan i64, limit f32) {
    write(out, pt + limit)
}

sequence fill(pt chan f32, out chan i64, limit f32) {
    stage open {
        report(pt, out, limit)
    }
}

a_run := fill(a_pt, a_out, 300)

trig => a_run
`),
		Entry("a struct parameter that the stage passes on", `
func report(t tank) {
    t.out = i64(t.pt + t.limit)
}

sequence fill(t tank) {
    stage open {
        report(t)
    }
}

a_run := fill(tank{pt = a_pt, out = a_out, limit = 300})

trig => a_run
`),
		Entry("a struct variable", `
tank_a := tank{pt = a_pt, out = a_out, limit = 300}

func report(t tank) {
    t.out = i64(t.pt + t.limit)
}

sequence fill() {
    stage open {
        report(tank_a)
    }
}

trig => fill()
`),
		Entry("a struct value", `
func report(t tank) {
    t.out = i64(t.pt + t.limit)
}

sequence fill() {
    stage open {
        report(tank{pt = a_pt, out = a_out, limit = 300})
    }
}

trig => fill()
`),
		Entry("a struct that a function passes on to a second function", `
func level(t tank) f32 {
    return t.pt + t.limit
}

func report(t tank) {
    t.out = i64(level(t))
}

sequence fill(t tank) {
    stage open {
        report(t)
    }
}

a_run := fill(tank{pt = a_pt, out = a_out, limit = 300})

trig => a_run
`),
	)

	It("Should take a struct argument in parentheses", func(ctx SpecContext) {
		out := run(ctx, `
tank_a := tank{pt = a_pt, out = a_out, limit = 300}

func total(t tank) f32 {
    return t.pt + t.limit
}

func report(t tank) {
    t.out = i64(total((t)))
}

sequence fill(t tank) {
    stage open {
        report((t))
    }
}

a_run := fill((tank_a))
b_run := fill((tank{pt = b_pt, out = b_out, limit = 400}))

trig => a_run
trig => b_run
`)
		Expect(lastI64(out, aOut)).To(Equal(int64(305)))
		Expect(lastI64(out, bOut)).To(Equal(int64(407)))
	})

	It("Should pass a struct from a function to the function that uses it", func(
		ctx SpecContext,
	) {
		out := run(ctx, `
func level(t tank) f32 {
    return t.pt + t.limit
}

func relay(t tank) {
    t.out = i64(level(t) + level(tank{pt = b_pt, out = b_out, limit = 400}))
}

sequence fill(t tank) {
    stage open {
        relay(t)
    }
}

a_run := fill(tank{pt = a_pt, out = a_out, limit = 300})

trig => a_run
`)
		Expect(lastI64(out, aOut)).To(Equal(int64(712)))
	})

	It("Should give the nodes of the same program with one parameter for each field",
		func(ctx SpecContext) {
			withStruct := compileWithModules(ctx, tankStruct+`
sequence fill(t tank) {
    stage open {
        i64(t.pt + t.limit) -> t.out
        t.pt > t.limit => next
    }
    stage done {
        i64(t.limit) -> t.out
    }
}

a_run := fill(tank{pt = a_pt, out = a_out, limit = 300})
b_run := fill(tank{pt = b_pt, out = b_out, limit = 400})

trig => a_run
trig => b_run
`, nil, resolver)
			plain := compileWithModules(ctx, `
sequence fill(pt chan f32, out chan i64, limit f32) {
    stage open {
        i64(pt + limit) -> out
        pt > limit => next
    }
    stage done {
        i64(limit) -> out
    }
}

a_run := fill(a_pt, a_out, 300)
b_run := fill(b_pt, b_out, 400)

trig => a_run
trig => b_run
`, nil, resolver)
			Expect(channelsOf(withStruct)).To(Equal(channelsOf(plain)))
			Expect(channelsOf(withStruct)).ToNot(BeEmpty())
		},
	)

	It("Should give a function only the fields of a large struct that it uses", func(
		ctx SpecContext,
	) {
		decl, value := largeRig()
		prog := compileWithModules(ctx, decl+`    out chan i64
}

func last(r rig) {
    r.out = i64(r.v119 + r.v7)
}

func relay(r rig) {
    last(r)
}

sequence main(r rig) {
    stage open {
        relay(r)
    }
}

run := main(`+value+`out = a_out})

trig => run
`, nil, resolver)
		inputs := func(key string) []string {
			fn, _ := lo.Find(prog.Functions, func(f ir.Function) bool {
				return f.Key == key
			})
			return lo.Map(
				fn.Inputs,
				func(p types.Param, _ int) string { return p.Name },
			)
		}
		Expect(inputs("last")).To(Equal([]string{"r.v7", "r.v119", "r.out"}))
		Expect(inputs("relay")).To(Equal([]string{"r.v7", "r.v119", "r.out"}))
	})

	It("Should give an expression only the fields that its call uses", func(
		ctx SpecContext,
	) {
		decl, value := largeRig()
		prog := compileWithModules(ctx, decl+`    out chan i64
}

func last(r rig) f32 {
    return r.v119 + r.v7
}

sequence main(r rig) {
    stage open {
        i64(last(r)) -> r.out
    }
}

run := main(`+value+`out = a_out})

trig => run
`, nil, resolver)
		expression := MustBeOK(lo.Find(prog.Functions, func(f ir.Function) bool {
			return strings.HasPrefix(f.Key, "expression_")
		}))
		Expect(lo.Map(
			expression.Inputs,
			func(p types.Param, _ int) string { return p.Name },
		)).To(Equal([]string{"r.v7", "r.v119"}))
	})

	It("Should compile the example of the language specification", func(
		ctx SpecContext,
	) {
		prog := compileWithModules(ctx, `
struct tank {
    pt    chan f32,
    vlv   chan bool,
    limit f32,
}

tank_a := tank{pt = a_pt, vlv = a_vlv, limit = 300}

func shut(t tank) {
    t.vlv = false
}

sequence fill(t tank) {
    stage open {
        true -> t.vlv
        t.pt > t.limit => next
    }
    stage done {
        shut(t)
    }
}

a_run := fill(tank_a)
b_run := fill(tank{pt = b_pt, vlv = b_vlv, limit = 400})

start_a => a_run
start_b => b_run
`, nil, channelSymbols(map[string]channelDef{
			"start_a": {types.Bool(), 1048590},
			"start_b": {types.Bool(), 1048591},
			"a_pt":    {types.F32(), 1048592},
			"a_vlv":   {types.Bool(), 1048593},
			"b_pt":    {types.F32(), 1048594},
			"b_vlv":   {types.Bool(), 1048595},
		}))
		writes := func(key uint32) bool {
			return lo.ContainsBy(prog.Nodes, func(n ir.Node) bool {
				_, ok := n.Channels.Write[key]
				return ok
			})
		}
		Expect(writes(1048593)).To(BeTrue())
		Expect(writes(1048595)).To(BeTrue())
	})

	It("Should take the struct and the sequence that a module exports", func(
		ctx SpecContext,
	) {
		h := newModuleRuntimeHarness(ctx, `
import lib

func level(t lib.tank) f32 {
    return t.pt + t.limit
}

tank_a := lib.tank{pt = a_pt, out = a_out, limit = 300}
a_run := lib.fill(tank_a)

trig => a_run
i64(level(tank_a)) -> b_out
`, map[string]string{"lib": "export " + tankStruct[1:] + `
export sequence fill(t tank) {
    stage open {
        i64(t.pt + t.limit) -> t.out
    }
}
`}, resolver, digests...)
		defer h.Close(ctx)
		h.Ingest(trig, telem.NewSeriesV[uint8](1))
		for i := range 3 {
			h.Ingest(aPt, telem.NewSeriesV[float32](5))
			h.Tick(ctx, telem.TimeSpan(i+1)*telem.Millisecond)
			h.channelState.ClearReads()
		}
		out, _ := h.Flush()
		Expect(lastI64(out, aOut)).To(Equal(int64(305)))
		Expect(lastI64(out, bOut)).To(Equal(int64(305)))
	})

	It("Should give one error for a struct parameter with the name of a variable", func(
		ctx SpecContext,
	) {
		root := moduleRoot(nil, resolver)
		Expect(arc.CompileText(ctx, arc.Text{Raw: tankStruct + `
tank_a := tank{pt = a_pt, out = a_out, limit = 300}

func f(tank_a tank) f32 {
    return tank_a.limit
}
`}, root)).Error().To(MatchError(And(
			ContainSubstring("name tank_a conflicts"),
			Not(ContainSubstring("tank_a.limit")),
		)))
	})

	DescribeTable("Should reject",
		func(ctx SpecContext, source, want string) {
			const fill = `
struct pump {
    pt chan f32,
}

sequence fill(t tank) {
    stage open {
        i64(t.limit) -> t.out
    }
}
`
			root := moduleRoot(nil, resolver)
			Expect(
				arc.CompileText(ctx, arc.Text{Raw: tankStruct + fill + source}, root),
			).
				Error().
				To(MatchError(ContainSubstring(want)))
		},
		Entry(
			"a variable of a different struct",
			"p := pump{pt = a_pt}\nr := fill(p)",
			"argument for parameter 't' of sequence 'fill' must be a 'tank' struct",
		),
		Entry(
			"a value of a different struct",
			"r := fill(pump{pt = a_pt})",
			"argument for parameter 't' of sequence 'fill' must be a 'tank' struct",
		),
		Entry(
			"a channel for a struct parameter",
			"r := fill(a_pt)",
			"argument for parameter 't' of sequence 'fill' must be a 'tank' struct",
		),
		Entry(
			"no argument for a struct parameter",
			"r := fill()",
			"missing required argument: parameter 't' of sequence 'fill'",
		),
		Entry(
			"a struct value with no value for a field",
			"r := fill(tank{pt = a_pt, out = a_out})",
			"struct 'tank' needs a value for field 'limit'",
		),
		Entry(
			"a value for a chan field",
			"r := fill(tank{pt = 1, out = a_out, limit = 1})",
			"field 'pt' of struct 'tank' must be a channel",
		),
		Entry(
			"a default for a struct parameter",
			"stage hold(t tank = 1) {\n    i64(t.limit) -> t.out\n}",
			"struct parameter 't' cannot have a default",
		),
		Entry(
			"a parameter type that is not a struct",
			"stage hold(t a_pt) {\n    1 -> a_out\n}",
			"'a_pt' is not a struct",
		),
		Entry(
			"a write to a value field",
			"func f(t tank) {\n    t.limit = 5\n}",
			"cannot assign to 't.limit': a value field can only be read",
		),
		Entry(
			"a struct parameter as a value",
			"func f(t tank) f32 {\n    return t\n}",
			"'t' holds a struct, use one of its fields",
		),
		Entry(
			"a struct for a parameter that takes a value",
			"func g(x f32) f32 {\n    return x\n}\n"+
				"func f(t tank) f32 {\n    return g(t)\n}",
			"'t' holds a struct, use one of its fields",
		),
		Entry(
			"a struct variable for a chan parameter",
			"tank_a := tank{pt = a_pt, out = a_out, limit = 300}\n"+
				"func g(c chan f32) f32 {\n    return c\n}\n"+
				"func f() f32 {\n    return g(tank_a)\n}",
			"'tank_a' holds a struct, use one of its fields",
		),
		Entry(
			"a field that the struct does not have",
			"func f(t tank) f32 {\n    return t.size\n}",
			"struct 'tank' has no field 'size'",
		),
		Entry(
			"a struct as the type of a field",
			"struct site {\n    main tank,\n}",
			"field 'main' of struct 'site' cannot have the type 'tank'",
		),
		Entry(
			"a struct as a return type",
			"func f() tank {\n    return 1\n}",
			"a function cannot return the struct 'tank'",
		),
		Entry(
			"a second struct variable with one name",
			"a := tank{pt = a_pt, out = a_out, limit = 1}\n"+
				"a := tank{pt = a_pt, out = a_out, limit = 1}",
			"name a conflicts with existing variable",
		),
	)
})

// tankStruct declares a struct of a pressure channel, an output channel, and a limit.
const tankStruct = `
struct tank {
    pt    chan f32,
    out   chan i64,
    limit f32,
}
`

// tankChannels returns the symbols and the digests of a trigger channel and of the
// pressure and output channels of two tanks.
func tankChannels(
	trig, aPt, aOut, bPt, bOut uint32,
) ([]symbol.Symbol, []channels.Digest) {
	return channelSymbols(map[string]channelDef{
		"trig":  {types.U8(), int(trig)},
		"a_pt":  {types.F32(), int(aPt)},
		"a_out": {types.I64(), int(aOut)},
		"b_pt":  {types.F32(), int(bPt)},
		"b_out": {types.I64(), int(bOut)},
	}), []channels.Digest{
		{Key: trig, DataType: telem.Uint8T},
		{Key: aPt, DataType: telem.Float32T},
		{Key: aOut, DataType: telem.Int64T},
		{Key: bPt, DataType: telem.Float32T},
		{Key: bOut, DataType: telem.Int64T},
	}
}

// channelsOf returns the type and the channels of each node of prog, in order.
func channelsOf(prog arc.Program) []string {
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

// largeRig returns the declaration of a struct rig of 120 f32 fields and an out
// channel, and the start of a value of it that fills each f32 field.
func largeRig() (decl, value string) {
	var d, v strings.Builder
	d.WriteString("struct rig {\n")
	v.WriteString("rig{")
	for i := range 120 {
		fmt.Fprintf(&d, "    v%d f32,\n", i)
		fmt.Fprintf(&v, "v%d = %d, ", i, i)
	}
	return d.String(), v.String()
}
