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
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/filter"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: writes by a subject that cannot read a calculation", func() {
	var (
		u user.User
		c calculation.Calculation
	)
	// setUp creates made as c and a subject that can do anything to calculations and
	// to the channels in visible, and nothing else.
	setUp := func(
		ctx SpecContext,
		made calculation.Calculation,
		visible ...channel.Key,
	) {
		GinkgoHelper()
		c = made
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Calculation.NewWriter(tx).Create(ctx, &c)
		})).To(Succeed())
		u = createUser(ctx)
		grant(ctx, access.AllActions, u.ResourceID(), anyCalculation)
		if len(visible) == 0 {
			return
		}
		ids := framer.ResourceIDs(visible)
		for _, k := range visible {
			ids = append(ids, channel.ResourceID(k))
		}
		grant(ctx, access.AllActions, u.ResourceID(), ids...)
		Expect(retrieve(AuthedCtx(ctx, u), apicalculation.RetrieveRequest{
			Where: &calculation.Where{Key: &filter.Set[calculation.Key]{Eq: &c.Key}},
		})).Error().To(MatchError(access.ErrDenied))
	}
	// readsHidden sets up c to read a channel that the subject cannot retrieve.
	readsHidden := func(ctx SpecContext) {
		GinkgoHelper()
		in, out := createVirtual(ctx), createVirtual(ctx)
		setUp(
			ctx,
			calculation.Calculation{Output: out.Key(), Expression: "return " + in.Name},
			out.Key(),
		)
	}
	// writesHidden sets up c to read nothing and write a channel that the subject
	// cannot retrieve.
	writesHidden := func(ctx SpecContext) {
		GinkgoHelper()
		setUp(ctx, calculation.Calculation{
			Output:     createVirtual(ctx).Key(),
			Expression: "return 2",
		})
	}

	DescribeTable(
		"Should replace an expression with one that reads no hidden "+
			"channel",
		func(ctx SpecContext, setUp func(SpecContext)) {
			setUp(ctx)
			MustSucceed(dispatch(AuthedCtx(ctx, u), apicalculation.DispatchRequest{
				Key: c.Key,
				Actions: []calculation.Action{
					calculation.NewSetAction(
						calculation.SetPayload{
							Path:  []string{"expression"},
							Value: "return 4",
						},
					),
				},
			}))
			var stored calculation.Calculation
			Expect(svc.Calculation.NewRetrieve().
				Where(calculation.MatchKeys(c.Key)).
				Entry(&stored).
				Exec(ctx, db)).To(Succeed())
			Expect(stored.Expression).To(Equal("return 4"))
		},
		Entry("when it reads a channel that the subject cannot retrieve", readsHidden),
		Entry(
			"when it writes a channel that the subject cannot retrieve",
			writesHidden,
		),
	)

	It("Should delete a calculation that reads a channel that the subject cannot "+
		"retrieve", func(ctx SpecContext) {
		readsHidden(ctx)
		MustSucceed(del(AuthedCtx(ctx, u), apicalculation.DeleteRequest{
			Keys: []calculation.Key{c.Key},
		}))
		Expect(svc.Calculation.NewRetrieve().
			Where(calculation.MatchKeys(c.Key)).
			Exists(ctx, db)).To(BeFalse())
	})
})
