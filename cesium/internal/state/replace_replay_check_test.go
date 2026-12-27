// Copyright 2026 Synnax Labs, Inc.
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
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: the replay of a durable Replace after a reopen", func() {
	// The head holds one sealed segment of 100 bytes with 8 live bytes, so a threshold
	// of 0.5 makes it a candidate.
	kept := state.Pointer{
		First:     10 * telem.SecondTS,
		Last:      10 * telem.SecondTS,
		Alignment: telem.NewAlignment(1, 0),
		Length:    8,
		Samples:   1,
	}
	head := func() *state.Snapshot {
		return &state.Snapshot{
			Sequence: 5,
			Limits:   state.Limits{Segments: 10, Alignments: 10},
			Channels: []*state.Channel{state.NewChannel(1, state.Segment{
				ID:       1,
				Clock:    1,
				Version:  1,
				DataType: 7,
				Sealed:   true,
				Length:   100,
				Pointers: state.NewPointers(kept),
			})},
		}
	}
	// The entry that a rewrite logged while the segment was a candidate: the threshold
	// was 0.5 and the entry limit 1 MiB.
	entry := []log.Record{
		&log.Create{Segment: 2, Key: 1, Clock: 1, Version: 1, DataType: 7},
		&log.Replace{Old: 1, New: 2, Length: 8, Pointers: []log.Pointer{{
			Length:    kept.Length,
			Samples:   kept.Samples,
			Alignment: uint64(kept.Alignment),
			First:     int64(kept.First),
			Last:      int64(kept.Last),
		}}},
	}
	DescribeTable("Should apply it with the config of the reopen, as the owner did",
		func(versions set.Set[uint16], version uint16, threshold float32, limit int64) {
			s := MustSucceed(state.Open(state.Config{
				Versions:   versions,
				Version:    testutil.Version(version),
				Threshold:  threshold,
				EntryLimit: limit,
				Append:     func(*log.Entry) {},
				Executor:   func(f func()) { f() },
				OnHead:     func(uint64, *state.Snapshot) {},
				OnDead:     func([]state.Dead) {},
			}, head()))
			Expect(s.Replay(6, entry)).To(Succeed())
			snap := s.EndReplay()
			Expect(snap.Channels).To(HaveLen(1))
			var segs []state.Segment
			for seg := range snap.Channels[0].All() {
				segs = append(segs, *seg)
			}
			Expect(segs).To(HaveLen(1))
			Expect(segs[0].ID).To(Equal(uint64(2)))
			Expect(segs[0].Sealed).To(BeTrue())
			Expect(segs[0].Length).To(Equal(uint32(8)))
			Expect(segs[0].Pointers.Len()).To(Equal(1))
			Expect(segs[0].Pointers.At(0)).To(Equal(kept))
		},
		Entry("the same config", set.New[uint16](1), uint16(1), float32(0.5),
			int64(1<<20)),
		Entry("a threshold of zero, which names no candidate", set.New[uint16](1),
			uint16(1), float32(0), int64(0)),
		Entry("a threshold above the dead share of the segment", set.New[uint16](1),
			uint16(1), float32(0.95), int64(1<<20)),
		Entry("an entry limit too small for the entry of the Replace",
			set.New[uint16](1), uint16(1), float32(0.5), int64(64)),
		Entry("a new format version of new segments, which still reads version 1",
			set.New[uint16](1, 2), uint16(2), float32(0.5), int64(1<<20)),
	)
})
