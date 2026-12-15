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
