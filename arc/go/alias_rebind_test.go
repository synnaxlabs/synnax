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
	"maps"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/stl/channels"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/telem"
)

var _ = Describe("Channel alias that a stage points at another channel", func() {
	const (
		start  = 100
		again  = 101
		sensor = 102
		sensB  = 103
		aOut   = 201
		bOut   = 202
		cOut   = 203
	)
	resolver := channelSymbols(map[string]channelDef{
		"start_cmd": {types.U8(), start},
		"again":     {types.U8(), again},
		"sensor":    {types.U8(), sensor},
		"sensor_b":  {types.U8(), sensB},
		"a_out":     {types.U8(), aOut},
		"b_out":     {types.U8(), bOut},
		"c_out":     {types.U8(), cOut},
	})
	// run sends 1 to each key of steps in turn and returns the values written to a_out,
	// b_out and c_out.
	run := func(ctx SpecContext, source string, steps ...uint32) [][]uint8 {
		GinkgoHelper()
		h := newRuntimeHarness(ctx, source, resolver,
			channels.Digest{Key: aOut, DataType: telem.Uint8T},
			channels.Digest{Key: bOut, DataType: telem.Uint8T},
			channels.Digest{Key: cOut, DataType: telem.Uint8T},
		)
		defer h.Close(ctx)
		written := make([][]uint8, 3)
		for _, key := range steps {
			h.Ingest(key, telem.NewSeriesV[uint8](1))
			for range 5 {
				h.Tick(ctx, telem.Millisecond)
				h.channelState.ClearReads()
			}
			out, _ := h.Flush()
			for i := range written {
				for _, s := range out.Get(uint32(aOut + i)).Series {
					written[i] = append(written[i], s.Unmarshal[uint8]()...)
				}
			}
		}
		return written
	}

	DescribeTable("Should make the lines of a stage take effect in order",
		func(ctx SpecContext, source string, steps []uint32, a, b, c []uint8) {
			Expect(run(ctx, source, steps...)).To(Equal([][]uint8{a, b, c}))
		},
		Entry("a write below the assignment", `
			stage hold() {
				o := a_out
				o = b_out
				2 -> o
			}
			start_cmd => hold()`,
			[]uint32{start}, nil, []uint8{2}, nil),
		Entry("a write above the assignment", `
			stage hold() {
				o := a_out
				2 -> o
				o = b_out
			}
			start_cmd => hold()`,
			[]uint32{start}, []uint8{2}, nil, nil),
		Entry("a write below two assignments", `
			stage hold() {
				o := a_out
				o = b_out
				o = c_out
				2 -> o
			}
			start_cmd => hold()`,
			[]uint32{start}, nil, nil, []uint8{2}),
		Entry("an assignment to a variable of the sequence", `
			sequence main() {
				o := a_out
				stage one {
					1 -> o
					again => next
				}
				stage two {
					o = b_out
					2 -> o
				}
			}
			start_cmd => main()`,
			[]uint32{start, again}, []uint8{1}, []uint8{2}, nil),
		Entry("each entry of the stage", `
			sequence main() {
				stage hold {
					o := a_out
					o = b_out
					2 -> o
					again => next
				}
				stage rest {
					sensor => hold
				}
			}
			start_cmd => main()`,
			[]uint32{start, again, sensor}, nil, []uint8{2, 2}, nil),
		Entry("a body that a condition starts", `
			stage hold() {
				o := a_out
				1 -> o
				sensor => stage {
					o = b_out
					2 -> o
				}
			}
			start_cmd => hold()`,
			[]uint32{start, sensor}, []uint8{1}, []uint8{2}, nil),
		Entry("a write in a body above the assignment", `
			stage hold() {
				o := a_out
				stage {
					2 -> o
				}
				o = b_out
			}
			start_cmd => hold()`,
			[]uint32{start}, []uint8{2}, nil, nil),
		Entry("a write above a body that has the assignment", `
			stage hold() {
				o := a_out
				2 -> o
				stage {
					o = b_out
				}
			}
			start_cmd => hold()`,
			[]uint32{start}, []uint8{2}, nil, nil),
		Entry("two bodies that each have an assignment", `
			stage hold() {
				o := a_out
				p := a_out
				stage {
					o = b_out
					3 -> p
				}
				stage {
					p = c_out
					2 -> o
				}
			}
			start_cmd => hold()`,
			[]uint32{start}, []uint8{3}, []uint8{2}, nil),
		Entry("a body that declares the alias", `
			stage hold() {
				stage {
					o := a_out
					2 -> o
					o = b_out
				}
			}
			start_cmd => hold()`,
			[]uint32{start}, []uint8{2}, nil, nil),
		Entry("one of two aliases of a channel", `
			stage hold() {
				o := a_out
				p := a_out
				o = b_out
				2 -> o
				3 -> p
			}
			start_cmd => hold()`,
			[]uint32{start}, []uint8{3}, []uint8{2}, nil),
		Entry("a function call above the assignment", `
			func put(target chan u8) {
				target = 2
			}
			stage hold() {
				o := a_out
				1 -> put(o)
				o = b_out
			}
			start_cmd => hold()`,
			[]uint32{start}, []uint8{2}, nil, nil),
		Entry("an expression below the assignment", `
			stage hold() {
				o := a_out
				o = b_out
				u8(2) -> o
			}
			start_cmd => hold()`,
			[]uint32{start}, nil, []uint8{2}, nil),
		Entry("a channel below the assignment", `
			stage hold() {
				o := a_out
				o = b_out
				sensor -> o
			}
			start_cmd => hold()`,
			[]uint32{start, sensor}, nil, []uint8{1}, nil),
		Entry("a write above, between and below two assignments", `
			stage hold() {
				o := a_out
				u8(1) -> o
				o = b_out
				u8(2) -> o
				o = c_out
				u8(3) -> o
			}
			start_cmd => hold()`,
			[]uint32{start}, []uint8{1}, []uint8{2}, []uint8{3}),
		Entry("an expression above the assignment", `
			stage hold() {
				o := a_out
				u8(2) -> o
				o = b_out
			}
			start_cmd => hold()`,
			[]uint32{start}, []uint8{2}, nil, nil),
		Entry("a function call below the assignment", `
			func put(target chan u8) {
				target = 2
			}
			stage hold() {
				o := a_out
				o = b_out
				1 -> put(o)
			}
			start_cmd => hold()`,
			[]uint32{start}, nil, []uint8{2}, nil),
		Entry("a channel above the assignment", `
			stage hold() {
				o := a_out
				sensor -> o
				o = b_out
			}
			start_cmd => hold()`,
			[]uint32{start, sensor}, nil, []uint8{1}, nil),
		Entry("a body that a constant starts above the assignment", `
			stage hold() {
				o := a_out
				1 => stage {
					u8(2) -> o
				}
				o = b_out
			}
			start_cmd => hold()`,
			[]uint32{start}, []uint8{2}, nil, nil),
		Entry("a body two stages deep that has the assignment", `
			stage hold() {
				o := a_out
				u8(2) -> o
				stage {
					stage {
						o = b_out
					}
				}
				u8(3) -> o
			}
			start_cmd => hold()`,
			[]uint32{start}, []uint8{2}, []uint8{3}, nil),
		Entry("a chain of calls above the assignment", `
			func add() {v u8} u8 {
				return v + 1
			}
			stage hold() {
				o := a_out
				u8(1) -> add() -> add() -> o
				o = b_out
			}
			start_cmd => hold()`,
			[]uint32{start}, []uint8{3}, nil, nil),
		Entry("a write in a body below the assignment", `
			stage hold() {
				o := a_out
				o = b_out
				stage {
					u8(2) -> o
				}
			}
			start_cmd => hold()`,
			[]uint32{start}, nil, []uint8{2}, nil),
		Entry("a body that writes above a body that has the assignment", `
			stage hold() {
				o := a_out
				stage {
					u8(2) -> o
				}
				stage {
					o = b_out
				}
			}
			start_cmd => hold()`,
			[]uint32{start}, []uint8{2}, nil, nil),
		Entry("a body that writes below a body that has the assignment", `
			stage hold() {
				o := a_out
				stage {
					o = b_out
				}
				stage {
					u8(2) -> o
				}
			}
			start_cmd => hold()`,
			[]uint32{start}, nil, []uint8{2}, nil),
		Entry("a body that a constant starts below the assignment", `
			stage hold() {
				o := a_out
				o = b_out
				1 => stage {
					u8(2) -> o
				}
			}
			start_cmd => hold()`,
			[]uint32{start}, nil, []uint8{2}, nil),
		Entry("a constant above, between and below two assignments", `
			stage hold() {
				o := a_out
				1 -> o
				o = b_out
				2 -> o
				o = c_out
				3 -> o
			}
			start_cmd => hold()`,
			[]uint32{start}, []uint8{1}, []uint8{2}, []uint8{3}),
		Entry("a copy of the alias above the assignment", `
			stage hold() {
				o := a_out
				p := o
				u8(2) -> p
				o = b_out
			}
			start_cmd => hold()`,
			[]uint32{start}, []uint8{2}, nil, nil),
		Entry("a flat sequence", `
			sequence main() {
				o := a_out
				o = b_out
				2 -> o
			}
			start_cmd => main()`,
			[]uint32{start}, nil, []uint8{2}, nil),
	)

	DescribeTable("Should run a call with no trigger once each time its stage starts",
		func(ctx SpecContext, source string, steps []uint32, a, b []uint8) {
			Expect(run(ctx, source, steps...)).To(Equal([][]uint8{a, b, nil}))
		},
		Entry("above a line that changes the alias", `
			func put(target chan u8) {
				target = 2
			}
			stage hold() {
				o := a_out
				put(o)
				o = b_out
			}
			start_cmd => hold()`,
			[]uint32{start}, []uint8{2}, nil),
		Entry("below a line that changes the alias", `
			func put(target chan u8) {
				target = 3
			}
			stage hold() {
				o := a_out
				o = b_out
				put(o)
			}
			start_cmd => hold()`,
			[]uint32{start}, nil, []uint8{3}),
		Entry("below a write and a line that changes the alias", `
			func put(target chan u8) {
				target = 3
			}
			stage hold() {
				o := a_out
				u8(2) -> o
				o = b_out
				put(o)
			}
			start_cmd => hold()`,
			[]uint32{start}, []uint8{2}, []uint8{3}),
		Entry("on each entry, above a line that changes the alias", `
			func put(target chan u8) {
				target = 3
			}
			sequence main() {
				stage hold {
					o := a_out
					put(o)
					o = b_out
					again => next
				}
				stage rest {
					sensor => hold
				}
			}
			start_cmd => main()`,
			[]uint32{start, again, sensor}, []uint8{3, 3}, nil),
		Entry("on each entry, below a line that changes the alias", `
			func put(target chan u8) {
				target = 3
			}
			sequence main() {
				stage hold {
					o := a_out
					o = b_out
					put(o)
					again => next
				}
				stage rest {
					sensor => hold
				}
			}
			start_cmd => main()`,
			[]uint32{start, again, sensor}, nil, []uint8{3, 3}),
		Entry("when an earlier step changes the alias", `
			func put(target chan u8) {
				target = 2
			}
			sequence main() {
				o := a_out
				o = b_out
				stage hold {
					put(o)
				}
			}
			start_cmd => main()`,
			[]uint32{start}, nil, []uint8{2}),
		Entry("when a condition changes the alias later", `
			func put(target chan u8) {
				target = 2
			}
			stage hold() {
				o := a_out
				put(o)
				sensor => stage {
					o = b_out
				}
			}
			start_cmd => hold()`,
			[]uint32{start, sensor}, []uint8{2}, nil),
		Entry("on each entry of the stage", `
			func put(target chan u8) {
				target = 2
			}
			sequence main() {
				o := a_out
				stage hold {
					put(o)
					again => next
				}
				stage rest {
					o = b_out
					sensor => hold
				}
			}
			start_cmd => main()`,
			[]uint32{start, again, sensor}, []uint8{2}, []uint8{2}),
		Entry("when the channel is a field of a struct", `
			struct valves {
				out chan u8,
			}
			v := valves{out = a_out}
			func put(target chan u8) {
				target = 2
			}
			stage hold() {
				put(v.out)
			}
			start_cmd => hold()`,
			[]uint32{start}, []uint8{2}, nil),
	)

	It("Should run a call that reads an alias on each sample of the new channel", func(
		ctx SpecContext,
	) {
		Expect(run(ctx, `
			func copy(from chan u8, to chan u8) {
				to = from + 1
			}
			stage hold() {
				i := sensor
				copy(i, a_out)
				i = sensor_b
			}
			start_cmd => hold()`, start, sensB, sensor, sensB)).
			To(Equal([][]uint8{{2, 2}, nil, nil}))
	})

	It(
		"Should send no sample to the earlier channel when one comes as the stage starts",
		func(ctx SpecContext) {
			h := newRuntimeHarness(ctx, `
				stage hold() {
					o := a_out
					sensor -> o
					o = b_out
				}
				start_cmd => hold()`, resolver,
				channels.Digest{Key: aOut, DataType: telem.Uint8T},
				channels.Digest{Key: bOut, DataType: telem.Uint8T},
			)
			defer h.Close(ctx)
			h.Ingest(sensor, telem.NewSeriesV[uint8](4))
			h.Ingest(start, telem.NewSeriesV[uint8](1))
			for range 5 {
				h.Tick(ctx, telem.Millisecond)
				h.channelState.ClearReads()
			}
			h.Ingest(sensor, telem.NewSeriesV[uint8](5))
			h.Tick(ctx, telem.Millisecond)
			out, _ := h.Flush()
			Expect(out.Get(aOut).Series).To(BeEmpty())
			Expect(out.Get(bOut).Series).To(HaveLen(1))
			Expect(out.Get(bOut).Series[0].Unmarshal[uint8]()).To(Equal([]uint8{5}))
		},
	)

	It("Should read from the new channel", func(ctx SpecContext) {
		Expect(run(ctx, `
			func copy(from chan u8, to chan u8) {trig u8} {
				to = from + 1
			}
			sequence main() {
				i := sensor
				stage one {
					again => next
				}
				stage two {
					i = sensor_b
					1 -> copy(i, a_out)
				}
			}
			start_cmd => main()`, start, sensB, again)).
			To(Equal([][]uint8{{2}, nil, nil}))
	})

	It("Should declare a write to each channel that the alias names", func(
		ctx SpecContext,
	) {
		prog := compileWithModules(ctx, `
			stage hold() {
				o := a_out
				o = b_out
				2 -> o
			}
			start_cmd => hold()`, nil, resolver)
		writes := map[uint32]string{}
		for _, n := range prog.Nodes {
			maps.Copy(writes, n.Channels.Write)
		}
		Expect(writes).To(SatisfyAll(
			HaveLen(2), HaveKey(uint32(aOut)), HaveKey(uint32(bOut)),
		))
	})
})
