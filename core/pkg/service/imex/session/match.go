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
	"maps"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/samber/lo"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/validate"
)

// unitRecord is a record of one of the trees that a plan compares: the files that the
// unit applied last, the files to apply, or the records of the Core.
type unitRecord struct {
	fileRecord
	// rule is the retention rule of the record, or nil. Its folders are nil, since it
	// goes where its record goes.
	rule *unitRecord
	// id is the stored record, for a record of the Core, and partID the stored part of
	// one that has a part.
	id, partID resource.ID
	// filePath is the path of the file of the record from the folder of its unit.
	filePath string
	// path is filePath, for a retention rule in the file of its target also ":" and the
	// field of the rule, and for a record in a list also "#" and the name of the
	// record.
	path string
	// content is what the record holds, without its name and folder.
	content fileContent
	// origin is the dotted path of the record in its own tree. A plan moves the record
	// to the folder that its folder became.
	origin string
}

// newUnitRecord returns rec, a record of unit. The text of a record with a part holds
// the part too, but not the retention rule of the record.
func newUnitRecord(unit unitFiles, rec fileRecord) (*unitRecord, error) {
	r := &unitRecord{fileRecord: rec, origin: rec.path()}
	if rec.part != nil {
		var err error
		if r.text, err = rec.part.in.JoinText(rec.text, rec.part.text); err != nil {
			return nil, rec.at(err)
		}
	}
	r.filePath = strings.TrimPrefix(strings.TrimPrefix(rec.file, unit.folder), "/")
	r.path = r.filePath
	if rec.entry != nil {
		r.path += "#" + rec.env.Name
	}
	var err error
	if r.content, err = contentOf(rec.typ, r.text, r.beside); err != nil {
		return nil, rec.at(err)
	}
	if rec.rule != nil {
		rule := *rec.rule
		rule.folders = nil
		if r.rule, err = newUnitRecord(unit, rule); err != nil {
			return nil, err
		}
		r.rule.path = r.rulePath()
	}
	return r, nil
}

// fileContent is what two files of one record are compared by.
type fileContent struct {
	// fields is the canonical form of the file without its name and its units.
	fields string
	// beside is the text beside the file.
	beside string
	// units holds the unit of each channel that the file names one for.
	units map[string]string
}

// contentOf returns the content of a record of type t whose file holds text, with the
// text beside the file.
func contentOf(t resource.Type, text string, beside *string) (fileContent, error) {
	var fields map[string]jsontext.Value
	if err := json.Unmarshal([]byte(text), &fields); err != nil {
		return fileContent{}, err
	}
	delete(fields, "name")
	units, err := takeUnits(t, fields)
	if err != nil {
		return fileContent{}, err
	}
	canonical, err := canonicalOf(fields)
	if err != nil {
		return fileContent{}, err
	}
	c := fileContent{fields: canonical, units: units}
	if beside != nil {
		// The files of a copy can have the line breaks of Windows.
		c.beside = strings.ReplaceAll(*beside, "\r\n", "\n")
	}
	return c, nil
}

func canonicalOf(v any) (string, error) {
	encoded, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	value := jsontext.Value(encoded)
	err = value.Canonicalize(jsontext.CanonicalizeRawInts(false))
	return string(value), err
}

const (
	// unitsField holds the units of the channels of an Arc or a calculation.
	unitsField = "units"
	// calculationField is the field of a channel that holds its calculation.
	calculationField = string(resource.TypeCalculation)
)

// takeUnits removes the units from fields, the file of a record of type t, and returns
// the text of each one by its channel. It leaves a field that it cannot read for the
// decode of the file, which names the path of the error.
func takeUnits(
	t resource.Type,
	fields map[string]jsontext.Value,
) (map[string]string, error) {
	if t == resource.TypeChannel {
		var calc map[string]jsontext.Value
		if !decodes(fields[calculationField], &calc) {
			return nil, nil
		}
		units, err := takeUnits(resource.TypeCalculation, calc)
		if err != nil || units == nil {
			return nil, err
		}
		fields[calculationField], err = json.Marshal(calc)
		return units, err
	}
	var list []struct {
		Channel jsontext.Value `json:"channel"`
		Unit    string         `json:"unit"`
	}
	if (t != resource.TypeArc && t != resource.TypeCalculation) ||
		!decodes(fields[unitsField], &list) {
		return nil, nil
	}
	delete(fields, unitsField)
	units := make(map[string]string, len(list))
	for _, u := range list {
		channel, err := canonicalOf(u.Channel)
		if err != nil {
			return nil, err
		}
		units[channel] = u.Unit
	}
	return units, nil
}

// decodes reads value into v, and reports whether it could.
func decodes(
	value jsontext.Value,
	v any,
) bool {
	return json.Unmarshal(value, v) == nil
}

// same reports whether r and other hold the same record at the same place. An item of
// a list with no key is the same as one with a key that the Core made. Either record
// can be nil.
func (r *unitRecord) same(other *unitRecord) bool {
	return r != nil && other != nil && r.env.Name == other.env.Name &&
		slices.Equal(r.folders, other.folders) && r.content.same(other.content)
}

// equal reports whether r and other are the same and have the same retention rule.
func (r *unitRecord) equal(other *unitRecord) bool {
	return r.same(other) &&
		(r.rule == nil && other.rule == nil || r.rule.same(other.rule))
}

// same reports whether c and other hold the same. A channel that only one of them names
// a unit for does not differ: an apply keeps the unit that it has.
func (c fileContent) same(other fileContent) bool {
	for channel, unit := range c.units {
		if text, ok := other.units[channel]; ok && text != unit {
			return false
		}
	}
	return c.beside == other.beside &&
		sameValue(jsontext.Value(c.fields), jsontext.Value(other.fields))
}

// trait returns a text that is equal for contents that are equal apart from their
// units.
func (c fileContent) trait() string { return c.fields + "\n" + c.beside }

// sameValue reports whether the canonical JSON values a and b are equal, except that
// an item of a list can lack the key that the other one has.
func sameValue(a, b jsontext.Value) bool {
	if string(a) == string(b) {
		return true
	}
	if a.Kind() == '{' && b.Kind() == '{' {
		var x, y map[string]jsontext.Value
		return json.Unmarshal(a, &x) == nil && json.Unmarshal(b, &y) == nil &&
			maps.EqualFunc(x, y, sameValue)
	}
	if a.Kind() != '[' || b.Kind() != '[' {
		return false
	}
	var x, y []jsontext.Value
	return json.Unmarshal(a, &x) == nil && json.Unmarshal(b, &y) == nil &&
		slices.EqualFunc(x, y, sameItem)
}

// sameItem reports whether the items a and b of two lists are equal, as sameValue does.
func sameItem(a, b jsontext.Value) bool {
	if a.Kind() != '{' || b.Kind() != '{' {
		return sameValue(a, b)
	}
	var x, y map[string]jsontext.Value
	if json.Unmarshal(a, &x) != nil || json.Unmarshal(b, &y) != nil {
		return false
	}
	if (x["key"] == nil) != (y["key"] == nil) {
		delete(x, "key")
		delete(y, "key")
	}
	return maps.EqualFunc(x, y, sameValue)
}

// folderScope returns the type that tells apart the folders of records of type t, or
// the zero type when no folder holds one. All views share their folders, a calculation
// is in the folder of its channel, and only a folder of channels has a retention rule.
func folderScope(t resource.Type) resource.Type {
	if t == resource.TypeArc {
		return t
	}
	if t == resource.TypeCalculation || t == resource.TypeRetentionRule {
		t = resource.TypeChannel
	}
	return group.ScopeOf(t)
}

// quoted returns text that is equal only for equal names.
func quoted(names []string) string {
	return strings.Join(lo.Map(names, func(n string, _ int) string {
		return strconv.Quote(n)
	}), "/")
}

// unitFolder is a folder of one of the trees that a plan compares.
type unitFolder struct {
	scope resource.Type
	names []string
	// dirs are the paths of the folder on disk, one for each type of record in it.
	dirs set.Set[string]
	// holds is the place of each record below the folder.
	holds set.Set[string]
}

// foldersOf returns each folder that holds a record of recs, by its scope and names. It
// leaves out the folders of devices: each one is below a rack, which is not in the
// unit, and can hold the devices of other projects too.
func foldersOf(recs []*unitRecord) map[string]*unitFolder {
	folders := make(map[string]*unitFolder)
	for _, r := range recs {
		if resource.IsDevice(r.typ) {
			continue
		}
		dir := path.Dir(r.filePath)
		for n := len(r.folders); n > 0; n, dir = n-1, path.Dir(dir) {
			scope := folderScope(r.typ)
			key := folderKey(scope, r.folders[:n])
			f, ok := folders[key]
			if !ok {
				f = &unitFolder{
					scope: scope,
					names: r.folders[:n],
					dirs:  make(set.Set[string]),
					holds: make(set.Set[string]),
				}
				folders[key] = f
			}
			f.dirs.Add(dir)
			below := r.fileRecord
			below.folders = r.folders[n:]
			f.holds.Add(below.place())
		}
	}
	return folders
}

// folderMove is a folder that got another name or another place.
type folderMove struct {
	scope    resource.Type
	from, to []string
	// dirs maps each path of the folder on disk now to the one that it had.
	dirs map[string]string
}

func newFolderMove(from, to *unitFolder) folderMove {
	m := folderMove{
		scope: from.scope,
		from:  from.names,
		to:    to.names,
		dirs:  make(map[string]string, len(to.dirs)),
	}
	was := slices.Sorted(maps.Keys(from.dirs))
	for dir := range to.dirs {
		top, _, _ := strings.Cut(dir, "/")
		m.dirs[dir] = was[max(0, slices.IndexFunc(was, func(d string) bool {
			return strings.HasPrefix(d, top+"/")
		}))]
	}
	return m
}

// follow puts each of recs that is below the folder of m in its new place.
func (m folderMove) follow(recs []*unitRecord) {
	for _, r := range recs {
		if folderScope(r.typ) == m.scope && len(r.folders) >= len(m.from) &&
			slices.Equal(r.folders[:len(m.from)], m.from) {
			r.folders = slices.Concat(m.to, r.folders[len(m.from):])
		}
	}
}

// moveFolders returns the folders of core that target holds under another name, from
// the top down, and puts the records of base and core below each one, and the retention
// rules of its folders, in its new place. A folder moved when one folder of base is
// gone and one new folder has the same path on disk, or holds the same records. A
// folder did not move when core holds both.
func moveFolders(base, target, core unitRecords) []folderMove {
	var moves []folderMove
	is := foldersOf(target.records)
	for depth := 1; ; depth++ {
		was := foldersOf(base.records)
		if !lo.SomeBy(lo.Values(was), func(f *unitFolder) bool {
			return len(f.names) >= depth
		}) {
			return moves
		}
		gone, fresh := without(was, is), without(is, was)
		for _, f := range gone {
			if len(f.names) != depth {
				continue
			}
			to := onlyFit(f, gone, fresh)
			if to == nil {
				continue
			}
			stored := foldersOf(core.records)
			_, old := stored[folderKey(f.scope, f.names)]
			_, moved := stored[folderKey(f.scope, to.names)]
			if old && moved {
				continue
			}
			m := newFolderMove(f, to)
			m.follow(base.records)
			m.follow(base.rules)
			if old {
				m.follow(core.records)
				m.follow(core.rules)
				moves = append(moves, m)
			}
		}
	}
}

// without returns the folders of a that b does not have, sorted.
func without(a, b map[string]*unitFolder) []*unitFolder {
	var out []*unitFolder
	for _, key := range slices.Sorted(maps.Keys(a)) {
		if _, ok := b[key]; !ok {
			out = append(out, a[key])
		}
	}
	return out
}

// onlyFit returns the one folder of fresh that f, a folder of gone, became, or nil when
// none or more than one fits. No other folder of gone may fit it.
func onlyFit(f *unitFolder, gone, fresh []*unitFolder) *unitFolder {
	for _, fits := range []func(a, b *unitFolder) bool{
		func(a, b *unitFolder) bool {
			return lo.Some(a.dirs.Slice(), b.dirs.Slice())
		},
		func(a, b *unitFolder) bool { return a.holds.Equal(b.holds) },
	} {
		to := lo.Filter(fresh, func(b *unitFolder, _ int) bool {
			return b.scope == f.scope && fits(f, b)
		})
		if len(to) == 0 {
			continue
		}
		if len(to) == 1 && lo.CountBy(gone, func(a *unitFolder) bool {
			return a.scope == f.scope && fits(a, to[0])
		}) == 1 {
			return to[0]
		}
		return nil
	}
	return nil
}

// match is one record of the three trees of a unit.
type match struct {
	// base is the record in the files that the unit applied last, target the one in the
	// files to apply, and core the one in the Core. Nil means that the tree has none.
	base, target, core *unitRecord
	// fits are the records that target is most likely a rename of: a record of base
	// with no file now, or a record of the Core with no file.
	fits []*unitRecord
	// device reports whether a pick made core the record of target, the file of a found
	// device.
	device bool
	// devices are the records that target, the file of a found device with no record,
	// can be.
	devices []*unitRecord
	// of is the match of the channel or the project whose retention rule the match is,
	// or nil.
	of *match
}

// matcher pairs the records of three trees of one unit.
type matcher struct {
	registry *imex.Service
	matches  []*match
	// lone holds each record of base whose file is gone, by its place.
	lone map[string]*unitRecord
	// unfiled holds each record of the Core that no file holds, by its place.
	unfiled map[string]*unitRecord
}

func byPlace(recs []*unitRecord) map[string]*unitRecord {
	return lo.SliceToMap(recs, func(r *unitRecord) (string, *unitRecord) {
		return r.place(), r
	})
}

// newMatcher pairs the records of base, target, and core, whose folders have the same
// names. Two records at one place are a pair, and so are a record of base with no file
// and the one new record that it became.
func newMatcher(
	registry *imex.Service,
	base, target, core []*unitRecord,
) (*matcher, error) {
	m := &matcher{registry: registry, lone: byPlace(base), unfiled: byPlace(core)}
	for _, t := range target {
		at := t.place()
		m.matches = append(
			m.matches, &match{target: t, base: m.lone[at], core: m.unfiled[at]},
		)
		delete(m.lone, at)
		delete(m.unfiled, at)
	}
	moved := make(map[string]string)
	for _, b := range base {
		if to := b.fileRecord.path(); b.typ == resource.TypeChannel && to != b.origin {
			moved[b.origin] = to
		}
	}
	return m, m.pairRenames(moved)
}

// renameKey is equal for two records when one can be the other under a new name: the
// same file, or the same contents in one file with a list.
type renameKey struct {
	typ           resource.Type
	file, content string
}

// renameKeyOf returns the key of r once its calculation names each channel by its new
// path. moved maps the old path of each moved channel to the new one.
func (m *matcher) renameKeyOf(
	r *unitRecord,
	moved map[string]string,
) (renameKey, error) {
	key := renameKey{typ: r.typ, file: r.filePath}
	if r.entry == nil {
		return key, nil
	}
	key.content = r.content.fields
	if r.part == nil {
		return key, nil
	}
	calc, err := m.follow(r.part.env, moved)
	if err != nil {
		return renameKey{}, err
	}
	var fields map[string]jsontext.Value
	if err = json.Unmarshal([]byte(r.content.fields), &fields); err != nil {
		return renameKey{}, err
	}
	fields[r.part.in.Field] = calc
	encoded, err := json.Marshal(fields)
	if err != nil {
		return renameKey{}, err
	}
	named, err := contentOf(r.typ, string(encoded), nil)
	key.content = named.fields
	return key, err
}

// follow returns the file of calc, a calculation, without its name, and with each
// channel by its new path in moved. The expression has each path in quotes, since the
// new path can need them when the old one did not.
func (m *matcher) follow(
	calc imex.Envelope,
	moved map[string]string,
) (jsontext.Value, error) {
	format, err := m.registry.Format(calc)
	if err != nil {
		return nil, err
	}
	if calc, err = calc.MapLinks(format.Links, func(
		l imex.Link,
		_ []string,
		name imex.Name,
	) (imex.Name, bool, error) {
		if l.Type == resource.TypeChannel {
			name.Text = cmp.Or(moved[name.Text], name.Text)
		}
		return name, true, nil
	}); err != nil {
		return nil, err
	}
	expression, _ := calc.Field(expressionField)
	refs := text.References(expression, parser.Config{})
	if calc, err = calc.WithField(expressionField, text.Rewrite(
		expression,
		lo.FilterMap(refs, func(r text.Reference, _ int) (text.Edit, bool) {
			at := r.Name.String()
			return r.Replace(parser.QuotePath(cmp.Or(moved[at], at)))
		}),
	)); err != nil {
		return nil, err
	}
	if calc, err = calc.WithoutFields("name"); err != nil {
		return nil, err
	}
	return calc.Decode[jsontext.Value]()
}

// pairRenames pairs each record whose file is gone with the one new record that it
// became. The Core can have no record at the new place. A calculation can get a new
// name together with a channel that it reads, so each round of pairs can give more.
// moved holds the channels of each moved folder, and pairRenames adds each renamed one.
func (m *matcher) pairRenames(moved map[string]string) error {
	if len(m.lone) == 0 {
		return nil
	}
	fresh := make(map[renameKey][]*match)
	for _, c := range m.matches {
		if c.base == nil && c.core == nil {
			key, err := m.renameKeyOf(c.target, nil)
			if err != nil {
				return c.target.at(err)
			}
			fresh[key] = append(fresh[key], c)
		}
	}
	for paired := true; paired; {
		paired = false
		gone := make(map[renameKey][]*unitRecord)
		for _, b := range m.lone {
			key, err := m.renameKeyOf(b, moved)
			if err != nil {
				return b.at(err)
			}
			gone[key] = append(gone[key], b)
		}
		for key, from := range gone {
			to := fresh[key]
			if len(from) != 1 || len(to) != 1 {
				continue
			}
			m.pairBase(to[0], from[0])
			delete(fresh, key)
			if key.typ == resource.TypeChannel {
				moved[from[0].origin] = to[0].target.origin
				paired = true
			}
		}
	}
	return nil
}

// pairBase makes b, a record whose file is gone, the base of c. The record of the Core
// at the place of b becomes the record of c.
func (m *matcher) pairBase(c *match, b *unitRecord) {
	at := b.place()
	delete(m.lone, at)
	c.base = b
	if stored, ok := m.unfiled[at]; ok {
		c.core = stored
		delete(m.unfiled, at)
	}
}

// pick pairs the file at path with the record at the path from. It returns a validation
// error when no file is at path, the file has a record, or no record that a file can
// take is at from.
func (m *matcher) pick(path, from string) error {
	c, ok := lo.Find(m.matches, func(c *match) bool { return c.target.path == path })
	if !ok {
		return errors.Wrapf(validate.ErrValidation, "no file is at %q", path)
	}
	if c.core != nil {
		return errors.Wrapf(
			validate.ErrValidation, "%s has a record, so it is no rename", path,
		)
	}
	for _, b := range m.lone {
		if b.typ == c.target.typ && b.path == from {
			m.pairBase(c, b)
			return nil
		}
	}
	for at, r := range m.unfiled {
		if r.typ == c.target.typ && r.path == from {
			c.core = r
			delete(m.unfiled, at)
			return nil
		}
	}
	return errors.Wrapf(
		validate.ErrValidation,
		"%s cannot be a rename of %q: no %s with no file is there",
		path,
		from,
		c.target.typ,
	)
}

// pairStored makes r, a record of the Core that no file holds, the record of c. The
// record of base at the place of r becomes the base of c.
func (m *matcher) pairStored(c *match, r *unitRecord) {
	at := r.place()
	if m.unfiled[at] == r {
		if b, ok := m.lone[at]; ok {
			m.pairBase(c, b)
		}
		delete(m.unfiled, at)
	}
	c.core = r
}

// maxFits is the number of records that a trait can name as fits. A trait that more
// records share says nothing about any of them.
const maxFits = 10

// findFits sets the fits of each match with no record of the Core: the records with
// its name in another folder, or with the contents that it has or had.
func (m *matcher) findFits() {
	type trait struct {
		typ  resource.Type
		text string
	}
	named, holding := make(map[trait][]*unitRecord), make(map[trait][]*unitRecord)
	add := func(recs map[string]*unitRecord) {
		for _, at := range slices.Sorted(maps.Keys(recs)) {
			r := recs[at]
			name, held := trait{r.typ, r.env.Name}, trait{r.typ, r.content.trait()}
			named[name] = append(named[name], r)
			holding[held] = append(holding[held], r)
		}
	}
	add(m.lone)
	add(lo.OmitBy(m.unfiled, func(at string, _ *unitRecord) bool {
		return m.lone[at] != nil
	}))
	common := func(_ trait, recs []*unitRecord) bool { return len(recs) > maxFits }
	maps.DeleteFunc(named, common)
	maps.DeleteFunc(holding, common)
	for _, c := range m.matches {
		if c.core != nil {
			continue
		}
		t := c.target
		c.fits = slices.Concat(
			named[trait{t.typ, t.env.Name}], holding[trait{t.typ, t.content.trait()}],
		)
		if c.base != nil {
			c.fits = append(c.fits, holding[trait{t.typ, c.base.content.trait()}]...)
		}
		c.fits = lo.Uniq(c.fits)
	}
}

// deleted returns a match for each record of base whose file is gone and that the Core
// has, by place.
func (m *matcher) deleted() []*match {
	var out []*match
	for _, at := range slices.Sorted(maps.Keys(m.lone)) {
		if stored := m.unfiled[at]; stored != nil {
			out = append(out, &match{base: m.lone[at], core: stored})
		}
	}
	return out
}
