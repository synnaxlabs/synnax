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
	"crypto/rand"
	"encoding/json/v2"
	"fmt"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/gorp"
	apiauth "github.com/synnaxlabs/synnax/pkg/api/auth"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	apichannel "github.com/synnaxlabs/synnax/pkg/api/channel"
	"github.com/synnaxlabs/synnax/pkg/api/idempotency"
	. "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	rbactestutil "github.com/synnaxlabs/synnax/pkg/service/access/rbac/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	calctestutil "github.com/synnaxlabs/synnax/pkg/service/calculation/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/schematic"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/filter"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

func createChannel(ctx SpecContext, dt telem.DataType) channel.Channel {
	GinkgoHelper()
	return createNamedChannel(ctx, UniqueChannelName(), dt)
}

func createNamedChannel(
	ctx SpecContext,
	name string,
	dt telem.DataType,
) channel.Channel {
	GinkgoHelper()
	ch := channel.Channel{Name: name, DataType: dt, Virtual: true}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return channelSvc.NewWriter(tx).Create(ctx, &ch)
	})).To(Succeed())
	return ch
}

func createChannelGroup(ctx SpecContext, name string) group.Group {
	GinkgoHelper()
	g := group.Group{Name: name, Scope: resource.TypeChannel}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return groupSvc.NewWriter(tx).Create(ctx, &g)
	})).To(Succeed())
	return g
}

func retrieveChannel(ctx SpecContext, key channel.Key) channel.Channel {
	GinkgoHelper()
	var ch channel.Channel
	Expect(channelSvc.NewRetrieve().
		Where(channel.MatchKeys(key)).
		Entry(&ch).
		Exec(ctx, db)).To(Succeed())
	return ch
}

// expressionOf returns the expression of the calculation that writes the channel with
// key.
func expressionOf(ctx SpecContext, key channel.Key) string {
	GinkgoHelper()
	var c calculation.Calculation
	Expect(layer.Calculation.NewRetrieve().
		Where(calculation.MatchOutputs(key)).
		Entry(&c).
		Exec(ctx, db)).To(Succeed())
	return c.Expression
}

var _ = Describe("Service", func() {
	// hidden matches a denial that names no record to subject.
	hidden := func(subject resource.ID) types.GomegaMatcher {
		return SatisfyAll(
			MatchError(access.ErrDenied),
			MatchError(fmt.Sprintf(
				"%s cannot retrieve a record that it cannot retrieve: %s",
				subject,
				access.ErrDenied,
			)),
		)
	}
	Describe("Create", func() {
		Describe("With an idempotency key", func() {
			var (
				u   user.User
				key string
			)
			BeforeEach(func(ctx SpecContext) {
				u = MustSucceed(rbactestutil.CreateUser(
					ctx,
					db,
					rbacSvc,
					userSvc,
					user.User{Name: "keyed-" + uuid.New().String()},
				))
				grantOn(
					ctx,
					u.ResourceID(),
					[]access.Action{access.ActionCreate, access.ActionRetrieve},
					resource.ID{Type: resource.TypeChannel},
					resource.ID{Type: resource.TypeCalculation},
				)
				key = uuid.New().String()
			})
			send := func(
				ctx context.Context,
				name string,
			) (apichannel.CreateResponse, error) {
				return createChannels(
					KeyedCtx(AuthedCtx(ctx, u), key),
					apichannel.CreateRequest{Channels: []apichannel.Channel{{
						Name:     name,
						DataType: telem.Float32T,
						Virtual:  true,
					}}},
				)
			}

			It("Should return the same channel for a retry", func(ctx SpecContext) {
				name := UniqueChannelName()
				first := MustSucceed(send(ctx, name))
				second := MustSucceed(send(ctx, name))
				Expect(second.Channels).To(Equal(first.Channels))
			})

			It(
				"Should deny a retry after the data of a calculation input is revoked",
				func(
					ctx SpecContext,
				) {
					input := createChannel(ctx, telem.Float32T)
					p := MustSucceed(rbactestutil.Grant(
						ctx,
						db,
						rbacSvc,
						userSvc,
						u.Key,
						[]access.Action{access.ActionRetrieve},
						framer.ResourceIDs(channel.Keys{input.Key()})...,
					))
					name := UniqueChannelName()
					req := func() apichannel.CreateRequest {
						return apichannel.CreateRequest{Channels: []apichannel.Channel{{
							Name:       name,
							DataType:   telem.Float32T,
							Virtual:    true,
							Expression: fmt.Sprintf("return %s * 2", input.Name),
						}}}
					}
					keyed := KeyedCtx(AuthedCtx(ctx, u), key)
					MustSucceed(createChannels(keyed, req()))
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return rbacSvc.Policy.NewWriter(tx, false).Delete(ctx, p.Key)
					})).To(Succeed())
					Expect(createChannels(keyed, req())).Error().To(SatisfyAll(
						MatchError(access.ErrDenied),
						MatchError(ContainSubstring(
							"%s cannot retrieve %s",
							u.ResourceID(),
							framer.ResourceIDs(channel.Keys{input.Key()})[0],
						)),
					))
				},
			)

			It(
				"Should need only retrieve to replay a create that found a channel",
				func(
					ctx SpecContext,
				) {
					stored := createChannel(ctx, telem.Float32T)
					reader := MustSucceed(rbactestutil.CreateUser(
						ctx,
						db,
						rbacSvc,
						userSvc,
						user.User{Name: "reader-" + uuid.New().String()},
					))
					grantOn(
						ctx,
						reader.ResourceID(),
						[]access.Action{access.ActionRetrieve},
						channel.ResourceID(stored.Key()),
					)
					req := func() apichannel.CreateRequest {
						return apichannel.CreateRequest{
							Channels: []apichannel.Channel{{
								Name:     stored.Name,
								DataType: telem.Float32T,
								Virtual:  true,
							}},
							RetrieveIfNameExists: true,
						}
					}
					keyed := KeyedCtx(AuthedCtx(ctx, reader), key)
					first := MustSucceed(createChannels(keyed, req()))
					Expect(first.Channels[0].Key).To(Equal(stored.Key()))
					Expect(createChannels(keyed, req())).To(Equal(first))
				},
			)

			It(
				"Should check the data of a found channel that a made calculation reads",
				func(
					ctx SpecContext,
				) {
					stored := createChannel(ctx, telem.Float32T)
					p := MustSucceed(rbactestutil.Grant(
						ctx,
						db,
						rbacSvc,
						userSvc,
						u.Key,
						[]access.Action{access.ActionRetrieve},
						framer.ResourceIDs(channel.Keys{stored.Key()})...,
					))
					name := UniqueChannelName()
					req := func() apichannel.CreateRequest {
						return apichannel.CreateRequest{
							Channels: []apichannel.Channel{
								{
									Name:     stored.Name,
									DataType: telem.Float32T,
									Virtual:  true,
								},
								{
									Name:     name,
									DataType: telem.Float32T,
									Virtual:  true,
									Expression: fmt.Sprintf(
										"return %s * 2",
										stored.Name,
									),
								},
							},
							RetrieveIfNameExists: true,
						}
					}
					keyed := KeyedCtx(AuthedCtx(ctx, u), key)
					MustSucceed(createChannels(keyed, req()))
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return rbacSvc.Policy.NewWriter(tx, false).Delete(ctx, p.Key)
					})).To(Succeed())
					Expect(createChannels(keyed, req())).Error().To(SatisfyAll(
						MatchError(access.ErrDenied),
						MatchError(ContainSubstring(
							"%s cannot retrieve %s",
							u.ResourceID(),
							framer.ResourceIDs(channel.Keys{stored.Key()})[0],
						)),
					))
				},
			)

			It("Should check on a replay the inputs that the first call checked", func(
				ctx SpecContext,
			) {
				hidden := createChannel(ctx, telem.Float32T)
				shown := createChannel(ctx, telem.Float32T)
				creator := calctestutil.Creator{
					DB:          db,
					Channel:     channelSvc,
					Calculation: layer.Calculation,
				}
				stored := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name:       UniqueChannelName(),
					DataType:   telem.Float32T,
					Expression: fmt.Sprintf("return %s * 2", hidden.Name),
				}))
				reader := MustSucceed(rbactestutil.CreateUser(
					ctx,
					db,
					rbacSvc,
					userSvc,
					user.User{Name: "reader-" + uuid.New().String()},
				))
				grantOn(
					ctx,
					reader.ResourceID(),
					[]access.Action{access.ActionRetrieve},
					append(
						framer.ResourceIDs(channel.Keys{shown.Key()}),
						channel.ResourceID(stored.Key()),
						channel.ResourceID(shown.Key()),
					)...,
				)
				req := func() apichannel.CreateRequest {
					return apichannel.CreateRequest{
						Channels: []apichannel.Channel{{
							Name:       stored.Name,
							DataType:   telem.Float32T,
							Virtual:    true,
							Expression: fmt.Sprintf("return %s * 2", shown.Name),
						}},
						RetrieveIfNameExists: true,
					}
				}
				keyed := KeyedCtx(AuthedCtx(ctx, reader), key)
				first := MustSucceed(createChannels(keyed, req()))
				Expect(first.Channels[0].Key).To(Equal(stored.Key()))
				Expect(createChannels(keyed, req())).To(Equal(first))
			})

			It("Should fail a replay whose sealed inputs do not decode", func(
				ctx SpecContext,
			) {
				ch := createChannel(ctx, telem.Float32T)
				tx := DeferClose(db.OpenTx())
				Expect(apiSvc.Replay().Retrieve(
					AuthedCtx(ctx, u),
					tx,
					gorp.IdempotencyRecord[channel.Key]{
						Keys: []channel.Key{ch.Key()},
						Data: []byte{1, 2, 3},
					},
				)).Error().To(MatchError(ContainSubstring("do not decode")))
			})

			It("Should fail a replay of a channel that no longer exists", func(
				ctx SpecContext,
			) {
				ch := createChannel(ctx, telem.Float32T)
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Delete(ctx, ch.Key(), false)
				})).To(Succeed())
				tx := DeferClose(db.OpenTx())
				Expect(apiSvc.Replay().Retrieve(
					AuthedCtx(ctx, u),
					tx,
					gorp.IdempotencyRecord[channel.Key]{Keys: []channel.Key{ch.Key()}},
				)).Error().To(MatchError(query.ErrNotFound))
			})

			It("Should return a mismatch for another request", func(ctx SpecContext) {
				MustSucceed(send(ctx, UniqueChannelName()))
				Expect(send(ctx, UniqueChannelName())).Error().
					To(MatchError(idempotency.ErrMismatch))
			})
		})

		var (
			u              user.User
			public, secret channel.Channel
		)
		calculate := func(input string) apichannel.Channel {
			return apichannel.Channel{
				Name:       UniqueChannelName(),
				DataType:   telem.Float32T,
				Virtual:    true,
				Expression: fmt.Sprintf("return %s * 2", input),
			}
		}
		create := func(
			ctx SpecContext,
			channels ...apichannel.Channel,
		) (apichannel.CreateResponse, error) {
			return createChannels(
				AuthedCtx(ctx, u),
				apichannel.CreateRequest{Channels: channels},
			)
		}
		BeforeEach(func(ctx SpecContext) {
			u = MustSucceed(rbactestutil.CreateUser(
				ctx,
				db,
				rbacSvc,
				userSvc,
				user.User{Name: "calculations-" + uuid.New().String()},
			))
			public = createChannel(ctx, telem.Float32T)
			secret = createChannel(ctx, telem.Float32T)
			grantOn(
				ctx,
				u.ResourceID(),
				[]access.Action{access.ActionCreate},
				resource.ID{Type: resource.TypeChannel},
			)
			// The old API writes the calculation record of each calculated channel, so
			// the subject may act on calculations and a refusal comes from the reads.
			grantOn(
				ctx,
				u.ResourceID(),
				access.AllActions,
				resource.ID{Type: resource.TypeCalculation},
			)
			// A calculation's record uses each channel it reads, so a save needs
			// retrieve on the channel as well as on its data.
			grantOn(
				ctx,
				u.ResourceID(),
				[]access.Action{access.ActionRetrieve},
				append(
					framer.ResourceIDs(channel.Keys{public.Key()}),
					channel.ResourceID(public.Key()),
				)...,
			)
		})
		DescribeTable(
			"Should refuse a calculation that reads a channel the subject cannot read",
			func(ctx SpecContext, expression string) {
				calc := calculate(secret.Name)
				calc.Expression = fmt.Sprintf(expression, secret.Name)
				Expect(create(ctx, calc)).Error().To(hidden(u.ResourceID()))
			},
			Entry("when it returns a value", "return %s * 2"),
			Entry("when it returns no value", "x := %s * 2"),
		)
		It(
			"Should refuse a calculation reading an unreadable channel listed with it",
			func(ctx SpecContext) {
				listed := MustSucceed(create(ctx, calculate(public.Name))).Channels[0]
				Expect(create(ctx, listed, calculate(listed.Name))).
					Error().To(MatchError(access.ErrDenied))
			},
		)
		It(
			"Should refuse a calculation reading an unreadable channel through a decoy",
			func(ctx SpecContext) {
				decoy := apichannel.Channel{
					Name:       secret.Name,
					DataType:   telem.Float32T,
					Virtual:    true,
					Expression: "return 1",
				}
				Expect(createChannels(
					AuthedCtx(ctx, u),
					apichannel.CreateRequest{
						Channels: []apichannel.Channel{
							decoy,
							calculate(secret.Name),
						},
						RetrieveIfNameExists: true,
					},
				)).Error().To(MatchError(access.ErrDenied))
			},
		)
		It(
			"Should refuse an edit that reads an unreadable channel through a stored one",
			func(ctx SpecContext) {
				creator := calctestutil.Creator{
					DB:          db,
					Channel:     channelSvc,
					Calculation: layer.Calculation,
				}
				stored := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name:       UniqueChannelName(),
					DataType:   telem.Float32T,
					Expression: fmt.Sprintf("return %s * 2", secret.Name),
				}))
				grantOn(
					ctx,
					u.ResourceID(),
					[]access.Action{access.ActionRetrieve},
					framer.ResourceIDs(channel.Keys{stored.Key()})...,
				)
				calc := MustSucceed(create(ctx, calculate(public.Name))).Channels[0]
				plain := apichannel.Channel{
					Key:         stored.Key(),
					Name:        stored.Name,
					Leaseholder: stored.Leaseholder,
					DataType:    telem.Float32T,
					Virtual:     true,
				}
				calc.Expression = fmt.Sprintf("return %s * 2", stored.Name)
				Expect(create(ctx, plain, calc)).Error().To(hidden(u.ResourceID()))
				Expect(expressionOf(ctx, calc.Key)).
					To(Equal(fmt.Sprintf("return %s * 2", public.Name)))
			},
		)
		It(
			"Should refuse an edit that makes a calculation read an unreadable channel",
			func(ctx SpecContext) {
				calc := MustSucceed(create(ctx, calculate(public.Name))).Channels[0]
				calc.Expression = fmt.Sprintf("return %s * 2", secret.Name)
				Expect(create(ctx, calc)).Error().To(MatchError(access.ErrDenied))
				Expect(expressionOf(ctx, calc.Key)).
					To(Equal(fmt.Sprintf("return %s * 2", public.Name)))
			},
		)
		It(
			"Should refuse a dispatch that makes a calculation read an unreadable channel",
			func(ctx SpecContext) {
				calc := MustSucceed(create(ctx, calculate(public.Name))).Channels[0]
				grantOn(
					ctx,
					u.ResourceID(),
					[]access.Action{access.ActionUpdate},
					channel.ResourceID(calc.Key),
				)
				Expect(dispatch(AuthedCtx(ctx, u), apichannel.DispatchRequest{
					Key: calc.Key,
					Actions: []channel.Action{channel.NewSetAction(channel.SetPayload{
						Path:  []string{"expression"},
						Value: fmt.Sprintf("return %s * 2", secret.Name),
					})},
				})).Error().To(MatchError(access.ErrDenied))
				Expect(expressionOf(ctx, calc.Key)).
					To(Equal(fmt.Sprintf("return %s * 2", public.Name)))
			},
		)
		It("Should keep the concurrency of a created channel", func(ctx SpecContext) {
			res := MustSucceed(create(ctx, apichannel.Channel{
				Name:        UniqueChannelName(),
				DataType:    telem.Float32T,
				Virtual:     true,
				Concurrency: control.ConcurrencyShared,
			}))
			Expect(res.Channels[0].Concurrency).To(Equal(control.ConcurrencyShared))
			Expect(retrieveChannel(ctx, res.Channels[0].Key).Concurrency).
				To(Equal(control.ConcurrencyShared))
		})
	})

	Describe("Group", func() {
		It(
			"Should create a channel in a group and return the group on retrieve",
			func(ctx SpecContext) {
				grantOn(
					ctx,
					author.ResourceID(),
					[]access.Action{access.ActionCreate, access.ActionRetrieve},
					resource.ID{Type: resource.TypeChannel},
				)
				g := group.Group{Name: "API Channels", Scope: resource.TypeChannel}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return groupSvc.NewWriter(tx).Create(ctx, &g)
				})).To(Succeed())
				grantOn(
					ctx,
					author.ResourceID(),
					[]access.Action{access.ActionUpdate},
					group.ResourceID(g.Key),
				)
				created := MustSucceed(createChannels(
					AuthedCtx(ctx, author),
					apichannel.CreateRequest{Channels: []apichannel.Channel{{
						Name:     UniqueChannelName(),
						DataType: telem.TimestampT,
						IsIndex:  true,
						Group:    &g.Key,
					}}},
				)).Channels
				Expect(created[0].Group).To(Equal(&g.Key))
				retrieved := MustSucceed(retrieveChannels(
					AuthedCtx(ctx, author),
					apichannel.RetrieveRequest{
						Where: &channel.Where{
							Key: &filter.Set[channel.Key]{Eq: &created[0].Key},
						},
					},
				)).Channels
				Expect(retrieved[0].Group).To(Equal(&g.Key))
			},
		)
		It(
			"Should refuse a created channel without update on its group",
			func(ctx SpecContext) {
				grantOn(
					ctx,
					author.ResourceID(),
					[]access.Action{access.ActionCreate},
					resource.ID{Type: resource.TypeChannel},
				)
				g := createChannelGroup(ctx, "Create denied")
				Expect(createChannels(
					AuthedCtx(ctx, author),
					apichannel.CreateRequest{Channels: []apichannel.Channel{{
						Name:     UniqueChannelName(),
						DataType: telem.TimestampT,
						IsIndex:  true,
						Group:    &g.Key,
					}}},
				)).Error().To(MatchError(access.ErrDenied))
			},
		)
	})
	Describe("RetrieveIfNameExists", func() {
		var (
			existing channel.Channel
			u        user.User
			create   = func(ctx SpecContext) (apichannel.CreateResponse, error) {
				return createChannels(AuthedCtx(ctx, u), apichannel.CreateRequest{
					Channels: []apichannel.Channel{{
						Name:     existing.Name,
						DataType: existing.DataType,
						Virtual:  true,
					}},
					RetrieveIfNameExists: true,
				})
			}
		)
		BeforeEach(func(ctx SpecContext) {
			existing = createChannel(ctx, telem.Float32T)
			u = MustSucceed(rbactestutil.CreateUser(
				ctx, db, rbacSvc, userSvc, user.User{Name: uuid.New().String()},
			))
		})

		It(
			"Should deny an existing channel that the subject cannot retrieve",
			func(ctx SpecContext) {
				Expect(create(ctx)).Error().To(SatisfyAll(
					MatchError(access.ErrDenied),
					MatchError(ContainSubstring(
						"%s cannot %s %s",
						u.ResourceID(),
						access.ActionRetrieve,
						existing.ResourceID(),
					)),
				))
			},
		)
		It(
			"Should return an existing channel that the subject can retrieve",
			func(ctx SpecContext) {
				grantOn(
					ctx,
					u.ResourceID(),
					[]access.Action{access.ActionRetrieve},
					existing.ResourceID(),
				)
				res := MustSucceed(create(ctx))
				Expect(res.Channels).To(HaveLen(1))
				Expect(res.Channels[0].Key).To(Equal(existing.Key()))
			},
		)
	})

	Describe("Delete", func() {
		It(
			"Should let a binder with the channel mirror tables commit the pending drop "+
				"of a stored channel delete, which a binder without them refuses",
			func(
				ctx SpecContext,
			) {
				create := func() channel.Channel {
					GinkgoHelper()
					ch := channel.Channel{
						Name:     UniqueChannelName(),
						DataType: telem.TimestampT,
						IsIndex:  true,
					}
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return channelSvc.NewWriter(tx).Create(ctx, &ch)
					})).To(Succeed())
					return ch
				}
				deleted, kept := create(), create()
				grantOn(
					ctx,
					author.ResourceID(),
					[]access.Action{access.ActionDelete},
					channel.ResourceID(deleted.Key()),
					channel.ResourceID(kept.Key()),
				)
				Expect(deleteChannels(
					AuthedCtx(ctx, author),
					apichannel.DeleteRequest{Keys: channel.Keys{deleted.Key()}},
				)).Error().ToNot(HaveOccurred())
				withoutMirrors := bind.Write(
					MustSucceed(bind.NewService(bind.ServiceConfig{
						IdempotencySecret: []byte("secret"),
						Holders:           layer.TaskHolders,
						DB:                db,
						RBAC:              rbacSvc,
						Held:              apiauth.HeldTables(),
					})),
					apiSvc.Delete,
				)
				Expect(withoutMirrors(
					AuthedCtx(ctx, author),
					apichannel.DeleteRequest{Keys: channel.Keys{kept.Key()}},
				)).Error().To(MatchError(ContainSubstring("has no resource type")))
				Expect(channelSvc.NewRetrieve().
					Where(channel.MatchKeys(deleted.Key(), kept.Key())).
					Count(ctx, db)).To(Equal(1))
			},
		)

		It(
			"Should return the key of each channel that it deletes, the unused index of "+
				"a calculated channel included",
			func(ctx SpecContext) {
				creator := calctestutil.Creator{
					DB:          db,
					Channel:     channelSvc,
					Calculation: layer.Calculation,
				}
				calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name:       UniqueChannelName(),
					Expression: "return 1 + 1",
				}))
				named := channel.Channel{
					Name:     UniqueChannelName(),
					DataType: telem.Float32T,
					Virtual:  true,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Create(ctx, &named)
				})).To(Succeed())
				Expect(calc.Index()).ToNot(BeZero())
				deleter := MustSucceed(rbactestutil.CreateUser(
					ctx, db, rbacSvc, userSvc, user.User{Name: uuid.New().String()},
				))
				grantOn(
					ctx,
					deleter.ResourceID(),
					[]access.Action{access.ActionRetrieve, access.ActionDelete},
					resource.ID{Type: resource.TypeChannel},
					resource.ID{Type: resource.TypeCalculation},
				)
				res := MustSucceed(deleteChannels(
					AuthedCtx(ctx, deleter),
					apichannel.DeleteRequest{
						Keys:  channel.Keys{calc.Key()},
						Names: []string{named.Name},
					},
				))
				Expect(res.Keys).To(ConsistOf(calc.Key(), calc.Index(), named.Key()))
			},
		)

		DescribeTable("Should delete what is held and skip a key that holds no channel",
			func(ctx SpecContext, missing bool) {
				ch := channel.Channel{
					Name:     UniqueChannelName(),
					DataType: telem.Float32T,
					Virtual:  true,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Create(ctx, &ch)
				})).To(Succeed())
				deleter := MustSucceed(rbactestutil.CreateUser(
					ctx, db, rbacSvc, userSvc, user.User{Name: uuid.New().String()},
				))
				grantOn(
					ctx,
					deleter.ResourceID(),
					[]access.Action{access.ActionRetrieve, access.ActionDelete},
					resource.ID{Type: resource.TypeChannel},
				)
				req := apichannel.DeleteRequest{Keys: channel.Keys{ch.Key()}}
				if missing {
					req.Keys = append(req.Keys, channel.Key(1<<30))
				} else {
					req.Names = []string{ch.Name}
				}
				MustSucceed(deleteChannels(AuthedCtx(ctx, deleter), req))
				Expect(channelSvc.NewRetrieve().
					Where(channel.MatchKeys(ch.Key())).
					Count(ctx, db)).To(BeZero())
			},
			Entry("a key that holds no channel", true),
			Entry("a channel named by key and by path", false),
		)

		It(
			"Should refuse to delete an index that a data channel uses as it did before",
			func(
				ctx SpecContext,
			) {
				index := channel.Channel{
					Name:     UniqueChannelName(),
					DataType: telem.TimestampT,
					IsIndex:  true,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Create(ctx, &index)
				})).To(Succeed())
				data := channel.Channel{
					Name:       UniqueChannelName(),
					DataType:   telem.Float32T,
					LocalIndex: index.LocalKey,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Create(ctx, &data)
				})).To(Succeed())
				Expect(deleteChannels(
					AuthedCtx(ctx, author),
					apichannel.DeleteRequest{Keys: channel.Keys{index.Key()}},
				)).Error().To(MatchError(gorp.RestrictError{
					Target:    gorp.NewTarget("channel", index.Key()),
					Holder:    gorp.NewTarget("channel", data.Key()),
					Reference: "index",
				}))
				Expect(channelSvc.NewRetrieve().
					Where(channel.MatchKeys(index.Key(), data.Key())).
					Count(ctx, db)).To(Equal(2))
			},
		)
	})

	Describe("Storage", func() {
		var (
			ch       channel.Channel
			outsider user.User
			start    = 10 * telem.SecondTS
		)
		BeforeEach(func(ctx SpecContext) {
			ch = channel.Channel{
				Name:     UniqueChannelName(),
				DataType: telem.TimestampT,
				IsIndex:  true,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).Create(ctx, &ch)
			})).To(Succeed())
			w := MustSucceed(dist.Storage.TS.OpenWriter(ctx, cesium.WriterConfig{
				Channels: []cesium.ChannelKey{uint32(ch.Key())},
				Clock:    uint32(ch.Key()),
				Start:    start,
			}))
			MustSucceed2(w.Write(ctx, telem.UnaryFrame(
				uint32(ch.Key()),
				telem.NewSeriesSecondsTSV(10, 11, 12),
			), nil))
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Close()).To(Succeed())
			outsider = MustSucceed(rbactestutil.CreateUser(
				ctx, db, rbacSvc, userSvc, user.User{Name: uuid.New().String()},
			))
		})
		It(
			"Should keep the channel and its data when the subject cannot delete it",
			func(ctx SpecContext) {
				Expect(deleteChannels(
					AuthedCtx(ctx, outsider),
					apichannel.DeleteRequest{Keys: channel.Keys{ch.Key()}},
				)).Error().To(MatchError(access.ErrDenied))
				Expect(retrieveChannel(ctx, ch.Key()).Name).To(Equal(ch.Name))
				frame := MustSucceed(dist.Storage.TS.Read(
					ctx,
					telem.TimeRangeMax,
					uint32(ch.Key()),
				))
				Expect(frame.Len()).To(Equal(int64(3)))
			},
		)
		It(
			"Should delete the channel and its storage when the subject can delete it",
			func(ctx SpecContext) {
				grantOn(
					ctx,
					outsider.ResourceID(),
					[]access.Action{access.ActionDelete},
					channel.ResourceID(ch.Key()),
				)
				MustSucceed(deleteChannels(
					AuthedCtx(ctx, outsider),
					apichannel.DeleteRequest{Names: []string{ch.Name}},
				))
				Expect(channelSvc.NewRetrieve().
					Where(channel.MatchKeys(ch.Key())).
					Exists(ctx, db)).To(BeFalse())
				Eventually(func() error {
					_, err := dist.Storage.TS.RetrieveChannel(ctx, uint32(ch.Key()))
					return err
				}).Should(MatchError(cesium.ErrChannelNotFound))
			},
		)
		Describe("Dispatch", func() {
			renameTo := func(name string) apichannel.DispatchRequest {
				return apichannel.DispatchRequest{
					Key: ch.Key(),
					Actions: []channel.Action{
						channel.NewRenameAction(channel.RenamePayload{Name: name}),
					},
				}
			}
			It("Should refuse the actions without update on the channel", func(
				ctx SpecContext,
			) {
				Expect(
					dispatch(AuthedCtx(ctx, outsider), renameTo(UniqueChannelName())),
				).
					Error().
					To(MatchError(access.ErrDenied))
				Expect(retrieveChannel(ctx, ch.Key()).Name).To(Equal(ch.Name))
			})
			It("Should rename the channel record with update on it", func(
				ctx SpecContext,
			) {
				grantOn(
					ctx,
					outsider.ResourceID(),
					[]access.Action{access.ActionUpdate},
					channel.ResourceID(ch.Key()),
				)
				name := UniqueChannelName()
				Expect(dispatch(AuthedCtx(ctx, outsider), renameTo(name))).
					To(Equal(apichannel.DispatchResponse{}))
				Expect(retrieveChannel(ctx, ch.Key()).Name).To(Equal(name))
			})
		})
	})
	Describe("Delete by path", func() {
		var (
			folder   group.Group
			inFolder channel.Channel
			kept     channel.Channel
			subject  user.User
			path     string
		)
		BeforeEach(func(ctx SpecContext) {
			folder = group.Group{Name: UniqueChannelName(), Scope: resource.TypeChannel}
			name := UniqueChannelName()
			inFolder = channel.Channel{
				Name:     name,
				DataType: telem.Float32T,
				Virtual:  true,
			}
			kept = channel.Channel{
				Name:     UniqueChannelName(),
				DataType: telem.Float32T,
				Virtual:  true,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				if err := groupSvc.NewWriter(tx).Create(ctx, &folder); err != nil {
					return err
				}
				inFolder.Group = &folder.Key
				w := channelSvc.NewWriter(tx)
				if err := w.Create(ctx, &inFolder); err != nil {
					return err
				}
				return w.Create(ctx, &kept)
			})).To(Succeed())
			// A v0.62 store can hold one name in two folders.
			kept.Name = name
			Expect(gorp.WrapWriter[channel.Key, *channel.Channel](db).Set(ctx, &kept)).
				To(Succeed())
			subject = MustSucceed(rbactestutil.CreateUser(
				ctx, db, rbacSvc, userSvc, user.User{Name: uuid.New().String()},
			))
			path = folder.Name + "." + name
			// Deleting a channel in a folder updates the folder.
			grantOn(
				ctx,
				subject.ResourceID(),
				[]access.Action{access.ActionUpdate},
				folder.ResourceID(),
			)
		})
		exists := func(ctx SpecContext, ch channel.Channel) bool {
			GinkgoHelper()
			return MustSucceed(channelSvc.NewRetrieve().
				Where(channel.MatchKeys(ch.Key())).
				Exists(ctx, db))
		}

		It("Should refuse a name that holds no channel and delete nothing", func(
			ctx SpecContext,
		) {
			missing := UniqueChannelName()
			Expect(deleteChannels(
				AuthedCtx(ctx, subject),
				apichannel.DeleteRequest{Names: []string{missing}},
			)).Error().To(And(
				MatchError(query.ErrNotFound),
				MatchError(missing+" does not exist"),
			))
			Expect(exists(ctx, inFolder)).To(BeTrue())
			Expect(exists(ctx, kept)).To(BeTrue())
		})

		It("Should delete only the channel at the path, not another of its name", func(
			ctx SpecContext,
		) {
			grantOn(
				ctx,
				subject.ResourceID(),
				[]access.Action{access.ActionDelete},
				channel.ResourceID(inFolder.Key()),
				channel.ResourceID(kept.Key()),
				folder.ResourceID(),
			)
			MustSucceed(deleteChannels(
				AuthedCtx(ctx, subject),
				apichannel.DeleteRequest{Names: []string{path}},
			))
			Expect(exists(ctx, inFolder)).To(BeFalse())
			Expect(exists(ctx, kept)).To(BeTrue())
		})

		It("Should delete through a folder the subject can delete but not retrieve",
			func(ctx SpecContext) {
				grantOn(
					ctx,
					subject.ResourceID(),
					[]access.Action{access.ActionDelete},
					channel.ResourceID(inFolder.Key()),
					folder.ResourceID(),
				)
				MustSucceed(deleteChannels(
					AuthedCtx(ctx, subject),
					apichannel.DeleteRequest{Names: []string{path}},
				))
				Expect(exists(ctx, inFolder)).To(BeFalse())
			})

		It("Should not find a channel behind a folder that the subject cannot act on",
			func(ctx SpecContext) {
				grantOn(
					ctx,
					subject.ResourceID(),
					[]access.Action{access.ActionDelete},
					channel.ResourceID(inFolder.Key()),
				)
				Expect(deleteChannels(
					AuthedCtx(ctx, subject),
					apichannel.DeleteRequest{Names: []string{path}},
				)).Error().To(MatchError(query.ErrNotFound))
				Expect(exists(ctx, inFolder)).To(BeTrue())
			})
	})

	Describe("LookUpToAct", func() {
		var (
			folder  group.Group
			ch      channel.Channel
			subject user.User
			path    string
		)
		BeforeEach(func(ctx SpecContext) {
			folder = group.Group{Name: UniqueChannelName(), Scope: resource.TypeChannel}
			ch = channel.Channel{
				Name:     UniqueChannelName(),
				DataType: telem.Float32T,
				Virtual:  true,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				if err := groupSvc.NewWriter(tx).Create(ctx, &folder); err != nil {
					return err
				}
				ch.Group = &folder.Key
				return channelSvc.NewWriter(tx).Create(ctx, &ch)
			})).To(Succeed())
			subject = MustSucceed(rbactestutil.CreateUser(
				ctx, db, rbacSvc, userSvc, user.User{Name: uuid.New().String()},
			))
			path = folder.Name + "." + ch.Name
		})
		// lookUp returns the keys of the channels at paths whose data the subject can
		// delete.
		lookUp := func(ctx SpecContext, paths ...string) (channel.Keys, error) {
			var keys channel.Keys
			err := db.WithTx(ctx, func(tx gorp.Tx) (err error) {
				keys, err = apichannel.LookUpToAct(
					AuthedCtx(ctx, subject),
					tx,
					rbacSvc,
					channelSvc,
					access.ActionDelete,
					resource.TypeFramer,
					paths,
				)
				return err
			})
			return keys, err
		}
		// grant grants onChannel on the resource of type typ that has the key of the
		// channel, and onFolder on the folder.
		grant := func(
			ctx SpecContext,
			onChannel access.Action,
			typ resource.Type,
			onFolder []access.Action,
		) {
			GinkgoHelper()
			grantOn(
				ctx,
				subject.ResourceID(),
				[]access.Action{onChannel},
				resource.ID{Type: typ, Key: ch.Key().String()},
			)
			if len(onFolder) > 0 {
				grantOn(ctx, subject.ResourceID(), onFolder, folder.ResourceID())
			}
		}

		It("Should return no keys for no paths", func(ctx SpecContext) {
			Expect(lookUp(ctx)).To(BeEmpty())
		})

		DescribeTable("Should find a channel that the subject can retrieve or act on",
			func(
				ctx SpecContext,
				onChannel access.Action,
				typ resource.Type,
				onFolder []access.Action,
			) {
				grant(ctx, onChannel, typ, onFolder)
				Expect(lookUp(ctx, path)).To(Equal(channel.Keys{ch.Key()}))
			},
			Entry(
				"retrieve on the channel and the folder",
				access.ActionRetrieve,
				resource.TypeChannel,
				[]access.Action{access.ActionRetrieve},
			),
			Entry(
				"the action on the object of the channel and on the folder",
				access.ActionDelete,
				resource.TypeFramer,
				[]access.Action{access.ActionDelete},
			),
		)

		DescribeTable("Should not find a channel that the subject cannot reach",
			func(
				ctx SpecContext,
				onChannel access.Action,
				typ resource.Type,
				onFolder []access.Action,
			) {
				grant(ctx, onChannel, typ, onFolder)
				Expect(lookUp(ctx, path)).Error().To(And(
					MatchError(query.ErrNotFound),
					MatchError(path+" does not exist"),
				))
			},
			Entry(
				"the action on the channel and not on its object",
				access.ActionDelete,
				resource.TypeChannel,
				[]access.Action{access.ActionRetrieve},
			),
			Entry(
				"no access to the folder",
				access.ActionRetrieve,
				resource.TypeChannel,
				nil,
			),
		)
	})

	Describe("EnforceData", func() {
		var (
			ch      channel.Channel
			subject user.User
		)
		BeforeEach(func(ctx SpecContext) {
			ch = createChannel(ctx, telem.Float32T)
			subject = MustSucceed(rbactestutil.CreateUser(
				ctx, db, rbacSvc, userSvc, user.User{Name: uuid.New().String()},
			))
		})
		enforce := func(ctx SpecContext, keys ...channel.Key) error {
			return apichannel.EnforceData(ctx, db, rbacSvc, subject.ResourceID(), keys)
		}
		data := func() resource.ID {
			return framer.ResourceIDs(channel.Keys{ch.Key()})[0]
		}
		retrieve := []access.Action{access.ActionRetrieve}

		It("Should pass no keys", func(ctx SpecContext) {
			Expect(enforce(ctx)).To(Succeed())
		})

		It("Should pass a subject that can retrieve the data", func(ctx SpecContext) {
			grantOn(ctx, subject.ResourceID(), retrieve, data())
			Expect(enforce(ctx, ch.Key())).To(Succeed())
		})

		It("Should name the data when the subject can retrieve only the channel", func(
			ctx SpecContext,
		) {
			grantOn(ctx, subject.ResourceID(), retrieve, channel.ResourceID(ch.Key()))
			Expect(enforce(ctx, ch.Key())).To(MatchError(
				access.Denied(subject.ResourceID(), access.ActionRetrieve, data()),
			))
		})

		It("Should name no record when the subject cannot retrieve the channel", func(
			ctx SpecContext,
		) {
			Expect(enforce(ctx, ch.Key())).To(hidden(subject.ResourceID()))
		})
	})

	Describe("Dispatch group move", func() {
		// denied matches an error that denies the subject the action on object.
		denied := func(
			subject resource.ID,
			action access.Action,
			object resource.ID,
		) types.GomegaMatcher {
			return SatisfyAll(
				MatchError(access.ErrDenied),
				MatchError(
					ContainSubstring("%s cannot %s %s", subject, action, object),
				),
			)
		}
		move := func(
			ctx SpecContext,
			g group.Group,
			ch channel.Channel,
		) (apichannel.DispatchResponse, error) {
			return dispatch(AuthedCtx(ctx, author), apichannel.DispatchRequest{
				Key: ch.Key(),
				Actions: []channel.Action{channel.NewSetAction(channel.SetPayload{
					Path:  []string{"group"},
					Value: g.Key.String(),
				})},
			})
		}
		It(
			"Should refuse a move without update on the destination group",
			func(ctx SpecContext) {
				ch := createChannel(ctx, telem.Float32T)
				g := createChannelGroup(ctx, "Set group denied")
				grantOn(
					ctx,
					author.ResourceID(),
					[]access.Action{access.ActionUpdate},
					channel.ResourceID(ch.Key()),
				)
				Expect(move(ctx, g, ch)).
					Error().
					To(denied(author.ResourceID(), access.ActionUpdate, g.ResourceID()))
				Expect(retrieveChannel(ctx, ch.Key()).Group).To(BeNil())
			},
		)
		It(
			"Should refuse a move without update on the source group",
			func(ctx SpecContext) {
				ch := createChannel(ctx, telem.Float32T)
				from := createChannelGroup(ctx, "Set group source denied")
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).SetGroup(ctx, &from.Key, ch.Key())
				})).
					To(Succeed())
				to := createChannelGroup(ctx, "Set group destination granted")
				grantOn(
					ctx,
					author.ResourceID(),
					[]access.Action{access.ActionUpdate},
					channel.ResourceID(ch.Key()),
					to.ResourceID(),
				)
				Expect(move(ctx, to, ch)).Error().To(denied(
					author.ResourceID(),
					access.ActionUpdate,
					from.ResourceID(),
				))
				Expect(retrieveChannel(ctx, ch.Key()).Group).To(Equal(&from.Key))
			},
		)
		It(
			"Should refuse a move without update on the channel",
			func(ctx SpecContext) {
				ch := createChannel(ctx, telem.Float32T)
				g := createChannelGroup(ctx, "Set group channel denied")
				grantOn(
					ctx,
					author.ResourceID(),
					[]access.Action{access.ActionUpdate},
					g.ResourceID(),
				)
				Expect(move(ctx, g, ch)).Error().To(denied(
					author.ResourceID(),
					access.ActionUpdate,
					channel.ResourceID(ch.Key()),
				))
				Expect(retrieveChannel(ctx, ch.Key()).Group).To(BeNil())
			},
		)
		It(
			"Should move a channel with update on the channel and both groups",
			func(ctx SpecContext) {
				ch := createChannel(ctx, telem.Float32T)
				from := createChannelGroup(ctx, "Set group source granted")
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).SetGroup(ctx, &from.Key, ch.Key())
				})).
					To(Succeed())
				to := createChannelGroup(ctx, "Set group granted")
				grantOn(
					ctx,
					author.ResourceID(),
					[]access.Action{access.ActionUpdate},
					channel.ResourceID(ch.Key()),
					from.ResourceID(),
					to.ResourceID(),
				)
				MustSucceed(move(ctx, to, ch))
				Expect(retrieveChannel(ctx, ch.Key()).Group).To(Equal(&to.Key))
			},
		)
		Describe("Heal", func() {
			// healable creates a folder, a channel in it that a schematic shows and
			// that is then deleted, and a channel out of any folder with the deleted
			// channel's name. It grants the author retrieve, update, and delete on the
			// folder and both channels, and returns them with the schematic.
			healable := func(ctx SpecContext) (
				g group.Group,
				dead, live channel.Channel,
				s schematic.Key,
			) {
				GinkgoHelper()
				g = createChannelGroup(ctx, UniqueChannelName())
				dead = createChannel(ctx, telem.Float32T)
				proj := project.Project{Name: "heal"}
				var value schematic.ValueNodeConfig
				value.SetDefaults()
				value.Channel = dead.Key()
				sc := schematic.Schematic{
					Name: "pid",
					Nodes: []schematic.Node{{
						Key:    "value",
						Config: schematic.NodeConfig{Variant: value},
					}},
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					w := channelSvc.NewWriter(tx)
					if err := w.SetGroup(ctx, &g.Key, dead.Key()); err != nil {
						return err
					}
					if err := layer.Project.NewWriter(tx).
						Create(ctx, &proj); err != nil {
						return err
					}
					sc.Project = &proj.Key
					if err := layer.Schematic.NewWriter(tx).
						Create(ctx, &sc); err != nil {
						return err
					}
					return w.Delete(ctx, dead.Key(), false)
				})).To(Succeed())
				live = createNamedChannel(ctx, dead.Name, telem.Float32T)
				grantOn(
					ctx,
					author.ResourceID(),
					[]access.Action{
						access.ActionRetrieve,
						access.ActionUpdate,
						access.ActionDelete,
					},
					g.ResourceID(),
					channel.ResourceID(dead.Key()),
					channel.ResourceID(live.Key()),
				)
				return g, dead, live, sc.Key
			}
			shown := func(ctx SpecContext, k schematic.Key) channel.Key {
				GinkgoHelper()
				var sc schematic.Schematic
				Expect(layer.Schematic.NewRetrieve().
					Where(schematic.MatchKeys(k)).
					Entry(&sc).
					Exec(ctx, db)).To(Succeed())
				value, ok := sc.Nodes[0].Config.Variant.(schematic.ValueNodeConfig)
				Expect(ok).To(BeTrue())
				return value.Channel
			}
			It(
				"Should move a schematic onto a channel that takes a deleted path",
				func(ctx SpecContext) {
					g, dead, live, s := healable(ctx)
					grantOn(
						ctx,
						author.ResourceID(),
						[]access.Action{access.ActionUpdate},
						schematic.ResourceID(s),
					)
					MustSucceed(move(ctx, g, live))
					Expect(retrieveChannel(ctx, live.Key()).Group).To(Equal(&g.Key))
					Expect(shown(ctx, s)).To(Equal(live.Key()))
					Expect(MustSucceed(channelSvc.Tombstones(ctx, db, g.Key))).
						ToNot(ContainElement(HaveField("Key", dead.Key())))
				},
			)
			It(
				"Should name a schematic that the author can retrieve but not update",
				func(ctx SpecContext) {
					g, dead, live, s := healable(ctx)
					grantOn(
						ctx,
						author.ResourceID(),
						[]access.Action{access.ActionRetrieve},
						schematic.ResourceID(s),
					)
					Expect(move(ctx, g, live)).Error().To(denied(
						author.ResourceID(),
						access.ActionUpdate,
						schematic.ResourceID(s),
					))
					Expect(retrieveChannel(ctx, live.Key()).Group).To(BeNil())
					Expect(shown(ctx, s)).To(Equal(dead.Key()))
				},
			)
			It(
				"Should name no record when the heal changes a schematic the author cannot retrieve",
				func(ctx SpecContext) {
					g, dead, live, s := healable(ctx)
					Expect(move(ctx, g, live)).Error().To(SatisfyAll(
						MatchError(access.ErrDenied),
						MatchError(fmt.Sprintf(
							"%s cannot update a record that it cannot retrieve: %s",
							author.ResourceID(),
							access.ErrDenied,
						)),
					))
					Expect(retrieveChannel(ctx, live.Key()).Group).To(BeNil())
					Expect(shown(ctx, s)).To(Equal(dead.Key()))
				},
			)
		})
	})
	Describe("CountLimited", func() {
		var u user.User
		BeforeEach(func(ctx SpecContext) {
			u = MustSucceed(rbactestutil.CreateUser(
				ctx, db, rbacSvc, userSvc, user.User{Name: uuid.New().String()},
			))
		})
		It("Should refuse a subject that cannot retrieve every channel", func(
			ctx SpecContext,
		) {
			ch := createChannel(ctx, telem.Float32T)
			grantOn(
				ctx,
				u.ResourceID(),
				[]access.Action{access.ActionRetrieve},
				channel.ResourceID(ch.Key()),
			)
			Expect(countLimited(AuthedCtx(ctx, u), apichannel.CountLimitedRequest{})).
				Error().To(MatchError(access.ErrDenied))
		})
		It("Should count a stored channel and leave out a virtual one", func(
			ctx SpecContext,
		) {
			grantOn(
				ctx,
				u.ResourceID(),
				[]access.Action{access.ActionRetrieve},
				resource.ID{Type: resource.TypeChannel},
			)
			before := MustSucceed(
				countLimited(AuthedCtx(ctx, u), apichannel.CountLimitedRequest{}),
			)
			Expect(before.Count).To(Equal(channelSvc.CountLimited()))
			createChannel(ctx, telem.Float32T)
			idx := channel.Channel{
				Name:     UniqueChannelName(),
				DataType: telem.TimestampT,
				IsIndex:  true,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).Create(ctx, &idx)
			})).To(Succeed())
			Expect(countLimited(AuthedCtx(ctx, u), apichannel.CountLimitedRequest{})).
				To(Equal(apichannel.CountLimitedResponse{Count: before.Count + 1}))
		})
	})
	Describe("RetrieveDataTypes", func() {
		It(
			"Should resolve the data types of the channels in key order",
			func(ctx SpecContext) {
				ch1 := createChannel(ctx, telem.Float32T)
				ch2 := createChannel(ctx, telem.Int64T)
				ch3 := createChannel(ctx, telem.Uint8T)
				Expect(apiSvc.RetrieveDataTypes(
					ctx, channel.Keys{ch1.Key(), ch2.Key(), ch3.Key()},
				)).To(Equal([]telem.DataType{telem.Float32T, telem.Int64T, telem.Uint8T}))
			},
		)

		It(
			"Should resolve a data type for each occurrence of a repeated key",
			func(ctx SpecContext) {
				ch1 := createChannel(ctx, telem.Float32T)
				ch2 := createChannel(ctx, telem.Int64T)
				Expect(apiSvc.RetrieveDataTypes(
					ctx, channel.Keys{ch1.Key(), ch2.Key(), ch1.Key()},
				)).To(Equal([]telem.DataType{
					telem.Float32T, telem.Int64T, telem.Float32T,
				}))
			},
		)

		It("Should resolve the data type of a single channel", func(ctx SpecContext) {
			ch := createChannel(ctx, telem.Float64T)
			Expect(apiSvc.RetrieveDataTypes(ctx, channel.Keys{ch.Key()})).
				To(Equal([]telem.DataType{telem.Float64T}))
		})

		It(
			"Should return an empty slice when no keys are provided",
			func(ctx SpecContext) {
				Expect(apiSvc.RetrieveDataTypes(ctx, channel.Keys{})).To(BeEmpty())
			},
		)

		It(
			"Should return a not found error when a key does not resolve to a channel",
			func(ctx SpecContext) {
				ch := createChannel(ctx, telem.Int32T)
				Expect(apiSvc.RetrieveDataTypes(
					ctx, channel.Keys{ch.Key(), channel.Key(999999)},
				)).Error().To(MatchError(query.ErrNotFound))
			},
		)
	})

	Describe("RetrieveName", func() {
		It("Should resolve the name of an existing channel", func(ctx SpecContext) {
			ch := createChannel(ctx, telem.Float32T)
			Expect(apiSvc.RetrieveName(ctx, ch.Key())).To(Equal(ch.Name))
		})

		It(
			"Should return an empty string when no channel has the key",
			func(ctx SpecContext) {
				Expect(apiSvc.RetrieveName(ctx, channel.Key(999999))).To(BeEmpty())
			},
		)
	})

	Describe("Retrieve", func() {
		Describe("IncludeStatus", func() {
			BeforeEach(func(ctx SpecContext) {
				grantOn(
					ctx,
					author.ResourceID(),
					[]access.Action{access.ActionRetrieve},
					resource.ID{Type: resource.TypeChannel},
				)
			})

			setStatus := func(ctx SpecContext, ch channel.Channel) {
				GinkgoHelper()
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return statusSvc.NewWriter(tx).Set(ctx, &apichannel.Status{
						Owner:   new(channel.ResourceID(ch.Key())),
						Name:    ch.Name,
						Variant: status.VariantSuccess,
						Message: "ok",
						Time:    telem.Now(),
					})
				})).To(Succeed())
			}

			retrieve := func(ctx SpecContext, keys ...channel.Key) []apichannel.Channel {
				GinkgoHelper()
				return MustSucceed(retrieveChannels(
					AuthedCtx(ctx, author),
					apichannel.RetrieveRequest{
						Where: &channel.Where{
							Key: &filter.Set[channel.Key]{In: keys},
						},
						IncludeStatus: true,
					},
				)).Channels
			}

			It(
				"Should attach the status of each channel that has one",
				func(ctx SpecContext) {
					ch := createChannel(ctx, telem.Float32T)
					setStatus(ctx, ch)
					res := retrieve(ctx, ch.Key())
					Expect(res).To(HaveLen(1))
					Expect(res[0].Status).ToNot(BeNil())
					Expect(res[0].Status.Message).To(Equal("ok"))
				},
			)

			It(
				"Should leave the status empty for a channel that has none",
				func(ctx SpecContext) {
					withStatus := createChannel(ctx, telem.Float32T)
					setStatus(ctx, withStatus)
					withoutStatus := createChannel(ctx, telem.Int64T)
					res := retrieve(ctx, withStatus.Key(), withoutStatus.Key())
					Expect(res).To(HaveLen(2))
					Expect(res[0].Status).ToNot(BeNil())
					Expect(res[1].Status).To(BeNil())
				},
			)
		})

		It("Should treat a missing key as a non-match", func(ctx SpecContext) {
			grantOn(
				ctx,
				author.ResourceID(),
				[]access.Action{access.ActionRetrieve},
				resource.ID{Type: resource.TypeChannel},
			)
			ch := createChannel(ctx, telem.Float32T)
			res := MustSucceed(retrieveChannels(
				AuthedCtx(ctx, author),
				apichannel.RetrieveRequest{
					Where: &channel.Where{
						Key: &filter.Set[channel.Key]{
							In: []channel.Key{ch.Key(), 999999},
						},
					},
				},
			))
			Expect(res.Channels).To(HaveLen(1))
			Expect(res.Channels[0].Key).To(Equal(ch.Key()))
		})

		It("Should return the channels of a name list in the order of the list", func(
			ctx SpecContext,
		) {
			grantOn(
				ctx,
				author.ResourceID(),
				[]access.Action{access.ActionRetrieve},
				resource.ID{Type: resource.TypeChannel},
			)
			prefix := "order" + rand.Text()
			a := createNamedChannel(ctx, prefix+"_a", telem.Float32T)
			b := createNamedChannel(ctx, prefix+"_b", telem.Float32T)
			c := createNamedChannel(ctx, prefix+"_c", telem.Float32T)
			names := []string{b.Name, a.Name, c.Name}
			for range 30 {
				res := MustSucceed(retrieveChannels(
					AuthedCtx(ctx, author),
					apichannel.RetrieveRequest{
						Where: &channel.Where{Name: &filter.String{In: names}},
					},
				))
				got := make([]string, len(res.Channels))
				for i, ch := range res.Channels {
					got[i] = ch.Name
				}
				Expect(got).To(Equal(names))
			}
		})

		Describe("Access", func() {
			var (
				prefix           string
				reader           user.User
				allowed, blocked channel.Channel
			)
			BeforeEach(func(ctx SpecContext) {
				prefix = "access" + rand.Text()
				allowed = createNamedChannel(ctx, prefix+"_allowed", telem.Float32T)
				blocked = createNamedChannel(ctx, prefix+"_blocked", telem.Float32T)
				reader = MustSucceed(rbactestutil.CreateUser(
					ctx,
					db,
					rbacSvc,
					userSvc,
					user.User{Name: "reader-" + uuid.New().String()},
				))
				grantOn(
					ctx,
					reader.ResourceID(),
					[]access.Action{access.ActionRetrieve},
					allowed.ResourceID(),
				)
			})

			It("Should leave out the matches the subject cannot retrieve", func(
				ctx SpecContext,
			) {
				res := MustSucceed(retrieveChannels(
					AuthedCtx(ctx, reader),
					apichannel.RetrieveRequest{Where: &channel.Where{
						Name: &filter.String{StartsWith: new(prefix)},
					}},
				))
				Expect(res.Channels).To(ConsistOf(HaveField("Key", allowed.Key())))
			})

			It("Should deny a named channel the subject cannot retrieve", func(
				ctx SpecContext,
			) {
				Expect(retrieveChannels(
					AuthedCtx(ctx, reader),
					apichannel.RetrieveRequest{Where: &channel.Where{
						Key: &filter.Set[channel.Key]{
							In: []channel.Key{allowed.Key(), blocked.Key()},
						},
					}},
				)).Error().To(SatisfyAll(
					MatchError(access.ErrDenied),
					MatchError(ContainSubstring(blocked.ResourceID().String())),
				))
			})

			It(
				"Should deny a channel named by name that the subject cannot retrieve",
				func(
					ctx SpecContext,
				) {
					Expect(retrieveChannels(
						AuthedCtx(ctx, reader),
						apichannel.RetrieveRequest{Where: &channel.Where{
							Name: &filter.String{
								In: []string{allowed.Name, blocked.Name},
							},
						}},
					)).Error().To(MatchError(access.Denied(
						reader.ResourceID(),
						access.ActionRetrieve,
						blocked.ResourceID(),
					).Error()))
				},
			)

			lookups := func(key channel.Key, path string) *channel.Where {
				return &channel.Where{Or: []channel.Where{
					{Key: &filter.Set[channel.Key]{In: []channel.Key{key}}},
					{Path: &filter.Set[string]{In: []string{path}}},
				}}
			}

			DescribeTable(
				"Should deny a channel that an or of key and path lookups names and "+
					"the subject cannot retrieve",
				func(ctx SpecContext, where func() *channel.Where) {
					Expect(retrieveChannels(
						AuthedCtx(ctx, reader),
						apichannel.RetrieveRequest{Where: where()},
					)).Error().To(MatchError(access.Denied(
						reader.ResourceID(),
						access.ActionRetrieve,
						blocked.ResourceID(),
					).Error()))
				},
				Entry("by a path", func() *channel.Where {
					return lookups(allowed.Key(), blocked.Name)
				}),
				Entry("by a key", func() *channel.Where {
					return lookups(blocked.Key(), allowed.Name)
				}),
			)

			DescribeTable(
				"Should leave out the matches that the subject cannot retrieve of an or "+
					"with a branch that is not a lookup",
				func(ctx SpecContext, branch func() channel.Where) {
					where := channel.Where{Or: []channel.Where{
						{Key: &filter.Set[channel.Key]{Eq: new(allowed.Key())}},
						branch(),
					}}
					res := MustSucceed(retrieveChannels(
						AuthedCtx(ctx, reader),
						apichannel.RetrieveRequest{Where: &where},
					))
					Expect(res.Channels).To(SatisfyAll(
						ContainElement(HaveField("Key", allowed.Key())),
						Not(ContainElement(HaveField("Key", blocked.Key()))),
					))
				},
				Entry("a name prefix", func() channel.Where {
					return channel.Where{Name: &filter.String{StartsWith: new(prefix)}}
				}),
				Entry("a branch that matches every channel", func() channel.Where {
					return channel.Where{}
				}),
			)

			float32Only := func() *filter.Set[telem.DataType] {
				return &filter.Set[telem.DataType]{In: []telem.DataType{telem.Float32T}}
			}

			DescribeTable(
				"Should deny a channel that a lookup names and other matches leave out",
				func(
					ctx SpecContext,
					where func(other channel.Channel) *channel.Where,
				) {
					other := createNamedChannel(ctx, prefix+"_int", telem.Int64T)
					Expect(retrieveChannels(
						AuthedCtx(ctx, reader),
						apichannel.RetrieveRequest{Where: where(other)},
					)).Error().To(MatchError(access.Denied(
						reader.ResourceID(),
						access.ActionRetrieve,
						other.ResourceID(),
					).Error()))
				},
				Entry(
					"by a name and a data type",
					func(other channel.Channel) *channel.Where {
						return &channel.Where{
							Name:     &filter.String{Eq: new(other.Name)},
							DataType: float32Only(),
						}
					},
				),
				Entry(
					"by a path and a data type",
					func(other channel.Channel) *channel.Where {
						return &channel.Where{
							Path:     &filter.Set[string]{Eq: new(other.Name)},
							DataType: float32Only(),
						}
					},
				),
				Entry(
					"by a name and another path",
					func(other channel.Channel) *channel.Where {
						return &channel.Where{
							Name: &filter.String{Eq: new(other.Name)},
							Path: &filter.Set[string]{Eq: new(prefix + "_none")},
						}
					},
				),
				Entry(
					"by an or of lookups and a data type",
					func(other channel.Channel) *channel.Where {
						return &channel.Where{
							Or: []channel.Where{
								{Name: &filter.String{Eq: new(other.Name)}},
							},
							DataType: float32Only(),
						}
					},
				),
				Entry(
					"by a key in a branch of an or that also names another channel",
					func(other channel.Channel) *channel.Where {
						return &channel.Where{Or: []channel.Where{{
							Key:  &filter.Set[channel.Key]{Eq: new(other.Key())},
							Name: &filter.String{Eq: new(prefix + "_none")},
						}}}
					},
				),
			)

			DescribeTable(
				"Should deny a channel named by name whatever the search term, "+
					"cursor, or limit",
				func(ctx SpecContext, narrow func(req *apichannel.RetrieveRequest)) {
					req := apichannel.RetrieveRequest{Where: &channel.Where{
						Name: &filter.String{Eq: new(blocked.Name)},
					}}
					narrow(&req)
					Expect(retrieveChannels(
						AuthedCtx(ctx, reader),
						req,
					)).Error().To(MatchError(access.Denied(
						reader.ResourceID(),
						access.ActionRetrieve,
						blocked.ResourceID(),
					).Error()))
				},
				Entry("a search term", func(req *apichannel.RetrieveRequest) {
					req.SearchTerm = "nomatch"
				}),
				Entry("a cursor past it", func(req *apichannel.RetrieveRequest) {
					req.After = &apichannel.Cursor{Key: blocked.Key()}
				}),
				Entry("a limit of zero", func(req *apichannel.RetrieveRequest) {
					req.Limit = new(uint32(0))
				}),
			)

			It(
				"Should apply the other matches to a channel named by name that the "+
					"subject can retrieve",
				func(ctx SpecContext) {
					res := MustSucceed(retrieveChannels(
						AuthedCtx(ctx, reader),
						apichannel.RetrieveRequest{Where: &channel.Where{
							Name: &filter.String{Eq: new(allowed.Name)},
							DataType: &filter.Set[telem.DataType]{
								In: []telem.DataType{telem.Int64T},
							},
						}},
					))
					Expect(res.Channels).To(BeEmpty())
				},
			)

			It(
				"Should return a channel named by name that the subject can retrieve",
				func(
					ctx SpecContext,
				) {
					res := MustSucceed(retrieveChannels(
						AuthedCtx(ctx, reader),
						apichannel.RetrieveRequest{Where: &channel.Where{
							Name: &filter.String{Eq: new(allowed.Name)},
						}},
					))
					Expect(res.Channels).To(ConsistOf(HaveField("Key", allowed.Key())))
				},
			)
		})

		It("Should return a path error for an invalid regex", func(ctx SpecContext) {
			Expect(retrieveChannels(
				AuthedCtx(ctx, author),
				apichannel.RetrieveRequest{
					Where: &channel.Where{Name: &filter.String{Regex: new("(a")}},
				},
			)).Error().To(SatisfyAll(
				BeAssignableToTypeOf(validate.PathError{}),
				MatchError(
					"where.name.regex: error parsing regexp: missing closing ): `(a`: validation error",
				),
			))
		})
	})
})

var _ = Describe("RetrieveRequest", func() {
	It("Should reject a request member that it does not declare", func() {
		var req apichannel.RetrieveRequest
		Expect(json.Unmarshal([]byte(`{"keys":[1]}`), &req)).To(SatisfyAll(
			BeAssignableToTypeOf(&json.SemanticError{}),
			MatchError(ContainSubstring(`unknown object member name "keys"`)),
		))
	})
})
