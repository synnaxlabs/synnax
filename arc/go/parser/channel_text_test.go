// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package parser_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/parser"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("ChannelText", func() {
	free := func(string) bool { return false }

	DescribeTable("Should write a path whose every segment is one identifier",
		func(path string, cfg parser.Config) {
			Expect(MustBeOk(parser.ChannelText(path, cfg, free))).To(Equal(path))
		},
		Entry("a bare name", "pt_01", parser.Config{}),
		Entry("a path", "stand.sensors.pt_01", parser.Config{}),
		Entry("a dashed folder while dashed names are on", "stand-b.pt",
			parser.Config{AllowDashedNames: true}),
	)

	DescribeTable("Should refuse a path with a segment that is not one identifier",
		func(path string, cfg parser.Config) {
			text, ok := parser.ChannelText(path, cfg, free)
			Expect(ok).To(BeFalse())
			Expect(text).To(BeEmpty())
		},
		Entry("a keyword folder", "if.pt", parser.Config{}),
		Entry("a keyword last segment", "stand.return", parser.Config{}),
		Entry("true", "stand.true", parser.Config{}),
		Entry("a type name", "f64.pt", parser.Config{}),
		Entry("a leading digit", "stand.1st", parser.Config{}),
		Entry("a space", "Stand A.pt", parser.Config{}),
		Entry("an empty segment", "stand..pt", parser.Config{}),
		Entry("an empty path", "", parser.Config{}),
		Entry("a dash while dashed names are off", "stand-b.pt", parser.Config{}),
	)

	It("Should refuse a path that taken holds", func() {
		taken := func(text string) bool { return text == "stand.pt" }
		_, ok := parser.ChannelText("stand.pt", parser.Config{}, taken)
		Expect(ok).To(BeFalse())
		Expect(MustBeOk(parser.ChannelText("stand.tc", parser.Config{}, taken))).
			To(Equal("stand.tc"))
	})
})
