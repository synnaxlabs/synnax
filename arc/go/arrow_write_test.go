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
	"fmt"
	"regexp"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc"
	"github.com/synnaxlabs/arc/analyzer/units"
	"github.com/synnaxlabs/arc/stl/channels"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("A write with an arrow in a function body", func() {
	const (
		trig  uint32 = 100
		x     uint32 = 101
		out   uint32 = 102
		count uint32 = 103
		press uint32 = 104
		path  uint32 = 105
		label uint32 = 106
		valve uint32 = 107
	)
	psi := types.F64()
	psi.Unit = MustBeOK(units.Resolve("psi"))
	resolver := channelSymbols(map[string]channelDef{
		"trig":       {types.U8(), int(trig)},
		"x":          {types.F64(), int(x)},
		"out":        {types.F64(), int(out)},
		"count":      {types.I32(), int(count)},
		"press":      {psi, int(press)},
		"rig.tank 1": {types.F64(), int(path)},
		"rig.level":  {types.F64(), 108},
		"label":      {types.String(), int(label)},
		"valve":      {types.Bool(), int(valve)},
	})
	digests := []channels.Digest{
		{Key: trig, DataType: telem.Uint8T},
		{Key: x, DataType: telem.Float64T},
		{Key: out, DataType: telem.Float64T},
		{Key: count, DataType: telem.Int32T},
		{Key: press, DataType: telem.Float64T},
		{Key: path, DataType: telem.Float64T},
		{Key: label, DataType: telem.StringT},
		{Key: valve, DataType: telem.BooleanT},
	}
	// A line `write(value, target)` of a source below becomes a write in either form.
	writes := regexp.MustCompile(`write\((.*), ([^,\n]+)\)\n`)
	compile := func(ctx SpecContext, src, form string) arc.Program {
		GinkgoHelper()
		return compileWithModules(
			ctx, writes.ReplaceAllString(src, form+"\n"), nil, resolver,
		)
	}

	// The Go and the C++ runtime run the same WASM, so equal programs write the same
	// samples in both.
	DescribeTable("Should compile to the program of the same write with '='",
		func(ctx SpecContext, src string) {
			arrow, assign := compile(ctx, src, "$1 -> $2"), compile(ctx, src, "$2 = $1")
			Expect(arrow.WASM).To(Equal(assign.WASM))
			Expect(arrow.TimeGroups).To(Equal(assign.TimeGroups))
			Expect(arrow.Authorities).To(Equal(assign.Authorities))
			Expect(arrow.Nodes).To(HaveLen(len(assign.Nodes)))
			written := 0
			for i, n := range arrow.Nodes {
				Expect(n.Type).To(Equal(assign.Nodes[i].Type))
				Expect(n.Channels).To(Equal(assign.Nodes[i].Channels))
				written += len(n.Channels.Write)
			}
			Expect(written).To(BeNumerically(">", 0))
		},
		Entry("a global channel", `
func f() {
    write(x * 2.0, out)
}
trig -> f()
`),
		Entry("a channel input", `
func f(c chan f64) {
    write(x + 1.0, c)
}
trig -> f(c=out)
`),
		Entry("a quoted channel name", `
func f() {
    write(x, 'rig.tank 1')
}
trig -> f()
`),
		Entry("a dotted channel name", `
func f() {
    write(1.5, rig.level)
}
trig -> f()
`),
		Entry("a channel field of a struct", `
struct tank { vlv chan bool, limit f64 }
tank_a := tank{vlv = valve, limit = 3.0}
func f(t tank) {
    write(x > t.limit, t.vlv)
}
trig -> f(t=tank_a)
`),
		Entry("a channel field of a top-level struct variable", `
struct tank { vlv chan bool }
tank_a := tank{vlv = valve}
func f() {
    write(true, tank_a.vlv)
}
trig -> f()
`),
		Entry("a local alias of a channel", `
func f() {
    c := out
    write(x, c)
}
trig -> f()
`),
		Entry("a local alias of a channel input", `
func f(c chan f64) {
    d := c
    write(x, d)
}
trig -> f(c=out)
`),
		Entry("a top-level alias of a channel", `
c := out
func f() {
    write(x, c)
}
trig -> f()
`),
		Entry("a literal that converts to the type of the channel", `
func f() {
    write(3, out)
}
trig -> f()
`),
		Entry("a string", `
func f() {
    write("open", label)
}
trig -> f()
`),
		Entry("a value in another unit", `
func f() {
    write(2bar, press)
}
trig -> f()
`),
		Entry("several writes of several channels", `
authority (
    out 200
)
func f() {
    write(x, out)
    write(1, count)
    write(true, valve)
    write(-x, out)
}
trig -> f()
`),
		Entry("a write in each branch and in a loop", `
func f() {
    if x > 1.0 {
        write(1.0, out)
    } else {
        for i := range(3) {
            write(f64(i), out)
        }
    }
}
trig -> f()
`),
		Entry("a write in a function that a function calls", `
func g(c chan f64) {
    write(x, c)
}
func f() {
    g(out)
}
trig -> f()
`),
	)

	run := func(ctx SpecContext, body string) telem.Frame[uint32] {
		GinkgoHelper()
		h := newRuntimeHarness(
			ctx, fmt.Sprintf("func f() {\n%s\n}\ntrig -> f()\n", body),
			resolver, digests...,
		)
		defer h.Close(ctx)
		h.Ingest(x, telem.NewSeriesV(4.0))
		h.Ingest(trig, telem.NewSeriesV[uint8](1))
		h.Tick(ctx, telem.Millisecond)
		fr, _ := h.Flush()
		return fr
	}

	It("Should write each value in order", func(ctx SpecContext) {
		fr := run(ctx, "x * 2.0 -> out\n-x -> out\n(x) -> out")
		Expect(readAll[float64](fr, out)).To(Equal([]float64{8, -4, 4}))
	})

	It("Should start a new statement after the target", func(ctx SpecContext) {
		fr := run(ctx, "1.0 -> out\n-1 -> count\n[7, 8][1] -> count")
		Expect(readAll[float64](fr, out)).To(Equal([]float64{1}))
		Expect(readAll[int32](fr, count)).To(Equal([]int32{-1, 8}))
	})

	It("Should write a negative value under a call", func(ctx SpecContext) {
		h := newRuntimeHarness(
			ctx,
			"func five() f64 {\nreturn 5.0\n}\n"+
				"func f() {\nfive()\n-1.0 -> out\nfive()\n[7, 8][1] -> count\n}\ntrig -> f()\n",
			resolver, digests...,
		)
		defer h.Close(ctx)
		h.Ingest(trig, telem.NewSeriesV[uint8](1))
		h.Tick(ctx, telem.Millisecond)
		fr, _ := h.Flush()
		Expect(readAll[float64](fr, out)).To(Equal([]float64{-1}))
		Expect(readAll[int32](fr, count)).To(Equal([]int32{8}))
	})

	It("Should write a channel field of a struct parameter", func(ctx SpecContext) {
		h := newRuntimeHarness(
			ctx,
			"struct tank { cmd chan f64, gain f64 }\n"+
				"tank_a := tank{cmd = out, gain = 2.0}\n"+
				"func f(t tank) {\nx * t.gain -> t.cmd\n-1.0 -> t.cmd\n}\n"+
				"trig -> f(t=tank_a)\n",
			resolver, digests...,
		)
		defer h.Close(ctx)
		h.Ingest(x, telem.NewSeriesV(4.0))
		h.Ingest(trig, telem.NewSeriesV[uint8](1))
		h.Tick(ctx, telem.Millisecond)
		fr, _ := h.Flush()
		Expect(readAll[float64](fr, out)).To(Equal([]float64{8, -1}))
	})

	// Old programs hold this, so a stage keeps its reading.
	It("Should continue a call with the next line in a stage", func(ctx SpecContext) {
		h := newRuntimeHarness(
			ctx,
			"func five() f64 {\nreturn 5.0\n}\n"+
				"trig => main()\nstage main() {\nfive()\n-1.0 -> out\n}\n",
			resolver, digests...,
		)
		defer h.Close(ctx)
		h.Ingest(trig, telem.NewSeriesV[uint8](1))
		h.Tick(ctx, telem.Millisecond)
		fr, _ := h.Flush()
		Expect(readAll[float64](fr, out)).To(Equal([]float64{4}))
	})

	It("Should end a statement before a write that starts with '-' or '['", func(
		ctx SpecContext,
	) {
		fr := run(ctx, "y := x\n-1 -> count\nz := x\n[7, 8][1] -> count\ny + z -> out")
		Expect(readAll[int32](fr, count)).To(Equal([]int32{-1, 8}))
		Expect(readAll[float64](fr, out)).To(Equal([]float64{8}))
	})
})
