// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build !windows

package fs_test

import (
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("CreatePrivateDir", func() {
	It("Should create a folder that only its owner can open", func() {
		dir := filepath.Join(GinkgoT().TempDir(), "synnax", "logs")
		Expect(xfs.CreatePrivateDir(dir)).To(Succeed())
		Expect(MustSucceed(os.Stat(dir)).Mode().Perm()).To(Equal(xfs.UserRWX))
	})

	It("Should not change a folder that exists", func() {
		dir := GinkgoT().TempDir()
		Expect(os.Chmod(dir, xfs.UserRWX|xfs.GroupRX)).To(Succeed())
		Expect(xfs.CreatePrivateDir(dir)).To(Succeed())
		Expect(
			MustSucceed(os.Stat(dir)).Mode().Perm(),
		).To(Equal(xfs.UserRWX | xfs.GroupRX))
	})
})

var _ = Describe("OwnByAdmins", func() {
	It("Should do nothing", func() {
		file := filepath.Join(GinkgoT().TempDir(), "config.yaml")
		Expect(os.WriteFile(file, nil, xfs.UserRW)).To(Succeed())
		before := MustSucceed(os.Stat(file))
		Expect(xfs.OwnByAdmins(file)).To(Succeed())
		Expect(MustSucceed(os.Stat(file)).Sys()).To(Equal(before.Sys()))
	})
})
