// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package user_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Signals", func() {
	It("Should publish the sets, deletes, and actions of a user", func(
		ctx SpecContext,
	) {
		env := svctestutil.OpenSignals(ctx)
		users := MustOpen(user.OpenService(ctx, user.ServiceConfig{
			DB:      env.Node.DB,
			Signals: env.Provider,
		}))
		holder := role.Role{Name: "holder"}
		Expect(env.Node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return env.Role.NewWriter(tx, false).Create(ctx, &holder)
		})).To(Succeed())
		env.Run()
		sets := env.OpenStreamer(ctx, "sy_user_set")
		deletes := env.OpenStreamer(ctx, "sy_user_delete")
		acts := env.OpenStreamer(ctx, "sy_user_action_set")
		var u user.User
		Expect(env.Node.DB.WithTx(ctx, func(tx gorp.Tx) (err error) {
			u, err = users.NewWriter(tx).
				Create(ctx, user.User{Name: "ada", Role: holder.Key})
			return err
		})).To(Succeed())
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
})
