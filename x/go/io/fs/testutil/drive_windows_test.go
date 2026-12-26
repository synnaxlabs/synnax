// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package testutil_test

import (
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/x/io/fs/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("UseDrive", Ordered, func() {
	var before, drive string
	BeforeAll(func() {
		ShouldNotLeakGoroutines()
		before = MustSucceed(os.Getwd())
	})

	It("Should resolve a path at the root of the current drive in the folder", func() {
		dir := GinkgoT().TempDir()
		Expect(os.WriteFile(filepath.Join(dir, "a.txt"), nil, 0o600)).To(Succeed())
		drive = testutil.UseDrive(dir)
		Expect("/a.txt").To(BeARegularFile())
		Expect(MustSucceed(filepath.Abs("/a.txt"))).To(Equal(drive + `\a.txt`))
	})

	It(
		"Should free the drive and go back to the folder before when a spec ends",
		func() {
			Expect(drive + `\`).ToNot(BeADirectory())
			Expect(MustSucceed(os.Getwd())).To(Equal(before))
		},
	)
})
