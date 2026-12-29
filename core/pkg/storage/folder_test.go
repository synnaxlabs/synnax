// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package storage_test

import (
	"path/filepath"

	"github.com/cockroachdb/pebble/v2/vfs"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/storage"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Folder", func() {
	It("Should keep its files when the Core opens the data again", func(
		ctx SpecContext,
	) {
		dir := GinkgoT().TempDir()
		open := func() *storage.Layer {
			GinkgoHelper()
			return MustSucceed(storage.OpenLayer(
				ctx, storage.LayerConfig{Dirname: dir, Version: "0.63.0"},
			))
		}
		l := open()
		folder := MustSucceed(l.Folder("linked-backups"))
		Expect(xfs.WriteFile(folder, "a.tar", []byte("backup"))).To(Succeed())
		Expect(filepath.Join(dir, "linked-backups", "a.tar")).To(BeARegularFile())
		Expect(l.Close(ctx)).To(Succeed())
		l = open()
		folder = MustSucceed(l.Folder("linked-backups"))
		Expect(xfs.ReadFile(folder, "a.tar")).To(BeEquivalentTo("backup"))
		Expect(l.Close(ctx)).To(Succeed())
	})
})

var _ = Describe("CheckRoom", func() {
	const size = 40 * telem.Megabyte
	open := func(ctx SpecContext, fs vfs.FS) *storage.Layer {
		GinkgoHelper()
		return MustOpenContext(storage.OpenLayer(ctx, storage.LayerConfig{
			InMemory:    new(true),
			KVFS:        fs,
			DiskReserve: new(100 * telem.Megabyte),
		}))
	}

	DescribeTable("Should compare the free space with the size and twice the reserve",
		func(ctx SpecContext, free telem.Size, matcher OmegaMatcher) {
			fs := &spaceFS{FS: vfs.NewMem(), free: telem.Terabyte}
			l := open(ctx, fs)
			fs.set(free, nil)
			Expect(l.CheckRoom(size)).To(matcher)
		},
		Entry("with just enough", 240*telem.Megabyte, Succeed()),
		Entry("with one byte too few", 240*telem.Megabyte-1, SatisfyAll(
			MatchError(storage.ErrDiskFull),
			MatchError("a backup needs 240 MB of free space, and the disk of the "+
				"Core has 239 MB"),
		)),
	)

	It("Should have room when the file system has no disk", func(ctx SpecContext) {
		Expect(open(ctx, vfs.NewMem()).CheckRoom(telem.Exabyte)).To(Succeed())
	})
})
