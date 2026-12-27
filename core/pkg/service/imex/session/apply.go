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
	"maps"
	"slices"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/arc/directory"
	"github.com/synnaxlabs/synnax/pkg/service/commit"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/validate"
)

// ApplierConfig is the configuration for creating an Applier.
type ApplierConfig struct {
	CopierConfig
	// Impact plans and applies the deletes.
	//
	// [REQUIRED]
	Impact *impact.Service
	// Commit stores the commit that each unit last applied.
	//
	// [REQUIRED]
	Commit *commit.Service
	// Rack finds the racks for the new records that need one.
	//
	// [REQUIRED]
	Rack *rack.Service
	// Stopper finds the running tasks.
	//
	// [REQUIRED]
	Stopper *task.Stopper
}

var _ config.Config[ApplierConfig] = ApplierConfig{}

// Override implements config.Config.
func (c ApplierConfig) Override(other ApplierConfig) ApplierConfig {
	c.CopierConfig = c.CopierConfig.Override(other.CopierConfig)
	c.Impact = override.Nil(c.Impact, other.Impact)
	c.Commit = override.Nil(c.Commit, other.Commit)
	c.Rack = override.Nil(c.Rack, other.Rack)
	c.Stopper = override.Nil(c.Stopper, other.Stopper)
	return c
}

// Validate implements config.Config.
func (c ApplierConfig) Validate() error {
	v := validate.New()
	v.Exec(c.CopierConfig.Validate)
	v.NotNil("impact", c.Impact)
	v.NotNil("commit", c.Commit)
	v.NotNil("rack", c.Rack)
	v.NotNil("stopper", c.Stopper)
	return v.Error()
}

// Applier makes the records of a unit match its files. A unit is one project, or the
// global records.
type Applier struct{ cfg ApplierConfig }

// NewApplier returns an Applier built from the configs, each overriding the one before.
func NewApplier(cfgs ...ApplierConfig) (*Applier, error) {
	cfg, err := config.New(ApplierConfig{}, cfgs...)
	if err != nil {
		return nil, err
	}
	return &Applier{cfg: cfg}, nil
}

// Plan returns what an apply of unit does with the picks of opts. It writes what Apply
// writes in tx, so it finds each error that only a write finds, and the caller must
// roll tx back. A line that needs a pick has no choice, and Plan goes on with the first
// thing that a person can pick. A delete that a holder refuses is not in tx.
//
// Plan returns a validation error that names every file of the first type with a file
// that it cannot write, and one that names each pick that has no path in the plan. It
// returns an impact.PlanChangedError when the unit applied another commit than
// unit.Base, and a resource.DeniedError when opts.Retrievable refuses a record that the
// plan shows.
func (a *Applier) Plan(
	ctx context.Context,
	tx gorp.Tx,
	unit ReadUnit,
	opts UnitOptions,
) (UnitResult, error) {
	return a.apply(ctx, tx, unit, opts, false)
}

// Apply makes the records of unit match its files in tx, with the picks of opts, and
// stores the commit of unit. It fails as Plan does, with a validation error for a line
// that needs a pick, with a gorp.RestrictError for a delete that a holder refuses, and
// with an impact.PlanChangedError when opts.Token is not the token of its plan. The
// caller must roll tx back when Apply fails.
func (a *Applier) Apply(
	ctx context.Context,
	tx gorp.Tx,
	unit ReadUnit,
	opts UnitOptions,
) (UnitResult, error) {
	res, err := a.apply(ctx, tx, unit, opts, true)
	if err != nil {
		return UnitResult{}, err
	}
	if opts.Token != "" && res.Token != opts.Token {
		return UnitResult{}, impact.PlanChangedError{Plan: res.Holders}
	}
	return res, nil
}

func (a *Applier) apply(
	ctx context.Context,
	tx gorp.Tx,
	unit ReadUnit,
	opts UnitOptions,
	strict bool,
) (UnitResult, error) {
	w := &unitApply{
		services: a.cfg,
		unit:     unit,
		request:  opts,
		strict:   strict,
		types:    typesOf(unit.Path),
		picks: lo.KeyBy(opts.Picks, func(p impact.UnitPick) string {
			return p.Path
		}),
	}
	w.res.Project = unit.Project
	base, err := w.readBase(ctx, tx)
	if err != nil {
		return UnitResult{}, err
	}
	if err = w.start(ctx, tx); err != nil {
		return UnitResult{}, err
	}
	core, err := w.readCore()
	if err != nil {
		return UnitResult{}, err
	}
	if err = w.checkPicks(base, unit.files, core); err != nil {
		return UnitResult{}, err
	}
	moves := moveFolders(base, unit.files, core)
	m := newMatcher(base, unit.files, core)
	if err = w.pair(m); err != nil {
		return UnitResult{}, err
	}
	if err = w.plan(m); err != nil {
		return UnitResult{}, err
	}
	if err = w.markRunning(); err != nil {
		return UnitResult{}, err
	}
	if err = w.writeAll(m, moves); err != nil {
		return UnitResult{}, err
	}
	if err = w.removeFolders(base, unit.files); err != nil {
		return UnitResult{}, err
	}
	if err = w.show(m); err != nil {
		return UnitResult{}, err
	}
	if err = w.services.Commit.NewWriter(tx).Set(ctx, &commit.Commit{
		Project: w.opts.project,
		Hash:    unit.Commit,
		Path:    unit.Path,
		User:    opts.User,
	}); err != nil {
		return UnitResult{}, err
	}
	return w.finish()
}

// writeAll writes each line of w that applies. It moves the folders first, then writes
// the records type by type, and then deletes. The error names each record of the first
// type with one that it cannot write.
func (w *unitApply) writeAll(m *matcher, moves []folderMove) error {
	for _, move := range moves {
		if err := w.renameFolder(move); err != nil {
			return errors.Wrap(err, slices.Min(slices.Collect(maps.Keys(move.dirs))))
		}
	}
	var writes []fileRecord
	for _, l := range w.lines {
		if l.match != nil && l.target != nil && l.applies() &&
			l.Type != resource.TypeProject {
			writes = append(writes, l.target.fileRecord)
		}
	}
	if err := w.checkChannels(writes); err != nil {
		return err
	}
	deletes := w.deletes()
	w.recs.gone = set.New(deletes...)
	byType := lo.GroupBy(w.lines, func(l *unitLine) resource.Type { return l.Type })
	for _, t := range append([]resource.Type{resource.TypeProject}, w.types...) {
		var wrong []error
		for _, l := range byType[t] {
			if l.target == nil || !l.applies() {
				continue
			}
			err := w.writeLine(l)
			if err != nil && !errors.Is(err, validate.ErrValidation) {
				return l.target.at(err)
			}
			if err != nil {
				wrong = append(wrong, l.target.at(err))
			}
		}
		if err := errors.Join(wrong...); err != nil {
			return err
		}
		if err := w.complete(t); err != nil {
			return err
		}
	}
	if len(deletes) > 0 || len(moves) > 0 || lo.SomeBy(
		w.lines,
		func(l *unitLine) bool {
			return l.Change == impact.UnitChangeRename && l.applies()
		},
	) {
		if err := w.checkUnchanged(m); err != nil {
			return err
		}
	}
	if len(deletes) == 0 {
		w.res.Holders = impact.Plan{
			Entries: []impact.Entry{}, Records: []resource.ID{},
		}
		return w.checkHolderPicks()
	}
	return w.delete(deletes)
}

// renameFolder moves the folder of m and adds a line for each path of the folder.
func (w *unitApply) renameFolder(m folderMove) error {
	id, err := w.moveFolder(m)
	if err != nil {
		return err
	}
	for _, dir := range slices.Sorted(maps.Keys(m.dirs)) {
		if err = w.checkFolderPick(dir); err != nil {
			return err
		}
		l := folderLine(dir, id, impact.UnitChangeRename)
		l.From = new(m.dirs[dir])
		w.lines = append(w.lines, l)
	}
	return nil
}

// writeLine writes the record of l.
func (w *unitApply) writeLine(l *unitLine) error {
	if l.target.typ == resource.TypeProject {
		if l.core == nil {
			return nil
		}
		return w.cfg.Project.NewWriter(w.tx).
			Rename(w.ctx, *w.unit.Project, l.target.env.Name)
	}
	w.opts.rack = l.rack
	var err error
	l.id, err = w.write(l.target.fileRecord, l.Record)
	return err
}

// checkUnchanged returns a validation error for each file that names a record that the
// apply deletes, or that has another name or folder now, and whose own record the apply
// does not write.
func (w *unitApply) checkUnchanged(m *matcher) error {
	var wrong []error
	for _, c := range m.matches {
		if c.target.typ == resource.TypeProject || !c.target.same(c.core) {
			continue
		}
		if _, err := w.open(c.target.fileRecord); err != nil {
			wrong = append(wrong, c.target.at(err))
		}
	}
	return errors.Join(wrong...)
}

// deletes returns the records that the lines of w delete, sorted.
func (w *unitApply) deletes() []resource.ID {
	var out []resource.ID
	for _, l := range w.lines {
		if l.match != nil && l.target == nil && l.applies() {
			out = append(out, *l.Record)
		}
	}
	slices.SortFunc(out, compareIDs)
	return out
}

// delete deletes records with what they hold. The delete of an Arc takes its task,
// whose settings the file of the Arc held.
func (w *unitApply) delete(records []resource.ID) error {
	picks := maps.Clone(w.request.HolderPicks)
	if picks == nil {
		picks = make(map[resource.ID]impact.Effect)
	}
	tasks, err := w.tasksOf(records)
	if err != nil {
		return err
	}
	for _, key := range tasks {
		if id := task.ResourceID(key); !slices.Contains(records, id) {
			picks[id] = impact.EffectDelete
		}
	}
	allowed := func(id resource.ID) (bool, error) { return w.readable(id), nil }
	if w.res.Holders, err = w.services.Impact.Plan(
		w.ctx, w.tx, records, impact.PlanOptions{Picks: picks, Allowed: allowed},
	); err != nil {
		return err
	}
	if err = w.refuse(lo.Map(w.res.Holders.Entries, func(
		e impact.Entry,
		_ int,
	) resource.ID {
		return e.Record
	})); err != nil {
		return err
	}
	if err = w.checkHolderPicks(); err != nil {
		return err
	}
	opts := impact.ApplyOptions{
		Picks: picks, Allowed: allowed, Token: w.res.Holders.Token,
	}
	stopping, err := w.services.Impact.Stopping(w.ctx, w.tx, records, opts)
	if err != nil {
		return err
	}
	if w.res.Stops, err = w.runningOf(stopping); err != nil {
		return err
	}
	_, err = w.services.Impact.Apply(w.ctx, w.tx, records, opts)
	if _, refused := errors.AsType[gorp.RestrictError](err); refused && !w.strict {
		return nil
	}
	return err
}

// checkHolderPicks returns a validation error for each holder pick whose record holds
// none of the deleted ones, so that a wrong pick never goes unseen.
func (w *unitApply) checkHolderPicks() error {
	var wrong []error
	for _, id := range slices.SortedFunc(
		maps.Keys(w.request.HolderPicks), compareIDs,
	) {
		if !slices.ContainsFunc(w.res.Holders.Entries, func(e impact.Entry) bool {
			return e.Record == id
		}) {
			wrong = append(wrong, errors.Wrapf(
				validate.ErrValidation, "%s holds no record that the files delete", id,
			))
		}
	}
	return errors.Join(wrong...)
}

// tasksOf returns the tasks of ids: each task, and the task of each Arc.
func (w *unitApply) tasksOf(ids []resource.ID) ([]task.Key, error) {
	var (
		tasks []task.Key
		arcs  []arc.Key
	)
	for _, id := range ids {
		if id.Type != resource.TypeTask && id.Type != resource.TypeArc {
			continue
		}
		key, err := resource.ParseUUIDKey(id)
		if err != nil {
			return nil, err
		}
		if id.Type == resource.TypeTask {
			tasks = append(tasks, key)
		} else {
			arcs = append(arcs, key)
		}
	}
	if len(arcs) == 0 {
		return tasks, nil
	}
	ofArcs, err := w.cfg.Arc.TaskKeys(w.ctx, w.tx, arcs...)
	return append(tasks, ofArcs...), err
}

// removeFolders deletes each folder that base has, that target does not have, and that
// holds nothing now, since a tree has no empty folder.
func (w *unitApply) removeFolders(base, target []*unitRecord) error {
	gone := without(foldersOf(base), foldersOf(target))
	if len(gone) == 0 {
		return nil
	}
	// A folder goes after the folders in it.
	slices.SortStableFunc(gone, func(a, b *unitFolder) int {
		return len(b.names) - len(a.names)
	})
	w.recs.forgetAll()
	clear(w.folders)
	clear(w.listed)
	for _, f := range gone {
		if err := w.list(f.scope); err != nil {
			return err
		}
		at := folderKey(f.scope, f.names)
		id, ok := w.folders[at]
		if !ok {
			continue
		}
		if holds, err := w.holds(f.scope, id); err != nil || holds {
			if err != nil {
				return err
			}
			continue
		}
		if err := w.removeFolder(id); err != nil {
			return err
		}
		delete(w.folders, at)
		w.recs.forget(id.Type)
		for _, dir := range slices.Sorted(maps.Keys(f.dirs)) {
			if err := w.checkFolderPick(dir); err != nil {
				return err
			}
			w.lines = append(w.lines, folderLine(dir, id, impact.UnitChangeDelete))
		}
	}
	return nil
}

// holds reports whether the stored folder id of scope holds a record or a folder.
func (w *unitApply) holds(scope resource.Type, id resource.ID) (bool, error) {
	for _, t := range w.types {
		if folderScope(t) != scope {
			continue
		}
		all, err := w.recs.of(t)
		if err != nil {
			return false, err
		}
		if slices.ContainsFunc(all, func(r record) bool { return r.folder() == id }) {
			return true, nil
		}
	}
	for _, other := range w.folders {
		placed, err := w.recs.folder(other)
		if err != nil {
			return false, err
		}
		if slices.Contains(placed.Places, id) {
			return true, nil
		}
	}
	return false, nil
}

func (w *unitApply) removeFolder(id resource.ID) error {
	if id.Type == resource.TypeArcDirectory {
		key, err := directory.KeyFromResourceID(id)
		if err != nil {
			return err
		}
		return w.cfg.Arc.NewWriter(w.tx).DeleteDirectory(w.ctx, key)
	}
	key, err := group.KeyFromResourceID(id)
	if err != nil {
		return err
	}
	return w.cfg.Group.NewWriter(w.tx).Delete(w.ctx, key)
}
