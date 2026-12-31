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
	"context"
	"fmt"
	"testing"

	"github.com/synnaxlabs/cesium/internal/state"
)

// waitingHistory returns history(1) with n sealed segments of one pointer and 2 live
// blocks, a day of a recording at 1 kHz each. Each is a candidate of encoding.
func waitingHistory(n uint64) *state.Snapshot {
	h := history(1)
	first := h.Limits.Segments
	for id := first; id < first+n; id++ {
		h.Channels = append(h.Channels, state.NewChannel(
			uint32(id)+10, dataSegment(id, 1),
		))
	}
	h.Limits.Segments += n
	return h
}

// BenchmarkWaiting measures what the compactor asks the state for each candidate of
// encoding that it tries, with n of them that wait. A commit waits while the state
// answers. excess finds those with the most pointers, which only a compactor past the
// limit of the records asks for.
func BenchmarkWaiting(b *testing.B) {
	for _, n := range []uint64{100, 240_000} {
		a := &appended{}
		s, err := state.Open(packing(a), waitingHistory(n))
		if err != nil {
			b.Fatal(err)
		}
		ctx, cancel := context.WithCancel(b.Context())
		ran := make(chan error, 1)
		go func() { ran <- s.Run(ctx) }()
		w, err := s.Waiting()
		if err != nil || w.Segments != int(n) {
			b.Fatalf("%d segments wait, want %d: %v", w.Segments, n, err)
		}
		b.Run(fmt.Sprintf("ask=next/segments=%d", n), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if _, ok, err := s.NextEncodable(); err != nil || !ok {
					b.Fatalf("no candidate: %v", err)
				}
				if _, err := s.Waiting(); err != nil {
					b.Fatal(err)
				}
			}
		})
		b.Run(fmt.Sprintf("ask=excess/segments=%d", n), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				found, err := s.Excess(1<<16, 1_024)
				if err != nil || len(found) == 0 {
					b.Fatalf("no candidate: %v", err)
				}
			}
		})
		cancel()
		if err := <-ran; err != nil {
			b.Error(err)
		}
	}
}
