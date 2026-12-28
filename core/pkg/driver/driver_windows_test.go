// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build windows

package driver_test

import (
	"path"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/driver"
	xfs "github.com/synnaxlabs/x/io/fs"
	fstestutil "github.com/synnaxlabs/x/io/fs/testutil"
)

var _ = Describe("A new Driver binary that another program has open", func() {
	It("Should be put in place once the program closes it", func(ctx SpecContext) {
		logger, _ := newTestLogger()
		binDir := binaryDir()
		disk, tries := fstestutil.Intercept(xfs.Default), 0
		disk.Add(
			fstestutil.On(fstestutil.OpRename),
			func(c *fstestutil.Call, next func() error) error {
				if tries++; tries == 1 {
					defer fstestutil.Hold(filepath.Join(binDir, path.Base(c.Path)))()
				}
				return next()
			},
		)
		Expect(openMockDriver(ctx, logger, driver.Config{
			BinaryDirname: binDir,
			BinaryFS:      disk,
		}).Close()).To(Succeed())
		Expect(tries).To(Equal(2))
		Expect(extractedBinary(binDir)).To(BeAnExistingFile())
	})
})
