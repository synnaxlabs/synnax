// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package replication_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	. "github.com/synnaxlabs/synnax/pkg/service/actions/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/link"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// order returns the order of a policy, saved at the given second, to copy targets. With
// no target it takes the rule away.
func order(
	policy replication.PolicyKey,
	saved telem.TimeStamp,
	targets ...resource.ID,
) replication.Order {
	o := replication.Order{Policy: policy, Saved: saved * telem.SecondTS}
	if len(targets) > 0 {
		o.Rule = &replication.OrderRule{Targets: targets, Samples: every()}
	}
	return o
}

func follows(missing ...resource.ID) replication.ResultVariant {
	return replication.FollowsResult{Missing: missing}
}

func refused(reason string) OmegaMatcher {
	return SatisfyAll(
		BeAssignableToTypeOf(replication.RefusedResult{}),
		HaveField("Reason", ContainSubstring(reason)),
	)
}

var _ = Describe("Take", func() {
	var (
		tx gorp.Tx
		// rig and tank are folders at the top. inner is in rig.
		rig, inner, tank resource.ID
		first, second    replication.PolicyKey
	)
	BeforeEach(func(ctx SpecContext) {
		tx = DeferClose(core.DB.OpenTx())
		key := createFolder(ctx, tx, "Vibration rig", nil)
		rig = group.ResourceID(key)
		inner = group.ResourceID(createFolder(ctx, tx, "Motor", &rig))
		tank = group.ResourceID(createFolder(ctx, tx, "Tank farm", nil))
		first, second = uuid.New(), uuid.New()
	})
	allowAll := func(replication.Rule) (bool, error) { return true, nil }
	// take returns the result of each answer.
	take := func(
		ctx context.Context,
		l link.Key,
		orders ...replication.Order,
	) []replication.ResultVariant {
		GinkgoHelper()
		answers := MustSucceed(svc.NewWriter(tx).Take(ctx, replication.Orders{
			Link: l, Orders: orders, Allow: allowAll,
		}))
		results := make([]replication.ResultVariant, len(answers))
		for i, a := range answers {
			if i < len(orders) {
				Expect(a.Policy).To(Equal(orders[i].Policy))
			}
			results[i] = a.Result.Variant
		}
		return results
	}
	// targets returns the targets of the rule of each policy of the link.
	targets := func(
		ctx context.Context,
		l link.Key,
	) map[replication.PolicyKey][]resource.ID {
		GinkgoHelper()
		var rules []replication.Rule
		Expect(svc.NewRetrieve().
			Where(replication.MatchLinks(l)).
			Entries(&rules).
			Exec(ctx, tx)).To(Succeed())
		byPolicy := make(map[replication.PolicyKey][]resource.ID, len(rules))
		for _, r := range rules {
			byPolicy[r.Policy] = r.Targets
		}
		return byPolicy
	}
	type rules = map[replication.PolicyKey][]resource.ID

	It("Should make a rule with all that the order says", func(ctx SpecContext) {
		rule := replication.OrderRule{
			Everything: true,
			Targets:    []resource.ID{rig},
			Except:     []resource.ID{inner, tank},
			Samples:    reduced(10, telem.AggregationAverage),
		}
		Expect(take(ctx, plant, replication.Order{
			Policy: first, Saved: telem.SecondTS, Rule: &rule,
		})).To(HaveExactElements(follows()))
		var r replication.Rule
		Expect(svc.NewRetrieve().Entry(&r).Exec(ctx, tx)).To(Succeed())
		Expect(r).To(Equal(replication.Rule{
			Key: r.Key, Link: plant, Policy: first, Everything: true,
			Targets: rule.Targets, Except: rule.Except, Samples: rule.Samples,
		}))
		Expect(r.Key).ToNot(Equal(uuid.Nil()))
	})

	It("Should change the rule in place for a later save", func(ctx SpecContext) {
		take(ctx, plant, order(first, 1, rig))
		var before, after replication.Rule
		Expect(svc.NewRetrieve().Entry(&before).Exec(ctx, tx)).To(Succeed())
		Expect(take(ctx, plant, order(first, 2, rig, tank))).
			To(HaveExactElements(follows()))
		Expect(svc.NewRetrieve().Entry(&after).Exec(ctx, tx)).To(Succeed())
		Expect(after.Key).To(Equal(before.Key))
		Expect(after.Targets).To(Equal([]resource.ID{rig, tank}))
	})

	It("Should change nothing for an older save", func(ctx SpecContext) {
		take(ctx, plant, order(first, 2, rig))
		Expect(take(ctx, plant, order(first, 1, tank))).
			To(HaveExactElements(replication.NewerResult{}))
		Expect(targets(ctx, plant)).To(Equal(rules{first: {rig}}))
	})

	It("Should take the rule away, and not bring it back for an older save", func(
		ctx SpecContext,
	) {
		take(ctx, plant, order(first, 1, rig))
		Expect(take(ctx, plant, order(first, 3))).
			To(HaveExactElements(replication.StoppedResult{}))
		Expect(targets(ctx, plant)).To(BeEmpty())
		Expect(take(ctx, plant, order(first, 2, rig))).
			To(HaveExactElements(replication.NewerResult{}))
		Expect(targets(ctx, plant)).To(BeEmpty())
	})

	It("Should keep a rule deleted until its policy is saved again", func(
		ctx SpecContext,
	) {
		take(ctx, plant, order(first, 1, rig))
		var r replication.Rule
		Expect(svc.NewRetrieve().Entry(&r).Exec(ctx, tx)).To(Succeed())
		Expect(svc.NewWriter(tx).Delete(ctx, r.Key)).To(Succeed())
		Expect(take(ctx, plant, order(first, 1, rig))).
			To(HaveExactElements(replication.StoppedResult{}))
		Expect(targets(ctx, plant)).To(BeEmpty())
		Expect(take(ctx, plant, order(first, 2, rig))).
			To(HaveExactElements(follows()))
		Expect(targets(ctx, plant)).To(Equal(rules{first: {rig}}))
	})

	It("Should keep a rule that no order names, and say so", func(ctx SpecContext) {
		take(ctx, plant, order(first, 1, rig))
		answers := MustSucceed(svc.NewWriter(tx).Take(ctx, replication.Orders{
			Link: plant, Orders: []replication.Order{order(second, 1, tank)},
			Allow: allowAll,
		}))
		Expect(answers).To(Equal([]replication.Answer{
			{Policy: second, Result: replication.Result{Variant: follows()}},
			{
				Policy: first,
				Result: replication.Result{Variant: replication.UnlistedResult{}},
			},
		}))
		Expect(targets(ctx, plant)).To(Equal(rules{first: {rig}, second: {tank}}))
	})

	Describe("With parts that this Core does not have", func() {
		It("Should copy the others, and name those at each call", func(
			ctx SpecContext,
		) {
			goneFolder := group.ResourceID(uuid.New())
			goneChannel := channel.ResourceID(1 << 20)
			o := order(first, 1, goneFolder, rig)
			o.Rule.Except = []resource.ID{inner, goneChannel}
			for range 2 {
				Expect(take(ctx, plant, o)).
					To(HaveExactElements(follows(goneFolder, goneChannel)))
			}
			Expect(targets(ctx, plant)).To(Equal(rules{first: {rig}}))
		})

		It("Should follow with no target left, and copy nothing", func(
			ctx SpecContext,
		) {
			gone := project.ResourceID(uuid.New())
			Expect(take(ctx, plant, order(first, 1, gone))).
				To(HaveExactElements(follows(gone)))
			res := MustSucceed(svc.Resolve(ctx, tx, plant))
			Expect(res.NamesNothing).To(BeTrue())
			Expect(res.Copied).To(BeEmpty())
		})

		It("Should name a folder that was deleted since", func(ctx SpecContext) {
			take(ctx, plant, order(first, 1, rig, tank))
			Expect(core.Group.NewWriter(tx).Delete(
				ctx, MustSucceed(resource.ParseUUIDKey(tank)),
			)).To(Succeed())
			Expect(take(ctx, plant, order(first, 1, rig, tank))).
				To(HaveExactElements(follows(tank)))
			Expect(targets(ctx, plant)).To(Equal(rules{first: {rig}}))
		})
	})

	Describe("With a part of another policy", func() {
		It("Should move a part from one policy to another", func(ctx SpecContext) {
			take(ctx, plant, order(first, 1, rig), order(second, 1, tank))
			Expect(take(ctx, plant, order(first, 2, tank), order(second, 2, rig))).
				To(HaveExactElements(follows(), follows()))
			Expect(targets(ctx, plant)).To(Equal(rules{first: {tank}, second: {rig}}))
		})

		It("Should refuse the order, and do it once the part is free", func(
			ctx SpecContext,
		) {
			take(ctx, plant, order(first, 1, rig))
			Expect(take(ctx, plant, order(first, 1, rig), order(second, 1, rig))).
				To(HaveExactElements(
					Equal(follows()), refused("targets.0: another policy of this link"),
				))
			Expect(targets(ctx, plant)).To(Equal(rules{first: {rig}}))
			Expect(take(ctx, plant, order(first, 2), order(second, 1, rig))).
				To(HaveExactElements(replication.StoppedResult{}, follows()))
		})

		It("Should count the parts that it does not have in the path", func(
			ctx SpecContext,
		) {
			take(ctx, plant, order(first, 1, rig))
			gone := group.ResourceID(uuid.New())
			Expect(take(
				ctx, plant, order(first, 1, rig), order(second, 1, gone, tank, rig),
			)).To(HaveExactElements(
				Equal(follows()), refused("targets.2: another policy"),
			))
		})

		It("Should refuse an order for a part that a refused one keeps", func(
			ctx SpecContext,
		) {
			third := uuid.New()
			take(ctx, plant, order(first, 1, rig), order(second, 1, tank))
			Expect(take(
				ctx, plant,
				order(first, 1, rig), order(second, 2, rig), order(third, 1, tank),
			)).To(HaveExactElements(
				Equal(follows()),
				refused("targets.0: another policy"),
				refused("targets.0: another policy"),
			))
			Expect(targets(ctx, plant)).To(Equal(rules{first: {rig}, second: {tank}}))
		})

		It("Should refuse a second policy for everything", func(ctx SpecContext) {
			all := func(key replication.PolicyKey) replication.Order {
				o := order(key, 1)
				o.Rule = &replication.OrderRule{Everything: true, Samples: every()}
				return o
			}
			Expect(take(ctx, plant, all(first), all(second))).
				To(HaveExactElements(Equal(follows()), refused("everything: another policy")))
		})

		It("Should let the policies of two links copy one part", func(
			ctx SpecContext,
		) {
			take(ctx, plant, order(first, 1, rig))
			Expect(take(ctx, cloud, order(second, 1, rig))).
				To(HaveExactElements(follows()))
		})
	})

	DescribeTable("Should refuse an order that no rule can follow",
		func(
			ctx SpecContext,
			change func(SpecContext, *replication.OrderRule),
			reason string,
		) {
			take(ctx, plant, order(first, 1, tank))
			o := order(first, 2, rig)
			change(ctx, o.Rule)
			Expect(take(ctx, plant, o)).To(HaveExactElements(refused(reason)))
			Expect(targets(ctx, plant)).To(Equal(rules{first: {tank}}))
		},
		Entry("with a folder of colors", func(
			ctx SpecContext, r *replication.OrderRule,
		) {
			g := group.Group{Name: "Colors", Scope: resource.TypeColor}
			Expect(core.Group.NewWriter(tx).Create(ctx, &g)).To(Succeed())
			r.Targets = []resource.ID{g.ResourceID()}
		}, "targets.0: must be a folder of channels"),
		Entry("with the metrics of this Core", func(
			_ SpecContext, r *replication.OrderRule,
		) {
			r.Targets = []resource.ID{group.ResourceID(core.Metrics.Folder())}
		}, "targets.0: the metrics of a Core are never copied"),
		Entry("with a folder in the metrics of this Core", func(
			ctx SpecContext, r *replication.OrderRule,
		) {
			r.Targets = []resource.ID{group.ResourceID(createFolder(
				ctx, tx, "Disk", new(group.ResourceID(core.Metrics.Folder())),
			))}
		}, "targets.0: the metrics of a Core are never copied"),
		Entry("with a virtual channel", func(
			ctx SpecContext, r *replication.OrderRule,
		) {
			r.Targets = append(r.Targets, channel.ResourceID(createChannel(
				ctx, tx, nil, func(c *channel.Channel) { c.Virtual = true },
			)))
		}, "targets.1: "),
		Entry("with a part twice", func(_ SpecContext, r *replication.OrderRule) {
			r.Targets = []resource.ID{rig, rig}
		}, "targets.1: must not be in the list twice"),
		Entry("with an exception outside the targets", func(
			_ SpecContext, r *replication.OrderRule,
		) {
			r.Except = []resource.ID{tank}
		}, "except.0: must be inside a target of the policy"),
		Entry("with an exception that is a target", func(
			_ SpecContext, r *replication.OrderRule,
		) {
			r.Except = []resource.ID{rig}
		}, "except.0: must not be a target of the policy"),
		Entry("with an exception twice", func(
			_ SpecContext, r *replication.OrderRule,
		) {
			r.Except = []resource.ID{inner, inner}
		}, "except.1: must not be in the list twice"),
		Entry("with a link", func(_ SpecContext, r *replication.OrderRule) {
			r.Targets = append(r.Targets, link.ResourceID(plant))
		}, "targets.1: must be a project, a folder, or a channel"),
		Entry("with a malformed exception", func(
			_ SpecContext, r *replication.OrderRule,
		) {
			r.Except = []resource.ID{{Type: resource.TypeChannel, Key: "speed"}}
		}, `except.0: "speed" is not a valid channel key`),
		Entry("that names nothing", func(_ SpecContext, r *replication.OrderRule) {
			r.Targets = nil
		}, "targets: must name something to copy"),
		Entry("with a rate of zero", func(_ SpecContext, r *replication.OrderRule) {
			r.Samples = reduced(0, telem.AggregationDecimate)
		}, "samples.rate: must be above 0"),
	)

	It("Should accept an exception that a move took out of the target", func(
		ctx SpecContext,
	) {
		o := order(first, 1, rig)
		o.Rule.Except = []resource.ID{inner}
		take(ctx, plant, o)
		Expect(core.Group.NewWriter(tx).SetParent(
			ctx, nil, MustSucceed(resource.ParseUUIDKey(inner)),
		)).To(Succeed())
		o.Saved = 2 * telem.SecondTS
		o.Rule.Samples = reduced(10, telem.AggregationAverage)
		Expect(take(ctx, plant, o)).To(HaveExactElements(follows()))
	})

	It("Should follow the orders beside a malformed one", func(ctx SpecContext) {
		malformed := resource.ID{Type: resource.TypeChannel, Key: "speed"}
		Expect(take(
			ctx, plant, order(first, 1, malformed), order(second, 1, tank),
		)).To(HaveExactElements(refused("not a valid channel key"), follows()))
		Expect(targets(ctx, plant)).To(Equal(rules{second: {tank}}))
	})

	It("Should copy a part that comes back, with no new save", func(
		ctx SpecContext,
	) {
		g := group.Group{
			Key: uuid.New(), Name: "Pump room", Scope: resource.TypeChannel,
		}
		o := order(first, 1, rig, g.ResourceID())
		Expect(take(ctx, plant, o)).To(HaveExactElements(follows(g.ResourceID())))
		Expect(targets(ctx, plant)).To(Equal(rules{first: {rig}}))
		Expect(core.Group.NewWriter(tx).Create(ctx, &g)).To(Succeed())
		Expect(take(ctx, plant, o)).To(HaveExactElements(follows()))
		Expect(targets(ctx, plant)).To(Equal(rules{first: {rig, g.ResourceID()}}))
	})

	It("Should refuse a policy that another link has", func(ctx SpecContext) {
		take(ctx, plant, order(first, 1, rig))
		Expect(take(ctx, cloud, order(first, 2, tank))).
			To(HaveExactElements(refused(`Delete "Plant Core" there to use this one.`)))
		Expect(targets(ctx, cloud)).To(BeEmpty())
	})

	It("Should forget the orders of a deleted link", func(ctx SpecContext) {
		take(ctx, plant, order(first, 2, rig))
		Expect(core.Link.NewWriter(tx).Delete(ctx, plant)).To(Succeed())
		Expect(take(ctx, cloud, order(first, 1, rig))).
			To(HaveExactElements(follows()))
	})

	Describe("Allow", func() {
		It("Should refuse a rule that the other Core cannot have", func(
			ctx SpecContext,
		) {
			take(ctx, plant, order(first, 1, tank))
			var asked []replication.Rule
			answers := MustSucceed(svc.NewWriter(tx).Take(ctx, replication.Orders{
				Link: plant, Orders: []replication.Order{order(first, 2, rig)},
				Allow: func(r replication.Rule) (bool, error) {
					asked = append(asked, r)
					return false, nil
				},
			}))
			Expect(answers).To(HaveExactElements(
				HaveField("Result.Variant", refused("The user of the link")),
			))
			Expect(asked).To(HaveExactElements(
				HaveField("Targets", Equal([]resource.ID{rig})),
			))
			Expect(targets(ctx, plant)).To(Equal(rules{first: {tank}}))
		})

		It("Should not ask for an order that is done, or that ends a copy", func(
			ctx SpecContext,
		) {
			take(ctx, plant, order(first, 1, rig), order(second, 1, tank))
			answers := MustSucceed(svc.NewWriter(tx).Take(ctx, replication.Orders{
				Link:   plant,
				Orders: []replication.Order{order(first, 1, rig), order(second, 2)},
				Allow: func(replication.Rule) (bool, error) {
					return false, errors.New("asked")
				},
			}))
			Expect(answers).To(HaveExactElements(
				HaveField("Result.Variant", follows()),
				HaveField("Result.Variant", replication.StoppedResult{}),
			))
		})

		It("Should return its error", func(ctx SpecContext) {
			failure := errors.New("no answer")
			Expect(svc.NewWriter(tx).Take(ctx, replication.Orders{
				Link: plant, Orders: []replication.Order{order(first, 1, rig)},
				Allow: func(replication.Rule) (bool, error) { return false, failure },
			})).Error().To(MatchError(failure))
		})
	})

	It("Should refuse two orders for one policy", func(ctx SpecContext) {
		Expect(svc.NewWriter(tx).Take(ctx, replication.Orders{
			Link: plant, Allow: allowAll,
			Orders: []replication.Order{order(first, 1, rig), order(first, 2, tank)},
		})).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("orders: must name each policy once")),
		))
	})
})

// The specs of Take hold a transaction, and this commits its own.
var _ = Describe("Actions", func() {
	It("Should broadcast each new and changed rule as a create", func(
		ctx SpecContext,
	) {
		rec := &Recorder[replication.Key, replication.Action]{}
		DeferCleanup(svc.Actions().OnChange(rec.Record))
		policy := uuid.New()
		var stored [2]replication.Rule
		for i, samples := range []replication.Samples{
			every(), reduced(10, telem.AggregationDecimate),
		} {
			Expect(core.DB.WithTx(ctx, func(tx gorp.Tx) error {
				o := order(policy, telem.TimeStamp(i+1))
				o.Rule = &replication.OrderRule{Everything: true, Samples: samples}
				if _, err := svc.NewWriter(tx).Take(ctx, replication.Orders{
					Link: plant, Orders: []replication.Order{o},
					Allow: func(replication.Rule) (bool, error) { return true, nil },
				}); err != nil {
					return err
				}
				return svc.NewRetrieve().Entry(&stored[i]).Exec(ctx, tx)
			})).To(Succeed())
		}
		DeferCleanup(func(ctx SpecContext) {
			Expect(core.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Delete(ctx, stored[0].Key)
			})).To(Succeed())
		})
		batches := rec.Snapshot()
		Expect(batches).To(HaveLen(2))
		for i, b := range batches {
			Expect(b.Actions).To(Equal([]replication.Action{
				replication.NewCreateAction(
					replication.CreatePayload{Rule: stored[i]},
				),
			}))
		}
	})
})
