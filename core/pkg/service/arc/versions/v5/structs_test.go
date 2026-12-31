// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v5_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	graph "github.com/synnaxlabs/arc/graph/versions/v1"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/gorp"
	v5 "github.com/synnaxlabs/synnax/pkg/service/arc/versions/v5"
	channelv1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	"github.com/synnaxlabs/x/encoding/msgpack"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var _ = Describe("HoldStructs", func() {
	const held = channelv1.HeldStruct

	It("Should hold each name struct in the text of an Arc", func() {
		a := textArc(text.Text{Doc: text.Create("struct := 1 // struct")})
		got := textOf(v5.HoldStructs(a).Base()).Materialize().Raw
		Expect(got).To(Equal(held + " := 1 // struct"))
	})

	It("Should keep the document of an Arc with no name struct", func() {
		stored := text.Text{Doc: text.Create("x := 1 // struct")}
		Expect(textOf(v5.HoldStructs(textArc(stored)).Base())).To(Equal(stored))
	})

	It("Should hold each name struct in the bodies of a graph", func() {
		old := graphArc("{ return struct }")
		Expect(bodyOf(v5.HoldStructs(old))).To(Equal("{ return " + held + " }"))
		Expect(bodyOf(old)).To(Equal("{ return struct }"))
	})
})

var _ = Describe("HoldStructMigration", func() {
	It("Should hold each name struct of each stored Arc", func(ctx SpecContext) {
		db := DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		old := textArc(text.Text{Doc: text.Create("struct := 1")})
		Expect(gorp.WrapWriter[v5.Key, *v5.Arc](db).Set(ctx, &old)).To(Succeed())
		Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
			DB:         db,
			Namespace:  "Arc",
			Migrations: []gorp.Migration{v5.HoldStructMigration},
		})).To(Succeed())
		var a v5.Arc
		Expect(gorp.BindValue(
			gorp.NewRetrieve[v5.Key, *v5.Arc]().
				Where(gorp.MatchKeys[v5.Key, *v5.Arc](old.Base().Key)),
			&a,
		).Exec(ctx, db)).To(Succeed())
		Expect(textOf(a.Base()).Materialize().Raw).
			To(Equal(channelv1.HeldStruct + " := 1"))
	})
})

var _ = Describe("RenameInGraph", func() {
	// named returns a graph that uses name in each place that can hold it.
	named := func(name string) graph.Graph {
		param := types.Params{{Name: name}, {Name: "other"}}
		edge := ir.Edge{
			Source: ir.Handle{Node: "struct", Param: name},
			Target: ir.Handle{Node: "n", Param: name},
		}
		return graph.Graph{
			Functions: ir.Functions{
				{Key: name, Inputs: param, Outputs: param},
				{Key: "other"},
			},
			Edges: graph.Edges{{Key: "e", Edge: edge}},
			Inputs: map[string]msgpack.EncodedJSON{
				"struct": {"type": name, name: 1.0, "label": "struct"},
			},
		}
	}

	It("Should rename the name everywhere that is no node key and no value", func() {
		old := named("struct")
		Expect(v5.RenameInGraph(old, "struct", "to")).To(Equal(named("to")))
		Expect(old).To(Equal(named("struct")))
	})

	It("Should rename a node of a function that hides a built-in one", func() {
		Expect(v5.RenameInGraph(named("select"), "select", "to")).
			To(Equal(named("to")))
	})

	It("Should keep the type of a node of a built-in function", func() {
		g := graph.Graph{Inputs: map[string]msgpack.EncodedJSON{
			"n": {"type": "select", "select": 1.0},
		}}
		Expect(v5.RenameInGraph(g, "select", "to").Inputs["n"]).
			To(Equal(msgpack.EncodedJSON{"type": "select", "to": 1.0}))
	})

	It("Should return a graph without the name as it is", func() {
		Expect(v5.RenameInGraph(named("other"), "gone", "to")).
			To(Equal(named("other")))
		Expect(v5.RenameInGraph(graph.Graph{}, "gone", "to")).To(Equal(graph.Graph{}))
	})
})
