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

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/set"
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
		written := set.New(keys...)
		for c := range s.table.Changes(gorp.Commit{Changes: gorp.ChangesIn(snap)}) {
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
