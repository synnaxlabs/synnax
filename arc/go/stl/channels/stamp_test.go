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

var _ = Describe("Stamps", func() {
	// Channels 10 and 12 share index 99, 30 has index 31, and 40 has no index.
	var (
		digests = []channels.Digest{
			{Key: 10, DataType: telem.Float32T, Index: 99},
			{Key: 12, DataType: telem.Float32T, Index: 99},
			{Key: 30, DataType: telem.Float32T, Index: 31},
			{Key: 40, DataType: telem.Float32T, Virtual: true},
		}
		cs *channels.ProgramState
	)
	BeforeEach(func() { cs = newState(digests) })

	at := func(s telem.Series, a telem.Alignment) telem.Series {
		s.Alignment = a
		return s
	}
	al := func(sample uint32) telem.Alignment { return telem.NewAlignment(1, sample) }
	// write ingests data of key and the stamps of its index at alignment a.
	write := func(key, index uint32, data, stamps telem.Series, a telem.Alignment) {
		fr := telem.Frame[uint32]{}
		fr = fr.Append(index, at(stamps, a))
		fr = fr.Append(key, at(data, a))
		cs.Ingest(clocked(digests, fr))
	}

	Describe("ReadStamp", func() {
		It("Should return zero for a channel with no sample", func() {
			Expect(cs.ReadStamp(10)).To(BeZero())
		})

		It("Should return the stamp of the last sample of a channel", func() {
			write(
				10,
				99,
				telem.NewSeriesV[float32](1, 2, 3),
				telem.NewSeriesSecondsTSV(5, 6, 7),
				al(0),
			)
			value, ok := cs.ReadValue(10)
			Expect(ok).To(BeTrue())
			Expect(value.ValueAt[float32](-1)).To(Equal(float32(3)))
			Expect(cs.ReadStamp(10)).To(Equal(7 * telem.SecondTS))
		})

		It("Should return zero for a sample whose time is absent", func() {
			cs.Ingest(clocked(
				digests,
				telem.UnaryFrame[uint32](10, at(telem.NewSeriesV[float32](1), al(0))),
			))
			Expect(cs.ReadStamp(10)).To(BeZero())
		})

		It("Should read each channel from its own clock at equal alignments", func() {
			fr := telem.Frame[uint32]{}
			fr = fr.Append(99, at(telem.NewSeriesSecondsTSV(5), al(0)))
			fr = fr.Append(31, at(telem.NewSeriesSecondsTSV(9), al(0)))
			fr = fr.Append(10, at(telem.NewSeriesV[float32](1), al(0)))
			fr = fr.Append(30, at(telem.NewSeriesV[float32](2), al(0)))
			cs.Ingest(clocked(digests, fr))
			Expect(cs.ReadStamp(10)).To(Equal(5 * telem.SecondTS))
			Expect(cs.ReadStamp(30)).To(Equal(9 * telem.SecondTS))
		})

		It("Should follow a channel from one clock to the next", func() {
			write(
				10,
				99,
				telem.NewSeriesV[float32](1),
				telem.NewSeriesSecondsTSV(5),
				al(0),
			)
			fr := telem.Frame[uint32]{}
			fr = fr.Append(31, at(telem.NewSeriesSecondsTSV(8), al(4)))
			fr = fr.Append(10, onClock(at(telem.NewSeriesV[float32](2), al(4)), 31))
			cs.Ingest(fr)
			Expect(cs.ReadStamp(10)).To(Equal(8 * telem.SecondTS))
		})

		It("Should cut the stamps of a series that a wider time series holds", func() {
			cs.Ingest(clocked(digests, telem.UnaryFrame[uint32](
				99,
				at(telem.NewSeriesSecondsTSV(5, 6, 7, 8), al(0)),
			)))
			cs.Ingest(clocked(digests, telem.UnaryFrame[uint32](
				10,
				at(telem.NewSeriesV[float32](1, 2), al(1)),
			)))
			Expect(cs.ReadStamp(10)).To(Equal(7 * telem.SecondTS))
		})

		It("Should panic on a channel with no clock before SetReserveStamps", func() {
			cs.Ingest(telem.UnaryFrame[uint32](40, telem.NewSeriesV[float32](1)))
			Expect(func() { cs.ReadStamp(40) }).To(PanicWith(ContainSubstring(
				"SetReserveStamps",
			)))
		})
	})

	Describe("SelectSeries", func() {
		It("Should give the stamp of the selected series", func() {
			for i := range uint32(3) {
				write(
					10,
					99,
					telem.NewSeriesV(float32(i)),
					telem.NewSeriesSecondsTSV(telem.TimeStamp(5+i)),
					al(i),
				)
			}
			for i := range uint64(3) {
				cs.SelectSeries(i)
				Expect(cs.ReadStamp(10)).
					To(Equal(telem.TimeStamp(5+i) * telem.SecondTS))
			}
		})

		It("Should give each series with no clock its own arrival stamps", func() {
			cs.SetReserveStamps(testutil.ReserveStamps(100))
			fr := telem.UnaryFrame[uint32](40, telem.NewSeriesV[float32](1))
			cs.Ingest(fr.Append(40, telem.NewSeriesV[float32](2)))
			cs.SelectSeries(0)
			Expect(cs.ReadStamp(40)).To(Equal(telem.TimeStamp(100)))
			cs.Flush(telem.Frame[uint32]{}, 150)
			cs.SetReserveStamps(testutil.ReserveStamps(200))
			cs.SelectSeries(1)
			Expect(cs.ReadStamp(40)).To(Equal(telem.TimeStamp(200)))
		})

		It("Should give a series that no read asked for the stamp of its last cycle",
			func() {
				fr := telem.UnaryFrame[uint32](40, telem.NewSeriesV[float32](1))
				cs.Ingest(fr.Append(40, telem.NewSeriesV[float32](2)))
				for i := range uint64(2) {
					cs.SelectSeries(i)
					cs.Flush(telem.Frame[uint32]{}, telem.TimeStamp(100*(i+1)))
				}
				cs.ClearReads()
				Expect(cs.ReadStamp(40)).To(Equal(telem.TimeStamp(200)))
			},
		)
	})

	Describe("SetReserveStamps", func() {
		It("Should give the arrival stamps of a series once", func() {
			cs.SetReserveStamps(testutil.ReserveStamps(100))
			cs.Ingest(telem.UnaryFrame[uint32](40, telem.NewSeriesV[float32](1, 2)))
			Expect(cs.ReadStamp(40)).To(Equal(telem.TimeStamp(101)))
			cs.SetReserveStamps(testutil.ReserveStamps(500))
			Expect(cs.ReadStamp(40)).To(Equal(telem.TimeStamp(101)))
		})

		It("Should keep the stamps of a series that a clear keeps", func() {
			cs.SetReserveStamps(testutil.ReserveStamps(100))
			cs.Ingest(telem.UnaryFrame[uint32](40, telem.NewSeriesV[float32](1)))
			Expect(cs.ReadStamp(40)).To(Equal(telem.TimeStamp(100)))
			cs.Ingest(telem.UnaryFrame[uint32](40, telem.NewSeriesV[float32](2)))
			Expect(cs.ReadStamp(40)).To(Equal(telem.TimeStamp(101)))
			cs.ClearReads()
			Expect(cs.ReadStamp(40)).To(Equal(telem.TimeStamp(101)))
			cs.Ingest(telem.UnaryFrame[uint32](40, telem.NewSeriesV[float32](3)))
			Expect(cs.ReadStamp(40)).To(Equal(telem.TimeStamp(102)))
		})
	})

	Describe("Arrival", func() {
		flush := func(now telem.TimeStamp) {
			cs.ClearReads()
			cs.Flush(telem.Frame[uint32]{}, now)
		}
		BeforeEach(func() { cs.SetReserveStamps(testutil.ReserveStamps(900)) })

		It(
			"Should give a sample that no cycle asked about the stamp of the cycle that "+
				"ingested it",
			func() {
				cs.Ingest(telem.UnaryFrame[uint32](40, telem.NewSeriesV[float32](1, 2)))
				flush(100)
				flush(200)
				Expect(cs.ReadStamp(40)).To(Equal(telem.TimeStamp(100)))
				flush(300)
				Expect(cs.ReadStamp(40)).To(Equal(telem.TimeStamp(100)))
			},
		)

		It("Should give each newer sample its own arrival", func() {
			cs.Ingest(telem.UnaryFrame[uint32](40, telem.NewSeriesV[float32](1)))
			flush(100)
			cs.Ingest(telem.UnaryFrame[uint32](40, telem.NewSeriesV[float32](2)))
			cs.Ingest(telem.UnaryFrame[uint32](40, telem.NewSeriesV[float32](3)))
			flush(200)
			Expect(cs.ReadStamp(40)).To(Equal(telem.TimeStamp(200)))
			cs.Ingest(telem.UnaryFrame[uint32](40, telem.NewSeriesV[float32](4)))
			Expect(cs.ReadStamp(40)).To(Equal(telem.TimeStamp(900)))
		})

		It("Should keep the stamps that the cycle of the arrival gave", func() {
			cs.Ingest(telem.UnaryFrame[uint32](40, telem.NewSeriesV[float32](1)))
			Expect(cs.ReadStamp(40)).To(Equal(telem.TimeStamp(900)))
			flush(950)
			Expect(cs.ReadStamp(40)).To(Equal(telem.TimeStamp(900)))
		})
	})

	Describe("Sources", func() {
		var (
			progState *rnode.ProgramState
			factory   rnode.Factory
		)
		BeforeEach(func(ctx SpecContext) {
			g := graph.Graph{
				Nodes: []graph.Node{{Key: "on"}, {Key: "of_a"}, {Key: "of_b"}},
				Inputs: map[string]msgpack.EncodedJSON{
					"on":   {"type": "on"},
					"of_a": {"type": "of"},
					"of_b": {"type": "of"},
				},
				Functions: []ir.Function{
					{
						Key: "on",
						Outputs: types.Params{
							{Name: ir.DefaultOutputParam, Type: types.F32()},
						},
					},
					{
						Key: "of",
						Outputs: types.Params{
							{Name: ir.DefaultOutputParam, Type: types.TimeStamp()},
						},
					},
				},
			}
			inter, diagnostics := graph.Analyze(ctx, g, NewGraphRoot(nil))
			Expect(diagnostics).To(HaveNoDiagnostics())
			progState = MustSucceed(rnode.New(inter))
			factory = MustSucceed(channels.NewHost(ctx, nil, cs, nil))
		})
		config := func(nodeKey, nodeType string, out types.Type, ch uint32) rnode.Config {
			return rnode.Config{
				Node: ir.Node{
					Key:     nodeKey,
					Type:    nodeType,
					Outputs: types.Params{{Name: ir.DefaultOutputParam, Type: out}},
					Inputs: types.Params{
						{Name: "channel", Type: types.U32(), Value: ch},
					},
				},
				State: progState.Node(nodeKey),
			}
		}
		next := func(ctx SpecContext, n rnode.Node, first telem.TimeStamp) bool {
			fired := false
			n.Next(rnode.Context{
				Context:       ctx,
				ReserveStamps: testutil.ReserveStamps(first),
				MarkChanged:   func(int) { fired = true },
			})
			return fired
		}
		output := func(nodeKey string) telem.Series {
			return *progState.Node(nodeKey).Output(0)
		}

		Describe("NewTimeSource", func() {
			It("Should emit the stamps of each new series of a channel", func(
				ctx SpecContext,
			) {
				of := MustSucceed(channels.NewTimeSource(
					config("of_a", "of", types.TimeStamp(), 10),
					cs,
				))
				write(
					10,
					99,
					telem.NewSeriesV[float32](1, 2),
					telem.NewSeriesSecondsTSV(5, 6),
					al(0),
				)
				Expect(next(ctx, of, 0)).To(BeTrue())
				Expect(
					output("of_a"),
				).To(MatchSeriesData(telem.NewSeriesSecondsTSV(5, 6)))
				Expect(*progState.Node("of_a").OutputTime(0)).
					To(MatchSeriesData(telem.NewSeriesSecondsTSV(5, 6)))
				write(
					10,
					99,
					telem.NewSeriesV[float32](3),
					telem.NewSeriesSecondsTSV(7),
					al(2),
				)
				Expect(next(ctx, of, 0)).To(BeTrue())
				Expect(output("of_a")).To(MatchSeriesData(telem.NewSeriesSecondsTSV(7)))
				Expect(next(ctx, of, 0)).To(BeFalse())
			})

			It("Should not cross the clocks of two channels in one frame", func(
				ctx SpecContext,
			) {
				ofA := MustSucceed(channels.NewTimeSource(
					config("of_a", "of", types.TimeStamp(), 10),
					cs,
				))
				ofB := MustSucceed(channels.NewTimeSource(
					config("of_b", "of", types.TimeStamp(), 30),
					cs,
				))
				fr := telem.Frame[uint32]{}
				fr = fr.Append(99, at(telem.NewSeriesSecondsTSV(5), al(0)))
				fr = fr.Append(31, at(telem.NewSeriesSecondsTSV(9), al(0)))
				fr = fr.Append(10, at(telem.NewSeriesV[float32](1), al(0)))
				fr = fr.Append(30, at(telem.NewSeriesV[float32](2), al(0)))
				cs.Ingest(clocked(digests, fr))
				Expect(next(ctx, ofA, 0)).To(BeTrue())
				Expect(next(ctx, ofB, 0)).To(BeTrue())
				Expect(output("of_a")).To(MatchSeriesData(telem.NewSeriesSecondsTSV(5)))
				Expect(output("of_b")).To(MatchSeriesData(telem.NewSeriesSecondsTSV(9)))
			})

			It("Should name its node type when it has no single output", func() {
				cfg := config("of_a", "of", types.TimeStamp(), 10)
				cfg.Node.Outputs = nil
				Expect(channels.NewTimeSource(cfg, cs)).Error().
					To(MatchError(ContainSubstring("of node of_a has 0 outputs")))
			})
		})

		It("Should give an on node and a body read of a channel with no clock the "+
			"same stamps", func(ctx SpecContext) {
			on := MustSucceed(factory.Create(config("on", "on", types.F32(), 40)))
			cs.Ingest(telem.UnaryFrame[uint32](40, telem.NewSeriesV[float32](1, 2)))
			Expect(next(ctx, on, 100)).To(BeTrue())
			cs.SetReserveStamps(testutil.ReserveStamps(500))
			Expect(cs.ReadStamp(40)).To(Equal(telem.TimeStamp(101)))
			Expect(progState.Node("on").OutputTime(0).ValueAt[telem.TimeStamp](-1)).
				To(Equal(telem.TimeStamp(101)))
		})

		It("Should give a body the arrival of a held series that an on node takes a "+
			"cycle later", func(ctx SpecContext) {
			on := MustSucceed(factory.Create(config("on", "on", types.F32(), 40)))
			fr := telem.UnaryFrame[uint32](
				40,
				at(telem.NewSeriesV[float32](1, 2), al(0)),
			)
			cs.Ingest(fr.Append(40, at(telem.NewSeriesV[float32](3, 4), al(2))))
			Expect(next(ctx, on, 100)).To(BeTrue())
			cs.ClearReads()
			cs.Flush(telem.Frame[uint32]{}, 100)
			Expect(next(ctx, on, 500)).To(BeTrue())
			Expect(output("on")).To(MatchSeriesData(telem.NewSeriesV[float32](3, 4)))
			Expect(*progState.Node("on").OutputTime(0)).
				To(MatchSeriesData(telem.NewSeriesV[telem.TimeStamp](500, 501)))
			cs.SetReserveStamps(testutil.ReserveStamps(900))
			Expect(cs.ReadStamp(40)).To(Equal(telem.TimeStamp(100)))
			cs.ClearReads()
			cs.Flush(telem.Frame[uint32]{}, 600)
			Expect(cs.ReadStamp(40)).To(Equal(telem.TimeStamp(100)))
		})

		It(
			"Should keep the stamps that a body read gave a series, when an on node takes "+
				"it after the next frame",
			func(ctx SpecContext) {
				on := MustSucceed(factory.Create(config("on", "on", types.F32(), 40)))
				sample := func(v float32) telem.Series {
					ser := telem.NewSeriesV(v)
					ser.Alignment = telem.NewAlignment(1, uint32(v))
					return ser
				}
				cs.Ingest(telem.UnaryFrame[uint32](40, sample(1)).Append(40, sample(2)))
				Expect(next(ctx, on, 100)).To(BeTrue())
				cs.SetReserveStamps(testutil.ReserveStamps(300))
				Expect(cs.ReadStamp(40)).To(Equal(telem.TimeStamp(300)))
				cs.Ingest(telem.UnaryFrame[uint32](40, sample(3)))
				Expect(next(ctx, on, 500)).To(BeTrue())
				Expect(output("on")).To(MatchSeriesData(telem.NewSeriesV[float32](2)))
				Expect(*progState.Node("on").OutputTime(0)).
					To(MatchSeriesData(telem.NewSeriesV[telem.TimeStamp](300)))
			},
		)

		It("Should give an on node the stamps that a body read made first", func(
			ctx SpecContext,
		) {
			on := MustSucceed(factory.Create(config("on", "on", types.F32(), 40)))
			cs.Ingest(telem.UnaryFrame[uint32](40, telem.NewSeriesV[float32](1, 2)))
			cs.SetReserveStamps(testutil.ReserveStamps(300))
			Expect(cs.ReadStamp(40)).To(Equal(telem.TimeStamp(301)))
			Expect(next(ctx, on, 100)).To(BeTrue())
			Expect(*progState.Node("on").OutputTime(0)).
				To(MatchSeriesData(telem.NewSeriesV[telem.TimeStamp](300, 301)))
		})
	})
})
