// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v1_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	v0 "github.com/synnaxlabs/arc/graph/versions/v0"
	v1 "github.com/synnaxlabs/arc/graph/versions/v1"
	irv0 "github.com/synnaxlabs/arc/ir/versions/v0"
	ir "github.com/synnaxlabs/arc/ir/versions/v1"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/spatial"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("MigrateGraph", func() {
	It("Should move node types and configs into inputs", func(ctx SpecContext) {
		migrated := MustSucceed(v1.MigrateGraph(ctx, v0.Graph{
			Functions: irv0.Functions{{Key: "f"}},
			Edges:     irv0.Edges{{Kind: irv0.EdgeKindContinuous}},
			Nodes: v0.Nodes{{
				Key:    "n1",
				Type:   "add",
				Config: msgpack.EncodedJSON{"rate": "10"},
			}},
		}))
		Expect(migrated.Functions).To(HaveLen(1))
		Expect(migrated.Functions[0].Key).To(Equal("f"))
		Expect(migrated.Edges).To(HaveLen(1))
		Expect(migrated.Nodes).To(Equal(v1.Nodes{{Key: "n1"}}))
		Expect(migrated.Inputs).To(Equal(map[string]msgpack.EncodedJSON{
			"n1": {"type": "add", "rate": "10"},
		}))
	})

	It("Should carry edge endpoints and assign fresh edge keys", func(ctx SpecContext) {
		migrated := MustSucceed(v1.MigrateGraph(ctx, v0.Graph{
			Edges: irv0.Edges{{
				Source: irv0.Handle{Node: "a", Param: "out"},
				Target: irv0.Handle{Node: "b", Param: "in"},
				Kind:   irv0.EdgeKindContinuous,
			}},
		}))
		Expect(migrated.Edges).To(HaveLen(1))
		edge := migrated.Edges[0]
		Expect(edge.Source).To(Equal(ir.Handle{Node: "a", Param: "out"}))
		Expect(edge.Target).To(Equal(ir.Handle{Node: "b", Param: "in"}))
		Expect(edge.Kind).To(Equal(ir.EdgeKindContinuous))
		MustSucceed(uuid.Parse(edge.Key))
	})

	It("Should assign a distinct key to each edge", func(ctx SpecContext) {
		edge := irv0.Edge{
			Source: irv0.Handle{Node: "a", Param: "out"},
			Target: irv0.Handle{Node: "b", Param: "in"},
		}
		migrated := MustSucceed(v1.MigrateGraph(ctx, v0.Graph{
			Edges: irv0.Edges{edge, edge},
		}))
		Expect(migrated.Edges).To(HaveLen(2))
		Expect(migrated.Edges[0].Key).ToNot(Equal(migrated.Edges[1].Key))
	})

	It("Should carry node keys and positions", func(ctx SpecContext) {
		migrated := MustSucceed(v1.MigrateGraph(ctx, v0.Graph{
			Nodes: v0.Nodes{{Key: "n1", Position: spatial.XY{X: 1, Y: 2}}},
		}))
		Expect(migrated.Nodes).To(Equal(v1.Nodes{
			{Key: "n1", Position: spatial.XY{X: 1, Y: 2}},
		}))
	})
})
