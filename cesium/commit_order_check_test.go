// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package cesium_test

import (
	"path"
	"slices"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/log"
	xfs "github.com/synnaxlabs/x/io/fs"
	fstestutil "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/io/fs/testutil/crash"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	. "github.com/synnaxlabs/x/testutil"
)

// loggedCommits returns the Commit records in b, the bytes of one write to a log.
func loggedCommits(b []byte) []*log.Commit {
	GinkgoHelper()
	_, entries, ok := log.DecodeUnchecked(b)
	if !ok {
		return nil
	}
	var (
		d       log.Decoder
		commits []*log.Commit
	)
	for len(entries) > 0 {
		entries = entries[MustSucceed(d.Reset(entries)):]
		for r, ok := MustSucceed2(d.Next()); ok; r, ok = MustSucceed2(d.Next()) {
			if c, isCommit := log.Clone(r).(*log.Commit); isCommit {
				commits = append(commits, c)
			}
		}
	}
	return commits
}

var _ = Describe("Check: the log write of a commit", func() {
	var (
		disk *fault.FS
		e    *crashSessionEngine
		// commits holds the Commit records of the log writes, and images the disk that
		// a power loss right before each of those writes leaves.
		commits []*log.Commit
		images  []*fault.FS
	)
	// start opens the engine on an empty disk. Its run ends with ctx, so each spec
	// calls
	// it with its own.
	start := func(ctx SpecContext) {
		GinkgoHelper()
		disk = MustSucceed(fault.New(fault.Config{}))
		calls := fstestutil.Intercept(disk)
		e = MustSucceed(newCrashSessionEngine(ctx, calls))
		commits, images = nil, nil
		calls.Add(
			func(c *fstestutil.Call) bool {
				return c.Op == fstestutil.OpWriteAt && path.Ext(c.Path) == ".log"
			},
			func(c *fstestutil.Call, next func() error) error {
				defer GinkgoRecover()
				if found := loggedCommits(c.Data); len(found) > 0 {
					image := MustSucceed(disk.Crash(fault.CrashConfig{}))
					commits, images = append(commits, found...), append(images, image)
				}
				return next()
			},
		)
	}
	// commit stores a record of n samples on each key and waits until it is durable.
	commit := func(ctx SpecContext, id uint64, n int) {
		GinkgoHelper()
		payload := slices.Repeat([]byte{byte(id)}, n)
		Expect(e.Commit(ctx, crash.Record{ID: id, Payload: payload}, crash.Durable)).
			To(Equal(crash.Durable))
	}

	It("Should start once the samples and the file of each channel survive a power "+
		"loss", func(ctx SpecContext) {
		start(ctx)
		// The first commit makes the files, and the second one goes on in them.
		for i, n := range []int{10, 20} {
			commit(ctx, uint64(i+1), n)
			Expect(images).To(HaveLen(i + 1))
			for _, key := range sessionKeys() {
				name := segmentFile(disk, key)
				Expect(xfs.ReadFile(images[i], name)).
					To(Equal(MustSucceed(xfs.ReadFile(disk, name))), name)
			}
		}
		Expect(e.Close(ctx)).To(Succeed())
	})

	It("Should name the index and each data channel of a write in one record", func(
		ctx SpecContext,
	) {
		start(ctx)
		commit(ctx, 1, 10)
		commit(ctx, 2, 20)
		Expect(e.Close(ctx)).To(Succeed())
		Expect(commits).To(HaveLen(2))
		for i, samples := range []uint32{10, 20} {
			Expect(commits[i].Samples).To(Equal(samples))
			Expect(commits[i].Slots).To(HaveLen(len(sessionKeys())))
		}
	})
})
