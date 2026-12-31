// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package apikey serves the API key routes over gRPC. It translates requests and
// responses between protobuf and API types.
package apikey

import (
	"context"
	"uuid"

	"github.com/samber/lo"
	"github.com/synnaxlabs/freighter/grpc"
	"github.com/synnaxlabs/synnax/pkg/api"
	"github.com/synnaxlabs/synnax/pkg/api/auth/apikey"
	svcapikey "github.com/synnaxlabs/synnax/pkg/service/auth/apikey"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	grpcauth "github.com/synnaxlabs/synnax/pkg/transport/grpc/auth"
	"github.com/synnaxlabs/synnax/pkg/transport/grpc/common"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	"google.golang.org/protobuf/types/known/emptypb"
)

type (
	createServer = grpc.UnaryServer[
		apikey.CreateRequest,
		*grpcauth.APIKeyCreateRequest,
		apikey.CreateResponse,
		*grpcauth.APIKeyCreateResponse,
	]
	retrieveServer = grpc.UnaryServer[
		apikey.RetrieveRequest,
		*grpcauth.APIKeyRetrieveRequest,
		apikey.RetrieveResponse,
		*grpcauth.APIKeyRetrieveResponse,
	]
	deleteServer = grpc.UnaryServer[
		apikey.DeleteRequest,
		*grpcauth.APIKeyDeleteRequest,
		struct{},
		*emptypb.Empty,
	]
	rotateServer = grpc.UnaryServer[
		apikey.RotateRequest,
		*grpcauth.APIKeyRotateRequest,
		apikey.CreateResponse,
		*grpcauth.APIKeyCreateResponse,
	]
)

type (
	createRequestTranslator    struct{}
	createResponseTranslator   struct{}
	retrieveRequestTranslator  struct{}
	retrieveResponseTranslator struct{}
	deleteRequestTranslator    struct{}
	rotateRequestTranslator    struct{}
)

var (
	_ grpc.BackwardTranslator[apikey.CreateRequest, *grpcauth.APIKeyCreateRequest]      = createRequestTranslator{}
	_ grpc.ForwardTranslator[apikey.CreateResponse, *grpcauth.APIKeyCreateResponse]     = createResponseTranslator{}
	_ grpc.BackwardTranslator[apikey.RetrieveRequest, *grpcauth.APIKeyRetrieveRequest]  = retrieveRequestTranslator{}
	_ grpc.ForwardTranslator[apikey.RetrieveResponse, *grpcauth.APIKeyRetrieveResponse] = retrieveResponseTranslator{}
	_ grpc.BackwardTranslator[apikey.DeleteRequest, *grpcauth.APIKeyDeleteRequest]      = deleteRequestTranslator{}
	_ grpc.BackwardTranslator[apikey.RotateRequest, *grpcauth.APIKeyRotateRequest]      = rotateRequestTranslator{}
)

func apiKeyForward(k apikey.APIKey) *grpcauth.APIKey {
	pb := &grpcauth.APIKey{
		Key:      k.Key.String(),
		Subject:  grpcauth.SubjectForward(k.Subject),
		Name:     k.Name,
		Created:  int64(k.Created),
		Expires:  int64(k.Expires),
		Rotated:  int64(k.Rotated),
		LastUsed: (*int64)(k.LastUsed),
	}
	if k.CreatedBy != nil {
		pb.CreatedBy = grpcauth.SubjectForward(*k.CreatedBy)
	}
	return pb
}

func (createRequestTranslator) Backward(
	_ context.Context,
	r *grpcauth.APIKeyCreateRequest,
) (apikey.CreateRequest, error) {
	req := apikey.CreateRequest{
		Subject: grpcauth.SubjectBackward(r.Subject),
		Name:    r.Name,
	}
	switch e := r.Expiry.(type) {
	case nil, *grpcauth.APIKeyCreateRequest_Longest:
		req.Expiry.Variant = svcapikey.LongestExpiry{}
	case *grpcauth.APIKeyCreateRequest_Lifetime:
		req.Expiry.Variant = svcapikey.LifetimeExpiry{Value: telem.TimeSpan(e.Lifetime)}
	case *grpcauth.APIKeyCreateRequest_At:
		req.Expiry.Variant = svcapikey.AtExpiry{Value: telem.TimeStamp(e.At)}
	default:
		return apikey.CreateRequest{}, errors.Newf("unknown API key expiry %T", e)
	}
	return req, nil
}

func (createResponseTranslator) Forward(
	_ context.Context,
	r apikey.CreateResponse,
) (*grpcauth.APIKeyCreateResponse, error) {
	return &grpcauth.APIKeyCreateResponse{
		Token: r.Token,
		Key:   apiKeyForward(r.Key),
	}, nil
}

func (retrieveRequestTranslator) Backward(
	_ context.Context,
	r *grpcauth.APIKeyRetrieveRequest,
) (apikey.RetrieveRequest, error) {
	return apikey.RetrieveRequest{
		Subjects: lo.Map(r.Subjects, func(s *grpcauth.Subject, _ int) resource.ID {
			return grpcauth.SubjectBackward(s)
		}),
	}, nil
}

func (retrieveResponseTranslator) Forward(
	_ context.Context,
	r apikey.RetrieveResponse,
) (*grpcauth.APIKeyRetrieveResponse, error) {
	return &grpcauth.APIKeyRetrieveResponse{
		Keys: lo.Map(r.Keys, func(k apikey.APIKey, _ int) *grpcauth.APIKey {
			return apiKeyForward(k)
		}),
	}, nil
}

func (deleteRequestTranslator) Backward(
	_ context.Context,
	r *grpcauth.APIKeyDeleteRequest,
) (apikey.DeleteRequest, error) {
	keys := make([]uuid.UUID, 0, len(r.Keys))
	for _, k := range r.Keys {
		key, err := uuid.Parse(k)
		if err != nil {
			return apikey.DeleteRequest{}, common.Invalid(err, "keys")
		}
		keys = append(keys, key)
	}
	return apikey.DeleteRequest{Keys: keys}, nil
}

func (rotateRequestTranslator) Backward(
	_ context.Context,
	r *grpcauth.APIKeyRotateRequest,
) (apikey.RotateRequest, error) {
	return apikey.RotateRequest{Token: r.Token}, nil
}

// New binds the API key servers onto t. The servers encode errors with errs.
func New(t *api.Transport, errs *errors.Codec) grpc.BindableTransport {
	create := &createServer{
		RequestTranslator:  createRequestTranslator{},
		ResponseTranslator: createResponseTranslator{},
		ServiceDesc:        &grpcauth.AuthAPIKeyCreateService_ServiceDesc,
		Errors:             errs,
	}
	retrieve := &retrieveServer{
		RequestTranslator:  retrieveRequestTranslator{},
		ResponseTranslator: retrieveResponseTranslator{},
		ServiceDesc:        &grpcauth.AuthAPIKeyRetrieveService_ServiceDesc,
		Errors:             errs,
	}
	del := &deleteServer{
		RequestTranslator:  deleteRequestTranslator{},
		ResponseTranslator: grpc.EmptyTranslator{},
		ServiceDesc:        &grpcauth.AuthAPIKeyDeleteService_ServiceDesc,
		Errors:             errs,
	}
	rotate := &rotateServer{
		RequestTranslator:  rotateRequestTranslator{},
		ResponseTranslator: createResponseTranslator{},
		ServiceDesc:        &grpcauth.AuthAPIKeyRotateService_ServiceDesc,
		Errors:             errs,
	}
	t.AuthAPIKeyCreate = create
	t.AuthAPIKeyRetrieve = retrieve
	t.AuthAPIKeyDelete = del
	t.AuthAPIKeyRotate = rotate
	return grpc.CompoundBindableTransport{create, retrieve, del, rotate}
}
