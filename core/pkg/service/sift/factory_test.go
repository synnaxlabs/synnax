// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package sift_test

import (
	"context"
	"fmt"
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/driver"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/ranger"
	"github.com/synnaxlabs/synnax/pkg/service/sift"
	"github.com/synnaxlabs/synnax/pkg/service/sift/environment"
	"github.com/synnaxlabs/synnax/pkg/service/sift/fake"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/x/breaker"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/kv"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

const fakeKey = "sift-api-key"

// failingKV fails every commit, so that no status write lands.
type failingKV struct{ kv.DB }

func (f failingKV) OpenTx() kv.Tx { return failingTx{Tx: f.DB.OpenTx()} }

type failingTx struct{ kv.Tx }

func (failingTx) Commit(context.Context, ...any) error {
	return errors.New("the disk is full")
}

var _ = Describe("Factory", func() {
	var f driver.Factory

	BeforeEach(func() {
		f = openFactory(factoryConfig())
	})

	Describe("OpenFactory", func() {
		DescribeTable(
			"Should require each service",
			func(
				ctx SpecContext,
				field string,
				unset func(*sift.FactoryConfig),
			) {
				cfg := factoryConfig()
				unset(&cfg)
				Expect(sift.OpenFactory(ctx, cfg)).Error().To(And(
					MatchError(validate.ErrValidation),
					MatchError(field+": must be non-nil"),
				))
			},
			Entry("db", "db", func(c *sift.FactoryConfig) { c.DB = nil }),
			Entry("status", "status", func(c *sift.FactoryConfig) { c.Status = nil }),
			Entry("secret", "secret", func(c *sift.FactoryConfig) { c.Secret = nil }),
			Entry(
				"environments",
				"environments",
				func(c *sift.FactoryConfig) { c.Environments = nil },
			),
			Entry(
				"certificate",
				"certificate",
				func(c *sift.FactoryConfig) { c.Certificate = nil },
			),
			Entry("ranger", "ranger", func(c *sift.FactoryConfig) { c.Ranger = nil }),
			Entry(
				"channel",
				"channel",
				func(c *sift.FactoryConfig) { c.Channel = nil },
			),
			Entry("framer", "framer", func(c *sift.FactoryConfig) { c.Framer = nil }),
			Entry("label", "label", func(c *sift.FactoryConfig) { c.Label = nil }),
			Entry("task", "task", func(c *sift.FactoryConfig) { c.Task = nil }),
		)

		It("Should reject a checkpoint interval that is not positive", func(
			ctx SpecContext,
		) {
			cfg := factoryConfig()
			cfg.CheckpointInterval = -telem.Second
			Expect(sift.OpenFactory(ctx, cfg)).Error().
				To(MatchError("checkpoint_interval: must be positive"))
		})

		It("Should reject a retry that the default cap makes invalid", func(
			ctx SpecContext,
		) {
			cfg := factoryConfig()
			cfg.Retry = breaker.Config{BaseInterval: 45 * time.Second}
			Expect(sift.OpenFactory(ctx, cfg)).Error().To(And(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(
					"retry.max_interval: must be zero or at least base_interval",
				)),
			))
		})
	})

	Describe("FactoryConfig", func() {
		It("Should leave the retry zero by default", func() {
			Expect(sift.DefaultFactoryConfig.Retry).To(BeZero())
		})

		It("Should take the retry of the override", func() {
			cfg := sift.FactoryConfig{}.Override(factoryConfig())
			Expect(cfg.Retry.BaseInterval).To(Equal(5 * time.Millisecond))
		})
	})

	Describe("Name", func() {
		It("Should return the Sift make", func() {
			Expect(f.Name()).To(Equal(sift.Make))
		})
	})

	Describe("InitialTasks", func() {
		It("Should return one scan task", func() {
			Expect(f.InitialTasks()).To(HaveExactElements(
				HaveField("Type", sift.ScanTaskType),
			))
		})
	})

	Describe("ConfigureTask", func() {
		It("Should not handle another task type", func(ctx SpecContext) {
			t := task.Task{
				Key:  uuid.New(),
				Rack: new(rackSvc.EmbeddedKey),
				Type: "kafka_read",
			}
			Expect(f.ConfigureTask(ctx, t, driver.NoCommand)).Error().
				To(MatchError(driver.ErrTaskNotHandled))
		})

		It("Should reject a scan rate that is not positive", func(ctx SpecContext) {
			t := task.Task{
				Key:    uuid.New(),
				Rack:   new(rackSvc.EmbeddedKey),
				Type:   sift.ScanTaskType,
				Config: msgpack.EncodedJSON{"rate": -1},
			}
			Expect(f.ConfigureTask(ctx, t, driver.NoCommand)).Error().
				To(MatchError(ContainSubstring("rate")))
		})

		It(
			"Should reject a scan rate above 1 GHz",
			func(ctx SpecContext) {
				t := task.Task{
					Key:    uuid.New(),
					Rack:   new(rackSvc.EmbeddedKey),
					Type:   sift.ScanTaskType,
					Config: msgpack.EncodedJSON{"rate": 2e9},
				}
				Expect(f.ConfigureTask(ctx, t, driver.NoCommand)).Error().To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(
						ContainSubstring("rate: must be less than or equal to 1e+09"),
					),
				))
			},
		)

		It("Should release the rack when the scan task fails to start",
			func(ctx SpecContext) {
				cfg := factoryConfig()
				cfg.DB = gorp.Wrap(failingKV{DB: db.DB})
				f := openFactory(cfg)
				for range 2 {
					t := newTask(
						ctx,
						sift.ScanTaskType,
						msgpack.EncodedJSON{"rate": 50},
					)
					Expect(f.ConfigureTask(ctx, t, driver.NoCommand)).Error().
						To(MatchError("the disk is full"))
				}
			})

		It("Should run one scan task for each rack", func(ctx SpecContext) {
			cfg := msgpack.EncodedJSON{"rate": 50}
			first := newTask(ctx, sift.ScanTaskType, cfg)
			second := newTask(ctx, sift.ScanTaskType, cfg)
			dt := MustSucceed(f.ConfigureTask(ctx, first, driver.NoCommand))
			StartRun(dt.Run)
			Expect(f.ConfigureTask(ctx, second, driver.NoCommand)).Error().To(And(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("the rack already has a Sift scan task")),
			))
			By("Reconfiguring the scan task that runs")
			Expect(dt.Stop(ctx)).To(Succeed())
			dt = MustSucceed(f.ConfigureTask(ctx, first, driver.NoCommand))
			StartRun(dt.Run)
			Expect(dt.Stop(ctx)).To(Succeed())
			By("Running the other scan task once the first stops")
			dt = MustSucceed(f.ConfigureTask(ctx, second, driver.NoCommand))
			StartRun(dt.Run)
			Expect(dt.Stop(ctx)).To(Succeed())
		})

		DescribeTable("Should start a scan task only at boot",
			func(ctx SpecContext, cmdKey string, running bool) {
				t := newTask(ctx, sift.ScanTaskType, msgpack.EncodedJSON{"rate": 50})
				dt := MustSucceed(f.ConfigureTask(ctx, t, cmdKey))
				DeferCleanup(
					func(ctx SpecContext) { Expect(dt.Stop(ctx)).To(Succeed()) },
				)
				StartRun(dt.Run)
				stat, err := taskStatus(ctx, t)
				Expect(errors.Skip(err, query.ErrNotFound)).To(Succeed())
				Expect(stat.Details.Running).To(Equal(running))
			},
			Entry("at boot", driver.NoCommand, true),
			Entry("for a start command", "cmd-1", false),
		)

		It("Should keep the rack for a scan task built while it still runs",
			func(ctx SpecContext) {
				cfg := msgpack.EncodedJSON{"rate": 50}
				first := newTask(ctx, sift.ScanTaskType, cfg)
				second := newTask(ctx, sift.ScanTaskType, cfg)
				old := MustSucceed(f.ConfigureTask(ctx, first, driver.NoCommand))
				StartRun(old.Run)
				built := MustSucceed(f.ConfigureTask(ctx, first, driver.NoCommand))
				StartRun(built.Run)
				Expect(old.Stop(ctx)).To(Succeed())
				Expect(f.ConfigureTask(ctx, second, driver.NoCommand)).Error().
					To(MatchError(ContainSubstring("the rack already has a Sift scan task")))
				Expect(built.Stop(ctx)).To(Succeed())
				By("Releasing the rack when the last instance stops")
				dt := MustSucceed(f.ConfigureTask(ctx, second, driver.NoCommand))
				StartRun(dt.Run)
				Expect(dt.Stop(ctx)).To(Succeed())
			})
	})

	Describe("Scan task", func() {
		var (
			server *fake.Server
			t      task.Task
			dt     driver.Task
		)

		BeforeEach(func(ctx SpecContext) {
			server = MustOpen(fake.Open(fake.Config{
				APIKey: fakeKey,
				Assets: []string{"stand", "pad"},
			}))
			t = newTask(ctx, sift.ScanTaskType, msgpack.EncodedJSON{"rate": 50})
			dt = MustSucceed(f.ConfigureTask(ctx, t, driver.NoCommand))
			DeferCleanup(func(ctx SpecContext) { Expect(dt.Stop(ctx)).To(Succeed()) })
			StartRun(dt.Run)
		})

		exec := func(ctx context.Context, typ string, args any) task.Status {
			GinkgoHelper()
			return execCommand(ctx, dt, t, typ, args)
		}

		Describe("Check", func() {
			It("Should mark an environment that reaches Sift as connected",
				func(ctx SpecContext) {
					dev := createEnvironment(ctx, sift.Properties{
						URI:    server.Address(),
						APIKey: createAPIKey(ctx, fakeKey),
					})
					Eventually(func() environment.Status {
						return environmentStatus(ctx, dev)
					}).Should(SatisfyAll(
						HaveField("Variant", status.VariantSuccess),
						HaveField("Message", "Connected to Sift"),
					))
				})

			It("Should keep the error status of an environment with no API key",
				func(ctx SpecContext) {
					dev := createEnvironment(
						ctx,
						sift.Properties{URI: server.Address()},
					)
					Consistently(func() environment.Status {
						return environmentStatus(ctx, dev)
					}).Should(SatisfyAll(
						HaveField("Variant", status.VariantError),
						HaveField("Message", "API key not set"),
					))
				})

			It("Should warn about an environment with a wrong API key",
				func(ctx SpecContext) {
					dev := createEnvironment(ctx, sift.Properties{
						URI:    server.Address(),
						APIKey: createAPIKey(ctx, "wrong"),
					})
					Eventually(func() environment.Status {
						return environmentStatus(ctx, dev)
					}).Should(SatisfyAll(
						HaveField("Variant", status.VariantWarning),
						HaveField("Message", "Failed to connect to Sift"),
						HaveField(
							"Description",
							ContainSubstring("rejected the API key"),
						),
					))
				})
		})

		It("Should reject a command it does not know", func(ctx SpecContext) {
			stat := exec(ctx, "restart", map[string]any{})
			Expect(stat.Variant).To(Equal(status.VariantError))
			Expect(stat.Message).To(Equal("Failed to execute command"))
			Expect(stat.Description).To(Equal(
				"The task does not accept the 'restart' command.",
			))
		})

		Describe("list_assets", func() {
			It("Should list the assets of every page", func(ctx SpecContext) {
				// Sift returns at most 1000 assets in a page.
				names := make([]string, 1001)
				for i := range names {
					names[i] = fmt.Sprintf("asset-%04d", i)
				}
				paged := MustOpen(
					fake.Open(fake.Config{APIKey: fakeKey, Assets: names}),
				)
				dev := createEnvironment(ctx, sift.Properties{
					URI:    paged.Address(),
					APIKey: createAPIKey(ctx, fakeKey),
				})
				stat := exec(ctx, "list_assets", map[string]any{"environment": dev.Key})
				Expect(stat.Variant).To(Equal(status.VariantSuccess))
				Expect(stat.Details.Data).To(HaveKeyWithValue("assets", SatisfyAll(
					HaveLen(len(names)),
					ContainElement(names[len(names)-1]),
				)))
			})

			It("Should refuse to list the assets of an environment with no API key",
				func(ctx SpecContext) {
					dev := createEnvironment(
						ctx,
						sift.Properties{URI: server.Address()},
					)
					stat := exec(
						ctx,
						"list_assets",
						map[string]any{"environment": dev.Key},
					)
					Expect(stat.Variant).To(Equal(status.VariantError))
					Expect(stat.Description).To(ContainSubstring(
						"Sift environment " + dev.Name + " has no API key",
					))
				})

			It("Should list the assets the environment can see", func(ctx SpecContext) {
				dev := createEnvironment(ctx, sift.Properties{
					URI:    server.Address(),
					APIKey: createAPIKey(ctx, fakeKey),
				})
				stat := exec(ctx, "list_assets", map[string]any{"environment": dev.Key})
				Expect(stat.Variant).To(Equal(status.VariantSuccess))
				Expect(stat.Details.Data).To(SatisfyAll(
					HaveKeyWithValue("assets", ConsistOf("pad", "stand")),
					HaveKeyWithValue("last", ""),
				))
			})

			It("Should return the asset of the newest upload to the environment",
				func(ctx SpecContext) {
					dev := createEnvironment(ctx, sift.Properties{
						URI:    server.Address(),
						APIKey: createAPIKey(ctx, fakeKey),
					})
					record := func(env environment.Key, asset string) {
						GinkgoHelper()
						s := sift.UploadStatus{
							Key:     "sift_upload:" + uuid.NewV7().String(),
							Name:    asset,
							Variant: status.VariantSuccess,
							Message: "Uploaded to Sift",
							Time:    telem.Now(),
							Details: sift.UploadDetails{Device: env, Asset: asset},
						}
						Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
							return statusSvc.NewWriter(tx).Set(ctx, &s)
						})).To(Succeed())
					}
					record(dev.Key, "stand")
					record(dev.Key, "pad")
					record(uuid.New(), "rig")
					stat := exec(
						ctx,
						"list_assets",
						map[string]any{"environment": dev.Key},
					)
					Expect(stat.Details.Data).To(HaveKeyWithValue("last", "pad"))
				})

			It("Should fail for an environment that does not exist",
				func(ctx SpecContext) {
					stat := exec(
						ctx,
						"list_assets",
						map[string]any{"environment": uuid.New()},
					)
					Expect(stat.Variant).To(Equal(status.VariantError))
				},
			)

			It("Should fail for an environment on another rack", func(ctx SpecContext) {
				r := rack.Rack{
					Name:         "Other",
					Integrations: []rack.Integration{environment.Integration},
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return rackSvc.NewWriter(tx).Create(ctx, &r)
				})).To(Succeed())
				var e environment.Environment
				e.SetDefaults()
				e.Rack = r.Key
				e.Name = "Other"
				e.Address.Host = "127.0.0.1"
				e.APIKey = new(createAPIKey(ctx, fakeKey))
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return siftSvc.Environments.NewWriter(tx).Create(ctx, &e)
				})).To(Succeed())
				stat := exec(ctx, "list_assets", map[string]any{"environment": e.Key})
				Expect(stat.Variant).To(Equal(status.VariantError))
				Expect(stat.Description).To(ContainSubstring("belongs to another rack"))
			})

			It("Should say that a closed port refused the connection",
				func(ctx SpecContext) {
					dev := createEnvironment(ctx, sift.Properties{
						URI:    "127.0.0.1:1",
						APIKey: createAPIKey(ctx, fakeKey),
					})
					stat := exec(
						ctx,
						"list_assets",
						map[string]any{"environment": dev.Key},
					)
					Expect(stat.Variant).To(Equal(status.VariantError))
					Expect(stat.Message).To(Equal("Failed to reach Sift"))
					Expect(stat.Description).To(Equal(
						"Could not reach 127.0.0.1:1: the connection was refused. Check " +
							"the address, and that the network of the Core can reach Sift.",
					))
				})
		})

		Describe("list_uploads", func() {
			record := func(ctx SpecContext, rng *ranger.Key) string {
				GinkgoHelper()
				s := sift.UploadStatus{
					Key:     "sift_upload:" + uuid.NewV7().String(),
					Name:    "upload",
					Variant: status.VariantSuccess,
					Message: "Uploaded to Sift",
					Time:    telem.Now(),
					Details: sift.UploadDetails{Range: rng, Asset: "stand"},
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return statusSvc.NewWriter(tx).Set(ctx, &s)
				})).To(Succeed())
				return s.Key
			}

			It(
				"Should list the uploads of a range, newest first",
				func(ctx SpecContext) {
					rng, other := uuid.NewV7(), uuid.NewV7()
					first := record(ctx, &rng)
					record(ctx, &other)
					second := record(ctx, &rng)
					stat := exec(ctx, "list_uploads", map[string]any{"range": rng})
					Expect(stat.Variant).To(Equal(status.VariantSuccess))
					Expect(stat.Details.Data).To(
						HaveKeyWithValue("uploads", Equal([]any{second, first})),
					)
				},
			)

			It("Should list no uploads for a range with none", func(ctx SpecContext) {
				stat := exec(ctx, "list_uploads", map[string]any{"range": uuid.NewV7()})
				Expect(stat.Details.Data).To(HaveKeyWithValue("uploads", BeEmpty()))
			})

			It("Should reject a command without a range", func(ctx SpecContext) {
				record(ctx, nil)
				stat := exec(ctx, "list_uploads", map[string]any{})
				Expect(stat.Variant).To(Equal(status.VariantError))
				Expect(stat.Description).To(Equal("Range: required."))
			})
		})
	})
})
