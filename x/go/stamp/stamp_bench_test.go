// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package stamp_test

import (
	"fmt"
	"testing"

	"github.com/synnaxlabs/x/stamp"
)

// BenchmarkSince reads the keys that 16 recent moves changed, among a set that has
// moved n keys once each.
func BenchmarkSince(b *testing.B) {
	for _, n := range []int{1_000, 100_000} {
		b.Run(
			fmt.Sprintf("keys=%d", n),
			func(b *testing.B) {
				s := stamp.New[int]()
				for k := range n {
					s.Move(k)
				}
				since := s.Now()
				for k := range 16 {
					s.Move(k)
				}
				b.ReportAllocs()
				for b.Loop() {
					if keys, _ := s.Since(since); len(keys) != 16 {
						b.Fatalf("got %d keys, want 16", len(keys))
					}
				}
			},
		)
	}
}
