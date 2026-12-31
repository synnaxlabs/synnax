// Copyright 2026 Synnax Labs, Inc.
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
	"github.com/synnaxlabs/synnax/pkg/service/http/auth"
	"github.com/synnaxlabs/synnax/pkg/service/http/server"
	"github.com/synnaxlabs/synnax/pkg/service/tls"
	"github.com/synnaxlabs/x/net"
	"github.com/synnaxlabs/x/patch"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Actions", func() {
	var base server.Server
	BeforeEach(func() {
		base = server.Server{
			Key:  uuid.New(),
			Rack: 1,
			Name: "Weather API",
			Transport: tls.Transport{Variant: tls.TLSTransport{TLS: tls.TLS{
				ServerTrust: tls.ServerTrust{Variant: tls.SystemRootsServerTrust{}},
			}}},
			Address:               net.Address{Host: "api.example.com"},
			Timeout:               telem.Second,
			ConnectTimeout:        5 * telem.Second,
			MaxConcurrentRequests: 6,
			Auth:                  auth.Auth{Variant: auth.NoneAuth{}},
		}
	})
	set := func(path []string, value any) server.Action {
		return server.NewSetAction(server.SetPayload{Path: path, Value: value})
	}

	It("Should reject a create", func() {
		Expect(server.Reduce(
			base,
			server.NewCreateAction(server.CreatePayload{Server: base}),
		)).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(
				ContainSubstring("only the Core dispatches an HTTP server create"),
			),
		))
	})

	It("Should set the host and keep the other fields", func() {
		res := MustSucceed(
			server.Reduce(base, set([]string{"address", "host"}, "b.example.com")),
		)
		Expect(res.Address.Host).To(Equal("b.example.com"))
		Expect(res.Name).To(Equal(base.Name))
		Expect(res.Transport).To(Equal(base.Transport))
	})

	It("Should set the port and then remove it", func() {
		res := MustSucceed(server.Reduce(base, set([]string{"address", "port"}, 8443)))
		Expect(res.Address.Port).To(HaveValue(BeEquivalentTo(8443)))
		res = MustSucceed(server.Reduce(res, server.NewRemoveAction(
			server.RemovePayload{Path: []string{"address"}, Key: "port"},
		)))
		Expect(res.Address.Port).To(BeNil())
	})

	It("Should change the auth by its type", func() {
		token := uuid.New()
		res := MustSucceed(server.Reduce(base, set(
			[]string{"auth"},
			map[string]any{"type": "bearer", "token": token.String()},
		)))
		Expect(res.Auth.Variant).To(Equal(auth.BearerAuth{Token: token}))
	})

	It("Should ignore a set guarded for another transport", func() {
		res := MustSucceed(server.Reduce(base, server.NewSetAction(server.SetPayload{
			Path:  []string{"transport", "client_certificate"},
			Value: uuid.New().String(),
			Guards: []patch.Guard{
				{Path: []string{"transport", "type"}, Value: "plaintext"},
			},
		})))
		Expect(res).To(Equal(base))
	})

	It("Should set a certificate authority and a client certificate", func() {
		ca, cert := uuid.New(), uuid.New()
		res := MustSucceed(server.Reduce(base, set(
			[]string{"transport", "server_trust"},
			map[string]any{"type": "certificate_authority", "certificate": ca.String()},
		)))
		res = MustSucceed(server.Reduce(
			res,
			set([]string{"transport", "client_certificate"}, cert.String()),
		))
		Expect(res.Transport.Variant).To(Equal(tls.TLSTransport{
			ServerTrust: tls.ServerTrust{
				Variant: tls.CertificateAuthorityServerTrust{Certificate: ca},
			},
			ClientCertificate: new(cert),
		}))
	})

	It("Should reject a remove of the required name", func() {
		Expect(server.Reduce(base, server.NewRemoveAction(
			server.RemovePayload{Path: []string{}, Key: "name"},
		))).Error().To(MatchError(validate.ErrValidation))
	})

	It("Should reject a path past the rack", func() {
		Expect(server.Reduce(base, set([]string{"rack", "key"}, 2))).Error().
			To(MatchError(validate.ErrValidation))
	})

	DescribeTable("Should reject a path that names no editable field",
		func(path []string) {
			Expect(server.Reduce(base, set(path, "x"))).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("the path names no editable field")),
			))
		},
		Entry("the key", []string{"key"}),
		Entry("the status", []string{"status"}),
	)
})
