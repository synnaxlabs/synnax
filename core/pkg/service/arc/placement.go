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
	"fmt"
	"strings"
	"uuid"

	"github.com/samber/lo"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/arc/folder"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/handle"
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
	if err := checkMoved(entries, from); err != nil {
		return err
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

// checkMoved returns a validation error when two entries share a name or a handle, or
// when an entry is not in from.
func checkMoved(entries []entry, from folder.Key) error {
	if dups := lo.FindDuplicatesBy(entries, func(e entry) string {
		return e.name
	}); len(dups) > 0 {
		return errors.Wrapf(
			validate.ErrValidation,
			"two of the moved entries are named %q",
			dups[0].name,
		)
	}
	if dups := lo.FindDuplicatesBy(entries, entry.foldedHandle); len(dups) > 0 {
		return errHandleUsed(dups[0].handle, "in this folder")
	}
	for _, e := range entries {
		if e.parent == nil || *e.parent != from {
			return errors.Wrapf(
				validate.ErrValidation, "%q is not in the source folder", e.name,
			)
		}
	}
	return nil
}

// entry is an Arc or a folder as the folder that holds it sees it.
type entry struct {
	id      resource.ID
	name    string
	handle  string
	parent  *folder.Key
	project *project.Key
}

// foldedHandle returns the handle of e as a disk that ignores case compares it. An
// entry that an upgrade has not reached has no handle, so its key stands for it.
func (e entry) foldedHandle() string {
	if e.handle == "" {
		return e.id.String()
	}
	return strings.ToLower(e.handle)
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

func arcEntry(a Arc) entry { return baseEntry(a.Base()) }

func baseEntry(b Base) entry {
	return entry{
		id:      ResourceID(b.Key),
		name:    b.Name,
		handle:  b.Handle,
		parent:  b.Folder,
		project: b.Project,
	}
}

func folderEntry(d folder.Folder) entry {
	return entry{
		id:      d.ResourceID(),
		name:    d.Name,
		handle:  d.Handle,
		parent:  d.Parent,
		project: d.Project,
	}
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

// placeEntry returns where an edit that turns the entry prev into next leaves it
// (Writer.place), and checks its name and handle there. A change of the project alone,
// below the root, needs no check: the whole folder changed project.
func (w Writer) placeEntry(ctx context.Context, prev, next entry) (placement, error) {
	from, to := prev.placement(), next.placement()
	at, err := w.place(ctx, from, to)
	if err != nil {
		return placement{}, err
	}
	if err := validate.PathedError(
		handle.CheckChange(prev.handle, next.handle), "handle",
	); err != nil {
		return placement{}, err
	}
	moved := at.folder != from.folder ||
		at.folder == w.root && !sameProject(at.project, from.project)
	renamed := next.name != prev.name
	changed := next.handle != prev.handle
	if !moved && !renamed && !changed {
		return at, nil
	}
	near, err := w.neighbors(ctx, at, next.id)
	if err != nil {
		return placement{}, err
	}
	if moved || renamed {
		if err := w.checkName(
			ctx, near, next.name, w.namesInErrors || !renamed,
		); err != nil {
			return placement{}, err
		}
	}
	if moved || changed {
		return at, near.checkHandle(next.handle)
	}
	return at, nil
}

// placement returns the place of e. A folder of zero stands for none.
func (e entry) placement() placement {
	return placement{folder: lo.FromPtr(e.parent), project: e.project}
}

// createEntry checks the name and the handle of the new entry e at the place at. It
// returns the handle of e, which it makes from the name when e has none: the first of
// Startup, Startup_2, and so on that is free.
func (w Writer) createEntry(
	ctx context.Context,
	at placement,
	e entry,
) (string, error) {
	if err := validate.PathedError(handle.Check(e.handle), "handle"); err != nil {
		return "", err
	}
	near, err := w.neighbors(ctx, at, e.id)
	if err != nil {
		return "", err
	}
	if err := w.checkName(ctx, near, e.name, w.namesInErrors); err != nil {
		return "", err
	}
	if e.handle != "" {
		return e.handle, near.checkHandle(e.handle)
	}
	return near.freeHandle(e), nil
}

// neighbors are the entries that share names and handles with an entry at a place.
type neighbors struct {
	at      placement
	entries []entry
	// reserved holds the names of the standard modules when at is directly below the
	// root, where an import path finds them.
	reserved set.Set[string]
}

// neighbors returns the entries beside the place at, without the entry id. Directly
// below the root, the entries of two projects do not share names, and each of them
// shares names with the global entries.
func (w Writer) neighbors(
	ctx context.Context,
	at placement,
	id resource.ID,
) (neighbors, error) {
	var (
		arcs    []Arc
		folders []folder.Folder
	)
	if err := gorp.BindValues(w.table.NewRetrieve().
		Where(gorp.Match(func(_ gorp.Context, a *Arc) (bool, error) {
			return inFolders(a, at.folder), nil
		})), &arcs).
		Exec(ctx, w.tx); err != nil {
		return neighbors{}, err
	}
	if err := w.folders.NewRetrieve().
		Where(folder.MatchParents(at.folder)).
		Entries(&folders).
		Exec(ctx, w.tx); err != nil {
		return neighbors{}, err
	}
	beside := make([]entry, 0, len(arcs)+len(folders))
	for _, a := range arcs {
		beside = append(beside, arcEntry(a))
	}
	for _, f := range folders {
		beside = append(beside, folderEntry(f))
	}
	return w.neighborsAmong(at, beside, id), nil
}

// neighborsAmong returns what neighbors does from beside, the entries of the folder
// of at.
func (w Writer) neighborsAmong(at placement, beside []entry, id resource.ID) neighbors {
	near := neighbors{at: at}
	if at.folder == w.root {
		near.reserved = w.reserved
	}
	for _, e := range beside {
		if e.id != id && meets(e.project, at.project) {
			near.entries = append(near.entries, e)
		}
	}
	return near
}

// meets reports whether entries of the projects a and b beside each other share names
// and handles.
func meets(a, b *project.Key) bool { return a == nil || b == nil || *a == *b }

// checkName returns an error wrapping validate.ErrValidation when an entry of n has
// name. When quoted is true, the error holds the name, for an edit of several entries
// or with no name field.
func (w Writer) checkName(
	ctx context.Context,
	n neighbors,
	name string,
	quoted bool,
) error {
	e, ok := lo.Find(n.entries, func(e entry) bool { return e.name == name })
	if !ok {
		return nil
	}
	kind, label := "an Arc", "with this name"
	if e.id.Type == resource.TypeArcFolder {
		kind = "a folder"
	}
	if quoted {
		label = fmt.Sprintf("named %q", name)
	}
	return w.errNameHeld(ctx, n.at, e.project, kind+" "+label+" already exists")
}

// checkHandle returns an error wrapping validate.ErrValidation when h is the name of a
// standard module that n cannot hold, or when an entry has it in any case. A file of
// each entry has its handle as the name, and a disk can ignore case.
func (n neighbors) checkHandle(h string) error {
	if n.reserved.Contains(h) {
		return validate.PathedError(errors.Wrapf(
			validate.ErrValidation,
			"%q is a standard module name and cannot go directly under Arcs",
			h,
		), "handle")
	}
	e, ok := n.holder(h)
	if !ok {
		return nil
	}
	return errHandleUsed(e.handle, n.tierOf(e))
}

func (n neighbors) holder(h string) (entry, bool) {
	return lo.Find(n.entries, func(e entry) bool {
		return h != "" && strings.EqualFold(e.handle, h)
	})
}

// freeHandle returns the first handle made from the name of e that n can hold.
func (n neighbors) freeHandle(e entry) string {
	base := handle.FromCased(e.name, string(e.id.Type))
	h := base
	for i := 2; ; i++ {
		if _, held := n.holder(h); !held && !n.reserved.Contains(h) {
			return h
		}
		h = handle.NumberedCased(base, i)
	}
}

// tierOf says where e is, as an entry at n.at sees it.
func (n neighbors) tierOf(e entry) string {
	switch {
	case sameProject(e.project, n.at.project):
		return "in this folder"
	case e.project == nil:
		return "in Global"
	default:
		return "in a project"
	}
}

func errHandleUsed(h, where string) error {
	return validate.PathedError(errors.Wrapf(
		validate.ErrValidation, "handle %q is already used %s", h, where,
	), "handle")
}

// errNameHeld returns the error for a name that an entry of the project owner holds at
// at: text, then the folder or project of the holder. A global holder at the root has
// neither. The error does not name a project, as the caller may not be able to retrieve
// it (NameProject).
func (w Writer) errNameHeld(
	ctx context.Context,
	at placement,
	owner *project.Key,
	text string,
) error {
	if at.folder != w.root {
		var d folder.Folder
		if err := w.folders.NewRetrieve().
			Where(folder.MatchKeys(at.folder)).
			Entry(&d).
			Exec(ctx, w.tx); err != nil {
			return err
		}
		return errName("%s in the folder %q", text, d.Name)
	}
	if owner == nil {
		return errName("%s", text)
	}
	where := "a project"
	if at.project != nil {
		where = "this project"
	}
	return validate.PathedError(validate.WithCause(
		heldInProject{project: *owner, text: text}, "%s in %s", text, where,
	), "name")
}

// heldInProject is the cause of the error for a name that a project holds directly
// under the root.
type heldInProject struct {
	project project.Key
	// text is the message without the place.
	text string
}

func (h heldInProject) Error() string { return h.text }

// NameProject returns err with the name of the project in the text of each error in it
// for the name of an Arc or a folder that a project holds outside every folder. It
// keeps the text around each one. name returns that name, or false to leave the text as
// it is. NameProject returns any other error unchanged, and calls name for none.
func NameProject(err error, name func(project.Key) (string, bool)) error {
	return validate.Replace(err, func(err error) (error, bool) {
		held, ok := errors.AsType[heldInProject](err)
		if !ok {
			return nil, false
		}
		n, ok := name(held.project)
		if !ok {
			return nil, false
		}
		return validate.WithCause(held, "%s in the project %q", held.text, n), true
	})
}

// errName returns a validation error at the path of a name.
func errName(format string, args ...any) error {
	return validate.PathedError(validate.Errorf(format, args...), "name")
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
