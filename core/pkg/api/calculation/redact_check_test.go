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
	"strconv"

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
	"github.com/synnaxlabs/x/telem"
)

var _ = Describe("Check: a denial on a channel that the subject cannot see", func() {
	var (
		u              user.User
		secret, middle channel.Channel
	)
	// The subject can retrieve middle and its data, but not secret. A calculation
	// writes middle from secret.
	BeforeEach(func(ctx SpecContext) {
		secret, middle = createVirtual(ctx), createVirtual(ctx)
		reads := calculation.Calculation{
			Output:     middle.Key(),
			Expression: "return " + secret.Handle,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Calculation.NewWriter(tx).Create(ctx, &reads)
		})).To(Succeed())
		u = createUser(ctx)
		grant(ctx, access.AllActions, u.ResourceID(), anyCalculation)
		grant(
			ctx,
			[]access.Action{access.ActionRetrieve},
			u.ResourceID(),
			append(
				framer.ResourceIDs(channel.Keys{middle.Key()}),
				channel.ResourceID(middle.Key()),
			)...,
		)
	})
	// visibleOutput returns a virtual channel that the subject can do anything to.
	visibleOutput := func(ctx SpecContext) channel.Channel {
		GinkgoHelper()
		out := createVirtual(ctx)
		grant(ctx, access.AllActions, u.ResourceID(), channel.ResourceID(out.Key()))
		return out
	}
	// hidesSecret matches a denial whose text names neither the key nor the name of
	// secret.
	hidesSecret := func() OmegaMatcher {
		return SatisfyAll(
			MatchError(access.ErrDenied),
			Not(MatchError(ContainSubstring(strconv.Itoa(int(secret.Key()))))),
			Not(MatchError(ContainSubstring(secret.Handle))),
		)
	}

	It("Should hide the channel in the denial of a create that reads it through "+
		"another calculation", func(ctx SpecContext) {
		Expect(create(AuthedCtx(ctx, u), apicalculation.CreateRequest{
			Calculations: []apicalculation.Input{{
				Calculation: calculation.Calculation{
					Output:     visibleOutput(ctx).Key(),
					Expression: "return " + middle.Handle,
				},
			}},
		})).Error().To(hidesSecret())
	})

	It("Should hide the channel in the denial of a dispatch whose expression "+
		"reads it through another calculation", func(ctx SpecContext) {
		c := calculation.Calculation{
			Output:     visibleOutput(ctx).Key(),
			Expression: "return 2",
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Calculation.NewWriter(tx).Create(ctx, &c)
		})).To(Succeed())
		Expect(dispatch(AuthedCtx(ctx, u), apicalculation.DispatchRequest{
			Key: c.Key,
			Actions: []calculation.Action{
				calculation.NewSetExpressionAction(
					calculation.SetExpressionPayload{
						Expression: "return " + middle.Handle,
					},
				),
			},
		})).Error().To(hidesSecret())
	})

	It("Should hide the channel in the denial of a retrieve that names a "+
		"calculation that reads it", func(ctx SpecContext) {
		c := calculation.Calculation{
			Output:     visibleOutput(ctx).Key(),
			Expression: "return " + secret.Handle,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Calculation.NewWriter(tx).Create(ctx, &c)
		})).To(Succeed())
		Expect(retrieve(AuthedCtx(ctx, u), apicalculation.RetrieveRequest{
			Where: &calculation.Where{Key: &filter.Set[calculation.Key]{Eq: &c.Key}},
		})).Error().To(hidesSecret())
	})
})

var _ = Describe("Check: a write on a calculation with a hidden output", func() {
	var (
		u       user.User
		c       calculation.Calculation
		in, out channel.Channel
	)
	// The subject can do anything to calculations and to in, and nothing to out. c
	// reads in and writes out.
	BeforeEach(func(ctx SpecContext) {
		in, out = createVirtual(ctx), createVirtual(ctx)
		c = calculation.Calculation{
			Output:     out.Key(),
			Expression: "return " + in.Handle,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Calculation.NewWriter(tx).Create(ctx, &c)
		})).To(Succeed())
		u = createUser(ctx)
		grant(ctx, access.AllActions, u.ResourceID(), anyCalculation)
		grant(
			ctx,
			access.AllActions,
			u.ResourceID(),
			append(
				framer.ResourceIDs(channel.Keys{in.Key()}),
				channel.ResourceID(in.Key()),
			)...,
		)
	})
	// hidesOut matches no error, or a denial whose text names neither the key nor the
	// name of out. Whether the write succeeds is not the concern of these specs.
	hidesOut := func() OmegaMatcher {
		return Or(BeNil(), SatisfyAll(
			MatchError(access.ErrDenied),
			Not(MatchError(ContainSubstring(strconv.Itoa(int(out.Key()))))),
			Not(MatchError(ContainSubstring(out.Handle))),
		))
	}

	It("Should hide the output in any denial of a dispatch that changes what the "+
		"calculation reads", func(ctx SpecContext) {
		Expect(dispatch(AuthedCtx(ctx, u), apicalculation.DispatchRequest{
			Key: c.Key,
			Actions: []calculation.Action{
				calculation.NewSetExpressionAction(
					calculation.SetExpressionPayload{Expression: "return 4"},
				),
			},
		})).Error().To(hidesOut())
	})

	It("Should hide the output in any denial of a delete", func(ctx SpecContext) {
		Expect(del(AuthedCtx(ctx, u), apicalculation.DeleteRequest{
			Keys: []calculation.Key{c.Key},
		})).Error().To(hidesOut())
	})
})

var _ = Describe("Check: an edit that leaves a read of a hidden channel", func() {
	It("Should refuse a dispatch of the operations with a denial that hides the "+
		"channel, and keep the operations", func(ctx SpecContext) {
		in, out := createVirtual(ctx), createVirtual(ctx)
		c := calculation.Calculation{
			Output:     out.Key(),
			Expression: "return " + in.Handle,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Calculation.NewWriter(tx).Create(ctx, &c)
		})).To(Succeed())
		u := createUser(ctx)
		grant(ctx, access.AllActions, u.ResourceID(), anyCalculation)
		grant(
			ctx,
			access.AllActions,
			u.ResourceID(),
			append(
				framer.ResourceIDs(channel.Keys{out.Key()}),
				channel.ResourceID(out.Key()),
			)...,
		)
		Expect(dispatch(AuthedCtx(ctx, u), apicalculation.DispatchRequest{
			Key: c.Key,
			Actions: []calculation.Action{calculation.NewSetAction(
				calculation.SetPayload{
					Path: []string{"operations"},
					Value: []calculation.Operation{{Variant: calculation.MaxOperation{
						Window: calculation.Window{Duration: new(telem.Second)},
					}}},
				},
			)},
		})).Error().To(SatisfyAll(
			MatchError(access.ErrDenied),
			Not(MatchError(ContainSubstring(strconv.Itoa(int(in.Key()))))),
			Not(MatchError(ContainSubstring(in.Handle))),
		))
		var stored calculation.Calculation
		Expect(svc.Calculation.NewRetrieve().
			Where(calculation.MatchKeys(c.Key)).
			Entry(&stored).
			Exec(ctx, db)).To(Succeed())
		Expect(stored.Operations).To(BeEmpty())
	})
})
