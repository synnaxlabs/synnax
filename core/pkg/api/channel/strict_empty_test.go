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
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	apichannel "github.com/synnaxlabs/synnax/pkg/api/channel"
	. "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	rbactestutil "github.com/synnaxlabs/synnax/pkg/service/access/rbac/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/filter"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Strict retrieve of an empty where", func() {
	var (
		u             user.User
		shown, hidden group.Group
		name, solo    string
		inShown       channel.Channel
		inHidden      channel.Channel
		alone         channel.Channel
		extra         []channel.Key
	)
	// store writes chs past the writer, as a v0.62 Core stored them.
	store := func(ctx SpecContext, chs ...channel.Channel) {
		GinkgoHelper()
		Expect(gorp.WrapWriter[channel.Key, *channel.Channel](db).
			Set(ctx, lo.ToSlicePtr(chs)...)).To(Succeed())
		extra = append(extra, channel.KeysFromChannels(chs)...)
	}
	BeforeEach(func(ctx SpecContext) {
		extra = nil
		u = MustSucceed(rbactestutil.CreateUser(
			ctx, db, rbacSvc, userSvc, user.User{Name: uuid.New().String()},
		))
		shown = createChannelGroup(ctx, UniqueChannelName())
		hidden = createChannelGroup(ctx, UniqueChannelName())
		name, solo = UniqueChannelName(), UniqueChannelName()
		inShown = storedChannel(name, 1_000_901, &shown.Key)
		inHidden = storedChannel(name, 1_000_902, &hidden.Key)
		alone = storedChannel(solo, 1_000_903, &shown.Key)
		store(ctx, inShown, inHidden, alone)
		DeferCleanup(func(ctx SpecContext) {
			Expect(gorp.WrapWriter[channel.Key, *channel.Channel](db).
				Delete(ctx, extra...)).To(Succeed())
		})
		grantOn(
			ctx,
			u.ResourceID(),
			[]access.Action{access.ActionRetrieve},
			resource.ID{Type: resource.TypeChannel},
			shown.ResourceID(),
		)
	})
	retrieve := func(
		ctx SpecContext,
		where channel.Where,
	) (apichannel.RetrieveResponse, error) {
		return retrieveChannels(AuthedCtx(ctx, u), apichannel.RetrieveRequest{
			Where:  &where,
			Strict: true,
		})
	}
	DescribeTable("Should refuse a strict where and return no channel",
		func(ctx SpecContext, where channel.Where) {
			Expect(retrieve(ctx, where)).Error().To(MatchError(ContainSubstring(
				"where: a strict retrieve takes only key, name, and path matches",
			)))
		},
		Entry("that holds no match", channel.Where{}),
		Entry("of an or with an empty branch", channel.Where{Or: []channel.Where{
			{Name: &filter.String{In: []string{UniqueChannelName()}}},
			{},
		}}),
		Entry("with an empty and", channel.Where{And: []channel.Where{}}),
	)
})
