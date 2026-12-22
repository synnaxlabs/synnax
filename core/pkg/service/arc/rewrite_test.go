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
	"strconv"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/graph"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/stl"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	channelv1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("RewriteSource", func() {
	rw := channelv1.Rewriter{
		Renames: channelv1.PathRename(
			map[channelv1.Key]channelv1.TextChannel{
				1: {Name: "pt", DataType: telem.Float32T},
			},
			map[channelv1.Key]string{1: "plant.pt"},
		),
		Ambient: stl.NewSymbols(),
	}
	textSource := func(t text.Text) arc.Source {
		return arc.Source{Variant: arc.TextSource{Text: t}}
	}
	graphSource := func(bodies ...string) arc.Source {
		fns := make(ir.Functions, len(bodies))
		for i, body := range bodies {
			fns[i] = ir.Function{Key: "f" + strconv.Itoa(i), Body: ir.Body{Raw: body}}
		}
		return arc.Source{Variant: arc.GraphSource{Graph: graph.Graph{Functions: fns}}}
	}
	// textOf returns the text of src, or the body of its first graph function.
	textOf := func(src arc.Source) string {
		GinkgoHelper()
		switch v := src.Variant.(type) {
		case arc.TextSource:
			return v.Text.Materialize().Raw
		case arc.GraphSource:
			return v.Graph.Functions[0].Body.Raw
		}
		Fail("source is neither a text nor a graph")
		return ""
	}

	DescribeTable(
		"Should write the path of a channel in a folder in each text",
		func(ctx SpecContext, src arc.Source, expected string) {
			Expect(
				MustSucceed(arc.RewriteSource(ctx, rw, arc.TypeAutomation, &src, nil)),
			).To(BeTrue())
			Expect(textOf(src)).To(Equal(expected))
		},
		Entry(
			"a text",
			textSource(text.Text{Doc: text.Create("func f() f32 { return pt }")}),
			"func f() f32 { return plant.pt }",
		),
		Entry(
			"a text that has no document",
			textSource(text.Text{Raw: "func f() f32 { return pt }"}),
			"func f() f32 { return plant.pt }",
		),
		Entry(
			"a graph function body",
			graphSource("{ return pt }"),
			"{ return plant.pt }",
		),
	)

	It("Should rewrite the text of a module in the module form", func(
		ctx SpecContext,
	) {
		src := textSource(text.Text{Raw: "export func f() f32 { return pt }"})
		var forms []channelv1.Form
		Expect(MustSucceed(arc.RewriteSource(
			ctx,
			rw,
			arc.TypeModule,
			&src,
			func(s channelv1.Source, _ channelv1.Result) error {
				forms = append(forms, s.Form)
				return nil
			},
		))).To(BeTrue())
		Expect(textOf(src)).To(Equal("export func f() f32 { return plant.pt }"))
		Expect(forms).To(Equal([]channelv1.Form{channelv1.FormModule}))
	})

	It("Should call done with each text and what the rewrite made of it", func(
		ctx SpecContext,
	) {
		src := graphSource("{ return pt }", "{ return 1.0 }")
		done := map[string]string{}
		Expect(MustSucceed(arc.RewriteSource(
			ctx,
			rw,
			arc.TypeAutomation,
			&src,
			func(s channelv1.Source, res channelv1.Result) error {
				done[s.Function] = res.Text
				return nil
			},
		))).To(BeTrue())
		Expect(done).To(Equal(map[string]string{
			"f0": "{ return plant.pt }",
			"f1": "{ return 1.0 }",
		}))
	})

	It("Should report no change for a text that reads no channel in a folder", func(
		ctx SpecContext,
	) {
		src := textSource(text.Text{Doc: text.Create("func f() f32 { return 1.0 }")})
		Expect(
			MustSucceed(arc.RewriteSource(ctx, rw, arc.TypeAutomation, &src, nil)),
		).To(BeFalse())
		Expect(textOf(src)).To(Equal("func f() f32 { return 1.0 }"))
	})
})

var _ = Describe("Texts", func() {
	DescribeTable("Should return the text of a text source in the form of its type",
		func(t arc.Type, source text.Text, form channelv1.Form) {
			Expect(arc.Texts(t, arc.Source{
				Variant: arc.TextSource{Text: source},
			})).To(Equal([]channelv1.Source{{Text: "x := pt", Form: form}}))
		},
		Entry("an automation", arc.TypeAutomation, text.Text{Raw: "x := pt"},
			channelv1.FormProgram),
		Entry("an automation with a document", arc.TypeAutomation,
			text.Text{Doc: text.Create("x := pt")}, channelv1.FormProgram),
		Entry("a module", arc.TypeModule, text.Text{Raw: "x := pt"},
			channelv1.FormModule),
	)

	It("Should return the body of each graph function with what it can name", func() {
		inputs := types.Params{{Name: "a", Type: types.F64()}}
		outputs := types.Params{{Name: "output", Type: types.F64()}}
		fns := []channelv1.GraphFunction{{Key: "scale"}, {Key: "on", Bodiless: true}}
		Expect(arc.Texts(arc.TypeAutomation, arc.Source{
			Variant: arc.GraphSource{Graph: graph.Graph{Functions: ir.Functions{
				{
					Key:     "scale",
					Body:    ir.Body{Raw: "{ return a }"},
					Inputs:  inputs,
					Outputs: outputs,
				},
				{Key: "on"},
			}}},
		})).To(Equal([]channelv1.Source{
			{
				Text:      "{ return a }",
				Form:      channelv1.FormBody,
				Function:  "scale",
				Inputs:    inputs,
				Outputs:   outputs,
				Functions: fns,
			},
			{Form: channelv1.FormBody, Function: "on", Functions: fns, Index: 1},
		}))
	})

	It("Should return nothing for a source with no variant", func() {
		Expect(arc.Texts(arc.TypeAutomation, arc.Source{})).To(BeEmpty())
	})
})
