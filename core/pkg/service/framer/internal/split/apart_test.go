// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package split_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer"
	"github.com/synnaxlabs/synnax/pkg/service/framer/internal/split"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
)

var _ = Describe("Apart", func() {
	numbers := telem.Alignments{
		{First: telem.NewAlignment(3, 2), Step: 2, Count: 2},
		{First: telem.NewAlignment(3, 6), Step: 1, Count: 2},
	}

	It("Should start a series at each alignment that does not follow", func() {
		fr := timed(framer.Frame{}, value, clock, 0, 1, 2, 3, 4)
		text := at(telem.NewSeriesV("a", "bc", "", "d"), clock, 0)
		text.TimeRange = fr.RawSeriesAt(0).TimeRange
		fr = fr.Append(other, text)
		out := split.Apart(fr, []telem.Alignments{numbers, numbers, numbers})
		values, times := out.Get(value).Series, out.Get(clock).Series
		texts := out.Get(other).Series
		Expect(values).To(HaveLen(3))
		for i, want := range [][]int64{{1}, {2}, {3, 4}} {
			Expect(values[i]).To(MatchSeriesDataV(want...))
			Expect(values[i].Alignment).
				To(Equal(telem.NewAlignment(3, []uint32{2, 4, 6}[i])))
			Expect(values[i].Clock).To(Equal(uint32(clock)))
			Expect(values[i].TimeRange).To(Equal(telem.TimeRange{
				Start: telem.TimeStamp(want[0]) * telem.SecondTS,
				End:   telem.TimeStamp(want[len(want)-1])*telem.SecondTS + 1,
			}))
			Expect(times[i].Alignment).To(Equal(values[i].Alignment))
			Expect(times[i].TimeRange).To(Equal(values[i].TimeRange))
			Expect(texts[i].Alignment).To(Equal(values[i].Alignment))
			Expect(texts[i]).
				To(MatchSeriesDataV([][]string{{"a"}, {"bc"}, {"", "d"}}[i]...))
		}
	})

	It("Should keep a series with no alignments, and leave out a filtered one", func() {
		fr := timed(framer.Frame{}, value, clock, 0, 1, 2, 3, 4)
		fr = timed(fr, other, otherClock, 0, 5)
		out := split.Apart(
			fr.KeepKeys(set.New(value, clock, other)),
			[]telem.Alignments{numbers, numbers, nil, nil},
		)
		Expect(out.Get(value).Series).To(HaveLen(3))
		Expect(out.Get(other).Series).To(Equal(fr.Get(other).Series))
		Expect(out.Get(clock).Series).To(HaveLen(3))
		Expect(out.Get(otherClock).Series).To(BeEmpty())
		Expect(split.Apart(fr, nil)).To(Equal(fr))
	})
})
