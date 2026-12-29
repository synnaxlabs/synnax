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
	"fmt"
	"uuid"

	"github.com/samber/lo"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/arc/directory"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/validate"
)

// Move moves the Arcs and directories with ids from directory from to directory to, and
// into the project of to unless to is the root. An entry not in from is a validation
// error.
func (w Writer) Move(
	ctx context.Context,
	from, to directory.Key,
	ids ...resource.ID,
) error {
	var arcKeys, dirKeys []uuid.UUID
	for _, id := range ids {
		switch {
		case id == directory.ResourceID(w.root):
			return errRoot("moved")
		case id == directory.ResourceID(to):
			return errors.Wrap(
				validate.ErrValidation, "a directory cannot move into itself",
			)
		case id.Type != resource.TypeArc &&
			id.Type != resource.TypeArcDirectory:
			return errors.Wrapf(
				validate.ErrValidation, "a %s cannot go in an Arc directory", id.Type,
			)
		}
		key, err := resource.ParseUUIDKey(id)
		if err != nil {
			return err
		}
		if id.Type == resource.TypeArc {
			arcKeys = append(arcKeys, key)
		} else {
			dirKeys = append(dirKeys, key)
		}
	}
	entries, err := w.retrieveEntries(ctx, arcKeys, dirKeys)
	if err != nil {
		return err
	}
	if dups := lo.FindDuplicatesBy(entries, func(e entry) string {
		return e.name
	}); len(dups) > 0 {
		return errors.Wrapf(
			validate.ErrValidation,
			"two of the moved entries are named %q",
			dups[0].name,
		)
	}
	for _, e := range entries {
		if e.parent == nil || *e.parent != from {
			return errors.Wrapf(
				validate.ErrValidation, "%q is not in the source directory", e.name,
			)
		}
	}
	for _, key := range dirKeys {
		if err := w.ApplyDirectory(ctx, key, directory.NewSetAction(
			directory.SetPayload{Path: []string{"parent"}, Value: to},
		)); err != nil {
			return err
		}
	}
	set := NewSetDirectoryAction(SetDirectoryPayload{Directory: to})
	for _, key := range arcKeys {
		if err := w.Apply(ctx, key, set); err != nil {
			return err
		}
	}
	return nil
}

// entry is an Arc or a directory as the directory that holds it sees it.
type entry struct {
	id     resource.ID
	name   string
	parent *directory.Key
}

func (w Writer) retrieveEntries(
	ctx context.Context,
	arcKeys, dirKeys []uuid.UUID,
) ([]entry, error) {
	var (
		arcs []Arc
		dirs []directory.Directory
	)
	if len(arcKeys) > 0 {
		if err := gorp.BindValues(w.table.NewRetrieve().
			Where(gorp.MatchKeys[Key, *Arc](arcKeys...)), &arcs).
			Exec(ctx, w.tx); err != nil {
			return nil, err
		}
	}
	if len(dirKeys) > 0 {
		if err := w.directories.NewRetrieve().
			Where(directory.MatchKeys(dirKeys...)).
			Entries(&dirs).
			Exec(ctx, w.tx); err != nil {
			return nil, err
		}
	}
	entries := make([]entry, 0, len(arcs)+len(dirs))
	for _, a := range arcs {
		entries = append(entries, arcEntry(a))
	}
	for _, d := range dirs {
		entries = append(entries, directoryEntry(d))
	}
	return entries, nil
}

func arcEntry(a Arc) entry {
	b := a.Base()
	return entry{id: a.ResourceID(), name: b.Name, parent: b.Directory}
}

func directoryEntry(d directory.Directory) entry {
	return entry{id: d.ResourceID(), name: d.Name, parent: d.Parent}
}

// placement is the place of an entry: the directory that holds it, and its project, nil
// for a Core-wide entry.
type placement struct {
	directory directory.Key
	project   *project.Key
}

// place returns where an entry goes when an edit moves it from prev to next. Below the
// root, an entry has the project of its directory. So a new directory moves the entry
// into its project, and a new project with the same directory moves the entry to the
// root. A directory that does not exist stays, since the write of the entry refuses it.
func (w Writer) place(ctx context.Context, prev, next placement) (placement, error) {
	if next.directory == w.root {
		return next, nil
	}
	var d directory.Directory
	if err := w.directories.NewRetrieve().
		Where(directory.MatchKeys(next.directory)).
		Entry(&d).
		Exec(ctx, w.tx); err != nil {
		return next, errors.Skip(err, query.ErrNotFound)
	}
	if sameProject(d.Project, next.project) {
		return next, nil
	}
	if next.directory == prev.directory {
		next.directory = w.root
		return next, nil
	}
	next.project = d.Project
	return next, nil
}

// placeEntry returns where an edit that moves the entry id from prev to next leaves it
// (Writer.place), and checks its name there as validateEntry does. A change of the
// project alone, below the root, needs no check: the whole directory changed project.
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
	if !renamed && at.directory == prev.directory && at.directory != w.root {
		return at, nil
	}
	return at, w.validateEntry(ctx, at, id, name, identifier, !renamed)
}

// validateEntry checks name for the entry id placed at. The name of an identifier entry
// must be an identifier. Directly below the root, the entries of another project may
// hold name, and the Core-wide entries may not. When quoted is true, the error for a
// used name holds the name, for an edit of several entries or with no name field.
func (w Writer) validateEntry(
	ctx context.Context,
	at placement,
	id resource.ID,
	name string,
	identifier, quoted bool,
) error {
	if identifier && !validate.IsIdentifier(name) {
		return errName("%q must contain only letters, digits, and underscores", name)
	}
	if at.directory == w.root && w.reserved.Contains(name) {
		return errName(
			"%q is a standard module name and cannot go directly under Arcs", name,
		)
	}
	var (
		arcs []Arc
		dirs []directory.Directory
	)
	if err := gorp.BindValues(w.table.NewRetrieve().
		Where(gorp.Match(func(_ gorp.Context, a *Arc) (bool, error) {
			return inDirectories(a, at.directory), nil
		})), &arcs).
		Exec(ctx, w.tx); err != nil {
		return err
	}
	if err := w.directories.NewRetrieve().
		Where(directory.MatchParents(at.directory)).
		Entries(&dirs).
		Exec(ctx, w.tx); err != nil {
		return err
	}
	check := func(other resource.ID, held string, owner *project.Key) error {
		if other == id || held != name {
			return nil
		}
		kind, here := "an Arc", "in this folder"
		if other.Type == resource.TypeArcDirectory {
			kind, here = "a folder", "here"
		}
		label := "with this name"
		if quoted {
			label = fmt.Sprintf("named %q", name)
		}
		const format = "%s %s already exists %s"
		switch {
		case sameProject(owner, at.project):
			return errName(format, kind, label, here)
		case owner == nil:
			return errName(format, kind, label, "in Global")
		case at.project == nil:
			return errName(format, kind, label, "in a project")
		}
		return nil
	}
	for _, a := range arcs {
		b := a.Base()
		if err := check(a.ResourceID(), b.Name, b.Project); err != nil {
			return err
		}
	}
	for _, d := range dirs {
		if err := check(d.ResourceID(), d.Name, d.Project); err != nil {
			return err
		}
	}
	return nil
}

// errName returns a validation error at the path of a name.
func errName(format string, args ...any) error {
	return validate.PathedError(validate.Errorf(format, args...), "name")
}

func errRoot(verb string) error {
	return errors.Wrapf(
		validate.ErrValidation, "the root Arcs directory cannot be %s", verb,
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
