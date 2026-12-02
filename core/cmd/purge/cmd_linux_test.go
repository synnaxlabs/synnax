// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build linux

package purge_test

import (
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/x/errors"
)

var _ = Describe("Purge on Linux", func() {
	It("Should return a removal that fails with no success line, and print what else "+
		"storage reported", func(ctx SpecContext) {
		if os.Geteuid() == 0 {
			Skip("root removes the files of a directory that gives it no write access")
		}
		dir := createKept(ctx)
		channelDir := filepath.Join(dir, "cesium", "12")
		Expect(os.Chmod(channelDir, 0o500)).To(Succeed())
		DeferCleanup(func() { Expect(os.Chmod(channelDir, 0o700)).To(Succeed()) })
		Expect(os.Mkdir(filepath.Join(dir, "cesium", "77"), 0o700)).To(Succeed())
		out, err := runPurge(dir, "12")
		Expect(err).To(SatisfyAll(
			Satisfy(func(err error) bool {
				return errors.Is(err, cesium.ErrRemoveFailed)
			}),
			MatchError(ContainSubstring("permission denied")),
		))
		Expect(out).To(SatisfyAll(
			Not(ContainSubstring("Removed")),
			ContainSubstring("Storage reported: channel <77>"),
		))
	})
})
