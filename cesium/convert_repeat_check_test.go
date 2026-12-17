// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package cesium_test

import (
	. "github.com/onsi/ginkgo/v2"
	"github.com/synnaxlabs/x/telem"
)

// A roll to a new file starts the next pointer at the end of the pointer before it, and
// v0.62 then checks the next commit only against that start, so a clock that jumps back
// after a roll writes stamps at or below the stamps before it.
var _ = Describe("Check: the conversion of stamps that a roll repeats", func() {
	DescribeTable(
		"Should read each stamp that rises above the stamps before it, as the "+
			"old layout reads it",
		expectOldReads,
		Entry("of the last stamp of the pointer before",
			oldPtr{1, 10, []telem.TimeStamp{10, 20}},
			oldPtr{2, rolled, []telem.TimeStamp{20, 30}},
		),
		Entry("of the stamps that the pointer before repeated",
			oldPtr{1, 10, []telem.TimeStamp{10, 20}},
			oldPtr{2, rolled, []telem.TimeStamp{20, 30}},
			oldPtr{3, rolled, []telem.TimeStamp{20, 30, 40}},
		),
		Entry("of stamps of the session before the session that rolled",
			oldPtr{1, 10, []telem.TimeStamp{10, 20, 30}},
			oldPtr{1, 35, []telem.TimeStamp{35, 40}},
			oldPtr{2, rolled, []telem.TimeStamp{30, 35, 40, 45, 55}},
		),
		Entry("of stamps of the pointer two before",
			oldPtr{1, 10, []telem.TimeStamp{10, 20, 30}},
			oldPtr{2, rolled, []telem.TimeStamp{40}},
			oldPtr{3, rolled, []telem.TimeStamp{20, 30, 40, 50}},
		),
		Entry("of a jump below the first pointer that rises past the last stamp",
			oldPtr{1, 10, []telem.TimeStamp{10, 20}},
			oldPtr{1, 25, []telem.TimeStamp{25, 30}},
			oldPtr{2, rolled, []telem.TimeStamp{5, 15, 35, 45}},
		),
	)
})
