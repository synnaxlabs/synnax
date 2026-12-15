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
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/gorp"
	v5 "github.com/synnaxlabs/synnax/pkg/service/arc/versions/v5"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

const (
	bareText     = "stage hold {\n    1 -> out\n}\ntrig => hold"
	calledText   = "stage hold() {\n    1 -> out\n}\ntrig => hold()"
	importedText = "import lib\n\ntrig => lib.fill"
	constantText = "import math\n\nx -> math.nan -> y"
)

var _ = Describe("BodyParensArc", func() {
	It("Should rewrite the raw text of an exported Arc", func() {
		got := textOf(v5.BodyParensArc(textArc(text.Text{Raw: bareText})).Base())
		Expect(got.Raw).To(Equal(calledText))
		Expect(got.Doc.Inserts).To(BeEmpty())
	})

	It("Should rewrite the document of a stored Arc", func() {
		stored := text.Text{Doc: text.Create(bareText)}
		got := textOf(v5.BodyParensArc(textArc(stored)).Base())
		Expect(got.Raw).To(BeEmpty())
		Expect(got.Materialize().Raw).To(Equal(calledText))
	})

	It("Should keep the document of a stored Arc that needs no change", func() {
		stored := text.Text{Doc: text.Create(calledText)}
		got := textOf(v5.BodyParensArc(textArc(stored)).Base())
		Expect(got.Doc).To(Equal(stored.Doc))
	})

	It("Should leave a stage or sequence of an imported module", func() {
		got := textOf(v5.BodyParensArc(textArc(text.Text{Raw: importedText})).Base())
		Expect(got.Raw).To(Equal(importedText))
	})

	It("Should leave an Arc that holds a graph", func() {
		a := v5.Arc{Variant: v5.AutomationArc{Base: v5.Base{
			Key:    uuid.New(),
			Name:   "graph",
			Source: v5.Source{Variant: v5.GraphSource{Graph: graph.Graph{}}},
		}}}
		Expect(v5.BodyParensArc(a)).To(Equal(a))
	})

	It("Should lex with the config that it is given", func() {
		cfg := parser.Config{AllowDashedNames: true}
		a := textArc(text.Text{Raw: "stage vent-hold {\n    1 -> vent-cmd\n}"})
		Expect(textOf(v5.BodyParensArc(a, cfg).Base()).Raw).
			To(Equal("stage vent-hold() {\n    1 -> vent-cmd\n}"))
	})
})

var _ = Describe("ModuleBodyParensArc", func() {
	It("Should rewrite a stage or sequence of an imported module", func() {
		a := textArc(text.Text{Raw: importedText})
		got := textOf(v5.ModuleBodyParensArc(a).Base())
		Expect(got.Raw).To(Equal("import lib\n\ntrig => lib.fill()"))
	})

	It("Should leave a constant of an imported module", func() {
		a := textArc(text.Text{Raw: constantText})
		Expect(textOf(v5.ModuleBodyParensArc(a).Base()).Raw).To(Equal(constantText))
	})

	It("Should leave a stage or sequence that the text declares", func() {
		a := textArc(text.Text{Raw: bareText})
		Expect(textOf(v5.ModuleBodyParensArc(a).Base()).Raw).To(Equal(bareText))
	})

	It("Should lex with the config that it is given", func() {
		cfg := parser.Config{AllowDashedNames: true}
		a := textArc(text.Text{Raw: "import lib\n\ntank-pt > 1 => lib.vent-hold"})
		Expect(textOf(v5.ModuleBodyParensArc(a, cfg).Base()).Raw).
			To(Equal("import lib\n\ntank-pt > 1 => lib.vent-hold()"))
	})
})

var _ = Describe("NewBodyParensMigration", func() {
	It("Should put parentheses on the stages and sequences of each stored Arc", func(
		ctx SpecContext,
	) {
		db := DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		table := MustSucceed(gorp.OpenTable(ctx, gorp.TableConfig[v5.Key, v5.Arc]{
			DB: db,
		}))
		old := textArc(text.Text{Doc: text.Create(bareText)})
		current := textArc(text.Text{Doc: text.Create(calledText)})
		imported := textArc(text.Text{Doc: text.Create(importedText)})
		constant := textArc(text.Text{Doc: text.Create(constantText)})
		for _, a := range []v5.Arc{old, current, imported, constant} {
			Expect(table.NewCreate().Entry(&a).Exec(ctx, db)).To(Succeed())
		}
		Expect(table.Close()).To(Succeed())
		Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
			DB:         db,
			Namespace:  "Arc",
			Migrations: []gorp.Migration{v5.NewBodyParensMigration(parser.Config{})},
		})).To(Succeed())
		stored := func(key v5.Key) string {
			GinkgoHelper()
			var a v5.Arc
			Expect(gorp.NewRetrieve[v5.Key, v5.Arc]().
				Where(gorp.MatchKeys[v5.Key, v5.Arc](key)).
				Entry(&a).
				Exec(ctx, db)).To(Succeed())
			return textOf(a.Base()).Materialize().Raw
		}
		Expect(stored(old.Base().Key)).To(Equal(calledText))
		Expect(stored(current.Base().Key)).To(Equal(calledText))
		Expect(
			stored(imported.Base().Key),
		).To(Equal("import lib\n\ntrig => lib.fill()"))
		Expect(stored(constant.Base().Key)).To(Equal(constantText))
	})
})
