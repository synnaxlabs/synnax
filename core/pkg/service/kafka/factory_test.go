// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package kafka_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/driver"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/kafka"
	kcluster "github.com/synnaxlabs/synnax/pkg/service/kafka/cluster"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Factory", func() {
	var f driver.Factory
	BeforeEach(func() { f = newFactory() })

	Describe("NewFactory", func() {
		// services returns a config that holds every required service.
		services := func() kafka.FactoryConfig {
			return kafka.FactoryConfig{
				DB:          db,
				Clusters:    kafkaSvc.Clusters,
				Secret:      secretSvc,
				Certificate: certSvc,
				Channel:     channelSvc,
				Framer:      framerSvc,
				Status:      statusSvc,
				ICD:         icdSvc,
			}
		}

		It("Should wait 5 seconds between metadata reads by default", func() {
			Expect(
				kafka.DefaultFactoryConfig.MetadataMinAge,
			).To(Equal(5 * telem.Second))
		})

		DescribeTable(
			"Should reject a config with a missing service",
			func(unset func(*kafka.FactoryConfig), msg string) {
				cfg := services()
				unset(&cfg)
				Expect(kafka.NewFactory(cfg)).Error().To(MatchError(msg))
			},
			Entry(
				"db",
				func(c *kafka.FactoryConfig) { c.DB = nil },
				"db: must be non-nil",
			),
			Entry(
				"clusters",
				func(c *kafka.FactoryConfig) { c.Clusters = nil },
				"clusters: must be non-nil",
			),
			Entry(
				"secret",
				func(c *kafka.FactoryConfig) { c.Secret = nil },
				"secret: must be non-nil",
			),
			Entry(
				"certificate",
				func(c *kafka.FactoryConfig) { c.Certificate = nil },
				"certificate: must be non-nil",
			),
			Entry(
				"channel",
				func(c *kafka.FactoryConfig) { c.Channel = nil },
				"channel: must be non-nil",
			),
			Entry(
				"framer",
				func(c *kafka.FactoryConfig) { c.Framer = nil },
				"framer: must be non-nil",
			),
			Entry(
				"status",
				func(c *kafka.FactoryConfig) { c.Status = nil },
				"status: must be non-nil",
			),
			Entry(
				"icd",
				func(c *kafka.FactoryConfig) { c.ICD = nil },
				"icd: must be non-nil",
			),
		)

		DescribeTable(
			"Should reject a duration that is not positive",
			func(set func(*kafka.FactoryConfig), msg string) {
				cfg := services()
				set(&cfg)
				Expect(kafka.NewFactory(cfg)).Error().To(MatchError(msg))
			},
			Entry(
				"ping timeout",
				func(c *kafka.FactoryConfig) { c.PingTimeout = -telem.Second },
				"ping_timeout: must be positive",
			),
			Entry(
				"fetch max wait",
				func(c *kafka.FactoryConfig) { c.FetchMaxWait = -telem.Second },
				"fetch_max_wait: must be positive",
			),
			Entry(
				"skip hold",
				func(c *kafka.FactoryConfig) { c.SkipHold = -telem.Second },
				"skip_hold: must be positive",
			),
			Entry(
				"stage timeout",
				func(c *kafka.FactoryConfig) { c.StageTimeout = -telem.Second },
				"stage_timeout: must be positive",
			),
			Entry(
				"fetch timeout",
				func(c *kafka.FactoryConfig) { c.FetchTimeout = -telem.Second },
				"fetch_timeout: must be positive",
			),
		)

		It("Should default the fetch timeout to 3 seconds", func() {
			Expect(kafka.DefaultFactoryConfig.FetchTimeout).To(Equal(3 * telem.Second))
		})

		It("Should default the stage timeout to 5 seconds", func() {
			Expect(kafka.DefaultFactoryConfig.StageTimeout).To(Equal(5 * telem.Second))
		})

		DescribeTable(
			"Should take a metadata min age that the client takes",
			func(age telem.TimeSpan, valid bool) {
				cfg := services()
				cfg.MetadataMinAge = age
				if valid {
					MustSucceed(kafka.NewFactory(cfg))
					return
				}
				Expect(kafka.NewFactory(cfg)).Error().To(MatchError(ContainSubstring(
					"metadata_min_age: must be in bounds",
				)))
			},
			Entry("below 10 ms", 10*telem.Millisecond-1, false),
			Entry("of 10 ms", 10*telem.Millisecond, true),
			Entry("of 5 minutes", 5*telem.Minute, true),
			Entry("above 5 minutes", 5*telem.Minute+1, false),
		)
	})

	It("Should be named after the device make", func() {
		Expect(f.Name()).To(Equal(kafka.Make))
	})

	Describe("InitialTasks", func() {
		It("Should return the scan task", func() {
			tasks := f.InitialTasks()
			Expect(tasks).To(HaveLen(1))
			Expect(tasks[0].Type).To(Equal(kafka.ScanTaskType))
			Expect(tasks[0].Name).To(Equal("Kafka Scanner"))
		})
	})

	Describe("ConfigureTask", func() {
		It("Should not handle other task types", func(ctx SpecContext) {
			Expect(f.ConfigureTask(ctx, newTask(ctx, "other", nil), driver.NoCommand)).
				Error().To(MatchError(driver.ErrTaskNotHandled))
		})

		DescribeTable("Should reject a scan task with a rate that is not positive",
			func(ctx SpecContext, rate float64) {
				t := newTask(ctx, kafka.ScanTaskType, map[string]any{"rate": rate})
				Expect(f.ConfigureTask(ctx, t, "cmd-1")).Error().To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError("rate: must be greater than 0"),
				))
			},
			Entry("negative", -1.0),
			Entry("an explicit zero", 0.0),
		)

		It("Should start a scan task at boot", func(ctx SpecContext) {
			t := newTask(ctx, kafka.ScanTaskType, map[string]any{"rate": 2})
			dt := MustSucceed(f.ConfigureTask(ctx, t, driver.NoCommand))
			DeferCleanup(func(ctx SpecContext) { Expect(dt.Stop(ctx)).To(Succeed()) })
			StartRun(dt.Run)
			Expect(taskStatus(ctx, t).Details.Running).To(BeTrue())
		})

		It("Should leave the start of a scan task to the start command of a deploy",
			func(ctx SpecContext) {
				t := newTask(ctx, kafka.ScanTaskType, map[string]any{"rate": 2})
				dt := MustSucceed(f.ConfigureTask(ctx, t, "cmd-1"))
				DeferCleanup(
					func(ctx SpecContext) { Expect(dt.Stop(ctx)).To(Succeed()) },
				)
				StartRun(dt.Run)
				Expect(statusSvc.NewRetrieve[task.StatusDetails]().
					Where(status.MatchOwners[task.StatusDetails](t.ResourceID())).
					Entry(&task.Status{}).
					Exec(ctx, db)).To(MatchError(query.ErrNotFound))
			},
		)

		DescribeTable("Should write an error status for an invalid config",
			func(ctx SpecContext, cmd string) {
				dev := createCluster(ctx, clusterProperties())
				t := newTask(
					ctx,
					kafka.WriteTaskType,
					kafka.WriteConfig{Device: new(dev.Key)},
				)
				const msg = "targets: the task has no enabled targets"
				Expect(f.ConfigureTask(ctx, t, cmd)).Error().To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(msg),
				))
				stat := taskStatus(ctx, t)
				Expect(stat.Variant).To(Equal(status.VariantError))
				Expect(stat.Message).To(Equal("Failed to configure task"))
				Expect(stat.Description).To(Equal(
					"The task has no enabled targets. Change the config, " +
						"then deploy the task.",
				))
				Expect(stat.Details.Cmd).To(Equal(cmd))
			},
			Entry("at boot", driver.NoCommand),
			Entry("in answer to a command", "cmd-1"),
		)
	})

	// readConfig and writeConfig build a minimal task config on the cluster dev.
	readConfig := func(ctx context.Context, dev kcluster.Key, autoStart bool) any {
		GinkgoHelper()
		_, data := createIndexed(ctx, telem.Float64T)
		return kafka.ReadConfig{
			AutoStart: autoStart,
			Device:    &dev,
			Topics: oneTopic(uniqueTopic(), single(
				ctx,
				jsonMessage("Reading", nil, jsonField("v", "/v", icd.FloatJSONField{})),
				data,
			)),
			StartOffset: kafka.StartOffsetEarliest,
		}
	}
	writeConfig := func(ctx context.Context, dev kcluster.Key, autoStart bool) any {
		GinkgoHelper()
		_, data := createIndexed(ctx, telem.Float64T)
		m := jsonMessage(
			"Setpoint", nil, jsonField("value", "/value", icd.FloatJSONField{}),
		)
		ic := createICD(ctx, m)
		return kafka.WriteConfig{
			AutoStart: autoStart,
			Device:    &dev,
			Targets: []kafka.WriteTarget{
				writeTarget(uniqueTopic(), ic, m, command(m, 0, data)),
			},
		}
	}
	type buildConfig = func(ctx context.Context, dev kcluster.Key, autoStart bool) any

	DescribeTable("Should report a task that fails to auto-start at boot",
		func(ctx SpecContext, typ string, build buildConfig) {
			dev := createCluster(
				ctx, kafka.Properties{Brokers: []string{"127.0.0.1:1"}},
			)
			t := newTask(ctx, typ, build(ctx, dev.Key, true))
			Expect(f.ConfigureTask(ctx, t, driver.NoCommand)).Error().
				To(MatchError(ContainSubstring("connecting to cluster")))
			stat := taskStatus(ctx, t)
			Expect(stat.Variant).To(Equal(status.VariantError))
			Expect(stat.Details.Running).To(BeFalse())
		},
		Entry("read", kafka.ReadTaskType, readConfig),
		Entry("write", kafka.WriteTaskType, writeConfig),
	)

	DescribeTable("Should leave the start to the start command of a deploy",
		func(ctx SpecContext, typ string, build buildConfig) {
			dev := createCluster(
				ctx, kafka.Properties{Brokers: []string{"127.0.0.1:1"}},
			)
			t := newTask(ctx, typ, build(ctx, dev.Key, true))
			dt := MustSucceed(f.ConfigureTask(ctx, t, "cmd-1"))
			StartRun(dt.Run)
			Expect(dt.Stop(ctx)).To(Succeed())
			Expect(statusSvc.NewRetrieve[task.StatusDetails]().
				Where(status.MatchOwners[task.StatusDetails](t.ResourceID())).
				Entry(&task.Status{}).
				Exec(ctx, db)).To(MatchError(query.ErrNotFound))
		},
		Entry("read", kafka.ReadTaskType, readConfig),
		Entry("write", kafka.WriteTaskType, writeConfig),
	)

	DescribeTable("Should answer a command that needs no work with the current state",
		func(ctx SpecContext, typ string, build buildConfig) {
			dev := createCluster(ctx, clusterProperties())
			t := newTask(ctx, typ, build(ctx, dev.Key, false))
			dt := MustSucceed(f.ConfigureTask(ctx, t, "cmd-1"))
			DeferCleanup(func(ctx SpecContext) { Expect(dt.Stop(ctx)).To(Succeed()) })
			StartRun(dt.Run)
			exec := func(cmd, key string) task.Status {
				GinkgoHelper()
				Expect(dt.Exec(ctx, task.Command{Task: t.Key, Type: cmd, Key: key})).
					To(Succeed())
				return taskStatus(ctx, t)
			}
			stat := exec("stop", "cmd-2")
			Expect(stat.Details.Cmd).To(Equal("cmd-2"))
			Expect(stat.Details.Running).To(BeFalse())
			Expect(exec("start", "cmd-3").Details.Running).To(BeTrue())
			stat = exec("start", "cmd-4")
			Expect(stat.Details.Cmd).To(Equal("cmd-4"))
			Expect(stat.Details.Running).To(BeTrue())
			Expect(stat.Variant).To(Equal(status.VariantSuccess))
		},
		Entry("read", kafka.ReadTaskType, readConfig),
		Entry("write", kafka.WriteTaskType, writeConfig),
	)

	DescribeTable("Should reject an unknown command",
		func(ctx SpecContext, typ string, build buildConfig) {
			dev := createCluster(ctx, clusterProperties())
			t := newTask(ctx, typ, build(ctx, dev.Key, false))
			dt := MustSucceed(f.ConfigureTask(ctx, t, "cmd-1"))
			DeferCleanup(func(ctx SpecContext) { Expect(dt.Stop(ctx)).To(Succeed()) })
			StartRun(dt.Run)
			Expect(dt.Exec(ctx, task.Command{Task: t.Key, Type: "bogus"})).
				To(MatchError(driver.ErrUnsupportedCommand))
		},
		Entry("read", kafka.ReadTaskType, readConfig),
		Entry("write", kafka.WriteTaskType, writeConfig),
	)

	DescribeTable("Should reject a cluster that does not exist",
		func(ctx SpecContext, typ string, build buildConfig) {
			t := newTask(ctx, typ, build(ctx, uuid.New(), false))
			Expect(f.ConfigureTask(ctx, t, "cmd-1")).Error().
				To(MatchError(query.ErrNotFound))
		},
		Entry("read", kafka.ReadTaskType, readConfig),
		Entry("write", kafka.WriteTaskType, writeConfig),
	)

	DescribeTable("Should reject a config with no cluster",
		func(ctx SpecContext, typ string, build buildConfig) {
			cfg := toJSON(build(ctx, uuid.New(), false))
			delete(cfg, "device")
			t := newTask(ctx, typ, cfg)
			Expect(f.ConfigureTask(ctx, t, "cmd-1")).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("device: the task names no cluster")),
			))
		},
		Entry("read", kafka.ReadTaskType, readConfig),
		Entry("write", kafka.WriteTaskType, writeConfig),
	)
})
