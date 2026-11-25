// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package arc serves the Arc API routes over gRPC. It translates requests and responses
// between protobuf and API types.
package arc

import (
	"context"

	"github.com/synnaxlabs/freighter/grpc"
	"github.com/synnaxlabs/synnax/pkg/api"
	"github.com/synnaxlabs/synnax/pkg/api/arc"
	"github.com/synnaxlabs/synnax/pkg/api/arc/pb"
	arcpb "github.com/synnaxlabs/synnax/pkg/service/arc/pb"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/x/errors"
	xpb "github.com/synnaxlabs/x/pb"
)

type (
	createRequestTranslator        struct{}
	createResponseTranslator       struct{}
	retrieveRequestTranslator      struct{}
	retrieveResponseTranslator     struct{}
	calculationsRequestTranslator  struct{}
	calculationsResponseTranslator struct{}
	calculationsServer             = grpc.UnaryServer[
		arc.CalculationsRequest,
		*CalculationsRequest,
		arc.CalculationsResponse,
		*CalculationsResponse,
	]
	createServer = grpc.UnaryServer[
		arc.CreateRequest,
		*CreateRequest,
		arc.CreateResponse,
		*CreateResponse,
	]
	retrieveServer = grpc.UnaryServer[
		arc.RetrieveRequest,
		*RetrieveRequest,
		arc.RetrieveResponse,
		*pb.RetrieveResponse,
	]
)

var (
	_ grpc.Translator[arc.CreateRequest, *CreateRequest] = (*createRequestTranslator)(
		nil,
	)
	_ grpc.Translator[arc.CreateResponse, *CreateResponse] = (*createResponseTranslator)(
		nil,
	)
	_ grpc.Translator[arc.RetrieveRequest, *RetrieveRequest] = (*retrieveRequestTranslator)(
		nil,
	)
	_ grpc.Translator[arc.RetrieveResponse, *pb.RetrieveResponse] = (*retrieveResponseTranslator)(
		nil,
	)
	_ grpc.Translator[arc.CalculationsRequest, *CalculationsRequest] = (*calculationsRequestTranslator)(
		nil,
	)
	_ grpc.Translator[arc.CalculationsResponse, *CalculationsResponse] = (*calculationsResponseTranslator)(
		nil,
	)
)

func (createRequestTranslator) Forward(
	_ context.Context,
	msg arc.CreateRequest,
) (*CreateRequest, error) {
	arcs, err := arcpb.ArcsToPB(msg.Arcs)
	if err != nil {
		return nil, err
	}
	return &CreateRequest{Arcs: arcs}, nil
}

func (createRequestTranslator) Backward(
	_ context.Context,
	msg *CreateRequest,
) (arc.CreateRequest, error) {
	arcs, err := arcpb.ArcsFromPB(msg.Arcs)
	if err != nil {
		return arc.CreateRequest{}, err
	}
	return arc.CreateRequest{Arcs: arcs}, nil
}

func (createResponseTranslator) Forward(
	_ context.Context,
	msg arc.CreateResponse,
) (*CreateResponse, error) {
	pbArcs, err := arcpb.ArcsToPB(msg.Arcs)
	if err != nil {
		return nil, err
	}
	return &CreateResponse{Arcs: pbArcs}, nil
}

func (createResponseTranslator) Backward(
	_ context.Context,
	msg *CreateResponse,
) (arc.CreateResponse, error) {
	arcs, err := arcpb.ArcsFromPB(msg.Arcs)
	if err != nil {
		return arc.CreateResponse{}, err
	}
	return arc.CreateResponse{Arcs: arcs}, nil
}

func (retrieveRequestTranslator) Forward(
	_ context.Context,
	r arc.RetrieveRequest,
) (*RetrieveRequest, error) {
	req, err := pb.RetrieveRequestToPB(r)
	if err != nil {
		return nil, err
	}
	return &RetrieveRequest{Request: req}, nil
}

func (retrieveRequestTranslator) Backward(
	_ context.Context,
	r *RetrieveRequest,
) (arc.RetrieveRequest, error) {
	// A client older than the Core sends the reserved fields, which would otherwise
	// select every Arc module.
	if err := xpb.RejectUnknown(r); err != nil {
		return arc.RetrieveRequest{}, err
	}
	return pb.RetrieveRequestFromPB(r.Request)
}

func (retrieveResponseTranslator) Forward(
	_ context.Context,
	res arc.RetrieveResponse,
) (*pb.RetrieveResponse, error) {
	return pb.RetrieveResponseToPB(res)
}

func (retrieveResponseTranslator) Backward(
	_ context.Context,
	res *pb.RetrieveResponse,
) (arc.RetrieveResponse, error) {
	return pb.RetrieveResponseFromPB(res)
}

func (calculationsRequestTranslator) Forward(
	_ context.Context,
	msg arc.CalculationsRequest,
) (*CalculationsRequest, error) {
	return &CalculationsRequest{Channels: msg.Channels.Uint32()}, nil
}

func (calculationsRequestTranslator) Backward(
	_ context.Context,
	msg *CalculationsRequest,
) (arc.CalculationsRequest, error) {
	return arc.CalculationsRequest{
		Channels: channel.KeysFromUint32(msg.Channels),
	}, nil
}

func (calculationsResponseTranslator) Forward(
	_ context.Context,
	msg arc.CalculationsResponse,
) (*CalculationsResponse, error) {
	calculations, err := arcpb.CalculationsToPB(msg.Calculations)
	if err != nil {
		return nil, err
	}
	return &CalculationsResponse{
		Calculations: calculations,
		Channels:     msg.Channels.Uint32(),
		Omitted:      msg.Omitted.Uint32(),
	}, nil
}

func (calculationsResponseTranslator) Backward(
	_ context.Context,
	msg *CalculationsResponse,
) (arc.CalculationsResponse, error) {
	calculations, err := arcpb.CalculationsFromPB(msg.Calculations)
	if err != nil {
		return arc.CalculationsResponse{}, err
	}
	return arc.CalculationsResponse{
		Calculations: calculations,
		Channels:     channel.KeysFromUint32(msg.Channels),
		Omitted:      channel.KeysFromUint32(msg.Omitted),
	}, nil
}

func New(t *api.Transport, errs *errors.Codec) grpc.BindableTransport {
	c := &createServer{
		RequestTranslator:  createRequestTranslator{},
		ResponseTranslator: createResponseTranslator{},
		ServiceDesc:        &ArcCreateService_ServiceDesc,
		Errors:             errs,
	}
	r := &retrieveServer{
		RequestTranslator:  retrieveRequestTranslator{},
		ResponseTranslator: retrieveResponseTranslator{},
		ServiceDesc:        &ArcRetrieveService_ServiceDesc,
		Errors:             errs,
	}
	calc := &calculationsServer{
		RequestTranslator:  calculationsRequestTranslator{},
		ResponseTranslator: calculationsResponseTranslator{},
		ServiceDesc:        &ArcCalculationsService_ServiceDesc,
		Errors:             errs,
	}
	t.ArcCreate = c
	t.ArcRetrieve = r
	t.ArcCalculations = calc
	return grpc.CompoundBindableTransport{c, r, calc}
}
