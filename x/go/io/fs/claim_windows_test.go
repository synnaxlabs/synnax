// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package fs_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("ClaimDir on Windows", func() {
	// usersSID is the group of every user of the computer.
	const usersSID = "S-1-5-32-545"
	var above string
	BeforeEach(func() {
		above = MustSucceed(filepath.EvalSymlinks(GinkgoT().TempDir()))
	})
	grant := func(ctx context.Context, path, access string) {
		GinkgoHelper()
		out, err := exec.CommandContext(
			ctx, "icacls", path, "/grant", "*"+usersSID+":"+access,
		).CombinedOutput()
		Expect(err).ToNot(HaveOccurred(), string(out))
	}

	It("Should close the folder to other accounts", func(ctx SpecContext) {
		grant(ctx, above, "(OI)(CI)(RX)")
		path := filepath.Join(above, "data")
		Expect(xfs.ClaimDir(path)).To(Equal(path))
		protected, sids := readDACL(path)
		Expect(protected).To(BeTrue())
		Expect(sids).ToNot(ContainElement(usersSID))
		Expect(sids).To(ContainElements(systemSID, adminsSID))
	})

	It("Should close a folder that was open to other accounts", func(ctx SpecContext) {
		path := filepath.Join(above, "data")
		Expect(os.Mkdir(path, 0o755)).To(Succeed())
		grant(ctx, path, "(OI)(CI)(F)")
		Expect(xfs.ClaimDir(path)).To(Equal(path))
		_, sids := readDACL(path)
		Expect(sids).ToNot(ContainElement(usersSID))
	})

	DescribeTable(
		"Should refuse a folder that other accounts can replace",
		func(ctx SpecContext, access string) {
			grant(ctx, above, access)
			path := filepath.Join(above, "data")
			Expect(xfs.ClaimDir(path)).Error().
				To(beRefused("can move or replace "+above, `:\Synnax Core`))
			Expect(path).ToNot(BeAnExistingFile())
		},
		Entry("With full access", "(F)"),
		Entry("With the right to delete what it holds", "(DC)"),
		Entry("With the right to delete it", "(DE)"),
		Entry("With the right to change its access", "(WDAC)"),
		Entry("With the right to take it", "(WO)"),
	)

	DescribeTable(
		"Should take a folder that other accounts cannot replace",
		func(ctx SpecContext, access string) {
			grant(ctx, above, access)
			path := filepath.Join(above, "data")
			Expect(xfs.ClaimDir(path)).To(Equal(path))
		},
		Entry("When they can make folders beside it", "(AD)"),
		Entry("When only what the folder holds is theirs", "(OI)(CI)(IO)(M)"),
	)

	It("Should refuse a folder on another computer", func() {
		Expect(xfs.ClaimDir(`\\localhost\C$\data`)).Error().
			To(beRefused("is not on a disk of this computer"))
	})
})
