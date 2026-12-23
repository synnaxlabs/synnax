// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package fs_test

import (
	"os"
	"runtime/metrics"
	"strconv"
	"sync"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Sync on macOS", func() {
	// The scheduler counts a goroutine as not in Go only when the system call told it,
	// and only then can it give the processor to another goroutine.
	It("Should give its processor back while the disk syncs", func() {
		fs := MustSucceed(xfs.Default.Sub(GinkgoT().TempDir()))
		files := make([]xfs.File, 8)
		for i := range files {
			files[i] = MustOpen(fs.Open(strconv.Itoa(i), os.O_CREATE|os.O_RDWR))
		}
		stop := make(chan struct{})
		var wg sync.WaitGroup
		// This runs before the files close.
		DeferCleanup(func() {
			close(stop)
			wg.Wait()
		})
		for _, f := range files {
			wg.Go(func() {
				defer GinkgoRecover()
				for {
					select {
					case <-stop:
						return
					default:
					}
					Expect(f.Sync()).To(Succeed())
				}
			})
		}
		Eventually(func() uint64 {
			s := []metrics.Sample{{Name: "/sched/goroutines/not-in-go:goroutines"}}
			metrics.Read(s)
			return s[0].Value.Uint64()
		}).Should(BeNumerically(">", 4))
	})
})
