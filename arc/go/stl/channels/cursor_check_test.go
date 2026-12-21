// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package channels_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/graph"
	"github.com/synnaxlabs/arc/ir"
	rnode "github.com/synnaxlabs/arc/runtime/node"
	"github.com/synnaxlabs/arc/stl/channels"
	"github.com/synnaxlabs/arc/stl/testutil"
	. "github.com/synnaxlabs/arc/symbol/testutil"
	"github.com/synnaxlabs/arc/types"
	. "github.com/synnaxlabs/x/diagnostics/testutil"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("On source mark checks", func() {
	var (
		progState    *rnode.ProgramState
		channelState *channels.ProgramState
		src          rnode.Node
	)
	st := telem.NewAlignment
	BeforeEach(func(ctx SpecContext) {
		g := graph.Graph{
			Nodes:  []graph.Node{{Key: "s0"}},
			Inputs: map[string]msgpack.EncodedJSON{"s0": {"type": "on"}},
			Functions: []ir.Function{{
				Key: "on",
				Outputs: types.Params{
					{Name: ir.DefaultOutputParam, Type: types.F32()},
				},
			}},
		}
		inter, diagnostics := graph.Analyze(ctx, g, NewGraphRoot(nil))
		Expect(diagnostics).To(HaveNoDiagnostics())
		channelState = newState([]channels.Digest{
			{Key: 10, DataType: telem.Float32T, Index: 99},
		})
		progState = MustSucceed(rnode.New(inter))
		factory := MustSucceed(channels.NewHost(ctx, nil, channelState, nil))
		src = MustSucceed(factory.Create(rnode.Config{
			Node: ir.Node{
				Type: "on",
				Outputs: types.Params{
					{Name: ir.DefaultOutputParam, Type: types.F32()},
				},
				Inputs: types.Params{
					{Name: "channel", Type: types.U32(), Value: uint32(10)},
				},
			},
			State: progState.Node("s0"),
		}))
	})
	// write co-writes samples of channel 10 and their stamps on index 99.
	write := func(a telem.Alignment, values []float32, stamps ...telem.TimeStamp) {
		d := telem.NewSeriesV(values...)
		d.Alignment = a
		t := telem.NewSeriesV(stamps...)
		t.Alignment = a
		fr := telem.Frame[uint32]{}
		fr = fr.Append(99, t)
		fr = fr.Append(10, d)
		channelState.Ingest(clocked([]channels.Digest{{Key: 10, Index: 99}}, fr))
	}
	fires := func(ctx SpecContext) bool {
		f := false
		src.Next(rnode.Context{
			Context:       ctx,
			ReserveStamps: testutil.ReserveStamps(0),
			MarkChanged:   func(int) { f = true },
		})
		return f
	}
	expectFire := func(ctx SpecContext, values []float32, stamps ...telem.TimeStamp) {
		GinkgoHelper()
		Expect(fires(ctx)).To(BeTrue(), "%v must fire", values)
		Expect(*progState.Node("s0").Output(0)).To(MatchSeriesDataV(values...))
		Expect(*progState.Node("s0").OutputTime(0)).To(MatchSeriesDataV(stamps...))
	}
	reset := func(now telem.TimeStamp) {
		src.Reset(rnode.Context{Now: now})
	}

	It(
		"Should drop a repeated series of a stored session that follows a "+
			"stream-only session",
		func(ctx SpecContext) {
			write(st(telem.LeadingDomain, 0), []float32{1}, 100)
			expectFire(ctx, []float32{1}, 100)
			channelState.ClearReads()
			write(st(5, 0), []float32{2, 3}, 200, 300)
			expectFire(ctx, []float32{2, 3}, 200, 300)
			channelState.ClearReads()
			write(st(5, 0), []float32{2, 3}, 200, 300)
			Expect(fires(ctx)).To(BeFalse(),
				"the mark compares inside a stretch below a higher stretch")
		},
	)

	It(
		"Should move the mark to the end of a dropped series that overlaps it",
		func(ctx SpecContext) {
			write(st(5, 0), []float32{1, 2}, 100, 200)
			expectFire(ctx, []float32{1, 2}, 100, 200)
			channelState.ClearReads()
			write(st(5, 1), []float32{2, 3, 4}, 200, 300, 400)
			Expect(fires(ctx)).To(BeFalse(), "the series starts below the mark")
			channelState.ClearReads()
			write(st(5, 3), []float32{4, 5}, 400, 500)
			Expect(fires(ctx)).To(BeFalse(), "the dropped series moved the mark")
			channelState.ClearReads()
			write(st(5, 5), []float32{6}, 600)
			expectFire(ctx, []float32{6}, 600)
		},
	)

	It(
		"Should move the mark past the newest buffered series on a Reset",
		func(ctx SpecContext) {
			write(st(5, 0), []float32{1}, 100)
			expectFire(ctx, []float32{1}, 100)
			channelState.ClearReads()
			write(st(5, 1), []float32{2, 3}, 200, 300)
			reset(150)
			Expect(fires(ctx)).To(BeFalse())
			channelState.ClearReads()
			write(st(5, 2), []float32{3}, 300)
			Expect(fires(ctx)).To(BeFalse(), "the Reset moved the mark to 5:3")
			channelState.ClearReads()
			write(st(5, 3), []float32{4}, 400)
			expectFire(ctx, []float32{4}, 400)
		},
	)

	It(
		"Should move the mark past a series that the entry stamp drops",
		func(ctx SpecContext) {
			reset(1000)
			write(st(5, 0), []float32{1, 2}, 500, 600)
			Expect(fires(ctx)).To(BeFalse(), "every sample is before the entry")
			channelState.ClearReads()
			write(st(5, 1), []float32{2}, 1100)
			Expect(fires(ctx)).To(BeFalse(), "the dropped series moved the mark")
			channelState.ClearReads()
			write(st(5, 2), []float32{3}, 1200)
			expectFire(ctx, []float32{3}, 1200)
		},
	)
})
