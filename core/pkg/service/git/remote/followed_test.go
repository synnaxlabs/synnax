// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package remote_test

import (
	"context"
	"net/http"
	"sync/atomic"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/git"
	"github.com/synnaxlabs/synnax/pkg/service/git/remote"
	"github.com/synnaxlabs/synnax/pkg/service/git/remote/testutil"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Followed", func() {
	var (
		e          *env
		repository testutil.Repository
		// requests counts the requests to the host.
		requests atomic.Int64
		r        remote.Remote
		author   = git.Author{Name: "Ana Ruiz", Email: "ana@synnax.local"}
	)
	connect := func(ctx context.Context) {
		GinkgoHelper()
		r = e.create(ctx, e.viaToken(ctx, repository.ServeHTTPS(
			func(next http.Handler) http.Handler {
				return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					requests.Add(1)
					next.ServeHTTP(w, r)
				})
			},
		)))
	}
	commit := func(ctx context.Context, files map[string]string) (own git.Hash) {
		GinkgoHelper()
		Expect(e.db.WithTx(ctx, func(tx gorp.Tx) (err error) {
			own, err = e.git.NewWriter(tx).Commit(ctx, "main", git.Change{
				Author: author, Message: "Rename the pump", Files: files,
			})
			return err
		})).To(Succeed())
		return own
	}
	// fetch lets the Core fetch what the host holds.
	fetch := func(ctx context.Context) {
		GinkgoHelper()
		stop := StartRun(e.svc.Run)
		Eventually(ctx, func(g Gomega) {
			g.Expect(e.git.NewReader(e.db).RemoteHead(ctx, "main")).
				To(Equal(repository.Git(nil, "rev-parse", "main")))
		}).Should(Succeed())
		stop()
	}
	BeforeEach(func(ctx SpecContext) {
		e = openEnv(ctx)
		repository = testutil.NewRepository()
		requests.Store(0)
	})

	Describe("Service.Followed", func() {
		It("Should fetch a branch that no fetch brought yet", func(ctx SpecContext) {
			theirs := repository.Commit(map[string]string{"channels.json": "{}"})
			connect(ctx)
			Expect(e.svc.Followed(ctx)).To(Equal(
				remote.Followed{Remote: r, Own: theirs, Theirs: theirs},
			))
		})

		It("Should ask the host nothing after a fetch", func(ctx SpecContext) {
			theirs := repository.Commit(map[string]string{"channels.json": "{}"})
			connect(ctx)
			fetch(ctx)
			own := commit(ctx, map[string]string{"channels.json": "[1]"})
			repository.Commit(map[string]string{"channels.json": "[2]"})
			requests.Store(0)
			Expect(e.svc.Followed(ctx)).To(Equal(
				remote.Followed{Remote: r, Own: own, Theirs: theirs},
			))
			Expect(requests.Load()).To(BeZero())
		})

		It("Should have no heads for an empty repository", func(ctx SpecContext) {
			connect(ctx)
			Expect(e.svc.Followed(ctx)).To(Equal(remote.Followed{Remote: r}))
			own := commit(ctx, map[string]string{"channels.json": "[1]"})
			Expect(e.svc.Followed(ctx)).To(Equal(
				remote.Followed{Remote: r, Own: own},
			))
		})

		It("Should return an error when the host refuses", func(ctx SpecContext) {
			host := repository.ServeHTTPS(nil)
			e.create(ctx, newRemote(host.Repository(), remote.TokenAuth{
				TLS:      e.trust(ctx, host),
				Username: testutil.Username,
				Token:    e.secret(ctx, "wrong"),
			}))
			Expect(e.svc.Followed(ctx)).Error().
				To(MatchError(ContainSubstring("the host refused the credential")))
		})

		It("Should return an error when the Core has no remote", func(
			ctx SpecContext,
		) {
			Expect(e.svc.Followed(ctx)).Error().To(MatchError(query.ErrNotFound))
		})
	})

	Describe("Service.Fetch", func() {
		It("Should return what the host has now", func(ctx SpecContext) {
			first := repository.Commit(map[string]string{"channels.json": "{}"})
			connect(ctx)
			Expect(e.svc.Fetch(ctx)).To(Equal(
				remote.Followed{Remote: r, Own: first, Theirs: first},
			))
			second := repository.Commit(map[string]string{"channels.json": "[]"})
			Expect(e.svc.Fetch(ctx)).To(HaveField("Theirs", second))
			Expect(e.git.NewReader(e.db).Files(ctx, second, "")).
				To(Equal(map[string]string{"channels.json": "[]"}))
		})

		It("Should have no heads for an empty repository", func(ctx SpecContext) {
			connect(ctx)
			Expect(e.svc.Fetch(ctx)).To(Equal(remote.Followed{Remote: r}))
		})

		It("Should say what to do when the host refuses the credential", func(
			ctx SpecContext,
		) {
			host := repository.ServeHTTPS(nil)
			e.create(ctx, newRemote(host.Repository(), remote.TokenAuth{
				TLS:      e.trust(ctx, host),
				Username: testutil.Username,
				Token:    e.secret(ctx, "wrong"),
			}))
			Expect(e.svc.Fetch(ctx)).Error().To(SatisfyAll(
				MatchError(ContainSubstring("Check that it did not expire")),
				MatchError(ContainSubstring("the host refused the credential")),
			))
		})

		It("Should return an error when the Core has no remote", func(
			ctx SpecContext,
		) {
			Expect(e.svc.Fetch(ctx)).Error().To(MatchError(query.ErrNotFound))
		})
	})

	Describe("Service.Reread", func() {
		var f remote.Followed
		BeforeEach(func(ctx SpecContext) {
			repository.Commit(map[string]string{"channels.json": "{}"})
			connect(ctx)
			f = MustSucceed(e.svc.Followed(ctx))
		})

		It("Should return the heads that the transaction holds", func(
			ctx SpecContext,
		) {
			f.Own = commit(ctx, map[string]string{"channels.json": "[1]"})
			Expect(e.svc.Reread(ctx, e.db, remote.Followed{
				Remote: f.Remote, Own: f.Theirs, Theirs: f.Theirs,
			})).To(Equal(f))
		})

		It("Should fail when the Core follows another branch now", func(
			ctx SpecContext,
		) {
			Expect(e.apply(ctx, r.Key, set("branch", "stands"))).To(Succeed())
			Expect(e.svc.Reread(ctx, e.db, f)).Error().To(SatisfyAll(
				MatchError(git.ErrMoved),
				MatchError(ContainSubstring("the Git remote changed")),
			))
		})

		It("Should fail when the Core follows another repository now", func(
			ctx SpecContext,
		) {
			Expect(e.apply(ctx, r.Key, set("url", r.URL+"/"))).To(Succeed())
			Expect(e.svc.Reread(ctx, e.db, f)).Error().To(MatchError(git.ErrMoved))
		})

		It("Should fail when the Core follows none now", func(ctx SpecContext) {
			Expect(e.write(ctx, func(w remote.Writer) error {
				return w.Delete(ctx, r.Key)
			})).To(Succeed())
			Expect(e.svc.Reread(ctx, e.db, f)).Error().To(MatchError(git.ErrMoved))
		})
	})

	Describe("Service.CatchUp", func() {
		// catchUp also checks that the branch of the Core is at the head it returns.
		catchUp := func(ctx context.Context) (next remote.Followed) {
			GinkgoHelper()
			f := MustSucceed(e.svc.Followed(ctx))
			Expect(e.db.WithTx(ctx, func(tx gorp.Tx) (err error) {
				next, err = e.svc.CatchUp(ctx, tx, f, author)
				return err
			})).To(Succeed())
			Expect(e.svc.Followed(ctx)).To(Equal(next))
			return next
		}
		filesAt := func(ctx context.Context, hash git.Hash) map[string]string {
			GinkgoHelper()
			return MustSucceed(e.git.NewReader(e.db).Files(ctx, hash, ""))
		}

		It("Should change nothing with no commit of the remote", func(ctx SpecContext) {
			connect(ctx)
			Expect(catchUp(ctx)).To(Equal(remote.Followed{Remote: r}))
			own := commit(ctx, map[string]string{"channels.json": "[1]"})
			Expect(catchUp(ctx)).To(Equal(remote.Followed{Remote: r, Own: own}))
		})

		Describe("After a fetch", func() {
			var first git.Hash
			BeforeEach(func(ctx SpecContext) {
				first = repository.Commit(map[string]string{"channels.json": "{}"})
				connect(ctx)
				fetch(ctx)
			})

			It("Should change nothing when the remote has no other commit", func(
				ctx SpecContext,
			) {
				own := commit(ctx, map[string]string{"channels.json": "[1]"})
				Expect(catchUp(ctx)).To(Equal(
					remote.Followed{Remote: r, Own: own, Theirs: first},
				))
			})

			It("Should merge changes of other files", func(ctx SpecContext) {
				own := commit(ctx, map[string]string{"channels.json": "[1]"})
				theirs := repository.Commit(map[string]string{"colors.json": "[2]"})
				fetch(ctx)
				next := catchUp(ctx)
				Expect(next.Own).ToNot(BeElementOf(own, theirs))
				Expect(filesAt(ctx, next.Own)).To(Equal(map[string]string{
					"channels.json": "[1]", "colors.json": "[2]",
				}))
				Expect(e.git.NewReader(e.db).MergeBase(ctx, next.Own, theirs)).
					To(Equal(theirs))
				Expect(e.git.NewReader(e.db).MergeBase(ctx, next.Own, own)).
					To(Equal(own))
			})

			It("Should keep the branch when both changed one file", func(
				ctx SpecContext,
			) {
				own := commit(ctx, map[string]string{"channels.json": "[1]"})
				theirs := repository.Commit(map[string]string{"channels.json": "[2]"})
				fetch(ctx)
				Expect(catchUp(ctx)).To(Equal(
					remote.Followed{Remote: r, Own: own, Theirs: theirs},
				))
			})
		})

		It("Should keep the branch when the two share no commit", func(
			ctx SpecContext,
		) {
			own := commit(ctx, map[string]string{"channels.json": "[1]"})
			theirs := repository.Commit(map[string]string{"colors.json": "[2]"})
			connect(ctx)
			fetch(ctx)
			Expect(catchUp(ctx)).To(Equal(
				remote.Followed{Remote: r, Own: own, Theirs: theirs},
			))
		})
	})
})
