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
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/api/tcp/server"
	"github.com/synnaxlabs/synnax/pkg/api/tcp/server/pb"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	svcserver "github.com/synnaxlabs/synnax/pkg/service/tcp/server"
	serverpb "github.com/synnaxlabs/synnax/pkg/service/tcp/server/pb"
	grpcserver "github.com/synnaxlabs/synnax/pkg/transport/grpc/tcp/server"
	"github.com/synnaxlabs/x/filter"
	"github.com/synnaxlabs/x/net"
	. "github.com/synnaxlabs/x/testutil"
)

func newServer() svcserver.Server {
	return svcserver.Server{
		Rack:    rack.NewKey(1, 2),
		Name:    "Scale",
		Address: net.Endpoint{Host: "scale.local", Port: 4001},
	}
}

var _ = Describe("Create", func() {
	It(
		"Should decode the servers and encode the created servers",
		func(ctx SpecContext) {
			key := uuid.New()
			srv := newServer()
			var received server.CreateRequest
			transport.TCPServerCreate.BindHandler(func(
				_ context.Context,
				req server.CreateRequest,
			) (server.CreateResponse, error) {
				received = req
				created := req.Servers[0]
				created.Key = key
				return server.CreateResponse{Servers: []svcserver.Server{created}}, nil
			})
			client := grpcserver.NewTCPServerCreateServiceClient(conn)
			res := MustSucceed(client.Exec(ctx, &grpcserver.CreateRequest{
				Servers: MustSucceed(serverpb.ServersToPB([]svcserver.Server{srv})),
			}))
			Expect(received.Servers).To(Equal([]svcserver.Server{srv}))
			Expect(res.Servers).To(HaveLen(1))
			Expect(res.Servers[0].Key).To(Equal(key.String()))
		},
	)

	It("Should refuse a server that does not decode", func(ctx SpecContext) {
		transport.TCPServerCreate.BindHandler(func(
			context.Context,
			server.CreateRequest,
		) (server.CreateResponse, error) {
			return server.CreateResponse{}, nil
		})
		client := grpcserver.NewTCPServerCreateServiceClient(conn)
		Expect(client.Exec(ctx, &grpcserver.CreateRequest{
			Servers: []*serverpb.Server{{Key: "bad"}},
		})).Error().To(MatchError(ContainSubstring(`"path":["servers"]`)))
	})
})

var _ = Describe("Retrieve", func() {
	It("Should decode the request and encode the servers", func(ctx SpecContext) {
		stored := newServer()
		stored.Key = uuid.New()
		var received server.RetrieveRequest
		transport.TCPServerRetrieve.BindHandler(func(
			_ context.Context,
			req server.RetrieveRequest,
		) (server.RetrieveResponse, error) {
			received = req
			return server.RetrieveResponse{Servers: []svcserver.Server{stored}}, nil
		})
		where := svcserver.Where{Key: &filter.Set[svcserver.Key]{Eq: &stored.Key}}
		client := grpcserver.NewTCPServerRetrieveServiceClient(conn)
		res := MustSucceed(client.Exec(ctx, &pb.RetrieveRequest{
			Where:         MustSucceed(serverpb.WhereToPB(where)),
			IncludeStatus: true,
		}))
		Expect(received.Where).To(Equal(&where))
		Expect(received.IncludeStatus).To(BeTrue())
		Expect(res.Servers).To(HaveLen(1))
		Expect(serverpb.ServerFromPB(res.Servers[0])).To(Equal(stored))
	})
})
