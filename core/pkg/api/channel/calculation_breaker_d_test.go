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
	"slices"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	apicalculation "github.com/synnaxlabs/synnax/pkg/api/calculation"
	apichannel "github.com/synnaxlabs/synnax/pkg/api/channel"
	. "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	rbactestutil "github.com/synnaxlabs/synnax/pkg/service/access/rbac/testutil"
	. "github.com/synnaxlabs/synnax/pkg/service/actions/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	xjson "github.com/synnaxlabs/x/encoding/json"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/filter"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Old API breaker d", func() {
	var u user.User
	BeforeEach(func(ctx SpecContext) {
		u = MustSucceed(rbactestutil.CreateUser(
			ctx,
			db,
			rbacSvc,
			userSvc,
			user.User{Name: "breaker-d-" + uuid.New().String()},
		))
		grantOn(
			ctx,
			u.ResourceID(),
			access.AllActions,
			resource.ID{Type: resource.TypeChannel},
			resource.ID{Type: resource.TypeCalculation},
			resource.ID{Type: resource.TypeFramer},
			resource.ID{Type: resource.TypeGroup},
		)
	})
	// calculated returns a calculation of input that makes its own output.
	calculated := func(input channel.Channel) apicalculation.Input {
		return apicalculation.Input{
			Name: UniqueChannelName(),
			Calculation: calculation.Calculation{
				Expression: fmt.Sprintf("return %s * 2", input.Name),
			},
		}
	}
	retrieveOne := func(ctx SpecContext, key channel.Key) apichannel.Channel {
		GinkgoHelper()
		return retrieveChannelAs(ctx, u, key)
	}
	// createCalculated creates inputs through the calculation API as u, and returns the
	// outputs that they make.
	createCalculated := func(
		ctx SpecContext,
		inputs ...apicalculation.Input,
	) []apichannel.Channel {
		GinkgoHelper()
		res := MustSucceed(createCalculations(
			AuthedCtx(ctx, u),
			apicalculation.CreateRequest{Calculations: inputs},
		))
		Expect(res.Calculations).To(HaveLen(len(inputs)))
		out := make([]apichannel.Channel, len(inputs))
		for i, c := range res.Calculations {
			out[i] = retrieveOne(ctx, c.Output)
		}
		return out
	}
	createOne := func(ctx SpecContext, input apicalculation.Input) apichannel.Channel {
		GinkgoHelper()
		return createCalculated(ctx, input)[0]
	}
	create := func(ctx SpecContext, ch apichannel.Channel) apichannel.Channel {
		GinkgoHelper()
		return MustSucceed(createChannels(
			AuthedCtx(ctx, u),
			apichannel.CreateRequest{Channels: []apichannel.Channel{ch}},
		)).Channels[0]
	}
	set := func(path string, value any) channel.Action {
		return channel.NewSetAction(
			channel.SetPayload{Path: []string{path}, Value: value},
		)
	}
	exists := func(ctx SpecContext, key channel.Key) bool {
		GinkgoHelper()
		return MustSucceed(channelSvc.NewRetrieve().
			Where(channel.MatchKeys(key)).
			Exists(ctx, db))
	}
	// apply applies acts with the dispatch key breaker-d to the calculation that writes
	// the channel with key, as the calculation API does.
	apply := func(ctx SpecContext, key channel.Key, acts ...calculation.Action) {
		GinkgoHelper()
		c := calculationOf(ctx, key)
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			_, err := layer.Calculation.NewWriter(tx).
				WithDispatchKey("breaker-d").
				Apply(ctx, c.Key, acts...)
			return err
		})).To(Succeed())
	}
	setExpression := func(expression string) calculation.Action {
		return calculation.NewSetExpressionAction(
			calculation.SetExpressionPayload{Expression: expression},
		)
	}
	setOperations := func(ops ...calculation.Operation) calculation.Action {
		return calculation.NewSetAction(
			calculation.SetPayload{Path: []string{"operations"}, Value: ops},
		)
	}

	Describe("Clock of a calculated channel", func() {
		// createTimed creates an index, a channel on it, and a calculated channel that
		// reads that channel.
		createTimed := func(ctx SpecContext) (index, input, ch apichannel.Channel) {
			GinkgoHelper()
			index = create(ctx, apichannel.Channel{
				Name:     UniqueChannelName(),
				DataType: telem.TimestampT,
				IsIndex:  true,
			})
			input = create(ctx, apichannel.Channel{
				Name:     UniqueChannelName(),
				DataType: telem.Float32T,
				Index:    index.Key,
			})
			ch = createOne(ctx, calculated(channel.Channel{Name: input.Name}))
			return index, input, ch
		}

		It("Should make no index for the channel", func(ctx SpecContext) {
			_, _, ch := createTimed(ctx)
			Expect(ch.Index).To(BeZero())
			Expect(MustSucceed(channelSvc.NewRetrieve().
				Where(channel.MatchNames(ch.Name+"_time")).
				Exists(ctx, db))).To(BeFalse())
		})

		It("Should keep the input and its index when the channel API deletes the "+
			"channel", func(ctx SpecContext) {
			index, input, ch := createTimed(ctx)
			Expect(deleteChannels(AuthedCtx(ctx, u), apichannel.DeleteRequest{
				Keys: channel.Keys{ch.Key},
			})).Error().To(Succeed())
			Expect(exists(ctx, ch.Key)).To(BeFalse())
			Expect(exists(ctx, input.Key)).To(BeTrue())
			Expect(exists(ctx, index.Key)).To(BeTrue())
		})

		It("Should let a folder go once its calculated channels are deleted", func(
			ctx SpecContext,
		) {
			input := createChannel(ctx, telem.Float32T)
			g := createChannelGroup(ctx, "Breaker d "+uuid.New().String())
			req := calculated(input)
			req.Group = &g.Key
			ch := createOne(ctx, req)
			Expect(ch.Group).To(Equal(&g.Key))
			Expect(deleteChannels(AuthedCtx(ctx, u), apichannel.DeleteRequest{
				Keys: channel.Keys{ch.Key},
			})).Error().To(Succeed())
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return groupSvc.NewWriter(tx).Delete(ctx, g.Key)
			})).To(Succeed())
		})

		It("Should move only the channel into a folder", func(ctx SpecContext) {
			index, input, ch := createTimed(ctx)
			g := createChannelGroup(ctx, "Breaker d "+uuid.New().String())
			Expect(dispatch(AuthedCtx(ctx, u), apichannel.DispatchRequest{
				Key:     ch.Key,
				Actions: []channel.Action{set("group", g.Key.String())},
			})).Error().To(Succeed())
			Expect(retrieveChannel(ctx, ch.Key).Group).To(Equal(&g.Key))
			Expect(retrieveChannel(ctx, input.Key).Group).ToNot(Equal(&g.Key))
			Expect(retrieveChannel(ctx, index.Key).Group).ToNot(Equal(&g.Key))
		})
	})

	Describe("Broadcasts", func() {
		var rec *Recorder[channel.Key, channel.Action]
		BeforeEach(func() {
			rec = &Recorder[channel.Key, channel.Action]{}
			DeferCleanup(channelSvc.Actions().OnChange(rec.Record))
		})
		actionsOn := func(key channel.Key, dispatchKey string) []channel.Action {
			var out []channel.Action
			for _, batch := range rec.Snapshot() {
				if batch.Key == key && batch.DispatchKey == dispatchKey {
					out = append(out, batch.Actions...)
				}
			}
			return out
		}

		It("Should broadcast the created channel, then the calculation that writes it",
			func(ctx SpecContext) {
				input := createChannel(ctx, telem.Float32T)
				ch := createOne(ctx, calculated(input))
				c := calculationOf(ctx, ch.Key)
				acts := actionsOn(ch.Key, "")
				created := slices.IndexFunc(acts, func(a channel.Action) bool {
					return a.Create != nil
				})
				Expect(created).To(BeNumerically(">=", 0))
				Expect(acts[created+1:]).To(ContainElements(
					set("calculated", true),
					set("calculation", new(c.Key)),
				))
			},
		)

		It("Should send the calculation again only when an expression edit changes "+
			"the channels it reads", func(ctx SpecContext) {
			input := createChannel(ctx, telem.Float32T)
			other := createChannel(ctx, telem.Float32T)
			ch := createOne(ctx, calculated(input))
			c := calculationOf(ctx, ch.Key)
			apply(ctx, ch.Key, setExpression(fmt.Sprintf("return %s * 3", input.Name)))
			Expect(actionsOn(ch.Key, "breaker-d")).To(BeEmpty())
			apply(ctx, ch.Key, setExpression(fmt.Sprintf("return %s * 3", other.Name)))
			Expect(actionsOn(ch.Key, "breaker-d")).
				To(ConsistOf(set("calculation", new(c.Key))))
		})

		It("Should send the calculation again only when operations change the "+
			"channels it reads", func(ctx SpecContext) {
			input := createChannel(ctx, telem.Float32T)
			reset := createChannel(ctx, telem.BooleanT)
			ch := createOne(ctx, calculated(input))
			c := calculationOf(ctx, ch.Key)
			apply(ctx, ch.Key, setOperations(calculation.Operation{
				Variant: calculation.AvgOperation{
					Window: calculation.Window{Duration: new(telem.Second)},
				},
			}))
			Expect(actionsOn(ch.Key, "breaker-d")).To(BeEmpty())
			apply(ctx, ch.Key, setOperations(calculation.Operation{
				Variant: calculation.MaxOperation{
					Window: calculation.Window{Reset: new(reset.Key())},
				},
			}))
			Expect(actionsOn(ch.Key, "breaker-d")).
				To(ConsistOf(set("calculation", new(c.Key))))
		})
	})

	Describe("Access", func() {
		var (
			input channel.Channel
			ch    apichannel.Channel
		)
		BeforeEach(func(ctx SpecContext) {
			input = createChannel(ctx, telem.Float32T)
			ch = createOne(ctx, calculated(input))
		})
		reader := func(ctx SpecContext, objects ...resource.ID) user.User {
			GinkgoHelper()
			r := MustSucceed(rbactestutil.CreateUser(
				ctx,
				db,
				rbacSvc,
				userSvc,
				user.User{Name: "breaker-d-reader-" + uuid.New().String()},
			))
			grantOn(
				ctx,
				r.ResourceID(),
				[]access.Action{access.ActionRetrieve},
				objects...,
			)
			return r
		}

		It("Should give the calculation key to a subject that can retrieve it", func(
			ctx SpecContext,
		) {
			Expect(ch.Calculation).To(Equal(new(calculationOf(ctx, ch.Key).Key)))
		})

		It("Should hide the calculation key from a subject that cannot retrieve the "+
			"calculation", func(ctx SpecContext) {
			r := reader(ctx, resource.ID{Type: resource.TypeChannel})
			Expect(retrieveChannelAs(ctx, r, ch.Key).Calculation).To(BeNil())
		})

		It("Should tell a subject that cannot retrieve the calculation that the "+
			"channel is calculated", func(ctx SpecContext) {
			Expect(ch.Calculated).To(BeTrue())
			r := reader(ctx, resource.ID{Type: resource.TypeChannel})
			Expect(retrieveChannelAs(ctx, r, ch.Key).Calculated).To(BeTrue())
		})

		It("Should not call a virtual channel that no calculation writes calculated",
			func(ctx SpecContext) {
				plain := create(ctx, apichannel.Channel{
					Name:     UniqueChannelName(),
					DataType: telem.Float32T,
					Virtual:  true,
				})
				Expect(plain.Calculated).To(BeFalse())
				Expect(retrieveOne(ctx, plain.Key).Calculated).To(BeFalse())
			},
		)

		It("Should hide the calculation key from a subject that cannot retrieve its "+
			"input", func(ctx SpecContext) {
			r := reader(
				ctx,
				channel.ResourceID(ch.Key),
				resource.ID{Type: resource.TypeCalculation},
			)
			Expect(retrieveChannelAs(ctx, r, ch.Key).Calculation).To(BeNil())
		})

		It("Should rename a calculated channel for a subject that can update it", func(
			ctx SpecContext,
		) {
			r := reader(
				ctx,
				channel.ResourceID(ch.Key),
				resource.ID{Type: resource.TypeCalculation},
			)
			grantOn(
				ctx,
				r.ResourceID(),
				[]access.Action{access.ActionUpdate},
				channel.ResourceID(ch.Key),
				resource.ID{Type: resource.TypeCalculation},
			)
			name := UniqueChannelName()
			Expect(dispatch(AuthedCtx(ctx, r), apichannel.DispatchRequest{
				Key: ch.Key,
				Actions: []channel.Action{
					channel.NewRenameAction(channel.RenamePayload{Name: name}),
				},
			})).Error().To(Succeed())
			Expect(retrieveChannel(ctx, ch.Key).Name).To(Equal(name))
		})
	})

	Describe("Records", func() {
		It("Should serve a channel whose calculation is deleted as not calculated",
			func(ctx SpecContext) {
				input := createChannel(ctx, telem.Float32T)
				reset := createChannel(ctx, telem.BooleanT)
				req := calculated(input)
				req.Calculation.Operations = []calculation.Operation{{
					Variant: calculation.MaxOperation{
						Window: calculation.Window{Reset: new(reset.Key())},
					},
				}}
				ch := createOne(ctx, req)
				c := calculationOf(ctx, ch.Key)
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return statusSvc.NewWriter(tx).Set(
						ctx,
						calculation.StatusFromError(c.Key, ch.Name, errors.New("broken")),
					)
				})).To(Succeed())
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return layer.Calculation.NewWriter(tx).Delete(ctx, c.Key)
				})).To(Succeed())
				got := retrieveOne(ctx, ch.Key)
				Expect(got.Calculated).To(BeFalse())
				Expect(got.Calculation).To(BeNil())
				res := MustSucceed(retrieveCalculations(
					AuthedCtx(ctx, u),
					apicalculation.RetrieveRequest{
						Where: &calculation.Where{
							Output: &filter.Set[channel.Key]{Eq: &ch.Key},
						},
						IncludeStatus: true,
					},
				))
				Expect(res.Calculations).To(BeEmpty())
			},
		)

		It("Should serve an expression that the calculation API edited", func(
			ctx SpecContext,
		) {
			input := createChannel(ctx, telem.Float32T)
			ch := createOne(ctx, calculated(input))
			expression := fmt.Sprintf("return %s * 5", input.Name)
			apply(ctx, ch.Key, setExpression(expression))
			res := MustSucceed(retrieveCalculations(
				AuthedCtx(ctx, u),
				apicalculation.RetrieveRequest{Where: &calculation.Where{
					Output: &filter.Set[channel.Key]{Eq: &ch.Key},
				}},
			))
			Expect(res.Calculations).To(ConsistOf(
				HaveField("Expression", expression),
			))
		})

		It("Should serve the calculation of each calculated channel on every page",
			func(ctx SpecContext) {
				input := createChannel(ctx, telem.Float32T)
				prefix := "brkd" + uuid.New().String()[:8]
				want := map[channel.Key]*calculation.Key{}
				for i := range 5 {
					req := calculated(input)
					req.Name = fmt.Sprintf("%s_%d", prefix, i)
					req.Calculation.Expression = fmt.Sprintf(
						"return %s * %d",
						input.Name,
						i+1,
					)
					ch := createOne(ctx, req)
					want[ch.Key] = new(calculationOf(ctx, ch.Key).Key)
				}
				got := map[channel.Key]*calculation.Key{}
				var after *apichannel.Cursor
				for range 5 {
					res := MustSucceed(retrieveChannels(
						AuthedCtx(ctx, u),
						apichannel.RetrieveRequest{
							Where: &channel.Where{
								Name:    &filter.String{StartsWith: &prefix},
								IsIndex: &filter.Bool{Eq: new(false)},
							},
							Order: &apichannel.Order{Field: apichannel.OrderFieldName},
							After: after,
							Limit: new(uint32(2)),
						},
					))
					if len(res.Channels) == 0 {
						break
					}
					for _, ch := range res.Channels {
						got[ch.Key] = ch.Calculation
					}
					last := res.Channels[len(res.Channels)-1]
					after = &apichannel.Cursor{Key: last.Key, Name: &last.Name}
				}
				Expect(got).To(Equal(want))
			},
		)
	})

	Describe("Create batches", func() {
		It("Should make no channel of a batch whose later calculation fails", func(
			ctx SpecContext,
		) {
			input := createChannel(ctx, telem.Float32T)
			level := createChannel(ctx, telem.Float32T)
			good := calculated(input)
			bad := calculated(input)
			bad.Calculation.Operations = []calculation.Operation{{
				Variant: calculation.MaxOperation{
					Window: calculation.Window{Reset: new(level.Key())},
				},
			}}
			Expect(createCalculations(AuthedCtx(ctx, u), apicalculation.CreateRequest{
				Calculations: []apicalculation.Input{good, bad},
			})).Error().To(MatchError(ContainSubstring("reset")))
			Expect(MustSucceed(channelSvc.NewRetrieve().
				Where(channel.MatchNames(
					good.Name,
					good.Name+"_time",
					bad.Name,
					bad.Name+"_time",
				)).
				Exists(ctx, db))).To(BeFalse())
		})
	})

	Describe("Create on a calculated channel", func() {
		It("Should refuse a second calculation of a channel that one writes", func(
			ctx SpecContext,
		) {
			input := createChannel(ctx, telem.Float32T)
			ch := createOne(ctx, calculated(input))
			before := calculationOf(ctx, ch.Key)
			Expect(createCalculations(AuthedCtx(ctx, u), apicalculation.CreateRequest{
				Calculations: []apicalculation.Input{{
					Calculation: calculation.Calculation{
						Output:     ch.Key,
						Expression: fmt.Sprintf("return %s * 4", input.Name),
					},
				}},
			})).Error().To(MatchError(validate.ErrValidation))
			var all []calculation.Calculation
			Expect(layer.Calculation.NewRetrieve().
				Where(calculation.MatchOutputs(ch.Key)).
				Entries(&all).
				Exec(ctx, db)).To(Succeed())
			Expect(all).To(ConsistOf(before))
		})
	})

	Describe("Operation types", func() {
		It("Should refuse a dispatch of an operation with no type", func(
			ctx SpecContext,
		) {
			input := createChannel(ctx, telem.Float32T)
			ch := createOne(ctx, calculated(input))
			var err error
			Expect(func() {
				_, err = dispatchCalculation(
					AuthedCtx(ctx, u),
					apicalculation.DispatchRequest{
						Key: calculationOf(ctx, ch.Key).Key,
						Actions: []calculation.Action{
							setOperations(calculation.Operation{}),
						},
					},
				)
			}).ToNot(Panic())
			Expect(err).To(MatchError(validate.ErrValidation))
			Expect(calculationOf(ctx, ch.Key).Operations).To(BeEmpty())
		})

		It("Should refuse a create of an operation with an unknown type", func(
			ctx SpecContext,
		) {
			input := createChannel(ctx, telem.Float32T)
			name := UniqueChannelName()
			body := MustSucceed(xjson.Codec.Encode(map[string]any{
				"calculations": []any{map[string]any{
					"name": name,
					"calculation": map[string]any{
						"expression": fmt.Sprintf("return %s * 2", input.Name),
						"operations": []any{map[string]any{
							"type":     "sum",
							"duration": int64(telem.Second),
						}},
					},
				}},
			}))
			var (
				req apicalculation.CreateRequest
				err error
			)
			Expect(func() {
				if err = xjson.Codec.Decode(body, &req); err != nil {
					return
				}
				_, err = createCalculations(AuthedCtx(ctx, u), req)
			}).ToNot(Panic())
			Expect(err).To(MatchError(validate.ErrValidation))
			Expect(MustSucceed(channelSvc.NewRetrieve().
				Where(channel.MatchNames(name)).
				Exists(ctx, db))).To(BeFalse())
		})
	})
})
