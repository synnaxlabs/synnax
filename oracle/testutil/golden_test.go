// Copyright 2027 Synnax Labs, Inc.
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

const golden = "-- out/a.go --\npackage a\n\nvar A = 1\n" +
	"-- out/b.go --\npackage b\n"

var goldenPlugin = &mockPlugin{files: []plugin.File{
	{Path: "out/b.go", Content: []byte("package b")},
	{Path: "out/a.go", Content: []byte("package a\n\nvar A = 1\n")},
}}

var _ = Describe("GoldenCases", func() {
	DescribeTable("Should give each case to ExpectGolden", func(dir string) {
		ExpectGolden(dir, goldenPlugin)
	}, GoldenCases("testdata/golden"))

	DescribeTable("Should fail when there is no case", func(dir string) {
		Expect(InterceptGomegaFailure(func() { ExpectGolden(dir, goldenPlugin) })).
			To(MatchError(ContainSubstring("in.oracle")))
	}, GoldenCases("testdata/missing"))

	It("Should give one entry for each folder with a schema", func() {
		Expect(GoldenCases("testdata/golden")).To(HaveLen(2))
	})
})

var _ = Describe("ExpectGolden", func() {
	var dir string
	write := func(name, content string) {
		GinkgoHelper()
		Expect(os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644)).
			To(Succeed())
	}
	BeforeEach(func() {
		dir = filepath.Join(GinkgoT().TempDir(), "user")
		Expect(os.Mkdir(dir, 0o755)).To(Succeed())
		write("in.oracle", "User struct {}")
	})

	It("Should let the schema import the other schemas of its folder", func() {
		write(
			"in.oracle",
			"import \"schemas/unit\"\n\nUser struct {\n    u unit.Unit\n}",
		)
		write("unit.oracle", "Unit struct {}")
		write("out.golden", golden)
		ExpectGolden(dir, goldenPlugin)
	})

	It("Should let the schema import the schemas of its subfolders", func() {
		Expect(os.Mkdir(filepath.Join(dir, "x"), 0o755)).To(Succeed())
		write(
			"in.oracle",
			"import \"schemas/x/unit\"\n\nUser struct {\n    u unit.Unit\n}",
		)
		write("x/unit.oracle", "Unit struct {}")
		write("out.golden", golden)
		ExpectGolden(dir, goldenPlugin)
	})

	It("Should fail with the lines that differ when the golden file is stale", func() {
		write("out.golden", strings.Replace(golden, "var A = 1", "var A = 2", 1))
		Expect(InterceptGomegaFailure(func() { ExpectGolden(dir, goldenPlugin) })).
			To(MatchError(SatisfyAll(
				ContainSubstring("out.golden is stale. Run the specs with -update"),
				// go-cmp writes some spaces as no-break spaces.
				MatchRegexp(`(?m)^-[\s\x{a0}]+var A = 2$`),
				MatchRegexp(`(?m)^\+[\s\x{a0}]+var A = 1$`),
			)))
	})

	It("Should fail when there is no golden file", func() {
		Expect(InterceptGomegaFailure(func() { ExpectGolden(dir, goldenPlugin) })).
			To(MatchError(ContainSubstring("out.golden is stale")))
	})

	It("Should fail when a generated Go file does not parse", func() {
		broken := &mockPlugin{files: []plugin.File{
			{Path: "out/a.go", Content: []byte("package a\n\nvar A =\n")},
		}}
		write("out.golden", "-- out/a.go --\npackage a\n\nvar A =\n")
		Expect(InterceptGomegaFailure(func() { ExpectGolden(dir, broken) })).
			To(MatchError(ContainSubstring("expected operand")))
	})

	It("Should write the golden file with the update flag", func() {
		write("out.golden", "old")
		Expect(flag.Set("update", "true")).To(Succeed())
		DeferCleanup(func() { Expect(flag.Set("update", "false")).To(Succeed()) })
		ExpectGolden(dir, goldenPlugin)
		Expect(fs.ReadFile(os.DirFS(dir), "out.golden")).To(BeEquivalentTo(golden))
	})
})
