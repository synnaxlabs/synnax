// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package calculation_test

import (
	"context"
	"encoding/json"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/gorp"
	disttestutil "github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/channel/resolver"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	channelv1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	channelv2 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v2"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Text holder", func() {
	var (
		db       *gorp.DB
		statuses *status.Service
		groups   *group.Service
		channels *channel.Service
		svc      *calculation.Service
	)
	BeforeEach(func(ctx SpecContext) {
		node := disttestutil.NewNode(ctx)
		db = node.DB
		statuses = MustOpen(status.OpenService(ctx, status.ServiceConfig{DB: db}))
		groups = OpenGroups(ctx, db)
		channels = MustOpen(channel.OpenService(ctx, channel.ServiceConfig{
			Channel: node.Channel,
			TS:      node.Storage.TS,
			Framer:  node.Framer,
			DB:      db,
			HostKey: node.Identity.HostKey,
			Status:  statuses,
			Group:   groups,
			Retargets: func(id gorp.ReferenceID) bool {
				return id == gorp.ReferenceID{Table: "calculation", Name: "reads"}
			},
		}))
		svc = MustOpen(calculation.OpenService(ctx, calculation.ServiceConfig{
			DB:      db,
			Channel: channels,
			Framer:  node.Framer,
		}))
	})
	createChannel := func(ctx SpecContext, ch channel.Channel) channel.Channel {
		GinkgoHelper()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return channels.NewWriter(tx).Create(ctx, &ch)
		})).To(Succeed())
		return ch
	}
	createData := func(ctx SpecContext) channel.Channel {
		GinkgoHelper()
		return createChannel(ctx, channel.Channel{
			Name:     UniqueChannelName(),
			DataType: telem.Float32T,
			Virtual:  true,
		})
	}
	createCalculation := func(
		ctx SpecContext,
		tx gorp.Tx,
		expression string,
	) (calculation.Calculation, error) {
		c := calculation.Calculation{Expression: expression}
		_, err := svc.NewWriter(tx).
			CreateOutput(ctx, &c, channel.Channel{Name: UniqueChannelName()})
		return c, err
	}
	create := func(ctx SpecContext, expression string) calculation.Calculation {
		GinkgoHelper()
		var c calculation.Calculation
		Expect(db.WithTx(ctx, func(tx gorp.Tx) (err error) {
			c, err = createCalculation(ctx, tx, expression)
			return err
		})).To(Succeed())
		return c
	}
	written := func(ctx SpecContext, since uint64) []calculation.Key {
		GinkgoHelper()
		keys, _ := MustSucceed2(svc.TextWritten(ctx, db, since))
		return keys
	}
	stamp := func(ctx SpecContext) uint64 {
		GinkgoHelper()
		_, now := MustSucceed2(svc.TextWritten(ctx, db, 0))
		return now
	}

	Describe("TextWritten", func() {
		It("Should list every calculation for a zero stamp", func(ctx SpecContext) {
			data := createData(ctx)
			c := create(ctx, "return "+data.Name)
			Expect(written(ctx, 0)).To(ContainElement(c.Key))
		})

		It("Should list a calculation after its create", func(ctx SpecContext) {
			data := createData(ctx)
			since := stamp(ctx)
			c := create(ctx, "return "+data.Name)
			Expect(written(ctx, since)).To(Equal([]calculation.Key{c.Key}))
		})

		It("Should list a calculation after an edit of its expression", func(
			ctx SpecContext,
		) {
			data := createData(ctx)
			c := create(ctx, "return "+data.Name)
			since := stamp(ctx)
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := svc.NewWriter(tx).Apply(ctx, c.Key,
					calculation.NewSetExpressionAction(calculation.SetExpressionPayload{
						Expression: "return " + data.Name + " * 2",
					}),
				)
				return err
			})).To(Succeed())
			Expect(written(ctx, since)).To(Equal([]calculation.Key{c.Key}))
		})

		It("Should list a calculation after its delete", func(ctx SpecContext) {
			data := createData(ctx)
			c := create(ctx, "return "+data.Name)
			since := stamp(ctx)
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Delete(ctx, c.Key)
			})).To(Succeed())
			Expect(written(ctx, since)).To(Equal([]calculation.Key{c.Key}))
		})

		It("Should list a calculation after the delete of its output", func(
			ctx SpecContext,
		) {
			data := createData(ctx)
			c := create(ctx, "return "+data.Name)
			since := stamp(ctx)
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channels.NewWriter(tx).Delete(ctx, c.Output, false)
			})).To(Succeed())
			Expect(written(ctx, since)).To(Equal([]calculation.Key{c.Key}))
		})

		It("Should list a calculation after a heal moves its reads to a new channel",
			func(ctx SpecContext) {
				Expect(channels.Heal(ctx)).To(Succeed())
				data := createData(ctx)
				c := create(ctx, "return "+data.Name)
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return channels.NewWriter(tx).Delete(ctx, data.Key(), false)
				})).To(Succeed())
				since := stamp(ctx)
				live := createChannel(ctx, channel.Channel{
					Name:     data.Name,
					DataType: telem.Float32T,
					Virtual:  true,
				})
				Expect(written(ctx, since)).To(Equal([]calculation.Key{c.Key}))
				var healed calculation.Calculation
				Expect(svc.NewRetrieve().
					Where(calculation.MatchKeys(c.Key)).
					Entry(&healed).
					Exec(ctx, db)).To(Succeed())
				Expect(healed.Reads).To(Equal([]channel.Key{live.Key()}))
				text, ok := MustSucceed2(svc.ReadText(ctx, db, c.Key))
				Expect(ok).To(BeTrue())
				Expect(text.Source).To(Equal("return " + data.Name))
			},
		)

		It("Should list a calculation that the start migration creates", func(
			ctx SpecContext,
		) {
			output := createData(ctx)
			staged := MustSucceed(json.Marshal(channelv2.StagedCalculation{
				Expression: "return 1.0",
			}))
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return tx.Set(
					ctx,
					[]byte(channelv2.CalculationKVPrefix+output.Key().String()),
					staged,
				)
			})).To(Succeed())
			since := stamp(ctx)
			Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
				DB:        db,
				Namespace: "Composition",
				Migrations: []gorp.Migration{svc.Migration(
					statuses,
					func(channel.Key) bool { return true },
				)},
			})).To(Succeed())
			var c calculation.Calculation
			Expect(svc.NewRetrieve().
				Where(calculation.MatchOutputs(output.Key())).
				Entry(&c).
				Exec(ctx, db)).To(Succeed())
			Expect(written(ctx, since)).To(Equal([]calculation.Key{c.Key}))
		})

		It("Should list nothing after a rename of its output or a create of a "+
			"channel", func(ctx SpecContext) {
			data := createData(ctx)
			c := create(ctx, "return "+data.Name)
			since := stamp(ctx)
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channels.NewWriter(tx).
					Rename(ctx, c.Output, UniqueChannelName(), false)
			})).To(Succeed())
			createData(ctx)
			Expect(written(ctx, since)).To(BeEmpty())
		})

		It("Should list a calculation that the transaction has written so far",
			func(ctx SpecContext) {
				data := createData(ctx)
				since := stamp(ctx)
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					c, err := createCalculation(ctx, tx, "return "+data.Name)
					if err != nil {
						return err
					}
					keys, _ := MustSucceed2(svc.TextWritten(ctx, tx, since))
					Expect(keys).To(ContainElement(c.Key))
					return nil
				})).To(Succeed())
			},
		)

		It("Should move the stamp before the write lock releases", func(
			ctx SpecContext,
		) {
			data := createData(ctx)
			since := stamp(ctx)
			var (
				c    calculation.Calculation
				seen []calculation.Key
			)
			Expect(db.WithTx(ctx, func(tx gorp.Tx) (err error) {
				if c, err = createCalculation(
					ctx,
					tx,
					"return "+data.Name,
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
			Expect(seen).To(Equal([]calculation.Key{c.Key}))
		})
	})

	Describe("KeptChannels", func() {
		It("Should return the channels that a calculation reads", func(
			ctx SpecContext,
		) {
			data := createData(ctx)
			c := create(ctx, "return "+data.Name)
			Expect(svc.KeptChannels(ctx, db, c.Key)).
				To(Equal([]channel.Key{data.Key()}))
		})

		It("Should fail for a calculation that does not exist", func(ctx SpecContext) {
			Expect(svc.KeptChannels(ctx, db, uuid.New())).Error().
				To(MatchError(query.ErrNotFound))
		})
	})

	Describe("ReadText", func() {
		It("Should return the expression of a calculation", func(ctx SpecContext) {
			data := createData(ctx)
			c := create(ctx, "return "+data.Name)
			got, ok := MustSucceed2(svc.ReadText(ctx, db, c.Key))
			Expect(ok).To(BeTrue())
			Expect(got.Source).To(Equal("return " + data.Name))
		})

		It("Should hold no text for a calculation that does not exist", func(
			ctx SpecContext,
		) {
			got, ok := MustSucceed2(svc.ReadText(ctx, db, uuid.New()))
			Expect(got).To(BeZero())
			Expect(ok).To(BeFalse())
		})
	})

	Describe("AnalyzeText", func() {
		It("Should give the scope of a position, where a local variable binds", func(
			ctx SpecContext,
		) {
			c := create(ctx, "return 1.0")
			src := "pt := 1.0\nreturn pt"
			scopeAt, parsed := MustSucceed2(
				svc.AnalyzeText(ctx, db, &resolver.Lookups{}, c.Key, src),
			)
			Expect(parsed).To(BeTrue())
			sym := MustSucceed(scopeAt(2, 7).Resolve(ctx, "pt"))
			Expect(sym.Kind).ToNot(Equal(symbol.KindChannel))
		})

		It("Should bind a channel on the first line", func(ctx SpecContext) {
			data := createData(ctx)
			src := "return " + data.Name
			c := create(ctx, src)
			scopeAt, parsed := MustSucceed2(
				svc.AnalyzeText(ctx, db, &resolver.Lookups{}, c.Key, src),
			)
			Expect(parsed).To(BeTrue())
			sym := MustSucceed(scopeAt(1, 7).Resolve(ctx, data.Name))
			Expect(sym.Kind).To(Equal(symbol.KindChannel))
		})

		It("Should give the scopes of an expression that returns no value, where a "+
			"local variable binds", func(ctx SpecContext) {
			data := createData(ctx)
			c := create(ctx, "return "+data.Name)
			src := data.Name + " := 1.0\n" + data.Name + " + 1"
			scopeAt, parsed := MustSucceed2(
				svc.AnalyzeText(ctx, db, &resolver.Lookups{}, c.Key, src),
			)
			Expect(parsed).To(BeTrue())
			sym := MustSucceed(scopeAt(2, 0).Resolve(ctx, data.Name))
			Expect(sym.Kind).ToNot(Equal(symbol.KindChannel))
		})

		It("Should bind channels at the root, and record each lookup, for an "+
			"expression that does not parse", func(ctx SpecContext) {
			data := createData(ctx)
			c := create(ctx, "return "+data.Name)
			lookups := &resolver.Lookups{}
			scopeAt, parsed := MustSucceed2(
				svc.AnalyzeText(ctx, db, lookups, c.Key, "return ("),
			)
			Expect(parsed).To(BeFalse())
			sym := MustSucceed(scopeAt(1, 0).Resolve(ctx, data.Name))
			Expect(sym.Kind).To(Equal(symbol.KindChannel))
			Expect(lookups.Unchanged(ctx, db)).To(BeTrue())
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channels.NewWriter(tx).
					Rename(ctx, data.Key(), UniqueChannelName(), false)
			})).To(Succeed())
			Expect(lookups.Unchanged(ctx, db)).To(BeFalse())
		})

		It("Should bind a quoted path to the channel in its folder, for an expression "+
			"that does not parse",
			func(ctx SpecContext) {
				data := createData(ctx)
				c := create(ctx, "return "+data.Name)
				Expect(c.Reads).To(Equal([]channel.Key{data.Key()}))
				folder := group.Group{
					Name:  "rig " + UniqueChannelName(),
					Scope: resource.TypeChannel,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					if err := groups.NewWriter(tx).Create(ctx, &folder); err != nil {
						return err
					}
					return channels.NewWriter(tx).SetGroup(ctx, &folder.Key, data.Key())
				})).To(Succeed())
				scopeAt, parsed := MustSucceed2(
					svc.AnalyzeText(ctx, db, &resolver.Lookups{}, c.Key, "return ("),
				)
				Expect(parsed).To(BeFalse())
				path := folder.Name + "." + data.Name
				Expect(MustSucceed(scopeAt(1, 0).Resolve(ctx, path)).ID).
					To(Equal(int(data.Key())))
			},
		)

		It("Should record the path of a quoted name, for an expression that parses",
			func(ctx SpecContext) {
				data := createData(ctx)
				c := create(ctx, "return "+data.Name)
				Expect(c.Reads).To(Equal([]channel.Key{data.Key()}))
				folder := group.Group{
					Name:  "rig " + UniqueChannelName(),
					Scope: resource.TypeChannel,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					if err := groups.NewWriter(tx).Create(ctx, &folder); err != nil {
						return err
					}
					return channels.NewWriter(tx).SetGroup(ctx, &folder.Key, data.Key())
				})).To(Succeed())
				path := folder.Name + "." + data.Name
				lookups := &resolver.Lookups{}
				scopeAt, parsed := MustSucceed2(
					svc.AnalyzeText(ctx, db, lookups, c.Key, "return '"+path+"'"),
				)
				Expect(parsed).To(BeTrue())
				Expect(MustSucceed(scopeAt(1, 7).Resolve(ctx, path)).ID).
					To(Equal(int(data.Key())))
				Expect(lookups.Unchanged(ctx, db)).To(BeTrue())
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return groups.NewWriter(tx).
						Rename(ctx, folder.Key, "rig "+UniqueChannelName())
				})).To(Succeed())
				Expect(lookups.Unchanged(ctx, db)).To(BeFalse())
			})

		It("Should fail for a calculation that does not exist", func(
			ctx SpecContext,
		) {
			Expect(svc.AnalyzeText(ctx, db, &resolver.Lookups{}, uuid.New(), "")).
				Error().To(MatchError(query.ErrNotFound))
		})
	})

	Describe("EditText", func() {
		edit := func(ctx SpecContext, k calculation.Key, edits ...text.Edit) error {
			return db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).EditText(ctx, k, edits)
			})
		}
		expression := func(ctx SpecContext, k calculation.Key) string {
			GinkgoHelper()
			src, ok := MustSucceed2(svc.ReadText(ctx, db, k))
			Expect(ok).To(BeTrue())
			return src.Source
		}
		output := func(ctx SpecContext, c calculation.Calculation) channel.Channel {
			GinkgoHelper()
			var ch channel.Channel
			Expect(channels.NewRetrieve().
				Where(channel.MatchKeys(c.Output)).
				Entry(&ch).
				Exec(ctx, db)).To(Succeed())
			return ch
		}

		It("Should write the edited expression and type the output by it", func(
			ctx SpecContext,
		) {
			data := createData(ctx)
			other := createChannel(ctx, channel.Channel{
				Name:     UniqueChannelName(),
				DataType: telem.Float64T,
				Virtual:  true,
			})
			c := create(ctx, "return "+data.Name)
			Expect(output(ctx, c).DataType).To(Equal(telem.Float32T))
			Expect(edit(ctx, c.Key, text.Edit{
				Start: 7,
				End:   7 + len(data.Name),
				Text:  other.Name,
			})).To(Succeed())
			Expect(expression(ctx, c.Key)).To(Equal("return " + other.Name))
			Expect(output(ctx, c).DataType).To(Equal(telem.Float64T))
		})

		It("Should write an expression that does not compile, and keep the type of "+
			"the output", func(ctx SpecContext) {
			data := createData(ctx)
			c := create(ctx, "return "+data.Name)
			Expect(edit(ctx, c.Key, text.Edit{
				Start: 7,
				End:   7 + len(data.Name),
				Text:  "no_such_channel",
			})).To(Succeed())
			Expect(expression(ctx, c.Key)).To(Equal("return no_such_channel"))
			Expect(output(ctx, c).DataType).To(Equal(telem.Float32T))
		})

		It("Should move the text stamp", func(ctx SpecContext) {
			data := createData(ctx)
			c := create(ctx, "return "+data.Name)
			since := stamp(ctx)
			Expect(edit(ctx, c.Key, text.Edit{Start: 0, End: 0, Text: " "})).
				To(Succeed())
			Expect(written(ctx, since)).To(Equal([]calculation.Key{c.Key}))
		})

		It("Should refuse an edit after which calculations read each other", func(
			ctx SpecContext,
		) {
			data := createData(ctx)
			src := "return " + data.Name
			a := create(ctx, src)
			b := create(ctx, "return "+output(ctx, a).Name)
			Expect(edit(ctx, a.Key, text.Edit{
				Start: 7,
				End:   len(src),
				Text:  output(ctx, b).Name,
			})).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("would read each other")),
			))
			Expect(expression(ctx, a.Key)).To(Equal(src))
		})

		It("Should fail for a calculation that does not exist", func(ctx SpecContext) {
			Expect(edit(ctx, uuid.New(), text.Edit{Start: 0, End: 0, Text: " "})).
				To(MatchError(query.ErrNotFound))
		})
	})

	Describe("Migration", func() {
		It("Should keep a positive duration and an issued reset channel, and "+
			"clear the rest", func(ctx SpecContext) {
			output := createData(ctx)
			issued := createData(ctx)
			unissued := createData(ctx)
			staged := MustSucceed(json.Marshal(channelv2.StagedCalculation{
				Expression: "return 1.0",
				Operations: []channelv1.Operation{
					{Type: channelv1.OperationTypeMin},
					{Type: channelv1.OperationTypeMax, Duration: -telem.Second},
					{
						Type:         channelv1.OperationTypeAvg,
						Duration:     telem.Second,
						ResetChannel: issued.Key(),
					},
					{Type: channelv1.OperationTypeMax, ResetChannel: unissued.Key()},
				},
			}))
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return tx.Set(
					ctx,
					[]byte(channelv2.CalculationKVPrefix+output.Key().String()),
					staged,
				)
			})).To(Succeed())
			Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
				DB:        db,
				Namespace: "Composition",
				Migrations: []gorp.Migration{svc.Migration(
					statuses,
					func(k channel.Key) bool { return k == issued.Key() },
				)},
			})).To(Succeed())
			var c calculation.Calculation
			Expect(svc.NewRetrieve().
				Where(calculation.MatchOutputs(output.Key())).
				Entry(&c).
				Exec(ctx, db)).To(Succeed())
			Expect(c.Operations).To(Equal([]calculation.Operation{
				{Variant: calculation.MinOperation{}},
				{Variant: calculation.MaxOperation{}},
				{Variant: calculation.AvgOperation{Window: calculation.Window{
					Duration: new(telem.Second),
					Reset:    new(issued.Key()),
				}}},
				{Variant: calculation.MaxOperation{}},
			}))
		})
	})
})
