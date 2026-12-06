// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package channel_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	apichannel "github.com/synnaxlabs/synnax/pkg/api/channel"
	. "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	rbactestutil "github.com/synnaxlabs/synnax/pkg/service/access/rbac/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: a channel edit by a subject that cannot read it", func() {
	It("Should replace an expression with one that reads no hidden channel", func(
		ctx SpecContext,
	) {
		in, out := createChannel(
			ctx,
			telem.Float32T,
		), createChannel(
			ctx,
			telem.Float32T,
		)
		c := calculation.Calculation{Output: out.Key(), Expression: "return " + in.Name}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Calculation.NewWriter(tx).Create(ctx, &c)
		})).To(Succeed())
		u := MustSucceed(rbactestutil.CreateUser(ctx, db, rbacSvc, userSvc, user.User{
			Name: "edit-" + uuid.New().String(),
		}))
		grantOn(
			ctx,
			u.ResourceID(),
			access.AllActions,
			resource.ID{Type: resource.TypeCalculation},
		)
		grantOn(
			ctx,
			u.ResourceID(),
			access.AllActions,
			append(
				framer.ResourceIDs(channel.Keys{out.Key()}),
				channel.ResourceID(out.Key()),
			)...,
		)
		MustSucceed(dispatch(AuthedCtx(ctx, u), apichannel.DispatchRequest{
			Key: out.Key(),
			Actions: []channel.Action{channel.NewSetAction(channel.SetPayload{
				Path:  []string{"expression"},
				Value: "return 4",
			})},
		}))
		var stored calculation.Calculation
		Expect(layer.Calculation.NewRetrieve().
			Where(calculation.MatchOutputs(out.Key())).
			Entry(&stored).
			Exec(ctx, db)).To(Succeed())
		Expect(stored.Expression).To(Equal("return 4"))
	})
})
