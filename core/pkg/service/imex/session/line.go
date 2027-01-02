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
	"cmp"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"slices"

	"github.com/samber/lo"
	"github.com/synnaxlabs/synnax/pkg/service/commit"
	"github.com/synnaxlabs/synnax/pkg/service/common/hardware"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/x/content"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/validate"
)

// unitLine is a line of the plan with what its apply writes.
type unitLine struct {
	impact.UnitLine
	// match is nil for the line of a folder.
	*match
	// rule is what the line does to a retention rule, or nil for any other line.
	rule *ruleChange
	// id is the record that the apply wrote.
	id resource.ID
	// rack is the rack of a new record that needs one, or the zero ID.
	rack resource.ID
}

func (l *unitLine) applies() bool {
	if l.Choice == nil {
		return !l.needsDevice()
	}
	return *l.Choice == impact.UnitChoiceApply
}

// checkPicks returns a validation error for each second pick for one path, and for each
// pick for a path that no record and no folder of trees has.
func (w *unitApply) checkPicks(trees ...unitRecords) error {
	if len(w.request.Picks) == 0 {
		return nil
	}
	known, picked := make(set.Set[string]), make(set.Set[string])
	for _, tree := range trees {
		for _, r := range tree.records {
			known.Add(r.path)
			if r.rule != nil {
				known.Add(r.rule.path)
			}
		}
		for _, r := range tree.rules {
			known.Add(r.path)
		}
		for _, f := range foldersOf(tree.records) {
			known.Add(f.dirs.Slice()...)
		}
	}
	var wrong []error
	for _, p := range w.request.Picks {
		if picked.Contains(p.Path) {
			wrong = append(wrong, errors.Wrapf(
				validate.ErrValidation, "%q has more than one pick", p.Path,
			))
		}
		picked.Add(p.Path)
		if !known.Contains(p.Path) {
			wrong = append(wrong, errors.Wrapf(
				validate.ErrValidation,
				"no file is at %q, so a pick has no effect",
				p.Path,
			))
		}
	}
	return errors.Join(wrong...)
}

// checkFolderPick returns a validation error when a person picked to keep the folder at
// dir as the Core has it.
func (w *unitApply) checkFolderPick(dir string) error {
	pick := w.picks[dir].Choice
	if pick == nil || *pick == impact.UnitChoiceApply {
		return nil
	}
	return errors.Wrapf(
		validate.ErrValidation, "the plan offers no choice for the folder %q", dir,
	)
}

// pair pairs the files of m as the picks ask.
func (w *unitApply) pair(m *matcher) error {
	var wrong []error
	for _, p := range w.request.Picks {
		if p.From != nil {
			wrong = append(wrong, m.pick(p.Path, *p.From))
		}
	}
	m.findFits()
	return errors.Join(wrong...)
}

// plan makes a line for each change of m and of rules, the retention rules, that is
// one.
func (w *unitApply) plan(m *matcher, rules []*match) error {
	var (
		wrong []error
		made  = make(map[*match]*unitLine)
	)
	// The choice of a device decides that of each record that uses it.
	devices, rest := lo.FilterReject(m.matches, func(c *match, _ int) bool {
		return resource.IsDevice(c.target.typ)
	})
	for _, c := range slices.Concat(devices, rest, m.deleted(), rules) {
		l, ok := lineOf(c, w.request.Restore)
		if !ok {
			continue
		}
		made[c] = l
		if of := made[c.of]; of != nil && of.core == nil {
			// A new channel or project brings its retention rule.
			l.Choice = of.Choice
		}
		if pick := w.picks[l.Path].Choice; pick != nil {
			l.Choice = pick
		}
		if l.needsDevice() && l.applies() {
			// A person must pick its device.
			l.Choice = nil
		}
		err := w.waitForDevices(l)
		if err == nil {
			err = w.pickRack(l)
		}
		if err == nil {
			err = w.checkDelete(l)
		}
		if err != nil {
			if !errors.Is(err, validate.ErrValidation) {
				return err
			}
			wrong = append(wrong, err)
			continue
		}
		if w.strict && l.Choice == nil {
			wrong = append(wrong, noChoiceError(l))
		}
		if l.Path == projectFilename && l.Change == impact.UnitChangeCreate &&
			!l.applies() {
			wrong = append(wrong, c.target.at(errors.Wrap(
				validate.ErrValidation, "the files need their project",
			)))
		}
		if c.core != nil {
			if l.Before, l.BeforeText, err = contents(c.core.fileRecord); err != nil {
				return err
			}
		}
		w.lines = append(w.lines, l)
	}
	return errors.Join(wrong...)
}

// lineOf returns the line of c with its default choice, which keeps a change that only
// the Core made unless restore is set. ok is false when the files and the Core hold the
// same, or neither holds the record.
func lineOf(c *match, restore bool) (l *unitLine, ok bool) {
	t, b, s := c.target, c.base, c.core
	if t == nil && (b == nil || s == nil) {
		return nil, false
	}
	coreChoice := impact.UnitChoiceKeep
	if restore {
		coreChoice = impact.UnitChoiceApply
	}
	l = &unitLine{match: c}
	l.Side, l.Choice = impact.UnitSideFiles, new(impact.UnitChoiceApply)
	if s != nil {
		l.Record = &s.id
	}
	switch {
	case t == nil:
		l.Path, l.Type, l.Change = b.path, b.typ, impact.UnitChangeDelete
		if !b.same(s) {
			l.Side = impact.UnitSideBoth
		}
		return l, true
	case s == nil:
		l.Change = impact.UnitChangeCreate
		if b != nil {
			// Someone deleted the record, or left it out of an earlier apply.
			l.Side, l.Choice = impact.UnitSideBoth, &coreChoice
		}
	case c.device:
		l.Path, l.Type, l.Change = t.path, t.typ, impact.UnitChangeRename
		l.From = &s.path
		return l, true
	case t.same(s):
		return nil, false
	default:
		l.Change = impact.UnitChangeUpdate
		if t.env.Name != s.env.Name || !slices.Equal(t.folders, s.folders) {
			l.Change, l.From = impact.UnitChangeRename, &s.path
		}
		if !s.same(b) {
			l.Side = impact.UnitSideBoth
		}
	}
	if t.same(b) {
		l.Side, l.Choice = impact.UnitSideCore, &coreChoice
	}
	l.Path, l.Type = t.path, t.typ
	if c.needsDevice() {
		l.Devices = idsOf(c.devices, func(r *unitRecord) resource.ID { return r.id })
		return l, true
	}
	for _, f := range c.fits {
		l.Fits = append(l.Fits, f.path)
	}
	return l, true
}

// noChoiceError returns the validation error for l, which needs a pick. l can be the
// line of a folder only when it shortens the time that the Core keeps data.
func noChoiceError(l *unitLine) error {
	if l.Shortened > 0 {
		return errors.Wrapf(
			validate.ErrValidation,
			"%s: the Core would keep recorded data for less time, so a person must "+
				"pick it",
			l.Path,
		)
	}
	if l.target == nil {
		return l.base.at(errors.Wrap(
			validate.ErrValidation,
			"holds recorded data, so a person must pick its delete",
		))
	}
	if l.needsDevice() {
		return l.target.at(errNoDevice)
	}
	return l.target.at(errManyRacks)
}

// checkDelete returns a validation error when l deletes a built-in record. It takes the
// default choice from l when l deletes recorded data.
func (w *unitApply) checkDelete(l *unitLine) error {
	if l.target != nil || !l.applies() {
		return nil
	}
	if name, ok := l.core.env.Field(imex.BuiltinField); ok {
		return l.base.at(errors.Wrapf(
			validate.ErrValidation,
			"the files need the built-in %s %q, since no one can delete it",
			l.Type,
			name,
		))
	}
	if l.Type != resource.TypeChannel || w.picks[l.Path].Choice != nil {
		return nil
	}
	recorded, err := w.recorded(l.core.id)
	if recorded {
		l.Choice = nil
	}
	return err
}

// pickRack sets the rack of l when its apply needs one: the pick, or the only one that
// fits. With more, l lists them and has no choice. It returns a validation error when
// the pick does not fit.
func (w *unitApply) pickRack(l *unitLine) error {
	if l.target == nil || !l.applies() {
		return nil
	}
	needs, err := needsRack(l.match)
	if err != nil || !needs {
		return err
	}
	all, err := w.racksFor(l.Type)
	if err != nil {
		return err
	}
	l.rack, l.Racks, err = chooseRack(l.Type, all, w.picks[l.Path].Rack)
	if err != nil {
		return l.target.at(err)
	}
	if len(l.Racks) > 0 {
		l.Choice = nil
	}
	return nil
}

// chooseRack returns the rack of a new record of type t: pick, or else the first one of
// all. fits holds all of them when a person must pick one. The rack is the zero ID when
// all is empty and t can do without one. chooseRack returns a validation error when all
// does not hold pick.
func chooseRack(
	t resource.Type,
	all []rack.Rack,
	pick *rack.Key,
) (chosen resource.ID, fits []rack.Key, err error) {
	if pick != nil {
		if !slices.ContainsFunc(all, func(r rack.Rack) bool { return r.Key == *pick }) {
			return resource.ID{}, nil, errors.Wrapf(
				validate.ErrValidation, "cannot use rack %d", *pick,
			)
		}
		return pick.ResourceID(), nil, nil
	}
	if len(all) == 0 {
		if i, ok := hardware.IntegrationOf(t); ok {
			return resource.ID{}, nil, errors.Wrapf(
				validate.ErrValidation, "no rack runs the %s integration", i,
			)
		}
		return resource.ID{}, nil, nil
	}
	return all[0].ResourceID(), rackKeys(all), nil
}

// rackKeys returns the racks that a person can pick of all: none when all holds one.
func rackKeys(all []rack.Rack) []rack.Key {
	if len(all) < 2 {
		return nil
	}
	return lo.Map(all, func(r rack.Rack, _ int) rack.Key { return r.Key })
}

// racksFor returns the racks that the subject can read and that can hold a new record
// of type t.
func (w *writer) racksFor(t resource.Type) ([]rack.Rack, error) {
	q := w.cfg.Rack.NewRetrieve()
	if t == resource.TypeArc {
		q = q.Where(rack.MatchIntegration(rack.IntegrationArc))
	} else if i, ok := hardware.IntegrationOf(t); ok {
		q = q.Where(rack.MatchIntegration(i))
	}
	var all []rack.Rack
	if err := q.Entries(&all).Exec(w.ctx, w.tx); err != nil {
		return nil, err
	}
	return slices.DeleteFunc(all, func(r rack.Rack) bool {
		return !w.readable(r.ResourceID())
	}), nil
}

// needsRack reports whether the apply of the file of c makes a record that stays on a
// rack and that the file does not name: the task of an Arc, a file on a rack, or a
// device that no scan finds.
func needsRack(c *match) (bool, error) {
	if resource.IsDevice(c.target.typ) {
		return c.core == nil && !hardware.IsFound(c.target.typ), nil
	}
	racked := []resource.Type{
		resource.TypeArc, resource.TypeSecret, resource.TypeCertificate,
	}
	if !slices.Contains(racked, c.target.typ) {
		return false, nil
	}
	type body struct {
		Task   *struct{} `json:"task"`
		Source any       `json:"source"`
	}
	read := func(r *unitRecord) (b body, err error) {
		if r == nil {
			return body{}, nil
		}
		return b, json.Unmarshal([]byte(r.text), &b)
	}
	next, err := read(c.target)
	if err != nil {
		return false, c.target.at(err)
	}
	if c.target.typ != resource.TypeArc {
		return next.Source == "file" && c.core == nil, nil
	}
	now, err := read(c.core)
	return next.Task != nil && now.Task == nil, err
}

// folderLine returns the line of the folder id at the path dir.
func folderLine(dir string, id resource.ID, change impact.UnitChange) *unitLine {
	return &unitLine{
		Path:   dir,
		Type:   id.Type,
		Change: change,
		Side:   impact.UnitSideFiles,
		Record: &id,
		Choice: new(impact.UnitChoiceApply),
	}
}

// show fills in what the lines show of the records after the apply. It returns a
// validation error for each record that a file holds or that a person kept, and that
// went with a deleted one.
func (w *unitApply) show(m *matcher) error {
	now := w.tree()
	kept := lo.Filter(m.matches, func(c *match, _ int) bool {
		return c.core != nil && c.core.typ != resource.TypeProject
	})
	for _, l := range w.lines {
		if l.match == nil {
			continue
		}
		if l.target == nil {
			if !l.applies() {
				kept = append(kept, l.match)
			}
			continue
		}
		if !l.applies() {
			// The Core keeps its version, so the line shows no change.
			l.After, l.AfterText = l.Before, l.BeforeText
			continue
		}
		var err error
		if l.After, l.AfterText, err = after(now, l.Type, l.id); err != nil {
			return l.target.at(err)
		}
	}
	var wrong []error
	for _, c := range kept {
		_, ok, err := now.recs.get(c.core.id)
		if err != nil {
			return err
		}
		if !ok {
			wrong = append(wrong, cmp.Or(c.target, c.base).at(errors.Wrap(
				validate.ErrValidation,
				"the delete of another record deletes this one too",
			)))
		}
	}
	return errors.Join(wrong...)
}

// after returns the file of the record id of type t in now, with the part of the
// record, and the text beside the file.
func after(
	now *Tree,
	t resource.Type,
	id resource.ID,
) (file, beside *string, err error) {
	if t == resource.TypeProject {
		header, err := now.Header()
		if err != nil {
			return nil, nil, err
		}
		// The retention rule of the project has a line of its own.
		env, err := projectFile(header.Envelope.Name)
		if err != nil {
			return nil, nil, err
		}
		text, err := encode(env)
		return &text, nil, err
	}
	env, format, _, err := now.file(id)
	if err != nil {
		return nil, nil, err
	}
	if format.Part != nil {
		env, err = now.joinPart(new(TreeFile), id, env, *format.Part)
		if err != nil {
			return nil, nil, err
		}
	}
	if format.Text != (imex.TextFile{}) {
		rest, text, ok, err := env.TakeText(format.Text)
		if err != nil {
			return nil, nil, err
		}
		if env = rest; ok {
			beside = &text
		}
	}
	text, err := encode(env)
	return &text, beside, err
}

// markRunning marks each line that changes or deletes a running task, or one that the
// caller stopped for this apply. Call it before the writes, since a delete takes the
// task.
func (w *unitApply) markRunning() error {
	for _, l := range w.lines {
		if l.match == nil || l.Record == nil || !l.applies() {
			continue
		}
		tasks, err := w.tasksOf([]resource.ID{*l.Record})
		if err != nil {
			return err
		}
		running, err := w.runningOf(tasks)
		if err != nil {
			return err
		}
		l.Running = len(running) > 0 || lo.Some(
			w.request.Stopped, idsOf(tasks, task.ResourceID),
		)
	}
	return nil
}

// runningOf returns the running ones of tasks.
func (w *unitApply) runningOf(tasks []task.Key) ([]resource.ID, error) {
	if len(tasks) == 0 {
		return nil, nil
	}
	running, err := task.Running(w.ctx, w.tx, w.services.Status, tasks)
	return idsOf(running, task.ResourceID), err
}

// finish stores the commit of the unit and returns the result, with its lines sorted
// and its token.
func (w *unitApply) finish() (UnitResult, error) {
	if !w.request.Restore {
		if err := w.services.Commit.NewWriter(w.tx).Set(w.ctx, &commit.Commit{
			Project: w.opts.project,
			Hash:    w.unit.Commit,
			Path:    w.unit.Path,
			User:    w.request.User,
		}); err != nil {
			return UnitResult{}, err
		}
	}
	w.res.Owner = w.opts.project
	slices.SortStableFunc(w.lines, func(a, b *unitLine) int {
		return cmp.Compare(a.Path, b.Path)
	})
	w.res.Lines = make([]impact.UnitLine, len(w.lines))
	for i, l := range w.lines {
		w.res.Lines[i] = withLists(l.UnitLine)
	}
	var err error
	w.res.Token, err = w.token()
	return w.res, err
}

// withLists returns l with an empty list in place of each nil one.
func withLists(l impact.UnitLine) impact.UnitLine {
	l.Fits = append([]string{}, l.Fits...)
	l.Racks = append([]rack.Key{}, l.Racks...)
	l.Devices = append([]resource.ID{}, l.Devices...)
	l.WaitsFor = append([]string{}, l.WaitsFor...)
	l.Unmatched = append([]impact.UnmatchedLink{}, l.Unmatched...)
	return l
}

// token returns the token of the plan of w: a hash of the files, the picks, and what
// the plan shows, but not of what the Core makes at each write, such as a new key. It
// covers Running only for a delete, which stops the task.
func (w *unitApply) token() (string, error) {
	lines := slices.Clone(w.res.Lines)
	for i := range lines {
		lines[i].After, lines[i].AfterText = nil, nil
		lines[i].Running = lines[i].Running &&
			lines[i].Change == impact.UnitChangeDelete
	}
	picks := slices.Clone(w.request.Picks)
	slices.SortStableFunc(picks, func(a, b impact.UnitPick) int {
		return cmp.Compare(a.Path, b.Path)
	})
	encoded, err := json.Marshal(struct {
		Path    string
		Project *project.Key
		Commit  string
		Base    *string
		Last    string
		Files   map[string]string
		Lines   []impact.UnitLine
		Picks   []impact.UnitPick
		Holders string
		Kept    uint32
	}{
		Path:    w.unit.Path,
		Project: w.unit.Project,
		Commit:  w.unit.Commit,
		Base:    w.unit.Base,
		Last:    w.last,
		Files:   w.unit.Files,
		Lines:   lines,
		Picks:   picks,
		Holders: impact.Token("unit", w.res.Holders.Records, w.res.Holders),
		Kept:    w.res.Holders.Kept,
	}, json.Deterministic(true))
	if err != nil {
		return "", err
	}
	h := content.NewHash()
	h.Bytes(encoded)
	return h.Sum(), nil
}

// encode returns env as indented JSON, with no newline at the end.
func encode(env imex.Envelope) (string, error) {
	encoded, err := json.Marshal(env, json.Deterministic(true))
	if err != nil {
		return "", err
	}
	return indent(string(encoded))
}

func indent(text string) (string, error) {
	v := jsontext.Value(text)
	err := v.Indent(jsontext.WithIndent("  "))
	return string(v), err
}

// contents returns the text of the file of rec alone, and the text beside it.
func contents(rec fileRecord) (file, beside *string, err error) {
	text, err := indent(rec.text)
	return &text, rec.beside, err
}
