// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package socket_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/api/udp/socket"
	"github.com/synnaxlabs/synnax/pkg/api/udp/socket/pb"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	svcsocket "github.com/synnaxlabs/synnax/pkg/service/udp/socket"
	socketpb "github.com/synnaxlabs/synnax/pkg/service/udp/socket/pb"
	grpcsocket "github.com/synnaxlabs/synnax/pkg/transport/grpc/udp/socket"
	"github.com/synnaxlabs/x/filter"
	"github.com/synnaxlabs/x/net"
	. "github.com/synnaxlabs/x/testutil"
)

func newSocket() svcsocket.Socket {
	return svcsocket.Socket{
		Rack:   rack.NewKey(1, 2),
		Name:   "Telemetry",
		Local:  net.BindAddress{Host: new("127.0.0.1"), Port: new(uint16(5020))},
		Remote: &net.Endpoint{Host: "10.0.0.5", Port: 6000},
	}
}

var _ = Describe("Create", func() {
	It(
		"Should decode the sockets and encode the created sockets",
		func(ctx SpecContext) {
			key := uuid.New()
			s := newSocket()
			var received socket.CreateRequest
			transport.UDPSocketCreate.BindHandler(func(
				_ context.Context,
				req socket.CreateRequest,
			) (socket.CreateResponse, error) {
				received = req
				created := req.Sockets[0]
				created.Key = key
				return socket.CreateResponse{Sockets: []svcsocket.Socket{created}}, nil
			})
			client := grpcsocket.NewUDPSocketCreateServiceClient(conn)
			res := MustSucceed(client.Exec(ctx, &grpcsocket.CreateRequest{
				Sockets: MustSucceed(socketpb.SocketsToPB([]svcsocket.Socket{s})),
			}))
			Expect(received.Sockets).To(Equal([]svcsocket.Socket{s}))
			Expect(res.Sockets).To(HaveLen(1))
			Expect(res.Sockets[0].Key).To(Equal(key.String()))
		},
	)

	It("Should refuse a socket that does not decode", func(ctx SpecContext) {
		transport.UDPSocketCreate.BindHandler(func(
			context.Context,
			socket.CreateRequest,
		) (socket.CreateResponse, error) {
			return socket.CreateResponse{}, nil
		})
		client := grpcsocket.NewUDPSocketCreateServiceClient(conn)
		Expect(client.Exec(ctx, &grpcsocket.CreateRequest{
			Sockets: []*socketpb.Socket{{Key: "bad"}},
		})).Error().To(MatchError(ContainSubstring(`"path":["sockets"]`)))
	})
})

var _ = Describe("Retrieve", func() {
	It("Should decode the request and encode the sockets", func(ctx SpecContext) {
		stored := newSocket()
		stored.Key = uuid.New()
		var received socket.RetrieveRequest
		transport.UDPSocketRetrieve.BindHandler(func(
			_ context.Context,
			req socket.RetrieveRequest,
		) (socket.RetrieveResponse, error) {
			received = req
			return socket.RetrieveResponse{Sockets: []svcsocket.Socket{stored}}, nil
		})
		where := svcsocket.Where{Key: &filter.Set[svcsocket.Key]{Eq: &stored.Key}}
		client := grpcsocket.NewUDPSocketRetrieveServiceClient(conn)
		res := MustSucceed(client.Exec(ctx, &pb.RetrieveRequest{
			Where:         MustSucceed(socketpb.WhereToPB(where)),
			IncludeStatus: true,
		}))
		Expect(received.Where).To(Equal(&where))
		Expect(received.IncludeStatus).To(BeTrue())
		Expect(res.Sockets).To(HaveLen(1))
		Expect(socketpb.SocketFromPB(res.Sockets[0])).To(Equal(stored))
	})
})
