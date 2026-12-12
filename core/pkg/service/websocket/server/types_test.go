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
	"encoding/json/v2"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/http/auth"
	"github.com/synnaxlabs/synnax/pkg/service/tls"
	"github.com/synnaxlabs/synnax/pkg/service/websocket/server"
	"github.com/synnaxlabs/x/http"
	"github.com/synnaxlabs/x/net"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Server", func() {
	valid := server.Server{
		Key:  uuid.New(),
		Rack: 1,
		Name: "Telemetry feed",
		Transport: tls.Transport{Variant: tls.TLSTransport{TLS: tls.TLS{
			ServerTrust: tls.ServerTrust{Variant: tls.SystemRootsServerTrust{}},
		}}},
		Address:        net.Address{Host: "feed.example.com"},
		Path:           "/stream",
		Query:          []http.QueryParam{{Parameter: "topic", Value: "temps"}},
		Auth:           auth.Auth{Variant: auth.BearerAuth{Token: uuid.New()}},
		Headers:        []http.Header{{Name: "Sec-WebSocket-Protocol", Value: "v1"}},
		MaxMessageSize: 16777216,
		Reads: map[string]server.ReadChannels{
			"a#m": {Index: 1, Channels: map[string]channel.Key{"/x": 2}},
		},
		Writes: map[string]server.WriteChannel{"t#f": {Channel: 3}},
	}
	with := func(change func(*server.Server)) server.Server {
		s := valid
		change(&s)
		return s
	}

	It("Should keep the server through JSON", func() {
		var got server.Server
		Expect(json.Unmarshal(MustSucceed(json.Marshal(valid)), &got)).To(Succeed())
		Expect(got).To(Equal(valid))
	})

	It("Should accept a valid server", func() {
		Expect(valid.Validate()).To(Succeed())
	})

	It("Should apply the defaults of each omitted field", func() {
		var got server.Server
		Expect(json.Unmarshal([]byte(`{
			"key": "22222222-2222-4222-8222-222222222222",
			"rack": 1,
			"name": "Feed",
			"address": {"host": "feed.example.com"}
		}`), &got)).To(Succeed())
		Expect(got.Transport.Variant).To(Equal(tls.TLSTransport{TLS: tls.TLS{
			ServerTrust: tls.ServerTrust{Variant: tls.SystemRootsServerTrust{}},
		}}))
		Expect(got.Auth).To(Equal(auth.Auth{Variant: auth.NoneAuth{}}))
		Expect(got.MaxMessageSize).To(BeEquivalentTo(16777216))
		Expect(got.Path).To(BeEmpty())
		Expect(got.Validate()).To(Succeed())
	})

	DescribeTable("Should reject an invalid server",
		func(s server.Server, field string) {
			Expect(s.Validate()).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(field)),
			))
		},
		Entry("with no rack", with(func(s *server.Server) { s.Rack = 0 }), "rack"),
		Entry("with no name", with(func(s *server.Server) { s.Name = "" }), "name"),
		Entry("with a blank name", with(func(s *server.Server) {
			s.Name = "  "
		}), "Name must contain a character that is not a space"),
		Entry("with no host", with(func(s *server.Server) {
			s.Address.Host = ""
		}), "host"),
		Entry("with a scheme in the host", with(func(s *server.Server) {
			s.Address.Host = "wss://feed.example.com"
		}), "Host must be a hostname or an IP address"),
		Entry("with port zero", with(func(s *server.Server) {
			s.Address.Port = new(uint16(0))
		}), "port"),
		Entry("with a path that holds a fragment", with(func(s *server.Server) {
			s.Path = "/stream#top"
		}), "path"),
		Entry("with a path that holds whitespace", with(func(s *server.Server) {
			s.Path = "/a b"
		}), "path"),
		Entry("with a query parameter that has no name", with(func(s *server.Server) {
			s.Query = []http.QueryParam{{Value: "1"}}
		}), "query"),
		Entry("with a header that has no name", with(func(s *server.Server) {
			s.Headers = []http.Header{{Value: "1"}}
		}), "headers"),
		Entry("with no login", with(func(s *server.Server) {
			s.Auth = auth.Auth{}
		}), "auth"),
		Entry("with a message size of zero", with(func(s *server.Server) {
			s.MaxMessageSize = 0
		}), "max_message_size"),
		Entry("with a message size over 256 MiB", with(func(s *server.Server) {
			s.MaxMessageSize = 268435457
		}), "max_message_size"),
	)
})
