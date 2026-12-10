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
	"context"
	"fmt"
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
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/filter"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Calculation status checks", func() {
	newUser := func(
		ctx SpecContext,
		prefix string,
		actions []access.Action,
		objects ...resource.ID,
	) user.User {
		GinkgoHelper()
		r := MustSucceed(rbactestutil.CreateUser(ctx, db, rbacSvc, userSvc,
			user.User{Name: prefix + uuid.New().String()}))
		grantOn(ctx, r.ResourceID(), actions, objects...)
		return r
	}
	// createAs makes a channel that a calculation of input writes, through the
	// calculation API as owner.
	createAs := func(
		ctx SpecContext,
		owner user.User,
		input channel.Channel,
	) calculation.Calculation {
		GinkgoHelper()
		return MustSucceed(createCalculations(
			AuthedCtx(ctx, owner),
			apicalculation.CreateRequest{Calculations: []apicalculation.Input{{
				Name: UniqueChannelName(),
				Calculation: calculation.Calculation{
					Expression: fmt.Sprintf("return %s * 2", input.Name),
				},
			}}},
		)).Calculations[0]
	}
	// retrieveAs retrieves what where selects, with statuses, as subject.
	retrieveAs := func(
		ctx context.Context,
		subject user.User,
		where calculation.Where,
	) (apicalculation.RetrieveResponse, error) {
		return retrieveCalculations(AuthedCtx(ctx, subject),
			apicalculation.RetrieveRequest{Where: &where, IncludeStatus: true})
	}
	byOutput := func(c calculation.Calculation) calculation.Where {
		return calculation.Where{Output: &filter.Set[channel.Key]{Eq: &c.Output}}
	}
	byKey := func(c calculation.Calculation) calculation.Where {
		return calculation.Where{Key: &filter.Set[calculation.Key]{Eq: &c.Key}}
	}
	ownerObjects := []resource.ID{
		{Type: resource.TypeChannel},
		{Type: resource.TypeCalculation},
		{Type: resource.TypeFramer},
		{Type: resource.TypeGroup},
	}

	// A subject that cannot read a calculation sees its output as a plain virtual
	// channel, so it must not see the status, which can name what the calculation
	// reads.
	It("Should join no status for a calculation hidden from the subject", func(
		ctx SpecContext,
	) {
		owner := newUser(ctx, "status-owner-", access.AllActions, ownerObjects...)
		input := createChannel(ctx, telem.Float32T)
		c := createAs(ctx, owner, input)
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return channelSvc.NewWriter(tx).Delete(ctx, input.Key(), false)
		})).To(Succeed())
		Eventually(func(g Gomega) {
			res, err := retrieveAs(ctx, owner, byOutput(c))
			g.Expect(err).ToNot(HaveOccurred())
			g.Expect(res.Calculations).To(HaveLen(1))
			g.Expect(res.Calculations[0].Status).ToNot(BeNil())
			g.Expect(res.Calculations[0].Status.Owner).
				To(Equal(new(calculation.ResourceID(c.Key))))
		}).Should(Succeed())
		reader := newUser(
			ctx,
			"status-reader-",
			[]access.Action{access.ActionRetrieve},
			resource.ID{Type: resource.TypeChannel},
		)
		res := MustSucceed(retrieveAs(ctx, reader, byOutput(c)))
		Expect(res.Calculations).To(BeEmpty())
		Expect(retrieveAs(ctx, reader, byKey(c))).Error().
			To(MatchError(access.ErrDenied))
		ch := retrieveChannelAs(ctx, reader, c.Output)
		Expect(ch.Calculated).To(BeTrue())
		Expect(ch.Calculation).To(BeNil())
	})

	It("Should join no status for a calculation whose input the subject cannot read",
		func(ctx SpecContext) {
			owner := newUser(ctx, "status-input-owner-", access.AllActions,
				ownerObjects...)
			input := createChannel(ctx, telem.Float32T)
			c := createAs(ctx, owner, input)
			// A runtime error names what the calculation reads.
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return statusSvc.NewWriter(tx).Set(ctx, calculation.StatusFromError(
					c.Key,
					"status check",
					errors.New("cannot read "+input.Name),
				))
			})).To(Succeed())
			reader := newUser(
				ctx,
				"status-input-reader-",
				[]access.Action{access.ActionRetrieve},
				channel.ResourceID(c.Output),
				resource.ID{Type: resource.TypeCalculation},
			)
			res := MustSucceed(retrieveAs(ctx, reader, byOutput(c)))
			Expect(res.Calculations).To(BeEmpty())
			Expect(retrieveAs(ctx, reader, byKey(c))).Error().To(SatisfyAll(
				MatchError(access.ErrDenied),
				Not(MatchError(ContainSubstring(input.Name))),
				Not(MatchError(ContainSubstring(strconv.Itoa(int(input.Key()))))),
			))
			ch := retrieveChannelAs(ctx, reader, c.Output)
			Expect(ch.Calculated).To(BeTrue())
			Expect(ch.Calculation).To(BeNil())
		},
	)

	// The output of a calculation is virtual. A subject that cannot read the
	// calculation must get the same answer from each filter as one that can, or the
	// filters tell it what the access check hides.
	It("Should filter a hidden calculation's output as it does for its owner", func(
		ctx SpecContext,
	) {
		owner := newUser(ctx, "virtual-owner-", access.AllActions, ownerObjects...)
		input := createChannel(ctx, telem.Float32T)
		c := createAs(ctx, owner, input)
		reader := newUser(
			ctx,
			"virtual-reader-",
			[]access.Action{access.ActionRetrieve},
			resource.ID{Type: resource.TypeChannel},
		)
		keys := func(subject user.User, where channel.Where) []channel.Key {
			GinkgoHelper()
			where.Key = &filter.Set[channel.Key]{Eq: &c.Output}
			res := MustSucceed(retrieveChannels(
				AuthedCtx(ctx, subject),
				apichannel.RetrieveRequest{Where: &where},
			))
			out := make([]channel.Key, len(res.Channels))
			for i, ch := range res.Channels {
				out[i] = ch.Key
			}
			return out
		}
		for _, f := range []struct {
			where channel.Where
			want  []channel.Key
		}{
			{channel.Where{Virtual: new(true)}, []channel.Key{c.Output}},
			{channel.Where{Virtual: new(false)}, []channel.Key{}},
			{channel.Where{Calculated: new(true)}, []channel.Key{c.Output}},
			{channel.Where{Calculated: new(false)}, []channel.Key{}},
		} {
			Expect(keys(owner, f.where)).To(Equal(f.want), "%+v", f.where)
			Expect(keys(reader, f.where)).To(Equal(f.want), "%+v", f.where)
		}
	})
})

// retrieveChannelAs retrieves the channel with key through the channel API as subject.
func retrieveChannelAs(
	ctx context.Context,
	subject user.User,
	key channel.Key,
) apichannel.Channel {
	GinkgoHelper()
	res := MustSucceed(retrieveChannels(
		AuthedCtx(ctx, subject),
		apichannel.RetrieveRequest{
			Where: &channel.Where{Key: &filter.Set[channel.Key]{Eq: &key}},
		},
	))
	Expect(res.Channels).To(HaveLen(1))
	return res.Channels[0]
}
