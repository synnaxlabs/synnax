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
	"google.golang.org/protobuf/types/known/emptypb"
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
	deleteServer = grpc.UnaryServer[
		server.DeleteRequest,
		*DeleteRequest,
		struct{},
		*emptypb.Empty,
	]
)

type (
	createRequestTranslator    struct{}
	createResponseTranslator   struct{}
	dispatchRequestTranslator  struct{}
	dispatchResponseTranslator struct{}
	deleteRequestTranslator    struct{}
)

var (
	_ grpc.BackwardTranslator[server.CreateRequest, *CreateRequest]      = createRequestTranslator{}
	_ grpc.ForwardTranslator[server.CreateResponse, *CreateResponse]     = createResponseTranslator{}
	_ grpc.BackwardTranslator[server.DispatchRequest, *DispatchRequest]  = dispatchRequestTranslator{}
	_ grpc.ForwardTranslator[server.DispatchResponse, *DispatchResponse] = dispatchResponseTranslator{}
	_ grpc.BackwardTranslator[server.DeleteRequest, *DeleteRequest]      = deleteRequestTranslator{}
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

func (deleteRequestTranslator) Backward(
	_ context.Context,
	req *DeleteRequest,
) (server.DeleteRequest, error) {
	keys := make([]svcserver.Key, len(req.Keys))
	for i, k := range req.Keys {
		key, err := uuid.Parse(k)
		if err != nil {
			return server.DeleteRequest{}, validate.PathedError(
				errors.Wrap(validate.ErrValidation, err.Error()),
				"keys",
				strconv.Itoa(i),
			)
		}
		keys[i] = key
	}
	return server.DeleteRequest{Keys: keys}, nil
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
		RequestTranslator: grpc.BackwardFunc[server.RetrieveRequest, *pb.RetrieveRequest](
			pb.RetrieveRequestFromPB,
		),
		ResponseTranslator: grpc.ForwardFunc[server.RetrieveResponse, *pb.RetrieveResponse](
			pb.RetrieveResponseToPB,
		),
		ServiceDesc: &OPCUAServerRetrieveService_ServiceDesc,
		Errors:      errs,
	}
	t.OPCUAServerRetrieve = retrieve
	dispatch := &dispatchServer{
		RequestTranslator:  dispatchRequestTranslator{},
		ResponseTranslator: dispatchResponseTranslator{},
		ServiceDesc:        &OPCUAServerDispatchService_ServiceDesc,
		Errors:             errs,
	}
	t.OPCUAServerDispatch = dispatch
	del := &deleteServer{
		RequestTranslator:  deleteRequestTranslator{},
		ResponseTranslator: grpc.EmptyTranslator{},
		ServiceDesc:        &OPCUAServerDeleteService_ServiceDesc,
		Errors:             errs,
	}
	t.OPCUAServerDelete = del
	return grpc.CompoundBindableTransport{create, retrieve, dispatch, del}
}
