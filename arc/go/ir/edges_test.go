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
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Edges", func() {
	var (
		aToAdd, bToAdd, addToOut ir.Edge
		edges                    ir.Edges
	)

	BeforeEach(func() {
		aToAdd = ir.Edge{
			Source: ir.Handle{Node: "input_a", Param: ir.DefaultOutputParam},
			Target: ir.Handle{Node: "add", Param: ir.LHSInputParam},
			Kind:   ir.EdgeKindContinuous,
		}
		bToAdd = ir.Edge{
			Source: ir.Handle{Node: "input_b", Param: ir.DefaultOutputParam},
			Target: ir.Handle{Node: "add", Param: ir.RHSInputParam},
			Kind:   ir.EdgeKindContinuous,
		}
		addToOut = ir.Edge{
			Source: ir.Handle{Node: "add", Param: ir.DefaultOutputParam},
			Target: ir.Handle{Node: "out", Param: ir.DefaultInputParam},
			Kind:   ir.EdgeKindConditional,
		}
		edges = ir.Edges{aToAdd, bToAdd, addToOut}
	})

	Describe("FindByTarget", func() {
		It("Should find the edge with the given target handle", func() {
			edge := MustBeOK(edges.FindByTarget(bToAdd.Target))
			Expect(edge).To(Equal(bToAdd))
		})

		It("Should return false for a non-existent target", func() {
			_, found := edges.FindByTarget(ir.Handle{Node: "missing", Param: "x"})
			Expect(found).To(BeFalse())
		})
	})

	Describe("GetInputs", func() {
		It("Should return all edges targeting the given node", func() {
			Expect(edges.GetInputs("add")).To(ConsistOf(aToAdd, bToAdd))
		})

		It("Should return no edges for a node without inputs", func() {
			Expect(edges.GetInputs("input_a")).To(BeEmpty())
		})
	})
})
