// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package imex lets clients of the Core API import resources from files and export
// resources to files.
package imex

import (
	"cmp"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/imex/session"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/encoding"
	xjson "github.com/synnaxlabs/x/encoding/json"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/http"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/validate"
)

// EncodingJSON names the JSON serialization in an export request's encoding field.
const EncodingJSON = "JSON"

// JSONCodec is the encoder for the JSON serialization. It pretty-prints its output,
// since an exported file is read by a person. Its output is deterministic, so two
// exports of a record that did not change give the same bytes.
var JSONCodec http.FileCodec = xjson.NewCodec(
	jsontext.WithIndent("  "),
	json.Deterministic(true),
)

// ImportCodec decodes import request bodies.
var ImportCodec = imex.Codec

// ResolveEncoding returns the file encoder for the named export serialization. It
// returns a validation error scoped to the "encoding" field when name is not a
// supported serialization.
func ResolveEncoding(name string) (encoding.FileEncoder, error) {
	switch name {
	case EncodingJSON:
		return JSONCodec, nil
	default:
		return nil, validate.PathedError(
			errors.Wrapf(validate.ErrValidation, "unsupported encoding %q", name),
			"encoding",
		)
	}
}

// ServiceConfig is the configuration for the import and export API service.
type ServiceConfig struct {
	// ImEx is the import and export registry.
	//
	// [REQUIRED]
	ImEx *imex.Service
	// Channel writes the channel links of an export as paths and resolves the paths of
	// an import.
	//
	// [REQUIRED]
	Channel *channel.Service
	// Resource decides what a subject must retrieve to read a record.
	//
	// [REQUIRED]
	Resource *resource.Service
	// Status stores which links of an import the file holds by channel key.
	//
	// [REQUIRED]
	Status *status.Service
	// Instrumentation is used for logging, tracing, and metrics.
	//
	// [OPTIONAL]
	alamos.Instrumentation
}

var _ config.Config[ServiceConfig] = ServiceConfig{}

// Override implements config.Config.
func (c ServiceConfig) Override(other ServiceConfig) ServiceConfig {
	c.ImEx = override.Nil(c.ImEx, other.ImEx)
	c.Channel = override.Nil(c.Channel, other.Channel)
	c.Resource = override.Nil(c.Resource, other.Resource)
	c.Status = override.Nil(c.Status, other.Status)
	c.Instrumentation = override.Zero(c.Instrumentation, other.Instrumentation)
	return c
}

// Validate implements config.Config.
func (c ServiceConfig) Validate() error {
	v := validate.New()
	v.NotNil("imex", c.ImEx)
	v.NotNil("channel", c.Channel)
	v.NotNil("resource", c.Resource)
	v.NotNil("status", c.Status)
	return v.Error()
}

// Service implements the ImEx API.
type Service struct {
	internal *imex.Service
	channel  *channel.Service
	resource *resource.Service
	status   *status.Service
	ins      alamos.Instrumentation
}

// NewService creates a new ImEx API service.
func NewService(cfgs ...ServiceConfig) (*Service, error) {
	cfg, err := config.New(ServiceConfig{}, cfgs...)
	if err != nil {
		return nil, err
	}
	return &Service{
		internal: cfg.ImEx,
		channel:  cfg.Channel,
		resource: cfg.Resource,
		status:   cfg.Status,
		ins:      cfg.Instrumentation,
	}, nil
}

type (
	// ImportRequest is the request type for the Import endpoint.
	ImportRequest = imex.Envelope
	// ImportResponse is the response type for the Import endpoint.
	ImportResponse = resource.ID
)

// Import imports a resource from an envelope. An envelope with no type goes to the
// importer that claims its body. The import reuses only stored records that rights can
// retrieve, and resolves each channel path only through such groups and channels. It
// fails with a validation error that lists every path that matches no such channel, and
// then writes nothing. A file of v0.62 or older holds its channel links by key. The
// import leaves each such link that Import.DropNew drops empty, and stores a status
// that
// lists them all.
func (s *Service) Import(
	ctx context.Context,
	tx gorp.Tx,
	rights rbac.Rights,
	req ImportRequest,
) (ImportResponse, error) {
	opts, err := parseImportOptions(ctx)
	if err != nil {
		return ImportResponse{}, err
	}
	opts.Retrievable = rights.Allowed(access.ActionRetrieve)
	opts.Allows = rights.Allows
	proj, err := session.ProjectOf(s.internal, req, opts)
	if err != nil {
		return ImportResponse{}, err
	}
	imp := session.NewImport(ctx, s.internal, s.channel, tx, proj, opts.Retrievable)
	imp.DropNew()
	write, err := imp.Decode(req, opts.Filename)
	if err != nil {
		return ImportResponse{}, err
	}
	if err = imp.Err(); err != nil {
		return ImportResponse{}, err
	}
	links, err := imp.KeyLinks()
	if err != nil {
		return ImportResponse{}, err
	}
	id, err := write(ctx, tx, opts)
	if err != nil {
		return ImportResponse{}, err
	}
	if err = session.ReportKeyLinks(
		ctx, tx, opts, s.status, s.ins, imex.NameOf(req, opts.Filename), links,
	); err != nil {
		return ImportResponse{}, err
	}
	return id, nil
}

type importParams struct {
	// Filename is the name of the file the envelope was read from, e.g. "table.json".
	Filename string `json:"filename"`
	// LegacyFilename is the key that clients before v0.63 send for Filename.
	//
	// Deprecated: remove in v0.64.
	LegacyFilename string `json:"file_name"`
	// Parent carries the compact "type:key" string form clients send, or is empty for
	// none.
	Parent string `json:"parent"`
	// Group is the group to put the imported resource in, or nil for none.
	Group *group.Key `json:"group"`
	// RenameIfTaken gives the imported resource the first free number, such as
	// "Overview (1)", when its name is taken. Without it, a taken name fails the
	// import.
	RenameIfTaken bool `json:"rename_if_taken"`
}

// parseImportOptions decodes the required "params" request param — a JSON object
// carrying the out-of-band import options. A missing param, malformed JSON, a missing
// filename, or an invalid field returns a validation error scoped to the offending
// field.
func parseImportOptions(ctx context.Context) (imex.ImportOptions, error) {
	v, ok := freighter.MDFromContext(ctx).Get("params")
	s, isStr := v.(string)
	if !ok || !isStr || s == "" {
		return imex.ImportOptions{}, validate.PathedError(
			validate.ErrRequired,
			"params",
		)
	}
	var params importParams
	if err := json.Unmarshal([]byte(s), &params); err != nil {
		return imex.ImportOptions{}, validate.PathedError(
			errors.Wrapf(validate.ErrValidation, "invalid params: %v", err),
			"params",
		)
	}
	filename := cmp.Or(params.Filename, params.LegacyFilename)
	if filename == "" {
		return imex.ImportOptions{}, validate.PathedError(
			validate.ErrRequired, "filename",
		)
	}
	opts := imex.ImportOptions{
		Filename:      filename,
		Group:         params.Group,
		RenameIfTaken: params.RenameIfTaken,
	}
	if params.Parent == "" {
		return opts, nil
	}
	parent, err := resource.ParseID(params.Parent)
	if err != nil {
		return imex.ImportOptions{}, validate.PathedError(err, "parent")
	}
	if parent.Key == "" {
		return imex.ImportOptions{}, validate.PathedError(
			errors.Wrap(validate.ErrValidation, "must carry a non-empty key"),
			"parent",
		)
	}
	opts.Parent = parent
	return opts, nil
}

type (
	// ExportRequest names the resource to export.
	ExportRequest resource.ID
	// ExportResponse is the response type for the Export endpoint.
	ExportResponse = imex.Envelope
)

var _ bind.Named = ExportRequest{}

// Named implements bind.Named.
func (r ExportRequest) Named() []resource.ID { return []resource.ID{resource.ID(r)} }

// Export exports a resource to an envelope. Each channel link holds the path of its
// channel, or the raw key of a channel the subject cannot retrieve. When the read of
// the resource needs another resource that the subject cannot retrieve, such as a
// channel of a calculation, Export returns an error wrapping access.ErrDenied that does
// not name it.
func (s *Service) Export(
	ctx context.Context,
	snap bind.Snapshot,
	req ExportRequest,
) (ExportResponse, error) {
	id := resource.ID(req)
	err := s.resource.Refuse(ctx, snap, snap.Allowed, []resource.ID{id})
	if denied, ok := errors.AsType[resource.DeniedError](err); ok {
		err = bind.Redact(snap.Enforce(denied.Refused), snap.Allowed)
	}
	if err != nil {
		return ExportResponse{}, err
	}
	return session.NewExport(ctx, s.internal, s.channel, snap, snap.Allowed).
		Export(id)
}
