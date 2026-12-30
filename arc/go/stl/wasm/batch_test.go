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
	"bytes"
	"context"
	"fmt"
	"math"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc"
	"github.com/synnaxlabs/arc/graph"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/runtime/node"
	"github.com/synnaxlabs/arc/stl/channels"
	"github.com/synnaxlabs/arc/stl/wasm"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	"github.com/synnaxlabs/x/validate"
	"github.com/tetratelabs/wazero"
)

func stamps(n int64) telem.Series {
	ts := make([]telem.TimeStamp, n)
	for i := range ts {
		ts[i] = telem.TimeStamp(i+1) * telem.SecondTS
	}
	return telem.NewSeries(ts)
}

func sampleAt(s telem.Series, i int) telem.Series {
	return telem.Series{DataType: s.DataType, Data: s.At(i)}
}

var _ = Describe("Batched execution", func() {
	// A series longer than one sample takes the batched guest call; a single sample
	// stays on the per-sample path.
	runAdd := func(
		ctx context.Context,
		t types.Type,
		lhs, rhs telem.Series,
	) telem.Series {
		GinkgoHelper()
		h := newHarness(ctx, binaryOpGraph(
			"add", "lhs", "rhs", t, t, `{ return lhs + rhs }`,
		), nil)
		DeferCleanup(h.Close)
		h.SetInput("lhs", 0, lhs, stamps(lhs.Len()))
		h.SetInput("rhs", 0, rhs, stamps(rhs.Len()))
		Expect(h.Execute(ctx, "add").Contains(ir.DefaultOutputParam)).To(BeTrue())
		return h.Output("add", 0)
	}

	DescribeTable("Should produce what the per-sample path produces",
		func(ctx SpecContext, t types.Type, lhs, rhs telem.Series) {
			batched := runAdd(ctx, t, lhs, rhs)
			Expect(batched.Len()).To(Equal(lhs.Len()))
			var perSample bytes.Buffer
			for i := range int(lhs.Len()) {
				one := runAdd(
					ctx, t,
					sampleAt(lhs, i),
					sampleAt(rhs, i%int(rhs.Len())),
				)
				perSample.Write(one.Data)
			}
			Expect(batched.Data).To(Equal(perSample.Bytes()))
		},
		Entry("f64", types.F64(),
			telem.NewSeriesV[float64](-1.5, 0, 1.5, 2.25),
			telem.NewSeriesV[float64](0.25)),
		Entry("f32", types.F32(),
			telem.NewSeriesV[float32](-1.5, 0, 1.5, 2.25),
			telem.NewSeriesV[float32](0.25, 0.5)),
		Entry("i64", types.I64(),
			telem.NewSeriesV[int64](-2, -1, 0, 1),
			telem.NewSeriesV[int64](3)),
		Entry("i32", types.I32(),
			telem.NewSeriesV[int32](-2, -1, 0, 1),
			telem.NewSeriesV[int32](3, 4)),
		Entry("i16", types.I16(),
			telem.NewSeriesV[int16](-2, -1, 0, 1),
			telem.NewSeriesV[int16](3)),
		Entry("i8", types.I8(),
			telem.NewSeriesV[int8](-2, -1, 0, 1),
			telem.NewSeriesV[int8](3)),
		Entry("u64", types.U64(),
			telem.NewSeriesV[uint64](1, 2, 3, 4),
			telem.NewSeriesV[uint64](5)),
		Entry("u32", types.U32(),
			telem.NewSeriesV[uint32](1, 2, 3, 4),
			telem.NewSeriesV[uint32](5, 6)),
		Entry("u16", types.U16(),
			telem.NewSeriesV[uint16](1, 2, 3, 4),
			telem.NewSeriesV[uint16](5)),
		Entry("u8", types.U8(),
			telem.NewSeriesV[uint8](250, 251, 252, 253),
			telem.NewSeriesV[uint8](5)),
	)

	// A negative i8 literal must reach the guest as -1 on both paths, and so must a
	// negative edge-fed sample.
	DescribeTable("Should sign-extend narrow signed inputs on both paths",
		func(ctx SpecContext, in telem.Series, expected []int8) {
			g := arc.Graph{
				Functions: []ir.Function{
					{
						Key: "div",
						Inputs: types.Params{
							{Name: "x", Type: types.I8()},
							{Name: "d", Type: types.I8(), Value: int8(-1)},
						},
						Outputs: types.Params{
							{Name: ir.DefaultOutputParam, Type: types.I8()},
						},
						Body: ir.Body{Raw: `{ return x / d }`},
					},
					{
						Key: "src",
						Outputs: types.Params{
							{Name: ir.DefaultOutputParam, Type: types.I8()},
						},
						Body: ir.Body{Raw: `{ return 1 }`},
					},
				},
				Nodes: []graph.Node{{Key: "src"}, {Key: "div"}},
				Inputs: map[string]msgpack.EncodedJSON{
					"src": {"type": "src"},
					"div": {"type": "div"},
				},
				Edges: graph.Edges{{
					Source: ir.Handle{Node: "src", Param: ir.DefaultOutputParam},
					Target: ir.Handle{Node: "div", Param: "x"},
				}},
			}
			h := newHarness(ctx, g, nil)
			DeferCleanup(h.Close)
			h.SetInput("src", 0, in, stamps(in.Len()))
			h.Execute(ctx, "div")
			Expect(h.Output("div", 0).Unmarshal[int8]()).To(Equal(expected))
		},
		Entry("per-sample", telem.NewSeriesV[int8](-4), []int8{4}),
		Entry("batched", telem.NewSeriesV[int8](-4, 6, 0), []int8{4, -6, 0}),
	)

	It("Should grow guest memory to hold a long series", func(ctx SpecContext) {
		const count = 20000
		lhs := make([]float64, count)
		for i := range lhs {
			lhs[i] = float64(i)
		}
		out := runAdd(
			ctx,
			types.F64(),
			telem.NewSeries(lhs),
			telem.NewSeriesV[float64](0.5),
		)
		Expect(out.Len()).To(Equal(int64(count)))
		values := out.Unmarshal[float64]()
		Expect(values[0]).To(Equal(0.5))
		Expect(values[count-1]).To(Equal(float64(count-1) + 0.5))
	})

	// Both paths owe the same contract: a trap ends the cycle and the node emits
	// nothing, so output never depends on where in the series the trap landed.
	divGraph := binaryOpGraph(
		"div", "num", "den", types.I64(), types.I64(), `{ return lhs / rhs }`,
	)
	// Two outputs never qualify for the wrapper, so this graph stays per-sample even
	// over a long series.
	divPairGraph := binaryTwoOutputGraph(
		"div", "num", "den", types.I64(), types.I64(), "quot", "same",
		`{
			quot = lhs / rhs
			same = lhs
		}`,
	)

	DescribeTable(
		"Should emit nothing when a sample traps",
		func(ctx SpecContext, g arc.Graph, num, den telem.Series) {
			h := newHarness(ctx, g, nil)
			DeferCleanup(h.Close)
			h.SetInput("num", 0, num, stamps(num.Len()))
			h.SetInput("den", 0, den, stamps(den.Len()))
			Expect(h.Execute(ctx, "div")).To(BeEmpty())
			for i := range h.Outputs("div") {
				Expect(h.Output("div", i).Len()).To(Equal(int64(0)))
				Expect(h.OutputTime("div", i).Len()).To(Equal(int64(0)))
			}
			Expect(h.Errors()).To(HaveLen(1))
			Expect(h.Errors()[0]).To(MatchError(ContainSubstring("node div")))
		},
		Entry("batched, trap on the first sample", divGraph,
			telem.NewSeriesV[int64](1, 2, 3, 4),
			telem.NewSeriesV[int64](0, 1, 1, 1)),
		Entry("batched, trap mid-series", divGraph,
			telem.NewSeriesV[int64](1, 2, 3, 4),
			telem.NewSeriesV[int64](1, 1, 0, 1)),
		Entry("batched, trap on the last sample", divGraph,
			telem.NewSeriesV[int64](1, 2, 3, 4),
			telem.NewSeriesV[int64](1, 1, 1, 0)),
		Entry("per-sample, single sample", divGraph,
			telem.NewSeriesV[int64](1),
			telem.NewSeriesV[int64](0)),
		Entry(
			"per-sample, trap mid-series discards the samples before it",
			divPairGraph,
			telem.NewSeriesV[int64](1, 2, 3, 4),
			telem.NewSeriesV[int64](1, 1, 0, 1),
		),
		Entry("per-sample, trap on the last sample", divPairGraph,
			telem.NewSeriesV[int64](1, 2, 3, 4),
			telem.NewSeriesV[int64](1, 1, 1, 0)),
	)

	It("Should stamp each output sample with its input time", func(ctx SpecContext) {
		h := newHarness(ctx, binaryOpGraph(
			"add", "lhs", "rhs", types.I64(), types.I64(), `{ return lhs + rhs }`,
		), nil)
		DeferCleanup(h.Close)
		h.SetInput("lhs", 0, telem.NewSeriesV[int64](1, 2, 3), stamps(3))
		h.SetInput("rhs", 0, telem.NewSeriesV[int64](10), stamps(1))
		h.Execute(ctx, "add")
		Expect(h.OutputTime("add", 0)).To(MatchSeries(stamps(3)))
	})
})

var _ = Describe("Run for a batch", func() {
	DescribeTable("Should give one value with the latest stamp of the inputs",
		func(ctx SpecContext, rhsStamp, expected int) {
			const in = 100
			h := newHarness(ctx, binaryOpGraph(
				"op", "lhs", "rhs", types.F64(), types.F64(), `{
					from chan series f64 := in
					return lhs * 10.0 + rhs + f64(len(from))
				}`,
			), []symbol.Symbol{{
				Name: "in",
				Kind: symbol.KindChannel,
				Type: types.Chan(types.F64()),
				ID:   in,
			}}, channels.Digest{Key: in, DataType: telem.Float64T})
			DeferCleanup(h.Close)
			h.SetInput(
				"lhs", 0,
				telem.NewSeriesV(1.0, 2.0, 3.0), telem.NewSeriesSecondsTSV(10, 20, 30),
			)
			h.SetInput(
				"rhs", 0,
				telem.NewSeriesV(8.0),
				telem.NewSeriesSecondsTSV(telem.TimeStamp(rhsStamp)),
			)
			h.Execute(ctx, "op")
			Expect(h.Output("op", 0)).To(MatchSeriesDataV(38.0))
			Expect(h.OutputTime("op", 0)).To(MatchSeriesData(
				telem.NewSeriesSecondsTSV(telem.TimeStamp(expected)),
			))
		},
		Entry("a later short input", 40, 40),
		Entry("a later long input", 25, 30),
	)
})

var _ = Describe("Batch capacity", func() {
	const (
		addBody = `{ return lhs + rhs }`
		// A running total carries guest state from one slice into the next.
		sumBody = `{
			total f64 $= 0.0
			total = total + lhs * rhs
			return total
		}`
	)
	newNode := func(
		ctx context.Context,
		body string,
		capacity uint32,
	) (*testHarness, node.Node) {
		GinkgoHelper()
		h := newHarness(ctx, binaryOpGraph(
			"op", "lhs", "rhs", types.F64(), types.F64(), body,
		), nil)
		DeferCleanup(h.Close)
		h.module.BatchCapacity = capacity
		return h, h.CreateNode(ctx, "op")
	}
	f64Series := func(n int, scale, shift float64) telem.Series {
		values := make([]float64, n)
		for i := range values {
			values[i] = float64(i)*scale + shift
		}
		return telem.NewSeries(values)
	}
	// runBatched runs the node once over the whole of lhs and rhs.
	runBatched := func(
		ctx context.Context,
		h *testHarness,
		n node.Node,
		lhs, rhs telem.Series,
	) telem.Series {
		GinkgoHelper()
		h.SetInput("lhs", 0, lhs, stamps(lhs.Len()))
		h.SetInput("rhs", 0, rhs, stamps(rhs.Len()))
		Expect(h.NextChanged(ctx, n, "op").Contains(ir.DefaultOutputParam)).
			To(BeTrue())
		Expect(h.Errors()).To(BeEmpty())
		return h.Output("op", 0)
	}
	// runSamples runs one node over lhs a sample at a time, repeating rhs.
	runSamples := func(
		ctx context.Context,
		body string,
		lhs, rhs telem.Series,
	) []byte {
		GinkgoHelper()
		h, n := newNode(ctx, body, wasm.DefaultBatchCapacity)
		var out bytes.Buffer
		for i := range int(lhs.Len()) {
			at := telem.NewSeriesV(telem.TimeStamp(i+1) * telem.SecondTS)
			h.SetInput("lhs", 0, sampleAt(lhs, i), at)
			h.SetInput("rhs", 0, sampleAt(rhs, i%int(rhs.Len())), at)
			h.NextChanged(ctx, n, "op")
			out.Write(h.Output("op", 0).Data)
		}
		return out.Bytes()
	}

	// One f64 sample with both inputs varying takes 24 bytes.
	sliceEntries := make([]TableEntry, 0, 60)
	for name, body := range map[string]string{"add": addBody, "running sum": sumBody} {
		for _, capacity := range []uint32{24, 47, 48, 200, 4096} {
			for _, count := range []int{3, 10, 257} {
				for _, rhsLen := range []int{1, 3} {
					sliceEntries = append(sliceEntries, Entry(
						fmt.Sprintf(
							"%s, capacity %d, %d samples, rhs of %d",
							name, capacity, count, rhsLen,
						),
						body, capacity, count, rhsLen,
					))
				}
			}
		}
	}

	DescribeTable("Should produce what the per-sample path produces in slices",
		func(ctx SpecContext, body string, capacity uint32, count, rhsLen int) {
			lhs := f64Series(count, 0.5, -3)
			rhs := f64Series(rhsLen, 1, 0.25)
			h, n := newNode(ctx, body, capacity)
			batched := runBatched(ctx, h, n, lhs, rhs)
			Expect(batched.Len()).To(Equal(int64(count)))
			Expect(batched.Data).To(Equal(runSamples(ctx, body, lhs, rhs)))
		},
		sliceEntries,
	)

	It("Should reuse the region for shorter and longer series", func(ctx SpecContext) {
		h, n := newNode(ctx, addBody, 64)
		for _, count := range []int{100, 5, 2, 300, 7} {
			lhs := f64Series(count, 1, 0)
			out := runBatched(ctx, h, n, lhs, telem.NewSeriesV(0.5, 1.5))
			expected := make([]float64, count)
			for i := range expected {
				expected[i] = float64(i) + 0.5 + float64(i%2)
			}
			Expect(out.Unmarshal[float64]()).To(Equal(expected))
		}
	})

	Describe("Shared region", func() {
		// newShared returns a harness whose nodes each call the function their value
		// names, all fed by the same sources x and y.
		newShared := func(
			ctx context.Context,
			capacity uint32,
			nodes map[string]string,
		) (*testHarness, map[string]node.Node) {
			GinkgoHelper()
			g := binaryOpGraph("add", "x", "y", types.F64(), types.F64(), addBody)
			sum := g.Functions[0]
			sum.Key, sum.Body = "sum", ir.Body{Raw: sumBody}
			g.Functions = append(g.Functions, sum)
			for key, fn := range nodes {
				if key == "add" {
					continue
				}
				g.Nodes = append(g.Nodes, graph.Node{Key: key})
				g.Inputs[key] = msgpack.EncodedJSON{"type": fn}
				for source, param := range map[string]string{"x": "lhs", "y": "rhs"} {
					g.Edges = append(g.Edges, graph.Edge{
						Source: ir.Handle{Node: source, Param: ir.DefaultOutputParam},
						Target: ir.Handle{Node: key, Param: param},
					})
				}
			}
			h := newHarness(ctx, g, nil)
			DeferCleanup(h.Close)
			h.module.BatchCapacity = capacity
			created := make(map[string]node.Node, len(nodes))
			for key := range nodes {
				created[key] = h.CreateNode(ctx, key)
			}
			return h, created
		}
		run := func(ctx context.Context, h *testHarness, n node.Node, key string) []byte {
			GinkgoHelper()
			Expect(h.NextChanged(ctx, n, key).Contains(ir.DefaultOutputParam)).
				To(BeTrue())
			Expect(h.Errors()).To(BeEmpty())
			return h.Output(key, 0).Data
		}

		It("Should hold the growth of many nodes to one capacity",
			func(ctx SpecContext) {
				const count = 100_000
				nodes := make(map[string]string, 8)
				for i := range 8 {
					nodes[fmt.Sprintf("add%d", i)] = "add"
				}
				h, created := newShared(ctx, wasm.DefaultBatchCapacity, nodes)
				before := h.guest.Memory().Size()
				h.SetInput("x", 0, f64Series(count, 1, 0), stamps(count))
				h.SetInput("y", 0, f64Series(count, 0, 0.5), stamps(count))
				for key, n := range created {
					run(ctx, h, n, key)
				}
				Expect(h.guest.Memory().Size() - before).To(SatisfyAll(
					BeNumerically(">", 0),
					BeNumerically("<=", wasm.DefaultBatchCapacity),
				))
			},
		)

		It("Should reuse the region for a node that needs less", func(ctx SpecContext) {
			h, created := newShared(
				ctx,
				wasm.DefaultBatchCapacity,
				map[string]string{"add": "add", "small": "add"},
			)
			h.SetInput("x", 0, f64Series(100_000, 1, 0), stamps(100_000))
			h.SetInput("y", 0, telem.NewSeriesV(0.5), stamps(1))
			run(ctx, h, created["add"], "add")
			grown := h.guest.Memory().Size()
			h.SetInput("x", 0, f64Series(5, 1, 0), stamps(5))
			Expect(run(ctx, h, created["small"], "small")).
				To(Equal(f64Series(5, 1, 0.5).Data))
			Expect(h.guest.Memory().Size()).To(Equal(grown))
		})

		It("Should produce what the per-sample path produces for each node",
			func(ctx SpecContext) {
				nodes := map[string]string{
					"add": "add", "sum": "sum", "add2": "add", "sum2": "sum",
				}
				h, created := newShared(ctx, 200, nodes)
				keys := []string{"sum", "add", "sum2", "add2"}
				batched := make(map[string][]byte, len(keys))
				// The second cycle continues the first, so a running sum carries over.
				start := 0
				for _, count := range []int{10, 257} {
					at := make([]telem.TimeStamp, count)
					for i := range at {
						at[i] = telem.TimeStamp(start+i+1) * telem.SecondTS
					}
					shift, times := float64(start), telem.NewSeries(at)
					h.SetInput("x", 0, f64Series(count, 0.5, 0.5*shift-3), times)
					h.SetInput("y", 0, f64Series(count, 1, shift+0.25), times)
					for _, key := range keys {
						out := run(ctx, h, created[key], key)
						batched[key] = append(batched[key], out...)
					}
					start += count
				}
				lhs, rhs := f64Series(start, 0.5, -3), f64Series(start, 1, 0.25)
				for _, key := range keys {
					body := addBody
					if nodes[key] == "sum" {
						body = sumBody
					}
					Expect(batched[key]).To(Equal(runSamples(ctx, body, lhs, rhs)), key)
				}
			},
		)
	})

	It("Should grow the region in place as a series grows", func(ctx SpecContext) {
		h, n := newNode(ctx, addBody, wasm.DefaultBatchCapacity)
		before := h.guest.Memory().Size()
		for _, count := range []int{1_000, 100_000} {
			out := runBatched(
				ctx, h, n, f64Series(count, 1, 0), telem.NewSeriesV(0.5),
			)
			Expect(out.Data).To(Equal(f64Series(count, 1, 0.5).Data))
		}
		Expect(h.guest.Memory().Size() - before).
			To(BeNumerically("<=", wasm.DefaultBatchCapacity))
	})

	DescribeTable("Should fall back to the per-sample path when guest memory is full",
		func(ctx SpecContext, limitPages uint32, counts []int) {
			h := newHarnessOn(
				ctx,
				wazero.NewRuntimeConfigCompiler().WithMemoryLimitPages(limitPages),
				binaryOpGraph("op", "lhs", "rhs", types.F64(), types.F64(), addBody),
				nil,
			)
			DeferCleanup(h.Close)
			n := h.CreateNode(ctx, "op")
			for _, count := range counts {
				out := runBatched(
					ctx, h, n, f64Series(count, 1, 0), telem.NewSeriesV(0.5),
				)
				Expect(out.Data).To(Equal(f64Series(count, 1, 0.5).Data))
			}
			Expect(h.guest.Memory().Size()).To(BeNumerically("<=", limitPages*65536))
		},
		Entry("no room for a region", uint32(1), []int{1_000}),
		Entry("no room to grow the region in place", uint32(2), []int{1_000, 100_000}),
	)

	It("Should hold guest memory growth to the capacity", func(ctx SpecContext) {
		const count = 1_000_000
		h, n := newNode(ctx, addBody, wasm.DefaultBatchCapacity)
		before := h.guest.Memory().Size()
		out := runBatched(
			ctx, h, n, f64Series(count, 1, 0), f64Series(count, 0, 0.5),
		)
		Expect(h.guest.Memory().Size() - before).To(SatisfyAll(
			BeNumerically(">", 0),
			BeNumerically("<=", wasm.DefaultBatchCapacity),
		))
		values := out.Unmarshal[float64]()
		Expect(values[0]).To(Equal(0.5))
		Expect(values[count-1]).To(Equal(float64(count-1) + 0.5))
	})

	It("Should size the region without overflow at the largest capacity",
		func(ctx SpecContext) {
			h, n := newNode(ctx, addBody, math.MaxUint32)
			for _, count := range []int{3, 5000} {
				out := runBatched(
					ctx, h, n, f64Series(count, 1, 0), telem.NewSeriesV(1.0),
				)
				Expect(out.Unmarshal[float64]()).To(Equal(
					f64Series(count, 1, 1).Unmarshal[float64](),
				))
			}
		},
	)

	DescribeTable("Should refuse a capacity below one sample",
		func(ctx SpecContext, capacity uint32, message string) {
			h := newHarness(ctx, binaryOpGraph(
				"op", "lhs", "rhs", types.F64(), types.F64(), addBody,
			), nil)
			DeferCleanup(h.Close)
			h.module.BatchCapacity = capacity
			Expect(h.factory.Create(node.Config{
				Node:    h.analyzed.Nodes.Get("op"),
				State:   h.state.Node("op"),
				Program: h.prog,
			})).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(message)),
			))
		},
		Entry("zero", uint32(0), "batch_capacity"),
		Entry(
			"one byte short",
			uint32(23),
			"node op needs a batch capacity of at least 24 bytes",
		),
	)
})
