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
	"math/rand/v2"
	"slices"

	"github.com/synnaxlabs/arc/symbol"
	arctext "github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/channel/resolver"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/set"
	"go.uber.org/zap"
)

// TextWritten returns the keys of the text-mode Arcs whose text a commit changed after
// the stamp since, and of every Arc that the transaction that snap reads through has
// written so far, and the newest stamp, for a later call to pass as since. A key can
// name an Arc that a commit deleted, or a graph-mode one. A zero since returns every
// text-mode Arc in snap, and only a zero since reads snap. Called under a snapshot or
// the write lock, its answer agrees with what snap reads.
func (s *Service) TextWritten(
	ctx context.Context,
	snap gorp.Snapshot,
	since uint64,
) ([]Key, uint64, error) {
	if since != 0 {
		keys, now := s.written.Since(since)
		changes := gorp.ChangesIn(snap)
		if len(keys) == 0 && len(changes) == 0 {
			return nil, now, nil
		}
		written := set.New(keys...)
		for c := range s.table.Changes(gorp.Commit{Changes: changes}) {
			written.Add(c.Key)
		}
		return written.Slice(), now, nil
	}
	now := s.written.Now()
	var arcs []Arc
	if err := gorp.BindValues(s.table.NewRetrieve().
		Where(gorp.Match(func(_ gorp.Context, a *Arc) (bool, error) {
			_, ok := a.Base().Source.Variant.(TextSource)
			return ok, nil
		})), &arcs).
		Exec(ctx, snap); err != nil {
		return nil, 0, err
	}
	keys := make([]Key, len(arcs))
	for i, a := range arcs {
		keys[i] = a.Base().Key
	}
	return keys, now, nil
}

// ReadText returns the text of the Arc with key as snap holds it, and true. It returns
// false when snap holds no Arc with key, or holds a graph-mode one.
func (s *Service) ReadText(
	ctx context.Context,
	snap gorp.Snapshot,
	key Key,
) (resolver.Text, bool, error) {
	return readText(ctx, snap, s.table, key)
}

func readText(
	ctx context.Context,
	snap gorp.Snapshot,
	table *gorp.Table[Key, *Arc],
	key Key,
) (resolver.Text, bool, error) {
	var a Arc
	err := gorp.BindValue(table.NewRetrieve().
		Where(gorp.MatchKeys[Key, *Arc](key)), &a).
		Exec(ctx, snap)
	if errors.Is(err, query.ErrNotFound) {
		return resolver.Text{}, false, nil
	}
	if err != nil {
		return resolver.Text{}, false, err
	}
	b := a.Base()
	src, ok := b.Source.Variant.(TextSource)
	if !ok {
		return resolver.Text{}, false, nil
	}
	return resolver.Text{
		Source:  src.Text.Materialize().Raw,
		Project: b.Project,
	}, true, nil
}

// KeptChannels returns the keys of the channels that the last compile of the Arc with
// key read or wrote, as snap holds them. It returns query.ErrNotFound when snap holds
// no Arc with key.
func (s *Service) KeptChannels(
	ctx context.Context,
	snap gorp.Snapshot,
	key Key,
) ([]channel.Key, error) {
	var a Arc
	if err := gorp.BindValue(s.table.NewRetrieve().
		Where(gorp.MatchKeys[Key, *Arc](key)), &a).
		Exec(ctx, snap); err != nil {
		return nil, err
	}
	b := a.Base()
	return slices.Concat(b.Reads, b.Writes), nil
}

// AnalyzeText parses and analyzes src, a text of the Arc with key, as a compile of the
// Arc does, against a root that reads snap and records each lookup in lookups. It
// returns the scope at a line, counted from 1, and a column in runes, counted from 0,
// and whether src parses. For src that does not parse, each position gets a root that
// holds only the channels. A src that does not compile is not an error. AnalyzeText
// returns query.ErrNotFound when snap holds no Arc with key.
func (s *Service) AnalyzeText(
	ctx context.Context,
	snap gorp.Snapshot,
	lookups *resolver.Lookups,
	key Key,
	src string,
) (func(line, column int) *symbol.Symbol, bool, error) {
	var a Arc
	if err := gorp.BindValue(s.table.NewRetrieve().
		Where(gorp.MatchKeys[Key, *Arc](key)), &a).
		Exec(ctx, snap); err != nil {
		return nil, false, err
	}
	parsed, diag := arctext.Parse(arctext.Text{Raw: src})
	if parses := diag == nil || diag.Ok(); !parses {
		channels := symbol.NewRoot(
			resolver.NewChecked(s.cfg.Channel, snap, a.Base().Project, lookups),
			nil,
		)
		return func(int, int) *symbol.Symbol { return channels }, false, nil
	}
	scope, err := s.checkedRoot(ctx, snap, lookups, a.Base(), unitView{})
	if err != nil {
		return nil, false, err
	}
	analyze := arctext.Analyze
	if a.Type() == TypeModule {
		analyze = arctext.AnalyzeModule
	}
	inter, diag := analyze(ctx, parsed, scope.root)
	if diag != nil && !diag.Ok() {
		// A text that does not compile still holds the scopes that its edits bind in.
		s.cfg.L.Debug(
			"analyzed Arc text that does not compile",
			zap.Stringer("key", key),
			zap.Error(diag),
		)
	}
	return func(line, column int) *symbol.Symbol {
		return symbol.ScopeAt(inter.Symbols, line, column)
	}, true, nil
}

// EditText applies edits, whose offsets count the runes of the text of the Arc with
// key, through Apply. It writes them as InsertChar and DeleteChar actions of a replica
// that the Arc's document does not hold, with an empty dispatch key, so every open
// editor applies them, the one that sent the write included. The edits must not
// overlap. EditText returns a validation error for a graph-mode Arc, and
// query.ErrNotFound when no Arc has key.
func (w Writer) EditText(ctx context.Context, key Key, edits []arctext.Edit) error {
	var a Arc
	if err := gorp.BindValue(w.table.NewRetrieve().
		Where(gorp.MatchKeys[Key, *Arc](key)), &a).
		Exec(ctx, w.tx); err != nil {
		return err
	}
	b := a.Base()
	src, ok := b.Source.Variant.(TextSource)
	if !ok {
		return errWrongMode(b, ModeText)
	}
	inserts, deletes := arctext.EditDocument(src.Text.Doc, edits, rand.Uint32)
	acts := make([]Action, 0, len(deletes)+len(inserts))
	for _, op := range deletes {
		acts = append(acts, NewDeleteCharAction(DeleteCharPayload{ID: op.ID}))
	}
	for _, op := range inserts {
		acts = append(acts, NewInsertCharAction(InsertCharPayload{
			ID:     op.ID,
			Origin: op.Origin,
			Side:   op.Side,
			Char:   op.Char,
		}))
	}
	return w.WithDispatchKey("").Apply(ctx, key, acts...)
}

// moveStamps moves the write stamp of each Arc in keys when the transaction of w
// commits, before the write lock releases.
func (w Writer) moveStamps(keys ...Key) {
	gorp.BeforeCommit(w.tx, func(context.Context) error {
		w.written.Move(keys...)
		return nil
	})
}
