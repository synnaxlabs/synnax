// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package service_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/policy"
	policyversions "github.com/synnaxlabs/synnax/pkg/service/access/rbac/policy/versions"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role"
	roleversions "github.com/synnaxlabs/synnax/pkg/service/access/rbac/role/versions"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/types"
)

var _ = Describe("Serial cut", func() {
	It("Should let a policy on every device cover serial ports", func(
		ctx SpecContext,
	) {
		node := testutil.NewNode(ctx)
		chainKeys := func(chain []gorp.Migration) []string {
			return lo.Map(chain, func(m gorp.Migration, _ int) string {
				return m.Key()
			})
		}
		markApplied(
			ctx,
			node.DB,
			types.Name[role.Role](),
			chainKeys(roleversions.Migrations)...,
		)
		markApplied(
			ctx,
			node.DB,
			types.Name[policy.Policy](),
			chainKeys(policyversions.Migrations)...,
		)
		r := role.Role{Key: uuid.New(), Name: "Operator"}
		Expect(gorp.WrapWriter[role.Key, role.Role](node.DB).Set(ctx, r)).
			To(Succeed())
		every := policy.Policy{
			Key:     uuid.New(),
			Name:    "Every device",
			Role:    r.Key,
			Objects: []resource.ID{{Type: resource.TypeDevice}},
			Actions: []access.Action{access.ActionRetrieve},
		}
		Expect(gorp.WrapWriter[policy.Key, policy.Policy](node.DB).Set(ctx, every)).
			To(Succeed())

		layer := MustOpenContext(svctestutil.OpenLayer(ctx, node))

		var p policy.Policy
		Expect(layer.RBAC.Policy.NewRetrieve().
			Where(policy.MatchKeys(every.Key)).
			Entry(&p).
			Exec(ctx, node.DB)).To(Succeed())
		Expect(p.Objects).To(ContainElements(
			resource.ID{Type: resource.TypeDevice},
			resource.ID{Type: resource.TypeSerialPort},
		))
	})
})
