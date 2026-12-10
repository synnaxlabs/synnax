// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package channel_test

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Expression holder", func() {
	var (
		db  *gorp.DB
		svc *channel.Service
	)
	BeforeEach(func(ctx SpecContext) {
		node := testutil.NewNode(ctx)
		db = node.DB
		svc = openService(ctx, node)
	})
	createData := func(ctx SpecContext) channel.Channel {
		GinkgoHelper()
		idx := channel.Channel{
			Name:     UniqueChannelName(),
			DataType: telem.TimestampT,
			IsIndex:  true,
		}
		data := channel.Channel{Name: UniqueChannelName(), DataType: telem.Float32T}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			w := svc.NewWriter(tx)
			if err := w.Create(ctx, &idx); err != nil {
				return err
			}
			data.LocalIndex = idx.LocalKey
			return w.Create(ctx, &data)
		})).To(Succeed())
		return data
	}
	createCalculated := func(ctx SpecContext, expression string) channel.Channel {
		GinkgoHelper()
		calc := channel.Channel{Name: UniqueChannelName(), Expression: expression}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &calc)
		})).To(Succeed())
		return calc
	}
	retrieve := func(ctx SpecContext, k channel.Key) channel.Channel {
		GinkgoHelper()
		var c channel.Channel
		Expect(svc.NewRetrieve().
			Where(channel.MatchKeys(k)).
			Entry(&c).
			Exec(ctx, db)).To(Succeed())
		return c
	}
	written := func(ctx SpecContext, since uint64) channel.Keys {
		GinkgoHelper()
		keys, _ := MustSucceed2(svc.ExpressionsWritten(ctx, db, since))
		return keys
	}
	stamp := func(ctx SpecContext) uint64 {
		GinkgoHelper()
		_, now := MustSucceed2(svc.ExpressionsWritten(ctx, db, 0))
		return now
	}

	Describe("ExpressionsWritten", func() {
		It("Should list every calculated channel for a zero stamp, and no other", func(
			ctx SpecContext,
		) {
			data := createData(ctx)
			calc := createCalculated(ctx, "return "+data.Name)
			keys := written(ctx, 0)
			Expect(keys).To(ContainElement(calc.Key()))
			Expect(keys).ToNot(ContainElement(data.Key()))
		})

		It("Should list a calculated channel after its create", func(ctx SpecContext) {
			data := createData(ctx)
			since := stamp(ctx)
			calc := createCalculated(ctx, "return "+data.Name)
			Expect(written(ctx, since)).To(Equal(channel.Keys{calc.Key()}))
		})

		It("Should list a calculated channel after an edit of its expression", func(
			ctx SpecContext,
		) {
			data := createData(ctx)
			calc := createCalculated(ctx, "return "+data.Name)
			since := stamp(ctx)
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := svc.NewWriter(tx).Apply(ctx, calc.Key(),
					channel.NewSetAction(channel.SetPayload{
						Path:  []string{"expression"},
						Value: "return " + data.Name + " * 2",
					}),
				)
				return err
			})).To(Succeed())
			Expect(written(ctx, since)).To(Equal(channel.Keys{calc.Key()}))
		})

		It("Should list a calculated channel after its delete", func(ctx SpecContext) {
			data := createData(ctx)
			calc := createCalculated(ctx, "return "+data.Name)
			since := stamp(ctx)
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Delete(ctx, calc.Key(), false)
			})).To(Succeed())
			Expect(written(ctx, since)).To(Equal(channel.Keys{calc.Key()}))
		})

		It("Should list nothing after a rename or a create of a plain channel", func(
			ctx SpecContext,
		) {
			data := createData(ctx)
			calc := createCalculated(ctx, "return "+data.Name)
			since := stamp(ctx)
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).
					Rename(ctx, calc.Key(), UniqueChannelName(), false)
			})).To(Succeed())
			createData(ctx)
			Expect(written(ctx, since)).To(BeEmpty())
		})

		It("Should list a calculated channel that the transaction has written so far",
			func(ctx SpecContext) {
				data := createData(ctx)
				since := stamp(ctx)
				calc := channel.Channel{
					Name:       UniqueChannelName(),
					Expression: "return " + data.Name,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					if err := svc.NewWriter(tx).Create(ctx, &calc); err != nil {
						return err
					}
					keys, _ := MustSucceed2(svc.ExpressionsWritten(ctx, tx, since))
					Expect(keys).To(ContainElement(calc.Key()))
					return nil
				})).To(Succeed())
			},
		)

		It("Should move the stamp before the write lock releases", func(
			ctx SpecContext,
		) {
			data := createData(ctx)
			since := stamp(ctx)
			var seen channel.Keys
			calc := channel.Channel{
				Name:       UniqueChannelName(),
				Expression: "return " + data.Name,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				if err := svc.NewWriter(tx).Create(ctx, &calc); err != nil {
					return err
				}
				// The DB holds no writes of the transaction, so only the stamp lists
				// it.
				gorp.BeforeCommit(tx, func(ctx context.Context) error {
					keys, _, err := svc.ExpressionsWritten(ctx, db, since)
					seen = keys
					return err
				})
				return nil
			})).To(Succeed())
			Expect(seen).To(Equal(channel.Keys{calc.Key()}))
		})
	})

	Describe("ReadExpression", func() {
		It("Should return the expression of a calculated channel", func(
			ctx SpecContext,
		) {
			data := createData(ctx)
			calc := createCalculated(ctx, "return "+data.Name)
			got, ok := MustSucceed2(svc.ReadExpression(ctx, db, calc.Key()))
			Expect(ok).To(BeTrue())
			Expect(got).To(Equal("return " + data.Name))
		})

		It("Should hold no expression for a channel that is not calculated", func(
			ctx SpecContext,
		) {
			got, ok := MustSucceed2(svc.ReadExpression(ctx, db, createData(ctx).Key()))
			Expect(got).To(BeEmpty())
			Expect(ok).To(BeFalse())
		})

		It("Should hold no expression for a channel that does not exist", func(
			ctx SpecContext,
		) {
			_, ok := MustSucceed2(svc.ReadExpression(ctx, db, channel.Key(1<<30)))
			Expect(ok).To(BeFalse())
		})
	})

	Describe("AnalyzeExpression", func() {
		It("Should give the scope of a position, where a local variable binds", func(
			ctx SpecContext,
		) {
			src := "pt := 1.0\nreturn pt"
			scopeAt, parsed := MustSucceed2(
				svc.AnalyzeExpression(ctx, db, &channel.Lookups{}, src),
			)
			Expect(parsed).To(BeTrue())
			sym := MustSucceed(scopeAt(2, 7).Resolve(ctx, "pt"))
			Expect(sym.Kind).ToNot(Equal(symbol.KindChannel))
		})

		It("Should bind a channel on the first line", func(ctx SpecContext) {
			data := createData(ctx)
			src := "return " + data.Name
			scopeAt, parsed := MustSucceed2(
				svc.AnalyzeExpression(ctx, db, &channel.Lookups{}, src),
			)
			Expect(parsed).To(BeTrue())
			sym := MustSucceed(scopeAt(1, 7).Resolve(ctx, data.Name))
			Expect(sym.Kind).To(Equal(symbol.KindChannel))
		})

		It("Should bind channels at the root, and record each lookup, for an "+
			"expression that does not parse", func(ctx SpecContext) {
			data := createData(ctx)
			lookups := &channel.Lookups{}
			scopeAt, parsed := MustSucceed2(
				svc.AnalyzeExpression(ctx, db, lookups, "return ("),
			)
			Expect(parsed).To(BeFalse())
			sym := MustSucceed(scopeAt(1, 0).Resolve(ctx, data.Name))
			Expect(sym.Kind).To(Equal(symbol.KindChannel))
			Expect(lookups.Unchanged(ctx, db)).To(BeTrue())
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).
					Rename(ctx, data.Key(), UniqueChannelName(), false)
			})).To(Succeed())
			Expect(lookups.Unchanged(ctx, db)).To(BeFalse())
		})
	})

	Describe("EditExpression", func() {
		edit := func(ctx SpecContext, k channel.Key, edits ...text.Edit) error {
			return db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).EditExpression(ctx, k, edits)
			})
		}

		It("Should write the edited expression and keep the data type", func(
			ctx SpecContext,
		) {
			data := createData(ctx)
			src := "return " + data.Name
			calc := createCalculated(ctx, src)
			before := retrieve(ctx, calc.Key()).DataType
			e := text.Edit{Start: 7, End: 7 + len(data.Name), Text: "renamed"}
			Expect(edit(ctx, calc.Key(), e)).To(Succeed())
			got := retrieve(ctx, calc.Key())
			Expect(got.Expression).To(Equal(text.Rewrite(src, []text.Edit{e})))
			Expect(got.DataType).To(Equal(before))
		})

		It("Should write an expression that does not compile", func(ctx SpecContext) {
			data := createData(ctx)
			calc := createCalculated(ctx, "return "+data.Name)
			Expect(edit(ctx, calc.Key(), text.Edit{
				Start: 7,
				End:   7 + len(data.Name),
				Text:  "no_such_channel",
			})).To(Succeed())
			Expect(retrieve(ctx, calc.Key()).Expression).
				To(Equal("return no_such_channel"))
		})

		It("Should move the expression stamp", func(ctx SpecContext) {
			data := createData(ctx)
			calc := createCalculated(ctx, "return "+data.Name)
			since := stamp(ctx)
			Expect(edit(ctx, calc.Key(), text.Edit{Start: 0, End: 0, Text: " "})).
				To(Succeed())
			Expect(written(ctx, since)).To(Equal(channel.Keys{calc.Key()}))
		})

		It("Should refuse a channel that is not calculated", func(ctx SpecContext) {
			Expect(edit(
				ctx,
				createData(ctx).Key(),
				text.Edit{Start: 0, End: 0, Text: "x"},
			)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("is not calculated")),
			))
		})
	})
})
