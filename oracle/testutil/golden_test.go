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
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/oracle/plugin"
	. "github.com/synnaxlabs/oracle/testutil"
)

var _ = Describe("ExpectGolden", func() {
	const golden = "-- out/a.go --\npackage a\n\nvar A = 1\n" +
		"-- out/b.go --\npackage b\n"
	var (
		dir string
		p   *mockPlugin
	)
	write := func(name, content string) {
		GinkgoHelper()
		path := filepath.Join(dir, name)
		Expect(os.MkdirAll(filepath.Dir(path), 0o755)).To(Succeed())
		Expect(os.WriteFile(path, []byte(content), 0o644)).To(Succeed())
	}
	BeforeEach(func() {
		dir = GinkgoT().TempDir()
		write("one/in.oracle", "User struct {}")
		write("one/out.golden", golden)
		write("two/in.oracle", "Task struct {}")
		write("two/out.golden", golden)
		p = &mockPlugin{files: []plugin.File{
			{Path: "out/b.go", Content: []byte("package b")},
			{Path: "out/a.go", Content: []byte("package a\n\nvar A = 1\n")},
		}}
	})

	It("Should pass when the output is the golden file of each case", func() {
		ExpectGolden(dir, p)
	})

	It("Should fail with the lines that differ in each stale file", func() {
		stale := strings.Replace(golden, "var A = 1", "var A = 2", 1)
		write("one/out.golden", stale)
		write("two/out.golden", stale)
		failures := InterceptGomegaFailures(func() { ExpectGolden(dir, p) })
		Expect(failures).To(ConsistOf(SatisfyAll(
			ContainSubstring("Run the specs with -update"),
			ContainSubstring("one/out.golden"),
			ContainSubstring("two/out.golden"),
			// go-cmp writes some spaces as no-break spaces.
			MatchRegexp(`(?m)^-[\s\x{a0}]+var A = 2$`),
			MatchRegexp(`(?m)^\+[\s\x{a0}]+var A = 1$`),
		)))
	})

	It("Should fail when a case has no golden file", func() {
		write("three/in.oracle", "Rack struct {}")
		failures := InterceptGomegaFailures(func() { ExpectGolden(dir, p) })
		Expect(failures).To(ConsistOf(ContainSubstring("three/out.golden")))
	})

	It("Should fail when there is no case", func() {
		empty := GinkgoT().TempDir()
		failures := InterceptGomegaFailures(func() { ExpectGolden(empty, p) })
		Expect(failures).To(ConsistOf(ContainSubstring("no golden case in " + empty)))
	})

	It("Should write the golden files with the update flag", func() {
		write("one/out.golden", "old")
		write("three/in.oracle", "Rack struct {}")
		Expect(flag.Set("update", "true")).To(Succeed())
		DeferCleanup(func() { Expect(flag.Set("update", "false")).To(Succeed()) })
		ExpectGolden(dir, p)
		for _, name := range []string{"one", "three"} {
			Expect(fs.ReadFile(os.DirFS(dir), name+"/out.golden")).
				To(BeEquivalentTo(golden))
		}
	})
})
