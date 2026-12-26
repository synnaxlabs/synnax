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
	arctestutil "github.com/synnaxlabs/synnax/pkg/service/arc/testutil"
	channelv1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Arc list check", func() {
	It("Should fill the channel lists of a stored Arc when the Core starts", func(
		ctx SpecContext,
	) {
		n := testutil.NewNode(ctx)
		stored := storeV062(
			ctx,
			n,
			[]string{"lc_in", "lc_out"},
			func([]channelv1.Channel) {},
		)
		keys := storeArcs(ctx, n, []string{
			"func pass() {v f32} f32 { return v }\nlc_in -> pass() -> lc_out",
		}, nil)
		l := MustOpenContext(layer.Open(ctx, n))
		StartRun(l.Arc.Run)
		arctestutil.AwaitLists(ctx, l.Arc, n.DB, keys[0], SatisfyAll(
			HaveField("Reads", ConsistOf(stored[0].Key())),
			HaveField("Writes", ConsistOf(stored[1].Key())),
		))
	})
})
