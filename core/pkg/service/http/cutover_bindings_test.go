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
	"os"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/http"
	"github.com/synnaxlabs/synnax/pkg/service/http/auth"
	"github.com/synnaxlabs/synnax/pkg/service/http/server"
	v5 "github.com/synnaxlabs/synnax/pkg/service/http/versions/v5"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	xhttp "github.com/synnaxlabs/x/http"
	"github.com/synnaxlabs/x/payload"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// requestVectorsPath holds the HTTP requests that the Driver, the Console, and the
// Python client also fill.
const requestVectorsPath = "../../../testdata/httprequest/vectors.json"

// requestCase is one request of requestVectorsPath: its path, its parameters, and the
// path and the query parameters, in any order, that it sends.
type requestCase struct {
	Name       string `json:"name"`
	Path       string `json:"path"`
	Parameters []struct {
		Name     string                    `json:"name"`
		Location icd.HTTPParameterLocation `json:"location"`
		Value    *string                   `json:"value"`
		Default  *string                   `json:"default"`
	} `json:"parameters"`
	Expected struct {
		Path  string             `json:"path"`
		Query []xhttp.QueryParam `json:"query"`
	} `json:"expected"`
}

// requestEntries returns an entry for each case of requestVectorsPath.
func requestEntries() []TableEntry {
	GinkgoHelper()
	var vectors struct {
		Cases []requestCase `json:"cases"`
	}
	Expect(json.Unmarshal(MustSucceed(os.ReadFile(requestVectorsPath)), &vectors)).
		To(Succeed())
	return lo.Map(vectors.Cases, func(c requestCase, _ int) TableEntry {
		return Entry(c.Name, c)
	})
}

var _ = Describe("DeviceMigration bindings", func() {
	var (
		svc        *http.Service
		devices    *device.Service
		dev        device.Device
		ic         icd.ICD
		m          icd.Message
		idx, value channel.Channel
		virtual    channel.Channel
		created    bool
	)
	BeforeEach(func(ctx SpecContext) {
		roles := MustOpen(role.OpenService(ctx, role.ServiceConfig{DB: db}))
		racks := MustOpen(rack.OpenService(ctx, rack.ServiceConfig{
			DB:      db,
			HostKey: node.Identity.HostKey,
			Status:  statusSvc,
			DriverRole: MustSucceed(
				racktestutil.CreateDriverRole(ctx, db, roles),
			),
			HealthCheckInterval: telem.Hour,
		}))
		devices = MustOpen(device.OpenService(ctx, device.ServiceConfig{
			DB:     db,
			Status: statusSvc,
		}))
		svc = MustOpen(http.OpenService(ctx, http.ServiceConfig{
			DB:          db,
			Channel:     channelSvc,
			ICD:         icdSvc,
			Enumeration: enumerationSvc,
			Status:      statusSvc,
			Secret:      secretSvc,
			Certificate: certSvc,
		}))
		dev = device.Device{
			Key:        uuid.New().String(),
			Rack:       racks.EmbeddedKey,
			Location:   "10.0.0.5",
			Make:       "http",
			Model:      "HTTP server",
			Name:       "Weather API",
			Properties: map[string]any{"version": 1},
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return gorp.WrapWriter[device.Key, *device.Device](tx).Set(ctx, &dev)
		})).To(Succeed())
		m = jsonMessage("Status",
			jsonField("ts", "/ts", icd.TimestampJSONField{
				TimeFormat: payload.TimeFormatUnixSec,
			}),
			jsonField("temp", "/temp", icd.FloatJSONField{}),
		)
		ic = icd.ICD{Key: uuid.New(), Name: "Plant", Messages: []icd.Message{m}}
		created = false
		idx = createChannel(ctx, telem.TimestampT)
		value = createChannel(ctx, telem.Float64T)
		stageIndex(ctx, idx, value)
		virtual = channel.Channel{
			Name:     UniqueChannelName(),
			DataType: telem.Float64T,
			Virtual:  true,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return channelSvc.NewWriter(tx).Create(ctx, &virtual)
		})).To(Succeed())
	})

	// request adds to ic a message with the payload of body that sends an HTTP request
	// of method to path, with params, and returns it.
	request := func(
		body icd.Payload,
		method xhttp.Method,
		path string,
		params ...icd.HTTPParameter,
	) icd.Message {
		msg := icd.Message{
			Key:     uuid.New(),
			Name:    string(method) + " " + path,
			Payload: body,
			HTTP: &icd.HTTPRequest{
				Method:     method,
				Path:       path,
				Parameters: params,
			},
		}
		ic.Messages = append(ic.Messages, msg)
		return msg
	}

	// sends returns the binding that sends v as parameter key.
	sends := func(key icd.FieldKey, v string) icd.WriteBinding {
		return icd.WriteBinding{Variant: icd.ValueWriteBinding{
			WriteBaseBinding: icd.WriteBaseBinding{Field: key},
			Value:            icd.WriteValue{Variant: icd.StringWriteValue{Value: v}},
		}}
	}

	// read returns an enabled endpoint that sends a GET request to path, with the
	// query parameter unit=c, and reads m through bindings.
	read := func(path string, bindings ...icd.ReadBinding) http.ReadEndpoint {
		unit := icd.HTTPParameter{
			Key:      uuid.New(),
			Name:     "unit",
			Location: icd.HTTPParameterLocationQuery,
		}
		req := request(
			icd.Payload{Variant: icd.TextPayload{Delimiter: ","}},
			xhttp.MethodGet,
			path,
			unit,
		)
		return http.ReadEndpoint{
			Key: uuid.New().String(),
			ICD: new(ic.Key),
			Request: &icd.WriteMessage{
				Message:  req.Key,
				Bindings: []icd.WriteBinding{sends(unit.Key, "c")},
			},
			Messages: []icd.ReadMessage{
				{Message: m.Key, Bindings: bindings},
			},
		}
	}

	// write returns an enabled endpoint that sends the payload of m in a PUT request to
	// path, with its second field bound to each of chs.
	write := func(path string, chs ...channel.Key) http.WriteEndpoint {
		bindings := make([]icd.WriteBinding, len(chs))
		for i, ch := range chs {
			bindings[i] = icd.WriteBinding{Variant: icd.ChannelWriteBinding{
				WriteBaseBinding: icd.WriteBaseBinding{Field: fieldKey(m, 1)},
				Channel:          ch,
			}}
		}
		msg := request(m.Payload, xhttp.MethodPut, path)
		return http.WriteEndpoint{
			Key:     uuid.New().String(),
			ICD:     new(ic.Key),
			Message: &icd.WriteMessage{Message: msg.Key, Bindings: bindings},
		}
	}

	bind := func(field int, ch channel.Key) icd.ReadBinding {
		return icd.ReadBinding{Field: fieldKey(m, field), Channel: ch}
	}

	storeFor := func(
		ctx context.Context,
		d device.Key,
		reads []http.ReadEndpoint,
		writes []http.WriteEndpoint,
	) {
		GinkgoHelper()
		r := http.ReadConfig{Device: new(device.TypedKey(d)), Endpoints: reads}
		r.SetKey(uuid.New())
		w := http.WriteConfig{Device: new(device.TypedKey(d)), Endpoints: writes}
		w.SetKey(uuid.New())
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			if !created {
				if err := icdSvc.NewWriter(tx).Create(ctx, &ic); err != nil {
					return err
				}
				created = true
			}
			if err := gorp.NewCreate[uuid.UUID, *http.ReadConfig]().
				Entry(&r).
				Exec(ctx, tx); err != nil {
				return err
			}
			return gorp.NewCreate[uuid.UUID, *http.WriteConfig]().
				Entry(&w).
				Exec(ctx, tx)
		})).To(Succeed())
	}

	store := func(
		ctx context.Context,
		reads []http.ReadEndpoint,
		writes []http.WriteEndpoint,
	) {
		GinkgoHelper()
		storeFor(ctx, dev.Key, reads, writes)
	}

	move := func(ctx context.Context) server.Server {
		GinkgoHelper()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.DeviceMigration(devices).Run(ctx, tx, alamos.Instrumentation{})
		})).To(Succeed())
		var s server.Server
		Expect(svc.Servers.NewRetrieve().
			Where(server.MatchKeys(device.TypedKey(dev.Key))).
			Entry(&s).
			Exec(ctx, db)).To(Succeed())
		return s
	}

	It("Should bind each read field to its pointer",
		func(ctx SpecContext) {
			store(ctx, []http.ReadEndpoint{
				read("/status", bind(0, idx.Key()), bind(1, value.Key())),
			}, nil)
			s := move(ctx)
			request := server.ReadRequest{
				Method: xhttp.MethodGet,
				Path:   "/status",
				Query:  []xhttp.QueryParam{{Parameter: "unit", Value: "c"}},
			}
			Expect(s.Reads).To(HaveExactElements(
				server.Read{
					Key:     idx.Key().String(),
					Request: request,
					Pointer: "/ts",
					Channel: idx.Key(),
				},
				server.Read{
					Key:     value.Key().String(),
					Request: request,
					Pointer: "/temp",
					Channel: value.Key(),
				},
			))
		},
	)

	Describe("A host with a query", func() {
		// params returns the name and the default of each query parameter of each
		// request
		// of ic.
		params := func(ctx SpecContext) [][]xhttp.QueryParam {
			GinkgoHelper()
			var got icd.ICD
			Expect(icdSvc.NewRetrieve().
				Where(icd.MatchKeys(ic.Key)).
				Entry(&got).
				Exec(ctx, db)).To(Succeed())
			var out [][]xhttp.QueryParam
			for _, msg := range got.Messages {
				if msg.HTTP == nil {
					continue
				}
				out = append(out, lo.Map(msg.HTTP.Parameters, func(
					p icd.HTTPParameter, _ int,
				) xhttp.QueryParam {
					Expect(p.Location).To(Equal(icd.HTTPParameterLocationQuery))
					return xhttp.QueryParam{
						Parameter: p.Name,
						Value:     lo.FromPtr(p.Default),
					}
				}))
			}
			return out
		}
		at := func(ctx SpecContext, location string) {
			GinkgoHelper()
			dev.Location, dev.Name = location, uuid.New().String()
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return gorp.WrapWriter[device.Key, *device.Device](tx).Set(ctx, &dev)
			})).To(Succeed())
		}
		report := func(ctx SpecContext) []string {
			GinkgoHelper()
			var all []status.Status[any]
			Expect(statusSvc.NewRetrieve[any]().Entries(&all).Exec(ctx, db)).
				To(Succeed())
			return lo.FilterMap(all, func(s status.Status[any], _ int) (string, bool) {
				return s.Description, s.Name == dev.Name &&
					s.Message == "Changed server in the update"
			})
		}

		It("Should add nothing for no parameter", func(ctx SpecContext) {
			at(ctx, "10.0.0.5/a?")
			store(ctx, []http.ReadEndpoint{read("/status")}, nil)
			move(ctx)
			Expect(params(ctx)).To(Equal([][]xhttp.QueryParam{{{Parameter: "unit"}}}))
			Expect(report(ctx)).To(BeEmpty())
		})

		It("Should add each parameter to each request and the health check", func(
			ctx SpecContext,
		) {
			at(ctx, "10.0.0.5/a?token=hunter2&area=1%202&flag")
			disabled := read("/spare")
			disabled.Disabled = true
			store(ctx,
				[]http.ReadEndpoint{read("/status", bind(1, value.Key())), disabled},
				[]http.WriteEndpoint{write("/setpoint", virtual.Key())},
			)
			host := []xhttp.QueryParam{
				{Parameter: "token", Value: "hunter2"},
				{Parameter: "area", Value: "1 2"},
				{Parameter: "flag"},
			}
			s := move(ctx)
			Expect(s.BasePath).To(Equal("/a"))
			Expect(s.HealthCheck.QueryParams).To(Equal(host))
			own := append([]xhttp.QueryParam{{Parameter: "unit"}}, host...)
			Expect(params(ctx)).To(Equal([][]xhttp.QueryParam{own, own, host}))
			Expect(s.Reads).To(HaveLen(1))
			Expect(s.Reads[0].Request.Query).To(ConsistOf(append(
				[]xhttp.QueryParam{{Parameter: "unit", Value: "c"}}, host...,
			)))
			Expect(report(ctx)).To(HaveExactElements(And(
				ContainSubstring("go out with each export of an ICD"),
				Not(ContainSubstring("hunter2")),
			)))
		})

		It("Should make one parameter the API key of the server", func(
			ctx SpecContext,
		) {
			at(ctx, "10.0.0.5?token=hunter2")
			store(ctx, []http.ReadEndpoint{read("/status", bind(1, value.Key()))}, nil)
			s := move(ctx)
			k, ok := s.Auth.Variant.(auth.APIKeyQueryParamAuth)
			Expect(ok).To(BeTrue())
			Expect(k.Parameter).To(Equal("token"))
			Expect(string(MustSucceed(secretSvc.Reveal(ctx, db, k.Key))[k.Key])).
				To(Equal("hunter2"))
			Expect(params(ctx)).To(Equal([][]xhttp.QueryParam{{{Parameter: "unit"}}}))
			Expect(s.HealthCheck.QueryParams).To(BeEmpty())
			Expect(report(ctx)).To(HaveExactElements(And(
				ContainSubstring("`token` of the host is now the API key"),
				Not(ContainSubstring("hunter2")),
			)))
		})

		DescribeTable(
			"Should make no API key of a parameter that a request holds",
			func(ctx SpecContext, location string, disabled bool, props map[string]any) {
				dev.Properties = props
				at(ctx, location)
				ep := read("/status")
				ep.Disabled = disabled
				store(ctx, []http.ReadEndpoint{ep}, nil)
				Expect(move(ctx).Auth.Variant).To(Equal(auth.NoneAuth{}))
			},
			Entry("in an endpoint with no binding", "10.0.0.5?unit=k", false, nil),
			Entry("in a disabled endpoint", "10.0.0.5?unit=k", true, nil),
			Entry("in the health check", "10.0.0.5?full=2", false, map[string]any{
				"version": 1, "health_check": map[string]any{"path": "/health?full=1"},
			}),
			Entry("with no value", "10.0.0.5?flag", false, nil),
		)

		It("Should keep the value of a request that sets the same parameter", func(
			ctx SpecContext,
		) {
			dev.Properties = map[string]any{
				"version": 1,
				"health_check": map[string]any{
					"path": "/health?unit=f&unit=k",
				},
			}
			at(ctx, "10.0.0.5?unit=hunter2&area=1&area=2")
			store(ctx, []http.ReadEndpoint{read("/status", bind(1, value.Key()))}, nil)
			s := move(ctx)
			// The Driver sends the last value of a name in a health check.
			Expect(s.HealthCheck.QueryParams).To(Equal([]xhttp.QueryParam{
				{Parameter: "unit", Value: "f"},
				{Parameter: "unit", Value: "k"},
				{Parameter: "area", Value: "1"},
			}))
			Expect(s.Reads[0].Request.Query).To(ConsistOf(
				xhttp.QueryParam{Parameter: "unit", Value: "c"},
				xhttp.QueryParam{Parameter: "area", Value: "1"},
			))
			Expect(report(ctx)).To(HaveExactElements(And(
				ContainSubstring("`GET /status` keeps its own `unit`."),
				ContainSubstring("The health check keeps its own `unit`."),
				ContainSubstring("The host repeated `area`"),
				Not(ContainSubstring("hunter2")),
			)))
		})
	})

	It("Should bind each write endpoint to its command channel", func(ctx SpecContext) {
		store(ctx, nil, []http.WriteEndpoint{write("/setpoint", value.Key())})
		Expect(move(ctx).Writes).To(HaveExactElements(SatisfyAll(
			HaveField("Key", value.Key().String()),
			HaveField("Request.Method", xhttp.MethodPut),
			HaveField("Request.Path", "/setpoint"),
			HaveField("Request.Query", BeEmpty()),
			HaveField("Channel", value.Key()),
			HaveField("Field", HaveValue(Equal(fieldKey(m, 1)))),
		)))
	})

	Describe("Reads that no task makes", func() {
		// update stages the endpoints of a read config as v5.ReadMigration stages them,
		// moves the config and the device, and returns the config and the server.
		update := func(
			ctx context.Context,
			endpoints ...http.InlineEndpoint,
		) (http.ReadConfig, server.Server) {
			GinkgoHelper()
			cfg := http.ReadConfig{
				Key:    uuid.New(),
				Device: new(device.TypedKey(dev.Key)),
				Rate:   1,
				Endpoints: lo.Map(endpoints, func(
					e http.InlineEndpoint, _ int,
				) http.ReadEndpoint {
					return http.ReadEndpoint{Key: e.Key}
				}),
			}
			staged := MustSucceed(json.Marshal(http.InlineRead{Endpoints: endpoints}))
			names := func(
				context.Context, gorp.Tx, []uuid.UUID,
			) (map[uuid.UUID]string, error) {
				return map[uuid.UUID]string{cfg.Key: "Plant"}, nil
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				if err := gorp.WrapWriter[uuid.UUID, *http.ReadConfig](tx).
					Set(ctx, &cfg); err != nil {
					return err
				}
				if err := tx.Set(
					ctx, v5.StagedFieldsKVKey(cfg.Key), staged,
				); err != nil {
					return err
				}
				return svc.ICDMigration(names, func(
					context.Context, gorp.Tx, uuid.UUID, int,
				) ([]uuid.UUID, error) {
					return nil, nil
				}).Run(ctx, tx, alamos.Instrumentation{})
			})).To(Succeed())
			s := move(ctx)
			var moved http.ReadConfig
			Expect(gorp.BindValue(gorp.NewRetrieve[uuid.UUID, *http.ReadConfig]().
				Where(gorp.MatchKeys[uuid.UUID, *http.ReadConfig](cfg.Key)), &moved).
				Exec(ctx, db)).To(Succeed())
			return moved, s
		}
		endpoint := func(path string, fields ...http.ReadField) http.InlineEndpoint {
			return http.InlineEndpoint{
				Key:         uuid.New().String(),
				Method:      xhttp.MethodPost,
				Path:        path,
				QueryParams: []xhttp.QueryParam{{Parameter: "unit", Value: "c"}},
				Fields:      fields,
			}
		}
		field := func(pointer string, ch channel.Key, disabled bool) http.ReadField {
			return http.ReadField{
				Key:      pointer,
				Pointer:  pointer,
				DataType: telem.Float64T,
				Channel:  ch,
				Disabled: disabled,
			}
		}
		// reads returns the matcher of the read that endpoint(path) makes of pointer.
		reads := func(path, pointer string, ch channel.Channel) types.GomegaMatcher {
			return And(
				HaveField("Request.Method", xhttp.MethodPost),
				HaveField("Request.Path", path),
				HaveField(
					"Request.Query",
					[]xhttp.QueryParam{{Parameter: "unit", Value: "c"}},
				),
				HaveField("Pointer", BeEquivalentTo(pointer)),
				HaveField("Channel", ch.Key()),
			)
		}
		// storeReads makes the device store channels, by path and pointer.
		storeReads := func(ctx context.Context, paths map[string]any) {
			GinkgoHelper()
			for path, channels := range paths {
				paths[path] = map[string]any{"index": idx.Key(), "channels": channels}
			}
			dev.Properties = map[string]any{"version": 1, "read": paths}
			Expect(gorp.WrapWriter[device.Key, *device.Device](db).Set(ctx, &dev)).
				To(Succeed())
		}

		It("Should give the server the channel of a disabled field, which stays off",
			func(ctx SpecContext) {
				cfg, s := update(ctx, endpoint("/status",
					field("/off", virtual.Key(), true),
					field("/on", value.Key(), false),
				))
				Expect(cfg.Endpoints[0].Messages[0].Bindings).To(HaveExactElements(
					HaveField("Channel", value.Key()),
				))
				Expect(s.Reads).To(HaveExactElements(
					reads("/status", "/on", value),
					reads("/status", "/off", virtual),
				))
			},
		)

		It("Should give the server the channels of an endpoint with no enabled field",
			func(ctx SpecContext) {
				cfg, s := update(
					ctx,
					endpoint("/status", field("/off", value.Key(), true)),
				)
				Expect(cfg.Endpoints[0].Disabled).To(BeTrue())
				Expect(cfg.Endpoints[0].Messages[0].Bindings).To(BeEmpty())
				Expect(s.Reads).To(HaveExactElements(
					reads("/status", "/off", value),
				))
			},
		)

		It(
			"Should keep the read of an enabled field over a disabled one of its channel",
			func(ctx SpecContext) {
				_, s := update(ctx,
					endpoint("/first", field("/off", value.Key(), true)),
					endpoint("/second", field("/on", value.Key(), false)),
				)
				Expect(s.Reads).To(HaveExactElements(reads("/second", "/on", value)))
			},
		)

		It("Should keep no read of a missing channel or of an index channel",
			func(ctx SpecContext) {
				_, s := update(ctx, endpoint("/status",
					field("/ts", idx.Key(), true),
					field("/on", value.Key(), false),
					field("/gone", 99999, true),
				))
				Expect(s.Reads).To(HaveExactElements(reads("/status", "/on", value)))
			},
		)

		It("Should give the server the channel that the device stores for a path of a "+
			"task",
			func(ctx SpecContext) {
				storeReads(ctx, map[string]any{
					"/tank_farm": map[string]any{
						"/on":        idx.Key(),
						"/max_level": virtual.Key(),
						"/gone":      99999,
					},
				})
				_, s := update(
					ctx,
					endpoint("/tankFarm", field("/on", value.Key(), false)),
				)
				Expect(s.Reads).To(HaveExactElements(
					reads("/tankFarm", "/on", value),
					reads("/tankFarm", "/maxLevel", virtual),
				))
			},
		)

		It(
			"Should give the server the channel that the device stores for a path of no "+
				"task",
			func(ctx SpecContext) {
				dev.Location += "?site=a&zone=b"
				storeReads(ctx, map[string]any{
					"/old": map[string]any{"/level": virtual.Key()},
					// The channel of a task, at an older path.
					"/older": map[string]any{"/level": value.Key()},
				})
				_, s := update(
					ctx,
					endpoint("/status", field("/on", value.Key(), false)),
				)
				Expect(s.Reads).To(HaveExactElements(
					HaveField("Channel", value.Key()),
					And(
						HaveField("Request.Method", xhttp.MethodGet),
						HaveField("Request.Path", "/old"),
						HaveField(
							"Request.Query",
							[]xhttp.QueryParam{
								{Parameter: "site", Value: "a"},
								{Parameter: "zone", Value: "b"},
							},
						),
						HaveField("Pointer", BeEquivalentTo("/level")),
						HaveField("Channel", virtual.Key()),
					),
				))
			},
		)

		It("Should move a device whose stored reads do not decode",
			func(ctx SpecContext) {
				dev.Properties = map[string]any{
					"version": 1, "read": map[string]any{"/status": "bad"},
				}
				Expect(gorp.WrapWriter[device.Key, *device.Device](db).Set(ctx, &dev)).
					To(Succeed())
				_, s := update(
					ctx,
					endpoint("/status", field("/on", value.Key(), false)),
				)
				Expect(s.Reads).To(HaveLen(1))
			},
		)
	})

	It("Should keep the case of task paths and pointers over the stored device keys",
		func(ctx SpecContext) {
			m = jsonMessage("Sensor",
				jsonField("camel", "/sensorData/maxTemp", icd.FloatJSONField{}),
				jsonField("snake", "/sensor_data/max_temp", icd.FloatJSONField{}),
			)
			ic = icd.ICD{Key: uuid.New(), Name: "Sensors", Messages: []icd.Message{m}}
			other := createChannel(ctx, telem.Float64T)
			stageIndex(ctx, idx, other)
			// The Console stored each path and pointer key in snake_case, whatever the
			// case in the task.
			dev.Properties = map[string]any{
				"version": 1,
				"read": map[string]any{
					"/api/sensor_data": map[string]any{
						"index": idx.Key(),
						"channels": map[string]any{
							"/sensor_data/max_temp": value.Key(),
						},
					},
				},
				"write": map[string]any{
					"/api/set_point": value.Key(),
					"PUT /api/set_point#" + fieldKey(m, 1).String(): value.Key(),
				},
			}
			Expect(gorp.WrapWriter[device.Key, *device.Device](db).Set(ctx, &dev)).
				To(Succeed())
			store(ctx,
				[]http.ReadEndpoint{
					read("/api/sensorData", bind(0, value.Key())),
					read("/api/sensor_data", bind(1, other.Key())),
				},
				[]http.WriteEndpoint{
					write("/api/setPoint", value.Key()),
					write("/api/set_point", other.Key()),
				},
			)
			s := move(ctx)
			Expect(s.Reads).To(HaveExactElements(
				SatisfyAll(
					HaveField("Request.Path", "/api/sensorData"),
					HaveField("Pointer", BeEquivalentTo("/sensorData/maxTemp")),
					HaveField("Channel", value.Key()),
				),
				SatisfyAll(
					HaveField("Request.Path", "/api/sensor_data"),
					HaveField("Pointer", BeEquivalentTo("/sensor_data/max_temp")),
					HaveField("Channel", other.Key()),
				),
			))
			Expect(s.Writes).To(HaveExactElements(
				SatisfyAll(
					HaveField("Request.Path", "/api/setPoint"),
					HaveField("Channel", value.Key()),
				),
				SatisfyAll(
					HaveField("Request.Path", "/api/set_point"),
					HaveField("Channel", other.Key()),
				),
			))
		},
	)

	It("Should bind each stored command channel of the device to its field",
		func(ctx SpecContext) {
			field := fieldKey(m, 1)
			dev.Properties = map[string]any{
				"version": 1,
				"write": map[string]any{
					"PUT /setpoint#" + field.String(): virtual.Key(),
					"PUT /tasked#" + field.String():   value.Key(),
					"PUT /invalid":                    idx.Key(),
				},
			}
			Expect(gorp.WrapWriter[device.Key, *device.Device](db).Set(ctx, &dev)).
				To(Succeed())
			store(ctx, nil, []http.WriteEndpoint{write("/task", value.Key())})
			Expect(move(ctx).Writes).To(HaveExactElements(
				HaveField("Request.Path", "/task"),
				SatisfyAll(
					HaveField("Request.Method", xhttp.MethodPut),
					HaveField("Request.Path", "/setpoint"),
					HaveField("Channel", virtual.Key()),
					HaveField("Field", HaveValue(Equal(field))),
				),
			))
		},
	)

	It("Should give a stored command channel the parameters of the host",
		func(ctx SpecContext) {
			dev.Location += "?site=a&token=x&site=b"
			dev.Properties = map[string]any{
				"version": 1,
				"write": map[string]any{
					"PUT /setpoint#" + fieldKey(m, 1).String(): virtual.Key(),
				},
			}
			Expect(gorp.WrapWriter[device.Key, *device.Device](db).Set(ctx, &dev)).
				To(Succeed())
			Expect(move(ctx).Writes).To(HaveExactElements(
				HaveField("Request.Query", Equal([]xhttp.QueryParam{
					{Parameter: "site", Value: "a"},
					{Parameter: "token", Value: "x"},
				})),
			))
		},
	)

	It("Should skip disabled endpoints and bindings to no channel",
		func(ctx SpecContext) {
			r := read("/status", bind(1, value.Key()))
			r.Disabled = true
			w := write("/setpoint", value.Key())
			w.Disabled = true
			store(ctx, []http.ReadEndpoint{r, read("/other", bind(1, 0))},
				[]http.WriteEndpoint{w, write("/other", 0)})
			s := move(ctx)
			Expect(s.Reads).To(BeEmpty())
			Expect(s.Writes).To(BeEmpty())
		},
	)

	It("Should skip a read of a field that the ICD lacks", func(ctx SpecContext) {
		store(ctx, []http.ReadEndpoint{read("/status", icd.ReadBinding{
			Field:   uuid.New(),
			Channel: value.Key(),
		})}, nil)
		Expect(move(ctx).Reads).To(BeEmpty())
	})

	It("Should skip an endpoint whose ICD lacks its request", func(ctx SpecContext) {
		r := read("/status", bind(1, value.Key()))
		r.Request.Message = uuid.New()
		w := write("/setpoint", value.Key())
		w.Message.Message = m.Key
		store(ctx, []http.ReadEndpoint{r}, []http.WriteEndpoint{w})
		s := move(ctx)
		Expect(s.Reads).To(BeEmpty())
		Expect(s.Writes).To(BeEmpty())
	})

	DescribeTable("Should fill each request as the Driver, the Console, and the "+
		"Python client fill it", func(ctx SpecContext, c requestCase) {
		params := make([]icd.HTTPParameter, len(c.Parameters))
		var given []icd.WriteBinding
		for i, p := range c.Parameters {
			params[i] = icd.HTTPParameter{
				Key:      uuid.New(),
				Name:     p.Name,
				Location: p.Location,
				Default:  p.Default,
			}
			if p.Value != nil {
				given = append(given, sends(params[i].Key, *p.Value))
			}
		}
		req := request(
			icd.Payload{Variant: icd.TextPayload{Delimiter: ","}},
			xhttp.MethodGet,
			c.Path,
			params...,
		)
		r := read("/ignored", bind(1, value.Key()))
		r.Request = &icd.WriteMessage{Message: req.Key, Bindings: given}
		store(ctx, []http.ReadEndpoint{r}, nil)
		query := BeEmpty()
		if len(c.Expected.Query) > 0 {
			query = ConsistOf(c.Expected.Query)
		}
		Expect(move(ctx).Reads).To(HaveExactElements(HaveField(
			"Request",
			SatisfyAll(
				HaveField("Method", xhttp.MethodGet),
				HaveField("Path", c.Expected.Path),
				HaveField("Query", query),
			),
		)))
	}, requestEntries())

	It("Should skip a read from an ICD that no longer exists", func(ctx SpecContext) {
		r := read("/status", bind(1, value.Key()))
		r.ICD = new(uuid.New())
		store(ctx, []http.ReadEndpoint{r}, nil)
		Expect(move(ctx).Reads).To(BeEmpty())
	})

	It("Should keep a read of a virtual channel", func(ctx SpecContext) {
		store(ctx, []http.ReadEndpoint{read("/status", bind(1, virtual.Key()))}, nil)
		Expect(move(ctx).Reads).To(HaveExactElements(SatisfyAll(
			HaveField("Pointer", "/temp"),
			HaveField("Channel", virtual.Key()),
		)))
	})

	DescribeTable("Should drop a binding",
		func(
			ctx SpecContext,
			bindings func() ([]http.ReadEndpoint, []http.WriteEndpoint),
			reads, writes int,
		) {
			r, w := bindings()
			store(ctx, r, w)
			s := move(ctx)
			Expect(s.Reads).To(HaveLen(reads))
			Expect(s.Writes).To(HaveLen(writes))
		},
		Entry("to a missing channel",
			func() ([]http.ReadEndpoint, []http.WriteEndpoint) {
				return []http.ReadEndpoint{read("/status", bind(1, 9999))},
					[]http.WriteEndpoint{write("/setpoint", 9999)}
			}, 0, 0,
		),
		Entry("to a channel that another binding has",
			func() ([]http.ReadEndpoint, []http.WriteEndpoint) {
				return []http.ReadEndpoint{
					read("/a", bind(1, value.Key())),
					read("/b", bind(1, value.Key())),
				}, []http.WriteEndpoint{
					write("/a", value.Key()),
					write("/b", value.Key()),
				}
			}, 1, 1,
		),
		Entry("that the server refuses",
			func() ([]http.ReadEndpoint, []http.WriteEndpoint) {
				return nil, []http.WriteEndpoint{
					write("/setpoint", value.Key(), idx.Key()),
				}
			}, 0, 1,
		),
	)

	It("Should leave out the bindings of another device", func(ctx SpecContext) {
		other := device.Device{
			Key:      uuid.New().String(),
			Rack:     dev.Rack,
			Location: "10.0.0.6",
			Make:     "http",
			Model:    "HTTP server",
			Name:     "Other API",
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return gorp.WrapWriter[device.Key, *device.Device](tx).Set(ctx, &other)
		})).To(Succeed())
		storeFor(ctx, other.Key, nil, []http.WriteEndpoint{
			write("/setpoint", value.Key()),
		})
		Expect(move(ctx).Writes).To(BeEmpty())
	})
})
