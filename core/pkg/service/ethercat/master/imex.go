// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package master

import (
	"context"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/common/hardware"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat/master/versions"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
)

var _ imex.ImportExporter = (*Service)(nil)

// Type implements imex.ImportExporter.
func (*Service) Type() resource.Type { return resource.TypeEtherCATMaster }

// Match reports false: EtherCAT masters have no Console-era file shape to recognize.
func (*Service) Match(map[string]any) bool { return false }

// RequiresLinks reports false: the file holds no channel link.
func (*Service) RequiresLinks() bool { return false }

// Format implements imex.Importer.
func (*Service) Format(string) imex.Format {
	return imex.Format{
		Type:       resource.TypeEtherCATMaster,
		Version:    versions.Latest,
		Definition: versions.Definition,
		Links:      versions.Links,
	}
}

// Decode decodes env into the settings of an EtherCAT master that its Write stores over
// opts.Record. A scan finds each EtherCAT master, so the Write returns a validation
// error when opts.Record is nil. An unknown envelope version is a path-scoped
// validation error.
func (s *Service) Decode(ctx context.Context, env imex.Envelope) (imex.Write, error) {
	m, err := versions.DecodeImExEnvelope(ctx, env)
	if err != nil {
		return nil, err
	}
	return func(
		ctx context.Context,
		tx gorp.Tx,
		opts imex.ImportOptions,
	) (resource.ID, error) {
		if err := opts.CheckTree(resource.TypeEtherCATMaster); err != nil {
			return resource.ID{}, err
		}
		if opts.Record == nil {
			return resource.ID{}, hardware.NewNotFoundError(
				m.Name,
				resource.TypeEtherCATMaster,
				opts,
			)
		}
		m.Group = opts.Group
		var err error
		if m.Project, err = project.SharedOwner(opts.Parent, opts.Tree); err != nil {
			return resource.ID{}, err
		}
		if err = s.NewWriter(tx).replace(ctx, *opts.Record, &m); err != nil {
			return resource.ID{}, err
		}
		return m.ResourceID(), nil
	}, nil
}
