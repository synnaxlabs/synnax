// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package security_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/security"
)

var _ = Describe("FIPSMode", func() {
	DescribeTable(
		"Should follow the setting and the operating system",
		func(setting *bool, system, on, conflict bool) {
			gotOn, gotConflict := security.FIPSMode(setting, system)
			Expect(gotOn).To(Equal(on))
			Expect(gotConflict).To(Equal(conflict))
		},
		Entry("system on, not set", nil, true, true, false),
		Entry("system on, true", new(true), true, true, false),
		Entry("system on, false", new(false), true, true, true),
		Entry("system off, true", new(true), false, true, false),
		Entry("system off, not set", nil, false, false, false),
		Entry("system off, false", new(false), false, false, false),
	)
})
