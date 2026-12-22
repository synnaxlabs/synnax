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
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/http"
	"github.com/synnaxlabs/synnax/pkg/service/http/server"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	xhttp "github.com/synnaxlabs/x/http"
	"github.com/synnaxlabs/x/payload"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("DeviceMigration bindings", func() {
	var (
		svc        *http.Service
		devices    *device.Service
		dev        device.Device
		ic         icd.ICD
		m          icd.Message
		idx, value channel.Channel
		virtual    channel.Channel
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
		ic = icd.ICD{Name: "Plant", Messages: []icd.Message{m}}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return icdSvc.NewWriter(tx).Create(ctx, &ic)
		})).To(Succeed())
		idx = createChannel(ctx, telem.TimestampT, channel.Channel{})
		value = createChannel(ctx, telem.Float64T, idx)
		virtual = channel.Channel{
			Name:        UniqueChannelName(),
			DataType:    telem.Float64T,
			Leaseholder: node.Identity.HostKey,
			Virtual:     true,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return channelSvc.NewWriter(tx).Create(ctx, &virtual)
		})).To(Succeed())
	})

	read := func(path string, bindings ...icd.ReadBinding) http.ReadEndpoint {
		return http.ReadEndpoint{
			Key:         uuid.New().String(),
			Method:      xhttp.MethodGet,
			Path:        path,
			QueryParams: []xhttp.QueryParam{{Parameter: "unit", Value: "c"}},
			ICD:         new(ic.Key),
			Messages: []icd.ReadMessage{
				{Message: m.Key, Bindings: bindings},
			},
		}
	}

	write := func(path string, chs ...channel.Key) http.WriteEndpoint {
		bindings := make([]icd.WriteBinding, len(chs))
		for i, ch := range chs {
			bindings[i] = icd.WriteBinding{Variant: icd.ChannelWriteBinding{
				WriteBaseBinding: icd.WriteBaseBinding{Field: fieldKey(m, 1)},
				Channel:          ch,
			}}
		}
		return http.WriteEndpoint{
			Key:     uuid.New().String(),
			Method:  xhttp.MethodPut,
			Path:    path,
			ICD:     new(ic.Key),
			Message: &icd.WriteMessage{Message: m.Key, Bindings: bindings},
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

	It("Should keep the case of task paths and pointers over the stored device keys",
		func(ctx SpecContext) {
			m = jsonMessage("Sensor",
				jsonField("camel", "/sensorData/maxTemp", icd.FloatJSONField{}),
				jsonField("snake", "/sensor_data/max_temp", icd.FloatJSONField{}),
			)
			ic = icd.ICD{Name: "Sensors", Messages: []icd.Message{m}}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return icdSvc.NewWriter(tx).Create(ctx, &ic)
			})).To(Succeed())
			other := createChannel(ctx, telem.Float64T, idx)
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
