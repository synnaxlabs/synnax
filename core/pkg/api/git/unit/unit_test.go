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
	"context"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	apiunit "github.com/synnaxlabs/synnax/pkg/api/git/unit"
	. "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/commit"
	"github.com/synnaxlabs/synnax/pkg/service/git"
	"github.com/synnaxlabs/synnax/pkg/service/git/remote"
	"github.com/synnaxlabs/synnax/pkg/service/git/unit"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("ServiceConfig", func() {
	It("Should refuse a config with no services", func() {
		Expect(apiunit.NewService()).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("unit: must be non-nil")),
			MatchError(ContainSubstring("remote: must be non-nil")),
		))
	})

	It("Should keep the receiver's services when the other's are nil", func() {
		cfg := apiunit.ServiceConfig{Unit: &unit.Service{}, Remote: &remote.Service{}}
		kept := cfg.Override(apiunit.ServiceConfig{})
		Expect(kept.Unit).To(BeIdenticalTo(cfg.Unit))
		Expect(kept.Remote).To(BeIdenticalTo(cfg.Remote))
	})
})

var _ = Describe("Retrieve", func() {
	It("Should leave out a project that the subject cannot retrieve", func(
		ctx SpecContext,
	) {
		createRemote(ctx)
		open, hidden := project.Project{Name: "bf_03"}, project.Project{Name: "bf_04"}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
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
		units := openUnits()
		StartRun(units.Run)
		apiSvc := MustSucceed(apiunit.NewService(
			apiunit.ServiceConfig{Unit: units, Remote: svc.GitRemote},
		))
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
		units := openUnits()
		apiSvc := MustSucceed(apiunit.NewService(
			apiunit.ServiceConfig{Unit: units, Remote: svc.GitRemote},
		))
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

var _ = Describe("Push", func() {
	var push func(context.Context, apiunit.PushRequest) (apiunit.PushResponse, error)
	BeforeEach(func() {
		push = MustSucceed(apiunit.NewService(apiunit.ServiceConfig{
			Unit: openUnits(), Remote: svc.GitRemote,
		})).PushHandler(NewBinder(db, svc))
	})

	It("Should push as a user that can update the remote", func(ctx SpecContext) {
		r, u := createRemote(ctx), CreateUser(ctx, db, svc)
		Grant(ctx, db, svc, u, []access.Action{access.ActionUpdate}, r.ResourceID())
		// The error of the host shows that the push began.
		Expect(push(AuthedCtx(ctx, u), apiunit.PushRequest{})).Error().
			To(MatchError(ContainSubstring("127.0.0.1:9")))
	})

	It("Should refuse a user that can only retrieve the remote", func(
		ctx SpecContext,
	) {
		r, u := createRemote(ctx), CreateUser(ctx, db, svc)
		GrantRetrieve(ctx, db, svc, u, r.ResourceID())
		Expect(push(AuthedCtx(ctx, u), apiunit.PushRequest{})).Error().To(SatisfyAll(
			MatchError(access.ErrDenied),
			MatchError(ContainSubstring(r.Key.String())),
		))
	})

	It("Should refuse a subject that is not a user", func(ctx SpecContext) {
		createRemote(ctx)
		rack := resource.ID{Type: resource.TypeRack, Key: "65537"}
		Expect(push(SubjectCtx(ctx, rack), apiunit.PushRequest{})).Error().
			To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("a rack cannot push to Git")),
			))
	})

	It("Should return an error when the Core has no remote", func(ctx SpecContext) {
		u := CreateUser(ctx, db, svc)
		Expect(push(AuthedCtx(ctx, u), apiunit.PushRequest{})).Error().
			To(MatchError(query.ErrNotFound))
	})
})
