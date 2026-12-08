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
	"context"
	"fmt"
	"sync"
	"testing"

	"github.com/synnaxlabs/x/testutil"
)

// BenchmarkGoRun measures a GoRun and its stop in a process that holds other parked
// goroutines, as a test binary of the Core does. The run starts children goroutines
// that wait for its end.
func BenchmarkGoRun(b *testing.B) {
	for _, others := range []int{0, 1000} {
		for _, children := range []int{0, 4} {
			b.Run(fmt.Sprintf("others=%d/children=%d", others, children), func(
				b *testing.B,
			) {
				release := make(chan struct{})
				var wg sync.WaitGroup
				for range others {
					wg.Go(func() { <-release })
				}
				b.Cleanup(func() {
					close(release)
					wg.Wait()
				})
				run := func(ctx context.Context) error {
					var g sync.WaitGroup
					for range children {
						g.Go(func() { <-ctx.Done() })
					}
					<-ctx.Done()
					g.Wait()
					return nil
				}
				for b.Loop() {
					if err := testutil.GoRun(b.Context(), run)(); err != nil {
						b.Fatal(err)
					}
				}
			})
		}
	}
}
