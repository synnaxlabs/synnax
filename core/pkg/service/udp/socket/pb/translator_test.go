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
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/udp/socket"
	"github.com/synnaxlabs/synnax/pkg/service/udp/socket/pb"
	"github.com/synnaxlabs/x/filter"
	"github.com/synnaxlabs/x/net"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Translator", func() {
	DescribeTable("Should round trip a socket", func(s socket.Socket) {
		s.Key = uuid.New()
		s.Rack = rack.NewKey(1, 2)
		s.Name = "Telemetry"
		encoded := MustSucceed(pb.SocketToPB(s))
		Expect(pb.SocketFromPB(encoded)).To(Equal(s))
	},
		Entry("with a local host, a local port, and a remote", socket.Socket{
			Local:  net.BindAddress{Host: new("127.0.0.1"), Port: new(uint16(5020))},
			Remote: &net.Endpoint{Host: "10.0.0.5", Port: 6000},
		}),
		Entry("that binds every interface and only receives", socket.Socket{
			Local: net.BindAddress{Port: new(uint16(5020))},
		}),
	)

	It("Should round trip a where", func() {
		key := uuid.New()
		where := socket.Where{
			Key:  &filter.Set[socket.Key]{Eq: &key},
			Rack: &filter.Set[rack.Key]{In: []rack.Key{rack.NewKey(1, 2)}},
		}
		encoded := MustSucceed(pb.WhereToPB(where))
		Expect(pb.WhereFromPB(encoded)).To(Equal(where))
	})

	It("Should refuse a socket with a key that is not a UUID", func() {
		Expect(pb.SocketFromPB(&pb.Socket{Key: "bad"})).Error().
			To(MatchError(ContainSubstring("invalid uuid")))
	})
})
