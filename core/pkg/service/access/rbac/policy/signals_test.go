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
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/policy"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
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

	It("Should publish the created policy and its move to another role", func(
		ctx SpecContext,
	) {
		type batch = actions.Scoped[policy.Key, policy.Action]
		other := role.Role{Name: "other"}
		Expect(env.Node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return env.Role.NewWriter(tx, false).Create(ctx, &other)
		})).To(Succeed())
		acts := env.OpenStreamer(ctx, "sy_policy_action_set")
		p := policy.Policy{
			Name:    "read channels",
			Objects: []resource.ID{{Type: resource.TypeChannel}},
			Actions: []access.Action{access.ActionRetrieve},
			Role:    holder.Key,
		}
		Expect(env.Node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx, false).Create(ctx, &p)
		})).To(Succeed())
		Expect(svctestutil.ReceiveJSON[batch](acts)).To(SatisfyAll(
			HaveField("Key", p.Key),
			HaveField("Actions", Equal([]policy.Action{
				policy.NewCreateAction(policy.CreatePayload{Policy: p}),
			})),
		))
		Expect(env.Node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx, false).Apply(ctx, p.Key, policy.NewSetAction(
				policy.SetPayload{Path: []string{"role"}, Value: other.Key},
			))
		})).To(Succeed())
		Expect(svctestutil.ReceiveJSON[batch](acts)).To(SatisfyAll(
			HaveField("Key", p.Key),
			HaveField("Actions", HaveExactElements(SatisfyAll(
				HaveField("Type", "set"),
				HaveField("Set.Path", Equal([]string{"role"})),
				HaveField("Set.Value", other.Key.String()),
			))),
		))
	})

	It("Should publish nothing for a refused change", func(ctx SpecContext) {
		type batch = actions.Scoped[policy.Key, policy.Action]
		acts := env.OpenStreamer(ctx, "sy_policy_action_set")
		p := policy.Policy{
			Name:    "read channels",
			Objects: []resource.ID{{Type: resource.TypeChannel}},
			Actions: []access.Action{access.ActionRetrieve},
			Role:    holder.Key,
		}
		Expect(env.Node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx, false).Create(ctx, &p)
		})).To(Succeed())
		Expect(svctestutil.ReceiveJSON[batch](acts).Key).To(Equal(p.Key))
		set := func(path string, value any) policy.Action {
			return policy.NewSetAction(
				policy.SetPayload{Path: []string{path}, Value: value},
			)
		}
		dispatch := func(dispatchKey string, changes ...policy.Action) error {
			return env.Node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx, false).
					WithDispatchKey(dispatchKey).
					Apply(ctx, p.Key, changes...)
			})
		}
		for _, refused := range []policy.Action{
			set("internal", true),
			set("role", uuid.New()),
			set("name", ""),
			policy.NewCreateAction(policy.CreatePayload{}),
			policy.NewSetAction(policy.SetPayload{
				Path:  []string{"objects", "", "type"},
				Value: resource.TypeRange,
			}),
			policy.NewRemoveAction(policy.RemovePayload{Path: []string{"objects"}}),
			policy.NewRemoveAction(policy.RemovePayload{
				Path: []string{"actions"},
				Key:  string(access.ActionRetrieve),
			}),
			policy.NewInsertAction(policy.InsertPayload{
				Path:  []string{"objects"},
				Value: resource.ID{Type: resource.TypeTask, Key: "5"},
			}),
			policy.NewMoveAction(policy.MovePayload{
				Path: []string{"actions"},
				Key:  string(access.ActionRetrieve),
			}),
		} {
			Expect(dispatch("refused", set("name", "edit ranges"), refused)).
				To(HaveOccurred())
		}
		Expect(dispatch("allowed", set("name", "edit ranges"))).To(Succeed())
		Expect(svctestutil.ReceiveJSON[batch](acts)).To(SatisfyAll(
			HaveField("Key", p.Key),
			HaveField("DispatchKey", "allowed"),
		))
	})
})
