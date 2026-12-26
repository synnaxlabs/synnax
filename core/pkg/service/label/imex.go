// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package label

import (
	"context"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/label/versions"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
)

var _ imex.ImportExporter = (*Service)(nil)

// Type implements imex.ImportExporter.
func (*Service) Type() resource.Type { return resource.TypeLabel }

// Match reports false: labels have no Console-era file shape to recognize.
func (*Service) Match(map[string]any) bool { return false }

// RequiresLinks reports false: the file holds no channel link.
func (*Service) RequiresLinks() bool { return false }

// Format implements imex.Importer.
func (*Service) Format(string) imex.Format {
	return imex.Format{
		Type:    resource.TypeLabel,
		Version: versions.Latest,
		Links:   versions.Links,
		Updates: true,
	}
}

// Decode decodes env into a Label that its Write persists, Core-wide. The key on the
// wire is discarded: a new label gets a new key, and opts.Record keeps its own. The
// label drops a named color that the Core does not hold. An unknown envelope version is
// a path-scoped validation error. The Write ignores opts.Parent and opts.Group: a label
// has no parent and no group.
func (s *Service) Decode(ctx context.Context, env imex.Envelope) (imex.Write, error) {
	l, err := versions.DecodeImExEnvelope(ctx, env)
	if err != nil {
		return nil, err
	}
	return func(
		ctx context.Context,
		tx gorp.Tx,
		opts imex.ImportOptions,
	) (resource.ID, error) {
		if _, err := s.table.DropDangling(ctx, tx, &l); err != nil {
			return resource.ID{}, err
		}
		w := s.NewWriter(tx).WithRenameIfTaken(opts.RenameIfTaken)
		var err error
		if opts.Record != nil {
			err = w.replace(ctx, *opts.Record, &l)
		} else {
			err = w.Create(ctx, &l)
		}
		if err != nil {
			return resource.ID{}, err
		}
		return ResourceID(l.Key), nil
	}, nil
}
