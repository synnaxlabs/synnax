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
)

var _ = Describe("NewMultiSeriesV", func() {
	It("Should construct a multi-series from a slice of series", func() {
		s1 := telem.NewSeriesSecondsTSV(1, 2, 3)
		s2 := telem.NewSeriesSecondsTSV(4, 5, 6)
		ms := NewMultiSeriesV(s1, s2)
		Expect(ms.Len()).To(Equal(int64(6)))
	})
	It("Should sort the series by alignment on construction", func() {
		s1 := telem.NewSeriesSecondsTSV(1, 2, 3)
		s1.Alignment = telem.NewAlignment(0, 0)
		s2 := telem.NewSeriesSecondsTSV(4, 5, 6)
		s2.Alignment = telem.NewAlignment(0, 3)
		ms := NewMultiSeriesV(s2, s1)
		Expect(ms.Series[0].Alignment).To(Equal(s1.Alignment))
		Expect(ms.Series[1].Alignment).To(Equal(s2.Alignment))
	})
	It("Should sort series whose alignments are far apart", func() {
		s1 := telem.NewSeriesSecondsTSV(1, 2, 3)
		s1.Alignment = telem.NewAlignment(0, 0)
		s2 := telem.NewSeriesSecondsTSV(4, 5, 6)
		s2.Alignment = telem.NewAlignment(telem.LeadingDomain+1, 0)
		ms := NewMultiSeriesV(s2, s1)
		Expect(ms.Series[0].Alignment).To(Equal(s1.Alignment))
		Expect(ms.Series[1].Alignment).To(Equal(s2.Alignment))
	})
	It("Should hold series of different data types", func() {
		s1 := telem.NewSeriesSecondsTSV(1, 2, 3)
		s2 := telem.NewSeriesV("a", "b", "c")
		s2.Alignment = telem.NewAlignment(0, 3)
		ms := NewMultiSeriesV(s2, s1)
		Expect(ms.Series[0].DataType).To(Equal(telem.TimestampT))
		Expect(ms.Series[1].DataType).To(Equal(telem.StringT))
	})
})
