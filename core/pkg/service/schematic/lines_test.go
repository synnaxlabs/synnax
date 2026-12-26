// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package schematic_test

import (
	"encoding/json/v2"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	distchannel "github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/service/enumeration"
	. "github.com/synnaxlabs/synnax/pkg/service/imex/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/schematic"
	"github.com/synnaxlabs/x/spatial"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Line bindings", func() {
	diagram := func(bindings ...schematic.StateBinding) schematic.Schematic {
		GinkgoHelper()
		e := pipe("supply", "a", "out", "b", "in", "")
		cfg := as[schematic.PipeEdgeConfig](e.Config.Variant)
		cfg.States = bindings
		e.Config.Variant = cfg
		return schematic.Schematic{
			Name:    "Supply",
			Project: &proj.Key,
			Nodes: []schematic.Node{
				configured(node("a", 0, 0), tankCfg("", "")),
				configured(node("b", 180, 0), tankCfg("", "")),
			},
			Edges: []schematic.Edge{e},
		}
	}
	It("Should accept every shipped line with its own states", func(ctx SpecContext) {
		lines := schematic.Lines()
		Expect(lines).To(HaveLen(11))
		for _, line := range lines {
			s := diagram()
			s.Name = line.Name
			states := make([]schematic.StateBinding, len(line.States))
			for i, st := range line.States {
				states[i].Key = st.Base().Key
			}
			Expect(json.Unmarshal(MustSucceed(json.Marshal(map[string]any{
				"variant": line.Name, "states": states,
			})), &s.Edges[0].Config)).To(Succeed())
			createSchematic(ctx, &s)
		}
	})
	DescribeTable(
		"Should refuse invalid states on creation",
		func(ctx SpecContext, states []schematic.StateBinding, problem string) {
			s := diagram(states...)
			tx := DeferClose(db.OpenTx())
			Expect(svc.NewWriter(tx).Create(ctx, &s)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("edges.0.config.states."+problem)),
			))
		},
		Entry(
			"a state of another kind",
			[]schematic.StateBinding{{Key: "messages"}},
			"0.key",
		),
		Entry(
			"a repeated key",
			[]schematic.StateBinding{{Key: "flow"}, {Key: "flow"}},
			"1.key",
		),
		Entry(
			"a state beside the flow",
			[]schematic.StateBinding{{Key: "flow"}, {Key: "active"}},
			"1.key",
		),
		Entry(
			"a rate beside the flow",
			[]schematic.StateBinding{{Key: "flow"}, {Key: "rate"}},
			"1.key",
		),
		Entry(
			"bounds on contents",
			[]schematic.StateBinding{
				{Key: "contents", Bounds: &spatial.ClosedBounds{Upper: 5}},
			},
			"0.bounds",
		),
		Entry(
			"an enumeration on the flow",
			[]schematic.StateBinding{
				{Key: "flow", Enumeration: &enumeration.ValveKey},
			},
			"0.enumeration",
		),
		Entry(
			"a different contents enumeration",
			[]schematic.StateBinding{
				{Key: "contents", Enumeration: &enumeration.ValveKey},
			},
			"0",
		),
		Entry(
			"a command",
			[]schematic.StateBinding{
				{
					Key: "flow",
					Source: &schematic.Source{
						Variant: schematic.ChannelSource{Command: new(ch1)},
					},
				},
			},
			"0.source.command",
		),
	)
	It("Should refuse a line kind that lacks a bound state", func(ctx SpecContext) {
		s := diagram(schematic.StateBinding{Key: "flow"})
		createSchematic(ctx, &s)
		Expect(dispatch(ctx, s.Key, "", []schematic.Action{
			schematic.NewSetAction(schematic.SetPayload{
				Path:  []string{"edges", "supply", "config", "variant"},
				Value: "data",
			}),
		})).To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("edges.0.config.states.0.key")),
		))
	})
	It(
		"Should check an added edge and later changes to its bindings",
		func(ctx SpecContext) {
			s := diagram(schematic.StateBinding{Key: "messages"})
			e := s.Edges[0]
			s.Edges = nil
			createSchematic(ctx, &s)
			add := func(e schematic.Edge) error {
				return dispatch(ctx, s.Key, "", []schematic.Action{
					schematic.NewAddEdgeAction(schematic.AddEdgePayload{Edge: e}),
				})
			}
			Expect(add(e)).To(MatchError(validate.ErrValidation))
			Expect(
				add(diagram(schematic.StateBinding{Key: "flow"}).Edges[0]),
			).To(Succeed())
			Expect(dispatch(ctx, s.Key, "", []schematic.Action{
				schematic.NewSetAction(
					schematic.SetPayload{
						Path: []string{
							"edges",
							"supply",
							"config",
							"states",
							"flow",
							"default",
						},
						Value: 1,
					},
				),
			})).To(MatchError(ContainSubstring("edges.0.config.states.0.default")))
		},
	)
	It(
		"Should keep live links on import and drop orphan bindings and overrides",
		func(ctx SpecContext) {
			flow := schematic.StateBinding{
				Key:    "flow",
				Bounds: &spatial.ClosedBounds{Upper: 20},
				Source: &schematic.Source{
					Variant: schematic.ChannelSource{Key: new(ch1)},
				},
			}
			s := diagram(flow)
			createSchematic(ctx, &s)
			env := WireRoundTrip(
				MustSucceed(svc.Export(ctx, db, schematic.ResourceID(s.Key))),
			)
			file := MustSucceed(env.Decode[schematic.Schematic]())
			cfg := as[schematic.PipeEdgeConfig](file.Edges[0].Config.Variant)
			Expect(cfg.States).To(Equal([]schematic.StateBinding{flow}))
			cfg.States[0].Default = new(1.0)
			cfg.States = append(
				cfg.States,
				schematic.StateBinding{Key: "active"},
				schematic.StateBinding{Key: "rate"},
				schematic.StateBinding{Key: "messages"},
				schematic.StateBinding{
					Key:     "contents",
					Default: new(1.0),
					Source: &schematic.Source{
						Variant: schematic.ChannelSource{
							Key:     new(ch2),
							Command: new(ch3),
						},
					},
				},
			)
			file.Edges[0].Config.Variant = cfg
			Expect(env.Encode(file)).To(Succeed())
			got := importSchematic(ctx, WireRoundTrip(env))
			Expect(
				as[schematic.PipeEdgeConfig](got.Edges[0].Config.Variant).States,
			).To(Equal([]schematic.StateBinding{
				flow,
				{
					Key: "contents",
					Source: &schematic.Source{
						Variant: schematic.ChannelSource{Key: new(ch2)},
					},
				},
			}))
		},
	)
	It("Should clear an unissued channel on import", func(ctx SpecContext) {
		s := diagram()
		createSchematic(ctx, &s)
		env := WireRoundTrip(
			MustSucceed(svc.Export(ctx, db, schematic.ResourceID(s.Key))),
		)
		file := MustSucceed(env.Decode[schematic.Schematic]())
		cfg := as[schematic.PipeEdgeConfig](file.Edges[0].Config.Variant)
		cfg.States = []schematic.StateBinding{
			{
				Key: "flow",
				Source: &schematic.Source{
					Variant: schematic.ChannelSource{
						Key: new(distchannel.NewKey(ch1.Lease(), ch1.LocalKey()+1000)),
					},
				},
			},
		}
		file.Edges[0].Config.Variant = cfg
		Expect(env.Encode(file)).To(Succeed())
		got := importSchematic(ctx, WireRoundTrip(env))
		st := as[schematic.PipeEdgeConfig](got.Edges[0].Config.Variant).States
		Expect(as[schematic.ChannelSource](st[0].Source.Variant).Key).To(BeNil())
	})
})
