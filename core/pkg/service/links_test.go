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
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/graph"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution"
	distchannel "github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/schematic"
	"github.com/synnaxlabs/synnax/pkg/service/table"
	svclayer "github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/synnax/pkg/service/vis"
	storagetestutil "github.com/synnaxlabs/synnax/pkg/storage/testutil"
	"github.com/synnaxlabs/x/defaults"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/kv"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// A 0.62 import kept the raw channel keys of another Core in schematics and tables.
// Each spec writes them with a Core, then starts this Core on the store as a 0.62
// store, which runs v63_clear_unissued_channel_links.
var _ = Describe("ClearUnissuedChannelLinks", func() {
	const step = "v63_clear_unissued_channel_links"
	appliedKey := []byte("gorp.migration.Composition")
	type core struct {
		node    testutil.Node
		layer   *service.Layer
		db      *gorp.DB
		stopped *bool
	}
	var (
		store storagetestutil.Layer
		proj  project.Project
	)
	// openStore opens the store of the spec, which its Cores open on in turn. The store
	// and each Core run until the spec's cleanup closes them, after the spec ends.
	openStore := func() {
		GinkgoHelper()
		store = storagetestutil.OpenLayer(GinkgoT().Context())
		DeferCleanup(func() { Expect(store.Close()).To(Succeed()) })
	}
	stop := func(ctx SpecContext, c core) {
		GinkgoHelper()
		if *c.stopped {
			return
		}
		*c.stopped = true
		Expect(c.layer.Close(ctx)).To(Succeed())
		Expect(c.node.Close()).To(Succeed())
	}
	start := func(ctx SpecContext) core {
		GinkgoHelper()
		n := testutil.OpenNode(
			GinkgoT().Context(),
			distribution.LayerConfig{Storage: store.Layer},
		)
		c := core{
			node:    n,
			layer:   MustSucceed(svclayer.Open(ctx, n)),
			db:      n.DB,
			stopped: new(bool),
		}
		DeferCleanup(func(ctx SpecContext) { stop(ctx, c) })
		return c
	}
	applied := func() []string {
		GinkgoHelper()
		b, closer := MustSucceed2(store.KV.Get(appliedKey))
		var keys []string
		Expect(json.Unmarshal(b, &keys)).To(Succeed())
		Expect(closer.Close()).To(Succeed())
		return keys
	}
	// openOld starts the Core that writes the 0.62 records, with a project for them.
	openOld := func(ctx SpecContext) core {
		GinkgoHelper()
		openStore()
		c := start(ctx)
		proj = project.Project{Name: "Upgraded"}
		Expect(c.db.WithTx(ctx, func(tx gorp.Tx) error {
			return c.layer.Project.NewWriter(tx).Create(ctx, &proj)
		})).To(Succeed())
		return c
	}
	// clearLinks stops old, makes its store a 0.62 store, which has not applied the
	// step and holds no first-open record of a key counter, and starts this Core on it.
	// The step then runs as a Core that opened after every channel so far.
	clearLinks := func(ctx SpecContext, old core) core {
		GinkgoHelper()
		stop(ctx, old)
		keys := slices.DeleteFunc(applied(), func(k string) bool { return k == step })
		Expect(store.KV.Set(ctx, appliedKey, MustSucceed(json.Marshal(keys)))).
			To(Succeed())
		iter := MustSucceed(store.KV.OpenIterator(kv.IterPrefix(nil)))
		var firstOpen [][]byte
		for ok := iter.First(); ok; ok = iter.Next() {
			if bytes.HasSuffix(iter.Key(), []byte(".firstOpen")) {
				firstOpen = append(firstOpen, slices.Clone(iter.Key()))
			}
		}
		Expect(iter.Close()).To(Succeed())
		Expect(firstOpen).ToNot(BeEmpty())
		for _, k := range firstOpen {
			Expect(store.KV.Delete(ctx, k)).To(Succeed())
		}
		c := start(ctx)
		Expect(applied()).To(ContainElement(step))
		return c
	}

	createChannel := func(ctx SpecContext, c core) channel.Channel {
		GinkgoHelper()
		ch := channel.Channel{
			Name:     UniqueChannelName(),
			DataType: telem.Float32T,
			Virtual:  true,
		}
		Expect(c.db.WithTx(ctx, func(tx gorp.Tx) error {
			return c.layer.Channel.NewWriter(tx).Create(ctx, &ch)
		})).To(Succeed())
		return ch
	}

	// storeUpgraded writes a schematic and a table that hold keys, as a 0.62 import
	// left them: with no reference check.
	storeUpgraded := func(
		ctx SpecContext,
		c core,
		keys ...channel.Key,
	) (schematic.Schematic, table.Table) {
		GinkgoHelper()
		sch := schematic.Schematic{
			Key:     uuid.New(),
			Name:    "imported",
			Project: &proj.Key,
		}
		tbl := table.Table{Key: uuid.New(), Name: "imported", Project: &proj.Key}
		row := table.Row{Key: "r0", Size: 30}
		for i, k := range keys {
			var value schematic.ReadoutNodeConfig
			value.SetDefaults()
			value.Channel = k
			sch.Nodes = append(sch.Nodes, schematic.Node{
				Key:    fmt.Sprintf("value_%d", i),
				Config: schematic.NodeConfig{Variant: value},
			})
			cfg := defaults.Fill(table.CellConfig{
				Variant: table.ReadoutCellConfig{ReadoutConfig: vis.ReadoutConfig{
					NumericTelemConfig: vis.NumericTelemConfig{Channel: k},
				}},
			})
			tbl.Columns = append(tbl.Columns, table.Column{
				Key:  fmt.Sprintf("c%d", i),
				Size: 80,
			})
			row.Cells = append(row.Cells, table.Cell{
				Key:    fmt.Sprintf("cell_%d", i),
				Config: cfg,
			})
		}
		tbl.Rows = []table.Row{row}
		Expect(c.db.WithTx(ctx, func(tx gorp.Tx) error {
			if err := gorp.WrapWriter[schematic.Key, *schematic.Schematic](tx).
				Set(ctx, &sch); err != nil {
				return err
			}
			return gorp.WrapWriter[table.Key, *table.Table](tx).Set(ctx, &tbl)
		})).To(Succeed())
		return sch, tbl
	}

	schematicKeys := func(ctx SpecContext, c core, k schematic.Key) []channel.Key {
		GinkgoHelper()
		var sch schematic.Schematic
		Expect(c.layer.Schematic.NewRetrieve().
			Where(schematic.MatchKeys(k)).
			Entry(&sch).
			Exec(ctx, c.db)).To(Succeed())
		keys := make([]channel.Key, len(sch.Nodes))
		for i, n := range sch.Nodes {
			value, ok := n.Config.Variant.(schematic.ReadoutNodeConfig)
			Expect(ok).To(BeTrue())
			keys[i] = value.Channel
		}
		return keys
	}

	tableKeys := func(ctx SpecContext, c core, k table.Key) []channel.Key {
		GinkgoHelper()
		var tbl table.Table
		Expect(c.layer.Table.NewRetrieve().
			Where(table.MatchKeys(k)).
			Entry(&tbl).
			Exec(ctx, c.db)).To(Succeed())
		keys := make([]channel.Key, len(tbl.Rows[0].Cells))
		for i, cell := range tbl.Rows[0].Cells {
			value, ok := cell.Config.Variant.(table.ReadoutCellConfig)
			Expect(ok).To(BeTrue())
			keys[i] = value.Channel
		}
		return keys
	}

	It(
		"Should keep its key, which the applied set holds forever",
		func(ctx SpecContext) {
			openStore()
			start(ctx)
			Expect(applied()).To(ContainElement(step))
		},
	)

	It("Should clear a never-issued key and keep a deleted and a live key", func(
		ctx SpecContext,
	) {
		old := openOld(ctx)
		live := createChannel(ctx, old)
		dead := createChannel(ctx, old)
		Expect(old.db.WithTx(ctx, func(tx gorp.Tx) error {
			return old.layer.Channel.NewWriter(tx).Delete(ctx, dead.Key(), false)
		})).To(Succeed())
		never := live.Key() + 1000
		sch, tbl := storeUpgraded(ctx, old, never, dead.Key(), live.Key())
		c := clearLinks(ctx, old)
		Expect(schematicKeys(ctx, c, sch.Key)).To(Equal(
			[]channel.Key{0, dead.Key(), live.Key()},
		))
		Expect(tableKeys(ctx, c, tbl.Key)).To(Equal(
			[]channel.Key{0, dead.Key(), live.Key()},
		))
	})

	It("Should clear a never-issued key from an Arc graph node, after which the Arc "+
		"saves and its compile names the input", func(ctx SpecContext) {
		old := openOld(ctx)
		live := createChannel(ctx, old)
		never := live.Key() + 1000
		g := graph.Graph{
			Nodes: graph.Nodes{{Key: "source"}, {Key: "sink"}},
			Edges: graph.Edges{{
				Key:    "edge",
				Source: ir.Handle{Node: "source", Param: ir.DefaultOutputParam},
				Target: ir.Handle{Node: "sink", Param: ir.DefaultInputParam},
			}},
			Inputs: map[string]msgpack.EncodedJSON{
				"source": {"type": "on", "channel": float64(never)},
				"sink":   {"type": "write", "channel": float64(live.Key())},
			},
		}
		a := arc.Arc{Variant: arc.AutomationArc{Base: arc.Base{
			Key:    uuid.New(),
			Name:   "imported",
			Source: arc.Source{Variant: arc.GraphSource{Graph: g}},
		}}}
		key := a.Base().Key
		Expect(old.db.WithTx(ctx, func(tx gorp.Tx) error {
			return gorp.WrapWriter[arc.Key, *arc.Arc](tx).Set(ctx, &a)
		})).To(Succeed())
		c := clearLinks(ctx, old)
		var stored arc.Arc
		Expect(c.layer.Arc.NewRetrieve().
			Where(arc.MatchKeys(key)).
			Entry(&stored).
			Exec(ctx, c.db)).To(Succeed())
		src, ok := stored.Base().Source.Variant.(arc.GraphSource)
		Expect(ok).To(BeTrue())
		Expect(src.Graph.Inputs["source"]).ToNot(HaveKey("channel"))
		Expect(src.Graph.Inputs["sink"]).To(HaveKeyWithValue("channel", BeNumerically(
			"==",
			live.Key(),
		)))
		Expect(c.db.WithTx(ctx, func(tx gorp.Tx) error {
			return c.layer.Arc.NewWriter(tx).Apply(ctx, key, arc.NewSetAction(
				arc.SetPayload{Path: []string{"name"}, Value: "renamed"},
			))
		})).To(Succeed())
		Expect(c.layer.Arc.CompileProgram(ctx, key)).Error().
			To(MatchError(ContainSubstring(
				"[E5004]: invalid flow connection: node 'source' (on) missing " +
					"required input 'channel'",
			)))
	})

	It("Should keep a key of another node of an old cluster up to the last stored "+
		"one, and clear a later key, which a new channel can take", func(ctx SpecContext) {
		old := openOld(ctx)
		last := channel.Channel{
			RawKey:   distchannel.NewKey(3, 9),
			Name:     UniqueChannelName(),
			DataType: telem.Float32T,
			Virtual:  true,
		}
		Expect(gorp.WrapWriter[channel.Key, *channel.Channel](old.db).
			Set(ctx, &last)).To(Succeed())
		dead, later := distchannel.NewKey(3, 4), distchannel.NewKey(4, 1)
		sch, tbl := storeUpgraded(ctx, old, dead, later)
		c := clearLinks(ctx, old)
		Expect(schematicKeys(ctx, c, sch.Key)).To(Equal([]channel.Key{dead, 0}))
		Expect(tableKeys(ctx, c, tbl.Key)).To(Equal([]channel.Key{dead, 0}))
	})

	It(
		"Should let a write hold a key of another node of an old cluster up to the last "+
			"stored one",
		func(ctx SpecContext) {
			c := openOld(ctx)
			Expect(c.node.Channel.Reserve(
				ctx, channel.Keys{distchannel.NewKey(3, 9)},
			)).To(Succeed())
			write := func(key channel.Key) error {
				return c.db.WithTx(ctx, func(tx gorp.Tx) error {
					return c.layer.Schematic.NewWriter(tx).
						Create(ctx, &schematic.Schematic{
							Name:    "other node",
							Project: &proj.Key,
							Nodes:   []schematic.Node{readoutNode(key)},
						})
				})
			}
			Expect(write(distchannel.NewKey(3, 4))).To(Succeed())
			Expect(write(distchannel.NewKey(4, 1))).
				To(MatchError(ContainSubstring("was never issued")))
		},
	)

	It("Should let the removal of an upgraded symbol be undone", func(ctx SpecContext) {
		old := openOld(ctx)
		live := createChannel(ctx, old)
		sch, _ := storeUpgraded(
			ctx,
			old,
			live.Key()+3000,
		)
		c := clearLinks(ctx, old)
		apply := func(act schematic.Action) error {
			return c.db.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := c.layer.Schematic.NewWriter(tx).Apply(ctx, sch.Key, act)
				return err
			})
		}
		var stored schematic.Schematic
		Expect(c.layer.Schematic.NewRetrieve().
			Where(schematic.MatchKeys(sch.Key)).
			Entry(&stored).
			Exec(ctx, c.db)).To(Succeed())
		Expect(apply(schematic.NewRemoveNodeAction(
			schematic.RemoveNodePayload{Key: "value_0"},
		))).To(Succeed())
		Expect(apply(schematic.NewSetNodeAction(
			schematic.SetNodePayload{Node: stored.Nodes[0]},
		))).To(Succeed())
	})

	It("Should not bind an upgraded symbol to the next channel the Core creates", func(
		ctx SpecContext,
	) {
		old := openOld(ctx)
		last := createChannel(ctx, old)
		never := last.Key() + 1
		sch, _ := storeUpgraded(ctx, old, never)
		c := clearLinks(ctx, old)
		next := createChannel(ctx, c)
		Expect(next.Key()).To(Equal(never))
		uses := MustSucceed(c.layer.Channel.Uses(ctx, c.db, []channel.Key{next.Key()}))
		Expect(uses[0]).ToNot(ContainElement(HaveField(
			"Holder", gorp.NewTarget("schematic", sch.Key),
		)))
	})
})
