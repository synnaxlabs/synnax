// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package arc

import (
	"context"
	"strconv"

	"github.com/synnaxlabs/gorp"
	apidirectory "github.com/synnaxlabs/synnax/pkg/api/arc/directory"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/arc/directory"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
)

// RetrieveDirectories returns the Arc directories that req selects and that the subject
// can retrieve.
func (s *Service) RetrieveDirectories(
	ctx context.Context,
	snap bind.Snapshot,
	req apidirectory.RetrieveRequest,
) (apidirectory.RetrieveResponse, error) {
	res := apidirectory.RetrieveResponse{Seq: snap.Seq()}
	q, err := apidirectory.ApplyRetrieve(
		req,
		s.internal.NewDirectoryRetrieve().Entries(&res.Directories),
	)
	if err != nil {
		return apidirectory.RetrieveResponse{}, err
	}
	if err = q.Where(bind.Filter(snap, directory.Match)).Exec(ctx, snap); err != nil {
		return apidirectory.RetrieveResponse{}, err
	}
	return res, nil
}

type (
	// CreateDirectoryRequest holds the directories to create. Each directory names the
	// directory that holds it in Parent. A directory with a zero key gets a new one.
	CreateDirectoryRequest struct {
		Directories []directory.Directory `json:"directories"`
	}
	// CreateDirectoryResponse carries the created directories with their keys.
	CreateDirectoryResponse struct {
		Directories []directory.Directory `json:"directories"`
	}
)

// CreateDirectory creates the directories, in order, so a directory may go in one
// created before it. It returns an error wrapping validate.ErrValidation when the
// request holds no directories, a directory has no parent, or its parent refuses its
// name. The path of an error of one directory holds its position in the request.
func (s *Service) CreateDirectory(
	ctx context.Context,
	tx gorp.Tx,
	req CreateDirectoryRequest,
) (CreateDirectoryResponse, error) {
	if len(req.Directories) == 0 {
		return CreateDirectoryResponse{}, validate.PathedError(
			validate.ErrRequired, "directories",
		)
	}
	w := s.internal.NewWriter(tx)
	for i := range req.Directories {
		d := &req.Directories[i]
		if d.Parent == nil {
			return CreateDirectoryResponse{}, validate.PathedError(
				validate.ErrRequired, "directories", strconv.Itoa(i), "parent",
			)
		}
		err := w.CreateDirectory(ctx, d, *d.Parent)
		if errors.Is(err, validate.ErrValidation) {
			return CreateDirectoryResponse{}, validate.PathedError(
				err, "directories", strconv.Itoa(i),
			)
		}
		if err != nil {
			return CreateDirectoryResponse{}, err
		}
	}
	return CreateDirectoryResponse(req), nil
}

// DispatchDirectoryRequest carries a sequence of actions to apply to one directory.
type DispatchDirectoryRequest = actions.DispatchRequest[directory.Key, directory.Action]

// DispatchDirectoryResponse is the response to a directory dispatch. Its actions are
// always empty, as the Core broadcasts the actions that it adds.
type DispatchDirectoryResponse = actions.DispatchResponse[directory.Action]

// DispatchDirectory applies the action sequence to the directory in tx.
func (s *Service) DispatchDirectory(
	ctx context.Context,
	tx gorp.Tx,
	req DispatchDirectoryRequest,
) (DispatchDirectoryResponse, error) {
	return actions.NoneAdded[directory.Action](
		s.internal.NewWriter(tx).
			WithDispatchKey(req.DispatchKey).
			ApplyDirectory(ctx, req.Key, req.Actions...),
	)
}

// DeleteDirectoryRequest deletes the directories with Keys.
type DeleteDirectoryRequest struct {
	Keys []directory.Key `json:"keys"`
}

// DeleteDirectory deletes empty directories.
func (s *Service) DeleteDirectory(
	ctx context.Context,
	tx gorp.Tx,
	req DeleteDirectoryRequest,
) (struct{}, error) {
	return struct{}{}, s.internal.NewWriter(tx).DeleteDirectory(ctx, req.Keys...)
}
