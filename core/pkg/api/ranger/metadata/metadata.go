// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package metadata exposes the metadata pairs of ranges to clients of the Core API.
package metadata

import (
	"context"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/ranger"
	"github.com/synnaxlabs/synnax/pkg/service/ranger/metadata"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/validate"
)

type Pair = metadata.Pair

// ServiceConfig is the configuration for the range metadata API service.
type ServiceConfig struct {
	// Metadata stores and retrieves the metadata pairs of ranges.
	//
	// [REQUIRED]
	Metadata *metadata.Service
}

var _ config.Config[ServiceConfig] = ServiceConfig{}

// Override implements config.Config.
func (c ServiceConfig) Override(other ServiceConfig) ServiceConfig {
	c.Metadata = override.Nil(c.Metadata, other.Metadata)
	return c
}

// Validate implements config.Config.
func (c ServiceConfig) Validate() error {
	v := validate.New()
	v.NotNil("metadata", c.Metadata)
	return v.Error()
}

type Service struct {
	metadata *metadata.Service
}

func NewService(cfgs ...ServiceConfig) (*Service, error) {
	cfg, err := config.New(ServiceConfig{}, cfgs...)
	if err != nil {
		return nil, err
	}
	return &Service{
		metadata: cfg.Metadata,
	}, nil
}

type (
	// RetrieveRequest selects the pairs of a range.
	RetrieveRequest struct {
		// Keys are the keys of the pairs. Empty selects every pair of the range.
		Keys  []string   `json:"keys"`
		Range ranger.Key `json:"range"`
	}
	RetrieveResponse struct {
		Pairs []metadata.Pair `json:"pairs"`
	}
)

var _ bind.Named = RetrieveRequest{}

// Named implements bind.Named. It names the range that holds the pairs.
func (r RetrieveRequest) Named() []resource.ID {
	return []resource.ID{ranger.ResourceID(r.Range)}
}

// Retrieve returns the pairs that the request selects. It returns a not-found error
// when a requested key matches no pair.
func (s *Service) Retrieve(
	ctx context.Context,
	snap bind.Snapshot,
	req RetrieveRequest,
) (RetrieveResponse, error) {
	reader := s.metadata.NewReader(snap)
	var (
		pairs []metadata.Pair
		err   error
	)
	if len(req.Keys) == 0 {
		pairs, err = reader.List(ctx, req.Range)
	} else {
		pairs, err = reader.GetMany(ctx, req.Range, req.Keys)
	}
	if err != nil {
		return RetrieveResponse{}, err
	}
	return RetrieveResponse{Pairs: pairs}, nil
}

type (
	CreateRequest struct {
		// Pairs are the pairs to create. Each pair names its own range.
		Pairs []metadata.Pair `json:"pairs"`
		// DispatchKey is stamped onto the create broadcasts so the sender skips its
		// echo.
		DispatchKey string `json:"dispatch_key"`
	}
	CreateResponse struct {
		Pairs []metadata.Pair `json:"pairs"`
	}
)

// Create creates the pairs. It returns a validation error when a pair with the same
// range and key exists. Change the value of a pair with Dispatch.
func (s *Service) Create(
	ctx context.Context,
	tx gorp.Tx,
	req CreateRequest,
) (CreateResponse, error) {
	if err := s.metadata.NewWriter(tx).
		WithDispatchKey(req.DispatchKey).
		Create(ctx, req.Pairs...); err != nil {
		return CreateResponse{}, err
	}
	return CreateResponse{Pairs: req.Pairs}, nil
}

// DispatchRequest carries a sequence of actions to apply to the pair with the Gorp key
// Key.
type DispatchRequest = actions.DispatchRequest[string, metadata.Action]

// DispatchResponse is the response to a dispatch. Its actions are always empty, as the
// Core adds none.
type DispatchResponse = actions.DispatchResponse[metadata.Action]

// Dispatch applies the action sequence to the pair in tx.
func (s *Service) Dispatch(
	ctx context.Context,
	tx gorp.Tx,
	req DispatchRequest,
) (DispatchResponse, error) {
	return actions.NoneAdded[metadata.Action](
		s.metadata.NewWriter(tx).
			WithDispatchKey(req.DispatchKey).
			Apply(ctx, req.Key, req.Actions...),
	)
}

type DeleteRequest struct {
	Keys  []string   `json:"keys"`
	Range ranger.Key `json:"range"`
}

// Delete deletes the pairs with the given keys from the range. A key that matches no
// pair is ignored.
func (s *Service) Delete(
	ctx context.Context,
	tx gorp.Tx,
	req DeleteRequest,
) (struct{}, error) {
	w := s.metadata.NewWriter(tx)
	for _, key := range req.Keys {
		if err := w.Delete(ctx, req.Range, key); err != nil {
			return struct{}{}, err
		}
	}
	return struct{}{}, nil
}
