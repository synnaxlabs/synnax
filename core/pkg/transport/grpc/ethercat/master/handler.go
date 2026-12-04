// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package master serves the EtherCAT master API routes over gRPC. It translates
// requests and responses between protobuf and API types.
package master

import (
	"context"
	"strconv"
	"uuid"

	"github.com/samber/lo"
	"github.com/synnaxlabs/freighter/grpc"
	"github.com/synnaxlabs/synnax/pkg/api"
	"github.com/synnaxlabs/synnax/pkg/api/ethercat/master"
	"github.com/synnaxlabs/synnax/pkg/api/ethercat/master/pb"
	svcmaster "github.com/synnaxlabs/synnax/pkg/service/ethercat/master"
	masterpb "github.com/synnaxlabs/synnax/pkg/service/ethercat/master/pb"
	"github.com/synnaxlabs/x/encoding/json"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
	"google.golang.org/protobuf/types/known/emptypb"
)

type (
	createServer = grpc.UnaryServer[
		master.CreateRequest,
		*CreateRequest,
		master.CreateResponse,
		*CreateResponse,
	]
	retrieveServer = grpc.UnaryServer[
		master.RetrieveRequest,
		*pb.RetrieveRequest,
		master.RetrieveResponse,
		*pb.RetrieveResponse,
	]
	dispatchServer = grpc.UnaryServer[
		master.DispatchRequest,
		*DispatchRequest,
		master.DispatchResponse,
		*emptypb.Empty,
	]
	deleteServer = grpc.UnaryServer[
		master.DeleteRequest,
		*DeleteRequest,
		struct{},
		*emptypb.Empty,
	]
)

type (
	createRequestTranslator    struct{}
	createResponseTranslator   struct{}
	retrieveRequestTranslator  struct{}
	retrieveResponseTranslator struct{}
	dispatchRequestTranslator  struct{}
	deleteRequestTranslator    struct{}
)

var (
	_ grpc.BackwardTranslator[master.CreateRequest, *CreateRequest]         = createRequestTranslator{}
	_ grpc.ForwardTranslator[master.CreateResponse, *CreateResponse]        = createResponseTranslator{}
	_ grpc.BackwardTranslator[master.RetrieveRequest, *pb.RetrieveRequest]  = retrieveRequestTranslator{}
	_ grpc.ForwardTranslator[master.RetrieveResponse, *pb.RetrieveResponse] = retrieveResponseTranslator{}
	_ grpc.BackwardTranslator[master.DispatchRequest, *DispatchRequest]     = dispatchRequestTranslator{}
	_ grpc.BackwardTranslator[master.DeleteRequest, *DeleteRequest]         = deleteRequestTranslator{}
)

// invalid types a request parse error as a validation error at path.
func invalid(err error, path ...string) error {
	return validate.PathedError(
		errors.Wrap(validate.ErrValidation, err.Error()),
		path...,
	)
}

func (createRequestTranslator) Backward(
	_ context.Context,
	req *CreateRequest,
) (master.CreateRequest, error) {
	list, err := masterpb.MastersFromPB(req.Masters)
	if err != nil {
		return master.CreateRequest{}, invalid(err, "masters")
	}
	return master.CreateRequest{Masters: list}, nil
}

func (createResponseTranslator) Forward(
	_ context.Context,
	res master.CreateResponse,
) (*CreateResponse, error) {
	list, err := masterpb.MastersToPB(res.Masters)
	if err != nil {
		return nil, err
	}
	return &CreateResponse{Masters: list}, nil
}

func (retrieveRequestTranslator) Backward(
	_ context.Context,
	req *pb.RetrieveRequest,
) (master.RetrieveRequest, error) {
	r, err := pb.RetrieveRequestFromPB(req)
	if err != nil {
		return master.RetrieveRequest{}, invalid(err)
	}
	return r, nil
}

func (retrieveResponseTranslator) Forward(
	_ context.Context,
	res master.RetrieveResponse,
) (*pb.RetrieveResponse, error) {
	return pb.RetrieveResponseToPB(res)
}

func (dispatchRequestTranslator) Backward(
	_ context.Context,
	req *DispatchRequest,
) (master.DispatchRequest, error) {
	key, err := uuid.Parse(req.Key)
	if err != nil {
		return master.DispatchRequest{}, invalid(err, "key")
	}
	acts := make([]svcmaster.Action, len(req.Actions))
	for i, b := range req.Actions {
		if err := json.Codec.Decode(b, &acts[i]); err != nil {
			return master.DispatchRequest{}, invalid(err, "actions", strconv.Itoa(i))
		}
	}
	return master.DispatchRequest{
		Key:         key,
		DispatchKey: req.DispatchKey,
		Actions:     acts,
	}, nil
}

func (deleteRequestTranslator) Backward(
	_ context.Context,
	req *DeleteRequest,
) (master.DeleteRequest, error) {
	keys, err := lo.MapErr(req.Keys, func(k string, _ int) (svcmaster.Key, error) {
		return uuid.Parse(k)
	})
	if err != nil {
		return master.DeleteRequest{}, invalid(err, "keys")
	}
	return master.DeleteRequest{Keys: keys}, nil
}

// New binds the EtherCAT master routes to t and returns their gRPC transport.
func New(t *api.Transport, errs *errors.Codec) grpc.BindableTransport {
	create := &createServer{
		RequestTranslator:  createRequestTranslator{},
		ResponseTranslator: createResponseTranslator{},
		ServiceDesc:        &EtherCATMasterCreateService_ServiceDesc,
		Errors:             errs,
	}
	t.EtherCATMasterCreate = create
	retrieve := &retrieveServer{
		RequestTranslator:  retrieveRequestTranslator{},
		ResponseTranslator: retrieveResponseTranslator{},
		ServiceDesc:        &EtherCATMasterRetrieveService_ServiceDesc,
		Errors:             errs,
	}
	t.EtherCATMasterRetrieve = retrieve
	dispatch := &dispatchServer{
		RequestTranslator:  dispatchRequestTranslator{},
		ResponseTranslator: grpc.DropTranslator[master.DispatchResponse]{},
		ServiceDesc:        &EtherCATMasterDispatchService_ServiceDesc,
		Errors:             errs,
	}
	t.EtherCATMasterDispatch = dispatch
	del := &deleteServer{
		RequestTranslator:  deleteRequestTranslator{},
		ResponseTranslator: grpc.EmptyTranslator{},
		ServiceDesc:        &EtherCATMasterDeleteService_ServiceDesc,
		Errors:             errs,
	}
	t.EtherCATMasterDelete = del
	return grpc.CompoundBindableTransport{create, retrieve, dispatch, del}
}
