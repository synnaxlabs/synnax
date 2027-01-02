// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package configuration_test

import (
	"context"
	"net/http"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/commit"
	"github.com/synnaxlabs/synnax/pkg/service/git"
	"github.com/synnaxlabs/synnax/pkg/service/git/remote/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/ranger"
	"github.com/synnaxlabs/synnax/pkg/service/ranger/configuration"
	. "github.com/synnaxlabs/x/testutil"
)

// modified returns a warning that the records of a unit differ from its commit.
func modified(p *project.Key) ranger.AttachWarning {
	return ranger.AttachWarning{Variant: ranger.ModifiedAttachWarning{Project: p}}
}

// notCompared returns a warning that the Core did not compare a unit.
func notCompared(p *project.Key, reason string) ranger.AttachWarning {
	return ranger.AttachWarning{
		Variant: ranger.NotComparedAttachWarning{Project: p, Reason: reason},
	}
}

// The whole text of each reason, so that none can also hold the text of an error, which
// can name a record that the caller cannot retrieve.
const (
	noFolder = "Its commit does not have the folder of the configuration. Check the " +
		"folder of the Git remote."
	meanwhile = "It was applied during the attach. Attach the configuration again."
	outOfTime = "The attach had no time left for it. Attach the configuration again."
	failed    = "The Core could not compare it. The log of the Core says why."
)

// commitMissing matches a warning that the Core does not hold the commit of a unit.
func commitMissing(p *project.Key, hash, reason string) OmegaMatcher {
	return HaveField("Variant", SatisfyAll(
		BeAssignableToTypeOf(ranger.CommitMissingAttachWarning{}),
		HaveField("Project", Equal(p)),
		HaveField("Hash", hash),
		HaveField("Reason", ContainSubstring(reason)),
	))
}

var _ = Describe("Prepare", func() {
	var (
		repository testutil.Repository
		requests   atomic.Int64
	)
	BeforeEach(func() {
		repository = testutil.NewRepository()
		repository.Commit(map[string]string{"ranges.json": "[]"})
		requests.Store(0)
	})
	countRequests := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			requests.Add(1)
			next.ServeHTTP(w, r)
		})
	}
	// held reports whether the Core holds the commit.
	held := func(ctx context.Context, hash git.Hash) (bool, error) {
		missing, err := l.Git.NewReader(db).Missing(ctx, hash)
		return len(missing) == 0, err
	}

	It("Should fetch a commit that no branch holds", func(ctx SpecContext) {
		repository.GiveAnyCommit()
		hash := repository.CommitLost(map[string]string{"channels.json": "{}"})
		follow(ctx, repository.ServeHTTPS(countRequests), "")
		stand3 := createProject(ctx, "Stand 3")
		setCommit(ctx, commit.Commit{Hash: hash})
		setCommit(ctx, commit.Commit{
			Project: stand3, Hash: hash, Path: "projects/stand_3",
		})
		key := createRange(ctx)
		Expect(attach(ctx, key)).To(Equal([]ranger.AttachWarning{
			modified(nil), notCompared(stand3, noFolder),
		}))
		Expect(configurationOf(ctx, key).Commits).To(Equal([]ranger.UnitCommit{
			{Hash: hash, Modified: new(true)},
			{Project: stand3, Hash: hash, Path: "projects/stand_3"},
		}))
		Expect(l.Git.NewReader(db).Files(ctx, hash, "")).To(Equal(map[string]string{
			"ranges.json": "[]", "channels.json": "{}",
		}))
		Expect(requests.Load()).To(BeNumerically(">", 0))
	})

	It("Should use no network for a commit that the Core holds", func(
		ctx SpecContext,
	) {
		follow(ctx, repository.ServeHTTPS(countRequests), "")
		var hash git.Hash
		Expect(db.WithTx(ctx, func(tx gorp.Tx) (err error) {
			hash, err = l.Git.NewWriter(tx).Commit(ctx, "main", git.Change{
				Author:  git.Author{Name: "Ana Ruiz", Email: "ana@example.com"},
				Message: "Change the stand",
				Files:   map[string]string{"channels.json": "{}"},
			})
			return err
		})).To(Succeed())
		setCommit(ctx, commit.Commit{Hash: hash})
		Expect(attach(ctx, createRange(ctx))).To(Equal(
			[]ranger.AttachWarning{modified(nil)},
		))
		Expect(requests.Load()).To(BeZero())
	})

	It("Should warn of each unit whose commit the host does not give", func(
		ctx SpecContext,
	) {
		hash := repository.CommitLost(map[string]string{"channels.json": "{}"})
		follow(ctx, repository.ServeHTTPS(nil), "")
		stand3 := createProject(ctx, "Stand 3")
		setCommit(ctx, commit.Commit{Hash: hash})
		setCommit(ctx, commit.Commit{
			Project: stand3, Hash: hash, Path: "projects/stand_3",
		})
		key := createRange(ctx)
		const reason = "The host does not give this commit."
		Expect(attach(ctx, key)).To(HaveExactElements(
			commitMissing(nil, hash, reason), commitMissing(stand3, hash, reason),
		))
		Expect(configurationOf(ctx, key).Commits).To(Equal([]ranger.UnitCommit{
			{Hash: hash}, {Project: stand3, Hash: hash, Path: "projects/stand_3"},
		}))
		Expect(held(ctx, hash)).To(BeFalse())
	})

	It("Should not warn of a missing commit when the Core follows no repository", func(
		ctx SpecContext,
	) {
		setCommit(ctx, commit.Commit{Hash: hashA})
		Expect(attach(ctx, createRange(ctx))).To(BeEmpty())
		Expect(held(ctx, hashA)).To(BeFalse())
	})

	It("Should stop waiting for the host at its limit", func(ctx SpecContext) {
		follow(ctx, repository.ServeHTTPS(func(http.Handler) http.Handler {
			return http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
				testutil.Stall(r)
			})
		}), "")
		setCommit(ctx, commit.Commit{Hash: hashA})
		svc = open(configuration.ServiceConfig{MaxFetch: 100 * time.Millisecond})
		Expect(attach(ctx, createRange(ctx))).To(HaveExactElements(
			commitMissing(nil, hashA, "the Git host needed more than 100ms"),
		))
	})

	It("Should fail when the request ends", func(ctx SpecContext) {
		request, end := context.WithCancel(ctx)
		defer end()
		follow(ctx, repository.ServeHTTPS(func(http.Handler) http.Handler {
			return http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
				end()
				testutil.Stall(r)
			})
		}), "")
		setCommit(ctx, commit.Commit{Hash: hashA})
		Expect(svc.Prepare(request)).Error().To(MatchError(context.Canceled))
	})

	It("Should warn of a commit that a unit applied after it", func(ctx SpecContext) {
		follow(ctx, repository.ServeHTTPS(nil), "")
		p := MustSucceed(svc.Prepare(ctx))
		setCommit(ctx, commit.Commit{Hash: hashA})
		Expect(attachPrepared(ctx, createRange(ctx), p)).To(HaveExactElements(
			commitMissing(nil, hashA, meanwhile),
		))
	})
})
