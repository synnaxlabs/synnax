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

	DescribeTable("Should write to the new channel",
		func(ctx SpecContext, source string, steps []uint32, a, b, c []uint8) {
			Expect(run(ctx, source, steps...)).To(Equal([][]uint8{a, b, c}))
		},
		Entry("after the assignment", `
			stage hold() {
				o := a_out
				o = b_out
				2 -> o
			}
			start_cmd => hold()`,
			[]uint32{start}, nil, []uint8{2}, nil),
		Entry("before the assignment", `
			stage hold() {
				o := a_out
				2 -> o
				o = b_out
			}
			start_cmd => hold()`,
			[]uint32{start}, nil, []uint8{2}, nil),
		Entry("after two assignments", `
			stage hold() {
				o := a_out
				o = b_out
				o = c_out
				2 -> o
			}
			start_cmd => hold()`,
			[]uint32{start}, nil, nil, []uint8{2}),
		Entry("of a variable of the sequence", `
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
		Entry("on each entry of the stage", `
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
		Entry("in a body that a condition starts", `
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
		Entry("in a body that runs with its stage", `
			stage hold() {
				o := a_out
				stage {
					2 -> o
				}
				o = b_out
			}
			start_cmd => hold()`,
			[]uint32{start}, nil, []uint8{2}, nil),
		Entry("before a body that runs with its stage and has the assignment", `
			stage hold() {
				o := a_out
				2 -> o
				stage {
					o = b_out
				}
			}
			start_cmd => hold()`,
			[]uint32{start}, nil, []uint8{2}, nil),
		Entry("between two bodies that each have an assignment", `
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
			[]uint32{start}, nil, []uint8{2}, []uint8{3}),
		Entry("of a body that declares the alias", `
			stage hold() {
				stage {
					o := a_out
					2 -> o
					o = b_out
				}
			}
			start_cmd => hold()`,
			[]uint32{start}, nil, []uint8{2}, nil),
		Entry("through one of two aliases of a channel", `
			stage hold() {
				o := a_out
				p := a_out
				o = b_out
				2 -> o
				3 -> p
			}
			start_cmd => hold()`,
			[]uint32{start}, []uint8{3}, []uint8{2}, nil),
		Entry("from a function with a channel parameter", `
			func put(target chan u8) {
				target = 2
			}
			stage hold() {
				o := a_out
				1 -> put(o)
				o = b_out
			}
			start_cmd => hold()`,
			[]uint32{start}, nil, []uint8{2}, nil),
		Entry("from an expression", `
			stage hold() {
				o := a_out
				o = b_out
				u8(2) -> o
			}
			start_cmd => hold()`,
			[]uint32{start}, nil, []uint8{2}, nil),
		Entry("from a channel", `
			stage hold() {
				o := a_out
				o = b_out
				sensor -> o
			}
			start_cmd => hold()`,
			[]uint32{start, sensor}, nil, []uint8{1}, nil),
		Entry("in a flat sequence", `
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
		Entry("when the stage changes the alias", `
			func put(target chan u8) {
				target = 2
			}
			stage hold() {
				o := a_out
				put(o)
				o = b_out
			}
			start_cmd => hold()`,
			[]uint32{start}, nil, []uint8{2}),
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
					1 -> copy(i, a_out)
					i = sensor_b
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
