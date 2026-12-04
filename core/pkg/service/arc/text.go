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
	"sync"

	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/symbol"
	arctext "github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
)

// TextWritten returns the keys of the text-mode Arcs whose text a commit changed after
// the stamp since, and the newest stamp, for a later call to pass as since. A key can
// name an Arc that a commit deleted. A zero since returns every text-mode Arc in snap,
// and only a zero since reads snap. Called under a snapshot or the write lock, its
// answer agrees with what snap reads.
func (s *Service) TextWritten(
	ctx context.Context,
	snap gorp.Snapshot,
	since uint64,
) ([]Key, uint64, error) {
	if since != 0 {
		keys, now := s.written.since(since)
		return keys, now, nil
	}
	now := s.written.now()
	var arcs []Arc
	if err := s.table.NewRetrieve().
		Where(gorp.Match(func(_ gorp.Context, a *Arc) (bool, error) {
			_, ok := a.Base().Source.Variant.(TextSource)
			return ok, nil
		})).
		Entries(&arcs).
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
) (string, bool, error) {
	var a Arc
	err := s.table.NewRetrieve().
		Where(gorp.MatchKeys[Key, Arc](key)).
		Entry(&a).
		Exec(ctx, snap)
	if errors.Is(err, query.ErrNotFound) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	src, ok := a.Base().Source.Variant.(TextSource)
	if !ok {
		return "", false, nil
	}
	return src.Text.Materialize().Raw, true, nil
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
	lookups *channel.Lookups,
	key Key,
	src string,
) (func(line, column int) *symbol.Symbol, bool, error) {
	var a Arc
	if err := s.table.NewRetrieve().
		Where(gorp.MatchKeys[Key, Arc](key)).
		Entry(&a).
		Exec(ctx, snap); err != nil {
		return nil, false, err
	}
	cfg := parser.Config{AllowDashedNames: s.AllowDashedNames()}
	parsed, diag := arctext.Parse(arctext.Text{Raw: src}, cfg)
	if diag != nil {
		channels := symbol.NewRoot(
			s.cfg.Channel.NewCheckedResolver(snap, lookups),
			nil,
			symbol.WithParserConfig(cfg),
		)
		return func(int, int) *symbol.Symbol { return channels }, false, nil
	}
	analyze := arctext.Analyze
	if a.Type() == TypeModule {
		analyze = arctext.AnalyzeModule
	}
	// A text that does not compile still holds the scopes that its edits bind in.
	inter, _ := analyze(ctx, parsed, s.NewRoot(snap, lookups), cfg)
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
	if err := w.table.NewRetrieve().
		Where(gorp.MatchKeys[Key, Arc](key)).
		Entry(&a).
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
		w.written.move(keys...)
		return nil
	})
}

// writeStamps holds the write stamp of each Arc whose text a commit wrote. A commit
// moves its stamps under the write lock, so a reader under a snapshot or the write lock
// sees the stamp of every text that it reads. It is safe for concurrent use.
type writeStamps struct {
	mu sync.Mutex
	// last is the newest stamp. It starts at 1, never the zero since that asks for
	// every Arc.
	last uint64
	of   map[Key]uint64
}

func newWriteStamps() *writeStamps {
	return &writeStamps{last: 1, of: make(map[Key]uint64)}
}

// move gives each Arc in keys a new stamp.
func (w *writeStamps) move(keys ...Key) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.last++
	for _, k := range keys {
		w.of[k] = w.last
	}
}

// since returns the Arcs whose stamp is newer than since, and the newest stamp.
func (w *writeStamps) since(since uint64) ([]Key, uint64) {
	w.mu.Lock()
	defer w.mu.Unlock()
	var keys []Key
	for k, stamp := range w.of {
		if stamp > since {
			keys = append(keys, k)
		}
	}
	return keys, w.last
}

// now returns the newest stamp.
func (w *writeStamps) now() uint64 {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.last
}
