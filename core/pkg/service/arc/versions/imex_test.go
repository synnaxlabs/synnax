// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package versions_test

import (
	"encoding/json/v2"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	graph "github.com/synnaxlabs/arc/graph/versions/v1"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/synnax/pkg/service/arc/versions"
	channel "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v3"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	. "github.com/synnaxlabs/synnax/pkg/service/imex/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("DecodeImExEnvelope", func() {
	decode := func(ctx SpecContext, path string) versions.Arc {
		GinkgoHelper()
		return MustSucceed(
			versions.DecodeImExEnvelope(ctx, LoadEnvelope(path)),
		)
	}

	inputs := func(a versions.Base, node string) map[string]any {
		GinkgoHelper()
		var out map[string]any
		Expect(graphOf(a).Inputs[node].Unmarshal(&out)).To(Succeed())
		return out
	}

	It("Should decode a server-exported envelope", func(ctx SpecContext) {
		a := decode(ctx, "testdata/import_v3.json").Base()
		Expect(a.Source.Mode()).To(Equal(versions.ModeGraph))
		Expect(graphOf(a).Nodes).To(HaveLen(1))
		Expect(graphOf(a).Nodes[0].Key).To(Equal("n1"))
		Expect(
			graphOf(a).Edges[0].Source,
		).To(Equal(ir.Handle{Node: "n1", Param: "out"}))
		Expect(graphOf(a).Edges[0].Kind).To(Equal(ir.EdgeKindContinuous))
		Expect(inputs(a, "n1")).To(HaveKeyWithValue("type", "constant"))
	})

	It("Should decode the versionless Console export", func(ctx SpecContext) {
		a := decode(ctx, "testdata/import_typed_console.json").Base()
		Expect(a.Source.Mode()).To(Equal(versions.ModeGraph))
		Expect(graphOf(a).Nodes).To(HaveLen(2))
		Expect(graphOf(a).Nodes[0].Key).To(Equal("n9"))
		Expect(graphOf(a).Functions).To(HaveLen(1))
		Expect(
			graphOf(a).Edges[0].Source,
		).To(Equal(ir.Handle{Node: "n9", Param: "out"}))
		// The Console wrote keyless edges; the graph lift mints one.
		Expect(graphOf(a).Edges[0].Key).ToNot(BeEmpty())
		Expect(inputs(a, "n9")).To(HaveKeyWithValue("keyOrName", "kept"))
	})

	// Consoles 0.46 through 0.53 stamped "0.0.0" on the Arc itself, so an export of a
	// closed Arc carries a version header over the typed server payload.
	It("Should decode a version-stamped Console export", func(ctx SpecContext) {
		a := decode(ctx, "testdata/import_typed_console_stamped.json").Base()
		Expect(a.Source.Mode()).To(Equal(versions.ModeGraph))
		Expect(graphOf(a).Nodes).To(HaveLen(2))
		Expect(graphOf(a).Nodes[0].Key).To(Equal("n1"))
		Expect(
			graphOf(a).Edges[0].Source,
		).To(Equal(ir.Handle{Node: "n1", Param: "out"}))
		Expect(graphOf(a).Edges[0].Target).To(Equal(ir.Handle{Node: "n2", Param: "in"}))
		// The payload had no kind field, and every edge it wrote was continuous.
		Expect(graphOf(a).Edges[0].Kind).To(Equal(ir.EdgeKindContinuous))
		Expect(inputs(a, "n1")).To(SatisfyAll(
			HaveKeyWithValue("type", "constant"),
			HaveKeyWithValue("keyOrName", "sensor_1"),
		))
	})

	It("Should keep node configs on an edgeless version-stamped export", func(
		ctx SpecContext,
	) {
		a := decode(ctx, "testdata/import_typed_console_stamped_edgeless.json").Base()
		Expect(graphOf(a).Nodes).To(HaveLen(1))
		Expect(graphOf(a).Edges).To(BeEmpty())
		Expect(inputs(a, "n1")).To(SatisfyAll(
			HaveKeyWithValue("type", "constant"),
			HaveKeyWithValue("keyOrName", "sensor_1"),
		))
	})

	It(
		"Should lift a v0 Console state, nesting edges and renaming set_status",
		func(ctx SpecContext) {
			a := decode(ctx, "testdata/import_v0_state.json").Base()
			Expect(a.Source.Mode()).To(Equal(versions.ModeGraph))
			Expect(graphOf(a).Nodes).To(HaveLen(2))
			Expect(graphOf(a).Edges[0].Source).
				To(Equal(ir.Handle{Node: "n1", Param: "out"}))
			Expect(graphOf(a).Edges[0].Target).
				To(Equal(ir.Handle{Node: "n2", Param: "in"}))
			Expect(inputs(a, "n1")).To(SatisfyAll(
				HaveKeyWithValue("type", "status.set"),
				HaveKeyWithValue("key_or_name", "st1"),
				HaveKeyWithValue("variant", "warning"),
				HaveKeyWithValue("message", "hi"),
			))
		},
	)

	It("Should lift a v2 Console state without rewriting props", func(
		ctx SpecContext,
	) {
		a := decode(ctx, "testdata/import_v2_state.json").Base()
		Expect(a.Source.Mode()).To(Equal(versions.ModeGraph))
		Expect(
			graphOf(a).Edges[0].Source,
		).To(Equal(ir.Handle{Node: "n1", Param: "out"}))
		Expect(inputs(a, "n1")).To(SatisfyAll(
			HaveKeyWithValue("type", "status.set"),
			HaveKeyWithValue("key_or_name", "st2"),
		))
	})

	// The fixtures below are Arcs a shipped Console exported.
	It("Should lift a graph-mode Console export", func(ctx SpecContext) {
		a := decode(ctx, "testdata/import_console_v0_graph.json").Base()
		Expect(a.Source.Mode()).To(Equal(versions.ModeGraph))
		Expect(graphOf(a).Nodes).To(HaveLen(2))
		Expect(graphOf(a).Nodes[0].Key).To(Equal("Etvr8fqkCw7"))
		Expect(graphOf(a).Nodes[0].Position.X).To(Equal(467.0))
		Expect(graphOf(a).Inputs).To(HaveLen(2))
	})

	It("Should lift a text-mode Console export with no source yet", func(
		ctx SpecContext,
	) {
		a := decode(ctx, "testdata/import_console_v0_text.json").Base()
		Expect(a.Source.Mode()).To(Equal(versions.ModeText))
		Expect(textOf(a).Materialize().Raw).To(BeEmpty())
	})

	It("Should rewrite the text of a Console export written before the swap", func(
		ctx SpecContext,
	) {
		a := decode(ctx, "testdata/import_console_v0_text_source.json").Base()
		Expect(a.Source.Mode()).To(Equal(versions.ModeText))
		Expect(
			textOf(a).Materialize().Raw,
		).To(Equal("sensor -> scale(factor=2.0) -> out"))
	})

	It("Should rewrite the text of a v3 export", func(ctx SpecContext) {
		a := decode(ctx, "testdata/import_v3_text.json").Base()
		Expect(a.Source.Mode()).To(Equal(versions.ModeText))
		Expect(
			textOf(a).Materialize().Raw,
		).To(Equal("sensor -> scale(factor=2.0) -> out"))
		Expect(textOf(a).Raw).To(BeEmpty())
	})

	// The writer seeds the document of a current export, so decode carries the raw
	// source alone.
	It("Should decode a v4 export as written", func(ctx SpecContext) {
		a := decode(ctx, "testdata/import_v4.json").Base()
		Expect(a.Source.Mode()).To(Equal(versions.ModeText))
		Expect(textOf(a).Raw).To(Equal("sensor -> scale(factor=2.0) -> out"))
		Expect(textOf(a).Doc.Inserts).To(BeEmpty())
	})

	It("Should decode a v4 export that holds the calculations of its program", func(
		ctx SpecContext,
	) {
		a := decode(ctx, "testdata/import_v4_calculations.json")
		Expect(a.Type()).To(Equal(versions.TypeAutomation))
		Expect(textOf(a.Base()).Raw).To(Equal("sensor -> scale(factor=2.0) -> out"))
	})

	It("Should make the parens of a v4 export touch", func(ctx SpecContext) {
		a := decode(ctx, "testdata/import_v4_paren_gap.json").Base()
		Expect(textOf(a).Raw).To(Equal("half(sensor) -> out"))
	})

	It("Should declare a variable for a top-level stage of a v4 export", func(
		ctx SpecContext,
	) {
		a := decode(ctx, "testdata/import_v4_bare_stage.json").Base()
		Expect(textOf(a).Raw).
			To(Equal("hold := stage {\n    1 -> out\n}\ntrig => hold"))
	})

	It("Should move a late variable of a v4 export to the top of its stage", func(
		ctx SpecContext,
	) {
		a := decode(ctx, "testdata/import_v4_late_declaration.json").Base()
		Expect(textOf(a).Raw).
			To(Equal("hold := stage {\n    limit := 5\n    1 -> out\n}\ntrig => hold"))
	})

	It("Should put each step of a v4 export on its own line", func(ctx SpecContext) {
		a := decode(ctx, "testdata/import_v4_shared_line.json").Base()
		Expect(textOf(a).Raw).
			To(Equal("hold := stage {\n    1 -> a\n    (f() -\n    1) -> b\n}"))
	})

	It("Should keep the lines of a v5 export", func(ctx SpecContext) {
		a := decode(ctx, "testdata/import_v5_lines.json").Base()
		Expect(textOf(a).Raw).To(Equal("hold := stage {\n    f()\n    -1 -> b\n}"))
	})

	It("Should leave a stage of an imported module in a v4 export", func(
		ctx SpecContext,
	) {
		a := decode(ctx, "testdata/import_v4_module_member.json").Base()
		Expect(textOf(a).Raw).To(Equal("import lib\n\ntrig => lib.fill"))
	})

	It("Should keep the declared name with a dash of an import whole", func(
		ctx SpecContext,
	) {
		env := LoadEnvelope("testdata/import_v4_dashed.json")
		a := MustSucceed(versions.DecodeImExEnvelope(ctx, env)).Base()
		Expect(textOf(a).Raw).To(Equal("fill-sequence := stage { 1 -> vent-cmd }"))
	})

	It("Should lift the Console state that added graph selection", func(
		ctx SpecContext,
	) {
		a := decode(ctx, "testdata/import_v1_state.json").Base()
		Expect(a.Source.Mode()).To(Equal(versions.ModeGraph))
		Expect(graphOf(a).Nodes).To(HaveLen(2))
		Expect(graphOf(a).Nodes[0].Key).To(Equal("nA"))
		Expect(graphOf(a).Edges).To(HaveLen(1))
		Expect(graphOf(a).Inputs).To(HaveLen(2))
	})

	DescribeTable(
		"Should default an Arc with no mode to graph",
		func(ctx SpecContext, path string) {
			Expect(decode(ctx, path).Base().Source.Mode()).To(Equal(versions.ModeGraph))
		},
		Entry("Console state", "testdata/import_v1_state_modeless.json"),
		Entry("exported Arc", "testdata/import_v3_modeless.json"),
	)

	It("Should take the type from the header", func(ctx SpecContext) {
		Expect(decode(ctx, "testdata/import_v4_module.json").Type()).
			To(Equal(versions.TypeModule))
	})

	DescribeTable(
		"Should default the type of an export whose header names none",
		func(ctx SpecContext, path string) {
			Expect(decode(ctx, path).Type()).To(Equal(versions.TypeAutomation))
		},
		Entry("v3", "testdata/import_v3.json"),
		Entry("v4 before the type", "testdata/import_v4.json"),
	)

	Describe("Units", func() {
		// envelope returns the envelope of a file whose units are the JSON list units.
		envelope := func(units string) imex.Envelope {
			GinkgoHelper()
			var env imex.Envelope
			Expect(json.Unmarshal([]byte(`{
				"version": 5, "type": "arc-automation", "name": "a",
				"source": {"mode": "text", "text": {"raw": "p > 50psi -> out"}},
				"units": `+units+`
			}`), &env)).To(Succeed())
			return env
		}

		It("Should return each unit that the file names", func(ctx SpecContext) {
			env := envelope(
				`[{"channel": 7, "unit": "psi"}, {"channel": 8, "unit": ""}]`,
			)
			Expect(versions.DecodeUnits(env)).To(Equal([]channel.FileUnit{
				{Channel: 7, Unit: "psi"}, {Channel: 8},
			}))
			a := MustSucceed(versions.DecodeImExEnvelope(ctx, env))
			Expect(a.Base().Units).To(BeEmpty())
		})

		It("Should return none for a file from an older version", func() {
			Expect(versions.DecodeUnits(LoadEnvelope("testdata/import_v0_state.json"))).
				To(BeEmpty())
			Expect(versions.DecodeUnits(LoadEnvelope("testdata/import_v4.json"))).
				To(BeEmpty())
		})

		It("Should refuse units of another shape", func() {
			Expect(versions.DecodeUnits(envelope(`{"psi": 7}`))).Error().
				To(MatchError(ContainSubstring("units")))
		})
	})

	It("Should drop the key on the wire", func(ctx SpecContext) {
		Expect(decode(ctx, "testdata/import_v3.json").Base().Key).To(Equal(uuid.Nil()))
	})

	It("Should take the name from the envelope header", func(ctx SpecContext) {
		env := LoadEnvelope("testdata/import_v0_state.json")
		env.Name = "Renamed"
		Expect(
			MustSucceed(
				versions.DecodeImExEnvelope(ctx, env),
			).Base().
				Name,
		).
			To(Equal("Renamed"))
	})

	It("Should reject a version newer than Latest", func(ctx SpecContext) {
		Expect(versions.DecodeImExEnvelope(
			ctx, LoadEnvelope("testdata/import_bad_version.json"),
		)).Error().To(SatisfyAll(
			MatchError(ContainSubstring(`this Core supports "arc" up to version`)),
			MatchError(ContainSubstring("the file has version 99")),
		))
	})

	DescribeTable("Should reject a body carrying no Arc structure",
		func(ctx SpecContext, path string) {
			Expect(versions.DecodeImExEnvelope(
				ctx, LoadEnvelope(path),
			)).Error().To(MatchError(ContainSubstring(
				`file is not an Arc: no "graph" field`,
			)))
		},
		Entry("version-stamped state", "testdata/import_unrecognized.json"),
		// The versionless arm decodes into a struct, so an unrecognized body would
		// otherwise lift to a blank Arc instead of failing.
		Entry("versionless export", "testdata/import_unrecognized_versionless.json"),
	)
})

var _ = DescribeTable("DefinitionOf", func(fileType, want string) {
	Expect(versions.DefinitionOf(fileType)).To(Equal(want))
},
	Entry("an automation", "arc-automation", "arc.Arc.automation"),
	Entry("a module", "arc-module", "arc.Arc.module"),
	Entry("a header that no export writes", "arc", ""),
)

var _ = Describe("RewriteText", func() {
	automation := func(src versions.Source) versions.Arc {
		return versions.Arc{Variant: versions.AutomationArc{Base: versions.Base{
			Name: "interlock", Source: src,
		}}}
	}

	It("Should give a text the form of the current language", func() {
		src := versions.TextSource{Text: text.Text{
			Raw: "stage hold() {\n    1 -> out\n    limit := abs (5)\n}",
		}}
		got := versions.RewriteText(automation(versions.Source{Variant: src})).Base()
		Expect(got.Source.Variant).To(HaveField(
			"Text.Raw", "stage hold() {\n    limit := abs(5)\n    1 -> out\n}",
		))
	})

	It("Should give each function body of a graph that form", func() {
		src := versions.GraphSource{Graph: graph.Graph{Functions: ir.Functions{{
			Key: "size", Body: ir.Body{Raw: "{ x := abs (2) }"},
		}}}}
		got := versions.RewriteText(automation(versions.Source{Variant: src})).Base()
		Expect(got.Source.Variant).To(HaveField(
			"Graph.Functions", ConsistOf(HaveField("Body.Raw", "{ x := abs(2) }")),
		))
	})
})
