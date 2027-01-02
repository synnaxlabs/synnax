// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package paths_test

import (
	"context"
	"os"
	"path/filepath"
	"runtime"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/oracle/paths"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Paths", func() {
	var repoRoot string

	BeforeEach(func(ctx SpecContext) {
		repoRoot = MustSucceed(paths.RepoRoot(ctx))
	})

	Describe("RepoRoot", func() {
		It("Should find repo root from current directory", func(ctx SpecContext) {
			root := MustSucceed(paths.RepoRoot(ctx))
			Expect(filepath.Join(root, "pnpm-workspace.yaml")).To(BeAnExistingFile())
			Expect(filepath.Join(root, "MODULE.bazel")).To(BeAnExistingFile())
		})

		It("Should find repo root from a subdirectory", func(ctx SpecContext) {
			// We're already in a subdirectory (oracle/paths)
			root := MustSucceed(paths.RepoRoot(ctx))
			Expect(root).ToNot(BeEmpty())
		})

		It("Should fall back to walking up for a .git entry", func(ctx SpecContext) {
			// An empty .git directory is not a valid repository, so `git rev-parse`
			// fails and RepoRoot falls back to the directory walk.
			dir := GinkgoT().TempDir()
			origWd := MustSucceed(os.Getwd())
			DeferCleanup(func() { Expect(os.Chdir(origWd)).To(Succeed()) })
			Expect(os.MkdirAll(filepath.Join(dir, ".git"), 0o755)).To(Succeed())
			nested := filepath.Join(dir, "a", "b")
			Expect(os.MkdirAll(nested, 0o755)).To(Succeed())
			Expect(os.Chdir(nested)).To(Succeed())
			root := MustSucceed(paths.RepoRoot(ctx))
			Expect(filepath.Join(root, ".git")).To(BeADirectory())
		})

		It("Should return the error of a canceled context", func(ctx SpecContext) {
			canceled, cancel := context.WithCancel(ctx)
			cancel()
			Expect(paths.RepoRoot(canceled)).Error().To(MatchError(context.Canceled))
		})

		It("Should error outside any git repository", func(ctx SpecContext) {
			dir := GinkgoT().TempDir()
			origWd := MustSucceed(os.Getwd())
			DeferCleanup(func() { Expect(os.Chdir(origWd)).To(Succeed()) })
			Expect(os.Chdir(dir)).To(Succeed())
			Expect(paths.RepoRoot(ctx)).Error().
				To(MatchError(ContainSubstring("no .git entry found")))
		})
	})

	Describe("Normalize", func() {
		It("Should normalize absolute paths to repo-relative", func() {
			absPath := filepath.Join(repoRoot, "oracle", "paths")
			rel := MustSucceed(paths.Normalize(absPath, repoRoot))
			Expect(rel).To(Equal("oracle/paths"))
		})

		It("Should handle already repo-relative paths", func() {
			rel := MustSucceed(paths.Normalize("oracle/paths", repoRoot))
			Expect(rel).To(Equal("oracle/paths"))
		})

		It("Should resolve cwd-relative paths that are not repo-relative", func() {
			// paths_test.go exists relative to the cwd (oracle/paths) but not
			// relative to the repo root, forcing the cwd-resolution branch.
			rel := MustSucceed(paths.Normalize("paths_test.go", repoRoot))
			Expect(rel).To(Equal("oracle/paths/paths_test.go"))
		})

		It("Should reject paths that escape the repository", func() {
			Expect(paths.Normalize("../../../etc/passwd", repoRoot)).
				Error().To(MatchError(ContainSubstring("escapes")))
		})

		It("Should reject empty paths", func() {
			Expect(paths.Normalize("", repoRoot)).
				Error().To(MatchError(ContainSubstring("path cannot be empty")))
		})
	})

	Describe("Resolve", func() {
		It("Should convert repo-relative to absolute", func() {
			abs := paths.Resolve("oracle/paths", repoRoot)
			Expect(abs).To(Equal(filepath.Join(repoRoot, "oracle", "paths")))
		})

		It("Should return absolute paths unchanged", func() {
			absPath := filepath.Join(repoRoot, "oracle", "paths")
			result := paths.Resolve(absPath, repoRoot)
			Expect(result).To(Equal(absPath))
		})
	})

	Describe("ReadFile and WriteFile", func() {
		var dir string
		BeforeEach(func() { dir = GinkgoT().TempDir() })

		It("Should write and read a repo-relative path", func() {
			Expect(paths.WriteFile("a.txt", dir, []byte("hi"), 0o644)).To(Succeed())
			Expect(paths.ReadFile("a.txt", dir)).To(Equal([]byte("hi")))
		})

		It("Should read an absolute path inside the root", func() {
			Expect(paths.WriteFile("a.txt", dir, []byte("hi"), 0o644)).To(Succeed())
			Expect(paths.ReadFile(filepath.Join(dir, "a.txt"), dir)).
				To(Equal([]byte("hi")))
		})

		It("Should read an absolute path through a symlink to the root", func() {
			if runtime.GOOS == "windows" {
				Skip("Windows needs a privilege to create a symlink")
			}
			link := filepath.Join(GinkgoT().TempDir(), "link")
			Expect(os.Symlink(dir, link)).To(Succeed())
			Expect(paths.WriteFile("a.txt", dir, []byte("hi"), 0o644)).To(Succeed())
			Expect(
				paths.WriteFile(filepath.Join(link, "b.txt"), dir, []byte("b"), 0o644),
			).
				To(Succeed())
			Expect(paths.ReadFile(filepath.Join(link, "a.txt"), dir)).
				To(Equal([]byte("hi")))
			Expect(paths.ReadFile("b.txt", dir)).To(Equal([]byte("b")))
		})

		It("Should reject a symlink inside the root that leads out of it", func() {
			if runtime.GOOS == "windows" {
				Skip("Windows needs a privilege to create a symlink")
			}
			outside := GinkgoT().TempDir()
			Expect(os.WriteFile(filepath.Join(outside, "a.txt"), nil, 0o644)).
				To(Succeed())
			Expect(os.Symlink(outside, filepath.Join(dir, "out"))).To(Succeed())
			Expect(paths.ReadFile("out/a.txt", dir)).Error().
				To(MatchError(ContainSubstring("escapes")))
			Expect(paths.WriteFile("out/a.txt", dir, nil, 0o644)).
				To(MatchError(ContainSubstring("escapes")))
		})

		DescribeTable("Should reject a path outside the root",
			func(path func() string) {
				Expect(paths.ReadFile(path(), dir)).Error().
					To(MatchError(ContainSubstring("escapes")))
				Expect(paths.WriteFile(path(), dir, nil, 0o644)).
					To(MatchError(ContainSubstring("escapes")))
			},
			Entry("relative", func() string { return "../a.txt" }),
			Entry("absolute", func() string {
				return filepath.Join(filepath.Dir(dir), "a.txt")
			}),
		)
	})

	Describe("ValidateOutput", func() {
		It("Should accept valid repo-relative paths", func() {
			Expect(paths.ValidateOutput("client/ts/src/user", repoRoot)).To(Succeed())
		})

		It("Should reject path traversal attempts", func() {
			Expect(paths.ValidateOutput("../../../etc/passwd", repoRoot)).Error().
				To(MatchError(ContainSubstring("path traversal")))
		})

		It("Should reject paths containing ..", func() {
			Expect(paths.ValidateOutput("client/../../../etc", repoRoot)).Error().
				To(MatchError(ContainSubstring("output path \"client/../../../etc\" contains path traversal")))
		})

		It("Should reject absolute paths", func() {
			Expect(paths.ValidateOutput("/etc/passwd", repoRoot)).Error().
				To(MatchError(ContainSubstring("repo-relative")))
		})

		It("Should reject empty paths", func() {
			Expect(paths.ValidateOutput("", repoRoot)).
				Error().To(MatchError(ContainSubstring("output path cannot be empty")))
		})

		It("Should reject backslash-prefixed paths", func() {
			Expect(paths.ValidateOutput(`\client\ts`, repoRoot)).Error().
				To(MatchError(ContainSubstring("must be repo-relative")))
		})
	})

	Describe("EnsureOracleExtension", func() {
		It("Should add .oracle extension if missing", func() {
			result := paths.EnsureOracleExtension("schema/core/label")
			Expect(result).To(Equal("schema/core/label.oracle"))
		})

		It("Should not duplicate .oracle extension", func() {
			result := paths.EnsureOracleExtension("schema/core/label.oracle")
			Expect(result).To(Equal("schema/core/label.oracle"))
		})
	})

	Describe("DeriveNamespace", func() {
		It("Should extract namespace from file path", func() {
			ns := paths.DeriveNamespace("schema/core/label.oracle")
			Expect(ns).To(Equal("label"))
		})

		It("Should handle nested paths", func() {
			ns := paths.DeriveNamespace("schema/core/nested/user.oracle")
			Expect(ns).To(Equal("user"))
		})

		It("Should handle paths without .oracle extension", func() {
			ns := paths.DeriveNamespace("schema/core/label")
			Expect(ns).To(Equal("label"))
		})

		It("Should derive a version file's resource as its namespace", func() {
			ns := paths.DeriveNamespace("schemas/x/versions/telem/v0.oracle")
			Expect(ns).To(Equal("telem"))
			Expect(paths.DeriveNamespace("schemas/x/versions/telem/v12")).
				To(Equal("telem"))
		})
	})

	Describe("Version", func() {
		It("Should parse a version name", func() {
			Expect(MustBeOK(paths.Version("v0"))).To(Equal(0))
			Expect(MustBeOK(paths.Version("v12"))).To(Equal(12))
		})

		DescribeTable("Should reject a name that is not a version", func(name string) {
			_, ok := paths.Version(name)
			Expect(ok).To(BeFalse())
		},
			Entry("a leading zero", "v03"),
			Entry("no number", "v"),
			Entry("another prefix", "x1"),
			Entry("an uppercase prefix", "V1"),
			Entry("a suffix", "v1a"),
			Entry("a number that overflows", "v99999999999999999999"),
		)
	})

	Describe("VersionFile", func() {
		It("Should recognize version file paths", func() {
			resource, version, ok := paths.VersionFile(
				"schemas/synnax/versions/channel/v3.oracle",
			)
			Expect(ok).To(BeTrue())
			Expect(resource).To(Equal("channel"))
			Expect(version).To(Equal(3))
		})

		It("Should reject non-version paths", func() {
			_, _, ok := paths.VersionFile("schemas/synnax/channel.oracle")
			Expect(ok).To(BeFalse())
			_, _, ok = paths.VersionFile("schemas/synnax/channel/v3.oracle")
			Expect(ok).To(BeFalse())
			_, _, ok = paths.VersionFile("schemas/synnax/versions/channel/v03.oracle")
			Expect(ok).To(BeFalse())
		})
	})

	Describe("VersionsDir", func() {
		It("Should return the chain directory for a live resource schema", func() {
			dir := MustBeOK(paths.VersionsDir("schemas/synnax/channel.oracle"))
			Expect(dir).To(Equal("schemas/synnax/versions/channel"))
		})

		DescribeTable("Should report false for non-live paths",
			func(path string) {
				_, ok := paths.VersionsDir(path)
				Expect(ok).To(BeFalse())
			},
			Entry("version file", "schemas/synnax/versions/channel/v0.oracle"),
			Entry("too shallow", "schemas/channel.oracle"),
			Entry("nested path", "schemas/synnax/nested/channel.oracle"),
			Entry("outside schemas", "client/ts/channel.oracle"),
		)
	})

	Describe("Integration", func() {
		It("Should work correctly from different working directories", func(
			ctx SpecContext,
		) {
			originalWd := MustSucceed(os.Getwd())
			defer func() { Expect(os.Chdir(originalWd)).To(Succeed()) }()

			root1 := MustSucceed(paths.RepoRoot(ctx))

			Expect(os.Chdir(filepath.Join(repoRoot, "oracle"))).To(Succeed())

			root2 := MustSucceed(paths.RepoRoot(ctx))

			Expect(root1).To(Equal(root2))
		})
	})
})
