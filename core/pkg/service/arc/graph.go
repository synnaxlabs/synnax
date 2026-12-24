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

	"github.com/synnaxlabs/arc"
	"github.com/synnaxlabs/arc/graph"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/channel/resolver"
	"github.com/synnaxlabs/x/errors"
)

// ErrGraphCompile is returned by ConvertGraph for a graph that does not compile.
var ErrGraphCompile = errors.Wrap(graph.ErrNoText, "the graph does not compile")

// ConvertGraph writes the graph source of a as text that runs as the graph did, with
// the channels of tx. It does not change an Arc that holds text, or one whose graph no
// text replaces. For the latter it returns an error that wraps graph.ErrNoText and says
// why: the graph or its text does not compile, or the graph has no text form.
func (s *Service) ConvertGraph(ctx context.Context, tx gorp.Tx, a *Arc) error {
	b := a.Base()
	src, ok := b.Source.Variant.(GraphSource)
	if !ok {
		return nil
	}
	newRoot := func() *symbol.Symbol {
		return symbol.NewRoot(
			pathResolver{
				Resolver: resolver.New(s.cfg.Channel, tx),
				channels: s.cfg.Channel,
				snap:     tx,
			},
			standardSymbols(),
		)
	}
	raw, textErr := graph.ToText(ctx, src.Graph, newRoot())
	if textErr != nil && !errors.Is(textErr, graph.ErrNoText) {
		return textErr
	}
	if _, err := arc.CompileGraph(ctx, src.Graph, newRoot()); err != nil {
		return errors.Wrap(ErrGraphCompile, err.Error())
	}
	if textErr != nil {
		return textErr
	}
	if _, err := arc.CompileText(ctx, arc.Text{Raw: raw}, newRoot()); err != nil {
		return errors.Wrapf(graph.ErrNoText, "its text does not compile: %s", err.Error())
	}
	b.Source = Source{Variant: TextSource{Text: text.Text{Doc: text.Create(raw)}}}
	a.SetBase(b)
	return nil
}

// pathResolver resolves a key to the symbol of the path of its channel, so that text
// reads a channel in a folder.
type pathResolver struct {
	symbol.Resolver
	channels *channel.Service
	snap     gorp.Snapshot
}

func (r pathResolver) ResolveKey(
	ctx context.Context,
	key uint32,
) (*symbol.Symbol, error) {
	var ch channel.Channel
	if err := r.channels.NewRetrieve().
		Where(channel.MatchKeys(channel.Key(key))).
		Entry(&ch).
		Exec(ctx, r.snap); err != nil {
		return nil, err
	}
	paths, err := channel.Paths(ctx, r.snap, []channel.Channel{ch})
	if err != nil {
		return nil, err
	}
	return r.Resolve(ctx, channel.PathTexts(paths)[0])
}
