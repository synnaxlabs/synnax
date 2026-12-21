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
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/stl/channels"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/telem"
)

var _ = Describe("Time groups", func() {
	// The outputs have no index, which the Core cannot make yet, so the digests are
	// built by hand.
	digests := []channels.Digest{
		{Key: 100, DataType: telem.Int32T},
		{Key: 200, DataType: telem.Float32T},
		{Key: 300, DataType: telem.Float32T},
	}
	syms := channelSymbols(map[string]channelDef{
		"x": {types.I32(), 100},
		"a": {types.F32(), 200},
		"b": {types.F32(), 300},
	})

	It("Should add the time of a merged port once", func(ctx SpecContext) {
		prog := compileWithModules(ctx, "v := f32(x) * 2.0\nv -> a\nv -> b", nil, syms)
		Expect(
			prog.TimeGroups,
		).To(Equal([]ir.TimeGroup{{Channels: []uint32{200, 300}}}))
		groups := outputGroups(prog, digests)
		Expect(groups).To(Equal([]channels.Group{
			{Channels: []uint32{100}},
			{Channels: []uint32{200, 300}},
		}))
		// The writer names the clock of a group with no index.
		groups[1].Clock = 900
		h := newGroupsHarness(ctx, prog, groups, digests...)
		defer h.Close(ctx)
		h.Step(ctx, 100, telem.NewSeriesV[int32](3))
		fr, _ := h.Flush()
		Expect(readAll[float32](fr, 200)).To(Equal([]float32{6}))
		Expect(readAll[float32](fr, 300)).To(Equal([]float32{6}))
		Expect(fr.Get(900).Len()).To(Equal(int64(1)))
	})

	It("Should keep the first sample when a division traps between two writes", func(
		ctx SpecContext,
	) {
		prog := compileWithModules(ctx, `
func f() {v i32} {
    a = 1
    b = f32(10 / v)
}
x -> f()
`, nil, syms)
		Expect(prog.TimeGroups).To(BeNil())
		h := newProgramHarness(ctx, prog, digests...)
		defer h.Close(ctx)
		h.Step(ctx, 100, telem.NewSeriesV[int32](0))
		fr, _ := h.Flush()
		Expect(readAll[float32](fr, 200)).To(Equal([]float32{1}))
		Expect(readAll[float32](fr, 300)).To(BeEmpty())
	})
})
