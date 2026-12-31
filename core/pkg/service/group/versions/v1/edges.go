// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v1

import (
	"cmp"
	"context"
	"slices"
	"strings"

	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/gorp/migrate"
	ontology "github.com/synnaxlabs/synnax/pkg/service/ontology/versions/v0"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/set"
	"go.uber.org/zap"
)

// legacyWorkspaceType is the type projects had before the rename. The project table
// converts workspace edges only after this migration runs, so it reads them as project
// edges.
const legacyWorkspaceType = resource.Type("workspace")

// builtinScopes maps the name of each built-in root group to the scope of the groups
// directly under it.
var builtinScopes = map[string]resource.Type{
	"Channels":          resource.TypeChannel,
	"Devices":           resource.TypeDevice,
	"Projects":          resource.TypeProject,
	"Workspaces":        resource.TypeProject,
	"Schematic Symbols": resource.TypeSchematicSymbol,
}

// memberScopes maps each type that can sit in a group to the scope of the groups that
// hold it.
var memberScopes = map[resource.Type]resource.Type{
	resource.TypeChannel:         resource.TypeChannel,
	resource.TypeRack:            resource.TypeDevice,
	resource.TypeDevice:          resource.TypeDevice,
	resource.TypeProject:         resource.TypeProject,
	legacyWorkspaceType:          resource.TypeProject,
	resource.TypeSchematic:       resource.TypeProject,
	resource.TypeLineplot:        resource.TypeProject,
	resource.TypeLog:             resource.TypeProject,
	resource.TypeTable:           resource.TypeProject,
	resource.TypePanel:           resource.TypeProject,
	resource.TypeSchematicSymbol: resource.TypeSchematicSymbol,
}

// topLevelTypes are the member types that can sit only in a group chain with no project
// or rack at its top.
var topLevelTypes = set.New(
	resource.TypeProject,
	legacyWorkspaceType,
	resource.TypeRack,
)

// pinned reports whether a member of type t cannot sit in g, because g's chain has a
// project or rack at its top.
func pinned(g Group, t resource.Type, byKey map[string]Group) bool {
	_, ok := TopParent(g, byKey)
	return ok && topLevelTypes.Contains(t)
}

// legacyRangesRoot names the built-in root of the legacy range groups. The range
// migration reads the edges under it, so ParentMigration keeps them.
const legacyRangesRoot = "Ranges"

// ParentMigration derives each group's parent and scope from the parent edge that
// points at it, then deletes every parent edge into a group outside the legacy range
// groups. A group under the ontology root is a built-in root: it gets no parent and the
// builtin scope, as do the legacy range groups. A group under a project, a rack, or a
// root in builtinScopes gets the scope they give. Any other group at the top of a chain
// gets no parent and the one scope that the members under it imply. The migration logs
// each group with no such scope and gives it the builtin scope. A member in several
// groups that can hold it stays only in the group that comes first by name, ignoring
// case. The migration logs and stages a Removal for each membership outside the
// built-in roots that it drops.
var ParentMigration = migrate.New("v61_group_parent_and_scope", migrateParents)

// placement is the scope that ParentMigration gives a group.
type placement struct {
	scope resource.Type
	// placed is false when the migration found no scope for the group.
	placed bool
}

func migrateParents(ctx context.Context, tx gorp.Tx, ins alamos.Instrumentation) error {
	var groups []Group
	if err := gorp.BindValues(gorp.NewRetrieve[Key, *Group](), &groups).
		Exec(ctx, tx); err != nil {
		return err
	}
	edges, err := ontology.RetrieveRelationships(
		ctx,
		tx,
		func(r ontology.Relationship) bool {
			return r.Type == ontology.RelationshipTypeParentOf &&
				(r.From.Type == resource.TypeGroup || r.To.Type == resource.TypeGroup)
		},
	)
	if err != nil {
		return err
	}
	g, into := newGroupGraph(groups, edges)
	for i := range groups {
		g.placeGroup(&groups[i], ins)
	}
	if err := gorp.WrapWriter[Key, *Group](
		tx,
	).Set(ctx, lo.ToSlicePtr(groups)...); err != nil {
		return err
	}
	overruled, removals := g.sweepMembers(groups, edges, ins)
	converted := slices.DeleteFunc(into, func(e ontology.Relationship) bool {
		return g.underRanges(e.To.Key, set.New[string]())
	})
	if err := ontology.DeleteRelationships(
		ctx,
		tx,
		append(converted, overruled...)...,
	); err != nil {
		return err
	}
	return StageRemovals(ctx, tx, removals...)
}

// groupGraph is the legacy group tree that the parent edges of the ontology hold.
type groupGraph struct {
	// byKey points at each group, so a scope that placeGroup sets shows through it.
	byKey      map[string]*Group
	parents    map[string]resource.ID
	children   map[string][]resource.ID
	placements map[string]placement
}

// newGroupGraph returns the tree of groups that edges hold, and the edges into a group.
func newGroupGraph(
	groups []Group, edges []ontology.Relationship,
) (*groupGraph, []ontology.Relationship) {
	g := &groupGraph{
		byKey:      make(map[string]*Group, len(groups)),
		parents:    make(map[string]resource.ID, len(edges)),
		children:   make(map[string][]resource.ID, len(edges)),
		placements: make(map[string]placement, len(groups)),
	}
	for i := range groups {
		g.byKey[groups[i].Key.String()] = &groups[i]
	}
	var into []ontology.Relationship
	for _, e := range edges {
		if e.From.Type == resource.TypeGroup {
			g.children[e.From.Key] = append(g.children[e.From.Key], e.To)
		}
		if e.To.Type != resource.TypeGroup {
			continue
		}
		into = append(into, e)
		if _, ok := g.parents[e.To.Key]; !ok {
			parent := e.From
			if parent.Type == legacyWorkspaceType {
				parent.Type = resource.TypeProject
			}
			g.parents[e.To.Key] = parent
		}
	}
	return g, into
}

// implied returns the one scope that the members under the group with key imply.
func (g *groupGraph) implied(key string) placement {
	scopes, visited := set.New[resource.Type](), set.New[string]()
	var walk func(key string)
	walk = func(key string) {
		visited.Add(key)
		for _, c := range g.children[key] {
			if c.Type != resource.TypeGroup {
				if s, ok := memberScopes[c.Type]; ok {
					scopes.Add(s)
				}
			} else if g.parents[c.Key] == groupID(key) && !visited.Contains(c.Key) {
				walk(c.Key)
			}
		}
	}
	walk(key)
	if len(scopes) != 1 {
		return placement{scope: resource.TypeBuiltin}
	}
	return placement{scope: scopes.Slice()[0], placed: true}
}

// place returns the placement of the group with key. visited holds the groups below it
// in the walk, which breaks a cycle.
func (g *groupGraph) place(key string, visited set.Set[string]) placement {
	if p, ok := g.placements[key]; ok {
		return p
	}
	if visited.Contains(key) {
		return placement{scope: resource.TypeBuiltin}
	}
	visited.Add(key)
	p := g.derivePlacement(key, visited)
	g.placements[key] = p
	return p
}

func (g *groupGraph) derivePlacement(key string, visited set.Set[string]) placement {
	parent, ok := g.parents[key]
	switch {
	case !ok:
		return g.implied(key)
	case parent == ontology.RootID:
		return placement{scope: resource.TypeBuiltin, placed: true}
	case parent.Type == resource.TypeProject:
		return placement{scope: resource.TypeProject, placed: true}
	case parent.Type == resource.TypeRack:
		return placement{scope: resource.TypeDevice, placed: true}
	case parent.Type != resource.TypeGroup:
		return g.implied(key)
	}
	p, ok := g.byKey[parent.Key]
	if !ok {
		return g.implied(key)
	}
	if g.parents[parent.Key] != ontology.RootID {
		return g.place(parent.Key, visited)
	}
	if s, ok := builtinScopes[p.Name]; ok {
		return placement{scope: s, placed: true}
	}
	if p.Name == legacyRangesRoot {
		return placement{scope: resource.TypeBuiltin, placed: true}
	}
	return g.implied(key)
}

// placeGroup sets the scope and parent of grp.
func (g *groupGraph) placeGroup(grp *Group, ins alamos.Instrumentation) {
	key := grp.Key.String()
	p := g.place(key, set.New[string]())
	grp.Scope, grp.Parent = p.scope, nil
	if !p.placed {
		ins.L.Warn(
			"found no scope for group, so its members will sit in no group",
			zap.Stringer("key", grp.Key),
			zap.String("name", grp.Name),
		)
		return
	}
	if grp.Scope == resource.TypeBuiltin {
		return
	}
	parent := g.parents[key]
	switch parent.Type {
	case resource.TypeProject, resource.TypeRack:
		grp.Parent = &parent
	case resource.TypeGroup:
		if _, ok := g.byKey[parent.Key]; ok &&
			g.parents[parent.Key] != ontology.RootID {
			grp.Parent = &parent
		}
	case resource.TypeArc, resource.TypeBuiltin, resource.TypeChannel,
		resource.TypeDevice, resource.TypeFramer, resource.TypeLabel,
		resource.TypeLineplot, resource.TypeLog, resource.TypeNode,
		resource.TypePanel, resource.TypePolicy, resource.TypeRange,
		resource.TypeRole, resource.TypeSchematic,
		resource.TypeSchematicSymbol, resource.TypeStatus, resource.TypeTable,
		resource.TypeTask, resource.TypeUser, resource.TypeView,
		resource.TypeEtherCATMaster, resource.TypeEtherCATSlave,
		resource.TypeHTTPServer, resource.TypeLabjackDevice,
		resource.TypeModbusServer, resource.TypeNIChassis, resource.TypeNIDevice,
		resource.TypeOPCUAServer, resource.TypeArcDirectory, resource.TypeSecret,
		resource.TypeCertificate, resource.TypeColor, resource.TypeICD,
		resource.TypeCommit, resource.TypeCoreLink, resource.TypeSiftEnvironment,
		resource.TypeGitRemote, resource.TypeRetentionRule,
		resource.TypeEnumeration,
		resource.TypeScale,
		resource.TypeTextStyle,
		resource.TypeMqttBroker,
		resource.TypeKafkaCluster,
		resource.TypeTCPServer,
		resource.TypeUDPSocket,
		resource.TypeSerialPort,
		resource.TypeCANBus,
		resource.TypeWebsocketServer,
		resource.TypeLogixController,
		resource.TypeRTSPCamera,
		resource.TypeCalculation,
		resource.TypeReplicationRule,
		resource.TypeReplicationDestination,
		resource.TypeVideo:
	default:
		ins.L.Warn(
			"found a group under a parent of unknown type",
			zap.Stringer("key", grp.Key),
			zap.String("type", string(parent.Type)),
		)
	}
}

// underRanges reports whether the group with key sits under the legacy range root.
func (g *groupGraph) underRanges(key string, visited set.Set[string]) bool {
	parent, ok := g.parents[key]
	if !ok || visited.Contains(key) {
		return false
	}
	visited.Add(key)
	if parent == ontology.RootID {
		return g.byKey[key] != nil && g.byKey[key].Name == legacyRangesRoot
	}
	return parent.Type == resource.TypeGroup && g.underRanges(parent.Key, visited)
}

// memberSweep collects the memberships that ParentMigration drops.
type memberSweep struct {
	g        *groupGraph
	ins      alamos.Instrumentation
	removals []Removal
}

func (s *memberSweep) remove(
	e ontology.Relationship, reason ontology.RelationshipType,
) {
	grp := s.g.byKey[e.From.Key]
	s.ins.L.Warn(
		"dropped a member from a group that cannot hold it",
		zap.Stringer("group", grp.Key),
		zap.String("group_name", grp.Name),
		zap.Stringer("member", e.To),
	)
	s.removals = append(
		s.removals,
		Removal{Group: grp.Key, GroupName: grp.Name, Member: e.To, Reason: reason},
	)
}

// sweepMembers returns the member edges that the member migrations must not apply, and
// the removal of each membership that the migration drops: one in a group that cannot
// hold the member, and each but the first by name of a member in several groups.
func (g *groupGraph) sweepMembers(
	groups []Group, edges []ontology.Relationship, ins alamos.Instrumentation,
) ([]ontology.Relationship, []Removal) {
	values := make(map[string]Group, len(groups))
	for _, grp := range groups {
		values[grp.Key.String()] = grp
	}
	s := &memberSweep{g: g, ins: ins}
	var (
		members    []resource.ID
		candidates = make(map[resource.ID][]ontology.Relationship)
		// overruled holds the edges that the member migrations would otherwise apply.
		overruled []ontology.Relationship
	)
	for _, e := range edges {
		if !g.heldMember(e, values, s) {
			continue
		}
		if _, ok := candidates[e.To]; !ok {
			members = append(members, e.To)
		}
		candidates[e.To] = append(candidates[e.To], e)
	}
	for _, m := range members {
		c := candidates[m]
		if len(c) < 2 {
			continue
		}
		slices.SortFunc(c, func(a, b ontology.Relationship) int {
			x, y := g.byKey[a.From.Key].Name, g.byKey[b.From.Key].Name
			return cmp.Or(
				strings.Compare(strings.ToLower(x), strings.ToLower(y)),
				strings.Compare(x, y),
				strings.Compare(a.From.Key, b.From.Key),
			)
		})
		for _, e := range c[1:] {
			s.remove(e, RemovedDuplicate)
		}
		overruled = append(overruled, c[1:]...)
	}
	return overruled, s.removals
}

// heldMember reports whether the edge e from a group to a member stays a candidate
// membership. It records a removal in s for a group that cannot hold the member.
func (g *groupGraph) heldMember(
	e ontology.Relationship, values map[string]Group, s *memberSweep,
) bool {
	if e.From.Type != resource.TypeGroup || e.To.Type == resource.TypeGroup {
		return false
	}
	grp, ok := g.byKey[e.From.Key]
	if !ok ||
		g.parents[e.From.Key] == ontology.RootID ||
		g.underRanges(e.From.Key, set.New[string]()) {
		return false
	}
	if grp.Scope == resource.TypeBuiltin {
		s.remove(e, RemovedWithGroup)
		return false
	}
	if sc, ok := memberScopes[e.To.Type]; !ok || sc != grp.Scope {
		s.remove(e, RemovedUnheld)
		return false
	}
	// The member migrations remove a pinned member from its group.
	return !pinned(*grp, e.To.Type, values)
}

// MembersConfig configures a migration that moves the members of type Type out of the
// ontology and into their group fields.
type MembersConfig[K gorp.Key, E gorp.Entry[K]] struct {
	// Name is the migration's key.
	Name string
	// Type is the resource type of the members.
	Type resource.Type
	// SetGroup sets the group of e.
	SetGroup func(e E, group Key)
	// ProjectOwned adds a parent edge to each grouped member from the project at the
	// top of its group's chain.
	ProjectOwned bool
}

// NewMembersMigration returns a migration that sets the group of each member from the
// parent edge that points at it from a group whose scope holds Type. It then deletes
// every parent edge from a group to a member. It stages a removal for each project or
// rack in a group whose chain has a project or rack at its top.
func NewMembersMigration[K gorp.Key, E gorp.Entry[K]](
	cfg MembersConfig[K, E],
) gorp.Migration {
	return migrate.New(
		cfg.Name,
		func(ctx context.Context, tx gorp.Tx, ins alamos.Instrumentation) error {
			return migrateMembers(ctx, tx, cfg, ins)
		},
	)
}

func migrateMembers[K gorp.Key, E gorp.Entry[K]](
	ctx context.Context,
	tx gorp.Tx,
	cfg MembersConfig[K, E],
	ins alamos.Instrumentation,
) error {
	edges, err := ontology.RetrieveRelationships(
		ctx,
		tx,
		func(r ontology.Relationship) bool {
			return r.Type == ontology.RelationshipTypeParentOf &&
				r.From.Type == resource.TypeGroup &&
				r.To.Type == cfg.Type
		},
	)
	if err != nil || len(edges) == 0 {
		return err
	}
	var groups []Group
	if err := gorp.BindValues(gorp.NewRetrieve[Key, *Group](), &groups).
		Exec(ctx, tx); err != nil {
		return err
	}
	byKey := make(map[string]Group, len(groups))
	for _, g := range groups {
		byKey[g.Key.String()] = g
	}
	memberGroups, removals := memberGroupsOf(edges, byKey, cfg.Type, ins)
	var members []E
	if err := gorp.NewRetrieve[K, E]().
		Where(gorp.Match(func(_ gorp.Context, e E) (bool, error) {
			_, ok := memberGroups[gorp.FormatKey(e.GorpKey())]
			return ok, nil
		})).
		Entries(&members).
		Exec(ctx, tx); err != nil {
		return err
	}
	owners := setMemberGroups(members, memberGroups, byKey, cfg)
	if err := gorp.WrapWriter[K, E](tx).Set(ctx, members...); err != nil {
		return err
	}
	if err := ontology.DeleteRelationships(ctx, tx, edges...); err != nil {
		return err
	}
	if err := StageRemovals(ctx, tx, removals...); err != nil {
		return err
	}
	return gorp.WrapWriter[string, *ontology.Relationship](
		tx,
	).Set(ctx, lo.ToSlicePtr(owners)...)
}

// setMemberGroups sets the group of each of members from memberGroups. It returns a
// parent edge to each member from the project at the top of its group's chain when cfg
// asks for one.
func setMemberGroups[K gorp.Key, E gorp.Entry[K]](
	members []E,
	memberGroups, byKey map[string]Group,
	cfg MembersConfig[K, E],
) []ontology.Relationship {
	var owners []ontology.Relationship
	for i := range members {
		id := gorp.FormatKey(members[i].GorpKey())
		g := memberGroups[id]
		cfg.SetGroup(members[i], g.Key)
		if !cfg.ProjectOwned {
			continue
		}
		if top, ok := TopParent(g, byKey); ok && top.Type == resource.TypeProject {
			owners = append(owners, ontology.Relationship{
				From: top,
				Type: ontology.RelationshipTypeParentOf,
				To:   resource.ID{Type: cfg.Type, Key: id},
			})
		}
	}
	return owners
}

// memberGroupsOf returns the group of each member of type t that edges place in a group
// whose scope holds t, keyed by member key, and a removal for each member that sits in
// a group outside its pinned parent.
func memberGroupsOf(
	edges []ontology.Relationship,
	byKey map[string]Group,
	t resource.Type,
	ins alamos.Instrumentation,
) (map[string]Group, []Removal) {
	var (
		memberGroups = make(map[string]Group, len(edges))
		removals     []Removal
	)
	for _, e := range edges {
		g, ok := byKey[e.From.Key]
		if !ok || g.Scope != memberScopes[t] {
			continue
		}
		if pinned(g, t, byKey) {
			ins.L.Warn(
				"dropped a member from a group outside its pinned parent",
				zap.Stringer("group", g.Key),
				zap.String("group_name", g.Name),
				zap.Stringer("member", e.To),
			)
			removals = append(removals, Removal{
				Group:     g.Key,
				GroupName: g.Name,
				Member:    e.To,
				Reason:    RemovedPinned,
			})
			continue
		}
		if _, ok = memberGroups[e.To.Key]; !ok {
			memberGroups[e.To.Key] = g
		}
	}
	return memberGroups, removals
}

// TopParent returns the parent of the group at the top of g's chain, if it has one.
func TopParent(g Group, byKey map[string]Group) (resource.ID, bool) {
	visited := set.New[string]()
	for g.Parent != nil {
		if g.Parent.Type != resource.TypeGroup {
			return *g.Parent, true
		}
		if visited.Contains(g.Parent.Key) {
			return resource.ID{}, false
		}
		visited.Add(g.Parent.Key)
		next, ok := byKey[g.Parent.Key]
		if !ok {
			return resource.ID{}, false
		}
		g = next
	}
	return resource.ID{}, false
}

func groupID(key string) resource.ID {
	return resource.ID{Type: resource.TypeGroup, Key: key}
}
