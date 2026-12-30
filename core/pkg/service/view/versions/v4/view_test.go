// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v4_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	v4 "github.com/synnaxlabs/synnax/pkg/service/view/versions/v4"
)

var _ = Describe("View", func() {
	Describe("WithKey", func() {
		DescribeTable("Should set the key of each variant", func(view v4.View) {
			next := uuid.New()
			Expect(view.WithKey(next).GorpKey()).To(Equal(next))
			Expect(view.GorpKey()).To(Equal(uuid.UUID{}))
		},
			Entry("range", v4.View{Variant: v4.RangeView{}}),
			Entry("status", v4.View{Variant: v4.StatusView{}}),
			Entry("channel", v4.View{Variant: v4.ChannelView{}}),
		)
	})
})
