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
	"encoding/json/jsontext"
	"encoding/json/v2"
	"slices"

	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/content"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
)

// unitLine is a line of the plan with what its apply writes.
type unitLine struct {
	impact.UnitLine
	// change is nil for the line of a folder.
	*change
	// id is the record that the apply wrote.
	id resource.ID
	// rack is the rack of a new record that needs one, or the zero ID.
	rack resource.ID
}

func (l *unitLine) applies() bool {
	return l.Choice == nil || *l.Choice == impact.UnitChoiceApply
}

// pair pairs the files of m as the picks ask.
func (w *unitApply) pair(m *matcher) error {
	var wrong []error
	for _, p := range w.in.Picks {
		if p.Pair != nil {
			wrong = append(wrong, m.pick(p.Path, *p.Pair))
		}
	}
	m.findFits()
	return errors.Join(wrong...)
}

// plan makes a line for each change of m that is one.
func (w *unitApply) plan(m *matcher) error {
	var wrong []error
	for _, c := range slices.Concat(m.changes, m.deleted()) {
		l, ok := lineOf(c)
		if !ok {
			continue
		}
		if pick := w.picks[l.Path].Choice; pick != nil {
			l.Choice = pick
		}
		if err := w.pickRack(l); err != nil {
			return err
		}
		if w.strict && l.Choice == nil {
			wrong = append(wrong, c.target.at(errors.Wrap(
				validate.ErrValidation, "needs a rack, and more than one fits",
			)))
		}
		if l.Path == projectFilename && l.Action == impact.UnitActionCreate &&
			!l.applies() {
			wrong = append(wrong, c.target.at(errors.Wrap(
				validate.ErrValidation, "the files need their project",
			)))
		}
		if c.core != nil {
			var err error
			if l.Before, l.BeforeText, err = contents(c.core.fileRecord); err != nil {
				return err
			}
		}
		w.lines = append(w.lines, l)
	}
	return errors.Join(wrong...)
}

// lineOf returns the line of c with its default choice. ok is false when the files and
// the Core hold the same, or neither holds the record.
func lineOf(c *change) (l *unitLine, ok bool) {
	t, b, s := c.target, c.base, c.core
	l = &unitLine{change: c}
	l.Side, l.Choice = impact.UnitSideFiles, new(impact.UnitChoiceApply)
	if s != nil {
		l.Record = &s.id
	}
	switch {
	case t == nil:
		l.Path, l.Type, l.Action = b.path, b.typ, impact.UnitActionDelete
		if !b.same(s) {
			l.Side = impact.UnitSideBoth
		}
		return l, true
	case s == nil:
		l.Action = impact.UnitActionCreate
		if b != nil {
			// Someone deleted the record, or left it out of an earlier apply.
			l.Side, l.Choice = impact.UnitSideBoth, new(impact.UnitChoiceKeep)
		}
	case t.same(s):
		return nil, false
	default:
		l.Action = impact.UnitActionUpdate
		if t.env.Name != s.env.Name || !slices.Equal(t.folders, s.folders) {
			l.Action, l.From = impact.UnitActionRename, &s.path
		}
		if !s.same(b) {
			l.Side = impact.UnitSideBoth
		}
	}
	if t.same(b) {
		l.Side, l.Choice = impact.UnitSideCore, new(impact.UnitChoiceKeep)
	}
	l.Path, l.Type = t.path, t.typ
	for _, f := range c.fits {
		p := impact.UnitPair{}
		if f.id.IsZero() {
			p.Path = &f.path
		} else {
			p.Record = &f.id
		}
		l.Pairs = append(l.Pairs, p)
	}
	return l, true
}

// pickRack sets the rack of l when its apply needs one: the pick, or the only one that
// fits. With more, l lists them and has no choice.
func (w *unitApply) pickRack(l *unitLine) error {
	if l.target == nil || !l.applies() {
		return nil
	}
	needs, err := needsRack(l.change)
	if err != nil || !needs {
		return err
	}
	if pick := w.picks[l.Path].Rack; pick != nil {
		l.rack = rack.ResourceID(*pick)
		return nil
	}
	q := w.cfg.Rack.NewRetrieve()
	if l.Type == resource.TypeArc {
		q = q.Where(rack.MatchIntegration(rack.IntegrationArc))
	}
	var all []rack.Rack
	if err := q.Entries(&all).Exec(w.ctx, w.tx); err != nil {
		return err
	}
	all = slices.DeleteFunc(all, func(r rack.Rack) bool {
		return !w.readable(r.ResourceID())
	})
	if len(all) == 0 {
		return nil
	}
	l.rack = all[0].ResourceID()
	if len(all) > 1 {
		l.Choice = nil
		for _, r := range all {
			l.Racks = append(l.Racks, r.Key)
		}
	}
	return nil
}

// needsRack reports whether the apply of the file of c makes a record that stays on a
// rack and that the file does not name: the task of an Arc, or a file on a rack.
func needsRack(c *change) (bool, error) {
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
	switch c.target.typ {
	case resource.TypeArc:
		now, err := read(c.core)
		return next.Task != nil && now.Task == nil, err
	case resource.TypeSecret, resource.TypeCertificate:
		return next.Source == "file" && c.core == nil, nil
	}
	return false, nil
}

// folderLine returns the line of the folder id at the path dir.
func folderLine(dir string, id resource.ID, action impact.UnitAction) *unitLine {
	return &unitLine{UnitLine: impact.UnitLine{
		Path:   dir,
		Type:   id.Type,
		Action: action,
		Side:   impact.UnitSideFiles,
		Record: &id,
		Choice: new(impact.UnitChoiceApply),
	}}
}

// show fills in what the lines show of the records after the apply. It returns a
// validation error for each file whose record went with a deleted one.
func (w *unitApply) show(m *matcher) error {
	now := w.tree()
	for _, l := range w.lines {
		if l.change == nil || l.target == nil {
			continue
		}
		if !l.applies() {
			// The Core keeps its version, so the line shows no change.
			l.After, l.AfterText = l.Before, l.BeforeText
			continue
		}
		var err error
		if l.After, l.AfterText, err = w.after(now, l); err != nil {
			return l.target.at(err)
		}
	}
	var wrong []error
	for _, c := range m.changes {
		if c.core == nil || c.core.typ == resource.TypeProject {
			continue
		}
		_, ok, err := now.recs.get(c.core.id)
		if err != nil {
			return err
		}
		if !ok {
			wrong = append(wrong, c.target.at(errors.Wrap(
				validate.ErrValidation,
				"the delete of another record deletes this one too",
			)))
		}
	}
	if err := errors.Join(wrong...); err != nil {
		return err
	}
	return w.markRunning()
}

// after returns the file of the record of l in now, and the text beside it.
func (w *unitApply) after(now *Tree, l *unitLine) (file, beside *string, err error) {
	if l.target.typ == resource.TypeProject {
		header, err := now.Header()
		if err != nil {
			return nil, nil, err
		}
		text, err := encode(header.Envelope)
		return &text, nil, err
	}
	env, format, _, err := now.file(l.id)
	if err != nil {
		return nil, nil, err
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

// markRunning marks each line that changes a running task.
func (w *unitApply) markRunning() error {
	for _, l := range w.lines {
		if l.change == nil || l.target == nil || l.Record == nil || !l.applies() {
			continue
		}
		tasks, err := w.tasksOf([]resource.ID{*l.Record})
		if err != nil {
			return err
		}
		running, err := w.cfg.Stopper.Running(w.ctx, w.tx, tasks)
		if err != nil {
			return err
		}
		l.Running = len(running) > 0
	}
	return nil
}

// finish sorts the lines and returns the result with its token.
func (w *unitApply) finish() (UnitResult, error) {
	slices.SortStableFunc(w.lines, func(a, b *unitLine) int {
		return cmp.Compare(a.Path, b.Path)
	})
	w.res.Lines = make([]impact.UnitLine, len(w.lines))
	for i, l := range w.lines {
		l.Pairs = append([]impact.UnitPair{}, l.Pairs...)
		l.Racks = append([]rack.Key{}, l.Racks...)
		w.res.Lines[i] = l.UnitLine
	}
	var err error
	w.res.Token, err = w.token()
	return w.res, err
}

// token returns the token of the plan of w: a hash of the files, the picks, and what
// the plan shows, but not of what the Core makes at each write, such as a new key.
func (w *unitApply) token() (string, error) {
	lines := slices.Clone(w.res.Lines)
	for i := range lines {
		lines[i].After, lines[i].AfterText, lines[i].Running = nil, nil, false
	}
	picks := slices.Clone(w.in.Picks)
	slices.SortStableFunc(picks, func(a, b impact.UnitPick) int {
		return cmp.Compare(a.Path, b.Path)
	})
	encoded, err := json.Marshal(struct {
		Path    string
		Project *project.Key
		Commit  string
		Base    *string
		Files   map[string]string
		Lines   []impact.UnitLine
		Picks   []impact.UnitPick
		Holders string
	}{
		Path:    w.unit.Path,
		Project: w.unit.Project,
		Commit:  w.unit.Commit,
		Base:    w.unit.Base,
		Files:   w.unit.Files,
		Lines:   lines,
		Picks:   picks,
		Holders: w.res.Holders.Token,
	}, json.Deterministic(true))
	if err != nil {
		return "", err
	}
	h := content.NewHash()
	h.Bytes(encoded)
	return h.Sum(), nil
}

// encode returns the text of env as a file of a tree holds it.
func encode(env imex.Envelope) (string, error) {
	encoded, err := json.Marshal(env)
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
