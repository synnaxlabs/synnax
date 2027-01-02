// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package replication

import (
	"context"
	"fmt"
	"uuid"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	"github.com/synnaxlabs/synnax/pkg/service/link"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/search"
	"github.com/synnaxlabs/x/validate"
)

// ResourceID returns the resource ID of the rule with key k.
func ResourceID(k Key) resource.ID {
	return resource.ID{Type: resource.TypeReplicationRule, Key: k.String()}
}

// MirrorTables returns the names of the tables that go with a link and that no person
// changes.
func MirrorTables() []string { return []string{takenTableName} }

// FolderEntries returns what a delete of the channel folders does to the rules, as seen
// by snap: a rule that copies one of folders, or leaves one out, no longer names it.
func (s *Service) FolderEntries(
	ctx context.Context,
	snap gorp.Snapshot,
	folders []resource.ID,
) ([]impact.Entry, error) {
	var changed []Rule
	if err := s.NewRetrieve().
		Where(Or(MatchTargets(folders...), MatchExcepts(folders...))).
		Entries(&changed).
		Exec(ctx, snap); err != nil {
		return nil, err
	}
	return lo.Map(changed, func(r Rule, _ int) impact.Entry {
		return impact.Entry{Record: ResourceID(r.Key), Effect: impact.EffectDetach}
	}), nil
}

// Resources returns the resource.Provider of rules. A rule takes the name of its first
// target. No search or list shows one, as its targets are what a person looks for.
func (s *Service) Resources() resource.Provider { return provider{table: s.table} }

// DestinationResources returns the resource.Provider of destinations. A destination
// takes the name of its link. No search or list shows one, as its link is what a person
// looks for.
func (s *Service) DestinationResources() resource.Provider {
	return destinationProvider{table: s.destinations}
}

// unlisted is the part of a resource.Provider whose records no search or list shows.
type unlisted struct{}

// Search implements resource.Provider.
func (unlisted) Search(
	context.Context,
	gorp.Snapshot,
	search.Query[resource.ID],
) (search.Result[resource.ID], error) {
	return search.Result[resource.ID]{}, nil
}

// List implements resource.Provider.
func (unlisted) List(
	context.Context,
	gorp.Snapshot,
	int,
	func(resource.ID) bool,
) ([]resource.Resource, error) {
	return nil, nil
}

// Placed implements resource.Provider.
func (unlisted) Placed(context.Context, gorp.Snapshot) ([]resource.Placed, error) {
	return nil, nil
}

type provider struct {
	unlisted
	table *gorp.Table[Key, *Rule]
}

var _ resource.Provider = provider{}

// Retrieve implements resource.Provider.
func (p provider) Retrieve(
	ctx context.Context,
	snap gorp.Snapshot,
	ids []resource.ID,
) ([]resource.Resource, error) {
	keys, err := keysOf(ids, ResourceID)
	if err != nil {
		return nil, err
	}
	var rules []Rule
	if err := gorp.BindValues(p.table.NewRetrieve().
		Where(gorp.MatchKeys[Key, *Rule](keys...)).
		SkipMissingKeys(), &rules).
		Exec(ctx, snap); err != nil {
		return nil, err
	}
	return lo.MapErr(rules, func(r Rule, _ int) (resource.Resource, error) {
		name, err := nameOf(ctx, snap, r)
		if err != nil {
			return resource.Resource{}, err
		}
		return resource.Resource{ID: ResourceID(r.Key), Name: name}, nil
	})
}

type destinationProvider struct {
	unlisted
	table *gorp.Table[link.Key, *Destination]
}

var _ resource.Provider = destinationProvider{}

// Retrieve implements resource.Provider.
func (p destinationProvider) Retrieve(
	ctx context.Context,
	snap gorp.Snapshot,
	ids []resource.ID,
) ([]resource.Resource, error) {
	keys, err := keysOf(ids, DestinationID)
	if err != nil {
		return nil, err
	}
	var destinations []Destination
	if err := gorp.BindValues(p.table.NewRetrieve().
		Where(gorp.MatchKeys[link.Key, *Destination](keys...)).
		SkipMissingKeys(), &destinations).
		Exec(ctx, snap); err != nil {
		return nil, err
	}
	return lo.MapErr(
		destinations,
		func(d Destination, _ int) (resource.Resource, error) {
			l, err := retrieve[link.Key, link.Link](ctx, snap, d.Link)
			return resource.Resource{ID: DestinationID(d.Link), Name: l.Name}, err
		},
	)
}

// keysOf returns the keys of ids. It refuses a key that idOf spells in another way.
func keysOf(
	ids []resource.ID,
	idOf func(uuid.UUID) resource.ID,
) ([]uuid.UUID, error) {
	return lo.MapErr(ids, func(id resource.ID, _ int) (uuid.UUID, error) {
		k, err := resource.ParseUUIDKey(id)
		if err == nil && idOf(k) != id {
			err = errors.Wrapf(
				validate.ErrValidation,
				"invalid %s key %q",
				resource.Noun(id.Type),
				id.Key,
			)
		}
		return k, err
	})
}

// nameOf returns the name of r, as seen by snap.
func nameOf(ctx context.Context, snap gorp.Snapshot, r Rule) (string, error) {
	if r.Everything {
		return "Whole Core", nil
	}
	if len(r.Targets) == 0 {
		return "Nothing", nil
	}
	name, err := targetName(ctx, snap, r.Targets[0])
	if err != nil || len(r.Targets) == 1 {
		return name, err
	}
	return fmt.Sprintf("%s and %d more", name, len(r.Targets)-1), nil
}

// targetName returns the name of the record that target identifies, as seen by snap.
// The store takes a deleted target out of every rule, so a missing one is an error.
func targetName(
	ctx context.Context,
	snap gorp.Snapshot,
	target resource.ID,
) (string, error) {
	if target.Type == resource.TypeChannel {
		key, err := channel.ParseKey(target.Key)
		if err != nil {
			return "", err
		}
		ch, err := retrieve[channel.Key, channel.Channel](ctx, snap, key)
		return ch.Name, err
	}
	key, err := resource.ParseUUIDKey(target)
	if err != nil {
		return "", err
	}
	if target.Type == resource.TypeGroup {
		g, err := retrieve[group.Key, group.Group](ctx, snap, key)
		return g.Name, err
	}
	p, err := retrieve[project.Key, project.Project](ctx, snap, key)
	return p.Name, err
}

func retrieve[K gorp.Key, T any, E interface {
	*T
	gorp.Entry[K]
}](ctx context.Context, snap gorp.Snapshot, key K) (T, error) {
	var t T
	err := gorp.BindValue(
		gorp.NewRetrieve[K, E]().Where(gorp.MatchKeys[K, E](key)),
		&t,
	).Exec(ctx, snap)
	return t, err
}

// existing returns the records of keys, as seen by snap, without those that do not
// exist.
func existing[K gorp.Key, T any, E interface {
	*T
	gorp.Entry[K]
}](ctx context.Context, snap gorp.Snapshot, keys []K) ([]T, error) {
	var stored []T
	if len(keys) == 0 {
		return nil, nil
	}
	err := gorp.BindValues(
		gorp.NewRetrieve[K, E]().
			Where(gorp.MatchKeys[K, E](keys...)).
			SkipMissingKeys(),
		&stored,
	).Exec(ctx, snap)
	return stored, err
}
