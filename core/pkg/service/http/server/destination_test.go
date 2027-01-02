// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package server_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	"github.com/synnaxlabs/synnax/pkg/service/http/auth"
	"github.com/synnaxlabs/synnax/pkg/service/http/server"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	secrettestutil "github.com/synnaxlabs/synnax/pkg/service/secret/testutil"
	"github.com/synnaxlabs/x/net"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Destination", func() {
	var (
		db  *gorp.DB
		svc *server.Service
		r   server.Server
	)
	BeforeEach(func(ctx SpecContext) {
		env := racktestutil.OpenServices(ctx)
		db = env.DB
		secrets := secrettestutil.OpenService(ctx, db)
		certs := MustOpen(certificate.OpenService(ctx, certificate.ServiceConfig{
			DB:      db,
			Secret:  secrets,
			Status:  env.Status,
			Rack:    env.Rack.EmbeddedKey,
			HostKey: 1,
		}))
		svc = MustOpen(server.OpenService(ctx, server.ServiceConfig{
			DB:          db,
			Status:      env.Status,
			Secret:      secrets,
			Certificate: certs,
		}))
		s := secret.Secret{Variant: secret.StoredSecret{
			Base: secret.Base{Name: "Password"},
		}}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return secrets.NewWriter(tx).Create(ctx, &s, []byte("value"))
		})).To(Succeed())
		key := s.Base().Key
		r = server.Server{}
		r.SetDefaults()
		r.Key, r.Rack, r.Name = uuid.New(), env.Rack.EmbeddedKey, "Plant"
		r.Address = net.Address{Host: "http.example.com"}
		r.Auth = auth.Auth{Variant: auth.BearerAuth{Token: key}}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &r)
		})).To(Succeed())
	})
	redirected := func(ctx SpecContext, path []string, value any) []resource.ID {
		GinkgoHelper()
		return secrettestutil.Redirected(
			ctx, db, svc.Destination(), server.ResourceID(r.Key),
			func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Apply(ctx, r.Key, server.NewSetAction(
					server.SetPayload{Path: path, Value: value},
				))
			},
		)
	}

	DescribeTable("Should redirect the secrets with a change to",
		func(ctx SpecContext, path []string, value any) {
			Expect(redirected(ctx, path, value)).
				To(ConsistOf(server.ResourceID(r.Key)))
		},
		Entry("the address",
			[]string{"address"}, map[string]any{"host": "other.example.com"}),
		Entry("the base path",
			[]string{"base_path"}, "/v2"),
		Entry("the transport",
			[]string{"transport"}, map[string]any{"type": "plaintext"}),
		Entry("the certificate checks",
			[]string{"transport"}, map[string]any{
				"type":         "tls",
				"server_trust": map[string]any{"type": "validation_disabled"},
			}),
		Entry("the login",
			[]string{"auth"}, map[string]any{"type": "none"}),
	)

	DescribeTable("Should not redirect the secrets with a change to",
		func(ctx SpecContext, path []string, value any) {
			Expect(redirected(ctx, path, value)).To(BeEmpty())
		},
		Entry("the name",
			[]string{"name"}, "Renamed"),
		Entry("the handle",
			[]string{"handle"}, "renamed"),
		Entry("the timeout",
			[]string{"timeout"}, 2*telem.Second),
		Entry("the connect timeout",
			[]string{"connect_timeout"}, 2*telem.Second),
		Entry("the request limit",
			[]string{"max_concurrent_requests"}, 2),
		Entry("the health check",
			[]string{"health_check", "path"}, "/health"),
	)
})
