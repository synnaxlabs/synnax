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
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	apipolicy "github.com/synnaxlabs/synnax/pkg/api/link/replication/policy"
	. "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication/policy"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/filter"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var (
	allPolicies = resource.ID{Type: resource.TypeReplicationPolicy}
	allRules    = resource.ID{Type: resource.TypeReplicationRule}
	allLinks    = resource.ID{Type: resource.TypeCoreLink}
	allSamples  = resource.ID{Type: resource.TypeFramer}
)

// newPolicy returns a policy that copies everything of a Core that no other policy
// names.
func newPolicy() policy.Policy {
	return policy.Policy{
		Cores:   []policy.Source{{Core: uuid.New(), Everything: true}},
		Samples: replication.Samples{Variant: replication.AllSamples{}},
	}
}

func store(ctx context.Context) policy.Policy {
	GinkgoHelper()
	policies := []policy.Policy{newPolicy()}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return svc.ReplicationPolicy.NewWriter(tx).CreateMany(ctx, &policies)
	})).To(Succeed())
	return policies[0]
}

func stored(ctx context.Context, key policy.Key) []policy.Policy {
	GinkgoHelper()
	var policies []policy.Policy
	Expect(svc.ReplicationPolicy.NewRetrieve().
		Where(policy.MatchKeys(key)).
		SkipMissingKeys().
		Entries(&policies).
		Exec(ctx, db)).To(Succeed())
	return policies
}

var _ = Describe("Service", func() {
	var u user.User
	BeforeEach(func(ctx SpecContext) { u = CreateUser(ctx, db, svc) })

	Describe("NewService", func() {
		DescribeTable("Should need each service",
			func(unset func(*apipolicy.ServiceConfig), message string) {
				cfg := fullConfig()
				unset(&cfg)
				Expect(apipolicy.NewService(cfg)).Error().To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(message)),
				))
			},
			Entry("policy", func(c *apipolicy.ServiceConfig) {
				c.Policy = nil
			}, "policy: must be non-nil"),
			Entry("rbac", func(c *apipolicy.ServiceConfig) {
				c.RBAC = nil
			}, "rbac: must be non-nil"),
		)

		It("Should let a later config override an earlier one", func() {
			full, empty := fullConfig(), apipolicy.ServiceConfig{}
			Expect(empty.Override(full)).To(Equal(full))
			Expect(full.Override(empty)).To(Equal(full))
		})
	})

	// Each write needs its action on the two types, and retrieve on two others.
	DescribeTableSubtree("The rights of",
		func(
			action access.Action,
			write func(context.Context, policy.Policy) error,
		) {
			DescribeTable("Should refuse a user with no right",
				func(ctx SpecContext, missing resource.ID) {
					p := store(ctx)
					for _, id := range []resource.ID{allPolicies, allRules} {
						if id != missing {
							grant(ctx, action, u.ResourceID(), id)
						}
					}
					needs := action
					for _, id := range []resource.ID{allLinks, allSamples} {
						if id == missing {
							needs = access.ActionRetrieve
							continue
						}
						grant(ctx, access.ActionRetrieve, u.ResourceID(), id)
					}
					Expect(write(AuthedCtx(ctx, u), p)).To(Denied(u, needs, missing))
					Expect(stored(ctx, p.Key)).To(Equal([]policy.Policy{p}))
				},
				Entry("on policies", allPolicies),
				Entry("on rules", allRules),
				Entry("on links", allLinks),
				Entry("on samples", allSamples),
			)

			It("Should accept a user with the four rights", func(ctx SpecContext) {
				p := store(ctx)
				grant(ctx, action, u.ResourceID(), allPolicies, allRules)
				grant(ctx, access.ActionRetrieve, u.ResourceID(), allLinks, allSamples)
				Expect(write(AuthedCtx(ctx, u), p)).To(Succeed())
			})
		},
		Entry("Create", access.ActionCreate, func(
			ctx context.Context, _ policy.Policy,
		) error {
			_, err := create(
				ctx, apipolicy.CreateRequest{Policies: []policy.Policy{newPolicy()}},
			)
			return err
		}),
		Entry("Dispatch", access.ActionUpdate, func(
			ctx context.Context, p policy.Policy,
		) error {
			_, err := dispatch(ctx, apipolicy.DispatchRequest{
				Key: p.Key,
				Actions: []policy.Action{policy.NewSetAction(policy.SetPayload{
					Path: []string{"samples"},
					Value: replication.Samples{Variant: replication.ReducedSamples{
						Every: 10, Aggregation: telem.AggregationAverage,
					}},
				})},
			})
			return err
		}),
		Entry("Delete", access.ActionDelete, func(
			ctx context.Context, p policy.Policy,
		) error {
			_, err := del(ctx, apipolicy.DeleteRequest{Keys: []policy.Key{p.Key}})
			return err
		}),
	)

	Describe("Create", func() {
		It("Should return the same policy for a retry with the same key", func(
			ctx SpecContext,
		) {
			grant(ctx, access.ActionCreate, u.ResourceID(), allPolicies, allRules)
			grant(ctx, access.ActionRetrieve, u.ResourceID(),
				allPolicies, allLinks, allSamples)
			keyed := KeyedCtx(AuthedCtx(ctx, u), uuid.New().String())
			p := newPolicy()
			send := func() (apipolicy.CreateResponse, error) {
				return create(
					keyed, apipolicy.CreateRequest{Policies: []policy.Policy{p}},
				)
			}
			first := MustSucceed(send())
			Expect(send()).To(Equal(first))
			Expect(stored(ctx, first.Policies[0].Key)).To(Equal(first.Policies))
		})
	})

	Describe("Delete", func() {
		It("Should delete the policy and ignore a key with no policy", func(
			ctx SpecContext,
		) {
			p := store(ctx)
			grant(ctx, access.ActionDelete, u.ResourceID(), allPolicies, allRules)
			grant(ctx, access.ActionRetrieve, u.ResourceID(), allLinks, allSamples)
			MustSucceed(del(AuthedCtx(ctx, u), apipolicy.DeleteRequest{
				Keys: []policy.Key{p.Key, uuid.New()},
			}))
			Expect(stored(ctx, p.Key)).To(BeEmpty())
		})
	})

	Describe("Retrieve", func() {
		It("Should leave out the policies that the user cannot retrieve", func(
			ctx SpecContext,
		) {
			granted := store(ctx)
			store(ctx)
			grant(ctx, access.ActionRetrieve, u.ResourceID(),
				policy.ResourceID(granted.Key))
			Expect(MustSucceed(retrieve(
				AuthedCtx(ctx, u), apipolicy.RetrieveRequest{},
			)).Policies).To(Equal([]policy.Policy{granted}))
		})

		It("Should refuse a policy by key that the user cannot retrieve", func(
			ctx SpecContext,
		) {
			p := store(ctx)
			Expect(retrieve(AuthedCtx(ctx, u), apipolicy.RetrieveRequest{
				Where: &policy.Where{Key: &filter.Set[policy.Key]{Eq: &p.Key}},
			})).Error().To(Denied(u, access.ActionRetrieve, policy.ResourceID(p.Key)))
		})
	})
})
