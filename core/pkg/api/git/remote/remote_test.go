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
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	apiremote "github.com/synnaxlabs/synnax/pkg/api/git/remote"
	. "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/git"
	"github.com/synnaxlabs/synnax/pkg/service/git/remote"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/synnax/pkg/service/tls"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/filter"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("ServiceConfig", func() {
	It("Should refuse a config with no remote service", func() {
		Expect(apiremote.NewService()).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("remote: must be non-nil")),
		))
	})

	It("Should keep the receiver's service when the other's is nil", func() {
		cfg := apiremote.ServiceConfig{Remote: &remote.Service{}}
		Expect(cfg.Override(apiremote.ServiceConfig{}).Remote).
			To(BeIdenticalTo(cfg.Remote))
	})
})

var _ = Describe("Routes", func() {
	var (
		u       user.User
		remotes = resource.ID{Type: resource.TypeGitRemote}
		secrets = resource.ID{Type: resource.TypeSecret}
	)
	BeforeEach(func(ctx SpecContext) { u = CreateUser(ctx, db, svc) })

	// newRemote returns a remote that no fetch can reach.
	newRemote := func(ctx context.Context) remote.Remote {
		GinkgoHelper()
		s := secret.Secret{Variant: secret.StoredSecret{
			Base: secret.Base{Name: uuid.New().String()},
		}}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Secret.NewWriter(tx).Create(ctx, &s, []byte("token"))
		})).To(Succeed())
		return remote.Remote{
			Key:    uuid.New(),
			URL:    "https://127.0.0.1:9/fridge/rig.git",
			Branch: "main",
			Auth: remote.Auth{Variant: remote.TokenAuth{
				TLS: tls.TLS{ServerTrust: tls.ServerTrust{
					Variant: tls.SystemRootsServerTrust{},
				}},
				Username: "rig",
				Token:    s.Base().Key,
			}},
		}
	}
	remove := func(key remote.Key) {
		DeferCleanup(func(ctx SpecContext) {
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.GitRemote.NewWriter(tx).Delete(ctx, key)
			})).To(Succeed())
		})
	}
	store := func(ctx context.Context) remote.Remote {
		GinkgoHelper()
		r := newRemote(ctx)
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.GitRemote.NewWriter(tx).Create(ctx, &r)
		})).To(Succeed())
		remove(r.Key)
		return r
	}
	// follow stores a branch as the first fetch of a remote does.
	follow := func(ctx context.Context) {
		GinkgoHelper()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			w := svc.Git.NewWriter(tx)
			hash, err := w.Commit(ctx, "main", git.Change{
				Author:  git.Author{Name: "Ana Ruiz"},
				Message: "Add the fridge",
				Files:   map[string]string{"channels.json": "{}"},
			})
			if err != nil {
				return err
			}
			return w.Follow(ctx, "main", "", hash)
		})).To(Succeed())
		Expect(svc.Git.NewReader(db).Heads(ctx)).To(HaveLen(2))
	}
	stored := func(ctx context.Context, key remote.Key) (remote.Remote, error) {
		var r remote.Remote
		err := svc.GitRemote.NewRetrieve().
			Where(remote.MatchKeys(key)).
			Entry(&r).
			Exec(ctx, db)
		return r, err
	}

	Describe("Create", func() {
		It("Should store the remote when create is granted", func(ctx SpecContext) {
			grant(ctx, access.ActionCreate, u.ResourceID(), remotes)
			grant(ctx, access.ActionRetrieve, u.ResourceID(), secrets)
			r := newRemote(ctx)
			remove(r.Key)
			res := MustSucceed(create(AuthedCtx(ctx, u), apiremote.CreateRequest{
				Remotes: []remote.Remote{r},
			}))
			Expect(res.Remotes).To(Equal([]remote.Remote{r}))
			Expect(stored(ctx, r.Key)).To(Equal(r))
		})

		It("Should store none of two remotes", func(ctx SpecContext) {
			grant(ctx, access.ActionCreate, u.ResourceID(), remotes)
			first, second := newRemote(ctx), newRemote(ctx)
			Expect(create(AuthedCtx(ctx, u), apiremote.CreateRequest{
				Remotes: []remote.Remote{first, second},
			})).Error().To(MatchError(validate.ErrValidation))
			Expect(stored(ctx, first.Key)).Error().To(MatchError(query.ErrNotFound))
		})

		It("Should return the same remote for a retry", func(ctx SpecContext) {
			grant(ctx, access.ActionCreate, u.ResourceID(), remotes)
			grant(ctx, access.ActionRetrieve, u.ResourceID(), remotes, secrets)
			req := apiremote.CreateRequest{Remotes: []remote.Remote{newRemote(ctx)}}
			remove(req.Remotes[0].Key)
			keyed := KeyedCtx(AuthedCtx(ctx, u), uuid.New().String())
			first := MustSucceed(create(keyed, req))
			Expect(create(keyed, req)).To(Equal(first))
		})

		It("Should refuse the remote when create is not granted", func(
			ctx SpecContext,
		) {
			r := newRemote(ctx)
			Expect(create(AuthedCtx(ctx, u), apiremote.CreateRequest{
				Remotes: []remote.Remote{r},
			})).Error().To(Denied(u, access.ActionCreate, r.ResourceID()))
			Expect(stored(ctx, r.Key)).Error().To(MatchError(query.ErrNotFound))
		})

		It("Should refuse a secret that the subject cannot retrieve", func(
			ctx SpecContext,
		) {
			grant(ctx, access.ActionCreate, u.ResourceID(), remotes)
			r := newRemote(ctx)
			auth, ok := r.Auth.Variant.(remote.TokenAuth)
			Expect(ok).To(BeTrue())
			Expect(create(AuthedCtx(ctx, u), apiremote.CreateRequest{
				Remotes: []remote.Remote{r},
			})).Error().To(Denied(u, access.ActionRetrieve, secret.ResourceID(auth.Token)))
			Expect(stored(ctx, r.Key)).Error().To(MatchError(query.ErrNotFound))
		})
	})

	Describe("Retrieve", func() {
		It("Should return the remote that the subject can retrieve", func(
			ctx SpecContext,
		) {
			r := store(ctx)
			grant(ctx, access.ActionRetrieve, u.ResourceID(), remotes)
			for _, req := range []apiremote.RetrieveRequest{
				{},
				{Where: &remote.Where{Key: &filter.Set[remote.Key]{Eq: &r.Key}}},
				{SearchTerm: "fridge"},
			} {
				res := MustSucceed(retrieve(AuthedCtx(ctx, u), req))
				Expect(res.Remotes).To(Equal([]remote.Remote{r}))
			}
		})

		It("Should leave out a remote that the subject cannot retrieve", func(
			ctx SpecContext,
		) {
			store(ctx)
			res := MustSucceed(
				retrieve(AuthedCtx(ctx, u), apiremote.RetrieveRequest{}),
			)
			Expect(res.Remotes).To(BeEmpty())
		})

		It("Should refuse a key that the subject cannot retrieve", func(
			ctx SpecContext,
		) {
			r := store(ctx)
			Expect(retrieve(AuthedCtx(ctx, u), apiremote.RetrieveRequest{
				Where: &remote.Where{Key: &filter.Set[remote.Key]{Eq: &r.Key}},
			})).Error().To(Denied(u, access.ActionRetrieve, r.ResourceID()))
		})
	})

	Describe("Dispatch", func() {
		actions := []remote.Action{remote.NewSetAction(remote.SetPayload{
			Path:  []string{"folder"},
			Value: "synnax",
		})}

		It("Should apply the actions when update is granted", func(ctx SpecContext) {
			r := store(ctx)
			grant(ctx, access.ActionUpdate, u.ResourceID(), r.ResourceID())
			MustSucceed(dispatch(AuthedCtx(ctx, u), apiremote.DispatchRequest{
				Key:     r.Key,
				Actions: actions,
			}))
			Expect(MustSucceed(stored(ctx, r.Key)).Folder).To(Equal("synnax"))
		})

		It("Should forget the branches of the old address", func(ctx SpecContext) {
			r := store(ctx)
			follow(ctx)
			grant(ctx, access.ActionUpdate, u.ResourceID(), r.ResourceID())
			MustSucceed(dispatch(AuthedCtx(ctx, u), apiremote.DispatchRequest{
				Key: r.Key,
				Actions: []remote.Action{remote.NewSetAction(remote.SetPayload{
					Path:  []string{"url"},
					Value: "https://127.0.0.1:9/fridge/stand.git",
				})},
			}))
			Expect(svc.Git.NewReader(db).Heads(ctx)).To(BeEmpty())
		})

		It("Should refuse the actions when update is not granted", func(
			ctx SpecContext,
		) {
			r := store(ctx)
			Expect(dispatch(AuthedCtx(ctx, u), apiremote.DispatchRequest{
				Key:     r.Key,
				Actions: actions,
			})).Error().To(Denied(u, access.ActionUpdate, r.ResourceID()))
			Expect(stored(ctx, r.Key)).To(Equal(r))
		})
	})

	Describe("Delete", func() {
		It("Should delete the remote when delete is granted", func(ctx SpecContext) {
			r := store(ctx)
			grant(ctx, access.ActionDelete, u.ResourceID(), r.ResourceID())
			MustSucceed(del(AuthedCtx(ctx, u), apiremote.DeleteRequest{
				Keys: []remote.Key{r.Key},
			}))
			Expect(stored(ctx, r.Key)).Error().To(MatchError(query.ErrNotFound))
		})

		It("Should delete a remote that the Core fetched", func(ctx SpecContext) {
			r := store(ctx)
			follow(ctx)
			grant(ctx, access.ActionDelete, u.ResourceID(), r.ResourceID())
			MustSucceed(del(AuthedCtx(ctx, u), apiremote.DeleteRequest{
				Keys: []remote.Key{r.Key},
			}))
			Expect(svc.Git.NewReader(db).Heads(ctx)).To(BeEmpty())
		})

		It("Should refuse the delete when it is not granted", func(ctx SpecContext) {
			r := store(ctx)
			Expect(del(AuthedCtx(ctx, u), apiremote.DeleteRequest{
				Keys: []remote.Key{r.Key},
			})).Error().To(Denied(u, access.ActionDelete, r.ResourceID()))
			Expect(stored(ctx, r.Key)).To(Equal(r))
		})
	})
})
