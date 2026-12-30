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
	"slices"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/arc/directory"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/x/patch"
	"github.com/synnaxlabs/x/validate"
)

// CreateDirectory creates d in the directory parent, giving d a key when it has none,
// and a handle from its name when it has none. When parent is not the root, d takes the
// project of parent.
func (w Writer) CreateDirectory(
	ctx context.Context,
	d *directory.Directory,
	parent directory.Key,
) error {
	at, err := w.place(
		ctx, placement{}, placement{directory: parent, project: d.Project},
	)
	if err != nil {
		return err
	}
	if d.Handle, err = w.createEntry(ctx, at, directoryEntry(*d)); err != nil {
		return err
	}
	d.Parent, d.Project = &at.directory, at.project
	if err := w.directories.NewWriter(w.tx).Create(ctx, d); err != nil {
		return err
	}
	w.directoryDispatcher.Attach(
		w.tx, d.Key, directory.NewCreateAction(directory.CreatePayload{Directory: *d}),
	)
	return nil
}

// RenameDirectory gives the directory with key the given name.
func (w Writer) RenameDirectory(
	ctx context.Context,
	key directory.Key,
	name string,
) error {
	return w.ApplyDirectory(ctx, key, directory.NewSetAction(
		directory.SetPayload{Path: []string{"name"}, Value: name},
	))
}

// ApplyDirectory applies acts to the directory with key and attaches them to the
// transaction of w. A move into another directory takes the directory into the project
// of its parent, and a new project alone moves it to the root. Everything below the
// directory takes its new project. A second batch with an empty dispatch key holds the
// changes that acts do not name. A change to the root, and a name or a handle that the
// directory's parent cannot hold, are validation errors.
func (w Writer) ApplyDirectory(
	ctx context.Context,
	key directory.Key,
	acts ...directory.Action,
) error {
	if key == w.root {
		return errRoot("changed")
	}
	var (
		added []directory.Action
		moved bool
		// pathChanged is false for a new name alone, which no import path holds.
		pathChanged bool
		proj        *project.Key
	)
	if err := w.directories.NewWriter(w.tx).Update(ctx, key, func(
		d directory.Directory,
	) (directory.Directory, error) {
		next, err := directory.Reduce(d, acts...)
		if err != nil {
			return directory.Directory{}, err
		}
		if next.Parent == nil {
			return directory.Directory{}, validate.PathedError(
				validate.ErrRequired, "parent",
			)
		}
		at, err := w.placeEntry(
			ctx, directoryEntry(d), directoryEntry(next),
		)
		if err != nil {
			return directory.Directory{}, err
		}
		added = nil
		if at.directory != *next.Parent {
			added = append(added, directory.NewSetAction(directory.SetPayload{
				Path: []string{"parent"}, Value: at.directory,
			}))
		}
		if !sameProject(at.project, next.Project) {
			added = append(added, newDirectoryProjectAction(at.project))
		}
		moved, proj = !sameProject(at.project, d.Project), at.project
		pathChanged = moved || next.Handle != d.Handle ||
			at.directory != lo.FromPtr(d.Parent)
		next.Parent, next.Project = &at.directory, at.project
		return next, nil
	}); err != nil {
		return err
	}
	w.directoryDispatcher.Attach(w.tx, key, acts...)
	if len(added) > 0 {
		w.directoryDispatcher.WithDispatchKey("").Attach(w.tx, key, added...)
	}
	if pathChanged {
		w.pathChanges.Add(w.tx, struct{}{})
	}
	if !moved {
		return nil
	}
	return gorp.Derive(w.tx, func() error { return w.moveChildren(ctx, key, proj) })
}

// moveChildren moves each Arc and directory in the directory with key into p, the
// project that the directory has now. A child directory moves what it holds in turn.
func (w Writer) moveChildren(
	ctx context.Context,
	key directory.Key,
	p *project.Key,
) error {
	// The client that moved the directory did not send these changes.
	w = w.WithDispatchKey("")
	var dirs []directory.Directory
	if err := w.directories.NewRetrieve().
		Where(directory.MatchParents(key)).
		Entries(&dirs).
		Exec(ctx, w.tx); err != nil {
		return err
	}
	for _, d := range dirs {
		if err := w.ApplyDirectory(
			ctx, d.Key, newDirectoryProjectAction(p),
		); err != nil {
			return err
		}
	}
	var arcs []Arc
	if err := gorp.BindValues(w.table.NewRetrieve().
		Where(gorp.Match(func(_ gorp.Context, a *Arc) (bool, error) {
			return inDirectories(a, key), nil
		})), &arcs).
		Exec(ctx, w.tx); err != nil {
		return err
	}
	for _, a := range arcs {
		if err := w.Apply(ctx, a.Base().Key, newArcProjectAction(p)); err != nil {
			return err
		}
	}
	return nil
}

func newDirectoryProjectAction(p *project.Key) directory.Action {
	return newProjectAction(
		p,
		func(s patch.Set) directory.Action {
			return directory.NewSetAction(directory.SetPayload(s))
		},
		func(r patch.Remove) directory.Action {
			return directory.NewRemoveAction(directory.RemovePayload(r))
		},
	)
}

// DeleteDirectory deletes the empty directories with keys.
func (w Writer) DeleteDirectory(ctx context.Context, keys ...directory.Key) error {
	if slices.Contains(keys, w.root) {
		return errRoot("deleted")
	}
	if err := w.directories.NewWriter(w.tx).Delete(ctx, keys...); err != nil {
		return err
	}
	w.pathChanges.Add(w.tx, struct{}{})
	return nil
}
