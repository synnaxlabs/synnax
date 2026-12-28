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
	"maps"
	"slices"
	"strings"

	"github.com/go-git/go-git/v5/plumbing"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/git"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
)

// content is the text of each file of a commit, by its path.
type content = map[string]string

// storeFolder puts files in the repository and returns the hash of their folder.
func storeFolder(ctx context.Context, files content) git.Hash {
	GinkgoHelper()
	entries := make(map[string][3]string)
	folders := make(map[string]content)
	for p, text := range files {
		if name, rest, below := strings.Cut(p, "/"); below {
			if folders[name] == nil {
				folders[name] = make(content)
			}
			folders[name][rest] = text
		} else {
			hash := store(ctx, plumbing.BlobObject, text)
			entries[name] = [3]string{"100644", name, hash}
		}
	}
	for name, below := range folders {
		entries[name] = [3]string{"40000", name, storeFolder(ctx, below)}
	}
	sorted := make([][3]string, 0, len(entries))
	for _, name := range slices.Sorted(maps.Keys(entries)) {
		sorted = append(sorted, entries[name])
	}
	return storeTree(ctx, sorted...)
}

// storeMerge puts a commit of files with parents in the repository, on no branch.
func storeMerge(ctx context.Context, files content, parents ...git.Hash) git.Hash {
	GinkgoHelper()
	var b strings.Builder
	b.WriteString("tree " + storeFolder(ctx, files) + "\n")
	for _, p := range parents {
		b.WriteString("parent " + p + "\n")
	}
	const who = " Ana Ruiz <ana@example.com> 1767225600 +0000\n"
	b.WriteString("author" + who + "committer" + who + "\nChange the stand")
	return store(ctx, plumbing.CommitObject, b.String())
}

var _ = Describe("Behind", func() {
	behind := func(
		ctx context.Context,
		head git.Hash,
		folders ...git.Folder,
	) ([]git.Distance, error) {
		return svc.NewReader(db).Behind(ctx, head, folders...)
	}
	// stand returns the files of the project bf_03, one for each of values.
	stand := func(values ...string) content {
		files := content{"channels/channels.json": "[]"}
		for i, v := range values {
			files["projects/bf_03/"+string(rune('a'+i))+".json"] = v
		}
		return files
	}
	type commitFunc = func(files content, parents ...git.Hash) git.Hash
	current := git.Distance{Exists: true, Held: true}
	by := func(changes int) git.Distance {
		return git.Distance{Exists: true, Held: true, Changes: changes}
	}

	DescribeTable("Should count the changes since the branch held the files",
		func(
			ctx SpecContext,
			expected git.Distance,
			build func(commit commitFunc) (head, held git.Hash),
		) {
			head, held := build(func(files content, parents ...git.Hash) git.Hash {
				return storeMerge(ctx, files, parents...)
			})
			Expect(behind(ctx, head, git.Folder{
				Commit: held, Path: "projects/bf_03",
			})).To(Equal([]git.Distance{expected}))
		},
		Entry("the head itself", current,
			func(commit commitFunc) (git.Hash, git.Hash) {
				a := commit(stand("1"))
				return a, a
			},
		),
		Entry("two commits", by(2), func(commit commitFunc) (git.Hash, git.Hash) {
			a := commit(stand("1"))
			return commit(stand("3"), commit(stand("2"), a)), a
		}),
		Entry("a commit of another folder", current,
			func(commit commitFunc) (git.Hash, git.Hash) {
				a := commit(stand("1"))
				other := stand("1")
				other["projects/bf_04/a.json"] = "1"
				return commit(other, a), a
			},
		),
		Entry("a commit of another folder between two others", by(2),
			func(commit commitFunc) (git.Hash, git.Hash) {
				a := commit(stand("1"))
				other := stand("2")
				other["projects/bf_04/a.json"] = "1"
				return commit(stand("3"), commit(other, commit(stand("2"), a))), a
			},
		),
		Entry("a change taken back", current,
			func(commit commitFunc) (git.Hash, git.Hash) {
				a := commit(stand("1"))
				return commit(stand("1"), commit(stand("2"), a)), a
			},
		),
		Entry("a change after one taken back", by(1),
			func(commit commitFunc) (git.Hash, git.Hash) {
				a := commit(stand("1"))
				back := commit(stand("1"), commit(stand("2"), a))
				return commit(stand("3"), back), a
			},
		),
		Entry("a merge of three commits", by(1),
			func(commit commitFunc) (git.Hash, git.Hash) {
				a := commit(stand("1"))
				tip := commit(stand("4"), commit(stand("3"), commit(stand("2"), a)))
				return commit(stand("4"), a, tip), a
			},
		),
		Entry("a change after the merge of the applied branch", by(1),
			func(commit commitFunc) (git.Hash, git.Hash) {
				a := commit(stand("1"))
				tip := commit(stand("2"), a)
				return commit(stand("3"), commit(stand("2"), a, tip)), tip
			},
		),
		Entry("a change after the squash of the applied branch", by(1),
			func(commit commitFunc) (git.Hash, git.Hash) {
				a := commit(stand("1"))
				tip := commit(stand("3"), commit(stand("2"), a))
				return commit(stand("4"), commit(stand("3"), a)), tip
			},
		),
		Entry("a merge of the applied branch with other changes", by(2),
			func(commit commitFunc) (git.Hash, git.Hash) {
				a := commit(stand("1", "1"))
				tip := commit(stand("2", "1"), a)
				other := commit(stand("1", "2"), a)
				return commit(stand("2", "2"), other, tip), tip
			},
		),
		Entry("a merge that drops the applied change", by(1),
			func(commit commitFunc) (git.Hash, git.Hash) {
				a := commit(stand("1"))
				tip := commit(stand("2"), a)
				return commit(stand("1"), a, tip), tip
			},
		),
		Entry("a merge of a history with no common commit", by(1),
			func(commit commitFunc) (git.Hash, git.Hash) {
				tip := commit(stand("2"))
				return commit(stand("3"), commit(stand("1")), tip), tip
			},
		),
		Entry("a forced push with the same files", current,
			func(commit commitFunc) (git.Hash, git.Hash) {
				a := commit(stand("1"))
				return commit(stand("2"), commit(stand("9"))), commit(stand("2"), a)
			},
		),
		Entry("a forced push with other files", git.Distance{Exists: true},
			func(commit commitFunc) (git.Hash, git.Hash) {
				a := commit(stand("1"))
				return commit(stand("3"), a), commit(stand("2"), a)
			},
		),
		Entry("a commit that the repository does not hold", git.Distance{Exists: true},
			func(commit commitFunc) (git.Hash, git.Hash) {
				return commit(stand("1")), "2175161a62710248f09740f07840553b47c89acf"
			},
		),
		Entry("a commit without the folder", git.Distance{Exists: true},
			func(commit commitFunc) (git.Hash, git.Hash) {
				a := commit(stand())
				return commit(stand("1"), a), a
			},
		),
		Entry("a folder that is gone", git.Distance{Held: true, Changes: 2},
			func(commit commitFunc) (git.Hash, git.Hash) {
				a := commit(stand("1"))
				return commit(content{
					"channels/channels.json": "[]",
					"projects/bf_3/a.json":   "1",
				}, commit(stand("2"), a)), a
			},
		),
		Entry("a folder that only another branch has", git.Distance{},
			func(commit commitFunc) (git.Hash, git.Hash) {
				a := commit(stand())
				return commit(content{"channels/channels.json": "[1]"}, a),
					commit(stand("1"), a)
			},
		),
	)

	It("Should not count the entries that the caller ignores", func(ctx SpecContext) {
		at := func(readme, record, stand string) content {
			return content{
				"README.md":             readme,
				"channels/a.json":       record,
				"projects/bf_03/a.json": stand,
			}
		}
		a := storeMerge(ctx, at("1", "1", "1"))
		b := storeMerge(ctx, at("2", "1", "1"), a)
		c := storeMerge(ctx, at("2", "1", "2"), b)
		d := storeMerge(ctx, at("2", "2", "2"), c)
		root := git.Folder{Commit: a, Ignore: func(name string, isFolder bool) bool {
			return name == "projects" || !isFolder
		}}
		Expect(behind(ctx, c, root)).To(Equal([]git.Distance{current}))
		Expect(behind(ctx, d, root)).To(Equal([]git.Distance{by(1)}))
		Expect(behind(ctx, d, git.Folder{Commit: a})).To(Equal([]git.Distance{by(3)}))
	})

	It("Should answer for each folder in the order given", func(ctx SpecContext) {
		a := storeMerge(ctx, stand("1"))
		b := storeMerge(ctx, stand("2"), a)
		c := storeMerge(ctx, stand("3"), b)
		at := func(hash git.Hash, p string) git.Folder {
			return git.Folder{Commit: hash, Path: p}
		}
		Expect(behind(
			ctx,
			c,
			at(b, "projects/bf_03"),
			at(a, "projects/bf_04"),
			at(a, "projects/bf_03"),
			at(a, "channels"),
		)).To(Equal([]git.Distance{by(1), {}, by(2), current}))
	})

	It("Should return nothing for no folder", func(ctx SpecContext) {
		Expect(behind(ctx, storeMerge(ctx, stand("1")))).To(BeEmpty())
	})

	It("Should not find a head that the repository does not hold", func(
		ctx SpecContext,
	) {
		Expect(behind(ctx, "2175161a62710248f09740f07840553b47c89acf")).
			Error().To(MatchError(query.ErrNotFound))
	})

	DescribeTable("Should not find the files of a commit that a fetch stored in part",
		func(ctx SpecContext, storeRoot func(ctx context.Context) git.Hash) {
			held := storeCommit(ctx, storeRoot(ctx), "Change the stand")
			Expect(behind(ctx, storeMerge(ctx, stand("1")), git.Folder{
				Commit: held, Path: "projects/bf_03",
			})).To(Equal([]git.Distance{{Exists: true}}))
		},
		Entry("without its root", func(context.Context) git.Hash {
			return "2175161a62710248f09740f07840553b47c89acf"
		}),
		Entry("without a folder", func(ctx context.Context) git.Hash {
			return storeTree(ctx, [3]string{
				"40000", "projects", "2175161a62710248f09740f07840553b47c89acf",
			})
		}),
	)

	DescribeTable("Should fail on an object of the branch that is gone",
		func(ctx SpecContext, damage func(ctx context.Context) git.Hash, text string) {
			held := storeMerge(ctx, stand("1"))
			Expect(behind(ctx, damage(ctx), git.Folder{
				Commit: held, Path: "projects/bf_03",
			})).Error().To(MatchError(ContainSubstring(text)))
		},
		Entry("a parent", func(ctx context.Context) git.Hash {
			return storeMerge(
				ctx, stand("2"), "2175161a62710248f09740f07840553b47c89acf",
			)
		}, "read commit 2175161a62710248f09740f07840553b47c89acf"),
		Entry("a folder", func(ctx context.Context) git.Hash {
			return storeCommit(ctx, storeTree(ctx, [3]string{
				"40000", "projects", "2175161a62710248f09740f07840553b47c89acf",
			}), "Change the stand")
		}, "read folder 2175161a62710248f09740f07840553b47c89acf"),
	)

	It("Should stop when the context ends", func(ctx SpecContext) {
		held := storeMerge(ctx, stand("1"))
		head := storeMerge(ctx, stand("3"), storeMerge(ctx, stand("2"), held))
		canceled, cancel := context.WithCancel(ctx)
		cancel()
		Expect(behind(canceled, head, git.Folder{
			Commit: held, Path: "projects/bf_03",
		})).Error().To(MatchError(context.Canceled))
	})
})

var _ = Describe("Version", func() {
	tryVersion := func(ctx context.Context, f git.Folder) (git.Hash, error) {
		return svc.NewReader(db).Version(ctx, f)
	}
	version := func(ctx context.Context, files content, path string) git.Hash {
		GinkgoHelper()
		return MustSucceed(tryVersion(ctx, git.Folder{
			Commit: storeMerge(ctx, files),
			Path:   path,
			Ignore: func(name string, isFolder bool) bool {
				return name == "README.md" && !isFolder
			},
		}))
	}

	It("Should be the same for the same files", func(ctx SpecContext) {
		held := version(ctx, content{"p/a.json": "1", "b.json": "1"}, "p")
		Expect(held).ToNot(BeEmpty())
		Expect(version(ctx, content{
			"q/a.json": "1", "q/README.md": "About", "b.json": "2",
		}, "q")).To(Equal(held))
		Expect(version(ctx, content{"p/a.json": "2"}, "p")).ToNot(Equal(held))
		Expect(version(ctx, content{"p/a/a.json": "1"}, "p")).ToNot(Equal(held))
	})

	DescribeTable("Should be empty for no files",
		func(ctx SpecContext, files content, path string) {
			Expect(version(ctx, files, path)).To(BeEmpty())
		},
		Entry("no folder", content{"a.json": "1"}, "p"),
		Entry("a file in place of the folder", content{"p": "1"}, "p"),
		Entry("only files that do not count", content{"README.md": "About"}, ""),
		Entry("an empty commit", content{}, ""),
	)

	It("Should refuse a commit that the repository lacks", func(ctx SpecContext) {
		Expect(tryVersion(ctx, git.Folder{Commit: unknown})).Error().
			To(MatchError(query.ErrNotFound))
	})

	It(
		"Should refuse a commit whose folders did not arrive yet",
		func(ctx SpecContext) {
			commit := storeCommit(ctx, unknown, "Change the stand")
			Expect(tryVersion(ctx, git.Folder{Commit: commit, Path: "p"})).Error().
				To(SatisfyAll(
					MatchError(query.ErrNotFound),
					MatchError(ContainSubstring("folder of "+commit)),
				))
		},
	)
})
