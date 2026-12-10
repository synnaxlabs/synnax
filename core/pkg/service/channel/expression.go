// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package channel

import (
	"context"

	acontext "github.com/synnaxlabs/arc/analyzer/context"
	"github.com/synnaxlabs/arc/analyzer/statement"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/validate"
)

// ExpressionsWritten returns the keys of the calculated channels whose expression a
// commit wrote after the stamp since, and of every channel that the transaction that
// snap reads through has written so far, and the newest stamp, for a later call to pass
// as since. A key can name a channel that a commit deleted, or one that is not
// calculated. A zero since returns every calculated channel in snap, and only a zero
// since reads snap. Called under a snapshot or the write lock, its answer agrees with
// what snap reads.
func (s *Service) ExpressionsWritten(
	ctx context.Context,
	snap gorp.Snapshot,
	since uint64,
) (Keys, uint64, error) {
	if since != 0 {
		keys, now := s.expressions.Since(since)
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
	now := s.expressions.Now()
	var channels []Channel
	if err := s.table.NewRetrieve().
		Where(gorp.Match(func(_ gorp.Context, c *Channel) (bool, error) {
			return c.IsCalculated(), nil
		})).
		Entries(&channels).
		Exec(ctx, snap); err != nil {
		return nil, 0, err
	}
	return KeysFromChannels(channels), now, nil
}

// ReadExpression returns the expression of the calculated channel with key as snap
// holds it, and true. It returns false when snap holds no channel with key, or holds
// one that is not calculated.
func (s *Service) ReadExpression(
	ctx context.Context,
	snap gorp.Snapshot,
	key Key,
) (string, bool, error) {
	var c Channel
	err := s.table.NewRetrieve().
		Where(gorp.MatchKeys[Key, Channel](key)).
		Entry(&c).
		Exec(ctx, snap)
	if errors.Is(err, query.ErrNotFound) {
		return "", false, nil
	}
	if err != nil || !c.IsCalculated() {
		return "", false, err
	}
	return c.Expression, true, nil
}

// AnalyzeExpression parses and analyzes src, an expression of a calculated channel, as
// a compile of the channel does, against channels that snap holds, and records each
// lookup in lookups. It returns the scope at a line of src, counted from 1, and a
// column in runes, counted from 0, and whether src parses. For src that does not parse,
// each position gets a root that holds only the channels. A src that does not compile
// is not an error.
func (s *Service) AnalyzeExpression(
	ctx context.Context,
	snap gorp.Snapshot,
	lookups *Lookups,
	src string,
) (func(line, column int) *symbol.Symbol, bool, error) {
	cfg := parser.Config{AllowDashedNames: !s.ShouldValidateNames()}
	resolver := s.NewCheckedResolver(snap, lookups)
	block, err := parser.ParseBlock("{"+src+"}", cfg)
	if parses := err == nil; !parses {
		channels := symbol.NewRoot(resolver, nil, symbol.WithParserConfig(cfg))
		return func(int, int) *symbol.Symbol { return channels }, false, nil
	}
	root := NewCalculationRoot(resolver, cfg)
	statement.AnalyzeFunctionBody(acontext.NewRoot(ctx, block, root).WithConfig(cfg))
	return func(line, column int) *symbol.Symbol {
		// The block's "{" shifts the first line one column right.
		if line == 1 {
			column++
		}
		return symbol.ScopeAt(root, line, column)
	}, true, nil
}

// EditExpression applies edits, whose offsets count the runes of the expression of the
// calculated channel with key, and keeps its data type. It does not compile the new
// expression, so an edit of an expression that does not compile succeeds; the
// calculation reports the compile when it runs. The edits must not overlap.
// EditExpression returns a validation error for a channel that is not calculated, and
// query.ErrNotFound when no channel has key.
func (w Writer) EditExpression(ctx context.Context, key Key, edits []text.Edit) error {
	var c Channel
	if err := w.svc.table.NewRetrieve().
		Where(gorp.MatchKeys[Key, Channel](key)).
		Entry(&c).
		Exec(ctx, w.tx); err != nil {
		return err
	}
	if !c.IsCalculated() {
		return errors.Wrapf(validate.ErrValidation, "%q is not calculated", c.Name)
	}
	c.Expression = text.Rewrite(c.Expression, edits)
	if err := w.svc.table.NewCreate().Entry(&c).Exec(ctx, w.tx); err != nil {
		return err
	}
	w.stampExpressions(key)
	w.dispatcher.Attach(w.tx, key, NewSetAction(SetPayload{
		Path:  []string{"expression"},
		Value: c.Expression,
	}))
	return nil
}

// stampExpressions moves the expression stamp of each channel in keys when the
// transaction of w commits, before the write lock releases.
func (w Writer) stampExpressions(keys ...Key) {
	if len(keys) == 0 {
		return
	}
	gorp.BeforeCommit(w.tx, func(context.Context) error {
		w.svc.expressions.Move(keys...)
		return nil
	})
}
