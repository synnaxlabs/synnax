// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package git_test

import (
	"context"
	"strings"
	"time"

	"github.com/go-git/go-git/v5/plumbing"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/git"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Reader", func() {
	Describe("Head", func() {
		It("Should return the last commit of a branch", func(ctx SpecContext) {
			first := commit(
				ctx, "main", git.Change{Files: map[string]string{"a.json": "1"}},
			)
			Expect(gorp.NewCreate[string, *git.Ref]().Entry(&git.Ref{
				Name: "refs/heads/stands/bf_03",
				Hash: first,
			}).Exec(ctx, db)).To(Succeed())
			second := commit(
				ctx, "main", git.Change{Files: map[string]string{"a.json": "2"}},
			)
			other := commit(
				ctx,
				"stands/bf_03",
				git.Change{Files: map[string]string{"a.json": "3"}},
			)
			Expect(tryHead(ctx, "main")).To(Equal(second))
			Expect(tryHead(ctx, "stands/bf_03")).To(Equal(other))
		})

		It("Should not find a branch with no commit", func(ctx SpecContext) {
			Expect(tryHead(ctx, "main")).Error().To(SatisfyAll(
				MatchError(query.ErrNotFound),
				MatchError(ContainSubstring(`no branch has the name "main"`)),
			))
		})
	})

	Describe("Retrieve", func() {
		It("Should return who made a commit, when, and why", func(ctx SpecContext) {
			first := commit(
				ctx, "main", git.Change{Files: map[string]string{"a.json": "1"}},
			)
			clock.Advance(time.Minute)
			second := commit(ctx, "main", git.Change{
				Message: "Raise the pressure limit",
				Files:   map[string]string{"a.json": "2"},
			})
			Expect(tryRetrieve(ctx, first)).To(HaveField("Parents", BeEmpty()))
			Expect(tryRetrieve(ctx, second)).To(Equal(git.Commit{
				Hash:    second,
				Parents: []git.Hash{first},
				Author:  ana,
				Message: "Raise the pressure limit",
				Time:    telem.NewTimeStamp(clock.Now()),
			}))
		})

		// The git binary made the hash of the commit that each entry makes.
		const stored = "e9758865e1daecbd45103271ed65b8c5e23c7f2f"

		DescribeTable("Should not find a hash that names no stored commit",
			func(ctx SpecContext, hash string) {
				Expect(commit(
					ctx, "main", git.Change{Files: map[string]string{"a.json": "1"}},
				)).To(Equal(stored))
				Expect(tryRetrieve(ctx, hash)).Error().
					To(MatchError(query.ErrNotFound))
				Expect(tryFiles(ctx, hash, "")).Error().
					To(MatchError(query.ErrNotFound))
			},
			Entry("of no object", "3b4fcf4924f0c1d2e3f405162738495a6b7c8d9e"),
			// The hash of a file with the content "1".
			Entry("of a file", "56a6051ca2b02b04ef92d5150c9ef600403cb1de"),
			Entry("cut short", stored[:7]),
			Entry("as long as SHA-256", stored+strings.Repeat("0", 24)),
			Entry("with no text", ""),
		)
	})

	Describe("Files", func() {
		var hash git.Hash

		BeforeEach(func(ctx SpecContext) {
			hash = commit(ctx, "main", git.Change{Files: map[string]string{
				"synnax.json":                          "format",
				"projects/stand_3/project.json":        "stand_3",
				"projects/stand_3/colors/colors.json":  "colors of stand_3",
				"projects/stand_30/project.json":       "stand_30",
				"projects/stand_3/arcs/interlock.arc":  "close_valve{}\n",
				"projects/stand_3/arcs/interlock.json": "",
			}})
		})

		It("Should return only the files of a folder", func(ctx SpecContext) {
			Expect(tryFiles(ctx, hash, "projects/stand_3")).
				To(Equal(map[string]string{
					"projects/stand_3/project.json":        "stand_3",
					"projects/stand_3/colors/colors.json":  "colors of stand_3",
					"projects/stand_3/arcs/interlock.arc":  "close_valve{}\n",
					"projects/stand_3/arcs/interlock.json": "",
				}))
		})

		It("Should return every file for the root", func(ctx SpecContext) {
			Expect(files(ctx, hash)).To(HaveLen(6))
		})

		DescribeTable("Should return no files when the commit has no such folder",
			func(ctx SpecContext, folder string) {
				Expect(tryFiles(ctx, hash, folder)).To(BeEmpty())
			},
			Entry("at all", "projects/stand_4"),
			Entry("below a missing folder", "stands/stand_3"),
			Entry("but a file", "projects/stand_3/project.json"),
		)

		DescribeTable("Should refuse a folder that Git cannot hold",
			func(ctx SpecContext, folder string) {
				Expect(tryFiles(ctx, hash, folder)).Error().To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring("folder")),
				))
			},
			Entry("with a slash at the end", "projects/stand_3/"),
			Entry("with a slash at the start", "/projects"),
			Entry("above the root", "../projects"),
		)

		// The files of a unit that seem gone are the records that a pull deletes.
		DescribeTable(
			"Should fail when an object of the commit is gone",
			func(ctx SpecContext, folder, gone string) {
				hash := commit(ctx, "main", git.Change{
					Files: map[string]string{"a/b.json": "1"},
				})
				Expect(gorp.NewDelete[git.Hash, *git.Object]().
					Where(gorp.MatchKeys[git.Hash, *git.Object](gone)).
					Exec(ctx, db)).To(Succeed())
				Expect(tryFiles(ctx, hash, folder)).Error().To(SatisfyAll(
					MatchError(plumbing.ErrObjectNotFound),
					MatchError(ContainSubstring(gone)),
				))
			},
			Entry(
				"a folder below the root",
				"",
				"c6efda976b4c04745bb648af99e6de3e8dacd777",
			),
			Entry("the folder itself", "a", "c6efda976b4c04745bb648af99e6de3e8dacd777"),
			Entry("a file", "a", "56a6051ca2b02b04ef92d5150c9ef600403cb1de"),
		)

		It("Should leave out links and submodules", func(ctx SpecContext) {
			Expect(files(ctx, storeLinks(ctx))).To(Equal(map[string]string{
				"b.json": "1", "run.sh": "echo 1\n",
			}))
		})

		It("Should refuse a commit with a path that leaves its folder", func(
			ctx SpecContext,
		) {
			file := store(ctx, plumbing.BlobObject, "1")
			hash := storeCommit(ctx, storeTree(ctx, [3]string{
				"40000", "..", storeTree(ctx, [3]string{
					"100644", "b.json", file,
				}),
			}), "Leave the folder")
			Expect(tryFiles(ctx, hash, "")).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(`".." is not a valid path`)),
			))
		})

		It("Should keep an old commit as it was", func(ctx SpecContext) {
			commit(ctx, "main", git.Change{
				Files:   map[string]string{"synnax.json": "new format"},
				Removed: []string{"projects/stand_3/project.json"},
			})
			Expect(files(ctx, hash)).To(SatisfyAll(
				HaveKeyWithValue("synnax.json", "format"),
				HaveKeyWithValue("projects/stand_3/project.json", "stand_3"),
			))
		})
	})

	Describe("ChildFiles", func() {
		childFiles := func(
			ctx context.Context, hash git.Hash, folder, name string,
		) (map[string]string, error) {
			return svc.NewReader(db).ChildFiles(ctx, hash, folder, name)
		}
		var hash git.Hash
		BeforeEach(func(ctx SpecContext) {
			hash = commit(ctx, "main", git.Change{Files: map[string]string{
				"projects/project.json":                "in the folder",
				"projects/stand_3/project.json":        "stand_3",
				"projects/stand_4/project.json":        "stand_4",
				"projects/stand_4/a.json":              "1",
				"projects/stand_5/a.json":              "1",
				"projects/stand_5/copies/project.json": "too deep",
				"projects/stand_6/project.json/a.json": "a folder",
			}})
		})

		It("Should return the file of each child folder that has one", func(
			ctx SpecContext,
		) {
			Expect(childFiles(ctx, hash, "projects", "project.json")).
				To(Equal(map[string]string{"stand_3": "stand_3", "stand_4": "stand_4"}))
		})

		It("Should read the child folders of the root", func(ctx SpecContext) {
			Expect(childFiles(ctx, hash, "", "project.json")).
				To(Equal(map[string]string{"projects": "in the folder"}))
		})

		It("Should leave out links and submodules", func(ctx SpecContext) {
			hash := storeCommit(ctx, storeTree(ctx, [3]string{
				"40000", "a", storeTree(ctx, [3]string{
					"120000", "b.json", store(ctx, plumbing.BlobObject, "c.json"),
				}),
			}), "Link a file")
			Expect(childFiles(ctx, hash, "", "b.json")).To(BeEmpty())
		})

		DescribeTable("Should return no files when the commit has no such folder",
			func(ctx SpecContext, folder string) {
				Expect(childFiles(ctx, hash, folder, "project.json")).To(BeEmpty())
			},
			Entry("at all", "stands"),
			Entry("but a file", "projects/project.json"),
		)

		It("Should not find a commit that is not stored", func(ctx SpecContext) {
			Expect(childFiles(
				ctx, "3b4fcf4924f0c1d2e3f405162738495a6b7c8d9e", "", "project.json",
			)).Error().To(MatchError(query.ErrNotFound))
		})

		It("Should refuse a folder that Git cannot hold", func(ctx SpecContext) {
			Expect(childFiles(ctx, hash, "../projects", "project.json")).Error().
				To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring("folder")),
				))
		})

		DescribeTable("Should fail when an object of the commit is gone",
			func(ctx SpecContext, folder, gone string) {
				hash := commit(ctx, "main", git.Change{
					Files: map[string]string{"a/b/c.json": "1"},
				})
				Expect(gorp.NewDelete[git.Hash, *git.Object]().
					Where(gorp.MatchKeys[git.Hash, *git.Object](gone)).
					Exec(ctx, db)).To(Succeed())
				Expect(childFiles(ctx, hash, folder, "c.json")).Error().To(SatisfyAll(
					MatchError(plumbing.ErrObjectNotFound),
					MatchError(ContainSubstring(gone)),
				))
			},
			Entry("the folder", "a", "ee3513261750e0d07781a8116487263764c76f3c"),
			Entry("a child folder", "a", "20830f927dc52ee094cfe18b0adf3a0dd787d65c"),
			Entry("a file", "a", "56a6051ca2b02b04ef92d5150c9ef600403cb1de"),
		)
	})
})
