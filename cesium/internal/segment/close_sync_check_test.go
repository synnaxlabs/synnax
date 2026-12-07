// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package segment_test

import (
	"os"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/segment"
	"github.com/synnaxlabs/cesium/internal/testutil/opfs"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Close and sync check", func() {
	It("Should finish two closes in a row and the budget syncs that wait for them, "+
		"when the executor runs one job at a time", func() {
		fs := opfs.New(xfs.NewMem(), "open", "close", "sync", "syncdir")
		jobs := make(chan func(), 16)
		worker := make(chan struct{})
		go func() {
			defer close(worker)
			for f := range jobs {
				f()
			}
		}()
		exec := func(f func()) { jobs <- f }
		b := MustSucceed(segment.NewBudget(1, 4, exec))
		h := MustSucceed(b.Create(fs, "0.seg"))
		Expect(b.Sync([]*segment.Handle{h})).To(Succeed())
		Expect(h.WriteAt([]byte("0.seg"), 0)).To(Equal(5))
		// An earlier job keeps the worker busy while the sync jobs queue.
		gate, started := make(chan struct{}), make(chan struct{})
		var openGate sync.Once
		exec(func() { close(started); <-gate })
		Eventually(started).Should(BeClosed())
		DeferCleanup(func() {
			openGate.Do(func() { close(gate) })
			close(jobs)
			Eventually(worker).Should(BeClosed())
		})
		// create creates name, and fails when the close it needs waits for the busy
		// executor.
		create := func(name string) *segment.Handle {
			GinkgoHelper()
			created := make(chan *segment.Handle, 1)
			go func() {
				defer GinkgoRecover()
				created <- MustSucceed(b.Create(fs, name))
			}()
			var c *segment.Handle
			Eventually(created).WithTimeout(2 * time.Second).Should(Receive(&c))
			return c
		}
		synced := make(chan error, 2)
		go func() { synced <- b.Sync([]*segment.Handle{h}) }()
		Eventually(func() int { return len(jobs) }).Should(Equal(1))
		// Each close syncs its dirty handle inline in Create, with no job of the busy
		// executor.
		second := create("1.seg")
		Expect(second.WriteAt([]byte("1.seg"), 0)).To(Equal(5))
		go func() { synced <- b.Sync([]*segment.Handle{second}) }()
		Eventually(func() int { return len(jobs) }).Should(Equal(2))
		third := create("2.seg")
		openGate.Do(func() { close(gate) })
		Eventually(synced).Should(Receive(BeNil()))
		Eventually(synced).Should(Receive(BeNil()))
		for _, c := range []*segment.Handle{h, second, third} {
			Expect(c.Close()).To(Succeed())
		}
	})

	It("Should not sync a file again after its own sync failed, when another handle "+
		"needs the slot of the file while the sync runs", func() {
		mem := xfs.NewMem()
		f := MustSucceed(mem.Open("d.seg", os.O_CREATE|os.O_RDWR))
		Expect(f.Close()).To(Succeed())
		fs := opfs.New(mem, "sync")
		b := MustSucceed(segment.NewBudget(1, 4, goExec))
		h := MustOpen(b.Create(fs, "1.seg"))
		Expect(b.Sync([]*segment.Handle{h})).To(Succeed())
		Expect(h.WriteAt([]byte("1"), 0)).To(Equal(1))
		d := DeferClose(b.Open(fs, "d.seg"))
		fs.FailSync("1.seg", errInjected)
		release := fs.Hold()
		synced := make(chan error, 1)
		go func() { synced <- b.Sync([]*segment.Handle{h}) }()
		Eventually(fs.Held()).Should(Receive(Equal("1.seg")))
		// The held sync keeps its error. Any later sync of the file passes, and is
		// recorded.
		fs.Unhold()
		fs.FailSync("1.seg", nil)
		wrote := make(chan error, 1)
		go func() {
			_, err := d.WriteAt([]byte("x"), 0)
			wrote <- err
		}()
		Consistently(wrote).ShouldNot(
			Receive(),
			"the budget closes no file while its sync runs",
		)
		close(release)
		Eventually(synced).Should(Receive(MatchError(errInjected)))
		Eventually(wrote).Should(Receive(BeNil()))
		Expect(b.Sync([]*segment.Handle{h})).To(MatchError(errInjected))
		Expect(fs.Ops()).NotTo(
			ContainElement("sync 1.seg"),
			"a file whose sync failed is never synced again",
		)
	})
})
