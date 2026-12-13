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
	"fmt"
	"slices"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	disttestutil "github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Access", func() {
	var (
		node     disttestutil.Node
		channels *channel.Service
		svc      *calculation.Service
	)
	BeforeEach(func(ctx SpecContext) {
		node = disttestutil.NewNode(ctx)
		statuses := MustSucceed(
			status.OpenService(ctx, status.ServiceConfig{DB: node.DB}),
		)
		DeferCleanup(func() { Expect(statuses.Close()).To(Succeed()) })
		groups := MustOpen(group.OpenService(ctx, group.ServiceConfig{
			DB:        node.DB,
			NameRules: channeltestutil.NameRules(),
		}))
		channels = MustSucceed(channel.OpenService(ctx, channel.ServiceConfig{
			Channel: node.Channel,
			TS:      node.Storage.TS,
			Framer:  node.Framer,
			DB:      node.DB,
			HostKey: node.Identity.HostKey,
			Status:  statuses,
			Group:   groups,
			AnnounceLinked: func(
				ctx context.Context,
				tx gorp.Tx,
				w channel.Writer,
				keys ...channel.Key,
			) error {
				return svc.AnnounceOutputs(ctx, tx, w, keys...)
			},
		}))
		DeferCleanup(func() { Expect(channels.Close()).To(Succeed()) })
		svc = MustSucceed(calculation.OpenService(ctx, calculation.ServiceConfig{
			DB:      node.DB,
			Channel: channels,
			Framer:  node.Framer,
		}))
		DeferCleanup(func() { Expect(svc.Close()).To(Succeed()) })
	})

	virtual := func(ctx SpecContext, name string) channel.Channel {
		GinkgoHelper()
		ch := channel.Channel{Name: name, DataType: telem.Float32T, Virtual: true}
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return channels.NewWriter(tx).Create(ctx, &ch)
		})).To(Succeed())
		return ch
	}
	// calculate creates a calculation that doubles input.
	calculate := func(ctx SpecContext, input channel.Channel) calculation.Calculation {
		GinkgoHelper()
		out := virtual(ctx, input.Name+"_doubled")
		c := calculation.Calculation{
			Output:     out.Key(),
			Expression: fmt.Sprintf("return %s * 2", input.Name),
		}
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &c)
		})).To(Succeed())
		return c
	}
	// commitOf returns the commit that write makes.
	commitOf := func(ctx SpecContext, write func(gorp.Tx) error) gorp.Commit {
		GinkgoHelper()
		var commit gorp.Commit
		disconnect := node.DB.Observe().
			OnChange(func(_ context.Context, c gorp.Commit) {
				commit = c
			})
		defer disconnect()
		Expect(node.DB.WithTx(ctx, write)).To(Succeed())
		return commit
	}
	setExpression := func(
		ctx context.Context,
		tx gorp.Tx,
		c calculation.Calculation,
		input channel.Channel,
	) error {
		_, err := svc.NewWriter(tx).Apply(
			ctx,
			c.Key,
			calculation.NewSetExpressionAction(calculation.SetExpressionPayload{Expression: fmt.Sprintf("return %s * 3", input.Name)}),
		)
		return err
	}
	// except returns a check that admits every resource but refused.
	except := func(refused ...resource.ID) func(resource.ID) bool {
		return func(id resource.ID) bool { return !slices.Contains(refused, id) }
	}

	Describe("Denied", func() {
		It("Should refuse a subject that cannot retrieve the calculation", func(
			ctx SpecContext,
		) {
			c := calculate(ctx, virtual(ctx, "denied_calc"))
			id := calculation.ResourceID(c.Key)
			denied, ok := svc.Denied(c, except(id))
			Expect(ok).To(BeTrue())
			Expect(denied).To(Equal(id))
		})

		It("Should return the first channel that the subject cannot retrieve", func(
			ctx SpecContext,
		) {
			input := virtual(ctx, "denied_input")
			c := calculate(ctx, input)
			id := channel.ResourceID(input.Key())
			denied, ok := svc.Denied(c, except(id))
			Expect(ok).To(BeTrue())
			Expect(denied).To(Equal(id))
		})

		It("Should admit a subject that can retrieve each resource", func(
			ctx SpecContext,
		) {
			c := calculate(ctx, virtual(ctx, "admitted_input"))
			_, ok := svc.Denied(c, except())
			Expect(ok).To(BeFalse())
		})
	})

	Describe("WithAllowed", func() {
		// setFrom sets the expression of c to expression from base, as a subject with
		// allowed.
		setFrom := func(
			ctx SpecContext,
			c calculation.Calculation,
			expression string,
			base *string,
			allowed func(resource.ID) bool,
		) error {
			return node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := svc.NewWriter(tx).WithAllowed(allowed).Apply(
					ctx,
					c.Key,
					calculation.NewSetExpressionAction(calculation.SetExpressionPayload{
						Expression: expression,
						Base:       base,
					}),
				)
				return err
			})
		}
		stored := func(ctx SpecContext, c calculation.Calculation) string {
			GinkgoHelper()
			var got calculation.Calculation
			Expect(svc.NewRetrieve().
				Where(calculation.MatchKeys(c.Key)).
				Entry(&got).
				Exec(ctx, node.DB)).To(Succeed())
			return got.Expression
		}

		DescribeTable("Should deny a set from a base to a subject that cannot "+
			"retrieve an input, whether or not the base matches", func(
			ctx SpecContext,
			name string,
			base func(calculation.Calculation) string,
			expression func(calculation.Calculation) string,
		) {
			input := virtual(ctx, name)
			c := calculate(ctx, input)
			b := base(c)
			denied := except(channel.ResourceID(input.Key()))
			Expect(setFrom(ctx, c, expression(c), &b, denied)).
				To(SatisfyAll(
					MatchError(access.ErrDenied),
					Not(MatchError(ContainSubstring(name))),
				))
			Expect(stored(ctx, c)).To(Equal(c.Expression))
		},
			Entry("a base that matches", "matching_base_input",
				func(c calculation.Calculation) string { return c.Expression },
				func(calculation.Calculation) string { return "return 4" },
			),
			Entry("a stale base", "stale_base_input",
				func(calculation.Calculation) string { return "return 1" },
				func(calculation.Calculation) string { return "return 4" },
			),
			Entry("a stale base with the stored expression", "same_text_input",
				func(calculation.Calculation) string { return "return 1" },
				func(c calculation.Calculation) string { return c.Expression },
			),
		)

		It("Should set the expression with no base for a subject that cannot "+
			"retrieve an input", func(ctx SpecContext) {
			input := virtual(ctx, "unbased_input")
			c := calculate(ctx, input)
			denied := except(channel.ResourceID(input.Key()))
			Expect(setFrom(ctx, c, "return 4", nil, denied)).To(Succeed())
			Expect(stored(ctx, c)).To(Equal("return 4"))
		})

		It("Should refuse a stale base with the expression to a subject that can "+
			"retrieve each resource", func(ctx SpecContext) {
			c := calculate(ctx, virtual(ctx, "readable_input"))
			Expect(
				setFrom(ctx, c, "return 4", new("return 1"), except()),
			).To(MatchError(
				calculation.ExpressionChangedError{
					Key:        c.Key,
					Expression: c.Expression,
				},
			))
			Expect(stored(ctx, c)).To(Equal(c.Expression))
		})
	})

	Describe("Readable", func() {
		It("Should admit only a subject that reads every channel", func(
			ctx SpecContext,
		) {
			input := virtual(ctx, "readable_input")
			check := svc.Readable(calculate(ctx, input))
			Expect(check(except())).To(BeTrue())
			Expect(check(except(channel.ResourceID(input.Key())))).To(BeFalse())
		})
	})

	Describe("Denial", func() {
		It("Should return the first calculation that a subject cannot read, with the "+
			"channel that it cannot retrieve", func(ctx SpecContext) {
			open, secret := virtual(ctx, "denial_open"), virtual(ctx, "denial_secret")
			first, second := calculate(ctx, open), calculate(ctx, secret)
			Expect(svc.Denial(
				ctx,
				node.DB,
				[]resource.ID{
					calculation.ResourceID(first.Key),
					calculation.ResourceID(second.Key),
				},
				except(channel.ResourceID(secret.Key())),
			)).To(MatchError(resource.DeniedError{
				ID:      calculation.ResourceID(second.Key),
				Refused: channel.ResourceID(secret.Key()),
			}))
		})

		It("Should admit a subject that reads each calculation", func(ctx SpecContext) {
			c := calculate(ctx, virtual(ctx, "denial_admitted"))
			Expect(svc.Denial(
				ctx,
				node.DB,
				[]resource.ID{calculation.ResourceID(c.Key)},
				except(),
			)).To(Succeed())
		})

		It("Should check only the ID of a calculation that does not exist", func(
			ctx SpecContext,
		) {
			missing := calculation.ResourceID(uuid.New())
			ids := []resource.ID{missing}
			Expect(svc.Denial(ctx, node.DB, ids, except())).To(Succeed())
			Expect(svc.Denial(ctx, node.DB, ids, except(missing))).To(MatchError(
				resource.DeniedError{ID: missing, Refused: missing},
			))
		})
	})

	Describe("BatchChecks", func() {
		It("Should check each batch by the calculation as that batch left it", func(
			ctx SpecContext,
		) {
			open, secret := virtual(ctx, "batch_open"), virtual(ctx, "batch_secret")
			c := calculate(ctx, open)
			commit := commitOf(ctx, func(tx gorp.Tx) error {
				if err := setExpression(ctx, tx, c, secret); err != nil {
					return err
				}
				return setExpression(ctx, tx, c, open)
			})
			batches := svc.Actions().Of(commit)
			Expect(batches).To(HaveLen(2))
			lookup := svc.BatchChecks(commit)
			reader := except(channel.ResourceID(secret.Key()))
			first := MustBeOk(lookup(c.Key, batches[0].ID))
			last := MustBeOk(lookup(c.Key, batches[1].ID))
			Expect(first(reader)).To(BeFalse())
			Expect(last(reader)).To(BeTrue())
		})

		It("Should send only the fields that a dispatch changed, with their new values",
			func(ctx SpecContext) {
				open, secret := virtual(ctx, "net_open"), virtual(ctx, "net_secret")
				c := calculate(ctx, open)
				commit := commitOf(ctx, func(tx gorp.Tx) error {
					_, err := svc.NewWriter(tx).Apply(
						ctx,
						c.Key,
						calculation.NewSetExpressionAction(calculation.SetExpressionPayload{
							Expression: "return net_secret * 2",
						}),
						calculation.NewSetExpressionAction(calculation.SetExpressionPayload{
							Expression: "return net_open * 3",
						}),
					)
					return err
				})
				batches := svc.Actions().Of(commit)
				Expect(batches).To(HaveLen(1))
				Expect(batches[0].Actions).To(Equal([]calculation.Action{
					calculation.NewSetExpressionAction(calculation.SetExpressionPayload{
						Expression: "return net_open * 3",
					}),
				}))
				check := MustBeOk(svc.BatchChecks(commit)(c.Key, batches[0].ID))
				Expect(check(except(channel.ResourceID(secret.Key())))).To(BeTrue())
			})

		It("Should send no base of a set of the expression", func(ctx SpecContext) {
			open, secret := virtual(ctx, "base_open"), virtual(ctx, "base_secret")
			c := calculate(ctx, secret)
			expression := fmt.Sprintf("return %s * 3", open.Name)
			commit := commitOf(ctx, func(tx gorp.Tx) error {
				_, err := svc.NewWriter(tx).Apply(
					ctx,
					c.Key,
					calculation.NewSetExpressionAction(calculation.SetExpressionPayload{
						Expression: expression,
						Base:       &c.Expression,
					}),
				)
				return err
			})
			batches := svc.Actions().Of(commit)
			Expect(batches).To(HaveLen(1))
			Expect(batches[0].Actions).To(Equal([]calculation.Action{
				calculation.NewSetExpressionAction(calculation.SetExpressionPayload{
					Expression: expression,
				}),
				calculation.NewSetAction(calculation.SetPayload{
					Path:  []string{"reads"},
					Value: []channel.Key{open.Key()},
				}),
				calculation.NewSetAction(calculation.SetPayload{
					Path:  []string{"primary"},
					Value: open.Key(),
				}),
			}))
			check := MustBeOk(svc.BatchChecks(commit)(c.Key, batches[0].ID))
			Expect(check(except(channel.ResourceID(secret.Key())))).To(BeTrue())
		})

		DescribeTable(
			"Should send a batch that turns the old record into the stored one",
			func(
				ctx SpecContext,
				name string,
				acts func(
					input channel.Channel,
					c calculation.Calculation,
				) []calculation.Action,
			) {
				input := virtual(ctx, name)
				c := calculate(ctx, input)
				commit := commitOf(ctx, func(tx gorp.Tx) error {
					_, err := svc.NewWriter(tx).Apply(ctx, c.Key, acts(input, c)...)
					return err
				})
				batches := svc.Actions().Of(commit)
				Expect(batches).To(HaveLen(1))
				var stored calculation.Calculation
				Expect(svc.NewRetrieve().
					Where(calculation.MatchOutputs(c.Output)).
					Entry(&stored).
					Exec(ctx, node.DB)).To(Succeed())
				Expect(calculation.Reduce(c, batches[0].Actions...)).To(Equal(stored))
			},
			Entry("several sets of the expression", "net_several",
				func(
					input channel.Channel,
					_ calculation.Calculation,
				) []calculation.Action {
					return []calculation.Action{
						calculation.NewSetExpressionAction(
							calculation.SetExpressionPayload{
								Expression: "return 1",
							},
						),
						calculation.NewSetExpressionAction(
							calculation.SetExpressionPayload{
								Expression: fmt.Sprintf("return %s * 3", input.Name),
							},
						),
					}
				},
			),
			Entry("the expression with the operations", "net_operations",
				func(
					input channel.Channel,
					_ calculation.Calculation,
				) []calculation.Action {
					return []calculation.Action{
						calculation.NewSetExpressionAction(
							calculation.SetExpressionPayload{
								Expression: fmt.Sprintf("return %s * 4", input.Name),
							},
						),
						calculation.NewSetAction(calculation.SetPayload{
							Path: []string{"operations"},
							Value: []calculation.Operation{{
								Variant: calculation.AvgOperation{
									Window: calculation.Window{Duration: telem.Second},
								},
							}},
						}),
					}
				},
			),
			Entry("a new primary", "net_new_primary",
				func(
					input channel.Channel,
					_ calculation.Calculation,
				) []calculation.Action {
					return []calculation.Action{
						calculation.NewSetAction(calculation.SetPayload{
							Path:  []string{"primary"},
							Value: input.Key(),
						}),
					}
				},
			),
			Entry("a set of the expression with a base", "net_base",
				func(
					input channel.Channel,
					c calculation.Calculation,
				) []calculation.Action {
					return []calculation.Action{
						calculation.NewSetExpressionAction(
							calculation.SetExpressionPayload{
								Expression: fmt.Sprintf("return %s * 5", input.Name),
								Base:       &c.Expression,
							},
						),
					}
				},
			),
		)

		It("Should send a set of a new primary, and the primary that the save picks "+
			"after the fields that the dispatch changed", func(ctx SpecContext) {
			first, second := virtual(ctx, "net_first"), virtual(ctx, "net_second")
			out := virtual(ctx, "net_primary")
			c := calculation.Calculation{
				Output:     out.Key(),
				Expression: "return net_first + net_second",
			}
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Create(ctx, &c)
			})).To(Succeed())
			Expect(c.Primary).To(Equal(new(first.Key())))
			apply := func(act calculation.Action) []calculation.Action {
				GinkgoHelper()
				commit := commitOf(ctx, func(tx gorp.Tx) error {
					_, err := svc.NewWriter(tx).Apply(ctx, c.Key, act)
					return err
				})
				batches := svc.Actions().Of(commit)
				Expect(batches).To(HaveLen(1))
				return batches[0].Actions
			}
			set := func(key channel.Key) calculation.Action {
				return calculation.NewSetAction(calculation.SetPayload{
					Path:  []string{"primary"},
					Value: key,
				})
			}
			remove := calculation.NewRemoveAction(calculation.RemovePayload{
				Key: "primary",
			})
			Expect(apply(set(second.Key()))).
				To(Equal([]calculation.Action{set(second.Key())}))
			Expect(apply(remove)).
				To(Equal([]calculation.Action{remove, set(first.Key())}))
			constant := calculation.NewSetExpressionAction(
				calculation.SetExpressionPayload{Expression: "return 1.0"},
			)
			Expect(apply(constant)).To(Equal([]calculation.Action{
				constant,
				calculation.NewSetAction(calculation.SetPayload{
					Path:  []string{"reads"},
					Value: []channel.Key{},
				}),
				remove,
			}))
		})

		It("Should send a set of the reads and the primary that a new expression "+
			"changed after the changed fields", func(ctx SpecContext) {
			before, after := virtual(ctx, "net_before"), virtual(ctx, "net_after")
			c := calculate(ctx, before)
			commit := commitOf(ctx, func(tx gorp.Tx) error {
				return setExpression(ctx, tx, c, after)
			})
			batches := svc.Actions().Of(commit)
			Expect(batches).To(HaveLen(1))
			Expect(batches[0].Actions).To(Equal([]calculation.Action{
				calculation.NewSetExpressionAction(calculation.SetExpressionPayload{
					Expression: "return net_after * 3",
				}),
				calculation.NewSetAction(calculation.SetPayload{
					Path:  []string{"reads"},
					Value: []channel.Key{after.Key()},
				}),
				calculation.NewSetAction(calculation.SetPayload{
					Path:  []string{"primary"},
					Value: after.Key(),
				}),
			}))
		})

		It("Should send an empty batch for a dispatch that changes nothing, so its "+
			"sender receives its echo", func(ctx SpecContext) {
			input := virtual(ctx, "net_same")
			c := calculate(ctx, input)
			commit := commitOf(ctx, func(tx gorp.Tx) error {
				_, err := svc.NewWriter(tx).Apply(
					ctx,
					c.Key,
					calculation.NewSetExpressionAction(calculation.SetExpressionPayload{
						Expression: c.Expression,
					}),
				)
				return err
			})
			batches := svc.Actions().Of(commit)
			Expect(batches).To(HaveLen(1))
			Expect(batches[0].Actions).To(BeEmpty())
		})

		It("Should hold no check of a batch that the commit did not attach", func(
			ctx SpecContext,
		) {
			c := calculate(ctx, virtual(ctx, "batch_absent"))
			other := virtual(ctx, "batch_other")
			commit := commitOf(ctx, func(tx gorp.Tx) error {
				return setExpression(ctx, tx, c, other)
			})
			_, ok := svc.BatchChecks(commit)(c.Key, 1<<40)
			Expect(ok).To(BeFalse())
		})
	})

	Describe("ChannelBatchChecks", func() {
		It("Should check the announce of an output by its calculation and leave every "+
			"other batch of the commit to its channel", func(ctx SpecContext) {
			input := virtual(ctx, "announce_input")
			output := virtual(ctx, "announce_output")
			renamed := virtual(ctx, "announce_renamed")
			c := calculation.Calculation{
				Output:     output.Key(),
				Expression: fmt.Sprintf("return %s * 2", input.Name),
			}
			commit := commitOf(ctx, func(tx gorp.Tx) error {
				if err := svc.NewWriter(tx).Create(ctx, &c); err != nil {
					return err
				}
				return channels.NewWriter(tx).
					Rename(ctx, renamed.Key(), "announce_renamed_2", false)
			})
			lookup := svc.ChannelBatchChecks(commit)
			var announce, rename func(func(resource.ID) bool) bool
			for _, b := range channels.Actions().Of(commit) {
				check := MustBeOk(lookup(b.Key, b.ID))
				switch b.Key {
				case output.Key():
					announce = check
				case renamed.Key():
					rename = check
				}
			}
			Expect(announce).ToNot(BeNil())
			Expect(announce(except())).To(BeTrue())
			Expect(announce(except(channel.ResourceID(input.Key())))).To(BeFalse())
			Expect(rename).To(BeNil())
		})

		It("Should leave each batch of a commit with no announce to its channel", func(
			ctx SpecContext,
		) {
			ch := virtual(ctx, "announce_none")
			commit := commitOf(ctx, func(tx gorp.Tx) error {
				return channels.NewWriter(tx).
					Rename(ctx, ch.Key(), "announce_none_2", false)
			})
			batches := channels.Actions().Of(commit)
			Expect(batches).To(HaveLen(1))
			check := MustBeOk(svc.ChannelBatchChecks(commit)(ch.Key(), batches[0].ID))
			Expect(check).To(BeNil())
		})
	})

	Describe("DeleteChecks", func() {
		It("Should admit only a subject that read the deleted calculation", func(
			ctx SpecContext,
		) {
			input := virtual(ctx, "delete_input")
			c := calculate(ctx, input)
			commit := commitOf(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Delete(ctx, c.Key)
			})
			check := MustBeOk(svc.DeleteChecks(commit)(c.Key))
			Expect(check(except())).To(BeTrue())
			Expect(check(except(channel.ResourceID(input.Key())))).To(BeFalse())
			Expect(check(except(calculation.ResourceID(c.Key)))).To(BeFalse())
		})

		It("Should hold no check of a calculation that the commit did not delete", func(
			ctx SpecContext,
		) {
			c := calculate(ctx, virtual(ctx, "delete_kept"))
			other := calculate(ctx, virtual(ctx, "delete_other"))
			commit := commitOf(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Delete(ctx, other.Key)
			})
			_, ok := svc.DeleteChecks(commit)(c.Key)
			Expect(ok).To(BeFalse())
		})
	})
})
