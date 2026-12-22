// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package channels_test

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/stl/channels"
	stltest "github.com/synnaxlabs/arc/stl/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
)

var _ = Describe("An index written by name in a later cycle", func() {
	const (
		data uint32 = 1
		idx  uint32 = 2
	)
	writeIndex := func(s *channels.ProgramState, ts telem.TimeStamp) {
		GinkgoHelper()
		rt, _ := openHost(s)
		rt.CallVoid(
			context.Background(),
			channels.Name,
			"write_i64",
			stltest.U32(idx),
			stltest.I64(int64(ts)),
		)
	}
	It("Should write the index after an earlier cycle gave its time to a channel",
		func() {
			s := newState([]channels.Digest{
				{Key: data, DataType: telem.Float64T, Index: idx},
				{Key: idx, DataType: telem.TimestampT, Index: idx},
			})
			first := flushNow + 5*telem.SecondTS
			writeIndex(s, first)
			writeValue(s, data, telem.NewSeriesV(1.0))
			fr, _, _ := s.Flush(telem.Frame[uint32]{}, flushNow)
			Expect(fr.Get(data).Series[0]).To(MatchSeries(telem.NewSeriesV(1.0)))
			Expect(fr.Get(idx).Series[0]).To(MatchSeries(telem.NewSeriesV(first)))

			second := first + telem.SecondTS
			writeIndex(s, second)
			fr, _, changed := s.Flush(telem.Frame[uint32]{}, flushNow+telem.SecondTS)
			Expect(changed).To(BeTrue())
			Expect(fr.Get(data).Series).To(BeEmpty())
			Expect(fr.Get(idx).Series).To(HaveLen(1))
			Expect(fr.Get(idx).Series[0]).To(MatchSeries(telem.NewSeriesV(second)))
		})
})
