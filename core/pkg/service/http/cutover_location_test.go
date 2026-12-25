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
	"encoding/base64"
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
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	xhttp "github.com/synnaxlabs/x/http"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
)

// locationCutover moves a v0.62.1 HTTP device with a location to a server.
type locationCutover struct {
	svc     *http.Service
	devices *device.Service
	dev     device.Device
	ic      icd.ICD
	logs    *observer.ObservedLogs
	ins     alamos.Instrumentation
}

// newLocationCutover registers a BeforeEach that opens the services of the move and
// returns the fixture that it fills.
func newLocationCutover() *locationCutover {
	c := &locationCutover{}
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
		c.devices = MustOpen(device.OpenService(ctx, device.ServiceConfig{
			DB:     db,
			Status: statusSvc,
		}))
		c.svc = MustOpen(http.OpenService(ctx, http.ServiceConfig{
			DB:          db,
			Channel:     channelSvc,
			ICD:         icdSvc,
			Enumeration: enumerationSvc,
			Status:      statusSvc,
			Secret:      secretSvc,
			Certificate: certSvc,
		}))
		c.dev = device.Device{
			Key:   uuid.New().String(),
			Rack:  racks.EmbeddedKey,
			Make:  "http",
			Model: "HTTP server",
			Name:  uuid.New().String(),
		}
		core, observed := observer.New(zap.DebugLevel)
		c.logs = observed
		c.ins = alamos.New("test", alamos.WithLogger(MustSucceed(
			alamos.NewLogger(alamos.LoggerConfig{ZapLogger: zap.New(core)}),
		)))
	})
	return c
}

// upgrade stores a device at location with props and one read task that sends GET
// /status with params, and starts the move.
func (c *locationCutover) upgrade(
	ctx SpecContext,
	location string,
	props map[string]any,
	params ...icd.HTTPParameter,
) error {
	GinkgoHelper()
	c.dev.Location, c.dev.Properties = location, props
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
	c.ic = icd.ICD{Key: uuid.New(), Name: "Plant", Messages: []icd.Message{msg}}
	cfg := http.ReadConfig{
		Device: new(device.TypedKey(c.dev.Key)),
		Endpoints: []http.ReadEndpoint{{
			Key:     uuid.New().String(),
			ICD:     new(c.ic.Key),
			Request: &icd.WriteMessage{Message: msg.Key},
		}},
	}
	cfg.SetKey(uuid.New())
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		if err := icdSvc.NewWriter(tx).Create(ctx, &c.ic); err != nil {
			return err
		}
		if err := gorp.NewCreate[uuid.UUID, *http.ReadConfig]().
			Entry(&cfg).
			Exec(ctx, tx); err != nil {
			return err
		}
		return gorp.WrapWriter[device.Key, *device.Device](tx).Set(ctx, &c.dev)
	})).To(Succeed())
	// The specs share one store, so a device that stops the move must not stay.
	DeferCleanup(func(ctx SpecContext) {
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return c.devices.Delete(ctx, tx, c.dev.Key)
		})).To(Succeed())
	})
	return db.WithTx(ctx, func(tx gorp.Tx) error {
		return c.svc.DeviceMigration(c.devices).Run(ctx, tx, c.ins)
	})
}

func (c *locationCutover) moved(ctx SpecContext) server.Server {
	GinkgoHelper()
	var s server.Server
	Expect(c.svc.Servers.NewRetrieve().
		Where(server.MatchKeys(device.TypedKey(c.dev.Key))).
		Entry(&s).
		Exec(ctx, db)).To(Succeed())
	return s
}

// parameters returns the parameters of the request of the task.
func (c *locationCutover) parameters(ctx SpecContext) []icd.HTTPParameter {
	GinkgoHelper()
	var got icd.ICD
	Expect(icdSvc.NewRetrieve().
		Where(icd.MatchKeys(c.ic.Key)).
		Entry(&got).
		Exec(ctx, db)).To(Succeed())
	return got.Messages[0].HTTP.Parameters
}

// reports returns the texts of the statuses that name the device.
func (c *locationCutover) reports(ctx SpecContext) string {
	GinkgoHelper()
	var all []status.Status[any]
	Expect(statusSvc.NewRetrieve[any]().Entries(&all).Exec(ctx, db)).To(Succeed())
	return strings.Join(lo.FilterMap(all, func(
		s status.Status[any], _ int,
	) (string, bool) {
		return s.Message + ": " + s.Description, s.Name == c.dev.Name
	}), "\n")
}

var _ = Describe("Cutover location", func() {
	c := newLocationCutover()
	upgrade, moved, parameters, reports := c.upgrade, c.moved, c.parameters, c.reports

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
		Entry("with an at sign", "me:p@ss", "me", "p@ss"),
		Entry("with an escape and a percent sign", "me:50%off%21", "me", "50%off!"),
		Entry("with a password that is not UTF-8", "me:%FF", "me", "\xff"),
	)

	// curl sent each of these as basic auth. The Driver sends the key as it is.
	DescribeTable(
		"Should make a login that basic auth does not take the API key",
		func(ctx SpecContext, login, sent, note string) {
			Expect(upgrade(ctx, login+"@10.0.0.5", nil)).To(Succeed())
			k := as[auth.APIKeyHeaderAuth](moved(ctx).Auth.Variant)
			Expect(k.Header).To(Equal("Authorization"))
			value := string(MustSucceed(secretSvc.Reveal(ctx, db, k.Key))[k.Key])
			encoded, ok := strings.CutPrefix(value, "Basic ")
			Expect(ok).To(BeTrue())
			Expect(string(MustSucceed(base64.StdEncoding.DecodeString(encoded)))).
				To(Equal(sent))
			Expect(reports(ctx)).To(And(
				ContainSubstring("The user name of the host "+note),
				Not(ContainSubstring(encoded)),
			))
		},
		Entry("with no user name", ":pw", ":pw", "is empty"),
		Entry("with a control character", "h%01:pw", "h\x01:pw",
			"holds a control character"),
		Entry(
			"with a user name that is not UTF-8",
			"%FF:pw",
			"\xff:pw",
			"is not UTF-8",
		),
	)

	DescribeTable("Should make a basic auth that a server does not take the API key",
		func(ctx SpecContext, name, sent string) {
			Expect(upgrade(ctx, "10.0.0.5", map[string]any{
				"version": 1,
				"auth": map[string]any{
					"type": "basic", "username": name, "password": "hunter",
				},
			})).To(Succeed())
			k := as[auth.APIKeyHeaderAuth](moved(ctx).Auth.Variant)
			Expect(k.Header).To(Equal("Authorization"))
			Expect(string(MustSucceed(secretSvc.Reveal(ctx, db, k.Key))[k.Key])).
				To(Equal("Basic " + base64.StdEncoding.EncodeToString([]byte(sent))))
			Expect(reports(ctx)).To(And(
				ContainSubstring("The user name of the server is empty"),
				Not(ContainSubstring("hunter")),
			))
		},
		Entry("with no user name", "", ":hunter"),
		Entry("with a colon first", ":me", ":me:hunter"),
	)

	DescribeTable("Should move an IPv6 address with a zone, as curl took it",
		func(ctx SpecContext, host, expected string) {
			Expect(upgrade(ctx, host+":8080/api", nil)).To(Succeed())
			Expect(moved(ctx).Address.Host).To(BeEquivalentTo(expected))
		},
		Entry("after a bare percent sign", "[fe80::1%eth0]", "fe80::1%eth0"),
		Entry("after an escape", "[fe80::1%25eth0]", "fe80::1%eth0"),
		Entry("with the number 25", "[fe80::1%25]", "fe80::1%25"),
		Entry("with the number 25 after an escape", "[fe80::1%2525]", "fe80::1%25"),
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
		Entry("a flag and a Latin-1 name", "10.0.0.5?token&unM%FCnchenit"),
		Entry("a user name with one Latin-1 letter", "me%FF:pw@10.0.0.5"),
	)

	// The server refuses the header after the move stored the key.
	It("Should leave no secret of a device that it drops", func(ctx SpecContext) {
		before := MustSucceed(
			gorp.NewRetrieve[secret.Key, *secret.Secret]().Count(ctx, db),
		)
		Expect(upgrade(ctx, "10.0.0.5?a=1&b=2", map[string]any{
			"version": 1,
			"auth": map[string]any{
				"type": "api_key", "send_as": "header", "header": "X Key", "key": "k",
			},
		})).To(Succeed())
		Expect(reports(ctx)).To(ContainSubstring("Deleted device in the update"))
		Expect(parameters(ctx)).To(BeEmpty())
		Expect(gorp.NewRetrieve[secret.Key, *secret.Secret]().Count(ctx, db)).
			To(Equal(before))
	})

	DescribeTable("Should keep the base path as v0.62.1 sent it",
		func(ctx SpecContext, path, expected string) {
			Expect(upgrade(ctx, "10.0.0.5"+path+"?a=1#b", nil)).To(Succeed())
			Expect(moved(ctx).BasePath).To(BeEquivalentTo(expected))
		},
		Entry("with a percent sign", "/50%off/a", "/50%off/a"),
		Entry("with an escape", "/a%20b", "/a%20b"),
		Entry("with a caret", "/a^b", "/a^b"),
		Entry("with a letter outside ASCII", "/ä", "/ä"),
		Entry("with a space, which a base path cannot hold", "/a b", "/a%20b"),
	)

	It("Should store the normal form of an address", func(ctx SpecContext) {
		Expect(upgrade(ctx, "me:pw@192.168.001.005:80", nil)).To(Succeed())
		Expect(moved(ctx).Address.Host).To(BeEquivalentTo("192.168.1.5"))
	})

	It("Should drop a host that can mean two addresses", func(ctx SpecContext) {
		Expect(upgrade(ctx, "me:hunter@192.168.1.010", nil)).To(Succeed())
		Expect(reports(ctx)).To(And(
			ContainSubstring("Deleted device in the update"),
			ContainSubstring("can mean two addresses"),
			Not(ContainSubstring("hunter")),
		))
	})

	own := func() icd.HTTPParameter {
		return icd.HTTPParameter{
			Key:      uuid.New(),
			Name:     "authorization",
			Location: icd.HTTPParameterLocationHeader,
			Default:  new("Bearer hunter"),
		}
	}
	checked := map[string]any{
		"version": 1,
		"health_check": map[string]any{
			"method": "GET",
			"path":   "/health",
			"headers": []any{
				map[string]any{"name": "Authorization", "value": "Bearer hunter"},
			},
		},
	}

	// v0.62.1 sent the header of a request in place of the login of the host. The
	// Driver sends the basic auth of the server in place of the header.
	It("Should leave out a login that no request sent", func(ctx SpecContext) {
		Expect(upgrade(ctx, "me:hunter@10.0.0.5", checked, own())).To(Succeed())
		Expect(moved(ctx).Auth.Variant).To(Equal(auth.NoneAuth{}))
		Expect(reports(ctx)).To(And(
			ContainSubstring("the user name and the password of the host are left out"),
			Not(ContainSubstring("hunter")),
		))
	})

	It("Should keep a login that the health check sent", func(ctx SpecContext) {
		Expect(upgrade(ctx, "me:hunter@10.0.0.5", nil, own())).To(Succeed())
		Expect(as[auth.BasicAuth](moved(ctx).Auth.Variant).Username).To(Equal("me"))
		Expect(reports(ctx)).To(And(
			ContainSubstring("header that these set: `GET /status`."),
			Not(ContainSubstring("hunter")),
		))
	})

	It("Should keep a login that a request sent", func(ctx SpecContext) {
		Expect(upgrade(ctx, "me:hunter@10.0.0.5", checked)).To(Succeed())
		Expect(as[auth.BasicAuth](moved(ctx).Auth.Variant).Username).To(Equal("me"))
		Expect(reports(ctx)).
			To(ContainSubstring("header that these set: the health check."))
	})

	// v0.62.1 sent the header with the empty token, and so never the login.
	It("Should give a server with an empty token no auth", func(ctx SpecContext) {
		Expect(upgrade(ctx, "me:hunter@10.0.0.5", map[string]any{
			"version": 1, "auth": map[string]any{"type": "bearer", "token": ""},
		})).To(Succeed())
		Expect(moved(ctx).Auth.Variant).To(Equal(auth.NoneAuth{}))
		Expect(reports(ctx)).To(And(
			ContainSubstring("The bearer token of the server is empty"),
			ContainSubstring("left out, as v0.62.1 did not send them"),
			Not(ContainSubstring("hunter")),
		))
	})

	It("Should leave out the login of a host beside an API key header", func(
		ctx SpecContext,
	) {
		Expect(upgrade(ctx, "me:hunter@10.0.0.5", map[string]any{
			"version": 1,
			"auth": map[string]any{
				"type": "api_key", "send_as": "header", "header": "X-Key", "key": "k",
			},
		})).To(Succeed())
		Expect(as[auth.APIKeyHeaderAuth](moved(ctx).Auth.Variant).Header).
			To(Equal("X-Key"))
		Expect(reports(ctx)).
			To(ContainSubstring("the user name and the password of the host are left out"))
	})

	DescribeTable("Should leave out and report text that is not UTF-8",
		func(ctx SpecContext, location, note string, kept ...string) {
			Expect(upgrade(ctx, location, nil)).To(Succeed())
			s := moved(ctx)
			Expect(s.Auth.Variant).To(Equal(auth.NoneAuth{}))
			names := lo.Map(parameters(ctx), func(p icd.HTTPParameter, _ int) string {
				return p.Name
			})
			Expect(names).To(ConsistOf(kept))
			Expect(s.HealthCheck.QueryParams).To(HaveLen(len(kept)))
			Expect(reports(ctx)).To(ContainSubstring(note))
		},
		Entry("a value", "10.0.0.5?ort=M%FCnchen&area=1",
			"The parameter `ort` of the host is left out", "area"),
		Entry("a name", "10.0.0.5?%FF=a&area=1&unit=k",
			"A parameter of the host is left out", "area", "unit"),
		Entry("the only name", "10.0.0.5?%FF=a", "A parameter of the host is left out"),
	)

	It("Should make one Latin-1 value the API key", func(ctx SpecContext) {
		Expect(upgrade(ctx, "10.0.0.5?ort=M%FCnchen", nil)).To(Succeed())
		k := as[auth.APIKeyQueryParamAuth](moved(ctx).Auth.Variant)
		Expect(k.Parameter).To(Equal("ort"))
		Expect(string(MustSucceed(secretSvc.Reveal(ctx, db, k.Key))[k.Key])).
			To(Equal("M\xfcnchen"))
	})

	It("Should leave a Latin-1 value out of the health check", func(ctx SpecContext) {
		Expect(upgrade(ctx, "10.0.0.5", map[string]any{
			"version": 1,
			"health_check": map[string]any{
				"method": "GET", "path": "/health?ort=M%FCnchen&load=50%",
			},
		})).To(Succeed())
		check := moved(ctx).HealthCheck
		Expect(check.Path).To(Equal("/health"))
		Expect(check.QueryParams).
			To(Equal([]xhttp.QueryParam{{Parameter: "load", Value: "50%"}}))
		Expect(reports(ctx)).
			To(ContainSubstring("The parameter `ort` of the health check is left out"))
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
			for _, e := range c.logs.All() {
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
