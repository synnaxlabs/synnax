// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package server serves the OPC UA server routes that the C++ client calls over gRPC.
// It translates requests and responses between protobuf and API types.
package server

import (
	"context"

	"github.com/synnaxlabs/freighter/grpc"
	"github.com/synnaxlabs/synnax/pkg/api"
	"github.com/synnaxlabs/synnax/pkg/api/opcua/server"
	"github.com/synnaxlabs/synnax/pkg/api/opcua/server/pb"
	"github.com/synnaxlabs/x/errors"
)

type retrieveServer = grpc.UnaryServer[
	server.RetrieveRequest,
	*pb.RetrieveRequest,
	server.RetrieveResponse,
	*pb.RetrieveResponse,
]

type (
	retrieveRequestTranslator  struct{}
	retrieveResponseTranslator struct{}
)

var (
	_ grpc.BackwardTranslator[server.RetrieveRequest, *pb.RetrieveRequest]  = retrieveRequestTranslator{}
	_ grpc.ForwardTranslator[server.RetrieveResponse, *pb.RetrieveResponse] = retrieveResponseTranslator{}
)

func (retrieveRequestTranslator) Backward(
	_ context.Context,
	req *pb.RetrieveRequest,
) (server.RetrieveRequest, error) {
	return pb.RetrieveRequestFromPB(req)
}

func (retrieveResponseTranslator) Forward(
	_ context.Context,
	res server.RetrieveResponse,
) (*pb.RetrieveResponse, error) {
	return pb.RetrieveResponseToPB(res)
}

// New binds the OPC UA server routes that the C++ client calls to t and returns their
// gRPC transport.
func New(t *api.Transport, errs *errors.Codec) grpc.BindableTransport {
	retrieve := &retrieveServer{
		RequestTranslator:  retrieveRequestTranslator{},
		ResponseTranslator: retrieveResponseTranslator{},
		ServiceDesc:        &OPCUAServerRetrieveService_ServiceDesc,
		Errors:             errs,
	}
	t.OPCUAServerRetrieve = retrieve
	return retrieve
}
