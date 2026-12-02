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
	"strconv"
	"uuid"

	"github.com/synnaxlabs/freighter/grpc"
	"github.com/synnaxlabs/synnax/pkg/api"
	"github.com/synnaxlabs/synnax/pkg/api/opcua/server"
	"github.com/synnaxlabs/synnax/pkg/api/opcua/server/pb"
	svcserver "github.com/synnaxlabs/synnax/pkg/service/opcua/server"
	serverpb "github.com/synnaxlabs/synnax/pkg/service/opcua/server/pb"
	"github.com/synnaxlabs/x/encoding/json"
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
	dispatchServer = grpc.UnaryServer[
		server.DispatchRequest,
		*DispatchRequest,
		server.DispatchResponse,
		*DispatchResponse,
	]
)

type (
	createRequestTranslator    struct{}
	createResponseTranslator   struct{}
	retrieveRequestTranslator  struct{}
	retrieveResponseTranslator struct{}
	dispatchRequestTranslator  struct{}
	dispatchResponseTranslator struct{}
)

var (
	_ grpc.BackwardTranslator[server.CreateRequest, *CreateRequest]         = createRequestTranslator{}
	_ grpc.ForwardTranslator[server.CreateResponse, *CreateResponse]        = createResponseTranslator{}
	_ grpc.BackwardTranslator[server.RetrieveRequest, *pb.RetrieveRequest]  = retrieveRequestTranslator{}
	_ grpc.ForwardTranslator[server.RetrieveResponse, *pb.RetrieveResponse] = retrieveResponseTranslator{}
	_ grpc.BackwardTranslator[server.DispatchRequest, *DispatchRequest]     = dispatchRequestTranslator{}
	_ grpc.ForwardTranslator[server.DispatchResponse, *DispatchResponse]    = dispatchResponseTranslator{}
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

func (dispatchRequestTranslator) Backward(
	_ context.Context,
	req *DispatchRequest,
) (server.DispatchRequest, error) {
	key, err := uuid.Parse(req.Key)
	if err != nil {
		return server.DispatchRequest{}, validate.PathedError(
			errors.Wrap(validate.ErrValidation, err.Error()),
			"key",
		)
	}
	acts := make([]svcserver.Action, len(req.Actions))
	for i, b := range req.Actions {
		if err := json.Codec.Decode(b, &acts[i]); err != nil {
			return server.DispatchRequest{}, validate.PathedError(
				errors.Wrap(validate.ErrValidation, err.Error()),
				"actions",
				strconv.Itoa(i),
			)
		}
	}
	return server.DispatchRequest{
		Key:         key,
		DispatchKey: req.DispatchKey,
		Actions:     acts,
	}, nil
}

func (dispatchResponseTranslator) Forward(
	_ context.Context,
	res server.DispatchResponse,
) (*DispatchResponse, error) {
	acts := make([][]byte, len(res.Actions))
	for i, a := range res.Actions {
		b, err := json.Codec.Encode(a)
		if err != nil {
			return nil, err
		}
		acts[i] = b
	}
	return &DispatchResponse{Actions: acts}, nil
}

// New binds the OPC UA server routes that the C++ client calls to t and returns their
// gRPC transport.
func New(t *api.Transport, errs *errors.Codec) grpc.BindableTransport {
	create := &createServer{
		RequestTranslator:  createRequestTranslator{},
		ResponseTranslator: createResponseTranslator{},
		ServiceDesc:        &OPCUAServerCreateService_ServiceDesc,
		Errors:             errs,
	}
	t.OPCUAServerCreate = create
	retrieve := &retrieveServer{
		RequestTranslator:  retrieveRequestTranslator{},
		ResponseTranslator: retrieveResponseTranslator{},
		ServiceDesc:        &OPCUAServerRetrieveService_ServiceDesc,
		Errors:             errs,
	}
	t.OPCUAServerRetrieve = retrieve
	dispatch := &dispatchServer{
		RequestTranslator:  dispatchRequestTranslator{},
		ResponseTranslator: dispatchResponseTranslator{},
		ServiceDesc:        &OPCUAServerDispatchService_ServiceDesc,
		Errors:             errs,
	}
	t.OPCUAServerDispatch = dispatch
	return grpc.CompoundBindableTransport{create, retrieve, dispatch}
}
