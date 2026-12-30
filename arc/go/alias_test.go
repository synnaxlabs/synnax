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
	"github.com/synnaxlabs/arc/stl/channels"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/telem"
)

var _ = Describe("Channel aliases in functions", func() {
	// A key above the count of local symbols is never the ID of a variable.
	const (
		trig uint32 = 1048577
		pt   uint32 = 1048578
		out  uint32 = 1048579
	)
	resolver := channelSymbols(map[string]channelDef{
		"trig": {types.U8(), int(trig)},
		"pt":   {types.F32(), int(pt)},
		"out":  {types.I64(), int(out)},
	})
	digests := []channels.Digest{
		{Key: trig, DataType: telem.Uint8T},
		{Key: pt, DataType: telem.Float32T},
		{Key: out, DataType: telem.Int64T},
	}
	// run triggers the stage of source, with a new pressure in each cycle, and returns
	// each value that it writes.
	run := func(ctx SpecContext, source string) []int64 {
		GinkgoHelper()
		h := newRuntimeHarness(ctx, source, resolver, digests...)
		defer h.Close(ctx)
		h.Ingest(trig, telem.NewSeriesV[uint8](1))
		for i, pressure := range []float32{5, 6, 7} {
			h.Ingest(pt, telem.NewSeriesV(pressure))
			h.Tick(ctx, telem.TimeSpan(i+1)*telem.Millisecond)
			h.channelState.ClearReads()
		}
		fr, _ := h.Flush()
		return readAll[int64](fr, out)
	}

	DescribeTable("Should not run again for a channel that it only writes",
		func(ctx SpecContext, param, declaration, arg string) {
			Expect(run(ctx, `
func send(`+param+`) {
    `+declaration+`
    alias = 5
}

stage hold() {
    send(`+arg+`)
}

trig > 0 => hold()
`)).To(Equal([]int64{5}))
		},
		Entry("a parameter", "target chan i64", "alias := target", "out"),
		Entry("a parameter with a type",
			"target chan i64", "alias chan i64 := target", "out"),
		Entry("a channel with a type", "", "alias chan i64 := out", ""),
	)

	DescribeTable("Should run again for a channel that it reads",
		func(ctx SpecContext, body string) {
			Expect(run(ctx, `
func send(source chan f32) {
    `+body+`
    out = i64(alias)
}

stage hold() {
    send(pt)
}

trig > 0 => hold()
`)).To(ContainElements(int64(6), int64(7)))
		},
		Entry("through an alias", "alias := source"),
		Entry("through an alias with a type", "alias chan f32 := source"),
		Entry("into a value", "alias f32 := source"),
	)
})
