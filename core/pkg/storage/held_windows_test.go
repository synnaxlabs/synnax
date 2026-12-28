// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build windows

package storage_test

import (
	"os"
	"path/filepath"
	"regexp"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/storage"
	. "github.com/synnaxlabs/synnax/pkg/storage/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	fstestutil "github.com/synnaxlabs/x/io/fs/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

// holdFirst returns the disk, on which another program has the first file that op
// changes and whose path matches pattern open until the first try fails.
func holdFirst(op fstestutil.Op, pattern string) xfs.FS {
	GinkgoHelper()
	disk, held := fstestutil.Intercept(xfs.Default), false
	paths := regexp.MustCompile(pattern)
	disk.Add(
		func(c *fstestutil.Call) bool {
			return c.Op == op && paths.MatchString(c.Path)
		},
		func(c *fstestutil.Call, next func() error) error {
			if !held {
				held = true
				defer fstestutil.Hold(c.Path)()
			}
			return next()
		},
	)
	return disk
}

var _ = Describe("A data file that another program has open", func() {
	var dir string
	BeforeEach(func(ctx SpecContext) {
		dir = newDataDir()
		openAt(ctx, dir, "0.59.0")
	})

	DescribeTable("Should delay an update only until the program closes it",
		func(ctx SpecContext, op fstestutil.Op, pattern string) {
			l := MustSucceed(storage.OpenLayer(ctx, storage.LayerConfig{
				Dirname:     dir,
				Version:     "0.60.0",
				LogFileSize: LogFileSize,
				TSFS:        holdFirst(op, pattern),
			}))
			Expect(l.Update.Commit()).To(Succeed())
			Expect(l.Close(ctx)).To(Succeed())
			Expect(entries(filepath.Join(dir, "backups"))).
				To(ConsistOf(onlyBackup(dir) + ".tar"))
			Expect(filepath.Join(dir, updateMarkerFile)).ToNot(BeAnExistingFile())
			Expect(recordedVersion(dir)).To(Equal("0.60.0"))
		},
		Entry("when it is the new backup", fstestutil.OpRename, "[.]partial$"),
		Entry("when it is the update marker", fstestutil.OpRemove, "/UPDATING$"),
	)

	DescribeTable("Should delay a restore only until the program closes it",
		func(ctx SpecContext, op fstestutil.Op, pattern string) {
			openAt(ctx, dir, "0.60.0")
			b := MustSucceed(storage.NewBackups(storage.BackupsConfig{
				Dirname: dir,
				FS:      holdFirst(op, pattern),
			}))
			MustSucceed(b.Restore(onlyBackup(dir)))
			Expect(filepath.Join(dir, "kv", stagedDir)).ToNot(BeADirectory())
			Expect(recordedVersion(dir)).To(Equal("0.59.0"))
			openAt(ctx, dir, "0.59.0")
		},
		Entry("when it is an old file", fstestutil.OpRemove, "/kv/[^/]+$"),
		Entry("when it is a new file", fstestutil.OpRename, "/"+stagedDir+"/[^/]+$"),
	)

	DescribeTable("Should delay the restore after one that stopped only until the "+
		"program closes the folder",
		func(ctx SpecContext, pattern string) {
			openAt(ctx, dir, "0.60.0")
			name := onlyBackup(dir)
			writeFile(filepath.Join(dir, restoreMarkerFile), name)
			Expect(os.MkdirAll(filepath.Join(dir, "cesium", "orphaned", "9"), 0o700)).
				To(Succeed())
			// Core 0.62.0 stopped after it moved the live store aside.
			Expect(os.Rename(filepath.Join(dir, "kv"), filepath.Join(dir, "kv.old"))).
				To(Succeed())
			Expect(os.Mkdir(filepath.Join(dir, "kv.restore"), 0o700)).To(Succeed())
			b := MustSucceed(storage.NewBackups(storage.BackupsConfig{
				Dirname: dir,
				FS:      holdFirst(fstestutil.OpRename, pattern),
			}))
			res := MustSucceed(b.Restore(name))
			Expect(entries(res.OrphanedDir)).To(ConsistOf("9"))
			openAt(ctx, dir, "0.59.0")
		},
		Entry("when it holds the channels set aside", "/cesium/orphaned$"),
		Entry("when it is the old store", "/kv[.]old$"),
	)
})
