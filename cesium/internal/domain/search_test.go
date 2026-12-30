// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package domain_test

import (
	"bytes"
	"encoding/binary"
	"io"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/domain"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// stampsOf returns stamps as int64 values, little-endian.
func stampsOf(stamps ...telem.TimeStamp) []byte {
	b := make([]byte, 0, 8*len(stamps))
	for _, s := range stamps {
		b = binary.LittleEndian.AppendUint64(b, uint64(s))
	}
	return b
}

var _ = Describe("SearchStamps", func() {
	b := stampsOf(10, 20, 20, 30)

	DescribeTable(
		"Should give the first position that holds a stamp, or the positions around it",
		func(n int, stamp telem.TimeStamp, wantLower, wantUpper int64) {
			lower, upper := MustSucceed2(
				domain.SearchStamps(bytes.NewReader(b), telem.Size(8*n), stamp),
			)
			Expect([]int64{lower, upper}).To(Equal([]int64{wantLower, wantUpper}))
		},
		Entry("the first stamp", 4, telem.TimeStamp(10), int64(0), int64(0)),
		Entry("the first of two equal stamps", 4, telem.TimeStamp(20), int64(1),
			int64(1)),
		Entry("a stamp between two others", 4, telem.TimeStamp(25), int64(2), int64(3)),
		Entry("a stamp before all", 4, telem.TimeStamp(5), int64(-1), int64(0)),
		Entry("a stamp after all", 4, telem.TimeStamp(35), int64(3), int64(4)),
		Entry("no stamps", 0, telem.TimeStamp(10), int64(-1), int64(0)),
	)

	It("Should return the error of a read", func() {
		Expect(domain.SearchStamps(bytes.NewReader(b[:12]), 16, 15)).Error().
			To(MatchError(io.EOF))
	})
})

var _ = Describe("FirstStamp", func() {
	b := stampsOf(10, 20, 20, 30)

	DescribeTable(
		"Should give the first position in the window that holds a stamp or a later one",
		func(lo, hi int, stamp telem.TimeStamp, want int, held bool) {
			at, found := MustSucceed2(
				domain.FirstStamp(bytes.NewReader(b), int64(lo), int64(hi), stamp),
			)
			Expect(at).To(BeEquivalentTo(want))
			Expect(found).To(Equal(held))
		},
		Entry("the first of two equal stamps", 0, 4, telem.TimeStamp(20), 1, true),
		Entry("the second of them, from it", 2, 4, telem.TimeStamp(20), 2, true),
		Entry("a stamp between two others", 0, 4, telem.TimeStamp(25), 3, false),
		Entry("a stamp before the window", 1, 3, telem.TimeStamp(10), 1, false),
		Entry("a stamp at the end of the window", 0, 3, telem.TimeStamp(30), 3, false),
		Entry("an empty window", 2, 2, telem.TimeStamp(20), 2, false),
	)

	It("Should return the error of a read", func() {
		Expect(domain.FirstStamp(bytes.NewReader(b[:12]), 1, 2, 15)).Error().
			To(MatchError(io.EOF))
	})
})
