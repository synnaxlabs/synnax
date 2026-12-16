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
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/filter"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Calculation records", func() {
	var u user.User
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
	})
	create := func(ctx SpecContext, req apichannel.CreateRequest) apichannel.Channel {
		GinkgoHelper()
		return MustSucceed(createChannels(AuthedCtx(ctx, u), req)).Channels[0]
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
	calculated := func(input channel.Channel, ops ...channel.Operation) apichannel.Channel {
		return apichannel.Channel{
			Name:       UniqueChannelName(),
			DataType:   telem.Float32T,
			Virtual:    true,
			Expression: fmt.Sprintf("return %s * 2", input.Name),
			Operations: ops,
		}
	}

	It("Should leave the output of a calculation out of a virtual retrieve", func(
		ctx SpecContext,
	) {
		input := createChannel(ctx, telem.Float32T)
		output := create(ctx, apichannel.CreateRequest{
			Channels: []apichannel.Channel{calculated(input)},
		})
		keys := func(virtual bool) channel.Keys {
			GinkgoHelper()
			res := MustSucceed(retrieveChannels(
				AuthedCtx(ctx, u),
				apichannel.RetrieveRequest{Where: &channel.Where{
					Virtual: &virtual,
					Key: &filter.Set[channel.Key]{
						In: channel.Keys{input.Key(), output.Key},
					},
				}},
			))
			return lo.Map(res.Channels, func(ch apichannel.Channel, _ int) channel.Key {
				return ch.Key
			})
		}
		Expect(keys(true)).To(ConsistOf(input.Key()))
		Expect(keys(false)).To(ConsistOf(output.Key))
		Expect(channelSvc.NewRetrieve().
			Where(channel.MatchVirtual(true)).
			Where(channel.MatchKeys(output.Key)).
			Exists(ctx, db)).To(BeTrue())
	})

	DescribeTable("Should keep the path of an invalid line beside a virtual line",
		func(ctx SpecContext, where channel.Where, path string) {
			input := createChannel(ctx, telem.Float32T)
			create(ctx, apichannel.CreateRequest{
				Channels: []apichannel.Channel{calculated(input)},
			})
			Expect(retrieveChannels(
				AuthedCtx(ctx, u),
				apichannel.RetrieveRequest{Where: &where},
			)).Error().To(MatchError(path +
				": error parsing regexp: missing closing ): `(a`: validation error"))
		},
		Entry("at the top level", channel.Where{
			Virtual: new(true),
			Name:    &filter.String{Regex: new("(a")},
		}, "where.name.regex"),
		Entry("in a branch of an and", channel.Where{And: []channel.Where{{
			Virtual: new(false),
			Name:    &filter.String{Regex: new("(a")},
		}}}, "where.and.0.name.regex"),
	)

	It("Should give a failed create the position of its channel in the request", func(
		ctx SpecContext,
	) {
		input := createChannel(ctx, telem.Float32T)
		pathOf := func(channels ...apichannel.Channel) []string {
			GinkgoHelper()
			_, err := createChannels(
				AuthedCtx(ctx, u),
				apichannel.CreateRequest{Channels: channels},
			)
			pathErr, ok := errors.AsType[validate.PathError](err)
			Expect(ok).To(BeTrue(), "%v is a path error", err)
			return pathErr.Path
		}
		unnamed := apichannel.Channel{DataType: telem.Float32T, Virtual: true}
		Expect(pathOf(calculated(input), unnamed)).To(Equal([]string{"1", "name"}))
		unnamed.Expression = "return 2"
		Expect(pathOf(calculated(input), unnamed)).To(Equal([]string{"1", "name"}))
		badName := apichannel.Channel{
			Name:     "bad name",
			DataType: telem.Float32T,
			Virtual:  true,
		}
		Expect(pathOf(calculated(input), badName)).To(Equal([]string{"1", "name"}))
	})

	It("Should refuse a calculated channel in a missing folder at its position", func(
		ctx SpecContext,
	) {
		input := createChannel(ctx, telem.Float32T)
		missing := uuid.New()
		orphan := calculated(input)
		orphan.Group = &missing
		Expect(createChannels(AuthedCtx(ctx, u), apichannel.CreateRequest{
			Channels: []apichannel.Channel{calculated(input), orphan},
		})).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(
				fmt.Sprintf(
					"1.group: group %s does not exist: validation error",
					missing,
				),
			),
		))
	})

	It("Should derive the data type of a calculated channel created without one", func(
		ctx SpecContext,
	) {
		output := create(ctx, apichannel.CreateRequest{
			Channels: []apichannel.Channel{{
				Name:       UniqueChannelName(),
				Virtual:    true,
				Expression: "return 1.5 * 2.0",
			}},
		})
		Expect(output.DataType).To(Equal(telem.Float64T))
	})

	It("Should return the status of a calculated channel with its owner", func(
		ctx SpecContext,
	) {
		ch := create(ctx, apichannel.CreateRequest{
			Channels: []apichannel.Channel{
				calculated(createChannel(ctx, telem.Float32T)),
			},
		})
		owner := calculation.ResourceID(recordsOf(ctx, ch.Key)[0].Key)
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return statusSvc.NewWriter(tx).Set(ctx, &apichannel.Status{
				Owner:   new(owner),
				Name:    ch.Name,
				Variant: status.VariantError,
				Message: "Failed to compile calculation",
				Time:    telem.Now(),
			})
		})).To(Succeed())
		res := MustSucceed(retrieveChannels(
			AuthedCtx(ctx, u),
			apichannel.RetrieveRequest{
				Where: &channel.Where{
					Key: &filter.Set[channel.Key]{In: channel.Keys{ch.Key}},
				},
				IncludeStatus: true,
			},
		)).Channels
		Expect(res).To(HaveLen(1))
		Expect(res[0].Status).To(HaveField("Owner", HaveValue(Equal(owner))))
	})

	It("Should name the calculation of a calculated channel only to a subject who "+
		"can retrieve the calculation", func(ctx SpecContext) {
		ch := create(ctx, apichannel.CreateRequest{
			Channels: []apichannel.Channel{
				calculated(createChannel(ctx, telem.Float32T)),
			},
		})
		key := recordsOf(ctx, ch.Key)[0].Key
		Expect(ch.Calculation).To(HaveValue(Equal(key)))
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return statusSvc.NewWriter(tx).Set(ctx, &apichannel.Status{
				Owner:   new(calculation.ResourceID(key)),
				Name:    ch.Name,
				Variant: status.VariantError,
				Message: "Failed to compile calculation",
				Time:    telem.Now(),
			})
		})).To(Succeed())
		retrieve := func(subject user.User) apichannel.Channel {
			GinkgoHelper()
			return MustSucceed(retrieveChannels(
				AuthedCtx(ctx, subject),
				apichannel.RetrieveRequest{
					Where: &channel.Where{
						Key: &filter.Set[channel.Key]{In: channel.Keys{ch.Key}},
					},
					IncludeStatus: true,
				},
			)).Channels[0]
		}
		Expect(retrieve(u)).To(SatisfyAll(
			HaveField("Calculated", BeTrue()),
			HaveField("Calculation", HaveValue(Equal(key))),
			HaveField("Status", Not(BeNil())),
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
			channel.ResourceID(ch.Key),
		)
		Expect(retrieve(outsider)).To(SatisfyAll(
			HaveField("Calculated", BeTrue()),
			HaveField("Calculation", BeNil()),
			HaveField("Expression", BeEmpty()),
			HaveField("Status", BeNil()),
		))
	})

	It("Should keep the description of a calculated channel", func(ctx SpecContext) {
		req := calculated(createChannel(ctx, telem.Float32T))
		req.Description = "twice the inlet pressure"
		output := create(ctx, apichannel.CreateRequest{
			Channels: []apichannel.Channel{req},
		})
		Expect(output.Description).To(Equal(req.Description))
		var stored channel.Channel
		Expect(channelSvc.NewRetrieve().
			Where(channel.MatchKeys(output.Key)).
			Entry(&stored).
			Exec(ctx, db)).To(Succeed())
		Expect(stored.Description).To(Equal(req.Description))
	})

	It("Should write the record of a calculated channel", func(ctx SpecContext) {
		input := createChannel(ctx, telem.Float32T)
		reset := createChannel(ctx, telem.BooleanT)
		ch := create(ctx, apichannel.CreateRequest{Channels: []apichannel.Channel{
			calculated(
				input,
				channel.Operation{
					Type:     channel.OperationTypeAvg,
					Duration: telem.Second,
				},
				channel.Operation{Type: channel.OperationTypeNone},
				channel.Operation{
					Type:         channel.OperationTypeMax,
					ResetChannel: reset.Key(),
				},
			),
		}})
		records := recordsOf(ctx, ch.Key)
		Expect(records).To(HaveLen(1))
		Expect(records[0].Expression).To(Equal(ch.Expression))
		Expect(records[0].Operations).To(Equal([]calculation.Operation{
			{Variant: calculation.AvgOperation{
				Window: calculation.Window{Duration: new(telem.Second)},
			}},
			{Variant: calculation.MaxOperation{
				Window: calculation.Window{Reset: new(reset.Key())},
			}},
		}))
	})

	It("Should write no record for a channel with no expression", func(
		ctx SpecContext,
	) {
		ch := create(ctx, apichannel.CreateRequest{Channels: []apichannel.Channel{{
			Name:     UniqueChannelName(),
			DataType: telem.Float32T,
			Virtual:  true,
		}}})
		Expect(recordsOf(ctx, ch.Key)).To(BeEmpty())
	})

	It("Should store a calculated channel whose key is not stored", func(
		ctx SpecContext,
	) {
		req := calculated(createChannel(ctx, telem.Float32T))
		req.Key = channel.Key(60000)
		output := create(ctx, apichannel.CreateRequest{
			Channels: []apichannel.Channel{req},
		})
		Expect(recordsOf(ctx, output.Key)).To(HaveLen(1))
		var stored, index channel.Channel
		Expect(channelSvc.NewRetrieve().
			Where(channel.MatchKeys(output.Key)).
			Entry(&stored).
			Exec(ctx, db)).To(Succeed())
		Expect(stored.Name).To(Equal(req.Name))
		Expect(channelSvc.NewRetrieve().
			Where(channel.MatchKeys(stored.Index())).
			Entry(&index).
			Exec(ctx, db)).To(Succeed())
		Expect(index.Name).To(Equal(req.Name + "_time"))
	})

	It("Should keep one record when a create finds the channel by name", func(
		ctx SpecContext,
	) {
		input := createChannel(ctx, telem.Float32T)
		req := apichannel.CreateRequest{
			Channels:             []apichannel.Channel{calculated(input)},
			RetrieveIfNameExists: true,
		}
		first := create(ctx, req)
		Expect(create(ctx, req).Key).To(Equal(first.Key))
		Expect(recordsOf(ctx, first.Key)).To(HaveLen(1))
	})

	It("Should find a channel by name only in the folder of the create", func(
		ctx SpecContext,
	) {
		input := createChannel(ctx, telem.Float32T)
		stand := createChannelGroup(ctx, UniqueChannelName())
		grantOn(ctx, u.ResourceID(), access.AllActions, stand.ResourceID())
		req := apichannel.CreateRequest{
			Channels:             []apichannel.Channel{calculated(input)},
			RetrieveIfNameExists: true,
		}
		atTop := create(ctx, req)
		req.Channels[0].Group = &stand.Key
		inStand := create(ctx, req)
		Expect(inStand.Key).ToNot(Equal(atTop.Key))
		Expect(create(ctx, req).Key).To(Equal(inStand.Key))
		Expect(recordsOf(ctx, inStand.Key)).To(HaveLen(1))
	})

	DescribeTable("Should refuse an edit of a calculation field and keep the record",
		func(ctx SpecContext, path string, act channel.Action) {
			input := createChannel(ctx, telem.Float32T)
			ch := create(ctx, apichannel.CreateRequest{
				Channels: []apichannel.Channel{calculated(input)},
			})
			before := recordsOf(ctx, ch.Key)
			Expect(dispatch(AuthedCtx(ctx, u), apichannel.DispatchRequest{
				Key:     ch.Key,
				Actions: []channel.Action{act},
			})).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(path)),
			))
			Expect(recordsOf(ctx, ch.Key)).To(Equal(before))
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
				Value: []channel.Operation{{Type: channel.OperationTypeDerivative}},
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
			input := createChannel(ctx, telem.Float32T)
			return create(ctx, apichannel.CreateRequest{
				Channels: []apichannel.Channel{calculated(input)},
			}).Key
		}),
		Entry("a plain channel", func(ctx SpecContext) channel.Key {
			return createChannel(ctx, telem.Float32T).Key()
		}),
		Entry("a key that names no channel", func(SpecContext) channel.Key {
			return channel.Key(1 << 30)
		}),
	)

	Describe("Errors that name channels", func() {
		var limited user.User
		BeforeEach(func(ctx SpecContext) {
			limited = MustSucceed(rbactestutil.CreateUser(
				ctx,
				db,
				rbacSvc,
				userSvc,
				user.User{Name: "limited-" + uuid.New().String()},
			))
		})
		reads := func(name string) apichannel.Channel {
			return apichannel.Channel{
				Name:       UniqueChannelName(),
				DataType:   telem.Float32T,
				Virtual:    true,
				Expression: fmt.Sprintf("return %s * 2", name),
			}
		}

		It("Should suggest no channel that the subject cannot retrieve for a "+
			"calculated channel that does not compile", func(ctx SpecContext) {
			hidden := createChannel(ctx, telem.Float32T)
			typo := hidden.Name[:len(hidden.Name)-1]
			grantOn(
				ctx,
				limited.ResourceID(),
				[]access.Action{access.ActionCreate},
				resource.ID{Type: resource.TypeChannel},
			)
			grantOn(
				ctx,
				limited.ResourceID(),
				access.AllActions,
				resource.ID{Type: resource.TypeCalculation},
			)
			req := apichannel.CreateRequest{
				Channels: []apichannel.Channel{reads(typo)},
			}
			Expect(createChannels(AuthedCtx(ctx, limited), req)).Error().To(SatisfyAll(
				MatchError(ContainSubstring(typo)),
				Not(MatchError(ContainSubstring(hidden.Name))),
				Not(MatchError(ContainSubstring("open it in the editor"))),
			))
			Expect(createChannels(AuthedCtx(ctx, u), req)).Error().To(
				MatchError(ContainSubstring("did you mean: " + hidden.Name)),
			)
		})

		Describe("A heal that a calculation refuses", func() {
			const (
				cycle     = "calculations that read the new channel path would read each other"
				noCompile = "a calculation that reads the new channel path would not compile"
			)
			var o, y apichannel.Channel
			// deadReset creates the calculated channel o, which resets on a boolean
			// channel in folder g. It deletes the boolean channel and returns it.
			deadReset := func(ctx SpecContext, g *group.Key) channel.Channel {
				GinkgoHelper()
				dead := createChannel(ctx, telem.BooleanT)
				o = create(ctx, apichannel.CreateRequest{Channels: []apichannel.Channel{
					calculated(
						createChannel(ctx, telem.Float32T),
						channel.Operation{
							Type:         channel.OperationTypeMax,
							ResetChannel: dead.Key(),
						},
					),
				}})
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
				y = create(ctx, apichannel.CreateRequest{
					Channels: []apichannel.Channel{reads(o.Name)},
				})
				return dead
			}
			closing := func(name string) apichannel.Channel {
				return apichannel.Channel{
					Name:       name,
					DataType:   telem.BooleanT,
					Virtual:    true,
					Expression: fmt.Sprintf("return %s > 3", y.Name),
				}
			}
			unnamed := func(text string, hidden ...apichannel.Channel) OmegaMatcher {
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
						Not(MatchError(ContainSubstring(ch.Key.String()))),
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
				x := create(ctx, apichannel.CreateRequest{
					Channels: []apichannel.Channel{closing(UniqueChannelName())},
				})
				grant(ctx, channel.ResourceID(x.Key))
				rename := apichannel.DispatchRequest{
					Key: x.Key,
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
				x := create(ctx, apichannel.CreateRequest{
					Channels: []apichannel.Channel{closing(dead.Name)},
				})
				grant(ctx, channel.ResourceID(x.Key), g.ResourceID())
				move := apichannel.DispatchRequest{
					Key: x.Key,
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
})
