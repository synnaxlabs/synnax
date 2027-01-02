// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package user_test

import (
	"encoding/json/v2"
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/service/auth/password"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	secrettestutil "github.com/synnaxlabs/synnax/pkg/service/secret/testutil"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/confluence"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var _ = Describe("Signals", func() {
	var (
		env    *svctestutil.Signals
		users  *user.Service
		holder role.Role
	)
	BeforeEach(func(ctx SpecContext) {
		env = svctestutil.OpenSignals(ctx)
		users = MustOpen(user.OpenService(ctx, user.ServiceConfig{
			DB:      env.Node.DB,
			Signals: env.Provider,
		}))
		holder = role.Role{Name: "holder"}
		Expect(env.Node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return env.Role.NewWriter(tx, false).Create(ctx, &holder)
		})).To(Succeed())
		env.Run()
	})
	create := func(ctx SpecContext, name string) user.User {
		GinkgoHelper()
		var u user.User
		Expect(env.Node.DB.WithTx(ctx, func(tx gorp.Tx) (err error) {
			u, err = users.NewWriter(tx).
				Create(ctx, user.User{Name: name, Role: holder.Key})
			return err
		})).To(Succeed())
		return u
	}
	// expectBatches waits until acts has carried a batch for each of the matchers.
	expectBatches := func(
		acts confluence.Outlet[framer.StreamerResponse],
		matchers ...any,
	) {
		GinkgoHelper()
		var batches []actions.Scoped[user.Key, user.Action]
		Eventually(func(g Gomega) {
			var res framer.StreamerResponse
			g.Expect(acts.Outlet()).To(Receive(&res))
			for sample := range SeriesAt(res.Frame, 0).Samples() {
				var b actions.Scoped[user.Key, user.Action]
				g.Expect(json.Unmarshal(sample, &b)).To(Succeed())
				batches = append(batches, b)
			}
			g.Expect(batches).To(ContainElements(matchers...))
		}, 5*time.Second).Should(Succeed())
	}
	beSet := func(path string, value any) OmegaMatcher {
		return SatisfyAll(
			HaveField("Type", "set"),
			HaveField("Set.Path", Equal([]string{path})),
			HaveField("Set.Value", value),
		)
	}

	It("Should publish the sets, deletes, and actions of a user", func(
		ctx SpecContext,
	) {
		sets := env.OpenStreamer(ctx, "sy_user_set")
		deletes := env.OpenStreamer(ctx, "sy_user_delete")
		acts := env.OpenStreamer(ctx, "sy_user_action_set")
		u := create(ctx, "ada")
		Expect(svctestutil.ReceiveSetKey(sets)).To(Equal(u.Key))
		svctestutil.ExpectDispatchedActions(acts, u.Key, func(name string) error {
			return env.Node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return users.NewWriter(tx).WithDispatchKey("dk-1").Apply(
					ctx,
					u.Key,
					user.NewSetAction(
						user.SetPayload{Path: []string{"name"}, Value: name},
					),
				)
			})
		})
		Expect(env.Node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return users.NewWriter(tx).Delete(ctx, u.Key)
		})).To(Succeed())
		Expect(svctestutil.ReceiveDeletedKeys(deletes)).To(Equal([]uuid.UUID{u.Key}))
	})

	It("Should publish the created user and a set of its role", func(ctx SpecContext) {
		acts := env.OpenStreamer(ctx, "sy_user_action_set")
		u := create(ctx, "ada")
		expectBatches(acts, SatisfyAll(
			HaveField("Key", u.Key),
			HaveField("Actions", Equal([]user.Action{
				user.NewCreateAction(user.CreatePayload{User: u}),
			})),
		))
		Expect(env.Node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return users.NewWriter(tx).SetRole(ctx, holder.Key, u.Key)
		})).To(Succeed())
		expectBatches(acts, SatisfyAll(
			HaveField("Key", u.Key),
			HaveField("Actions", HaveExactElements(beSet("role", holder.Key.String()))),
		))
	})

	It("Should publish the promotion and the demotion of a root user", func(
		ctx SpecContext,
	) {
		passwords := MustOpen(password.OpenService(ctx, password.ServiceConfig{
			Cipher:     secrettestutil.NewCipher(),
			DB:         env.Node.DB,
			WeakHashes: new(true),
		}))
		provision := func(username string) user.User {
			GinkgoHelper()
			root, _ := MustSucceed2(user.ProvisionRoot(
				ctx,
				users,
				passwords,
				auth.Credentials{Username: username, Password: "synnax-password"},
				holder.Key,
			))
			return root
		}
		prev := provision("ada")
		next := create(ctx, "grace")
		Expect(env.Node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return passwords.NewWriter(tx).Set(
				ctx,
				next.ResourceID(),
				"grace",
				hash(ctx, passwords, "synnax-password"),
			)
		})).To(Succeed())
		acts := env.OpenStreamer(ctx, "sy_user_action_set")
		provision("grace")
		expectBatches(
			acts,
			SatisfyAll(
				HaveField("Key", next.Key),
				HaveField("Actions", HaveExactElements(
					beSet("root_user", true),
					beSet("role", holder.Key.String()),
					beSet("disabled", false),
				)),
			),
			SatisfyAll(
				HaveField("Key", prev.Key),
				HaveField("Actions", HaveExactElements(beSet("root_user", false))),
			),
		)
	})

	It("Should fail to open when it cannot publish", func(ctx SpecContext) {
		// A database takes each table once, and env.Provider already runs.
		other := DeferClose(gorp.Wrap(memkv.New()))
		StartRun(other.Run)
		Expect(user.OpenService(ctx, user.ServiceConfig{
			DB:      other,
			Signals: env.Provider,
		})).Error().To(MatchError(ContainSubstring("after Run")))
	})

	DescribeTable("Should publish nothing for a refused change", func(
		ctx SpecContext,
		r refusal,
	) {
		type batch = actions.Scoped[user.Key, user.Action]
		acts := env.OpenStreamer(ctx, "sy_user_action_set")
		u := create(ctx, "ada")
		Expect(svctestutil.ReceiveJSON[batch](acts).Key).To(Equal(u.Key))
		dispatch := func(dispatchKey string, changes ...user.Action) error {
			return env.Node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return users.NewWriter(tx).
					WithDispatchKey(dispatchKey).
					Apply(ctx, u.Key, changes...)
			})
		}
		Expect(dispatch("refused", set("name", "grace"), r.action)).To(r.matcher)
		Expect(dispatch("allowed", set("name", "grace"))).To(Succeed())
		Expect(svctestutil.ReceiveJSON[batch](acts)).To(SatisfyAll(
			HaveField("Key", u.Key),
			HaveField("DispatchKey", "allowed"),
		))
	}, lo.Map(refusals(), func(r refusal, _ int) TableEntry {
		return Entry(r.name, r)
	}))
})
