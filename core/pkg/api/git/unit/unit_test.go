// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package unit_test

import (
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	apiunit "github.com/synnaxlabs/synnax/pkg/api/git/unit"
	. "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/commit"
	"github.com/synnaxlabs/synnax/pkg/service/git"
	"github.com/synnaxlabs/synnax/pkg/service/git/remote"
	"github.com/synnaxlabs/synnax/pkg/service/git/unit"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/synnax/pkg/service/tls"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("ServiceConfig", func() {
	It("Should refuse a config with no unit service", func() {
		Expect(apiunit.NewService()).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("unit: must be non-nil")),
		))
	})

	It("Should keep the receiver's service when the other's is nil", func() {
		cfg := apiunit.ServiceConfig{Unit: &unit.Service{}}
		Expect(cfg.Override(apiunit.ServiceConfig{}).Unit).To(BeIdenticalTo(cfg.Unit))
	})
})

var _ = Describe("Retrieve", func() {
	It("Should leave out a project that the subject cannot retrieve", func(
		ctx SpecContext,
	) {
		open, hidden := project.Project{Name: "bf_03"}, project.Project{Name: "bf_04"}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			token := secret.Secret{Variant: secret.StoredSecret{
				Base: secret.Base{Name: uuid.New().String()},
			}}
			if err := svc.Secret.NewWriter(tx).
				Create(ctx, &token, []byte("token")); err != nil {
				return err
			}
			if err := svc.GitRemote.NewWriter(tx).Create(ctx, &remote.Remote{
				URL:    "https://127.0.0.1:9/fridge/rig.git",
				Branch: "main",
				Auth: remote.Auth{Variant: remote.TokenAuth{
					TLS: tls.TLS{ServerTrust: tls.ServerTrust{
						Variant: tls.SystemRootsServerTrust{},
					}},
					Username: "rig",
					Token:    token.Base().Key,
				}},
			}); err != nil {
				return err
			}
			w := svc.Git.NewWriter(tx)
			head, err := w.Commit(ctx, "main", git.Change{
				Author:  git.Author{Name: "Ana Ruiz"},
				Message: "Add the stands",
				Files: map[string]string{
					"projects/bf_03/project.json": "{}",
					"projects/bf_04/project.json": "{}",
				},
			})
			if err != nil {
				return err
			}
			if err = w.Follow(ctx, "main", "", head); err != nil {
				return err
			}
			commits := svc.Commit.NewWriter(tx)
			for _, p := range []*project.Project{&open, &hidden} {
				if err = svc.Project.NewWriter(tx).Create(ctx, p); err != nil {
					return err
				}
				if err = commits.Set(ctx, &commit.Commit{
					Project: &p.Key, Hash: head, Path: "projects/" + p.Name,
				}); err != nil {
					return err
				}
			}
			return commits.Set(ctx, &commit.Commit{Hash: head})
		})).To(Succeed())
		units := MustOpen(unit.OpenService(unit.ServiceConfig{
			DB: db, Git: svc.Git, Remote: svc.GitRemote, Commit: svc.Commit,
		}))
		StartRun(units.Run)
		apiSvc := MustSucceed(apiunit.NewService(apiunit.ServiceConfig{Unit: units}))
		retrieve := apiSvc.RetrieveHandler(NewBinder(db, svc))
		u := CreateUser(ctx, db, svc)
		current := unit.State{Variant: unit.CurrentState{}}
		Expect(retrieve(AuthedCtx(ctx, u), apiunit.RetrieveRequest{})).To(HaveField(
			"Units", Equal([]unit.Unit{{State: current}}),
		))
		GrantRetrieve(ctx, db, svc, u, open.ResourceID())
		Expect(retrieve(AuthedCtx(ctx, u), apiunit.RetrieveRequest{})).To(HaveField(
			"Units", ConsistOf(
				unit.Unit{State: current},
				unit.Unit{Project: &open.Key, State: current},
			),
		))
	})

	It("Should hold up no write while it waits for the first compare", func(
		ctx SpecContext,
	) {
		units := MustOpen(unit.OpenService(unit.ServiceConfig{
			DB: db, Git: svc.Git, Remote: svc.GitRemote, Commit: svc.Commit,
		}))
		apiSvc := MustSucceed(apiunit.NewService(apiunit.ServiceConfig{Unit: units}))
		retrieve := apiSvc.RetrieveHandler(NewBinder(db, svc))
		u := CreateUser(ctx, db, svc)
		answered, wrote := make(chan error, 1), make(chan error, 1)
		go func() {
			_, err := retrieve(AuthedCtx(ctx, u), apiunit.RetrieveRequest{})
			answered <- err
		}()
		Consistently(answered, 50*time.Millisecond).ShouldNot(Receive())
		go func() {
			wrote <- db.WithTx(ctx, func(gorp.Tx) error { return nil })
		}()
		Eventually(wrote).Should(Receive(Succeed()))
		StartRun(units.Run)
		Eventually(answered).Should(Receive(Succeed()))
	})
})
