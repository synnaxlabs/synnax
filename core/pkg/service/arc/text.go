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

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/set"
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
		written := set.New(keys...)
		for c := range s.table.Changes(gorp.Commit{Changes: gorp.ChangesIn(snap)}) {
			written.Add(c.Key)
		}
		return written.Slice(), now, nil
	}
	now := s.written.Now()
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

// moveStamps moves the write stamp of each Arc in keys when the transaction of w
// commits, before the write lock releases.
func (w Writer) moveStamps(keys ...Key) {
	gorp.BeforeCommit(w.tx, func(context.Context) error {
		w.written.Move(keys...)
		return nil
	})
}
