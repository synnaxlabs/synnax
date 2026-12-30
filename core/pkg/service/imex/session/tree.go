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

// readTree reads env, the file f of a tree, with the place in its options. It returns
// env with the key of the record that each link names, and the record that the file
// updates, or nil for a new record. For an update, env also holds what an export of the
// record leaves out: each marked field, and each link that no path can name. The
// channel links stay as paths, which the Import reads. An error names every link that
// names no record.
func readTree(
	ctx context.Context,
	registry *imex.Service,
	channels *channel.Service,
	resources *resource.Service,
	snap gorp.Snapshot,
	f File,
	env imex.Envelope,
) (imex.Envelope, *resource.ID, error) {
	opts := f.Options
	format, err := registry.Format(env)
	if err != nil {
		return imex.Envelope{}, nil, err
	}
	if env, err = openFile(env, format, f.Beside); err != nil {
		return imex.Envelope{}, nil, err
	}
	links := recordLinks(format)
	recs := newRecords(ctx, snap, resources, opts.Retrievable, opts.Parent)
	if env, err = resolveLinks(env, links, recs, nil); err != nil {
		return imex.Envelope{}, nil, err
	}
	id, ok, err := recordOf(env, format, opts, recs)
	if err != nil {
		return imex.Envelope{}, nil, err
	}
	if !ok {
		return env, nil, nil
	}
	if env, err = keepLeftOut(
		ctx,
		registry,
		channels,
		snap,
		recs,
		id,
		env,
	); err != nil {
		return imex.Envelope{}, nil, err
	}
	return env, &id, nil
}

// keepLeftOut returns env, the file of the stored record id with a key in each link,
// with what an export of the record leaves out: each marked field, and each link that
// no path of recs can name.
func keepLeftOut(
	ctx context.Context,
	registry *imex.Service,
	channels *channel.Service,
	snap gorp.Snapshot,
	recs *records,
	id resource.ID,
	env imex.Envelope,
) (imex.Envelope, error) {
	stored, err := exportFor(ctx, registry, snap, id, env)
	if err != nil {
		return imex.Envelope{}, err
	}
	format, err := registry.Format(env)
	if err != nil {
		return imex.Envelope{}, err
	}
	return env.Keep(stored, recordLinks(format), func(
		l imex.Link,
		key string,
	) (bool, error) {
		name, err := recs.nameOf(l, key)
		if err != nil {
			return false, err
		}
		return name == imex.Name{}, nil
	}, channels.LinkWriter(ctx, snap, recs.readable))
}

// openFile returns env, a file of a tree, as its importer takes it: with beside, the
// text of the file beside it, and without copies of other records. It returns a
// validation error when env has no name or is not at the version of format.
func openFile(
	env imex.Envelope,
	format imex.Format,
	beside *string,
) (imex.Envelope, error) {
	if env.Name == "" {
		return imex.Envelope{}, validate.PathedError(validate.ErrRequired, "name")
	}
	if err := checkVersion(env, format); err != nil {
		return imex.Envelope{}, err
	}
	env, err := env.WithoutFields(format.Carried...)
	if err != nil || format.Text == (imex.TextFile{}) {
		return env, err
	}
	return env.PutText(format.Text, beside)
}

// recordLinks returns the links of format that readTree and Tree resolve. The channel
// links go through the readers and writers of the channel service. A link by key to a
// record that no file holds, such as the status of an alert, keeps its key.
func recordLinks(format imex.Format) []imex.Link {
	return slices.DeleteFunc(slices.Clone(format.Links), func(l imex.Link) bool {
		return l.Type == resource.TypeChannel || !l.ID && outside.Contains(l.Type)
	})
}

// recordOf returns the record that env updates: the built-in record that it names, or
// the one with its name in the folder of opts. ok is false when there is none.
func recordOf(
	env imex.Envelope,
	format imex.Format,
	opts imex.ImportOptions,
	recs *records,
) (id resource.ID, ok bool, err error) {
	if shipped, ok := env.Field(imex.BuiltinField); ok {
		key, ok := format.Builtins[shipped]
		if !ok {
			return resource.ID{}, false, validate.PathedError(errors.Wrapf(
				validate.ErrValidation,
				"this Core has no built-in %s %q",
				format.Type,
				shipped,
			), imex.BuiltinField)
		}
		return resource.ID{Type: format.Type, Key: key}, true, nil
	}
	folder := opts.Directory
	if opts.Group != nil {
		folder = group.ResourceID(*opts.Group)
	}
	return recs.at(format.Type, folder, env.Name)
}

// exportFor returns the export of the record id, which env updates. It returns an error
// when env is a file of another type.
func exportFor(
	ctx context.Context,
	registry *imex.Service,
	snap gorp.Snapshot,
	id resource.ID,
	env imex.Envelope,
) (imex.Envelope, error) {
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
// links. The error names every link that names no record, except each one that leave
// accepts, which resolveLinks leaves out. A nil leave accepts none.
func resolveLinks(
	env imex.Envelope,
	links []imex.Link,
	recs *records,
	leave func(l imex.Link, at []string, name imex.Name) bool,
) (imex.Envelope, error) {
	wrong := make([]error, 0, len(links)+1)
	env, err := env.MapLinks(links, func(
		l imex.Link,
		at []string,
		name imex.Name,
	) (imex.Name, bool, error) {
		if l.ID && name == (imex.Name{}) {
			return name, true, nil
		}
		id, err := recs.resolve(l, name)
		if errors.Is(err, validate.ErrValidation) {
			if leave != nil && leave(l, at, name) {
				return imex.Name{}, false, nil
			}
			wrong = append(wrong, validate.PathedError(err, at...))
			return name, true, nil
		}
		if err != nil {
			return imex.Name{}, false, err
		}
		return imex.Name{Text: id.Key}, true, nil
	})
	if err = errors.Join(append(wrong, err)...); err != nil {
		return imex.Envelope{}, err
	}
	return env, nil
}
