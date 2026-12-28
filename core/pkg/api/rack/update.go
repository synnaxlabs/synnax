// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package rack

import (
	"context"
	"uuid"

	"github.com/synnaxlabs/synnax/pkg/api/bind"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/rack/update"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
)

type (
	// RequestUpdateRequest asks the Driver of a rack to update or to restart.
	RequestUpdateRequest struct {
		// Key is the key of the rack.
		Key rack.Key `json:"key"`
		// Version is the release to start. The release that the Driver has restarts it.
		Version string `json:"version"`
		// Tasks are the keys of the running tasks that the person agreed to stop. The
		// Driver refuses when any other task runs.
		Tasks []uuid.UUID `json:"tasks"`
	}
	// RetrieveUpdateRequest is a request for the state of the update of a Driver.
	RetrieveUpdateRequest struct {
		// Key is the key of the rack.
		Key rack.Key `json:"key"`
	}
	// RetrieveUpdateResponse holds the state of the update of a Driver.
	RetrieveUpdateResponse struct {
		// State is what the Core knows.
		State update.State `json:"state"`
	}
)

var (
	errUpdateSubject = errors.Wrap(
		access.ErrDenied,
		"only a rack can check for its update",
	)
	errUpdateEmbedded = errors.Wrap(
		validate.ErrValidation,
		"an embedded Driver updates with its Core",
	)
)

// CheckUpdate records the update check of the rack that calls it, and returns the
// answer to its Driver. Any other subject, a narrowed session of a rack included, gets
// an error
// that wraps access.ErrDenied. An embedded rack gets a validation error.
func (s *Service) CheckUpdate(
	ctx context.Context,
	snap bind.Snapshot,
	check update.Check,
) (update.Answer, error) {
	key, err := s.callingRack(ctx, snap, errUpdateSubject, errUpdateEmbedded)
	if err != nil {
		return update.Answer{}, err
	}
	return s.update.Check(key, check), nil
}

// RequestUpdate asks the Driver of a rack to update or to restart. It needs update on
// the rack. It returns query.ErrNotFound when the rack does not exist, and a validation
// error for an embedded rack and for a Driver that cannot do it now.
func (s *Service) RequestUpdate(
	ctx context.Context,
	snap bind.Snapshot,
	req RequestUpdateRequest,
) (struct{}, error) {
	if err := s.checkUpdatable(ctx, snap, req.Key, errUpdateEmbedded); err != nil {
		return struct{}{}, err
	}
	return struct{}{}, s.update.Request(req.Key, update.Request{
		Key:     uuid.New(),
		Version: req.Version,
		Tasks:   req.Tasks,
	})
}

// RetrieveUpdate returns what the Core knows about the update of the Driver of a rack.
// It needs update on the rack. It returns query.ErrNotFound when the rack does not
// exist, and a validation error for an embedded rack.
func (s *Service) RetrieveUpdate(
	ctx context.Context,
	snap bind.Snapshot,
	req RetrieveUpdateRequest,
) (RetrieveUpdateResponse, error) {
	if err := s.checkUpdatable(ctx, snap, req.Key, errUpdateEmbedded); err != nil {
		return RetrieveUpdateResponse{}, err
	}
	return RetrieveUpdateResponse{State: s.update.Retrieve(req.Key)}, nil
}
