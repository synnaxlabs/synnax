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
	"encoding/json/v2"
	"fmt"
	"strings"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role"
	"github.com/synnaxlabs/synnax/pkg/service/http"
	"github.com/synnaxlabs/synnax/pkg/service/http/auth"
	"github.com/synnaxlabs/synnax/pkg/service/http/server"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	xhttp "github.com/synnaxlabs/x/http"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
)

var _ = Describe("Check: the host of a v0.62.1 HTTP device", func() {
	var (
		svc     *http.Service
		devices *device.Service
		dev     device.Device
		ic      icd.ICD
		logs    *observer.ObservedLogs
		ins     alamos.Instrumentation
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
			Key:   uuid.New().String(),
			Rack:  racks.EmbeddedKey,
			Make:  "http",
			Model: "HTTP server",
			Name:  uuid.New().String(),
		}
		core, observed := observer.New(zap.DebugLevel)
		logs = observed
		ins = alamos.New("check", alamos.WithLogger(MustSucceed(
			alamos.NewLogger(alamos.LoggerConfig{ZapLogger: zap.New(core)}),
		)))
	})

	// upgrade stores a device at location with props and one read task that sends GET
	// /status with params, and starts the move.
	upgrade := func(
		ctx SpecContext,
		location string,
		props map[string]any,
		params ...icd.HTTPParameter,
	) error {
		GinkgoHelper()
		dev.Location, dev.Properties = location, props
		msg := icd.Message{
			Key:     uuid.New(),
			Name:    "GET /status",
			Payload: icd.Payload{Variant: icd.TextPayload{Delimiter: ","}},
			HTTP: &icd.HTTPRequest{
				Method:     xhttp.MethodGet,
				Path:       "/status",
				Parameters: params,
			},
		}
		ic = icd.ICD{Key: uuid.New(), Name: "Plant", Messages: []icd.Message{msg}}
		cfg := http.ReadConfig{
			Device: new(device.TypedKey(dev.Key)),
			Endpoints: []http.ReadEndpoint{{
				Key:     uuid.New().String(),
				ICD:     new(ic.Key),
				Request: &icd.WriteMessage{Message: msg.Key},
			}},
		}
		cfg.SetKey(uuid.New())
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			if err := icdSvc.NewWriter(tx).Create(ctx, &ic); err != nil {
				return err
			}
			if err := gorp.NewCreate[uuid.UUID, *http.ReadConfig]().
				Entry(&cfg).
				Exec(ctx, tx); err != nil {
				return err
			}
			return gorp.WrapWriter[device.Key, *device.Device](tx).Set(ctx, &dev)
		})).To(Succeed())
		// The specs share one store, so a device that stops the move must not stay.
		DeferCleanup(func(ctx SpecContext) {
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return devices.Delete(ctx, tx, dev.Key)
			})).To(Succeed())
		})
		return db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.DeviceMigration(devices).Run(ctx, tx, ins)
		})
	}

	moved := func(ctx SpecContext) server.Server {
		GinkgoHelper()
		var s server.Server
		Expect(svc.Servers.NewRetrieve().
			Where(server.MatchKeys(device.TypedKey(dev.Key))).
			Entry(&s).
			Exec(ctx, db)).To(Succeed())
		return s
	}

	// parameters returns the parameters of the request of the task.
	parameters := func(ctx SpecContext) []icd.HTTPParameter {
		GinkgoHelper()
		var got icd.ICD
		Expect(icdSvc.NewRetrieve().
			Where(icd.MatchKeys(ic.Key)).
			Entry(&got).
			Exec(ctx, db)).To(Succeed())
		return got.Messages[0].HTTP.Parameters
	}

	// reports returns the texts of the statuses that name the device.
	reports := func(ctx SpecContext) string {
		GinkgoHelper()
		var all []status.Status[any]
		Expect(statusSvc.NewRetrieve[any]().Entries(&all).Exec(ctx, db)).To(Succeed())
		return strings.Join(lo.FilterMap(all, func(
			s status.Status[any], _ int,
		) (string, bool) {
			return s.Message + ": " + s.Description, s.Name == dev.Name
		}), "\n")
	}

	// curl took each of these logins in v0.62.1 and sent it as basic auth.
	DescribeTable("Should keep a device whose login curl took",
		func(ctx SpecContext, login, name, password string) {
			Expect(upgrade(ctx, login+"@10.0.0.5", nil)).To(Succeed())
			Expect(reports(ctx)).ToNot(ContainSubstring("Deleted device"))
			basic := as[auth.BasicAuth](moved(ctx).Auth.Variant)
			Expect(basic.Username).To(Equal(name))
			Expect(basic.Password).ToNot(BeNil())
			key := *basic.Password
			Expect(string(MustSucceed(secretSvc.Reveal(ctx, db, key))[key])).
				To(Equal(password))
		},
		Entry("plain", "me:pw", "me", "pw"),
		Entry("with a caret", "me:pa^ss", "me", "pa^ss"),
		Entry("with a bar", "me:pa|ss", "me", "pa|ss"),
		Entry("with a bracket", "me:pa[ss", "me", "pa[ss"),
		Entry("with a quote", `me:pa"ss`, "me", `pa"ss`),
		Entry("with a percent sign", "me:50%off", "me", "50%off"),
		Entry("with a letter outside ASCII", "me:pä", "me", "pä"),
	)

	// curl sent each of these logins in v0.62.1. A basic auth cannot hold them, but an
	// API key in the Authorization header sends the same.
	DescribeTable("Should send the header of a login that basic auth cannot hold",
		func(ctx SpecContext, login, header string) {
			Expect(upgrade(ctx, login+"@10.0.0.5", nil)).To(Succeed())
			sent := as[auth.APIKeyHeaderAuth](moved(ctx).Auth.Variant)
			Expect(sent.Header).To(Equal("Authorization"))
			Expect(string(MustSucceed(secretSvc.Reveal(ctx, db, sent.Key))[sent.Key])).
				To(Equal(header))
		},
		Entry("no user name", ":pw", "Basic OnB3"),
		Entry("a control character", "h%01:pw", "Basic aAE6cHc="),
		Entry("a user name that is not UTF-8", "me%FF:pw", "Basic bWX/OnB3"),
	)

	It("Should keep a host with leading zeros in its address", func(ctx SpecContext) {
		Expect(upgrade(ctx, "192.168.001.005", nil)).To(Succeed())
		Expect(moved(ctx).Address.Host).To(BeEquivalentTo("192.168.1.5"))
	})

	// curl takes the zone of a link-local address with "%" and with "%25".
	DescribeTable("Should keep a host with an IPv6 zone",
		func(ctx SpecContext, location string) {
			Expect(upgrade(ctx, location, nil)).To(Succeed())
			Expect(moved(ctx).Address.Host).To(BeEquivalentTo("fe80::1%eth0"))
		},
		Entry("a bare percent sign", "[fe80::1%eth0]:8080/api"),
		Entry("an escaped percent sign", "[fe80::1%25eth0]:8080/api"),
	)

	// curl and Linux read 010 as 8 and macOS reads it as 10, so no one address is
	// right.
	DescribeTable("Should drop a host that can mean two addresses",
		func(ctx SpecContext, location string) {
			Expect(upgrade(ctx, location, nil)).To(Succeed())
			Expect(MustSucceed(svc.Servers.NewRetrieve().
				Where(server.MatchKeys(device.TypedKey(dev.Key))).
				Exists(ctx, db))).To(BeFalse())
			Expect(reports(ctx)).To(ContainSubstring("Deleted device"))
			Expect(reports(ctx)).To(ContainSubstring("starts with a zero"))
		},
		Entry("an octal last part", "192.168.1.010:8080/api"),
		Entry("a part with no octal reading", "192.168.1.08"),
	)

	DescribeTable("Should start and store a server that JSON can hold",
		func(ctx SpecContext, location string) {
			Expect(upgrade(ctx, location, nil)).To(Succeed())
			Expect(MustSucceed(json.Marshal(moved(ctx)))).ToNot(BeEmpty())
			Expect(MustSucceed(json.Marshal(parameters(ctx)))).ToNot(BeEmpty())
		},
		Entry("two plain parameters", "10.0.0.5?sig=a&area=1"),
		Entry("a Latin-1 value", "10.0.0.5?ort=M%FCnchen&area=1"),
		Entry("a name that is not UTF-8", "10.0.0.5?%FF=a&area=1"),
		Entry("one Latin-1 value", "10.0.0.5?ort=M%FCnchen"),
		Entry("one name that is not UTF-8", "10.0.0.5?%FF=a"),
		Entry("a user name that is not UTF-8", "%FF:pw@10.0.0.5"),
		Entry("a password that is not UTF-8", "me:%FF@10.0.0.5"),
		Entry("a control character", "10.0.0.5?sig=%00%0A&area=1"),
	)

	own := icd.HTTPParameter{
		Name:     "Authorization",
		Location: icd.HTTPParameterLocationHeader,
		Default:  new("Bearer own"),
	}

	// v0.62.1 gave curl the header of the request, and curl then left out the login of
	// the URL. The health check has no header, so it sent the login.
	It("Should keep a login that the health check sends", func(ctx SpecContext) {
		own.Key = uuid.New()
		Expect(upgrade(ctx, "me:pw@10.0.0.5", nil, own)).To(Succeed())
		Expect(moved(ctx).Auth.Variant).To(BeAssignableToTypeOf(auth.BasicAuth{}))
		Expect(reports(ctx)).To(ContainSubstring("`GET /status`"))
	})

	It("Should leave out a login that nothing sent", func(ctx SpecContext) {
		own.Key = uuid.New()
		Expect(upgrade(ctx, "me:pw@10.0.0.5", map[string]any{
			"version": 1,
			"health_check": map[string]any{
				"method": "GET",
				"path":   "/health",
				"headers": []any{
					map[string]any{"name": "Authorization", "value": "Bearer own"},
				},
			},
		}, own)).To(Succeed())
		Expect(moved(ctx).Auth.Variant).ToNot(BeAssignableToTypeOf(auth.BasicAuth{}))
	})

	It("Should report a login that an API key replaces", func(ctx SpecContext) {
		Expect(upgrade(ctx, "me:pw@10.0.0.5", map[string]any{
			"version": 1,
			"auth": map[string]any{
				"type": "api_key", "send_as": "header", "header": "X-Key", "key": "k",
			},
		})).To(Succeed())
		Expect(
			moved(ctx).Auth.Variant,
		).To(BeAssignableToTypeOf(auth.APIKeyHeaderAuth{}))
		Expect(reports(ctx)).To(ContainSubstring("are left out"))
	})

	It("Should report a health check that keeps its own value", func(ctx SpecContext) {
		Expect(upgrade(ctx, "10.0.0.5?unit=k&area=1", map[string]any{
			"version": 1,
			"health_check": map[string]any{
				"method": "GET",
				"path":   "/health",
				"query_params": []any{
					map[string]any{"parameter": "unit", "value": "c"},
				},
			},
		})).To(Succeed())
		Expect(moved(ctx).HealthCheck.QueryParams).To(Equal([]xhttp.QueryParam{
			{Parameter: "unit", Value: "c"},
			{Parameter: "area", Value: "1"},
		}))
		Expect(reports(ctx)).To(ContainSubstring("`unit`"))
	})

	DescribeTable(
		"Should keep a password out of each log and status",
		func(ctx SpecContext, location string, props map[string]any) {
			Expect(upgrade(ctx, location, props, icd.HTTPParameter{
				Key:      uuid.New(),
				Name:     "own",
				Location: icd.HTTPParameterLocationQuery,
				Default:  new("1"),
			})).To(Succeed())
			Expect(reports(ctx)).ToNot(ContainSubstring("hunter"))
			for _, e := range logs.All() {
				Expect(fmt.Sprint(e.Message, e.ContextMap())).
					ToNot(ContainSubstring("hunter"))
			}
		},
		Entry("two parameters", "10.0.0.5?a=hunter1&b=hunter2", nil),
		Entry(
			"a parameter that a request holds",
			"10.0.0.5?own=hunter1&b=hunter2",
			nil,
		),
		Entry("a repeated parameter", "10.0.0.5?a=hunter1&a=hunter2", nil),
		Entry("a login and a bad port", "me:hunter1@10.0.0.5:hunter2", nil),
		Entry("a login and a bad host", "me:hunter1@bad host", nil),
		Entry("a login and a host that is no host name", "me:hunter1@a!b", nil),
		Entry("a login with no user name", ":hunter1@10.0.0.5", nil),
		Entry("a user name with a control character", "h%00:hunter1@10.0.0.5", nil),
		Entry("a login with a slash", "me:hun/hunter1@10.0.0.5", nil),
		Entry("a path with a space", "10.0.0.5/a%20b?a=hunter1", nil),
		Entry("a token of a wrong type", "10.0.0.5", map[string]any{
			"auth": map[string]any{"type": "bearer", "token": []any{"hunter1"}},
		}),
		Entry("a token in place of an auth type", "10.0.0.5", map[string]any{
			"version": 1, "auth": map[string]any{"type": "hunter1"},
		}),
		Entry("a key as the name of a header", "10.0.0.5", map[string]any{
			"version": 1, "auth": map[string]any{
				"type": "api_key", "header": "hunter1 x", "key": "hunter2",
			},
		}),
		Entry("several v0 parameters", "10.0.0.5", map[string]any{
			"query_params": map[string]any{"a": "hunter1", "b": "hunter2"},
		}),
		Entry("a health check that is not valid", "10.0.0.5", map[string]any{
			"version": 1, "health_check": map[string]any{
				"method": "GET", "path": "/a b?k=hunter1",
				"headers": []any{map[string]any{"name": "a b", "value": "hunter2"}},
			},
		}),
		Entry("a write key that is not valid", "10.0.0.5", map[string]any{
			"version": 1, "write": map[string]any{"hunter1": 5},
		}),
	)
})
