// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package panel

import (
	"context"
	"uuid"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/panel/versions"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
)

var _ imex.ImportExporter = (*Service)(nil)

// Type implements imex.ImportExporter.
func (*Service) Type() resource.Type { return resource.TypePanel }

// Match reports false: a panel has no Console-era file shape of its own.
func (*Service) Match(map[string]any) bool { return false }

// RequiresLinks reports false: a file can leave out each link of a panel.
func (*Service) RequiresLinks() bool { return false }

// Format implements imex.Importer.
func (*Service) Format(string) imex.Format {
	return imex.Format{
		Type:       resource.TypePanel,
		Version:    versions.Latest,
		Definition: versions.Definition,
		Absent:     []string{ownerField},
		Links:      links,
	}
}

// ownerField names the person whose draft a panel is. No file holds a draft.
const ownerField = "owner"

// links are the fields of a panel file that name other records. A tab can show a record
// of any type and of any project.
var links = []imex.Link{
	{
		Path:     "color.key",
		Type:     resource.TypeColor,
		Union:    "color.type",
		Variants: []string{"named"},
	},
	{
		Path:     "root.**.tabs.*.resource",
		ID:       true,
		Item:     true,
		Union:    "root.**.tabs.*.variant",
		Variants: []string{string(ResourceTabType)},
	},
}

// Export retrieves the panel identified by id from snap and serializes it without its
// owner and its project, stamping versions.Latest. It returns query.ErrNotFound if no
// panel has id.Key.
func (s *Service) Export(
	ctx context.Context,
	snap gorp.Snapshot,
	id resource.ID,
) (imex.Envelope, error) {
	key, err := uuid.Parse(id.Key)
	if err != nil {
		return imex.Envelope{}, err
	}
	var p Panel
	if err = s.NewRetrieve().
		Where(MatchKeys(key)).
		Entry(&p).
		Exec(ctx, snap); err != nil {
		return imex.Envelope{}, err
	}
	return s.envelopeOf(p)
}

// Lift implements imex.Importer.
func (s *Service) Lift(
	ctx context.Context,
	env imex.Envelope,
) (imex.Envelope, error) {
	p, err := versions.DecodeImExEnvelope(ctx, env)
	if err != nil {
		return imex.Envelope{}, err
	}
	return s.envelopeOf(p)
}

func (s *Service) envelopeOf(p Panel) (imex.Envelope, error) {
	env := imex.Envelope{
		Version: versions.Latest, Type: string(s.Type()), Name: p.Name,
	}
	if err := env.Encode(p, ownerField, "project"); err != nil {
		return imex.Envelope{}, err
	}
	return env, nil
}

// Decode decodes env into a shared Panel that its Write persists in the project of its
// import (project.ViewOwner). The key on the wire is discarded: a new panel gets a new
// key, and opts.Record keeps its own. The Write returns a validation error for a file
// outside a tree, since DecodeBundle reads the panels of a project bundle. An unknown
// envelope version is a path-scoped validation error.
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
		if err := opts.CheckTree(resource.TypePanel); err != nil {
			return resource.ID{}, err
		}
		proj, err := project.ViewOwner(opts.Parent, opts.Tree)
		if err != nil {
			return resource.ID{}, err
		}
		p.Project, p.Owner = proj, nil
		w := s.NewWriter(tx)
		if opts.Record != nil {
			err = w.replace(ctx, *opts.Record, &p)
		} else {
			err = w.Create(ctx, &p)
		}
		if err != nil {
			return resource.ID{}, err
		}
		return ResourceID(p.Key), nil
	}, nil
}
