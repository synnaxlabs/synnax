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
	"sync"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/segment"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/testutil"
)

// dirGateFS holds the first directory sync until resume closes, and closes entered once
// it holds it.
type dirGateFS struct {
	xfs.FS
	once            *sync.Once
	entered, resume chan struct{}
}

func (f dirGateFS) SyncDir(name string) error {
	f.once.Do(func() {
		close(f.entered)
		<-f.resume
	})
	return f.FS.SyncDir(name)
}

var _ = Describe("Check: a sync that finds its handle clean", func() {
	It("Should keep the writes that an eviction synced while the sync of the "+
		"directory ran, and sync the handle again with no panic", func() {
		fs := dirGateFS{
			FS:      xfs.NewMem(),
			once:    &sync.Once{},
			entered: make(chan struct{}),
			resume:  make(chan struct{}),
		}
		resume := sync.OnceFunc(func() { close(fs.resume) })
		DeferCleanup(resume)
		exec := func(f func()) {
			go func() {
				defer GinkgoRecover()
				f()
			}()
		}
		b := MustSucceed(segment.NewBudget(1, 2, exec))
		h := MustSucceed(b.Create(fs, "1.seg"))
		// The handle holds no write, so the sync only makes the directory entry
		// durable.
		synced := make(chan error, 1)
		go func() { synced <- b.Sync([]*segment.Handle{h}) }()
		Eventually(fs.entered).Should(BeClosed())
		Expect(h.WriteAt([]byte("a"), 0)).To(Equal(1))
		// The limit is one file, so the create evicts the handle, which syncs the
		// write and closes the file.
		other := MustSucceed(b.Create(fs, "2.seg"))
		resume()
		Eventually(synced).Should(Receive(BeNil()))
		Expect(b.Sync([]*segment.Handle{h})).To(Succeed())
		Expect(h.WriteAt([]byte("b"), 1)).To(Equal(1))
		Expect(b.Sync([]*segment.Handle{h, other})).To(Succeed())
		Expect(h.Close()).To(Succeed())
		Expect(other.Close()).To(Succeed())
	})
})
