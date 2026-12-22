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
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/arc/graph"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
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
			{Node: "b", Type: "write", Param: "channel", Channel: 13},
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

var _ = Describe("WaitsFor", func() {
	DescribeTable("Should return the reads of an Arc, and whether it waits",
		func(ctx SpecContext, src string, waits bool, names ...string) {
			keys := make(map[string]channel.Key)
			for _, name := range []string{"wf_on", "wf_other", "wf_out"} {
				keys[name] = newChannel(ctx, name).Key()
			}
			createChannels(ctx, []channel.Channel{{
				Name:     "wf_flag",
				DataType: telem.Uint8T,
				Virtual:  true,
			}})
			tx := DeferClose(db.OpenTx())
			a := newAutomation(arc.Base{
				Name:   "waiter",
				Source: arc.Source{Variant: arc.TextSource{Text: newText(src)}},
			})
			Expect(svc.NewWriter(tx).Create(ctx, &a)).To(Succeed())
			reads, got := MustSucceed2(svc.WaitsFor(
				ctx,
				tx,
				a.Base().Key,
				set.New(keys["wf_on"]),
			))
			Expect(got).To(Equal(waits))
			Expect(reads).To(ConsistOf(lo.Map(names, func(n string, _ int) any {
				return keys[n]
			})...))
		},
		Entry("on the channel", "wf_on -> wf_out", true, "wf_on"),
		Entry("on another channel", "wf_other -> wf_out", false, "wf_other"),
		Entry("on both, in two parts",
			"wf_on -> wf_out\nwf_other -> wf_out", false, "wf_on", "wf_other"),
		Entry("on both, in one expression",
			"wf_on + wf_other -> wf_out", false, "wf_on", "wf_other"),
		Entry("with a part that starts by itself",
			"wf_on -> wf_out\n1.0 -> wf_out", false, "wf_on"),
		Entry("with a variable that only a part that waits uses",
			"limit := 5.0\nwf_on > limit -> gate()\nfunc gate(open bool) {\n\t"+
				"wf_out = f64(open)\n}", true, "wf_on"),
		Entry("with a stage that the channel starts",
			"stage main() {\n1.0 -> wf_out\n}\nwf_on > 1 => main()", true, "wf_on"),
		Entry("with a stage that another channel starts",
			"stage main() {\n1.0 -> wf_out\n}\nwf_on -> wf_out\nwf_other > 1 => main()",
			false, "wf_on", "wf_other"),
		Entry("with a sequence that sets a variable, then writes",
			"x := 1.0\nsequence {\nx = 5.0\n1.0 -> wf_out\n}\nwf_on > x -> wf_flag",
			false, "wf_on"),
		Entry("with a sequence that sets a variable, then waits for the channel",
			"x := 1.0\nsequence {\nx = 5.0\nwf_on > 0\n1.0 -> wf_out\n}",
			true, "wf_on"),
		Entry("with a function that writes a channel and sets a variable",
			"x := 1.0\nfunc set() f64 {\n\twf_out = 1.0\n\treturn 1.0\n}\n"+
				"set() -> x\nwf_on > x -> wf_flag",
			false, "wf_on"),
		Entry("when it does not compile", "wf_on -> -> wf_out", false),
	)

	It("Should return false for a module", func(ctx SpecContext) {
		tx := DeferClose(db.OpenTx())
		m := newModule(arc.Base{
			Name: "wf_module",
			Source: arc.Source{Variant: arc.TextSource{
				Text: newText("func one() f64 {\n\treturn 1.0\n}"),
			}},
		})
		Expect(svc.NewWriter(tx).Create(ctx, &m)).To(Succeed())
		reads, waits := MustSucceed2(
			svc.WaitsFor(ctx, tx, m.Base().Key, set.New[channel.Key]()),
		)
		Expect(reads).To(BeEmpty())
		Expect(waits).To(BeFalse())
	})

	It("Should return ErrNotFound for a key with no Arc", func(ctx SpecContext) {
		Expect(svc.WaitsFor(ctx, db, uuid.New(), set.New[channel.Key]())).Error().
			To(MatchError(query.ErrNotFound))
	})
})
