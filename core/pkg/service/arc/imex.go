// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package arc

import (
	"context"
	"uuid"

	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/arc/versions"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
)

var _ imex.ImportExporter = (*Service)(nil)

// Type implements imex.ImportExporter.
func (s *Service) Type() resource.Type { return resource.TypeArc }

// Match reports whether body is a legacy Console Arc state, which persists the graph
// inline alongside text and mode. The markers are frozen historical file shapes.
func (*Service) Match(body map[string]any) bool {
	_, hasGraph := body["graph"]
	_, hasMode := body["mode"]
	_, hasText := body["text"]
	return hasGraph && (hasMode || hasText)
}

// KeepsZeroLinks reports false: the import drops each channel link that holds 0.
func (*Service) KeepsZeroLinks() bool { return false }

// Export retrieves the Arc identified by id from snap and serializes it, stamping
// versions.Latest. Each channel input of a graph node holds a channel key, so the
// channel link options of an export write its path. It returns query.ErrNotFound if no
// Arc has id.Key, and a validation error naming the node and the input when a graph
// input holds text or a number that is no channel key.
func (s *Service) Export(
	ctx context.Context,
	snap gorp.Snapshot,
	id resource.ID,
) (imex.Envelope, error) {
	key, err := uuid.Parse(id.Key)
	if err != nil {
		return imex.Envelope{}, err
	}
	var a Arc
	if err = s.NewRetrieve().
		Where(MatchKeys(key)).
		Entry(&a).
		Exec(ctx, snap); err != nil {
		return imex.Envelope{}, err
	}
	if err = s.prepareExport(&a); err != nil {
		return imex.Envelope{}, err
	}
	env := imex.Envelope{
		Version: versions.Latest, Type: string(s.Type()), Name: a.Base().Name,
	}
	if err = env.Encode(a); err != nil {
		return imex.Envelope{}, err
	}
	return env, nil
}

// Decode decodes env into an Arc that its Write persists. The key on the wire is
// discarded so every import mints a new resource. Each channel input of a graph node
// decodes with the envelope's decode options, so a path in the file reads as the key
// of its channel. An unknown envelope version is a path-scoped validation error.
//
// The Write ignores opts: the writer puts every new Arc in the root directory.
func (s *Service) Decode(ctx context.Context, env imex.Envelope) (imex.Write, error) {
	cfg := parser.Config{AllowDashedNames: s.allowDashedNames()}
	a, err := versions.DecodeImExEnvelope(ctx, env, cfg)
	if err != nil {
		return nil, err
	}
	if err = s.readChannelInputs(&a, env.DecodeOptions()); err != nil {
		return nil, err
	}
	return func(
		ctx context.Context,
		tx gorp.Tx,
		_ imex.ImportOptions,
	) (resource.ID, error) {
		// A file can hold the channel keys of another Core.
		if _, err := s.table.DropDangling(ctx, tx, &a); err != nil {
			return resource.ID{}, err
		}
		if err := s.NewWriter(tx).Create(ctx, &a); err != nil {
			return resource.ID{}, err
		}
		return a.ResourceID(), nil
	}, nil
}
