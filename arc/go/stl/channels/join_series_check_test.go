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
	"fmt"
	"math/rand/v2"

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
	. "github.com/synnaxlabs/x/testutil"
)

// joinPart is a series of a channel, whose value at each sample equals its timestamp.
type joinPart struct {
	alignment telem.Alignment
	stamps    []int64
	// narrow makes the series int32, a type that the channel had before.
	narrow bool
}

func (p joinPart) String() string {
	return fmt.Sprintf(
		"%d:%d%v", p.alignment.DomainIndex(), p.alignment.SampleIndex(), p.stamps,
	)
}

var _ = Describe("Check: a join of the series of a frame", func() {
	const data, clock uint32 = 10, 11
	var inter ir.IR
	BeforeEach(func(ctx SpecContext) {
		g := graph.Graph{
			Nodes:  []graph.Node{{Key: "s0"}},
			Inputs: map[string]msgpack.EncodedJSON{"s0": {"type": "on"}},
			Functions: []ir.Function{{
				Key: "on",
				Outputs: types.Params{
					{Name: ir.DefaultOutputParam, Type: types.I64()},
				},
			}},
		}
		analyzed, found := graph.Analyze(ctx, g, NewGraphRoot(nil))
		Expect(found).To(HaveNoDiagnostics())
		inter = analyzed
	})
	// fired returns the value and the stamp of each sample that an on node over key
	// gives for frames. With a join, it must give all samples of a frame in the first
	// cycle after the frame. Without one, it gives each series in a cycle of its own.
	fired := func(
		ctx SpecContext, frames [][]joinPart, join, named bool, key uint32,
	) [][2]int64 {
		GinkgoHelper()
		digests := []channels.Digest{{Key: data, DataType: telem.Int64T, Index: clock}}
		if named {
			digests = append(digests, channels.Digest{
				Key: clock, DataType: telem.TimestampT, Index: clock,
			})
		}
		s := newState(digests)
		state := MustSucceed(rnode.New(inter))
		output := types.Params{{Name: ir.DefaultOutputParam, Type: types.I64()}}
		source := MustSucceed(MustSucceed(channels.NewHost(ctx, nil, s, nil)).Create(
			rnode.Config{
				Node: ir.Node{
					Type:    "on",
					Outputs: output,
					Inputs: types.Params{
						{Name: "channel", Type: types.U32(), Value: key},
					},
				},
				State: state.Node("s0"),
			},
		))
		var samples [][2]int64
		for _, parts := range frames {
			var fr telem.Frame[uint32]
			for _, p := range parts {
				values := telem.NewSeries(p.stamps)
				times := telem.Series{DataType: telem.TimestampT, Data: values.Data}
				if p.narrow {
					values = MustSucceed(telem.Convert(values, telem.Int32T))
				}
				values.Alignment, values.Clock = p.alignment, clock
				times.Alignment, times.Clock = p.alignment, clock
				fr = fr.Append(data, values).Append(clock, times)
			}
			s.Ingest(fr)
			if join {
				s.JoinSeries()
			}
			for changed, cycle := true, 0; changed; cycle++ {
				changed = false
				source.Next(rnode.Context{
					Context:       ctx,
					ReserveStamps: testutil.ReserveStamps(0),
					MarkChanged:   func(int) { changed = true },
				})
				if !changed {
					break
				}
				Expect(join && cycle > 0).To(BeFalse(), "a second cycle gives samples")
				node := state.Node("s0")
				values := node.Output(0).Unmarshal[int64]()
				times := node.OutputTime(0).Unmarshal[int64]()
				Expect(values).To(HaveLen(len(times)))
				for i, v := range values {
					samples = append(samples, [2]int64{v, times[i]})
				}
			}
			s.ClearReads()
		}
		return samples
	}

	DescribeTable("Should give each sample with its time that it gives without a join",
		func(ctx SpecContext, sessions int, repeats bool) {
			for try := range uint64(2000) {
				var (
					r      = rand.New(rand.NewPCG(8204, try))
					named  = r.IntN(2) == 0
					next   = make([]telem.Alignment, sessions)
					frames = make([][]joinPart, 4)
					sent   []joinPart
					stamp  int64
				)
				for i := range next {
					next[i] = telem.NewAlignment(uint32(5+i), 0)
				}
				for f := range frames {
					for range 1 + r.IntN(4) {
						if repeats && len(sent) > 0 && r.IntN(4) == 0 {
							frames[f] = append(frames[f], sent[r.IntN(len(sent))])
							continue
						}
						at := r.IntN(sessions)
						p := joinPart{alignment: next[at], narrow: r.IntN(4) == 0}
						for range 1 + r.IntN(3) {
							stamp++
							p.stamps = append(p.stamps, stamp)
						}
						next[at] += telem.Alignment(len(p.stamps) + r.IntN(3))
						sent, frames[f] = append(sent, p), append(frames[f], p)
					}
				}
				for _, key := range []uint32{data, clock} {
					if key == clock && !named {
						continue
					}
					apart := fired(ctx, frames, false, named, key)
					joined := fired(ctx, frames, true, named, key)
					Expect(joined).To(Equal(apart), "try %d, named %v, channel %d, %v",
						try, named, key, frames)
				}
			}
		},
		Entry("one session", 1, false),
		Entry("sessions of several writers", 3, false),
		Entry("one session with repeats", 1, true),
		Entry("sessions of several writers with repeats", 3, true),
	)
})
