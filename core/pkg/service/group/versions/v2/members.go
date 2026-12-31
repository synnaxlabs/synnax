// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v2

import (
	"context"

	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/gorp/migrate"
	v1 "github.com/synnaxlabs/synnax/pkg/service/group/versions/v1"
	ontology "github.com/synnaxlabs/synnax/pkg/service/ontology/versions/v0"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"go.uber.org/zap"
)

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
	parents := make(map[string]*resource.ID, len(groups))
	for _, g := range groups {
		byKey[g.Key.String()], parents[g.Key.String()] = g, g.Parent
	}
	memberGroups, removals := memberGroupsOf(edges, byKey, parents, cfg.Type, ins)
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
	owners := setMemberGroups(members, memberGroups, parents, cfg)
	if err := gorp.WrapWriter[K, E](tx).Set(ctx, members...); err != nil {
		return err
	}
	if err := ontology.DeleteRelationships(ctx, tx, edges...); err != nil {
		return err
	}
	if err := v1.StageRemovals(ctx, tx, removals...); err != nil {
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
	memberGroups map[string]Group,
	parents map[string]*resource.ID,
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
		if top, ok := v1.TopParent(
			g.Parent,
			parents,
		); ok &&
			top.Type == resource.TypeProject {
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
	parents map[string]*resource.ID,
	t resource.Type,
	ins alamos.Instrumentation,
) (map[string]Group, []v1.Removal) {
	var (
		memberGroups = make(map[string]Group, len(edges))
		removals     []v1.Removal
	)
	for _, e := range edges {
		g, ok := byKey[e.From.Key]
		if !ok || g.Scope != v1.MemberScope(t) {
			continue
		}
		if v1.Pinned(t, g.Parent, parents) {
			ins.L.Warn(
				"dropped a member from a group outside its pinned parent",
				zap.Stringer("group", g.Key),
				zap.String("group_name", g.Name),
				zap.Stringer("member", e.To),
			)
			removals = append(removals, v1.Removal{
				Group:     g.Key,
				GroupName: g.Name,
				Member:    e.To,
				Reason:    v1.RemovedPinned,
			})
			continue
		}
		if _, ok = memberGroups[e.To.Key]; !ok {
			memberGroups[e.To.Key] = g
		}
	}
	return memberGroups, removals
}
