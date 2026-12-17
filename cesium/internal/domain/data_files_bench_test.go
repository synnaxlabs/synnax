// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package domain

import (
	"fmt"
	"testing"
)

// BenchmarkDataFiles measures the data files of the pointers of a full index write,
// with ten pointers in each file.
func BenchmarkDataFiles(b *testing.B) {
	for _, files := range []int{1, 8, 1_000} {
		b.Run(fmt.Sprintf("files=%d", files), func(b *testing.B) {
			ptrs := make([]pointer, 0, 10*files)
			for i := range 10 * files {
				ptrs = append(ptrs, pointer{fileKey: uint16(1 + i/10)})
			}
			b.ReportAllocs()
			for b.Loop() {
				if len(dataFiles(ptrs)) != files {
					b.Fatal("wrong count of data files")
				}
			}
		})
	}
}
