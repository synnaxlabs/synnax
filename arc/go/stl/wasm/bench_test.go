// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package wasm_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/synnaxlabs/arc"
	"github.com/synnaxlabs/arc/graph"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/runtime/node"
	"github.com/synnaxlabs/arc/stl/channels"
	stlerrors "github.com/synnaxlabs/arc/stl/errors"
	stlmath "github.com/synnaxlabs/arc/stl/math"
	"github.com/synnaxlabs/arc/stl/series"
	"github.com/synnaxlabs/arc/stl/stateful"
	stlstrings "github.com/synnaxlabs/arc/stl/strings"
	"github.com/synnaxlabs/arc/stl/testutil"
	stltime "github.com/synnaxlabs/arc/stl/time"
	"github.com/synnaxlabs/arc/stl/wasm"
	. "github.com/synnaxlabs/arc/symbol/testutil"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/telem"
	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
)

// affineBench is a WASM node computing y = a * x + b over three constant source
// nodes, the transformation behind sensor calibration and unit conversion.
type affineBench struct {
	node    node.Node
	x, a, b *node.State
	mem     api.Memory
	ctx     node.Context
}

func affineGraph() arc.Graph {
	constant := func(key string) ir.Function {
		return ir.Function{
			Key: key,
			Outputs: types.Params{
				{Name: ir.DefaultOutputParam, Type: types.F32()},
			},
			Body: ir.Body{Raw: `{ return 1.0 }`},
		}
	}
	edge := func(source string) graph.Edge {
		return graph.Edge{
			Source: ir.Handle{Node: source, Param: ir.DefaultOutputParam},
			Target: ir.Handle{Node: "affine", Param: source},
		}
	}
	return arc.Graph{
		Functions: []ir.Function{
			{
				Key: "affine",
				Inputs: types.Params{
					{Name: "x", Type: types.F32()},
					{Name: "a", Type: types.F32()},
					{Name: "b", Type: types.F32()},
				},
				Outputs: types.Params{
					{Name: ir.DefaultOutputParam, Type: types.F32()},
				},
				Body: ir.Body{Raw: `{ return a * x + b }`},
			},
			constant("x"),
			constant("a"),
			constant("b"),
		},
		Nodes: []graph.Node{{Key: "x"}, {Key: "a"}, {Key: "b"}, {Key: "affine"}},
		Inputs: map[string]msgpack.EncodedJSON{
			"x":      {"type": "x"},
			"a":      {"type": "a"},
			"b":      {"type": "b"},
			"affine": {"type": "affine"},
		},
		Edges: graph.Edges{edge("x"), edge("a"), edge("b")},
	}
}

// parseBench returns g with its function bodies parsed.
func parseBench(b *testing.B, g graph.Graph) graph.Graph {
	b.Helper()
	parsed, diagnostics := graph.Parse(g)
	if diagnostics != nil && !diagnostics.Ok() {
		b.Fatalf("Failed to parse graph: %s", diagnostics.String())
	}
	return parsed
}

func newAffineBench(b *testing.B) affineBench {
	b.Helper()
	ctx := context.Background()
	g := affineGraph()
	mod, err := arc.CompileGraph(ctx, g, NewRoot(nil))
	if err != nil {
		b.Fatalf("Failed to compile graph: %v", err)
	}
	a, diagnostics := graph.Analyze(ctx, parseBench(b, g), nil)
	if diagnostics != nil && !diagnostics.Ok() {
		b.Fatalf("Failed to analyze graph: %s", diagnostics.String())
	}
	s, err := node.New(a)
	if err != nil {
		b.Fatalf("Failed to create program state: %v", err)
	}
	factory := newBenchModule(ctx, b, mod.WASM)
	n, err := factory.Create(node.Config{
		Node:    a.Nodes.Get("affine"),
		State:   s.Node("affine"),
		Program: mod,
	})
	if err != nil {
		b.Fatalf("Failed to create WASM node: %v", err)
	}
	return affineBench{
		node: n,
		mem:  factory.Memory,
		x:    s.Node("x"),
		a:    s.Node("a"),
		b:    s.Node("b"),
		ctx: node.Context{
			Context:       ctx,
			ReserveStamps: testutil.ReserveStamps(0),
			MarkDone:      func() {},
			MarkChanged:   func(int) {},
			ReportError:   func(err error) {},
		},
	}
}

// newBenchModule instantiates the guest with every STL host module and closes it when
// the benchmark ends.
func newBenchModule(ctx context.Context, b *testing.B, guestWASM []byte) *wasm.Module {
	b.Helper()
	stringsState := stlstrings.NewProgramState()
	seriesState := series.NewProgramState()
	channelState := channels.NewProgramState(nil, nil)
	wasmRT := wazero.NewRuntimeWithConfig(ctx, wazero.NewRuntimeConfigCompiler())
	statefulMod, err := stateful.NewHost(ctx, wasmRT, seriesState, stringsState)
	if err != nil {
		b.Fatalf("Failed to create stateful module: %v", err)
	}
	if _, err := series.NewHost(ctx, wasmRT, seriesState, stringsState); err != nil {
		b.Fatal(err)
	}
	stringsMod, err := stlstrings.NewHost(ctx, wasmRT, stringsState, nil)
	if err != nil {
		b.Fatalf("Failed to create strings module: %v", err)
	}
	if _, err := stlmath.NewHost(ctx, wasmRT); err != nil {
		b.Fatal(err)
	}
	errorsMod, err := stlerrors.NewHost(ctx, wasmRT, nil)
	if err != nil {
		b.Fatalf("Failed to create errors module: %v", err)
	}
	if _, err := stltime.NewHost(
		ctx,
		wasmRT,
		stringsState,
		channelState,
		discardReport,
	); err != nil {
		b.Fatal(err)
	}
	guest, err := wasmRT.Instantiate(ctx, guestWASM)
	if err != nil {
		b.Fatalf("Failed to instantiate WASM module: %v", err)
	}
	stringsMod.SetMemory(guest.Memory())
	errorsMod.SetMemory(guest.Memory())
	b.Cleanup(func() {
		if err := guest.Close(ctx); err != nil {
			b.Errorf("Failed to close guest module: %v", err)
		}
		if err := wasmRT.Close(ctx); err != nil {
			b.Errorf("Failed to close wazero runtime: %v", err)
		}
	})
	return &wasm.Module{
		Module:        guest,
		Memory:        guest.Memory(),
		Strings:       stringsState,
		Series:        seriesState,
		Channels:      channelState,
		NodeKeySetter: statefulMod,
		BatchCapacity: wasm.DefaultBatchCapacity,
	}
}

func (f affineBench) setConstants() {
	*f.a.Output(0) = telem.NewSeriesV[float32](1)
	*f.a.OutputTime(0) = telem.NewSeriesSecondsTSV(1)
	*f.b.Output(0) = telem.NewSeriesV[float32](1)
	*f.b.OutputTime(0) = telem.NewSeriesSecondsTSV(1)
}

// BenchmarkWASMNodeSimpleArithmetic measures the per-sample cost of a WASM node
// computing an affine transformation: call overhead, value conversion, and
// allocations.
func BenchmarkWASMNodeSimpleArithmetic(b *testing.B) {
	f := newAffineBench(b)
	b.ReportAllocs()
	f.setConstants()
	b.ResetTimer()
	for i := range b.N {
		*f.x.OutputTime(0) = telem.NewSeriesSecondsTSV(telem.TimeStamp(i))
		f.node.Next(f.ctx)
	}
	b.StopTimer()
	throughput := float64(b.N) / b.Elapsed().Seconds()
	b.ReportMetric(throughput, "samples/sec")
	b.ReportMetric(float64(b.Elapsed().Nanoseconds())/float64(b.N), "ns/sample")
}

// BenchmarkWASMNodeZeroAlloc is a variant that pre-allocates all series
// to isolate whether nodeImpl.Next itself causes heap allocations
// (specifically ctx boxing into context.Context).
func BenchmarkWASMNodeZeroAlloc(b *testing.B) {
	f := newAffineBench(b)
	f.setConstants()
	*f.x.Output(0) = telem.NewSeriesV[float32](1)
	*f.x.OutputTime(0) = telem.NewSeriesSecondsTSV(1)

	// Warm up to ensure all internal buffers are allocated
	f.node.Next(f.ctx)

	b.ReportAllocs()
	for b.Loop() {
		f.node.Next(f.ctx)
	}
	b.StopTimer()
}

// BenchmarkWASMNodeBatch measures the batched path over one long series and reports
// the guest memory that the node leaves behind.
func BenchmarkWASMNodeBatch(b *testing.B) {
	for _, count := range []int{1_000, 100_000, 1_000_000} {
		b.Run(fmt.Sprintf("samples=%d", count), func(b *testing.B) {
			f := newAffineBench(b)
			f.setConstants()
			*f.x.Output(0) = telem.NewSeries(make([]float32, count))
			*f.x.OutputTime(0) = telem.NewSeries(make([]telem.TimeStamp, count))
			f.a.MarkFresh(0)
			f.b.MarkFresh(0)
			b.ReportAllocs()
			for b.Loop() {
				f.x.MarkFresh(0)
				f.node.Next(f.ctx)
			}
			b.StopTimer()
			b.ReportMetric(
				float64(b.Elapsed().Nanoseconds())/float64(b.N*count),
				"ns/sample",
			)
			b.ReportMetric(float64(f.mem.Size()), "guest-bytes")
		})
	}
}

// benchCount is the length of a joined history step.
const benchCount = 32768

// benchmarkString measures one cycle of a node that runs body over a string input of
// benchCount samples.
func benchmarkString(b *testing.B, key string, output types.Type, body string) {
	b.Helper()
	values := make([]string, benchCount)
	for i := range values {
		values[i] = "0123456789abcdef"
	}
	benchmarkBody(
		b,
		key,
		stringInputGraph(key, output, body, "s"),
		"src_s",
		telem.NewSeriesV(values...),
	)
}

// benchmarkBody measures one cycle of the node key in g over the samples of input, the
// output of the node source.
func benchmarkBody(
	b *testing.B,
	key string,
	g arc.Graph,
	source string,
	input telem.Series,
) {
	b.Helper()
	ctx := context.Background()
	mod, err := arc.CompileGraph(ctx, g, NewRoot(nil))
	if err != nil {
		b.Fatalf("Failed to compile graph: %v", err)
	}
	a, diagnostics := graph.Analyze(ctx, parseBench(b, g), NewGraphRoot(nil))
	if diagnostics != nil && !diagnostics.Ok() {
		b.Fatalf("Failed to analyze graph: %s", diagnostics.String())
	}
	s, err := node.New(a)
	if err != nil {
		b.Fatalf("Failed to create program state: %v", err)
	}
	module := newBenchModule(ctx, b, mod.WASM)
	n, err := module.Create(node.Config{
		Node:    a.Nodes.Get(key),
		State:   s.Node(key),
		Program: mod,
	})
	if err != nil {
		b.Fatalf("Failed to create WASM node: %v", err)
	}
	src := s.Node(source)
	*src.Output(0) = input
	*src.OutputTime(0) = stamps(input.Len())
	nctx := node.Context{
		Context:       ctx,
		ReserveStamps: testutil.ReserveStamps(0),
		MarkDone:      func() {},
		MarkChanged:   func(int) {},
		ReportError:   func(err error) { b.Fatal(err) },
	}
	b.ReportAllocs()
	for b.Loop() {
		src.MarkFresh(0)
		n.Next(nctx)
		module.Strings.Clear()
	}
	b.StopTimer()
	b.ReportMetric(
		float64(b.Elapsed().Nanoseconds())/(float64(b.N)*float64(input.Len())),
		"ns/sample",
	)
}

// BenchmarkWASMNodeUnitConversion measures a node that converts each sample to a
// smaller unit, and one that multiplies it by the same factor, which has no bounds.
func BenchmarkWASMNodeUnitConversion(b *testing.B) {
	values := make([]int64, benchCount)
	for i := range values {
		values[i] = int64(i)
	}
	for _, c := range []struct{ name, body string }{
		{name: "multiply", body: "{\ny i64 := x * 1000\nreturn y\n}"},
		{
			name: "convert",
			body: "{\ny i64 s := i64 s(x)\nz i64 ms := y\nreturn i64(z)\n}",
		},
	} {
		b.Run(c.name, func(b *testing.B) {
			output := types.Params{{Name: ir.DefaultOutputParam, Type: types.I64()}}
			benchmarkBody(b, "convert", arc.Graph{
				Functions: []ir.Function{
					{Key: "src_x", Outputs: output, Body: ir.Body{Raw: `{ return 0 }`}},
					{
						Key:     "convert",
						Inputs:  types.Params{{Name: "x", Type: types.I64()}},
						Outputs: output,
						Body:    ir.Body{Raw: c.body},
					},
				},
				Nodes: []graph.Node{{Key: "src_x"}, {Key: "convert"}},
				Inputs: map[string]msgpack.EncodedJSON{
					"src_x":   {"type": "src_x"},
					"convert": {"type": "convert"},
				},
				Edges: graph.Edges{{
					Source: ir.Handle{Node: "src_x", Param: ir.DefaultOutputParam},
					Target: ir.Handle{Node: "convert", Param: "x"},
				}},
			}, "src_x", telem.NewSeriesV(values...))
		})
	}
}

// BenchmarkWASMNodeStringInput measures a node that takes strings.
func BenchmarkWASMNodeStringInput(b *testing.B) {
	benchmarkString(b, "length", types.I64(), `{ return len(s) }`)
}

// BenchmarkWASMNodeStringOutput measures a node that takes strings and gives strings.
func BenchmarkWASMNodeStringOutput(b *testing.B) {
	benchmarkString(b, "same", types.String(), `{ return s }`)
}

// newSharedBench creates count affine nodes on one module, all fed by the same x, a,
// and b.
func newSharedBench(b *testing.B, count int) (affineBench, []node.Node) {
	b.Helper()
	ctx := context.Background()
	g := affineGraph()
	keys := make([]string, count)
	for i := range keys {
		keys[i] = fmt.Sprintf("affine%d", i)
		g.Nodes = append(g.Nodes, graph.Node{Key: keys[i]})
		g.Inputs[keys[i]] = msgpack.EncodedJSON{"type": "affine"}
		for _, source := range []string{"x", "a", "b"} {
			g.Edges = append(g.Edges, graph.Edge{
				Source: ir.Handle{Node: source, Param: ir.DefaultOutputParam},
				Target: ir.Handle{Node: keys[i], Param: source},
			})
		}
	}
	mod, err := arc.CompileGraph(ctx, g, NewRoot(nil))
	if err != nil {
		b.Fatalf("Failed to compile graph: %v", err)
	}
	a, diagnostics := graph.Analyze(ctx, parseBench(b, g), nil)
	if diagnostics != nil && !diagnostics.Ok() {
		b.Fatalf("Failed to analyze graph: %s", diagnostics.String())
	}
	s, err := node.New(a)
	if err != nil {
		b.Fatalf("Failed to create program state: %v", err)
	}
	factory := newBenchModule(ctx, b, mod.WASM)
	nodes := make([]node.Node, count)
	for i, key := range keys {
		if nodes[i], err = factory.Create(node.Config{
			Node:    a.Nodes.Get(key),
			State:   s.Node(key),
			Program: mod,
		}); err != nil {
			b.Fatalf("Failed to create WASM node: %v", err)
		}
	}
	return affineBench{
		mem: factory.Memory,
		x:   s.Node("x"),
		a:   s.Node("a"),
		b:   s.Node("b"),
		ctx: node.Context{
			Context:       ctx,
			ReserveStamps: testutil.ReserveStamps(0),
			MarkDone:      func() {},
			MarkChanged:   func(int) {},
			ReportError:   func(error) {},
		},
	}, nodes
}

// BenchmarkWASMNodeBatchShared runs 50 batched nodes over one long series each cycle
// and reports the guest memory that they leave behind.
func BenchmarkWASMNodeBatchShared(b *testing.B) {
	const nodeCount = 50
	for _, count := range []int{1_000, 100_000} {
		b.Run(fmt.Sprintf("samples=%d", count), func(b *testing.B) {
			f, nodes := newSharedBench(b, nodeCount)
			f.setConstants()
			*f.x.Output(0) = telem.NewSeries(make([]float32, count))
			*f.x.OutputTime(0) = telem.NewSeries(make([]telem.TimeStamp, count))
			f.a.MarkFresh(0)
			f.b.MarkFresh(0)
			b.ReportAllocs()
			for b.Loop() {
				f.x.MarkFresh(0)
				for _, n := range nodes {
					n.Next(f.ctx)
				}
			}
			b.StopTimer()
			b.ReportMetric(
				float64(b.Elapsed().Nanoseconds())/float64(b.N*count*nodeCount),
				"ns/sample",
			)
			b.ReportMetric(float64(f.mem.Size()), "guest-bytes")
		})
	}
}
