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
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Folder built-in name upgrade", func() {
	It("Should start on a v0.62 store with a top-level folder named as a built-in "+
		"channel that v0.62 did not have", func(ctx SpecContext) {
		const builtin = "sy_reference_change"
		n := testutil.NewNode(ctx)
		held := folder(builtin)
		stored := storeV062(
			ctx,
			n,
			[]string{"pressure"},
			func(cs []channelv1.Channel) { cs[0].Group = &held.Key },
			held,
		)
		l := MustOpenContext(layer.Open(ctx, n))
		var ch channel.Channel
		Expect(l.Channel.NewRetrieve().
			Where(channel.MatchHandles(builtin)).
			Entry(&ch).
			Exec(ctx, n.DB)).To(Succeed())
		Expect(l.Channel.IsBuiltin(ch.Key())).To(BeTrue())
		Expect(folderOf(ctx, n, held.Key).Handle).To(Equal(builtin + "_2"))
		var pressure channel.Channel
		Expect(l.Channel.NewRetrieve().
			Where(channel.MatchKeys(stored[0].Key())).
			Entry(&pressure).
			Exec(ctx, n.DB)).To(Succeed())
		Expect(pressure.Handle).To(Equal("pressure"))
		Expect(pressure.Group).To(HaveValue(Equal(held.Key)))
		Expect(renameStatuses(ctx, n)).To(HaveKeyWithValue(
			builtin+"_2",
			HaveField("Message", "Changed handle of folder"),
		))
	})
})
