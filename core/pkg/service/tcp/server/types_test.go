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
	"github.com/synnaxlabs/synnax/pkg/service/bus"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/tcp/server"
	"github.com/synnaxlabs/x/net"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Server", func() {
	valid := server.Server{
		Key:     uuid.New(),
		Rack:    1,
		Name:    "Telemetry feed",
		Address: net.Endpoint{Host: "10.0.0.5", Port: 5020},
		Reads: map[string]bus.ReadChannels{
			"a#m": {Index: 1, Channels: map[string]channel.Key{"/x": 2}},
		},
		Writes: map[string]channel.Key{"t#f": 3},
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
			s.Address.Host = "tcp://10.0.0.5"
		}), "Host must be a hostname or an IP address"),
		Entry("with port zero", with(func(s *server.Server) {
			s.Address.Port = 0
		}), "port"),
	)
})
