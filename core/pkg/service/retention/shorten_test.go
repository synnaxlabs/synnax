// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package retention_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/retention"
	"github.com/synnaxlabs/x/telem"
)

var _ = Describe("Shortens", func() {
	var (
		first, second = uuid.New(), uuid.New()
		month         = new(30 * telem.Day)
		week          = new(7 * telem.Day)
		inAny         = func(keep *telem.TimeSpan) retention.Protection {
			return retention.Protection{Keep: keep}
		}
		in = func(l uuid.UUID, keep *telem.TimeSpan) retention.Protection {
			return retention.Protection{Label: &l, Keep: keep}
		}
		rule = func(keep *telem.TimeSpan, longer ...retention.Protection) retention.Rule {
			return retention.Rule{Keep: keep, KeepLonger: longer}
		}
	)

	DescribeTable("Should find data that the second rule keeps for less time",
		func(prev, next retention.Rule) {
			Expect(retention.Shortens(prev, next)).To(BeTrue())
		},
		Entry("a shorter base time", rule(month), rule(week)),
		Entry("a base time after no rule", retention.Rule{}, rule(month)),
		Entry("a time after forever in an entry",
			rule(week, inAny(nil)), rule(week, inAny(month))),
		Entry("no entry for a label", rule(week, in(first, month)), rule(week)),
		Entry("an entry for another label",
			rule(week, in(first, month)), rule(week, in(second, month))),
		Entry("an entry for a label after one for any range",
			rule(week, inAny(month)), rule(week, in(first, month))),
	)

	DescribeTable("Should find none when the second rule keeps all data as long",
		func(prev, next retention.Rule) {
			Expect(retention.Shortens(prev, next)).To(BeFalse())
		},
		Entry("an equal rule",
			rule(week, in(first, month)), rule(week, in(first, month))),
		Entry("a longer base time", rule(week), rule(month)),
		Entry("no rule", rule(week), retention.Rule{}),
		Entry("the entries in another order",
			rule(week, in(first, month), in(second, nil)),
			rule(week, in(second, nil), in(first, month))),
		Entry("an entry for any range after one for a label",
			rule(week, in(first, month)), rule(week, inAny(month))),
		Entry("a base time as long as the lost entry",
			rule(week, in(first, month)), rule(month)),
	)

	It("Should compare the rules of two targets", func() {
		folder, own := rule(month), rule(week)
		folder.Target = new(group.ResourceID(uuid.New()))
		own.Target = new(channel.ResourceID(channel.Key(1)))
		Expect(retention.Shortens(folder, own)).To(BeTrue())
		Expect(retention.Shortens(own, folder)).To(BeFalse())
	})
})
