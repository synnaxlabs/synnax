// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package kv

import (
	"context"
	"uuid"

	"github.com/synnaxlabs/freighter/grpc"
	"github.com/synnaxlabs/synnax/pkg/api"
	"github.com/synnaxlabs/synnax/pkg/api/ranger/kv"
	"github.com/synnaxlabs/synnax/pkg/service/ranger/kv/pb"
	"github.com/synnaxlabs/x/errors"
	"google.golang.org/protobuf/types/known/emptypb"
)

type (
	retrieveServer = grpc.UnaryServer[
		kv.RetrieveRequest,
		*RetrieveRequest,
		kv.RetrieveResponse,
		*RetrieveResponse,
	]
	createServer = grpc.UnaryServer[
		kv.CreateRequest,
		*CreateRequest,
		kv.CreateResponse,
		*CreateResponse,
	]
	deleteServer = grpc.UnaryServer[
		kv.DeleteRequest,
		*DeleteRequest,
		struct{},
		*emptypb.Empty,
	]
)

type (
	retrieveRequestTranslator  struct{}
	retrieveResponseTranslator struct{}
	createRequestTranslator    struct{}
	createResponseTranslator   struct{}
	deleteRequestTranslator    struct{}
)

var (
	_ grpc.Translator[kv.RetrieveRequest, *RetrieveRequest] = retrieveRequestTranslator{}
	_ grpc.Translator[
		kv.RetrieveResponse,
		*RetrieveResponse,
	] = retrieveResponseTranslator{}
	_ grpc.Translator[kv.CreateRequest, *CreateRequest]   = createRequestTranslator{}
	_ grpc.Translator[kv.CreateResponse, *CreateResponse] = createResponseTranslator{}
	_ grpc.Translator[kv.DeleteRequest, *DeleteRequest]   = deleteRequestTranslator{}
)

func (retrieveRequestTranslator) Forward(
	_ context.Context,
	r kv.RetrieveRequest,
) (*RetrieveRequest, error) {
	return &RetrieveRequest{Range: r.Range.String(), Keys: r.Keys}, nil
}

func (retrieveRequestTranslator) Backward(
	_ context.Context,
	r *RetrieveRequest,
) (kv.RetrieveRequest, error) {
	key, err := uuid.Parse(r.Range)
	if err != nil {
		return kv.RetrieveRequest{}, err
	}
	return kv.RetrieveRequest{Range: key, Keys: r.Keys}, nil
}

func (retrieveResponseTranslator) Forward(
	_ context.Context,
	r kv.RetrieveResponse,
) (*RetrieveResponse, error) {
	pairs, err := pb.PairsToPB(r.Pairs)
	if err != nil {
		return nil, err
	}
	return &RetrieveResponse{Pairs: pairs}, nil
}

func (retrieveResponseTranslator) Backward(
	_ context.Context,
	r *RetrieveResponse,
) (kv.RetrieveResponse, error) {
	pairs, err := pb.PairsFromPB(r.Pairs)
	if err != nil {
		return kv.RetrieveResponse{}, err
	}
	return kv.RetrieveResponse{Pairs: pairs}, nil
}

func (createRequestTranslator) Forward(
	_ context.Context,
	r kv.CreateRequest,
) (*CreateRequest, error) {
	pairs, err := pb.PairsToPB(r.Pairs)
	if err != nil {
		return nil, err
	}
	return &CreateRequest{Pairs: pairs, DispatchKey: r.DispatchKey}, nil
}

func (createRequestTranslator) Backward(
	_ context.Context,
	r *CreateRequest,
) (kv.CreateRequest, error) {
	pairs, err := pb.PairsFromPB(r.Pairs)
	if err != nil {
		return kv.CreateRequest{}, err
	}
	return kv.CreateRequest{Pairs: pairs, DispatchKey: r.DispatchKey}, nil
}

func (createResponseTranslator) Forward(
	_ context.Context,
	r kv.CreateResponse,
) (*CreateResponse, error) {
	pairs, err := pb.PairsToPB(r.Pairs)
	if err != nil {
		return nil, err
	}
	return &CreateResponse{Pairs: pairs}, nil
}

func (createResponseTranslator) Backward(
	_ context.Context,
	r *CreateResponse,
) (kv.CreateResponse, error) {
	pairs, err := pb.PairsFromPB(r.Pairs)
	if err != nil {
		return kv.CreateResponse{}, err
	}
	return kv.CreateResponse{Pairs: pairs}, nil
}

func (deleteRequestTranslator) Forward(
	_ context.Context,
	r kv.DeleteRequest,
) (*DeleteRequest, error) {
	return &DeleteRequest{Range: r.Range.String(), Keys: r.Keys}, nil
}

func (deleteRequestTranslator) Backward(
	_ context.Context,
	r *DeleteRequest,
) (kv.DeleteRequest, error) {
	key, err := uuid.Parse(r.Range)
	if err != nil {
		return kv.DeleteRequest{}, err
	}
	return kv.DeleteRequest{Range: key, Keys: r.Keys}, nil
}

func New(t *api.Transport, errs *errors.Codec) grpc.BindableTransport {
	retrieve := &retrieveServer{
		RequestTranslator:  retrieveRequestTranslator{},
		ResponseTranslator: retrieveResponseTranslator{},
		ServiceDesc:        &KVRetrieveService_ServiceDesc,
		Errors:             errs,
	}
	t.KVRetrieve = retrieve
	create := &createServer{
		RequestTranslator:  createRequestTranslator{},
		ResponseTranslator: createResponseTranslator{},
		ServiceDesc:        &KVCreateService_ServiceDesc,
		Errors:             errs,
	}
	t.KVCreate = create
	del := &deleteServer{
		RequestTranslator:  deleteRequestTranslator{},
		ResponseTranslator: grpc.EmptyTranslator{},
		ServiceDesc:        &KVDeleteService_ServiceDesc,
		Errors:             errs,
	}
	t.KVDelete = del
	return grpc.CompoundBindableTransport{retrieve, create, del}
}
