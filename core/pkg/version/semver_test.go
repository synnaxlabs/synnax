// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package version_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/version"
)

var _ = Describe("IsDev", func() {
	DescribeTable(
		"Should report whether a version belongs to a dev build",
		func(v string, dev bool) { Expect(version.IsDev(v)).To(Equal(dev)) },
		Entry("unstamped", "0.0.0", true),
		Entry("stamped by CI", "0.0.0-dev.0.60.1.abc1234", true),
		Entry("numeric commit", "0.0.0-dev.0123456", true),
		Entry("release", "0.60.1", false),
		Entry("candidate", "0.60.0-rc.1", false),
	)
})

var _ = Describe("Valid", func() {
	DescribeTable(
		"Should report whether a version is valid semver",
		func(v string, valid bool) { Expect(version.Valid(v)).To(Equal(valid)) },
		Entry("release", "0.60.1", true),
		Entry("candidate", "0.60.0-rc.1", true),
		Entry("v prefix", "v0.60.1", false),
		Entry("short", "0.61", false),
		Entry("build metadata", "0.61.0+build", false),
		Entry("empty", "", false),
		Entry("garbage", "garbage", false),
		Entry("multi-part candidate", "1.2.3-alpha.1.x-y", true),
		Entry("large numbers", "123456789012345678901234567890.0.0", true),
		Entry("leading zero", "0.060.1", false),
		Entry("numeric candidate with a leading zero", "0.60.0-rc.01", false),
		Entry("empty candidate identifier", "0.60.0-rc..1", false),
		Entry("invalid candidate character", "0.60.0-rc_1", false),
		Entry("empty build metadata", "0.60.0+", false),
		Entry("four parts", "0.60.1.2", false),
	)
})

var _ = Describe("Compare", func() {
	DescribeTable(
		"Should order versions",
		func(a, b string, order int) { Expect(version.Compare(a, b)).To(Equal(order)) },
		Entry("equal", "0.60.0", "0.60.0", 0),
		Entry("older patch", "0.60.0", "0.60.1", -1),
		Entry("newer minor", "0.61.0", "0.60.5", 1),
		Entry("candidate before its release", "0.60.0-rc.1", "0.60.0", -1),
		Entry("numeric candidates", "0.60.0-rc.10", "0.60.0-rc.9", 1),
		Entry("invalid before valid", "garbage", "0.60.0", -1),
		Entry("valid after invalid", "0.60.0", "garbage", 1),
		Entry("two invalid", "garbage", "0.61", 0),
		Entry("newer major", "1.0.0", "0.99.99", 1),
		Entry("numbers by value", "0.10.0", "0.9.0", 1),
		Entry("numeric before alphanumeric", "0.60.0-1", "0.60.0-rc", -1),
		Entry("alphanumeric by ASCII", "0.60.0-beta", "0.60.0-alpha", 1),
		Entry("shorter candidate first", "0.60.0-rc", "0.60.0-rc.1", -1),
		Entry("build metadata ignored", "0.60.0+a", "0.60.0+b", 0),
	)
})
