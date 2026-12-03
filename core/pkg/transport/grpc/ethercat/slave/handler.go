// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package slave serves the EtherCAT slave API routes over gRPC. It translates requests
// and responses between protobuf and API types.
package slave

import (
	"context"
	"strconv"
	"uuid"

	"github.com/samber/lo"
	"github.com/synnaxlabs/freighter/grpc"
	"github.com/synnaxlabs/synnax/pkg/api"
	"github.com/synnaxlabs/synnax/pkg/api/ethercat/slave"
	"github.com/synnaxlabs/synnax/pkg/api/ethercat/slave/pb"
	svcslave "github.com/synnaxlabs/synnax/pkg/service/ethercat/slave"
	slavepb "github.com/synnaxlabs/synnax/pkg/service/ethercat/slave/pb"
	"github.com/synnaxlabs/x/encoding/json"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
	"google.golang.org/protobuf/types/known/emptypb"
)

type (
	createServer = grpc.UnaryServer[
		slave.CreateRequest,
		*CreateRequest,
		slave.CreateResponse,
		*CreateResponse,
	]
	retrieveServer = grpc.UnaryServer[
		slave.RetrieveRequest,
		*pb.RetrieveRequest,
		slave.RetrieveResponse,
		*pb.RetrieveResponse,
	]
	dispatchServer = grpc.UnaryServer[
		slave.DispatchRequest,
		*DispatchRequest,
		slave.DispatchResponse,
		*emptypb.Empty,
	]
	deleteServer = grpc.UnaryServer[
		slave.DeleteRequest,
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
	_ grpc.BackwardTranslator[slave.CreateRequest, *CreateRequest]         = createRequestTranslator{}
	_ grpc.ForwardTranslator[slave.CreateResponse, *CreateResponse]        = createResponseTranslator{}
	_ grpc.BackwardTranslator[slave.RetrieveRequest, *pb.RetrieveRequest]  = retrieveRequestTranslator{}
	_ grpc.ForwardTranslator[slave.RetrieveResponse, *pb.RetrieveResponse] = retrieveResponseTranslator{}
	_ grpc.BackwardTranslator[slave.DispatchRequest, *DispatchRequest]     = dispatchRequestTranslator{}
	_ grpc.BackwardTranslator[slave.DeleteRequest, *DeleteRequest]         = deleteRequestTranslator{}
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
) (slave.CreateRequest, error) {
	list, err := slavepb.SlavesFromPB(req.Slaves)
	if err != nil {
		return slave.CreateRequest{}, invalid(err, "slaves")
	}
	return slave.CreateRequest{Slaves: list}, nil
}

func (createResponseTranslator) Forward(
	_ context.Context,
	res slave.CreateResponse,
) (*CreateResponse, error) {
	list, err := slavepb.SlavesToPB(res.Slaves)
	if err != nil {
		return nil, err
	}
	return &CreateResponse{Slaves: list}, nil
}

func (retrieveRequestTranslator) Backward(
	_ context.Context,
	req *pb.RetrieveRequest,
) (slave.RetrieveRequest, error) {
	r, err := pb.RetrieveRequestFromPB(req)
	if err != nil {
		return slave.RetrieveRequest{}, invalid(err)
	}
	return r, nil
}

func (retrieveResponseTranslator) Forward(
	_ context.Context,
	res slave.RetrieveResponse,
) (*pb.RetrieveResponse, error) {
	return pb.RetrieveResponseToPB(res)
}

func (dispatchRequestTranslator) Backward(
	_ context.Context,
	req *DispatchRequest,
) (slave.DispatchRequest, error) {
	key, err := uuid.Parse(req.Key)
	if err != nil {
		return slave.DispatchRequest{}, invalid(err, "key")
	}
	acts := make([]svcslave.Action, len(req.Actions))
	for i, b := range req.Actions {
		if err := json.Codec.Decode(b, &acts[i]); err != nil {
			return slave.DispatchRequest{}, invalid(err, "actions", strconv.Itoa(i))
		}
	}
	return slave.DispatchRequest{
		Key:         key,
		DispatchKey: req.DispatchKey,
		Actions:     acts,
	}, nil
}

func (deleteRequestTranslator) Backward(
	_ context.Context,
	req *DeleteRequest,
) (slave.DeleteRequest, error) {
	keys, err := lo.MapErr(req.Keys, func(k string, _ int) (svcslave.Key, error) {
		return uuid.Parse(k)
	})
	if err != nil {
		return slave.DeleteRequest{}, invalid(err, "keys")
	}
	return slave.DeleteRequest{Keys: keys}, nil
}

// New binds the EtherCAT slave routes to t and returns their gRPC transport.
func New(t *api.Transport, errs *errors.Codec) grpc.BindableTransport {
	create := &createServer{
		RequestTranslator:  createRequestTranslator{},
		ResponseTranslator: createResponseTranslator{},
		ServiceDesc:        &EtherCATSlaveCreateService_ServiceDesc,
		Errors:             errs,
	}
	t.EtherCATSlaveCreate = create
	retrieve := &retrieveServer{
		RequestTranslator:  retrieveRequestTranslator{},
		ResponseTranslator: retrieveResponseTranslator{},
		ServiceDesc:        &EtherCATSlaveRetrieveService_ServiceDesc,
		Errors:             errs,
	}
	t.EtherCATSlaveRetrieve = retrieve
	dispatch := &dispatchServer{
		RequestTranslator:  dispatchRequestTranslator{},
		ResponseTranslator: grpc.DropTranslator[slave.DispatchResponse]{},
		ServiceDesc:        &EtherCATSlaveDispatchService_ServiceDesc,
		Errors:             errs,
	}
	t.EtherCATSlaveDispatch = dispatch
	del := &deleteServer{
		RequestTranslator:  deleteRequestTranslator{},
		ResponseTranslator: grpc.EmptyTranslator{},
		ServiceDesc:        &EtherCATSlaveDeleteService_ServiceDesc,
		Errors:             errs,
	}
	t.EtherCATSlaveDelete = del
	return grpc.CompoundBindableTransport{create, retrieve, dispatch, del}
}
