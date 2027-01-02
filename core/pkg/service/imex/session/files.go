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
	"path"
	"slices"
	"strings"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	projectversions "github.com/synnaxlabs/synnax/pkg/service/project/versions"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/set"
)

// devicesFolder is the folder of a tree that holds the files of every type of device.
// The name of a device is unique among the devices of every type, so they can share
// one.
const devicesFolder = "devices"

// typeFolders are the folders of a tree that hold the files of each type.
var typeFolders = map[resource.Type]string{
	resource.TypeArc:             "arc",
	resource.TypeCANBus:          devicesFolder,
	resource.TypeCertificate:     "certificates",
	resource.TypeChannel:         "channels",
	resource.TypeColor:           "colors",
	resource.TypeEnumeration:     "enumerations",
	resource.TypeEtherCATMaster:  devicesFolder,
	resource.TypeEtherCATSlave:   devicesFolder,
	resource.TypeHTTPServer:      devicesFolder,
	resource.TypeICD:             "icds",
	resource.TypeKafkaCluster:    devicesFolder,
	resource.TypeLabel:           "labels",
	resource.TypeLabjackDevice:   devicesFolder,
	resource.TypeLineplot:        "lineplots",
	resource.TypeLog:             "logs",
	resource.TypeLogixController: devicesFolder,
	resource.TypeModbusServer:    devicesFolder,
	resource.TypeMqttBroker:      devicesFolder,
	resource.TypeNIChassis:       devicesFolder,
	resource.TypeNIDevice:        devicesFolder,
	resource.TypeOPCUAServer:     devicesFolder,
	resource.TypePanel:           "panels",
	resource.TypePolicy:          "policies",
	resource.TypeRole:            "roles",
	resource.TypeRTSPCamera:      devicesFolder,
	resource.TypeScale:           "scales",
	resource.TypeSchematic:       "schematics",
	resource.TypeSchematicSymbol: "symbols",
	resource.TypeSecret:          "secrets",
	resource.TypeSerialPort:      devicesFolder,
	resource.TypeSiftEnvironment: devicesFolder,
	resource.TypeTable:           "tables",
	resource.TypeTask:            "tasks",
	resource.TypeTCPServer:       devicesFolder,
	resource.TypeTextStyle:       "text-styles",
	resource.TypeUDPSocket:       devicesFolder,
	resource.TypeVideo:           "videos",
	resource.TypeWebsocketServer: devicesFolder,
}

const (
	// projectsFolder is the folder of a tree that holds a folder for each project.
	projectsFolder = "projects"
	// projectFilename is the name of the file in the folder of a project that holds
	// the project.
	projectFilename = "project.json"
	fileExtension   = ".json"
)

// TreeFile is one file of a tree.
type TreeFile struct {
	// Path is the path of the file from the root of the tree, with slashes, such as
	// "colors/status/colors.json".
	Path string
	// Envelope is the content of the file, unless Text holds it.
	Envelope imex.Envelope
	// Text is the content of a file that is not JSON, such as the source of an Arc
	// program, or nil. The JSON file with the same name holds the rest of the record.
	Text *string
	// Records are the records that the file holds, in its order. The file of a folder
	// holds the retention rule of the folder, or none.
	Records []resource.ID
	// Folders are the folders above the file that hold its records, from the top down.
	// Only Applier.Export sets them.
	Folders []resource.ID
	// Unnamed are the links that the file leaves out.
	Unnamed []Unnamed
	// HiddenLink reports whether the file links to a record that readable refuses, or
	// to one in a folder that it refuses. Only Applier.Export sets it.
	HiddenLink bool
}

// Content returns the bytes of f on disk, as text. JSON is indented, and ends in a
// newline. The same record always gives the same content.
func (f TreeFile) Content() (string, error) {
	if f.Text != nil {
		return *f.Text, nil
	}
	text, err := encode(f.Envelope)
	if err != nil {
		return "", err
	}
	return text + "\n", nil
}

// Unnamed is a link that a file leaves out, since no path names its record alone.
type Unnamed struct {
	// Record is the record that holds the link.
	Record resource.ID
	// Path is the path of the link in the file of Record.
	Path []string
	// Target is the record that the link names.
	Target resource.ID
	// Name is the name of Target. It is empty when the Core has no such record, and
	// when the subject cannot retrieve it.
	Name string
}

// Tree writes the files of a tree for the records of one project, or for the global
// records. It is not safe for concurrent use.
type Tree struct {
	export *Export
	recs   *records
	// named takes each record that a file names. Nil keeps none.
	named set.Set[resource.ID]
	// only are the records that Files writes. Nil means all of them.
	only set.Set[resource.ID]
	// ruled makes Files also write the file of a folder with a retention rule and no
	// channel. An import refuses such a tree.
	ruled bool
}

// NewTree returns a Tree for the records of project in snap, or for the global records
// when project is zero. No link of a file names a record that readable refuses. Nil
// accepts every record.
func NewTree(
	ctx context.Context,
	registry *imex.Service,
	channels *channel.Service,
	resources *resource.Service,
	snap gorp.Snapshot,
	readable func(resource.ID) bool,
	project resource.ID,
) *Tree {
	return &Tree{
		export: NewExport(ctx, registry, channels, snap, readable),
		recs:   newRecords(ctx, snap, resources, readable, project),
	}
}

// Files returns the files of the records of types, sorted by path. A file holds no key
// of its record, and names each other record by its path. A record that the Core or the
// Driver keeps, such as a built-in role, has no file. The same records always give the
// same files, and the path of a file does not depend on types. Files also writes a
// record that the subject cannot read, so the caller refuses a file with one in
// Records. It returns query.ErrNotFound when the project does not exist.
func (t *Tree) Files(types ...resource.Type) ([]TreeFile, error) {
	root, err := t.root()
	if err != nil {
		return nil, err
	}
	asked, listed := set.New(types...), set.New(types...)
	if slices.ContainsFunc(types, resource.IsDevice) {
		// The files of every type of device share one folder, so the name of each one
		// depends on the devices of the other types.
		listed.Add(resource.DeviceTypes()...)
	}
	tops := make(map[string]*treeFolder)
	for typ := range listed {
		name, ok := typeFolders[typ]
		if !ok {
			return nil, errors.Newf("a tree has no folder for records of type %q", typ)
		}
		all, err := t.recs.of(typ)
		if err != nil {
			return nil, err
		}
		top, ok := tops[name]
		if !ok {
			top = new(treeFolder)
			tops[name] = top
		}
		for _, rec := range all {
			if rec.project == t.recs.project &&
				(t.only == nil || t.only.Contains(rec.ID)) {
				top.add(rec)
			}
		}
		if t.ruled && typ == resource.TypeChannel {
			if err = t.openRuled(top); err != nil {
				return nil, err
			}
		}
	}
	var files []TreeFile
	for name, top := range tops {
		written, err := t.write(path.Join(root, name), top, asked)
		if err != nil {
			return nil, err
		}
		if written, err = t.withTexts(written); err != nil {
			return nil, err
		}
		files = append(files, written...)
	}
	sortFiles(files)
	return files, nil
}

func sortFiles(files []TreeFile) {
	slices.SortFunc(files, func(a, b TreeFile) int {
		return cmp.Compare(a.Path, b.Path)
	})
}

// withTexts returns files with each text that belongs in a file of its own
// (imex.Format.Text) in one. No two files of one type share a name, so no two of the
// new files do.
func (t *Tree) withTexts(files []TreeFile) ([]TreeFile, error) {
	out := make([]TreeFile, 0, len(files))
	for _, f := range files {
		if path.Base(f.Path) == imex.FolderFilename {
			out = append(out, f)
			continue
		}
		format, err := t.export.imex.Format(f.Envelope)
		if err != nil {
			return nil, err
		}
		if format.Text == (imex.TextFile{}) {
			out = append(out, f)
			continue
		}
		rest, text, ok, err := f.Envelope.TakeText(format.Text)
		if err != nil {
			return nil, err
		}
		f.Envelope = rest
		out = append(out, f)
		if ok {
			out = append(out, TreeFile{
				Path: strings.TrimSuffix(f.Path, fileExtension) +
					format.Text.Extension,
				Text:    &text,
				Records: f.Records,
			})
		}
	}
	return out, nil
}

// Header returns the file that a person reads first: the file of the project, or for
// the global records the file with the format of the tree. It holds no record that an
// import writes by itself. It returns query.ErrNotFound when the project does not
// exist.
func (t *Tree) Header() (TreeFile, error) {
	if t.recs.project.IsZero() {
		env, err := imex.TreeFormat()
		if err != nil {
			return TreeFile{}, err
		}
		return TreeFile{Path: imex.FormatFilename, Envelope: env}, nil
	}
	root, err := t.root()
	if err != nil {
		return TreeFile{}, err
	}
	p, _, err := t.recs.get(t.recs.project)
	if err != nil {
		return TreeFile{}, err
	}
	env, err := projectFile(p.Name)
	if err != nil {
		return TreeFile{}, err
	}
	f := TreeFile{
		Path: path.Join(root, projectFilename), Records: []resource.ID{p.ID},
	}
	if f.Envelope, err = t.joinRule(&f, f.Path, p.ID, env); err != nil {
		return TreeFile{}, err
	}
	return f, nil
}

// projectFile returns the file of the project with name.
func projectFile(name string) (imex.Envelope, error) {
	env := imex.Envelope{
		Version: projectversions.Latest,
		Type:    string(resource.TypeProject),
		Name:    name,
	}
	if err := env.Encode(struct{}{}); err != nil {
		return imex.Envelope{}, err
	}
	return env.Freeze()
}

// root returns the path of the folder that holds the files of the project, or "" for
// the global records.
func (t *Tree) root() (string, error) {
	if t.recs.project.IsZero() {
		return "", nil
	}
	all, err := t.recs.of(resource.TypeProject)
	if err != nil {
		return "", err
	}
	projects := make([]resource.Resource, len(all))
	for i, p := range all {
		projects[i] = p.Resource
	}
	imex.SortResources(projects)
	claims := imex.NewClaims()
	for _, p := range projects {
		name, err := claims.Folder(p.Name)
		if err != nil {
			return "", err
		}
		if p.ID == t.recs.project {
			return path.Join(projectsFolder, name), nil
		}
	}
	return "", errors.Wrapf(query.ErrNotFound, "%s", t.recs.project)
}

// treeFolder is a folder of a tree with what it holds.
type treeFolder struct {
	records []resource.Resource
	// folders are the folders in the folder. below holds the content of each one.
	folders []resource.Resource
	below   map[resource.ID]*treeFolder
}

// add puts rec in the folder below f that holds it.
func (f *treeFolder) add(rec record) {
	in := f.open(rec.folders)
	in.records = append(in.records, rec.Resource)
}

// open returns the last of folders, each of which is in the one before it, with the
// first in f. It adds those that f lacks.
func (f *treeFolder) open(folders []resource.Resource) *treeFolder {
	for _, in := range folders {
		next, ok := f.below[in.ID]
		if !ok {
			if f.below == nil {
				f.below = make(map[resource.ID]*treeFolder)
			}
			next = new(treeFolder)
			f.below[in.ID] = next
			f.folders = append(f.folders, in)
		}
		f = next
	}
	return f
}

// write returns the files of the records of the asked types in f and in each folder
// below it. at is the path of f.
func (t *Tree) write(
	at string,
	f *treeFolder,
	asked set.Set[resource.Type],
) ([]TreeFile, error) {
	files, taken, err := t.writeRecords(at, f.records, asked)
	if err != nil {
		return nil, err
	}
	imex.SortResources(f.folders)
	for _, in := range f.folders {
		name, err := taken.Folder(in.Name)
		if err != nil {
			return nil, err
		}
		below := path.Join(at, name)
		own, err := t.folderFile(below, in)
		if err != nil {
			return nil, err
		}
		written, err := t.write(below, f.below[in.ID], asked)
		if err != nil {
			return nil, err
		}
		if len(own.Records) > 0 || (name != in.Name && len(written) > 0) {
			files = append(files, own)
		}
		files = append(files, written...)
	}
	return files, nil
}

// folderFile returns the file of the folder in, at the path at. A tree needs it only
// for a folder with a retention rule, or with another name than its path.
func (t *Tree) folderFile(at string, in resource.Resource) (TreeFile, error) {
	f := TreeFile{Path: path.Join(at, imex.FolderFilename)}
	env, err := imex.Folder(in.Name)
	if err != nil {
		return TreeFile{}, err
	}
	if f.Envelope, err = t.joinRule(&f, f.Path, in.ID, env); err != nil {
		return TreeFile{}, err
	}
	return f, nil
}

// writeRecords returns the files of recs, the records of the folder at the path at, and
// the names that they take there: one file for each record, or one file with a list of
// all of them. A device of a type that is not asked takes its name and gets no file.
func (t *Tree) writeRecords(
	at string,
	recs []resource.Resource,
	asked set.Set[resource.Type],
) ([]TreeFile, *imex.Claims, error) {
	var (
		files  = make([]TreeFile, 0, len(recs))
		taken  = imex.NewClaims(imex.FolderFilename)
		list   string
		packed TreeFile
		envs   []imex.Envelope
	)
	imex.SortResources(recs)
	for _, r := range recs {
		if !asked.Contains(r.ID.Type) {
			if _, err := taken.File(r.Name, fileExtension); err != nil {
				return nil, nil, err
			}
			continue
		}
		env, format, unnamed, err := t.file(r.ID)
		if err != nil {
			return nil, nil, err
		}
		if format.List != "" {
			if list == "" {
				list = format.List
				name, err := taken.File(list, fileExtension)
				if err != nil {
					return nil, nil, err
				}
				packed.Path = path.Join(at, name)
			}
			packed.Records = append(packed.Records, r.ID)
			packed.Unnamed = append(packed.Unnamed, unnamed...)
			if env, err = t.joinAll(&packed, r.ID, env, format.Part); err != nil {
				return nil, nil, err
			}
			envs = append(envs, env)
			continue
		}
		name, err := taken.File(r.Name, fileExtension)
		if err != nil {
			return nil, nil, err
		}
		files = append(files, TreeFile{
			Path:     path.Join(at, name),
			Envelope: env,
			Records:  []resource.ID{r.ID},
			Unnamed:  unnamed,
		})
	}
	if len(envs) == 0 {
		return files, taken, nil
	}
	var err error
	if packed.Envelope, err = imex.Pack(list, envs); err != nil {
		return nil, nil, err
	}
	return append(files, packed), taken, nil
}

// joinAll returns env, the entry of the record id in the list of packed, with the files
// of its part and its retention rule in it. A nil part is for a type with none.
func (t *Tree) joinAll(
	packed *TreeFile,
	id resource.ID,
	env imex.Envelope,
	part *imex.Part,
) (imex.Envelope, error) {
	at := packed.Path + "#" + env.Name
	if part != nil {
		var err error
		if env, err = t.joinPart(packed, id, env, *part); err != nil {
			return imex.Envelope{}, err
		}
	}
	return t.joinRule(packed, at, id, env)
}

// joinPart returns env, the file of the record id, with the file of its part in it, and
// adds the part to packed. It returns env when the record has no part.
func (t *Tree) joinPart(
	packed *TreeFile,
	id resource.ID,
	env imex.Envelope,
	part imex.Part,
) (imex.Envelope, error) {
	rec, _, err := t.recs.get(id)
	if err != nil {
		return imex.Envelope{}, err
	}
	partID, ok, err := t.recs.at(part.Type, rec.folder(), rec.Name)
	if err != nil {
		return imex.Envelope{}, err
	}
	if !ok {
		return env, nil
	}
	file, _, unnamed, err := t.file(partID)
	if err != nil {
		return imex.Envelope{}, err
	}
	packed.Records = append(packed.Records, partID)
	packed.Unnamed = append(packed.Unnamed, unnamed...)
	return part.Join(env, file)
}

// file returns the file of the record id, with its format and the links that it leaves
// out.
func (t *Tree) file(
	id resource.ID,
) (imex.Envelope, imex.Format, []Unnamed, error) {
	env, err := t.export.Export(id)
	if err != nil {
		return imex.Envelope{}, imex.Format{}, nil, err
	}
	format, err := t.export.imex.Format(env)
	if err != nil {
		return imex.Envelope{}, imex.Format{}, nil, err
	}
	if env, err = env.WithoutFields(format.Carried...); err != nil {
		return imex.Envelope{}, imex.Format{}, nil, err
	}
	var unnamed []Unnamed
	if env, err = env.MapLinks(recordLinks(format), func(
		l imex.Link,
		at []string,
		from imex.Name,
	) (imex.Name, bool, error) {
		if from == (imex.Name{}) {
			return from, true, nil
		}
		to, err := t.recs.nameOf(l, from.Text)
		if err != nil {
			return imex.Name{}, false, err
		}
		if to != (imex.Name{}) {
			if t.named != nil {
				t.named.Add(resource.ID{Type: l.Type, Key: from.Text})
			}
			return to, true, nil
		}
		target := resource.ID{Type: l.Type, Key: from.Text}
		name, err := t.recs.shownName(target)
		if err != nil {
			return imex.Name{}, false, err
		}
		unnamed = append(unnamed, Unnamed{
			Record: id, Path: at, Target: target, Name: name,
		})
		return imex.Name{}, false, nil
	}); err != nil {
		return imex.Envelope{}, imex.Format{}, nil, err
	}
	for shipped, key := range format.Builtins {
		if key != id.Key {
			continue
		}
		if env, err = env.WithField(imex.BuiltinField, shipped); err != nil {
			return imex.Envelope{}, imex.Format{}, nil, err
		}
	}
	return env, format, unnamed, nil
}
