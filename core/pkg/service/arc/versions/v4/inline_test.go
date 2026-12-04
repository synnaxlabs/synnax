// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v4_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	graph "github.com/synnaxlabs/arc/graph/versions/v1"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/gorp"
	v4 "github.com/synnaxlabs/synnax/pkg/service/arc/versions/v4"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var _ = Describe("AddInline", func() {
	DescribeTable("Should put inline in front of an anonymous stage or sequence",
		func(old, want string) {
			Expect(v4.AddInline(old)).To(Equal(want))
			MustSucceed(parser.Parse(want))
		},
		Entry("a stage after =>",
			"trig => stage { 1 -> out }",
			"trig => inline stage { 1 -> out }"),
		Entry("a sequence after ->",
			"trig -> sequence { 1 -> out }",
			"trig -> inline sequence { 1 -> out }"),
		Entry("a stage that is a step of a sequence",
			"sequence main {\n    stage {\n        1 -> out\n    }\n}",
			"sequence main {\n    inline stage {\n        1 -> out\n    }\n}"),
		Entry("a sequence in a stage",
			"stage main {\n    sequence {\n        1 -> out\n    }\n}",
			"stage main {\n    inline sequence {\n        1 -> out\n    }\n}"),
		Entry("a stage at the top level",
			"stage {\n    sensor -> out\n}",
			"inline stage {\n    sensor -> out\n}"),
		Entry("a stage in a routing table entry",
			"flag -> select() -> { true: stage { 1 -> out } }",
			"flag -> select() -> { true: inline stage { 1 -> out } }"),
		Entry("a stage in an anonymous sequence",
			"trig => sequence { stage { 1 -> out } }",
			"trig => inline sequence { inline stage { 1 -> out } }"),
		Entry("a stage with no space before its brace",
			"trig => stage{ 1 -> out }",
			"trig => inline stage{ 1 -> out }"),
		Entry("a stage with a comment before its brace",
			"trig => stage /* armed */ { 1 -> out }",
			"trig => inline stage /* armed */ { 1 -> out }"),
	)

	DescribeTable(
		"Should leave the text as it is",
		func(src string) {
			Expect(v4.AddInline(src)).To(Equal(src))
		},
		Entry("a named stage and a named sequence",
			"sequence main {\n    stage press {\n        1 -> out\n    }\n}"),
		Entry("a stage that has inline", "trig => inline stage { 1 -> out }"),
		Entry("a name after inline", "stage main {\n    inline watch(500)\n}"),
		Entry("the words in a string", `"stage { sequence {" -> log`),
		Entry("the words in a comment", "// trig => stage { }\n1 -> out"),
		Entry("an export with no name", "export sequence { 1 -> out }"),
		Entry(
			"a stage with parameters and no name",
			"trig => stage(x f32) { 1 -> out }",
		),
		Entry("empty text", ""),
	)

	It("Should change nothing on a second run", func() {
		once := v4.AddInline(
			"trig => sequence { stage { 1 -> out } }\nstage { 2 -> out }",
		)
		Expect(v4.AddInline(once)).To(Equal(once))
	})

	It("Should rewrite text that does not parse", func() {
		Expect(v4.AddInline("trig => stage { 1 -> ")).
			To(Equal("trig => inline stage { 1 -> "))
	})

	It("Should keep a name with a dash whole when the config allows it", func() {
		cfg := parser.Config{AllowDashedNames: true}
		Expect(v4.AddInline("tank-pt > 1 => stage { 1 -> vent-cmd }", cfg)).
			To(Equal("tank-pt > 1 => inline stage { 1 -> vent-cmd }"))
	})

	It("Should keep text with characters of more than one byte", func() {
		Expect(v4.AddInline(`"°C ✓" -> log` + "\ntrig => stage { 1 -> out }")).
			To(Equal(`"°C ✓" -> log` + "\ntrig => inline stage { 1 -> out }"))
	})
})

const (
	anonymousText = "trig => stage { 1 -> out }"
	inlineText    = "trig => inline stage { 1 -> out }"
)

// textArc returns an automation that holds t as its text.
func textArc(t text.Text) v4.Arc {
	return v4.Arc{Variant: v4.AutomationArc{Base: v4.Base{
		Key:    uuid.New(),
		Name:   "arc",
		Source: v4.Source{Variant: v4.TextSource{Text: t}},
	}}}
}

var _ = Describe("InlineArc", func() {
	It("Should rewrite the raw text of an exported Arc", func() {
		got := textOf(v4.InlineArc(textArc(text.Text{Raw: anonymousText})).Base())
		Expect(got.Raw).To(Equal(inlineText))
		Expect(got.Doc.Inserts).To(BeEmpty())
	})

	It("Should rewrite the document of a stored Arc", func() {
		stored := text.Text{Doc: text.Create(anonymousText)}
		got := textOf(v4.InlineArc(textArc(stored)).Base())
		Expect(got.Raw).To(BeEmpty())
		Expect(got.Materialize().Raw).To(Equal(inlineText))
	})

	It("Should keep the document of a stored Arc that needs no change", func() {
		stored := text.Text{Doc: text.Create(inlineText)}
		got := textOf(v4.InlineArc(textArc(stored)).Base())
		Expect(got.Doc).To(Equal(stored.Doc))
	})

	It("Should rewrite the text of a module", func() {
		module := v4.Arc{Variant: v4.ModuleArc{Base: v4.Base{
			Key:  uuid.New(),
			Name: "module",
			Source: v4.Source{
				Variant: v4.TextSource{Text: text.Text{Raw: anonymousText}},
			},
		}}}
		Expect(textOf(v4.InlineArc(module).Base()).Raw).To(Equal(inlineText))
	})

	It("Should leave an Arc that holds a graph", func() {
		a := v4.Arc{Variant: v4.AutomationArc{Base: v4.Base{
			Key:    uuid.New(),
			Name:   "graph",
			Source: v4.Source{Variant: v4.GraphSource{Graph: graph.Graph{}}},
		}}}
		Expect(v4.InlineArc(a)).To(Equal(a))
	})

	It("Should lex with the config that it is given", func() {
		cfg := parser.Config{AllowDashedNames: true}
		a := textArc(text.Text{Raw: "tank-pt > 1 => stage { 1 -> vent-cmd }"})
		Expect(textOf(v4.InlineArc(a, cfg).Base()).Raw).
			To(Equal("tank-pt > 1 => inline stage { 1 -> vent-cmd }"))
	})
})

var _ = Describe("NewInlineMigration", func() {
	It("Should put inline on the anonymous bodies of each stored Arc", func(
		ctx SpecContext,
	) {
		db := DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		table := MustSucceed(gorp.OpenTable(ctx, gorp.TableConfig[v4.Key, v4.Arc]{
			DB: db,
		}))
		old := textArc(text.Text{Doc: text.Create(anonymousText)})
		current := textArc(text.Text{Doc: text.Create(inlineText)})
		Expect(table.NewCreate().Entry(&old).Exec(ctx, db)).To(Succeed())
		Expect(table.NewCreate().Entry(&current).Exec(ctx, db)).To(Succeed())
		Expect(table.Close()).To(Succeed())
		Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
			DB:         db,
			Namespace:  "Arc",
			Migrations: []gorp.Migration{v4.NewInlineMigration(parser.Config{})},
		})).To(Succeed())
		stored := func(key v4.Key) string {
			GinkgoHelper()
			var a v4.Arc
			Expect(gorp.NewRetrieve[v4.Key, v4.Arc]().
				Where(gorp.MatchKeys[v4.Key, v4.Arc](key)).
				Entry(&a).
				Exec(ctx, db)).To(Succeed())
			return textOf(a.Base()).Materialize().Raw
		}
		Expect(stored(old.Base().Key)).To(Equal(inlineText))
		Expect(stored(current.Base().Key)).To(Equal(inlineText))
	})
})
