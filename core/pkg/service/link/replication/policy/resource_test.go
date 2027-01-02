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
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication/policy"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/search"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Resources", func() {
	var (
		tx gorp.Tx
		p  policy.Policy
	)
	BeforeEach(func(ctx SpecContext) {
		tx = DeferClose(core.DB.OpenTx())
		policies := []policy.Policy{of(uuid.New())}
		Expect(svc.NewWriter(tx).CreateMany(ctx, &policies)).To(Succeed())
		p = policies[0]
	})

	It("Should return the resource of a policy, and leave out a missing one", func(
		ctx SpecContext,
	) {
		id := resource.ID{Type: resource.TypeReplicationPolicy, Key: p.Key.String()}
		Expect(policy.ResourceID(p.Key)).To(Equal(id))
		Expect(svc.Resources().Retrieve(
			ctx, tx, []resource.ID{id, policy.ResourceID(uuid.New())},
		)).To(Equal([]resource.Resource{{ID: id, Name: "Replication policy"}}))
	})

	It("Should refuse a malformed key", func(ctx SpecContext) {
		Expect(svc.Resources().Retrieve(ctx, tx, []resource.ID{
			{Type: resource.TypeReplicationPolicy, Key: "policy"},
		})).Error().To(MatchError(validate.ErrValidation))
	})

	It("Should show no policy in a search, a list, or a tree", func(
		ctx SpecContext,
	) {
		r := svc.Resources()
		Expect(r.Search(ctx, tx, search.Query[resource.ID]{Term: "policy"})).
			To(BeZero())
		Expect(r.List(ctx, tx, 10, func(resource.ID) bool { return true })).
			To(BeEmpty())
		Expect(r.Placed(ctx, tx)).To(BeEmpty())
	})

	It("Should name the table that a delete writes beside the policies", func() {
		Expect(policy.MirrorTables()).To(ConsistOf("gone_replication_policy"))
	})
})
