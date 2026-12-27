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
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Retrieve", Ordered, func() {
	var x fixture
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		x = openFixture(ctx)
	})

	DescribeTable("Should name a key that no channel holds",
		func(ctx SpecContext, k channel.Key, message string) {
			var found []channel.Channel
			Expect(x.svc.NewRetrieve().
				Where(channel.MatchKeys(k)).
				Entries(&found).
				Exec(ctx, x.db)).To(SatisfyAll(
				MatchError(query.ErrNotFound),
				MatchError(ContainSubstring(message)),
			))
		},
		Entry("435", channel.Key(435), "Channels with keys [435] not found"),
		Entry("0", channel.Key(0), "Channels with keys [0] not found"),
	)

	It("Should filter channels by a search term", func(ctx SpecContext) {
		x.createIn(ctx, "a_completely_different_name", nil)
		x.createIn(ctx, "catalina", nil)
		var found []channel.Channel
		Expect(x.svc.NewRetrieve().
			Search("catalina").
			Entries(&found).
			Exec(ctx, x.db)).To(Succeed())
		Expect(found).To(HaveExactElements(HaveField("Name", "catalina")))
	})
})
