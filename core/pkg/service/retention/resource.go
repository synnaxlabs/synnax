// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package retention

import (
	"context"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/search"
	"github.com/synnaxlabs/x/validate"
)

// ResourceID returns the resource ID of the rule with key k.
func ResourceID(k Key) resource.ID {
	return resource.ID{Type: resource.TypeRetentionRule, Key: k.String()}
}

// SamplesOf returns the resource ID of the samples that r can delete, which a subject
// needs the right to delete before it creates, changes, or deletes r: those of its
// channel, or every sample for a wider target, since any channel can join it later.
func SamplesOf(r Rule) resource.ID {
	id := resource.ID{Type: resource.TypeFramer}
	if r.Target != nil && r.Target.Type == resource.TypeChannel {
		id.Key = r.Target.Key
	}
	return id
}

// Resources returns the resource.Provider of rules. A rule takes the name of its
// target. No search or list shows one, as its target is what a person looks for.
func (s *Service) Resources() resource.Provider { return provider{table: s.table} }

type provider struct{ table *gorp.Table[Key, *Rule] }

var _ resource.Provider = provider{}

// Search implements resource.Provider.
func (provider) Search(
	context.Context,
	gorp.Snapshot,
	search.Query[resource.ID],
) (search.Result[resource.ID], error) {
	return search.Result[resource.ID]{}, nil
}

// List implements resource.Provider.
func (provider) List(
	context.Context,
	gorp.Snapshot,
	int,
	func(resource.ID) bool,
) ([]resource.Resource, error) {
	return nil, nil
}

// Placed implements resource.Provider. The place of a rule is its target, and the rule
// of the whole Core has none.
func (p provider) Placed(
	ctx context.Context,
	snap gorp.Snapshot,
) ([]resource.Placed, error) {
	var rules []Rule
	if err := gorp.BindValues(p.table.NewRetrieve(), &rules).
		Exec(ctx, snap); err != nil {
		return nil, err
	}
	return lo.MapErr(rules, func(r Rule, _ int) (resource.Placed, error) {
		named, err := resourceOf(ctx, snap, r)
		if err != nil {
			return resource.Placed{}, err
		}
		placed := resource.Placed{Resource: named}
		if r.Target != nil {
			placed.Places = []resource.ID{*r.Target}
		}
		return placed, nil
	})
}

// Retrieve implements resource.Provider.
func (p provider) Retrieve(
	ctx context.Context,
	snap gorp.Snapshot,
	ids []resource.ID,
) ([]resource.Resource, error) {
	keys, err := lo.MapErr(ids, func(id resource.ID, _ int) (Key, error) {
		k, err := resource.ParseUUIDKey(id)
		if err == nil && ResourceID(k) != id {
			err = errors.Wrapf(
				validate.ErrValidation,
				"invalid retention rule key %q",
				id.Key,
			)
		}
		return k, err
	})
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
		return resourceOf(ctx, snap, r)
	})
}

func resourceOf(
	ctx context.Context,
	snap gorp.Snapshot,
	r Rule,
) (resource.Resource, error) {
	name, err := targetName(ctx, snap, r.Target)
	if err != nil {
		return resource.Resource{}, err
	}
	return resource.Resource{ID: ResourceID(r.Key), Name: name}, nil
}

// targetName returns the name of the record that target identifies, as seen by snap.
// The store keeps the target of every rule, so a missing one is an error.
func targetName(
	ctx context.Context,
	snap gorp.Snapshot,
	target *resource.ID,
) (string, error) {
	if target == nil {
		return "Whole Core", nil
	}
	if target.Type == resource.TypeChannel {
		key, err := channel.ParseKey(target.Key)
		if err != nil {
			return "", err
		}
		ch, err := retrieve[channel.Key, channel.Channel](ctx, snap, key)
		return channel.DisplayName(ch), err
	}
	key, err := resource.ParseUUIDKey(*target)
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
