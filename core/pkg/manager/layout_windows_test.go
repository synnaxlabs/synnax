// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build windows

package manager_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/manager"
)

var _ = DescribeTable("InVersion",
	func(version string, has bool) {
		Expect(manager.InVersion(version)).To(Equal(has))
	},
	Entry("the last version without the tool", "0.62.1", false),
	Entry("a candidate of the first version with the tool", "0.63.0-rc.1", true),
	Entry("the first version with the tool", "0.63.0", true),
	Entry("a later version", "0.63.1", true),
	Entry("a development build", "0.0.0-dev", true),
)
