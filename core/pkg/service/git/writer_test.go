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
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/git"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
	"golang.org/x/sync/errgroup"
)

var _ = Describe("Writer", func() {
	Describe("Commit", func() {
		// The git binary made the two hashes from the same files, authors, and times.
		// The names of stand_3 are in the order that Git sorts them, not in byte order.
		It("Should write the commits that Git writes", func(ctx SpecContext) {
			Expect(commit(ctx, "main", git.Change{
				Message: "Add stand_3",
				Files: map[string]string{
					"synnax.json":                         "{\n  \"format\": 1\n}\n",
					"projects/stand_3/project.json":       "{\n  \"name\": \"stand_3\"\n}\n",
					"projects/stand_3/colors/colors.json": "{\n  \"colors\": []\n}\n",
					"projects/stand_3-b/project.json":     "{}\n",
					"projects/stand_3.json":               "{}\n",
				},
			})).To(Equal("2175161a62710248f09740f07840553b47c89acf"))
			clock.Advance(time.Minute)
			Expect(commit(ctx, "main", git.Change{
				Message: "Rename stand_3",
				Files: map[string]string{
					"projects/stand_3/project.json": "{\n  \"name\": \"Stand 3\"\n}\n",
				},
				Removed: []string{"projects/stand_3/colors/colors.json"},
			})).To(Equal("5a7342cd1f1016963563db8f61e401276008678b"))
		})

		It(
			"Should keep each file that the change does not name",
			func(ctx SpecContext) {
				commit(ctx, "main", git.Change{Files: map[string]string{
					"projects/stand_3/project.json": "stand_3",
					"projects/stand_4/project.json": "stand_4",
					"synnax.json":                   "format",
				}})
				Expect(files(ctx, commit(ctx, "main", git.Change{
					Files: map[string]string{
						"projects/stand_3/arcs/interlock.arc": "close_valve{}",
					},
					Removed: []string{
						"projects/stand_4/project.json",
						"missing/file.json",
					},
				}))).To(Equal(map[string]string{
					"projects/stand_3/project.json":       "stand_3",
					"projects/stand_3/arcs/interlock.arc": "close_valve{}",
					"synnax.json":                         "format",
				}))
			},
		)

		// The git binary made the hash of the second commit.
		It("Should keep links, submodules, and executable files", func(
			ctx SpecContext,
		) {
			Expect(storeLinks(ctx)).
				To(Equal("d0288c0fa0c05678553572cc9cce7aa0ab7c9168"))
			Expect(commit(ctx, "main", git.Change{Files: map[string]string{
				"b.json": "2", "run.sh": "echo 2\n",
			}})).To(Equal("ce99cbb0f1734653b35657977a8c3d6150db34d3"))
		})

		// The git binary made the two hashes.
		It("Should commit the removal of the last file", func(ctx SpecContext) {
			c := git.Change{Files: map[string]string{"a": "1"}}
			Expect(commit(ctx, "main", c)).
				To(Equal("cbb904c2d69b95ce93d8058673284bd7a92548a9"))
			hash := commit(ctx, "main", git.Change{Removed: []string{"a"}})
			Expect(hash).To(Equal("43ad53101d2a30ac18327b1c9dea9c4146dd1a6d"))
			Expect(files(ctx, hash)).To(BeEmpty())
			Expect(files(ctx, commit(ctx, "main", c))).To(Equal(c.Files))
		})

		It("Should keep every change when people commit at once", func(
			ctx SpecContext,
		) {
			commit(
				ctx,
				"main",
				git.Change{Files: map[string]string{"synnax.json": "{}"}},
			)
			want := map[string]string{"synnax.json": "{}"}
			var g errgroup.Group
			for i := range 10 {
				p := fmt.Sprintf("projects/stand_%d/project.json", i)
				want[p] = "{}"
				g.Go(func() error {
					_, err := tryCommit(
						ctx, "main", git.Change{Files: map[string]string{p: "{}"}},
					)
					return err
				})
			}
			Expect(g.Wait()).To(Succeed())
			hash := MustSucceed(tryHead(ctx, "main"))
			Expect(files(ctx, hash)).To(Equal(want))
			commits := 1
			for c := MustSucceed(tryRetrieve(ctx, hash)); len(c.Parents) > 0; commits++ {
				Expect(c.Parents).To(HaveLen(1))
				c = MustSucceed(tryRetrieve(ctx, c.Parents[0]))
			}
			Expect(commits).To(Equal(11))
		})

		It("Should return the head when no file changes", func(ctx SpecContext) {
			c := git.Change{
				Files: map[string]string{"projects/stand_3/project.json": "{}"},
			}
			hash := commit(ctx, "main", c)
			clock.Advance(time.Minute)
			Expect(commit(ctx, "main", c)).To(Equal(hash))
			Expect(
				commit(ctx, "main", git.Change{Removed: []string{"a"}}),
			).To(Equal(hash))
		})

		It("Should keep nothing when its transaction fails", func(ctx SpecContext) {
			failed := errors.New("the apply failed")
			var hash git.Hash
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				w := svc.NewWriter(tx)
				hash = MustSucceed(w.Commit(ctx, "main", git.Change{
					Author:  ana,
					Message: "Add the format",
					Files:   map[string]string{"synnax.json": "{}"},
				}))
				Expect(w.Head(ctx, "main")).To(Equal(hash))
				return failed
			})).To(MatchError(failed))
			Expect(tryHead(ctx, "main")).Error().To(MatchError(query.ErrNotFound))
			Expect(tryRetrieve(ctx, hash)).Error().To(MatchError(query.ErrNotFound))
		})

		It("Should refuse a missing branch when another exists", func(
			ctx SpecContext,
		) {
			c := git.Change{Files: map[string]string{"synnax.json": "{}"}}
			commit(ctx, "main", c)
			Expect(tryCommit(ctx, "stand_3", c)).Error().To(SatisfyAll(
				MatchError(query.ErrNotFound),
				MatchError(ContainSubstring(`no branch has the name "stand_3"`)),
			))
		})

		It("Should write a path that is also to remove", func(ctx SpecContext) {
			c := git.Change{
				Files:   map[string]string{"synnax.json": "{}"},
				Removed: []string{"synnax.json"},
			}
			Expect(files(ctx, commit(ctx, "main", c))).To(Equal(c.Files))
		})

		It("Should read back a file of the largest size", func(ctx SpecContext) {
			c := git.Change{
				Files: map[string]string{"a": strings.Repeat("a", 10_000_000)},
			}
			Expect(files(ctx, commit(ctx, "main", c))).To(Equal(c.Files))
		})

		DescribeTable("Should refuse what is too large to read back",
			func(ctx SpecContext, message, file, text string) {
				Expect(tryCommit(ctx, "main", git.Change{
					Message: message,
					Files:   map[string]string{"a": file},
				})).Error().To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(text)),
				))
			},
			Entry("in a file", "Add a file", strings.Repeat("a", 10_000_001),
				`cannot store "a": 10000001 bytes is over the limit of 10 MB`),
			Entry("in a message", strings.Repeat("a", 10_000_001), "1",
				"is over the limit of 10 MB"),
		)

		DescribeTable("Should turn a file into a folder, and back",
			func(ctx SpecContext, before, after []string) {
				change := func(write, remove []string) git.Change {
					c := git.Change{Files: map[string]string{}, Removed: remove}
					for _, p := range write {
						c.Files[p] = p
					}
					return c
				}
				commit(ctx, "main", change(before, nil))
				hash := commit(ctx, "main", change(after, before))
				Expect(slices.Collect(maps.Keys(files(ctx, hash)))).
					To(ConsistOf(after))
			},
			Entry("to a folder", []string{"a/b"}, []string{"a/b/c"}),
			Entry("to a file", []string{"a/b/c", "a/b/d/e"}, []string{"a/b"}),
		)

		DescribeTable("Should refuse a file and a folder at one path",
			func(ctx SpecContext, before, after map[string]string) {
				commit(ctx, "main", git.Change{Files: before})
				Expect(tryCommit(ctx, "main", git.Change{Files: after})).Error().
					To(SatisfyAll(
						MatchError(validate.ErrValidation),
						MatchError(ContainSubstring(
							`"a/b" cannot be both a file and a folder`,
						)),
					))
			},
			Entry("when the file exists",
				map[string]string{"a/b": ""}, map[string]string{"a/b/c": ""}),
			Entry("when the folder exists",
				map[string]string{"a/b/c": ""}, map[string]string{"a/b": ""}),
			Entry("when the change names both",
				map[string]string{"d": ""}, map[string]string{"a/b": "", "a/b/c": ""}),
		)

		It("Should drop the separators of Git from an author", func(ctx SpecContext) {
			hash := commit(ctx, "main", git.Change{
				Author: git.Author{
					Name:  "Ana <Ruiz> \nparent 0000",
					Email: "ana@example.com>\n",
				},
				Files: map[string]string{"synnax.json": "{}"},
			})
			Expect(tryRetrieve(ctx, hash)).To(SatisfyAll(
				HaveField("Author", git.Author{
					Name: "Ana Ruiz parent 0000", Email: "ana@example.com",
				}),
				HaveField("Parents", BeEmpty()),
			))
		})

		DescribeTable("Should refuse a change that Git cannot hold",
			func(ctx SpecContext, branch string, c git.Change, message string) {
				Expect(tryCommit(ctx, branch, c)).Error().To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(message)),
				))
			},
			Entry("on a branch with a bad name", "stand 3",
				git.Change{Files: map[string]string{"a": ""}}, "branch"),
			Entry("on a branch with no name", "",
				git.Change{Files: map[string]string{"a": ""}}, "branch"),
			Entry("with an author of separators alone", "main",
				git.Change{
					Author: git.Author{Name: "<>"},
					Files:  map[string]string{"a": ""},
				}, "author.name"),
			Entry(
				"with a blank message",
				"main",
				git.Change{
					Message: " \n",
					Files:   map[string]string{"a": ""},
				},
				"message",
			),
			Entry("with no file in the first commit", "main",
				git.Change{Removed: []string{"a"}}, "needs a file"),
			Entry("with no path", "main",
				git.Change{Files: map[string]string{"": ""}}, "files"),
			Entry("with the root as a file", "main",
				git.Change{Files: map[string]string{".": ""}}, "files"),
			Entry("above the root", "main",
				git.Change{Files: map[string]string{"../a": ""}}, "files"),
			Entry("with an absolute path", "main",
				git.Change{Files: map[string]string{"/a": ""}}, "files"),
			Entry(
				"in a .git folder",
				"main",
				git.Change{
					Files: map[string]string{"projects/.Git/config": ""},
				},
				"files",
			),
			Entry("with a zero byte", "main",
				git.Change{Files: map[string]string{"a\x00b": ""}}, "files"),
			Entry("with a bad path to remove", "main",
				git.Change{
					Files: map[string]string{"a": ""}, Removed: []string{"../a"},
				}, "removed"),
		)
	})
})
