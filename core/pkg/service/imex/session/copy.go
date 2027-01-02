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
	"encoding/json/jsontext"
	"encoding/json/v2"
	"maps"
	"path"
	"slices"
	"uuid"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/retention"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	taskconfig "github.com/synnaxlabs/synnax/pkg/service/task/config"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/validate"
)

// treeTypes are the types of the records that a tree holds, in the order that they are
// written. A file of a type names no record of a type after it. A schematic can name
// another one.
var treeTypes = slices.Concat([]resource.Type{
	resource.TypeChannel,
	resource.TypeColor,
	resource.TypeLabel,
	resource.TypeEnumeration,
	resource.TypeScale,
	resource.TypeTextStyle,
	resource.TypeSecret,
	resource.TypeCertificate,
	resource.TypeSchematicSymbol,
	resource.TypeICD,
	resource.TypeLineplot,
	resource.TypeLog,
	resource.TypeTable,
	resource.TypeVideo,
	resource.TypeSchematic,
}, resource.DeviceTypes(), []resource.Type{
	resource.TypeTask,
	resource.TypeArc,
	resource.TypePanel,
	resource.TypeRole,
	resource.TypePolicy,
})

// projectTypes are those of treeTypes that can be in a project.
var projectTypes = lo.Without(
	treeTypes,
	resource.TypeLabel,
	resource.TypeSecret,
	resource.TypeCertificate,
	resource.TypeRole,
	resource.TypePolicy,
)

// carriedTypes are the types of the global records that a copy of a project holds when
// a file of the copy names them, in the order of projectTypes. No file names a panel. A
// copy holds no global channel, since a new channel has no samples and nothing writes
// it.
var carriedTypes = lo.Without(projectTypes, resource.TypePanel, resource.TypeChannel)

// CopierConfig is the configuration for creating a Copier.
type CopierConfig struct {
	// ImEx reads and writes the file of each record.
	//
	// [REQUIRED]
	ImEx *imex.Service
	// Retention stores the retention rules of the files.
	//
	// [REQUIRED]
	Retention *retention.Service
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
	// Rack finds the racks for the new records that need one.
	//
	// [REQUIRED]
	Rack *rack.Service
}

var _ config.Config[CopierConfig] = CopierConfig{}

// Override implements config.Config.
func (c CopierConfig) Override(other CopierConfig) CopierConfig {
	c.ImEx = override.Nil(c.ImEx, other.ImEx)
	c.Retention = override.Nil(c.Retention, other.Retention)
	c.Channel = override.Nil(c.Channel, other.Channel)
	c.Calculation = override.Nil(c.Calculation, other.Calculation)
	c.Resource = override.Nil(c.Resource, other.Resource)
	c.Project = override.Nil(c.Project, other.Project)
	c.Group = override.Nil(c.Group, other.Group)
	c.Arc = override.Nil(c.Arc, other.Arc)
	c.Task = override.Nil(c.Task, other.Task)
	c.Rack = override.Nil(c.Rack, other.Rack)
	return c
}

// Validate implements config.Config.
func (c CopierConfig) Validate() error {
	v := validate.New()
	v.NotNil("imex", c.ImEx)
	v.NotNil("retention", c.Retention)
	v.NotNil("channel", c.Channel)
	v.NotNil("calculation", c.Calculation)
	v.NotNil("resource", c.Resource)
	v.NotNil("project", c.Project)
	v.NotNil("group", c.Group)
	v.NotNil("arc", c.Arc)
	v.NotNil("task", c.Task)
	v.NotNil("rack", c.Rack)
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
	inProject, err := proj.Files(projectTypes...)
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
	// rule is the retention rule of the project, or nil, and folderRules are those of
	// its folders.
	rule        *fileRecord
	folderRules []fileRecord
	// coreRule is the retention rule of the whole Core, or nil. No copy makes it.
	coreRule *fileRecord
	// picks are the picks for the devices by their files.
	picks map[string]impact.UnitPick
}

// ReadProject reads files, the files of a tree with one project, by their paths from
// its root. The tree has no global record of another type than those that a copy
// carries. ReadProject returns a validation error that names every file that it cannot
// read. It does not look for the records that the links name. picks are what a person
// picked for the files of devices, at most one for each file. The copy leaves out a
// device with no pick.
func (c *Copier) ReadProject(
	ctx context.Context,
	files map[string]string,
	picks []impact.CopyPick,
) (ProjectFiles, error) {
	if _, ok := files[imex.FormatFilename]; !ok {
		return ProjectFiles{}, errors.Wrapf(
			validate.ErrValidation, "a tree needs a %s file", imex.FormatFilename,
		)
	}
	units, err := readFiles(
		c.cfg.ImEx, withPicked(files, picks), newLifter(ctx, c.cfg.ImEx),
	)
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
		checkTypes(global, carriedTypes), checkTypes(proj, projectTypes),
	); err != nil {
		return ProjectFiles{}, err
	}
	read := ProjectFiles{
		file:    path.Join(proj.folder, projectFilename),
		name:    proj.name,
		carried: global.records,
		records: proj.records,

		rule:        proj.rule,
		folderRules: proj.folderRules,
		coreRule:    global.rule,
	}
	if err = read.pickDevices(picks); err != nil {
		return ProjectFiles{}, err
	}
	return read, nil
}

// checkTypes returns an error for each record of u whose type is not one of types.
func checkTypes(u unitFiles, types []resource.Type) error {
	var wrong []error
	for _, rec := range u.records {
		if !slices.Contains(types, rec.typ) {
			message := "a copy holds no %s outside the project"
			if u.folder != "" {
				message = "a project holds no %s"
			}
			wrong = append(wrong, rec.at(errors.Wrapf(
				validate.ErrValidation, message, rec.typ,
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
	// Allows reports whether the subject can do action to the record with id. Nil
	// accepts nothing.
	Allows func(action access.Action, id resource.ID) bool
}

// Copy is what CreateProject made.
type Copy struct {
	// Lines are the devices of the files, and each other record with a link to a record
	// that this Core does not have, sorted by path. A global device of the files has no
	// line when this Core has a global device with its name.
	Lines []impact.UnitLine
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
	// LeftOut are the retention rules of the files that the copy did not make.
	LeftOut []LeftOut
	// KeyLinks are the links that the files hold by channel key.
	KeyLinks []KeyLink
}

// LeftOut is a retention rule of a file that a copy did not make.
type LeftOut struct {
	// File is the path of the file.
	File string
	// Path is the path of the rule in the file. It is empty for a file that holds only
	// the rule.
	Path []string
	// Reason says why the copy did not make the rule.
	Reason string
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
// them. CreateProject makes only the devices that a person picked, and a pick for a
// global device that this Core has is a validation error. It writes the file of a found
// device to the global device that the person picked for it, and moves that device into
// the project. That device takes the name in its file, so a taken name is a validation
// error. CreateProject returns a validation error that lists every channel link whose
// path matches no channel of files or of this Core. A new channel has no samples. A
// link to a secret, to a device that the copy leaves out, or to another record that no
// copy brings stays empty when this Core has no such record, and the Copy lists it. A
// tab of a panel with such a link is left out. No new Arc has a task, so none can start
// before a person deploys it, and the Copy lists each Arc whose file has one as a link
// to a rack. A new task keeps auto start, unless a task that this Core had before
// starts on one of its devices. CreateProject leaves out each link by channel key that
// Import.DropNew drops, and the Copy lists every link by channel key. CreateProject
// makes the retention rules of the project and of its folders and channels, and lists
// each one that it leaves out: one that names a label that this Core does not have, one
// whose samples the subject cannot delete, and that of the whole Core.
func (c *Copier) CreateProject(
	ctx context.Context,
	tx gorp.Tx,
	files ProjectFiles,
	opts CopyOptions,
) (Copy, error) {
	return c.createProject(ctx, tx, files, opts, true)
}

// Plan returns what CreateProject would make of files. It writes what CreateProject
// writes in tx, so it finds each error that only a write finds, and the caller must
// roll tx back. It fails as CreateProject does, but a picked device that needs a pick
// of its rack has a line with no choice.
func (c *Copier) Plan(
	ctx context.Context,
	tx gorp.Tx,
	files ProjectFiles,
	opts CopyOptions,
) (Copy, error) {
	return c.createProject(ctx, tx, files, opts, false)
}

func (c *Copier) createProject(
	ctx context.Context,
	tx gorp.Tx,
	files ProjectFiles,
	opts CopyOptions,
	strict bool,
) (Copy, error) {
	proj := project.Project{Name: files.name}
	if err := c.cfg.Project.NewWriter(tx).
		WithRenameIfTaken(opts.RenameIfTaken).
		Create(ctx, &proj); err != nil {
		return Copy{}, inFile(err, files.file)
	}
	w := &copyWriter{
		out:    Copy{Project: proj},
		strict: strict,
		picks:  files.picks,
		used:   make(set.Set[resource.ID]),
	}
	w.writer = newWriter(ctx, tx, c.cfg, writerOptions{
		project:     &proj.Key,
		freeNames:   true,
		retrievable: opts.Retrievable,
		allows:      opts.Allows,
		leave:       w.leave,
		change:      w.startOnce,
	})
	w.imp.DropNew()
	missing, err := w.missing(files.carried)
	if err != nil {
		return Copy{}, err
	}
	if err = w.createRecords(slices.Concat(missing, files.records)); err != nil {
		return Copy{}, err
	}
	if err = w.createRules(files); err != nil {
		return Copy{}, err
	}
	if w.out.KeyLinks, err = w.imp.KeyLinks(); err != nil {
		return Copy{}, err
	}
	w.sortLines()
	return w.out, nil
}

// createRecords makes the records of recs type by type, so that each one finds the
// records that its links name.
func (w *copyWriter) createRecords(recs []fileRecord) error {
	for _, t := range projectTypes {
		ofType := lo.Filter(recs, func(r fileRecord, _ int) bool { return r.typ == t })
		var err error
		if resource.IsDevice(t) {
			err = w.createDevices(t, ofType)
		} else {
			err = w.create(ofType)
		}
		if err != nil {
			return err
		}
		if err = w.complete(t); err != nil {
			return err
		}
		if t != resource.TypeChannel {
			continue
		}
		if err = w.checkChannels(recs); err != nil {
			return err
		}
		calcs := partsOf(ofType)
		order, err := w.calculationOrder(calcs)
		if err != nil {
			return err
		}
		if err = w.create(lo.Map(order, func(at, _ int) fileRecord {
			return calcs[at]
		})); err != nil {
			return err
		}
	}
	return nil
}

// copyWriter writes the records of one copy.
type copyWriter struct {
	*writer
	// starting holds the devices of the tasks that start with the Driver and that this
	// Core had before the copy. It is nil until startingDevices reads them.
	starting set.Set[resource.ID]
	// strict refuses a picked device that needs a pick of its rack.
	strict bool
	// picks are the picks for the devices by their files.
	picks map[string]impact.UnitPick
	// used are the global devices of this Core that a file of the copy names.
	used set.Set[resource.ID]
	out  Copy
}

// leave leaves out a link that names no record of this Core, and lists it, unless a
// copy makes each record of its type.
func (w *copyWriter) leave(
	rec fileRecord,
	t resource.Type,
	at []string,
	name imex.Name,
) (bool, error) {
	// A new record of the project names no project, so it cannot keep a link that a
	// global record has to a record of a project.
	if name.Project == "" && slices.Contains(carriedTypes, t) &&
		!resource.IsDevice(t) {
		return false, nil
	}
	if err := w.listUnmatched(rec, t, at, name); err != nil {
		return false, err
	}
	w.out.Unmatched = append(w.out.Unmatched, Unmatched{
		File: rec.file, Path: slices.Concat(rec.entry, at), Type: t, Name: name.Text,
	})
	return true, nil
}

// missing returns the records of carried that this Core does not have. A link of a file
// to any other one names the record of this Core. missing notes each one that this Core
// has with other contents, and returns a validation error for each pick for one.
func (w *copyWriter) missing(carried []fileRecord) ([]fileRecord, error) {
	stored := NewTree(
		w.ctx,
		w.cfg.ImEx,
		w.cfg.Channel,
		w.cfg.Resource,
		w.tx,
		w.opts.retrievable,
		resource.ID{},
	)
	var (
		out   []fileRecord
		wrong []error
	)
	for _, rec := range carried {
		id, ok, err := stored.find(rec)
		if err != nil {
			return nil, rec.at(err)
		}
		if !ok {
			out = append(out, rec)
			continue
		}
		w.recs.match(rec.linkName(), id, resource.ID{})
		if resource.IsDevice(rec.typ) {
			w.used.Add(id)
		}
		if _, ok := w.picks[rec.file]; ok {
			wrong = append(wrong, rec.at(errors.Wrap(
				validate.ErrValidation,
				"this Core has a global device with this name, and the copy uses it, so "+
					"a pick has no effect",
			)))
			continue
		}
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
	if err := errors.Join(wrong...); err != nil {
		return nil, err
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
		// A device can be in any folder, since its name is unique.
		if r.readable && r.project == t.recs.project && r.Name == rec.env.Name &&
			(resource.IsDevice(r.ID.Type) || slices.EqualFunc(
				r.folders, rec.folders, func(f resource.Resource, name string) bool {
					return f.Name == name
				},
			)) {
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
	encoded, err := json.Marshal(files[0].Envelope)
	if err != nil {
		return false, err
	}
	stored, err := contentOf(rec.typ, string(encoded), beside)
	if err != nil {
		return false, err
	}
	read, err := contentOf(rec.typ, rec.text, rec.beside)
	if err != nil {
		return false, rec.at(err)
	}
	return files[0].Envelope.Name == rec.env.Name && stored.same(read), nil
}

// create makes the records of recs, and the folders that hold them.
func (w *copyWriter) create(recs []fileRecord) error {
	var wrong []error
	for _, rec := range recs {
		id, err := w.createOne(rec, nil)
		if err != nil && !errors.Is(err, validate.ErrValidation) {
			return rec.at(err)
		}
		if err != nil {
			wrong = append(wrong, rec.at(err))
			continue
		}
		w.out.Records = append(w.out.Records, id)
	}
	return errors.Join(wrong...)
}

// createOne writes rec as a new record, or to the stored one, and makes the other files
// name that record by rec.
func (w *copyWriter) createOne(
	rec fileRecord,
	stored *resource.ID,
) (resource.ID, error) {
	id, err := w.write(rec, stored)
	if err != nil {
		return resource.ID{}, err
	}
	w.recs.match(rec.linkName(), id, w.out.Project.ResourceID())
	return id, nil
}

// autoStartField is the field of a task file that starts the task with the Driver.
const autoStartField = "auto_start"

// startOnce returns env, the file of rec with its links resolved. It leaves out the
// auto start of a task when a task that this Core had before starts on one of its
// devices.
func (w *copyWriter) startOnce(
	rec fileRecord,
	env imex.Envelope,
	format imex.Format,
) (imex.Envelope, error) {
	var body map[string]jsontext.Value
	if rec.typ != resource.TypeTask {
		return env, nil
	}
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
