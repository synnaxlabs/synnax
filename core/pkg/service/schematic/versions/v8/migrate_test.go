// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v8_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/gorp/migrate"
	v0 "github.com/synnaxlabs/synnax/pkg/service/schematic/versions/v0"
	v7 "github.com/synnaxlabs/synnax/pkg/service/schematic/versions/v7"
	v8 "github.com/synnaxlabs/synnax/pkg/service/schematic/versions/v8"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/spatial"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var _ = Describe("MigrateNode", func() {
	It("Should drop the node's measured dimensions", func(ctx SpecContext) {
		got := MustSucceed(v8.MigrateNode(ctx, v7.Node{
			Key:      "n1",
			Position: spatial.XY{X: 1.5, Y: -2.5},
			ZIndex:   3,
			Measured: spatial.Dimensions{Width: 125, Height: 250},
		}))
		Expect(got).To(Equal(v8.Node{
			Key:      "n1",
			Position: spatial.XY{X: 1.5, Y: -2.5},
			ZIndex:   3,
		}))
	})
})

var _ = Describe("MigrateSchematic", func() {
	It("Should drop measured from every node", func(ctx SpecContext) {
		key := uuid.New()
		got := MustSucceed(v8.MigrateSchematic(ctx, v7.Schematic{
			Key:      key,
			Name:     "Press Panel",
			Snapshot: true,
			Nodes: []v7.Node{
				{
					Key:      "valve",
					Position: spatial.XY{X: 10, Y: 20},
					ZIndex:   1,
					Measured: spatial.Dimensions{Width: 100, Height: 50},
				},
				{
					Key:      "tank",
					Position: spatial.XY{X: 30, Y: 40},
					Measured: spatial.Dimensions{Width: 200, Height: 300},
				},
			},
			Edges: []v7.Edge{{
				Key:    "e1",
				Source: v7.Handle{Node: "valve", Param: "outlet"},
				Target: v7.Handle{Node: "tank", Param: "inlet"},
			}},
			Configs: map[string]msgpack.EncodedJSON{
				"valve": {"variant": "valve"},
			},
		}))
		Expect(got).To(Equal(v8.Schematic{
			Key:      key,
			Name:     "Press Panel",
			Snapshot: true,
			Nodes: []v8.Node{
				{Key: "valve", Position: spatial.XY{X: 10, Y: 20}, ZIndex: 1},
				{Key: "tank", Position: spatial.XY{X: 30, Y: 40}},
			},
			Edges: []v7.Edge{{
				Key:    "e1",
				Source: v7.Handle{Node: "valve", Param: "outlet"},
				Target: v7.Handle{Node: "tank", Param: "inlet"},
			}},
			Configs: map[string]msgpack.EncodedJSON{
				"valve": {"variant": "valve"},
			},
		}))
	})
})

var _ = Describe("Migration", func() {
	It("Should rewrite v7-encoded entries through the v8 codec", func(ctx SpecContext) {
		db := DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		seed := v7.Schematic{
			Key:  uuid.New(),
			Name: "Stored",
			Nodes: []v7.Node{
				{
					Key:      "a",
					Position: spatial.XY{X: 1, Y: 2},
					ZIndex:   4,
					Measured: spatial.Dimensions{Width: 80, Height: 40},
				},
				{
					Key:      "b",
					Position: spatial.XY{X: 3, Y: 4},
					Measured: spatial.Dimensions{Width: 60, Height: 30},
				},
			},
			Edges: []v7.Edge{{
				Key:    "e1",
				Source: v7.Handle{Node: "a", Param: "outlet"},
				Target: v7.Handle{Node: "b", Param: "inlet"},
			}},
			Configs: map[string]msgpack.EncodedJSON{"a": {"variant": "valve"}},
		}
		MustSucceed(
			gorp.OpenTable(ctx, gorp.TableConfig[v7.Key, *v7.Schematic]{DB: db}),
		)
		Expect(gorp.NewCreate[v7.Key, *v7.Schematic]().
			Entry(&seed).Exec(ctx, db)).To(Succeed())
		noop := func(context.Context, gorp.Tx, alamos.Instrumentation) error {
			return nil
		}
		Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
			DB:        db,
			Namespace: "Schematic",
			Migrations: []gorp.Migration{
				migrate.New(v0.Migration.Key(), noop),
				migrate.New(v7.Migration.Key(), noop),
				v8.Migration,
			},
		})).To(Succeed())
		var got v8.Schematic
		Expect(gorp.BindValue(gorp.NewRetrieve[v8.Key, *v8.Schematic]().
			Where(gorp.MatchKeys[v8.Key, *v8.Schematic](seed.Key)),
			&got).Exec(ctx, db)).To(Succeed())
		Expect(got.Key).To(Equal(seed.Key))
		Expect(got.Name).To(Equal(seed.Name))
		Expect(got.Nodes).To(Equal([]v8.Node{
			{Key: "a", Position: spatial.XY{X: 1, Y: 2}, ZIndex: 4},
			{Key: "b", Position: spatial.XY{X: 3, Y: 4}},
		}))
		Expect(got.Edges).To(Equal(seed.Edges))
		Expect(got.Configs).To(Equal(seed.Configs))
	})
})

var _ = Describe("NormalizeScales", func() {
	scale := func(cfg msgpack.EncodedJSON) v8.Schematic {
		return v8.Schematic{Configs: map[string]msgpack.EncodedJSON{"s1": cfg}}
	}

	It("Should state a stored scale's orientation as its axis", func() {
		s := scale(msgpack.EncodedJSON{"variant": "scale", "orientation": "left"})
		v8.NormalizeScales(s)
		Expect(s.Configs["s1"]["orientation"]).To(Equal("top"))
	})

	It("Should take the tick gutter off a stored scale's width", func() {
		s := scale(msgpack.EncodedJSON{
			"variant":    "scale",
			"dimensions": map[string]any{"width": 60.0, "height": 160.0},
		})
		v8.NormalizeScales(s)
		dims := s.Configs["s1"]["dimensions"]
		Expect(dims).To(Equal(map[string]any{"width": 34.0, "height": 160.0}))
	})

	It("Should hold a narrow bar at zero rather than going negative", func() {
		s := scale(msgpack.EncodedJSON{
			"variant":    "scale",
			"dimensions": map[string]any{"width": 10.0},
		})
		v8.NormalizeScales(s)
		Expect(s.Configs["s1"]["dimensions"]).To(Equal(map[string]any{"width": 0.0}))
	})

	It("Should keep the width of a scale drawn without its ticks", func() {
		s := scale(msgpack.EncodedJSON{
			"variant":    "scale",
			"dimensions": map[string]any{"width": 60.0},
			"indicator":  map[string]any{"showScale": false},
		})
		v8.NormalizeScales(s)
		Expect(s.Configs["s1"]["dimensions"]).To(Equal(map[string]any{"width": 60.0}))
	})

	It("Should leave a scale that already states its axis untouched", func() {
		cfg := msgpack.EncodedJSON{
			"variant":     "scale",
			"orientation": "right",
			"dimensions":  map[string]any{"width": 160.0, "height": 34.0},
		}
		s := scale(cfg)
		v8.NormalizeScales(s)
		Expect(s.Configs["s1"]).To(Equal(cfg))
	})

	It("Should leave every other symbol untouched", func() {
		cfg := msgpack.EncodedJSON{
			"variant":     "valve",
			"orientation": "left",
			"dimensions":  map[string]any{"width": 60.0},
		}
		s := scale(cfg)
		v8.NormalizeScales(s)
		Expect(s.Configs["s1"]).To(Equal(cfg))
	})

	It("Should leave a scale it has already normalized untouched", func() {
		s := scale(msgpack.EncodedJSON{
			"variant":    "scale",
			"dimensions": map[string]any{"width": 60.0},
		})
		v8.NormalizeScales(s)
		once := s.Configs["s1"]["dimensions"]
		v8.NormalizeScales(s)
		Expect(s.Configs["s1"]["dimensions"]).To(Equal(once))
	})
})

var _ = Describe("ScaleMigration", func() {
	// v0.57 drew every scale vertical with its ticks inside the width, whatever
	// orientation its form stored.
	DescribeTable("Should restate every scale a v0.57 Core stored",
		func(ctx SpecContext, orientation string) {
			db := DeferClose(gorp.Wrap(memkv.New()))
			StartRun(db.Run)
			stored := v8.Schematic{
				Key: uuid.New(),
				Configs: map[string]msgpack.EncodedJSON{"s1": {
					"variant":     "scale",
					"orientation": orientation,
					"dimensions":  map[string]any{"width": 60.0, "height": 160.0},
				}},
			}
			MustSucceed(gorp.OpenTable(ctx, gorp.TableConfig[v8.Key, *v8.Schematic]{
				DB: db,
			}))
			Expect(gorp.NewCreate[v8.Key, *v8.Schematic]().
				Entry(&stored).Exec(ctx, db)).To(Succeed())
			Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
				DB:         db,
				Namespace:  "Schematic",
				Migrations: []gorp.Migration{v8.ScaleMigration},
			})).To(Succeed())
			var got v8.Schematic
			Expect(gorp.BindValue(gorp.NewRetrieve[v8.Key, *v8.Schematic]().
				Where(gorp.MatchKeys[v8.Key, *v8.Schematic](stored.Key)),
				&got).Exec(ctx, db)).To(Succeed())
			Expect(got.Configs["s1"]["orientation"]).To(Equal("top"))
			Expect(got.Configs["s1"]["dimensions"]).To(Equal(
				map[string]any{"width": 34.0, "height": 160.0},
			))
		},
		Entry("left", "left"),
		Entry("top", "top"),
		Entry("right", "right"),
		Entry("bottom", "bottom"),
	)
})
