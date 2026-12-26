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
	"os"
	"path/filepath"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/synnax/pkg/api/auth"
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
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

var _ = Describe("Service", func() {
	var (
		s        *apiinstallation.Service
		none     *apiinstallation.Service
		restarts int
		refusal  error
		// updates holds the version of each update that started.
		updates []string
		// hang replaces the start of an update with one that shows nothing.
		hang    func()
		logs    *observer.ObservedLogs
		version = resource.ID{Type: resource.TypeBuiltin, Key: "version"}
	)
	BeforeEach(func() {
		restarts, refusal, updates, hang = 0, nil, nil, nil
		dir := GinkgoT().TempDir()
		config := filepath.Join(dir, "config.yaml")
		Expect(os.WriteFile(config, []byte("console-updates: true\n"), 0o600)).
			To(Succeed())
		var core zapcore.Core
		core, logs = observer.New(zapcore.InfoLevel)
		state := filepath.Join(dir, "state")
		show := func(phase installation.UpdatePhase) (uint32, error) {
			return uint32(os.Getpid()), installation.WriteUpdate(
				state,
				installation.Update{
					From:  "0.63.0",
					To:    new("0.64.0"),
					Phase: phase,
					Step:  installation.UpdateStepDownload,
				},
			)
		}
		reporter := MustSucceed(installation.OpenReporter(
			installation.ReporterConfig{Version: "0.63.0", Dir: state},
		))
		DeferCleanup(func() { reporter.Close(nil) })
		log := &installation.LogBuffer{}
		MustSucceed(log.Write([]byte(`{"level":"info","ts":1,"msg":"one"}` + "\n")))
		s = MustSucceed(apiinstallation.NewService(apiinstallation.ServiceConfig{
			Instrumentation: alamos.New("installation", alamos.WithLogger(MustSucceed(
				alamos.NewLogger(alamos.LoggerConfig{ZapLogger: zap.New(core)}),
			))),
			DB:   db,
			RBAC: rbacSvc,
			Installation: MustSucceed(
				installation.NewService(installation.ServiceConfig{
					Reporter:   reporter,
					ConfigPath: config,
					LogBuffer:  log,
					Updater: &installation.Updater{
						Check: func() error { return nil },
						Update: func(version string, _ bool) (uint32, error) {
							updates = append(updates, version)
							if hang != nil {
								hang()
								return uint32(os.Getpid()), nil
							}
							return show(installation.UpdatePhaseWaiting)
						},
						Resume: func() (uint32, error) {
							updates = append(updates, "resume")
							return show(installation.UpdatePhaseWaiting)
						},
						Cancel: func(context.Context) error {
							updates = append(updates, "cancel")
							return nil
						},
					},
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
	// encrypted returns ctx for a connection with TLS that ends at the Core.
	encrypted := func(ctx context.Context) context.Context {
		md := freighter.MDFromContext(ctx)
		md.Sec.TLS.Used = true
		return md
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

		It("Should tell whether the connection lets the client update", func(
			ctx SpecContext,
		) {
			admin := allowed(ctx, access.ActionUpdate)
			blocks := func(ctx context.Context) []installation.UpdateBlock {
				GinkgoHelper()
				return MustSucceed(s.Retrieve(ctx, apiinstallation.RetrieveRequest{})).
					Installation.UpdateBlocks
			}
			Expect(blocks(admin)).To(Equal([]installation.UpdateBlock{
				installation.UpdateBlockNotEncrypted,
			}))
			Expect(blocks(encrypted(admin))).To(BeEmpty())
		})

		It("Should update the Core, and log who asked for it", func(ctx SpecContext) {
			admin := encrypted(allowed(ctx, access.ActionUpdate))
			MustSucceed(s.Update(admin, apiinstallation.UpdateRequest{
				Version:  "0.64.0",
				WhenIdle: true,
			}))
			MustSucceed(s.ResumeUpdate(admin, apiinstallation.ResumeUpdateRequest{}))
			MustSucceed(s.CancelUpdate(admin, apiinstallation.CancelUpdateRequest{}))
			Expect(updates).To(Equal([]string{"0.64.0", "resume", "cancel"}))
			subject := auth.GetSubject(admin).String()
			entry := logs.FilterMessage("accepted a request to update the Core").All()
			Expect(entry).To(HaveLen(1))
			Expect(entry[0].ContextMap()).To(And(
				HaveKeyWithValue("subject", subject),
				HaveKeyWithValue("version", "0.64.0"),
				HaveKeyWithValue("when_idle", true),
			))
			for _, message := range []string{
				"accepted a request to install the update that waits",
				"accepted a request to cancel the update that waits",
			} {
				entry = logs.FilterMessage(message).All()
				Expect(entry).To(HaveLen(1), message)
				Expect(entry[0].ContextMap()).To(HaveKeyWithValue("subject", subject))
			}
		})

		It("Should refuse a plain connection, and log who asked", func(
			ctx SpecContext,
		) {
			admin := allowed(ctx, access.ActionUpdate)
			version := strings.Repeat("9", 100)
			Expect(s.Update(admin, apiinstallation.UpdateRequest{Version: version})).
				Error().To(MatchError(ContainSubstring("is not encrypted")))
			Expect(s.ResumeUpdate(admin, apiinstallation.ResumeUpdateRequest{})).
				Error().To(MatchError(ContainSubstring("is not encrypted")))
			Expect(s.CancelUpdate(admin, apiinstallation.CancelUpdateRequest{})).
				Error().To(MatchError(ContainSubstring("is not encrypted")))
			Expect(updates).To(BeEmpty())
			entry := logs.FilterMessage("refused a request to update the Core").All()
			Expect(entry).To(HaveLen(1))
			Expect(entry[0].ContextMap()).To(And(
				HaveKeyWithValue("subject", auth.GetSubject(admin).String()),
				HaveKeyWithValue("version", version[:64]),
				HaveKeyWithValue("error", ContainSubstring("is not encrypted")),
			))
		})

		It("Should not log a refusal when the client left", func(ctx SpecContext) {
			client := freighter.MDFromContext(
				encrypted(allowed(ctx, access.ActionUpdate)),
			)
			connected, leave := context.WithCancel(client.Context)
			defer leave()
			client.Context, hang = connected, leave
			unconfirmed := func(err error) bool {
				return errors.Is(err, installation.ErrUnconfirmed)
			}
			Expect(s.Update(client, apiinstallation.UpdateRequest{Version: "0.64.0"})).
				Error().To(MatchError(unconfirmed, "is not confirmed"))
			Expect(updates).To(Equal([]string{"0.64.0"}))
			Expect(logs.FilterMessageSnippet("refused").All()).To(BeEmpty())
			Expect(logs.FilterMessage(
				"accepted a request to update the Core, but did not see the update begin",
			).All()).To(HaveLen(1))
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

	update := func(ctx context.Context, s *apiinstallation.Service) error {
		_, err := s.Update(ctx, apiinstallation.UpdateRequest{Version: "0.64.0"})
		return err
	}
	resumeUpdate := func(ctx context.Context, s *apiinstallation.Service) error {
		_, err := s.ResumeUpdate(ctx, apiinstallation.ResumeUpdateRequest{})
		return err
	}
	cancelUpdate := func(ctx context.Context, s *apiinstallation.Service) error {
		_, err := s.CancelUpdate(ctx, apiinstallation.CancelUpdateRequest{})
		return err
	}

	DescribeTable("Should refuse a user without the update action",
		func(ctx SpecContext, call call) {
			reader := encrypted(allowed(ctx, access.ActionRetrieve))
			Expect(call(reader, s)).To(MatchError(access.ErrDenied))
			// The refusal does not tell how the Core runs.
			Expect(call(reader, none)).To(MatchError(access.ErrDenied))
			Expect(restarts).To(BeZero())
			Expect(updates).To(BeEmpty())
		},
		Entry("retrieve", retrieve),
		Entry("log", retrieveLog),
		Entry("support file", supportFile),
		Entry("restart", restart),
		Entry("update", update),
		Entry("resume an update", resumeUpdate),
		Entry("cancel an update", cancelUpdate),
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
			Entry("update", update),
			Entry("resume an update", resumeUpdate),
			Entry("cancel an update", cancelUpdate),
		)
	})
})
