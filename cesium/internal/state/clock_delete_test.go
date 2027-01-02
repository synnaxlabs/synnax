// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package state_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("The free parts of a clock delete", func() {
	var s *state.State
	BeforeEach(func() {
		s = MustSucceed(state.Open(config(&appended{}), sample()))
		run(s)
	})
	// spans returns the time range of each free part of d.
	spans := func(d *state.Delete) []telem.TimeRange {
		out := make([]telem.TimeRange, 0, len(d.Free))
		for _, f := range d.Free {
			out = append(out, f.TimeRange)
		}
		return out
	}
	// clock is the key of clock 5, as a writer that writes it names it.
	clock := state.WriterKey{Key: 5, DataType: 7}
	// data is a key on clock 5 that the delete does not name.
	data := state.WriterKey{Key: 7, DataType: 4}
	DescribeTable(
		"Should leave the reach of a writer claim of the clock out of the free parts",
		func(
			ctx SpecContext,
			keys []state.WriterKey,
			bounded,
			idle bool,
			free []telem.TimeRange,
		) {
			w := MustSucceed(s.OpenWriter(ctx, state.WriterConfig{
				Keys:    keys,
				Clock:   5,
				Start:   35,
				Bounded: bounded,
				Idle:    idle,
			}))
			d := MustSucceed(
				beginDelete(s, []uint32{6}, s.Drops(), 0, 100, 5),
			)
			Expect(spans(d)).To(ConsistOf(free))
			Expect(d.Release()).To(Succeed())
			Expect(w.Close()).To(Succeed())
		},
		Entry(
			"from its start to the end of time for a writer that does not write the "+
				"clock, even when the claim is bounded",
			[]state.WriterKey{data},
			true,
			false,
			[]telem.TimeRange{{Start: 0, End: 35}},
		),
		Entry(
			"from its start to its end for a bounded writer that writes the clock",
			[]state.WriterKey{clock, data},
			true,
			false,
			[]telem.TimeRange{{Start: 0, End: 35}, {Start: 36, End: 100}},
		),
		Entry(
			"from the newest sample before its start for a writer that writes the clock",
			[]state.WriterKey{clock, data},
			false,
			false,
			[]telem.TimeRange{{Start: 0, End: 30}},
		),
		Entry(
			"but not for an idle writer",
			[]state.WriterKey{clock, data},
			false,
			true,
			[]telem.TimeRange{{Start: 0, End: 100}},
		),
	)

	It("Should free all of the range when no key outside the delete uses the clock",
		func() {
			d := MustSucceed(
				beginDelete(s, []uint32{6}, s.Drops(), 0, 100, 5),
			)
			Expect(spans(d)).To(Equal([]telem.TimeRange{{Start: 0, End: 100}}))
			Expect(d.Release()).To(Succeed())
		})

	It("Should take no part of a clock that no key of the delete uses in its range",
		func() {
			snap := sample()
			// Clock 9 holds stamps from 60 to 70 that no key uses.
			snap.Channels = append(snap.Channels, state.NewChannel(9, state.Segment{
				ID: 11, Clock: 9, Version: 1, DataType: 7, Sealed: true,
				Length: 16, TailCRC: 5,
				Pointers: state.NewPointers(pointer(3, 0, 60, 70, 0, 16, 2)),
			}))
			s = MustSucceed(state.Open(config(&appended{}), snap))
			run(s)
			d := MustSucceed(
				beginDelete(s, []uint32{6}, s.Drops(), 0, 100, 5, 9),
			)
			Expect(d.Free).To(HaveEach(HaveField("Key", uint32(5))))
			Expect(spans(d)).To(Equal([]telem.TimeRange{{Start: 0, End: 100}}))
			Expect(d.Release()).To(Succeed())
		})

	It("Should take the stamps of each clock that no key uses when the delete names "+
		"no key", func() {
		snap := sample()
		// Clock 9 holds stamps from 60 to 70 that no key uses.
		snap.Channels = append(snap.Channels, state.NewChannel(9, state.Segment{
			ID: 11, Clock: 9, Version: 1, DataType: 7, Sealed: true,
			Length: 16, TailCRC: 5,
			Pointers: state.NewPointers(pointer(3, 0, 60, 70, 0, 16, 2)),
		}))
		s = MustSucceed(state.Open(config(&appended{}), snap))
		run(s)
		d := MustSucceed(beginDelete(s, nil, s.Drops(), 0, 100, 5, 9))
		// Key 6 keeps the stamps of clock 5 from 10 to 30.
		Expect(d.Free).To(ConsistOf(
			SatisfyAll(
				HaveField("Key", uint32(5)),
				HaveField("TimeRange.Start", telem.TimeStamp(31)),
				HaveField("TimeRange.End", telem.TimeStamp(100)),
			),
			SatisfyAll(
				HaveField("Key", uint32(9)),
				HaveField("TimeRange.Start", telem.TimeStamp(0)),
				HaveField("TimeRange.End", telem.TimeStamp(100)),
			),
		))
		Expect(d.Release()).To(Succeed())
	})
})
