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
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/domain"
	"github.com/synnaxlabs/x/telem"
)

var _ = Describe("Stamp search", func() {
	stamps := []telem.TimeStamp{10, 20, 30, 40}
	encoded := func() *bytes.Reader {
		buf := make([]byte, 0, 8*len(stamps))
		for _, s := range stamps {
			buf = binary.LittleEndian.AppendUint64(buf, uint64(s))
		}
		return bytes.NewReader(buf)
	}
	DescribeTable("Should find the position of a stamp, or the positions around it",
		func(stamp telem.TimeStamp, want domain.Approximation[int64]) {
			n := int64(len(stamps))
			Expect(domain.SearchStampsAt(n, func(i int64) (telem.TimeStamp, error) {
				return stamps[i], nil
			}, stamp)).To(Equal(want))
			Expect(domain.SearchStamps(encoded(), telem.Size(8*n), stamp)).
				To(Equal(want))
		},
		Entry("a stored stamp", telem.TimeStamp(20), domain.Exactly[int64](1)),
		Entry("between two stamps", telem.TimeStamp(25), domain.Between[int64](1, 2)),
		Entry("before the first", telem.TimeStamp(5), domain.Between[int64](-1, 0)),
		Entry("after the last", telem.TimeStamp(45), domain.Between[int64](3, 4)),
	)

	It("Should allocate nothing for a stamp-at function that does not escape", func() {
		n := int64(len(stamps))
		var err error
		allocs := testing.AllocsPerRun(100, func() {
			_, err = domain.SearchStampsAt(n, func(i int64) (telem.TimeStamp, error) {
				return stamps[i], nil
			}, 25)
		})
		Expect(err).ToNot(HaveOccurred())
		Expect(allocs).To(BeZero())
	})
})
