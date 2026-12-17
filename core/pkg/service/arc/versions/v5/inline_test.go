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
	"github.com/synnaxlabs/alamos"
	graph "github.com/synnaxlabs/arc/graph/versions/v1"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/gorp"
	v5 "github.com/synnaxlabs/synnax/pkg/service/arc/versions/v5"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

// textOf returns the text of b, failing the spec when b is not text-mode.
func textOf(b v5.Base) text.Text {
	GinkgoHelper()
	src, ok := b.Source.Variant.(v5.TextSource)
	Expect(ok).To(BeTrue(), "expected a text source, got %T", b.Source.Variant)
	return src.Text
}

const (
	anonymousText = "trig => stage { 1 -> out }"
	inlineText    = "trig => inline stage { 1 -> out }"
)

// textArc returns an automation that holds t as its text.
func textArc(t text.Text) v5.Arc {
	return v5.Arc{Variant: v5.AutomationArc{Base: v5.Base{
		Key:    uuid.New(),
		Name:   "arc",
		Source: v5.Source{Variant: v5.TextSource{Text: t}},
	}}}
}

var _ = Describe("InlineArc", func() {
	It("Should rewrite the raw text of an exported Arc", func() {
		got := textOf(v5.InlineArc(textArc(text.Text{Raw: anonymousText})).Base())
		Expect(got.Raw).To(Equal(inlineText))
		Expect(got.Doc.Inserts).To(BeEmpty())
	})

	It("Should rewrite the document of a stored Arc", func() {
		stored := text.Text{Doc: text.Create(anonymousText)}
		got := textOf(v5.InlineArc(textArc(stored)).Base())
		Expect(got.Raw).To(BeEmpty())
		Expect(got.Materialize().Raw).To(Equal(inlineText))
	})

	It("Should keep the document of a stored Arc that needs no change", func() {
		stored := text.Text{Doc: text.Create(inlineText)}
		got := textOf(v5.InlineArc(textArc(stored)).Base())
		Expect(got.Doc).To(Equal(stored.Doc))
	})

	It("Should rewrite the text of a module", func() {
		module := v5.Arc{Variant: v5.ModuleArc{Base: v5.Base{
			Key:  uuid.New(),
			Name: "module",
			Source: v5.Source{
				Variant: v5.TextSource{Text: text.Text{Raw: anonymousText}},
			},
		}}}
		Expect(textOf(v5.InlineArc(module).Base()).Raw).To(Equal(inlineText))
	})

	It("Should leave an Arc that holds a graph", func() {
		a := v5.Arc{Variant: v5.AutomationArc{Base: v5.Base{
			Key:    uuid.New(),
			Name:   "graph",
			Source: v5.Source{Variant: v5.GraphSource{Graph: graph.Graph{}}},
		}}}
		Expect(v5.InlineArc(a)).To(Equal(a))
	})

	It("Should lex with the config that it is given", func() {
		cfg := parser.Config{AllowDashedNames: true}
		a := textArc(text.Text{Raw: "tank-pt > 1 => stage { 1 -> vent-cmd }"})
		Expect(textOf(v5.InlineArc(a, cfg).Base()).Raw).
			To(Equal("tank-pt > 1 => inline stage { 1 -> vent-cmd }"))
	})
})

var _ = Describe("NewInlineMigration", func() {
	It("Should put inline on the anonymous bodies of each stored Arc", func(
		ctx SpecContext,
	) {
		db := DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		table := MustSucceed(gorp.OpenTable(ctx, gorp.TableConfig[v5.Key, *v5.Arc]{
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
			Migrations: []gorp.Migration{v5.NewInlineMigration(parser.Config{})},
		})).To(Succeed())
		stored := func(key v5.Key) string {
			GinkgoHelper()
			var a v5.Arc
			Expect(gorp.BindValue(gorp.NewRetrieve[v5.Key, *v5.Arc]().
				Where(gorp.MatchKeys[v5.Key, *v5.Arc](key)), &a).
				Exec(ctx, db)).To(Succeed())
			return textOf(a.Base()).Materialize().Raw
		}
		Expect(stored(old.Base().Key)).To(Equal(inlineText))
		Expect(stored(current.Base().Key)).To(Equal(inlineText))
	})

	It("Should log a warning for each changed Arc that does not parse", func(
		ctx SpecContext,
	) {
		db := DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		table := MustSucceed(gorp.OpenTable(ctx, gorp.TableConfig[v5.Key, *v5.Arc]{
			DB: db,
		}))
		broken := textArc(text.Text{Doc: text.Create("trig => stage { 1 -> out")})
		valid := textArc(text.Text{Doc: text.Create(anonymousText)})
		unchanged := textArc(text.Text{Doc: text.Create("trig => inline stage {")})
		for _, a := range []v5.Arc{broken, valid, unchanged} {
			Expect(table.NewCreate().Entry(&a).Exec(ctx, db)).To(Succeed())
		}
		Expect(table.Close()).To(Succeed())
		core, logs := observer.New(zapcore.WarnLevel)
		logger := MustSucceed(alamos.NewLogger(alamos.LoggerConfig{
			ZapLogger: zap.New(core),
		}))
		Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
			Instrumentation: alamos.New("arc", alamos.WithLogger(logger)),
			DB:              db,
			Namespace:       "Arc",
			Migrations:      []gorp.Migration{v5.NewInlineMigration(parser.Config{})},
		})).To(Succeed())
		entries := logs.FilterMessage("added inline to an Arc that does not parse").
			All()
		Expect(entries).To(HaveLen(1))
		Expect(entries[0].ContextMap()["arc"]).To(Equal(broken.Base().Key.String()))
	})
})
