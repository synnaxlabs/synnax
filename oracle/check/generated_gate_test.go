// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package check_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/oracle/check"
	"github.com/synnaxlabs/oracle/format"
	"github.com/synnaxlabs/oracle/pipeline"
	"github.com/synnaxlabs/oracle/plugin"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/testutil"
)

type erroringFormatter struct{}

func (erroringFormatter) Format(_ context.Context, _ []byte, _ string) ([]byte, error) {
	return nil, errors.New("synthetic formatter failure")
}

var _ = Describe("GeneratedGate", func() {
	var (
		repoRoot   string
		formatters *format.Registry
	)

	BeforeEach(func(ctx SpecContext) {
		repoRoot = MustSucceed(os.MkdirTemp("", "gen"))
		DeferCleanup(func() { Expect(os.RemoveAll(repoRoot)).To(Succeed()) })
		Expect(exec.CommandContext(ctx, "git", "init", "-q", repoRoot).Run()).
			To(Succeed())
		formatters = format.NewRegistry()
	})

	resultWith := func(files []plugin.File) *pipeline.Result {
		return &pipeline.Result{
			Outputs: map[string][]plugin.File{"stub": files},
		}
	}

	It("passes when on-disk content matches generated output", func(ctx SpecContext) {
		Expect(os.MkdirAll(filepath.Join(repoRoot, "out"), 0o755)).To(Succeed())
		Expect(
			os.WriteFile(
				filepath.Join(repoRoot, "out", "x.gen.go"),
				[]byte("hi"),
				0o644,
			),
		).To(Succeed())
		gate := check.NewGeneratedGate(formatters, 1)
		report := gate.Run(ctx, resultWith([]plugin.File{
			{Path: "out/x.gen.go", Content: []byte("hi")},
		}), check.Env{RepoRoot: repoRoot})
		Expect(report.Status).To(Equal(check.StatusPass))
	})

	It("flags missing files", func(ctx SpecContext) {
		gate := check.NewGeneratedGate(formatters, 1)
		report := gate.Run(ctx, resultWith([]plugin.File{
			{Path: "out/missing.gen.go", Content: []byte("hi")},
		}), check.Env{RepoRoot: repoRoot})
		Expect(report.Status).To(Equal(check.StatusFail))
		Expect(report.Findings[0].Message).To(ContainSubstring("missing on disk"))
	})

	It(
		"flags content mismatch and includes diff when requested",
		func(ctx SpecContext) {
			Expect(os.MkdirAll(filepath.Join(repoRoot, "out"), 0o755)).To(Succeed())
			Expect(
				os.WriteFile(
					filepath.Join(repoRoot, "out", "x.gen.go"),
					[]byte("old"),
					0o644,
				),
			).To(Succeed())
			gate := check.NewGeneratedGate(formatters, 1)
			report := gate.Run(ctx, resultWith([]plugin.File{
				{Path: "out/x.gen.go", Content: []byte("new")},
			}), check.Env{RepoRoot: repoRoot, IncludeDiffs: true})
			Expect(report.Status).To(Equal(check.StatusFail))
			Expect(report.Findings[0].Message).To(ContainSubstring("does not match"))
			Expect(report.Findings[0].Diff).To(ContainSubstring("-old"))
			Expect(report.Findings[0].Diff).To(ContainSubstring("+new"))
		},
	)

	It("defaults the worker count when non-positive", func(ctx SpecContext) {
		Expect(os.MkdirAll(filepath.Join(repoRoot, "out"), 0o755)).To(Succeed())
		Expect(
			os.WriteFile(
				filepath.Join(repoRoot, "out", "x.gen.go"),
				[]byte("hi"),
				0o644,
			),
		).To(Succeed())
		gate := check.NewGeneratedGate(formatters, 0)
		report := gate.Run(ctx, resultWith([]plugin.File{
			{Path: "out/x.gen.go", Content: []byte("hi")},
		}), check.Env{RepoRoot: repoRoot})
		Expect(report.Status).To(Equal(check.StatusPass))
	})

	It("aborts on a canceled context", func(ctx SpecContext) {
		canceled, cancel := context.WithCancel(ctx)
		cancel()
		gate := check.NewGeneratedGate(formatters, 1)
		report := gate.Run(canceled, resultWith([]plugin.File{
			{Path: "out/x.gen.go", Content: []byte("hi")},
		}), check.Env{RepoRoot: repoRoot})
		Expect(report.Status).To(Equal(check.StatusFail))
		Expect(report.Findings[0].Message).
			To(ContainSubstring("generated gate aborted"))
	})

	It("reports a read failure that is not a missing file", func(ctx SpecContext) {
		Expect(os.MkdirAll(
			filepath.Join(repoRoot, "out", "x.gen.go"), 0o755,
		)).To(Succeed())
		gate := check.NewGeneratedGate(formatters, 1)
		report := gate.Run(ctx, resultWith([]plugin.File{
			{Path: "out/x.gen.go", Content: []byte("hi")},
		}), check.Env{RepoRoot: repoRoot})
		Expect(report.Status).To(Equal(check.StatusFail))
		Expect(report.Findings[0].Message).
			To(ContainSubstring("read existing file"))
	})

	It(
		"captures per-file formatter failures without aborting the gate",
		func(ctx SpecContext) {
			Expect(os.MkdirAll(filepath.Join(repoRoot, "out"), 0o755)).To(Succeed())
			Expect(
				os.WriteFile(
					filepath.Join(repoRoot, "out", "ok.gen.go"),
					[]byte("hi"),
					0o644,
				),
			).To(Succeed())
			formatters.Register(".bad", &erroringFormatter{})
			gate := check.NewGeneratedGate(formatters, 1)
			report := gate.Run(ctx, resultWith([]plugin.File{
				{Path: "out/ok.gen.go", Content: []byte("hi")},
				{Path: "out/x.bad", Content: []byte("hi")},
			}), check.Env{RepoRoot: repoRoot})
			Expect(report.Status).To(Equal(check.StatusFail))
			Expect(report.Findings).To(HaveLen(1))
			Expect(report.Findings[0].Message).To(ContainSubstring("formatter failed"))
		},
	)

	Describe("Orphans", func() {
		write := func(rel, content string) {
			GinkgoHelper()
			full := filepath.Join(repoRoot, rel)
			Expect(os.MkdirAll(filepath.Dir(full), 0o755)).To(Succeed())
			Expect(os.WriteFile(full, []byte(content), 0o644)).To(Succeed())
		}
		const goHeader = "// Copyright\n\n// Code generated by oracle. DO NOT EDIT.\n"

		It(
			"Should flag a generated file that no schema generates",
			func(ctx SpecContext) {
				write("out/gone.gen.go", goHeader)
				write("out/gone.gen.ts", "// Code generated by Oracle. DO NOT EDIT.\n")
				report := check.NewGeneratedGate(formatters, 1).
					Run(ctx, resultWith(nil), check.Env{RepoRoot: repoRoot})
				Expect(report.Status).To(Equal(check.StatusFail))
				Expect(report.Findings).To(ConsistOf(
					HaveField("Path", filepath.Join("out", "gone.gen.go")),
					HaveField("Path", filepath.Join("out", "gone.gen.ts")),
				))
				Expect(report.Findings[0].Message).
					To(ContainSubstring("no schema that generates it"))
			},
		)

		It("Should pass a generated file in a testdata folder", func(ctx SpecContext) {
			write("testdata/a/out.golden", goHeader)
			write("out/testdata/a/out.golden", goHeader)
			write("out/old_testdata/gone.gen.go", goHeader)
			report := check.NewGeneratedGate(formatters, 1).
				Run(ctx, resultWith(nil), check.Env{RepoRoot: repoRoot})
			Expect(report.Findings).To(ConsistOf(
				HaveField("Path", filepath.Join("out", "old_testdata", "gone.gen.go")),
			))
		})

		It("Should find a header below a line longer than the read buffer", func(
			ctx SpecContext,
		) {
			write("out/long.gen.go", strings.Repeat("x", 1<<16)+"\n"+goHeader)
			report := check.NewGeneratedGate(formatters, 1).
				Run(ctx, resultWith(nil), check.Env{RepoRoot: repoRoot})
			Expect(report.Findings).To(ConsistOf(
				HaveField("Path", filepath.Join("out", "long.gen.go")),
			))
		})

		DescribeTable("Should report a root it cannot list", func(
			ctx SpecContext,
			root func() string,
			message string,
		) {
			report := check.NewGeneratedGate(formatters, 1).
				Run(ctx, resultWith(nil), check.Env{RepoRoot: root()})
			Expect(report.Status).To(Equal(check.StatusFail))
			Expect(report.Findings).To(ConsistOf(
				HaveField("Message", ContainSubstring(message)),
			))
		},
			Entry(
				"a root that does not exist",
				func() string { return filepath.Join(repoRoot, "missing") },
				"open repository root",
			),
			Entry(
				"a root that is not a git repository",
				func() string { return GinkgoT().TempDir() },
				"list repository files",
			),
		)

		It("Should report a tracked file under a path that is now a file", func(
			ctx SpecContext,
		) {
			if runtime.GOOS == "windows" {
				Skip("Windows reports a missing path under a file as not found")
			}
			write("out/gone.gen.go", goHeader)
			Expect(exec.CommandContext(
				ctx, "git", "-C", repoRoot, "add", "out/gone.gen.go",
			).Run()).To(Succeed())
			Expect(os.RemoveAll(filepath.Join(repoRoot, "out"))).To(Succeed())
			write("out", "not a directory\n")
			report := check.NewGeneratedGate(formatters, 1).
				Run(ctx, resultWith(nil), check.Env{RepoRoot: repoRoot})
			Expect(report.Findings).To(ConsistOf(
				HaveField("Message", ContainSubstring("stat out/gone.gen.go")),
			))
		})

		It("Should read only the first lines of a file for its header", func(
			ctx SpecContext,
		) {
			write("out/late.gen.go", strings.Repeat("// line\n", 20)+goHeader)
			report := check.NewGeneratedGate(formatters, 1).
				Run(ctx, resultWith(nil), check.Env{RepoRoot: repoRoot})
			Expect(report.Findings).To(BeEmpty())
		})

		It("Should skip a tracked file that is gone from disk", func(ctx SpecContext) {
			write("out/gone.gen.go", goHeader)
			Expect(exec.CommandContext(
				ctx, "git", "-C", repoRoot, "add", "out/gone.gen.go",
			).Run()).To(Succeed())
			Expect(
				os.Remove(filepath.Join(repoRoot, "out", "gone.gen.go")),
			).To(Succeed())
			report := check.NewGeneratedGate(formatters, 1).
				Run(ctx, resultWith(nil), check.Env{RepoRoot: repoRoot})
			Expect(report.Findings).To(BeEmpty())
		})

		It("Should report a file that it cannot read", func(ctx SpecContext) {
			if runtime.GOOS == "windows" || os.Geteuid() == 0 {
				Skip("this user reads a file with no permissions")
			}
			write("out/locked.gen.go", goHeader)
			locked := filepath.Join(repoRoot, "out", "locked.gen.go")
			Expect(os.Chmod(locked, 0)).To(Succeed())
			DeferCleanup(func() { Expect(os.Chmod(locked, 0o644)).To(Succeed()) })
			report := check.NewGeneratedGate(formatters, 1).
				Run(ctx, resultWith(nil), check.Env{RepoRoot: repoRoot})
			Expect(report.Findings).To(ConsistOf(
				HaveField("Message", ContainSubstring("open out/locked.gen.go")),
			))
		})

		It("Should skip a symlink that leads out of the repository", func(
			ctx SpecContext,
		) {
			outside := filepath.Join(GinkgoT().TempDir(), "outside.gen.go")
			Expect(os.WriteFile(outside, []byte(goHeader), 0o644)).To(Succeed())
			Expect(os.MkdirAll(filepath.Join(repoRoot, "out"), 0o755)).To(Succeed())
			Expect(os.Symlink(outside, filepath.Join(repoRoot, "out", "link.gen.go"))).
				To(Succeed())
			report := check.NewGeneratedGate(formatters, 1).
				Run(ctx, resultWith(nil), check.Env{RepoRoot: repoRoot})
			Expect(report.Findings).To(BeEmpty())
		})

		It("Should pass a hand-written file and the outputs of a schema", func(
			ctx SpecContext,
		) {
			write("out/x.gen.go", goHeader)
			write("out/x.proto", goHeader)
			write("out/x.pb.go", goHeader)
			write("out/hand.go", "package out\n")
			write(".gitignore", "ignored/\n")
			Expect(os.MkdirAll(filepath.Join(repoRoot, "vendor", "sub"), 0o755)).
				To(Succeed())
			Expect(exec.CommandContext(
				ctx, "git", "-C", repoRoot, "update-index", "--add", "--cacheinfo",
				"160000,1234567890123456789012345678901234567890,vendor/sub",
			).Run()).To(Succeed())
			write(
				"ignored/worktree/y.gen.ts",
				"// Code generated by Oracle. DO NOT EDIT.\n",
			)
			report := check.NewGeneratedGate(formatters, 1).
				Run(ctx, resultWith([]plugin.File{
					{Path: "out/x.gen.go", Content: []byte(goHeader)},
					{Path: "out/x.proto", Content: []byte(goHeader)},
				}), check.Env{RepoRoot: repoRoot})
			Expect(report.Findings).To(BeEmpty())
			Expect(report.Status).To(Equal(check.StatusPass))
		})
	})
})
