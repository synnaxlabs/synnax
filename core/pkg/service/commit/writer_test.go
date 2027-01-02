// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package commit_test

import (
	"strings"
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/commit"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Writer", func() {
	Describe("Set", func() {
		It("Should store the commit of a project", func(ctx SpecContext) {
			stand3, u := createProject(ctx), createUser(ctx)
			c := set(ctx, commit.Commit{
				Project: stand3,
				Hash:    hashA,
				Path:    "projects/stand_3",
				User:    u,
			})
			Expect(retrieve(ctx, stand3)).To(Equal(commit.Commit{
				Key:     *stand3,
				Project: stand3,
				Hash:    hashA,
				Path:    "projects/stand_3",
				User:    u,
				Time:    telem.NewTimeStamp(clock.Now()),
			}))
			Expect(c).To(Equal(retrieve(ctx, stand3)))
		})

		It(
			"Should store the commit of the Global tier apart from each project",
			func(
				ctx SpecContext,
			) {
				stand3 := createProject(ctx)
				set(ctx, commit.Commit{Hash: hashA})
				set(ctx, commit.Commit{Project: stand3, Hash: hashB})
				Expect(retrieve(ctx, nil).Hash).To(Equal(hashA))
				Expect(retrieve(ctx, nil).Project).To(BeNil())
				Expect(retrieve(ctx, stand3).Hash).To(Equal(hashB))
			},
		)

		It("Should replace the commit that the unit had", func(ctx SpecContext) {
			stand3 := createProject(ctx)
			first := set(ctx, commit.Commit{
				Project: stand3,
				Hash:    hashA,
				Path:    "projects/stand_3",
				User:    createUser(ctx),
			})
			clock.Advance(time.Minute)
			set(
				ctx,
				commit.Commit{Project: stand3, Hash: hashB, Path: "stands/stand_3"},
			)
			var commits []commit.Commit
			Expect(svc.NewRetrieve().
				Where(commit.MatchProjects(*stand3)).
				Entries(&commits).
				Exec(ctx, db)).To(Succeed())
			Expect(commits).To(Equal([]commit.Commit{{
				Key:     *stand3,
				Project: stand3,
				Hash:    hashB,
				Path:    "stands/stand_3",
				Time:    first.Time + telem.TimeStamp(telem.Minute),
			}}))
		})

		It("Should replace the key and the time that the caller gives", func(
			ctx SpecContext,
		) {
			stand3 := createProject(ctx)
			c := set(ctx, commit.Commit{
				Key:     uuid.New(),
				Project: stand3,
				Hash:    hashA,
				Time:    telem.TimeStamp(telem.Second),
			})
			Expect(c.Key).To(Equal(*stand3))
			Expect(c.Time).To(Equal(telem.NewTimeStamp(clock.Now())))
			Expect(retrieve(ctx, stand3)).To(Equal(c))
		})

		It("Should take the hash of a SHA-256 repository", func(ctx SpecContext) {
			hash := strings.Repeat("0a", 32)
			set(ctx, commit.Commit{Hash: hash})
			Expect(retrieve(ctx, nil).Hash).To(Equal(hash))
		})

		DescribeTable(
			"Should refuse a hash that is",
			func(ctx SpecContext, hash string) {
				Expect(trySet(ctx, &commit.Commit{Hash: hash})).
					To(SatisfyAll(
						MatchError(validate.ErrValidation),
						MatchError(ContainSubstring("must be a full commit hash")),
					))
			},
			Entry("empty", ""),
			Entry("short", hashA[:12]),
			Entry("a branch name", "main"),
			Entry("in upper case", strings.ToUpper(hashA)),
			Entry("longer than SHA-1 and shorter than SHA-256", hashA+"0"),
		)

		It("Should refuse a project that does not exist", func(ctx SpecContext) {
			missing := uuid.New()
			Expect(trySet(ctx, &commit.Commit{
				Project: &missing,
				Hash:    hashA,
			})).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(missing.String())),
			))
		})

		It("Should refuse a user that does not exist", func(ctx SpecContext) {
			missing := uuid.New()
			Expect(trySet(ctx, &commit.Commit{
				User: &missing,
				Hash: hashA,
			})).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(missing.String())),
			))
		})
	})

	It("Should delete the commit of a project with the project", func(
		ctx SpecContext,
	) {
		stand3, stand4 := createProject(ctx), createProject(ctx)
		set(ctx, commit.Commit{Project: stand3, Hash: hashA})
		set(ctx, commit.Commit{Project: stand4, Hash: hashB})
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return projectSvc.NewWriter(tx).Delete(ctx, *stand3)
		})).To(Succeed())
		Expect(svc.NewRetrieve().
			Where(commit.MatchUnit(stand3)).
			Entry(&commit.Commit{}).
			Exec(ctx, db)).To(MatchError(query.ErrNotFound))
		Expect(retrieve(ctx, stand4).Hash).To(Equal(hashB))
	})

	It("Should keep the commit of a user that is deleted", func(ctx SpecContext) {
		stand3, u := createProject(ctx), createUser(ctx)
		c := set(ctx, commit.Commit{Project: stand3, Hash: hashA, User: u})
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return userSvc.NewWriter(tx).Delete(ctx, *u)
		})).To(Succeed())
		c.User = nil
		Expect(retrieve(ctx, stand3)).To(Equal(c))
	})
})

var _ = Describe("UnitResourceID", func() {
	It("Should name the commit that a unit has", func(ctx SpecContext) {
		stand3 := createProject(ctx)
		ofProject := set(ctx, commit.Commit{Project: stand3, Hash: hashA})
		Expect(commit.UnitResourceID(stand3)).To(Equal(ofProject.ResourceID()))
		ofGlobal := set(ctx, commit.Commit{Hash: hashA})
		Expect(commit.UnitResourceID(nil)).To(Equal(ofGlobal.ResourceID()))
	})
})

var _ = Describe("MatchUnit", func() {
	It("Should match no commit of a project that applied none", func(ctx SpecContext) {
		stand3 := createProject(ctx)
		set(ctx, commit.Commit{Hash: hashA})
		Expect(MustSucceed(
			svc.NewRetrieve().Where(commit.MatchUnit(stand3)).Exists(ctx, db),
		)).To(BeFalse())
	})
})
