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
	"maps"
	"slices"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc"
	"github.com/synnaxlabs/arc/stl/channels"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/telem"
)

var _ = Describe("Structs", func() {
	const (
		trig uint32 = 100
		aPt  uint32 = 101
		aOut uint32 = 102
		bPt  uint32 = 103
		bOut uint32 = 104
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
	const tank = `
struct tank {
    pt    chan f32
    out   chan i64
    limit f32
}
`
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
		h := newRuntimeHarness(ctx, tank+`
tank_a := tank{pt = a_pt, out = a_out, limit = 300}
tank_b := tank{pt = b_pt, out = b_out, limit = 2 * 25}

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
		h := newRuntimeHarness(ctx, tank+`
tank_a := tank{pt = a_pt, out = a_out, limit = 300}

sequence main {
    stage hold {
        i64(tank_a.limit) -> tank_a.out
    }
}

trig => main
`, resolver, digests...)
		defer h.Close(ctx)
		h.Ingest(trig, telem.NewSeriesV[uint8](1))
		Expect(lastI64(settle(ctx, h), aOut)).To(Equal(int64(300)))
	})

	It("Should give the nodes of the same program with no struct", func(
		ctx SpecContext,
	) {
		// channelsOf returns the type and the channels of each node, in order.
		channelsOf := func(prog arc.Program) []string {
			nodes := make([]string, 0, len(prog.IR.Nodes))
			for _, n := range prog.IR.Nodes {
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
		withStruct := compileWithModules(ctx, tank+`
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
`, map[string]string{"lib": "export " + tank[1:]}, resolver, digests...)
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
`, map[string]string{"cfg": tank + `
export tank_a := tank{pt = a_pt, out = a_out, limit = 2 * 150}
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
				tank,
				"not exported: 'tank'",
			),
			Entry(
				"a field of a struct variable that the module does not export",
				"import lib\n\nlib.tank_a.pt -> a_out",
				tank+"tank_a := tank{pt = a_pt, out = a_out, limit = 1}",
				"not exported: 'tank_a.pt'",
			),
			Entry(
				"a write to a field of the struct variable of a module",
				"import lib\n\ni64(trig) -> lib.tank_a.out",
				tank+"export tank_a := tank{pt = a_pt, out = a_out, limit = 1}",
				"cannot write to 'lib.tank_a.out'",
			),
			Entry(
				"a name that is no field of the struct variable of a module",
				"import lib\n\nlib.tank_a.size -> a_out",
				tank+"export tank_a := tank{pt = a_pt, out = a_out, limit = 1}",
				"struct 'tank' has no field 'size'",
			),
		)
	})
})
