// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package session serves the session routes over gRPC. Clients use them to log in and
// log out.
package session

import (
	"context"
	"uuid"

	"github.com/synnaxlabs/freighter/grpc"
	"github.com/synnaxlabs/synnax/pkg/api"
	"github.com/synnaxlabs/synnax/pkg/api/auth/session"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	grpcauth "github.com/synnaxlabs/synnax/pkg/transport/grpc/auth"
	"github.com/synnaxlabs/synnax/pkg/transport/grpc/common"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
	"google.golang.org/protobuf/types/known/emptypb"
)

type (
	createServer = grpc.UnaryServer[
		session.CreateRequest,
		*grpcauth.SessionCreateRequest,
		session.CreateResponse,
		*grpcauth.SessionCreateResponse,
	]
	deleteServer = grpc.UnaryServer[
		session.DeleteRequest,
		*grpcauth.SessionDeleteRequest,
		struct{},
		*emptypb.Empty,
	]
)

type (
	createRequestTranslator  struct{}
	createResponseTranslator struct{}
	deleteRequestTranslator  struct{}
)

var (
	_ grpc.BackwardTranslator[session.CreateRequest, *grpcauth.SessionCreateRequest]  = createRequestTranslator{}
	_ grpc.ForwardTranslator[session.CreateResponse, *grpcauth.SessionCreateResponse] = createResponseTranslator{}
	_ grpc.BackwardTranslator[session.DeleteRequest, *grpcauth.SessionDeleteRequest]  = deleteRequestTranslator{}
)

func proofBackward(p *grpcauth.Proof) (auth.Proof, error) {
	if p == nil {
		return auth.Proof{}, errors.Wrap(validate.ErrValidation, "proof: required")
	}
	switch auth.Method(p.Method) {
	case auth.MethodPassword:
		return auth.Proof{Variant: auth.PasswordProof{
			Credentials: auth.Credentials{
				Username: p.Username,
				Password: p.Password,
			},
		}}, nil
	case auth.MethodAPIKey:
		return auth.Proof{Variant: auth.APIKeyProof{
			APIKeyCredentials: auth.APIKeyCredentials{Key: p.Key},
		}}, nil
	case auth.MethodOIDC:
		return auth.Proof{Variant: auth.OIDCProof{
			OIDCCredentials: auth.OIDCCredentials{
				Provider:    p.Provider,
				Code:        p.Code,
				Verifier:    p.Verifier,
				Nonce:       p.Nonce,
				RedirectURI: p.RedirectUri,
			},
		}}, nil
	default:
		return auth.Proof{}, errors.Wrapf(
			validate.ErrValidation,
			"unknown method %q",
			p.Method,
		)
	}
}

func sessionForward(s auth.Session) *grpcauth.Session {
	return &grpcauth.Session{
		Key:        s.Key.String(),
		Subject:    grpcauth.SubjectForward(s.Subject),
		Credential: s.Credential.String(),
		LastActive: int64(s.LastActive),
	}
}

func userForward(u *session.User) *grpcauth.User {
	if u == nil {
		return nil
	}
	return &grpcauth.User{Key: u.Key.String()}
}

func (createRequestTranslator) Backward(
	_ context.Context,
	r *grpcauth.SessionCreateRequest,
) (session.CreateRequest, error) {
	p, err := proofBackward(r.Proof)
	if err != nil {
		return session.CreateRequest{}, err
	}
	return session.CreateRequest{Proof: p}, nil
}

func (createResponseTranslator) Forward(
	_ context.Context,
	r session.CreateResponse,
) (*grpcauth.SessionCreateResponse, error) {
	return &grpcauth.SessionCreateResponse{
		Token:   r.Token,
		Session: sessionForward(r.Session),
		User:    userForward(r.User),
	}, nil
}

func (deleteRequestTranslator) Backward(
	_ context.Context,
	r *grpcauth.SessionDeleteRequest,
) (session.DeleteRequest, error) {
	keys := make([]auth.SessionKey, 0, len(r.Keys))
	for _, k := range r.Keys {
		key, err := uuid.Parse(k)
		if err != nil {
			return session.DeleteRequest{}, common.Invalid(err, "keys")
		}
		keys = append(keys, key)
	}
	return session.DeleteRequest{Keys: keys}, nil
}

// New binds the session servers onto t. The servers encode errors with errs.
func New(t *api.Transport, errs *errors.Codec) grpc.BindableTransport {
	create := &createServer{
		RequestTranslator:  createRequestTranslator{},
		ResponseTranslator: createResponseTranslator{},
		ServiceDesc:        &grpcauth.AuthSessionCreateService_ServiceDesc,
		Errors:             errs,
	}
	del := &deleteServer{
		RequestTranslator:  deleteRequestTranslator{},
		ResponseTranslator: grpc.EmptyTranslator{},
		ServiceDesc:        &grpcauth.AuthSessionDeleteService_ServiceDesc,
		Errors:             errs,
	}
	t.AuthSessionCreate = create
	t.AuthSessionDelete = del
	return grpc.CompoundBindableTransport{create, del}
}
