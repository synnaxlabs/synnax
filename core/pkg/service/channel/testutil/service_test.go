// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package testutil_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("OpenService", func() {
	It("Should open a service that stores channels on the node", func(ctx SpecContext) {
		node := testutil.NewNode(ctx)
		statusSvc := MustOpen(status.OpenService(ctx, status.ServiceConfig{
			DB: node.DB,
		}))
		groupSvc := OpenGroups(ctx, node.DB)
		svc := OpenService(ctx, node, statusSvc, groupSvc)
		keys := MustSucceed(CreateVirtual(ctx, node.DB, svc, 2))
		var channels []channel.Channel
		Expect(svc.NewRetrieve().
			Where(channel.MatchKeys(keys...)).
			Entries(&channels).
			Exec(ctx, node.DB)).To(Succeed())
		Expect(channel.KeysFromChannels(channels)).To(ConsistOf(keys))
	})
})

var _ = Describe("OpenGroups", func() {
	It("Should apply the folder name rules of channels", func(ctx SpecContext) {
		node := testutil.NewNode(ctx)
		svc := OpenGroups(ctx, node.DB)
		Expect(svc.CreateOrRetrieve(ctx, "Stand.1", resource.TypeChannel)).Error().
			To(MatchError(validate.ErrValidation))
		g := MustSucceed(svc.CreateOrRetrieve(ctx, "Stand", resource.TypeChannel))
		var groups []group.Group
		Expect(svc.NewRetrieve().
			Where(group.MatchKeys(g.Key)).
			Entries(&groups).
			Exec(ctx, node.DB)).To(Succeed())
		Expect(groups).To(HaveExactElements(HaveField("Name", "Stand")))
	})
})

var _ = Describe("Create", func() {
	It("Should create the channel and set its key", func(ctx SpecContext) {
		node := testutil.NewNode(ctx)
		statusSvc := MustOpen(status.OpenService(ctx, status.ServiceConfig{
			DB: node.DB,
		}))
		svc := OpenService(ctx, node, statusSvc, OpenGroups(ctx, node.DB))
		ch := channel.Channel{
			Handle:     UniqueChannelName(),
			DataType: telem.Float64T,
			Virtual:  true,
		}
		Create(ctx, node.DB, svc, &ch)
		Expect(ch.Key()).ToNot(BeZero())
		var res channel.Channel
		Expect(svc.NewRetrieve().
			Where(channel.MatchKeys(ch.Key())).
			Entry(&res).
			Exec(ctx, node.DB)).To(Succeed())
		Expect(res.Handle).To(Equal(ch.Handle))
	})
})

var _ = Describe("CreateFolder", func() {
	It("Should create and return a top-level channel folder", func(ctx SpecContext) {
		node := testutil.NewNode(ctx)
		svc := OpenGroups(ctx, node.DB)
		name := UniqueChannelName()
		g := CreateFolder(ctx, node.DB, svc, name)
		Expect(g.Key).ToNot(BeZero())
		Expect(g.Name).To(Equal(name))
		Expect(g.Scope).To(Equal(resource.TypeChannel))
		Expect(g.Parent).To(BeNil())
		var res group.Group
		Expect(svc.NewRetrieve().
			Where(group.MatchKeys(g.Key)).
			Entry(&res).
			Exec(ctx, node.DB)).To(Succeed())
		Expect(res.Name).To(Equal(name))
		Expect(res.Scope).To(Equal(resource.TypeChannel))
		Expect(res.Parent).To(BeNil())
	})
})
