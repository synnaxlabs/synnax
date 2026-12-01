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

	"github.com/google/uuid"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	apichannel "github.com/synnaxlabs/synnax/pkg/api/channel"
	. "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	rbactestutil "github.com/synnaxlabs/synnax/pkg/service/access/rbac/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/schematic"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Tombstone", func() {
	It("Should delete a channel that a schematic shows and keep its path", func(
		ctx SpecContext,
	) {
		ch := channel.Channel{
			Name:     UniqueChannelName(),
			DataType: telem.Float32T,
			Virtual:  true,
		}
		proj := project.Project{Name: "tombstone"}
		var value schematic.ValueNodeConfig
		value.SetDefaults()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			if err := channelSvc.NewWriter(tx).Create(ctx, &ch); err != nil {
				return err
			}
			if err := layer.Project.NewWriter(tx).Create(ctx, &proj); err != nil {
				return err
			}
			value.Channel = ch.Key()
			return layer.Schematic.NewWriter(tx).Create(ctx, &schematic.Schematic{
				Name:    "pid",
				Project: &proj.Key,
				Nodes: []schematic.Node{{
					Key:    "value",
					Config: schematic.NodeConfig{Variant: value},
				}},
			})
		})).To(Succeed())
		grantOn(
			ctx,
			author.ResourceID(),
			[]access.Action{access.ActionDelete},
			channel.ResourceID(ch.Key()),
		)
		MustSucceed(deleteChannels(
			AuthedCtx(ctx, author),
			apichannel.DeleteRequest{Keys: channel.Keys{ch.Key()}},
		))
		var tombstones []channel.Tombstone
		Expect(gorp.NewRetrieve[channel.Key, channel.Tombstone]().
			Where(gorp.MatchKeys[channel.Key, channel.Tombstone](ch.Key())).
			Entries(&tombstones).
			Exec(ctx, db)).To(Succeed())
		Expect(tombstones).To(ConsistOf(HaveField("Name", ch.Name)))
	})

	Describe("Create at the path of a deleted channel", func() {
		var (
			dead channel.Channel
			sch  schematic.Schematic
			u    user.User
		)
		BeforeEach(func(ctx SpecContext) {
			dead = createChannel(ctx, telem.Float32T)
			proj := project.Project{Name: "heal"}
			var value schematic.ValueNodeConfig
			value.SetDefaults()
			value.Channel = dead.Key()
			sch = schematic.Schematic{
				Name: "pid",
				Nodes: []schematic.Node{{
					Key:    "value",
					Config: schematic.NodeConfig{Variant: value},
				}},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				if err := layer.Project.NewWriter(tx).Create(ctx, &proj); err != nil {
					return err
				}
				sch.Project = &proj.Key
				if err := layer.Schematic.NewWriter(tx).Create(ctx, &sch); err != nil {
					return err
				}
				return channelSvc.NewWriter(tx).Delete(ctx, dead.Key(), false)
			})).To(Succeed())
			u = MustSucceed(rbactestutil.CreateUser(
				ctx, db, rbacSvc, userSvc, user.User{Name: uuid.New().String()},
			))
			grantOn(
				ctx,
				u.ResourceID(),
				[]access.Action{access.ActionCreate},
				resource.ID{Type: resource.TypeChannel},
			)
		})
		create := func(ctx SpecContext) (apichannel.CreateResponse, error) {
			return createChannels(AuthedCtx(ctx, u), apichannel.CreateRequest{
				Channels: []apichannel.Channel{{
					Name:     dead.Name,
					DataType: telem.Float32T,
					Virtual:  true,
				}},
			})
		}
		held := func(ctx SpecContext) channel.Key {
			GinkgoHelper()
			var stored schematic.Schematic
			Expect(layer.Schematic.NewRetrieve().
				Where(schematic.MatchKeys(sch.Key)).
				Entry(&stored).
				Exec(ctx, db)).To(Succeed())
			value, ok := stored.Nodes[0].Config.Variant.(schematic.ValueNodeConfig)
			Expect(ok).To(BeTrue())
			return value.Channel
		}
		// expectRefused checks that a refused create left no channel at the path and
		// moved no link.
		expectRefused := func(ctx SpecContext) {
			GinkgoHelper()
			var atPath []channel.Channel
			Expect(channelSvc.NewRetrieve().
				Where(channel.MatchNames(dead.Name)).
				Entries(&atPath).
				Exec(ctx, db)).To(Succeed())
			Expect(atPath).To(BeEmpty())
			Expect(held(ctx)).To(Equal(dead.Key()))
		}

		It(
			"Should move a display to the new channel when the subject can update it",
			func(ctx SpecContext) {
				grantOn(
					ctx,
					u.ResourceID(),
					[]access.Action{access.ActionUpdate},
					sch.ResourceID(),
				)
				res := MustSucceed(create(ctx))
				Expect(res.Channels).To(HaveLen(1))
				Expect(held(ctx)).To(Equal(res.Channels[0].Key))
			},
		)

		It(
			"Should name a display that the subject can retrieve in a refused create",
			func(ctx SpecContext) {
				grantOn(
					ctx,
					u.ResourceID(),
					[]access.Action{access.ActionRetrieve},
					sch.ResourceID(),
				)
				Expect(create(ctx)).Error().To(SatisfyAll(
					MatchError(access.ErrDenied),
					MatchError(ContainSubstring(
						"%s cannot %s %s",
						u.ResourceID(),
						access.ActionUpdate,
						sch.ResourceID(),
					)),
				))
				expectRefused(ctx)
			},
		)

		It(
			"Should name no record when the subject cannot retrieve the display",
			func(ctx SpecContext) {
				Expect(create(ctx)).Error().To(SatisfyAll(
					MatchError(access.ErrDenied),
					MatchError(fmt.Sprintf(
						"%s cannot update a record that it cannot retrieve: %s",
						u.ResourceID(),
						access.ErrDenied,
					)),
				))
				expectRefused(ctx)
			},
		)
	})
})
