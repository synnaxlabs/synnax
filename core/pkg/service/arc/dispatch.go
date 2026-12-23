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

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel/resolver"
	"github.com/synnaxlabs/x/crdt"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"go.uber.org/zap"
)

// Apply applies a sequence of actions to the Arc with the given key and attaches them
// to the transaction of w, so its commit carries them to the change channels with the
// dispatch key of w.
//
// When the Arc's text has gone quiet, Apply also reclaims the space held by tombstoned
// characters: it forgets the characters that were already dead before this apply and
// attaches that sweep as a second batch with an empty dispatch key, so every editor
// (including the originator, which skips its own echo) applies it.
//
// When the transaction of w commits, the Arc's task config gets a debounced rewrite, so
// a burst of edits produces one rewrite instead of one per edit. A text edit moves the
// Arc's last edit time only when the transaction commits.
//
// Apply returns a validation error when the reduced Arc fails Arc.Validate, or when a
// rename or a move leaves a name that the directory of the Arc cannot hold.
func (w Writer) Apply(ctx context.Context, key Key, acts ...Action) error {
	var (
		sweep       []Action
		module      bool
		pathChanged bool
	)
	if err := w.table.NewUpdate().Where(gorp.MatchKeys[Key, *Arc](key)).
		ChangeErr(func(_ gorp.Context, a *Arc) (*Arc, error) {
			sweep = nil
			var dead []crdt.ID
			src, isText := a.Base().Source.Variant.(TextSource)
			if isText && w.sweeper.quiet(key) {
				dead = w.sweeper.forgettable(src.Text.Doc)
			}
			prev := a.Base()
			reduced, err := Reduce(*a, acts...)
			if err != nil {
				return nil, err
			}
			*a = reduced
			if err := a.Validate(); err != nil {
				return nil, err
			}
			module = a.Type() == TypeModule
			next := a.Base()
			pathChanged = next.Name != prev.Name ||
				lo.FromPtr(next.Directory) != lo.FromPtr(prev.Directory)
			if pathChanged && next.Directory != nil {
				if err := w.validateEntry(
					ctx, *next.Directory, ResourceID(key), next.Name, module,
				); err != nil {
					return nil, err
				}
			}
			if len(dead) > 0 {
				sweep = []Action{
					NewForgetCharsAction(ForgetCharsPayload{IDs: dead}),
				}
				if reduced, err = Reduce(*a, sweep...); err != nil {
					return nil, err
				}
				*a = reduced
			}
			return a, nil
		}).Exec(ctx, w.tx); err != nil {
		return err
	}
	w.attach(key, acts, sweep, module && pathChanged, module)
	return nil
}

// attach registers the work that the commit of an Apply to key runs: the edit time, the
// dispatch of acts and sweep, and the resyncs. moved is true when a module changed its
// path.
func (w Writer) attach(key Key, acts, sweep []Action, moved, module bool) {
	// The edit time and the write stamp move before the lock releases, so a later
	// transaction cannot sweep the characters that this one deletes or read the new
	// text without its stamp.
	if containsTextEdit(acts) {
		gorp.BeforeCommit(w.tx, func(context.Context) error {
			w.sweeper.recordEdit(key)
			w.written.Move(key)
			return nil
		})
	}
	w.dispatcher.Attach(w.tx, key, acts...)
	if len(sweep) > 0 {
		w.dispatcher.WithDispatchKey("").Attach(w.tx, key, sweep...)
	}
	w.resyncs.Add(w.tx, key)
	if moved {
		w.pathChanges.Add(w.tx, struct{}{})
		return
	}
	if module && containsTextEdit(acts) {
		w.editedModules.Add(w.tx, key)
	}
}

// followCommit schedules the resyncs that c asked for, then drops the edit time and
// pending resync of each Arc that c deleted. It runs only for a commit, so a denied or
// failed write changes neither.
func (s *Service) followCommit(_ context.Context, c gorp.Commit) {
	for _, key := range s.resyncs.Of(c) {
		trigger(s.cfg.L, s.taskSync, syncKey{arc: key})
	}
	for _, key := range s.editedModules.Of(c) {
		trigger(s.cfg.L, s.importerSync, key)
	}
	if len(s.pathChanges.Of(c)) > 0 {
		trigger(s.cfg.L, s.pathSync, struct{}{})
	}
	for _, key := range s.deletes.Of(c) {
		s.sweeper.forget(key)
		s.taskSync.Forget(syncKey{arc: key})
		s.taskSync.Forget(syncKey{arc: key, fill: true})
		s.importerSync.Forget(key)
	}
}

// syncKey names a pending resync of the Arc with key arc. A fill, which a Core start
// schedules, stores only the Arc's channel lists.
type syncKey struct {
	arc  Key
	fill bool
}

// resync stores the channel lists of an Arc's compile and, unless k is a fill, rewrites
// an automation's task config or a module's compile status from its content. It runs on
// the task-sync debouncer and compiles the stored Arc before its transaction opens.
func (s *Service) resync(ctx context.Context, k syncKey) {
	s.withArc(ctx, k.arc, "failed to resync arc", func(a Arc) error {
		b, err := s.Build(ctx, k.arc)
		if errors.Is(err, resolver.ErrLookupsChanged) {
			trigger(s.cfg.L, s.taskSync, k)
			return nil
		}
		if err != nil {
			return err
		}
		return s.cfg.DB.WithTx(ctx, func(tx gorp.Tx) error {
			same, err := b.lookups.Unchanged(ctx, tx)
			if err != nil {
				return err
			}
			// A write committed after the compile. A write of a channel that the stored
			// lists do not hold schedules no resync of its own, so skip the write and
			// resync again.
			if !same {
				trigger(s.cfg.L, s.taskSync, k)
				return nil
			}
			if err := gorp.BindValue(s.table.NewRetrieve().
				Where(gorp.MatchKeys[Key, *Arc](k.arc)), &a).
				Exec(ctx, tx); err != nil {
				return err
			}
			if k.fill {
				return s.NewWriter(tx).syncKeys(ctx, a.Base(), b)
			}
			return s.NewWriter(tx).sync(ctx, a, b)
		})
	})
}

// FillLists schedules a fill of the channel lists of every stored Arc from its stored
// text. Call it once the stored text is current, after the migrations that rewrite it.
func (s *Service) FillLists(ctx context.Context) error {
	var arcs []Arc
	if err := gorp.BindValues(s.table.NewRetrieve(), &arcs).
		Exec(ctx, s.cfg.DB); err != nil {
		return err
	}
	for _, a := range arcs {
		if err := s.taskSync.Trigger(
			syncKey{arc: a.Base().Key, fill: true},
		); err != nil {
			return err
		}
	}
	return nil
}

// resyncImporters schedules a resync of every importer of the module with key. It runs
// on the importer-sync debouncer and reads committed state with no lock.
func (s *Service) resyncImporters(ctx context.Context, key Key) {
	s.withArc(ctx, key, "failed to resync arc importers", func(a Arc) error {
		path, err := s.pathOf(ctx, s.cfg.DB, a)
		if err != nil {
			return err
		}
		keys, err := s.importersOf(ctx, s.cfg.DB, path)
		for _, k := range keys {
			trigger(s.cfg.L, s.taskSync, syncKey{arc: k})
		}
		return err
	})
}

// withArc runs fn on the Arc with key, read with no lock. A debouncer callback has no
// caller to return errors to, so withArc logs them under msg.
func (s *Service) withArc(
	ctx context.Context,
	key Key,
	msg string,
	fn func(Arc) error,
) {
	var a Arc
	err := gorp.BindValue(s.table.NewRetrieve().
		Where(gorp.MatchKeys[Key, *Arc](key)), &a).
		Exec(ctx, s.cfg.DB)
	if err == nil {
		err = fn(a)
	}
	if failed(err) {
		s.cfg.L.Error(msg, zap.Error(err), zap.Stringer("key", key))
	}
}

// failed reports whether a debouncer callback should log err. A cancelled context (the
// service closed) and a deleted Arc are not failures.
func failed(err error) bool {
	return err != nil && !errors.Is(err, context.Canceled) &&
		!errors.Is(err, query.ErrNotFound)
}
