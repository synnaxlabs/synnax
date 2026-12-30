// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package stratifier_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/types"
)

var _ = Describe("Line order of the switches of a channel alias", func() {
	node := func(key string) ir.Member { return ir.Member{NodeKey: new(key)} }
	scope := func(key string, on []ir.Activation, members ...ir.Member) ir.Member {
		liveness := ir.LivenessAlways
		if len(on) > 0 {
			liveness = ir.LivenessGated
		}
		return ir.Member{Scope: &ir.Scope{
			Key:         key,
			Mode:        ir.ScopeModeParallel,
			Liveness:    liveness,
			Activations: on,
			Strata:      []ir.Members{members},
		}}
	}
	startedBy := func(key string) []ir.Activation {
		return []ir.Activation{{
			On:   ir.Handle{Node: key, Param: ir.DefaultOutputParam},
			Kind: ir.EdgeKindConditional,
		}}
	}
	edgeTo := func(src, tgt, param string) ir.Edge {
		e := edge(src, tgt)
		e.Target.Param = param
		return e
	}
	// order stratifies members beside alias, which holds a channel, and returns the
	// root.
	order := func(edges []ir.Edge, members ...ir.Member) ir.Scope {
		GinkgoHelper()
		prog := programOf(append([]ir.Member{node("alias")}, members...), edges)
		for i, n := range prog.Nodes {
			switch n.Key {
			case "on":
				prog.Nodes[i].Type = "on"
			case "alias":
				prog.Nodes[i].Type = "variable"
				prog.Nodes[i].Inputs = types.Params{{Name: ir.DefaultInputParam}}
				prog.Nodes[i].Outputs = types.Params{{
					Name: ir.DefaultOutputParam,
					Type: types.Chan(types.U8()),
				}}
			}
		}
		return run(prog)
	}

	It("Should keep a switch after a write above it", func() {
		root := order(
			[]ir.Edge{
				edge(
					"value",
					"write",
				),
				edge("alias", "write"),
				edgeTo("switch", "alias", "f1"),
			},
			node("value"), node("write"), node("switch"),
		)
		Expect(stratumOf(root, "write")).To(Equal(1))
		Expect(stratumOf(root, "switch")).To(Equal(1))
		Expect(root.Strata[1][0].Key()).To(Equal("write"))
	})

	It("Should put a moved switch in stratum zero of its own scope", func() {
		root := order(
			[]ir.Edge{
				edge(
					"value",
					"write",
				),
				edge("alias", "write"),
				edgeTo("switch", "alias", "f1"),
			},
			node("value"), node("write"), node("switch"),
		)
		wrapper := root.Strata[1][1].Scope
		Expect(wrapper).ToNot(BeNil())
		Expect(wrapper.Liveness).To(Equal(ir.LivenessAlways))
		Expect(wrapper.Label).To(BeEmpty())
		Expect(wrapper.Strata).To(Equal([]ir.Members{{node("switch")}}))
	})

	It("Should keep a switch above each write in stratum zero", func() {
		root := order(
			[]ir.Edge{
				edge(
					"value",
					"write",
				),
				edge("alias", "write"),
				edgeTo("switch", "alias", "f1"),
			},
			node("switch"), node("value"), node("write"),
		)
		Expect(root.Strata[0]).To(ContainElement(node("switch")))
	})

	It("Should keep a use below a switch that moved after it", func() {
		root := order(
			[]ir.Edge{
				edge("value", "write"),
				edge("alias", "write"),
				edgeTo("switch", "alias", "f1"),
				edge("alias", "call"),
			},
			node("value"), node("write"), node("switch"), node("call"),
		)
		Expect(stratumOf(root, "call")).To(Equal(1))
		Expect(root.Strata[1][2].Key()).To(Equal("call"))
		Expect(root.Strata[1][2].Scope).ToNot(BeNil())
	})

	It("Should keep two switches in line order", func() {
		root := order(
			[]ir.Edge{
				edge("value", "write"),
				edge("alias", "write"),
				edgeTo("first", "alias", "f1"),
				edgeTo("second", "alias", "f2"),
			},
			node("value"), node("write"), node("first"), node("second"),
		)
		Expect(root.Strata[1][1].Key()).To(Equal("first"))
		Expect(root.Strata[1][2].Key()).To(Equal("second"))
	})

	It("Should not move a switch after a node that reads the alias", func() {
		root := order(
			[]ir.Edge{
				edge(
					"source",
					"on",
				),
				edge("alias", "on"),
				edgeTo("switch", "alias", "f1"),
			},
			node("source"), node("on"), node("switch"),
		)
		Expect(stratumOf(root, "on")).To(Equal(1))
		Expect(stratumOf(root, "switch")).To(Equal(0))
	})

	It("Should not move the node of the initial value", func() {
		root := order(
			[]ir.Edge{
				edge("value", "write"), edge("alias", "write"),
				edge("initial", "alias"),
			},
			node("value"), node("write"), node("initial"),
		)
		Expect(stratumOf(root, "initial")).To(Equal(0))
	})

	It("Should keep a switch after a nested scope that writes above it", func() {
		root := order(
			[]ir.Edge{
				edge("source", "value"),
				edge("value", "write"),
				edge("alias", "write"),
				edgeTo("switch", "alias", "f1"),
			},
			node("source"), scope("body", nil, node("value"), node("write")),
			node("switch"),
		)
		Expect(stratumOf(root, "body")).To(Equal(1))
		Expect(stratumOf(root, "switch")).To(Equal(1))
		Expect(root.Strata[1][0].Key()).To(Equal("body"))
	})

	It("Should leave a scope out of line order when a line below starts it", func() {
		root := order(
			[]ir.Edge{
				edge("value", "write"),
				edge("alias", "write"),
				edgeTo("switch", "alias", "f1"),
				edge("alias", "call"),
			},
			scope("body", startedBy("call"), node("value"), node("write")),
			node("switch"), node("call"),
		)
		Expect(stratumOf(root, "switch")).To(Equal(0))
		Expect(stratumOf(root, "call")).To(Equal(0))
		Expect(stratumOf(root, "body")).To(Equal(1))
	})
})
