// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package scale

import (
	"context"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/scale/versions"
	"github.com/synnaxlabs/x/jsonschema"
)

var _ imex.ImportExporter = (*Service)(nil)

// Type implements imex.ImportExporter.
func (*Service) Type() resource.Type { return resource.TypeScale }

// Match reports false: scales have no Console-era file shape to recognize.
func (*Service) Match(map[string]any) bool { return false }

// RequiresLinks reports false: the file holds no link.
func (*Service) RequiresLinks() bool { return false }

// Format implements imex.Importer.
func (*Service) Format(string) imex.Format {
	day := func(description string) *jsonschema.Schema {
		return &jsonschema.Schema{
			Description: description,
			Types:       jsonschema.Types{jsonschema.TypeString},
			Format:      "date",
		}
	}
	return imex.Format{
		Type:       resource.TypeScale,
		Version:    versions.Latest,
		Definition: versions.Definition,
		Absent:     []string{"calibrated", "due"},
		Added: map[string]*jsonschema.Schema{
			"calibrated": day("calibrated is the day of the last calibration."),
			"due":        day("due is the day when the next calibration is due."),
		},
		Links: versions.Links,
	}
}

// Export retrieves the scale identified by id from snap and serializes it with each of
// its dates as a day (versions.File), stamping versions.Latest. The file leaves out the
// project. It returns query.ErrNotFound if no scale has id.Key.
func (s *Service) Export(
	ctx context.Context,
	snap gorp.Snapshot,
	id resource.ID,
) (imex.Envelope, error) {
	key, err := resource.ParseUUIDKey(id)
	if err != nil {
		return imex.Envelope{}, err
	}
	var v Scale
	if err := s.NewRetrieve().
		Where(MatchKeys(key)).
		Entry(&v).
		Exec(ctx, snap); err != nil {
		return imex.Envelope{}, err
	}
	return s.envelopeOf(v)
}

// Lift implements imex.Importer.
func (s *Service) Lift(
	ctx context.Context,
	env imex.Envelope,
) (imex.Envelope, error) {
	v, err := versions.DecodeImExEnvelope(ctx, env)
	if err != nil {
		return imex.Envelope{}, err
	}
	return s.envelopeOf(v)
}

func (s *Service) envelopeOf(v Scale) (imex.Envelope, error) {
	env := imex.Envelope{
		Version: versions.Latest, Type: string(s.Type()), Name: v.Name,
	}
	if err := env.Encode(versions.NewFile(v), "project"); err != nil {
		return imex.Envelope{}, err
	}
	return env, nil
}

// Decode decodes env into a Scale that its Write persists, in the project of a file of
// a tree (project.SharedOwner), and global for any other file. The key and the project
// on the wire are discarded: a new scale gets a new key, and opts.Record keeps its own.
// An unknown envelope version is a path-scoped validation error. The Write ignores
// opts.Group: a scale has no group.
func (s *Service) Decode(ctx context.Context, env imex.Envelope) (imex.Write, error) {
	decoded, err := versions.DecodeImExEnvelope(ctx, env)
	if err != nil {
		return nil, err
	}
	return func(
		ctx context.Context,
		tx gorp.Tx,
		opts imex.ImportOptions,
	) (resource.ID, error) {
		owner, err := project.SharedOwner(opts.Parent, opts.Tree)
		if err != nil {
			return resource.ID{}, err
		}
		decoded.Project = owner
		w := s.NewWriter(tx).WithRenameIfTaken(opts.RenameIfTaken)
		if opts.Record != nil {
			err = w.replace(ctx, *opts.Record, &decoded)
		} else {
			err = w.create(ctx, &decoded)
		}
		if err != nil {
			return resource.ID{}, err
		}
		return ResourceID(decoded.Key), nil
	}, nil
}
