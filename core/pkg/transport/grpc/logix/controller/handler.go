// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package controller serves the Logix controller routes that the C++ client calls over
// gRPC.
// It translates requests and responses between protobuf and API types.
package controller

import (
	"context"

	"github.com/synnaxlabs/freighter/grpc"
	"github.com/synnaxlabs/synnax/pkg/api"
	"github.com/synnaxlabs/synnax/pkg/api/logix/controller"
	"github.com/synnaxlabs/synnax/pkg/api/logix/controller/pb"
	controllerpb "github.com/synnaxlabs/synnax/pkg/service/logix/controller/pb"
	"github.com/synnaxlabs/synnax/pkg/transport/grpc/common"
	"github.com/synnaxlabs/x/errors"
)

type (
	createServer = grpc.UnaryServer[
		controller.CreateRequest,
		*CreateRequest,
		controller.CreateResponse,
		*CreateResponse,
	]
	retrieveServer = grpc.UnaryServer[
		controller.RetrieveRequest,
		*pb.RetrieveRequest,
		controller.RetrieveResponse,
		*pb.RetrieveResponse,
	]
)

type (
	createRequestTranslator  struct{}
	createResponseTranslator struct{}
)

var (
	_ grpc.BackwardTranslator[controller.CreateRequest, *CreateRequest]  = createRequestTranslator{}
	_ grpc.ForwardTranslator[controller.CreateResponse, *CreateResponse] = createResponseTranslator{}
)

func (createRequestTranslator) Backward(
	_ context.Context,
	req *CreateRequest,
) (controller.CreateRequest, error) {
	controllers, err := controllerpb.ControllersFromPB(req.Controllers)
	if err != nil {
		return controller.CreateRequest{}, common.Invalid(err, "controllers")
	}
	return controller.CreateRequest{Controllers: controllers}, nil
}

func (createResponseTranslator) Forward(
	_ context.Context,
	res controller.CreateResponse,
) (*CreateResponse, error) {
	controllers, err := controllerpb.ControllersToPB(res.Controllers)
	if err != nil {
		return nil, err
	}
	return &CreateResponse{Controllers: controllers}, nil
}

// New binds the Logix controller routes that the C++ client calls to t and returns
// their
// gRPC transport.
func New(t *api.Transport, errs *errors.Codec) grpc.BindableTransport {
	create := &createServer{
		RequestTranslator:  createRequestTranslator{},
		ResponseTranslator: createResponseTranslator{},
		ServiceDesc:        &LogixControllerCreateService_ServiceDesc,
		Errors:             errs,
	}
	t.LogixControllerCreate = create
	retrieve := &retrieveServer{
		RequestTranslator: grpc.BackwardFunc[controller.RetrieveRequest, *pb.RetrieveRequest](
			pb.RetrieveRequestFromPB,
		),
		ResponseTranslator: grpc.ForwardFunc[controller.RetrieveResponse, *pb.RetrieveResponse](
			pb.RetrieveResponseToPB,
		),
		ServiceDesc: &LogixControllerRetrieveService_ServiceDesc,
		Errors:      errs,
	}
	t.LogixControllerRetrieve = retrieve
	return grpc.CompoundBindableTransport{create, retrieve}
}
