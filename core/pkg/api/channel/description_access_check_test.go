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
	"math/rand/v2"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	apichannel "github.com/synnaxlabs/synnax/pkg/api/channel"
	. "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	rbactestutil "github.com/synnaxlabs/synnax/pkg/service/access/rbac/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: a channel the subject cannot read, found by its description",
	func() {
		It("Should keep the channels the subject can read", func(ctx SpecContext) {
			u := MustSucceed(rbactestutil.CreateUser(
				ctx, db, rbacSvc, userSvc, user.User{Name: uuid.New().String()},
			))
			first := fmt.Sprintf("kw%016x", rand.Uint64())
			second := fmt.Sprintf("kw%016x", rand.Uint64())
			channels := []channel.Channel{
				{Name: first, DataType: telem.Float32T, Virtual: true},
				{
					Name:        UniqueChannelName(),
					DataType:    telem.Float32T,
					Virtual:     true,
					Description: second + " " + first,
				},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).CreateMany(ctx, &channels)
			})).To(Succeed())
			grantOn(
				ctx,
				u.ResourceID(),
				[]access.Action{access.ActionRetrieve},
				channels[0].ResourceID(),
			)
			search := func(term string) []apichannel.Channel {
				GinkgoHelper()
				return MustSucceed(retrieveChannels(
					AuthedCtx(ctx, u),
					apichannel.RetrieveRequest{SearchTerm: term},
				)).Channels
			}
			readable := HaveExactElements(HaveField("Key", channels[0].Key()))
			Expect(search(first)).To(readable)
			Expect(search(first + " " + second)).To(readable)
		})
	})
