// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package surface_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/cmd/surface"
	. "github.com/synnaxlabs/x/testutil"
)

const lib = `package lib

// Name is the name.
const Name = "a" // trailing

//go:embed data.txt
var data string
`

var _ = Describe("Affected", func() {
	var base, head string

	write := func(root, name, content string) {
		GinkgoHelper()
		p := filepath.Join(root, filepath.FromSlash(name))
		Expect(os.MkdirAll(filepath.Dir(p), 0o755)).To(Succeed())
		Expect(os.WriteFile(p, []byte(content), 0o644)).To(Succeed())
	}

	BeforeEach(func() {
		base, head = GinkgoT().TempDir(), GinkgoT().TempDir()
		for _, root := range []string{base, head} {
			write(root, "go.mod", "module example.com/m\n\ngo 1.22\n")
			write(root, "app/main.go", `package main

import _ "example.com/m/lib"

func main() {}
`)
			write(root, "app/main_test.go", "package main\n")
			write(root, "lib/lib.go", lib)
			write(root, "lib/data.txt", "data")
			write(root, "lib/README.md", "docs")
			write(root, "other/other.go", "package other\n")
		}
	})

	affected := func(ctx SpecContext, changed ...string) string {
		GinkgoHelper()
		return MustSucceed(surface.Affected(ctx, base, head, "app", changed))
	}

	DescribeTable("Should ignore only the comments that are not directives",
		func(ctx SpecContext, a, b string, affects bool) {
			write(base, "lib/extra.go", a)
			write(head, "lib/extra.go", b)
			expected := ""
			if affects {
				expected = "lib/extra.go"
			}
			Expect(affected(ctx, "lib/extra.go")).To(Equal(expected))
		},
		Entry("same file", lib, lib, false),
		Entry("changed doc comment", lib, `package lib

// Name is the name of the thing, with more words.
const Name = "a"

//go:embed data.txt
var data string
`, false),
		Entry("added block comment", "package lib\n\nvar x = 1\n",
			"package lib\n\n/* a\nb */\nvar x = 1\n", false),
		Entry("changed code", lib, `package lib

// Name is the name.
const Name = "b" // trailing

//go:embed data.txt
var data string
`, true),
		Entry("changed go:embed directive", lib, `package lib

// Name is the name.
const Name = "a" // trailing

//go:embed README.md
var data string
`, true),
		Entry("changed build constraint",
			"//go:build linux\n\npackage lib\n", "//go:build windows\n\npackage lib\n",
			true),
		Entry("removed blank line after a build constraint",
			"//go:build ignore\n\npackage lib\n", "//go:build ignore\npackage lib\n",
			true),
		Entry("block comment before a build constraint",
			"//go:build ignore\n\npackage lib\n",
			"/* a */\n//go:build ignore\n\npackage lib\n", true),
		Entry("changed +build line",
			"// +build linux\n\npackage lib\n", "// +build windows\n\npackage lib\n",
			true),
		Entry(
			"changed comment with a colon that is not a directive",
			"package lib\n\n//Note:a\nvar x = 1\n",
			"package lib\n\n//Note:b\nvar x = 1\n",
			false,
		),
		Entry("changed line directive",
			"package lib\n\n//line a.go:1\nvar x = 1\n",
			"package lib\n\n//line b.go:1\nvar x = 1\n", true),
		Entry("comment that joins two tokens",
			"package lib\n\nvar a/**/b = 1\n", "package lib\n\nvar ab = 1\n", true),
		Entry("comment with a newline in an expression",
			"package lib\n\nvar x = 1 +\n2\n", "package lib\n\nvar x = 1 /*\n*/ + 2\n",
			true),
		Entry("cgo preamble",
			"package lib\n\n// #include <a.h>\nimport \"C\"\n",
			"package lib\n\n// #include <b.h>\nimport \"C\"\n", true),
		Entry("invalid source",
			"package lib\n\nvar x = \"\n", "package lib\n\nvar x = \"\n", true),
	)

	It("Should return nothing when no file changed", func(ctx SpecContext) {
		Expect(affected(ctx)).To(BeEmpty())
	})

	It("Should skip a test file", func(ctx SpecContext) {
		write(head, "app/main_test.go", "package main\n\nvar x = 1\n")
		Expect(affected(ctx, "app/main_test.go")).To(BeEmpty())
	})

	It("Should skip a package that is not imported", func(ctx SpecContext) {
		write(head, "other/other.go", "package other\n\nvar x = 1\n")
		Expect(affected(ctx, "other/other.go")).To(BeEmpty())
	})

	It("Should skip a Go file whose comments changed", func(ctx SpecContext) {
		write(head, "lib/lib.go", "// Package lib is a library.\n"+lib)
		Expect(affected(ctx, "lib/lib.go")).To(BeEmpty())
	})

	It("Should return a Go file whose code changed", func(ctx SpecContext) {
		write(head, "lib/lib.go", lib+"\nvar y = 2\n")
		Expect(affected(ctx, "other/other.go", "lib/lib.go")).To(Equal("lib/lib.go"))
	})

	It("Should return a Go file added to an imported package", func(ctx SpecContext) {
		write(head, "lib/new.go", "package lib\n")
		Expect(affected(ctx, "lib/new.go")).To(Equal("lib/new.go"))
	})

	It("Should return a Go file deleted from an imported package",
		func(ctx SpecContext) {
			write(base, "lib/old.go", "package lib\n")
			Expect(affected(ctx, "lib/old.go")).To(Equal("lib/old.go"))
		})

	It("Should return an embedded file", func(ctx SpecContext) {
		write(head, "lib/data.txt", "other")
		Expect(affected(ctx, "lib/data.txt")).To(Equal("lib/data.txt"))
	})

	It("Should return an embedded file outside the package directory",
		func(ctx SpecContext) {
			for _, root := range []string{base, head} {
				write(root, "lib/assets/a.txt", "a")
				write(
					root,
					"lib/assets.go",
					"package lib\n\nimport _ \"embed\"\n\n//go:embed assets/a.txt\nvar a string\n",
				)
			}
			Expect(affected(ctx, "lib/assets/a.txt")).To(Equal("lib/assets/a.txt"))
		})

	It("Should fail when a changed Go file cannot be read", func(ctx SpecContext) {
		for _, root := range []string{base, head} {
			Expect(
				os.MkdirAll(filepath.Join(root, "lib", "dir.go"), 0o755),
			).To(Succeed())
		}
		Expect(surface.Affected(ctx, base, head, "app", []string{"lib/dir.go"})).
			Error().To(MatchError(ContainSubstring("dir.go")))
	})

	It("Should return a file that is not Go in an imported package",
		func(ctx SpecContext) {
			Expect(affected(ctx, "lib/README.md")).To(Equal("lib/README.md"))
		})

	DescribeTable("Should return a module file",
		func(ctx SpecContext, name string) {
			Expect(affected(ctx, name)).To(Equal(name))
		},
		Entry("go.mod", "go.mod"),
		Entry("go.sum", "go.sum"),
		Entry("go.work in another directory", "x/go.work"),
	)

	It("Should return a package that only the base imports", func(ctx SpecContext) {
		write(base, "app/main.go", `package main

import (
	_ "example.com/m/lib"
	_ "example.com/m/other"
)

func main() {}
`)
		write(head, "other/other.go", "package other\n\nvar x = 1\n")
		Expect(affected(ctx, "other/other.go")).To(Equal("other/other.go"))
	})

	It("Should return a file in a module that a local replace points to",
		func(ctx SpecContext) {
			for _, root := range []string{base, head} {
				write(root, "go.mod", "module example.com/m\n\ngo 1.22\n\n"+
					"require example.com/sib v0.0.0\n\n"+
					"replace example.com/sib => ./sib\n")
				write(root, "sib/go.mod", "module example.com/sib\n\ngo 1.22\n")
				write(root, "sib/sib.go", "package sib\n")
				write(root, "app/main.go", `package main

import _ "example.com/sib"

func main() {}
`)
			}
			write(head, "sib/sib.go", "package sib\n\nvar x = 1\n")
			Expect(affected(ctx, "sib/sib.go")).To(Equal("sib/sib.go"))
		})

	It("Should skip the standard library without resolving its links",
		func(ctx SpecContext) {
			if runtime.GOOS == "windows" {
				Skip("the fake go command is a shell script")
			}
			goBin := MustSucceed(exec.LookPath("go"))
			bin := GinkgoT().TempDir()
			goroot := filepath.Join(bin, "goroot")
			Expect(os.Symlink(filepath.Join(bin, "missing"), goroot)).To(Succeed())
			write(bin, "go", "#!/bin/sh\n\""+goBin+"\" \"$@\" || exit $?\n"+
				`echo '{"Dir": "`+filepath.Join(goroot, "src", "fmt")+
				`", "Standard": true}'`+"\n")
			Expect(os.Chmod(filepath.Join(bin, "go"), 0o755)).To(Succeed())
			GinkgoT().Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
			Expect(affected(ctx, "lib/lib.go")).To(BeEmpty())
		})

	It("Should fail when a checkout does not build the package", func(ctx SpecContext) {
		Expect(os.RemoveAll(filepath.Join(base, "app"))).To(Succeed())
		Expect(surface.Affected(ctx, base, head, "app", nil)).Error().
			To(MatchError(ContainSubstring("go list")))
	})
})
