// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package log

import (
	"context"
	"slices"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/log/versions"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
)

var _ imex.ImportExporter = (*Service)(nil)

// Type implements imex.ImportExporter.
func (s *Service) Type() resource.Type { return resource.TypeLog }

// Match reports whether body is a legacy Console log state, which persists the channels
// as an array. The markers are frozen historical file shapes.
func (*Service) Match(body map[string]any) bool {
	_, ok := body["channels"].([]any)
	return ok
}

// RequiresLinks reports false: the import removes each entry whose channel is 0.
func (*Service) RequiresLinks() bool { return false }

// Format implements imex.Importer.
func (*Service) Format(string) imex.Format {
	return imex.Format{
		Type:       resource.TypeLog,
		Version:    versions.Latest,
		Definition: versions.Definition,
		Links:      append(slices.Clip(versions.Links), channelLink),
	}
}

// channelLink is the link of an exported log that channelsReference keeps.
var channelLink = imex.Link{Path: "channels.*.channel", Type: resource.TypeChannel}

// Decode decodes env into a Log that its Write creates in the project of its import
// (project.ViewOwner). A group must be in the same project. The key on the wire is
// discarded: a new record gets a new key, and opts.Record keeps its own. The log drops
// each channel that the Core never issued and each named color that it does not hold.
// An unknown envelope version is a path-scoped validation error.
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
		proj, err := project.ViewOwner(opts.Parent, opts.Tree)
		if err != nil {
			return resource.ID{}, err
		}
		if err := project.ValidateGroup(
			ctx, tx, proj, opts.Group, resource.TypeLog,
		); err != nil {
			return resource.ID{}, err
		}
		l.Group, l.Project = nil, nil
		if err := s.table.MoveTargets(ctx, tx, &l, opts.Move); err != nil {
			return resource.ID{}, err
		}
		if _, err = s.table.DropDangling(ctx, tx, &l); err != nil {
			return resource.ID{}, err
		}
		l.Group, l.Project = opts.Group, proj
		w := s.NewWriter(tx).WithRenameIfTaken(opts.RenameIfTaken)
		if opts.Record != nil {
			err = w.replace(ctx, *opts.Record, &l)
		} else {
			err = w.Create(ctx, &l)
		}
		if err != nil {
			return resource.ID{}, err
		}
		return l.ResourceID(), nil
	}, nil
}
