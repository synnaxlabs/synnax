// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package impact

import (
	"context"

	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/auth"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	"github.com/synnaxlabs/synnax/pkg/service/project/bundle"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/encoding/zip"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
)

// CopyFiles is the body of the plan or the apply of a copy: the archive of a project in
// "import.zip", as the import of a project takes it, and the params in "params.json",
// since many picks do not fit in a URL. The transport decodes it from a zip archive.
type CopyFiles = zip.Files

// archiveFilename is the name of the archive in CopyFiles.
const archiveFilename = "import.zip"

// copyRequest is the plan or the apply of a copy whose archive is read already.
type copyRequest struct {
	bundle    bundle.Bundle
	retrieves func(resource.ID) bool
}

// readCopy reads the archive of files, the body of a request with params, for the
// subject of ctx.
func (s *Service) readCopy(
	ctx context.Context,
	files CopyFiles,
	params CopyApplyParams,
) (copyRequest, error) {
	if params.Filename == "" {
		return copyRequest{}, validate.PathedError(validate.ErrRequired, "filename")
	}
	archive, ok := files[archiveFilename]
	if !ok {
		return copyRequest{}, errors.Wrapf(
			validate.ErrValidation, "the body holds no %s", archiveFilename,
		)
	}
	var content zip.Files
	if err := zip.Codec.Decode(archive, &content); err != nil {
		return copyRequest{}, err
	}
	rights, err := s.cfg.RBAC.NewEnforcer(s.cfg.DB).Rights(ctx, auth.GetSubject(ctx))
	if err != nil {
		return copyRequest{}, err
	}
	req := copyRequest{retrieves: rights.Allowed(access.ActionRetrieve)}
	if req.bundle, err = s.cfg.Bundle.DecodePicked(
		ctx,
		content,
		params.Filename,
		params.Picks,
		req.retrieves,
		rights.Allows,
	); err != nil {
		return copyRequest{}, err
	}
	req.bundle.RenameIfTaken = params.RenameIfTaken
	req.bundle.Token = params.Token
	return req, nil
}

// CopyPlanHandler returns the route that plans the copy of the project in its body, as
// bundle.Service.Plan plans it. The subject needs no right to write. A device that the
// subject cannot retrieve is not in the plan.
func (s *Service) CopyPlanHandler(
	binder *bind.Service,
) freighter.UnaryHandler[CopyFiles, impact.CopyPlan] {
	plan := bind.DryRun(binder, func(
		ctx context.Context,
		tx gorp.Tx,
		_ rbac.Rights,
		req copyRequest,
	) (impact.CopyPlan, error) {
		res, err := s.cfg.Bundle.Plan(ctx, tx, req.bundle)
		return res, redactUnit(ctx, err, req.retrieves)
	})
	return func(ctx context.Context, files CopyFiles) (impact.CopyPlan, error) {
		params, err := decodeParams[CopyPlanParams](files[paramsFilename])
		if err != nil {
			return impact.CopyPlan{}, err
		}
		req, err := s.readCopy(ctx, files, CopyApplyParams{CopyPlanParams: params})
		if err != nil {
			return impact.CopyPlan{}, err
		}
		return plan(ctx, req)
	}
}

// CopyApplyHandler returns the route that makes a project from its body, as
// bundle.Service.Import makes it. The subject needs what bind.Write checks, which for a
// device that a file matches is update on that device.
func (s *Service) CopyApplyHandler(
	binder *bind.Service,
) freighter.UnaryHandler[CopyFiles, CopyApplyResponse] {
	apply := bind.Write(binder, func(
		ctx context.Context,
		tx gorp.Tx,
		req copyRequest,
	) (CopyApplyResponse, error) {
		made, err := s.cfg.Bundle.Import(ctx, tx, req.bundle)
		if err != nil {
			return CopyApplyResponse{}, redactUnit(ctx, err, req.retrieves)
		}
		return CopyApplyResponse{Project: made}, nil
	})
	return func(ctx context.Context, files CopyFiles) (CopyApplyResponse, error) {
		params, err := decodeParams[CopyApplyParams](files[paramsFilename])
		if err != nil {
			return CopyApplyResponse{}, err
		}
		req, err := s.readCopy(ctx, files, params)
		if err != nil {
			return CopyApplyResponse{}, err
		}
		return apply(ctx, req)
	}
}
