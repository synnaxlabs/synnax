// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package graph_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/graph"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/symbol"
	. "github.com/synnaxlabs/arc/symbol/testutil"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/diagnostics"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

const (
	checkStartKey = 1
	checkFrameKey = 8
)

func bytesCheckRoot() *symbol.Symbol {
	return NewGraphRoot(
		nil,
		symbol.Symbol{
			Name: "start_cmd",
			Kind: symbol.KindChannel,
			Type: types.Chan(types.U8()),
			ID:   checkStartKey,
		},
		symbol.Symbol{
			Name: "frame",
			Kind: symbol.KindChannel,
			Type: types.Chan(types.FromTelem(telem.BytesT)),
			ID:   checkFrameKey,
		},
	)
}

// triggered analyzes a graph where an on node of start_cmd triggers sink at param.
func triggered(
	ctx SpecContext,
	sink msgpack.EncodedJSON,
	param string,
) (ir.IR, *diagnostics.Diagnostics) {
	GinkgoHelper()
	g := graph.Graph{
		Nodes: graph.Nodes{{Key: "start"}, {Key: "sink"}},
		Inputs: map[string]msgpack.EncodedJSON{
			"start": {"type": "on", "channel": checkStartKey},
			"sink":  sink,
		},
		Edges: graph.Edges{{
			Key:    "e",
			Source: ir.Handle{Node: "start", Param: ir.DefaultOutputParam},
			Target: ir.Handle{Node: "sink", Param: param},
		}},
	}
	return graph.Analyze(ctx, MustSucceed(graph.Parse(g)), bytesCheckRoot())
}

func nodeWrites(program ir.IR, node string, key uint32) bool {
	for _, n := range program.Nodes {
		if n.Key != node {
			continue
		}
		for k := range n.Channels.Write {
			if k == key {
				return true
			}
		}
	}
	return false
}

var _ = Describe("Bytes channel check", func() {
	DescribeTable("Should compile set_authority on a bytes channel and write it",
		func(ctx SpecContext, nodeType string) {
			program, diag := triggered(ctx, msgpack.EncodedJSON{
				"type":    nodeType,
				"value":   255,
				"channel": checkFrameKey,
			}, ir.DefaultOutputParam)
			Expect(diag.Errors()).To(BeEmpty(), diag.String())
			Expect(nodeWrites(program, "sink", checkFrameKey)).To(BeTrue())
		},
		Entry("through the control module", "control.set_authority"),
		Entry("through the deprecated bare name", "set_authority"),
	)

	DescribeTable("Should report one E5016 that names the channel",
		func(ctx SpecContext, g func() graph.Graph) {
			_, diag := graph.Analyze(
				ctx,
				MustSucceed(graph.Parse(g())),
				bytesCheckRoot(),
			)
			errs := diag.Errors()
			Expect(errs).To(HaveLen(1), diag.String())
			Expect(string(errs[0].Code)).To(Equal("E5016"))
			Expect(errs[0].Message).To(ContainSubstring("'frame'"))
		},
		Entry("for an on node", func() graph.Graph {
			return graph.Graph{
				Nodes: graph.Nodes{{Key: "read"}},
				Inputs: map[string]msgpack.EncodedJSON{
					"read": {"type": "on", "channel": checkFrameKey},
				},
			}
		}),
		Entry("for a write node", func() graph.Graph {
			return graph.Graph{
				Nodes: graph.Nodes{{Key: "write"}},
				Inputs: map[string]msgpack.EncodedJSON{
					"write": {"type": "write", "channel": checkFrameKey},
				},
			}
		}),
	)
})
