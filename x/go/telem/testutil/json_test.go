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
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("DecodeJSON", func() {
	It("Should decode each sample of a series", func() {
		s := MustSucceed(telem.NewJSONSeriesV([]int{1, 2}, []int{3}))
		Expect(DecodeJSON[[]int](s)).To(Equal([][]int{{1, 2}, {3}}))
	})

	It("Should return an error for a sample of another type", func() {
		s := MustSucceed(telem.NewJSONSeriesV([]int{1, 2}))
		Expect(DecodeJSON[string](s)).Error().
			To(MatchError(ContainSubstring("unmarshal JSON array into Go string")))
	})
})
