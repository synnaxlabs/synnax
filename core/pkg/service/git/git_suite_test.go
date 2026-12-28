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
	"encoding/hex"
	"strings"
	"testing"
	"time"

	"github.com/go-git/go-git/v5/plumbing"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/git"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
)

func TestGit(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Service Git Suite", SuiteConfig())
}

var _ = ShouldNotLeakGoroutinesPerSpec()

var (
	db    *gorp.DB
	clock *timetestutil.Clock
	svc   *git.Service
	ana   = git.Author{Name: "Ana Ruiz", Email: "ana@example.com"}
)

var _ = BeforeEach(func(ctx SpecContext) {
	db = DeferClose(gorp.Wrap(memkv.New()))
	StartRun(db.Run)
	clock = timetestutil.NewClock(time.Unix(1_767_225_600, 0))
	svc = MustOpen(git.OpenService(ctx, git.ServiceConfig{DB: db, Clock: clock}))
})

// tryCommit commits c to branch in a transaction of its own.
func tryCommit(
	ctx context.Context,
	branch string,
	c git.Change,
) (hash git.Hash, err error) {
	if c.Author == (git.Author{}) {
		c.Author = ana
	}
	if c.Message == "" {
		c.Message = "Change the stand"
	}
	err = db.WithTx(ctx, func(tx gorp.Tx) error {
		hash, err = svc.NewWriter(tx).Commit(ctx, branch, c)
		return err
	})
	return hash, err
}

func commit(ctx context.Context, branch string, c git.Change) git.Hash {
	GinkgoHelper()
	return MustSucceed(tryCommit(ctx, branch, c))
}

func tryHead(ctx context.Context, branch string) (hash git.Hash, err error) {
	err = db.WithSnapshot(ctx, func(snap gorp.Snapshot) error {
		hash, err = svc.NewReader(snap).Head(ctx, branch)
		return err
	})
	return hash, err
}

func tryRetrieve(ctx context.Context, hash git.Hash) (git.Commit, error) {
	return svc.NewReader(db).Retrieve(ctx, hash)
}

func tryFiles(
	ctx context.Context,
	hash git.Hash,
	folder string,
) (map[string]string, error) {
	return svc.NewReader(db).Files(ctx, hash, folder)
}

func files(ctx context.Context, hash git.Hash) map[string]string {
	GinkgoHelper()
	return MustSucceed(tryFiles(ctx, hash, ""))
}

// store puts an object that the git binary can write, and Commit does not, in the
// repository.
func store(ctx context.Context, t plumbing.ObjectType, content string) git.Hash {
	GinkgoHelper()
	hash := plumbing.ComputeHash(t, []byte(content)).String()
	Expect(gorp.NewCreate[git.Hash, *git.Object]().Entry(&git.Object{
		Hash:    hash,
		Type:    git.ObjectType(t.String()),
		Content: []byte(content),
	}).Exec(ctx, db)).To(Succeed())
	return hash
}

// storeTree puts a tree in the repository. Each entry is a mode, a name, and a hash.
func storeTree(ctx context.Context, entries ...[3]string) git.Hash {
	GinkgoHelper()
	var b strings.Builder
	for _, e := range entries {
		b.WriteString(e[0] + " " + e[1] + "\x00")
		b.Write(MustSucceed(hex.DecodeString(e[2])))
	}
	return store(ctx, plumbing.TreeObject, b.String())
}

// storeCommit puts a commit of tree in the repository, at the head of main.
func storeCommit(ctx context.Context, tree git.Hash, message string) git.Hash {
	GinkgoHelper()
	hash := store(ctx, plumbing.CommitObject, "tree "+tree+`
author Ana Ruiz <ana@example.com> 1767225600 +0000
committer Synnax Core <core@synnax.local> 1767225600 +0000

`+message)
	Expect(gorp.NewCreate[string, *git.Ref]().Entry(&git.Ref{
		Name: "refs/heads/main",
		Hash: hash,
	}).Exec(ctx, db)).To(Succeed())
	return hash
}

// storeLinks puts a commit in the repository that holds a file, a link, an executable
// file, and a submodule.
func storeLinks(ctx context.Context) git.Hash {
	GinkgoHelper()
	return storeCommit(ctx, storeTree(
		ctx,
		[3]string{"100644", "b.json", store(ctx, plumbing.BlobObject, "1")},
		[3]string{"120000", "link", store(ctx, plumbing.BlobObject, "b.json")},
		[3]string{
			"100755", "run.sh", store(ctx, plumbing.BlobObject, "echo 1\n"),
		},
		[3]string{"160000", "sub", "2175161a62710248f09740f07840553b47c89acf"},
	), "Add links")
}
