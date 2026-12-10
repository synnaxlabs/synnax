// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package bus serves the CAN bus routes that the C++ client calls over gRPC. It
// translates requests and responses between protobuf and API types.
package bus

import (
	"context"

	"github.com/synnaxlabs/freighter/grpc"
	"github.com/synnaxlabs/synnax/pkg/api"
	"github.com/synnaxlabs/synnax/pkg/api/can/bus"
	"github.com/synnaxlabs/synnax/pkg/api/can/bus/pb"
	buspb "github.com/synnaxlabs/synnax/pkg/service/can/bus/pb"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
)

type (
	createServer = grpc.UnaryServer[
		bus.CreateRequest,
		*CreateRequest,
		bus.CreateResponse,
		*CreateResponse,
	]
	retrieveServer = grpc.UnaryServer[
		bus.RetrieveRequest,
		*pb.RetrieveRequest,
		bus.RetrieveResponse,
		*pb.RetrieveResponse,
	]
)

type (
	createRequestTranslator  struct{}
	createResponseTranslator struct{}
)

var (
	_ grpc.BackwardTranslator[bus.CreateRequest, *CreateRequest]  = createRequestTranslator{}
	_ grpc.ForwardTranslator[bus.CreateResponse, *CreateResponse] = createResponseTranslator{}
)

func (createRequestTranslator) Backward(
	_ context.Context,
	req *CreateRequest,
) (bus.CreateRequest, error) {
	buses, err := buspb.BusesFromPB(req.Buses)
	if err != nil {
		return bus.CreateRequest{}, validate.PathedError(
			errors.Wrap(validate.ErrValidation, err.Error()),
			"buses",
		)
	}
	return bus.CreateRequest{Buses: buses}, nil
}

func (createResponseTranslator) Forward(
	_ context.Context,
	res bus.CreateResponse,
) (*CreateResponse, error) {
	buses, err := buspb.BusesToPB(res.Buses)
	if err != nil {
		return nil, err
	}
	return &CreateResponse{Buses: buses}, nil
}

// New binds the CAN bus routes that the C++ client calls to t and returns their
// gRPC transport.
func New(t *api.Transport, errs *errors.Codec) grpc.BindableTransport {
	create := &createServer{
		RequestTranslator:  createRequestTranslator{},
		ResponseTranslator: createResponseTranslator{},
		ServiceDesc:        &CANBusCreateService_ServiceDesc,
		Errors:             errs,
	}
	t.CANBusCreate = create
	retrieve := &retrieveServer{
		RequestTranslator: grpc.BackwardFunc[bus.RetrieveRequest, *pb.RetrieveRequest](
			pb.RetrieveRequestFromPB,
		),
		ResponseTranslator: grpc.ForwardFunc[bus.RetrieveResponse, *pb.RetrieveResponse](
			pb.RetrieveResponseToPB,
		),
		ServiceDesc: &CANBusRetrieveService_ServiceDesc,
		Errors:      errs,
	}
	t.CANBusRetrieve = retrieve
	return grpc.CompoundBindableTransport{create, retrieve}
}
