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
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Channel dispatch text checks", func() {
	fn := func(body string) string {
		return "func a() f64 {\n    return " + body + "\n}"
	}
	createData := func(ctx SpecContext, g *group.Key) channel.Channel {
		GinkgoHelper()
		ch := channel.Channel{
			Handle:   UniqueChannelName(),
			DataType: telem.Float32T,
			Virtual:  true,
			Group:    g,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Channel.NewWriter(tx).Create(ctx, &ch)
		})).To(Succeed())
		return ch
	}
	createArc := func(ctx SpecContext, raw string) arc.Key {
		GinkgoHelper()
		a := arc.Arc{Variant: arc.AutomationArc{Base: arc.Base{
			Name: UniqueChannelName(),
			Source: arc.Source{Variant: arc.TextSource{
				Text: text.Text{Raw: raw},
			}},
		}}}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Arc.NewWriter(tx).Create(ctx, &a)
		})).To(Succeed())
		return a.Base().Key
	}
	arcText := func(ctx SpecContext, key arc.Key) string {
		GinkgoHelper()
		src, ok := MustSucceed2(svc.Arc.ReadText(ctx, db, key))
		Expect(ok).To(BeTrue())
		return src.Source
	}
	rename := func(key channel.Key, name string) apichannel.DispatchRequest {
		return apichannel.DispatchRequest{
			Key: key,
			Actions: []channel.Action{
				channel.NewSetAction(
					channel.SetPayload{Path: []string{"handle"}, Value: name},
				),
			},
		}
	}
	// batch posts reqs as one request to /batch. A batch.Payload does not encode, so
	// the body is a map.
	batch := func(reqs ...apichannel.DispatchRequest) error {
		entries := make([]map[string]any, len(reqs))
		for i, req := range reqs {
			entries[i] = map[string]any{"endpoint": "/channel/dispatch", "payload": req}
		}
		return post(
			rootToken,
			"/api/v1/batch",
			map[string]any{"requests": entries},
			nil,
		)
	}

	It("Should edit the Arc text through two renames of one channel in one batch",
		func(ctx SpecContext) {
			ch := createData(ctx, nil)
			key := createArc(ctx, fn(ch.Handle))
			middle, last := UniqueChannelName(), UniqueChannelName()
			Expect(batch(rename(ch.Key(), middle), rename(ch.Key(), last))).
				To(Succeed())
			Expect(arcText(ctx, key)).To(Equal(fn(last)))
		},
	)

	It("Should swap the names in the Arc text when one batch swaps two channel names",
		func(ctx SpecContext) {
			a, b := createData(ctx, nil), createData(ctx, nil)
			key := createArc(ctx, fn(a.Handle+" - "+b.Handle))
			Expect(batch(
				rename(a.Key(), UniqueChannelName()),
				rename(b.Key(), a.Handle),
				rename(a.Key(), b.Handle),
			)).To(Succeed())
			Expect(arcText(ctx, key)).To(Equal(fn(b.Handle + " - " + a.Handle)))
		},
	)

	DescribeTable("Should edit a calculation that names the channel twice, by bare "+
		"name or by path", func(ctx SpecContext, inFolder bool) {
		ref := func(name string) string { return name }
		var g *group.Key
		if inFolder {
			f := group.Group{Name: UniqueChannelName(), Scope: resource.TypeChannel}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Group.NewWriter(tx).Create(ctx, &f)
			})).To(Succeed())
			g = &f.Key
			ref = func(name string) string { return f.Name + "." + name }
		}
		x := createData(ctx, g)
		calc := calculation.Calculation{
			Expression: "return " + ref(x.Handle) + " + " + ref(x.Handle),
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			_, err := svc.Calculation.NewWriter(tx).CreateOutput(
				ctx,
				&calc,
				channel.Channel{Handle: UniqueChannelName()},
			)
			return err
		})).To(Succeed())
		y := UniqueChannelName()
		Expect(
			post(rootToken, "/api/v1/channel/dispatch", rename(x.Key(), y), nil),
		).To(Succeed())
		src, ok := MustSucceed2(svc.Calculation.ReadText(ctx, db, calc.Key))
		Expect(ok).To(BeTrue())
		Expect(src.Source).To(Equal("return " + ref(y) + " + " + ref(y)))
	},
		Entry("a bare name of a channel at the top", false),
		Entry("a path of a channel in a folder", true),
	)
})
