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
	"flag"
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/oracle/plugin"
	. "github.com/synnaxlabs/oracle/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("ExpectGolden", func() {
	const golden = "-- out/a.go --\npackage a\n-- out/b.go --\npackage b\n"
	var (
		dir string
		p   *mockPlugin
	)
	BeforeEach(func() {
		dir = filepath.Join(GinkgoT().TempDir(), "user")
		Expect(os.Mkdir(dir, 0o755)).To(Succeed())
		Expect(os.WriteFile(
			filepath.Join(dir, "in.oracle"), []byte("User struct {}"), 0o644,
		)).To(Succeed())
		p = &mockPlugin{files: []plugin.File{
			{Path: "out/b.go", Content: []byte("package b")},
			{Path: "out/a.go", Content: []byte("package a\n")},
		}}
	})
	writeGolden := func(content string) {
		GinkgoHelper()
		Expect(os.WriteFile(
			filepath.Join(dir, "out.golden"), []byte(content), 0o644,
		)).To(Succeed())
	}

	It("Should pass when the output is the golden file", func() {
		writeGolden(golden)
		ExpectGolden(dir, p)
	})

	It("Should fail with the lines that differ when the golden file is stale", func() {
		writeGolden("-- out/a.go --\npackage a\n-- out/b.go --\npackage old\n")
		failures := InterceptGomegaFailures(func() { ExpectGolden(dir, p) })
		Expect(failures).To(ConsistOf(SatisfyAll(
			ContainSubstring("out.golden is stale. Run the specs with -update"),
			MatchRegexp(`(?m)^-.*package old`),
			MatchRegexp(`(?m)^\+.*package b`),
		)))
	})

	It("Should fail when there is no golden file", func() {
		failures := InterceptGomegaFailures(func() { ExpectGolden(dir, p) })
		Expect(failures).To(ConsistOf(ContainSubstring("package a")))
	})

	It("Should write the golden file with the update flag", func() {
		writeGolden("old")
		Expect(flag.Set("update", "true")).To(Succeed())
		DeferCleanup(func() { Expect(flag.Set("update", "false")).To(Succeed()) })
		ExpectGolden(dir, p)
		Expect(string(MustSucceed(os.ReadFile(filepath.Join(dir, "out.golden"))))).
			To(Equal(golden))
	})
})
