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
	"strings"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/http"
	"github.com/synnaxlabs/synnax/pkg/service/http/auth"
	"github.com/synnaxlabs/synnax/pkg/service/http/server"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	xhttp "github.com/synnaxlabs/x/http"
	"github.com/synnaxlabs/x/payload"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("DeviceMigration of a host with a query", func() {
	var (
		svc            *http.Service
		devices        *device.Service
		dev            device.Device
		ic             icd.ICD
		m              icd.Message
		value, virtual channel.Channel
		created        bool
	)
	BeforeEach(func(ctx SpecContext) {
		racks := openRacks(ctx)
		devices = MustOpen(device.OpenService(ctx, device.ServiceConfig{
			DB:     db,
			Status: statusSvc,
		}))
		svc = openService(ctx)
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
		ic = icd.ICD{
			Key:      uuid.New(),
			Name:     uuid.New().String(),
			Messages: []icd.Message{m},
		}
		created = false
		value = createChannel(ctx, telem.Float64T)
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

	// read returns an enabled endpoint that sends a GET request to path, with the query
	// parameter unit=c, and reads m through bindings.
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

	store := func(
		ctx context.Context,
		reads []http.ReadEndpoint,
		writes []http.WriteEndpoint,
	) {
		GinkgoHelper()
		typed := device.TypedKey(dev.Key)
		r := http.ReadConfig{Device: &typed, Endpoints: reads}
		r.SetKey(uuid.New())
		w := http.WriteConfig{Device: &typed, Endpoints: writes}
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

	// params returns the name and the default of each query parameter of each request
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
		at(ctx, "10.0.0.5?unit=hunter2&area=2&flag=1&unit=hunter3&area=1")
		store(ctx, []http.ReadEndpoint{read("/status", bind(1, value.Key()))}, nil)
		s := move(ctx)
		// v0.62.1 sent each value of a name that the host repeated.
		host := []xhttp.QueryParam{
			{Parameter: "area", Value: "2"},
			{Parameter: "flag", Value: "1"},
			{Parameter: "area", Value: "1"},
		}
		Expect(s.HealthCheck.QueryParams).To(Equal(append([]xhttp.QueryParam{
			{Parameter: "unit", Value: "f"},
			{Parameter: "unit", Value: "k"},
		}, host...)))
		Expect(params(ctx)).To(Equal([][]xhttp.QueryParam{
			append([]xhttp.QueryParam{{Parameter: "unit"}}, host...),
		}))
		count := func(text string) func(string) int {
			return func(s string) int { return strings.Count(s, text) }
		}
		Expect(report(ctx)).To(HaveExactElements(And(
			WithTransform(count("`GET /status` keeps its own `unit`."), Equal(1)),
			WithTransform(count("The health check keeps its own `unit`."), Equal(1)),
			Not(ContainSubstring("hunter")),
			Not(ContainSubstring("`area`")),
		)))
	})
})
