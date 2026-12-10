// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package socket serves the UDP socket routes that the C++ client calls over gRPC. It
// translates requests and responses between protobuf and API types.
package socket

import (
	"context"

	"github.com/synnaxlabs/freighter/grpc"
	"github.com/synnaxlabs/synnax/pkg/api"
	"github.com/synnaxlabs/synnax/pkg/api/udp/socket"
	"github.com/synnaxlabs/synnax/pkg/api/udp/socket/pb"
	socketpb "github.com/synnaxlabs/synnax/pkg/service/udp/socket/pb"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
)

type (
	createServer = grpc.UnaryServer[
		socket.CreateRequest,
		*CreateRequest,
		socket.CreateResponse,
		*CreateResponse,
	]
	retrieveServer = grpc.UnaryServer[
		socket.RetrieveRequest,
		*pb.RetrieveRequest,
		socket.RetrieveResponse,
		*pb.RetrieveResponse,
	]
)

type (
	createRequestTranslator  struct{}
	createResponseTranslator struct{}
)

var (
	_ grpc.BackwardTranslator[socket.CreateRequest, *CreateRequest]  = createRequestTranslator{}
	_ grpc.ForwardTranslator[socket.CreateResponse, *CreateResponse] = createResponseTranslator{}
)

func (createRequestTranslator) Backward(
	_ context.Context,
	req *CreateRequest,
) (socket.CreateRequest, error) {
	sockets, err := socketpb.SocketsFromPB(req.Sockets)
	if err != nil {
		return socket.CreateRequest{}, validate.PathedError(
			errors.Wrap(validate.ErrValidation, err.Error()),
			"sockets",
		)
	}
	return socket.CreateRequest{Sockets: sockets}, nil
}

func (createResponseTranslator) Forward(
	_ context.Context,
	res socket.CreateResponse,
) (*CreateResponse, error) {
	sockets, err := socketpb.SocketsToPB(res.Sockets)
	if err != nil {
		return nil, err
	}
	return &CreateResponse{Sockets: sockets}, nil
}

// New binds the UDP socket routes that the C++ client calls to t and returns their gRPC
// transport.
func New(t *api.Transport, errs *errors.Codec) grpc.BindableTransport {
	create := &createServer{
		RequestTranslator:  createRequestTranslator{},
		ResponseTranslator: createResponseTranslator{},
		ServiceDesc:        &UDPSocketCreateService_ServiceDesc,
		Errors:             errs,
	}
	t.UDPSocketCreate = create
	retrieve := &retrieveServer{
		RequestTranslator: grpc.BackwardFunc[socket.RetrieveRequest, *pb.RetrieveRequest](
			pb.RetrieveRequestFromPB,
		),
		ResponseTranslator: grpc.ForwardFunc[socket.RetrieveResponse, *pb.RetrieveResponse](
			pb.RetrieveResponseToPB,
		),
		ServiceDesc: &UDPSocketRetrieveService_ServiceDesc,
		Errors:      errs,
	}
	t.UDPSocketRetrieve = retrieve
	return grpc.CompoundBindableTransport{create, retrieve}
}
