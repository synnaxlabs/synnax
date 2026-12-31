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

var _ = Describe("State.FinishRestart", func() {
	It("publishes both cuts and seals once and preserves the replay snapshot", func() {
		keys := []uint32{1, 2}
		head := &state.Snapshot{
			Sequence: 7,
			Limits:   state.Limits{Segments: 3, Alignments: 2},
		}
		pointer := state.Pointer{
			First: 10, Last: 30, Samples: 3, Length: 24,
			Alignment: telem.NewAlignment(1, 0),
		}
		for _, key := range keys {
			head.Channels = append(head.Channels, state.NewChannel(key, state.Segment{
				ID: uint64(key), Clock: 1, Version: 1, Length: 24,
				Pointers: state.NewPointers(pointer),
			}))
		}
		s := MustSucceed(state.Open(state.Config{
			Versions: set.New[uint16](1),
			Version:  testutil.Version(1),
			Append:   func(*log.Entry) { Fail("appended a durable entry again") },
			Executor: func(f func()) { f() },
			OnHead:   func(uint64, *state.Snapshot) { Fail("advanced the head") },
		}, head))
		replayed := s.EndReplay()
		channels := make([]*state.Channel, len(keys))
		before := s.Load(keys, channels)
		records := make([]log.Record, 0, len(keys)+1)
		for _, key := range []uint32{2, 1} {
			records = append(records, &log.Tombstone{
				Key: key, Start: 21, End: 31,
				Left: &log.Cut{
					Segment: uint64(key), Stamp: 20, Offset: 16,
					Alignment: uint64(pointer.Alignment.AddSamples(2)),
				},
			})
		}
		records = append(records, &log.Restart{})
		Expect(s.FinishRestart(8, records)).To(Succeed())
		Expect(s.Load(keys, channels)).To(Equal(before + 2))
		Expect(replayed.Sequence).To(Equal(uint64(7)))
		for i, ch := range channels {
			original := MustBeOK(replayed.Channels[i].At(0))
			Expect(original.Segment.Sealed).To(BeFalse())
			Expect(original.Pointer).To(Equal(pointer))
			current := MustBeOK(ch.At(0))
			Expect(current.Segment.Sealed).To(BeTrue())
			Expect(current.Pointer.Samples).To(Equal(uint32(2)))
			Expect(current.Pointer.Last).To(Equal(telem.TimeStamp(20)))
		}
		Expect(s.FinishRestart(8, records)).To(MatchError(state.ErrRefused))
		Expect(s.Count()).To(Equal(before + 2))
	})
})
