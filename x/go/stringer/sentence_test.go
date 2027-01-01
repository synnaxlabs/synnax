// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package stringer_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/x/stringer"
)

var _ = DescribeTable("Sentence",
	func(text, expected string) {
		Expect(stringer.Sentence(text)).To(Equal(expected))
	},
	Entry("Should start with a capital and end with a period",
		"disk quota exceeded", "Disk quota exceeded."),
	Entry("Should not add a second period", "The disk is full.", "The disk is full."),
	Entry("Should keep a path at the start",
		"/data/a.log: no such file", "/data/a.log: no such file."),
	Entry("Should keep a name with an underscore at the start",
		"key_or_name is required", "key_or_name is required."),
	Entry("Should keep a name with a digit at the start",
		"can0: interface is down", "can0: interface is down."),
	Entry("Should keep a field path at the start",
		"topics.0.name: required", "topics.0.name: required."),
	Entry("Should keep a name with a capital inside at the start",
		"iOS is not supported", "iOS is not supported."),
	Entry("Should capitalize a word before a colon",
		"range: required", "Range: required."),
	Entry("Should capitalize a word with a hyphen",
		"non-empty name\nis required", "Non-empty name\nis required."),
	Entry("Should capitalize a word on a line of its own",
		"failed\nnode_1 is down", "Failed\nnode_1 is down."),
	Entry("Should add no period after a question mark",
		"did you mean: pressure?", "Did you mean: pressure?"),
	Entry("Should add no period after an exclamation mark", "stop!", "Stop!"),
	Entry("Should capitalize one word", "timeout.", "Timeout."),
	Entry("Should keep empty text", "", ""),
)

var _ = DescribeTable("Sentences",
	func(text, expected string) {
		Expect(stringer.Sentences(text)).To(Equal(expected))
	},
	Entry("Should make a sentence of one line", "disk full", "Disk full."),
	Entry("Should make a sentence of each line",
		"disk full\nbroker is down.", "Disk full.\nBroker is down."),
	Entry("Should keep an empty line", "disk full\n\nretry", "Disk full.\n\nRetry."),
	Entry("Should keep empty text", "", ""),
)
