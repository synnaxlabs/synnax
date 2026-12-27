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
	"cmp"
	"context"
	"maps"
	"path"
	"slices"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/validate"
)

// Unit is the files of one unit and where they go.
type Unit struct {
	// Path is the folder of the unit in the tree, or "" for the global records.
	Path string
	// Project is the project that the files belong to. Nil makes a new one, or is for
	// the global records.
	Project *project.Key
	// Files are the files of the unit by their paths from the root of the tree.
	Files map[string]string
	// Commit is the hash of the commit that holds Files.
	Commit string
	// Base is the hash of the commit that the unit applied last. Nil applies with no
	// base, which deletes nothing and makes each difference a conflict.
	Base *string
	// BaseFiles are the files of the unit at Base by their paths from the root of the
	// tree.
	BaseFiles map[string]string
}

// UnitOptions are the inputs of the caller to Plan and Apply.
type UnitOptions struct {
	// User is who applies the unit, or nil for no user.
	User *user.Key
	// Picks are the picks for the lines of the plan. A choice for a path with no line
	// has no effect.
	Picks []impact.UnitPick
	// HolderPicks are the picks for the records that hold a deleted record.
	HolderPicks map[resource.ID]impact.Effect
	// Token is the token of the plan that the caller saw. Empty skips the check. Plan
	// ignores it.
	Token string
	// Retrievable reports whether the subject can retrieve a stored record. A file can
	// name only such records and those that the apply makes. Nil means every record.
	Retrievable func(resource.ID) bool
	// Allows reports whether the subject can do action to the record with id.
	Allows func(action access.Action, id resource.ID) bool
}

// UnitResult is what an apply of a unit does, or would do.
type UnitResult struct {
	impact.UnitPlan
	// Stops are the records that the caller must stop before the apply deletes them, as
	// impact.Service.Stopping returns them.
	Stops []resource.ID
}

// applyTypes are the types of the records that a unit holds, in the order that an apply
// writes them. A file of a type names no record of a type after it.
var applyTypes = []resource.Type{
	resource.TypeColor,
	resource.TypeLabel,
	resource.TypeEnumeration,
	resource.TypeSecret,
	resource.TypeCertificate,
	resource.TypeSchematicSymbol,
	resource.TypeICD,
	resource.TypeLineplot,
	resource.TypeLog,
	resource.TypeSchematic,
	resource.TypeTable,
	resource.TypeVideo,
	resource.TypeTask,
	resource.TypeArc,
	resource.TypePanel,
	resource.TypeRole,
	resource.TypePolicy,
}

// unitApply is one apply of a unit.
type unitApply struct {
	*writer
	cfg   ApplierConfig
	unit  Unit
	in    UnitOptions
	picks map[string]impact.UnitPick
	// strict refuses a line that needs a pick, and a delete that a holder refuses.
	strict bool
	// types are the types of the records that the unit can hold.
	types []resource.Type
	// lift brings the files of the unit to the form that an export writes today.
	lift *lifter
	// stored writes the files of the unit as the Core holds them before the apply.
	stored *Tree
	lines  []*unitLine
	res    UnitResult
}

// start makes the writer of w. For the files of a new project, it makes the project of
// target first.
func (w *unitApply) start(
	ctx context.Context,
	tx gorp.Tx,
	target []*unitRecord,
) error {
	owner := w.unit.Project
	if w.unit.Path == "" {
		if owner != nil {
			return validate.PathedError(errors.Wrap(
				validate.ErrValidation, "the global records are in no project",
			), "project")
		}
	} else if owner == nil {
		p := project.Project{Name: target[0].env.Name}
		if err := w.cfg.Project.NewWriter(tx).Create(ctx, &p); err != nil {
			return target[0].at(err)
		}
		owner = &p.Key
	}
	w.writer = newWriter(ctx, tx, w.cfg.CopierConfig, writerOptions{
		project:     owner,
		retrievable: w.in.Retrievable,
		allows:      w.in.Allows,
	})
	return nil
}

// readFiles returns the records of files, the files of the unit at folder. The project
// of the unit is the first record. lift is that of the function readFiles.
func (w *unitApply) readFiles(
	folder string,
	files map[string]string,
	lift *lifter,
) ([]*unitRecord, error) {
	units, err := readFiles(w.cfg.ImEx, files, lift)
	if err != nil {
		return nil, err
	}
	var (
		out   []*unitRecord
		wrong []error
		found bool
	)
	for _, u := range units {
		if u.folder != folder {
			for _, rec := range u.records {
				wrong = append(wrong, rec.at(errors.Wrapf(
					validate.ErrValidation, "is outside the folder %q", folder,
				)))
			}
			continue
		}
		found = true
		wrong = append(wrong, checkTypes(u, w.types))
		if folder != "" {
			env, err := projectFile(u.name)
			if err != nil {
				return nil, err
			}
			text, err := encode(env)
			if err != nil {
				return nil, err
			}
			u.records = slices.Insert(u.records, 0, fileRecord{
				text: text,
				file: path.Join(folder, projectFilename),
				typ:  resource.TypeProject,
				env:  env,
			})
		}
		for _, rec := range u.records {
			r, err := newUnitRecord(u, rec)
			if err != nil {
				return nil, err
			}
			out = append(out, r)
		}
	}
	if !found {
		wrong = append(wrong, errors.Wrapf(
			validate.ErrValidation, "folder %s has no %s", folder, projectFilename,
		))
	}
	return out, errors.Join(wrong...)
}

// readBase returns the records of the files that the unit applied last, or none when it
// applies with no base.
func (w *unitApply) readBase(
	ctx context.Context,
	snap gorp.Snapshot,
) ([]*unitRecord, error) {
	if w.unit.Base == nil {
		return nil, nil
	}
	if w.unit.Path != "" && w.unit.Project == nil {
		return nil, errors.Wrap(
			validate.ErrValidation, "a new project has no commit that it applied last",
		)
	}
	last, err := lastCommit(ctx, snap, w.cfg.Commit, w.unit.Project)
	if err != nil {
		return nil, err
	}
	if last == nil || last.Hash != *w.unit.Base {
		return nil, impact.PlanChangedError{}
	}
	recs, err := w.readFiles(last.Path, w.unit.BaseFiles, w.lift)
	return recs, errors.Wrap(err, "the files that the unit applied last")
}

// readCore returns the records of the unit as the Core holds them, read from the files
// that an export writes.
func (w *unitApply) readCore() ([]*unitRecord, error) {
	w.stored = w.tree()
	header, err := w.stored.Header()
	if err != nil {
		return nil, err
	}
	files, err := w.stored.Files(w.types...)
	if err != nil {
		return nil, err
	}
	var (
		texts   = make(map[string]string, len(files)+1)
		holding = make(map[string][]resource.ID, len(files)+1)
		shown   = make(set.Set[resource.ID])
	)
	for _, f := range append(files, header) {
		if f.Text != nil {
			texts[f.Path] = *f.Text
			continue
		}
		if texts[f.Path], err = encode(f.Envelope); err != nil {
			return nil, err
		}
		holding[f.Path] = f.Records
		for _, id := range f.Records {
			rec, _, err := w.stored.recs.get(id)
			if err != nil {
				return nil, err
			}
			shown.Add(id)
			for _, folder := range rec.folders {
				shown.Add(folder.ID)
			}
		}
	}
	root, err := w.stored.root()
	if err != nil {
		return nil, err
	}
	recs, err := w.readFiles(root, texts, nil)
	if err != nil {
		return nil, err
	}
	next := make(map[string]int, len(holding))
	for _, r := range recs {
		r.id = holding[r.file][next[r.file]]
		next[r.file]++
	}
	if w.unit.Path != "" && w.unit.Project == nil {
		// The apply made the project, so the plan shows it as a new one.
		return nil, nil
	}
	return recs, w.refuse(slices.SortedFunc(maps.Keys(shown), compareIDs))
}

// refuse returns a resource.DeniedError when the subject cannot read each of ids.
func (w *unitApply) refuse(ids []resource.ID) error {
	return w.cfg.Resource.Refuse(w.ctx, w.tx, w.readable, ids)
}

// tree returns a Tree of the unit as the Core holds it now.
func (w *unitApply) tree() *Tree {
	return NewTree(
		w.ctx, w.cfg.ImEx, w.cfg.Channel, w.cfg.Resource, w.tx, w.readable, w.owner,
	)
}

func compareIDs(a, b resource.ID) int {
	return cmp.Or(cmp.Compare(a.Type, b.Type), cmp.Compare(a.Key, b.Key))
}
