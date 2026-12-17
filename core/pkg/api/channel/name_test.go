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
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api"
	apichannel "github.com/synnaxlabs/synnax/pkg/api/channel"
	. "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	rbactestutil "github.com/synnaxlabs/synnax/pkg/service/access/rbac/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/filter"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Names", func() {
	DescribeTable("Should find a channel by the decomposed form of its stored name",
		func(ctx SpecContext, match func(name string) channel.Where) {
			u := MustSucceed(rbactestutil.CreateUser(
				ctx, db, rbacSvc, userSvc, user.User{Name: uuid.New().String()},
			))
			grantOn(
				ctx,
				u.ResourceID(),
				[]access.Action{access.ActionRetrieve},
				resource.ID{Type: resource.TypeChannel},
			)
			name := UniqueChannelName()
			ch := channel.Channel{Name: name, DataType: telem.Float32T, Virtual: true}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).Create(ctx, &ch)
			})).To(Succeed())
			// A Core with name validation off stored a name in NFC outside the rule.
			stored := ch
			stored.Name = name + "_\u00E9"
			Expect(
				gorp.WrapWriter[channel.Key, *channel.Channel](db).Set(ctx, &stored),
			).
				To(Succeed())
			where := match(name + "_e\u0301")
			res := MustSucceed(retrieveChannels(
				AuthedCtx(ctx, u),
				apichannel.RetrieveRequest{Where: &where},
			))
			Expect(res.Channels).To(HaveLen(1))
			Expect(res.Channels[0].Key).To(Equal(ch.Key()))
		},
		Entry("an equal match", func(name string) channel.Where {
			return channel.Where{Name: &filter.String{Eq: &name}}
		}),
		Entry("a match in a branch of an or", func(name string) channel.Where {
			return channel.Where{
				Or: []channel.Where{{Name: &filter.String{In: []string{name}}}},
			}
		}),
	)

	Describe("A name clash", func() {
		codec := api.NewErrorCodec()
		// wire returns the payload that a client gets for err.
		wire := func(err error) errors.Payload { return codec.Encode(err, false) }

		It("Should reach a client as a validation error on the channel's name", func(
			ctx SpecContext,
		) {
			name := UniqueChannelName()
			createNamedChannel(ctx, name, telem.Float32T)
			chs := []channel.Channel{
				{Name: UniqueChannelName(), DataType: telem.Float32T, Virtual: true},
				{Name: name, DataType: telem.Float32T, Virtual: true},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).CreateMany(ctx, &chs)
			})).To(WithTransform(wire, Equal(wire(validate.PathedError(
				validate.Errorf(
					"a channel named '%s' already exists at the top level",
					name,
				),
				"1",
				"name",
			)))))
		})

		It("Should reach a client as a validation error on the folder's name", func(
			ctx SpecContext,
		) {
			name := UniqueChannelName()
			createChannelGroup(ctx, name)
			g := group.Group{Name: name, Scope: resource.TypeChannel}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return groupSvc.NewWriter(tx).Create(ctx, &g)
			})).To(WithTransform(wire, Equal(wire(validate.PathedError(
				validate.Errorf(
					"a group named '%s' already exists at the top level",
					name,
				),
				"name",
			)))))
		})
	})
})
