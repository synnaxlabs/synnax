// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package session

import (
	"context"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/text"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/validate"
)

// pathSeparator stands between the names of a path.
const pathSeparator = "."

// records finds the records that the files of a tree name by path. It lists each type
// once.
type records struct {
	ctx       context.Context
	snap      gorp.Snapshot
	resources *resource.Service
	// readable refuses each record that no path may name. Nil accepts every record.
	readable func(resource.ID) bool
	// project is the project of the files, or the zero ID for the files of the Core.
	project resource.ID
	types   map[resource.Type][]record
	// byID holds each record of types.
	byID map[resource.ID]record
	// byPlace holds each record of types that a path may name.
	byPlace map[place][]record
	// matched holds the records that match gave a path, by the type and that path.
	matched map[place][]record
	// siblings holds each record of types by its place in a folder.
	siblings map[sibling]resource.ID
	folders  map[resource.ID]resource.Placed
	// rules holds the retention rule of each target, and that of the whole Core by the
	// zero ID.
	rules map[resource.ID]resource.ID
	// listed are the types of folder that folders holds, and the type of a retention
	// rule once rules holds them.
	listed set.Set[resource.Type]
	// gone are the records that no name may resolve to, since a delete follows.
	gone set.Set[resource.ID]
}

func newRecords(
	ctx context.Context,
	snap gorp.Snapshot,
	resources *resource.Service,
	readable func(resource.ID) bool,
	project resource.ID,
) *records {
	if readable == nil {
		readable = func(resource.ID) bool { return true }
	}
	return &records{
		ctx:       ctx,
		snap:      snap,
		resources: resources,
		readable:  readable,
		project:   project,
		types:     make(map[resource.Type][]record),
		byID:      make(map[resource.ID]record),
		byPlace:   make(map[place][]record),
		matched:   make(map[place][]record),
		siblings:  make(map[sibling]resource.ID),
		folders:   make(map[resource.ID]resource.Placed),
		rules:     make(map[resource.ID]resource.ID),
		listed:    make(set.Set[resource.Type]),
	}
}

// in returns the finder of the records that the files of project name, or the global
// files for the zero ID. It shares the records that r listed.
func (r *records) in(project resource.ID) *records {
	c := *r
	c.project = project
	return &c
}

// record is a record with its place in the tree.
type record struct {
	resource.Resource
	// project is the project that holds the record, or the zero ID for none.
	project resource.ID
	// folders are the folders above the record, from the top down.
	folders []resource.Resource
	// rack is the rack of a device, or the zero ID for any other record.
	rack resource.ID
	// readable reports whether a path may name the record.
	readable bool
}

// place is a path to the records of one type in a project, or outside every project
// for the zero ID.
type place struct {
	typ     resource.Type
	project resource.ID
	path    string
}

// sibling is the name of a record of one type in a folder of project. The zero folder
// is the place outside every folder, and the zero project the one outside every
// project.
type sibling struct {
	typ     resource.Type
	project resource.ID
	folder  resource.ID
	name    string
}

// newSibling returns the sibling with name in folder of project. The path of a device
// holds no folder, so every device is a sibling in the zero folder.
func newSibling(t resource.Type, project, folder resource.ID, name string) sibling {
	if resource.IsDevice(t) {
		folder = resource.ID{}
	}
	return sibling{typ: t, project: project, folder: folder, name: name}
}

// folder returns the folder that holds the record, or the zero ID for none.
func (r record) folder() resource.ID {
	if len(r.folders) == 0 {
		return resource.ID{}
	}
	return r.folders[len(r.folders)-1].ID
}

// path returns the path that names the record in a file. The path of a device is its
// name alone, wherever it sits, because the folders of devices stand below racks, and
// no path names a rack.
func (r record) path() string {
	if resource.IsDevice(r.ID.Type) {
		return r.Name
	}
	names := make([]string, 0, len(r.folders)+1)
	for _, f := range r.folders {
		names = append(names, f.Name)
	}
	return strings.Join(append(names, r.Name), pathSeparator)
}

// at returns the record of type t with name in folder and in the project of the files.
// A device can be in any folder. ok is false when there is none. The record may be one
// that no path may name.
func (r *records) at(
	t resource.Type,
	folder resource.ID,
	name string,
) (id resource.ID, ok bool, err error) {
	if _, err = r.of(t); err != nil {
		return resource.ID{}, false, err
	}
	id, ok = r.siblings[newSibling(t, r.project, folder, name)]
	return id, ok, nil
}

// match makes path name the record id, in project or outside every project for the zero
// ID, and no other stored record. A record of a copy can have another path here than in
// the files, such as a built-in color that a person renamed.
func (r *records) match(path string, id, project resource.ID) {
	at := place{typ: id.Type, path: path}
	r.matched[at] = append(r.matched[at], record{ID: id, project: project})
}

// named returns the records of type t that path names in a file of the project: those
// that match gave the path, or else each one at path in the project or outside every
// project.
func (r *records) named(t resource.Type, path string) ([]record, error) {
	if matched := r.matched[place{typ: t, path: path}]; len(matched) > 0 {
		return matched, nil
	}
	found, err := r.namedIn(t, path, resource.ID{})
	if err != nil || r.project.IsZero() {
		return found, err
	}
	inProject, err := r.namedIn(t, path, r.project)
	return slices.Concat(inProject, found), err
}

// namedIn returns the records of type t at path in project that a path may name. The
// zero project stands for the records outside every project.
func (r *records) namedIn(
	t resource.Type,
	path string,
	project resource.ID,
) ([]record, error) {
	_, err := r.of(t)
	return r.byPlace[place{typ: t, project: project, path: path}], err
}

// get returns the record id. ok is false when there is none.
func (r *records) get(id resource.ID) (rec record, ok bool, err error) {
	if _, err = r.of(id.Type); err != nil {
		return record{}, false, err
	}
	rec, ok = r.byID[id]
	return rec, ok, nil
}

// find returns the one record of type t that path names. It returns a validation error
// when path names no record or more than one.
func (r *records) find(t resource.Type, path string) (resource.ID, error) {
	found, err := r.named(t, path)
	if err != nil {
		return resource.ID{}, err
	}
	switch len(found) {
	case 0:
		return resource.ID{}, errors.Wrapf(
			validate.ErrValidation, "no %s is at %q", t, path,
		)
	case 1:
		return found[0].ID, nil
	}
	var inProject int
	for _, rec := range found {
		if !rec.project.IsZero() {
			inProject++
		}
	}
	return resource.ID{}, errors.Wrapf(
		validate.ErrValidation,
		"%q names more than one %s: %d in the project and %d outside every project; "+
			"rename all but one of them",
		path,
		t,
		inProject,
		len(found)-inProject,
	)
}

// pathOf returns the path that names the record id in a file of the project, or "" when
// no path names it alone.
func (r *records) pathOf(id resource.ID) (string, error) {
	rec, ok, err := r.get(id)
	if err != nil || !ok {
		return "", err
	}
	path := rec.path()
	found, err := r.named(id.Type, path)
	if err != nil || len(found) != 1 || found[0].ID != id {
		return "", err
	}
	return path, nil
}

// nameOf returns the name that l holds in a file of the project for the record with
// key, or the zero Name when no path names the record alone.
func (r *records) nameOf(l imex.Link, key string) (imex.Name, error) {
	id := resource.ID{Type: l.Type, Key: key}
	if l.ID {
		return r.nameAnywhere(id)
	}
	path, err := r.pathOf(id)
	return imex.Name{Text: path}, err
}

// defaultKeys are the keys of the built-in records that the default of a link can name.
// No one can delete these records, but a person can rename them.
var defaultKeys = set.New(lo.Map(text.Builtins(), func(s text.Style, _ int) string {
	return s.Key.String()
})...)

// isDefault reports whether name, in the field of l, is the default of a link that a
// file leaves out: the key of a built-in record.
func isDefault(l imex.Link, name imex.Name) bool {
	return l.Type == resource.TypeTextStyle && defaultKeys.Contains(name.Text)
}

// holdsDefault reports whether text, the text of a file, can hold the default of a
// link.
func holdsDefault(text string) bool {
	return lo.SomeBy(defaultKeys.Slice(), func(key string) bool {
		return strings.Contains(text, key)
	})
}

// resolve returns the record that name names in the field of l. It returns a validation
// error when name names no record or more than one.
func (r *records) resolve(l imex.Link, name imex.Name) (id resource.ID, err error) {
	if isDefault(l, name) {
		return resource.ID{Type: l.Type, Key: name.Text}, nil
	}
	if l.ID {
		id, err = r.findAnywhere(l.Type, name)
	} else {
		id, err = r.find(l.Type, name.Text)
	}
	if err == nil && r.gone.Contains(id) {
		return resource.ID{}, errors.Wrapf(
			validate.ErrValidation,
			"the file of the %s at %q is gone",
			l.Type,
			name.Text,
		)
	}
	return id, err
}

// outside are the types whose records no file names. Another Core has no such record
// with the same name, and a retention rule has no name.
var outside = set.New(
	resource.TypeRack,
	resource.TypeRange,
	resource.TypeStatus,
	resource.TypeUser,
	resource.TypeView,
	resource.TypeNode,
	resource.TypeRetentionRule,
)

// inTree reports whether a file can name a record of type t.
func (r *records) inTree(t resource.Type) bool {
	return !outside.Contains(t) && r.resources.Provides(t)
}

// nameAnywhere returns the name of the record id: its path in a file of a project, and
// its project and path in a global file. It returns the zero Name when that does not
// name the record alone. A file of a project names no record of another project.
func (r *records) nameAnywhere(id resource.ID) (imex.Name, error) {
	if !r.inTree(id.Type) {
		return imex.Name{}, nil
	}
	rec, ok, err := r.get(id)
	if err != nil || !ok {
		return imex.Name{}, err
	}
	if !r.project.IsZero() || rec.project.IsZero() {
		path, err := r.pathOf(id)
		return imex.Name{Text: path}, err
	}
	in, ok, err := r.get(rec.project)
	if err != nil || !ok || !in.readable {
		return imex.Name{}, err
	}
	name := imex.Name{Text: rec.path(), Project: in.Name}
	found, err := r.namedIn(id.Type, name.Text, rec.project)
	if err != nil || len(found) != 1 || found[0].ID != id {
		return imex.Name{}, err
	}
	return name, nil
}

// shownName returns the name of the record id, in a tree or not. It returns an empty
// name when id names no record, and when readable refuses the record.
func (r *records) shownName(id resource.ID) (string, error) {
	found, err := r.resources.Retrieve(r.ctx, r.snap, r.readable, id)
	if _, denied := errors.AsType[resource.DeniedError](err); denied {
		return "", nil
	}
	// A stored link can hold a key that no record can have.
	if err = errors.Skip(err, validate.ErrValidation); err != nil || len(found) == 0 {
		return "", err
	}
	return found[0].Name, nil
}

// findAnywhere returns the one record of type t that name names, as nameAnywhere wrote
// it. It returns a validation error when name names no record or more than one.
func (r *records) findAnywhere(
	t resource.Type,
	name imex.Name,
) (resource.ID, error) {
	if !r.inTree(t) {
		return resource.ID{}, errors.Wrapf(
			validate.ErrValidation, "no file can name a record of type %q", t,
		)
	}
	if !r.project.IsZero() {
		if name.Project != "" {
			return resource.ID{}, errors.Wrap(
				validate.ErrValidation,
				"a file of a project cannot name the project of a record",
			)
		}
		return r.find(t, name.Text)
	}
	where := "outside every project"
	var in resource.ID
	if name.Project != "" {
		where = "in project " + strconv.Quote(name.Project)
		projects, err := r.namedIn(resource.TypeProject, name.Project, resource.ID{})
		if err != nil {
			return resource.ID{}, err
		}
		if len(projects) != 1 {
			return resource.ID{}, errors.Wrapf(
				validate.ErrValidation, "no project is named %q", name.Project,
			)
		}
		in = projects[0].ID
	}
	found, err := r.namedIn(t, name.Text, in)
	if err != nil {
		return resource.ID{}, err
	}
	if len(found) == 1 {
		return found[0].ID, nil
	}
	problem := "no %s is at %q %s"
	if len(found) > 1 {
		problem = "more than one %s is at %q %s; rename all but one of them"
	}
	return resource.ID{}, errors.Wrapf(
		validate.ErrValidation, problem, t, name.Text, where,
	)
}

// of returns every record of type t that is not internal.
func (r *records) of(t resource.Type) ([]record, error) {
	if all, ok := r.types[t]; ok {
		return all, nil
	}
	placed, err := r.resources.Placed(r.ctx, r.snap, t)
	if err != nil {
		return nil, err
	}
	all := make([]record, 0, len(placed))
	for _, p := range placed {
		if p.Internal {
			continue
		}
		rec, err := r.locate(p)
		if err != nil {
			return nil, err
		}
		all = append(all, rec)
		r.byID[rec.ID] = rec
		r.siblings[newSibling(t, rec.project, rec.folder(), rec.Name)] = rec.ID
		if rec.readable {
			at := place{typ: t, project: rec.project, path: rec.path()}
			r.byPlace[at] = append(r.byPlace[at], rec)
		}
	}
	r.types[t] = all
	return all, nil
}

// forget makes r list the records of type t, the folders, and the retention rules
// again, after a write of one.
func (r *records) forget(t resource.Type) {
	for _, rec := range r.types[t] {
		delete(r.byID, rec.ID)
	}
	delete(r.types, t)
	maps.DeleteFunc(r.byPlace, func(p place, _ []record) bool { return p.typ == t })
	maps.DeleteFunc(
		r.siblings,
		func(s sibling, _ resource.ID) bool { return s.typ == t },
	)
	clear(r.folders)
	clear(r.listed)
}

// forgetAll makes r list everything again.
func (r *records) forgetAll() {
	clear(r.types)
	clear(r.byID)
	clear(r.byPlace)
	clear(r.siblings)
	clear(r.folders)
	clear(r.listed)
}

// locate returns p with its project and its folders. No path may name a record when
// readable refuses it or a folder above it.
func (r *records) locate(p resource.Placed) (record, error) {
	rec := record{Resource: p.Resource, readable: r.readable(p.ID)}
	// A Core before v0.63 stored a parent with no cycle check.
	passed := make(set.Set[resource.ID])
	for places := p.Places; places != nil; {
		var above []resource.ID
		for _, id := range places {
			if id.Type == resource.TypeProject {
				rec.project = id
				continue
			}
			if id.Type == resource.TypeRack {
				rec.rack = id
				continue
			}
			if !isFolder(id.Type) || passed.Contains(id) {
				continue
			}
			passed.Add(id)
			rec.readable = rec.readable && r.readable(id)
			folder, err := r.folder(id)
			if err != nil {
				return record{}, err
			}
			above = folder.Places
			if id.Type == resource.TypeArcFolder && len(above) == 0 {
				// The root folder holds every Arc and is no part of a path.
				continue
			}
			rec.folders = append(rec.folders, folder.Resource)
		}
		places = above
	}
	slices.Reverse(rec.folders)
	return rec, nil
}

// folder returns the folder id. It lists the folders of its type on the first call.
func (r *records) folder(id resource.ID) (resource.Placed, error) {
	if !r.listed.Contains(id.Type) {
		all, err := r.resources.Placed(r.ctx, r.snap, id.Type)
		if err != nil {
			return resource.Placed{}, err
		}
		for _, p := range all {
			r.folders[p.ID] = p
		}
		r.listed.Add(id.Type)
	}
	return r.folders[id], nil
}

// ruleOf returns the retention rule of target, or that of the whole Core for the zero
// ID. ok is false when it has none.
func (r *records) ruleOf(target resource.ID) (rule resource.ID, ok bool, err error) {
	if err = r.listRules(); err != nil {
		return resource.ID{}, false, err
	}
	rule, ok = r.rules[target]
	return rule, ok, nil
}

// hasRule reports whether the Core has a retention rule.
func (r *records) hasRule() (bool, error) {
	if err := r.listRules(); err != nil {
		return false, err
	}
	return len(r.rules) > 0, nil
}

// listRules fills rules on the first call.
func (r *records) listRules() error {
	if r.listed.Contains(resource.TypeRetentionRule) {
		return nil
	}
	all, err := r.resources.Placed(r.ctx, r.snap, resource.TypeRetentionRule)
	if err != nil {
		return err
	}
	clear(r.rules)
	for _, p := range all {
		var of resource.ID
		if len(p.Places) > 0 {
			of = p.Places[0]
		}
		r.rules[of] = p.ID
	}
	r.listed.Add(resource.TypeRetentionRule)
	return nil
}

func isFolder(t resource.Type) bool {
	return t == resource.TypeGroup || t == resource.TypeArcFolder
}
