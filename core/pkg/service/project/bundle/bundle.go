// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package bundle exports a project as a tree of files, and imports one as a new
// project.
package bundle

import (
	"context"
	"maps"
	"path"
	"slices"
	"strings"
	"uuid"

	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/imex/session"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	"github.com/synnaxlabs/synnax/pkg/service/panel"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/project/versions/legacy"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/retention"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/encoding/json"
	"github.com/synnaxlabs/x/encoding/zip"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/filename"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/validate"
)

// Config is the configuration for creating a Service.
type Config struct {
	// Resource names the members of a bundle.
	//
	// [REQUIRED]
	Resource *resource.Service
	// Project stores the projects bundles hold.
	//
	// [REQUIRED]
	Project *project.Service
	// Group stores the groups that become bundle directories.
	//
	// [REQUIRED]
	Group *group.Service
	// Panel stores the panels a bundle holds.
	//
	// [REQUIRED]
	Panel *panel.Service
	// ImEx is the leaf import/export registry member documents go through.
	//
	// [REQUIRED]
	ImEx *imex.Service
	// Retention stores the retention rules of an imported project.
	//
	// [REQUIRED]
	Retention *retention.Service
	// Channel writes the channel links of exported members as paths and resolves the
	// paths of imported members.
	//
	// [REQUIRED]
	Channel *channel.Service
	// Calculation finds the order in which an import makes the calculations.
	//
	// [REQUIRED]
	Calculation *calculation.Service
	// Arc stores the Arc folders of an imported project.
	//
	// [REQUIRED]
	Arc *arc.Service
	// Task finds the tasks of this Core that start with the Driver.
	//
	// [REQUIRED]
	Task *task.Service
	// Rack finds the racks for the devices of an imported project.
	//
	// [REQUIRED]
	Rack *rack.Service
	// Status stores what an import could not match.
	//
	// [REQUIRED]
	Status *status.Service
	// DB holds the channels that Decode resolves paths against, in one snapshot.
	//
	// [REQUIRED]
	DB *gorp.DB
	// Instrumentation is used for logging, tracing, and metrics.
	//
	// [OPTIONAL]
	alamos.Instrumentation
}

var _ config.Config[Config] = Config{}

// Override implements config.Config.
func (c Config) Override(other Config) Config {
	c.Resource = override.Nil(c.Resource, other.Resource)
	c.Project = override.Nil(c.Project, other.Project)
	c.Group = override.Nil(c.Group, other.Group)
	c.Panel = override.Nil(c.Panel, other.Panel)
	c.ImEx = override.Nil(c.ImEx, other.ImEx)
	c.Retention = override.Nil(c.Retention, other.Retention)
	c.Channel = override.Nil(c.Channel, other.Channel)
	c.Calculation = override.Nil(c.Calculation, other.Calculation)
	c.Arc = override.Nil(c.Arc, other.Arc)
	c.Task = override.Nil(c.Task, other.Task)
	c.Rack = override.Nil(c.Rack, other.Rack)
	c.Status = override.Nil(c.Status, other.Status)
	c.DB = override.Nil(c.DB, other.DB)
	c.Instrumentation = override.Zero(c.Instrumentation, other.Instrumentation)
	return c
}

// Validate implements config.Config.
func (c Config) Validate() error {
	v := validate.New()
	v.NotNil("resource", c.Resource)
	v.NotNil("project", c.Project)
	v.NotNil("group", c.Group)
	v.NotNil("panel", c.Panel)
	v.NotNil("imex", c.ImEx)
	v.NotNil("retention", c.Retention)
	v.NotNil("channel", c.Channel)
	v.NotNil("calculation", c.Calculation)
	v.NotNil("arc", c.Arc)
	v.NotNil("task", c.Task)
	v.NotNil("rack", c.Rack)
	v.NotNil("status", c.Status)
	v.NotNil("db", c.DB)
	return v.Error()
}

// Service exports projects as files, and imports such files.
type Service struct {
	cfg    Config
	copier *session.Copier
}

// NewService returns a Service built from the configs, each overriding the one before.
func NewService(cfgs ...Config) (*Service, error) {
	cfg, err := config.New(Config{}, cfgs...)
	if err != nil {
		return nil, err
	}
	copier, err := session.NewCopier(session.CopierConfig{
		ImEx:        cfg.ImEx,
		Retention:   cfg.Retention,
		Channel:     cfg.Channel,
		Calculation: cfg.Calculation,
		Resource:    cfg.Resource,
		Project:     cfg.Project,
		Group:       cfg.Group,
		Arc:         cfg.Arc,
		Task:        cfg.Task,
		Rack:        cfg.Rack,
	})
	if err != nil {
		return nil, err
	}
	return &Service{cfg: cfg, copier: copier}, nil
}

const (
	manifestVersion = 1
	manifestType    = "project"
)

// Export returns the files of a copy of the project with key as snap holds it. The
// files are a tree of that project with each global record that it uses, and Decode
// reads them. Export returns a resource.DeniedError when readable refuses a record or a
// folder that the files show, or another record that the read of one needs, such as a
// channel of a calculation. A channel link to a channel that readable refuses keeps its
// key in a file. A file leaves out and lists each other link that no path can name,
// such as the tab of a panel with a record of another project. Export returns
// query.ErrNotFound if no project has key.
func (s *Service) Export(
	ctx context.Context,
	snap gorp.Snapshot,
	key project.Key,
	readable func(resource.ID) bool,
) ([]session.TreeFile, error) {
	files, records, err := s.copier.Export(ctx, snap, key, readable)
	if err != nil {
		return nil, err
	}
	if err = s.cfg.Resource.Refuse(ctx, snap, readable, records); err != nil {
		return nil, err
	}
	return files, nil
}

// Bundle is the exported project that Decode read, ready for Import.
type Bundle struct {
	// RenameIfTaken gives the project that Import creates a free name, such as
	// "Stand 4 (1)", when another project holds its name.
	RenameIfTaken bool
	// Token is the token of the plan that the caller saw. Empty skips the check. Plan
	// ignores it.
	Token string
	// files are the files of the archive, file is its name, and picks are the picks for
	// its devices. They go into the token.
	files zip.Files
	file  string
	picks []impact.CopyPick
	// name names the project that Import creates.
	name string
	// members are the members of a version 1 bundle.
	members []importMember
	// layout is the LAYOUT.json of a legacy (version 0) bundle, and nil for a version 1
	// bundle.
	layout []byte
	// legacyMembers are the members of a legacy bundle.
	legacyMembers []legacyMember
	// keyLinks are the links that the members hold by channel key.
	keyLinks []session.KeyLink
	// tree is the tree of a project, and nil for the other formats.
	tree *session.ProjectFiles
	// readable reports whether the importer can retrieve a record.
	readable func(resource.ID) bool
	// allows is the imex.ImportOptions.Allows of the import of each member.
	allows func(access.Action, resource.ID) bool
}

type legacyMember struct {
	path string
	// layoutKey is the key mosaic tabs reference the member by.
	layoutKey string
	// env is the member's decoded envelope.
	env   imex.Envelope
	write imex.Write
}

// Decode reads the bundle in files and migrates each member, except panels, to its
// current shape. The manifest, or the extension-stripped filename, names the project. A
// root LAYOUT.json with no manifest is the legacy (version 0) format. A synnax.json at
// the root with neither is a tree of one project, whose links Import resolves. A
// channel path of a bundle resolves only through the groups and channels that readable
// allows. Invalid bundles return validation errors naming the offending file, and paths
// that match no such channel return one validation error that lists every such path.
// Decode migrates the members and resolves every channel path against one snapshot of
// the DB, which waits for each open transaction and holds off each new one until Decode
// returns, so a caller runs Decode before its own transaction. Decode stops between
// members once ctx ends, and returns the error of ctx. The Import of the bundle takes
// allows as the imex.ImportOptions.Allows of each member.
func (s *Service) Decode(
	ctx context.Context,
	files zip.Files,
	file string,
	readable func(resource.ID) bool,
	allows func(access.Action, resource.ID) bool,
) (Bundle, error) {
	return s.DecodePicked(ctx, files, file, nil, readable, allows)
}

// DecodePicked decodes files as Decode does, with picks for the files of the devices of
// a tree. The import leaves out a device with no pick. An older bundle holds no device,
// so DecodePicked returns a validation error for picks for one.
func (s *Service) DecodePicked(
	ctx context.Context,
	files zip.Files,
	file string,
	picks []impact.CopyPick,
	readable func(resource.ID) bool,
	allows func(access.Action, resource.ID) bool,
) (Bundle, error) {
	b, err := s.read(ctx, files, file, picks)
	if err != nil {
		return Bundle{}, err
	}
	if b.tree == nil && len(picks) > 0 {
		return Bundle{}, errors.Wrap(
			validate.ErrValidation, "the archive holds no device to pick for",
		)
	}
	b.files, b.file, b.picks = files, file, picks
	b.readable, b.allows = readable, allows
	if err := s.cfg.DB.WithSnapshot(ctx, func(snap gorp.Snapshot) error {
		return s.decodeMembers(ctx, snap, &b, readable)
	}); err != nil {
		return Bundle{}, err
	}
	return b, nil
}

// read reads the manifest or the legacy layout of the bundle in files, and the envelope
// of each member, with no read of the DB.
func (s *Service) read(
	ctx context.Context,
	files zip.Files,
	file string,
	picks []impact.CopyPick,
) (Bundle, error) {
	manifestFilename := imex.ManifestBaseName + json.Codec.Extension()
	manifestData, ok := files[manifestFilename]
	if !ok {
		layout, ok := files[legacy.LayoutFilename]
		// A member of an older format can have the name "synnax" and take this path.
		if _, isTree := files[imex.FormatFilename]; isTree && !ok {
			return s.readTree(ctx, files, picks)
		}
		if !ok {
			return Bundle{}, errors.Wrapf(
				validate.ErrValidation, "bundle holds no %s", imex.FormatFilename,
			)
		}
		members, err := legacy.Members(layout, files)
		if err != nil {
			return Bundle{}, err
		}
		b := Bundle{
			name:          strings.TrimSpace(filename.Stem(file)),
			layout:        layout,
			legacyMembers: make([]legacyMember, len(members)),
		}
		for i, m := range members {
			b.legacyMembers[i] = legacyMember{
				path:      m.Path,
				layoutKey: m.LayoutKey,
				env:       m.Env,
			}
		}
		return b, nil
	}
	manifest, err := decodeManifest(manifestData, manifestFilename)
	if err != nil {
		return Bundle{}, err
	}
	name := lo.CoalesceOrEmpty(
		strings.TrimSpace(manifest.Name),
		strings.TrimSpace(filename.Stem(file)),
	)
	members, err := s.bundleMembers(files)
	if err != nil {
		return Bundle{}, err
	}
	return Bundle{name: name, members: members}, nil
}

// decodeMembers migrates each member of b, except panels, with its channel paths
// resolved against snap. The import makes a new project, which holds no channel yet, so
// each path names a global channel. It must not open a transaction, write, or call
// gorp.DB.WithSnapshot, since each deadlocks inside the snapshot.
func (s *Service) decodeMembers(
	ctx context.Context,
	snap gorp.Snapshot,
	b *Bundle,
	readable func(resource.ID) bool,
) error {
	imp := session.NewImport(
		ctx, s.cfg.ImEx, s.cfg.Channel, snap, uuid.Nil(), readable,
	)
	imp.DropNew()
	for i, m := range b.legacyMembers {
		if err := ctx.Err(); err != nil {
			return err
		}
		write, err := imp.Decode(m.env, m.path)
		if err != nil {
			return errors.Wrapf(err, "%q", m.path)
		}
		b.legacyMembers[i].write = write
	}
	for i, m := range b.members {
		if m.env.Type == string(resource.TypePanel) {
			continue
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		write, err := imp.Decode(m.env, m.path)
		if err != nil {
			return errors.Wrapf(err, "%q", m.path)
		}
		b.members[i].write = write
	}
	if err := imp.Err(); err != nil {
		return err
	}
	var err error
	b.keyLinks, err = imp.KeyLinks()
	return err
}

// Import creates a fresh project from b on tx: directories become groups, members
// import through the leaf registry, and panels are recreated at the project top with
// their resource tabs resolved to the minted IDs. A group or member whose name is taken
// gets a free one, but a taken Arc name is an error. A tree also makes the tasks, the
// Arcs, and each global item that is not on this Core. Its Arcs get no task, so none
// can start before a person deploys it. Import stores a status that lists each link of
// a tree that it left empty, one that lists each Arc to deploy, and one that lists each
// task that starts with the Driver, or whose auto start it turned off. A tree makes
// only the devices that a person picked, and a status lists each other one. For every
// format, Import stores one that lists each link that a file of b holds by channel key.
// Import fails with an impact.PlanChangedError when the token of b is not that of its
// plan.
func (s *Service) Import(
	ctx context.Context,
	tx gorp.Tx,
	b Bundle,
) (project.Project, error) {
	if b.tree != nil {
		return s.importTree(ctx, tx, b)
	}
	if err := b.checkToken(nil); err != nil {
		return project.Project{}, err
	}
	create := s.importMembers
	if b.layout != nil {
		create = s.importLegacy
	}
	proj, err := create(ctx, tx, b)
	if err != nil {
		return project.Project{}, err
	}
	if err = session.ReportKeyLinks(
		ctx,
		tx,
		imex.ImportOptions{Allows: b.allows},
		s.cfg.Status,
		s.cfg.Resource,
		s.cfg.Instrumentation,
		proj.ResourceID(),
		b.keyLinks,
	); err != nil {
		return project.Project{}, err
	}
	return proj, nil
}

// importMembers recreates a project from the members of a bundle with a manifest.
func (s *Service) importMembers(
	ctx context.Context,
	tx gorp.Tx,
	b Bundle,
) (project.Project, error) {
	proj := project.Project{Name: b.name}
	if err := s.cfg.Project.NewWriter(tx).
		WithRenameIfTaken(b.RenameIfTaken).
		Create(ctx, &proj); err != nil {
		return project.Project{}, err
	}
	projID := project.ResourceID(proj.Key)
	groups, err := s.createGroups(ctx, tx, projID, b.members)
	if err != nil {
		return project.Project{}, err
	}
	refs := make(map[string]resource.ID, len(b.members))
	for _, m := range b.members {
		if m.env.Type == string(resource.TypePanel) {
			continue
		}
		id, err := m.write(ctx, tx, imex.ImportOptions{
			Parent: projID,
			Group:  groups[path.Dir(m.path)],
			Allows: b.allows,
			// Files of one folder can hold records with one name: v0.62 allowed that.
			RenameIfTaken: true,
		})
		if err != nil {
			return project.Project{}, errors.Wrapf(err, "%q", m.path)
		}
		refs[m.path] = id
	}
	panelWriter := s.cfg.Panel.NewWriter(tx).WithRenameIfTaken(true)
	for _, m := range b.members {
		if m.env.Type != string(resource.TypePanel) {
			continue
		}
		p, err := panel.DecodeBundle(ctx, m.env, refs)
		if err != nil {
			return project.Project{}, errors.Wrapf(err, "%q", m.path)
		}
		p.Name = lo.CoalesceOrEmpty(
			strings.TrimSpace(p.Name),
			strings.TrimSpace(filename.Stem(m.path)),
		)
		if err = s.cfg.Panel.DropDangling(ctx, tx, &p); err != nil {
			return project.Project{}, errors.Wrapf(err, "%q", m.path)
		}
		p.Project = &proj.Key
		if err = panelWriter.Create(ctx, &p); err != nil {
			return project.Project{}, errors.Wrapf(err, "%q", m.path)
		}
	}
	return proj, nil
}

// importLegacy recreates a legacy (version 0) project directory: the documents its
// layout records reference, then each window's mosaic tiling as a panel of resource
// tabs.
func (s *Service) importLegacy(
	ctx context.Context,
	tx gorp.Tx,
	b Bundle,
) (project.Project, error) {
	proj := project.Project{Name: b.name}
	if err := s.cfg.Project.NewWriter(tx).
		WithRenameIfTaken(b.RenameIfTaken).
		Create(ctx, &proj); err != nil {
		return project.Project{}, err
	}
	projID := project.ResourceID(proj.Key)
	refs := make(map[string]resource.ID, len(b.legacyMembers))
	for _, m := range b.legacyMembers {
		id, err := m.write(ctx, tx, imex.ImportOptions{
			Parent:        projID,
			Allows:        b.allows,
			RenameIfTaken: true,
		})
		if err != nil {
			return project.Project{}, errors.Wrapf(err, "%q", m.path)
		}
		refs[m.layoutKey] = id
	}
	if err := legacy.CreatePanels(
		ctx, tx, s.cfg.Panel, proj.Key, b.layout, refs,
	); err != nil {
		return project.Project{}, err
	}
	return proj, nil
}

type importMember struct {
	path string
	// env is the member's decoded envelope, its type resolved to a registration type.
	env imex.Envelope
	// write persists the member, and is nil for a panel.
	write imex.Write
}

// decodeManifest reads and guards the bundle manifest: the type must be "project" and
// the version exactly the current one, since version 0 wrote no manifest.
func decodeManifest(data []byte, file string) (imex.Manifest, error) {
	var manifest imex.Manifest
	if err := imex.Codec.Decode(data, &manifest); err != nil {
		return imex.Manifest{}, errors.Wrapf(err, "%q", file)
	}
	if manifest.Type != manifestType {
		return imex.Manifest{}, errors.Wrapf(
			validate.ErrValidation,
			"bundle is a %q, not a %s", manifest.Type, manifestType,
		)
	}
	if manifest.Version > manifestVersion {
		return imex.Manifest{}, imex.NewErrUnsupportedVersion(
			manifestType, imex.Version(manifest.Version), manifestVersion,
		)
	}
	if manifest.Version != manifestVersion {
		return imex.Manifest{}, errors.Wrapf(
			validate.ErrValidation,
			"unsupported manifest version %d", manifest.Version,
		)
	}
	return manifest, nil
}

// bundleMembers enumerates and decodes a version 1 bundle's members — every JSON file
// under the root except the manifest — in sorted path order.
func (s *Service) bundleMembers(files zip.Files) ([]importMember, error) {
	var (
		ext            = json.Codec.Extension()
		foldedManifest = filename.Fold(imex.ManifestBaseName + ext)
		foldedExt      = filename.Fold(ext)
		paths          = make([]string, 0, len(files))
	)
	for path := range files {
		folded := filename.Fold(path)
		if folded == foldedManifest || !strings.HasSuffix(folded, foldedExt) {
			continue
		}
		paths = append(paths, path)
	}
	slices.Sort(paths)
	if err := validateMemberPaths(paths); err != nil {
		return nil, err
	}
	members := make([]importMember, 0, len(paths))
	for _, path := range paths {
		var env imex.Envelope
		if err := imex.Codec.Decode(files[path], &env); err != nil {
			return nil, errors.Wrapf(err, "%q", path)
		}
		if env.Type != string(resource.TypePanel) {
			typ, err := s.cfg.ImEx.ResolveType(env)
			if err != nil {
				return nil, errors.Wrapf(err, "%q", path)
			}
			env.Type = typ
		}
		members = append(members, importMember{path: path, env: env})
	}
	return members, nil
}

// validateMemberPaths rejects two names in one directory that compare equal
// case-folded, which collide when the Console extracts a bundle onto a case-insensitive
// filesystem. File and directory names share the namespace.
func validateMemberPaths(paths []string) error {
	type segment struct {
		path string
		name string
		dir  bool
	}
	claimed := map[string]segment{}
	for _, path := range paths {
		var (
			segs   = strings.Split(path, "/")
			prefix = ""
		)
		for i, seg := range segs {
			var (
				isDir = i < len(segs)-1
				key   = prefix + "\x00" + filename.Fold(seg)
			)
			prev, ok := claimed[key]
			if !ok {
				claimed[key] = segment{path: path, name: seg, dir: isDir}
			} else if !prev.dir || !isDir || prev.name != seg {
				return errors.Wrapf(
					validate.ErrValidation,
					"members %q and %q have the same filename; rename one and import again",
					prev.path,
					path,
				)
			}
			prefix += filename.Fold(seg) + "/"
		}
	}
	return nil
}

// createGroups recreates each bundle directory that holds a member other than a panel
// as a group, outer before inner, and returns each directory's group key keyed by path.
// The bundle root (".") has no group, and a panel sits in no group.
func (s *Service) createGroups(
	ctx context.Context,
	tx gorp.Tx,
	projID resource.ID,
	members []importMember,
) (map[string]*group.Key, error) {
	dirs := set.New[string]()
	for _, m := range members {
		if m.env.Type == string(resource.TypePanel) {
			continue
		}
		for dir := path.Dir(m.path); dir != "."; dir = path.Dir(dir) {
			dirs.Add(dir)
		}
	}
	var (
		groups = map[string]*group.Key{".": nil}
		writer = s.cfg.Group.NewWriter(tx).WithRenameIfTaken(true)
	)
	for _, dir := range slices.Sorted(maps.Keys(dirs)) {
		parent := projID
		if outer := groups[path.Dir(dir)]; outer != nil {
			parent = group.ResourceID(*outer)
		}
		g := group.Group{
			Name: lo.CoalesceOrEmpty(
				strings.TrimSpace(path.Base(dir)),
				"Unnamed group",
			),
			Parent: &parent,
		}
		if err := writer.Create(ctx, &g); err != nil {
			return nil, errors.Wrapf(err, "%q", dir)
		}
		groups[dir] = &g.Key
	}
	return groups, nil
}
