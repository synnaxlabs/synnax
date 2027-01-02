// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package unit_test

import (
	"cmp"
	"context"
	"net"
	"slices"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	apiunit "github.com/synnaxlabs/synnax/pkg/api/git/unit"
	. "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/commit"
	"github.com/synnaxlabs/synnax/pkg/service/git/remote"
	"github.com/synnaxlabs/synnax/pkg/service/git/unit"
	"github.com/synnaxlabs/synnax/pkg/service/log"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/text"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/defaults"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("ServiceConfig", func() {
	It("Should refuse a config with no services", func() {
		Expect(apiunit.NewService()).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("db: must be non-nil")),
			MatchError(ContainSubstring("unit: must be non-nil")),
			MatchError(ContainSubstring("remote: must be non-nil")),
			MatchError(ContainSubstring("commit: must be non-nil")),
		))
	})

	It("Should keep the receiver's services when the other's are nil", func() {
		cfg := apiunit.ServiceConfig{
			DB:     &gorp.DB{},
			Unit:   &unit.Service{},
			Remote: &remote.Service{},
			Commit: &commit.Service{},
		}
		kept := cfg.Override(apiunit.ServiceConfig{})
		Expect(kept.DB).To(BeIdenticalTo(cfg.DB))
		Expect(kept.Unit).To(BeIdenticalTo(cfg.Unit))
		Expect(kept.Remote).To(BeIdenticalTo(cfg.Remote))
		Expect(kept.Commit).To(BeIdenticalTo(cfg.Commit))
	})
})

var _ = Describe("Retrieve", func() {
	It("Should leave out a project that the subject cannot retrieve", func(
		ctx SpecContext,
	) {
		head := fetch(ctx, createRemote(ctx), map[string]string{
			"projects/bf_03/project.json": "{}",
			"projects/bf_04/project.json": "{}",
		})
		open, hidden := project.Project{Name: "bf_03"}, project.Project{Name: "bf_04"}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			commits := svc.Commit.NewWriter(tx)
			for _, p := range []*project.Project{&open, &hidden} {
				if err := svc.Project.NewWriter(tx).Create(ctx, p); err != nil {
					return err
				}
				if err := commits.Set(ctx, &commit.Commit{
					Project: &p.Key, Hash: head, Path: "projects/" + p.Name,
				}); err != nil {
					return err
				}
			}
			return commits.Set(ctx, &commit.Commit{Hash: head})
		})).To(Succeed())
		units := openUnits()
		StartRun(units.Run)
		retrieve := newService(units).RetrieveHandler(NewBinder(db, svc))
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
		retrieve := newService(units).RetrieveHandler(NewBinder(db, svc))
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

var _ = Describe("Changes", func() {
	var changes func(
		context.Context, apiunit.ChangesRequest,
	) (apiunit.ChangesResponse, error)
	BeforeEach(func() {
		changes = newService(openUnits()).ChangesHandler(NewBinder(db, svc))
	})

	It("Should list only what the subject can retrieve", func(ctx SpecContext) {
		fetch(ctx, createRemote(ctx), map[string]string{"README.md": "The stands"})
		u, p := CreateUser(ctx, db, svc), createProject(ctx)
		// Every subject can retrieve the built-in text styles.
		builtins := unit.Changes{Files: lo.Map(
			text.Builtins(),
			func(s text.Style, _ int) unit.FileChange {
				return unit.FileChange{
					Path:    "text-styles/" + strings.ToLower(s.Name) + ".json",
					Kind:    unit.ChangeKindAdded,
					Records: []resource.ID{text.ResourceID(s.Key)},
				}
			},
		)}
		slices.SortFunc(builtins.Files, func(a, b unit.FileChange) int {
			return cmp.Compare(a.Path, b.Path)
		})
		Expect(changes(AuthedCtx(ctx, u), apiunit.ChangesRequest{})).
			To(HaveField("Units", Equal([]unit.Changes{builtins})))
		GrantRetrieve(ctx, db, svc, u, p.ResourceID())
		Expect(changes(AuthedCtx(ctx, u), apiunit.ChangesRequest{})).To(HaveField(
			"Units", Equal([]unit.Changes{builtins, {
				Project: &p.Key,
				Files: []unit.FileChange{{
					Path:    "projects/" + p.Name + "/project.json",
					Kind:    unit.ChangeKindAdded,
					Records: []resource.ID{p.ResourceID()},
				}},
			}}),
		))
	})

	It("Should return an error when the Core has no remote", func(ctx SpecContext) {
		u := CreateUser(ctx, db, svc)
		Expect(changes(AuthedCtx(ctx, u), apiunit.ChangesRequest{})).Error().
			To(MatchError(query.ErrNotFound))
	})
})

var _ = Describe("Commit", func() {
	var (
		commitUnit func(
			context.Context, apiunit.CommitRequest,
		) (apiunit.CommitResponse, error)
		u   user.User
		p   project.Project
		req apiunit.CommitRequest
	)
	BeforeEach(func(ctx SpecContext) {
		commitUnit = newService(openUnits()).CommitHandler(NewBinder(db, svc))
		u, p = CreateUser(ctx, db, svc), createProject(ctx)
		req = apiunit.CommitRequest{Project: &p.Key, Message: "Add the stand"}
	})
	// allow grants u what a commit of p needs: action on its commit record, and the
	// retrieve of p and of records.
	allow := func(ctx context.Context, action access.Action, records ...resource.ID) {
		GinkgoHelper()
		id := commit.UnitResourceID(&p.Key)
		Grant(ctx, db, svc, u, []access.Action{action}, id)
		GrantRetrieve(ctx, db, svc, u, append(records, p.ResourceID())...)
	}

	It("Should commit as the subject", func(ctx SpecContext) {
		r := createRemote(ctx)
		head := fetch(ctx, r, map[string]string{"README.md": "The stands"})
		allow(ctx, access.ActionCreate)
		hash := MustSucceed(commitUnit(AuthedCtx(ctx, u), req)).Commit
		reader := svc.Git.NewReader(db)
		Expect(reader.Head(ctx, r.Branch)).To(Equal(hash))
		Expect(reader.RemoteHead(ctx, r.Branch)).To(Equal(head))
		Expect(reader.Retrieve(ctx, hash)).To(SatisfyAll(
			HaveField("Message", "Add the stand"),
			HaveField("Author.Name", u.Name),
		))
		Expect(reader.Files(ctx, hash, "")).To(SatisfyAll(
			HaveKey("README.md"), HaveKey("projects/"+p.Name+"/project.json"),
		))
	})

	It("Should need the create of the commit record for the first commit", func(
		ctx SpecContext,
	) {
		fetch(ctx, createRemote(ctx), map[string]string{"README.md": "The stands"})
		allow(ctx, access.ActionUpdate)
		Expect(commitUnit(AuthedCtx(ctx, u), req)).Error().To(
			Denied(u, access.ActionCreate, commit.UnitResourceID(&p.Key)),
		)
	})

	It("Should need the update of a commit record that the unit has", func(
		ctx SpecContext,
	) {
		head := fetch(ctx, createRemote(ctx), map[string]string{
			"README.md": "The stands",
		})
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Commit.NewWriter(tx).Set(ctx, &commit.Commit{
				Project: &p.Key, Hash: head, Path: "projects/" + p.Name,
			})
		})).To(Succeed())
		allow(ctx, access.ActionCreate)
		Expect(commitUnit(AuthedCtx(ctx, u), req)).Error().To(
			Denied(u, access.ActionUpdate, commit.UnitResourceID(&p.Key)),
		)
		allow(ctx, access.ActionUpdate)
		Expect(commitUnit(AuthedCtx(ctx, u), req)).ToNot(HaveField("Commit", head))
	})

	It("Should refuse a record that the subject cannot retrieve", func(
		ctx SpecContext,
	) {
		fetch(ctx, createRemote(ctx), map[string]string{"README.md": "The stands"})
		events := defaults.Fill(log.Log{Name: "Events", Project: &p.Key})
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Log.NewWriter(tx).Create(ctx, &events)
		})).To(Succeed())
		allow(ctx, access.ActionCreate)
		Expect(commitUnit(AuthedCtx(ctx, u), req)).Error().
			To(Denied(u, access.ActionRetrieve, events.ResourceID()))
	})

	It("Should not name a hidden record that a file links to", func(ctx SpecContext) {
		fetch(ctx, createRemote(ctx), map[string]string{"README.md": "The stands"})
		hidden := channel.Channel{
			Name: "site_pressure", DataType: telem.Float32T, Virtual: true,
		}
		out := channel.Channel{
			Name: "doubled", DataType: telem.Float32T, Virtual: true, Project: &p.Key,
		}
		calc := calculation.Calculation{Expression: "return site_pressure * 2"}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			w := svc.Channel.NewWriter(tx)
			if err := w.Create(ctx, &hidden); err != nil {
				return err
			}
			if err := w.Create(ctx, &out); err != nil {
				return err
			}
			calc.Output = out.Key()
			return svc.Calculation.NewWriter(tx).Create(ctx, &calc)
		})).To(Succeed())
		allow(
			ctx,
			access.ActionCreate,
			channel.ResourceID(out.Key()),
			calculation.ResourceID(calc.Key),
		)
		Expect(commitUnit(AuthedCtx(ctx, u), req)).Error().To(SatisfyAll(
			MatchError(access.ErrDenied),
			MatchError(ContainSubstring(
				"cannot read "+calculation.ResourceID(calc.Key).String(),
			)),
			MatchError(ContainSubstring("a record that it cannot retrieve")),
			Not(MatchError(ContainSubstring(hidden.Key().String()))),
			Not(MatchError(ContainSubstring(hidden.Name))),
		))
		GrantRetrieve(ctx, db, svc, u, channel.ResourceID(hidden.Key()))
		Expect(commitUnit(AuthedCtx(ctx, u), req)).
			To(HaveField("Commit", Not(BeEmpty())))
	})

	It("Should refuse a project that the subject cannot retrieve", func(
		ctx SpecContext,
	) {
		fetch(ctx, createRemote(ctx), map[string]string{"README.md": "The stands"})
		Grant(ctx, db, svc, u, Writes(), commit.UnitResourceID(&p.Key))
		Expect(commitUnit(AuthedCtx(ctx, u), req)).Error().
			To(Denied(u, access.ActionRetrieve, p.ResourceID()))
	})

	It("Should refuse a subject that is not a user", func(ctx SpecContext) {
		createRemote(ctx)
		rack := resource.ID{Type: resource.TypeRack, Key: "65537"}
		Expect(commitUnit(SubjectCtx(ctx, rack), req)).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("a rack cannot commit or push to Git")),
		))
	})

	It("Should return an error when the Core has no remote", func(ctx SpecContext) {
		allow(ctx, access.ActionCreate)
		Expect(commitUnit(AuthedCtx(ctx, u), req)).Error().
			To(MatchError(query.ErrNotFound))
	})
})

var _ = DescribeTable("Should hold up no write while it waits for the host",
	func(
		ctx SpecContext, call func(context.Context, *apiunit.Service, project.Key) error,
	) {
		// The host takes connections and does not answer.
		host := MustSucceed(new(net.ListenConfig).Listen(ctx, "tcp", "127.0.0.1:0"))
		createRemoteOn(ctx, host.Addr().String())
		u, p := CreateUser(ctx, db, svc), createProject(ctx)
		GrantRetrieve(ctx, db, svc, u, p.ResourceID())
		answered, wrote := make(chan error, 1), make(chan error, 1)
		go func() {
			answered <- call(AuthedCtx(ctx, u), newService(openUnits()), p.Key)
		}()
		c := MustSucceed(host.Accept())
		go func() {
			wrote <- db.WithTx(ctx, func(gorp.Tx) error { return nil })
		}()
		Eventually(ctx, wrote).Should(Receive(Succeed()))
		Expect(answered).ToNot(Receive())
		Expect(host.Close()).To(Succeed())
		Expect(c.Close()).To(Succeed())
		Eventually(ctx, answered).
			Should(Receive(MatchError(ContainSubstring(host.Addr().String()))))
	},
	Entry("a list of the changes", func(
		ctx context.Context, s *apiunit.Service, _ project.Key,
	) error {
		_, err := s.ChangesHandler(NewBinder(db, svc))(ctx, apiunit.ChangesRequest{})
		return err
	}),
	Entry("a commit", func(
		ctx context.Context, s *apiunit.Service, p project.Key,
	) error {
		_, err := s.CommitHandler(NewBinder(db, svc))(
			ctx, apiunit.CommitRequest{Project: &p, Message: "Add the stand"},
		)
		return err
	}),
)

var _ = Describe("Push", func() {
	var push func(context.Context, apiunit.PushRequest) (apiunit.PushResponse, error)
	BeforeEach(func() {
		push = newService(openUnits()).PushHandler(NewBinder(db, svc))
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
				MatchError(ContainSubstring("a rack cannot commit or push to Git")),
			))
	})

	It("Should return an error when the Core has no remote", func(ctx SpecContext) {
		u := CreateUser(ctx, db, svc)
		Expect(push(AuthedCtx(ctx, u), apiunit.PushRequest{})).Error().
			To(MatchError(query.ErrNotFound))
	})
})
