// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package project exposes Console projects to clients of the Core API. Clients also
// import and export projects through it.
package project

import (
	"cmp"
	"context"
	"encoding/json/v2"

	"github.com/samber/lo"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/auth"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	"github.com/synnaxlabs/synnax/pkg/api/imex"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/project/bundle"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/encoding/zip"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/validate"
)

// Carriers returns the tables of the records that take the records placed in them into
// their own project, as bind.ServiceConfig.Carriers maps them.
func Carriers() map[string]string {
	return map[string]string{
		string(resource.TypeNIChassis):      string(resource.TypeProject),
		string(resource.TypeEtherCATMaster): string(resource.TypeProject),
	}
}

// ServiceConfig is the configuration for the project API service.
type ServiceConfig struct {
	// Project stores and retrieves projects.
	//
	// [REQUIRED]
	Project *project.Service
	// Bundle exports a project as files, and imports such files.
	//
	// [REQUIRED]
	Bundle *bundle.Service
	// DB is the store that an import's access check reads to find the records that its
	// subject can retrieve.
	//
	// [REQUIRED]
	DB *gorp.DB
	// RBAC decides which records the subject of an import can retrieve, so a path
	// through a record it cannot retrieve resolves to nothing.
	//
	// [REQUIRED]
	RBAC *rbac.Service
}

var _ config.Config[ServiceConfig] = ServiceConfig{}

// Override implements config.Config.
func (c ServiceConfig) Override(other ServiceConfig) ServiceConfig {
	c.Project = override.Nil(c.Project, other.Project)
	c.Bundle = override.Nil(c.Bundle, other.Bundle)
	c.DB = override.Nil(c.DB, other.DB)
	c.RBAC = override.Nil(c.RBAC, other.RBAC)
	return c
}

// Validate implements config.Config.
func (c ServiceConfig) Validate() error {
	v := validate.New()
	v.NotNil("project", c.Project)
	v.NotNil("bundle", c.Bundle)
	v.NotNil("db", c.DB)
	v.NotNil("rbac", c.RBAC)
	return v.Error()
}

type Service struct {
	internal *project.Service
	bundle   *bundle.Service
	db       *gorp.DB
	rbac     *rbac.Service
}

func NewService(cfgs ...ServiceConfig) (*Service, error) {
	cfg, err := config.New(ServiceConfig{}, cfgs...)
	if err != nil {
		return nil, err
	}
	return &Service{
		internal: cfg.Project,
		bundle:   cfg.Bundle,
		db:       cfg.DB,
		rbac:     cfg.RBAC,
	}, nil
}

type (
	CreateRequest struct {
		Projects []project.Project `json:"projects"`
		// DispatchKey is stamped onto the create broadcasts so the sender skips its
		// echo.
		DispatchKey string `json:"dispatch_key"`
		// RenameIfTaken gives a project whose name is taken the first free number, such
		// as "Overview (1)". Without it, a taken name fails the create.
		RenameIfTaken bool `json:"rename_if_taken"`
	}
	CreateResponse struct {
		Projects []project.Project `json:"projects"`
	}
)

var _ bind.Returns = CreateResponse{}

// Returned implements bind.Returns.
func (r CreateResponse) Returned() []resource.ID {
	return lo.Map(r.Projects, func(e project.Project, _ int) resource.ID {
		return project.ResourceID(e.Key)
	})
}

// Replay reads back the projects of a create that carried an idempotency key.
func (s *Service) Replay() bind.Replay[CreateResponse, project.Key] {
	return bind.Replay[CreateResponse, project.Key]{
		Index: s.internal.Idempotency(),
		Keys: func(res CreateResponse) []project.Key {
			return lo.Map(
				res.Projects,
				func(e project.Project, _ int) project.Key { return e.Key },
			)
		},
		Retrieve: func(
			ctx context.Context,
			tx gorp.Tx,
			rec gorp.IdempotencyRecord[project.Key],
		) (CreateResponse, error) {
			var res CreateResponse
			if err := s.internal.NewRetrieve().
				Where(project.MatchKeys(rec.Keys...)).
				Entries(&res.Projects).
				Exec(ctx, tx); err != nil {
				return CreateResponse{}, err
			}
			return res, nil
		},
	}
}

// Create creates the projects. It returns an error wrapping validate.ErrValidation when
// a project with one of their keys exists.
func (s *Service) Create(
	ctx context.Context,
	tx gorp.Tx,
	req CreateRequest,
) (CreateResponse, error) {
	if err := s.internal.NewWriter(tx).
		WithDispatchKey(req.DispatchKey).
		WithRenameIfTaken(req.RenameIfTaken).
		CreateMany(ctx, &req.Projects); err != nil {
		return CreateResponse{}, err
	}
	return CreateResponse{Projects: req.Projects}, nil
}

// DispatchRequest carries an action sequence to apply to a single project.
type DispatchRequest = actions.DispatchRequest[project.Key, project.Action]

// DispatchResponse is the response to a dispatch. Its actions are always empty, as
// the Core adds none.
type DispatchResponse = actions.DispatchResponse[project.Action]

// Dispatch applies the action sequence to the target project atomically. Subscribers to
// the project action signals receive the sequence after the transaction commits.
func (s *Service) Dispatch(
	ctx context.Context,
	tx gorp.Tx,
	req DispatchRequest,
) (DispatchResponse, error) {
	return actions.NoneAdded[project.Action](
		s.internal.NewWriter(tx).
			WithDispatchKey(req.DispatchKey).
			Apply(ctx, req.Key, req.Actions...),
	)
}

var _ bind.Named = RetrieveRequest{}

// Named implements bind.Named. It returns the projects that the top level of Where
// selects by key.
func (r RetrieveRequest) Named() []resource.ID {
	if r.Where == nil {
		return nil
	}
	return bind.Keys(r.Where.Key, project.ResourceID)
}

// Retrieve returns the projects that req selects and that the subject can retrieve.
func (s *Service) Retrieve(
	ctx context.Context,
	snap bind.Snapshot,
	req RetrieveRequest,
) (RetrieveResponse, error) {
	res := RetrieveResponse{Seq: snap.Seq()}
	q, err := ApplyRetrieve(req, s.internal.NewRetrieve().Entries(&res.Projects))
	if err != nil {
		return RetrieveResponse{}, err
	}
	if err = q.Where(bind.Filter(snap, project.Match)).Exec(ctx, snap); err != nil {
		return RetrieveResponse{}, err
	}
	return res, nil
}

type (
	// ExportRequest names the project to export.
	ExportRequest struct {
		// Key identifies the project to export.
		Key project.Key `json:"key"`
		// Encoding names the serialization member files are written in. "JSON" is the
		// only supported value.
		Encoding string `json:"encoding"`
	}
	// ExportResponse holds the files of the project by their paths. The HTTP transport
	// encodes it as a zip archive.
	ExportResponse = zip.Files
)

var _ bind.Named = ExportRequest{}

// Named implements bind.Named.
func (r ExportRequest) Named() []resource.ID {
	return []resource.ID{project.ResourceID(r.Key)}
}

// Export exports the project as a tree of files, with each global record that it uses.
// It requires retrieve access on every record and folder in the files, and on every
// other record that the read of one needs, such as a channel of a calculation. A denial
// on such an other record does not name it.
func (s *Service) Export(
	ctx context.Context,
	snap bind.Snapshot,
	req ExportRequest,
) (ExportResponse, error) {
	encoder, err := imex.ResolveEncoding(req.Encoding)
	if err != nil {
		return nil, err
	}
	files, err := s.bundle.Export(ctx, snap, req.Key, encoder, snap.Allowed)
	if denied, ok := errors.AsType[resource.DeniedError](err); ok {
		err = snap.Enforce(denied.Refused)
		if denied.Refused != denied.ID {
			err = bind.Redact(err, snap.Allowed)
		}
	}
	if err != nil {
		return nil, err
	}
	return files, nil
}

type (
	// ImportRequest holds the files of an exported project by their paths. The HTTP
	// transport decodes it from a zip archive.
	ImportRequest = zip.Files
	// ImportResponse carries the project the import created.
	ImportResponse struct {
		// Project is the created project holding the imported resources.
		Project project.Project `json:"project"`
	}
)

// PrepareImport decodes the files in req, a tree or an older bundle, for the records
// that the subject can retrieve. It returns a validation error for missing params,
// invalid files, or a bundle with a channel path that matches no such channel.
func (s *Service) PrepareImport(
	ctx context.Context,
	req ImportRequest,
) (bundle.Bundle, error) {
	params, err := parseImportParams(ctx)
	if err != nil {
		return bundle.Bundle{}, err
	}
	rights, err := s.rbac.NewEnforcer(s.db).Rights(ctx, auth.GetSubject(ctx))
	if err != nil {
		return bundle.Bundle{}, err
	}
	b, err := s.bundle.Decode(
		ctx,
		req,
		params.Filename,
		rights.Allowed(access.ActionRetrieve),
		rights.Allows,
	)
	if err != nil {
		return bundle.Bundle{}, err
	}
	b.RenameIfTaken = params.RenameIfTaken
	return b, nil
}

// Import makes a new project from the files that PrepareImport decoded. It returns a
// validation error when the files name a channel that the subject cannot retrieve.
func (s *Service) Import(
	ctx context.Context,
	tx gorp.Tx,
	_ ImportRequest,
	b bundle.Bundle,
) (ImportResponse, error) {
	p, err := s.bundle.Import(ctx, tx, b)
	if err != nil {
		return ImportResponse{}, err
	}
	return ImportResponse{Project: p}, nil
}

type importParams struct {
	// Filename is the name of the uploaded archive or picked directory, e.g.
	// "Test Stand 12.zip". Its extension-stripped form names the project when the
	// bundle carries no name.
	Filename string `json:"filename"`
	// LegacyFilename is the key that clients before v0.63 send for Filename.
	//
	// Deprecated: remove in v0.64.
	LegacyFilename string `json:"file_name"`
	// RenameIfTaken gives the project the first free number, such as "Stand 4 (1)",
	// when another project holds its name. Without it, a taken name fails the import.
	RenameIfTaken bool `json:"rename_if_taken"`
}

// parseImportParams decodes the required "params" request param — a JSON object
// carrying the out-of-band import options. A missing param, malformed JSON, or a
// missing filename returns a validation error scoped to the offending field.
func parseImportParams(ctx context.Context) (importParams, error) {
	v, ok := freighter.MDFromContext(ctx).Get("params")
	s, isStr := v.(string)
	if !ok || !isStr || s == "" {
		return importParams{}, validate.PathedError(validate.ErrRequired, "params")
	}
	var params importParams
	if err := json.Unmarshal([]byte(s), &params); err != nil {
		return importParams{}, validate.PathedError(
			errors.Wrapf(validate.ErrValidation, "invalid params: %v", err),
			"params",
		)
	}
	params.Filename = cmp.Or(params.Filename, params.LegacyFilename)
	if params.Filename == "" {
		return importParams{}, validate.PathedError(validate.ErrRequired, "filename")
	}
	return params, nil
}

// DeleteRequest deletes the projects with Keys, and the records that each one holds.
type DeleteRequest struct {
	// Keys are the keys of the projects.
	Keys []project.Key `json:"keys"`
}

// Records returns the resource ID of each project in r.
func (r DeleteRequest) Records() []resource.ID {
	return lo.Map(r.Keys, func(k project.Key, _ int) resource.ID {
		return project.ResourceID(k)
	})
}
