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
	"encoding/json/v2"
	"maps"
	"slices"

	"github.com/samber/lo"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/retention"
	"github.com/synnaxlabs/synnax/pkg/service/retention/runtime"
	"github.com/synnaxlabs/synnax/pkg/service/retention/versions"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/validate"
)

// ruleFilename is the name of the file at the root of a tree that holds the retention
// rule of the whole Core.
const ruleFilename = "retention.json"

// rulePart says how the file of a channel, a folder of channels, or a project holds its
// retention rule. A rule has no name, since its target says which one it is.
var rulePart = imex.Part{Field: "retention", Type: resource.TypeRetentionRule}

// ruleFields are the fields that every retention rule in a file holds.
var ruleFields = []string{"keep", "keep_longer"}

// ruleParts returns rulePart when the records in a list of format can have a retention
// rule, or nothing.
func ruleParts(format imex.Format) []imex.Part {
	if format.Type == resource.TypeChannel {
		return []imex.Part{rulePart}
	}
	return nil
}

// ruleFile returns the file of the retention rule of target, or of the whole Core for
// the zero ID, and adds the rule to f. ok is false when there is none. It returns a
// validation error that names at, the path of target, when no path names a label of the
// rule, since the rule means something else without it.
func (t *Tree) ruleFile(
	f *TreeFile,
	at string,
	target resource.ID,
) (env imex.Envelope, ok bool, err error) {
	id, ok, err := t.recs.ruleOf(target)
	if err != nil || !ok {
		return imex.Envelope{}, false, err
	}
	env, _, unnamed, err := t.file(id)
	if err != nil {
		return imex.Envelope{}, false, err
	}
	if len(unnamed) > 0 {
		return imex.Envelope{}, false, errors.Wrapf(
			validate.ErrValidation,
			"%s: no path names the label %s of the retention rule",
			at,
			unnamed[0].Target.Key,
		)
	}
	f.Records = append(f.Records, id)
	return env, true, nil
}

// joinRule returns env, the file of target, with the file of its retention rule in it,
// and adds the rule to f. It returns env when target has no rule.
func (t *Tree) joinRule(
	f *TreeFile,
	at string,
	target resource.ID,
	env imex.Envelope,
) (imex.Envelope, error) {
	rule, ok, err := t.ruleFile(f, at, target)
	if err != nil {
		return imex.Envelope{}, err
	}
	if !ok {
		return env, nil
	}
	return rulePart.Join(env, rule)
}

// coreRule returns the file of the retention rule of the whole Core, or no file when it
// has none.
func (t *Tree) coreRule() ([]TreeFile, error) {
	f := TreeFile{Path: ruleFilename}
	env, ok, err := t.ruleFile(&f, f.Path, resource.ID{})
	if err != nil || !ok {
		return nil, err
	}
	f.Envelope = env
	return []TreeFile{f}, nil
}

// checkHolder returns a validation error for each field of text, the file of a folder
// or a project, that is not one of fields and no part of a retention rule. A person
// writes these files, and a misspelled rule would have no effect.
func checkHolder(text, kind string, fields ...string) error {
	var file map[string]any
	if err := json.Unmarshal([]byte(text), &file); err != nil {
		return err
	}
	for _, name := range append(fields, rulePart.Field, rulePart.VersionField()) {
		delete(file, name)
	}
	return errors.Join(unknownFields(kind, file, map[string]any{})...)
}

// readRule returns the retention rule in the file at p, which holds a project or a
// folder, or nil when it has none. folders are the names of the folders of the rule.
func (r *fileReader) readRule(p string, folders []string) (*fileRecord, error) {
	_, text, err := rulePart.Split(r.files[p])
	if err != nil || text == "" {
		return nil, err
	}
	rec := fileRecord{text: text, file: p, in: &rulePart, folders: folders}
	return r.liftedRule(rec)
}

// liftedRule returns rec, the text of a retention rule, as a record.
func (r *fileReader) liftedRule(rec fileRecord) (*fileRecord, error) {
	var err error
	rec.typ = resource.TypeRetentionRule
	if rec.env, err = decodeText(File{Text: rec.text}); err != nil {
		return nil, rec.pathed(err)
	}
	if rec, err = r.lifted(rec); err != nil {
		return nil, rec.pathed(err)
	}
	return &rec, nil
}

// readCoreRule reads the file at p, which holds the retention rule of the whole Core,
// for unit, the global records.
func (r *fileReader) readCoreRule(unit *unitFiles, p string) error {
	env, err := decodeText(File{Text: r.files[p]})
	if err != nil {
		return err
	}
	if env.Type != string(resource.TypeRetentionRule) {
		return validate.PathedError(errors.Wrapf(
			validate.ErrValidation, "must be %q", resource.TypeRetentionRule,
		), "type")
	}
	unit.rule, err = r.liftedRule(fileRecord{text: r.files[p], file: p})
	return err
}

// readFolderRule reads the retention rule in the file at p, the file of a folder of
// records of type typ. names are the names of the folder and of those above it.
func (r *fileReader) readFolderRule(
	unit *unitFiles,
	p string,
	typ resource.Type,
	names []string,
) error {
	rule, err := r.readRule(p, names)
	if err != nil || rule == nil {
		return err
	}
	if typ != resource.TypeChannel {
		return validate.PathedError(errors.Wrap(
			validate.ErrValidation,
			"only a folder of channels can have a retention rule",
		), rulePart.Field)
	}
	unit.folderRules = append(unit.folderRules, *rule)
	return nil
}

// checkFolderRules returns a validation error for each retention rule of units whose
// folder holds no channel, since a tree has no such folder, and for each second rule of
// one folder.
func checkFolderRules(units []unitFiles) error {
	var wrong []error
	for _, u := range units {
		if len(u.folderRules) == 0 {
			continue
		}
		folders := make(set.Set[string])
		for _, rec := range u.records {
			if rec.typ != resource.TypeChannel {
				continue
			}
			for n := len(rec.folders); n > 0; n-- {
				folders.Add(quoted(rec.folders[:n]))
			}
		}
		held := make(map[string]string, len(u.folderRules))
		for _, rule := range u.folderRules {
			at := quoted(rule.folders)
			if other, ok := held[at]; ok {
				wrong = append(wrong, rule.at(errors.Wrapf(
					validate.ErrValidation, "%s holds a rule of the folder too", other,
				)))
			}
			held[at] = rule.file
			if !folders.Contains(at) {
				wrong = append(wrong, rule.at(errors.Wrap(
					validate.ErrValidation, "the folder holds no channel",
				)))
			}
		}
	}
	return errors.Join(wrong...)
}

// rulePath returns the path of the line of the retention rule of r.
func (r *unitRecord) rulePath() string {
	at := r.filePath + ":" + rulePart.Field
	if r.entry != nil {
		at += "#" + r.env.Name
	}
	return at
}

// newFolderRule returns rule, the retention rule of a folder of unit or of the whole
// Core, as a record.
func newFolderRule(unit unitFiles, rule fileRecord) (*unitRecord, error) {
	r, err := newUnitRecord(unit, rule)
	if err == nil && rule.in != nil {
		r.path = r.rulePath()
	}
	return r, err
}

// matchRules returns a match for each retention rule of the three trees of m whose
// target the files hold. The rule of any other target goes with it.
func matchRules(m *matcher, base, target, core unitRecords) []*match {
	var rules []*match
	add := func(c match) {
		if c.base != nil || c.target != nil || c.core != nil {
			rules = append(rules, &c)
		}
	}
	ruleOf := func(r *unitRecord) *unitRecord {
		if r == nil {
			return nil
		}
		return r.rule
	}
	for _, c := range m.matches {
		add(match{
			base: ruleOf(c.base), target: ruleOf(c.target), core: ruleOf(c.core), of: c,
		})
	}
	byFolder := func(recs unitRecords) map[string]*unitRecord {
		return lo.KeyBy(recs.rules, func(r *unitRecord) string {
			return folderKey(resource.TypeChannel, r.folders)
		})
	}
	var (
		was, is, stored = byFolder(base), byFolder(target), byFolder(core)
		held            = foldersOf(target.records)
		// The whole Core has no folder.
		at = []string{folderKey(resource.TypeChannel, nil)}
	)
	for key, f := range held {
		if f.scope == resource.TypeChannel {
			at = append(at, key)
		}
	}
	slices.Sort(at)
	for _, key := range at {
		add(match{base: was[key], target: is[key], core: stored[key]})
	}
	return rules
}

// openRule returns the retention rule of rec with the key of each label that it names,
// and with no target. It returns a validation error when a name matches no label.
func (w *writer) openRule(rec fileRecord) (retention.Rule, error) {
	env, err := resolveLinks(rec.env, versions.Links, w.recs, nil)
	if err != nil {
		return retention.Rule{}, err
	}
	return versions.DecodeImExEnvelope(w.ctx, env)
}

// mayWrite reports whether the subject can delete the samples of r, which it needs to
// write r.
func (w *writer) mayWrite(r retention.Rule) bool {
	return w.opts.allows != nil &&
		w.opts.allows(access.ActionDelete, retention.SamplesOf(r))
}

// channelFolder returns the stored folder of channels at the path names. ok is false
// when there is none.
func (w *writer) channelFolder(names []string) (id resource.ID, ok bool, err error) {
	if err = w.list(resource.TypeChannel); err != nil {
		return resource.ID{}, false, err
	}
	id, ok = w.folders[folderKey(resource.TypeChannel, names)]
	return id, ok, nil
}

// ruleChange is what a line does to a retention rule.
type ruleChange struct {
	// was is the stored rule, or the zero Rule for a new one.
	was retention.Rule
	// now is the rule after the change, or the zero Rule for a deleted one.
	now retention.Rule
}

// writeRules writes each of lines, the lines of retention rules, that applies. It
// returns a validation error for each rule in the files that names a label that is
// gone, also for one that no line writes.
func (w *unitApply) writeRules(rules []*match, lines []*unitLine) error {
	var wrong []error
	for _, c := range rules {
		if c.target == nil || !c.target.same(c.core) {
			continue
		}
		if _, err := w.openRule(c.target.fileRecord); err != nil {
			wrong = append(wrong, c.target.at(err))
		}
	}
	for _, l := range lines {
		if !l.applies() {
			continue
		}
		err := w.writeRule(l)
		if err != nil {
			err = cmp.Or(l.target, l.base).at(err)
		}
		if err != nil && !errors.Is(err, validate.ErrValidation) {
			return err
		}
		wrong = append(wrong, err)
	}
	return errors.Join(wrong...)
}

// writeRule writes the retention rule of l. When the Core does not hold the target of a
// new rule, since a person left it out, l keeps what the Core has.
func (w *unitApply) writeRule(l *unitLine) error {
	var change ruleChange
	if l.core != nil {
		key, err := resource.ParseUUIDKey(l.core.id)
		if err != nil {
			return err
		}
		if err = w.cfg.Retention.NewRetrieve().
			Where(retention.MatchKeys(key)).
			Entry(&change.was).
			Exec(w.ctx, w.tx); err != nil {
			return err
		}
	}
	if l.target != nil {
		var err error
		if change.now, err = w.openRule(l.target.fileRecord); err != nil {
			return err
		}
		change.now.Key, change.now.Target = change.was.Key, change.was.Target
	}
	if l.Change == impact.UnitChangeCreate {
		target, ok, err := w.targetOf(l)
		if err != nil {
			return err
		}
		if !ok {
			if w.picks[l.Path].Choice != nil {
				return errors.Wrap(
					validate.ErrValidation, "needs its channel or folder too",
				)
			}
			l.Choice = new(impact.UnitChoiceKeep)
			return nil
		}
		change.now.Target = target
	}
	l.rule = &change
	of := change.now
	if l.target == nil {
		of = change.was
	}
	if w.strict && !w.mayWrite(of) {
		var subject resource.ID
		if w.request.User != nil {
			subject = user.ResourceID(*w.request.User)
		}
		return access.Denied(subject, access.ActionDelete, retention.SamplesOf(of))
	}
	return w.putRule(l)
}

// putRule writes the change of l to the stored rule.
func (w *unitApply) putRule(l *unitLine) error {
	write := w.cfg.Retention.NewWriter(w.tx)
	if l.Change == impact.UnitChangeCreate {
		err := write.Create(w.ctx, &l.rule.now)
		l.id = retention.ResourceID(l.rule.now.Key)
		return err
	}
	if l.Change == impact.UnitChangeDelete {
		return write.Delete(w.ctx, l.rule.was.Key)
	}
	l.id = *l.Record
	keep := retention.NewRemoveAction(retention.RemovePayload{Key: "keep"})
	if l.rule.now.Keep != nil {
		keep = retention.NewSetAction(retention.SetPayload{
			Path: []string{"keep"}, Value: *l.rule.now.Keep,
		})
	}
	return write.Apply(w.ctx, l.rule.now.Key, keep, retention.NewSetAction(
		retention.SetPayload{
			Path: []string{"keep_longer"}, Value: l.rule.now.KeepLonger,
		},
	))
}

// targetOf returns the target of the rule of l, or nil for the whole Core. ok is false
// when the Core does not hold it.
func (w *unitApply) targetOf(l *unitLine) (target *resource.ID, ok bool, err error) {
	if l.of == nil {
		if len(l.target.folders) == 0 {
			return nil, true, nil
		}
		id, ok, err := w.channelFolder(l.target.folders)
		if err != nil {
			return nil, false, err
		}
		return &id, ok, nil
	}
	if l.of.target.typ == resource.TypeProject {
		return &w.owner, true, nil
	}
	if l.of.core != nil {
		return &l.of.core.id, true, nil
	}
	made, ok := lo.Find(w.lines, func(other *unitLine) bool {
		return other.match == l.of && other.applies()
	})
	if !ok {
		return nil, false, nil
	}
	return &made.id, true, nil
}

// keepTest finds the recorded data that the Core keeps for less time after the writes
// of an apply than before.
type keepTest struct {
	// channels are the channels that the apply can move under another rule, or whose
	// rule it can change.
	channels []channel.Key
	before   []runtime.Applied
	// core are the records of the Core, each in its new folder.
	core  []*unitRecord
	moves []folderMove
}

// startKeepTest reads the rule of each channel before the writes. It returns nil when
// no line can change one.
func (w *unitApply) startKeepTest(
	rules []*match,
	core unitRecords,
	moves []folderMove,
) (*keepTest, error) {
	stored, err := w.stored.recs.hasRule()
	if err != nil {
		return nil, err
	}
	if !stored && !lo.SomeBy(rules, func(c *match) bool { return c.target != nil }) {
		return nil, nil
	}
	if len(moves) == 0 && !lo.SomeBy(w.lines, func(l *unitLine) bool {
		return l.applies() && (l.Type == resource.TypeRetentionRule ||
			l.Type == resource.TypeChannel && l.Change == impact.UnitChangeRename)
	}) {
		return nil, nil
	}
	t := &keepTest{core: core.records, moves: moves}
	q := w.cfg.Channel.NewRetrieve().Where(channel.MatchVirtual(false))
	if w.opts.project != nil {
		q = q.Where(channel.MatchProjects(*w.opts.project))
	} else if !lo.SomeBy(w.lines, func(l *unitLine) bool {
		return l.applies() && l.Path == ruleFilename
	}) {
		// Only the rule of the whole Core can also apply to the channels of a project.
		q = q.Where(channel.MatchHasProject(false))
	}
	var channels []channel.Channel
	if err = q.Entries(&channels).Exec(w.ctx, w.tx); err != nil {
		return nil, err
	}
	if len(channels) == 0 {
		return nil, nil
	}
	t.channels = channel.KeysFromChannels(channels)
	t.before, err = w.services.RetentionRuntime.Applied(w.ctx, w.tx, t.channels...)
	if err != nil {
		return nil, err
	}
	return t, nil
}

// checkKeeps counts on each line that applies the channels with recorded data that the
// Core keeps for less time through it, and takes its default choice, so a person picks
// it. An apply returns a validation error for each such line with no pick. It tests
// what the lines do together, so a line can need a pick only because a person kept
// another one.
func (w *unitApply) checkKeeps(t *keepTest) error {
	if t == nil {
		return nil
	}
	// A delete can take a channel.
	var channels []channel.Channel
	if err := w.cfg.Channel.NewRetrieve().
		Where(channel.MatchKeys(t.channels...)).
		SkipMissingKeys().
		Entries(&channels).
		Exec(w.ctx, w.tx); err != nil {
		return err
	}
	after, err := w.services.RetentionRuntime.Applied(
		w.ctx, w.tx, channel.KeysFromChannels(channels)...,
	)
	if err != nil {
		return err
	}
	causes := w.newKeepCauses(t)
	for _, loss := range runtime.Losses(t.before, after) {
		recorded, err := w.recorded(channel.ResourceID(loss.Channel))
		if err != nil {
			return err
		}
		if !recorded {
			continue
		}
		lines := causes.of(loss)
		if len(lines) == 0 {
			return errors.Newf(
				"no line of the plan says why the Core keeps the data of channel %s "+
					"for less time",
				loss.Channel,
			)
		}
		for _, l := range lines {
			l.Shortened++
			l.Choice = w.picks[l.Path].Choice
		}
	}
	if !w.strict {
		return nil
	}
	var wrong []error
	for _, l := range w.lines {
		if l.Shortened > 0 && l.Choice == nil {
			wrong = append(wrong, noChoiceError(l))
		}
	}
	return errors.Join(wrong...)
}

// keepCauses finds the lines through which the Core keeps the data of a channel for
// less time.
type keepCauses struct {
	// deleted, created, and shortened hold the line of each rule that the apply
	// deletes, creates, or changes to keep some data for less time.
	deleted, created, shortened map[retention.Key]*unitLine
	// moved holds the line of each channel that got another folder, by its key.
	moved map[string]*unitLine
	// folders holds the line of each folder, by its path on disk.
	folders map[string]*unitLine
	// core holds each channel of the unit in the Core, by its key.
	core  map[string]*unitRecord
	moves []folderMove
}

func (w *unitApply) newKeepCauses(t *keepTest) keepCauses {
	c := keepCauses{
		deleted:   make(map[retention.Key]*unitLine),
		created:   make(map[retention.Key]*unitLine),
		shortened: make(map[retention.Key]*unitLine),
		moved:     make(map[string]*unitLine),
		folders:   make(map[string]*unitLine),
		core:      make(map[string]*unitRecord),
		moves:     t.moves,
	}
	for _, r := range t.core {
		if r.typ == resource.TypeChannel {
			c.core[r.id.Key] = r
		}
	}
	for _, l := range w.lines {
		switch {
		case l.match == nil:
			c.folders[l.Path] = l
		case !l.applies():
		case l.rule != nil && l.Change == impact.UnitChangeDelete:
			c.deleted[l.rule.was.Key] = l
		case l.rule != nil && l.Change == impact.UnitChangeCreate:
			c.created[l.rule.now.Key] = l
		case l.rule != nil && retention.Shortens(l.rule.was, l.rule.now):
			c.shortened[l.rule.now.Key] = l
		case l.Type == resource.TypeChannel && l.Change == impact.UnitChangeRename &&
			!slices.Equal(l.target.folders, l.core.folders):
			c.moved[l.Record.Key] = l
		}
	}
	return c
}

// of returns the lines that cause loss: those of the two rules, and for a channel that
// went under another rule with no delete or create of one, also its own line and those
// of the folders above it.
func (c keepCauses) of(loss runtime.Loss) []*unitLine {
	lines := lo.Compact([]*unitLine{
		c.deleted[loss.Before.Key], c.created[loss.After.Key],
	})
	moved := len(lines) == 0 && loss.Before.Key != loss.After.Key
	if l := c.shortened[loss.After.Key]; l != nil {
		lines = append(lines, l)
	}
	if !moved {
		return lines
	}
	key := channel.ResourceID(loss.Channel).Key
	if l := c.moved[key]; l != nil {
		lines = append(lines, l)
	}
	rec := c.core[key]
	if rec == nil {
		return lines
	}
	for _, m := range c.moves {
		if m.scope != resource.TypeChannel || len(rec.folders) < len(m.to) ||
			!slices.Equal(rec.folders[:len(m.to)], m.to) ||
			slices.Equal(m.from[:len(m.from)-1], m.to[:len(m.to)-1]) {
			continue
		}
		for _, dir := range slices.Sorted(maps.Keys(m.dirs)) {
			lines = append(lines, c.folders[dir])
		}
	}
	return lo.Compact(lines)
}

// createRules makes the retention rule of the new project, and those of its folders and
// channels.
func (w *copyWriter) createRules(files ProjectFiles) error {
	if files.coreRule != nil {
		w.leaveOut(*files.coreRule, "It is the rule of the whole Core.")
	}
	if files.rule != nil {
		if err := w.createRule(*files.rule, w.owner); err != nil {
			return err
		}
	}
	for _, rule := range files.folderRules {
		id, ok, err := w.channelFolder(rule.folders)
		if err != nil {
			return err
		}
		if !ok {
			return errors.Newf("%s: the copy made no such folder", rule.file)
		}
		if err = w.createRule(rule, id); err != nil {
			return err
		}
	}
	for _, rec := range files.records {
		if rec.rule == nil {
			continue
		}
		id, err := w.recs.find(resource.TypeChannel, rec.path())
		if err != nil {
			return rec.at(err)
		}
		if err = w.createRule(*rec.rule, id); err != nil {
			return err
		}
	}
	return nil
}

// createRule makes the retention rule of rec for target, or leaves it out.
func (w *copyWriter) createRule(rec fileRecord, target resource.ID) error {
	rule, err := w.openRule(rec)
	if errors.Is(err, validate.ErrValidation) {
		w.leaveOut(rec, "It names a label that this Core does not have.")
		return nil
	}
	if err != nil {
		return rec.at(err)
	}
	rule.Target = &target
	if !w.mayWrite(rule) {
		w.leaveOut(rec, "You cannot delete the samples of its channels.")
		return nil
	}
	return errors.Wrap(w.cfg.Retention.NewWriter(w.tx).Create(w.ctx, &rule), rec.file)
}

func (w *copyWriter) leaveOut(rule fileRecord, reason string) {
	out := LeftOut{File: rule.file, Reason: reason}
	if rule.in != nil {
		out.Path = append(slices.Clip(rule.entry), rule.in.Field)
	}
	w.out.LeftOut = append(w.out.LeftOut, out)
}

// openRuled adds to top, the folder of the channels, each folder of channels that has a
// retention rule.
func (t *Tree) openRuled(top *treeFolder) error {
	if err := t.recs.listRules(); err != nil {
		return err
	}
	for of := range t.recs.rules {
		if of.Type != resource.TypeGroup {
			continue
		}
		placed, err := t.recs.folder(of)
		if err != nil {
			return err
		}
		folder, err := t.recs.locate(placed)
		if err != nil {
			return err
		}
		if folder.project == t.recs.project {
			top.open(append(folder.folders, folder.Resource))
		}
	}
	return nil
}
