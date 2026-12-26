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
		dir := GinkgoT().TempDir()
		files := make([]xfs.File, 8)
		for i := range files {
			// Files of one FS share a flush, so each file gets its own.
			fs := MustSucceed(xfs.NewDefault(0o755, 0o644).Sub(dir))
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

	// Each round closes half of the files while their syncs wait, so a flush that the
	// others share can belong to a closed file.
	It("Should sync a file when another file closes during the sync", func() {
		fs := MustSucceed(xfs.Default.Sub(GinkgoT().TempDir()))
		const files = 16
		for range 20 {
			var wg sync.WaitGroup
			for i := range files {
				f := MustSucceed(fs.Open(strconv.Itoa(i), os.O_CREATE|os.O_RDWR))
				MustSucceed(f.Write([]byte("tacocat")))
				if i%2 == 0 {
					wg.Go(func() {
						defer GinkgoRecover()
						Expect(f.Sync()).To(Succeed())
						Expect(f.Close()).To(Succeed())
					})
					continue
				}
				wg.Go(func() {
					defer GinkgoRecover()
					Expect(f.Sync()).To(Or(Succeed(), MatchError(os.ErrClosed)))
				})
				wg.Go(func() {
					defer GinkgoRecover()
					Expect(f.Close()).To(Succeed())
				})
			}
			wg.Wait()
		}
	})

	It("Should return ErrClosed for a closed file", func() {
		fs := MustSucceed(xfs.Default.Sub(GinkgoT().TempDir()))
		f := MustSucceed(fs.Open("f", os.O_CREATE|os.O_RDWR))
		Expect(f.Close()).To(Succeed())
		Expect(f.Sync()).To(MatchError(os.ErrClosed))
	})
})
