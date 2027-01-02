// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package session exports and imports the files of one request, with the channel links
// of each file as paths. One Export or Import shares its channel lookups across every
// file of the request.
package session

import (
	"context"
	"encoding/json/v2"
	"slices"
	"uuid"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
)

// Export exports the records of one snapshot. It is not safe for concurrent use.
type Export struct {
	ctx   context.Context
	snap  gorp.Snapshot
	imex  *imex.Service
	links json.Options
}

// NewExport returns an Export of the records of snap through registry. A channel that
// readable refuses, or one in a group that readable refuses, is written as its raw key,
// so the file never names it.
func NewExport(
	ctx context.Context,
	registry *imex.Service,
	channels *channel.Service,
	snap gorp.Snapshot,
	readable func(resource.ID) bool,
) *Export {
	return &Export{
		ctx:   ctx,
		snap:  snap,
		imex:  registry,
		links: channels.LinkWriter(ctx, snap, readable),
	}
}

// Export returns the envelope of the record id, with its body written now and each
// channel link written as a path, so a later marshal reads nothing from the snapshot.
func (e *Export) Export(id resource.ID) (imex.Envelope, error) {
	env, err := e.imex.Export(e.ctx, e.snap, id)
	if err != nil {
		return imex.Envelope{}, err
	}
	return env.Freeze(e.links)
}

// Import decodes the files of one import. It is not safe for concurrent use.
type Import struct {
	ctx   context.Context
	imex  *imex.Service
	links *channel.LinkReader
	// options decode the channel links of every file through links.
	options  json.Options
	channels *channel.Service
	snap     gorp.Snapshot
	readable func(resource.ID) bool
	// raw holds the raw keys of each decoded file that has one.
	raw []rawKeys
}

// rawKeys are the keys that the file with name holds as numbers, sorted.
type rawKeys struct {
	name string
	keys []channel.Key
}

// ProjectOf returns the project of the record that the import of env with opts makes,
// or for a file of a tree the project of its folder. It is zero for a record that its
// importer makes global whatever opts.Parent names, such as an Arc in a file outside a
// tree. It fails as registry.ResolveType fails.
func ProjectOf(
	registry *imex.Service,
	env imex.Envelope,
	opts imex.ImportOptions,
) (project.Key, error) {
	typ, err := registry.ResolveType(env)
	if err != nil {
		return uuid.Nil(), err
	}
	if (!opts.Tree && group.ScopeOf(resource.Type(typ)) != resource.TypeProject) ||
		opts.Parent.Type != resource.TypeProject {
		return uuid.Nil(), nil
	}
	return project.KeyFromResourceID(opts.Parent)
}

// NewImport returns an Import that decodes through registry and resolves channel paths
// against snap through the groups and channels that readable allows. A path names a
// channel of project or a global one, or only a global one when project is zero. Pass
// the project of the records that the import makes.
func NewImport(
	ctx context.Context,
	registry *imex.Service,
	channels *channel.Service,
	snap gorp.Snapshot,
	project project.Key,
	readable func(resource.ID) bool,
) *Import {
	links := channels.NewLinkReader(ctx, snap, project, readable)
	return &Import{
		ctx:      ctx,
		imex:     registry,
		links:    links,
		options:  links.Options(),
		channels: channels,
		snap:     snap,
		readable: readable,
	}
}

// Decode decodes env as imex.Service.Decode does, with its channel paths resolved.
func (i *Import) Decode(env imex.Envelope, file string) (imex.Write, error) {
	// A read with options outside Decode can leave raw keys of other files.
	i.links.TakeRawKeys()
	write, err := i.imex.Decode(i.ctx, env.WithDecodeOptions(i.options), file)
	i.addRawKeys(file, i.links.TakeRawKeys())
	return write, err
}

// addRawKeys adds keys to those of file. An import can decode one file twice.
func (i *Import) addRawKeys(file string, keys []channel.Key) {
	if len(keys) == 0 {
		return
	}
	at := slices.IndexFunc(i.raw, func(f rawKeys) bool { return f.name == file })
	if at < 0 {
		i.raw = append(i.raw, rawKeys{name: file, keys: keys})
		return
	}
	keys = append(keys, i.raw[at].keys...)
	slices.Sort(keys)
	i.raw[at].keys = slices.Compact(keys)
}

// Err returns a validation error that lists each channel path of a decoded file that
// matched no channel the importer can retrieve, or nil when every path matched one.
func (i *Import) Err() error { return i.links.Err() }
