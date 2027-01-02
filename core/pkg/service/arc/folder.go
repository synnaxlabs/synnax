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

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/arc/folder"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/x/patch"
	"github.com/synnaxlabs/x/validate"
)

// CreateFolder creates d in the folder parent, giving d a key when it has none,
// and a handle from its name when it has none. When parent is not the root, d takes the
// project of parent.
func (w Writer) CreateFolder(
	ctx context.Context,
	d *folder.Folder,
	parent folder.Key,
) error {
	at, err := w.place(
		ctx, placement{}, placement{folder: parent, project: d.Project},
	)
	if err != nil {
		return err
	}
	if d.Handle, err = w.createEntry(ctx, at, folderEntry(*d)); err != nil {
		return err
	}
	d.Parent, d.Project = &at.folder, at.project
	if err := w.folders.NewWriter(w.tx).Create(ctx, d); err != nil {
		return err
	}
	w.folderDispatcher.Attach(
		w.tx, d.Key, folder.NewCreateAction(folder.CreatePayload{Folder: *d}),
	)
	return nil
}

// ApplyFolder applies acts to the folder with key and attaches them to the
// transaction of w. A move into another folder takes the folder into the project
// of its parent, and a new project alone moves it to the root. Everything below the
// folder takes its new project. The handle follows a new name until a person sets one.
// A second batch with an empty dispatch key holds the changes that acts do not name.
// Each import of a module below the folder takes the new path of the folder. A change
// to the root, and a name or a handle that the folder's parent cannot hold, are
// validation errors.
func (w Writer) ApplyFolder(
	ctx context.Context,
	key folder.Key,
	acts ...folder.Action,
) error {
	if key == w.root {
		return errRoot("changed")
	}
	var (
		added       []folder.Action
		moved       bool
		prev, final folder.Folder
		// pathChanged is false for a new name alone, which no import path holds.
		pathChanged bool
		proj        *project.Key
	)
	if err := w.folders.NewWriter(w.tx).Update(ctx, key, func(
		d folder.Folder,
	) (folder.Folder, error) {
		next, err := folder.Reduce(d, acts...)
		if err != nil {
			return folder.Folder{}, err
		}
		if next.Parent == nil {
			return folder.Folder{}, validate.PathedError(
				validate.ErrRequired, "parent",
			)
		}
		at, h, err := w.placeEntry(
			ctx,
			folderEntry(d),
			folderEntry(next),
			slices.ContainsFunc(acts, func(a folder.Action) bool {
				return a.Set != nil && setsHandle(a.Set.Path)
			}),
		)
		if err != nil {
			return folder.Folder{}, err
		}
		added = nil
		if at.folder != *next.Parent {
			added = append(added, folder.NewSetAction(folder.SetPayload{
				Path: []string{"parent"}, Value: at.folder,
			}))
		}
		if !sameProject(at.project, next.Project) {
			added = append(added, newFolderProjectAction(at.project))
		}
		if h != next.Handle {
			next.Handle = h
			added = append(added, folder.NewSetAction(folder.SetPayload{
				Path: []string{"handle"}, Value: h,
			}))
		}
		moved, proj = !sameProject(at.project, d.Project), at.project
		pathChanged = moved || next.Handle != d.Handle ||
			at.folder != lo.FromPtr(d.Parent)
		next.Parent, next.Project = &at.folder, at.project
		prev, final = d, next
		return next, nil
	}); err != nil {
		return err
	}
	w.folderDispatcher.Attach(w.tx, key, acts...)
	if len(added) > 0 {
		w.folderDispatcher.WithDispatchKey("").Attach(w.tx, key, added...)
	}
	if !pathChanged {
		return nil
	}
	w.pathChanges.Add(w.tx, struct{}{})
	return gorp.Derive(w.tx, func() error {
		if w.holdImports {
			if moved {
				return w.moveChildren(ctx, key, proj)
			}
			return nil
		}
		move, err := w.importMoveOf(ctx, folderEntry(prev), folderEntry(final))
		if err != nil {
			return err
		}
		// A move of the children changes the project of an importer below the folder,
		// so what each importer saw is read first.
		importers, err := w.importersOf(ctx, move)
		if err != nil {
			return err
		}
		if moved {
			if err = w.moveChildren(ctx, key, proj); err != nil {
				return err
			}
		}
		return w.followImports(ctx, move, importers)
	})
}

// moveChildren moves each Arc and folder in the folder with key into p, the
// project that the folder has now. A child folder moves what it holds in turn.
func (w Writer) moveChildren(
	ctx context.Context,
	key folder.Key,
	p *project.Key,
) error {
	// The client that moved the folder did not send these changes.
	w = w.WithDispatchKey("")
	var folders []folder.Folder
	if err := w.folders.NewRetrieve().
		Where(folder.MatchParents(key)).
		Entries(&folders).
		Exec(ctx, w.tx); err != nil {
		return err
	}
	for _, d := range folders {
		if err := w.ApplyFolder(
			ctx, d.Key, newFolderProjectAction(p),
		); err != nil {
			return err
		}
	}
	var arcs []Arc
	if err := gorp.BindValues(w.table.NewRetrieve().
		Where(gorp.Match(func(_ gorp.Context, a *Arc) (bool, error) {
			return inFolders(a, key), nil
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

func newFolderProjectAction(p *project.Key) folder.Action {
	return newProjectAction(
		p,
		func(s patch.Set) folder.Action {
			return folder.NewSetAction(folder.SetPayload(s))
		},
		func(r patch.Remove) folder.Action {
			return folder.NewRemoveAction(folder.RemovePayload(r))
		},
	)
}

// DeleteFolder deletes the empty folders with keys.
func (w Writer) DeleteFolder(ctx context.Context, keys ...folder.Key) error {
	if slices.Contains(keys, w.root) {
		return errRoot("deleted")
	}
	if err := w.folders.NewWriter(w.tx).Delete(ctx, keys...); err != nil {
		return err
	}
	w.pathChanges.Add(w.tx, struct{}{})
	return nil
}
