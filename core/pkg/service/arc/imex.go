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
	"slices"

	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/arc/versions"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channelv1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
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

// Decode decodes env into an Arc that its Write persists. The key on the wire is
// discarded so every import mints a new resource. An unknown envelope version is a
// path-scoped validation error.
//
// The Write ignores opts: the writer puts every new Arc in the root directory.
func (s *Service) Decode(ctx context.Context, env imex.Envelope) (imex.Write, error) {
	cfg := parser.Config{AllowDashedNames: s.allowDashedNames()}
	a, err := versions.DecodeImExEnvelope(ctx, env, cfg)
	if err != nil {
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
		var reads, writes []channel.Key
		if env.Version < versions.PathVersion {
			var err error
			if reads, writes, err = s.writePaths(ctx, tx, &a); err != nil {
				return resource.ID{}, err
			}
		}
		w := s.NewWriter(tx)
		if err := w.Create(ctx, &a); err != nil {
			return resource.ID{}, err
		}
		if len(reads) > 0 || len(writes) > 0 {
			if err := w.storeKeys(ctx, a.Base().Key, reads, writes); err != nil {
				return resource.ID{}, err
			}
		}
		return a.ResourceID(), nil
	}, nil
}

// writePaths writes, in each text of a, the path of each channel of tx in a folder that
// a bare name reads, as a Core read the name while a bare name read a channel in any
// folder (channel.PathRename). It returns the lists of a: the channels in folders that
// the texts still read and write by a bare name (channelv1.Rewriter.Held).
func (s *Service) writePaths(
	ctx context.Context,
	tx gorp.Tx,
	a *Arc,
) (reads, writes []channel.Key, err error) {
	var channels []channel.Channel
	if err = s.cfg.Channel.NewRetrieve().Entries(&channels).Exec(ctx, tx); err != nil {
		return nil, nil, err
	}
	cfg := parser.Config{AllowDashedNames: s.allowDashedNames()}
	renames, err := channel.PathRename(ctx, tx, channels, cfg)
	if err != nil {
		return nil, nil, err
	}
	w := channelv1.Rewriter{Renames: renames, Config: cfg, Ambient: standardSymbols()}
	done := func(src channelv1.Source, res channelv1.Result) error {
		r, wr, err := w.Held(ctx, src, res)
		if err != nil {
			return err
		}
		reads = append(reads, r...)
		writes = append(writes, wr...)
		return nil
	}
	b := a.Base()
	if _, err = RewriteSource(ctx, w, a.Type(), &b.Source, done); err != nil {
		return nil, nil, err
	}
	a.SetBase(b)
	slices.Sort(reads)
	slices.Sort(writes)
	return slices.Compact(reads), slices.Compact(writes), nil
}
