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
	apichannel "github.com/synnaxlabs/synnax/pkg/api/channel"
	. "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/distribution/node"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	rbactestutil "github.com/synnaxlabs/synnax/pkg/service/access/rbac/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Leaseholder and concurrency", func() {
	var u user.User
	BeforeEach(func(ctx SpecContext) {
		u = MustSucceed(rbactestutil.CreateUser(
			ctx, db, rbacSvc, userSvc, user.User{Name: "lease-" + uuid.New().String()},
		))
		grantOn(
			ctx,
			u.ResourceID(),
			[]access.Action{access.ActionCreate, access.ActionRetrieve},
			resource.ID{Type: resource.TypeChannel},
		)
	})
	create := func(
		ctx SpecContext,
		channels ...apichannel.Channel,
	) (apichannel.CreateResponse, error) {
		return createChannels(
			AuthedCtx(ctx, u),
			apichannel.CreateRequest{Channels: channels},
		)
	}

	DescribeTable("Should give a created channel its node and its policy", func(
		ctx SpecContext,
		ch apichannel.Channel,
		free bool,
		concurrency control.Concurrency,
	) {
		ch.Name, ch.DataType = UniqueChannelName(), telem.Float32T
		made := MustSucceed(create(ctx, ch)).Channels[0]
		Expect(made.Key.Free()).To(Equal(free))
		if free {
			Expect(made.Leaseholder).To(Equal(node.KeyFree))
		} else {
			Expect(made.Leaseholder).To(Equal(channelSvc.Leaseholder(0)))
		}
		Expect(made.Concurrency).To(Equal(concurrency))
	},
		Entry(
			"stored",
			apichannel.Channel{}, false, control.ConcurrencyExclusive,
		),
		Entry(
			"virtual, leased by the host",
			apichannel.Channel{Virtual: true}, false, control.ConcurrencyShared,
		),
		Entry(
			"virtual and free",
			apichannel.Channel{Virtual: true, Leaseholder: node.KeyFree},
			true, control.ConcurrencyShared,
		),
	)

	It("Should refuse a node that is not in the cluster, and create nothing", func(
		ctx SpecContext,
	) {
		first := UniqueChannelName()
		Expect(create(
			ctx,
			apichannel.Channel{Name: first, DataType: telem.Float32T},
			apichannel.Channel{
				Name: UniqueChannelName(), DataType: telem.Float32T, Leaseholder: 9,
			},
		)).Error().To(SatisfyAll(
			MatchError(query.ErrNotFound),
			MatchError(ContainSubstring("1.leaseholder")),
		))
		Expect(channelSvc.NewRetrieve().
			Where(channel.MatchNames(first)).
			Exists(ctx, db)).To(BeFalse())
	})

	DescribeTable("Should refuse a policy that no channel can have", func(
		ctx SpecContext,
		concurrency control.Concurrency,
		message string,
	) {
		Expect(create(ctx, apichannel.Channel{
			Name:        UniqueChannelName(),
			DataType:    telem.Float32T,
			Concurrency: concurrency,
		})).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("0.concurrency")),
			MatchError(ContainSubstring(message)),
		))
	},
		Entry(
			"shared on a stored channel",
			control.ConcurrencyShared,
			"only virtual channels can have shared concurrency",
		),
		Entry("unknown", control.Concurrency(9), "not a valid concurrency"),
	)
})
