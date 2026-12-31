// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package pb_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/http/auth"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/tls"
	"github.com/synnaxlabs/synnax/pkg/service/websocket/server"
	"github.com/synnaxlabs/synnax/pkg/service/websocket/server/pb"
	"github.com/synnaxlabs/x/filter"
	"github.com/synnaxlabs/x/http"
	"github.com/synnaxlabs/x/net"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Translator", func() {
	It("Should round trip a server", func() {
		s := server.Server{
			Key:  uuid.New(),
			Rack: rack.NewKey(1, 2),
			Name: "Feed",
			Transport: tls.Transport{Variant: tls.TLSTransport{TLS: tls.TLS{
				ServerTrust: tls.ServerTrust{
					Variant: tls.CertificateAuthorityServerTrust{
						Certificate: uuid.New(),
					},
				},
				ClientCertificate: new(uuid.New()),
			}}},
			Address: net.Address{Host: "feed.local", Port: new(uint16(8080))},
			Path:    "/stream",
			Query:   []http.QueryParam{{Parameter: "topic", Value: "temps"}},
			Auth:    auth.Auth{Variant: auth.BearerAuth{Token: uuid.New()}},
			Headers: []http.Header{
				{Name: "Sec-WebSocket-Protocol", Value: "v1"},
			},
			MaxMessageSize: 4096,
		}
		encoded := MustSucceed(pb.ServerToPB(s))
		Expect(pb.ServerFromPB(encoded)).To(Equal(s))
	})

	DescribeTable(
		"Should round trip each login",
		func(login auth.AuthVariant) {
			s := server.Server{
				Key:            uuid.New(),
				Rack:           rack.NewKey(1, 2),
				Name:           "Feed",
				Transport:      tls.Transport{Variant: tls.PlaintextTransport{}},
				Address:        net.Address{Host: "feed.local"},
				Query:          []http.QueryParam{},
				Auth:           auth.Auth{Variant: login},
				Headers:        []http.Header{},
				MaxMessageSize: 1,
			}
			encoded := MustSucceed(pb.ServerToPB(s))
			Expect(pb.ServerFromPB(encoded)).To(Equal(s))
		},
		Entry("none", auth.NoneAuth{}),
		Entry("basic", auth.BasicAuth{Username: "admin", Password: new(uuid.New())}),
		Entry(
			"API key header",
			auth.APIKeyHeaderAuth{Key: uuid.New(), Header: "X-Key"},
		),
		Entry(
			"API key query parameter",
			auth.APIKeyQueryParamAuth{Key: uuid.New(), Parameter: "key"},
		),
	)

	It("Should round trip a server with its status", func() {
		key := uuid.New()
		r := rack.NewKey(1, 2)
		s := server.Server{
			Key:            key,
			Rack:           r,
			Name:           "Feed",
			Transport:      tls.Transport{Variant: tls.PlaintextTransport{}},
			Address:        net.Address{Host: "feed.local"},
			Query:          []http.QueryParam{},
			Auth:           auth.Auth{Variant: auth.NoneAuth{}},
			Headers:        []http.Header{},
			MaxMessageSize: 16777216,
			Status: &server.Status{
				Key:     "status",
				Variant: status.VariantSuccess,
				Message: "Connected",
				Details: server.StatusDetails{Rack: r, Server: key, Connected: true},
				Labels:  []label.Key{uuid.New()},
			},
		}
		encoded := MustSucceed(pb.ServerToPB(s))
		Expect(pb.ServerFromPB(encoded)).To(Equal(s))
	})

	It("Should round trip a filter tree", func() {
		key := uuid.New()
		r := rack.NewKey(1, 2)
		w := server.Where{
			Or: []server.Where{
				{
					And: []server.Where{
						{Name: &filter.String{Eq: new("Feed")}},
						{Rack: &filter.Set[rack.Key]{Eq: &r}},
					},
				},
				{Not: &server.Where{Key: &filter.Set[server.Key]{Eq: &key}}},
			},
		}
		encoded := MustSucceed(pb.WhereToPB(w))
		Expect(pb.WhereFromPB(encoded)).To(Equal(w))
	})
})
