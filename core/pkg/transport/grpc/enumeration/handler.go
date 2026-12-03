// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package enumeration serves the enumeration retrieve route over gRPC. It translates
// requests and responses between protobuf and API types.
package enumeration

import (
	"context"

	"github.com/synnaxlabs/freighter/grpc"
	"github.com/synnaxlabs/synnax/pkg/api"
	"github.com/synnaxlabs/synnax/pkg/api/enumeration"
	"github.com/synnaxlabs/synnax/pkg/api/enumeration/pb"
	"github.com/synnaxlabs/x/errors"
)

type retrieveServer = grpc.UnaryServer[
	enumeration.RetrieveRequest,
	*pb.RetrieveRequest,
	enumeration.RetrieveResponse,
	*pb.RetrieveResponse,
]

type (
	retrieveRequestTranslator  struct{}
	retrieveResponseTranslator struct{}
)

var (
	_ grpc.BackwardTranslator[enumeration.RetrieveRequest, *pb.RetrieveRequest]  = retrieveRequestTranslator{}
	_ grpc.ForwardTranslator[enumeration.RetrieveResponse, *pb.RetrieveResponse] = retrieveResponseTranslator{}
)

func (retrieveRequestTranslator) Backward(
	_ context.Context,
	req *pb.RetrieveRequest,
) (enumeration.RetrieveRequest, error) {
	return pb.RetrieveRequestFromPB(req)
}

func (retrieveResponseTranslator) Forward(
	_ context.Context,
	res enumeration.RetrieveResponse,
) (*pb.RetrieveResponse, error) {
	return pb.RetrieveResponseToPB(res)
}

// New binds the enumeration retrieve route to t and returns its gRPC transport.
func New(t *api.Transport, errs *errors.Codec) grpc.BindableTransport {
	retrieve := &retrieveServer{
		RequestTranslator:  retrieveRequestTranslator{},
		ResponseTranslator: retrieveResponseTranslator{},
		ServiceDesc:        &EnumerationRetrieveService_ServiceDesc,
		Errors:             errs,
	}
	t.EnumerationRetrieve = retrieve
	return retrieve
}
