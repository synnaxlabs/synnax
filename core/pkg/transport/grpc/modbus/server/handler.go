// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package server serves the Modbus server routes that the C++ client calls over gRPC.
// It translates requests and responses between protobuf and API types.
package server

import (
	"context"

	"github.com/synnaxlabs/freighter/grpc"
	"github.com/synnaxlabs/synnax/pkg/api"
	"github.com/synnaxlabs/synnax/pkg/api/modbus/server"
	"github.com/synnaxlabs/synnax/pkg/api/modbus/server/pb"
	serverpb "github.com/synnaxlabs/synnax/pkg/service/modbus/server/pb"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
)

type (
	createServer = grpc.UnaryServer[
		server.CreateRequest,
		*CreateRequest,
		server.CreateResponse,
		*CreateResponse,
	]
	retrieveServer = grpc.UnaryServer[
		server.RetrieveRequest,
		*pb.RetrieveRequest,
		server.RetrieveResponse,
		*pb.RetrieveResponse,
	]
)

type (
	createRequestTranslator    struct{}
	createResponseTranslator   struct{}
	retrieveRequestTranslator  struct{}
	retrieveResponseTranslator struct{}
)

var (
	_ grpc.BackwardTranslator[server.CreateRequest, *CreateRequest]         = createRequestTranslator{}
	_ grpc.ForwardTranslator[server.CreateResponse, *CreateResponse]        = createResponseTranslator{}
	_ grpc.BackwardTranslator[server.RetrieveRequest, *pb.RetrieveRequest]  = retrieveRequestTranslator{}
	_ grpc.ForwardTranslator[server.RetrieveResponse, *pb.RetrieveResponse] = retrieveResponseTranslator{}
)

func (createRequestTranslator) Backward(
	_ context.Context,
	req *CreateRequest,
) (server.CreateRequest, error) {
	servers, err := serverpb.ServersFromPB(req.Servers)
	if err != nil {
		return server.CreateRequest{}, validate.PathedError(
			errors.Wrap(validate.ErrValidation, err.Error()),
			"servers",
		)
	}
	return server.CreateRequest{Servers: servers}, nil
}

func (createResponseTranslator) Forward(
	_ context.Context,
	res server.CreateResponse,
) (*CreateResponse, error) {
	servers, err := serverpb.ServersToPB(res.Servers)
	if err != nil {
		return nil, err
	}
	return &CreateResponse{Servers: servers}, nil
}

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

// New binds the Modbus server routes that the C++ client calls to t and returns their
// gRPC transport.
func New(t *api.Transport, errs *errors.Codec) grpc.BindableTransport {
	create := &createServer{
		RequestTranslator:  createRequestTranslator{},
		ResponseTranslator: createResponseTranslator{},
		ServiceDesc:        &ModbusServerCreateService_ServiceDesc,
		Errors:             errs,
	}
	t.ModbusServerCreate = create
	retrieve := &retrieveServer{
		RequestTranslator:  retrieveRequestTranslator{},
		ResponseTranslator: retrieveResponseTranslator{},
		ServiceDesc:        &ModbusServerRetrieveService_ServiceDesc,
		Errors:             errs,
	}
	t.ModbusServerRetrieve = retrieve
	return grpc.CompoundBindableTransport{create, retrieve}
}
