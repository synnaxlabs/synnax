// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package lineplot

import (
	"context"
	"slices"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/lineplot/versions"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
)

var _ imex.ImportExporter = (*Service)(nil)

// Type implements imex.ImportExporter.
func (s *Service) Type() resource.Type { return resource.TypeLineplot }

// Match reports whether body is a legacy Console line plot state, which persists the
// plot body inline under axes and channels. The markers are frozen historical file
// shapes.
func (*Service) Match(body map[string]any) bool {
	_, hasAxes := body["axes"]
	_, hasChannels := body["channels"]
	return hasAxes && hasChannels
}

// RequiresLinks reports false: the import removes each channel that is 0 from the axes
// and lines.
func (*Service) RequiresLinks() bool { return false }

// Format implements imex.Importer.
func (*Service) Format(string) imex.Format {
	return imex.Format{
		Type:       resource.TypeLineplot,
		Version:    versions.Latest,
		Definition: versions.Definition,
		Links:      slices.Concat(versions.Links, channelLinks),
	}
}

// channelLinks are the links of an exported line plot that channelsReference keeps.
var channelLinks = []imex.Link{
	{Path: "channels.x1", Type: resource.TypeChannel},
	{Path: "channels.y1.*", Type: resource.TypeChannel},
	{Path: "channels.y2.*", Type: resource.TypeChannel},
	{Path: "channels.y3.*", Type: resource.TypeChannel},
	{Path: "channels.y4.*", Type: resource.TypeChannel},
	{Path: "lines.*.y_channel", Type: resource.TypeChannel},
}

// Decode decodes env into a LinePlot that its Write creates in the project of its
// import (project.ViewOwner). A group must be in the same project. The key on the wire
// is discarded: a new record gets a new key, and opts.Record keeps its own. The plot
// drops each channel the Core never issued. A file older than the current version holds
// no x1 kind, so its plot takes the kind of its x1 channel. A current file must hold
// the kind that matches the channel. An unknown envelope version is a path-scoped
// validation error.
func (s *Service) Decode(ctx context.Context, env imex.Envelope) (imex.Write, error) {
	lp, err := versions.DecodeImExEnvelope(ctx, env)
	if err != nil {
		return nil, err
	}
	return func(
		ctx context.Context,
		tx gorp.Tx,
		opts imex.ImportOptions,
	) (resource.ID, error) {
		proj, err := project.ViewOwner(opts.Parent, opts.Tree)
		if err != nil {
			return resource.ID{}, err
		}
		if err := project.ValidateGroup(
			ctx, tx, proj, opts.Group, resource.TypeLineplot,
		); err != nil {
			return resource.ID{}, err
		}
		lp.Group, lp.Project = nil, nil
		if opts.Move != nil {
			if err := clearRetiredX(ctx, tx, &lp); err != nil {
				return resource.ID{}, err
			}
		}
		if err := s.table.MoveTargets(ctx, tx, &lp, opts.Move); err != nil {
			return resource.ID{}, err
		}
		if _, err = s.table.DropDangling(ctx, tx, &lp); err != nil {
			return resource.ID{}, err
		}
		// A link that the import drops decodes as 0, which the channels reference
		// does not target.
		detachChannel(&lp, 0)
		if err = s.units().Import(ctx, tx, &lp, true); err != nil {
			return resource.ID{}, err
		}
		lp.Group, lp.Project = opts.Group, proj
		w := s.NewWriter(tx).WithRenameIfTaken(opts.RenameIfTaken)
		if env.Version < versions.Latest {
			if lp, _, err = w.synced(ctx, lp, false); err != nil {
				return resource.ID{}, err
			}
		}
		if opts.Record != nil {
			err = w.replace(ctx, *opts.Record, &lp)
		} else {
			err = w.Create(ctx, &lp)
		}
		if err != nil {
			return resource.ID{}, err
		}
		return ResourceID(lp.Key), nil
	}, nil
}
