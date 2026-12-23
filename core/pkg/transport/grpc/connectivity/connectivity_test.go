// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package connectivity_test

import (
	"context"
	"slices"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	apiconnectivity "github.com/synnaxlabs/synnax/pkg/api/connectivity"
	"github.com/synnaxlabs/synnax/pkg/transport/grpc/connectivity"
	. "github.com/synnaxlabs/x/testutil"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/dynamicpb"
	"google.golang.org/protobuf/types/known/emptypb"
)

// oldCheckResponse returns an empty CheckResponse of the schema from before the
// Core listed its replayable routes.
func oldCheckResponse() *dynamicpb.Message {
	GinkgoHelper()
	file := protodesc.ToFileDescriptorProto(
		connectivity.File_core_pkg_transport_grpc_connectivity_connectivity_proto,
	)
	file.MessageType = slices.DeleteFunc(
		file.MessageType,
		func(m *descriptorpb.DescriptorProto) bool { return m.GetName() == "Route" },
	)
	for _, m := range file.MessageType {
		if m.GetName() == "CheckResponse" {
			m.Field = slices.DeleteFunc(
				m.Field,
				func(f *descriptorpb.FieldDescriptorProto) bool {
					return f.GetName() == "replayable_routes" ||
						f.GetName() == "replayable_hash"
				},
			)
		}
	}
	old := MustSucceed(protodesc.NewFile(file, protoregistry.GlobalFiles))
	return dynamicpb.NewMessage(old.Messages().ByName("CheckResponse"))
}

var _ = Describe("CheckResponse", func() {
	It("Should parse in a client that predates the replayable routes", func() {
		data := MustSucceed(proto.Marshal(&connectivity.CheckResponse{
			ClusterKey:     "cluster",
			NodeVersion:    "0.60.0",
			NodeTime:       7,
			ReplayableHash: "0123456789abcdef",
			ReplayableRoutes: []*connectivity.Route{
				{Path: "/label/create", Keyed: true},
				{Path: "/label/retrieve"},
			},
		}))
		res := oldCheckResponse()
		Expect(proto.Unmarshal(data, res)).To(Succeed())
		fields := res.Descriptor().Fields()
		Expect(fields.ByName("replayable_routes")).To(BeNil())
		Expect(fields.ByName("replayable_hash")).To(BeNil())
		Expect(res.Get(fields.ByName("cluster_key")).String()).To(Equal("cluster"))
		Expect(res.Get(fields.ByName("node_version")).String()).To(Equal("0.60.0"))
		Expect(res.Get(fields.ByName("node_time")).Int()).To(Equal(int64(7)))
	})

	It("Should read the request of a client that sends no hash", func() {
		data := MustSucceed(proto.Marshal(&emptypb.Empty{}))
		var req connectivity.CheckRequest
		Expect(proto.Unmarshal(data, &req)).To(Succeed())
		Expect(req.GetReplayableHash()).To(BeEmpty())
	})

	It("Should send a request that a Core before the hash can read", func() {
		data := MustSucceed(proto.Marshal(&connectivity.CheckRequest{
			ReplayableHash: "0123456789abcdef",
		}))
		Expect(proto.Unmarshal(data, &emptypb.Empty{})).To(Succeed())
	})

	Describe("Exec", func() {
		var (
			client   connectivity.ConnectivityServiceClient
			received apiconnectivity.CheckRequest
			res      apiconnectivity.CheckResponse
		)
		BeforeEach(func() {
			client = connectivity.NewConnectivityServiceClient(conn)
			transport.ConnectivityCheck.BindHandler(func(
				_ context.Context,
				req apiconnectivity.CheckRequest,
			) (apiconnectivity.CheckResponse, error) {
				received = req
				return res, nil
			})
		})

		It("Should decode the hash and encode the routes and hash", func(
			ctx SpecContext,
		) {
			res = apiconnectivity.CheckResponse{
				ClusterKey:  "cluster",
				NodeVersion: "0.60.0",
				NodeTime:    7,
				ReplayableRoutes: []bind.Route{
					{Path: "/label/create", Keyed: true},
					{Path: "/label/retrieve"},
				},
				ReplayableHash: "0123456789abcdef",
			}
			out := MustSucceed(client.Exec(ctx, &connectivity.CheckRequest{
				ReplayableHash: "fedcba9876543210",
			}))
			Expect(received.ReplayableHash).To(Equal("fedcba9876543210"))
			Expect(out.GetClusterKey()).To(Equal("cluster"))
			Expect(out.GetNodeVersion()).To(Equal("0.60.0"))
			Expect(out.GetNodeTime()).To(Equal(int64(7)))
			Expect(out.GetReplayableHash()).To(Equal("0123456789abcdef"))
			routes := out.GetReplayableRoutes()
			Expect(routes).To(HaveLen(2))
			Expect(routes[0].GetPath()).To(Equal("/label/create"))
			Expect(routes[0].GetKeyed()).To(BeTrue())
			Expect(routes[1].GetPath()).To(Equal("/label/retrieve"))
			Expect(routes[1].GetKeyed()).To(BeFalse())
		})

		It("Should encode no routes on a hit", func(ctx SpecContext) {
			res = apiconnectivity.CheckResponse{ReplayableHash: "0123456789abcdef"}
			out := MustSucceed(client.Exec(ctx, &connectivity.CheckRequest{
				ReplayableHash: "0123456789abcdef",
			}))
			Expect(out.GetReplayableRoutes()).To(BeEmpty())
			Expect(out.GetReplayableHash()).To(Equal("0123456789abcdef"))
		})
	})
})
