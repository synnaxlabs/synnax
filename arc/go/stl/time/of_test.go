// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package time_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/graph"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/runtime/node"
	"github.com/synnaxlabs/arc/stl/channels"
	"github.com/synnaxlabs/arc/stl/strings"
	stltestutil "github.com/synnaxlabs/arc/stl/testutil"
	"github.com/synnaxlabs/arc/stl/time"
	"github.com/synnaxlabs/arc/symbol"
	. "github.com/synnaxlabs/arc/symbol/testutil"
	"github.com/synnaxlabs/arc/types"
	. "github.com/synnaxlabs/x/diagnostics/testutil"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Of", func() {
	digests := []channels.Digest{
		{Key: 10, DataType: telem.Float32T},
		{Key: 99, DataType: telem.TimestampT},
	}
	newChannels := func() *channels.ProgramState {
		return channels.NewProgramState(
			digests,
			channels.NewGroups(digests, set.New[uint32](10, 99), nil),
		)
	}
	// write ingests one sample of channel 10 at stamp ts.
	write := func(cs *channels.ProgramState, value float32, ts telem.TimeStamp) {
		data, stamps := telem.NewSeriesV(value), telem.NewSeriesV(ts)
		data.Clock, stamps.Clock = 99, 99
		fr := telem.Frame[uint32]{}
		fr = fr.Append(99, stamps)
		fr = fr.Append(10, data)
		cs.Ingest(fr)
	}

	Describe("OfSymbol", func() {
		It("Should take a channel and return a stamp in a body and a flow", func() {
			sym := time.OfSymbol()
			Expect(sym.Name).To(Equal("of"))
			Expect(sym.Exec).To(Equal(symbol.ExecBoth))
			Expect(sym.Trigger).To(Equal(symbol.TriggerOnly))
			Expect(sym.Type.Inputs).To(HaveLen(1))
			Expect(sym.Type.Inputs[0].Name).To(Equal("channel"))
			Expect(sym.Type.Inputs[0].Type.Kind).To(Equal(types.KindChan))
			Expect(sym.Type.Outputs).To(Equal(types.Params{
				{Name: ir.DefaultOutputParam, Type: types.TimeStamp()},
			}))
		})

		It("Should be a member of the time module", func(ctx SpecContext) {
			root := symbol.NewRoot(nil, time.NewSymbols())
			mod := MustSucceed(root.Resolve(ctx, "time", symbol.IncludeInternal))
			Expect(MustSucceed(mod.Resolve(ctx, "of")).Exec).To(Equal(symbol.ExecBoth))
		})
	})

	Describe("Host", func() {
		It("Should reject a host with no channel state", func(ctx SpecContext) {
			Expect(time.NewHost(ctx, nil, nil, nil, nil)).Error().
				To(MatchError(ContainSubstring("channels")))
		})

		DescribeTable("Should give a body the stamp of the last sample of", func(
			ctx SpecContext,
			key uint32,
		) {
			rt := stltestutil.NewRuntime(ctx)
			DeferCleanup(rt.Close)
			cs := newChannels()
			MustSucceed(time.NewHost(
				ctx,
				rt.Underlying(),
				strings.NewProgramState(),
				cs,
				discard,
			))
			rt.Passthrough(ctx, "time")
			call := func() telem.TimeStamp {
				return telem.TimeStamp(
					rt.Call(ctx, "time", "of", stltestutil.U32(key))[0],
				)
			}
			Expect(call()).To(BeZero())
			write(cs, 1, 5*telem.SecondTS)
			Expect(call()).To(Equal(5 * telem.SecondTS))
		},
			Entry("a channel on a clock", uint32(10)),
			Entry("a channel that is its own clock", uint32(99)),
		)

		// openNode returns the channels, the program state, and a node that emits the
		// stamps of channel 10.
		openNode := func(ctx SpecContext) (
			*channels.ProgramState,
			*node.ProgramState,
			node.Node,
		) {
			GinkgoHelper()
			cs := newChannels()
			factory := MustSucceed(time.NewHost(ctx, nil, nil, cs, nil))
			g := graph.Graph{
				Nodes:  []graph.Node{{Key: "of_1"}},
				Inputs: map[string]msgpack.EncodedJSON{"of_1": {"type": "of"}},
				Functions: []ir.Function{{
					Key: "of",
					Outputs: types.Params{
						{Name: ir.DefaultOutputParam, Type: types.TimeStamp()},
					},
				}},
			}
			analyzed, diagnostics := graph.Analyze(ctx, g, NewGraphRoot(nil))
			Expect(diagnostics).To(HaveNoDiagnostics())
			s := MustSucceed(node.New(analyzed))
			n := MustSucceed(factory.Create(node.Config{
				Node: ir.Node{
					Key:  "of_1",
					Type: "of",
					Outputs: types.Params{
						{Name: ir.DefaultOutputParam, Type: types.TimeStamp()},
					},
					Inputs: types.Params{
						{Name: "channel", Type: types.U32(), Value: uint32(10)},
					},
				},
				State: s.Node("of_1"),
			}))
			return cs, s, n
		}

		It("Should create a node that emits the stamps of a channel", func(
			ctx SpecContext,
		) {
			cs, s, n := openNode(ctx)
			write(cs, 1, 5*telem.SecondTS)
			var changed []int
			next(ctx, n, 0, node.ReasonChannelInput, &changed)
			Expect(changed).To(Equal([]int{0}))
			Expect(s.Node("of_1").Output(0).ValueAt[telem.TimeStamp](-1)).
				To(Equal(5 * telem.SecondTS))
		})

		// An on node skips a series that does not convert, so its stamps go too.
		It("Should skip the stamps of a series that does not convert", func(
			ctx SpecContext,
		) {
			cs, _, n := openNode(ctx)
			text, stamps := telem.NewSeriesV("x"), telem.NewSeriesV(6*telem.SecondTS)
			text.Clock, stamps.Clock = 99, 99
			text.Alignment, stamps.Alignment = 1, 1
			fr := telem.Frame[uint32]{}
			cs.Ingest(fr.Append(99, stamps).Append(10, text))
			var (
				changed []int
				errs    []error
			)
			n.Next(node.Context{
				Context:     ctx,
				Reason:      node.ReasonChannelInput,
				MarkChanged: func(i int) { changed = append(changed, i) },
				ReportError: func(err error) { errs = append(errs, err) },
			})
			Expect(changed).To(BeEmpty())
			Expect(errs).To(ConsistOf(MatchError(ContainSubstring("float32"))))
		})
	})
})
