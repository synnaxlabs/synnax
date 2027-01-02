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
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/gorp"
	apichannel "github.com/synnaxlabs/synnax/pkg/api/channel"
	. "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	rbactestutil "github.com/synnaxlabs/synnax/pkg/service/access/rbac/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Dispatch text checks", func() {
	DescribeTable("Should apply a dispatch that changes no path for a subject that "+
		"cannot update an Arc that names the channel",
		func(ctx SpecContext, act func(ch channel.Channel) channel.Action) {
			g := createChannelGroup(ctx, UniqueChannelName())
			ch := channel.Channel{
				Handle:   UniqueChannelName(),
				DataType: telem.Float32T,
				Virtual:  true,
				Group:    &g.Key,
			}
			raw := "func a() f64 {\n    return " + ch.Handle + "\n}"
			a := arc.Arc{Variant: arc.AutomationArc{Base: arc.Base{
				Name: UniqueChannelName(),
				Source: arc.Source{
					Variant: arc.TextSource{Text: text.Text{Raw: raw}},
				},
			}}}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				if err := channelSvc.NewWriter(tx).Create(ctx, &ch); err != nil {
					return err
				}
				return layer.Arc.NewWriter(tx).Create(ctx, &a)
			})).To(Succeed())
			u := MustSucceed(rbactestutil.CreateUser(
				ctx, db, rbacSvc, userSvc, user.User{Name: UniqueChannelName()},
			))
			grantOn(
				ctx,
				u.ResourceID(),
				[]access.Action{access.ActionUpdate},
				channel.ResourceID(ch.Key()),
			)
			grantOn(
				ctx,
				u.ResourceID(),
				[]access.Action{access.ActionRetrieve},
				a.ResourceID(),
			)
			MustSucceed(dispatch(AuthedCtx(ctx, u), apichannel.DispatchRequest{
				Key:     ch.Key(),
				Actions: []channel.Action{act(ch)},
			}))
			Expect(retrieveChannel(ctx, ch.Key()).Handle).To(Equal(ch.Handle))
			src, ok := MustSucceed2(layer.Arc.ReadText(ctx, db, a.Base().Key))
			Expect(ok).To(BeTrue())
			Expect(src.Source).To(Equal(raw))
		},
		Entry("a rename to its own name", func(ch channel.Channel) channel.Action {
			return channel.NewSetAction(
				channel.SetPayload{Path: []string{"handle"}, Value: ch.Handle},
			)
		}),
		Entry("a move to its own folder", func(ch channel.Channel) channel.Action {
			return channel.NewSetAction(channel.SetPayload{
				Path:  []string{"group"},
				Value: ch.Group.String(),
			})
		}),
	)
})
