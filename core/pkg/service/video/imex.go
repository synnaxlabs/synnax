// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package video

import (
	"context"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/video/versions"
	"github.com/synnaxlabs/x/validate"
)

var _ imex.ImportExporter = (*Service)(nil)

// Type implements imex.ImportExporter.
func (s *Service) Type() resource.Type { return resource.TypeVideo }

// Match reports false: a video view has no legacy Console state.
func (*Service) Match(map[string]any) bool { return false }

// RequiresLinks reports false: the import clears a channel that the Core never issued.
func (*Service) RequiresLinks() bool { return false }

// Format implements imex.Importer.
func (*Service) Format(string) imex.Format {
	return imex.Format{
		Type:    resource.TypeVideo,
		Version: versions.Latest,
		Links:   versions.Links,
		Updates: true,
	}
}

// Decode decodes env into a Video that its Write creates under opts.Parent, which must
// be a project. A group must be in the parent project. The key on the wire is
// discarded: a new record gets a new key, and opts.Record keeps its own. A channel that
// the Core never issued is cleared. An unknown envelope version is a path-scoped
// validation error.
func (s *Service) Decode(ctx context.Context, env imex.Envelope) (imex.Write, error) {
	v, err := versions.DecodeImExEnvelope(ctx, env)
	if err != nil {
		return nil, err
	}
	return func(
		ctx context.Context,
		tx gorp.Tx,
		opts imex.ImportOptions,
	) (resource.ID, error) {
		proj, err := project.KeyFromResourceID(opts.Parent)
		if err != nil {
			return resource.ID{}, validate.PathedError(err, "parent")
		}
		if err = project.ValidateGroup(
			ctx, tx, proj, opts.Group, resource.TypeVideo,
		); err != nil {
			return resource.ID{}, err
		}
		v.Group, v.Project = nil, nil
		if _, err = s.table.DropDangling(ctx, tx, &v); err != nil {
			return resource.ID{}, err
		}
		v.Group, v.Project = opts.Group, &proj
		w := s.NewWriter(tx).WithRenameIfTaken(opts.RenameIfTaken)
		if opts.Record != nil {
			err = w.replace(ctx, *opts.Record, &v)
		} else {
			err = w.Create(ctx, &v)
		}
		if err != nil {
			return resource.ID{}, err
		}
		return v.ResourceID(), nil
	}, nil
}
