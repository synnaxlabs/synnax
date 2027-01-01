// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package http_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	bustestutil "github.com/synnaxlabs/synnax/pkg/service/bus/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/enumeration"
	"github.com/synnaxlabs/synnax/pkg/service/http"
	"github.com/synnaxlabs/synnax/pkg/service/http/auth"
	"github.com/synnaxlabs/synnax/pkg/service/http/server"
	"github.com/synnaxlabs/synnax/pkg/service/http/versions/legacy"
	v4 "github.com/synnaxlabs/synnax/pkg/service/http/versions/v4"
	v5 "github.com/synnaxlabs/synnax/pkg/service/http/versions/v5"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	icdtestutil "github.com/synnaxlabs/synnax/pkg/service/icd/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	ontology "github.com/synnaxlabs/synnax/pkg/service/ontology/versions/v0"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/scale"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	tasktestutil "github.com/synnaxlabs/synnax/pkg/service/task/testutil"
	v2 "github.com/synnaxlabs/synnax/pkg/service/task/versions/v2"
	v3 "github.com/synnaxlabs/synnax/pkg/service/task/versions/v3"
	"github.com/synnaxlabs/x/encoding/msgpack"
	xhttp "github.com/synnaxlabs/x/http"
	"github.com/synnaxlabs/x/net"
	"github.com/synnaxlabs/x/patch"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Service", func() {
	var (
		svc   *http.Service
		racks *rack.Service
		tasks *tasktestutil.Tasks
	)
	BeforeEach(func(ctx SpecContext) {
		svc = openService(ctx)
		racks = openRacks(ctx)
		tasks = MustOpen(tasktestutil.OpenTasks(ctx, tasktestutil.TasksConfig{
			DB:      db,
			Channel: channelSvc,
			Status:  statusSvc,
			Rack:    racks,
			Stores:  svc.Stores(),
		}))
	})

	// hash returns the stored config hash of the task with the given key.
	hash := func(ctx context.Context, key task.Key) string {
		GinkgoHelper()
		var t task.Task
		Expect(tasks.NewRetrieve().
			Where(task.MatchKeys(key)).
			Entry(&t).
			Exec(ctx, db)).To(Succeed())
		return t.ConfigHash
	}

	It(
		"Should change the config hash of a task with a new value of the secret that its "+
			"server logs in with",
		func(ctx SpecContext) {
			token := secret.Secret{Variant: secret.StoredSecret{
				Base: secret.Base{Name: uuid.New().String()},
			}}
			var srv server.Server
			srv.SetDefaults()
			srv.Rack, srv.Name = racks.EmbeddedKey, "Weather API "+uuid.New().String()
			srv.Address = net.Address{Host: "10.0.0.5"}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				err := secretSvc.NewWriter(tx).Create(ctx, &token, []byte("hunter2"))
				if err != nil {
					return err
				}
				srv.Auth = auth.Auth{Variant: auth.BearerAuth{Token: token.Base().Key}}
				return svc.Servers.NewWriter(tx).Create(ctx, &srv)
			})).To(Succeed())
			key := MustSucceed(
				tasks.Create(ctx, svc.Read, msgpack.EncodedJSON{"device": srv.Key}),
			)
			before := hash(ctx, key)
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := secretSvc.NewWriter(tx).Apply(
					ctx,
					token.Base().Key,
					secret.NewReplaceValueAction(
						secret.ReplaceValuePayload{Value: "hunter3"},
					),
				)
				return err
			})).To(Succeed())
			Expect(hash(ctx, key)).ToNot(Equal(before))
		},
	)

	Describe("OpenService", func() {
		DescribeTable(
			"Should reject a config with a missing service",
			func(ctx SpecContext, unset func(*http.ServiceConfig), msg string) {
				cfg := http.ServiceConfig{
					DB:          db,
					Channel:     channelSvc,
					ICD:         icdSvc,
					Enumeration: enumerationSvc,
					Status:      statusSvc,
					Secret:      secretSvc,
					Certificate: certSvc,
				}
				unset(&cfg)
				Expect(http.OpenService(ctx, cfg)).Error().To(MatchError(msg))
			},
			Entry(
				"db",
				func(c *http.ServiceConfig) { c.DB = nil },
				"db: must be non-nil",
			),
			Entry(
				"channel",
				func(c *http.ServiceConfig) { c.Channel = nil },
				"channel: must be non-nil",
			),
			Entry(
				"icd",
				func(c *http.ServiceConfig) { c.ICD = nil },
				"icd: must be non-nil",
			),
			Entry(
				"enumeration",
				func(c *http.ServiceConfig) { c.Enumeration = nil },
				"enumeration: must be non-nil",
			),
			Entry(
				"status",
				func(c *http.ServiceConfig) { c.Status = nil },
				"status: must be non-nil",
			),
			Entry(
				"secret",
				func(c *http.ServiceConfig) { c.Secret = nil },
				"secret: must be non-nil",
			),
			Entry(
				"certificate",
				func(c *http.ServiceConfig) { c.Certificate = nil },
				"certificate: must be non-nil",
			),
		)

		It("Should stage the channel and fields of each stored v4 write config",
			func(ctx SpecContext) {
				db := DeferClose(gorp.Wrap(memkv.New()))
				StartRun(db.Run)
				old := v4.WriteConfig{Key: uuid.New(), Endpoints: []v4.WriteEndpoint{{
					Key:     "sp",
					Path:    "/setpoint",
					Channel: v4.ChannelField{Pointer: "/value"},
				}}}
				Expect(gorp.WrapWriter[uuid.UUID, *v4.WriteConfig](db).Set(ctx, &old)).
					To(Succeed())
				enumerations := MustOpen(enumeration.OpenService(
					ctx,
					enumeration.ServiceConfig{DB: db},
				))
				MustOpen(http.OpenService(ctx, http.ServiceConfig{
					DB:      db,
					Channel: channelSvc,
					ICD: MustOpen(icd.OpenService(ctx, icd.ServiceConfig{
						DB:          db,
						ImEx:        imex.NewService(),
						Enumeration: enumerations,
						Scale: MustOpen(
							scale.OpenService(ctx, scale.ServiceConfig{DB: db}),
						),
					})),
					Enumeration: enumerations,
					Status:      statusSvc,
					Secret:      secretSvc,
					Certificate: certSvc,
				}))
				_, closer := MustSucceed2(db.Get(v5.StagedWriteFieldsKVKey(old.Key)))
				Expect(closer.Close()).To(Succeed())
			},
		)

		It(
			"Should move the fields of a write task row from before 0.57 into an ICD",
			func(ctx SpecContext) {
				db := DeferClose(gorp.Wrap(memkv.New()))
				StartRun(db.Run)
				MustOpen(label.OpenService(ctx, label.ServiceConfig{DB: db}))
				statuses := MustOpen(status.OpenService(ctx, status.ServiceConfig{
					DB: db,
				}))
				enumerations := MustOpen(enumeration.OpenService(
					ctx,
					enumeration.ServiceConfig{DB: db},
				))
				svc := MustOpen(http.OpenService(ctx, http.ServiceConfig{
					DB:      db,
					Channel: channelSvc,
					ICD: MustOpen(icd.OpenService(ctx, icd.ServiceConfig{
						DB:          db,
						ImEx:        imex.NewService(),
						Enumeration: enumerations,
						Scale: MustOpen(
							scale.OpenService(ctx, scale.ServiceConfig{DB: db}),
						),
					})),
					Enumeration: enumerations,
					Status:      statuses,
					Secret:      secretSvc,
					Certificate: certSvc,
				}))
				row := v2.Task{
					Key:  uuid.New(),
					Name: "Pump",
					Type: "http_write",
					Config: msgpack.EncodedJSON{"endpoints": []any{map[string]any{
						"key":     "sp",
						"path":    "/setpoint",
						"channel": map[string]any{"pointer": "/value"},
					}}},
				}
				Expect(gorp.NewCreate[v2.Key, *v2.Task]().Entry(&row).Exec(ctx, db)).
					To(Succeed())
				Expect(ontology.DefineResources(ctx, db, resource.ID{
					Type: resource.TypeTask,
					Key:  row.Key.String(),
				})).To(Succeed())
				MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[v2.Key, *v2.Task]{
					DB:   db,
					Name: string(resource.TypeTask),
					Migrations: []gorp.Migration{v3.NewMigration(v3.MigrationConfig{
						Status:  statuses,
						Configs: MustSucceed(config.NewRegistry(svc.Stores()...)),
					})},
				}))
				stored := MustSucceed(svc.Write.Read(ctx, db, row.Key))
				Expect(stored).ToNot(HaveKey("inline"))
				Expect(stored["endpoints"]).To(HaveExactElements(HaveKey("icd")))
			},
		)
	})

	Describe("Stores", func() {
		It("Should expose one store per HTTP task type", func() {
			stores := svc.Stores()
			types := make([]string, len(stores))
			for i, s := range stores {
				types[i] = s.Type()
			}
			Expect(types).To(ConsistOf(
				"http_read",
				"http_write",
				"http_scan",
			))
		})
	})

	Describe("Normalize", func() {
		DescribeTable(
			"Should import both read shapes released Cores stamped at version 2",
			func(ctx SpecContext, data msgpack.EncodedJSON, nanFill bool) {
				dev := uuid.New().String()
				srv := device.TypedKey(dev)
				createServer(ctx, svc, racks.EmbeddedKey, srv)
				data["device"] = dev
				out := MustSucceed(
					MustSucceed(svc.Read.Decode(ctx, 2, data)).Normalize(ctx, db),
				)
				Expect(out).To(HaveKeyWithValue("nan_fill_enabled", nanFill))
				Expect(out).To(HaveKeyWithValue("device", srv.String()))
			},
			Entry("v2", msgpack.EncodedJSON{}, false),
			Entry("v3", msgpack.EncodedJSON{"nan_fill_enabled": true}, true),
		)

		It(
			"Should export read configs above every version released Cores stamped",
			func() {
				Expect(
					svc.Read.Format().Version,
				).To(BeNumerically(">", legacy.LastVersion))
			},
		)
	})

	Describe("Write", func() {
		It("Should store a decoded read config under the given key", func(
			ctx SpecContext,
		) {
			srv := uuid.New()
			createServer(ctx, svc, racks.EmbeddedKey, srv)
			key := MustSucceed(tasks.Create(ctx, svc.Read, msgpack.EncodedJSON{
				"device": srv.String(),
				"rate":   25,
				"endpoints": []any{map[string]any{
					"key":    "ep-1",
					"method": "GET",
					"path":   "/telemetry",
				}},
			}))
			data := MustSucceed(svc.Read.Read(ctx, db, key))
			Expect(data["key"]).To(Equal(key.String()))
			Expect(data["device"]).To(Equal(srv.String()))
			Expect(data["rate"]).To(BeNumerically("==", 25))
		})

		It("Should apply read config schema defaults to absent fields", func(
			ctx SpecContext,
		) {
			key := MustSucceed(tasks.Create(ctx, svc.Read, msgpack.EncodedJSON{}))
			data := MustSucceed(svc.Read.Read(ctx, db, key))
			Expect(data["rate"]).To(BeNumerically("==", 1))
		})

		It("Should apply write endpoint schema defaults to absent fields", func(
			ctx SpecContext,
		) {
			key := MustSucceed(tasks.Create(ctx, svc.Write, msgpack.EncodedJSON{
				"endpoints": []any{map[string]any{"key": "ep-1"}},
			}))
			data := MustSucceed(svc.Write.Read(ctx, db, key))
			Expect(data["endpoints"]).To(HaveExactElements(
				HaveKeyWithValue("disabled", false),
			))
		})

		It("Should apply scan config schema defaults to absent fields", func(
			ctx SpecContext,
		) {
			key := MustSucceed(tasks.Create(ctx, svc.Scan, msgpack.EncodedJSON{}))
			data := MustSucceed(svc.Scan.Read(ctx, db, key))
			Expect(data["rate"]).To(BeNumerically("==", 0.2))
		})

		It("Should return the read validation error for an invalid config", func(
			ctx SpecContext,
		) {
			Expect(svc.Read.Prepare(ctx, db, uuid.New(), "", msgpack.EncodedJSON{
				"rate": 0,
			})).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(HavePrefix("rate: ")),
			))
		})

		It("Should return the write validation error for an invalid endpoint", func(
			ctx SpecContext,
		) {
			Expect(svc.Write.Prepare(ctx, db, uuid.New(), "", msgpack.EncodedJSON{
				"endpoints": []any{map[string]any{"key": "sp", "icd": uuid.New()}},
			})).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError("endpoints.0.message: required for an endpoint with an ICD"),
			))
		})
	})

	Describe("Import", func() {
		It("Should move the fields of a v4 config into an ICD named after its task",
			func(ctx SpecContext) {
				idx := createChannel(ctx, telem.TimestampT)
				value := createChannel(ctx, telem.Float32T)
				stageIndex(ctx, idx, value)
				data := MustSucceed(
					MustSucceed(svc.Read.Decode(ctx, 4, msgpack.EncodedJSON{
						"endpoints": []any{map[string]any{
							"key":    "ep",
							"method": "POST",
							"path":   "/values",
							"index":  "t",
							"fields": []any{
								map[string]any{
									"key":       "t",
									"channel":   idx.Key(),
									"pointer":   "/t",
									"data_type": "timestamp",
								},
								map[string]any{
									"key":       "p",
									"channel":   value.Key(),
									"pointer":   "/p",
									"data_type": "float32",
								},
							},
						}},
					})).Normalize(ctx, db),
				)
				key := MustSucceed(tasks.Create(ctx, svc.Read, data))
				stored := MustSucceed(svc.Read.Read(ctx, db, key))
				Expect(stored).ToNot(HaveKey("inline"))
				Expect(
					stored["endpoints"],
				).To(HaveExactElements(Not(HaveKey("fields"))))
				var cfg http.ReadConfig
				Expect(stored.Unmarshal(&cfg)).To(Succeed())
				Expect(cfg.Endpoints).To(HaveLen(1))
				ep := cfg.Endpoints[0]
				var ic icd.ICD
				Expect(icdSvc.NewRetrieve().
					Where(icd.MatchKeys(*ep.ICD)).
					Entry(&ic).
					Exec(ctx, db)).To(Succeed())
				Expect(ic.Name).To(Equal(MustSucceed(tasks.Name(ctx, key))))
				Expect(ic.Messages).To(HaveLen(2))
				req, m := ic.Messages[0], ic.Messages[1]
				Expect(req.Name).To(Equal("POST /values"))
				Expect(req.HTTP).To(Equal(&icd.HTTPRequest{
					Method:     xhttp.MethodPost,
					Path:       "/values",
					Parameters: []icd.HTTPParameter{},
					Idempotent: true,
				}))
				Expect(req.Replies).To(Equal([]icd.MessageKey{m.Key}))
				Expect(ep.Request).To(Equal(&icd.WriteMessage{
					Message:          req.Key,
					Bindings:         []icd.WriteBinding{},
					DisabledBindings: []icd.WriteBinding{},
				}))
				Expect(m.Name).To(Equal("POST /values response"))
				fields := as[icd.JSONPayload](m.Payload.Variant).Fields
				stamp := fields[0].Base().Key
				Expect(ep.Messages).To(Equal([]icd.ReadMessage{{
					Message: m.Key,
					Time:    &stamp,
					Bindings: []icd.ReadBinding{
						{Field: fields[1].Base().Key, Channel: value.Key()},
					},
					DisabledBindings: []icd.ReadBinding{},
				}}))
			},
		)

		It("Should move the channel and fields of a v4 write config into an ICD",
			func(ctx SpecContext) {
				cmd := createChannel(ctx, telem.Float64T)
				data := MustSucceed(
					MustSucceed(svc.Write.Decode(ctx, 4, msgpack.EncodedJSON{
						"endpoints": []any{map[string]any{
							"key":    "sp",
							"method": "PUT",
							"path":   "/setpoint",
							"channel": map[string]any{
								"pointer":   "/value",
								"channel":   cmd.Key(),
								"data_type": "float64",
							},
							"fields": []any{map[string]any{
								"type":      "static",
								"key":       "u",
								"pointer":   "/unit",
								"json_type": "string",
								"value":     "psi",
							}},
						}},
					})).Normalize(ctx, db),
				)
				key := MustSucceed(tasks.Create(ctx, svc.Write, data))
				stored := MustSucceed(svc.Write.Read(ctx, db, key))
				Expect(stored).ToNot(HaveKey("inline"))
				var cfg http.WriteConfig
				Expect(stored.Unmarshal(&cfg)).To(Succeed())
				Expect(cfg.Endpoints).To(HaveLen(1))
				ep := cfg.Endpoints[0]
				var ic icd.ICD
				Expect(icdSvc.NewRetrieve().
					Where(icd.MatchKeys(*ep.ICD)).
					Entry(&ic).
					Exec(ctx, db)).To(Succeed())
				Expect(ic.Name).To(Equal(MustSucceed(tasks.Name(ctx, key))))
				Expect(ic.Messages).To(HaveLen(1))
				m := ic.Messages[0]
				Expect(m.Name).To(Equal("PUT /setpoint"))
				fields := as[icd.JSONPayload](m.Payload.Variant).Fields
				Expect(fields).To(HaveLen(2))
				Expect(ep.Message).To(Equal(&icd.WriteMessage{
					Message: m.Key,
					Bindings: []icd.WriteBinding{{Variant: icd.ChannelWriteBinding{
						WriteBaseBinding: icd.WriteBaseBinding{
							Field: fields[0].Base().Key,
						},
						Channel: cmd.Key(),
					}}},
					DisabledBindings: []icd.WriteBinding{},
				}))
			},
		)

		It(
			"Should give the channel of a v4 write config with enum values states of an "+
				"enumeration it creates",
			func(ctx SpecContext) {
				cmd := createChannel(ctx, telem.Float64T)
				data := MustSucceed(
					MustSucceed(svc.Write.Decode(ctx, 4, msgpack.EncodedJSON{
						"endpoints": []any{map[string]any{
							"key":    "sp",
							"method": "PUT",
							"path":   "/valve",
							"channel": map[string]any{
								"pointer":   "/value",
								"channel":   cmd.Key(),
								"data_type": "float64",
								"enum_values": []any{
									map[string]any{"label": "OPEN", "value": 1},
									map[string]any{"label": "SHUT", "value": 0},
								},
							},
						}},
					})).Normalize(ctx, db),
				)
				key := MustSucceed(tasks.Create(ctx, svc.Write, data))
				var cfg http.WriteConfig
				Expect(MustSucceed(svc.Write.Read(ctx, db, key)).Unmarshal(&cfg)).
					To(Succeed())
				ic := retrieveICD(ctx, *cfg.Endpoints[0].ICD)
				icdtestutil.ExpectStates(
					ctx,
					db,
					enumerationSvc,
					as[icd.JSONPayload](ic.Messages[0].Payload.Variant).Fields[0],
					ic.Name+": value",
					enumeration.Entry{Value: 1, Name: "OPEN"},
					enumeration.Entry{Value: 0, Name: "SHUT"},
				)
			},
		)

		DescribeTable(
			"Should return the write config it stores, with its fields in an ICD",
			func(ctx SpecContext, version int) {
				cmd := createChannel(ctx, telem.Float64T)
				channelField := map[string]any{
					"pointer":   "/value",
					"json_type": "number",
					"channel":   cmd.Key(),
					"name":      cmd.Handle,
					"data_type": "float64",
				}
				data := MustSucceed(MustSucceed(svc.Write.Decode(
					ctx, imex.Version(version), msgpack.EncodedJSON{
						"endpoints": []any{map[string]any{
							"key":     "sp",
							"method":  "PUT",
							"path":    "/setpoint",
							"channel": channelField,
							"fields": []any{map[string]any{
								"type":      "static",
								"key":       "u",
								"pointer":   "/unit",
								"json_type": "string",
								"value":     "psi",
							}},
						}},
					},
				)).Normalize(ctx, db))
				Expect(data).To(HaveKey("inline"))
				key := MustSucceed(tasks.Create(ctx, svc.Write, msgpack.EncodedJSON{}))
				rec := MustSucceed(svc.Write.Prepare(ctx, db, key, "Pump", data))
				returned := MustSucceed(rec.Data())
				Expect(returned).ToNot(HaveKey("inline"))
				Expect(
					db.WithTx(
						ctx,
						func(tx gorp.Tx) error { return rec.Write(ctx, tx) },
					),
				).
					To(Succeed())
				Expect(svc.Write.Read(ctx, db, key)).To(Equal(returned))
				Expect(returned["endpoints"]).To(HaveExactElements(SatisfyAll(
					HaveKey("icd"),
					HaveKey("message"),
				)))
			},
			Entry("from a v4 export", 4),
			Entry("from a Console-era config, as a legacy import reads it", 0),
		)
	})

	Describe("Write references", func() {
		var (
			m   icd.Message
			ic  icd.ICD
			cmd channel.Channel
			key uuid.UUID
		)
		BeforeEach(func(ctx SpecContext) {
			m = jsonMessage(
				"Setpoint",
				jsonField("value", "/value", icd.FloatJSONField{}),
			)
			m.HTTP = &icd.HTTPRequest{Method: xhttp.MethodPut, Path: "/setpoint"}
			ic = icd.ICD{Name: uuid.New().String(), Messages: []icd.Message{m}}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return icdtestutil.Create(ctx, tx, icdSvc, &ic)
			})).To(Succeed())
			cmd = createChannel(ctx, telem.Float64T)
			key = MustSucceed(tasks.Create(ctx, svc.Write, msgpack.EncodedJSON{
				"endpoints": []any{map[string]any{
					"key": "sp",
					"icd": ic.Key,
					"message": map[string]any{
						"message": m.Key,
						"bindings": []any{map[string]any{
							"type":    "channel",
							"field":   fieldKey(m, 0),
							"channel": cmd.Key(),
						}},
					},
				}},
			}))
		})

		It("Should refuse deleting the ICD that an endpoint sends", func(
			ctx SpecContext,
		) {
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return icdSvc.NewWriter(tx).Delete(ctx, ic.Key)
			})).To(MatchError(gorp.RestrictError{
				Target:    gorp.NewTarget("icd", ic.Key),
				Holder:    gorp.NewTarget("http_write_config", key),
				Reference: "endpoints.icd",
			}))
		})

		It("Should refuse deleting a channel that an endpoint binds", func(
			ctx SpecContext,
		) {
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).Delete(ctx, cmd.Key(), false)
			})).To(MatchError(gorp.RestrictError{
				Target:    gorp.NewTarget("channel", cmd.Key()),
				Holder:    gorp.NewTarget("http_write_config", key),
				Reference: "endpoints.message.bindings.channel",
			}))
		})
	})

	DescribeTable("Should reject a scan config with an invalid rate",
		func(ctx SpecContext, rate float64, msg string) {
			Expect(svc.Scan.Prepare(ctx, db, uuid.New(), "", msgpack.EncodedJSON{
				"rate": rate,
			})).Error().To(MatchError(msg))
		},
		Entry("zero", 0.0, "rate: must be greater than 0"),
		Entry("negative", -1.0, "rate: must be greater than 0"),
		Entry("above 1 GHz", 2e9, "rate: must be less than or equal to 1e+09"),
	)

	DescribeTable("Should reject a read config whose rate is not positive",
		func(ctx SpecContext, rate float64) {
			Expect(svc.Read.Prepare(ctx, db, uuid.New(), "", msgpack.EncodedJSON{
				"rate": rate,
			})).Error().To(MatchError("rate: must be greater than 0"))
		},
		Entry("zero", 0.0),
		Entry("negative", -1.0),
	)

	It("Should bound an imported scan rate above 1 GHz by its version", func(
		ctx SpecContext,
	) {
		in := msgpack.EncodedJSON{"rate": 1e10}
		By("Refusing an import at the current version as a save refuses it")
		_, saveErr := svc.Scan.Prepare(ctx, db, uuid.New(), "", in)
		Expect(saveErr).To(MatchError(ContainSubstring(
			"rate: must be less than or equal to 1e+09",
		)))
		current := MustSucceed(MustSucceed(svc.Scan.Decode(
			ctx, svc.Scan.Format().Version, in,
		)).Normalize(ctx, db))
		Expect(svc.Scan.Prepare(ctx, db, uuid.New(), "", current)).
			Error().To(MatchError(saveErr.Error()))
		By("Lowering the rate of an older import to 1 GHz")
		older := MustSucceed(MustSucceed(svc.Scan.Decode(
			ctx, svc.Scan.Format().Version-1, in,
		)).Normalize(ctx, db))
		Expect(older["rate"]).To(BeNumerically("==", 1e9))
	})

	Describe("Points", func() {
		var (
			srv server.Key
			chs channel.Keys
		)
		BeforeEach(func(ctx SpecContext) {
			srv = uuid.New()
			createServer(ctx, svc, racks.EmbeddedKey, srv)
			chs = MustSucceed(CreateVirtual(ctx, db, channelSvc, 2))
		})

		It("Should return the server for each channel that a read task writes", func(
			ctx SpecContext,
		) {
			m := jsonMessage(
				"Weather",
				jsonField("wind", "/wind", icd.FloatJSONField{}),
			)
			ic := icd.ICD{
				Name:     uuid.New().String(),
				Messages: []icd.Message{httpMessage("/wind", m), m},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return icdSvc.NewWriter(tx).Create(ctx, &ic)
			})).To(Succeed())
			bound := func(ch channel.Key) map[string]any {
				return readMessage(
					m,
					map[string]any{"field": fieldKey(m, 0), "channel": ch},
				)
			}
			skipped := endpointOf(ic, bound(chs[1]))
			skipped["disabled"] = true
			key := MustSucceed(tasks.Create(ctx, svc.Read, msgpack.EncodedJSON{
				"device":    srv,
				"endpoints": []any{endpointOf(ic, bound(chs[0])), skipped},
			}))
			id := server.ResourceID(srv)
			Expect(svc.Read.Points(ctx, db, key)).To(Equal([]config.Point{
				{Channel: chs[0], Device: id},
				{Channel: chs[1], Device: id, Disabled: true},
			}))
		})

		It("Should return the server for each channel that a write task sends, and "+
			"nothing for an endpoint with no message", func(ctx SpecContext) {
			m := jsonMessage(
				"Setpoint",
				jsonField("value", "/value", icd.FloatJSONField{}),
			)
			m.HTTP = &icd.HTTPRequest{Method: xhttp.MethodPut, Path: "/setpoint"}
			ic := icd.ICD{Name: uuid.New().String(), Messages: []icd.Message{m}}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return icdSvc.NewWriter(tx).Create(ctx, &ic)
			})).To(Succeed())
			endpoint := func(key string, ch channel.Key) map[string]any {
				return map[string]any{
					"key": key,
					"icd": ic.Key,
					"message": map[string]any{
						"message": m.Key,
						"bindings": []any{map[string]any{
							"type":    "channel",
							"field":   fieldKey(m, 0),
							"channel": ch,
						}},
					},
				}
			}
			skipped := endpoint("b", chs[1])
			skipped["disabled"] = true
			key := MustSucceed(tasks.Create(ctx, svc.Write, msgpack.EncodedJSON{
				"device": srv,
				"endpoints": []any{
					endpoint("a", chs[0]),
					skipped,
					map[string]any{"key": "c"},
				},
			}))
			id := server.ResourceID(srv)
			Expect(svc.Write.Points(ctx, db, key)).To(Equal([]config.Point{
				{Channel: chs[0], Device: id},
				{Channel: chs[1], Device: id, Disabled: true},
			}))
		})
	})
})

var _ = bustestutil.DescribeDeviceEdits(
	func(ctx context.Context) bustestutil.Devices {
		s := bustestutil.Services{
			DB:      db,
			Status:  statusSvc,
			Channel: channelSvc,
			ICD:     icdSvc,
			Rack:    openRacks(ctx),
		}
		svc := MustOpen(http.OpenService(ctx, http.ServiceConfig{
			DB:          s.DB,
			Channel:     s.Channel,
			ICD:         s.ICD,
			Enumeration: enumerationSvc,
			Status:      s.Status,
			Secret:      secretSvc,
			Certificate: certSvc,
		}))
		return bustestutil.Devices{
			Services: s,
			Stores:   []config.Store{svc.Read, svc.Write},
			Create: func(
				ctx context.Context,
				tx gorp.Tx,
				key uuid.UUID,
				rack rack.Key,
			) error {
				var d server.Server
				d.SetDefaults()
				d.Key, d.Rack, d.Name = key, rack, "Weather API "+key.String()
				d.Address = net.Address{Host: "10.0.0.5"}
				return svc.Servers.NewWriter(tx).Create(ctx, &d)
			},
			Set: func(
				ctx context.Context,
				tx gorp.Tx,
				key uuid.UUID,
				set patch.Set,
			) error {
				act := server.NewSetAction(server.SetPayload(set))
				return svc.Servers.NewWriter(tx).Apply(ctx, key, act)
			},
		}
	},
	patch.Set{Path: []string{"base_path"}, Value: "/v2"},
)
