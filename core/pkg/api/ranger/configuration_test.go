// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package ranger_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	apiranger "github.com/synnaxlabs/synnax/pkg/api/ranger"
	. "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	. "github.com/synnaxlabs/synnax/pkg/service/actions/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/commit"
	"github.com/synnaxlabs/synnax/pkg/service/git/remote"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/ranger"
	"github.com/synnaxlabs/synnax/pkg/service/ranger/configuration"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/synnax/pkg/service/tls"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/filter"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("AttachConfiguration", func() {
	const hash = "3b4fcf4924f0c1d2e3f405162738495a6b7c8d9e"
	var (
		r ranger.Range
		u user.User
		// stand3 has applied a commit, and fridge has applied none.
		stand3, fridge project.Key
	)
	createProject := func(ctx SpecContext) project.Key {
		GinkgoHelper()
		p := project.Project{Name: uuid.New().String()}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Project.NewWriter(tx).Create(ctx, &p)
		})).To(Succeed())
		DeferCleanup(func(ctx SpecContext) {
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Project.NewWriter(tx).Delete(ctx, p.Key)
			})).To(Succeed())
		})
		return p.Key
	}
	setCommit := func(ctx SpecContext) {
		GinkgoHelper()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Commit.NewWriter(tx).Set(ctx, &commit.Commit{
				Project: &stand3,
				Hash:    hash,
				Path:    "projects/stand_3",
			})
		})).To(Succeed())
	}
	// followRepository makes the Core follow a repository until the spec ends.
	followRepository := func(ctx SpecContext) {
		GinkgoHelper()
		token := secret.Secret{Variant: secret.StoredSecret{
			Base: secret.Base{Name: uuid.New().String()},
		}}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Secret.NewWriter(tx).Create(ctx, &token, []byte("token"))
		})).To(Succeed())
		followed := remote.Remote{
			URL:    "https://127.0.0.1:9/fridge/rig.git",
			Branch: "main",
			Auth: remote.Auth{Variant: remote.TokenAuth{
				TLS: tls.TLS{ServerTrust: tls.ServerTrust{
					Variant: tls.SystemRootsServerTrust{},
				}},
				Username: "rig",
				Token:    token.Base().Key,
			}},
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.GitRemote.NewWriter(tx).Create(ctx, &followed)
		})).To(Succeed())
		DeferCleanup(func(ctx SpecContext) {
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.GitRemote.NewWriter(tx).Delete(ctx, followed.Key)
			})).To(Succeed())
		})
	}
	request := func() apiranger.AttachConfigurationRequest {
		return apiranger.AttachConfigurationRequest{Key: r.Key}
	}
	stand3Commit := func() ranger.UnitCommit {
		return ranger.UnitCommit{
			Project: &stand3,
			Hash:    hash,
			Path:    "projects/stand_3",
		}
	}
	noCommit := func(p *project.Key) ranger.AttachWarning {
		return ranger.AttachWarning{Variant: ranger.NoCommitAttachWarning{Project: p}}
	}
	BeforeEach(func(ctx SpecContext) {
		r, u = createRange(ctx), CreateUser(ctx, db, svc)
		stand3, fridge = createProject(ctx), createProject(ctx)
	})

	It("Should return the range and a warning for each unit with no commit", func(
		ctx SpecContext,
	) {
		setCommit(ctx)
		grant(ctx, access.ActionUpdate, u.ResourceID(), r.ResourceID())
		grant(
			ctx,
			access.ActionRetrieve,
			u.ResourceID(),
			project.ResourceID(stand3),
			project.ResourceID(fridge),
		)
		res := MustSucceed(attach(AuthedCtx(ctx, u), request()))
		Expect(res.Range.Key).To(Equal(r.Key))
		Expect(res.Range.Configuration.Commits).To(Equal([]ranger.UnitCommit{
			stand3Commit(),
		}))
		Expect(res.Warnings).To(ConsistOf(noCommit(nil), noCommit(&fridge)))
	})

	It("Should record every unit and return only those that the subject can retrieve",
		func(ctx SpecContext) {
			setCommit(ctx)
			grant(ctx, access.ActionUpdate, u.ResourceID(), r.ResourceID())
			res := MustSucceed(attach(AuthedCtx(ctx, u), request()))
			Expect(res.Range.Configuration.Commits).To(BeEmpty())
			Expect(res.Warnings).To(ConsistOf(noCommit(nil)))
			Expect(retrieveRange(ctx, r.Key).Configuration.Commits).
				To(Equal([]ranger.UnitCommit{stand3Commit()}))
		},
	)

	DescribeTable(
		"Should show a commit in a read only with retrieve on its project",
		func(ctx SpecContext, granted bool) {
			setCommit(ctx)
			grant(ctx, access.ActionUpdate, u.ResourceID(), r.ResourceID())
			MustSucceed(attach(AuthedCtx(ctx, u), request()))
			grant(ctx, access.ActionRetrieve, u.ResourceID(), r.ResourceID())
			expected := []ranger.UnitCommit{}
			if granted {
				grant(
					ctx,
					access.ActionRetrieve,
					u.ResourceID(),
					project.ResourceID(stand3),
				)
				expected = append(expected, stand3Commit())
			}
			res := MustSucceed(retrieve(
				AuthedCtx(ctx, u),
				apiranger.RetrieveRequest{Where: &ranger.Where{
					Key: &filter.Set[ranger.Key]{Eq: &r.Key},
				}},
			))
			Expect(res.Ranges).To(HaveLen(1))
			Expect(res.Ranges[0].Configuration.Commits).To(Equal(expected))
		},
		Entry("granted", true),
		Entry("denied", false),
	)

	It("Should read a commit whose project is deleted", func(ctx SpecContext) {
		setCommit(ctx)
		grant(ctx, access.ActionUpdate, u.ResourceID(), r.ResourceID())
		grant(
			ctx,
			access.ActionRetrieve,
			u.ResourceID(),
			r.ResourceID(),
			resource.ID{Type: resource.TypeProject},
		)
		MustSucceed(attach(AuthedCtx(ctx, u), request()))
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Project.NewWriter(tx).Delete(ctx, stand3)
		})).To(Succeed())
		res := MustSucceed(retrieve(
			AuthedCtx(ctx, u),
			apiranger.RetrieveRequest{Where: &ranger.Where{
				Key: &filter.Set[ranger.Key]{Eq: &r.Key},
			}},
		))
		Expect(res.Ranges).To(HaveLen(1))
		Expect(res.Ranges[0].Configuration.Commits).To(Equal([]ranger.UnitCommit{
			stand3Commit(),
		}))
	})

	It("Should broadcast the attach", func(ctx SpecContext) {
		setCommit(ctx)
		grant(ctx, access.ActionUpdate, u.ResourceID(), r.ResourceID())
		rec := &Recorder[ranger.Key, ranger.Action]{}
		DeferCleanup(svc.Ranger.OnAction(rec.Record))
		MustSucceed(attach(AuthedCtx(ctx, u), request()))
		frames := rec.Snapshot()
		Expect(frames).To(HaveLen(1))
		Expect(frames[0].Key).To(Equal(r.Key))
	})

	It("Should deny an attach without update on the range", func(ctx SpecContext) {
		setCommit(ctx)
		grant(ctx, access.ActionRetrieve, u.ResourceID(), r.ResourceID())
		Expect(attach(AuthedCtx(ctx, u), request())).Error().
			To(Denied(u, access.ActionUpdate, r.ResourceID()))
		Expect(retrieveRange(ctx, r.Key).Configuration).To(BeNil())
	})

	It("Should warn of a missing commit only with retrieve on its project", func(
		ctx SpecContext,
	) {
		followRepository(ctx)
		setCommit(ctx)
		grant(ctx, access.ActionUpdate, u.ResourceID(), r.ResourceID())
		// With nothing prepared, the Core holds no commit.
		attachUnprepared := func() []ranger.AttachWarning {
			GinkgoHelper()
			var res apiranger.AttachConfigurationResponse
			Expect(db.WithTx(ctx, func(tx gorp.Tx) (err error) {
				res, err = apiSvc.AttachConfiguration(
					AuthedCtx(ctx, u), tx, request(), configuration.Prepared{},
				)
				return err
			})).To(Succeed())
			return res.Warnings
		}
		Expect(attachUnprepared()).To(ConsistOf(noCommit(nil)))
		grant(ctx, access.ActionRetrieve, u.ResourceID(), project.ResourceID(stand3))
		Expect(attachUnprepared()).To(ConsistOf(noCommit(nil), HaveField(
			"Variant", SatisfyAll(
				HaveField("Project", HaveValue(Equal(stand3))),
				HaveField("Hash", hash),
			),
		)))
	})

	It("Should prepare nothing without update on the range", func(ctx SpecContext) {
		setCommit(ctx)
		grant(ctx, access.ActionRetrieve, u.ResourceID(), r.ResourceID())
		Expect(apiSvc.PrepareAttachConfiguration(AuthedCtx(ctx, u), request())).
			Error().To(MatchError(access.ErrDenied))
	})

	It("Should refuse an attach when no unit has applied a commit", func(
		ctx SpecContext,
	) {
		grant(ctx, access.ActionUpdate, u.ResourceID(), r.ResourceID())
		Expect(attach(AuthedCtx(ctx, u), request())).Error().
			To(MatchError(validate.ErrValidation))
	})

	It("Should return not found for a missing range", func(ctx SpecContext) {
		setCommit(ctx)
		missing := uuid.New()
		grant(ctx, access.ActionUpdate, u.ResourceID(), ranger.ResourceID(missing))
		Expect(attach(
			AuthedCtx(ctx, u),
			apiranger.AttachConfigurationRequest{Key: missing},
		)).Error().To(MatchError(query.ErrNotFound))
	})
})
