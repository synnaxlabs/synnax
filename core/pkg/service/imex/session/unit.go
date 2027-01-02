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
	"encoding/json/jsontext"
	"maps"
	"path"
	"slices"
	"strings"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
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

// ReadUnit is a Unit whose files Applier.Read read.
type ReadUnit struct {
	Unit
	files unitRecords
	base  []unitRecords
}

// unitRecords are the records of the files of one unit, in the form that a plan
// compares. The project is the first one.
type unitRecords struct {
	folder  string
	records []*unitRecord
	// rules are the retention rules that no record of records holds: those of the
	// folders of channels, and that of the whole Core, which has no folders.
	rules []*unitRecord
}

// Read reads the files of unit for Plan and Apply, and prepares the edit of the texts
// that name a channel. Every other write waits for the transaction of those two, so
// call Read before it opens, with no open snapshot. Read returns a validation error
// that names every file that it cannot read. It does not look at the links or the
// fields of a record.
func (a *Applier) Read(ctx context.Context, unit Unit) (ReadUnit, error) {
	// Git can write the line breaks of Windows in a checkout.
	unit.Files = withoutCarriageReturns(unit.Files)
	unit.BaseFiles = withoutCarriageReturns(unit.BaseFiles)
	read := ReadUnit{Unit: unit}
	lift := newLifter(ctx, a.cfg.ImEx)
	units, err := readUnits(a.cfg.ImEx, unit.Files, lift)
	if err != nil {
		return ReadUnit{}, err
	}
	if read.files, err = recordsOf(units, unit.Path); err != nil {
		return ReadUnit{}, err
	}
	read.base, err = readUnits(a.cfg.ImEx, unit.BaseFiles, lift)
	if err != nil {
		return ReadUnit{}, errors.Wrap(err, "the files that the unit applied last")
	}
	if err = a.cfg.ChannelTree.Refresh(ctx); err != nil {
		return ReadUnit{}, err
	}
	return read, nil
}

// withoutCarriageReturns returns files with "\n" for each line break of Windows.
func withoutCarriageReturns(files map[string]string) map[string]string {
	return lo.MapValues(files, func(text, _ string) string {
		return strings.ReplaceAll(text, "\r\n", "\n")
	})
}

// typesOf returns the types of the records that the unit at folder can hold.
func typesOf(folder string) []resource.Type {
	if folder == "" {
		return treeTypes
	}
	return projectTypes
}

// readUnits returns the records of files, the files of a tree, by their units. lift is
// that of readFiles.
func readUnits(
	registry *imex.Service,
	files map[string]string,
	lift *lifter,
) ([]unitRecords, error) {
	units, err := readFiles(registry, files, lift)
	if err != nil {
		return nil, err
	}
	var (
		out   = make([]unitRecords, len(units))
		wrong []error
	)
	for i, u := range units {
		out[i].folder = u.folder
		wrong = append(wrong, checkTypes(u, typesOf(u.folder)))
		if u.folder != "" {
			rec, err := projectRecord(u)
			if err != nil {
				return nil, err
			}
			u.records = slices.Insert(u.records, 0, rec)
		} else if u.rule != nil {
			u.folderRules = append(u.folderRules, *u.rule)
		}
		for _, rec := range u.records {
			r, err := newUnitRecord(u, rec)
			if err != nil {
				return nil, err
			}
			out[i].records = append(out[i].records, r)
		}
		for _, rule := range u.folderRules {
			r, err := newFolderRule(u, rule)
			if err != nil {
				return nil, err
			}
			out[i].rules = append(out[i].rules, r)
		}
	}
	return out, errors.Join(wrong...)
}

// projectRecord returns the record of the project of unit.
func projectRecord(unit unitFiles) (fileRecord, error) {
	env, err := projectFile(unit.name)
	if err != nil {
		return fileRecord{}, err
	}
	text, err := encode(env)
	if err != nil {
		return fileRecord{}, err
	}
	return fileRecord{
		text: text,
		file: path.Join(unit.folder, projectFilename),
		typ:  resource.TypeProject,
		env:  env,
		rule: unit.rule,
	}, nil
}

// recordsOf returns a copy of each record and rule of the unit of units at folder. It
// returns a validation error when another unit holds one too.
func recordsOf(units []unitRecords, folder string) (unitRecords, error) {
	where := errors.Wrapf(
		validate.ErrValidation, "is outside the folder %s of the unit", folder,
	)
	if folder == "" {
		where = errors.Wrap(
			validate.ErrValidation,
			"is in a project, and the unit is the global records",
		)
	}
	var (
		out   = unitRecords{folder: folder}
		wrong []error
		found bool
	)
	for _, u := range units {
		if u.folder != folder {
			for _, r := range slices.Concat(u.records, u.rules) {
				wrong = append(wrong, r.at(where))
			}
			continue
		}
		found = true
		for _, r := range u.records {
			out.records = append(out.records, new(*r))
		}
		for _, r := range u.rules {
			out.rules = append(out.rules, new(*r))
		}
	}
	if !found {
		wrong = append(wrong, errors.Wrapf(
			validate.ErrValidation, "folder %s has no %s", folder, projectFilename,
		))
	}
	return out, errors.Join(wrong...)
}

// UnitOptions are the inputs of the caller to Plan and Apply.
type UnitOptions struct {
	// User is who applies the unit, or nil for no user.
	User *user.Key
	// Picks are the picks for the lines of the plan, at most one for each path. A pick
	// for a record or a folder with no line has no effect. One for a path that is in no
	// tree fails.
	Picks []impact.UnitPick
	// HolderPicks are the picks for the records that hold a deleted record. A pick for
	// any other record fails.
	HolderPicks map[resource.ID]impact.Effect
	// Token is the token of the plan that the caller saw. Empty skips the check. Plan
	// ignores it.
	Token string
	// Stopped are the tasks of the UnitResult.Stops of an earlier try with the same
	// token, which the caller stopped since. The plan still shows that they were
	// running.
	Stopped []resource.ID
	// Retrievable reports whether the subject can retrieve a stored record. A file can
	// name only such records and those that the apply makes. Nil means every record.
	Retrievable func(resource.ID) bool
	// Allows reports whether the subject can do action to the record with id. Nil
	// accepts nothing.
	Allows func(action access.Action, id resource.ID) bool
	// Restore takes the unit back to the files, which are older than its records. Each
	// line then takes its file by default, also over a change that only the Core made,
	// and the unit keeps the commit that it last applied.
	Restore bool
}

// UnitResult is what an apply of a unit does, or would do.
type UnitResult struct {
	impact.UnitPlan
	// Owner is the project that holds the records, also when the apply made it. It is
	// nil for the Global tier.
	Owner *project.Key
	// Stops are the running tasks that the caller must stop before the apply deletes
	// them.
	Stops []resource.ID
}

// unitApply is one apply of a unit.
type unitApply struct {
	*writer
	services ApplierConfig
	unit     ReadUnit
	request  UnitOptions
	picks    map[string]impact.UnitPick
	// strict refuses a line that needs a pick, and a delete that a holder refuses.
	strict bool
	// types are the types of the records that the unit can hold.
	types []resource.Type
	// last is the hash of the commit that the unit applied last, or "" for none.
	last string
	// stored writes the files of the unit as the Core holds them before the apply.
	stored *Tree
	lines  []*unitLine
	// unmatched holds the links that leave left out, by the file that holds them.
	unmatched map[string][]impact.UnmatchedLink
	// fresh holds the line of each device that the unit did not have before, and of
	// each such record that the apply leaves out with one.
	fresh map[named]*unitLine
	res   UnitResult
}

// start makes the writer of w. For the files of a new project, it makes the project
// first.
func (w *unitApply) start(ctx context.Context, tx gorp.Tx) error {
	owner := w.unit.Project
	if w.unit.Path == "" {
		if owner != nil {
			return validate.PathedError(errors.Wrap(
				validate.ErrValidation, "the global records are in no project",
			), "project")
		}
	} else if owner == nil {
		file := w.unit.files.records[0]
		p := project.Project{Name: file.env.Name}
		if err := w.services.Project.NewWriter(tx).Create(ctx, &p); err != nil {
			return file.at(err)
		}
		owner = &p.Key
	}
	w.writer = newWriter(ctx, tx, w.services.CopierConfig, writerOptions{
		project:     owner,
		retrievable: w.request.Retrievable,
		allows:      w.request.Allows,
		leave:       w.leave,
	})
	return nil
}

// leave leaves out a link that the apply cannot set, and lists it: one of a device to a
// secret or a certificate that the Core does not have, and one of a panel to a record
// that the apply leaves out. A person makes the secret and the certificate apart from
// the files, which hold no value, so a device can come first.
func (w *unitApply) leave(
	rec fileRecord,
	t resource.Type,
	at []string,
	name imex.Name,
) (bool, error) {
	switch {
	case resource.IsDevice(rec.typ):
		if t != resource.TypeSecret && t != resource.TypeCertificate {
			return false, nil
		}
	case rec.typ == resource.TypePanel:
		l, ok := w.fresh[named{typ: t, path: name.Text}]
		if !ok || l.applies() || name.Project != "" {
			return false, nil
		}
	default:
		return false, nil
	}
	found, err := w.recs.named(t, name.Text)
	if err != nil || len(found) > 0 {
		return false, err
	}
	w.unmatched[rec.file] = append(w.unmatched[rec.file], impact.UnmatchedLink{
		Field: strings.Join(at, "."), Type: t, Name: name.Text,
	})
	return true, nil
}

// readBase returns the records of the files that the unit applied last, or none when it
// applies with no base. It sets w.last.
func (w *unitApply) readBase(
	ctx context.Context,
	snap gorp.Snapshot,
) (unitRecords, error) {
	if w.unit.Path != "" && w.unit.Project == nil {
		if w.unit.Base == nil {
			return unitRecords{}, nil
		}
		return unitRecords{}, errors.Wrap(
			validate.ErrValidation, "a new project has no commit that it applied last",
		)
	}
	last, err := lastCommit(ctx, snap, w.services.Commit, w.unit.Project)
	if err != nil {
		return unitRecords{}, err
	}
	if last != nil {
		w.last = last.Hash
	}
	if w.unit.Base == nil {
		return unitRecords{}, nil
	}
	if last == nil || last.Hash != *w.unit.Base {
		return unitRecords{}, impact.PlanChangedError{}
	}
	recs, err := recordsOf(w.unit.base, last.Path)
	return recs, errors.Wrap(err, "the files that the unit applied last")
}

// nameDefaults puts in each of sets, records of files, the text of each link that holds
// its default as an export writes it now. The env of a record keeps the default, so a
// write needs no path for it.
func (w *unitApply) nameDefaults(sets ...*[]*unitRecord) error {
	for _, set := range sets {
		named := slices.Clone(*set)
		for i, r := range named {
			var err error
			if named[i], err = nameDefaults(w.cfg.ImEx, w.stored.recs, r); err != nil {
				return r.at(err)
			}
		}
		*set = named
	}
	return nil
}

// nameDefaults returns a copy of r whose text names each default by its path in recs,
// or r when it holds none.
func nameDefaults(
	registry *imex.Service,
	recs *records,
	r *unitRecord,
) (*unitRecord, error) {
	if r.typ == resource.TypeProject || !holdsDefault(r.text) {
		return r, nil
	}
	format, err := registry.Format(r.env)
	if err != nil {
		return nil, err
	}
	env, err := decodeText(File{Text: r.text})
	if err != nil {
		return nil, err
	}
	if env, err = env.MapLinks(recordLinks(format), func(
		l imex.Link,
		_ []string,
		name imex.Name,
	) (imex.Name, bool, error) {
		if !isDefault(l, name) {
			return name, true, nil
		}
		name, err := recs.nameOf(l, name.Text)
		return name, name != imex.Name{}, err
	}); err != nil {
		return nil, err
	}
	body, err := env.Decode[jsontext.Value]()
	if err != nil {
		return nil, err
	}
	named := *r
	if named.text, err = indent(string(body)); err != nil {
		return nil, err
	}
	named.content, err = contentOf(named.typ, named.text, named.beside)
	return &named, err
}

// storedFiles returns the files of the unit as the Core holds it: those that an export
// writes, and those of the folders with a retention rule and no channel, since the tree
// to apply can give such a folder its channels again.
func (w *unitApply) storedFiles() ([]TreeFile, error) {
	w.stored = w.tree()
	w.stored.ruled = true
	header, err := w.stored.Header()
	if err != nil {
		return nil, err
	}
	files, err := w.stored.Files(w.types...)
	if err != nil {
		return nil, err
	}
	if w.unit.Path == "" {
		rule, err := w.stored.coreRule()
		if err != nil {
			return nil, err
		}
		files = append(files, rule...)
	}
	return append(files, header), nil
}

// readCore returns the records of the unit as the Core holds them.
func (w *unitApply) readCore() (unitRecords, error) {
	files, err := w.storedFiles()
	if err != nil {
		return unitRecords{}, err
	}
	var (
		texts   = make(map[string]string, len(files))
		holding = make(map[string][]resource.ID, len(files))
		shown   = make(set.Set[resource.ID])
	)
	for _, f := range files {
		if f.Text != nil {
			texts[f.Path] = *f.Text
			continue
		}
		if texts[f.Path], err = encode(f.Envelope); err != nil {
			return unitRecords{}, err
		}
		holding[f.Path] = f.Records
		for _, id := range f.Records {
			rec, _, err := w.stored.recs.get(id)
			if err != nil {
				return unitRecords{}, err
			}
			shown.Add(id)
			for _, folder := range rec.folders {
				shown.Add(folder.ID)
			}
		}
	}
	root, err := w.stored.root()
	if err != nil {
		return unitRecords{}, err
	}
	units, err := readUnits(w.cfg.ImEx, texts, nil)
	if err != nil {
		return unitRecords{}, errors.Wrap(err, "the files of the records in the Core")
	}
	recs, err := recordsOf(units, root)
	if err != nil {
		return unitRecords{}, err
	}
	setIDs(recs, holding)
	if w.unit.Path != "" && w.unit.Project == nil {
		// The apply made the project, so the plan shows it as a new one.
		return unitRecords{}, nil
	}
	return recs, w.refuse(slices.SortedFunc(maps.Keys(shown), resource.ID.Compare))
}

// setIDs gives each of recs the ID of its record. holding maps the path of a file to
// the records that it holds, in their order in the file.
func setIDs(recs unitRecords, holding map[string][]resource.ID) {
	next := make(map[string]int, len(holding))
	take := func(file string) resource.ID {
		next[file]++
		return holding[file][next[file]-1]
	}
	for _, r := range recs.records {
		r.id = take(r.file)
		if r.part != nil {
			r.partID = take(r.file)
		}
		if r.rule != nil {
			r.rule.id = take(r.file)
		}
	}
	for _, r := range recs.rules {
		r.id = take(r.file)
	}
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
