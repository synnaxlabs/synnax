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
	Entry("Should keep empty text", "", ""),
)
