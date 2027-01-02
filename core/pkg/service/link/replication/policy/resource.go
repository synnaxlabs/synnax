// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package policy

import (
	"context"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/search"
)

// ResourceID returns the resource ID of the policy with key k.
func ResourceID(k Key) resource.ID {
	return resource.ID{Type: resource.TypeReplicationPolicy, Key: k.String()}
}

// MirrorTables returns the names of the tables that a change of a policy writes beside
// it.
func MirrorTables() []string { return []string{goneTableName} }

// Resources returns the resource.Provider of policies. A policy has no name of its own,
// so no search or list shows one.
func (s *Service) Resources() resource.Provider { return provider{svc: s} }

type provider struct{ svc *Service }

var _ resource.Provider = provider{}

// Retrieve implements resource.Provider.
func (p provider) Retrieve(
	ctx context.Context,
	snap gorp.Snapshot,
	ids []resource.ID,
) ([]resource.Resource, error) {
	keys, err := lo.MapErr(ids, func(id resource.ID, _ int) (Key, error) {
		return resource.ParseUUIDKey(id)
	})
	if err != nil {
		return nil, err
	}
	var policies []Policy
	if err = p.svc.NewRetrieve().
		Where(MatchKeys(keys...)).
		SkipMissingKeys().
		Entries(&policies).
		Exec(ctx, snap); err != nil {
		return nil, err
	}
	return lo.Map(policies, func(p Policy, _ int) resource.Resource {
		return resource.Resource{ID: ResourceID(p.Key), Name: "Replication policy"}
	}), nil
}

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

// Placed implements resource.Provider.
func (provider) Placed(context.Context, gorp.Snapshot) ([]resource.Placed, error) {
	return nil, nil
}
