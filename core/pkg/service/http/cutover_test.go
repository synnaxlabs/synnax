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
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/http"
	"github.com/synnaxlabs/synnax/pkg/service/http/auth"
	"github.com/synnaxlabs/synnax/pkg/service/http/server"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	legacydevicev2 "github.com/synnaxlabs/synnax/pkg/service/legacy/device/versions/v2"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/tls"
	xhttp "github.com/synnaxlabs/x/http"
	"github.com/synnaxlabs/x/net"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

var _ = Describe("DeviceMigration", func() {
	var (
		svc     *http.Service
		racks   *rack.Service
		devices *device.Service
	)
	BeforeEach(func(ctx SpecContext) {
		racks = openRacks(ctx)
		devices = MustOpen(device.OpenService(ctx, device.ServiceConfig{
			DB:     db,
			Status: statusSvc,
		}))
		svc = openService(ctx)
	})

	create := func(
		ctx SpecContext,
		mk, location string,
		props map[string]any,
	) device.Device {
		GinkgoHelper()
		key := uuid.New().String()
		dev := device.Device{
			Key:        key,
			Rack:       racks.EmbeddedKey,
			Location:   location,
			Make:       mk,
			Model:      "HTTP server",
			Name:       "Weather API " + device.TypedKey(key).String(),
			Properties: props,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return gorp.WrapWriter[device.Key, *device.Device](tx).Set(ctx, &dev)
		})).To(Succeed())
		return dev
	}

	run := func(ctx SpecContext) {
		GinkgoHelper()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.DeviceMigration(devices).Run(ctx, tx, alamos.Instrumentation{})
		})).To(Succeed())
	}

	retrieve := func(ctx SpecContext, dev device.Device) (server.Server, error) {
		var s server.Server
		err := svc.Servers.NewRetrieve().
			Where(server.MatchKeys(device.TypedKey(dev.Key))).
			Entry(&s).
			Exec(ctx, db)
		return s, err
	}

	move := func(ctx SpecContext, location string, props map[string]any) server.Server {
		GinkgoHelper()
		dev := create(ctx, "http", location, props)
		run(ctx)
		return MustSucceed(retrieve(ctx, dev))
	}

	reveal := func(ctx SpecContext, key secret.Key) string {
		GinkgoHelper()
		return string(MustSucceed(secretSvc.Reveal(ctx, db, key))[key])
	}

	It("Should convert the connection of a v1 device", func(ctx SpecContext) {
		s := move(ctx, "api.example.com:8443/v2", map[string]any{
			"version":                 1,
			"timeout_ms":              250,
			"max_concurrent_requests": 10,
			"max_response_size":       1024,
			"auth":                    map[string]any{"type": "bearer", "token": "tok"},
		})
		Expect(s.Name).To(Equal("Weather API " + s.Key.String()))
		Expect(s.Rack).To(Equal(racks.EmbeddedKey))
		Expect(s.Address).To(Equal(net.Address{
			Host: "api.example.com",
			Port: new(uint16(8443)),
		}))
		Expect(s.BasePath).To(Equal("/v2"))
		Expect(s.Timeout).To(Equal(250 * telem.Millisecond))
		Expect(s.MaxConcurrentRequests).To(Equal(uint32(10)))
		t := as[tls.TLSTransport](s.Transport.Variant)
		Expect(t.ServerTrust.Variant).To(Equal(tls.SystemRootsServerTrust{}))
		Expect(
			reveal(ctx, as[auth.BearerAuth](s.Auth.Variant).Token),
		).To(Equal("tok"))
	})

	It("Should keep the group of a device", func(ctx SpecContext) {
		dev := create(ctx, "http", "api.example.com", map[string]any{"version": 1})
		g := group.Group{
			Key:    uuid.New(),
			Name:   "APIs",
			Scope:  resource.TypeDevice,
			Parent: new(racks.EmbeddedKey.ResourceID()),
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			if err := gorp.NewCreate[group.Key, *group.Group]().
				Entry(&g).
				Exec(ctx, tx); err != nil {
				return err
			}
			dev.Group = &g.Key
			return gorp.WrapWriter[device.Key, *device.Device](tx).Set(ctx, &dev)
		})).To(Succeed())
		run(ctx)
		Expect(MustSucceed(retrieve(ctx, dev)).Group).To(Equal(&g.Key))
	})

	It("Should use plain text when secure is false", func(ctx SpecContext) {
		s := move(ctx, "10.0.0.5", map[string]any{"version": 1, "secure": false})
		Expect(s.Transport.Variant).To(Equal(tls.PlaintextTransport{}))
		Expect(s.Address).To(Equal(net.Address{Host: "10.0.0.5"}))
		Expect(s.BasePath).To(BeEmpty())
	})

	It("Should disable validation when verify_ssl is false", func(ctx SpecContext) {
		s := move(ctx, "10.0.0.5", map[string]any{"version": 1, "verify_ssl": false})
		t := as[tls.TLSTransport](s.Transport.Variant)
		Expect(t.ServerTrust.Variant).To(Equal(tls.ValidationDisabledServerTrust{}))
	})

	DescribeTable("Should clamp the timeout and connect for as long",
		func(ctx SpecContext, props map[string]any, expected telem.TimeSpan) {
			s := move(ctx, "10.0.0.5", props)
			Expect(s.Timeout).To(Equal(expected))
			Expect(s.ConnectTimeout).To(Equal(expected))
		},
		Entry(
			"longer than the default connect timeout",
			map[string]any{"timeout_ms": 30_000},
			30*telem.Second,
		),
		Entry("missing", map[string]any{}, 100*telem.Millisecond),
		Entry("too short", map[string]any{"timeout_ms": 1}, 10*telem.Millisecond),
		Entry("too long", map[string]any{"timeout_ms": 7_200_000}, telem.Hour),
		Entry(
			"longer than a time span holds",
			map[string]any{"timeout_ms": 1e16},
			telem.Hour,
		),
	)

	It("Should keep the connect timeout when the server gets its handle", func(
		ctx SpecContext,
	) {
		dev := create(ctx, "http", "10.0.0.5", map[string]any{
			"version": 1, "timeout_ms": 30_000,
		})
		run(ctx)
		moved := MustSucceed(retrieve(ctx, dev))
		Expect(moved.Handle).To(BeEmpty())
		Expect(moved.ConnectTimeout).To(Equal(30 * telem.Second))
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Servers.FillHandles(ctx, tx)
		})).To(Succeed())
		filled := MustSucceed(retrieve(ctx, dev))
		Expect(filled.Handle).ToNot(BeEmpty())
		moved.Handle = filled.Handle
		Expect(filled).To(Equal(moved))
	})

	It("Should cap the concurrent requests at 64", func(ctx SpecContext) {
		s := move(ctx, "10.0.0.5", map[string]any{"max_concurrent_requests": 500})
		Expect(s.MaxConcurrentRequests).To(Equal(uint32(64)))
	})

	It("Should convert a v0 API key into a header key", func(ctx SpecContext) {
		s := move(ctx, "10.0.0.5", map[string]any{
			"auth": map[string]any{"type": "api_key", "header": "X-Key", "key": "k"},
		})
		Expect(s.MaxConcurrentRequests).To(Equal(uint32(6)))
		a := as[auth.APIKeyHeaderAuth](s.Auth.Variant)
		Expect(a.Header).To(Equal("X-Key"))
		Expect(reveal(ctx, a.Key)).To(Equal("k"))
	})

	It("Should convert v0 query parameters into a query key", func(ctx SpecContext) {
		s := move(ctx, "10.0.0.5", map[string]any{
			"auth":         map[string]any{"type": "none"},
			"query_params": map[string]any{"token": "k"},
		})
		a := as[auth.APIKeyQueryParamAuth](s.Auth.Variant)
		Expect(a.Parameter).To(Equal("token"))
		Expect(reveal(ctx, a.Key)).To(Equal("k"))
	})

	It("Should store a basic password as a secret", func(ctx SpecContext) {
		s := move(ctx, "10.0.0.5", map[string]any{
			"version": 1,
			"auth": map[string]any{
				"type":     "basic",
				"username": "admin",
				"password": "pw",
			},
		})
		a := as[auth.BasicAuth](s.Auth.Variant)
		Expect(a.Username).To(Equal("admin"))
		Expect(a.Password).ToNot(BeNil())
		Expect(reveal(ctx, *a.Password)).To(Equal("pw"))
	})

	DescribeTable("Should move an empty token or API key with no auth",
		func(ctx SpecContext, a map[string]any) {
			before := MustSucceed(secretSvc.NewRetrieve().Count(ctx, db))
			s := move(ctx, "10.0.0.5", map[string]any{"version": 1, "auth": a})
			Expect(s.Auth.Variant).To(Equal(auth.NoneAuth{}))
			Expect(secretSvc.NewRetrieve().Count(ctx, db)).To(Equal(before))
		},
		Entry("bearer", map[string]any{"type": "bearer", "token": ""}),
		Entry("API key", map[string]any{
			"type":   "api_key",
			"header": "X-Key",
			"key":    "",
		}),
	)

	It("Should store no secret for an empty basic password", func(ctx SpecContext) {
		before := MustSucceed(secretSvc.NewRetrieve().Count(ctx, db))
		s := move(ctx, "10.0.0.5", map[string]any{
			"version": 1,
			"auth": map[string]any{
				"type":     "basic",
				"username": "admin",
				"password": "",
			},
		})
		a := as[auth.BasicAuth](s.Auth.Variant)
		Expect(a.Username).To(Equal("admin"))
		Expect(a.Password).To(BeNil())
		Expect(secretSvc.NewRetrieve().Count(ctx, db)).To(Equal(before))
	})

	It("Should carry the health check", func(ctx SpecContext) {
		s := move(ctx, "10.0.0.5", map[string]any{
			"version": 1,
			"health_check": map[string]any{
				"method":            "POST",
				"path":              "/health",
				"body":              "{}",
				"headers":           []any{map[string]any{"name": "A", "value": "b"}},
				"validate_response": true,
				"response": map[string]any{
					"pointer":             "/ok",
					"expected_value_type": "boolean",
					"expected_value":      true,
				},
			},
		})
		h := s.HealthCheck
		Expect(h.Method).To(Equal(xhttp.MethodPost))
		Expect(h.Path).To(Equal("/health"))
		Expect(h.Body).To(Equal("{}"))
		Expect(h.Headers).To(Equal([]xhttp.Header{{Name: "A", Value: "b"}}))
		Expect(h.Response.Variant).To(Equal(server.BooleanResponse{
			Pointer:       "/ok",
			ExpectedValue: true,
		}))
	})

	It("Should drop v0 query parameters that are not one API key", func(
		ctx SpecContext,
	) {
		s := move(ctx, "10.0.0.5", map[string]any{
			"auth":         map[string]any{"type": "none"},
			"query_params": map[string]any{"token": "k", "units": "si"},
		})
		Expect(s.Auth.Variant).To(Equal(auth.NoneAuth{}))
	})

	It("Should convert a v1 query parameter API key", func(ctx SpecContext) {
		s := move(ctx, "10.0.0.5", map[string]any{
			"version": 1,
			"auth": map[string]any{
				"type":      "api_key",
				"send_as":   "query_param",
				"parameter": "token",
				"key":       "k",
			},
		})
		a := as[auth.APIKeyQueryParamAuth](s.Auth.Variant)
		Expect(a.Parameter).To(Equal("token"))
		Expect(reveal(ctx, a.Key)).To(Equal("k"))
	})

	It("Should trim the header of an API key", func(ctx SpecContext) {
		s := move(ctx, "10.0.0.5", map[string]any{
			"version": 1,
			"auth": map[string]any{
				"type":    "api_key",
				"send_as": "header",
				"header":  "X-Key ",
				"key":     "k",
			},
		})
		Expect(as[auth.APIKeyHeaderAuth](s.Auth.Variant).Header).To(Equal("X-Key"))
	})

	DescribeTable("Should drop a health check response",
		func(ctx SpecContext, validate bool, response map[string]any) {
			s := move(ctx, "10.0.0.5", map[string]any{
				"version": 1,
				"health_check": map[string]any{
					"method":            "GET",
					"path":              "/health",
					"validate_response": validate,
					"response":          response,
				},
			})
			Expect(s.HealthCheck.Path).To(Equal("/health"))
			Expect(s.HealthCheck.Response).To(BeNil())
		},
		Entry("that is not validated", false, map[string]any{
			"pointer":             "/ok",
			"expected_value_type": "boolean",
			"expected_value":      true,
		}),
		Entry("whose value does not match its type", true, map[string]any{
			"pointer":             "/ok",
			"expected_value_type": "number",
			"expected_value":      "yes",
		}),
	)

	It("Should move the query of a health check path", func(ctx SpecContext) {
		s := move(ctx, "10.0.0.5", map[string]any{
			"version":      1,
			"health_check": map[string]any{"method": "GET", "path": " /status?full=1"},
		})
		Expect(s.HealthCheck.Path).To(Equal("/status"))
		Expect(s.HealthCheck.QueryParams).To(Equal([]xhttp.QueryParam{
			{Parameter: "full", Value: "1"},
		}))
	})

	It("Should replace an invalid health check with the default", func(
		ctx SpecContext,
	) {
		s := move(ctx, "10.0.0.5", map[string]any{
			"version": 1,
			"health_check": map[string]any{
				"method":  "GET",
				"path":    "/health",
				"headers": []any{map[string]any{"name": "A B", "value": "c"}},
			},
		})
		Expect(s.HealthCheck.Path).To(BeEmpty())
		Expect(s.HealthCheck.Headers).To(BeEmpty())
		var all []status.Status[any]
		Expect(statusSvc.NewRetrieve[any]().Entries(&all).Exec(ctx, db)).To(Succeed())
		Expect(all).To(ContainElement(And(
			HaveField("Message", "Changed server in the update"),
			HaveField(
				"Description",
				ContainSubstring("the server has the default one now"),
			),
		)))
	})

	It("Should carry the status of a device", func(ctx SpecContext) {
		dev := create(ctx, "http", "10.0.0.5", map[string]any{})
		prev := legacydevicev2.Status{
			Owner:   new(dev.ResourceID()),
			Name:    dev.Name,
			Time:    telem.TimeStamp(42),
			Variant: status.VariantSuccess,
			Message: "Connected",
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return statusSvc.NewMigrationWriter(tx).Set(ctx, new(prev.ToAny()))
		})).To(Succeed())
		run(ctx)
		var got server.Status
		Expect(statusSvc.NewRetrieve[server.StatusDetails]().
			Where(status.MatchOwners[server.StatusDetails](
				server.ResourceID(device.TypedKey(dev.Key)),
			)).
			Entry(&got).
			Exec(ctx, db)).To(Succeed())
		Expect(got.Time).To(Equal(telem.TimeStamp(42)))
		Expect(got.Message).To(Equal("Connected"))
	})

	DescribeTable("Should keep credentials out of the warning for a dropped device",
		func(ctx SpecContext, location, reason string) {
			core, logs := observer.New(zapcore.WarnLevel)
			logger := MustSucceed(alamos.NewLogger(alamos.LoggerConfig{
				ZapLogger: zap.New(core),
			}))
			ins := alamos.New("http", alamos.WithLogger(logger))
			create(ctx, "http", location, map[string]any{})
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.DeviceMigration(devices).Run(ctx, tx, ins)
			})).To(Succeed())
			entries := logs.FilterMessage(
				"dropped a legacy device that cannot move to its typed table",
			).All()
			Expect(entries).To(HaveLen(1))
			Expect(entries[0].ContextMap()).To(HaveKeyWithValue("reason", reason))
		},
		Entry(
			"user info in a URL that does not parse",
			"me:hunter2@10.0.0.5/\x01",
			"location is not a valid URL",
		),
		Entry(
			"a password with a '#'",
			"me:hun#ter2@10.0.0.5",
			"location is not a valid URL",
		),
		Entry(
			"a password with a '?'",
			"me:hun?ter2@10.0.0.5",
			"location is not a valid URL",
		),
	)

	DescribeTable("Should drop a device that cannot move",
		func(ctx SpecContext, location string, props map[string]any) {
			secrets := MustSucceed(secretSvc.NewRetrieve().Count(ctx, db))
			dev := create(ctx, "http", location, props)
			run(ctx)
			Expect(retrieve(ctx, dev)).Error().To(MatchError(query.ErrNotFound))
			Expect(devices.NewRetrieve().
				Where(gorp.MatchKeys[device.Key, *device.Device](dev.Key)).
				Exists(ctx, db)).To(BeFalse())
			Expect(secretSvc.NewRetrieve().Count(ctx, db)).To(Equal(secrets))
		},
		Entry("a bad port", "10.0.0.5:99999", map[string]any{}),
		Entry("undecodable properties", "10.0.0.5", map[string]any{
			"timeout_ms": "fast",
		}),
		Entry("an unknown auth type", "10.0.0.5", map[string]any{
			"version": 1,
			"auth":    map[string]any{"type": "oauth"},
		}),
	)

	DescribeTable("Should move the login of a location and send the same header",
		func(ctx SpecContext, location, name, password string, props map[string]any) {
			dev := create(ctx, "http", location, props)
			run(ctx)
			s := MustSucceed(retrieve(ctx, dev))
			Expect(s.Address.Host).To(Equal(net.Host("10.0.0.5")))
			basic, ok := s.Auth.Variant.(auth.BasicAuth)
			Expect(ok).To(BeTrue())
			Expect(basic.Username).To(Equal(name))
			key := *basic.Password
			Expect(string(MustSucceed(secretSvc.Reveal(ctx, db, key))[key])).
				To(Equal(password))
		},
		Entry("user info", "me:p%40w@10.0.0.5", "me", "p@w", map[string]any{}),
		Entry("user info beside an empty API key", "me:pw@10.0.0.5", "me", "pw",
			map[string]any{"version": 1, "auth": map[string]any{
				"type": "api_key", "send_as": "header", "header": "X-Key",
			}},
		),
		Entry("a user name with a colon", "10.0.0.5", "a", "b:pw", map[string]any{
			"version": 1,
			"auth": map[string]any{
				"type": "basic", "username": "a:b", "password": "pw",
			},
		}),
		Entry("user info beside a login", "me:x@10.0.0.5", "you", "pw", map[string]any{
			"version": 1,
			"auth": map[string]any{
				"type": "basic", "username": "you", "password": "pw",
			},
		}),
	)

	DescribeTable("Should keep the API key of a server over the parts of its location",
		func(ctx SpecContext, props map[string]any) {
			dev := create(ctx, "http", "me:hunter2@10.0.0.5?key=hunter3&area=1", props)
			dev.Name = uuid.New().String()
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return gorp.WrapWriter[device.Key, *device.Device](tx).Set(ctx, &dev)
			})).To(Succeed())
			run(ctx)
			s := MustSucceed(retrieve(ctx, dev))
			k, ok := s.Auth.Variant.(auth.APIKeyQueryParamAuth)
			Expect(ok).To(BeTrue())
			Expect(k.Parameter).To(Equal("key"))
			Expect(string(MustSucceed(secretSvc.Reveal(ctx, db, k.Key))[k.Key])).
				To(Equal("own"))
			Expect(s.HealthCheck.QueryParams).
				To(Equal([]xhttp.QueryParam{{Parameter: "area", Value: "1"}}))
			var all []status.Status[any]
			Expect(statusSvc.NewRetrieve[any]().Entries(&all).Exec(ctx, db)).
				To(Succeed())
			Expect(all).To(ContainElement(And(
				HaveField("Name", dev.Name),
				HaveField("Message", "Changed server in the update"),
				HaveField("Description", And(
					ContainSubstring(
						"the user name and the password of the host are left",
					),
					ContainSubstring("The API key has the name `key`"),
					Not(ContainSubstring("hunter")),
				)),
			)))
		},
		Entry("in the v1 shape", map[string]any{
			"version": 1,
			"auth": map[string]any{
				"type": "api_key", "send_as": "query_param",
				"parameter": "key", "key": "own",
			},
		}),
		Entry("in the v0 shape", map[string]any{
			"query_params": map[string]any{"key": "own"},
		}),
	)

	It("Should report each limit that took the nearest value", func(ctx SpecContext) {
		dev := create(ctx, "http", "me:hunter2@10.0.0.5", map[string]any{
			"timeout_ms":              7_200_000,
			"max_concurrent_requests": 500,
		})
		dev.Name = uuid.New().String()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return gorp.WrapWriter[device.Key, *device.Device](tx).Set(ctx, &dev)
		})).To(Succeed())
		run(ctx)
		var all []status.Status[any]
		Expect(statusSvc.NewRetrieve[any]().Entries(&all).Exec(ctx, db)).To(Succeed())
		Expect(all).To(ContainElement(And(
			HaveField("Name", dev.Name),
			HaveField("Description", And(
				ContainSubstring(
					"`timeout_ms` 7200000 was out of range and is now 3600000",
				),
				ContainSubstring(
					"`max_concurrent_requests` 500 was out of range and is now 64",
				),
				ContainSubstring("are now the basic auth of the server"),
				Not(ContainSubstring("hunter2")),
			)),
		)))
	})

	It("Should leave out the fragment of a location", func(ctx SpecContext) {
		dev := create(ctx, "http", "10.0.0.5/a#part", map[string]any{})
		run(ctx)
		Expect(MustSucceed(retrieve(ctx, dev)).BasePath).To(Equal("/a"))
	})

	It("Should move each device once", func(ctx SpecContext) {
		dev := create(ctx, "HTTP", "10.0.0.5", map[string]any{
			"version": 1,
			"auth":    map[string]any{"type": "bearer", "token": "tok"},
		})
		run(ctx)
		secrets := MustSucceed(secretSvc.NewRetrieve().Count(ctx, db))
		run(ctx)
		MustSucceed(retrieve(ctx, dev))
		Expect(secretSvc.NewRetrieve().Count(ctx, db)).To(Equal(secrets))
	})

	It("Should leave a device of another make alone", func(ctx SpecContext) {
		dev := create(ctx, "opc", "10.0.0.5", map[string]any{})
		run(ctx)
		Expect(retrieve(ctx, dev)).Error().To(MatchError(query.ErrNotFound))
		Expect(db.Get([]byte("sy_device_quarantine/" + dev.Key))).Error().
			To(MatchError(query.ErrNotFound))
	})

	It("Should delete each moved device from the legacy table", func(ctx SpecContext) {
		dev := create(ctx, "http", "10.0.0.5", map[string]any{"version": 1})
		run(ctx)
		MustSucceed(retrieve(ctx, dev))
		Expect(devices.NewRetrieve().
			Where(gorp.MatchKeys[device.Key, *device.Device](dev.Key)).
			Exists(ctx, db)).To(BeFalse())
	})

	storeRead := func(ctx SpecContext, srv *server.Key) http.ReadConfig {
		GinkgoHelper()
		cfg := http.ReadConfig{Device: srv}
		cfg.SetKey(uuid.New())
		Expect(gorp.NewCreate[uuid.UUID, *http.ReadConfig]().
			Entry(&cfg).
			Exec(ctx, db)).To(Succeed())
		return cfg
	}

	readServer := func(ctx SpecContext, key uuid.UUID) *server.Key {
		GinkgoHelper()
		var cfg http.ReadConfig
		Expect(gorp.BindValue(gorp.NewRetrieve[uuid.UUID, *http.ReadConfig]().
			Where(gorp.MatchKeys[uuid.UUID, *http.ReadConfig](key)), &cfg).
			Exec(ctx, db)).To(Succeed())
		return cfg.Device
	}

	It("Should clear the server of a config whose device did not move", func(
		ctx SpecContext,
	) {
		moved := create(ctx, "http", "10.0.0.5", map[string]any{"version": 1})
		gone := create(ctx, "http", "10.0.0.5:99999", map[string]any{})
		keep := storeRead(ctx, new(device.TypedKey(moved.Key)))
		cleared := storeRead(ctx, new(device.TypedKey(gone.Key)))
		var write http.WriteConfig
		write.Device = new(device.TypedKey(gone.Key))
		write.SetKey(uuid.New())
		Expect(gorp.NewCreate[uuid.UUID, *http.WriteConfig]().
			Entry(&write).
			Exec(ctx, db)).To(Succeed())
		run(ctx)
		Expect(readServer(ctx, keep.Key)).
			To(HaveValue(Equal(device.TypedKey(moved.Key))))
		Expect(readServer(ctx, cleared.Key)).To(BeNil())
		var got http.WriteConfig
		Expect(gorp.BindValue(gorp.NewRetrieve[uuid.UUID, *http.WriteConfig]().
			Where(gorp.MatchKeys[uuid.UUID, *http.WriteConfig](write.Key)), &got).
			Exec(ctx, db)).To(Succeed())
		Expect(got.Device).To(BeNil())
	})

	It("Should refuse to delete a moved server that a task config uses", func(
		ctx SpecContext,
	) {
		dev := create(ctx, "http", "10.0.0.5", map[string]any{"version": 1})
		run(ctx)
		key := device.TypedKey(dev.Key)
		storeRead(ctx, &key)
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Servers.NewWriter(tx).Delete(ctx, key)
		})).To(MatchError(validate.ErrValidation))
		MustSucceed(retrieve(ctx, dev))
	})
})
