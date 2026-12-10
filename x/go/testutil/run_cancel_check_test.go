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
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("GoRun and a canceled context", func() {
	// Ginkgo cancels the context of a spec that it interrupts, and that context has no
	// deadline unless the spec sets a timeout.
	It("Should panic with the states of a run that has not settled when its context "+
		"is canceled", func() {
		var mu sync.Mutex
		mu.Lock()
		unlock := sync.OnceFunc(mu.Unlock)
		DeferCleanup(unlock)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		panicked := make(chan any, 1)
		go func() {
			defer func() { panicked <- recover() }()
			GoRun(ctx, func(context.Context) error {
				mu.Lock()
				defer mu.Unlock()
				return nil
			})
		}()
		Consistently(panicked).WithTimeout(100 * time.Millisecond).ShouldNot(Receive())
		cancel()
		Eventually(panicked).WithTimeout(2 * time.Second).Should(Receive(MatchError(
			ContainSubstring("[sync.Mutex.Lock]"),
		)))
	})
})
