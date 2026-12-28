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
	"path"
	"path/filepath"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/storage"
	. "github.com/synnaxlabs/synnax/pkg/storage/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	fstestutil "github.com/synnaxlabs/x/io/fs/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

// holdFirst returns the disk, on which another program has the first new file in the
// folder newDir open until the first try to move it fails.
func holdFirst(newDir, suffix string) xfs.FS {
	GinkgoHelper()
	disk, held := fstestutil.Intercept(xfs.Default), false
	disk.Add(
		func(c *fstestutil.Call) bool {
			return c.Op == fstestutil.OpRename &&
				path.Base(path.Dir(c.Path)) == filepath.Base(newDir) &&
				strings.HasSuffix(c.Path, suffix)
		},
		func(c *fstestutil.Call, next func() error) error {
			if !held {
				held = true
				defer fstestutil.Hold(filepath.Join(newDir, path.Base(c.Path)))()
			}
			return next()
		},
	)
	return disk
}

var _ = Describe("A new file that another program has open", func() {
	var dir string
	BeforeEach(func(ctx SpecContext) {
		dir = newDataDir()
		openAt(ctx, dir, "0.59.0")
	})

	It("Should go into a backup once the program closes it", func(ctx SpecContext) {
		l := MustSucceed(storage.OpenLayer(ctx, storage.LayerConfig{
			Dirname:     dir,
			Version:     "0.60.0",
			LogFileSize: LogFileSize,
			TSFS:        holdFirst(filepath.Join(dir, "backups"), ".partial"),
		}))
		Expect(l.Update.Commit()).To(Succeed())
		Expect(l.Close(ctx)).To(Succeed())
		Expect(entries(filepath.Join(dir, "backups"))).
			To(ConsistOf(onlyBackup(dir) + ".tar"))
		Expect(recordedVersion(dir)).To(Equal("0.60.0"))
	})

	It("Should be restored once the program closes it", func(ctx SpecContext) {
		openAt(ctx, dir, "0.60.0")
		staged := filepath.Join(dir, "kv", stagedDir)
		b := MustSucceed(storage.NewBackups(storage.BackupsConfig{
			Dirname: dir,
			FS:      holdFirst(staged, ""),
		}))
		MustSucceed(b.Restore(onlyBackup(dir)))
		Expect(staged).ToNot(BeADirectory())
		Expect(recordedVersion(dir)).To(Equal("0.59.0"))
		openAt(ctx, dir, "0.59.0")
	})
})
