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
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/gorp"
	apichannel "github.com/synnaxlabs/synnax/pkg/api/channel"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("A channel dispatch that renames and moves a channel", func() {
	DescribeTable("Should edit the Arc text that names the channel once, through the "+
		"route as the layer binds it",
		func(ctx SpecContext, batched bool) {
			from := group.Group{Name: UniqueChannelName(), Scope: resource.TypeChannel}
			to := group.Group{Name: UniqueChannelName(), Scope: resource.TypeChannel}
			ch := channel.Channel{
				Name:     UniqueChannelName(),
				DataType: telem.Float32T,
				Virtual:  true,
			}
			fn := func(body string) string {
				return "func a() f64 {\n    return " + body + "\n}"
			}
			a := arc.Arc{Variant: arc.AutomationArc{Base: arc.Base{
				Name: UniqueChannelName(),
				Source: arc.Source{Variant: arc.TextSource{Text: text.Text{
					Raw: fn(ch.Name + " + " + from.Name + "." + ch.Name),
				}}},
			}}}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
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
				return svc.Arc.NewWriter(tx).Create(ctx, &a)
			})).To(Succeed())
			name := UniqueChannelName()
			req := apichannel.DispatchRequest{
				Key: ch.Key(),
				Actions: []channel.Action{
					channel.NewRenameAction(channel.RenamePayload{Name: name}),
					channel.NewSetAction(channel.SetPayload{
						Path:  []string{"group"},
						Value: to.Key.String(),
					}),
				},
			}
			if batched {
				// A batch.Payload does not encode, so the body is a map.
				Expect(post(rootToken, "/api/v1/batch", map[string]any{
					"requests": []map[string]any{
						{"endpoint": "/channel/dispatch", "payload": req},
					},
				}, nil)).To(Succeed())
			} else {
				Expect(post(rootToken, "/api/v1/channel/dispatch", req, nil)).
					To(Succeed())
			}
			src, ok := MustSucceed2(svc.Arc.ReadText(ctx, db, a.Base().Key))
			Expect(ok).To(BeTrue())
			Expect(src).To(Equal(fn(name + " + " + to.Name + "." + name)))
		},
		Entry("on its own route", false),
		Entry("in a batch", true),
	)
})
