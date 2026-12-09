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
	apicalculation "github.com/synnaxlabs/synnax/pkg/api/calculation"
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
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Check: a based save by a subject that cannot read the calculation",
	func() {
		var (
			u       user.User
			c       calculation.Calculation
			in, out channel.Channel
		)
		// c reads in and writes out. The subject can do anything to calculations.
		BeforeEach(func(ctx SpecContext) {
			in, out = createChannel(ctx, telem.Float32T),
				createChannel(ctx, telem.Float32T)
			c = calculation.Calculation{
				Output:     out.Key(),
				Expression: "return " + in.Name,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return layer.Calculation.NewWriter(tx).Create(ctx, &c)
			})).To(Succeed())
			u = MustSucceed(
				rbactestutil.CreateUser(ctx, db, rbacSvc, userSvc, user.User{
					Name: "save-" + uuid.New().String(),
				}),
			)
			grantOn(
				ctx,
				u.ResourceID(),
				access.AllActions,
				resource.ID{Type: resource.TypeCalculation},
			)
		})
		stored := func() string { return c.Expression }
		text := func(s string) func() string { return func() string { return s } }
		input := func() channel.Channel { return in }
		output := func() channel.Channel { return out }

		DescribeTable(
			"Should deny the save before it compares the base, and keep the expression",
			func(
				ctx SpecContext,
				hidden func() channel.Channel,
				base, expression func() string,
			) {
				h, visible := hidden(), in
				if h.Key() == in.Key() {
					visible = out
				}
				grantOn(
					ctx,
					u.ResourceID(),
					access.AllActions,
					append(
						framer.ResourceIDs(channel.Keys{visible.Key()}),
						channel.ResourceID(visible.Key()),
					)...,
				)
				b := base()
				Expect(dispatchCalculation(
					AuthedCtx(ctx, u),
					apicalculation.DispatchRequest{
						Key: c.Key,
						Actions: []calculation.Action{
							calculation.NewSetExpressionAction(
								calculation.SetExpressionPayload{
									Expression: expression(),
									Base:       &b,
								},
							),
						},
					},
				)).Error().To(SatisfyAll(
					MatchError(access.ErrDenied),
					Not(MatchError(ContainSubstring(h.Name))),
					Not(MatchError(ContainSubstring(strconv.Itoa(int(h.Key()))))),
					Not(MatchError(ContainSubstring(c.Expression))),
				))
				Expect(expressionOf(ctx, out.Key())).To(Equal(c.Expression))
			},
			Entry(
				"on a base that matches, when the calculation reads a hidden channel",
				input,
				stored,
				text("return 4"),
			),
			Entry(
				"on a stale base, when the calculation reads a hidden channel",
				input,
				text("return 1"),
				text("return 4"),
			),
			Entry(
				"on a stale base and the stored text, when it reads a hidden channel",
				input,
				text("return 1"),
				stored,
			),
			Entry(
				"on a base that matches, when the calculation writes a hidden channel",
				output,
				stored,
				text("return 4"),
			),
		)
	},
)

var _ = Describe("Check: a channel edit that keeps a hidden read", func() {
	It("Should refuse an edit of the operations, hide the channel, and keep the "+
		"operations", func(ctx SpecContext) {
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
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("operations")),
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
