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
	"uuid"

	"github.com/samber/lo"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/arc/folder"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/validate"
)

// Move moves the Arcs and folders with ids from folder from to folder to, and
// into the project of to unless to is the root. An entry not in from is a validation
// error.
func (w Writer) Move(
	ctx context.Context,
	from, to folder.Key,
	ids ...resource.ID,
) error {
	var arcKeys, folderKeys []uuid.UUID
	for _, id := range ids {
		switch {
		case id == folder.ResourceID(w.root):
			return errRoot("moved")
		case id == folder.ResourceID(to):
			return errors.Wrap(
				validate.ErrValidation, "a folder cannot move into itself",
			)
		case id.Type != resource.TypeArc &&
			id.Type != resource.TypeArcFolder:
			return errors.Wrapf(
				validate.ErrValidation, "a %s cannot go in an Arc folder", id.Type,
			)
		}
		key, err := resource.ParseUUIDKey(id)
		if err != nil {
			return err
		}
		if id.Type == resource.TypeArc {
			arcKeys = append(arcKeys, key)
		} else {
			folderKeys = append(folderKeys, key)
		}
	}
	entries, err := w.retrieveEntries(ctx, arcKeys, folderKeys)
	if err != nil {
		return err
	}
	if dups := lo.FindDuplicatesBy(entries, func(e entry) string {
		return e.name
	}); len(dups) > 0 {
		return errNameUsed(dups[0].name)
	}
	for _, e := range entries {
		if e.parent == nil || *e.parent != from {
			return errors.Wrapf(
				validate.ErrValidation, "%q is not in the source folder", e.name,
			)
		}
	}
	for _, key := range folderKeys {
		if err := w.ApplyFolder(ctx, key, folder.NewSetAction(
			folder.SetPayload{Path: []string{"parent"}, Value: to},
		)); err != nil {
			return err
		}
	}
	set := NewSetFolderAction(SetFolderPayload{Folder: to})
	for _, key := range arcKeys {
		if err := w.Apply(ctx, key, set); err != nil {
			return err
		}
	}
	return nil
}

// entry is an Arc or a folder as the folder that holds it sees it.
type entry struct {
	id     resource.ID
	name   string
	parent *folder.Key
}

func (w Writer) retrieveEntries(
	ctx context.Context,
	arcKeys, folderKeys []uuid.UUID,
) ([]entry, error) {
	var (
		arcs    []Arc
		folders []folder.Folder
	)
	if len(arcKeys) > 0 {
		if err := gorp.BindValues(w.table.NewRetrieve().
			Where(gorp.MatchKeys[Key, *Arc](arcKeys...)), &arcs).
			Exec(ctx, w.tx); err != nil {
			return nil, err
		}
	}
	if len(folderKeys) > 0 {
		if err := w.folders.NewRetrieve().
			Where(folder.MatchKeys(folderKeys...)).
			Entries(&folders).
			Exec(ctx, w.tx); err != nil {
			return nil, err
		}
	}
	entries := make([]entry, 0, len(arcs)+len(folders))
	for _, a := range arcs {
		entries = append(entries, arcEntry(a))
	}
	for _, d := range folders {
		entries = append(entries, folderEntry(d))
	}
	return entries, nil
}

func arcEntry(a Arc) entry {
	b := a.Base()
	return entry{id: a.ResourceID(), name: b.Name, parent: b.Folder}
}

func folderEntry(d folder.Folder) entry {
	return entry{id: d.ResourceID(), name: d.Name, parent: d.Parent}
}

// placement is the place of an entry: the folder that holds it, and its project, nil
// for a global entry.
type placement struct {
	folder  folder.Key
	project *project.Key
}

// place returns where an entry goes when an edit moves it from prev to next. Below the
// root, an entry has the project of its folder. So a new folder moves the entry
// into its project, and a new project with the same folder moves the entry to the
// root. A folder that does not exist stays, since the write of the entry refuses it.
func (w Writer) place(ctx context.Context, prev, next placement) (placement, error) {
	if next.folder == w.root {
		return next, nil
	}
	var d folder.Folder
	if err := w.folders.NewRetrieve().
		Where(folder.MatchKeys(next.folder)).
		Entry(&d).
		Exec(ctx, w.tx); err != nil {
		return next, errors.Skip(err, query.ErrNotFound)
	}
	if sameProject(d.Project, next.project) {
		return next, nil
	}
	if next.folder == prev.folder {
		next.folder = w.root
		return next, nil
	}
	next.project = d.Project
	return next, nil
}

// placeEntry returns where an edit that moves the entry id from prev to next leaves it
// (Writer.place), and checks its name there as validateEntry does. A change of the
// project alone, below the root, needs no check: the whole folder changed project.
func (w Writer) placeEntry(
	ctx context.Context,
	prev, next placement,
	renamed bool,
	id resource.ID,
	name string,
	identifier bool,
) (placement, error) {
	at, err := w.place(ctx, prev, next)
	if err != nil {
		return placement{}, err
	}
	if !renamed && at.folder == prev.folder && at.folder != w.root {
		return at, nil
	}
	return at, w.validateEntry(ctx, at, id, name, identifier)
}

// validateEntry checks name for the entry id placed at. The name of an identifier entry
// must be an identifier. Directly below the root, the entries of another project may
// hold name, and the global entries may not.
func (w Writer) validateEntry(
	ctx context.Context,
	at placement,
	id resource.ID,
	name string,
	identifier bool,
) error {
	if identifier && !validate.IsIdentifier(name) {
		return errors.Wrapf(
			validate.ErrValidation,
			"name %q must contain only letters, digits, and underscores",
			name,
		)
	}
	if at.folder == w.root && w.reserved.Contains(name) {
		return errors.Wrapf(
			validate.ErrValidation,
			"%q is a standard module name and cannot go directly under Arcs",
			name,
		)
	}
	var (
		arcs    []Arc
		folders []folder.Folder
	)
	if err := gorp.BindValues(w.table.NewRetrieve().
		Where(gorp.Match(func(_ gorp.Context, a *Arc) (bool, error) {
			return inFolders(a, at.folder), nil
		})), &arcs).
		Exec(ctx, w.tx); err != nil {
		return err
	}
	if err := w.folders.NewRetrieve().
		Where(folder.MatchParents(at.folder)).
		Entries(&folders).
		Exec(ctx, w.tx); err != nil {
		return err
	}
	check := func(other resource.ID, held string, owner *project.Key) error {
		switch {
		case other == id || held != name:
			return nil
		case sameProject(owner, at.project):
			return errNameUsed(name)
		case owner == nil:
			return errors.Wrapf(
				validate.ErrValidation, "name %q is already used in Global", name,
			)
		case at.project == nil:
			return errors.Wrapf(
				validate.ErrValidation, "name %q is already used in a project", name,
			)
		}
		return nil
	}
	for _, a := range arcs {
		b := a.Base()
		if err := check(a.ResourceID(), b.Name, b.Project); err != nil {
			return err
		}
	}
	for _, d := range folders {
		if err := check(d.ResourceID(), d.Name, d.Project); err != nil {
			return err
		}
	}
	return nil
}

func errNameUsed(name string) error {
	return errors.Wrapf(
		validate.ErrValidation, "name %q is already used in this folder", name,
	)
}

func errRoot(verb string) error {
	return errors.Wrapf(
		validate.ErrValidation, "the root Arcs folder cannot be %s", verb,
	)
}

// reservedNames returns the names of the modules every Arc can import without a user
// module.
func reservedNames() set.Set[string] {
	names := set.New[string]()
	for _, sym := range standardSymbols() {
		if sym.Kind == symbol.KindModule && !sym.Internal {
			names.Add(sym.Name)
		}
	}
	return names
}
