// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package service_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channelv1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Built-in name held by a folder", func() {
	It("Should start on a v0.62 store with a top-level folder named as a built-in "+
		"channel that v0.62 did not have", func(ctx SpecContext) {
		const builtIn = "sy_reference_change"
		n := testutil.NewNode(ctx)
		held := folder(builtIn)
		stored := storeV062(
			ctx,
			n,
			[]string{"pressure"},
			func(cs []channelv1.Channel) { cs[0].Group = &held.Key },
			held,
		)
		l := MustOpenContext(svctestutil.OpenLayer(ctx, n))
		var ch channel.Channel
		Expect(l.Channel.NewRetrieve().
			Where(channel.MatchNames(builtIn)).
			Entry(&ch).
			Exec(ctx, n.DB)).To(Succeed())
		Expect(l.Channel.IsBuiltIn(ch.Key())).To(BeTrue())
		var g group.Group
		Expect(l.Group.NewRetrieve().
			Where(group.MatchKeys(held.Key)).
			Entry(&g).
			Exec(ctx, n.DB)).To(Succeed())
		Expect(g.Name).To(Equal(builtIn + "_2"))
		var pressure channel.Channel
		Expect(l.Channel.NewRetrieve().
			Where(channel.MatchKeys(stored[0].Key())).
			Entry(&pressure).
			Exec(ctx, n.DB)).To(Succeed())
		Expect(pressure.Name).To(Equal("pressure"))
		Expect(pressure.Group).To(HaveValue(Equal(held.Key)))
		Expect(renameStatuses(ctx, n)).To(HaveKeyWithValue(
			builtIn+"_2",
			HaveField("Message", "Renamed folder"),
		))
	})
})
