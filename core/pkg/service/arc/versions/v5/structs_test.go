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
	v5 "github.com/synnaxlabs/synnax/pkg/service/arc/versions/v5"
	channelv1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	"github.com/synnaxlabs/x/encoding/msgpack"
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

var _ = Describe("RenameInGraph", func() {
	// named returns a graph that uses name in each place that can hold it.
	named := func(name string) graph.Graph {
		param := types.Params{{Name: name}, {Name: "other"}}
		return graph.Graph{
			Functions: ir.Functions{
				{Key: name, Inputs: param, Outputs: param},
				{Key: "other"},
			},
			Edges: graph.Edges{{Key: "e", Edge: ir.Edge{
				Source: ir.Handle{Node: "struct", Param: name},
				Target: ir.Handle{Node: "n", Param: name},
			}}},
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

	It("Should return a graph without the name as it is", func() {
		Expect(v5.RenameInGraph(named("other"), "gone", "to")).
			To(Equal(named("other")))
		Expect(v5.RenameInGraph(graph.Graph{}, "gone", "to")).To(Equal(graph.Graph{}))
	})
})
