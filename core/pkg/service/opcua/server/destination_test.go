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
	certtestutil "github.com/synnaxlabs/synnax/pkg/service/certificate/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/opcua/server"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	secrettestutil "github.com/synnaxlabs/synnax/pkg/service/secret/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Destination", func() {
	var (
		db    *gorp.DB
		svc   *server.Service
		certs *certificate.Service
		r     server.Server
	)
	BeforeEach(func(ctx SpecContext) {
		env := racktestutil.OpenServices(ctx)
		db = env.DB
		secrets := secrettestutil.OpenService(ctx, db)
		certs = MustOpen(certificate.OpenService(ctx, certificate.ServiceConfig{
			DB:      db,
			Secret:  secrets,
			Status:  env.Status,
			Rack:    env.Rack.EmbeddedKey,
			HostKey: 1,
		}))
		svc = MustOpen(server.OpenService(ctx, server.ServiceConfig{
			DB:          db,
			Status:      env.Status,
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
		r.Connection.Endpoint = "opc.tcp://plc:4840"
		r.Connection.Auth = server.Auth{Variant: server.UsernameAuth{
			Username: "op", Password: &key,
		}}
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
		Entry("the endpoint",
			[]string{"connection", "endpoint"}, "opc.tcp://other:4840"),
		Entry("the login",
			[]string{"connection", "auth"}, map[string]any{"type": "anonymous"}),
	)

	DescribeTable("Should not redirect the secrets with a change to",
		func(ctx SpecContext, path []string, value any) {
			Expect(redirected(ctx, path, value)).To(BeEmpty())
		},
		Entry("the name",
			[]string{"name"}, "Renamed"),
		Entry("the handle",
			[]string{"handle"}, "renamed"),
		Entry("the client timeout",
			[]string{"connection", "client_timeout"}, 6*telem.Second),
		Entry("the session timeout",
			[]string{"connection", "session_timeout"}, 30*telem.Minute),
		Entry("the channel lifetime",
			[]string{"connection", "secure_channel_lifetime"}, 20*telem.Minute),
		Entry("the read timeout",
			[]string{"connection", "read_node_timeout"}, 30*telem.Second),
	)

	Describe("Trust", func() {
		var pinned certificate.Key
		BeforeEach(func(ctx SpecContext) {
			certPEM, _ := certtestutil.NewPair()
			c := certificate.Certificate{Variant: certificate.StoredCertificate{
				Base: certificate.Base{Name: "PLC"}, Pem: certPEM,
			}}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return certs.NewWriter(tx).Create(ctx, &c, nil)
			})).To(Succeed())
			pinned = c.Base().Key
			var ch server.SecuredChannel
			ch.SetDefaults()
			ch.Policy = server.SecurityPolicyBasic256Sha256
			ch.ServerTrust = server.Trust{Variant: server.PinnedTrust{
				Certificate: pinned, Unconfirmed: true,
			}}
			r.Key, r.Handle, r.Name = uuid.New(), "", "Secured"
			r.Connection.Security = server.Security{
				Variant: server.SignAndEncryptSecurity{SecuredChannel: ch},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Create(ctx, &r)
			})).To(Succeed())
		})
		apply := func(ctx SpecContext, a server.Action) []resource.ID {
			GinkgoHelper()
			return secrettestutil.Redirected(
				ctx,
				db,
				svc.Destination(),
				server.ResourceID(r.Key),
				func(tx gorp.Tx) error { return svc.NewWriter(tx).Apply(ctx, r.Key, a) },
			)
		}

		It("Should not redirect the secrets when a person confirms the pin", func(
			ctx SpecContext,
		) {
			Expect(apply(ctx, server.NewPinAction(server.PinPayload{
				Endpoint:    r.Connection.Endpoint,
				Policy:      server.SecurityPolicyBasic256Sha256,
				Certificate: pinned,
			}))).To(BeEmpty())
		})

		It("Should redirect the secrets when a person disables validation", func(
			ctx SpecContext,
		) {
			Expect(apply(ctx, server.NewDisableValidationAction(
				server.DisableValidationPayload{},
			))).To(ConsistOf(server.ResourceID(r.Key)))
		})

		It("Should redirect the secrets when a person resets the trust", func(
			ctx SpecContext,
		) {
			Expect(apply(ctx, server.NewResetTrustAction(
				server.ResetTrustPayload{},
			))).To(ConsistOf(server.ResourceID(r.Key)))
		})
	})
})
