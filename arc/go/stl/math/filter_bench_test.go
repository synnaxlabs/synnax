// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package math_test

import (
	"testing"

	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/program"
	"github.com/synnaxlabs/arc/runtime/node"
	stlmath "github.com/synnaxlabs/arc/stl/math"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/telem"
)

// benchBatch is the number of samples in each batch a filter benchmark sends.
const benchBatch = 1024

// newBenchFilter returns a filter node of nodeType and the state of the node that feeds
// it.
func newBenchFilter(
	b *testing.B,
	nodeType string,
	cutoffs ...types.Param,
) (filter node.Node, input *node.State) {
	b.Helper()
	prog := ir.IR{
		Nodes: ir.Nodes{
			{
				Key:     "input",
				Type:    "input",
				Outputs: types.Params{{Name: ir.DefaultOutputParam, Type: types.F64()}},
			},
			{
				Key:  "math",
				Type: nodeType,
				Inputs: append(
					types.Params{{Name: ir.DefaultInputParam, Type: types.F64()}},
					cutoffs...,
				),
				Outputs: types.Params{{Name: ir.DefaultOutputParam, Type: types.F64()}},
			},
		},
		Edges: ir.Edges{{
			Source: ir.Handle{Node: "input", Param: ir.DefaultOutputParam},
			Target: ir.Handle{Node: "math", Param: ir.DefaultInputParam},
		}},
	}
	s, err := node.New(prog)
	if err != nil {
		b.Fatal(err)
	}
	host, err := stlmath.NewHost(b.Context(), nil)
	if err != nil {
		b.Fatal(err)
	}
	filter, err = host.Create(node.Config{
		Node:    prog.Nodes[1],
		State:   s.Node("math"),
		Program: program.Program{IR: prog},
	})
	if err != nil {
		b.Fatal(err)
	}
	return filter, s.Node("input")
}

// benchFilter measures one pass of a filter node over a batch of benchBatch samples
// 1 ms apart, and reports the time per sample.
// benchFilter runs a filter over samples 1 ms apart.
func benchFilter(b *testing.B, nodeType string, cutoffs ...types.Param) {
	b.Helper()
	benchJitter(b, 0, nodeType, cutoffs...)
}

// benchJitter runs a filter over samples 1 ms apart, give or take jitter.
func benchJitter(
	b *testing.B,
	jitter telem.TimeStamp,
	nodeType string,
	cutoffs ...types.Param,
) {
	b.Helper()
	n, input := newBenchFilter(b, nodeType, cutoffs...)
	values := make([]float64, benchBatch)
	stamps := make([]telem.TimeStamp, benchBatch)
	for i := range values {
		values[i] = float64(i % 17)
	}
	nctx := node.Context{Context: b.Context(), MarkChanged: func(int) {}}
	b.ReportAllocs()
	b.ResetTimer()
	for i := range b.N {
		base := telem.TimeStamp(i*benchBatch) * telem.MillisecondTS
		for j := range stamps {
			stamps[j] = base + telem.TimeStamp(j)*telem.MillisecondTS +
				telem.TimeStamp(j*j%7)*jitter
		}
		*input.Output(0) = telem.NewSeriesV(values...)
		*input.OutputTime(0) = telem.NewSeriesV(stamps...)
		input.MarkFresh(0)
		n.Next(nctx)
	}
	b.ReportMetric(
		float64(b.Elapsed().Nanoseconds())/float64(b.N*benchBatch),
		"ns/sample",
	)
}

func hzParam(name string, v float64) types.Param {
	return types.Param{Name: name, Type: types.F64(), Value: v}
}

func orderParam(v int64) types.Param {
	return types.Param{Name: "order", Type: types.I64(), Value: v}
}

func BenchmarkLowPass(b *testing.B) {
	benchFilter(b, "low_pass", hzParam("cutoff", 10), orderParam(1))
}

func BenchmarkLowPassOrder2(b *testing.B) {
	benchFilter(b, "low_pass", hzParam("cutoff", 10), orderParam(2))
}

func BenchmarkLowPassOrder4(b *testing.B) {
	benchFilter(b, "low_pass", hzParam("cutoff", 10), orderParam(4))
}

func BenchmarkLowPassOrder8(b *testing.B) {
	benchFilter(b, "low_pass", hzParam("cutoff", 10), orderParam(8))
}

func BenchmarkLowPassOrder2Uneven(b *testing.B) {
	benchJitter(
		b, telem.MicrosecondTS, "low_pass", hzParam("cutoff", 10), orderParam(2),
	)
}

func BenchmarkLowPassOrder8Uneven(b *testing.B) {
	benchJitter(
		b, telem.MicrosecondTS, "low_pass", hzParam("cutoff", 10), orderParam(8),
	)
}

func BenchmarkHighPass(b *testing.B) {
	benchFilter(b, "high_pass", hzParam("cutoff", 10), orderParam(1))
}

func BenchmarkBandPass(b *testing.B) {
	benchFilter(
		b, "band_pass", hzParam("low", 1), hzParam("high", 10), orderParam(1),
	)
}
