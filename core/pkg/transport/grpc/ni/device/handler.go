// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package device serves the NI device API routes over gRPC. It translates requests and
// responses between protobuf and API types.
package device

import (
	"context"
	"strconv"
	"uuid"

	"github.com/samber/lo"
	"github.com/synnaxlabs/freighter/grpc"
	"github.com/synnaxlabs/synnax/pkg/api"
	"github.com/synnaxlabs/synnax/pkg/api/ni/device"
	"github.com/synnaxlabs/synnax/pkg/api/ni/device/pb"
	svcdevice "github.com/synnaxlabs/synnax/pkg/service/ni/device"
	devicepb "github.com/synnaxlabs/synnax/pkg/service/ni/device/pb"
	"github.com/synnaxlabs/x/encoding/json"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
	"google.golang.org/protobuf/types/known/emptypb"
)

type (
	createServer = grpc.UnaryServer[
		device.CreateRequest,
		*CreateRequest,
		device.CreateResponse,
		*CreateResponse,
	]
	retrieveServer = grpc.UnaryServer[
		device.RetrieveRequest,
		*pb.RetrieveRequest,
		device.RetrieveResponse,
		*pb.RetrieveResponse,
	]
	updateServer = grpc.UnaryServer[
		device.UpdateRequest,
		*UpdateRequest,
		device.UpdateResponse,
		*UpdateResponse,
	]
	dispatchServer = grpc.UnaryServer[
		device.DispatchRequest,
		*DispatchRequest,
		device.DispatchResponse,
		*emptypb.Empty,
	]
	deleteServer = grpc.UnaryServer[
		device.DeleteRequest,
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
	updateRequestTranslator    struct{}
	updateResponseTranslator   struct{}
	dispatchRequestTranslator  struct{}
	deleteRequestTranslator    struct{}
)

var (
	_ grpc.BackwardTranslator[device.CreateRequest, *CreateRequest]         = createRequestTranslator{}
	_ grpc.ForwardTranslator[device.CreateResponse, *CreateResponse]        = createResponseTranslator{}
	_ grpc.BackwardTranslator[device.RetrieveRequest, *pb.RetrieveRequest]  = retrieveRequestTranslator{}
	_ grpc.ForwardTranslator[device.RetrieveResponse, *pb.RetrieveResponse] = retrieveResponseTranslator{}
	_ grpc.BackwardTranslator[device.UpdateRequest, *UpdateRequest]         = updateRequestTranslator{}
	_ grpc.ForwardTranslator[device.UpdateResponse, *UpdateResponse]        = updateResponseTranslator{}
	_ grpc.BackwardTranslator[device.DeleteRequest, *DeleteRequest]         = deleteRequestTranslator{}
)

func (createRequestTranslator) Backward(
	_ context.Context,
	req *CreateRequest,
) (device.CreateRequest, error) {
	devices, err := devicepb.DevicesFromPB(req.Devices)
	if err != nil {
		return device.CreateRequest{}, err
	}
	return device.CreateRequest{Devices: devices}, nil
}

func (createResponseTranslator) Forward(
	_ context.Context,
	res device.CreateResponse,
) (*CreateResponse, error) {
	devices, err := devicepb.DevicesToPB(res.Devices)
	if err != nil {
		return nil, err
	}
	return &CreateResponse{Devices: devices}, nil
}

func (retrieveRequestTranslator) Backward(
	_ context.Context,
	req *pb.RetrieveRequest,
) (device.RetrieveRequest, error) {
	return pb.RetrieveRequestFromPB(req)
}

func (retrieveResponseTranslator) Forward(
	_ context.Context,
	res device.RetrieveResponse,
) (*pb.RetrieveResponse, error) {
	return pb.RetrieveResponseToPB(res)
}

func (updateRequestTranslator) Backward(
	_ context.Context,
	req *UpdateRequest,
) (device.UpdateRequest, error) {
	key, err := uuid.Parse(req.Key)
	if err != nil {
		return device.UpdateRequest{}, err
	}
	update, err := devicepb.UpdateFromPB(req.Update)
	if err != nil {
		return device.UpdateRequest{}, err
	}
	return device.UpdateRequest{Key: key, Update: update}, nil
}

func (updateResponseTranslator) Forward(
	_ context.Context,
	res device.UpdateResponse,
) (*UpdateResponse, error) {
	stored, err := devicepb.DeviceToPB(res.Device)
	if err != nil {
		return nil, err
	}
	return &UpdateResponse{Device: stored}, nil
}

func (deleteRequestTranslator) Backward(
	_ context.Context,
	req *DeleteRequest,
) (device.DeleteRequest, error) {
	keys, err := lo.MapErr(req.Keys, func(k string, _ int) (svcdevice.Key, error) {
		return uuid.Parse(k)
	})
	if err != nil {
		return device.DeleteRequest{}, err
	}
	return device.DeleteRequest{Keys: keys}, nil
}

func (dispatchRequestTranslator) Backward(
	_ context.Context,
	req *DispatchRequest,
) (device.DispatchRequest, error) {
	key, err := uuid.Parse(req.Key)
	if err != nil {
		return device.DispatchRequest{}, validate.PathedError(
			errors.Wrap(validate.ErrValidation, err.Error()),
			"key",
		)
	}
	acts := make([]svcdevice.Action, len(req.Actions))
	for i, b := range req.Actions {
		if err := json.Codec.Decode(b, &acts[i]); err != nil {
			return device.DispatchRequest{}, validate.PathedError(
				errors.Wrap(validate.ErrValidation, err.Error()),
				"actions",
				strconv.Itoa(i),
			)
		}
	}
	return device.DispatchRequest{
		Key:         key,
		DispatchKey: req.DispatchKey,
		Actions:     acts,
	}, nil
}

// New binds the NI device routes to t and returns their gRPC transport.
func New(t *api.Transport, errs *errors.Codec) grpc.BindableTransport {
	create := &createServer{
		RequestTranslator:  createRequestTranslator{},
		ResponseTranslator: createResponseTranslator{},
		ServiceDesc:        &NIDeviceCreateService_ServiceDesc,
		Errors:             errs,
	}
	t.NIDeviceCreate = create
	retrieve := &retrieveServer{
		RequestTranslator:  retrieveRequestTranslator{},
		ResponseTranslator: retrieveResponseTranslator{},
		ServiceDesc:        &NIDeviceRetrieveService_ServiceDesc,
		Errors:             errs,
	}
	t.NIDeviceRetrieve = retrieve
	update := &updateServer{
		RequestTranslator:  updateRequestTranslator{},
		ResponseTranslator: updateResponseTranslator{},
		ServiceDesc:        &NIDeviceUpdateService_ServiceDesc,
		Errors:             errs,
	}
	t.NIDeviceUpdate = update
	dispatch := &dispatchServer{
		RequestTranslator:  dispatchRequestTranslator{},
		ResponseTranslator: grpc.DropTranslator[device.DispatchResponse]{},
		ServiceDesc:        &NIDeviceDispatchService_ServiceDesc,
		Errors:             errs,
	}
	t.NIDeviceDispatch = dispatch
	del := &deleteServer{
		RequestTranslator:  deleteRequestTranslator{},
		ResponseTranslator: grpc.EmptyTranslator{},
		ServiceDesc:        &NIDeviceDeleteService_ServiceDesc,
		Errors:             errs,
	}
	t.NIDeviceDelete = del
	return grpc.CompoundBindableTransport{create, retrieve, update, dispatch, del}
}
