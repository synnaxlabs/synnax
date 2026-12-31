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
	"math"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/graph"
	"github.com/synnaxlabs/arc/ir"
	rnode "github.com/synnaxlabs/arc/runtime/node"
	"github.com/synnaxlabs/arc/stl/channels"
	"github.com/synnaxlabs/arc/stl/series"
	"github.com/synnaxlabs/arc/stl/strings"
	"github.com/synnaxlabs/arc/stl/testutil"
	. "github.com/synnaxlabs/arc/symbol/testutil"
	"github.com/synnaxlabs/arc/types"
	. "github.com/synnaxlabs/x/diagnostics/testutil"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

// flushNow stands in for the cycle stamp a runtime loop passes to Flush.
const flushNow = 1000 * telem.SecondTS

var _ = Describe("Channel", func() {
	Describe("WASM Bindings", func() {
		var (
			rt *testutil.Runtime
			cs *channels.ProgramState
			ss *strings.ProgramState
		)

		BeforeEach(func(ctx SpecContext) {
			rt = testutil.NewRuntime(ctx)
			cs = newState([]channels.Digest{
				{Key: 1, DataType: telem.Float64T},
				{Key: 2, DataType: telem.Int32T},
				{Key: 3, DataType: telem.StringT},
				{Key: 4, DataType: telem.BooleanT},
				{Key: 5, DataType: telem.UUIDT},
			})
			ss = strings.NewProgramState()
			MustSucceed(
				channels.NewHost(
					ctx,
					rt.Underlying(),
					cs,
					series.NewProgramState(),
					ss,
				),
			)
			rt.Passthrough(ctx, "channels")
		})

		AfterEach(func(ctx SpecContext) {
			Expect(rt.Close(ctx)).To(Succeed())
		})

		Describe("i32 types", func() {
			It("Should write and read back u8 values", func(ctx SpecContext) {
				rt.CallVoid(
					ctx,
					"channels",
					"write_u8",
					testutil.U32(2),
					testutil.U32(42),
				)
				fr := telem.Frame[uint32]{}
				fr, _, _ = cs.Flush(fr, flushNow)
				cs.Ingest(fr)
				result := rt.Call(ctx, "channels", "read_u8", testutil.U32(2))
				Expect(testutil.AsU32(result[0])).To(Equal(uint32(42)))
			})

			It("Should write and read back i32 values", func(ctx SpecContext) {
				rt.CallVoid(
					ctx,
					"channels",
					"write_i32",
					testutil.U32(2),
					testutil.U32(100),
				)
				fr := telem.Frame[uint32]{}
				fr, _, _ = cs.Flush(fr, flushNow)
				cs.Ingest(fr)
				result := rt.Call(ctx, "channels", "read_i32", testutil.U32(2))
				Expect(testutil.AsU32(result[0])).To(Equal(uint32(100)))
			})
		})

		Describe("i64 types", func() {
			It("Should write and read back u64 values", func(ctx SpecContext) {
				rt.CallVoid(
					ctx,
					"channels",
					"write_u64",
					testutil.U32(1),
					testutil.U64(12345),
				)
				fr := telem.Frame[uint32]{}
				fr, _, _ = cs.Flush(fr, flushNow)
				cs.Ingest(fr)
				result := rt.Call(ctx, "channels", "read_u64", testutil.U32(1))
				Expect(testutil.AsU64(result[0])).To(Equal(uint64(12345)))
			})

			It("Should write and read back i64 values", func(ctx SpecContext) {
				rt.CallVoid(
					ctx,
					"channels",
					"write_i64",
					testutil.U32(1),
					testutil.U64(99999),
				)
				fr := telem.Frame[uint32]{}
				fr, _, _ = cs.Flush(fr, flushNow)
				cs.Ingest(fr)
				result := rt.Call(ctx, "channels", "read_i64", testutil.U32(1))
				Expect(testutil.AsU64(result[0])).To(Equal(uint64(99999)))
			})
		})

		Describe("float types", func() {
			It("Should write and read back f32 values", func(ctx SpecContext) {
				rt.CallVoid(
					ctx,
					"channels",
					"write_f32",
					testutil.U32(1),
					testutil.F32(3.14),
				)
				fr := telem.Frame[uint32]{}
				fr, _, _ = cs.Flush(fr, flushNow)
				cs.Ingest(fr)
				result := rt.Call(ctx, "channels", "read_f32", testutil.U32(1))
				Expect(testutil.AsF32(result[0])).To(BeNumerically("~", 3.14, 0.001))
			})

			It("Should write and read back f64 values", func(ctx SpecContext) {
				rt.CallVoid(
					ctx,
					"channels",
					"write_f64",
					testutil.U32(1),
					testutil.F64(2.718281828),
				)
				fr := telem.Frame[uint32]{}
				fr, _, _ = cs.Flush(fr, flushNow)
				cs.Ingest(fr)
				result := rt.Call(ctx, "channels", "read_f64", testutil.U32(1))
				Expect(
					testutil.AsF64(result[0]),
				).To(BeNumerically("~", 2.718281828, 0.0001))
			})
		})

		Describe("string type", func() {
			It(
				"Should write and read back string values via handles",
				func(ctx SpecContext) {
					h := ss.Create("hello world")
					rt.CallVoid(
						ctx,
						"channels",
						"write_str",
						testutil.U32(3),
						testutil.U32(h),
					)
					fr := telem.Frame[uint32]{}
					fr, _, _ = cs.Flush(fr, flushNow)
					cs.Ingest(fr)
					result := rt.Call(ctx, "channels", "read_str", testutil.U32(3))
					rh := testutil.AsU32(result[0])
					Expect(rh).ToNot(BeZero())
					Expect(MustBeOK(ss.Get(rh))).To(Equal("hello world"))
				},
			)

			It("Should drop a string that does not convert and keep its error", func(
				ctx SpecContext,
			) {
				write := func(key uint32, text string) {
					rt.CallVoid(
						ctx,
						"channels",
						"write_str",
						testutil.U32(key),
						testutil.U32(ss.Create(text)),
					)
				}
				write(5, "not-a-uuid")
				write(3, "hello")
				Expect(cs.TakeWriteError()).To(MatchError(
					`write to channel 5: value "not-a-uuid" of a string series is not a uuid`,
				))
				Expect(cs.TakeWriteError()).To(Succeed())
				fr, _, _ := cs.Flush(telem.Frame[uint32]{}, flushNow)
				Expect(fr.Get(5).Series).To(BeEmpty())
				Expect(fr.Get(3).Series).To(HaveLen(1))
			})

			It("Should keep the error of the first write that does not convert", func(
				ctx SpecContext,
			) {
				for _, text := range []string{"first", "second"} {
					rt.CallVoid(
						ctx,
						"channels",
						"write_str",
						testutil.U32(5),
						testutil.U32(ss.Create(text)),
					)
				}
				Expect(cs.TakeWriteError()).To(MatchError(ContainSubstring(`"first"`)))
			})
		})

		Describe("bool type", func() {
			It("Should write and read back true", func(ctx SpecContext) {
				rt.CallVoid(
					ctx,
					"channels",
					"write_bool",
					testutil.U32(4),
					testutil.U32(1),
				)
				fr := telem.Frame[uint32]{}
				fr, _, _ = cs.Flush(fr, flushNow)
				cs.Ingest(fr)
				result := rt.Call(ctx, "channels", "read_bool", testutil.U32(4))
				Expect(testutil.AsU32(result[0])).To(Equal(uint32(1)))
			})

			It("Should write and read back false", func(ctx SpecContext) {
				rt.CallVoid(
					ctx,
					"channels",
					"write_bool",
					testutil.U32(4),
					testutil.U32(0),
				)
				fr := telem.Frame[uint32]{}
				fr, _, _ = cs.Flush(fr, flushNow)
				cs.Ingest(fr)
				result := rt.Call(ctx, "channels", "read_bool", testutil.U32(4))
				Expect(testutil.AsU32(result[0])).To(Equal(uint32(0)))
			})

			It("Should normalize a nonzero write to 1", func(ctx SpecContext) {
				rt.CallVoid(
					ctx,
					"channels",
					"write_bool",
					testutil.U32(4),
					testutil.U32(42),
				)
				fr := telem.Frame[uint32]{}
				fr, _, _ = cs.Flush(fr, flushNow)
				cs.Ingest(fr)
				result := rt.Call(ctx, "channels", "read_bool", testutil.U32(4))
				Expect(testutil.AsU32(result[0])).To(Equal(uint32(1)))
			})
		})

		Describe("read across a data type change", func() {
			It("Should read an int32 sample of a float64 channel as its value", func(
				ctx SpecContext,
			) {
				fr := telem.Frame[uint32]{}
				fr = fr.Append(1, telem.NewSeriesV[int32](300))
				cs.Ingest(fr)
				result := rt.Call(ctx, "channels", "read_f64", testutil.U32(1))
				Expect(testutil.AsF64(result[0])).To(Equal(float64(300)))
			})

			It("Should read an int16 sample of an int32 channel as its value", func(
				ctx SpecContext,
			) {
				fr := telem.Frame[uint32]{}
				fr = fr.Append(2, telem.NewSeriesV[int16](-7, 300))
				cs.Ingest(fr)
				result := rt.Call(ctx, "channels", "read_i32", testutil.U32(2))
				Expect(int32(testutil.AsU32(result[0]))).To(Equal(int32(300)))
			})

			It("Should read a non-zero number of a boolean channel as true", func(
				ctx SpecContext,
			) {
				cs.Ingest(telem.UnaryFrame[uint32](4, telem.NewSeriesV(-0.5)))
				result := rt.Call(ctx, "channels", "read_bool", testutil.U32(4))
				Expect(testutil.AsU32(result[0])).To(Equal(uint32(1)))
			})

			It("Should read a zero number of a boolean channel as false", func(
				ctx SpecContext,
			) {
				cs.Ingest(telem.UnaryFrame[uint32](4, telem.NewSeriesV[int16](3, 0)))
				result := rt.Call(ctx, "channels", "read_bool", testutil.U32(4))
				Expect(testutil.AsU32(result[0])).To(Equal(uint32(0)))
			})
		})

		Describe("read with no data", func() {
			It("Should return 0 when no data has been ingested", func(ctx SpecContext) {
				result := rt.Call(ctx, "channels", "read_f64", testutil.U32(1))
				Expect(testutil.AsF64(result[0])).To(Equal(float64(0)))
			})

			It("Should return 0 for a bool read with no data", func(ctx SpecContext) {
				result := rt.Call(ctx, "channels", "read_bool", testutil.U32(4))
				Expect(testutil.AsU32(result[0])).To(Equal(uint32(0)))
			})
		})
	})

	Describe("Node Factory", func() {
		var (
			factory rnode.Factory
			rtState *rnode.ProgramState
		)
		BeforeEach(func(ctx SpecContext) {
			factory = MustSucceed(channels.NewHost(ctx, nil, nil, nil, nil))
			g := graph.Graph{
				Nodes: []graph.Node{
					{Key: "test"},
					{Key: "producer"},
					{Key: "writer"},
				},
				Inputs: map[string]msgpack.EncodedJSON{
					"test":     {"type": "on"},
					"producer": {"type": "producer"},
					"writer":   {"type": "write"},
				},
				Edges: graph.Edges{
					{
						Source: ir.Handle{
							Node:  "producer",
							Param: ir.DefaultOutputParam,
						},
						Target: ir.Handle{Node: "writer", Param: ir.DefaultInputParam},
					},
				},
				Functions: []ir.Function{
					{Key: "on"},
					{
						Key: "producer",
						Outputs: types.Params{
							{Name: ir.DefaultOutputParam, Type: types.F32()},
						},
					},
					{
						Key: "write",
						Inputs: types.Params{
							{Name: ir.DefaultInputParam, Type: types.F32()},
						},
						Outputs: types.Params{
							{Name: ir.DefaultOutputParam, Type: types.U8()},
						},
					},
				},
			}
			analyzed, diagnostics := graph.Analyze(ctx, g, NewGraphRoot(nil))
			Expect(diagnostics).To(HaveNoDiagnostics())
			rtState = MustSucceed(rnode.New(analyzed))
		})

		Describe("Source Creation", func() {
			It("Should create source node for on type", func() {
				cfg := rnode.Config{
					Node: ir.Node{
						Type: "on",
						Outputs: types.Params{
							{Name: ir.DefaultOutputParam, Type: types.F32()},
						},
						Inputs: types.Params{
							{Name: "channel", Type: types.U32(), Value: uint32(42)},
						},
					},
					State: rtState.Node("test"),
				}
				node := MustSucceed(factory.Create(cfg))
				Expect(node).ToNot(BeNil())
			})
			It("Should parse channel from input", func() {
				cfg := rnode.Config{
					Node: ir.Node{
						Type: "on",
						Outputs: types.Params{
							{Name: ir.DefaultOutputParam, Type: types.F32()},
						},
						Inputs: types.Params{
							{Name: "channel", Type: types.U32(), Value: uint32(123)},
						},
					},
					State: rtState.Node("test"),
				}
				node := MustSucceed(factory.Create(cfg))
				Expect(node).ToNot(BeNil())
			})
			It("Should coerce channel to uint32", func() {
				cfg := rnode.Config{
					Node: ir.Node{
						Type: "on",
						Outputs: types.Params{
							{Name: ir.DefaultOutputParam, Type: types.F32()},
						},
						Inputs: types.Params{
							{Name: "channel", Type: types.U32(), Value: uint32(99)},
						},
					},
					State: rtState.Node("test"),
				}
				node := MustSucceed(factory.Create(cfg))
				Expect(node).ToNot(BeNil())
			})
		})

		Describe("Sink Creation", func() {
			It("Should create sink node for write type", func() {
				cfg := rnode.Config{
					Node: ir.Node{
						Type: "write",
						Inputs: types.Params{
							{Name: "channel", Type: types.U32(), Value: uint32(10)},
						},
					},
					State: rtState.Node("writer"),
				}
				node := MustSucceed(factory.Create(cfg))
				Expect(node).ToNot(BeNil())
			})
		})

		Describe("Error Handling", func() {
			It(
				"Should return query.ErrNotFound for unknown node type",
				func() {
					cfg := rnode.Config{
						Node: ir.Node{
							Type: "unknown",
							Inputs: types.Params{
								{Name: "channel", Type: types.U32(), Value: uint32(1)},
							},
						},
						State: rtState.Node("test"),
					}
					node, err := factory.Create(cfg)
					Expect(err).To(Equal(query.ErrNotFound))
					Expect(node).To(BeNil())
				},
			)
			It("Should return error for invalid input", func() {
				cfg := rnode.Config{
					Node: ir.Node{
						Type: "on",
						Outputs: types.Params{
							{Name: ir.DefaultOutputParam, Type: types.F32()},
						},
						Inputs: types.Params{
							{Name: "invalid", Type: types.String(), Value: "field"},
						},
					},
					State: rtState.Node("test"),
				}
				Expect(factory.Create(cfg)).Error().To(BeAValidationPathError())
			})
			It("Should return error for missing channel", func() {
				cfg := rnode.Config{
					Node: ir.Node{
						Type: "on",
						Outputs: types.Params{
							{Name: ir.DefaultOutputParam, Type: types.F32()},
						},
						Inputs: types.Params{},
					},
					State: rtState.Node("test"),
				}
				Expect(factory.Create(cfg)).Error().To(BeAValidationPathError())
			})
			It("Should return error for an on node without an output", func() {
				cfg := rnode.Config{
					Node: ir.Node{
						Key:  "test",
						Type: "on",
						Inputs: types.Params{
							{Name: "channel", Type: types.U32(), Value: uint32(42)},
						},
					},
					State: rtState.Node("test"),
				}
				Expect(factory.Create(cfg)).Error().
					To(MatchError("on node test has 0 outputs, not 1"))
			})
			It(
				"Should return error for a sink with neither a channel key nor a binding edge",
				func() {
					cfg := rnode.Config{
						Node: ir.Node{
							Type:   "write",
							Inputs: types.Params{},
						},
						State: rtState.Node("test"),
					}
					Expect(
						factory.Create(cfg),
					).Error().
						To(BeAValidationPathError())
				},
			)
		})
	})

	Describe("Source Node", func() {
		var (
			progState    *rnode.ProgramState
			channelState *channels.ProgramState
			factory      rnode.Factory
			digests      = []channels.Digest{
				{Key: 10, Name: "pressure", DataType: telem.Float32T},
				{Key: 12, DataType: telem.StringT},
				{Key: 20, DataType: telem.Int32T, Virtual: true},
			}
			clocks = map[uint32]uint32{10: 11, 12: 13}
		)
		BeforeEach(func(ctx SpecContext) {
			g := graph.Graph{
				Nodes: []graph.Node{{Key: "source"}},
				Inputs: map[string]msgpack.EncodedJSON{
					"source": {"type": "on"},
				},
				Functions: []ir.Function{{
					Key: "on",
					Outputs: types.Params{
						{Name: ir.DefaultOutputParam, Type: types.F32()},
					},
				}},
			}
			inter, diagnostics := graph.Analyze(ctx, g, NewGraphRoot(nil))
			Expect(diagnostics).To(HaveNoDiagnostics())
			channelState = newState(digests)
			progState = MustSucceed(rnode.New(inter))
			factory = MustSucceed(channels.NewHost(ctx, nil, channelState, nil, nil))
		})

		// createSource returns a source of the channel whose output has type t.
		createSource := func(ch uint32, t types.Type) rnode.Node {
			GinkgoHelper()
			return MustSucceed(factory.Create(rnode.Config{
				Node: ir.Node{
					Type: "on",
					Inputs: types.Params{
						{Name: "channel", Type: types.U32(), Value: ch},
					},
					Outputs: types.Params{{Name: ir.DefaultOutputParam, Type: t}},
				},
				State: progState.Node("source"),
			}))
		}

		// next runs the source once and returns whether it emitted and the errors
		// it reported.
		next := func(ctx SpecContext, source rnode.Node) (bool, []error) {
			var (
				emitted bool
				errs    []error
			)
			source.Next(rnode.Context{
				Context:       ctx,
				ReserveStamps: testutil.ReserveStamps(0),
				MarkChanged:   func(int) { emitted = true },
				ReportError:   func(err error) { errs = append(errs, err) },
			})
			return emitted, errs
		}

		Describe("Data Reading", func() {
			It("Should read channel data after ingestion", func(ctx SpecContext) {
				source := createSource(10, types.F32())
				fr := telem.Frame[uint32]{}
				fr = fr.Append(10, telem.NewSeriesV[float32](1.5, 2.5, 3.5))
				fr = fr.Append(11, telem.NewSeriesSecondsTSV(100, 101, 102))
				channelState.Ingest(clocked(clocks, fr))
				outputChanged, _ := next(ctx, source)
				Expect(outputChanged).To(BeTrue())
				Expect(
					*progState.Node("source").Output(0),
				).To(MatchSeries(onClock(telem.NewSeriesV[float32](1.5, 2.5, 3.5), 11)))
				Expect(
					*progState.Node("source").OutputTime(0),
				).To(MatchSeries(onClock(telem.NewSeriesSecondsTSV(100, 101, 102), 11)))
			})

			It(
				"Should keep the time range, clock, and unit of a batch trimmed at entry",
				func(ctx SpecContext) {
					source := createSource(10, types.F32())
					source.Reset(rnode.Context{Context: ctx, Now: 101 * telem.SecondTS})
					tr := telem.TimeRange{
						Start: 100 * telem.SecondTS,
						End:   103 * telem.SecondTS,
					}
					data := telem.NewSeriesV[float32](1.5, 2.5, 3.5)
					data.TimeRange = tr
					data.Clock = 11
					data.Unit = 3
					stamps := telem.NewSeriesSecondsTSV(100, 101, 102)
					stamps.TimeRange = tr
					stamps.Clock = 11
					fr := telem.Frame[uint32]{}
					fr = fr.Append(10, data)
					fr = fr.Append(11, stamps)
					channelState.Ingest(clocked(clocks, fr))
					source.Next(rnode.Context{
						Context:       ctx,
						ReserveStamps: testutil.ReserveStamps(0),
						MarkChanged:   func(int) {},
					})
					nodeState := progState.Node("source")
					out := nodeState.Output(0)
					Expect(out.Unmarshal[float32]()).To(Equal([]float32{2.5, 3.5}))
					Expect(out.TimeRange).To(Equal(tr))
					Expect(nodeState.OutputTime(0).TimeRange).To(Equal(tr))
					Expect(out.Clock).To(Equal(uint32(11)))
					Expect(out.Unit).To(Equal(uint16(3)))
					Expect(nodeState.OutputTime(0).Clock).To(Equal(uint32(11)))
				},
			)

			It(
				"Should skip a batch taken entirely before entry",
				func(ctx SpecContext) {
					nodeState := progState.Node("source")
					source := MustSucceed(factory.Create(rnode.Config{
						Node: ir.Node{
							Type: "on",
							Outputs: types.Params{
								{Name: ir.DefaultOutputParam, Type: types.F32()},
							},
							Inputs: types.Params{
								{Name: "channel", Type: types.U32(), Value: uint32(10)},
							},
						},
						State: nodeState,
					}))
					source.Reset(rnode.Context{Context: ctx, Now: 200 * telem.SecondTS})
					fr1 := telem.Frame[uint32]{}
					d1 := telem.NewSeriesV[float32](1.5, 2.5)
					d1.Alignment = telem.NewAlignment(1, 0)
					t1 := telem.NewSeriesSecondsTSV(100, 101)
					t1.Alignment = telem.NewAlignment(1, 0)
					fr1 = fr1.Append(10, d1)
					fr1 = fr1.Append(11, t1)
					channelState.Ingest(clocked(clocks, fr1))
					fr2 := telem.Frame[uint32]{}
					d2 := telem.NewSeriesV[float32](3.5)
					d2.Alignment = telem.NewAlignment(1, 2)
					t2 := telem.NewSeriesSecondsTSV(201)
					t2.Alignment = telem.NewAlignment(1, 2)
					fr2 = fr2.Append(10, d2)
					fr2 = fr2.Append(11, t2)
					channelState.Ingest(clocked(clocks, fr2))
					outputCount := 0
					source.Next(rnode.Context{
						Context:       ctx,
						ReserveStamps: testutil.ReserveStamps(0),
						MarkChanged:   func(int) { outputCount++ },
					})
					Expect(outputCount).To(Equal(1))
					Expect(*nodeState.Output(0)).To(MatchSeries(onClock(d2, 11)))
				},
			)

			It("Should trim a string batch at entry", func(ctx SpecContext) {
				nodeState := progState.Node("source")
				source := MustSucceed(factory.Create(rnode.Config{
					Node: ir.Node{
						Type: "on",
						Outputs: types.Params{
							{Name: ir.DefaultOutputParam, Type: types.String()},
						},
						Inputs: types.Params{
							{Name: "channel", Type: types.U32(), Value: uint32(12)},
						},
					},
					State: nodeState,
				}))
				source.Reset(rnode.Context{Context: ctx, Now: 101 * telem.SecondTS})
				fr := telem.Frame[uint32]{}
				fr = fr.Append(12, telem.NewSeriesV("a", "b", "c"))
				fr = fr.Append(13, telem.NewSeriesSecondsTSV(100, 101, 102))
				channelState.Ingest(clocked(clocks, fr))
				source.Next(rnode.Context{
					Context:       ctx,
					ReserveStamps: testutil.ReserveStamps(0),
					MarkChanged:   func(int) {},
				})
				Expect(
					nodeState.Output(0).Unmarshal[string](),
				).To(Equal([]string{"b", "c"}))
				Expect(nodeState.OutputTime(0).Unmarshal[telem.TimeStamp]()).To(Equal(
					[]telem.TimeStamp{101 * telem.SecondTS, 102 * telem.SecondTS},
				))
			})

			It("Should handle a channel without a clock", func(ctx SpecContext) {
				source := createSource(20, types.I32())
				fr := telem.UnaryFrame[uint32](20, telem.NewSeriesV[int32](100, 200))
				channelState.Ingest(clocked(clocks, fr))
				outputChanged, _ := next(ctx, source)
				Expect(outputChanged).To(BeTrue())
				Expect(
					*progState.Node("source").Output(0),
				).To(MatchSeries(telem.NewSeriesV[int32](100, 200)))
				Expect(
					progState.Node("source").OutputTime(0).DataType,
				).To(Equal(telem.TimestampT))
			})

			It("Should not trigger on empty channel", func(ctx SpecContext) {
				source := createSource(999, types.F32())
				outputChanged, _ := next(ctx, source)
				Expect(outputChanged).To(BeFalse())
			})

			It(
				"Should generate a time series matching the current series length for virtual channels with accumulated reads",
				func(ctx SpecContext) {
					source := createSource(20, types.I32())
					nodeState := progState.Node("source")
					d1 := telem.NewSeriesV[int32](10, 20, 30)
					d1.Alignment = telem.NewAlignment(1, 0)
					channelState.Ingest(
						clocked(clocks, telem.UnaryFrame[uint32](20, d1)),
					)

					triggered, _ := next(ctx, source)
					Expect(triggered).To(BeTrue())
					Expect(nodeState.Output(0).Len()).To(Equal(int64(3)))
					Expect(nodeState.OutputTime(0).Len()).To(Equal(int64(3)))

					channelState.ClearReads()

					d2 := telem.NewSeriesV[int32](40, 50)
					d2.Alignment = telem.NewAlignment(1, 3)
					channelState.Ingest(
						clocked(clocks, telem.UnaryFrame[uint32](20, d2)),
					)

					triggered, _ = next(ctx, source)
					Expect(triggered).To(BeTrue())
					Expect(nodeState.Output(0).Len()).To(Equal(int64(2)))
					Expect(nodeState.OutputTime(0).Len()).To(Equal(int64(2)),
						"time series length must match data series length, not total accumulated read buffer length")
				},
			)

			It(
				"Should stamp virtual channel reads from the cycle",
				func(ctx SpecContext) {
					source := createSource(20, types.I32())
					nodeState := progState.Node("source")
					for i := range 10 {
						d := telem.NewSeriesV(int32(i))
						d.Alignment = telem.NewAlignment(1, uint32(i))
						channelState.Ingest(
							clocked(clocks, telem.UnaryFrame[uint32](20, d)),
						)

						var triggered bool
						now := telem.SecondTS * telem.TimeStamp(i+1)
						source.Next(
							rnode.Context{
								Context:       ctx,
								ReserveStamps: testutil.ReserveStamps(now),
								Now:           now,
								MarkChanged:   func(int) { triggered = true },
							},
						)
						Expect(triggered).To(BeTrue())
						ts := nodeState.OutputTime(0).ValueAt[telem.TimeStamp](0)
						Expect(ts).To(Equal(now))
						channelState.ClearReads()
					}
				},
			)

			It("Should handle multiple series in MultiSeries", func(ctx SpecContext) {
				nodeState := progState.Node("source")
				source := MustSucceed(factory.Create(rnode.Config{
					Node: ir.Node{
						Type: "on",
						Outputs: types.Params{
							{Name: ir.DefaultOutputParam, Type: types.F32()},
						},
						Inputs: types.Params{
							{Name: "channel", Type: types.U32(), Value: uint32(10)},
						},
					},
					State: nodeState,
				}))
				fr1 := telem.Frame[uint32]{}
				d1 := telem.NewSeriesV[float32](1.0)
				d1.Alignment = telem.NewAlignment(1, 0)
				t1 := telem.NewSeriesSecondsTSV(10)
				t1.Alignment = telem.NewAlignment(1, 0)
				fr1 = fr1.Append(10, d1)
				fr1 = fr1.Append(11, t1)
				channelState.Ingest(clocked(clocks, fr1))

				fr2 := telem.Frame[uint32]{}
				d2 := telem.NewSeriesV[float32](1.0)
				d2.Alignment = telem.NewAlignment(1, 1)
				t2 := telem.NewSeriesSecondsTSV(10)
				t2.Alignment = telem.NewAlignment(1, 1)
				fr2 = fr2.Append(10, d2)
				fr2 = fr2.Append(11, t2)
				channelState.Ingest(clocked(clocks, fr2))

				outputCount := 0

				source.Next(
					rnode.Context{
						Context:       ctx,
						ReserveStamps: testutil.ReserveStamps(0),
						MarkChanged:   func(int) { outputCount++ },
					},
				)
				Expect(outputCount).To(Equal(1))
				o := nodeState.Output(0)
				Expect(*o).To(MatchSeries(onClock(d1, 11)))
				ot := nodeState.OutputTime(0)
				Expect(*ot).To(MatchSeries(onClock(t1, 11)))

				source.Next(
					rnode.Context{
						Context:       ctx,
						ReserveStamps: testutil.ReserveStamps(0),
						MarkChanged:   func(int) { outputCount++ },
					},
				)
				Expect(outputCount).To(Equal(2))
				o = nodeState.Output(0)
				Expect(*o).To(MatchSeries(onClock(d2, 11)))
				ot = nodeState.OutputTime(0)
				Expect(*ot).To(MatchSeries(onClock(t2, 11)))
			})
		})

		Describe("Data types", func() {
			It("Should convert a series of another type to the output type", func(
				ctx SpecContext,
			) {
				source := createSource(10, types.F32())
				fr := telem.Frame[uint32]{}
				fr = fr.Append(10, telem.NewSeriesV[int16](-1, 300))
				fr = fr.Append(11, telem.NewSeriesSecondsTSV(100, 101))
				channelState.Ingest(clocked(clocks, fr))
				emitted, errs := next(ctx, source)
				Expect(emitted).To(BeTrue())
				Expect(errs).To(BeEmpty())
				Expect(*progState.Node("source").Output(0)).
					To(MatchSeries(onClock(telem.NewSeriesV[float32](-1, 300), 11)))
			})

			It("Should emit a uuid series as the canonical text of each value", func(
				ctx SpecContext,
			) {
				source := createSource(10, types.String())
				id := uuid.New()
				fr := telem.Frame[uint32]{}
				fr = fr.Append(10, telem.NewSeriesV(id))
				fr = fr.Append(11, telem.NewSeriesSecondsTSV(100))
				channelState.Ingest(clocked(clocks, fr))
				emitted, errs := next(ctx, source)
				Expect(errs).To(BeEmpty())
				Expect(emitted).To(BeTrue())
				Expect(*progState.Node("source").Output(0)).
					To(MatchSeriesData(telem.NewSeriesV(id.String())))
			})

			// A sample out of the output's range, or a NaN to an integer, fails loud.
			// The node skips the series and reports it.
			It("Should skip and report a series with a sample out of the output range",
				func(ctx SpecContext) {
					source := createSource(10, types.U8())
					fr := telem.Frame[uint32]{}
					fr = fr.Append(10, telem.NewSeriesV[int16](300, -1))
					fr = fr.Append(11, telem.NewSeriesSecondsTSV(100, 101))
					channelState.Ingest(clocked(clocks, fr))
					emitted, errs := next(ctx, source)
					Expect(emitted).To(BeFalse())
					Expect(errs).To(HaveLen(1))
					emitted, errs = next(ctx, source)
					Expect(emitted).To(BeFalse())
					Expect(errs).To(BeEmpty(), "a skipped series must not report again")
				})

			It(
				"Should name a channel by its key when the program does not hold its name",
				func(ctx SpecContext) {
					source := createSource(20, types.I32())
					channelState.Ingest(clocked(
						clocks,
						telem.UnaryFrame[uint32](20, telem.NewSeriesV("a")),
					))
					_, errs := next(ctx, source)
					Expect(errs).To(ConsistOf(
						MatchError(
							"channel 20: cannot convert a string series to int32",
						),
					))
				},
			)

			It("Should name the channel, the sample, and both types out of range", func(
				ctx SpecContext,
			) {
				source := createSource(10, types.U8())
				fr := telem.Frame[uint32]{}
				fr = fr.Append(10, telem.NewSeriesV[int16](300))
				fr = fr.Append(11, telem.NewSeriesSecondsTSV(100))
				channelState.Ingest(clocked(clocks, fr))
				_, errs := next(ctx, source)
				Expect(errs).To(ConsistOf(SatisfyAll(
					MatchError(ContainSubstring(
						"channel pressure (10): value 300 of an int16 series is out of range " +
							"of uint8",
					)),
				)))
			})

			It(
				"Should skip and report a NaN for an integer output",
				func(ctx SpecContext) {
					source := createSource(10, types.I32())
					fr := telem.Frame[uint32]{}
					fr = fr.Append(10, telem.NewSeriesV(math.NaN()))
					fr = fr.Append(11, telem.NewSeriesSecondsTSV(100))
					channelState.Ingest(clocked(clocks, fr))
					emitted, errs := next(ctx, source)
					Expect(emitted).To(BeFalse())
					Expect(errs).To(HaveLen(1))
				},
			)

			It(
				"Should truncate a float in range toward zero for an integer output",
				func(
					ctx SpecContext,
				) {
					source := createSource(10, types.I32())
					fr := telem.Frame[uint32]{}
					fr = fr.Append(10, telem.NewSeriesV(2.9, -2.9))
					fr = fr.Append(11, telem.NewSeriesSecondsTSV(100, 101))
					channelState.Ingest(clocked(clocks, fr))
					emitted, errs := next(ctx, source)
					Expect(emitted).To(BeTrue())
					Expect(errs).To(BeEmpty())
					Expect(*progState.Node("source").Output(0)).
						To(MatchSeries(onClock(telem.NewSeriesV[int32](2, -2), 11)))
				},
			)

			It("Should read a JSON series as a string inside Arc", func(
				ctx SpecContext,
			) {
				source := createSource(12, types.String())
				text := telem.NewSeriesV(`{"a":1}`)
				fr := telem.Frame[uint32]{}
				fr = fr.Append(12, telem.Series{DataType: telem.JSONT, Data: text.Data})
				fr = fr.Append(13, telem.NewSeriesSecondsTSV(100))
				channelState.Ingest(clocked(clocks, fr))
				emitted, _ := next(ctx, source)
				Expect(emitted).To(BeTrue())
				Expect(*progState.Node("source").Output(0)).
					To(MatchSeries(onClock(text, 13)))
			})

			It("Should report text against a number output and keep running", func(
				ctx SpecContext,
			) {
				source := createSource(10, types.F32())
				fr := telem.Frame[uint32]{}
				fr = fr.Append(10, telem.NewSeriesV("a"))
				fr = fr.Append(11, telem.NewSeriesSecondsTSV(100))
				channelState.Ingest(clocked(clocks, fr))
				emitted, errs := next(ctx, source)
				Expect(emitted).To(BeFalse())
				Expect(errs).To(ConsistOf(
					MatchError(
						"channel pressure (10): cannot convert a string series to float32",
					),
				))
				fr = telem.Frame[uint32]{}
				fr = fr.Append(10, aligned(telem.NewSeriesV[float32](2), 1))
				fr = fr.Append(11, aligned(telem.NewSeriesSecondsTSV(101), 1))
				channelState.Ingest(clocked(clocks, fr))
				emitted, errs = next(ctx, source)
				Expect(emitted).To(BeTrue())
				Expect(errs).To(BeEmpty())
				Expect(*progState.Node("source").Output(0)).
					To(MatchSeries(onClock(aligned(telem.NewSeriesV[float32](2), 1), 11)))
			})
		})

		Describe("Reset", func() {
			It(
				"Should advance the watermark to prevent stale data from triggering",
				func(ctx SpecContext) {
					source := createSource(10, types.F32())
					d1 := telem.NewSeriesV[float32](1.0)
					d1.Alignment = telem.NewAlignment(1, 0)
					t1 := telem.NewSeriesSecondsTSV(100)
					t1.Alignment = telem.NewAlignment(1, 0)
					fr1 := telem.Frame[uint32]{}
					fr1 = fr1.Append(10, d1)
					fr1 = fr1.Append(11, t1)
					channelState.Ingest(clocked(clocks, fr1))

					source.Reset(rnode.Context{})

					triggered, _ := next(ctx, source)
					Expect(
						triggered,
					).To(BeFalse(), "stale pre-reset data should not trigger the source")

					d2 := telem.NewSeriesV[float32](2.0)
					d2.Alignment = telem.NewAlignment(2, 0)
					t2 := telem.NewSeriesSecondsTSV(200)
					t2.Alignment = telem.NewAlignment(2, 0)
					fr2 := telem.Frame[uint32]{}
					fr2 = fr2.Append(10, d2)
					fr2 = fr2.Append(11, t2)
					channelState.Ingest(clocked(clocks, fr2))

					triggered, _ = next(ctx, source)
					Expect(
						triggered,
					).To(BeTrue(), "data written after reset should trigger the source")
				},
			)
			It("Should be a no-op when channel has no data", func(ctx SpecContext) {
				source := createSource(10, types.F32())
				Expect(func() { source.Reset(rnode.Context{}) }).ToNot(Panic())
				triggered, _ := next(ctx, source)
				Expect(triggered).To(BeFalse())
			})
		})

		Describe("Alignment Validation", func() {
			It(
				"Should skip data when its time is missing",
				func(ctx SpecContext) {
					source := createSource(10, types.F32())
					fr1 := telem.Frame[uint32]{}
					fr1 = fr1.Append(10, telem.NewSeriesV[float32](1.0))
					fr1 = fr1.Append(11, telem.NewSeriesSecondsTSV(10))
					channelState.Ingest(clocked(clocks, fr1))
					fr2 := telem.Frame[uint32]{}
					fr2 = fr2.Append(10, telem.NewSeriesV[float32](2.0))
					channelState.Ingest(clocked(clocks, fr2))
					callCount := 0
					source.Next(
						rnode.Context{
							Context:       ctx,
							ReserveStamps: testutil.ReserveStamps(0),
							MarkChanged:   func(int) { callCount++ },
						},
					)
					Expect(callCount).To(Equal(1))
				},
			)

			It("Should skip data when alignment mismatch", func(ctx SpecContext) {
				g2 := graph.Graph{
					Nodes: []graph.Node{{Key: "misaligned"}},
					Inputs: map[string]msgpack.EncodedJSON{
						"misaligned": {"type": "on"},
					},
					Functions: []ir.Function{
						{
							Key: "on",
							Outputs: types.Params{
								{Name: ir.DefaultOutputParam, Type: types.F64()},
							},
						},
					},
				}
				mod := MustSucceed(channels.NewHost(ctx, nil, channelState, nil, nil))
				analyzed2, diagnostics2 := graph.Analyze(ctx, g2, NewGraphRoot(nil))
				Expect(diagnostics2).To(HaveNoDiagnostics())
				s2 := MustSucceed(rnode.New(analyzed2))
				channelState := newState([]channels.Digest{
					{Key: 30, DataType: telem.Float64T},
				})
				source := MustSucceed(mod.Create(rnode.Config{
					Node: ir.Node{
						Type: "on",
						Outputs: types.Params{
							{Name: ir.DefaultOutputParam, Type: types.F64()},
						},
						Inputs: types.Params{
							{Name: "channel", Type: types.U32(), Value: uint32(30)},
						},
					},
					State: s2.Node("misaligned"),
				}))
				dataSeries := telem.NewSeriesV(1.0, 2.0)
				dataSeries.Alignment = 100
				timeSeries := telem.NewSeriesSecondsTSV(10, 20)
				timeSeries.Alignment = 200
				fr := telem.Frame[uint32]{}
				fr = fr.Append(30, dataSeries)
				fr = fr.Append(31, timeSeries)
				channelState.Ingest(fr)
				outputCount := 0
				source.Next(
					rnode.Context{
						Context:       ctx,
						ReserveStamps: testutil.ReserveStamps(0),
						MarkChanged:   func(int) { outputCount++ },
					},
				)
				Expect(outputCount).To(Equal(0))
			})
		})
	})

	Describe("Clock Pairing", func() {
		// An `on` source must pair a data sample with its co-written time sample by
		// ALIGNMENT, not buffer position: a shared clock accumulates more series than
		// any one data channel, so position pairing picks a wrong time and stalls.
		var (
			progState    *rnode.ProgramState
			channelState *channels.ProgramState
			factory      rnode.Factory
			digests      = []channels.Digest{
				{Key: 10, DataType: telem.Float32T},
				{Key: 12, DataType: telem.Float32T},
				{Key: 14, DataType: telem.Float32T},
				{Key: 16, DataType: telem.Float32T},
				{Key: 30, DataType: telem.Float32T},
				{Key: 31, DataType: telem.TimestampT},
				{Key: 40, DataType: telem.Float32T, Virtual: true},
			}
			clocks = map[uint32]uint32{10: 99, 12: 99, 14: 99, 16: 99, 30: 31}
		)
		// Channels 10/12/14/16 share clock 99; 30 is on channel 31, a time channel that
		// is its own clock; 40 has none. Node keys s0..s7 let a test bind up to eight
		// `on` sources.
		BeforeEach(func(ctx SpecContext) {
			g := graph.Graph{
				Nodes: []graph.Node{
					{Key: "s0"},
					{Key: "s1"},
					{Key: "s2"},
					{Key: "s3"},
					{Key: "s4"},
					{Key: "s5"},
					{Key: "s6"},
					{Key: "s7"},
				},
				Inputs: map[string]msgpack.EncodedJSON{
					"s0": {"type": "on"}, "s1": {"type": "on"},
					"s2": {"type": "on"}, "s3": {"type": "on"},
					"s4": {"type": "on"}, "s5": {"type": "on"},
					"s6": {"type": "on"}, "s7": {"type": "on"},
				},
				Functions: []ir.Function{
					{
						Key: "on",
						Outputs: types.Params{
							{Name: ir.DefaultOutputParam, Type: types.F32()},
						},
					},
				},
			}
			inter, diagnostics := graph.Analyze(ctx, g, NewGraphRoot(nil))
			Expect(diagnostics).To(HaveNoDiagnostics())
			channelState = newState(digests)
			progState = MustSucceed(rnode.New(inter))
			factory = MustSucceed(channels.NewHost(ctx, nil, channelState, nil, nil))
		})

		keys := []string{"s0", "s1", "s2", "s3", "s4", "s5", "s6", "s7"}

		newSource := func(nodeKey string, ch uint32) rnode.Node {
			GinkgoHelper()
			return MustSucceed(factory.Create(rnode.Config{
				Node: ir.Node{
					Type: "on",
					Outputs: types.Params{
						{Name: ir.DefaultOutputParam, Type: types.F32()},
					},
					Inputs: types.Params{
						{Name: "channel", Type: types.U32(), Value: ch},
					},
				},
				State: progState.Node(nodeKey),
			}))
		}
		// writeData co-writes a data sample and its timestamp at the SAME
		// alignment, as cesium delivers a data channel written with its time.
		writeData := func(dataKey, clock uint32, value float32, ts telem.TimeStamp, a telem.Alignment) {
			d := telem.NewSeriesV(value)
			d.Alignment = a
			t := telem.NewSeriesV(ts)
			t.Alignment = a
			fr := telem.Frame[uint32]{}
			fr = fr.Append(clock, t)
			fr = fr.Append(dataKey, d)
			channelState.Ingest(clocked(clocks, fr))
		}
		// writeTimeNoise writes a lone time sample: another channel sharing
		// clock being written, which the relay still delivers to arc.
		writeTimeNoise := func(clock uint32, ts telem.TimeStamp, a telem.Alignment) {
			t := telem.NewSeriesV(ts)
			t.Alignment = a
			channelState.Ingest(clocked(clocks, telem.UnaryFrame(clock, t)))
		}
		// writeDataOnly writes a data sample with no accompanying time sample.
		writeDataOnly := func(dataKey uint32, value float32, a telem.Alignment) {
			d := telem.NewSeriesV(value)
			d.Alignment = a
			channelState.Ingest(clocked(clocks, telem.UnaryFrame(dataKey, d)))
		}
		// writeTimes writes a time series of several samples, as a read delivers
		// a time whose data channels start partway through it.
		writeTimes := func(
			clock uint32,
			a telem.Alignment,
			stamps ...telem.TimeStamp,
		) {
			t := telem.NewSeriesV(stamps...)
			t.Alignment = a
			channelState.Ingest(clocked(clocks, telem.UnaryFrame(clock, t)))
		}

		firesOn := func(ctx SpecContext, src rnode.Node) bool {
			f := false
			src.Next(
				rnode.Context{
					Context:       ctx,
					ReserveStamps: testutil.ReserveStamps(0),
					MarkChanged:   func(int) { f = true },
				},
			)
			return f
		}
		emittedValue := func(nodeKey string) float32 {
			return progState.Node(nodeKey).Output(0).ValueAt[float32](-1)
		}
		emittedTS := func(nodeKey string) telem.TimeStamp {
			return progState.Node(nodeKey).OutputTime(0).ValueAt[telem.TimeStamp](-1)
		}
		// al builds an alignment in the common shared streaming domain (1).
		al := func(sample uint32) telem.Alignment { return telem.NewAlignment(1, sample) }

		Describe("Dedicated clock (baseline)", func() {
			It(
				"Should fire on a co-written data and time sample",
				func(ctx SpecContext) {
					src := newSource("s0", 30)
					writeData(30, 31, 42, 1000, al(0))
					Expect(firesOn(ctx, src)).To(BeTrue())
					Expect(emittedValue("s0")).To(Equal(float32(42)))
					Expect(emittedTS("s0")).To(Equal(telem.TimeStamp(1000)))
				},
			)

			It("Should fire on every consecutive write", func(ctx SpecContext) {
				src := newSource("s0", 30)
				for i := range uint32(20) {
					writeData(30, 31, float32(i), telem.TimeStamp(1000+i), al(i))
					Expect(firesOn(ctx, src)).To(BeTrue(), "write %d must fire", i)
					Expect(emittedValue("s0")).To(Equal(float32(i)))
					channelState.ClearReads()
				}
			})

			It("Should not re-fire the same stale sample", func(ctx SpecContext) {
				src := newSource("s0", 30)
				writeData(30, 31, 42, 1000, al(5))
				Expect(firesOn(ctx, src)).To(BeTrue())
				Expect(firesOn(ctx, src)).To(BeFalse(), "stale sample must not re-fire")
			})

			DescribeTable("Should fire across alignment domains",
				func(ctx SpecContext, domain uint32) {
					src := newSource("s0", 30)
					writeData(30, 31, 7, 2000, telem.NewAlignment(domain, 0))
					Expect(firesOn(ctx, src)).To(BeTrue())
					Expect(emittedValue("s0")).To(Equal(float32(7)))
					Expect(emittedTS("s0")).To(Equal(telem.TimeStamp(2000)))
				},
				Entry("committed low domain", uint32(0)),
				Entry("committed mid domain", uint32(500)),
				Entry("leading (ZeroLeading) domain", uint32(1<<31)),
				Entry("leading domain + offset", uint32(1<<31+5)),
			)
		})

		Describe("Shared clock", func() {
			DescribeTable(
				"Should fire for its channel regardless of shared clock noise placement",
				func(ctx SpecContext, noiseBefore, noiseAfter int) {
					src := newSource("s0", 10)
					var s uint32
					for range noiseBefore {
						writeTimeNoise(99, telem.TimeStamp(s), al(s))
						s++
					}
					writeData(10, 99, 42, 7000, al(s))
					s++
					for range noiseAfter {
						writeTimeNoise(99, telem.TimeStamp(s), al(s))
						s++
					}
					Expect(firesOn(ctx, src)).To(BeTrue(),
						"source must fire; its co-written time is present, just not at position i")
					Expect(emittedValue("s0")).To(Equal(float32(42)))
					Expect(emittedTS("s0")).To(Equal(telem.TimeStamp(7000)))
				},
				Entry("no noise", 0, 0),
				Entry("noise before", 3, 0),
				Entry("noise after", 0, 3),
				Entry("noise both sides", 3, 3),
				Entry("heavy noise before", 25, 0),
				Entry("heavy noise after", 0, 25),
				Entry("heavy noise both sides", 25, 25),
				Entry("buried very deep", 60, 60),
			)

			It(
				"Should emit the co-written timestamp, not a neighboring one",
				func(ctx SpecContext) {
					src := newSource("s0", 10)
					writeTimeNoise(99, 111, al(0))
					writeTimeNoise(99, 222, al(1))
					writeData(10, 99, 42, 999, al(2))
					writeTimeNoise(99, 333, al(3))
					Expect(firesOn(ctx, src)).To(BeTrue())
					Expect(emittedTS("s0")).To(Equal(telem.TimeStamp(999)),
						"must pair with the time sample co-written with the data (alignment 2)")
					Expect(emittedValue("s0")).To(Equal(float32(42)))
				},
			)

			It(
				"Should fire each of two channels sharing one clock",
				func(ctx SpecContext) {
					srcA := newSource("s0", 10)
					srcB := newSource("s1", 12)
					writeTimeNoise(99, 100, al(0))
					writeData(10, 99, 42, 200, al(1))
					writeTimeNoise(99, 300, al(2))
					writeData(12, 99, 77, 400, al(3))
					writeTimeNoise(99, 500, al(4))
					Expect(firesOn(ctx, srcA)).To(BeTrue())
					Expect(emittedValue("s0")).To(Equal(float32(42)))
					Expect(emittedTS("s0")).To(Equal(telem.TimeStamp(200)))
					Expect(firesOn(ctx, srcB)).To(BeTrue())
					Expect(emittedValue("s1")).To(Equal(float32(77)))
					Expect(emittedTS("s1")).To(Equal(telem.TimeStamp(400)))
				},
			)

			DescribeTable("Should fire every channel sharing one clock",
				func(ctx SpecContext, n int) {
					chans := []uint32{10, 12, 14, 16}
					srcs := make([]rnode.Node, n)
					for i := range n {
						srcs[i] = newSource(keys[i], chans[i])
					}
					var s uint32
					for i := range n {
						writeTimeNoise(99, telem.TimeStamp(s), al(s))
						s++
						writeData(
							chans[i],
							99,
							float32(100+i),
							telem.TimeStamp(1000+i),
							al(s),
						)
						s++
						writeTimeNoise(99, telem.TimeStamp(s), al(s))
						s++
					}
					for i := range n {
						Expect(
							firesOn(ctx, srcs[i]),
						).To(BeTrue(), "channel %d must fire", i)
						Expect(emittedValue(keys[i])).To(Equal(float32(100 + i)))
					}
				},
				Entry("two channels", 2),
				Entry("three channels", 3),
				Entry("four channels", 4),
			)

			It(
				"Should fire both channels when written in separate frames",
				func(ctx SpecContext) {
					srcA := newSource("s0", 10)
					srcB := newSource("s1", 12)
					writeData(10, 99, 42, 100, al(0))
					Expect(firesOn(ctx, srcA)).To(BeTrue())
					Expect(firesOn(ctx, srcB)).To(BeFalse(), "b not written yet")
					channelState.ClearReads()
					writeData(12, 99, 77, 101, al(1))
					Expect(firesOn(ctx, srcB)).To(BeTrue())
					Expect(emittedValue("s1")).To(Equal(float32(77)))
					Expect(emittedTS("s1")).To(Equal(telem.TimeStamp(101)))
				},
			)
		})

		Describe("Single write fires each source once", func() {
			fireCount := func(ctx SpecContext, src rnode.Node) int {
				count := 0
				src.Next(
					rnode.Context{
						Context:       ctx,
						ReserveStamps: testutil.ReserveStamps(0),
						MarkChanged:   func(int) { count++ },
					},
				)
				return count
			}

			DescribeTable(
				"Should fire each shared clock channel exactly once per write",
				func(ctx SpecContext, n int) {
					chans := []uint32{10, 12, 14, 16}
					srcs := make([]rnode.Node, n)
					for i := range n {
						srcs[i] = newSource(keys[i], chans[i])
					}
					for i := range n {
						writeData(
							chans[i],
							99,
							float32(100+i),
							telem.TimeStamp(1000+i),
							al(uint32(i)),
						)
					}
					for i := range n {
						Expect(
							fireCount(ctx, srcs[i]),
						).To(Equal(1), "channel %d must fire once", i)
						Expect(
							progState.Node(keys[i]).Output(0).Len(),
						).To(Equal(int64(1)),
							"channel %d must emit one sample, not the shared clock buffer", i)
						Expect(
							fireCount(ctx, srcs[i]),
						).To(Equal(0), "channel %d must not re-fire", i)
					}
				},
				Entry("two channels", 2),
				Entry("three channels", 3),
				Entry("four channels", 4),
			)

			It(
				"Should fire once despite a heavily populated shared clock",
				func(ctx SpecContext) {
					src := newSource("s0", 10)
					var s uint32
					for range 20 {
						writeTimeNoise(99, telem.TimeStamp(s), al(s))
						s++
					}
					writeData(10, 99, 42, 9000, al(s))
					s++
					for range 20 {
						writeTimeNoise(99, telem.TimeStamp(s), al(s))
						s++
					}
					Expect(
						fireCount(ctx, src),
					).To(Equal(1), "one data sample must fire once")
					Expect(progState.Node("s0").Output(0).Len()).To(Equal(int64(1)))
					Expect(emittedValue("s0")).To(Equal(float32(42)))
					Expect(
						fireCount(ctx, src),
					).To(Equal(0), "must not re-fire without new data")
				},
			)
		})

		Describe("Sustained high-rate (permanent-stall regression)", func() {
			DescribeTable("Should keep firing under sustained shared clock writes",
				func(ctx SpecContext, noiseBefore, noiseAfter int) {
					src := newSource("s0", 10)
					var s uint32
					fires := 0
					const cycles = 40
					for c := range cycles {
						for range noiseBefore {
							writeTimeNoise(99, telem.TimeStamp(s), al(s))
							s++
						}
						writeData(10, 99, float32(c), telem.TimeStamp(1000+c), al(s))
						s++
						for range noiseAfter {
							writeTimeNoise(99, telem.TimeStamp(s), al(s))
							s++
						}
						if firesOn(ctx, src) {
							fires++
						}
						channelState.ClearReads()
					}
					Expect(fires).To(Equal(cycles),
						"the on-source must fire every cycle it is written")
				},
				Entry("no noise", 0, 0),
				Entry("noise before only", 3, 0),
				Entry("noise after only", 0, 3),
				Entry("noise both sides", 3, 3),
				Entry("heavy noise both sides", 20, 20),
			)

			It(
				"Should fire all four fridge sensors every cycle on a shared 50Hz clock",
				func(ctx SpecContext) {
					chans := []uint32{10, 12, 14, 16}
					srcs := make([]rnode.Node, len(chans))
					for i := range srcs {
						srcs[i] = newSource(keys[i], chans[i])
					}
					var s uint32
					fires := make([]int, len(chans))
					const cycles = 50
					for c := range cycles {
						for i, ch := range chans {
							writeData(
								ch,
								99,
								float32(10+i),
								telem.TimeStamp(1000+c),
								al(s),
							)
							s++
						}
						for i := range srcs {
							if firesOn(ctx, srcs[i]) {
								fires[i]++
							}
						}
						channelState.ClearReads()
					}
					for i := range fires {
						Expect(fires[i]).To(Equal(cycles), "sensor %d stalled", i)
					}
				},
			)
		})

		Describe("High-water mark and ordering", func() {
			It("Should ignore data below the high-water mark", func(ctx SpecContext) {
				src := newSource("s0", 10)
				writeData(10, 99, 1, 100, al(5))
				Expect(firesOn(ctx, src)).To(BeTrue())
				channelState.ClearReads()
				writeData(10, 99, 2, 90, al(2))
				Expect(
					firesOn(ctx, src),
				).To(BeFalse(), "below-watermark sample must not fire")
			})

			It(
				"Should keep the mark through a dropped stale series",
				func(ctx SpecContext) {
					src := newSource("s0", 10)
					writeData(10, 99, 1, 100, al(5))
					Expect(firesOn(ctx, src)).To(BeTrue())
					channelState.ClearReads()
					writeData(10, 99, 2, 90, al(2))
					Expect(firesOn(ctx, src)).To(BeFalse())
					channelState.ClearReads()
					writeData(10, 99, 3, 95, al(4))
					Expect(
						firesOn(ctx, src),
					).To(BeFalse(), "a stale series must not move the mark back")
				},
			)

			It("Should not fire again without new data", func(ctx SpecContext) {
				src := newSource("s0", 10)
				writeTimeNoise(99, 10, al(0))
				writeData(10, 99, 5, 20, al(1))
				writeTimeNoise(99, 30, al(2))
				Expect(firesOn(ctx, src)).To(BeTrue())
				Expect(firesOn(ctx, src)).To(BeFalse())
				Expect(firesOn(ctx, src)).To(BeFalse())
			})
		})

		Describe("Partial time series", func() {
			writeDataSeries := func(
				dataKey uint32,
				a telem.Alignment,
				values ...float32,
			) {
				d := telem.NewSeriesV(values...)
				d.Alignment = a
				channelState.Ingest(clocked(clocks, telem.UnaryFrame(dataKey, d)))
			}
			It(
				"Should pair data with the samples of the time series that holds it",
				func(ctx SpecContext) {
					src := newSource("s0", 10)
					writeTimes(99, al(0), 100, 200, 300, 400)
					writeDataSeries(10, al(1), 42, 43)
					Expect(firesOn(ctx, src)).To(BeTrue())
					out := *progState.Node("s0").OutputTime(0)
					Expect(out).To(MatchSeriesDataV[telem.TimeStamp](200, 300))
					Expect(out.Alignment).To(Equal(al(1)))
					Expect(emittedValue("s0")).To(Equal(float32(43)))
				},
			)
			It(
				"Should trim the time series to a data series that ends before it",
				func(ctx SpecContext) {
					src := newSource("s0", 10)
					writeTimes(99, al(0), 100, 200, 300, 400)
					writeDataSeries(10, al(0), 42, 43)
					Expect(firesOn(ctx, src)).To(BeTrue())
					out := *progState.Node("s0").OutputTime(0)
					Expect(out).To(MatchSeriesDataV[telem.TimeStamp](100, 200))
					Expect(emittedTS("s0")).To(Equal(telem.TimeStamp(200)))
				},
			)
			It(
				"Should not fire when the data runs past the end of the time series",
				func(ctx SpecContext) {
					src := newSource("s0", 10)
					writeTimes(99, al(0), 100, 200)
					writeDataSeries(10, al(1), 42, 43)
					Expect(firesOn(ctx, src)).To(BeFalse(),
						"the second data sample has no time sample")
				},
			)
		})

		Describe("Late or missing time", func() {
			It(
				"Should not fire until the matching time sample arrives",
				func(ctx SpecContext) {
					src := newSource("s0", 10)
					writeTimeNoise(99, 100, al(0))
					writeDataOnly(10, 42, al(5))
					Expect(firesOn(ctx, src)).To(BeFalse(),
						"no time sample matches the data's alignment yet")
					writeTimeNoise(99, 555, al(5))
					Expect(firesOn(ctx, src)).To(BeTrue())
					Expect(emittedValue("s0")).To(Equal(float32(42)))
					Expect(emittedTS("s0")).To(Equal(telem.TimeStamp(555)))
				},
			)

			It(
				"Should not fire when no time matches the data's alignment",
				func(ctx SpecContext) {
					src := newSource("s0", 10)
					writeTimeNoise(99, 100, al(0))
					writeTimeNoise(99, 200, al(1))
					writeTimeNoise(99, 300, al(2))
					writeDataOnly(10, 42, al(9))
					Expect(firesOn(ctx, src)).To(BeFalse(),
						"data must not be paired with an unrelated time sample")
				},
			)
		})

		Describe("No clock (virtual-style channel)", func() {
			It(
				"Should synthesize timestamps and fire for a channel with no clock",
				func(ctx SpecContext) {
					src := newSource("s0", 40)
					writeDataOnly(40, 42, al(0))
					Expect(firesOn(ctx, src)).To(BeTrue())
					Expect(emittedValue("s0")).To(Equal(float32(42)))
					Expect(progState.Node("s0").OutputTime(0).Len()).To(Equal(int64(1)))
				},
			)
		})

		Describe("Reset", func() {
			It(
				"Should ignore buried pre-reset data after reset, then fire on new data",
				func(ctx SpecContext) {
					src := newSource("s0", 10)
					writeTimeNoise(99, 100, al(0))
					writeData(10, 99, 1, 200, al(1))
					writeTimeNoise(99, 300, al(2))
					src.Reset(rnode.Context{})
					Expect(
						firesOn(ctx, src),
					).To(BeFalse(), "pre-reset data must not fire after reset")
					channelState.ClearReads()
					writeData(10, 99, 2, 400, al(5))
					Expect(firesOn(ctx, src)).To(BeTrue())
					Expect(emittedValue("s0")).To(Equal(float32(2)))
					Expect(emittedTS("s0")).To(Equal(telem.TimeStamp(400)))
				},
			)

			It(
				"Should ignore data buffered before a Reset whose time arrives after it",
				func(ctx SpecContext) {
					src := newSource("s0", 10)
					writeDataOnly(10, 1, al(0))
					src.Reset(rnode.Context{Now: 100})
					writeTimeNoise(99, 200, al(0))
					Expect(firesOn(ctx, src)).To(BeFalse())
					channelState.ClearReads()
					writeData(10, 99, 2, 300, al(1))
					Expect(firesOn(ctx, src)).To(BeTrue())
					Expect(emittedValue("s0")).To(Equal(float32(2)))
				},
			)
		})

		Describe("Stretches", func() {
			st := telem.NewAlignment
			expectFire := func(ctx SpecContext, src rnode.Node, value float32) {
				GinkgoHelper()
				Expect(firesOn(ctx, src)).To(BeTrue(), "%v must fire", value)
				Expect(emittedValue("s0")).To(Equal(value))
			}

			// timeAt returns the times of clock 99 from the alignment at of stretch
			// domain,
			// one second after another from second.
			timeAt := func(domain, at uint32, seconds ...telem.TimeStamp) telem.Series {
				return onClock(
					aligned(telem.NewSeriesSecondsTSV(seconds...), st(domain, at)),
					99,
				)
			}
			valuesAt := func(domain, at uint32, values ...float32) telem.Series {
				return onClock(aligned(telem.NewSeriesV(values...), st(domain, at)), 99)
			}

			DescribeTable(
				"Should give samples that come after their stamps those stamps",
				func(
					ctx SpecContext,
					frames [][]telem.Series,
					values telem.Series,
					with []telem.Series,
					seconds ...telem.TimeStamp,
				) {
					src := newSource("s0", 10)
					for _, times := range frames {
						for _, time := range times {
							// A neighbor on the clock keeps its times in the state.
							neighbor := telem.NewSeriesV(make([]float32, time.Len())...)
							neighbor.Alignment, neighbor.Clock = time.Alignment, 99
							fr := telem.UnaryFrame[uint32](12, neighbor)
							channelState.Ingest(fr.Append(99, time))
						}
						channelState.ClearReads()
					}
					fr := telem.UnaryFrame[uint32](10, values)
					for _, time := range with {
						fr = fr.Append(99, time)
					}
					channelState.Ingest(fr)
					Expect(firesOn(ctx, src)).To(BeTrue())
					Expect(
						progState.Node("s0").OutputTime(0).Unmarshal[telem.TimeStamp](),
					).To(Equal(telem.NewSeriesSecondsTSV(seconds...).Unmarshal[telem.TimeStamp]()))
				},
				Entry("after an average, which is at its last sample",
					[][]telem.Series{{timeAt(1, 0, 1, 2, 3)}, {timeAt(1, 2, 3)}},
					valuesAt(1, 0, 1, 2, 3), nil,
					telem.TimeStamp(1), telem.TimeStamp(2), telem.TimeStamp(3)),
				Entry("after an average in the frame of the stamps",
					[][]telem.Series{{timeAt(1, 0, 1, 2, 3), timeAt(1, 2, 3)}},
					valuesAt(1, 0, 1, 2, 3), nil,
					telem.TimeStamp(1), telem.TimeStamp(2), telem.TimeStamp(3)),
				Entry("after a window that ends before the newest stamps",
					[][]telem.Series{
						{timeAt(1, 0, 1, 2, 3)},
						{timeAt(1, 3, 4, 5, 6)},
						{timeAt(1, 2, 3)},
					},
					valuesAt(1, 3, 4, 5, 6), nil,
					telem.TimeStamp(4), telem.TimeStamp(5), telem.TimeStamp(6)),
				Entry("when an average came before the stamps it ends with",
					[][]telem.Series{{timeAt(1, 2, 3)}, {timeAt(1, 0, 1, 2, 3)}},
					valuesAt(1, 0, 1, 2, 3), nil,
					telem.TimeStamp(1), telem.TimeStamp(2), telem.TimeStamp(3)),
				Entry("on a new stretch with fewer stamps",
					[][]telem.Series{{timeAt(1, 0, 1, 2, 3)}, {timeAt(2, 0, 7)}},
					valuesAt(2, 0, 7), nil, telem.TimeStamp(7)),
				Entry("when older stamps come again in two parts",
					[][]telem.Series{{timeAt(1, 6, 7, 8, 9)}},
					valuesAt(1, 0, 1, 2, 3, 4, 5, 6),
					[]telem.Series{timeAt(1, 0, 1, 2, 3), timeAt(1, 3, 4, 5, 6)},
					telem.TimeStamp(1), telem.TimeStamp(2), telem.TimeStamp(3),
					telem.TimeStamp(4), telem.TimeStamp(5), telem.TimeStamp(6)),
			)

			It(
				"Should fire on each sample of a stored session after a stream-only session",
				func(ctx SpecContext) {
					src := newSource("s0", 30)
					writeData(30, 31, 1, 1000, st(telem.LeadingDomain, 0))
					expectFire(ctx, src, 1)
					for i := range uint32(3) {
						channelState.ClearReads()
						writeData(
							30,
							31,
							float32(2+i),
							telem.TimeStamp(2000+i),
							st(5, i),
						)
						expectFire(ctx, src, float32(2+i))
					}
				},
			)

			It(
				"Should fire on live data after a backfill with a higher stretch number",
				func(ctx SpecContext) {
					src := newSource("s0", 30)
					writeData(30, 31, 1, 3000, st(3, 0))
					expectFire(ctx, src, 1)
					channelState.ClearReads()
					writeData(30, 31, 2, 1000, st(7, 0))
					expectFire(ctx, src, 2)
					channelState.ClearReads()
					writeData(30, 31, 3, 3001, st(3, 1))
					expectFire(ctx, src, 3)
				},
			)

			It(
				"Should fire on unstored data of a lower stretch, but not twice on one place",
				func(ctx SpecContext) {
					src := newSource("s0", 30)
					write := func(value float32, a telem.Alignment) {
						ser := telem.NewSeriesV(value)
						ser.Alignment = a
						channelState.Ingest(telem.UnaryFrame[uint32](30, ser))
					}
					write(1, st(telem.LeadingDomain+100, 0))
					expectFire(ctx, src, 1)
					channelState.ClearReads()
					// The clock of the Core went back before it started again.
					write(2, st(telem.LeadingDomain+40, 0))
					expectFire(ctx, src, 2)
					channelState.ClearReads()
					write(2, st(telem.LeadingDomain+40, 0))
					Expect(firesOn(ctx, src)).To(BeFalse())
				},
			)

			It(
				"Should fire on each series of a buffer of two stretches on two passes",
				func(ctx SpecContext) {
					src := newSource("s0", 30)
					writeData(30, 31, 7, 1000, st(7, 0))
					writeData(30, 31, 3, 2000, st(3, 0))
					expectFire(ctx, src, 7)
					expectFire(ctx, src, 3)
					Expect(firesOn(ctx, src)).To(BeFalse())
				},
			)

			It(
				"Should pair a stored session with its own stretch after a skipped session",
				func(ctx SpecContext) {
					src := newSource("s0", 10)
					writeData(10, 99, 1, 100, st(3, 0))
					expectFire(ctx, src, 1)
					channelState.ClearReads()
					writeData(12, 99, 9, 200, st(4, 0))
					writeData(10, 99, 2, 300, st(telem.LeadingDomain, 0))
					expectFire(ctx, src, 2)
					for i := range uint32(2) {
						writeData(
							10,
							99,
							float32(3+i),
							telem.TimeStamp(400+i),
							st(5, i),
						)
						expectFire(ctx, src, float32(3+i))
						Expect(emittedTS("s0")).To(Equal(telem.TimeStamp(400 + i)))
					}
				},
			)

			It(
				"Should fire on a later series of a lower stretch after a Reset",
				func(ctx SpecContext) {
					src := newSource("s0", 30)
					writeData(30, 31, 3, 900, st(3, 0))
					writeData(30, 31, 7, 1000, st(7, 0))
					src.Reset(rnode.Context{Now: 1500})
					Expect(firesOn(ctx, src)).To(BeFalse(),
						"no series buffered before the Reset may fire")
					channelState.ClearReads()
					writeData(30, 31, 1, 1400, st(3, 1))
					Expect(firesOn(ctx, src)).To(BeFalse(),
						"a sample stamped before the entry must not fire")
					channelState.ClearReads()
					writeData(30, 31, 3, 2000, st(3, 2))
					expectFire(ctx, src, 3)
				},
			)

			It(
				"Should fire on no series buffered before a Reset, even one stamped "+
					"after the entry",
				func(ctx SpecContext) {
					src := newSource("s0", 30)
					writeData(30, 31, 7, 2000, st(7, 0))
					writeData(30, 31, 3, 2100, st(3, 0))
					src.Reset(rnode.Context{Now: 1500})
					Expect(firesOn(ctx, src)).To(BeFalse())
					channelState.ClearReads()
					writeData(30, 31, 5, 2200, st(3, 1))
					expectFire(ctx, src, 5)
				},
			)

			It(
				"Should fire once on the stamps of a clock that come again after a later "+
					"stretch",
				func(ctx SpecContext) {
					src := newSource("s0", 31)
					writeTimeNoise(31, 1, st(3, 0))
					expectFire(ctx, src, 1)
					channelState.ClearReads()
					writeTimeNoise(31, 2, st(4, 0))
					expectFire(ctx, src, 2)
					channelState.ClearReads()
					writeTimeNoise(31, 1, st(3, 0))
					Expect(firesOn(ctx, src)).To(BeFalse())
					channelState.ClearReads()
					writeTimeNoise(31, 3, st(3, 1))
					expectFire(ctx, src, 3)
				},
			)

			It(
				"Should fire once on each stamp of a clock when a repeat brings new ones",
				func(ctx SpecContext) {
					src := newSource("s0", 31)
					writeTimes(31, st(3, 0), 100, 101)
					Expect(firesOn(ctx, src)).To(BeTrue())
					channelState.ClearReads()
					// The writer of other data repeats 101 and brings 102 and 103.
					writeTimes(31, st(3, 1), 101, 102, 103)
					Expect(firesOn(ctx, src)).To(BeTrue())
					out := *progState.Node("s0").OutputTime(0)
					Expect(out).To(MatchSeriesDataV[telem.TimeStamp](102, 103))
					Expect(out.Alignment).To(Equal(st(3, 2)))
					channelState.ClearReads()
					// The clock brings 102 and 103 itself, and then a new stamp.
					writeTimes(31, st(3, 2), 102, 103)
					Expect(firesOn(ctx, src)).To(BeFalse())
					channelState.ClearReads()
					writeTimeNoise(31, 104, st(3, 4))
					Expect(firesOn(ctx, src)).To(BeTrue())
					Expect(emittedTS("s0")).To(Equal(telem.TimeStamp(104)))
				},
			)

			It(
				"Should hold the current and the highest stretches of a clock, 64 in all",
				func(ctx SpecContext) {
					src := newSource("s0", 31)
					for i := range uint32(65) {
						writeTimeNoise(31, telem.TimeStamp(i+1), st(i+1, 0))
						expectFire(ctx, src, float32(i+1))
						channelState.ClearReads()
					}
					for i := range uint32(64) {
						writeTimeNoise(31, telem.TimeStamp(i+2), st(i+2, 0))
						Expect(firesOn(ctx, src)).To(BeFalse())
						channelState.ClearReads()
					}
					writeTimeNoise(31, 100, st(1, 0))
					expectFire(ctx, src, 100)
					channelState.ClearReads()
					writeTimeNoise(31, 100, st(1, 0))
					Expect(firesOn(ctx, src)).To(BeFalse())
				},
			)

			It(
				"Should fire on each series of two stretches once",
				func(ctx SpecContext) {
					src := newSource("s0", 30)
					writeData(30, 31, 7, 1000, st(7, 0))
					expectFire(ctx, src, 7)
					Expect(firesOn(ctx, src)).To(BeFalse())
					channelState.ClearReads()
					writeData(30, 31, 3, 2000, st(3, 0))
					expectFire(ctx, src, 3)
					Expect(firesOn(ctx, src)).To(BeFalse())
					channelState.ClearReads()
					Expect(firesOn(ctx, src)).To(BeFalse())
				},
			)
		})
	})

	Describe("Sink Node", func() {
		var (
			progState    *rnode.ProgramState
			channelState *channels.ProgramState
			factory      rnode.Factory
		)
		BeforeEach(func(ctx SpecContext) {
			g := graph.Graph{
				Nodes: []graph.Node{
					{Key: "upstream"},
					{Key: "sink"},
				},
				Inputs: map[string]msgpack.EncodedJSON{
					"upstream": {"type": "producer"},
					"sink":     {"type": "write"},
				},
				Edges: graph.Edges{
					{
						Source: ir.Handle{
							Node:  "upstream",
							Param: ir.DefaultOutputParam,
						},
						Target: ir.Handle{Node: "sink", Param: ir.DefaultInputParam},
					},
				},
				Functions: []ir.Function{
					{
						Key: "producer",
						Outputs: types.Params{
							{Name: ir.DefaultOutputParam, Type: types.F32()},
						},
					},
					{
						Key: "write",
						Inputs: types.Params{
							{Name: ir.DefaultInputParam, Type: types.F32()},
						},
						Outputs: types.Params{
							{Name: ir.DefaultOutputParam, Type: types.U8()},
						},
					},
				},
			}
			channelState = newState(
				[]channels.Digest{{Key: 100, DataType: telem.Float32T}},
				channels.Group{Channels: []uint32{100}, Clock: 101},
			)
			mod := MustSucceed(channels.NewHost(ctx, nil, channelState, nil, nil))
			analyzed, diagnostics := graph.Analyze(ctx, g, NewGraphRoot(nil))
			Expect(diagnostics).To(HaveNoDiagnostics())
			progState = MustSucceed(rnode.New(analyzed))
			factory = mod
		})

		Describe("Data Writing", func() {
			It("Should write no element of a cycle when one does not convert", func(
				ctx SpecContext,
			) {
				state := newState([]channels.Digest{{Key: 100, DataType: telem.Int32T}})
				host := MustSucceed(channels.NewHost(ctx, nil, state, nil, nil))
				sink := MustSucceed(host.Create(rnode.Config{
					Node: ir.Node{
						Type: "write",
						Inputs: types.Params{
							{
								Name: ir.DefaultInputParam,
								Type: types.Series(types.F64()),
							},
							{Name: "channel", Type: types.U32(), Value: uint32(100)},
						},
					},
					State: progState.Node("sink"),
				}))
				upstream := progState.Node("upstream")
				*upstream.Output(0) = telem.NewSeriesV(
					telem.NewSeriesV(1.0, 2.0).Data, telem.NewSeriesV(1e20).Data,
				)
				*upstream.OutputTime(0) = telem.NewSeriesSecondsTSV(1, 2)
				upstream.MarkFresh(0)
				var reported error
				sink.Next(rnode.Context{
					Context:       ctx,
					ReserveStamps: testutil.ReserveStamps(0),
					MarkChanged:   func(int) { Fail("a failed write must not emit") },
					ReportError:   func(err error) { reported = err },
				})
				Expect(reported).To(MatchError(ContainSubstring("out of range")))
				fr, _, _ := state.Flush(telem.Frame[uint32]{}, 1)
				Expect(fr.Empty()).To(BeTrue())
			})

			It(
				"Should write each element of a series 1 ns apart",
				func(ctx SpecContext) {
					sinkState := progState.Node("sink")
					sink := MustSucceed(factory.Create(rnode.Config{
						Node: ir.Node{
							Type: "write",
							Inputs: types.Params{
								{
									Name: ir.DefaultInputParam,
									Type: types.Series(types.F64()),
								},
								{
									Name:  "channel",
									Type:  types.U32(),
									Value: uint32(100),
								},
							},
						},
						State: sinkState,
					}))
					upstream := progState.Node("upstream")
					// cycle sends each of series and returns what the cycle writes.
					cycle := func(now telem.TimeStamp, series ...telem.Series) telem.Frame[uint32] {
						GinkgoHelper()
						data := make([][]byte, len(series))
						stamps := make([]telem.TimeStamp, len(series))
						for i, s := range series {
							data[i], stamps[i] = s.Data, now
						}
						*upstream.Output(0) = telem.NewSeriesV(data...)
						*upstream.OutputTime(0) = telem.NewSeriesV(stamps...)
						upstream.MarkFresh(0)
						changed := false
						sink.Next(rnode.Context{
							Context:       ctx,
							ReserveStamps: testutil.ReserveStamps(0),
							MarkChanged:   func(int) { changed = true },
							ReportError: func(err error) {
								Expect(err).ToNot(HaveOccurred())
							},
						})
						Expect(changed).To(BeTrue())
						fr, _, _ := channelState.Flush(telem.Frame[uint32]{}, now)
						return fr
					}

					By("Writing two series of one cycle one after the other")
					fr := cycle(500, telem.NewSeriesV(1.5, 2.5), telem.NewSeriesV(3.5))
					Expect(fr.Get(100).Series).To(HaveLen(1))
					Expect(
						fr.Get(100).Series[0],
					).To(MatchSeriesDataV[float32](1.5, 2.5, 3.5))
					Expect(fr.Get(101).Series[0]).
						To(MatchSeriesDataV[telem.TimeStamp](500, 501, 502))

					By("Starting after the last write of the cycle before")
					fr = cycle(501, telem.NewSeriesV(4.5, 5.5))
					Expect(fr.Get(101).Series[0]).
						To(MatchSeriesDataV[telem.TimeStamp](503, 504))

					By("Writing nothing for an empty series")
					Expect(cycle(600, telem.Series{DataType: telem.Float64T}).Empty()).
						To(BeTrue())
				},
			)

			It("Should write channel data when input available", func(ctx SpecContext) {
				sinkState := progState.Node("sink")
				sink := MustSucceed(factory.Create(rnode.Config{
					Node: ir.Node{
						Type: "write",
						Inputs: types.Params{
							{Name: "channel", Type: types.U32(), Value: uint32(100)},
						},
					},
					State: sinkState,
				}))
				upstream := progState.Node("upstream")
				inputData := telem.NewSeriesV[float32](7.7, 8.8)
				inputData.Alignment = 42
				inputData.TimeRange = telem.TimeRange{
					Start: 500 * telem.SecondTS,
					End:   501 * telem.SecondTS,
				}
				*upstream.Output(0) = inputData
				*upstream.OutputTime(0) = telem.NewSeriesSecondsTSV(500, 501)
				upstream.MarkFresh(0)
				changed := false
				sink.Next(
					rnode.Context{
						Context:       ctx,
						ReserveStamps: testutil.ReserveStamps(0),
						MarkChanged:   func(int) { changed = true },
					},
				)
				Expect(changed).To(BeTrue())

				outData := *sinkState.Output(0)
				Expect(outData.Len()).To(Equal(int64(1)))
				Expect(outData.ValueAt[uint8](0)).To(Equal(uint8(1)))
				Expect(outData.Alignment).To(Equal(telem.Alignment(42)))
				Expect(outData.TimeRange.Start).To(Equal(500 * telem.SecondTS))

				outTime := *sinkState.OutputTime(0)
				Expect(outTime.Len()).To(Equal(int64(1)))
				Expect(
					outTime.ValueAt[telem.TimeStamp](0),
				).To(Equal(501 * telem.SecondTS))
				Expect(outTime.Alignment).To(Equal(telem.Alignment(42)))

				fr, _, flushed := channelState.Flush(telem.Frame[uint32]{}, flushNow)
				Expect(flushed).To(BeTrue())
				Expect(fr.Get(100).Series).To(HaveLen(1))
				Expect(
					fr.Get(100).Series[0],
				).To(MatchSeriesDataV[float32](7.7, 8.8))
				Expect(fr.Get(101).Series).To(HaveLen(1))
				Expect(
					fr.Get(101).Series[0],
				).To(MatchSeries(telem.NewSeriesSecondsTSV(500, 501)))
			})
			It(
				"Should not rewrite consumed data when the stage re-enters",
				func(ctx SpecContext) {
					sinkState := progState.Node("sink")
					sink := MustSucceed(factory.Create(rnode.Config{
						Node: ir.Node{
							Type: "write",
							Inputs: types.Params{
								{
									Name:  "channel",
									Type:  types.U32(),
									Value: uint32(100),
								},
							},
						},
						State: sinkState,
					}))
					upstream := progState.Node("upstream")
					*upstream.Output(0) = telem.NewSeriesV[float32](7.7, 8.8)
					*upstream.OutputTime(0) = telem.NewSeriesSecondsTSV(500, 501)
					upstream.MarkFresh(0)
					nCtx := rnode.Context{Context: ctx, MarkChanged: func(int) {}}
					sink.Next(nCtx)
					sink.Reset(nCtx)
					sink.Next(nCtx)
					fr, _, flushed := channelState.Flush(
						telem.Frame[uint32]{},
						flushNow,
					)
					Expect(flushed).To(BeTrue())
					Expect(
						fr.Get(100).Series[0],
					).To(MatchSeriesDataV[float32](7.7, 8.8))
					Expect(fr.Get(100).Series).To(HaveLen(1))
					Expect(
						fr.Get(101).Series[0],
					).To(MatchSeries(telem.NewSeriesSecondsTSV(500, 501)))
					Expect(fr.Get(101).Series).To(HaveLen(1))
				},
			)
			It("Should error and skip on a length mismatch", func(ctx SpecContext) {
				sink := MustSucceed(factory.Create(rnode.Config{
					Node: ir.Node{
						Type: "write",
						Inputs: types.Params{
							{Name: "channel", Type: types.U32(), Value: uint32(100)},
						},
					},
					State: progState.Node("sink"),
				}))
				upstream := progState.Node("upstream")
				*upstream.Output(0) = telem.NewSeriesV[float32](7.7, 8.8)
				*upstream.OutputTime(0) = telem.NewSeriesSecondsTSV(500)
				upstream.MarkFresh(0)
				changed := false
				var reported error
				sink.Next(rnode.Context{
					Context:       ctx,
					ReserveStamps: testutil.ReserveStamps(0),
					MarkChanged:   func(int) { changed = true },
					ReportError:   func(err error) { reported = err },
				})
				Expect(changed).To(BeFalse())
				Expect(reported).To(MatchError(ContainSubstring(
					"write to channel 100: sample count 2 does not match timestamp count 1",
				)))
				fr, _, flushed := channelState.Flush(telem.Frame[uint32]{}, flushNow)
				Expect(flushed).To(BeFalse())
				Expect(fr.Get(100).Series).To(BeEmpty())
				Expect(fr.Get(101).Series).To(BeEmpty())
			})
			It("Should report a write that does not convert and buffer nothing", func(
				ctx SpecContext,
			) {
				state := newState([]channels.Digest{{Key: 200, DataType: telem.UUIDT}},
					channels.Group{Channels: []uint32{200}, Clock: 201})
				host := MustSucceed(channels.NewHost(ctx, nil, state, nil, nil))
				sink := MustSucceed(host.Create(rnode.Config{
					Node: ir.Node{
						Type: "write",
						Inputs: types.Params{
							{Name: "channel", Type: types.U32(), Value: uint32(200)},
						},
					},
					State: progState.Node("sink"),
				}))
				upstream := progState.Node("upstream")
				*upstream.Output(0) = telem.NewSeriesV("not-a-uuid")
				*upstream.OutputTime(0) = telem.NewSeriesSecondsTSV(500)
				upstream.MarkFresh(0)
				changed := false
				var reported error
				sink.Next(rnode.Context{
					Context:       ctx,
					ReserveStamps: testutil.ReserveStamps(0),
					MarkChanged:   func(int) { changed = true },
					ReportError:   func(err error) { reported = err },
				})
				Expect(changed).To(BeFalse())
				Expect(reported).To(MatchError(
					`write to channel 200: value "not-a-uuid" of a string series ` +
						`is not a uuid`,
				))
				_, _, flushed := state.Flush(telem.Frame[uint32]{}, flushNow)
				Expect(flushed).To(BeFalse())
			})
			It("Should respect RefreshInputs guard", func(ctx SpecContext) {
				sink := MustSucceed(factory.Create(rnode.Config{
					Node: ir.Node{
						Type: "write",
						Inputs: types.Params{
							{Name: "channel", Type: types.U32(), Value: uint32(100)},
						},
					},
					State: progState.Node("sink"),
				}))
				sink.Next(
					rnode.Context{
						Context:       ctx,
						ReserveStamps: testutil.ReserveStamps(0),
						MarkChanged:   func(int) {},
					},
				)
				fr, _, changed := channelState.Flush(telem.Frame[uint32]{}, flushNow)
				Expect(changed).To(BeFalse())
				Expect(fr.Get(100).Series).To(BeEmpty())
			})
			It("Should not write when input is empty", func(ctx SpecContext) {
				sink := MustSucceed(factory.Create(rnode.Config{
					Node: ir.Node{
						Type: "write",
						Inputs: types.Params{
							{Name: "channel", Type: types.U32(), Value: uint32(100)},
						},
					},
					State: progState.Node("sink"),
				}))
				upstream := progState.Node("upstream")
				*upstream.Output(0) = telem.NewSeriesV[float32]()
				*upstream.OutputTime(0) = telem.NewSeriesSecondsTSV()
				Expect(progState.Node("sink").RefreshInputs()).To(BeFalse())
				sink.Next(
					rnode.Context{
						Context:       ctx,
						ReserveStamps: testutil.ReserveStamps(0),
						MarkChanged:   func(int) {},
					},
				)
				fr, _, changed := channelState.Flush(telem.Frame[uint32]{}, flushNow)
				Expect(changed).To(BeFalse())
				Expect(fr.Get(100).Series).To(BeEmpty())
			})
		})
		Describe("Multiple Writes", func() {
			It("Should handle sequential writes", func(ctx SpecContext) {
				sink := MustSucceed(factory.Create(rnode.Config{
					Node: ir.Node{
						Type: "write",
						Inputs: types.Params{
							{Name: "channel", Type: types.U32(), Value: uint32(100)},
						},
					},
					State: progState.Node("sink"),
				}))
				upstream := progState.Node("upstream")
				*upstream.Output(0) = telem.NewSeriesV[float32](1.0)
				*upstream.OutputTime(0) = telem.NewSeriesSecondsTSV(10)
				upstream.MarkFresh(0)
				Expect(progState.Node("sink").RefreshInputs()).To(BeTrue())
				sink.Next(
					rnode.Context{
						Context:       ctx,
						ReserveStamps: testutil.ReserveStamps(0),
						MarkChanged:   func(int) {},
					},
				)
				fr1, _, changed := channelState.Flush(telem.Frame[uint32]{}, flushNow)
				Expect(changed).To(BeTrue())
				Expect(
					fr1.Get(100).Series[0],
				).To(MatchSeries(telem.NewSeriesV[float32](1.0)))
				*upstream.Output(0) = telem.NewSeriesV[float32](2.0)
				*upstream.OutputTime(0) = telem.NewSeriesSecondsTSV(20)
				upstream.MarkFresh(0)
				Expect(progState.Node("sink").RefreshInputs()).To(BeTrue())
				sink.Next(
					rnode.Context{
						Context:       ctx,
						ReserveStamps: testutil.ReserveStamps(0),
						MarkChanged:   func(int) {},
					},
				)
				fr2, _, changed := channelState.Flush(telem.Frame[uint32]{}, flushNow)
				Expect(changed).To(BeTrue())
				Expect(
					fr2.Get(100).Series[0],
				).To(MatchSeries(telem.NewSeriesV[float32](2.0)))
			})
		})
	})

	Describe("Integration", func() {
		Describe("Source to Sink Flow", func() {
			It("Should flow data from source through sink", func(ctx SpecContext) {
				g := graph.Graph{
					Nodes: []graph.Node{
						{Key: "read"},
						{Key: "write"},
					},
					Inputs: map[string]msgpack.EncodedJSON{
						"read":  {"type": "on"},
						"write": {"type": "write"},
					},
					Edges: graph.Edges{
						{
							Source: ir.Handle{
								Node:  "read",
								Param: ir.DefaultOutputParam,
							},
							Target: ir.Handle{
								Node:  "write",
								Param: ir.DefaultInputParam,
							},
						},
					},
					Functions: []ir.Function{
						{
							Key: "on",
							Outputs: types.Params{
								{Name: ir.DefaultOutputParam, Type: types.I32()},
							},
						},
						{
							Key: "write",
							Inputs: types.Params{
								{Name: ir.DefaultInputParam, Type: types.I32()},
							},
							Outputs: types.Params{
								{Name: ir.DefaultOutputParam, Type: types.U8()},
							},
						},
					},
				}
				channelState := newState([]channels.Digest{
					{Key: 1, DataType: telem.Int32T},
					{Key: 3, DataType: telem.Int32T},
				},
					channels.Group{Channels: []uint32{1}, Clock: 2},
					channels.Group{Channels: []uint32{3}, Clock: 4})
				mod := MustSucceed(channels.NewHost(ctx, nil, channelState, nil, nil))
				analyzed, diagnostics := graph.Analyze(ctx, g, NewGraphRoot(nil))
				Expect(diagnostics).To(HaveNoDiagnostics())
				s := MustSucceed(rnode.New(analyzed))
				source := MustSucceed(mod.Create(rnode.Config{
					Node: ir.Node{
						Type: "on",
						Outputs: types.Params{
							{Name: ir.DefaultOutputParam, Type: types.I32()},
						},
						Inputs: types.Params{
							{Name: "channel", Type: types.U32(), Value: uint32(1)},
						},
					},
					State: s.Node("read"),
				}))
				sink := MustSucceed(mod.Create(rnode.Config{
					Node: ir.Node{
						Type: "write",
						Inputs: types.Params{
							{Name: "channel", Type: types.U32(), Value: uint32(3)},
						},
					},
					State: s.Node("write"),
				}))
				ingestFr := telem.Frame[uint32]{}
				ingestFr = ingestFr.Append(1, telem.NewSeriesV[int32](42, 99))
				ingestFr = ingestFr.Append(2, telem.NewSeriesSecondsTSV(10, 20))
				channelState.Ingest(clocked(
					map[uint32]uint32{1: 2},
					ingestFr,
				))
				source.Next(
					rnode.Context{
						Context:       ctx,
						ReserveStamps: testutil.ReserveStamps(0),
						MarkChanged:   func(int) {},
					},
				)
				Expect(s.Node("write").RefreshInputs()).To(BeTrue())
				sink.Next(
					rnode.Context{
						Context:       ctx,
						ReserveStamps: testutil.ReserveStamps(0),
						MarkChanged:   func(int) {},
					},
				)
				outputFr, _, changed := channelState.Flush(
					telem.Frame[uint32]{},
					flushNow,
				)
				Expect(changed).To(BeTrue())
				Expect(
					outputFr.Get(3).Series[0],
				).To(MatchSeries(telem.NewSeriesV[int32](42, 99)))
				Expect(
					outputFr.Get(4).Series[0],
				).To(MatchSeries(telem.NewSeriesSecondsTSV(10, 20)))
			})
		})
		Describe("Multiple Channels", func() {
			It(
				"Should handle multiple independent source-sink pairs",
				func(ctx SpecContext) {
					g := graph.Graph{
						Nodes: []graph.Node{
							{Key: "read1"},
							{Key: "read2"},
							{Key: "write1"},
							{Key: "write2"},
						},
						Inputs: map[string]msgpack.EncodedJSON{
							"read1":  {"type": "on"},
							"read2":  {"type": "on2"},
							"write1": {"type": "write"},
							"write2": {"type": "write2"},
						},
						Edges: graph.Edges{
							{
								Source: ir.Handle{
									Node:  "read1",
									Param: ir.DefaultOutputParam,
								},
								Target: ir.Handle{
									Node:  "write1",
									Param: ir.DefaultInputParam,
								},
							},
							{
								Source: ir.Handle{
									Node:  "read2",
									Param: ir.DefaultOutputParam,
								},
								Target: ir.Handle{
									Node:  "write2",
									Param: ir.DefaultInputParam,
								},
							},
						},
						Functions: []ir.Function{
							{Key: "on", Outputs: types.Params{
								{Name: ir.DefaultOutputParam, Type: types.F32()},
							}},
							{Key: "on2", Outputs: types.Params{
								{Name: ir.DefaultOutputParam, Type: types.F64()},
							}},
							{
								Key: "write",
								Inputs: types.Params{
									{Name: ir.DefaultInputParam, Type: types.F32()},
								},
								Outputs: types.Params{
									{Name: ir.DefaultOutputParam, Type: types.U8()},
								},
							},
							{
								Key: "write2",
								Inputs: types.Params{
									{Name: ir.DefaultInputParam, Type: types.F64()},
								},
								Outputs: types.Params{
									{Name: ir.DefaultOutputParam, Type: types.U8()},
								},
							},
						},
					}
					channelState := newState([]channels.Digest{
						{Key: 10, DataType: telem.Float32T},
						{Key: 20, DataType: telem.Float64T},
						{Key: 30, DataType: telem.Float32T},
						{Key: 40, DataType: telem.Float64T},
					},
						channels.Group{Channels: []uint32{10}, Clock: 11},
						channels.Group{Channels: []uint32{20}, Clock: 21},
						channels.Group{Channels: []uint32{30}, Clock: 31},
						channels.Group{Channels: []uint32{40}, Clock: 41})
					mod := MustSucceed(
						channels.NewHost(ctx, nil, channelState, nil, nil),
					)
					analyzed, diagnostics := graph.Analyze(ctx, g, NewGraphRoot(nil))
					Expect(diagnostics).To(HaveNoDiagnostics())
					s := MustSucceed(rnode.New(analyzed))

					factory := mod
					source1 := MustSucceed(factory.Create(rnode.Config{
						Node: ir.Node{
							Type: "on",
							Outputs: types.Params{
								{Name: ir.DefaultOutputParam, Type: types.F32()},
							},
							Inputs: types.Params{
								{Name: "channel", Type: types.U32(), Value: uint32(10)},
							},
						},
						State: s.Node("read1"),
					}))
					source2 := MustSucceed(factory.Create(rnode.Config{
						Node: ir.Node{
							Type: "on",
							Outputs: types.Params{
								{Name: ir.DefaultOutputParam, Type: types.F64()},
							},
							Inputs: types.Params{
								{Name: "channel", Type: types.U32(), Value: uint32(20)},
							},
						},
						State: s.Node("read2"),
					}))
					sink1 := MustSucceed(factory.Create(rnode.Config{
						Node: ir.Node{
							Type: "write",
							Inputs: types.Params{
								{Name: "channel", Type: types.U32(), Value: uint32(30)},
							},
						},
						State: s.Node("write1"),
					}))
					sink2 := MustSucceed(factory.Create(rnode.Config{
						Node: ir.Node{
							Type: "write",
							Inputs: types.Params{
								{Name: "channel", Type: types.U32(), Value: uint32(40)},
							},
						},
						State: s.Node("write2"),
					}))
					fr := telem.Frame[uint32]{}
					fr = fr.Append(10, telem.NewSeriesV[float32](1.1, 2.2))
					fr = fr.Append(11, telem.NewSeriesSecondsTSV(100, 200))
					fr = fr.Append(20, telem.NewSeriesV(3.3, 4.4))
					fr = fr.Append(21, telem.NewSeriesSecondsTSV(100, 200))
					channelState.Ingest(fr)
					source1.Next(
						rnode.Context{
							Context:       ctx,
							ReserveStamps: testutil.ReserveStamps(0),
							MarkChanged:   func(int) {},
						},
					)
					source2.Next(
						rnode.Context{
							Context:       ctx,
							ReserveStamps: testutil.ReserveStamps(0),
							MarkChanged:   func(int) {},
						},
					)
					Expect(s.Node("write1").RefreshInputs()).To(BeTrue())
					Expect(s.Node("write2").RefreshInputs()).To(BeTrue())
					sink1.Next(
						rnode.Context{
							Context:       ctx,
							ReserveStamps: testutil.ReserveStamps(0),
							MarkChanged:   func(int) {},
						},
					)
					sink2.Next(
						rnode.Context{
							Context:       ctx,
							ReserveStamps: testutil.ReserveStamps(0),
							MarkChanged:   func(int) {},
						},
					)
					channelState.ClearReads()
					outputFr, _, changed := channelState.Flush(
						telem.Frame[uint32]{},
						flushNow,
					)
					Expect(changed).To(BeTrue())
					Expect(
						outputFr.Get(30).Series[0],
					).To(MatchSeries(telem.NewSeriesV[float32](1.1, 2.2)))
					Expect(
						outputFr.Get(40).Series[0],
					).To(MatchSeries(telem.NewSeriesV(3.3, 4.4)))
				},
			)
		})
	})

	Describe("NewModule nil-safety", func() {
		It("Should not panic when channel state is nil", func(ctx SpecContext) {
			Expect(func() {
				MustSucceed(channels.NewHost(ctx, nil, nil, nil, nil))
			}).ToNot(Panic())
		})
	})
})

var _ = Describe("Source Rebind", func() {
	var (
		channelState *channels.ProgramState
		progState    *rnode.ProgramState
		source       rnode.Node
	)
	BeforeEach(func(ctx SpecContext) {
		prog := ir.IR{
			Nodes: ir.Nodes{
				{
					Key:  "bind",
					Type: "variable",
					Inputs: types.Params{
						{Name: "f0", Type: types.U32(), Value: uint32(10)},
					},
					Outputs: types.Params{
						{Name: ir.DefaultOutputParam, Type: types.Chan(types.F32())},
					},
				},
				{
					Key:  "source",
					Type: "on",
					Inputs: types.Params{
						{
							Name:  "channel",
							Type:  types.Chan(types.F32()),
							Value: uint32(10),
						},
					},
					Outputs: types.Params{
						{Name: ir.DefaultOutputParam, Type: types.F32()},
					},
				},
			},
			Edges: ir.Edges{{
				Source: ir.Handle{Node: "bind", Param: ir.DefaultOutputParam},
				Target: ir.Handle{Node: "source", Param: "channel"},
			}},
		}
		channelState = newState([]channels.Digest{
			{Key: 10, DataType: telem.Float32T},
			{Key: 20, DataType: telem.Float32T},
		})
		progState = MustSucceed(rnode.New(prog))
		factory := MustSucceed(channels.NewHost(ctx, nil, channelState, nil, nil))
		source = MustSucceed(factory.Create(rnode.Config{
			Node: prog.Nodes[1], State: progState.Node("source"),
		}))
	})

	ingest := func(key, offset uint32, v float32) {
		d := telem.NewSeriesV(v)
		d.Alignment = telem.NewAlignment(1, offset)
		channelState.Ingest(telem.UnaryFrame(key, d))
	}

	It(
		"Should re-point at the key on the binding edge and skip buffered data",
		func(ctx SpecContext) {
			ingest(10, 0, 1.5)
			changed := false
			source.Next(
				rnode.Context{
					Context:       ctx,
					ReserveStamps: testutil.ReserveStamps(0),
					MarkChanged:   func(int) { changed = true },
				},
			)
			Expect(changed).To(BeTrue())

			*progState.Node("bind").Output(0) = telem.NewSeriesV[uint32](20)
			channelState.ClearReads()
			ingest(20, 0, 9.9)
			changed = false
			source.Next(
				rnode.Context{
					Context:       ctx,
					ReserveStamps: testutil.ReserveStamps(0),
					MarkChanged:   func(int) { changed = true },
				},
			)
			Expect(
				changed,
			).To(BeFalse(), "data buffered before the rebind must not fire")

			channelState.ClearReads()
			ingest(20, 1, 7.7)
			changed = false
			source.Next(
				rnode.Context{
					Context:       ctx,
					ReserveStamps: testutil.ReserveStamps(0),
					MarkChanged:   func(int) { changed = true },
				},
			)
			Expect(changed).To(BeTrue())
			out := *progState.Node("source").Output(0)
			Expect(out.ValueAt[float32](-1)).To(Equal(float32(7.7)))
		},
	)

	It(
		"Should fire on the new key below the old key's mark after a rebind",
		func(ctx SpecContext) {
			fires := func() bool {
				changed := false
				source.Next(rnode.Context{
					Context:       ctx,
					ReserveStamps: testutil.ReserveStamps(0),
					MarkChanged:   func(int) { changed = true },
				})
				return changed
			}
			ingest(10, 5, 1.5)
			Expect(fires()).To(BeTrue())
			*progState.Node("bind").Output(0) = telem.NewSeriesV[uint32](20)
			channelState.ClearReads()
			ingest(20, 0, 9.9)
			Expect(fires()).To(BeFalse(), "a rebind is not a value")
			channelState.ClearReads()
			ingest(20, 1, 7.7)
			Expect(fires()).To(BeTrue())
		},
	)

	It(
		"Should rebind on Reset and absorb data buffered on the new channel",
		func(ctx SpecContext) {
			*progState.Node("bind").Output(0) = telem.NewSeriesV[uint32](20)
			ingest(20, 0, 9.9)
			source.Reset(rnode.Context{})
			changed := false
			source.Next(
				rnode.Context{
					Context:       ctx,
					ReserveStamps: testutil.ReserveStamps(0),
					MarkChanged:   func(int) { changed = true },
				},
			)
			Expect(changed).To(BeFalse(), "pre-rebind data must be absorbed by Reset")

			channelState.ClearReads()
			ingest(20, 1, 7.7)
			source.Next(
				rnode.Context{
					Context:       ctx,
					ReserveStamps: testutil.ReserveStamps(0),
					MarkChanged:   func(int) { changed = true },
				},
			)
			Expect(changed).To(BeTrue())
		},
	)
})

var _ = Describe("Construction validation", func() {
	It(
		"Should error at construction when the input param is missing",
		func(ctx SpecContext) {
			prog := ir.IR{Nodes: ir.Nodes{{
				Key:  "write",
				Type: "write",
				Inputs: types.Params{
					{Name: "channel", Type: types.U32(), Value: uint32(1)},
				},
				Outputs: types.Params{{Name: ir.DefaultOutputParam, Type: types.U8()}},
			}}}
			s := MustSucceed(rnode.New(prog))
			factory := MustSucceed(channels.NewHost(ctx, nil, nil, nil, nil))
			cfg := rnode.Config{Node: prog.Nodes[0], State: s.Node("write")}
			Expect(factory.Create(cfg)).Error().
				To(MatchError(rnode.ErrInputNotFound))
		},
	)
},
)
