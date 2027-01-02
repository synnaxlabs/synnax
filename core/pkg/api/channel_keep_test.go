// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package api_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	apichannel "github.com/synnaxlabs/synnax/pkg/api/channel"
	apiimpact "github.com/synnaxlabs/synnax/pkg/api/impact"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/lineplot"
	"github.com/synnaxlabs/synnax/pkg/service/log"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/defaults"
	"github.com/synnaxlabs/x/telem"
)

// keepChange is a rename or a move of a channel from one folder to another.
type keepChange struct {
	// dispatch is the action of the change on /channel/dispatch.
	dispatch func(to group.Group, name string) channel.Action
	// impact is the change of ch on the plan routes.
	impact func(ch channel.Channel, to group.Group, name string) apiimpact.Change
	// moved reports whether the change moves the channel to the other folder.
	moved bool
}

var (
	keepRename = keepChange{
		dispatch: func(_ group.Group, name string) channel.Action {
			return channel.NewSetAction(
				channel.SetPayload{Path: []string{"handle"}, Value: name},
			)
		},
		impact: func(ch channel.Channel, _ group.Group, name string) apiimpact.Change {
			return apiimpact.Change{Variant: apiimpact.EditChannelChange{
				Channel: ch.Key(),
				Handle:  &name,
			}}
		},
	}
	keepMove = keepChange{
		dispatch: func(to group.Group, _ string) channel.Action {
			return channel.NewSetAction(channel.SetPayload{
				Path:  []string{"group"},
				Value: to.Key.String(),
			})
		},
		impact: func(ch channel.Channel, to group.Group, _ string) apiimpact.Change {
			return apiimpact.Change{Variant: apiimpact.MoveChannelsChange{
				Channels: []channel.Key{ch.Key()},
				Group:    &to.Key,
			}}
		},
		moved: true,
	}
)

var _ = Describe(
	"A rename or a move of a channel that a line plot and a log show",
	func() {
		DescribeTable("Should keep the channel key in the line plot and the log",
			func(ctx SpecContext, change keepChange, planned bool) {
				proj := project.Project{Name: UniqueChannelName()}
				from := group.Group{
					Name:  UniqueChannelName(),
					Scope: resource.TypeChannel,
				}
				to := group.Group{
					Name:  UniqueChannelName(),
					Scope: resource.TypeChannel,
				}
				ch := channel.Channel{
					Handle:   UniqueChannelName(),
					DataType: telem.Float32T,
					Virtual:  true,
				}
				var (
					lp lineplot.LinePlot
					l  log.Log
				)
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					if err := svc.Project.NewWriter(tx).Create(ctx, &proj); err != nil {
						return err
					}
					gw := svc.Group.NewWriter(tx)
					for _, g := range []*group.Group{&from, &to} {
						if err := gw.Create(ctx, g); err != nil {
							return err
						}
					}
					ch.Group = &from.Key
					if err := svc.Channel.NewWriter(tx).Create(ctx, &ch); err != nil {
						return err
					}
					lp = defaults.Fill(lineplot.LinePlot{
						Project:  &proj.Key,
						Name:     "keep",
						Channels: lineplot.Channels{Y1: []channel.Key{ch.Key()}},
					})
					if err := svc.LinePlot.NewWriter(tx).Create(ctx, &lp); err != nil {
						return err
					}
					l = defaults.Fill(log.Log{
						Project:  &proj.Key,
						Name:     "keep",
						Channels: []log.ChannelEntry{{Channel: ch.Key()}},
					})
					return svc.Log.NewWriter(tx).Create(ctx, &l)
				})).To(Succeed())
				name := UniqueChannelName()
				if planned {
					c := change.impact(ch, to, name)
					var res apiimpact.Response
					Expect(post(rootToken, "/api/v1/impact/plan", apiimpact.PlanRequest{
						Change: c,
					}, &res)).To(Succeed())
					Expect(
						post(rootToken, "/api/v1/impact/apply", apiimpact.ApplyRequest{
							Change: c,
							Token:  planToken(res),
						}, nil),
					).To(Succeed())
				} else {
					Expect(post(
						rootToken,
						"/api/v1/channel/dispatch",
						apichannel.DispatchRequest{
							Key:     ch.Key(),
							Actions: []channel.Action{change.dispatch(to, name)},
						},
						nil,
					)).To(Succeed())
				}
				var changed channel.Channel
				Expect(svc.Channel.NewRetrieve().
					Where(channel.MatchKeys(ch.Key())).
					Entry(&changed).
					Exec(ctx, db)).To(Succeed())
				if change.moved {
					Expect(changed.Group).To(Equal(&to.Key))
				} else {
					Expect(changed.Handle).To(Equal(name))
				}
				var storedPlot lineplot.LinePlot
				Expect(svc.LinePlot.NewRetrieve().
					Where(lineplot.MatchKeys(lp.Key)).
					Entry(&storedPlot).
					Exec(ctx, db)).To(Succeed())
				Expect(storedPlot.Channels.Y1).To(Equal([]channel.Key{ch.Key()}))
				var storedLog log.Log
				Expect(svc.Log.NewRetrieve().
					Where(log.MatchKeys(l.Key)).
					Entry(&storedLog).
					Exec(ctx, db)).To(Succeed())
				Expect(storedLog.Channels).To(HaveExactElements(
					HaveField("Channel", ch.Key()),
				))
			},
			Entry("a rename on /channel/dispatch", keepRename, false),
			Entry("a move on /channel/dispatch", keepMove, false),
			Entry("a rename on the plan routes", keepRename, true),
			Entry("a move on the plan routes", keepMove, true),
		)
	},
)

// planToken returns the token of the plan in res.
func planToken(res apiimpact.Response) string {
	GinkgoHelper()
	switch v := res.Variant.(type) {
	case apiimpact.EditChannelResponse:
		return v.Plan.Token
	case apiimpact.MoveChannelsResponse:
		return v.Plan.Token
	}
	Fail("the response holds no plan of a rename or a move")
	return ""
}
