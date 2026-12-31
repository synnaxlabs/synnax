// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package exports_test

import (
	"go/token"
	"os"
	"path/filepath"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/x/exports"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

type finding struct {
	File      string
	Kind      string
	Name      string
	TestsOnly bool
}

func summarize(findings []exports.Finding) []finding {
	out := make([]finding, len(findings))
	for i, f := range findings {
		out[i] = finding{
			File:      filepath.Base(f.Position.Filename),
			Kind:      f.Kind,
			Name:      f.Name,
			TestsOnly: f.TestsOnly,
		}
	}
	return out
}

var modules = []string{"testdata/a", "testdata/b"}

// setTempDir points os.TempDir at dir: TMPDIR on Unix, TMP and TEMP on Windows.
func setTempDir(dir string) {
	for _, key := range []string{"TMPDIR", "TMP", "TEMP"} {
		GinkgoT().Setenv(key, dir)
	}
}

var _ = Describe("Check", func() {
	It(
		"Should report exported identifiers no other package uses",
		func(ctx SpecContext) {
			findings := MustSucceed(exports.Check(ctx, exports.Config{
				Modules: modules,
				GOOS:    []string{"linux", "windows"},
			}))
			Expect(summarize(findings)).To(Equal([]finding{
				{File: "lib.go", Kind: "func", Name: "Internal"},
				{File: "lib.go", Kind: "func", Name: "Tested", TestsOnly: true},
				{File: "lib.go", Kind: "func", Name: "OtherTests", TestsOnly: true},
				{File: "lib.go", Kind: "var", Name: "Dead"},
				{File: "lib.go", Kind: "method", Name: "Side"},
				{File: "lib.go", Kind: "type", Name: "Handler"},
				{File: "lib.go", Kind: "method", Name: "Handle"},
				{File: "lib.go", Kind: "type", Name: "Box"},
				{File: "lib.go", Kind: "method", Name: "Read"},
				{File: "windows.go", Kind: "func", Name: "WindowsOnly"},
				{File: "user.go", Kind: "func", Name: "Run"},
			}))
		},
	)

	It(
		"Should judge an identifier only on the GOOS values given",
		func(ctx SpecContext) {
			findings := summarize(MustSucceed(exports.Check(ctx, exports.Config{
				Modules: modules,
				GOOS:    []string{"linux"},
			})))
			Expect(findings).To(ContainElement(
				finding{File: "shared.go", Kind: "func", Name: "UsedOnWindows"},
			))
			Expect(findings).ToNot(ContainElement(HaveField("Name", "WindowsOnly")))
		},
	)

	It(
		"Should keep a method that an interface deep in a dependency declares",
		func(ctx SpecContext) {
			findings := summarize(MustSucceed(exports.Check(ctx, exports.Config{
				Modules: modules,
				GOOS:    []string{"linux"},
			})))
			Expect(findings).ToNot(ContainElement(HaveField("Name", "Ping")))
		},
	)

	It(
		"Should check only the modules that the workspace does not add",
		func(ctx SpecContext) {
			findings := MustSucceed(exports.Check(ctx, exports.Config{
				Modules:   []string{"testdata/b"},
				Workspace: []string{"testdata/a", "testdata/b"},
				GOOS:      []string{"linux"},
			}))
			Expect(summarize(findings)).To(Equal([]finding{
				{File: "user.go", Kind: "func", Name: "Run"},
			}))
		},
	)

	It("Should name the package and receiver of a method", func(ctx SpecContext) {
		findings := MustSucceed(exports.Check(ctx, exports.Config{
			Modules: modules,
			GOOS:    []string{"linux"},
		}))
		Expect(findings).To(ContainElement(SatisfyAll(
			HaveField("Package", "example.com/a/lib"),
			HaveField("Receiver", "Box"),
			HaveField("Name", "Read"),
		)))
	})

	It(
		"Should return an error when it cannot create the workspace",
		func(ctx SpecContext) {
			notDir := filepath.Join(GinkgoT().TempDir(), "file")
			Expect(os.WriteFile(notDir, nil, 0o644)).To(Succeed())
			setTempDir(notDir)
			Expect(exports.Check(ctx, exports.Config{
				Modules: modules,
				GOOS:    []string{"linux"},
			})).Error().To(MatchError(ContainSubstring("exports: create workspace directory")))
		},
	)

	It(
		"Should remove its workspace when a package fails to load",
		func(ctx SpecContext) {
			tmp := GinkgoT().TempDir()
			setTempDir(tmp)
			Expect(exports.Check(ctx, exports.Config{
				Modules: []string{"testdata/missing"},
				GOOS:    []string{"linux"},
			})).Error().To(MatchError(ContainSubstring("exports: load packages")))
			Expect(os.ReadDir(tmp)).To(BeEmpty())
		},
	)

	It("Should return an error when a package fails to load", func(ctx SpecContext) {
		Expect(exports.Check(ctx, exports.Config{
			Modules: []string{"testdata/missing"},
			GOOS:    []string{"linux"},
		})).Error().To(MatchError(ContainSubstring("exports: load packages")))
	})

	It("Should return an error for a file with a broken package clause", func(
		ctx SpecContext,
	) {
		dir := copyModules(edit{libGo, "package lib\n", "packag lib\n"})
		Expect(exports.Check(ctx, exports.Config{
			Modules: []string{filepath.Join(dir, "testdata/a")},
			GOOS:    []string{"linux"},
		})).Error().To(MatchError(ContainSubstring("exports: load packages")))
	})

	It("Should return an error for a type error in a module", func(ctx SpecContext) {
		dir := copyModules(
			edit{libGo, "func Used() {}\n", "func Used() { _ = undefined }\n"},
		)
		Expect(exports.Check(ctx, exports.Config{
			Modules: []string{filepath.Join(dir, "testdata/a")},
			GOOS:    []string{"linux"},
		})).Error().To(MatchError(ContainSubstring("undefined: undefined")))
	})

	It(
		"Should return an error when it cannot run the go command",
		func(ctx SpecContext) {
			GinkgoT().Setenv("PATH", GinkgoT().TempDir())
			Expect(exports.Check(ctx, exports.Config{
				Modules: modules,
				GOOS:    []string{"linux"},
			})).Error().To(MatchError(ContainSubstring("exports: find GOROOT")))
		},
	)

	It("Should load modules under a path with a space", func(ctx SpecContext) {
		dir := filepath.Join(GinkgoT().TempDir(), "with space")
		for _, m := range append(modules, "testdata/c") {
			Expect(os.CopyFS(filepath.Join(dir, m), os.DirFS(m))).To(Succeed())
		}
		findings := MustSucceed(exports.Check(ctx, exports.Config{
			Modules: []string{
				filepath.Join(dir, "testdata/a"),
				filepath.Join(dir, "testdata/b"),
			},
			GOOS: []string{"linux"},
		}))
		Expect(summarize(findings)).To(ContainElement(
			finding{File: "lib.go", Kind: "func", Name: "Internal"},
		))
	})

	DescribeTable("Should return a validation error for an incomplete config",
		func(ctx SpecContext, cfg exports.Config, field string) {
			Expect(exports.Check(ctx, cfg)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(field)),
			))
		},
		Entry("no modules", exports.Config{GOOS: []string{"linux"}}, "modules"),
		Entry("no GOOS", exports.Config{Modules: modules}, "goos"),
	)
})

type edit struct{ file, old, new string }

// copyModules copies the test modules into a new directory, applies the edits, and
// returns the directory.
func copyModules(edits ...edit) string {
	GinkgoHelper()
	dir := GinkgoT().TempDir()
	for _, m := range append(modules, "testdata/c") {
		Expect(os.CopyFS(filepath.Join(dir, m), os.DirFS(m))).To(Succeed())
	}
	root := MustSucceed(os.OpenRoot(dir))
	DeferCleanup(root.Close)
	for _, e := range edits {
		src := string(MustSucceed(root.ReadFile(e.file)))
		Expect(src).To(ContainSubstring(e.old))
		src = strings.Replace(src, e.old, e.new, 1)
		Expect(root.WriteFile(e.file, []byte(src), 0o644)).To(Succeed())
	}
	return dir
}

const (
	fakeGo     = "testdata/a/fake/fake.go"
	libGo      = "testdata/a/lib/lib.go"
	partGo     = "testdata/a/internal/part/part.go"
	libTestGo  = "testdata/a/lib/lib_test.go"
	userGo     = "testdata/b/user/user.go"
	userTestGo = "testdata/b/user/user_test.go"
	shallowGo  = "testdata/c/shallow/shallow.go"
)

const closer = `

type Closer interface{ Close() }

type File struct{}

func (File) Close() {}
`

var _ = Describe("Check through interfaces", func() {
	DescribeTable("Should judge a method by the interfaces it satisfies",
		func(ctx SpecContext, edits []edit, name string, kept bool) {
			dir := copyModules(edits...)
			findings := summarize(MustSucceed(exports.Check(ctx, exports.Config{
				Modules: []string{
					filepath.Join(dir, "testdata/a"),
					filepath.Join(dir, "testdata/b"),
				},
				GOOS: []string{"linux"},
			})))
			method := finding{File: "lib.go", Kind: "method", Name: name}
			if kept {
				Expect(findings).ToNot(ContainElement(method))
			} else {
				Expect(findings).To(ContainElement(method))
			}
		},
		Entry(
			"keep one that another package calls through a value of the interface",
			[]edit{
				{libGo, "func Used() {}\n", "func Used() {}\n" + closer +
					"\nfunc OpenFile() Closer { return File{} }\n"},
				{userGo, "lib.Used()", "lib.Used()\n\tlib.OpenFile().Close()"},
			},
			"Close", true,
		),
		Entry(
			"keep one whose interface another package implements for an API of it",
			[]edit{
				{libGo, "func Used() {}\n", "func Used() {}\n" + closer +
					"\nfunc Shut(c Closer) { c.Close() }\n"},
				{userGo, "lib.Used()", "lib.Used()\n\tlib.Shut(door{})"},
				{
					userGo,
					"func Run()",
					"type door struct{}\n\nfunc (door) Close() {}\n\n" +
						"func Run()",
				},
			},
			"Close", true,
		),
		Entry(
			"keep one that an unexported interface of a dependency module asserts",
			[]edit{
				{libGo, "type Pong struct{}", "type Named struct{}\n\n" +
					"func (Named) Name() string { return \"\" }\n\ntype Pong struct{}"},
				{userGo, "shallow.Run(lib.Pong{})", "shallow.Run(lib.Named{})"},
				{shallowGo, "\tif p, ok", "\tif n, ok := v.(namer); ok {\n" +
					"\t\t_ = n.Name()\n\t}\n\tif p, ok"},
				{
					shallowGo,
					"// Run keeps",
					"type namer interface{ Name() string }\n\n" +
						"// Run keeps",
				},
			},
			"Name", true,
		),
		Entry(
			"report one whose interface only another package's tests name",
			[]edit{
				{libGo, "func Used() {}\n", "func Used() {}\n" + closer},
				{userTestGo, "_ = lib.OtherTests", "_ = lib.OtherTests\n\t" +
					"_ lib.Closer = lib.File{}"},
			},
			"Close", false,
		),
		Entry(
			"report one whose interface only its own package's external test declares",
			[]edit{
				{libGo, "func Used() {}\n", "func Used() {}\n\n" +
					"type File struct{}\n\nfunc (File) Close() {}\n"},
				{
					libTestGo,
					"var _ = lib.Tested",
					"type closer interface{ Close() }\n\n" +
						"var (\n\t_        = lib.Tested\n\t_ closer = lib.File{}\n)",
				},
			},
			"Close", false,
		),
	)
})

var _ = Describe("Check through aliases", func() {
	twoAliases := []edit{{
		libGo,
		"type Mode int",
		"type Mode int\n\ntype Part = part.Part\n\ntype Old = part.Part",
	}}
	DescribeTable("Should judge an alias by the API that carries its target",
		func(ctx SpecContext, edits []edit, alias finding, kept bool) {
			dir := copyModules(edits...)
			findings := summarize(MustSucceed(exports.Check(ctx, exports.Config{
				Modules: []string{
					filepath.Join(dir, "testdata/a"),
					filepath.Join(dir, "testdata/b"),
				},
				GOOS: []string{"linux"},
			})))
			if kept {
				Expect(findings).ToNot(ContainElement(alias))
			} else {
				Expect(findings).To(ContainElement(alias))
			}
		},
		Entry(
			"keep one of an internal type that a used API of its package carries",
			[]edit{{libGo, "type Mode int", "type Mode int\n\ntype Part = part.Part"}},
			finding{File: "lib.go", Kind: "type", Name: "Part"}, true,
		),
		Entry(
			"keep one of an unexported type that a used API of its package carries",
			[]edit{
				{libGo, "Mode Mode\n", "Mode Mode\n\tSize size\n"},
				{
					libGo,
					"type Mode int",
					"type Mode int\n\ntype size int\n\ntype Size = size",
				},
			},
			finding{File: "lib.go", Kind: "type", Name: "Size"}, true,
		),
		Entry(
			"report one of an unexported type that no used API carries",
			[]edit{{
				libGo,
				"type Mode int",
				"type Mode int\n\ntype size int\n\ntype Size = size",
			}},
			finding{File: "lib.go", Kind: "type", Name: "Size"}, false,
		),
		Entry(
			"report one of an exported type of its own package",
			[]edit{{libGo, "type Mode int", "type Mode int\n\ntype Old = Config"}},
			finding{File: "lib.go", Kind: "type", Name: "Old"}, false,
		),
		Entry(
			"report one of an exported type of its own internal package",
			[]edit{{partGo, "type Part", "type Old = Part\n\ntype Part"}},
			finding{File: "part.go", Kind: "type", Name: "Old"}, false,
		),
		Entry(
			"report one of an exported type that users can import",
			[]edit{
				{
					libGo,
					"import \"example.com/a/internal/part\"",
					"import (\n\t\"time\"\n\n\t\"example.com/a/internal/part\"\n)",
				},
				{libGo, "Mode Mode\n", "Mode Mode\n\tAt   time.Time\n"},
				{libGo, "type Mode int", "type Mode int\n\ntype Clock = time.Time"},
			},
			finding{File: "lib.go", Kind: "type", Name: "Clock"}, false,
		),
		Entry(
			"report one of an internal type that its users can import",
			[]edit{{partGo, "type Part", "type Bit = bit.Bit\n\ntype Part"}},
			finding{File: "part.go", Kind: "type", Name: "Bit"}, false,
		),
		Entry(
			"report one of a built-in type",
			[]edit{{
				libGo,
				"func Used() {}",
				"func Used() error { return nil }\n\ntype Fault = error",
			}},
			finding{File: "lib.go", Kind: "type", Name: "Fault"}, false,
		),
		Entry(
			"report one of an alias that users can name",
			[]edit{{
				libGo,
				"type Mode int",
				"type Mode int\n\ntype Old = Part\n\ntype Part = part.Part",
			}},
			finding{File: "lib.go", Kind: "type", Name: "Old"}, false,
		),
		Entry(
			"report one of an internal type that has another alias in use",
			[]edit{
				{
					libGo,
					"type Mode int",
					"type Mode int\n\ntype Part = part.Part\n\ntype Old = part.Part",
				},
				{userGo, "lib.Used()", "lib.Used()\n\t_ = lib.Part{}"},
			},
			finding{File: "lib.go", Kind: "type", Name: "Old"}, false,
		),
		Entry(
			"report one of an internal type that has an alias of it in use",
			[]edit{
				{
					libGo,
					"type Mode int",
					"type Mode int\n\ntype Part = part.Part\n\ntype Other = Part",
				},
				{userGo, "lib.Used()", "lib.Used()\n\t_ = lib.Other{}"},
			},
			finding{File: "lib.go", Kind: "type", Name: "Part"}, false,
		),
		Entry("keep the first of two of an internal type", twoAliases,
			finding{File: "lib.go", Kind: "type", Name: "Part"}, true),
		Entry("report the second of two of an internal type", twoAliases,
			finding{File: "lib.go", Kind: "type", Name: "Old"}, false),
		Entry(
			"report one of an internal type that only another package's API carries",
			[]edit{{
				fakeGo,
				"func Server() {}",
				"import \"example.com/a/internal/part\"\n\nfunc Server() {}\n\n" +
					"type Part = part.Part",
			}},
			finding{File: "fake.go", Kind: "type", Name: "Part"}, false,
		),
	)
})

var _ = Describe("Check with a base", func() {
	DescribeTable("Should return only the findings that the base lacks",
		func(ctx SpecContext, edits []edit, expected []finding) {
			findings := MustSucceed(exports.Check(ctx, exports.Config{
				Modules: modules,
				GOOS:    []string{"linux"},
				Base:    copyModules(edits...),
			}))
			Expect(summarize(findings)).To(Equal(expected))
		},
		Entry(
			"an unchanged backlog at other lines",
			[]edit{{libGo, "package lib\n", "package lib\n\n\n"}},
			[]finding{},
		),
		Entry(
			"a new function that only test code uses",
			[]edit{
				{libGo, "func Tested() {}\n", ""},
				{libTestGo, "lib.Tested", "lib.Used"},
			},
			[]finding{{File: "lib.go", Kind: "func", Name: "Tested", TestsOnly: true}},
		),
		Entry(
			"a method of the same name on another type",
			[]edit{
				{libGo, "func (Square) Side()", "func (Op) Side()"},
				{libGo, "Square{}.Side()", "Op{}.Side()"},
			},
			[]finding{{File: "lib.go", Kind: "method", Name: "Side"}},
		),
		Entry(
			"an identifier of the same name and another kind",
			[]edit{{libGo, "var Dead = 1", "const Dead = 1"}},
			[]finding{{File: "lib.go", Kind: "var", Name: "Dead"}},
		),
		Entry(
			"an identifier of the same name in another package",
			[]edit{
				{libGo, "func Internal() {}\n", ""},
				{libGo, "{ Internal() }", "{}"},
				{userGo, "func Run()", "func Internal() {}\n\nfunc Run()"},
			},
			[]finding{{File: "lib.go", Kind: "func", Name: "Internal"}},
		),
		Entry(
			"a finding that only test code now uses",
			[]edit{{libTestGo, "lib.Tested", "lib.Used"}},
			[]finding{},
		),
	)

	It(
		"Should return every finding of a module that the base lacks",
		func(ctx SpecContext) {
			base := GinkgoT().TempDir()
			Expect(os.CopyFS(
				filepath.Join(base, "testdata/a"),
				os.DirFS("testdata/a"),
			)).To(Succeed())
			findings := MustSucceed(exports.Check(ctx, exports.Config{
				Modules: modules,
				GOOS:    []string{"linux"},
				Base:    base,
			}))
			Expect(summarize(findings)).To(Equal([]finding{
				{File: "user.go", Kind: "func", Name: "Run"},
			}))
		},
	)

	It(
		"Should return every finding when the base holds no module",
		func(ctx SpecContext) {
			findings := MustSucceed(exports.Check(ctx, exports.Config{
				Modules: []string{"testdata/a"},
				GOOS:    []string{"linux"},
				Base:    GinkgoT().TempDir(),
			}))
			Expect(findings).To(ContainElement(HaveField("Name", "Internal")))
		},
	)

	It(
		"Should return every finding of a gated module and usage",
		func(ctx SpecContext) {
			findings := MustSucceed(exports.Check(ctx, exports.Config{
				Modules: modules,
				GOOS:    []string{"linux"},
				Base:    copyModules(),
				Gated: []exports.Gate{
					{Module: "testdata/a", Usage: "tests-only"},
					{Module: "testdata/b", Usage: "unused"},
				},
			}))
			Expect(summarize(findings)).To(Equal([]finding{
				{File: "lib.go", Kind: "func", Name: "Tested", TestsOnly: true},
				{File: "lib.go", Kind: "func", Name: "OtherTests", TestsOnly: true},
				{File: "user.go", Kind: "func", Name: "Run"},
			}))
			Expect(findings).To(HaveEach(HaveField("Module", BeElementOf(modules))))
		},
	)

	It(
		"Should return a validation error for an unknown gate usage",
		func(ctx SpecContext) {
			Expect(exports.Check(ctx, exports.Config{
				Modules: modules,
				GOOS:    []string{"linux"},
				Base:    GinkgoT().TempDir(),
				Gated:   []exports.Gate{{Module: "testdata/a", Usage: "dead"}},
			})).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(`gate usage "dead"`)),
			))
		},
	)

	It(
		"Should return a validation error for a gate of an unknown module",
		func(ctx SpecContext) {
			Expect(exports.Check(ctx, exports.Config{
				Modules: modules,
				GOOS:    []string{"linux"},
				Gated:   []exports.Gate{{Module: "testdata/a/", Usage: "unused"}},
			})).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("gate module testdata/a/")),
			))
		},
	)

	It(
		"Should return a validation error for an absolute module",
		func(ctx SpecContext) {
			Expect(exports.Check(ctx, exports.Config{
				Modules: []string{MustSucceed(filepath.Abs("testdata/a"))},
				GOOS:    []string{"linux"},
				Base:    GinkgoT().TempDir(),
			})).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("must be relative")),
			))
		},
	)
})

const caller = "https://github.com/synnaxlabs/synnax/pull/1"

func pending(receiver, name string) exports.Pending {
	return exports.Pending{
		Module:   "testdata/a",
		Package:  "example.com/a/lib",
		Receiver: receiver,
		Name:     name,
		Caller:   caller,
	}
}

var _ = Describe("Check with pending entries", func() {
	var newTestedAndSide []edit
	BeforeEach(func() {
		newTestedAndSide = []edit{
			{libGo, "func Tested() {}\n", ""},
			{libTestGo, "lib.Tested", "lib.Used"},
			{libGo, "func (Square) Side()", "func (Op) Side()"},
			{libGo, "Square{}.Side()", "Op{}.Side()"},
		}
	})

	DescribeTable("Should drop the findings that pending entries name beside a base",
		func(ctx SpecContext, entries []exports.Pending, expected []finding) {
			findings := MustSucceed(exports.Check(ctx, exports.Config{
				Modules: modules,
				GOOS:    []string{"linux"},
				Base:    copyModules(newTestedAndSide...),
				Pending: entries,
			}))
			Expect(summarize(findings)).To(Equal(expected))
		},
		Entry(
			"a function",
			[]exports.Pending{pending("", "Tested")},
			[]finding{{File: "lib.go", Kind: "method", Name: "Side"}},
		),
		Entry(
			"a function and a method",
			[]exports.Pending{pending("", "Tested"), pending("Square", "Side")},
			[]finding{},
		),
	)

	DescribeTable("Should return a validation error for a stale entry beside a base",
		func(ctx SpecContext, entry exports.Pending, name string) {
			Expect(exports.Check(ctx, exports.Config{
				Modules: modules,
				GOOS:    []string{"linux"},
				Base:    copyModules(),
				Pending: []exports.Pending{entry},
			})).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(name+" (caller "+caller+")")),
				MatchError(ContainSubstring("delete the entry")),
			))
		},
		Entry("an identifier that another package uses", pending("", "Used"),
			"example.com/a/lib.Used"),
		Entry("an identifier that is gone", pending("", "Gone"),
			"example.com/a/lib.Gone"),
		Entry("a method of another receiver", pending("Op", "Side"),
			"example.com/a/lib.Op.Side"),
	)

	It(
		"Should not judge an entry of a module that it does not check",
		func(ctx SpecContext) {
			Expect(MustSucceed(exports.Check(ctx, exports.Config{
				Modules:   []string{"testdata/b"},
				Workspace: []string{"testdata/a", "testdata/c"},
				GOOS:      []string{"linux"},
				Base:      copyModules(),
				Pending:   []exports.Pending{pending("", "Used")},
			}))).To(BeEmpty())
		},
	)

	It("Should have no effect without a base", func(ctx SpecContext) {
		findings := MustSucceed(exports.Check(ctx, exports.Config{
			Modules: modules,
			GOOS:    []string{"linux"},
			Pending: []exports.Pending{pending("", "Internal"), pending("", "Used")},
		}))
		Expect(findings).To(ContainElement(HaveField("Name", "Internal")))
	})

	DescribeTable("Should return a validation error for an invalid entry",
		func(ctx SpecContext, entry exports.Pending, message string) {
			Expect(exports.Check(ctx, exports.Config{
				Modules: modules,
				GOOS:    []string{"linux"},
				Pending: []exports.Pending{entry},
			})).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(message)),
			))
		},
		Entry(
			"an unknown module",
			exports.Pending{
				Module:  "testdata/x",
				Package: "example.com/x",
				Name:    "X",
				Caller:  caller,
			},
			"pending module testdata/x",
		),
		Entry(
			"no package",
			exports.Pending{Module: "testdata/a", Name: "Used", Caller: caller},
			"pending .Used (caller "+caller+") must name a package, a name, and a caller",
		),
		Entry(
			"no name",
			exports.Pending{
				Module:  "testdata/a",
				Package: "example.com/a/lib",
				Caller:  caller,
			},
			"must name a package, a name, and a caller",
		),
		Entry(
			"no caller",
			exports.Pending{
				Module:  "testdata/a",
				Package: "example.com/a/lib",
				Name:    "Used",
			},
			"must name a package, a name, and a caller",
		),
	)
})

var _ = Describe("Pending", func() {
	Describe("String", func() {
		It("Should name the package and the caller", func() {
			Expect(pending("", "Used").String()).To(Equal(
				"example.com/a/lib.Used (caller " + caller + ")",
			))
		})

		It("Should name the receiver of a method", func() {
			Expect(pending("Square", "Side").String()).To(Equal(
				"example.com/a/lib.Square.Side (caller " + caller + ")",
			))
		})
	})
})

var _ = Describe("Finding", func() {
	Describe("String", func() {
		It("Should name the receiver of a method", func() {
			f := exports.Finding{
				Position: token.Position{Filename: "a.go", Line: 3},
				Kind:     "method",
				Receiver: "Box",
				Name:     "Read",
			}
			Expect(f.String()).To(Equal(
				"a.go:3: method Box.Read is exported but no other package uses it",
			))
		})

		It("Should say when only test code uses it", func() {
			f := exports.Finding{
				Position:  token.Position{Filename: "a.go", Line: 3},
				Kind:      "func",
				Name:      "Do",
				TestsOnly: true,
			}
			Expect(f.String()).To(Equal(
				"a.go:3: func Do is exported but only test code uses it",
			))
		})

		It("Should say when no other package uses it", func() {
			f := exports.Finding{
				Position: token.Position{Filename: "a.go", Line: 3},
				Kind:     "var",
				Name:     "X",
			}
			Expect(f.String()).To(Equal(
				"a.go:3: var X is exported but no other package uses it",
			))
		})
	})
})
