// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package enumeration

import (
	"context"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/enumeration/versions"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
)

var _ imex.ImportExporter = (*Service)(nil)

// Type implements imex.ImportExporter.
func (*Service) Type() resource.Type { return resource.TypeEnumeration }

// Match reports false: enumerations have no Console-era file shape to recognize.
func (*Service) Match(map[string]any) bool { return false }

// RequiresLinks reports false: the file holds no channel link.
func (*Service) RequiresLinks() bool { return false }

// Format implements imex.Importer.
func (*Service) Format(string) imex.Format {
	return imex.Format{
		Type:       resource.TypeEnumeration,
		Version:    versions.Latest,
		Definition: versions.Definition,
		Links:      versions.Links,
		Builtins:   builtinsByName(),
	}
}

// Decode decodes env into an Enumeration that its Write persists, in the project of a
// file of a tree (project.SharedOwner), and global for any other file. The key and the
// project on the wire are discarded: a new enumeration gets a new key, and opts.Record
// keeps its own. Entry keys are kept, so the links to them survive. An entry drops a
// named color that the Core does not hold. An unknown envelope version is a path-scoped
// validation error. The Write ignores opts.Group: an enumeration has no group.
func (s *Service) Decode(ctx context.Context, env imex.Envelope) (imex.Write, error) {
	e, err := versions.DecodeImExEnvelope(ctx, env)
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
		e.Project = nil
		if err := s.DropDangling(ctx, tx, &e); err != nil {
			return resource.ID{}, err
		}
		e.Project = owner
		w := s.NewWriter(tx).WithRenameIfTaken(opts.RenameIfTaken)
		if opts.Record != nil {
			err = w.replace(ctx, *opts.Record, &e)
		} else {
			err = w.create(ctx, &e)
		}
		if err != nil {
			return resource.ID{}, err
		}
		return ResourceID(e.Key), nil
	}, nil
}
