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
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channelv1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Untyped built-in name upgrade", func() {
	const builtin = "sy_task_cmd"

	expectBuiltin := func(ctx SpecContext, n testutil.Node, l *service.Layer) {
		GinkgoHelper()
		var ch channel.Channel
		Expect(l.Channel.NewRetrieve().
			Where(channel.MatchHandles(builtin)).
			Entry(&ch).
			Exec(ctx, n.DB)).To(Succeed())
		Expect(ch.DataType).To(Equal(telem.JSONT))
		Expect(l.Channel.IsBuiltin(ch.Key())).To(BeTrue())
	}

	It("Should start on a v0.62 channel with no data type that holds a built-in's name",
		func(ctx SpecContext) {
			n := testutil.NewNode(ctx)
			stored := storeV062(
				ctx,
				n,
				[]string{builtin},
				func(cs []channelv1.Channel) { cs[0].DataType = "" },
			)
			l := MustOpenContext(layer.Open(ctx, n))
			expectBuiltin(ctx, n, l)
			// The upgrade deletes each channel with no data type that nothing holds.
			Expect(l.Channel.NewRetrieve().
				Where(channel.MatchKeys(stored[0].Key())).
				Exists(ctx, n.DB)).To(BeFalse())
		})

	It("Should start on a v0.62 calculation with no data type that holds a built-in's "+
		"name", func(ctx SpecContext) {
		n := testutil.NewNode(ctx)
		stored := storeV062(
			ctx,
			n,
			[]string{builtin},
			func(cs []channelv1.Channel) {
				cs[0].DataType = ""
				cs[0].Expression = "x f32 := 1.0"
			},
		)
		l := MustOpenContext(layer.Open(ctx, n))
		expectBuiltin(ctx, n, l)
		// The upgrade keeps a calculation with no data type, under a free name.
		Expect(handlesOf(ctx, n, stored)).
			To(HaveKeyWithValue(stored[0].Key(), builtin+"_2"))
		Expect(renameStatuses(ctx, n)).To(HaveKey(builtin + "_2"))
	})

	It("Should start on a v0.62 channel with no data type whose name the upgrade "+
		"renames", func(ctx SpecContext) {
		n := testutil.NewNode(ctx)
		stored := storeV062(
			ctx,
			n,
			[]string{"stand.pt"},
			func(cs []channelv1.Channel) { cs[0].DataType = "" },
		)
		l := MustOpenContext(layer.Open(ctx, n))
		Expect(l.Channel.NewRetrieve().
			Where(channel.MatchKeys(stored[0].Key())).
			Exists(ctx, n.DB)).To(BeFalse())
		Expect(renameStatuses(ctx, n)).To(BeEmpty())
	})
})
