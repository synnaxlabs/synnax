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
	"context"
	"slices"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
)

// readTree reads env, a file of a tree, with the place in opts. It returns env with the
// key of the record that each link names, and the record that the file updates, or nil
// for a new record. For an update, env also holds what an export of the record leaves
// out: each marked field, and each link that no path can name. The channel links stay
// as paths, which the Import reads. An error names every link that names no record.
func readTree(
	ctx context.Context,
	registry *imex.Service,
	channels *channel.Service,
	resources *resource.Service,
	snap gorp.Snapshot,
	opts imex.ImportOptions,
	env imex.Envelope,
) (imex.Envelope, *resource.ID, error) {
	format, err := registry.Format(env)
	if err != nil {
		return imex.Envelope{}, nil, err
	}
	if env.Name == "" {
		return imex.Envelope{}, nil, validate.PathedError(validate.ErrRequired, "name")
	}
	if err = checkVersion(env, format); err != nil {
		return imex.Envelope{}, nil, err
	}
	// No file holds a status, so a link to one keeps its key.
	links := slices.DeleteFunc(slices.Clone(format.Links), func(l imex.Link) bool {
		return l.Type == resource.TypeChannel || l.Type == resource.TypeStatus
	})
	recs := newRecords(ctx, snap, resources, opts.Retrievable, opts.Parent)
	if env, err = resolveLinks(env, links, recs); err != nil {
		return imex.Envelope{}, nil, err
	}
	var folder resource.ID
	if opts.Group != nil {
		folder = group.ResourceID(*opts.Group)
	}
	id, ok, err := recs.at(format.Type, folder, env.Name)
	if err != nil {
		return imex.Envelope{}, nil, err
	}
	if !ok {
		return env, nil, nil
	}
	stored, err := exportFor(ctx, registry, snap, id, env, format)
	if err != nil {
		return imex.Envelope{}, nil, err
	}
	env, err = env.Keep(stored, links, func(l imex.Link, key string) (bool, error) {
		path, err := recs.pathOf(resource.ID{Type: l.Type, Key: key})
		if err != nil {
			return false, err
		}
		return path == "", nil
	}, channels.LinkWriter(ctx, snap, opts.Retrievable))
	if err != nil {
		return imex.Envelope{}, nil, err
	}
	return env, &id, nil
}

// exportFor returns the export of the record id, which env updates. It returns an error
// when env cannot update the record.
func exportFor(
	ctx context.Context,
	registry *imex.Service,
	snap gorp.Snapshot,
	id resource.ID,
	env imex.Envelope,
	format imex.Format,
) (imex.Envelope, error) {
	if !format.Updates {
		return imex.Envelope{}, validate.PathedError(errors.Wrapf(
			validate.ErrValidation,
			"%q exists, and no file can update a record of type %s",
			env.Name,
			format.Type,
		), "name")
	}
	stored, err := registry.Export(ctx, snap, id)
	if err != nil {
		return imex.Envelope{}, err
	}
	if stored.Type != env.Type {
		return imex.Envelope{}, validate.PathedError(errors.Wrapf(
			validate.ErrValidation,
			"%q is a %s, and the file holds a %s",
			env.Name,
			stored.Type,
			env.Type,
		), "type")
	}
	return stored, nil
}

// checkVersion returns an error when env is not at the version that an export of its
// type stamps today.
func checkVersion(env imex.Envelope, format imex.Format) error {
	if env.Version == format.Version {
		return nil
	}
	return validate.PathedError(errors.Wrapf(
		validate.ErrValidation,
		"the file is at version %d, and this Core reads a tree at version %d",
		env.Version,
		format.Version,
	), "version")
}

// resolveLinks returns env with the key of the record in place of the path of each of
// links. The error names every link that names no record.
func resolveLinks(
	env imex.Envelope,
	links []imex.Link,
	recs *records,
) (imex.Envelope, error) {
	wrong := make([]error, 0, len(links)+1)
	env, err := env.MapLinks(links, func(
		l imex.Link,
		at []string,
		path string,
	) (string, bool, error) {
		id, err := recs.find(l.Type, path)
		if errors.Is(err, validate.ErrValidation) {
			wrong = append(wrong, validate.PathedError(err, at...))
			return path, true, nil
		}
		if err != nil {
			return "", false, err
		}
		return id.Key, true, nil
	})
	if err = errors.Join(append(wrong, err)...); err != nil {
		return imex.Envelope{}, err
	}
	return env, nil
}
