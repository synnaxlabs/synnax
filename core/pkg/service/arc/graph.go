// Copyright 2027 Synnax Labs, Inc.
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
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
)

// ErrGraphCompile is returned by ConvertGraph for a graph that does not compile.
var ErrGraphCompile = errors.Wrap(graph.ErrNoText, "the graph does not compile")

// ConvertGraph writes the graph source of a as text that runs as the graph did, with
// the channels of tx that a program of the project of a can name. It does not change an
// Arc that holds text, or one whose graph no text replaces. For the latter it returns
// an error that wraps graph.ErrNoText and says why: the graph or its text does not
// compile, or the graph has no text form. The error names no channel that a does not
// use. It returns a failed read of tx as it is.
func (s *Service) ConvertGraph(ctx context.Context, tx gorp.Tx, a *Arc) error {
	b := a.Base()
	src, ok := b.Source.Variant.(GraphSource)
	if !ok {
		return nil
	}
	r := s.newPathResolver(tx, b.Project, b.Units)
	newRoot := func() *symbol.Symbol {
		return symbol.NewRoot(
			r, standardSymbols(), symbol.WithChannelNamesHidden(true),
		)
	}
	prog, err := arc.CompileGraph(ctx, src.Graph, newRoot())
	if *r.err != nil {
		return *r.err
	}
	if err != nil {
		return errors.Wrap(ErrGraphCompile, err.Error())
	}
	raw, err := graph.ToText(ctx, src.Graph, prog.Nodes, newRoot())
	if *r.err != nil {
		return *r.err
	}
	if err != nil {
		return err
	}
	_, err = arc.CompileText(ctx, arc.Text{Raw: raw}, newRoot())
	if *r.err != nil {
		return *r.err
	}
	if err != nil {
		return errors.Wrapf(
			graph.ErrNoText,
			"its text does not compile: %s",
			err.Error(),
		)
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
	// err holds the first failed read of snap. A compile reports one only as the text
	// of a diagnostic. The resolvers of the modules of one Arc share it.
	err *error
}

// newPathResolver returns a pathResolver of the channels of tx that a program of the
// project reader sees, in units.
func (s *Service) newPathResolver(
	tx gorp.Tx,
	reader *project.Key,
	units []channel.UnitUse,
) *pathResolver {
	return &pathResolver{
		Resolver: resolver.New(s.cfg.Channel, tx, reader, units...),
		channels: s.cfg.Channel,
		snap:     tx,
		err:      new(error),
	}
}

func (r *pathResolver) Resolve(
	ctx context.Context,
	name string,
) (*symbol.Symbol, error) {
	sym, err := r.Resolver.Resolve(ctx, name)
	return sym, r.keep(err)
}

func (r *pathResolver) ResolveKey(
	ctx context.Context,
	key uint32,
) (*symbol.Symbol, error) {
	var ch channel.Channel
	if err := r.channels.NewRetrieve().
		Where(channel.MatchKeys(channel.Key(key))).
		Entry(&ch).
		Exec(ctx, r.snap); err != nil {
		return nil, r.keep(err)
	}
	paths, err := channel.Paths(ctx, r.snap, []channel.Channel{ch})
	if err != nil {
		return nil, r.keep(err)
	}
	return r.Resolve(ctx, channel.PathTexts(paths)[0])
}

// keep returns err, and keeps it when it is the first failed read.
func (r *pathResolver) keep(err error) error {
	if *r.err == nil && errors.Skip(err, query.ErrNotFound) != nil {
		*r.err = err
	}
	return err
}
