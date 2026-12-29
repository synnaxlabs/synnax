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
	"github.com/synnaxlabs/synnax/pkg/service/http/auth"
	"github.com/synnaxlabs/synnax/pkg/service/http/server"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: the host of a v0.62.1 HTTP device", func() {
	c := newLocationCutover()
	upgrade, moved, reports := c.upgrade, c.moved, c.reports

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
			Expect(MustSucceed(c.svc.Servers.NewRetrieve().
				Where(server.MatchKeys(device.TypedKey(c.dev.Key))).
				Exists(ctx, db))).To(BeFalse())
			Expect(reports(ctx)).To(ContainSubstring("Deleted device"))
			Expect(reports(ctx)).To(ContainSubstring("starts with a zero"))
		},
		Entry("an octal last part", "192.168.1.010:8080/api"),
		Entry("a part with no octal reading", "192.168.1.08"),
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
})
