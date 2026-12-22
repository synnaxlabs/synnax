// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package service_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"github.com/synnaxlabs/arc/graph"
	"github.com/synnaxlabs/arc/ir"
	arctypes "github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	svclayer "github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe(
	"Graph Arc heals of a written channel",
	Ordered,
	ContinueOnFailure,
	func() {
		var (
			layer *service.Layer
			db    *gorp.DB
		)
		BeforeAll(func(ctx SpecContext) {
			ShouldNotLeakGoroutines()
			node := testutil.NewNode(ctx)
			db = node.DB
			layer = MustOpenContext(svclayer.Open(ctx, node))
		})
		newChannel := func(name string) channel.Channel {
			return channel.Channel{Name: name, DataType: telem.Float64T, Virtual: true}
		}
		createChannels := func(ctx SpecContext, channels []channel.Channel) {
			GinkgoHelper()
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return layer.Channel.NewWriter(tx).CreateMany(ctx, &channels)
			})).To(Succeed())
		}
		// createGraph creates a graph Arc whose node source reads source and whose node
		// sink writes sink.
		createGraph := func(ctx SpecContext, source, sink channel.Key) arc.Key {
			GinkgoHelper()
			a := arc.Arc{Variant: arc.AutomationArc{Base: arc.Base{
				Name: UniqueChannelName(),
				Source: arc.Source{Variant: arc.GraphSource{Graph: graph.Graph{
					Nodes: graph.Nodes{{Key: "source"}, {Key: "sink"}},
					Edges: graph.Edges{{
						Key:    "edge",
						Source: ir.Handle{Node: "source", Param: ir.DefaultOutputParam},
						Target: ir.Handle{Node: "sink", Param: ir.DefaultInputParam},
					}},
					Inputs: map[string]msgpack.EncodedJSON{
						"source": {"type": "on", "channel": float64(source)},
						"sink":   {"type": "write", "channel": float64(sink)},
					},
				}}},
			}}}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return layer.Arc.NewWriter(tx).Create(ctx, &a)
			})).To(Succeed())
			return a.Base().Key
		}
		inputs := func(a arc.Arc) map[string]msgpack.EncodedJSON {
			GinkgoHelper()
			src, ok := a.Base().Source.Variant.(arc.GraphSource)
			Expect(ok).To(BeTrue())
			return src.Graph.Inputs
		}
		holds := func(k channel.Key) types.GomegaMatcher {
			return HaveKeyWithValue("channel", BeNumerically("==", k))
		}
		// healIn deletes channels, makes a channel at the path of each in one
		// transaction,
		// and returns the Arc with key k as that transaction reads it.
		healIn := func(ctx SpecContext, k arc.Key, channels ...channel.Channel) arc.Arc {
			GinkgoHelper()
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				w := layer.Channel.NewWriter(tx)
				for _, ch := range channels {
					if err := w.Delete(ctx, ch.Key(), false); err != nil {
						return err
					}
				}
				return nil
			})).To(Succeed())
			live := make([]channel.Channel, len(channels))
			for i, ch := range channels {
				live[i] = newChannel(ch.Name)
			}
			var healed arc.Arc
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				if err := layer.Channel.NewWriter(tx).
					CreateMany(ctx, &live); err != nil {
					return err
				}
				return layer.Arc.NewRetrieve().
					Where(arc.MatchKeys(k)).
					Entry(&healed).
					Exec(ctx, tx)
			})).To(Succeed())
			return healed
		}

		It(
			"Should keep both nodes on the deleted key of a channel that a graph reads and "+
				"writes when a channel is made at its path",
			func(ctx SpecContext) {
				made := []channel.Channel{
					newChannel(UniqueChannelName()),
					newChannel(UniqueChannelName()),
					newChannel(UniqueChannelName()),
				}
				createChannels(ctx, made)
				x, y, z := made[0], made[1], made[2]
				both := createGraph(ctx, x.Key(), x.Key())
				split := createGraph(ctx, y.Key(), z.Key())
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					w := layer.Channel.NewWriter(tx)
					for _, ch := range made {
						if err := w.Delete(ctx, ch.Key(), false); err != nil {
							return err
						}
					}
					return nil
				})).To(Succeed())
				live := []channel.Channel{
					newChannel(x.Name),
					newChannel(y.Name),
					newChannel(z.Name),
				}
				var bothArc, splitArc arc.Arc
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					if err := layer.Channel.NewWriter(tx).
						CreateMany(ctx, &live); err != nil {
						return err
					}
					if err := layer.Arc.NewRetrieve().
						Where(arc.MatchKeys(both)).
						Entry(&bothArc).
						Exec(ctx, tx); err != nil {
						return err
					}
					return layer.Arc.NewRetrieve().
						Where(arc.MatchKeys(split)).
						Entry(&splitArc).
						Exec(ctx, tx)
				})).To(Succeed())
				// The control: the heal moves a node that only reads onto the new
				// channel, and
				// leaves a node that writes on the deleted one.
				Expect(inputs(splitArc)).To(SatisfyAll(
					HaveKeyWithValue("source", holds(live[1].Key())),
					HaveKeyWithValue("sink", holds(z.Key())),
				))
				Expect(inputs(bothArc)).To(SatisfyAll(
					HaveKeyWithValue("source", holds(x.Key())),
					HaveKeyWithValue("sink", holds(x.Key())),
				))
			},
		)

		DescribeTable("A read node and a node whose param can write on one channel",
			func(ctx SpecContext, d arctypes.ChanDirection) {
				made := []channel.Channel{newChannel(UniqueChannelName())}
				createChannels(ctx, made)
				x := made[0]
				target := arctypes.Chan(arctypes.F64())
				target.ChanDirection = d
				a := arc.Arc{Variant: arc.AutomationArc{Base: arc.Base{
					Name: UniqueChannelName(),
					Source: arc.Source{Variant: arc.GraphSource{Graph: graph.Graph{
						Functions: ir.Functions{{
							Key:    "drive",
							Inputs: arctypes.Params{{Name: "target", Type: target}},
							Body:   ir.Body{Raw: "{ target = 1.0 }"},
						}},
						Nodes: graph.Nodes{{Key: "source"}, {Key: "drive"}},
						Inputs: map[string]msgpack.EncodedJSON{
							"source": {"type": "on", "channel": float64(x.Key())},
							"drive":  {"type": "drive", "target": float64(x.Key())},
						},
					}}},
				}}}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return layer.Arc.NewWriter(tx).Create(ctx, &a)
				})).To(Succeed())
				healed := inputs(healIn(ctx, a.Base().Key, x))
				Expect(healed["source"]).To(holds(x.Key()))
				Expect(healed["drive"]).
					To(HaveKeyWithValue("target", BeNumerically("==", x.Key())))
			},
			Entry("Should keep both on the deleted key with no direction",
				arctypes.ChanDirectionNone,
			),
			Entry("Should keep both on the deleted key with both directions",
				arctypes.ChanDirectionReadWrite,
			),
		)
	},
)
