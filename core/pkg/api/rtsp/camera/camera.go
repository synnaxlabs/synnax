// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package camera serves the RTSP camera routes.
package camera

import (
	"context"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/rtsp/camera"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/validate"
)

// ServiceConfig is the configuration for the RTSP camera API service.
type ServiceConfig struct {
	// Camera stores and retrieves cameras.
	//
	// [REQUIRED]
	Camera *camera.Service
	// Status retrieves camera statuses.
	//
	// [REQUIRED]
	Status *status.Service
}

var _ config.Config[ServiceConfig] = ServiceConfig{}

// Override implements config.Config.
func (c ServiceConfig) Override(other ServiceConfig) ServiceConfig {
	c.Camera = override.Nil(c.Camera, other.Camera)
	c.Status = override.Nil(c.Status, other.Status)
	return c
}

// Validate implements config.Config.
func (c ServiceConfig) Validate() error {
	v := validate.New()
	v.NotNil("camera", c.Camera)
	v.NotNil("status", c.Status)
	return v.Error()
}

// Service serves the RTSP camera routes.
type Service struct {
	cfg ServiceConfig
}

// NewService returns a Service. It returns a validation error when the configuration
// is invalid.
func NewService(cfgs ...ServiceConfig) (*Service, error) {
	cfg, err := config.New(ServiceConfig{}, cfgs...)
	if err != nil {
		return nil, err
	}
	return &Service{cfg: cfg}, nil
}

type (
	// CreateRequest carries the cameras to create.
	CreateRequest struct {
		// Cameras are the cameras to store. A nil key mints a new one.
		Cameras []camera.Camera `json:"cameras" msgpack:"cameras"`
		// DispatchKey is stamped onto the create broadcasts so the sender skips its
		// echo.
		DispatchKey string `json:"dispatch_key" msgpack:"dispatch_key"`
		// RenameIfTaken gives a camera whose name is taken the first free number, such
		// as "PLC (1)". Without it, a taken name fails the create.
		RenameIfTaken bool `json:"rename_if_taken" msgpack:"rename_if_taken"`
	}
	// CreateResponse carries the created cameras with their keys.
	CreateResponse struct {
		// Cameras are the stored cameras, without their statuses.
		Cameras []camera.Camera `json:"cameras" msgpack:"cameras"`
	}
)

var _ bind.Returns = CreateResponse{}

// Returned implements bind.Returns.
func (r CreateResponse) Returned() []resource.ID {
	return lo.Map(r.Cameras, func(e camera.Camera, _ int) resource.ID {
		return camera.ResourceID(e.Key)
	})
}

// Replay reads back the RTSP cameras of a create that carried an idempotency key.
func (s *Service) Replay() bind.Replay[CreateResponse, camera.Key] {
	return bind.Replay[CreateResponse, camera.Key]{
		Index: s.cfg.Camera.Idempotency(),
		Keys: func(res CreateResponse) []camera.Key {
			return lo.Map(
				res.Cameras,
				func(e camera.Camera, _ int) camera.Key { return e.Key },
			)
		},
		Retrieve: func(
			ctx context.Context,
			tx gorp.Tx,
			rec gorp.IdempotencyRecord[camera.Key],
		) (CreateResponse, error) {
			var res CreateResponse
			if err := s.cfg.Camera.NewRetrieve().
				Where(camera.MatchKeys(rec.Keys...)).
				Entries(&res.Cameras).
				Exec(ctx, tx); err != nil {
				return CreateResponse{}, err
			}
			for i := range res.Cameras {
				res.Cameras[i].Status = nil
			}
			return res, nil
		},
	}
}

// Create stores the given cameras.
func (s *Service) Create(
	ctx context.Context,
	tx gorp.Tx,
	req CreateRequest,
) (CreateResponse, error) {
	w := s.cfg.Camera.NewWriter(tx).
		WithDispatchKey(req.DispatchKey).
		WithRenameIfTaken(req.RenameIfTaken)
	for i := range req.Cameras {
		req.Cameras[i].Status = nil
		if err := w.Create(ctx, &req.Cameras[i]); err != nil {
			return CreateResponse{}, err
		}
	}
	return CreateResponse{Cameras: req.Cameras}, nil
}

// DispatchRequest carries an action sequence to apply to one camera.
type DispatchRequest = actions.DispatchRequest[camera.Key, camera.Action]

// Dispatch applies the action sequence to the camera atomically. Subscribers to
// sy_rtsp_camera_action_set receive the sequence after the transaction commits.
func (s *Service) Dispatch(
	ctx context.Context,
	tx gorp.Tx,
	req DispatchRequest,
) (struct{}, error) {
	return struct{}{}, s.cfg.Camera.NewWriter(tx).
		WithDispatchKey(req.DispatchKey).
		Apply(ctx, req.Key, req.Actions...)
}

// DeleteRequest carries the keys of the cameras to delete.
type DeleteRequest struct {
	// Keys selects the cameras to delete.
	Keys []camera.Key `json:"keys" msgpack:"keys"`
}

// Delete removes the given cameras with their statuses.
func (s *Service) Delete(
	ctx context.Context,
	tx gorp.Tx,
	req DeleteRequest,
) (struct{}, error) {
	return struct{}{}, s.cfg.Camera.NewWriter(tx).Delete(ctx, req.Keys...)
}

var _ bind.Named = RetrieveRequest{}

// Named implements bind.Named. It returns the cameras that the top level of Where
// selects by key.
func (r RetrieveRequest) Named() []resource.ID {
	if r.Where == nil {
		return nil
	}
	return bind.Keys(r.Where.Key, camera.ResourceID)
}

// Retrieve returns the cameras that req selects and that the subject can retrieve.
func (s *Service) Retrieve(
	ctx context.Context,
	snap bind.Snapshot,
	req RetrieveRequest,
) (RetrieveResponse, error) {
	res := RetrieveResponse{Seq: snap.Seq()}
	q, err := ApplyRetrieve(req, s.cfg.Camera.NewRetrieve().Entries(&res.Cameras))
	if err != nil {
		return RetrieveResponse{}, err
	}
	if err := q.Where(bind.Filter(snap, camera.Match)).Exec(ctx, snap); err != nil {
		return RetrieveResponse{}, err
	}
	if !req.IncludeStatus {
		return res, nil
	}
	ids := lo.Map(res.Cameras, func(srv camera.Camera, _ int) resource.ID {
		return srv.ResourceID()
	})
	statuses, err := s.cfg.Status.Join[camera.StatusDetails](ctx, snap, ids)
	if err != nil {
		return RetrieveResponse{}, err
	}
	for i, st := range statuses {
		res.Cameras[i].Status = st
	}
	return res, nil
}
