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
	"path"
	"slices"
	"strings"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	projectversions "github.com/synnaxlabs/synnax/pkg/service/project/versions"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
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
	resource.TypeSchematic:       "schematics",
	resource.TypeSchematicSymbol: "symbols",
	resource.TypeSecret:          "secrets",
	resource.TypeSerialPort:      devicesFolder,
	resource.TypeSiftEnvironment: devicesFolder,
	resource.TypeTable:           "tables",
	resource.TypeTask:            "tasks",
	resource.TypeTCPServer:       devicesFolder,
	resource.TypeUDPSocket:       devicesFolder,
	resource.TypeVideo:           "videos",
	resource.TypeWebsocketServer: devicesFolder,
}

// isDevice reports whether t is a type of device. The path of a device is its name
// alone, wherever it sits, because the folders of devices stand below racks, and no
// path names a rack.
func isDevice(t resource.Type) bool { return typeFolders[t] == devicesFolder }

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
	// Records are the records that the file holds, in its order. The file of the name
	// of a folder holds none.
	Records []resource.ID
	// Unnamed are the links that the file leaves out.
	Unnamed []Unnamed
}

// Unnamed is a link that a file leaves out, since no path names its record alone.
type Unnamed struct {
	// Record is the record that holds the link.
	Record resource.ID
	// Path is the path of the link in the file of Record.
	Path []string
	// Target is the record that the link names.
	Target resource.ID
}

// Tree writes the files of a tree for the records of one project, or for the global
// records. It is not safe for concurrent use.
type Tree struct {
	export *Export
	recs   *records
	wired  config.WiredFunc
}

// NewTree returns a Tree for the records of project in snap, or for the global records
// when project is zero. No link of a file names a record that readable refuses. Nil
// accepts every record. wired finds the channels that the file of a task leaves out,
// because the file of its device holds them, or is nil to leave none out. A file that
// leaves out a link to a device or an ICD keeps every channel, because an import needs
// both to find them.
func NewTree(
	ctx context.Context,
	registry *imex.Service,
	channels *channel.Service,
	resources *resource.Service,
	wired config.WiredFunc,
	snap gorp.Snapshot,
	readable func(resource.ID) bool,
	project resource.ID,
) *Tree {
	return &Tree{
		export: NewExport(ctx, registry, channels, snap, readable),
		recs:   newRecords(ctx, snap, resources, readable, project),
		wired:  wired,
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
	if slices.ContainsFunc(types, isDevice) {
		// The files of every type of device share one folder, so the name of each one
		// depends on the devices of the other types.
		for typ := range typeFolders {
			if isDevice(typ) {
				listed.Add(typ)
			}
		}
	}
	tops := make(map[string]*folder)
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
			top = new(folder)
			tops[name] = top
		}
		for _, rec := range all {
			if rec.project == t.recs.project {
				top.add(rec)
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
	slices.SortFunc(files, func(a, b TreeFile) int {
		return cmp.Compare(a.Path, b.Path)
	})
	return files, nil
}

// withTexts returns files with each text that belongs in a file of its own
// (imex.Format.Text) in one. No two files of one type share a name, so no two of the
// new files do.
func (t *Tree) withTexts(files []TreeFile) ([]TreeFile, error) {
	out := make([]TreeFile, 0, len(files))
	for _, f := range files {
		if len(f.Records) == 0 {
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
		return TreeFile{Path: imex.FormatFilename, Envelope: env}, err
	}
	root, err := t.root()
	if err != nil {
		return TreeFile{}, err
	}
	p, _, err := t.recs.get(t.recs.project)
	if err != nil {
		return TreeFile{}, err
	}
	env := imex.Envelope{
		Version: projectversions.Latest,
		Type:    string(resource.TypeProject),
		Name:    p.Name,
	}
	if err = env.Encode(struct{}{}); err != nil {
		return TreeFile{}, err
	}
	if env, err = env.Freeze(); err != nil {
		return TreeFile{}, err
	}
	return TreeFile{
		Path:     path.Join(root, projectFilename),
		Envelope: env,
		Records:  []resource.ID{p.ID},
	}, nil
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

// folder is a folder of a tree with what it holds.
type folder struct {
	records []resource.Resource
	// folders are the folders in the folder. below holds the content of each one.
	folders []resource.Resource
	below   map[resource.ID]*folder
}

// add puts rec in the folder below f that holds it.
func (f *folder) add(rec record) {
	for _, in := range rec.folders {
		next, ok := f.below[in.ID]
		if !ok {
			if f.below == nil {
				f.below = make(map[resource.ID]*folder)
			}
			next = new(folder)
			f.below[in.ID] = next
			f.folders = append(f.folders, in)
		}
		f = next
	}
	f.records = append(f.records, rec.Resource)
}

// write returns the files of the records of the asked types in f and in each folder
// below it. at is the path of f.
func (t *Tree) write(
	at string,
	f *folder,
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
		written, err := t.write(below, f.below[in.ID], asked)
		if err != nil {
			return nil, err
		}
		if name != in.Name && len(written) > 0 {
			env, err := imex.Folder(in.Name)
			if err != nil {
				return nil, err
			}
			files = append(files, TreeFile{
				Path: path.Join(below, imex.FolderFilename), Envelope: env,
			})
		}
		files = append(files, written...)
	}
	return files, nil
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
			list = format.List
			packed.Records = append(packed.Records, r.ID)
			packed.Unnamed = append(packed.Unnamed, unnamed...)
			if format.Part != nil {
				if env, err = t.joinPart(&packed, r.ID, env, *format.Part); err != nil {
					return nil, nil, err
				}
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
	name, err := taken.File(list, fileExtension)
	if err != nil {
		return nil, nil, err
	}
	packed.Path = path.Join(at, name)
	if packed.Envelope, err = imex.Pack(list, envs); err != nil {
		return nil, nil, err
	}
	return append(files, packed), taken, nil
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

// withoutWired returns env, the file of the record id, without the channels that the
// files of its devices hold.
func (t *Tree) withoutWired(
	id resource.ID,
	env imex.Envelope,
	format imex.Format,
) (imex.Envelope, error) {
	if t.wired == nil || id.Type != resource.TypeTask {
		return env, nil
	}
	key, err := resource.ParseUUIDKey(id)
	if err != nil {
		return imex.Envelope{}, err
	}
	slots, err := t.wired(t.export.ctx, t.export.snap, env.Type, key)
	if err != nil {
		return imex.Envelope{}, err
	}
	if len(slots) == 0 {
		return env, nil
	}
	wired := make(set.Set[string], len(slots))
	for _, s := range slots {
		wired.Add(strings.Join(s.Path, pathSeparator))
	}
	var links []imex.Link
	for _, l := range format.Links {
		if l.Type == resource.TypeChannel {
			links = append(links, l)
		}
	}
	return env.MapLinks(links, func(
		_ imex.Link,
		at []string,
		from imex.Name,
	) (imex.Name, bool, error) {
		return from, !wired.Contains(strings.Join(at, pathSeparator)), nil
	})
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
		if err != nil || to != (imex.Name{}) {
			return to, err == nil, err
		}
		unnamed = append(unnamed, Unnamed{
			Record: id,
			Path:   at,
			Target: resource.ID{Type: l.Type, Key: from.Text},
		})
		return imex.Name{}, false, nil
	}); err != nil {
		return imex.Envelope{}, imex.Format{}, nil, err
	}
	if len(unnamed) == 0 {
		if env, err = t.withoutWired(id, env, format); err != nil {
			return imex.Envelope{}, imex.Format{}, nil, err
		}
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
