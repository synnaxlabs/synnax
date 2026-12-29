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
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/schematic"
	"github.com/synnaxlabs/synnax/pkg/service/schematic/symbol"
	"github.com/synnaxlabs/synnax/pkg/service/table"
	svclayer "github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/x/defaults"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe(
	"Check: a heal of a control",
	Ordered,
	ContinueOnFailure,
	func() {
		var (
			layer *service.Layer
			db    *gorp.DB
			proj  project.Project
			sym   symbol.Symbol
		)
		BeforeAll(func(ctx SpecContext) {
			ShouldNotLeakGoroutines()
			node := testutil.NewNode(ctx)
			db = node.DB
			layer = MustOpenContext(svclayer.Open(ctx, node))
			proj = project.Project{Name: "Control heals"}
			sym = defaults.Fill(symbol.Symbol{
				Name: uuid.New().String(),
				Data: symbol.Spec{
					Drawing: symbol.Drawing{
						Variant: symbol.SVGDrawing{Markup: "<svg/>"},
					},
					States: []symbol.State{{Variant: symbol.NumberState{
						BaseState: symbol.BaseState{Key: "level", Name: "Level"},
					}}},
				},
			})
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				if err := layer.Project.NewWriter(tx).Create(ctx, &proj); err != nil {
					return err
				}
				return layer.Schematic.Symbol.NewWriter(tx).Create(ctx, &sym)
			})).To(Succeed())
		})

		// replaced creates a channel in a new folder and the record that holds it,
		// deletes the channel, and creates a channel at its path. It returns the
		// deleted key and the new key.
		replaced := func(
			ctx SpecContext,
			hold func(gorp.Tx, channel.Key) error,
		) (channel.Key, channel.Key) {
			GinkgoHelper()
			g := group.Group{Name: UniqueChannelName(), Scope: resource.TypeChannel}
			dead := channel.Channel{
				Name:     UniqueChannelName(),
				DataType: telem.Float32T,
				Virtual:  true,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				if err := layer.Group.NewWriter(tx).Create(ctx, &g); err != nil {
					return err
				}
				dead.Group = &g.Key
				if err := layer.Channel.NewWriter(tx).Create(ctx, &dead); err != nil {
					return err
				}
				return hold(tx, dead.Key())
			})).To(Succeed())
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return layer.Channel.NewWriter(tx).Delete(ctx, dead.Key(), false)
			})).To(Succeed())
			live := channel.Channel{
				Name:     dead.Name,
				DataType: telem.Float32T,
				Virtual:  true,
				Group:    &g.Key,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return layer.Channel.NewWriter(tx).Create(ctx, &live)
			})).To(Succeed())
			return dead.Key(), live.Key()
		}

		// healed replaces the channel that the one node of a schematic binds as bind
		// does. It returns the stored node config, the deleted key, and the new key.
		healed := func(
			ctx SpecContext,
			bind func(channel.Key) schematic.NodeConfig,
		) (schematic.NodeConfig, channel.Key, channel.Key) {
			GinkgoHelper()
			sch := schematic.Schematic{Name: uuid.New().String(), Project: &proj.Key}
			dead, live := replaced(ctx, func(tx gorp.Tx, k channel.Key) error {
				sch.Nodes = []schematic.Node{{Key: "control", Config: bind(k)}}
				return layer.Schematic.NewWriter(tx).Create(ctx, &sch)
			})
			var stored schematic.Schematic
			Expect(layer.Schematic.NewRetrieve().
				Where(schematic.MatchKeys(sch.Key)).
				Entry(&stored).
				Exec(ctx, db)).To(Succeed())
			Expect(stored.Nodes).To(HaveLen(1))
			return stored.Nodes[0].Config, dead, live
		}

		It("Should move the state channel of each control cell and leave its command "+
			"channel when a create heals its path", func(ctx SpecContext) {
			tbl := defaults.Fill(
				table.Table{Name: uuid.New().String(), Project: &proj.Key},
			)
			dead, live := replaced(ctx, func(tx gorp.Tx, k channel.Key) error {
				var button table.ButtonCellConfig
				button.SetDefaults()
				button.CommandChannel = k
				var sw table.SwitchCellConfig
				sw.SetDefaults()
				sw.StateChannel, sw.CommandChannel = k, k
				var setpoint table.SetpointCellConfig
				setpoint.SetDefaults()
				setpoint.StateChannel, setpoint.CommandChannel = k, k
				var sel table.SelectCellConfig
				sel.SetDefaults()
				sel.StateChannel, sel.CommandChannel = k, k
				tbl.Columns = []table.Column{
					{Key: "a", Size: 72},
					{Key: "b", Size: 72},
					{Key: "c", Size: 72},
					{Key: "d", Size: 72},
				}
				tbl.Rows = []table.Row{{Key: "row", Size: 36, Cells: []table.Cell{
					{Key: "button", Config: table.CellConfig{Variant: button}},
					{Key: "switch", Config: table.CellConfig{Variant: sw}},
					{Key: "setpoint", Config: table.CellConfig{Variant: setpoint}},
					{Key: "select", Config: table.CellConfig{Variant: sel}},
				}}}
				return layer.Table.NewWriter(tx).Create(ctx, &tbl)
			})
			var stored table.Table
			Expect(layer.Table.NewRetrieve().
				Where(table.MatchKeys(tbl.Key)).
				Entry(&stored).
				Exec(ctx, db)).To(Succeed())
			Expect(stored.Rows).To(HaveLen(1))
			heals := And(
				HaveField("StateChannel", live),
				HaveField("CommandChannel", dead),
			)
			Expect(stored.Rows[0].Cells).To(HaveExactElements(
				HaveField("Config.Variant", HaveField("CommandChannel", dead)),
				HaveField("Config.Variant", heals),
				HaveField("Config.Variant", heals),
				HaveField("Config.Variant", heals),
			))
		})

		DescribeTable(
			"Should move the field a control symbol shows and leave the field it "+
				"commands when a create heals its path",
			func(
				ctx SpecContext,
				bind func(channel.Key) schematic.NodeConfig,
				fields func(schematic.NodeConfig) (shown, commanded channel.Key),
			) {
				cfg, dead, live := healed(ctx, bind)
				shown, commanded := fields(cfg)
				Expect(
					[]channel.Key{shown, commanded},
				).To(Equal([]channel.Key{live, dead}))
			},
			Entry(
				"an input",
				func(k channel.Key) schematic.NodeConfig {
					var c schematic.InputNodeConfig
					c.SetDefaults()
					c.StateChannel, c.CommandChannel = k, k
					return schematic.NodeConfig{Variant: c}
				},
				func(c schematic.NodeConfig) (channel.Key, channel.Key) {
					v := variantAs[schematic.InputNodeConfig](c.Variant)
					return v.StateChannel, v.CommandChannel
				},
			),
			Entry(
				"a setpoint",
				func(k channel.Key) schematic.NodeConfig {
					var c schematic.SetpointNodeConfig
					c.SetDefaults()
					c.StateChannel, c.CommandChannel = k, k
					return schematic.NodeConfig{Variant: c}
				},
				func(c schematic.NodeConfig) (channel.Key, channel.Key) {
					v := variantAs[schematic.SetpointNodeConfig](c.Variant)
					return v.StateChannel, v.CommandChannel
				},
			),
			Entry(
				"a select",
				func(k channel.Key) schematic.NodeConfig {
					var c schematic.SelectNodeConfig
					c.SetDefaults()
					c.StateChannel, c.CommandChannel = k, k
					return schematic.NodeConfig{Variant: c}
				},
				func(c schematic.NodeConfig) (channel.Key, channel.Key) {
					v := variantAs[schematic.SelectNodeConfig](c.Variant)
					return v.StateChannel, v.CommandChannel
				},
			),
			Entry(
				"an equipment symbol's state",
				func(k channel.Key) schematic.NodeConfig {
					return defaults.Fill(schematic.NodeConfig{
						Variant: schematic.SymbolNodeConfig{
							Spec: symbol.Ref{Variant: symbol.CustomRef{Key: sym.Key}},
							States: []schematic.StateBinding{{
								Key: "level",
								Source: &schematic.Source{
									Variant: schematic.ChannelSource{
										Key:     new(k),
										Command: new(k),
									},
								},
							}},
						},
					})
				},
				func(c schematic.NodeConfig) (channel.Key, channel.Key) {
					src := variantAs[schematic.SymbolNodeConfig](c.Variant).States[0].Source
					v := variantAs[schematic.ChannelSource](src.Variant)
					return *v.Key, *v.Command
				},
			),
		)
	},
)

// variantAs returns v as T, and fails the spec when v holds another type.
func variantAs[T any](v any) T {
	GinkgoHelper()
	t, ok := v.(T)
	Expect(ok).To(BeTrue())
	return t
}
