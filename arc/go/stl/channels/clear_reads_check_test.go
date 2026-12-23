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

var _ = Describe("ClearReads checks of the time that a late series needs", func() {
	var (
		progState    *rnode.ProgramState
		channelState *channels.ProgramState
		sources      map[string]rnode.Node
	)
	st := telem.NewAlignment
	// Channel 10 is on clock 99, and channel 11 is on clock 98. No group names a clock,
	// as for a channel that the program only reads.
	clocks := map[uint32]uint32{10: 99, 11: 98}
	BeforeEach(func(ctx SpecContext) {
		on := msgpack.EncodedJSON{"type": "on"}
		g := graph.Graph{
			Nodes:  []graph.Node{{Key: "s0"}, {Key: "s1"}},
			Inputs: map[string]msgpack.EncodedJSON{"s0": on, "s1": on},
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
			{Key: 10, DataType: telem.Float32T},
			{Key: 11, DataType: telem.Float32T},
		})
		progState = MustSucceed(rnode.New(inter))
		factory := MustSucceed(channels.NewHost(ctx, nil, channelState, nil))
		sources = make(map[string]rnode.Node, 2)
		for node, key := range map[string]uint32{"s0": 10, "s1": 11} {
			sources[node] = MustSucceed(factory.Create(rnode.Config{
				Node: ir.Node{
					Type: "on",
					Outputs: types.Params{
						{Name: ir.DefaultOutputParam, Type: types.F32()},
					},
					Inputs: types.Params{
						{Name: "channel", Type: types.U32(), Value: key},
					},
				},
				State: progState.Node(node),
			}))
		}
	})
	// ingest gives the state one series of key at alignment a.
	ingest := func(key uint32, a telem.Alignment, s telem.Series) {
		s.Alignment = a
		fr := telem.Frame[uint32]{}
		fr = fr.Append(key, s)
		channelState.Ingest(clocked(clocks, fr))
	}
	expectFire := func(ctx SpecContext, node string, value float32, at telem.TimeStamp) {
		GinkgoHelper()
		fired := false
		sources[node].Next(rnode.Context{
			Context:       ctx,
			ReserveStamps: testutil.ReserveStamps(0),
			MarkChanged:   func(int) { fired = true },
		})
		Expect(fired).To(BeTrue(), "%s must fire on %v", node, value)
		Expect(*progState.Node(node).Output(0)).To(MatchSeriesDataV(value))
		Expect(*progState.Node(node).OutputTime(0)).To(MatchSeriesDataV(at))
	}

	It("Should keep a time series that holds a late series and more samples",
		func(ctx SpecContext) {
			// Clock 99 stamps two samples, and channel 10 gets only the second.
			ingest(99, st(5, 0), telem.NewSeriesV[telem.TimeStamp](100, 200))
			ingest(10, st(5, 1), telem.NewSeriesV[float32](2))
			channelState.ClearReads()
			// The clock moves on before channel 10 does.
			ingest(99, st(5, 2), telem.NewSeriesV[telem.TimeStamp](300))
			channelState.ClearReads()
			expectFire(ctx, "s0", 2, 200)
		},
	)

	It("Should keep the time of a late series on each of two clocks",
		func(ctx SpecContext) {
			ingest(99, st(5, 0), telem.NewSeriesV[telem.TimeStamp](100))
			ingest(10, st(5, 0), telem.NewSeriesV[float32](1))
			ingest(98, st(6, 0), telem.NewSeriesV[telem.TimeStamp](1000))
			ingest(11, st(6, 0), telem.NewSeriesV[float32](2))
			channelState.ClearReads()
			// Each clock moves on before its channel does. The newest series of each
			// clock
			// has the alignment of the late series of the other clock.
			ingest(99, st(6, 0), telem.NewSeriesV[telem.TimeStamp](200))
			ingest(98, st(5, 0), telem.NewSeriesV[telem.TimeStamp](2000))
			channelState.ClearReads()
			expectFire(ctx, "s0", 1, 100)
			expectFire(ctx, "s1", 2, 1000)
		},
	)
})
