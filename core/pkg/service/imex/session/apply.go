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

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/channel/tree"
	"github.com/synnaxlabs/synnax/pkg/service/commit"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/retention/runtime"
	"github.com/synnaxlabs/synnax/pkg/service/status"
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
	// RetentionRuntime finds the retention rule that applies to each channel.
	//
	// [REQUIRED]
	RetentionRuntime *runtime.Service
	// ChannelTree renames and moves the channels and their folders, with the text that
	// names them.
	//
	// [REQUIRED]
	ChannelTree *tree.Service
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
	// Status tells which tasks are running.
	//
	// [REQUIRED]
	Status *status.Service
}

var _ config.Config[ApplierConfig] = ApplierConfig{}

// Override implements config.Config.
func (c ApplierConfig) Override(other ApplierConfig) ApplierConfig {
	c.CopierConfig = c.CopierConfig.Override(other.CopierConfig)
	c.RetentionRuntime = override.Nil(c.RetentionRuntime, other.RetentionRuntime)
	c.ChannelTree = override.Nil(c.ChannelTree, other.ChannelTree)
	c.Impact = override.Nil(c.Impact, other.Impact)
	c.Commit = override.Nil(c.Commit, other.Commit)
	c.Rack = override.Nil(c.Rack, other.Rack)
	c.Status = override.Nil(c.Status, other.Status)
	return c
}

// Validate implements config.Config.
func (c ApplierConfig) Validate() error {
	v := validate.New()
	v.Exec(c.CopierConfig.Validate)
	v.NotNil("retention_runtime", c.RetentionRuntime)
	v.NotNil("channel_tree", c.ChannelTree)
	v.NotNil("impact", c.Impact)
	v.NotNil("commit", c.Commit)
	v.NotNil("rack", c.Rack)
	v.NotNil("status", c.Status)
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
	w := a.newUnitApply(unit, opts, strict)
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
	if err = w.nameDefaults(&base.records, &w.unit.files.records); err != nil {
		return UnitResult{}, err
	}
	files := w.unit.files
	if err = w.checkPicks(base, files, core); err != nil {
		return UnitResult{}, err
	}
	moves := moveFolders(base, files, core)
	m, err := newMatcher(w.cfg.ImEx, base.records, files.records, core.records)
	if err != nil {
		return UnitResult{}, err
	}
	if err = w.pair(m); err != nil {
		return UnitResult{}, err
	}
	if err = w.matchDevices(m); err != nil {
		return UnitResult{}, err
	}
	rules := matchRules(m, base, files, core)
	if err = w.plan(m, rules); err != nil {
		return UnitResult{}, err
	}
	if err = w.markRunning(); err != nil {
		return UnitResult{}, err
	}
	keeps, err := w.startKeepTest(rules, core, moves)
	if err != nil {
		return UnitResult{}, err
	}
	if err = w.writeAll(m, rules, moves); err != nil {
		return UnitResult{}, err
	}
	if err = w.removeFolders(base.records, files.records); err != nil {
		return UnitResult{}, err
	}
	if err = w.checkKeeps(keeps); err != nil {
		return UnitResult{}, err
	}
	if err = w.show(m); err != nil {
		return UnitResult{}, err
	}
	return w.finish()
}

func (a *Applier) newUnitApply(
	unit ReadUnit,
	opts UnitOptions,
	strict bool,
) *unitApply {
	w := &unitApply{
		services:  a.cfg,
		unit:      unit,
		request:   opts,
		strict:    strict,
		types:     typesOf(unit.Path),
		unmatched: make(map[string][]impact.UnmatchedLink),
		leftOut:   make(map[named]string),
		arrived:   make(set.Set[named]),
		picks: lo.KeyBy(opts.Picks, func(p impact.UnitPick) string {
			return p.Path
		}),
	}
	w.res.Project = unit.Project
	return w
}

// writeAll writes each line of w that applies. It moves the folders first, then writes
// the records type by type, then the retention rules, and then deletes. The error names
// each record of the first type with one that it cannot write.
func (w *unitApply) writeAll(
	m *matcher,
	rules []*match,
	moves []folderMove,
) error {
	for _, move := range moves {
		if err := w.renameFolder(move); err != nil {
			return inFile(err, slices.Min(slices.Collect(maps.Keys(move.dirs))))
		}
	}
	deletes := w.deletes()
	w.recs.gone = set.New(deletes...)
	byType := lo.GroupBy(w.lines, func(l *unitLine) resource.Type { return l.Type })
	for _, t := range append([]resource.Type{resource.TypeProject}, w.types...) {
		if err := w.writeType(m, t, byType[t]); err != nil {
			return err
		}
	}
	if err := w.writeRules(rules, byType[resource.TypeRetentionRule]); err != nil {
		return err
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

// writeType writes each of lines, the lines of type t, that applies. The error names
// each record that it cannot write.
func (w *unitApply) writeType(m *matcher, t resource.Type, lines []*unitLine) error {
	if t == resource.TypeChannel {
		if err := w.placeChannels(); err != nil {
			return err
		}
	}
	var wrong []error
	for _, l := range lines {
		if l.target == nil {
			continue
		}
		var err error
		if l.applies() {
			err = w.writeLine(l)
		} else {
			err = w.listUnmatched(l)
		}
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
	if err := w.complete(t); err != nil || t != resource.TypeChannel {
		return err
	}
	if err := w.checkWrites(); err != nil {
		return err
	}
	if err := w.writeCalculations(m); err != nil {
		return err
	}
	return w.checkReads(m)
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
	l.Unmatched = w.unmatched[l.target.file]
	return err
}

// listUnmatched lists the links that an apply of the file of l would leave out, when l
// is a device or a panel that stays as it is.
func (w *unitApply) listUnmatched(l *unitLine) error {
	if !resource.IsDevice(l.target.typ) && l.target.typ != resource.TypePanel {
		return nil
	}
	format, err := w.services.ImEx.Format(l.target.env)
	if err != nil {
		return err
	}
	_, err = l.target.env.MapLinks(recordLinks(format), func(
		link imex.Link,
		at []string,
		name imex.Name,
	) (imex.Name, bool, error) {
		_, err := w.leave(l.target.fileRecord, link.Type, at, name)
		return name, true, err
	})
	l.Unmatched = w.unmatched[l.target.file]
	return err
}

// checkWrites returns a validation error that names each link to a channel in the files
// that the apply writes whose path matches no channel.
func (w *unitApply) checkWrites() error {
	var writes []fileRecord
	for _, l := range w.lines {
		if l.match != nil && l.target != nil && l.applies() &&
			l.Type != resource.TypeProject {
			writes = append(writes, l.target.fileRecord)
		}
	}
	return w.checkChannels(writes)
}

// checkUnchanged returns a validation error for each file that names a record that the
// apply deletes, or that has another name or folder now, and whose own record the apply
// does not write.
func (w *unitApply) checkUnchanged(m *matcher) error {
	var (
		now       = w.tree()
		unchanged []fileRecord
		envelopes []imex.Envelope
		wrong     []error
	)
	for _, c := range m.matches {
		if c.target.typ == resource.TypeProject || !c.target.same(c.core) {
			continue
		}
		env, err := w.open(c.target.fileRecord, nil)
		unchanged = append(unchanged, c.target.fileRecord)
		envelopes = append(envelopes, env)
		if err == nil && c.target.typ == resource.TypeArc {
			err = checkText(now, c)
		}
		if err != nil {
			wrong = append(wrong, c.target.at(err))
		}
	}
	wrong = append(wrong, w.checkChannels(unchanged))
	if err := errors.Join(wrong...); err != nil {
		return err
	}
	for i, rec := range unchanged {
		if _, err := w.decode(rec, envelopes[i]); err != nil {
			wrong = append(wrong, rec.at(err))
		}
	}
	return errors.Join(wrong...)
}

// checkText returns a validation error when the text of the Arc of c, whose file did
// not change, followed the new path of a channel.
func checkText(now *Tree, c *match) error {
	file, beside, err := after(now, c.core.typ, c.core.id)
	if err != nil {
		return err
	}
	stored, err := contentOf(c.core.typ, *file, beside)
	if err != nil || stored.same(c.target.content) {
		return err
	}
	return errors.Wrap(
		validate.ErrValidation, "the text names a channel by the path that it had",
	)
}

// deletes returns the records that the lines of w delete, sorted. A retention rule
// holds no other record, so writeRules deletes it.
func (w *unitApply) deletes() []resource.ID {
	var out []resource.ID
	for _, l := range w.lines {
		if l.match != nil && l.target == nil && l.applies() &&
			l.Type != resource.TypeRetentionRule {
			out = append(out, *l.Record)
		}
	}
	slices.SortFunc(out, resource.ID.Compare)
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
	// A record that the apply made has a line of its own.
	w.res.Holders.Entries = slices.DeleteFunc(
		w.res.Holders.Entries,
		func(e impact.Entry) bool { return w.made.Contains(e.Record) },
	)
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
	if tasks, err = w.tasksOf(stopping); err != nil {
		return err
	}
	if w.res.Stops, err = w.runningOf(tasks); err != nil {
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
		maps.Keys(w.request.HolderPicks), resource.ID.Compare,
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
