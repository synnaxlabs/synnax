// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package calculation

import (
	"context"
	"slices"

	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/calculation/compiler"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/channel/resolver"
	"github.com/synnaxlabs/x/diagnostics"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/set"
)

// TextWritten returns the keys of the calculations whose expression a commit wrote
// after the stamp since, and of every calculation that the transaction that snap reads
// through has written so far, and the newest stamp, for a later call to pass as since.
// A key can name a calculation that a commit deleted. A zero since returns every
// calculation in snap, and only a zero since reads snap. Called under a snapshot or the
// write lock, its answer agrees with what snap reads, except that a calculation that a
// cascade deletes shows only once its commit returns.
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
	var calcs []Calculation
	if err := gorp.BindValues(s.table.NewRetrieve(), &calcs).
		Exec(ctx, snap); err != nil {
		return nil, 0, err
	}
	keys := make([]Key, len(calcs))
	for i, c := range calcs {
		keys[i] = c.Key
	}
	return keys, now, nil
}

// ReadText returns the expression of the calculation with key as snap holds it, and
// true. It returns false when snap holds no calculation with key.
func (s *Service) ReadText(
	ctx context.Context,
	snap gorp.Snapshot,
	key Key,
) (resolver.Text, bool, error) {
	c, err := s.read(ctx, snap, key)
	if errors.Is(err, query.ErrNotFound) {
		return resolver.Text{}, false, nil
	}
	if err != nil {
		return resolver.Text{}, false, err
	}
	output, err := s.output(ctx, snap, c)
	if err != nil {
		return resolver.Text{}, false, err
	}
	return resolver.Text{
		Source:  c.Expression,
		Project: output.Project,
		Output:  c.Output,
	}, true, nil
}

// KeptChannels returns the keys of the channels that the calculation with key reads, as
// snap holds them. It returns query.ErrNotFound when snap holds no calculation with
// key.
func (s *Service) KeptChannels(
	ctx context.Context,
	snap gorp.Snapshot,
	key Key,
) ([]channel.Key, error) {
	c, err := s.read(ctx, snap, key)
	return c.Reads, err
}

// AnalyzeText analyzes src, an expression of the calculation with key, through the
// analyzer that a compile of the calculation runs, against channels that snap holds,
// and records each lookup in lookups. It returns the scope at a line of src, counted
// from 1, and a column in runes, counted from 0, and whether src parses. For src that
// does not parse, each position gets a root that holds only the channels. A src that
// does not compile is not an error. AnalyzeText returns query.ErrNotFound when snap
// holds no calculation with key.
func (s *Service) AnalyzeText(
	ctx context.Context,
	snap gorp.Snapshot,
	lookups *resolver.Lookups,
	key Key,
	src string,
) (func(line, column int) *symbol.Symbol, bool, error) {
	c, err := s.read(ctx, snap, key)
	if err != nil {
		return nil, false, err
	}
	output, err := s.output(ctx, snap, c)
	if err != nil {
		return nil, false, err
	}
	symbols := resolver.NewChecked(
		s.channels, snap, output.Project, lookups, c.Units...,
	)
	result, err := s.newAnalyzer(
		snap,
		resolver.ForEvery(symbols),
		lookups,
	).AnalyzeExpression(
		ctx,
		output,
		src,
		compiler.HasDerivative(c.Operations),
		c.Units,
		c.Reads...,
	)
	_, diagnosed := errors.AsType[*diagnostics.Diagnostics](err)
	if err != nil && !diagnosed {
		return nil, false, err
	}
	if !result.Scoped() {
		channels := symbol.NewRoot(symbols, nil)
		return func(int, int) *symbol.Symbol { return channels }, false, nil
	}
	return result.ScopeAt, true, nil
}

// EditText applies edits, whose offsets count the runes of the expression of the
// calculation with key, and compiles the result as a heal of a channel path does. The
// edits must not overlap. It returns an error wrapping query.ErrNotFound when no
// calculation has key.
func (w Writer) EditText(ctx context.Context, key Key, edits []text.Edit) error {
	c, err := w.svc.read(ctx, w.tx, key)
	if err != nil {
		return err
	}
	reads, primary := slices.Clone(c.Reads), c.Primary
	c.Expression = text.Rewrite(c.Expression, edits)
	next, err := w.rewrite(ctx, c)
	if err != nil {
		return err
	}
	if !sameKeys(next.Reads, reads) || !samePrimary(next.Primary, primary) {
		w.svc.recomputed.Add(w.tx, next.Output)
	}
	return nil
}

// read returns the calculation with key as snap holds it.
func (s *Service) read(
	ctx context.Context,
	snap gorp.Snapshot,
	key Key,
) (Calculation, error) {
	var c Calculation
	err := gorp.BindValue(s.table.NewRetrieve().
		Where(gorp.MatchKeys[Key, *Calculation](key)), &c).
		Exec(ctx, snap)
	return c, err
}

// moveStamps moves the write stamp of each calculation in keys when tx commits, before
// the write lock releases.
func (s *Service) moveStamps(tx gorp.Tx, keys ...Key) {
	if len(keys) == 0 {
		return
	}
	gorp.BeforeCommit(tx, func(context.Context) error {
		s.written.Move(keys...)
		return nil
	})
}

// moveCascadeStamps moves the write stamp of each calculation that a commit deletes by
// a cascade, such as the delete of its output, which runs no code of the service.
func (s *Service) moveCascadeStamps(
	_ context.Context,
	changes gorp.TxReader[Key, *Calculation],
) {
	for c := range changes {
		if c.Kind == gorp.ChangeDelete && c.Derived {
			s.written.Move(c.Key)
		}
	}
}
