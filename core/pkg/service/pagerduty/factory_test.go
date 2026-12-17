// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package pagerduty_test

import (
	"context"
	"strings"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/driver"
	pd "github.com/synnaxlabs/synnax/pkg/service/pagerduty"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Factory", func() {
	Describe("Config", func() {
		Describe("Validate", func() {
			It("Should return an error when DB is nil", func() {
				cfg := pd.FactoryConfig{
					Channel: channelSvc,
					Status:  statusSvc,
					Sender:  newMockSender(),
				}
				Expect(cfg.Validate()).To(MatchError(ContainSubstring("db")))
			})

			It("Should return an error when Status is nil", func() {
				cfg := pd.FactoryConfig{
					Channel: channelSvc,
					DB:      db,
					Sender:  newMockSender(),
				}
				Expect(cfg.Validate()).To(MatchError(ContainSubstring("status")))
			})

			It("Should return an error when Sender is nil", func() {
				cfg := pd.FactoryConfig{Channel: channelSvc, DB: db, Status: statusSvc}
				Expect(cfg.Validate()).To(MatchError(ContainSubstring("sender")))
			})

			It("Should return an error when Secret is nil", func() {
				cfg := pd.FactoryConfig{
					Channel: channelSvc,
					DB:      db,
					Status:  statusSvc,
					Sender:  newMockSender(),
				}
				Expect(cfg.Validate()).To(MatchError(ContainSubstring("secret")))
			})

			It("Should return an error mentioning both fields when both are nil",
				func() {
					Expect(pd.FactoryConfig{}.Validate()).To(And(
						MatchError(ContainSubstring("status")),
						MatchError(ContainSubstring("sender")),
					))
				},
			)

			It("Should succeed when every required field is set", func() {
				cfg := pd.FactoryConfig{
					Channel: channelSvc,
					DB:      db,
					Status:  statusSvc,
					Secret:  secretSvc,
					Sender:  newMockSender(),
				}
				Expect(cfg.Validate()).To(Succeed())
			})
		})

		Describe("Override", func() {
			It("Should override nil fields with the provided values", func() {
				sender := newMockSender()
				cfg := pd.FactoryConfig{}.Override(pd.FactoryConfig{
					Channel: channelSvc,
					DB:      db,
					Status:  statusSvc,
					Secret:  secretSvc,
					Sender:  sender,
				})
				Expect(cfg.DB).To(Equal(db))
				Expect(cfg.Status).To(Equal(statusSvc))
				Expect(cfg.Secret).To(Equal(secretSvc))
				Expect(cfg.Sender).To(Equal(sender))
			})

			It("Should preserve existing fields when the override has nil values",
				func() {
					sender := newMockSender()
					cfg := pd.FactoryConfig{
						Channel: channelSvc,
						Status:  statusSvc,
						Sender:  sender,
					}.Override(pd.FactoryConfig{})
					Expect(cfg.Status).To(Equal(statusSvc))
					Expect(cfg.Sender).To(Equal(sender))
				},
			)
		})
	})

	Describe("New", func() {
		It("Should fail when Channel is nil", func() {
			Expect(pd.NewFactory(pd.FactoryConfig{
				DB:     db,
				Status: statusSvc,
				Secret: secretSvc,
			})).Error().To(MatchError(ContainSubstring("channel: must be non-nil")))
		})

		It("Should fail when Status is nil", func() {
			Expect(pd.NewFactory(pd.FactoryConfig{
				Channel: channelSvc,
				Sender:  newMockSender(),
			})).Error().To(MatchError(ContainSubstring("status")))
		})

		It("Should fail when Sender is nil", func() {
			Expect(pd.NewFactory(pd.FactoryConfig{
				Channel: channelSvc,
				DB:      db,
				Status:  statusSvc,
				Secret:  secretSvc,
			})).Error().To(MatchError(ContainSubstring("sender")))
		})
	})

	Describe("Factory", func() {
		var (
			sender     *mockEventSender
			factory    driver.Factory
			routingKey secret.Key
		)

		BeforeEach(func(ctx SpecContext) {
			sender = newMockSender()
			factory = MustSucceed(pd.NewFactory(pd.FactoryConfig{
				Channel: channelSvc,
				DB:      db,
				Status:  statusSvc,
				Secret:  secretSvc,
				Sender:  sender,
			}))
			routingKey = createRoutingKey(ctx, strings.Repeat("a", 32))
		})

		Describe("ConfigureTask", func() {
			It("Should return ErrTaskNotHandled for non-pagerduty types",
				func(ctx context.Context) {
					t := createTask(
						ctx,
						task.Task{Key: uuid.New(), Name: "test", Type: "modbus_read"},
					)
					Expect(factory.ConfigureTask(ctx, t, "cmd-1")).Error().
						To(MatchError(driver.ErrTaskNotHandled))
				},
			)

			It("Should return an error for invalid config JSON",
				func(ctx context.Context) {
					t := task.Task{
						Key:    uuid.New(),
						Name:   "test",
						Type:   pd.AlertTaskType,
						Config: msgpack.EncodedJSON{"invalid": func() {}},
					}
					Expect(factory.ConfigureTask(ctx, t, "cmd-1")).Error().
						To(MatchError(ContainSubstring("json")))
				})

			It("Should return a validation error without a routing key",
				func(ctx context.Context) {
					cfg := encodeConfig(pd.TaskConfig{
						Alerts: []pd.Alert{{Status: "test-status"}},
					})
					t := createTask(ctx, task.Task{
						Key: uuid.New(), Name: "test", Type: pd.AlertTaskType,
						Config: cfg,
					})
					Expect(factory.ConfigureTask(ctx, t, "cmd-1")).Error().
						To(MatchError(ContainSubstring(
							"routing_key: the task has no routing key",
						)))
				},
			)

			It("Should return a validation error when every alert is disabled",
				func(ctx context.Context) {
					cfg := encodeConfig(pd.TaskConfig{
						RoutingKey: &routingKey,
						Alerts: []pd.Alert{
							{Status: "test-status", Disabled: true},
						},
					})
					t := createTask(ctx, task.Task{
						Key: uuid.New(), Name: "test", Type: pd.AlertTaskType,
						Config: cfg,
					})
					Expect(factory.ConfigureTask(ctx, t, "cmd-1")).Error().
						To(MatchError(ContainSubstring("alerts")))
				},
			)

			It("Should attribute a failed configure to the start command",
				func(ctx context.Context) {
					cfg := encodeConfig(pd.TaskConfig{
						Alerts: []pd.Alert{{Status: "test-status"}},
					})
					t := createTask(ctx, task.Task{
						Key: uuid.New(), Name: "test", Type: pd.AlertTaskType,
						Config: cfg,
					})
					Expect(factory.ConfigureTask(ctx, t, "cmd-1")).Error().
						To(MatchError(ContainSubstring("routing_key")))
					var stat task.Status
					Expect(statusSvc.NewRetrieve[task.StatusDetails]().
						Where(status.MatchOwners[task.StatusDetails](t.ResourceID())).
						Entry(&stat).Exec(ctx, db)).To(Succeed())
					Expect(stat.Variant).To(BeEquivalentTo("error"))
					Expect(stat.Details.Cmd).To(Equal("cmd-1"))
					Expect(stat.Details.Running).To(BeFalse())
				},
			)

			DescribeTable("Should write no status for a successful configure "+
				"without auto-start",
				func(ctx context.Context, cmdKey string) {
					t := storeTask(ctx, "PagerDuty Test", pd.TaskConfig{
						RoutingKey: &routingKey,
						Alerts:     []pd.Alert{{Status: "test-status"}},
					})
					tsk := MustSucceed(factory.ConfigureTask(ctx, t, cmdKey))
					StartRun(tsk.Run)
					Expect(tsk).ToNot(BeNil())
					var stat task.Status
					Expect(statusSvc.NewRetrieve[task.StatusDetails]().
						Where(status.MatchOwners[task.StatusDetails](t.ResourceID())).
						Entry(&stat).Exec(ctx, db)).To(MatchError(query.ErrNotFound))
					Expect(tsk.Stop(ctx)).To(Succeed())
				},
				Entry("driven by a start command", "cmd-1"),
				Entry("at boot", driver.NoCommand),
			)

			It("Should auto-start a task at boot", func(ctx context.Context) {
				t := storeTask(ctx, "PagerDuty Test", pd.TaskConfig{
					AutoStart:  true,
					RoutingKey: &routingKey,
					Alerts:     []pd.Alert{{Status: "test-status"}},
				})
				tsk := MustSucceed(factory.ConfigureTask(ctx, t, driver.NoCommand))
				StartRun(tsk.Run)
				Expect(tsk).ToNot(BeNil())
				var stat task.Status
				Expect(statusSvc.NewRetrieve[task.StatusDetails]().
					Where(status.MatchOwners[task.StatusDetails](t.ResourceID())).
					Entry(&stat).Exec(ctx, db)).To(Succeed())
				Expect(stat.Variant).To(BeEquivalentTo("success"))
				Expect(stat.Message).To(Equal("Started task"))
				Expect(stat.Details.Running).To(BeTrue())
				Expect(tsk.Stop(ctx)).To(Succeed())
			})

			It("Should leave the start to the start command of a deploy",
				func(ctx context.Context) {
					t := storeTask(ctx, "PagerDuty Test", pd.TaskConfig{
						AutoStart:  true,
						RoutingKey: &routingKey,
						Alerts:     []pd.Alert{{Status: "test-status"}},
					})
					tsk := MustSucceed(factory.ConfigureTask(ctx, t, "cmd-1"))
					StartRun(tsk.Run)
					Expect(statusSvc.NewRetrieve[task.StatusDetails]().
						Where(status.MatchOwners[task.StatusDetails](t.ResourceID())).
						Entry(&task.Status{}).
						Exec(ctx, db)).To(MatchError(query.ErrNotFound))
					Expect(tsk.Stop(ctx)).To(Succeed())
				},
			)

			It("Should report an auto-start that fails at boot",
				func(ctx context.Context) {
					short := createRoutingKey(ctx, "tooshort")
					t := storeTask(ctx, "PagerDuty Test", pd.TaskConfig{
						AutoStart:  true,
						RoutingKey: &short,
						Alerts:     []pd.Alert{{Status: "test-status"}},
					})
					Expect(factory.ConfigureTask(ctx, t, driver.NoCommand)).Error().
						To(MatchError(ContainSubstring(
							"routing_key: must be exactly 32 characters",
						)))
					var stat task.Status
					Expect(statusSvc.NewRetrieve[task.StatusDetails]().
						Where(status.MatchOwners[task.StatusDetails](t.ResourceID())).
						Entry(&stat).Exec(ctx, db)).To(Succeed())
					Expect(stat.Variant).To(BeEquivalentTo("error"))
					Expect(stat.Message).To(Equal("Failed to start task"))
					Expect(stat.Details.Running).To(BeFalse())
				},
			)

			It("Should write an error status for an invalid config at boot",
				func(ctx context.Context) {
					cfg := encodeConfig(pd.TaskConfig{
						Alerts: []pd.Alert{{Status: "test-status"}},
					})
					t := createTask(ctx, task.Task{
						Key: uuid.New(), Name: "test", Type: pd.AlertTaskType,
						Config: cfg,
					})
					Expect(factory.ConfigureTask(ctx, t, driver.NoCommand)).Error().
						To(MatchError(ContainSubstring("routing_key")))
					var stat task.Status
					Expect(statusSvc.NewRetrieve[task.StatusDetails]().
						Where(status.MatchOwners[task.StatusDetails](t.ResourceID())).
						Entry(&stat).Exec(ctx, db)).To(Succeed())
					Expect(stat.Variant).To(BeEquivalentTo("error"))
					Expect(stat.Message).To(Equal("Failed to configure task"))
				},
			)

			It("Should write an error status for an invalid auto-start config at boot",
				func(ctx context.Context) {
					cfg := encodeConfig(pd.TaskConfig{
						AutoStart: true,
						Alerts:    []pd.Alert{{Status: "test-status"}},
					})
					t := createTask(ctx, task.Task{
						Key: uuid.New(), Name: "test", Type: pd.AlertTaskType,
						Config: cfg,
					})
					Expect(factory.ConfigureTask(ctx, t, driver.NoCommand)).Error().
						To(MatchError(ContainSubstring("routing_key")))
					var stat task.Status
					Expect(statusSvc.NewRetrieve[task.StatusDetails]().
						Where(status.MatchOwners[task.StatusDetails](t.ResourceID())).
						Entry(&stat).Exec(ctx, db)).To(Succeed())
					Expect(stat.Variant).To(BeEquivalentTo("error"))
					Expect(stat.Message).To(Equal("Failed to configure task"))
					Expect(stat.Description).To(Equal(
						"The task has no routing key. Change the config, then deploy " +
							"the task.",
					))
				},
			)

			It("Should auto-start at boot when auto_start is true",
				func(ctx context.Context) {
					t := storeTask(ctx, "PagerDuty Test", pd.TaskConfig{
						AutoStart:  true,
						RoutingKey: &routingKey,
						Alerts:     []pd.Alert{{Status: "test-status"}},
					})
					tsk := MustSucceed(factory.ConfigureTask(ctx, t, driver.NoCommand))
					StartRun(tsk.Run)
					Expect(tsk).ToNot(BeNil())
					var stat task.Status
					Expect(statusSvc.NewRetrieve[task.StatusDetails]().
						Where(status.MatchOwners[task.StatusDetails](t.ResourceID())).
						Entry(&stat).Exec(ctx, db)).To(Succeed())
					Expect(stat.Variant).To(BeEquivalentTo("success"))
					Expect(stat.Message).To(Equal("Started task"))
					Expect(stat.Details.Running).To(BeTrue())
					Expect(tsk.Stop(ctx)).To(Succeed())
				},
			)
		})

		Describe("Name", func() {
			It("Should return pagerduty", func() {
				Expect(factory.Name()).To(Equal("pagerduty"))
			})
		})
	})
})
