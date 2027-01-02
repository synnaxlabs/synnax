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
	"slices"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel/resolver"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/x/crdt"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/patch"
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
// A move into another folder takes the Arc into the project of the folder, and a
// new project alone moves it to the root folder. The handle follows a new name until a
// person sets one. Apply attaches each of these changes as a batch with an empty
// dispatch key too. In the same transaction, it moves the Arc's task into the new
// project and drops from the Arc's channel lists each channel that the new project does
// not see. When the path of a module changes, each import of it takes the new path, in
// the text of every Arc that still sees the module.
//
// Apply returns a validation error when the reduced Arc fails Arc.Validate, or when a
// rename, a new handle, or a move leaves a name or a handle that the folder of the
// Arc cannot hold.
func (w Writer) Apply(ctx context.Context, key Key, acts ...Action) error {
	var (
		sweep, added []Action
		module       bool
		pathChanged  bool
		prev, next   Base
	)
	if err := w.table.NewUpdate().Where(gorp.MatchKeys[Key, *Arc](key)).
		ChangeErr(func(_ gorp.Context, a *Arc) (*Arc, error) {
			sweep = nil
			var dead []crdt.ID
			src, isText := a.Base().Source.Variant.(TextSource)
			if isText && w.sweeper.quiet(key) {
				dead = w.sweeper.forgettable(src.Text.Doc)
			}
			prev = a.Base()
			reduced, err := Reduce(*a, acts...)
			if err != nil {
				return nil, err
			}
			*a = reduced
			if err := a.Validate(); err != nil {
				return nil, err
			}
			module = a.Type() == TypeModule
			if added, pathChanged, err = w.placeArc(ctx, prev, a, acts); err != nil {
				return nil, err
			}
			next = a.Base()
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
	w.attach(key, acts, slices.Concat(added, sweep), module && pathChanged, module)
	return gorp.Derive(w.tx, func() error {
		if !sameProject(prev.Project, next.Project) {
			if err := w.dropUnseen(ctx, next); err != nil {
				return err
			}
			if err := w.moveTasks(ctx, next); err != nil {
				return err
			}
		}
		if !module || !pathChanged || next.Folder == nil || w.holdImports {
			return nil
		}
		move, err := w.importMoveOf(ctx, baseEntry(prev), baseEntry(next))
		if err != nil {
			return err
		}
		importers, err := w.importersOf(ctx, move)
		if err != nil {
			return err
		}
		return w.followImports(ctx, move, importers)
	})
}

// placeArc moves a, the result of the edit acts of the Arc prev, to where the edit
// leaves it, with the handle that it has there (Writer.placeEntry). It returns the
// actions of the changes that the edit did not make, and whether the path of the Arc or
// who sees it changed.
func (w Writer) placeArc(
	ctx context.Context,
	prev Base,
	a *Arc,
	acts []Action,
) ([]Action, bool, error) {
	next := a.Base()
	was, is := baseEntry(prev), baseEntry(next)
	from, to := was.placement(), is.placement()
	pathChanged := is.handle != was.handle || to.folder != from.folder ||
		!sameProject(to.project, from.project)
	if !pathChanged && is.name == was.name {
		return nil, false, nil
	}
	if next.Folder == nil {
		return nil, true, nil
	}
	set := slices.ContainsFunc(acts, func(a Action) bool {
		return a.Set != nil && setsHandle(a.Set.Path)
	})
	at, h, err := w.placeEntry(ctx, was, is, set)
	if err != nil {
		return nil, false, err
	}
	var added []Action
	if at.folder != to.folder {
		added = append(added, NewSetFolderAction(
			SetFolderPayload{Folder: at.folder},
		))
	}
	if !sameProject(at.project, to.project) {
		added = append(added, newArcProjectAction(at.project))
	}
	if h != next.Handle {
		next.Handle, pathChanged = h, true
		added = append(added, NewSetAction(SetPayload{
			Path: []string{"handle"}, Value: h,
		}))
	}
	next.Folder, next.Project = &at.folder, at.project
	a.SetBase(next)
	return added, pathChanged, nil
}

// setsHandle reports whether a set action at path sets the handle of an entry.
func setsHandle(path []string) bool { return slices.Equal(path, []string{"handle"}) }

func newArcProjectAction(p *project.Key) Action {
	return newProjectAction(
		p,
		func(s patch.Set) Action { return NewSetAction(SetPayload(s)) },
		func(r patch.Remove) Action { return NewRemoveAction(RemovePayload(r)) },
	)
}

// attach registers the work that the commit of an Apply to key runs: the edit time, the
// dispatch of acts and of added, the actions that the Core adds, and the resyncs. moved
// is true when a module changed its path or who sees it.
func (w Writer) attach(key Key, acts, added []Action, moved, module bool) {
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
	if len(added) > 0 {
		w.dispatcher.WithDispatchKey("").Attach(w.tx, key, added...)
	}
	w.resyncs.add(w.tx, key)
	if moved {
		w.pathChanges.Add(w.tx, struct{}{})
		return
	}
	if module && (containsTextEdit(acts) || followsUnit(acts)) {
		w.editedModules.add(w.tx, key)
	}
}

// followCommit schedules the resyncs that c asked for, then drops the edit time and
// pending resync of each Arc that c deleted. It runs only for a commit, so a denied or
// failed write changes neither.
func (s *Service) followCommit(_ context.Context, c gorp.Commit) {
	for _, key := range s.resyncs.attachment.Of(c) {
		trigger(s.cfg.L, s.taskSync, syncKey{arc: key})
	}
	for _, key := range s.editedModules.attachment.Of(c) {
		trigger(s.cfg.L, s.importerSync, key)
	}
	if len(s.pathChanges.Of(c)) > 0 {
		trigger(s.cfg.L, s.pathSync, struct{}{})
	}
	for _, key := range s.deletes.Of(c) {
		s.sweeper.forget(key)
		s.resyncs.release(key)
		s.editedModules.release(key)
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
// an automation's task config or a module's compile status from its content. It then
// also makes an Arc that does the same with the units it ignores follow them. It runs
// on the task-sync debouncer and compiles the stored Arc before its transaction opens.
func (s *Service) resync(ctx context.Context, k syncKey) {
	settle := s.settle
	if k.fill {
		settle = nil
	}
	s.withArc(ctx, k.arc, "failed to resync arc", func(a Arc) error {
		b, err := s.build(ctx, k.arc, settle)
		if errors.Is(err, resolver.ErrLookupsChanged) {
			trigger(s.cfg.L, s.taskSync, k)
			return nil
		}
		if err != nil {
			return err
		}
		if err = s.cfg.DB.WithTx(ctx, func(tx gorp.Tx) error {
			same, err := b.lookups.Unchanged(ctx, tx)
			if err != nil {
				return err
			}
			// A write or a delete of the Arc committed after the compile. A write of a
			// channel that the stored lists do not hold schedules no resync of its own,
			// so skip the write and resync again.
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
				err = s.NewWriter(tx).syncKeys(ctx, a.Base(), b)
			} else {
				err = s.NewWriter(tx).sync(ctx, a, b)
			}
			// Under the write lock, no edit can add the Arc again before the release.
			if err == nil && b.err == nil {
				s.resyncs.release(k.arc)
			}
			return err
		}); err != nil {
			s.resyncs.hold(k.arc)
		}
		return err
	})
}

// schedule schedules the resync k of an Arc whose channel lists can differ from its
// source.
func (s *Service) schedule(k syncKey) {
	s.resyncs.hold(k.arc)
	trigger(s.cfg.L, s.taskSync, k)
}

// StoreLists stores the channel lists of every Arc in tx from its stored text. An Arc
// that does not compile keeps its lists.
func (s *Service) StoreLists(ctx context.Context, tx gorp.Tx) error {
	var arcs []Arc
	if err := gorp.BindValues(s.table.NewRetrieve(), &arcs).Exec(ctx, tx); err != nil {
		return err
	}
	w := s.NewWriter(tx)
	for _, a := range arcs {
		base := a.Base()
		b, err := s.buildIn(ctx, tx, new(resolver.Lookups), base.Key)
		if err != nil {
			return err
		}
		if err = w.syncKeys(ctx, base, b); err != nil {
			return err
		}
	}
	return nil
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
		key := a.Base().Key
		s.resyncs.hold(key)
		if err := s.taskSync.Trigger(syncKey{arc: key, fill: true}); err != nil {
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
		keys, err := s.importersOf(
			ctx, s.cfg.DB, modulePath{project: a.Base().Project, path: path},
		)
		for _, k := range keys {
			s.schedule(syncKey{arc: k})
		}
		if err == nil {
			s.editedModules.release(key)
		}
		return err
	})
}

// withArc runs fn with no lock on the Arc with key, and ends the hold of an Arc that
// does not exist. A debouncer callback has no caller to return errors to, so withArc
// logs them under msg.
func (s *Service) withArc(
	ctx context.Context,
	key Key,
	msg string,
	fn func(Arc) error,
) {
	var a Arc
	err := s.cfg.DB.WithSnapshot(ctx, func(snap gorp.Snapshot) error {
		err := gorp.BindValue(s.table.NewRetrieve().
			Where(gorp.MatchKeys[Key, *Arc](key)), &a).
			Exec(ctx, snap)
		// A callback that read the Arc before its delete can hold it after. No
		// transaction can restore the Arc before the snapshot ends.
		if errors.Is(err, query.ErrNotFound) {
			s.resyncs.release(key)
		}
		return err
	})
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
