// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v2_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	v2 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v2"
	"github.com/synnaxlabs/x/encoding/orc"
	filter "github.com/synnaxlabs/x/filter/versions/v0"
	"github.com/synnaxlabs/x/types"
)

var _ = Describe("Channel", func() {
	It("Should keep the stored name", func() {
		Expect(types.Name[v2.Channel]()).To(Equal("Channel"))
		Expect(types.Name[*v2.Channel]()).To(Equal("Channel"))
	})

	DescribeTable("Should preserve the used filter", func(used *filter.Bool) {
		original := v2.Where{Used: used, Calculated: new(false)}
		w := orc.NewWriter(0)
		Expect(original.EncodeOrc(w)).To(Succeed())
		var decoded v2.Where
		r := orc.NewReader(nil)
		r.ResetBytes(w.Bytes())
		Expect(decoded.DecodeOrc(r)).To(Succeed())
		Expect(decoded).To(Equal(original))
	},
		Entry("absent", (*filter.Bool)(nil)),
		Entry("unused", &filter.Bool{Eq: new(false)}),
		Entry("used", &filter.Bool{Eq: new(true)}),
	)
})

var _ = Describe("RetiredClock", func() {
	DescribeTable("CopyOwed", func(extra *v2.Key, copied, want bool) {
		Expect(v2.RetiredClock{Extra: extra, Copied: copied}.CopyOwed()).To(Equal(want))
	},
		Entry("a channel with no copy yet", new(v2.Key(4)), false, true),
		Entry("a channel with its copy", new(v2.Key(4)), true, false),
		Entry("no channel", nil, false, false),
	)
})
