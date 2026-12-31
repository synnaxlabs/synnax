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
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	v1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	resource "github.com/synnaxlabs/synnax/pkg/service/resource/versions/v0"
	"github.com/synnaxlabs/x/diagnostics"
	"github.com/synnaxlabs/x/kv"
	"github.com/synnaxlabs/x/set"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	"go.lsp.dev/protocol"
)

var _ = Describe("Text sites", func() {
	var (
		calc = resource.ID{Type: resource.TypeChannel, Key: "1048578"}
		// beside is kept because another reference of its text is captured.
		beside = v1.Reference{
			Name:    "pt",
			NewName: "pt_2",
			Line:    1,
			Column:  7,
			Bound:   true,
			Kept:    true,
		}
		captured = v1.Reference{
			Name:     "pt",
			NewName:  "pt_2",
			Line:     2,
			Column:   0,
			Bound:    true,
			Captured: true,
			Kept:     true,
		}
		earlier = v1.TextSite{
			Holder:        calc,
			Name:          "pt",
			NewName:       "pt_2",
			Line:          1,
			Column:        7,
			BesideCapture: true,
		}
		later = v1.TextSite{
			Holder:   calc,
			Function: "f",
			Name:     "pt",
			NewName:  "pt_2",
			Line:     2,
			Column:   0,
			Captured: true,
		}
	)
	// stage stages refs as references of calc in the graph function named function.
	stage := func(
		ctx context.Context,
		tx kv.ReadWriter,
		function string,
		refs ...v1.Reference,
	) {
		GinkgoHelper()
		Expect(v1.StageKept(ctx, tx, calc, function, v1.Result{References: refs})).
			To(Succeed())
	}

	DescribeTable("Should report each reading of a name with a dash",
		func(dash v1.Dash, message, description string) {
			got, detail := v1.TextSite{
				Holder:   resource.ID{Type: resource.TypeArc, Key: "a"},
				Function: "f",
				Name:     "pt-01",
				NewName:  "pt-01",
				Line:     2,
				Column:   4,
				Dash:     dash,
			}.Report("fill")
			Expect(got).To(Equal(message))
			Expect(detail).To(HavePrefix(`The text of function "f" of Arc "fill" `))
			Expect(detail).To(ContainSubstring("first at line 2, column 5."))
			Expect(detail).To(ContainSubstring(description))
		},
		Entry("a channel", v1.DashName,
			"Read a name with a dash as a channel",
			"If you meant to subtract, write pt - 01 there."),
		Entry("a subtraction", v1.DashMinus,
			"Read a name with a dash as a subtraction",
			"To use the channel, write 'pt-01' there"),
		Entry("a name that the graph holds", v1.DashGraph,
			"Kept a name with a dash in text",
			"Rename it in the graph without the dash"),
	)

	DescribeTable("Should report a line that was only a value",
		func(unused v1.Unused, message, description string) {
			site := v1.TextSite{Holder: calc, Line: 2, Column: 4, Unused: unused}
			got, detail := site.Report("doubled")
			Expect(got).To(Equal(message))
			Expect(detail).To(HavePrefix("The text of calculated channel \"doubled\" " +
				"had a line that is only a value, at line 2, column 5, which Arc no " +
				"longer accepts. "))
			Expect(detail).To(ContainSubstring(description))
		},
		Entry("that does the same", v1.UnusedKept,
			"Changed a line that is only a value", "so the text does the same."),
		Entry("that runs at other times", v1.UnusedSampled,
			"Changed when a line of a stage runs",
			"It now runs when a channel that it reads gets new samples."),
	)

	It("Should report a line that Arc now rejects", func() {
		res := v1.Result{Rejected: &diagnostics.Diagnostic{
			Message: "two statements on one line",
			Range:   protocol.Range{Start: protocol.Position{Line: 1, Character: 4}},
		}}
		sites := res.TextSites(calc, "")
		Expect(sites).To(Equal([]v1.TextSite{{
			Holder:   calc,
			Line:     2,
			Column:   4,
			Rejected: "two statements on one line",
		}}))
		message, description := sites[0].Report("doubled")
		Expect(message).To(Equal("Kept a line that Arc no longer accepts"))
		Expect(description).To(Equal(`The text of calculated channel "doubled" does ` +
			"not compile: two statements on one line, at line 2, column 5. The " +
			"upgrade found no text that does the same, so it kept the line. Edit " +
			"the line."))
	})

	It("Should return a site for each line that was only a value", func() {
		res := v1.Result{Unused: []v1.UnusedLine{
			{Unused: v1.UnusedKept, Line: 2, Column: 4},
		}}
		Expect(res.TextSites(calc, "f")).To(Equal([]v1.TextSite{{
			Holder:   calc,
			Function: "f",
			Line:     2,
			Column:   4,
			Unused:   v1.UnusedKept,
		}}))
	})

	It("Should return a site for each reference that is kept or has a dash", func() {
		dashed := v1.Reference{
			Name: "pt-01", NewName: "pt-01", Line: 4, Column: 2, Dash: v1.DashName,
		}
		rewritten := v1.Reference{Name: "pt", NewName: "pt_2", Line: 3, Bound: true}
		res := v1.Result{References: []v1.Reference{rewritten, captured, dashed}}
		Expect(res.TextSites(calc, "f")).To(Equal([]v1.TextSite{later, {
			Holder:   calc,
			Function: "f",
			Name:     "pt-01",
			NewName:  "pt-01",
			Line:     4,
			Column:   2,
			Dash:     v1.DashName,
		}}))
	})

	It("Should return no site when each reference was rewritten", func() {
		rewritten := v1.Reference{Name: "pt", NewName: "pt_2", Line: 3, Bound: true}
		Expect(v1.Result{References: []v1.Reference{rewritten}}.TextSites(calc, "")).
			To(BeEmpty())
	})

	It("Should return each staged site in key order", func(ctx SpecContext) {
		store := DeferClose(memkv.New())
		stage(ctx, store, "f", captured)
		stage(ctx, store, "", beside)
		Expect(v1.StagedTextSites(store)).To(Equal([]v1.TextSite{earlier, later}))
	})

	It("Should stage only the kept references of a text", func(ctx SpecContext) {
		store := DeferClose(memkv.New())
		rewritten := v1.Reference{Name: "pt", NewName: "pt_2", Line: 3, Bound: true}
		stage(ctx, store, "", rewritten, beside)
		Expect(v1.StagedTextSites(store)).To(Equal([]v1.TextSite{earlier}))
	})

	It("Should read no staged site as a staged rename", func(ctx SpecContext) {
		store := DeferClose(memkv.New())
		stage(ctx, store, "", beside)
		Expect(v1.StagedRenames(store)).To(BeEmpty())
	})

	It("Should return the names that the sites leave on a renamed channel", func(
		ctx SpecContext,
	) {
		store := DeferClose(memkv.New())
		stage(ctx, store, "", beside)
		stage(ctx, store, "f", captured, v1.Reference{
			Name:    "pt-01",
			NewName: "pt-01",
			Line:    3,
			Bound:   true,
			Kept:    true,
		})
		Expect(v1.StagedOldNames(store)).
			To(Equal(map[resource.ID]set.Set[string]{calc: set.New("pt")}))
	})

	It("Should delete each staged site", func(ctx SpecContext) {
		store := DeferClose(memkv.New())
		stage(ctx, store, "", beside)
		stage(ctx, store, "f", captured)
		Expect(v1.ClearTextSites(ctx, store)).To(Succeed())
		Expect(v1.StagedTextSites(store)).To(BeEmpty())
	})

	It("Should fail on a staged site whose value does not decode", func(
		ctx SpecContext,
	) {
		store := DeferClose(memkv.New())
		Expect(store.Set(ctx, []byte("sy_v63_staged_text_site/x"), []byte("{"))).
			To(Succeed())
		Expect(v1.StagedTextSites(store)).Error().
			To(MatchError(ContainSubstring(`staged text site "x"`)))
	})
})
