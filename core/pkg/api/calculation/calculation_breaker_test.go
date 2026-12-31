// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package calculation_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	apicalculation "github.com/synnaxlabs/synnax/pkg/api/calculation"
	. "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/x/telem"
)

var _ = Describe("Calculation access breaker", func() {
	It(
		"Should refuse a create whose expression reads a channel the subject cannot "+
			"retrieve",
		func(ctx SpecContext) {
			u := createUser(ctx)
			hidden := channel.Channel{
				Handle:     "calc_hidden_wide",
				DataType: telem.Int64T,
				Virtual:  true,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Channel.NewWriter(tx).Create(ctx, &hidden)
			})).To(Succeed())
			out := createVirtual(ctx)
			grant(ctx, access.AllActions, u.ResourceID(), anyCalculation)
			grant(ctx, access.AllActions, u.ResourceID(), channel.ResourceID(out.Key()))
			Expect(create(AuthedCtx(ctx, u), apicalculation.CreateRequest{
				Calculations: []apicalculation.Input{
					{
						Calculation: calculation.Calculation{
							Output:     out.Key(),
							Expression: "return " + hidden.Handle,
						},
					},
				},
			})).Error().To(MatchError(access.ErrDenied))
			var stored channel.Channel
			Expect(svc.Channel.NewRetrieve().
				Where(channel.MatchKeys(out.Key())).
				Entry(&stored).
				Exec(ctx, db)).To(Succeed())
			Expect(stored.DataType).To(Equal(out.DataType))
		},
	)

	It(
		"Should refuse an edit whose expression reads a channel the subject cannot "+
			"retrieve",
		func(ctx SpecContext) {
			u := createUser(ctx)
			out, visible, hidden := createVirtual(
				ctx,
			), createVirtual(
				ctx,
			), createVirtual(
				ctx,
			)
			c := calculation.Calculation{
				Output:     out.Key(),
				Expression: "return " + visible.Handle,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Calculation.NewWriter(tx).Create(ctx, &c)
			})).To(Succeed())
			grant(ctx, access.AllActions, u.ResourceID(), anyCalculation)
			grant(
				ctx,
				access.AllActions,
				u.ResourceID(),
				channel.ResourceID(out.Key()),
				channel.ResourceID(visible.Key()),
			)
			Expect(dispatch(AuthedCtx(ctx, u), apicalculation.DispatchRequest{
				Key: c.Key,
				Actions: []calculation.Action{
					calculation.NewSetExpressionAction(
						calculation.SetExpressionPayload{
							Expression: "return " + hidden.Handle,
						},
					),
				},
			})).Error().To(MatchError(access.ErrDenied))
		},
	)
})
