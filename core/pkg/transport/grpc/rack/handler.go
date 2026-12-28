// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package rack serves the rack API routes over gRPC. It translates requests and
// responses between protobuf and API types.
package rack

import (
	"context"

	"github.com/synnaxlabs/freighter/grpc"
	"github.com/synnaxlabs/synnax/pkg/api"
	"github.com/synnaxlabs/synnax/pkg/api/rack"
	"github.com/synnaxlabs/synnax/pkg/api/rack/pb"
	installationpb "github.com/synnaxlabs/synnax/pkg/installation/pb"
	svcrack "github.com/synnaxlabs/synnax/pkg/service/rack"
	rackpb "github.com/synnaxlabs/synnax/pkg/service/rack/pb"
	"github.com/synnaxlabs/synnax/pkg/service/rack/update"
	updatepb "github.com/synnaxlabs/synnax/pkg/service/rack/update/pb"
	"github.com/synnaxlabs/synnax/pkg/transport/grpc/common"
	"github.com/synnaxlabs/x/errors"
	xpb "github.com/synnaxlabs/x/pb"
	"github.com/synnaxlabs/x/unsafe"
	"google.golang.org/protobuf/types/known/emptypb"
)

type (
	createServer = grpc.UnaryServer[
		rack.CreateRequest,
		*CreateRequest,
		rack.CreateResponse,
		*CreateResponse,
	]
	retrieveServer = grpc.UnaryServer[
		rack.RetrieveRequest,
		*RetrieveRequest,
		rack.RetrieveResponse,
		*pb.RetrieveResponse,
	]
	deleteServer = grpc.UnaryServer[
		rack.DeleteRequest,
		*DeleteRequest,
		struct{},
		*emptypb.Empty,
	]
	dispatchServer = grpc.UnaryServer[
		rack.DispatchRequest,
		*DispatchRequest,
		rack.DispatchResponse,
		*emptypb.Empty,
	]
	writeLogServer = grpc.UnaryServer[
		rack.WriteLogRequest,
		*WriteLogRequest,
		struct{},
		*emptypb.Empty,
	]
	checkUpdateServer = grpc.UnaryServer[
		update.Check,
		*updatepb.Check,
		update.Answer,
		*updatepb.Answer,
	]
)

type (
	createRequestTranslator   struct{}
	createResponseTranslator  struct{}
	retrieveRequestTranslator struct{}
	deleteRequestTranslator   struct{}
	dispatchRequestTranslator struct{}
	writeLogRequestTranslator struct{}
)

var (
	_ grpc.Translator[rack.CreateRequest, *CreateRequest]     = createRequestTranslator{}
	_ grpc.Translator[rack.CreateResponse, *CreateResponse]   = createResponseTranslator{}
	_ grpc.Translator[rack.RetrieveRequest, *RetrieveRequest] = retrieveRequestTranslator{}
	_ grpc.Translator[rack.DeleteRequest, *DeleteRequest]     = deleteRequestTranslator{}
	_ grpc.Translator[rack.DispatchRequest, *DispatchRequest] = dispatchRequestTranslator{}
	_ grpc.Translator[rack.WriteLogRequest, *WriteLogRequest] = writeLogRequestTranslator{}
)

func (createRequestTranslator) Forward(
	_ context.Context,
	req rack.CreateRequest,
) (*CreateRequest, error) {
	racks, err := rackpb.RacksToPB(req.Racks)
	if err != nil {
		return nil, err
	}
	return &CreateRequest{Racks: racks}, nil
}

func (createRequestTranslator) Backward(
	_ context.Context,
	req *CreateRequest,
) (rack.CreateRequest, error) {
	racks, err := rackpb.RacksFromPB(req.Racks)
	if err != nil {
		return rack.CreateRequest{}, common.Invalid(err, "racks")
	}
	return rack.CreateRequest{Racks: racks}, nil
}

func (createResponseTranslator) Forward(
	_ context.Context,
	res rack.CreateResponse,
) (*CreateResponse, error) {
	racks, err := rackpb.RacksToPB(res.Racks)
	if err != nil {
		return nil, err
	}
	return &CreateResponse{Racks: racks}, nil
}

func (createResponseTranslator) Backward(
	_ context.Context,
	res *CreateResponse,
) (rack.CreateResponse, error) {
	racks, err := rackpb.RacksFromPB(res.Racks)
	if err != nil {
		return rack.CreateResponse{}, err
	}
	return rack.CreateResponse{Racks: racks}, nil
}

func (retrieveRequestTranslator) Forward(
	_ context.Context,
	r rack.RetrieveRequest,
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
) (rack.RetrieveRequest, error) {
	// A client older than the Core sends the reserved fields, which would otherwise
	// select every rack.
	if err := xpb.RejectUnknown(r); err != nil {
		return rack.RetrieveRequest{}, err
	}
	return pb.RetrieveRequestFromPB(r.Request)
}

func (deleteRequestTranslator) Forward(
	_ context.Context,
	req rack.DeleteRequest,
) (*DeleteRequest, error) {
	return &DeleteRequest{
		Keys: unsafe.ReinterpretSlice[rack.Key, uint32](req.Keys),
	}, nil
}

func (deleteRequestTranslator) Backward(
	_ context.Context,
	req *DeleteRequest,
) (rack.DeleteRequest, error) {
	return rack.DeleteRequest{
		Keys: unsafe.ReinterpretSlice[uint32, rack.Key](req.Keys),
	}, nil
}

func New(t *api.Transport, errs *errors.Codec) grpc.BindableTransport {
	create := &createServer{
		RequestTranslator:  createRequestTranslator{},
		ResponseTranslator: createResponseTranslator{},
		ServiceDesc:        &RackCreateService_ServiceDesc,
		Errors:             errs,
	}
	t.RackCreate = create
	retrieve := &retrieveServer{
		RequestTranslator: retrieveRequestTranslator{},
		ResponseTranslator: grpc.ForwardFunc[rack.RetrieveResponse, *pb.RetrieveResponse](
			pb.RetrieveResponseToPB,
		),
		ServiceDesc: &RackRetrieveService_ServiceDesc,
		Errors:      errs,
	}
	t.RackRetrieve = retrieve
	del := &deleteServer{
		RequestTranslator:  deleteRequestTranslator{},
		ResponseTranslator: grpc.EmptyTranslator{},
		ServiceDesc:        &RackDeleteService_ServiceDesc,
		Errors:             errs,
	}
	t.RackDelete = del
	dispatch := &dispatchServer{
		RequestTranslator:  dispatchRequestTranslator{},
		ResponseTranslator: grpc.DropTranslator[rack.DispatchResponse]{},
		ServiceDesc:        &RackDispatchService_ServiceDesc,
		Errors:             errs,
	}
	t.RackDispatch = dispatch
	writeLog := &writeLogServer{
		RequestTranslator:  writeLogRequestTranslator{},
		ResponseTranslator: grpc.EmptyTranslator{},
		ServiceDesc:        &RackWriteLogService_ServiceDesc,
		Errors:             errs,
	}
	t.RackWriteLog = writeLog
	// It ignores the fields that it does not know, because a newer Driver can send
	// them.
	checkUpdate := &checkUpdateServer{
		RequestTranslator: grpc.BackwardFunc[update.Check, *updatepb.Check](
			updatepb.CheckFromPB,
		),
		ResponseTranslator: grpc.ForwardFunc[update.Answer, *updatepb.Answer](
			updatepb.AnswerToPB,
		),
		ServiceDesc: &RackCheckUpdateService_ServiceDesc,
		Errors:      errs,
	}
	t.RackCheckUpdate = checkUpdate

	return grpc.CompoundBindableTransport{
		create,
		retrieve,
		del,
		dispatch,
		writeLog,
		checkUpdate,
	}
}

func (dispatchRequestTranslator) Forward(
	ctx context.Context,
	req rack.DispatchRequest,
) (*DispatchRequest, error) {
	acts, err := common.EncodeActions(req.Actions)
	if err != nil {
		return nil, err
	}
	return &DispatchRequest{
		Key:         uint32(req.Key),
		DispatchKey: req.DispatchKey,
		Actions:     acts,
	}, nil
}

func (dispatchRequestTranslator) Backward(
	ctx context.Context,
	req *DispatchRequest,
) (rack.DispatchRequest, error) {
	acts, err := common.DecodeActions[svcrack.Action](req.Actions)
	if err != nil {
		return rack.DispatchRequest{}, err
	}
	return rack.DispatchRequest{
		Key:         svcrack.Key(req.Key),
		DispatchKey: req.DispatchKey,
		Actions:     acts,
	}, nil
}

func (writeLogRequestTranslator) Forward(
	_ context.Context,
	req rack.WriteLogRequest,
) (*WriteLogRequest, error) {
	entries, err := installationpb.LogEntriesToPB(req.Entries)
	if err != nil {
		return nil, err
	}
	return &WriteLogRequest{Entries: entries}, nil
}

func (writeLogRequestTranslator) Backward(
	_ context.Context,
	req *WriteLogRequest,
) (rack.WriteLogRequest, error) {
	// One line of a newer Driver must not make the Core refuse the lines with it.
	for _, entry := range req.Entries {
		if _, known := installationpb.LogLevel_name[int32(entry.Level)]; !known {
			entry.Level = installationpb.LogLevel_LOG_LEVEL_INFO
		}
	}
	entries, err := installationpb.LogEntriesFromPB(req.Entries)
	if err != nil {
		return rack.WriteLogRequest{}, err
	}
	return rack.WriteLogRequest{Entries: entries}, nil
}
