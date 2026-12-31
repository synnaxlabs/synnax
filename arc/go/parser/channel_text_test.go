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

	DescribeTable("Should write a path that Arc reads as it is with no quotes",
		func(path string) {
			Expect(parser.ChannelText(path, free)).To(Equal(path))
		},
		Entry("a bare name", "pt_01"),
		Entry("a path", "stand.sensors.pt_01"),
	)

	DescribeTable("Should quote a path with a segment that is not one identifier",
		func(path, text string) {
			Expect(parser.ChannelText(path, free)).To(Equal(text))
			Expect(parser.PrimaryName(parser.GetPrimaryExpression(
				MustSucceed(parser.ParseExpression(text)),
			))).To(Equal(parser.Name{Head: path, Quoted: true}))
		},
		Entry("a keyword folder", "if.pt", "'if.pt'"),
		Entry("a folder named authority", "authority.pt", "'authority.pt'"),
		Entry("a keyword last segment", "stand.for", "'stand.for'"),
		Entry("true", "stand.true", "'stand.true'"),
		Entry("a type name", "f64.pt", "'f64.pt'"),
		Entry("a leading digit", "stand.1st", "'stand.1st'"),
		Entry("only digits", "2024", "'2024'"),
		Entry("a space", "Stand A.pt", "'Stand A.pt'"),
		Entry("a dash", "stand-b.pt", "'stand-b.pt'"),
		Entry("a letter outside ASCII", "caf\u00e9.pt", "'caf\u00e9.pt'"),
		Entry("a quote", "it's", `'it\'s'`),
		Entry("a line feed", "Stand\nA.pt", `'Stand\nA.pt'`),
		Entry("an empty segment", "stand..pt", "'stand..pt'"),
	)

	It("Should quote a path that taken holds", func() {
		taken := func(text string) bool { return text == "stand.pt" }
		Expect(parser.ChannelText("stand.pt", taken)).To(Equal("'stand.pt'"))
		Expect(parser.ChannelText("stand.tc", taken)).To(Equal("stand.tc"))
	})
})

var _ = Describe("QuoteHint", func() {
	It("Should give the text to write", func() {
		Expect(parser.QuoteHint("Stand A.it's")).
			To(Equal(`to name a channel, write 'Stand A.it\'s'`))
	})
})
