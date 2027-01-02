// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package role_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var _ = Describe("Signals", func() {
	It("Should publish the sets, deletes, and actions of a role", func(
		ctx SpecContext,
	) {
		env := svctestutil.OpenSignals(ctx)
		env.Run()
		sets := env.OpenStreamer(ctx, "sy_role_set")
		deletes := env.OpenStreamer(ctx, "sy_role_delete")
		acts := env.OpenStreamer(ctx, "sy_role_action_set")
		r := role.Role{Name: "viewer"}
		Expect(env.Node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return env.Role.NewWriter(tx, false).Create(ctx, &r)
		})).To(Succeed())
		Expect(svctestutil.ReceiveSetKey(sets)).To(Equal(r.Key))
		Expect(svctestutil.ReceiveJSON[actions.Scoped[role.Key, role.Action]](acts)).
			To(SatisfyAll(
				HaveField("Key", r.Key),
				HaveField("Actions", Equal([]role.Action{
					role.NewCreateAction(role.CreatePayload{Role: r}),
				})),
			))
		Expect(env.Node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return env.Role.NewWriter(tx, false).Delete(ctx, r.Key)
		})).To(Succeed())
		Expect(svctestutil.ReceiveDeletedKeys(deletes)).To(Equal([]uuid.UUID{r.Key}))
	})

	It("Should fail to open when it cannot publish", func(ctx SpecContext) {
		env := svctestutil.OpenSignals(ctx)
		env.Run()
		// A database takes each table once, and env.Provider already runs.
		other := DeferClose(gorp.Wrap(memkv.New()))
		StartRun(other.Run)
		Expect(role.OpenService(ctx, role.ServiceConfig{
			DB:      other,
			Signals: env.Provider,
		})).Error().To(MatchError(ContainSubstring("after Run")))
	})
})
