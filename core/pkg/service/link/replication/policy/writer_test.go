// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package policy_test

import (
	"context"
	"math"
	"slices"
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	. "github.com/synnaxlabs/synnax/pkg/service/actions/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication/policy"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
	"github.com/synnaxlabs/x/validate"
)

func beInvalid(message string) OmegaMatcher {
	return SatisfyAll(
		MatchError(validate.ErrValidation), MatchError(ContainSubstring(message)),
	)
}

func allSamples() replication.Samples {
	return replication.Samples{Variant: replication.AllSamples{}}
}

func reduced(rate telem.Rate, aggregation telem.Aggregation) replication.Samples {
	return replication.Samples{Variant: replication.ReducedSamples{
		Rate: rate, Aggregation: aggregation,
	}}
}

func averages() replication.Samples {
	return reduced(10, telem.AggregationAverage)
}

func set(path string, value any) policy.Action {
	return policy.NewSetAction(
		policy.SetPayload{Path: []string{path}, Value: value},
	)
}

// of returns a policy that copies targets from the Core, or everything with none.
func of(from uuid.UUID, targets ...resource.ID) policy.Policy {
	return policy.Policy{
		Cores: []policy.Source{{
			Core: from, Everything: len(targets) == 0, Targets: targets,
		}},
		Samples: allSamples(),
	}
}

var _ = Describe("Writer", func() {
	var (
		tx     gorp.Tx
		writer policy.Writer
		// plant and bench are linked Cores. rig and tank are folders on them.
		plant, bench uuid.UUID
		rig, tank    resource.ID
	)
	BeforeEach(func() {
		tx = DeferClose(core.DB.OpenTx())
		writer = svc.NewWriter(tx)
		plant, bench = uuid.New(), uuid.New()
		rig, tank = group.ResourceID(uuid.New()), group.ResourceID(uuid.New())
	})
	create := func(ctx context.Context, p policy.Policy) policy.Policy {
		GinkgoHelper()
		policies := []policy.Policy{p}
		Expect(writer.CreateMany(ctx, &policies)).To(Succeed())
		return policies[0]
	}
	// orders returns what policies ask of core. The store can also hold policies that
	// other specs deleted.
	orders := func(
		ctx context.Context,
		core uuid.UUID,
		policies ...policy.Policy,
	) []replication.Order {
		GinkgoHelper()
		return lo.Filter(
			MustSucceed(svc.Orders(ctx, tx, core)),
			func(o replication.Order, _ int) bool {
				return slices.ContainsFunc(policies, func(p policy.Policy) bool {
					return p.Key == o.Policy
				})
			},
		)
	}
	refuse := func(ctx context.Context, p policy.Policy, reason string) {
		GinkgoHelper()
		Expect(writer.CreateMany(ctx, &[]policy.Policy{p})).To(beInvalid(reason))
	}
	retrieve := func(ctx context.Context, key policy.Key) (p policy.Policy) {
		GinkgoHelper()
		Expect(svc.NewRetrieve().
			Where(policy.MatchKeys(key)).
			Entry(&p).
			Exec(ctx, tx)).To(Succeed())
		return p
	}

	Describe("CreateMany", func() {
		It("Should store each policy with a key and the time of its save", func(
			ctx SpecContext,
		) {
			before := telem.Now()
			policies := []policy.Policy{of(plant, rig), of(bench)}
			Expect(writer.CreateMany(ctx, &policies)).To(Succeed())
			for _, p := range policies {
				Expect(p.Key).ToNot(Equal(uuid.Nil()))
				Expect(p.Saved).To(BeNumerically(">=", before))
				Expect(retrieve(ctx, p.Key)).To(Equal(p))
			}
		})

		It("Should save a policy again after the delete of its key", func(
			ctx SpecContext,
		) {
			p := create(ctx, of(plant))
			Expect(writer.Delete(ctx, p.Key)).To(Succeed())
			again := create(ctx, p)
			Expect(again.Saved).To(BeNumerically(">", p.Saved))
			Expect(orders(ctx, plant, p)).To(HaveExactElements(SatisfyAll(
				HaveField("Policy", p.Key), HaveField("Rule", Not(BeNil())),
			)))
		})

		It("Should return a validation error for a key that is in use", func(
			ctx SpecContext,
		) {
			p := of(bench)
			p.Key = create(ctx, of(plant)).Key
			Expect(writer.CreateMany(ctx, &[]policy.Policy{p})).
				To(MatchError(validate.ErrValidation))
		})
	})

	DescribeTable("Should refuse a policy on its own",
		func(ctx SpecContext, change func(*policy.Policy), reason string) {
			p := of(plant, rig)
			change(&p)
			refuse(ctx, p, reason)
			stored := create(ctx, of(bench))
			change(&p)
			Expect(writer.Apply(
				ctx, stored.Key,
				set("cores", p.Cores), set("samples", p.Samples),
			)).To(beInvalid(reason))
			Expect(retrieve(ctx, stored.Key)).To(Equal(stored))
		},
		Entry("that names no Core", func(p *policy.Policy) {
			p.Cores = []policy.Source{}
		}, "cores: must name a Core"),
		Entry("that names this Core", func(p *policy.Policy) {
			p.Cores[0].Core = core.ClusterKey
		}, "cores.0.core: must be another Core"),
		Entry("that names a Core twice", func(p *policy.Policy) {
			p.Cores = []policy.Source{p.Cores[0], p.Cores[0]}
		}, "cores.1.core: must not be in the list twice"),
		Entry("that names nothing of a Core", func(p *policy.Policy) {
			p.Cores[0].Targets = nil
		}, "cores.0.targets: must name something to copy"),
		Entry("that names a target twice", func(p *policy.Policy) {
			p.Cores[0].Targets = []resource.ID{p.Cores[0].Targets[0]}
			p.Cores[0].Targets = append(p.Cores[0].Targets, p.Cores[0].Targets[0])
		}, "cores.0.targets.1: must not be in the list twice"),
		Entry("that names a malformed target", func(p *policy.Policy) {
			p.Cores[0].Targets = []resource.ID{{
				Type: resource.TypeChannel, Key: "speed",
			}}
		}, `cores.0.targets.0: "speed" is not a valid channel key`),
		Entry("with an exception that is a target", func(p *policy.Policy) {
			p.Cores[0].Except = []resource.ID{p.Cores[0].Targets[0]}
		}, "cores.0.except.0: must be named only once"),
	)

	DescribeTable("Should refuse a rate that gives no slots",
		func(ctx SpecContext, rate telem.Rate, aggregation telem.Aggregation) {
			p := of(plant)
			p.Samples = reduced(rate, aggregation)
			refuse(ctx, p, "samples.rate: ")
		},
		Entry("of zero", telem.Rate(0), telem.AggregationDecimate),
		Entry("below zero", telem.Rate(-1), telem.AggregationAverage),
		Entry("that is no number", telem.Rate(math.NaN()), telem.AggregationMinMax),
		Entry("without end", telem.Rate(math.Inf(1)), telem.AggregationAverage),
		Entry("above one a nanosecond", 2*telem.MaxRate, telem.AggregationAverage),
		Entry("below one a lifetime", telem.Rate(1e-12), telem.AggregationMinMax),
	)

	It("Should save later than before when the clock goes back", func(
		ctx SpecContext,
	) {
		clock := timetestutil.NewClock(time.Unix(1_000_000, 0))
		db := DeferClose(gorp.Wrap(memkv.New()))
		s := MustOpen(policy.OpenService(ctx, policy.ServiceConfig{
			DB: db, ClusterKey: core.ClusterKey, Link: core.Link, Status: core.Status,
			Clock: clock,
		}))
		ownTx := DeferClose(db.OpenTx())
		w := s.NewWriter(ownTx)
		policies := []policy.Policy{of(plant)}
		Expect(w.CreateMany(ctx, &policies)).To(Succeed())
		key, first := policies[0].Key, policies[0].Saved
		Expect(first).To(Equal(telem.NewTimeStamp(clock.Now())))
		saved := func() telem.TimeStamp {
			GinkgoHelper()
			orders := MustSucceed(s.Orders(ctx, ownTx, plant))
			Expect(orders).To(HaveLen(1))
			return orders[0].Saved
		}
		clock.Advance(-time.Hour)
		Expect(w.Apply(ctx, key, set("samples", averages()))).To(Succeed())
		Expect(saved()).To(Equal(first + 1))
		Expect(w.Delete(ctx, key)).To(Succeed())
		Expect(saved()).To(Equal(first + 2))
		Expect(w.CreateMany(ctx, &policies)).To(Succeed())
		Expect(saved()).To(Equal(first + 3))
	})

	It("Should refuse an edit to a rate of zero", func(ctx SpecContext) {
		p := create(ctx, of(plant))
		Expect(writer.Apply(
			ctx, p.Key, set("samples", reduced(0, telem.AggregationAverage)),
		)).To(beInvalid("samples.rate: "))
		Expect(retrieve(ctx, p.Key)).To(Equal(p))
	})

	Describe("With another policy", func() {
		It("Should refuse a part that the other copies", func(ctx SpecContext) {
			create(ctx, of(plant, rig, tank))
			refuse(ctx, of(plant, tank),
				"cores.0.targets.0: another policy already copies this part")
		})

		It("Should name the part of the second Core that the other copies", func(
			ctx SpecContext,
		) {
			create(ctx, of(plant, tank))
			p := of(uuid.New(), rig)
			p.Cores = append(p.Cores, of(plant, rig, tank).Cores...)
			refuse(ctx, p,
				"cores.1.targets.1: another policy already copies this part")
		})

		It("Should refuse everything of one Core a second time", func(
			ctx SpecContext,
		) {
			create(ctx, of(plant))
			refuse(ctx, of(plant),
				"cores.0.everything: another policy already copies this part")
		})

		It("Should refuse a second policy for every Core", func(ctx SpecContext) {
			every := policy.Policy{Every: true, Samples: allSamples()}
			create(ctx, every)
			refuse(ctx, every, "every: another policy already copies every Core")
		})

		It("Should refuse every Core beside everything of one", func(
			ctx SpecContext,
		) {
			every := policy.Policy{Every: true, Samples: allSamples()}
			create(ctx, of(plant))
			refuse(ctx, every,
				"every: another policy already copies everything of one Core")
			every.Cores = []policy.Source{{Core: plant, Targets: []resource.ID{rig}}}
			create(ctx, every)
		})

		It("Should accept a part inside everything, and the part of another Core",
			func(ctx SpecContext) {
				create(ctx, of(plant))
				create(ctx, of(plant, rig))
				create(ctx, of(bench, rig))
			})
	})

	Describe("Apply", func() {
		It("Should change the policy and the time of its save", func(
			ctx SpecContext,
		) {
			p := create(ctx, of(plant))
			Expect(writer.Apply(ctx, p.Key, set("samples", averages()))).
				To(Succeed())
			changed := retrieve(ctx, p.Key)
			Expect(changed.Samples).To(Equal(averages()))
			Expect(changed.Saved).To(BeNumerically(">", p.Saved))
		})

		It("Should return ErrNotFound for a key with no policy", func(
			ctx SpecContext,
		) {
			Expect(writer.Apply(ctx, uuid.New(), set("samples", averages()))).
				To(MatchError(query.ErrNotFound))
		})

		DescribeTable("Should refuse an action that only the Core sends",
			func(ctx SpecContext, action policy.Action) {
				p := create(ctx, of(plant))
				Expect(writer.Apply(ctx, p.Key, action)).
					To(MatchError(validate.ErrValidation))
				Expect(retrieve(ctx, p.Key)).To(Equal(p))
			},
			Entry("a create", policy.NewCreateAction(policy.CreatePayload{})),
			Entry("the time of a save",
				policy.NewSavedAction(policy.SavedPayload{Saved: 1})),
		)
	})

	Describe("Delete", func() {
		It("Should leave the other policies readable, and a new one possible", func(
			ctx SpecContext,
		) {
			p, kept := create(ctx, of(plant)), create(ctx, of(bench))
			Expect(writer.Delete(ctx, p.Key)).To(Succeed())
			Expect(retrieve(ctx, kept.Key)).To(Equal(kept))
			added := create(ctx, of(plant, rig))
			var all []policy.Policy
			Expect(svc.NewRetrieve().Entries(&all).Exec(ctx, tx)).To(Succeed())
			Expect(all).To(ConsistOf(kept, added))
		})

		It("Should delete the policies, and ignore a key with none", func(
			ctx SpecContext,
		) {
			p, kept := create(ctx, of(plant)), create(ctx, of(bench))
			for range 2 {
				Expect(writer.Delete(ctx, p.Key, uuid.New())).To(Succeed())
			}
			var left []policy.Policy
			Expect(svc.NewRetrieve().Entries(&left).Exec(ctx, tx)).To(Succeed())
			Expect(left).To(Equal([]policy.Policy{kept}))
		})
	})

	Describe("Orders", func() {
		It("Should ask each Core for its part, and name each other policy", func(
			ctx SpecContext,
		) {
			p := of(plant, rig, tank)
			p.Cores[0].Except = []resource.ID{channel.ResourceID(1)}
			p = create(ctx, p)
			gone := create(ctx, of(bench))
			Expect(writer.Delete(ctx, gone.Key)).To(Succeed())
			Expect(orders(ctx, plant, p, gone)).To(HaveExactElements(
				Equal(replication.Order{
					Policy: p.Key, Saved: p.Saved, Rule: &replication.OrderRule{
						Targets: p.Cores[0].Targets,
						Except:  p.Cores[0].Except,
						Samples: p.Samples,
					},
				}),
				SatisfyAll(
					HaveField("Policy", gone.Key),
					HaveField("Saved", BeNumerically(">", gone.Saved)),
					HaveField("Rule", BeNil()),
				),
			))
			Expect(orders(ctx, bench, p, gone)).
				To(HaveEach(HaveField("Rule", BeNil())))
		})

		It("Should ask a Core for what every Core gives, or for its own part", func(
			ctx SpecContext,
		) {
			p := policy.Policy{Every: true, Samples: averages()}
			p.Cores = []policy.Source{{Core: plant, Targets: []resource.ID{rig}}}
			p = create(ctx, p)
			Expect(orders(ctx, plant, p)).To(HaveExactElements(
				HaveField("Rule", Equal(&replication.OrderRule{
					Targets: []resource.ID{rig}, Samples: averages(),
				})),
			))
			Expect(orders(ctx, bench, p)).To(HaveExactElements(
				HaveField("Rule", Equal(&replication.OrderRule{
					Everything: true, Samples: averages(),
				})),
			))
		})
	})
})

// The specs of Writer hold a transaction, and this commits its own.
var _ = Describe("Actions", func() {
	It("Should broadcast a create, and each change with its time", func(
		ctx SpecContext,
	) {
		rec := &Recorder[policy.Key, policy.Action]{}
		DeferCleanup(svc.Actions().OnChange(rec.Record))
		policies := []policy.Policy{of(uuid.New())}
		write := func(f func(policy.Writer) error) {
			GinkgoHelper()
			Expect(core.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return f(svc.NewWriter(tx).WithDispatchKey("client"))
			})).To(Succeed())
		}
		write(func(w policy.Writer) error { return w.CreateMany(ctx, &policies) })
		p := policies[0]
		DeferCleanup(func(ctx SpecContext) {
			write(func(w policy.Writer) error { return w.Delete(ctx, p.Key) })
		})
		write(func(w policy.Writer) error {
			return w.Apply(ctx, p.Key, set("samples", averages()))
		})
		var stored policy.Policy
		Expect(svc.NewRetrieve().
			Where(policy.MatchKeys(p.Key)).
			Entry(&stored).
			Exec(ctx, core.DB)).To(Succeed())
		batches := rec.Snapshot()
		Expect(batches).To(HaveLen(2))
		Expect(batches[0].Actions).To(Equal([]policy.Action{
			policy.NewCreateAction(policy.CreatePayload{Policy: p}),
		}))
		Expect(batches[1].Actions).To(Equal([]policy.Action{
			set("samples", averages()),
			policy.NewSavedAction(policy.SavedPayload{Saved: stored.Saved}),
		}))
	})
})
