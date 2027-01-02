// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package port

import (
	"context"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/common/hardware"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/serial/port/versions"
)

var _ imex.ImportExporter = (*Service)(nil)

// Type implements imex.ImportExporter.
func (*Service) Type() resource.Type { return resource.TypeSerialPort }

// Match reports false: serial ports have no Console-era file shape to recognize.
func (*Service) Match(map[string]any) bool { return false }

// RequiresLinks reports false: the file holds no channel link.
func (*Service) RequiresLinks() bool { return false }

// Format implements imex.Importer.
func (*Service) Format(string) imex.Format {
	return imex.Format{
		Type:       resource.TypeSerialPort,
		Version:    versions.Latest,
		Definition: versions.Definition,
		Links:      versions.Links,
	}
}

// Decode decodes env into a serial port that its Write stores over opts.Record, or
// makes with a new key on opts.Rack. An unknown envelope version is a path-scoped
// validation error.
func (s *Service) Decode(ctx context.Context, env imex.Envelope) (imex.Write, error) {
	p, err := versions.DecodeImExEnvelope(ctx, env)
	if err != nil {
		return nil, err
	}
	return func(
		ctx context.Context,
		tx gorp.Tx,
		opts imex.ImportOptions,
	) (resource.ID, error) {
		if err := opts.CheckTree(resource.TypeSerialPort); err != nil {
			return resource.ID{}, err
		}
		p.Group = opts.Group
		w := s.NewWriter(tx).WithRenameIfTaken(opts.RenameIfTaken)
		if opts.Record != nil {
			if err := w.replace(ctx, *opts.Record, &p); err != nil {
				return resource.ID{}, err
			}
			return p.ResourceID(), nil
		}
		var err error
		if p.Rack, p.Project, err = hardware.OwnersOf(opts); err != nil {
			return resource.ID{}, err
		}
		if err := w.Create(ctx, &p); err != nil {
			return resource.ID{}, err
		}
		return p.ResourceID(), nil
	}, nil
}
