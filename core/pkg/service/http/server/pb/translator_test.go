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
	"github.com/synnaxlabs/x/http"
	"github.com/synnaxlabs/x/net"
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
})
