// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v5_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	graph "github.com/synnaxlabs/arc/graph/versions/v1"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/gorp"
	v5 "github.com/synnaxlabs/synnax/pkg/service/arc/versions/v5"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

// textOf returns the text of b, failing the spec when b is not text-mode.
func textOf(b v5.Base) text.Text {
	GinkgoHelper()
	src, ok := b.Source.Variant.(v5.TextSource)
	Expect(ok).To(BeTrue(), "expected a text source, got %T", b.Source.Variant)
	return src.Text
}

// textArc returns an automation that holds t as its text.
func textArc(t text.Text) v5.Arc {
	return v5.Arc{Variant: v5.AutomationArc{Base: v5.Base{
		Key:    uuid.New(),
		Name:   "arc",
		Source: v5.Source{Variant: v5.TextSource{Text: t}},
	}}}
}

const (
	gapText   = "func greet (text str) str {\n    return text\n}"
	touchText = "func greet(text str) str {\n    return text\n}"
)

// graphArc returns an automation that holds a graph with one function body.
func graphArc(body string) v5.Arc {
	g := graph.Graph{Functions: ir.Functions{{Key: "f", Body: ir.Body{Raw: body}}}}
	return v5.Arc{Variant: v5.AutomationArc{Base: v5.Base{
		Key:    uuid.New(),
		Name:   "graph",
		Source: v5.Source{Variant: v5.GraphSource{Graph: g}},
	}}}
}

// bodyOf returns the body of the one function of the graph of a.
func bodyOf(a v5.Arc) string {
	GinkgoHelper()
	src, ok := a.Base().Source.Variant.(v5.GraphSource)
	Expect(ok).To(BeTrue(), "expected a graph source, got %T", a.Base().Source.Variant)
	return src.Graph.Functions[0].Body.Raw
}

var _ = Describe("TouchArc", func() {
	It("Should rewrite the raw text of an exported Arc", func() {
		got := textOf(v5.TouchArc(textArc(text.Text{Raw: gapText})).Base())
		Expect(got.Raw).To(Equal(touchText))
		Expect(got.Doc.Inserts).To(BeEmpty())
	})

	It("Should rewrite the document of a stored Arc", func() {
		stored := text.Text{Doc: text.Create(gapText)}
		got := textOf(v5.TouchArc(textArc(stored)).Base())
		Expect(got.Raw).To(BeEmpty())
		Expect(got.Materialize().Raw).To(Equal(touchText))
	})

	It("Should keep the document of a stored Arc that needs no change", func() {
		stored := text.Text{Doc: text.Create(touchText)}
		got := textOf(v5.TouchArc(textArc(stored)).Base())
		Expect(got.Doc).To(Equal(stored.Doc))
	})

	It("Should rewrite each function body of a graph and keep the given Arc", func() {
		old := graphArc("return twice (x)")
		Expect(bodyOf(v5.TouchArc(old))).To(Equal("return twice(x)"))
		Expect(bodyOf(old)).To(Equal("return twice (x)"))
	})

	It("Should lex with the config that it is given", func() {
		cfg := parser.Config{AllowDashedNames: true}
		a := textArc(text.Text{Raw: "half (tank-pt) -> out"})
		Expect(textOf(v5.TouchArc(a, cfg).Base()).Raw).To(Equal("half(tank-pt) -> out"))
	})
})

var _ = Describe("NewParenMigration", func() {
	It("Should make the parens of each stored Arc touch", func(ctx SpecContext) {
		db := DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		table := MustSucceed(gorp.OpenTable(ctx, gorp.TableConfig[v5.Key, *v5.Arc]{
			DB: db,
		}))
		old := textArc(text.Text{Doc: text.Create(gapText)})
		drawn := graphArc("return twice (x)")
		Expect(table.NewCreate().Entry(&old).Exec(ctx, db)).To(Succeed())
		Expect(table.NewCreate().Entry(&drawn).Exec(ctx, db)).To(Succeed())
		Expect(table.Close()).To(Succeed())
		Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
			DB:         db,
			Namespace:  "Arc",
			Migrations: []gorp.Migration{v5.NewParenMigration(parser.Config{})},
		})).To(Succeed())
		stored := func(key v5.Key) v5.Arc {
			GinkgoHelper()
			var a v5.Arc
			Expect(gorp.BindValue(
				gorp.NewRetrieve[v5.Key, *v5.Arc]().
					Where(gorp.MatchKeys[v5.Key, *v5.Arc](key)),
				&a,
			).Exec(ctx, db)).To(Succeed())
			return a
		}
		Expect(textOf(stored(old.Base().Key).Base()).Materialize().Raw).
			To(Equal(touchText))
		Expect(bodyOf(stored(drawn.Base().Key))).To(Equal("return twice(x)"))
	})
})
