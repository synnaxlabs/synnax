// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package framer_test

import (
	"encoding/json/v2"
	"fmt"
	"slices"
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/freighter"
	freightertestutil "github.com/synnaxlabs/freighter/testutil"
	"github.com/synnaxlabs/gorp"
	apiframer "github.com/synnaxlabs/synnax/pkg/api/framer"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/policy"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role"
	rbactestutil "github.com/synnaxlabs/synnax/pkg/service/access/rbac/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	calctestutil "github.com/synnaxlabs/synnax/pkg/service/calculation/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/color"
	"github.com/synnaxlabs/synnax/pkg/service/enumeration"
	svcframer "github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/ranger"
	"github.com/synnaxlabs/synnax/pkg/service/ranger/kv"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	xcolor "github.com/synnaxlabs/x/color"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// change makes a change to a readable and a denied record in one commit.
type change func(ctx SpecContext)

var _ = Describe("Change channels", func() {
	var (
		ch     channel.Channel
		client freighter.ClientStream[
			apiframer.StreamerRequest,
			apiframer.StreamerResponse,
		]
		// missedRequested sets whether open asks for missed markers.
		missedRequested bool
	)
	BeforeEach(func() { missedRequested = false })
	// find sets ch to the change channel with the given name.
	find := func(ctx SpecContext, name string) {
		GinkgoHelper()
		Expect(channelSvc.NewRetrieve().
			Where(channel.MatchNames(name)).
			Entry(&ch).
			Exec(ctx, db)).To(Succeed())
	}
	// newUser creates a user that can retrieve ch and the granted records.
	newUser := func(ctx SpecContext, granted ...resource.ID) user.User {
		GinkgoHelper()
		return createUserGranted(
			ctx,
			append(svcframer.ResourceIDs(channel.Keys{ch.Key()}), granted...)...,
		)
	}
	// open opens a stream of ch as u.
	open := func(ctx SpecContext, u user.User) {
		GinkgoHelper()
		var server apiframer.StreamerStream
		client, server = freightertestutil.NewStreams[
			apiframer.StreamerRequest,
			apiframer.StreamerResponse,
		](ctx)
		done := make(chan error, 1)
		go func() { done <- apiSvc.Stream(subjectCtx(ctx, u.ResourceID()), server) }()
		DeferCleanup(func() {
			Expect(client.CloseSend()).To(Succeed())
			Eventually(done).WithTimeout(5 * time.Second).Should(Receive())
		})
		Expect(client.Send(apiframer.StreamerRequest{
			Keys:            channel.Keys{ch.Key()},
			MissedRequested: missedRequested,
		})).To(Succeed())
		Expect(MustSucceed(client.Receive()).Frame.Empty()).To(BeTrue())
	}
	// stream opens a stream of the change channel with the given name as a new user
	// that can retrieve the channel and the granted records.
	stream := func(ctx SpecContext, name string, granted ...resource.ID) user.User {
		GinkgoHelper()
		find(ctx, name)
		u := newUser(ctx, granted...)
		open(ctx, u)
		return u
	}
	// received returns the record of each sample in the next frame.
	received := func() []resource.ID {
		GinkgoHelper()
		res := MustSucceed(client.Receive())
		recordOf := svc.Signals.Records()[ch.Key()].Of
		var records []resource.ID
		for _, series := range res.Frame.Get(ch.Key()).Series {
			for sample := range series.Samples() {
				records = append(records, MustSucceed(recordOf(sample)))
			}
		}
		return records
	}
	createLabels := func(ctx SpecContext, labels ...label.Label) {
		GinkgoHelper()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Label.NewWriter(tx).CreateMany(ctx, &labels)
		})).To(Succeed())
	}
	newLabel := func() label.Label {
		return label.Label{Key: uuid.New(), Name: "change-channel", Color: labelColor}
	}
	createColors := func(ctx SpecContext, named ...color.Named) {
		GinkgoHelper()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Color.NewWriter(tx).CreateMany(ctx, named)
		})).To(Succeed())
	}
	newColor := func() color.Named {
		return color.Named{
			Key:   uuid.New(),
			Name:  "change-channel",
			Light: MustSucceed(xcolor.Parse("#ff0000")),
		}
	}
	createEnumerations := func(ctx SpecContext, enumerations ...enumeration.Enumeration) {
		GinkgoHelper()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Enumeration.NewWriter(tx).CreateMany(ctx, enumerations)
		})).To(Succeed())
	}
	newEnumeration := func() enumeration.Enumeration {
		return enumeration.Enumeration{Key: uuid.New(), Name: "change-channel"}
	}
	newRange := func(ctx SpecContext) ranger.Range {
		GinkgoHelper()
		r := ranger.Range{
			Key:  uuid.New(),
			Name: "change-channel",
			TimeRange: telem.TimeRange{
				Start: telem.SecondTS,
				End:   telem.SecondTS * 2,
			},
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Ranger.NewWriter(tx).Create(ctx, &r)
		})).To(Succeed())
		return r
	}
	pairs := func(ranges ...ranger.Range) []kv.Pair {
		out := make([]kv.Pair, len(ranges))
		for i, r := range ranges {
			out[i] = kv.Pair{Range: r.Key, Key: "change-channel", Value: "value"}
		}
		return out
	}

	DescribeTable(
		"Should send a change only to a subject that can retrieve its record",
		func(
			ctx SpecContext,
			name string,
			prepare func(SpecContext) (resource.ID, change),
		) {
			readable, makeChange := prepare(ctx)
			stream(ctx, name, readable)
			makeChange(ctx)
			Expect(received()).To(Equal([]resource.ID{readable}))
		},
		Entry(
			"a label set",
			"sy_label_set",
			func(SpecContext) (resource.ID, change) {
				GinkgoHelper()
				readable, denied := newLabel(), newLabel()
				return label.ResourceID(readable.Key), func(ctx SpecContext) {
					GinkgoHelper()
					createLabels(ctx, readable, denied)
				}
			},
		),
		Entry(
			"a label action",
			"sy_label_action_set",
			func(SpecContext) (resource.ID, change) {
				GinkgoHelper()
				readable, denied := newLabel(), newLabel()
				return label.ResourceID(readable.Key), func(ctx SpecContext) {
					GinkgoHelper()
					createLabels(ctx, readable, denied)
				}
			},
		),
		Entry(
			"a label delete",
			"sy_label_delete",
			func(ctx SpecContext) (resource.ID, change) {
				GinkgoHelper()
				readable, denied := newLabel(), newLabel()
				createLabels(ctx, readable, denied)
				return label.ResourceID(readable.Key), func(ctx SpecContext) {
					GinkgoHelper()
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return svc.Label.NewWriter(tx).Delete(
							ctx,
							readable.Key,
							denied.Key,
						)
					})).To(Succeed())
				}
			},
		),
		Entry(
			"a named color set",
			"sy_color_set",
			func(SpecContext) (resource.ID, change) {
				GinkgoHelper()
				readable, denied := newColor(), newColor()
				return color.ResourceID(readable.Key), func(ctx SpecContext) {
					GinkgoHelper()
					createColors(ctx, readable, denied)
				}
			},
		),
		Entry(
			"a named color action",
			"sy_color_action_set",
			func(SpecContext) (resource.ID, change) {
				GinkgoHelper()
				readable, denied := newColor(), newColor()
				return color.ResourceID(readable.Key), func(ctx SpecContext) {
					GinkgoHelper()
					createColors(ctx, readable, denied)
				}
			},
		),
		Entry(
			"a named color delete",
			"sy_color_delete",
			func(ctx SpecContext) (resource.ID, change) {
				GinkgoHelper()
				readable, denied := newColor(), newColor()
				createColors(ctx, readable, denied)
				return color.ResourceID(readable.Key), func(ctx SpecContext) {
					GinkgoHelper()
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return svc.Color.NewWriter(tx).Delete(
							ctx,
							readable.Key,
							denied.Key,
						)
					})).To(Succeed())
				}
			},
		),
		Entry(
			"an enumeration set",
			"sy_enumeration_set",
			func(SpecContext) (resource.ID, change) {
				GinkgoHelper()
				readable, denied := newEnumeration(), newEnumeration()
				return enumeration.ResourceID(readable.Key), func(ctx SpecContext) {
					GinkgoHelper()
					createEnumerations(ctx, readable, denied)
				}
			},
		),
		Entry(
			"an enumeration action",
			"sy_enumeration_action_set",
			func(SpecContext) (resource.ID, change) {
				GinkgoHelper()
				readable, denied := newEnumeration(), newEnumeration()
				return enumeration.ResourceID(readable.Key), func(ctx SpecContext) {
					GinkgoHelper()
					createEnumerations(ctx, readable, denied)
				}
			},
		),
		Entry(
			"an enumeration delete",
			"sy_enumeration_delete",
			func(ctx SpecContext) (resource.ID, change) {
				GinkgoHelper()
				readable, denied := newEnumeration(), newEnumeration()
				createEnumerations(ctx, readable, denied)
				return enumeration.ResourceID(readable.Key), func(ctx SpecContext) {
					GinkgoHelper()
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return svc.Enumeration.NewWriter(tx).Delete(
							ctx,
							readable.Key,
							denied.Key,
						)
					})).To(Succeed())
				}
			},
		),
		Entry(
			"a range KV set",
			"sy_range_kv_set",
			func(ctx SpecContext) (resource.ID, change) {
				GinkgoHelper()
				readable, denied := newRange(ctx), newRange(ctx)
				return ranger.ResourceID(readable.Key), func(ctx SpecContext) {
					GinkgoHelper()
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return svc.KV.NewWriter(tx).Create(
							ctx,
							pairs(readable, denied)...,
						)
					})).To(Succeed())
				}
			},
		),
		Entry(
			"a range KV delete",
			"sy_range_kv_delete",
			func(ctx SpecContext) (resource.ID, change) {
				GinkgoHelper()
				readable, denied := newRange(ctx), newRange(ctx)
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.KV.NewWriter(tx).Create(
						ctx,
						pairs(readable, denied)...,
					)
				})).To(Succeed())
				return ranger.ResourceID(readable.Key), func(ctx SpecContext) {
					GinkgoHelper()
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						w := svc.KV.NewWriter(tx)
						for _, p := range pairs(readable, denied) {
							if err := w.Delete(ctx, p.Range, p.Key); err != nil {
								return err
							}
						}
						return nil
					})).To(Succeed())
				}
			},
		),
	)

	It("Should send a subject the changes to the policies of its role", func(
		ctx SpecContext,
	) {
		other := role.Role{Name: "change-channel"}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return rbacSvc.Role.NewWriter(tx, false).Create(ctx, &other)
		})).To(Succeed())
		u := stream(ctx, "sy_policy_set")
		own := policy.Policy{
			Role:    u.Role,
			Name:    "change-channel",
			Objects: []resource.ID{{Type: resource.TypeLabel}},
			Actions: []access.Action{access.ActionUpdate},
		}
		denied := own
		denied.Role = other.Key
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			w := rbacSvc.Policy.NewWriter(tx, false)
			if err := w.Create(ctx, &own); err != nil {
				return err
			}
			return w.Create(ctx, &denied)
		})).To(Succeed())
		// The policy that stream grants the user can reach the stream after it opens.
		var records []resource.ID
		Eventually(func() []resource.ID {
			records = received()
			return records
		}).WithTimeout(5 * time.Second).Should(ContainElement(own.ResourceID()))
		Expect(records).ToNot(ContainElement(denied.ResourceID()))
	}, SpecTimeout(10*time.Second))

	It("Should send a subject the deletes of the policies of its role", func(
		ctx SpecContext,
	) {
		find(ctx, "sy_policy_delete")
		u := newUser(ctx)
		other := role.Role{Name: "change-channel"}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return rbacSvc.Role.NewWriter(tx, false).Create(ctx, &other)
		})).To(Succeed())
		own := policy.Policy{
			Role:    u.Role,
			Name:    "change-channel",
			Objects: []resource.ID{{Type: resource.TypeLabel}},
			Actions: []access.Action{access.ActionUpdate},
		}
		denied := own
		denied.Role = other.Key
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			w := rbacSvc.Policy.NewWriter(tx, false)
			if err := w.Create(ctx, &own); err != nil {
				return err
			}
			return w.Create(ctx, &denied)
		})).To(Succeed())
		open(ctx, u)
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return rbacSvc.Policy.NewWriter(tx, false).Delete(ctx, own.Key, denied.Key)
		})).To(Succeed())
		Expect(received()).To(Equal([]resource.ID{own.ResourceID()}))
	}, SpecTimeout(10*time.Second))

	It("Should send the delete of a policy that a role held at an earlier check", func(
		ctx SpecContext,
	) {
		find(ctx, "sy_policy_delete")
		u := newUser(ctx)
		other := role.Role{Name: "change-channel"}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return rbacSvc.Role.NewWriter(tx, false).Create(ctx, &other)
		})).To(Succeed())
		held := policy.Policy{
			Role:    u.Role,
			Name:    "change-channel",
			Objects: []resource.ID{{Type: resource.TypeLabel}},
			Actions: []access.Action{access.ActionUpdate},
		}
		unrelated := held
		unrelated.Role = other.Key
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			w := rbacSvc.Policy.NewWriter(tx, false)
			if err := w.Create(ctx, &held); err != nil {
				return err
			}
			return w.Create(ctx, &unrelated)
		})).To(Succeed())
		open(ctx, u)
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return userSvc.NewWriter(tx).SetRole(ctx, other.Key, u.Key)
		})).To(Succeed())
		// The check of this delete no longer finds held among the policies of u.
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return rbacSvc.Policy.NewWriter(tx, false).Delete(ctx, unrelated.Key)
		})).To(Succeed())
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return rbacSvc.Policy.NewWriter(tx, false).Delete(ctx, held.Key)
		})).To(Succeed())
		Expect(received()).To(Equal([]resource.ID{held.ResourceID()}))
	}, SpecTimeout(10*time.Second))

	It("Should carry a key update past a frame of records that it drops", func(
		ctx SpecContext,
	) {
		readable := newLabel()
		find(ctx, "sy_label_action_set")
		createLabels(ctx, readable)
		open(ctx, newUser(ctx, label.ResourceID(readable.Key)))
		// With no keys, no frame of ch passes until the next key update applies. The
		// ack shows that the relay applied the empty keys.
		Expect(client.Send(apiframer.StreamerRequest{AckRequested: true})).To(Succeed())
		Expect(MustSucceed(client.Receive()).Ack).To(BeTrue())
		Expect(client.Send(apiframer.StreamerRequest{Keys: channel.Keys{ch.Key()}})).
			To(Succeed())
		responses := make(chan apiframer.StreamerResponse, 16)
		c := client
		go func() {
			defer GinkgoRecover()
			for {
				res, err := c.Receive()
				if err != nil {
					close(responses)
					return
				}
				responses <- res
			}
		}()
		// The create of a label that the subject cannot retrieve leaves a frame with no
		// record, which Send drops. The first frame of ch after the key update carries
		// its Applied, so a dropped one passes it on.
		for range 10 {
			createLabels(ctx, newLabel())
		}
		var res apiframer.StreamerResponse
		Eventually(func(g Gomega) {
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Label.NewWriter(tx).Apply(
					ctx,
					readable.Key,
					label.NewSetAction(label.SetPayload{
						Path:  []string{"name"},
						Value: uuid.New().String(),
					}),
				)
			})).To(Succeed())
			g.Expect(responses).To(Receive(&res))
		}).WithTimeout(10 * time.Second).WithPolling(20 * time.Millisecond).
			Should(Succeed())
		Expect(res.Applied).To(Equal(1))
	}, SpecTimeout(15*time.Second))

	It("Should send the records of a channel that a key update adds", func(
		ctx SpecContext,
	) {
		find(ctx, "sy_label_delete")
		deletes := ch
		find(ctx, "sy_label_action_set")
		readable := newLabel()
		createLabels(ctx, readable)
		open(ctx, newUser(
			ctx,
			label.ResourceID(readable.Key),
			svcframer.ResourceIDs(channel.Keys{deletes.Key()})[0],
		))
		Expect(client.Send(apiframer.StreamerRequest{
			Keys:         channel.Keys{ch.Key(), deletes.Key()},
			AckRequested: true,
		})).To(Succeed())
		Expect(MustSucceed(client.Receive()).Ack).To(BeTrue())
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Label.NewWriter(tx).Delete(ctx, readable.Key)
		})).To(Succeed())
		// The create of readable can reach the stream after the key update, so a frame
		// of ch can come before the delete.
		Eventually(func() []telem.Series {
			return MustSucceed(client.Receive()).Frame.Get(deletes.Key()).Series
		}).ShouldNot(BeEmpty())
	}, SpecTimeout(10*time.Second))

	It("Should stop sending a record once a policy no longer allows it", func(
		ctx SpecContext,
	) {
		u := stream(ctx, "sy_label_set")
		p := MustSucceed(rbactestutil.Grant(
			ctx,
			db,
			rbacSvc,
			userSvc,
			u.Key,
			[]access.Action{access.ActionRetrieve},
			resource.ID{Type: resource.TypeLabel},
		))
		first := newLabel()
		createLabels(ctx, first)
		Expect(received()).To(Equal([]resource.ID{label.ResourceID(first.Key)}))
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return rbacSvc.Policy.NewWriter(tx, false).Delete(ctx, p.Key)
		})).To(Succeed())
		removed, granted := newLabel(), newLabel()
		MustSucceed(rbactestutil.Grant(
			ctx,
			db,
			rbacSvc,
			userSvc,
			u.Key,
			[]access.Action{access.ActionRetrieve},
			label.ResourceID(granted.Key),
		))
		createLabels(ctx, removed)
		createLabels(ctx, granted)
		Expect(received()).To(Equal([]resource.ID{label.ResourceID(granted.Key)}))
	})

	Describe("Calculations", func() {
		virtual := func(ctx SpecContext) channel.Channel {
			GinkgoHelper()
			ch := channel.Channel{
				Name:     UniqueChannelName(),
				DataType: telem.Float32T,
				Virtual:  true,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Channel.NewWriter(tx).Create(ctx, &ch)
			})).To(Succeed())
			return ch
		}
		calculate := func(ctx SpecContext, expression string) calculation.Calculation {
			GinkgoHelper()
			output := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Name:       UniqueChannelName(),
				Expression: expression,
			}))
			return MustSucceed(creator.CalculationOf(ctx, output.Key()))
		}
		// edit sets the expression of c through an action.
		edit := func(ctx SpecContext, c calculation.Calculation, expression string) {
			GinkgoHelper()
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := svc.Calculation.NewWriter(tx).Apply(
					ctx,
					c.Key,
					calculation.NewSetAction(calculation.SetPayload{
						Path:  []string{"expression"},
						Value: expression,
					}),
				)
				return err
			})).To(Succeed())
		}
		times := func(ch channel.Channel, n int) string {
			return fmt.Sprintf("return %s * %d", ch.Name, n)
		}
		// links returns every calculation and the channels that the calculations link,
		// except secret.
		links := func(
			secret channel.Channel,
			calcs ...calculation.Calculation,
		) []resource.ID {
			ids := []resource.ID{{Type: resource.TypeCalculation}}
			for _, c := range calcs {
				for _, id := range svc.Calculation.Channels(c) {
					if id != channel.ResourceID(secret.Key()) {
						ids = append(ids, id)
					}
				}
			}
			return ids
		}

		DescribeTable(
			"Should send a change to a calculation only to a subject that can read "+
				"every channel that it links",
			func(ctx SpecContext, name string) {
				open, secret := virtual(ctx), virtual(ctx)
				readable := calculate(ctx, times(open, 2))
				denied := calculate(ctx, times(secret, 2))
				stream(ctx, name, links(secret, readable, denied)...)
				edit(ctx, denied, times(secret, 3))
				edit(ctx, readable, times(open, 3))
				Expect(received()).To(Equal(
					[]resource.ID{calculation.ResourceID(readable.Key)},
				))
			},
			Entry("a calculation set", "sy_calculation_set"),
			Entry("a calculation action", "sy_calculation_action_set"),
		)

		DescribeTable(
			"Should not send the change that makes a calculation read a channel "+
				"that the subject cannot read",
			func(ctx SpecContext, name string) {
				open, secret := virtual(ctx), virtual(ctx)
				c := calculate(ctx, times(open, 2))
				witness := calculate(ctx, times(open, 4))
				stream(ctx, name, links(secret, c, witness)...)
				edit(ctx, c, times(secret, 2))
				edit(ctx, witness, times(open, 5))
				Expect(received()).To(Equal(
					[]resource.ID{calculation.ResourceID(witness.Key)},
				))
			},
			Entry("a calculation set", "sy_calculation_set"),
			Entry("a calculation action", "sy_calculation_action_set"),
		)

		Describe("Channel actions", func() {
			type batch = actions.Scoped[channel.Key, channel.Action]
			// batches returns the channel action batches in the next frame.
			batches := func() []batch {
				GinkgoHelper()
				res := MustSucceed(client.Receive())
				var out []batch
				for _, series := range res.Frame.Get(ch.Key()).Series {
					for sample := range series.Samples() {
						var b batch
						Expect(json.Unmarshal(sample, &b)).To(Succeed())
						out = append(out, b)
					}
				}
				return out
			}
			setsExpression := func(b batch) bool {
				return slices.ContainsFunc(b.Actions, func(a channel.Action) bool {
					return a.Set != nil &&
						slices.Equal(a.Set.Path, []string{"expression"})
				})
			}
			createOn := func(ctx SpecContext, output, in channel.Channel) calculation.Key {
				GinkgoHelper()
				c := calculation.Calculation{
					Output:     output.Key(),
					Expression: times(in, 2),
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.Calculation.NewWriter(tx).Create(ctx, &c)
				})).To(Succeed())
				return c.Key
			}
			rename := func(ctx SpecContext, witness channel.Channel) {
				GinkgoHelper()
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.Channel.NewWriter(tx).
						Rename(ctx, witness.Key(), UniqueChannelName(), false)
				})).To(Succeed())
			}

			It(
				"Should send only the calculated flag of an existing output to a "+
					"subject that cannot read its calculation",
				func(ctx SpecContext) {
					in, output, witness := virtual(ctx), virtual(ctx), virtual(ctx)
					stream(
						ctx,
						"sy_channel_action_set",
						channel.ResourceID(in.Key()),
						channel.ResourceID(output.Key()),
						channel.ResourceID(witness.Key()),
					)
					key := createOn(ctx, output, in)
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return svc.Calculation.NewWriter(tx).Delete(ctx, key)
					})).To(Succeed())
					rename(ctx, witness)
					var calculated []any
					for {
						received := batches()
						for _, b := range received {
							Expect(setsExpression(b)).To(BeFalse())
							if b.Key != output.Key() {
								continue
							}
							for _, a := range b.Actions {
								Expect(a.Set).ToNot(BeNil())
								Expect(a.Set.Path).To(Equal([]string{"calculated"}))
								calculated = append(calculated, a.Set.Value)
							}
						}
						if slices.ContainsFunc(received, func(b batch) bool {
							return b.Key == witness.Key()
						}) {
							break
						}
					}
					Expect(calculated).To(Equal([]any{true, false}))
				},
				SpecTimeout(30*time.Second),
			)

			It(
				"Should send the calculation of an existing output to a subject that "+
					"reads its calculation",
				func(ctx SpecContext) {
					in, output := virtual(ctx), virtual(ctx)
					stream(
						ctx,
						"sy_channel_action_set",
						resource.ID{Type: resource.TypeCalculation},
						channel.ResourceID(in.Key()),
						channel.ResourceID(output.Key()),
					)
					createOn(ctx, output, in)
					Expect(batches()).To(ContainElement(SatisfyAll(
						HaveField("Key", output.Key()),
						Satisfy(setsExpression),
					)))
				},
				SpecTimeout(30*time.Second),
			)

			It(
				"Should send the create of a new output with no expression to a subject "+
					"that cannot read its calculation",
				func(ctx SpecContext) {
					in := virtual(ctx)
					stream(
						ctx,
						"sy_channel_action_set",
						resource.ID{Type: resource.TypeChannel},
					)
					c := calculate(ctx, times(in, 2))
					received := batches()
					Expect(received).To(ContainElement(SatisfyAll(
						HaveField("Key", c.Output),
						HaveField("Actions", ContainElement(HaveField(
							"Create.Channel.Expression",
							BeEmpty(),
						))),
					)))
					Expect(received).ToNot(ContainElement(Satisfy(setsExpression)))
				},
				SpecTimeout(30*time.Second),
			)
		})
	})

	Describe("Access changes", func() {
		var (
			u user.User
			// labels is the policy that lets u retrieve every label.
			labels policy.Policy
		)
		BeforeEach(func(ctx SpecContext) {
			find(ctx, "sy_label_set")
			u = newUser(ctx)
			labels = MustSucceed(rbactestutil.Grant(
				ctx,
				db,
				rbacSvc,
				userSvc,
				u.Key,
				[]access.Action{access.ActionRetrieve},
				resource.ID{Type: resource.TypeLabel},
			))
		})
		// set sets the field at path of labels to value.
		set := func(ctx SpecContext, path string, value any) {
			GinkgoHelper()
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return rbacSvc.Policy.NewWriter(tx, false).Apply(
					ctx,
					labels.Key,
					policy.NewSetAction(
						policy.SetPayload{Path: []string{path}, Value: value},
					),
				)
			})).To(Succeed())
		}
		createLabel := func(ctx SpecContext) resource.ID {
			GinkgoHelper()
			l := newLabel()
			createLabels(ctx, l)
			return label.ResourceID(l.Key)
		}
		// missed expects the next response to be a missed marker that maps every record
		// channel to the zero range.
		missed := func() {
			GinkgoHelper()
			res := MustSucceed(client.Receive())
			Expect(res.Missed).To(BeTrue())
			Expect(res.Frame.Empty()).To(BeTrue())
			Expect(res.MissedRanges).To(HaveLen(len(svc.Signals.Records())))
			for key := range svc.Signals.Records() {
				Expect(res.MissedRanges).To(HaveKeyWithValue(key, telem.TimeRange{}))
			}
		}

		It("Should send no missed marker to a stream that did not ask for one", func(
			ctx SpecContext,
		) {
			open(ctx, u)
			first := createLabel(ctx)
			Expect(received()).To(Equal([]resource.ID{first}))
			next := newLabel()
			set(ctx, "objects", []resource.ID{first, label.ResourceID(next.Key)})
			createLabel(ctx)
			createLabels(ctx, next)
			Expect(received()).To(Equal([]resource.ID{label.ResourceID(next.Key)}))
		}, SpecTimeout(10*time.Second))

		Context("When the stream asks for missed markers", func() {
			BeforeEach(func() { missedRequested = true })

			It("Should send a missed marker after an access change", func(
				ctx SpecContext,
			) {
				open(ctx, u)
				first := createLabel(ctx)
				Expect(received()).To(Equal([]resource.ID{first}))
				// The edit keeps the key of the policy.
				set(ctx, "objects", []resource.ID{first})
				createLabel(ctx)
				missed()
				set(ctx, "objects", []resource.ID{{Type: resource.TypeLabel}})
				back := createLabel(ctx)
				Expect(received()).To(Equal([]resource.ID{back}))
				missed()
				again := createLabel(ctx)
				Expect(received()).To(Equal([]resource.ID{again}))
			}, SpecTimeout(10*time.Second))

			It("Should send no missed marker for a change that keeps access", func(
				ctx SpecContext,
			) {
				open(ctx, u)
				set(ctx, "name", "renamed")
				first := createLabel(ctx)
				Expect(received()).To(Equal([]resource.ID{first}))
				second := createLabel(ctx)
				Expect(received()).To(Equal([]resource.ID{second}))
			}, SpecTimeout(10*time.Second))

			It("Should send a missed marker once the role of the subject changes", func(
				ctx SpecContext,
			) {
				open(ctx, u)
				other := role.Role{Name: "change-channel"}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return rbacSvc.Role.NewWriter(tx, false).Create(ctx, &other)
				})).To(Succeed())
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return userSvc.NewWriter(tx).SetRole(ctx, other.Key, u.Key)
				})).To(Succeed())
				createLabel(ctx)
				missed()
			}, SpecTimeout(10*time.Second))

			It("Should send no missed marker while a role holds many policies", func(
				ctx SpecContext,
			) {
				// The index returns the policies of a large role in no fixed order.
				for range 40 {
					MustSucceed(rbactestutil.Grant(
						ctx,
						db,
						rbacSvc,
						userSvc,
						u.Key,
						[]access.Action{access.ActionRetrieve},
						resource.ID{Type: resource.TypeLabel},
					))
				}
				open(ctx, u)
				first := createLabel(ctx)
				Expect(received()).To(Equal([]resource.ID{first}))
				second := createLabel(ctx)
				Expect(received()).To(Equal([]resource.ID{second}))
			}, SpecTimeout(10*time.Second))
		})
	})
})

// labelColor is the color of the labels that the specs create.
var labelColor = color.Ref{Variant: color.FixedRef{}}
