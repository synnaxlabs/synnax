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
