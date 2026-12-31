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
	"bytes"
	"context"
	"io"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/format/packfile"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/git"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("WritePack", func() {
	// pack returns the hash of each object of a pack.
	pack := func(ctx context.Context, to, have git.Hash) []git.Hash {
		GinkgoHelper()
		var b bytes.Buffer
		Expect(svc.NewReader(db).WritePack(ctx, &b, to, have)).To(Succeed())
		s := packfile.NewScanner(&b)
		_, count := MustSucceed2(s.Header())
		hashes := make([]git.Hash, 0, count)
		for range count {
			h := MustSucceed(s.NextObjectHeader())
			var text bytes.Buffer
			MustSucceed2(s.NextObject(&text))
			hashes = append(hashes, plumbing.ComputeHash(h.Type, text.Bytes()).String())
		}
		return hashes
	}
	blob := func(text string) git.Hash {
		return plumbing.ComputeHash(plumbing.BlobObject, []byte(text)).String()
	}

	It("Should hold everything for an empty repository", func(ctx SpecContext) {
		files := content{"a.json": "1", "tasks/b.json": "2"}
		first := storeMerge(ctx, files)
		Expect(pack(ctx, first, "")).To(ConsistOf(
			first,
			storeFolder(ctx, files),
			storeFolder(ctx, content{"b.json": "2"}),
			blob("1"),
			blob("2"),
		))
	})

	It("Should hold only what the other repository lacks", func(ctx SpecContext) {
		first := storeMerge(ctx, content{"a.json": "1", "tasks/b.json": "2"})
		second := content{"a.json": "3", "tasks/b.json": "2"}
		third := content{"a.json": "3", "tasks/b.json": "4"}
		two := storeMerge(ctx, second, first)
		three := storeMerge(ctx, third, two)
		Expect(pack(ctx, three, first)).To(ConsistOf(
			two, storeFolder(ctx, second), blob("3"),
			three, storeFolder(ctx, third),
			storeFolder(ctx, content{"b.json": "4"}), blob("4"),
		))
		Expect(pack(ctx, three, three)).To(BeEmpty())
	})

	It("Should hold both sides of a merge", func(ctx SpecContext) {
		base := storeMerge(ctx, content{"a.json": "1", "b.json": "1"})
		into := storeMerge(ctx, content{"a.json": "2", "b.json": "1"}, base)
		own := content{"a.json": "1", "b.json": "3"}
		from := storeMerge(ctx, own, base)
		r := MustSucceed(tryMerge(ctx, git.Merge{Base: base, Into: into, From: from}))
		Expect(pack(ctx, r.hash, into)).To(ConsistOf(
			r.hash, storeFolder(ctx, content{"a.json": "2", "b.json": "3"}),
			from, storeFolder(ctx, own), blob("3"),
		))
	})

	It("Should refuse a commit that the repository lacks", func(ctx SpecContext) {
		a := storeMerge(ctx, content{"a.json": "1"})
		r := svc.NewReader(db)
		Expect(r.WritePack(ctx, io.Discard, unknown, a)).
			To(MatchError(query.ErrNotFound))
		Expect(r.WritePack(ctx, io.Discard, a, unknown)).
			To(MatchError(query.ErrNotFound))
	})

	It("Should return the error of the writer", func(ctx SpecContext) {
		a := storeMerge(ctx, content{"a.json": "1"})
		broken := errors.New("broken pipe")
		Expect(svc.NewReader(db).WritePack(ctx, failing{err: broken}, a, "")).
			To(MatchError(broken))
	})
})

// failing is a writer that takes nothing.
type failing struct{ err error }

func (f failing) Write([]byte) (int, error) { return 0, f.err }
