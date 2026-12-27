// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package bundle exports a project and its members as a directory of files, and imports
// one back as a new project.
package bundle

import (
	"context"
	"maps"
	"path"
	"slices"
	"strings"
	"uuid"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/imex/session"
	"github.com/synnaxlabs/synnax/pkg/service/panel"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/project/versions/legacy"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/encoding"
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
	// Channel writes the channel links of exported members as paths and resolves the
	// paths of imported members.
	//
	// [REQUIRED]
	Channel *channel.Service
	// Arc stores the Arc directories of an imported project.
	//
	// [REQUIRED]
	Arc *arc.Service
	// Rack holds the racks that the task of an imported Arc can go to.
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
	c.Channel = override.Nil(c.Channel, other.Channel)
	c.Arc = override.Nil(c.Arc, other.Arc)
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
	v.NotNil("channel", c.Channel)
	v.NotNil("arc", c.Arc)
	v.NotNil("rack", c.Rack)
	v.NotNil("status", c.Status)
	v.NotNil("db", c.DB)
	return v.Error()
}

// Service exports and imports project bundles.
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
		ImEx:     cfg.ImEx,
		Channel:  cfg.Channel,
		Resource: cfg.Resource,
		Project:  cfg.Project,
		Group:    cfg.Group,
		Arc:      cfg.Arc,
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

// unreachedTypes are the resource types a bundle can hold that the walk over the
// project's members skips, so an export leaves out a task or an Arc of the project that
// no panel shows. A panel tab is the only way one enters a bundle, and an import leaves
// each where its importer put it rather than under the directory that held it.
var unreachedTypes = set.New(
	resource.TypeTask,
	resource.TypeArc,
)

// sharedTypes are the resource types that can also be Core-wide. A bundle leaves out
// the ones that the project holds: an import creates only folders of views, which
// cannot hold them.
var sharedTypes = set.New(
	resource.TypeColor,
	resource.TypeEnumeration,
	resource.TypeICD,
	resource.TypeSchematicSymbol,
)

// Export serializes the project identified by key, as snap holds it, and the groups and
// visualizations it holds as a bundle: one envelope per member document and panel,
// group children as directories, and a manifest naming the project at the root. It also
// returns the resource ID of every document, panel, and group that shaped the artifact,
// so a caller can enforce access on them. The encoder decides both the serialization
// and the extension every file takes. Each channel link holds the path of its channel,
// or the raw key of a channel that readable refuses or that sits in a group that
// readable refuses.
//
// A child that is a shared item, or that is not a panel, a group, or a type the leaf
// registry exports, is skipped, along with every panel tab that references it. The
// tasks and Arcs a panel's tabs reference export into the panel's directory, since the
// walk never reaches them otherwise. A group with no exported descendants is dropped.
// Two members of one directory that resolve to one filename, or a member claiming a
// reserved root filename, keep distinct names through a numeric suffix. It returns
// query.ErrNotFound if no project has key.
func (s *Service) Export(
	ctx context.Context,
	snap gorp.Snapshot,
	key project.Key,
	encoder encoding.FileEncoder,
	readable func(resource.ID) bool,
) (zip.Files, []resource.ID, error) {
	var proj project.Project
	if err := s.cfg.Project.NewRetrieve().
		Where(project.MatchKeys(key)).
		Entry(&proj).
		Exec(ctx, snap); err != nil {
		return nil, nil, err
	}
	w := &bundleWalk{
		svc:     s,
		snap:    snap,
		ext:     encoder.Extension(),
		visited: set.New[resource.ID](),
		refs:    map[resource.ID]string{},
	}
	grouped, err := s.groupedMembers(ctx, snap, project.ResourceID(key))
	if err != nil {
		return nil, nil, err
	}
	w.grouped = grouped
	manifestFilename := imex.ManifestBaseName + w.ext
	claims := imex.NewClaims(manifestFilename)
	if err := w.directory(ctx, project.ResourceID(key), "", claims); err != nil {
		return nil, nil, err
	}
	files := make(zip.Files, len(w.refs)+len(w.panels)+1)
	exp := session.NewExport(ctx, s.cfg.ImEx, s.cfg.Channel, snap, readable)
	for id, path := range w.refs {
		env, err := exp.Export(id)
		if err != nil {
			return nil, nil, err
		}
		if files[path], err = encoder.Encode(env); err != nil {
			return nil, nil, err
		}
	}
	if err := w.encodePanels(files, encoder); err != nil {
		return nil, nil, err
	}
	manifest, err := encoder.Encode(imex.Manifest{
		Version: manifestVersion,
		Type:    manifestType,
		Name:    proj.Name,
	})
	if err != nil {
		return nil, nil, err
	}
	files[manifestFilename] = manifest
	return files, w.members(), nil
}

// everyRecord admits each resource. Export reads every record of the project, and its
// caller enforces access on the members that Export returns.
func everyRecord(resource.ID) bool { return true }

// bundleWalk accumulates the bundle's members while directory recurses through the
// project's groups.
type bundleWalk struct {
	svc *Service
	// snap is the snapshot every read in the walk runs on, so the bundle reflects one
	// committed state.
	snap gorp.Snapshot
	// ext is the extension the encoder gives every member file.
	ext string
	// visited holds every resource the walk already placed, so a resource with multiple
	// parents in the project is placed only once.
	visited set.Set[resource.ID]
	// refs maps each member document to its path from the bundle root. Panel encoding
	// resolves resource tabs through it.
	refs map[resource.ID]string
	// panels pairs each member panel's document with its path from the bundle root.
	panels []bundlePanel
	// groups holds every group that contributed a directory to the artifact.
	groups []resource.ID
	// grouped holds every member that sits in one of the project's groups, so the walk
	// places it in its group's directory and not at the bundle root.
	grouped set.Set[resource.ID]
}

// bundlePanel pairs a member panel's document with its path from the bundle root.
type bundlePanel struct {
	panel panel.Panel
	path  string
}

// members returns the ID of every resource that shaped the artifact, for access
// enforcement by the caller.
func (w *bundleWalk) members() []resource.ID {
	members := make([]resource.ID, 0, len(w.refs)+len(w.panels)+len(w.groups))
	for id := range w.refs {
		members = append(members, id)
	}
	for _, p := range w.panels {
		members = append(members, p.panel.ResourceID())
	}
	return append(members, w.groups...)
}

// directory walks the children of parent into the directory at prefix ("" for the
// bundle root, "a/b/" otherwise). claims tracks the filenames taken in this directory.
func (w *bundleWalk) directory(
	ctx context.Context,
	parent resource.ID,
	prefix string,
	claims *imex.Claims,
) error {
	children, err := w.children(ctx, parent)
	if err != nil {
		return err
	}
	imex.SortResources(children)
	for _, child := range children {
		if w.visited.Contains(child.ID) {
			continue
		}
		switch {
		case child.ID.Type == resource.TypeGroup:
			if err := w.group(ctx, child, prefix, claims); err != nil {
				return err
			}
		case child.ID.Type == resource.TypePanel:
			if err := w.panel(ctx, child, prefix, claims); err != nil {
				return err
			}
		case !sharedTypes.Contains(child.ID.Type) &&
			w.svc.cfg.ImEx.ExporterRegistered(child.ID.Type):
			file, err := claims.File(child.Name, w.ext)
			if err != nil {
				return err
			}
			w.visited.Add(child.ID)
			w.refs[child.ID] = prefix + file
		}
	}
	return nil
}

// group walks the group child into a directory of its own in the directory at prefix.
func (w *bundleWalk) group(
	ctx context.Context,
	child resource.Resource,
	prefix string,
	claims *imex.Claims,
) error {
	dirName, err := claims.Directory(child.Name)
	if err != nil {
		return err
	}
	w.visited.Add(child.ID)
	before := len(w.refs) + len(w.panels)
	err = w.directory(ctx, child.ID, prefix+dirName+"/", imex.NewClaims())
	if err != nil {
		return err
	}
	// An empty group is dropped: it enforces no access, and the name it claimed only
	// pushes a same-named sibling group to the next suffix.
	if len(w.refs)+len(w.panels) == before {
		return nil
	}
	w.groups = append(w.groups, child.ID)
	return nil
}

// panel adds the panel child and the resources it references to the directory at
// prefix.
func (w *bundleWalk) panel(
	ctx context.Context,
	child resource.Resource,
	prefix string,
	claims *imex.Claims,
) error {
	w.visited.Add(child.ID)
	p, err := w.retrievePanel(ctx, child.ID)
	if err != nil {
		return err
	}
	// A draft is private to its owner, so it never leaves the Core.
	if p.Owner != nil {
		return nil
	}
	file, err := claims.File(child.Name, w.ext)
	if err != nil {
		return err
	}
	w.panels = append(w.panels, bundlePanel{
		panel: p,
		path:  prefix + file,
	})
	return w.panelRefs(ctx, p, prefix, claims)
}

// children returns the resources in the directory of parent: the groups and members of
// a group, or the groups and ungrouped members of the project.
func (w *bundleWalk) children(
	ctx context.Context,
	parent resource.ID,
) ([]resource.Resource, error) {
	var ids []resource.ID
	if parent.Type == resource.TypeProject {
		var err error
		if ids, err = w.ungrouped(ctx, parent); err != nil {
			return nil, err
		}
	} else {
		key, err := group.KeyFromResourceID(parent)
		if err != nil {
			return nil, err
		}
		if ids, err = w.svc.cfg.Group.Children(ctx, w.snap, key); err != nil {
			return nil, err
		}
	}
	return w.svc.cfg.Resource.Retrieve(ctx, w.snap, everyRecord, ids...)
}

// ungrouped returns the groups and ungrouped members of the project with id, less those
// of unreachedTypes.
func (w *bundleWalk) ungrouped(
	ctx context.Context,
	id resource.ID,
) ([]resource.ID, error) {
	key, err := project.KeyFromResourceID(id)
	if err != nil {
		return nil, err
	}
	deps, err := w.svc.cfg.Project.Children(ctx, w.snap, key)
	if err != nil {
		return nil, err
	}
	var ids []resource.ID
	for _, dep := range deps {
		if !w.grouped.Contains(dep) && !unreachedTypes.Contains(dep.Type) {
			ids = append(ids, dep)
		}
	}
	return ids, nil
}

// groupedMembers returns every member of the groups under the project with id, as seen
// by snap.
func (s *Service) groupedMembers(
	ctx context.Context,
	snap gorp.Snapshot,
	id resource.ID,
) (set.Set[resource.ID], error) {
	var (
		members = set.New[resource.ID]()
		next    = []resource.ID{id}
	)
	for len(next) > 0 {
		var groups []group.Group
		if err := s.cfg.Group.NewRetrieve().
			Where(group.MatchParents(next...)).
			Entries(&groups).
			Exec(ctx, snap); err != nil {
			return nil, err
		}
		next = next[:0]
		for _, g := range groups {
			children, err := s.cfg.Group.Children(ctx, snap, g.Key)
			if err != nil {
				return nil, err
			}
			members.Add(children...)
			next = append(next, g.ResourceID())
		}
	}
	return members, nil
}

// retrievePanel reads the panel document behind id from the snapshot of the walk.
func (w *bundleWalk) retrievePanel(
	ctx context.Context,
	id resource.ID,
) (panel.Panel, error) {
	keys, err := panel.KeysFromResourceIDs([]resource.ID{id})
	if err != nil {
		return panel.Panel{}, err
	}
	var p panel.Panel
	err = w.svc.cfg.Panel.NewRetrieve().
		Where(panel.MatchKeys(keys...)).
		Entry(&p).
		Exec(ctx, w.snap)
	return p, err
}

// panelRefs places the resources p's resource tabs reference, and that the directory
// walk cannot reach, into the panel's directory. A reference to a resource that no
// longer exists is skipped, along with the tab that holds it.
func (w *bundleWalk) panelRefs(
	ctx context.Context,
	p panel.Panel,
	prefix string,
	claims *imex.Claims,
) error {
	var ids []resource.ID
	for _, id := range panel.ResourceRefs(p.Root) {
		if !w.visited.Contains(id) &&
			unreachedTypes.Contains(id.Type) &&
			w.svc.cfg.ImEx.ExporterRegistered(id.Type) {
			ids = append(ids, id)
		}
	}
	members, err := w.svc.cfg.Resource.Retrieve(ctx, w.snap, everyRecord, ids...)
	if err != nil {
		return err
	}
	imex.SortResources(members)
	for _, m := range members {
		file, err := claims.File(m.Name, w.ext)
		if err != nil {
			return err
		}
		w.visited.Add(m.ID)
		w.refs[m.ID] = prefix + file
	}
	return nil
}

func (w *bundleWalk) encodePanels(files zip.Files, encoder encoding.FileEncoder) error {
	for _, bp := range w.panels {
		env, err := panel.EncodeBundle(bp.panel, w.refs)
		if err != nil {
			return err
		}
		if files[bp.path], err = encoder.Encode(env); err != nil {
			return err
		}
	}
	return nil
}

// Bundle is a project bundle that Decode read, ready for Import.
type Bundle struct {
	// RenameIfTaken gives the project that Import creates a free name, such as
	// "Stand 4 (1)", when another project holds its name.
	RenameIfTaken bool
	// name names the project that Import creates.
	name string
	// members are the members of a version 1 bundle.
	members []importMember
	// layout is the LAYOUT.json of a legacy (version 0) bundle, and nil for a version 1
	// bundle.
	layout []byte
	// legacyMembers are the members of a legacy bundle.
	legacyMembers []legacyMember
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
// the root is a tree of one project, whose links Import resolves. A channel path of a
// bundle resolves only through the groups and channels that readable allows. Invalid
// bundles return validation errors naming the offending file, and paths that match no
// such channel return one validation error that lists every such path. Decode migrates
// the members and resolves every channel path against one snapshot of the DB, which
// waits for each open transaction and holds off each new one until Decode returns, so a
// caller runs Decode before its own transaction. Decode stops between members once ctx
// ends, and returns the error of ctx. The Import of the bundle takes allows as the
// imex.ImportOptions.Allows of each member.
func (s *Service) Decode(
	ctx context.Context,
	files zip.Files,
	file string,
	readable func(resource.ID) bool,
	allows func(access.Action, resource.ID) bool,
) (Bundle, error) {
	b, err := s.read(files, file)
	if err != nil {
		return Bundle{}, err
	}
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
func (s *Service) read(files zip.Files, file string) (Bundle, error) {
	if _, ok := files[imex.FormatFilename]; ok {
		return s.readTree(files)
	}
	manifestFilename := imex.ManifestBaseName + json.Codec.Extension()
	manifestData, ok := files[manifestFilename]
	if !ok {
		layout, ok := files[legacy.LayoutFilename]
		if !ok {
			return Bundle{}, errors.Wrapf(
				validate.ErrValidation, "bundle holds no %s", manifestFilename,
			)
		}
		members, err := legacy.Members(layout, files)
		if err != nil {
			return Bundle{}, err
		}
		b := Bundle{
			name:          filename.Stem(file),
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
	name := manifest.Name
	if name == "" {
		name = filename.Stem(file)
	}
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
	for i, m := range b.legacyMembers {
		if err := ctx.Err(); err != nil {
			return err
		}
		write, err := imp.Decode(m.env, m.path)
		if err != nil {
			return errors.Wrap(err, m.path)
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
			return errors.Wrap(err, m.path)
		}
		b.members[i].write = write
	}
	return imp.Err()
}

// Import creates a fresh project from b on tx: directories become groups, members
// import through the leaf registry, and panels are recreated at the project top with
// their resource tabs resolved to the minted IDs. A group or member whose name is taken
// gets a free one. A tree also makes the tasks, the Arcs, and each shared item that is
// not on this Core. The tasks of its Arcs go to the only rack that runs Arc programs.
// Import stores a status that lists each link of a tree that it left empty.
func (s *Service) Import(
	ctx context.Context,
	tx gorp.Tx,
	b Bundle,
) (project.Project, error) {
	if b.tree != nil {
		return s.importTree(ctx, tx, b)
	}
	if b.layout != nil {
		return s.importLegacy(ctx, tx, b)
	}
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
			return project.Project{}, errors.Wrap(err, m.path)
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
			return project.Project{}, errors.Wrap(err, m.path)
		}
		if p.Name == "" {
			p.Name = filename.Stem(m.path)
		}
		if err = s.cfg.Panel.DropDangling(ctx, tx, &p); err != nil {
			return project.Project{}, errors.Wrap(err, m.path)
		}
		p.Project = &proj.Key
		if err = panelWriter.Create(ctx, &p); err != nil {
			return project.Project{}, errors.Wrap(err, m.path)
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
			return project.Project{}, errors.Wrap(err, m.path)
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
		return imex.Manifest{}, errors.Wrap(err, file)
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
			return nil, errors.Wrap(err, path)
		}
		if env.Type != string(resource.TypePanel) {
			typ, err := s.cfg.ImEx.ResolveType(env)
			if err != nil {
				return nil, errors.Wrap(err, path)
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
		g := group.Group{Name: dir[strings.LastIndexByte(dir, '/')+1:], Parent: &parent}
		if err := writer.Create(ctx, &g); err != nil {
			return nil, errors.Wrap(err, dir)
		}
		groups[dir] = &g.Key
	}
	return groups, nil
}
