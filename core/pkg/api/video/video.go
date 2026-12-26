// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package video exposes video views to clients of the Core API.
package video

import (
	"context"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/video"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/validate"
)

// ServiceConfig is the configuration for the video API service.
type ServiceConfig struct {
	// Video stores and retrieves video views.
	//
	// [REQUIRED]
	Video *video.Service
}

var _ config.Config[ServiceConfig] = ServiceConfig{}

// Override implements config.Config.
func (c ServiceConfig) Override(other ServiceConfig) ServiceConfig {
	c.Video = override.Nil(c.Video, other.Video)
	return c
}

// Validate implements config.Config.
func (c ServiceConfig) Validate() error {
	v := validate.New()
	v.NotNil("video", c.Video)
	return v.Error()
}

type Service struct {
	internal *video.Service
}

func NewService(cfgs ...ServiceConfig) (*Service, error) {
	cfg, err := config.New(ServiceConfig{}, cfgs...)
	if err != nil {
		return nil, err
	}
	return &Service{
		internal: cfg.Video,
	}, nil
}

type (
	CreateRequest struct {
		Videos []video.Video `json:"videos"`
		// DispatchKey is stamped onto the create broadcasts so the sender skips its
		// echo.
		DispatchKey string `json:"dispatch_key"`
		// RenameIfTaken gives a video whose name is taken the first free number, such
		// as "Overview (1)". Without it, a taken name fails the create.
		RenameIfTaken bool `json:"rename_if_taken"`
	}
	CreateResponse struct {
		Videos []video.Video `json:"videos"`
	}
)

var _ bind.Returns = CreateResponse{}

// Returned implements bind.Returns.
func (r CreateResponse) Returned() []resource.ID {
	return lo.Map(r.Videos, func(e video.Video, _ int) resource.ID {
		return video.ResourceID(e.Key)
	})
}

// Replay reads back the video views of a create that carried an idempotency key.
func (s *Service) Replay() bind.Replay[CreateResponse, video.Key] {
	return bind.Replay[CreateResponse, video.Key]{
		Index: s.internal.Idempotency(),
		Keys: func(res CreateResponse) []video.Key {
			return lo.Map(
				res.Videos,
				func(e video.Video, _ int) video.Key { return e.Key },
			)
		},
		Retrieve: func(
			ctx context.Context,
			tx gorp.Tx,
			rec gorp.IdempotencyRecord[video.Key],
		) (CreateResponse, error) {
			var res CreateResponse
			if err := s.internal.NewRetrieve().
				Where(video.MatchKeys(rec.Keys...)).
				Entries(&res.Videos).
				Exec(ctx, tx); err != nil {
				return CreateResponse{}, err
			}
			return res, nil
		},
	}
}

// Create creates the video views. It returns an error wrapping validate.ErrValidation
// when a video view with one of their keys exists.
func (s *Service) Create(
	ctx context.Context,
	tx gorp.Tx,
	req CreateRequest,
) (CreateResponse, error) {
	if err := s.internal.NewWriter(tx).
		WithDispatchKey(req.DispatchKey).
		WithRenameIfTaken(req.RenameIfTaken).
		CreateMany(ctx, &req.Videos); err != nil {
		return CreateResponse{}, err
	}
	return CreateResponse{Videos: req.Videos}, nil
}

// DispatchRequest carries an action sequence to apply to a single video view.
type DispatchRequest = actions.DispatchRequest[video.Key, video.Action]

// DispatchResponse carries the actions that the Core added to a dispatch, such as a set
// of the project that a move into a group of another project needs.
type DispatchResponse = actions.DispatchResponse[video.Action]

// Dispatch applies the action sequence to the target video view in tx. Subscribers to
// the video view action signals receive the sequence after the transaction commits.
func (s *Service) Dispatch(
	ctx context.Context,
	tx gorp.Tx,
	req DispatchRequest,
) (DispatchResponse, error) {
	return actions.Added(
		s.internal.NewWriter(tx).
			WithDispatchKey(req.DispatchKey).
			Apply(ctx, req.Key, req.Actions...),
	)
}

var _ bind.Named = RetrieveRequest{}

// Named implements bind.Named. It returns the video views that the top level of Where
// selects by key.
func (r RetrieveRequest) Named() []resource.ID {
	if r.Where == nil {
		return nil
	}
	return bind.Keys(r.Where.Key, video.ResourceID)
}

// Retrieve returns the video views that req selects and that the subject can retrieve.
func (s *Service) Retrieve(
	ctx context.Context,
	snap bind.Snapshot,
	req RetrieveRequest,
) (RetrieveResponse, error) {
	res := RetrieveResponse{Seq: snap.Seq()}
	q, err := ApplyRetrieve(req, s.internal.NewRetrieve().Entries(&res.Videos))
	if err != nil {
		return RetrieveResponse{}, err
	}
	if err = q.Where(bind.Filter(snap, video.Match)).Exec(ctx, snap); err != nil {
		return RetrieveResponse{}, err
	}
	return res, nil
}

type DeleteRequest struct {
	Keys []video.Key `json:"keys"`
}

// Delete deletes the video views with the given keys. A key that matches no video view
// is ignored.
func (s *Service) Delete(
	ctx context.Context,
	tx gorp.Tx,
	req DeleteRequest,
) (struct{}, error) {
	return struct{}{}, s.internal.NewWriter(tx).Delete(ctx, req.Keys...)
}
