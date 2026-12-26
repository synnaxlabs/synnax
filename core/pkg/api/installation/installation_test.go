// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package installation_test

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	apiinstallation "github.com/synnaxlabs/synnax/pkg/api/installation"
	. "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/installation"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	rbactestutil "github.com/synnaxlabs/synnax/pkg/service/access/rbac/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Service", func() {
	var (
		s        *apiinstallation.Service
		none     *apiinstallation.Service
		restarts int
		refusal  error
		version  = resource.ID{Type: resource.TypeBuiltin, Key: "version"}
	)
	BeforeEach(func() {
		restarts, refusal = 0, nil
		reporter := MustSucceed(installation.OpenReporter(
			installation.ReporterConfig{Version: "0.63.0"},
		))
		DeferCleanup(func() { reporter.Close(nil) })
		log := &installation.LogBuffer{}
		MustSucceed(log.Write([]byte(`{"level":"info","ts":1,"msg":"one"}` + "\n")))
		s = MustSucceed(apiinstallation.NewService(apiinstallation.ServiceConfig{
			DB:   db,
			RBAC: rbacSvc,
			Installation: MustSucceed(
				installation.NewService(installation.ServiceConfig{
					Reporter:  reporter,
					LogBuffer: log,
					Restart: func() error {
						restarts++
						return refusal
					},
				}),
			),
		}))
		none = MustSucceed(apiinstallation.NewService(apiinstallation.ServiceConfig{
			DB:   db,
			RBAC: rbacSvc,
		}))
	})
	// allowed returns a context of a user with action on the version of the Core.
	allowed := func(ctx SpecContext, action access.Action) context.Context {
		GinkgoHelper()
		u := freshUser(ctx)
		MustSucceed(rbactestutil.Grant(
			ctx, db, rbacSvc, userSvc, u.Key, []access.Action{action}, version,
		))
		return AuthedCtx(ctx, u)
	}

	Describe("NewService", func() {
		DescribeTable("Should refuse a config with no",
			func(cfg func() apiinstallation.ServiceConfig, field string) {
				Expect(apiinstallation.NewService(cfg())).Error().To(And(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(field)),
				))
			},
			Entry("database", func() apiinstallation.ServiceConfig {
				return apiinstallation.ServiceConfig{RBAC: rbacSvc}
			}, "db"),
			Entry("access control", func() apiinstallation.ServiceConfig {
				return apiinstallation.ServiceConfig{DB: db}
			}, "rbac"),
		)
	})

	Describe("With access", func() {
		It("Should return the state of the Core", func(ctx SpecContext) {
			res := MustSucceed(s.Retrieve(
				allowed(ctx, access.ActionUpdate), apiinstallation.RetrieveRequest{},
			))
			Expect(res.Installation).ToNot(BeNil())
			Expect(res.Installation.State.Version).To(Equal("0.63.0"))
		})

		It("Should return the log", func(ctx SpecContext) {
			res := MustSucceed(s.RetrieveLog(
				allowed(ctx, access.ActionUpdate), apiinstallation.RetrieveLogRequest{},
			))
			Expect(res.Entries).To(HaveExactElements(HaveField("Message", "one")))
		})

		It("Should return the support file", func(ctx SpecContext) {
			Expect(s.SupportFile(
				allowed(ctx, access.ActionUpdate), apiinstallation.SupportFileRequest{},
			)).To(And(HaveKey("summary.json"), HaveKey("logs/synnax.log")))
		})

		It("Should restart the Core", func(ctx SpecContext) {
			MustSucceed(s.Restart(
				allowed(ctx, access.ActionUpdate), apiinstallation.RestartRequest{},
			))
			Expect(restarts).To(Equal(1))
		})

		It("Should return why the Core cannot restart", func(ctx SpecContext) {
			refusal = errors.New("systemd does not start the Core again")
			Expect(s.Restart(
				allowed(ctx, access.ActionUpdate), apiinstallation.RestartRequest{},
			)).Error().To(MatchError(refusal))
		})
	})

	// call calls one endpoint, and returns only its error.
	type call = func(context.Context, *apiinstallation.Service) error
	retrieve := func(ctx context.Context, s *apiinstallation.Service) error {
		_, err := s.Retrieve(ctx, apiinstallation.RetrieveRequest{})
		return err
	}
	retrieveLog := func(ctx context.Context, s *apiinstallation.Service) error {
		_, err := s.RetrieveLog(ctx, apiinstallation.RetrieveLogRequest{})
		return err
	}
	supportFile := func(ctx context.Context, s *apiinstallation.Service) error {
		_, err := s.SupportFile(ctx, apiinstallation.SupportFileRequest{})
		return err
	}
	restart := func(ctx context.Context, s *apiinstallation.Service) error {
		_, err := s.Restart(ctx, apiinstallation.RestartRequest{})
		return err
	}

	DescribeTable("Should refuse a user without the update action",
		func(ctx SpecContext, call call) {
			reader := allowed(ctx, access.ActionRetrieve)
			Expect(call(reader, s)).To(MatchError(access.ErrDenied))
			// The refusal does not tell how the Core runs.
			Expect(call(reader, none)).To(MatchError(access.ErrDenied))
			Expect(restarts).To(BeZero())
		},
		Entry("retrieve", retrieve),
		Entry("log", retrieveLog),
		Entry("support file", supportFile),
		Entry("restart", restart),
	)

	Describe("For a Core that does not run as a service", func() {
		It("Should return no state", func(ctx SpecContext) {
			res := MustSucceed(none.Retrieve(
				allowed(ctx, access.ActionUpdate), apiinstallation.RetrieveRequest{},
			))
			Expect(res.Installation).To(BeNil())
		})

		DescribeTable("Should refuse",
			func(ctx SpecContext, call call) {
				Expect(call(allowed(ctx, access.ActionUpdate), none)).To(And(
					MatchError(query.ErrNotFound),
					MatchError(ContainSubstring("does not run as a service")),
				))
			},
			Entry("log", retrieveLog),
			Entry("support file", supportFile),
			Entry("restart", restart),
		)
	})
})
