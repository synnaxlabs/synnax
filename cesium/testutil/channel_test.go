// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package testutil_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/x/telem"
)

var _ = Describe("Types", func() {
	It("Should return the data type of each channel by key", func() {
		Expect(testutil.Types(
			testutil.Channel{Key: 1, IsIndex: true, DataType: telem.TimestampT},
			testutil.Channel{Key: 2, Index: 1, DataType: telem.Float32T},
		)).To(Equal(map[uint32]telem.DataType{
			1: telem.TimestampT,
			2: telem.Float32T,
		}))
	})

	It("Should return an empty map for no channels", func() {
		Expect(testutil.Types()).To(BeEmpty())
	})
})
