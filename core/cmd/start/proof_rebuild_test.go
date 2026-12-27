// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build !windows

package start_test

import (
	"io"
	"os"
	"path/filepath"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/gexec"
	starttestutil "github.com/synnaxlabs/synnax/cmd/start/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Proof 1: the process of a Core rebuilt from its records", func() {
	names := func(dir string) (out []string) {
		GinkgoHelper()
		for _, e := range MustSucceed(os.ReadDir(dir)) {
			out = append(out, e.Name())
		}
		return out
	}

	It("refuses another secrets key, and starts with the old file", func() {
		source := GinkgoT().TempDir()
		session, stdin, _ := startCore("--mem=false", "--data", source)
		MustSucceed(io.WriteString(stdin, "stop\n"))
		Eventually(session).WithTimeout(time.Minute).Should(gexec.Exit(0))
		GinkgoWriter.Println("RESULT files of the source:", names(source))

		rebuilt := GinkgoT().TempDir()
		Expect(os.CopyFS(
			filepath.Join(rebuilt, "kv"), os.DirFS(filepath.Join(source, "kv")),
		)).To(Succeed())
		refused, _ := launchCore("--mem=false", "--data", rebuilt)
		Eventually(refused).WithTimeout(startTimeout).Should(gexec.Exit())
		GinkgoWriter.Printf(
			"RESULT start with no secrets.key: exit code %d, files after %v\n",
			refused.ExitCode(), names(rebuilt),
		)
		Expect(refused.ExitCode()).ToNot(BeZero())
		Expect(string(refused.Out.Contents()) + string(refused.Err.Contents())).
			To(ContainSubstring("secrets key does not match"))

		Expect(os.WriteFile(
			filepath.Join(rebuilt, "secrets.key"),
			MustSucceed(os.ReadFile(filepath.Join(source, "secrets.key"))), 0o600,
		)).To(Succeed())
		_, _, address := startCore("--mem=false", "--data", rebuilt)
		starttestutil.LogIn(address, "test-password")
		GinkgoWriter.Println(
			"RESULT start with the old secrets.key: running, and the old password logs in",
		)
	})
})
