// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package backup_test

import (
	"bytes"
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	apibackup "github.com/synnaxlabs/synnax/pkg/api/link/backup"
	. "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/service/link/backup"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Service", func() {
	const (
		firstFile  = "1700000000_0.63.0_Core A.tar"
		secondFile = "1700003600_0.63.0_Core A.tar"
	)
	var (
		backups = resource.ID{Type: resource.TypeBuiltin, Key: "link_backup"}
		u       user.User
		first   backup.Key
		second  backup.Key
	)
	BeforeEach(func(ctx SpecContext) {
		u = CreateUser(ctx, db, svc)
		key := uuid.New()
		first = backup.Key{
			Core: key, Time: telem.NewTimeStamp(time.Unix(1_700_000_000, 0)),
		}
		second = backup.Key{Core: key, Time: first.Time + telem.TimeStamp(telem.Hour)}
		keep(key, firstFile, "first")
		keep(key, secondFile, "second")
		logs.TakeAll()
	})
	grant := func(ctx SpecContext, actions ...access.Action) {
		GinkgoHelper()
		Grant(ctx, db, svc, u, actions, backups)
	}
	// narrowed returns the session scope of a link that allows every action.
	narrowed := func() auth.Session {
		return auth.Session{
			Subject: u.ResourceID(),
			Scope: &auth.Scope{
				Name: "Core B",
				Permissions: []auth.Permission{{
					Types:   []resource.Type{resource.TypeBuiltin},
					Actions: access.AllActions,
				}},
			},
		}
	}

	Describe("Retrieve", func() {
		It("Should list the backups for a caller that may retrieve them", func(
			ctx SpecContext,
		) {
			grant(ctx, access.ActionRetrieve)
			res := MustSucceed(apiSvc.Retrieve(AuthedCtx(ctx, u), struct{}{}))
			Expect(res.Backups).To(ContainElements(
				backup.Backup{Key: first, Name: "Core A", Version: "0.63.0", Size: 5},
				backup.Backup{Key: second, Name: "Core A", Version: "0.63.0", Size: 6},
			))
		})

		It("Should list the backups for a session that a scope narrows", func(
			ctx SpecContext,
		) {
			grant(ctx, access.ActionRetrieve)
			res := MustSucceed(apiSvc.Retrieve(SessionCtx(ctx, narrowed()), struct{}{}))
			Expect(res.Backups).ToNot(BeEmpty())
		})

		It("Should deny a caller that may only create them", func(ctx SpecContext) {
			grant(ctx, access.ActionCreate)
			Expect(apiSvc.Retrieve(AuthedCtx(ctx, u), struct{}{})).Error().
				To(Denied(u, access.ActionRetrieve, backups))
		})
	})

	Describe("Download", func() {
		It("Should send the backup to a caller that may create one", func(
			ctx SpecContext,
		) {
			grant(ctx, access.ActionCreate)
			res := MustSucceed(apiSvc.Download(AuthedCtx(ctx, u), second))
			var archive bytes.Buffer
			Expect(res.Write(ctx, &archive)).To(Succeed())
			Expect(archive.String()).To(Equal("second"))
			entries := logs.TakeAll()
			Expect(entries).To(HaveLen(1))
			Expect(entries[0].ContextMap()).To(SatisfyAll(
				HaveKeyWithValue("subject", u.ResourceID().String()),
				HaveKeyWithValue("core", second.Core.String()),
			))
		})

		It("Should write nothing for a backup that is not there", func(
			ctx SpecContext,
		) {
			grant(ctx, access.ActionCreate)
			res := MustSucceed(apiSvc.Download(
				AuthedCtx(ctx, u), backup.Key{Core: first.Core, Time: first.Time + 1},
			))
			var archive bytes.Buffer
			Expect(res.Write(ctx, &archive)).To(MatchError(query.ErrNotFound))
			Expect(archive.Len()).To(BeZero())
		})

		It("Should deny a caller that may only retrieve backups", func(
			ctx SpecContext,
		) {
			grant(ctx, access.ActionRetrieve, access.ActionDelete)
			Expect(apiSvc.Download(AuthedCtx(ctx, u), first)).Error().
				To(Denied(u, access.ActionCreate, backups))
			Expect(logs.All()).To(BeEmpty())
		})

		It("Should deny a session that a scope narrows", func(ctx SpecContext) {
			grant(ctx, access.ActionCreate)
			Expect(apiSvc.Download(SessionCtx(ctx, narrowed()), first)).Error().
				To(SatisfyAll(
					MatchError(access.ErrDenied),
					MatchError(ContainSubstring("cannot download a backup")),
				))
		})
	})

	Describe("Delete", func() {
		It("Should delete the backups for a caller that may delete them", func(
			ctx SpecContext,
		) {
			grant(ctx, access.ActionDelete)
			MustSucceed(apiSvc.Delete(AuthedCtx(ctx, u), apibackup.DeleteRequest{
				Backups: []backup.Key{first, {Core: uuid.New(), Time: 1}},
			}))
			Expect(kept(first.Core)).To(Equal(1))
			Expect(svc.LinkBackup.Open(first)).Error().
				To(MatchError(query.ErrNotFound))
			Expect(logs.TakeAll()).To(HaveLen(1))
		})

		It("Should deny a caller that may only create and retrieve them", func(
			ctx SpecContext,
		) {
			grant(ctx, access.ActionCreate, access.ActionRetrieve)
			Expect(apiSvc.Delete(AuthedCtx(ctx, u), apibackup.DeleteRequest{
				Backups: []backup.Key{first},
			})).Error().To(Denied(u, access.ActionDelete, backups))
			Expect(kept(first.Core)).To(Equal(2))
		})
	})

	DescribeTable("Should give a role with backups this Core, and no other",
		func(ctx SpecContext, name string) {
			caller := AuthedCtx(ctx, createWithRole(ctx, name))
			MustSucceed(coreSvc.Backup(caller, struct{}{}))
			Expect(apiSvc.Download(caller, first)).Error().
				To(MatchError(access.ErrDenied))
			Expect(apiSvc.Delete(caller, apibackup.DeleteRequest{
				Backups: []backup.Key{first},
			})).Error().To(MatchError(access.ErrDenied))
			Expect(kept(first.Core)).To(Equal(2))
		},
		Entry("when it only views", "Viewer with backups"),
		Entry("when it manages", "Managing Core with backups"),
	)

	DescribeTable("Should refuse a download and a delete to each role but Owner",
		func(ctx SpecContext, name string) {
			caller := AuthedCtx(ctx, createWithRole(ctx, name))
			Expect(apiSvc.Download(caller, first)).Error().
				To(MatchError(access.ErrDenied))
			Expect(apiSvc.Delete(caller, apibackup.DeleteRequest{
				Backups: []backup.Key{first},
			})).Error().To(MatchError(access.ErrDenied))
			Expect(coreSvc.Backup(caller, struct{}{})).Error().
				To(MatchError(access.ErrDenied))
		},
		Entry("Viewer", "Viewer"),
		Entry("Operator", "Operator"),
		Entry("Driver", "Driver"),
		Entry("Engineer", "Engineer"),
	)

	DescribeTable("Should list the backups for each role that may read links",
		func(ctx SpecContext, name string) {
			caller := AuthedCtx(ctx, createWithRole(ctx, name))
			Expect(MustSucceed(apiSvc.Retrieve(caller, struct{}{})).Backups).
				To(ContainElement(HaveField("Key", first)))
		},
		Entry("Viewer", "Viewer"),
		Entry("Operator", "Operator"),
		Entry("Engineer", "Engineer"),
		Entry("Viewer with backups", "Viewer with backups"),
		Entry("Managing Core with backups", "Managing Core with backups"),
	)

	It("Should not list the backups for a Driver", func(ctx SpecContext) {
		caller := AuthedCtx(ctx, createWithRole(ctx, "Driver"))
		Expect(apiSvc.Retrieve(caller, struct{}{})).Error().
			To(MatchError(access.ErrDenied))
	})

	It("Should let an Owner do all", func(ctx SpecContext) {
		caller := AuthedCtx(ctx, createWithRole(ctx, "Owner"))
		MustSucceed(coreSvc.Backup(caller, struct{}{}))
		Expect(MustSucceed(apiSvc.Retrieve(caller, struct{}{})).Backups).
			To(ContainElement(HaveField("Key", first)))
		MustSucceed(apiSvc.Download(caller, first))
		MustSucceed(apiSvc.Delete(caller, apibackup.DeleteRequest{
			Backups: []backup.Key{first},
		}))
		Expect(kept(first.Core)).To(Equal(1))
	})
})

var _ = Describe("NewService", func() {
	DescribeTable("Should refuse a config with no",
		func(cfg apibackup.ServiceConfig, msg string) {
			Expect(apibackup.NewService(cfg)).Error().
				To(MatchError(ContainSubstring(msg)))
		},
		Entry("database", apibackup.ServiceConfig{
			Backup: &backup.Service{}, RBAC: &rbac.Service{},
		}, "db: must be non-nil"),
		Entry("backup service", apibackup.ServiceConfig{
			DB: &gorp.DB{}, RBAC: &rbac.Service{},
		}, "backup: must be non-nil"),
		Entry("access checks", apibackup.ServiceConfig{
			DB: &gorp.DB{}, Backup: &backup.Service{},
		}, "rbac: must be non-nil"),
	)
})
