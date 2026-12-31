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
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/git"
	"github.com/synnaxlabs/synnax/pkg/service/git/remote"
	"github.com/synnaxlabs/synnax/pkg/service/git/remote/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	secrettestutil "github.com/synnaxlabs/synnax/pkg/service/secret/testutil"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("FetchCommits", func() {
	var (
		e          *env
		repository testutil.Repository
	)
	BeforeEach(func(ctx SpecContext) {
		e = openEnv(ctx)
		repository = testutil.NewRepository()
	})
	missing := func(ctx context.Context, hashes ...git.Hash) ([]git.Hash, error) {
		return e.git.NewReader(e.db).Missing(ctx, hashes...)
	}

	DescribeTable("Should fetch a commit that no branch holds",
		func(ctx SpecContext, connect func(context.Context) remote.Remote) {
			repository.GiveAnyCommit()
			first := repository.Commit(map[string]string{"channels.json": "{}"})
			lost := repository.CommitLost(map[string]string{"channels.json": "[]"})
			other := repository.CommitLost(map[string]string{"ranges.json": "[]"})
			e.create(ctx, connect(ctx))
			Expect(e.svc.FetchCommits(ctx, lost, other, lost)).To(BeEmpty())
			Expect(missing(ctx, first, lost, other)).To(BeEmpty())
			r := e.git.NewReader(e.db)
			Expect(r.Files(ctx, lost, "")).
				To(Equal(map[string]string{"channels.json": "[]"}))
		},
		Entry("over HTTPS", func(ctx context.Context) remote.Remote {
			return e.viaToken(ctx, repository.ServeHTTPS(nil))
		}),
		Entry("over SSH", func(ctx context.Context) remote.Remote {
			private, public := testutil.NewKeyPair()
			s := repository.ServeSSH(public, nil)
			return newRemote(s.Repository(), remote.SSHAuth{
				PrivateKey: e.secret(ctx, string(private)),
				HostKey:    s.HostKey,
			})
		}),
	)

	It("Should download a commit once when a later one brings it", func(
		ctx SpecContext,
	) {
		var downloads atomic.Int64
		first := repository.Commit(map[string]string{"channels.json": "{}"})
		second := repository.Commit(map[string]string{"channels.json": "[]"})
		e.create(
			ctx,
			e.viaToken(ctx, repository.ServeHTTPS(countDownloads(&downloads))),
		)
		Expect(e.svc.FetchCommits(ctx, second, first)).To(BeEmpty())
		Expect(missing(ctx, first, second)).To(BeEmpty())
		Expect(downloads.Load()).To(BeEquivalentTo(1))
	})

	It("Should say which commit the host does not give, and fetch the others", func(
		ctx SpecContext,
	) {
		first := repository.Commit(map[string]string{"channels.json": "{}"})
		lost := repository.CommitLost(map[string]string{"channels.json": "[]"})
		repository.Git(nil, "branch", "stand_3")
		e.create(ctx, e.viaToken(ctx, repository.ServeHTTPS(nil)))
		failures := MustSucceed(e.svc.FetchCommits(ctx, lost, first))
		Expect(failures).To(HaveLen(1))
		Expect(failures[lost]).To(SatisfyAll(
			HavePrefix("The host does not give this commit."),
			ContainSubstring("not our ref "+lost),
		))
		Expect(missing(ctx, first, lost)).To(Equal([]git.Hash{lost}))
	})

	It("Should ask once when the host refuses the credential", func(ctx SpecContext) {
		var requests atomic.Int64
		first := repository.Commit(map[string]string{"channels.json": "{}"})
		second := repository.Commit(map[string]string{"channels.json": "[]"})
		s := repository.ServeHTTPS(func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				next.ServeHTTP(w, r)
			})
		})
		r := e.viaToken(ctx, s)
		auth := tokenOf(r)
		auth.Token = e.secret(ctx, "wrong")
		r.Auth.Variant = auth
		e.create(ctx, r)
		refused := HavePrefix("The host refused the credential.")
		Expect(e.svc.FetchCommits(ctx, first, second)).To(SatisfyAll(
			HaveLen(2),
			HaveKeyWithValue(first, refused),
			HaveKeyWithValue(second, refused),
		))
		Expect(requests.Load()).To(BeEquivalentTo(1))
	})

	It("Should ask nothing of the host when it cannot read the credential", func(
		ctx SpecContext,
	) {
		var requests atomic.Int64
		hash := repository.Commit(map[string]string{"channels.json": "{}"})
		r := e.viaToken(ctx, repository.ServeHTTPS(func(http.Handler) http.Handler {
			return http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
				requests.Add(1)
			})
		}))
		e.createRack(ctx, secrettestutil.CoreRack)
		file := secret.Secret{Variant: secret.FileSecret{
			Base:     secret.Base{Name: "Git token"},
			Filename: "token",
			Rack:     secrettestutil.CoreRack,
		}}
		Expect(e.db.WithTx(ctx, func(tx gorp.Tx) error {
			return e.secrets.NewWriter(tx).Create(ctx, &file, nil)
		})).To(Succeed())
		auth := tokenOf(r)
		auth.Token = file.Base().Key
		r.Auth.Variant = auth
		e.create(ctx, r)
		Expect(e.svc.FetchCommits(ctx, hash)).To(HaveKeyWithValue(
			hash, ContainSubstring("the Core has no secrets folder"),
		))
		Expect(requests.Load()).To(BeZero())
	})

	It("Should say why it stopped for each commit when its context ends", func(
		ctx SpecContext,
	) {
		first := repository.Commit(map[string]string{"channels.json": "{}"})
		second := repository.Commit(map[string]string{"channels.json": "[]"})
		s := repository.ServeHTTPS(func(http.Handler) http.Handler {
			return http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
				testutil.Stall(r)
			})
		})
		e.create(ctx, e.viaToken(ctx, s))
		limited, cancel := context.WithTimeoutCause(
			ctx, 100*time.Millisecond, errors.New("the attach ended"),
		)
		defer cancel()
		const reason = "Try again later. The error was: the attach ended"
		Expect(e.svc.FetchCommits(limited, first, second)).
			To(Equal(map[git.Hash]string{first: reason, second: reason}))
	})

	It("Should fail when the Core has no remote", func(ctx SpecContext) {
		Expect(e.svc.FetchCommits(ctx, "a")).Error().To(SatisfyAll(
			MatchError(query.ErrNotFound),
			MatchError(ContainSubstring("the Core has no Git remote")),
		))
	})
})
