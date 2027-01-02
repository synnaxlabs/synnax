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
	"context"
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/filename"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/validate"
)

// Compared is a file with records that the Core writes for a unit, that a tree has, or
// both.
type Compared struct {
	// Path is the path of the file in the tree. When the tree does not have the file,
	// it is the path that a new one gets.
	Path string
	// File is the file of the Core, or nil when the Core has none of the records that
	// the tree has there.
	File *TreeFile
	// Exists reports whether the tree has the file.
	Exists bool
	// Equal reports whether the tree has the same records as the Core. The layout and
	// the order of the fields make no difference, and neither does an older version. A
	// file from before trees is never equal, because only its import can lift it.
	Equal bool
	// Edited are the records of File that the tree does not hold as the Core does,
	// retention rules included. A channel stands for its calculation too.
	Edited []resource.ID
	// Deleted are the records that the tree holds and the Core does not, retention
	// rules included, each one as impact.UnitLine.Path names it, such as
	// "channels/channels.json#feed_pt". It can also have a second copy of a record.
	Deleted []string
	// Write holds the texts that make the tree have the records of the Core, by their
	// paths: the file, the text beside it, and the names of the folders above it. The
	// file at Path of another Compared has the last word on its own path.
	Write map[string]string
	// Remove are the paths that must go for the same reason, such as a second file with
	// one of the records.
	Remove []string
}

// Compare compares files, which Export wrote for one unit, with tree, the files of the
// unit in a tree by their paths from its root. folder is the folder of the unit in the
// tree, or "" for the global records. A person can name a file and a folder as they
// like, so a file pairs with the one that has its records. The result is sorted by
// path. It leaves out synnax.json and each file of the tree that an apply cannot read,
// unless the Core writes a file at its path. snap is the one that Export read.
func (a *Applier) Compare(
	ctx context.Context,
	snap gorp.Snapshot,
	files []TreeFile,
	folder string,
	tree map[string]string,
) ([]Compared, error) {
	format, err := a.cfg.ImEx.Format(imex.Envelope{Type: string(resource.TypeArc)})
	if err != nil {
		return nil, err
	}
	c := comparer{
		registry:  a.cfg.ImEx,
		extension: format.Text.Extension,
		folder:    folder,
		texts:     make(map[string]string, len(files)),
		tree:      tree,
		taken:     make(set.Set[string]),
		given:     make(set.Set[string]),
		named:     make(map[string]string),
		current:   make(set.Set[string]),
		dirs:      make(map[string]string),
	}
	records := make([]TreeFile, 0, len(files))
	var owner resource.ID
	for _, f := range files {
		if c.texts[f.Path], err = f.Content(); err != nil {
			return nil, err
		}
		if f.Text != nil || len(f.Records) == 0 {
			continue
		}
		records = append(records, f)
		if f.Records[0].Type == resource.TypeProject {
			c.root, owner = path.Dir(f.Path), f.Records[0]
		}
	}
	c.stored = newRecords(ctx, snap, a.cfg.Resource, nil, owner)
	return c.compare(ctx, records)
}

// comparer compares the files of one unit in the Core with those in a tree.
type comparer struct {
	registry *imex.Service
	// stored finds the records of the Core that the files of the unit name.
	stored *records
	// extension is the one of the text beside the file of an Arc program.
	extension string
	// root is the folder of the unit in the files of the Core, and folder the one in
	// the tree.
	root, folder string
	// texts are the files of the Core, and tree those of the tree, by their paths.
	texts, tree map[string]string
	// ours and theirs are the records of texts and of tree. They leave out each file
	// that isCopy reports.
	ours, theirs side
	// taken are the paths in the tree that belong to a file of the Core, and given
	// those that a commit writes one to.
	taken, given set.Set[string]
	// current are the folders of the Core, by treeFolderKey, and dirs the folder that
	// each directory of the tree holds, by its path folded to lowercase.
	current set.Set[string]
	dirs    map[string]string
	// named are the names in the Core of the folders above the paths of given, by their
	// paths in the tree.
	named map[string]string
}

func (c *comparer) compare(ctx context.Context, files []TreeFile) ([]Compared, error) {
	var (
		out    = make([]Compared, 0, len(files))
		copied = make(set.Set[string])
		rest   []TreeFile
	)
	for _, f := range files {
		if !c.isCopy(f.Path) {
			rest = append(rest, f)
			continue
		}
		at := c.inTree(f.Path)
		copied.Add(f.Path)
		c.taken.Add(at)
		out = append(out, Compared{Path: at, File: &f, Exists: true, Equal: true})
	}
	var err error
	if c.ours, err = readSide(c.registry, c.texts, copied, nil); err != nil {
		return nil, errors.Wrap(err, "the files of the records in the Core")
	}
	lift := newLifter(ctx, c.registry)
	if c.theirs, err = readSide(c.registry, c.tree, c.taken, lift); err != nil {
		return nil, err
	}
	if err = c.theirs.nameDefaults(c.registry, c.stored); err != nil {
		return nil, err
	}
	c.indexFolders()
	held, at := c.placeFiles(rest)
	for i, f := range rest {
		compared, err := c.compareFile(f, at[i], held[i])
		if err != nil {
			return nil, err
		}
		out = append(out, compared)
	}
	for p := range c.theirs.records {
		if c.taken.Contains(p) {
			continue
		}
		gone := Compared{Path: p, Exists: true, Deleted: c.deletedFrom(p)}
		if err = c.remove(&gone, p); err != nil {
			return nil, err
		}
		out = append(out, gone)
	}
	slices.SortFunc(out, func(a, b Compared) int { return cmp.Compare(a.Path, b.Path) })
	return out, nil
}

// indexFolders fills current and dirs.
func (c *comparer) indexFolders() {
	for p := range c.texts {
		for _, key := range c.ours.foldersAbove(p) {
			c.current.Add(key)
		}
	}
	for p := range c.tree {
		for dir, key := range c.theirs.foldersAbove(p) {
			c.dirs[filename.Fold(dir)] = key
		}
	}
}

// placeFiles returns for each of files, which are files of the Core, the records of the
// tree that take the place of one of its records, and the path that it gets there.
func (c *comparer) placeFiles(files []TreeFile) (held [][]*unitRecord, at []string) {
	// Each file that has its records in the tree gets their place before a new file can
	// take it.
	held = make([][]*unitRecord, len(files))
	for i, f := range files {
		held[i] = c.held(f)
		for _, r := range held[i] {
			c.taken.Add(r.file)
		}
	}
	at = make([]string, len(files))
	for i, f := range files {
		at[i] = c.pathOf(f, held[i])
		c.given.Add(at[i])
		if ours, ok := lo.First(c.ours.records[f.Path]); ok {
			dir := path.Dir(at[i])
			for _, name := range slices.Backward(ours.folders) {
				c.named[dir] = name
				dir = path.Dir(dir)
			}
		}
	}
	return held, at
}

// inTree returns the path in the tree of the file of the Core at p, when no person gave
// it or a folder above it another name.
func (c *comparer) inTree(p string) string {
	return path.Join(c.folder, strings.TrimPrefix(p, c.root))
}

// isCopy reports whether the tree has the file of the Core at p with the same text, the
// same text beside it, and the same names of the folders above it.
func (c *comparer) isCopy(p string) bool {
	same := func(p string) bool {
		ours, isOurs := c.texts[p]
		theirs, isTheirs := c.tree[c.inTree(p)]
		return isOurs == isTheirs && ours == theirs
	}
	if _, ok := c.tree[c.inTree(p)]; !ok || !same(p) || !same(c.besideArc(p)) {
		return false
	}
	_, rest := split(p)
	for range strings.Count(rest, "/") {
		p = path.Dir(p)
		if !same(path.Join(p, imex.FolderFilename)) {
			return false
		}
	}
	return true
}

// besideArc returns the path of the text beside the file at p. No file has that path
// when the file is not the one of an Arc program.
func (c *comparer) besideArc(p string) string { return besideOf(p, c.extension) }

// remove adds to out the changes that take the records of the file at p out of the
// tree. The file of a folder that stays keeps the name of the folder.
func (c *comparer) remove(out *Compared, p string) error {
	dir := path.Dir(p)
	name, stays := c.named[dir]
	_, isNew := out.Write[p]
	if !isNew && path.Base(p) == imex.FolderFilename && stays &&
		name != path.Base(dir) {
		return out.nameFolder(p, name, nil)
	}
	for _, old := range []string{p, c.besideArc(p)} {
		_, isOld := c.tree[old]
		if _, ok := out.Write[old]; isOld && !ok {
			out.Remove = append(out.Remove, old)
		}
	}
	return nil
}

// nameFolder adds the file at p to c, which gives its folder name and rule, the
// retention rule of the folder or nil.
func (c *Compared) nameFolder(p, name string, rule *unitRecord) error {
	env, err := imex.Folder(name)
	if err != nil {
		return err
	}
	text, err := encode(env)
	if err != nil {
		return err
	}
	if rule != nil {
		if text, err = rulePart.JoinText(text, rule.text); err != nil {
			return err
		}
		if text, err = indent(text); err != nil {
			return err
		}
	}
	if c.Write == nil {
		c.Write = make(map[string]string)
	}
	c.Write[p] = text + "\n"
	return nil
}

// held returns the records of the tree that take the place of a record of f, sorted by
// their file.
func (c *comparer) held(f TreeFile) []*unitRecord {
	var held []*unitRecord
	for _, r := range c.ours.records[f.Path] {
		held = append(held, c.theirs.places[r.place()]...)
	}
	slices.SortStableFunc(held, func(a, b *unitRecord) int {
		return cmp.Compare(a.file, b.file)
	})
	return held
}

// compareFile returns how the tree has f, a file of the Core whose path there is at.
// held are the records of the tree that take the place of a record of f.
func (c *comparer) compareFile(
	f TreeFile,
	at string,
	held []*unitRecord,
) (Compared, error) {
	ours := c.ours.records[f.Path]
	out := Compared{Path: at, File: &f}
	_, out.Exists = c.tree[out.Path]
	// from are the files of the tree that change with f, and all is how many records
	// they have.
	from, all := make(set.Set[string]), 0
	for _, r := range held {
		if !from.Contains(r.file) {
			from.Add(r.file)
			all += len(c.theirs.records[r.file])
		}
	}
	// With equal numbers, the tree has each record one time, and no other record.
	out.Equal = len(held) == len(ours) && all == len(ours) &&
		!slices.ContainsFunc(ours, func(r *unitRecord) bool {
			return !slices.ContainsFunc(held, r.equal)
		})
	if out.Equal {
		return out, nil
	}
	out.Edited = c.editedOf(f)
	out.Write = map[string]string{out.Path: c.texts[f.Path]}
	if text, ok := c.texts[c.besideArc(f.Path)]; ok {
		out.Write[c.besideArc(out.Path)] = text
	}
	if err := c.nameFolders(&out, ours); err != nil {
		return Compared{}, err
	}
	if out.Exists {
		from.Add(out.Path)
	}
	for p := range from {
		out.Deleted = append(out.Deleted, c.deletedFrom(p)...)
		if p != out.Path && c.given.Contains(p) {
			continue
		}
		if err := c.remove(&out, p); err != nil {
			return Compared{}, err
		}
	}
	slices.Sort(out.Deleted)
	slices.Sort(out.Remove)
	return out, nil
}

// editedOf returns the records of f, a file of the Core, that the tree does not hold as
// the Core does, retention rules included.
func (c *comparer) editedOf(f TreeFile) []resource.ID {
	ours := c.ours.records[f.Path]
	setIDs(unitRecords{records: ours}, map[string][]resource.ID{f.Path: f.Records})
	var edited []resource.ID
	for _, r := range ours {
		theirs := c.theirs.places[r.place()]
		if !slices.ContainsFunc(theirs, r.same) {
			edited = append(edited, r.id)
		}
		if r.rule != nil && !slices.ContainsFunc(theirs, func(t *unitRecord) bool {
			return r.rule.same(t.rule)
		}) {
			edited = append(edited, r.rule.id)
		}
	}
	return edited
}

// deletedFrom returns the paths from the folder of the unit of the records that the
// file of the tree at p has and that no file of the Core in ours has, retention rules
// included.
func (c *comparer) deletedFrom(p string) []string {
	var paths []string
	for _, r := range c.theirs.records[p] {
		ours := c.ours.places[r.place()]
		if len(ours) == 0 {
			paths = append(paths, r.path)
		}
		if r.rule != nil && !slices.ContainsFunc(ours, func(o *unitRecord) bool {
			return o.rule != nil
		}) {
			paths = append(paths, r.rule.path)
		}
	}
	return paths
}

// pathOf returns the path in the tree for f, a file of the Core: that of the first file
// in the same folder that has one of its records, or else a new one.
func (c *comparer) pathOf(f TreeFile, held []*unitRecord) string {
	var names []string
	if ours := c.ours.records[f.Path]; len(ours) > 0 {
		names = ours[0].folders
	}
	at := c.inTree(f.Path)
	first := ""
	for _, r := range held {
		if slices.Equal(r.folders, names) && (first == "" || r.file == at) {
			first = r.file
		}
	}
	if first != "" {
		return first
	}
	_, rest := split(f.Path)
	parts := strings.Split(rest, "/")
	dir := path.Join(c.folder, parts[0])
	for n := range names {
		dir = c.dirOf(treeFolderKey(parts[0], names[:n+1]), path.Join(dir, parts[n+1]))
	}
	at = path.Join(append([]string{dir}, parts[len(names)+1:]...)...)
	free := at
	for i := 1; c.taken.Contains(free) && !slices.ContainsFunc(held, func(
		r *unitRecord,
	) bool {
		return r.file == free
	}); i++ {
		free = fmt.Sprintf(
			"%s (%d)%s", strings.TrimSuffix(at, fileExtension), i, fileExtension,
		)
	}
	c.taken.Add(free)
	return free
}

// dirOf returns the path in the tree of the folder key (treeFolderKey). One that the
// tree does not have gets want, with a number when want holds another folder of the
// Core.
func (c *comparer) dirOf(key, want string) string {
	if dir, ok := c.theirs.folders[key]; ok {
		return dir
	}
	free := want
	for i := 1; ; i++ {
		other := c.dirs[filename.Fold(free)]
		if other == key || !c.current.Contains(other) {
			break
		}
		free = fmt.Sprintf("%s (%d)", want, i)
	}
	c.theirs.folders[key] = free
	c.dirs[filename.Fold(free)] = key
	return free
}

// nameFolders adds to out the changes that give the folders above its file the names
// that they have in ours, the records of the Core. A folder keeps the retention rule
// that it has in the tree.
func (c *comparer) nameFolders(out *Compared, ours []*unitRecord) error {
	if len(ours) == 0 {
		return nil
	}
	dir := path.Dir(out.Path)
	for _, name := range slices.Backward(ours[0].folders) {
		var (
			at         = path.Join(dir, imex.FolderFilename)
			_, isNamed = c.tree[at]
			rule, _    = lo.First(c.theirs.records[at])
		)
		switch {
		case at == out.Path || c.theirs.nameOf(dir) == name:
		case path.Base(dir) != name || rule != nil:
			if err := out.nameFolder(at, name, rule); err != nil {
				return err
			}
		case isNamed:
			out.Remove = append(out.Remove, at)
		}
		dir = path.Dir(dir)
	}
	return nil
}

// side is what the files of one unit hold, by their paths from the root of the tree.
type side struct {
	// records are the records of each file that has one.
	records map[string][]*unitRecord
	// places are the same records by the place that each one takes (fileRecord.place).
	places map[string][]*unitRecord
	// folders are the paths of the folders above the records, by treeFolderKey.
	folders map[string]string
	// names are the names of the folders whose name is not the one of the directory.
	names map[string]string
}

// treeFolderKey returns text that is equal for one folder of records in two trees: top
// is the folder of the type, and names are those of the folders below it.
func treeFolderKey(top string, names []string) string {
	return top + "/" + quoted(names)
}

// nameOf returns the name of the folder at dir.
func (s side) nameOf(dir string) string {
	if name, ok := s.names[dir]; ok {
		return name
	}
	return path.Base(dir)
}

// foldersAbove returns the treeFolderKey of each folder above the file at p, by the
// path of its directory.
func (s side) foldersAbove(p string) map[string]string {
	folder, rest := split(p)
	var (
		parts = strings.Split(rest, "/")
		above = parts[1:max(1, len(parts)-1)]
		dir   = path.Join(folder, parts[0])
		names = make([]string, 0, len(above))
		keys  = make(map[string]string, len(above))
	)
	for _, part := range above {
		dir = path.Join(dir, part)
		names = append(names, s.nameOf(dir))
		keys[dir] = treeFolderKey(parts[0], names)
	}
	return keys
}

// readSide reads files, except the ones in skip. lift is that of readFiles. With one,
// readSide passes over each file that an apply cannot read, because a person wrote it.
func readSide(
	registry *imex.Service,
	files map[string]string,
	skip set.Set[string],
	lift *lifter,
) (side, error) {
	r, paths := newFileReader(registry, files, lift)
	s := side{
		records: make(map[string][]*unitRecord),
		places:  make(map[string][]*unitRecord),
		folders: make(map[string]string),
		names:   r.folders,
	}
	for _, read := range []func(string) error{r.readNames, func(p string) error {
		if skip.Contains(p) {
			return nil
		}
		return s.add(r, p)
	}} {
		for _, p := range paths {
			err := read(p)
			if err != nil && (lift == nil || !errors.Is(err, validate.ErrValidation)) {
				return side{}, errors.Wrap(err, p)
			}
		}
	}
	return s, nil
}

// nameDefaults gives each link of s that holds its default the text that an export
// writes for it.
func (s side) nameDefaults(registry *imex.Service, stored *records) error {
	for _, recs := range s.records {
		for _, r := range recs {
			named, err := nameDefaults(registry, stored, r)
			if err != nil {
				return r.at(err)
			}
			r.content = named.content
		}
	}
	return nil
}

// put adds u to s.
func (s side) put(u *unitRecord) {
	s.records[u.file] = append(s.records[u.file], u)
	s.places[u.place()] = append(s.places[u.place()], u)
}

// add reads the file at p with r and adds its records to s. The retention rule of a
// folder or of the whole Core is a record of its file.
func (s side) add(r *fileReader, p string) error {
	folder, rest := split(p)
	unit, ok := r.units[folder]
	if !ok {
		// The project file of the unit is missing or not valid.
		return nil
	}
	before, rulesBefore := len(unit.records), len(unit.folderRules)
	if folder != "" && rest == projectFilename {
		rec, err := projectRecord(*unit)
		if err != nil {
			return err
		}
		unit.records = append(unit.records, rec)
	} else if err := r.readRecords(p); err != nil {
		return err
	}
	for _, rec := range unit.records[before:] {
		u, err := newUnitRecord(*unit, rec)
		if err != nil {
			return err
		}
		s.put(u)
	}
	rules := unit.folderRules[rulesBefore:]
	if p == ruleFilename && unit.rule != nil {
		rules = []fileRecord{*unit.rule}
	}
	for _, rule := range rules {
		u, err := newFolderRule(*unit, rule)
		if err != nil {
			return err
		}
		s.put(u)
	}
	if len(s.records[p]) == 0 {
		return nil
	}
	top, _, _ := strings.Cut(rest, "/")
	names, dir := s.records[p][0].folders, path.Dir(p)
	for n := len(names); n > 0; n, dir = n-1, path.Dir(dir) {
		if key := treeFolderKey(top, names[:n]); s.folders[key] == "" {
			s.folders[key] = dir
		}
	}
	return nil
}
