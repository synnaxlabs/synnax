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
	"strconv"
	"strings"
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/link"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication/policy"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication/runtime/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Run", func() {
	// bench makes copies, and plant keeps them.
	var plant, bench testutil.Core
	BeforeEach(func(ctx SpecContext) {
		plant = testutil.Serve(ctx, "Plant Core")
		bench = testutil.Serve(ctx, "Test bench")
	})
	eventually := func(f any) AsyncAssertion {
		GinkgoHelper()
		return Eventually(f).WithTimeout(30 * time.Second)
	}
	write := func(
		ctx context.Context,
		c testutil.Core,
		f func(policy.Writer) error,
	) {
		GinkgoHelper()
		Expect(c.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return f(c.ReplicationPolicy.NewWriter(tx))
		})).To(Succeed())
	}
	save := func(
		ctx context.Context,
		c testutil.Core,
		p policy.Policy,
	) policy.Policy {
		GinkgoHelper()
		policies := []policy.Policy{p}
		write(ctx, c, func(w policy.Writer) error {
			return w.CreateMany(ctx, &policies)
		})
		return policies[0]
	}
	createFolder := func(ctx context.Context, name string) resource.ID {
		GinkgoHelper()
		g := group.Group{Name: name, Scope: resource.TypeChannel}
		Expect(bench.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return bench.Group.NewWriter(tx).Create(ctx, &g)
		})).To(Succeed())
		return g.ResourceID()
	}
	// copied returns what the rules of the link l of c copy, by policy. The zero ID
	// stands for everything.
	copied := func(
		ctx context.Context,
		c testutil.Core,
		l link.Key,
	) func() (map[policy.Key][]resource.ID, error) {
		return func() (map[policy.Key][]resource.ID, error) {
			var rules []replication.Rule
			if err := c.Replication.NewRetrieve().
				Where(replication.MatchLinks(l)).
				Entries(&rules).
				Exec(ctx, c.DB); err != nil {
				return nil, err
			}
			return lo.SliceToMap(rules, func(r replication.Rule) (
				policy.Key, []resource.ID,
			) {
				if r.Everything {
					return r.Policy, []resource.ID{{}}
				}
				return r.Policy, r.Targets
			}), nil
		}
	}
	type copies = map[policy.Key][]resource.ID
	everything := []resource.ID{{}}
	// shown returns the status of the policies on the link l of c, if any.
	shown := func(
		ctx context.Context,
		c testutil.Core,
		l link.Key,
	) func() ([]status.Status[policy.Details], error) {
		return func() (found []status.Status[policy.Details], err error) {
			err = c.Status.NewRetrieve[policy.Details]().
				WherePrefix("replication_policies:"+l.String()).
				Entries(&found).
				Exec(ctx, c.DB)
			return found, err
		}
	}
	says := func(v status.Variant, message, description string) OmegaMatcher {
		return HaveExactElements(SatisfyAll(
			HaveField("Variant", v),
			HaveField("Message", message),
			HaveField("Description", ContainSubstring(description)),
		))
	}
	follows := says(status.VariantSuccess, "Follows the policies", "")
	// lookAgain makes c deliver now, in place of within a minute.
	lookAgain := func(ctx context.Context, c testutil.Core, l link.Key) {
		GinkgoHelper()
		handle := "again_" + strings.ReplaceAll(uuid.New().String(), "-", "_")
		Expect(c.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return c.Link.NewWriter(tx).Apply(ctx, l, link.NewSetAction(
				link.SetPayload{Path: []string{"handle"}, Value: handle},
			))
		})).To(Succeed())
	}

	It("Should bring a policy to a Core that is linked after the save", func(
		ctx SpecContext,
	) {
		every := save(ctx, plant, policy.Policy{Every: true, Samples: allSamples()})
		rig := createFolder(ctx, "Vibration rig")
		some := save(ctx, plant, of(bench.ClusterKey, rig))
		l := plant.Pair(ctx, bench)
		eventually(copied(ctx, bench, l.There)).
			Should(Equal(copies{every.Key: everything, some.Key: {rig}}))
		eventually(shown(ctx, plant, l.Here)).Should(follows)
		Expect(shown(ctx, plant, l.Here)()).To(HaveExactElements(SatisfyAll(
			HaveField("Name", "Test bench"),
			HaveField("Details.Link", l.Here),
			HaveField("Details.Waiting", BeZero()),
		)))
	})

	It("Should bring a Core only its own part of the policies", func(
		ctx SpecContext,
	) {
		l := plant.Pair(ctx, bench)
		rig, tank := createFolder(ctx, "Vibration rig"), createFolder(ctx, "Tank farm")
		motor := group.Group{Name: "Motor", Scope: resource.TypeChannel, Parent: &rig}
		Expect(bench.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return bench.Group.NewWriter(tx).Create(ctx, &motor)
		})).To(Succeed())
		every := policy.Policy{Every: true, Samples: averages()}
		every.Cores = of(bench.ClusterKey, rig).Cores
		every.Cores[0].Except = []resource.ID{motor.ResourceID()}
		every = save(ctx, plant, every)
		save(ctx, plant, of(uuid.New(), rig))
		last := save(ctx, plant, of(bench.ClusterKey, tank))
		eventually(copied(ctx, bench, l.There)).
			Should(Equal(copies{every.Key: {rig}, last.Key: {tank}}))
		var rules []replication.Rule
		Expect(bench.Replication.NewRetrieve().Entries(&rules).Exec(ctx, bench.DB)).
			To(Succeed())
		Expect(rules).To(ConsistOf(
			HaveField("Policy", last.Key),
			SatisfyAll(
				HaveField("Policy", every.Key),
				HaveField("Everything", BeFalse()),
				HaveField("Except", Equal(every.Cores[0].Except)),
				HaveField("Samples", averages()),
			),
		))
		eventually(shown(ctx, plant, l.Here)).Should(follows)
	})

	It("Should bring each change and delete of a policy", func(ctx SpecContext) {
		l := plant.Pair(ctx, bench)
		rig, tank := createFolder(ctx, "Vibration rig"), createFolder(ctx, "Tank farm")
		p := save(ctx, plant, of(bench.ClusterKey, rig))
		eventually(copied(ctx, bench, l.There)).Should(Equal(copies{p.Key: {rig}}))
		write(ctx, plant, func(w policy.Writer) error {
			return w.Apply(ctx, p.Key, set("cores", of(bench.ClusterKey, tank).Cores))
		})
		eventually(copied(ctx, bench, l.There)).Should(Equal(copies{p.Key: {tank}}))
		write(ctx, plant, func(w policy.Writer) error { return w.Delete(ctx, p.Key) })
		eventually(copied(ctx, bench, l.There)).Should(BeEmpty())
		eventually(shown(ctx, plant, l.Here)).Should(BeEmpty())
	})

	It("Should replace a policy by another one while the line is cut", func(
		ctx SpecContext,
	) {
		l := plant.Pair(ctx, bench)
		rig := createFolder(ctx, "Vibration rig")
		old := save(ctx, plant, of(bench.ClusterKey, rig))
		eventually(copied(ctx, bench, l.There)).Should(Equal(copies{old.Key: {rig}}))
		l.Cut()
		write(ctx, plant, func(w policy.Writer) error { return w.Delete(ctx, old.Key) })
		replaced := save(ctx, plant, of(bench.ClusterKey, rig))
		eventually(shown(ctx, plant, l.Here)).Should(says(
			status.VariantWarning, "Not delivered yet",
			"1 policy waits for the link to Test bench",
		))
		Expect(shown(ctx, plant, l.Here)()).To(HaveExactElements(
			HaveField("Details.Waiting", BeEquivalentTo(1)),
		))
		Expect(copied(ctx, bench, l.There)()).To(Equal(copies{old.Key: {rig}}))
		l.Restore()
		eventually(copied(ctx, bench, l.There)).
			Should(Equal(copies{replaced.Key: {rig}}))
		eventually(shown(ctx, plant, l.Here)).Should(follows)
	})

	It("Should keep a rule deleted that a person deleted on the other Core", func(
		ctx SpecContext,
	) {
		l := plant.Pair(ctx, bench)
		p := save(ctx, plant, of(bench.ClusterKey))
		eventually(copied(ctx, bench, l.There)).
			Should(Equal(copies{p.Key: everything}))
		var rule replication.Rule
		Expect(bench.Replication.NewRetrieve().Entry(&rule).Exec(ctx, bench.DB)).
			To(Succeed())
		Expect(bench.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return bench.Replication.NewWriter(tx).Delete(ctx, rule.Key)
		})).To(Succeed())
		lookAgain(ctx, plant, l.Here)
		eventually(shown(ctx, plant, l.Here)).Should(says(
			status.VariantWarning, "Stopped on Test bench",
			"A person deleted the rules of 1 policy there.",
		))
		Expect(copied(ctx, bench, l.There)()).To(BeEmpty())
		write(ctx, plant, func(w policy.Writer) error {
			return w.Apply(ctx, p.Key, set("samples", averages()))
		})
		eventually(copied(ctx, bench, l.There)).
			Should(Equal(copies{p.Key: everything}))
		eventually(shown(ctx, plant, l.Here)).Should(follows)
	})

	It("Should tell of a folder of several that is gone on the other Core", func(
		ctx SpecContext,
	) {
		l := plant.Pair(ctx, bench)
		rig, tank := createFolder(ctx, "Vibration rig"), createFolder(ctx, "Tank farm")
		p := save(ctx, plant, of(bench.ClusterKey, rig, tank))
		eventually(copied(ctx, bench, l.There)).
			Should(Equal(copies{p.Key: {rig, tank}}))
		Expect(bench.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return bench.Group.NewWriter(tx).
				Delete(ctx, MustSucceed(resource.ParseUUIDKey(tank)))
		})).To(Succeed())
		lookAgain(ctx, plant, l.Here)
		eventually(shown(ctx, plant, l.Here)).Should(says(
			status.VariantWarning, "Parts are gone on Test bench", "1 policy names",
		))
		Expect(shown(ctx, plant, l.Here)()).To(HaveExactElements(
			HaveField("Details.Answers", Equal([]replication.Answer{{
				Policy: p.Key,
				Result: replication.Result{Variant: replication.FollowsResult{
					Missing: []resource.ID{tank},
				}},
			}})),
		))
		Expect(copied(ctx, bench, l.There)()).To(Equal(copies{p.Key: {rig}}))
	})

	It("Should tell of a policy that the other Core refuses", func(
		ctx SpecContext,
	) {
		l := plant.Pair(ctx, bench)
		colors := group.Group{Name: "Colors", Scope: resource.TypeColor}
		Expect(bench.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return bench.Group.NewWriter(tx).Create(ctx, &colors)
		})).To(Succeed())
		save(ctx, plant, of(bench.ClusterKey, colors.ResourceID()))
		eventually(shown(ctx, plant, l.Here)).Should(says(
			status.VariantError, "Test bench refused 1 policy",
			"must be a folder of channels",
		))
		Expect(copied(ctx, bench, l.There)()).To(BeEmpty())
	})

	// A Core that was restored from a backup has lost its latest saves.
	Describe("After a restore of this Core", func() {
		take := func(ctx context.Context, l link.Key, o replication.Order) {
			GinkgoHelper()
			Expect(bench.DB.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := bench.Replication.NewWriter(tx).Take(ctx, replication.Orders{
					Link: l, Orders: []replication.Order{o},
					Allow: func(replication.Rule) (bool, error) { return true, nil },
				})
				return err
			})).To(Succeed())
		}

		It("Should not change a rule that follows a later save", func(
			ctx SpecContext,
		) {
			l := plant.Pair(ctx, bench)
			rig := createFolder(ctx, "Vibration rig")
			p := save(ctx, plant, of(bench.ClusterKey))
			eventually(shown(ctx, plant, l.Here)).Should(follows)
			take(ctx, l.There, replication.Order{
				Policy: p.Key, Saved: telem.Now().Add(telem.Hour),
				Rule: &replication.OrderRule{
					Targets: []resource.ID{rig}, Samples: allSamples(),
				},
			})
			lookAgain(ctx, plant, l.Here)
			eventually(shown(ctx, plant, l.Here)).Should(says(
				status.VariantWarning, "Test bench has a later save or delete",
				"This Core has an older version of 1 policy",
			))
			Expect(copied(ctx, bench, l.There)()).To(Equal(copies{p.Key: {rig}}))
		})

		It("Should keep a rule of a policy that it does not know", func(
			ctx SpecContext,
		) {
			l := plant.Pair(ctx, bench)
			unknown := uuid.New()
			take(ctx, l.There, replication.Order{
				Policy: unknown, Saved: telem.Now(),
				Rule: &replication.OrderRule{Everything: true, Samples: allSamples()},
			})
			lookAgain(ctx, plant, l.Here)
			eventually(shown(ctx, plant, l.Here)).Should(says(
				status.VariantWarning, "Test bench has rules of unknown policies",
				"It follows 1 policy that this Core does not have",
			))
			Expect(copied(ctx, bench, l.There)()).
				To(Equal(copies{unknown: everything}))
		})
	})

	It("Should let two Cores keep a copy of each other", func(ctx SpecContext) {
		l := plant.Pair(ctx, bench)
		back := bench.PairAs(ctx, plant, "To the plant", "From the bench")
		onPlant := save(ctx, plant, of(bench.ClusterKey))
		onBench := save(ctx, bench, of(plant.ClusterKey))
		eventually(copied(ctx, bench, l.There)).
			Should(Equal(copies{onPlant.Key: everything}))
		eventually(copied(ctx, plant, back.There)).
			Should(Equal(copies{onBench.Key: everything}))
	})

	It("Should use one of two links to a Core, and then the other one", func(
		ctx SpecContext,
	) {
		l := plant.Pair(ctx, bench)
		other := plant.PairAs(ctx, bench, "Second way out", "Second way in")
		if other.Here.Compare(l.Here) < 0 {
			l, other = other, l
		}
		p := save(ctx, plant, of(bench.ClusterKey))
		eventually(copied(ctx, bench, l.There)).
			Should(Equal(copies{p.Key: everything}))
		eventually(shown(ctx, plant, l.Here)).Should(follows)
		lookAgain(ctx, plant, other.Here)
		Consistently(ctx, shown(ctx, plant, other.Here), time.Second).Should(BeEmpty())
		Expect(copied(ctx, bench, other.There)()).To(BeEmpty())
		Expect(plant.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return plant.Link.NewWriter(tx).Delete(ctx, l.Here)
		})).To(Succeed())
		eventually(shown(ctx, plant, l.Here)).Should(BeEmpty())
		// The bench still has its own link, and the rule on it.
		var old link.Link
		Expect(bench.Link.NewRetrieve().
			Where(link.MatchKeys(l.There)).
			Entry(&old).
			Exec(ctx, bench.DB)).To(Succeed())
		eventually(shown(ctx, plant, other.Here)).Should(HaveExactElements(
			HaveField("Description", ContainSubstring(
				"Delete "+strconv.Quote(old.Name)+" there",
			)),
		))
		Expect(bench.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return bench.Link.NewWriter(tx).Delete(ctx, l.There)
		})).To(Succeed())
		lookAgain(ctx, plant, other.Here)
		eventually(copied(ctx, bench, other.There)).
			Should(Equal(copies{p.Key: everything}))
	})
})
