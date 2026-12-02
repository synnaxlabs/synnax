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
	"github.com/synnaxlabs/synnax/pkg/service/http/server"
	"github.com/synnaxlabs/synnax/pkg/service/http/server/pb"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/tls"
	tlspb "github.com/synnaxlabs/synnax/pkg/service/tls/pb"
	"github.com/synnaxlabs/x/http"
	"github.com/synnaxlabs/x/net"
	netpb "github.com/synnaxlabs/x/net/pb"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Translator", func() {
	It("Should round trip a server with its unions and bindings", func() {
		port := uint16(8443)
		ca := uuid.New()
		s := server.Server{
			Key:  uuid.New(),
			Rack: rack.NewKey(1, 2),
			Name: "API",
			Transport: tls.Transport{Variant: tls.TLSTransport{TLS: tls.TLS{
				ServerTrust: tls.ServerTrust{
					Variant: tls.CertificateAuthorityServerTrust{Certificate: ca},
				},
			}}},
			Address:               net.Address{Host: "api.local", Port: &port},
			BasePath:              "/v1",
			Timeout:               telem.Second,
			MaxConcurrentRequests: 6,
			Auth: server.Auth{
				Variant: server.BearerAuth{Token: uuid.New()},
			},
			HealthCheck: server.HealthCheck{
				Method:      http.MethodGet,
				Path:        "/health",
				Headers:     []http.Header{{Name: "Accept", Value: "text/plain"}},
				QueryParams: []http.QueryParam{},
			},
			Reads: []server.Read{{
				Key: "2",
				Request: server.ReadRequest{
					Method: http.MethodGet,
					Path:   "/temp",
					Query:  []http.QueryParam{{Parameter: "unit", Value: "C"}},
				},
				Pointer: "/value",
				Index:   1,
				Channel: 2,
			}},
			Writes: []server.Write{{
				Key: "3",
				Request: server.Request{
					Method: http.MethodPost,
					Path:   "/setpoint",
					Query:  []http.QueryParam{},
				},
				Channel: 3,
			}},
		}
		encoded := MustSucceed(pb.ServerToPB(s))
		Expect(pb.ServerFromPB(encoded)).To(Equal(s))
	})

	DescribeTable("Should round trip each auth variant",
		func(auth server.Auth) {
			translated := MustSucceed(pb.AuthToPB(auth))
			Expect(pb.AuthFromPB(translated)).To(Equal(auth))
		},
		Entry("none", server.Auth{Variant: server.NoneAuth{}}),
		Entry("basic", server.Auth{Variant: server.BasicAuth{
			Username: "operator",
			Password: uuid.New(),
		}}),
		Entry("API key header", server.Auth{Variant: server.APIKeyHeaderAuth{
			Key:    uuid.New(),
			Header: "X-API-Key",
		}}),
		Entry("API key query parameter", server.Auth{
			Variant: server.APIKeyQueryParamAuth{Key: uuid.New(), Parameter: "key"},
		}),
	)

	DescribeTable("Should round trip each response variant with its pointer",
		func(res server.Response) {
			translated := MustSucceed(pb.ResponseToPB(res))
			Expect(pb.ResponseFromPB(translated)).To(Equal(res))
		},
		Entry("number", server.Response{Variant: server.NumberResponse{
			BaseResponse:  server.BaseResponse{Pointer: "/temp"},
			ExpectedValue: 21.5,
		}}),
		Entry("string", server.Response{Variant: server.StringResponse{
			BaseResponse:  server.BaseResponse{Pointer: "/state"},
			ExpectedValue: "ok",
		}}),
	)

	DescribeTable("Should round trip each transport",
		func(t tls.Transport) {
			translated := MustSucceed(tlspb.TransportToPB(t))
			Expect(tlspb.TransportFromPB(translated)).To(Equal(t))
		},
		Entry("plaintext", tls.Transport{Variant: tls.PlaintextTransport{}}),
		Entry("TLS without validation", tls.Transport{Variant: tls.TLSTransport{
			TLS: tls.TLS{ServerTrust: tls.ServerTrust{
				Variant: tls.ValidationDisabledServerTrust{},
			}},
		}}),
	)

	It("Should refuse a port that does not fit in 16 bits", func() {
		port := uint32(70000)
		Expect(netpb.AddressFromPB(&netpb.Address{Host: "api", Port: &port})).Error().
			To(MatchError(ContainSubstring("70000 is out of range")))
	})
})
