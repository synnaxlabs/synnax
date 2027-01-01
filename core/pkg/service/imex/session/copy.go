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
	"encoding/json/jsontext"
	"encoding/json/v2"
	"maps"
	"path"
	"slices"
	"strings"
	"uuid"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/arc/folder"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	taskconfig "github.com/synnaxlabs/synnax/pkg/service/task/config"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/validate"
)

// copyTypes are the types of the records of a project that a copy holds. A file of a
// type names no record of a type after it. A schematic can name another one.
var copyTypes = []resource.Type{
	resource.TypeChannel,
	resource.TypeColor,
	resource.TypeEnumeration,
	resource.TypeSchematicSymbol,
	resource.TypeICD,
	resource.TypeLineplot,
	resource.TypeLog,
	resource.TypeTable,
	resource.TypeVideo,
	resource.TypeSchematic,
	resource.TypeTask,
	resource.TypeArc,
	resource.TypePanel,
}

// carriedTypes are the types of the global records that a copy of a project holds when
// a file of the copy names them, in the order of copyTypes. No file names a panel. A
// copy holds no global channel, since a new channel has no samples and nothing writes
// it.
var carriedTypes = lo.Without(copyTypes, resource.TypePanel, resource.TypeChannel)

// CopierConfig is the configuration for creating a Copier.
type CopierConfig struct {
	// ImEx reads and writes the file of each record.
	//
	// [REQUIRED]
	ImEx *imex.Service
	// Channel resolves the channel paths of the files.
	//
	// [REQUIRED]
	Channel *channel.Service
	// Calculation finds the order in which a copy makes the calculations.
	//
	// [REQUIRED]
	Calculation *calculation.Service
	// Resource finds the records that the files name.
	//
	// [REQUIRED]
	Resource *resource.Service
	// Project stores the new project.
	//
	// [REQUIRED]
	Project *project.Service
	// Group stores the folders of the new project.
	//
	// [REQUIRED]
	Group *group.Service
	// Arc stores the Arc folders of the new project.
	//
	// [REQUIRED]
	Arc *arc.Service
	// Task finds the tasks of this Core that start with the Driver.
	//
	// [REQUIRED]
	Task *task.Service
}

var _ config.Config[CopierConfig] = CopierConfig{}

// Override implements config.Config.
func (c CopierConfig) Override(other CopierConfig) CopierConfig {
	c.ImEx = override.Nil(c.ImEx, other.ImEx)
	c.Channel = override.Nil(c.Channel, other.Channel)
	c.Calculation = override.Nil(c.Calculation, other.Calculation)
	c.Resource = override.Nil(c.Resource, other.Resource)
	c.Project = override.Nil(c.Project, other.Project)
	c.Group = override.Nil(c.Group, other.Group)
	c.Arc = override.Nil(c.Arc, other.Arc)
	c.Task = override.Nil(c.Task, other.Task)
	return c
}

// Validate implements config.Config.
func (c CopierConfig) Validate() error {
	v := validate.New()
	v.NotNil("imex", c.ImEx)
	v.NotNil("channel", c.Channel)
	v.NotNil("calculation", c.Calculation)
	v.NotNil("resource", c.Resource)
	v.NotNil("project", c.Project)
	v.NotNil("group", c.Group)
	v.NotNil("arc", c.Arc)
	v.NotNil("task", c.Task)
	return v.Error()
}

// Copier makes a new project from the files of one, with the global records that the
// files need.
type Copier struct{ cfg CopierConfig }

// NewCopier returns a Copier built from the configs, each overriding the one before.
func NewCopier(cfgs ...CopierConfig) (*Copier, error) {
	cfg, err := config.New(CopierConfig{}, cfgs...)
	if err != nil {
		return nil, err
	}
	return &Copier{cfg: cfg}, nil
}

// Export returns the files of a copy of the project with key as snap holds it, sorted
// by path, and the records and folders that they show. The files are those of a tree
// with that project and each global record that they name. An Arc also names each
// module that its text imports. No link of a file names a record that readable refuses,
// but Export also writes the records of the project that readable refuses, so the
// caller checks each record that Export returns. It returns query.ErrNotFound when the
// project does not exist.
func (c *Copier) Export(
	ctx context.Context,
	snap gorp.Snapshot,
	key project.Key,
	readable func(resource.ID) bool,
) ([]TreeFile, []resource.ID, error) {
	tree := func(owner resource.ID) *Tree {
		return NewTree(
			ctx, c.cfg.ImEx, c.cfg.Channel, c.cfg.Resource, snap, readable, owner,
		)
	}
	proj, global := tree(project.ResourceID(key)), tree(resource.ID{})
	proj.named = make(set.Set[resource.ID])
	global.named, global.only = proj.named, proj.named
	var files []TreeFile
	for _, t := range []*Tree{global, proj} {
		header, err := t.Header()
		if err != nil {
			return nil, nil, err
		}
		files = append(files, header)
	}
	inProject, err := proj.Files(copyTypes...)
	if err != nil {
		return nil, nil, err
	}
	files = append(files, inProject...)
	if err = c.nameModules(ctx, snap, readable, proj.named, inProject); err != nil {
		return nil, nil, err
	}
	// A file of a type adds the records that it names to global.only, so the types that
	// name others come first.
	for _, typ := range slices.Backward(carriedTypes) {
		carried, err := global.closure(typ)
		if err != nil {
			return nil, nil, err
		}
		files = append(files, carried...)
	}
	sortFiles(files)
	shown := make(set.Set[resource.ID])
	for _, f := range files {
		shown.Add(f.Records...)
		for _, id := range f.Records {
			rec, _, err := proj.recs.get(id)
			if err != nil {
				return nil, nil, err
			}
			for _, folder := range rec.folders {
				shown.Add(folder.ID)
			}
		}
	}
	return files, slices.SortedFunc(maps.Keys(shown), func(a, b resource.ID) int {
		return cmp.Compare(a.String(), b.String())
	}), nil
}

// closure returns the files of the records of type typ in t.only, and of each record of
// typ that such a file names, such as the page of a schematic.
func (t *Tree) closure(typ resource.Type) ([]TreeFile, error) {
	for {
		before := t.countOnly(typ)
		if before == 0 {
			return nil, nil
		}
		files, err := t.Files(typ)
		if err != nil || t.countOnly(typ) == before {
			return files, err
		}
	}
}

func (t *Tree) countOnly(typ resource.Type) int {
	return lo.CountBy(slices.Collect(maps.Keys(t.only)), func(id resource.ID) bool {
		return id.Type == typ
	})
}

// nameModules adds to named each module that an Arc of files or of named imports and
// that readable accepts.
func (c *Copier) nameModules(
	ctx context.Context,
	snap gorp.Snapshot,
	readable func(resource.ID) bool,
	named set.Set[resource.ID],
	files []TreeFile,
) error {
	importers := named.Copy()
	for _, f := range files {
		importers.Add(f.Records...)
	}
	var arcs []arc.Key
	for id := range importers {
		if id.Type != resource.TypeArc {
			continue
		}
		key, err := uuid.Parse(id.Key)
		if err != nil {
			return err
		}
		arcs = append(arcs, key)
	}
	modules, err := c.cfg.Arc.Imported(ctx, snap, arcs...)
	if err != nil {
		return err
	}
	for _, key := range modules {
		if id := arc.ResourceID(key); readable == nil || readable(id) {
			named.Add(id)
		}
	}
	return nil
}

// ProjectFiles are the files of a copy of one project, which ReadProject read.
type ProjectFiles struct {
	// file is the path of the file that holds name, the name of the project.
	file, name string
	// carried are the global records.
	carried []fileRecord
	records []fileRecord
}

// ReadProject reads files, the files of a tree with one project, by their paths from
// its root. The tree has no global record of another type than those that a copy
// carries. ReadProject returns a validation error that names every file that it cannot
// read. It does not look at the links or the fields of a record.
func (c *Copier) ReadProject(files map[string]string) (ProjectFiles, error) {
	if _, ok := files[imex.FormatFilename]; !ok {
		return ProjectFiles{}, errors.Wrapf(
			validate.ErrValidation, "a tree needs a %s file", imex.FormatFilename,
		)
	}
	units, err := readFiles(c.cfg.ImEx, files)
	if err != nil {
		return ProjectFiles{}, err
	}
	if len(units) != 2 {
		return ProjectFiles{}, errors.Wrapf(
			validate.ErrValidation,
			"a copy holds one project, and the files hold %d",
			len(units)-1,
		)
	}
	global, proj := units[0], units[1]
	if err = errors.Join(
		checkTypes(global, carriedTypes), checkTypes(proj, copyTypes),
	); err != nil {
		return ProjectFiles{}, err
	}
	return ProjectFiles{
		file:    path.Join(proj.folder, projectFilename),
		name:    proj.name,
		carried: global.records,
		records: proj.records,
	}, nil
}

// checkTypes returns an error for each record of u whose type is not one of types.
func checkTypes(u unitFiles, types []resource.Type) error {
	where := "outside the project"
	if u.folder != "" {
		where = "in the project"
	}
	var wrong []error
	for _, rec := range u.records {
		if !slices.Contains(types, rec.typ) {
			wrong = append(wrong, rec.at(errors.Wrapf(
				validate.ErrValidation, "a copy holds no %s %s", rec.typ, where,
			)))
		}
	}
	return errors.Join(wrong...)
}

// CopyOptions are the options of a copy.
type CopyOptions struct {
	// RenameIfTaken gives the project a free name, such as "Stand 4 (1)", when another
	// project holds its name.
	RenameIfTaken bool
	// Retrievable reports whether the subject can retrieve a stored record. A file can
	// name only such records and those of the copy. Nil means every record.
	Retrievable func(resource.ID) bool
	// Allows reports whether the subject can do action to the record with id.
	Allows func(action access.Action, id resource.ID) bool
}

// Copy is what CreateProject made.
type Copy struct {
	// Project is the new project.
	Project project.Project
	// Records are the new records in the project.
	Records []resource.ID
	// Kept are the global records of the files that this Core has with other contents.
	// The copy uses those of this Core.
	Kept []Kept
	// Unmatched are the links that the copy left empty.
	Unmatched []Unmatched
	// Starting are the new tasks whose files have auto start on.
	Starting []Starting
}

// Starting is a new task whose file has auto start on.
type Starting struct {
	// File is the path of the file.
	File string
	// Off is true when CreateProject turned auto start off, because a task that this
	// Core had before starts on Device.
	Off bool
	// Device is the device that the two tasks share. It is the zero Resource when Off
	// is false.
	Device resource.Resource
}

// Kept is a global record that a file and this Core have with different contents.
type Kept struct {
	// File is the path of the file.
	File string
	// Type is the type of the record.
	Type resource.Type
	// Name is the path that names the record in the files.
	Name string
}

// Unmatched is a link of a file that names no record of this Core.
type Unmatched struct {
	// File is the path of the file.
	File string
	// Path is the path of the link in the file.
	Path []string
	// Type is the type of the record that the link names.
	Type resource.Type
	// Name is the path or the name of the record.
	Name string
}

// CreateProject makes a new project from files in tx. A global record of files that
// this Core has at the same path is not made again, and a built-in one never is, also
// when it has another name here. Any other becomes a record of the new project. A
// record or a folder gets a free name when a global one holds its name, but an Arc, a
// channel, and their folders do not, since the text of an Arc or of a calculation names
// them. CreateProject returns a validation error that lists every channel link whose
// path matches no channel of files or of this Core. A new channel has no samples. A
// link to a record that no copy brings, such as a device or a secret, stays empty when
// this Core has no such record, and the Copy lists it. A tab of a panel with such a
// link is left out. No new Arc has a task, so none can start before a person deploys
// it, and the Copy lists each Arc whose file has one as a link to a rack. A new task
// keeps auto start, unless a task that this Core had before starts on one of its
// devices.
func (c *Copier) CreateProject(
	ctx context.Context,
	tx gorp.Tx,
	files ProjectFiles,
	opts CopyOptions,
) (Copy, error) {
	proj := project.Project{Name: files.name}
	if err := c.cfg.Project.NewWriter(tx).
		WithRenameIfTaken(opts.RenameIfTaken).
		Create(ctx, &proj); err != nil {
		return Copy{}, errors.Wrap(err, files.file)
	}
	w := &copyWriter{
		cfg:     c.cfg,
		ctx:     ctx,
		tx:      tx,
		opts:    opts,
		made:    set.New(proj.ResourceID()),
		folders: make(map[string]resource.ID),
		out:     Copy{Project: proj},
	}
	w.recs = newRecords(ctx, tx, c.cfg.Resource, w.readable, proj.ResourceID())
	w.imp = NewImport(ctx, c.cfg.ImEx, c.cfg.Channel, tx, proj.Key, w.readable)
	missing, err := w.missing(files.carried)
	if err != nil {
		return Copy{}, err
	}
	recs := slices.Concat(missing, files.records)
	for _, t := range copyTypes {
		ofType := lo.Filter(recs, func(r fileRecord, _ int) bool { return r.typ == t })
		if err = w.create(ofType); err != nil {
			return Copy{}, err
		}
		if t != resource.TypeChannel {
			continue
		}
		if err = w.checkChannels(recs); err != nil {
			return Copy{}, err
		}
		calcs := partsOf(ofType)
		order, err := w.calculationOrder(calcs)
		if err != nil {
			return Copy{}, err
		}
		if err = w.create(lo.Map(order, func(at, _ int) fileRecord {
			return calcs[at]
		})); err != nil {
			return Copy{}, err
		}
	}
	return w.out, nil
}

// copyWriter writes the records of one copy.
type copyWriter struct {
	cfg  CopierConfig
	ctx  context.Context
	tx   gorp.Tx
	opts CopyOptions
	recs *records
	imp  *Import
	// made holds the project and each new record and folder.
	made set.Set[resource.ID]
	// folders holds each new folder by its scope and path.
	folders map[string]resource.ID
	// starting holds the devices of the tasks that start with the Driver and that this
	// Core had before the copy. It is nil until startingDevices reads them.
	starting set.Set[resource.ID]
	out      Copy
}

// readable reports whether a file can name the record id.
func (w *copyWriter) readable(id resource.ID) bool {
	return w.made.Contains(id) || w.opts.Retrievable == nil || w.opts.Retrievable(id)
}

// missing returns the records of carried that this Core does not have. A link of a file
// to any other one names the record of this Core. missing notes each one that this Core
// has with other contents.
func (w *copyWriter) missing(carried []fileRecord) ([]fileRecord, error) {
	stored := NewTree(
		w.ctx,
		w.cfg.ImEx,
		w.cfg.Channel,
		w.cfg.Resource,
		w.tx,
		w.opts.Retrievable,
		resource.ID{},
	)
	var out []fileRecord
	for _, rec := range carried {
		id, ok, err := stored.find(rec)
		if err != nil {
			return nil, rec.at(err)
		}
		if !ok {
			out = append(out, rec)
			continue
		}
		w.recs.match(rec.path(), id, resource.ID{})
		same, err := stored.holds(id, rec)
		if err != nil {
			return nil, rec.at(err)
		}
		if !same {
			w.out.Kept = append(w.out.Kept, Kept{
				File: rec.file, Type: rec.typ, Name: rec.path(),
			})
		}
	}
	return out, nil
}

// find returns the stored record in the place of rec. ok is false when there is none
// that a path may name.
func (t *Tree) find(rec fileRecord) (id resource.ID, ok bool, err error) {
	format, err := t.export.imex.Format(rec.env)
	if err != nil {
		return resource.ID{}, false, err
	}
	if _, ok := rec.env.Field(imex.BuiltinField); ok {
		id, _, err := recordOf(rec.env, format, imex.ImportOptions{}, t.recs)
		if err != nil {
			return resource.ID{}, false, err
		}
		r, ok, err := t.recs.get(id)
		if err != nil {
			return resource.ID{}, false, err
		}
		return id, ok && r.readable, nil
	}
	all, err := t.recs.of(rec.typ)
	if err != nil {
		return resource.ID{}, false, err
	}
	for _, r := range all {
		if r.readable && r.project == t.recs.project && r.Name == rec.env.Name &&
			slices.EqualFunc(r.folders, rec.folders, func(
				f resource.Resource, name string,
			) bool {
				return f.Name == name
			}) {
			return r.ID, true, nil
		}
	}
	return resource.ID{}, false, nil
}

// holds reports whether the file of the stored record id has the contents of rec.
func (t *Tree) holds(id resource.ID, rec fileRecord) (bool, error) {
	env, _, _, err := t.file(id)
	if err != nil {
		return false, err
	}
	files, err := t.withTexts([]TreeFile{
		{Path: rec.file, Envelope: env, Records: []resource.ID{id}},
	})
	if err != nil {
		return false, err
	}
	var beside *string
	if len(files) > 1 {
		beside = files[1].Text
	}
	if (beside == nil) != (rec.beside == nil) ||
		beside != nil && *beside != *rec.beside {
		return false, nil
	}
	encoded, err := json.Marshal(files[0].Envelope)
	if err != nil {
		return false, err
	}
	stored, read := jsontext.Value(encoded), jsontext.Value(rec.text)
	if err = errors.Join(stored.Canonicalize(), read.Canonicalize()); err != nil {
		return false, err
	}
	return string(stored) == string(read), nil
}

// partsOf returns the part of each of recs that has one.
func partsOf(recs []fileRecord) []fileRecord {
	return lo.FilterMap(recs, func(r fileRecord, _ int) (fileRecord, bool) {
		return lo.FromPtr(r.part), r.part != nil
	})
}

// checkChannels returns a validation error that names each channel link of recs, and of
// their parts, whose path matches no channel.
func (w *copyWriter) checkChannels(recs []fileRecord) error {
	var wrong []error
	for _, rec := range slices.Concat(recs, partsOf(recs)) {
		format, err := w.cfg.ImEx.Format(rec.env)
		if err != nil {
			return rec.at(err)
		}
		links := slices.DeleteFunc(slices.Clone(format.Links), func(l imex.Link) bool {
			return l.Type != resource.TypeChannel
		})
		if _, err = rec.env.MapLinks(links, func(
			_ imex.Link,
			at []string,
			name imex.Name,
		) (imex.Name, bool, error) {
			text, err := json.Marshal(name.Text)
			if err != nil {
				return name, true, err
			}
			var key channel.Key
			err = json.Unmarshal(text, &key, w.imp.options)
			if err == nil && key == 0 {
				wrong = append(wrong, rec.at(validate.PathedError(errors.Wrapf(
					validate.ErrValidation, "no channel is at %q", name.Text,
				), at...)))
			}
			return name, true, err
		}); err != nil {
			return rec.at(err)
		}
	}
	return errors.Join(wrong...)
}

// create makes the records of recs, which have one type, and the folders that hold
// them. It writes a record that names another one of its type again once each of them
// is there, since two schematics can open each other.
func (w *copyWriter) create(recs []fileRecord) error {
	type half struct {
		rec fileRecord
		id  resource.ID
	}
	var (
		wrong  []error
		halves []half
	)
	for _, rec := range recs {
		id, whole, err := w.createOne(rec)
		if err != nil && !errors.Is(err, validate.ErrValidation) {
			return rec.at(err)
		}
		if err != nil {
			wrong = append(wrong, rec.at(err))
			continue
		}
		w.made.Add(id)
		w.recs.match(rec.path(), id, w.out.Project.ResourceID())
		w.out.Records = append(w.out.Records, id)
		if !whole {
			halves = append(halves, half{rec: rec, id: id})
		}
	}
	if len(wrong) > 0 || len(halves) == 0 {
		return errors.Join(wrong...)
	}
	made := newRecords(
		w.ctx, w.tx, w.cfg.Resource, w.readable, w.out.Project.ResourceID(),
	)
	for _, h := range halves {
		stored, _, err := made.get(h.id)
		if err != nil {
			return err
		}
		if err = w.complete(h.rec, stored.Resource); err != nil {
			return h.rec.at(err)
		}
	}
	return nil
}

// calculationOrder returns the indexes of the calculations calcs in the order to write
// them: each one after those that it reads.
func (w *copyWriter) calculationOrder(calcs []fileRecord) ([]int, error) {
	files := make([]calculation.ImportFile, len(calcs))
	for i, rec := range calcs {
		opts, err := w.options(rec, nil)
		if err != nil {
			return nil, err
		}
		files[i] = calculation.ImportFile{
			Envelope: rec.env.WithDecodeOptions(w.imp.options), Options: opts,
		}
	}
	return w.cfg.Calculation.ImportOrder(w.ctx, w.tx, files)
}

// createOne makes the record of rec. It leaves out each link to a record of its own
// type, since that record may not be there yet. whole is false when it left out one.
func (w *copyWriter) createOne(rec fileRecord) (id resource.ID, whole bool, err error) {
	env, format, err := w.open(rec)
	if err != nil {
		return resource.ID{}, false, err
	}
	whole = true
	if env, err = env.MapLinks(recordLinks(format), func(
		l imex.Link,
		_ []string,
		name imex.Name,
	) (imex.Name, bool, error) {
		own := l.Type == rec.typ && name.Project == ""
		whole = whole && !own
		return name, !own, nil
	}); err != nil {
		return resource.ID{}, false, err
	}
	env, unmatched, err := w.resolve(rec, env, format)
	if err != nil {
		return resource.ID{}, false, err
	}
	w.out.Unmatched = append(w.out.Unmatched, unmatched...)
	if rec.typ == resource.TypeArc {
		if env, err = w.withoutTask(rec, env); err != nil {
			return resource.ID{}, false, err
		}
	}
	if rec.typ == resource.TypeTask {
		if env, err = w.startOnce(rec, env, format); err != nil {
			return resource.ID{}, false, err
		}
	}
	if id, err = w.write(rec, env, nil); err != nil {
		return resource.ID{}, false, err
	}
	return id, whole, nil
}

// complete writes rec to stored, the record that createOne made for it, with its links
// to the other records of its type.
func (w *copyWriter) complete(rec fileRecord, stored resource.Resource) error {
	env, format, err := w.open(rec)
	if err != nil {
		return err
	}
	if env, _, err = w.resolve(rec, env, format); err != nil {
		return err
	}
	// The record has another name than its file when a global one held its name.
	env.Name = stored.Name
	_, err = w.write(rec, env, &stored.ID)
	return err
}

// open returns the file of rec as its importer takes it, and its format.
func (w *copyWriter) open(rec fileRecord) (imex.Envelope, imex.Format, error) {
	format, err := w.cfg.ImEx.Format(rec.env)
	if err != nil {
		return imex.Envelope{}, imex.Format{}, err
	}
	env, err := openFile(rec.env, format, rec.beside)
	if err != nil {
		return imex.Envelope{}, imex.Format{}, err
	}
	return env, format, nil
}

// resolve returns env, the file of rec, with the key of each record that it names. It
// leaves out each link to a record that no copy brings, and returns those links.
func (w *copyWriter) resolve(
	rec fileRecord,
	env imex.Envelope,
	format imex.Format,
) (imex.Envelope, []Unmatched, error) {
	var unmatched []Unmatched
	env, err := resolveLinks(env, recordLinks(format), w.recs, func(
		l imex.Link,
		at []string,
		name imex.Name,
	) bool {
		// A new record of the project names no project, so it cannot keep a link that a
		// global record has to a record of a project.
		if name.Project == "" && slices.Contains(carriedTypes, l.Type) {
			return false
		}
		unmatched = append(unmatched, Unmatched{
			File: rec.file,
			Path: slices.Concat(rec.entry, at),
			Type: l.Type,
			Name: name.Text,
		})
		return true
	})
	if err != nil {
		return imex.Envelope{}, nil, err
	}
	return env, unmatched, nil
}

// write writes env, the file of rec with its links resolved, to the record at, or to a
// new one when at is nil. It returns the record.
func (w *copyWriter) write(
	rec fileRecord,
	env imex.Envelope,
	at *resource.ID,
) (resource.ID, error) {
	opts, err := w.options(rec, at)
	if err != nil {
		return resource.ID{}, err
	}
	write, err := w.imp.Decode(env, rec.file)
	// Some links are not in the format, such as the channels of a graph Arc.
	if missing := w.imp.links.TakeErr(); err == nil {
		err = missing
	}
	if err != nil {
		return resource.ID{}, err
	}
	return write(w.ctx, w.tx, opts)
}

// options returns the options of the write of rec to the record at, or to a new one
// when at is nil. It makes each folder of rec that is not there yet.
func (w *copyWriter) options(
	rec fileRecord,
	at *resource.ID,
) (imex.ImportOptions, error) {
	opts := imex.ImportOptions{
		Parent:        w.out.Project.ResourceID(),
		Tree:          true,
		RenameIfTaken: true,
		Record:        at,
		Retrievable:   w.readable,
		Allows:        w.opts.Allows,
	}
	if err := w.place(rec, &opts); err != nil {
		return imex.ImportOptions{}, err
	}
	return opts, nil
}

// withoutTask returns env, the file of the Arc of rec, without the settings of its
// task, which needs a rack.
func (w *copyWriter) withoutTask(
	rec fileRecord,
	env imex.Envelope,
) (imex.Envelope, error) {
	var body struct {
		Task *struct{} `json:"task"`
	}
	if err := json.Unmarshal([]byte(rec.text), &body); err != nil {
		return imex.Envelope{}, err
	}
	if body.Task == nil {
		return env, nil
	}
	w.out.Unmatched = append(w.out.Unmatched, Unmatched{
		File: rec.file, Path: []string{"task"}, Type: resource.TypeRack,
	})
	return env.WithoutFields("task")
}

// autoStartField is the field of a task file that starts the task with the Driver.
const autoStartField = "auto_start"

// startOnce returns env, the file of the task of rec with its links resolved, without
// auto start when a task that this Core had before starts on one of its devices.
func (w *copyWriter) startOnce(
	rec fileRecord,
	env imex.Envelope,
	format imex.Format,
) (imex.Envelope, error) {
	var body map[string]jsontext.Value
	if err := json.Unmarshal([]byte(rec.text), &body); err != nil {
		return imex.Envelope{}, err
	}
	if string(body[autoStartField]) != "true" {
		return env, nil
	}
	taken, err := w.startingDevices()
	if err != nil {
		return imex.Envelope{}, err
	}
	starting := Starting{File: rec.file}
	if _, err = env.MapLinks(format.Links, func(
		l imex.Link,
		_ []string,
		name imex.Name,
	) (imex.Name, bool, error) {
		id := resource.ID{Type: l.Type, Key: name.Text}
		if starting.Off || !taken.Contains(id) {
			return name, true, nil
		}
		dev, _, err := w.recs.get(id)
		starting.Off, starting.Device = true, dev.Resource
		return name, true, err
	}); err != nil {
		return imex.Envelope{}, err
	}
	w.out.Starting = append(w.out.Starting, starting)
	if !starting.Off {
		return env, nil
	}
	return env.WithoutFields(autoStartField)
}

// startingDevices returns the devices of the tasks that start with the Driver and that
// this Core had before the copy. Call it before the copy writes a task with auto start.
func (w *copyWriter) startingDevices() (set.Set[resource.ID], error) {
	if w.starting != nil {
		return w.starting, nil
	}
	var tasks []task.Task
	if err := w.cfg.Task.NewRetrieve().
		Where(task.MatchInternal(false)).
		Entries(&tasks).
		Exec(w.ctx, w.tx); err != nil {
		return nil, err
	}
	w.starting = make(set.Set[resource.ID])
	for _, t := range tasks {
		if on, ok := t.Config[autoStartField].(bool); !ok || !on {
			continue
		}
		links, err := gorp.LinksOf(w.ctx, w.tx, gorp.Target{
			Table: taskconfig.TableName(t.Type), Key: gorp.FormatKey(t.Key),
		})
		if err != nil {
			return nil, err
		}
		for _, l := range links {
			id := resource.ID{Type: resource.Type(l.Target.Table), Key: l.Target.Key}
			if resource.IsDevice(id.Type) {
				w.starting.Add(id)
			}
		}
	}
	return w.starting, nil
}

// place sets the folder of rec in opts. It makes each folder that is not there yet.
func (w *copyWriter) place(rec fileRecord, opts *imex.ImportOptions) error {
	if len(rec.folders) == 0 {
		return nil
	}
	if rec.typ == resource.TypeArc {
		in, err := w.directory(rec.folders)
		opts.Folder = in
		return err
	}
	scope := group.ScopeOf(rec.typ)
	if rec.typ == resource.TypeCalculation {
		scope = group.ScopeOf(resource.TypeChannel)
	}
	if scope == "" {
		return errors.Wrapf(
			validate.ErrValidation, "a %s cannot be in a folder", rec.typ,
		)
	}
	in, err := w.group(scope, rec.folders)
	if err != nil {
		return err
	}
	key, err := group.KeyFromResourceID(in)
	opts.Group = &key
	return err
}

// group returns the group of scope at the path names in the project.
func (w *copyWriter) group(
	scope resource.Type,
	names []string,
) (resource.ID, error) {
	if len(names) == 0 {
		return w.out.Project.ResourceID(), nil
	}
	return w.folder(scope, names, func(name string) (resource.ID, error) {
		parent, err := w.group(scope, names[:len(names)-1])
		if err != nil {
			return resource.ID{}, err
		}
		g := group.Group{Name: name, Scope: scope, Parent: &parent}
		err = w.cfg.Group.NewWriter(w.tx).
			WithRenameIfTaken(scope != resource.TypeChannel).
			Create(w.ctx, &g)
		if err != nil {
			return resource.ID{}, err
		}
		return g.ResourceID(), nil
	})
}

// directory returns the Arc folder at the path names in the project.
func (w *copyWriter) directory(names []string) (resource.ID, error) {
	if len(names) == 0 {
		var root folder.Folder
		err := w.cfg.Arc.NewFolderRetrieve().
			Where(folder.MatchNested(false)).
			Entry(&root).
			Exec(w.ctx, w.tx)
		if err != nil {
			return resource.ID{}, err
		}
		return root.ResourceID(), nil
	}
	return w.folder(resource.TypeArc, names, func(name string) (resource.ID, error) {
		in, err := w.directory(names[:len(names)-1])
		if err != nil {
			return resource.ID{}, err
		}
		parent, err := folder.KeyFromResourceID(in)
		if err != nil {
			return resource.ID{}, err
		}
		d := folder.Folder{Name: name, Project: &w.out.Project.Key}
		err = w.cfg.Arc.NewWriter(w.tx).CreateFolder(w.ctx, &d, parent)
		if err != nil {
			return resource.ID{}, err
		}
		return d.ResourceID(), nil
	})
}

// folder returns the folder of scope at the path names, which create makes with its
// name when it is not there yet.
func (w *copyWriter) folder(
	scope resource.Type,
	names []string,
	create func(name string) (resource.ID, error),
) (resource.ID, error) {
	at := string(scope) + "/" + strings.Join(names, "/")
	if id, ok := w.folders[at]; ok {
		return id, nil
	}
	id, err := create(names[len(names)-1])
	if err != nil {
		return resource.ID{}, err
	}
	w.folders[at] = id
	w.made.Add(id)
	return id, nil
}
