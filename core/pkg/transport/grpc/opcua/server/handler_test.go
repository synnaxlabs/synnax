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
	"github.com/synnaxlabs/synnax/pkg/api/opcua/server"
	"github.com/synnaxlabs/synnax/pkg/api/opcua/server/pb"
	svcserver "github.com/synnaxlabs/synnax/pkg/service/opcua/server"
	serverpb "github.com/synnaxlabs/synnax/pkg/service/opcua/server/pb"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	grpcserver "github.com/synnaxlabs/synnax/pkg/transport/grpc/opcua/server"
	"github.com/synnaxlabs/x/filter"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Create", func() {
	It(
		"Should decode the servers and encode the created servers",
		func(ctx SpecContext) {
			key := uuid.New()
			srv := svcserver.Server{
				Rack: rack.NewKey(1, 2),
				Name: "PLC",
				Connection: svcserver.Connection{
					Endpoint: "opc.tcp://plc:4840",
					Auth: svcserver.Auth{
						Variant: svcserver.AnonymousAuth{},
					},
					Security: svcserver.Security{
						Variant: svcserver.NoneSecurity{},
					},
					ClientTimeout:         5 * telem.Second,
					SecureChannelLifetime: 10 * telem.Minute,
					SessionTimeout:        20 * telem.Minute,
				},
				Reads:      []svcserver.Read{},
				Writes:     []svcserver.Write{},
				Unresolved: []svcserver.Unresolved{},
			}
			var received server.CreateRequest
			transport.OPCUAServerCreate.BindHandler(func(
				_ context.Context,
				req server.CreateRequest,
			) (server.CreateResponse, error) {
				received = req
				created := req.Servers[0]
				created.Key = key
				return server.CreateResponse{Servers: []svcserver.Server{created}}, nil
			})
			client := grpcserver.NewOPCUAServerCreateServiceClient(conn)
			res := MustSucceed(client.Exec(ctx, &grpcserver.CreateRequest{
				Servers: MustSucceed(serverpb.ServersToPB([]svcserver.Server{srv})),
			}))
			Expect(received.Servers).To(Equal([]svcserver.Server{srv}))
			Expect(res.Servers).To(HaveLen(1))
			Expect(res.Servers[0].Key).To(Equal(key.String()))
		},
	)

	It("Should refuse a server that does not decode", func(ctx SpecContext) {
		transport.OPCUAServerCreate.BindHandler(func(
			context.Context,
			server.CreateRequest,
		) (server.CreateResponse, error) {
			return server.CreateResponse{}, nil
		})
		client := grpcserver.NewOPCUAServerCreateServiceClient(conn)
		Expect(client.Exec(ctx, &grpcserver.CreateRequest{
			Servers: []*serverpb.Server{{Key: "bad"}},
		})).Error().To(MatchError(ContainSubstring(`"path":["servers"]`)))
	})
})

var _ = Describe("Retrieve", func() {
	It("Should decode the request and encode the servers", func(ctx SpecContext) {
		key := uuid.New()
		stored := svcserver.Server{
			Key:  key,
			Rack: rack.NewKey(1, 2),
			Name: "PLC",
			Connection: svcserver.Connection{
				Endpoint: "opc.tcp://plc:4840",
				Auth: svcserver.Auth{
					Variant: svcserver.AnonymousAuth{},
				},
				Security: svcserver.Security{
					Variant: svcserver.NoneSecurity{},
				},
				ClientTimeout:         5 * telem.Second,
				SecureChannelLifetime: 10 * telem.Minute,
				SessionTimeout:        20 * telem.Minute,
			},
			Reads:      []svcserver.Read{{Node: "i=2258", Index: 1, Channel: 2}},
			Writes:     []svcserver.Write{{Node: "i=2259", Channel: 3}},
			Unresolved: []svcserver.Unresolved{},
		}
		var received server.RetrieveRequest
		transport.OPCUAServerRetrieve.BindHandler(func(
			_ context.Context,
			req server.RetrieveRequest,
		) (server.RetrieveResponse, error) {
			received = req
			return server.RetrieveResponse{Servers: []svcserver.Server{stored}}, nil
		})
		where := svcserver.Where{Key: &filter.Set[svcserver.Key]{Eq: &key}}
		client := grpcserver.NewOPCUAServerRetrieveServiceClient(conn)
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

var _ = Describe("Dispatch", func() {
	It("Should decode the actions and encode the added actions", func(ctx SpecContext) {
		key := uuid.New()
		var received server.DispatchRequest
		transport.OPCUAServerDispatch.BindHandler(func(
			_ context.Context,
			req server.DispatchRequest,
		) (server.DispatchResponse, error) {
			received = req
			return server.DispatchResponse{Actions: req.Actions}, nil
		})
		client := grpcserver.NewOPCUAServerDispatchServiceClient(conn)
		res := MustSucceed(client.Exec(ctx, &grpcserver.DispatchRequest{
			Key:         key.String(),
			DispatchKey: "dk",
			Actions: [][]byte{
				[]byte(`{"type":"set","set":{"path":["name"],"value":"Renamed"}}`),
			},
		}))
		Expect(received.Key).To(Equal(key))
		Expect(received.DispatchKey).To(Equal("dk"))
		Expect(received.Actions).To(HaveLen(1))
		Expect(received.Actions[0].Set.Path).To(Equal([]string{"name"}))
		Expect(res.Actions).To(HaveLen(1))
		Expect(string(res.Actions[0])).To(ContainSubstring(`"Renamed"`))
	})

	bindNoop := func() {
		transport.OPCUAServerDispatch.BindHandler(func(
			context.Context,
			server.DispatchRequest,
		) (server.DispatchResponse, error) {
			return server.DispatchResponse{}, nil
		})
	}

	It("Should refuse a key that is not a UUID", func(ctx SpecContext) {
		bindNoop()
		client := grpcserver.NewOPCUAServerDispatchServiceClient(conn)
		Expect(client.Exec(ctx, &grpcserver.DispatchRequest{Key: "bad"})).
			Error().To(MatchError(ContainSubstring(`"path":["key"]`)))
	})

	It("Should refuse an action that does not decode", func(ctx SpecContext) {
		bindNoop()
		client := grpcserver.NewOPCUAServerDispatchServiceClient(conn)
		Expect(client.Exec(ctx, &grpcserver.DispatchRequest{
			Key:     uuid.New().String(),
			Actions: [][]byte{[]byte("{")},
		})).Error().To(MatchError(ContainSubstring(`"path":["actions","0"]`)))
	})
})

var _ = Describe("Delete", func() {
	It("Should decode the keys of the servers to delete", func(ctx SpecContext) {
		key := uuid.New()
		var received server.DeleteRequest
		transport.OPCUAServerDelete.BindHandler(func(
			_ context.Context,
			req server.DeleteRequest,
		) (struct{}, error) {
			received = req
			return struct{}{}, nil
		})
		MustSucceed(grpcserver.NewOPCUAServerDeleteServiceClient(conn).Exec(
			ctx,
			&grpcserver.DeleteRequest{Keys: []string{key.String()}},
		))
		Expect(received.Keys).To(Equal([]svcserver.Key{key}))
	})

	It("Should refuse a key that is not a UUID", func(ctx SpecContext) {
		transport.OPCUAServerDelete.BindHandler(func(
			context.Context,
			server.DeleteRequest,
		) (struct{}, error) {
			return struct{}{}, nil
		})
		Expect(grpcserver.NewOPCUAServerDeleteServiceClient(conn).Exec(
			ctx,
			&grpcserver.DeleteRequest{Keys: []string{uuid.New().String(), "bad"}},
		)).Error().To(MatchError(ContainSubstring(`"path":["keys","1"]`)))
	})
})
