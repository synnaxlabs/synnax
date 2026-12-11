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
	"fmt"
	"strconv"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	apichannel "github.com/synnaxlabs/synnax/pkg/api/channel"
	. "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	rbactestutil "github.com/synnaxlabs/synnax/pkg/service/access/rbac/testutil"
	calctestutil "github.com/synnaxlabs/synnax/pkg/service/calculation/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: a channel create that reads a hidden channel", func() {
	It("Should hide a channel that the calculation reads through another one",
		func(ctx SpecContext) {
			secret := createChannel(ctx, telem.Float32T)
			creator := calctestutil.Creator{
				DB:          db,
				Channel:     channelSvc,
				Calculation: layer.Calculation,
			}
			inner := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Name:       UniqueChannelName(),
				DataType:   telem.Float32T,
				Expression: fmt.Sprintf("return %s * 2", secret.Name),
			}))
			u := MustSucceed(
				rbactestutil.CreateUser(ctx, db, rbacSvc, userSvc, user.User{
					Name: "denial-" + uuid.New().String(),
				}),
			)
			grantOn(
				ctx,
				u.ResourceID(),
				[]access.Action{access.ActionCreate},
				resource.ID{Type: resource.TypeChannel},
			)
			grantOn(
				ctx,
				u.ResourceID(),
				[]access.Action{access.ActionRetrieve},
				append(
					framer.ResourceIDs(channel.Keys{inner.Key()}),
					channel.ResourceID(inner.Key()),
				)...,
			)
			Expect(createChannels(AuthedCtx(ctx, u), apichannel.CreateRequest{
				Channels: []apichannel.Channel{{
					Name:       UniqueChannelName(),
					DataType:   telem.Float32T,
					Virtual:    true,
					Expression: fmt.Sprintf("return %s * 2", inner.Name),
				}},
			})).Error().To(SatisfyAll(
				MatchError(access.ErrDenied),
				Not(MatchError(ContainSubstring(strconv.Itoa(int(secret.Key()))))),
				Not(MatchError(ContainSubstring(secret.Name))),
			))
		},
	)
})
