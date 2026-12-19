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
	"fmt"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	apichannel "github.com/synnaxlabs/synnax/pkg/api/channel"
	. "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	rbactestutil "github.com/synnaxlabs/synnax/pkg/service/access/rbac/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	calctestutil "github.com/synnaxlabs/synnax/pkg/service/calculation/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/filter"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Calculated channels", func() {
	var (
		u       user.User
		creator calctestutil.Creator
	)
	BeforeEach(func(ctx SpecContext) {
		u = MustSucceed(rbactestutil.CreateUser(
			ctx,
			db,
			rbacSvc,
			userSvc,
			user.User{Name: "records-" + uuid.New().String()},
		))
		grantOn(
			ctx,
			u.ResourceID(),
			access.AllActions,
			resource.ID{Type: resource.TypeChannel},
			resource.ID{Type: resource.TypeCalculation},
			resource.ID{Type: resource.TypeFramer},
		)
		creator = calctestutil.Creator{
			DB:          db,
			Channel:     channelSvc,
			Calculation: layer.Calculation,
		}
	})
	calculated := func(
		ctx SpecContext,
		name string,
		expression string,
		ops ...calculation.Operation,
	) channel.Channel {
		GinkgoHelper()
		return MustSucceed(creator.Create(ctx, calctestutil.Calculation{
			Name:       name,
			Expression: expression,
			Operations: ops,
		}))
	}
	doubled := func(ctx SpecContext, input channel.Channel) channel.Channel {
		GinkgoHelper()
		return calculated(
			ctx,
			UniqueChannelName(),
			fmt.Sprintf("return %s * 2", input.Name),
		)
	}
	recordsOf := func(ctx SpecContext, key channel.Key) []calculation.Calculation {
		GinkgoHelper()
		var out []calculation.Calculation
		Expect(layer.Calculation.NewRetrieve().
			Where(calculation.MatchOutputs(key)).
			Entries(&out).
			Exec(ctx, db)).To(Succeed())
		return out
	}
	retrieveAs := func(
		ctx SpecContext,
		subject user.User,
		key channel.Key,
	) apichannel.Channel {
		GinkgoHelper()
		return MustSucceed(retrieveChannels(
			AuthedCtx(ctx, subject),
			apichannel.RetrieveRequest{
				Where: &channel.Where{
					Key: &filter.Set[channel.Key]{In: channel.Keys{key}},
				},
			},
		)).Channels[0]
	}

	It("Should keep the output of a calculation in a virtual retrieve", func(
		ctx SpecContext,
	) {
		stored := channel.Channel{
			Name:     UniqueChannelName(),
			DataType: telem.TimestampT,
			IsIndex:  true,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return channelSvc.NewWriter(tx).Create(ctx, &stored)
		})).To(Succeed())
		output := doubled(ctx, createChannel(ctx, telem.Float32T))
		keys := func(virtual bool) channel.Keys {
			GinkgoHelper()
			res := MustSucceed(retrieveChannels(
				AuthedCtx(ctx, u),
				apichannel.RetrieveRequest{Where: &channel.Where{
					Virtual: &virtual,
					Key: &filter.Set[channel.Key]{
						In: channel.Keys{stored.Key(), output.Key()},
					},
				}},
			))
			return lo.Map(res.Channels, func(ch apichannel.Channel, _ int) channel.Key {
				return ch.Key
			})
		}
		Expect(keys(true)).To(ConsistOf(output.Key()))
		Expect(keys(false)).To(ConsistOf(stored.Key()))
	})

	It("Should name the calculation of a calculated channel only to a subject who "+
		"can retrieve the calculation", func(ctx SpecContext) {
		ch := doubled(ctx, createChannel(ctx, telem.Float32T))
		key := MustSucceed(creator.CalculationOf(ctx, ch.Key())).Key
		Expect(retrieveAs(ctx, u, ch.Key())).To(SatisfyAll(
			HaveField("Calculated", BeTrue()),
			HaveField("Calculation", HaveValue(Equal(key))),
		))
		outsider := MustSucceed(rbactestutil.CreateUser(
			ctx,
			db,
			rbacSvc,
			userSvc,
			user.User{Name: "outsider-" + uuid.New().String()},
		))
		grantOn(
			ctx,
			outsider.ResourceID(),
			[]access.Action{access.ActionRetrieve},
			channel.ResourceID(ch.Key()),
		)
		Expect(retrieveAs(ctx, outsider, ch.Key())).To(SatisfyAll(
			HaveField("Calculated", BeTrue()),
			HaveField("Calculation", BeNil()),
		))
	})

	It("Should return a calculated channel that a create finds by name with its "+
		"calculation", func(ctx SpecContext) {
		ch := doubled(ctx, createChannel(ctx, telem.Float32T))
		key := MustSucceed(creator.CalculationOf(ctx, ch.Key())).Key
		res := MustSucceed(createChannels(
			AuthedCtx(ctx, u),
			apichannel.CreateRequest{
				Channels: []apichannel.Channel{{
					Name:     ch.Name,
					DataType: ch.DataType,
					Virtual:  true,
				}},
				RetrieveIfNameExists: true,
			},
		))
		Expect(res.Channels).To(HaveExactElements(SatisfyAll(
			HaveField("Key", Equal(ch.Key())),
			HaveField("Calculated", BeTrue()),
			HaveField("Calculation", HaveValue(Equal(key))),
		)))
	})

	It("Should find a channel by name only in the folder of the create", func(
		ctx SpecContext,
	) {
		atTop := doubled(ctx, createChannel(ctx, telem.Float32T))
		stand := createChannelGroup(ctx, UniqueChannelName())
		grantOn(ctx, u.ResourceID(), access.AllActions, stand.ResourceID())
		createInStand := func() channel.Key {
			GinkgoHelper()
			return MustSucceed(createChannels(
				AuthedCtx(ctx, u),
				apichannel.CreateRequest{
					Channels: []apichannel.Channel{{
						Name:     atTop.Name,
						DataType: atTop.DataType,
						Virtual:  true,
						Group:    &stand.Key,
					}},
					RetrieveIfNameExists: true,
				},
			)).Channels[0].Key
		}
		inStand := createInStand()
		Expect(inStand).ToNot(Equal(atTop.Key()))
		Expect(createInStand()).To(Equal(inStand))
		Expect(recordsOf(ctx, inStand)).To(BeEmpty())
	})

	DescribeTable("Should refuse an edit of a calculation field and keep the record",
		func(ctx SpecContext, path string, act channel.Action) {
			ch := doubled(ctx, createChannel(ctx, telem.Float32T))
			before := MustSucceed(creator.CalculationOf(ctx, ch.Key()))
			Expect(dispatch(AuthedCtx(ctx, u), apichannel.DispatchRequest{
				Key:     ch.Key(),
				Actions: []channel.Action{act},
			})).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(path)),
			))
			Expect(creator.CalculationOf(ctx, ch.Key())).To(Equal(before))
		},
		Entry("a set of the expression", "expression",
			channel.NewSetAction(channel.SetPayload{
				Path:  []string{"expression"},
				Value: "return 3",
			}),
		),
		Entry("a set of the operations", "operations",
			channel.NewSetAction(channel.SetPayload{
				Path:  []string{"operations"},
				Value: []map[string]any{{"type": "derivative"}},
			}),
		),
		Entry("an insert into the operations", "operations",
			channel.NewInsertAction(channel.InsertPayload{
				Path:  []string{"operations"},
				Value: map[string]any{"key": "a", "type": "derivative"},
			}),
		),
		Entry("a remove of the expression", "expression",
			channel.NewRemoveAction(channel.RemovePayload{Key: "expression"}),
		),
		Entry("a move in the operations", "operations",
			channel.NewMoveAction(
				channel.MovePayload{Path: []string{"operations"}, Key: "a"},
			),
		),
	)

	DescribeTable("Should refuse a set of the expression from a subject that cannot "+
		"update the channel, as it refuses a plain channel and a key that names no "+
		"channel",
		func(ctx SpecContext, keyOf func(ctx SpecContext) channel.Key) {
			key := keyOf(ctx)
			before := recordsOf(ctx, key)
			limited := MustSucceed(rbactestutil.CreateUser(
				ctx,
				db,
				rbacSvc,
				userSvc,
				user.User{Name: "limited-" + uuid.New().String()},
			))
			Expect(dispatch(AuthedCtx(ctx, limited), apichannel.DispatchRequest{
				Key: key,
				Actions: []channel.Action{channel.NewSetAction(channel.SetPayload{
					Path:  []string{"expression"},
					Value: "return 3",
				})},
			})).Error().To(
				Denied(limited, access.ActionUpdate, channel.ResourceID(key)),
			)
			Expect(recordsOf(ctx, key)).To(Equal(before))
		},
		Entry("a calculated channel", func(ctx SpecContext) channel.Key {
			return doubled(ctx, createChannel(ctx, telem.Float32T)).Key()
		}),
		Entry("a plain channel", func(ctx SpecContext) channel.Key {
			return createChannel(ctx, telem.Float32T).Key()
		}),
		Entry("a key that names no channel", func(SpecContext) channel.Key {
			return channel.Key(1 << 30)
		}),
	)

	Describe("A heal that a calculation refuses", func() {
		const (
			cycle     = "calculations that read the new channel path would read each other"
			noCompile = "a calculation that reads the new channel path would not compile"
		)
		var (
			limited user.User
			o, y    channel.Channel
		)
		BeforeEach(func(ctx SpecContext) {
			limited = MustSucceed(rbactestutil.CreateUser(
				ctx,
				db,
				rbacSvc,
				userSvc,
				user.User{Name: "limited-" + uuid.New().String()},
			))
		})
		// deadReset creates the calculated channel o, which resets on a boolean channel
		// in folder g. It deletes the boolean channel and returns it.
		deadReset := func(ctx SpecContext, g *group.Key) channel.Channel {
			GinkgoHelper()
			dead := createChannel(ctx, telem.BooleanT)
			o = calculated(
				ctx,
				UniqueChannelName(),
				fmt.Sprintf("return %s * 2", createChannel(ctx, telem.Float32T).Name),
				calculation.Operation{Variant: calculation.MaxOperation{
					Window: calculation.Window{Reset: new(dead.Key())},
				}},
			)
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				w := channelSvc.NewWriter(tx)
				if err := w.SetGroup(ctx, g, dead.Key()); err != nil {
					return err
				}
				return w.Delete(ctx, dead.Key(), false)
			})).To(Succeed())
			return dead
		}
		// cycleAt returns the channel of deadReset and creates y, which reads o. A
		// calculated channel that reads y and takes the path of the deleted channel
		// closes a cycle through o.
		cycleAt := func(ctx SpecContext, g *group.Key) channel.Channel {
			GinkgoHelper()
			dead := deadReset(ctx, g)
			y = calculated(
				ctx,
				UniqueChannelName(),
				fmt.Sprintf("return %s * 2", o.Name),
			)
			return dead
		}
		closing := func(ctx SpecContext, name string) channel.Channel {
			GinkgoHelper()
			return calculated(ctx, name, fmt.Sprintf("return %s > 3", y.Name))
		}
		unnamed := func(text string, hidden ...channel.Channel) OmegaMatcher {
			matchers := make([]OmegaMatcher, 0, 2+2*len(hidden))
			matchers = append(
				matchers,
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(text)),
			)
			for _, ch := range hidden {
				matchers = append(
					matchers,
					Not(MatchError(ContainSubstring(ch.Name))),
					Not(MatchError(ContainSubstring(ch.Key().String()))),
				)
			}
			return SatisfyAll(matchers...)
		}
		grant := func(ctx SpecContext, ids ...resource.ID) {
			GinkgoHelper()
			grantOn(ctx, limited.ResourceID(), access.AllActions, append(
				ids,
				resource.ID{Type: resource.TypeCalculation},
				resource.ID{Type: resource.TypeFramer},
			)...)
		}

		It("Should name no channel when a rename takes the path", func(
			ctx SpecContext,
		) {
			dead := cycleAt(ctx, nil)
			x := closing(ctx, UniqueChannelName())
			grant(ctx, channel.ResourceID(x.Key()))
			rename := apichannel.DispatchRequest{
				Key: x.Key(),
				Actions: []channel.Action{channel.NewRenameAction(
					channel.RenamePayload{Name: dead.Name},
				)},
			}
			Expect(dispatch(AuthedCtx(ctx, limited), rename)).Error().
				To(unnamed(cycle, o, y))
			Expect(dispatch(AuthedCtx(ctx, u), rename)).Error().
				To(unnamed(cycle, o, y))
		})

		It("Should name no channel when a move takes the path", func(
			ctx SpecContext,
		) {
			g := createChannelGroup(ctx, UniqueChannelName())
			dead := cycleAt(ctx, &g.Key)
			x := closing(ctx, dead.Name)
			grant(ctx, channel.ResourceID(x.Key()), g.ResourceID())
			move := apichannel.DispatchRequest{
				Key: x.Key(),
				Actions: []channel.Action{channel.NewSetAction(channel.SetPayload{
					Path:  []string{"group"},
					Value: g.Key.String(),
				})},
			}
			Expect(dispatch(AuthedCtx(ctx, limited), move)).Error().
				To(unnamed(cycle, o, y))
			Expect(dispatch(AuthedCtx(ctx, u), move)).Error().
				To(unnamed(cycle, o, y))
		})

		It("Should name no channel when a create takes the path", func(
			ctx SpecContext,
		) {
			dead := deadReset(ctx, nil)
			grant(ctx)
			grantOn(
				ctx,
				limited.ResourceID(),
				[]access.Action{access.ActionCreate},
				resource.ID{Type: resource.TypeChannel},
			)
			req := apichannel.CreateRequest{Channels: []apichannel.Channel{{
				Name:     dead.Name,
				DataType: telem.Float32T,
				Virtual:  true,
			}}}
			Expect(createChannels(AuthedCtx(ctx, limited), req)).Error().
				To(unnamed(noCompile, o))
			Expect(createChannels(AuthedCtx(ctx, u), req)).Error().
				To(unnamed(noCompile, o))
		})
	})
})
