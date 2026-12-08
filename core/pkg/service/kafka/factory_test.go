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
	"crypto/tls"
	"encoding/pem"
	"net"
	"strconv"
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/security/cert"
	"github.com/synnaxlabs/synnax/pkg/service/driver"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/kafka"
	kcluster "github.com/synnaxlabs/synnax/pkg/service/kafka/cluster"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/x/address"
	xfs "github.com/synnaxlabs/x/io/fs"
	xnet "github.com/synnaxlabs/x/net"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
	"github.com/twmb/franz-go/pkg/kfake"
)

var _ = Describe("Factory", func() {
	var f driver.Factory
	BeforeEach(func() { f = newFactory() })

	Describe("NewFactory", func() {
		// services returns a config that holds every required service.
		services := func() kafka.FactoryConfig {
			return kafka.FactoryConfig{
				DB:          db,
				Device:      deviceSvc,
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
				"device",
				func(c *kafka.FactoryConfig) { c.Device = nil },
				"device: must be non-nil",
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
			DeferCleanup(func() { Expect(dt.Stop()).To(Succeed()) })
			StartRun(dt.Run)
			Expect(taskStatus(ctx, t).Details.Running).To(BeTrue())
		})

		It("Should leave the start of a scan task to the start command of a deploy",
			func(ctx SpecContext) {
				t := newTask(ctx, kafka.ScanTaskType, map[string]any{"rate": 2})
				dt := MustSucceed(f.ConfigureTask(ctx, t, "cmd-1"))
				DeferCleanup(func() { Expect(dt.Stop()).To(Succeed()) })
				StartRun(dt.Run)
				Expect(statusSvc.NewRetrieve[task.StatusDetails]().
					Where(status.MatchOwners[task.StatusDetails](t.ResourceID())).
					Entry(&task.Status{}).
					Exec(ctx, db)).To(MatchError(query.ErrNotFound))
			},
		)

		DescribeTable("Should write an error status for an invalid config",
			func(ctx SpecContext, cmd string) {
				dev := createDevice(ctx, clusterProperties())
				t := newTask(
					ctx,
					kafka.WriteTaskType,
					kafka.WriteConfig{Device: dev.Key},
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

	// readConfig and writeConfig build a minimal task config on dev.
	readConfig := func(ctx context.Context, dev device.Key, autoStart bool) any {
		GinkgoHelper()
		_, data := createIndexed(ctx, telem.Float64T)
		return kafka.ReadConfig{
			AutoStart: autoStart,
			Device:    dev,
			Topics: oneTopic(uniqueTopic(), single(
				ctx,
				jsonMessage("Reading", nil, jsonField("v", "/v", icd.FloatJSONField{})),
				data,
			)),
			StartOffset: kafka.StartOffsetEarliest,
		}
	}
	writeConfig := func(ctx context.Context, dev device.Key, autoStart bool) any {
		GinkgoHelper()
		_, data := createIndexed(ctx, telem.Float64T)
		m := jsonMessage(
			"Setpoint", nil, jsonField("value", "/value", icd.FloatJSONField{}),
		)
		ic := createICD(ctx, m)
		return kafka.WriteConfig{
			AutoStart: autoStart,
			Device:    dev,
			Targets: []kafka.WriteTarget{
				writeTarget(uniqueTopic(), ic, m, command(m, 0, data)),
			},
		}
	}
	type buildConfig = func(ctx context.Context, dev device.Key, autoStart bool) any

	DescribeTable("Should report a task that fails to auto-start at boot",
		func(ctx SpecContext, typ string, build buildConfig) {
			dev := createDevice(ctx, kafka.Properties{Brokers: []string{"127.0.0.1:1"}})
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
			dev := createDevice(ctx, kafka.Properties{Brokers: []string{"127.0.0.1:1"}})
			t := newTask(ctx, typ, build(ctx, dev.Key, true))
			dt := MustSucceed(f.ConfigureTask(ctx, t, "cmd-1"))
			StartRun(dt.Run)
			Expect(dt.Stop()).To(Succeed())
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
			dev := createDevice(ctx, clusterProperties())
			t := newTask(ctx, typ, build(ctx, dev.Key, false))
			dt := MustSucceed(f.ConfigureTask(ctx, t, "cmd-1"))
			DeferCleanup(func() { Expect(dt.Stop()).To(Succeed()) })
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
			dev := createDevice(ctx, clusterProperties())
			t := newTask(ctx, typ, build(ctx, dev.Key, false))
			dt := MustSucceed(f.ConfigureTask(ctx, t, "cmd-1"))
			DeferCleanup(func() { Expect(dt.Stop()).To(Succeed()) })
			StartRun(dt.Run)
			Expect(dt.Exec(ctx, task.Command{Task: t.Key, Type: "bogus"})).
				To(MatchError(driver.ErrUnsupportedCommand))
		},
		Entry("read", kafka.ReadTaskType, readConfig),
		Entry("write", kafka.WriteTaskType, writeConfig),
	)

	DescribeTable("Should reject a device that is not a Kafka cluster",
		func(ctx SpecContext, typ string, build buildConfig) {
			dev := device.Device{
				Key:        uuid.New().String(),
				Rack:       rackSvc.EmbeddedKey,
				Location:   "elsewhere",
				Make:       "other",
				Model:      "box",
				Name:       "box-" + uuid.New().String()[:8],
				Configured: true,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return deviceSvc.NewWriter(tx).Create(ctx, &dev)
			})).To(Succeed())
			t := newTask(ctx, typ, build(ctx, dev.Key, false))
			Expect(f.ConfigureTask(ctx, t, "cmd-1")).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("is not a Kafka cluster")),
			))
			Expect(taskStatus(ctx, t).Message).To(Equal("Failed to configure task"))
		},
		Entry("read", kafka.ReadTaskType, readConfig),
		Entry("write", kafka.WriteTaskType, writeConfig),
	)

	DescribeTable("Should reject a device whose properties do not parse",
		func(ctx SpecContext, typ string, build buildConfig) {
			dev := device.Device{
				Key:        uuid.New().String(),
				Rack:       rackSvc.EmbeddedKey,
				Location:   "kafka",
				Make:       kafka.Make,
				Model:      "cluster",
				Name:       "cluster-" + uuid.New().String()[:8],
				Configured: true,
				Properties: toJSON(map[string]any{"brokers": "localhost:9092"}),
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return deviceSvc.NewWriter(tx).Create(ctx, &dev)
			})).To(Succeed())
			t := newTask(ctx, typ, build(ctx, dev.Key, false))
			Expect(f.ConfigureTask(ctx, t, "cmd-1")).Error().
				To(MatchError(ContainSubstring("parsing properties")))
		},
		Entry("read", kafka.ReadTaskType, readConfig),
		Entry("write", kafka.WriteTaskType, writeConfig),
	)

	DescribeTable("Should reject a cluster whose settings cannot open a client, and "+
		"say to edit the cluster settings",
		func(ctx SpecContext, typ string, build buildConfig) {
			dev := createDevice(ctx, kafka.Properties{})
			t := newTask(ctx, typ, build(ctx, dev.Key, false))
			const description = "The cluster has no brokers. Edit the cluster settings."
			Expect(f.ConfigureTask(ctx, t, "cmd-1")).Error().To(MatchError(
				driver.Failure{
					Message:     "Invalid cluster settings",
					Description: description,
				},
			))
			stat := taskStatus(ctx, t)
			Expect(stat.Message).To(Equal("Failed to configure task"))
			Expect(stat.Description).To(Equal(description))
		},
		Entry("read", kafka.ReadTaskType, readConfig),
		Entry("write", kafka.WriteTaskType, writeConfig),
	)

	DescribeTable("Should reject an unknown device",
		func(ctx SpecContext, typ string, build buildConfig) {
			t := newTask(ctx, typ, build(ctx, uuid.New().String(), false))
			Expect(f.ConfigureTask(ctx, t, "cmd-1")).Error().
				To(MatchError(query.ErrNotFound))
		},
		Entry("read", kafka.ReadTaskType, readConfig),
		Entry("write", kafka.WriteTaskType, writeConfig),
	)

	Describe("Scan task", func() {
		var (
			dt driver.Task
			t  task.Task
		)
		BeforeEach(func(ctx SpecContext) {
			t = newTask(ctx, kafka.ScanTaskType, map[string]any{"rate": 2})
			dt = MustSucceed(f.ConfigureTask(ctx, t, driver.NoCommand))
			DeferCleanup(func() { Expect(dt.Stop()).To(Succeed()) })
			StartRun(dt.Run)
		})

		// useShortTimeouts runs the scan task again on a factory from
		// newShortTimeoutFactory.
		useShortTimeouts := func(ctx SpecContext) {
			GinkgoHelper()
			Expect(dt.Stop()).To(Succeed())
			dt = MustSucceed(
				newShortTimeoutFactory().ConfigureTask(ctx, t, driver.NoCommand),
			)
			StartRun(dt.Run)
		}

		// testConnection runs test_connection against props and returns the status
		// that answers it.
		testConnection := func(ctx SpecContext, props kafka.Properties) task.Status {
			GinkgoHelper()
			key := uuid.New().String()
			Expect(dt.Exec(ctx, task.Command{
				Task: t.Key,
				Type: "test_connection",
				Key:  key,
				Args: toJSON(map[string]any{"connection": props}),
			})).To(Succeed())
			var stat task.Status
			Eventually(func(g Gomega) {
				stat = taskStatus(ctx, t)
				g.Expect(stat.Details.Cmd).To(Equal(key))
			}).WithTimeout(15 * time.Second).Should(Succeed())
			return stat
		}
		expectSuccess := func(stat task.Status) {
			GinkgoHelper()
			Expect(stat.Variant).To(Equal(status.VariantSuccess))
			Expect(stat.Message).To(Equal("Command executed successfully"))
		}
		expectFailure := func(stat task.Status, message string) {
			GinkgoHelper()
			Expect(stat.Variant).To(Equal(status.VariantError))
			Expect(stat.Message).To(Equal(message))
			Expect(stat.Description).ToNot(BeEmpty())
		}
		expectInvalid := func(stat task.Status, reason string) {
			GinkgoHelper()
			Expect(stat.Variant).To(Equal(status.VariantError))
			Expect(stat.Message).To(Equal("Invalid cluster settings"))
			Expect(stat.Description).To(And(
				ContainSubstring(reason),
				HaveSuffix(". Edit the cluster settings."),
			))
			Expect(stat.Details.Data).To(BeEmpty())
		}

		It("Should connect to a live cluster", func(ctx SpecContext) {
			expectSuccess(testConnection(ctx, clusterProperties()))
		})

		It("Should stop at a broker that does not answer", func(ctx SpecContext) {
			addr := closedAddress()
			stat := testConnection(ctx, kafka.Properties{Brokers: []string{addr}})
			expectFailure(stat, "Failed to reach broker")
			Expect(stat.Description).To(HavePrefix("Could not reach " + addr))
		})

		It("Should dial the default port of a broker address with no port",
			func(ctx SpecContext) {
				stat := testConnection(
					ctx,
					kafka.Properties{Brokers: []string{"kafka.invalid"}},
				)
				expectFailure(stat, "Failed to reach broker")
				Expect(stat.Description).
					To(HavePrefix("Could not reach kafka.invalid:9092: "))
			},
		)

		It("Should connect through a seed broker after one that does not answer",
			func(ctx SpecContext) {
				brokers := append([]string{closedAddress()}, cluster.ListenAddrs()...)
				expectSuccess(testConnection(ctx, kafka.Properties{Brokers: brokers}))
			},
		)

		It("Should reject properties with no brokers", func(ctx SpecContext) {
			expectInvalid(
				testConnection(ctx, kafka.Properties{}),
				"The cluster has no brokers.",
			)
		})

		Describe("TLS", func() {
			var (
				brokers []string
				caPEM   string
				curves  func() []tls.CurveID
			)
			BeforeEach(func() {
				certs := MustSucceed(
					cert.NewFactory(cert.FactoryConfig{FS: xfs.NewMem()}),
				)
				Expect(certs.CreateCAPair()).To(Succeed())
				ca := MustSucceed(certs.Loader.LoadCAs())[0]
				caPEM = string(
					pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ca.Raw}),
				)
				leaf := MustSucceed(certs.SignNodeCert([]address.Address{"127.0.0.1"}))
				serverCfg := &tls.Config{Certificates: []tls.Certificate{*leaf}}
				curves = RecordCurves(serverCfg)
				tlsCluster := MustSucceed(kfake.NewCluster(
					kfake.NumBrokers(1),
					kfake.TLS(serverCfg),
				))
				DeferCleanup(tlsCluster.Close)
				brokers = tlsCluster.ListenAddrs()
			})

			It(
				"Should connect to a broker signed by the given CA",
				func(ctx SpecContext) {
					expectSuccess(
						testConnection(ctx, kafka.Properties{
							Brokers:       brokers,
							Secure:        true,
							CaCertificate: caPEM,
						}),
					)
				},
			)

			It(
				"Should negotiate a hybrid post-quantum key exchange with each broker",
				func(ctx SpecContext) {
					expectSuccess(
						testConnection(ctx, kafka.Properties{
							Brokers:       brokers,
							Secure:        true,
							CaCertificate: caPEM,
						}),
					)
					Eventually(curves).Should(SatisfyAll(
						Not(BeEmpty()),
						HaveEach(tls.X25519MLKEM768),
					))
				},
			)

			It("Should reject a broker signed by a CA outside the system roots",
				func(ctx SpecContext) {
					expectFailure(
						testConnection(
							ctx,
							kafka.Properties{Brokers: brokers, Secure: true},
						),
						"Certificate not trusted",
					)
				},
			)

			It("Should reject a CA certificate without TLS", func(ctx SpecContext) {
				expectInvalid(testConnection(ctx, kafka.Properties{
					Brokers:       brokers,
					CaCertificate: caPEM,
				}), "The CA certificate requires TLS.")
			})

			It(
				"Should fail the TLS stage of a broker without TLS",
				func(ctx SpecContext) {
					useShortTimeouts(ctx)
					props := clusterProperties()
					props.Secure = true
					expectFailure(
						testConnection(ctx, props),
						"TLS handshake failed",
					)
				},
			)

			It("Should reject a CA certificate that is not PEM", func(ctx SpecContext) {
				expectInvalid(testConnection(ctx, kafka.Properties{
					Brokers:       brokers,
					Secure:        true,
					CaCertificate: "not a certificate",
				}), "The CA certificate holds no PEM-encoded certificate.")
			})
		})

		Describe("SASL", func() {
			var brokers []string
			BeforeEach(func() {
				saslCluster := MustSucceed(kfake.NewCluster(
					kfake.NumBrokers(1),
					kfake.EnableSASL(),
					kfake.Superuser("PLAIN", "plain-user", "plain-pass"),
					kfake.Superuser("SCRAM-SHA-256", "scram256-user", "scram256-pass"),
					kfake.Superuser("SCRAM-SHA-512", "scram512-user", "scram512-pass"),
				))
				DeferCleanup(saslCluster.Close)
				brokers = saslCluster.ListenAddrs()
			})

			DescribeTable(
				"Should authenticate with each mechanism",
				func(ctx SpecContext, variant kafka.SASLVariant) {
					expectSuccess(
						testConnection(ctx, kafka.Properties{
							Brokers: brokers,
							Sasl:    kafka.SASL{Variant: variant},
						}),
					)
				},
				Entry(
					"plain",
					kafka.PlainSASL{Username: "plain-user", Password: "plain-pass"},
				),
				Entry(
					"SCRAM-SHA-256",
					kafka.ScramSha256SASL{
						Username: "scram256-user",
						Password: "scram256-pass",
					},
				),
				Entry(
					"SCRAM-SHA-512",
					kafka.ScramSha512SASL{
						Username: "scram512-user",
						Password: "scram512-pass",
					},
				),
			)

			It("Should fail to connect without credentials", func(ctx SpecContext) {
				expectFailure(
					testConnection(ctx, kafka.Properties{
						Brokers: brokers,
						Sasl:    kafka.SASL{Variant: kafka.NoneSASL{}},
					}),
					"Failed to read cluster metadata",
				)
			})

			DescribeTable("Should fail to connect with a wrong password",
				func(ctx SpecContext, variant kafka.SASLVariant) {
					expectFailure(
						testConnection(ctx, kafka.Properties{
							Brokers: brokers,
							Sasl:    kafka.SASL{Variant: variant},
						}),
						"Authentication failed",
					)
				},
				Entry(
					"plain",
					kafka.PlainSASL{Username: "plain-user", Password: "wrong"},
				),
				// The broker closes the connection on a failed SCRAM exchange.
				Entry(
					"SCRAM-SHA-256",
					kafka.ScramSha256SASL{Username: "scram256-user", Password: "wrong"},
				),
			)
		})

		It("Should answer stop and start", func(ctx SpecContext) {
			Expect(dt.Exec(ctx, task.Command{Task: t.Key, Type: "stop", Key: "cmd-5"})).
				To(Succeed())
			stat := taskStatus(ctx, t)
			Expect(stat.Details.Running).To(BeFalse())
			Expect(stat.Details.Cmd).To(Equal("cmd-5"))
			Expect(dt.Exec(ctx, task.Command{
				Task: t.Key, Type: "start", Key: "cmd-6",
			})).To(Succeed())
			stat = taskStatus(ctx, t)
			Expect(stat.Details.Running).To(BeTrue())
			Expect(stat.Details.Cmd).To(Equal("cmd-6"))
		})

		It("Should set the status of every Kafka device on the rack",
			func(ctx SpecContext) {
				live := createDevice(ctx, clusterProperties())
				dead := createDevice(ctx, kafka.Properties{
					Brokers: []string{"127.0.0.1:1"},
				})
				// A new device starts with a default status, so the wait matches the
				// message that the scan writes.
				Eventually(func(g Gomega) {
					g.Expect(deviceStatus(ctx, live).Message).
						To(Equal("Device connected"))
					g.Expect(deviceStatus(ctx, dead).Message).
						To(Equal("Failed to connect"))
				}).WithTimeout(15 * time.Second).Should(Succeed())
				Expect(deviceStatus(ctx, live).Variant).To(Equal(status.VariantSuccess))
				Expect(deviceStatus(ctx, dead).Variant).To(Equal(status.VariantWarning))
				Expect(deviceStatus(ctx, live).Details.Connected).To(BeTrue())
				Expect(deviceStatus(ctx, dead).Details.Connected).To(BeFalse())
			},
		)
	})

	Describe("Typed", func() {
		var typed driver.Factory
		BeforeEach(func() { typed = newFactory(kafka.FactoryConfig{Typed: true}) })

		// createCluster creates a typed cluster on the suite's fake cluster and returns
		// its key.
		createCluster := func(ctx context.Context) device.Key {
			GinkgoHelper()
			r := rack.Rack{Name: "Kafka", Integrations: []string{kcluster.Integration}}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return rackSvc.NewWriter(tx).Create(ctx, &r)
			})).To(Succeed())
			c := kcluster.Cluster{Rack: r.Key, Name: "Plant"}
			c.SetDefaults()
			for _, a := range cluster.ListenAddrs() {
				host, port := MustSucceed2(net.SplitHostPort(a))
				p := uint16(MustSucceed(strconv.ParseUint(port, 10, 16)))
				c.Brokers = append(c.Brokers, xnet.Address{Host: host, Port: &p})
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return kafkaSvc.Clusters.NewWriter(tx).Create(ctx, &c)
			})).To(Succeed())
			return c.Key.String()
		}

		DescribeTable("Should start a task on the typed cluster of its device",
			func(ctx SpecContext, typ string, build buildConfig) {
				key := createCluster(ctx)
				t := newTask(ctx, typ, build(ctx, key, false))
				dt := MustSucceed(typed.ConfigureTask(ctx, t, "cmd-1"))
				DeferCleanup(func() { Expect(dt.Stop()).To(Succeed()) })
				StartRun(dt.Run)
				start := task.Command{Task: t.Key, Type: "start", Key: "cmd-2"}
				Expect(dt.Exec(ctx, start)).To(Succeed())
				Expect(taskStatus(ctx, t).Details.Running).To(BeTrue())
			},
			Entry("read", kafka.ReadTaskType, readConfig),
			Entry("write", kafka.WriteTaskType, writeConfig),
		)

		DescribeTable("Should reject a key of no typed cluster",
			func(ctx SpecContext, typ string, build buildConfig) {
				t := newTask(ctx, typ, build(ctx, uuid.New().String(), false))
				Expect(typed.ConfigureTask(ctx, t, "cmd-1")).Error().
					To(MatchError(query.ErrNotFound))
			},
			Entry("read", kafka.ReadTaskType, readConfig),
			Entry("write", kafka.WriteTaskType, writeConfig),
		)

		DescribeTable("Should reject a device that is not a cluster key",
			func(ctx SpecContext, typ string, build buildConfig) {
				t := newTask(ctx, typ, build(ctx, "not-a-key", false))
				Expect(typed.ConfigureTask(ctx, t, "cmd-1")).Error().
					To(MatchError(validate.ErrValidation))
			},
			Entry("read", kafka.ReadTaskType, readConfig),
			Entry("write", kafka.WriteTaskType, writeConfig),
		)
	})
})
