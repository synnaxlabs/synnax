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
	"encoding/json/v2"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/enumeration"
	"github.com/synnaxlabs/synnax/pkg/service/http"
	v5 "github.com/synnaxlabs/synnax/pkg/service/http/versions/v5"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	icdtestutil "github.com/synnaxlabs/synnax/pkg/service/icd/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	ontology "github.com/synnaxlabs/synnax/pkg/service/ontology/versions/v0"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/scale"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	v2 "github.com/synnaxlabs/synnax/pkg/service/task/versions/v2"
	v3 "github.com/synnaxlabs/synnax/pkg/service/task/versions/v3"
	"github.com/synnaxlabs/x/encoding/msgpack"
	xhttp "github.com/synnaxlabs/x/http"
	"github.com/synnaxlabs/x/patch"
	payload "github.com/synnaxlabs/x/payload/versions/v0"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

var _ = Describe("Task migration", func() {
	// migrate stores t as the Console stored it, runs the task migrations, and returns
	// the HTTP service, the ICD service, and the database that holds them.
	migrate := func(ctx SpecContext, t v2.Task) (*http.Service, *icd.Service, *gorp.DB) {
		GinkgoHelper()
		db := DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		MustOpen(label.OpenService(ctx, label.ServiceConfig{DB: db}))
		statuses := MustOpen(status.OpenService(ctx, status.ServiceConfig{DB: db}))
		enumerations := MustOpen(enumeration.OpenService(
			ctx,
			enumeration.ServiceConfig{DB: db},
		))
		icds := MustOpen(icd.OpenService(ctx, icd.ServiceConfig{
			DB:          db,
			ImEx:        imex.NewService(),
			Enumeration: enumerations,
			Scale:       MustOpen(scale.OpenService(ctx, scale.ServiceConfig{DB: db})),
		}))
		svc := MustOpen(http.OpenService(ctx, http.ServiceConfig{
			DB:          db,
			Channel:     channelSvc,
			ICD:         icds,
			Enumeration: enumerations,
			Status:      statusSvc,
			Secret:      secretSvc,
			Certificate: certSvc,
		}))
		Expect(gorp.NewCreate[v2.Key, *v2.Task]().Entry(&t).Exec(ctx, db)).
			To(Succeed())
		Expect(ontology.DefineResources(ctx, db, resource.ID{
			Type: resource.TypeTask,
			Key:  t.Key.String(),
		})).To(Succeed())
		MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[v2.Key, *v2.Task]{
			DB:   db,
			Name: string(resource.TypeTask),
			Migrations: []gorp.Migration{v3.NewMigration(v3.MigrationConfig{
				Status:  statuses,
				Configs: MustSucceed(config.NewRegistry(svc.Stores()...)),
			})},
		}))
		return svc, icds, db
	}
	// endpoint returns a Console-era read endpoint at path that reads a timestamp
	// index, with headers.
	endpoint := func(path string, headers ...any) map[string]any {
		return map[string]any{
			"key":     "ep",
			"method":  "GET",
			"path":    path,
			"headers": headers,
			"index":   "ts",
			"fields": []any{map[string]any{
				"enabled":         true,
				"key":             "ts",
				"pointer":         "/ts",
				"dataType":        "timestamp",
				"timestampFormat": "unix_ms",
			}},
		}
	}

	It("Should move the fields of a Console-era task into an ICD named after the task",
		func(ctx SpecContext) {
			t := v2.Task{
				Key:  uuid.New(),
				Name: "Telemetry",
				Type: "http_read",
				Config: msgpack.EncodedJSON{
					"rate":      2,
					"endpoints": []any{endpoint("/telemetry")},
				},
			}
			svc, icds, db := migrate(ctx, t)
			stored := MustSucceed(svc.Read.Read(ctx, db, t.Key))
			Expect(stored).ToNot(HaveKey("inline"))
			Expect(stored["endpoints"]).To(HaveExactElements(Not(HaveKey("fields"))))
			var cfg http.ReadConfig
			Expect(stored.Unmarshal(&cfg)).To(Succeed())
			Expect(cfg.Endpoints).To(HaveLen(1))
			var ic icd.ICD
			Expect(icds.NewRetrieve().
				Where(icd.MatchKeys(*cfg.Endpoints[0].ICD)).
				Entry(&ic).
				Exec(ctx, db)).To(Succeed())
			Expect(ic.Name).To(Equal("Telemetry"))
			Expect(ic.Messages).To(HaveLen(2))
			Expect(ic.Messages[0].Name).To(Equal("GET /telemetry"))
			Expect(ic.Messages[0].HTTP).ToNot(BeNil())
			Expect(ic.Messages[1].Name).To(Equal("GET /telemetry response"))
			Expect(cfg.Endpoints[0].Request.Message).To(Equal(ic.Messages[0].Key))
			Expect(cfg.Endpoints[0].Messages[0].Message).To(Equal(ic.Messages[1].Key))
		},
	)

	It("Should drop each header and query parameter of a Console-era task that the "+
		"Driver refuses",
		func(ctx SpecContext) {
			ep := endpoint(
				"/status",
				map[string]any{"name": "Accept", "value": "application/json"},
				map[string]any{"name": "X-Key"},
				map[string]any{"value": "abc"},
			)
			ep["queryParams"] = []any{
				map[string]any{"value": "10"},
				map[string]any{"parameter": "limit", "value": ""},
			}
			t := v2.Task{
				Key:  uuid.New(),
				Name: "Status",
				Type: "http_read",
				Config: msgpack.EncodedJSON{
					"rate":      1,
					"endpoints": []any{ep},
				},
			}
			svc, icds, db := migrate(ctx, t)
			var cfg http.ReadConfig
			Expect(MustSucceed(svc.Read.Read(ctx, db, t.Key)).Unmarshal(&cfg)).
				To(Succeed())
			var ic icd.ICD
			Expect(icds.NewRetrieve().
				Where(icd.MatchKeys(*cfg.Endpoints[0].ICD)).
				Entry(&ic).
				Exec(ctx, db)).To(Succeed())
			Expect(ic.Messages[0].HTTP.Parameters).To(HaveExactElements(
				SatisfyAll(
					HaveField("Name", "Accept"),
					HaveField("Location", icd.HTTPParameterLocationHeader),
				),
				SatisfyAll(
					HaveField("Name", "limit"),
					HaveField("Location", icd.HTTPParameterLocationQuery),
				),
			))
			Expect(cfg.Endpoints[0].Request.Bindings).To(HaveExactElements(
				HaveField("Variant.Value.Variant", icd.StringWriteValue{
					Value: "application/json",
				}),
				HaveField("Variant.Value.Variant", icd.StringWriteValue{}),
			))
		},
	)

	DescribeTable("Should store a Console-era read task that a later save accepts",
		func(ctx SpecContext, ep map[string]any) {
			t := v2.Task{
				Key:  uuid.New(),
				Name: "Status",
				Type: "http_read",
				Config: msgpack.EncodedJSON{
					"rate":      1,
					"endpoints": []any{ep},
				},
			}
			svc, _, db := migrate(ctx, t)
			data := MustSucceed(svc.Read.Read(ctx, db, t.Key))
			MustSucceed(svc.Read.Prepare(ctx, db, t.Key, t.Name, data))
		},
		Entry("with a JSON body", func() map[string]any {
			ep := endpoint("/values", map[string]any{"name": "X-Unit", "value": "7"})
			ep["method"], ep["body"] = "POST", `{"all":true,"n":3}`
			return ep
		}()),
		Entry("with a text body", func() map[string]any {
			ep := endpoint("/values")
			ep["method"], ep["body"] = "POST", "READ ALL"
			return ep
		}()),
	)
})

// resetEndpoints returns the edit that sets the endpoints of a config to those of data,
// so the save checks each of them again.
func resetEndpoints(data msgpack.EncodedJSON) []patch.Cursor {
	GinkgoHelper()
	return []patch.Cursor{MustSucceed(patch.Begin(patch.Set{
		Path: []string{"config", "endpoints"}, Value: data["endpoints"],
	})).Next()}
}

func retrieveICD(ctx context.Context, key icd.Key) icd.ICD {
	GinkgoHelper()
	var ic icd.ICD
	Expect(icdSvc.NewRetrieve().Where(icd.MatchKeys(key)).Entry(&ic).Exec(ctx, db)).
		To(Succeed())
	return ic
}

var _ = Describe("ICDMigration", func() {
	var (
		svc     *http.Service
		devices *device.Service
		// names holds the task names that the lookup returns.
		names map[uuid.UUID]string
		// asked holds the keys of each lookup call.
		asked  [][]uuid.UUID
		lookup config.TaskNames
		// splits holds the config key of each call of the task split, and added the
		// keys of the tasks that it returns.
		splits, added []uuid.UUID
		split         config.SplitTask
		ins           alamos.Instrumentation
		// logs holds the warnings that the migration logs.
		logs *observer.ObservedLogs
	)
	BeforeEach(func(ctx SpecContext) {
		svc = openService(ctx)
		devices = MustOpen(device.OpenService(ctx, device.ServiceConfig{
			DB: db, Status: statusSvc,
		}))
		names, asked = map[uuid.UUID]string{}, nil
		var core zapcore.Core
		core, logs = observer.New(zapcore.WarnLevel)
		ins = alamos.New("test", alamos.WithLogger(MustSucceed(alamos.NewLogger(
			alamos.LoggerConfig{ZapLogger: zap.New(core)},
		))))
		lookup = func(
			_ context.Context,
			_ gorp.Tx,
			keys []uuid.UUID,
		) (map[uuid.UUID]string, error) {
			asked = append(asked, keys)
			return names, nil
		}
		splits, added = nil, nil
		split = func(
			_ context.Context,
			_ gorp.Tx,
			from uuid.UUID,
			count int,
		) ([]uuid.UUID, error) {
			splits = append(splits, from)
			for range count {
				added = append(added, uuid.New())
			}
			return added, nil
		}
	})

	// stageEndpoint stores a config that the task named name owns, with one endpoint
	// that reads fields and indexes them with index, staged as v5.ReadMigration stages
	// them.
	stageEndpoint := func(
		ctx SpecContext,
		name string,
		index string,
		fields ...http.ReadField,
	) uuid.UUID {
		GinkgoHelper()
		key := uuid.New()
		Expect(gorp.WrapWriter[uuid.UUID, *http.ReadConfig](db).Set(
			ctx,
			&http.ReadConfig{Key: key, Rate: 1, Endpoints: []http.ReadEndpoint{{
				Key: "ep",
			}}},
		)).To(Succeed())
		b := MustSucceed(json.Marshal(http.InlineRead{
			Endpoints: []http.InlineEndpoint{{
				Key:    "ep",
				Index:  index,
				Fields: fields,
				Method: xhttp.MethodGet,
				Path:   "/level",
			}},
		}))
		Expect(db.Set(ctx, v5.StagedFieldsKVKey(key), b)).To(Succeed())
		names[key] = name
		return key
	}
	// stage stores a config that the task named name owns, with one staged field.
	stage := func(ctx SpecContext, name string) uuid.UUID {
		GinkgoHelper()
		return stageEndpoint(ctx, name, "", http.ReadField{
			Key:      "level",
			Pointer:  "/level",
			DataType: telem.Float64T,
		})
	}
	run := func(ctx SpecContext) error {
		return db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.ICDMigration(lookup, split, devices).Run(ctx, tx, ins)
		})
	}
	read := func(ctx SpecContext, key uuid.UUID) http.ReadConfig {
		GinkgoHelper()
		var cfg http.ReadConfig
		Expect(gorp.BindValue(gorp.NewRetrieve[uuid.UUID, *http.ReadConfig]().
			Where(gorp.MatchKeys[uuid.UUID, *http.ReadConfig](key)), &cfg).
			Exec(ctx, db)).To(Succeed())
		return cfg
	}

	It("Should move the staged fields of each config into an ICD named after its task",
		func(ctx SpecContext) {
			name := uuid.New().String()
			key := stage(ctx, name)
			Expect(run(ctx)).To(Succeed())
			Expect(asked).To(Equal([][]uuid.UUID{{key}}))
			Expect(db.Get(v5.StagedFieldsKVKey(key))).Error().
				To(MatchError(query.ErrNotFound))
			cfg := read(ctx, key)
			Expect(cfg.Inline).To(BeNil())
			Expect(cfg.Endpoints).To(HaveLen(1))
			ep := cfg.Endpoints[0]
			Expect(ep.Messages).To(HaveLen(1))
			var ic icd.ICD
			Expect(icdSvc.NewRetrieve().
				Where(icd.MatchKeys(*ep.ICD)).
				Entry(&ic).
				Exec(ctx, db)).To(Succeed())
			Expect(ic.Name).To(Equal(name))
			Expect(ic.Messages).To(HaveLen(2))
			Expect(ic.Messages[0].Name).To(Equal("GET /level"))
			Expect(ic.Messages[1].Name).To(Equal("GET /level response"))
			Expect(ep.Request.Message).To(Equal(ic.Messages[0].Key))
		},
	)

	It("Should store reads that a later save accepts", func(ctx SpecContext) {
		idx := createChannel(ctx, telem.TimestampT)
		value := createChannel(ctx, telem.Float64T)
		stageIndex(ctx, idx, value)
		key := stageEndpoint(
			ctx,
			"Tank farm",
			"ts",
			http.ReadField{
				Key:      "ts",
				Disabled: true,
				Channel:  idx.Key(),
				Pointer:  "/ts",
				DataType: telem.TimestampT,
			},
			http.ReadField{
				Key:      "level",
				Channel:  value.Key(),
				Pointer:  "/level",
				DataType: telem.Float64T,
			},
		)
		Expect(run(ctx)).To(Succeed())
		data := MustSucceed(svc.Read.Read(ctx, db, key))
		MustSucceed(svc.Read.Prepare(ctx, db, key, "Tank farm", data))
	})

	It("Should store a read whose path keeps a query and whose header name is not a "+
		"token, which a later edit keeps and a new config refuses",
		func(ctx SpecContext) {
			key := uuid.New()
			Expect(gorp.WrapWriter[uuid.UUID, *http.ReadConfig](db).Set(
				ctx,
				&http.ReadConfig{Key: key, Rate: 1, Endpoints: []http.ReadEndpoint{{
					Key: "ep",
				}}},
			)).To(Succeed())
			b := MustSucceed(json.Marshal(http.InlineRead{
				Endpoints: []http.InlineEndpoint{{
					Key:     "ep",
					Method:  xhttp.MethodGet,
					Path:    "/status?json",
					Headers: []xhttp.Header{{Name: "X Key", Value: "1"}},
					Fields: []http.ReadField{{
						Key:      "level",
						Pointer:  "/level",
						DataType: telem.Float64T,
					}},
				}},
			}))
			Expect(db.Set(ctx, v5.StagedFieldsKVKey(key), b)).To(Succeed())
			names[key] = "Tank farm"
			Expect(run(ctx)).To(Succeed())
			data := MustSucceed(svc.Read.Read(ctx, db, key))
			MustSucceed2(svc.Read.Edit(ctx, db, key, "Tank farm", resetEndpoints(data)))
			Expect(svc.Read.Prepare(ctx, db, uuid.New(), "Tank farm", data)).Error().
				To(MatchError(ContainSubstring("must not hold a query")))
		},
	)

	It("Should give a staged field with enum values states, and its fill value as "+
		"its default", func(ctx SpecContext) {
		key := stageEndpoint(ctx, "Tank farm", "", http.ReadField{
			Key:      "mode",
			Name:     "mode",
			Pointer:  "/mode",
			Optional: true,
			DataType: telem.Float64T,
			EnumValues: []payload.EnumEntry{
				{Label: "idle", Value: 1},
				{Label: "running", Value: 2},
			},
			FillValue: new(any("running")),
		})
		Expect(run(ctx)).To(Succeed())
		ic := retrieveICD(ctx, *read(ctx, key).Endpoints[0].ICD)
		p, ok := ic.Messages[1].Payload.Variant.(icd.JSONPayload)
		mode := MustBeOK(p, ok).Fields[0]
		icdtestutil.ExpectStates(
			ctx,
			db,
			enumerationSvc,
			mode,
			"Tank farm: mode",
			enumeration.Entry{Value: 1, Name: "idle"},
			enumeration.Entry{Value: 2, Name: "running"},
		)
		f, ok := mode.Variant.(icd.FloatJSONField)
		Expect(MustBeOK(f, ok).Default).To(HaveValue(BeEquivalentTo(2)))
	})

	It("Should keep two time fields that time no other field as data fields",
		func(ctx SpecContext) {
			sent := createChannel(ctx, telem.TimestampT)
			received := createChannel(ctx, telem.TimestampT)
			stageIndex(ctx, sent)
			stageIndex(ctx, received)
			key := stageEndpoint(
				ctx,
				"Tank farm",
				"sent",
				http.ReadField{
					Key:      "sent",
					Name:     "sent",
					Channel:  sent.Key(),
					Pointer:  "/sent",
					DataType: telem.TimestampT,
				},
				http.ReadField{
					Key:      "received",
					Name:     "received",
					Channel:  received.Key(),
					Pointer:  "/received",
					DataType: telem.TimestampT,
				},
			)
			Expect(run(ctx)).To(Succeed())
			ep := read(ctx, key).Endpoints[0]
			Expect(ep.Messages).To(HaveLen(1))
			Expect(ep.Messages[0].Time).To(BeNil())
			Expect(ep.Messages[0].Bindings).To(HaveExactElements(
				HaveField("Channel", sent.Key()),
				HaveField("Channel", received.Key()),
			))
			Expect(splits).To(BeEmpty())
			Expect(logs.FilterMessage("changed an HTTP read field to v5").All()).
				To(HaveLen(1))
			data := MustSucceed(svc.Read.Read(ctx, db, key))
			MustSucceed(svc.Read.Prepare(ctx, db, key, "Tank farm", data))
		},
	)

	It("Should store the fields of a second time in the config of a new task",
		func(ctx SpecContext) {
			sent := createChannel(ctx, telem.TimestampT)
			level := createChannel(ctx, telem.Float64T)
			polled := createChannel(ctx, telem.TimestampT)
			flow := createChannel(ctx, telem.Float64T)
			stageIndex(ctx, sent, level)
			stageIndex(ctx, polled, flow)
			key := stageEndpoint(
				ctx,
				"Tank farm",
				"sent",
				http.ReadField{
					Key:      "sent",
					Channel:  sent.Key(),
					Pointer:  "/sent",
					DataType: telem.TimestampT,
				},
				http.ReadField{
					Key:      "level",
					Channel:  level.Key(),
					Pointer:  "/level",
					DataType: telem.Float64T,
				},
				http.ReadField{
					Key:      "flow",
					Channel:  flow.Key(),
					Pointer:  "/flow",
					DataType: telem.Float64T,
				},
			)
			Expect(run(ctx)).To(Succeed())
			Expect(splits).To(Equal([]uuid.UUID{key}))
			Expect(added).To(HaveLen(1))
			first, second := read(ctx, key), read(ctx, added[0])
			Expect(second.Rate).To(Equal(first.Rate))
			Expect(second.Endpoints[0].ICD).To(Equal(first.Endpoints[0].ICD))
			Expect(first.Endpoints[0].Request).ToNot(BeNil())
			Expect(second.Endpoints[0].Request).To(Equal(first.Endpoints[0].Request))
			at, other := first.Endpoints[0].Messages[0], second.Endpoints[0].Messages[0]
			Expect(at.Time).ToNot(BeNil())
			Expect(at.Bindings).To(HaveExactElements(HaveField("Channel", level.Key())))
			Expect(other.Message).To(Equal(at.Message))
			Expect(other.Time).To(BeNil())
			Expect(other.Bindings).
				To(HaveExactElements(HaveField("Channel", flow.Key())))
			for _, k := range []uuid.UUID{key, added[0]} {
				data := MustSucceed(svc.Read.Read(ctx, db, k))
				MustSucceed(svc.Read.Prepare(ctx, db, k, "Tank farm", data))
				Expect(svc.Read.Check(ctx, db, k)).To(Succeed())
			}
		},
	)
})

var _ = Describe("WriteICDMigration", func() {
	var (
		svc     *http.Service
		devices *device.Service
		// names holds the task names that the lookup returns.
		names map[uuid.UUID]string
		// asked holds the keys of each lookup call.
		asked  [][]uuid.UUID
		lookup config.TaskNames
		ins    alamos.Instrumentation
		// logs holds the warnings that the migration logs.
		logs *observer.ObservedLogs
	)
	BeforeEach(func(ctx SpecContext) {
		svc = openService(ctx)
		devices = MustOpen(device.OpenService(ctx, device.ServiceConfig{
			DB: db, Status: statusSvc,
		}))
		names, asked = map[uuid.UUID]string{}, nil
		var core zapcore.Core
		core, logs = observer.New(zapcore.WarnLevel)
		ins = alamos.New("test", alamos.WithLogger(MustSucceed(alamos.NewLogger(
			alamos.LoggerConfig{ZapLogger: zap.New(core)},
		))))
		lookup = func(
			_ context.Context,
			_ gorp.Tx,
			keys []uuid.UUID,
		) (map[uuid.UUID]string, error) {
			asked = append(asked, keys)
			return names, nil
		}
	})

	// stage stores a config that the task named name owns, with one endpoint whose
	// command channel does not exist, staged as v5.WriteMigration stages it. The
	// channel has enums as its enum values.
	stage := func(ctx SpecContext, name string, enums ...payload.EnumEntry) uuid.UUID {
		GinkgoHelper()
		key := uuid.New()
		ep := http.WriteEndpoint{Key: "sp"}
		Expect(gorp.WrapWriter[uuid.UUID, *http.WriteConfig](db).Set(
			ctx,
			&http.WriteConfig{Key: key, Endpoints: []http.WriteEndpoint{ep}},
		)).To(Succeed())
		b := MustSucceed(json.Marshal(http.InlineWrite{
			Endpoints: []http.InlineWriteEndpoint{{
				Key:     "sp",
				Method:  xhttp.MethodPut,
				Path:    "/setpoint",
				Headers: []xhttp.Header{{Name: "X Key", Value: "1"}},
				Channel: http.ChannelField{
					Pointer:    "/value",
					Name:       "setpoint_cmd",
					DataType:   telem.Float64T,
					EnumValues: enums,
				},
			}},
		}))
		Expect(db.Set(ctx, v5.StagedWriteFieldsKVKey(key), b)).To(Succeed())
		names[key] = name
		return key
	}
	run := func(ctx SpecContext) error {
		return db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.WriteICDMigration(lookup, devices).Run(ctx, tx, ins)
		})
	}
	read := func(ctx SpecContext, key uuid.UUID) http.WriteConfig {
		GinkgoHelper()
		var cfg http.WriteConfig
		Expect(gorp.BindValue(gorp.NewRetrieve[uuid.UUID, *http.WriteConfig]().
			Where(gorp.MatchKeys[uuid.UUID, *http.WriteConfig](key)), &cfg).
			Exec(ctx, db)).To(Succeed())
		return cfg
	}

	It("Should move the staged channel and fields of each config into an ICD",
		func(ctx SpecContext) {
			name := uuid.New().String()
			key := stage(ctx, name)
			Expect(run(ctx)).To(Succeed())
			Expect(asked).To(Equal([][]uuid.UUID{{key}}))
			Expect(db.Get(v5.StagedWriteFieldsKVKey(key))).Error().
				To(MatchError(query.ErrNotFound))
			cfg := read(ctx, key)
			Expect(cfg.Inline).To(BeNil())
			ep := cfg.Endpoints[0]
			var ic icd.ICD
			Expect(icdSvc.NewRetrieve().
				Where(icd.MatchKeys(*ep.ICD)).
				Entry(&ic).
				Exec(ctx, db)).To(Succeed())
			Expect(ic.Name).To(Equal(name))
			Expect(ic.Messages).To(HaveLen(1))
			Expect(ic.Messages[0].Name).To(Equal("PUT /setpoint"))
			Expect(ic.Messages[0].HTTP.Method).To(Equal(xhttp.MethodPut))
			Expect(ic.Messages[0].HTTP.Path).To(Equal("/setpoint"))
			Expect(ep.Message.Message).To(Equal(ic.Messages[0].Key))
			Expect(logs.FilterMessage("changed an HTTP write field to v5").All()).To(
				HaveExactElements(WithTransform(
					func(e observer.LoggedEntry) map[string]any { return e.ContextMap() },
					SatisfyAll(
						HaveKeyWithValue("config", key.String()),
						HaveKeyWithValue("field", "endpoints.0.channel"),
						HaveKeyWithValue("change", `channel name "setpoint_cmd" of `+
							"field value on PUT /setpoint was dropped, so a client "+
							"names the new channel"),
					),
				)),
			)
		},
	)

	It("Should store a write with a header name that is not a token, which a later "+
		"edit keeps and a new config refuses", func(ctx SpecContext) {
		name := uuid.New().String()
		key := stage(ctx, name)
		Expect(run(ctx)).To(Succeed())
		data := MustSucceed(svc.Write.Read(ctx, db, key))
		MustSucceed2(svc.Write.Edit(ctx, db, key, name, resetEndpoints(data)))
		Expect(svc.Write.Prepare(ctx, db, uuid.New(), name, data)).Error().
			To(MatchError(ContainSubstring(`header name "X Key" must be a token`)))
	})

	It("Should give a staged channel with enum values states", func(ctx SpecContext) {
		key := stage(
			ctx,
			"Valves",
			payload.EnumEntry{Label: "OPEN", Value: 1},
			payload.EnumEntry{Label: "SHUT", Value: 0},
		)
		Expect(run(ctx)).To(Succeed())
		ic := retrieveICD(ctx, *read(ctx, key).Endpoints[0].ICD)
		p, ok := ic.Messages[0].Payload.Variant.(icd.JSONPayload)
		value := MustBeOK(p, ok).Fields[0]
		icdtestutil.ExpectStates(
			ctx,
			db,
			enumerationSvc,
			value,
			"Valves: value",
			enumeration.Entry{Value: 1, Name: "OPEN"},
			enumeration.Entry{Value: 0, Name: "SHUT"},
		)
	})
})
