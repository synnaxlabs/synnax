// Copyright 2026 Synnax Labs, Inc.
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
	"slices"
	"strconv"
	"strings"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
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
	folders map[resource.ID]resource.Placed
	// listed are the types of folder that folders holds.
	listed set.Set[resource.Type]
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
		folders:   make(map[resource.ID]resource.Placed),
		listed:    make(set.Set[resource.Type]),
	}
}

// record is a record with its place in the tree.
type record struct {
	resource.Resource
	// project is the project that holds the record, or the zero ID for none.
	project resource.ID
	// folders are the folders above the record, from the top down.
	folders []resource.Resource
	// readable reports whether a path may name the record.
	readable bool
}

// folder returns the folder that holds the record, or the zero ID for none.
func (r record) folder() resource.ID {
	if len(r.folders) == 0 {
		return resource.ID{}
	}
	return r.folders[len(r.folders)-1].ID
}

func (r record) path() string {
	names := make([]string, 0, len(r.folders)+1)
	for _, f := range r.folders {
		names = append(names, f.Name)
	}
	return strings.Join(append(names, r.Name), pathSeparator)
}

// at returns the record of type t with name in folder and in the project of the files.
// ok is false when there is none. More than one is a validation error. The record may
// be one that no path may name.
func (r *records) at(
	t resource.Type,
	folder resource.ID,
	name string,
) (id resource.ID, ok bool, err error) {
	all, err := r.of(t)
	if err != nil {
		return resource.ID{}, false, err
	}
	for _, rec := range all {
		if rec.Name != name || rec.project != r.project || rec.folder() != folder {
			continue
		}
		if ok {
			return resource.ID{}, false, errors.Wrapf(
				validate.ErrValidation,
				"more than one %s is at %q; rename all but one of them",
				t,
				rec.path(),
			)
		}
		id, ok = rec.ID, true
	}
	return id, ok, nil
}

// named returns the records of type t that path names in a file of the project: each
// one at path in the project or outside every project.
func (r *records) named(t resource.Type, path string) ([]record, error) {
	return r.namedIn(t, path, r.project, resource.ID{})
}

// namedIn returns the records of type t at path that a path may name, in one of
// projects. The zero ID stands for the records outside every project.
func (r *records) namedIn(
	t resource.Type,
	path string,
	projects ...resource.ID,
) ([]record, error) {
	all, err := r.of(t)
	if err != nil {
		return nil, err
	}
	var found []record
	for _, rec := range all {
		if rec.readable && rec.path() == path &&
			slices.Contains(projects, rec.project) {
			found = append(found, rec)
		}
	}
	return found, nil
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
	all, err := r.of(id.Type)
	if err != nil {
		return "", err
	}
	i := slices.IndexFunc(all, func(rec record) bool { return rec.ID == id })
	if i < 0 {
		return "", nil
	}
	path := all[i].path()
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

// resolve returns the record that name names in the field of l. It returns a validation
// error when name names no record or more than one.
func (r *records) resolve(l imex.Link, name imex.Name) (resource.ID, error) {
	if l.ID {
		return r.findAnywhere(l.Type, name)
	}
	return r.find(l.Type, name.Text)
}

// outside are the types whose records are not in a tree. Another Core has no such
// record with the same name, so no file names one.
var outside = set.New(
	resource.TypeRack,
	resource.TypeRange,
	resource.TypeStatus,
	resource.TypeUser,
	resource.TypeView,
	resource.TypeNode,
)

// inTree reports whether a file can name a record of type t.
func (r *records) inTree(t resource.Type) bool {
	return !outside.Contains(t) && r.resources.Provides(t)
}

// nameAnywhere returns the name of the record id by its project and path, or the zero
// Name when they do not name it alone.
func (r *records) nameAnywhere(id resource.ID) (imex.Name, error) {
	if !r.inTree(id.Type) {
		return imex.Name{}, nil
	}
	all, err := r.of(id.Type)
	if err != nil {
		return imex.Name{}, err
	}
	i := slices.IndexFunc(all, func(rec record) bool { return rec.ID == id })
	if i < 0 {
		return imex.Name{}, nil
	}
	name := imex.Name{Text: all[i].path()}
	if in := all[i].project; !in.IsZero() {
		projects, err := r.of(resource.TypeProject)
		if err != nil {
			return imex.Name{}, err
		}
		p := slices.IndexFunc(projects, func(p record) bool { return p.ID == in })
		if p < 0 || !projects[p].readable {
			return imex.Name{}, nil
		}
		name.Project = projects[p].Name
	}
	found, err := r.namedIn(id.Type, name.Text, all[i].project)
	if err != nil || len(found) != 1 || found[0].ID != id {
		return imex.Name{}, err
	}
	return name, nil
}

// findAnywhere returns the one record of type t that name names by its project and
// path. It returns a validation error when name names no record or more than one.
func (r *records) findAnywhere(
	t resource.Type,
	name imex.Name,
) (resource.ID, error) {
	if !r.inTree(t) {
		return resource.ID{}, errors.Wrapf(
			validate.ErrValidation, "no file can name a record of type %q", t,
		)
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
	}
	r.types[t] = all
	return all, nil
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
			if id.Type == resource.TypeArcDirectory && len(above) == 0 {
				// The root directory holds every Arc and is no part of a path.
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

func isFolder(t resource.Type) bool {
	return t == resource.TypeGroup || t == resource.TypeArcDirectory
}
