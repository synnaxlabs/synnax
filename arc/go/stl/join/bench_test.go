// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package join_test

import (
	"context"
	"testing"

	"github.com/synnaxlabs/arc/graph"
	"github.com/synnaxlabs/arc/runtime/node"
	"github.com/synnaxlabs/arc/stl/join"
	. "github.com/synnaxlabs/arc/symbol/testutil"
	"github.com/synnaxlabs/x/telem"
)

// liveJoin returns a live join node of two float64 inputs, with its program's state and
// its clock.
func liveJoin(b *testing.B) (node.Node, *node.ProgramState, *telem.TimeStamp) {
	b.Helper()
	ctx := context.Background()
	inputs := floats(2)
	root := NewGraphRoot(nil, *join.Symbol(inputs, []bool{false, false}, 0))
	analyzed, diagnostics := graph.Analyze(ctx, joinGraph(inputs), root)
	if !diagnostics.Ok() {
		b.Fatal(diagnostics.String())
	}
	state, err := node.New(analyzed)
	if err != nil {
		b.Fatal(err)
	}
	now := new(telem.TimeStamp)
	host, err := join.NewHost(join.Config{
		Live: true,
		Now:  func() telem.TimeStamp { return *now },
	})
	if err != nil {
		b.Fatal(err)
	}
	n, err := host.Create(node.Config{
		Node:  analyzed.Nodes.Get("join"),
		State: state.Node("join"),
	})
	if err != nil {
		b.Fatal(err)
	}
	return n, state, now
}

// BenchmarkLive joins a 1 kHz primary, in frames of 40 samples, with a 1 Hz input. One
// op is one primary frame.
func BenchmarkLive(b *testing.B) {
	n, state, now := liveJoin(b)
	const frame = 40
	var (
		primary, other = state.Node("src_0"), state.Node("src_1")
		data           = telem.NewSeries(make([]float64, frame))
		stamps         = telem.NewSeries(make([]telem.TimeStamp, frame))
		held           = telem.NewSeriesV(1.0)
		heldStamp      = telem.NewSeriesV[telem.TimeStamp](0)
		emitted        int
		nodeCtx        = node.Context{
			Context:         context.Background(),
			MarkChanged:     func(int) { emitted++ },
			MarkSelfChanged: func() {},
			SetDeadline:     func(telem.TimeSpan) {},
			ReportError:     func(err error) { b.Fatal(err) },
		}
	)
	b.ReportAllocs()
	for i := 0; b.Loop(); i++ {
		first := telem.TimeStamp(i*frame) * telem.MillisecondTS
		for k := range frame {
			stamp := first + telem.TimeStamp(k)*telem.MillisecondTS
			telem.ByteOrder.PutUint64(stamps.Data[k*8:], uint64(stamp))
		}
		stamps.Alignment = telem.Alignment(i * frame)
		*now = first + frame*telem.MillisecondTS
		if i%25 == 0 {
			telem.ByteOrder.PutUint64(heldStamp.Data, uint64(first))
			heldStamp.Alignment = telem.Alignment(i / 25)
			*other.Output(0), *other.OutputTime(0) = held, heldStamp
			other.MarkFresh(0)
		}
		*primary.Output(0), *primary.OutputTime(0) = data, stamps
		primary.MarkFresh(0)
		n.Next(nodeCtx)
	}
	if emitted == 0 {
		b.Fatal("the join emitted no samples")
	}
}
