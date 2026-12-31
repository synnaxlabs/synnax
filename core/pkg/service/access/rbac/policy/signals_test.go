// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package policy_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/policy"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Signals", Ordered, func() {
	var (
		env    *svctestutil.Signals
		svc    *policy.Service
		holder role.Role
	)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		env = svctestutil.OpenSignals(ctx)
		svc = MustOpen(policy.OpenService(ctx, policy.ServiceConfig{
			DB:      env.Node.DB,
			Role:    env.Role,
			Signals: env.Provider,
		}))
		holder = role.Role{Name: "holder"}
		Expect(env.Node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return env.Role.NewWriter(tx, false).Create(ctx, &holder)
		})).To(Succeed())
		env.Run()
	})

	svctestutil.ItPublishesEntries(
		"policy",
		func() svctestutil.Entries[policy.Policy, policy.Action, policy.Writer] {
			return svctestutil.Entries[policy.Policy, policy.Action, policy.Writer]{
				Signals: env,
				Channel: "sy_policy",
				NewWriter: func(tx gorp.Tx) policy.Writer {
					return svc.NewWriter(tx, false)
				},
				New: func() policy.Policy {
					return policy.Policy{
						Name:    "read channels",
						Objects: []resource.ID{{Type: resource.TypeChannel}},
						Actions: []access.Action{access.ActionRetrieve},
						Role:    holder.Key,
					}
				},
				SetName: func(name string) policy.Action {
					return policy.NewSetAction(
						policy.SetPayload{Path: []string{"name"}, Value: name},
					)
				},
			}
		},
	)
})
