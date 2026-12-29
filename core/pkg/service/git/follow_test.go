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
	"time"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/filemode"
	"github.com/go-git/go-git/v5/plumbing/object"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/git"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
)

// remoteCommit returns the objects of a commit that another repository made: the
// commit, its tree, and its one file.
func remoteCommit(content string, parents ...git.Hash) []plumbing.EncodedObject {
	GinkgoHelper()
	blob := new(plumbing.MemoryObject)
	blob.SetType(plumbing.BlobObject)
	MustSucceed(blob.Write([]byte(content)))
	tree := new(plumbing.MemoryObject)
	Expect((&object.Tree{Entries: []object.TreeEntry{
		{Name: "channels.json", Mode: filemode.Regular, Hash: blob.Hash()},
	}}).Encode(tree)).To(Succeed())
	who := object.Signature{
		Name:  "Ben",
		Email: "ben@example.com",
		When:  time.Unix(0, 0),
	}
	commit := new(plumbing.MemoryObject)
	Expect((&object.Commit{
		Author:    who,
		Committer: who,
		Message:   "Change " + content,
		TreeHash:  tree.Hash(),
		ParentHashes: lo.Map(parents, func(h git.Hash, _ int) plumbing.Hash {
			return plumbing.NewHash(h)
		}),
	}).Encode(commit)).To(Succeed())
	return []plumbing.EncodedObject{commit, tree, blob}
}

func hashOf(o plumbing.EncodedObject) git.Hash { return o.Hash().String() }

var _ = Describe("Follow", func() {
	write := func(ctx context.Context, f func(git.Writer) error) error {
		return db.WithTx(ctx, func(tx gorp.Tx) error { return f(svc.NewWriter(tx)) })
	}
	// store stores a commit of the remote and returns its hash.
	store := func(ctx context.Context, content string, parents ...git.Hash) git.Hash {
		GinkgoHelper()
		objects := remoteCommit(content, parents...)
		Expect(write(ctx, func(w git.Writer) error {
			return w.Store(ctx, objects...)
		})).To(Succeed())
		return hashOf(objects[0])
	}
	follow := func(ctx context.Context, branch string, from, to git.Hash) error {
		return write(ctx, func(w git.Writer) error {
			return w.Follow(ctx, branch, from, to)
		})
	}
	forget := func(ctx context.Context) error {
		return write(ctx, func(w git.Writer) error { return w.Forget(ctx) })
	}
	change := func(content string) git.Change {
		return git.Change{Files: map[string]string{"ranges.json": content}}
	}

	Describe("Store", func() {
		It("Should store objects that no branch reaches yet", func(ctx SpecContext) {
			objects := remoteCommit("a")
			r := svc.NewReader(db)
			hashes := lo.Map(objects, func(o plumbing.EncodedObject, _ int) git.Hash {
				return hashOf(o)
			})
			Expect(r.Missing(ctx, hashes...)).To(Equal(hashes))
			for range 2 {
				Expect(write(ctx, func(w git.Writer) error {
					return w.Store(ctx, objects...)
				})).To(Succeed())
				Expect(r.Missing(ctx, hashes...)).To(BeEmpty())
			}
			Expect(r.Heads(ctx)).To(BeEmpty())
			Expect(r.Retrieve(ctx, hashes[0])).
				To(HaveField("Message", Equal("Change a")))
		})
	})

	Describe("Follow", func() {
		It("Should move the branch of the Core with the remote", func(ctx SpecContext) {
			r := svc.NewReader(db)
			Expect(r.RemoteHead(ctx, "main")).Error().To(SatisfyAll(
				MatchError(query.ErrNotFound),
				MatchError(ContainSubstring(`"main"`)),
			))
			first := store(ctx, "a")
			Expect(follow(ctx, "main", "", first)).To(Succeed())
			Expect(r.RemoteHead(ctx, "main")).To(Equal(first))
			Expect(r.Head(ctx, "main")).To(Equal(first))
			second := store(ctx, "b", first)
			Expect(follow(ctx, "main", first, second)).To(Succeed())
			Expect(r.RemoteHead(ctx, "main")).To(Equal(second))
			Expect(r.Head(ctx, "main")).To(Equal(second))
			Expect(r.Heads(ctx)).To(ConsistOf(second, second))
		})

		It("Should follow a branch that someone replaced", func(ctx SpecContext) {
			first := store(ctx, "a")
			Expect(follow(ctx, "main", "", first)).To(Succeed())
			other := store(ctx, "other")
			Expect(follow(ctx, "main", first, other)).To(Succeed())
			Expect(svc.NewReader(db).Head(ctx, "main")).To(Equal(other))
		})

		It("Should keep a commit that the remote lacks", func(ctx SpecContext) {
			first := store(ctx, "a")
			Expect(follow(ctx, "main", "", first)).To(Succeed())
			own := MustSucceed(tryCommit(ctx, "main", change("own")))
			second := store(ctx, "b", first)
			Expect(follow(ctx, "main", first, second)).To(Succeed())
			r := svc.NewReader(db)
			Expect(r.Head(ctx, "main")).To(Equal(own))
			Expect(r.RemoteHead(ctx, "main")).To(Equal(second))
		})

		It("Should keep the history of a Core that gets a remote later", func(
			ctx SpecContext,
		) {
			own := MustSucceed(tryCommit(ctx, "main", change("own")))
			first := store(ctx, "a")
			Expect(follow(ctx, "main", "", first)).To(Succeed())
			r := svc.NewReader(db)
			Expect(r.Head(ctx, "main")).To(Equal(own))
			Expect(r.RemoteHead(ctx, "main")).To(Equal(first))
		})

		It("Should refuse when another write moved the branch", func(ctx SpecContext) {
			first := store(ctx, "a")
			second := store(ctx, "b", first)
			Expect(follow(ctx, "main", "", first)).To(Succeed())
			Expect(follow(ctx, "main", "", second)).To(SatisfyAll(
				MatchError(git.ErrMoved),
				MatchError(ContainSubstring("refs/remotes/origin/main")),
			))
			Expect(svc.NewReader(db).RemoteHead(ctx, "main")).To(Equal(first))
		})

		It("Should refuse a commit that is not there", func(ctx SpecContext) {
			Expect(follow(ctx, "main", "", hashOf(remoteCommit("a")[0]))).
				To(MatchError(query.ErrNotFound))
			Expect(svc.NewReader(db).Heads(ctx)).To(BeEmpty())
		})
	})

	Describe("MirrorTables", func() {
		// tablesOf returns each table that f changes.
		tablesOf := func(ctx context.Context, f func(git.Writer) error) []string {
			GinkgoHelper()
			var tables []string
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				if err := f(svc.NewWriter(tx)); err != nil {
					return err
				}
				for _, c := range gorp.ChangesOf(tx) {
					tables = append(tables, c.Record.Table)
				}
				return nil
			})).To(Succeed())
			return lo.Uniq(tables)
		}

		It("Should name each table that a write changes", func(ctx SpecContext) {
			Expect(follow(ctx, "main", "", store(ctx, "a"))).To(Succeed())
			committed := tablesOf(ctx, func(w git.Writer) error {
				c := change("own")
				c.Author, c.Message = ana, "Change the stand"
				_, err := w.Commit(ctx, "main", c)
				return err
			})
			forgotten := tablesOf(ctx, func(w git.Writer) error {
				return w.Forget(ctx)
			})
			Expect(git.MirrorTables()).To(ConsistOf(lo.Union(committed, forgotten)))
		})
	})

	Describe("Reset", func() {
		reset := func(ctx context.Context, from, to git.Hash) error {
			return write(ctx, func(w git.Writer) error {
				return w.Reset(ctx, "main", from, to)
			})
		}

		It("Should move only the branch of the Core", func(ctx SpecContext) {
			first := store(ctx, "a")
			Expect(follow(ctx, "main", "", first)).To(Succeed())
			own := MustSucceed(tryCommit(ctx, "main", change("own")))
			Expect(reset(ctx, own, first)).To(Succeed())
			Expect(tryHead(ctx, "main")).To(Equal(first))
			second := store(ctx, "b", first)
			Expect(reset(ctx, first, second)).To(Succeed())
			Expect(tryHead(ctx, "main")).To(Equal(second))
			Expect(svc.NewReader(db).RemoteHead(ctx, "main")).To(Equal(first))
		})

		It("Should leave a branch that moved", func(ctx SpecContext) {
			first := store(ctx, "a")
			Expect(follow(ctx, "main", "", first)).To(Succeed())
			own := MustSucceed(tryCommit(ctx, "main", change("own")))
			later := MustSucceed(tryCommit(ctx, "main", change("later")))
			Expect(reset(ctx, own, first)).To(Succeed())
			Expect(tryHead(ctx, "main")).To(Equal(later))
		})

		It("Should make no branch", func(ctx SpecContext) {
			first := store(ctx, "a")
			Expect(reset(ctx, "", first)).To(Succeed())
			Expect(tryHead(ctx, "main")).Error().To(MatchError(query.ErrNotFound))
		})

		It("Should refuse a commit that the repository lacks", func(ctx SpecContext) {
			first := store(ctx, "a")
			Expect(follow(ctx, "main", "", first)).To(Succeed())
			Expect(reset(ctx, first, unknown)).
				To(MatchError(query.ErrNotFound))
			Expect(tryHead(ctx, "main")).To(Equal(first))
		})
	})

	Describe("Forget", func() {
		It("Should remove the branches of the remote", func(ctx SpecContext) {
			first := store(ctx, "a")
			Expect(follow(ctx, "main", "", first)).To(Succeed())
			Expect(follow(ctx, "stand/3", "", first)).To(Succeed())
			Expect(forget(ctx)).To(Succeed())
			Expect(svc.NewReader(db).Heads(ctx)).To(BeEmpty())
		})

		It("Should keep a commit that the remote lacks", func(ctx SpecContext) {
			first := store(ctx, "a")
			Expect(follow(ctx, "main", "", first)).To(Succeed())
			own := MustSucceed(tryCommit(ctx, "main", change("own")))
			Expect(forget(ctx)).To(Succeed())
			r := svc.NewReader(db)
			Expect(r.Heads(ctx)).To(Equal([]git.Hash{own}))
			Expect(r.RemoteHead(ctx, "main")).Error().To(MatchError(query.ErrNotFound))
		})

		It("Should do nothing in an empty repository", func(ctx SpecContext) {
			Expect(forget(ctx)).To(Succeed())
		})
	})
})
