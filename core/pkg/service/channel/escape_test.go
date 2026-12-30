// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package channel_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
)

var _ = DescribeTable("EscapeName",
	func(name, expected string) {
		Expect(channel.EscapeName(name)).To(Equal(expected))
	},
	Entry("keep an identifier", "tank_Level2", "tank_Level2"),
	Entry("replace each other character", "Tank 1.level-é", "Tank_1_level__"),
	Entry("put an underscore before a first digit", "2nd tank", "_2nd_tank"),
	Entry("return an underscore for an empty name", "", "_"),
)
