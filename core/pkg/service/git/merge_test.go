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

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/git"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// result is what Writer.Merge returns beside its error.
type result struct {
	hash      git.Hash
	conflicts []string
}

func tryMerge(ctx context.Context, m git.Merge) (r result, err error) {
	if m.Author == (git.Author{}) {
		m.Author = ana
	}
	if m.Message == "" {
		m.Message = "Merge the stand"
	}
	err = db.WithTx(ctx, func(tx gorp.Tx) (err error) {
		r.hash, r.conflicts, err = svc.NewWriter(tx).Merge(ctx, m)
		return err
	})
	return r, err
}

var _ = Describe("Merge", func() {
	DescribeTable("Should join the files of both sides",
		func(ctx SpecContext, base, into, from, expected content) {
			b := storeMerge(ctx, base)
			i, f := storeMerge(ctx, into, b), storeMerge(ctx, from, b)
			r := MustSucceed(tryMerge(ctx, git.Merge{Base: b, Into: i, From: f}))
			Expect(r.conflicts).To(BeEmpty())
			Expect(files(ctx, r.hash)).To(Equal(expected))
			Expect(tryRetrieve(ctx, r.hash)).To(SatisfyAll(
				HaveField("Parents", Equal([]git.Hash{i, f})),
				HaveField("Author", Equal(ana)),
				HaveField("Message", Equal("Merge the stand")),
			))
		},
		Entry("changes of two files",
			content{"a.json": "1", "b.json": "1"},
			content{"a.json": "2", "b.json": "1"},
			content{"a.json": "1", "b.json": "2"},
			content{"a.json": "2", "b.json": "2"},
		),
		Entry("changes of two files in one folder",
			content{"tasks/a.json": "1", "tasks/b.json": "1", "c.json": "1"},
			content{"tasks/a.json": "2", "tasks/b.json": "1", "c.json": "1"},
			content{"tasks/a.json": "1", "tasks/b.json": "2", "c.json": "1"},
			content{"tasks/a.json": "2", "tasks/b.json": "2", "c.json": "1"},
		),
		Entry("new files in one new folder",
			content{"c.json": "1"},
			content{"c.json": "1", "tasks/a.json": "1"},
			content{"c.json": "1", "tasks/b.json": "1"},
			content{"c.json": "1", "tasks/a.json": "1", "tasks/b.json": "1"},
		),
		Entry("the same change on both sides",
			content{"a.json": "1"},
			content{"a.json": "2", "b.json": "1"},
			content{"a.json": "2", "c.json": "1"},
			content{"a.json": "2", "b.json": "1", "c.json": "1"},
		),
		Entry("a deleted file and a changed one",
			content{"tasks/a.json": "1", "tasks/b.json": "1"},
			content{"tasks/b.json": "1"},
			content{"tasks/a.json": "1", "tasks/b.json": "2"},
			content{"tasks/b.json": "2"},
		),
		Entry("a deleted folder and a deleted file in it",
			content{"tasks/a.json": "1", "tasks/b.json": "1", "c.json": "1"},
			content{"c.json": "1"},
			content{"tasks/a.json": "1", "c.json": "1"},
			content{"c.json": "1"},
		),
		Entry("a deleted file that became a folder on the other side",
			content{"tasks": "1", "c.json": "1"},
			content{"c.json": "1"},
			content{"tasks/a.json": "1", "c.json": "1"},
			content{"tasks/a.json": "1", "c.json": "1"},
		),
		Entry("each side deletes the other half",
			content{"a.json": "1", "b.json": "1"},
			content{"a.json": "1"},
			content{"b.json": "1"},
			content{},
		),
		Entry("a file that became a folder on one side",
			content{"tasks": "1", "c.json": "1"},
			content{"tasks/a.json": "1", "c.json": "1"},
			content{"tasks": "1", "c.json": "2"},
			content{"tasks/a.json": "1", "c.json": "2"},
		),
	)

	DescribeTable("Should name each file that both sides changed",
		func(ctx SpecContext, base, into, from content, conflicts ...string) {
			b := storeMerge(ctx, base)
			i, f := storeMerge(ctx, into, b), storeMerge(ctx, from, b)
			for _, m := range []git.Merge{
				{Base: b, Into: i, From: f},
				{Base: b, Into: f, From: i},
			} {
				Expect(tryMerge(ctx, m)).To(Equal(result{conflicts: conflicts}))
			}
		},
		Entry("two files, beside one with no conflict",
			content{"b.json": "1", "tasks/a.json": "1", "c.json": "1"},
			content{"b.json": "2", "tasks/a.json": "2", "c.json": "2"},
			content{"b.json": "3", "tasks/a.json": "3", "c.json": "1"},
			"b.json", "tasks/a.json",
		),
		Entry("a new file on both sides",
			content{},
			content{"a.json": "1"},
			content{"a.json": "2"},
			"a.json",
		),
		Entry("a file that one side deleted",
			content{"a.json": "1", "b.json": "1"},
			content{"b.json": "1"},
			content{"a.json": "2", "b.json": "1"},
			"a.json",
		),
		Entry("a file in a folder that one side deleted",
			content{"tasks/a.json": "1", "tasks/b.json": "1", "c.json": "1"},
			content{"tasks/a.json": "2", "tasks/b.json": "1", "c.json": "1"},
			content{"c.json": "1"},
			"tasks/a.json",
		),
		Entry("new files in a folder that one side deleted",
			content{"p/project.json": "1", "c.json": "1"},
			content{"c.json": "1"},
			content{
				"p/project.json":  "1",
				"p/a.json":        "1",
				"p/tasks/b.json":  "1",
				"p/tasks/c/d.arc": "1",
				"c.json":          "1",
			},
			"p/a.json", "p/tasks/b.json", "p/tasks/c/d.arc",
		),
		Entry("paths that sort apart from their folders",
			content{"a/b": "1", "a-b": "1"},
			content{"a/b": "2", "a-b": "2"},
			content{"a/b": "3", "a-b": "3"},
			"a-b", "a/b",
		),
		Entry("a file and a folder at one path",
			content{"c.json": "1"},
			content{"c.json": "1", "tasks": "1"},
			content{"c.json": "1", "tasks/a.json": "1"},
			"tasks",
		),
	)

	It("Should move no branch", func(ctx SpecContext) {
		base := commit(ctx, "main", git.Change{Files: content{"a.json": "1"}})
		into := storeMerge(ctx, content{"a.json": "2"}, base)
		from := storeMerge(ctx, content{"a.json": "1", "b.json": "1"}, base)
		MustSucceed(tryMerge(ctx, git.Merge{Base: base, Into: into, From: from}))
		Expect(tryHead(ctx, "main")).To(Equal(base))
	})

	It("Should return the side that holds the other", func(ctx SpecContext) {
		b := storeMerge(ctx, content{"a.json": "1"})
		next := storeMerge(ctx, content{"a.json": "2"}, b)
		for _, m := range []git.Merge{
			{Base: b, Into: b, From: next},
			{Base: b, Into: next, From: b},
		} {
			Expect(tryMerge(ctx, m)).To(Equal(result{hash: next}))
		}
	})

	It("Should refuse a merge with no author or message", func(ctx SpecContext) {
		a := storeMerge(ctx, content{"a.json": "1"})
		Expect(tryMerge(ctx, git.Merge{
			Author: git.Author{Name: " "}, Message: " ", Into: a, From: a,
		})).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("author.name")),
			MatchError(ContainSubstring("message")),
		))
	})

	DescribeTable("Should refuse a commit that the repository lacks",
		func(ctx SpecContext, change func(m *git.Merge, gone git.Hash)) {
			a := storeMerge(ctx, content{"a.json": "1"})
			m := git.Merge{Base: a, Into: a, From: a}
			change(&m, unknown)
			Expect(tryMerge(ctx, m)).Error().To(MatchError(query.ErrNotFound))
		},
		Entry("base", func(m *git.Merge, gone git.Hash) { m.Base = gone }),
		Entry("into", func(m *git.Merge, gone git.Hash) { m.Into = gone }),
		Entry("from", func(m *git.Merge, gone git.Hash) { m.From = gone }),
	)
})

// unknown is the hash of no commit.
const unknown = "1111111111111111111111111111111111111111"

var _ = Describe("MergeBase", func() {
	base := func(ctx context.Context, a, b git.Hash) git.Hash {
		GinkgoHelper()
		return MustSucceed(svc.NewReader(db).MergeBase(ctx, a, b))
	}

	It("Should find the last common commit", func(ctx SpecContext) {
		first := storeMerge(ctx, content{"a.json": "1"})
		fork := storeMerge(ctx, content{"a.json": "2"}, first)
		left := storeMerge(ctx, content{"a.json": "3"}, fork)
		right := storeMerge(ctx, content{"a.json": "4"}, fork)
		Expect(base(ctx, left, right)).To(Equal(fork))
		Expect(base(ctx, right, left)).To(Equal(fork))
		Expect(base(ctx, first, right)).To(Equal(first))
		Expect(base(ctx, right, first)).To(Equal(first))
		Expect(base(ctx, left, left)).To(Equal(left))
	})

	It("Should find none in two histories that share no commit", func(ctx SpecContext) {
		a := storeMerge(ctx, content{"a.json": "1"})
		Expect(base(ctx, a, storeMerge(ctx, content{"a.json": "2"}))).To(BeEmpty())
	})

	It("Should refuse a commit that the repository lacks", func(ctx SpecContext) {
		a := storeMerge(ctx, content{"a.json": "1"})
		r := svc.NewReader(db)
		Expect(r.MergeBase(ctx, a, unknown)).Error().
			To(MatchError(query.ErrNotFound))
		Expect(r.MergeBase(ctx, unknown, a)).Error().
			To(MatchError(query.ErrNotFound))
	})
})
