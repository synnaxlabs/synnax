// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package core_test

import (
	"archive/tar"
	"bytes"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	apicore "github.com/synnaxlabs/synnax/pkg/api/core"
	. "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac"
	"github.com/synnaxlabs/synnax/pkg/service/core"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("ServiceConfig", func() {
	full := func() apicore.ServiceConfig {
		return apicore.ServiceConfig{
			Instrumentation: alamos.New("core"),
			DB:              &gorp.DB{},
			Core:            &core.Service{},
			RBAC:            &rbac.Service{},
		}
	}

	It("Should accept a config with every service", func() {
		Expect(full().Validate()).To(Succeed())
	})

	DescribeTable("Should refuse a config with no",
		func(unset func(*apicore.ServiceConfig), msg string) {
			cfg := full()
			unset(&cfg)
			Expect(cfg.Validate()).To(MatchError(msg))
		},
		Entry("database", func(c *apicore.ServiceConfig) { c.DB = nil },
			"db: must be non-nil"),
		Entry("core service", func(c *apicore.ServiceConfig) { c.Core = nil },
			"core: must be non-nil"),
		Entry("RBAC service", func(c *apicore.ServiceConfig) { c.RBAC = nil },
			"rbac: must be non-nil"),
	)

	It("Should take the services that the other config sets", func() {
		cfg := full()
		Expect(apicore.ServiceConfig{}.Override(cfg)).To(Equal(cfg))
		Expect(cfg.Override(apicore.ServiceConfig{})).To(Equal(cfg))
	})
})

var _ = Describe("NewService", func() {
	It("Should refuse an invalid config", func() {
		Expect(apicore.NewService()).Error().To(MatchError(validate.ErrValidation))
	})
})

var _ = Describe("Rename", func() {
	coreID := resource.ID{Type: resource.TypeBuiltin, Key: "core"}
	var u user.User
	BeforeEach(
		func(ctx SpecContext) { u = createUser(ctx, uuid.New().String(), "synnax-password") },
	)

	It("Should name the Core for a caller that may update it", func(ctx SpecContext) {
		grant(ctx, u.Key, access.ActionUpdate, coreID)
		name := uuid.New().String()
		MustSucceed(rename(
			SubjectCtx(ctx, u.ResourceID()),
			apicore.RenameRequest{Name: name},
		))
		stored, ok := MustSucceed2(coreSvc.Name(ctx, db))
		Expect(stored).To(Equal(name))
		Expect(ok).To(BeTrue())
	})

	It("Should refuse an empty name", func(ctx SpecContext) {
		grant(ctx, u.Key, access.ActionUpdate, coreID)
		Expect(rename(SubjectCtx(ctx, u.ResourceID()), apicore.RenameRequest{})).
			Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("name")),
		))
	})

	It("Should deny a caller that may only retrieve the Core", func(ctx SpecContext) {
		grant(ctx, u.Key, access.ActionRetrieve, coreID)
		Expect(rename(
			SubjectCtx(ctx, u.ResourceID()),
			apicore.RenameRequest{Name: "denied"},
		)).Error().To(MatchError(access.ErrDenied))
	})

	It("Should deny a session whose scope leaves out the Core", func(ctx SpecContext) {
		grant(ctx, u.Key, access.ActionUpdate, coreID)
		Expect(rename(
			narrowedCtx(ctx, u, resource.TypeChannel),
			apicore.RenameRequest{Name: "denied"},
		)).Error().To(MatchError(access.ErrDenied))
	})
})

var _ = Describe("Backup", func() {
	backupID := resource.ID{Type: resource.TypeBuiltin, Key: "backup"}
	var u user.User
	BeforeEach(
		func(ctx SpecContext) { u = createUser(ctx, uuid.New().String(), "synnax-password") },
	)

	It("Should return a backup to a caller that may create one", func(ctx SpecContext) {
		grant(ctx, u.Key, access.ActionCreate, backupID)
		res := MustSucceed(backup(SubjectCtx(ctx, u.ResourceID()), struct{}{}))
		var archive bytes.Buffer
		Expect(res.Write(ctx, &archive)).To(Succeed())
		Expect(MustSucceed(tar.NewReader(&archive).Next()).Name).To(Equal("kv/"))
	})

	It("Should log who took a backup, and no refusal", func(ctx SpecContext) {
		logs.TakeAll()
		subject := SubjectCtx(ctx, u.ResourceID())
		Expect(backup(subject, struct{}{})).Error().To(MatchError(access.ErrDenied))
		Expect(logs.All()).To(BeEmpty())
		grant(ctx, u.Key, access.ActionCreate, backupID)
		MustSucceed(backup(subject, struct{}{}))
		entries := logs.TakeAll()
		Expect(entries).To(HaveLen(1))
		Expect(entries[0].Message).To(Equal("accepted a request to back up the Core"))
		Expect(entries[0].ContextMap()).
			To(HaveKeyWithValue("subject", u.ResourceID().String()))
	})

	It("Should deny a caller that may only retrieve backups", func(ctx SpecContext) {
		grant(ctx, u.Key, access.ActionRetrieve, backupID)
		Expect(backup(SubjectCtx(ctx, u.ResourceID()), struct{}{})).
			Error().To(MatchError(access.ErrDenied))
	})

	It("Should deny a narrowed session that may create one", func(ctx SpecContext) {
		grant(ctx, u.Key, access.ActionCreate, backupID)
		Expect(backup(narrowedCtx(ctx, u, resource.TypeBuiltin), struct{}{})).
			Error().To(SatisfyAll(
			MatchError(access.ErrDenied),
			MatchError(ContainSubstring("cannot back up the Core")),
		))
	})
})
