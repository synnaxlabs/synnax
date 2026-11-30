// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package certificate

import (
	"context"
	"strconv"
	"uuid"

	"github.com/samber/lo"
	"github.com/synnaxlabs/freighter/grpc"
	"github.com/synnaxlabs/synnax/pkg/api"
	"github.com/synnaxlabs/synnax/pkg/api/certificate"
	"github.com/synnaxlabs/synnax/pkg/api/certificate/pb"
	svccertificate "github.com/synnaxlabs/synnax/pkg/service/certificate"
	certificatepb "github.com/synnaxlabs/synnax/pkg/service/certificate/pb"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/x/encoding/json"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
	"google.golang.org/protobuf/types/known/emptypb"
)

type (
	retrieveServer = grpc.UnaryServer[
		certificate.RetrieveRequest,
		*pb.RetrieveRequest,
		certificate.RetrieveResponse,
		*pb.RetrieveResponse,
	]
	createServer = grpc.UnaryServer[
		certificate.CreateRequest,
		*CreateRequest,
		certificate.CreateResponse,
		*CreateResponse,
	]
	setServer = grpc.UnaryServer[
		certificate.SetRequest,
		*SetRequest,
		certificate.SetResponse,
		*SetResponse,
	]
	refreshServer = grpc.UnaryServer[
		certificate.RefreshRequest,
		*RefreshRequest,
		struct{},
		*emptypb.Empty,
	]
	dispatchServer = grpc.UnaryServer[
		certificate.DispatchRequest,
		*DispatchRequest,
		certificate.DispatchResponse,
		*emptypb.Empty,
	]
	deleteServer = grpc.UnaryServer[
		certificate.DeleteRequest,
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
	setRequestTranslator       struct{}
	setResponseTranslator      struct{}
	refreshRequestTranslator   struct{}
	dispatchRequestTranslator  struct{}
	dispatchResponseTranslator struct{}
	deleteRequestTranslator    struct{}
)

var (
	_ grpc.BackwardTranslator[certificate.RetrieveRequest, *pb.RetrieveRequest]  = retrieveRequestTranslator{}
	_ grpc.ForwardTranslator[certificate.RetrieveResponse, *pb.RetrieveResponse] = retrieveResponseTranslator{}
	_ grpc.BackwardTranslator[certificate.CreateRequest, *CreateRequest]         = createRequestTranslator{}
	_ grpc.ForwardTranslator[certificate.CreateResponse, *CreateResponse]        = createResponseTranslator{}
	_ grpc.BackwardTranslator[certificate.SetRequest, *SetRequest]               = setRequestTranslator{}
	_ grpc.ForwardTranslator[certificate.SetResponse, *SetResponse]              = setResponseTranslator{}
	_ grpc.BackwardTranslator[certificate.RefreshRequest, *RefreshRequest]       = refreshRequestTranslator{}
	_ grpc.BackwardTranslator[certificate.DispatchRequest, *DispatchRequest]     = dispatchRequestTranslator{}
	_ grpc.ForwardTranslator[certificate.DispatchResponse, *emptypb.Empty]       = dispatchResponseTranslator{}
	_ grpc.BackwardTranslator[certificate.DeleteRequest, *DeleteRequest]         = deleteRequestTranslator{}
)

func (retrieveRequestTranslator) Backward(
	_ context.Context,
	req *pb.RetrieveRequest,
) (certificate.RetrieveRequest, error) {
	return pb.RetrieveRequestFromPB(req)
}

func (retrieveResponseTranslator) Forward(
	_ context.Context,
	res certificate.RetrieveResponse,
) (*pb.RetrieveResponse, error) {
	return pb.RetrieveResponseToPB(res)
}

func inputFromPB(in *Input) (certificate.Input, error) {
	out := certificate.Input{
		Name:            in.Name,
		Source:          secret.Source(in.Source),
		Pem:             in.Pem,
		PrivateKeyPem:   in.PrivateKeyPem,
		CertificatePath: in.CertificatePath,
		PrivateKeyFile:  in.PrivateKeyFile,
		Rack:            rack.Key(in.Rack),
	}
	if in.Key != "" {
		key, err := uuid.Parse(in.Key)
		if err != nil {
			return certificate.Input{}, err
		}
		out.Key = key
	}
	if in.Details != nil {
		details, err := certificatepb.DetailsFromPB(in.Details)
		if err != nil {
			return certificate.Input{}, err
		}
		out.Details = &details
	}
	return out, nil
}

func inputsFromPB(ins []*Input) ([]certificate.Input, error) {
	return lo.MapErr(
		ins,
		func(in *Input, _ int) (certificate.Input, error) { return inputFromPB(in) },
	)
}

func (createRequestTranslator) Backward(
	_ context.Context,
	req *CreateRequest,
) (certificate.CreateRequest, error) {
	inputs, err := inputsFromPB(req.Certificates)
	if err != nil {
		return certificate.CreateRequest{}, err
	}
	return certificate.CreateRequest{Certificates: inputs}, nil
}

func (createResponseTranslator) Forward(
	_ context.Context,
	res certificate.CreateResponse,
) (*CreateResponse, error) {
	certs, err := certificatepb.CertificatesToPB(res.Certificates)
	if err != nil {
		return nil, err
	}
	return &CreateResponse{Certificates: certs}, nil
}

func (setRequestTranslator) Backward(
	_ context.Context,
	req *SetRequest,
) (certificate.SetRequest, error) {
	inputs, err := inputsFromPB(req.Certificates)
	if err != nil {
		return certificate.SetRequest{}, err
	}
	return certificate.SetRequest{Certificates: inputs}, nil
}

func (setResponseTranslator) Forward(
	_ context.Context,
	res certificate.SetResponse,
) (*SetResponse, error) {
	certs, err := certificatepb.CertificatesToPB(res.Certificates)
	if err != nil {
		return nil, err
	}
	return &SetResponse{Certificates: certs}, nil
}

func (refreshRequestTranslator) Backward(
	_ context.Context,
	req *RefreshRequest,
) (certificate.RefreshRequest, error) {
	key, err := uuid.Parse(req.Key)
	if err != nil {
		return certificate.RefreshRequest{}, err
	}
	details, err := certificatepb.DetailsFromPB(req.Details)
	if err != nil {
		return certificate.RefreshRequest{}, err
	}
	return certificate.RefreshRequest{Key: key, Details: details}, nil
}

func (dispatchRequestTranslator) Backward(
	_ context.Context,
	req *DispatchRequest,
) (certificate.DispatchRequest, error) {
	key, err := uuid.Parse(req.Key)
	if err != nil {
		return certificate.DispatchRequest{}, err
	}
	acts := make([]svccertificate.Action, len(req.Actions))
	for i, b := range req.Actions {
		if err = json.Codec.Decode(b, &acts[i]); err != nil {
			return certificate.DispatchRequest{}, validate.PathedError(
				errors.Wrap(validate.ErrValidation, err.Error()),
				"actions",
				strconv.Itoa(i),
			)
		}
	}
	return certificate.DispatchRequest{
		Key:         key,
		DispatchKey: req.DispatchKey,
		Actions:     acts,
	}, nil
}

// Forward drops the actions that the Core added, as a gRPC client holds no cached
// certificate to apply them to.
func (dispatchResponseTranslator) Forward(
	context.Context,
	certificate.DispatchResponse,
) (*emptypb.Empty, error) {
	return &emptypb.Empty{}, nil
}

func (deleteRequestTranslator) Backward(
	_ context.Context,
	req *DeleteRequest,
) (certificate.DeleteRequest, error) {
	keys, err := lo.MapErr(req.Keys, func(k string, _ int) (certificate.Key, error) {
		return uuid.Parse(k)
	})
	if err != nil {
		return certificate.DeleteRequest{}, err
	}
	return certificate.DeleteRequest{Keys: keys}, nil
}

// New binds the certificate routes that the C++ client calls to t and returns their
// gRPC transport.
func New(t *api.Transport, errs *errors.Codec) grpc.BindableTransport {
	retrieve := &retrieveServer{
		RequestTranslator:  retrieveRequestTranslator{},
		ResponseTranslator: retrieveResponseTranslator{},
		ServiceDesc:        &CertificateRetrieveService_ServiceDesc,
		Errors:             errs,
	}
	t.CertificateRetrieve = retrieve
	create := &createServer{
		RequestTranslator:  createRequestTranslator{},
		ResponseTranslator: createResponseTranslator{},
		ServiceDesc:        &CertificateCreateService_ServiceDesc,
		Errors:             errs,
	}
	t.CertificateCreate = create
	set := &setServer{
		RequestTranslator:  setRequestTranslator{},
		ResponseTranslator: setResponseTranslator{},
		ServiceDesc:        &CertificateSetService_ServiceDesc,
		Errors:             errs,
	}
	t.CertificateSet = set
	refresh := &refreshServer{
		RequestTranslator:  refreshRequestTranslator{},
		ResponseTranslator: grpc.EmptyTranslator{},
		ServiceDesc:        &CertificateRefreshService_ServiceDesc,
		Errors:             errs,
	}
	t.CertificateRefresh = refresh
	dispatch := &dispatchServer{
		RequestTranslator:  dispatchRequestTranslator{},
		ResponseTranslator: dispatchResponseTranslator{},
		ServiceDesc:        &CertificateDispatchService_ServiceDesc,
		Errors:             errs,
	}
	t.CertificateDispatch = dispatch
	del := &deleteServer{
		RequestTranslator:  deleteRequestTranslator{},
		ResponseTranslator: grpc.EmptyTranslator{},
		ServiceDesc:        &CertificateDeleteService_ServiceDesc,
		Errors:             errs,
	}
	t.CertificateDelete = del
	return grpc.CompoundBindableTransport{
		retrieve,
		create,
		set,
		refresh,
		dispatch,
		del,
	}
}
