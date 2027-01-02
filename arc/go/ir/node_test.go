// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package ir_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/types"
)

var _ = Describe("Node", func() {
	Describe("IsEntryNode", func() {
		reads := func(key uint32) types.Channels {
			return types.Channels{Read: map[uint32]string{key: "ch"}}
		}
		writes := func(key uint32) types.Channels {
			return types.Channels{Write: map[uint32]string{key: "ch"}}
		}
		edgeInto := func(nodeKey string) ir.Edge {
			return ir.Edge{Target: ir.Handle{Node: nodeKey, Param: "input"}}
		}
		DescribeTable(
			"Classification",
			func(node ir.Node, edges ir.Edges, expected bool) {
				Expect(node.IsEntryNode(edges)).To(Equal(expected))
			},
			Entry("no incoming edges and no channel reads",
				ir.Node{Key: "n"}, ir.Edges{}, true),
			Entry("an incoming edge",
				ir.Node{Key: "n"}, ir.Edges{edgeInto("n")}, false),
			Entry("a channel read",
				ir.Node{Key: "n", Channels: reads(1)}, ir.Edges{}, false),
			Entry("both an incoming edge and a channel read",
				ir.Node{Key: "n", Channels: reads(1)}, ir.Edges{edgeInto("n")}, false),
			Entry("an edge that targets a different node",
				ir.Node{Key: "n"}, ir.Edges{edgeInto("other")}, true),
			Entry("an edge that names the channel of an input",
				ir.Node{Key: "n", Inputs: types.Params{
					{Name: "input", Type: types.Chan(types.U8())},
				}}, ir.Edges{edgeInto("n")}, true),
			Entry("an edge that names the channel of an input that it reads",
				ir.Node{Key: "n", Channels: reads(1), Inputs: types.Params{
					{Name: "input", Type: types.Chan(types.U8())},
				}}, ir.Edges{edgeInto("n")}, false),
			Entry("an edge into a value input",
				ir.Node{Key: "n", Inputs: types.Params{
					{Name: "input", Type: types.U8()},
				}}, ir.Edges{edgeInto("n")}, false),
			Entry("a channel write only",
				ir.Node{Key: "n", Channels: writes(2)}, ir.Edges{}, true),
		)
	})

	DescribeTable("WritesThrough",
		func(node ir.Node, param string, expected bool) {
			Expect(node.WritesThrough(param)).To(Equal(expected))
		},
		Entry("a channel input of a node that reads no channel", ir.Node{
			Inputs: types.Params{{Name: "target", Type: types.Chan(types.U8())}},
		}, "target", true),
		Entry("a channel input of a node that reads a channel", ir.Node{
			Channels: types.Channels{Read: map[uint32]string{1: "ch"}},
			Inputs:   types.Params{{Name: "target", Type: types.Chan(types.U8())}},
		}, "target", false),
		Entry("a value input", ir.Node{
			Inputs: types.Params{{Name: "target", Type: types.U8()}},
		}, "target", false),
		Entry("an input that the node does not have", ir.Node{
			Inputs: types.Params{{Name: "target", Type: types.Chan(types.U8())}},
		}, "other", false),
	)

	DescribeTable("HoldsChannel",
		func(node ir.Node, expected bool) {
			Expect(node.HoldsChannel()).To(Equal(expected))
		},
		Entry("the variable node of a channel alias", ir.Node{
			Type:    "variable",
			Outputs: types.Params{{Name: "output", Type: types.Chan(types.U8())}},
		}, true),
		Entry("the variable node of a value", ir.Node{
			Type:    "variable",
			Outputs: types.Params{{Name: "output", Type: types.U32()}},
		}, false),
		Entry("a node of another type with a channel output", ir.Node{
			Type:    "constant",
			Outputs: types.Params{{Name: "output", Type: types.Chan(types.U8())}},
		}, false),
		Entry("a variable node with no outputs", ir.Node{Type: "variable"}, false),
	)

	Describe("IsOnceNode", func() {
		init := ir.Node{Key: "init", Outputs: types.Params{{Name: "output"}}}
		stateful := ir.Node{
			Key:    "reg",
			Type:   "stateful_variable",
			Inputs: types.Params{{Name: "f0"}, {Name: "f1"}},
		}
		plain := ir.Node{
			Key:    "var",
			Type:   "variable",
			Inputs: types.Params{{Name: "f0"}},
		}
		edge := func(target, param string) ir.Edge {
			return ir.Edge{
				Source: ir.Handle{Node: "init", Param: "output"},
				Target: ir.Handle{Node: target, Param: param},
			}
		}
		DescribeTable(
			"Classification",
			func(nodes ir.Nodes, edges ir.Edges, expected bool) {
				Expect(init.IsOnceNode(nodes, edges)).To(Equal(expected))
			},
			Entry("feeds the first input of a stateful variable",
				ir.Nodes{init, stateful}, ir.Edges{edge("reg", "f0")}, true),
			Entry("feeds a later input of a stateful variable",
				ir.Nodes{init, stateful}, ir.Edges{edge("reg", "f1")}, false),
			Entry("feeds a plain variable",
				ir.Nodes{init, plain}, ir.Edges{edge("var", "f0")}, false),
			Entry("has no outgoing edge",
				ir.Nodes{init, stateful}, ir.Edges{}, false),
			Entry("is not an entry node",
				ir.Nodes{init, stateful},
				ir.Edges{
					edge("reg", "f0"),
					{Target: ir.Handle{Node: "init", Param: "input"}},
				},
				false),
		)
	})

	Describe("String", func() {
		DescribeTable(
			"Rendering",
			func(node ir.Node, expected string) {
				Expect(node.String()).To(Equal(expected))
			},
			Entry("no inputs, outputs, or channels",
				ir.Node{Key: "n1", Type: "add"},
				"n1 (type: add)\n└── channels: (none)\n"),
			Entry("inputs without outputs",
				ir.Node{
					Key:    "n1",
					Type:   "add",
					Inputs: types.Params{{Name: "x", Type: types.I64()}},
				},
				"n1 (type: add)\n├── channels: (none)\n└── inputs: x (i64)\n"),
			Entry("inputs, outputs, and channels",
				ir.Node{
					Key:  "n1",
					Type: "add",
					Inputs: types.Params{
						{Name: "x", Type: types.I64()},
						{Name: "y", Type: types.I64()},
					},
					Outputs: types.Params{{Name: "output", Type: types.I64()}},
					Channels: types.Channels{
						Read:  map[uint32]string{1: "sensor"},
						Write: map[uint32]string{2: "valve"},
					},
				},
				"n1 (type: add)\n"+
					"├── channels: read [1: sensor], write [2: valve]\n"+
					"├── inputs: x (i64), y (i64)\n"+
					"└── outputs: output (i64)\n"),
		)
	})
})
