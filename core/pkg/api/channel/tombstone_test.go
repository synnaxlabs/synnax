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

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	apichannel "github.com/synnaxlabs/synnax/pkg/api/channel"
	. "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/schematic"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Tombstone", func() {
	tombstone := func(ctx SpecContext, ch channel.Key) (channel.Tombstone, error) {
		var t channel.Tombstone
		err := gorp.BindValue(gorp.NewRetrieve[channel.Key, *channel.Tombstone]().
			Where(gorp.MatchKeys[channel.Key, *channel.Tombstone](ch)),
			&t).
			Exec(ctx, db)
		return t, err
	}

	It("Should delete a channel that a schematic shows and keep its path", func(
		ctx SpecContext,
	) {
		ch := createChannel(ctx, telem.Float32T)
		createSchematic(ctx, ch.Key())
		grantOn(
			ctx,
			author.ResourceID(),
			[]access.Action{access.ActionDelete},
			ch.ResourceID(),
		)
		MustSucceed(deleteChannels(
			AuthedCtx(ctx, author),
			apichannel.DeleteRequest{Keys: channel.Keys{ch.Key()}},
		))
		Expect(MustSucceed(tombstone(ctx, ch.Key())).Handle).To(Equal(ch.Handle))
	})

	// taker puts a channel at the path of a deleted channel, and returns its key.
	// byCreate and byMove each return the channel to delete and a taker for u, who can
	// do all that the taker needs but update the schematic.
	type taker func(ctx SpecContext) (channel.Key, error)

	byCreate := func(ctx SpecContext, u user.User) (channel.Channel, taker) {
		GinkgoHelper()
		dead := createChannel(ctx, telem.Float32T)
		grantOn(
			ctx,
			u.ResourceID(),
			[]access.Action{access.ActionCreate},
			resource.ID{Type: resource.TypeChannel},
		)
		return dead, func(ctx SpecContext) (channel.Key, error) {
			GinkgoHelper()
			res, err := createChannels(AuthedCtx(ctx, u), apichannel.CreateRequest{
				Channels: []apichannel.Channel{{
					Handle:   dead.Handle,
					DataType: telem.Float32T,
					Virtual:  true,
				}},
			})
			if err != nil {
				return 0, err
			}
			Expect(res.Channels).To(HaveLen(1))
			return res.Channels[0].Key, nil
		}
	}

	byMove := func(ctx SpecContext, u user.User) (channel.Channel, taker) {
		GinkgoHelper()
		g := createChannelGroup(ctx, UniqueChannelName())
		dead := createChannel(ctx, telem.Float32T)
		putIn(ctx, g, &dead)
		live := createNamedChannel(ctx, dead.Handle, telem.Float32T)
		grantOn(
			ctx,
			u.ResourceID(),
			[]access.Action{
				access.ActionRetrieve,
				access.ActionUpdate,
				access.ActionDelete,
			},
			g.ResourceID(),
			dead.ResourceID(),
			live.ResourceID(),
		)
		return dead, func(ctx SpecContext) (channel.Key, error) {
			if _, err := dispatch(AuthedCtx(ctx, u), apichannel.DispatchRequest{
				Key: live.Key(),
				Actions: []channel.Action{channel.NewSetAction(channel.SetPayload{
					Path:  []string{"group"},
					Value: g.Key.String(),
				})},
			}); err != nil {
				return 0, err
			}
			return live.Key(), nil
		}
	}

	DescribeTableSubtree(
		"Taking the path of a deleted channel that a schematic shows",
		func(setUp func(SpecContext, user.User) (channel.Channel, taker)) {
			var (
				u    user.User
				dead channel.Channel
				sch  schematic.Schematic
				take taker
				// before is each channel with the name of dead once dead is deleted.
				before []channel.Channel
			)
			named := func(ctx SpecContext) (chs []channel.Channel) {
				GinkgoHelper()
				Expect(channelSvc.NewRetrieve().
					Where(channel.MatchHandles(dead.Handle)).
					Entries(&chs).
					Exec(ctx, db)).To(Succeed())
				return chs
			}
			shown := func(ctx SpecContext) channel.Key {
				GinkgoHelper()
				var stored schematic.Schematic
				Expect(layer.Schematic.NewRetrieve().
					Where(schematic.MatchKeys(sch.Key)).
					Entry(&stored).
					Exec(ctx, db)).To(Succeed())
				value, ok := stored.Nodes[0].Config.Variant.(schematic.ReadoutNodeConfig)
				Expect(ok).To(BeTrue())
				return value.Channel
			}
			BeforeEach(func(ctx SpecContext) {
				u = CreateUser(ctx, db, layer)
				dead, take = setUp(ctx, u)
				sch = createSchematic(ctx, dead.Key())
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Delete(ctx, dead.Key(), false)
				})).To(Succeed())
				before = named(ctx)
				MustSucceed(tombstone(ctx, dead.Key()))
			})
			// expectRefused checks that a refused take moved no channel and no link.
			expectRefused := func(ctx SpecContext) {
				GinkgoHelper()
				Expect(named(ctx)).To(Equal(before))
				Expect(shown(ctx)).To(Equal(dead.Key()))
			}

			It(
				"Should move the schematic to the channel when the subject can update it",
				func(ctx SpecContext) {
					grantOn(
						ctx,
						u.ResourceID(),
						[]access.Action{access.ActionUpdate},
						sch.ResourceID(),
					)
					key := MustSucceed(take(ctx))
					Expect(shown(ctx)).To(Equal(key))
					Expect(retrieveChannel(ctx, key).Group).To(Equal(dead.Group))
					Expect(tombstone(ctx, dead.Key())).
						Error().To(MatchError(query.ErrNotFound))
				},
			)

			It("Should name a schematic that the subject can retrieve but not update",
				func(ctx SpecContext) {
					GrantRetrieve(ctx, db, layer, u, sch.ResourceID())
					Expect(take(ctx)).Error().To(deniedOn(
						u.ResourceID(),
						access.ActionUpdate,
						sch.ResourceID(),
					))
					expectRefused(ctx)
				})

			It("Should name no record when the subject cannot retrieve the schematic",
				func(ctx SpecContext) {
					Expect(take(ctx)).Error().To(SatisfyAll(
						MatchError(access.ErrDenied),
						MatchError(fmt.Sprintf(
							"subject %s cannot update a record that it cannot retrieve: %s",
							u.ResourceID(),
							access.ErrDenied,
						)),
					))
					expectRefused(ctx)
				})
		},
		Entry("by a create", byCreate),
		Entry("by a move", byMove),
	)
})
