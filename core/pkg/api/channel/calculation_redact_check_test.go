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
	"strconv"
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

var _ = Describe("Check: a channel edit that reads a hidden channel", func() {
	var (
		u           user.User
		in, out     channel.Channel
		anyCalc     = resource.ID{Type: resource.TypeCalculation}
		editsOutput = func(expression string) apichannel.DispatchRequest {
			return apichannel.DispatchRequest{
				Key: out.Key(),
				Actions: []channel.Action{channel.NewSetAction(channel.SetPayload{
					Path:  []string{"expression"},
					Value: expression,
				})},
			}
		}
	)
	// out is the output of a calculation that reads in. The subject can do anything
	// to calculations and to out, and can retrieve in.
	BeforeEach(func(ctx SpecContext) {
		in, out = createChannel(ctx, telem.Float32T), createChannel(ctx, telem.Float32T)
		c := calculation.Calculation{Output: out.Key(), Expression: "return " + in.Name}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Calculation.NewWriter(tx).Create(ctx, &c)
		})).To(Succeed())
		u = MustSucceed(rbactestutil.CreateUser(ctx, db, rbacSvc, userSvc, user.User{
			Name: "edit-" + uuid.New().String(),
		}))
		grantOn(ctx, u.ResourceID(), access.AllActions, anyCalc)
		grantOn(
			ctx,
			u.ResourceID(),
			access.AllActions,
			append(
				framer.ResourceIDs(channel.Keys{out.Key()}),
				channel.ResourceID(out.Key()),
			)...,
		)
		grantOn(
			ctx,
			u.ResourceID(),
			[]access.Action{access.ActionRetrieve},
			append(
				framer.ResourceIDs(channel.Keys{in.Key()}),
				channel.ResourceID(in.Key()),
			)...,
		)
	})

	It("Should hide a channel that an edit reads through another calculation",
		func(ctx SpecContext) {
			secret, middle := createChannel(ctx, telem.Float32T),
				createChannel(ctx, telem.Float32T)
			reads := calculation.Calculation{
				Output:     middle.Key(),
				Expression: "return " + secret.Name,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return layer.Calculation.NewWriter(tx).Create(ctx, &reads)
			})).To(Succeed())
			grantOn(
				ctx,
				u.ResourceID(),
				[]access.Action{access.ActionRetrieve},
				append(
					framer.ResourceIDs(channel.Keys{middle.Key()}),
					channel.ResourceID(middle.Key()),
				)...,
			)
			Expect(dispatch(AuthedCtx(ctx, u), editsOutput("return "+middle.Name))).
				Error().To(SatisfyAll(
				MatchError(access.ErrDenied),
				Not(MatchError(ContainSubstring(strconv.Itoa(int(secret.Key()))))),
				Not(MatchError(ContainSubstring(secret.Name))),
			))
		},
	)
})

var _ = Describe("Check: a channel edit that keeps a hidden read", func() {
	It("Should refuse an edit of the operations with a denial that hides the "+
		"channel, and keep the operations", func(ctx SpecContext) {
		in, out := createChannel(
			ctx,
			telem.Float32T,
		), createChannel(
			ctx,
			telem.Float32T,
		)
		c := calculation.Calculation{
			Output:     out.Key(),
			Expression: "return " + in.Name,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Calculation.NewWriter(tx).Create(ctx, &c)
		})).To(Succeed())
		u := MustSucceed(
			rbactestutil.CreateUser(ctx, db, rbacSvc, userSvc, user.User{
				Name: "edit-" + uuid.New().String(),
			}),
		)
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
		Expect(dispatch(AuthedCtx(ctx, u), apichannel.DispatchRequest{
			Key: out.Key(),
			Actions: []channel.Action{channel.NewSetAction(channel.SetPayload{
				Path: []string{"operations"},
				Value: []channel.Operation{
					{Type: channel.OperationTypeMax, Duration: telem.Second},
				},
			})},
		})).Error().To(SatisfyAll(
			MatchError(access.ErrDenied),
			Not(MatchError(ContainSubstring(strconv.Itoa(int(in.Key()))))),
			Not(MatchError(ContainSubstring(in.Name))),
		))
		var stored calculation.Calculation
		Expect(layer.Calculation.NewRetrieve().
			Where(calculation.MatchOutputs(out.Key())).
			Entry(&stored).
			Exec(ctx, db)).To(Succeed())
		Expect(stored.Operations).To(BeEmpty())
	})
})
