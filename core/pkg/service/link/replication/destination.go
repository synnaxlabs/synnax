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
	"strconv"

	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/link"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/validate"
)

const destinationTableName = "replication_destination"

// DestinationID returns the resource.ID of what holds for the copies over the link with
// the given key.
func DestinationID(key link.Key) resource.ID {
	return resource.ID{Type: resource.TypeReplicationDestination, Key: key.String()}
}

// openDestinations opens the table that holds what holds for each other Core as a
// whole. An entry goes with its link.
func openDestinations(
	ctx context.Context,
	db *gorp.DB,
	ins alamos.Instrumentation,
) (*gorp.Table[link.Key, *Destination], error) {
	return gorp.OpenTable(ctx, gorp.TableConfig[link.Key, *Destination]{
		DB:              db,
		Name:            destinationTableName,
		Instrumentation: ins,
		References: []gorp.Reference[link.Key, *Destination]{
			gorp.NewKeyReference(
				gorp.KeyReferenceConfig[link.Key, *Destination, link.Key]{
					Name:     "link",
					Table:    string(resource.TypeCoreLink),
					OnDelete: gorp.Cascade,
					Kind:     gorp.Use,
					Targets: func(d *Destination) []link.Key {
						return []link.Key{d.Link}
					},
				},
			),
			gorp.NewKeyReference(
				gorp.KeyReferenceConfig[link.Key, *Destination, project.Key]{
					Name:     "projects.project",
					Table:    string(resource.TypeProject),
					OnDelete: gorp.Weak,
					Kind:     gorp.Use,
					Targets: func(d *Destination) []project.Key {
						return lo.FilterMap(
							d.Projects,
							func(p ProjectPair, _ int) (project.Key, bool) {
								return lo.FromPtr(p.Project), p.Project != nil
							},
						)
					},
				},
			),
		},
	})
}

// Destination returns what holds for all copies over the link with the given key, as
// seen by snap. A link with nothing set gets the defaults.
func (s *Service) Destination(
	ctx context.Context,
	snap gorp.Snapshot,
	key link.Key,
) (Destination, error) {
	var d Destination
	err := gorp.BindValue(
		s.destinations.NewRetrieve().
			Where(gorp.MatchKeys[link.Key, *Destination](key)),
		&d,
	).Exec(ctx, snap)
	if errors.Is(err, query.ErrNotFound) {
		return Destination{Link: key}, nil
	}
	return d, err
}

// DestinationChanges returns the changes that c made to destinations.
func (s *Service) DestinationChanges(
	c gorp.Commit,
) gorp.TxReader[link.Key, *Destination] {
	return s.destinations.Changes(c)
}

// SetDestination stores d in place of what holds for the copies over its link. It
// returns an error wrapping validate.ErrValidation when the link does not exist, or
// when two entries of Projects hold the same project on this Core.
func (w Writer) SetDestination(ctx context.Context, d Destination) error {
	if err := d.Validate(); err != nil {
		return err
	}
	if err := CheckProjects(d.Projects); err != nil {
		return err
	}
	return w.svc.destinations.NewCreate().Entry(&d).Exec(ctx, w.tx)
}

// CheckProjects returns a validation error when two of pairs have the same project of
// this Core.
func CheckProjects(pairs []ProjectPair) error {
	projects := make(set.Set[project.Key], len(pairs))
	for i, pair := range pairs {
		here := lo.FromPtr(pair.Project)
		if projects.Contains(here) {
			return validate.PathedError(
				errors.Wrap(
					validate.ErrValidation, "another entry has the same project",
				),
				"projects", strconv.Itoa(i), "project",
			)
		}
		projects.Add(here)
	}
	return nil
}
