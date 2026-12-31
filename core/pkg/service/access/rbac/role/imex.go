// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package role

import (
	"context"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role/versions"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
)

var _ imex.ImportExporter = (*Service)(nil)

// Type implements imex.ImportExporter.
func (*Service) Type() resource.Type { return resource.TypeRole }

// Match reports false: roles have no Console-era file shape to recognize.
func (*Service) Match(map[string]any) bool { return false }

// RequiresLinks reports false: the file holds no channel link.
func (*Service) RequiresLinks() bool { return false }

// Format implements imex.Importer.
func (*Service) Format(string) imex.Format {
	return imex.Format{
		Type:       resource.TypeRole,
		Version:    versions.Latest,
		Definition: versions.Definition,
	}
}

// Decode decodes env into a global Role that its Write persists. The file holds neither
// the policies of the role nor who holds it. The key on the wire is discarded: a new
// role gets a new key, and opts.Record keeps its own. No file makes or changes a
// built-in role. An unknown envelope version is a path-scoped validation error. The
// Write ignores opts.Parent and opts.Group: a role has no parent and no group.
func (s *Service) Decode(ctx context.Context, env imex.Envelope) (imex.Write, error) {
	r, err := versions.DecodeImExEnvelope(ctx, env)
	if err != nil {
		return nil, err
	}
	return func(
		ctx context.Context,
		tx gorp.Tx,
		opts imex.ImportOptions,
	) (resource.ID, error) {
		r.Internal = false
		w := s.NewWriter(tx, false).WithRenameIfTaken(opts.RenameIfTaken)
		var err error
		if opts.Record != nil {
			err = w.replace(ctx, *opts.Record, &r)
		} else {
			err = w.Create(ctx, &r)
		}
		if err != nil {
			return resource.ID{}, err
		}
		return ResourceID(r.Key), nil
	}, nil
}
