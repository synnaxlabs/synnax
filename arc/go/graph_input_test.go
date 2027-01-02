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
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc"
	"github.com/synnaxlabs/arc/graph"
	"github.com/synnaxlabs/arc/ir"
	. "github.com/synnaxlabs/arc/symbol/testutil"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// A graph that came as JSON holds each number as a float64.
var _ = Describe("The input values of a graph", func() {
	// scaled returns a graph that writes pressure * gain + offset > 0 to fault.
	scaled := func(gain, offset any) graph.Graph {
		g := textGraph(
			[]textGraphNode{
				{key: "p", typ: "on", params: map[string]any{"channel": 1.0}},
				{key: "f", typ: "above", params: map[string]any{
					"gain": gain, "offset": offset,
				}},
				{key: "w", typ: "write", params: map[string]any{"channel": 4.0}},
			},
			[4]string{"p", "output", "f", "x"},
			[4]string{"f", "output", "w", "input"},
		)
		g.Functions = []ir.Function{{
			Key: "above",
			Inputs: types.Params{
				{Name: "x", Type: types.F32()},
				{Name: "gain", Type: types.F32()},
				{Name: "offset", Type: types.I32()},
			},
			Outputs: types.Params{{Name: ir.DefaultOutputParam, Type: types.Bool()}},
			Body:    ir.Body{Raw: "{ return x * gain + f32(offset) > 0 }"},
		}}
		return g
	}

	It("Should reach a function in the type of each param", func(ctx SpecContext) {
		prog := MustSucceed(
			arc.CompileGraph(ctx, scaled(0.5, -10.0), NewGraphRoot(textGraphChannels)),
		)
		out := run(ctx, prog, []textGraphStep{
			{pressureKey, telem.NewSeriesV[float32](19)},
			{pressureKey, telem.NewSeriesV[float32](21)},
		})
		Expect(out[0]).To(HaveKeyWithValue(uint32(faultKey), []byte{0}))
		Expect(out[1]).To(HaveKeyWithValue(uint32(faultKey), []byte{1}))
	})

	DescribeTable(
		"Should fail to compile when a param cannot hold its value",
		func(ctx SpecContext, gain, offset any, message, input string) {
			Expect(arc.CompileGraph(
				ctx, scaled(gain, offset), NewGraphRoot(textGraphChannels),
			)).Error().To(SatisfyAll(
				MatchError(ContainSubstring(message)),
				MatchError(ContainSubstring("input '"+input+"' of node 'f'")),
			))
		},
		Entry(
			"out of range",
			0.5,
			3e9,
			"value 3000000000 out of range for i32",
			"offset",
		),
		Entry("a fraction", 0.5, 1.5, "cannot convert non-integer float 1.5", "offset"),
		Entry("text", "fast", 0.0, `cannot use "fast" as f32`, "gain"),
	)
})
