// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package arc_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/graph"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/x/encoding/msgpack"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("NodeInputs", func() {
	It("Should return each node input that holds a channel, in order", func() {
		src := arc.Source{Variant: arc.GraphSource{Graph: graph.Graph{
			Nodes: graph.Nodes{{Key: "a"}, {Key: "b"}, {Key: "c"}, {Key: "d"}},
			Inputs: map[string]msgpack.EncodedJSON{
				"a": {"type": "on", "channel": float64(12)},
				"b": {"type": "write", "channel": float64(13)},
				"c": {"type": "on", "channel": float64(0)},
				"d": {"type": "constant", "value": float64(14)},
			},
		}}}
		Expect(svc.NodeInputs(src)).To(Equal([]arc.NodeInput{
			{Node: "a", Type: "on", Param: "channel", Channel: 12},
			{Node: "b", Type: "write", Param: "channel", Channel: 13, Writes: true},
		}))
	})

	It("Should return none for a text source", func() {
		Expect(svc.NodeInputs(arc.Source{Variant: arc.TextSource{
			Text: newText("a -> b"),
		}})).To(BeEmpty())
	})
})

var _ = Describe("AutoStarts", func() {
	DescribeTable("Should name the task of an Arc only when it starts by itself",
		func(ctx SpecContext, starts bool, want []string) {
			tx := DeferClose(db.OpenTx())
			a := newAutomation(arc.Base{
				Name:   "starter",
				Source: arc.Source{Variant: arc.TextSource{Text: newText("a -> b")}},
			})
			w := svc.NewWriter(tx)
			Expect(w.Create(ctx, &a)).To(Succeed())
			Expect(svc.AutoStarts(ctx, tx, a.Base().Key)).To(BeEmpty())
			MustSucceed(w.UpdateTask(ctx, a.Base().Key, arc.TaskUpdate{
				Rack:      new(testRack.Key),
				AutoStart: &starts,
			}))
			Expect(svc.AutoStarts(ctx, tx, a.Base().Key)).To(Equal(want))
		},
		Entry("when it does", true, []string{"starter"}),
		Entry("when it does not", false, nil),
	)
})
