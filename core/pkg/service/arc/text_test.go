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
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/gorp"
	. "github.com/synnaxlabs/synnax/pkg/service/actions/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/channel/resolver"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/crdt"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Text holder", func() {
	create := func(ctx SpecContext, a arc.Arc) arc.Key {
		GinkgoHelper()
		key := createScoped(ctx, &a)
		return key
	}
	named := func(raw string) arc.Arc {
		b := textArc(raw)
		b.Name = "text_" + uuid.New().String()[:8]
		return newAutomation(b)
	}
	createText := func(ctx SpecContext, raw string) arc.Key {
		GinkgoHelper()
		return create(ctx, named(raw))
	}
	createGraph := func(ctx SpecContext) arc.Key {
		GinkgoHelper()
		return create(ctx, newAutomation(arc.Base{
			Name:   "graph_" + uuid.New().String()[:8],
			Source: arc.Source{Variant: arc.GraphSource{}},
		}))
	}
	written := func(ctx SpecContext, since uint64) ([]arc.Key, uint64) {
		GinkgoHelper()
		return MustSucceed2(svc.TextWritten(ctx, db, since))
	}
	writtenSince := func(ctx SpecContext, since uint64) []arc.Key {
		GinkgoHelper()
		keys, _ := written(ctx, since)
		return keys
	}
	stamp := func(ctx SpecContext) uint64 {
		GinkgoHelper()
		_, now := written(ctx, 0)
		return now
	}
	raw := func(ctx SpecContext, key arc.Key) string {
		GinkgoHelper()
		var a arc.Arc
		Expect(svc.NewRetrieve().
			Where(arc.MatchKeys(key)).
			Entry(&a).
			Exec(ctx, db)).To(Succeed())
		return textOf(a.Base()).Materialize().Raw
	}
	insert := func(ctx SpecContext, key arc.Key, at int, s string) {
		GinkgoHelper()
		client := crdt.New(2)
		var a arc.Arc
		Expect(svc.NewRetrieve().
			Where(arc.MatchKeys(key)).
			Entry(&a).
			Exec(ctx, db)).To(Succeed())
		doc := textOf(a.Base()).Doc
		client.Load(doc.Inserts, doc.Deletes)
		inserts := client.Insert(at, s)
		acts := make([]arc.Action, len(inserts))
		for i, op := range inserts {
			acts[i] = arc.NewInsertCharAction(arc.InsertCharPayload{
				ID:     op.ID,
				Origin: op.Origin,
				Side:   op.Side,
				Char:   op.Char,
			})
		}
		Expect(dispatch(ctx, key, "client", acts)).To(Succeed())
	}

	Describe("TextWritten", func() {
		It("Should list every text-mode Arc for a zero stamp, and no graph Arc", func(
			ctx SpecContext,
		) {
			t := createText(ctx, "x := 1")
			g := createGraph(ctx)
			keys, now := written(ctx, 0)
			Expect(keys).To(ContainElement(t))
			Expect(keys).ToNot(ContainElement(g))
			Expect(now).ToNot(BeZero())
		})

		It("Should list a text-mode Arc after its create", func(ctx SpecContext) {
			since := stamp(ctx)
			t := createText(ctx, "x := 1")
			keys, now := written(ctx, since)
			Expect(keys).To(Equal([]arc.Key{t}))
			Expect(now).To(BeNumerically(">", since))
		})

		It("Should list a text-mode Arc after a character edit", func(ctx SpecContext) {
			t := createText(ctx, "x := 1")
			since := stamp(ctx)
			insert(ctx, t, 0, " ")
			Expect(writtenSince(ctx, since)).To(Equal([]arc.Key{t}))
		})

		It("Should list a text-mode Arc after its delete", func(ctx SpecContext) {
			a := named("x := 1")
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Create(ctx, &a)
			})).To(Succeed())
			since := stamp(ctx)
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Delete(ctx, a.Base().Key)
			})).To(Succeed())
			Expect(writtenSince(ctx, since)).To(Equal([]arc.Key{a.Base().Key}))
		})

		It("Should list nothing after a name edit or a graph create", func(
			ctx SpecContext,
		) {
			t := createText(ctx, "x := 1")
			since := stamp(ctx)
			Expect(dispatch(ctx, t, "client", []arc.Action{
				arc.NewSetAction(
					arc.SetPayload{Path: []string{"name"}, Value: "named"},
				),
			})).To(Succeed())
			createGraph(ctx)
			Expect(writtenSince(ctx, since)).To(BeEmpty())
		})

		It("Should list an Arc that the transaction has written so far", func(
			ctx SpecContext,
		) {
			since := stamp(ctx)
			a := named("x := 1")
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				if err := svc.NewWriter(tx).Create(ctx, &a); err != nil {
					return err
				}
				keys, _ := MustSucceed2(svc.TextWritten(ctx, tx, since))
				Expect(keys).To(ContainElement(a.Base().Key))
				return nil
			})).To(Succeed())
			DeferCleanup(func(ctx SpecContext) {
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).Delete(ctx, a.Base().Key)
				})).To(Succeed())
			})
		})

		It("Should move the stamp before the write lock releases", func(
			ctx SpecContext,
		) {
			t := createText(ctx, "x := 1")
			since := stamp(ctx)
			client := crdt.New(2)
			var a arc.Arc
			Expect(svc.NewRetrieve().
				Where(arc.MatchKeys(t)).
				Entry(&a).
				Exec(ctx, db)).To(Succeed())
			doc := textOf(a.Base()).Doc
			client.Load(doc.Inserts, doc.Deletes)
			op := client.Insert(0, " ")[0]
			var seen []arc.Key
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				if err := svc.NewWriter(tx).Apply(
					ctx,
					t,
					arc.NewInsertCharAction(arc.InsertCharPayload{
						ID:     op.ID,
						Origin: op.Origin,
						Side:   op.Side,
						Char:   op.Char,
					}),
				); err != nil {
					return err
				}
				// The DB holds no writes of the transaction, so only the stamp lists
				// it.
				gorp.BeforeCommit(tx, func(ctx context.Context) error {
					keys, _, err := svc.TextWritten(ctx, db, since)
					seen = keys
					return err
				})
				return nil
			})).To(Succeed())
			Expect(seen).To(Equal([]arc.Key{t}))
		})
	})

	Describe("KeptChannels", func() {
		It("Should return the channels that the Arc reads and writes", func(
			ctx SpecContext,
		) {
			k := uuid.New()
			Expect(gorp.WrapWriter[arc.Key, *arc.Arc](db).Set(ctx, &arc.Arc{
				Variant: arc.AutomationArc{Base: arc.Base{
					Key:    k,
					Name:   "kept",
					Source: arc.Source{Variant: arc.TextSource{}},
					Reads:  []channel.Key{1, 2},
					Writes: []channel.Key{3},
				}},
			})).To(Succeed())
			Expect(svc.KeptChannels(ctx, db, k)).To(Equal([]channel.Key{1, 2, 3}))
		})

		It("Should fail for an Arc that does not exist", func(ctx SpecContext) {
			Expect(svc.KeptChannels(ctx, db, uuid.New())).Error().
				To(MatchError(query.ErrNotFound))
		})
	})

	Describe("ReadText", func() {
		It("Should return the text of a text-mode Arc", func(ctx SpecContext) {
			t := createText(ctx, "x := 1")
			got, ok := MustSucceed2(svc.ReadText(ctx, db, t))
			Expect(ok).To(BeTrue())
			Expect(got.Source).To(Equal("x := 1"))
		})

		It("Should hold no text for a graph-mode Arc", func(ctx SpecContext) {
			got, ok := MustSucceed2(svc.ReadText(ctx, db, createGraph(ctx)))
			Expect(got).To(BeZero())
			Expect(ok).To(BeFalse())
		})

		It("Should hold no text for an Arc that does not exist", func(ctx SpecContext) {
			_, ok := MustSucceed2(svc.ReadText(ctx, db, uuid.New()))
			Expect(ok).To(BeFalse())
		})
	})

	Describe("AnalyzeText", func() {
		It("Should give the scope of a position, where a local variable binds", func(
			ctx SpecContext,
		) {
			src := "func f() f64 {\n    pt := 1.0\n    return pt\n}"
			t := createText(ctx, src)
			scopeAt, parsed := MustSucceed2(
				svc.AnalyzeText(ctx, db, &resolver.Lookups{}, t, src),
			)
			Expect(parsed).To(BeTrue())
			sym := MustSucceed(scopeAt(3, 11).Resolve(ctx, "pt"))
			Expect(sym.Kind).ToNot(Equal(symbol.KindChannel))
		})

		It("Should give the scope of a position in text with two statements on a line",
			func(ctx SpecContext) {
				src := "func f() f64 {\n    pt := 1.0 x := 2.0\n    return pt\n}"
				t := createText(ctx, "func f() {}")
				scopeAt, parsed := MustSucceed2(
					svc.AnalyzeText(ctx, db, &resolver.Lookups{}, t, src),
				)
				Expect(parsed).To(BeTrue())
				sym := MustSucceed(scopeAt(3, 11).Resolve(ctx, "pt"))
				Expect(sym.Kind).ToNot(Equal(symbol.KindChannel))
			})

		It("Should bind channels at the root, and record each lookup, for text "+
			"that does not parse", func(ctx SpecContext) {
			ch := channel.Channel{
				Name:     channeltestutil.UniqueChannelName(),
				DataType: telem.Float32T,
				Virtual:  true,
			}
			channeltestutil.Create(ctx, db, channelSvc, &ch)
			src := "func f( {"
			t := createText(ctx, src)
			lookups := &resolver.Lookups{}
			scopeAt, parsed := MustSucceed2(svc.AnalyzeText(ctx, db, lookups, t, src))
			Expect(parsed).To(BeFalse())
			sym := MustSucceed(scopeAt(1, 0).Resolve(ctx, ch.Name))
			Expect(sym.Kind).To(Equal(symbol.KindChannel))
			Expect(lookups.Unchanged(ctx, db)).To(BeTrue())
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).
					Rename(ctx, ch.Key(), channeltestutil.UniqueChannelName(), false)
			})).To(Succeed())
			Expect(lookups.Unchanged(ctx, db)).To(BeFalse())
		})

		It(
			"Should bind a quoted path to the channel in its folder, for text that does "+
				"not parse",
			func(
				ctx SpecContext,
			) {
				ch := channel.Channel{
					Name:     channeltestutil.UniqueChannelName(),
					DataType: telem.Float32T,
					Virtual:  true,
				}
				channeltestutil.Create(ctx, db, channelSvc, &ch)
				t := createText(ctx, "func f() f32 {\n    return "+ch.Name+"\n}")
				folder := group.Group{
					Name:  "rig " + channeltestutil.UniqueChannelName(),
					Scope: resource.TypeChannel,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					if err := groupSvc.NewWriter(tx).Create(ctx, &folder); err != nil {
						return err
					}
					return channelSvc.NewWriter(tx).SetGroup(ctx, &folder.Key, ch.Key())
				})).To(Succeed())
				scopeAt, parsed := MustSucceed2(
					svc.AnalyzeText(ctx, db, &resolver.Lookups{}, t, "func f( {"),
				)
				Expect(parsed).To(BeFalse())
				path := folder.Name + "." + ch.Name
				Expect(MustSucceed(scopeAt(1, 0).Resolve(ctx, path)).ID).
					To(Equal(int(ch.Key())))
			},
		)

		It("Should return query.ErrNotFound for an Arc that does not exist", func(
			ctx SpecContext,
		) {
			Expect(svc.AnalyzeText(ctx, db, &resolver.Lookups{}, uuid.New(), "")).
				Error().To(MatchError(query.ErrNotFound))
		})
	})

	Describe("EditText", func() {
		edit := func(ctx SpecContext, key arc.Key, edits ...text.Edit) error {
			return db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).EditText(ctx, key, edits)
			})
		}

		It("Should write the edited text through character actions that every "+
			"editor applies", func(ctx SpecContext) {
			src := "return pt + stand.pt"
			t := createText(ctx, src)
			rec := &Recorder[arc.Key, arc.Action]{}
			DeferCleanup(svc.OnAction(rec.Record))
			edits := []text.Edit{
				{Start: 7, End: 9, Text: "tc"},
				{Start: 12, End: 20, Text: "rig.tc"},
			}
			Expect(edit(ctx, t, edits...)).To(Succeed())
			Expect(raw(ctx, t)).To(Equal(text.Rewrite(src, edits)))
			batches := rec.Snapshot()
			Expect(batches).To(HaveLen(1))
			Expect(batches[0].Key).To(Equal(t))
			Expect(batches[0].DispatchKey).To(BeEmpty())
			Expect(batches[0].Actions).To(HaveEach(HaveField(
				"Type",
				BeElementOf(arc.ActionTypeInsertChar, arc.ActionTypeDeleteChar),
			)))
		})

		It("Should keep an insert that an editor made elsewhere against the old text",
			func(ctx SpecContext) {
				src := "return pt"
				t := createText(ctx, src)
				client := crdt.New(2)
				var a arc.Arc
				Expect(svc.NewRetrieve().
					Where(arc.MatchKeys(t)).
					Entry(&a).
					Exec(ctx, db)).To(Succeed())
				doc := textOf(a.Base()).Doc
				client.Load(doc.Inserts, doc.Deletes)
				pending := client.Insert(0, "x := 1\n")
				Expect(edit(ctx, t, text.Edit{Start: 7, End: 9, Text: "tc"})).
					To(Succeed())
				acts := make([]arc.Action, len(pending))
				for i, op := range pending {
					acts[i] = arc.NewInsertCharAction(arc.InsertCharPayload{
						ID:     op.ID,
						Origin: op.Origin,
						Side:   op.Side,
						Char:   op.Char,
					})
				}
				Expect(dispatch(ctx, t, "client", acts)).To(Succeed())
				Expect(raw(ctx, t)).To(Equal("x := 1\nreturn tc"))
			},
		)

		It("Should refuse a graph-mode Arc", func(ctx SpecContext) {
			g := createGraph(ctx)
			Expect(edit(ctx, g, text.Edit{Start: 0, End: 0, Text: "x"})).
				To(MatchError(validate.ErrValidation))
		})
	})
})
