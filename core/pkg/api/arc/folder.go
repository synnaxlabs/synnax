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
	apifolder "github.com/synnaxlabs/synnax/pkg/api/arc/folder"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/arc/folder"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
)

// RetrieveFolders returns the Arc folders that req selects and that the subject
// can retrieve.
func (s *Service) RetrieveFolders(
	ctx context.Context,
	snap bind.Snapshot,
	req apifolder.RetrieveRequest,
) (apifolder.RetrieveResponse, error) {
	res := apifolder.RetrieveResponse{Seq: snap.Seq()}
	q, err := apifolder.ApplyRetrieve(
		req,
		s.internal.NewFolderRetrieve().Entries(&res.Folders),
	)
	if err != nil {
		return apifolder.RetrieveResponse{}, err
	}
	if err = q.Where(bind.Filter(snap, folder.Match)).Exec(ctx, snap); err != nil {
		return apifolder.RetrieveResponse{}, err
	}
	return res, nil
}

type (
	// CreateFolderRequest holds the folders to create. Each folder names the
	// folder that holds it in Parent. A folder with a zero key gets a new one.
	CreateFolderRequest struct {
		Folders []folder.Folder `json:"folders"`
	}
	// CreateFolderResponse carries the created folders with their keys.
	CreateFolderResponse struct {
		Folders []folder.Folder `json:"folders"`
	}
)

// CreateFolder creates the folders, in order, so a folder may go in one
// created before it. It returns an error wrapping validate.ErrValidation when the
// request holds no folders, a folder has no parent, or its parent refuses its name. The
// path of an error of one folder holds its position in the request.
func (s *Service) CreateFolder(
	ctx context.Context,
	tx gorp.Tx,
	req CreateFolderRequest,
) (CreateFolderResponse, error) {
	if len(req.Folders) == 0 {
		return CreateFolderResponse{}, validate.PathedError(
			validate.ErrRequired, "folders",
		)
	}
	w := s.internal.NewWriter(tx)
	for i := range req.Folders {
		d := &req.Folders[i]
		if d.Parent == nil {
			return CreateFolderResponse{}, validate.PathedError(
				validate.ErrRequired, "folders", strconv.Itoa(i), "parent",
			)
		}
		err := w.CreateFolder(ctx, d, *d.Parent)
		if errors.Is(err, validate.ErrValidation) {
			return CreateFolderResponse{}, validate.PathedError(
				err, "folders", strconv.Itoa(i),
			)
		}
		if err != nil {
			return CreateFolderResponse{}, err
		}
	}
	return CreateFolderResponse(req), nil
}

// DispatchFolderRequest carries a sequence of actions to apply to one folder.
type DispatchFolderRequest = actions.DispatchRequest[folder.Key, folder.Action]

// DispatchFolderResponse is the response to a folder dispatch. Its actions are
// always empty, as the Core broadcasts the actions that it adds.
type DispatchFolderResponse = actions.DispatchResponse[folder.Action]

// DispatchFolder applies the action sequence to the folder in tx.
func (s *Service) DispatchFolder(
	ctx context.Context,
	tx gorp.Tx,
	req DispatchFolderRequest,
) (DispatchFolderResponse, error) {
	return actions.NoneAdded[folder.Action](
		s.internal.NewWriter(tx).
			WithDispatchKey(req.DispatchKey).
			ApplyFolder(ctx, req.Key, req.Actions...),
	)
}

// DeleteFolderRequest deletes the folders with Keys.
type DeleteFolderRequest struct {
	Keys []folder.Key `json:"keys"`
}

// DeleteFolder deletes empty folders.
func (s *Service) DeleteFolder(
	ctx context.Context,
	tx gorp.Tx,
	req DeleteFolderRequest,
) (struct{}, error) {
	return struct{}{}, s.internal.NewWriter(tx).DeleteFolder(ctx, req.Keys...)
}
