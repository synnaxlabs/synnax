// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package apikey lets clients of the Core API create, retrieve, and delete API keys.
package apikey

import (
	"context"
	"crypto/cipher"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	apiauth "github.com/synnaxlabs/synnax/pkg/api/auth"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/service/auth/apikey"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/validate"
)

// ServiceConfig is the configuration for the API key API service.
type ServiceConfig struct {
	// Auth ends the sessions of deleted keys.
	//
	// [REQUIRED]
	Auth *auth.Service
	// APIKey stores API keys.
	//
	// [REQUIRED]
	APIKey *apikey.Service
	// Seal seals the secret of a keyed create, so a replay returns the same token.
	//
	// [REQUIRED]
	Seal cipher.AEAD
}

var _ config.Config[ServiceConfig] = ServiceConfig{}

// Override implements config.Config.
func (c ServiceConfig) Override(other ServiceConfig) ServiceConfig {
	c.Auth = override.Nil(c.Auth, other.Auth)
	c.APIKey = override.Nil(c.APIKey, other.APIKey)
	c.Seal = override.Nil(c.Seal, other.Seal)
	return c
}

// Validate implements config.Config.
func (c ServiceConfig) Validate() error {
	v := validate.New()
	v.NotNil("auth", c.Auth)
	v.NotNil("api_key", c.APIKey)
	v.NotNil("seal", c.Seal)
	return v.Error()
}

// Service creates, lists, rotates, and deletes API keys.
type Service struct {
	auth   *auth.Service
	apiKey *apikey.Service
	seal   cipher.AEAD
}

// NewService opens a new API key API service.
func NewService(cfgs ...ServiceConfig) (*Service, error) {
	cfg, err := config.New(ServiceConfig{}, cfgs...)
	if err != nil {
		return nil, err
	}
	return &Service{auth: cfg.Auth, apiKey: cfg.APIKey, seal: cfg.Seal}, nil
}

func apiKey(k apikey.APIKey) APIKey {
	return APIKey{
		Key:       k.Key,
		Subject:   k.Subject,
		Name:      k.Name,
		Created:   k.Created,
		Expires:   k.Expires,
		Rotated:   k.Rotated,
		LastUsed:  k.LastUsed,
		CreatedBy: k.CreatedBy,
	}
}

// CreateRequest creates an API key.
type CreateRequest struct {
	// Subject is the user or rack the key logs in as. Empty means the caller.
	Subject resource.ID `json:"subject"`
	// Name is a label that tells the subject's keys apart.
	Name string `json:"name"`
	// Expiry is when the key stops logging in. A request without one gets the longest
	// expiry the Core allows.
	Expiry apikey.Expiry `json:"expiry"`
}

// CreateResponse is a new API key.
type CreateResponse struct {
	// Token is the API key to log in with. It is the only copy of its secret.
	Token string `json:"token"`
	// Key is the stored key.
	Key APIKey `json:"key"`
}

// Create creates an API key for the caller, or for another user or rack. It returns a
// validation error when the API key method is off, the name is empty or has whitespace
// at an end, the subject is not a user or rack that exists, or the expiry is not one
// the Core allows.
func (s *Service) Create(
	ctx context.Context,
	tx gorp.Tx,
	req CreateRequest,
) (CreateResponse, error) {
	if err := s.auth.Accepts(auth.MethodAPIKey); err != nil {
		return CreateResponse{}, err
	}
	caller := apiauth.GetSubject(ctx)
	subject := lo.Ternary(req.Subject.IsZero(), caller, req.Subject)
	k, token, err := s.apiKey.NewWriter(tx).
		By(caller).
		Create(ctx, subject, req.Name, req.Expiry)
	if err != nil {
		return CreateResponse{}, err
	}
	return CreateResponse{Token: token, Key: apiKey(k)}, nil
}

// RotateRequest proves that the caller holds the API key it rotates, so a session token
// alone cannot mint a secret that outlives the key.
type RotateRequest struct {
	// Token is the current or previous token of the API key that the caller's session
	// logged in with.
	Token string `json:"token"`
}

// Rotate gives the API key that the caller's session logged in with a new secret, and
// returns the key with its new token. The key's sessions stay open. The secret from
// before the rotation logs in until a newer secret logs in, so a caller that loses the
// response can rotate again with it. The key then lasts as long as it did before, at
// most the maximum key lifetime. Rotate returns a validation error when the API key
// method is off or the token is empty, and [auth.ErrInvalidCredentials] when the key
// has expired or the token is not the current or previous token of the session's key.
func (s *Service) Rotate(
	ctx context.Context,
	tx gorp.Tx,
	req RotateRequest,
) (CreateResponse, error) {
	if err := s.auth.Accepts(auth.MethodAPIKey); err != nil {
		return CreateResponse{}, err
	}
	if req.Token == "" {
		return CreateResponse{}, errors.Wrap(
			validate.ErrValidation,
			"the session did not log in with an API key",
		)
	}
	k, token, err := s.apiKey.NewWriter(tx).
		Rotate(ctx, apiauth.GetSession(ctx).Credential, req.Token)
	if err != nil {
		return CreateResponse{}, err
	}
	if err = s.auth.NewWriter(tx).
		SetCredentialVersion(ctx, k.Key, k.Rotated); err != nil {
		return CreateResponse{}, err
	}
	return CreateResponse{Token: token, Key: apiKey(k)}, nil
}

var _ bind.Returns = CreateResponse{}

// Returned implements bind.Returns. An API key has no resource type, so it returns
// nothing. A replay needs create and update on the subject of the key, as the create
// did.
func (CreateResponse) Returned() []resource.ID { return nil }

// Replay returns the response of the first create of a keyed API key create again,
// the same token included. The Core keeps only the hash of a secret, so the create
// seals the token into its idempotency record, bound to the key, and a replay opens
// it. Deleting or rotating the key removes the sealed token.
func (s *Service) Replay() bind.Replay[CreateResponse, apikey.Key] {
	return bind.Replay[CreateResponse, apikey.Key]{
		Index: s.apiKey.Idempotency(),
		Keys: func(res CreateResponse) []apikey.Key {
			return []apikey.Key{res.Key.Key}
		},
		Seal: func(res CreateResponse) []byte {
			return s.seal.Seal(nil, nil, []byte(res.Token), res.Key.Key[:])
		},
		Retrieve: func(
			ctx context.Context,
			tx gorp.Tx,
			rec gorp.IdempotencyRecord[apikey.Key],
		) (CreateResponse, error) {
			if err := s.auth.Accepts(auth.MethodAPIKey); err != nil {
				return CreateResponse{}, err
			}
			var k apikey.APIKey
			if err := s.apiKey.NewRetrieve().
				Where(apikey.MatchKeys(rec.Keys...)).
				Entry(&k).
				Exec(ctx, tx); err != nil {
				return CreateResponse{}, err
			}
			if s.apiKey.Expired(k) {
				v := validate.New()
				v.Ternary("expires", true, "the API key has expired")
				return CreateResponse{}, v.Error()
			}
			if len(rec.Data) == 0 {
				return CreateResponse{}, errors.Wrapf(
					query.ErrNotFound,
					"the token of API key %s is gone",
					k.Key,
				)
			}
			token, err := s.seal.Open(nil, nil, rec.Data, k.Key[:])
			if err != nil {
				return CreateResponse{}, err
			}
			return CreateResponse{Token: string(token), Key: apiKey(k)}, nil
		},
		Owners: func(res CreateResponse) []resource.ID {
			return []resource.ID{res.Key.Subject}
		},
	}
}

// RetrieveRequest selects API keys to list.
type RetrieveRequest struct {
	// Subjects limits the result to these subjects' keys. Empty means the caller.
	Subjects []resource.ID `json:"subjects"`
}

// RetrieveResponse lists API keys without their hashes.
type RetrieveResponse struct {
	// Keys are the keys that matched.
	Keys []APIKey `json:"keys"`
}

// Holders implements bind.Held.
func (r RetrieveRequest) Holders() []resource.ID { return r.Subjects }

// Retrieve lists the API keys of the given subjects in snap, or the caller's keys when
// the request names no subject.
func (s *Service) Retrieve(
	ctx context.Context,
	snap gorp.Snapshot,
	req RetrieveRequest,
) (RetrieveResponse, error) {
	subjects := req.Subjects
	if len(subjects) == 0 {
		subjects = []resource.ID{apiauth.GetSubject(ctx)}
	}
	var keys []apikey.APIKey
	if err := s.apiKey.NewRetrieve().
		Where(apikey.MatchSubjects(subjects...)).
		Entries(&keys).
		Exec(ctx, snap); err != nil {
		return RetrieveResponse{}, err
	}
	return RetrieveResponse{
		Keys: lo.Map(keys, func(k apikey.APIKey, _ int) APIKey {
			return apiKey(k)
		}),
	}, nil
}

// DeleteRequest names API keys to delete.
type DeleteRequest struct {
	// Keys are the API keys to delete.
	Keys []apikey.Key `json:"keys"`
}

// Delete deletes the given API keys and ends the sessions they opened. Unknown keys are
// ignored.
func (s *Service) Delete(
	ctx context.Context,
	tx gorp.Tx,
	req DeleteRequest,
) (struct{}, error) {
	var keys []apikey.APIKey
	if err := s.apiKey.NewRetrieve().
		Where(apikey.MatchKeys(req.Keys...)).
		Entries(&keys).
		Exec(ctx, tx); err != nil && !errors.Is(err, query.ErrNotFound) {
		return struct{}{}, err
	}
	stored := lo.Map(keys, func(k apikey.APIKey, _ int) apikey.Key { return k.Key })
	if err := s.apiKey.NewWriter(tx).Delete(ctx, stored...); err != nil {
		return struct{}{}, err
	}
	return struct{}{}, s.auth.NewWriter(tx).RevokeCredential(
		ctx,
		auth.EndReasonRevoked,
		stored...,
	)
}
