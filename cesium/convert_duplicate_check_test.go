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
	"slices"

	. "github.com/onsi/ginkgo/v2"
	"github.com/synnaxlabs/cesium/testutil/oldlayout"
	"github.com/synnaxlabs/x/telem"
)

// duplicated returns the old root of ptrs whose index.domain of key, 1 for the index or
// 2 for the data, holds its pointer at each of at twice in a row, as a corrupt
// index.domain can. The other key keeps each pointer once.
func duplicated(key int, at []int, ptrs ...oldPtr) []oldlayout.Key {
	root := oldRoot(ptrs...)
	k := &root[key-1]
	dup := make([]oldlayout.Pointer, 0, len(k.Pointers)+len(at))
	for i, p := range k.Pointers {
		dup = append(dup, p)
		if slices.Contains(at, i) {
			dup = append(dup, p)
		}
	}
	k.Pointers = dup
	return root
}

var _ = Describe("Check: the conversion of an index.domain that holds an entry twice",
	func() {
		sessions := []oldPtr{
			{1, 10, []telem.TimeStamp{10, 11, 12}},
			{1, 20, []telem.TimeStamp{20, 21}},
			{1, 30, []telem.TimeStamp{30, 31, 32, 33}},
		}
		DescribeTable("Should read each sample that the old layout reads of the root "+
			"without the second entry, with its own stamp",
			func(ctx SpecContext, key int, at ...int) {
				expectRootReads(
					ctx,
					oldRoot(sessions...),
					duplicated(key, at, sessions...),
				)
			},
			Entry("of the index, at its first pointer", 1, 0),
			Entry("of the index, at a middle pointer", 1, 1),
			Entry("of the index, at its last pointer", 1, 2),
			Entry("of the index, at each pointer", 1, 0, 1, 2),
			Entry("of the data, at a middle pointer", 2, 1),
			Entry("of the data, at each pointer", 2, 0, 1, 2),
		)
	})
