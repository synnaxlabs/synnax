// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package fs_test

import (
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/testutil"
	"golang.org/x/sys/unix"
)

var _ = Describe("ExplainDenied", func() {
	It("Should name the program, the file, and the setting", func() {
		err := &os.PathError{Op: "open", Path: "/Volumes/Data/x", Err: unix.EPERM}
		program := MustSucceed(os.Executable())
		Expect(xfs.ExplainDenied(errors.Wrap(err, "start"))).To(SatisfyAll(
			MatchError(unix.EPERM),
			MatchError(HavePrefix(
				"macOS does not let the program "+program+" open /Volumes/Data/x. ",
			)),
			MatchError(ContainSubstring("Full Disk Access")),
			MatchError(HaveSuffix("start: "+err.Error())),
		))
	})

	DescribeTable("Should not change another error", func(err error) {
		Expect(xfs.ExplainDenied(err)).To(BeIdenticalTo(err))
	},
		Entry("the access rights of the file",
			&os.PathError{Op: "open", Path: "/x", Err: unix.EACCES}),
		Entry("a refusal that is about no file", unix.EPERM),
	)

	It("Should return nil for no error", func() {
		Expect(xfs.ExplainDenied(nil)).To(Succeed())
	})

	It("Should explain a folder that ClaimDir cannot make", func() {
		above := MustSucceed(filepath.EvalSymlinks(GinkgoT().TempDir()))
		// The flag gives the same error as the privacy settings.
		Expect(unix.Chflags(above, unix.UF_IMMUTABLE)).To(Succeed())
		DeferCleanup(func() { Expect(unix.Chflags(above, 0)).To(Succeed()) })
		Expect(xfs.ClaimDir(filepath.Join(above, "data"))).Error().
			To(MatchError(ContainSubstring("Full Disk Access")))
	})
})
