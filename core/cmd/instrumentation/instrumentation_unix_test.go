// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build !windows

package instrumentation_test

import (
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/spf13/viper"
	"github.com/synnaxlabs/synnax/cmd/instrumentation"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Configure", func() {
	AfterEach(viper.Reset)

	It("Should write the log to a file that only its owner can read", func() {
		dir := filepath.Join(GinkgoT().TempDir(), "logs")
		path := filepath.Join(dir, "synnax.log")
		viper.Set(instrumentation.FlagLogFilePath, path)
		ins, closeLog := MustSucceed2(instrumentation.Configure())
		ins.L.Info("entry")
		Expect(closeLog()).To(Succeed())
		Expect(
			MustSucceed(os.ReadFile(filepath.Clean(path))),
		).To(ContainSubstring(`"msg":"entry"`))
		Expect(MustSucceed(os.Stat(dir)).Mode().Perm()).To(Equal(xfs.UserRWX))
		Expect(MustSucceed(os.Stat(path)).Mode().Perm()).To(Equal(xfs.UserRW))
	})
})
