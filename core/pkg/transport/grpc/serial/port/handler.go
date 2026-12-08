// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package port serves the serial port routes that the C++ client calls over gRPC. It
// translates requests and responses between protobuf and API types.
package port

import (
	"context"

	"github.com/synnaxlabs/freighter/grpc"
	"github.com/synnaxlabs/synnax/pkg/api"
	"github.com/synnaxlabs/synnax/pkg/api/serial/port"
	"github.com/synnaxlabs/synnax/pkg/api/serial/port/pb"
	portpb "github.com/synnaxlabs/synnax/pkg/service/serial/port/pb"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
)

type (
	createServer = grpc.UnaryServer[
		port.CreateRequest,
		*CreateRequest,
		port.CreateResponse,
		*CreateResponse,
	]
	retrieveServer = grpc.UnaryServer[
		port.RetrieveRequest,
		*pb.RetrieveRequest,
		port.RetrieveResponse,
		*pb.RetrieveResponse,
	]
)

type (
	createRequestTranslator  struct{}
	createResponseTranslator struct{}
)

var (
	_ grpc.BackwardTranslator[port.CreateRequest, *CreateRequest]  = createRequestTranslator{}
	_ grpc.ForwardTranslator[port.CreateResponse, *CreateResponse] = createResponseTranslator{}
)

func (createRequestTranslator) Backward(
	_ context.Context,
	req *CreateRequest,
) (port.CreateRequest, error) {
	ports, err := portpb.PortsFromPB(req.Ports)
	if err != nil {
		return port.CreateRequest{}, validate.PathedError(
			errors.Wrap(validate.ErrValidation, err.Error()),
			"ports",
		)
	}
	return port.CreateRequest{Ports: ports}, nil
}

func (createResponseTranslator) Forward(
	_ context.Context,
	res port.CreateResponse,
) (*CreateResponse, error) {
	ports, err := portpb.PortsToPB(res.Ports)
	if err != nil {
		return nil, err
	}
	return &CreateResponse{Ports: ports}, nil
}

// New binds the serial port routes that the C++ client calls to t and returns their
// gRPC transport.
func New(t *api.Transport, errs *errors.Codec) grpc.BindableTransport {
	create := &createServer{
		RequestTranslator:  createRequestTranslator{},
		ResponseTranslator: createResponseTranslator{},
		ServiceDesc:        &SerialPortCreateService_ServiceDesc,
		Errors:             errs,
	}
	t.SerialPortCreate = create
	retrieve := &retrieveServer{
		RequestTranslator: grpc.BackwardFunc[port.RetrieveRequest, *pb.RetrieveRequest](
			pb.RetrieveRequestFromPB,
		),
		ResponseTranslator: grpc.ForwardFunc[port.RetrieveResponse, *pb.RetrieveResponse](
			pb.RetrieveResponseToPB,
		),
		ServiceDesc: &SerialPortRetrieveService_ServiceDesc,
		Errors:      errs,
	}
	t.SerialPortRetrieve = retrieve
	return grpc.CompoundBindableTransport{create, retrieve}
}
