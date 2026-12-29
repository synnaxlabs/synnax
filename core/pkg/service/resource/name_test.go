// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package resource_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
)

var _ = DescribeTable("CleanName", func(name, expected string) {
	Expect(resource.CleanName(name, "Range", "1a2b3c4d-0000")).To(Equal(expected))
},
	Entry("empty", "", "Range 1a2b3c4d"),
	Entry("only spaces", "   ", "Range 1a2b3c4d"),
	Entry("only a non-breaking space", "\u00A0", "Range 1a2b3c4d"),
	Entry("a space at the start", " Tank", "Tank"),
	Entry("a space at the end", "Tank ", "Tank"),
	Entry("a tab and a line break", "\tTank\n", "Tank"),
	Entry("a non-breaking space at the end", "Tank\u00A0", "Tank"),
	Entry("spaces inside", "Tank  1", "Tank  1"),
)

var _ = DescribeTable("CleanName of a key that is not a UUID",
	func(key, expected string) {
		Expect(resource.CleanName(" ", "Device", key)).To(Equal(expected))
	},
	Entry("shorter than eight characters", "65538", "Device 65538"),
	Entry("with a space as the eighth character", "Chassis 1", "Device Chassis"),
	Entry("with a character of two bytes", "Prüfstand", "Device Prüfstan"),
)
