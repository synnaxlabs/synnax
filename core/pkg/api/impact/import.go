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
	"encoding/json/v2"
	"io"

	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/imex/session"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/errors"
	xhttp "github.com/synnaxlabs/x/http"
	"github.com/synnaxlabs/x/validate"
)

// ImportFile is the body of an import plan or apply: the file, as the import route
// takes it.
type ImportFile []byte

// FileDecoder decodes the body of an import plan or apply into an ImportFile, which
// keeps the bytes of the file.
var FileDecoder xhttp.Decoder = fileDecoder{}

type fileDecoder struct{}

// ContentType implements xhttp.Decoder. The file is JSON, as the import route takes it.
func (fileDecoder) ContentType() string { return imex.Codec.ContentType() }

// Decode implements xhttp.Decoder.
func (fileDecoder) Decode(data []byte, value any) error {
	f, ok := value.(*ImportFile)
	if !ok {
		return errors.Newf("cannot decode a file into %T", value)
	}
	*f = data
	return nil
}

// DecodeStream implements xhttp.Decoder.
func (d fileDecoder) DecodeStream(r io.Reader, value any) error {
	data, err := io.ReadAll(r)
	if err != nil {
		return err
	}
	return d.Decode(data, value)
}

// importRequest is the plan or apply of the import of file with params.
type importRequest struct {
	file   ImportFile
	params ImportApplyParams
}

// Named implements bind.Named: the subject needs retrieve on the parent and the group.
func (r importRequest) Named() []resource.ID {
	var ids []resource.ID
	// importOf refuses a parent with an empty key for every subject.
	if p := r.params.Parent; p != nil && p.Key != "" {
		ids = append(ids, *p)
	}
	if r.params.Group != nil {
		ids = append(ids, group.ResourceID(*r.params.Group))
	}
	return ids
}

// paramsOf returns the params of an upload request, which travel as JSON in the
// "params" request param. Missing params, or params that are not JSON, fail with a
// validation error.
func paramsOf[P interface{ Validate() error }](ctx context.Context) (P, error) {
	v, _ := freighter.MDFromContext(ctx).Get("params")
	s, _ := v.(string)
	return decodeParams[P]([]byte(s))
}

// decodeParams returns the params in text. It fails as paramsOf fails.
func decodeParams[P interface{ Validate() error }](text []byte) (P, error) {
	var zero, params P
	if len(text) == 0 {
		return zero, validate.PathedError(validate.ErrRequired, "params")
	}
	if err := json.Unmarshal(text, &params); err != nil {
		return zero, validate.PathedError(
			errors.Wrapf(validate.ErrValidation, "invalid params: %v", err),
			"params",
		)
	}
	if err := params.Validate(); err != nil {
		return zero, err
	}
	return params, nil
}

// importOf returns the file of req to import with rights. An empty filename, or a
// parent with an empty key, fails with a validation error.
func importOf(req importRequest, rights rbac.Rights) (session.File, error) {
	if req.params.Filename == "" {
		return session.File{}, validate.PathedError(validate.ErrRequired, "filename")
	}
	opts := imex.ImportOptions{
		Filename:      req.params.Filename,
		Group:         req.params.Group,
		RenameIfTaken: req.params.RenameIfTaken,
		Retrievable:   rights.Allowed(access.ActionRetrieve),
		Allows:        rights.Allows,
	}
	if p := req.params.Parent; p != nil {
		if p.Key == "" {
			return session.File{}, validate.PathedError(
				errors.Wrap(validate.ErrValidation, "must carry a non-empty key"),
				"parent",
			)
		}
		opts.Parent = *p
	}
	return session.File{Text: string(req.file), Options: opts}, nil
}

// planImport returns the plan of req as snap sees it, with no access check on its
// entries. Picks fail as parsePicks fails them by what rights can retrieve.
func (s *Service) planImport(
	ctx context.Context,
	snap gorp.Snapshot,
	rights rbac.Rights,
	req importRequest,
) (impact.Plan, error) {
	picks, err := parsePicks(
		ctx, req.params.Picks, rights.Allowed(access.ActionRetrieve),
	)
	if err != nil {
		return impact.Plan{}, err
	}
	f, err := importOf(req, rights)
	if err != nil {
		return impact.Plan{}, err
	}
	opts := impact.PlanOptions{Picks: picks}
	return session.PlanImport(
		ctx,
		s.cfg.ImEx,
		s.cfg.Channel,
		s.cfg.Resource,
		snap,
		f,
		opts,
	)
}

// ImportPlanHandler returns the route that plans the import of the file of its body
// with its params, as session.PlanImport plans it, under the import type. As the plan
// route does, it refuses an import into a parent or a group that the subject cannot
// retrieve before it plans. A pick on a record that the subject cannot retrieve, and a
// plan with an entry whose record it cannot read, fail with a denial that names no
// record, so a denial does not show which keys hold a channel.
func (s *Service) ImportPlanHandler(
	binder *bind.Service,
) freighter.UnaryHandler[ImportFile, Response] {
	plan := bind.Read(binder, func(
		ctx context.Context,
		snap bind.Snapshot,
		req importRequest,
	) (Response, error) {
		p, err := s.planImport(ctx, snap, snap.Rights(), req)
		if err != nil {
			return Response{}, err
		}
		if err = s.refuseEntries(ctx, snap, p, snap.Allowed); err != nil {
			return Response{}, err
		}
		return Response{Variant: ImportResponse{Plan: p}}, nil
	})
	return func(ctx context.Context, file ImportFile) (Response, error) {
		params, err := paramsOf[ImportPlanParams](ctx)
		if err != nil {
			return Response{}, err
		}
		return plan(ctx, importRequest{
			file:   file,
			params: ImportApplyParams{ImportPlanParams: params},
		})
	}
}

// ImportApplyHandler returns the route that imports the file of its body with its
// params, as session.ApplyImport imports it, and returns the plan under the import
// type, with the record that the import made. As the apply route does, it refuses an
// import into a parent or a group that the subject cannot retrieve, and with a token or
// picks, it refuses as the plan route does before it checks the token or writes.
func (s *Service) ImportApplyHandler(
	binder *bind.Service,
) freighter.UnaryHandler[ImportFile, Response] {
	return func(ctx context.Context, file ImportFile) (Response, error) {
		params, err := paramsOf[ImportApplyParams](ctx)
		if err != nil {
			return Response{}, err
		}
		var visible bind.Retrievable
		apply := bind.WriteRights(binder, func(
			ctx context.Context,
			tx gorp.Tx,
			rights rbac.Rights,
			req importRequest,
		) (Response, error) {
			allowed := rights.Allowed(access.ActionRetrieve)
			visible = allowed
			if req.params.Token != "" || len(req.params.Picks) > 0 {
				p, err := s.planImport(ctx, tx, rights, req)
				if err != nil {
					return Response{}, err
				}
				if err = s.refuseEntries(ctx, tx, p, allowed); err != nil {
					return Response{}, err
				}
			}
			picks, err := parsePicks(ctx, req.params.Picks, allowed)
			if err != nil {
				return Response{}, err
			}
			f, err := importOf(req, rights)
			if err != nil {
				return Response{}, err
			}
			opts := impact.ApplyOptions{Token: req.params.Token, Picks: picks}
			p, err := session.ApplyImport(
				ctx,
				s.cfg.ImEx,
				s.cfg.Channel,
				s.cfg.Resource,
				s.cfg.Status,
				s.cfg.Instrumentation,
				tx,
				f,
				opts,
			)
			if err != nil {
				return Response{}, err
			}
			return Response{Variant: ImportResponse{Plan: p}}, nil
		})
		res, err := apply(ctx, importRequest{file: file, params: params})
		if err != nil {
			return Response{}, bind.Redact(err, visible)
		}
		return res, nil
	}
}
